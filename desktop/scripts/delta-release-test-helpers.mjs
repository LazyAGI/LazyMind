import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { isDeepStrictEqual } from "node:util";

const digest = bytes => createHash("sha256").update(bytes).digest("hex");

// Independent oracle for the final install tree, including links and empty directories.
export function installedTree(root, platform) {
  const entries = new Map();
  function visit(relative) {
    for (const name of fs.readdirSync(path.join(root, relative)).sort()) {
      const key = path.posix.join(relative, name);
      const filename = path.join(root, key);
      const stat = fs.lstatSync(filename);
      const mode = platform === "darwin" ? stat.mode & 0o777 : undefined;
      if (stat.isSymbolicLink()) {
        entries.set(key, { type: "link", target: fs.readlinkSync(filename) });
      } else if (stat.isDirectory()) {
        entries.set(key, { type: "directory", mode });
        visit(key);
      } else {
        assert.ok(stat.isFile());
        entries.set(key, { type: "file", mode, sha256: digest(fs.readFileSync(filename)) });
      }
    }
  }
  visit("");
  return entries;
}

export function archivedTree(t, archive, relativeRoot, platform) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "delta-oracle-"));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  execFileSync("/usr/bin/unzip", ["-q", archive, "-d", directory]);
  return installedTree(path.join(directory, relativeRoot), platform);
}

export function checkArchives(directory, ids) {
  const deltas = path.join(directory, "deltas");
  const names = fs.readdirSync(deltas).sort();
  assert.deepEqual(names, ids.map(id => id + ".zip").sort());
  return names.map(name => digest(fs.readFileSync(path.join(deltas, name))));
}

export function checkDelta(directory, sourceDirectory, source, target, platform) {
  const release = dir => JSON.parse(fs.readFileSync(path.join(dir, "release.json"))).release;
  const sourceRelease = release(sourceDirectory), targetRelease = release(directory);
  const sourceId = sourceRelease.releaseId, targetId = targetRelease.releaseId;
  const archive = path.join(directory, "deltas", sourceId + ".zip");
  assert.ok(fs.existsSync(archive), "compatible source must produce a direct delta: " + sourceId);
  const list = execFileSync("/usr/bin/unzip", ["-Z1", archive], { encoding: "utf8" }).trim().split("\n");
  assert.equal(new Set(list).size, list.length, "duplicate ZIP entry");
  const read = name => execFileSync("/usr/bin/unzip", ["-p", archive, name]);
  const delta = JSON.parse(read("delta.json"));
  assert.equal(delta.sourceReleaseId, sourceId);
  assert.equal(delta.targetReleaseId, targetId);
  assert.equal(delta.platform, platform);
  const fullName = platform === "darwin" ? "package.zip" : "package.exe";
  for (const [dir, release, hash] of [[sourceDirectory, sourceRelease, delta.sourcePackageSHA256], [directory, targetRelease, delta.targetPackageSHA256]]) {
    const fullHash = digest(fs.readFileSync(path.join(dir, fullName)));
    assert.equal(hash, fullHash);
    assert.equal(release.package.sha256, fullHash);
  }
  const result = new Map(source);
  const expectedPayloads = new Set(["delta.json"]);
  const changed = new Set([...target.keys()].filter(name => !isDeepStrictEqual(source.get(name), target.get(name))));
  assert.deepEqual(delta.entries.map(entry => entry.path).sort(), [...changed].sort(), "exact changed paths");
  assert.deepEqual([...delta.remove].sort(), [...source.keys()].filter(name => !target.has(name)).sort());
  for (const name of delta.remove) {
    assert.ok(source.has(name) && !target.has(name), "unexpected removal: " + name);
    assert.ok(result.delete(name));
  }
  for (const entry of delta.entries) {
    const previous = source.get(entry.path);
    if (entry.type === "file") {
      if (previous?.sha256 !== entry.sha256) {
        const member = "files/" + entry.path;
        assert.ok(!expectedPayloads.has(member));
        expectedPayloads.add(member);
        assert.equal(digest(read(member)), entry.sha256);
      }
      result.set(entry.path, { type: "file", mode: platform === "darwin" ? entry.mode : undefined, sha256: entry.sha256 });
    } else if (entry.type === "directory") {
      result.set(entry.path, { type: "directory", mode: platform === "darwin" ? entry.mode : undefined });
    } else {
      assert.equal(entry.type, "link");
      assert.equal(platform, "darwin");
      result.set(entry.path, { type: "link", target: entry.target });
    }
  }
  assert.deepEqual(new Set(list), expectedPayloads, "only changed file bytes should be transported");
  assert.deepEqual(result, target, "applying the published operations must reproduce the complete target");
  return fs.readFileSync(archive);
}
