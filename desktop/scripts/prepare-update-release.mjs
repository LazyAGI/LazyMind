#!/usr/bin/env node
// Materialize immutable update files from one completed native build.
import fs from "node:fs";
import path from "node:path";
import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { isDeepStrictEqual } from "node:util";
import testBuild from "./unsigned-update-build.cjs";
import { decodeWindowsInstalledManifest, readSignedWindowsInstalledManifest } from "./windows-policy-release.mjs";

export async function fingerprint(filename) {
  const stat = fs.lstatSync(filename);
  if (!stat.isFile() || stat.size <= 0) throw new Error("Expected a nonempty regular release file");
  const sha256 = createHash("sha256"), sha512 = createHash("sha512");
  let size = 0;
  for await (const chunk of fs.createReadStream(filename)) { size += chunk.length; sha256.update(chunk); sha512.update(chunk); }
  if (size !== stat.size) throw new Error("Release file changed while hashing");
  return { size, sha256: sha256.digest("hex"), sha512: sha512.digest("base64") };
}

export async function prepareRelease({ resources, packagePath, baseURL, minimumSystemVersion, output, deltaSources = [], packagingProof }, inspectSignature = spawnSync) {
  const runtime = path.join(resources, "runtime");
  const helper = path.join(runtime, "bin", `lazymind-update-helper${process.platform === "win32" ? ".exe" : ""}`);
  const status = JSON.parse(execFileSync(helper, ["config"], { encoding: "utf8", timeout: 35000, maxBuffer: 1024 * 1024, stdio: ["ignore", "pipe", "pipe"] }));
  const unsigned = testBuild.readUnsignedTestBuildConfig();
  const modes = unsigned ? ["unsigned-test"] : ["official", "windows-policy"];
  if (status.status !== "enabled" || !modes.includes(status.config?.mode)) throw new Error("Update configuration must be enabled in the built helper");
  const config = status.config;
  if (config.platform === "windows" && config.mode !== "windows-policy") throw new Error("Windows update artifacts require windows-policy mode");
  if (unsigned) {
    testBuild.validateUnsignedTestConfig(config);
    testBuild.inPlaceArtifactBase(baseURL, config);
    if (config.platform !== "darwin") throw new Error("Isolated update test must be a macOS package");
    const { version, releaseId, platform, arch, ...publicConfig } = config;
    if (!isDeepStrictEqual(publicConfig, unsigned)) throw new Error("Built test helper does not match the public test configuration");
  }
  const native = JSON.parse(fs.readFileSync(path.join(resources, "app-update.yml"), "utf8"));
  const expected = { protocol: config.updaterProtocol, releaseId: config.releaseId, version: config.version, mode: config.mode,
    platform: config.platform, arch: config.arch, signingIdentity: config.signingIdentity };
  if (!isDeepStrictEqual(native.lazymind, expected)) throw new Error("Native metadata does not match the built helper");
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(config.releaseId)) throw new Error("Invalid release identity");
  if (!/^\d+\.\d+\.\d+$/.test(minimumSystemVersion)) throw new Error("Specify minimum system version as major.minor.patch");
  const base = new URL(baseURL);
  if (base.protocol !== "https:" || base.username || base.password || base.search || base.hash || !config.allowedOrigins.some(origin => origin.replace(/\/$/, "") === base.origin)) throw new Error("Release base URL must use a pinned HTTPS origin");
  if (config.mode === "windows-policy" && base.href !== new URL(".", config.policyURL).href) {
    throw new Error("Windows policy artifacts must publish under the policy directory");
  }
  const extension = config.platform === "darwin" ? ".zip" : ".exe";
  if (path.extname(packagePath) !== extension) throw new Error(`Update package must be ${extension}`);
  const manifest = path.join(runtime, "manifest.json"), components = path.join(runtime, "config", "python-components.json");
  const manifestHash = (await fingerprint(manifest)).sha256;
  const catalogBytes = fs.readFileSync(components);
  const catalog = JSON.parse(catalogBytes);
  if (catalog.schemaVersion !== 1 || !catalog.components || typeof catalog.components !== "object" || catalog.platform !== config.platform || catalog.arch !== config.arch) throw new Error("Invalid built component catalog");
  const installed = config.mode === "windows-policy"
    ? await readSignedWindowsInstalledManifest(path.resolve(resources, ".."), config) : undefined;
  if (installed && installed.files.find(file => file.path === "resources/runtime/config/python-components.json")?.sha256
    !== createHash("sha256").update(catalogBytes).digest("hex")) {
    throw new Error("The built component catalog differs from the signed installed manifest");
  }
  if (config.platform === "darwin") {
    const app = path.resolve(resources, "..", "..");
    const verified = inspectSignature("/usr/bin/codesign", ["--verify", "--deep", "--strict", app], { encoding: "utf8" });
    const signature = inspectSignature("/usr/bin/codesign", ["-dv", "--verbose=4", app], { encoding: "utf8" });
    const team = String(signature.stderr).match(/^TeamIdentifier=(.+)$/m)?.[1]?.trim();
    const signingMatches = unsigned
      ? path.basename(app) === "LazyMind.app" && /^Signature=adhoc$/m.test(String(signature.stderr))
        && /^Identifier=ai\.lazymind\.desktop$/m.test(String(signature.stderr))
      : team === config.signingIdentity && String(signature.stderr).includes("Authority=Developer ID Application:");
    if (verified.status !== 0 || signature.status !== 0 || !signingMatches) throw new Error("App signature does not match update identity");
    const archiveApp = "LazyMind.app";
    // Read only fixed members; do not extract an untrusted archive into the filesystem.
    for (const relative of ["runtime/manifest.json", "runtime/config/python-components.json", "app-update.yml"]) {
      const archived = execFileSync("/usr/bin/unzip", ["-p", packagePath, archiveApp + "/Contents/Resources/" + relative], { maxBuffer: 16 * 1024 * 1024, stdio: ["ignore", "pipe", "pipe"] });
      if (!archived.equals(fs.readFileSync(path.join(resources, relative)))) throw new Error("ZIP metadata does not match the built application");
    }
  }
  // Check before creating output; never overwrite an earlier staged release.
  const directory = path.join(output, config.releaseId);
  if (fs.existsSync(directory)) throw new Error("Release output already exists");
  fs.mkdirSync(output, { recursive: true });
  const staging = fs.mkdtempSync(path.join(output, ".release-"));
  try {
    const record = await stageRelease(staging, { resources, packagePath, minimumSystemVersion, config, base, extension,
      components, installed, manifestHash, runtime, catalog, deltaSources, packagingProof });
    fs.renameSync(staging, directory);
    return record;
  } finally {
    fs.rmSync(staging, { recursive: true, force: true });
  }
}

async function stageRelease(directory, { resources, packagePath, minimumSystemVersion, config, base, extension,
  components, installed, manifestHash, runtime, catalog, deltaSources, packagingProof }) {
  fs.copyFileSync(packagePath, path.join(directory, `package${extension}`), fs.constants.COPYFILE_EXCL);
  fs.copyFileSync(components, path.join(directory, "components.json"), fs.constants.COPYFILE_EXCL);
  if (installed) fs.writeFileSync(path.join(directory, "installed-manifest.json"), installed.envelope, { flag: "wx" });
  const packageHash = await fingerprint(path.join(directory, `package${extension}`));
  const sourceHash = await fingerprint(packagePath);
  if (!isDeepStrictEqual(packageHash, sourceHash)) throw new Error("Package changed while staging");
  const feed = { version: config.version, files: [{ url: `package${extension}`, size: packageHash.size, sha512: packageHash.sha512 }],
    path: `package${extension}`, sha512: packageHash.sha512 };
  fs.writeFileSync(path.join(directory, "feed.json"), JSON.stringify(feed) + "\n", { flag: "wx" });
  const release = { releaseId: config.releaseId, version: config.version, platform: config.platform, arch: config.arch,
    minimumSystemVersion, minUpdaterProtocol: config.updaterProtocol, updaterProtocol: config.updaterProtocol, signingIdentity: config.signingIdentity };
  const prefix = new URL(`releases/${config.releaseId}/`, base.href.endsWith("/") ? base.href : base.href + "/");
  const artifacts = [["package", `package${extension}`], ["feed", "feed.json"], ["components", "components.json"]];
  if (installed) artifacts.push(["installedManifest", "installed-manifest.json"]);
  for (const [kind, filename] of artifacts) {
    const { size, sha256 } = kind === "package" ? packageHash : await fingerprint(path.join(directory, filename));
    release[kind] = { url: new URL(filename, prefix).href, size, sha256 };
  }
  if (config.updaterProtocol === 2) {
    const application = config.platform === "darwin" ? path.resolve(resources, "..", "..") : path.dirname(resources);
    const allocated = directory => fs.readdirSync(directory, { withFileTypes: true }).reduce((total, entry) => {
      const filename = path.join(directory, entry.name), info = fs.lstatSync(filename);
      return total + (entry.isDirectory() ? allocated(filename) : Math.max(info.size, (info.blocks || 0) * 512));
    }, 0);
    release.package.unpackedBytes = allocated(application);
  }
  const record = { config, release, manifestSHA256: manifestHash };
  if (config.updaterProtocol === 2) {
    const recipe = JSON.parse(fs.readFileSync(path.join(runtime, "config", "update-format-v2.json"), "utf8"));
    const normalized = { version: recipe.version,
      families: Object.fromEntries(Object.entries(recipe.families).sort(([a], [b]) => a.localeCompare(b))),
      segments: recipe.segments.map(entry => ({ type: entry.type, name: entry.name, table: entry.table, sql: entry.sql })),
      lazyllmVariants: recipe.lazyllmVariants ?? null };
    record.formatProfile = "format-v2-" + createHash("sha256").update(JSON.stringify(normalized)).digest("hex");
    // Build metadata stays in the pinned catalog, outside the strict protocol descriptor.
    record.componentDescriptor = { ...catalog.components.rag };
    delete record.componentDescriptor.schemaVersion;
    delete record.componentDescriptor.signingMode;
    if (!record.componentDescriptor || !/^[a-f0-9]{64}$/.test(record.componentDescriptor.revision || "")) throw new Error("Final target component descriptor is required");
  }
  if (deltaSources.length || packagingProof) {
    const sources = [];
    for (const sourceDirectory of deltaSources) {
      const source = JSON.parse(fs.readFileSync(path.join(sourceDirectory, "release.json"), "utf8"));
      for (const key of ["platform", "arch", "mode", "audience", "channel", "trustDomain", "signingIdentity", "policyURL", "updaterProtocol"]) {
        if (source.config[key] !== config[key]) throw new Error("Delta source has incompatible " + key);
      }
      for (const key of ["platform", "arch", "releaseId", "version", "signingIdentity", "updaterProtocol"]) {
        if (source.release[key] !== source.config[key]) throw new Error("Delta source release identity mismatch");
      }
      const input = { directory: sourceDirectory, release: source.release, mode: source.config.mode };
      if (installed) {
        const filename = path.join(sourceDirectory, "installed-manifest.json");
        const descriptor = source.release.installedManifest;
        const info = fs.lstatSync(filename);
        if (!info.isFile() || info.size !== descriptor?.size || info.size > 4 * 1024 * 1024) {
          throw new Error("Source installed manifest size mismatch");
        }
        const envelope = fs.readFileSync(filename);
        if (envelope.length !== info.size || createHash("sha256").update(envelope).digest("hex") !== descriptor.sha256) {
          throw new Error("Source installed manifest digest mismatch");
        }
        input.files = decodeWindowsInstalledManifest(envelope, { ...source.config, publicKeys: config.publicKeys }).files;
      }
      sources.push(input);
    }
    const request = { directory, release, sources, packagingProof, files: installed?.files,
      app: config.platform === "darwin" ? path.resolve(resources, "../..") : path.resolve(resources, "..") };
    const script = fileURLToPath(new URL("./desktop-update-delta.py", import.meta.url));
    execFileSync(process.platform === "win32" ? "python" : "python3", [script], {
      input: JSON.stringify(request), stdio: ["pipe", "ignore", "pipe"],
    });
    if (config.updaterProtocol === 2) {
      const { size, sha256 } = await fingerprint(path.join(directory, "feed.json"));
      Object.assign(release.feed, { size, sha256 });
    }
  }
  fs.writeFileSync(path.join(directory, "release.json"), JSON.stringify(record, null, 2) + "\n", { flag: "wx" });
  return record;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    const options = { deltaSources: [] };
    const names = { "--resources": "resources", "--package": "packagePath", "--base-url": "baseURL", "--minimum-system-version": "minimumSystemVersion", "--output": "output" };
    for (let i = 2; i < process.argv.length; i += 2) {
      const name = process.argv[i], value = process.argv[i + 1];
      if (!value) throw new Error("Invalid release arguments");
      if (name === "--delta-source") options.deltaSources.push(value);
      else if (name === "--packaging-proof") options.packagingProof = value;
      else if (Object.hasOwn(names, name)) options[names[name]] = value;
      else throw new Error("Invalid release arguments");
    }
    if (Object.values(names).some(name => !options[name])) throw new Error("Missing release arguments");
    await prepareRelease(options);
  } catch (error) { console.error(error.message); process.exitCode = 1; }
}
