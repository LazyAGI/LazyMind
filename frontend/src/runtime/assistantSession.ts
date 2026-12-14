import { resolveRuntimeMode } from "./mode";

const DEVELOPER_BRIDGE_PROTOCOL = "v13";
const BRIDGE_BASES = Array.from({ length: 10 }, (_, index) => `http://127.0.0.1:${19091 + index}/v1`);
const CLIENT_PLATFORM_HEADER = "X-LazyMind-Client-Platform";
export const ASSISTANT_BRIDGE_PLATFORM_MISMATCH = "platform_mismatch";
export const ASSISTANT_BRIDGE_VERSION_MISMATCH = "bridge_version_mismatch";

interface DiscoveredBridge {
  base: string;
  instanceID: string;
}

type BridgeProbeResult = DiscoveredBridge | typeof ASSISTANT_BRIDGE_PLATFORM_MISMATCH
  | typeof ASSISTANT_BRIDGE_VERSION_MISMATCH | undefined;

let discoveredBridge: DiscoveredBridge | undefined;
let bridgeDiscovery: Promise<DiscoveredBridge> | undefined;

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
  if (error instanceof AssistantBridgeRequestError &&
      (error.code === ASSISTANT_BRIDGE_PLATFORM_MISMATCH || error.code === ASSISTANT_BRIDGE_VERSION_MISMATCH)) {
    return error.code;
  }
  return undefined;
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

function configuredBridgeBase(value: string): string | undefined {
  const identity = originIdentity(value);
  if (!identity?.startsWith("http://") || !/:\d+$/.test(identity)) return undefined;
  try {
    const url = new URL(identity);
    const host = url.hostname;
    if (host === "[::1]" || /^127(?:\.\d{1,3}){3}$/.test(host) || /^\[::ffff:7f[\da-f]{2}:/.test(host)) {
      return `${url.origin}/v1`;
    }
  } catch { return undefined; }
  return undefined;
}

async function probeAssistantBridge(base: string, origin: string, scope: string, platform: string): Promise<BridgeProbeResult> {
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 1200);
  try {
    const response = await fetch(`${base}/health`, { cache: "no-store", redirect: "error", signal: controller.signal });
    if (!response.ok) return undefined;
    const health = await response.json() as Record<string, unknown> | null;
    if (health?.service !== "lazymind-assistant-bridge" || health.scope !== scope || originIdentity(health.origin) !== origin) {
      return undefined;
    }
    if (typeof health.version !== "string" || !health.version) return undefined;
    if (health.version !== DEVELOPER_BRIDGE_PROTOCOL) return ASSISTANT_BRIDGE_VERSION_MISMATCH;
    if (health.ready !== true || health.desktop_owned_home !== false || typeof health.platform !== "string" || !health.platform) {
      return undefined;
    }
    if (health.platform !== platform) return ASSISTANT_BRIDGE_PLATFORM_MISMATCH;
    if (typeof health.instance_id !== "string" || !health.instance_id || typeof health.build_id !== "string" || !health.build_id ||
        typeof health.home !== "string" || !health.home || typeof health.pid !== "number" ||
        !Number.isInteger(health.pid) || health.pid <= 0) return undefined;
    return { base, instanceID: health.instance_id };
  } catch { return undefined; }
  finally { window.clearTimeout(timeout); }
}

function unavailableBridge() {
  return new AssistantBridgeRequestError("未找到当前环境的 Assistant Bridge。开发环境可运行 make assistant-bridge-start 后重试。", "bridge_unavailable");
}

function selectAssistantBridge(results: BridgeProbeResult[]): DiscoveredBridge {
  const matches = results.filter(result => typeof result === "object");
  if (matches.length === 1) return matches[0];
  if (matches.length > 1) {
    throw new AssistantBridgeRequestError("多个 Assistant Bridge 匹配当前环境。请保留一个实例后重试。", "bridge_ambiguous");
  }
  if (results.includes(ASSISTANT_BRIDGE_VERSION_MISMATCH)) {
    throw new AssistantBridgeRequestError("The local Assistant Bridge uses an incompatible protocol version.", ASSISTANT_BRIDGE_VERSION_MISMATCH);
  }
  if (results.includes(ASSISTANT_BRIDGE_PLATFORM_MISMATCH)) {
    throw new AssistantBridgeRequestError("The local Assistant Bridge is running on another platform.", ASSISTANT_BRIDGE_PLATFORM_MISMATCH);
  }
  throw unavailableBridge();
}

async function discoverAssistantBridge(): Promise<DiscoveredBridge> {
  const origin = typeof window !== "undefined" ? originIdentity(window.location.origin) : undefined;
  const platform = browserClientPlatform();
  const mode = resolveRuntimeMode({ VITE_LAZYMIND_MODE: import.meta.env.VITE_LAZYMIND_MODE });
  if (!origin || !platform || mode === "desktop") throw unavailableBridge();
  const scope = mode === "local" ? "local" : "compose";
  const probe = (base: string) => probeAssistantBridge(base, origin, scope, platform);

  const configured = import.meta.env.VITE_LAZYMIND_ASSISTANT_BRIDGE_URL;
  if (configured) {
    const base = configuredBridgeBase(configured);
    if (!base) throw unavailableBridge();
    return selectAssistantBridge([await probe(base)]);
  }

  const previous = discoveredBridge;
  if (previous) {
    // The same port can serve a different deployment or instance after a restart.
    const verified = await probe(previous.base);
    if (typeof verified === "object" && verified.instanceID === previous.instanceID) return verified;
    if (discoveredBridge === previous) discoveredBridge = undefined;
  }

  if (!bridgeDiscovery) {
    bridgeDiscovery = Promise.all(BRIDGE_BASES.map(probe))
      .then(results => {
        discoveredBridge = selectAssistantBridge(results);
        return discoveredBridge;
      })
      .finally(() => { bridgeDiscovery = undefined; });
  }
  return bridgeDiscovery;
}

interface SessionUser {
  token: string;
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
  const bridge = await discoverAssistantBridge();
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), timeoutMs);
  try {
    const headers = new Headers(init?.headers);
    const platform = browserClientPlatform();
    if (platform) headers.set(CLIENT_PLATFORM_HEADER, platform);
    // Do not forward credentials to a redirect or replay a failed mutation.
    return await fetch(`${bridge.base}${path}`, {
      ...init,
      headers,
      redirect: "error",
      signal: init?.signal ? AbortSignal.any([init.signal, controller.signal]) : controller.signal,
    });
  } catch (error) {
    if (discoveredBridge?.instanceID === bridge.instanceID) discoveredBridge = undefined;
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
  const response = await assistantBridgeFetch(path, init, timeoutMs);
  const payload = await response.json().catch(() => ({})) as T & {
    code?: string;
    error?: string;
    client_platform?: string;
    bridge_platform?: string;
  };
  if (!response.ok) {
    throw new AssistantBridgeRequestError(
      payload.error || `Assistant Bridge returned HTTP ${response.status}`,
      payload.code,
      payload.client_platform,
      payload.bridge_platform,
    );
  }
  return payload;
}

export async function syncLocalAssistantSession(
  user: SessionUser | null,
  serverURL: string,
  timeoutMs: number,
): Promise<void> {
  if (!user?.token || !user.refreshToken) {
    // Missing browser state does not identify which connector login to clear.
    // Explicit logout supplies a matching snapshot through the clear operation.
    return;
  }
  const session: LocalAssistantSession = {
    server_url: serverURL,
    username: user.username,
    access_token: user.token,
    refresh_token: user.refreshToken,
    role: user.role,
    tenant_id: user.tenantId || user.tenant_id,
  };
  const desktopBridge = getDesktopSessionBridge();
  if (desktopBridge?.assistantSessionSet) {
    await desktopBridge.assistantSessionSet(session);
    return;
  }
  await assistantBridgeJSON(
    "/session",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(session),
    },
    timeoutMs,
  );
}

export async function clearLocalAssistantSession(
  timeoutMs = 15_000,
  expected?: LocalAssistantSession,
  allowRenewed = false,
): Promise<void> {
  if (typeof window === "undefined" || !expected) return;
  const request: LocalAssistantSessionClear = { expected_session: expected, allow_renewed: allowRenewed };
  const desktopBridge = getDesktopSessionBridge();
  if (desktopBridge?.assistantSessionClear) {
    await desktopBridge.assistantSessionClear(request);
    return;
  }
  await assistantBridgeJSON("/session", {
    method: "DELETE", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request),
  }, timeoutMs);
}
