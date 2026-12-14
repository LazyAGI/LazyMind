// @vitest-environment-options {"url":"http://localhost:8090"}
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const origin = "http://127.0.0.1:8090";
const base = (port: number) => "http://127.0.0.1:" + port + "/v1";

function health(overrides: Record<string, unknown> = {}) {
  return {
    service: "lazymind-assistant-bridge",
    version: "v14",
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

function mockBridgeRequests(listeners: Record<number, Record<string, unknown>>) {
  return vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = new URL(String(input));
    if (url.pathname !== "/v1/health") return Response.json({ ok: true });
    const status = listeners[Number(url.port)];
    return status ? Response.json(status) : new Response(null, { status: 404 });
  });
}

function businessRequests(fetch: ReturnType<typeof mockBridgeRequests>) {
  return fetch.mock.calls.filter(([url]) => !String(url).endsWith("/health"));
}

beforeEach(() => {
  vi.resetModules();
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "");
  vi.stubEnv("VITE_LAZYMIND_MODE", "cloud");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
});

afterEach(() => {
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

it("hands the session to the only matching deployment and treats localhost as 127.0.0.1", async () => {
  const fetch = mockBridgeRequests({
    19091: health({ origin: "http://127.0.0.1:8091" }),
    19092: health({ scope: "local" }),
    19093: health({ origin: "https://127.0.0.1:8090" }),
    19094: health({ version: "v12" }),
    19095: health(),
  });
  const { syncLocalAssistantSession } = await import("./assistantSession");

  await syncLocalAssistantSession({ token: "access", refreshToken: "refresh" }, window.location.origin, 1000);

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
  const fetch = mockBridgeRequests({ 19091: health(overrides) });
  const { assistantBridgeFetch } = await import("./assistantSession");

  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000))
    .rejects.toMatchObject({ code: "bridge_unavailable" });

  expect(businessRequests(fetch)).toHaveLength(0);
});

it.each([
  [{ version: "v12" }, "bridge_version_mismatch"],
  [{ platform: "windows" }, "platform_mismatch"],
] as const)("reports compatibility issues for the current deployment", async (overrides, code) => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  const fetch = mockBridgeRequests({ 19091: health({ scope: "local", ...overrides }) });
  const { assistantBridgeFetch } = await import("./assistantSession");

  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000))
    .rejects.toMatchObject({ code });

  expect(businessRequests(fetch)).toHaveLength(0);
});

it("does not choose between two compatible listeners for the same deployment", async () => {
  const fetch = mockBridgeRequests({
    19091: health(),
    19092: health({ instance_id: "other-bridge-instance" }),
  });
  const { assistantBridgeFetch } = await import("./assistantSession");

  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000))
    .rejects.toMatchObject({ code: "bridge_ambiguous" });

  expect(businessRequests(fetch)).toHaveLength(0);
});

it("revalidates the cached instance before a mutation and scans again after replacement", async () => {
  const listeners: Record<number, Record<string, unknown>> = {
    19091: health(),
  };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeFetch } = await import("./assistantSession");
  await assistantBridgeFetch("/agents", undefined, 1000);
  fetch.mockClear();

  await assistantBridgeFetch("/session", { method: "POST" }, 1000);
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    base(19091) + "/health", base(19091) + "/session",
  ]);

  listeners[19091] = health({ instance_id: "replacement" });
  listeners[19092] = health({ instance_id: "second-candidate" });
  fetch.mockClear();

  await expect(assistantBridgeFetch("/session", { method: "DELETE" }, 1000))
    .rejects.toMatchObject({ code: "bridge_ambiguous" });
  expect(businessRequests(fetch)).toHaveLength(0);

  listeners[19091] = health({ origin: "http://127.0.0.1:8091" });
  fetch.mockClear();

  await assistantBridgeFetch("/session", { method: "DELETE" }, 1000);
  expect(businessRequests(fetch)).toEqual([
    [base(19092) + "/session", expect.objectContaining({ method: "DELETE" })],
  ]);
});

it("validates an explicitly configured port before each request and leaves other ports alone", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19091");
  const listeners = { 19091: health({ scope: "local" }), 19092: health({ scope: "local" }) };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeFetch } = await import("./assistantSession");
  await assistantBridgeFetch("/agents", undefined, 1000);

  for (const [overrides, code] of [
    [{ origin: "http://127.0.0.1:8091" }, "bridge_unavailable"],
    [{ scope: "compose" }, "bridge_unavailable"],
    [{ version: "v12" }, "bridge_version_mismatch"],
    [{ platform: "windows" }, "platform_mismatch"],
  ] as const) {
    listeners[19091] = health({ scope: "local", ...overrides });
    fetch.mockClear();
    await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000))
      .rejects.toMatchObject({ code });
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([base(19091) + "/health"]);
  }
});

it("keeps Desktop mode off developer listeners when IPC is unavailable", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "desktop");
  const fetch = mockBridgeRequests({ 19091: health() });
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/agents", undefined, 1000)).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch).not.toHaveBeenCalled();
});

it("does not contact a configured address outside loopback", async () => {
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.example.test:19091");
  const fetch = mockBridgeRequests({});
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/session", { method: "POST" }, 1000)).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch).not.toHaveBeenCalled();
});

it("does not send credentials when the browser platform is unknown", async () => {
  vi.spyOn(navigator, "platform", "get").mockReturnValue("");
  vi.spyOn(navigator, "userAgent", "get").mockReturnValue("Unknown browser");
  const fetch = mockBridgeRequests({ 19091: health() });
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/session", { method: "POST" }, 1000)).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch).not.toHaveBeenCalled();
});

it("does not replay a mutation after a lost response", async () => {
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    if (input === base(19091) + "/health") return Response.json(health());
    if (String(input).endsWith("/health")) return new Response(null, { status: 404 });
    throw new TypeError("connection lost after submission");
  });
  const { assistantBridgeFetch } = await import("./assistantSession");

  await expect(assistantBridgeFetch("/agents/codex/connect", { method: "POST" }, 1000)).rejects.toThrow("connection lost");
  expect(businessRequests(fetch)).toHaveLength(1);
});

it.each([false, true])("uses v14 and rejects legacy Local children (configured: %s)", async (configured) => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  const legacyPort = configured ? 19315 : 19091;
  const readyPort = configured ? legacyPort : 19092;
  const listeners = {
    [legacyPort]: health({ scope: "local", version: "v13", isolated: true, origin: configured ? undefined : origin }),
  };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeFetch } = await import("./assistantSession");
  const mutation = () => assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000);
  if (configured) {
    vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19315");
    await expect(mutation()).rejects.toMatchObject({ code: "bridge_unavailable" });
    expect(businessRequests(fetch)).toHaveLength(0);
  }
  listeners[readyPort] = health({ scope: "local" });
  await mutation();
  expect(businessRequests(fetch)).toEqual([
    [base(readyPort) + "/session", expect.objectContaining({ method: "POST" })],
  ]);
});
