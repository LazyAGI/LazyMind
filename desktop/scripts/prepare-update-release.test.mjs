import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { execFileSync } from "node:child_process";
import test from "node:test";
import { prepareRelease, fingerprint } from "./prepare-update-release.mjs";
import { checkCDCRelease } from "./cdc-release-test-helpers.mjs";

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
  assert.equal(fs.existsSync(path.join(staged, "cdc-manifest.json.gz")), false);
  assert.equal(record.manifestSHA256, (await fingerprint(path.join(f.runtime, "manifest.json"))).sha256);
  await assert.rejects(prepare(f), /already exists/);
});

function macPackageFixture(t, id, version, current) {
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

test("ordinary Mac v2 builds independently reconstruct each full package from CDC", { skip: process.platform === "win32" }, async t => {
  for (const n of [1, 10, 100]) {
    const id = "r" + n;
    const f = macPackageFixture(t, id, "1.0." + n, n !== 1);
    await prepare(f);
    checkCDCRelease(t, path.join(f.output, id), f.packagePath);
  }
});

test("Mac application bytes must still match the ZIP before publishing CDC", { skip: process.platform === "win32" }, async t => {
  const f = macPackageFixture(t, "r100", "1.0.100", true);
  fs.writeFileSync(path.join(f.resources, "tool"), "changed after ZIP creation");
  await assert.rejects(prepare(f));
  assert.ok(!fs.existsSync(path.join(f.output, "r100")));
});

test("v2 cannot silently stage a full-only release when CDC generation fails", { skip: process.platform === "win32" }, async t => {
  const f = macPackageFixture(t, "r1", "1.0.1", true);
  const original = process.env.PATH;
  const tools = path.join(f.output, "tools");
  fs.mkdirSync(tools, { recursive: true });
  fs.writeFileSync(path.join(tools, "go"), '#!/bin/sh\ntouch "$0.invoked"\nexit 1\n', { mode: 0o755 });
  try {
    process.env.PATH = tools + path.delimiter + original;
    await assert.rejects(prepare(f));
  } finally {
    process.env.PATH = original;
  }
  assert.ok(fs.existsSync(path.join(tools, "go.invoked")));
  assert.ok(!fs.existsSync(path.join(f.output, "r1")));
});

test("Mac full release rejects retired pair input without emitting an offer", { skip: process.platform === "win32" }, async t => {
  const source = macPackageFixture(t, "r1", "1.0.0", false);
  const target = macPackageFixture(t, "r6", "1.5.0", true);
  await prepare(source);
  const directory = path.join(source.output, "r1");
  assert.equal(JSON.parse(fs.readFileSync(path.join(directory, "feed.json"))).fileDelta, undefined);
  await assert.rejects(prepare({ ...target, deltaSources: [directory] }), /delta|unsupported/i);
  assert.ok(!fs.existsSync(path.join(target.output, "r6")));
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

test("v2 publication uses the service migration protocol independently of SQLite schemas", { skip: process.platform === "win32" }, async t => {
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
  const marker = { version: 2, migration: "service" };
  assert.deepEqual(recipe, marker);
  assert.equal(supported.formatProfile, "format-v2-" + createHash("sha256").update(JSON.stringify(marker)).digest("hex"));
  fs.writeFileSync(recipeFile, JSON.stringify({ ...marker, migration: "unknown" }));
  f.repack();
  await assert.rejects(() => prepare({ ...f, output: f.output + "-invalid" }), /format|migration/i);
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
