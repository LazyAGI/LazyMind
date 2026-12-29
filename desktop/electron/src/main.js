const {
  app,
  BrowserWindow,
  Notification,
  ipcMain,
  shell,
  dialog,
  clipboard,
  Menu,
  Tray,
  session,
  powerMonitor,
  net,
  desktopCapturer,
  systemPreferences,
  utilityProcess,
  screen,
} = require("electron");
const { spawn, execFile, execFileSync } = require("node:child_process");
const { createHash, createHmac, randomBytes, randomUUID } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const { installScreenCapture } = require("./screen-capture");
const { createInputRecorder } = require("./input-recording");
const { createRecordingHelper } = require("./recording-helper");
const { resolveWindowsDesktopPaths } = require("./desktop-paths");
const { resolveRuntimeLocalFile } = require("./runtime-local-file");
const { createDesktopUpdater, registerUpdateIPC, sendUpdateState } = require("./update-controller");
const { createUpdateHelperClient } = require("./update-helper-client");
const { createDownloadIntentStore } = require("./update-download-intent");
const { createInstallIntentStore, createCLIInstallIntentStore } = require("./update-install-intent");
const { createNativeUpdateInstaller } = require("./native-update-installer");
const { createUpdateRuntimeClient } = require("./update-runtime-client");
const { readRuntimeUpdateState } = require("./runtime-update-state");
const { guardDesktopStartup, prepareDesktopStartup, adoptDesktopRepair, recordUpdateStartup } = require("./update-startup");
const { localFileAction, openChatExternal } = require("./chat-link-actions");
const { collectMarkdownImages } = require('./markdown-images');
const { revealDirectoryFile } = require("./directory-file");
const {
  desktopRuntimeReady,
  isRuntimeOwnershipConflict,
  runtimeExitFailureMessage,
  statusFailureMessage,
} = require("./runtime-status");
const {
  createStartupMetricsRecorder,
  runtimeCapabilityReady,
  writeStartupMetrics,
} = require("./startup-metrics");
const {
  installerWarmupWebPreferences,
  macWarmupCompleted,
  macWarmupMarkerPath,
  markMacWarmupCompleted,
  runInstallerWarmupLifecycle,
} = require("./installer-warmup");
const { clearFrontendCaches } = require("./frontend-cache");
const {
  installExternalNavigationHandler,
  canOpenWebURL,
  isTrustedCloudNavigation,
  isTrustedFeishuCLINavigation,
  isTrustedGitHubCLINavigation,
} = require("./external-navigation");
const { loadDesktopCloudConfiguration } = require("./cloud-release-config");
const { startCloudOAuthCallbackRelay } = require("./cloud-oauth-callback-relay");
const { clearTemporaryCredentials: clearRuntimeTemporaryCredentials } = require("./temporary-credential-cleanup");
const { waitForRendererWithRuntimeRecovery } = require("./renderer-recovery");
const { createDesktopNotifications, isTrustedNotificationSender } = require("./native-notifications.js");
const { createNotificationRuntimeReader } = require("./notification-runtime.js");
const { createNotificationSession } = require("./notification-session.js");
const { createAgentRecovery, runRecoveryCommand } = require("./agent-recovery.js");
const { createPageRecovery } = require("./page-recovery.js");
const { registerNotificationSettingsIPC } = require("./notification-settings.js");
const {
  desktopNotificationAPIOrigin,
  desktopNotificationInstanceID,
  desktopNotificationRuntimeReady,
  resolveAgentConnectorPath,
  desktopDevRendererURL,
  desktopDevRuntimeStatus,
  normalizeLoopbackURL,
  restoreDesktopNotificationSession,
} = require("./desktop-dev");
const {
  collapseRoots,
  containsPath,
  discoverRecommendedFolders,
  loadAccessState,
  recommendationsForExactFolders,
  resolveExistingDirectories,
  saveAccessState,
} = require("./local-folder-access");
const {
  buildObsidianRuntimeEnv,
  clearObsidianConfig,
  isExistingDirectory,
  loadObsidianConfig,
  saveObsidianConfig,
} = require("./obsidian-config");

const { BrowserConnection } = require("./browser-connection");
const { createBrowserAdapter, loadBrowserController, profilePartition } = require("./managed-browser");
const { createEdgeAdapter, findEdge } = require("./edge-browser");
const WebSocket = require("ws");

const isWindows = process.platform === "win32";
const isMac = process.platform === "darwin";
const isInstallerWarmup = isWindows && process.argv.includes("--installer-warmup");
const hasInstalledStorage = isWindows && fs.existsSync(path.join(path.dirname(process.execPath), ".lazymind-installed"));
if (hasInstalledStorage) {
  const root = String(process.env.LAZYMIND_DESKTOP_DATA_ROOT || "").trim();
  const expectedRoot = path.resolve(path.dirname(process.execPath), "..", "Data");
  if (!root || path.resolve(root).toLowerCase() !== expectedRoot.toLowerCase()) {
    dialog.showErrorBox("LazyMind installation location unavailable", "The installation data location is missing or inconsistent. Start LazyMind.exe or repair this installation; no replacement user data will be created.");
    app.exit(1);
    throw new Error("LazyMind installation DataRoot is unavailable");
  }
}
const windowsDesktopPaths = isWindows
  ? resolveWindowsDesktopPaths(process.env, app.getPath("home"))
  : null;

const isPackaged = app.isPackaged;
const unsignedTestProfile = isPackaged && require("../package.json").lazymindUnsignedTest === true
  ? require("./unsigned-test-profile").initializeTestProfile(app, { allowPortableLaunch: require("../package.json").lazymindSharedAdhoc === true }) : null;
const currentVersion = app.getVersion();
let currentReleaseId;
let committedStartupTransaction;
let runtimePrestarted = false;
const desktopDevURL = !isPackaged
  ? normalizeLoopbackURL(process.env.LAZYMIND_DESKTOP_DEV_URL, "LAZYMIND_DESKTOP_DEV_URL")
  : "";
const externalRuntimeURL = desktopDevURL
  ? normalizeLoopbackURL(
    process.env.LAZYMIND_DESKTOP_EXTERNAL_RUNTIME_URL || "http://127.0.0.1:8090",
    "LAZYMIND_DESKTOP_EXTERNAL_RUNTIME_URL",
  )
  : "";
const isExternalRuntimeDev = Boolean(desktopDevURL && externalRuntimeURL);
const desktopTarget = isWindows ? "windows-x64" : (process.arch === "x64" ? "darwin-x64" : "darwin-arm64");
const ownerToken = randomUUID();
const localWorkspaceCandidates = new Map();
const internalServiceToken = randomBytes(32).toString("base64url");
const clientInstanceId = `ci_${randomBytes(24).toString("base64url")}`;
// The in-place installer reads user data in its existing location, but
// executes only the manager and update helpers bundled in the running app.
const binaryPathOverrides = unsignedTestProfile ? {} : process.env;
const runtimeResourcesRoot = binaryPathOverrides.LAZYMIND_DESKTOP_RESOURCES_ROOT ||
  (isPackaged
    ? path.join(process.resourcesPath, "runtime")
    : path.resolve(__dirname, "..", "..", "build", desktopTarget, "runtime"));
if (hasInstalledStorage && path.resolve(runtimeResourcesRoot).toLowerCase() !== path.resolve(process.resourcesPath, "runtime").toLowerCase()) {
  throw new Error("LazyMind resources location conflicts with the installed storage layout");
}
const cloudConfiguration = loadDesktopCloudConfiguration({
  isPackaged,
  runtimeResourcesRoot,
  environment: process.env,
});
const cloudBaseURL = cloudConfiguration.baseURL;
const cloudRegisterLocale = String(process.env.LAZYMIND_CLOUD_REGISTER_LOCALE || "zh-CN").trim();
const repoRoot = binaryPathOverrides.LAZYMIND_DESKTOP_REPO_ROOT ||
  (isPackaged ? path.join(runtimeResourcesRoot, "app") : path.resolve(__dirname, "..", "..", ".."));
const inheritedRuntimeRoot = process.env.LAZYMIND_DESKTOP_RUNTIME_ROOT || "";
if (hasInstalledStorage && inheritedRuntimeRoot && path.resolve(inheritedRuntimeRoot).toLowerCase() !== path.resolve(windowsDesktopPaths.runtimeRoot).toLowerCase()) {
  throw new Error("LazyMind runtime location conflicts with the installed DataRoot");
}
let explicitRuntimeRoot = hasInstalledStorage ? windowsDesktopPaths.runtimeRoot : inheritedRuntimeRoot;
const sidecarPath = binaryPathOverrides.LAZYMIND_DESKTOP_SIDECAR ||
  path.join(runtimeResourcesRoot, "bin", `local-runtime-manager${isWindows ? ".exe" : ""}`);
try {
  guardDesktopStartup({ isPackaged, sidecarPath, args: sidecarArgs("startup-guard"), env: { ...process.env } });
} catch (error) {
  recordUpdateStartup(() => windowsDesktopPaths?.logsDir || app.getPath("logs"), {
    installedVersion: currentVersion, action: "startup-guard", reason: error.code || "update_startup_blocked",
  });
  dialog.showErrorBox("LazyMind update recovery", "Startup is blocked while an update requires recovery. Open the independent LazyMind update recovery entry to continue.");
  app.exit(1);
  throw error;
}
if (windowsDesktopPaths) {
  for (const dir of [
    windowsDesktopPaths.profileDir,
    windowsDesktopPaths.logsDir,
    windowsDesktopPaths.crashDumpsDir,
  ]) {
    fs.mkdirSync(dir, { recursive: true });
  }
  app.setPath("userData", windowsDesktopPaths.profileDir);
  app.setPath("sessionData", windowsDesktopPaths.profileDir);
  app.setPath("crashDumps", windowsDesktopPaths.crashDumpsDir);
  app.setAppLogsPath(windowsDesktopPaths.logsDir);
  if (hasInstalledStorage) {
    const temporaryDir = path.join(windowsDesktopPaths.runtimeRoot, "tmp");
    fs.mkdirSync(temporaryDir, { recursive: true });
    app.setPath("temp", temporaryDir);
    for (const name of ["TEMP", "TMP", "TMPDIR"]) process.env[name] = temporaryDir;
  }
}
const desktopLogsDir = app.getPath("logs");
const desktopCredentialIdentityPath = path.join(app.getPath("userData"), "credential-device.json");
const localFolderAccessStatePath = path.join(app.getPath("userData"), "local-folder-access.json");
const obsidianConfigPath = path.join(app.getPath("userData"), "obsidian-config.json");
const obsidianDisabledRoot = path.join(app.getPath("userData"), ".obsidian-unconfigured");
const cursorWorkspaceStorageRoot = path.join(
  app.getPath("appData"),
  "Cursor",
  "User",
  "workspaceStorage",
);
const startupLogPath = path.join(desktopLogsDir, "desktop-startup.log");
const editablePptDependencyConfigPath = path.join(
  runtimeResourcesRoot,
  "config",
  "editable-ppt-dependencies.json",
);
const agentConnectorPath = resolveAgentConnectorPath({
  override: binaryPathOverrides.LAZYMIND_DESKTOP_AGENT_CONNECTOR,
  isExternalRuntimeDev,
  repoRoot,
  runtimeResourcesRoot,
  isWindows,
});
const maxStartupLogEntries = 1200;
const maxSidecarFailureBytes = 32 * 1024;
const desktopShutdownTimeout = process.env.LAZYMIND_DESKTOP_SHUTDOWN_TIMEOUT || "20s";
const forceExitDelayMs = 1500;
const rendererReadyTimeoutMs = 120 * 1000;
const runtimeOwnershipHandoffTimeoutMs = 30 * 1000;
const agentHostRestartMaxDelayMs = 30 * 1000;
const agentHostStableAfterMs = 60 * 1000;
const agentConnectorActionTimeoutMs = 15 * 1000;
const agentConnectorStatusTimeoutMs = 30 * 1000;
const agentConnectorDisconnectTimeoutMs = 60 * 1000;
const agentConnectorInstallTimeoutMs = 660 * 1000;
const agentConnectorWorkBuddyInstallTimeoutMs = 120 * 1000;
const agentConnectorCodexInstallTimeoutMs = 120 * 1000;
const agentConnectorBindingTimeoutMs = 30 * 1000;
const agentConnectorLoginTimeoutMs = 2 * 60 * 1000;
const macInstallationWarmupMarker = macWarmupMarkerPath(app.getPath("userData"));
const startupMetricsHistoryPath = path.join(desktopLogsDir, "startup-metrics.jsonl");
const startupMetricsRecorder = createStartupMetricsRecorder({
  metadata: {
    launchId: randomUUID(),
    launchKind: isInstallerWarmup
      ? "installer-warmup"
      : (
        isMac && isPackaged && !macWarmupCompleted(macInstallationWarmupMarker, app.getVersion())
          ? "first-launch"
          : "normal"
      ),
    appVersion: app.getVersion(),
    platform: process.platform,
    arch: process.arch,
    packaged: isPackaged,
  },
});

let mainWindow;
let startupWindow;
let windowCreationPromise;
let frontendOpeningAllowed = false;
let tray;
let rendererReadyWait;
let runtimeProcess;
let runtimeRestartPromise;
let checkingComponentRefresh = false;
let componentRefreshLease;
let runtimeStopping = false;
let agentHostProcess;
let agentHostRestartTimer;
let agentHostStableTimer;
let agentHostRestartAttempts = 0;
const agentLogins = new Map();
let runtimeProcessExit = null;
let sidecarStderrTail = "";
let sidecarStructuredFailure = "";
let sidecarEventBuffer = "";
let homeReadyStatus = null;
let homeReadyWaiters = [];
let agentHostFrontendPort;
let guardProcess;
let guardPID = 0;
let guardReadyPromise;
let guardWatchTimer;
let currentStatus = null;
let cloudOAuthCallbackRelay = null;
let ownerReleaseRetries = 0;
let isQuitting = false;
let allowWindowClose = false;
let desktopUpdateAdmission = true;
let desktopUpdateWork = 0;
let runtimeResetCount = 0;
const browserRecorders = new Set();
function assertDesktopUpdateAdmission() {
  if (!desktopUpdateAdmission) throw Object.assign(new Error("update_preparing"), { code: "update_preparing" });
}
function handleDesktopWork(channel, handler) {
  ipcMain.handle(channel, async (...args) => {
    assertDesktopUpdateAdmission(); desktopUpdateWork++;
    try { return await handler(...args); } finally { desktopUpdateWork--; }
  });
}
function stopDesktopUpdateChild(child, requestStop = process => process.kill()) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return Promise.resolve();
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => { child.removeListener("close", onClose); reject(Object.assign(new Error("runtime_stop_failed"), { code: "runtime_stop_failed" })); }, 10_000);
    const onClose = () => { clearTimeout(timeout); resolve(); };
    child.once("close", onClose);
    requestStop(child);
  });
}
let windowHiddenByUser = false;
let startupLogEntries = [];
let startupLogWriteFailed = false;
let lastStartupError = null;
let loggedPortResolutions = new Set();
let startupState = {
  status: "starting",
  phase: "Initializing",
  message: "Starting local desktop runtime...",
  progress: null,
  startedAt: new Date().toISOString(),
  updatedAt: new Date().toISOString(),
};

let notificationSessionRevision = 0;
let sessionWrites = Promise.resolve();
let notificationRenewalCandidate;
const notificationSession = createNotificationSession();
async function readNotificationRuntime() {
  const status = await readStatus({ timeout: 10000 });
  return {
    ready: desktopNotificationRuntimeReady(status, isExternalRuntimeDev),
    apiOrigin: desktopNotificationAPIOrigin(status, isExternalRuntimeDev),
    frontendOrigin: notificationFrontendOrigin(),
    instanceId: desktopNotificationInstanceID(status, isExternalRuntimeDev),
  };
}

const readResidentNotificationRuntime = createNotificationRuntimeReader({
  readRuntime: readNotificationRuntime,
  getMonitor: () => runtimeStopping || isQuitting ? null : runtimeProcess,
  getRuntimeRoot: currentRuntimeRoot,
});

const desktopNotifications = createDesktopNotifications({
  Notification,
  onSessionChange: () => desktopUpdater.eligibilityChanged(),
  statePath: path.join(app.getPath("userData"), "native-notifications.json"),
  icon: windowsDesktopIconPath(),
  renewSession: (session, userID, stillCurrent) => {
    // The renderer owns foreground refresh. Background mode destroys it, so
    // only the main process rotates credentials until window creation resumes.
    if (!windowHiddenByUser || mainWindow || isQuitting || !stillCurrent()) return null;
    const revision = notificationSessionRevision;
    return (sessionWrites = sessionWrites.catch(() => {}).then(async () => {
      if (!windowHiddenByUser || mainWindow || isQuitting || !stillCurrent()
        || revision !== notificationSessionRevision) return null;
      const result = await runConnectorJSON(["internal", "session", "renew"], 15000,
        { ...session, user_id: userID,
          pending_session: notificationRenewalCandidate?.accessToken === session.access_token
            ? notificationRenewalCandidate.session : undefined });
      if (isQuitting || !stillCurrent() || revision !== notificationSessionRevision) return null;
      if (!result?.ok) {
        notificationRenewalCandidate = result?.pending_session
          ? { accessToken: session.access_token, session: result.pending_session } : undefined;
        const code = result?.code === "DESKTOP_SESSION_AUTHENTICATION_REQUIRED"
          ? result.code : "DESKTOP_SESSION_RENEWAL_UNAVAILABLE";
        throw Object.assign(new Error(code), { code });
      }
      notificationRenewalCandidate = undefined;
      if (!notificationSession.rotated(session, result.session)) return null;
      return result.session;
    }));
  },
  isTargetVisible: (target) => {
    if (!mainWindow || mainWindow.isDestroyed() || !mainWindow.isFocused()) return false;
    try {
      const url = new URL(mainWindow.webContents.getURL());
      return url.origin === notificationFrontendOrigin()
        && url.pathname.endsWith(`/lib/knowledge/detail/${encodeURIComponent(target.dataset_id)}`)
        && url.searchParams.get("expansion_id") === target.expansion_id;
    } catch { return false; }
  },
  getRuntime: async () => {
    if (isQuitting || runtimeStopping || isInstallerWarmup || !app.isReady()) return null;
    const runtime = await (isExternalRuntimeDev ? readNotificationRuntime() : readResidentNotificationRuntime());
    return isQuitting || runtimeStopping ? null : runtime;
  },
  openPath: async (url, stillCurrent) => {
    await showActiveWindow();
    if (!stillCurrent() || isQuitting || !mainWindow || mainWindow.isDestroyed()
      || new URL(url).origin !== notificationFrontendOrigin()) return;
    const window = mainWindow;
    await window.loadURL(url);
    if (stillCurrent() && !window.isDestroyed()) {
      window.show();
      window.focus();
    }
  },
  report: (code) => appendStartupLog("desktop", code),
});

// Renderer navigation and session IPC must agree on the exact origin;
// localhost and 127.0.0.1 are different origins even on the same port.
function desktopFrontendOrigin(frontendPort) {
  const port = Number(frontendPort);
  return Number.isInteger(port) && port > 0 && port <= 65535 ? `http://localhost:${port}` : "";
}

function notificationFrontendOrigin() {
  if (isExternalRuntimeDev) {
    return new URL(desktopDevURL).origin;
  }
  return desktopFrontendOrigin(currentStatus?.config?.frontendPort);
}

function loadEditablePptDependencyConfig() {
  try {
    const config = JSON.parse(fs.readFileSync(editablePptDependencyConfigPath, "utf8"));
    return {
      windowsX64: config?.windowsX64 || {},
      darwinArm64: config?.darwinArm64 || {},
    };
  } catch (error) {
    if (error?.code !== "ENOENT") {
      appendStartupLog("desktop", `editable PPT dependency config unavailable: ${error.message}`);
    }
    return { windowsX64: {}, darwinArm64: {} };
  }
}

const editablePptDependencyConfig = loadEditablePptDependencyConfig();

function readWindowsDesktopCredentialIdentity() {
  const raw = fs.readFileSync(desktopCredentialIdentityPath, "utf8");
  let identity;
  try {
    identity = JSON.parse(raw);
  } catch {
    throw new Error("Invalid Desktop credential identity");
  }
  const secret = typeof identity?.deviceSecret === "string" ? identity.deviceSecret.replace(/[\r\n]/g, "") : "";
  if (identity?.version !== 1 || typeof identity.deviceId !== "string" || !identity.deviceId.trim() ||
      !/^[A-Za-z0-9_-]{43}=?$/.test(secret) || Buffer.from(secret, "base64url").length !== 32) {
    throw new Error("Invalid Desktop credential identity");
  }
  return identity;
}

function loadWindowsDesktopCredentialIdentity() {
  try {
    return readWindowsDesktopCredentialIdentity();
  } catch (error) {
    if (error?.code !== "ENOENT") {
      throw new Error(`Failed to read Desktop credential identity: ${error.message}`);
    }
  }
  const args = ["internal", "ensure-credential-identity", "--profile", "desktop", "--repo-root", repoRoot, "--resources-root", runtimeResourcesRoot];
  if (explicitRuntimeRoot) args.push("--runtime-root", explicitRuntimeRoot);
  try {
    execFileSync(sidecarPath, args, {
      env: { ...sidecarBaseEnv(), LAZYMIND_DESKTOP_DATA_ROOT: windowsDesktopPaths.runtimeRoot },
      windowsHide: true,
      stdio: ["ignore", "ignore", "pipe"],
      timeout: 15000,
    });
    return readWindowsDesktopCredentialIdentity();
  } catch (error) {
    throw new Error(`Desktop credential identity cannot be initialized: ${String(error.stderr || error.message || "repair the existing data before starting").trim()}`);
  }
}

function loadOrCreateDesktopCredentialIdentity() {
  if (isWindows && !isExternalRuntimeDev) {
    return loadWindowsDesktopCredentialIdentity();
  }
  fs.mkdirSync(path.dirname(desktopCredentialIdentityPath), { recursive: true });
  try {
    const parsed = JSON.parse(fs.readFileSync(desktopCredentialIdentityPath, "utf8"));
    if (parsed?.version === 1 && parsed?.deviceId && parsed?.deviceSecret) {
      return parsed;
    }
  } catch (error) {
    if (error?.code !== "ENOENT") {
      throw new Error(`Failed to read desktop credential identity: ${error.message}`);
    }
  }
  const identity = {
    version: 1,
    deviceId: randomUUID(),
    deviceSecret: randomBytes(32).toString("base64url"),
  };
  fs.writeFileSync(desktopCredentialIdentityPath, `${JSON.stringify(identity)}\n`, { mode: 0o600, flag: "wx" });
  return identity;
}

function deriveDesktopCredentialKey(identity, purpose) {
  return createHmac("sha256", Buffer.from(identity.deviceSecret, "base64url"))
    .update(`lazymind/desktop/${identity.deviceId}/${purpose}/v1`)
    .digest("base64url");
}

const desktopCredentialIdentity = loadOrCreateDesktopCredentialIdentity();

function sidecarArgs(command, extra = []) {
  const args = [
    command,
    "--profile", "desktop",
    "--repo-root", repoRoot,
    "--resources-root", runtimeResourcesRoot,
    "--owner-token", ownerToken,
  ];
  if (explicitRuntimeRoot) {
    args.push("--runtime-root", explicitRuntimeRoot);
  }
  return [...args, ...extra];
}

function sidecarEnv() {
  const localFolderAccess = loadAccessState(localFolderAccessStatePath);
  const obsidianConfig = loadObsidianConfig(obsidianConfigPath);
  const env = {
    ...sidecarBaseEnv(),
    LAZYMIND_RUNTIME_PROFILE: "desktop",
    LAZYMIND_RUNTIME_OWNER_TOKEN: ownerToken,
    LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN: internalServiceToken,
    LAZYMIND_CLIENT_INSTANCE_ID: clientInstanceId,
    LAZYMIND_CLOUD_BASE_URL: cloudBaseURL,
    LAZYMIND_DESKTOP_APP_VERSION: app.getVersion(),
    LAZYMIND_DESKTOP_OWNER_PID: isExternalRuntimeDev ? "" : String(process.pid),
    LAZYMIND_DESKTOP_OWNER_ORIGIN: isExternalRuntimeDev ? "" : desktopFrontendOrigin(agentHostFrontendPort),
    LAZYMIND_RUNTIME_RESOURCES_ROOT: runtimeResourcesRoot,
    LAZYMIND_LOCAL_NETWORK_PROFILE: "localhost",
    LAZYMIND_LOCAL_PORTS_PINNED: "false",
    LAZYMIND_LOCAL_PROXY_ADDRESS: "127.0.0.1",
    LAZYMIND_LOCAL_AUTO_LOGIN_ALLOW_LAN: "false",
    LAZYMIND_OPENAPI_ARTIFACT_EXPORT_ENABLED: "false",
    LAZYMIND_NODE_EXECUTABLE: process.execPath,
    LAZYMIND_NODE_RUN_AS_NODE: "true",
    VITE_LAZYMIND_MODE: "desktop",
    PYTHONDONTWRITEBYTECODE: "1",
    LAZYMIND_FILE_WATCHER_EXTRA_ALLOWED_ROOTS_JSON: JSON.stringify(localFolderAccess.allowedRoots),
  };
  delete env.LAZYMIND_CONNECTOR_CONFIG;
  Object.assign(
    env,
    buildObsidianRuntimeEnv(obsidianConfig.root, obsidianDisabledRoot),
  );
  env.LAZYMIND_MODEL_PROVIDER_SECRET_KEY ||= deriveDesktopCredentialKey(desktopCredentialIdentity, "model-provider");
  env.LAZYMIND_MCP_SECRET_KEY ||= deriveDesktopCredentialKey(desktopCredentialIdentity, "mcp");
  env.LAZYMIND_EDITABLE_PPT_WINDOWS_X64_URL ||= editablePptDependencyConfig.windowsX64.url || "";
  env.LAZYMIND_EDITABLE_PPT_WINDOWS_X64_SHA256 ||= editablePptDependencyConfig.windowsX64.sha256 || "";
  env.LAZYMIND_EDITABLE_PPT_DARWIN_ARM64_URL ||= editablePptDependencyConfig.darwinArm64.url || "";
  env.LAZYMIND_EDITABLE_PPT_DARWIN_ARM64_SHA256 ||= editablePptDependencyConfig.darwinArm64.sha256 || "";
  return env;
}

function sidecarBaseEnv() {
  const env = { ...process.env };
  if (explicitRuntimeRoot) {
    env.LAZYMIND_RUNTIME_ROOT = explicitRuntimeRoot;
  } else {
    delete env.LAZYMIND_RUNTIME_ROOT;
  }
  return env;
}

function sidecarShutdownEnv() {
  return {
    ...sidecarEnv(),
    LAZYMIND_LOCAL_DOWN_TIMEOUT: desktopShutdownTimeout,
  };
}

function installerWarmupTimeoutSeconds(argv = process.argv) {
  const index = argv.indexOf("--timeout-seconds");
  if (index < 0 || index + 1 >= argv.length) {
    return 1800;
  }
  const value = Number.parseInt(argv[index + 1], 10);
  return Number.isFinite(value) && value > 0 ? value : 1800;
}

function currentRuntimeRoot() {
  return currentStatus?.runtimeRoot || explicitRuntimeRoot || "";
}

function currentDataDir() {
  return currentStatus?.dataDir || (currentRuntimeRoot() ? path.join(currentRuntimeRoot(), "data") : "");
}

function currentRuntimeLogsDir() {
  return currentStatus?.logsDir || "";
}

function ensureDesktopLogDirs() {
  fs.mkdirSync(desktopLogsDir, { recursive: true });
}

function finishStartupMetrics(outcome, failureCode) {
  const metrics = startupMetricsRecorder.finish(outcome, failureCode);
  if (!metrics) {
    return;
  }
  if (committedStartupTransaction) {
    metrics.updateTransactionId = committedStartupTransaction;
    metrics.appPid = process.pid;
  }
  try {
    writeStartupMetrics(startupMetricsHistoryPath, metrics);
  } catch (error) {
    console.error("Failed to write LazyMind startup metrics:", error);
  }
}

function resetStartupLogsForRun() {
  startupLogEntries = [];
  startupLogWriteFailed = false;
  lastStartupError = null;
  loggedPortResolutions = new Set();
  try {
    ensureDesktopLogDirs();
    fs.writeFileSync(startupLogPath, "");
  } catch (error) {
    startupLogWriteFailed = true;
    console.error("Failed to reset LazyMind startup log:", error);
  }
}

function serializeError(error) {
  if (!error) {
    return "";
  }
  if (error.stack) {
    return String(error.stack);
  }
  if (error.message) {
    return String(error.message);
  }
  return String(error);
}

function trimLogLine(line) {
  return String(line || "").replace(/\s+$/, "");
}

function appendStartupLog(source, line) {
  const text = trimLogLine(line);
  if (!text) {
    return;
  }
  const entry = {
    ts: new Date().toISOString(),
    source,
    text,
  };
  startupLogEntries.push(entry);
  if (startupLogEntries.length > maxStartupLogEntries) {
    startupLogEntries = startupLogEntries.slice(-maxStartupLogEntries);
  }
  if (!startupLogWriteFailed) {
    try {
      ensureDesktopLogDirs();
      fs.appendFileSync(startupLogPath, `[${entry.ts}] [${source}] ${text}\n`);
    } catch (error) {
      startupLogWriteFailed = true;
      console.error("Failed to write LazyMind startup log:", error);
    }
  }
  broadcastStartupDiagnostics({ append: entry });
}

function appendStartupChunk(source, chunk) {
  String(chunk).split(/\r?\n/).forEach((line) => appendStartupLog(source, line));
}

function publishHomeReady(frontendPort) {
  if (homeReadyStatus || !Number.isInteger(frontendPort) || frontendPort <= 0) {
    return;
  }
  homeReadyStatus = { config: { frontendPort } };
  startupMetricsRecorder.mark("homeReadySignal");
  const waiters = homeReadyWaiters;
  homeReadyWaiters = [];
  waiters.forEach((resolve) => resolve(homeReadyStatus));
}

function waitForHomeReadySignal() {
  if (homeReadyStatus) {
    return Promise.resolve(homeReadyStatus);
  }
  return new Promise((resolve) => homeReadyWaiters.push(resolve));
}

function captureSidecarChunk(source, chunk, { warmup = false } = {}) {
  const text = String(chunk);
  if (!warmup) appendStartupChunk(source, text);
  if (source === "sidecar.stderr") {
    sidecarStderrTail = `${sidecarStderrTail}${text}`.slice(-maxSidecarFailureBytes);
  }
  if (source !== "sidecar.stdout") {
    return;
  }
  const eventText = `${sidecarEventBuffer}${text}`;
  const lines = eventText.split(/\r?\n/);
  sidecarEventBuffer = lines.pop() || "";
  for (const line of lines) {
    const marker = "[startup-event] ";
    const markerIndex = line.indexOf(marker);
    if (markerIndex < 0) {
      continue;
    }
    try {
      const event = JSON.parse(line.slice(markerIndex + marker.length));
      if (warmup && event?.phase !== "python-cluster") continue;
      if (event?.event === "capability.ready" && event?.capability === "home") {
        publishHomeReady(Number(event.frontendPort));
      }
      if (event?.event === "phase.progress" && event?.phase === "python-payload") {
        const progress = {
          stage: String(event.stage || "extracting"),
          completedFiles: Number(event.completedFiles || 0),
          totalFiles: Number(event.totalFiles || 0),
          completedBytes: Number(event.completedBytes || 0),
          totalBytes: Number(event.totalBytes || 0),
          completedRoots: Number(event.completedRoots || 0),
          totalRoots: Number(event.totalRoots || 0),
          retryAttempt: Number(event.retryAttempt || 0),
          retryElapsedMs: Number(event.retryElapsedMs || 0),
        };
        const waiting = progress.stage === "waiting";
        const finalizing = progress.stage === "installing";
        const opening = progress.stage === "opening";
        updateStartupState({
          status: "starting",
          phase: waiting
            ? "Waiting for Windows"
            : (finalizing
              ? "Finalizing Python"
              : (opening ? "Reading Python archive" : "Preparing Python")),
          message: waiting
            ? "Python files are ready. Waiting for Windows to release them..."
            : (finalizing
              ? "Installing the bundled Python runtime..."
              : (opening
                ? "Reading the bundled Python archive..."
                : "Preparing the bundled Python runtime for first use...")),
          progress,
        });
      }
      if (["phase.completed", "phase.failed"].includes(event?.event) && event?.phase === "python-payload") {
        updateStartupState({ progress: null });
      }
      if (event?.phase === "history-injection-payload" && event?.event === "phase.started") {
        updateStartupState({
          status: "starting",
          phase: "Preparing sample conversations",
          message: "Downloading if needed, verifying and unpacking sample conversations...",
          progress: null,
        });
      }
      if (event?.phase === "history-injection-payload" && event?.event === "phase.skipped") {
        updateStartupState({
          status: "starting",
          phase: "Starting local services",
          message: "Sample conversations are unavailable. They will be retried on the next launch.",
          progress: null,
        });
      }
      if (event?.phase === "history-injection-payload" && event?.event === "phase.completed") {
        updateStartupState({
          status: "starting",
          phase: "Sample conversations ready",
          message: "Starting the local services and importing sample conversations...",
          progress: null,
        });
      }
      if (event?.phase === "python-cluster" && event?.event === "phase.started") {
        const isChinese = app.getLocale().toLowerCase().startsWith("zh");
        updateStartupState({
          status: "starting",
          phase: isChinese ? "准备技能聚类" : "Preparing skill clustering",
          message: isChinese
            ? "正在下载并校验技能聚类组件…"
            : "Downloading and verifying the skill clustering component...",
          progress: null,
        });
      }
      if (event?.phase === "python-cluster" && ["phase.completed", "phase.skipped"].includes(event.event)) {
        const isChinese = app.getLocale().toLowerCase().startsWith("zh");
        updateStartupState({
          status: "starting",
          phase: isChinese ? "启动本地服务" : "Starting local services",
          message: isChinese ? "正在启动本地服务…" : "Starting the local services...",
          progress: null,
        });
      }
      if (["phase.failed", "startup.failed"].includes(event?.event) && event?.error) {
        sidecarStructuredFailure = String(event.error);
      }
    } catch {
      // Keep the raw line in desktop-startup.log; stderr remains the fallback.
    }
  }
}

function sidecarFailureDetail() {
  return sidecarStructuredFailure.trim() || sidecarStderrTail.trim();
}

function updateStartupState(patch) {
  startupState = {
    ...startupState,
    ...patch,
    updatedAt: new Date().toISOString(),
  };
  broadcastStartupDiagnostics();
}

function setStartupFailure(error, message = "Desktop runtime failed to start") {
  const detail = serializeError(error);
  lastStartupError = detail || message;
  appendStartupLog("error", lastStartupError);
  updateStartupState({
    status: "failed",
    phase: "Failed",
    message,
    progress: null,
    error: lastStartupError,
  });
  finishStartupMetrics("failed", "runtime-startup");
}

function startupDiagnosticsSnapshot() {
  return {
    startup: startupState,
    logs: startupLogEntries,
    paths: {
      sidecarPath,
      resourcesRoot: runtimeResourcesRoot,
      repoRoot,
      runtimeRoot: currentRuntimeRoot(),
      dataDir: currentDataDir(),
      logsDir: currentRuntimeLogsDir(),
      desktopLogsDir,
      startupLogPath,
      startupMetricsHistoryPath,
    },
    status: currentStatus,
    metrics: startupMetricsRecorder.snapshot(),
    runtimeProcess: runtimeProcess
      ? { pid: runtimeProcess.pid, exited: false }
      : { pid: null, exited: Boolean(runtimeProcessExit), exit: runtimeProcessExit },
    lastStartupError,
  };
}

function broadcastStartupDiagnostics(extra = {}) {
  if (!startupWindow || startupWindow.isDestroyed()) {
    return;
  }
  startupWindow.webContents.send("lazymind:startupDiagnosticsUpdate", {
    ...startupDiagnosticsSnapshot(),
    ...extra,
  });
}

function watchWindowsUpdatePythonProgress() {
  const logPath = path.join(path.dirname(desktopLogsDir), "update-bootstrap.log");
  const startedAt = Date.now();
  let previousSize = 0;
  let reading = false;
  let stopped = false;
  const timer = setInterval(async () => {
    if (stopped || reading) return;
    reading = true;
    let file;
    try {
      // The detached runtime keeps writing its own log even if this waiter exits.
      file = await fs.promises.open(logPath, "r");
      const { size } = await file.stat();
      if (!size || size === previousSize) return;
      const buffer = Buffer.alloc(Math.min(size, 16 * 1024));
      const { bytesRead } = await file.read(buffer, 0, buffer.length, size - buffer.length);
      previousSize = size;
      const lines = buffer.toString("utf8", 0, bytesRead).split(/\r?\n/);
      lines.pop(); // A write in progress will be visible on the next read.
      const marker = "[startup-event] ";
      for (const line of lines.reverse()) {
        if (!line.startsWith(marker)) continue;
        const event = JSON.parse(line.slice(marker.length));
        if (event.phase !== "python-payload" || !(Date.parse(event.timestamp) >= startedAt)) continue;
        if (!stopped) captureSidecarChunk("sidecar.stdout", `${line}\n`);
        break;
      }
    } catch {
      // Progress is optional while the runtime creates or rotates its log.
    } finally {
      if (file) await file.close().catch(() => {});
      reading = false;
    }
  }, 1000);
  timer.unref();
  return () => { stopped = true; clearInterval(timer); };
}

function runSidecar(command, extra = [], options = {}) {
  return new Promise((resolve, reject) => {
    let deadline;
    let timedOut = false;
    const stopProgress = isWindows && command === "update-bootstrap" && extra[0] === "--action"
      && (extra[1] === "activate" || extra[1] === "up")
      ? watchWindowsUpdatePythonProgress() : undefined;
    const child = execFile(sidecarPath, sidecarArgs(command, extra), {
      env: options.env || sidecarEnv(),
      timeout: options.timeoutCode ? undefined : options.timeout,
      windowsHide: isWindows,
    }, (error, stdout, stderr) => {
      clearTimeout(deadline);
      stopProgress?.();
      if (error) {
        if (timedOut) error.code = options.timeoutCode;
        error.message = `${error.message}\n${stdout || ""}\n${stderr || ""}`;
        reject(error);
        return;
      }
      resolve(stdout);
    });
    if (options.timeoutCode && options.timeout > 0) {
      deadline = setTimeout(() => { timedOut = child.kill(); }, options.timeout);
      deadline.unref();
    }
    options.onSpawn?.(child);
    if (options.onStdout) child.stdout?.on("data", options.onStdout);
  });
}

function runAgentConnector(agent, action, refreshInstallations = false) {
  const allowedActions = {
    all: new Set(["status"]),
    codex: new Set(["connect", "status", "disconnect", "login"]),
    cursor: new Set(["connect", "status", "disconnect", "login"]),
    workbuddy: new Set(["connect", "status", "disconnect", "login"]),
    raccoon: new Set(["connect", "status", "disconnect"]),
    traework: new Set(["connect", "status", "disconnect"]),
    "deepseek-harness": new Set(["connect", "status", "disconnect"]),
  };
  if (!allowedActions[agent]?.has(action)) {
    return Promise.reject(new Error(`Unsupported external Agent action: ${agent}/${action}`));
  }
  if (action === "login") {
    return startAgentLogin(agent);
  }
  const installWorkflow = ["deepseek-harness", "workbuddy", "codex"].includes(agent) && action === "connect";
  const run = () => runConnectorJSON(
    ["internal", "agent", agent, action, ...(action === "status" && refreshInstallations === true ? ["--refresh-installations"] : [])],
    installWorkflow ? (agent === "workbuddy" ? agentConnectorWorkBuddyInstallTimeoutMs
      : agent === "codex" ? agentConnectorCodexInstallTimeoutMs : agentConnectorInstallTimeoutMs)
      : agent === "deepseek-harness" && action === "disconnect" ? agentConnectorDisconnectTimeoutMs
      : action === "status" ? agentConnectorStatusTimeoutMs : agentConnectorActionTimeoutMs,
    undefined,
    { hardTimeout: action === "status" },
  );
  if (installWorkflow) {
    startAgentHost();
    return run().then(result => {
      if (agent === "codex") agentRecovery.start();
      return result;
    });
  }
  if (agent === "codex" && action === "disconnect") {
    return agentRecovery.stop().then(run).then(result => withAgentLoginStatus(agent, result));
  }
  return run().then((result) => withAgentLoginStatus(agent, result));
}

function startAgentLogin(agent) {
  assertDesktopUpdateAdmission();
  desktopUpdateWork++;
  let released = false;
  const release = () => { if (!released) { released = true; desktopUpdateWork--; } };
  clearAgentLogin(agent);
  const login = { status: { state: "running" }, child: null, timer: null };
  agentLogins.set(agent, login);
  const finish = (state, message = "") => {
    if (agentLogins.get(agent) !== login || login.status.state !== "running") return;
    clearTimeout(login.timer);
    login.status = { state, ...(message ? { message: String(message).trim().slice(-8192) } : {}) };
    if (!isQuitting) restartAgentHost();
  };
  let stdout = "";
  let stderr = "";
  try {
    const child = spawn(agentConnectorPath, ["internal", "agent", agent, "login"], {
      env: sidecarEnv(),
      stdio: ["ignore", "pipe", "pipe"],
      detached: false,
      windowsHide: isWindows,
    });
    login.child = child;
    login.timer = setTimeout(() => {
      finish("failed", "Login timed out. Try signing in again.");
      stopAgentLoginProcess(child, agent);
    }, agentConnectorLoginTimeoutMs);
    child.stdout?.on("data", (chunk) => { stdout = (stdout + chunk).slice(-65536); });
    child.stderr?.on("data", (chunk) => { stderr = (stderr + chunk).slice(-8192); });
    child.once("error", (error) => finish("failed", error.message));
    child.once("close", (code, signal) => {
      release();
      if (signal) {
        finish("cancelled", "Login was cancelled.");
        return;
      }
      if (code !== 0) {
        finish("failed", stderr.trim() || `Login exited with code ${code ?? "unknown"}.`);
        return;
      }
      try {
        const status = JSON.parse(stdout);
        if (!["requirements_missing", "ready", "action_required", "enabled", "conflict", "error"].includes(status?.state)) {
          throw new Error("Invalid login status");
        }
        if (status.state === "error") {
          finish("failed", status.message || stderr.trim() || "Login failed.");
        } else {
          finish("succeeded");
        }
      } catch {
        finish("failed", stderr.trim() || "The connector returned an invalid login result.");
      }
    });
  } catch (error) {
    release();
    finish("failed", error.message);
  }
  return runAgentConnector(agent, "status");
}

function withAgentLoginStatus(agent, result) {
  if (agent === "all") {
    return {
      ...result,
      agents: Object.fromEntries(Object.entries(result.agents || {}).map(([name, status]) =>
        [name, withAgentLoginStatus(name, status)])),
    };
  }
  const login = agentLogins.get(agent)?.status;
  return login ? { ...result, login: { ...login } } : result;
}

function clearAgentLogin(agent) {
  const login = agentLogins.get(agent);
  agentLogins.delete(agent);
  if (!login) return;
  clearTimeout(login.timer);
  if (login.status.state === "running") stopAgentLoginProcess(login.child, agent);
}

function stopAgentLoginProcess(child, agent) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  // WorkBuddy login opens the native desktop. Cancel only our waiter so its
  // window and user sessions survive timeout/cancellation.
  if (agent === "workbuddy") {
    child.kill();
    return;
  }
  if (isWindows && Number.isInteger(child.pid) && child.pid > 0) {
    execFile("taskkill", ["/PID", String(child.pid), "/T", "/F"], {
      windowsHide: true,
      timeout: 5000,
    }, (error) => {
      if (error) child.kill();
    });
  } else {
    child.kill();
  }
}

async function runExecutorConnector(provider, action) {
  const allowedActions = {
    all: new Set(["status"]),
    codex: new Set(["status", "enable", "disable"]),
    cursor: new Set(["status", "enable", "disable"]),
    workbuddy: new Set(["status", "enable", "disable"]),
    "deepseek-harness": new Set(["status", "enable", "disable"]),
  };
  if (!allowedActions[provider]?.has(action)) {
    throw new Error(`Unsupported external executor action: ${provider}/${action}`);
  }
  const result = await runConnectorJSON(
    ["internal", "executor", provider, action],
    agentConnectorActionTimeoutMs,
  );
  if (action !== "status" && provider !== "deepseek-harness") {
    restartAgentHost();
  }
  return result;
}

const agentBindingTargets = new Set([
  "codex-cli", "codex-desktop", "cursor-cli", "codebuddy-cli", "cursor-desktop",
  "workbuddy-desktop", "raccoon-desktop", "traework-desktop", "deepseek-harness-cli",
]);
const agentBindingActions = new Set(["status", "set", "clear"]);

async function runAgentBinding(target, action, executablePath = "") {
  if (!agentBindingTargets.has(target) || !agentBindingActions.has(action)) {
    throw new Error(`Unsupported external Agent binding action: ${target}/${action}`);
  }
  const args = ["internal", "binding", target, action];
  if (action === "set") {
    args.push("--path", executablePath);
  }
  const result = await runConnectorJSON(args, agentConnectorBindingTimeoutMs);
  if (action !== "status") {
    const loginAgent = target === "codebuddy-cli" ? "workbuddy" : target.split("-")[0];
    clearAgentLogin(loginAgent);
  }
  if (action !== "status" && target.endsWith("-cli") && target !== "deepseek-harness-cli") {
    restartAgentHost();
  }
  return result;
}

function readAgentBindings() {
  return runConnectorJSON(["internal", "binding", "all", "status"], agentConnectorActionTimeoutMs);
}

function restartAgentHost() {
  agentHostRestartAttempts = 0;
  if (agentHostProcess) {
    agentHostProcess.stdin.end();
  } else {
    startAgentHost();
  }
}

function runConnectorJSON(args, timeout, input, options = {}) {
  return new Promise((resolve, reject) => {
    let closed = false, finish;
    const env = sidecarEnv();
    if (options.useRuntimeRoot && isWindows && !isExternalRuntimeDev) {
      env.LAZYMIND_RUNTIME_ROOT = currentRuntimeRoot() || windowsDesktopPaths.runtimeRoot;
    }
    const child = execFile(agentConnectorPath, args, {
      env,
      // Go can intercept SIGTERM while a synchronous filesystem read is blocked.
      // Abort settles the call independently of the child exit.
      timeout: options.hardTimeout ? undefined : timeout,
      windowsHide: isWindows,
      signal: options.hardTimeout ? AbortSignal.timeout(timeout) : options.signal,
    }, (error, stdout, stderr) => {
      if (options.hardTimeout && error?.code === "ABORT_ERR") {
        child.kill("SIGKILL");
        resolve({ reason: "agent_status_timeout" });
        return;
      }
      finish = () => {
        if (error) {
          error.message = String(stderr || stdout || error.message).trim();
          reject(error);
          return;
        }
        try {
          resolve(JSON.parse(stdout));
        } catch (parseError) {
          reject(new Error(`LazyMind connector returned invalid JSON: ${parseError.message}`));
        }
      };
      if (!options.waitForClose || closed) finish();
    });
    if (options.waitForClose) child.once("close", () => { closed = true; finish?.(); });
    if (input !== undefined) {
      child.stdin?.end(`${JSON.stringify(input)}\n`);
    }
  });
}

const agentRecovery = createAgentRecovery({
  BrowserWindow, ipcMain, screen,
  canStart: () => !runtimeStopping && !isQuitting && desktopUpdateAdmission,
  locale: () => app.getLocale(),
  wait: signal => runConnectorJSON(["internal", "codex-recovery", "wait"], 30000, undefined, { signal, waitForClose: true }),
  dismiss: id => runConnectorJSON(["internal", "codex-recovery", "dismiss", id], 5000, undefined, { waitForClose: true }),
  check: (id, signal) => runConnectorJSON(["internal", "codex-recovery", "status", id], 10000, undefined, { signal, waitForClose: true }),
  finishView: id => runConnectorJSON(["internal", "codex-recovery", "view-complete", id], 5000, undefined, { waitForClose: true }),
  reconnect: async (id, onStage, signal) => {
    assertDesktopUpdateAdmission(); desktopUpdateWork++;
    try { await runRecoveryCommand({ spawn, executable: agentConnectorPath, env: sidecarEnv(), id, onStage, signal }); }
    finally { desktopUpdateWork--; }
  },
  log: message => appendStartupLog("agent-recovery", message),
});
let recoverySessionIdentity;

function scheduleAgentHostRestart() {
  if (runtimeStopping || isQuitting || isInstallerWarmup || agentHostRestartTimer) {
    return;
  }
  const delay = Math.min(1000 * (2 ** Math.min(agentHostRestartAttempts, 5)), agentHostRestartMaxDelayMs);
  agentHostRestartAttempts += 1;
  appendStartupLog("agent-host", `restarting external Agent host in ${delay}ms`);
  agentHostRestartTimer = setTimeout(() => {
    agentHostRestartTimer = undefined;
    startAgentHost();
  }, delay);
  agentHostRestartTimer.unref?.();
}

function startAgentHost(frontendPort = agentHostFrontendPort) {
  agentHostFrontendPort = frontendPort;
  if (runtimeStopping || agentHostProcess || isQuitting || isInstallerWarmup || isExternalRuntimeDev || !fs.existsSync(agentConnectorPath)) {
    return;
  }
  if (!desktopFrontendOrigin(frontendPort)) return;
  clearTimeout(agentHostRestartTimer);
  agentRecovery.start();
  agentHostRestartTimer = undefined;
  const child = spawn(agentConnectorPath, [
    "assistant", "serve", "--desktop", "--owner-pid", String(process.pid),
  ], {
    env: sidecarEnv(),
    stdio: ["pipe", "ignore", "pipe"],
    detached: false,
    windowsHide: isWindows,
  });
  agentHostProcess = child;
  // EOF requests a graceful shutdown. The pipe may already be closed when
  // Desktop is handling the exit of a failed child.
  child.stdin.on("error", () => {});
  clearTimeout(agentHostStableTimer);
  agentHostStableTimer = setTimeout(() => {
    agentHostRestartAttempts = 0;
  }, agentHostStableAfterMs);
  agentHostStableTimer.unref?.();
  child.stderr?.on("data", (chunk) => appendStartupLog("agent-host", chunk));
  child.once("error", (error) => {
    appendStartupLog("agent-host", `could not start external Agent host: ${serializeError(error)}`);
  });
  child.once("close", (code, signal) => {
    appendStartupLog("agent-host", `external Agent host exited with code ${code ?? "null"} signal ${signal ?? "null"}`);
    clearTimeout(agentHostStableTimer);
    agentHostStableTimer = undefined;
    if (agentHostProcess === child) {
      agentHostProcess = undefined;
    }
    scheduleAgentHostRestart();
  });
}

async function runInstallerWarmup() {
  const timeoutSeconds = installerWarmupTimeoutSeconds();
  const maintenanceArgs = ["--maintenance", "installer-warmup"];
  const warmupLogPath = path.join(desktopLogsDir, "installer-warmup.log");
  const log = (message) => {
    fs.mkdirSync(desktopLogsDir, { recursive: true });
    fs.appendFileSync(warmupLogPath, `[${new Date().toISOString()}] ${message}\n`);
  };
  log(`starting installer warmup with timeout ${timeoutSeconds}s`);
  await runInstallerWarmupLifecycle({
    startRuntime: () => runSidecar("up", maintenanceArgs, {
      timeout: timeoutSeconds * 1000,
      onStdout: (chunk) => captureSidecarChunk("sidecar.stdout", chunk, { warmup: true }),
    }),
    readStatus,
    createRenderer: () => new BrowserWindow({
      show: false,
      webPreferences: installerWarmupWebPreferences(),
    }),
    loadRenderer: async (warmupWindow, status) => {
      warmupWindow.webContents.session.webRequest.onBeforeRequest((details, callback) => {
        try {
          const url = new URL(details.url);
          const allowed = url.protocol === "data:" ||
            ((url.protocol === "http:" || url.protocol === "ws:") &&
              (url.hostname === "127.0.0.1" || url.hostname === "localhost"));
          callback({ cancel: !allowed });
        } catch {
          callback({ cancel: true });
        }
      });
      await warmupWindow.loadURL(desktopFrontendOrigin(status.config.frontendPort));
    },
    stopRuntime: () => runSidecar("down", maintenanceArgs, {
      env: { ...sidecarEnv(), LAZYMIND_LOCAL_DOWN_TIMEOUT: "120s" },
      timeout: 130000,
    }),
    disposeRenderer: (warmupWindow) => {
      if (!warmupWindow.isDestroyed()) {
        warmupWindow.webContents.session.webRequest.onBeforeRequest(null);
        warmupWindow.destroy();
      }
    },
    log,
    formatError: serializeError,
  });
}

async function createInstallationWarmupWindow() {
  const isChinese = app.getLocale().toLowerCase().startsWith("zh");
  updateStartupState({
    status: "starting",
    phase: isChinese ? "首次启动准备" : "First-launch preparation",
    message: isChinese
      ? "正在准备本地运行环境，完成后将自动打开 LazyMind…"
      : "Preparing the local runtime. LazyMind will open automatically when it is ready…",
    error: null,
  });
  appendStartupLog("desktop", "showing first-launch preparation window");
  return openStartupProgressWindow();
}

async function openStartupProgressWindow() {
  const window = new BrowserWindow(browserWindowOptions(true));
  startupWindow = window;
  window.once("closed", () => {
    if (startupWindow === window) {
      startupWindow = undefined;
    }
  });
  attachManagedClose(window);
  try {
    await window.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(loadingHTML())}`);
  } catch (error) {
    disposeInstallationWarmupWindow(window);
    throw error;
  }
  broadcastStartupDiagnostics();
  return window;
}

function disposeInstallationWarmupWindow(window) {
  if (window && !window.isDestroyed()) {
    window.destroy();
  }
  if (startupWindow === window) {
    startupWindow = undefined;
  }
}

async function runMacInstallationWarmupIfNeeded() {
  const version = app.getVersion();
  if (!isMac || !isPackaged) {
    return;
  }
  await startGuard();
  // Installer warmup would stop the runtime already verified by update startup.
  if (runtimePrestarted || macWarmupCompleted(macInstallationWarmupMarker, version)) {
    return;
  }
  startupMetricsRecorder.mark("macWarmupStarted");
  const warmupWindow = await createInstallationWarmupWindow();
  try {
    await runInstallerWarmup();
    markMacWarmupCompleted(macInstallationWarmupMarker, version);
    startupMetricsRecorder.mark("macWarmupCompleted");
  } finally {
    disposeInstallationWarmupWindow(warmupWindow);
  }
}

function startGuard() {
  if (guardPID) {
    return;
  }
  if (guardProcess) {
    return guardReadyPromise;
  }
  if (!fs.existsSync(sidecarPath)) {
    throw new Error("Desktop runtime guard executable is missing");
  }
  ensureDesktopLogDirs();
  const shutdownLog = path.join(desktopLogsDir, "desktop-shutdown.log");
  let errFd = "ignore";
  try {
    errFd = fs.openSync(shutdownLog, "a");
    fs.appendFileSync(
      shutdownLog,
      `[${new Date().toISOString()}] [desktop] guard started for owner pid ${process.pid}; timeout=${desktopShutdownTimeout}\n`,
    );
  } catch (error) {
    if (typeof errFd === "number") {
      fs.closeSync(errFd);
    }
    appendStartupLog("error", `failed to open desktop runtime guard log: ${serializeError(error)}`);
    errFd = "ignore";
  }
  if (isWindows) {
    if (typeof errFd === "number") {
      fs.closeSync(errFd);
    }
    startWindowsGuard();
    return;
  }
  try {
    guardProcess = spawn(sidecarPath, sidecarArgs("guard", ["--owner-pid", String(process.pid)]), {
      env: sidecarShutdownEnv(),
      stdio: ["ignore", "pipe", errFd],
      detached: true,
      windowsHide: isWindows,
    });
  } catch (error) {
    appendStartupLog("error", `failed to start desktop runtime guard: ${serializeError(error)}`);
    throw error;
  } finally {
    if (typeof errFd === "number") {
      fs.closeSync(errFd);
    }
  }
  const child = guardProcess;
  guardReadyPromise = new Promise((resolve, reject) => {
    let output = "";
    let ready = false;
    child.stdout.on("data", (chunk) => {
      output += String(chunk);
      if (output.split(/\r?\n/).includes("desktop-guard-ready")) {
        ready = true;
        resolve();
      }
    });
    child.once("error", (error) => {
      guardProcess = null;
      guardReadyPromise = undefined;
      reject(error);
    });
    child.once("exit", (code, signal) => {
      appendStartupLog("desktop", `runtime guard exited with code ${code ?? "null"} signal ${signal ?? "null"}`);
      guardProcess = null;
      guardReadyPromise = undefined;
      if (!ready) reject(new Error("Desktop runtime guard exited before it was ready"));
    });
  });
  child.unref();
  return guardReadyPromise;
}

function quoteWindowsArgument(value) {
  const input = String(value);
  if (input && !/[\s"]/u.test(input)) {
    return input;
  }
  let output = '"';
  let backslashes = 0;
  for (const char of input) {
    if (char === "\\") {
      backslashes += 1;
      continue;
    }
    if (char === '"') {
      output += "\\".repeat(backslashes * 2 + 1) + '"';
      backslashes = 0;
      continue;
    }
    output += "\\".repeat(backslashes) + char;
    backslashes = 0;
  }
  return output + "\\".repeat(backslashes * 2) + '"';
}

function startWindowsGuard() {
  const commandLine = [sidecarPath, ...sidecarArgs("guard", ["--owner-pid", String(process.pid)])]
    .map(quoteWindowsArgument)
    .join(" ");
  const encodedCommandLine = Buffer.from(commandLine, "utf8").toString("base64");
  const script = [
    `$commandLine = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('${encodedCommandLine}'))`,
    "$result = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{ CommandLine = $commandLine }",
    "if ($result.ReturnValue -ne 0) { throw \"Win32_Process.Create failed with code $($result.ReturnValue)\" }",
    "$result.ProcessId",
  ].join("; ");
  const encodedScript = Buffer.from(script, "utf16le").toString("base64");
  guardProcess = execFile(
    "powershell.exe",
    ["-NoProfile", "-NonInteractive", "-EncodedCommand", encodedScript],
    { windowsHide: true },
    (error, stdout, stderr) => {
      guardProcess = null;
      if (error) {
        appendStartupLog("error", `failed to launch Windows runtime guard: ${serializeError(error)} ${stderr || ""}`);
        return;
      }
      const createdPID = Number.parseInt(String(stdout).trim(), 10);
      if (!Number.isInteger(createdPID) || createdPID <= 0) {
        appendStartupLog("error", `Windows runtime guard returned an invalid pid: ${String(stdout).trim()}`);
        return;
      }
      guardPID = createdPID;
      appendStartupLog("desktop", `Windows runtime guard running as pid ${guardPID}`);
      guardWatchTimer = setInterval(() => {
        try {
          process.kill(guardPID, 0);
        } catch {
          appendStartupLog("desktop", `Windows runtime guard pid ${guardPID} exited`);
          guardPID = 0;
          clearInterval(guardWatchTimer);
          guardWatchTimer = undefined;
        }
      }, 2000);
      guardWatchTimer.unref();
    },
  );
}

function detachRuntimeMonitor() {
 runtimePrestarted = false;
  const proc = runtimeProcess;
  if (!proc) {
    return;
  }
  runtimeProcess = null;
  proc.stdout?.removeAllListeners("data");
  proc.stderr?.removeAllListeners("data");
  proc.removeAllListeners("exit");
  proc.removeAllListeners("close");
  proc.removeAllListeners("error");
  proc.stdout?.destroy();
  proc.stderr?.destroy();
  try {
    if (isWindows) {
      proc.kill();
    } else {
      proc.kill("SIGTERM");
    }
  } catch (error) {
    appendStartupLog("error", `failed to stop desktop runtime monitor: ${serializeError(error)}`);
  }
  proc.unref?.();
}

function spawnDetachedShutdownHelper(reason) {
  if (!fs.existsSync(sidecarPath)) {
    return false;
  }
  ensureDesktopLogDirs();
  const shutdownLog = path.join(desktopLogsDir, "desktop-shutdown.log");
  const outFd = fs.openSync(shutdownLog, "a");
  const errFd = fs.openSync(shutdownLog, "a");
  try {
    fs.appendFileSync(
      shutdownLog,
      `[${new Date().toISOString()}] [desktop] detached shutdown requested: ${reason}; timeout=${desktopShutdownTimeout}\n`,
    );
    const child = spawn(sidecarPath, sidecarArgs("down"), {
      env: sidecarShutdownEnv(),
      stdio: ["ignore", outFd, errFd],
      detached: true,
      windowsHide: isWindows,
    });
    child.once("error", (error) => {
      appendStartupLog("error", `failed to spawn detached desktop shutdown: ${serializeError(error)}`);
    });
    child.unref();
    return true;
  } finally {
    fs.closeSync(outFd);
    fs.closeSync(errFd);
  }
}

async function readStatus(options = {}) {
  if (runtimeStopping && currentStatus) return currentStatus;
  if (isExternalRuntimeDev) {
    currentStatus = desktopDevRuntimeStatus(externalRuntimeURL);
    return currentStatus;
  }
  const stdout = await runSidecar("status", ["--json"], options);
  currentStatus = JSON.parse(stdout);
  startupMetricsRecorder.observeStatus(currentStatus);
  return currentStatus;
}

function localFolderAccessSnapshot() {
  const state = loadAccessState(localFolderAccessStatePath);
  return {
    ...state,
    available: true,
    items: recommendationsForExactFolders(state.allowedRoots),
  };
}

function obsidianConfigSnapshot() {
  const config = loadObsidianConfig(obsidianConfigPath);
  return {
    configured: Boolean(config.root),
    available: Boolean(config.root && isExistingDirectory(config.root)),
    root: config.root || "",
    updatedAt: config.updatedAt || "",
  };
}

function localFolderDiscoveryExcludedRoots() {
  const roots = [];
  for (const name of ["desktop", "documents", "downloads", "music", "pictures", "videos"]) {
    try {
      roots.push(app.getPath(name));
    } catch {
      // Older Electron/platform combinations may not expose every known path.
    }
  }
  return collapseRoots(roots);
}

function runtimeAllowedRoots(status) {
  const watcher = status?.config?.fileWatcher || {};
  return collapseRoots([
    ...(Array.isArray(watcher.allowedRoots) ? watcher.allowedRoots : []),
    watcher.watchHostDir,
  ]);
}

function fileWatcherAgentToken() {
  return process.env.LAZYMIND_FILE_WATCHER_AGENT_TOKEN ||
    process.env.LAZYMIND_SCAN_CONTROL_PLANE_AGENT_TOKEN ||
    "my-secret-token";
}

async function replaceFileWatcherAllowedRoots(status, roots) {
  const port = Number(status?.config?.fileWatcher?.port || 0);
  if (!Number.isInteger(port) || port <= 0) {
    throw new Error("LazyMind file-watcher port is unavailable");
  }
  const response = await fetch(`http://127.0.0.1:${port}/api/v1/desktop/fs/allowed-roots`, {
    method: "PUT",
    headers: {
      Authorization: `Bearer ${fileWatcherAgentToken()}`,
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ roots }),
    signal: AbortSignal.timeout(10_000),
  });
  const payload = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw new Error(payload?.message || `Could not update local folder access (HTTP ${response.status})`);
  }
  return collapseRoots(payload?.roots || roots);
}

function resolveRequestedLocalFolder(folderPath, status, accessState) {
  const requested = String(folderPath || "").trim();
  if (!requested) {
    throw new Error("Folder path is required");
  }

  const discoveryRoots = accessState.discoveryRoots || [];
  const allowedRoots = runtimeAllowedRoots(status);
  const requestedExists = fs.existsSync(requested);
  if (requestedExists && [...discoveryRoots, ...allowedRoots].some((root) => containsPath(root, requested))) {
    return resolveExistingDirectories([requested])[0];
  }

  const watchHostDir = status?.config?.fileWatcher?.watchHostDir;
  if (watchHostDir) {
    const virtualSuffix = requested.replace(/^[/\\]+/u, "");
    const mapped = virtualSuffix ? path.join(watchHostDir, virtualSuffix) : watchHostDir;
    if (fs.existsSync(mapped) && allowedRoots.some((root) => containsPath(root, mapped))) {
      return resolveExistingDirectories([mapped])[0];
    }
  }

  const resolved = resolveExistingDirectories([requested])[0];
  if (![...discoveryRoots, ...allowedRoots].some((root) => containsPath(root, resolved))) {
    throw new Error(`Folder is outside the authorized discovery locations: ${resolved}`);
  }
  return resolved;
}

function restartRuntimeAfterFolderAccessChange({ reload = true } = {}) {
  if (runtimeRestartPromise) return runtimeRestartPromise;
  runtimeRestartPromise = (async () => {
    runtimeStopping = true;
    clearTimeout(agentHostRestartTimer);
    clearTimeout(agentHostStableTimer);
    agentHostRestartTimer = undefined;
    agentHostStableTimer = undefined;
    agentHostProcess?.stdin.end();
    appendStartupLog("desktop", "runtime restart: stopping services and auxiliary processes");
    const monitor = runtimeProcess;
    let monitorClosed = Promise.resolve();
    if (monitor) {
      monitorClosed = new Promise((resolve, reject) => {
        let timeout;
        const onClose = () => {
          clearTimeout(timeout);
          resolve();
        };
        timeout = setTimeout(() => {
          monitor.removeListener("close", onClose);
          reject(new Error("Timed out waiting for the previous desktop runtime monitor to exit"));
        }, runtimeOwnershipHandoffTimeoutMs);
        monitor.once("close", onClose);
      });
    }

    try {
      await Promise.all([runSidecar("down", [], { env: sidecarShutdownEnv() }), monitorClosed]);
      detachRuntimeMonitor();
      runtimeStopping = false;
      startRuntime();
      const status = await waitForRuntimeReady();
      const window = activeWindow();
      if (reload && window && !window.isDestroyed()) window.webContents.reload();
      startAgentHost(status.config.frontendPort);
      appendStartupLog("desktop", "runtime restart completed");
      return status;
    } catch (error) {
      appendStartupLog("error", `runtime restart failed: ${serializeError(error)}`);
      throw error;
    } finally {
      runtimeStopping = false;
      runtimeRestartPromise = undefined;
    }
  })();
  return runtimeRestartPromise;
}

// Core installs verified overlays in the background. Running Python processes
// keep their original environment until the desktop can restart them at idle.
function scheduleComponentRefresh(status) {
  if (!isPackaged || isInstallerWarmup || checkingComponentRefresh || !status.ownerMatched || !status.runtimeRoot) return;
  const selection = path.join(status.runtimeRoot, "deps", "python-components", "selected-update.json");
  const clusterRequest = path.join(status.runtimeRoot, "state", "cluster-install");
  if (!fs.existsSync(clusterRequest) && !fs.existsSync(selection)) return;
  checkingComponentRefresh = true;
  let release;
  const updating = () => { const state = desktopUpdater.getState(); return state.pendingUpdate || state.updating; };
  async function check() {
    let finished = false;
    try {
      if (componentRefreshLease) { await updateRuntime.resume(componentRefreshLease); componentRefreshLease = undefined; }
      if (isQuitting || runtimeStopping || runtimeRestartPromise || !desktopUpdateAdmission || updating()) return;
      // On first launch Core creates the selection after the desktop is ready.
      const awaitingCluster = fs.existsSync(clusterRequest);
      if (awaitingCluster && !fs.existsSync(selection)) return;
      const record = JSON.parse(await fs.promises.readFile(selection, "utf8"));
      if (!Array.isArray(record.wanted) || !record.wanted.length) { finished = !awaitingCluster; return; }
      if (!release) {
        const identity = await invokeUpdateHelper("config");
        if (identity.status === "enabled") release = identity.config.releaseId;
        else if (identity.status === "disabled" && identity.reason === "not_configured" &&
            !fs.lstatSync(path.join(runtimeResourcesRoot, "config", "update-format-v2.json"), { throwIfNoEntry: false }) &&
            !fs.lstatSync(path.join(runtimeResourcesRoot, "..", "app-update.yml"), { throwIfNoEntry: false })) {
          const catalog = await fs.promises.readFile(path.join(runtimeResourcesRoot, "config", "python-components.json"));
          release = "artifact-" + createHash("sha256").update(currentVersion + "\n").update(catalog).digest("hex");
        }
      }
      if (!release || release !== record.releaseId) { finished = true; return; }
      const port = Number(currentStatus?.config?.localProxy?.Port ?? currentStatus?.config?.localProxy?.port);
      if (!Number.isInteger(port) || port < 1 || port > 65535) return;
      const gateway = `http://127.0.0.1:${port}`;
      const settings = { redirect: "error", signal: AbortSignal.timeout(10_000) };
      const login = await fetch(`${gateway}/_local/admin-session`, { ...settings, method: "POST" });
      if (!login.ok) return;
      const { token } = await login.json();
      if (!token) return;
      const response = await fetch(`${gateway}/api/core/system-dependencies/python`, {
        ...settings, headers: { Authorization: `Bearer ${token}` },
      });
      if (!response.ok) return;
      const { data } = await response.json();
      if (!Array.isArray(data)) return;
      const selected = data.filter(row => record.wanted.includes(row.id));
      if (selected.every(row => row.active)) { finished = !awaitingCluster; return; }
      if (!selected.some(row => row.installed && row.restartRequired && row.installedRevision && row.installedRevision === record.verifiedComponents?.[row.id])) return;
      if (isQuitting || runtimeStopping || runtimeRestartPromise ||
          (await updateRuntime.status()).active || updating() || !desktopUpdateAdmission) return;
      componentRefreshLease = updateRuntime.nextEpoch();
      if (!(await updateRuntime.pause(componentRefreshLease)).active && !isQuitting && !updating()) {
        await restartRuntimeAfterFolderAccessChange({ reload: false });
      }
      await updateRuntime.resume(componentRefreshLease);
      componentRefreshLease = undefined;
    } catch (error) {
      if (error.code === "ENOENT" && !componentRefreshLease) finished = true;
      else appendStartupLog("desktop", "Could not refresh optional components yet; will retry when idle");
    } finally {
      if (finished || isQuitting) checkingComponentRefresh = false;
      else setTimeout(check, 30_000).unref();
    }
  }
  setTimeout(check, 5_000).unref();
}

function logStartupContext() {
  appendStartupLog("desktop", `sidecar: ${sidecarPath}`);
  appendStartupLog("desktop", `resources: ${runtimeResourcesRoot}`);
  appendStartupLog("desktop", `repo: ${repoRoot}`);
  appendStartupLog("desktop", explicitRuntimeRoot
    ? `runtime directory override: ${explicitRuntimeRoot}`
    : "runtime directory: delegated to local-runtime-manager");
  appendStartupLog("desktop", `desktop logs directory: ${desktopLogsDir}`);
}

function startRuntime() {
  if (runtimePrestarted) return;
  if (isExternalRuntimeDev) {
    return;
  }
  if (runtimeProcess) {
    return;
  }
  startupMetricsRecorder.mark("runtimeStartRequested");
  resetStartupLogsForRun();
  ensureDesktopLogDirs();
  runtimeProcessExit = null;
  homeReadyStatus = null;
  agentHostFrontendPort = undefined;
  sidecarStderrTail = "";
  sidecarStructuredFailure = "";
  sidecarEventBuffer = "";
  updateStartupState({
    status: "starting",
    phase: "Starting sidecar",
    message: "Starting local desktop runtime...",
    progress: null,
    error: null,
  });
  logStartupContext();
  appendStartupLog("desktop", `running: ${sidecarPath} ${sidecarArgs("up").join(" ")}`);
  runtimeProcess = spawn(sidecarPath, sidecarArgs("up"), {
    env: sidecarEnv(),
    stdio: ["ignore", "pipe", "pipe"],
    detached: false,
    windowsHide: isWindows,
  });
  const startedProcess = runtimeProcess;
  runtimeProcess.stdout?.on("data", (chunk) => captureSidecarChunk("sidecar.stdout", chunk));
  runtimeProcess.stderr?.on("data", (chunk) => captureSidecarChunk("sidecar.stderr", chunk));
  runtimeProcess.once("error", (error) => {
    if (runtimeProcess !== startedProcess) return;
    runtimeProcessExit = { error: serializeError(error), detail: serializeError(error) };
    runtimeProcess = null;
    setStartupFailure(error, "Could not start desktop runtime sidecar");
  });
  // `close` fires after stdout/stderr are drained, so the final Go error cannot
  // race with ownership/status handling below.
  runtimeProcess.once("close", (code, signal) => {
    if (runtimeProcess !== startedProcess) return;
    const detail = sidecarFailureDetail() || runtimeProcessExit?.detail || "";
    runtimeProcessExit = { code, signal, at: new Date().toISOString(), detail };
    appendStartupLog("sidecar", `local-runtime-manager exited with code ${code ?? "null"} signal ${signal ?? "null"}`);
    runtimeProcess = null;
    if (startupState.status !== "ready" && startupState.status !== "failed") {
      updateStartupState({
        status: "exited",
        phase: "Sidecar exited",
        message: "Desktop runtime sidecar exited before the frontend became ready.",
      });
    }
  });
}

function beginFastQuit(reason = "quit") {
  if (isQuitting) {
    return;
  }
  isQuitting = true;
  agentRecovery.stop();
  notificationSessionRevision += 1;
  desktopNotifications.stop();
  allowWindowClose = true;
  finishStartupMetrics("cancelled", "app-quit-during-startup");
  appendStartupLog("desktop", `quitting LazyMind Desktop (${reason}); runtime cleanup continues in background`);
  clearTimeout(agentHostRestartTimer);
  clearTimeout(agentHostStableTimer);
  agentHostRestartTimer = undefined;
  agentHostStableTimer = undefined;
  agentHostProcess?.stdin.end();
  agentHostProcess = undefined;
  cloudOAuthCallbackRelay?.close();
  cloudOAuthCallbackRelay = null;
  for (const agent of agentLogins.keys()) {
    clearAgentLogin(agent);
  }
  const guardWillCleanUp = Boolean(guardPID || (!isWindows && guardProcess));
  if (!guardWillCleanUp) {
    spawnDetachedShutdownHelper(reason);
  }
  detachRuntimeMonitor();
  rendererReadyWait?.cancel();
  rendererReadyWait = undefined;
  for (const window of [mainWindow, startupWindow]) {
    if (window && !window.isDestroyed()) {
      window.destroy();
    }
  }
  setTimeout(() => {
    app.exit(0);
  }, forceExitDelayMs).unref();
  app.quit();
}

function clearTemporaryCredentials(reason) {
  return clearRuntimeTemporaryCredentials({
    cloudEnabled: Boolean(cloudBaseURL),
    corePort: currentStatus?.config?.localProxy?.CoreHostPort,
    internalToken: internalServiceToken,
    fetch,
    reportError: () => appendStartupLog("desktop", `temporary credential cleanup could not be confirmed (${reason})`),
  });
}

function enterBackgroundMode(reason, { discoverable }) {
  if (isInstallerWarmup || isQuitting) {
    return;
  }
  windowHiddenByUser = true;
  void clearTemporaryCredentials(reason);
  finishStartupMetrics("cancelled", "frontend-closed-to-background");
  rendererReadyWait?.cancel();
  rendererReadyWait = undefined;
  const windows = [mainWindow, startupWindow];
  mainWindow = undefined;
  startupWindow = undefined;
  for (const window of windows) {
    if (window && !window.isDestroyed()) {
      window.removeAllListeners("close");
      window.destroy();
    }
  }
  if (discoverable) {
    ensureWindowsTray();
  } else {
    if (isMac) {
      app.hide();
      if (app.dock) {
        app.dock.hide();
      }
    }
    destroyWindowsTray();
  }
  appendStartupLog(
    "desktop",
    `frontend closed (${reason}); Electron and runtime continue in ${discoverable ? "discoverable" : "hidden"} background mode`,
  );
}

function sameRuntimePath(left, right) {
  if (!left || !right) {
    return false;
  }
  const normalizedLeft = path.resolve(String(left));
  const normalizedRight = path.resolve(String(right));
  return isWindows
    ? normalizedLeft.toLowerCase() === normalizedRight.toLowerCase()
    : normalizedLeft === normalizedRight;
}

async function waitForRuntimeReady(options = {}) {
  const targetCapability = options.capability || "";
  startRuntime();
  const deadline = Date.now() + 30 * 60 * 1000;
  let nextStatusErrorLogAt = 0;
  let ownershipConflictStartedAt = 0;
  while (Date.now() < deadline) {
    try {
      const status = await readStatus();
      const belongsToDesktop = status.profile === "desktop" &&
        sameRuntimePath(status.resourcesRoot, runtimeResourcesRoot);
      if (status.overallStatus === "ready" && !belongsToDesktop) {
        throw new Error(`A ${status.profile || "different"} LazyMind runtime is already running. Stop it before opening Desktop.`);
      }
      const ownedReady = targetCapability
        ? (
          belongsToDesktop &&
          status.ownerMatched &&
          status.config?.frontendPort &&
          runtimeCapabilityReady(status, targetCapability)
        )
        : desktopRuntimeReady(status, belongsToDesktop);
      const observedStatus = runtimeProcess && !status.ownerMatched &&
        ["failed", "stale", "stopped"].includes(status.overallStatus)
        ? "starting"
        : (status.overallStatus || "starting");
      const activeProgress = startupState.progress;
      const phase = ownedReady
        ? (targetCapability ? "Interface ready" : "Ready")
        : (activeProgress ? startupState.phase : `Waiting (${observedStatus})`);
      updateStartupState({
        status: ownedReady && !targetCapability
          ? "ready"
          : observedStatus,
        phase,
        message: activeProgress
          ? startupState.message
          : (ownedReady
          ? (
            targetCapability
              ? "Opening LazyMind while AI services continue to initialize..."
              : "Desktop runtime is ready."
          )
          : "Starting local desktop runtime..."),
      });
      if (status.config?.portResolutions?.length) {
        for (const resolution of status.config.portResolutions) {
          const key = [
            resolution.name,
            resolution.envName,
            resolution.requestedPort,
            resolution.resolvedPort,
            resolution.reason,
          ].join(":");
          if (loggedPortResolutions.has(key)) {
            continue;
          }
          loggedPortResolutions.add(key);
          appendStartupLog(
            "status",
            `port moved: ${resolution.name} ${resolution.requestedPort} -> ${resolution.resolvedPort} (${resolution.reason})`,
          );
        }
      }
      if (ownedReady && status.config?.frontendPort) {
        if (!targetCapability) {
          startupMetricsRecorder.mark("runtimeReady");
          scheduleComponentRefresh(status);
          await startGuard();
          updateStartupState({ status: "ready", phase: "Ready", message: "LazyMind is ready." });
        }
        return status;
      }
      if (runtimeProcessExit && belongsToDesktop && !status.ownerMatched && status.overallStatus === "stopped" && ownerReleaseRetries < 1) {
        ownerReleaseRetries += 1;
        runtimeProcessExit = null;
        ownershipConflictStartedAt = 0;
        appendStartupLog("desktop", "previous Desktop instance finished cleanup; retrying runtime startup");
        startRuntime();
        continue;
      }
      const ownershipConflict = isRuntimeOwnershipConflict(runtimeProcessExit);
      if (ownershipConflict && ownershipConflictStartedAt === 0) {
        ownershipConflictStartedAt = Date.now();
        appendStartupLog("desktop", "previous Desktop instance is still cleaning up; waiting for runtime ownership release");
      }
      const waitingForOwnershipRelease =
        ownershipConflict &&
        Date.now() - ownershipConflictStartedAt < runtimeOwnershipHandoffTimeoutMs;
      if (waitingForOwnershipRelease) {
        updateStartupState({
          status: "starting",
          phase: "Waiting for previous instance",
          message: "Finishing cleanup from the previous LazyMind window...",
        });
      }
      const exitFailure = runtimeExitFailureMessage(status, belongsToDesktop, runtimeProcessExit);
      if (exitFailure && !waitingForOwnershipRelease) {
        throw new Error(exitFailure);
      }
    } catch (error) {
      if (Date.now() >= nextStatusErrorLogAt) {
        appendStartupLog("status", `status check failed: ${serializeError(error)}`);
        nextStatusErrorLogAt = Date.now() + 5000;
      }
      if (runtimeProcessExit) {
        throw error;
      }
    }
    await new Promise((resolve) => setTimeout(resolve, 1000));
  }
  throw new Error("LazyMind desktop runtime did not become ready in time");
}

function waitForDesktopHomeReady() {
  return Promise.race([
    waitForHomeReadySignal(),
    waitForRuntimeReady({ capability: "home" }),
  ]);
}

function loadingHTML() {
  return `<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>LazyMind</title>
  <style>
    :root { color-scheme: light; }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      background: #f7f8fa;
      color: #1f2937;
      overflow: hidden;
    }
    ::selection { background: #bfdbfe; color: #172554; }
    main {
      height: 100vh;
      display: grid;
      place-items: center;
      padding-bottom: 76px;
    }
    body.drawer-open main { padding-bottom: 450px; }
    section { width: min(500px, calc(100vw - 64px)); }
    h1 { font-size: 24px; font-weight: 650; margin: 0 0 12px; letter-spacing: 0; }
    p { font-size: 14px; line-height: 1.6; color: #4b5563; margin: 0; }
    .bar { height: 4px; background: #dbeafe; overflow: hidden; margin-top: 22px; border-radius: 2px; }
    .bar-fill {
      width: 100%;
      height: 100%;
      background: #2563eb;
      border-radius: inherit;
      transform-origin: left center;
    }
    .bar.indeterminate .bar-fill {
      width: 42%;
      animation: move 1.2s infinite ease-in-out;
    }
    .bar.determinate .bar-fill {
      transform: scaleX(0);
      transition: transform 180ms cubic-bezier(0.16, 1, 0.3, 1);
    }
    body.failed .bar { background: #fee2e2; }
    body.failed .bar-fill { background: #dc2626; animation: none; transform: scaleX(1) !important; width: 100%; }
    @keyframes move { 0% { transform: translateX(-100%); } 100% { transform: translateX(240%); } }
    .progress-meta {
      display: flex;
      justify-content: space-between;
      gap: 20px;
      margin-top: 9px;
      color: #64748b;
      font-size: 12px;
      line-height: 1.4;
      font-variant-numeric: tabular-nums;
    }
    .progress-meta[hidden] { display: none; }
    .progress-value { flex: 0 0 auto; color: #475569; }
    .details-button {
      margin-top: 16px;
      border: 0;
      padding: 0;
      background: transparent;
      color: #2563eb;
      font: inherit;
      font-size: 13px;
      cursor: pointer;
    }
    .details-button:focus-visible,
    .icon-button:focus-visible {
      outline: 2px solid #93c5fd;
      outline-offset: 3px;
      border-radius: 4px;
    }
    .drawer {
      position: fixed;
      left: 0;
      right: 0;
      bottom: 0;
      height: 440px;
      background: #ffffff;
      border-top: 1px solid #d9dee7;
      transform: translateY(100%);
      transition: transform 180ms ease;
      display: grid;
      grid-template-rows: 48px 1fr;
      box-shadow: 0 -1px 0 rgba(15, 23, 42, 0.02);
    }
    .drawer.open { transform: translateY(0); }
    .drawer-header {
      display: flex;
      align-items: center;
      gap: 12px;
      padding: 0 24px;
      border-bottom: 1px solid #edf0f5;
      min-width: 0;
    }
    .drawer-title { font-weight: 620; font-size: 14px; }
    .phase { color: #64748b; font-size: 13px; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .spacer { flex: 1; min-width: 16px; }
    .icon-button {
      border: 1px solid #d8dee8;
      background: #fff;
      color: #334155;
      min-width: 32px;
      height: 28px;
      padding: 0 9px;
      border-radius: 6px;
      font-size: 12px;
      cursor: pointer;
    }
    .icon-button:hover { background: #f8fafc; }
    .drawer-body {
      display: grid;
      grid-template-columns: 360px 1fr;
      min-height: 0;
    }
    .summary {
      border-right: 1px solid #edf0f5;
      padding: 16px 20px;
      min-width: 0;
      overflow: auto;
    }
    .steps { display: grid; gap: 7px; }
    .step { display: flex; align-items: center; gap: 8px; color: #475569; font-size: 12px; min-width: 0; }
    .dot { width: 7px; height: 7px; border-radius: 50%; background: #cbd5e1; flex: 0 0 auto; }
    .step.running .dot { background: #2563eb; }
    .step.ready .dot { background: #16a34a; }
    .step.stale .dot { background: #eab308; }
    .step.failed .dot { background: #dc2626; }
    .step-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .log {
      margin: 0;
      padding: 14px 18px;
      overflow: auto;
      min-width: 0;
      white-space: pre-wrap;
      word-break: break-word;
      color: #1f2937;
      background: #fbfcfe;
      font: 12px/1.5 ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    .empty { color: #64748b; }
    @media (prefers-reduced-motion: reduce) {
      .bar.indeterminate .bar-fill { animation-duration: 2.4s; }
      .bar.determinate .bar-fill { transition: none; }
      .drawer { transition: none; }
    }
  </style>
</head>
<body>
  <main>
    <section>
      <h1>LazyMind</h1>
      <p id="message">Starting local desktop runtime...</p>
      <div id="progressBar" class="bar indeterminate" role="progressbar" aria-label="Startup progress">
        <div id="progressFill" class="bar-fill"></div>
      </div>
      <div id="progressMeta" class="progress-meta" aria-live="polite" hidden>
        <span id="progressLabel">Preparing Python</span>
        <span id="progressValue" class="progress-value"></span>
      </div>
      <button id="toggleDetails" class="details-button" type="button">Show startup log</button>
    </section>
  </main>
  <aside id="drawer" class="drawer" aria-label="Startup log">
    <div class="drawer-header">
      <div class="drawer-title">Startup log</div>
      <div id="phase" class="phase">Initializing</div>
      <div class="spacer"></div>
      <button id="copyLogs" class="icon-button" type="button">Copy logs</button>
      <button id="openLogs" class="icon-button" type="button">Open logs</button>
      <button id="openData" class="icon-button" type="button">Open data</button>
      <button id="collapse" class="icon-button" type="button">Collapse</button>
    </div>
    <div class="drawer-body">
      <div class="summary">
        <div id="steps" class="steps"></div>
      </div>
      <pre id="log" class="log empty" tabindex="0" aria-label="Startup output">Waiting for startup output...</pre>
    </div>
  </aside>
  <script>
    const bridge = window.lazymindDesktop || {};
    const els = {
      body: document.body,
      drawer: document.getElementById("drawer"),
      toggle: document.getElementById("toggleDetails"),
      collapse: document.getElementById("collapse"),
      message: document.getElementById("message"),
      progressBar: document.getElementById("progressBar"),
      progressFill: document.getElementById("progressFill"),
      progressMeta: document.getElementById("progressMeta"),
      progressLabel: document.getElementById("progressLabel"),
      progressValue: document.getElementById("progressValue"),
      phase: document.getElementById("phase"),
      log: document.getElementById("log"),
      steps: document.getElementById("steps"),
      copyLogs: document.getElementById("copyLogs"),
      openLogs: document.getElementById("openLogs"),
      openData: document.getElementById("openData"),
    };
    let expanded = false;
    let snapshot = null;
    const numberFormat = new Intl.NumberFormat();
    const stepNames = [
      ["process-supervisor", "Process supervisor"],
      ["local-proxy", "Local gateway"],
      ["auth-service", "Auth service"],
      ["channel-gateway", "Channel gateway"],
      ["core", "Core"],
      ["scan-control-plane", "Scan control"],
      ["file-watcher", "File watcher"],
      ["milvus-lite", "Milvus Lite"],
      ["lazyllm-doc-server", "Doc server"],
      ["lazyllm-parse-server", "Processor server"],
      ["lazyllm-parse-worker", "Processor worker"],
      ["lazyllm-algo", "LazyLLM algo"],
      ["chat", "Chat router"],
      ["frontend", "Frontend"],
    ];
    function setExpanded(next) {
      expanded = next;
      els.drawer.classList.toggle("open", expanded);
      els.body.classList.toggle("drawer-open", expanded);
      els.toggle.textContent = expanded ? "Hide startup log" : "Show startup log";
    }
    function serviceClass(status) {
      if (status === "running" || status === "ready") return "ready";
      if (status === "stale") return "stale";
      if (status === "failed") return "failed";
      if (status === "starting") return "running";
      return "";
    }
    function renderProgress(progress) {
      if (!progress) {
        els.progressBar.classList.remove("determinate");
        els.progressBar.classList.add("indeterminate");
        els.progressBar.removeAttribute("aria-valuenow");
        els.progressBar.removeAttribute("aria-valuemin");
        els.progressBar.removeAttribute("aria-valuemax");
        els.progressFill.style.transform = "";
        els.progressMeta.hidden = true;
        return;
      }
      const totalFiles = Math.max(0, Number(progress.totalFiles || 0));
      const completedFiles = Math.max(0, Number(progress.completedFiles || 0));
      const ratio = totalFiles > 0 ? completedFiles / totalFiles : 0;
      const complete = totalFiles > 0 && completedFiles >= totalFiles;
      const percent = complete
        ? 100
        : Math.max(0, Math.min(99, Math.floor(ratio * 100)));
      els.progressBar.classList.remove("indeterminate");
      els.progressBar.classList.add("determinate");
      els.progressBar.setAttribute("aria-valuemin", "0");
      els.progressBar.setAttribute("aria-valuemax", "100");
      els.progressBar.setAttribute("aria-valuenow", String(percent));
      els.progressFill.style.transform = "scaleX(" + (percent / 100) + ")";
      els.progressMeta.hidden = false;
      if (progress.stage === "waiting") {
        els.progressLabel.textContent = "Waiting for Windows to release Python files";
        els.progressValue.textContent = percent + "% · " + (progress.retryAttempt > 0
          ? "Retry " + numberFormat.format(progress.retryAttempt)
          : "Finalizing");
        return;
      }
      if (progress.stage === "installing") {
        els.progressLabel.textContent = "Finalizing Python runtime";
        els.progressValue.textContent = percent + "% · " + (progress.totalRoots > 0
          ? numberFormat.format(progress.completedRoots) + " / " + numberFormat.format(progress.totalRoots) + " steps"
          : "Finalizing");
        return;
      }
      if (progress.stage === "opening") {
        els.progressLabel.textContent = "Reading bundled Python archive";
        els.progressValue.textContent = "0%";
        return;
      }
      els.progressLabel.textContent = "Extracting bundled Python";
      els.progressValue.textContent = percent + "% · " +
        numberFormat.format(completedFiles) + " / " + numberFormat.format(totalFiles) + " files";
    }
    function render(next) {
      snapshot = next || snapshot;
      if (!snapshot) return;
      const startup = snapshot.startup || {};
      const status = snapshot.status || {};
      els.body.classList.toggle("failed", startup.status === "failed");
      if (startup.status === "failed" || startup.status === "exited") {
        setExpanded(true);
      }
      els.message.textContent = startup.message || "Starting local desktop runtime...";
      els.phase.textContent = startup.phase || startup.status || "Starting";
      renderProgress(startup.progress);
      const services = status.services || {};
      els.steps.innerHTML = stepNames.map(([key, label]) => {
        const serviceStatus = services[key]?.status || "pending";
        const klass = serviceClass(serviceStatus);
        return "<div class='step " + klass + "'><span class='dot'></span><span class='step-name'>" +
          label + " · " + serviceStatus + "</span></div>";
      }).join("");
      const logs = (snapshot.logs || []).map((entry) => {
        return "[" + (entry.ts || "").replace("T", " ").replace("Z", "") + "] [" + entry.source + "] " + entry.text;
      }).join("\\n");
      els.log.textContent = logs || "Waiting for startup output...";
      els.log.classList.toggle("empty", !logs);
      els.log.scrollTop = els.log.scrollHeight;
    }
    els.toggle.addEventListener("click", () => setExpanded(!expanded));
    els.collapse.addEventListener("click", () => setExpanded(false));
    els.copyLogs.addEventListener("click", async () => { if (bridge.copyStartupLogs) await bridge.copyStartupLogs(); });
    els.openLogs.addEventListener("click", async () => { if (bridge.openLogsDir) await bridge.openLogsDir(); });
    els.openData.addEventListener("click", async () => { if (bridge.openDataDir) await bridge.openDataDir(); });
    if (bridge.startupDiagnostics) {
      bridge.startupDiagnostics().then(render).catch(() => {});
    }
    if (bridge.onStartupDiagnosticsUpdate) {
      bridge.onStartupDiagnosticsUpdate(render);
    }
  </script>
</body>
</html>`;
}

function browserWindowOptions(show = true) {
  return {
    width: 1440,
    height: 960,
    minWidth: 1120,
    minHeight: 760,
    show,
    backgroundColor: "#f7f8fa",
    title: "LazyMind",
    icon: windowsDesktopIconPath(),
    webPreferences: {
      preload: path.join(__dirname, "preload.js"),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: false,
      // Hidden chat renderers must complete startup before Chromium throttles them.
      backgroundThrottling: show,
    },
  };
}

const pageRecovery = createPageRecovery({
  BrowserWindow, ipcMain, dialog, locale: () => app.getLocale(),
  enabled: () => !isQuitting && startupState.status === 'ready',
  report: code => appendStartupLog('error', code),
});

async function showExternalNavigationFailure(window, url) {
  appendStartupLog('error', 'EXTERNAL_BROWSER_OPEN_FAILED');
  const zh = /^zh/i.test(app.getLocale());
  while (!isQuitting && !window.isDestroyed()) {
    const { response } = await dialog.showMessageBox(window, {
      type: 'error', message: zh ? '无法打开浏览器，请重试' : 'Unable to open the browser. Please try again.',
      buttons: zh ? ['重试', '复制链接', '取消'] : ['Retry', 'Copy link', 'Cancel'], defaultId: 0, cancelId: 2,
    });
    if (response === 1) clipboard.writeText(url);
    if (response !== 0) return;
    try { await shell.openExternal(url); return; } catch { /* Keep explicit recovery available. */ }
  }
}

function attachExternalNavigationHandler(window, frontendURL) {
  installExternalNavigationHandler(
    window.webContents,
    (url) => shell.openExternal(url),
    (_error, url) => { void showExternalNavigationFailure(window, url).catch(() => {}); },
    { icon: windowsDesktopIconPath(), webPreferences: { preload: path.join(__dirname, "preload.js") } },
    frontendURL,
  );
  pageRecovery.attach(window, frontendURL);
  window.webContents.on('did-create-window', (child, details) => {
    try { if (new URL(details.url).origin === new URL(frontendURL).origin) pageRecovery.attach(child, frontendURL); }
    catch { /* External popups have no application recovery target. */ }
  });
}

function configuredCloudOrigin() {
  if (!cloudBaseURL) {
    throw new Error("LazyMind Cloud is not configured");
  }
  let parsed;
  try {
    parsed = new URL(cloudBaseURL);
  } catch {
    throw new Error("LazyMind Cloud URL is invalid");
  }
  const loopbackHTTP = parsed.protocol === "http:" && (parsed.hostname === "localhost" || parsed.hostname === "127.0.0.1" || parsed.hostname === "::1");
  if ((parsed.protocol !== "https:" && !loopbackHTTP) || parsed.username || parsed.password || parsed.hash || parsed.search) {
    throw new Error("LazyMind Cloud must use HTTPS or an explicit Loopback HTTP origin");
  }
  return parsed.origin;
}

async function ensureCloudOAuthCallbackRelay() {
  if (cloudConfiguration.oauthCallbackMode !== "localhost-relay") {
    return null;
  }
  if (cloudOAuthCallbackRelay) {
    return cloudOAuthCallbackRelay;
  }
  try {
    cloudOAuthCallbackRelay = await startCloudOAuthCallbackRelay(cloudConfiguration);
    if (cloudOAuthCallbackRelay) {
      appendStartupLog("desktop", `Cloud OAuth callback relay listening on 127.0.0.1:${cloudConfiguration.oauthCallbackPort}`);
    }
    return cloudOAuthCallbackRelay;
  } catch (error) {
    appendStartupLog("error", `failed to start Cloud OAuth callback relay: ${serializeError(error)}`);
    throw new Error("LazyMind Cloud OAuth relay is unavailable");
  }
}

async function openTrustedCloudNavigation(rawURL, purpose) {
  const origin = configuredCloudOrigin();
  if (!isTrustedCloudNavigation(rawURL, origin, purpose)) {
    throw new Error("LazyMind Cloud navigation was rejected");
  }
  await shell.openExternal(rawURL);
  return { opened: true };
}

async function openTrustedFeishuCLINavigation(rawURL) {
  if (!isTrustedFeishuCLINavigation(rawURL)) {
    throw new Error("Feishu CLI authorization navigation was rejected");
  }
  await shell.openExternal(rawURL);
  return { opened: true };
}

async function openTrustedGitHubCLINavigation(rawURL) {
  if (!isTrustedGitHubCLINavigation(rawURL)) {
    throw new Error("GitHub authorization navigation was rejected");
  }
  await shell.openExternal(rawURL);
  return { opened: true };
}

function cloudRegisterURL() {
  const locale = /^(?:en|en-US)$/i.test(cloudRegisterLocale) ? "en" : "zh";
  return new URL(`/${locale}/register`, configuredCloudOrigin()).toString();
}

function windowsDesktopIconPath() {
  if (!isWindows) {
    return undefined;
  }
  return isPackaged
    ? path.join(process.resourcesPath, "LazyMind.ico")
    : process.env.LAZYMIND_DESKTOP_WINDOWS_ICON;
}

function destroyWindowsTray() {
  if (!tray) {
    return;
  }
  tray.destroy();
  tray = undefined;
}

function ensureWindowsTray() {
  if (!isWindows || tray) {
    return;
  }
  const iconPath = windowsDesktopIconPath();
  if (!iconPath) {
    appendStartupLog("desktop", "Windows tray icon is unavailable");
    return;
  }
  try {
    tray = new Tray(iconPath);
    tray.setToolTip("LazyMind");
    tray.on("click", () => {
      void showActiveWindow();
    });
    tray.setContextMenu(Menu.buildFromTemplate([
      {
        label: "Open LazyMind",
        click: () => {
          void showActiveWindow();
        },
      },
      { type: "separator" },
      {
        label: "Exit",
        click: () => {
          void enterBackgroundMode("tray exit", { discoverable: false });
        },
      },
    ]));
  } catch (error) {
    tray = undefined;
    appendStartupLog("desktop", `could not create Windows tray icon: ${serializeError(error)}`);
  }
}

function attachManagedClose(window) {
  if (isExternalRuntimeDev) {
    return;
  }
  window.on("close", (event) => {
    if (allowWindowClose) {
      return;
    }
    event.preventDefault();
    void enterBackgroundMode("window close", { discoverable: true });
  });
}

function activeWindow() {
  if (startupWindow && !startupWindow.isDestroyed()) {
    return startupWindow;
  }
  if (mainWindow && !mainWindow.isDestroyed()) {
    return mainWindow;
  }
  return undefined;
}

function showActiveWindow() {
  windowHiddenByUser = false;
  if (isMac) {
    app.show();
    if (app.dock) {
      void app.dock.show();
    }
  }
  const window = activeWindow();
  if (!frontendOpeningAllowed && !(isWindows && window && window === startupWindow)) {
    return Promise.resolve();
  }
  if (window && !window.isDestroyed()) {
    if (window.isMinimized()) {
      window.restore();
    }
    window.show();
    window.focus();
    if (window === mainWindow) {
      startupMetricsRecorder.mark("mainWindowVisible");
    }
    return Promise.resolve();
  }

  if (windowCreationPromise) {
    return windowCreationPromise;
  }
  appendStartupLog(
    "desktop",
    runtimeProcess
      ? "opening frontend window from resident runtime"
      : "opening frontend window and starting runtime",
  );
  // Stop starting background refresh before reopening, and finish any in-flight
  // rotation before the new preload reads the renderer's old stored credentials.
  const creation = sessionWrites.catch(() => {}).then(() => createWindow());
  windowCreationPromise = creation;
  void creation
    .catch((error) => {
      if (!windowHiddenByUser && !isQuitting) {
        setStartupFailure(error);
      }
    })
    .finally(() => {
      if (windowCreationPromise === creation) {
        windowCreationPromise = undefined;
      }
      if (!windowHiddenByUser && !isQuitting && !activeWindow()) {
        void showActiveWindow();
      }
    });
  return creation;
}

function createRendererReadyWait(window) {
  let settled = false;
  let resolvePromise;
  let rejectPromise;
  const promise = new Promise((resolve, reject) => {
    resolvePromise = resolve;
    rejectPromise = reject;
  });
  const timer = setTimeout(() => {
    if (settled) return;
    settled = true;
    rejectPromise(
      new Error(`LazyMind Chat did not render within ${rendererReadyTimeoutMs / 1000} seconds`),
    );
  }, rendererReadyTimeoutMs);
  return {
    window,
    promise,
    isPending() {
      return !settled;
    },
    notify() {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolvePromise();
    },
    cancel() {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolvePromise();
    },
  };
}

function createHiddenRendererAttempt(frontendPort) {
  const window = new BrowserWindow(browserWindowOptions(false));
  attachExternalNavigationHandler(window, `${desktopFrontendOrigin(frontendPort)}/agent/chat/home`);
  mainWindow = window;
  window.once("closed", () => {
    if (mainWindow === window) {
      mainWindow = undefined;
    }
  });
  startupMetricsRecorder.mark("mainWindowCreated");
  attachManagedClose(window);
  const readyWait = createRendererReadyWait(window);
  rendererReadyWait = readyWait;
  startupMetricsRecorder.mark("frontendLoadStarted");
  const ready = Promise.all([
    window.loadURL(`${desktopFrontendOrigin(frontendPort)}/agent/chat/home`),
    readyWait.promise,
  ]);
  return {
    window,
    readyWait,
    ready,
    isPending: () => readyWait.isPending(),
    dispose: async () => {
      readyWait.cancel();
      if (rendererReadyWait === readyWait) {
        rendererReadyWait = undefined;
      }
      if (!window.isDestroyed()) {
        window.removeAllListeners("close");
        window.destroy();
      }
      if (mainWindow === window) {
        mainWindow = undefined;
      }
    },
  };
}

async function createDesktopDevWindow() {
  const window = new BrowserWindow(browserWindowOptions(false));
  attachExternalNavigationHandler(window, desktopDevRendererURL(desktopDevURL));
  mainWindow = window;
  window.once("closed", () => {
    if (mainWindow === window) {
      mainWindow = undefined;
    }
  });
  startupMetricsRecorder.mark("mainWindowCreated");
  attachManagedClose(window);
  const readyWait = createRendererReadyWait(window);
  rendererReadyWait = readyWait;
  startupMetricsRecorder.mark("frontendLoadStarted");
  appendStartupLog("desktop", `loading Desktop development renderer: ${desktopDevURL}`);
  appendStartupLog("desktop", `reusing external Local Runtime: ${externalRuntimeURL}`);
  try {
    await Promise.all([
      window.loadURL(desktopDevRendererURL(desktopDevURL)),
      readyWait.promise,
    ]);
    if (isQuitting || window.isDestroyed()) return;
    readyWait.cancel();
    if (rendererReadyWait === readyWait) rendererReadyWait = undefined;
    currentStatus = desktopDevRuntimeStatus(externalRuntimeURL);
    updateStartupState({ status: "ready", phase: "Ready", message: "Desktop development mode is ready." });
    window.show();
    window.webContents.setBackgroundThrottling(true);
    window.focus();
    appendStartupLog("desktop", "Desktop development renderer ready");
    finishStartupMetrics("success");
  } catch (error) {
    readyWait.cancel();
    if (rendererReadyWait === readyWait) rendererReadyWait = undefined;
    if (!window.isDestroyed()) window.destroy();
    if (mainWindow === window) mainWindow = undefined;
    throw error;
  }
}

async function createWindow() {
  if (isExternalRuntimeDev) {
    try {
      const saved = await runConnectorJSON(["internal", "session", "snapshot"], 3000);
      restoreDesktopNotificationSession(saved, notificationSession, desktopNotifications);
    } catch { /* Missing/expired saved session: renderer keeps the normal login path. */ }
    return createDesktopDevWindow();
  }
  try {
    const saved = await runConnectorJSON(["internal", "session", "snapshot"], 3000);
    if (saved?.ok) notificationSession.hydrate(saved.session);
  } catch { /* Older/unavailable connector: keep the normal login path. Never log credentials. */ }
  if (isQuitting || windowHiddenByUser) return;
  const nextStartupWindow = new BrowserWindow(browserWindowOptions(true));
  let latestRendererAttempt;
  startupWindow = nextStartupWindow;
  nextStartupWindow.once("closed", () => {
    if (startupWindow === nextStartupWindow) {
      startupWindow = undefined;
    }
  });
  startupMetricsRecorder.mark("startupWindowCreated");
  if (nextStartupWindow.isVisible()) {
    startupMetricsRecorder.mark("windowVisible");
  } else {
    nextStartupWindow.once("show", () => startupMetricsRecorder.mark("windowVisible"));
  }
  attachManagedClose(nextStartupWindow);
  startRuntime();
  await nextStartupWindow.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(loadingHTML())}`);
  startupMetricsRecorder.mark("startupPageLoaded");
  broadcastStartupDiagnostics();
  try {
    const status = await waitForDesktopHomeReady();
    if (isQuitting) return;
    startAgentHost(status.config.frontendPort);
    if (windowHiddenByUser || nextStartupWindow.isDestroyed()) return;
    const runtimeReadyPromise = waitForRuntimeReady();
    const readyRendererAttempt = await waitForRendererWithRuntimeRecovery({
      startAttempt: async () => {
        latestRendererAttempt = createHiddenRendererAttempt(status.config.frontendPort);
        return latestRendererAttempt;
      },
      runtimeReady: runtimeReadyPromise,
      shouldRecover: () => !isQuitting && !windowHiddenByUser && !nextStartupWindow.isDestroyed(),
      onRecovery: async (reason) => {
        appendStartupLog(
          "desktop",
          `runtime ready while frontend remained unavailable (${reason}); recreating hidden frontend window once`,
        );
        updateStartupState({
          status: "starting",
          phase: "Reloading interface",
          message: "Services are ready. Reloading LazyMind...",
          progress: null,
        });
      },
    });
    if (!readyRendererAttempt) {
      return;
    }
    latestRendererAttempt = readyRendererAttempt;
    readyRendererAttempt.readyWait.cancel();
    if (rendererReadyWait === readyRendererAttempt.readyWait) {
      rendererReadyWait = undefined;
    }
    if (isQuitting || windowHiddenByUser || readyRendererAttempt.window.isDestroyed()) {
      return;
    }
    nextStartupWindow.removeAllListeners("close");
    nextStartupWindow.hide();
    readyRendererAttempt.window.show();
    readyRendererAttempt.window.webContents.setBackgroundThrottling(true);
    startupMetricsRecorder.mark("mainWindowVisible");
    readyRendererAttempt.window.focus();
    appendStartupLog("desktop", "frontend window ready");
    nextStartupWindow.destroy();
    void runtimeReadyPromise.then(
      () => finishStartupMetrics("success"),
      (error) => {
        if (!isQuitting) {
          setStartupFailure(error);
        }
      },
    );
  } catch (error) {
    await latestRendererAttempt?.dispose();
    if (windowHiddenByUser && !isQuitting) {
      return;
    }
    setStartupFailure(error);
  }
}

ipcMain.on("lazymind:renderer-ready", (event) => {
  if (!rendererReadyWait || rendererReadyWait.window.isDestroyed()) {
    return;
  }
  if (event.sender !== rendererReadyWait.window.webContents) {
    return;
  }
  startupMetricsRecorder.mark("rendererReady");
  rendererReadyWait.notify();
});

ipcMain.handle('lazymind:collectMarkdownImages', async (event, payload) => {
  const owner = BrowserWindow.fromWebContents(event.sender);
  if (isQuitting || !isTrustedNotificationSender(event, owner, notificationFrontendOrigin())
    || typeof payload?.filename !== 'string' || payload.filename.length > 4096
    || !Array.isArray(payload.references) || payload.references.length > 32) {
    return { images: [], warnings: ['无法读取引用图片。'] };
  }
  try {
    const access = loadAccessState(localFolderAccessStatePath);
    return await collectMarkdownImages(payload.filename, payload.references, access.allowedRoots);
  } catch { return { images: [], warnings: ['引用图片读取失败，正文仍可使用。'] }; }
});

ipcMain.handle("lazymind:runtimeStatus", () => readStatus());
ipcMain.handle('lazymind:openExternal', async (event, url) => {
  const owner = BrowserWindow.fromWebContents(event.sender);
  if (isQuitting || !isTrustedNotificationSender(event, owner, notificationFrontendOrigin()) || !canOpenWebURL(url)) {
    throw new Error('EXTERNAL_NAVIGATION_REJECTED');
  }
  try { await shell.openExternal(url); }
  catch { throw new Error('EXTERNAL_BROWSER_OPEN_FAILED'); }
});
ipcMain.handle("lazymind:appVersion", () => app.getVersion());
ipcMain.handle("lazymind:agentIntegrationStatuses", async (_event, refreshInstallations, agent = "all") => {
  const result = await runAgentConnector(agent, "status", refreshInstallations === true);
  return agent === "all" || result.reason ? result : { agents: { [agent]: result } };
});
handleDesktopWork("lazymind:agentIntegrationAction", (_event, agent, action) => runAgentConnector(agent, action));
ipcMain.handle("lazymind:executorIntegrationPolicies", async (_event, provider = "all") => {
  const result = await runExecutorConnector(provider, "status");
  return provider === "all" ? result : { executors: { [provider]: result } };
});
handleDesktopWork("lazymind:executorIntegrationAction", (_event, provider, action) => runExecutorConnector(provider, action));
ipcMain.handle("lazymind:ankiIntegrationStatus", async () => {
  const candidates = isMac
    ? ["/Applications/Anki.app", path.join(app.getPath("home"), "Applications", "Anki.app")]
    : isWindows
      ? [path.join(process.env.LOCALAPPDATA || "", "Programs", "Anki", "anki.exe"), path.join(process.env.PROGRAMFILES || "", "Anki", "anki.exe")]
      : ["/usr/bin/anki", "/usr/local/bin/anki"];
  const executablePath = candidates.find((candidate) => candidate && fs.existsSync(candidate)) || "";
  return { installed: Boolean(executablePath), executable_path: executablePath, addon_code: "2055492159" };
});
ipcMain.handle("lazymind:openAnki", async () => {
  const candidates = isMac
    ? ["/Applications/Anki.app", path.join(app.getPath("home"), "Applications", "Anki.app")]
    : isWindows
      ? [path.join(process.env.LOCALAPPDATA || "", "Programs", "Anki", "anki.exe"), path.join(process.env.PROGRAMFILES || "", "Anki", "anki.exe")]
      : ["/usr/bin/anki", "/usr/local/bin/anki"];
  const target = candidates.find((candidate) => candidate && fs.existsSync(candidate));
  if (!target) {
    await shell.openExternal("https://apps.ankiweb.net/");
    return { opened: false, download_page: true };
  }
  if (isMac) await shell.openPath(target);
  else spawn(target, [], { detached: true, stdio: "ignore", windowsHide: isWindows }).unref();
  return { opened: true };
});
ipcMain.handle("lazymind:agentExecutableBindings", () => readAgentBindings());
handleDesktopWork("lazymind:agentExecutableBind", (_event, target, executablePath) => runAgentBinding(target, "set", executablePath));
handleDesktopWork("lazymind:agentExecutableClear", (_event, target) => runAgentBinding(target, "clear"));
const browserPreferencePath = path.join(app.getPath("userData"), "browser-preference.json");
let browserEngine = "builtin";
try {
  if (JSON.parse(fs.readFileSync(browserPreferencePath, "utf8")).engine === "edge") browserEngine = "edge";
} catch {}
const managedBrowser = new BrowserConnection({
  WebSocket,
  fetch: (...args) => net.fetch(...args),
  version: app.getVersion(),
  browserVersion: process.versions.chrome,
  onError: (error) => appendStartupLog("browser", error.message),
  createController: async (serverURL, userID) => {
    const root = isPackaged
      ? path.join(process.resourcesPath, "browser-controller")
      : path.join(repoRoot, "browser-extension");
    const { BrowserController, BrowserRecorder, captureCurrentPage } = await loadBrowserController(root);
    const partition = profilePartition(serverURL, userID);
    const adapter = browserEngine === "edge"
      ? createEdgeAdapter({ profileDir: path.join(app.getPath("userData"), "edge-profiles", partition.slice(8)) })
      : createBrowserAdapter({ BrowserWindow, session, partition });
    const controller = new BrowserController(adapter);
    const recorder = new BrowserRecorder(adapter);
    browserRecorders.add(recorder);
    return {
      browserName: browserEngine === "edge" ? "Microsoft Edge" : "LazyMind Browser",
      browserVersion: browserEngine === "edge" ? "" : process.versions.chrome,
      dispatch: async (action, payload) => {
        assertDesktopUpdateAdmission(); desktopUpdateWork++;
        try { return await (action.startsWith("recording_") ? recorder.dispatch(action, payload)
          : action === "capture_current_page" ? captureCurrentPage(payload, adapter) : controller.dispatch(action, payload)); }
        finally { desktopUpdateWork--; }
      },
      dispose: async () => { await recorder.dispose(); browserRecorders.delete(recorder); await adapter.dispose(); },
    };
  },
});
function assertBrowserIPC(event) {
  if (!mainWindow || event.sender !== mainWindow.webContents || event.senderFrame !== event.sender.mainFrame) {
    throw new Error("Browser control is only available from the LazyMind main window");
  }
}
const invokeUpdateHelper = createUpdateHelperClient({
  helperPath: path.join(runtimeResourcesRoot, "bin", isWindows ? "lazymind-update-helper.exe" : "lazymind-update-helper"),
  report: message => appendStartupLog("update", message),
});
const updateInstallerOptions = { currentVersion: app.getVersion(), isPackaged: app.isPackaged,
  resourcesPath: process.resourcesPath, setQuitting: (value) => { isQuitting = value; allowWindowClose = value; }, quit: () => app.quit() };
const nativeUpdateInstaller = unsignedTestProfile
  ? require("./unsigned-test-installer").createUnsignedTestInstaller({ ...updateInstallerOptions, profile: unsignedTestProfile })
  : createNativeUpdateInstaller(updateInstallerOptions);
const updateRuntime = createUpdateRuntimeClient({
  runSidecar,
  maintenanceActive: () => Boolean(runtimeRestartPromise) || runtimeResetCount > 0,
  localWork: () => desktopUpdateWork + Number(Boolean(runtimeRestartPromise)) + Number(inputRecorder.isActive()) + Number(Boolean(nativeRecording?.isActive()))
    + [...browserRecorders].reduce((sum, recorder) => sum + recorder.sessions.size, 0),
  setAdmission: (value) => { desktopUpdateAdmission = value; },
  stopAuxiliary: async () => {
    runtimeStopping = true;
    await agentRecovery.stop();
    clearTimeout(agentHostRestartTimer); clearTimeout(agentHostStableTimer);
    agentHostRestartTimer = undefined; agentHostStableTimer = undefined;
    await managedBrowser.clear();
    // The ready sidecar is a status monitor, not the service supervisor. Close
    // it before the strict process census to avoid waiting for its own marker.
    await Promise.all([
      stopDesktopUpdateChild(agentHostProcess, agent => agent.stdin.end()),
      stopDesktopUpdateChild(runtimeProcess),
    ]);
  },
  verifyStartup: async () => {
    const status = await waitForRuntimeReady();
    if (status.overallStatus !== "ready" || !status.ownerMatched) throw Object.assign(new Error("update_startup_failed"), { code: "update_startup_failed" });
    const config = await invokeUpdateHelper("config");
    if (config.status !== "enabled") throw Object.assign(new Error("build_identity_mismatch"), { code: "build_identity_mismatch" });
    return { configuration: config.config, local: await readRuntimeUpdateState(runSidecar, process.getSystemVersion()) };
  },
});
const desktopUpdater = createDesktopUpdater({
  deferInstallIntent: isPackaged,
  currentVersion: app.getVersion(),
  downloadIntent: createDownloadIntentStore(path.join(app.getPath("userData"), "update-download-intent.json")),
  installIntent: isPackaged ? createCLIInstallIntentStore(path.join(app.getPath("userData"), "update-install-intent.json"), {
    invokeSync: (action, tx) => require("node:child_process").execFileSync(sidecarPath,
      sidecarArgs("update-bootstrap", ["--action", action, ...(tx ? ["--transaction-id", tx] : [])]),
      { env: sidecarEnv(), encoding: "utf8", timeout: 180_000, maxBuffer: 1024 * 1024, windowsHide: isWindows }),
    invoke: (action, tx, epoch, selected, taskWaitExpired) => runSidecar("update-bootstrap",
      ["--action", action, "--transaction-id", tx, ...(epoch ? ["--epoch", String(epoch)] : []),
        ...(selected ? ["--selected-release-id", selected] : []), ...(taskWaitExpired ? ["--task-wait-expired"] : [])], { timeout: 180_000 }),
  }) : createInstallIntentStore(path.join(app.getPath("userData"), "update-install-intent.json")),
  nativeInstaller: nativeUpdateInstaller, runtime: updateRuntime,
  invokeHelper: invokeUpdateHelper,
  readDeveloperScope: () => desktopNotifications.updateDeveloperScope(),
  readLocalState: () => readRuntimeUpdateState(runSidecar, process.getSystemVersion()),
  revealPackage: (file) => shell.showItemInFolder(file),
  report: (reason) => appendStartupLog("update", reason),
});
registerUpdateIPC({ ipcMain, updater: { ...desktopUpdater, install: (...args) => {
  if (componentRefreshLease) throw Object.assign(new Error("runtime restart in progress"), { code: "tasks_active" });
  return desktopUpdater.install(...args);
} },
  authorize: (event) => isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin()),
});
desktopUpdater.subscribe((state) => sendUpdateState(mainWindow, notificationFrontendOrigin(), state));
app.on("will-quit", () => desktopUpdater.dispose());
ipcMain.handle("lazymind:workflowAskDraft", (event, scope, answers) => {
  if (!isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin())) {
    throw new Error("Workflow question draft is unavailable");
  }
  const { accessWorkflowAskDraft } = require("./workflow-ask-draft");
  return accessWorkflowAskDraft(path.join(app.getPath("userData"), "workflow-ask-drafts"), scope, answers);
});
let nativeRecordingOwner = null;
const nativeRecording = process.platform === "darwin" ? createRecordingHelper({
  source: app.isPackaged ? path.join(process.resourcesPath, "recording-helper", "LazyMind Recorder.app") : path.resolve(__dirname, "../../build/recording-helper/LazyMind Recorder.app"),
  root: path.join(app.getPath("appData"), "LazyMind", "recording-helper"),
  onEvent: (message) => { if (nativeRecordingOwner && !nativeRecordingOwner.isDestroyed()) nativeRecordingOwner.send("lazymind:recordingNativeEvent", message); },
  log: (stage, message) => appendStartupLog("recording-helper", `${stage}: ${message}`),
}) : null;
handleDesktopWork("lazymind:recordingNativeStart", async (event) => {
  assertBrowserIPC(event);
  if (!nativeRecording) throw new Error("recording-helper-unavailable");
  nativeRecordingOwner = event.sender;
  const result = await nativeRecording.start();
  if (event.sender.isDestroyed() || event.sender !== mainWindow?.webContents) { nativeRecording.dispose(); throw new Error("recording-cancelled"); }
  return result;
});
ipcMain.handle("lazymind:recordingNativeStop", (event, id) => { assertBrowserIPC(event); return nativeRecording?.stop(id); });
ipcMain.handle("lazymind:recordingNativeCancel", (event) => { assertBrowserIPC(event); return nativeRecording?.cancel(); });
ipcMain.handle("lazymind:recordingNativeSettings", (event) => { assertBrowserIPC(event); return nativeRecording?.settings(); });
const inputRecorder = createInputRecorder({
  spawn: () => utilityProcess.fork(path.join(__dirname, "input-recording-worker.js"), [], { stdio: "ignore", serviceName: "LazyMind Skill Recording" }),
});
ipcMain.handle("lazymind:recordingInputPermission", (event) => {
  assertBrowserIPC(event);
  return { granted: process.platform !== "darwin" || systemPreferences.isTrustedAccessibilityClient(true) };
});
ipcMain.handle("lazymind:recordingInputSettings", (event) => {
  assertBrowserIPC(event);
  if (process.platform === "darwin") return shell.openExternal("x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility");
});
handleDesktopWork("lazymind:recordingInputStart", (event, startedAt) => {
  assertBrowserIPC(event);
  if (process.platform === "darwin" && !systemPreferences.isTrustedAccessibilityClient(false)) throw new Error("recording-input-permission");
  return inputRecorder.start(startedAt);
});
ipcMain.handle("lazymind:recordingInputStop", (event, id) => { assertBrowserIPC(event); return inputRecorder.stop(id); });
ipcMain.handle("lazymind:recordingInputCancel", (event, id) => { assertBrowserIPC(event); inputRecorder.cancelSession(id); });
app.on("web-contents-created", (_event, contents) => {
  const cancel = () => { if (mainWindow?.webContents === contents) { inputRecorder.cancel(); nativeRecording?.dispose(); } };
  contents.on("did-start-navigation", (_event, _url, isInPlace, isMainFrame) => { if (isMainFrame && !isInPlace) cancel(); });
  contents.on("render-process-gone", cancel);
  // Keep identity independently of mainWindow, which may be cleared by its close handler first.
  contents.on("destroyed", () => { if (nativeRecordingOwner === contents) { nativeRecording?.dispose(); nativeRecordingOwner = null; } if (recordingOwner === contents) { inputRecorder.cancel(); recordingOwner = null; } });
});
let recordingOwner = null;
app.on("before-quit", () => { inputRecorder.cancel(); nativeRecording?.dispose(); });
let browserSessionUpdate = Promise.resolve();
const browserStatus = () => ({ ...managedBrowser.status(), engine: browserEngine, edgeAvailable: Boolean(findEdge()) });
handleDesktopWork("lazymind:browserSessionSet", (event, value) => {
  assertBrowserIPC(event);
  browserSessionUpdate = browserSessionUpdate.catch(() => {}).then(() => managedBrowser.setSession(value));
  return browserSessionUpdate;
});
ipcMain.handle("lazymind:browserStatus", (event) => {
  assertBrowserIPC(event);
  return browserStatus();
});
handleDesktopWork("lazymind:browserSelect", (event, engine) => {
  assertBrowserIPC(event);
  browserSessionUpdate = browserSessionUpdate.catch(() => {}).then(async () => {
    if (!["builtin", "edge"].includes(engine)) throw new Error("Unsupported browser");
    if (engine === "edge" && !findEdge()) throw new Error("Microsoft Edge is not installed");
    if (engine !== browserEngine) {
      fs.mkdirSync(path.dirname(browserPreferencePath), { recursive: true });
      fs.writeFileSync(browserPreferencePath, JSON.stringify({ engine }), { mode: 0o600 });
      const auth = managedBrowser.auth;
      await managedBrowser.clear();
      browserEngine = engine;
      if (auth) await managedBrowser.setSession(auth);
    }
    return browserStatus();
  });
  return browserSessionUpdate;
});
handleDesktopWork("lazymind:browserOpen", async (event, url) => {
  assertBrowserIPC(event);
  await browserSessionUpdate;
  return managedBrowser.open(url);
});
app.on("will-quit", () => { void managedBrowser.clear(); });

registerNotificationSettingsIPC({
  ipcMain,
  shell,
  isTrustedSender: (event) => !isQuitting && isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin()),
});
ipcMain.handle("lazymind:assistantSessionSet", async (event, value) => {
  if (isQuitting || !isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin())) {
    throw new Error("DESKTOP_SESSION_UNAVAILABLE");
  }
  value = notificationSession.restore(value) || value;
  const recoveryIdentity = JSON.stringify([value?.server_url, value?.username, value?.tenant_id]);
  const switching = recoverySessionIdentity !== undefined && recoveryIdentity !== recoverySessionIdentity;
  recoverySessionIdentity = recoveryIdentity;
  notificationRenewalCandidate = undefined;
  notificationSession.remember(value);
  const revision = ++notificationSessionRevision;
  desktopNotifications.suspendSession(switching ? undefined : value);
  let result;
  try {
    result = await (sessionWrites = sessionWrites.catch(() => {}).then(async () => {
      if (switching) await agentRecovery.stop();
      return runConnectorJSON(["internal", "session", "set"], agentConnectorActionTimeoutMs, value, { useRuntimeRoot: true });
    }));
  } catch (error) {
    if (revision === notificationSessionRevision) {
      notificationSession.clear();
      desktopNotifications.clearSession();
    }
    throw error;
  }
  if (revision === notificationSessionRevision && !isQuitting
    && isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin())) {
    void desktopNotifications.setSession(value);
    agentRecovery.start();
  }
  return result;
});
ipcMain.handle("lazymind:assistantSessionClear", async (event, request) => {
  if (isQuitting || !isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin())) {
    throw new Error("DESKTOP_SESSION_UNAVAILABLE");
  }
  if (!request?.expected_session?.server_url || !request.expected_session.access_token || !request.expected_session.refresh_token) {
    throw new Error("DESKTOP_SESSION_INVALID");
  }
  const expected = request.expected_session;
  const remembered = notificationSession.restore(expected);
  const matches = remembered && (request.allow_renewed || remembered.access_token === expected.access_token && remembered.refresh_token === expected.refresh_token);
  const revision = matches ? ++notificationSessionRevision : notificationSessionRevision;
  if (matches && desktopNotifications.hasSession) desktopNotifications.suspendSession();
  const stopping = matches ? agentRecovery.stop() : Promise.resolve();
  const result = await (sessionWrites = sessionWrites.catch(() => {}).then(() =>
    runConnectorJSON(["internal", "session", "clear-if-current"], agentConnectorActionTimeoutMs, request)));
  await stopping;
  // Disk cleanup is conditional and idempotent. A parallel clear may already
  // have removed the file; this matching memory session still needs to expire.
  if (matches && revision === notificationSessionRevision) {
    notificationSessionRevision += 1;
    recoverySessionIdentity = undefined;
    notificationRenewalCandidate = undefined;
    notificationSession.clear();
    desktopNotifications.clearSession();
    await agentRecovery.stop();
  }
  return result;
});

ipcMain.on("lazymind:notificationSessionRestore", (event, value) => {
  // Synchronous, memory-only lookup runs in preload before application code.
  // It never waits for disk/network or exposes credentials to a different frame.
  event.returnValue = !isQuitting && isTrustedNotificationSender(event, mainWindow, notificationFrontendOrigin())
    ? notificationSession.restore(value) : null;
});
handleDesktopWork("lazymind:restartRuntime", async (_event, options) => {
  return restartRuntimeAfterFolderAccessChange({ reload: options?.reload !== false });
});
handleDesktopWork("lazymind:resetRuntime", async (_event, scope = "kb") => {
  runtimeResetCount++;
  try {
    await runSidecar("reset", ["--scope", scope]);
    return await readStatus();
  } finally { runtimeResetCount--; }
});
ipcMain.handle("lazymind:openLogsDir", async () => {
  try {
    await readStatus();
  } catch {
    // Keep diagnostics usable even when the sidecar cannot start.
  }
  const target = currentRuntimeLogsDir() || desktopLogsDir;
  fs.mkdirSync(target, { recursive: true });
  await shell.openPath(target);
});
ipcMain.handle("lazymind:openDataDir", async () => {
  await readStatus();
  const target = currentDataDir();
  if (!target) {
    throw new Error("LazyMind runtime data directory is not available");
  }
  fs.mkdirSync(target, { recursive: true });
  await shell.openPath(target);
});
ipcMain.handle("lazymind:openBrowserExtensionDir", async () => {
  await readStatus();
  const runtimeRoot = currentRuntimeRoot();
  if (!runtimeRoot) {
    throw new Error("LazyMind runtime root is not available");
  }
  const target = path.join(runtimeRoot, "deps", "browser-extension");
  const manifest = path.join(target, "manifest.json");
  const info = await fs.promises.stat(manifest).catch(() => null);
  if (!info?.isFile()) {
    throw new Error("LazyMind Browser extension is not installed");
  }
  await shell.openPath(target);
  return { ok: true, path: target };
});
ipcMain.handle("lazymind:localFolderAccessStatus", () => localFolderAccessSnapshot());
handleDesktopWork("lazymind:chooseLocalDiscoveryRoots", async () => {
  const isChinese = app.getLocale().toLowerCase().startsWith("zh");
  const previous = loadAccessState(localFolderAccessStatePath);
  const consent = await dialog.showMessageBox(activeWindow(), {
    type: "question",
    title: isChinese ? "允许查找推荐目录" : "Allow recommended folder discovery",
    message: isChinese
      ? "是否允许 LazyMind 在你随后选择的位置中查找可接入目录？"
      : "Allow LazyMind to look for folders you can connect inside the locations you choose next?",
    detail: isChinese
      ? "查找会限制递归深度和耗时，只识别 Cursor、Codex 等已知目录；所选父目录不会加入 allowed_roots，也不会读取或同步文件内容。桌面、文档、下载及媒体目录会被跳过。"
      : "Discovery is bounded by depth and time and only recognizes known locations such as Cursor and Codex folders. Parent locations are not added to allowed_roots, and file contents are not read or synced. Desktop, Documents, Downloads, and media folders are skipped.",
    buttons: [isChinese ? "继续选择" : "Choose locations", isChinese ? "取消" : "Cancel"],
    defaultId: 0,
    cancelId: 1,
    noLink: true,
  });
  if (consent.response !== 0) {
    const saved = saveAccessState(localFolderAccessStatePath, {
      ...previous,
      discoveryConsentGranted: false,
    });
    return { ...saved, available: true, canceled: true };
  }
  const result = await dialog.showOpenDialog(activeWindow(), {
    title: isChinese ? "选择用于查找推荐目录的位置" : "Choose locations to search",
    message: isChinese
      ? "可一次选择多个位置。LazyMind 只会在这些位置查找可接入目录。"
      : "You can choose multiple locations. LazyMind only searches them for folders you can connect.",
    defaultPath: app.getPath("home"),
    buttonLabel: isChinese ? "允许查找" : "Allow search",
    properties: ["openDirectory", "multiSelections"],
  });
  if (result.canceled || result.filePaths.length === 0) {
    const saved = saveAccessState(localFolderAccessStatePath, {
      ...previous,
      discoveryConsentGranted: false,
    });
    return { ...saved, available: true, canceled: true };
  }
  const excludedRoots = localFolderDiscoveryExcludedRoots();
  const discoveryRoots = resolveExistingDirectories(
    collapseRoots([
      ...previous.discoveryRoots,
      ...result.filePaths,
    ]).filter((candidate) =>
      !excludedRoots.some((excludedRoot) => containsPath(excludedRoot, candidate))),
  );
  const saved = saveAccessState(localFolderAccessStatePath, {
    ...previous,
    discoveryConsentGranted: true,
    discoveryRoots,
  });
  return { ...saved, available: true, canceled: false };
});
handleDesktopWork("lazymind:discoverLocalFolders", async () => {
  const access = loadAccessState(localFolderAccessStatePath);
  if (!access.discoveryConsentGranted || access.discoveryRoots.length === 0) {
    return {
      ...access,
      available: true,
      items: [],
      scannedEntries: 0,
      truncated: false,
      stoppedReason: "not_authorized",
      durationMs: 0,
    };
  }
  const result = await discoverRecommendedFolders({
    roots: access.discoveryRoots,
    cursorWorkspaceStorageRoots: [cursorWorkspaceStorageRoot],
    excludedRoots: localFolderDiscoveryExcludedRoots(),
  });
  return { ...access, available: true, ...result };
});
handleDesktopWork("lazymind:authorizeLocalFolders", async (_event, requestedPaths) => {
  const pathsToAuthorize = Array.isArray(requestedPaths) ? requestedPaths : [];
  if (pathsToAuthorize.length === 0) {
    return { granted: true, addedRoots: [], ...localFolderAccessSnapshot() };
  }

  const status = await readStatus();
  const previous = loadAccessState(localFolderAccessStatePath);
  const resolved = collapseRoots(
    pathsToAuthorize.map((folderPath) =>
      resolveRequestedLocalFolder(folderPath, status, previous)),
  );
  const existing = collapseRoots([
    ...runtimeAllowedRoots(status),
    ...previous.allowedRoots,
  ]);
  const addedRoots = resolved.filter((candidate) =>
    !existing.some((root) => containsPath(root, candidate)));
  if (addedRoots.length === 0) {
    return { granted: true, addedRoots: [], ...localFolderAccessSnapshot() };
  }

  const allowedRoots = await replaceFileWatcherAllowedRoots(status, [
    ...runtimeAllowedRoots(status),
    ...previous.allowedRoots,
    ...addedRoots,
  ]);
  try {
    const saved = saveAccessState(localFolderAccessStatePath, {
      ...previous,
      allowedRoots,
    });
    return { granted: true, canceled: false, addedRoots, ...saved, available: true };
  } catch (error) {
    try {
      await replaceFileWatcherAllowedRoots(status, [
        ...runtimeAllowedRoots(status),
        ...previous.allowedRoots,
      ]);
    } catch (rollbackError) {
      appendStartupLog("error", `failed to restore local folder access after persistence failure: ${serializeError(rollbackError)}`);
    }
    throw error;
  }
});
handleDesktopWork("lazymind:selectFolder", async () => {
  const result = await dialog.showOpenDialog(activeWindow(), { properties: ["openDirectory"] });
  return result.canceled ? null : result.filePaths[0];
});
async function resolveLocalWorkspaceDirectory(selectedPath) {
  try {
    const canonicalPath = await fs.promises.realpath(selectedPath);
    const info = await fs.promises.stat(canonicalPath);
    if (!info.isDirectory()) throw new Error("not a directory");
    return { canonicalPath, proof: `${String(info.dev)}:${String(info.ino)}` };
  } catch {
    throw Object.assign(new Error("Selected workspace is unavailable"), {
      code: "LOCAL_WORKSPACE_PATH_INVALID",
    });
  }
}
async function desktopWorkspaceRuntime() {
  const status = await readStatus();
  const localProxy = status?.config?.localProxy || status?.config?.LocalProxy || {};
  const proxyPort = Number(localProxy.port || localProxy.Port || 0);
  const corePort = Number(localProxy.coreHostPort || localProxy.CoreHostPort || 0);
  if (!proxyPort || !corePort) throw new Error("Desktop runtime workspace service is unavailable");
  const response = await fetch(`http://127.0.0.1:${proxyPort}/_local/admin-session`, { method: "POST" });
  if (!response.ok) throw new Error("Desktop session is unavailable");
  const session = await response.json();
  const userId = String(session.userId || session.username || "").trim();
  if (!userId) throw new Error("Desktop session identity is unavailable");
  return { corePort, session, userId };
}
handleDesktopWork("lazymind:selectLocalWorkspace", async (event) => {
  const result = await dialog.showOpenDialog(activeWindow(), {
    title: "选择本地工作区",
    buttonLabel: "选择",
    properties: ["openDirectory"],
  });
  if (result.canceled || result.filePaths.length !== 1) {
    return { canceled: true };
  }
  const { canonicalPath, proof } = await resolveLocalWorkspaceDirectory(result.filePaths[0]);
  const { userId } = await desktopWorkspaceRuntime();
  const selectionToken = randomBytes(32).toString("base64url");
  const expiresAt = Date.now() + 5 * 60 * 1000;
  localWorkspaceCandidates.set(selectionToken, {
    canonicalPath,
    displayName: path.basename(canonicalPath),
    proof,
    userId,
    webContentsId: event.sender.id,
    expiresAt,
  });
  for (const [token, candidate] of localWorkspaceCandidates) {
    if (candidate.expiresAt <= Date.now()) localWorkspaceCandidates.delete(token);
  }
  return {
    canceled: false,
    selection_token: selectionToken,
    display_name: path.basename(canonicalPath),
    path: canonicalPath,
    expires_in_seconds: 300,
  };
});
handleDesktopWork("lazymind:reauthorizeLocalWorkspace", async (event, workspaceId) => {
  const workspace_id = String(workspaceId || "").trim();
  if (!workspace_id || workspace_id.length > 128) {
    throw Object.assign(new Error("Invalid workspace"), {
      code: "LOCAL_WORKSPACE_SELECTION_INVALID",
    });
  }
  const { corePort, session: localSession, userId } = await desktopWorkspaceRuntime();
  const response = await fetch(
    `http://127.0.0.1:${corePort}/internal/local-workspaces/${encodeURIComponent(workspace_id)}:select`,
    {
      method: "POST",
      headers: {
        "X-User-Id": userId,
        "X-User-Name": String(localSession.username || userId),
        "X-LazyMind-Local-Workspace-Token": ownerToken,
      },
    },
  );
  const responseBody = await response.json().catch(() => ({}));
  const data = responseBody?.data || {};
  if (!response.ok || responseBody?.code !== 0 || !data.canonical_path) {
    throw Object.assign(new Error("Workspace reauthorization is unavailable"), {
      code: "LOCAL_WORKSPACE_PATH_INVALID",
    });
  }
  const selected = await dialog.showOpenDialog(activeWindow(), {
    title: "重新授权本地工作区",
    buttonLabel: "重新授权",
    defaultPath: data.canonical_path,
    properties: ["openDirectory"],
  });
  if (selected.canceled || selected.filePaths.length !== 1) return { canceled: true };
  const { canonicalPath, proof } = await resolveLocalWorkspaceDirectory(selected.filePaths[0]);
  const storedDirectory = await resolveLocalWorkspaceDirectory(data.canonical_path);
  if (proof !== storedDirectory.proof) {
    throw Object.assign(new Error("Selected workspace is unavailable"), {
      code: "LOCAL_WORKSPACE_PATH_INVALID",
    });
  }
  const selectionToken = randomBytes(32).toString("base64url");
  localWorkspaceCandidates.set(selectionToken, {
    canonicalPath,
    displayName: String(data.display_name || path.basename(canonicalPath)),
    proof,
    userId,
    webContentsId: event.sender.id,
    expiresAt: Date.now() + 5 * 60 * 1000,
  });
  return {
    canceled: false,
    selection_token: selectionToken,
    display_name: String(data.display_name || path.basename(canonicalPath)),
    path: canonicalPath,
    expires_in_seconds: 300,
  };
});
handleDesktopWork("lazymind:authorizeLocalWorkspace", async (event, selectionToken) => {
  const selection_token = String(selectionToken || "").trim();
  const candidate = localWorkspaceCandidates.get(selection_token);
  if (!candidate || selection_token.length > 128 || candidate.webContentsId !== event.sender.id) {
    throw Object.assign(new Error("Invalid folder selection"), {
      code: "LOCAL_WORKSPACE_SELECTION_INVALID",
    });
  }
  localWorkspaceCandidates.delete(selection_token);
  if (candidate.expiresAt <= Date.now()) {
    throw Object.assign(new Error("Folder selection expired"), {
      code: "LOCAL_WORKSPACE_SELECTION_EXPIRED",
    });
  }
  const { canonicalPath, proof } = await resolveLocalWorkspaceDirectory(candidate.canonicalPath);
  if (canonicalPath !== candidate.canonicalPath || proof !== candidate.proof) {
    throw Object.assign(new Error("Selected workspace is unavailable"), {
      code: "LOCAL_WORKSPACE_PATH_INVALID",
    });
  }
  const { corePort, session: localSession, userId } = await desktopWorkspaceRuntime();
  if (candidate.userId !== userId) {
    throw Object.assign(new Error("Invalid folder selection"), {
      code: "LOCAL_WORKSPACE_SELECTION_INVALID",
    });
  }
  const response = await fetch(`http://127.0.0.1:${corePort}/internal/local-workspaces`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-User-Id": userId,
      "X-User-Name": String(localSession.username || userId),
      "X-LazyMind-Local-Workspace-Token": ownerToken,
    },
    body: JSON.stringify({
      display_name: candidate.displayName,
      canonical_path: canonicalPath,
      source: "desktop",
    }),
  });
  const responseBody = await response.json().catch(() => ({}));
  if (!response.ok || responseBody?.code !== 0 || !responseBody?.data?.workspace_id) {
    throw new Error("Desktop workspace authorization failed");
  }
  return responseBody.data;
});
ipcMain.handle("lazymind:obsidianConfigStatus", () => obsidianConfigSnapshot());
handleDesktopWork("lazymind:selectObsidianRoot", async () => {
  const result = await dialog.showOpenDialog(activeWindow(), {
    title: "选择 Obsidian 扫描根目录",
    properties: ["openDirectory"],
  });
  if (result.canceled || result.filePaths.length === 0) {
    return { ...obsidianConfigSnapshot(), canceled: true };
  }

  const [root] = resolveExistingDirectories([result.filePaths[0]]);
  saveObsidianConfig(obsidianConfigPath, root);
  return { ...obsidianConfigSnapshot(), canceled: false };
});
handleDesktopWork("lazymind:clearObsidianRoot", async () => {
  clearObsidianConfig(obsidianConfigPath);
  await restartRuntimeAfterFolderAccessChange();
  return obsidianConfigSnapshot();
});
ipcMain.handle("lazymind:selectExecutable", async (_event, target = "") => {
  const agentExecutable = agentBindingTargets.has(target);
  const result = await dialog.showOpenDialog(activeWindow(), {
    properties: ["openFile"],
    filters: process.platform === "win32"
      ? [agentExecutable
        ? { name: "Agent executable", extensions: ["exe", "cmd", "bat"] }
        : { name: "FFmpeg", extensions: ["exe"] }]
      : [{ name: "Executable", extensions: ["*"] }],
  });
  return result.canceled ? null : result.filePaths[0];
});
ipcMain.handle("lazymind:startupDiagnostics", () => startupDiagnosticsSnapshot());
ipcMain.handle("lazymind:copyStartupLogs", () => {
  const text = startupLogEntries
    .map((entry) => `[${entry.ts}] [${entry.source}] ${entry.text}`)
    .join("\n");
  clipboard.writeText(text);
  return true;
});
ipcMain.handle("lazymind:openCloudLogin", async (_event, url) => {
  return openTrustedCloudNavigation(String(url || ""), "login");
});
ipcMain.handle("lazymind:openManagedProviderAuthorization", async (_event, url) => {
	await ensureCloudOAuthCallbackRelay();
  return openTrustedCloudNavigation(String(url || ""), "provider-authorization");
});
ipcMain.handle("lazymind:openFeishuCLIAuthorization", async (_event, url) => {
  return openTrustedFeishuCLINavigation(String(url || ""));
});
ipcMain.handle("lazymind:openGitHubCLIAuthorization", async (_event, url) => {
  return openTrustedGitHubCLINavigation(String(url || ""));
});
ipcMain.handle("lazymind:openCloudRegister", async () => {
  const url = cloudRegisterURL();
  return openTrustedCloudNavigation(url, "register");
});
ipcMain.handle("lazymind:openCloudTokenPlan", async (_event, url) => {
  return openTrustedCloudNavigation(String(url || ""), "token-plan");
});
function safeArtifactFilename(name) {
  const base = path.basename(String(name || "").replace(/[\\/]/g, "_").trim());
  return base || "download";
}

function uniqueFilePath(dir, filename) {
  const safe = safeArtifactFilename(filename);
  const ext = path.extname(safe);
  const stem = path.basename(safe, ext);
  let dest = path.join(dir, safe);
  let index = 1;
  while (fs.existsSync(dest)) {
    dest = path.join(dir, `${stem} (${index})${ext}`);
    index += 1;
  }
  return dest;
}

function toNodeBuffer(data) {
  if (data == null) {
    return null;
  }
  if (Buffer.isBuffer(data)) {
    return data;
  }
  if (data instanceof Uint8Array) {
    return Buffer.from(data);
  }
  if (data instanceof ArrayBuffer) {
    return Buffer.from(data);
  }
  return null;
}

function artifactSearchRoots() {
  const roots = [];
  const dataDir = currentDataDir();
  if (dataDir) {
    roots.push(dataDir);
  }
  const composeDataDir = repoRoot ? path.join(repoRoot, "data") : "";
  if (composeDataDir && composeDataDir !== dataDir) {
    roots.push(composeDataDir);
  }
  return roots;
}

async function resolveExistingArtifactPath(source) {
  try {
    await readStatus();
  } catch {
    // Keep local-file actions usable even when status refresh fails.
  }
  for (const root of artifactSearchRoots()) {
    const localPath = resolveRuntimeLocalFile(root, source);
    if (!localPath) {
      continue;
    }
    try {
      const info = await fs.promises.stat(localPath);
      if (info.isFile()) {
        return localPath;
      }
    } catch {
      // Try the next known data root.
    }
  }
  return "";
}

async function materializeArtifactFile(payload, destPath) {
  const buffer = toNodeBuffer(payload?.data);
  if (buffer) {
    await fs.promises.mkdir(path.dirname(destPath), { recursive: true });
    await fs.promises.writeFile(destPath, buffer);
    return destPath;
  }
  const source = String(payload?.source || "").trim();
  const localPath = await resolveExistingArtifactPath(source);
  if (localPath) {
    if (path.resolve(localPath) === path.resolve(destPath)) {
      return destPath;
    }
    await fs.promises.mkdir(path.dirname(destPath), { recursive: true });
    await fs.promises.copyFile(localPath, destPath);
    return destPath;
  }
  if (!/^https?:\/\//i.test(source)) {
    throw new Error("Artifact file is not available locally");
  }
  const response = await net.fetch(source);
  if (!response.ok) {
    throw new Error(`Failed to download artifact file (${response.status})`);
  }
  const bytes = Buffer.from(await response.arrayBuffer());
  await fs.promises.mkdir(path.dirname(destPath), { recursive: true });
  await fs.promises.writeFile(destPath, bytes);
  return destPath;
}

ipcMain.handle("lazymind:localFileAction", (_event, payload) => localFileAction(payload, shell));
ipcMain.handle("lazymind:openChatExternal", (_event, url) => openChatExternal(url, shell));

ipcMain.handle("lazymind:showItemInFolder", async (_event, payload) => {
  if (payload?.directoryEntry) {
    return revealDirectoryFile(payload.directoryEntry, {
      showItemInFolder: value => shell.showItemInFolder(value),
      lookup: async ({ directoryId, entryId }) => {
        const { corePort, userId } = await desktopWorkspaceRuntime();
        const response = await fetch(`http://127.0.0.1:${corePort}/document-directories/${encodeURIComponent(directoryId)}/entries/${encodeURIComponent(entryId)}/local-file?metadata_only=true`, {
          headers: { "X-User-Id": userId }, signal: AbortSignal.timeout(30_000),
        });
        const result = await response.json();
        if (!response.ok || result.code !== 0) throw new Error("Directory file is unavailable");
        return result.data;
      },
    });
  }
  const source = typeof payload === "string" ? payload : String(payload?.source || "");
  const localPath = await resolveExistingArtifactPath(source);
  if (localPath) {
    shell.showItemInFolder(localPath);
    return { ok: true, path: localPath };
  }
  const dest = path.join(
    app.getPath("temp"),
    "lazymind-artifacts",
    safeArtifactFilename(typeof payload === "object" ? payload?.filename : ""),
  );
  await materializeArtifactFile(payload, dest);
  shell.showItemInFolder(dest);
  return { ok: true, path: dest };
});

handleDesktopWork("lazymind:saveFileAs", async (_event, payload) => {
  const filename = safeArtifactFilename(payload?.filename);
  const result = await dialog.showSaveDialog(activeWindow(), {
    defaultPath: filename,
  });
  if (result.canceled || !result.filePath) {
    return { canceled: true };
  }
  await materializeArtifactFile(payload, result.filePath);
  return { ok: true, path: result.filePath };
});

handleDesktopWork("lazymind:downloadFile", async (_event, payload) => {
  const dest = uniqueFilePath(app.getPath("downloads"), payload?.filename);
  await materializeArtifactFile(payload, dest);
  return { ok: true, path: dest };
});

ipcMain.handle("lazymind:exportDiagnostics", async () => {
  const status = currentStatus || await readStatus();
  const out = path.join(desktopLogsDir, "desktop-diagnostics.json");
  fs.mkdirSync(path.dirname(out), { recursive: true });
  fs.writeFileSync(out, JSON.stringify({
    status,
    runtimeResourcesRoot,
    repoRoot,
    runtimeRoot: currentRuntimeRoot(),
    dataDir: currentDataDir(),
    logsDir: currentRuntimeLogsDir(),
    desktopLogsDir,
    desktopStartupLog: startupLogPath,
    desktopUpdateRecoveryLog: path.join(desktopLogsDir, "desktop-update-recovery.log"),
    desktopStartupMetrics: startupMetricsHistoryPath,
    startupMetrics: startupMetricsRecorder.snapshot(),
    lastStartupError,
  }, null, 2));
  return out;
});

const hasSingleInstanceLock = app.requestSingleInstanceLock();
if (!hasSingleInstanceLock) {
  if (isInstallerWarmup) {
    app.exit(1);
  } else {
    app.quit();
  }
} else {
  if (isMac && isPackaged) {
    const executablePath = app.getPath("exe");
    fs.watchFile(executablePath, { persistent: false, interval: 1000 }, (current) => {
      if (current.nlink === 0) {
        beginFastQuit("application-removed");
      }
    });
    app.once("will-quit", () => fs.unwatchFile(executablePath));
  }
  app.on("second-instance", () => {
    void showActiveWindow();
  });
  app.on("activate", () => {
    void showActiveWindow();
  });
  app.on("browser-window-focus", (_event, window) => {
    if (window === mainWindow && !rendererReadyWait && !isQuitting) void desktopUpdater.checkOnFocus();
  });
  app.whenReady().then(async () => {
    let updatePreparationWindow;
    const startupParameters = { isPackaged, currentVersion, currentReleaseId, ownerToken, invoke: runSidecar,
      onInspection: record => desktopUpdater.restoreInstallIntent(record),
      onRecovery: event => recordUpdateStartup(() => app.getPath("logs"), event),
      onBootstrapStep(action) {
        if (isInstallerWarmup) return;
        const zh = app.getLocale().toLowerCase().startsWith("zh");
        const phase = action === "inspect"
          ? (zh ? "正在检查已安装的版本" : "Checking the installed version")
          : action === "activate"
          ? (zh ? "正在准备更新" : "Preparing the update")
          : action === "up"
            ? (zh ? "正在启动更新后的版本" : "Starting the updated version")
            : (zh ? "正在确认更新" : "Verifying the update");
        updateStartupState({ status: "starting", phase, progress: null, error: null,
          message: zh ? "完成后将自动打开 LazyMind。" : "LazyMind will open when the update is ready." });
        updatePreparationWindow ||= openStartupProgressWindow().catch(error => {
          appendStartupLog("error", `failed to show update progress: ${serializeError(error)}`);
        });
      },
      onRuntimeStarted: (runtimeRoot) => {
        if (!runtimeRoot || !path.isAbsolute(runtimeRoot)) throw new Error("update_storage_mismatch");
        explicitRuntimeRoot = runtimeRoot;
        return startGuard();
      } };
    try {
      let startup;
      for (;;) {
        try {
          startup = await prepareDesktopStartup(startupParameters);
          break;
        } catch (error) {
          if (error?.code !== "update_startup_timeout" || !isWindows || isInstallerWarmup) throw error;
          const zh = app.getLocale().toLowerCase().startsWith("zh");
          const title = zh ? "后台启动超时" : "Updated services did not start in time";
          const message = zh ? "本地服务在等待时限内未就绪。可以重试并继续当前更新。"
            : "Local services did not become ready before the deadline. Retry to continue this update.";
          updateStartupState({ status: "failed", phase: title, message, progress: null });
          const choice = await dialog.showMessageBox({ type: "warning", title, message,
            buttons: zh ? ["重试", "退出"] : ["Retry", "Exit"], defaultId: 0, cancelId: 1 });
          if (choice.response !== 0) { app.exit(1); return; }
        }
      }
      if (!startup.allowed) {
        const choice = await dialog.showMessageBox({ type: "warning", title: "LazyMind update needs repair",
          message: "Update verification has not finished. Install a supported repair version, then verify this version.",
          buttons: ["Verify this version", "Exit"], defaultId: 1, cancelId: 1 });
        if (choice.response !== 0) { app.exit(1); return; }
        startup = await adoptDesktopRepair(startupParameters);
      }
      if (startup.runtimeRoot && path.isAbsolute(startup.runtimeRoot)) explicitRuntimeRoot = startup.runtimeRoot;
      runtimePrestarted = startup.runtimeStarted;
      if (startup.transactionId) {
        if (isWindows) committedStartupTransaction = startup.transactionId;
        desktopUpdater.completeNativeStartup(startup.transactionId);
      }
      if (isWindows && startup.stoppedUpdate && desktopUpdater.consumeStoppedWindowsUpdate(startup.stoppedUpdate, currentReleaseId)) {
        const zh = app.getLocale().toLowerCase().startsWith("zh");
        const { reason } = startup.stoppedUpdate;
        let message;
        if (reason === "windows_update_preflight_failed") {
          message = zh ? "更新在替换文件前停止。你可以继续使用当前版本。"
            : "The update stopped before replacing files. You can continue using this version.";
        } else {
          message = zh ? "安装目录中有不属于此版本的文件。文件已保留，你可以继续使用当前版本。"
            : "The installation contains files outside this release. They have been kept and you can continue using this version.";
        }
        void dialog.showMessageBox({ type: "info", title: zh ? "已停止更新" : "Update stopped", message })
          .catch(() => appendStartupLog("update", reason));
      }
    } catch (error) {
      let message = "The installed version could not be verified. Reopen the app or install a supported repair version.";
      if (isWindows && error?.code === "update_service_identity_failed" && error.service) {
        message = app.getLocale().toLowerCase().startsWith("zh") ? `本地服务 ${error.service} 启动前的安装身份校验失败。请查看更新启动日志。`
          : `Installation identity verification failed before ${error.service} could start. Check the update startup log.`;
      } else if (isWindows && error?.code === "update_service_start_failed" && error.service) {
        message = app.getLocale().toLowerCase().startsWith("zh") ? `本地服务 ${error.service} 未能启动。请查看该服务的启动日志。`
          : `The local service ${error.service} could not start. Check its startup log.`;
      } else if (isWindows && error?.code === "update_service_exited" && error.service && Number.isSafeInteger(error.exitCode)) {
        const zh = app.getLocale().toLowerCase().startsWith("zh");
        message = zh ? `本地服务 ${error.service} 在启动完成前退出（退出码 ${error.exitCode}）。请查看该服务的启动日志。`
          : `The local service ${error.service} exited before startup completed (exit code ${error.exitCode}). Check its startup log.`;
      } else if (error?.code === "handoff_restart_required") {
        message = 'Restart your computer, then reopen LazyMind and choose "Verify this version".';
      } else if (error?.code === "update_original_target_required") {
        const target = error.targetVersion ? `version ${error.targetVersion}` : "the version from the interrupted update";
        message = `Update verification for ${target} is unfinished. Reopen that version to resume. If you need the installer, contact support. Your update record has been kept.`;
      } else if (error?.code === "repair_target_not_accepted") {
        message = "This version could not take over the unfinished update. Contact support for a supported repair version. Your update record has been kept.";
      }
      dialog.showErrorBox("LazyMind update needs repair", message);
      app.exit(1); return;
    } finally {
      if (updatePreparationWindow) disposeInstallationWarmupWindow(await updatePreparationWindow);
    }
    installScreenCapture({ session: session.defaultSession, desktopCapturer, Menu, getWindow: () => mainWindow,
      log: (stage, details = {}) => appendStartupLog("screen-capture", `${stage} ${JSON.stringify(details)}`),
      onSelected: (source) => {
        const display = screen.getAllDisplays().find((display) => String(display.id) === source.display_id);
        const bounds = display ? (process.platform === "win32" ? screen.dipToScreenRect(null, display.bounds) : display.bounds) : undefined;
        recordingOwner = mainWindow?.webContents;
        inputRecorder.authorize(bounds);
      },
    });
    startupMetricsRecorder.mark("electronReady");
    try {
      await clearFrontendCaches(session.defaultSession, (message) => appendStartupLog("desktop", message));
    } catch (error) {
      appendStartupLog("error", `failed to clear frontend caches: ${serializeError(error)}`);
    }
    if (isWindows) {
      app.setAppUserModelId("ai.lazymind.desktop");
    }
    if (cloudConfiguration.errorCode) {
      appendStartupLog("error", "CLOUD_CONFIG_INVALID: Cloud is disabled; local features remain available");
    }
    powerMonitor.on("lock-screen", () => {
      void clearTemporaryCredentials("OS lock");
    });
    if (isInstallerWarmup) {
      startupMetricsRecorder.mark("installerWarmupStarted");
      return runInstallerWarmup().then(
        () => {
          startupMetricsRecorder.mark("installerWarmupCompleted");
          finishStartupMetrics("success");
          app.exit(0);
        },
        (error) => {
          finishStartupMetrics("failed", "installer-warmup");
          console.error("LazyMind installer warmup failed:", error);
          app.exit(1);
        },
      );
    }
    return runMacInstallationWarmupIfNeeded().then(
      () => {
        frontendOpeningAllowed = true;
        if (windowHiddenByUser) {
          return undefined;
        }
        return showActiveWindow();
      },
      async (error) => {
        finishStartupMetrics("failed", "mac-installation-warmup");
        console.error("LazyMind macOS installation warmup failed:", error);
        setStartupFailure(
          error,
          "LazyMind could not prepare its local runtime. Review the startup log below, then reopen the app to retry.",
        );
        const failureWindow = new BrowserWindow(browserWindowOptions(true));
        startupWindow = failureWindow;
        failureWindow.once("closed", () => {
          startupWindow = undefined;
          beginFastQuit("warmup-failed");
        });
        await failureWindow.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(loadingHTML())}`);
        broadcastStartupDiagnostics();
      },
    ).then((result) => {
      if (!frontendOpeningAllowed) {
        return result;
      }
      // Keep discovery out of the startup critical path, including background
      // launches where the renderer was closed while services were preparing.
      const updateStart = setTimeout(() => { void desktopUpdater.start(); }, 15_000);
      updateStart.unref();
      return result;
    });
  });
  app.on("window-all-closed", () => {
    if (isExternalRuntimeDev) {
      app.quit();
    }
    // Normal Desktop sessions stay resident without renderer processes.
    // Installer warmup owns its explicit app.exit lifecycle.
  });
  app.on("before-quit", (event) => {
    if (isInstallerWarmup || isExternalRuntimeDev) {
      return;
    }
    if (!isQuitting) {
      event.preventDefault();
      void enterBackgroundMode("app quit", { discoverable: false });
    }
  });
}
