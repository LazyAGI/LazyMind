import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import path from "node:path";
import { tmpdir } from "node:os";
import { PassThrough } from "node:stream";
import test from "node:test";
import vm from "node:vm";

const require = createRequire(new URL("../electron/src/main.js", import.meta.url));
const { createDesktopUpdater } = require("./update-controller");
const { createCLIInstallIntentStore } = require("./update-install-intent");
const { prepareDesktopStartup } = require("./update-startup");
const { createNativeUpdateInstaller } = require("./native-update-installer");
const { createUnsignedTestInstaller } = require("./unsigned-test-installer");
const { createUpdateInstallFlow } = require("./update-install-flow");
const tx = "a".repeat(32);
const source = fs.readFileSync(new URL("../electron/src/main.js", import.meta.url), "utf8");
function temporary(t) {
  const root = fs.realpathSync(fs.mkdtempSync(path.join(tmpdir(), "cdc-preflight-")));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  return root;
}

for (const platform of ["win32", "darwin"]) test("one startup inspection restores " + platform + " install reminder", async t => {
  const root = temporary(t);
  const calls = [];
  const pending = { version: 2, status: "allowed", phase: "pending", transactionId: tx,
    nextVersion: "1.0.1", sourceVersion: "1.0.0", releaseId: "target" };
  let store;
  const context = {
    isPackaged: true, isWindows: platform === "win32", currentVersion: "1.0.0", ownerToken: "owner", currentReleaseId: "source",
    app: { getVersion: () => "1.0.0", getPath: () => root }, path, sidecarPath: "/fixture/manager",
    sidecarArgs: (name, args) => args, sidecarEnv: () => ({}), createDesktopUpdater,
    createCLIInstallIntentStore: (...args) => (store = createCLIInstallIntentStore(...args)),
    createDownloadIntentStore: () => ({ read() {} }), nativeUpdateInstaller: { dispose() {} }, updateRuntime: {}, invokeUpdateHelper() {},
    require: () => ({ execFileSync(_file, args) { calls.push(args[1]); return '{"status":"allowed"}'; } }),
    runSidecar: async (_, args) => { calls.push(args[1]); return JSON.stringify(pending); },
  };
  const updater = source.slice(source.indexOf("const desktopUpdater = createDesktopUpdater("), source.indexOf("\nregisterUpdateIPC("));
  const start = source.indexOf("const startupParameters =");
  const params = source.slice(start, source.indexOf("\n    try {", start));
  vm.runInNewContext(updater + "\n" + params + "\nthis.testPair = [desktopUpdater, startupParameters];", context);
  const [controller, options] = context.testPair;
  t.after(() => controller.dispose());
  assert.equal((await prepareDesktopStartup({ ...options, platform })).allowed, true);
  assert.deepEqual(calls, ["inspect"]);
  assert.equal(controller.getState().pendingUpdate, true);
  assert.equal(controller.getState().releaseId, "target");
  assert.equal(store.read(), null);
  assert.deepEqual(calls, ["inspect", "inspect-store"]);

  const commands = [];
  context.runSidecar = async (cmd, args) => {
    commands.push([cmd, ...args]);
    return JSON.stringify({ status: args[1] });
  };
  const installing = { ...pending, phase: "installing", epoch: 7, selectedReleaseId: "target" };
  await store.write(installing);
  await store.write(installing, true);
  await store.write({ ...installing, phase: "repair" }, true);
  const command = ["update-bootstrap", "--action", "installing", "--transaction-id", tx, "--epoch", "7", "--selected-release-id", "target"];
  assert.deepEqual(commands, [command, [...command, "--task-wait-expired"],
    ["update-bootstrap", "--action", "repair", "--transaction-id", tx, "--epoch", "7"]]);
});

const pin = digit => ({ size: 4, sha256: digit.repeat(64), url: "https://fixture.invalid/data" });
for (const win of [true, false]) for (const scenario of ["ok", "wrong-tx", "stop-failed", "refused"]) {
  test("CDC preflight " + (win ? "Windows " : "Mac ") + scenario, { skip: !win && process.platform === "win32" }, async t => {
    const dir = temporary(t);
    const profile = { application: path.join(dir, "Fixture.app"), updater: path.join(dir, "updater") };
    const resourcesPath = path.join(profile.application, "Contents/Resources");
    const bin = path.join(resourcesPath, "runtime/bin");
    fs.mkdirSync(bin, { recursive: true });
    const configuration = { version: "1.0.0", releaseId: "source", updaterProtocol: 2, trustDomain: "fixture",
      ...(win ? { platform: "windows", arch: "amd64", mode: "windows-policy", channel: "stable", audience: "official", signingIdentity: "Fixture" }
        : { platform: "darwin", arch: "arm64", mode: "unsigned-test", channel: "personal-test", audience: "personal", signingIdentity: "adhoc" }) };
    const next = { ...configuration, version: "1.0.1", releaseId: "target", package: pin("1"), components: pin("2"), feed: pin("3"), installedManifest: pin("4") };
    const offer = { status: "direct", next, policyDigest: "5".repeat(64), policySequence: 1 };
    const receipt = { ...offer, releaseId: next.releaseId, version: next.version, dataProfile: "known",
      cdc: { sourceReleaseId: "source", targetPackageSHA256: next.package.sha256, manifest: pin("6"), ...(!win && { macPackage: pin("7") }) },
      packagePath: path.join(dir, win ? pin("6").sha256 + ".cdc-manifest.json.gz" : pin("7").sha256 + ".mac.zip"),
      installedManifestPath: path.join(dir, "installed-manifest.json"), feedPath: path.join(dir, next.feed.sha256 + ".feed.json") };
    const events = path.join(dir, "events");
    const log = event => fs.appendFileSync(events, event + "\n");
    const ready = JSON.stringify({ status: "preflight_ready", transactionId: scenario === "wrong-tx" ? "b".repeat(32) : tx });
    const reply = scenario === "refused" ? { status: "check_failed", reason: "offer_changed" }
      : win ? { status: "handoff_accepted", transactionId: tx } : { status: "accepted" };
    let command;
    const host = { profile, resourcesPath, currentVersion: "1.0.0", platform: "win32", arch: "x64", isPackaged: true,
      setQuitting() {}, quit() { log("quit"); }, handoffTimeoutMs: 1000,
      spawn(file, args, options) {
        assert.equal(file, path.join(bin, "lazymind-update-helper.exe"));
        assert.equal(args[1], tx);
        command = args[0];
        const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), kill() {}, unref() {} });
        setImmediate(() => { log("ready"); child.stdout.write(ready + "\n"); });
        child.stdin.on("data", data => {
          assert.equal(String(data), "1");
          log("commit");
          setImmediate(() => {
            log("reply");
            child.stdout.write(JSON.stringify(reply) + "\n");
          });
        });
        return child;
      } };
    if (!win) {
      fs.writeFileSync(path.join(resourcesPath, "app-update.yml"), JSON.stringify({ lazymind: { ...configuration, protocol: 2 },
        updaterCacheDirName: "LazyMind-fixture-personal-personal-test" }));
      fs.writeFileSync(path.join(bin, "unsigned-update-helper"), `#!/bin/sh
if [ "$1" = prepare ]; then echo '{"status":"prepared","releaseId":"target","id":"${tx}"}'; exit; fi
[ "$2" = "${tx}" ] || exit 1
echo "$1" > "${dir}/command"
echo ready >> "${events}"
echo '${ready}'
[ "$(head -c 1)" = 1 ] || exit 2
echo commit >> "${events}"
echo reply >> "${events}"
echo '${JSON.stringify(reply)}'
`, { mode: 0o700 });
    }
    const installer = win ? createNativeUpdateInstaller(host) : createUnsignedTestInstaller(host);
    let state = {}, saved;
    const flow = createUpdateInstallFlow({ currentVersion: configuration.version, nativeInstaller: installer,
      store: { read: () => saved, write(row) { saved = row; if (row.phase === "installing") log("installing"); },
        cancelFailedStop() { log("cancel"); } },
      context: () => ({ configuration, offer, receipt }), download: async () => {},
      rediscover: async () => ({ decision: offer, local: { dirty: false, dataProfile: "known" } }),
      clock: { setTimeout: setImmediate, clearTimeout: clearImmediate },
      runtime: { prepareComponents: async () => ({ status: "prepared", transactionId: tx, dataProfile: "known", sourceHadRAG: false, componentMode: "absent" }),
        verifyComponents: async () => ({ dataProfile: "known" }), status: async () => ({ active: 0 }),
        pause: async epoch => { log("pause"); return { paused: true, epoch, active: 0 }; }, resume() {},
        stop: async () => { log("stop"); if (scenario === "stop-failed") throw new Error("stop"); } },
      publish: patch => { state = { ...state, ...patch }; }, getState: () => state, report() {}, clearDownloadIntent() {}, invalidateOffer() {} });
    t.after(() => flow.dispose());
    await flow.begin(next.releaseId);
    const entries = () => fs.existsSync(events) ? fs.readFileSync(events, "utf8").trim().split("\n") : [];
    for (let i = 0; i < 300 && !entries().includes("quit") && state.updating; i++) await new Promise(resolve => setTimeout(resolve, 10));
    assert.deepEqual(entries(), scenario === "wrong-tx" ? ["ready"] :
      ["ready", "pause", "installing", "stop", ...(scenario === "stop-failed" ? ["cancel"] : ["commit", "reply", ...(scenario === "ok" ? ["quit"] : [])])], JSON.stringify(state));
    assert.equal(win ? command : fs.readFileSync(path.join(dir, "command"), "utf8").trim(), win ? "windows-preflight" : "preflight");
    if (scenario === "wrong-tx") assert.equal(state.phase, "error");
    if (scenario === "refused") assert.equal(state.updating, false);
  });
}
