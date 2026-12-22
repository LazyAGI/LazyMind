import assert from "node:assert/strict";
import path from "node:path";
import test from "node:test";
import { createRequire } from "node:module";

const { createDesktopUpdater } = createRequire(import.meta.url)("../electron/src/update-controller.js");
const stable = { releaseId: "stable", version: "1.1.0" };
const beta = { releaseId: "beta", version: "1.2.0-beta.1" };
const alice = "a".repeat(64), bob = "b".repeat(64);
const pin = key => ({ sha256: key.repeat(64), size: 50, url: "https://fixture.invalid/" + key });
const policy = { policyDigest: "5".repeat(64), policySequence: 3 };
const profile = "format-v2-fixture";

function setup(t, platform, scenario) {
  const win = platform === "windows";
  const config = { mode: win ? "windows-policy" : "official", platform, updaterProtocol: 2, channel: "tag",
    arch: win ? "amd64" : "arm64", version: "1.0.0", releaseId: "base", audience: "official" };
  const pending = { version: 1, sourceVersion: config.version, releaseId: beta.releaseId, nextVersion: beta.version };
  const events = [], requests = [], writes = [];
  let downloadIntent = scenario === "resume" ? pending : undefined;
  let scope = scenario === "ordinary" ? undefined : alice;
  let saved = scenario === "reopen" ? { ...pending, version: 2, phase: "pending", transactionId: "1".repeat(32) } : undefined;
  const updater = createDesktopUpdater({
    currentVersion: config.version, readDeveloperScope: async () => scope,
    readLocalState: async () => ({ dataProfile: profile, components: {}, dirty: false }),
    invokeHelper: async (action, input) => {
      if (action === "config") return { status: "enabled", config };
      requests.push([action, structuredClone(input), events.at(-1)]);
      const options = scenario === "ordinary" ? [stable] : scenario.startsWith("mixed") ? [stable, beta] : [beta];
      const choice = options.find(c => c.releaseId === input.state.selectedReleaseId) || options[0];
      const next = { ...choice, package: pin(choice === stable ? "1" : "2"), components: pin("3"),
        feed: pin("4"), ...(win && { installedManifest: pin("6") }) };
      if (action === "discover") {
        if (scenario === "withdrawn" && requests.length > 1) return { status: "up_to_date" };
        return { ...policy, status: "direct", next, route: [choice.releaseId],
          ...(scenario === "ordinary" ? {} : { choices: options }) };
      }
      events.push("download:" + input.releaseId);
      const manifest = pin("7"), macPackage = pin("8");
      return { ...policy, status: "downloaded", ...choice,
        cdc: { manifest, sourceReleaseId: "base", targetPackageSHA256: next.package.sha256, ...(!win && { macPackage }) },
        packagePath: path.resolve(win ? manifest.sha256 + ".cdc-manifest.json.gz" : macPackage.sha256 + ".mac.zip"),
        feedPath: path.resolve(next.feed.sha256 + ".feed.json"), componentsPath: path.resolve("components.json"),
        ...(win && { installedManifestPath: path.resolve("installed-manifest.json") }) };
    },
    downloadIntent: { read: () => downloadIntent, write(value) { downloadIntent = value; }, clear() { downloadIntent = undefined; } },
    installIntent: { read: () => saved, clear() { saved = undefined; },
      write(value) {
        saved = structuredClone(value);
        writes.push(saved);
        if (value.phase === "installing") events.push("commit:" + value.releaseId);
      } },
    nativeInstaller: { capability: () => ({ supported: true, cdc: true }), dispose() {},
      async prepare({ release }) {
        events.push("prepare:" + release.releaseId);
        return { async install() { events.push("handoff"); return { handoff: true }; }, dispose() {} };
      } },
    runtime: {
      async prepareComponents() { return { status: "prepared", transactionId: "1".repeat(32), dataProfile: profile,
        sourceHadRAG: false, componentMode: "absent" }; },
      async verifyComponents() { events.push("verified"); return { dataProfile: profile }; },
      async status() { return { active: 0 }; },
      async pause(epoch) {
        events.push("pause");
        if (scenario === "last switch") scope = bob;
        return { active: 0, paused: true, epoch };
      },
      async resume() { events.push("resume"); },
      async stop() { events.push("stop"); },
    },
    clock: { setTimeout: fn => setImmediate(fn), clearTimeout: clearImmediate },
  });
  t.after(() => updater.dispose());
  updater.subscribe(state => {
    if (state.phase === "countdown" && state.secondsRemaining === 2) {
      events.push("countdown");
      if (scenario === "disabled") scope = undefined;
    }
  });
  return { updater, events, requests, writes, hasIntent: () => Boolean(saved || downloadIntent), switchUser() { scope = bob; } };
}

for (const platform of ["windows", "darwin"]) {
  for (const scenario of ["ordinary", "mixed", "mixed stable", "only beta", "disabled", "last switch"]) {
    test(platform + " channel from discovery to CDC handoff / " + scenario, async t => {
      const { updater, requests, events, writes } = setup(t, platform, scenario);
      const offered = await updater.check();
      assert.equal(offered.phase, "available");
      const ordinary = scenario === "ordinary";
      const selected = ordinary || scenario === "mixed stable" ? stable.releaseId : beta.releaseId;
      await updater.install(selected);
      for (let i = 0; i < 80 && !events.includes("handoff") && updater.getState().updating; i++) {
        await new Promise(resolve => setImmediate(resolve));
      }
      assert.deepEqual(events.slice(0, 3), ["download:" + selected, "prepare:" + selected, "countdown"]);
      if (scenario === "disabled" || scenario === "last switch") {
        assert.ok(writes.every(record => record.phase === "pending"));
        assert.notEqual(updater.getState().phase, "repair");
        assert.ok(!events.includes("stop") && !events.includes("handoff"));
        assert.equal(updater.getState().reason, "offer_changed");
        if (scenario === "last switch") assert.deepEqual(events.slice(-2), ["pause", "resume"]);
      } else {
        assert.deepEqual(events.slice(-5), ["verified", "pause", "commit:" + selected, "stop", "handoff"]);
        const commits = writes.filter(record => record.phase !== "pending");
        assert.deepEqual(commits.map(r => [r.phase, r.transactionId, r.releaseId, r.nextVersion]),
          [["installing", "1".repeat(32), selected, selected === "beta" ? beta.version : stable.version]]);
      }
      assert.deepEqual(offered.choices, ordinary ? undefined : scenario.startsWith("mixed") ? [stable, beta] : [beta]);
      assert.ok(!JSON.stringify([offered, requests, writes]).includes(alice));
      assert.equal(requests[0][1].state.developerMode === true, !ordinary);
      const download = requests.find(([action]) => action === "download")[1];
      assert.equal(download.cdc, true);
      assert.equal(download.fileDelta, undefined);
      if (!ordinary) {
        const requested = requests.slice(1);
        const expected = ["discover", "download"];
        if (scenario !== "disabled") expected.push("discover");
        assert.deepEqual(requested.map(([action]) => action), expected);
        if (scenario !== "disabled") assert.equal(requested.at(-1)[2], "countdown");
        for (const [, input] of requested) {
          assert.equal(input.state.selectedReleaseId, selected);
          assert.equal(input.state.developerMode, true);
        }
      }
    });
  }

  for (const scenario of ["switch", "forged", "missing", "withdrawn", "resume", "reopen"]) {
    test(platform + " refuses stale or unconfirmed preview / " + scenario, async t => {
      const { updater, events, switchUser, hasIntent } = setup(t, platform, scenario);
      const run = async () => {
        if (scenario === "resume") return updater.resumeDownload();
        if (scenario === "reopen") return updater.install("beta");
        const offered = await updater.check();
        assert.equal(offered.phase, "available");
        if (scenario === "switch") switchUser();
        if (scenario === "forged") return updater.install("forged");
        if (scenario === "missing") return updater.install();
        return updater.download("beta");
      };
      try { await run(); } catch (err) {
        if (scenario === "forged") assert.ok(["native_install_unavailable", "offer_changed"].includes(err.code));
        else assert.equal(err.code, "offer_changed");
      }
      for (let n = 0; n < 32 && updater.getState().updating; n++) await new Promise(resolve => setImmediate(resolve));
      assert.deepEqual(events, []);
      assert.ok(!updater.getState().updating);
      if (scenario === "resume" || scenario === "reopen") {
        if (updater.getState().pendingUpdate) await updater.later();
        if (updater.getState().pendingDownload) await updater.cancel();
        assert.equal(hasIntent(), false);
        const refreshed = await updater.check();
        assert.equal(refreshed.phase, "available");
        assert.deepEqual(refreshed.choices, [beta]);
        assert.ok(!refreshed.pendingDownload && !refreshed.pendingUpdate);
        assert.deepEqual(events, []);
        assert.equal((await updater.download(beta.releaseId)).phase, "downloaded");
        assert.deepEqual(events, ["download:beta"]);
      }
    });
  }
}
