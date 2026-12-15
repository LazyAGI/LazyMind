import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { DragEndEvent } from "@dnd-kit/core";
import { ConfigProvider } from "antd";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import RecordList from "./index";
import { executorIntegrationPolicies, readAgentIntegrationStatus } from "@/runtime/desktopBridge";
vi.mock("@/runtime/desktopBridge", async (importOriginal) => ({
  ...await importOriginal<typeof import("@/runtime/desktopBridge")>(),
  readAgentIntegrationStatus: vi.fn(),
  executorIntegrationPolicies: vi.fn(),
}));
import { WORKFLOW_TASKS_CHANGED } from '@/modules/taskCenter/events';
import SidebarGroups, { type GroupBatchSelection } from "../../conversationOrganizer/SidebarGroups";
import { assignConversation, emitConversationGroupsChanged, getConversationGroup, listConversationGroups, type ConversationGroup } from "../../conversationOrganizer/api";
vi.mock("../../conversationOrganizer/api", () => ({ assignConversation: vi.fn(), getConversationGroup: vi.fn(), listConversationGroups: vi.fn().mockResolvedValue([]), removeConversation: vi.fn(), emitConversationGroupsChanged: vi.fn(), renameGroupConversation: (...args: unknown[]) => mocks.renameConversation(...args), CONVERSATION_GROUPS_CHANGED_EVENT: "groups-changed" }));
import { emitConversationActivity } from "@/modules/chat/utils/conversationActivity";
import { CHAT_CONVERSATION_FILTER_KEY, CHAT_CONVERSATION_LIST_REFRESH_EVENT, CHAT_CONVERSATION_MODE_KEY, CHAT_CONVERSATION_SOURCES_KEY, selectChatConversationFilter } from "@/modules/chat/constants/chat";
import { useConversationRunningStore } from "@/modules/chat/store/conversationRunning";
import { CONVERSATION_DRAG } from "../../conversationOrganizer/drag";
vi.mock("@/components/auth", () => ({ AgentAppsAuth: { getUserInfo: () => ({ userId: "record-owner" }) }, AUTH_USER_CHANGE_EVENT: "record-user-change" }));

vi.mock("../BatchArchiveFeedback", () => ({ showBatchArchiveFeedback: (...args: unknown[]) => mocks.showBatchArchiveFeedback(...args) }));

const drag = vi.hoisted(() => ({ end: (_event: DragEndEvent): Promise<void> | void => {} }));
vi.mock("@dnd-kit/core", async () => {
  const actual = await vi.importActual<typeof import("@dnd-kit/core")>("@dnd-kit/core");
  return {
    ...actual,
    DndContext: (props: React.ComponentProps<typeof actual.DndContext>) => {
      if (!props.id) drag.end = props.onDragEnd!;
      return <actual.DndContext {...props} />;
    },
  };
});

const mocks = vi.hoisted(() => ({
  listConversations: vi.fn(),
  selectionSnapshot: vi.fn(),
  setPinned: vi.fn(),
  reorder: vi.fn(),
  deleteConversation: vi.fn(),
  getConversationDetail: vi.fn(),
  renameConversation: vi.fn(),
  listChatExecutors: vi.fn(),
  messageSuccess: vi.fn(),
  messageError: vi.fn(),
  messageOpen: vi.fn(),
  localizedError: vi.fn(() => "请求失败"),
  batchDelete: vi.fn(),
  exportConversations: vi.fn(),
  archiveConversation: vi.fn(),
  unarchiveConversation: vi.fn(),
  showBatchArchiveFeedback: vi.fn(),
  listArchiveFolders: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      ({
        "chat.conversationGroupPinned": "已置顶",
        "chat.conversationGroupRecent": "最近",
        "chat.conversationMainLabel": "主对话",
        "chat.pinConversation": "置顶",
        "chat.unpinConversation": "取消置顶",
        "chat.pinConversationSuccess": "会话已置顶",
        "chat.unpinConversationSuccess": "已取消置顶",
        "chat.pinConversationFailed": "置顶状态更新失败，请重试",
        "chat.reorderConversationFailed": "顺序保存失败，请重试",
        "settingsPage.recovery.moreActions": "更多操作",
        "settingsPage.recovery.archiveAction": "归档",
        "conversationRename.name": "会话名称",
        "settingsPage.recovery.moveToTrashTitle": "将对话移入回收站？",
        "settingsPage.recovery.moveToTrash": "移入回收站",
        "chat.batch": "批量",
        "chat.selectAll": "全选",
        "chat.conversationChildSourceLabel": "来源",
        "chat.conversationChildForkLabel": "分支来源",
        "chat.expandChildConversations": `展开${params?.count}个子会话`,
        "chat.collapseChildConversations": "收起子会话",
        "chat.childConversationsLabel": `${params?.parent}的子会话`,
        "chat.conversationSidechatRelationshipTooltip":
          `“${params?.child}”是“${params?.parent}”的侧聊子会话`,
        "chat.conversationForkRelationshipTooltip":
          `“${params?.child}”由“${params?.parent}”Fork而来`,
        "chat.conversationGenericRelationshipTooltip":
          `“${params?.child}”来源于“${params?.parent}”`,
        "chat.conversationSourceFrom": `来源：${params?.parent}`,
        "chat.conversationForkedFrom": `分支来源：${params?.parent}`,
      })[key] || key,
  }),
}));

vi.mock("antd", async () => {
  const actual = await vi.importActual<typeof import("antd")>("antd");
  return {
    ...actual,
    message: {
      success: mocks.messageSuccess,
      error: mocks.messageError,
      warning: vi.fn(),
      open: mocks.messageOpen,
      destroy: vi.fn(),
    },
  };
});

vi.mock("@/modules/chat/utils/request", () => ({
  ChatServiceApi: () => ({
    conversationServiceListConversations: (query: unknown, options: { params?: { selection_snapshot?: boolean } }) => options?.params?.selection_snapshot ? mocks.selectionSnapshot(query, options) : mocks.listConversations(query, options),
    conversationServiceSetPinned: mocks.setPinned,
    conversationServiceReorder: mocks.reorder,
    conversationServiceDeleteConversation: mocks.deleteConversation,
    conversationServiceGetConversationDetail: mocks.getConversationDetail,
  }),
  ConversationSettingsApi: () => ({
    listChatExecutors: mocks.listChatExecutors,
  }),
}));

vi.mock("@/api/generated/core-client", () => ({
  Configuration: class {},
  ConversationsApiFactory: () => ({ apiCoreConversationExportPost: mocks.exportConversations }),
  DefaultApiFactory: () => ({ apiCoreConversationsBatchDeletePost: mocks.batchDelete }),
}));

vi.mock("@/components/request", () => ({ axiosInstance: {}, BASE_URL: "", getLocalizedErrorMessage: mocks.localizedError }));
vi.mock("@/modules/chat/store/chatThink", () => ({
  useChatThinkStore: () => ({ setThink: vi.fn() }),
}));
vi.mock("@/modules/chat/store/chatNewMessage", () => ({
  useChatNewMessageStore: () => ({ setNewMessage: vi.fn() }),
}));
vi.mock("@/modules/settings/recoveryApi", () => ({
  unarchiveConversation: mocks.unarchiveConversation,
  archiveConversation: mocks.archiveConversation,
  listArchiveFolders: mocks.listArchiveFolders,
  createArchiveFolder: vi.fn(),
}));
vi.mock("@/modules/chat/utils/download", () => ({ downloadStream: vi.fn() }));

const newerConversation = {
  conversation_id: "newer",
  display_name: "较新的会话",
  update_time: new Date(Date.now() - 60_000).toISOString(),
  search_config: {},
};
const olderConversation = {
  conversation_id: "older",
  display_name: "较早的会话",
  update_time: new Date(Date.now() - 120_000).toISOString(),
  search_config: {},
};

function renderRecordList(currentSessionId = "", onSelected = vi.fn(), onRemove = vi.fn()) {
  return render(
    <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList
        compact
        hideHeader
        currentSessionId={currentSessionId}
        onSelected={onSelected}
        onRemove={onRemove}
      />
    </MemoryRouter></ConfigProvider>,
  );
}

function moreActionsFor(title: string) {
  const recordList = document.querySelector(".record-list");
  const record = recordList
    ? within(recordList as HTMLElement).getByText(title).closest(".record")
    : null;
  if (!(record instanceof HTMLElement)) {
    throw new Error(`record not found: ${title}`);
  }
  return within(record).getByRole("button", { name: "更多操作" });
}

function ArchiveLocation() {
  const location = useLocation();
  return <output data-testid="archive-location">{location.search}</output>;
}

describe("RecordList conversation pinning", () => {
  it.each(['focus', WORKFLOW_TASKS_CHANGED])('discovers newly published external results after %s', async event => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation] } });
    renderRecordList();
    await screen.findByText(newerConversation.display_name);
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation, {
      ...olderConversation, display_name: 'External paper results', external_workflow_session_id: 'published-run',
    }] } });
    act(() => window.dispatchEvent(new Event(event)));
    expect(await screen.findByText('External paper results')).toBeVisible();
    expect(screen.getByLabelText('chat.externalWorkflowResult')).toBeInTheDocument();
  });
  it('labels external workflow results and preserves the normal conversation selection', async () => {
    const external = { ...newerConversation, external_workflow_session_id: 'run-42', execution_owner: 'external_agent', source_type: 'external_workflow' };
    mocks.listConversations.mockResolvedValue({ data: { conversations: [external] } });
    const selected = vi.fn();
    renderRecordList('', selected);
    await screen.findByLabelText('chat.externalWorkflowResult');
    fireEvent.click(screen.getByText(external.display_name));
    expect(selected).toHaveBeenCalledWith(expect.objectContaining({ conversation_id: external.conversation_id, external_workflow_session_id: 'run-42' }));
  });
  it.each([
    { kind: "group", task: false, canPin: false },
    { kind: "group", task: true, canPin: false },
    { kind: undefined, task: false, canPin: false },
    { kind: "project", task: false, canPin: true },
  ])("keeps member pinning out of ordinary groups (kind=$kind, task=$task)", async ({ kind, task, canPin }) => {
    const group = { id: "group-1", name: "对话组", kind, is_task_conv: task } as ConversationGroup;
    vi.mocked(getConversationGroup).mockResolvedValue({ group, conversations: [{ conversation_id: "member", display_name: "组内对话", membership_revision: 1 }], nextPageToken: "" });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><SidebarGroups groups={[group]} isTaskConv={task} onEdit={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText("组内对话");
    fireEvent.click(screen.getByRole("button", { name: "conversationOrganizer.conversationMore" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByRole("menuitem", { name: "conversationOrganizer.renameConversation" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "归档" })).toBeInTheDocument();
    expect(Boolean(within(menu).queryByRole("menuitem", { name: "置顶" }))).toBe(canPin);
    expect(mocks.setPinned).not.toHaveBeenCalled();
  });

  it.each([{ pinned_at: olderConversation.update_time }, { is_pinned: true }])(
    "can unpin a legacy ordinary-group member from the pinned list (%j)", async (pinState) => {
      mocks.listConversations.mockResolvedValue({ data: { conversations: [
        { ...olderConversation, group_id: "group-1", ...pinState },
      ] } });
      mocks.setPinned.mockResolvedValue({ data: { is_pinned: false, pinned_at: null } });
      renderRecordList();
      const title = await screen.findByText(olderConversation.display_name);
      expect(title.closest(".record-group")).toHaveTextContent("已置顶");
      fireEvent.click(moreActionsFor(olderConversation.display_name));
      fireEvent.click(await screen.findByRole("menuitem", { name: "取消置顶" }));
      await waitFor(() => expect(mocks.setPinned).toHaveBeenCalledWith(olderConversation.conversation_id, false));
      expect(emitConversationGroupsChanged).toHaveBeenCalled();
      expect(screen.queryByText("已置顶")).not.toBeInTheDocument();
    },
  );

  it.each([false, true])("keeps global actions above all conversations and the organizer beside recent conversations (pinned=%s)", async (pinned) => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [
      { ...newerConversation, ...(pinned ? { pinned_at: newerConversation.update_time, is_pinned: true } : {}) },
    ] } });
    render(<MemoryRouter><RecordList compact hideSearch showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter>);
    const organize = await screen.findByRole("button", { name: /conversationOrganizer.organize/ });
    const header = organize.closest(".record-header-top")!;
    expect(header).toContainElement(organize);
    expect(within(header as HTMLElement).getByText("最近")).toBeInTheDocument();
    expect(within(header as HTMLElement).queryByRole("button", { name: "批量" })).not.toBeInTheDocument();
    const globalHeader = document.querySelector<HTMLElement>(".record-global-header")!;
    expect(globalHeader).not.toBeNull();
    for (const name of ["chat.filterConversationType", "settingsPage.recovery.viewArchived", "批量"]) {
      expect(within(globalHeader).getByRole("button", { name })).toBeEnabled();
    }
    expect(globalHeader.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });
  it("shows the organizer beside recent task conversations", async () => {
    sessionStorage.setItem(CHAT_CONVERSATION_MODE_KEY, "task");
    render(<MemoryRouter><RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter>);
    expect(await screen.findByRole("button", { name: /conversationOrganizer.organize/ })).toBeVisible();
  });

  it.each(["normal", "task"])("opens archives for the current %s filter", async filter => {
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, filter);
    render(<MemoryRouter><RecordList currentSessionId="" compact showBatchActions onSelected={vi.fn()} onRemove={vi.fn()} /><ArchiveLocation /></MemoryRouter>);
    fireEvent.click(screen.getByRole("button", { name: "settingsPage.recovery.viewArchived" }));
    expect(screen.getByTestId("archive-location")).toHaveTextContent(`kind=${filter === "task" ? "task" : "dialog"}`);
  });

  it.each(["normal", "task"])("refreshes archives when a single %s archive is undone after navigation", async filter => {
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, filter);
    mocks.listConversations.mockResolvedValue({ data: { conversations: [{ ...newerConversation, is_task_conv: filter === "task" }] } });
    const source = render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList currentSessionId="" compact onSelected={vi.fn()} onRemove={vi.fn()} /><ArchiveLocation />
    </MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    fireEvent.click(await screen.findByRole("menuitem", { name: /归档/ }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByRole("radio");
    fireEvent.click(within(dialog).getByRole("button", { name: "归档" }));
    await waitFor(() => expect(mocks.messageOpen).toHaveBeenCalled());
    const notice = render(mocks.messageOpen.mock.calls[0][0].content);
    fireEvent.click(within(notice.container).getByRole("button", { name: "settingsPage.recovery.viewArchived" }));
    expect(screen.getByTestId("archive-location")).toHaveTextContent(`view=archive&kind=${filter === "task" ? "task" : "dialog"}`);
    source.unmount();

    const refresh = vi.fn();
    window.addEventListener(CHAT_CONVERSATION_LIST_REFRESH_EVENT, refresh);
    try {
      let finishUndo!: () => void;
      mocks.unarchiveConversation.mockReturnValue(new Promise<void>(resolve => { finishUndo = resolve; }));
      fireEvent.click(within(notice.container).getByRole("button", { name: "settingsPage.recovery.undo" }));
      expect(mocks.unarchiveConversation).toHaveBeenCalledWith("newer");
      expect(refresh).not.toHaveBeenCalled();
      await act(async () => finishUndo());
      expect(refresh).toHaveBeenCalledOnce();
      expect(mocks.messageSuccess).toHaveBeenCalledWith("settingsPage.recovery.unarchived");
    } finally {
      window.removeEventListener(CHAT_CONVERSATION_LIST_REFRESH_EVENT, refresh);
    }
  });

  it.each(["recent", "pinned", "search", "task"].flatMap(scope => ["click", "hover", "contextMenu"].map(trigger => [scope, trigger])))("opens the rename dialog from %s using %s without selecting a conversation", async (scope, trigger) => {
    const onSelected = vi.fn();
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, scope === "task" ? "task" : "normal");
    mocks.listConversations.mockResolvedValue({ data: { conversations: [{ ...newerConversation, is_pinned: scope === "pinned", is_task_conv: scope === "task" }] } });
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { display_name: newerConversation.display_name, title_revision: 2 } } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList currentSessionId="" compact hideHeader searchText={scope === "search" ? "会话" : undefined} onSelected={onSelected} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    const title = await screen.findByText(newerConversation.display_name);
    if (trigger === "contextMenu") fireEvent.contextMenu(title.closest(".record")!);
    else if (trigger === "hover") fireEvent.mouseEnter(moreActionsFor(newerConversation.display_name));
    else fireEvent.click(moreActionsFor(newerConversation.display_name));
    fireEvent.click(await screen.findByRole("menuitem", { name: "conversationOrganizer.renameConversation" }));
    const dialog = await screen.findByRole("dialog", { name: "conversationOrganizer.renameConversation" });
    await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
    expect(within(dialog).getByRole("textbox", { name: "会话名称" })).toHaveValue(newerConversation.display_name);
    expect(within(dialog).getByRole("textbox").closest(".record")).toBeNull();
    expect(screen.getByText(newerConversation.display_name)).toBeInTheDocument();
    expect(onSelected).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "common.cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.renameConversation).not.toHaveBeenCalled();
  });

  it("keeps a delayed hover from reopening actions behind the rename dialog", async () => {
    renderRecordList();
    await screen.findByText(newerConversation.display_name);
    const more = moreActionsFor(newerConversation.display_name);
    fireEvent.click(more);
    fireEvent.click(await screen.findByRole("menuitem", { name: "conversationOrganizer.renameConversation" }));
    await screen.findByRole("dialog");
    vi.useFakeTimers();
    fireEvent.mouseEnter(more);
    await act(async () => vi.advanceTimersByTimeAsync(300));
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it.each(["click", "hover", "contextMenu"])("dismisses a %s menu after leaving the whole conversation row", async trigger => {
    renderRecordList();
    const title = await screen.findByText(newerConversation.display_name);
    const row = title.closest(".record")!;
    if (trigger === "contextMenu") fireEvent.contextMenu(row);
    else if (trigger === "hover") fireEvent.mouseEnter(moreActionsFor(newerConversation.display_name));
    else fireEvent.click(moreActionsFor(newerConversation.display_name));
    await screen.findByRole("menu");
    // Right-clicking a row need not ever enter the Dropdown's button or popup.
    fireEvent.pointerMove(row);
    fireEvent.pointerMove(document.body);
    await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
  });

  it("keeps the menu and its portaled group picker usable while crossing the popup gap", async () => {
    const onSelected = vi.fn();
    renderRecordList("", onSelected);
    const title = await screen.findByText(newerConversation.display_name);
    fireEvent.contextMenu(title.closest(".record")!);
    const menu = await screen.findByRole("menu");
    await waitFor(() => expect(menu).toBeVisible());
    const actions = within(menu).getAllByRole("menuitem");
    expect(actions.map(action => action.textContent)).toEqual([
      "conversationOrganizer.renameConversation", "置顶", "conversationOrganizer.groups",
      "归档", "common.delete",
    ]);
    expect(actions.every(action => action.querySelector(".anticon"))).toBe(true);
    vi.useFakeTimers();
    fireEvent.pointerMove(document.body);
    await act(async () => vi.advanceTimersByTimeAsync(50));
    fireEvent.pointerMove(menu);
    await act(async () => vi.advanceTimersByTimeAsync(200));
    expect(menu).toBeVisible();
    vi.useRealTimers();
    fireEvent.mouseEnter(within(menu).getByRole("menuitem", { name: /conversationOrganizer.groups/ }));
    const search = await screen.findByPlaceholderText("conversationOrganizer.searchGroups");
    await waitFor(() => expect(search).toBeVisible());
    fireEvent.click(within(menu).getByRole("menuitem", { name: /conversationOrganizer.groups/ }));
    expect(onSelected).not.toHaveBeenCalled();
    vi.useFakeTimers();
    fireEvent.pointerMove(document.body);
    await act(async () => vi.advanceTimersByTimeAsync(50));
    fireEvent.pointerMove(search);
    await act(async () => vi.advanceTimersByTimeAsync(200));
    expect(menu).toBeVisible();
    expect(search).toBeVisible();
    fireEvent.wheel(search);
    expect(menu).toBeVisible();
    fireEvent.keyDown(search, { key: "Escape" });
    await act(async () => vi.advanceTimersByTimeAsync(300));
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("does not let an old row's delayed close dismiss a newly opened menu", async () => {
    renderRecordList();
    const title = await screen.findByText(newerConversation.display_name);
    fireEvent.contextMenu(title.closest(".record")!);
    const menu = await screen.findByRole("menu");
    await waitFor(() => expect(menu).toBeVisible());
    vi.useFakeTimers();
    fireEvent.pointerMove(document.body);
    fireEvent.contextMenu(screen.getByText(olderConversation.display_name).closest(".record")!);
    fireEvent.pointerMove(screen.getByText(olderConversation.display_name));
    await act(async () => vi.advanceTimersByTimeAsync(300));
    expect(screen.getAllByRole("menu")).toHaveLength(1);
    fireEvent.wheel(document.body);
    await act(async () => vi.advanceTimersByTimeAsync(300));
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("dismisses a context menu when the pointer leaves the browser content", async () => {
    renderRecordList();
    const title = await screen.findByText(newerConversation.display_name);
    fireEvent.contextMenu(title.closest(".record")!);
    await screen.findByRole("menu");
    fireEvent.pointerOut(document.body, { relatedTarget: null });
    await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
  });

  it.each([false, true])("renames Chat/Work from a dialog without changing ordering (work=%s)", async (work) => {
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, JSON.stringify([work ? "task" : "normal"]));
    mocks.listConversations.mockResolvedValue({ data: { conversations: [
      { ...olderConversation, is_task_conv: work, is_pinned: true, pinned_at: olderConversation.update_time },
      { ...newerConversation, is_task_conv: work },
    ] } });
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { display_name: olderConversation.display_name, title_revision: 0 } } });
    mocks.renameConversation.mockResolvedValue({ display_name: "自定义会话", title_revision: 1 });
    renderRecordList();
    await screen.findByText("较早的会话");
    fireEvent.click(moreActionsFor("较早的会话"));
    fireEvent.click(await screen.findByText("conversationOrganizer.renameConversation"));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    const input = screen.getByRole("textbox", { name: "会话名称" });
    expect(input.closest(".record")).toBeNull();
    await waitFor(() => expect(input).not.toHaveAttribute("readonly"));
    const before = Array.from(document.querySelectorAll(".record .update-time"), el => el.textContent);
    fireEvent.change(input, { target: { value: "自定义会话" } });
    fireEvent.click(screen.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.renameConversation).toHaveBeenCalledWith("older", "自定义会话", 0);
    expect(screen.getByText("自定义会话")).toBeInTheDocument();
    expect(Array.from(document.querySelectorAll(".record .title"), el => el.textContent)).toEqual(["自定义会话", "较新的会话"]);
    expect(Array.from(document.querySelectorAll(".record .update-time"), el => el.textContent)).toEqual(before);
  });
  afterEach(() => { vi.useRealTimers();  });

  it("allows cross-date dragging and keeps manual order after reload without changing activity dates", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-09-14T12:00:00"));
    const conversations = [
      { conversation_id: "today", display_name: "今天对话", update_time: "2026-09-14T08:00:00Z", search_config: {} },
      { conversation_id: "earlier", display_name: "更早对话", update_time: "2026-09-01T08:00:00Z", search_config: {} },
    ];
    mocks.listConversations.mockResolvedValue({ data: { conversations } });
    mocks.reorder.mockImplementation(async () => {
      mocks.listConversations.mockResolvedValue({ data: { conversations: [
        { ...conversations[1], history_order: 1 }, { ...conversations[0], history_order: 2 },
      ] } });
      return { data: { conversation_id: "earlier", is_pinned: false, history_order: 1,
        order_updates: [{ conversation_id: "earlier", history_order: 1 }, { conversation_id: "today", history_order: 2 }] } };
    });
    const view = renderRecordList();
    await screen.findByText("今天对话");
    expect(screen.getByText("最近")).toBeInTheDocument();
    expect(screen.queryByText("今天", { exact: true })).not.toBeInTheDocument();
    await act(async () => drag.end({ active: { id: "earlier" }, over: { id: "today" } } as DragEndEvent));
    expect(mocks.reorder).toHaveBeenCalledWith("earlier", "today", "before");
    const expectOrder = () => {
      expect(Array.from(document.querySelectorAll(".record .title"), el => el.textContent)).toEqual(["更早对话", "今天对话"]);
      expect(Array.from(document.querySelectorAll(".record .update-time"), el => el.textContent)).toEqual(["09/01", "09/14"]);
    };
    await waitFor(expectOrder);
    view.unmount();
    renderRecordList();
    await screen.findByText("今天对话");
    expectOrder();
  });

  it("includes conversations in custom groups when batch mode is enabled", async () => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [
      newerConversation, { ...olderConversation, group_id: "group-1" },
    ] } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    expect(screen.queryByText(olderConversation.display_name)).not.toBeInTheDocument();
    fireEvent.click(screen.getByText("批量"));
    const groupedRow = await screen.findByText(olderConversation.display_name);
    expect(groupedRow.closest(".export-checkbox-item")).not.toHaveClass("ant-checkbox-wrapper-disabled");
    fireEvent.click(screen.getByText("全选"));
    await waitFor(() => expect(screen.getAllByRole("checkbox").filter((item) => (item as HTMLInputElement).checked)).toHaveLength(3));
  });

  it("requires confirmation and preserves the conversation when deletion is cancelled", async () => {
    const onRemove = vi.fn();
    const onSelected = vi.fn();
    renderRecordList("older", onSelected, onRemove);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    const menuItem = await screen.findByRole("menuitem", { name: /common.delete/ });
    expect(menuItem).toHaveClass("ant-dropdown-menu-item-danger");
    fireEvent.click(menuItem);
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveAccessibleName("将对话移入回收站？");
    expect(within(dialog).getByText(newerConversation.display_name)).toHaveClass("conversation-trash-confirm-name");
    expect(within(dialog).getByText("settingsPage.recovery.moveToTrashDescription")).toBeInTheDocument();
    expect(mocks.deleteConversation).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "common.cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getByText(newerConversation.display_name)).toBeInTheDocument();
    expect(onRemove).not.toHaveBeenCalled();
    expect(onSelected).not.toHaveBeenCalled();
  });

  it("keeps a failed deletion open and allows an immediate successful retry", async () => {
    mocks.deleteConversation.mockRejectedValueOnce(new Error("offline"));
    const onRemove = vi.fn();
    renderRecordList("newer", vi.fn(), onRemove);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    fireEvent.click(await screen.findByRole("menuitem", { name: /common.delete/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "common.delete" }));
    await waitFor(() => expect(mocks.messageError).toHaveBeenCalledWith("settingsPage.recovery.operationFailed"));
    expect(within(document.querySelector(".record-list") as HTMLElement).getByText(newerConversation.display_name)).toBeInTheDocument();
    expect(onRemove).not.toHaveBeenCalled();
    mocks.listConversations.mockResolvedValue({ data: { conversations: [olderConversation] } });
    fireEvent.click(await within(dialog).findByRole("button", { name: "common.delete" }));
    await waitFor(() => expect(onRemove).toHaveBeenCalledWith(expect.objectContaining({ conversation_id: "newer" })));
    expect(mocks.deleteConversation).toHaveBeenCalledTimes(2);
    expect(mocks.messageSuccess).toHaveBeenCalledWith("chat.deleteConversationSuccess");
    await waitFor(() => expect(screen.queryByText(newerConversation.display_name)).not.toBeInTheDocument());
  });

  it.each(["recent", "pinned", "search"])("shows the shared confirmation and fork notice from %s", async source => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [{ ...newerConversation, is_pinned: source === "pinned" }] } });
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { has_fork_descendants: true } } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList currentSessionId="" compact hideHeader
      searchText={source === "search" ? "会话" : undefined} onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    fireEvent.click(await screen.findByRole("menuitem", { name: /common.delete/ }));
    const dialog = await screen.findByRole("dialog", { name: "将对话移入回收站？" });
    expect(within(dialog).getByText(newerConversation.display_name)).toBeInTheDocument();
    expect(within(dialog).getByText("chat.fork.deleteNotice")).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "common.cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.deleteConversation).not.toHaveBeenCalled();
  });

  it("shows loading and blocks repeated deletion while the request is pending", async () => {
    let resolveDelete!: (value: object) => void;
    mocks.deleteConversation.mockImplementation(() => new Promise(resolve => { resolveDelete = resolve; }));
    renderRecordList();
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    fireEvent.click(await screen.findByRole("menuitem", { name: /common.delete/ }));
    const dialog = await screen.findByRole("dialog");
    const submit = within(dialog).getByRole("button", { name: "common.delete" });
    fireEvent.click(submit);
    await waitFor(() => expect(submit).toHaveClass("ant-btn-loading"));
    fireEvent.click(submit);
    expect(mocks.deleteConversation).toHaveBeenCalledTimes(1);
    mocks.listConversations.mockResolvedValue({ data: { conversations: [olderConversation] } });
    await act(async () => resolveDelete({}));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("keeps unsuccessful batch deletions selected and does not close their active conversation", async () => {
    mocks.batchDelete.mockResolvedValue({ data: { deleted_count: 1, deleted_ids: ["older"] } });
    const onRemove = vi.fn();
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId="newer" onSelected={vi.fn()} onRemove={onRemove} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByText("批量"));
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(screen.getByRole("checkbox", { name: /全选/ })).toBeChecked());
    fireEvent.click(screen.getByRole("button", { name: /common.actions/ }));
    expect(await screen.findByRole("menuitem", { name: /chat.batchArchive/ })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: /common.delete/ }));
    const dialog = await screen.findByRole("dialog");
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation] } });
    fireEvent.click(within(dialog).getByRole("button", { name: "common.delete" }));
    await waitFor(() => expect(mocks.batchDelete).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByText(olderConversation.display_name)).not.toBeInTheDocument());
    expect(onRemove).not.toHaveBeenCalled();
    expect(screen.getByRole("checkbox", { name: new RegExp(newerConversation.display_name) })).toBeChecked();
  });

  it("archives selected conversations and retains only failures for retry", async () => {
    mocks.archiveConversation.mockImplementation(async (id: string) => {
      if (id === "older") throw new Error("offline");
    });
    const onRemove = vi.fn();
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId="newer" onSelected={vi.fn()} onRemove={onRemove} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByText("批量"));
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(screen.getByRole("checkbox", { name: /全选/ })).toBeChecked());
    fireEvent.click(screen.getByRole("button", { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /chat.batchArchive/ }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByRole("radio");
    mocks.listConversations.mockResolvedValue({ data: { conversations: [olderConversation] } });
    fireEvent.click(within(dialog).getByRole("button", { name: "归档" }));
    await waitFor(() => expect(onRemove).toHaveBeenCalledWith(expect.objectContaining({ conversation_id: "newer" })));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByText(newerConversation.display_name)).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: new RegExp(olderConversation.display_name) })).toBeChecked();
    expect(mocks.archiveConversation.mock.calls).toEqual([["newer", null, true], ["older", null, true]]);
    expect(mocks.batchDelete).not.toHaveBeenCalled();
    expect(mocks.showBatchArchiveFeedback).toHaveBeenCalledWith({ count: 1, receipts: [], onViewArchived: expect.any(Function) });
    mocks.archiveConversation.mockResolvedValue(undefined);
    mocks.listConversations.mockResolvedValue({ data: { conversations: [] } });
    fireEvent.click(screen.getByRole("button", { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /chat.batchArchive/ }));
    const retry = await screen.findByRole("dialog");
    await within(retry).findByRole("radio");
    fireEvent.click(within(retry).getByRole("button", { name: "归档" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "批量" })).toBeInTheDocument());
    expect(mocks.archiveConversation.mock.calls).toEqual([["newer", null, true], ["older", null, true], ["older", null, true]]);
    expect(screen.queryByText(olderConversation.display_name)).not.toBeInTheDocument();
  });

  it.each([true, false])("only removes dependent side chats with their parent (sidechat=%s)", async (sidechat) => {
    const related = {
      ...olderConversation,
      ...(sidechat ? { parent_conversation_id: "newer", relation_type: "sidechat" }
        : { fork_origin: { source_conversation_id: "newer", source_title_snapshot: newerConversation.display_name } }),
    };
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation, related] } });
    const onRemove = vi.fn();
    renderRecordList("older", vi.fn(), onRemove);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    fireEvent.click(await screen.findByRole("menuitem", { name: /common.delete/ }));
    const dialog = await screen.findByRole("dialog");
    mocks.listConversations.mockResolvedValue({ data: { conversations: sidechat ? [] : [related] } });
    fireEvent.click(within(dialog).getByRole("button", { name: "common.delete" }));
    await waitFor(() => expect(mocks.messageSuccess).toHaveBeenCalledWith("chat.deleteConversationSuccess"));
    if (sidechat) expect(onRemove).toHaveBeenCalledWith(expect.objectContaining({ conversation_id: "older" }));
    else expect(onRemove).not.toHaveBeenCalled();
  });

  it("shows the fork source in the recent list even when only the detail contains it", async () => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [olderConversation] } });
    let resolveDetail!: (value: unknown) => void;
    mocks.getConversationDetail.mockImplementationOnce(() => new Promise(resolve => { resolveDetail = resolve; }));
    renderRecordList();
    fireEvent.mouseOver(await screen.findByText(olderConversation.display_name));
    const card = await screen.findByRole("region", { name: "chat.conversationPreview" });
    expect(within(card).queryByText("主对话")).not.toBeInTheDocument();
    await act(async () => resolveDetail({ data: { conversation: { fork_origin: {
      source_conversation_id: "newer", source_title_snapshot: newerConversation.display_name,
    } } } }));
    await waitFor(() => expect(within(card).getByText(`分支来源：${newerConversation.display_name}`)).toBeVisible());
    expect(within(card).queryByText("主对话")).not.toBeInTheDocument();
  });

  it("allows an independent fork conversation to be archived", async () => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [{ ...newerConversation,
      fork_origin: { source_conversation_id: "source", source_title_snapshot: "分支来源" },
    }] } });
    renderRecordList();
    await screen.findByText(newerConversation.display_name);
    expect(screen.queryByRole("button", { name: /展开1个子会话/ })).not.toBeInTheDocument();
    fireEvent.click(moreActionsFor(newerConversation.display_name));
    expect(await screen.findByRole("menuitem", { name: /归档/ })).toBeInTheDocument();
  });

  it("keeps custom groups visible and includes paginated group members in batch actions", async () => {
    const group = { id: "group-batch", name: "批量回归组" } as any;
    const batchGroups = [group];
    const member = { conversation_id: "group-only", display_name: "不在历史首页的组内对话", membership_revision: 1 };
    const pinned = { ...member, conversation_id: "group-pinned", display_name: "组内置顶对话", pinned_at: new Date().toISOString() };
    const nextMember = { ...member, conversation_id: "group-next", display_name: "组内下一页" };
    vi.mocked(getConversationGroup).mockImplementation(async (_id, token) => ({
      group, conversations: token ? [nextMember] : [member, pinned], nextPageToken: token ? "" : "group-page-2",
    }));
    mocks.listConversations.mockResolvedValue({ data: { conversations: [
      newerConversation,
      { ...pinned, group_id: group.id, update_time: pinned.pinned_at },
      { ...member, group_id: group.id },
      { ...nextMember, group_id: group.id },
    ] } });
    mocks.selectionSnapshot.mockImplementation(async (_query, { params }) => ({ data: { selection_complete: true,
      conversations: params.selection_group_id ? [member, pinned, nextMember] : [newerConversation, { ...pinned, group_id: group.id }, { ...member, group_id: group.id }, { ...nextMember, group_id: group.id }],
    } }));
    mocks.batchDelete.mockResolvedValue({ data: { deleted_count: 1 } });
    const onRemove = vi.fn();
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId="group-only"
      onSelected={vi.fn()} onRemove={onRemove}
      groupSection={(batchSelection) => <SidebarGroups groups={batchGroups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(member.display_name);
    document.querySelector<HTMLElement>('.record-container')!.scrollTo = vi.fn();
    fireEvent.click(screen.getByText("批量"));
    const groupedRow = await screen.findByRole("checkbox", { name: member.display_name });
    expect(screen.getAllByText(pinned.display_name)).toHaveLength(1);
    expect(within(screen.getByRole("button", { name: group.name }).closest('.conversation-group') as HTMLElement).getByRole('checkbox', { name: member.display_name })).toBe(groupedRow);
    fireEvent.click(groupedRow);
    fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(newerConversation.display_name) }));
    expect(groupedRow).toBeChecked();
    fireEvent.click(screen.getByRole('button', { name: 'conversationOrganizer.showMore' }));
    const nextRow = await screen.findByRole('checkbox', { name: nextMember.display_name });
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(groupedRow).toBeChecked());
    expect(nextRow).toBeChecked();
    expect(screen.getAllByRole('checkbox').filter(el => (el as HTMLInputElement).checked)).toHaveLength(6);
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    const groupSelectAll = screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' });
    fireEvent.click(groupSelectAll);
    await waitFor(() => expect(groupedRow).toBeChecked());
    expect(nextRow).toBeChecked();
    expect(screen.getByRole('checkbox', { name: new RegExp(newerConversation.display_name) })).not.toBeChecked();
    fireEvent.click(groupSelectAll);
    await waitFor(() => expect(groupedRow).not.toBeChecked());
    expect(nextRow).not.toBeChecked();
    fireEvent.click(groupedRow);
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /common.delete/ }));
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'common.delete' }));
    await waitFor(() => expect(mocks.batchDelete).toHaveBeenCalledWith({ conversationBatchDeleteRequest: { conversation_ids: ['group-only'] } }));
    expect(onRemove).toHaveBeenCalledWith(expect.objectContaining({ conversation_id: 'group-only' }));
    fireEvent.click(await screen.findByRole('button', { name: '批量' }));
    expect(await screen.findByRole('checkbox', { name: member.display_name })).not.toBeChecked();
    fireEvent.click(screen.getByRole('checkbox', { name: member.display_name }));
    fireEvent.click(within(document.querySelector('.record-container') as HTMLElement).getByRole('button', { name: 'common.cancel' }));
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    expect(await screen.findByRole('checkbox', { name: member.display_name })).not.toBeChecked();
  });

  it.each(["export", "archive", "delete"])("selects every matching root across unloaded pages once for %s", async (action) => {
    sessionStorage.setItem(CHAT_CONVERSATION_MODE_KEY, "task");
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, '["lazymind","codex"]');
    const group = { id: "global-group", name: "折叠组", collapsed: true, is_task_conv: true } as ConversationGroup;
    const groups = [group];
    vi.mocked(listConversationGroups).mockResolvedValue(groups);
    const member = { ...olderConversation, conversation_id: "group-only", display_name: "组内首页", group_id: group.id, assistant: "codex", is_task_conv: true, membership_revision: 1 };
    const nextMember = { ...member, conversation_id: "group-next", display_name: "组内下一页" };
    const pinned = { ...member, conversation_id: "group-pinned", display_name: "组内置顶", pinned_at: newerConversation.update_time, is_pinned: true };
    const child = { ...olderConversation, conversation_id: "sidechat-child", parent_conversation_id: "newer", parent_display_name: newerConversation.display_name, relation_type: "sidechat" };
    vi.mocked(getConversationGroup).mockImplementation(async (_id, token) => ({
      group, conversations: token ? [nextMember] : [member, pinned], nextPageToken: token ? "" : "group-page-2",
    }));
    mocks.listConversations.mockImplementation(({ pageToken }) => Promise.resolve({ data: {
      conversations: pageToken ? [pinned, member, nextMember, child] : [{ ...newerConversation, assistant: "lazymind", is_task_conv: true }, pinned],
      next_page_token: pageToken ? "" : "history-page-2",
    } }));
    mocks.selectionSnapshot.mockResolvedValue({ data: { selection_complete: true, conversations: [newerConversation, pinned, member, nextMember, child, pinned] } });
    mocks.batchDelete.mockResolvedValue({ data: { deleted_ids: ["newer", "group-pinned", "group-only", "group-next"], deleted_count: 4 } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList
      compact hideSearch showBatchActions searchText=" report " currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()}
      groupSection={(batchSelection, _filters, assistants) => <SidebarGroups groups={groups} assistants={assistants} isTaskConv searchText="report" batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />}
    /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    expect(screen.queryByText(nextMember.display_name)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(document.querySelector(".record-selected-count")).toHaveTextContent("4"));
    expect(mocks.selectionSnapshot).toHaveBeenCalledWith(
      { keyword: "report" },
      { params: { is_task_conv: "true", assistants: "lazymind,codex", selection_snapshot: true } },
    );
    expect(mocks.listConversations.mock.calls.some(([query]) => query.pageToken === "history-page-2")).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: /common.actions/ }));
    const expectedIds = ["group-next", "group-only", "group-pinned", "newer"];
    if (action === "export") {
      fireEvent.click(await screen.findByRole("menuitem", { name: /chat.export/ }));
      await waitFor(() => expect(mocks.exportConversations).toHaveBeenCalledTimes(1));
      const request = mocks.exportConversations.mock.calls[0][0].exportConversationsRequest;
      expect([...request.conversation_ids].sort()).toEqual(expectedIds);
      expect(request.file_types).toEqual(["EXPORT_FILE_TYPE_XLSX"]);
    } else if (action === "archive") {
      fireEvent.click(await screen.findByRole("menuitem", { name: /chat.batchArchive/ }));
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByRole("radio");
      fireEvent.click(within(dialog).getByRole("button", { name: "归档" }));
      await waitFor(() => expect(mocks.archiveConversation).toHaveBeenCalledTimes(4));
      expect(mocks.archiveConversation.mock.calls.map(([id]) => id).sort()).toEqual(expectedIds);
    } else {
      fireEvent.click(await screen.findByRole("menuitem", { name: /common.delete/ }));
      fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "common.delete" }));
      await waitFor(() => expect(mocks.batchDelete).toHaveBeenCalledTimes(1));
      expect([...mocks.batchDelete.mock.calls[0][0].conversationBatchDeleteRequest.conversation_ids].sort()).toEqual(expectedIds);
    }
  });

  it("clears every matching member of a collapsed paginated group after global selection while preserving pinned conversations", async () => {
    const group = { id: "global-group", name: "折叠分页组", collapsed: true } as ConversationGroup;
    const groups = [group];
    const member = { ...olderConversation, conversation_id: "group-only", display_name: "组内首页", group_id: group.id, membership_revision: 1 };
    const nextMember = { ...member, conversation_id: "group-next", display_name: "未加载的组成员" };
    const pinned = { ...member, conversation_id: "group-pinned", display_name: "组内置顶", pinned_at: newerConversation.update_time, is_pinned: true };
    vi.mocked(getConversationGroup).mockClear().mockImplementation(async (_id, token) => ({
      group, conversations: token ? [nextMember] : [member, pinned], nextPageToken: token ? "" : "group-page-2",
    }));
    mocks.listConversations.mockImplementation(({ pageToken }) => Promise.resolve({ data: {
      conversations: pageToken ? [pinned, member, nextMember] : [newerConversation, pinned],
      next_page_token: pageToken ? "" : "history-page-2",
    } }));
    mocks.selectionSnapshot.mockImplementation(async (_query, { params }) => ({ data: { selection_complete: true,
      conversations: params.selection_group_id ? [pinned, member, nextMember] : [newerConversation, pinned, member, nextMember],
    } }));
    const groupSection = vi.fn((batchSelection: GroupBatchSelection | undefined) => <SidebarGroups
      groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()}
    />);
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList
      compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection}
    /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toBeUndefined();
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(document.querySelector(".record-selected-count")).toHaveTextContent("4"));
    expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toEqual({ [group.id]: [member.conversation_id, nextMember.conversation_id] });
    expect(screen.queryByText(nextMember.display_name)).not.toBeInTheDocument();
    const groupSelectAll = screen.getByRole("checkbox", { name: "conversationOrganizer.selectAllInGroup" });
    expect(groupSelectAll).toBeChecked();
    expect(groupSelectAll).not.toBePartiallyChecked();
    fireEvent.click(groupSelectAll);
    await waitFor(() => expect(document.querySelector(".record-selected-count")).toHaveTextContent("2"));
    expect(groupSelectAll).not.toBeChecked();
    expect(groupSelectAll).not.toBePartiallyChecked();
    expect(screen.getByRole("checkbox", { name: new RegExp(pinned.display_name) })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: new RegExp(newerConversation.display_name) })).toBeChecked();
    expect(vi.mocked(getConversationGroup).mock.calls.filter(([, token]) => token === "group-page-2")).toHaveLength(0);
    fireEvent.click(screen.getByRole("button", { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /chat.export/ }));
    await waitFor(() => expect(mocks.exportConversations).toHaveBeenCalledTimes(1));
    expect([...mocks.exportConversations.mock.calls[0][0].exportConversationsRequest.conversation_ids].sort()).toEqual(["group-pinned", "newer"]);
  });

  it.each(["keyword", "source", "mode"])("invalidates the complete group member map when changing %s", async (change) => {
    const member = { ...newerConversation, conversation_id: "old-group-member", group_id: "global-group" };
    const nextMember = { ...olderConversation, conversation_id: "new-group-member", group_id: "global-group" };
    mocks.listConversations.mockImplementation(({ keyword }, { params }) => {
      const changed = keyword === "second" || params.assistants === "codex" || params.is_task_conv === "true";
      return Promise.resolve({ data: { conversations: changed ? [olderConversation, nextMember] : [newerConversation, member], next_page_token: "" } });
    });
    const groupSection = vi.fn((_batchSelection: GroupBatchSelection | undefined) => null);
    const page = (searchText: string) => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList
      compact showBatchActions searchText={searchText} currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection}
    /></MemoryRouter></ConfigProvider>;
    const view = render(page("first"));
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toEqual({ "global-group": [member.conversation_id] }));
    if (change === "keyword") view.rerender(page("second"));
    else if (change === "source") {
      const { selectChatConversationSources } = await import("../../constants/chat");
      act(() => selectChatConversationSources(["codex"]));
    } else act(() => selectChatConversationFilter("task"));
    await screen.findByText(olderConversation.display_name);
    expect(groupSection.mock.lastCall?.[0]).toBeUndefined();
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toBeUndefined();
    expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual([]);
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toEqual({ "global-group": [nextMember.conversation_id] }));
    expect([...(groupSection.mock.lastCall?.[0]?.checkedIds ?? [])].sort()).toEqual(["new-group-member", "older"]);
  });

  it("preserves the previous selection when the global snapshot fails and allows retry", async () => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation], next_page_token: "next" } });
    mocks.selectionSnapshot.mockRejectedValueOnce(new Error("snapshot unavailable"));
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    fireEvent.click(screen.getByRole("checkbox", { name: new RegExp(newerConversation.display_name) }));
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(mocks.messageError).toHaveBeenCalled());
    expect(screen.getByRole("checkbox", { name: new RegExp(newerConversation.display_name) })).toBeChecked();
    expect(document.querySelector(".record-selected-count")).toHaveTextContent("1");
    mocks.selectionSnapshot.mockResolvedValueOnce({ data: { selection_complete: true, conversations: [newerConversation, olderConversation] } });
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(document.querySelector(".record-selected-count")).toHaveTextContent("2"));
  });

  it("clears selected conversations when the search keyword changes", async () => {
    mocks.listConversations.mockImplementation(({ keyword }) => Promise.resolve({ data: {
      conversations: keyword === "second" ? [olderConversation] : [newerConversation], next_page_token: "",
    } }));
    const page = (searchText: string) => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions searchText={searchText} currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>;
    const view = render(page("first"));
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    fireEvent.click(screen.getByRole("checkbox", { name: new RegExp(newerConversation.display_name) }));
    expect(document.querySelector(".record-selected-count")).toHaveTextContent("1");
    view.rerender(page("second"));
    await screen.findByText(olderConversation.display_name);
    if (screen.queryByRole("button", { name: "批量" })) fireEvent.click(screen.getByRole("button", { name: "批量" }));
    expect(document.querySelector(".record-selected-count")).toBeNull();
    expect(screen.getByRole("checkbox", { name: new RegExp(olderConversation.display_name) })).not.toBeChecked();
    fireEvent.click(screen.getByRole("button", { name: /common.actions/ }));
    expect(await screen.findByRole("menuitem", { name: /chat.export/ })).toHaveAttribute("aria-disabled", "true");
  });

  it.each(["keyword", "source", "mode", "cancel"])("ignores a late global-selection snapshot after changing %s", async (change) => {
    let resolvePage!: (value: { data: { conversations: typeof olderConversation[]; next_page_token: string } }) => void;
    mocks.selectionSnapshot.mockImplementation(() => new Promise(resolve => { resolvePage = resolve; }).then((response: any) => ({ data: { ...response.data, selection_complete: true } })));
    mocks.listConversations.mockImplementation(({ keyword }, { params }) => {
      const changed = keyword === "second" || params.assistants === "codex" || params.is_task_conv === "true";
      return Promise.resolve({ data: { conversations: changed ? [olderConversation] : [newerConversation], next_page_token: changed ? "" : "next" } });
    });
    const page = (searchText: string) => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions searchText={searchText} currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>;
    const view = render(page("first"));
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    await waitFor(() => expect(resolvePage).toBeTypeOf("function"));
    if (change === "keyword") view.rerender(page("second"));
    else if (change === "source") {
      const { selectChatConversationSources } = await import("../../constants/chat");
      act(() => selectChatConversationSources(["codex"]));
    } else if (change === "mode") act(() => selectChatConversationFilter("task"));
    else fireEvent.click(screen.getByRole("button", { name: "common.cancel" }));
    if (change !== "cancel") await screen.findByText(olderConversation.display_name);
    if (screen.queryByRole("button", { name: "批量" })) fireEvent.click(screen.getByRole("button", { name: "批量" }));
    await act(async () => { resolvePage({ data: { conversations: [{ ...olderConversation, conversation_id: "late-page", display_name: "过期全选结果" }], next_page_token: "" } }); });
    expect(document.querySelector(".record-selected-count")).toBeNull();
    expect(screen.queryByText("过期全选结果")).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: new RegExp(change === "cancel" ? newerConversation.display_name : olderConversation.display_name) })).not.toBeChecked();
  });

  it('invalidates a complete group map when a refresh removes a member', async () => {
    let removed = false;
    let groups = [{ id: 'review-g', name: 'Review group' }] as ConversationGroup[];
    const a = { ...newerConversation, conversation_id: 'review-a', display_name: 'Review A', group_id: 'review-g', membership_revision: 1 };
    const b = { ...olderConversation, conversation_id: 'review-b', display_name: 'Review B', group_id: 'review-g', membership_revision: 1 };
    mocks.listConversations.mockImplementation(async () => ({ data: { conversations: removed ? [b] : [a,b], next_page_token: '' } }));
    vi.mocked(getConversationGroup).mockImplementation(async () => ({ group: groups[0], conversations: removed ? [b] : [a,b], nextPageToken: '' }));
    const page = () => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList
      compact hideSearch showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()}
      groupSection={(batchSelection) => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />}
    /></MemoryRouter></ConfigProvider>;
    const view = render(page());
    await screen.findByText('Review A');
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' })).toBeEnabled());
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(screen.getByRole('checkbox', { name: /全选/ })).toBeChecked());
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    expect(document.querySelector('.record-selected-count')).toBeNull();
    removed = true;
    groups = groups.map(g => ({ ...g }));
    view.rerender(page());
    act(() => window.dispatchEvent(new Event('groups-changed')));
    await waitFor(() => expect(screen.queryByText('Review A')).not.toBeInTheDocument());
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' })).toBeEnabled());
    fireEvent.click(screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('1'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.export/ }));
    await waitFor(() => expect(mocks.exportConversations).toHaveBeenCalledTimes(1));
    expect(mocks.exportConversations.mock.calls[0][0].exportConversationsRequest.conversation_ids).toEqual(['review-b']);
  });

  it('permits an independent fork to be individually deselected after global selection', async () => {
    const fork = { ...olderConversation, fork_origin: { source_conversation_id: 'newer', source_title_snapshot: newerConversation.display_name } };
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation, fork], next_page_token: '' } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact hideSearch showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    expect(screen.queryByRole('button', { name: /展开1个子会话/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    const box = screen.getByRole('checkbox', { name: new RegExp(olderConversation.display_name) });
    expect(box).toBeEnabled();
    expect(box).toBeChecked();
    fireEvent.click(box);
    expect(document.querySelector('.record-selected-count')).toHaveTextContent('1');
  });

  it('selects all roots from one snapshot even when activity-sorted history pages overlap', async () => {
    const rows = Array.from({ length: 51 }, (_, i) => ({ ...newerConversation, conversation_id: `review-${i}`, display_name: `Review ${i}` }));
    mocks.listConversations.mockImplementation(async ({ pageToken }) => ({ data: {
      conversations: pageToken ? [rows[49]] : rows.slice(0, 50),
      total_size: 51, next_page_token: pageToken ? '' : '50',
    } }));
    mocks.selectionSnapshot.mockResolvedValue({ data: { conversations: rows, total_size: 51, selection_complete: true } });
    // History's offset page would duplicate a row after the last row becomes active.
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact hideSearch showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText('Review 0');
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-batch-select-row')).toHaveAttribute('aria-busy', 'false'));
    expect(screen.getByRole('checkbox', { name: /全选/ })).toBeChecked();
    expect(document.querySelector('.record-selected-count')).toHaveTextContent('51');
    expect(mocks.selectionSnapshot).toHaveBeenCalledTimes(1);
    expect(mocks.listConversations.mock.calls.some(([query]) => query.pageToken)).toBe(false);
  });


  it('navigates away from an unloaded active sidechat when its parent is archived by global selection', async () => {
    const rows = Array.from({ length: 50 }, (_, i) => ({ ...newerConversation, conversation_id: `recent-${i}`, display_name: `Recent ${i}` }));
    const parent = { ...olderConversation, conversation_id: 'hidden-parent', display_name: 'Hidden parent' };
    const child = { ...olderConversation, conversation_id: 'active-child', display_name: 'Active sidechat', parent_conversation_id: parent.conversation_id, parent_display_name: parent.display_name, relation_type: 'sidechat' };
    let archived = false;
    mocks.listConversations.mockImplementation(async ({ pageToken }) => ({ data: {
      conversations: archived ? [] : pageToken ? [parent, child] : rows,
      next_page_token: archived || pageToken ? '' : '50',
    } }));
    mocks.selectionSnapshot.mockImplementation(async () => ({ data: { selection_complete: true, conversations: archived ? [] : [...rows, parent] } }));
    mocks.archiveConversation.mockImplementation(async (id: string) => ({ conversation_id: id, archived_ids: id === parent.conversation_id ? [id, child.conversation_id] : [id] }));
    const onRemove = vi.fn();
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact hideSearch showBatchActions currentSessionId='active-child' onSelected={vi.fn()} onRemove={onRemove} /></MemoryRouter></ConfigProvider>);
    await screen.findByText('Recent 0');
    expect(screen.queryByText('Active sidechat')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('51'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('radio');
    archived = true;
    fireEvent.click(within(dialog).getByRole('button', { name: '归档' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(mocks.archiveConversation).toHaveBeenCalledWith('hidden-parent', null, true);
    expect(mocks.archiveConversation).not.toHaveBeenCalledWith('active-child', null, true);
    expect(onRemove).toHaveBeenCalledWith(expect.objectContaining({ conversation_id: 'active-child' }));
  });


  it.each([false, true])('revalidates off-page selections on group refresh even when loaded members are unchanged (selected: %s)', async selected => {
    let removed = false;
    let groups = [{ id: 'refresh-group', name: 'Refresh group' }] as ConversationGroup[];
    const member = { ...olderConversation, group_id: groups[0].id, membership_revision: 1 };
    const hidden = { ...member, conversation_id: 'off-page', display_name: 'Off-page member' };
    vi.mocked(getConversationGroup).mockImplementation(async () => ({ group: groups[0], conversations: [member], nextPageToken: '50' }));
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation], next_page_token: '' } });
    mocks.selectionSnapshot.mockImplementation(async (_query, { params }) => ({ data: { selection_complete: true,
      conversations: [...(params.selection_group_id ? [] : [newerConversation]), member, ...(removed ? [] : [hidden])],
    } }));
    const groupSection = vi.fn((batchSelection: GroupBatchSelection | undefined) => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />);
    const page = () => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection} /></MemoryRouter></ConfigProvider>;
    const view = render(page());
    await screen.findByText(member.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('3'));
    if (!selected) fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    removed = true;
    groups = groups.map(group => ({ ...group }));
    view.rerender(page()); // The periodic group refresh does not refresh the main list.
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' })).toBeEnabled());
    if (selected) {
      await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['newer', 'older']));
      expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toEqual({ 'refresh-group': ['older'] });
    } else {
      await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toBeUndefined());
      fireEvent.click(screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' }));
      await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['older']));
    }
    expect(screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' })).toBeChecked();
  });

  it.each(['manual', 'cancel', 'query', 'unmount'])('does not restore stale selections after refresh and %s', async action => {
    const groupSection = vi.fn((_batchSelection: GroupBatchSelection | undefined) => null);
    const page = (searchText: string) => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions searchText={searchText} currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection} /></MemoryRouter></ConfigProvider>;
    const view = render(page('first'));
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    let resolve!: (response: unknown) => void;
    mocks.selectionSnapshot.mockImplementation(() => new Promise(done => { resolve = done; }));
    act(() => window.dispatchEvent(new Event('groups-changed')));
    await waitFor(() => expect(resolve).toBeTypeOf('function'));
    if (action === 'manual') fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(olderConversation.display_name) }));
    else if (action === 'cancel') fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }));
    else if (action === 'query') view.rerender(page('second'));
    else view.unmount();
    await act(async () => { resolve({ data: { selection_complete: true, conversations: [newerConversation, olderConversation] } }); });
    if (action === 'manual') expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['older']);
    else if (action !== 'unmount') expect(groupSection.mock.lastCall?.[0]).toBeUndefined();
    else expect(screen.queryByText(newerConversation.display_name)).not.toBeInTheDocument();
  });

  it('retains choices but blocks actions after failed refresh validation and allows a complete retry', async () => {
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    mocks.selectionSnapshot.mockRejectedValueOnce(new Error('offline'));
    act(() => window.dispatchEvent(new Event('groups-changed')));
    await waitFor(() => expect(mocks.messageError).toHaveBeenCalled());
    expect(document.querySelector('.record-selected-count')).toHaveTextContent('2');
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    expect(await screen.findByRole('menuitem', { name: /chat.export/ })).toHaveAttribute('aria-disabled', 'true');
    mocks.selectionSnapshot.mockResolvedValueOnce({ data: { selection_complete: true, conversations: [olderConversation] } });
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('1'));
    expect(screen.getByRole('checkbox', { name: new RegExp(olderConversation.display_name) })).toBeChecked();
    expect(screen.getByRole('menuitem', { name: /chat.export/ })).not.toHaveAttribute('aria-disabled', 'true');
  });

  it('keeps the batch archive dialog and selected folder on an unchanged group refresh', async () => {
    let groups = [{ id: 'archive-group', name: 'Archive group' }] as ConversationGroup[];
    const member = { ...olderConversation, group_id: 'archive-group', membership_revision: 1 };
    vi.mocked(getConversationGroup).mockImplementation(async () => ({ group: groups[0], conversations: [member], nextPageToken: '' }));
    const page = () => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()}
      groupSection={batchSelection => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />} /></MemoryRouter></ConfigProvider>;
    mocks.listArchiveFolders.mockResolvedValue({ folders: [{ id: 'keep-folder', name: 'Keep folder', total_count: 0, dialog_count: 0, task_count: 0 }], unfiledTotalCount: 0 });
    const view = render(page());
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(await within(dialog).findByRole('radio', { name: /Keep folder/ }));
    await act(async () => { groups = groups.map(g => ({ ...g })); view.rerender(page()); });
    expect(screen.queryByRole('dialog')).toBeInTheDocument();
    expect(within(screen.getByRole('dialog')).getByRole('radio', { name: /Keep folder/ })).toBeChecked();
  });

  it('preserves an in-flight archive dialog on refresh and ignores its completion after the query changes', async () => {
    let groups = [{ id: 'archive-group', name: 'Archive group' }] as ConversationGroup[];
    const member = { ...olderConversation, group_id: 'archive-group', membership_revision: 1 };
    const replacement = { ...olderConversation, conversation_id: 'replacement', display_name: 'New query result' };
    vi.mocked(getConversationGroup).mockImplementation(async () => ({ group: groups[0], conversations: [member], nextPageToken: '' }));
    mocks.listConversations.mockImplementation(async ({ keyword }) => ({ data: { conversations: keyword === 'second' ? [replacement] : [newerConversation, olderConversation], next_page_token: '' } }));
    let resolveArchive!: (ids: string[]) => void;
    mocks.archiveConversation.mockImplementation((id: string) => id === 'newer' ? new Promise(resolve => { resolveArchive = resolve; }) : Promise.reject(new Error('archive failed')));
    const groupSection = vi.fn((batchSelection: GroupBatchSelection | undefined) => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />);
    const page = (searchText = '') => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions searchText={searchText} currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection} /></MemoryRouter></ConfigProvider>;
    const view = render(page());
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('radio');
    fireEvent.click(within(dialog).getByRole('button', { name: '归档' }));
    expect(resolveArchive).toBeTypeOf('function');
    await act(async () => { groups = groups.map(g => ({ ...g })); view.rerender(page()); });
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(within(screen.getByRole('dialog')).getByRole('button', { name: 'common.cancel' })).toBeDisabled();
    view.rerender(page('second'));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await screen.findByText(replacement.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(replacement.display_name) }));
    expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['replacement']);
    await act(async () => resolveArchive(['newer']));
    await waitFor(() => expect(mocks.archiveConversation).toHaveBeenCalledTimes(2));
    expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['replacement']);
    expect(screen.getByRole('checkbox', { name: new RegExp(replacement.display_name) })).toBeChecked();
  });

  it.each(['state', 'cancel'])('lets a fresh global snapshot supersede an older single-group snapshot (%s)', async check => {
    const group = { id: 'cache-g', name: 'Cache group', collapsed: true } as ConversationGroup;
    const groups = [group];
    const a = { ...newerConversation, conversation_id: 'cache-a', display_name: 'Cache A', group_id: group.id, membership_revision: 1 };
    const b = { ...olderConversation, conversation_id: 'cache-b', display_name: 'Cache B', group_id: group.id, membership_revision: 1 };
    vi.mocked(getConversationGroup).mockResolvedValue({ group, conversations: [a], nextPageToken: '50' });
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation], next_page_token: '' } });
    let archived = false;
    mocks.selectionSnapshot.mockImplementation(async (_query, { params }) => ({ data: { selection_complete: true, conversations: [...(params.selection_group_id ? [] : [newerConversation]), a, ...(archived ? [] : [b])] } }));
    const groupSection = vi.fn((batchSelection: GroupBatchSelection | undefined) => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />);
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    const local = screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' });
    await waitFor(() => expect(local).toBeEnabled());
    fireEvent.click(local);
    await waitFor(() => expect(local).toBeChecked());
    expect(document.querySelector('.record-selected-count')).toHaveTextContent('2');
    // B was archived elsewhere before the next periodic group refresh.
    archived = true;
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.matchingGroupMemberIds).toEqual({ 'cache-g': ['cache-a'] }));
    expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['newer', 'cache-a']);
    expect(screen.getByRole('checkbox', { name: /全选/ })).toBeChecked();
    if (check === 'state') {
      expect(local).toBeChecked();
      expect(local).not.toBePartiallyChecked();
    } else {
      fireEvent.click(local);
      await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['newer']));
      expect(document.querySelector('.record-batch-select-row')).toHaveAttribute('aria-busy', 'false');
    }
  });

  it.each(['group', 'global'])('honors the later global-select intent when the %s response arrives first', async firstResponse => {
    const group = { id: 'race-group', name: 'Race group' } as ConversationGroup;
    const groups = [group];
    const member = { ...olderConversation, group_id: group.id, membership_revision: 1 };
    vi.mocked(getConversationGroup).mockResolvedValue({ group, conversations: [member], nextPageToken: '' });
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation], next_page_token: '' } });
    let resolveGroup!: (response: unknown) => void;
    let resolveGlobal!: (response: unknown) => void;
    mocks.selectionSnapshot.mockImplementation((_query, { params }) => new Promise(resolve => {
      if (params.selection_group_id) resolveGroup = resolve;
      else resolveGlobal = resolve;
    }));
    const groupSection = vi.fn((batchSelection: GroupBatchSelection | undefined) => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />);
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()} groupSection={groupSection} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(member.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    const groupBox = screen.getByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' });
    await waitFor(() => expect(groupBox).toBeEnabled());
    fireEvent.click(groupBox);
    await waitFor(() => expect(resolveGroup).toBeTypeOf('function'));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(resolveGlobal).toBeTypeOf('function'));
    const finishGroup = () => resolveGroup({ data: { selection_complete: true, conversations: [member] } });
    const finishGlobal = () => resolveGlobal({ data: { selection_complete: true, conversations: [newerConversation, member] } });
    await act(async () => { (firstResponse === 'group' ? finishGroup : finishGlobal)(); });
    await act(async () => { (firstResponse === 'group' ? finishGlobal : finishGroup)(); });
    expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['newer', 'older']);
    expect(screen.getByRole('checkbox', { name: /全选/ })).toBeChecked();
  });

  it('closes an unsubmitted archive dialog when a refresh invalidates one of its targets', async () => {
    let groups = [{ id: 'archive-group', name: 'Archive group' }] as ConversationGroup[];
    const member = { ...olderConversation, group_id: 'archive-group', membership_revision: 1 };
    let removed = false;
    vi.mocked(getConversationGroup).mockImplementation(async () => ({ group: groups[0], conversations: removed ? [] : [member], nextPageToken: '' }));
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation], next_page_token: '' } });
    mocks.selectionSnapshot.mockImplementation(async () => ({ data: { selection_complete: true, conversations: removed ? [newerConversation] : [newerConversation, member] } }));
    const page = () => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()}
      groupSection={batchSelection => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />} /></MemoryRouter></ConfigProvider>;
    const view = render(page());
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    await within(await screen.findByRole('dialog')).findByRole('radio');
    await act(async () => { removed = true; groups = groups.map(g => ({ ...g })); view.rerender(page()); });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(mocks.archiveConversation).not.toHaveBeenCalled();
    expect(document.querySelector('.record-selected-count')).toHaveTextContent('1');
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    const currentDialog = await screen.findByRole('dialog');
    await within(currentDialog).findByRole('radio');
    fireEvent.click(within(currentDialog).getByRole('button', { name: '归档' }));
    await waitFor(() => expect(mocks.archiveConversation).toHaveBeenCalledWith('newer', null, true));
    expect(mocks.archiveConversation.mock.calls.map(([id]) => id)).toEqual(['newer']);
  });

  it('keeps archive submission disabled until a pending or failed selection validation succeeds', async () => {
    let groups = [{ id: 'archive-group', name: 'Archive group' }] as ConversationGroup[];
    const member = { ...olderConversation, group_id: 'archive-group', membership_revision: 1 };
    vi.mocked(getConversationGroup).mockImplementation(async () => ({ group: groups[0], conversations: [member], nextPageToken: '' }));
    const page = () => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()}
      groupSection={batchSelection => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />} /></MemoryRouter></ConfigProvider>;
    const view = render(page());
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('radio');
    const submit = within(dialog).getByRole('button', { name: '归档' });
    let rejectSnapshot!: (error: Error) => void;
    mocks.selectionSnapshot.mockImplementationOnce(() => new Promise((_, reject) => { rejectSnapshot = reject; }));
    await act(async () => { groups = groups.map(g => ({ ...g })); view.rerender(page()); });
    expect(rejectSnapshot).toBeTypeOf('function');
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(submit).toBeDisabled();
    fireEvent.click(submit);
    expect(mocks.archiveConversation).not.toHaveBeenCalled();
    await act(async () => rejectSnapshot(new Error('validation offline')));
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(submit).toBeDisabled();
    expect(document.querySelector('.record-selected-count')).toHaveTextContent('2');
    await act(async () => { groups = groups.map(g => ({ ...g })); view.rerender(page()); });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);
    await waitFor(() => expect(mocks.archiveConversation).toHaveBeenCalledTimes(2));
  });

  it('does not restore a failed archive target that became hidden while the batch was in flight', async () => {
    let refresh!: () => void;
    let resolveArchive!: (ids: string[]) => void;
    mocks.archiveConversation.mockImplementation((id: string) => id === 'newer'
      ? new Promise(resolve => { resolveArchive = resolve; })
      : Promise.reject(new Error('archive failed')));
    const groupSection = vi.fn((_batchSelection: GroupBatchSelection | undefined) => null);
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList compact showBatchActions currentSessionId='' onSelected={vi.fn()} onRemove={vi.fn()}
      ref={instance => { if (instance) refresh = instance.refresh; }} groupSection={groupSection} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    fireEvent.click(screen.getByRole('checkbox', { name: /全选/ }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /chat.batchArchive/ }));
    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('radio');
    fireEvent.click(within(dialog).getByRole('button', { name: '归档' }));
    expect(resolveArchive).toBeTypeOf('function');

    // B is hidden by the current source/visibility rules before A finishes.
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation], next_page_token: '' } });
    act(() => refresh());
    await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual(['newer']));
    expect(screen.getByRole('dialog')).toBeInTheDocument();

    // A succeeds and B fails; the failed ID must be checked against the current set.
    mocks.listConversations.mockResolvedValue({ data: { conversations: [], next_page_token: '' } });
    await act(async () => resolveArchive(['newer']));
    await waitFor(() => expect(mocks.archiveConversation).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await waitFor(() => expect(groupSection.mock.lastCall?.[0]?.checkedIds).toEqual([]));
    expect(document.querySelector('.record-selected-count')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /common.actions/ }));
    expect(await screen.findByRole('menuitem', { name: /chat.batchArchive/ })).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByRole('menuitem', { name: /chat.export/ })).toHaveAttribute('aria-disabled', 'true');
  });

  beforeAll(() => {
    Object.defineProperty(window, "matchMedia", {
      writable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  });

  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    Object.values(mocks).forEach((mock) => mock.mockReset());
    vi.mocked(executorIntegrationPolicies).mockResolvedValue({ ok: true, data: {} });
    vi.mocked(readAgentIntegrationStatus).mockReset().mockResolvedValue({
      agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "ready", enabled: false,
    });
    mocks.localizedError.mockReturnValue("请求失败");
    mocks.listConversations.mockResolvedValue({
      data: {
        conversations: [newerConversation, olderConversation],
        next_page_token: "",
      },
    });
    mocks.selectionSnapshot.mockImplementation(async (query, options) => {
      const response = await mocks.listConversations(query, options);
      return { ...response, data: { selection_complete: true, ...response.data } };
    });
    mocks.deleteConversation.mockResolvedValue({});
    mocks.exportConversations.mockResolvedValue({ data: { uris: [] } });
    vi.mocked(listConversationGroups).mockResolvedValue([]);
    mocks.listArchiveFolders.mockResolvedValue({ folders: [], unfiledTotalCount: 0 });
    mocks.archiveConversation.mockResolvedValue(undefined);
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: {} } });
    mocks.listChatExecutors.mockResolvedValue({
      data: { data: { executors: [] } },
    });
  });

  it.each([false, true])("preserves group dragging and the sorting handle with organizer lock=%s", async (locked) => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [{
      ...newerConversation, group_id: null, organizing_run_id: locked ? "run" : null,
    }], next_page_token: "" } });
    renderRecordList();
    const title = await screen.findByText(newerConversation.display_name);
    const row = title.closest(".ant-col")!;
    await waitFor(() => expect(screen.getByRole("button", { name: "chat.reorderConversation" }))
      .toHaveAttribute("aria-disabled", String(locked)));
    expect(row).toHaveAttribute("draggable", String(!locked));
    if (!locked) {
      const dataTransfer = { setData: vi.fn(), effectAllowed: "" };
      fireEvent.dragStart(row, { dataTransfer });
      expect(dataTransfer.setData).toHaveBeenCalledWith(CONVERSATION_DRAG, JSON.stringify({ id: "newer", groupId: null, isTaskConv: false }));
      expect(mocks.reorder).not.toHaveBeenCalled();
    }
  });

  it.each(['normal', 'task'])('moves a %s conversation into a group from its sorting handle', async (mode) => {
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, JSON.stringify([mode]));
    mocks.listConversations.mockResolvedValue({ data: { conversations: [{ ...newerConversation, is_task_conv: mode === 'task' }] } });
    const groups = [{ id: 'destination', name: '目标组', is_task_conv: mode === 'task' }] as any;
    vi.mocked(getConversationGroup).mockResolvedValue({ group: groups[0], conversations: [], nextPageToken: '' });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList currentSessionId="" onRemove={vi.fn()} compact showBatchActions onSelected={vi.fn()}
      groupSection={(batchSelection) => <SidebarGroups groups={groups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    await screen.findByRole("button", { name: '目标组' });
    const event = { active: { id: 'newer' }, over: { id: 'group:destination', data: { current: { kind: 'conversation-group', groupId: 'destination', isTaskConv: mode === 'task' } } } } as unknown as DragEndEvent;
    await act(async () => drag.end(event));
    expect(assignConversation).toHaveBeenCalledWith('destination', 'newer');
    expect(emitConversationGroupsChanged).toHaveBeenCalled();
    expect(mocks.reorder).not.toHaveBeenCalled();
    vi.mocked(assignConversation).mockClear();
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    await act(async () => drag.end(event));
    expect(assignConversation).not.toHaveBeenCalled();
  });

  it('removes drag handles in batch mode and restores them after cancelling', async () => {
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList currentSessionId="" onRemove={vi.fn()} compact showBatchActions onSelected={vi.fn()} /></MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    expect(screen.getAllByRole('button', { name: 'chat.reorderConversation' })).toHaveLength(2);
    fireEvent.click(screen.getByRole('button', { name: '批量' }));
    const row = screen.getByRole('checkbox', { name: new RegExp(newerConversation.display_name) });
    fireEvent.mouseEnter(row);
    expect(document.querySelector('.record-drag-handle')).toBeNull();
    expect(row.closest('.ant-col')).toHaveAttribute('draggable', 'false');
    fireEvent.click(row);
    expect(row).toBeChecked();
    fireEvent.click(within(document.querySelector('.record-container') as HTMLElement).getByRole('button', { name: 'common.cancel' }));
    expect(screen.getAllByRole('button', { name: 'chat.reorderConversation' })).toHaveLength(2);
    expect(screen.getByText(newerConversation.display_name).closest('.ant-col')).toHaveAttribute('draggable', 'true');
  });

  it.each(["normal", "task"])("saves manual order in %s mode and preserves it after activity and reload", async (mode: string) => {
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, JSON.stringify([mode]));
    const saved = {
      conversation_id: "older", is_pinned: false, pinned_at: null, history_order: 1,
      order_updates: [
        { conversation_id: "older", history_order: 1 },
        { conversation_id: "newer", history_order: 2 },
      ],
    };
    let resolveSave!: (value: { data: typeof saved }) => void;
    mocks.reorder.mockImplementation(() => new Promise((resolve) => { resolveSave = resolve; }));
    const view = renderRecordList();
    await screen.findByText("较早的会话");
    expect(mocks.listConversations).toHaveBeenCalledWith(expect.anything(), {
      params: { is_task_conv: String(mode === "task"), assistants: "lazymind" },
    });
    const event = { active: { id: "older" }, over: { id: "newer" } } as DragEndEvent;
    await act(async () => { void drag.end(event); void drag.end(event); });
    expect(mocks.reorder).toHaveBeenCalledTimes(1);
    expect(mocks.reorder).toHaveBeenCalledWith("older", "newer", "before");
    expect(document.querySelector(".record .title")?.textContent).toBe("较早的会话");
    mocks.listConversations.mockResolvedValue({ data: {
      conversations: [{ ...newerConversation, history_order: 2 }, { ...olderConversation, history_order: 1 }],
      next_page_token: "",
    } });
    await act(async () => resolveSave({ data: saved }));
    expect(document.querySelector(".record .title")?.textContent).toBe("较早的会话");
    expect(screen.getAllByText("最近")).toHaveLength(1);
    expect(screen.queryByText("今天", { exact: true })).not.toBeInTheDocument();
    expect(screen.getByText("较新的会话").closest(".record")).not.toHaveTextContent("今天");
    expect(document.querySelector(".record-time-period")).not.toBeInTheDocument();
    act(() => emitConversationActivity({ conversationId: "newer" }));
    expect(document.querySelector(".record .title")?.textContent).toBe("较早的会话");
    view.unmount();
    mocks.listConversations.mockResolvedValue({ data: {
      conversations: [{ ...newerConversation, history_order: 2 }, { ...olderConversation, history_order: 1 }],
      next_page_token: "",
    } });
    renderRecordList();
    await screen.findByText("较早的会话");
    expect(document.querySelector(".record .title")?.textContent).toBe("较早的会话");
  });

  it("keeps the existing order when saving a drag fails", async () => {
    mocks.reorder.mockRejectedValue(new Error("offline"));
    renderRecordList();
    await screen.findByText("较早的会话");
    await act(async () => drag.end({ active: { id: "older" }, over: { id: "newer" } } as DragEndEvent));
    expect(mocks.messageError).toHaveBeenCalledWith("顺序保存失败，请重试");
    expect(document.querySelector(".record .title")?.textContent).toBe("较新的会话");
  });

  it.each([true, false])("loads past two grouped task pages without scrolling (ungrouped result: %s)", async (hasRecent) => {
    sessionStorage.setItem(CHAT_CONVERSATION_MODE_KEY, "task");
    const grouped = Array.from({ length: 100 }, (_, i) => ({
      ...newerConversation, conversation_id: `grouped-${i}`, group_id: "collapsed", is_task_conv: true,
    }));
    mocks.listConversations.mockImplementation(async ({ pageToken }) => {
      const offset = Number(pageToken);
      return { data: {
        conversations: offset < 100 ? grouped.slice(offset, offset + 50)
          : [{ ...olderConversation, is_task_conv: true, group_id: hasRecent ? null : "collapsed" }],
        next_page_token: offset < 100 ? String(offset + 50) : hasRecent ? "101" : "",
      } };
    });
    const { container } = render(<MemoryRouter><RecordList compact hideHeader currentSessionId="" searchText=""
      onSelected={vi.fn()} onRemove={vi.fn()} groupSection={() => <div>折叠组</div>} /></MemoryRouter>);
    const sidebar = container.querySelector(".grouped-sidebar")!;
    Object.defineProperties(sidebar, {
      clientHeight: { value: 500 },
      scrollHeight: { get: () => sidebar.querySelector(".record-list .record") ? 540 : 500 },
    });
    await waitFor(() => expect(mocks.listConversations).toHaveBeenCalledTimes(3));
    expect(mocks.listConversations.mock.calls.map(([query, options]) => [query.pageToken, options.params.is_task_conv]))
      .toEqual([["", "true"], ["50", "true"], ["100", "true"]]);
    expect(screen.queryByText(newerConversation.display_name)).toBeNull();
    if (hasRecent) expect(await screen.findByText(olderConversation.display_name)).toBeInTheDocument();
    expect(sidebar.querySelector(".ant-spin")).toBeNull();
  });

  it("pauses automatic paging on failure and retries the same page on demand", async () => {
    mocks.listConversations
      .mockResolvedValueOnce({ data: { conversations: [{ ...newerConversation, group_id: "collapsed" }], next_page_token: "50" } })
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ data: { conversations: [olderConversation], next_page_token: "" } });
    const { container } = render(<MemoryRouter><RecordList compact hideHeader currentSessionId=""
      onSelected={vi.fn()} onRemove={vi.fn()} groupSection={() => <div>折叠组</div>} /></MemoryRouter>);
    Object.defineProperty(container.querySelector(".grouped-sidebar")!, "clientHeight", { value: 500 });
    const retry = await screen.findByRole("button", { name: "common.retry" });
    expect(mocks.listConversations).toHaveBeenCalledTimes(2);
    fireEvent.click(retry);
    expect(await screen.findByText(olderConversation.display_name)).toBeInTheDocument();
    expect(mocks.listConversations.mock.calls.map(([query]) => query.pageToken)).toEqual(["", "50", "50"]);
  });

  it("preserves the loaded pages, scroll position and keyboard focus after sorting", async () => {
    let rows = Array.from({ length: 60 }, (_, index) => ({
      ...newerConversation, conversation_id: `page-${index}`, display_name: `分页会话 ${index}`,
      history_order: index + 1,
    }));
    mocks.listConversations.mockImplementation(({ pageToken }: { pageToken: string }) => Promise.resolve({ data: {
      conversations: pageToken ? rows.slice(50) : rows.slice(0, 50),
      next_page_token: pageToken ? "" : "50",
    } }));
    mocks.reorder.mockImplementation(() => {
      rows = [rows[59], ...rows.slice(0, 59)].map((item, index) => ({ ...item, history_order: index + 1 }));
      return Promise.resolve({ data: { conversation_id: "page-59", history_order: 1,
        order_updates: rows.map(({ conversation_id, history_order }) => ({ conversation_id, history_order })) } });
    });
    renderRecordList();
    await screen.findByText("分页会话 49");
    const list = document.querySelector<HTMLElement>(".record-list")!;
    Object.defineProperties(list, {
      clientHeight: { value: 500, configurable: true },
      scrollHeight: { value: 1000, configurable: true },
      scrollTop: { value: 500, writable: true, configurable: true },
    });
    fireEvent.scroll(list);
    await screen.findByText("分页会话 59");
    document.querySelector<HTMLButtonElement>('[data-conversation-id="page-59"] .record-drag-handle')!.focus();
    await act(async () => drag.end({ active: { id: "page-59" }, over: { id: "page-0" } } as DragEndEvent));
    await waitFor(() => expect(mocks.listConversations).toHaveBeenCalledTimes(4));
    expect(list.querySelectorAll(".record .title")).toHaveLength(60);
    expect(list.querySelector(".record .title")?.textContent).toBe("分页会话 59");
    expect(list.scrollTop).toBe(500);
    expect(document.activeElement?.closest(".record-sortable")).toHaveAttribute("data-conversation-id", "page-59");
  });

  it("keeps status subscriptions stable when conversation activity only changes display order", async () => {
    const view = renderRecordList();
    await screen.findByText("较早的会话");
    const watchers = useConversationRunningStore.getState().watchers;
    const list = document.querySelector<HTMLElement>(".record-list")!;
    list.scrollTo = vi.fn();
    mocks.listConversations.mockResolvedValue({ data: { conversations: [
      { ...olderConversation, update_time: new Date().toISOString() }, newerConversation,
    ] } });
    act(() => emitConversationActivity({ conversationId: "older" }));
    await waitFor(() => expect(list.scrollTo).toHaveBeenCalled());
    expect(document.querySelector(".record .title")?.textContent).toBe("较早的会话");
    expect(useConversationRunningStore.getState().watchers).toBe(watchers);
    view.unmount();
    expect(Object.keys(useConversationRunningStore.getState().watchers)).toHaveLength(0);
  });

  it("reorders pinned conversations without moving ordinary history", async () => {
    const pin = { is_pinned: true, pinned_at: "2026-09-01T08:00:00Z" };
    mocks.listConversations.mockResolvedValue({ data: {
      conversations: [{ ...newerConversation, ...pin, history_order: 1 }, { ...olderConversation, ...pin, history_order: 2 },
        { conversation_id: "ordinary", display_name: "普通会话", search_config: {} }],
    } });
    mocks.reorder.mockImplementation(() => {
      mocks.listConversations.mockResolvedValue({ data: {
        conversations: [{ ...olderConversation, ...pin, history_order: 1 }, { ...newerConversation, ...pin, history_order: 2 },
          { conversation_id: "ordinary", display_name: "普通会话", search_config: {} }],
      } });
      return Promise.resolve({ data: {
        ...pin, conversation_id: "older", history_order: 1,
        order_updates: [{ conversation_id: "older", history_order: 1 }, { conversation_id: "newer", history_order: 2 }],
      } });
    });
    renderRecordList();
    await screen.findByText("较早的会话");
    await act(async () => drag.end({ active: { id: "older" }, over: { id: "ordinary" } } as DragEndEvent));
    expect(mocks.reorder).not.toHaveBeenCalled();
    await act(async () => drag.end({ active: { id: "older" }, over: { id: "newer" } } as DragEndEvent));
    const pinnedSection = screen.getByText("已置顶").closest(".record-group");
    expect(pinnedSection?.querySelector(".record .title")?.textContent).toBe("较早的会话");
    expect(within(pinnedSection as HTMLElement).queryByText("普通会话")).not.toBeInTheDocument();
  });

  it("defaults to LazyMind conversations while retaining non-task scope", async () => {
    renderRecordList();

    await screen.findByText("较早的会话");
    expect(mocks.listConversations).toHaveBeenCalledWith(
      expect.anything(),
      { params: { is_task_conv: "false", assistants: "lazymind" } },
    );
  });

  it("keeps MCP-only and empty executors out of a fresh source filter", async () => {
    vi.mocked(readAgentIntegrationStatus).mockResolvedValue({
      agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "enabled", enabled: true,
    });
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [
      { id: "deepseek-harness", available: true, connected: false }, { id: "codex", available: true, connected: false },
    ] } } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    const trigger = screen.getByRole("button", { name: "chat.filterConversationType" });
    fireEvent.click(trigger);
    await screen.findByRole("checkbox", { name: "chat.lazyMindConversation" });
    expect(screen.queryByRole("checkbox", { name: "DeepSeek Harness" })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "Codex" })).toBeNull();
  });

  it.each(["codex", "deepseek-harness"] as const)("drops a previously selected %s when execution is disabled despite historical records", async id => {
    const label = id === "codex" ? "Codex" : "DeepSeek Harness";
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, JSON.stringify([id]));
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [{ id, connected: true }] } } });
    vi.mocked(executorIntegrationPolicies).mockResolvedValue({ ok: true, data: { [id]: { provider: id, enabled: true } } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    const trigger = screen.getByRole("button", { name: "chat.filterConversationType" });
    fireEvent.click(trigger);
    expect(await screen.findByRole("checkbox", { name: label })).toBeChecked();
    fireEvent.click(trigger);
    vi.mocked(executorIntegrationPolicies).mockResolvedValue({ ok: true, data: { [id]: { provider: id, enabled: false } } });
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "chat.lazyMindConversation" })).toBeChecked());
    expect(screen.queryByRole("checkbox", { name: label })).toBeNull();
    await waitFor(() => expect(mocks.listConversations).toHaveBeenLastCalledWith(expect.anything(), {
      params: { is_task_conv: "false", assistants: "lazymind" },
    }));
  });

  it("publishes synced sources together after discovery finishes", async () => {
    let finishExecutors!: () => void;
    mocks.listChatExecutors.mockImplementationOnce(() => new Promise(resolve => {
      finishExecutors = () => resolve({ data: { data: { executors: [
        { id: "deepseek-harness", connected: true }, { id: "codex", connected: true },
      ] } } });
    }));
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    const trigger = screen.getByRole("button", { name: "chat.filterConversationType" });
    fireEvent.mouseEnter(trigger);
    fireEvent.click(trigger);
    const menu = within(await screen.findByRole("tooltip"));
    expect(menu.queryAllByRole("checkbox")).toHaveLength(0);
    expect(menu.getByRole("status")).toHaveTextContent("chat.loadingConversationSources");
    await act(async () => { finishExecutors(); });
    expect(menu.getAllByRole("checkbox").map(input => input.getAttribute("value")).sort()).toEqual(["codex", "deepseek-harness", "lazymind"]);
    expect(menu.getByRole("checkbox", { name: "chat.lazyMindConversation" })).toBeChecked();
    expect(menu.queryByRole("status")).toBeNull();
    expect(mocks.listChatExecutors).toHaveBeenCalledTimes(1);
  });

  it("removes an empty source from a mixed saved selection even when execution is enabled", async () => {
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, '["codex","deepseek-harness"]');
    vi.mocked(executorIntegrationPolicies).mockResolvedValue({ ok: true, data: {
      codex: { provider: "codex", enabled: true },
      "deepseek-harness": { provider: "deepseek-harness", enabled: true },
    } });
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [
      { id: "codex", connected: true }, { id: "deepseek-harness", connected: false },
    ] } } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    fireEvent.click(screen.getByRole("button", { name: "chat.filterConversationType" }));
    expect(await screen.findByRole("checkbox", { name: "Codex" })).toBeChecked();
    expect(screen.queryByRole("checkbox", { name: "DeepSeek Harness" })).toBeNull();
    expect(screen.getByRole("checkbox", { name: "chat.lazyMindConversation" })).not.toBeChecked();
  });

  it("ignores an old inspection after the source filter closes and reopens", async () => {
    let finishOldInspection!: () => void;
    mocks.listChatExecutors.mockImplementationOnce(() => new Promise(resolve => {
      finishOldInspection = () => resolve({ data: { data: { executors: [{ id: "deepseek-harness", connected: true }] } } });
    }));
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    const trigger = screen.getByRole("button", { name: "chat.filterConversationType" });
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.getByText("chat.loadingConversationSources")).toBeVisible());
    fireEvent.click(trigger);
    fireEvent.click(trigger);
    await screen.findByRole("checkbox", { name: "chat.lazyMindConversation" });
    await act(async () => { finishOldInspection(); });
    expect(screen.queryByRole("checkbox", { name: "DeepSeek Harness", exact: true })).toBeNull();
  });

  it("offers a synced DSH source and searches only selected sources", async () => {
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [{ id: "deepseek-harness", connected: true }] } } });
    const view = (searchText: string) => <MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" searchText={searchText} onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter>;
    const { rerender } = render(view(""));
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "chat.filterConversationType" }));
    const dsh = await screen.findByRole("checkbox", { name: "DeepSeek Harness", exact: true });
    expect(dsh).not.toBeChecked();
    fireEvent.click(dsh);
    fireEvent.click(screen.getByRole("checkbox", { name: "chat.lazyMindConversation" }));
    rerender(view("DSH QA"));
    await waitFor(() => expect(mocks.listConversations).toHaveBeenLastCalledWith(
      { keyword: "DSH QA", pageToken: "", pageSize: 50 },
      { params: { is_task_conv: "false", assistants: "deepseek-harness" } },
    ));
  });

  it("discovers a newly connected source when the filter reopens without changing the selection", async () => {
    mocks.listChatExecutors.mockRejectedValueOnce(new Error("offline"));
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    await screen.findByText(newerConversation.display_name);
    const trigger = screen.getByRole("button", { name: "chat.filterConversationType" });
    expect(trigger).toHaveAttribute("title", "chat.filterConversationType");
    fireEvent.click(trigger);
    expect(await screen.findByRole("checkbox", { name: "chat.lazyMindConversation" })).toBeChecked();
    expect(screen.queryByRole("checkbox", { name: "DeepSeek Harness", exact: true })).toBeNull();
    expect(trigger).not.toHaveAttribute("title");
    expect(screen.queryByRole("checkbox", { name: "Codex", exact: true })).toBeNull();
    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("title", "chat.filterConversationType");
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [
      { id: "codex", display_name: "Codex CLI", connected: true },
    ] } } });
    fireEvent.click(trigger);
    expect(await screen.findByRole("checkbox", { name: "Codex", exact: true })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "chat.lazyMindConversation" })).toBeChecked();
    expect(mocks.listConversations).toHaveBeenLastCalledWith(expect.anything(), {
      params: { is_task_conv: "false", assistants: "lazymind" },
    });
  });

  it("keeps task scope when restoring a provider-only filter", async () => {
    sessionStorage.setItem("chat_new_run_in_background", "1");
    sessionStorage.setItem(CHAT_CONVERSATION_FILTER_KEY, JSON.stringify(["agent:codex"]));
    renderRecordList();

    await screen.findByText("较早的会话");
    expect(mocks.listConversations).toHaveBeenLastCalledWith(
      expect.anything(),
      { params: { is_task_conv: "true", assistants: "codex" } },
    );
  });

  it.each(["normal", "task"])("filters sources within %s mode and preserves them across mode changes", async (mode) => {
    sessionStorage.setItem(CHAT_CONVERSATION_MODE_KEY, mode);
    const conversations = [false, true].flatMap((isTask) => ["lazymind", "codex", "workbuddy"].map((assistant) => ({
      ...newerConversation, conversation_id: `${isTask}-${assistant}`,
      display_name: `${isTask ? "任务" : "问答"}-${assistant}`, is_task_conv: isTask, assistant,
    })));
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [
      { id: "codex", display_name: "Codex CLI", kind: "external", connected: true },
      { id: "workbuddy", display_name: "WorkBuddy", kind: "external", connected: true },
    ] } } });
    mocks.listConversations.mockImplementation((_page, { params }) => Promise.resolve({ data: {
      conversations: conversations.filter((conversation) =>
        conversation.is_task_conv === (params.is_task_conv === "true")
        && (!params.assistants || params.assistants.split(",").includes(conversation.assistant))),
    } }));
    const view = render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>);
    const prefix = mode === "task" ? "任务" : "问答";
    await screen.findByText(`${prefix}-lazymind`);
    expect(screen.queryByText(`${prefix}-codex`)).not.toBeInTheDocument();
    expect(screen.queryByText(`${mode === "task" ? "问答" : "任务"}-codex`)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "chat.filterConversationType" }));
    expect(await screen.findByRole("checkbox", { name: "chat.lazyMindConversation" })).toBeChecked();
    expect(screen.queryByRole("checkbox", { name: "chat.taskConversation" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: "Codex", exact: true }));
    fireEvent.click(screen.getByRole("checkbox", { name: "chat.lazyMindConversation" }));
    await waitFor(() => {
      expect(screen.getByText(`${prefix}-codex`)).toBeInTheDocument();
      expect(screen.queryByText(`${prefix}-lazymind`)).not.toBeInTheDocument();
      expect(screen.queryByText(`${prefix}-workbuddy`)).not.toBeInTheDocument();
    });
    expect(mocks.listConversations).toHaveBeenLastCalledWith(expect.anything(), {
      params: { is_task_conv: String(mode === "task"), assistants: "codex" },
    });
    fireEvent.click(screen.getByRole("checkbox", { name: "WorkBuddy" }));
    await screen.findByText(`${prefix}-workbuddy`);
    act(() => selectChatConversationFilter(mode === "task" ? "normal" : "task"));
    const nextPrefix = mode === "task" ? "问答" : "任务";
    await screen.findByText(`${nextPrefix}-codex`);
    expect(screen.getByText(`${nextPrefix}-workbuddy`)).toBeInTheDocument();
    expect(screen.queryByText(`${prefix}-codex`)).not.toBeInTheDocument();
    sessionStorage.clear();
    view.unmount();
    renderRecordList();
    await screen.findByText(`${nextPrefix}-codex`);
    expect(screen.queryByText(`${nextPrefix}-lazymind`)).not.toBeInTheDocument();
  });

  it("refreshes activity through the current filter without inserting an unclassified row", async () => {
    sessionStorage.setItem(CHAT_CONVERSATION_MODE_KEY, "task");
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, '["codex"]');
    renderRecordList();
    await screen.findByText("较早的会话");
    mocks.listConversations.mockClear();
    act(() => emitConversationActivity({ conversationId: "unrelated", displayName: "不属于筛选范围" }));
    expect(screen.queryByText("不属于筛选范围")).not.toBeInTheDocument();
    await waitFor(() => expect(mocks.listConversations).toHaveBeenLastCalledWith(expect.anything(), {
      params: { is_task_conv: "true", assistants: "codex" },
    }));
  });

  it("keeps the source and task scope for search and subsequent pages", async () => {
    sessionStorage.setItem(CHAT_CONVERSATION_MODE_KEY, "task");
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, '["codex","workbuddy"]');
    mocks.listConversations.mockImplementation(({ pageToken }) => Promise.resolve({ data: {
      conversations: pageToken ? [olderConversation] : [newerConversation],
      next_page_token: pageToken ? "" : "50",
    } }));
    const page = (searchText: string) => <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact searchText={searchText} currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>;
    const view = render(page(""));
    await screen.findByText("较新的会话");
    view.rerender(page("搜索内容"));
    await waitFor(() => expect(mocks.listConversations).toHaveBeenLastCalledWith(
      { keyword: "搜索内容", pageToken: "", pageSize: 50 },
      { params: { is_task_conv: "true", assistants: "codex,workbuddy" } },
    ));
    const list = document.querySelector<HTMLElement>(".record-list")!;
    Object.defineProperties(list, {
      clientHeight: { value: 500, configurable: true },
      scrollHeight: { value: 1000, configurable: true },
      scrollTop: { value: 500, writable: true, configurable: true },
    });
    fireEvent.scroll(list);
    await screen.findByText("较早的会话");
    expect(mocks.listConversations).toHaveBeenLastCalledWith(
      { keyword: "搜索内容", pageToken: "50", pageSize: 50 },
      { params: { is_task_conv: "true", assistants: "codex,workbuddy" } },
    );
  });

  it.each([["codex", "Codex"], ["deepseek-harness", "DeepSeek Harness"]])("keeps synced %s history selectable while the execution host is offline", async (id, label) => {
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, JSON.stringify(["lazymind", id]));
    const conversation = { ...newerConversation, assistant: id };
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [
      { id, display_name: label, kind: "external", connected: true, host_online: false },
    ] } } });
    mocks.listConversations.mockImplementation((_page, { params }) => Promise.resolve({ data: {
      conversations: !params.assistants || params.assistants.includes(id) ? [conversation] : [],
    } }));
    const page = <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
      <RecordList compact showBatchActions currentSessionId="" onSelected={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter></ConfigProvider>;
    const view = render(page);
    await screen.findByText(newerConversation.display_name);
    fireEvent.click(screen.getByRole("button", { name: "chat.filterConversationType" }));
    const source = await screen.findByRole("checkbox", { name: label, exact: true });
    expect(source).toBeChecked();
    fireEvent.click(source);
    await waitFor(() => expect(screen.queryByText(newerConversation.display_name)).not.toBeInTheDocument());
    expect(screen.getByRole("checkbox", { name: label, exact: true })).not.toBeChecked();
    act(() => selectChatConversationFilter("task"));
    view.unmount();
    render(page);
    await screen.findByText("chat.noConversations");
    fireEvent.click(screen.getByRole("button", { name: "chat.filterConversationType" }));
    fireEvent.click(await screen.findByRole("checkbox", { name: label, exact: true }));
    await screen.findByText(newerConversation.display_name);
    expect(mocks.listConversations).toHaveBeenLastCalledWith(expect.anything(), {
      params: { is_task_conv: "true", assistants: `lazymind,${id}` },
    });
  });

  it("refreshes a visible DSH row after native deletion while the sidebar stays open", async () => {
    const interval = vi.spyOn(window, "setInterval");
    try {
      mocks.listConversations.mockResolvedValue({ data: { conversations: [
        { ...olderConversation, assistant: "deepseek-harness" }, newerConversation,
      ] } });
      renderRecordList();
      await screen.findByText(olderConversation.display_name);
      const tick = interval.mock.calls.find(([, delay]) => delay === 15_000)?.[0];
      expect(typeof tick).toBe("function");
      mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation] } });
      await act(async () => { if (typeof tick === "function") tick(); });
      expect(screen.queryByText(olderConversation.display_name)).not.toBeInTheDocument();
      expect(screen.getByText(newerConversation.display_name)).toBeInTheDocument();
    } finally {
      interval.mockRestore();
    }
  });

  it("removes a previously listed LazyMind row when a refresh reports its external binding", async () => {
    sessionStorage.setItem(CHAT_CONVERSATION_SOURCES_KEY, '["lazymind"]');
    renderRecordList();
    await screen.findByText("较早的会话");
    // The same conversation now has an external binding, so it is no longer
    // returned by the server's LazyMind-only query.
    mocks.listConversations.mockResolvedValue({ data: { conversations: [newerConversation] } });
    act(() => emitConversationActivity({ conversationId: "older" }));
    await waitFor(() => expect(screen.queryByText("较早的会话")).not.toBeInTheDocument());
    expect(mocks.listConversations).toHaveBeenLastCalledWith(expect.anything(), {
      params: { is_task_conv: "false", assistants: "lazymind" },
    });
  });

  it("pins and unpins a conversation without changing its activity date", async () => {
    mocks.setPinned.mockImplementation((_id: string, pinned: boolean) => {
      const data = { is_pinned: pinned, pinned_at: pinned ? "2026-08-30T10:00:00Z" : null };
      mocks.listConversations.mockResolvedValue({ data: {
        conversations: [newerConversation, { ...olderConversation, ...data }], next_page_token: "",
      } });
      return Promise.resolve({ data });
    });
    renderRecordList();

    await screen.findByText("较早的会话");
    const activityDate = screen
      .getByText("较早的会话")
      .closest(".record")
      ?.querySelector(".update-time")?.textContent;
    fireEvent.click(moreActionsFor("较早的会话"));
    fireEvent.click(await screen.findByText("置顶"));

    await waitFor(() => expect(mocks.setPinned).toHaveBeenCalledWith("older", true));
    const pinnedGroup = await screen.findByText("已置顶");
    const pinnedSection = pinnedGroup.closest(".record-group");
    expect(pinnedSection).not.toBeNull();
    expect(within(pinnedSection as HTMLElement).getByText("较早的会话")).toBeInTheDocument();
    expect(pinnedSection?.querySelector(".record-pin-icon")).toBeNull();
    expect(
      screen
        .getByText("较早的会话")
        .closest(".record")
        ?.querySelector(".update-time")?.textContent,
    ).toBe(activityDate);
    expect(mocks.messageSuccess).toHaveBeenCalledWith("会话已置顶");
    expect(mocks.messageError).not.toHaveBeenCalled();

    fireEvent.click(moreActionsFor("较早的会话"));
    fireEvent.click(await screen.findByText("取消置顶"));

    await waitFor(() => expect(mocks.setPinned).toHaveBeenLastCalledWith("older", false));
    await waitFor(() => expect(screen.queryByText("已置顶")).not.toBeInTheDocument());
    const recentSection = screen.getByText("最近").closest(".record-group");
    expect(recentSection?.querySelector(".title")?.textContent).toBe("较新的会话");
  });

  it.each([false, true])("rebuilds pagination after unpinning beyond the loaded window (refresh fails: %s)", async (failRefresh) => {
    const ordinary = Array.from({ length: 51 }, (_, index) => ({
      ...newerConversation, conversation_id: `a${index + 1}`, display_name: `会话 A${index + 1}`,
      update_time: new Date(Date.now() - (index + 1) * 60_000).toISOString(),
    }));
    const returning = { ...olderConversation, conversation_id: "p", display_name: "旧置顶会话",
      update_time: "2026-01-01T00:00:00Z", is_pinned: true, pinned_at: "2026-09-01T00:00:00Z" };
    let unpinned = false;
    let refreshAttempts = 0;
    let resolveOldPage!: (value: unknown) => void;
    mocks.listConversations.mockImplementation(({ pageToken }: { pageToken: string }) => {
      if (!pageToken) {
        if (unpinned && ++refreshAttempts === 1 && failRefresh) return Promise.reject(new Error("offline"));
        return Promise.resolve({ data: {
          conversations: unpinned ? ordinary.slice(0, 50) : [returning, ...ordinary.slice(0, 49)],
          next_page_token: "50",
        } });
      }
      if (!unpinned) return new Promise((resolve) => { resolveOldPage = resolve; });
      return Promise.resolve({ data: {
        conversations: [...ordinary.slice(50), { ...returning, is_pinned: false, pinned_at: null }],
        next_page_token: "",
      } });
    });
    mocks.setPinned.mockImplementation(() => {
      unpinned = true;
      return Promise.resolve({ data: { is_pinned: false, pinned_at: null } });
    });
    renderRecordList();
    await screen.findByText("旧置顶会话");
    const list = document.querySelector<HTMLElement>(".record-list")!;
    Object.defineProperties(list, {
      clientHeight: { value: 500, configurable: true },
      scrollHeight: { value: 1000, configurable: true },
      scrollTop: { value: 500, writable: true, configurable: true },
    });
    list.scrollTo = vi.fn();
    fireEvent.scroll(list);
    await waitFor(() => expect(mocks.listConversations).toHaveBeenCalledTimes(2));
    fireEvent.click(moreActionsFor("旧置顶会话"));
    fireEvent.click(await screen.findByText("取消置顶"));
    await waitFor(() => expect(mocks.setPinned).toHaveBeenCalledWith("p", false));
    if (failRefresh) {
      await waitFor(() => expect(mocks.messageError).toHaveBeenCalledWith("chat.fork.historyLoadFailed"));
      fireEvent.scroll(list);
    }
    await screen.findByText("会话 A50");
    expect(screen.queryByText("旧置顶会话")).not.toBeInTheDocument();
    expect(mocks.listConversations).toHaveBeenLastCalledWith(
      expect.objectContaining({ pageToken: "", pageSize: 50 }), expect.anything(),
    );
    // A page requested before unpinning must not append into the rebuilt window.
    await act(async () => resolveOldPage({ data: { conversations: ordinary.slice(49), next_page_token: "" } }));
    expect(screen.queryByText("会话 A51")).not.toBeInTheDocument();
    fireEvent.scroll(list);
    await screen.findByText("会话 A51");
    expect(mocks.listConversations).toHaveBeenLastCalledWith(
      expect.objectContaining({ pageToken: "50" }), expect.anything(),
    );
    const titles = [...list.querySelectorAll(".record .title")].map((node) => node.textContent);
    expect(titles).toEqual([...ordinary.map((item) => item.display_name), returning.display_name]);
  });

  it("keeps the current order and reports an error when pinning fails", async () => {
    mocks.setPinned.mockRejectedValueOnce(new Error("request failed"));
    renderRecordList();

    await screen.findByText("较早的会话");
    fireEvent.click(moreActionsFor("较早的会话"));
    fireEvent.click(await screen.findByText("置顶"));

    await waitFor(() =>
      expect(mocks.messageError).toHaveBeenCalledWith("请求失败"),
    );
    expect(screen.queryByText("已置顶")).not.toBeInTheDocument();
    const recentSection = screen.getByText("最近").closest(".record-group");
    expect(recentSection?.querySelector(".title")?.textContent).toBe("较新的会话");
  });

  it("loads children moved into the first page by reordering their parent", async () => {
    const child = { ...olderConversation, conversation_id: "child", display_name: "随父会话移动的子会话",
      parent_conversation_id: "older", parent_display_name: olderConversation.display_name, relation_type: "sidechat" };
    mocks.listConversations.mockResolvedValue({ data: {
      conversations: [newerConversation, olderConversation], next_page_token: "2",
    } });
    mocks.reorder.mockImplementation(() => {
      mocks.listConversations.mockResolvedValue({ data: {
        conversations: [{ ...olderConversation, history_order: 1 }, child], next_page_token: "2",
      } });
      return Promise.resolve({ data: {
        conversation_id: "older", history_order: 1, is_pinned: false,
        order_updates: [{ conversation_id: "older", history_order: 1 }, { conversation_id: "newer", history_order: 2 }],
      } });
    });
    renderRecordList();
    await screen.findByText("较早的会话");
    await act(async () => drag.end({ active: { id: "older" }, over: { id: "newer" } } as DragEndEvent));
    fireEvent.click(await screen.findByRole("button", { name: "展开1个子会话" }));
    expect(within(screen.getByRole("group", { name: "较早的会话的子会话" })).getByText(child.display_name)).toBeInTheDocument();
    expect(mocks.listConversations).toHaveBeenLastCalledWith(
      expect.objectContaining({ pageToken: "" }), expect.anything(),
    );
  });

  it("reopens a side chat below a legacy fork in the history tree", async () => {
    mocks.listConversations.mockResolvedValue({ data: { conversations: [
      newerConversation,
      { ...olderConversation, conversation_id: "fork", display_name: "Branch", parent_conversation_id: newerConversation.conversation_id, relation_type: "fork" },
      { ...olderConversation, conversation_id: "leaf", display_name: "Branch discussion", parent_conversation_id: "fork", relation_type: "sidechat" },
    ], next_page_token: "" } });
    renderRecordList("leaf");
    const title = await screen.findByText("Branch discussion");
    expect(title.closest(".record")).toHaveClass("selected");
    expect(within(screen.getByRole("group", { name: "Branch的子会话" })).getByText("Branch discussion")).toBe(title);
  });

  it("nests retained children under their parent and keeps them collapsed by default", async () => {
    mocks.listConversations.mockResolvedValue({
      data: {
        conversations: [
          {
            ...newerConversation,
            conversation_id: "parent",
            display_name: "主会话",
          },
          {
            ...olderConversation,
            conversation_id: "sidechat-child",
            display_name: "侧聊方案",
            parent_conversation_id: "parent",
            parent_display_name: "主会话",
            relation_type: "sidechat",
          },
          {
            ...olderConversation,
            conversation_id: "fork-child",
            display_name: "分支方案",
            parent_conversation_id: "parent",
            parent_display_name: "主会话",
            relation_type: "fork",
          },
        ],
        next_page_token: "",
      },
    });

    const onSelected = vi.fn();
    renderRecordList("", onSelected);

    const parentTitle = await screen.findByText("主会话");
    expect(screen.queryByText("侧聊方案")).not.toBeInTheDocument();
    expect(screen.queryByText("分支方案")).not.toBeInTheDocument();

    fireEvent.mouseOver(parentTitle);
    const mainRelation = await screen.findByText("主对话");
    const mainPreview = mainRelation.closest(".record-preview-card");
    expect(mainPreview).not.toBeNull();
    expect(within(mainPreview as HTMLElement).queryByText("今天")).not.toBeInTheDocument();
    fireEvent.mouseOut(parentTitle);

    fireEvent.click(
      screen.getByRole("button", { name: "展开2个子会话" }),
    );

    const childGroup = screen.getByRole("group", {
      name: "主会话的子会话",
    });
    expect(within(childGroup).getByText("侧聊方案")).toBeInTheDocument();
    expect(within(childGroup).getByText("分支方案")).toBeInTheDocument();
    expect(within(childGroup).queryByText("来源")).not.toBeInTheDocument();
    expect(within(childGroup).queryByText("分支来源")).not.toBeInTheDocument();

    const sideChatRecord = within(childGroup)
      .getByText("侧聊方案")
      .closest(".record");
    expect(sideChatRecord).toHaveAttribute("role", "button");
    expect(sideChatRecord).toHaveAttribute("tabindex", "0");
    fireEvent.keyDown(sideChatRecord as HTMLElement, { key: "Enter" });
    expect(onSelected).toHaveBeenCalledWith(
      expect.objectContaining({ conversation_id: "sidechat-child" }),
    );

    const sidechatTitle = within(childGroup).getByText("侧聊方案");
    fireEvent.mouseOver(sidechatTitle);
    expect(await screen.findByText("来源：主会话")).toBeInTheDocument();
    fireEvent.mouseOut(sidechatTitle);

    const forkTitle = within(childGroup).getByText("分支方案");
    fireEvent.mouseOver(forkTitle);
    expect(await screen.findByText("分支来源：主会话")).toBeInTheDocument();
    fireEvent.mouseOut(forkTitle);

    fireEvent.click(moreActionsFor("侧聊方案"));
    expect(await screen.findByText("common.delete")).toBeInTheDocument();
    expect(screen.queryByText("置顶")).not.toBeInTheDocument();
    expect(screen.queryByText("归档")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "收起子会话" }));
    expect(screen.queryByText("侧聊方案")).not.toBeInTheDocument();
  });

  it("does not allow a child conversation to be selected independently in batch mode", async () => {
    mocks.listConversations.mockResolvedValue({
      data: {
        conversations: [
          {
            ...newerConversation,
            conversation_id: "parent",
            display_name: "主会话",
          },
          {
            ...olderConversation,
            conversation_id: "sidechat-child",
            display_name: "侧聊方案",
            parent_conversation_id: "parent",
            parent_display_name: "主会话",
            relation_type: "sidechat",
          },
        ],
        next_page_token: "",
      },
    });

    render(
      <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
        <RecordList
          compact
          showBatchActions
          currentSessionId=""
          onSelected={vi.fn()}
          onRemove={vi.fn()}
        />
      </MemoryRouter></ConfigProvider>,
    );

    await screen.findByText("主会话");
    fireEvent.click(screen.getByRole("button", { name: "批量" }));
    fireEvent.click(screen.getByRole("button", { name: "展开1个子会话" }));

    const childCheckbox = within(
      screen.getByRole("group", { name: "主会话的子会话" }),
    ).getByRole("checkbox");
    expect(childCheckbox).toBeDisabled();

    fireEvent.click(screen.getByRole("checkbox", { name: /全选/ }));
    expect(childCheckbox).not.toBeChecked();
  });

  it("keeps a child nested when its parent is outside the loaded page", async () => {
    mocks.listConversations.mockResolvedValue({
      data: {
        conversations: [
          {
            ...newerConversation,
            conversation_id: "orphan-child",
            display_name: "可见的子会话",
            parent_conversation_id: "parent-not-loaded",
            parent_display_name: "未加载的主会话",
            relation_type: "sidechat",
          },
        ],
        next_page_token: "next-page",
      },
    });

    renderRecordList();

    expect(await screen.findByText("未加载的主会话")).toBeInTheDocument();
    expect(screen.queryByText("可见的子会话")).not.toBeInTheDocument();
    expect(screen.queryByText("来源")).not.toBeInTheDocument();
    expect(() => moreActionsFor("未加载的主会话")).toThrow();

    fireEvent.click(screen.getByRole("button", { name: "展开1个子会话" }));
    const childGroup = screen.getByRole("group", {
      name: "未加载的主会话的子会话",
    });
    expect(within(childGroup).getByText("可见的子会话")).toBeInTheDocument();
    expect(within(childGroup).queryByText("来源")).not.toBeInTheDocument();
    fireEvent.mouseOver(within(childGroup).getByText("可见的子会话"));
    expect(await screen.findByText("来源：未加载的主会话")).toBeInTheDocument();
  });

  it("expands an unloaded parent so a matching child remains visible in search", async () => {
    mocks.listConversations.mockResolvedValue({
      data: {
        conversations: [
          {
            ...newerConversation,
            conversation_id: "matched-child",
            display_name: "命中的子会话",
            parent_conversation_id: "parent-not-loaded",
            parent_display_name: "主会话",
            relation_type: "sidechat",
          },
        ],
        next_page_token: "",
      },
    });

    render(
      <ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
        <RecordList
          compact
          hideHeader
          searchText="命中"
          currentSessionId=""
          onSelected={vi.fn()}
          onRemove={vi.fn()}
        />
      </MemoryRouter></ConfigProvider>,
    );

    expect(await screen.findByText("命中的子会话")).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "主会话的子会话" })).toBeInTheDocument();
  });

  it('scopes group pagination and batch selection to the current source and clears old selections', async () => {
    const { selectChatConversationSources } = await import('../../constants/chat');
    const group = { id: 'mixed-source', name: 'Mixed sources' } as any;
    const batchGroups = [group];
    vi.mocked(getConversationGroup).mockImplementation(async (_id, token, _keyword, assistants) => ({
      group,
      conversations: [{ conversation_id: `${assistants}-${token || 'first'}`, display_name: `${assistants}-${token || 'first'}`, membership_revision: 1 }],
      nextPageToken: token ? '' : 'second',
    }));
    mocks.listConversations.mockResolvedValue({ data: { conversations: [] } });
    mocks.selectionSnapshot.mockImplementation(async (_query, { params }) => ({ data: { selection_complete: true,
      conversations: ['first', 'second'].map(page => ({ conversation_id: `${params.assistants}-${page}` })),
    } }));
    selectChatConversationSources(['codex']);
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><RecordList currentSessionId="" onRemove={vi.fn()} compact showBatchActions onSelected={vi.fn()}
      groupSection={(batchSelection, _filters, assistants) => <SidebarGroups key={assistants} assistants={assistants} groups={batchGroups} batchSelection={batchSelection} onEdit={vi.fn()} onRemove={vi.fn()} />} /></MemoryRouter></ConfigProvider>);
    await screen.findByText('codex-first');
    document.querySelector<HTMLElement>('.record-container')!.scrollTo = vi.fn();
    fireEvent.click(screen.getByText('批量'));
    fireEvent.click(await screen.findByRole('checkbox', { name: 'conversationOrganizer.selectAllInGroup' }));
    await waitFor(() => expect(document.querySelector('.record-selected-count')).toHaveTextContent('2'));
    fireEvent.click(screen.getByRole('button', { name: 'conversationOrganizer.showMore' }));
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'codex-second' })).toBeChecked());
    expect(getConversationGroup).toHaveBeenCalledWith('mixed-source', 'second', '', 'codex');
    act(() => selectChatConversationSources(['workbuddy']));
    await screen.findByText('workbuddy-first');
    fireEvent.click(screen.getByText('批量'));
    await screen.findByRole('checkbox', { name: 'workbuddy-first' });
    expect(screen.queryByText('codex-first')).not.toBeInTheDocument();
    expect(screen.getByRole('checkbox', { name: 'workbuddy-first' })).not.toBeChecked();
    expect(document.querySelector('.record-selected-count')).toBeNull();
  });
});
