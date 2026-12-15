const childProcess = require("node:child_process");
const { createHash } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const util = require("node:util");
const { writeNativeUpdateMetadata } = require("../scripts/native-update-metadata.cjs");
const { writeWindowsStorageMetadata } = require("../scripts/write-windows-storage-metadata.cjs");
const updateBuild = require("../scripts/unsigned-update-build.cjs");
const unsignedTest = updateBuild.readUnsignedTestBuildConfig();
const productName = "LazyMind";

const execFile = util.promisify(childProcess.execFile);
const delay = (milliseconds) => new Promise((resolve) => {
  setTimeout(resolve, milliseconds);
});
const stagedRuntimePaths = new Map();
const windowsDesktopLauncher = process.env.LAZYMIND_DESKTOP_WINDOWS_LAUNCHER;
const macDesktopLauncher = process.env.LAZYMIND_DESKTOP_MAC_LAUNCHER;

const runtimeStage = process.env.LAZYMIND_DESKTOP_RUNTIME_STAGE;
if (!runtimeStage) {
  throw new Error("LAZYMIND_DESKTOP_RUNTIME_STAGE is required");
}

const macSigningMode = process.env.LAZYMIND_DESKTOP_SIGNING_MODE || "adhoc";
if (!["adhoc", "developer-id", "none"].includes(macSigningMode)) {
  throw new Error(`Unsupported LAZYMIND_DESKTOP_SIGNING_MODE: ${macSigningMode}`);
}
const extraResources = [
  ...(process.platform === "darwin" ? [{ from: path.resolve(__dirname, "../build/recording-helper"), to: "recording-helper", filter: ["LazyMind Recorder.app/**/*"] }] : []),
  {
    from: path.resolve(__dirname, "../../browser-extension"),
    to: "browser-controller",
    filter: ["package.json", "src/controller.js", "src/capture.js", "src/recording.js"],
  },
  {
    from: runtimeStage,
    to: "runtime",
    filter: ["**/*", ...(unsignedTest ? [] : ["!bin/unsigned-update-helper"])],
  },
];

const MACH_O_MAGICS = new Set([
  0xfeedface,
  0xfeedfacf,
  0xcefaedfe,
  0xcffaedfe,
  0xcafebabe,
  0xbebafeca,
  0xcafebabf,
  0xbfbafeca,
]);

function collectRuntimeMachOBinaries(root) {
  const binaries = [];
  const pending = [root];

  while (pending.length > 0) {
    const directory = pending.pop();
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      const absolutePath = path.join(directory, entry.name);
      if (entry.isDirectory()) {
        pending.push(absolutePath);
        continue;
      }
      if (!entry.isFile()) {
        continue;
      }

      const magic = Buffer.allocUnsafe(4);
      let descriptor;
      let bytesRead;
      try {
        descriptor = fs.openSync(absolutePath, "r");
        bytesRead = fs.readSync(descriptor, magic, 0, magic.length, 0);
      } finally {
        if (descriptor !== undefined) {
          fs.closeSync(descriptor);
        }
      }
      if (bytesRead === magic.length && MACH_O_MAGICS.has(magic.readUInt32BE(0))) {
        binaries.push(absolutePath);
      }
    }
  }

  return binaries.sort();
}

async function codesignWithRetry(args, binary) {
  // Host defaults (4 KiB vs 16 KiB) otherwise change every signed file in a delta.
  if (macSigningMode === "adhoc") args = ["--pagesize", "4096", ...args];
  const maximumAttempts = 3;
  for (let attempt = 1; attempt <= maximumAttempts; attempt += 1) {
    try {
      await execFile("/usr/bin/codesign", args);
      return;
    } catch (error) {
      if (attempt === maximumAttempts) {
        throw error;
      }
      console.warn(
        `codesign attempt ${attempt}/${maximumAttempts} failed for ${binary}; retrying`,
      );
      await delay(attempt * 1000);
    }
  }
}

async function developerIdSigningContext(context) {
  const { keychainFile } = await context.packager.codeSigningInfo.value;
  const identityArgs = ["find-identity", "-v", "-p", "codesigning"];
  if (keychainFile) {
    identityArgs.push(keychainFile);
  }
  const { stdout: identities } = await execFile("/usr/bin/security", identityArgs);
  const match = identities.match(
    /^\s*\d+\)\s+([0-9A-F]{40})\s+"Developer ID Application:/m,
  );
  if (!match) {
    throw new Error("No Developer ID Application signing identity was found");
  }
  return {
    entitlements: path.join(__dirname, "assets", "entitlements.mac.plist"),
    identity: match[1],
    keychainFile,
  };
}

function stageEmbeddedRuntime(appOutDir) {
  const runtimeRoot = path.join(
    appOutDir,
    `${productName}.app`,
    "Contents",
    "Resources",
    "runtime",
  );
  // electron-osx-sign opens every file below the app concurrently even when
  // signIgnore matches it. Keep the large Python runtime outside the app while
  // the Electron bundle is signed, then restore and reseal afterwards.
  const stagedRuntime = path.join(appOutDir, ".lazymind-runtime-for-signing");
  fs.rmSync(stagedRuntime, { recursive: true, force: true });
  fs.renameSync(runtimeRoot, stagedRuntime);
  stagedRuntimePaths.set(appOutDir, { runtimeRoot, stagedRuntime });
  console.log("Staged embedded runtime outside the app for Electron bundle signing");
  return { runtimeRoot, stagedRuntime };
}

function restoreEmbeddedRuntime(appOutDir) {
  const staged = stagedRuntimePaths.get(appOutDir);
  if (!staged || !fs.existsSync(staged.stagedRuntime)) {
    throw new Error("Staged embedded runtime was not found after Electron bundle signing");
  }
  fs.mkdirSync(path.dirname(staged.runtimeRoot), { recursive: true });
  fs.renameSync(staged.stagedRuntime, staged.runtimeRoot);
  stagedRuntimePaths.delete(appOutDir);
  return staged.runtimeRoot;
}

function refreshSignedRuntimeChecksums(runtimeRoot) {
  const checksum = (file) => createHash("sha256").update(fs.readFileSync(file)).digest("hex");
  const manifestPath = path.join(runtimeRoot, "manifest.json");
  const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
  const executableSuffix = manifest.platform === "windows" ? ".exe" : "";
  const bin = path.join(runtimeRoot, "bin");
  // CLI identity pins refer to signed bytes. Refresh them before hashing the
  // manifest's entire tracked set, which also contains these pin files.
  for (const name of fs.readdirSync(bin).filter((name) => name.endsWith(".sha256"))) {
    const executable = name.slice(0, -".sha256".length) + executableSuffix;
    fs.writeFileSync(path.join(bin, name), `${checksum(path.join(bin, executable))}\n`);
  }
  for (const name of Object.keys(manifest.checksums)) {
    manifest.checksums[name] = checksum(path.join(runtimeRoot, name));
  }
  fs.writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`);
}

async function adhocSignAppBundle(appPath) {
  const frameworksDir = path.join(appPath, "Contents", "Frameworks");
  const electronFramework = path.join(frameworksDir, "Electron Framework.framework");
  const electronBinary = path.join(
    electronFramework,
    "Versions",
    "A",
    "Electron Framework",
  );
  if (fs.existsSync(electronBinary)) {
    await codesignWithRetry(["--force", "--sign", "-", "--timestamp=none", electronBinary], electronBinary);
  }
  if (fs.existsSync(electronFramework)) {
    await codesignWithRetry(["--force", "--sign", "-", "--timestamp=none", electronFramework], electronFramework);
  }
  const internalElectron = path.join(appPath, "Contents", "MacOS", "LazyMindApp");
  if (fs.existsSync(internalElectron)) {
    await codesignWithRetry(["--force", "--sign", "-", "--timestamp=none", internalElectron], internalElectron);
  }

  for (const entry of fs.readdirSync(frameworksDir)) {
    const absolutePath = path.join(frameworksDir, entry);
    if (entry.endsWith(".app")) {
      await codesignWithRetry(
        ["--force", "--deep", "--sign", "-", "--timestamp=none", absolutePath],
        absolutePath,
      );
      continue;
    }
    if (entry.endsWith(".framework") && entry !== "Electron Framework.framework") {
      await codesignWithRetry(
        ["--force", "--sign", "-", "--timestamp=none", absolutePath],
        absolutePath,
      );
    }
  }

  await codesignWithRetry(["--force", "--sign", "-", "--timestamp=none", appPath], appPath);
}

async function splitPythonComponents(runtimeRoot) {
  // Running Python inside the unfinished app can trigger Gatekeeper before the
  // outer bundle is signed. Relative runtime symlinks remain valid after moving.
  const appOutDir = path.resolve(runtimeRoot, "../../../..");
  const { stagedRuntime } = stageEmbeddedRuntime(appOutDir);
  try {
    const python = path.join(stagedRuntime, "deps/python/algorithm/bin/python");
    const { stdout: machine } = await execFile(python, ["-I", "-B", "-c", "import platform; print(platform.machine())"]);
    const componentArch = { arm64: "arm64", x86_64: "amd64" }[machine.trim()];
    if (!componentArch || componentArch !== ({ x64: "amd64", arm64: "arm64" })[process.arch]) {
      throw new Error(`Bundled Python architecture does not match native build: ${machine.trim()}`);
    }
    if (process.env.LAZYMIND_DESKTOP_DEFER_PYTHON !== "false") {
      // Match CI: pair components with the current resolved base by default.
      // Deferred clustering and Developer ID builds require fresh components.
      const deferCluster = process.env.LAZYMIND_DESKTOP_DEFER_CLUSTER !== "false";
      const rebuild = macSigningMode === "developer-id"
        || process.env.LAZYMIND_DESKTOP_REBUILD_PYTHON_COMPONENTS !== "false"
        || deferCluster;
      const published = componentArch === "arm64" && !rebuild;
      const componentArgs = [
        path.resolve(__dirname, published ? "../scripts/stage-published-python-components.py" : "../scripts/build-python-components.py"),
        stagedRuntime, "--output", path.resolve(__dirname, `../dist/python-components/darwin-${componentArch}`),
      ];
      if (published) componentArgs.push(
        "--catalog", path.resolve(__dirname, "../python-components/darwin-arm64.json"),
        "--lock", process.env.LAZYMIND_PYTHON_COMPONENT_LOCK || path.resolve(__dirname, "../python-components/darwin-arm64-requirements.lock"),
        "--cache", path.resolve(__dirname, "../cache/published-python/darwin-arm64"),
      );
      if (rebuild) componentArgs.push("--slim-providers");
      if (deferCluster) componentArgs.push("--defer-cluster");
      const { stdout } = await execFile(python, componentArgs, { maxBuffer: 4 * 1024 * 1024 });
      console.log(stdout);
      if (rebuild) {
        const { stdout: verification } = await execFile(python, [
          path.resolve(__dirname, "../scripts/verify-python-components.py"),
          "--runtime", stagedRuntime,
          "--bundle-dir", path.resolve(__dirname, `../dist/python-components/darwin-${componentArch}`),
          ...(macSigningMode === "developer-id" ? ["--require-macos-team-id"] : []),
        ], { maxBuffer: 4 * 1024 * 1024 });
        console.log(verification);
      }
    }
    const args = [path.resolve(__dirname, "../scripts/share-python-dependencies.py"), stagedRuntime];
    if (process.env.LAZYMIND_DESKTOP_SHARE_PYTHON === "true") args.push("--apply");
    const { stdout: sharing } = await execFile(python, args, { maxBuffer: 4 * 1024 * 1024 });
    console.log(sharing);
  } finally {
    restoreEmbeddedRuntime(appOutDir);
  }
}

async function signAndStageEmbeddedRuntime(context) {
  if (context.electronPlatformName !== "darwin") {
    return;
  }

  // electron-builder 24 uses builder-util Arch: x64=1, arm64=3.
  const targetMachine = { 1: "x86_64", 3: "arm64" }[context.arch];
  const nativeMachine = { x64: "x86_64", arm64: "arm64" }[process.arch];
  if (!targetMachine || targetMachine !== nativeMachine) {
    throw new Error("Mac runtime packaging requires a native host matching the Electron target");
  }
  const appPath = path.join(context.appOutDir, `${productName}.app`);
  const runtimeRoot = path.join(appPath, "Contents", "Resources", "runtime");

  if (macSigningMode === "developer-id") {
    const binaries = collectRuntimeMachOBinaries(runtimeRoot);
    console.log(`Signing ${binaries.length} embedded runtime Mach-O binaries`);
    const { entitlements, identity, keychainFile } = await developerIdSigningContext(context);

    // Keep a small amount of concurrency so timestamp requests are faster
    // without overwhelming Apple's timestamp service.
    const workers = Array.from({ length: Math.min(8, binaries.length) }, async () => {
      while (binaries.length > 0) {
        const binary = binaries.pop();
        const args = [
          "--sign",
          identity,
          "--force",
          "--timestamp",
          "--options",
          "runtime",
          "--entitlements",
          entitlements,
        ];
        if (keychainFile) {
          args.push("--keychain", keychainFile);
        }
        args.push(binary);
        await codesignWithRetry(args, binary);
      }
    });
    await Promise.all(workers);
    const ghPath = path.join(runtimeRoot, "bin", "gh");
    if (fs.existsSync(ghPath)) {
      fs.writeFileSync(`${ghPath}.sha256`, `${createHash("sha256").update(fs.readFileSync(ghPath)).digest("hex")}\n`);
    }
    const internalElectron = path.join(appPath, "Contents", "MacOS", "LazyMindApp");
    if (fs.existsSync(internalElectron)) {
      const args = [
        "--sign",
        identity,
        "--force",
        "--timestamp",
        "--options",
        "runtime",
        "--entitlements",
        entitlements,
      ];
      if (keychainFile) {
        args.push("--keychain", keychainFile);
      }
      args.push(internalElectron);
      await codesignWithRetry(args, internalElectron);
    }
    await splitPythonComponents(runtimeRoot);
    stageEmbeddedRuntime(context.appOutDir);
    return;
  }

  // Sign optional native libraries before splitting them out of the application.
  if (macSigningMode === "adhoc") {
    for (const binary of collectRuntimeMachOBinaries(runtimeRoot)) {
      await codesignWithRetry(["--force", "--sign", "-", "--timestamp=none", binary], binary);
    }
  }
  await splitPythonComponents(runtimeRoot);
  if (macSigningMode === "none") return;

  // electron-builder 24 treats identity "-" as a keychain name lookup and skips
  // signing when no matching identity exists. Perform ad-hoc signing ourselves
  // in afterPack because afterSign is skipped when electron-builder did not sign.
  stageEmbeddedRuntime(context.appOutDir);
  console.log("Ad-hoc signing Electron app bundle");
  await adhocSignAppBundle(appPath);
  restoreEmbeddedRuntime(context.appOutDir);
  refreshSignedRuntimeChecksums(runtimeRoot);
  await codesignWithRetry(["--force", "--sign", "-", "--timestamp=none", appPath], appPath);
  await execFile("/usr/bin/codesign", ["--verify", "--deep", "--strict", appPath]);
  console.log("Restored embedded runtime and resealed the outer ad-hoc app signature");
}

async function restoreRuntimeAndFinalizeSignature(context) {
  if (context.electronPlatformName === "win32") {
    refreshSignedRuntimeChecksums(path.join(context.appOutDir, "resources", "runtime"));
    if (context.targets?.some((target) => target.name === "nsis")) {
      writeWindowsStorageMetadata(context.appOutDir, process.env.LAZYMIND_DESKTOP_INSTALLER_RESOURCES);
    }
    return;
  }
  if (context.electronPlatformName !== "darwin" || macSigningMode !== "developer-id") {
    return;
  }

  const runtimeRoot = restoreEmbeddedRuntime(context.appOutDir);
  refreshSignedRuntimeChecksums(runtimeRoot);

  const appPath = path.join(context.appOutDir, `${productName}.app`);
  const { entitlements, identity, keychainFile } = await developerIdSigningContext(context);
  const signArgs = [
    "--sign",
    identity,
    "--force",
    "--timestamp",
    "--options",
    "runtime",
    "--entitlements",
    entitlements,
  ];
  if (keychainFile) {
    signArgs.push("--keychain", keychainFile);
  }
  signArgs.push(appPath);
  await codesignWithRetry(signArgs, appPath);
  await execFile("/usr/bin/codesign", ["--verify", "--deep", "--strict", appPath]);
  const { verifyMacosPrivacyIdentity } = require("../scripts/verify-macos-privacy-identity.cjs");
  verifyMacosPrivacyIdentity(appPath, { expectedTeamId: process.env.LAZYMIND_MACOS_TEAM_ID || "" });
  console.log("Restored embedded runtime and resealed the outer app signature");
}

function installWindowsDesktopLauncher(context) {
  if (context.electronPlatformName !== "win32") {
    return;
  }
  // Keep Electron's RunAsNode support for LazyMind's internal export workers,
  // but shield the public entry point from a polluted parent environment.
  if (!windowsDesktopLauncher || !fs.statSync(windowsDesktopLauncher, { throwIfNoEntry: false })?.isFile()) {
    throw new Error("LAZYMIND_DESKTOP_WINDOWS_LAUNCHER must point to the built Windows launcher");
  }
  const productFilename = context.packager.appInfo.productFilename;
  const publicExecutable = path.join(context.appOutDir, `${productFilename}.exe`);
  const electronExecutable = path.join(context.appOutDir, "LazyMindApp.exe");
  if (!fs.existsSync(publicExecutable)) {
    throw new Error(`Packaged Electron executable was not found: ${publicExecutable}`);
  }
  if (fs.existsSync(electronExecutable)) {
    throw new Error(`Refusing to overwrite the internal Electron executable: ${electronExecutable}`);
  }
  fs.renameSync(publicExecutable, electronExecutable);
  try {
    fs.copyFileSync(windowsDesktopLauncher, publicExecutable, fs.constants.COPYFILE_EXCL);
  } catch (error) {
    fs.renameSync(electronExecutable, publicExecutable);
    throw error;
  }
  console.log(`Installed Windows startup launcher; Electron runtime: ${path.basename(electronExecutable)}`);
}

function installMacDesktopLauncher(context) {
  if (context.electronPlatformName !== "darwin") {
    return;
  }
  if (!macDesktopLauncher || !fs.statSync(macDesktopLauncher, { throwIfNoEntry: false })?.isFile()) {
    throw new Error("LAZYMIND_DESKTOP_MAC_LAUNCHER must point to the built macOS launcher");
  }
  const productFilename = context.packager?.appInfo?.productFilename || "LazyMind";
  const executableDirectory = path.join(context.appOutDir, `${productFilename}.app`, "Contents", "MacOS");
  const publicExecutable = path.join(executableDirectory, productFilename);
  const electronExecutable = path.join(executableDirectory, "LazyMindApp");
  if (!fs.existsSync(publicExecutable)) {
    throw new Error(`Packaged Electron executable was not found: ${publicExecutable}`);
  }
  if (fs.existsSync(electronExecutable)) {
    throw new Error(`Refusing to overwrite the internal Electron executable: ${electronExecutable}`);
  }
  fs.renameSync(publicExecutable, electronExecutable);
  try {
    fs.copyFileSync(macDesktopLauncher, publicExecutable, fs.constants.COPYFILE_EXCL);
    fs.chmodSync(publicExecutable, 0o755);
  } catch (error) {
    fs.rmSync(publicExecutable, { force: true });
    fs.renameSync(electronExecutable, publicExecutable);
    throw error;
  }
  console.log(`Installed macOS startup launcher; Electron runtime: ${path.basename(electronExecutable)}`);
}

async function preparePackagedDesktop(context) {
  installWindowsDesktopLauncher(context);
  if (context.electronPlatformName === "win32" && context.targets?.some((target) => target.name === "nsis")) {
    writeWindowsStorageMetadata(context.appOutDir, process.env.LAZYMIND_DESKTOP_INSTALLER_RESOURCES);
  }
  installMacDesktopLauncher(context);
  await writeNativeUpdateMetadata(context);
  await signAndStageEmbeddedRuntime(context);
}

if (process.env.LAZYMIND_DESKTOP_WINDOWS_ICON) {
  extraResources.push({
    from: process.env.LAZYMIND_DESKTOP_WINDOWS_ICON,
    to: "LazyMind.ico",
  });
}

module.exports = {
  beforePack: async (context) => {
    if (context.electronPlatformName !== "darwin") return;
    const identity = macSigningMode === "developer-id" ? (await developerIdSigningContext(context)).identity : "-";
    const arch = { 1: "x64", 3: "arm64" }[context.arch];
    if (!arch) throw new Error(`Unsupported macOS recording helper architecture: ${context.arch}`);
    require("../scripts/build-recording-helper.cjs").buildRecordingHelper({ arch, identity });
  },
  appId: "ai.lazymind.desktop",
  productName,
  ...(unsignedTest ? { extraMetadata: { lazymindUnsignedTest: true, lazymindSharedAdhoc: Boolean(updateBuild.sharedInstallerTrack(unsignedTest)) } } : {}),
  artifactName: "LazyMind-${os}-${arch}.${ext}",
  asar: true,
  asarUnpack: ["node_modules/uiohook-napi/**/*", "node_modules/node-gyp-build/**/*"],
  directories: {
    output: process.env.LAZYMIND_DESKTOP_OUTPUT_DIR || path.join(__dirname, "..", "dist"),
    buildResources: process.env.LAZYMIND_DESKTOP_INSTALLER_RESOURCES || path.join(__dirname, "assets"),
  },
  files: [
    "src/**/*",
    ...(unsignedTest ? [] : ["!src/unsigned-test-*.js"]),
    "assets/**/*",
    "package.json",
  ],
  extraResources,
  mac: {
    category: "public.app-category.productivity",
    minimumSystemVersion: "14.0",
    icon: "assets/LazyMind.icns",
    target: ["dir"],
    // electron-builder 24 treats "-" as a keychain identity instead of ad-hoc.
    // Ad-hoc local signing runs explicitly in afterPack.
    identity: macSigningMode === "developer-id" ? undefined : null,
    hardenedRuntime: macSigningMode === "developer-id",
    entitlements: "assets/entitlements.mac.plist",
    entitlementsInherit: "assets/entitlements.mac.plist",
    // Notarization runs after the large runtime has been restored in afterSign.
    notarize: false,
  },
  dmg: {
    artifactName: "LazyMind-macos-${arch}.${ext}",
    format: "UDZO",
    sign: macSigningMode === "developer-id",
  },
  win: {
    icon: process.env.LAZYMIND_DESKTOP_WINDOWS_ICON || "assets/LazyMind.ico",
    target: ["zip"],
    requestedExecutionLevel: "asInvoker",
  },
  nsis: {
    oneClick: false,
    perMachine: false,
    allowElevation: false,
    uninstallDisplayName: "LazyMind",
    allowToChangeInstallationDirectory: true,
    installerLanguages: ["en_US", "zh_CN"],
    displayLanguageSelector: false,
    include: path.join(__dirname, "..", "installer", "installer.nsh"),
    artifactName: "LazyMind-windows-x64-installer.${ext}",
    differentialPackage: false,
    preCompressedFileExtensions: [],
    runAfterFinish: true,
  },
  afterPack: preparePackagedDesktop,
  afterSign: restoreRuntimeAndFinalizeSignature,
};
