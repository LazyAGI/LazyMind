import { act, fireEvent, render, screen } from "@testing-library/react";
import { createRef, forwardRef, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import ChatContainerComponent, { type ChatImperativeProps } from "./index";

const mocks = vi.hoisted(() => ({
  chatContentRef: { current: null as HTMLDivElement | null },
  messageScrollBy: vi.fn(),
  regenerate: vi.fn(),
  conversationSendMessage: vi.fn(() => Promise.resolve(true)),
  getHistory: vi.fn(),
  listQueue: vi.fn().mockResolvedValue({ items: [] }),
  mergeHistoryPage: vi.fn(),
  error: vi.fn(),
  latestTrailProps: null as any,
  latestChatInputProps: null as any,
  latestConversationOptions: null as any,
  latestUserEditOptions: null as any,
  messageList: [] as any[],
  isStreaming: false,
  canStopGeneration: false,
  loading: false,
  runtimeWaiting: false,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("@/i18n", () => ({
  default: { getResource: () => "" },
}));

vi.mock("antd", () => ({
  message: { info: vi.fn(), error: mocks.error },
  Drawer: ({ open, children, zIndex, onClose }: any) => open ? (
    <div role="dialog" data-z-index={zIndex}>
      <button onClick={onClose}>close sources drawer</button>{children}
    </div>
  ) : null,
}));

vi.mock("@/modules/chat/store/chatMessage", () => ({
  useChatMessageStore: () => ({ clearPendingMessage: vi.fn() }),
}));

vi.mock("../ChatInput", () => ({
  default: forwardRef(function MockChatInput(props: any, _ref) {
    mocks.latestChatInputProps = props;
    return (
      <div className="input-wrapper">
        <div className="input-top" data-testid="chat-input-top" />
        <button
          type="button"
          onClick={() => props.onModelSelectionSavingChange?.(true)}
        >
          begin model save
        </button>
        <button
          type="button"
          onClick={() => props.onModelSelectionSavingChange?.(false)}
        >
          finish model save
        </button>
        <button
          type="button"
          onClick={() => props.onWorkspacePermissionSavingChange?.(true)}
        >
          begin workspace save
        </button>
        <button
          type="button"
          onClick={() => props.onWorkspacePermissionSavingChange?.(false)}
        >
          finish workspace save
        </button>
        <button
          type="button"
          onClick={() => props.onSend?.({ text: "programmatic send" })}
        >
          send through container
        </button>
      </div>
    );
  }),
  SKILL_DEPOSIT_MIN_TOOL_CALL_TURNS: 1,
  SKILL_DEPOSIT_MIN_USER_TURNS: 1,
}));

vi.mock("./components/MessageList", () => ({
  default: ({
    chatContentRef,
    regenerate,
    regenerateDisabled,
    chatBusy,
    onOpenSources,
  }: {
    chatContentRef: typeof mocks.chatContentRef;
    regenerate: () => void;
    regenerateDisabled: boolean;
    chatBusy: boolean;
    onOpenSources?: (sources: any[]) => void;
  }) => (
    <>
      <div
        ref={(element) => {
          chatContentRef.current = element;
          if (element) {
            element.scrollBy = mocks.messageScrollBy;
          }
        }}
        data-testid="message-container"
        data-chat-busy={chatBusy}
      />
      <button
        onClick={() => onOpenSources?.([{ title: "Source one", url: "https://example.com/source" }])}
      >open sources</button>
      <button
        type="button"
        disabled={regenerateDisabled}
        onClick={regenerate}
      >
        retry failed message
      </button>
    </>
  ),
}));

vi.mock("../AssistantMessage", () => ({
  ChatSourcePanel: ({ onClose }: any) => <aside aria-label="references"><button onClick={onClose}>close sources</button></aside>,
}));
vi.mock("./components/ChatMessageContent", () => ({ default: () => null }));
vi.mock("./components/ScrollToBottomButton", () => ({ default: () => null }));
vi.mock("./components/ConversationTrail", () => ({ default: (props: any) => { mocks.latestTrailProps = props; return null; } }));
vi.mock("@/modules/chat/utils/request", () => ({
  ChatServiceApi: () => ({ conversationServiceGetConversationHistory: mocks.getHistory }),
  ConversationFollowUpApi: { list: mocks.listQueue },
}));
vi.mock("./components/StreamRecoveryBanner", () => ({ default: () => null }));
vi.mock("../CapabilityConfigCard", () => ({ default: () => null }));

vi.mock("./hooks/useChatConversation", () => ({
  useChatConversation: (options: any) => {
    mocks.latestConversationOptions = options;
    const [content, setContent] = useState("");
    return {
    activeStreamRef: { current: false },
    content,
    conversationMessagesCache: { current: new Map() },
    createNewChat: vi.fn(),
    currentConversationIdRef: { current: "conversation-1" },
    disconnectConversationStream: vi.fn(),
    isStreaming: mocks.isStreaming,
    canStopGeneration: mocks.canStopGeneration,
    loading: mocks.loading,
    messageList: mocks.messageList,
    messageListRef: { current: mocks.messageList },
    openResumeSSE: vi.fn(),
    openSSE: vi.fn(),
    regenerate: mocks.regenerate,
    mediaCapabilityDependency: null,
    mediaCapabilityChecking: false,
    modelFallbackNotificationHolder: <span data-testid="model-fallback-notifications" />,
    continueAfterMediaCapabilityConfiguration: vi.fn(),
    replaceMessageList: vi.fn(),
    mergeHistoryPage: mocks.mergeHistoryPage,
    retryStreamRecovery: vi.fn(),
    runtimeWaiting: mocks.runtimeWaiting,
    scroll: {
      chatContentRef: mocks.chatContentRef,
      handleInputHeightChange: vi.fn(),
      handleScroll: vi.fn(),
      handleToBottom: vi.fn(),
      inputHeight: 0,
      scrollToEnd: vi.fn(),
      showScrollButton: false,
      pauseFollowing: vi.fn(),
      unreadCount: 0,
    },
    sendMessage: mocks.conversationSendMessage,
    setContent,
    setMessageList: vi.fn(),
    stopGeneration: vi.fn(),
    streamRecovery: {},
    updateAssistantMessage: vi.fn(),
    };
  },
}));

vi.mock("./hooks/useCiteMessagesInput", () => ({
  useCiteMessagesInput: () => ({
    citeMessages: [],
    citeHistoryIds: [],
    handleAddCiteMessage: vi.fn(),
    handleRemoveCiteMessage: vi.fn(),
    clearCiteMessages: vi.fn(),
  }),
}));

vi.mock("./hooks/useThinkingCollapse", () => ({
  useThinkingCollapse: () => ({
    thinkingCollapseMap: new Map(),
    toggleThinkingCollapse: vi.fn(),
    isThinkingCollapsed: vi.fn(),
    collapseAllThinking: vi.fn(),
  }),
}));

vi.mock("./hooks/useUserMessageEdit", () => ({
  useUserMessageEdit: (options: any) => {
    mocks.latestUserEditOptions = options;
    return {
    editingUserMessageIndex: null,
    editingUserMessageText: "",
    editingUserMessageCites: [],
    setEditingUserMessageText: vi.fn(),
    handleRemoveEditingUserMessageCite: vi.fn(),
    handleStartEditUserMessage: vi.fn(),
    handleCancelEditUserMessage: vi.fn(),
    handleResendEditedUserMessage: vi.fn(),
    handleCopyUserMessage: vi.fn(),
    };
  },
}));

vi.mock("./hooks/useConversationTrail", () => ({
  useConversationTrail: () => ({
    items: [],
    loading: false,
    error: null,
    retry: vi.fn(),
  }),
}));

describe("ChatContainerComponent wheel forwarding", () => {
  beforeEach(() => {
    mocks.chatContentRef.current = null;
    mocks.messageScrollBy.mockReset();
    mocks.regenerate.mockReset();
    mocks.conversationSendMessage.mockReset();
    mocks.conversationSendMessage.mockResolvedValue(true);
    mocks.getHistory.mockReset();
    mocks.mergeHistoryPage.mockReset();
    mocks.error.mockReset();
    mocks.latestChatInputProps = null;
    mocks.latestConversationOptions = null;
    mocks.latestUserEditOptions = null;
    mocks.messageList = [];
    mocks.isStreaming = false;
    mocks.canStopGeneration = false;
    mocks.loading = false;
    mocks.runtimeWaiting = false;
  });

  it("polls the PDF queue only after the server confirms the same client-generated ID", async () => {
    vi.useFakeTimers();
    mocks.listQueue.mockClear();
    const chat = (draft: boolean) => <ChatContainerComponent
      sessionId="pdf-client" modelSelectionDraft={draft} onOpenSSE={vi.fn()}
      parseErrorData={data => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()}
    />;
    const view = render(chat(true));
    try {
      await act(async () => { await vi.advanceTimersByTimeAsync(10000); });
      expect(mocks.listQueue).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole("button", { name: "send through container" }));
      expect(mocks.conversationSendMessage).toHaveBeenCalledOnce();
      mocks.isStreaming = true;
      view.rerender(chat(true));
      await act(async () => {
        expect(await mocks.latestChatInputProps.onSend({ text: "next message" })).toBe(false);
        await vi.advanceTimersByTimeAsync(3000);
      });
      expect(mocks.listQueue).not.toHaveBeenCalled();
      expect(mocks.conversationSendMessage).toHaveBeenCalledOnce();
      mocks.isStreaming = false;
      await act(async () => { view.rerender(chat(false)); });
      expect(mocks.listQueue).toHaveBeenCalledWith("pdf-client");
      await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
      expect(mocks.listQueue).toHaveBeenCalledTimes(2);
      view.rerender(chat(true));
      await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
      expect(mocks.listQueue).toHaveBeenCalledTimes(2);
    } finally {
      view.unmount();
      vi.useRealTimers();
    }
  });

  it('updates skill deposit counts live and excludes archived regeneration attempts', () => {
    mocks.messageList = [
      { role: "User", delta: "question" },
      { role: "Assistant", tool_call_turns: 10, archived_failure: true },
      { role: "Assistant", delta: "answer" },
    ];
    const props = { sessionId: "chat", setIsChatContent: vi.fn(), onOpenSSE: vi.fn(),
      parseErrorData: vi.fn(), setChatConfigFn: vi.fn() };
    const { rerender } = render(<ChatContainerComponent {...props} />);
    expect(mocks.latestChatInputProps.skillDepositStats).toEqual({ userTurns: 1, toolCallTurns: 0 });
    mocks.messageList = [...mocks.messageList.slice(0, -1), { role: "Assistant", tool_call_turns: 8 }];
    rerender(<ChatContainerComponent {...props} />);
    expect(mocks.latestChatInputProps.skillDepositStats).toEqual({ userTurns: 1, toolCallTurns: 8 });
    mocks.messageList = [...mocks.messageList.slice(0, -1), { role: "Assistant", tool_call_turns: 0 }];
    rerender(<ChatContainerComponent {...props} />);
    expect(mocks.latestChatInputProps.skillDepositStats).toEqual({ userTurns: 1, toolCallTurns: 0 });
  });

  it('restores the reading position when a hidden workflow conversation advanced', () => {
    const props = { sessionId: 'paper', setIsChatContent: vi.fn(), onOpenSSE: vi.fn(),
      parseErrorData: vi.fn(), setChatConfigFn: vi.fn() };
    const view = render(<ChatContainerComponent {...props} />);
    const list = screen.getByTestId('message-container');
    list.scrollTop = 160;
    view.rerender(<ChatContainerComponent {...props} paneHidden />);
    list.scrollTop = 390;
    view.rerender(<ChatContainerComponent {...props} />);
    expect(list.scrollTop).toBe(160);
  });

  it('passes workflow hand-off stop availability without pretending Chat is streaming', () => {
    mocks.canStopGeneration = true;
    render(<ChatContainerComponent sessionId="chat" setIsChatContent={vi.fn()} onOpenSSE={vi.fn()}
      parseErrorData={vi.fn()} setChatConfigFn={vi.fn()} />);
    expect(mocks.latestChatInputProps.canStopGeneration).toBe(true);
    expect(mocks.latestChatInputProps.isStreaming).toBe(false);
    expect(mocks.latestChatInputProps.onStopGeneration).toEqual(expect.any(Function));
  });

  it('counts cumulative tool turns once across steering segments while keeping other histories independent', () => {
    mocks.messageList = [
      { role: "User", delta: "question", history_id: "h" },
      { role: "Assistant", history_id: "steering-segment:h:a", original_history_id: "h", steering_segment: true, tool_call_turns: 2 },
      { role: "User", delta: "guide", history_id: "h", is_resumed: true },
      { role: "Assistant", history_id: "h", tool_call_turns: 5 },
      { role: "User", delta: "next question", history_id: "other" },
      { role: "Assistant", history_id: "other", tool_call_turns: 3 },
      { role: "Assistant", original_history_id: "h", tool_call_turns: 10, archived_failure: true },
    ];
    const props = { sessionId: "chat", setIsChatContent: vi.fn(), onOpenSSE: vi.fn(),
      parseErrorData: vi.fn(), setChatConfigFn: vi.fn() };
    const view = render(<ChatContainerComponent {...props} />);
    expect(mocks.latestChatInputProps.skillDepositStats).toEqual({ userTurns: 2, toolCallTurns: 8 });
    // A continuation starts empty while the already observed count remains.
    mocks.messageList = mocks.messageList.slice(0, 3).concat({ role: "Assistant", history_id: "h" });
    view.rerender(<ChatContainerComponent {...props} />);
    expect(mocks.latestChatInputProps.skillDepositStats).toEqual({ userTurns: 1, toolCallTurns: 2 });
  });

  it.each(['loading', 'isStreaming', 'runtimeWaiting'] as const)('guards workflow controls during %s without changing composer streaming', (phase) => {
    mocks[phase] = true;
    const props = { sessionId: 'conversation-1', onOpenSSE: vi.fn(), parseErrorData: (data: string) => data,
      setIsChatContent: vi.fn(), setChatConfigFn: vi.fn() };
    const view = render(<ChatContainerComponent {...props} />);
    expect(screen.getByTestId('message-container')).toHaveAttribute('data-chat-busy', 'true');
    expect(mocks.latestChatInputProps.isStreaming).toBe(phase === 'isStreaming');
    expect(mocks.latestChatInputProps.onStopGeneration).toEqual(expect.any(Function));
    mocks[phase] = false;
    view.rerender(<ChatContainerComponent {...props} />);
    expect(screen.getByTestId('message-container')).toHaveAttribute('data-chat-busy', 'false');
    expect(mocks.latestChatInputProps.isStreaming).toBe(false);
  });

  it("disables workspace controls for document previews but enables them for ordinary chats", () => {
    const view = render(<ChatContainerComponent onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} sessionId="pdf-preview" allowLocalWorkspace={false} />);
    expect(screen.getByTestId("model-fallback-notifications")).toBeInTheDocument();
    expect(mocks.latestChatInputProps.allowLocalWorkspace).toBe(false);
    view.rerender(<ChatContainerComponent onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} sessionId="conversation-1" />);
    expect(mocks.latestChatInputProps.allowLocalWorkspace).toBe(true);
  });

  it("passes the side-chat mention restriction to its composer", () => {
    render(<ChatContainerComponent sessionId="side-chat" allowMentions={false}
      onOpenSSE={vi.fn()} parseErrorData={(data) => data}
      setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} />);
    expect(mocks.latestChatInputProps.allowMentions).toBe(false);
  });

  it("fetches an anchored history window for an earlier navigation target", async () => {
    const history = [{ id: "old", query: "早期问题", result: "早期回答" }];
    mocks.getHistory.mockResolvedValue({ data: { history } });
    render(<ChatContainerComponent sessionId="conversation-1" onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} />);
    await act(async () => { expect(await mocks.latestTrailProps.onLocate("old")).toBe(true); });
    expect(mocks.getHistory).toHaveBeenCalledWith({ name: "conversation-1", anchorHistoryId: "old" });
    expect(mocks.mergeHistoryPage).toHaveBeenCalledWith("conversation-1", history);
  });

  it("ignores a navigation response after switching conversations", async () => {
    let complete!: (value: any) => void;
    mocks.getHistory.mockImplementation(() => new Promise((resolve) => { complete = resolve; }));
    const props = { onOpenSSE: vi.fn(), parseErrorData: (data: string) => data, setIsChatContent: vi.fn(), setChatConfigFn: vi.fn() };
    const view = render(<ChatContainerComponent {...props} sessionId="conversation-1" />);
    const pending = mocks.latestTrailProps.onLocate("old");
    view.rerender(<ChatContainerComponent {...props} sessionId="conversation-2" />);
    await act(async () => { complete({ data: { history: [{ id: "old" }] } }); expect(await pending).toBe(false); });
    expect(mocks.mergeHistoryPage).not.toHaveBeenCalled();
  });

  it("reports a failed history lookup without changing the transcript", async () => {
    mocks.getHistory.mockRejectedValue(new Error("offline"));
    render(<ChatContainerComponent sessionId="conversation-1" onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} />);
    await act(async () => { expect(await mocks.latestTrailProps.onLocate("old")).toBe(false); });
    expect(mocks.error).toHaveBeenCalledWith("chat.fork.historyLoadFailed");
    expect(mocks.mergeHistoryPage).not.toHaveBeenCalled();
  });

  it.each([false, true])("never reserves a reference panel, including legacy overlay=%s", (overlay) => {
    const { container } = render(<ChatContainerComponent
      onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()}
      setChatConfigFn={vi.fn()} conversationTrailEnabled={false} sourcePanelOverlay={overlay}
    />);
    fireEvent.click(screen.getByRole("button", { name: "open sources" }));
    expect(screen.queryByRole("complementary", { name: "references" })).toBeNull();
    expect(container.querySelector(".has-source-panel")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByTestId("message-container")).toBeInTheDocument();
  });

  it("does not scroll the conversation when the wheel starts inside the chat input", () => {
    const { container } = render(
      <ChatContainerComponent
        onOpenSSE={vi.fn()}
        parseErrorData={(data) => data}
        setIsChatContent={vi.fn()}
        setChatConfigFn={vi.fn()}
        conversationTrailEnabled={false}
      />,
    );

    const chatContainer = container.querySelector(".chat-chat-container");
    expect(chatContainer).not.toBeNull();

    fireEvent.wheel(chatContainer!, { deltaY: 120 });
    expect(mocks.messageScrollBy).toHaveBeenCalledWith({
      top: 120,
      behavior: "auto",
    });

    mocks.messageScrollBy.mockClear();
    fireEvent.wheel(screen.getByTestId("chat-input-top"), { deltaY: 120 });

    expect(mocks.messageScrollBy).not.toHaveBeenCalled();
  });

  it("shares the model-save lock with failed-message retry actions", () => {
    render(
      <ChatContainerComponent
        onOpenSSE={vi.fn()}
        parseErrorData={(data) => data}
        setIsChatContent={vi.fn()}
        setChatConfigFn={vi.fn()}
        conversationTrailEnabled={false}
      />,
    );

    const retry = screen.getByRole("button", { name: "retry failed message" });
    expect(retry).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: "begin model save" }));
    expect(mocks.latestConversationOptions.isModelSelectionSaving()).toBe(true);
    expect(retry).toBeDisabled();
    fireEvent.click(retry);
    expect(mocks.regenerate).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "finish model save" }));
    expect(mocks.latestConversationOptions.isModelSelectionSaving()).toBe(false);
    expect(retry).toBeEnabled();
    fireEvent.click(retry);
    expect(mocks.regenerate).toHaveBeenCalledOnce();
  });

  it("shares the workspace-save lock with every session execution entry point", async () => {
    render(
      <ChatContainerComponent
        onOpenSSE={vi.fn()}
        parseErrorData={(data) => data}
        setIsChatContent={vi.fn()}
        setChatConfigFn={vi.fn()}
        conversationTrailEnabled={false}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "begin workspace save" }));

    expect(mocks.latestConversationOptions.isWorkspacePermissionSaving()).toBe(true);
    expect(screen.getByRole("button", { name: "retry failed message" })).toBeDisabled();
    expect(mocks.latestUserEditOptions.canChat).toBe(false);
    expect(mocks.latestUserEditOptions.loading).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "retry failed message" }));
    fireEvent.click(screen.getByRole("button", { name: "send through container" }));
    expect(mocks.regenerate).not.toHaveBeenCalled();
    expect(mocks.conversationSendMessage).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "finish workspace save" }));
    expect(mocks.latestConversationOptions.isWorkspacePermissionSaving()).toBe(false);
    expect(screen.getByRole("button", { name: "retry failed message" })).toBeEnabled();
    expect(mocks.latestUserEditOptions.canChat).toBe(true);
    expect(mocks.latestUserEditOptions.loading).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "retry failed message" }));
    fireEvent.click(screen.getByRole("button", { name: "send through container" }));
    expect(mocks.regenerate).toHaveBeenCalledOnce();
    expect(mocks.conversationSendMessage).toHaveBeenCalledOnce();
  });
});


it("preserves a typed draft when clearing only citations imperatively", () => {
  const ref = createRef<ChatImperativeProps>();
  render(<ChatContainerComponent ref={ref} onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} />);
  act(() => ref.current?.prepareMessage({ text: "My unfinished question" }));
  expect(mocks.latestChatInputProps.value).toBe("My unfinished question");
  act(() => ref.current?.prepareMessage({ citeMessages: [] }));
  expect(mocks.latestChatInputProps.value).toBe("My unfinished question");
});

it("appends a failed quick explanation to an existing draft", () => {
  const ref = createRef<ChatImperativeProps>();
  render(<ChatContainerComponent ref={ref} onOpenSSE={vi.fn()} parseErrorData={(data) => data} setIsChatContent={vi.fn()} setChatConfigFn={vi.fn()} />);
  act(() => ref.current?.prepareMessage({ text: "My unfinished question" }));
  act(() => ref.current?.prepareMessage({ text: "Explain the selected text", citeMessage: "Selected text", appendCitations: true, appendText: true }));
  expect(mocks.latestChatInputProps.value).toBe("My unfinished question\n\nExplain the selected text");
});
