import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { execFileSync } from "node:child_process";
import test from "node:test";
import { prepareRelease, fingerprint } from "./prepare-update-release.mjs";
import { archivedTree, checkArchives, checkDelta } from "./delta-release-test-helpers.mjs";

const signatureFixture = () => ({ status: 0, stderr: "TeamIdentifier=fixture\nAuthority=Developer ID Application: Fixture\n" });
const prepare = options => prepareRelease(options, signatureFixture);

function fixture(t, origin = "https://fixture.invalid", updaterProtocol = 1, releaseId = "r1", version = "1.0.0") {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "lm-release-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const resources = path.join(root, "LazyMind.app/Contents/Resources"), runtime = path.join(resources, "runtime");
  fs.mkdirSync(path.join(runtime, "bin"), { recursive: true }); fs.mkdirSync(path.join(runtime, "config"));
  const config = { trustDomain: "fixture", audience: "official", channel: "stable", mode: "official", releaseId, version,
    platform: "darwin", arch: "arm64", signingIdentity: "fixture", updaterProtocol, allowedOrigins: [origin] };
  const helper = path.join(runtime, "bin", "lazymind-update-helper");
  fs.writeFileSync(helper, `#!${process.execPath}\nconsole.log(${JSON.stringify(JSON.stringify({ status: "enabled", config }))});\n`, { mode: 0o755 });
  fs.writeFileSync(path.join(resources, "app-update.yml"), JSON.stringify({ lazymind: { protocol: updaterProtocol, releaseId, version, mode: "official", platform: config.platform, arch: "arm64", signingIdentity: "fixture" } }));
  fs.writeFileSync(path.join(runtime, "manifest.json"), '{"version":1}');
  fs.writeFileSync(path.join(runtime, "config/python-components.json"), JSON.stringify({ schemaVersion: 1, platform: config.platform, arch: "arm64", components: {} }));
  const packagePath = path.join(root, "app.zip");
  const repack = () => execFileSync("/usr/bin/zip", ["-qr", packagePath, "LazyMind.app"], { cwd: root });
  repack();
  return { resources, runtime, packagePath, repack, baseURL: "https://fixture.invalid/updates/", minimumSystemVersion: "12.0.0", output: path.join(root, "out") };
}

test("release metadata hashes the staged package and exact built component catalog", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t), record = await prepare(f);
  const staged = path.join(f.output, "r1");
  assert.equal(record.release.package.sha256, (await fingerprint(f.packagePath)).sha256);
  assert.equal(record.release.components.sha256, (await fingerprint(path.join(f.runtime, "config/python-components.json"))).sha256);
  assert.equal(record.release.package.url, `https://fixture.invalid/updates/releases/r1/package${path.extname(f.packagePath)}`);
  assert.equal(JSON.parse(fs.readFileSync(path.join(staged, "feed.json"))).sha512, (await fingerprint(f.packagePath)).sha512);
  assert.equal(record.manifestSHA256, (await fingerprint(path.join(f.runtime, "manifest.json"))).sha256);
  await assert.rejects(prepare(f), /already exists/);
});

function macDeltaFixture(t, id, version, current) {
  const f = fixture(t, "https://fixture.invalid", 2, id, version);
  fs.writeFileSync(path.join(f.runtime, "config/python-components.json"), JSON.stringify({
    schemaVersion: 1, platform: "darwin", arch: "arm64", components: { rag: { revision: "a".repeat(64) } },
  }));
  fs.copyFileSync(new URL("../../local/local-runtime-manager/update-format-v2.json", import.meta.url),
    path.join(f.runtime, "config/update-format-v2.json"));
  fs.mkdirSync(path.join(f.resources, current ? "new-empty" : "old-empty"));
  fs.writeFileSync(path.join(f.resources, "tool"), "stable bytes");
  fs.chmodSync(path.join(f.resources, "tool"), current ? 0o755 : 0o644);
  fs.writeFileSync(path.join(f.resources, current ? "new-name" : "old-name"), version);
  fs.symlinkSync(current ? "new-name" : "old-name", path.join(f.resources, "current"));
  fs.rmSync(f.packagePath);
  const app = path.resolve(f.resources, "../..");
  execFileSync("/usr/bin/zip", ["-qry", f.packagePath, "LazyMind.app"], { cwd: path.dirname(app) });
  return f;
}

test("Mac delta reproduces the bundle across releases including link, mode and removal changes", { skip: process.platform === "win32" }, async t => {
  const old = macDeltaFixture(t, "r1", "1.0.0", false);
  const previous = macDeltaFixture(t, "r5", "1.4.0", false);
  const next = macDeltaFixture(t, "r6", "1.5.0", true);
  await prepare(old);
  await prepare(previous);
  const deltaSources = [path.join(old.output, "r1"), path.join(previous.output, "r5")];
  const record = await prepare({ ...next, deltaSources });
  const directory = path.join(next.output, "r6");
  const full = path.join(directory, "package.zip");
  assert.deepEqual(fs.readFileSync(full), fs.readFileSync(next.packagePath));
  assert.equal(record.release.package.sha256, (await fingerprint(full)).sha256);
  const tree = archive => archivedTree(t, archive, "LazyMind.app", "darwin");
  for (const source of deltaSources) {
    checkDelta(directory, source, tree(path.join(source, "package.zip")), tree(full), "darwin");
  }
  const repeat = next.output + "-repeat";
  await prepare({ ...next, output: repeat, deltaSources: [...deltaSources].reverse() });
  assert.deepEqual(checkArchives(directory, ["r1", "r5"]), checkArchives(path.join(repeat, "r6"), ["r1", "r5"]));
});

test("explicit delta sources only build the five newest patches", { skip: process.platform === "win32" }, async t => {
  const sources = [];
  for (const patch of [9, 12, 8, 11, 10, 13]) {
    const id = `r${patch}`;
    const f = macDeltaFixture(t, id, `1.0.${patch}`, false);
    await prepare(f);
    sources.push(path.join(f.output, id));
  }
  const next = macDeltaFixture(t, "r14", "1.0.14", true);
  await prepare({ ...next, deltaSources: sources });
  const directory = path.join(next.output, "r14");
  const expected = ["r9", "r10", "r11", "r12", "r13"].sort();
  assert.deepEqual(fs.readdirSync(path.join(directory, "deltas")).sort(), expected.map(id => id + ".zip"));
  const feed = JSON.parse(fs.readFileSync(path.join(directory, "feed.json")));
  assert.deepEqual(Object.keys(feed.fileDelta.sources).sort(), expected);
  const excluded = sources.find(source => path.basename(source) === "r8");
  fs.writeFileSync(path.join(excluded, "package.zip"), "changed after staging");
  await assert.rejects(prepare({ ...next, output: next.output + "-invalid", deltaSources: sources }), /Source package digest mismatch/);
});

test("Mac delta inputs must agree with both complete release archives", { skip: process.platform === "win32" }, async t => {
  for (const change of ["replaced source package", "target resource changed after packing", "different release with same version"]) {
    await t.test(change, async t => {
      const a = macDeltaFixture(t, "r1", "1.0.0", false);
      const b = macDeltaFixture(t, "r6", change === "different release with same version" ? "1.0.0" : "1.5.0", true);
      await prepare(a);
      const source = path.join(a.output, "r1");
      if (change === "replaced source package") fs.copyFileSync(b.packagePath, path.join(source, "package.zip"));
      if (change === "target resource changed after packing") fs.writeFileSync(path.join(b.resources, "new-name"), "different from packaged target");
      await assert.rejects(prepare({ ...b, deltaSources: [source] }), /package|archive|bundle|digest|hash|mismatch|release|version|source/i);
      assert.ok(!fs.existsSync(path.join(b.output, "r6", "release.json")));
      assert.ok(!fs.existsSync(path.join(b.output, "r6", "deltas", "r1.zip")));
    });
  }
});

test("wrong native identity, package format and unpinned sources cannot be staged", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t);
  await assert.rejects(prepare({ ...f, baseURL: "https://other.invalid/" }), /pinned/);
  await assert.rejects(prepare({ ...f, packagePath: "wrong.dmg" }), /package must/);
  fs.writeFileSync(path.join(f.resources, "app-update.yml"), '{"lazymind":{}}');
  await assert.rejects(prepare(f), /does not match/);
  assert.equal(fs.existsSync(f.output), false);
});

test("Mac ZIP must contain the same metadata as the packaged app", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t);
  fs.writeFileSync(path.join(f.runtime, "manifest.json"), '{"version":1,"different":true}');
  await assert.rejects(prepare(f), /ZIP metadata/);
  assert.equal(fs.existsSync(f.output), false);
});

test("client-supported trailing slash origins can generate release artifacts", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t, "https://fixture.invalid/");
  await assert.rejects(prepare({ ...f, baseURL: "https://other.invalid/" }), /pinned/);
  const record = await prepare(f);
  assert.equal(record.release.package.url.startsWith("https://fixture.invalid/"), true);
});

test("Mac native signature identity must match the embedded release identity", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t);
  await assert.rejects(prepareRelease(f, () => ({ status: 0, stderr: "TeamIdentifier=OTHER\nAuthority=Developer ID Application: Other\n" })), /signature does not match/);
  assert.equal(fs.existsSync(f.output), false);
});

test("v2 publication binds the supported LazyLLM lifecycle shapes into its format", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t, "https://fixture.invalid", 2);
  const catalogFile = path.join(f.runtime, "config/python-components.json");
  const catalog = JSON.parse(fs.readFileSync(catalogFile));
  catalog.components.rag = { revision: "a".repeat(64) };
  fs.writeFileSync(catalogFile, JSON.stringify(catalog));
  const recipeFile = path.join(f.runtime, "config/update-format-v2.json");
  const recipe = JSON.parse(fs.readFileSync(new URL("../../local/local-runtime-manager/update-format-v2.json", import.meta.url)));
  fs.writeFileSync(recipeFile, JSON.stringify(recipe));
  f.repack();
  const supported = await prepare(f);
  recipe.lazyllmVariants = [];
  fs.writeFileSync(recipeFile, JSON.stringify(recipe));
  f.repack();
  const restricted = await prepare({ ...f, output: f.output + "-restricted" });
  assert.notEqual(supported.formatProfile, restricted.formatProfile,
    "published format must include exactly the lifecycle shapes recognized by the runtime");
});

test("v2 publication projects real catalog build metadata into the protocol descriptor", { skip: process.platform === "win32" }, async t => {
  const f = fixture(t, "https://fixture.invalid", 2);
  const descriptor = { id: "rag", revision: "a".repeat(64), sha256: "b".repeat(64), tag: "c".repeat(64),
    baseFingerprint: "d".repeat(64), pythonAbi: "cp311", packages: { "owner-fixture": "1" },
    platform: "darwin", arch: "arm64", filename: "rag.zip",
    url: "https://fixture.invalid/rag.zip", catalogUrl: "https://fixture.invalid/python-components.json",
    sizeBytes: 1, unpackedBytes: 1 };
  const catalogFile = path.join(f.runtime, "config/python-components.json");
  const catalog = JSON.parse(fs.readFileSync(catalogFile));
  catalog.components.rag = { ...descriptor, schemaVersion: 1, signingMode: "developer-id" };
  fs.writeFileSync(catalogFile, JSON.stringify(catalog));
  fs.copyFileSync(new URL("../../local/local-runtime-manager/update-format-v2.json", import.meta.url),
    path.join(f.runtime, "config/update-format-v2.json"));
  f.repack();
  const record = await prepare(f);
  assert.deepEqual(record.componentDescriptor, descriptor);
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(f.output, "r1/components.json"))), catalog,
    "the exact signed catalog retains its native build metadata");
});
