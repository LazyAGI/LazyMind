import { resolveRuntimeMode } from "./mode";

const DEVELOPER_BRIDGE_PROTOCOL = "v15";
const BRIDGE_BASES = Array.from({ length: 10 }, (_, index) => `http://127.0.0.1:${19091 + index}/v1`);
const CLIENT_PLATFORM_HEADER = "X-LazyMind-Client-Platform";
const BRIDGE_INSTANCE_HEADER = "X-LazyMind-Bridge-Instance";
const BRIDGE_DEPLOYMENT_HEADER = "X-LazyMind-Bridge-Deployment";
const SESSION_DEPLOYMENT_KEY = "lazymind:assistant-bridge-session-deployment";
export const ASSISTANT_BRIDGE_PLATFORM_MISMATCH = "platform_mismatch";
export const ASSISTANT_BRIDGE_VERSION_MISMATCH = "bridge_version_mismatch";
export const ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN = "bridge_deployment_unknown";
export const ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH = "bridge_deployment_mismatch";
export const ASSISTANT_BRIDGE_AMBIGUOUS = "bridge_ambiguous";
export const ASSISTANT_BRIDGE_IDENTITY_CHANGED = "BRIDGE_IDENTITY_CHANGED";
export const ASSISTANT_BRIDGE_SESSION_UNVERIFIED = "bridge_session_unverified";
const discoveryIssues = [ASSISTANT_BRIDGE_PLATFORM_MISMATCH, ASSISTANT_BRIDGE_VERSION_MISMATCH,
  ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN, ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH, ASSISTANT_BRIDGE_AMBIGUOUS,
  ASSISTANT_BRIDGE_IDENTITY_CHANGED, ASSISTANT_BRIDGE_SESSION_UNVERIFIED] as const;
type DiscoveryIssue = typeof discoveryIssues[number];

interface DiscoveredBridge {
  base: string;
  instanceID: string;
  deploymentID: string;
}

type BridgeProbeResult = DiscoveredBridge | DiscoveryIssue | undefined;

let discoveredBridge: DiscoveredBridge | undefined;
let bridgeDiscovery: Promise<DiscoveredBridge> | undefined;
let pageDeploymentID: string | undefined;
let deploymentRead: Promise<string> | undefined;
let discoveryFailure: { error: unknown; retryAt: number } | undefined;
let discoveryBackoffMs = 1_000;

function assistantBridgeRuntimeMode() {
  return resolveRuntimeMode({ VITE_LAZYMIND_MODE: import.meta.env.VITE_LAZYMIND_MODE });
}

export function retryAssistantBridgeDiscovery() {
  discoveryFailure = undefined;
  discoveryBackoffMs = 1_000;
}

export class AssistantBridgeRequestError extends Error {
  constructor(
    message: string,
    public readonly code = "",
    public readonly clientPlatform = "",
    public readonly bridgePlatform = "",
  ) {
    super(message);
    this.name = "AssistantBridgeRequestError";
  }
}

export function assistantBridgeCompatibilityIssue(error: unknown) {
  return error instanceof AssistantBridgeRequestError
    ? discoveryIssues.find(issue => issue === error.code)
    : undefined;
}

export function browserClientPlatform(): "windows" | "darwin" | "linux" | "" {
  if (typeof navigator === "undefined") return "";
  const userAgentData = (navigator as Navigator & {
    userAgentData?: { platform?: string };
  }).userAgentData;
  const value = `${userAgentData?.platform || navigator.platform || ""} ${navigator.userAgent || ""}`;
  if (/windows|win32|win64/i.test(value)) return "windows";
  if (/macintosh|macintel|mac os/i.test(value)) return "darwin";
  if (/linux/i.test(value)) return "linux";
  return "";
}

function originIdentity(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;
  const match = /^(https?):\/\/([^/?#@\\\s]+)\/?$/i.exec(value);
  if (!match || match[0] !== value) return undefined;
  // Go's OriginIdentity preserves an explicit port and treats localhost as 127.0.0.1.
  const host = match[2].toLowerCase().replace(/^localhost(?=:|$)/, "127.0.0.1");
  return `${match[1].toLowerCase()}://${host}`;
}

function loopbackHost(host: string): boolean {
  return host === "localhost" || host === "[::1]" || /^127(?:\.\d{1,3}){3}$/.test(host) || /^\[::ffff:7f[\da-f]{2}:/.test(host);
}

function configuredBridgeBase(value: string): string | undefined {
  const identity = originIdentity(value);
  if (!identity?.startsWith("http://") || !/:\d+$/.test(identity)) return undefined;
  try {
    const url = new URL(identity);
    if (loopbackHost(url.hostname)) {
      return `${url.origin}/v1`;
    }
  } catch { return undefined; }
  return undefined;
}

async function readDiscoveryJSON(url: string): Promise<Record<string, unknown> | null> {
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 1200);
  try {
    const response = await fetch(url, { cache: "no-store", credentials: "omit", redirect: "error", signal: controller.signal });
    return response.ok ? await response.json() as Record<string, unknown> | null : null;
  } catch { return null; }
  finally { window.clearTimeout(timeout); }
}

async function probeAssistantBridge(base: string, origin: string, scope: string, platform: string, deploymentID: string): Promise<BridgeProbeResult> {
  const health = await readDiscoveryJSON(`${base}/health`);
  if (health?.service !== "lazymind-assistant-bridge" || health.scope !== scope || originIdentity(health.origin) !== origin) return;
  if (health.ready !== true || health.desktop_owned_home !== false || typeof health.platform !== "string" || !health.platform) return;
  if (typeof health.version !== "string" || !health.version) return;
  if (health.version !== DEVELOPER_BRIDGE_PROTOCOL) return ASSISTANT_BRIDGE_VERSION_MISMATCH;
  if (health.deployment_id !== deploymentID) return ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH;
  if (health.platform !== platform) return ASSISTANT_BRIDGE_PLATFORM_MISMATCH;
  if (typeof health.instance_id !== "string" || !health.instance_id || typeof health.build_id !== "string" || !health.build_id ||
      typeof health.home !== "string" || !health.home || typeof health.pid !== "number" ||
      !Number.isInteger(health.pid) || health.pid <= 0) return;
  return { base, instanceID: health.instance_id, deploymentID };
}

function readPageDeployment(): Promise<string> {
  if (deploymentRead) return deploymentRead;
  deploymentRead = readDiscoveryJSON(`${window.location.origin}/_local/assistant-bridge-deployment`).then(metadata => {
    const deploymentID = metadata?.deployment_id;
    if (typeof deploymentID !== "string" || !/^[\x21-\x7e]{1,256}$/.test(deploymentID)) {
      throw new AssistantBridgeRequestError("This page could not verify its LazyMind deployment.", ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN);
    }
    if (pageDeploymentID && pageDeploymentID !== deploymentID) {
      throw new AssistantBridgeRequestError("The LazyMind deployment changed while this page was open.", ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH);
    }
    pageDeploymentID = deploymentID;
    return deploymentID;
  }).finally(() => { deploymentRead = undefined; });
  return deploymentRead;
}

export function primeAssistantBridgeDeployment() {
  if (assistantBridgeRuntimeMode() === "desktop" || !loopbackHost(window.location.hostname)) return;
  void readPageDeployment().catch(() => {});
}

function unavailableBridge() {
  return new AssistantBridgeRequestError("Assistant Bridge is unavailable for this deployment.", "bridge_unavailable");
}

function selectAssistantBridge(results: BridgeProbeResult[]): DiscoveredBridge {
  const matches = results.filter(result => typeof result === "object");
  if (matches.length === 1) return matches[0];
  if (matches.length > 1) {
    throw new AssistantBridgeRequestError("Multiple Assistant Bridge instances match this deployment.", ASSISTANT_BRIDGE_AMBIGUOUS);
  }
  if (results.includes(ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH)) {
    throw new AssistantBridgeRequestError("Assistant Bridge belongs to another LazyMind deployment.", ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH);
  }
  if (results.includes(ASSISTANT_BRIDGE_VERSION_MISMATCH)) {
    throw new AssistantBridgeRequestError("The local Assistant Bridge uses an incompatible protocol version.", ASSISTANT_BRIDGE_VERSION_MISMATCH);
  }
  if (results.includes(ASSISTANT_BRIDGE_PLATFORM_MISMATCH)) {
    throw new AssistantBridgeRequestError("The local Assistant Bridge is running on another platform.", ASSISTANT_BRIDGE_PLATFORM_MISMATCH);
  }
  throw unavailableBridge();
}

async function findAssistantBridge(): Promise<DiscoveredBridge> {
  const origin = typeof window !== "undefined" ? originIdentity(window.location.origin) : undefined;
  const platform = browserClientPlatform();
  const mode = assistantBridgeRuntimeMode();
  if (!origin || !platform || mode === "desktop" || !loopbackHost(window.location.hostname)) throw unavailableBridge();
  const scope = mode === "local" ? "local" : "compose";
  const configured = import.meta.env.VITE_LAZYMIND_ASSISTANT_BRIDGE_URL;
  const base = configured ? configuredBridgeBase(configured) : undefined;
  if (configured && !base) throw unavailableBridge();

  const deploymentID = await readPageDeployment();
  const probe = (base: string) => probeAssistantBridge(base, origin, scope, platform, deploymentID);
  if (base) return selectAssistantBridge([await probe(base)]);

  const previous = discoveredBridge;
  if (previous?.deploymentID === deploymentID) {
    const verified = await probe(previous.base);
    if (typeof verified === "object" && verified.instanceID === previous.instanceID) return verified;
    const remaining = await Promise.all(BRIDGE_BASES.filter(candidate => candidate !== previous.base).map(probe));
    return selectAssistantBridge([verified, ...remaining]);
  }
  return selectAssistantBridge(await Promise.all(BRIDGE_BASES.map(probe)));
}

function discoverAssistantBridge(): Promise<DiscoveredBridge> {
  if (bridgeDiscovery) return bridgeDiscovery;
  if (discoveryFailure && Date.now() < discoveryFailure.retryAt) return Promise.reject(discoveryFailure.error);
  bridgeDiscovery = findAssistantBridge().then(bridge => {
    discoveredBridge = bridge;
    retryAssistantBridgeDiscovery();
    return bridge;
  }, error => {
    discoveredBridge = undefined;
    discoveryFailure = { error, retryAt: Date.now() + discoveryBackoffMs };
    discoveryBackoffMs = Math.min(30_000, discoveryBackoffMs * 2);
    throw error;
  }).finally(() => { bridgeDiscovery = undefined; });
  return bridgeDiscovery;
}

interface SessionUser {
  token: string;
  sessionId?: string;
  refreshToken?: string;
  username?: string;
  role?: string;
  tenantId?: string;
  tenant_id?: string;
}

export interface LocalAssistantSession {
  server_url: string;
  username?: string;
  access_token: string;
  refresh_token: string;
  role?: string;
  tenant_id?: string;
}

export interface LocalAssistantSessionClear {
  expected_session: LocalAssistantSession;
  allow_renewed?: boolean;
}

interface DesktopSessionBridge {
  assistantSessionSet?: (session: LocalAssistantSession) => Promise<unknown> | unknown;
  assistantSessionClear?: (request: LocalAssistantSessionClear) => Promise<unknown> | unknown;
}

function getDesktopSessionBridge(): DesktopSessionBridge | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as Window & { lazymindDesktop?: DesktopSessionBridge }).lazymindDesktop;
}

export async function assistantBridgeFetch(
  path: string,
  init: RequestInit | undefined,
  timeoutMs: number,
): Promise<Response> {
  return requestAtBridge(await discoverAssistantBridge(), path, init, timeoutMs, async response => response);
}

async function requestAtBridge<T>(
  bridge: DiscoveredBridge,
  path: string,
  init: RequestInit | undefined,
  timeoutMs: number,
  read: (response: Response) => Promise<T>,
): Promise<T> {
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), timeoutMs);
  try {
    const headers = new Headers(init?.headers);
    const platform = browserClientPlatform();
    if (platform) headers.set(CLIENT_PLATFORM_HEADER, platform);
    headers.set(BRIDGE_INSTANCE_HEADER, bridge.instanceID);
    headers.set(BRIDGE_DEPLOYMENT_HEADER, bridge.deploymentID);
    const response = await fetch(`${bridge.base}${path}`, {
      ...init,
      headers,
      credentials: "omit",
      redirect: "error",
      signal: init?.signal ? AbortSignal.any([init.signal, controller.signal]) : controller.signal,
    });
    return await read(response);
  } catch (error) {
    const invalidatesDiscovery = error instanceof AssistantBridgeRequestError
      ? error.code === ASSISTANT_BRIDGE_IDENTITY_CHANGED
      : !init?.signal?.aborted && !controller.signal.aborted;
    if (invalidatesDiscovery && discoveredBridge === bridge) discoveredBridge = undefined;
    throw error;
  } finally {
    window.clearTimeout(timeout);
  }
}

export async function assistantBridgeJSON<T>(
  path: string,
  init: RequestInit | undefined,
  timeoutMs: number,
): Promise<T> {
  return jsonAtBridge(await discoverAssistantBridge(), path, init, timeoutMs);
}

function jsonAtBridge<T>(bridge: DiscoveredBridge, path: string, init: RequestInit | undefined, timeoutMs: number): Promise<T> {
  return requestAtBridge(bridge, path, init, timeoutMs, async response => {
    const payload = await response.json() as T & {
      code?: string;
      error?: string;
      client_platform?: string;
      bridge_platform?: string;
    };
    if (!response.ok) {
      throw new AssistantBridgeRequestError(
        payload?.error || `Assistant Bridge returned HTTP ${response.status}`,
        payload?.code,
        payload?.client_platform,
        payload?.bridge_platform,
      );
    }
    return payload;
  });
}

function assistantSession(user: SessionUser | null, serverURL: string): LocalAssistantSession | undefined {
  if (!user?.token || !user.refreshToken) return;
  return {
    server_url: serverURL,
    username: user.username,
    access_token: user.token,
    refresh_token: user.refreshToken,
    role: user.role,
    tenant_id: user.tenantId || user.tenant_id,
  };
}

function storedSessionDeployment(sessionId: string | undefined): string | undefined {
  if (!sessionId) return;
  const raw = localStorage.getItem(SESSION_DEPLOYMENT_KEY);
  if (!raw) return;
  const binding = JSON.parse(raw) as { sessionId?: string; deploymentID?: string } | null;
  if (binding?.sessionId === sessionId) return binding.deploymentID;
}

export async function recordAssistantBridgeLogin(getSessionId: () => string | undefined) {
  if (assistantBridgeRuntimeMode() !== "cloud" || !loopbackHost(window.location.hostname)) return;
  const sessionId = getSessionId();
  if (!sessionId) return;
  try {
    const deploymentID = pageDeploymentID ?? await readPageDeployment();
    if (getSessionId() === sessionId) {
      localStorage.setItem(SESSION_DEPLOYMENT_KEY, JSON.stringify({ sessionId, deploymentID }));
    }
  } catch {
    // Sign-in also works in deployments where Assistant Bridge is unavailable.
  }
}

function assertSessionDeployment(bridge: DiscoveredBridge, expectedDeployment: string | undefined) {
  if (expectedDeployment && bridge.deploymentID !== expectedDeployment) {
    throw new AssistantBridgeRequestError("Sign in again to use Assistant Bridge with the current deployment.", ASSISTANT_BRIDGE_SESSION_UNVERIFIED);
  }
}

function verifyBrowserSession(bridge: DiscoveredBridge, sessionId: string | undefined) {
  // Local mode receives fresh credentials from its admin-session endpoint at startup.
  if (assistantBridgeRuntimeMode() === "local") return;
  const stored = storedSessionDeployment(sessionId);
  if (!stored) {
    throw new AssistantBridgeRequestError("Sign in again to verify this LazyMind login for Assistant Bridge.", ASSISTANT_BRIDGE_SESSION_UNVERIFIED);
  }
  assertSessionDeployment(bridge, stored);
}

let sessionWrites = Promise.resolve<unknown>(undefined);
let lastSyncedSession: { bridge: DiscoveredBridge; body: string } | undefined;
let logoutRevision = 0;

function queueSessionWrite<T>(write: () => Promise<T>): Promise<T> {
  const next = sessionWrites.catch(() => {}).then(write);
  sessionWrites = next;
  return next;
}

function assertCurrentSession(isCurrent: () => boolean) {
  if (!isCurrent()) throw new AssistantBridgeRequestError("The LazyMind session changed during this request.", "bridge_session_changed");
}

function syncBrowserSession(bridge: DiscoveredBridge, sessionId: string | undefined, body: string, timeoutMs: number, isCurrent: () => boolean): Promise<void> {
  return queueSessionWrite(async () => {
    assertCurrentSession(isCurrent);
    verifyBrowserSession(bridge, sessionId);
    const previous = lastSyncedSession?.bridge;
    if (lastSyncedSession?.body === body && previous?.instanceID === bridge.instanceID &&
      previous.deploymentID === bridge.deploymentID && previous.base === bridge.base) return;
    lastSyncedSession = undefined;
    await jsonAtBridge(bridge, "/session", {
      method: "POST", headers: { "Content-Type": "application/json" }, body,
    }, timeoutMs);
    lastSyncedSession = { bridge, body };
  });
}

// The session write and its dependent request must use the same discovered instance.
export async function assistantBridgeSessionJSON<T>(
  getUser: () => SessionUser | null,
  path: string,
  init: RequestInit | undefined,
  timeoutMs: number,
  sessionTimeoutMs: number,
): Promise<T> {
  const revision = logoutRevision;
  const bridge = await discoverAssistantBridge();
  const user = getUser();
  const session = assistantSession(user, window.location.origin);
  const body = JSON.stringify(session);
  const isCurrent = () => {
    const current = getUser();
    return revision === logoutRevision && user?.sessionId === current?.sessionId &&
      body === JSON.stringify(assistantSession(current, window.location.origin));
  };
  if (session) await syncBrowserSession(bridge, user?.sessionId, body, sessionTimeoutMs, isCurrent);
  else lastSyncedSession = undefined;
  assertCurrentSession(isCurrent);
  return jsonAtBridge(bridge, path, init, timeoutMs);
}

export async function syncLocalAssistantSession(user: SessionUser | null, serverURL: string, timeoutMs: number): Promise<void> {
  const session = assistantSession(user, serverURL);
  if (!session) return;
  const desktopBridge = getDesktopSessionBridge();
  if (desktopBridge?.assistantSessionSet) {
    await desktopBridge.assistantSessionSet(session);
    return;
  }
  const revision = logoutRevision;
  await syncBrowserSession(await discoverAssistantBridge(), user?.sessionId, JSON.stringify(session), timeoutMs, () => revision === logoutRevision);
}

export async function clearLocalAssistantSession(
  timeoutMs = 15_000,
  expected?: LocalAssistantSession,
  allowRenewed = false,
  sessionId?: string,
): Promise<void> {
  if (typeof window === "undefined" || !expected) return;
  const request: LocalAssistantSessionClear = { expected_session: expected, allow_renewed: allowRenewed };
  const desktopBridge = getDesktopSessionBridge();
  if (desktopBridge?.assistantSessionClear) {
    await desktopBridge.assistantSessionClear(request);
    return;
  }
  logoutRevision += 1;
  const localMode = assistantBridgeRuntimeMode() === "local";
  const expectedDeployment = localMode ? undefined : storedSessionDeployment(sessionId);
  if (!localMode && !expectedDeployment) return;
  await queueSessionWrite(async () => {
    lastSyncedSession = undefined;
    // Explicit logout should look for a restarted Bridge even during discovery backoff.
    retryAssistantBridgeDiscovery();
    const bridge = await discoverAssistantBridge();
    assertSessionDeployment(bridge, expectedDeployment);
    await jsonAtBridge(bridge, "/session", {
      method: "DELETE", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request),
    }, timeoutMs);
  });
}
