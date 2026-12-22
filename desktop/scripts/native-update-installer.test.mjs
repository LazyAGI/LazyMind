import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync, writeFileSync, rmSync, existsSync, renameSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { createRequire } from "node:module";
import test from "node:test";

const require = createRequire(import.meta.url);
const { createNativeUpdateInstaller } = require("../electron/src/native-update-installer.js");
const bytes = Buffer.from("fixture update package, never executable");
const hash = value => createHash("sha256").update(value).digest("hex");
const metadata = config => ({ provider: "generic", url: "https://updates.invalid/disabled/",
  updaterCacheDirName: "LazyMind-fixture-official-stable",
  lazymind: { protocol: 1, releaseId: config.releaseId, version: config.version, mode: config.mode,
    platform: config.platform, arch: config.arch, signingIdentity: config.signingIdentity } });

function fixture(t, { rejectSignature = false, alterVersion = false, unavailable = false, macError, manualEvents = false } = {}) {
  const directory = mkdtempSync(path.join(tmpdir(), "lazymind-native-update-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const configuration = { trustDomain: "fixture", audience: "official", channel: "stable", mode: "official",
    releaseId: "fixture-source", version: "1.0.0", platform: "darwin",
    arch: "amd64", signingIdentity: "Fixture Publisher", updaterProtocol: 1 };
  const packagePath = path.join(directory, "original.zip");
  const stagedPath = path.join(directory, "staged.zip");
  writeFileSync(packagePath, bytes);
  writeFileSync(path.join(directory, "app-update.yml"), JSON.stringify(metadata(configuration)));
  const release = { releaseId: "fixture-target", version: "1.1.0", platform: configuration.platform, arch: "amd64",
    signingIdentity: configuration.signingIdentity, package: { sha256: hash(bytes), size: bytes.length } };
  const receipt = { releaseId: release.releaseId, version: release.version, packagePath };
  const calls = [], native = new EventEmitter();
  let feed, info, updater, quitting = false;
  class Updater extends EventEmitter {
    autoDownload = true;
    autoInstallOnAppQuit = true;
    allowDowngrade = true;
    netSession = { setProxy: async value => { assert.deepEqual(value, { mode: "direct" }); } };
    setFeedURL(value) { feed = value; calls.push("feed"); }
    async checkForUpdates() {
      assert.equal(this.autoDownload, false); assert.equal(this.autoInstallOnAppQuit, false);
      assert.equal(this.allowDowngrade, false); assert.equal(this.disableDifferentialDownload, true);
      assert.equal(this.autoRunAppAfterInstall, true);
      assert.match(feed.url, /^http:\/\/127\.0\.0\.1:\d+\/$/);
      const filename = "latest-mac.yml";
      const denied = await fetch(new URL(filename, feed.url)); assert.equal(denied.status, 401);
      const response = await fetch(new URL(filename, feed.url), { headers: this.requestHeaders });
      assert.equal(response.status, 200); info = await response.json();
      assert.equal(info.version, release.version); assert.equal(info.files.length, 1);
      assert.equal(info.files[0].size, bytes.length);
      const url = new URL(info.files[0].url, feed.url);
      assert.equal(url.origin, new URL(feed.url).origin);
      calls.push("check");
      return { isUpdateAvailable: !unavailable, updateInfo: { ...info, version: alterVersion ? "9.0.0" : info.version } };
    }
    async downloadUpdate() {
      if (rejectSignature) throw Object.assign(new Error("fixture private signature details"), { code: "ERR_UPDATER_INVALID_SIGNATURE" });
      const response = await fetch(new URL(info.files[0].url, feed.url), { headers: this.requestHeaders });
      const content = Buffer.from(await response.arrayBuffer());
      assert.deepEqual(content, bytes);
      assert.equal(createHash("sha512").update(content).digest("base64"), info.files[0].sha512);
      writeFileSync(stagedPath, content); calls.push("verified-download");
      return [stagedPath];
    }
    quitAndInstall() {
      assert.equal(quitting, true); calls.push("mac-install");
      if (!manualEvents) queueMicrotask(() => macError ? this.emit("error", new Error("fixture native failure")) : native.emit("before-quit-for-update"));
    }
  }
  const installer = createNativeUpdateInstaller({ platform: "darwin", arch: "x64", currentVersion: "1.0.0", isPackaged: true,
    resourcesPath: directory, nativeAutoUpdater: native,
    createUpdater: () => { updater = new Updater(); return updater; },
    setQuitting: value => { quitting = value; }, quit: () => { assert.equal(quitting, true); calls.push("quit"); },
    spawn: () => { calls.push("spawn"); assert.fail("macOS updates use the native updater"); },
  });
  t.after(() => installer.dispose());
  return { directory, configuration, release, receipt, installer, calls, packagePath, stagedPath, native,
    get updater() { return updater; }, get quitting() { return quitting; } };
}

test("macOS stages the signed package until explicit handoff, then installs once and preserves the original", async t => {
  const f = fixture(t);
  assert.equal(f.installer.capability(f.configuration).supported, true);
  const prepared = await f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt });
  assert.deepEqual(f.calls, ["feed", "check", "verified-download"]);
  assert.equal(f.updater.autoInstallOnAppQuit, false);
  await Promise.all([prepared.install(), prepared.install()]);
  assert.equal(f.calls.filter(value => value === "mac-install").length, 1);
  assert.ok(!f.calls.includes("spawn"));
  assert.deepEqual(readFileSync(f.packagePath), bytes);
});

test("cache tampering before preparation or after verified staging never starts an installer", async t => {
  for (const stage of ["before", "after"]) {
    const f = fixture(t);
    const corrupt = Buffer.from(bytes); corrupt[0] ^= 1;
    if (stage === "before") {
      writeFileSync(f.packagePath, corrupt);
      await assert.rejects(f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt }));
      assert.equal(f.updater, undefined); assert.equal(f.calls.length, 0);
    } else {
      const prepared = await f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt });
      writeFileSync(f.stagedPath, corrupt); await assert.rejects(prepared.install());
    }
    assert.ok(!f.calls.includes("spawn")); assert.ok(!f.calls.includes("mac-install")); assert.ok(!f.calls.includes("quit"));
  }
});

test("macOS handoff waits for native acceptance and reports delayed failure", async t => {
  for (const succeeds of [true, false]) {
    const f = fixture(t, { manualEvents: true });
    const prepared = await f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt });
    let settled = false;
    const attempt = prepared.install().then(value => { settled = true; return { value }; }, error => { settled = true; return { error }; });
    const deadline = Date.now() + 3000;
    while (!f.calls.includes("mac-install")) {
      assert.ok(Date.now() < deadline, "handoff was not requested");
      await new Promise(resolve => setTimeout(resolve, 1));
    }
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(settled, false); assert.ok(!f.calls.includes("quit"));
    if (succeeds) f.native.emit("before-quit-for-update");
    else f.updater.emit("error", new Error("fixture native failure"));
    const outcome = await attempt;
    assert.equal(Boolean(outcome.error), !succeeds);
    if (!succeeds) { assert.equal(f.quitting, true); assert.ok(!f.calls.includes("quit")); }
  }
});

test("signature rejection or changed native metadata is a failure, never an installation", async t => {
  for (const options of [{ rejectSignature: true }, { alterVersion: true }, { unavailable: true }]) {
    const f = fixture(t, options);
    await assert.rejects(f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt }), error => {
      assert.doesNotMatch(error.message, /private/); return true;
    });
    assert.ok(!f.calls.includes("spawn")); assert.ok(existsSync(f.packagePath));
  }
});

test("disposing the adapter invalidates a prepared handoff", async t => {
  const f = fixture(t);
  const prepared = await f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt });
  f.installer.dispose();
  await assert.rejects(prepared.install());
  assert.ok(!f.calls.includes("mac-install"));
});

test("Mac native dispatch failure retains the quit guard and downloaded package", async t => {
  const f = fixture(t, { macError: true });
  const prepared = await f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt });
  await assert.rejects(prepared.install()); assert.equal(f.quitting, true);
  assert.ok(existsSync(f.packagePath));
});

test("unsupported or mismatched package identity never creates a native updater", async t => {
  const f = fixture(t);
  for (const configuration of [{ ...f.configuration, mode: "unsigned-test" }, { ...f.configuration, releaseId: "other" }, { ...f.configuration, signingIdentity: "Other Publisher" }]) {
    assert.equal(f.installer.capability(configuration).supported, false);
    await assert.rejects(f.installer.prepare({ configuration, release: f.release, receipt: f.receipt }));
  }
  const meta = metadata(f.configuration); delete meta.updaterCacheDirName;
  writeFileSync(path.join(f.directory, "app-update.yml"), JSON.stringify(meta));
  assert.equal(f.installer.capability(f.configuration).supported, false);
  assert.equal(f.updater, undefined);
});

test("a release or receipt outside the selected identity cannot be handed off", async t => {
  const f = fixture(t);
  for (const change of [{ receipt: { ...f.receipt, releaseId: "other" } }, { release: { ...f.release, signingIdentity: "Other Publisher" } }, { release: { ...f.release, platform: "windows" } }]) {
    await assert.rejects(f.installer.prepare({ configuration: f.configuration, release: f.release, receipt: f.receipt, ...change }));
  }
  assert.equal(f.calls.length, 0);
});

function squirrelFixture(t, full = false) {
  const f = fixture(t);
  const directory = path.dirname(f.receipt.packagePath);
  f.configuration.updaterProtocol = 2;
  const native = metadata(f.configuration);
  native.lazymind.protocol = 2;
  writeFileSync(path.join(directory, "app-update.yml"), JSON.stringify(native));
  const fullSHA = hash(Buffer.from("published full ZIP"));
  f.release.package = { sha256: fullSHA, size: 1024, unpackedBytes: 2048 };
  f.release.feed = { sha256: hash("feed"), size: 4 };
  f.receipt.feedPath = path.join(f.directory, f.release.feed.sha256 + ".feed.json");
  f.receipt.cdc = {
    sourceReleaseId: f.configuration.releaseId, targetPackageSHA256: fullSHA,
    manifest: { sha256: hash("index"), size: 5 }, macPackage: { sha256: hash(bytes), size: bytes.length },
  };
  f.receipt.packagePath = path.join(directory, hash(bytes) + ".mac.zip");
  writeFileSync(f.receipt.packagePath, bytes);
  if (full) {
    delete f.receipt.cdc;
    f.receipt.packagePath = f.packagePath;
    f.release.package = { sha256: hash(bytes), size: bytes.length, unpackedBytes: 2048 };
  }
  assert.equal(f.installer.capability(f.configuration).cdc, true);
  let feed;
  let checking;
  const checked = new Promise(resolve => { checking = resolve; });
  f.native.setFeedURL = value => { feed = value; };
  f.native.checkForUpdates = () => checking(feed);
  f.native.quitAndInstall = () => { f.calls.push("squirrel-install"); f.native.emit("before-quit-for-update"); };
  return { f, checked };
}

for (const full of [false, true]) test(`Squirrel consumes the prepared ${full ? "full" : "reconstructed"} ZIP after its pathname and inode change`, async t => {
  const { f, checked } = squirrelFixture(t, full);
  const stage = await f.installer.prepare(f);
  assert.deepEqual(f.calls, []);
  const changed = Buffer.alloc(bytes.length, 42);
  writeFileSync(f.receipt.packagePath, changed);
  renameSync(f.receipt.packagePath, f.receipt.packagePath + ".moved");
  writeFileSync(f.receipt.packagePath, changed);
  const done = stage.install();
  const feed = await checked;
  assert.equal((await fetch(feed.url)).status, 401);
  const { url } = await (await fetch(feed.url, { headers: feed.headers })).json();
  assert.equal((await fetch(new URL("/other.zip", url))).status, 404);
  assert.deepEqual(Buffer.from(await (await fetch(url)).arrayBuffer()), bytes);
  f.native.emit("update-downloaded", {}, "", "", new Date(), "http://127.0.0.1/stale.zip");
  assert.deepEqual(f.calls, []);
  f.native.emit("update-downloaded", {}, "", "", new Date(), url);
  assert.deepEqual(await done, { handoff: true });
  assert.deepEqual(f.calls, ["squirrel-install"]);
  await assert.rejects(fetch(url));
  assert.ok(!readdirSync(f.directory).some(name => name.startsWith(".mac-handoff-")));
});

test("disposing an authorized Squirrel check closes the private feed and ignores late downloads", async t => {
  const { f, checked } = squirrelFixture(t);
  const stage = await f.installer.prepare(f);
  const done = stage.install();
  const feed = await checked;
  const { url } = await (await fetch(feed.url, { headers: feed.headers })).json();
  f.installer.dispose();
  await assert.rejects(done);
  f.native.emit("update-downloaded", {}, "", "", new Date(), url);
  assert.deepEqual(f.calls, []);
  await assert.rejects(fetch(url));
});

test("a prepared snapshot can be discarded before authorizing Squirrel", async t => {
  const { f } = squirrelFixture(t);
  const stage = await f.installer.prepare(f);
  await Promise.all([stage.dispose(), stage.dispose()]);
  await assert.rejects(stage.install(), { code: "native_install_unavailable" });
  assert.deepEqual(f.calls, []);
});

for (const mode of ["install", "cancel", "corrupt", "foreign", "mixed", "retired"]) test("Squirrel CDC snapshot / " + mode, async t => {
  const { f, checked } = squirrelFixture(t);
  if (mode === "mixed" || mode === "retired") {
    const { sourceReleaseId, targetPackageSHA256, macPackage } = f.receipt.cdc;
    const sha256 = hash(Buffer.from("transport patch"));
    f.receipt.fileDelta = { sourceReleaseId, targetPackageSHA256, macPackage, path: path.join(f.directory, sha256 + ".delta.zip"), artifact: { sha256 } };
    if (mode === "retired") delete f.receipt.cdc;
  }
  if (mode === "foreign") f.receipt.cdc.sourceReleaseId = "other";
  if (mode === "corrupt") writeFileSync(f.receipt.packagePath, Buffer.alloc(bytes.length));
  if (!["install", "cancel"].includes(mode)) {
    await assert.rejects(f.installer.prepare(f), { code: mode === "corrupt" ? "native_package_changed" : "native_identity_mismatch" });
    assert.deepEqual(f.calls, []);
    return;
  }
  const stage = await f.installer.prepare(f);
  let started = false;
  checked.then(() => { started = true; });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(started, false, "cancellable preparation must not arm Squirrel");
  if (mode === "cancel") {
    await stage.dispose();
    await assert.rejects(stage.install(), { code: "native_install_unavailable" });
    assert.equal(started, false);
    assert.ok(!readdirSync(f.directory).some(name => name.startsWith(".mac-handoff-")));
    return;
  }
  writeFileSync(f.receipt.packagePath, Buffer.alloc(bytes.length));
  const handoff = stage.install();
  const feed = await checked;
  assert.equal((await fetch(feed.url)).status, 401);
  const { url } = await (await fetch(feed.url, { headers: feed.headers })).json();
  assert.deepEqual(Buffer.from(await (await fetch(url)).arrayBuffer()), bytes);
  f.native.emit("update-downloaded", {}, "", "", new Date(), "http://127.0.0.1/stale.zip");
  assert.deepEqual(f.calls, []);
  f.native.emit("update-downloaded", {}, "", "", new Date(), url);
  assert.deepEqual(await handoff, { handoff: true });
  assert.deepEqual(f.calls, ["squirrel-install"]);
  await assert.rejects(fetch(url));
});
