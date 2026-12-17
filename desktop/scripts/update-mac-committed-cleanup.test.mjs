import test from "node:test";
import assert from "node:assert/strict";
import { prepareDesktopStartup } from "../electron/src/update-startup.js";

test("only a released Mac update schedules cleanup without delaying readiness", async t => {
  const transactionId = "1".repeat(32), owner = "test-owner";
  const peer = { transactionId, owner, ready: true, sealed: true };
  const responses = {
    inspect: { status: "maintenance_required", phase: "installing", targetReleaseId: "b",
      targetVersion: "1.2.3", componentMode: "absent", sourceHadRAG: false, componentsPrepared: true, dataProfile: "p" },
    activate: { status: "activated" },
    up: { status: "ready", bootstrap: true },
    verify: { status: "ready", releaseId: "b", version: "1.2.3", dataProfile: "p",
      dirty: false, components: {}, peers: { core: peer, scan: peer } },
  };
  for (const scenario of ["pending cleanup", "cleanup fails", "release failed", "no cleanup flag", "windows"]) {
    await t.test(scenario, { timeout: 3000 }, async () => {
      const calls = [];
      const attempt = prepareDesktopStartup({
        platform: scenario === "windows" ? "win32" : "darwin", isPackaged: true,
        currentReleaseId: "b", currentVersion: "1.2.3", ownerToken: owner,
        async invoke(command, args) {
          const action = args[1];
          calls.push([command, ...args]);
          if (action === "cleanup-committed") {
            if (scenario === "cleanup fails") throw new Error("fixture cleanup failed");
            return new Promise(() => {});
          }
          const reply = action === "complete"
            ? { status: "completed", peersReleased: { core: scenario !== "release failed", scan: true },
              cleanupPending: scenario !== "no cleanup flag" }
            : responses[action];
          return JSON.stringify({ transactionId, owner, ...reply });
        },
      });
      if (scenario === "release failed") await assert.rejects(attempt, { code: "update_release_failed" });
      else assert.equal((await attempt).allowed, true);
      await new Promise(resolve => setImmediate(resolve));
      const expected = ["pending cleanup", "cleanup fails"].includes(scenario)
        ? [["update-bootstrap", "--action", "cleanup-committed", "--transaction-id", transactionId]] : [];
      assert.equal(calls[4][2], "complete");
      assert.deepEqual(calls.slice(5), expected);
    });
  }
});
