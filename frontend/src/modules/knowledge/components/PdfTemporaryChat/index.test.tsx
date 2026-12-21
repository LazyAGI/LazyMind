import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRef } from "react";
import { ChatServiceApi } from "@/modules/chat/utils/request";
import { buildChatMessageListFromHistory } from "@/modules/chat/utils/message";
import PdfTemporaryChat, { type PdfTemporaryChatHandle } from "./index";
import { ChatConversationsRequestActionEnum } from "@/api/generated/chatbot-client";
import { useModelSelectionStore } from "@/modules/chat/store/modelSelection";

const uploadCrop = vi.hoisted(() => vi.fn());
vi.mock("@/modules/chat/utils/chunkUpload", () => ({uploadFileInChunks: uploadCrop}));
const requests = vi.hoisted(() => ({ options: [] as Array<{ payload: string }> }));
const locale = vi.hoisted(() => ({ language: "en-US" }));
const modelGuard = vi.hoisted(() => ({ vlmReady: false as boolean | null }));
vi.mock("react-i18next", async original => ({ ...await original<typeof import("react-i18next")>(), useTranslation: () => ({ t: (key: string) => key, i18n: locale }) }));
vi.mock("@/modules/chat/hooks/useChatModelProviderGuard", () => ({ useChatModelProviderGuard: () => modelGuard }));
vi.mock("@/components/auth", () => ({ AgentAppsAuth: { getAuthHeaders: () => ({}) } }));
vi.mock("@/components/request", () => ({
  BASE_URL: "",
  axiosInstance: { post: vi.fn() },
  getLocalizedErrorMessage: (error: unknown) => error instanceof Error ? error.message : "request failed",
}));
const getDocumentParseStatus = vi.hoisted(() => vi.fn().mockResolvedValue({ status: "parsing" }));
const ensureDocumentParsed = vi.hoisted(() => vi.fn().mockResolvedValue({ status: "parsing" }));
const retryDocumentParsed = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock("@/modules/knowledge/api/pdfArtifacts", () => ({ getDocumentParseStatus, ensureDocumentParsed, retryDocumentParsed }));
vi.mock("@/modules/chat/utils/request", () => ({
  CHAT_STREAM_URL: "/chat", CHAT_RESUME_STREAM_URL: "/resume", ChatServiceApi: vi.fn(),
}));
vi.mock("@/modules/chat/utils/message", () => ({ buildChatMessageListFromHistory: vi.fn() }));
vi.mock("@/modules/chat/utils/sse", () => ({
  Method: { POST: "POST" },
  SSE: class { constructor(_url: string, options: { payload: string }) { requests.options.push(options); } },
}));
const chatActions = vi.hoisted(() => ({
  openSSE: undefined as undefined | ((...args: any[]) => unknown),
  allowLocalWorkspace: undefined as boolean | undefined,
  composer: {} as Record<string, unknown>,
  createNewChat: vi.fn(),
  replaceMessageList: vi.fn(),
  sendMessage: vi.fn().mockResolvedValue(true),
  prepareMessage: vi.fn(),
}));
vi.mock("@/modules/chat/components/newChatContainer", async () => {
  const React = await import("react");
  return {
    default: React.forwardRef(({ onOpenSSE, allowLocalWorkspace, ...composer }: any, ref) => {
      chatActions.openSSE = onOpenSSE;
      chatActions.allowLocalWorkspace = allowLocalWorkspace;
      chatActions.composer = composer;
      React.useImperativeHandle(ref, () => ({
        createNewChat: chatActions.createNewChat,
        replaceMessageList: chatActions.replaceMessageList,
        sendMessage: chatActions.sendMessage,
        prepareMessage: chatActions.prepareMessage,
      }));
      return <>{composer.initialCard}<button onClick={() => onOpenSSE([{ query: "Summarize this document" }], "query", {})}>Ask document</button></>;
    }),
  };
});

beforeEach(() => {
  locale.language = "en-US";
  modelGuard.vlmReady = false;
  useModelSelectionStore.setState({ selections: {} });
  requests.options.length = 0;
  chatActions.createNewChat.mockClear();
  chatActions.sendMessage.mockReset().mockResolvedValue(true);
  chatActions.prepareMessage.mockClear();
  getDocumentParseStatus.mockClear();
  ensureDocumentParsed.mockClear();
  retryDocumentParsed.mockClear();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("document question context", () => {
  it("passes visual model readiness to the document chat composer", async () => {
    const view = render(<PdfTemporaryChat datasetId="dataset-a" documentId="document-pdf" fileName="source.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(chatActions.composer.vlmReady).toBe(false);
    modelGuard.vlmReady = true;
    view.rerender(<PdfTemporaryChat datasetId="dataset-a" documentId="document-pdf" fileName="source.pdf" onClose={() => {}} />);
    expect(chatActions.composer.vlmReady).toBe(true);
  });

  it("prepares the same text again for a new selection action without duplicating unchanged selections", async () => {
    vi.useFakeTimers();
    getDocumentParseStatus.mockResolvedValueOnce({ status: "parsed" });
    const selection = { source: "pdf" as const, text: "capabilities", page: 1 };
    const props = { datasetId: "dataset-a", documentId: "document-md", fileName: "source.md", onClose: vi.fn() };
    const { rerender } = render(<PdfTemporaryChat {...props} selection={selection} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(50); });
    expect(chatActions.prepareMessage).toHaveBeenCalledOnce();

    rerender(<PdfTemporaryChat {...props} selection={selection} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(50); });
    expect(chatActions.prepareMessage).toHaveBeenCalledOnce();

    rerender(<PdfTemporaryChat {...props} selection={{ ...selection }} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(50); });
    expect(chatActions.prepareMessage).toHaveBeenCalledTimes(2);
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ citeMessage: "capabilities", appendCitations: true });
  });

  it("observes existing parsing without creating work when chat opens", async () => {
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="document-pdf" fileName="source.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(getDocumentParseStatus).toHaveBeenCalledWith("dataset-a", "document-pdf");
    expect(ensureDocumentParsed).not.toHaveBeenCalled();
    expect(screen.getByText("knowledge.pdfChatParsing")).toBeInTheDocument();
  });

  it("prepares only after an explicit action and then observes progress", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({ status: "not_requested" });
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="document-pdf" fileName="source.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(ensureDocumentParsed).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Prepare document" }));
    await act(async () => { await Promise.resolve(); });
    expect(ensureDocumentParsed).toHaveBeenCalledTimes(1);
    expect(screen.getByText("knowledge.pdfChatParsing")).toBeInTheDocument();
  });

  it("refreshes authoritative failure after a rejected prepare without retrying", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({ status: "not_requested" })
      .mockResolvedValueOnce({ status: "failed", error: { code: "EMPTY_DOCUMENT", message: "文档无可读正文，请补充内容后重新上传。" } });
    ensureDocumentParsed.mockRejectedValueOnce(new Error("Invalid request"));
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="blank" fileName="blank.txt" onClose={() => {}} />);
    await screen.findByText("knowledge.pdfChatNotParsed");
    fireEvent.click(screen.getByRole("button", { name: "Prepare document" }));
    await screen.findByText("文档无可读正文，请补充内容后重新上传。");
    expect(screen.getByText("knowledge.pdfChatParseFailed")).toBeInTheDocument();
    expect(screen.queryByText("knowledge.pdfChatNotParsed")).not.toBeInTheDocument();
    expect(ensureDocumentParsed).toHaveBeenCalledTimes(1);
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(2);
    expect(retryDocumentParsed).not.toHaveBeenCalled();
  });

  it("shows a failed status with its reason without implicitly retrying", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({ status: "failed", error: { message: "Reader could not decode the PDF" } });
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="broken-pdf" fileName="broken.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByText("knowledge.pdfChatParseFailed")).toBeInTheDocument();
    expect(screen.getByText("Reader could not decode the PDF")).toBeInTheDocument();
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "knowledge.pdfChatRetryParse" })).toBeInTheDocument();
    expect(retryDocumentParsed).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "knowledge.pdfChatRetryParse" }));
    await act(async () => { await Promise.resolve(); });
    expect(retryDocumentParsed).toHaveBeenCalledWith("dataset-a", "broken-pdf");
    expect(screen.getByText("knowledge.pdfChatParsing")).toBeInTheDocument();
    expect(screen.queryByText("Reader could not decode the PDF")).not.toBeInTheDocument();
  });

  it("shows the local task ID only with its own missing diagnosis", async () => {
    const error = { message: "解析服务未返回具体原因，请根据任务 ID 检查任务记录。" };
    getDocumentParseStatus.mockResolvedValueOnce({ status: "failed", task_id: "task_first", error });
    retryDocumentParsed.mockResolvedValueOnce({ status: "failed", task_id: "task_second", error })
      .mockResolvedValueOnce({ status: "failed", error });
    render(<PdfTemporaryChat datasetId="d" documentId="paper" fileName="paper.pdf" paperMode onClose={() => {}} />);
    const retry = await screen.findByRole("button", { name: "knowledge.pdfChatRetryParse" });
    expect(screen.getByText("task_first")).toBeVisible();
    fireEvent.click(retry);
    await screen.findByText("task_second");
    expect(screen.queryByText("task_first")).not.toBeInTheDocument();
    fireEvent.click(retry);
    await act(async () => { await Promise.resolve(); });
    expect(screen.queryByText("task_second")).not.toBeInTheDocument();
    expect(screen.getByText("knowledge.pdfChatParseReasonUnknown")).toBeVisible();
  });

  it("keeps the reason from the current reparse attempt when the previous status reported another failure", async () => {
    const reason = "This knowledge base has no parsing algorithm binding";
    getDocumentParseStatus.mockResolvedValueOnce({ status: "failed", error: { message: "Previous parse failed" } });
    retryDocumentParsed.mockResolvedValueOnce({ status: "failed", error: { code: "PROCESSING_FAILED", message: reason } });
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="paper" fileName="paper.pdf" paperMode onClose={() => {}} />);
    await screen.findByText("Previous parse failed");
    fireEvent.click(screen.getByRole("button", { name: "knowledge.pdfChatRetryParse" }));
    await screen.findByText(reason);
    expect(screen.queryByText("Previous parse failed")).not.toBeInTheDocument();
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(1);
  });

  it("explains how to configure a missing parser without showing internal configuration text", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({status:"failed",error:{message:'dynamic_ocr_auth["mineru"] is not set in globals.config'}});
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="parser-missing" fileName="manual.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByText('knowledge.pdfChatParserRequired')).toBeInTheDocument();
    expect(screen.getByRole('link',{name:'pdfFormula.configureService'})).toHaveAttribute('href',expect.stringContaining('section=model_defaults&service=parsing'));
    expect(screen.queryByText(/dynamic_ocr_auth/)).toBeNull();
  });

  it("distinguishes chat text readiness from formula parsing", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({ status: "parsed" });
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="ready-pdf" fileName="ready.pdf" paperMode onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByRole("status")).toHaveTextContent("Paper ready");
    expect(screen.queryByText("knowledge.pdfChatParsing")).not.toBeInTheDocument();
  });

  it("replaces a running indicator with the terminal parser failure and stops polling", async () => {
    vi.useFakeTimers();
    getDocumentParseStatus.mockResolvedValueOnce({ status: "parsing" }).mockResolvedValueOnce({ status: "failed", error: { message: "Root storage unavailable" } });
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="stalled-pdf" fileName="stalled.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByText("knowledge.pdfChatParsingHint")).toBeInTheDocument();
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(screen.getByText("Root storage unavailable")).toBeInTheDocument();
    expect(screen.queryByText("knowledge.pdfChatParsing")).not.toBeInTheDocument();
    await act(async () => { await vi.advanceTimersByTimeAsync(10000); });
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(2);
    expect(retryDocumentParsed).not.toHaveBeenCalled();
  });

  it("refreshes an unknown status without requesting a new parse attempt", async () => {
    getDocumentParseStatus.mockRejectedValueOnce(new Error("Status service unavailable")).mockResolvedValueOnce({ status: "parsed" });
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="unknown-pdf" fileName="unknown.pdf" paperMode onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    fireEvent.click(screen.getByRole("button", { name: "knowledge.pdfChatRefreshStatus" }));
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByRole("status")).toHaveTextContent("Paper ready");
    expect(screen.queryByText("Status service unavailable")).not.toBeInTheDocument();
    expect(retryDocumentParsed).not.toHaveBeenCalled();
  });

  it("does not turn a failed status lookup into parsing", async () => {
    getDocumentParseStatus.mockRejectedValueOnce(new Error("unavailable"));
    render(<PdfTemporaryChat datasetId="dataset-a" documentId="unknown-pdf" fileName="unknown.pdf" onClose={() => {}} />);
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByText("knowledge.pdfChatUnknown")).toBeInTheDocument();
    expect(screen.queryByText("knowledge.pdfChatParsing")).not.toBeInTheDocument();
    expect(retryDocumentParsed).not.toHaveBeenCalled();
  });

  it.each(["pdf", "txt", "md", "docx", "html", "xlsx", "pptx"])("submits %s questions scoped to the active document", (extension) => {
    render(<PdfTemporaryChat datasetId="dataset-a" documentId={`document-${extension}`} fileName={`source.${extension}`} onClose={() => {}} />);
    expect(chatActions.allowLocalWorkspace).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Ask document" }));
    const payload = JSON.parse(requests.options[0].payload);
    expect(payload.document_context).toEqual({
      dataset_id: "dataset-a", document_id: `document-${extension}`, file_name: `source.${extension}`,
    });
    expect(payload.initial_conversation_settings.source_document_id).toBe(`document-${extension}`);
    expect(payload.surface).toBe("knowledge_document_preview");
    expect(payload.conversation.search_config.dataset_list).toEqual([{ id: "dataset-a" }]);
    expect(payload.input).toEqual([{ query: "Summarize this document" }]);
  });

  it("forwards the selected text and its paragraph independently of chunks", () => {
    render(<PdfTemporaryChat
      datasetId="dataset-a"
      documentId="document-pdf"
      fileName="source.pdf"
      selection={{
        source: "pdf",
        text: "batch size tokens",
        context: "In LLM training, batch size is commonly reported as batch size tokens.",
        page: 4,
        bbox: [10, 20, 30, 40],
      }}
      onClose={() => {}}
    />);
    fireEvent.click(screen.getByRole("button", { name: "Ask document" }));
    const payload = JSON.parse(requests.options[0].payload);
    expect(payload.document_context).toMatchObject({
      selected_text: "batch size tokens",
      paragraph_text: "In LLM training, batch size is commonly reported as batch size tokens.",
      page: 4,
      bbox: [10, 20, 30, 40],
    });
  });

  it("starts a new temporary chat and sends a concise contextual translation request", async () => {
    vi.useFakeTimers();
    let accept!: (sent: boolean) => void;
    chatActions.sendMessage.mockImplementationOnce(() => new Promise<boolean>(resolve => { accept = resolve; }));
    const selection = {
      source: "pdf" as const,
      text: "Workloads",
      context: "Diverse Workloads Require Flexible Compute",
      page: 3,
    };
    render(<PdfTemporaryChat
      datasetId="dataset-a"
      documentId="document-pdf"
      fileName="source.pdf"
      selection={selection}
      translationRequest={{ id: 1, selection }}
      onClose={() => {}}
    />);

    // Finish selection preparation while translation acceptance is still pending.
    await act(async () => { await vi.advanceTimersByTimeAsync(50); });
    expect(chatActions.createNewChat).toHaveBeenCalledOnce();
    expect(chatActions.sendMessage).toHaveBeenCalledOnce();
    expect(chatActions.sendMessage).toHaveBeenCalledWith(expect.objectContaining({
      citeMessage: "Workloads",
      text: expect.stringContaining("当前语境下最合适的中文释义"),
    }));
    await act(async () => accept(true));
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ text: "", citeMessages: [] });
  });

  it("keeps citations cleared when translation succeeds before selection preparation", async () => {
    vi.useFakeTimers();
    chatActions.sendMessage.mockResolvedValueOnce(true);
    const selection = { source: "pdf" as const, text: "Workloads", page: 3 };
    const props = {
      datasetId: "dataset-a", documentId: "document-pdf", fileName: "source.pdf",
      selection, translationRequest: { id: 1, selection }, onClose: vi.fn(),
    };
    const { rerender } = render(<PdfTemporaryChat {...props} />);

    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(chatActions.sendMessage).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ text: "", citeMessages: [] });

    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(chatActions.prepareMessage).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ text: "", citeMessages: [] });

    rerender(<PdfTemporaryChat {...props} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(chatActions.sendMessage).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenCalledOnce();

    // A fresh selection action can quote the same text after translation.
    rerender(<PdfTemporaryChat {...props} selection={{ ...selection }} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(50); });
    expect(chatActions.prepareMessage).toHaveBeenCalledTimes(2);
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ citeMessage: "Workloads", appendCitations: true });
  });

  it("keeps the selection available when translation is not sent", async () => {
    vi.useFakeTimers();
    chatActions.sendMessage.mockResolvedValueOnce(false);
    const selection = { source: "pdf" as const, text: "Workloads", page: 3 };
    render(<PdfTemporaryChat
      datasetId="dataset-a"
      documentId="document-pdf"
      fileName="source.pdf"
      selection={selection}
      translationRequest={{ id: 1, selection }}
      onClose={() => {}}
    />);

    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(chatActions.sendMessage).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ citeMessage: "Workloads", appendCitations: true });
  });

  it("does not consume the new chat selection when an earlier translation finishes", async () => {
    vi.useFakeTimers();
    let accept!: (sent: boolean) => void;
    chatActions.sendMessage.mockImplementationOnce(() => new Promise<boolean>(resolve => { accept = resolve; }));
    const selection = { source: "pdf" as const, text: "Workloads", page: 3 };
    render(<PdfTemporaryChat
      datasetId="dataset-a"
      documentId="document-pdf"
      fileName="source.md"
      selection={selection}
      translationRequest={{ id: 1, selection }}
      onClose={() => {}}
    />);

    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    fireEvent.click(screen.getByRole("button", { name: /knowledge.pdfChatNew/ }));
    await act(async () => accept(true));
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });

    expect(chatActions.sendMessage).toHaveBeenCalledOnce();
    expect(chatActions.createNewChat).toHaveBeenCalledTimes(2);
    expect(chatActions.prepareMessage).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ citeMessage: "Workloads", appendCitations: true });
  });
});


it("uses the paper composer and a draft model catalog without disabling keyboard invocations",()=>{
 render(<PdfTemporaryChat datasetId="d" documentId="draft-paper-test" fileName="paper.pdf" paperMode onClose={vi.fn()}/>);
 expect(chatActions.composer).toMatchObject({composerVariant:"paper",showModelSelector:true,modelSelectionDraft:true});
 expect(chatActions.composer.allowMentions).not.toBe(false);
});


it('removes the fixed new/save action row only from paper chat',()=>{
 const props={datasetId:'d',documentId:'paper-actions-test',onClose:vi.fn()};
 const {rerender,container}=render(<PdfTemporaryChat {...props} fileName="paper.pdf" paperMode/>);
 expect(container.querySelector(".pdf-temporary-chat--paper")).not.toBeNull();
 expect(screen.getByRole('button',{name:/knowledge.pdfChatNew/})).toBeInTheDocument();
 expect(screen.queryByRole('button',{name:/knowledge.pdfChatSave/})).not.toBeInTheDocument();
 rerender(<PdfTemporaryChat {...props} fileName="notes.md"/>);
 expect(container.querySelector(".pdf-temporary-chat--paper")).toBeNull();
 expect(screen.getByRole('button',{name:/knowledge.pdfChatNew/})).toBeInTheDocument();
 expect(screen.getByRole('button',{name:/knowledge.pdfChatSave/})).toBeInTheDocument();
});

it('keeps ordinary PDFs in document chat when the library is not a paper collection',()=>{
 const {container}=render(<PdfTemporaryChat datasetId="d" documentId="manual" fileName="manual.pdf" paperMode={false} onClose={vi.fn()}/>);
 expect(container.querySelector('.pdf-temporary-chat--paper')).toBeNull();
 expect(screen.getByRole('button',{name:/knowledge.pdfChatSave/})).toBeInTheDocument();
 expect(screen.queryByText('Make sense of this paper')).toBeNull();
 expect(chatActions.composer).toMatchObject({composerVariant:'default',showModelSelector:true,modelSelectionDraft:true});
});

it("uses a draft model for the first TXT turn and the conversation model after confirmation", async () => {
  getDocumentParseStatus.mockResolvedValueOnce({ status: "parsed" });
  render(<PdfTemporaryChat datasetId="d" documentId="model-selection-txt" fileName="notes.txt" onClose={vi.fn()} />);
  await waitFor(() => expect(chatActions.composer.canChat).toBe(true));
  expect.soft(chatActions.composer).toMatchObject({
    composerVariant: "default",
    showModelSelector: true,
    modelSelectionDraft: true,
  });

  const draftId = chatActions.composer.sessionId as string;
  const prepare = vi.fn();
  const input = [{ input_type: "text", text: "What is the verification code?" }];
  const selection = { mode: "fixed", model_id: "model-a", source: "own" };
  chatActions.openSSE?.(input, ChatConversationsRequestActionEnum.ChatActionNext, {}, {
    __prepareClientConversationId: prepare,
    initial_model_selection: selection,
  });
  expect.soft(prepare).toHaveBeenCalledOnce();
  expect.soft(prepare).toHaveBeenCalledWith(draftId);
  expect(JSON.parse(requests.options[0].payload)).toMatchObject({
    conversation_id: draftId,
    initial_model_selection: selection,
    document_context: { dataset_id: "d", document_id: "model-selection-txt" },
  });

  // The backend echoes this same ID once it has created the conversation.
  const acknowledge = chatActions.composer.onConversationIdChange as (id: string) => void;
  act(() => acknowledge(draftId));
  expect(chatActions.composer).toMatchObject({ showModelSelector: true, modelSelectionDraft: false, sessionId: draftId });

  prepare.mockClear();
  chatActions.openSSE?.(input, ChatConversationsRequestActionEnum.ChatActionNext, {}, {
    __prepareClientConversationId: prepare,
  });
  expect(prepare).not.toHaveBeenCalled();
  const nextPayload = JSON.parse(requests.options[1].payload);
  expect(nextPayload.conversation_id).toBe(draftId);
  expect(nextPayload).not.toHaveProperty("initial_model_selection");
});

it('lets the workspace title bar start a new paper conversation without remounting chat',()=>{
 const ref=createRef<PdfTemporaryChatHandle>();
 const view=render(<PdfTemporaryChat ref={ref} datasetId="d" documentId="toolbar-new-chat" fileName="paper.pdf" paperMode onClose={vi.fn()}/>);
 const pane=view.container.querySelector('.pdf-temporary-chat');
 act(()=>ref.current?.startNewConversation());
 expect(chatActions.createNewChat).toHaveBeenCalledOnce();
 expect(view.container.querySelector('.pdf-temporary-chat')).toBe(pane);
});


it.each([ChatConversationsRequestActionEnum.ChatActionNext,ChatConversationsRequestActionEnum.ChatActionRegeneration])('keeps current paper scope on %s without an attached file or selected text',action=>{
 render(<PdfTemporaryChat datasetId="paper-dataset" documentId="current-paper" fileName="current.pdf" paperMode onClose={vi.fn()}/>);
 chatActions.openSSE?.([{query:'Explain the core contribution of this paper.'}],action,{}, {
  document_context:{dataset_id:'stale-dataset',document_id:'stale-paper'},
  conversation:{search_config:{dataset_list:[]}},
 });
 const payload=JSON.parse(requests.options[0].payload);
 expect(payload.action).toBe(action);
 expect(payload.surface).toBe('knowledge_document_preview');
 expect(payload.document_context).toEqual({dataset_id:'paper-dataset',document_id:'current-paper',file_name:'current.pdf',paper_assistant:true});
 expect(payload.conversation.search_config.dataset_list).toEqual([{id:'paper-dataset'}]);
 expect(payload.input).toEqual([{query:'Explain the core contribution of this paper.'}]);
});


describe("paper assistant workspace", () => {
  it("prepares each suggested question without sending it", () => {
    render(<PdfTemporaryChat datasetId="d" documentId="suggestions" fileName="paper.pdf" paperMode onClose={vi.fn()} />);
    for (const label of ["Research overview", "Core concepts and ideas", "How the paper unfolds", "Evidence for conclusions"]) {
      fireEvent.click(screen.getByRole("button", { name: new RegExp(label) }));
      expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ text: expect.any(String), appendCitations: true });
    }
    expect(chatActions.prepareMessage).toHaveBeenCalledTimes(4);
    expect(chatActions.sendMessage).not.toHaveBeenCalled();
    expect(requests.options).toHaveLength(0);
  });

  it("starts a fresh paper conversation from the header", () => {
    const onConversationChange = vi.fn();
    render(<PdfTemporaryChat datasetId="d" documentId="new-paper" fileName="paper.pdf" paperMode onClose={vi.fn()} onConversationChange={onConversationChange} />);
    fireEvent.click(screen.getByRole("button", { name: /knowledge.pdfChatNew/ }));
    expect(chatActions.createNewChat).toHaveBeenCalledOnce();
    expect(onConversationChange).toHaveBeenCalledWith(undefined);
  });

  it("removes dismissed source context from both composer and request", async () => {
    vi.useFakeTimers();
    const onClearSelection = vi.fn();
    const selection = { source: "pdf" as const, text: "A quoted result", page: 4 };
    render(<PdfTemporaryChat datasetId="d" documentId="quote" fileName="paper.pdf" paperMode selection={selection} onClearSelection={onClearSelection} onClose={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Remove source quote" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(onClearSelection).toHaveBeenCalledOnce();
    expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({ citeMessages: [] });
    fireEvent.click(screen.getByRole("button", { name: "Ask document" }));
    expect(JSON.parse(requests.options[0].payload).document_context.selected_text).toBeUndefined();
    expect(screen.queryByText("A quoted result")).not.toBeInTheDocument();
  });
});

it("localizes paper assistant and suggested questions in Chinese", async () => {
  locale.language = "zh-CN";
  getDocumentParseStatus.mockResolvedValueOnce({status:"parsed"});
  render(<PdfTemporaryChat datasetId="d" documentId="p" fileName="p.pdf" paperMode onClose={vi.fn()} />);
  await screen.findByText("论文已就绪");
  expect(screen.getByText("论文助手")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", {name:/研究内容概览/}));
  expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({text: expect.stringContaining("研究对象"), appendCitations:true});
  expect(screen.queryByText("Make sense of this paper")).toBeNull();
});

it("grounds each paper prompt in the current paper and asks for distinct evidence", () => {
  locale.language = "zh-CN";
  render(<PdfTemporaryChat datasetId="d" documentId="grounded-prompts" fileName="paper.pdf" paperMode onClose={vi.fn()} />);
  const cases = [
    ["研究内容概览", ["研究对象", "总体思路", "贡献"]],
    ["核心概念与观点", ["核心概念", "主要观点", "首次出现"]],
    ["论文如何展开", ["核心问题", "论证", "步骤"]],
    ["结论依据是什么", ["材料", "论据", "结论"]],
  ] as const;
  for (const [label, terms] of cases) {
    fireEvent.click(screen.getByRole("button", { name: new RegExp(label) }));
    const prepared = chatActions.prepareMessage.mock.lastCall?.[0];
    expect(prepared).toMatchObject({ appendCitations: true });
    for (const term of terms) expect(prepared.text).toContain(term);
    expect(prepared.text).not.toMatch(/baseline|消融/);
  }
  expect(chatActions.sendMessage).not.toHaveBeenCalled();
});

it('prepares the selection question with its citation without sending it',async()=>{
 vi.useFakeTimers();
 render(<PdfTemporaryChat datasetId="d" documentId="question-draft" fileName="paper.pdf" paperMode selection={{source:'pdf',text:'Original quote',page:2,question:'Why is this true?'}} onClose={vi.fn()}/>);
 await act(async()=>{await vi.advanceTimersByTimeAsync(50)});
 expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({text:'Why is this true?',citeMessage:'Original quote',appendCitations:true});
 expect(chatActions.sendMessage).not.toHaveBeenCalled();
});

it('sends quick explanation with the selected passage and current paper context',async()=>{
 getDocumentParseStatus.mockResolvedValueOnce({status:'parsed'});
 chatActions.sendMessage.mockImplementationOnce(async(params)=>{
   chatActions.openSSE?.([{query:'Explain this in the paper.'}],ChatConversationsRequestActionEnum.ChatActionNext,{},params);
   return true;
 });
 const props = { datasetId: "paper-library", documentId: "paper-1", fileName: "paper.pdf", paperMode: true, onClose: vi.fn() };
 const view = render(<PdfTemporaryChat {...props} />);
 const draftId = chatActions.composer.sessionId as string;
 useModelSelectionStore.getState().setSelection(draftId, { mode: "fixed", model_id: "reading-model-b", source: "own", version: 0 });
 view.rerender(<PdfTemporaryChat {...props} selection={{source:'pdf',text:'scaled dot-product attention',context:'Attention uses scaled dot products to score keys.',page:4,bbox:[10,20,30,40],question:'Explain this in the paper.',quickExplain:true}} />);
 await waitFor(()=>expect(chatActions.sendMessage).toHaveBeenCalledTimes(1));
 expect(chatActions.sendMessage).toHaveBeenCalledWith(expect.objectContaining({text:'Explain this in the paper.',citeMessage:'scaled dot-product attention',clearInput:false,fileList:[],document_context:expect.objectContaining({dataset_id:'paper-library',document_id:'paper-1',page:4,expand_paper_context:true})}));
 expect(chatActions.prepareMessage).not.toHaveBeenCalled();
 const payload = JSON.parse(requests.options.at(-1)!.payload);
 expect(payload.initial_model_selection).toEqual({ mode: "fixed", model_id: "reading-model-b", source: "own" });
 expect(payload.document_context).toMatchObject({
   dataset_id:'paper-library',document_id:'paper-1',page:4,bbox:[10,20,30,40],
   selected_text:'scaled dot-product attention',paragraph_text:'Attention uses scaled dot products to score keys.',expand_paper_context:true,
 });
});

it('answers a paper selection without waiting for a separate parse job',async()=>{
 getDocumentParseStatus.mockResolvedValueOnce({status:'not_requested'});
 render(<PdfTemporaryChat datasetId="paper-library" documentId="paper-2" fileName="paper.pdf" paperMode selection={{source:'pdf',text:'key result',page:2,quickExplain:true}} onClose={vi.fn()}/>);
 await waitFor(()=>expect(chatActions.sendMessage).toHaveBeenCalledOnce());
 expect(ensureDocumentParsed).not.toHaveBeenCalled();
 expect(chatActions.sendMessage).toHaveBeenCalledWith(expect.objectContaining({citeMessage:'key result',document_context:expect.objectContaining({document_id:'paper-2'})}));
});

it('leaves a quick explanation as a draft when parsing cannot start',async()=>{
 getDocumentParseStatus.mockResolvedValueOnce({status:'not_requested'});
 ensureDocumentParsed.mockResolvedValueOnce({status:'not_requested'});
 render(<PdfTemporaryChat datasetId="paper-library" documentId="paper-3" fileName="paper.pdf" selection={{source:'pdf',text:'model term',quickExplain:true}} onClose={vi.fn()}/>);
 await waitFor(()=>expect(ensureDocumentParsed).toHaveBeenCalledOnce());
 await waitFor(()=>expect(chatActions.prepareMessage).toHaveBeenCalledOnce());
 expect(chatActions.sendMessage).not.toHaveBeenCalled();
 expect(chatActions.prepareMessage).toHaveBeenCalledWith(expect.objectContaining({citeMessage:'model term'}));
});

 it('does not overwrite the chat draft when a quoted selection has a blank question',async()=>{
 vi.useFakeTimers();
 render(<PdfTemporaryChat datasetId="d" documentId="quote-preserves-draft" fileName="paper.pdf" paperMode selection={{source:'pdf',text:'Additional quote',page:2,question:'   '}} onClose={vi.fn()}/>);
 await act(async()=>{await vi.advanceTimersByTimeAsync(50)});
 expect(chatActions.prepareMessage).toHaveBeenLastCalledWith({citeMessage:'Additional quote',appendCitations:true});
 expect(chatActions.sendMessage).not.toHaveBeenCalled();
 });

describe("parse actions across document switches", () => {
  it.each([
    ["prepare", "resolve"], ["prepare", "reject"],
    ["retry", "resolve"], ["retry", "reject"],
    ["quick explanation", "resolve"], ["quick explanation", "reject"],
  ] as const)("ignores an old %s %s after switching documents", async (action, outcome) => {
    let resolve!: (value: { status: string }) => void;
    let reject!: (reason: Error) => void;
    const pending = new Promise<{ status: string }>((accept, fail) => { resolve = accept; reject = fail; });
    const request = action === "retry" ? retryDocumentParsed : ensureDocumentParsed;
    request.mockReturnValueOnce(pending);
    getDocumentParseStatus.mockResolvedValueOnce({ status: action === "retry" ? "failed" : "not_requested" })
      .mockResolvedValueOnce({ status: "unknown", error: { message: "Document B status" } });
    const props = { datasetId: "dataset-a", fileName: "source.pdf", onClose: vi.fn() };
    const view = render(<PdfTemporaryChat {...props} documentId="document-a"
      selection={action === "quick explanation" ? { source: "pdf", text: "A quote", quickExplain: true } : undefined} />);
    await act(async () => { await Promise.resolve(); });
    if (action !== "quick explanation") {
      fireEvent.click(screen.getByRole("button", { name: action === "retry" ? "knowledge.pdfChatRetryParse" : "Prepare document" }));
    }
    expect(request).toHaveBeenCalledWith("dataset-a", "document-a");
    view.rerender(<PdfTemporaryChat {...props} documentId="document-b" />);
    await screen.findByText("Document B status");
    await act(async () => {
      if (outcome === "resolve") resolve({ status: "parsed" });
      else reject(new Error("Document A failed"));
    });
    expect(screen.getByText("Document B status")).toBeInTheDocument();
    expect(screen.getByText("knowledge.pdfChatUnknown")).toBeInTheDocument();
    expect(chatActions.composer.canChat).toBe(false);
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(2);
    expect(chatActions.sendMessage).not.toHaveBeenCalled();
  });
});

it("ignores the first visit's quick parse result after returning A to B to A", async () => {
  let resolve!: (value: { status: string }) => void;
  ensureDocumentParsed.mockReturnValueOnce(new Promise(accept => { resolve = accept; }));
  getDocumentParseStatus.mockResolvedValueOnce({ status: "not_requested" })
    .mockResolvedValueOnce({ status: "parsed" })
    .mockResolvedValueOnce({ status: "unknown", error: { message: "Current A status unavailable" } });
  const props = { datasetId: "dataset-a", fileName: "source.pdf", onClose: vi.fn() };
  const view = render(<PdfTemporaryChat {...props} documentId="document-a"
    selection={{ source: "pdf", text: "First visit quote", quickExplain: true }} />);
  await act(async () => { await Promise.resolve(); });
  expect(ensureDocumentParsed).toHaveBeenCalledOnce();
  view.rerender(<PdfTemporaryChat {...props} documentId="document-b" />);
  await screen.findByText("knowledge.pdfChatParsed");
  view.rerender(<PdfTemporaryChat {...props} documentId="document-a" />);
  await screen.findByText("Current A status unavailable");
  await act(async () => { resolve({ status: "parsed" }); });
  expect(screen.getByText("Current A status unavailable")).toBeInTheDocument();
  expect(chatActions.composer.canChat).toBe(false);
  expect(getDocumentParseStatus).toHaveBeenCalledTimes(3);
  expect(chatActions.sendMessage).not.toHaveBeenCalled();
});

it("keeps B's prepare busy until B settles after A's old request settles", async () => {
  let resolveA!: (value: { status: string }) => void;
  let resolveB!: (value: { status: string }) => void;
  ensureDocumentParsed.mockReturnValueOnce(new Promise(accept => { resolveA = accept; }))
    .mockReturnValueOnce(new Promise(accept => { resolveB = accept; }));
  getDocumentParseStatus.mockResolvedValueOnce({ status: "not_requested" })
    .mockResolvedValueOnce({ status: "not_requested" })
    .mockResolvedValueOnce({ status: "not_requested" });
  const props = { datasetId: "dataset-a", fileName: "source.pdf", onClose: vi.fn() };
  const view = render(<PdfTemporaryChat {...props} documentId="document-a" />);
  fireEvent.click(await screen.findByRole("button", { name: /Prepare document/ }));
  expect(screen.getByRole("button", { name: /Prepare document/ })).toHaveClass("ant-btn-loading");
  view.rerender(<PdfTemporaryChat {...props} documentId="document-b" />);
  const prepareB = await screen.findByRole("button", { name: /Prepare document/ });
  expect(prepareB).not.toHaveClass("ant-btn-loading");
  fireEvent.click(prepareB);
  expect(prepareB).toHaveClass("ant-btn-loading");
  await act(async () => { resolveA({ status: "parsing" }); });
  expect(screen.getByRole("button", { name: /Prepare document/ })).toHaveClass("ant-btn-loading");
  expect(getDocumentParseStatus).toHaveBeenCalledTimes(2);
  await act(async () => { resolveB({ status: "parsing" }); });
  expect(screen.getByRole("button", { name: /Prepare document/ })).not.toHaveClass("ant-btn-loading");
  expect(getDocumentParseStatus).toHaveBeenCalledTimes(3);
  expect(ensureDocumentParsed).toHaveBeenNthCalledWith(2, "dataset-a", "document-b");
});

describe("selected paper figure", () => {
  const props = { datasetId: "ds", documentId: "paper", fileName: "paper.pdf", paperMode: true, onClose: vi.fn() };
  const figure = (page: number) => ({
    source: "pdf" as const, text: `Figure ${page}`, page, context: `Caption ${page}`,
    figure: { preview: "data:image/png;base64,iVBORw0KGgo=", blockId: `image-${page}` },
  });
  const send = () => (chatActions.composer.onComposerSend as (p: {text: string}) => Promise<boolean>)({text: "Explain this arrow"});

  it("submits only the last selected crop with its matching caption and page", async () => {
    uploadCrop.mockResolvedValueOnce("/uploads/figure.png");
    const view = render(<PdfTemporaryChat {...props} selection={figure(1)} />);
    view.rerender(<PdfTemporaryChat {...props} selection={figure(2)} />);
    await act(async () => { expect(await send()).toBe(true); });
    expect(chatActions.sendMessage).toHaveBeenCalledWith(expect.objectContaining({
      text: "Explain this arrow", citeMessages: ["Figure 2"],
      referencedFiles: [{input_type: "image", filename: "paper-figure-p2.png", uri: "/uploads/figure.png"}],
      document_context: expect.objectContaining({document_id: "paper", page: 2, paragraph_text: "Caption 2", figure_block_id: "image-2"}),
    }));
    expect(chatActions.composer.onComposerSend).toBeUndefined();
  });

  it("does not send a cancelled crop when its upload finishes later", async () => {
    let finish!: (uri: string) => void;
    uploadCrop.mockImplementationOnce(() => new Promise<string>(resolve => { finish = resolve; }));
    render(<PdfTemporaryChat {...props} selection={figure(3)} />);
    const pending = send();
    await waitFor(() => expect(finish).toBeDefined());
    fireEvent.click(screen.getByRole("button", {name: "Remove selected figure"}));
    finish("/uploads/old.png");
    expect(await pending).toBe(false);
    expect(chatActions.sendMessage).not.toHaveBeenCalled();
  });
});

it("uses the verified paper structure without polling for semantic chunks", () => {
  render(<PdfTemporaryChat datasetId="kb" documentId="ir-only" fileName="paper.pdf" paperMode paperSourceReady onClose={vi.fn()}/>);
  expect(chatActions.composer.canChat).toBe(true);
  expect(getDocumentParseStatus).not.toHaveBeenCalled();
});

it("restores a complete paged chat atomically and clears the previous selection only after success", async () => {
  const ref = createRef<PdfTemporaryChatHandle>();
  const onChange = vi.fn();
  const onClear = vi.fn();
  const getHistory = vi.fn().mockResolvedValueOnce({data: {history: [{id:"new"}], next_page_token:"older"}})
    .mockRejectedValueOnce(new Error("older page failed"));
  const api = {conversationServiceGetConversationHistory: getHistory, conversationServiceGetChatStatus: vi.fn().mockResolvedValue({data:{}})};
  vi.mocked(ChatServiceApi).mockReturnValue(api as unknown as ReturnType<typeof ChatServiceApi>);
  const row = { conversation_id:"other", display_name:"Attention", summary:"", update_time:"" };
  render(<PdfTemporaryChat ref={ref} paperMode paperSourceReady datasetId="d" documentId="atomic" fileName="paper.pdf"
    selection={{source:"pdf", text:"original excerpt", page:1}} onClearSelection={onClear} onConversationChange={onChange} onClose={vi.fn()} />);
  await act(async () => { expect(await ref.current!.openConversation(row)).toBe(false); });
  expect(chatActions.createNewChat).not.toHaveBeenCalled();
  expect(onChange).not.toHaveBeenCalled();
  expect(onClear).not.toHaveBeenCalled();
  expect(screen.getByText("original excerpt")).toBeInTheDocument();

  getHistory.mockResolvedValueOnce({data:{history:[{id:"new"}],next_page_token:"older"}})
    .mockResolvedValueOnce({data:{history:[{id:"new"},{id:"old"}]}});
  await act(async () => { expect(await ref.current!.openConversation(row)).toBe(true); });
  expect(buildChatMessageListFromHistory).toHaveBeenCalledWith([{id:"new"},{id:"old"}],{isGenerating:false});
  expect(onChange).toHaveBeenCalledWith("other","Attention");
  expect(onClear).toHaveBeenCalledOnce();
  expect(chatActions.prepareMessage).toHaveBeenCalledWith({text:"",citeMessages:[]});
  expect(screen.queryByText("original excerpt")).toBeNull();
});

it("ignores a late history response after the reader starts a new conversation", async () => {
  const ref = createRef<PdfTemporaryChatHandle>();
  let resolve!: (value: unknown) => void;
  vi.mocked(ChatServiceApi).mockReturnValue({
    conversationServiceGetConversationHistory: () => new Promise(done => { resolve = done; }),
    conversationServiceGetChatStatus: () => Promise.resolve({data:{}}),
  } as unknown as ReturnType<typeof ChatServiceApi>);
  const changed = vi.fn();
  render(<PdfTemporaryChat ref={ref} datasetId="d" documentId="late" fileName="p.pdf" onClose={vi.fn()} onConversationChange={changed} />);
  const request = ref.current!.openConversation({conversation_id:"old",display_name:"A",summary:"",update_time:""});
  act(() => ref.current!.startNewConversation());
  await act(async () => { resolve({data:{history:[]}}); expect(await request).toBe(false); });
  expect(changed).toHaveBeenCalledTimes(1);
  expect(changed).toHaveBeenCalledWith(undefined);
});

it("keeps the open chat unless the deleted conversation is current", async () => {
  const ref = createRef<PdfTemporaryChatHandle>();
  const remove = vi.fn().mockResolvedValue({});
  vi.mocked(ChatServiceApi).mockReturnValue({
    conversationServiceGetConversationHistory: () => Promise.resolve({data:{history:[]}}),
    conversationServiceGetChatStatus: () => Promise.resolve({data:{}}),
    conversationServiceDeleteConversation: remove,
  } as unknown as ReturnType<typeof ChatServiceApi>);
  const changed = vi.fn();
  const props = { datasetId: "d", documentId: "delete-test", fileName: "paper.pdf", paperMode: true, paperSourceReady: true, onClose: vi.fn() };
  render(<PdfTemporaryChat {...props} ref={ref} onConversationChange={changed} />);
  await act(async () => {
    await ref.current!.openConversation({ conversation_id: "current", display_name: "Current", summary: "", update_time: "" });
  });
  changed.mockClear();

  await act(async () => { await ref.current!.deleteConversation("other"); });
  expect(remove).toHaveBeenLastCalledWith({ conversation: "other" });
  expect(changed).not.toHaveBeenCalled();

  await act(async () => { await ref.current!.deleteConversation("current"); });
  expect(remove).toHaveBeenLastCalledWith({ conversation: "current" });
  expect(changed.mock.calls).toEqual([[undefined]]);
  fireEvent.click(screen.getByRole("button", { name: "Ask document" }));
  expect(JSON.parse(requests.options[0].payload).conversation_id).not.toBe("current");
});

describe("paper preparation recovery", () => {
  const props = { datasetId: "library", documentId: "unparsed", fileName: "paper.pdf", paperMode: true, onClose: vi.fn() };

  it("offers manual PDF parsing when chat status returns 502 and waits for the viewer to verify the source", async () => {
    getDocumentParseStatus.mockRejectedValueOnce(new Error("上游服务错误")).mockRejectedValueOnce(new Error("上游服务错误"));
    const structure = { canWrite: true, loading: false, state: {status:"not_requested" as const}, start: vi.fn(), refresh: vi.fn(), starting: false };
    const view = render(<PdfTemporaryChat {...props} structure={structure}/>);
    await screen.findByText("knowledge.pdfChatNotParsed");
    expect(screen.queryByText("上游服务错误")).toBeNull();
    expect(chatActions.composer.disabledReason).toBe("knowledge.pdfChatNotParsed");
    fireEvent.click(screen.getByRole("button", {name:"knowledge.pdfChatRefreshStatus"}));
    await screen.findByText("knowledge.pdfChatNotParsed");
    expect(structure.refresh).toHaveBeenCalledOnce();
    expect(structure.start).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", {name:"Parse PDF"}));
    expect(structure.start).toHaveBeenCalledWith(false);
    expect(ensureDocumentParsed).not.toHaveBeenCalled();
    view.rerender(<PdfTemporaryChat {...props} structure={{...structure,state:{status:"running"}}}/>);
    expect(screen.getByText("Parsing PDF…")).toBeVisible();
    expect(screen.queryByRole("button",{name:"Parse PDF"})).toBeNull();
    view.rerender(<PdfTemporaryChat {...props} structure={{...structure,state:{status:"ready"}}}/>);
    expect(chatActions.composer.canChat).toBe(false);
    view.rerender(<PdfTemporaryChat {...props} structure={{...structure,state:{status:"ready"}}} paperSourceReady/>);
    expect(chatActions.composer.canChat).toBe(true);
    expect(screen.queryByText("上游服务错误")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent("Paper ready");
  });

  it("never shows historical task summaries and retains the new rejection", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({status:"failed",error:{message:"no tasks submitted successfully"}});
    retryDocumentParsed.mockResolvedValueOnce({status:"failed",error:{message:"kb has no algorithm binding: kb-internal"}});
    render(<PdfTemporaryChat {...props}/>);
    await screen.findByText("knowledge.pdfChatSubmissionReasonMissing");
    expect(screen.queryByText(/no tasks submitted/i)).toBeNull();
    fireEvent.click(screen.getByRole("button",{name:"knowledge.pdfChatRetryParse"}));
    await screen.findByText("knowledge.pdfChatMissingBinding");
    expect(screen.queryByText(/kb-internal/)).toBeNull();
    expect(getDocumentParseStatus).toHaveBeenCalledOnce();
  });

  it("lets the reader prepare text if the ready PDF structure cannot be verified", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({status: "not_requested"});
    ensureDocumentParsed.mockResolvedValueOnce({status: "parsed"});
    const structure = { canWrite: true, loading: false, state: {status: "ready" as const}, start: vi.fn(), refresh: vi.fn(), starting: false };
    render(<PdfTemporaryChat {...props} structure={structure} paperSourceReady={false}/>);
    fireEvent.click(await screen.findByRole("button", {name: "Prepare document"}));
    expect(chatActions.composer.canChat).toBe(false);
    await waitFor(() => expect(chatActions.composer.canChat).toBe(true));
    expect(structure.start).not.toHaveBeenCalled();
    expect(ensureDocumentParsed).toHaveBeenCalledOnce();
  });

  it.each(["not_requested", "failed"] as const)("offers independent PDF parsing for %s while text preparation is still running", async status => {
    getDocumentParseStatus.mockResolvedValueOnce({status: "parsing"});
    const structure = { canWrite: true, loading: false, state: {status}, start: vi.fn(), refresh: vi.fn(), starting: false };
    render(<PdfTemporaryChat {...props} structure={structure}/>);
    fireEvent.click(await screen.findByRole("button", {name: "Parse PDF"}));
    expect(structure.start).toHaveBeenCalledWith(false);
    expect(ensureDocumentParsed).not.toHaveBeenCalled();
  });

  it("retains a rejected prepare until a manual refresh when GET cannot confirm the submission", async () => {
    getDocumentParseStatus.mockResolvedValueOnce({status: "not_requested"})
      .mockRejectedValueOnce(new Error("Status unavailable"))
      .mockResolvedValueOnce({status: "not_requested"});
    ensureDocumentParsed.mockRejectedValueOnce(new Error("Prepare denied"));
    render(<PdfTemporaryChat {...props}/>);
    fireEvent.click(await screen.findByRole("button", {name: "Prepare document"}));
    await screen.findByText("Prepare denied");
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole("button", {name: "knowledge.pdfChatRefreshStatus"}));
    await screen.findByText("knowledge.pdfChatNotParsed");
    expect(screen.queryByText("Prepare denied")).toBeNull();
  });

  it("replaces an unconfirmed receipt when another task reaches the same terminal failure", async () => {
    const stale = { status: "failed", task_id: "previous", error: { message: "Persistent failure" } };
    getDocumentParseStatus.mockResolvedValueOnce(stale).mockResolvedValueOnce({ ...stale, task_id: "new" });
    retryDocumentParsed.mockResolvedValueOnce({ status: "unknown", error: { message: "Not confirmed" } });
    render(<PdfTemporaryChat {...props}/>);
    fireEvent.click(await screen.findByRole("button", { name: "knowledge.pdfChatRetryParse" }));
    await waitFor(() => expect(getDocumentParseStatus).toHaveBeenCalledTimes(2));
    expect(await screen.findByText("Persistent failure")).toBeVisible();
    expect(screen.queryByText("Not confirmed")).toBeNull();
  });

  it.each(["rejected", "unconfirmed"])("keeps the %s retry error when GET still returns the old failed task", async result => {
    const stale = {status: "failed", error: {message: "Previous failure"}};
    getDocumentParseStatus.mockResolvedValueOnce(stale).mockResolvedValueOnce(stale);
    if (result === "rejected") retryDocumentParsed.mockRejectedValueOnce(new Error("Retry denied"));
    else retryDocumentParsed.mockResolvedValueOnce({status: "unknown", error: {message: "Retry denied"}});
    render(<PdfTemporaryChat {...props}/>);
    fireEvent.click(await screen.findByRole("button", {name: "knowledge.pdfChatRetryParse"}));
    await screen.findByText("Retry denied");
    expect(screen.queryByText("Previous failure")).toBeNull();
    expect(getDocumentParseStatus).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole("button", {name: "knowledge.pdfChatRefreshStatus"}));
    await screen.findByText("knowledge.pdfChatParsing");
    expect(screen.queryByText("Retry denied")).toBeNull();
  });
});
