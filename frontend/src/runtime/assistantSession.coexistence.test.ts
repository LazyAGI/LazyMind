// @vitest-environment-options {"url":"http://localhost:8090"}
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const metadataURL = `${window.location.origin}/_local/assistant-bridge-deployment`;
const origin = "http://127.0.0.1:8090";
const base = (port: number) => "http://127.0.0.1:" + port + "/v1";
const browserLogin = { sessionId: "login", token: "access", refreshToken: "refresh" };

function health(overrides: Record<string, unknown> = {}) {
  return {
    service: "lazymind-assistant-bridge",
    version: "v15",
    deployment_id: "deployment",
    platform: "linux",
    scope: "compose",
    origin,
    ready: true,
    home: "/test/bridge-home",
    pid: 600,
    instance_id: "bridge-instance",
    build_id: "bridge-build",
    desktop_owned_home: false,
    ...overrides,
  };
}

function mockBridgeRequests(listeners: Record<number, Record<string, unknown>> = { 19091: health() }, {
  deployment = { id: "deployment" },
  respond = async () => Response.json({ ok: true }),
}: { deployment?: { id: string }; respond?: typeof fetch } = {}) {
  return vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    if (String(input) === metadataURL) return Response.json({ deployment_id: deployment.id });
    const url = new URL(String(input));
    if (url.pathname !== "/v1/health") return respond(input, init);
    const status = listeners[Number(url.port)];
    return status ? Response.json(status) : new Response(null, { status: 404 });
  });
}

function businessRequests(fetch: ReturnType<typeof mockBridgeRequests>) {
  return fetch.mock.calls.filter(([url]) => !String(url).endsWith("/health") && String(url) !== metadataURL);
}

async function expectRejectedSession(fetch: ReturnType<typeof mockBridgeRequests>, code = "bridge_unavailable") {
  const { assistantBridgeJSON } = await import("./assistantSession");
  await expect(assistantBridgeJSON("/session", { method: "POST", body: "private" }, 1000))
    .rejects.toMatchObject({ code });
  expect(businessRequests(fetch)).toHaveLength(0);
}

beforeEach(() => {
  vi.resetModules();
  localStorage.clear();
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "");
  vi.stubEnv("VITE_LAZYMIND_MODE", "cloud");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
});

afterEach(() => {
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
  Reflect.deleteProperty(window, "lazymindDesktop");
});

it.each(["compose", "local"])("sends the session only to the matching %s instance", async (scope) => {
  vi.stubEnv("VITE_LAZYMIND_MODE", scope === "local" ? "local" : "cloud");
  const fetch = mockBridgeRequests({
    19091: health({ scope, origin: "http://127.0.0.1:8091" }),
    19092: health({ scope: scope === "local" ? "compose" : "local" }),
    19093: health({ scope, origin: "https://127.0.0.1:8090" }),
    19094: health({ scope, version: "v12" }),
    19095: health({ scope }),
    19096: health({ scope, version: "v13", isolated: true }),
  });
  const { recordAssistantBridgeLogin, syncLocalAssistantSession } = await import("./assistantSession");
  await recordAssistantBridgeLogin(() => "login");

  await syncLocalAssistantSession(browserLogin, window.location.origin, 1000);

  expect(businessRequests(fetch)).toEqual([
    [base(19095) + "/session", expect.objectContaining({ method: "POST", redirect: "error" })],
  ]);
});

it.each([
  ["unidentified", { service: "unrelated-service" }],
  ["unassigned", { origin: "" }],
  ["missing origin", { origin: undefined }],
  ["wrong port", { origin: "http://127.0.0.1:8091" }],
  ["different loopback address", { origin: "http://127.0.0.2:8090" }],
  ["non-origin URL", { origin: "http://127.0.0.1:8090/settings" }],
  ["old without origin", { version: "v12", origin: undefined }],
  ["missing ownership", { desktop_owned_home: undefined }],
  ["Desktop-owned", { desktop_owned_home: true }],
  ["starting", { ready: false }],
  ["missing instance ID", { instance_id: undefined }],
] as const)("leaves a %s listener untouched", async (_description, overrides) => {
  await expectRejectedSession(mockBridgeRequests({ 19091: health(overrides) }));
});

it.each([
  [{ version: "v12" }, "bridge_version_mismatch"],
  [{ platform: "windows" }, "platform_mismatch"],
] as const)("reports compatibility issues for the current deployment", async (overrides, code) => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  const fetch = mockBridgeRequests({ 19091: health({ scope: "local", ...overrides }) });
  await expectRejectedSession(fetch, code);
});

it("does not choose between two compatible listeners for the same deployment", async () => {
  const fetch = mockBridgeRequests({
    19091: health(),
    19092: health({ instance_id: "other-bridge-instance" }),
  });
  await expectRejectedSession(fetch, "bridge_ambiguous");
});

it("revalidates the cached instance before a mutation and scans again after replacement", async () => {
  const listeners: Record<number, Record<string, unknown>> = {
    19091: health(),
  };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeJSON, retryAssistantBridgeDiscovery } = await import("./assistantSession");
  await assistantBridgeJSON("/agents", undefined, 1000);
  fetch.mockClear();

  await assistantBridgeJSON("/session", { method: "POST" }, 1000);
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    metadataURL, base(19091) + "/health", base(19091) + "/session",
  ]);

  listeners[19091] = health({ instance_id: "replacement" });
  listeners[19092] = health({ instance_id: "second-candidate" });
  fetch.mockClear();

  await expect(assistantBridgeJSON("/session", { method: "DELETE" }, 1000))
    .rejects.toMatchObject({ code: "bridge_ambiguous" });
  expect(businessRequests(fetch)).toHaveLength(0);

  listeners[19091] = health({ origin: "http://127.0.0.1:8091" });
  retryAssistantBridgeDiscovery();
  fetch.mockClear();

  await assistantBridgeJSON("/session", { method: "DELETE" }, 1000);
  expect(businessRequests(fetch)).toEqual([
    [base(19092) + "/session", expect.objectContaining({ method: "DELETE" })],
  ]);
});

it("validates an explicitly configured port before each request and leaves other ports alone", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19315");
  const listeners = {
    19315: health({ scope: "local", version: "v13", isolated: true, origin: undefined }),
    19092: health({ scope: "local" }),
  };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeJSON, retryAssistantBridgeDiscovery } = await import("./assistantSession");
  await expectRejectedSession(fetch);
  retryAssistantBridgeDiscovery();
  listeners[19315] = health({ scope: "local" });
  await assistantBridgeJSON("/session", { method: "POST" }, 1000);
  expect(businessRequests(fetch)).toEqual([[base(19315) + "/session", expect.objectContaining({ method: "POST" })]]);

  for (const [overrides, code] of [
    [{ origin: "http://127.0.0.1:8091" }, "bridge_unavailable"],
    [{ scope: "compose" }, "bridge_unavailable"],
    [{ version: "v12" }, "bridge_version_mismatch"],
    [{ platform: "windows" }, "platform_mismatch"],
  ] as const) {
    listeners[19315] = health({ scope: "local", ...overrides });
    retryAssistantBridgeDiscovery();
    fetch.mockClear();
    await expectRejectedSession(fetch, code);
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([metadataURL, base(19315) + "/health"]);
  }
});

it.each([
  ["IPC unavailable in Desktop", () => vi.stubEnv("VITE_LAZYMIND_MODE", "desktop")],
  ["configured address outside loopback", () => vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.example.test:19091")],
  ["unknown browser platform", () => {
    vi.spyOn(navigator, "platform", "get").mockReturnValue("");
    vi.spyOn(navigator, "userAgent", "get").mockReturnValue("Unknown browser");
  }],
] as const)("does not probe any Bridge listener for %s", async (_case, configure) => {
  configure();
  const fetch = mockBridgeRequests();
  await expectRejectedSession(fetch);
  expect(fetch).not.toHaveBeenCalled();
});

it("does not replay a mutation after a lost response", async () => {
  const fetch = mockBridgeRequests(undefined, {
    respond: async () => { throw new TypeError("connection lost after submission"); },
  });
  const { assistantBridgeJSON } = await import("./assistantSession");

  await expect(assistantBridgeJSON("/agents/codex/connect", { method: "POST" }, 1000)).rejects.toThrow("connection lost");
  expect(businessRequests(fetch)).toHaveLength(1);
});

it("coalesces concurrent discovery and session writes, then resyncs for refreshed credentials and a restarted instance", async () => {
  const listeners = { 19091: health() };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeJSON, recordAssistantBridgeLogin } = await import("./assistantSession");
  let user = browserLogin;
  await recordAssistantBridgeLogin(() => user.sessionId);
  fetch.mockClear();
  const query = () => assistantBridgeJSON("/agents", undefined, 1000, { getUser: () => user, timeoutMs: 1000 });

  await Promise.all([query(), query(), query()]);
  expect(fetch.mock.calls.filter(([url]) => String(url) === metadataURL)).toHaveLength(1);
  expect(fetch.mock.calls.filter(([url]) => String(url).endsWith("/health"))).toHaveLength(10);
  expect(businessRequests(fetch).filter(([url]) => String(url).endsWith("/session"))).toHaveLength(1);
  const [, init] = businessRequests(fetch)[0];
  const headers = new Headers(init?.headers);
  expect(headers.get("X-LazyMind-Bridge-Deployment")).toBe("deployment");
  expect(headers.get("X-LazyMind-Bridge-Instance")).toBe("bridge-instance");

  fetch.mockClear();
  await query();
  expect(fetch.mock.calls.filter(([url]) => String(url).endsWith("/health"))).toHaveLength(1);
  expect(businessRequests(fetch)).toHaveLength(1);

  user = { ...user, token: "renewed" };
  await query();
  const renewed = businessRequests(fetch).find(([url]) => String(url).endsWith("/session"));
  expect(JSON.parse(String(renewed?.[1]?.body))).toMatchObject({ access_token: "renewed" });

  fetch.mockClear();
  listeners[19091] = health({ instance_id: "restarted" });
  await query();
  expect(businessRequests(fetch).map(([url, request]) =>
    [url, new Headers(request?.headers).get("X-LazyMind-Bridge-Instance")])).toEqual([
    [base(19091) + "/session", "restarted"],
    [base(19091) + "/agents", "restarted"],
  ]);
});

it("rejects old browser credentials when a different deployment replaces the same origin", async () => {
  const deployment = { id: "deployment" };
  const listeners = { 19091: health() };
  const fetch = mockBridgeRequests(listeners, { deployment });
  const user = { sessionId: "old", token: "old-access", refreshToken: "old-refresh" };
  const firstPage = await import("./assistantSession");
  await firstPage.recordAssistantBridgeLogin(() => user.sessionId);
  await firstPage.syncLocalAssistantSession(user, window.location.origin, 1000);

  deployment.id = "replacement";
  listeners[19091] = health({ deployment_id: deployment.id });
  fetch.mockClear();
  await expect(firstPage.syncLocalAssistantSession(user, window.location.origin, 1000)).rejects.toMatchObject({ code: "bridge_deployment_mismatch" });
  expect(businessRequests(fetch)).toHaveLength(0);

  vi.resetModules();
  const reloaded = await import("./assistantSession");
  await expect(reloaded.syncLocalAssistantSession(user, window.location.origin, 1000)).rejects.toMatchObject({ code: "bridge_session_unverified" });
  await expect(reloaded.clearLocalAssistantSession(1000, {
    server_url: window.location.origin, access_token: user.token, refresh_token: user.refreshToken,
  }, true, user.sessionId)).rejects.toMatchObject({ code: "bridge_session_unverified" });
  expect(businessRequests(fetch)).toHaveLength(0);

  const newUser = { sessionId: "new", token: "new-access", refreshToken: "new-refresh" };
  await reloaded.recordAssistantBridgeLogin(() => newUser.sessionId);
  await reloaded.syncLocalAssistantSession(newUser, window.location.origin, 1000);
  await reloaded.clearLocalAssistantSession(1000, {
    server_url: window.location.origin, access_token: newUser.token, refresh_token: newUser.refreshToken,
  }, true, newUser.sessionId);
  expect(businessRequests(fetch).map(([, request]) => request?.method)).toEqual(["POST", "DELETE"]);
});

it("backs off a failed port scan and resumes immediately on explicit retry", async () => {
  const listeners: Record<number, Record<string, unknown>> = {};
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeJSON, retryAssistantBridgeDiscovery } = await import("./assistantSession");
  const status = () => assistantBridgeJSON("/agents", undefined, 1000);
  await expect(status()).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch.mock.calls.filter(([url]) => String(url).endsWith("/health"))).toHaveLength(10);
  fetch.mockClear();

  listeners[19091] = health();
  await expect(status()).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch).not.toHaveBeenCalled();
  retryAssistantBridgeDiscovery();
  await expect(status()).resolves.toEqual({ ok: true });
  expect(businessRequests(fetch)).toHaveLength(1);
});

it.each([
  [{ deployment_id: "unrelated" }, { id: "deployment" }, "bridge_deployment_mismatch"],
  [{}, { id: "" }, "bridge_deployment_unknown"],
] as const)("sends no session data to an unverifiable deployment %#", async (overrides, deployment, code) => {
  await expectRejectedSession(mockBridgeRequests({ 19091: health(overrides) }, { deployment }), code);
});

it("keeps an operation on its verified instance if the process changes after session synchronization", async () => {
  const fetch = mockBridgeRequests(undefined, {
    respond: async (url, init) => {
      expect(new Headers(init?.headers).get("X-LazyMind-Bridge-Instance")).toBe("bridge-instance");
      return String(url).endsWith("/session") ? Response.json({ ok: true })
        : Response.json({ code: "BRIDGE_IDENTITY_CHANGED" }, { status: 409 });
    },
  });
  const { assistantBridgeJSON, recordAssistantBridgeLogin } = await import("./assistantSession");
  await recordAssistantBridgeLogin(() => browserLogin.sessionId);

  await expect(assistantBridgeJSON("/agents/codex/connect", { method: "POST" }, 1000, { getUser: () => browserLogin, timeoutMs: 1000 }))
    .rejects.toMatchObject({ code: "BRIDGE_IDENTITY_CHANGED" });
  expect(businessRequests(fetch).map(([url]) => url)).toEqual([
    base(19091) + "/session",
    base(19091) + "/agents/codex/connect",
  ]);
});

it("asks an existing browser login without deployment provenance to sign in again", async () => {
  const fetch = mockBridgeRequests({ 19091: health() });
  const { syncLocalAssistantSession } = await import("./assistantSession");
  await expect(syncLocalAssistantSession({
    sessionId: "existing", token: "access", refreshToken: "refresh",
  }, window.location.origin, 1000)).rejects.toMatchObject({ code: "bridge_session_unverified" });
  expect(businessRequests(fetch)).toHaveLength(0);
});

const logoutSnapshot = { server_url: window.location.origin, access_token: "old", refresh_token: "old-refresh" };

it("leaves connector credentials alone when there is no logout snapshot", async () => {
  const fetch = mockBridgeRequests({});
  const { clearLocalAssistantSession, syncLocalAssistantSession } = await import("./assistantSession");
  await syncLocalAssistantSession(null, logoutSnapshot.server_url, 1000);
  await clearLocalAssistantSession();
  expect(fetch).not.toHaveBeenCalled();
});

it.each(["browser", "desktop"])("cleans up the identified session through the %s bridge", async transport => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  const fetch = mockBridgeRequests({ 19091: health({ scope: "local" }) });
  const desktopClear = vi.fn().mockResolvedValue({ ok: true, cleared: true });
  const desktop = transport === "desktop";
  if (desktop) Object.defineProperty(window, "lazymindDesktop", { configurable: true, value: { assistantSessionClear: desktopClear } });
  const { clearLocalAssistantSession } = await import("./assistantSession");

  await clearLocalAssistantSession(1000, logoutSnapshot, desktop);
  const request = { expected_session: logoutSnapshot, allow_renewed: desktop };
  if (desktop) {
    expect(desktopClear).toHaveBeenCalledWith(request);
    expect(fetch).not.toHaveBeenCalled();
  } else {
    expect(businessRequests(fetch)).toEqual([
      [base(19091) + "/session", expect.objectContaining({ method: "DELETE", body: JSON.stringify(request) })],
    ]);
  }
});
