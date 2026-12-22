import { browserClientPlatform } from "./assistantSession";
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

function mockBridgeRequests() {
  const request = vi.fn<typeof fetch>();
  vi.spyOn(globalThis, "fetch").mockImplementation((input, init) => {
    if (String(input).endsWith("/health")) {
      return Promise.resolve(new Response(JSON.stringify({
        service: "lazymind-assistant-bridge", version: "v12", scope: "compose", platform: browserClientPlatform(), isolated: false,
      })));
    }
    return request(input, init);
  });
  return request;
}

describe("browser Assistant Bridge session synchronization", () => {
  beforeEach(() => {
    // These tests cover session/action ordering; automatic discovery has its own suite.
    vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19091");
    vi.stubEnv("VITE_LAZYMIND_MODE", "cloud");
    vi.restoreAllMocks();
    mocks.user.mockReset();
    mocks.user.mockReturnValue({ token: "access", refreshToken: "refresh" });
    Reflect.deleteProperty(window, "lazymindDesktop");
  });

  afterEach(() => { vi.unstubAllEnvs(); });

  it("passes an explicit refresh to the browser Assistant Bridge", async () => {
    const fetchMock = mockBridgeRequests().mockResolvedValue(new Response(JSON.stringify({ agents: {} }), { status: 200 }));
    await agentIntegrationStatuses(true);
    expect(fetchMock).toHaveBeenCalledWith("http://127.0.0.1:19091/v1/agents?refresh_installations=true", expect.anything());
  });

  it("reads only the requested agent from the browser bridge", async () => {
    mocks.user.mockReturnValue(null);
    const status = { agent: "deepseek-harness", state: "ready", enabled: false };
    const fetchMock = mockBridgeRequests().mockResolvedValue(Response.json(status));
    await expect(readAgentIntegrationStatus("deepseek-harness")).resolves.toEqual(status);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith("http://127.0.0.1:19091/v1/agents/deepseek-harness", expect.anything());
  });

  it("reads the requested agent through the native desktop bridge when available", async () => {
    mocks.user.mockReturnValue(null);
    const status = { agent: "deepseek-harness", state: "enabled" };
    const getStatus = vi.fn().mockResolvedValue({ agents: { "deepseek-harness": status } });
    Object.defineProperty(window, "lazymindDesktop", {
      configurable: true, value: { agentIntegrationStatuses: getStatus },
    });
    await expect(readAgentIntegrationStatus("deepseek-harness")).resolves.toEqual(status);
    expect(getStatus).toHaveBeenCalledWith(false, "deepseek-harness");
  });

  it("scopes manual discovery and executor checks to one browser card", async () => {
    mocks.user.mockReturnValue(null);
    const status = { agent: "codex", state: "ready" };
    const fetchMock = mockBridgeRequests()
      .mockResolvedValueOnce(Response.json(status))
      .mockResolvedValueOnce(Response.json({ executors: { codex: { provider: "codex" } } }));
    await expect(agentIntegrationStatuses(true, "codex")).resolves.toEqual({ ok: true, data: { codex: status } });
    await executorIntegrationPolicies("codex");
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
      "http://127.0.0.1:19091/v1/agents/codex?refresh_installations=true",
      "http://127.0.0.1:19091/v1/executors?provider=codex",
    ]);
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

  it("does not clear an unidentified connector login before reading status through Desktop IPC", async () => {
    mocks.user.mockReturnValue(null);
    const status = { agent: "codex", display_name: "Codex", state: "ready" };
    const desktopStatus = vi.fn().mockResolvedValue({ agents: { codex: status } });
    const sessionClear = vi.fn().mockResolvedValue({ ok: true });
    Object.defineProperty(window, "lazymindDesktop", {
      configurable: true,
      value: { agentIntegrationStatuses: desktopStatus, assistantSessionClear: sessionClear },
    });
    const fetchMock = mockBridgeRequests();

    const result = await agentIntegrationStatuses();

    expect(result).toEqual({ ok: true, data: { codex: status } });
    expect(sessionClear).not.toHaveBeenCalled();
    expect(desktopStatus).toHaveBeenCalledOnce();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it.each([false, true])("syncs the current session before Desktop status (refresh=%s)", async refresh => {
    mocks.user.mockReturnValue({ token: "new-access", refreshToken: "new-refresh" });
    const desktopStatus = vi.fn().mockResolvedValue({ agents: {} });
    const sessionSet = vi.fn().mockResolvedValue({ ok: true });
    Object.defineProperty(window, "lazymindDesktop", {
      configurable: true,
      value: { agentIntegrationStatuses: desktopStatus, assistantSessionSet: sessionSet },
    });
    const fetchMock = mockBridgeRequests();

    const result = await (refresh ? agentIntegrationStatuses(true) : agentIntegrationStatuses());

    expect(result).toEqual({ ok: true, data: {} });
    expect(sessionSet).toHaveBeenCalledWith(expect.objectContaining({
      access_token: "new-access", refresh_token: "new-refresh",
    }));
    expect(desktopStatus.mock.calls).toEqual([[refresh]]);
    expect(sessionSet.mock.invocationCallOrder[0]).toBeLessThan(desktopStatus.mock.invocationCallOrder[0]);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("sends the current web session before reading Agent status", async () => {
    vi.spyOn(navigator, "platform", "get").mockReturnValue("Win32");
    mocks.user.mockReturnValue({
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

  it("does not delete connector credentials just because this browser has no user", async () => {
    mocks.user.mockReturnValue(null);
    const fetchMock = mockBridgeRequests()
      .mockResolvedValueOnce(new Response(JSON.stringify({ agents: {} }), { status: 200 }));
    await agentIntegrationStatuses();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith("http://127.0.0.1:19091/v1/agents", expect.anything());
  });

  it("reads executor permissions from the local Bridge", async () => {
    mocks.user.mockReturnValue(null);
    const fetchMock = mockBridgeRequests()
      .mockResolvedValueOnce(new Response(JSON.stringify({
        executors: { codex: { provider: "codex", enabled: false } },
      }), { status: 200 }));

    const result = await executorIntegrationPolicies();

    expect(result).toEqual({
      ok: true,
      data: { codex: { provider: "codex", enabled: false } },
    });
    expect(fetchMock.mock.calls[0][0]).toBe("http://127.0.0.1:19091/v1/executors");
  });

  it("preserves a structured platform mismatch from the local Bridge", async () => {
    mocks.user.mockReturnValue(null);
    mockBridgeRequests().mockResolvedValueOnce(new Response(JSON.stringify({
      code: "platform_mismatch",
      error: "LazyMind is open on windows, but Assistant Bridge is running on linux.",
      client_platform: "windows",
      bridge_platform: "linux",
    }), { status: 409 }));

    const result = await executorIntegrationPolicies();

    expect(result).toMatchObject({
      ok: false,
      reason: "platform_mismatch",
      error: {
        message: "LazyMind is open on windows, but Assistant Bridge is running on linux.",
        code: "platform_mismatch",
        clientPlatform: "windows",
        bridgePlatform: "linux",
      },
    });
  });

  it("does not synchronize credentials into a mismatched Bridge", async () => {
    mocks.user.mockReturnValue({ token: "access", refreshToken: "refresh" });
    const fetchMock = mockBridgeRequests().mockResolvedValueOnce(new Response(JSON.stringify({
      code: "platform_mismatch",
      error: "Assistant Bridge platform mismatch",
      client_platform: "windows",
      bridge_platform: "linux",
    }), { status: 409 }));

    const result = await agentIntegrationStatuses();

    expect(result).toMatchObject({ ok: false, reason: "platform_mismatch" });
    expect(fetchMock).toHaveBeenCalledOnce();
  });

  it("changes one executor permission through the local Bridge", async () => {
    mocks.user.mockReturnValue(null);
    const fetchMock = mockBridgeRequests()
      .mockResolvedValueOnce(new Response(JSON.stringify({
        provider: "workbuddy", enabled: false,
      }), { status: 200 }));

    const result = await executorIntegrationAction("workbuddy", "disable");

    expect(result).toEqual({
      ok: true,
      data: { provider: "workbuddy", enabled: false },
    });
    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      "http://127.0.0.1:19091/v1/executors/workbuddy/disable",
      expect.objectContaining({ method: "POST" }),
    );
  });

  it("reads host-local executable bindings without syncing account credentials", async () => {
    const fetchMock = mockBridgeRequests().mockResolvedValueOnce(
      new Response(JSON.stringify({ bindings: { "codex-cli": "D:\\Agents\\codex.cmd" } }), { status: 200 }),
    );

    const result = await agentExecutableBindings();

    expect(result).toEqual({ ok: true, data: { "codex-cli": "D:\\Agents\\codex.cmd" } });
    expect(fetchMock.mock.calls[0][0]).toBe("http://127.0.0.1:19091/v1/bindings");
  });

  it("saves a host-local executable binding", async () => {
    const fetchMock = mockBridgeRequests().mockResolvedValueOnce(
      new Response(JSON.stringify({
        target: "cursor-cli", configured: true, path: "D:\\Agents\\cursor-agent.exe",
      }), { status: 200 }),
    );

    const result = await bindAgentExecutable("cursor-cli", "D:\\Agents\\cursor-agent.exe");

    expect(result).toEqual({
      ok: true,
      data: { target: "cursor-cli", configured: true, path: "D:\\Agents\\cursor-agent.exe" },
    });
    const init = fetchMock.mock.calls[0][1] as RequestInit;
    expect(fetchMock.mock.calls[0][0]).toBe("http://127.0.0.1:19091/v1/bindings/cursor-cli");
    expect(init.method).toBe("PUT");
    expect(JSON.parse(String(init.body))).toEqual({ path: "D:\\Agents\\cursor-agent.exe" });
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
  const services = { core: { status: "ready" } };
  restart.mockResolvedValueOnce({ overallStatus: "ready", config: { algorithm: { RAGDisabled: false }, frontendPort: 9000 }, services });
  expect(await restartRuntime({ reload: false })).toEqual({
    ok: true, runtime: { overallStatus: "ready", ragDisabled: false, services },
  });
  const error = new Error("runtime did not become ready");
  restart.mockRejectedValue(error);
  expect(await restartRuntime({ reload: false })).toEqual({ ok: false, reason: "failed", error });
});
