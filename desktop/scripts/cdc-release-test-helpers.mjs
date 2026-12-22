import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { gunzipSync, inflateSync } from "node:zlib";
import { archivedTree } from "./delta-release-test-helpers.mjs";

const sha = data => createHash("sha256").update(data).digest("hex");

// Derive the expected inventory independently from the final package, not the build directory.
export function checkCDCRelease(t, directory, original) {
  const packs = new Map();
  const read = name => fs.readFileSync(path.join(directory, name));
  const { release } = JSON.parse(read("release.json"));
  const mac = release.platform === "darwin";
  const full = path.join(directory, mac ? "package.zip" : "package.exe");
  const bytes = fs.readFileSync(full);
  assert.deepEqual(bytes, fs.readFileSync(original));
  assert.equal(sha(bytes), release.package.sha256);
  const tree = archivedTree(t, full, mac ? "LazyMind.app" : "", release.platform);
  const feed = JSON.parse(read("feed.json"));
  assert.equal(sha(read("feed.json")), release.feed.sha256);
  assert.equal(read("feed.json").length, release.feed.size);
  assert.equal(feed.fileDelta, undefined);
  assert.ok(!fs.existsSync(path.join(directory, "deltas")));
  const pin = mac ? feed.cdc : feed.windowsCDC?.index;
  assert.equal(mac ? feed.windowsCDC : feed.cdc, undefined);
  assert.equal(pin?.version, 1, "the staged full package must publish its own CDC index");
  const raw = read("cdc-manifest.json.gz");
  assert.deepEqual(pin, { version: 1, size: raw.length, sha256: sha(raw) });
  const index = JSON.parse(gunzipSync(raw));
  assert.deepEqual([index.version, index.targetReleaseId, index.targetPackageSHA256, index.platform, index.arch],
    [1, release.releaseId, sha(bytes), release.platform, release.arch]);
  for (const name of fs.readdirSync(path.join(directory, "packs"))) {
    const data = read("packs/" + name);
    const id = sha(data);
    assert.equal(name, id + ".pack");
    assert.ok(!packs.has(id), "historical pack was emitted again");
    packs.set(id, data);
  }
  const files = new Map();
  for (const entry of index.files) {
    const data = Buffer.concat(entry.chunks.map(key => {
      const span = index.chunks[key], pack = packs.get(span.pack);
      assert.equal(pack.length, span.packSize);
      const part = inflateSync(pack.subarray(span.offset, span.offset + span.length));
      assert.equal(sha(part), key);
      return part;
    }));
    assert.equal(data.length, entry.size);
    assert.equal(sha(data), entry.sha256);
    assert.equal(tree.get(entry.path)?.sha256, entry.sha256);
    assert.ok(!files.has(entry.path));
    files.set(entry.path, data);
  }
  assert.equal(files.size, [...tree.values()].filter(e => e.type === "file").length);
  assert.deepEqual(files.get((mac ? "Contents/Resources" : "resources") + "/runtime/config/python-components.json"), read("components.json"));
  if (mac) {
    const descriptor = read("cdc-mac-install.json.gz");
    assert.deepEqual(feed.macInstall, { size: descriptor.length, sha256: sha(descriptor) });
    const recipe = JSON.parse(gunzipSync(descriptor));
    const layout = inflateSync(Buffer.from(recipe.layout, "base64"));
    const missing = new Set(files.keys());
    let offset = 0;
    const parts = [];
    for (const file of recipe.files) {
      assert.ok(missing.delete(file.path), "unexpected or repeated Mac file");
      assert.ok(Number.isSafeInteger(file.at) && file.at > offset && file.at < layout.length);
      assert.equal(files.get(file.path).length, file.size);
      parts.push(layout.subarray(offset, file.at), files.get(file.path));
      offset = file.at;
    }
    assert.equal(missing.size, 0, "all regular file bodies must come from CDC");
    const zip = Buffer.concat([...parts, layout.subarray(offset)]);
    assert.equal(sha(zip), recipe.sha256);
    assert.equal(zip.length, recipe.size);
    const file = path.join(path.dirname(directory), "reconstructed-" + release.releaseId + ".zip");
    fs.writeFileSync(file, zip, { flag: "wx" });
    assert.deepEqual(archivedTree(t, file, "LazyMind.app", "darwin"), tree);
  } else {
    assert.deepEqual(files.get("resources/installed-manifest.json"), read("installed-manifest.json"));
    assert.equal(sha(read("installed-manifest.json")), release.installedManifest.sha256);
    assert.deepEqual(feed.windowsInventory, { version: 1, targetReleaseId: release.releaseId,
      targetPackageSHA256: sha(bytes), emptyDirectories: ["resources/empty"] });
    assert.deepEqual(feed.windowsUninstaller, { size: 42, sha256: "f".repeat(64) });
  }
}
