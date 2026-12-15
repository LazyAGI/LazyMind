import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { forwardRef, useContext, useEffect, useImperativeHandle, useState, type ContextType } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import ChatLayout from "./index";
import { ArtifactPreviewContext } from "../../components/ArtifactPreview/context";
import { collectMessageDeliveries } from "../../components/ArtifactPreview/messageDeliveries";
import { TOPIC_EXPLAINER_PROFILE } from "../../constants/agentProfile";
import { TopicExplainerPreviewContext } from "../../components/MarkdownViewer/TopicExplainerPreviewContext";
import type { WorkflowUI } from '@/modules/chat/store/workflowPanel';
import { registerWorkflowEditFlush } from '@/modules/chat/utils/workflowEditFlush';
import { workflowUICacheKey } from '@/modules/chat/utils/workflowUIIdentity';
import { readChatConversationFilters, selectChatConversationSources } from "../../constants/chat";

vi.mock("@/modules/chat/components/ArtifactPreview", () => ({
  default: function MockArtifactPreview({ target }: { target: { content?: string } }) {
    const profile = useContext(TopicExplainerPreviewContext);
    return <div data-testid="artifact-preview" data-explainer-preview={Boolean(profile)} data-preview-content={target.content} />;
  },
}));

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise;
  });
  return { promise, resolve };
}

const mocks = vi.hoisted(() => ({
  getChatStatus: vi.fn(),
  getConversationDetail: vi.fn(),
  patchConversationSettings: vi.fn(),
  getConversationHistory: vi.fn(),
  listConversations: vi.fn(),
  replaceMessageList: vi.fn(),
  mergeHistoryPage: vi.fn(),
  openResumeSSE: vi.fn(),
  disconnectConversationStream: vi.fn(),
  createNewChat: vi.fn(),
  sendMessage: vi.fn(),
  setThinkingDepth: vi.fn(),
  messageError: vi.fn(),
  messageInfo: vi.fn(),
  clearPendingMessage: vi.fn(),
  sseConstructor: vi.fn(),
  pendingMessage: null as any,
  latestChatContainerProps: null as any,
  restoredIntent: null as Record<string, unknown> | null,
  latestSideChatPanelProps: null as any,
  sideChatMounted: vi.fn(),
  latestArtifactPanelProps: null as any,
  openArtifactPreview: undefined as NonNullable<ContextType<typeof ArtifactPreviewContext>>["open"] | undefined,
  locationSearch: "",
  artifactsByConversation: {} as Record<string, Array<{ artifact_id: string }>>,
  tasksByConversation: {} as Record<string, Array<{ task_id: string; agent_type?: string }>>,
  taskLoading: {} as Record<string, boolean>,
  workflowSessions: {} as Record<string, any>,
  workflowUIs: {} as Record<string, WorkflowUI>,
  fetchWorkflowUI: vi.fn(),
  syncSessionSearchConfig: vi.fn(),
  refreshConversationExecution: vi.fn(),
  subscribeConvEvents: vi.fn(),
  unsubscribeConvEvents: vi.fn(),
  taskCenterDisplayCount: vi.fn((tasks: unknown[]) => (Array.isArray(tasks) ? tasks.length : 0)),
  dismissedWorkflowSessions: {} as Record<string, Array<{ session_id: string; workflow_id: string }>>,
  forkBegin: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    i18n: { language: "zh-CN", resolvedLanguage: "zh-CN" },
    t: (key: string, params?: { parent?: string }) => {
      if (key === "chat.conversationSourceFrom") {
        return `来源：${params?.parent}`;
      }
      if (key === "chat.conversationForkedFrom") {
        return `分支来源：${params?.parent}`;
      }
      return key;
    },
  }),
}));

vi.mock("@/modules/chat/components/ForkConversation/ForkStatus", () => ({ default: () => null }));
vi.mock("@/modules/chat/components/ForkConversation/useForkConversation", () => ({
  useForkConversation: () => ({ begin: mocks.forkBegin, pending: false }),
}));

vi.mock("react-router-dom", () => ({
  useLocation: () => ({ key: "test", pathname: "/chat", search: mocks.locationSearch }),
  useNavigate: () => vi.fn(),
  Link: ({ to, children, ...props }: any) => (
    <a href={to} {...props}>
      {children}
    </a>
  ),
}));

vi.mock("antd", async () => ({
  Popover: (await vi.importActual<typeof import("antd/es/popover")>("antd/es/popover")).default,
  Alert: ({ message, action }: any) => <div role="alert">{message}{action}</div>,
  Badge: ({ children }: any) => <span>{children}</span>,
  Button: ({ children, loading, ...props }: any) => <button {...props} disabled={loading || props.disabled}>{children}</button>,
  Dropdown: ({ children, menu }: any) => (
    <div>
      {children}
      {menu?.items?.map((item: any) => item ? (
        <button
          key={item.key}
          type="button"
          data-testid={`conversation-menu-${item.key}`}
          onClick={() => menu.onClick?.({ key: item.key })}
        >
          {item.label}
        </button>
      ) : null)}
    </div>
  ),
  Space: ({ children, ...props }: any) => <div {...props}>{children}</div>,
  message: {
    error: mocks.messageError,
    info: mocks.messageInfo,
    warning: vi.fn(),
  },
}));

vi.mock("@ant-design/icons", () => ({
  MessageOutlined: () => null,
  MinusOutlined: () => null,
  CloseOutlined: () => null,
  UnorderedListOutlined: () => null,
  FileTextOutlined: () => null,
  MoreOutlined: () => null,
  DownOutlined: () => null,
  LeftOutlined: () => null,
  LoadingOutlined: () => null,
  RightOutlined: () => null,
  AppstoreOutlined: () => null,
}));

vi.mock("@/components/request", () => ({
  localizeErrorCode: (code: string) => code,
}));

vi.mock("@/components/auth", () => ({
  AgentAppsAuth: { getAuthHeaders: () => ({}), getUserInfo: () => ({ userId: "test-user" }) },
  AUTH_USER_CHANGE_EVENT: "lazymind:user-change",
}));

vi.mock("@/modules/chat/components/newChatContainer", () => ({
  default: forwardRef(function MockChatContainer(props: any, ref) {
    mocks.latestChatContainerProps = props;
    mocks.openArtifactPreview = useContext(ArtifactPreviewContext)?.open;
    useEffect(() => {
      props.onIntentChange?.(mocks.restoredIntent);
    }, [props.sessionId, props.onIntentChange]);
    useImperativeHandle(ref, () => ({
      getLatestMessageText: () => "最近一步已保存",
      replaceMessageList: mocks.replaceMessageList,
      mergeHistoryPage: mocks.mergeHistoryPage,
      openResumeSSE: mocks.openResumeSSE,
      disconnectConversationStream: mocks.disconnectConversationStream,
      createNewChat: mocks.createNewChat,
      sendMessage: mocks.sendMessage,
    }));
    const preview = useContext(TopicExplainerPreviewContext);
    return <div data-testid="chat-container" data-session-id={props.sessionId} data-explainer-preview={Boolean(preview)} />;
  }),
}));

vi.mock("@/modules/chat/components/SideChatPanel", () => ({
  default: (props: any) => {
    useEffect(() => { mocks.sideChatMounted(); }, []);
    const [draft, setDraft] = useState("");
    mocks.latestSideChatPanelProps = props;
    return props.open && props.visible !== false ? (
      <div>
        <div
          data-testid="side-chat-panel"
          data-visible={String(props.visible !== false)}
          data-parent-id={props.parentConversationId}
          data-selected-text={props.source?.selectedText || ""}
        />
        <input aria-label="Side chat draft" value={draft} onChange={event => setDraft(event.target.value)} />
        <button type="button" onClick={props.onClose}>Close side chat</button>
      </div>
    ) : null;
  },
}));

vi.mock("@/modules/chat/components/AssistantMessage", () => ({ ChatSourcePanel: () => <div>sources</div> }));

vi.mock("@/modules/chat/components/InitialCard", () => ({ default: () => null }));
vi.mock("@/modules/chat/components/TaskCenter", () => ({
  default: () => <div data-testid="task-center" />,
}));
vi.mock("@/modules/chat/components/ArtifactPanel", () => ({
  default: function MockArtifactPanel(props: { sessionId: string }) {
    mocks.latestArtifactPanelProps = props;
    return <div data-testid="artifact-panel" data-session-id={props.sessionId} />;
  },
}));
vi.mock("@/modules/chat/components/TaskCenter/taskTimeline", () => ({
  taskCenterDisplayCount: mocks.taskCenterDisplayCount,
}));
vi.mock("@/modules/chat/components/ImageUpload", () => ({
  allowedUploadTypes: [],
}));

vi.mock("@/modules/chat/utils/request", () => ({
  CHAT_RESUME_STREAM_URL: "/resume",
  CHAT_STREAM_URL: "/chat",
  ChatServiceApi: () => ({
    conversationServiceGetChatStatus: mocks.getChatStatus,
    conversationServiceGetConversationDetail: mocks.getConversationDetail,
    conversationServiceGetConversationHistory: mocks.getConversationHistory,
    conversationServiceListConversations: mocks.listConversations,
  }),
  ConversationSettingsApi: () => ({ patchConversationSettings: mocks.patchConversationSettings }),
  parseConversationRuntimeSettings: (conversation: any) => conversation.settings,
  resolveConversationThinkingDepth: (conversation: any) => conversation.thinking_depth,
}));

vi.mock("@/modules/chat/utils/message", () => ({
  buildChatMessageListFromHistory: (history: any[]) => history,
}));

vi.mock("@/modules/chat/utils/sse", () => ({
  Method: { POST: "POST" },
  SSE: mocks.sseConstructor,
}));

vi.mock("@/modules/chat/utils/environment", () => ({
  buildEnvironmentContext: () => ({}),
}));

vi.mock("@/utils/developerMode", () => ({
  DEVELOPER_ACTIVE_EVENT: "developer-active",
  isDeveloperModeActive: () => false,
}));

vi.mock("@/modules/chat/store/chatMessage", () => ({
  useChatMessageStore: () => ({
    pendingMessage: mocks.pendingMessage,
    clearPendingMessage: mocks.clearPendingMessage,
  }),
}));

vi.mock("@/modules/chat/store/chatThink", () => ({
  useChatThinkStore: {
    getState: () => ({ thinkingDepth: "medium", setThinkingDepth: mocks.setThinkingDepth }),
  },
}));

vi.mock("@/modules/chat/store/chatInput", () => ({
  useChatInputStore: {
    getState: () => ({
      getArtifactRefs: () => [],
      clearArtifactRefs: vi.fn(),
    }),
  },
}));

vi.mock("@/modules/chat/store/workflowPanel", () => {
  const state = {
    autoRunningByConversation: {},
    sessionByConversation: mocks.workflowSessions,
    dismissedSessionsByConversation: mocks.dismissedWorkflowSessions,
    workflowUIByWorkflow: mocks.workflowUIs,
    focusedTabByConversation: {},
    focusedSortOrderByConversation: {},
    fetchWorkflowUI: mocks.fetchWorkflowUI,
    syncSessionSearchConfig: mocks.syncSessionSearchConfig,
  };
  return {
    buildWorkflowSearchConfig: (config: unknown) => config,
    filterWorkflowTabs: (tabs: unknown[]) => tabs,
    draftStore: { flushAllDrafts: vi.fn() },
    useWorkflowStore: Object.assign(
      (selector: (value: typeof state) => unknown) => selector(state),
      { getState: () => state },
    ),
  };
});

vi.mock("@/modules/chat/store/taskCenter", () => {
  const state = {
    setViewMode: vi.fn(),
    tasksByConversation: mocks.tasksByConversation,
    artifactsByConversation: mocks.artifactsByConversation,
    _loadingTasks: mocks.taskLoading,
    _taskLoadErrors: {},
    refreshConversationExecution: mocks.refreshConversationExecution,
    subscribeConvEvents: mocks.subscribeConvEvents,
    unsubscribeConvEvents: mocks.unsubscribeConvEvents,
  };
  return {
    useTaskCenterStore: Object.assign((selector: (value: typeof state) => unknown) => selector(state), { getState: () => state }),
  };
});

describe("ChatLayout conversation loading", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
    window.localStorage.clear();
    vi.clearAllMocks();
    mocks.pendingMessage = null;
    mocks.latestChatContainerProps = null;
    mocks.restoredIntent = null;
    mocks.latestSideChatPanelProps = null;
    mocks.locationSearch = "";
    Object.keys(mocks.workflowUIs).forEach(key => { delete mocks.workflowUIs[key]; });
    Object.keys(mocks.artifactsByConversation).forEach((key) => {
      delete mocks.artifactsByConversation[key];
    });
    Object.keys(mocks.tasksByConversation).forEach((key) => {
      delete mocks.tasksByConversation[key];
    });
    Object.keys(mocks.taskLoading).forEach((key) => {
      delete mocks.taskLoading[key];
    });
    Object.keys(mocks.workflowSessions).forEach((key) => {
      delete mocks.workflowSessions[key];
    });
    Object.keys(mocks.dismissedWorkflowSessions).forEach((key) => {
      delete mocks.dismissedWorkflowSessions[key];
    });
    for (const id of ["source", "ordinary"]) {
      mocks.workflowSessions[id] = null;
      mocks.dismissedWorkflowSessions[id] = [];
      mocks.tasksByConversation[id] = [];
    }
    mocks.getChatStatus.mockResolvedValue({ data: { is_generating: false } });
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { conversation_id: "source", settings: {} } } });
    mocks.patchConversationSettings.mockReset().mockResolvedValue({ data: null });
    mocks.listConversations.mockResolvedValue({ data: { conversations: [] } });
    mocks.getConversationHistory.mockImplementation(({ name }: { name: string }) =>
      Promise.resolve({ data: { history: [{ conversation: name }] } }),
    );
  });

  it("offers an isolated composer or permission recheck when a saved library is unavailable", async () => {
    mocks.getConversationDetail.mockResolvedValueOnce({ data: { conversation: {
      conversation_id: "source", library_scope_unavailable: true, search_config: { dataset_list: [{ id: "remaining" }] },
    } } });
    const props = { setIsChatContent: vi.fn(), setChatConfigFn: vi.fn(), canChat: true };
    render(<ChatLayout {...props} conversationId="source" initchatConfig={{}} />);
    await waitFor(() => expect(mocks.latestChatContainerProps.disabledReason).toBe("chat.libraryUnavailable"));
    expect(mocks.latestChatContainerProps.canChat).toBe(false);
    render(mocks.latestChatContainerProps.disabledAction);
    fireEvent.click(screen.getByRole("button", { name: "chat.startWithoutLibrary" }));
    expect(props.setIsChatContent).toHaveBeenLastCalledWith(false);
    expect(props.setChatConfigFn).toHaveBeenLastCalledWith({ knowledgeBaseId: [] });
    expect(mocks.syncSessionSearchConfig).not.toHaveBeenCalled();
    mocks.getConversationDetail.mockRejectedValueOnce(new Error("offline"));
    fireEvent.click(screen.getByRole("button", { name: "chat.recheckLibrary" }));
    await screen.findByRole("alert");
    expect(mocks.latestChatContainerProps.canChat).toBe(false);
    expect(mocks.latestChatContainerProps.disabledReason).toBe("chat.libraryUnavailable");
    fireEvent.click(screen.getByRole("button", { name: "chat.fork.retryRead" }));
    await waitFor(() => expect(mocks.latestChatContainerProps.canChat).toBe(true));
    expect(mocks.latestChatContainerProps.disabledAction).toBeUndefined();
  });

  it.each([{}, { dataset_list: [] }])("keeps restored scope empty across chat switches with %j", async (search_config) => {
    const delayed = deferred<any>();
    mocks.getConversationDetail.mockResolvedValueOnce({ data: { conversation: {
      conversation_id: "source", search_config: { dataset_ids: ["infra"], dataset_list: [{ id: "old" }] },
    } } }).mockReturnValueOnce(delayed.promise);
    const props = { setIsChatContent: vi.fn(), setChatConfigFn: vi.fn(), canChat: true };
    const { rerender } = render(<ChatLayout {...props} conversationId="source" initchatConfig={{}} />);
    await waitFor(() => expect(mocks.latestChatContainerProps.chatConfig.knowledgeBaseId).toEqual(["infra"]));
    rerender(<ChatLayout {...props} conversationId="ordinary" initchatConfig={{ knowledgeBaseId: ["pinned"] }} />);
    expect(mocks.latestChatContainerProps.chatConfig.knowledgeBaseId).toEqual([]);
    await act(async () => delayed.resolve({ data: { conversation: { conversation_id: "ordinary", search_config } } }));
    expect(props.setChatConfigFn).toHaveBeenLastCalledWith(expect.objectContaining({ knowledgeBaseId: [] }));
    rerender(<ChatLayout {...props} conversationId="ordinary" initchatConfig={{ knowledgeBaseId: ["pinned"] }} />);
    expect(mocks.latestChatContainerProps.chatConfig.knowledgeBaseId).toEqual([]);
  });

  it("opens a stopped workflow without persisting its restored knowledge selection", async () => {
    mocks.workflowSessions.source = {
      session_id: "workflow-session", status: "waiting", phase: "interrupted",
      runtime_error_code: "WORKFLOW_STOPPED", steps: [], slots: [],
    };
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: {
      conversation_id: "source", search_config: { dataset_list: [{ id: "saved" }] },
    } } });
    const props = { conversationId: "source", setIsChatContent: vi.fn(), setChatConfigFn: vi.fn(), canChat: true };
    const { rerender } = render(<ChatLayout {...props} initchatConfig={{}} />);
    await waitFor(() => expect(mocks.latestChatContainerProps.chatConfig.knowledgeBaseId).toEqual(["saved"]));
    rerender(<ChatLayout {...props} initchatConfig={{ knowledgeBaseId: ["saved"] }} />);
    expect(mocks.syncSessionSearchConfig).not.toHaveBeenCalled();

    act(() => mocks.latestChatContainerProps.setChatConfig({ knowledgeBaseId: ["selected"] }));
    expect(mocks.syncSessionSearchConfig).toHaveBeenCalledOnce();
    expect(mocks.syncSessionSearchConfig).toHaveBeenCalledWith("source", "workflow-session", {
      knowledgeBaseId: ["selected"],
    });
  });

  it("does not reset a newly mounted chat before it receives a real id", () => {
    render(
      <ChatLayout
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    expect(mocks.createNewChat).not.toHaveBeenCalled();
    expect(mocks.disconnectConversationStream).not.toHaveBeenCalled();
  });

  it("starts workflow and history loading without waiting for generation status", async () => {
    const status = deferred<any>();
    mocks.getChatStatus.mockReturnValue(status.promise);
    const { unmount } = render(<ChatLayout conversationId="source" setIsChatContent={vi.fn()}
      initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    expect(mocks.subscribeConvEvents).toHaveBeenCalledWith('source');
    await waitFor(() => expect(mocks.refreshConversationExecution).toHaveBeenCalledWith('source'));
    expect(mocks.getConversationDetail).toHaveBeenCalledOnce();
    expect(mocks.getConversationHistory).toHaveBeenCalledOnce();
    expect(mocks.replaceMessageList).not.toHaveBeenCalled();
    await act(async () => { status.resolve({ data: { is_generating: true } }); });
    expect(mocks.replaceMessageList).toHaveBeenCalledWith('source', [{ conversation: 'source' }]);
    expect(mocks.openResumeSSE).toHaveBeenCalledWith('source');
    unmount();
    expect(mocks.unsubscribeConvEvents).toHaveBeenCalledWith('source');
  });

  it.each(["codex", "workbuddy"])("aligns a directly opened %s task with the sidebar mode and source", async (assistant) => {
    selectChatConversationSources(["lazymind"]);
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: {
      conversation_id: "external-task", is_task_conv: true, assistant,
      search_config: {}, settings: {},
    } } });
    render(<ChatLayout conversationId="external-task" setIsChatContent={vi.fn()}
      initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    await waitFor(() => expect(readChatConversationFilters()).toEqual({
      filter: "task", sources: ["lazymind", assistant],
    }));
    expect(mocks.latestChatContainerProps.runInBackground).toBe(true);
  });

  it("merges only the arriving history page after locating the latest reply", async () => {
    const initial = { id: "h2", seq: 2, query: "initial question", result: "initial answer" };
    const older = { id: "h1", seq: 1, query: "older question", result: "older answer" };
    const page = deferred<any>();
    mocks.locationSearch = "?anchor_history_id=h2";
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { conversation_id: "source", thinking_depth: "medium", settings: {} } } });
    mocks.getConversationHistory.mockImplementation(({ anchorPageToken }: { anchorPageToken?: string }) => anchorPageToken
      ? page.promise
      : Promise.resolve({ data: { history: [initial], older_page_token: "older-token", newer_page_token: "" } }));
    render(<ChatLayout conversationId="source" setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);

    fireEvent.click(await screen.findByRole("button", { name: "chat.fork.older" }));
    expect(mocks.latestChatContainerProps.canChat).toBe(true);
    expect(mocks.getConversationHistory).toHaveBeenLastCalledWith({ name: "source", anchorPageToken: "older-token" }, { signal: expect.any(AbortSignal) });
    await act(async () => {
      page.resolve({ data: { history: [older], older_page_token: "", newer_page_token: "newer-token" } });
    });

    expect(mocks.mergeHistoryPage).toHaveBeenCalledWith("source", [older]);
    expect(mocks.replaceMessageList).toHaveBeenCalledTimes(1);
    expect(mocks.replaceMessageList).toHaveBeenCalledWith("source", [initial], true);
    expect(mocks.latestChatContainerProps.canChat).toBe(true);
  });

  it("loads an older explainer page with page_token and keeps its publication previewable", async () => {
    const lesson = ["~~~html", '<html data-lazymind-topic-explainer><title>Earlier lesson</title><body>Lesson</body></html>', "~~~"].join("\n");
    const older = { id: "h1", seq: 1, query: "older question", result: lesson };
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { conversation_id: "source", agent_profile: "topic_explainer" } } });
    let attempts = 0;
    mocks.getConversationHistory.mockImplementation(async ({ pageToken }) => {
      if (!pageToken) return { data: {
        history: [{ id: "h21", seq: 21, query: "latest", result: "latest answer" }],
        next_page_token: "offset-20",
      } };
      if (++attempts === 1) throw new Error("temporary history failure");
      return { data: { history: [older], next_page_token: "" } };
    });
    mocks.mergeHistoryPage.mockImplementationOnce((id, page) => {
      const row = page[0];
      const message = { role: "Assistant", history_id: row.id, run_status: "completed", delta: row.result };
      mocks.latestChatContainerProps.onMessageListChange(id, [message, message]);
    });
    render(<ChatLayout conversationId="source" setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    const loadOlder = await screen.findByRole("button", { name: "chat.fork.older" });
    fireEvent.click(loadOlder);
    await waitFor(() => expect(mocks.messageError).toHaveBeenCalledWith("chat.fork.historyLoadFailed"));
    expect(mocks.mergeHistoryPage).not.toHaveBeenCalled();
    fireEvent.click(loadOlder);
    await waitFor(() => expect(mocks.mergeHistoryPage).toHaveBeenCalledWith("source", [older]));
    expect(mocks.getConversationHistory).toHaveBeenLastCalledWith({ name: "source", pageToken: "offset-20" }, { signal: expect.any(AbortSignal) });
    const reply = { role: "Assistant", history_id: older.id, run_status: "completed" as const, delta: lesson };
    const [publication] = collectMessageDeliveries("source", [reply], TOPIC_EXPLAINER_PROFILE);
    expect(publication.target.filename).toBe("Earlier-lesson.html");
    act(() => mocks.openArtifactPreview?.(publication.target));
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-explainer-preview", "true");
    expect(screen.queryByRole("button", { name: "chat.fork.older" })).not.toBeInTheDocument();
  });

  it("cancels load of an older ordinary page when the conversation changes", async () => {
    const older = deferred<any>();
    mocks.getConversationDetail.mockImplementation(async ({ conversation }) => ({
      data: { conversation: { conversation_id: conversation } },
    }));
    mocks.getConversationHistory.mockImplementation(({ name, pageToken }) => pageToken
      ? older.promise
      : Promise.resolve({ data: { history: [], next_page_token: name === "source" ? "offset-20" : "" } }));
    const props = { setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const view = render(<ChatLayout {...props} conversationId="source" />);
    fireEvent.click(await screen.findByRole("button", { name: "chat.fork.older" }));
    const request = mocks.getConversationHistory.mock.calls.at(-1)!;
    const signal = request[1].signal as AbortSignal;
    expect(signal.aborted).toBe(false);
    view.rerender(<ChatLayout {...props} conversationId="another" />);
    await waitFor(() => expect(screen.getByTestId("chat-container")).toHaveAttribute("data-session-id", "another"));
    expect(signal.aborted).toBe(true);
    await act(async () => older.resolve({ data: { history: [{ id: "old" }], next_page_token: "another-page" } }));
    expect(mocks.mergeHistoryPage).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "chat.fork.older" })).not.toBeInTheDocument();
  });

  it("loads settings and Fork capability with one detail request for a new conversation", async () => {
    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: "new-conversation",
          thinking_depth: "high",
          settings: { chat_executor: "lazymind" },
          fork_capability: { supported: true },
        },
      },
    });
    render(
      <ChatLayout
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await act(async () => {
      mocks.latestChatContainerProps.onConversationIdChange("new-conversation");
    });

    expect(mocks.getConversationDetail).toHaveBeenCalledTimes(1);
    expect(mocks.getConversationDetail).toHaveBeenCalledWith({
      conversation: "new-conversation",
    });
    expect(mocks.latestChatContainerProps.onFork).toEqual(expect.any(Function));
    expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("high");
  });

  it("ignores late Fork capability from the previous conversation detail request", async () => {
    const previousDetail = deferred<any>();
    mocks.getConversationDetail.mockImplementation(
      ({ conversation }: { conversation: string }) => conversation === "previous-conversation"
        ? previousDetail.promise
        : Promise.resolve({
          data: {
            conversation: {
              conversation_id: conversation,
              thinking_depth: "medium",
              settings: { chat_executor: "lazymind" },
              fork_capability: { supported: false },
            },
          },
        }),
    );
    render(
      <ChatLayout
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    act(() => {
      mocks.latestChatContainerProps.onConversationIdChange("previous-conversation");
    });
    await act(async () => {
      mocks.latestChatContainerProps.onConversationIdChange("current-conversation");
    });
    expect(mocks.latestChatContainerProps.onFork).toBeUndefined();

    await act(async () => {
      previousDetail.resolve({
        data: {
          conversation: {
            conversation_id: "previous-conversation",
            thinking_depth: "high",
            settings: { chat_executor: "lazymind" },
            fork_capability: { supported: true },
          },
        },
      });
    });

    expect(mocks.latestChatContainerProps.onFork).toBeUndefined();
    expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("medium");
  });

  it.each([
    { session_id: "workflow", kind: "resume", expected_state_version: 4 },
    { session_id: "workflow", kind: "approve", step_id: "review", expected_state_version: 5 },
    { session_id: "workflow", kind: "approve", step_id: "review", expected_state_version: 5, preference_scope: "step" },
  ])("includes the explicit workflow decision in the actual Chat request: %j", async (control) => {
    render(<ChatLayout setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE([], "chat_action_next", {}, { workflow_control: control });
    });
    expect(JSON.parse(mocks.sseConstructor.mock.calls[0][1].payload).workflow_control).toEqual(control);
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE([], "chat_action_next", {}, {});
    });
    expect(JSON.parse(mocks.sseConstructor.mock.calls[1][1].payload)).not.toHaveProperty("workflow_control");
  });

  it.each(["waiting", "completed"])("saves a pending PPT background edit before continuing a %s workflow", async (status) => {
    mocks.workflowSessions.source = {
      session_id: "ppt-run", workflow_id: "ppt-workflow", status, steps: [], slots: [],
    };
    const pendingSave = deferred<boolean>();
    const flush = vi.fn(() => pendingSave.promise);
    const unregister = registerWorkflowEditFlush("ppt-run", flush);
    try {
      render(<ChatLayout conversationId="source" setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
      await waitFor(() => expect(mocks.replaceMessageList).toHaveBeenCalledWith("source", expect.any(Array)));
      const input = [{ input_type: "text", text: "继续" }];
      const opening = mocks.latestChatContainerProps.onOpenSSE(input, "CHAT_ACTION_NEXT", {}, {});
      await waitFor(() => expect(flush).toHaveBeenCalledOnce());
      expect(mocks.sseConstructor).not.toHaveBeenCalled();
      await act(async () => {
        pendingSave.resolve(true);
        await opening;
      });
      expect(JSON.parse(mocks.sseConstructor.mock.calls[0][1].payload)).toMatchObject({ input });
    } finally {
      unregister();
    }
  });

  it("sends the visible rewind label separately from the runtime command", async () => {
    render(<ChatLayout setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    const input = [{ input_type: "text", text: "请重新执行步骤 step_4ee50e" }];
    const extras = {
      display_query: "请重新执行步骤 整理验收清单",
      workflow_control: { session_id: "workflow", kind: "rewind", step_id: "step_4ee50e", expected_state_version: 4 },
    };
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE(input, "chat_action_next", {}, extras);
    });
    expect(JSON.parse(mocks.sseConstructor.mock.calls[0][1].payload)).toMatchObject({ input, ...extras });
  });

  it("sends the topic explainer profile during creation and omits it after the ID is acknowledged", async () => {
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { agent_profile: "topic_explainer" } } });
    render(<ChatLayout launchAgentProfile="topic_explainer" setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    expect(screen.getByText("chat.topicExplainer.title")).toBeVisible();
    expect(screen.getByTestId("chat-container")).toHaveAttribute("data-explainer-preview", "true");
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE([], "chat_action_next", {}, {});
    });
    const firstPayload = JSON.parse(mocks.sseConstructor.mock.calls[0][1].payload);
    expect(firstPayload.agent_profile).toBe("topic_explainer");
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE([], "CHAT_ACTION_NEXT", {}, {});
    });
    expect(JSON.parse(mocks.sseConstructor.mock.calls[1][1].payload)).toMatchObject({
      conversation_id: firstPayload.conversation_id,
      agent_profile: "topic_explainer",
    });
    await act(async () => {
      mocks.latestChatContainerProps.onConversationIdChange(firstPayload.conversation_id);
    });
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE([], "CHAT_ACTION_REGENERATION", {}, {});
    });
    expect(JSON.parse(mocks.sseConstructor.mock.calls[2][1].payload)).not.toHaveProperty("agent_profile");
  });

  it("restores the profile from saved detail and disables its preview when switching to ordinary history", async () => {
    mocks.getConversationDetail.mockImplementation(async ({ conversation }) => ({
      data: { conversation: { conversation_id: conversation, agent_profile: conversation === "explainer" ? "knowledge_explainer" : undefined } },
    }));
    const props = { setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const view = render(<ChatLayout {...props} conversationId="explainer" />);
    expect(await screen.findByText("chat.topicExplainer.title")).toBeVisible();
    expect(mocks.latestChatContainerProps.onOpenSideChat).toBeUndefined();
    expect(screen.queryByTestId("conversation-menu-sidechat")).not.toBeInTheDocument();
    expect(screen.getByTestId("chat-container")).toHaveAttribute("data-explainer-preview", "true");
    view.rerender(<ChatLayout {...props} conversationId="ordinary" />);
    await waitFor(() => expect(screen.getByTestId("chat-container")).toHaveAttribute("data-session-id", "ordinary"));
    expect(screen.queryByText("chat.topicExplainer.title")).not.toBeInTheDocument();
    expect(screen.getByTestId("chat-container")).toHaveAttribute("data-explainer-preview", "false");
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE([], "chat_action_next", {}, {});
    });
    expect(JSON.parse(mocks.sseConstructor.mock.calls[0][1].payload)).not.toHaveProperty("agent_profile");
  });

  it("sends an initial model selection only for the first new-conversation request", async () => {
    const initialModelSelection = { mode: "fixed", model_id: "model-1" };
    mocks.pendingMessage = {
      text: "hello",
      initial_model_selection: initialModelSelection,
    };

    const { unmount } = render(
      <ChatLayout
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.sendMessage).toHaveBeenCalledWith(mocks.pendingMessage);
    });

    const prepareFirstConversationId = vi.fn();
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE(
        [],
        "chat_action_next",
        {},
        { __prepareClientConversationId: prepareFirstConversationId },
      );
    });
    const firstCall = mocks.sseConstructor.mock.calls[0];
    const firstPayload = JSON.parse(firstCall[1].payload);
    expect(firstPayload.conversation_id).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i,
    );
    expect(prepareFirstConversationId).toHaveBeenCalledWith(
      firstPayload.conversation_id,
    );
    expect(firstPayload.initial_model_selection).toEqual(initialModelSelection);

    const prepareRetryConversationId = vi.fn();
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE(
        [],
        "chat_action_next",
        {},
        { __prepareClientConversationId: prepareRetryConversationId },
      );
    });
    const secondCall = mocks.sseConstructor.mock.calls[1];
    const secondPayload = JSON.parse(secondCall[1].payload);
    expect(secondPayload.conversation_id).toBe(firstPayload.conversation_id);
    expect(prepareRetryConversationId).toHaveBeenCalledWith(
      firstPayload.conversation_id,
    );
    expect(secondPayload).not.toHaveProperty("initial_model_selection");
    expect(secondPayload).not.toHaveProperty("basic_chat_only");
    mocks.latestChatContainerProps.onOpenResumeSSE(
      firstPayload.conversation_id, {}, { historyId: "history-1", afterSequence: 2 },
    );
    const resumeCall = mocks.sseConstructor.mock.calls[2];
    expect(JSON.parse(resumeCall[1].payload)).toEqual({
      conversation_id: firstPayload.conversation_id,
      history_id: "history-1",
      after_sequence: 2,
    });

    act(() => {
      mocks.latestChatContainerProps.onConversationIdChange(
        "different-conversation",
      );
    });
    expect(screen.getByTestId("chat-container")).toHaveAttribute(
      "data-session-id",
      "",
    );

    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: firstPayload.conversation_id,
          thinking_depth: "medium",
          search_config: {},
          settings: { chat_executor: "lazymind" },
        },
      },
    });
    act(() => {
      mocks.latestChatContainerProps.onConversationIdChange(
        firstPayload.conversation_id,
      );
    });
    expect(screen.getByTestId("chat-container")).toHaveAttribute(
      "data-session-id",
      firstPayload.conversation_id,
    );

    unmount();
    mocks.pendingMessage = null;
    mocks.sseConstructor.mockClear();
    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: "conversation-history",
          thinking_depth: "medium",
          search_config: {},
          settings: { chat_executor: "lazymind" },
        },
      },
    });

    render(
      <ChatLayout
        conversationId="conversation-history"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("chat-container")).toHaveAttribute(
        "data-session-id",
        "conversation-history",
      );
    });
    await act(async () => {
      await mocks.latestChatContainerProps.onOpenSSE(
        [],
        "chat_action_next",
        {},
      );
    });
    const historicalCall = mocks.sseConstructor.mock.calls[0];
    const historicalPayload = JSON.parse(historicalCall[1].payload);
    expect(historicalPayload).not.toHaveProperty("initial_model_selection");
  });

  it("shows the parent source and return action for a child conversation", async () => {
    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: "child-conversation",
          thinking_depth: "medium",
          search_config: {},
          settings: { chat_executor: "lazymind" },
          parent_conversation_id: "parent-conversation",
          parent_display_name: "主会话标题",
          relation_type: "sidechat",
        },
      },
    });

    render(
      <ChatLayout
        conversationId="child-conversation"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    expect(
      await screen.findByRole("region", {
        name: "chat.conversationRelationBannerLabel",
      }),
    ).toHaveTextContent("来源：主会话标题");
    expect(
      screen.getByRole("link", {
        name: "chat.returnToParentConversation",
      }),
    ).toHaveAttribute(
      "href",
      "/agent/chat/home/parent-conversation",
    );
    expect(mocks.latestChatContainerProps.showConversationConfig).toBe(false);
    expect(mocks.latestChatContainerProps.showSkillDeposit).toBe(false);
    expect(mocks.latestChatContainerProps.allowKnowledgeBaseSelection).toBe(false);
    expect(mocks.latestChatContainerProps.onOpenSideChat).toBeUndefined();
  });

  it("opens one side panel from the shared root-conversation callback and refreshes after retain", async () => {
    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: "root-conversation",
          thinking_depth: "medium",
          search_config: {},
          settings: { chat_executor: "lazymind" },
        },
      },
    });
    const refreshed = vi.fn();
    window.addEventListener(
      "lazymind:chat-conversation-list-refresh",
      refreshed,
    );

    const view = render(
      <ChatLayout
        conversationId="root-conversation"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.latestChatContainerProps.onOpenSideChat).toEqual(
        expect.any(Function),
      );
    });
    act(() => {
      mocks.latestChatContainerProps.onOpenSideChat({
        selectedText: "选中的回答",
        historyId: "history-1",
      });
    });
    expect(screen.getByTestId("side-chat-panel")).toHaveAttribute(
      "data-parent-id",
      "root-conversation",
    );
    expect(screen.getByTestId("side-chat-panel")).toHaveAttribute(
      "data-selected-text",
      "选中的回答",
    );

    act(() => {
      mocks.latestSideChatPanelProps.onRetained({ id: "child-1" });
    });
    expect(refreshed).toHaveBeenCalledTimes(1);
    view.rerender(
      <ChatLayout
        conversationId="next-conversation"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );
    await waitFor(() => {
      expect(screen.queryByTestId("side-chat-panel")).not.toBeInTheDocument();
    });
    window.removeEventListener(
      "lazymind:chat-conversation-list-refresh",
      refreshed,
    );
  });

  it("restores the same sidechat after visiting another conversation", async () => {
    mocks.getConversationDetail.mockImplementation(async ({ conversation }: { conversation: string }) => ({
      data: { conversation: { conversation_id: conversation, thinking_depth: "medium", search_config: {}, settings: { chat_executor: "lazymind" } } },
    }));
    const props = { setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const view = render(<ChatLayout {...props} conversationId="parent" />);
    await waitFor(() => expect(mocks.latestChatContainerProps.onOpenSideChat).toBeTypeOf("function"));
    act(() => mocks.latestChatContainerProps.onOpenSideChat({ selectedText: "excerpt", historyId: "h1" }));
    expect(screen.getByTestId("side-chat-panel")).toHaveAttribute("data-selected-text", "excerpt");
    view.rerender(<ChatLayout {...props} conversationId="other" />);
    await waitFor(() => expect(screen.queryByTestId("side-chat-panel")).not.toBeInTheDocument());
    view.rerender(<ChatLayout {...props} conversationId="parent" />);
    await waitFor(() => expect(screen.getByTestId("chat-container")).toHaveAttribute("data-session-id", "parent"));
    fireEvent.click(await screen.findByRole("button", { name: "chat.sidebar.open" }));
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    expect(screen.getByTestId("side-chat-panel")).toHaveAttribute("data-selected-text", "excerpt");
    expect(mocks.latestSideChatPanelProps.parentConversationId).toBe("parent");
  });

  it("keeps fork thinking depth local and clears it when starting a new conversation", async () => {
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { conversation_id: "fork", thinking_depth: "high", search_config: {}, settings: { chat_executor: "lazymind" }, fork_origin: { source_conversation_id: "source", source_history_id: "h1", source_status: "available", can_locate: true } } } });
    const props = { setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const { rerender } = render(<ChatLayout {...props} conversationId="fork" />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBe("high"));
    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
    await act(async () => mocks.latestChatContainerProps.onThinkingDepthChange("low"));
    expect(mocks.latestChatContainerProps.thinkingDepth).toBe("low");
    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
    rerender(<ChatLayout {...props} conversationId="" />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBeUndefined());
  });

  it("persists fork thinking depth and restores it on reopening", async () => {
    let storedDepth = "medium";
    mocks.getConversationDetail.mockImplementation(() => Promise.resolve({ data: { conversation: {
      conversation_id: "fork", thinking_depth: storedDepth, search_config: {}, settings: {},
      fork_origin: { source_conversation_id: "source", source_history_id: "h1", source_status: "available", can_locate: true },
    } } }));
    mocks.patchConversationSettings.mockImplementation(async (_id, settings) => {
      storedDepth = settings.thinking_depth;
      return { data: null };
    });
    const props = { conversationId: "fork", setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const view = render(<ChatLayout {...props} />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBe("medium"));
    await act(async () => mocks.latestChatContainerProps.onThinkingDepthChange("high"));
    expect(mocks.patchConversationSettings).toHaveBeenCalledWith("fork", { thinking_depth: "high" }, expect.anything());
    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
    view.unmount();
    render(<ChatLayout {...props} />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBe("high"));
  });

  it("keeps the saved fork depth and reports a failed save", async () => {
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: {
      conversation_id: "fork", thinking_depth: "medium", search_config: {}, settings: {},
      fork_origin: { source_conversation_id: "source", source_history_id: "h1", source_status: "available", can_locate: true },
    } } });
    mocks.patchConversationSettings.mockRejectedValueOnce(new Error("save failed"));
    render(<ChatLayout conversationId="fork" setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBe("medium"));
    await act(async () => mocks.latestChatContainerProps.onThinkingDepthChange("high"));
    expect(mocks.latestChatContainerProps.thinkingDepth).toBe("medium");
    expect(mocks.messageError).toHaveBeenCalledWith("settingsPage.saveFailed");
    expect(mocks.latestChatContainerProps.canChat).toBe(true);
  });

  it("blocks duplicate depth saves and ignores a response after changing conversations", async () => {
    const saving = deferred<any>();
    const otherSaving = deferred<any>();
    mocks.patchConversationSettings.mockReturnValueOnce(saving.promise).mockReturnValueOnce(otherSaving.promise);
    mocks.getConversationDetail.mockImplementation(({ conversation }) => Promise.resolve({ data: { conversation: {
      conversation_id: conversation, thinking_depth: conversation === "fork" ? "medium" : "low", search_config: {}, settings: {},
      fork_origin: { source_conversation_id: "source", source_history_id: "h1", source_status: "available", can_locate: true },
    } } }));
    const props = { setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const view = render(<ChatLayout {...props} conversationId="fork" />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBe("medium"));
    act(() => {
      void mocks.latestChatContainerProps.onThinkingDepthChange("high");
      void mocks.latestChatContainerProps.onThinkingDepthChange("max");
    });
    expect(mocks.patchConversationSettings).toHaveBeenCalledTimes(1);
    expect(mocks.latestChatContainerProps.canChat).toBe(false);
    expect(mocks.latestChatContainerProps.thinkingDepth).toBe("medium");
    view.rerender(<ChatLayout {...props} conversationId="other-fork" />);
    await waitFor(() => expect(mocks.latestChatContainerProps.thinkingDepth).toBe("low"));
    expect(mocks.latestChatContainerProps.canChat).toBe(true);
    act(() => { void mocks.latestChatContainerProps.onThinkingDepthChange("max"); });
    expect(mocks.patchConversationSettings).toHaveBeenCalledTimes(2);
    expect(mocks.patchConversationSettings).toHaveBeenLastCalledWith("other-fork", { thinking_depth: "max" }, expect.anything());
    expect(mocks.latestChatContainerProps.canChat).toBe(false);
    await act(async () => saving.resolve({ data: null }));
    expect(mocks.latestChatContainerProps.thinkingDepth).toBe("low");
    expect(mocks.latestChatContainerProps.canChat).toBe(false);
    act(() => { void mocks.latestChatContainerProps.onThinkingDepthChange("high"); });
    expect(mocks.patchConversationSettings).toHaveBeenCalledTimes(2);
    await act(async () => otherSaving.resolve({ data: null }));
    expect(mocks.latestChatContainerProps.thinkingDepth).toBe("max");
    expect(mocks.latestChatContainerProps.canChat).toBe(true);
  });

  it("reuses restored Fork capability and configuration without a second detail request", async () => {
    mocks.getConversationDetail.mockRejectedValue(new Error("second detail request failed")).mockResolvedValueOnce({
      data: {
        conversation: {
          conversation_id: "fork-conversation",
          thinking_depth: "medium",
          search_config: {},
          settings: { chat_executor: "lazymind" },
          parent_conversation_id: "parent-conversation",
          parent_display_name: "主会话标题",
          relation_type: "fork",
          fork_capability: { supported: true },
        },
      },
    });

    render(
      <ChatLayout
        conversationId="fork-conversation"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    expect(await screen.findByText("分支来源：主会话标题")).toBeInTheDocument();
    expect(mocks.latestChatContainerProps.showConversationConfig).toBe(true);
    expect(mocks.latestChatContainerProps.showSkillDeposit).toBe(true);
    expect(mocks.latestChatContainerProps.allowKnowledgeBaseSelection).toBe(true);
    expect(mocks.latestChatContainerProps.onFork).toEqual(expect.any(Function));
    expect(mocks.getConversationDetail).toHaveBeenCalledTimes(1);
  });

  it("does not let a late route load overwrite a newer route selection", async () => {
    const routeDetail = deferred<any>();
    mocks.getConversationDetail.mockImplementation(
      ({ conversation }: { conversation: string }) => {
        if (conversation === "conversation-a") {
          return routeDetail.promise;
        }
        return Promise.resolve({
          data: {
            conversation: {
              conversation_id: conversation,
              thinking_depth: "high",
              search_config: {},
              settings: { chat_executor: "lazymind" },
            },
          },
        });
      },
    );

    const setIsChatContent = vi.fn();
    const setChatConfigFn = vi.fn();
    const { rerender } = render(
      <ChatLayout
        conversationId="conversation-a"
        setIsChatContent={setIsChatContent}
        initchatConfig={{}}
        setChatConfigFn={setChatConfigFn}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.getConversationDetail).toHaveBeenCalledWith({
        conversation: "conversation-a",
      });
    });

    rerender(
      <ChatLayout
        conversationId="conversation-b"
        setIsChatContent={setIsChatContent}
        initchatConfig={{}}
        setChatConfigFn={setChatConfigFn}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.replaceMessageList).toHaveBeenCalledWith(
        "conversation-b",
        [{ conversation: "conversation-b" }],
      );
      expect(screen.getByTestId("chat-container")).toHaveAttribute(
        "data-session-id",
        "conversation-b",
      );
    });

    await act(async () => {
      routeDetail.resolve({
        data: {
          conversation: {
            conversation_id: "conversation-a",
            thinking_depth: "low",
            search_config: {},
            settings: { chat_executor: "lazymind" },
          },
        },
      });
      await routeDetail.promise;
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.replaceMessageList).toHaveBeenCalledTimes(1);
    expect(mocks.replaceMessageList).not.toHaveBeenCalledWith(
      "conversation-a",
      expect.anything(),
    );
    expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("high");
    expect(screen.getByTestId("chat-container")).toHaveAttribute(
      "data-session-id",
      "conversation-b",
    );
    expect(mocks.messageError).not.toHaveBeenCalled();
  });

  it("clears the previous conversation while the next route is loading", async () => {
    const nextHistory = deferred<any>();
    mocks.getConversationDetail.mockImplementation(
      ({ conversation }: { conversation: string }) => Promise.resolve({
        data: {
          conversation: {
            conversation_id: conversation,
            thinking_depth: "high",
            search_config: {},
            settings: { chat_executor: "lazymind" },
          },
        },
      }),
    );
    mocks.getConversationHistory.mockImplementation(
      ({ name }: { name: string }) => name === "conversation-b"
        ? nextHistory.promise
        : Promise.resolve({ data: { history: [{ conversation: name }] } }),
    );

    const { rerender } = render(
      <ChatLayout
        conversationId="conversation-a"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.replaceMessageList).toHaveBeenCalledWith(
        "conversation-a",
        [{ conversation: "conversation-a" }],
      );
    });
    mocks.replaceMessageList.mockClear();

    rerender(
      <ChatLayout
        conversationId="conversation-b"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.disconnectConversationStream)
        .toHaveBeenCalledWith("conversation-a");
      expect(mocks.replaceMessageList)
        .toHaveBeenCalledWith("conversation-b", []);
      expect(screen.getByTestId("chat-container"))
        .toHaveAttribute("data-session-id", "conversation-b");
    });

    await act(async () => {
      nextHistory.resolve({
        data: { history: [{ conversation: "conversation-b" }] },
      });
      await nextHistory.promise;
    });

    await waitFor(() => {
      expect(mocks.replaceMessageList).toHaveBeenLastCalledWith(
        "conversation-b",
        [{ conversation: "conversation-b" }],
      );
    });
  });

  it("invalidates the initial route request when the layout unmounts", async () => {
    const routeDetail = deferred<any>();
    mocks.getConversationDetail.mockReturnValue(routeDetail.promise);

    const { unmount } = render(
      <ChatLayout
        conversationId="conversation-a"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await waitFor(() => {
      expect(mocks.getConversationDetail).toHaveBeenCalledWith({
        conversation: "conversation-a",
      });
    });
    mocks.setThinkingDepth.mockClear();

    unmount();
    await act(async () => {
      routeDetail.resolve({
        data: {
          conversation: {
            conversation_id: "conversation-a",
            thinking_depth: "low",
            search_config: {},
            settings: { chat_executor: "lazymind" },
          },
        },
      });
      await routeDetail.promise;
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
    expect(mocks.replaceMessageList).not.toHaveBeenCalled();
    expect(mocks.messageError).not.toHaveBeenCalled();
  });

  it("does not auto-open the artifact rail when files appear", async () => {
    mocks.artifactsByConversation.source = [{ artifact_id: "a1" }];
    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: "source",
          thinking_depth: "medium",
          settings: {},
        },
      },
    });
    render(
      <ChatLayout
        conversationId="source"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await screen.findByTestId("chat-container");
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
  });

  it("removes the explainer sidebar and still previews HTML from the current reply", async () => {
    mocks.getConversationDetail.mockImplementation(async ({ conversation }) => ({
      data: { conversation: { conversation_id: conversation, agent_profile: "topic_explainer" } },
    }));
    const props = { setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
    const view = render(<ChatLayout {...props} conversationId="source" />);
    expect(await screen.findByText("chat.topicExplainer.title")).toBeVisible();
    act(() => window.dispatchEvent(new CustomEvent("lazymind:chat-open-artifact-panel", {
      detail: { conversationId: "source" },
    })));
    expect(screen.queryByRole("button", { name: /chat.sidebar.(?:open|close)/ })).not.toBeInTheDocument();
    expect(view.container.querySelector(".right-box-resize-handle")).toBeNull();
    expect(view.container.querySelector("#conversation-context-panel")).toBeNull();
    const publication = ["~~~html", '<html data-lazymind-topic-explainer><body>Published</body></html>', "~~~"].join("\n");
    const reply = { role: "Assistant", history_id: "reply", run_status: "completed" as const, delta: publication };
    act(() => mocks.latestChatContainerProps.onMessageListChange("source", [reply]));
    const delivery = collectMessageDeliveries("source", [reply], TOPIC_EXPLAINER_PROFILE)[0].target;
    act(() => mocks.openArtifactPreview?.(delivery));
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-explainer-preview", "true");
    act(() => mocks.openArtifactPreview?.({
      ...delivery, key: "stored-file", content: undefined, url: "/saved.html",
    }));
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-explainer-preview", "false");
    view.rerender(<ChatLayout {...props} conversationId="another" />);
    await waitFor(() => expect(screen.getByTestId("chat-container")).toHaveAttribute("data-session-id", "another"));
    expect(screen.queryByTestId("artifact-preview")).not.toBeInTheDocument();
  });

  it("opens a regenerated publication at a reused history ID and drops the old interactive preview scope", async () => {
    mocks.getConversationDetail.mockResolvedValue({
      data: { conversation: { conversation_id: "source", agent_profile: "topic_explainer" } },
    });
    render(<ChatLayout conversationId="source" setIsChatContent={vi.fn()} initchatConfig={{}} setChatConfigFn={vi.fn()} canChat />);
    expect(await screen.findByText("chat.topicExplainer.title")).toBeVisible();
    const row = (version: string) => ({
      role: "Assistant", history_id: "reply", run_status: "completed" as const,
      delta: ["~~~html", '<html data-lazymind-topic-explainer><body>' + version + '</body></html>', "~~~"].join("\n"),
    });
    act(() => mocks.latestChatContainerProps.onMessageListChange("source", [row("Version A")]));
    act(() => mocks.openArtifactPreview?.(collectMessageDeliveries("source", [row("Version A")], TOPIC_EXPLAINER_PROFILE)[0].target));
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-explainer-preview", "true");
    act(() => mocks.latestChatContainerProps.onMessageListChange("source", [row("Version B")]));
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-explainer-preview", "false");
    act(() => mocks.openArtifactPreview?.(collectMessageDeliveries("source", [row("Version B")], TOPIC_EXPLAINER_PROFILE)[0].target));
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-preview-content", row("Version B").delta.split("\n")[1]);
    expect(screen.getByTestId("artifact-preview")).toHaveAttribute("data-explainer-preview", "true");
  });

  it("opens the artifact rail on demand even when there are no files", async () => {
    mocks.getConversationDetail.mockResolvedValue({
      data: {
        conversation: {
          conversation_id: "source",
          thinking_depth: "medium",
          settings: {},
        },
      },
    });
    render(
      <ChatLayout
        conversationId="source"
        setIsChatContent={vi.fn()}
        initchatConfig={{}}
        setChatConfigFn={vi.fn()}
        canChat
      />,
    );

    await screen.findByTestId("chat-container");
    await act(async () => {
      window.dispatchEvent(
        new CustomEvent("lazymind:chat-open-artifact-panel", {
          detail: { conversationId: "source" },
        }),
      );
    });

    expect(await screen.findByTestId("artifact-panel")).toHaveAttribute(
      "data-session-id",
      "source",
    );
  });


  const sidebarProps = { conversationId: "source", setIsChatContent: vi.fn(), initchatConfig: {}, setChatConfigFn: vi.fn(), canChat: true };
  it('uses the bound revision for configuration requests and planned step counts when versions change', async () => {
    mocks.workflowSessions.source = { session_id: 'run-1', workflow_id: 'smoke', pinned_revision_id: 'v1', status: 'active', steps: [] };
    mocks.workflowUIs[workflowUICacheKey('smoke', 'v1', 'zh-CN')] = { tabs: ['prepare', 'result'].map(id => ({ id, slots: [] })) };
    mocks.workflowUIs[workflowUICacheKey('smoke', 'v2', 'zh-CN')] = { tabs: ['prepare', 'review', 'result'].map(id => ({ id, slots: [] })) };
    // A legacy workflow-only entry must never win over either version.
    mocks.workflowUIs['smoke:zh-CN'] = { tabs: [] };
    const view = render(<ChatLayout {...sidebarProps} />);
    await waitFor(() => expect(mocks.fetchWorkflowUI).toHaveBeenLastCalledWith('smoke', 'v1'));
    expect(mocks.taskCenterDisplayCount).toHaveBeenLastCalledWith([], [], false, 2, undefined);
    mocks.workflowSessions.source = { ...mocks.workflowSessions.source, session_id: 'run-2', pinned_revision_id: 'v2' };
    view.rerender(<ChatLayout {...sidebarProps} />);
    await waitFor(() => expect(mocks.fetchWorkflowUI).toHaveBeenLastCalledWith('smoke', 'v2'));
    expect(mocks.taskCenterDisplayCount).toHaveBeenLastCalledWith([], [], false, 3, undefined);
  });

  async function openOverview() {
    fireEvent.click(await screen.findByRole("button", { name: "chat.sidebar.open" }));
  }

  it("keeps the intent restored by the child when the conversation session initializes", async () => {
    mocks.restoredIntent = { goal: "恢复历史用户意图" };
    render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    expect(screen.getByText("恢复历史用户意图")).toBeInTheDocument();
  });

  it("defaults to collapsed and replaces overflow actions with a single divider handle", async () => {
    render(<ChatLayout {...sidebarProps} />);
    const toggle = await screen.findByRole("button", { name: "chat.sidebar.open" });
    expect(toggle).toHaveTextContent("chat.sidebar.expand");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: "chat.conversationMoreActions" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
    await openOverview();
    expect(screen.getByRole("button", { name: "chat.sidebar.close" })).toBe(toggle);
    expect(toggle).toHaveTextContent("chat.sidebar.collapse");
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("artifact-panel")).toBeInTheDocument();
    expect(mocks.latestArtifactPanelProps.overview).toBe(true);
    expect(screen.getByTestId("conversation-menu-overview")).toBeInTheDocument();
    expect(screen.getByTestId("conversation-menu-sidechat")).toBeInTheDocument();
    act(() => mocks.latestChatContainerProps.onIntentChange({ goal: "比较三种方案" }));
    expect(screen.getByText("比较三种方案")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "chat.sidebar.close" }));
    expect(screen.getByRole("button", { name: "chat.sidebar.open" })).toBeInTheDocument();
  });

  it("shows only subtasks in task mode, without a workflow or artifacts", async () => {
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { conversation_id: "source", is_task_conv: true } } });
    render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    expect(screen.getByTestId("task-center")).toBeInTheDocument();
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
    expect(screen.getByTestId("conversation-menu-sidechat")).toBeInTheDocument();
  });

  it("automatically opens for a workflow and respects manual collapse on progress updates", async () => {
    const { rerender } = render(<ChatLayout {...sidebarProps} />);
    await screen.findByRole("button", { name: "chat.sidebar.open" });
    mocks.workflowSessions.source = { session_id: "wf-1", status: "active", steps: [] };
    rerender(<ChatLayout {...sidebarProps} />);
    expect(screen.getByTestId("task-center")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "chat.sidebar.close" }));
    mocks.tasksByConversation.source = [{ task_id: "t1" }];
    rerender(<ChatLayout {...sidebarProps} />);
    expect(screen.getByRole("button", { name: "chat.sidebar.open" })).toBeInTheDocument();
    expect(screen.queryByTestId("task-center")).not.toBeInTheDocument();
  });

  it("shows the subtask total on the tab when the workflow groups its execution records", async () => {
    mocks.workflowSessions.source = { session_id: 'wf-1', workflow_id: 'smoke', status: 'active', steps: [] };
    mocks.workflowUIs[workflowUICacheKey('smoke', undefined, 'zh-CN')] = { task_presentation: { grouped: true } };
    mocks.tasksByConversation.source = [1, 2, 3, 4].map(id => ({ task_id: String(id) }));
    render(<ChatLayout {...sidebarProps} />);
    await screen.findByTestId('task-center');
    act(() => window.dispatchEvent(new CustomEvent('lazymind:workflow-panel-expanded', {
      detail: { conversationId: 'source', expanded: true },
    })));
    expect(screen.getByRole('tab', { name: /taskCenter.panelTitle/ })).toHaveTextContent('4');
  });

  it("excludes hidden workflow stages from the badge while counting visible planned tabs", async () => {
    const ids = ['prepare', 'analyze', 'report'];
    mocks.workflowSessions.source = { session_id: 'wf-1', workflow_id: 'smoke', status: 'active', steps: [
      { id: 's1', session_id: 'wf-1', step_id: 'prepare', task_id: 't1', status: 'succeeded', attempt: 1 },
    ] };
    mocks.workflowUIs[workflowUICacheKey('smoke', undefined, 'zh-CN')] = {
      tabs: ids.map(id => ({ id, label: id, step_id: id, slots: [] })),
      task_presentation: { grouped: true, hidden_steps: ['prepare'] },
    };
    render(<ChatLayout {...sidebarProps} />);
    await screen.findByTestId('task-center');
    expect(mocks.taskCenterDisplayCount).toHaveBeenLastCalledWith(
      [], mocks.workflowSessions.source.steps, false, 2, ['prepare'],
    );
  });

  it("replays the subtask pending reply indicator", async () => {
    const session = (status: "running" | "waiting_input") => ({
      session_id: "wf-1", status: "active", steps: [],
      projection: { display: { status, input_step_id: status === "waiting_input" ? "collect_materials" : "" } },
    });
    mocks.workflowSessions.source = session('running');
    const view = render(<ChatLayout {...sidebarProps} />);
    await screen.findByTestId('task-center');
    act(() => window.dispatchEvent(new CustomEvent('lazymind:workflow-panel-expanded', { detail: {conversationId: 'source', expanded: true} })));
    fireEvent.click(screen.getByRole('tab', {name: /taskCenter.panelTitle/}));
    const chat = () => screen.getByRole('tab', {name: /chat.workflowRailConversation/});
    expect(chat()).not.toHaveTextContent('chat.workflowReplyNeeded');
    mocks.workflowSessions.source = session('waiting_input');
    view.rerender(<ChatLayout {...sidebarProps} />);
    expect(screen.getByRole('tab', {name: /taskCenter.panelTitle/})).toHaveAttribute('aria-selected', 'true');
    expect(chat()).toHaveTextContent('chat.workflowReplyNeeded');
    mocks.workflowSessions.source = session('running');
    view.rerender(<ChatLayout {...sidebarProps} />);
    expect(chat()).not.toHaveTextContent('chat.workflowReplyNeeded');
  });

  it("preserves the expanded workflow conversation and task views", async () => {
    mocks.getConversationDetail.mockResolvedValue({ data: { conversation: { conversation_id: "source", display_name: "论文写作验收" } } });
    mocks.workflowSessions.source = { session_id: "wf-1", status: "active", steps: [] };
    render(<ChatLayout {...sidebarProps} />);
    await screen.findByTestId("task-center");
    act(() => window.dispatchEvent(new CustomEvent("lazymind:workflow-panel-expanded", {
      detail: { conversationId: "source", expanded: true },
    })));
    expect(screen.getAllByRole("tab")).toHaveLength(2);
    expect(screen.getByRole("tab", { name: "chat.workflowRailConversation" })).toHaveAttribute("aria-selected", "true");
    fireEvent.click(screen.getByRole("tab", { name: "taskCenter.panelTitle" }));
    expect(screen.getByTestId("task-center")).toBeInTheDocument();
    const taskCenter = screen.getByTestId("task-center");
    const toggle = screen.getByRole("button", { name: "chat.workflowRailHide" });
    fireEvent.click(toggle);
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
    const chatShortcut = screen.getByRole("button", { name: "chat.expandWorkflowTranscript" });
    const taskShortcut = screen.getByRole("button", { name: "chat.workflowRailShowTasks" });
    expect(taskShortcut).toHaveFocus();
    fireEvent.mouseEnter(chatShortcut);
    const preview = await screen.findByRole("tooltip");
    expect(preview).toHaveTextContent("论文写作验收");
    expect(preview).toHaveTextContent("最近一步已保存");
    expect(chatShortcut).toHaveClass("ant-popover-open");
    fireEvent.pointerDown(chatShortcut);
    expect(chatShortcut).not.toHaveClass("ant-popover-open");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(chatShortcut);
    expect(screen.getByRole("dialog", { name: "chat.workflowTranscript" })).toHaveFocus();
    expect(mocks.latestChatContainerProps.paneHidden).toBe(false);
    const dialog = screen.getByRole("dialog");
    fireEvent.click(screen.getByRole("tab", { name: "taskCenter.panelTitle" }));
    expect(dialog).toContainElement(taskCenter);
    expect(taskCenter.closest("[hidden]")).toBeNull();
    expect(mocks.latestChatContainerProps.paneHidden).toBe(true);
    fireEvent.click(screen.getByRole("tab", { name: "chat.workflowRailConversation" }));
    expect(taskCenter.closest("[hidden]")).not.toBeNull();
    expect(mocks.latestChatContainerProps.paneHidden).toBe(false);
    expect(screen.queryByRole("button", { name: "chat.workflowRailShowTasks" })).not.toBeInTheDocument();
    expect(chatShortcut.tabIndex).toBe(-1);
    expect(taskShortcut.tabIndex).toBe(-1);
    fireEvent.click(screen.getByRole("tab", { name: "taskCenter.panelTitle" }));
    const minimize = screen.getByRole("button", { name: "chat.minimizeWorkflowTranscript" });
    minimize.focus();
    fireEvent.keyDown(minimize, { key: "Escape" });
    expect(chatShortcut).toHaveFocus();
    expect(chatShortcut.tabIndex).toBe(0);
    expect(taskShortcut.tabIndex).toBe(0);
    expect(screen.getByRole("button", { name: "chat.workflowRailShowTasks" })).toBe(taskShortcut);
    fireEvent.click(chatShortcut);
    fireEvent.click(screen.getByRole("tab", { name: "taskCenter.panelTitle" }));
    fireEvent.click(screen.getByRole("button", { name: "chat.minimizeWorkflowTranscript" }));
    expect(chatShortcut).toHaveFocus();
    expect(screen.getByRole("button", { name: "chat.expandWorkflowTranscript" })).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(screen.getByRole("button", { name: "chat.expandWorkflowTranscript" }));
    fireEvent.click(screen.getByRole("button", { name: "chat.workflowRailShow" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "chat.workflowRailConversation" })).toHaveAttribute("aria-selected", "true");
    fireEvent.click(screen.getByRole("button", { name: "chat.workflowRailHide" }));
    fireEvent.click(screen.getByRole("button", { name: "chat.workflowRailShowTasks" }));
    expect(screen.getByRole("tab", { name: "taskCenter.panelTitle" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("task-center")).toBe(taskCenter);
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
  });

  it.each(["active", "completed", "dismissed", "step-task"])("excludes files for a %s workflow", async status => {
    if (status === "dismissed") mocks.dismissedWorkflowSessions.source = [{ session_id: "wf-1", workflow_id: "writer" }];
    else if (status === "step-task") mocks.tasksByConversation.source = [{ task_id: "step-1", agent_type: "workflow_step" }];
    else mocks.workflowSessions.source = { session_id: "wf-1", status, steps: [] };
    render(<ChatLayout {...sidebarProps} />);
    await waitFor(() => expect(screen.getByTestId("chat-container")).toHaveAttribute("data-session-id", "source"));
    if (screen.queryByRole("button", { name: "chat.sidebar.open" })) await openOverview();
    expect(screen.getByTestId("task-center")).toBeInTheDocument();
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
    act(() => window.dispatchEvent(new CustomEvent("lazymind:chat-open-artifact-panel", { detail: { conversationId: "source" } })));
    expect(mocks.messageInfo).toHaveBeenCalledWith("chat.artifactPanelWorkflowHint");
  });

  it.each([false, true])("waits for workflow metadata before exposing files (dismissed: %s)", async dismissed => {
    delete mocks.workflowSessions.source;
    delete mocks.dismissedWorkflowSessions.source;
    const { rerender } = render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
    mocks.workflowSessions.source = null;
    rerender(<ChatLayout {...sidebarProps} />);
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
    mocks.dismissedWorkflowSessions.source = dismissed ? [{ session_id: "wf-1", workflow_id: "writer" }] : [];
    rerender(<ChatLayout {...sidebarProps} />);
    expect(Boolean(screen.queryByTestId("artifact-panel"))).toBe(!dismissed);
  });

  it("keeps files mounted on background refresh and replaces them when a workflow starts", async () => {
    const { rerender } = render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    const panel = screen.getByTestId("artifact-panel");
    mocks.taskLoading.source = true;
    rerender(<ChatLayout {...sidebarProps} />);
    expect(screen.getByTestId("artifact-panel")).toBe(panel);
    mocks.workflowSessions.source = { session_id: "wf-1", status: "active", steps: [] };
    rerender(<ChatLayout {...sidebarProps} />);
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
    expect(screen.getByTestId("task-center")).toBeInTheDocument();
  });

  it("opens side chat without an explicit citation and preserves it while switching views", async () => {
    render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    expect(mocks.latestSideChatPanelProps.source).toEqual({});
    fireEvent.change(screen.getByLabelText("Side chat draft"), { target: { value: "unfinished follow-up" } });
    fireEvent.click(screen.getByRole("button", { name: "chat.sidebar.close" }));
    await openOverview();
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    expect(mocks.latestSideChatPanelProps.source).toEqual({});
    expect(screen.getByTestId("side-chat-panel")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("conversation-menu-overview"));
    expect(screen.getByTestId("artifact-panel")).toBeInTheDocument();
    expect(screen.queryByTestId("side-chat-panel")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    expect(screen.getByLabelText("Side chat draft")).toHaveValue("unfinished follow-up");
    expect(mocks.sideChatMounted).toHaveBeenCalledTimes(1);
  });

  it("updates the selected quote without remounting the side chat or losing its draft", async () => {
    render(<ChatLayout {...sidebarProps} />);
    await screen.findByRole("button", { name: "chat.sidebar.open" });
    act(() => mocks.latestChatContainerProps.onOpenSideChat({ selectedText: "第一段选文", historyId: "h1" }));
    const first = screen.getByTestId("side-chat-panel");
    fireEvent.change(screen.getByLabelText("Side chat draft"), { target: { value: "unfinished follow-up" } });
    act(() => mocks.latestChatContainerProps.onOpenSideChat({ selectedText: "第二段选文", historyId: "h2" }));
    expect(screen.getByTestId("side-chat-panel")).toBe(first);
    expect(first).toHaveAttribute("data-selected-text", "第二段选文");
    expect(screen.getByLabelText("Side chat draft")).toHaveValue("unfinished follow-up");
    act(() => mocks.latestChatContainerProps.onOpenSideChat({ selectedText: "第二段选文", historyId: "h2" }));
    expect(screen.getByTestId("side-chat-panel")).toBe(first);
    expect(mocks.sideChatMounted).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByTestId("conversation-menu-overview"));
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    expect(screen.getByLabelText("Side chat draft")).toHaveValue("unfinished follow-up");
    expect(mocks.sideChatMounted).toHaveBeenCalledTimes(1);
  });

  it("closes the entire right panel after discarding side chat", async () => {
    render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    fireEvent.click(screen.getByRole("button", { name: "Close side chat" }));
    expect(screen.queryByTestId("side-chat-panel")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "chat.sidebar.open" })).toHaveAttribute("aria-expanded", "false");
    expect(document.getElementById("conversation-context-panel")).toHaveAttribute("aria-hidden", "true");
    expect(screen.queryByTestId("artifact-panel")).not.toBeInTheDocument();
  });

  it("leaves references to message popovers without routing them into the sidebar", async () => {
    render(<ChatLayout {...sidebarProps} />);
    await openOverview();
    expect(mocks.latestChatContainerProps.onOpenSources).toBeUndefined();
    expect(screen.getByTestId("artifact-panel")).toBeInTheDocument();
    expect(screen.queryByRole("complementary", { name: "chat.contextPanel.title" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("conversation-menu-sidechat"));
    const sideChat = screen.getByTestId("side-chat-panel");
    expect(mocks.latestChatContainerProps.onOpenSources).toBeUndefined();
    expect(mocks.latestSideChatPanelProps.onOpenSources).toBeUndefined();
    expect(sideChat).toBeVisible();
    expect(mocks.sideChatMounted).toHaveBeenCalledTimes(1);
  });
});
