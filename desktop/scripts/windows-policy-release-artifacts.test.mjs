import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign, verify } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { prepareRelease } from "./prepare-update-release.mjs";
import { checkCDCRelease } from "./cdc-release-test-helpers.mjs";

const origin = "https://modelscope.cn";
const base = `${origin}/datasets/fixture/updates/resolve/master/updates/windows/stable/`;
const keyId = "windows-release";
const manifestFile = "resources/installed-manifest.json";
const pythonArchive = "resources/runtime/python-runtime.zip";
const componentCatalog = "resources/runtime/config/python-components.json";
const hashed = raw => createHash("sha256").update(raw).digest("hex");

function fixture(t, mode = "windows-policy") {
  const keys = generateKeyPairSync("ed25519");
  const privateKey = keys.privateKey.export({ type: "pkcs8", format: "pem" });
  const publicKey = keys.publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64");
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "windows-policy-release-"));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const appRoot = path.join(directory, "win-unpacked");
  const resources = path.join(appRoot, "resources");
  const packagePath = path.join(directory, "LazyMind-fixture.exe");
  const output = path.join(directory, "publication");
  const configuration = {
    trustDomain: "windows-official-fixture", audience: "official", channel: "stable", mode,
    releaseId: "windows-amd64-1.2.3", version: "1.2.3", platform: "windows", arch: "amd64",
    signingIdentity: "LazyMind Windows Release", updaterProtocol: 2,
    policyURL: base + "policy.json", allowedOrigins: [origin], publicKeys: { [keyId]: publicKey },
  };
  const files = new Map([
    ["LazyMind.exe", Buffer.from("public launcher after rcedit")],
    ["LazyMindApp.exe", Buffer.from("Electron application executable")],
    ["resources/app.asar", Buffer.from("compiled desktop app")],
    ["resources/runtime/bin/lazymind-update-helper.exe", Buffer.from("configured update helper")],
    ["resources/runtime/bin/local-runtime-manager.exe", Buffer.from("local runtime manager")],
    ["resources/runtime/bin/local-proxy.exe", Buffer.from("other packaged program")],
    [pythonArchive, Buffer.from("deferred packaged Python zip bytes")],
    ["resources/runtime/manifest.json", Buffer.from('{"version":1}')],
    [componentCatalog, Buffer.from(JSON.stringify({
      schemaVersion: 1, platform: "windows", arch: "amd64", components: {
        rag: {
          id: "rag", platform: "windows", arch: "amd64", pythonAbi: "cp311", baseFingerprint: "b".repeat(64),
          revision: "a".repeat(64), tag: "c".repeat(64), packages: { fixture: "1" },
          filename: "rag.zip", sizeBytes: 32, unpackedBytes: 64, sha256: "d".repeat(64),
          url: `${origin}/datasets/fixture/components/resolve/master/RAG/tags/${"c".repeat(64)}/rag.zip`,
          catalogUrl: `${origin}/datasets/fixture/components/resolve/master/RAG/tags/${"c".repeat(64)}/python-components.json`,
        },
      },
    }))],
    ["resources/app-update.yml", Buffer.from(JSON.stringify({ lazymind: {
      protocol: configuration.updaterProtocol, releaseId: configuration.releaseId, version: configuration.version,
      mode, platform: configuration.platform, arch: configuration.arch, signingIdentity: configuration.signingIdentity,
    } }))],
    ["resources/runtime/config/update-format-v2.json",
      fs.readFileSync(new URL("../../local/local-runtime-manager/update-format-v2.json", import.meta.url))],
  ]);
  const write = (relative, bytes) => {
    const filename = path.join(appRoot, relative);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, bytes);
  };
  for (const [filename, raw] of files) write(filename, raw);
  fs.writeFileSync(packagePath, "fixture final NSIS EXE bytes");
  return { appRoot, resources, packagePath, output, configuration, keys, privateKey, files, write };
}

function addReleaseHelperFixture(f) {
  // Only the Windows PE helper's config command is substituted on non-Windows.
  const helper = path.join(f.resources, "runtime", "bin", "lazymind-update-helper");
  const config = JSON.stringify({ status: "enabled", config: f.configuration });
  fs.writeFileSync(helper, `#!${process.execPath}\nconsole.log(${JSON.stringify(config)});\n`, { mode: 0o755 });
}

function signedManifestFixture(f) {
  const { trustDomain, audience, channel, releaseId, version, platform, arch } = f.configuration;
  const files = [...f.files].map(([name, raw]) => ({ path: name, size: raw.length, sha256: hashed(raw) }));
  // Independently sign fixture bytes so the release stager tests reach the
  // existing entry point even when the manifest generator is absent.
  const payload = Buffer.from(JSON.stringify({
    schemaVersion: 1, kind: "windows-installed-manifest", trustDomain, audience, channel, releaseId, version, platform, arch, files,
  }));
  return Buffer.from(JSON.stringify({
    keyId, payload: payload.toString("base64"), signature: sign(null, payload, f.keys.privateKey).toString("base64"),
  }));
}

async function writeInstalledManifest(f, privateKey = f.privateKey) {
  const { writeWindowsInstalledManifest } = await import("./windows-policy-release.mjs");
  return writeWindowsInstalledManifest({ appRoot: f.appRoot, configuration: f.configuration, keyId, privateKey });
}

function stage(f) {
  return prepareRelease({
    resources: f.resources, packagePath: f.packagePath, output: f.output, baseURL: base, minimumSystemVersion: "10.0.19045", packagingProof: f.packagingProof,
  });
}

// Model the packaging step with an inspectable archive in place of the opaque
// NSIS container. The local build receipt binds those exact package bytes to
// the signed manifest inside it. Neither the receipt nor the fixture is a
// client trust credential.
function packFixture(f) {
  const bytes = execFileSync("/usr/bin/zip", ["-qry", "-", "."], { cwd: f.appRoot });
  fs.writeFileSync(f.packagePath, bytes);
  const embedded = execFileSync("/usr/bin/unzip", ["-p", f.packagePath, manifestFile]);
  f.packagingProof = f.packagePath + ".build.json";
  fs.writeFileSync(f.packagingProof, JSON.stringify({ releaseId: f.configuration.releaseId,
    packageSHA256: hashed(bytes), installedManifestSHA256: hashed(embedded),
    emptyDirectories: fs.existsSync(path.join(f.resources, "empty")) ? ["resources/empty"] : [],
    windowsUninstaller: { size: 42, sha256: "f".repeat(64) } }));
}

async function windowsPackagePair(t) {
  const f = fixture(t);
  addReleaseHelperFixture(f);
  f.write("resources/retired.js", "old resource");
  await writeInstalledManifest(f);
  packFixture(f);
  const sourceId = f.configuration.releaseId;
  await stage(f);
  const sourceDirectory = path.join(f.output, sourceId);
  const targetId = "windows-amd64-1.2.8";
  f.configuration.releaseId = targetId;
  f.configuration.version = "1.2.8";
  const metadata = JSON.parse(fs.readFileSync(path.join(f.resources, "app-update.yml")));
  Object.assign(metadata.lazymind, { releaseId: targetId, version: "1.2.8" });
  f.write("resources/app-update.yml", JSON.stringify(metadata));
  addReleaseHelperFixture(f);
  f.write("resources/app.asar", "new desktop code");
  f.write("resources/new.js", "new resource");
  fs.unlinkSync(path.join(f.resources, "retired.js"));
  fs.unlinkSync(path.join(f.appRoot, manifestFile));
  await writeInstalledManifest(f);
  packFixture(f);
  return { f, sourceId, targetId, sourceDirectory };
}

test("CDC Windows full package CLI binds its own inventory, Python, installer and signed manifest", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t);
  addReleaseHelperFixture(f);
  fs.mkdirSync(path.join(f.resources, "empty"));
  await writeInstalledManifest(f);
  packFixture(f);
  const proof = JSON.parse(fs.readFileSync(f.packagingProof));
  const run = (output, withProof = true) => execFileSync(process.execPath,
    [fileURLToPath(new URL("./prepare-update-release.mjs", import.meta.url)), "--resources", f.resources,
      "--package", f.packagePath, "--output", output, "--base-url", base, "--minimum-system-version", "10.0.19045",
      ...(withProof ? ["--packaging-proof", f.packagingProof] : [])], { stdio: "pipe" });
  run(f.output);
  const directory = path.join(f.output, f.configuration.releaseId);
  checkCDCRelease(t, directory, f.packagePath);
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(directory, "delta-build.json"))), proof);
  for (const defect of ["missing proof", "missing uninstaller", "missing directories", "different installer", "changed Python"]) {
    const output = f.output + "-" + defect;
    if (defect === "missing uninstaller") fs.writeFileSync(f.packagingProof, JSON.stringify({ ...proof, windowsUninstaller: undefined }));
    if (defect === "missing directories") fs.writeFileSync(f.packagingProof, JSON.stringify({ ...proof, emptyDirectories: undefined }));
    if (defect === "different installer") fs.writeFileSync(f.packagingProof, JSON.stringify({ ...proof, packageSHA256: "0".repeat(64) }));
    if (defect === "changed Python") {
      fs.writeFileSync(f.packagingProof, JSON.stringify(proof));
      f.write(pythonArchive, "modified after signing");
    }
    assert.throws(() => run(output, defect !== "missing proof"));
    assert.ok(!fs.existsSync(path.join(output, f.configuration.releaseId)));
  }
  // Same release ID and valid signatures, but the packaged build is still A.
  f.write(pythonArchive, f.files.get(pythonArchive));
  f.write("resources/app.asar", "rebuilt desktop");
  fs.unlinkSync(path.join(f.appRoot, manifestFile));
  await writeInstalledManifest(f);
  const { readVerifiedWindowsInstalledManifest } = await import("./windows-policy-release.mjs");
  const rebuilt = await readVerifiedWindowsInstalledManifest(f.appRoot, f.configuration);
  assert.equal(proof.packageSHA256, hashed(fs.readFileSync(f.packagePath)));
  assert.notEqual(proof.installedManifestSHA256, hashed(rebuilt));
  const output = f.output + "-different-build";
  assert.throws(() => run(output));
  assert.ok(!fs.existsSync(path.join(output, f.configuration.releaseId)));
});

test("Windows full release binds the signed file set without generating pair archives", { skip: process.platform === "win32" }, async t => {
  const { f, targetId } = await windowsPackagePair(t);
  const record = await stage(f);
  const directory = path.join(f.output, targetId), full = path.join(directory, "package.exe");
  assert.deepEqual(fs.readFileSync(full), fs.readFileSync(f.packagePath));
  assert.equal(record.release.package.sha256, hashed(fs.readFileSync(full)));
  const manifest = execFileSync("/usr/bin/unzip", ["-p", full, manifestFile]);
  assert.deepEqual(fs.readFileSync(path.join(directory, "installed-manifest.json")), manifest);
  const feed = JSON.parse(fs.readFileSync(path.join(directory, "feed.json")));
  assert.equal(feed.fileDelta, undefined);
  assert.equal(feed.cdc, undefined);
  assert.equal(feed.windowsCDC.index.version, 1);
  assert.deepEqual(feed.windowsInventory, { version: 1, targetReleaseId: targetId, targetPackageSHA256: record.release.package.sha256, emptyDirectories: [] });
  assert.ok(!fs.existsSync(path.join(directory, "deltas")));
});

test("release command rejects retired delta sources before writing metadata", { skip: process.platform === "win32" }, async t => {
  const { f, sourceDirectory, targetId } = await windowsPackagePair(t);
  assert.throws(() => execFileSync(process.execPath, [fileURLToPath(new URL("./prepare-update-release.mjs", import.meta.url)),
    "--resources", f.resources, "--package", f.packagePath, "--output", f.output, "--base-url", base,
    "--minimum-system-version", "10.0.19045", "--delta-source", sourceDirectory, "--packaging-proof", f.packagingProof],
    { stdio: "pipe" }), /delta|unsupported|unknown/i);
  assert.ok(!fs.existsSync(path.join(f.output, targetId)));
});

test("Windows full release rejects a changed sealed tree or inconsistent packaging inputs", { skip: process.platform === "win32" }, async t => {
  const { f, sourceDirectory, sourceId, targetId } = await windowsPackagePair(t);
  const original = fs.readFileSync(f.packagePath);
  const originalManifest = fs.readFileSync(path.join(f.appRoot, manifestFile));
  const item = "resources/new.js";
  for (const defect of ["changed", "added", "missing", "different package", "case collision"]) {
    await t.test(defect, async () => {
      const output = f.output + "-" + defect;
      f.write(item, "new resource");
      f.write(manifestFile, originalManifest);
      fs.writeFileSync(f.packagePath, original);
      fs.rmSync(path.join(f.resources, "unexpected.js"), { force: true });
      if (defect === "changed") f.write(item, "changed after signing");
      if (defect === "added") f.write("resources/unexpected.js", "absent from sealed tree");
      if (defect === "missing") fs.unlinkSync(path.join(f.appRoot, item));
      if (defect === "different package") fs.copyFileSync(path.join(sourceDirectory, "package.exe"), f.packagePath);
      if (defect === "case collision") {
        const envelope = JSON.parse(originalManifest);
        const payload = JSON.parse(Buffer.from(envelope.payload, "base64"));
        const entry = payload.files.find(file => file.path === item);
        payload.files.push({ ...entry, path: "resources/New.js" });
        const raw = Buffer.from(JSON.stringify(payload));
        f.write(manifestFile, JSON.stringify({ keyId, payload: raw.toString("base64"), signature: sign(null, raw, f.keys.privateKey).toString("base64") }));
        packFixture(f);
      }
      await assert.rejects(stage({ ...f, output }), /signed|manifest|digest|hash|package|file|duplicate|proof/i);
      assert.ok(!fs.existsSync(path.join(output, targetId, "release.json")));
      assert.ok(!fs.existsSync(path.join(output, targetId, "deltas", sourceId + ".zip")));
    });
  }
});

test("Windows full release rejects a different valid signed build of the same release paired with the original package", { skip: process.platform === "win32" }, async t => {
  const { f, targetId } = await windowsPackagePair(t);
  const { readVerifiedWindowsInstalledManifest } = await import("./windows-policy-release.mjs");
  const manifestA = execFileSync("/usr/bin/unzip", ["-p", f.packagePath, manifestFile]);
  assert.deepEqual(await readVerifiedWindowsInstalledManifest(f.appRoot, f.configuration), manifestA);

  f.write("resources/new.js", "rebuilt resource");
  fs.unlinkSync(path.join(f.appRoot, manifestFile));
  await writeInstalledManifest(f);
  const manifestB = await readVerifiedWindowsInstalledManifest(f.appRoot, f.configuration);
  const receiptA = JSON.parse(fs.readFileSync(f.packagingProof, "utf8"));
  assert.equal(receiptA.releaseId, targetId);
  assert.equal(receiptA.packageSHA256, hashed(fs.readFileSync(f.packagePath)));
  assert.equal(receiptA.installedManifestSHA256, hashed(manifestA));
  assert.notEqual(hashed(manifestB), receiptA.installedManifestSHA256);

  await assert.rejects(stage(f), /manifest|digest|hash|package|proof/i);
  const target = path.join(f.output, targetId);
  assert.ok(!fs.existsSync(path.join(target, "release.json")));
  const deltas = path.join(target, "deltas");
  assert.deepEqual(fs.existsSync(deltas) ? fs.readdirSync(deltas) : [], []);
});

test("a branch-sized Windows tree is fully signed and has a bounded installed manifest", async t => {
  const f = fixture(t);
  const { readSignedWindowsInstalledManifest, readVerifiedWindowsInstalledManifest } = await import("./windows-policy-release.mjs");
  const name = i => `resources/app/${String(i).padStart(4, "0")}-${"x".repeat(90)}.js`;
  for (let i = 0; i < 4096; i++) f.write(name(i), "a");
  await writeInstalledManifest(f);
  const file = path.join(f.appRoot, manifestFile);
  const { envelope, files } = await readSignedWindowsInstalledManifest(f.appRoot, f.configuration);
  assert.ok(envelope.length > 1024 * 1024 && envelope.length < 4 * 1024 * 1024);
  assert.equal(files.length, f.files.size + 4096);
  f.write(name(4095), "b");
  await assert.rejects(readVerifiedWindowsInstalledManifest(f.appRoot, f.configuration), /does not match/);

  // JSON whitespace preserves the signed payload, so these probe only the envelope byte cap.
  fs.appendFileSync(file, Buffer.alloc(4 * 1024 * 1024 - envelope.length, 0x20));
  assert.equal((await readSignedWindowsInstalledManifest(f.appRoot, f.configuration)).envelope.length, 4 * 1024 * 1024);
  fs.appendFileSync(file, " ");
  await assert.rejects(readSignedWindowsInstalledManifest(f.appRoot, f.configuration), /Invalid installed manifest file/);
});

test("the final Windows installed manifest binds the staged executable, Python archive and component bytes", async t => {
  const f = fixture(t);
  await writeInstalledManifest(f);
  const envelope = JSON.parse(fs.readFileSync(path.join(f.appRoot, manifestFile), "utf8"));
  assert.equal(envelope.keyId, keyId);
  const payload = Buffer.from(envelope.payload, "base64");
  assert.equal(verify(null, payload, f.keys.publicKey, Buffer.from(envelope.signature, "base64")), true);
  const { files, ...identity } = JSON.parse(payload);
  const { trustDomain, audience, channel, releaseId, version, platform, arch } = f.configuration;
  assert.deepEqual(identity, { schemaVersion: 1, kind: "windows-installed-manifest", trustDomain, audience, channel, releaseId, version, platform, arch });
  const entries = new Map(files.map(file => [file.path, file]));
  assert.equal(entries.size, files.length, "no duplicate paths can be signed");
  assert.equal(entries.has(manifestFile), false, "the manifest cannot contain its own hash");
  for (const [name, raw] of f.files) {
    assert.deepEqual(entries.get(name), { path: name, size: raw.length, sha256: hashed(raw) });
  }
});

test("Windows manifest accepts PEM line endings from multiline and JSON secrets", async t => {
  for (const [name, encode] of [
    ["CRLF", key => key.replaceAll("\n", "\r\n")],
    ["escaped LF", key => key.replaceAll("\n", "\\n")],
    ["escaped CRLF", key => key.replaceAll("\n", "\\r\\n")],
    ["mixed", key => key.replace("\n", "\\n")],
    ["trailing escape", key => key + "\\n"],
  ]) {
    await t.test(name, async t => {
      const f = fixture(t);
      await writeInstalledManifest(f, encode(f.privateKey));
      const envelope = JSON.parse(fs.readFileSync(path.join(f.appRoot, manifestFile)));
      assert.ok(verify(null, Buffer.from(envelope.payload, "base64"), f.keys.publicKey, Buffer.from(envelope.signature, "base64")));
    });
  }
});

test("manifest generation rejects the wrong Ed25519 key and missing Python archive", async t => {
  const f = fixture(t);
  const wrongKey = generateKeyPairSync("ed25519").privateKey.export({ type: "pkcs8", format: "pem" });
  // Load the production entry point before checking expected failures.
  const { writeWindowsInstalledManifest } = await import("./windows-policy-release.mjs");
  const options = { appRoot: f.appRoot, configuration: f.configuration, keyId, privateKey: f.privateKey };
  await assert.rejects(async () => writeWindowsInstalledManifest({ ...options, privateKey: wrongKey }));
  await assert.rejects(writeInstalledManifest(f, wrongKey.replaceAll("\n", "\\n")), /does not match/);
  await assert.rejects(writeInstalledManifest(f, f.privateKey.replace("\n", "\\t")));
  assert.equal(fs.existsSync(path.join(f.appRoot, manifestFile)), false);
  fs.rmSync(path.join(f.appRoot, pythonArchive));
  await assert.rejects(async () => writeWindowsInstalledManifest(options));
  assert.equal(fs.existsSync(path.join(f.appRoot, manifestFile)), false);
});

test("the real release stager describes one final EXE and its exact embedded manifest", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t);
  addReleaseHelperFixture(f);
  const helperName = "resources/runtime/bin/lazymind-update-helper";
  f.files.set(helperName, fs.readFileSync(path.join(f.appRoot, helperName)));
  const manifest = signedManifestFixture(f);
  f.write(manifestFile, manifest);
  packFixture(f);
  const record = await stage(f);
  const { releaseId } = f.configuration;
  const output = path.join(f.output, releaseId);
  const exe = fs.readFileSync(f.packagePath);
  assert.deepEqual(fs.readFileSync(path.join(output, "package.exe")), exe);
  assert.deepEqual(fs.readFileSync(path.join(output, "installed-manifest.json")), manifest);
  const staged = JSON.parse(fs.readFileSync(path.join(output, "release.json"), "utf8"));
  assert.deepEqual(staged, record);
  assert.deepEqual(staged.config, f.configuration);
  assert.equal(staged.release.releaseId, releaseId);
  assert.equal(JSON.parse(fs.readFileSync(path.join(output, "feed.json"))).windowsCDC.index.version, 1);
  const expected = (filename, raw) => ({ url: `${base}releases/${releaseId}/${filename}`, size: raw.length, sha256: hashed(raw) });
  const { unpackedBytes, ...packageArtifact } = staged.release.package;
  assert.ok(unpackedBytes > 0);
  assert.deepEqual(packageArtifact, expected("package.exe", exe));
  assert.deepEqual(staged.release.installedManifest, expected("installed-manifest.json", manifest));
  assert.deepEqual(staged.release.components, expected("components.json", f.files.get(componentCatalog)));
});

test("the release stager rejects existing Authenticode installers as new update artifacts", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t, "official");
  addReleaseHelperFixture(f);
  await assert.rejects(stage(f), /Windows update artifacts require windows-policy mode/);
  assert.equal(fs.existsSync(f.output), false);
});
