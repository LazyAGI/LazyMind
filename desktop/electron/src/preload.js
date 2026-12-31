function createDesktopBridge(ipcRenderer, webUtils) {
  return {
    platform: process.platform,
    collectMarkdownImages: (file, references) => {
      const filename = webUtils?.getPathForFile(file);
      if (!filename) return Promise.resolve({ images: [], warnings: ['无法确定原始 Markdown 文件位置。'] });
      return ipcRenderer.invoke('lazymind:collectMarkdownImages', { filename, references });
    },
    openExternal: (url) => ipcRenderer.invoke("lazymind:openExternal", url),
    ...(process.platform === "darwin" ? {
      recordingNativeStart: () => ipcRenderer.invoke("lazymind:recordingNativeStart"),
      recordingNativeStop: (id) => ipcRenderer.invoke("lazymind:recordingNativeStop", id),
      recordingNativeCancel: () => ipcRenderer.invoke("lazymind:recordingNativeCancel"),
      recordingNativeSettings: () => ipcRenderer.invoke("lazymind:recordingNativeSettings"),
      onRecordingNativeEvent: (handler) => {
        const listener = (_event, message) => handler(message);
        ipcRenderer.on("lazymind:recordingNativeEvent", listener);
        return () => ipcRenderer.removeListener("lazymind:recordingNativeEvent", listener);
      },
    } : {}),
    recordingInputPermission: () => ipcRenderer.invoke("lazymind:recordingInputPermission"),
    recordingInputSettings: () => ipcRenderer.invoke("lazymind:recordingInputSettings"),
    recordingInputStart: (startedAt) => ipcRenderer.invoke("lazymind:recordingInputStart", startedAt),
    recordingInputStop: (id) => ipcRenderer.invoke("lazymind:recordingInputStop", id),
    recordingInputCancel: (id) => ipcRenderer.invoke("lazymind:recordingInputCancel", id),
    browserSessionSet: (value) => ipcRenderer.invoke("lazymind:browserSessionSet", value),
    browserStatus: () => ipcRenderer.invoke("lazymind:browserStatus"),
    browserSelect: (engine) => ipcRenderer.invoke("lazymind:browserSelect", engine),
    browserOpen: (url) => ipcRenderer.invoke("lazymind:browserOpen", url),
    openLogsDir: () => ipcRenderer.invoke("lazymind:openLogsDir"),
    openDataDir: () => ipcRenderer.invoke("lazymind:openDataDir"),
    openNotificationSettings: () => ipcRenderer.invoke("lazymind:openNotificationSettings"),
    openBrowserExtensionDir: () => ipcRenderer.invoke("lazymind:openBrowserExtensionDir"),
    runtimeStatus: () => ipcRenderer.invoke("lazymind:runtimeStatus"),
    updateStatus: () => ipcRenderer.invoke("lazymind:update:status"),
    updateCheck: () => ipcRenderer.invoke("lazymind:update:check"),
    updateDismissNotice: (noticeId) => ipcRenderer.invoke("lazymind:update:dismiss-notice", noticeId),
    updateDownload: (releaseId) => ipcRenderer.invoke("lazymind:update:download", releaseId),
    updateResume: () => ipcRenderer.invoke("lazymind:update:resume"),
    updateInstall: (releaseId) => ipcRenderer.invoke("lazymind:update:install", releaseId),
    updateLater: () => ipcRenderer.invoke("lazymind:update:later"),
    updateCancel: () => ipcRenderer.invoke("lazymind:update:cancel"),
    updateReveal: () => ipcRenderer.invoke("lazymind:update:reveal"),
    workflowAskDraft: (scope, answers) => ipcRenderer.invoke("lazymind:workflowAskDraft", scope, answers),
    onUpdateState: (handler) => {
      const listener = (_event, state) => handler(state);
      ipcRenderer.on("lazymind:update:state", listener);
      return () => ipcRenderer.removeListener("lazymind:update:state", listener);
    },
    appVersion: () => ipcRenderer.invoke("lazymind:appVersion"),
    agentIntegrationStatuses: (refreshInstallations = false, agent) => ipcRenderer.invoke("lazymind:agentIntegrationStatuses", refreshInstallations === true, ...(agent ? [agent] : [])),
    agentIntegrationAction: (agent, action) => ipcRenderer.invoke("lazymind:agentIntegrationAction", agent, action),
    executorIntegrationPolicies: (provider) => ipcRenderer.invoke("lazymind:executorIntegrationPolicies", ...(provider ? [provider] : [])),
    executorIntegrationAction: (provider, action) => ipcRenderer.invoke("lazymind:executorIntegrationAction", provider, action),
    ankiIntegrationStatus: () => ipcRenderer.invoke("lazymind:ankiIntegrationStatus"),
    openAnki: () => ipcRenderer.invoke("lazymind:openAnki"),
    agentExecutableBindings: () => ipcRenderer.invoke("lazymind:agentExecutableBindings"),
    agentExecutableBind: (target, executablePath) => ipcRenderer.invoke("lazymind:agentExecutableBind", target, executablePath),
    agentExecutableClear: (target) => ipcRenderer.invoke("lazymind:agentExecutableClear", target),
    assistantSessionSet: (session) => ipcRenderer.invoke("lazymind:assistantSessionSet", session),
    assistantSessionClear: (request) => ipcRenderer.invoke("lazymind:assistantSessionClear", request),
    restartRuntime: (options) => options === undefined
      ? ipcRenderer.invoke("lazymind:restartRuntime")
      : ipcRenderer.invoke("lazymind:restartRuntime", { reload: options?.reload !== false }),
    resetRuntime: (scope) => ipcRenderer.invoke("lazymind:resetRuntime", scope),
    localFolderAccessStatus: () => ipcRenderer.invoke("lazymind:localFolderAccessStatus"),
    chooseLocalDiscoveryRoots: () => ipcRenderer.invoke("lazymind:chooseLocalDiscoveryRoots"),
    discoverLocalFolders: () => ipcRenderer.invoke("lazymind:discoverLocalFolders"),
    authorizeLocalFolders: (paths) => ipcRenderer.invoke("lazymind:authorizeLocalFolders", paths),
    selectFolder: () => ipcRenderer.invoke("lazymind:selectFolder"),
    selectLocalWorkspace: () => ipcRenderer.invoke("lazymind:selectLocalWorkspace"),
    reauthorizeLocalWorkspace: (workspaceId) => ipcRenderer.invoke("lazymind:reauthorizeLocalWorkspace", workspaceId),
    authorizeLocalWorkspace: (selectionToken) => ipcRenderer.invoke("lazymind:authorizeLocalWorkspace", selectionToken),
    obsidianConfigStatus: () => ipcRenderer.invoke("lazymind:obsidianConfigStatus"),
    selectObsidianRoot: () => ipcRenderer.invoke("lazymind:selectObsidianRoot"),
    clearObsidianRoot: () => ipcRenderer.invoke("lazymind:clearObsidianRoot"),
    selectExecutable: (target) => ipcRenderer.invoke("lazymind:selectExecutable", target),
    exportDiagnostics: () => ipcRenderer.invoke("lazymind:exportDiagnostics"),
    localFileAction: (payload) => ipcRenderer.invoke("lazymind:localFileAction", payload),
    openChatExternal: (url) => ipcRenderer.invoke("lazymind:openChatExternal", url),
    showItemInFolder: (payload) => ipcRenderer.invoke("lazymind:showItemInFolder", payload),
    saveFileAs: (payload) => ipcRenderer.invoke("lazymind:saveFileAs", payload),
    downloadFile: (payload) => ipcRenderer.invoke("lazymind:downloadFile", payload),
    notifyAppReady: () => ipcRenderer.send("lazymind:renderer-ready"),
    startupDiagnostics: () => ipcRenderer.invoke("lazymind:startupDiagnostics"),
    copyStartupLogs: () => ipcRenderer.invoke("lazymind:copyStartupLogs"),
    openCloudLogin: (url) => ipcRenderer.invoke("lazymind:openCloudLogin", url),
    openManagedProviderAuthorization: (url) => ipcRenderer.invoke("lazymind:openManagedProviderAuthorization", url),
    openFeishuCLIAuthorization: (url) => ipcRenderer.invoke("lazymind:openFeishuCLIAuthorization", url),
    openGitHubCLIAuthorization: (url) => ipcRenderer.invoke("lazymind:openGitHubCLIAuthorization", url),
    openCloudRegister: () => ipcRenderer.invoke("lazymind:openCloudRegister"),
    openCloudTokenPlan: (url) => ipcRenderer.invoke("lazymind:openCloudTokenPlan", url),
    onStartupDiagnosticsUpdate: (handler) => {
      if (typeof handler !== "function") return () => {};
      const listener = (_event, payload) => handler(payload);
      ipcRenderer.on("lazymind:startupDiagnosticsUpdate", listener);
      return () => ipcRenderer.removeListener("lazymind:startupDiagnosticsUpdate", listener);
    },
  };
}

function installDesktopBridge(contextBridge, ipcRenderer, webUtils) {
  const bridge = createDesktopBridge(ipcRenderer, webUtils);
  contextBridge.exposeInMainWorld("lazymindDesktop", bridge);
  return bridge;
}

// Same immutable base + session-scoped refresh format as frontend auth.ts.
// Never merge credentials from a different active-session generation.
function storedNotificationUser(target, raw) {
  const user = JSON.parse(raw);
  if (!user?.token) return user;
  const entry = JSON.parse(target.localStorage.getItem(`lazymind:refresh:${user.sessionId || user.token}`));
  return entry?.base === raw && entry?.endpoint === `${target.location.origin}/api/authservice/auth/refresh`
    ? { ...user, ...entry.credentials } : user;
}

function installNotificationSessionSync(target, bridge) {
  let previous;
  let previousSession;
  const sync = () => {
    let user;
    try { user = storedNotificationUser(target, target.localStorage.getItem("lazymind:user")); } catch { /* Treat invalid storage as logged out. */ }
    const value = user?.token && user?.refreshToken ? {
      server_url: target.location.origin, username: user.username,
      access_token: user.token, refresh_token: user.refreshToken,
      role: user.role, tenant_id: user.tenantId || user.tenant_id,
    } : null;
    const fingerprint = JSON.stringify(value);
    if (previous === fingerprint) return;
    previous = fingerprint;
    const expected = previousSession;
    if (value) previousSession = value;
    const operation = value ? bridge.assistantSessionSet(value)
      : expected ? bridge.assistantSessionClear({ expected_session: expected }) : undefined;
    Promise.resolve(operation).then(() => {
      if (!value && previousSession === expected) previousSession = undefined;
    }).catch(() => {
      // A later readiness/login event can retry; never log session material.
      if (previous === fingerprint) previous = undefined;
    });
  };
  const events = ["DOMContentLoaded", "lazymind:user-change", "storage"];
  for (const event of events) target.addEventListener(event, sync);
  if (target.document.readyState !== "loading") sync();
  // Closing the renderer is background mode, not logout.
  return () => { for (const event of events) target.removeEventListener(event, sync); };
}

function restoreNotificationSession(target, ipcRenderer) {
  try {
    const raw = target.localStorage.getItem("lazymind:user");
    const user = storedNotificationUser(target, raw);
    if (!user?.token || !user?.refreshToken) return;
    const session = ipcRenderer.sendSync("lazymind:notificationSessionRestore", {
      server_url: target.location.origin, access_token: user.token, refresh_token: user.refreshToken,
    });
    if (!session?.access_token || !session.refresh_token || session.server_url !== target.location.origin
      || target.localStorage.getItem("lazymind:user") !== raw) return;
    const base = JSON.parse(raw);
    target.localStorage.setItem(`lazymind:refresh:${base.sessionId || base.token}`, JSON.stringify({
      base: raw, endpoint: `${target.location.origin}/api/authservice/auth/refresh`,
      credentials: { token: session.access_token, refreshToken: session.refresh_token, timestamp: Date.now() },
    }));
  } catch { /* Unavailable storage/IPC must never restore or log credentials. */ }
}

if (process.type === "renderer") {
  const { contextBridge, ipcRenderer, webUtils } = require("electron");
  restoreNotificationSession(window, ipcRenderer);
  const bridge = installDesktopBridge(contextBridge, ipcRenderer, webUtils);
  installNotificationSessionSync(window, bridge);
  // Only invalidate. The main process reads the preference from Core.
  window.addEventListener("lazymind:developer-active-change", () => {
    void ipcRenderer.invoke("lazymind:update:eligibility").catch(() => {});
  });
}

module.exports = { createDesktopBridge, installDesktopBridge, installNotificationSessionSync, restoreNotificationSession };
