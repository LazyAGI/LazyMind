import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from "react";
import { Tooltip, Alert, Button, message } from "antd";
import { CloseOutlined, MessageOutlined, PlusOutlined, SaveOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { ChatConversationsRequestActionEnum, type Query } from "@/api/generated/chatbot-client";
import { AgentAppsAuth } from "@/components/auth";
import ChatContainerComponent, {
  type ChatImperativeProps,
} from "@/modules/chat/components/newChatContainer";
import { uploadFileInChunks } from "@/modules/chat/utils/chunkUpload";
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
import type { DocumentChatSelection } from "./types";
import type { ChatConfig } from "@/modules/chat/components/ChatConfigs";
import type { DocumentTranslationRequest } from "./types";
import { getDocumentConversations, getDocumentTranscript, type DocumentConversation } from "./history";
import { clearCachedPdfChat, readCachedPdfChat, touchCachedPdfChat } from "./cache";
import { getDocumentParseStatus, ensureDocumentParsed, retryDocumentParsed, type DocumentParseResult } from "@/modules/knowledge/api/pdfArtifacts";
import type { PdfIRController } from "../../api/pdfIR";
import PaperStructureRecovery, { preparingStructure } from "../PaperStructureRecovery";
import { useChatModelProviderGuard } from "@/modules/chat/hooks/useChatModelProviderGuard";
import { toChatModelSelectionRequest, useModelSelectionStore } from "@/modules/chat/store/modelSelection";

interface PdfTemporaryChatProps {
  datasetId: string;
  documentId: string;
  fileName: string;
  paperMode?: boolean;
  paperSourceReady?: boolean;
  structure?: PdfIRController;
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
  deleteConversation: (id: string) => Promise<void>;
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
    ...(selection?.figure ? { selection_kind: "figure", figure_block_id: selection.figure.blockId } : {}),
    selected_text: selection?.text,
    paragraph_text: selection?.context,
    ...(selection?.quickExplain ? { expand_paper_context: true } : {}),
  };
}

function scopedDocumentContext(
  datasetId: string,
  documentId: string,
  fileName: string,
  selection: DocumentChatSelection | undefined,
  snapshot: unknown,
) {
  if (
    snapshot && typeof snapshot === "object" && !Array.isArray(snapshot) &&
    (snapshot as Record<string, unknown>).dataset_id === datasetId &&
    (snapshot as Record<string, unknown>).document_id === documentId
  ) {
    return { ...snapshot, dataset_id: datasetId, document_id: documentId, file_name: fileName };
  }
  return documentContextForSelection(datasetId, documentId, fileName, selection?.figure ? undefined : selection);
}

const PdfTemporaryChat = forwardRef<PdfTemporaryChatHandle, PdfTemporaryChatProps>(function PdfTemporaryChat({
  datasetId,
  documentId,
  fileName,
  paperMode = false,
  paperSourceReady = false,
  structure,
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
  const figureSendPending = useRef<DocumentChatSelection>();
  const mounted = useRef(true);
  const [uploadingFigure, setUploadingFigure] = useState<DocumentChatSelection>();
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const sendFigureQuestion: ChatImperativeProps["sendMessage"] = async params => {
    const selected = activeSelectionRef.current;
    if (!selected?.figure || figureSendPending.current === selected) return false;
    const conversationAtSend = conversationIdRef.current;
    figureSendPending.current = selected;
    setUploadingFigure(selected);
    try {
      const blob = await (await fetch(selected.figure.preview)).blob();
      const file = new File([blob], `paper-figure-p${selected.page}.png`, { type: "image/png" });
      const uri = await uploadFileInChunks(file);
      const chat = chatRef.current;
      if (!mounted.current || !chat || selected !== activeSelectionRef.current
          || conversationAtSend !== conversationIdRef.current) return false;
      const sent = await chat.sendMessage({
        ...params,
        citeMessages: [selected.text],
        referencedFiles: [...(params.referencedFiles || []), { input_type: "image", uri, filename: file.name }],
        document_context: documentContextForSelection(datasetId, documentId, fileName, selected),
      });
      if (sent && mounted.current && selected === activeSelectionRef.current) {
        setDismissedSelection(selected);
        onClearSelection?.();
      }
      return sent;
    } catch (error) {
      message.error(getLocalizedErrorMessage(error));
      return false;
    } finally {
      if (figureSendPending.current === selected) {
        figureSendPending.current = undefined;
        if (mounted.current) setUploadingFigure(undefined);
      }
    }
  };

  const handledTranslationRequestRef = useRef(0);
  const pendingTranslationRef = useRef<(DocumentTranslationRequest & { conversationId: string }) | null>(null);
  const [conversationId, setConversationId] = useState(initialConversationIdRef.current);
  const [conversationCreated, setConversationCreated] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [restartKey, setRestartKey] = useState(0);
  const [chatConfig, setChatConfig] = useState<ChatConfig>({ knowledgeBaseId: [datasetId] });
  const [observedParseState, setParseState] = useState<DocumentParseResult["status"] | "loading">("loading");
  const preparingPdf = isPaper && preparingStructure(structure);
  const paperNotParsed = isPaper && structure && !structure.loading && structure.state.status === "not_requested";
  const parseState = isPaper && paperSourceReady ? "parsed"
    : preparingPdf && observedParseState !== "parsed" ? "parsing"
    : paperNotParsed && observedParseState === "unknown" ? "not_requested" : observedParseState;
  const hasSource = parseState === "parsed" || (isPaper && Boolean(activeSelection?.text.trim()));
  const [parseError, setParseError] = useState("");
  const [lastTask, setLastTask] = useState<string>();
  const [submissionFailure, setSubmissionFailure] = useState<{message: string; previous?: string; previousTask?: string}>();
  const parseErrorDescription = () => {
    const reason = submissionFailure?.message || parseError;
    if (/no algorithm binding|缺少解析算法绑定/i.test(reason)) return t("knowledge.pdfChatMissingBinding");
    if (/no tasks submitted successfully|^2001797$|没有任务提交成功/i.test(reason)) return t("knowledge.pdfChatSubmissionReasonMissing");
    if (/dynamic_ocr_auth|ocr_auth.{0,40}mineru.{0,40}not set/i.test(reason)) {
      return <span>{t("knowledge.pdfChatParserRequired")} <a href="/settings?section=model_defaults&service=parsing">{t("pdfFormula.configureService")}</a></span>;
    }
    if (submissionFailure) return reason;
    if (parseState === "failed" && (reason === t("knowledge.pdfChatParseReasonUnknown") ||
        reason === "解析服务未返回具体原因，请根据任务 ID 检查任务记录。")) {
      return <>{t("knowledge.pdfChatParseReasonUnknown")}{lastTask && <> <code>{lastTask}</code></>}</>;
    }
    if (paperNotParsed && structure.canWrite && observedParseState === "unknown") {
      return zh ? "无法读取问答正文状态。可直接解析 PDF，完成后即可提问。" : "Cannot check chat text. Parse the PDF to ask questions.";
    }
    return parseError;
  };
  const [parseAttempt, setParseAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);

  const parseScopeRef = useRef(0);
  useEffect(() => {
    // Invalidate pending actions on document switches (including A → B → A)
    // and unmount, without cancelling work already accepted by the server.
    parseScopeRef.current += 1;
    setLastTask(undefined);
    setRetrying(false);
    setSubmissionFailure(undefined);
    return () => { parseScopeRef.current += 1; };
  }, [datasetId, documentId]);

  const requestParse = async (retry: boolean) => {
    if (retrying || preparingPdf) return;
    const scope = parseScopeRef.current;
    setRetrying(true);
    setSubmissionFailure(undefined);
    try {
      const result = await (retry ? retryDocumentParsed : ensureDocumentParsed)(datasetId, documentId);
      if (scope !== parseScopeRef.current) return;
      if (result?.status === "failed") {
        setLastTask(result.task_id);
        setParseState("failed");
        setParseError(result.error?.message || t("knowledge.pdfChatParseReasonUnknown"));
        return;
      }
      if (result?.status === "parsed") {
        setParseState("parsed");
        setParseError("");
        return;
      }
      if (result?.status === "unknown") {
        setSubmissionFailure({
          message: result.error?.message || (zh ? "无法确认解析任务是否已提交，请重新检查状态。" : "Submission not confirmed. Check the parsing status again."),
          previous: retry ? parseError : undefined,
          previousTask: lastTask,
        });
      }
      setParseAttempt(value => value + 1);
    } catch (error) {
      if (scope !== parseScopeRef.current) return;
      setSubmissionFailure({ message: getLocalizedErrorMessage(error), previous: retry ? parseError : undefined, previousTask: lastTask });
      setParseAttempt(value => value + 1);
    } finally {
      if (scope === parseScopeRef.current) setRetrying(false);
    }
  };

  useEffect(() => {
    if (isPaper && paperSourceReady) {
      setSubmissionFailure(undefined);
      return;
    }
    // Observation never creates paid parsing work.
    let cancelled = false;
    setParseState("loading");
    setParseError("");
    let timer: number | undefined;
    const poll = async () => {
      try {
        const result = await getDocumentParseStatus(datasetId, documentId);
        if (cancelled) return;
        setLastTask(result.task_id);
        setParseState(result.status);
        const reason = result.error?.message || (result.status === "failed" ? t("knowledge.pdfChatParseReasonUnknown") : "");
        setParseError(reason);
        // A POST can time out before its outcome is known. The next GET may
        // still describe the previous failure or have no task to report.
        if (result.status === "parsing" || result.status === "parsed") setSubmissionFailure(undefined);
        if (result.status === "failed" && result.error?.message) {
          setSubmissionFailure(failure => failure?.previous === reason && (!result.task_id || result.task_id === failure.previousTask) ? failure : undefined);
        }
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
  const deletedConversations = useRef(new Set<string>());
  const activeTitle = useRef("");
  const openConversation = async (row: DocumentConversation) => {
    const version = ++historyVersion.current;
    const id = row.conversation_id;
    try {
      const [history, status] = await Promise.all([
        getDocumentTranscript(id, () => version === historyVersion.current),
        ChatServiceApi().conversationServiceGetChatStatus({ conversationId: id }),
      ]);
      if (historyVersion.current !== version || deletedConversations.current.has(id) || !chatRef.current) return false;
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
      if (activeSelection.figure) {
        chatRef.current.prepareMessage({ citeMessages: [] });
        return;
      }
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
        setSubmissionFailure({ message: getLocalizedErrorMessage(error) });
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

  const openSSE = (
    input: Query[],
    action: ChatConversationsRequestActionEnum,
    callbacks: Record<string, (event: CustomEvent) => void>,
    extras?: Record<string, unknown>,
  ) => {
    ++historyVersion.current;
    const { __prepareClientConversationId: prepareClientConversationId, ...requestExtras } = extras ?? {};
    // The server echoes this client-generated ID when creating the conversation.
    // Register it so the composer can switch from its draft to the saved model.
    if (!conversationCreated) {
      if (typeof prepareClientConversationId === "function") prepareClientConversationId(conversationId);
      // Quick explanations and other imperative sends bypass the composer.
      requestExtras.initial_model_selection ??= toChatModelSelectionRequest(
        useModelSelectionStore.getState().selections[conversationId],
      );
    }
    if (!activeTitle.current) activeTitle.current = input.find(item => item.text?.trim())?.text?.trim() || "";
    return new SSE(CHAT_STREAM_URL, {
      method: Method.POST,
      headers: {
        "Content-Type": "application/json",
        Accept: "text/event-stream",
        ...AgentAppsAuth.getAuthHeaders(),
      },
      timeout: 1800000,
      payload: JSON.stringify({
        ...requestExtras,
        action,
        conversation_id: conversationId,
        conversation: {
          ...(!isPaper && { display_name: t("knowledge.pdfChatTitle", { fileName }) }),
          search_config: { dataset_list: [{ id: datasetId }] },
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
        document_context: {
          ...scopedDocumentContext(datasetId, documentId, fileName, activeSelection, extras?.document_context),
          ...(isPaper ? { paper_assistant: !input.some(item => item.input_type && item.input_type !== "text") &&
            !(Array.isArray(extras?.mentions) && extras.mentions.length) } : {}),
        },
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

  const deleteConversation = async (id: string) => {
    await ChatServiceApi().conversationServiceDeleteConversation({ conversation: id });
    deletedConversations.current.add(id);
    if (conversationIdRef.current === id) startNewConversation();
    else if (readCachedPdfChat(documentId)?.conversationId === id) clearCachedPdfChat(documentId);
    onHistoryChange?.();
  };

  useImperativeHandle(ref, () => ({ startNewConversation, openConversation, deleteConversation }));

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

  const refreshStatus = <Button size="small" disabled={retrying} onClick={() => {
    setSubmissionFailure(undefined);
    structure?.refresh();
    setParseAttempt(value => value + 1);
  }}>{t("knowledge.pdfChatRefreshStatus")}</Button>;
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
        {isPaper && !newConversationInToolbar && <Tooltip title={t("knowledge.pdfChatNew")}><Button type="text" icon={<PlusOutlined />} aria-label={t("knowledge.pdfChatNew")} onClick={() => void startNewConversation()} /></Tooltip>}
        <Button type="text" icon={<CloseOutlined />} aria-label={t("common.close")} onClick={onClose} />
      </header>
      {isPaper && parseState === "parsed" && <div className="paper-assistant-ready" role="status"><span />{copy.ready}<span className="paper-assistant-ready__scope">{copy.scope}</span></div>}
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
            {activeSelection.figure ? (zh ? "已选图片" : "Selected figure") : copy.quote}{activeSelection.page ? (zh ? ` · 第 ${activeSelection.page} 页` : ` · Page ${activeSelection.page}`) : ""}
          </button>
          <Button type="text" size="small" icon={<CloseOutlined />} aria-label={activeSelection.figure ? (zh ? "取消选图" : "Remove selected figure") : copy.remove} onClick={() => {
            setDismissedSelection(activeSelection);
            preparedSelectionRef.current = activeSelection;
            chatRef.current?.prepareMessage({ citeMessages: [] });
            onClearSelection?.();
          }} />
        </div>
        {activeSelection.figure && <img className="paper-assistant-figure-preview" src={activeSelection.figure.preview} alt={activeSelection.text} />}
        <blockquote>{activeSelection.text}</blockquote>
        {activeSelection.figure && uploadingFigure === activeSelection && <span role="status">{zh ? "正在上传选图…" : "Uploading figure…"}</span>}
      </div>}
      <div className="pdf-temporary-chat__body">
        {!hasSource && parseState === "parsing" ? (
          <Alert className="pdf-temporary-chat__parse-status" type="info" showIcon
            message={preparingPdf ? (zh ? "正在解析 PDF…" : "Parsing PDF…") : t("knowledge.pdfChatParsing")}
            description={!preparingPdf && <>{t("knowledge.pdfChatParsingHint")}
              {isPaper && structure?.canWrite && !structure.loading && structure.state.status !== "ready" &&
                <div className="pdf-temporary-chat__parse-actions"><PaperStructureRecovery controller={structure}/></div>}
            </>} />
        ) : null}
        {parseState === "parsed" && !isPaper ? (
          <Alert className="pdf-temporary-chat__parse-status" type="success" showIcon message={t("knowledge.pdfChatParsed")} />
        ) : null}
        {!hasSource && parseState === "failed" ? (
          <Alert className="pdf-temporary-chat__parse-status" type="error" showIcon message={t("knowledge.pdfChatParseFailed")}
            description={<>
              <div className="pdf-temporary-chat__parse-reason">{parseErrorDescription()}</div>
              <div className="pdf-temporary-chat__parse-actions">
                {submissionFailure && refreshStatus}
                {structure?.canWrite !== false && <Button size="small" loading={retrying} onClick={() => void requestParse(true)}>{t("knowledge.pdfChatRetryParse")}</Button>}
                {isPaper && structure && <PaperStructureRecovery controller={structure} disabled={retrying}/>}
              </div>
            </>} />
        ) : null}
        {!hasSource && ["loading", "unknown", "not_requested"].includes(parseState) && <Alert
          className="pdf-temporary-chat__parse-status"
          type={parseState === "unknown" ? "warning" : "info"}
          showIcon
          message={t(parseState === "loading" ? "knowledge.pdfChatChecking" : parseState === "not_requested" ? "knowledge.pdfChatNotParsed" : "knowledge.pdfChatUnknown")}
          description={parseState !== "loading" && <>
            <div className="pdf-temporary-chat__parse-reason">{parseErrorDescription()}</div>
            <div className="pdf-temporary-chat__parse-actions">
              {refreshStatus}
              {isPaper && structure?.canWrite && <PaperStructureRecovery controller={structure} disabled={retrying}/>}
              {(!isPaper || !structure?.canWrite || ["failed", "unavailable", "ready"].includes(structure.state.status)) &&
                <Button size="small" loading={retrying} onClick={() => void requestParse(false)}>{zh ? '准备文档' : 'Prepare document'}</Button>}
            </div>
          </>}
        />}
        <ChatContainerComponent
          ref={chatRef}
          onComposerSend={activeSelection?.figure ? sendFigureQuestion : undefined}
          initialCard={isPaper ? <PaperQuestions datasetId={datasetId} documentId={documentId}
            language={zh ? "zh" : "en"} ready={parseState === "loading" ? undefined : parseState === "parsed"}
            onPrepare={text => chatRef.current?.prepareMessage({ text, appendCitations: true })} /> : undefined}
          canChat={hasSource}
          disabledReason={hasSource ? undefined : t(parseState === "failed" ? "knowledge.pdfChatParseFailed" : parseState === "parsing" ? "knowledge.pdfChatParsing" : parseState === "loading" ? "knowledge.pdfChatChecking" : parseState === "not_requested" ? "knowledge.pdfChatNotParsed" : "knowledge.pdfChatUnknown")}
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
          showModelSelector
          composerVariant={isPaper ? "paper" : "default"}
          paperFollowUps={isPaper}
          modelSelectionDraft={!conversationCreated}
          allowLocalWorkspace={false}
          fixedThinkingDepth="low"
        />
      </div>
    </aside>
  );
});

export default PdfTemporaryChat;
