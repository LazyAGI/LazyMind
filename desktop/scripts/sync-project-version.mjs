import { readFileSync, writeFileSync } from "node:fs";

// Keep a source snapshot inside the standalone frontend build context.
const manifest = new URL("../electron/package.json", import.meta.url);
const { version } = JSON.parse(readFileSync(manifest, "utf8"));
const target = new URL("../../frontend/project-version.json", import.meta.url);
writeFileSync(target, `${JSON.stringify({ version }, null, 2)}\n`);
