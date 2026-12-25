const { isTrustedNotificationSender } = require("./native-notifications");
const { createUpdateInstallFlow } = require("./update-install-flow");
const { validInstalledManifest, validInstalledManifestPath, validWindowsFullDelivery, validCDCDelivery } = require("./update-runtime-client");
const clone = (value) => JSON.parse(JSON.stringify(value));
const failure = (code) => Object.assign(new Error(code), { code });
const reasonFor = (error) => /^[a-z_]{1,64}$/.test(error?.code || "") ? error.code : "check_failed";
const minimumCheckInterval = 25 * 60_000;
const focusRetryDelay = 60_000;

function noticeIdFor({ phase, reason, releaseId, currentVersion, nextVersion, targetVersion, pendingDownload, pendingUpdate, updating }) {
  if (pendingDownload || pendingUpdate || updating) return;
  if (phase === "blocked" || (phase === "error" && !releaseId)) return `check:${reason || "check_failed"}`;
  if (phase === "installed") return `installed:${currentVersion}`;
  if (phase === "available" && nextVersion) return `available:${nextVersion}:${targetVersion || nextVersion}`;
}

function createDesktopUpdater({ currentVersion, invokeHelper, readLocalState, readDeveloperScope, revealPackage = () => {},
  downloadIntent, installIntent, deferInstallIntent = false, nativeInstaller, runtime, clock = { setTimeout, clearTimeout }, random = Math.random, report = () => {} }) {
  let state = { revision: 0, phase: "idle", currentVersion, canInstall: false, route: [] };
  let config, checking, checkAbort, active, queued, offer, receipt, timer, started, disposed = false;
  let interrupted, resuming, recordFailure;
  let nextFocusCheckAt = 0;
  let installFlow;
  let offerScope, selectedReleaseId, selecting;
  const officialV2 = () => config?.config?.updaterProtocol === 2 && config.config.audience === "official";
  const preview = version => officialV2() && version?.split("+")[0].includes("-");
  const listeners = new Set();
  const dismissedNotices = new Set();
  let lastNoticeId;
  const getState = () => clone(state);
  const publish = (patch) => {
    if (disposed) return;
    state = { ...state, ...patch, revision: state.revision + 1, canInstall: Boolean(installFlow?.supported(config?.config)) };
    const noticeId = noticeIdFor(state);
    state.notice = noticeId ? { id: noticeId, dismissed: dismissedNotices.has(noticeId) } : undefined;
    // A check may temporarily hide the notice before a click reaches the main process.
    if (noticeId) lastNoticeId = noticeId;
    // A destroyed renderer must never turn a successful transfer into failure.
    for (const listener of listeners) { try { listener(getState()); } catch { /* Renderer lifecycle is independent of downloading. */ } }
  };
  const clearOffer = () => {
    offer = undefined; receipt = undefined;
    offerScope = undefined; selectedReleaseId = undefined;
    return { releaseId: undefined, choices: undefined, nextVersion: undefined, targetVersion: undefined, route: [], downloadedBytes: 0, totalBytes: 0 };
  };
  const offerFields = () => offer ? { releaseId: offer.next.releaseId, nextVersion: offer.next.version,
    choices: offer.choices?.map(({ releaseId, version }) => ({ releaseId, version })),
    targetVersion: offer.targetVersion || offer.next.version, route: [...offer.route], downloadedBytes: 0,
    totalBytes: offer.next.package.size + (offer.next.components?.size || 0)
      + (config?.config?.mode === "windows-policy" ? offer.next.installedManifest.size : 0)
      + (config?.config?.updaterProtocol === 2 ? 0 : offer.next.feed?.size || 0) } : clearOffer();

  const check = (continuing = false, explicit = false) => {
    if (disposed || active || queued || receipt || selecting || (!continuing && (interrupted || resuming || installFlow?.pending()))) return Promise.resolve(getState());
    if (checking) return checking;
    if (recordFailure && !continuing) {
      if (!explicit) return Promise.resolve(getState());
      try { downloadIntent?.clear(); recordFailure = undefined; }
      catch { recordFailure = "update_record_write"; publish({ phase: "error", reason: recordFailure }); return Promise.resolve(getState()); }
    }
    checkAbort = new AbortController();
    const signal = checkAbort.signal;
    const preserveInstalled = !explicit && state.phase === "installed";
    publish({ ...clearOffer(), phase: preserveInstalled ? "installed" : "checking", reason: undefined });
    checking = (async () => {
      try {
        if (!config) config = await invokeHelper("config", {}, { signal });
        if (disposed) return getState();
        if (config.status === "disabled") { publish({ phase: "disabled", reason: "not_configured" }); return getState(); }
        if (config.status !== "enabled" || !config.config) throw failure("helper_protocol");
        if (config.config.version && config.config.version !== currentVersion) throw failure("build_identity_mismatch");
        const local = await readLocalState();
        offerScope = officialV2() ? await readDeveloperScope?.() : undefined;
        if (signal.aborted) return getState();
        if (offerScope) local.developerMode = true;
        const decision = await invokeHelper("discover", { state: local }, { signal });
        if (signal.aborted) return getState();
        if (resuming?.cancelled && recordFailure) throw failure(recordFailure);
        if (["direct", "bridge"].includes(decision.status)) {
          if (!decision.next || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(decision.next.releaseId || "")
            || typeof decision.next.version !== "string" || !Array.isArray(decision.route) || decision.route[0] !== decision.next.releaseId
            || !Number.isSafeInteger(decision.next.package?.size) || decision.next.package.size <= 0) throw failure("helper_protocol");
          if (config.config.mode === "windows-policy" && !validInstalledManifest(decision.next.installedManifest)) throw failure("helper_protocol");
          if (decision.choices && (!offerScope || !Array.isArray(decision.choices) || !decision.choices.length
            || decision.choices[0].releaseId !== decision.next.releaseId
            || decision.choices.some(item => typeof item?.version !== "string" || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(item.releaseId)))) throw failure("helper_protocol");
          if (preview(decision.next.version) && !decision.choices) throw failure("helper_protocol");
          offer = clone(decision);
          const fields = offerFields(); if (!Number.isSafeInteger(fields.totalBytes)) throw failure("helper_protocol");
          publish({ ...fields, phase: "available", reason: "compatible", channel: config.config.channel });
        } else if (decision.status === "up_to_date") publish({ phase: preserveInstalled ? "installed" : "up_to_date", reason: decision.reason, channel: config.config.channel });
        else if (["blocked", "manual_required", "unsupported_system"].includes(decision.status)) publish({ phase: "blocked", reason: decision.reason, channel: config.config.channel });
        else throw failure("helper_protocol");
        nextFocusCheckAt = Date.now() + minimumCheckInterval;
      } catch (error) {
        nextFocusCheckAt = Math.max(nextFocusCheckAt, Date.now() + focusRetryDelay);
        if (!signal.aborted) { const reason = reasonFor(error); publish({ ...clearOffer(), phase: "error", reason }); report(reason); }
      } finally {
        checking = undefined; checkAbort = undefined;
        if (signal.aborted && !disposed) void check();
      }
      return getState();
    })();
    return checking;
  };

  const verifyScope = async () => {
    const scope = offerScope;
    if (!scope || await readDeveloperScope?.() !== scope || scope !== offerScope) throw failure("offer_changed");
  };
  const selectedState = async (id = selectedReleaseId) => {
    const local = await readLocalState();
    if (id) {
      await verifyScope();
      return { ...local, developerMode: true, selectedReleaseId: id };
    }
    return local;
  };
  // A renderer can only nominate a listed ID. Resolve its signed descriptors
  // afresh before creating either a reminder or a native transaction.
  const select = async releaseId => {
    const choice = offer.choices.find(item => item.releaseId === releaseId);
    if (!choice || selecting || active || checking || disposed || interrupted || installFlow?.pending()) throw failure("offer_changed");
    selecting = new AbortController();
    try {
      const local = await selectedState(releaseId);
      const fresh = await invokeHelper("discover", { state: local }, { signal: selecting.signal });
      if (selecting.signal.aborted || fresh.status !== "direct" || fresh.next?.releaseId !== releaseId || fresh.next.version !== choice.version
        || fresh.route?.[0] !== releaseId || fresh.policyDigest !== offer.policyDigest || fresh.policySequence !== offer.policySequence) {
        throw failure("offer_changed");
      }
      offer = clone(fresh);
      delete offer.choices;
      selectedReleaseId = releaseId;
      publish(offerFields());
    } catch (error) {
      publish({ ...clearOffer(), phase: "error", reason: reasonFor(error) });
      throw error;
    } finally {
      const aborted = selecting.signal.aborted;
      selecting = undefined;
      if (aborted && !disposed) void check();
    }
  };

  const launchDownload = (releaseId) => {
    if (disposed || !offer || offer.next.releaseId !== releaseId) return Promise.reject(failure("offer_changed"));
    const operation = { abort: new AbortController(), cancelled: false, promise: null };
    active = operation; receipt = undefined;
    operation.promise = Promise.resolve().then(async () => {
      try {
        if (operation.cancelled || disposed) return;
        try { downloadIntent?.write({ version: 1, sourceVersion: currentVersion, releaseId, nextVersion: offer.next.version }); recordFailure = undefined; }
        catch { recordFailure = "update_record_write"; throw failure(recordFailure); }
        interrupted = undefined;
        publish({ phase: "downloading", reason: undefined, downloadedBytes: 0, pendingDownload: false });
        const local = await selectedState();
        if (operation.cancelled || disposed) return;
        const useCDC = config.config.updaterProtocol === 2 && installFlow?.supported(config.config, true) === true;
        const result = await invokeHelper("download", { releaseId, state: local, ...(useCDC ? { cdc: true } : {}) }, { signal: operation.abort.signal,
          onProgress: (progress) => { if (!disposed && active === operation && !operation.cancelled) publish({ phase: "downloading", downloadedBytes: progress.downloadedBytes, totalBytes: progress.totalBytes }); } });
        if (operation.cancelled || disposed) return;
        if (result.status !== "downloaded" || result.releaseId !== releaseId || Object.hasOwn(result, "fileDelta")) throw failure("helper_protocol");
        // Standalone downloads have no install flow to recheck the selection.
        if (selectedReleaseId && !installFlow?.pending()) {
          await verifyScope();
          if (operation.cancelled || disposed) return;
        }
        if (result.cdc) {
          if (!useCDC || !installFlow?.supported(config.config, true) || offer.status !== "direct"
            || result.policyDigest !== offer.policyDigest || result.policySequence !== offer.policySequence
            || !validCDCDelivery(config.config, offer.next, result)) throw failure("helper_protocol");
        } else if (typeof result.packagePath !== "string" || !result.packagePath) throw failure("helper_protocol");
        if (config.config.mode === "windows-policy" && (!validInstalledManifestPath(result.installedManifestPath)
          || (!result.cdc && !validWindowsFullDelivery(result.packagePath, offer.next.package)))) throw failure("helper_protocol");
        // Keep the measured source profile with the private receipt so even a
        // pre-install recovery failure can later confirm a manual repair.
        receipt = { ...result, dataProfile: local.dataProfile, selectedReleaseId };
        if (useCDC && Number.isSafeInteger(result.transferStats?.networkBytes) && Number.isSafeInteger(result.transferStats?.elapsedMs)) {
          report(`downloaded ${result.cdc ? "CDC" : "full package"}: ${result.transferStats.networkBytes} network bytes, ready in ${result.transferStats.elapsedMs} ms`);
        }
        publish({ phase: "downloaded", reason: undefined, downloadedBytes: state.totalBytes });
      } catch (error) {
        if (!disposed && !operation.cancelled) {
          const reason = reasonFor(error);
          if (reason === "windows_delta_unowned_content" || (reason === "offer_changed" && selectedReleaseId && !installFlow?.pending())) {
            try { clearDownloadIntent(); }
            catch { recordFailure = "update_record_write"; }
            publish({ ...clearOffer(), phase: "blocked", reason: recordFailure || reason, pendingDownload: false });
            report(reason);
            return;
          }
          if (reason === "offer_changed" || reason === "policy_replay" || reason === "policy_signature") clearOffer();
          publish({ ...(offer ? {} : clearOffer()), phase: "error", reason }); report(reason);
        }
      } finally {
        if (active === operation) active = undefined;
        if (!disposed && operation.cancelled && !queued) publish({ ...offerFields(), phase: recordFailure ? "error" : offer ? "available" : "idle", reason: recordFailure });
      }
    }).then(getState);
    return operation.promise;
  };

  const download = (releaseId) => {
    if (typeof releaseId !== "string" || !offer || offer.next.releaseId !== releaseId || checking || disposed) return Promise.reject(failure("offer_changed"));
    if (queued) return queued.promise;
    if (active && !active.cancelled) return active.promise;
    if (!active) return launchDownload(releaseId);
    // A cancelled child may still hold its cache lock and be removing a partial
    // file. Accept the retry intent now, but serialize the new process after it.
    const pending = { cancelled: false, promise: null };
    queued = pending;
    pending.promise = active.promise.catch(() => {}).then(() => {
      if (queued === pending) queued = undefined;
      return disposed || pending.cancelled ? getState() : launchDownload(releaseId);
    });
    return pending.promise;
  };

  const clearDownloadIntent = () => {
    downloadIntent?.clear();
    interrupted = undefined;
    recordFailure = undefined;
  };
  const cancel = (requireClear = false) => {
    if (disposed) return getState();
    if (resuming) resuming.cancelled = true;
    if (queued) { queued.cancelled = true; queued = undefined; }
    if (active && !active.cancelled) { active.cancelled = true; active.abort.abort(); publish({ phase: "cancelling", reason: undefined }); }
    try { clearDownloadIntent(); }
    catch {
      recordFailure = "update_record_write"; publish({ phase: active ? "cancelling" : "error", reason: recordFailure });
      if (requireClear) throw failure(recordFailure);
      return getState();
    }
    publish({ pendingDownload: false, ...(!active && !checking ? { ...(offer ? {} : clearOffer()), phase: receipt ? "downloaded" : offer ? "available" : "idle", reason: undefined } : {}) });
    return getState();
  };
  const resumeDownload = () => {
    if (resuming) return resuming.promise;
    if (!interrupted || disposed) return Promise.reject(failure("download_not_ready"));
    const pending = { releaseId: interrupted.releaseId, cancelled: false, promise: null };
    resuming = pending;
    pending.promise = Promise.resolve().then(async () => {
      if (pending.cancelled || disposed) return getState();
      await check(true);
      if (pending.cancelled || disposed) return getState();
      if (!offer) return getState();
      if (offer.next.releaseId !== pending.releaseId || preview(interrupted?.nextVersion) || offer.choices) {
        try { downloadIntent?.clear(); recordFailure = undefined; } catch { recordFailure = "update_record_write"; publish({ reason: recordFailure, phase: "error" }); return getState(); }
        interrupted = undefined;
        publish({ phase: "available", reason: "offer_changed", pendingDownload: false });
        return getState();
      }
      return download(pending.releaseId);
    }).finally(() => { if (resuming === pending) resuming = undefined; });
    return pending.promise;
  };
  const schedule = () => {
    if (disposed || state.phase === "disabled") return;
    timer = clock.setTimeout(async () => { timer = undefined; if (disposed) return; await check(); schedule(); }, minimumCheckInterval + random() * 10 * 60_000);
    timer?.unref?.();
  };
  try {
    const saved = downloadIntent?.read();
    if (saved?.sourceVersion === currentVersion) {
      interrupted = saved;
      publish({ phase: "interrupted", pendingDownload: true, releaseId: saved.releaseId, nextVersion: saved.nextVersion });
    } else if (saved) downloadIntent.clear();
  } catch { recordFailure = "update_record_read"; publish({ phase: "error", reason: recordFailure }); }
  // The packaged startup inspection is authoritative for the initial reminder only.
  const restoreInstallIntent = initialInspection => {
    if (!installIntent || installFlow || disposed) return;
    installFlow = createUpdateInstallFlow({ currentVersion, initialInspection, store: installIntent, nativeInstaller, runtime, clock, report,
      context: () => ({ configuration: config?.config, offer, receipt, selectedReleaseId }), download, cancelDownload: cancel,
      bindDownloadTransaction: (release, transactionId) => downloadIntent?.write({ version: 1, sourceVersion: currentVersion,
        nextVersion: release.version, releaseId: release.releaseId, transactionId }),
      rediscover: async () => { const local = await selectedState(); return { local, decision: await invokeHelper("discover", { state: local }) }; },
      verifySelection: () => selectedReleaseId ? verifyScope() : undefined,
      publish, getState, revealPackage, clearDownloadIntent, invalidateOffer: clearOffer,
    });
  };
  if (!deferInstallIntent) restoreInstallIntent();
  return { getState, restoreInstallIntent, check: () => check(false, true),
    async eligibilityChanged(preferenceSync = false) {
      if (disposed || !officialV2()) return;
      // Focus also syncs unchanged preferences. Account changes invalidate immediately.
      if (preferenceSync && (selecting || selectedReleaseId) && offerScope) {
        const selected = offer;
        const scope = await readDeveloperScope?.();
        if (disposed || selected !== offer || scope === offerScope) return;
      }
      // In-flight installs retain their exact ID but must fail the next scope check.
      offerScope = undefined;
      checkAbort?.abort();
      selecting?.abort();
      if (selectedReleaseId && !installFlow?.pending()) {
        const transfer = active?.promise;
        publish({ ...clearOffer(), phase: active ? "cancelling" : "idle", packageAvailable: false });
        cancel();
        if (transfer) await transfer;
      } else if (state.choices) {
        publish({ ...clearOffer(), phase: "idle", packageAvailable: false, reason: undefined });
      }
      void check();
    },
    checkOnFocus() {
      if (!started || state.phase === "disabled" || Date.now() < nextFocusCheckAt) return Promise.resolve(getState());
      return check();
    },
    download: (releaseId) => installFlow?.pending() ? Promise.reject(failure("native_update_busy"))
      : offer?.choices ? select(releaseId).then(() => download(releaseId)) : download(releaseId),
    cancel: () => installFlow?.pending() ? installFlow.later() : cancel(),
    resumeDownload: () => installFlow?.pending() ? Promise.reject(failure("native_update_busy")) : resumeDownload(),
    async install(releaseId) {
      if (!installFlow) throw failure("native_install_unavailable");
      const inspection = installFlow.checkSourceOnOpen();
      if (inspection && await inspection === "cancelled") return getState();
      installFlow.assertReady();
      if (!offer) {
        const continuing = installFlow.pending();
        const priorVersion = state.nextVersion;
        await check(true);
        if (continuing && !installFlow.pending()) return getState();
        if (continuing && (preview(priorVersion) || offer?.choices)) throw failure("offer_changed");
      }
      if (offer?.choices) await select(releaseId);
      return installFlow.begin(releaseId || state.releaseId);
    },
    async later() { return installFlow ? installFlow.later() : cancel(); },
    dismissNotice(noticeId) {
      if (!disposed && noticeId && noticeId === lastNoticeId && !dismissedNotices.has(noticeId)) {
        dismissedNotices.add(noticeId);
        publish({});
      }
      return getState();
    },
    subscribe(listener) { listeners.add(listener); return () => listeners.delete(listener); },
    consumeStoppedWindowsUpdate(stop, sourceReleaseId) {
      const saved = interrupted;
      if (!saved?.transactionId || !["windows_delta_unowned_content", "windows_update_preflight_failed"].includes(stop?.reason) || stop.transactionId !== saved.transactionId
        || stop.sourceReleaseId !== sourceReleaseId || stop.sourceVersion !== currentVersion
        || stop.targetReleaseId !== saved.releaseId || stop.targetVersion !== saved.nextVersion) return false;
      try { clearDownloadIntent(); } catch { recordFailure = "update_record_write"; }
      publish({ ...clearOffer(), phase: "blocked", reason: recordFailure || stop.reason, pendingDownload: false });
      return true;
    },
    completeNativeStartup: transactionId => installFlow?.completeNativeStartup(transactionId),
    start() { if (!started) started = Promise.resolve(installFlow?.startup()).then(result => result === "cancelled" ? getState() : check()).then(() => { schedule(); return getState(); }); return started; },
    async revealDownloaded() { if (receipt) await revealPackage(receipt.packagePath); else if (installFlow) await installFlow.reveal(); else throw failure("download_not_ready"); },
    dispose() { if (disposed) return; disposed = true; installFlow?.dispose(); if (timer) clock.clearTimeout(timer); if (queued) queued.cancelled = true; active?.abort.abort(); selecting?.abort(); checkAbort?.abort(); listeners.clear(); },
  };
}

function registerUpdateIPC({ ipcMain, updater, authorize }) {
  const actions = { status: () => updater.getState(), check: () => updater.check(), eligibility: () => updater.eligibilityChanged(true), download: (releaseId) => updater.download(releaseId), cancel: () => updater.cancel(), reveal: () => updater.revealDownloaded(), resume: () => updater.resumeDownload(), install: (releaseId) => updater.install(releaseId), later: () => updater.later(), "dismiss-notice": (noticeId) => updater.dismissNotice(noticeId) };
  for (const [name, action] of Object.entries(actions)) ipcMain.handle(`lazymind:update:${name}`, async (event, value) => {
    if (!authorize(event)) throw failure("update_sender_untrusted");
    return action(value);
  });
}

function sendUpdateState(window, origin, state) {
  if (!window) return false;
  const contents = window.webContents;
  if (!isTrustedNotificationSender({ sender: contents, senderFrame: contents?.mainFrame }, window, origin)) return false;
  try { contents.send("lazymind:update:state", state); return true; } catch { return false; }
}
module.exports = { createDesktopUpdater, registerUpdateIPC, sendUpdateState };
