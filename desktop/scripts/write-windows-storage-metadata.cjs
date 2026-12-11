const { createHash } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");

function writeWindowsStorageMetadata(appDir, installerResources) {
  const metadataPath = path.join(installerResources, "lazymind-installer-metadata.nsh");
  let metadata = fs.readFileSync(metadataPath, "utf8");
  let shippedBytes = 0;
  let longestPath = 0;
  const files = [];
  const buffer = Buffer.alloc(1024 * 1024);
  const pending = [appDir];
  while (pending.length) {
    const directory = pending.pop();
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      const file = path.join(directory, entry.name);
      if (entry.isSymbolicLink()) throw new Error(`Installer payload contains a directory link: ${file}`);
      if (entry.isDirectory()) pending.push(file);
      else if (entry.isFile()) {
        const relativePath = path.relative(appDir, file);
        const size = fs.statSync(file).size;
        const hash = createHash("sha256");
        const descriptor = fs.openSync(file, "r");
        try {
          let length;
          while ((length = fs.readSync(descriptor, buffer, 0, buffer.length, null)) > 0) {
            hash.update(buffer.subarray(0, length));
          }
        } finally {
          fs.closeSync(descriptor);
        }
        files.push({ path: relativePath.split(path.sep).join("/"), size, sha256: hash.digest("hex") });
        shippedBytes += size;
        longestPath = Math.max(longestPath, relativePath.length);
      }
    }
  }
  const declaredPath = Number(metadata.match(/!define LAZYMIND_MAX_RELATIVE_PATH_LENGTH (\d+)/)?.[1] || 0);
  metadata = metadata.replace(/!define LAZYMIND_MAX_RELATIVE_PATH_LENGTH \d+/, `!define LAZYMIND_MAX_RELATIVE_PATH_LENGTH ${Math.max(declaredPath, longestPath)}`);
  metadata = metadata.replace(/^!define LAZYMIND_SHIPPED_APP_BYTES .*\r?\n?/m, "");
  fs.writeFileSync(metadataPath, `${metadata.trimEnd()}\n!define LAZYMIND_SHIPPED_APP_BYTES ${shippedBytes}\n`);
  fs.writeFileSync(path.join(path.dirname(metadataPath), "lazymind-payload.json"), JSON.stringify({ version: 1, files }));
}

if (require.main === module) {
  writeWindowsStorageMetadata(process.argv[2], process.argv[3]);
}

module.exports = { writeWindowsStorageMetadata };
