const fs = require("node:fs");
const path = require("node:path");
const { createHash, randomUUID } = require("node:crypto");

const maxDraftBytes = 64 * 1024;

function accessWorkflowAskDraft(directory, scope, answers) {
  if (!Array.isArray(scope) || scope.length !== 4
    || scope.some(value => typeof value !== "string" || !value.trim() || value.length > 512)) {
    throw new Error("Invalid workflow question scope");
  }
  const name = createHash("sha256").update(JSON.stringify(scope)).digest("hex");
  const filename = path.join(directory, `${name}.json`);
  if (answers === undefined) {
    try {
      if (fs.statSync(filename).size > maxDraftBytes) throw new Error("Workflow question draft is too large");
      return JSON.parse(fs.readFileSync(filename, "utf8"));
    } catch (error) {
      if (error.code === "ENOENT") return null;
      throw error;
    }
  }
  if (answers === null) {
    fs.rmSync(filename, { force: true });
    return null;
  }
  if (typeof answers !== "object" || Array.isArray(answers)) throw new Error("Invalid workflow question draft");
  const json = JSON.stringify(answers);
  if (Buffer.byteLength(json) > maxDraftBytes) throw new Error("Workflow question draft is too large");
  fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
  const temporary = `${filename}.${randomUUID()}.tmp`;
  try {
    fs.writeFileSync(temporary, json, { mode: 0o600, flag: "wx" });
    fs.renameSync(temporary, filename);
  } finally {
    fs.rmSync(temporary, { force: true });
  }
  return null;
}

module.exports = { accessWorkflowAskDraft };
