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

async function expectRejectedSession(fetch: ReturnType<typeof mockBridgeRequests>, code = "bridge_unavailable") {
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000))
    .rejects.toMatchObject({ code });
  expect(businessRequests(fetch)).toHaveLength(0);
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
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19315");
  const listeners = {
    19315: health({ scope: "local", version: "v13", isolated: true, origin: undefined }),
    19092: health({ scope: "local" }),
  };
  const fetch = mockBridgeRequests(listeners);
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expectRejectedSession(fetch);
  listeners[19315] = health({ scope: "local" });
  await assistantBridgeFetch("/session", { method: "POST" }, 1000);
  expect(businessRequests(fetch)).toEqual([[base(19315) + "/session", expect.objectContaining({ method: "POST" })]]);

  for (const [overrides, code] of [
    [{ origin: "http://127.0.0.1:8091" }, "bridge_unavailable"],
    [{ scope: "compose" }, "bridge_unavailable"],
    [{ version: "v12" }, "bridge_version_mismatch"],
    [{ platform: "windows" }, "platform_mismatch"],
  ] as const) {
    listeners[19315] = health({ scope: "local", ...overrides });
    fetch.mockClear();
    await expectRejectedSession(fetch, code);
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([base(19315) + "/health"]);
  }
});

it("keeps Desktop mode off developer listeners when IPC is unavailable", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "desktop");
  const fetch = mockBridgeRequests({ 19091: health() });
  await expectRejectedSession(fetch);
  expect(fetch).not.toHaveBeenCalled();
});

it("does not contact a configured address outside loopback", async () => {
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.example.test:19091");
  const fetch = mockBridgeRequests({});
  await expectRejectedSession(fetch);
  expect(fetch).not.toHaveBeenCalled();
});

it("does not send credentials when the browser platform is unknown", async () => {
  vi.spyOn(navigator, "platform", "get").mockReturnValue("");
  vi.spyOn(navigator, "userAgent", "get").mockReturnValue("Unknown browser");
  const fetch = mockBridgeRequests({ 19091: health() });
  await expectRejectedSession(fetch);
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
