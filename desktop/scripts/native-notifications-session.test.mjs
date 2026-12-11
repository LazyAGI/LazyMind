import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import test from "node:test";
import { createRequire } from "node:module";
const { createNotificationSession } = createRequire(import.meta.url)("../electron/src/notification-session.js");
const { isTrustedNotificationSender } = createRequire(import.meta.url)("../electron/src/native-notifications.js");

const source = fs.readFileSync(new URL("../electron/src/main.js", import.meta.url), "utf8");
function fixture() {
  const handlers = new Map();
  const calls = [];
  let finish;
  const gate = new Promise((resolve) => { finish = resolve; });
  const context = {
    isQuitting: false, notificationSessionRevision: 0, sessionWrites: Promise.resolve(),
    recoverySessionIdentity: undefined,
    agentRecovery: {
      start: () => calls.push("start-recovery"),
      stop: async () => { calls.push("stop-recovery"); },
    },
    notificationSession: createNotificationSession(),
    mainWindow: {}, notificationFrontendOrigin: () => "http://127.0.0.1:50124",
    isTrustedNotificationSender: (event) => event.trusted,
    agentConnectorActionTimeoutMs: 15000,
    desktopNotifications: {
      clearSession: () => calls.push("clear-notifications"),
      suspendSession: () => calls.push("suspend-notifications"),
      setSession: () => calls.push("start-notifications"),
    },
    runConnectorJSON: async (args) => { calls.push(args[2]); await gate; return { ok: true, cleared: true }; },
    ipcMain: { handle: (name, callback) => handlers.set(name, callback), on: (name, callback) => handlers.set(name, callback) },
  };
  const start = source.indexOf('ipcMain.handle("lazymind:assistantSessionSet"');
  const end = source.indexOf('handleDesktopWork("lazymind:restartRuntime"', start);
  assert.ok(start > 0 && end > start);
  vm.runInNewContext(source.slice(start, end), context);
  return { handlers, calls, context, finish };
}

test("desktop session handoff uses the running Windows runtime root", async (t) => {
  const runtimeRootStart = source.indexOf("function currentRuntimeRoot(");
  const runtimeRootEnd = source.indexOf("function currentDataDir(", runtimeRootStart);
  const connectorStart = source.indexOf("function runConnectorJSON(");
  const connectorEnd = source.indexOf("const agentRecovery =", connectorStart);
  const legacyRoot = "C:\\Users\\tester\\AppData\\Local\\LazyMind";
  const activeRoot = "D:\\LazyMind\\Data";
  const explicitRoot = "E:\\OtherRuntime";
  for (const [name, isWindows, isExternalRuntimeDev, reportedRoot, configuredRoot, expected] of [
    ["reported root takes priority over the configured root", true, false, activeRoot, explicitRoot, activeRoot],
    ["self-managed portable runtime falls back to the Windows default", true, false, undefined, "", legacyRoot],
    ["external development does not assume a Windows default", true, true, undefined, "", undefined],
    ["external development retains its explicitly configured root", true, true, undefined, explicitRoot, explicitRoot],
    ["non-Windows platforms keep existing root selection", false, false, "/runtime", "", undefined],
  ]) {
    await t.test(name, async () => {
      const h = fixture();
      const connectorCalls = [];
      Object.assign(h.context, {
        isWindows, isExternalRuntimeDev, explicitRuntimeRoot: configuredRoot,
        currentStatus: { runtimeRoot: reportedRoot }, windowsDesktopPaths: { runtimeRoot: legacyRoot },
        agentConnectorPath: "synthetic-connector",
        sidecarEnv: () => configuredRoot ? { LAZYMIND_RUNTIME_ROOT: configuredRoot } : {},
        execFile: (_executable, args, options, callback) => {
          connectorCalls.push({ action: args[2], runtimeRoot: options.env.LAZYMIND_RUNTIME_ROOT });
          callback(null, '{"ok":true}', "");
          return {};
        },
      });
      vm.runInNewContext(`${source.slice(runtimeRootStart, runtimeRootEnd)}\n${source.slice(connectorStart, connectorEnd)}`, h.context);
      await h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, { access_token: "synthetic" });
      await h.context.runConnectorJSON(["internal", "session", "snapshot"], 3000);
      assert.deepEqual(connectorCalls, [
        { action: "set", runtimeRoot: expected },
        { action: "snapshot", runtimeRoot: configuredRoot || undefined },
      ]);
    });
  }
});

test("packaged renderer origin passes actual session IPC while other origins and frames remain rejected", async () => {
  const originFunctions = source.slice(source.indexOf("function desktopFrontendOrigin("),
    source.indexOf("function loadEditablePptDependencyConfig("));
  const rendererSource = source.slice(source.indexOf("function createHiddenRendererAttempt("));
  const rendererURL = rendererSource.match(/window\.loadURL\(([^\n]+)\),/)[1];
  for (const port of [8090, 50124]) {
    const h = fixture();
    Object.assign(h.context, {
      URL, isExternalRuntimeDev: false, currentStatus: { config: { frontendPort: port } },
      frontendPort: port, isTrustedNotificationSender,
    });
    vm.runInNewContext(originFunctions, h.context);
    const frame = { url: vm.runInNewContext(rendererURL, h.context) };
    const webContents = { mainFrame: frame, isDestroyed: () => false };
    h.context.mainWindow = { webContents, isDestroyed: () => false };
    const event = { sender: webContents, senderFrame: frame };
    const origin = h.context.notificationFrontendOrigin();
    assert.equal(new URL(frame.url).origin, origin);
    assert.equal(origin, `http://localhost:${port}`);
    h.finish();
    await h.handlers.get("lazymind:assistantSessionSet")(event, { access_token: "synthetic" });
    assert.ok(h.calls.includes("set"), "renderer login must reach the connector");
    await h.handlers.get("lazymind:assistantSessionClear")(event, { expected_session: { server_url: origin, access_token: "synthetic", refresh_token: "refresh" } });
    assert.ok(h.calls.includes("clear-if-current"));

    for (const url of [`http://127.0.0.1:${port}`, `http://localhost:${port + 1}`, "https://example.com"]) {
      frame.url = url;
      const before = h.calls.length;
      for (const channel of ["lazymind:assistantSessionSet", "lazymind:assistantSessionClear"]) {
        await assert.rejects(h.handlers.get(channel)(event, {}), /DESKTOP_SESSION_UNAVAILABLE/);
      }
      assert.equal(h.calls.length, before);
    }
    frame.url = `${origin}/agent/chat/home`;
    for (const invalidEvent of [
      { ...event, senderFrame: { url: frame.url } },
      { ...event, sender: {} },
    ]) {
      await assert.rejects(h.handlers.get("lazymind:assistantSessionSet")(invalidEvent, {}), /DESKTOP_SESSION_UNAVAILABLE/);
    }
    h.context.currentStatus = undefined;
    assert.equal(h.context.notificationFrontendOrigin(), "");
    assert.equal(isTrustedNotificationSender(event, h.context.mainWindow, h.context.notificationFrontendOrigin()), false);
    h.context.isExternalRuntimeDev = true;
    h.context.desktopDevURL = "http://127.0.0.1:5173/agent/chat/home";
    assert.equal(h.context.notificationFrontendOrigin(), "http://127.0.0.1:5173");
  }
});

test("actual session IPC serializes credentials and a pending login cannot restart notifications after logout", async () => {
  const h = fixture();
  const session = { server_url: "http://127.0.0.1:50124", access_token: "synthetic", refresh_token: "refresh" };
  const login = h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, session);
  await Promise.resolve();
  await Promise.resolve();
  const logout = h.handlers.get("lazymind:assistantSessionClear")({ trusted: true }, { expected_session: session });
  assert.ok(h.calls.includes("stop-recovery"));
  await new Promise(setImmediate);
  assert.equal(h.calls.filter((item) => item === "suspend-notifications").length, 1);
  assert.equal(h.calls.filter((item) => item === "clear-notifications").length, 0);
  h.finish();
  await Promise.all([login, logout]);
  assert.deepEqual(h.calls.filter((item) => ["set", "clear-if-current"].includes(item)), ["set", "clear-if-current"]);
  assert.equal(h.calls.filter((item) => item === "clear-notifications").length, 1);
  assert.ok(!h.calls.includes("start-notifications"));
  assert.ok(!h.calls.includes("start-recovery"));
});

test("actual session IPC rejects untrusted calls before credential or notification effects", async () => {
  const h = fixture();
  for (const channel of ["lazymind:assistantSessionSet", "lazymind:assistantSessionClear"]) {
    await assert.rejects(h.handlers.get(channel)({ trusted: false }, {}), /DESKTOP_SESSION_UNAVAILABLE/);
  }
  assert.deepEqual(h.calls, []);
});

test("a late clear for another login cannot stop current notifications or recovery", async () => {
  const h = fixture();
  h.finish();
  const old = { server_url: "http://127.0.0.1:50124", access_token: "old", refresh_token: "old-refresh" };
  const current = { ...old, access_token: "new", refresh_token: "new-refresh" };
  await h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, current);
  h.context.runConnectorJSON = async () => ({ ok: true, cleared: false });
  const before = h.calls.length;
  await h.handlers.get("lazymind:assistantSessionClear")({ trusted: true }, { expected_session: old });
  assert.deepEqual(h.calls.slice(before), []);
  assert.equal(h.context.notificationSession.restore(current).access_token, "new");
});

test("a new login during conditional credential deletion retains its notification session", async () => {
  const h = fixture();
  h.finish();
  const old = { server_url: "http://127.0.0.1:50124", access_token: "old", refresh_token: "old-refresh" };
  await h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, old);
  let finishClear;
  h.context.runConnectorJSON = async (args) => args[2] === "clear-if-current"
    ? new Promise(resolve => { finishClear = resolve; }) : { ok: true };
  const clearing = h.handlers.get("lazymind:assistantSessionClear")({ trusted: true }, { expected_session: old });
  await new Promise(setImmediate);
  const current = { ...old, access_token: "new", refresh_token: "new-refresh" };
  const login = h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, current);
  finishClear({ ok: true, cleared: true });
  await Promise.all([clearing, login]);
  assert.equal(h.context.notificationSession.restore(current).access_token, "new");
  assert.equal(h.calls.filter(call => call === "clear-notifications").length, 0);
});

test("duplicate logout cleanup clears memory even when the first request removed the credential file", async () => {
  const h = fixture();
  h.finish();
  const session = { server_url: "http://127.0.0.1:50124", access_token: "old", refresh_token: "old-refresh" };
  await h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, session);
  let exists = true;
  h.context.runConnectorJSON = async () => {
    const cleared = exists;
    exists = false;
    return { ok: true, cleared };
  };
  await Promise.all([
    h.handlers.get("lazymind:assistantSessionClear")({ trusted: true }, { expected_session: session }),
    h.handlers.get("lazymind:assistantSessionClear")({ trusted: true }, { expected_session: session, allow_renewed: true }),
  ]);
  assert.equal(h.context.notificationSession.restore(session), null);
  assert.equal(h.calls.filter(call => call === "clear-notifications").length, 1);
});

test("actual pending login cannot start a notification poll after the application begins quitting", async () => {
  const h = fixture();
  const login = h.handlers.get("lazymind:assistantSessionSet")({ trusted: true }, { access_token: "synthetic" });
  h.context.isQuitting = true;
  h.finish();
  await login;
  assert.ok(!h.calls.includes("start-notifications"));
  assert.ok(!h.calls.includes("start-recovery"));
});

test("preload restoration is exact-session and trusted-frame only", () => {
  const h = fixture();
  const old = { server_url: "http://127.0.0.1:50124", access_token: "synthetic-old", refresh_token: "synthetic-old-refresh" };
  const fresh = { ...old, access_token: "synthetic-new", refresh_token: "synthetic-new-refresh" };
  h.context.notificationSession.remember(old);
  assert.equal(h.context.notificationSession.rotated(old, fresh), true);
  const restore = h.handlers.get("lazymind:notificationSessionRestore");
  const trusted = { trusted: true }; restore(trusted, old);
  assert.deepEqual(trusted.returnValue, fresh);
  for (const [event, value] of [[{ trusted: false }, old], [{ trusted: true }, { ...old, refresh_token: "another-login" }], [{ trusted: true }, null]]) {
    restore(event, value); assert.equal(event.returnValue, null);
  }
  h.context.notificationSession.clear();
  restore(trusted, old); assert.equal(trusted.returnValue, null);
});

test("many background rotations retain only the renderer handoff and latest session", () => {
  const state = createNotificationSession();
  const original = { server_url: "http://127.0.0.1:50124", access_token: "synthetic-0", refresh_token: "synthetic-refresh-0" };
  state.remember(original);
  let latest = original;
  for (let n = 1; n <= 100; n += 1) {
    const next = { ...original, access_token: `synthetic-${n}`, refresh_token: `synthetic-refresh-${n}` };
    assert.ok(state.rotated(latest, next)); latest = next;
  }
  assert.deepEqual(state.restore(original), latest);
  assert.equal(state.restore({ ...original, access_token: "synthetic-50", refresh_token: "synthetic-refresh-50" }), null);
  state.clear();
  assert.equal(state.rotated(latest, original), false);
});

function renewalFixture() {
  const notificationSession = createNotificationSession();
  const old = { server_url: "http://127.0.0.1:50124", access_token: "synthetic-old", refresh_token: "synthetic-refresh" };
  notificationSession.remember(old);
  let resolve;
  const gate = new Promise((done) => { resolve = done; });
  const calls = [];
  const context = { windowHiddenByUser: true, mainWindow: undefined, isQuitting: false,
    notificationSessionRevision: 1, sessionWrites: Promise.resolve(), notificationSession, notificationRenewalCandidate: undefined,
    runConnectorJSON: async (...args) => { calls.push(args); return gate; },
  };
  const start = source.indexOf("  renewSession: (session,");
  const end = source.indexOf("  getRuntime:", start);
  vm.runInNewContext(`renew = ({ ${source.slice(start, end)} }).renewSession`, context);
  return { context, old, calls, resolve };
}

test("actual main-process renewal is background-only and stores a validated handoff before reopening", async () => {
  const h = renewalFixture();
  h.context.windowHiddenByUser = false;
  assert.equal(h.context.renew(h.old, "alice", () => true), null);
  h.context.windowHiddenByUser = true;
  const result = h.context.renew(h.old, "alice", () => true);
  await Promise.resolve(); await Promise.resolve();
  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0][0].join(" "), "internal session renew");
  assert.equal(h.calls[0][2].user_id, "alice");
  const next = { ...h.old, access_token: "synthetic-next", refresh_token: "synthetic-next-refresh" };
  // Window opening waits for sessionWrites even after it turns off background mode.
  h.context.windowHiddenByUser = false;
  h.resolve({ ok: true, session: next });
  assert.deepEqual(await result, next);
  assert.deepEqual(h.context.notificationSession.restore(h.old), next);
});

test("logout during actual main-process renewal prevents credential handoff", async () => {
  const h = renewalFixture();
  const result = h.context.renew(h.old, "alice", () => true);
  await Promise.resolve(); await Promise.resolve();
  h.context.notificationSessionRevision += 1;
  h.context.notificationSession.clear();
  h.resolve({ ok: true, session: { ...h.old, access_token: "synthetic-late" } });
  assert.equal(await result, null);
  assert.equal(h.context.notificationSession.restore(h.old), null);
});

test("reopening and closing again advances the renderer handoff across renewal cycles", () => {
  const state = createNotificationSession();
  const first = { server_url: "http://127.0.0.1:50124", access_token: "synthetic-first", refresh_token: "synthetic-first-refresh" };
  const second = { ...first, access_token: "synthetic-second", refresh_token: "synthetic-second-refresh" };
  const third = { ...first, access_token: "synthetic-third", refresh_token: "synthetic-third-refresh" };
  state.remember(first); state.rotated(first, second);
  state.remember(state.restore(first)); // Recreated renderer synchronizes its restored session.
  state.rotated(second, third);
  assert.deepEqual(state.restore(second), third);
  assert.equal(state.restore(first), null);
});

test("actual window reopen disables new background refresh and awaits current credential write", async () => {
  let resolve;
  const pending = new Promise((done) => { resolve = done; });
  let created = 0;
  const context = { windowHiddenByUser: true, isMac: false, frontendOpeningAllowed: true,
    activeWindow: () => created ? {} : undefined, windowCreationPromise: undefined,
    appendStartupLog: () => {}, runtimeProcess: true, sessionWrites: pending,
    createWindow: async () => { created += 1; }, isQuitting: false, setStartupFailure: assert.fail,
  };
  const start = source.indexOf("function showActiveWindow()");
  const end = source.indexOf("function createRendererReadyWait", start);
  vm.runInNewContext(source.slice(start, end), context);
  const first = context.showActiveWindow();
  const second = context.showActiveWindow();
  assert.equal(first, second);
  assert.equal(context.windowHiddenByUser, false);
  assert.equal(created, 0);
  resolve(); await first;
  assert.equal(created, 1);
});

test("cold startup restores only the persisted original-session fingerprint", async () => {
  const { createHash } = await import("node:crypto");
  const original = { server_url: "http://127.0.0.1:50124", access_token: "synthetic-old", refresh_token: "synthetic-refresh" };
  const updated = { ...original, access_token: "synthetic-new", refresh_token: "synthetic-rotated",
    desktop_handoff: createHash("sha256").update(JSON.stringify([original.server_url, original.access_token, original.refresh_token])).digest("hex"),
  };
  const state = createNotificationSession();
  state.hydrate(updated);
  assert.deepEqual(state.restore(original), updated);
  assert.equal(state.restore({ ...original, refresh_token: "synthetic-another-login" }), null);
  assert.equal(state.restore({ ...original, server_url: "http://127.0.0.1:9999" }), null);
  state.clear();
  assert.equal(state.restore(original), null);
  state.hydrate({ ...updated, desktop_handoff: undefined });
  assert.equal(state.restore(original), null);
});

test("main-process retries identity verification with its in-memory rotated candidate", async () => {
  const h = renewalFixture();
  const candidate = { ...h.old, access_token: "synthetic-candidate", refresh_token: "synthetic-candidate-refresh" };
  const inputs = [];
  h.context.runConnectorJSON = async (_args, _timeout, input) => {
    inputs.push(input);
    return inputs.length === 1
      ? { ok: false, code: "DESKTOP_SESSION_RENEWAL_UNAVAILABLE", pending_session: candidate }
      : { ok: true, session: candidate };
  };
  await assert.rejects(h.context.renew(h.old, "alice", () => true), /DESKTOP_SESSION_RENEWAL_UNAVAILABLE/);
  assert.equal(h.context.notificationSession.restore(h.old).access_token, h.old.access_token);
  assert.deepEqual(await h.context.renew(h.old, "alice", () => true), candidate);
  assert.deepEqual(inputs[1].pending_session, candidate);
  assert.equal(h.context.notificationRenewalCandidate, undefined);
});
