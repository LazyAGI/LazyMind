import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const { prepareDesktopStartup } = createRequire(import.meta.url)("../electron/src/update-startup.js");

test("completed bootstrap returns its recovered custom runtime to the Desktop caller", async () => {
  const result = await prepareDesktopStartup({
    isPackaged: true, ownerToken: "fixture-owner",
    invoke: async action => {
      assert.equal(action, "update-bootstrap");
      return JSON.stringify({ status: "allowed", runtimeRoot: "/fixture/custom-runtime" });
    },
  });
  assert.deepEqual(result, { allowed: true, runtimeStarted: false, runtimeRoot: "/fixture/custom-runtime" });
});

for (const [reason, details] of [
  ["update_service_exited", { exitCode: 17 }],
  ["update_service_exited", { exitCode: 0 }],
  ["update_service_start_failed", {}],
  ["update_service_identity_failed", {}],
]) test(`Windows startup reports the service for ${reason}`, async () => {
  const transactionId = "a".repeat(32), owner = "fixture-owner";
  const answers = {
    inspect: { status: "maintenance_required", transactionId, owner, targetReleaseId: "target", targetVersion: "1.1.0",
      dataProfile: "known", sourceHadRAG: false, componentMode: "absent" },
    activate: { status: "activated", transactionId, owner },
    up: { status: "blocked", reason, service: "sqlite-server", ...details },
  };
  const calls = [];
  const result = prepareDesktopStartup({ isPackaged: true, platform: "win32", ownerToken: owner,
    currentReleaseId: "target", currentVersion: "1.1.0", invoke: async (cmd, args) => {
      const action = cmd === "update-bootstrap" ? args[args.indexOf("--action") + 1] : cmd;
      calls.push(action);
      return JSON.stringify(answers[action] || {});
    } });
  await assert.rejects(result, { code: reason, service: "sqlite-server", ...details });
  assert.ok(!calls.includes("complete"));
});
