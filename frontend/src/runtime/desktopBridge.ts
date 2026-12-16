import {
  ASSISTANT_BRIDGE_AMBIGUOUS,
  ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH,
  ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN,
  ASSISTANT_BRIDGE_IDENTITY_CHANGED,
  ASSISTANT_BRIDGE_SESSION_UNVERIFIED,
  ASSISTANT_BRIDGE_PLATFORM_MISMATCH,
  ASSISTANT_BRIDGE_VERSION_MISMATCH,
  assistantBridgeCompatibilityIssue,
  assistantBridgeJSON,
  assistantBridgeSessionJSON,
  syncLocalAssistantSession,
  type LocalAssistantSession,
  type LocalAssistantSessionClear,
} from "./assistantSession";

export type DesktopBridgeUnavailableReason =
  | "unavailable"
  | "failed"
  | typeof ASSISTANT_BRIDGE_AMBIGUOUS
  | typeof ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH
  | typeof ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN
  | typeof ASSISTANT_BRIDGE_IDENTITY_CHANGED
  | typeof ASSISTANT_BRIDGE_SESSION_UNVERIFIED
  | typeof ASSISTANT_BRIDGE_PLATFORM_MISMATCH
  | typeof ASSISTANT_BRIDGE_VERSION_MISMATCH;

export type DesktopBridgeResult =
  | { ok: true }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export interface DesktopRuntimeServiceStatus {
  status?: string;
}

export interface DesktopRuntimeStatus {
  overallStatus?: string;
  services?: Record<string, DesktopRuntimeServiceStatus>;
}

export interface DesktopLocalFolderRecommendation {
  key: string;
  value: string;
  path: string;
  title: string;
  productId?: string;
  source?: "desktop_discovery";
}

export interface DesktopLocalFolderAccessState {
  available?: boolean;
  canceled?: boolean;
  discoveryConsentGranted: boolean;
  discoveryRoots: string[];
  allowedRoots: string[];
  items?: DesktopLocalFolderRecommendation[];
  scannedEntries?: number;
  truncated?: boolean;
  stoppedReason?: string;
  durationMs?: number;
}

export interface DesktopWorkspaceSelection {
  canceled: boolean;
  selection_token?: string;
  display_name?: string;
  path?: string;
  expires_in_seconds?: number;
}

export interface DesktopWorkspaceGrant {
  workspace_id: string;
  display_name: string;
  path: string;
  status: string;
  version: number;
  source: "local" | "desktop";
}

export interface DesktopLocalFolderAuthorizationResult
  extends DesktopLocalFolderAccessState {
  granted: boolean;
  addedRoots: string[];
}

export interface DesktopObsidianConfig {
  configured: boolean;
  available: boolean;
  root?: string;
  updatedAt?: string;
  canceled?: boolean;
}

export type DesktopAgent = "codex" | "cursor" | "workbuddy" | "raccoon" | "traework" | "deepseek-harness";

export type DesktopAgentIntegrationState =
  | "requirements_missing"
  | "ready"
  | "action_required"
  | "enabled"
  | "conflict"
  | "error";

export interface DesktopAgentRequirement {
  id: string;
  description: string;
  satisfied: boolean;
}

export interface DesktopAgentAction {
  kind: "open_url" | "login" | "quit_agent";
  url?: string;
}

export interface DesktopAgentConnectionStatus {
  runtime_state?: "waiting" | "connection_required" | "connected" | "unavailable";
  lazymind_state?: "pending" | "connected" | "authorization_required" | "unavailable";
  mcp_trusted?: boolean;
  mcp_enabled?: boolean;
  mcp_configured: boolean;
  mcp_ready?: boolean;
  control_ready: boolean;
  presentation_status: string;
  page_status?: string;
}

export interface DesktopAgentIntegrationStatus {
  // Client-only: the latest inspection failed; retained fields are historical.
  inspection_unavailable?: boolean;
  diagnostic_id?: string;
  diagnostic_log?: string;
  diagnostic_context?: {
    action: string;
    stage?: string;
    current_cli?: string;
    app_version?: string;
    environment?: Record<string, string>;
    configuration?: Array<{ config_path: string; configured_cli?: string; connection_file?: string; reason?: string }>;
    connector?: {
      state?: "installed" | "missing" | "invalid";
      version?: string;
      loaded?: boolean;
      loaded_revision?: string;
      record_path?: string;
      failure_path?: string;
      entry_path?: string;
      presentation_module_path?: string;
      control_module_path?: string;
    };
  };
  enabled?: boolean;
  login?: { state: "running" | "succeeded" | "failed" | "cancelled"; message?: string };
  issue?: { stage?: string; operation_id?: string; code: "environment_mismatch" | "configuration_unreadable" | "workbuddy_login_required" | "workbuddy_auth_unreadable" | "quit_required" | "disconnect_pending" | "process_inspection_failed" | "control_port_conflict" | "control_window_unavailable" | "launch_failed" | "startup_timeout" | "runtime_unavailable" | "lazymind_pending" | "lazymind_auth_required" | "lazymind_unavailable" | "configuration_failed" | "operation_busy" | "operation_cancelled" | "startup_unavailable" | "pairing_required" | "pairing_disabled" | "pairing_account_mismatch" | "pairing_credential_mismatch" | "pairing_invalid" | "pairing_unreadable" | "mcp_trust_required" | "mcp_enable_required" | "unsupported_version" | "dependency_environment" | "operation_failed" | "version_unreadable" | "capability_unavailable" | "host_unavailable" | "startup_unavailable" | "installation_unavailable" | "cdp_unavailable"; path?: string };
	can_connect?: boolean;
	can_disconnect?: boolean;
	retry_action?: "connect" | "disconnect";
  profiles?: Array<{
    name: string;
    state: DesktopAgentIntegrationState;
    message?: string;
  }>;
  agent: DesktopAgent;
  display_name: string;
  version?: string;
  state: DesktopAgentIntegrationState;
  requirements?: DesktopAgentRequirement[];
  connection?: DesktopAgentConnectionStatus;
  action?: DesktopAgentAction;
  message?: string;
}

export type DesktopAgentIntegrationAction = "connect" | "disconnect" | "login";

export type DesktopExecutorProvider = "codex" | "cursor" | "workbuddy" | "deepseek-harness";
export type DesktopExecutorPolicyAction = "enable" | "disable";
export type DesktopAgentBindingTarget =
  | "codex-cli"
  | "codex-desktop"
  | "cursor-cli"
  | "codebuddy-cli"
  | "cursor-desktop"
  | "workbuddy-desktop"
  | "raccoon-desktop"
  | "traework-desktop"
  | "deepseek-harness-cli";

export interface DesktopExecutorPolicy {
  provider: DesktopExecutorProvider;
  enabled: boolean;
  installed?: boolean;
  ready?: boolean;
  unavailable_reason?: string;
  bridge_state?: "ready" | "authentication_required" | "unavailable";
  cli_path?: string;
  cli_source?: "explicit" | "desktop" | "path";
}

export type DesktopRuntimeStatusResult =
  | { ok: true; data: DesktopRuntimeStatus }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export type DesktopAgentIntegrationResult =
  | { ok: true; data: DesktopAgentIntegrationStatus }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export type DesktopAgentIntegrationStatusesResult =
  | { ok: true; data: Partial<Record<DesktopAgent, DesktopAgentIntegrationStatus>> }
  | { ok: false; reason: DesktopBridgeUnavailableReason | "agent_status_timeout"; error?: unknown };

export interface DesktopArtifactFilePayload {
  source: string;
  directoryEntry?: { directoryId: string; entryId: string };
  filename?: string;
  data?: ArrayBuffer;
}

export type DesktopFileActionResult =
  | { ok: true; path?: string; canceled?: false }
  | { ok: true; canceled: true }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export type DesktopExecutorPoliciesResult =
  | { ok: true; data: Partial<Record<DesktopExecutorProvider, DesktopExecutorPolicy>> }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export type DesktopExecutorPolicyResult =
  | { ok: true; data: DesktopExecutorPolicy }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export interface DesktopAgentExecutableBinding {
  target: DesktopAgentBindingTarget;
  configured: boolean;
  path: string;
}

export type DesktopAgentExecutableBindingsResult =
  | { ok: true; data: Partial<Record<DesktopAgentBindingTarget, string>> }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

export type DesktopAgentExecutableBindingResult =
  | { ok: true; data: DesktopAgentExecutableBinding }
  | { ok: false; reason: DesktopBridgeUnavailableReason; error?: unknown };

type DesktopBridgeCommand =
  | "openLogsDir"
  | "openNotificationSettings"
  | "openDataDir"
  | "openBrowserExtensionDir"
  | "restartRuntime"
  | "openCloudRegister";

interface LazyMindDesktopBridge {
  localFileAction?: (payload: { path: string; action: "open" | "reveal" }) => Promise<unknown>;
  openChatExternal?: (url: string) => Promise<unknown>;
  openExternal?: (url: string) => Promise<void>;
  platform?: string;
  appVersion?: () => Promise<string>;
  openLogsDir?: () => Promise<void> | void;
  openDataDir?: () => Promise<void> | void;
  openNotificationSettings?: () => Promise<void> | void;
  openBrowserExtensionDir?: () => Promise<void> | void;
  runtimeStatus?: () => Promise<unknown> | unknown;
  agentIntegrationStatuses?: (refreshInstallations?: boolean) => Promise<unknown> | unknown;
  agentIntegrationAction?: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<unknown> | unknown;
  executorIntegrationPolicies?: () => Promise<unknown> | unknown;
  executorIntegrationAction?: (provider: DesktopExecutorProvider, action: DesktopExecutorPolicyAction) => Promise<unknown> | unknown;
  ankiIntegrationStatus?: () => Promise<unknown> | unknown;
  openAnki?: () => Promise<unknown> | unknown;
  agentExecutableBindings?: () => Promise<unknown> | unknown;
  agentExecutableBind?: (target: DesktopAgentBindingTarget, path: string) => Promise<unknown> | unknown;
  agentExecutableClear?: (target: DesktopAgentBindingTarget) => Promise<unknown> | unknown;
  assistantSessionSet?: (session: LocalAssistantSession) => Promise<unknown> | unknown;
  assistantSessionClear?: (request: LocalAssistantSessionClear) => Promise<unknown> | unknown;
  restartRuntime?: (options?: { reload?: boolean }) => Promise<unknown> | unknown;
  resetRuntime?: (scope?: "kb" | "all") => Promise<unknown> | unknown;
  localFolderAccessStatus?: () => Promise<DesktopLocalFolderAccessState> | DesktopLocalFolderAccessState;
  chooseLocalDiscoveryRoots?: () => Promise<DesktopLocalFolderAccessState> | DesktopLocalFolderAccessState;
  discoverLocalFolders?: () => Promise<DesktopLocalFolderAccessState> | DesktopLocalFolderAccessState;
  authorizeLocalFolders?: (paths: string[]) => Promise<DesktopLocalFolderAuthorizationResult> | DesktopLocalFolderAuthorizationResult;
  selectFolder?: () => Promise<string | null> | string | null;
  selectLocalWorkspace?: () => Promise<DesktopWorkspaceSelection> | DesktopWorkspaceSelection;
  reauthorizeLocalWorkspace?: (workspaceId: string) => Promise<DesktopWorkspaceSelection> | DesktopWorkspaceSelection;
  authorizeLocalWorkspace?: (selectionToken: string) => Promise<DesktopWorkspaceGrant> | DesktopWorkspaceGrant;
  obsidianConfigStatus?: () => Promise<DesktopObsidianConfig> | DesktopObsidianConfig;
  selectObsidianRoot?: () => Promise<DesktopObsidianConfig> | DesktopObsidianConfig;
  clearObsidianRoot?: () => Promise<DesktopObsidianConfig> | DesktopObsidianConfig;
  selectExecutable?: (target?: DesktopAgentBindingTarget) => Promise<string | null> | string | null;
  exportDiagnostics?: () => Promise<string> | string;
  openCloudLogin?: (url: string) => Promise<unknown> | unknown;
  openManagedProviderAuthorization?: (url: string) => Promise<unknown> | unknown;
  openFeishuCLIAuthorization?: (url: string) => Promise<unknown> | unknown;
  openGitHubCLIAuthorization?: (url: string) => Promise<unknown> | unknown;
  openCloudRegister?: () => Promise<unknown> | unknown;
  openCloudTokenPlan?: (url: string) => Promise<unknown> | unknown;
  showItemInFolder?: (
    payload: DesktopArtifactFilePayload | string,
  ) => Promise<unknown> | unknown;
  saveFileAs?: (
    payload: DesktopArtifactFilePayload,
  ) => Promise<unknown> | unknown;
  downloadFile?: (
    payload: DesktopArtifactFilePayload,
  ) => Promise<unknown> | unknown;
}

function getDesktopBridge(): LazyMindDesktopBridge | undefined {
  if (typeof window === "undefined") {
    return undefined;
  }

  return (window as Window & { lazymindDesktop?: LazyMindDesktopBridge })
    .lazymindDesktop;
}

export function getExternalBrowserBridge(): ((url: string) => Promise<void>) | undefined {
  const bridge = getDesktopBridge();
  return bridge?.openExternal ? url => bridge.openExternal!(url) : undefined;
}

function localBridgeFailure(error: unknown, fallback: "unavailable" | "failed" = "unavailable"): Extract<DesktopBridgeResult, { ok: false }> {
  return {
    ok: false as const,
    reason: assistantBridgeCompatibilityIssue(error) ?? fallback,
    error,
  };
}

export function hasDesktopFileBridge(): boolean {
  const bridge = getDesktopBridge();
  return Boolean(bridge?.showItemInFolder && bridge?.saveFileAs && bridge?.downloadFile);
}

async function callDesktopBridge(
  method: DesktopBridgeCommand,
): Promise<DesktopBridgeResult> {
  const bridge = getDesktopBridge();
  const handler = bridge?.[method];

  if (!handler) {
    return { ok: false, reason: "unavailable" };
  }

  try {
    await handler.call(bridge);
    return { ok: true };
  } catch (error) {
    return { ok: false, reason: "failed", error };
  }
}

export function openLogsDir(): Promise<DesktopBridgeResult> {
  return callDesktopBridge("openLogsDir");
}

export function openDataDir(): Promise<DesktopBridgeResult> {
  return callDesktopBridge("openDataDir");
}

export function openNotificationSettings(): Promise<DesktopBridgeResult> {
  return callDesktopBridge("openNotificationSettings");
}

export async function openCloudRegister(url?: string): Promise<DesktopBridgeResult> {
  const bridge = getDesktopBridge();
  if (bridge?.openCloudRegister) {
    try {
      await bridge.openCloudRegister();
      return { ok: true };
    } catch (error) {
      return { ok: false, reason: "failed", error };
    }
  }
  return openTrustedCloudBrowserURL(url, "register");
}

export type ReservedCloudLoginPopup = Window | null | undefined;

export function reserveCloudLoginPopup(): ReservedCloudLoginPopup {
  const bridge = getDesktopBridge();
  if (bridge?.openCloudLogin || typeof window === "undefined") {
    return undefined;
  }
  const popup = window.open("about:blank", "_blank");
  if (!popup) {
    return null;
  }
  try {
    popup.opener = null;
    return popup;
  } catch {
    popup.close();
    return null;
  }
}

export function closeCloudLoginPopup(popup: ReservedCloudLoginPopup): void {
  if (popup && !popup.closed) {
    popup.close();
  }
}

export async function openCloudLogin(
  url: string,
  popup?: ReservedCloudLoginPopup,
): Promise<DesktopBridgeResult> {
  const bridge = getDesktopBridge();
  if (!bridge?.openCloudLogin) {
    return openTrustedCloudBrowserURL(url, "login", popup);
  }
  try {
    await bridge.openCloudLogin(url);
    return { ok: true };
  } catch (error) {
    return { ok: false, reason: "failed", error };
  }
}

export async function openCloudTokenPlan(url: string): Promise<DesktopBridgeResult> {
  const bridge = getDesktopBridge();
  if (bridge?.openCloudTokenPlan) {
    try {
      await bridge.openCloudTokenPlan(url);
      return { ok: true };
    } catch (error) {
      return { ok: false, reason: "failed", error };
    }
  }
  return openTrustedCloudBrowserURL(url, "token-plan");
}

function openTrustedCloudBrowserURL(
  value: string | undefined,
  purpose: "login" | "register" | "token-plan",
  popup?: ReservedCloudLoginPopup,
): DesktopBridgeResult {
  if (typeof window === "undefined" || !value) {
    closeCloudLoginPopup(popup);
    return { ok: false, reason: "unavailable" };
  }
  try {
    const target = new URL(value);
    const loopbackHTTP = target.protocol === "http:" && (target.hostname === "localhost" || target.hostname === "127.0.0.1");
    const trustedProtocol = target.protocol === "https:" || loopbackHTTP;
    const trustedPath = purpose === "login"
      ? /^\/(?:zh|en)\/desktop\/authorize\/?$/.test(target.pathname) && target.hash === ""
      : purpose === "register"
        ? /^\/(?:zh|en)\/register\/?$/.test(target.pathname) && target.search === "" && target.hash === ""
        : /^\/(?:zh|en)\/console\/?$/.test(target.pathname) && target.search === "" && target.hash === "#token-plan";
    if (!trustedProtocol || !trustedPath || target.username || target.password) {
      closeCloudLoginPopup(popup);
      return { ok: false, reason: "failed" };
    }
    if (purpose === "login" && popup !== undefined) {
      if (!popup || popup.closed) {
        return { ok: false, reason: "failed" };
      }
      popup.location.replace(target.toString());
      return { ok: true };
    }
    window.open(target.toString(), "_blank", "noopener,noreferrer");
    return { ok: true };
  } catch (error) {
    closeCloudLoginPopup(popup);
    return { ok: false, reason: "failed", error };
  }
}

export function openBrowserExtensionDir(): Promise<DesktopBridgeResult> {
  return callDesktopBridge("openBrowserExtensionDir");
}

export function runtimeStatus(): Promise<DesktopRuntimeStatusResult> {
  const bridge = getDesktopBridge();
  if (!bridge?.runtimeStatus) {
    return Promise.resolve({ ok: false, reason: "unavailable" });
  }

  return Promise.resolve()
    .then(() => bridge.runtimeStatus?.())
    .then((data) => ({
      ok: true as const,
      data: (data || {}) as DesktopRuntimeStatus,
    }))
    .catch((error) => ({
      ok: false as const,
      reason: "failed" as const,
      error,
    }));
}

async function callAgentIntegration(
  call: (bridge: LazyMindDesktopBridge) => Promise<unknown> | unknown,
): Promise<DesktopAgentIntegrationResult> {
  const bridge = getDesktopBridge();
  if (!bridge) {
    return { ok: false, reason: "unavailable" };
  }
  try {
    const data = await call(bridge);
    return { ok: true, data: data as DesktopAgentIntegrationStatus };
  } catch (error) {
    return { ok: false, reason: "failed", error };
  }
}

async function syncCurrentLocalAssistantSession() {
  const { AgentAppsAuth } = await import("@/components/auth");
  await syncLocalAssistantSession(
    AgentAppsAuth.getUserInfo(),
    window.location.origin,
    ACTION_TIMEOUT_MS,
  );
}

async function localAssistantSessionJSON<T>(path: string, init: RequestInit | undefined, timeoutMs: number): Promise<T> {
  const { AgentAppsAuth } = await import("@/components/auth");
  return assistantBridgeSessionJSON(() => AgentAppsAuth.getUserInfo(), path, init, timeoutMs, ACTION_TIMEOUT_MS);
}

function measureAgentStatusPhase(phase: string, start: number, result: string) {
  const name = `Assistant Bridge Desktop ${phase}`;
  performance.clearMeasures(name);
  performance.measure(name, { start, detail: { result } });
}

export async function agentIntegrationStatuses(refreshInstallations = false): Promise<DesktopAgentIntegrationStatusesResult> {
  const bridge = getDesktopBridge();
  try {
    if (bridge?.agentIntegrationStatuses) {
      let started = performance.now();
      let phase = "session";
      try {
        await syncCurrentLocalAssistantSession();
        measureAgentStatusPhase(phase, started, "ok");
        phase = "Agent status";
        started = performance.now();
        const payload = await bridge.agentIntegrationStatuses(refreshInstallations) as {
          agents?: Partial<Record<DesktopAgent, DesktopAgentIntegrationStatus>>;
          reason?: string;
        };
        const timedOut = payload?.reason === "agent_status_timeout";
        measureAgentStatusPhase(phase, started, timedOut ? "timeout" : "ok");
        if (timedOut) return { ok: false, reason: "agent_status_timeout" };
        return { ok: true, data: payload?.agents || {} };
      } catch (error) {
        measureAgentStatusPhase(phase, started, "failed");
        throw error;
      }
    }
    const payload = await localAssistantSessionJSON<{
      agents?: Partial<Record<DesktopAgent, DesktopAgentIntegrationStatus>>;
    }>(refreshInstallations ? "/agents?refresh_installations=true" : "/agents", undefined, AGENT_STATUS_TIMEOUT_MS);
    return { ok: true, data: payload.agents || {} };
  } catch (error) {
    return localBridgeFailure(error);
  }
}

export async function readAgentIntegrationStatus(agent: DesktopAgent): Promise<DesktopAgentIntegrationStatus | undefined> {
  if (getDesktopBridge()?.agentIntegrationStatuses) {
    const result = await agentIntegrationStatuses();
    return result.ok ? result.data[agent] : undefined;
  }
  try {
    return await localAssistantSessionJSON<DesktopAgentIntegrationStatus>(`/agents/${agent}`, undefined, AGENT_STATUS_TIMEOUT_MS);
  } catch {
    return undefined;
  }
}

export async function agentIntegrationAction(agent: DesktopAgent, action: DesktopAgentIntegrationAction): Promise<DesktopAgentIntegrationResult> {
  const bridge = getDesktopBridge();
  try {
    if (bridge?.agentIntegrationAction) {
      await syncCurrentLocalAssistantSession();
      return callAgentIntegration((value) => value.agentIntegrationAction!(agent, action));
    }
    const data = await localAssistantSessionJSON<DesktopAgentIntegrationStatus>(
      `/agents/${encodeURIComponent(agent)}/${action}`,
      { method: "POST" },
      action === "login" ? LOGIN_TIMEOUT_MS
        : (agent === "workbuddy" || agent === "codex") && action === "connect" ? DESKTOP_AGENT_INSTALL_TIMEOUT_MS
        : agent === "deepseek-harness" && action === "connect" ? INSTALL_TIMEOUT_MS
        : agent === "deepseek-harness" && action === "disconnect" ? DSH_DISCONNECT_TIMEOUT_MS : ACTION_TIMEOUT_MS,
    );
    return { ok: true, data };
  } catch (error) {
    return localBridgeFailure(error);
  }
}

export async function executorIntegrationPolicies(): Promise<DesktopExecutorPoliciesResult> {
  const bridge = getDesktopBridge();
  try {
    if (bridge?.executorIntegrationPolicies) {
      const payload = await bridge.executorIntegrationPolicies() as {
        executors?: Partial<Record<DesktopExecutorProvider, DesktopExecutorPolicy>>;
      };
      return { ok: true, data: payload.executors || {} };
    }
    const payload = await assistantBridgeJSON<{
      executors?: Partial<Record<DesktopExecutorProvider, DesktopExecutorPolicy>>;
    }>("/executors", undefined, ACTION_TIMEOUT_MS);
    return { ok: true, data: payload.executors || {} };
  } catch (error) {
    return localBridgeFailure(error);
  }
}

export async function executorIntegrationAction(
  provider: DesktopExecutorProvider,
  action: DesktopExecutorPolicyAction,
): Promise<DesktopExecutorPolicyResult> {
  const bridge = getDesktopBridge();
  try {
    let payload: unknown;
    if (bridge?.executorIntegrationAction) {
      await syncCurrentLocalAssistantSession();
      payload = await bridge.executorIntegrationAction(provider, action);
    } else {
      payload = await localAssistantSessionJSON(
        `/executors/${encodeURIComponent(provider)}/${action}`,
        { method: "POST" },
        ACTION_TIMEOUT_MS,
      );
    }
    return { ok: true, data: payload as DesktopExecutorPolicy };
  } catch (error) {
    return localBridgeFailure(error);
  }
}

export interface DesktopAnkiStatus {
  installed: boolean;
  executable_path: string;
  connect_installed: boolean;
  addon_code: string;
}

export async function ankiIntegrationStatus(): Promise<DesktopAnkiStatus | null> {
  const bridge = getDesktopBridge();
  if (bridge?.ankiIntegrationStatus) return bridge.ankiIntegrationStatus() as Promise<DesktopAnkiStatus>;
  return assistantBridgeJSON<DesktopAnkiStatus>("/anki/status", undefined, STATUS_TIMEOUT_MS);
}

export async function openAnki(): Promise<void> {
  const bridge = getDesktopBridge();
  if (bridge?.openAnki) { await bridge.openAnki(); return; }
  await assistantBridgeJSON("/anki/open", { method: "POST" }, ACTION_TIMEOUT_MS);
}

export async function agentExecutableBindings(): Promise<DesktopAgentExecutableBindingsResult> {
  const bridge = getDesktopBridge();
  try {
    let payload: unknown;
    if (bridge?.agentExecutableBindings) {
      payload = await bridge.agentExecutableBindings();
    } else {
      payload = await assistantBridgeJSON("/bindings", undefined, ACTION_TIMEOUT_MS);
    }
    const bindings = (payload as {
      bindings?: Partial<Record<DesktopAgentBindingTarget, string>>;
    }).bindings;
    return { ok: true, data: bindings || {} };
  } catch (error) {
    return localBridgeFailure(error);
  }
}

export async function bindAgentExecutable(
  target: DesktopAgentBindingTarget,
  path: string,
): Promise<DesktopAgentExecutableBindingResult> {
  return changeAgentExecutable(target, path);
}

export async function clearAgentExecutable(
  target: DesktopAgentBindingTarget,
): Promise<DesktopAgentExecutableBindingResult> {
  return changeAgentExecutable(target);
}

async function changeAgentExecutable(
  target: DesktopAgentBindingTarget,
  path?: string,
): Promise<DesktopAgentExecutableBindingResult> {
  const bridge = getDesktopBridge();
  try {
    let payload: unknown;
    if (path !== undefined && bridge?.agentExecutableBind) {
      payload = await bridge.agentExecutableBind(target, path);
    } else if (path === undefined && bridge?.agentExecutableClear) {
      payload = await bridge.agentExecutableClear(target);
    } else {
      payload = await assistantBridgeJSON(
        `/bindings/${encodeURIComponent(target)}`,
        path === undefined
          ? { method: "DELETE" }
          : {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ path }),
          },
        BINDING_TIMEOUT_MS,
      );
    }
    return { ok: true, data: payload as DesktopAgentExecutableBinding };
  } catch (error) {
    return localBridgeFailure(error, "failed");
  }
}

const STATUS_TIMEOUT_MS = 10_000;
// DSH's bounded runtime inspection can take 15 seconds. Leave time for the
// other agent probes and cleanup, matching the Electron connector budgets.
const AGENT_STATUS_TIMEOUT_MS = 30_000;
const DSH_DISCONNECT_TIMEOUT_MS = 60_000;
const ACTION_TIMEOUT_MS = 15_000;
const INSTALL_TIMEOUT_MS = 660_000;
const DESKTOP_AGENT_INSTALL_TIMEOUT_MS = 120_000;
const BINDING_TIMEOUT_MS = 30_000;
const LOGIN_TIMEOUT_MS = 125_000;

export async function restartRuntime(options?: { reload?: boolean }): Promise<DesktopBridgeResult> {
  const bridge = getDesktopBridge();
  if (!bridge?.restartRuntime) return { ok: false, reason: "unavailable" };
  try {
    await bridge.restartRuntime(options);
    return { ok: true };
  } catch (error) {
    return { ok: false, reason: "failed", error };
  }
}

export function resetRuntime(scope?: "kb" | "all"): Promise<DesktopBridgeResult> {
  const bridge = getDesktopBridge();
  if (!bridge?.resetRuntime) {
    return Promise.resolve({ ok: false, reason: "unavailable" });
  }
  return Promise.resolve()
    .then(() => bridge.resetRuntime?.(scope))
    .then(() => ({ ok: true as const }))
    .catch((error) => ({ ok: false as const, reason: "failed" as const, error }));
}

export function selectFolder(): Promise<string | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.selectFolder) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.selectFolder());
}

export function selectLocalWorkspace(): Promise<DesktopWorkspaceSelection | null> {
  const bridge = getDesktopBridge();
  return bridge?.selectLocalWorkspace
    ? Promise.resolve(bridge.selectLocalWorkspace())
    : Promise.resolve(null);
}

export function reauthorizeLocalWorkspace(workspaceId: string): Promise<DesktopWorkspaceSelection | null> {
  const bridge = getDesktopBridge();
  return bridge?.reauthorizeLocalWorkspace
    ? Promise.resolve(bridge.reauthorizeLocalWorkspace(workspaceId))
    : Promise.resolve(null);
}

export function authorizeLocalWorkspace(selectionToken: string): Promise<DesktopWorkspaceGrant | null> {
  const bridge = getDesktopBridge();
  return bridge?.authorizeLocalWorkspace
    ? Promise.resolve(bridge.authorizeLocalWorkspace(selectionToken))
    : Promise.resolve(null);
}

export function obsidianConfigStatus(): Promise<DesktopObsidianConfig | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.obsidianConfigStatus) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.obsidianConfigStatus());
}

export function selectObsidianRoot(): Promise<DesktopObsidianConfig | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.selectObsidianRoot) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.selectObsidianRoot());
}

export function clearObsidianRoot(): Promise<DesktopObsidianConfig | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.clearObsidianRoot) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.clearObsidianRoot());
}

export function localFolderAccessStatus(): Promise<DesktopLocalFolderAccessState | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.localFolderAccessStatus) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.localFolderAccessStatus());
}

export function chooseLocalDiscoveryRoots(): Promise<DesktopLocalFolderAccessState | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.chooseLocalDiscoveryRoots) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.chooseLocalDiscoveryRoots());
}

export function discoverLocalFolders(): Promise<DesktopLocalFolderAccessState | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.discoverLocalFolders) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.discoverLocalFolders());
}

export function authorizeLocalFolders(
  paths: string[],
): Promise<DesktopLocalFolderAuthorizationResult | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.authorizeLocalFolders) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.authorizeLocalFolders(paths));
}

export function selectExecutable(target?: DesktopAgentBindingTarget): Promise<string | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.selectExecutable) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.selectExecutable(target));
}

export function exportDiagnostics(): Promise<string | null> {
  const bridge = getDesktopBridge();
  if (!bridge?.exportDiagnostics) {
    return Promise.resolve(null);
  }
  return Promise.resolve(bridge.exportDiagnostics());
}

export function getDesktopPlatform(): string | undefined {
  return getDesktopBridge()?.platform;
}

export async function getDesktopAppVersion(): Promise<string | undefined> {
  try {
    return await getDesktopBridge()?.appVersion?.();
  } catch {
    return undefined;
  }
}

async function callDesktopFileAction(
  method: "showItemInFolder" | "saveFileAs" | "downloadFile",
  payload: DesktopArtifactFilePayload,
): Promise<DesktopFileActionResult> {
  const bridge = getDesktopBridge();
  const handler = bridge?.[method];
  if (!handler) {
    return { ok: false, reason: "unavailable" };
  }
  try {
    const result = (await handler.call(bridge, payload)) as
      | { ok?: boolean; path?: string; canceled?: boolean }
      | undefined;
    if (result?.canceled) {
      return { ok: true, canceled: true };
    }
    return { ok: true, path: result?.path };
  } catch (error) {
    return { ok: false, reason: "failed", error };
  }
}

export function showItemInFolder(
  payload: DesktopArtifactFilePayload,
): Promise<DesktopFileActionResult> {
  return callDesktopFileAction("showItemInFolder", payload);
}

export function saveFileAs(
  payload: DesktopArtifactFilePayload,
): Promise<DesktopFileActionResult> {
  return callDesktopFileAction("saveFileAs", payload);
}

export function downloadDesktopFile(
  payload: DesktopArtifactFilePayload,
): Promise<DesktopFileActionResult> {
  return callDesktopFileAction("downloadFile", payload);
}

export async function actOnLocalChatFile(path: string, action: "open" | "reveal"): Promise<void> {
  const bridge = getDesktopBridge();
  if (!bridge?.localFileAction) throw new Error("Local files require the LazyMind desktop app");
  await bridge.localFileAction({ path, action });
}

export function openChatExternal(url: string): Promise<unknown> | undefined {
  return getDesktopBridge()?.openChatExternal?.(url);
}
