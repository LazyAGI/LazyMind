import { beforeEach, describe, expect, it, vi } from "vitest";
const api = vi.hoisted(() => ({ apiCoreSkillsGet: vi.fn(), apiCoreSkillsPost: vi.fn(), apiCoreSkillsSkillIdGet: vi.fn(), apiCoreSkillOrganizePost: vi.fn(), apiCoreSkillMarketAdminItemsPost: vi.fn() }));
const http = vi.hoisted(() => ({get: vi.fn(), post: vi.fn()}));
vi.mock("@/api/generated/core-client", () => ({
  Configuration: class {}, SkillsApiFactory: () => api,
  SkillDraftsApiFactory: () => ({}), SkillFsApiFactory: () => ({}), SkillRevisionsApiFactory: () => ({}), SkillSharesApiFactory: () => ({}), SkillMarketApiFactory: () => api, SkillDiffApiFactory: () => ({}),
}));
vi.mock("@/components/request", () => ({ axiosInstance: http, BASE_URL: "", localizeErrorCode: vi.fn() }));
import { buildSkillUpdatePayload, cancelSkillOrganizeTask, createSkillAsset, getSkillOrganizeTask, listSkillOrganizeApprovals, listSkillOrganizeTasks, getSkillAssetDetail, listSkillAssetsPage, normalizeSkillCallMode, organizeSkills, publishSkillToMarket, resolveSkillOrganizeApprovals, waitForSkillOrganize } from "./skillApi";

describe("skill import request lifetime", () => {
  it("forwards cancellation for personal and admin source imports", async () => {
    const signal = new AbortController().signal;
    api.apiCoreSkillsPost.mockResolvedValue({ data: { data: { skill_id: "imported" } } });
    api.apiCoreSkillMarketAdminItemsPost.mockResolvedValue({ data: { data: { market_item_id: "market", source_skill_id: "imported" } } });
    await createSkillAsset({ name: "writer", description: "", category: "external", tags: [], source: { type: "url", url: "https://github.com/example/skill" } }, { signal });
    await publishSkillToMarket({ source: { type: "url", url: "https://github.com/example/skill" } }, { signal });
    expect(api.apiCoreSkillsPost.mock.lastCall?.[1].signal).toBe(signal);
    expect(api.apiCoreSkillMarketAdminItemsPost.mock.lastCall?.[1].signal).toBe(signal);
  });

  it("allows personal URL imports enough time to download a large skill package", async () => {
    api.apiCoreSkillsPost.mockResolvedValue({ data: { data: { skill_id: "imported" } } });
    expect(await createSkillAsset({
      name: "writer", description: "", category: "external", tags: [],
      source: { type: "url", url: "https://github.com/example/skills/tree/main/writer" },
    }, { silentError: true })).toBe("imported");
    expect(api.apiCoreSkillsPost).toHaveBeenLastCalledWith(expect.anything(), { timeout: 300_000, silentError: true });
  });

  it("allows market URL imports the same download time", async () => {
    api.apiCoreSkillMarketAdminItemsPost.mockResolvedValue({ data: { data: { market_item_id: "market", source_skill_id: "imported" } } });
    expect(await publishSkillToMarket({ source: { type: "url", url: "https://github.com/example/skill" } }))
      .toEqual({ marketItemId: "market", sourceSkillId: "imported" });
    expect(api.apiCoreSkillMarketAdminItemsPost).toHaveBeenLastCalledWith(expect.anything(), { timeout: 300_000 });
  });

  it("lets the publishing form handle actionable URL import errors inline", async () => {
    api.apiCoreSkillMarketAdminItemsPost.mockResolvedValue({ data: { data: { market_item_id: "market", source_skill_id: "imported" } } });
    await publishSkillToMarket({ source: { type: "url", url: "https://github.com/example/skill" } }, { silentError: true });
    expect(api.apiCoreSkillMarketAdminItemsPost).toHaveBeenLastCalledWith(expect.anything(), { timeout: 300_000, silentError: true });
  });
});
describe("organize cancellation review marker", () => {
  it.each([true, false, undefined])("preserves pending_review=%s from cancellation response", async (pendingReview) => {
    http.post.mockResolvedValue({data: {data: {status: "cancelled", requestid: "r", pending_review: pendingReview}}});
    expect(await cancelSkillOrganizeTask("r")).toMatchObject({pendingReview: pendingReview === true});
  });
  it.each([true, false, undefined])("preserves pending_review=%s in polling and task history", async (pendingReview) => {
    http.get.mockResolvedValue({data: {data: {items: [{requestid: "r", status: "cancelled", pending_review: pendingReview}]}}});
    expect(await getSkillOrganizeTask("r")).toMatchObject({pendingReview: pendingReview === true});
    expect((await listSkillOrganizeTasks())[0]).toMatchObject({pendingReview: pendingReview === true});
  });
});
describe("organize polling", () => {
  it("keeps checking the admitted task through three gateway failures", async () => {
    vi.useFakeTimers();
    http.get.mockReset();
    try {
      for (let i = 0; i < 3; i++) http.get.mockRejectedValueOnce({response: {status: 502}});
      http.get.mockResolvedValueOnce({data: {data: {items: [{requestid: "r", status: "completed"}]}}});
      const result = waitForSkillOrganize("r").catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(15000);
      expect(await result).toMatchObject({requestId: "r", status: "completed"});
      expect(http.get.mock.calls.map(([, config]) => config.params.requestid)).toEqual(["r", "r", "r", "r"]);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([401, 403])("does not retry or convert HTTP %d into a failed task", async (status) => {
    const error = {response: {status, data: {data: {status: "failed"}}}};
    http.get.mockReset().mockRejectedValueOnce(error);
    await expect(waitForSkillOrganize("r")).rejects.toBe(error);
    expect(http.get).toHaveBeenCalledTimes(1);
  });

  it("bounds retries when the requested task cannot be found", async () => {
    vi.useFakeTimers();
    http.get.mockReset().mockResolvedValue({data: {data: {items: []}}});
    try {
      const result = waitForSkillOrganize("r").catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(30000);
      expect(vi.getTimerCount()).toBe(0);
      expect(await result).toBeInstanceOf(Error);
    } finally {
      http.get.mockReset();
      vi.useRealTimers();
    }
  });

  it("recovers from a temporary gateway failure and returns the durable outcome", async () => {
    vi.useFakeTimers();
    try {
      http.get.mockRejectedValueOnce({response: {status: 502}}).mockResolvedValueOnce({
        data: {data: {items: [{requestid: "r", status: "skipped", error_code: "skill_organize_no_changes"}]}},
      });
      const pending = waitForSkillOrganize("r").catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(2000);
      expect(await pending).toMatchObject({status: "skipped", errorCode: "skill_organize_no_changes"});
    } finally {
      vi.useRealTimers();
    }
  });

  it("stops the polling delay immediately when cancelled", async () => {
    vi.useFakeTimers();
    try {
      const controller = new AbortController();
      http.get.mockResolvedValueOnce({data: {data: {items: [{requestid: "r", status: "organize_plan"}]}}});
      const pending = waitForSkillOrganize("r", controller.signal);
      const rejection = expect(pending).rejects.toMatchObject({name: "AbortError"});
      await vi.advanceTimersByTimeAsync(0);
      controller.abort();
      const timers = vi.getTimerCount();
      await vi.advanceTimersByTimeAsync(2000);
      await rejection;
      expect(timers).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it("returns the failed task from the existing request-specific error envelope", async () => {
    http.get.mockRejectedValueOnce({response: {status: 500, data: {data: {
      status: "failed", code: "skill_organize_model_timeout", error: "upstream timed out", failed_stage: "organize_plan",
    }}}});
    await expect(getSkillOrganizeTask("r")).resolves.toMatchObject({
      requestId: "r", status: "failed", errorCode: "skill_organize_model_timeout", failedStage: "organize_plan",
    });
  });
});

describe("Skill discovery metadata and calling policy", () => {
  beforeEach(() => vi.clearAllMocks());
  it.each(["manual", "disabled"])("maps %s to manual only", (mode) => {
    expect(normalizeSkillCallMode(mode)).toBe("manual");
  });
  it("maps legacy disabled flags without losing resident or on demand modes", () => {
    expect(normalizeSkillCallMode(undefined, false)).toBe("manual");
    expect(normalizeSkillCallMode("priority")).toBe("priority");
    expect(normalizeSkillCallMode("on_demand")).toBe("on_demand");
  });
  it("preserves original revision and normalizes search metadata from detail", async () => {
    api.apiCoreSkillsSkillIdGet.mockResolvedValue({ data: { skill_id: "skill-1", name: "writer", category: "external", original_revision_id: "original", head_revision_id: "latest", field: "writing", tags: ["academic"], aliases: ["  论文  "], keywords: ["摘要"], call_mode: "manual" } });
    expect(await getSkillAssetDetail("skill-1", { loadContent: false })).toMatchObject({ originalRevisionId: "original", headRevisionId: "latest", category: "external", field: "writing", aliases: ["论文"], keywords: ["摘要"], callMode: "manual" });
  });
  it("serializes metadata and policy independently of description", () => {
    expect(buildSkillUpdatePayload({ description: "Write papers", field: "writing", tags: ["academic"], aliases: ["论文"], keywords: ["摘要"], callMode: "manual" })).toMatchObject({ description: "Write papers", field: "writing", tags: ["academic"], aliases: ["论文"], keywords: ["摘要"], call_mode: "manual" });
  });
  it.each([undefined, "deep"] as const)("sends selected organize mode %s (default light)", async (mode) => {
    api.apiCoreSkillOrganizePost.mockResolvedValue({ data: { requestid: "r", taskid: "t", status: "pending" } });
    await organizeSkills(["skills/internal/a", "skills/internal/b"], mode);
    expect(api.apiCoreSkillOrganizePost).toHaveBeenCalledWith({ skillOrganizeOpenAPIRequest: { requestid: expect.any(String), skills: ["skills/internal/a", "skills/internal/b"], mode: mode || "light" } }, { silentError: true });
  });
  it("loads and resolves organize approval items without flattening plan fields", async () => {
    http.get.mockResolvedValue({ data: { data: { tasks: [{ request_id: "org", items: [{ id: "0", type: "merge", status: "pending", source_keys: ["a", "b"], target_source_key: "a", target_name: "merged", delete_keys: ["b"], depends_on: [], content: "body", error: "draft conflict" }] }] } } });
    expect(await listSkillOrganizeApprovals()).toMatchObject([{ requestId: "org", items: [{ id: "0", type: "merge", targetSourceKey: "a", deleteKeys: ["b"], dependsOn: [], error: "draft conflict" }] }]);
    http.post.mockResolvedValue({ data: { data: { results: [{ id: "0", status: "accepted" }] } } });
    expect(await resolveSkillOrganizeApprovals("org", ["0"], "accept")).toMatchObject([{ id: "0", status: "accepted" }]);
    expect(http.post).toHaveBeenCalledWith(expect.stringContaining("/skill_organize/approvals:resolve"), { request_id: "org", item_ids: ["0"], action: "accept" });
  });
});


describe("installed skill sources", () => {
  it.each([
    ["__builtin", "builtin", undefined],
    ["internal", "internal", undefined],
    ["external", "external", undefined],
    ["learning", undefined, "learning"],
    [undefined, undefined, undefined],
  ])("queries source/category correctly for %s", async (category, source, legacyCategory) => {
    api.apiCoreSkillsGet.mockResolvedValue({ data: { items: [] } });
    await listSkillAssetsPage({ category });
    expect(api.apiCoreSkillsGet).toHaveBeenLastCalledWith(expect.objectContaining({ source, category: legacyCategory }));
  });
  it("preserves builtin provenance from list and detail", async () => {
    const item = { skill_id: "installed", category: "internal", origin_builtin_skill_uid: "builtin-writer" };
    api.apiCoreSkillsGet.mockResolvedValue({ data: { items: [item] } });
    api.apiCoreSkillsSkillIdGet.mockResolvedValue({ data: item });
    expect((await listSkillAssetsPage()).records[0]).toMatchObject({ originBuiltinSkillUid: "builtin-writer" });
    expect(await getSkillAssetDetail("installed", { loadContent: false })).toMatchObject({ originBuiltinSkillUid: "builtin-writer" });
  });
});
