import { afterEach, beforeEach, expect, it, vi } from "vitest";

beforeEach(() => {
  vi.resetModules();
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "");
  vi.stubEnv("VITE_LAZYMIND_MODE", "cloud");
});
afterEach(() => { vi.unstubAllEnvs(); vi.restoreAllMocks(); });

it("skips an incompatible default service and sends the session only to the compatible broker", async () => {
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = String(input);
    if (url.endsWith("/health")) {
      if (url.includes(":19091/")) return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version: "v11", platform: "linux", isolated: false }));
      if (url.includes(":19092/")) return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version: "v12", platform: "linux", isolated: false, scope: "compose" }));
      if (url.includes(":19093/")) return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version: "v12", platform: "linux", isolated: false, scope: "local" }));
      return new Response(JSON.stringify({ version: "v8" }));
    }
    expect(url).toBe("http://127.0.0.1:19092/v1/session");
    expect(init?.method).toBe("POST");
    return new Response("{}");
  });
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  const { syncLocalAssistantSession } = await import("./assistantSession");
  await syncLocalAssistantSession({ token: "access", refreshToken: "refresh" }, "http://localhost:8090", 1000);
  expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
});

it("does not replay a mutation after a lost response", async () => {
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    if (String(input).endsWith("/health")) return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version: "v12", platform: "linux", isolated: false, scope: "compose" }));
    throw new TypeError("connection lost after submission");
  });
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/agents/codex/connect", { method: "POST" }, 1000)).rejects.toThrow("connection lost");
  expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
});

it("never submits credentials to an unidentified local listener", async () => {
  const fetch = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(JSON.stringify({ ok: true })));
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000)).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch.mock.calls.every(([, init]) => !init?.body)).toBe(true);
});

it("reports an outdated local Bridge without submitting the session to it", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    if (String(input) === "http://127.0.0.1:19091/v1/health") {
      return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version: "v11", platform: "linux", isolated: false }));
    }
    throw new TypeError("connection refused");
  });
  const { assistantBridgeFetch } = await import("./assistantSession");
  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000)).rejects.toMatchObject({
    code: "bridge_version_mismatch",
  });
  expect(fetch.mock.calls.every(([url, init]) => String(url).endsWith("/health") && !init?.body)).toBe(true);
});

it.each([false, true])("rechecks the Bridge before sending credentials (configured address: %s)", async (configured) => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  if (configured) vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19091");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  let version = "v12";
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url === "http://127.0.0.1:19091/v1/health") {
      return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version, platform: "linux", isolated: false, scope: "local", desktop_owned_home: false }));
    }
    if (url.endsWith("/health")) throw new TypeError("connection refused");
    return new Response("{}");
  });
  const { assistantBridgeFetch } = await import("./assistantSession");
  await assistantBridgeFetch("/agents", undefined, 1000);
  version = "v11";
  fetch.mockClear();
  await expect(assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000)).rejects.toMatchObject({
    code: "bridge_version_mismatch",
  });
  expect(fetch.mock.calls.every(([url, init]) => String(url).endsWith("/health") && !init?.body)).toBe(true);
});


it("routes a Local browser to its developer service when a Compose Bridge is also running", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url.endsWith("/health")) {
      const scope = url.includes(":19093/") ? "local" : "compose";
      return new Response(JSON.stringify({ service: "lazymind-assistant-bridge", version: "v12", platform: "linux", isolated: false, scope, desktop_owned_home: false }));
    }
    expect(url).toBe("http://127.0.0.1:19093/v1/agents");
    return new Response("{}");
  });
  const { assistantBridgeFetch } = await import("./assistantSession");
  await assistantBridgeFetch("/agents", undefined, 1000);
  expect(fetch).toHaveBeenCalledWith("http://127.0.0.1:19093/v1/agents", expect.anything());
});

it.each([false, true])("sends Local sessions only to a Bridge with verified ownership (fixed address: %s)", async (configured) => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  if (configured) vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19091");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  let updatedBridgeReady = true;
  const health = { service: "lazymind-assistant-bridge", version: "v12", platform: "linux", isolated: false, scope: "local" };
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url === "http://127.0.0.1:19091/v1/health") return Response.json(health);
    if (url === "http://127.0.0.1:19092/v1/health" && updatedBridgeReady) {
      return Response.json({ ...health, desktop_owned_home: false });
    }
    if (url.endsWith("/health")) return new Response(null, { status: 404 });
    return Response.json({});
  });
  const { assistantBridgeFetch } = await import("./assistantSession");
  const sync = () => assistantBridgeFetch("/session", { method: "POST", body: "private" }, 1000);
  if (!configured) {
    await sync();
    expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST").map(([url]) => url)).toEqual([
      "http://127.0.0.1:19092/v1/session",
    ]);
    updatedBridgeReady = false;
    fetch.mockClear();
  }
  await expect(sync()).rejects.toMatchObject({ code: "bridge_version_mismatch" });
  expect(fetch.mock.calls.every(([url, init]) => String(url).endsWith("/health") && !init?.body)).toBe(true);
});

it("keeps Local sessions off the replacement until its upgrade is committed", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19091");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  let pending = true;
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (request) => {
    if (String(request).endsWith("/health")) {
      return Response.json({ service: "lazymind-assistant-bridge", version: "v12", platform: "linux", isolated: false,
        scope: "local", desktop_owned_home: false, upgrade_pending: pending });
    }
    return Response.json({});
  });
  const { assistantBridgeFetch } = await import("./assistantSession");
  const sync = () => assistantBridgeFetch("/session", { method: "POST", body: "session-fixture" }, 1000);
  await expect(sync()).rejects.toMatchObject({ code: "bridge_unavailable" });
  expect(fetch.mock.calls.every(([url, init]) => String(url).endsWith("/health") && !init?.body)).toBe(true);
  pending = false;
  await sync();
  expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
});

it("accepts the distinct Local child version at an explicitly configured endpoint", async () => {
  vi.stubEnv("VITE_LAZYMIND_MODE", "local");
  vi.stubEnv("VITE_LAZYMIND_ASSISTANT_BRIDGE_URL", "http://127.0.0.1:19315");
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Linux");
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) =>
    String(input).endsWith("/health")
      ? Response.json({ service: "lazymind-assistant-bridge", version: "v13", platform: "linux", scope: "local",
        isolated: true, desktop_owned_home: false })
      : Response.json({}));
  const { assistantBridgeFetch } = await import("./assistantSession");
  await assistantBridgeFetch("/agents", undefined, 1000);
  expect(fetch).toHaveBeenCalledWith("http://127.0.0.1:19315/v1/agents", expect.anything());
});
