import assert from "node:assert/strict";
import path from "node:path";
import test from "node:test";
import { createRequire } from "node:module";

const { createDesktopUpdater } = createRequire(import.meta.url)("../electron/src/update-controller.js");
const transactionId = "a".repeat(32);
const dataProfile = "known-v1";
const artifact = digit => ({ sha256: digit.repeat(64), size: 100, url: "https://fixture.invalid/" + digit });

function setup(t, platform, scenario = "idle") {
  const win = platform === "windows";
  const config = { mode: win ? "windows-policy" : "official", platform, arch: win ? "amd64" : "arm64",
    releaseId: "r10", version: "1.0.10", updaterProtocol: 2, channel: "stable" };
  const next = { releaseId: "r100", version: "1.0.100", package: artifact("1"), components: artifact("2"),
    feed: artifact("3"), ...(win && { installedManifest: artifact("4") }) };
  const policy = { policySequence: 5, policyDigest: "5".repeat(64) };
  const decision = { ...policy, status: "direct", next, source: { releaseId: config.releaseId, package: artifact("6") }, route: ["r100"] };
  const cache = name => path.resolve("fixture-cache", name);
  const manifest = { size: 42, sha256: "7".repeat(64) }, macPackage = { size: 83, sha256: "8".repeat(64) };
  const receipt = { ...policy, status: "downloaded", releaseId: next.releaseId, version: next.version,
    cdc: { sourceReleaseId: config.releaseId, targetPackageSHA256: next.package.sha256, manifest, ...(!win && { macPackage }) },
    packagePath: cache(win ? manifest.sha256 + ".cdc-manifest.json.gz" : macPackage.sha256 + ".mac.zip"),
    feedPath: cache(next.feed.sha256 + ".feed.json"), componentsPath: cache("components.json"),
    ...(win && { installedManifestPath: cache("installed-manifest.json") }) };
  const events = [];
  let saved, checks = 0, pauses = 0, active = false, interrupted = false, elapsed = 0;
  const busy = scenario.startsWith("expired");
  const updater = createDesktopUpdater({
    currentVersion: config.version, readLocalState: async () => ({ dataProfile, dirty: false, components: {} }),
    invokeHelper: async (command, request) => {
      if (command === "config") return { status: "enabled", config };
      if (command === "download") {
        assert.equal(request.fileDelta, undefined);
        events.push(request.cdc ? "increment" : "full");
        return receipt;
      }
      assert.equal(command, "discover");
      if (!checks++) return decision;
      events.push("recheck");
      const fresh = structuredClone(decision);
      if (scenario === "feed") fresh.next.feed = artifact("9");
      if (scenario === "digest") fresh.policyDigest = "f".repeat(64);
      if (scenario === "sequence") fresh.policySequence++;
      if (scenario === "bridge") fresh.status = "bridge";
      if (scenario === "revoked") fresh.status = "blocked";
      return fresh;
    },
    downloadIntent: { read() {}, clear() {}, write(record) { if (record.transactionId) events.push("bound-" + record.transactionId); } },
    installIntent: { read: () => saved, clear() { saved = undefined; }, write(record, expired) {
        if (record.phase === "installing") assert.equal(Boolean(expired), busy);
        saved = record;
      },
      cancelFailedStop(id) { assert.equal(id, transactionId); events.push("cancel-stop"); saved = undefined; } },
    clock: { now: () => elapsed, setTimeout: (fn, ms) => setImmediate(() => { elapsed += ms; fn(); }), clearTimeout: clearImmediate },
    nativeInstaller: { capability: () => ({ supported: true, cdc: true }), dispose() {},
      async prepare(input) {
        events.push("prepared");
        assert.deepEqual(input.receipt.cdc, receipt.cdc);
        if (win) assert.equal(input.transactionId, transactionId);
        return { async install() { events.push("handoff"); return { handoff: true }; }, dispose() { events.push("disposed"); } };
      } },
    runtime: {
      async prepareComponents() { return { status: "prepared", transactionId, dataProfile, sourceHadRAG: false, componentMode: "absent" }; },
      async verifyComponents() { events.push("verified"); return { dataProfile }; },
      async status() {
        if (busy) return { active: 1 };
        if (scenario === "busy" && events.includes(9) && !interrupted) {
          interrupted = true;
          events.push("new task");
          return { active: 1 };
        }
        return { active: 0 };
      },
      async pause(epoch) {
        events.push("pause");
        active = busy || (scenario === "race" && !pauses++);
        return { active: Number(active), paused: scenario !== "expired unpaused", epoch };
      },
      async resume() { events.push("resume"); active = false; },
      async stop(epoch, expired) {
        events.push("stop");
        assert.equal(Boolean(expired), active);
        assert.equal(saved.phase, "installing");
        assert.equal(saved.epoch, epoch);
        assert.equal(saved.transactionId, transactionId);
        if (scenario.endsWith("stop failure")) throw Object.assign(new Error(), { code: "stop_failed" });
      },
    },
  });
  updater.subscribe(s => { if (s.phase === "countdown") events.push(s.secondsRemaining); });
  t.after(() => updater.dispose());
  return { updater, receipt, events, saved: () => saved };
}

for (const platform of ["windows", "darwin"]) {
  for (const scenario of ["idle", "busy", "race", "later", "stop failure", "expired", "expired unpaused", "expired stop failure", "revoked", "feed", "digest", "sequence", "bridge"]) {
    test("CDC " + platform + " admission and handoff / " + scenario, async t => {
      const { updater, events, saved } = setup(t, platform, scenario);
      assert.equal((await updater.check()).phase, "available");
      await updater.install("r100");
      for (let n = 0; n < 130; n++) {
        await new Promise(resolve => setImmediate(resolve));
        if (scenario === "later" && events.includes(9)) { await updater.later(); break; }
        if (events.includes("disposed") || ["error", "repair"].includes(updater.getState().phase)) break;
      }
      const state = updater.getState();
      assert.deepEqual(events.slice(0, 2), platform === "windows" ? ["increment", "bound-" + transactionId] : ["increment", "prepared"]);
      assert.ok(events.includes("disposed"), JSON.stringify({ state, events }));
      if (scenario === "later") {
        assert.ok(events.includes(9));
        assert.equal(saved(), undefined);
        assert.equal(state.updating, false);
        assert.ok(!events.some(event => ["pause", "stop", "handoff"].includes(event)));
        return;
      }
      const countdown = [10, 9, 8, 7, 6, 5, 4, 3, 2, 1];
      const seen = events.slice(events.indexOf("prepared"));
      const attempt = [...countdown, "recheck", "verified", "pause"];
      if (scenario === "expired unpaused") {
        assert.equal(state.reason, "task_state_unknown");
        assert.ok(!events.includes("stop") && !events.includes("handoff"));
        return;
      }
      if (scenario.endsWith("stop failure")) {
        assert.deepEqual(seen, ["prepared", ...attempt, "stop", "cancel-stop", "disposed", "resume"]);
        assert.equal(saved(), undefined);
        assert.equal(state.reason, "stop_failed");
        return;
      }
      if (!["idle", "busy", "race", "expired"].includes(scenario)) {
        assert.equal(state.reason, "offer_changed");
        assert.deepEqual(seen, ["prepared", ...countdown, "recheck", "disposed"]);
        return;
      }
      assert.deepEqual(seen, ["prepared", ...(scenario === "busy" ? [10, 9, "new task"] : []),
        ...(scenario === "race" ? [...attempt, "resume"] : []),
        ...attempt, "stop", "handoff", "disposed"]);
      assert.equal(state.phase, "installing");
      updater.completeNativeStartup("b".repeat(32));
      assert.equal(updater.getState().phase, "installing");
      updater.completeNativeStartup(transactionId);
      assert.equal(updater.getState().phase, "installed");
    });
  }
  for (const bad of ["source", "target", "digest", "sequence", "feed", "path", "mixed", "retired"]) {
    test("CDC " + platform + " rejects foreign receipt / " + bad, async t => {
      const { updater, receipt, events } = setup(t, platform);
      if (bad === "source") receipt.cdc.sourceReleaseId = "r9";
      if (bad === "target") receipt.cdc.targetPackageSHA256 = "a".repeat(64);
      if (bad === "digest") receipt.policyDigest = "1".repeat(64);
      if (bad === "sequence") receipt.policySequence++;
      if (bad === "feed") receipt.feedPath = path.resolve("fixture-cache", "f".repeat(64) + ".feed.json");
      if (bad === "path") receipt.packagePath += ".tmp";
      if (bad === "mixed" || bad === "retired") receipt.fileDelta = { ...receipt.cdc, path: receipt.packagePath, sourcePackageSHA256: "6".repeat(64) };
      if (bad === "retired") delete receipt.cdc;
      assert.equal((await updater.check()).phase, "available");
      const result = await updater.download("r100");
      assert.equal(result.phase, "error");
      assert.equal(result.reason, "helper_protocol");
      assert.deepEqual(events, ["increment"]);
    });
  }
}
