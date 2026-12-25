import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from "vitest";
import { message } from "antd";

import {
  ChatConversationsResponseFinishReasonEnum,
} from "@/api/generated/chatbot-client";
import { useTaskCenterStore } from "@/modules/chat/store/taskCenter";
import { axiosInstance } from "@/components/request";
import { buildChatMessageListFromHistory } from "@/modules/chat/utils/message";
import type { ChatModelSwitchRecord } from "@/api/generated/core-client";
import enUS from "@/i18n/locales/en-US";
import zhCN from "@/i18n/locales/zh-CN";
import { getTranslationServiceStatus, translateSelectionText } from "@/modules/knowledge/api/translation";
import AssistantMessage, { ChatSourcePanel, externalProviderDisplayName } from "./index";
import EnvInputCard, { type EnvironmentInputResult } from "../EnvInputCard";
import MessageList from "../newChatContainer/components/MessageList";
import { RoleTypes } from "@/modules/chat/constants/common";
import { askDraftStore } from "@/modules/chat/store/askAnswerDraft";

// AntD's static messages mount outside RTL's root. Flush their destruction while
// jsdom still exists so delayed notice timers cannot update a disposed window.
afterEach(async () => {
  cleanup();
  askDraftStore.clear();
  sessionStorage.clear();
  await act(async () => { message.destroy(); });
});

describe("external execution identity", () => {
  it.each([
    { provider: "codex", name: "Codex", multiple: false },
    { provider: "codex", name: "Codex", multiple: true },
    { provider: "deepseek-harness", name: "DeepSeek Harness", multiple: false },
    { provider: "deepseek-harness", name: "DeepSeek Harness", multiple: true },
  ])("shows the $name executor and its reported model (multiple answers: $multiple)", ({ provider, name, multiple }) => {
    const item = {
      role: "assistant", delta: "answer",
      model_route: { mode: "fixed", provider_name: "OpenAI", model_name: "qwen38-27b", reason: "fixed" },
      execution: { provider, status: "running", run_id: "external-run", history_id: "external-history",
        workflows: [], invocation: { total: 0, tools: [] }, recovery_count: 0 },
      ...(multiple ? { answers: [{ content: "first" }, { content: "second" }] } : {}),
    };
    const props = { index: 0, length: 1, sendMessage: vi.fn(), regenerate: vi.fn(),
      stopGeneration: vi.fn(), renderText: () => null, updateMessage: vi.fn() };
    const { rerender } = render(<AssistantMessage {...props} item={item} />);
    expect(screen.getByText(name)).toBeVisible();
    expect(screen.queryByText(/qwen38-27b/)).not.toBeInTheDocument();
    rerender(<AssistantMessage {...props} item={{ ...item, execution: { ...item.execution, status: "completed", model: "reported-model" } }} />);
    expect(screen.getByText(`${name} · reported-model`)).toBeVisible();
    expect(screen.getByText("chat.executionStatus.completed")).toBeVisible();
    expect(screen.queryByText("chat.executionStatus.running")).not.toBeInTheDocument();
    expect(screen.queryByText(/qwen38-27b/)).not.toBeInTheDocument();
  });
});

describe("workflow questions after history reload", () => {
  it.each([
    ["question-chat", "owner", false, false, true],
    ["question-chat", "unrelated", false, false, false],
    ["unbound-chat", "owner", false, false, false],
    ["question-chat", "owner", true, false, false],
    ["question-chat", "owner", false, true, false],
  ] as const)("checks session %s, history %s, answered %s, superseded %s", (sessionId, id, answered, later, expected) => {
    const messages = buildChatMessageListFromHistory([{
      id, query: "制作演示文稿", result: "请补充素材", ask_answered: answered,
      ask_pending: { ask_id: "materials", questions: [{ id: "q1", type: "text", text: "还有哪些素材？", choices: [] }] },
    }]);
    render(<AssistantMessage sessionId={sessionId} item={messages[1]} index={1} length={2}
      hasLaterUserMessage={later} sendMessage={vi.fn()} regenerate={vi.fn()} regenerateDisabled={false}
      stopGeneration={vi.fn()} updateMessage={vi.fn()} renderText={() => null} />);
    expect(screen.getByTestId("workflow-question")).toHaveTextContent(String(expected));
  });
});

describe("mail draft lifecycle", () => {
  const draft = { draft_id: "mail-one", revision: 1, status: "draft", to: ["test@example.com"],
    subject: "Mail receipt", body: "Review body", attachments: ["report.pdf"] };
  const ask = { ask_id: "mail-ask", questions: [{ text: "Legacy mail confirmation", type: "boolean", choices: ["Yes", "No"] }], mail_draft: draft };
  function setup(item: any, sendMessage = vi.fn().mockResolvedValue(true)) {
    const props = { index: 0, length: 1, sendMessage, regenerate: vi.fn(), regenerateDisabled: false,
      stopGeneration: vi.fn(), renderText: () => null };
    function Harness() {
      const [current, setCurrent] = useState(item);
      return <AssistantMessage {...props} item={current} updateMessage={setCurrent} />;
    }
    render(<Harness />);
    return sendMessage;
  }
  it("keeps the edited card after confirmation without falling through to AskCard", async () => {
    const send = setup({ role: "assistant", ask_pending: ask });
    fireEvent.change(screen.getByRole("textbox", { name: "chat.mailDraft.subject" }), { target: { value: "Edited subject" } });
    fireEvent.click(screen.getByRole("button", { name: "chat.mailDraft.confirmSend" }));
    await waitFor(() => expect(send).toHaveBeenCalledOnce());
    await waitFor(() => expect(screen.queryByRole("button", { name: "chat.mailDraft.confirmSend" })).not.toBeInTheDocument());
    expect(screen.getByText("Edited subject")).toBeVisible();
    expect(screen.getByText("report.pdf")).toBeVisible();
    expect(screen.queryByText("Legacy mail confirmation")).not.toBeInTheDocument();
  });
  it("shows a sent receipt and attachments restored from history", () => {
    setup({ role: "assistant", ask_pending: { ...ask, mail_draft: { ...draft, status: "sent", sent_at: "2026-09-29T10:00:00Z" } } });
    expect(screen.getByText("Mail receipt")).toBeVisible();
    expect(screen.getByText("report.pdf")).toBeVisible();
    expect(screen.queryByRole("button", { name: "chat.mailDraft.confirmSend" })).not.toBeInTheDocument();
    expect(screen.queryByText("Legacy mail confirmation")).not.toBeInTheDocument();
  });
  it("shows an independent ordinary question alongside a mail receipt", () => {
    setup({ role: "assistant", ask_pending: { ...ask, mail_draft_only: false, mail_draft: { ...draft, status: "sent" } } });
    expect(screen.getByText("Mail receipt")).toBeVisible();
    expect(screen.getByText("Legacy mail confirmation")).toBeVisible();
  });
  it("keeps sibling drafts usable after one is confirmed", async () => {
    const send = setup({ role: "assistant", ask_pending: { ...ask, mail_drafts: [draft, { ...draft, draft_id: "mail-two", subject: "Second mail" }] } });
    fireEvent.click(screen.getAllByRole("button", { name: "chat.mailDraft.confirmSend" })[0]);
    await waitFor(() => expect(screen.getAllByRole("button", { name: "chat.mailDraft.confirmSend" })).toHaveLength(1));
    expect(screen.getByText("Mail receipt")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "chat.mailDraft.confirmSend" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
    expect(send.mock.calls[1][2].mail_draft_confirm_id).toBe("mail-two");
  });
  it("does not replace a newer receipt when submission acknowledgement arrives late", async () => {
    let resolve!: (started: boolean) => void;
    let deliver!: () => void;
    function Harness() {
      const [item, setItem] = useState<any>({ role: "assistant", ask_pending: ask });
      deliver = () => setItem({ role: "assistant", ask_pending: { ...ask, ask_id: "sent-receipt", mail_draft: { ...draft, status: "sent", subject: "Latest receipt" } } });
      return <AssistantMessage item={item} index={0} length={1}
        sendMessage={() => new Promise<boolean>((done) => { resolve = done; })} regenerate={vi.fn()}
        stopGeneration={vi.fn()} renderText={() => null} updateMessage={setItem} />;
    }
    render(<Harness />);
    fireEvent.click(screen.getByRole("button", { name: "chat.mailDraft.confirmSend" }));
    act(() => deliver());
    await act(async () => { resolve(true); });
    expect(screen.getByText("Latest receipt")).toBeVisible();
    expect(screen.queryByText("Mail receipt")).not.toBeInTheDocument();
  });
  it.each([1, 2])("keeps a newer failed composite receipt retryable after a late acknowledgement (revision %s)", async (revision) => {
    let resolve!: (started: boolean) => void;
    let deliver!: () => void;
    const composite = { ...ask, ask_id: "ordinary-question", mail_draft_only: false };
    function Harness() {
      const [item, setItem] = useState<any>({ role: "assistant", ask_pending: composite });
      deliver = () => setItem({ role: "assistant", ask_pending: { ...composite,
        mail_draft: { ...draft, revision, status: "failed", last_error: "SMTP rejected" },
      } });
      return <AssistantMessage item={item} index={0} length={1}
        sendMessage={() => new Promise<boolean>((done) => { resolve = done; })}
        regenerate={vi.fn()} stopGeneration={vi.fn()} renderText={() => null} updateMessage={setItem} />;
    }
    render(<Harness />);
    fireEvent.click(screen.getByRole("button", { name: "chat.mailDraft.confirmSend" }));
    act(() => deliver());
    await act(async () => { resolve(true); });
    expect(screen.getByRole("button", { name: "chat.mailDraft.resend" })).toBeEnabled();
    expect(screen.getByText("SMTP rejected")).toBeVisible();
    expect(screen.getByText("Legacy mail confirmation")).toBeVisible();
  });
});

vi.mock("react-i18next", () => ({
  initReactI18next: {
    type: "3rdParty",
    init: () => undefined,
  },
  useTranslation: () => ({ t: (key: string, values?: { model?: string }) => values?.model ? `${key}: ${values.model}` : key, i18n: { language: "en-US" } }),
}));

vi.mock("@/modules/chat/store/workflowPanel", () => ({
  useWorkflowStore: (select: (state: unknown) => unknown) => select({
    sessionByConversation: { "question-chat": { projection: { display: { chat_history_id: "owner" } } },
      "unbound-chat": { projection: { display: {} } } },
  }),
}));

vi.mock("@/modules/chat/components/WorkflowPanel", () => ({
  WorkflowPanel: ({ pendingChatQuestion }: { pendingChatQuestion?: boolean }) =>
    <span data-testid="workflow-question">{String(pendingChatQuestion)}</span>,
}));

vi.mock("@/modules/identityAvatar", () => ({
  IdentityAvatar: () => null,
}));

vi.mock("@/modules/knowledge/api/translation", () => ({
  getTranslationStatus: vi.fn().mockResolvedValue(true),
  getTranslationServiceStatus: vi.fn().mockResolvedValue({ configured: true, provider: "DeepL", document_supported: true }),
  isSingleEnglishWord: (text:string) => /^[A-Za-z]+$/.test(text),
  translateSelectionText: vi.fn().mockResolvedValue({
    translated_text: "已翻译内容",
    source: "en",
    target: "zh",
  }),
}));

const exportApi = vi.hoisted(() => ({ create: vi.fn(), select: vi.fn() }));
vi.mock("@/modules/chat/utils/request", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/modules/chat/utils/request")>();
  return {
    ...actual,
    TaskServiceApi: () => ({ ...actual.TaskServiceApi(), createConversationArtifact: exportApi.create }),
    ChatServiceApi: () => ({ ...actual.ChatServiceApi(), conversationServiceSetChatHistory: exportApi.select }),
  };
});

describe("dual answer exports", () => {
  function setup(secondHasExports = true, withCitations = false) {
    exportApi.create.mockReset().mockImplementation(async (_conversation, request) => ({ data: {
      artifact_id: request.export_id, history_id: request.history_id, filename: request.filename,
      content_type: "text", value: { text: request.content, chat_export: true },
    } }));
    exportApi.select.mockReset().mockResolvedValue({});
    useTaskCenterStore.setState({ artifactsByConversation: { dual: [] }, loadConversationArtifacts: vi.fn(async () => {}) });
    const answers = [
      { index: 0, history_id: "first-history", content: "Afirst!", exports: [
        { index: 0, export_id: "first-export", filename: "first.md", title: "First", start: 1, end: 6, content_type: "text/markdown" },
      ] },
      { index: 1, history_id: "second-history", content: "BBsecond!!", exports: secondHasExports ? [
        { index: 0, export_id: "second-export", filename: "second.md", title: "Second", start: 2, end: 8, content_type: "text/markdown" },
      ] : undefined },
    ];
    if (withCitations) {
      answers.forEach((answer, index) => {
        answer.content = `正文[1](#source-1.1)`;
        answer.exports![0].start = 0;
        answer.exports![0].end = answer.content.length;
        Object.assign(answer, { sources: [{ citation_id: "1.1", source_type: "external", title: `来源${index}`, url: `https://example.com/answer-${index}` }] });
      });
    }
    const updated = vi.fn();
    function Harness() {
      const [item, setItem] = useState<any>({ role: "assistant", delta: answers[0].content,
        history_id: answers[0].history_id, exports: answers[0].exports, answers, run_status: "completed" });
      return <AssistantMessage item={item} sessionId="dual" index={0} length={1} isLatestDualAnswer
        sendMessage={vi.fn()} regenerate={vi.fn()} regenerateDisabled={false} stopGeneration={vi.fn()}
        renderText={(message: any) => <div>{message.delta}</div>}
        updateMessage={(next: any) => { updated(next); setItem({ ...next }); }} />;
    }
    render(<Harness />);
    return updated;
  }

  const firstRequest = { history_id: "first-history", export_id: "first-export", filename: "first.md", content_type: "text/markdown", content: "first" };
  const secondRequest = { history_id: "second-history", export_id: "second-export", filename: "second.md", content_type: "text/markdown", content: "second" };

  it("saves each candidate with its own body and metadata", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "chat.exportSave · first.md" }));
    await screen.findByRole("dialog");
    expect(exportApi.create).toHaveBeenNthCalledWith(1, "dual", firstRequest);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", { name: "chat.exportSave · second.md" }));
    await screen.findByRole("dialog");
    expect(exportApi.create).toHaveBeenNthCalledWith(2, "dual", secondRequest);
    expect(exportApi.create).toHaveBeenCalledTimes(2);
  });

  it("saves the second answer after selecting it and synchronizing exports", async () => {
    const updated = setup();
    fireEvent.click(screen.getByRole("radio", { name: "DeepSeek" }));
    await waitFor(() => expect(updated).toHaveBeenCalled());
    expect(updated.mock.calls[0][0].exports[0].export_id).toBe("second-export");
    expect(exportApi.select).toHaveBeenCalledWith({ setChatHistoryRequest: {
      deleted_history_id: "first-history", set_history_id: "second-history",
    } });
    fireEvent.click(screen.getByRole("button", { name: "chat.exportSave · second.md" }));
    await screen.findByRole("dialog");
    expect(exportApi.create).toHaveBeenCalledTimes(1);
    expect(exportApi.create).toHaveBeenCalledWith("dual", secondRequest);
    expect(screen.queryByRole("button", { name: "chat.exportSave · first.md" })).not.toBeInTheDocument();
  });

  it("uses only the selected second answer's source for identical citation IDs", async () => {
    const updated = setup(true, true);
    fireEvent.click(screen.getByRole("radio", { name: "DeepSeek" }));
    await waitFor(() => expect(updated).toHaveBeenCalled());
    fireEvent.click(screen.getByRole("button", { name: "chat.exportSave · second.md" }));
    await screen.findByRole("dialog");
    const request = exportApi.create.mock.calls[0][1];
    expect(request.history_id).toBe("second-history");
    expect(request.content).toContain("https://example.com/answer-1");
    expect(request.content).not.toContain("https://example.com/answer-0");
  });

  it("clears old exports when the selected answer has none", async () => {
    const updated = setup(false);
    fireEvent.click(screen.getByRole("radio", { name: "DeepSeek" }));
    await waitFor(() => expect(updated).toHaveBeenCalled());
    expect(updated.mock.calls[0][0].exports).toEqual([]);
    expect(screen.queryByRole("button", { name: /chat.exportSave/ })).not.toBeInTheDocument();
    expect(exportApi.create).not.toHaveBeenCalled();
  });
});

describe("AssistantMessage cancellation", () => {
  it("places the saved export beside copy and the artifact panel in the completed message toolbar", () => {
    useTaskCenterStore.setState({
      artifactsByConversation: { "export-toolbar": [{
        artifact_id: "export-1", history_id: "export-history", filename: "plan.md",
        content_type: "text", value: { text: "plan" },
      } as any] },
      loadConversationArtifacts: vi.fn(async () => {}),
    });
    render(<AssistantMessage
      item={{ role: "assistant", delta: "plan", history_id: "export-history", run_status: "completed",
        exports: [{ export_id: "export-1", filename: "plan.md", title: "Plan", start: 0, end: 4, content_type: "text/markdown" }] }}
      sessionId="export-toolbar" index={0} length={1} sendMessage={vi.fn()}
      regenerate={vi.fn()} regenerateDisabled={false} stopGeneration={vi.fn()}
      renderText={() => <div>plan</div>} updateMessage={vi.fn()}
    />);
    const action = screen.getByRole("button", { name: "chat.exportView · plan.md" });
    const toolbar = action.closest(".chat-assistant-msg-tool-actions") as HTMLElement;
    expect(toolbar).not.toBeNull();
    expect(within(toolbar).getByRole("img", { name: "copy" })).toBeInTheDocument();
    expect(within(toolbar).getByRole("img", { name: "file-text" })).toBeInTheDocument();
    fireEvent.click(action);
    expect(screen.getByRole("dialog")).toBeVisible();
  });

  it.each(["model_config_unavailable", "model_context_not_fit"])("does not expose model switch details in a live answer (%s)", (reasonCode) => {
    const item = { role: "assistant", delta: "answer", finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
      model_switches: [{ event_id: "initial-switch", switch_index: 1, reason_code: reasonCode, context_compacted: false,
        from_max_input_tokens: null, to_max_input_tokens: null,
        from: { source: "own", candidate_id: "own:a", model_id: "a", model_name: "Old model", provider_group_id: "a" },
        to: { source: "own", candidate_id: "own:b", model_id: "b", model_name: "New model", provider_group_id: "b" } }] };
    render(<AssistantMessage item={item} index={0} length={1} sendMessage={vi.fn()} regenerate={vi.fn()}
      stopGeneration={vi.fn()} renderText={() => <span>answer</span>} updateMessage={vi.fn()} />);
    expect(screen.getByText("answer")).toBeVisible();
    expect(screen.queryByText("chat.modelFallbackHistory")).not.toBeInTheDocument();
    expect(screen.queryByText(/Old model|New model/)).not.toBeInTheDocument();
  });

  it.each([false, true])("keeps restored model switch data without showing it in the conversation (%s)", (compacted) => {
    const record: ChatModelSwitchRecord = { event_id: "short-window", switch_index: 1,
      reason_code: "rate_limited", context_compacted: compacted,
      from_max_input_tokens: 131072, to_max_input_tokens: 65536,
      from: { source: "own", candidate_id: "own:a", model_id: "a", model_name: "Old model", provider_group_id: "a" },
      to: { source: "own", candidate_id: "own:b", model_id: "b", model_name: "New model", provider_group_id: "b" } };
    const history = buildChatMessageListFromHistory([{ id: "short-history", query: "task", result: "answer", model_switches: [record] }]);
    expect(history[1].model_switches).toEqual([record]);
    render(<AssistantMessage item={history[1]} index={1} length={2} sendMessage={vi.fn()} regenerate={vi.fn()}
      stopGeneration={vi.fn()} renderText={() => <span>answer</span>} updateMessage={vi.fn()} />);
    expect(screen.queryByText("chat.modelFallbackHistory")).not.toBeInTheDocument();
    expect(screen.queryByText(/Old model|New model/)).not.toBeInTheDocument();
  });

  it.each(["", "保留下来的正文"])("reports retained content according to the visible answer after rollback (%s)", (body) => {
    render(<AssistantMessage item={{ role: "assistant", delta: body, reasoning_content: "正在分析用户意图，请稍后",
      history_id: "rolled-back", run_status: "failed", model_output: { run_id: "run", call_index: 1, phase: "rollback" },
      run_terminal: { status: "failed", reason: "model_failure", code: "rate_limited", partial_output: true } }}
      index={0} length={1} sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()}
      renderText={() => <span>{body}</span>} updateMessage={vi.fn()} />);
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent(body ? "chat.runStatus.partialOutput" : "chat.runStatus.noOutput");
    if (!body) expect(alert).not.toHaveTextContent("chat.runStatus.partialOutput");
  });

  it.each([
    "initial_selection",
    "model_unavailable",
    "session_sticky",
    "retry_same_model",
    "fixed",
    "simple_task",
    "complex_task",
    "long_context",
    "default_balanced",
    "model_fallback",
  ] as const)("shows the actual model and the %s routing reason", async (reason) => {
    expect(enUS.chat.modelRouteReason[reason]).toBeTruthy();
    expect(zhCN.chat.modelRouteReason[reason]).toBeTruthy();
    render(
      <AssistantMessage
        item={{
          role: "assistant",
          delta: "answer",
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
          model_route: {
            mode: reason === "fixed" ? "fixed" : "auto",
            provider_name: "Fast",
            model_name: "fast-free",
            reason,
          },
        }}
        index={0}
        length={1}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        regenerateDisabled={false}
        stopGeneration={vi.fn()}
        renderText={() => null}
        updateMessage={vi.fn()}
      />,
    );

    const summary = screen.getByLabelText(
      `${reason === "fixed" ? "chat.modelRouteFixedLabel" : "chat.modelRouteAutoLabel"}: Fast · fast-free`,
    );
    expect(summary).toBeInTheDocument();
    fireEvent.mouseOver(summary);
    expect(
      await screen.findByText(`chat.modelRouteReason.${reason}`),
    ).toBeInTheDocument();
  });

  it("offers regeneration after the user stops generation", () => {
    const regenerate = vi.fn();

    render(
      <AssistantMessage
        item={{
          role: "assistant",
          delta: "partial answer",
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
          run_status: "cancelled",
          run_terminal: {
            status: "cancelled",
            reason: "user_cancelled",
            partial_output: true,
          },
        }}
        index={0}
        length={1}
        sendMessage={vi.fn()}
        regenerate={regenerate}
        regenerateDisabled={false}
        stopGeneration={vi.fn()}
        renderText={() => null}
        updateMessage={vi.fn()}
      />,
    );

    const retryButton = screen.getByRole("button", {
      name: "chat.regenerate",
    });
    fireEvent.click(retryButton);

    expect(regenerate).toHaveBeenCalledOnce();
  });

  it("offers retry only on the latest failed assistant message", () => {
    const regenerate = vi.fn();
    const props = {
      sendMessage: vi.fn(),
      regenerate,
      regenerateDisabled: false,
      stopGeneration: vi.fn(),
      renderText: () => null,
      updateMessage: vi.fn(),
    };
    const failedItem = {
      role: "assistant",
      delta: "",
      finish_reason:
        ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
      run_status: "failed",
      run_terminal: {
        status: "failed",
        reason: "model_failure",
        code: "rate_limited",
        partial_output: false,
      },
    };
    const { rerender } = render(
      <AssistantMessage
        item={failedItem}
        index={1}
        length={3}
        {...props}
      />,
    );

    expect(
      screen.queryByRole("button", { name: "chat.tryAgain" }),
    ).not.toBeInTheDocument();

    rerender(
      <AssistantMessage
        item={failedItem}
        index={2}
        length={3}
        {...props}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "chat.tryAgain" }));
    expect(regenerate).toHaveBeenCalledOnce();
  });

  it("does not render a legacy provider error message", () => {
    render(
      <AssistantMessage
        item={{
          role: "assistant",
          delta: "",
          errMessage: "provider-secret: invalid api key",
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonUnknown,
        }}
        index={0}
        length={1}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        regenerateDisabled={false}
        stopGeneration={vi.fn()}
        renderText={() => null}
        updateMessage={vi.fn()}
      />,
    );

    expect(screen.queryByText(/provider-secret/)).not.toBeInTheDocument();
    expect(screen.getByText("chat.runStatus.providerError")).toBeInTheDocument();
  });

  it.each(["completed", "running"])("opens a side chat from a %s answer with the selected text and source position", (runStatus) => {
    const onOpenSideChat = vi.fn();
    render(
      <AssistantMessage
        item={{
          id: "assistant-1",
          history_id: "history-1",
          seq: 7,
          role: "assistant",
          delta: "selected answer",
          run_status: runStatus,
          finish_reason: runStatus === "completed"
            ? ChatConversationsResponseFinishReasonEnum.FinishReasonStop
            : ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
        }}
        index={0}
        length={1}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        regenerateDisabled={false}
        stopGeneration={vi.fn()}
        renderText={() => <span>selected answer</span>}
        updateMessage={vi.fn()}
        onOpenSideChat={onOpenSideChat}
      />,
    );

    const selected = screen.getByText("selected answer");
    const range = document.createRange();
    range.selectNodeContents(selected);
    Object.defineProperty(range, "getClientRects", {
      value: () => [
        { top: 80, left: 100, right: 220, width: 120, height: 20 },
      ],
    });
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);

    fireEvent.mouseUp(selected);
    fireEvent.click(
      screen.getByRole("button", {
        name: "chat.sideChat.askFromSelection",
      }),
    );

    expect(onOpenSideChat).toHaveBeenCalledWith({
      selectedText: "selected answer",
      historyId: "history-1",
      sequence: 7,
    });
  });

  it("opens the selection actions for a keyboard text selection", () => {
    const onOpenSideChat = vi.fn();
    render(
      <AssistantMessage
        item={{
          id: "assistant-keyboard",
          history_id: "history-keyboard",
          seq: 8,
          role: "assistant",
          delta: "keyboard selection",
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
        }}
        index={0}
        length={1}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        regenerateDisabled={false}
        stopGeneration={vi.fn()}
        renderText={() => <span>keyboard selection</span>}
        updateMessage={vi.fn()}
        onOpenSideChat={onOpenSideChat}
      />,
    );

    const selected = screen.getByText("keyboard selection");
    const range = document.createRange();
    range.selectNodeContents(selected);
    Object.defineProperty(range, "getClientRects", {
      value: () => [
        { top: 80, left: 100, right: 220, width: 120, height: 20 },
      ],
    });
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);

    fireEvent.keyUp(selected, { key: "ArrowRight", shiftKey: true });
    fireEvent.click(
      screen.getByRole("button", {
        name: "chat.sideChat.askFromSelection",
      }),
    );

    expect(onOpenSideChat).toHaveBeenCalledWith({
      selectedText: "keyboard selection",
      historyId: "history-keyboard",
      sequence: 8,
    });
  });

  it("translates selected assistant text", async () => {
    vi.mocked(translateSelectionText).mockClear();
    render(
      <AssistantMessage
        item={{
          id: "assistant-translation",
          history_id: "history-translation",
          seq: 9,
          role: "assistant",
          delta: "text to translate",
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
        }}
        index={0}
        length={1}
        sendMessage={vi.fn()}
        regenerate={vi.fn()}
        regenerateDisabled={false}
        stopGeneration={vi.fn()}
        renderText={() => <span>text to translate</span>}
        updateMessage={vi.fn()}
      />,
    );

    const selected = screen.getByText("text to translate");
    const range = document.createRange();
    range.selectNodeContents(selected);
    Object.defineProperty(range, "getClientRects", {
      value: () => [
        { top: 80, left: 100, right: 220, width: 120, height: 20 },
      ],
    });
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);

    fireEvent.mouseUp(selected);
    const translateButton = screen.getByRole("button", {
      name: "knowledge.translateSelection",
    });
    await waitFor(() => expect(translateButton).toHaveAttribute("aria-disabled", "false"));
    fireEvent.click(translateButton);

    expect(await screen.findByText("已翻译内容")).toBeInTheDocument();
    expect(screen.getByText("knowledge.translationTitle")).toBeInTheDocument();
    expect(translateSelectionText).toHaveBeenCalledWith("text to translate", undefined);
    expect(screen.queryByText("knowledge.translationSourceLanguage")).not.toBeInTheDocument();
  });

});

describe("externalProviderDisplayName", () => {
  it("presents the provider ID as WorkBuddy", () => {
    expect(externalProviderDisplayName("workbuddy")).toBe("WorkBuddy");
  });

  it("preserves the fallback for an unknown provider", () => {
    expect(externalProviderDisplayName("custom-agent")).toBe("Custom-agent");
  });
});

describe("environment deletion confirmation", () => {
  it.each([false, true])("does not optimistically consume a card when stream startup returns %s", async (started) => {
    const updateMessage = vi.fn();
    const sendMessage = vi.fn().mockResolvedValue(started);
    const card = <AssistantMessage
      index={0} length={1} renderText={() => null} regenerate={vi.fn()}
      stopGeneration={vi.fn()} updateMessage={updateMessage} sendMessage={sendMessage}
      item={{ role: "assistant", history_id: "delete-history", ask_pending: {
        ask_id: "delete-card", user_env_delete: { id: "env", name: "test_api_key" },
        questions: [{ text: "Delete?", type: "boolean", choices: ["__ask_user_yes__", "__ask_user_no__"] }],
      } }}
    />;
    const view = render(card);
    fireEvent.click(screen.getByRole("button", { name: "common.no" }));
    expect(updateMessage).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await waitFor(() => expect(sendMessage).toHaveBeenCalledOnce());
    await waitFor(() => expect(screen.getByRole("button", { name: "common.no" })).toBeEnabled());
    expect(updateMessage).not.toHaveBeenCalled();
    view.unmount();
    render(card);
    expect(screen.getByRole("button", { name: "chat.askCardSubmit" })).toBeEnabled();
  });
});

describe("secure environment input", () => {
  it.each(["unmount", "conversation", "history", "ask", "return", "disabled", "callback"] as const)(
    "isolates pending save when %s changes",
    async (scenario) => {
      const receipt: EnvironmentInputResult = { name: "AWS_REGION", scope: "user", status: "configured" };
      let resolve!: (response: { data: { data: EnvironmentInputResult } }) => void;
      const post = vi.spyOn(axiosInstance, "post").mockImplementation(() => new Promise((done) => { resolve = done; }));
      const onComplete = vi.fn().mockResolvedValue(undefined);
      const latestComplete = vi.fn().mockResolvedValue(undefined);
      const props = { conversationId: "a", historyId: "h", askId: "ask", input: receipt, disabled: false, onComplete };
      const view = render(<EnvInputCard {...props} />);
      try {
        fireEvent.change(screen.getByLabelText("settingsPage.envVars.inputValue"), { target: { value: "synthetic-value" } });
        fireEvent.click(screen.getByRole("button", { name: "common.save" }));
        await waitFor(() => expect(post).toHaveBeenCalledOnce());
        if (scenario === "unmount") view.unmount();
        else if (scenario === "conversation" || scenario === "return") {
          view.rerender(<EnvInputCard {...props} conversationId="b" />);
          if (scenario === "return") view.rerender(<EnvInputCard {...props} />);
        } else if (scenario === "history") view.rerender(<EnvInputCard {...props} historyId="h2" />);
        else if (scenario === "ask") view.rerender(<EnvInputCard {...props} askId="ask2" />);
        else if (scenario === "disabled") view.rerender(<EnvInputCard {...props} disabled />);
        else view.rerender(<EnvInputCard {...props} onComplete={latestComplete} />);
        await act(async () => { resolve({ data: { data: receipt } }); });
        expect(onComplete).not.toHaveBeenCalled();
        expect(latestComplete).toHaveBeenCalledTimes(scenario === "callback" ? 1 : 0);
        if (["conversation", "history", "ask", "return"].includes(scenario)) {
          expect(screen.getByLabelText("settingsPage.envVars.inputValue")).toHaveValue("");
          expect(screen.getByRole("button", { name: "common.save" })).toBeEnabled();
          expect(screen.queryByText("settingsPage.envVars.inputStatus.configured")).not.toBeInTheDocument();
        }
      } finally { view.unmount(); post.mockRestore(); }
    },
  );

  it.each(["user", "disabled", "conversation", "cancel", "failed"] as const)(
    "keeps %s input out of chat messages and autosave",
    async (scenario) => {
      const scope = scenario === "user" || scenario === "disabled" ? "user" : "conversation";
      const receipt = {
        name: "AWS_REGION", scope, status: scenario === "cancel" ? "canceled" : "configured",
        ...(scenario === "disabled" ? { enabled: false } : {}),
      };
      const post = vi.spyOn(axiosInstance, "post");
      if (scenario === "failed") post.mockRejectedValue(new Error("safe failure"));
      else post.mockResolvedValue({ data: { data: receipt } });
      const updateMessage = vi.fn();
      const sendMessage = vi.fn().mockResolvedValue(false);
      try {
        render(<AssistantMessage sessionId="input-conv" index={0} length={1}
          renderText={() => null} regenerate={vi.fn()} stopGeneration={vi.fn()}
          updateMessage={updateMessage} sendMessage={sendMessage}
          item={{ role: "assistant", history_id: "input-history", run_status: "completed", ask_pending: {
            ask_id: "input-card", questions: [], env_input: { name: "AWS_REGION", scope },
          } }} />);
        const input = screen.getByLabelText("settingsPage.envVars.inputValue");
        expect(input).toHaveAttribute("type", "password");
        fireEvent.change(input, { target: { value: " synthetic-value " } });
        expect(updateMessage).not.toHaveBeenCalled();
        expect(post).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole("button", { name: scenario === "cancel" ? "common.cancel" : "common.save" }));
        await waitFor(() => expect(post).toHaveBeenCalledOnce());
        expect(post.mock.calls[0][0]).toContain("/conversations/input-conv:env-input");
        expect(post.mock.calls[0][1]).toEqual({
          history_id: "input-history", ask_id: "input-card", cancel: scenario === "cancel",
          ...(scenario !== "cancel" ? { value: " synthetic-value " } : {}),
        });
        if (scenario === "failed") {
          await waitFor(() => expect(screen.getByRole("button", { name: /common.save/ })).toBeEnabled());
          expect(sendMessage).not.toHaveBeenCalled();
          expect(updateMessage).not.toHaveBeenCalled();
          expect(input).toHaveValue(" synthetic-value ");
        } else {
          await waitFor(() => expect(sendMessage).toHaveBeenCalledOnce());
          expect(screen.queryByLabelText("settingsPage.envVars.inputValue")).not.toBeInTheDocument();
          expect(JSON.stringify(sendMessage.mock.calls)).not.toContain("synthetic-value");
          expect(JSON.stringify(updateMessage.mock.calls)).not.toContain("synthetic-value");
          if (scenario === "disabled") {
            expect(sendMessage).toHaveBeenCalledWith("settingsPage.envVars.inputContinuation.disabled");
            expect(screen.getByText("settingsPage.envVars.inputStatus.disabled")).toBeInTheDocument();
          }
          expect(updateMessage).toHaveBeenCalledWith(expect.objectContaining({ ask_answered: true, env_input_result: receipt }));
          // Resuming a failed stream retries only the status, never saves the secret twice.
          fireEvent.click(screen.getByRole("button", { name: "settingsPage.envVars.resume" }));
          await waitFor(() => expect(sendMessage).toHaveBeenCalledTimes(2));
          expect(post).toHaveBeenCalledOnce();
        }
      } finally { post.mockRestore(); }
    },
  );
});

describe("Fork message action", () => {
  const messageProps = {
    index: 0,
    length: 1,
    sendMessage: vi.fn(),
    regenerate: vi.fn(),
    regenerateDisabled: false,
    stopGeneration: vi.fn(),
    renderText: () => null,
    updateMessage: vi.fn(),
  };
  const persistedReply = {
    role: "assistant",
    history_id: "h1",
    delta: "answer",
    run_status: "completed",
    finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
  };

  it.each(["completed", undefined])(
    "forks a persisted %s reply with one toolbar click",
    (status) => {
      const onFork = vi.fn();
      render(
        <AssistantMessage
          {...messageProps}
          item={{ ...persistedReply, run_status: status }}
          onFork={onFork}
        />,
      );

      const action = screen.getByRole("button", { name: "chat.fork.title" });
      expect(action).toHaveTextContent(/^$/);
      expect(screen.queryByRole("button", { name: "chat.fork.more" })).toBeNull();
      fireEvent.click(action);
      expect(onFork).toHaveBeenCalledOnce();
      expect(onFork).toHaveBeenCalledWith("h1");
      expect(screen.queryByRole("menu")).toBeNull();
    },
  );

  it.each(["generating", "failed", "cancelled", "interrupted"])(
    "hides Fork on a %s reply while keeping the previous successful reply available",
    (status) => {
      const onFork = vi.fn();
      render(<>
        <AssistantMessage {...messageProps} length={2} item={persistedReply} onFork={onFork} />
        <AssistantMessage {...messageProps} index={1} length={2}
          item={{ ...persistedReply, history_id: "h2", run_status: status }} onFork={onFork} />
      </>);
      const actions = screen.getAllByRole("button", { name: "chat.fork.title" });
      expect(actions).toHaveLength(1);
      fireEvent.click(actions[0]);
      expect(onFork).toHaveBeenCalledOnce();
      expect(onFork).toHaveBeenCalledWith("h1");
    },
  );

  it("hides Fork while generating and restores it when the reply finishes", () => {
    const onFork = vi.fn();
    const { rerender } = render(
      <AssistantMessage
        {...messageProps}
        item={{ ...persistedReply, run_status: "generating" }}
        onFork={onFork}
      />,
    );

    expect(screen.queryByRole("button", { name: "chat.fork.title" })).toBeNull();
    expect(onFork).not.toHaveBeenCalled();

    rerender(
      <AssistantMessage {...messageProps} item={persistedReply} onFork={onFork} />,
    );
    const action = screen.getByRole("button", { name: "chat.fork.title" });
    expect(action).toBeEnabled();
    fireEvent.click(action);
    expect(onFork).toHaveBeenCalledWith("h1");
  });

  it("requires selecting a candidate before Fork and enables it after selection", async () => {
    const onFork = vi.fn();
    const item = {
      ...persistedReply,
      answers: [
        { index: 0, history_id: "h1", content: "first answer" },
        { index: 1, history_id: "h2", content: "second answer" },
      ],
    };
    const { rerender } = render(
      <AssistantMessage {...messageProps} item={item} onFork={onFork} />,
    );

    const action = screen.getByRole("button", { name: "chat.fork.title" });
    expect(action).toBeDisabled();
    fireEvent.click(action);
    expect(onFork).not.toHaveBeenCalled();
    fireEvent.focus(action.parentElement!);
    expect(
      await screen.findByText("chat.fork.selectAnswerFirst"),
    ).toBeInTheDocument();

    rerender(
      <AssistantMessage
        {...messageProps}
        item={{ ...item, selected_answer_index: 0 }}
        onFork={onFork}
      />,
    );
    const selectedAction = screen.getByRole("button", { name: "chat.fork.title" });
    expect(selectedAction).toBeEnabled();
    fireEvent.click(selectedAction);
    expect(onFork).toHaveBeenCalledOnce();
    expect(onFork).toHaveBeenCalledWith("h1");
  });

  it("disables Fork while another creation is pending", () => {
    const onFork = vi.fn();
    render(
      <AssistantMessage
        {...messageProps}
        item={persistedReply}
        onFork={onFork}
        forkPending
      />,
    );

    const action = screen.getByRole("button", { name: "chat.fork.title" });
    expect(action).toBeDisabled();
    fireEvent.click(action);
    expect(onFork).not.toHaveBeenCalled();
  });

  it.each([
    { archived_failure: true },
    { history_id: undefined },
  ])("hides Fork for an ineligible reply %j", (fields) => {
    render(
      <AssistantMessage
        {...messageProps}
        item={{ ...persistedReply, ...fields }}
        onFork={vi.fn()}
      />,
    );
    expect(screen.queryByRole("button", { name: "chat.fork.title" })).toBeNull();
  });

  it("hides Fork when the conversation does not support it", () => {
    render(<AssistantMessage {...messageProps} item={persistedReply} />);
    expect(screen.queryByRole("button", { name: "chat.fork.title" })).toBeNull();
  });
});


describe("embedded reference details", () => {
  it("opens references in a popover without asking the parent to open a sidebar", async () => {
    const onOpenSources = vi.fn();
    render(<AssistantMessage index={0} length={1} sendMessage={vi.fn()} regenerate={vi.fn()}
      regenerateDisabled={false} stopGeneration={vi.fn()} renderText={() => null} updateMessage={vi.fn()}
      onOpenSources={onOpenSources}
      item={{ role: "assistant", history_id: "ref-test", delta: "Answer", run_status: "completed",
        sources: [{ source_type: "external", title: "Reference example", url: "https://example.com", content: "Supporting evidence" }] }} />);
    fireEvent.click(screen.getByRole("button", { name: "chat.references (1)" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "chat.references (1)" })).toHaveAttribute("aria-expanded", "true"));
    expect(await screen.findByRole("dialog", { name: "chat.references" })).toBeInTheDocument();
    expect(onOpenSources).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /Reference example/ }));
    expect(screen.getByRole("heading", { name: "Reference example" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "common.close" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "chat.references (1)" })).toHaveAttribute("aria-expanded", "false"));
  });
  it("shows details inside the panel and returns to the list without opening another surface", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    const sources = [{ source_type: "external" as const, title: "Example source", url: "https://example.com/article", content: "Evidence excerpt" }];
    render(<ChatSourcePanel sources={sources} embedded onClose={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /Example source/ }));
    expect(screen.getByRole("heading", { name: "Example source" })).toBeVisible();
    expect(screen.getByText("Evidence excerpt")).toBeVisible();
    expect(open).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "chat.contextPanel.backToSources" }));
    expect(screen.getByRole("button", { name: /Example source/ })).toBeVisible();
    open.mockRestore();
  });
});


describe("configuration continuation", () => {
  it.each(["failed", "interrupted", "cancelled", "completed"] as const)("continues an authorized %s task", async (runStatus) => {
    const request = vi.spyOn(axiosInstance, "get").mockResolvedValue({ data: { data: { actions: [{ id: "a", history_id: "h", service: "mcp:notion", label: "Notion", status: "ready", version: 2 }] } } });
    const sendMessage = vi.fn();
    try {
      render(<AssistantMessage sessionId="c" item={{ role: "assistant", history_id: "h", delta: "Connect Notion", run_status: runStatus }}
        index={0} length={1} sendMessage={sendMessage} regenerate={vi.fn()} regenerateDisabled={false}
        stopGeneration={vi.fn()} renderText={() => null} updateMessage={vi.fn()} />);
      fireEvent.click(await screen.findByText("toolConfiguration.continue"));
      expect(sendMessage).toHaveBeenCalledWith("toolConfiguration.continueMessage");
    } finally { request.mockRestore(); }
  });
});


describe("knowledge confirmation parent state", () => {
  const libraryCard = {
    confirmation_id: "create-kb", arguments_digest: "digest", snapshot: "snapshot",
    action: "knowledge.create" as const, status: "pending" as const, steering_segment: 0,
    preview: { creation: { name: "Agent papers", description: "Reading list", scene: "academic_papers", processing_level: "chunked", tags: ["Agent"] } },
  };

  it.each(["approved", "rejected"] as const)("submits a library decision %s independently of Ask User", async (decision) => {
    const post = vi.spyOn(axiosInstance, "post").mockResolvedValue({ data: {} });
    const sendMessage = vi.fn();
    const props = { index: 1, length: 4, hasLaterUserMessage: true, renderText: () => null,
      regenerate: vi.fn(), stopGeneration: vi.fn(), updateMessage: vi.fn(), sendMessage };
    try {
      const view = render(<AssistantMessage {...props} item={{ role: "assistant", history_id: "create-history",
        knowledge_confirmations: [libraryCard] }} />);
      expect(screen.getByRole("heading", { name: "Agent papers" })).toBeVisible();
      expect(screen.getByText("learning.profile.academicPapers.name")).toBeVisible();
      expect(screen.getByText("knowledge.processingChunked")).toBeVisible();
      fireEvent.click(screen.getByRole("button", { name: decision === "approved"
        ? "chat.knowledgeConfirmation.confirm.create" : "common.cancel" }));
      expect(await screen.findByRole("button", { name: "chat.knowledgeConfirmation.details" }))
        .toHaveAttribute("aria-expanded", "false");
      expect(post).toHaveBeenCalledTimes(1);
      expect(post).toHaveBeenCalledWith(
        expect.stringContaining("/knowledge-management/confirmations/create-kb/decision"),
        { decision, arguments_digest: "digest", snapshot: "snapshot" },
        expect.anything(),
      );
      expect(sendMessage).not.toHaveBeenCalled();
      view.unmount();
      const restored = buildChatMessageListFromHistory([{
        id: "create-history", query: "Create a library", result: "Decision recorded",
        knowledge_confirmations: [{ ...libraryCard, status: decision }],
      }])[1];
      render(<AssistantMessage {...props} item={restored} />);
      expect(screen.getByRole("status")).toHaveTextContent(`chat.knowledgeConfirmation.status.${decision}`);
      expect(screen.queryByRole("heading", { name: "Agent papers" })).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "chat.knowledgeConfirmation.details" }));
      expect(screen.getByText("Reading list")).toBeVisible();
      expect(screen.queryByRole("button", { name: "chat.knowledgeConfirmation.confirm.create" })).toBeNull();
    } finally {
      post.mockRestore();
    }
  });

  it("restores a superseded card before the guide and a fresh pending card after it", () => {
    const folderCard = { ...libraryCard, action: "knowledge.folder.create" as const, preview: {
      destination: { name: "Papers", path: "Papers" }, creation: { paths: ["Papers/Archive", "Papers/Extra"] }, folder_count: 2,
    } };
    const restored = buildChatMessageListFromHistory([{
      id: "history", query: "Create two folders", result: "",
      steering_messages: [{ id: "guide", text: "Only Archive", assistant_segment: "" }],
      knowledge_confirmations: [
        { ...folderCard, confirmation_id: "old", status: "superseded" },
        { ...folderCard, confirmation_id: "new", steering_segment: 1, preview: {
          ...folderCard.preview, creation: { paths: ["Papers/Archive"] }, folder_count: 1,
        } },
      ],
    }]);
    const props = { index: 1, length: 4, renderText: () => null, regenerate: vi.fn(),
      stopGeneration: vi.fn(), updateMessage: vi.fn(), sendMessage: vi.fn() };
    expect(restored[2].delta).toBe("Only Archive");
    const { rerender } = render(<AssistantMessage {...props} item={restored[1]} />);
    expect(screen.getByRole("status")).toHaveTextContent("chat.knowledgeConfirmation.status.superseded");
    expect(screen.getByRole("button", { name: "chat.knowledgeConfirmation.details" })).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(screen.getByRole("button", { name: "chat.knowledgeConfirmation.details" }));
    expect(screen.getByText("Extra")).toBeVisible();
    expect(screen.queryByRole("button", { name: "chat.knowledgeConfirmation.confirm.create" })).toBeNull();
    rerender(<AssistantMessage {...props} item={restored[3]} />);
    expect(screen.getByRole("button", { name: "chat.knowledgeConfirmation.confirm.create" })).toBeEnabled();
    expect(screen.getByText("Archive")).toBeVisible();
    expect(screen.queryByText("Extra")).toBeNull();
  });

  it("reveals only one level of the deletion scope at a time", () => {
    const resources = [
      { name: "report.pdf", path: "Papers/Projects/Drafts/report.pdf", resource_ref: { kind: "document", knowledge_base_id: "papers" } },
      { name: "Standalone", path: "Papers/Standalone", resource_ref: { kind: "folder", knowledge_base_id: "other-library" } },
      { name: "Drafts", path: "Papers/Projects/Drafts", resource_ref: { kind: "folder", knowledge_base_id: "papers" } },
      { name: "Papers", path: "Papers", resource_ref: { kind: "knowledge_base", knowledge_base_id: "papers" } },
      { name: "Projects", path: "Papers/Projects", resource_ref: { kind: "folder", knowledge_base_id: "papers" } },
    ] as const;
    render(<AssistantMessage index={0} length={1} renderText={() => null} regenerate={vi.fn()}
      stopGeneration={vi.fn()} updateMessage={vi.fn()} sendMessage={vi.fn()}
      item={{ role: "assistant", history_id: "history", knowledge_confirmations: [{
        ...libraryCard, action: "knowledge.resource.delete", preview: { resources: [...resources] },
      }] }} />);
    const projects = screen.getByText("Projects");
    const drafts = screen.getByText("Drafts");
    const report = screen.getByText("report.pdf");
    expect(screen.getByText("Papers/Standalone")).toBeVisible();
    expect(projects).not.toBeVisible();
    fireEvent.click(screen.getByText("Papers").closest("summary")!);
    expect(projects).toBeVisible();
    expect(drafts).not.toBeVisible();
    fireEvent.click(projects.closest("summary")!);
    expect(drafts).toBeVisible();
    expect(report).not.toBeVisible();
    fireEvent.click(drafts.closest("summary")!);
    expect(report).toBeVisible();
    expect(screen.getByRole("button", { name: "chat.knowledgeConfirmation.confirm.delete" })).toBeEnabled();
  });

  it("keeps an active confirmation retryable when the request fails", async () => {
    let rejectRequest!: (reason: Error) => void;
    const firstRequest = new Promise<never>((_, reject) => { rejectRequest = reject; });
    const post = vi.spyOn(axiosInstance, "post").mockReturnValueOnce(firstRequest).mockResolvedValueOnce({ data: {} });
    try {
      render(<AssistantMessage index={0} length={1} renderText={() => null} regenerate={vi.fn()}
        stopGeneration={vi.fn()} updateMessage={vi.fn()} sendMessage={vi.fn()}
        item={{ role: "assistant", history_id: "history", knowledge_confirmations: [libraryCard] }} />);
      const submit = screen.getByRole("button", { name: "chat.knowledgeConfirmation.confirm.create" });
      fireEvent.click(submit);
      expect(submit).toBeDisabled();
      fireEvent.click(submit);
      expect(post).toHaveBeenCalledTimes(1);
      // Settle the request inside act so React and AntD both finish clearing
      // their submitting/loading state before exercising the retry.
      await act(async () => { rejectRequest(new Error("network")); });
      expect(screen.getByRole("alert")).toHaveTextContent("chat.knowledgeConfirmationFailed");
      expect(submit).toBeEnabled();
      expect(submit).not.toHaveClass("ant-btn-loading");
      fireEvent.click(submit);
      await screen.findByRole("button", { name: "chat.knowledgeConfirmation.details" });
      expect(post).toHaveBeenCalledTimes(2);
    } finally {
      post.mockRestore();
    }
  });

  it.each([false, true])("preserves ordinary question interactivity with later user messages: %s", (hasLaterUserMessage) => {
    render(<AssistantMessage index={1} length={4} hasLaterUserMessage={hasLaterUserMessage}
      renderText={() => null} regenerate={vi.fn()} stopGeneration={vi.fn()}
      updateMessage={vi.fn()} sendMessage={vi.fn()}
      item={{ role: "assistant", ask_pending: { ask_id: "ordinary-question", questions: [
        { text: "Continue?", type: "boolean", choices: ["__ask_user_yes__", "__ask_user_no__"] },
      ] } }} />);
    const yes = screen.getByRole("button", { name: "common.yes" });
    if (hasLaterUserMessage) {
      expect(yes).toBeDisabled();
      expect(screen.queryByRole("button", { name: "chat.askCardSubmit" })).toBeNull();
    } else {
      expect(yes).toBeEnabled();
      expect(screen.getByRole("button", { name: "chat.askCardSubmit" })).toBeInTheDocument();
    }
  });
});


describe("ask answer autosave lifecycle", () => {
  it("keeps pending and new autosaves bound to their respective card IDs", async () => {
    const patch = vi.spyOn(axiosInstance, "patch").mockResolvedValue({ data: {} });
    const item = (ask_id: string) => ({ role: "assistant", history_id: "autosave-history", ask_pending: {
      ask_id, questions: [{ text: `Question ${ask_id}`, type: "single", choices: ["Monday"] }],
    } });
    const props = { sessionId: "autosave-conversation", index: 0, length: 1, renderText: () => null,
      regenerate: vi.fn(), stopGeneration: vi.fn(), updateMessage: vi.fn(), sendMessage: vi.fn() };
    const view = render(<AssistantMessage {...props} item={item("old")} />);
    fireEvent.click(screen.getByRole("radio", { name: "Monday" }));
    view.rerender(<AssistantMessage {...props} item={item("new")} />);
    expect(patch).toHaveBeenCalledWith(
      expect.stringContaining("autosave-conversation:ask-answers"),
      expect.objectContaining({ history_id: "autosave-history", ask_id: "old" }),
      expect.objectContaining({ silentError: true }),
    );
    fireEvent.click(screen.getByRole("radio", { name: "Monday" }));
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith(
      expect.stringContaining("autosave-conversation:ask-answers"),
      { history_id: "autosave-history", ask_id: "new", answers: { 0: { type: "single", value: "Monday", otherText: "" } } },
      { silentError: true, headers: { "Content-Type": "application/json" } },
    ));
    patch.mockRestore();
  });
});


describe("ask draft navigation", () => {
  it("saves the last edit when leaving the chat before debounce expires", async () => {
    const patch = vi.spyOn(axiosInstance, "patch").mockResolvedValue({ data: {} });
    const view = render(<AssistantMessage sessionId="leaving" index={0} length={1} renderText={() => null}
      regenerate={vi.fn()} stopGeneration={vi.fn()} updateMessage={vi.fn()} sendMessage={vi.fn()}
      item={{ role: "assistant", history_id: "history", ask_pending: { ask_id: "still-valid", questions: [
        { text: "When?", type: "text" },
      ] } }} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Friday" } });
    view.unmount();
    await waitFor(() => expect(patch).toHaveBeenCalledWith(expect.stringContaining("leaving:ask-answers"),
      { history_id: "history", ask_id: "still-valid", answers: { 0: { type: "text", value: "Friday" } } },
      expect.any(Object)));
    patch.mockRestore();
  });
});

describe("ask answer drafts", () => {
  const pending = { ask_id: "draft-ask", questions: [
    { id: "topic", text: "Topic?", type: "text", required: false },
    { id: "audience", text: "Audience?", type: "text", required: false },
  ] };
  const item = { role: RoleTypes.ASSISTANT, history_id: "draft-history", delta: "Questions", ask_pending: pending };
  const props = { index: 0, length: 1, sessionId: "draft-conversation", item,
    sendMessage: vi.fn().mockResolvedValue(false), regenerate: vi.fn(), stopGeneration: vi.fn(),
    renderText: () => null, updateMessage: vi.fn() };
  const answer = (value: string) => ({ type: "text", value });

  let saveAskAnswers: MockInstance<typeof axiosInstance.patch>;
  const saveRequest = (conversation: string, history: string, ask: string, answers: object) => [
    expect.stringContaining(`${conversation}:ask-answers`),
    { history_id: history, ask_id: ask, answers },
    expect.objectContaining({ silentError: true }),
  ];
  beforeEach(() => {
    askDraftStore.clear();
    saveAskAnswers = vi.spyOn(axiosInstance, "patch").mockResolvedValue({ data: {} });
    props.sendMessage.mockClear();
    props.updateMessage.mockClear();
  });
  afterEach(() => {
    cleanup();
    askDraftStore.clear();
    saveAskAnswers.mockRestore();
    vi.useRealTimers();
  });

  it("restores a workflow selection after reopening and waits for the backend receipt", async () => {
    localStorage.setItem("lazymind:user", JSON.stringify({ username: "ppt-owner", userId: "ppt-owner", token: "fixture" }));
    let desktopDraft: unknown;
    const scope = ["ppt-owner", props.sessionId, item.history_id, pending.ask_id];
    const workflowAskDraft = vi.fn(async (_scope, answers) => {
      if (answers !== undefined) desktopDraft = answers;
      return desktopDraft ?? null;
    });
    vi.stubGlobal("lazymindDesktop", { workflowAskDraft });
    try {
      const workflow = { workflow_ref: "ppt-workflow", startup_request_id: "ppt-start" };
      const selected = "启用｜为每页生成独立 AI 底图";
      const askItem = { ...item, ask_pending: { ...pending, workflow, questions: [{
        id: "generate_background_images", text: "是否为每一页启用 AI 生成底图？", type: "single", required: true,
        choice_policy: "fixed", choices: [selected, "不启用｜使用纯色、渐变和矢量装饰"],
      }] } };
      const bottomChoice = { 0: { type: "single", value: selected, otherText: "" } };
      const sendMessage = vi.fn().mockResolvedValue(true);
      const view = render(<AssistantMessage {...props} item={askItem} sendMessage={sendMessage} />);
      fireEvent.click(screen.getByRole("radio", { name: selected }));
      await waitFor(() => expect(workflowAskDraft).toHaveBeenCalledWith(scope, bottomChoice));
      view.unmount();
      askDraftStore.clear();
      sessionStorage.clear();

      const reopened = render(<AssistantMessage {...props} item={askItem} sendMessage={sendMessage} />);
      await waitFor(() => expect(screen.getByRole("radio", { name: selected })).toBeChecked());
      fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
      await waitFor(() => expect(sendMessage).toHaveBeenCalledWith(expect.any(String), undefined, expect.objectContaining({
        workflowAskHistoryId: item.history_id,
        ask_answers_structured: expect.objectContaining({
          ask_id: pending.ask_id, questions: [expect.objectContaining({ answer: bottomChoice[0] })],
        }),
      })));
      expect(screen.queryByText("chat.askCardAnswered")).not.toBeInTheDocument();
      expect(desktopDraft).toEqual(bottomChoice);
      reopened.rerender(<AssistantMessage {...props} item={{ ...askItem, ask_answered: true,
        ask_saved_answers: bottomChoice }} sendMessage={sendMessage} />);
      expect(screen.getByText("chat.askCardAnswered")).toBeVisible();
      await waitFor(() => expect(workflowAskDraft).toHaveBeenLastCalledWith(scope, null));
    } finally {
      vi.unstubAllGlobals();
      localStorage.removeItem("lazymind:user");
    }
  });

  it("keeps rapid typing out of the conversation render tree and debounces a complete draft", async () => {
    vi.useFakeTimers();
    const renderText = vi.fn(() => null);
    const update = vi.fn();
    let parentRenders = 0;
    function Harness() {
      const [messages, setMessages] = useState(Array.from({ length: 10 }, (_, index) => ({
        ...item, history_id: `history-${index}`, ask_pending: index === 9 ? pending : undefined,
      })));
      parentRenders++;
      return <MessageList {...props} messageList={messages} renderText={renderText}
        updateAssistantMessage={(next, _id, index) => {
          update(next);
          setMessages(previous => previous.map((message, i) => i === index ? next : message));
        }} />;
    }
    render(<Harness />);
    const before = parentRenders;
    renderText.mockClear();
    const input = screen.getByRole("textbox");
    const text = "abcdefghijklmnopqrstuvwxyz快速输入";
    for (let i = 1; i <= text.length; i++) fireEvent.change(input, { target: { value: text.slice(0, i) } });
    expect(input).toHaveValue(text);
    expect(parentRenders).toBe(before);
    expect(renderText).not.toHaveBeenCalled();
    expect(update).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Developers" } });
    expect(saveAskAnswers).not.toHaveBeenCalled();
    await act(async () => { vi.advanceTimersByTime(600); });
    expect(saveAskAnswers).toHaveBeenCalledTimes(1);
    expect(saveAskAnswers).toHaveBeenCalledWith(
      ...saveRequest(props.sessionId, "history-9", pending.ask_id, { 0: answer(text), 1: answer("Developers") }),
    );
    expect(renderText).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await act(async () => {});
    expect(props.sendMessage.mock.calls[0][2].ask_answers_structured.questions.map((question: any) => question.answer))
      .toEqual([answer(text), answer("Developers")]);
  });

  it("flushes on navigation and restores independent drafts before the server save completes", () => {
    vi.useFakeTimers();
    saveAskAnswers.mockImplementationOnce(() => new Promise(() => {}));
    const view = render(<AssistantMessage {...props} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Conversation A" } });
    const other = { ...props, sessionId: "conversation-b", item: { ...item, history_id: "history-b" } };
    view.rerender(<AssistantMessage {...other} />);
    expect(screen.getByRole("textbox")).toHaveValue("");
    expect(saveAskAnswers).toHaveBeenCalledWith(...saveRequest(props.sessionId, item.history_id, pending.ask_id, { 0: answer("Conversation A") }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Conversation B" } });
    view.rerender(<AssistantMessage {...props} item={{ ...item, ask_saved_answers: { 0: answer("Stale server draft") } }} />);
    expect(screen.getByRole("textbox")).toHaveValue("Conversation A");
    view.unmount();
    render(<AssistantMessage {...other} />);
    expect(screen.getByRole("textbox")).toHaveValue("Conversation B");
  });

  it("does not reuse a draft for a replacement ask or override accepted answers", () => {
    const view = render(<AssistantMessage {...props} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Unsubmitted" } });
    view.rerender(<AssistantMessage {...props} item={{ ...item, ask_pending: { ...pending, ask_id: "replacement-ask" } }} />);
    expect(screen.getByRole("textbox")).toHaveValue("");
    view.rerender(<AssistantMessage {...props} item={{ ...item, ask_answered: true, ask_saved_answers: { 0: answer("Accepted") } }} />);
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardExpand/ }));
    expect(screen.getByDisplayValue("Accepted")).toBeDisabled();
    expect(askDraftStore.getAnswers(JSON.stringify([props.sessionId, item.history_id, pending.ask_id]))).toBeUndefined();
  });

  it("restores the last edit and question after pagehide and resumes an unsent autosave", async () => {
    vi.useFakeTimers();
    const view = render(<AssistantMessage {...props} />);
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Before immediate reload" } });
    expect(saveAskAnswers).not.toHaveBeenCalled();
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    view.unmount();
    askDraftStore.clear();
    saveAskAnswers.mockClear();
    render(<AssistantMessage {...props} />);
    expect(screen.getByText("Audience?")).toBeVisible();
    expect(screen.getByRole("textbox")).toHaveValue("Before immediate reload");
    await act(async () => { vi.advanceTimersByTime(600); });
    expect(saveAskAnswers).toHaveBeenCalledWith(...saveRequest(props.sessionId, item.history_id, pending.ask_id,
      { 1: answer("Before immediate reload") }));
  });

  it("retains and saves the draft when submission is rejected", async () => {
    vi.useFakeTimers();
    const view = render(<AssistantMessage {...props} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Keep this" } });
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await act(async () => {});
    expect(props.updateMessage).not.toHaveBeenCalled();
    await act(async () => { vi.advanceTimersByTime(600); });
    expect(saveAskAnswers).toHaveBeenCalledWith(...saveRequest(props.sessionId, item.history_id, pending.ask_id, { 0: answer("Keep this") }));
    view.unmount();
    render(<AssistantMessage {...props} />);
    expect(screen.getByText("Audience?")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardPrev/ }));
    expect(screen.getByRole("textbox")).toHaveValue("Keep this");
  });

  it("commits accepted answers to history and removes the draft", async () => {
    vi.useFakeTimers();
    const sendMessage = vi.fn().mockResolvedValue(true);
    render(<AssistantMessage {...props} sendMessage={sendMessage} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Final answer" } });
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await act(async () => {});
    expect(props.updateMessage).toHaveBeenCalledTimes(1);
    expect(props.updateMessage).toHaveBeenCalledWith({ ...item, ask_answered: true,
      ask_saved_answers: { 0: answer("Final answer"), 1: null } });
    expect(askDraftStore.getAnswers(JSON.stringify([props.sessionId, item.history_id, pending.ask_id]))).toBeUndefined();
    await act(async () => { vi.advanceTimersByTime(600); });
    expect(saveAskAnswers).not.toHaveBeenCalled();
  });

  it("does not clear or cancel a new card's draft after a late submission acknowledgement", async () => {
    vi.useFakeTimers();
    let resolve!: (started: boolean) => void;
    const sendMessage = vi.fn(() => new Promise<boolean>(done => { resolve = done; }));
    const view = render(<AssistantMessage {...props} sendMessage={sendMessage} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Old answer" } });
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    view.rerender(<AssistantMessage {...props} item={{ ...item, ask_pending: { ...pending, ask_id: "new-ask" } }} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "New answer" } });
    await act(async () => { resolve(true); });
    expect(screen.getByRole("textbox")).toHaveValue("New answer");
    expect(props.updateMessage).not.toHaveBeenCalled();
    await act(async () => { vi.advanceTimersByTime(600); });
    expect(saveAskAnswers).toHaveBeenLastCalledWith(...saveRequest(props.sessionId, item.history_id, "new-ask", { 0: answer("New answer") }));
    expect(askDraftStore.getAnswers(JSON.stringify([props.sessionId, item.history_id, "new-ask"]))).toEqual({ 0: answer("New answer") });
  });
});

describe("chat supplier label", () => {
  it.each(["fixed", "auto"])("shows the supplier rather than adapter in %s mode", (mode) => {
    render(<AssistantMessage item={{ role: "assistant", delta: "answer", model_route: {
      mode, provider_name: "OpenAI", provider_display_name: "DoubaoAgentPlan", model_name: "DeepSeek-V4-Flash",
    } }} index={0} length={1} sendMessage={vi.fn()} regenerate={vi.fn()} stopGeneration={vi.fn()} renderText={() => null} updateMessage={vi.fn()} />);
    expect(screen.getByText(/Volcengine · Agent Plan · DeepSeek-V4-Flash/)).toBeVisible();
    expect(screen.queryByText(/OpenAI · DeepSeek-V4-Flash/)).not.toBeInTheDocument();
  });
});
