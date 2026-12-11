import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { accessWorkflowAskDraft } from "../electron/src/workflow-ask-draft.js";

test("a fresh process can restore the PPT selections for the original user and card", (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "lazymind-workflow-ask-"));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const scope = ["owner", "conversation", "history", "ppt-background"];
  const answers = { 0: { type: "boolean", value: "__ask_user_yes__" } };
  assert.equal(accessWorkflowAskDraft(directory, scope), null);
  accessWorkflowAskDraft(directory, scope, { 0: { type: "boolean", value: "__ask_user_no__" } });
  accessWorkflowAskDraft(directory, scope, answers);

  const modulePath = fileURLToPath(new URL("../electron/src/workflow-ask-draft.js", import.meta.url));
  const restored = execFileSync(process.execPath, ["-e", `
    const { accessWorkflowAskDraft } = require(process.argv[1]);
    const state = accessWorkflowAskDraft(process.argv[2], JSON.parse(process.argv[3]));
    process.stdout.write(JSON.stringify(state));
  `, modulePath, directory, JSON.stringify(scope)], { encoding: "utf8" });
  assert.deepEqual(JSON.parse(restored), answers);
  assert.equal(accessWorkflowAskDraft(directory, ["another-owner", ...scope.slice(1)]), null);
  assert.equal(accessWorkflowAskDraft(directory, [...scope.slice(0, 3), "new-card"]), null);
  accessWorkflowAskDraft(directory, scope, null);
  assert.equal(accessWorkflowAskDraft(directory, scope), null);
});
