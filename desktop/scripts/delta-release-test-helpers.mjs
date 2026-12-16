import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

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
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "package-oracle-"));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  execFileSync("/usr/bin/unzip", ["-q", archive, "-d", directory]);
  return installedTree(path.join(directory, relativeRoot), platform);
}
