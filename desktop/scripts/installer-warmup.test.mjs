import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import test from "node:test";

const require = createRequire(import.meta.url);
const {
  assertMaintenanceRuntimeStopped,
  installerWarmupWebPreferences,
  macWarmupCompleted,
  macWarmupMarkerPath,
  markMacWarmupCompleted,
  runInstallerWarmupLifecycle,
} = require("../electron/src/installer-warmup.js");

test("both Windows manual install modes request cluster without running an installer download", () => {
  const nsis = readFileSync(new URL("../installer/installer.nsh", import.meta.url), "utf8");
  const install = nsis.split(/!macro customInstall\r?\n/)[1].split("!macroend")[0];
  const beforeWarmup = install.split('${If} $InstallTypeChoice == "full"')[0];
  const request = beforeWarmup.split("!insertmacro LMCommitInstall")[1].split("${IfNot} ${isUpdated}")[1]?.split("${EndIf}")[0];
  assert.ok(request?.includes('"$LMDataRoot\\state\\cluster-install"'));
  assert.match(request, /FileWrite \$\d "\$\{VERSION\}"/);
  assert.doesNotMatch(request, /Exec/);
  assert.equal(install.match(/cluster-install/g)?.length, 1);
});

test("installer warmup uses an isolated in-memory Electron session", () => {
  const preferences = installerWarmupWebPreferences();

  assert.equal(preferences.partition, "lazymind-installer-warmup");
  assert.equal(preferences.partition.startsWith("persist:"), false);
  assert.equal(preferences.contextIsolation, true);
  assert.equal(preferences.nodeIntegration, false);
  assert.equal(preferences.sandbox, true);
});

function readyStatus() {
  return {
    overallStatus: "ready",
    ownerMatched: true,
    config: { frontendPort: 8090 },
    services: { frontend: { status: "running" } },
  };
}

function stoppedStatus() {
  return {
    overallStatus: "stopped",
    ownerMatched: true,
    config: { frontendPort: 8090 },
    services: {
      frontend: { status: "stopped" },
      "process-supervisor": { status: "stopped" },
    },
  };
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, resolve, reject };
}

test("installer warmup waits for verified runtime shutdown before disposing its renderer", async () => {
  const events = [];
  const shutdown = deferred();
  let statusReads = 0;
  const run = runInstallerWarmupLifecycle({
    startRuntime: async () => events.push("start"),
    readStatus: async () => (++statusReads === 1 ? readyStatus() : stoppedStatus()),
    createRenderer: () => ({ id: "renderer" }),
    loadRenderer: async () => events.push("render"),
    stopRuntime: async () => {
      events.push("stop-started");
      await shutdown.promise;
      events.push("stop-finished");
    },
    disposeRenderer: () => events.push("disposed"),
    log: () => {},
  });

  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(events, ["start", "render", "stop-started"]);
  shutdown.resolve();
  await run;
  assert.deepEqual(events, ["start", "render", "stop-started", "stop-finished", "disposed"]);
});

test("installer warmup still cleans up after renderer failure", async () => {
  const events = [];
  let statusReads = 0;
  await assert.rejects(runInstallerWarmupLifecycle({
    startRuntime: async () => events.push("start"),
    readStatus: async () => (++statusReads === 1 ? readyStatus() : stoppedStatus()),
    createRenderer: () => ({ id: "renderer" }),
    loadRenderer: async () => {
      events.push("render");
      throw new Error("renderer failed");
    },
    stopRuntime: async () => events.push("stop"),
    disposeRenderer: () => events.push("disposed"),
    log: () => {},
  }), /renderer failed/);
  assert.deepEqual(events, ["start", "render", "stop", "disposed"]);
});

test("installer warmup fails when shutdown cannot be verified", async () => {
  let statusReads = 0;
  await assert.rejects(runInstallerWarmupLifecycle({
    startRuntime: async () => {},
    readStatus: async () => (++statusReads === 1 ? readyStatus() : {
      ...stoppedStatus(),
      overallStatus: "ready",
      services: { frontend: { status: "running" } },
    }),
    createRenderer: () => ({}),
    loadRenderer: async () => {},
    stopRuntime: async () => {},
    disposeRenderer: () => {},
    log: () => {},
  }), /did not stop cleanly/);
});

test("maintenance stopped verification rejects mismatched ownership", () => {
  assert.throws(
    () => assertMaintenanceRuntimeStopped({ ...stoppedStatus(), ownerMatched: false }),
    /ownerMatched=false/,
  );
});

test("macOS installation warmup marker is version-specific and written atomically", () => {
  const userDataDir = mkdtempSync(path.join(tmpdir(), "lazymind-warmup-"));
  const markerPath = macWarmupMarkerPath(userDataDir);

  assert.equal(macWarmupCompleted(markerPath, "0.1.0"), false);
  markMacWarmupCompleted(markerPath, "0.1.0");
  assert.equal(macWarmupCompleted(markerPath, "0.1.0"), true);
  assert.equal(macWarmupCompleted(markerPath, "0.2.0"), false);
  assert.equal(JSON.parse(readFileSync(markerPath, "utf8")).completed, true);
});
