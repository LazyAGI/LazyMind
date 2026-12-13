import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { RoleTypes } from "@/modules/chat/constants/common";
import { buildChatMessageListFromHistory } from "@/modules/chat/utils/message";
import ChatMessageContent from "./ChatMessageContent";
import MessageList from "./MessageList";
import { rememberWorkflowMentionNames } from "@/modules/chat/store/workflowMentionNames";

const workflowFixture = vi.hoisted(() => ({ session: null as object | null, props: null as any, locale: "zh-CN" }));
beforeEach(() => { workflowFixture.session = null; workflowFixture.props = null; workflowFixture.locale = "zh-CN"; });

vi.mock("react-i18next", () => ({
  initReactI18next: {
    type: "3rdParty",
    init: () => undefined,
  },
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: workflowFixture.locale } }),
}));

vi.mock("@/modules/chat/store/workflowPanel", () => ({
  useWorkflowStore: () => workflowFixture.session,
}));

vi.mock("@/modules/chat/components/WorkflowPanel", () => ({
  WorkflowPanel: (props: any) => { workflowFixture.props = props; return null; },
}));

// Configuration polling is covered by ToolConfigurationCard's own tests.
vi.mock("@/modules/chat/components/ToolConfigurationCard", () => ({
  default: () => null,
}));

vi.mock("@/modules/knowledge/api/translation", async (importOriginal) => ({
  ...await importOriginal<typeof import("@/modules/knowledge/api/translation")>(),
  getTranslationStatus: vi.fn().mockResolvedValue(false),
}));

vi.mock("@/modules/identityAvatar", () => ({
  IdentityAvatar: () => null,
}));

vi.mock("@/modules/chat/components/MarkdownViewer", () => ({
  default: ({ children }: { children?: React.ReactNode }) => <span>{children}</span>,
}));

vi.mock("@/modules/chat/components/MailDraftCard", () => ({
  default: ({ draft, disabled }: { draft?: { subject?: string; draft_id?: string; status?: string }; disabled?: boolean }) => (
    <div>{draft?.subject || draft?.draft_id}<button disabled={disabled || draft?.status === "sent"}>Send {draft?.subject}</button></div>
  ),
}));

vi.mock("@/modules/chat/components/MailDraftCard/MailMailboxCard", () => ({
  default: ({ draft }: { draft?: { subject?: string; draft_id?: string } }) => (
    <div>Mailbox {draft?.subject || draft?.draft_id}</div>
  ),
}));

function selectMessageText(text: string) {
  const selected = screen.getByText(text);
  const range = document.createRange();
  range.selectNodeContents(selected);
  Object.defineProperty(range, "getClientRects", {
    value: () => [{ top: 80, left: 100, right: 220, width: 120, height: 20 }],
  });
  const selection = window.getSelection();
  selection?.removeAllRanges();
  selection?.addRange(range);
  fireEvent.mouseUp(selected);
}

describe("paper expansion progress", () => {
  const mentions = [{ type: "workflow", resource_id: "builtin:paper_expansion", display_name: "论文扩展" }];
  const query = "请以 Let's call advance_step 为检索词";
  const preview = "<tp>正在切换到步骤 **expand_and_screen**...</tp>";
  const privateReasoning = "Let's call advance_step for expand_and_screen.";
  const title = "Attention Is All You Need";
  const props = {
    sendMessage: vi.fn(), regenerate: vi.fn(), stopGeneration: vi.fn(), updateAssistantMessage: vi.fn(),
    renderText: (item: any) => <ChatMessageContent item={item} isThinkingCollapsed={() => false} onToggleThinkingCollapse={vi.fn()} />,
  };

  it.each(["stream", "history", "legacy"])("keeps the paper title and localized progress in %s", source => {
    const result = title + preview + "<trp>步骤已完成。</trp>清单已保存。";
    const messageList = source === "stream" ? [
      { role: RoleTypes.USER, delta: query, mentions },
      { role: RoleTypes.ASSISTANT, delta: title + "清单已保存。", raw_delta: result,
        model_output: { run_id: "run" }, reasoning_content: privateReasoning + preview },
    ] : buildChatMessageListFromHistory([{ id: "h", query, mentions, result, reasoning_content: privateReasoning,
      ...(source === "history" ? { model_output: { run_id: "run", call_index: 2, phase: "commit" } } : {}) }] as any);
    const { container } = render(<MessageList {...props} messageList={messageList} />);
    expect(container.querySelector('[data-chat-role="user"]')).toHaveTextContent(query);
    const assistant = container.querySelector('[data-chat-role="assistant"]')!;
    expect(assistant).toHaveTextContent(title);
    expect(assistant).toHaveTextContent("清单已保存。");
    expect(assistant).toHaveTextContent("paperTasks.expansionDepth.steps.search");
    expect(assistant).toHaveTextContent("步骤已完成。");
    expect(assistant).not.toHaveTextContent(/advance_step|expand_and_screen/);
  });

  it.each(["", "<tp>正在切换到步骤 **expand_and_"])("keeps stream reasoning private until a tool preview is complete (%j)", raw => {
    const { container } = render(<MessageList {...props} messageList={[
      { role: RoleTypes.USER, delta: query, mentions },
      { role: RoleTypes.ASSISTANT, delta: "", raw_delta: raw, reasoning_content: privateReasoning },
      { role: RoleTypes.USER, delta: "独立提问" },
      { role: RoleTypes.ASSISTANT, delta: "普通回复", reasoning_content: "ordinary reasoning" },
    ]} />);
    const replies = container.querySelectorAll('[data-chat-role="assistant"]');
    expect(replies[0]).not.toHaveTextContent(/advance_step|expand_and_/);
    expect(replies[1]).toHaveTextContent("ordinary reasoning");
  });
});

describe("automatic workflow turns", () => {
  it.each(["driver", "auto_continue"])("omits the %s prompt and keeps the reply and real user decisions", (source) => {
    const decision = "接受当前版本，继续生成";
    const records = [
      { id: "request", query: "制作四页 PPT", result: "正在生成大纲" },
      { id: "automatic", query: decision, synthetic_source: source, result: "已生成制作简报" },
      { id: "approval", query: decision, result: "PPT 已生成" },
    ];
    const { container } = render(<MessageList
      messageList={buildChatMessageListFromHistory(records, { reverseHistory: false })}
      sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()}
      updateAssistantMessage={vi.fn()} renderText={(item) => <span>{item.delta}</span>}
    />);
    expect(container.querySelector('[data-chat-role="user"][data-chat-history-id="automatic"]')).toBeNull();
    expect(screen.getAllByText(decision)).toHaveLength(1);
    expect(screen.getByText("已生成制作简报")).toBeInTheDocument();
    expect(screen.getByText("PPT 已生成")).toBeInTheDocument();
  });
});

describe("external workflow control notifications", () => {
  // Emitted by the Codex / WorkBuddy dispatcher, then imported with role=user.
  const notification = "[LazyMind action_id=test-action]\nLazyMind workflow mcp-test-session has a control notification. Call workflow.state first; the notification may be delayed. When control.continuation=continue and admission.can_begin=true, call workflow.step.begin for a ready step. Execute only a granted external step_contract and publish/submit using its execution_handle. If executor_host is lazymind, let Core execute it. After submission, use the returned state to continue. Yield when awaiting_user, awaiting_executor, draining, stopped, binding_required, completed, or failed; do not poll while waiting. A human step requires review AFTER execution. Do not assume this notification means a review was approved. Do not create a new workflow.";
  const props = {
    sendMessage: vi.fn(), regenerate: vi.fn(), stopGeneration: vi.fn(),
    renderText: (item: any) => <span>{item.delta}</span>, updateAssistantMessage: vi.fn(),
  };

  it.each(["history", "cached"])("hides the transport bubble but preserves replies and user requests (%s)", (source) => {
    const records = [
      { id: "request", query: "制作四页 PPT", result: "正在生成大纲" },
      { id: "continuation", query: notification, result: "PPT 已生成" },
      { id: "follow-up", query: "修改第二页", result: "已修改第二页" },
    ];
    const messages = source === "history"
      ? buildChatMessageListFromHistory(records, { reverseHistory: false })
      : records.flatMap(record => [
        { role: RoleTypes.USER, history_id: record.id, delta: record.query, display_delta: record.query },
        { role: RoleTypes.ASSISTANT, history_id: record.id, delta: record.result },
      ]);
    const view = render(<MessageList {...props} messageList={messages} />);
    expect(view.container).not.toHaveTextContent("[LazyMind action_id=");
    expect(view.container.querySelectorAll('[data-chat-role="user"]')).toHaveLength(2);
    expect(view.container.querySelector('[data-chat-history-id="continuation"][data-chat-role="assistant"]')).toHaveTextContent("PPT 已生成");
    expect(screen.getByText("制作四页 PPT")).toBeInTheDocument();
    expect(screen.getByText("修改第二页")).toBeInTheDocument();
    expect(screen.getByText("已修改第二页")).toBeInTheDocument();
    expect(messages).toHaveLength(6);
  });

  it("keeps a pending notification hidden when its reply is synced later", () => {
    const record = { id: "continuation", query: notification, external_user_only: true };
    const view = render(<MessageList {...props} messageList={buildChatMessageListFromHistory([record])} />);
    expect(view.container.querySelectorAll(".chat-item")).toHaveLength(0);
    view.rerender(<MessageList {...props} messageList={buildChatMessageListFromHistory([
      { ...record, external_user_only: false, result: "继续生成幻灯片" },
    ], { isGenerating: true })} />);
    expect(view.container.querySelectorAll('[data-chat-role="user"]')).toHaveLength(0);
    expect(screen.getByText("继续生成幻灯片")).toBeInTheDocument();
  });

  it.each([
    "请解释这条通知：\n" + notification,
    "```text\n" + notification + "\n```",
    "[LazyMind action_id=test-action]\n这是我想了解的 action_id",
    notification.replace("[LazyMind action_id=test-action]\n", ""),
  ])("preserves ordinary user messages that quote or discuss the protocol (%s)", (text) => {
    const view = render(<MessageList {...props} messageList={[
      { role: RoleTypes.USER, delta: text },
    ]} />);
    expect(view.container.querySelectorAll('[data-chat-role="user"]')).toHaveLength(1);
    expect(view.container).toHaveTextContent("LazyMind");
  });
});

describe("native workflow Chat control wiring", () => {
  it("hides only the empty old placeholder while accepted steering awaits its stream boundary", () => {
    const assistant = { role: RoleTypes.ASSISTANT, history_id: "h", delta: "", reasoning_content: "thinking" };
    const guide = { role: RoleTypes.USER, history_id: "h", delta: "只比较天津", steering_pending: true };
    const props = {
      sendMessage: vi.fn(), regenerate: vi.fn(), stopGeneration: vi.fn(),
      renderText: (item: any) => <span>{item.delta}</span>, updateAssistantMessage: vi.fn(),
    };
    const view = render(<MessageList {...props} messageList={[assistant, guide]} />);
    expect(view.container.querySelectorAll('[data-chat-role="assistant"]')).toHaveLength(0);
    expect(screen.getByText("只比较天津")).toBeInTheDocument();
    view.rerender(<MessageList {...props} messageList={[{ ...assistant, delta: "已生成的内容" }, guide]} />);
    expect(view.container.querySelectorAll('[data-chat-role="assistant"]')).toHaveLength(1);
    view.rerender(<MessageList {...props} messageList={[assistant]} />);
    expect(view.container.querySelectorAll('[data-chat-role="assistant"]')).toHaveLength(1);
    view.rerender(<MessageList {...props} messageList={[{ ...assistant, ask_pending: { ask_id: "ask" } }, guide]} />);
    expect(view.container.querySelectorAll('[data-chat-role="assistant"]')).toHaveLength(1);
  });

  it.each([false, true])("keeps the Chat stop callback separate from workflow controls (multi-answer: %s)", (multiAnswer) => {
    workflowFixture.session = { session_id: 'workflow' };
    const stop = vi.fn();
    const props = {
      sessionId: 'conversation',
      messageList: [{ role: RoleTypes.ASSISTANT, history_id: 'history', delta: '',
        ...(multiAnswer ? { answers: [
          { content: 'answer one', history_id: 'answer-one' },
          { content: 'answer two', history_id: 'answer-two' },
        ] } : {}) }],
      sendMessage: vi.fn(), regenerate: vi.fn(), stopGeneration: stop,
      renderText: () => null, updateAssistantMessage: vi.fn(),
    };
    const view = render(<MessageList {...props} chatBusy />);
    expect(workflowFixture.props.chatBusy).toBe(true);
    expect(workflowFixture.props.onStop).toBeUndefined();
    view.rerender(<MessageList {...props} />);
    expect(workflowFixture.props.chatBusy).toBe(false);
    expect(workflowFixture.props.onStop).toBeUndefined();
  });

  it('does not add workflow controls to an ordinary streaming Chat', () => {
    render(<MessageList messageList={[{ role: RoleTypes.ASSISTANT, delta: '' }]} sessionId='conversation'
      sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()} renderText={() => null}
      updateAssistantMessage={vi.fn()} chatBusy />);
    expect(workflowFixture.props).toBeNull();
  });
});

describe("MessageList resource references", () => {
  it.each([
    ["workflow", false], ["workflow", true],
    ["skill", false], ["skill", true],
    ["knowledge_base", false], ["knowledge_base", true],
    [undefined, false], [undefined, true],
  ])("keeps uploaded images previewable alongside %s references (history: %s)", async (type, fromHistory) => {
    const image = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=";
    const mentions = type ? [{ mention_id: "reference-1", type, resource_id: "resource-1", display_name: "Postcard" }] : [];
    const record = {
      id: "image-history", query: "Create a postcard", result: "",
      mentions,
      input: [
        { input_type: "text", text: "Create a postcard" },
        { input_type: "image", uri: "/uploads/landscape.png", input_base64: image, file_id: "image-1" },
        { input_type: "file", uri: "/uploads/notes.txt", file_id: "file-1" },
      ],
    };
    const messageList = fromHistory ? buildChatMessageListFromHistory([record] as any) : [{
      role: RoleTypes.USER, delta: record.query, mentions,
      images: [{ uid: "image-1", base64: image }], files: [{ uid: "file-1", name: "notes.txt" }],
    }];
    const view = render(<MessageList messageList={messageList} sendMessage={vi.fn()} regenerate={vi.fn()}
      stopGeneration={vi.fn()} updateAssistantMessage={vi.fn()} renderText={item => <ChatMessageContent
        item={item} isThinkingCollapsed={() => false} onToggleThinkingCollapse={vi.fn()} />} />);

    const thumbnails = view.container.querySelectorAll(".chat-user .chat-images-item img");
    expect(thumbnails).toHaveLength(1);
    expect(thumbnails[0]).toHaveAttribute("src", image);
    expect(screen.getAllByText("notes.txt")).toHaveLength(1);
    expect(screen.getByText(record.query)).toBeInTheDocument();
    if (type) expect(screen.getByRole("link", { name: /Postcard/ })).toBeInTheDocument();
    fireEvent.click(thumbnails[0]);
    await waitFor(() => expect(document.querySelector(".ant-image-preview-img")).toHaveAttribute("src", image));
  });

  it.each([
    ["document_directory", "近期进展", "项目资料", "/document-directories/resource-1", "book"],
    ["skill", "last30days-cn", "last30days-cn", "/memory-management/skills/resource-1", "thunderbolt"],
    ["workflow", "last30days-cn", "Last 30 Days Workflow", "/memory-management/workflows/resource-1", "appstore"],
    ["skill", "请汇总近期信息", "last30days-cn", "/memory-management/skills/resource-1", "thunderbolt"],
  ])("renders the persisted %s reference even when its name is not the question", (type, query, displayName, href, icon) => {
    const messages = buildChatMessageListFromHistory([{
      id: "referenced-history", query, result: "answer",
      mentions: [{ mention_id: "mention-1", type, resource_id: "resource-1", display_name: displayName }],
    }] as any);
    render(<MessageList messageList={messages} sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()}
      updateAssistantMessage={vi.fn()} renderText={item => <span>{item.delta}</span>} />);

    const reference = screen.getByRole("link", { name: new RegExp(displayName) });
    expect(reference).toHaveAttribute("href", href);
    expect(reference.querySelector(`[data-icon="${icon}"]`)).toBeInTheDocument();
    expect(screen.getByText(query)).toBeInTheDocument();
  });

  it.each([
    ["ppt-workflow", "AI PPT Planner", "AI PPT 规划与生成", "AI presentation planner"],
    ["paper-writing", "论文写作", "论文写作", "Paper Writing"],
  ])("localizes historical references to %s while retaining the original question and custom workflow", (id, saved, chinese, english) => {
    const ref = `builtin:${id}`;
    const customRef = `user:owner:${id}`;
    const question = `Use ${saved} alongside ${saved} today`;
    const custom = { workflow_ref: customRef, name: "My renamed workflow" };
    rememberWorkflowMentionNames("zh-CN", [{ workflow_ref: ref, name: chinese }, custom]);
    rememberWorkflowMentionNames("en-US", [{ workflow_ref: ref, name: english }, custom]);
    const mentions = [
      { mention_id: "official", resource_id: ref, start: question.indexOf(saved) },
      { mention_id: "custom", resource_id: customRef, start: question.lastIndexOf(saved) },
    ].map(mention => ({ ...mention, type: "workflow", display_name: saved, end: mention.start + saved.length }));
    const messages = buildChatMessageListFromHistory([{ id: "old", query: question, result: "answer", mentions }] as any);
    const props = { messageList: messages, sendMessage: vi.fn(), regenerate: vi.fn(), stopGeneration: vi.fn(),
      updateAssistantMessage: vi.fn(), renderText: (item: any) => <span>{item.delta}</span> };
    const view = render(<MessageList {...props} />);
    const userMessage = view.container.querySelector('[data-chat-role="user"]');
    expect(userMessage).toHaveTextContent(`Use ${chinese} alongside ${saved} today`);
    workflowFixture.locale = "en-US";
    view.rerender(<MessageList {...props} />);
    expect(userMessage).toHaveTextContent(`Use ${english} alongside ${saved} today`);
    expect(screen.getByRole("link", { name: new RegExp(english) })).toHaveAttribute("href", `/memory-management/workflows/builtin/${id}`);
    expect(screen.getByRole("link", { name: new RegExp(saved) })).toHaveAttribute("href", `/memory-management/workflows/${encodeURIComponent(customRef)}`);
  });

  it("does not infer a resource reference from ordinary message text", () => {
    render(<MessageList messageList={buildChatMessageListFromHistory([{ id: "plain-history", query: "last30days-cn", result: "answer" }])}
      sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()} updateAssistantMessage={vi.fn()}
      renderText={item => <span>{item.delta}</span>} />);
    expect(screen.getByText("last30days-cn")).toBeInTheDocument();
    expect(document.querySelector(".chat-history-mention")).toBeNull();
  });
});

describe("MessageList side chat selection", () => {
  it.each(["live", "history"])("keeps an unanswered composite question usable after a mail confirmation (%s)", (mode) => {
    const draft = { draft_id: "a", subject: "Mail A", status: "draft" };
    const composite = { ask_id: "question", mail_draft_only: false, mail_draft: draft,
      questions: [{ text: "Which date?", type: "text" }] };
    const receipt = { ask_id: "receipt", mail_draft_only: true, mail_draft: { ...draft, status: "sent" } };
    const messages = mode === "history" ? buildChatMessageListFromHistory([
      { id: "h2", query: "Confirm mail", ask_pending: receipt },
      { id: "h1", query: "Plan and mail", ask_pending: composite },
    ] as any) : [
      { role: RoleTypes.ASSISTANT, ask_pending: composite },
      { role: RoleTypes.USER, delta: "Confirm mail" },
      { role: RoleTypes.ASSISTANT, ask_pending: receipt },
    ];
    render(<MessageList messageList={messages} sendMessage={vi.fn()} regenerate={vi.fn()}
      stopGeneration={vi.fn()} renderText={() => null} updateAssistantMessage={vi.fn()} />);
    const answer = screen.getByPlaceholderText("chat.askCardInputPlaceholder");
    expect(answer).toBeEnabled();
    fireEvent.change(answer, { target: { value: "Friday" } });
    expect(screen.getByRole("button", { name: "chat.askCardSubmit" })).toBeEnabled();
    expect(screen.getAllByRole("button", { name: "Send Mail A" }).every(button => (button as HTMLButtonElement).disabled)).toBe(true);
  });

  it("only enables the latest copy of an unanswered composite question", () => {
    const composite = { ask_id: "question", mail_draft_only: false,
      mail_draft: { draft_id: "a", subject: "Mail A", status: "draft" },
      questions: [{ text: "Which date?", type: "text" }] };
    render(<MessageList messageList={[
      { role: RoleTypes.ASSISTANT, ask_pending: composite },
      { role: RoleTypes.ASSISTANT, ask_pending: composite },
    ]} sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()}
      renderText={() => null} updateAssistantMessage={vi.fn()} />);
    const answers = screen.getAllByPlaceholderText("chat.askCardInputPlaceholder");
    expect(answers[0]).toBeDisabled();
    expect(answers[1]).toBeEnabled();
  });

  it("disables a superseded preview after history reload without blocking sibling drafts", () => {
    const pending = (draft_id: string, subject: string, status = "draft") => ({ draft_id, subject, status });
    render(<MessageList messageList={[
      { role: RoleTypes.ASSISTANT, ask_pending: { ask_id: "old", mail_drafts: [pending("a", "Old A"), pending("b", "Other B")] } },
      { role: RoleTypes.USER, delta: "Confirmed A" },
      { role: RoleTypes.ASSISTANT, ask_pending: { ask_id: "new", mail_draft: pending("a", "Sent A", "sent") } },
    ]} sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()} renderText={() => null} updateAssistantMessage={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Send Old A" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Send Sent A" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Send Other B" })).toBeEnabled();
  });
  it("shows only the latest duplicate mailbox picker while preserving distinct drafts", () => {
    const picker = (draft_id: string, subject: string) => ({
      ask_id: `ask-${draft_id}`,
      mail_draft: {
        draft_id,
        status: "needs_mailbox",
        to: "team@example.com",
        subject,
        body: "Same body",
        mailboxes: [{ email: "sender@example.com", provider: "qqmail" }],
      },
    });
    render(<MessageList messageList={[
      { role: RoleTypes.ASSISTANT, ask_pending: picker("old", "Repeated") },
      { role: RoleTypes.ASSISTANT, ask_pending: picker("different", "Distinct") },
      { role: RoleTypes.ASSISTANT, ask_pending: picker("latest", "Repeated") },
    ]} sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()}
      renderText={() => null} updateAssistantMessage={vi.fn()} />);

    expect(screen.getAllByText("Mailbox Repeated")).toHaveLength(1);
    expect(screen.getByText("Mailbox Distinct")).toBeVisible();
  });
  it("removes the entire failed reply on retry and shows a new failure if retry fails", () => {
    const failed = {
      result: "old partial reply",
      run_id: "failed-run-1",
      run_status: "failed" as const,
      run_terminal: {
        status: "failed" as const, reason: "model_failure" as const, code: "transport_error", partial_output: true,
      },
    };
    const record = { id: "history-1", query: "question", ...failed };
    const props = {
      sendMessage: vi.fn(), stopGeneration: vi.fn(), updateAssistantMessage: vi.fn(),
      renderText: (item: any) => <span>{item.delta}</span>,
    };
    const retry = vi.fn(() => {
      rerender(<MessageList {...props} regenerate={retry} messageList={buildChatMessageListFromHistory([
        { ...record, result: "", run_status: undefined, run_terminal: undefined, failed_attempts: [failed] },
      ])} />);
    });
    const { rerender } = render(<MessageList {...props} regenerate={retry}
      messageList={buildChatMessageListFromHistory([record])} />);
    expect(screen.getByText("old partial reply")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "chat.tryAgain" }));
    expect(retry).toHaveBeenCalledOnce();
    expect(screen.queryByText("old partial reply")).not.toBeInTheDocument();
    expect(screen.queryByText("chat.runStatus.failed")).not.toBeInTheDocument();

    rerender(<MessageList {...props} regenerate={retry} messageList={buildChatMessageListFromHistory([
      { ...record, result: "new partial reply", run_id: "failed-run-2", failed_attempts: [failed] },
    ])} />);
    expect(screen.queryByText("old partial reply")).not.toBeInTheDocument();
    expect(screen.getByText("new partial reply")).toBeInTheDocument();
    expect(screen.getAllByText("chat.runStatus.failed")).toHaveLength(1);
  });

  it("hides retried failures restored from history while preserving attachments and the latest reply", async () => {
    const onOpenSideChat = vi.fn();
    const onCiteMessage = vi.fn();
    const messageList = buildChatMessageListFromHistory([
      {
        id: "history-1",
        query: "explain this report",
        input: [
          { input_type: "text", text: "explain this report" },
          { input_type: "file", uri: "/uploads/report.pdf", file_id: "file-1" },
        ],
        result: "latest answer",
        failed_attempts: [
          {
            result: "failed partial answer",
            run_id: "failed-run-1",
            run_status: "failed" as const,
            run_terminal: {
              status: "failed",
              reason: "model_failure" as const,
              code: "rate_limited",
              partial_output: true,
            },
          },
        ],
      },
    ]);

    render(
      <MessageList
        messageList={messageList}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        stopGeneration={vi.fn()}
        renderText={(item) => (
          <ChatMessageContent
            item={item}
            isThinkingCollapsed={() => false}
            onToggleThinkingCollapse={vi.fn()}
          />
        )}
        updateAssistantMessage={vi.fn()}
        onCiteMessage={onCiteMessage}
        onOpenSideChat={onOpenSideChat}
      />,
    );

    expect(screen.getByText("explain this report")).toBeInTheDocument();
    expect(screen.getByText("report.pdf")).toBeInTheDocument();
    expect(screen.queryByText("failed partial answer")).not.toBeInTheDocument();
    expect(screen.queryByText("chat.runStatus.failed")).not.toBeInTheDocument();
    expect(document.querySelector('[data-chat-history-id="history-1:failed:failed-run-1"]')).toBeNull();
    expect(onOpenSideChat).not.toHaveBeenCalled();

    await act(async () => { selectMessageText("latest answer"); });
    fireEvent.click(
      screen.getByRole("button", { name: "chat.sideChat.askFromSelection" }),
    );
    expect(onOpenSideChat).toHaveBeenCalledOnce();
    expect(onOpenSideChat).toHaveBeenCalledWith({
      selectedText: "latest answer",
      historyId: "history-1",
      sequence: undefined,
    });
  });
});

describe("MessageList capability configuration precedence", () => {
  const assistantWithAsk = {
    role: "assistant",
    delta: "",
    ask_pending: {
      ask_id: "redundant-ask",
      title: "缺少文生图模型",
      questions: [{
        text: "文生图模型还没配置，你希望怎么处理？",
        type: "single",
        choices: ["我去配置"],
      }],
    },
  };

  const renderMessages = (suppressAskPending: boolean) => render(
    <MessageList
      messageList={[assistantWithAsk]}
      suppressAskPending={suppressAskPending}
      capabilityConfigCard={<div>配置文生图模型</div>}
      sendMessage={vi.fn()}
      regenerate={vi.fn()}
      stopGeneration={vi.fn()}
      renderText={() => null}
      updateAssistantMessage={vi.fn()}
    />,
  );

  it("hides a redundant Ask card while capability configuration is required", () => {
    renderMessages(true);

    expect(screen.getByText("配置文生图模型")).toBeInTheDocument();
    expect(screen.queryByText("文生图模型还没配置，你希望怎么处理？"))
      .not.toBeInTheDocument();
  });

  it("keeps a mail confirmation card while capability configuration is required", () => {
    render(
      <MessageList
        messageList={[{
          role: RoleTypes.ASSISTANT,
          delta: "preview",
          ask_pending: {
            ask_id: "mail-ask",
            mail_draft: { draft_id: "draft_1", subject: "send preview", status: "draft" },
          },
        }]}
        suppressAskPending
        capabilityConfigCard={<div>配置文生图模型</div>}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        stopGeneration={vi.fn()}
        renderText={() => null}
        updateAssistantMessage={vi.fn()}
      />,
    );

    expect(screen.getByText("send preview")).toBeInTheDocument();
  });
});

describe("MessageList render isolation", () => {
  it("keeps later messages when one assistant reply throws", () => {
    const errorSpy = vi.spyOn(console, "error").mockImplementation(() => undefined);
    render(
      <MessageList
        messageList={[
          { role: RoleTypes.ASSISTANT, delta: "explode table", id: "broken" },
          { role: RoleTypes.ASSISTANT, delta: "still here", id: "ok" },
        ]}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        stopGeneration={vi.fn()}
        renderText={(item) => {
          if (String(item.delta || "").includes("explode")) {
            throw new Error("bad table");
          }
          return <span>{item.delta}</span>;
        }}
        updateAssistantMessage={vi.fn()}
      />,
    );

    expect(screen.getByText("chat.messageRenderFailed")).toBeInTheDocument();
    expect(screen.getByText("still here")).toBeInTheDocument();
    errorSpy.mockRestore();
  });
});
