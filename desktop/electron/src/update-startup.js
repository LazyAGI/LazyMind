const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const { targetComponentRevisions } = require("./update-runtime-client");

function guardDesktopStartup({ isPackaged, sidecarPath, args, env, invoke = execFileSync }) {
  if (!isPackaged) return;
  try {
    if (args?.[0] !== "startup-guard") throw new Error("invalid_guard");
    const output = invoke(sidecarPath, args, {
      env, encoding: "utf8", shell: false, timeout: 180_000,
      maxBuffer: 64 * 1024, windowsHide: true, stdio: ["ignore", "pipe", "pipe"],
    });
    const view = JSON.parse(output);
    if (view?.status !== "allowed") throw Object.assign(new Error("blocked"), { code: view?.reason });
  } catch (cause) {
    const reported = String(cause.stderr || "").trim();
    const reason = cause.code === "ETIMEDOUT" ? "update_guard_timeout" :
      [cause.code, reported].find(value => typeof value === "string" && /^[a-z_]{1,64}$/.test(value));
    throw Object.assign(new Error("update_startup_blocked"), { code: reason || "update_startup_blocked" });
  }
}
module.exports = { guardDesktopStartup };

const startupFailure = code => Object.assign(new Error(code), { code });
function matchesComponentProof(proof, revisions, unavailable = []) {
  const active = proof.components;
  const pending = proof.pendingComponents === undefined ? {} : proof.pendingComponents;
  const missing = proof.unavailableComponents === undefined ? [] : proof.unavailableComponents;
  if (!Array.isArray(missing) || missing.length !== unavailable.length || new Set(missing).size !== missing.length
    || missing.some(id => !unavailable.includes(id))) return false;
  if (![active, pending].every(map => map && typeof map === "object" && !Array.isArray(map))) return false;
  if (Object.keys(active).length + Object.keys(pending).length !== Object.keys(revisions).length) return false;
  return Object.entries(revisions).every(([id, revision]) => Object.hasOwn(active, id) !== Object.hasOwn(pending, id)
    && (Object.hasOwn(active, id) ? active[id] : pending[id]) === revision);
}

async function runUpdateBootstrap(parameters, adopt, observe) {
  if (!parameters.isPackaged) return { allowed: true, runtimeStarted: false };
  const { invoke, ownerToken, platform = process.platform } = parameters;
  const windows = platform === "win32";
  const call = async (action, tx, timeout = 180_000) => {
    observe(action);
    const timeoutCode = windows && action === "up" ? "update_startup_timeout" : undefined;
    let raw;
    try {
      raw = await invoke("update-bootstrap", ["--action", action, ...(tx ? ["--transaction-id", tx] : [])],
        timeoutCode ? { timeout, timeoutCode } : { timeout });
    } catch (error) {
      if (timeoutCode && error?.code === "ETIMEDOUT") throw startupFailure(timeoutCode);
      throw error;
    }
    if (typeof raw !== "string" || Buffer.byteLength(raw) > 1024 * 1024) throw startupFailure("update_record_read");
    let value;
    try { value = JSON.parse(raw); } catch { throw startupFailure("update_record_read"); }
    if (value?.status === "blocked") {
      const error = startupFailure(/^[a-z_]{1,64}$/.test(value.reason || "") ? value.reason : "update_incomplete");
      if (windows && action === "up" && ["update_service_exited", "update_service_start_failed", "update_service_identity_failed"].includes(error.code)
        && typeof value.service === "string" && /^[a-z][a-z0-9_-]{0,63}$/.test(value.service)) {
        error.service = value.service;
        if (error.code === "update_service_exited" && Number.isSafeInteger(value.exitCode)) error.exitCode = value.exitCode;
      }
      throw error;
    }
    return value;
  };
  const slowInspection = windows && parameters.onBootstrapStep ? setTimeout(() => {
    try { parameters.onBootstrapStep("inspect"); }
    catch { /* Progress reporting is independent of startup admission. */ }
  }, 1000) : undefined;
  let record;
  try { record = await call("inspect"); }
  finally { if (slowInspection) clearTimeout(slowInspection); }
  observe("inspect", record);
  if (record.status === "allowed") {
    parameters.onInspection?.(record);
    return { allowed: true, runtimeStarted: false, ...(record.runtimeRoot ? { runtimeRoot: record.runtimeRoot } : {}),
      ...(windows && record.stoppedUpdate ? { stoppedUpdate: record.stoppedUpdate } : {}) };
  }
  const tx = record.transactionId;
  if (!/^[a-f0-9]{32}$/.test(tx || "") || record.owner !== ownerToken) throw startupFailure("update_incomplete");
  const currentRelease = parameters.currentReleaseId || record.currentReleaseId;
  if (record.phase === "activated" && ((currentRelease && record.targetReleaseId && currentRelease !== record.targetReleaseId)
    || (displayVersion(record.targetVersion) && record.targetVersion !== parameters.currentVersion))) {
    const error = startupFailure("update_original_target_required");
    error.targetVersion = displayVersion(record.targetVersion);
    throw error;
  }
  if (!adopt && record.status === "repair") return { allowed: false, repair: true, transactionId: tx };
  if (adopt) {
    const adopted = await call("repair-adopt-current", tx, 180_000);
    if (adopted.status !== "adopted" || adopted.transactionId !== tx || adopted.owner !== ownerToken
      || adopted.targetReleaseId !== currentRelease || adopted.targetVersion !== parameters.currentVersion) throw startupFailure("repair_target_not_accepted");
    record = { ...record, ...adopted, phase: "repair", status: "maintenance_required" };
    observe("repair-adopt-current", record);
    await call("prepare-components", tx, 40 * 60_000);
  }
  const expectedRelease = parameters.currentReleaseId || record.currentReleaseId;
  const expectedComponents = targetComponentRevisions(record);
  if (record.status !== "maintenance_required" || !expectedRelease || record.targetReleaseId !== expectedRelease
    || record.targetVersion !== parameters.currentVersion || !expectedComponents) throw startupFailure("update_incomplete");
  const step = (action, timeout) => {
    if (windows) {
      try { parameters.onBootstrapStep?.(action, record); }
      catch { /* A progress display must not change recovery behavior. */ }
    }
    return call(action, tx, timeout);
  };
  // Windows simple installation also expands and relocates target Python here.
  const activated = await step("activate", windows ? 30 * 60_000 : 360_000);
  if (activated.status !== "activated" || activated.transactionId !== tx || activated.owner !== ownerToken) throw startupFailure("update_incomplete");
  observe("activate", { phase: "activated", targetVersion: record.targetVersion });
  const started = await step("up", windows ? 30 * 60_000 : 180_000);
  if (started.status !== "ready" || started.transactionId !== tx || started.owner !== ownerToken || started.bootstrap !== true) throw startupFailure("update_startup_failed");
  try {
    await parameters.onRuntimeStarted?.(record.runtimeRoot);
    const proof = await step("verify");
    if (proof.status !== "ready" || proof.transactionId !== tx || proof.owner !== ownerToken
      || proof.releaseId !== expectedRelease || proof.version !== parameters.currentVersion
      || proof.dirty !== false || proof.dataProfile !== record.dataProfile
      || !matchesComponentProof(proof, expectedComponents, record.unavailableComponents)) throw startupFailure("update_startup_failed");
    const peers = record.expectedPeers || ["core", "scan"];
    if (!Array.isArray(peers) || !peers.includes("core") || peers.some(name => !["core", "scan"].includes(name))) throw startupFailure("update_startup_failed");
    for (const name of peers) {
      const peer = proof.peers?.[name];
      if (!peer?.ready || !peer.sealed || peer.transactionId !== tx || peer.owner !== ownerToken) throw startupFailure("update_startup_failed");
    }
  } catch (error) {
    await invoke("down", ["--update-bootstrap", tx, "--bootstrap-owner", ownerToken], { timeout: 90_000 }).catch(() => {});
    throw error;
  }
  const complete = await step("complete");
  if (complete.status !== "completed" || complete.transactionId !== tx || complete.owner !== ownerToken
    || (record.expectedPeers || ["core", "scan"]).some(name => complete.peersReleased?.[name] !== true)) throw startupFailure("update_release_failed");
  if (platform === "darwin" && complete.cleanupPending === true) {
    // A subsequent startup retries cleanup from the committed transaction receipt.
    void call("cleanup-committed", tx).catch(() => {});
  }
  parameters.onInspection?.(record);
  return { allowed: true, runtimeStarted: true, transactionId: tx, runtimeRoot: record.runtimeRoot };
}
const displayVersion = value => typeof value === "string" && /^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][a-zA-Z0-9.+-]+)?$/.test(value) && value.length <= 80 ? value : undefined;
function recordUpdateStartup(getDirectory, event) {
  try {
    const dir = getDirectory();
    fs.mkdirSync(dir, { recursive: true });
    fs.appendFileSync(path.join(dir, "desktop-update-recovery.log"), JSON.stringify({ time: new Date().toISOString(), ...event }) + "\n", { mode: 0o600 });
  } catch { /* A diagnostic write must not change recovery behavior. */ }
}
async function observedBootstrap(parameters, adopt) {
  let action = "inspect", phase, targetVersion;
  const observe = (step, record) => {
    if (record) {
      phase = ["pending", "installing", "activated", "repair"].includes(record.phase) ? record.phase : undefined;
      targetVersion = displayVersion(record.targetVersion);
    }
    if (step !== "down") action = step;
  };
  const report = reason => {
    try {
      parameters.onRecovery?.({ action, reason, phase, targetVersion, installedVersion: displayVersion(parameters.currentVersion) });
    } catch { /* Diagnostics may be unavailable before Electron resolves its logs path. */ }
  };
  try {
    const result = await runUpdateBootstrap(parameters, adopt, observe);
    if (!result.allowed) report("update_needs_repair");
    return result;
  } catch (error) {
    report(/^[a-z_]{1,64}$/.test(error?.code || "") ? error.code : "update_startup_failed");
    throw error;
  }
}
module.exports.recordUpdateStartup = recordUpdateStartup;
module.exports.prepareDesktopStartup = parameters => observedBootstrap(parameters, false);
module.exports.adoptDesktopRepair = parameters => observedBootstrap(parameters, true);
