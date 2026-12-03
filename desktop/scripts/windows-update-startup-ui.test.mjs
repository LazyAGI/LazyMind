import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import vm from "node:vm";

const main = fs.readFileSync(new URL("../electron/src/main.js", import.meta.url), "utf8");

test("Windows update startup shows preparation and retries a timeout without exiting Desktop", async () => {
  const entry = main.slice(main.indexOf("app.whenReady().then"), main.indexOf('  app.on("window-all-closed"'));
  const calls = [];
  const session = { defaultSession: {} };
  let ready;
  const window = {};
  const context = {
    app: { whenReady: () => ({ then(callback) { ready = callback; } }), getLocale: () => "en",
      setAppUserModelId() {}, getPath: () => "/fixture/logs", exit: code => calls.push(`exit:${code}`) },
    currentVersion: "0.5.407", currentReleaseId: "target", ownerToken: "fixture-owner", isPackaged: true,
    isWindows: true, isInstallerWarmup: false, runSidecar() {}, recordUpdateStartup() {}, path,
    async prepareDesktopStartup(parameters) {
      calls.push(`attempt:${parameters.ownerToken}`);
      parameters.onBootstrapStep?.("up", { runtimeRoot: "/fixture/runtime" });
      if (calls.filter(call => typeof call === "string" && call.startsWith("attempt:")).length === 1) {
        throw Object.assign(new Error("test timeout"), { code: "update_startup_timeout" });
      }
      return { allowed: true, runtimeStarted: true, transactionId: "same-transaction" };
    },
    updateStartupState: state => calls.push(state.phase), appendStartupLog() {}, serializeError: String,
    async openStartupProgressWindow() { calls.push("show-progress"); return window; },
    disposeInstallationWarmupWindow(shown) { if (shown === window) calls.push("hide-progress"); },
    dialog: { async showMessageBox(options) { calls.push(options.buttons.join("/")); return { response: 0 }; },
      showErrorBox(title) { calls.push(title); } },
    session, desktopCapturer: {}, Menu: {}, screen: {}, installScreenCapture() {},
    startupMetricsRecorder: { mark() {} }, clearFrontendCaches: async () => {}, cloudConfiguration: {},
    powerMonitor: { on() {} }, windowHiddenByUser: false, frontendOpeningAllowed: false,
    desktopUpdater: { completeNativeStartup: tx => calls.push(tx) },
    runMacInstallationWarmupIfNeeded: async () => {}, showActiveWindow: async () => { calls.push("main-window"); },
    setTimeout: () => ({ unref() {} }),
  };
  vm.runInNewContext(entry, context);
  await ready();
  assert.deepEqual(calls, ["attempt:fixture-owner", "Starting the updated version", "show-progress",
    "Updated services did not start in time", "Retry/Exit",
    "attempt:fixture-owner", "Starting the updated version", "same-transaction", "hide-progress", "main-window"]);
});

test("Windows update progress reads complete Python events from this startup", async t => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "lazymind-update-progress-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const log = path.join(root, "update-bootstrap.log");
  const now = Date.now();
  const eventLine = (timestamp, details) => `[startup-event] ${JSON.stringify({ timestamp: new Date(timestamp).toISOString(), ...details })}`;
  const old = eventLine(now - 1000, { phase: "python-payload", completedFiles: 100 });
  const current = eventLine(now + 1000, { phase: "python-payload", completedFiles: 2 });
  const unrelated = eventLine(now + 2000, { phase: "history-injection-payload" });
  fs.writeFileSync(log, `${old}\n${current}`);
  let poll;
  const displayed = [];
  const watcher = main.slice(main.indexOf("function watchWindowsUpdatePythonProgress"), main.indexOf("function runSidecar("));
  const start = vm.runInNewContext(`${watcher}\nwatchWindowsUpdatePythonProgress`, {
    fs, path, Buffer, Date: { now: () => now, parse: Date.parse }, desktopLogsDir: path.join(root, "desktop"),
    setInterval(read) { poll = read; return { unref() {} }; }, clearInterval() {},
    captureSidecarChunk: (source, text) => displayed.push([source, text]),
  });
  const stop = start();
  await poll();
  assert.deepEqual(displayed, []);
  fs.appendFileSync(log, `\n${unrelated}\n`);
  await poll();
  assert.deepEqual(displayed, [["sidecar.stdout", `${current}\n`]]);
  stop();
  fs.appendFileSync(log, `${eventLine(now + 3000, { phase: "python-payload", completedFiles: 3 })}\n`);
  await poll();
  assert.equal(displayed.length, 1);
});

test("Windows progress is followed while waiting in both activate and up", async () => {
  const source = main.slice(main.indexOf("function runSidecar("), main.indexOf("function runAgentConnector("));
  const progress = [];
  let action;
  const run = vm.runInNewContext(`${source}\nrunSidecar`, {
    isWindows: true, sidecarPath: "/fixture/manager", sidecarArgs: (_command, args) => args,
    sidecarEnv: () => ({}), clearTimeout,
    watchWindowsUpdatePythonProgress() { progress.push(action); return () => {}; },
    execFile(_path, _args, _options, callback) {
      queueMicrotask(() => callback(null, '{}'));
      return {};
    },
  });
  for (const step of ["inspect", "activate", "up", "verify", "complete"]) {
    action = step;
    await run("update-bootstrap", ["--action", step]);
  }
  assert.deepEqual(progress, ["activate", "up"]);
});

test("Windows distinguishes an exited service from a command that never started", async () => {
  const entry = main.slice(main.indexOf("app.whenReady().then"), main.indexOf('  app.on("window-all-closed"'));
  for (const [code, details, expected] of [
    ["update_service_exited", { exitCode: 17 }, /sqlite-server.*退出码 17/],
    ["update_service_exited", { exitCode: 0 }, /sqlite-server.*退出码 0/],
    ["update_service_start_failed", {}, /sqlite-server 未能启动/],
    ["update_service_identity_failed", {}, /(?=.*sqlite-server)(?=.*(?:签名|校验|验证|身份))/],
  ]) {
    let ready, message, status;
    vm.runInNewContext(entry, {
      app: { whenReady: () => ({ then(fn) { ready = fn; } }), getLocale: () => "zh-CN", exit(value) { status = value; } },
      isWindows: true, isPackaged: true, isInstallerWarmup: false, currentVersion: "1.1.0", currentReleaseId: "target",
      ownerToken: "owner", runSidecar() {}, appendStartupLog() {}, serializeError: String,
      async prepareDesktopStartup() { throw Object.assign(new Error(code), { code, service: "sqlite-server", ...details }); },
      dialog: { showErrorBox(_title, text) { message = text; } },
    });
    await ready();
    assert.match(message, expected);
    if (code !== "update_service_exited") assert.doesNotMatch(message, /退出码/);
    assert.equal(status, 1);
  }
});
