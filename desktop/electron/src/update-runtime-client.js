const path = require("node:path");
const failure = code => Object.assign(new Error(code), { code });
const v1HandoffTimeoutMs = 180_000;
const maxInstalledManifestBytes = 4 * 1024 * 1024;

function validInstalledManifest(artifact) {
  return typeof artifact?.url === "string" && artifact.url.length > 0
    && /^[a-f0-9]{64}$/.test(artifact.sha256 || "")
    && Number.isSafeInteger(artifact.size) && artifact.size > 0 && artifact.size <= maxInstalledManifestBytes;
}

function validInstalledManifestPath(filename) {
  return typeof filename === "string" && path.isAbsolute(filename) && !filename.includes("\0");
}

function validWindowsFullDelivery(filename, artifact) {
  return validInstalledManifestPath(filename) && /^[a-f0-9]{64}$/.test(artifact?.sha256 || "")
    && path.basename(filename) === artifact.sha256 + ".guarded.exe";
}

function validCDCDelivery(config, release, receipt) {
  const { cdc, packagePath, feedPath } = receipt;
  const validPin = pin => typeof pin?.sha256 === "string" && /^[a-f0-9]{64}$/.test(pin.sha256)
    && Number.isSafeInteger(pin.size) && pin.size > 0;
  if (!cdc || config.updaterProtocol !== 2 || cdc.sourceReleaseId !== config.releaseId
    || receipt.version !== release.version || receipt.releaseId !== release.releaseId
    || !validPin(release.package) || cdc.targetPackageSHA256 !== release.package.sha256
    || !validPin(cdc.manifest) || !validPin(release.feed) || !validInstalledManifestPath(packagePath)
    || feedPath !== path.join(path.dirname(packagePath), release.feed.sha256 + ".feed.json")) return false;
  if (config.mode === "windows-policy") return config.platform === "windows" && !cdc.macPackage
    && path.basename(packagePath) === cdc.manifest.sha256 + ".cdc-manifest.json.gz";
  return config.platform === "darwin" && validPin(cdc.macPackage)
    && path.basename(packagePath) === cdc.macPackage.sha256 + ".mac.zip";
}

function targetComponentRevisions(plan) {
  if (typeof plan?.sourceHadRAG !== "boolean" || plan.componentMode !== (plan.sourceHadRAG ? "sync-target" : "absent")) return null;
  const missing = plan.unavailableComponents === undefined ? [] : plan.unavailableComponents;
  if (!Array.isArray(missing) || missing.some(id => id !== "rag" && id !== "cluster")
    || new Set(missing).size !== missing.length || (missing.includes("rag") && !plan.sourceHadRAG)) return null;
  const expectsRAG = plan.sourceHadRAG && !missing.includes("rag");
  const validRevision = value => typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
  const ragRevision = plan.targetRAG?.revision ?? plan.targetRAGRevision;
  if (plan.targetComponents === undefined) {
    if (expectsRAG) return validRevision(ragRevision) ? { rag: ragRevision } : null;
    return plan.targetRAG === undefined && !ragRevision ? {} : null;
  }
  const targets = plan.targetComponents;
  if (!targets || typeof targets !== "object" || Array.isArray(targets)) return null;
  const entries = Object.entries(targets);
  if (!entries.length || entries.length > 32 || entries.some(([id, target]) => !/^[a-z][a-z0-9-]{0,63}$/.test(id)
    || missing.includes(id) || target?.id !== id || !validRevision(target.revision))) return null;
  const revisions = Object.fromEntries(entries.map(([id, target]) => [id, target.revision]));
  if (Object.hasOwn(revisions, "rag") !== expectsRAG || (ragRevision && revisions.rag !== ragRevision)) return null;
  return revisions;
}

function createUpdateRuntimeClient({ runSidecar, localWork, maintenanceActive = () => false, setAdmission, stopAuxiliary, verifyStartup }) {
  let epoch, transactionId, preparation;
  let lastEpoch = Date.now();
  async function bootstrap(action, extra = [], timeout = 180_000) {
    let value;
    try {
      const raw = await runSidecar("update-bootstrap", ["--action", action,
        ...(transactionId ? ["--transaction-id", transactionId] : []), ...extra], { timeout, onSpawn: action === "prepare-components" ? child => { preparation = child; } : undefined });
      if (typeof raw !== "string" || Buffer.byteLength(raw) > 1024 * 1024) throw new Error();
      value = JSON.parse(raw);
    } catch { throw failure("component_maintenance_failed"); }
    if (value?.status === "blocked") throw failure(/^[a-z_]{1,64}$/.test(value.reason || "") ? value.reason : "component_maintenance_failed");
    return value;
  }
  async function invoke(action, requestedEpoch, taskWaitExpired = false) {
    let value;
    try {
      const raw = await runSidecar("update-control", ["--action", action, ...(requestedEpoch ? ["--epoch", String(requestedEpoch)] : []),
        ...(taskWaitExpired ? ["--task-wait-expired"] : [])], { timeout: action === "stop" ? 90_000 : 30_000 });
      if (typeof raw !== "string" || Buffer.byteLength(raw) > 4096) throw new Error();
      value = JSON.parse(raw);
      if (action === "stop") { if (value.status !== "stopped") throw new Error(); }
      else if (!Number.isSafeInteger(value.active) || value.active < 0 || typeof value.paused !== "boolean" || !Number.isSafeInteger(value.epoch) || value.epoch < 0 || value.paused !== (value.epoch !== 0)
        || (action === "pause" && (!value.paused || value.epoch !== requestedEpoch)) || (action === "resume" && value.paused)) throw new Error();
      return value;
    } catch { throw failure(action === "stop" ? "runtime_stop_failed" : "task_state_unknown"); }
  }
  async function componentCheck(args, timeout = v1HandoffTimeoutMs) {
    let value;
    try {
      const raw = await runSidecar("update-components-check", args, { timeout });
      if (typeof raw !== "string" || Buffer.byteLength(raw) > 4096) throw new Error();
      value = JSON.parse(raw);
    } catch { throw failure("data_unknown"); }
    if (value?.status === "blocked") throw failure(/^[a-z_]{1,64}$/.test(value.reason || "") ? value.reason : "data_unknown");
    return value;
  }
  const validAttempt = id => typeof id === "string" && /^[a-f0-9]{32}$/.test(id);
  const validPrepared = value => value?.status === "prepared" && validAttempt(value.attemptId)
    && (value.previousAttemptId === undefined || (validAttempt(value.previousAttemptId) && value.previousAttemptId !== value.attemptId));
  async function verifyV1(release, receipt, mode, attemptId) {
    const artifact = release?.components, filename = receipt?.componentsPath;
    if (typeof filename !== "string" || !path.isAbsolute(filename) || filename.includes("\0")
      || !/^[a-f0-9]{64}$/.test(artifact?.sha256 || "") || !Number.isSafeInteger(artifact?.size)
      || artifact.size <= 0 || artifact.size > 1024 * 1024) throw failure("component_update_incompatible");
    const args = ["--components", filename, "--sha256", artifact.sha256, "--size", String(artifact.size)];
    if (mode) args.push(mode, release.releaseId, "--package", receipt.packagePath);
    if (attemptId !== undefined) {
      if (!validAttempt(attemptId)) throw failure("update_transaction_conflict");
      args.push("--attempt-id", attemptId);
    }
    const value = await componentCheck(args, mode ? v1HandoffTimeoutMs : 30_000);
    if (!/^[A-Za-z0-9._-]{1,128}$/.test(value?.dataProfile || "")) throw failure("data_unknown");
    if (mode === "--prepare-handoff") {
      if (!validPrepared(value) || value.releaseId !== release.releaseId) throw failure("data_unknown");
      if (value.previousAttemptId !== undefined && value.attemptId !== attemptId && value.previousAttemptId !== attemptId) throw failure("update_transaction_conflict");
    } else if (value.status !== "compatible") throw failure("data_unknown");
    if (mode === "--handoff" && value.attemptId !== undefined && value.attemptId !== attemptId) throw failure("update_transaction_conflict");
    return value;
  }
  return {
    maintenanceActive,
    nextEpoch() { return lastEpoch = Math.max(lastEpoch + 1, Date.now()); },
    async prepareComponents(release, receipt) {
      const args = ["--release-id", release.releaseId,
        "--package", receipt.packagePath, "--components", receipt.componentsPath, "--control-stdin"];
      if (receipt.selectedReleaseId) args.push("--selected-release-id", receipt.selectedReleaseId);
      if (release.installedManifest !== undefined) {
        if (!validInstalledManifest(release.installedManifest) || !validInstalledManifestPath(receipt.installedManifestPath)) {
          throw failure("installed_manifest_invalid");
        }
        args.push("--installed-manifest", receipt.installedManifestPath);
      }
      const value = await bootstrap("prepare-components", args, 40 * 60_000);
      if (!/^[a-f0-9]{32}$/.test(value?.transactionId || "")) throw failure("component_state_unknown");
      preparation = undefined;
      transactionId = value.transactionId;
      return value;
    },
    async cancelPreparation() { preparation?.stdin?.end("cancel\n"); },
    async verifyComponents(release, receipt, handoff, attemptId) {
      if (transactionId) {
        const result = await bootstrap("verify-components", receipt.selectedReleaseId ? ["--selected-release-id", receipt.selectedReleaseId] : []);
        if (result?.status !== "compatible" || !/^[A-Za-z0-9._-]{1,128}$/.test(result.dataProfile || "")) throw failure("component_state_unknown");
        return result;
      }
      if (handoff === "prepare") return verifyV1(release, receipt, "--prepare-handoff", attemptId);
      if (handoff !== undefined && (handoff !== "authorize" || !validAttempt(attemptId))) throw failure("update_transaction_conflict");
      const value = await verifyV1(release, receipt, handoff ? "--handoff" : undefined, attemptId);
      return { dataProfile: value.dataProfile };
    },
    async inspectV1Handoff() {
      const value = await componentCheck(["--inspect-handoff"]);
      if (value?.status === "absent" && Object.keys(value).length === 1) return value;
      if (!validPrepared(value) || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(value.releaseId || "")) throw failure("update_incomplete");
      return value;
    },
    async discardV1Handoff(releaseId, attemptId) {
      const args = ["--discard-handoff", releaseId];
      if (attemptId !== undefined) {
        if (!validAttempt(attemptId)) throw failure("update_transaction_conflict");
        args.push("--attempt-id", attemptId);
      }
      const result = await componentCheck(args);
      if (result?.status !== "compatible") throw failure("update_record_write");
    },
    async status() { const remote = await invoke("status"); if (remote.paused) throw failure("task_state_unknown"); return { ...remote, active: remote.active + localWork() }; },
    async pause(value) {
      if (!Number.isSafeInteger(value) || value <= 0 || epoch && epoch !== value) throw failure("update_control_invalid");
      epoch = value; setAdmission(false);
      const remote = await invoke("pause", value);
      return { ...remote, active: remote.active + localWork() };
    },
    async resume(value) {
      if (epoch && epoch !== value) throw failure("update_control_invalid");
      await invoke("resume", value);
      epoch = undefined; setAdmission(true);
    },
    async stop(value, taskWaitExpired = false) {
      if (!epoch || epoch !== value || maintenanceActive() || (!taskWaitExpired && localWork() !== 0)) throw failure("tasks_active");
      // Stop browser/agent auxiliary owners first, then the service supervisor.
      await stopAuxiliary();
      return invoke("stop", value, taskWaitExpired);
    },
    verifyStartup,
  };
}
module.exports = { createUpdateRuntimeClient, targetComponentRevisions, validInstalledManifest, validInstalledManifestPath, validWindowsFullDelivery, validCDCDelivery };
