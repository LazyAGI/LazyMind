import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";

const scriptsDir = path.dirname(fileURLToPath(import.meta.url));
const manifestScript = path.join(scriptsDir, "write-runtime-manifest.mjs");
const iconScript = path.join(scriptsDir, "generate-windows-icon.mjs");
const releaseVersionScript = path.join(scriptsDir, "resolve-release-version.mjs");
const icnsSource = path.join(scriptsDir, "..", "electron", "assets", "LazyMind.icns");
const electronMainScript = path.join(scriptsDir, "..", "electron", "src", "main.js");
const electronBuilderConfig = path.join(scriptsDir, "..", "electron", "electron-builder.config.cjs");
const electronPackage = path.join(scriptsDir, "..", "electron", "package.json");
const darwinBuildScript = path.join(scriptsDir, "build-darwin-arm64.sh");
const windowsBuildScript = path.join(scriptsDir, "build-windows-x64.ps1");
const installerScript = path.join(scriptsDir, "..", "installer", "installer.nsh");
const macosWorkflow = path.join(scriptsDir, "..", "..", ".github", "workflows", "macos-installer.yml");
const windowsWorkflow = path.join(
  scriptsDir,
  "..",
  "..",
  ".github",
  "workflows",
  "windows-installer.yml",
);
const desktopReleaseWorkflow = path.join(
  scriptsDir,
  "..",
  "..",
  ".github",
  "workflows",
  "desktop-release.yml",
);
const coreDockerfile = path.join(scriptsDir, "..", "..", "backend", "core", "Dockerfile");
const dockerCompose = path.join(scriptsDir, "..", "..", "docker-compose.yml");
const rootMakefile = path.join(scriptsDir, "..", "..", "Makefile");
const windowsAssistantBridgeScript = path.join(
  scriptsDir,
  "..",
  "..",
  "local",
  "scripts",
  "assistant-bridge-win.ps1",
);

function nsisMacro(source, name) {
  const match = source.match(new RegExp(`!macro ${name}\\b([\\s\\S]*?)!macroend`));
  assert.ok(match, `missing NSIS macro ${name}`);
  return match[1];
}

function writeSkillCatalogFixtures(root) {
  mkdirSync(path.join(root, "builtin-skills"), { recursive: true });
  writeFileSync(path.join(root, "builtin-skills", "catalog.json"), '{"schema_version":1,"skills":[]}\n');
  const featured = path.join(root, "featured-skills");
  mkdirSync(featured, { recursive: true });
  mkdirSync(path.join(featured, "assets"), { recursive: true });
  writeFileSync(path.join(featured, "catalog.json"), '{"schema_version":1,"cases":[]}\n');
  writeFileSync(path.join(root, "history-injection.zip"), "history-injection-fixture");
}

for (const target of [
  { platform: "darwin", arch: "arm64", suffix: "" },
  { platform: "darwin", arch: "amd64", suffix: "" },
  { platform: "windows", arch: "amd64", suffix: ".exe" },
]) {
  test(`writes ${target.platform}/${target.arch} desktop runtime manifest`, () => {
    const root = mkdtempSync(path.join(os.tmpdir(), "lazymind-manifest-"));
    try {
      const bin = path.join(root, "bin");
      mkdirSync(bin, { recursive: true });
      for (const name of ["process-compose", "local-proxy", "core", "scan-control-plane", "file-watcher", "caddy", "pandoc"]) {
        writeFileSync(path.join(bin, `${name}${target.suffix}`), name);
      }
      writeSkillCatalogFixtures(root);
      execFileSync(process.execPath, [
        manifestScript,
        root,
        "--platform", target.platform,
        "--arch", target.arch,
      ]);
      const manifest = JSON.parse(readFileSync(path.join(root, "manifest.json"), "utf8"));
      assert.equal(manifest.platform, target.platform);
      assert.equal(manifest.arch, target.arch);
      assert.deepEqual(manifest.features, {
        trustedLocalMode: false,
        offlineBuiltinSkills: false,
        offlineFeaturedSkills: false,
      });
      assert.equal(manifest.binaries.core, `bin/core${target.suffix}`);
      assert.equal(manifest.binaries.pandoc, `bin/pandoc${target.suffix}`);
      assert.ok(manifest.checksums[`bin/core${target.suffix}`]);
      assert.ok(manifest.checksums[`bin/pandoc${target.suffix}`]);
      assert.ok(manifest.checksums["builtin-skills/catalog.json"]);
      assert.ok(manifest.checksums["featured-skills/catalog.json"]);
      assert.equal(manifest.paths.historyInjectionArchive, "history-injection.zip");
      assert.ok(manifest.checksums["history-injection.zip"]);
      assert.equal(Object.keys(manifest.checksums).some((key) => key.includes("\\")), false);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
}

test("writes trusted local mode into the desktop runtime manifest", () => {
  const root = mkdtempSync(path.join(os.tmpdir(), "lazymind-manifest-trusted-"));
  try {
    writeSkillCatalogFixtures(root);
    execFileSync(process.execPath, [
      manifestScript,
      root,
      "--platform", "windows",
      "--arch", "amd64",
      "--trusted-local-mode", "true",
    ]);
    const manifest = JSON.parse(readFileSync(path.join(root, "manifest.json"), "utf8"));
    assert.deepEqual(manifest.features, {
      trustedLocalMode: true,
      offlineBuiltinSkills: false,
      offlineFeaturedSkills: false,
    });
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("desktop runtime manifest rejects a bundled remote Skill ZIP", () => {
  const root = mkdtempSync(path.join(os.tmpdir(), "lazymind-manifest-remote-skill-"));
  try {
    writeSkillCatalogFixtures(root);
    mkdirSync(path.join(root, "builtin-skills", "packages"), { recursive: true });
    writeFileSync(path.join(root, "builtin-skills", "packages", "remote.zip"), "remote");
    writeFileSync(path.join(root, "builtin-skills", "catalog.json"), JSON.stringify({
      schema_version: 1,
      skills: [{ uid: "bsk_remote", source_url: "https://example.test/remote.zip", package_file: "packages/remote.zip" }],
    }));
    assert.throws(() => execFileSync(process.execPath, [manifestScript, root, "--platform", "windows", "--arch", "amd64"]), /remote builtin Skill package must not be bundled/);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("macOS pins the Process Compose version and disables its in-bundle update check", () => {
  const source = readFileSync(darwinBuildScript, "utf8").replace(/\\\r?\n/g, " ");
  const install = source.split(/\r?\n/).find(line => line.includes(" install ") && line.includes("process-compose@"));
  assert.ok(install, "install Process Compose in the macOS runtime");
  const flags = install.match(/-ldflags="([^"]+)"/)?.[1].split(/\s+-X\s+/) ?? [];
  const config = "github.com/f1bonacc1/process-compose/src/config";
  assert.ok(flags.includes(`${config}.CheckForUpdates=false`), "disable the supervisor's own release check");
  // Without Version, upstream init() re-enables the check for go install builds.
  const version = install.match(/process-compose@([^"\s]+)/)[1];
  assert.ok(flags.includes(`${config}.Version=${version}`), "embed the installed module version");
});

test("macOS and Windows builds materialize locked catalogs before writing the runtime manifest", () => {
  const darwin = readFileSync(darwinBuildScript, "utf8");
  const windows = readFileSync(windowsBuildScript, "utf8");
  for (const source of [darwin, windows]) {
    const bundle = source.indexOf("builtin-skill-bundle");
    const historyPackage = source.indexOf("stage-history-injection-package.mjs");
    const pandocPackage = source.indexOf("stage-pandoc.mjs");
    const manifest = source.indexOf("write-runtime-manifest.mjs");
    assert.ok(bundle >= 0, "build script must invoke the shared builtin Skill bundler");
    assert.ok(historyPackage >= 0, "build script must stage the ModelScope history package");
    assert.ok(pandocPackage >= 0, "build script must stage the pinned Pandoc package");
    assert.ok(manifest > bundle, "builtin Skills must be materialized before the runtime manifest is written");
    assert.ok(manifest > historyPackage, "history sample metadata must be staged before the runtime manifest is written");
    assert.ok(manifest > pandocPackage, "Pandoc must be staged before the runtime manifest is written");
    assert.match(source, /builtin-sources\.yaml/);
    assert.match(source, /builtin-skills\.lock\.json/);
    assert.match(source, /--catalog-only/);
    assert.match(source, /featured-sources/);
    assert.match(source, /featured-output/);
  }
  assert.match(darwin, /remove_generated_path "\$\{RUNTIME_ROOT\}\/builtin-skills"/);
  assert.match(windows, /Remove-GeneratedPath \(Join-Path \$runtimeRoot 'builtin-skills'\)/);
  assert.match(windows, /Remove-GeneratedPath \(Join-Path \$runtimeRoot 'featured-skills'\)/);
  assert.match(darwin, /--exclude "skills\/\.runtime"/);
  assert.match(darwin, /remove_generated_path "\$\{app_root\}\/skills\/\.runtime"/);
  for (const category of ["research", "review", "search"]) {
    assert.match(darwin, new RegExp(`--exclude "skills/${category}"`));
    assert.match(windows, new RegExp(`skills\\\\${category}`));
  }
  for (const directory of ["docs", "tests", ".github"]) {
    assert.match(darwin, new RegExp(`--exclude "/${directory.replace(".", "\\.")}"`));
    assert.match(windows, new RegExp(`Join-Path \\$repoRoot '${directory.replace(".", "\\.")}'`));
  }
  assert.match(darwin, /--exclude "skills\/featured"/);
  assert.match(windows, /skills\\featured/);
  for (const testDirectory of ["test", "tests", "testdata", "__snapshots__"]) {
    assert.match(darwin, new RegExp(`--exclude "${testDirectory}"`));
    assert.match(windows, new RegExp(`'${testDirectory}'`));
  }
  for (const testFile of ["*_test.go", "test_*.py", "*.test.mjs", "*.test.tsx"]) {
    const escaped = testFile.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    assert.match(darwin, new RegExp(`--exclude "${escaped}"`));
    assert.match(windows, new RegExp(`'${escaped}'`));
  }
  for (const developmentFile of [".coverage", "README.md", "README.CN.md"]) {
    assert.match(darwin, new RegExp(developmentFile.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
    assert.match(windows, new RegExp(developmentFile.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  }
  assert.doesNotMatch(darwin, /--exclude "\/Makefile"/);
  assert.doesNotMatch(windows, /robocopy\.exe[^\r\n]*'Makefile'/);
  assert.match(darwin, /desktop runtime repo marker is required/);
  assert.match(darwin, /make_python_venv_relocatable/);
  assert.match(darwin, /assert_no_absolute_symlinks "\$\{RUNTIME_ROOT\}"/);
  assert.match(darwin, /python install --no-bin 3\.11\.15/);
  assert.match(darwin, /cpython-3\.11\.15-macos-\$\{PYTHON_ARCH\}-none\/bin\/python3\.11/);
  assert.doesNotMatch(darwin, /python find --managed-python/);
  assert.match(windows, /Desktop runtime repo marker Makefile is missing/);
  assert.match(windows, /skills\\\.runtime/);
  assert.match(darwin, /"\$\{ROOT\}\/" "\$\{RUNTIME_ROOT\}\/app\/"/);
  assert.match(windows, /robocopy\.exe \$repoRoot \$appRoot \/MIR/);
  assert.match(darwin, /RELEASE_BUILD.*true[\s\S]*remove_generated_path "\$\{app_root\}\/algorithm\/lazyllm"/);
  assert.match(windows, /\$releaseBuild[\s\S]*algorithm\\lazyllm/);
  assert.match(darwin, /RELEASE_BUILD.*!=.*true[\s\S]*git -C "\$\{ROOT\}" submodule update --init algorithm\/lazyllm/);
  assert.match(windows, /LAZYMIND_RELEASE_BUILD -ne 'true'[\s\S]*git\.exe.*submodule.*algorithm\/lazyllm/);
  assert.match(darwin, /--exclude "\/history-injection"/);
  assert.match(darwin, /--exclude "lazymind-history-injection\*\.zip"/);
  assert.match(windows, /\$excludedDirs = @\(\s*'node_modules',/);
  assert.match(windows, /Join-Path \$repoRoot 'history-injection'/);
  assert.match(windows, /lazymind-history-injection\*\.zip/);
});

test("Docker prepares history samples at runtime without coupling the Core image build to ModelScope", () => {
  const dockerfile = readFileSync(coreDockerfile, "utf8");
  const compose = readFileSync(dockerCompose, "utf8");
  const completedInitDependency = /history-injection-init:\r?\n\s+condition: service_completed_successfully/;
  assert.doesNotMatch(dockerfile, /history-injection-package/);
  assert.doesNotMatch(dockerfile, /COPY history-injection \/app\/history-injection/);
  assert.match(compose, /history-injection-init:/);
  assert.match(compose, /lazymind-algorithm:/);
  assert.match(compose, /\.\/scripts\/prepare_history_injection\.py:.*:ro/);
  assert.match(compose, /\.\/desktop\/history-injection-package\.json:.*:ro/);
  assert.match(compose, /LAZYMIND_HISTORY_INJECTION_ROOT: \/var\/lib\/lazymind\/uploads\/\.history-injection\/bundles/);
  assert.match(compose, completedInitDependency);
  assert.match(compose.replace(/\r?\n/g, "\r\n"), completedInitDependency);
});

test("The optional Docker Assistant Bridge builds a native Windows executable", () => {
  const source = readFileSync(rootMakefile, "utf8");

  assert.match(source, /ifeq \(\$\(OS\),Windows_NT\)[\s\S]*LAZYMIND_CLI_FILENAME := lazymind\.exe/);
  assert.match(source, /HOST_GOOS := windows/);
  assert.match(source, /PROCESSOR_ARCHITEW6432[\s\S]*PROCESSOR_ARCHITECTURE/);
  assert.match(source, /_HOST_DOCKER_PREFIX := MSYS_NO_PATHCONV=1/);
  assert.match(source, /\$\(_HOST_DOCKER_USER_FLAG\)[\s\S]*GOOS="\$\(HOST_GOOS\)"/);
  assert.match(source, /local\/build\/bin\/\$\(LAZYMIND_CLI_FILENAME\)/);
  for (const target of ["up", "up-build", "down"]) {
    const recipe = source.split(new RegExp(`^${target}:[^\n]*`, "m"))[1].split(/^\S/m)[0];
    assert.doesNotMatch(recipe, /assistant-bridge-|_COMPOSE_ASSISTANT_COMMAND\) (?:start|stop)/);
    if (target === "down") {
      assert.doesNotMatch(recipe, /_COMPOSE_ASSISTANT_COMMAND/);
    } else {
      assert.match(recipe, /_COMPOSE_ASSISTANT_COMMAND\) publish.*\|\| true/);
    }
  }
});

test("The optional WSL launcher starts a native Windows Assistant Bridge", () => {
  const source = readFileSync(rootMakefile, "utf8");
  const launcher = readFileSync(windowsAssistantBridgeScript, "utf8");
  const composeLauncher = readFileSync(path.join(path.dirname(rootMakefile), "local/scripts/assistant-bridge-compose.sh"), "utf8");

  assert.match(source, /HOST_IS_WSL[\s\S]*WSL_INTEROP[\s\S]*WSL_DISTRO_NAME/);
  assert.match(source, /else ifeq \(\$\(HOST_IS_WSL\),1\)[\s\S]*LAZYMIND_CLI_FILENAME := lazymind\.exe/);
  assert.match(source, /else ifeq \(\$\(HOST_IS_WSL\),1\)[\s\S]*HOST_GOOS := windows/);
  assert.match(source, /_HOST_GO_BUILD := CGO_ENABLED=0 GOOS="\$\(HOST_GOOS\)" GOARCH="\$\(HOST_GOARCH\)" \$\(GO\)/);
  assert.match(source, /\$\(_HOST_GO_BUILD\) build/);
  assert.match(source, /sh local\/scripts\/assistant-bridge-compose\.sh/);
  assert.match(composeLauncher, /exec sh local\/scripts\/assistant-bridge-wsl\.sh "\$action"/);
  assert.match(launcher, /LOCALAPPDATA[\s\S]*LazyMind\\assistant-bridge/);
  assert.match(launcher, /Copy-Item[\s\S]*Move-Item[\s\S]*assistant', 'start/);
  assert.match(launcher, /Remove-Item Env:LAZYMIND_HOME/);
});

test("generates a multi-resolution Windows ICO from the macOS icon", () => {
  const root = mkdtempSync(path.join(os.tmpdir(), "lazymind-icon-"));
  try {
    const output = path.join(root, "LazyMind.ico");
    execFileSync(process.execPath, [iconScript, icnsSource, output]);
    const ico = readFileSync(output);
    assert.equal(ico.readUInt16LE(0), 0);
    assert.equal(ico.readUInt16LE(2), 1);
    assert.equal(ico.readUInt16LE(4), 4);
    assert.deepEqual(
      [0, 1, 2, 3].map((index) => ico.readUInt8(6 + index * 16) || 256),
      [32, 64, 128, 256],
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("normalizes shared desktop release tags to standard SemVer", async () => {
  const { normalizeReleaseTag } = await import(pathToFileURL(releaseVersionScript).href);
  assert.deepEqual(normalizeReleaseTag("v1.2.3a2"), {
    releaseTag: "v1.2.3a2",
    packageVersion: "1.2.3-alpha.2",
    artifactVersion: "1.2.3-alpha.2",
  });
  assert.equal(normalizeReleaseTag("1.2.3b4").packageVersion, "1.2.3-beta.4");
  assert.equal(normalizeReleaseTag("v1.2.3rc1").packageVersion, "1.2.3-rc.1");
  assert.equal(normalizeReleaseTag("v1.2.3-alpha.2").packageVersion, "1.2.3-alpha.2");
  assert.equal(normalizeReleaseTag("v1.2.3").packageVersion, "1.2.3");
  assert.throws(() => normalizeReleaseTag("release-1.2"), /Unsupported release tag/);
});

test("Windows installer accepts development and release package versions", () => {
  const source = readFileSync(path.join(scriptsDir, "build-windows-x64.ps1"), "utf8");
  const packageJson = JSON.parse(readFileSync(electronPackage, "utf8"));
  const match = source.match(/\[string\]\$package\.version -notmatch '([^']+)'/);
  assert.ok(match, "missing Windows installer package version validation");

  const versionPattern = new RegExp(match[1]);
  for (const version of [
    packageJson.version,
    "1.2.3",
    "1.2.3-alpha.2",
    "1.2.3-beta.4",
    "1.2.3-rc.1",
    "1.2.3-preview",
    "1.2.3-preview.1+build.7",
  ]) {
    assert.match(version, versionPattern);
  }
  assert.doesNotMatch("v1.2.3", versionPattern);
  assert.doesNotMatch("1.2", versionPattern);
});

test("Windows installer builds and checks the maintenance helper as a GUI executable", () => {
  const source = readFileSync(windowsBuildScript, "utf8");
  const helper = source.split(/\r?\n/).find(line => line.includes("cmd\\installer-maintenance'"));
  assert.match(helper ?? "", /Build-GoBinary .*'lazymind-installer-maintenance\.exe'.* -WindowsGUI\s*$/);

  const packaging = source.split("function Invoke-WindowsPackagingWithRetry")[1].split("for ($attempt")[0];
  assert.match(
    packaging,
    /if \(\$Target -eq 'nsis'\) \{\s*Assert-WindowsGUISubsystem \(Join-Path \$env:LAZYMIND_DESKTOP_INSTALLER_RESOURCES 'lazymind-installer-maintenance\.exe'\)/,
  );
});

test("Windows installer force-stops LazyMind before invoking an old uninstaller", () => {
  const source = readFileSync(installerScript, "utf8");
  const check = nsisMacro(source, "customCheckAppRunning");

  assert.match(
    check,
    /InitPluginsDir[\s\S]*File \/oname=\$PLUGINSDIR\\lazymind-installer-maintenance\.exe[\s\S]*check-stopped --install-dir "\$INSTDIR"/,
    "the app-running hook must initialize its own helper before the silent-uninstall check",
  );
  assert.match(check, /\$0 == 10[\s\S]*force-stop --install-dir "\$INSTDIR"[\s\S]*Goto LMCheckStopped/);
  assert.doesNotMatch(check, /MB_RETRYCANCEL|LMCloseApp/);
  assert.match(source, /LangString LMProcessScanFailed[\s\S]*LangString LMForceStopFailed/);
});

test("Windows uninstall data purge requires an explicit choice and never runs for an update", () => {
  const source = readFileSync(installerScript, "utf8");
  const install = nsisMacro(source, "customInstall");
  const uninstallInit = nsisMacro(source, "customUnInit");
  const remove = nsisMacro(source, "customRemoveFiles");
  const uninstall = nsisMacro(source, "customUnInstall");

  assert.match(install, /purge-local-data --install-dir "\$INSTDIR"/);
  assert.match(uninstallInit, /StrCpy \$UninstallDataChoice "keep"/, "ordinary silent uninstall must default to keeping data");
  assert.match(
    uninstallInit,
    /\$\{GetOptions\} \$0 "--purge-lazymind-local-data" \$1\s+\$\{IfNot\} \$\{Errors\}\s+\$\{IfNot\} \$\{isUpdated\}\s+StrCpy \$UninstallDataChoice "purge"/,
    "an explicit silent purge flag must not become a purge when /S --updated is also present",
  );
  assert.match(source, /\$\{NSD_Check\} \$UninstallKeepRadio/, "interactive uninstall must default to keeping data");
  assert.match(remove, /remove-program --install-dir "\$INSTDIR"/);
  assert.match(remove, /\$\{ElseIf\} \$UninstallDataChoice == "purge"\s+StrCpy \$7 '\$7 --purge'/);
  assert.match(uninstall, /verify-uninstalled/);
  assert.doesNotMatch(uninstall, /purge-local-data/);
});

test("Windows uninstall records helper failures in the collected diagnostics", () => {
  const source = readFileSync(installerScript, "utf8");
  const workflow = readFileSync(windowsWorkflow, "utf8");
  const log = nsisMacro(source, "LMLogUninstallFailure");
  assert.match(workflow, /Join-Path \$env:TEMP "LazyMind"/);
  assert.match(log, /GetFileAttributesW[\s\S]*IntOp \$R9 \$R9 & 0x410[\s\S]*\$R9 == 16/);
  assert.match(log, /GetTempFileName \$R8 "\$TEMP\\LazyMind"[\s\S]*FileOpen \$R9 "\$R8" w/);
  assert.match(log, /FileWriteUTF16LE \/BOM .*\$\{PHASE\}.*\$0.*\$1[\s\S]*Rename "\$R8" "\$R8\.log"/);
  for (const [hook, command] of [
    ["customUnInit", "plan-uninstall"],
    ["customRemoveFiles", "remove-program"],
    ["LMUnregisterStandaloneUninstall", "unregister-uninstall"],
    ["customUnInstall", "verify-uninstalled"],
  ]) {
    assert.match(nsisMacro(source, hook), new RegExp(`\\$\\{If\\} \\$0 != 0\\s+!insertmacro LMLogUninstallFailure ${command}\\s+MessageBox`));
  }
});

test("Windows silent installation refreshes the shortcut target after resolving App", () => {
  const source = readFileSync(installerScript, "utf8");
  const checkAppRunning = source.split("!macro customCheckAppRunning")[1].split("!macroend")[0];
  assert.match(checkAppRunning, /Call LMPrepareInstall\s+StrCpy \$appExe "\$INSTDIR\\\$\{APP_EXECUTABLE_FILENAME\}"/);
});

test("Windows installer replaces legacy uninstallers with the fixed embedded uninstaller", () => {
  const source = readFileSync(installerScript, "utf8");
  const init = nsisMacro(source, "customInit");
  const check = nsisMacro(source, "customCheckAppRunning");
  const versionCheck = source.match(/^\s*Function LMCheckInstalledVersion\s*\r?\n([\s\S]*?)^\s*FunctionEnd\b/m)?.[1] ?? "";

  assert.match(
    init,
    /File \/oname=\$PLUGINSDIR\\lazymind-upgrade-uninstaller\.exe "\$\{UNINSTALLER_OUT_FILE\}"/,
  );
  assert.match(init, /^\s*Call LMCheckInstalledVersion\s*$/m);
  assert.match(versionCheck, /ReadRegStr \$LegacyUninstallString HKCU "\$\{UNINSTALL_REGISTRY_KEY\}" "UninstallString"/);
  assert.match(
    check,
    /LMProcessCheckDone:[\s\S]*!ifndef BUILD_UNINSTALLER[\s\S]*\$LegacyUninstallString != ""[\s\S]*\$InstalledVersion != ""[\s\S]*CopyFiles \/SILENT "\$UpgradeUninstaller" "\$INSTDIR\\\$\{UNINSTALL_FILENAME\}"/,
    "the compatibility replacement must run only in the installer after process cleanup",
  );
  assert.match(
    check,
    /WriteRegStr HKCU "\$\{UNINSTALL_REGISTRY_KEY\}" "UninstallString" '\"\$INSTDIR\\\$\{UNINSTALL_FILENAME\}\"'/,
    "stale uninstall registrations must be redirected to the repaired uninstaller",
  );
  assert.match(check, /ReadRegStr \$0 HKCU "\$\{UNINSTALL_REGISTRY_KEY\}" "UninstallString"[\s\S]*LMUpgradeRepairFailed/);
  assert.match(check, /LMUpgradeRepairFailed[\s\S]*SetErrorLevel 8/);
});

test("Windows installer diagnoses paths and does not roll back when warmup fails", () => {
  const source = readFileSync(installerScript, "utf8");
  const init = nsisMacro(source, "customInit");
  const install = nsisMacro(source, "customInstall");

  assert.match(
    init,
    /preflight --install-dir "\$INSTDIR" --temp-dir "\$TEMP" --minimum-free-space-mb \$\{LAZYMIND_MIN_FREE_SPACE_MB\} --maximum-relative-path-length \$\{LAZYMIND_MAX_RELATIVE_PATH_LENGTH\}/,
  );
  assert.match(
    install,
    /\$InstallTypeChoice == "full"[\s\S]*ExecWait[^\n]+--installer-warmup --timeout-seconds 1800[^\n]+\$3[\s\S]*LMWarmupCheckStopped:[\s\S]*check-stopped --install-dir "\$INSTDIR"/,
  );
  assert.match(install, /Starting Electron installer warmup \(timeout=1800s\)/);
  assert.match(install, /installer-nsis\.log[\s\S]*Starting Electron installer warmup/);
  assert.match(install, /Electron installer warmup returned exit code \$3/);
  assert.match(
    install,
    /\$0 == 10[\s\S]*force-stop --install-dir "\$INSTDIR"[\s\S]*Goto LMWarmupCheckStopped/,
  );
  assert.match(install, /\$4 == 1[\s\S]*StrCpy \$3 4[\s\S]*\$3 != 0/);
  assert.doesNotMatch(install, /MB_ABORTRETRYIGNORE|SetErrorLevel 4/);
  assert.match(install, /installation will continue/);
});

test("Windows installer offers simple and full installation modes", () => {
  const source = readFileSync(installerScript, "utf8");
  const init = nsisMacro(source, "customInit");
  const pages = nsisMacro(source, "customPageAfterChangeDir");
  const install = nsisMacro(source, "customInstall");

  assert.match(source, /LangString LMSimpleInstall[^\n]+"Simple installation \(recommended\)"/);
  assert.match(source, /LangString LMSimpleInstall[^\n]+"简易安装（推荐）"/);
  assert.match(source, /LangString LMFullInstall[^\n]+"Full installation"/);
  assert.match(source, /LangString LMFullInstall[^\n]+"完整安装"/);
  assert.match(init, /StrCpy \$InstallTypeChoice "simple"/);
  assert.match(init, /--full-install[\s\S]*StrCpy \$InstallTypeChoice "full"/);
  assert.match(init, /--simple-install[\s\S]*StrCpy \$InstallTypeChoice "simple"/);
  assert.match(pages, /PageCallbacks LMInstallTypePageCreate LMInstallTypePageLeave/);
  assert.match(install, /\$InstallTypeChoice == "full"[\s\S]*--installer-warmup/);
  assert.match(install, /Simple installation selected; bundled Python will be prepared on first launch/);
});

test("Windows CI treats branches as non-tags without leaking git probe failures", () => {
  const source = readFileSync(windowsWorkflow, "utf8");

  assert.match(source, /REQUESTED_REF\.StartsWith\('refs\/tags\/'\)/);
  assert.match(source, /EXPLICIT_REF -and -not \$env:REQUESTED_REF\.StartsWith\('refs\/'\)/);
  assert.match(source, /is_tag=\$\(\$isTag\.ToString\(\)\.ToLowerInvariant\(\)\)/);
  assert.match(source, /exit 0/);
  assert.match(source, /git submodule update --init algorithm\/lazyllm/);
  assert.doesNotMatch(source, /git submodule update --init --recursive/);
  assert.match(source, /resolve-release-version\.mjs/);
  assert.match(source, /os: windows-2022[\s\S]*install_arguments: "\/S --simple-install"[\s\S]*verify_installer_warmup: false[\s\S]*smoke_timeout_ms: 1800000/);
  assert.match(source, /os: windows-2025[\s\S]*install_arguments: "\/S --full-install"[\s\S]*verify_installer_warmup: true[\s\S]*smoke_timeout_ms: 300000/);
  assert.match(source, /workflow_call:/);
  assert.doesNotMatch(source, /^  push:/m);
  assert.match(source, /permissions:\s*\n\s*contents:\s*read/);
  assert.match(source, /artifact_name:\s*\$\{\{ steps\.package\.outputs\.artifact_name \}\}/);
  assert.match(source, /"artifact_name=\$outputName"/);
  assert.match(
    source,
    /name:\s*\$\{\{ needs\.build-windows-installer\.outputs\.artifact_name \}\}/,
  );
  assert.match(source, /name: Checkout\s*\n\s*id: checkout\s*\n\s*uses: actions\/checkout@v\d+\s*\n\s*with:\s*\n\s*ref: \$\{\{ steps\.pinned_source\.outputs\.commit \|\| env\.INSTALLER_SOURCE_OVERRIDE \|\| github\.sha \}\}/);
  assert.match(
    source,
    /test-windows-installer:[\s\S]*name: Checkout smoke test scripts[\s\S]*ref: \$\{\{ needs\.build-windows-installer\.outputs\.source_sha \}\}[\s\S]*name: Download the exact installer built above/,
  );
  assert.match(source, /Start-Process -FilePath \$env:INSTALLER_PATH -ArgumentList \$env:INSTALL_ARGUMENTS -Wait/);
  assert.match(source, /!matrix\.verify_installer_warmup \|\| steps\.installer_warmup\.outcome == 'success'/);
  assert.match(source, /DisplayVersion -ne \$env:EXPECTED_VERSION/);
  assert.match(source, /expectedProductVersion = "\$\(\$Matches\[1\]\)\.\$\(\$Matches\[2\]\)\.\$\(\$Matches\[3\]\)\.0"/);
  assert.match(source, /Start-Process -FilePath \$uninstaller -ArgumentList "\/S" -Wait/);
  assert.match(source, /RegistryView\]::Registry64[\s\S]*RegistryView\]::Registry32/);
  assert.match(source, /name: Upload installer diagnostics[\s\S]*if: always\(\)/);
  assert.doesNotMatch(source, /name: Run explicit Electron warmup/);
  assert.doesNotMatch(source, /steps\.warmup\.outcome/);
  assert.match(source, /name: Verify installer warmup result[\s\S]*startup-metrics-latest\.json/);
});

test("Windows NSIS installer uses electron-builder's default LZMA payload", () => {
  const source = readFileSync(electronBuilderConfig, "utf8");
  const packageJson = JSON.parse(readFileSync(electronPackage, "utf8"));
  const buildScript = readFileSync(path.join(scriptsDir, "build-windows-x64.ps1"), "utf8");
  const workflow = readFileSync(windowsWorkflow, "utf8");
  assert.doesNotMatch(source, /useZip\s*:/);
  assert.doesNotMatch(source, /signAndEditExecutable\s*:/);
  assert.match(source, /uninstallDisplayName:\s*"LazyMind"/);
  assert.match(packageJson.scripts["pack:win:x64"], /--publish never$/);
  assert.match(packageJson.scripts["pack:win:x64:installer"], /--publish never$/);
  assert.match(buildScript, /function Invoke-WindowsPackagingWithRetry/);
  assert.match(buildScript, /\[0-9A-Za-z-\]\+/, "development SemVer identifiers such as 0.3.0-dev must be accepted");
  assert.match(buildScript, /function Invoke-NativeWithRetry/);
  assert.match(buildScript, /maximumAttempts = 3/);
  assert.match(buildScript, /ELECTRON_CACHE/);
  assert.match(buildScript, /ELECTRON_BUILDER_CACHE/);
  assert.match(buildScript, /LAZYMIND_TRUSTED_LOCAL_MODE/);
  assert.match(buildScript, /--trusted-local-mode', \$trustedLocalMode/);
  assert.match(buildScript, /function New-DeferredPythonRuntimeStage/);
  assert.match(buildScript, /python-runtime\.zip/);
  assert.match(buildScript, /Add-Type -AssemblyName System\.IO\.Compression\s/);
  assert.match(buildScript, /robocopy\.exe \$runtimeRoot \$packagedRuntimeRoot[^\n]+\| Out-Null/);
  assert.match(buildScript, /CompressionLevel\]::NoCompression/);
  assert.match(buildScript, /LAZYMIND_DESKTOP_RUNTIME_STAGE = New-DeferredPythonRuntimeStage/);
  assert.match(buildScript, /LAZYMIND_DESKTOP_WINDOWS_LAUNCHER = \$desktopLauncherPath/);
  assert.match(buildScript, /cmd\\desktop-launcher'\) -WindowsGUI/);
  assert.match(buildScript, /win-unpacked\\LazyMindApp\.exe/);
  assert.match(buildScript, /'resume-installer' \{ Invoke-Doctor; Finalize-Desktop 'installer' \}/);
  assert.match(workflow, /Cache Electron and electron-builder downloads/);
  assert.match(workflow, /install_arguments: "\/S --full-install"/);
  assert.match(workflow, /Submodule checkout attempt \$attempt\/3 failed/);
  assert.match(workflow, /pnpm activation attempt \$attempt\/3 failed/);
  assert.match(workflow, /\$env:ELECTRON_RUN_AS_NODE = "1"/);
});

test("Windows packages route public launches through the sanitized native launcher", () => {
  const source = readFileSync(electronBuilderConfig, "utf8");

  assert.match(source, /function installWindowsDesktopLauncher\(context\)/);
  assert.match(source, /context\.electronPlatformName !== "win32"/);
  assert.match(source, /fs\.renameSync\(publicExecutable, electronExecutable\)/);
  assert.match(source, /fs\.copyFileSync\(windowsDesktopLauncher, publicExecutable, fs\.constants\.COPYFILE_EXCL\)/);
  assert.match(source, /electronExecutable = path\.join\(context\.appOutDir, "LazyMindApp\.exe"\)/);
  assert.match(source, /async function preparePackagedDesktop\(context\)[\s\S]*installWindowsDesktopLauncher\(context\)[\s\S]*await signAndStageEmbeddedRuntime\(context\)/);
  assert.match(source, /afterPack:\s*preparePackagedDesktop/);
});

test("Windows afterPack preserves Electron internally and installs the public launcher", () => {
  const root = mkdtempSync(path.join(os.tmpdir(), "lazymind-launcher-pack-"));
  try {
    const runtime = path.join(root, "runtime");
    const appOut = path.join(root, "win-unpacked");
    const launcher = path.join(root, "launcher.exe");
    mkdirSync(runtime, { recursive: true });
    mkdirSync(appOut, { recursive: true });
    writeFileSync(launcher, "launcher");
    writeFileSync(path.join(appOut, "LazyMind.exe"), "electron");
    execFileSync(process.execPath, [
      "-e",
      `const [configPath, appOut] = process.argv.slice(1);
       const config = require(configPath);
       config.afterPack({
         electronPlatformName: "win32",
         appOutDir: appOut,
         packager: { appInfo: { productFilename: "LazyMind" } },
       }).catch((error) => { console.error(error); process.exit(1); });`,
      electronBuilderConfig,
      appOut,
    ], {
      env: {
        ...process.env,
        LAZYMIND_DESKTOP_RUNTIME_STAGE: runtime,
        LAZYMIND_DESKTOP_WINDOWS_LAUNCHER: launcher,
      },
    });
    assert.equal(readFileSync(path.join(appOut, "LazyMind.exe"), "utf8"), "launcher");
    assert.equal(readFileSync(path.join(appOut, "LazyMindApp.exe"), "utf8"), "electron");
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("macOS distribution build signs packages while CI owns notarization sequencing", () => {
  const source = readFileSync(darwinBuildScript, "utf8");
  const builderSource = readFileSync(electronBuilderConfig, "utf8");
  const packageJson = JSON.parse(readFileSync(electronPackage, "utf8"));
  const workflow = readFileSync(macosWorkflow, "utf8");
  assert.match(workflow, /on:\s*\n\s*workflow_call:/);
  assert.match(workflow, /workflow_dispatch:/);
  assert.doesNotMatch(workflow, /push:\s*\n\s*tags:/);
  assert.match(workflow, /permissions:\s*\n\s*contents:\s*read/);
  assert.match(workflow, /name: Validate tag and set desktop version[\s\S]*resolve-release-version\.mjs/);
  assert.doesNotMatch(workflow, /pythonPrerelease|prereleaseNames/);
  assert.match(source, /PACKAGE_KIND=.*zip/);
  assert.match(source, /SIGNING_MODE=.*adhoc/);
  assert.match(source, /LAZYMIND_TRUSTED_LOCAL_MODE/);
  assert.match(source, /--trusted-local-mode "\$\{TRUSTED_LOCAL_MODE\}"/);
  assert.match(source, /cmd\/desktop-launcher/);
  assert.match(source, /LAZYMIND_DESKTOP_MAC_LAUNCHER="\$\{DESKTOP_LAUNCHER\}"/);
  assert.doesNotMatch(source, /notarytool submit/);
  assert.match(source, /Authority=Developer ID Application:/);
  assert.match(source, /signature_info="\$\(codesign -dv --verbose=4/);
  assert.doesNotMatch(source, /codesign -dv[^\n]*\|\s*grep -q/);
  assert.match(source, /verify_runtime_code_signatures "\$\{APP_PATH\}\/Contents\/Resources\/runtime"/);
  assert.match(packageJson.scripts["dist:mac:arm64"], /--publish never$/);
  assert.match(builderSource, /await splitPythonComponents\(runtimeRoot\);\s+if \(macSigningMode === "none"\) return/);
  assert.match(builderSource, /await Promise\.all\(workers\);[\s\S]*await splitPythonComponents\(runtimeRoot\);\s+stageEmbeddedRuntime/);
  assert.match(builderSource, /function installMacDesktopLauncher\(context\)/);
  assert.match(builderSource, /electronExecutable = path\.join\(executableDirectory, "LazyMindApp"\)/);
  assert.match(builderSource, /fs\.copyFileSync\(macDesktopLauncher, publicExecutable, fs\.constants\.COPYFILE_EXCL\)/);
  assert.match(builderSource, /installMacDesktopLauncher\(context\)/);
  assert.match(workflow, /ELECTRON_RUN_AS_NODE=1 LAZYMIND_DESKTOP_RUNTIME_ROOT/);
  assert.match(workflow, /removed inherited ELECTRON_RUN_AS_NODE/);
  assert.match(builderSource, /afterPack:\s*preparePackagedDesktop/);
  assert.match(builderSource, /preparePackagedDesktop[\s\S]*await signAndStageEmbeddedRuntime\(context\)/);
  assert.match(builderSource, /afterSign:\s*restoreRuntimeAndFinalizeSignature/);
  assert.match(
    builderSource,
    /if \(context\.electronPlatformName !== "darwin"\)/,
  );
  assert.match(
    builderSource,
    /context\.electronPlatformName !== "darwin" \|\| macSigningMode !== "developer-id"/,
  );
  assert.match(builderSource, /macSigningMode === "developer-id" \? undefined : null/);
  assert.match(builderSource, /fs\.renameSync\(runtimeRoot, stagedRuntime\)/);
  assert.match(builderSource, /fs\.renameSync\(staged\.stagedRuntime, staged\.runtimeRoot\)/);
  assert.doesNotMatch(builderSource, /notarytool[\s\S]*submit/);
  assert.match(builderSource, /notarize:\s*false/);
  assert.match(builderSource, /sign:\s*macSigningMode === "developer-id"/);
  assert.doesNotMatch(builderSource, /signIgnore:/);
  assert.match(builderSource, /await adhocSignAppBundle\(appPath\)/);
  assert.doesNotMatch(source, /codesign --force --deep --sign - "\$\{APP_PATH\}"/);
  assert.doesNotMatch(source, /notarytool submit[\s\S]*--wait/);
  assert.doesNotMatch(source, /stapler staple/);
  for (const privatePath of ["/.env", "/.lazymind-local", "/data", "/volumes", "/local/config.env"]) {
    assert.match(source, new RegExp(`--exclude "${privatePath.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}"`));
  }
});

test("macOS CI requires credentials only for official LazyAGI releases", () => {
  const source = readFileSync(macosWorkflow, "utf8");

  for (const secret of [
    "MAC_CSC_LINK",
    "MAC_CSC_KEY_PASSWORD",
    "APPLE_ID",
    "APPLE_APP_SPECIFIC_PASSWORD",
    "APPLE_TEAM_ID",
  ]) {
    assert.match(source, new RegExp(`secrets\\.${secret}`));
  }
  assert.match(source, /ulimit -n "\$\{target_open_files\}"/);
  assert.match(source, /actual_open_files < 8192/);
  assert.match(
    source,
    /name: Validate release signing and notarization inputs\s*\n\s*if: steps\.release\.outputs\.official_release == 'true'/,
  );
  assert.match(
    source,
    /LAZYMIND_DESKTOP_SIGNING_MODE: \$\{\{ steps\.release\.outputs\.official_release == 'true' && 'developer-id' \|\| 'adhoc' \}\}/,
  );
  assert.match(
    source,
    /CSC_LINK: \$\{\{ steps\.release\.outputs\.official_release == 'true' && secrets\.MAC_CSC_LINK \|\| '' \}\}/,
  );
  assert.match(source, /SIGNING_MODE: \$\{\{ inputs\.signing_mode/);
  assert.match(source, /OFFICIAL_REPOSITORY: .*github\.repository == 'LazyAGI\/LazyMind'/);
  assert.match(source, /official_release=true/);
  assert.match(source, /Non-official build: using ad-hoc signing and skipping notarization/);
  assert.match(source, /name: Submit app ZIP for notarization\s*\n\s*if: steps\.release\.outputs\.official_release == 'true'/);
  assert.match(source, /name: Submit DMG for notarization\s*\n\s*if: steps\.release\.outputs\.official_release == 'true'/);
  assert.match(source, /if: steps\.release\.outputs\.official_release != 'true'[\s\S]*name: \$\{\{ steps\.package\.outputs\.development_artifact_name \}\}/);
  assert.match(source, /Skipping DMG container signature verification for non-official build/);
  assert.match(source, /name: \$\{\{ steps\.final_package\.outputs\.artifact_name \}\}/);
  assert.match(source, /git submodule update --init algorithm\/lazyllm/);
  assert.doesNotMatch(source, /git submodule update --init --recursive/);
});

test("macOS CI notarizes ZIP then DMG and fails when notarization times out", () => {
  const buildWorkflow = readFileSync(macosWorkflow, "utf8");

  assert.match(buildWorkflow, /name:\s*Submit app ZIP for notarization/);
  assert.match(buildWorkflow, /notarytool submit "\$\{zip_path\}"/);
  assert.match(buildWorkflow, /--leave-running true/);
  assert.match(buildWorkflow, /name:\s*Start asynchronous packaged runtime cleanup[\s\S]*pkill -9 -f "\$\{app_executable\}"[\s\S]*nohup env/);
  assert.ok(
    buildWorkflow.indexOf("name: Submit app ZIP for notarization") <
      buildWorkflow.indexOf("name: Start asynchronous packaged runtime cleanup"),
  );
  assert.match(buildWorkflow, /name:\s*Wait up to 30 minutes for app ZIP notarization/);
  assert.match(buildWorkflow, /ZIP notarization is still in progress[\s\S]*exit 1/);
  assert.match(buildWorkflow, /name:\s*Require accepted app ZIP notarization/);
  assert.match(buildWorkflow, /name:\s*Staple accepted app ticket/);
  assert.match(buildWorkflow, /dist:mac:arm64:prepackaged/);
  assert.match(buildWorkflow, /name:\s*Submit DMG for notarization/);
  assert.match(buildWorkflow, /notarytool submit "\$\{NOTARIZATION_DMG\}"/);
  assert.match(buildWorkflow, /\.notarization\.dmg/);
  assert.match(buildWorkflow, /\.unnotarized\.dmg/);
  assert.doesNotMatch(buildWorkflow, /LazyMind-macos-arm64-pending/);
  assert.doesNotMatch(buildWorkflow, /LazyMind-macos-notarization-submission/);
  assert.match(buildWorkflow, /git show-ref --verify --quiet "refs\/tags\/\$\{REQUESTED_REF\}"/);
  assert.match(buildWorkflow, /tag_commit=.*git rev-parse "refs\/tags\/\$\{tag_candidate\}\^\{commit\}"/);
  assert.doesNotMatch(buildWorkflow, /path:[^\n]*LazyMind-darwin-arm64\.zip/);
  assert.match(buildWorkflow, /resolve-release-version\.mjs/);
  assert.match(buildWorkflow, /name:\s*Wait up to 30 minutes for DMG notarization/);
  assert.match(buildWorkflow, /deadline="\$\(\( started_at \+ 1800 \)\)"/);
  assert.match(buildWorkflow, /sleep 30/);
  assert.match(buildWorkflow, /DMG notarization is still in progress after 30 minutes[\s\S]*exit 1/);
  assert.match(buildWorkflow, /name:\s*Require accepted DMG notarization/);
  assert.match(buildWorkflow, /name:\s*Upload rejected app ZIP notarization diagnostics/);
  assert.match(buildWorkflow, /name:\s*Upload rejected DMG notarization diagnostics/);
  assert.match(buildWorkflow, /zip-notarization-log\.json/);
  assert.match(buildWorkflow, /dmg-notarization-log\.json/);
  assert.equal(buildWorkflow.match(/retry_stapler\(\) \{/g)?.length, 2);
  assert.equal(buildWorkflow.match(/for attempt in 1 2 3 4 5; do/g)?.length, 2);
  assert.match(buildWorkflow, /retry_stapler staple "\$\{app_path\}"/);
  assert.match(buildWorkflow, /retry_stapler validate "\$\{app_path\}"/);
  assert.match(buildWorkflow, /stapler staple "\$\{final_path\}"/);
  assert.match(buildWorkflow, /stapler validate "\$\{final_path\}"/);
  assert.doesNotMatch(buildWorkflow, /^  test-macos-installer:/m);
  assert.match(buildWorkflow, /name:\s*Install application from DMG/);
  assert.match(buildWorkflow, /name:\s*Run installed application smoke/);
  assert.match(
    buildWorkflow,
    /name:\s*Run installed application smoke[\s\S]*LAZYMIND_DESKTOP_RUNTIME_ROOT="\$\{smoke_root\}" node \.ci-tools\/desktop\/scripts\/packaged-app-smoke\.mjs/,
  );
  assert.doesNotMatch(buildWorkflow, /gh release (?:create|upload)/);
  assert.match(buildWorkflow, /name:\s*Verify packaged runtime cleanup after artifact upload/);
  assert.match(buildWorkflow, /LAZYMIND_PROCESS_COMPOSE_DOWN_TIMEOUT=1s/);
  assert.ok(
    buildWorkflow.indexOf("name: Upload final notarized installer") <
      buildWorkflow.indexOf("name: Verify packaged runtime cleanup after artifact upload"),
  );
  assert.doesNotMatch(buildWorkflow, /name:\s*Report step timings/);
});

test("desktop release builds each platform once and publishes only after both pass", () => {
  const source = readFileSync(desktopReleaseWorkflow, "utf8").replace(/\r\n/g, "\n");

  assert.match(source, /push:\s*\n\s*tags:\s*\n\s*- "v\*"/);
  assert.match(source, /macos:[\s\S]*uses: \.\/\.github\/workflows\/macos-installer\.yml/);
  assert.match(source, /windows:[\s\S]*uses: \.\/\.github\/workflows\/windows-installer\.yml/);
  assert.match(source, /release:[\s\S]*needs:\s*\n\s*- macos\s*\n\s*- windows/);
  assert.match(source, /release:[\s\S]*permissions:[\s\S]*contents: write/);
  assert.match(source, /GH_REPO: \$\{\{ github\.repository \}\}/);
  assert.match(source, /name: Download tested macOS installer/);
  assert.match(source, /name: Download tested Windows installer/);
  assert.match(source, /gh release create/);
  assert.match(source, /gh release upload/);
  assert.match(source, /gh release delete-asset/);
  assert.match(source, /gh release view .*--json assets/);
  assert.ok(
    source.indexOf("gh release upload") < source.indexOf("gh release delete-asset"),
    "new release assets must be uploaded before stale assets are deleted",
  );
  assert.match(source, /--prerelease/);
  assert.match(source, /printf '%s  %s\\n'.*basename/);
  assert.doesNotMatch(source, /sha256sum "\$\{dmg_files\[0\]\}" "\$\{exe_files\[0\]\}" \| tee/);
});

test("installer workflows launch the packaged application before publishing", () => {
  const macosSource = readFileSync(macosWorkflow, "utf8");
  const windowsSource = readFileSync(windowsWorkflow, "utf8");
  for (const source of [macosSource, windowsSource]) {
    assert.match(source, /packaged-app-smoke\.mjs/);
  }
  assert.match(macosSource, /--timeout-ms 300000/);
  assert.match(windowsSource, /--timeout-ms \$\{\{ matrix\.smoke_timeout_ms \}\}/);
  assert.match(macosSource, /LAZYMIND_DESKTOP_RUNTIME_ROOT=/);
  assert.ok(
    windowsSource.indexOf("packaged-app-smoke.mjs") < windowsSource.indexOf("$uninstall = Start-Process"),
  );
});

test("packaged macOS app runs installation warmup once before its normal window", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(
    source,
    /runMacInstallationWarmupIfNeeded\(\)\.then\(\s*\(\) => \{\s*frontendOpeningAllowed = true;\s*if \(windowHiddenByUser\) \{\s*return undefined;\s*\}\s*return showActiveWindow\(\)/,
  );
  assert.match(
    source,
    /await runInstallerWarmup\(\);\s*markMacWarmupCompleted/,
    "warmup must only be marked complete after the shared lifecycle succeeds",
  );
});

test("macOS first-launch warmup shows preparation UI instead of only a Dock icon", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(
    source,
    /function createInstallationWarmupWindow\(\)[\s\S]*new BrowserWindow\(browserWindowOptions\(true\)\)[\s\S]*loadURL\(`data:text\/html/,
  );
  assert.match(
    source,
    /runMacInstallationWarmupIfNeeded\(\)[\s\S]*createInstallationWarmupWindow\(\)[\s\S]*runInstallerWarmup\(\)[\s\S]*disposeInstallationWarmupWindow/,
  );
});

test("Desktop startup shows real bundled Python progress and transient Windows lock retries", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(
    source,
    /event\?\.event === "phase\.progress" && event\?\.phase === "python-payload"[\s\S]*completedFiles[\s\S]*totalBytes/,
  );
  assert.match(source, /role="progressbar"[\s\S]*aria-label="Startup progress"/);
  assert.match(source, /function renderProgress\(progress\)[\s\S]*Extracting bundled Python/);
  assert.match(source, /Waiting for Windows to release Python files/);
  assert.match(source, /Reading bundled Python archive/);
  assert.match(source, /percent \+ "% · " \+ \(progress\.totalRoots/);
  assert.match(source, /const ratio = totalFiles > 0 \? completedFiles \/ totalFiles : 0/);
  assert.match(source, /const complete = totalFiles > 0 && completedFiles >= totalFiles/);
  assert.match(source, /Math\.min\(99, Math\.floor\(ratio \* 100\)\)/);
  assert.match(source, /style\.transform = "scaleX\("/);
  assert.doesNotMatch(source, /transition:\s*width/);
});

test("Desktop allows slow first-launch Chat rendering", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(source, /const rendererReadyTimeoutMs = 120 \* 1000;/);
  assert.match(source, /rendererReadyTimeoutMs \/ 1000/);
  assert.doesNotMatch(source, /did not render within 30 seconds/);
});

test("Desktop recreates a stuck hidden Chat renderer once after the full runtime is ready", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const start = source.indexOf("async function createWindow()");
  const end = source.indexOf('ipcMain.on("lazymind:renderer-ready"', start);
  const createWindow = source.slice(start, end);

  assert.ok(start >= 0 && end > start, "could not locate createWindow");
  assert.match(createWindow, /const runtimeReadyPromise = waitForRuntimeReady\(\)/);
  assert.match(createWindow, /waitForRendererWithRuntimeRecovery\(/);
  assert.match(createWindow, /recreating hidden frontend window once/);
  assert.match(createWindow, /shouldRecover:[\s\S]*!isQuitting[\s\S]*!windowHiddenByUser/);
  assert.doesNotMatch(createWindow, /app\.relaunch|runSidecar\("down"\)/);
});

test("Desktop warmup reports bundled history extraction before Core starts", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(source, /history-injection-payload/);
  assert.match(source, /Preparing sample conversations/);
  assert.match(source, /Downloading if needed, verifying and unpacking sample conversations/);
});

test("selected Desktop folders become dynamic allowed roots without confirmation or restart", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const start = source.indexOf('handleDesktopWork("lazymind:authorizeLocalFolders"');
  const end = source.indexOf('handleDesktopWork("lazymind:selectFolder"', start);
  const handler = source.slice(start, end);
  assert.ok(start >= 0 && end > start);
  assert.match(handler, /replaceFileWatcherAllowedRoots\([\s\S]*saveAccessState\([\s\S]*allowedRoots/);
  assert.doesNotMatch(handler, /showMessageBox/);
  assert.doesNotMatch(handler, /restartRuntimeAfterFolderAccessChange/);
});

test("Desktop waits for the previous runtime monitor to close before restarting", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const start = source.indexOf("function restartRuntimeAfterFolderAccessChange(");
  const end = source.indexOf("function logStartupContext()", start);
  const restart = source.slice(start, end);

  assert.ok(start >= 0 && end > start, "could not locate restartRuntimeAfterFolderAccessChange");
  assert.match(restart, /monitor\.once\("close", onClose\)/);
  assert.match(restart, /runtimeOwnershipHandoffTimeoutMs/);
  const downCall = 'runSidecar("down", [], { env: sidecarShutdownEnv() })';
  assert.ok(restart.includes(downCall));
  assert.ok(restart.indexOf('monitor.once("close", onClose)') < restart.indexOf(downCall));
  assert.ok(restart.indexOf(downCall) < restart.indexOf("detachRuntimeMonitor()"));
  assert.match(restart, /await Promise\.all\(\[runSidecar[\s\S]*monitorClosed\]\)/);
  assert.ok(restart.indexOf("await waitForRuntimeReady()") < restart.indexOf("window.webContents.reload()"));
});

test("Desktop discovery asks for consent before choosing roots and skips protected content folders", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const start = source.indexOf('handleDesktopWork("lazymind:chooseLocalDiscoveryRoots"');
  const end = source.indexOf('handleDesktopWork("lazymind:discoverLocalFolders"', start);
  const handler = source.slice(start, end);
  assert.ok(start >= 0 && end > start);
  assert.ok(
    handler.indexOf("showMessageBox") < handler.indexOf("showOpenDialog"),
    "discovery consent must be shown before the native directory picker",
  );
  assert.match(handler, /discoveryConsentGranted:\s*false/);
  assert.match(
    handler,
    /localFolderDiscoveryExcludedRoots\(\)[\s\S]*resolveExistingDirectories\(\s*collapseRoots\([\s\S]*containsPath\(excludedRoot, candidate\)/,
    "protected selections must be filtered before filesystem validation",
  );

  const excludedStart = source.indexOf("function localFolderDiscoveryExcludedRoots()");
  const excludedEnd = source.indexOf("function runtimeAllowedRoots", excludedStart);
  const excluded = source.slice(excludedStart, excludedEnd);
  for (const name of ["desktop", "documents", "downloads", "music", "pictures", "videos"]) {
    assert.match(excluded, new RegExp(`"${name}"`));
  }
});

test("Desktop does not create the Chat window after quitting or moving to background", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const start = source.indexOf("async function createWindow()");
  const end = source.indexOf('ipcMain.on("lazymind:renderer-ready"', start);
  assert.ok(start >= 0 && end > start, "could not locate createWindow");
  const createWindow = source.slice(start, end);

  assert.match(
    createWindow,
    /const status = await waitForDesktopHomeReady\(\);\s*if \(isQuitting\) return;\s*startAgentHost\(status\.config\.frontendPort\);\s*if \(windowHiddenByUser \|\| nextStartupWindow\.isDestroyed\(\)\) return;[\s\S]*startAttempt:[\s\S]*createHiddenRendererAttempt/,
    "quit and background state must be rechecked before creating the hidden Chat window",
  );
  assert.match(
    createWindow,
    /shouldRecover:\s*\(\) => !isQuitting && !windowHiddenByUser && !nextStartupWindow\.isDestroyed\(\)/,
    "quit and background state must prevent the one-time renderer recovery",
  );
});

test("Desktop renderer keeps Node disabled behind an isolated preload bridge", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(source, /contextIsolation:\s*true/);
  assert.match(source, /nodeIntegration:\s*false/);
  assert.match(source, /preload:\s*path\.join\(__dirname, "preload\.js"\)/);
  assert.match(
    source,
    /backgroundThrottling:\s*show/,
    "only hidden Chat windows need to bypass throttling during startup",
  );
  assert.match(
    source,
    /readyRendererAttempt\.window\.show\(\);\s*readyRendererAttempt\.window\.webContents\.setBackgroundThrottling\(true\)/,
    "production Chat must restore throttling after its initial show",
  );
  assert.match(
    source,
    /window\.show\(\);\s*window\.webContents\.setBackgroundThrottling\(true\)/,
    "development Chat must restore throttling after its initial show",
  );
});

test("Desktop clears stale frontend caches before opening a renderer", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(source, /await clearFrontendCaches\(session\.defaultSession/);
  assert.ok(
    source.indexOf("await clearFrontendCaches(session.defaultSession") < source.indexOf("return runMacInstallationWarmupIfNeeded()"),
    "frontend caches must be cleared before installation warmup or the main window loads",
  );
});

test("Desktop opens the home page from the sidecar readiness event with status polling as fallback", () => {
  const source = readFileSync(electronMainScript, "utf8");

  assert.match(
    source,
    /event\?\.event === "capability\.ready" && event\?\.capability === "home"[\s\S]*publishHomeReady\(Number\(event\.frontendPort\)\)/,
  );
  assert.match(
    source,
    /function waitForDesktopHomeReady\(\) \{[\s\S]*Promise\.race\(\[[\s\S]*waitForHomeReadySignal\(\),[\s\S]*waitForRuntimeReady\(\{ capability: "home" \}\)/,
  );
  assert.match(source, /const status = await waitForDesktopHomeReady\(\);[\s\S]*?startAgentHost\(status\.config\.frontendPort\)/);
  assert.match(source, /LAZYMIND_DESKTOP_OWNER_ORIGIN:[^\n]*desktopFrontendOrigin\(agentHostFrontendPort\)/);
});

test("Desktop always starts its local runtime with automatic port allocation", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(
    source,
    /LAZYMIND_LOCAL_PORTS_PINNED:\s*"false"/,
    "packaged Desktop must treat configured ports as preferences",
  );
  assert.match(
    source,
    /status\.config\?\.portResolutions[\s\S]*loggedPortResolutions\.has\(key\)[\s\S]*port moved:/,
    "resolved ports must be reported once in startup diagnostics",
  );
});

test("Desktop supervises the external Agent host until the application quits", () => {
  const source = readFileSync(electronMainScript, "utf8");
  assert.match(
    source,
    /function scheduleAgentHostRestart\(\)[\s\S]*isQuitting[\s\S]*setTimeout\([\s\S]*startAgentHost\(\)/,
    "an unexpected Agent host exit must schedule a bounded restart",
  );
  assert.match(
    source,
    /child\.once\("close"[\s\S]*scheduleAgentHostRestart\(\)/,
    "the Agent host close handler must enter supervision",
  );
  assert.match(
    source,
    /function beginFastQuit[\s\S]*clearTimeout\(agentHostRestartTimer\)[\s\S]*agentHostProcess\?\.stdin\.end\(\)/,
    "application shutdown must disable supervision before stopping the Agent host",
  );
  assert.match(
    source,
    /"assistant", "serve", "--desktop", "--owner-pid", String\(process\.pid\)[\s\S]*?stdio: \["pipe", "ignore", "pipe"\]/,
    "the Agent host must self-terminate if Desktop exits without running cleanup",
  );
});

test("Desktop close and quit destroy renderers while keeping the runtime resident", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const backgroundStart = source.indexOf("function enterBackgroundMode");
  const backgroundEnd = source.indexOf("function sameRuntimePath", backgroundStart);
  const backgroundMode = source.slice(backgroundStart, backgroundEnd);
  const windowsClosedStart = source.indexOf('app.on("window-all-closed"');
  const windowsClosedEnd = source.indexOf('app.on("before-quit"', windowsClosedStart);
  const windowsClosedHandler = source.slice(windowsClosedStart, windowsClosedEnd);

  assert.match(
    source,
    /function attachManagedClose\(window\)[\s\S]*event\.preventDefault\(\);\s*(?:void\s+)?enterBackgroundMode\("window close", \{ discoverable: true \}\)/,
    "window close must preserve a visible background entry on macOS and Windows",
  );
  assert.match(
    backgroundMode,
    /rendererReadyWait\?\.cancel\(\);[\s\S]*window\.removeAllListeners\("close"\);[\s\S]*window\.destroy\(\)/,
    "both background modes must destroy renderer windows",
  );
  assert.match(backgroundMode, /if \(discoverable\) \{\s*ensureWindowsTray\(\)/);
  assert.match(backgroundMode, /app\.hide\(\);[\s\S]*app\.dock\.hide\(\);[\s\S]*destroyWindowsTray\(\)/);
  assert.doesNotMatch(backgroundMode, /beginFastQuit|detachRuntimeMonitor|runSidecar\("down"/);
  assert.match(
    source,
    /function showActiveWindow\(\)[\s\S]*app\.show\(\);[\s\S]*app\.dock\.show\(\)[\s\S]*const creation = sessionWrites\.catch\([\s\S]*?\.then\(\(\) => createWindow\(\)\)/,
    "opening the resident app must restore the Dock icon and recreate its frontend",
  );
  assert.match(source, /app\.on\("second-instance"[\s\S]*showActiveWindow\(\)/);
  assert.match(source, /app\.on\("activate"[\s\S]*showActiveWindow\(\)/);
  assert.match(
    source,
    /app\.on\("before-quit",[\s\S]*event\.preventDefault\(\);\s*(?:void\s+)?enterBackgroundMode\("app quit", \{ discoverable: false \}\)/,
    "Dock, menu, and keyboard quit actions must enter hidden background mode",
  );
  assert.match(
    windowsClosedHandler,
    /if \(isExternalRuntimeDev\) \{\s*app\.quit\(\);\s*\}/,
    "closing the development renderer should stop its Electron process",
  );
  assert.equal(
    windowsClosedHandler.match(/app\.quit\(\)/g)?.length,
    1,
    "normal Desktop sessions must not quit when their last renderer closes",
  );
});

test("Windows tray reopens the frontend and Exit removes the visible background entry", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const trayStart = source.indexOf("function ensureWindowsTray()");
  const trayEnd = source.indexOf("function attachManagedClose", trayStart);
  const traySource = source.slice(trayStart, trayEnd);

  assert.match(traySource, /tray = new Tray\(iconPath\)/);
  assert.match(traySource, /tray\.on\("click",[\s\S]*showActiveWindow\(\)/);
  assert.match(traySource, /label: "Open LazyMind"[\s\S]*showActiveWindow\(\)/);
  assert.match(
    traySource,
    /label: "Exit"[\s\S]*enterBackgroundMode\("tray exit", \{ discoverable: false \}\)/,
  );
  assert.match(source, /function destroyWindowsTray\(\)[\s\S]*tray\.destroy\(\);\s*tray = undefined/);
});

test("Windows installer offers directory selection while preserving the per-user boundary", () => {
  const source = readFileSync(electronBuilderConfig, "utf8");
  assert.equal(
    source.match(/allowToChangeInstallationDirectory:\s*(true|false)\b/)?.[1],
    "true",
    "fresh installs must offer the selected storage root; authenticated maintenance is tested separately",
  );
  assert.match(source, /oneClick:\s*false/);
  assert.match(source, /perMachine:\s*false/);
  assert.match(source, /allowElevation:\s*false/);
});

test("Windows storage template changes use a locked dependency patch and the standard uninstaller pipeline", () => {
  const pkg = JSON.parse(readFileSync(electronPackage, "utf8"));
  assert.equal(pkg.devDependencies["electron-builder"], "24.13.3");
  const patch = pkg.pnpm?.patchedDependencies?.["app-builder-lib@24.13.3"];
  assert.equal(typeof patch, "string", "the reviewed NSIS changes need an exact-version patch");
  const root = path.dirname(electronPackage);
  const absolutePatch = path.resolve(root, patch);
  assert.ok(absolutePatch.startsWith(`${path.join(root, "patches")}${path.sep}`));
  const source = readFileSync(absolutePatch, "utf8").replace(/\r\n/g, "\n");
  const patches = source.split(/^diff --git /m);
  const installerInit = patches.find((diff) => diff.startsWith("a/templates/nsis/installer.nsi "));
  assert.match(
    installerInit ?? "",
    /^-  SetOutPath \$INSTDIR\n\+  !ifdef BUILD_UNINSTALLER\n\+    SetOutPath \$INSTDIR\n\+  !else\n(?:\+    ;[^\n]*\n)*\+    SetOutPath "\$TEMP"\n\+  !endif$/m,
    "installer initialization must leave the selected storage root for the maintenance helper to create",
  );
  const installSection = patches.find((diff) => diff.startsWith("a/templates/nsis/installSection.nsh "));
  assert.match(installSection ?? "", /^-SetOutPath \$INSTDIR\n\+!insertmacro LMPrepareExtract$/m,
    "the maintenance helper must recreate App before NSIS changes into it after uninstalling the old program");
  const extraction = patches.find((diff) => diff.startsWith("a/templates/nsis/include/extractAppPackage.nsh "));
  assert.doesNotMatch(extraction ?? "", /^\+\s*!insertmacro LMPrepareExtract$/m,
    "prepare extraction exactly once, before NSIS writes to App");
  const changedPaths = [...source.matchAll(/^\+\+\+ b\/(.+)$/gm)].map((match) => match[1]);
  assert.deepEqual([...new Set(changedPaths)].sort(), [
    "templates/nsis/assistedInstaller.nsh",
    "templates/nsis/include/extractAppPackage.nsh",
    "templates/nsis/include/installer.nsh",
    "templates/nsis/installSection.nsh",
    "templates/nsis/installer.nsi",
    "templates/nsis/multiUser.nsh",
    "templates/nsis/uninstaller.nsh",
  ].sort());
  assert.doesNotMatch(
    readFileSync(electronBuilderConfig, "utf8"),
    /\bscript:\s*[^,\n]+/,
    "a full custom NSIS script would bypass the existing uninstaller generation/signing path",
  );
});

test("Desktop starts without reserving the Cloud OAuth relay and treats relay failure as local to OAuth", () => {
  const source = readFileSync(electronMainScript, "utf8");
  const readyStart = source.indexOf("app.whenReady().then");
  const readyEnd = source.indexOf('app.on("before-quit"', readyStart);
  const readyHandler = source.slice(readyStart, readyEnd > readyStart ? readyEnd : undefined);

  assert.doesNotMatch(
    readyHandler,
    /startCloudOAuthCallbackRelay\(/,
    "Desktop startup must not reserve the optional OAuth relay port",
  );
  assert.match(
    source,
    /function ensureCloudOAuthCallbackRelay\(/,
    "Managed OAuth must lazily ensure the localhost relay before opening authorization",
  );
  assert.doesNotMatch(
    source,
    /Cloud OAuth relay failed[\s\S]{0,500}app\.exit\(1\)/,
    "an optional OAuth relay failure must not terminate Desktop",
  );
});


test("deferred example manifests contain download identity and no bundled ZIP reference", () => {
  for (const target of [{ platform: "windows", arch: "amd64" }, { platform: "darwin", arch: "arm64" }]) {
    const root = mkdtempSync(path.join(os.tmpdir(), "lazymind-deferred-manifest-"));
    try {
      writeSkillCatalogFixtures(root);
      rmSync(path.join(root, "history-injection.zip"));
      const config = JSON.parse(readFileSync(path.join(scriptsDir, "../history-injection-package.json"), "utf8"));
      writeFileSync(path.join(root, "history-injection-package.json"), JSON.stringify(config));
      execFileSync(process.execPath, [manifestScript, root, "--platform", target.platform, "--arch", target.arch]);
      const manifest = JSON.parse(readFileSync(path.join(root, "manifest.json"), "utf8"));
      assert.deepEqual(manifest.historyInjectionDownload, { url: config.url, sha256: config.sha256, size: config.size });
      assert.equal(manifest.paths.historyInjectionArchive, undefined);
      assert.equal(manifest.checksums["history-injection.zip"], undefined);
      assert.ok(manifest.checksums["history-injection-package.json"]);
      assert.equal(manifest.features.offlineBuiltinSkills, false);
    } finally { rmSync(root, { recursive: true, force: true }); }
  }
});
