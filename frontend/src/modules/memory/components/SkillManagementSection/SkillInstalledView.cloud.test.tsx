import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ConfigProvider } from "antd";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { cloudResource, deferred, installDesktopTestDOM, localSkill } from "@/test/desktopResourceFixtures";
import { useChatInputStore } from "@/modules/chat/store/chatInput";

const mocks = vi.hoisted(() => ({
  mode: "desktop", session: vi.fn(), list: vi.fn(), local: vi.fn(), patch: vi.fn(), upload: vi.fn(), download: vi.fn(), create: vi.fn(),
  runningOrganize: vi.fn(), pollOrganize: vi.fn(), approvals: vi.fn(),
}));
const memoryContext = vi.hoisted(() => ({current: null as any}));
vi.mock("../../context", async (load) => {
  const actual = await load<typeof import("../../context")>();
  return {...actual, useMemoryManagementOutletContext: () => {
    const context = actual.useMemoryManagementOutletContext();
    memoryContext.current = context;
    return context;
  }};
});
vi.mock("@/runtime/mode", async (load) => ({ ...await load<object>(), isDesktopRuntime: () => mocks.mode === "desktop" }));
vi.mock("@/runtime/features", async (load) => {
  const actual = await load<typeof import("@/runtime/features")>();
  return { ...actual, get runtimeFeatures() { return actual.resolveRuntimeFeatures({ VITE_LAZYMIND_MODE: mocks.mode }); } };
});
vi.mock("@/runtime/cloud/session", async (load) => ({ ...await load<object>(), getCloudSession: mocks.session, beginCloudLogin: vi.fn() }));
vi.mock("../../cloudResourceApi", async (load) => ({ ...await load<object>(), listCloudResources: mocks.list, uploadCloudSkill: mocks.upload, downloadCloudResource: mocks.download }));
vi.mock("../../skillApi", async (load) => ({
  ...await load<object>(), listSkillAssetsPage: mocks.local, patchSkillAsset: mocks.patch, createSkillAsset: mocks.create,
  listSkillCategories: vi.fn().mockResolvedValue(["internal"]), listSkillTags: vi.fn().mockResolvedValue([]),
  listIncomingSkillShares: vi.fn().mockResolvedValue([]), listOutgoingSkillShares: vi.fn().mockResolvedValue([]),
  getSkillReviewSummary: vi.fn().mockResolvedValue({ runningTask: null, pendingCount: 0 }),
  getRunningSkillOrganizeTask: mocks.runningOrganize,
  getLatestSkillOrganizeTask: vi.fn().mockResolvedValue(null),
  waitForSkillOrganize: mocks.pollOrganize,
  listSkillOrganizeApprovals: mocks.approvals,
}));
vi.mock("@/components/auth", () => ({ AUTH_USER_CHANGE_EVENT: "lazymind:user-change", AgentAppsAuth: { getUserInfo: () => ({ id: "local-user", role: "user" }), isLoggedIn: () => true } }));
vi.mock("react-i18next", async (load) => ({ ...await load<object>(), useTranslation: () => ({ t: translation, i18n: { language: "zh-CN" } }) }));
vi.mock("../../components/MemoryDraftModal", () => ({ default: () => null }));
vi.mock("../../components/GlossaryInboxModal", () => ({ default: () => null }));
vi.mock("../../components/ShareModal", () => ({ default: () => null }));
vi.mock("../../components/SkillShareCenterModal", () => ({ default: () => null }));
vi.mock("./SkillAdminPublishModal", () => ({ default: () => null }));
vi.mock("@/modules/workflow/components/NewWorkflowModal", () => ({ default: () => null }));

import { desktopTestTranslation as translation } from "@/test/desktopResourceFixtures";
import MemoryManagement from "../../index";

function Location() { return <output aria-label="当前位置">{useLocation().pathname}</output>; }
function mount(entry = "/memory-management/skills") {
  return render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter initialEntries={[entry]}>
    <MemoryManagement embeddedTab="skills" /><Location />
  </MemoryRouter></ConfigProvider>);
}

beforeAll(installDesktopTestDOM);
beforeEach(() => {
  vi.clearAllMocks(); mocks.mode = "desktop"; mocks.patch.mockResolvedValue({});
  useChatInputStore.getState().setModeDraft();
  mocks.session.mockResolvedValue({ configured: true, reachability: "reachable", state: "signed_in", account_id: "account-a" });
  mocks.list.mockResolvedValue([cloudResource("cloud-only")]);
  mocks.runningOrganize.mockResolvedValue(null);
  mocks.approvals.mockResolvedValue([]);
  mocks.local.mockImplementation(async ({ page = 1, pageSize = 6 }) => ({ records: [localSkill("local-only")], total: 1, page, pageSize }));
});
afterEach(cleanup);

it.each(["desktop", "cloud"])("shows a retriable status check and then the pending proposals in %s", async (mode) => {
  mocks.mode = mode;
  mocks.runningOrganize.mockResolvedValueOnce({ requestId: "my-task", status: "organize_apply" });
  mocks.pollOrganize.mockRejectedValueOnce(new Error("offline")).mockImplementationOnce(async () => {
    mocks.approvals.mockResolvedValue([{ requestId: "my-task", items: [
      { id: "a", type: "refactor", status: "pending" },
      { id: "b", type: "refactor", status: "pending" },
    ] }]);
    return { requestId: "my-task", status: "completed" };
  });
  mount();
  expect(await screen.findByRole("button", { name: "整理状态未知" })).toBeDisabled();
  expect(screen.queryByText("技能整理失败")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重新查询" }));
  expect(await screen.findByRole("button", { name: "技能整理已完成" })).toBeVisible();
  expect(await screen.findByRole("button", { name: /待确认\s*2/ })).toBeVisible();
  expect(mocks.pollOrganize.mock.calls.map(([id]) => id)).toEqual(["my-task", "my-task"]);
});

async function openUrlImport(url: string) {
  await screen.findByText("local-only", { exact: true });
  fireEvent.click(screen.getByRole("button", { name: /新建技能/ }));
  fireEvent.click(await screen.findByText("从网络上导入"));
  const dialog = await screen.findByRole("dialog");
  await waitFor(() => expect(dialog).toBeVisible());
  fireEvent.change(within(dialog).getByRole("textbox"), { target: { value: url } });
  fireEvent.click(within(dialog).getByRole("button", { name: /导\s*入/ }));
  return dialog;
}

describe("skill URL import recovery", () => {
  it("keeps the entered URL visible while importing and closes after success", async () => {
    const request = deferred<string>();
    mocks.create.mockReturnValueOnce(request.promise);
    mount();
    const dialog = await openUrlImport("https://github.com/example/skills/tree/main/writer");
    expect(dialog).toBeVisible();
    expect(within(dialog).getByRole("textbox")).toHaveValue("https://github.com/example/skills/tree/main/writer");
    expect(within(dialog).getByRole("textbox")).toBeDisabled();
    await act(async () => { request.resolve("imported"); });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("explains oversized imports and carries the original URL into an editable chat draft", async () => {
    mocks.create.mockRejectedValueOnce({ response: { status: 413, data: { data: { code: "payload_too_large" } } } });
    mount();
    const url = "https://github.com/example/large/tree/release/writer?plain=1#readme";
    await openUrlImport(` ${url} `);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("技能包过大");
    expect(alert).toHaveTextContent("对话");
    expect(within(screen.getByRole("dialog")).getByRole("textbox")).toHaveValue(` ${url} `);
    fireEvent.click(within(alert).getByRole("button", { name: "去对话中安装" }));
    expect(screen.getByLabelText("当前位置")).toHaveTextContent("/agent/chat/home");
    expect(useChatInputStore.getState().modeDraft).toEqual({
      text: `请帮我从以下链接安装技能：\n${url}`,
      mentions: [], files: [],
    });
  });

  it.each(["github_multiple_skills", "skill_md_ambiguous"])("shows a directory-link correction for %s", async (code) => {
    mocks.create.mockRejectedValueOnce({ response: { status: 400, data: { data: { code } } } });
    mount();
    await openUrlImport("https://github.com/example/skills");
    expect(await screen.findByRole("alert")).toHaveTextContent("具体技能目录");
    expect(within(screen.getByRole("dialog")).getByRole("textbox")).toHaveValue("https://github.com/example/skills");
    expect(screen.queryByRole("button", { name: "去对话中安装" })).not.toBeInTheDocument();
  });

  it("retains an ordinary failed import for correction without showing an oversized recovery action", async () => {
    mocks.create.mockRejectedValueOnce({ response: { status: 500, data: { message: "database unavailable" } } });
    mount();
    await openUrlImport("https://github.com/example/skills");
    expect(await screen.findByRole("alert")).toHaveTextContent(translation("admin.memorySkillUploadFailed"));
    expect(screen.getByRole("dialog")).toBeVisible();
    expect(screen.queryByRole("button", { name: "去对话中安装" })).not.toBeInTheDocument();
  });
});

describe("Desktop 我的技能 local and Cloud integration", () => {
  it.each(["resolve", "reject"] as const)("keeps background cleanup refresh nonblocking and ignores aborted %s", async (outcome) => {
    mount();
    await screen.findByText("local-only", {exact: true});
    await act(async () => {});
    const pending = deferred<{records: ReturnType<typeof localSkill>[]; total: number; page: number; pageSize: number}>();
    const controller = new AbortController();
    mocks.local.mockImplementationOnce(() => pending.promise);
    let refresh!: Promise<void>;
    act(() => {
      refresh = memoryContext.current.refreshSkillAssets({background: true, signal: controller.signal, preserveChangeProposals: true});
    });
    expect(memoryContext.current.skillLoading).toBe(false);
    controller.abort();
    await act(async () => {
      if (outcome === "resolve") pending.resolve({records: [localSkill("stale-draft")], total: 1, page: 1, pageSize: 6});
      else pending.reject(new Error("cancelled cleanup refresh"));
      await refresh;
    });
    expect(memoryContext.current.skillLoading).toBe(false);
    expect(memoryContext.current.skillListError).toBe(false);
    expect(screen.queryByText("stale-draft", {exact: true})).not.toBeInTheDocument();
    expect(screen.getByText("local-only", {exact: true})).toBeVisible();
  });

  it.each(["desktop", "cloud", "local"].flatMap((mode) =>
    ["signed_in", "signed_out"].map((state) => ({ mode, state })),
  ))("isolates real navigation and Cloud access in $mode / $state", async ({ mode, state }) => {
    mocks.mode = mode;
    mocks.session.mockResolvedValue({ configured: true, reachability: "reachable", state, account_id: "account-a" });
    mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    const navigation = screen.getByRole("navigation", { name: translation("admin.memorySkillViewBarLabel") });
    expect(within(navigation).getAllByRole("button")).toHaveLength(3);
    expect(screen.queryAllByRole("tab", { name: /^(本地|云端)$/ })).toHaveLength(0);
    if (mode === "desktop" && state === "signed_in") {
      expect(await screen.findByText("cloud-only", { exact: true })).toBeVisible();
    } else {
      expect(screen.queryByText("cloud-only", { exact: true })).not.toBeInTheDocument();
      expect(mocks.list).not.toHaveBeenCalled();
      expect(screen.queryByRole("button", { name: translation("admin.memoryCloudUploadAction") })).not.toBeInTheDocument();
    }
    if (mode !== "desktop") expect(mocks.session).not.toHaveBeenCalled();
  });

  it.each(["desktop", "cloud", "local"].flatMap((mode) =>
    ["signed_in", "signed_out"].map((state) => ({ mode, state })),
  ))("opens legacy Cloud list links in 我的技能 in $mode / $state", async ({ mode, state }) => {
    mocks.mode = mode;
    mocks.session.mockResolvedValue({ configured: true, reachability: "reachable", state, account_id: "account-a" });
    mount("/memory-management/skills?skillView=cloud");
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(screen.getByRole("button", { name: "我的技能" })).toHaveAttribute("aria-current", "page");
    expect(screen.queryAllByRole("tab", { name: /^(本地|云端)$/ })).toHaveLength(0);
    expect(screen.queryByText("登录 LazyMind Cloud 后可查看和下载自己的云端资源")).not.toBeInTheDocument();
    if (mode !== "desktop") expect(mocks.session).not.toHaveBeenCalled();
  });

  it("updates Cloud skills on login and logout while retaining local skills", async () => {
    mocks.session.mockResolvedValue({ state: "signed_out" });
    mount();
    await screen.findByText("local-only", { exact: true });
    expect(mocks.list).not.toHaveBeenCalled();
    mocks.session.mockResolvedValue({ configured: true, reachability: "reachable", state: "signed_in", account_id: "account-a" });
    await act(async () => { window.dispatchEvent(new Event("lazymind:cloud-session-changed")); });
    await screen.findByText("cloud-only", { exact: true });
    mocks.session.mockResolvedValue({ state: "signed_out" });
    await act(async () => { window.dispatchEvent(new Event("lazymind:cloud-session-changed")); });
    await waitFor(() => expect(screen.queryByText("cloud-only", { exact: true })).not.toBeInTheDocument());
    expect(screen.getByText("local-only", { exact: true })).toBeVisible();
    expect(screen.queryByRole("button", { name: translation("admin.memoryCloudUploadAction") })).not.toBeInTheDocument();
  });

  it("shows builtin provenance before internal category while retaining unknown legacy sources", async () => {
    mocks.list.mockResolvedValue([]);
    mocks.local.mockResolvedValue({ records: [
      { ...localSkill("builtin-installed"), category: "internal", originBuiltinSkillUid: "builtin" },
      { ...localSkill("legacy-installed"), category: "learning" },
    ], total: 2, page: 1, pageSize: 20 });
    mount();
    const builtinRow = (await screen.findByText("builtin-installed", { exact: true })).closest("tr")!;
    expect(within(builtinRow).getByText(translation("admin.memorySkillOriginBuiltin"))).toBeVisible();
    expect(within(builtinRow).queryByText(translation("admin.memorySkillOriginInternal"))).not.toBeInTheDocument();
    const legacyRow = screen.getByText("legacy-installed", { exact: true }).closest("tr")!;
    expect(within(legacyRow).getByText(translation("admin.memorySkillOriginUnknown"))).toBeVisible();
    expect(within(legacyRow).getByText("learning")).toBeVisible();
  });
  it("shows both sources in 我的技能 without opening a separate cloud tab", async () => {
    mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(await screen.findByText("cloud-only", { exact: true })).toBeVisible();
    expect(screen.getByRole("button", { name: translation("admin.memoryCloudUploadAction") })).toBeVisible();
    expect(screen.getByRole("button", { name: "我的技能" })).toHaveAttribute("aria-current", "page");
    expect(mocks.upload).not.toHaveBeenCalled(); expect(mocks.download).not.toHaveBeenCalled();
  });

  it("keeps auto-update out of the installed skill table", async () => {
    mount();
    const name = await screen.findByText("local-only", { exact: true });
    const row = name.closest("tr")!;
    expect(within(row).queryByRole("switch")).not.toBeInTheDocument();
    expect(within(row).getByRole("button", { name: translation("admin.memoryEditItem") })).toBeVisible();
  });

  it.each(["present_current", "local_modified", "cloud_updated", "diverged", "incompatible"])("keeps local identity when presence is %s", async (status) => {
    mocks.list.mockResolvedValue([cloudResource("remote-copy", "skill", { local_exists: true, local_resource_id: "local-only", presence_status: status }), cloudResource("cloud-only")]);
    mount();
    expect(await screen.findByText("cloud-only", { exact: true })).toBeVisible();
    expect(screen.getAllByText("local-only", { exact: true })).toHaveLength(1);
    expect(screen.queryByText("remote-copy", { exact: true })).not.toBeInTheDocument();
  });

  it("does not redisplay a cloud copy whose local counterpart is outside the loaded page", async () => {
    mocks.list.mockResolvedValue([cloudResource("must-stay-hidden", "skill", { local_exists: true, local_resource_id: "off-page-local", presence_status: "local_modified" }), cloudResource("cloud-only")]);
    mount();
    expect(await screen.findByText("cloud-only", { exact: true })).toBeVisible();
    expect(screen.queryByText("must-stay-hidden")).not.toBeInTheDocument();
  });

  it("does not deduplicate unrelated skills by name", async () => {
    mocks.list.mockResolvedValue([cloudResource("cloud-distinct", "skill", { resource_name: "local-only" })]);
    mount();
    await waitFor(() => expect(screen.getAllByText("local-only", { exact: true })).toHaveLength(2));
  });

  it("paginates local rows followed by cloud-only rows without appending the cloud list to every page", async () => {
    const locals = Array.from({ length: 22 }, (_, i) => localSkill(`local-page-${i}`));
    mocks.local.mockImplementation(async ({ page = 1, pageSize = 6 }) => ({ records: locals.slice((page - 1) * pageSize, page * pageSize), total: 22, page, pageSize }));
    mocks.list.mockResolvedValue([cloudResource("cloud-tail-a"), cloudResource("cloud-tail-b")]);
    mount(); await screen.findByText("local-page-0", { exact: true });
    await waitFor(() => expect(mocks.list).toHaveBeenCalled());
    expect(screen.queryByText("cloud-tail-a")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTitle("2"));
    expect(await screen.findByText("local-page-20", { exact: true })).toBeVisible();
    expect(await screen.findByText("cloud-tail-a", { exact: true })).toBeVisible();
    expect(screen.getByText("cloud-tail-b", { exact: true })).toBeVisible();
    expect(screen.queryByText("local-page-0", { exact: true })).not.toBeInTheDocument();
  });

  it("opens a cloud-only skill using its explicit cloud detail route", async () => {
    mount(); fireEvent.click(await screen.findByText("cloud-only", { exact: true }));
    await waitFor(() => expect(screen.getByLabelText("当前位置")).toHaveTextContent("/memory-management/skills/cloud/cloud-only"));
    expect(mocks.download).not.toHaveBeenCalled();
  });

  it.each(["signed_out", "reauth_required", "offline"])("preserves local skills when session is %s", async (state) => {
    mocks.session.mockResolvedValue({ state }); mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(mocks.list).not.toHaveBeenCalled();
    expect(screen.queryByLabelText(translation("admin.memoryCloudUploadAction"))).not.toBeInTheDocument();
    expect(screen.queryByText(translation("admin.memoryCloudLoading"))).not.toBeInTheDocument();
    expect(screen.queryByText(translation("admin.memoryCloudLoadFailed"))).not.toBeInTheDocument();
  });

  it("keeps Cloud interaction invisible when the local session snapshot cannot be read", async () => {
    mocks.session.mockRejectedValue(new Error("session unavailable"));
    mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(mocks.list).not.toHaveBeenCalled();
    expect(screen.queryByLabelText(translation("admin.memoryCloudUploadAction"))).not.toBeInTheDocument();
    expect(screen.queryByText(translation("admin.memoryCloudLoadFailed"))).not.toBeInTheDocument();
  });

  it("preserves local skills without a Cloud request when the configured address is unreachable", async () => {
    mocks.session.mockResolvedValue({
      configured: true,
      reachability: "unreachable",
      state: "signed_in",
    });
    mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(mocks.list).not.toHaveBeenCalled();
  });

  it.each(["cloud", "local"])("leaves the existing %s runtime list local", async (mode) => {
    mocks.mode = mode; mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(mocks.list).not.toHaveBeenCalled();
  });

  it("preserves the local result and offers a retry after a Cloud failure", async () => {
    mocks.list.mockRejectedValue(new Error("fixture network unavailable")); mount();
    expect(await screen.findByText("local-only", { exact: true })).toBeVisible();
    expect(await screen.findByRole("alert")).toBeVisible();
    mocks.list.mockResolvedValue([cloudResource("cloud-recovered")]);
    fireEvent.click(screen.getByRole("button", { name: /重试/ }));
    expect(await screen.findByText("cloud-recovered", { exact: true })).toBeVisible();
  });

  it("discards an old account response after logout", async () => {
    const pending = deferred<ReturnType<typeof cloudResource>[]>(); mocks.list.mockReturnValueOnce(pending.promise);
    mount(); await waitFor(() => expect(mocks.list).toHaveBeenCalled());
    mocks.session.mockResolvedValue({ state: "signed_out" });
    await act(async () => { window.dispatchEvent(new Event("lazymind:cloud-session-changed")); });
    await act(async () => pending.resolve([cloudResource("old-account-secret-row")]));
    expect(screen.queryByText("old-account-secret-row")).not.toBeInTheDocument();
    expect(screen.getByText("local-only", { exact: true })).toBeVisible();
  });
});
