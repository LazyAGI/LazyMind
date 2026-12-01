import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from "react";
import { Alert, Button, Space, message } from "antd";
import { CloseOutlined, MessageOutlined, PlusOutlined, SaveOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { ChatConversationsRequestActionEnum, type Query } from "@/api/generated/chatbot-client";
import { AgentAppsAuth } from "@/components/auth";
import ChatContainerComponent, {
  type ChatImperativeProps,
} from "@/modules/chat/components/newChatContainer";
import { Method, SSE } from "@/modules/chat/utils/sse";
import {
  CHAT_RESUME_STREAM_URL,
  CHAT_STREAM_URL,
  ChatServiceApi,
} from "@/modules/chat/utils/request";
import { axiosInstance, BASE_URL, getLocalizedErrorMessage } from "@/components/request";
import { emitConversationActivity } from "@/modules/chat/utils/conversationActivity";
import { buildChatMessageListFromHistory } from "@/modules/chat/utils/message";
import "./index.scss";
import PaperQuestions from "./PaperQuestions";
import { PaperExplainerPreviewContext } from "@/modules/chat/components/MarkdownViewer/PaperExplainerPreviewContext";
import ExplainerV2Brief, { type V2DocumentOptions } from "./ExplainerV2Brief";
import ExplainerBrief, { type ExplainerRoute } from "./ExplainerBrief";
import type { DocumentChatSelection } from "./types";
import type { ChatConfig } from "@/modules/chat/components/ChatConfigs";
import type { DocumentTranslationRequest } from "./types";
import { getDocumentConversations, getDocumentTranscript, type DocumentConversation } from "./history";
import { clearCachedPdfChat, readCachedPdfChat, touchCachedPdfChat } from "./cache";
import { getDocumentParseStatus, ensureDocumentParsed, retryDocumentParsed, type DocumentParseResult } from "@/modules/knowledge/api/pdfArtifacts";
import { toChatModelSelectionRequest, useModelSelectionStore } from "@/modules/chat/store/modelSelection";
import { useChatModelProviderGuard } from "@/modules/chat/hooks/useChatModelProviderGuard";

interface PdfTemporaryChatProps {
  datasetId: string;
  documentId: string;
  fileName: string;
  paperMode?: boolean;
  paperSourceReady?: boolean;
  newConversationInToolbar?: boolean;
  selection?: DocumentChatSelection;
  translationRequest?: DocumentTranslationRequest | null;
  onConversationChange?: (conversationId?: string, title?: string) => void;
  onHistoryChange?: () => void;
  onClose: () => void;
  onClearSelection?: () => void;
  onNavigateSelection?: (selection: DocumentChatSelection) => void;
}

export interface PdfTemporaryChatHandle {
  startNewConversation: () => void;
  openConversation: (row: DocumentConversation) => Promise<boolean>;
}

function newPreviewConversationId() {
  const suffix = typeof crypto.randomUUID === "function"
    ? crypto.randomUUID().replace(/-/g, "")
    : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
  return `pdf-${suffix}`.slice(0, 36);
}

export function documentContextForSelection(
  datasetId: string,
  documentId: string,
  fileName: string,
  selection?: DocumentChatSelection,
) {
  return {
    dataset_id: datasetId,
    document_id: documentId,
    file_name: fileName,
    page: selection?.page,
    bbox: selection?.bbox,
    segment_id: selection?.segmentId,
    segment_number: selection?.segmentNumber,
    segment_group: selection?.group,
    selected_text: selection?.text,
    paragraph_text: selection?.context,
    ...(selection?.quickExplain ? { expand_paper_context: true } : {}),
  };
}

function isExplainerRoute(route: unknown) {
  return route === "harness" || route === "harness_draft" || route === "harness_v2";
}

function isIndependentExplainer(context?: Record<string, unknown>) {
  return isExplainerRoute(context?.technical_explainer) && context?.include_current_paper === false;
}

function scopedDocumentContext(
  datasetId: string,
  documentId: string,
  fileName: string,
  selection: DocumentChatSelection | undefined,
  snapshot: unknown,
): Record<string, unknown> {
  if (snapshot && typeof snapshot === "object") {
    const context = snapshot as Record<string, unknown>;
    const { technical_explainer, duration_minutes, include_current_paper } = context;
    const options = {
      ...(typeof context.approved_script === "string" && { approved_script: context.approved_script }),
      ...(technical_explainer === "harness_v2" && context.explainer_brief ? { explainer_brief: context.explainer_brief } : {}),
      ...(technical_explainer === "harness_v2" && context.explainer_revision ? { explainer_revision: context.explainer_revision } : {}),
      ...(technical_explainer === "harness_v2" && context.explainer_resume_run_id ? { explainer_resume_run_id: context.explainer_resume_run_id } : {}),
    };
    if (isIndependentExplainer(context)) {
      return { technical_explainer, duration_minutes, include_current_paper: false, ...options };
    }
    // Restored history contains the choice to reference the paper, but no file
    // identifiers. Re-bind it to the current reader before replaying the turn.
    if (include_current_paper === true && !context.dataset_id && !context.document_id &&
      isExplainerRoute(technical_explainer)) {
      return { technical_explainer, duration_minutes, include_current_paper, ...options, dataset_id: datasetId, document_id: documentId, file_name: fileName };
    }
  }
  if (
    snapshot && typeof snapshot === "object" && !Array.isArray(snapshot) &&
    (snapshot as Record<string, unknown>).dataset_id === datasetId &&
    (snapshot as Record<string, unknown>).document_id === documentId
  ) {
    return { ...snapshot, dataset_id: datasetId, document_id: documentId, file_name: fileName };
  }
  return documentContextForSelection(datasetId, documentId, fileName, selection);
}

const PdfTemporaryChat = forwardRef<PdfTemporaryChatHandle, PdfTemporaryChatProps>(function PdfTemporaryChat({
  datasetId,
  documentId,
  fileName,
  paperMode = false,
  paperSourceReady = false,
  newConversationInToolbar = false,
  selection,
  translationRequest,
  onConversationChange,
  onHistoryChange,
  onClose,
  onClearSelection,
  onNavigateSelection,
}: PdfTemporaryChatProps, ref) {
  const { t, i18n } = useTranslation();
  const { vlmReady } = useChatModelProviderGuard();
  const zh = (i18n?.resolvedLanguage || i18n?.language || "en").startsWith("zh");
  const copy = zh ? {
    assistant:"论文助手", hint:"细读论文，随时提问。", ready:"论文已就绪", scope:"回答基于当前文档", quote:"原文摘录", page:"第", remove:"移除原文摘录", companion:"阅读助手"
  } : {
    assistant:"Paper assistant", hint:"Read closely. Ask freely.", ready:"Paper ready", scope:"Answers grounded in this document", quote:"Source quote", page:"Page", remove:"Remove source quote", companion:"Your reading companion"
  };
  const isPaper = paperMode;
  const [dismissedSelection, setDismissedSelection] = useState<DocumentChatSelection>();
  const activeSelection = selection !== dismissedSelection ? selection : undefined;
  const chatRef = useRef<ChatImperativeProps>(null);
  const initialConversationIdRef = useRef(newPreviewConversationId());
  const conversationIdRef = useRef(initialConversationIdRef.current);
  const preparedSelectionRef = useRef<DocumentChatSelection>();
  const requestedQuickParseRef = useRef<DocumentChatSelection>();
  const activeSelectionRef = useRef<DocumentChatSelection>();
  activeSelectionRef.current = activeSelection;
  const handledTranslationRequestRef = useRef(0);
  const pendingTranslationRef = useRef<(DocumentTranslationRequest & { conversationId: string }) | null>(null);
  const [conversationId, setConversationId] = useState(initialConversationIdRef.current);
  const [conversationCreated, setConversationCreated] = useState(false);
  const [streaming, setStreaming] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [restartKey, setRestartKey] = useState(0);
  const [chatConfig, setChatConfig] = useState<ChatConfig>({ knowledgeBaseId: [datasetId] });
  const [observedParseState, setParseState] = useState<DocumentParseResult["status"] | "loading">("loading");
  const parseState = isPaper && paperSourceReady ? "parsed" : observedParseState;
  const hasSource = parseState === "parsed" || (isPaper && Boolean(activeSelection?.text.trim()));
  const [parseError, setParseError] = useState("");
  const parseErrorDescription = /dynamic_ocr_auth|ocr_auth.{0,40}mineru.{0,40}not set/i.test(parseError)
    ? <span>{t("knowledge.pdfChatParserRequired")} <a href="/settings?section=model_defaults&service=parsing">{t("pdfFormula.configureService")}</a></span>
    : parseError;
  const [parseAttempt, setParseAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);

  const parseScopeRef = useRef(0);
  useEffect(() => {
    // Invalidate pending actions on document switches (including A → B → A)
    // and unmount, without cancelling work already accepted by the server.
    parseScopeRef.current += 1;
    setRetrying(false);
    return () => { parseScopeRef.current += 1; };
  }, [datasetId, documentId]);

  const requestParse = async (retry: boolean) => {
    const scope = parseScopeRef.current;
    setRetrying(true);
    try {
      await (retry ? retryDocumentParsed : ensureDocumentParsed)(datasetId, documentId);
      if (scope !== parseScopeRef.current) return;
      setParseAttempt(value => value + 1);
    } catch (error) {
      if (scope !== parseScopeRef.current) return;
      setParseError(getLocalizedErrorMessage(error));
      setParseAttempt(value => value + 1);
    } finally {
      if (scope === parseScopeRef.current) setRetrying(false);
    }
  };

  useEffect(() => {
    if (isPaper && paperSourceReady) return;
    // Observation never creates paid parsing work.
    let cancelled = false;
    setParseState("loading");
    setParseError("");
    let timer: number | undefined;
    const poll = async () => {
      try {
        const result = await getDocumentParseStatus(datasetId, documentId);
        if (cancelled) return;
        setParseState(result.status);
        setParseError(result.error?.message || (result.status === "failed" ? t("knowledge.pdfChatParseReasonUnknown") : ""));
        if (result.status === "parsing") timer = window.setTimeout(poll, 1000);
      } catch (error) {
        if (cancelled) return;
        setParseState("unknown");
        setParseError(getLocalizedErrorMessage(error));
      }
    };
    void poll();
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [datasetId, documentId, parseAttempt, isPaper, paperSourceReady]);

  useEffect(() => {
    conversationIdRef.current = conversationId;
  }, [conversationId]);

  const historyVersion = useRef(0);
  const activeTitle = useRef("");
  const openConversation = async (row: DocumentConversation) => {
    const version = ++historyVersion.current;
    const id = row.conversation_id;
    try {
      const [history, status] = await Promise.all([
        getDocumentTranscript(id, () => version === historyVersion.current),
        ChatServiceApi().conversationServiceGetChatStatus({ conversationId: id }),
      ]);
      if (historyVersion.current !== version || !chatRef.current) return false;
      const generating = Boolean(status.data?.is_generating);
      const list = buildChatMessageListFromHistory(history, { isGenerating: generating });
      if (id !== conversationIdRef.current) {
        chatRef.current.createNewChat();
        chatRef.current.prepareMessage({ text: "", citeMessages: [] });
      }
      activeTitle.current = row.display_name;
      conversationIdRef.current = id;
      setConversationId(id);
      setConversationCreated(true);
      setSaved(false);
      touchCachedPdfChat(documentId, id);
      if (activeSelectionRef.current) {
        setDismissedSelection(activeSelectionRef.current);
        onClearSelection?.();
      }
      chatRef.current.replaceMessageList(id, list);
      onConversationChange?.(id, row.display_name);
      if (generating) chatRef.current.openResumeSSE?.(id);
      return true;
    } catch {
      return false;
    }
  };

  useEffect(() => {
    const version = ++historyVersion.current;
    const controller = new AbortController();
    const cached = readCachedPdfChat(documentId);
    if (cached) {
      void getDocumentConversations(datasetId, documentId, controller.signal, cached.conversationId)
        .then(([row]) => {
          if (row && version === historyVersion.current) void openConversation(row);
        }).catch(() => {});
    }
    return () => { ++historyVersion.current; controller.abort(); };
    // Restore only when entering this document, before the user starts another chat.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datasetId, documentId]);

  useEffect(() => {
    if (!activeSelection) return;
    if (activeSelection.quickExplain) return;
    if (preparedSelectionRef.current === activeSelection) return;
    let attempts = 0;
    const sendWhenReady = () => {
      if (preparedSelectionRef.current === activeSelection) return;
      if (!chatRef.current && attempts < 10) {
        attempts += 1;
        timer = window.setTimeout(sendWhenReady, 50);
        return;
      }
      if (!chatRef.current) return;
      preparedSelectionRef.current = activeSelection;
      chatRef.current.prepareMessage({
        ...(activeSelection.question?.trim() ? {text: activeSelection.question.trim()} : {}),
        citeMessage: activeSelection.text,
        appendCitations: true,
      });
    };
    let timer = window.setTimeout(sendWhenReady, 50);
    return () => window.clearTimeout(timer);
  }, [restartKey, selection, activeSelection]);

  useEffect(() => {
    if (!activeSelection?.quickExplain || preparedSelectionRef.current === activeSelection) return;
    if (!hasSource && (parseState === "loading" || parseState === "parsing")) return;
    const request = activeSelection;
    const question = request.question?.trim() || t("knowledge.pdfQuickExplainPrompt");
    const prepareForRetry = () => {
      if (activeSelectionRef.current !== request) return;
      preparedSelectionRef.current = request;
      chatRef.current?.prepareMessage({ text: question, citeMessage: request.text, appendCitations: true, appendText: true });
      message.warning(t("knowledge.pdfQuickExplainSendFailed"));
    };
    if (!hasSource && parseState === "not_requested" && requestedQuickParseRef.current !== request) {
      requestedQuickParseRef.current = request;
      const scope = parseScopeRef.current;
      setParseState("parsing");
      void ensureDocumentParsed(datasetId, documentId).then(result => {
        if (scope !== parseScopeRef.current) return;
        setParseState(result.status);
        setParseError(result.error?.message || "");
        if (result.status === "not_requested") prepareForRetry();
        if (result.status === "parsing") setParseAttempt(value => value + 1);
      }).catch(error => {
        if (scope !== parseScopeRef.current) return;
        setParseError(getLocalizedErrorMessage(error));
        setParseState("failed");
        setParseAttempt(value => value + 1);
      });
      return;
    }
    let attempts = 0;
    let timer: number;
    const sendWhenReady = () => {
      if (activeSelectionRef.current !== request || preparedSelectionRef.current === request) return;
      if (!chatRef.current) {
        if (attempts++ < 10) timer = window.setTimeout(sendWhenReady, 50);
        return;
      }
      preparedSelectionRef.current = request;
      if (!hasSource) { prepareForRetry(); return; }
      const conversationAtSend = conversationIdRef.current;
      void chatRef.current.sendMessage({
        text: question,
        citeMessage: request.text,
        clearInput: false,
        fileList: [],
        document_context: documentContextForSelection(datasetId, documentId, fileName, request),
      })
        .then(sent => {
          if (activeSelectionRef.current !== request || conversationIdRef.current !== conversationAtSend) return;
          if (!sent) { prepareForRetry(); return; }
          setDismissedSelection(request);
          onClearSelection?.();
        }).catch(prepareForRetry);
    };
    timer = window.setTimeout(sendWhenReady, 50);
    return () => window.clearTimeout(timer);
  }, [activeSelection, parseState, hasSource, restartKey, datasetId, documentId, fileName, onClearSelection, t]);

  const sendExplainer = async (text: string, includePaper: boolean, options: V2DocumentOptions | {
    technical_explainer: ExplainerRoute; duration_minutes: number; approved_script?: string;
  }) => {
    const chat = chatRef.current;
    if (!chat) return false;
    return chat.sendMessage({
      text,
      fileList: [],
      citeMessages: [],
      clearInput: false,
      initial_model_selection: conversationCreated
        ? undefined
        : toChatModelSelectionRequest(useModelSelectionStore.getState().selections[conversationId]),
      document_context: {
        ...(includePaper ? { dataset_id: datasetId, document_id: documentId, file_name: fileName } : {}),
        include_current_paper: includePaper,
        ...options,
      },
    });
  };

  const generateExplainer = (route: ExplainerRoute, text: string, minutes: number, includePaper: boolean, approvedScript?: string) =>
    sendExplainer(text, includePaper, { technical_explainer: route, duration_minutes: minutes, approved_script: approvedScript });

  const openSSE = (
    input: Query[],
    action: ChatConversationsRequestActionEnum,
    callbacks: Record<string, (event: CustomEvent) => void>,
    extras?: Record<string, unknown>,
  ) => {
    ++historyVersion.current;
    if (!activeTitle.current) activeTitle.current = input.find(item => item.text?.trim())?.text?.trim() || "";
    const context = scopedDocumentContext(datasetId, documentId, fileName, activeSelection, extras?.document_context);
    if (isExplainerRoute(context.technical_explainer)) {
      delete context.paper_assistant;
    } else if (isPaper) {
      context.paper_assistant = !input.some(item => item.input_type && item.input_type !== "text") &&
        !(Array.isArray(extras?.mentions) && extras.mentions.length);
    }
    return new SSE(CHAT_STREAM_URL, {
      method: Method.POST,
      headers: {
        "Content-Type": "application/json",
        Accept: "text/event-stream",
        ...AgentAppsAuth.getAuthHeaders(),
      },
      timeout: 1800000,
      payload: JSON.stringify({
        ...extras,
        action,
        conversation_id: conversationId,
        conversation: {
          ...(!isPaper && { display_name: t("knowledge.pdfChatTitle", { fileName }) }),
          ...(!isIndependentExplainer(context) && { search_config: { dataset_list: [{ id: datasetId }] } }),
        },
        models: [t("chat.lazyMindModel")],
        surface: "knowledge_document_preview",
        stream: true,
        input,
        thinking_depth: "low",
        mode: "auto",
        basic_chat_only: true,
        create_time: new Date().toISOString(),
        initial_conversation_settings: {
          enable_workflow: false,
          enable_subagent: false,
          ephemeral: true,
          persistent_ephemeral: true,
          source_type: "pdf_preview",
          source_dataset_id: datasetId,
          source_document_id: documentId,
          source_display_name: fileName,
        },
        document_context: context,
      }),
      callbacks,
    });
  };

  const openResumeSSE = (
    id: string,
    callbacks: Record<string, (event: CustomEvent) => void>,
    cursor?: { historyId?: string; afterSequence?: number },
  ) => new SSE(CHAT_RESUME_STREAM_URL, {
    method: Method.POST,
    headers: {
      "Content-Type": "application/json",
      Accept: "text/event-stream",
      ...AgentAppsAuth.getAuthHeaders(),
    },
    timeout: 1800000,
    payload: JSON.stringify({
      conversation_id: id,
      history_id: cursor?.historyId,
      after_sequence: cursor?.afterSequence,
    }),
    callbacks,
  });

  const startNewConversation = (keepSelection = false) => {
    ++historyVersion.current;
    activeTitle.current = "";
    clearCachedPdfChat(documentId);
    if (isPaper && !keepSelection) {
      if (selection) { setDismissedSelection(selection); onClearSelection?.(); }
      chatRef.current?.prepareMessage({ text: "", citeMessages: [] });
    }
    chatRef.current?.createNewChat();
    const nextId = newPreviewConversationId();
    setConversationId(nextId);
    conversationIdRef.current = nextId;
    setConversationCreated(false);
    setSaved(false);
    preparedSelectionRef.current = undefined;
    setRestartKey((key) => key + 1);
    onConversationChange?.(undefined);
    return nextId;
  };

  useImperativeHandle(ref, () => ({ startNewConversation, openConversation }));

  useEffect(() => {
    if (!translationRequest || handledTranslationRequestRef.current === translationRequest.id) return;
    handledTranslationRequestRef.current = translationRequest.id;
    const nextId = startNewConversation(true);
    pendingTranslationRef.current = { ...translationRequest, conversationId: nextId };
  // startNewConversation intentionally creates a fresh chat for each explicit request.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [translationRequest]);

  useEffect(() => {
    const request = pendingTranslationRef.current;
    if (!request || request.conversationId !== conversationId) return;
    pendingTranslationRef.current = null;
    const timer = window.setTimeout(async () => {
      const sent = await chatRef.current?.sendMessage({
        text: "请结合引用内容所在句子完成翻译。若引用是单词或短语，先给出其在当前语境下最合适的中文释义，再用一句话解释所在句子的含义；若引用是完整句子或段落，直接给出准确、自然、简洁的中文译文。不要搜索文档，不要复述任务，不要添加无关背景。",
        citeMessage: request.selection.text,
        clearInput: true,
      });
      if (sent && conversationIdRef.current === request.conversationId) {
        // Mark the selection consumed so a pending preparation cannot restore it.
        preparedSelectionRef.current = request.selection;
        chatRef.current?.prepareMessage({ text: "", citeMessages: [] });
      }
    }, 0);
    return () => window.clearTimeout(timer);
  }, [conversationId, restartKey]);

  const saveConversation = async () => {
    const id = conversationIdRef.current;
    if (!id || id.startsWith("temp_")) return;
    setSaving(true);
    try {
      await axiosInstance.post(
        `${BASE_URL}/api/core/conversations/${encodeURIComponent(id)}:promote`,
      );
      setSaved(true);
      emitConversationActivity({ conversationId: id });
      message.success(t("knowledge.pdfChatSaved"));
      onHistoryChange?.();
    } finally {
      setSaving(false);
    }
  };

  return (
    <aside
      className={`pdf-temporary-chat${isPaper ? " pdf-temporary-chat--paper" : ""}`}
      aria-label={t("knowledge.pdfChatPanelLabel")}
      onPointerDown={() => conversationCreated && touchCachedPdfChat(documentId, conversationIdRef.current)}
      onKeyDown={() => conversationCreated && touchCachedPdfChat(documentId, conversationIdRef.current)}
      onWheel={() => conversationCreated && touchCachedPdfChat(documentId, conversationIdRef.current)}
      onFocus={() => conversationCreated && touchCachedPdfChat(documentId, conversationIdRef.current)}
    >
      <header className="pdf-temporary-chat__header">
        <div>
          <MessageOutlined />
          <strong>{isPaper ? copy.assistant : t("knowledge.pdfChatPanelLabel")}</strong>
          <span>{isPaper ? copy.hint : t("knowledge.pdfChatTemporaryHint")}</span>
        </div>
        {isPaper && !newConversationInToolbar && <Button type="text" icon={<PlusOutlined />} aria-label={t("knowledge.pdfChatNew")} title={t("knowledge.pdfChatNew")} onClick={() => void startNewConversation()} />}
        <Button type="text" icon={<CloseOutlined />} aria-label={t("common.close")} onClick={onClose} />
      </header>
      {isPaper && <div className="paper-assistant-ready">
        {parseState === "parsed" && <>
          <span role="status">{copy.ready}</span>
          <span className="paper-assistant-ready__scope">{copy.scope}</span>
        </>}
        <div className="paper-assistant-explainers">
          <ExplainerBrief key={`v1-${conversationId}`} zh={zh} paperReady={parseState === "parsed"} disabled={streaming} onGenerate={generateExplainer} />
          <ExplainerV2Brief key={`v2-${conversationId}`} zh={zh} paperReady={parseState === "parsed"} disabled={streaming} onGenerate={sendExplainer} />
        </div>
      </div>}
      {!isPaper && <div className="pdf-temporary-chat__actions">
        {!newConversationInToolbar && <Button size="small" icon={<PlusOutlined />} onClick={() => void startNewConversation()}>
          {t("knowledge.pdfChatNew")}
        </Button>}
        <Button
          size="small"
          type="primary"
          icon={<SaveOutlined />}
          loading={saving}
          disabled={!conversationCreated || saved}
          onClick={() => void saveConversation()}
        >
          {t("knowledge.pdfChatSave")}
        </Button>
      </div>}
      {isPaper && activeSelection && <div className="paper-assistant-quote">
        <div className="paper-assistant-quote__heading">
          <button type="button" disabled={!onNavigateSelection} onClick={() => onNavigateSelection?.(activeSelection)}>
            {copy.quote}{activeSelection.page ? (zh ? ` · 第 ${activeSelection.page} 页` : ` · Page ${activeSelection.page}`) : ""}
          </button>
          <Button type="text" size="small" icon={<CloseOutlined />} aria-label={copy.remove} onClick={() => {
            setDismissedSelection(activeSelection);
            preparedSelectionRef.current = activeSelection;
            chatRef.current?.prepareMessage({ citeMessages: [] });
            onClearSelection?.();
          }} />
        </div>
        <blockquote>{activeSelection.text}</blockquote>
      </div>}
      <div className="pdf-temporary-chat__body">
        {!hasSource && parseState === "parsing" ? (
          <Alert className="pdf-temporary-chat__parse-status" type="info" showIcon message={t("knowledge.pdfChatParsing")} description={t("knowledge.pdfChatParsingHint")} />
        ) : null}
        {parseState === "parsed" && !isPaper ? (
          <Alert className="pdf-temporary-chat__parse-status" type="success" showIcon message={t("knowledge.pdfChatParsed")} />
        ) : null}
        {!hasSource && parseState === "failed" ? (
          <Alert className="pdf-temporary-chat__parse-status" type="error" showIcon message={t("knowledge.pdfChatParseFailed")} description={parseErrorDescription} action={<Button size="small" loading={retrying} onClick={() => void requestParse(true)}>{t("knowledge.pdfChatRetryParse")}</Button>} />
        ) : null}
        {!hasSource && ["loading", "unknown", "not_requested"].includes(parseState) && <Alert
          className="pdf-temporary-chat__parse-status"
          type={parseState === "loading" ? "info" : "warning"}
          showIcon
          message={t(parseState === "loading" ? "knowledge.pdfChatChecking" : parseState === "not_requested" ? "knowledge.pdfChatNotParsed" : "knowledge.pdfChatUnknown")}
          description={parseErrorDescription}
          action={parseState !== "loading" ? <Space><Button size="small" onClick={() => setParseAttempt(value => value + 1)}>{t("knowledge.pdfChatRefreshStatus")}</Button><Button size="small" loading={retrying} onClick={() => void requestParse(false)}>{i18n.language.startsWith("zh") ? '准备文档' : 'Prepare document'}</Button></Space> : undefined}
        />}
        <PaperExplainerPreviewContext.Provider value={isPaper ? "paper_reader" : undefined}>
        <ChatContainerComponent
          ref={chatRef}
          initialCard={isPaper ? <PaperQuestions datasetId={datasetId} documentId={documentId}
            language={zh ? "zh" : "en"} ready={parseState === "loading" ? undefined : parseState === "parsed"}
            onPrepare={text => chatRef.current?.prepareMessage({ text, appendCitations: true })} /> : undefined}
          canChat={hasSource}
          disabledReason={hasSource ? undefined : t(parseState === "failed" ? "knowledge.pdfChatParseFailed" : parseState === "parsing" ? "knowledge.pdfChatParsing" : parseState === "loading" ? "knowledge.pdfChatChecking" : "knowledge.pdfChatUnknown")}
          canSendWithoutChat={isPaper ? isIndependentExplainer : undefined}
          onStreamingChange={setStreaming}
          sessionId={conversationId}
          onOpenSSE={openSSE}
          onOpenResumeSSE={openResumeSSE}
          onConversationIdChange={(id) => {
            if (!id) return;
            setConversationId(id);
            setConversationCreated(true);
            touchCachedPdfChat(documentId, id);
            onConversationChange?.(id, activeTitle.current);
            onHistoryChange?.();
          }}
          parseErrorData={(data) => data}
          setIsChatContent={() => {}}
          showHistoryButton={false}
          chatConfig={chatConfig}
          setChatConfig={setChatConfig}
          setChatConfigFn={setChatConfig}
          initialConversationSettings={{ enable_workflow: false, enable_subagent: false }}
          conversationTrailEnabled={conversationCreated}
          showThinkingDepth={false}
          showSkillDeposit={false}
          showConversationConfig={false}
          vlmReady={vlmReady}
          showModelSelector={isPaper}
          composerVariant={isPaper ? "paper" : "default"}
          modelSelectionDraft={isPaper && !conversationCreated}
          allowLocalWorkspace={false}
          fixedThinkingDepth="low"
        />
        </PaperExplainerPreviewContext.Provider>
      </div>
    </aside>
  );
});

export default PdfTemporaryChat;
