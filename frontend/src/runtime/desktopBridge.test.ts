import { browserClientPlatform, recordAssistantBridgeLogin, retryAssistantBridgeDiscovery } from "./assistantSession";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  user: vi.fn(),
}));

vi.mock("./mode", async (importOriginal) => ({
  ...await importOriginal<typeof import("./mode")>(),
  isDesktopRuntime: () => false,
}));
vi.mock("@/components/auth", () => ({
  AgentAppsAuth: { getUserInfo: mocks.user },
}));

import {
  restartRuntime,
  openNotificationSettings,
  agentExecutableBindings,
  authorizeLocalWorkspace,
  agentIntegrationStatuses,
  readAgentIntegrationStatus,
  agentIntegrationAction,
  bindAgentExecutable,
  executorIntegrationAction,
  executorIntegrationPolicies,
  reauthorizeLocalWorkspace,
  selectLocalWorkspace,
} from "./desktopBridge";

const bridgeBase = "http://127.0.0.1:19091/v1";
const browserSession = { sessionId: "login", token: "access", refreshToken: "refresh" };

function installDesktop(value: object) {
  Object.defineProperty(window, "lazymindDesktop", { configurable: true, value });
}

let lastInstance = 0;

function mockBridgeRequests() {
  const instance = `instance-${++lastInstance}`;
  const request = vi.fn<typeof fetch>();
  vi.spyOn(globalThis, "fetch").mockImplementation((input, init) => {
    if (String(input).endsWith("/_local/assistant-bridge-deployment")) {
      return Promise.resolve(Response.json({ deployment_id: "deployment" }));
    }
    if (String(input).endsWith("/health")) {
      return Promise.resolve(new Response(JSON.stringify({
        service: "lazymind-assistant-bridge", version: "v15", deployment_id: "deployment", scope: "compose", platform: browserClientPlatform(),
        origin: window.location.origin, home: "/test/bridge", pid: 600, instance_id: instance, build_id: "build",
        desktop_owned_home: false, ready: true,
      })));
    }
    return request(input, init);
  });
  return request;
}

describe("browser Assistant Bridge session synchronization", () => {
  beforeEach(async () => {
    // These tests cover session/action ordering; automatic discovery has its own suite.
    vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19091");
    vi.stubEnv("VITE_LAZYMIND_MODE", "cloud");
    vi.restoreAllMocks();
    retryAssistantBridgeDiscovery();
    vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
    mocks.user.mockReset();
    mocks.user.mockReturnValue(browserSession);
    localStorage.clear();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(Response.json({ deployment_id: "deployment" }));
    await recordAssistantBridgeLogin(() => "login");
    vi.mocked(fetch).mockRestore();
    Reflect.deleteProperty(window, "lazymindDesktop");
  });

  afterEach(() => { vi.unstubAllEnvs(); localStorage.clear(); });

  it("reads the requested agent through the native desktop bridge when available", async () => {
    mocks.user.mockReturnValue(null);
    const status = { agent: "deepseek-harness", state: "enabled" };
    Object.defineProperty(window, "lazymindDesktop", {
      configurable: true, value: { agentIntegrationStatuses: async () => ({ agents: { "deepseek-harness": status } }) },
    });
    await expect(readAgentIntegrationStatus("deepseek-harness")).resolves.toEqual(status);
  });

  it("passes the Electron status timeout through to the Agent settings page", async () => {
    mocks.user.mockReturnValue(null);
    Object.defineProperty(window, "lazymindDesktop", {
      configurable: true,
      value: { agentIntegrationStatuses: async () => ({ agents: {}, reason: "agent_status_timeout" }) },
    });
    await expect(agentIntegrationStatuses()).resolves.toEqual({ ok: false, reason: "agent_status_timeout" });
  });

  it.each([
    { name: "slow DSH status", request: () => agentIntegrationStatuses(), delay: 20_000, ok: true },
    { name: "slow DSH disconnect", request: () => agentIntegrationAction("deepseek-harness", "disconnect"), delay: 20_000, ok: true },
    { name: "stalled DSH disconnect", request: () => agentIntegrationAction("deepseek-harness", "disconnect"), delay: 65_000, ok: false },
    { name: "slow Codex connect", request: () => agentIntegrationAction("codex", "connect"), delay: 119_999, ok: true },
    { name: "stalled Codex connect", request: () => agentIntegrationAction("codex", "connect"), delay: 120_001, ok: false },
    { name: "slow WorkBuddy connect", request: () => agentIntegrationAction("workbuddy", "connect"), delay: 100_000, ok: true },
  ])("handles $name within a bounded request budget", async ({ request, delay, ok }) => {
    vi.useFakeTimers();
    try {
      mockBridgeRequests()
        .mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }))
        .mockImplementationOnce((_url, init) => new Promise((resolve, reject) => {
          const timer = setTimeout(() => resolve(new Response(JSON.stringify({
            agents: {}, agent: "deepseek-harness", state: "ready",
          }), { status: 200 })), delay);
          init?.signal?.addEventListener("abort", () => {
            clearTimeout(timer);
            reject(new DOMException("Request timed out", "AbortError"));
          }, { once: true });
        }));
      const result = request();
      await vi.advanceTimersByTimeAsync(delay);
      expect((await result).ok).toBe(ok);
    } finally {
      vi.useRealTimers();
    }
  });

  it("forwards workspace selection tokens through the narrow Desktop bridge", async () => {
    const select = vi.fn().mockResolvedValue({ canceled: false, selection_token: "selection" });
    const reauthorize = vi.fn().mockResolvedValue({ canceled: true });
    const authorize = vi.fn().mockResolvedValue({ workspace_id: "grant" });
    Object.defineProperty(window, "lazymindDesktop", {
      configurable: true,
      value: {
        selectLocalWorkspace: select,
        reauthorizeLocalWorkspace: reauthorize,
        authorizeLocalWorkspace: authorize,
      },
    });

    await expect(selectLocalWorkspace()).resolves.toMatchObject({ selection_token: "selection" });
    await expect(reauthorizeLocalWorkspace("grant")).resolves.toEqual({ canceled: true });
    await expect(authorizeLocalWorkspace("selection")).resolves.toMatchObject({ workspace_id: "grant" });
    expect(reauthorize).toHaveBeenCalledWith("grant");
    expect(authorize).toHaveBeenCalledWith("selection");
  });

  it.each([
    { refresh: false, user: null },
    { refresh: false, user: browserSession },
    { refresh: true, user: browserSession },
  ])("reads Desktop status with refresh=$refresh and session=$user", async ({ refresh, user }) => {
    mocks.user.mockReturnValue(user);
    const status = { agent: "codex", display_name: "Codex", state: "ready" };
    const read = vi.fn().mockResolvedValue({ agents: { codex: status } });
    const set = vi.fn().mockResolvedValue({ ok: true });
    const clear = vi.fn();
    installDesktop({ agentIntegrationStatuses: read, assistantSessionSet: set, assistantSessionClear: clear });
    const fetchMock = mockBridgeRequests();

    await expect(agentIntegrationStatuses(refresh)).resolves.toEqual({ ok: true, data: { codex: status } });
    expect(read.mock.calls).toEqual([[refresh]]);
    if (user) {
      expect(set).toHaveBeenCalledWith(expect.objectContaining({ access_token: user.token, refresh_token: user.refreshToken }));
      expect(set.mock.invocationCallOrder[0]).toBeLessThan(read.mock.invocationCallOrder[0]);
    } else {
      expect(set).not.toHaveBeenCalled();
    }
    expect(clear).not.toHaveBeenCalled();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("sends the current web session before reading Agent status", async () => {
    vi.spyOn(navigator, "platform", "get").mockReturnValue("Win32");
    mocks.user.mockReturnValue({
      sessionId: "login",
      username: "admin",
      token: "access",
      refreshToken: "refresh",
      role: "system-admin",
      tenantId: "tenant",
    });
    const fetchMock = mockBridgeRequests()
      .mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ agents: {} }), { status: 200 }));

    const result = await agentIntegrationStatuses();

    expect(result).toEqual({ ok: true, data: {} });
    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      "http://127.0.0.1:19091/v1/session",
      expect.objectContaining({ method: "POST" }),
    );
    const init = fetchMock.mock.calls[0][1] as RequestInit;
    expect(JSON.parse(String(init.body))).toMatchObject({
      server_url: window.location.origin,
      access_token: "access",
      refresh_token: "refresh",
    });
    const platformHeader = new Headers(init.headers).get(
      "X-LazyMind-Client-Platform",
    );
    expect(platformHeader).not.toBeNull();
    expect(platformHeader || "").toMatch(/^(windows|darwin|linux)$/);
    expect(fetchMock.mock.calls[1][0]).toBe("http://127.0.0.1:19091/v1/agents");
  });

  it.each([
    { operation: "policy read", request: executorIntegrationPolicies, path: "/executors", signedIn: false },
    { operation: "session synchronization", request: agentIntegrationStatuses, path: "/session", signedIn: true },
  ])("preserves a structured platform mismatch during $operation", async ({ request, path, signedIn }) => {
    mocks.user.mockReturnValue(signedIn ? browserSession : null);
    const error = "LazyMind is open on windows, but Assistant Bridge is running on linux.";
    const fetchMock = mockBridgeRequests().mockResolvedValueOnce(Response.json({
      code: "platform_mismatch", error, client_platform: "windows", bridge_platform: "linux",
    }, { status: 409 }));

    await expect(request()).resolves.toMatchObject({
      ok: false, reason: "platform_mismatch",
      error: { message: error, code: "platform_mismatch", clientPlatform: "windows", bridgePlatform: "linux" },
    });
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([bridgeBase + path]);
  });

  const agent = { agent: "deepseek-harness", state: "ready", enabled: false };
  const executors = { codex: { provider: "codex", enabled: false } };
  const permission = { provider: "workbuddy", enabled: false };
  const bindings = { "codex-cli": "D:\Agents\codex.cmd" };
  const binding = { target: "cursor-cli", configured: true, path: "D:\Agents\cursor-agent.exe" };
  it.each([
    {
      name: "Agent statuses without credentials", request: agentIntegrationStatuses, path: "/agents",
      response: { agents: {} }, result: { ok: true, data: {} },
    },
    {
      name: "explicit installation refresh", request: () => agentIntegrationStatuses(true), path: "/agents?refresh_installations=true",
      response: { agents: {} }, result: { ok: true, data: {} }, sync: true,
    },
    {
      name: "individual Agent status", request: () => readAgentIntegrationStatus("deepseek-harness"), path: "/agents/deepseek-harness",
      response: agent, result: agent,
    },
    {
      name: "executor policies", request: executorIntegrationPolicies, path: "/executors",
      response: { executors }, result: { ok: true, data: executors },
    },
    {
      name: "executor permission change", request: () => executorIntegrationAction("workbuddy", "disable"),
      path: "/executors/workbuddy/disable", method: "POST",
      response: permission, result: { ok: true, data: permission },
    },
    {
      name: "host-local bindings", request: agentExecutableBindings, path: "/bindings", signedIn: true,
      response: { bindings }, result: { ok: true, data: bindings },
    },
    {
      name: "host-local binding update", request: () => bindAgentExecutable("cursor-cli", binding.path),
      path: "/bindings/cursor-cli", method: "PUT", body: { path: binding.path }, signedIn: true,
      response: binding, result: { ok: true, data: binding },
    },
  ])("routes $name to the browser Bridge", async ({ request, path, method, body, signedIn, response, result, sync }) => {
    mocks.user.mockReturnValue(signedIn || sync ? browserSession : null);
    const fetchMock = mockBridgeRequests();
    if (sync) fetchMock.mockResolvedValueOnce(Response.json({ ok: true }));
    fetchMock.mockResolvedValueOnce(Response.json(response));

    await expect(request()).resolves.toEqual(result);
    const requests = fetchMock.mock.calls.map(([url, init]) => [url, init?.method ?? "GET"]);
    expect(requests).toEqual([
      ...(sync ? [[bridgeBase + "/session", "POST"]] : []),
      [bridgeBase + path, method ?? "GET"],
    ]);
    if (body) expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual(body);
  });

});

describe("native notification settings bridge", () => {
  afterEach(() => { Reflect.deleteProperty(window, "lazymindDesktop"); });

  it("supports existing clients without the new command and reports launch failures", async () => {
    Object.defineProperty(window, "lazymindDesktop", { configurable: true, value: {} });
    expect(await openNotificationSettings()).toEqual({ ok: false, reason: "unavailable" });
    const open = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(window, "lazymindDesktop", { configurable: true, value: { openNotificationSettings: open } });
    expect(await openNotificationSettings()).toEqual({ ok: true });
    expect(open).toHaveBeenCalledWith();
    const error = new Error("OS launch failed");
    open.mockRejectedValueOnce(error);
    expect(await openNotificationSettings()).toEqual({ ok: false, reason: "failed", error });
  });
});

 it("preserves the page during component activation and returns the real restart error", async () => {
  const restart = vi.fn().mockResolvedValue({ overallStatus: "ready" });
  Object.defineProperty(window, "lazymindDesktop", { configurable: true, value: { restartRuntime: restart } });
  expect(await restartRuntime({ reload: false })).toEqual({ ok: true });
  expect(restart).toHaveBeenCalledWith({ reload: false });
  const error = new Error("runtime did not become ready");
  restart.mockRejectedValue(error);
  expect(await restartRuntime({ reload: false })).toEqual({ ok: false, reason: "failed", error });
});
