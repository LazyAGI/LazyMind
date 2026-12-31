import assert from "node:assert/strict";
import { createRequire } from "node:module";
import test from "node:test";

const require = createRequire(import.meta.url);
const { createDesktopUpdater, registerUpdateIPC } = require("../electron/src/update-controller.js");
const { isTrustedNotificationSender } = require("../electron/src/native-notifications.js");
const { createDesktopBridge } = require("../electron/src/preload.js");
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; };
const available = () => ({ status: "bridge", reason: "compatible", route: ["r2", "r3"], targetVersion: "2.0.0", policySequence: 42, policyDigest: "a".repeat(64), next: { releaseId: "r2", version: "1.1.0", package: { size: 100, url: "https://fixture.invalid/package", sha256: "b".repeat(64) } } });

function fixture(overrides = {}) {
  const calls = [];
  const invokeHelper = async (command, request, options) => {
    calls.push({ command, request, options });
    if (overrides.helper) return overrides.helper(command, request, options);
    if (command === "config") return { status: "enabled", config: { channel: "stable" } };
    if (command === "discover") return available();
    if (command === "download") return { status: "downloaded", releaseId: "r2", version: "1.1.0", packagePath: "/fixture/cache/package.zip", policySequence: 42, policyDigest: "a".repeat(64) };
    throw new Error(`unexpected helper command ${command}`);
  };
  const updater = createDesktopUpdater({ currentVersion: "1.0.0", invokeHelper,
    readLocalState: async () => ({ systemVersion: "14.0.0", dataProfile: "known-v1", components: {} }),
    revealPackage: overrides.revealPackage || (() => {}),
  });
  return { updater, calls };
}

test("simultaneous checks share one operation and expose the helper's accepted decision", async () => {
  const gate = deferred();
  const f = fixture({ helper: async (command) => command === "config" ? { status: "enabled", config: { channel: "stable" } } : gate.promise });
  const first = f.updater.check();
  const second = f.updater.check();
  gate.resolve(available());
  await Promise.all([first, second]);
  assert.equal(f.calls.filter((call) => call.command === "discover").length, 1);
  const state = f.updater.getState();
  assert.equal(state.phase, "available");
  assert.equal(state.currentVersion, "1.0.0");
  assert.equal(state.releaseId, "r2");
  assert.deepEqual(state.route, ["r2", "r3"]);
  state.route.push("injected");
  assert.deepEqual(f.updater.getState().route, ["r2", "r3"]);
  assert.equal(state.packagePath, undefined);
  assert.equal(state.policyURL, undefined);
});

test("dismisses the displayed version until a new version or a new app run", async () => {
  let decision = available();
  const { updater } = fixture({ helper: async command => command === "config"
    ? { status: "enabled", config: { channel: "stable" } } : decision });
  const offer = await updater.check();
  assert.equal(offer.notice?.dismissed, false);
  const states = [];
  updater.subscribe(state => states.push(state));

  const checking = updater.check();
  assert.equal(updater.getState().phase, "checking");
  updater.dismissNotice(offer.notice.id);
  const sameOffer = await checking;
  assert.equal(sameOffer.notice?.dismissed, true);
  assert.equal(updater.getState().notice?.dismissed, true);
  assert.equal(updater.getState().releaseId, offer.releaseId);
  assert.equal(states.at(-1).notice?.dismissed, true);

  decision = { ...decision, targetVersion: "2.1.0" };
  const newTarget = await updater.check();
  assert.equal(newTarget.nextVersion, offer.nextVersion);
  assert.equal(newTarget.targetVersion, "2.1.0");
  assert.equal(newTarget.notice?.dismissed, false);

  decision = { ...decision, next: { ...decision.next, releaseId: "r3", version: "1.2.0" }, route: ["r3"] };
  const newOffer = await updater.check();
  assert.equal(newOffer.nextVersion, "1.2.0");
  assert.equal(newOffer.notice?.dismissed, false);
  assert.equal(updater.dismissNotice(offer.notice.id).notice?.dismissed, false);
  updater.dispose();

  const restarted = fixture().updater;
  assert.equal((await restarted.check()).notice?.dismissed, false);
  restarted.dispose();
});

test("closing a failed or blocked check hides only the same warning", async () => {
  let reason;
  const { updater } = fixture({ helper: async command => {
    if (command === "config") return { status: "enabled", config: {} };
    if (reason === "check_failed") throw new Error();
    return { status: "blocked", reason };
  } });

  for (reason of ["data_unknown", "data_dirty", "check_failed"]) {
    const state = await updater.check();
    assert.equal(state.notice?.dismissed, false);
    const closed = updater.dismissNotice(state.notice.id);
    assert.equal(closed.notice.dismissed, true);
    assert.equal(closed.reason, reason);
    assert.equal((await updater.check()).notice?.dismissed, true);
  }
});

test("unconfigured and failed checks are distinguishable from up to date", async () => {
  const disabled = fixture({ helper: async () => ({ status: "disabled", reason: "not_configured" }) });
  await disabled.updater.check();
  assert.equal(disabled.updater.getState().phase, "disabled");
  assert.equal(disabled.calls.length, 1);
  const failed = fixture({ helper: async (command) => {
    if (command === "config") return { status: "enabled", config: { channel: "stable" } };
    throw Object.assign(new Error("do not expose private path or URL"), { code: "policy_signature" });
  } });
  await failed.updater.check();
  assert.equal(failed.updater.getState().phase, "error");
  assert.equal(failed.updater.getState().reason, "policy_signature");
  assert.doesNotMatch(JSON.stringify(failed.updater.getState()), /private path/);
});

for (const [updaterProtocol, totalBytes] of [[undefined, 160], [1, 160], [2, 140]]) {
  test(`the offer matches the download size for updater protocol ${updaterProtocol}`, async () => {
    const decision = available();
    decision.next.feed = { size: 20 };
    decision.next.components = { size: 40 };
    const f = fixture({ helper: async (command, _request, options) => {
      if (command === "config") return { status: "enabled", config: { channel: "stable", updaterProtocol } };
      if (command === "discover") return decision;
      assert.equal(command, "download");
      options.onProgress({ status: "downloading", downloadedBytes: totalBytes, totalBytes });
      return { status: "downloaded", releaseId: "r2", packagePath: "/fixture/cache/package.zip" };
    } });
    const offer = await f.updater.check();
    const downloaded = await f.updater.download(offer.releaseId);
    assert.equal(downloaded.phase, "downloaded");
    assert.equal(downloaded.downloadedBytes, totalBytes);
    assert.equal(offer.totalBytes, downloaded.totalBytes);
  });
}

test("double download click does not start another helper or execute an installer", async () => {
  const gate = deferred();
  let reveal;
  const f = fixture({ revealPackage: (path) => { reveal = path; }, helper: async (command, request, options) => {
    if (command === "config") return { status: "enabled", config: { channel: "stable" } };
    if (command === "discover") return available();
    options.onProgress({ status: "downloading", downloadedBytes: 20, totalBytes: 100 });
    return gate.promise;
  } });
  await f.updater.check();
  const first = f.updater.download("r2");
  const second = f.updater.download("r2");
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(f.updater.getState().phase, "downloading");
  assert.equal(f.updater.getState().downloadedBytes, 20);
  assert.equal(f.calls.filter((call) => call.command === "download").length, 1);
  await f.updater.check();
  assert.equal(f.calls.filter((call) => call.command === "discover").length, 1, "checking cannot replace an active download");
  gate.resolve({ status: "downloaded", releaseId: "r2", version: "1.1.0", packagePath: "/fixture/cache/package.zip" });
  await Promise.all([first, second]);
  assert.equal(f.updater.getState().phase, "downloaded");
  assert.equal(f.updater.getState().canInstall, false);
  await f.updater.revealDownloaded();
  assert.equal(reveal, "/fixture/cache/package.zip");
  assert.ok(f.calls.every((call) => ["config", "discover", "download"].includes(call.command)));
});

test("stale or forged renderer targets cannot select a URL or another release", async () => {
  const f = fixture(); await f.updater.check();
  await assert.rejects(() => f.updater.download("r3"));
  await assert.rejects(() => f.updater.download({ releaseId: "r2", url: "https://attacker.invalid" }));
  assert.equal(f.calls.filter((call) => call.command === "download").length, 0);
});

test("cancel aborts the helper and ignores late success and progress", async () => {
  const gate = deferred(); let options;
  const f = fixture({ helper: async (command, _request, nextOptions) => {
    if (command === "config") return { status: "enabled", config: { channel: "stable" } };
    if (command === "discover") return available();
    options = nextOptions; return gate.promise;
  } });
  await f.updater.check(); const download = f.updater.download("r2");
  await new Promise((resolve) => setImmediate(resolve));
  f.updater.cancel();
  assert.equal(options.signal.aborted, true);
  options.onProgress({ status: "downloading", downloadedBytes: 100, totalBytes: 100 });
  gate.resolve({ status: "downloaded", releaseId: "r2", packagePath: "/late.zip" });
  await download;
  assert.equal(f.updater.getState().phase, "available");
  await assert.rejects(() => f.updater.revealDownloaded());
});

test("closing the renderer's subscription leaves background downloads running", async () => {
  const f = fixture(); let updates = 0;
  const unsubscribe = f.updater.subscribe(() => { updates += 1; });
  await f.updater.check(); unsubscribe(); const before = updates;
  await f.updater.download("r2");
  assert.equal(f.updater.getState().phase, "downloaded");
  assert.equal(updates, before);
});

test("an immediate retry waits for old helper cleanup and ignores its late events", async () => {
  const old = deferred(), current = deferred(); let attempt = 0, oldOptions;
  const f = fixture({ helper: async (command, _request, options) => {
    if (command === "config") return { status: "enabled", config: { channel: "stable" } };
    if (command === "discover") return available();
    attempt += 1; if (attempt === 1) oldOptions = options;
    return attempt === 1 ? old.promise : current.promise;
  } });
  await f.updater.check(); const first = f.updater.download("r2");
  await new Promise((resolve) => setImmediate(resolve)); f.updater.cancel();
  const second = f.updater.download("r2"); await new Promise((resolve) => setImmediate(resolve));
  assert.equal(attempt, 1, "retry must not overlap a helper that is still cleaning up");
  old.resolve({ status: "downloaded", releaseId: "r2", packagePath: "/old.zip" }); await first;
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(attempt, 2);
  oldOptions.onProgress({ status: "downloading", downloadedBytes: 999, totalBytes: 999 });
  assert.equal(f.updater.getState().phase, "downloading");
  assert.notEqual(f.updater.getState().downloadedBytes, 999);
  current.resolve({ status: "downloaded", releaseId: "r2", packagePath: "/current.zip" }); await second;
  assert.equal(f.updater.getState().phase, "downloaded");
});

test("every published state has a strictly increasing revision", async () => {
  const f = fixture(), states = [];
  const unsubscribe = f.updater.subscribe((state) => states.push(state));
  await f.updater.check(); await f.updater.download("r2"); unsubscribe();
  assert.ok(states.length >= 3);
  for (let i = 0; i < states.length; i += 1) {
    assert.ok(Number.isSafeInteger(states[i].revision));
    if (i) assert.ok(states[i].revision > states[i - 1].revision);
  }
});

for (const [sample, minutes] of [[0, 25], [0.5, 30], [1, 35]]) test(`background checks use a ${minutes}-minute interval and stop on disposal`, async () => {
  const timers = []; const calls = [];
  const updater = createDesktopUpdater({ currentVersion: "1.0.0", readLocalState: async () => ({}),
    invokeHelper: async (command) => { calls.push(command); return command === "config" ? { status: "enabled", config: { channel: "stable" } } : { status: "up_to_date", reason: "no_newer_compatible_release" }; },
    clock: { setTimeout: (callback, delay) => { const timer = { callback, delay, unref() {} }; timers.push(timer); return timer; }, clearTimeout: (timer) => { timer.cancelled = true; } }, random: () => sample,
  });
  await Promise.all([updater.start(), updater.start()]);
  assert.equal(calls.filter((command) => command === "discover").length, 1);
  assert.equal(timers.length, 1); assert.equal(timers[0].delay, minutes * 60_000);
  await timers[0].callback();
  assert.equal(calls.filter((command) => command === "discover").length, 2, "timer must check without a renderer action");
  assert.equal(timers.length, 2); assert.equal(timers[1].delay, minutes * 60_000);
  updater.dispose(); assert.equal(timers[1].cancelled, true);
  await timers[1].callback(); assert.equal(calls.filter((command) => command === "discover").length, 2);
});

test("a manual success refreshes focus freshness and a failed check only delays automatic retries briefly", async t => {
  let now = 0, attempts = 0;
  const retry = deferred();
  t.mock.method(Date, "now", () => now);
  const { updater } = fixture({ helper: async command => {
    if (command === "config") return { status: "enabled", config: { channel: "stable" } };
    assert.equal(command, "discover");
    attempts++;
    if (attempts === 3) throw Object.assign(new Error(), { code: "network_timeout" });
    if (attempts === 4) return retry.promise;
    return { status: "up_to_date" };
  } });
  t.after(() => updater.dispose());
  await updater.start();
  now = 24 * 60_000;
  await updater.check();
  now = 25 * 60_000;
  await updater.checkOnFocus();
  assert.equal(attempts, 2, "the recent manual check covers this focus");
  now = 49 * 60_000;
  assert.equal((await updater.checkOnFocus()).reason, "network_timeout");
  now += 59_999;
  await updater.checkOnFocus();
  assert.equal(attempts, 3, "repeated focus after failure must not hammer the helper");
  now++;
  const pending = [updater.checkOnFocus(), updater.checkOnFocus(), updater.check()];
  retry.resolve(available());
  await Promise.all(pending);
  assert.equal(attempts, 4);
  assert.equal(updater.getState().phase, "available");
});

const updateActions = [
  ["status", "updateStatus"], ["check", "updateCheck"], ["download", "updateDownload", true],
  ["cancel", "updateCancel"], ["reveal", "updateReveal"], ["resume", "updateResume"],
  ["install", "updateInstall", true], ["later", "updateLater"], ["dismiss-notice", "updateDismissNotice", true],
];

test("update IPC verifies the actual main frame and origin before every privileged action", async () => {
  const handlers = new Map(); const f = fixture(); const forwarded = [];
  const frame = { url: "http://127.0.0.1:3131/settings" };
  const contents = { mainFrame: frame, isDestroyed: () => false };
  const window = { webContents: contents, isDestroyed: () => false };
  const updater = { ...f.updater,
    resumeDownload: (...args) => { forwarded.push(["resume", ...args]); return { phase: "checking" }; },
    install: (...args) => forwarded.push(["install", ...args]),
    later: (...args) => forwarded.push(["later", ...args]),
  };
  registerUpdateIPC({ ipcMain: { handle: (name, handler) => handlers.set(name, handler) }, updater,
    authorize: (event) => isTrustedNotificationSender(event, window, "http://127.0.0.1:3131") });
  for (const [name] of updateActions) {
    const handler = handlers.get(`lazymind:update:${name}`);
    assert.equal(typeof handler, "function");
    for (const event of [{ sender: {}, senderFrame: frame }, { sender: contents, senderFrame: {} }]) {
      await assert.rejects(handler(event, "r2"), { code: "update_sender_untrusted" });
    }
    frame.url = "https://attacker.invalid";
    await assert.rejects(handler({ sender: contents, senderFrame: frame }, "r2"), { code: "update_sender_untrusted" });
    frame.url = "http://127.0.0.1:3131/settings";
  }
  assert.equal(f.calls.length, 0);
  assert.deepEqual(forwarded, []);
  const event = { sender: contents, senderFrame: frame };
  await handlers.get("lazymind:update:check")(event);
  assert.equal(f.updater.getState().phase, "available");
  const dismissed = await handlers.get("lazymind:update:dismiss-notice")(event, f.updater.getState().notice.id);
  assert.equal(dismissed.notice.dismissed, true);
  assert.deepEqual(await handlers.get("lazymind:update:resume")(event, { url: "https://ignored.invalid/" }), { phase: "checking" });
  await handlers.get("lazymind:update:install")(event, "r2");
  await handlers.get("lazymind:update:later")(event);
  assert.deepEqual(forwarded, [["resume"], ["install", "r2"], ["later"]]);
});

test("preload exposes only fixed update commands and cleans event listeners", async () => {
  const calls = []; const listeners = new Map();
  const bridge = createDesktopBridge({ invoke: async (...args) => { calls.push(args); },
    on: (name, listener) => listeners.set(name, listener), removeListener: (name, listener) => { assert.equal(listeners.get(name), listener); listeners.delete(name); } });
  for (const [, method] of updateActions) await bridge[method]("r2");
  assert.deepEqual(calls, updateActions.map(([name, , sendsArgument]) =>
    sendsArgument ? [`lazymind:update:${name}`, "r2"] : [`lazymind:update:${name}`]));
  let received; const unsubscribe = bridge.onUpdateState((state) => { received = state; });
  listeners.get("lazymind:update:state")({ sender: "must not escape" }, { phase: "available" });
  assert.deepEqual(received, { phase: "available" }); unsubscribe(); assert.equal(listeners.size, 0);
});

test("an unavailable installer advertising CDC still downloads the full package", async () => {
  const calls = [];
  const updater = createDesktopUpdater({
    currentVersion: "1.0.0", readLocalState: async () => ({}),
    installIntent: { read: () => undefined }, runtime: {},
    nativeInstaller: { capability: () => ({ supported: false, cdc: true }) },
    invokeHelper: async (command, request) => {
      if (command === "config") return { status: "enabled", config: { updaterProtocol: 2, releaseId: "r1" } };
      if (command === "discover") return available();
      calls.push(request);
      return { status: "downloaded", releaseId: "r2", packagePath: "/cache/full.zip" };
    },
  });
  await updater.check();
  const result = await updater.download("r2");
  assert.equal(result.canInstall, false);
  assert.equal(result.phase, "downloaded");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].cdc, undefined);
  assert.equal(calls[0].fileDelta, undefined);
});

for (const reason of ["windows_delta_unowned_content", "windows_update_preflight_failed"]) {
  test(`a preserved Windows source dismisses only its matching download reminder (${reason})`, () => {
    const saved = { version: 1, transactionId: "c".repeat(32), sourceVersion: "1.0.0", nextVersion: "1.1.0", releaseId: "target" };
    let cleared = 0;
    const updater = createDesktopUpdater({ currentVersion: saved.sourceVersion, downloadIntent: { read: () => saved, clear: () => cleared++ } });
    const stop = { transactionId: saved.transactionId, sourceVersion: saved.sourceVersion, sourceReleaseId: "source",
      targetVersion: saved.nextVersion, targetReleaseId: saved.releaseId, reason };
    assert.equal(updater.consumeStoppedWindowsUpdate({ ...stop, transactionId: "d".repeat(32) }, "source"), false);
    assert.equal(cleared, 0);
    assert.equal(updater.consumeStoppedWindowsUpdate(stop, "source"), true);
    assert.equal(updater.consumeStoppedWindowsUpdate(stop, "source"), false);
    assert.equal(cleared, 1);
    assert.equal(updater.getState().pendingDownload, false);
    assert.equal(updater.getState().reason, reason);
  });
}
