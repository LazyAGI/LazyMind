import { useTranslation } from "react-i18next";
import { emitConversationGroupsChanged } from "../../../conversationOrganizer/api";
import { getLocalizedErrorMessage } from "@/components/request";
import { useEffect, useRef, useState, type RefObject } from "react";
import { message, Modal, notification } from "antd";
import type { ChatModelSwitchRecord } from "@/api/generated/core-client";
import { formatModelSwitchLabel } from "@/modules/chat/utils/modelSwitchDisplay";
import { useNavigate } from "react-router-dom";
import { requestConversationStatusRefresh } from "@/modules/chat/utils/conversationStatusEvents";
import {
  ChatConversationsRequestActionEnum,
  ChatConversationsResponseFinishReasonEnum,
} from "@/api/generated/chatbot-client";
import { allowedImageTypes } from "../../ImageUpload";
import type {
  ChatFileList,
  ChatInputImperativeProps,
  SendMessageParams,
} from "../../ChatInput/types";
import { RoleTypes } from "@/modules/chat/constants/common";
import {
  CHAT_AUTO_ADVANCE_EVENT,
  CHAT_KNOWLEDGE_CONFIRMATION_EVENT,
  type ChatKnowledgeConfirmationDetail,
  CHAT_FFMPEG_DEPENDENCY_MISSING_EVENT,
  CHAT_MEDIA_CAPABILITY_MISSING_EVENT,
  CHAT_MODEL_SWITCH_EVENT,
  CHAT_MODEL_SELECTION_CHANGED_EVENT,
  type ChatModelSwitchNoticeDetail,
  CHAT_WORKFLOW_STEP_FEEDBACK_EVENT,
  type ChatAutoAdvanceDetail,
  type ChatWorkflowStepFeedbackDetail,
} from "@/modules/chat/constants/chat";
import { streamManager, type RunTerminal } from "@/modules/chat/utils/StreamManager";
import { MailConfirmationReplayStore, mailConfirmationMetadata, mailConfirmationTurnSignature } from "@/modules/chat/utils/mailConfirmationReplay";
import { ChatServiceApi, type ConversationFollowUp } from "@/modules/chat/utils/request";
import type { RealtimeRefusal } from "@/modules/chat/utils/realtimeTransport";
import UIUtils from "@/modules/chat/utils/ui";
import {
  emitConversationActivity,
  emitConversationListRefresh,
} from "@/modules/chat/utils/conversationActivity";
import {
  buildChatMessageListFromHistory,
  getRegenerationInputs,
  mergeChatMessageLists,
  mergeAskPending,
  stripAskUserReceipt,
} from "@/modules/chat/utils/message";
import { mergeChatStreamDelta } from "@/modules/chat/utils/streamDelta";
import { appendAcceptedSteering, applySteeringTimeline, assignKnowledgeConfirmations, assignSteeringIntent } from "@/modules/chat/utils/steeringTimeline";
import { splitModelOutputContent, splitThinkingContent, thinkingActivityDelta } from "@/modules/chat/utils/thinking";
import {
  buildCitedMessageText,
  MAX_CITE_MESSAGE_COUNT,
} from "../utils/citeMessage";
import { useFeaturedSelectionStore } from "@/modules/chat/store/featuredSelection";
import { getFileUrls } from "../utils/fileInputs";
import type { ChatContainerProps, ChatImperativeProps } from "../types";
import type { useUserMessageEdit } from "./useUserMessageEdit";
import { useChatScroll } from "./useChatScroll";
import { waitForRuntimeCapability } from "@/runtime/readiness";
import {
  idleStreamRecoveryState,
  isTemporaryStreamFailure,
  preserveProviderRetryAfterReconciliation,
  recoveryActionAfterFailure,
  recoveryDelayForAttempt,
  removeTrailingEmptyAssistantPlaceholder,
  StreamRecoveryRegistry,
  STREAM_RECOVERY_MAX_ATTEMPTS,
  STREAM_RECOVERY_SUCCESS_DURATION_MS,
  type StreamRecoveryEntry,
  type StreamRecoveryViewState,
} from "@/modules/chat/utils/streamRecovery";
import {
  MEDIA_CAPABILITY_DEPENDENCY_MISSING,
  mediaCapabilityDependencySignature,
  isCurrentCapabilityFailure,
  parseMediaCapabilityDependency,
  type MediaCapabilityDependencyDetail,
} from "@/modules/chat/utils/mediaCapabilityDependency";
import { useTaskCenterStore } from "@/modules/chat/store/taskCenter";
import { useWorkflowStore } from "@/modules/chat/store/workflowPanel";
import { listToolAssets } from "@/modules/memory/toolApi";
import {
  applyChatStreamFailure,
  parseCoreChatStreamError,
  parseWorkspaceCreationError,
} from "@/modules/chat/utils/chatStreamError";

type UserEditApi = ReturnType<typeof useUserMessageEdit>;
type RuntimeWaitingOperation = "chat" | "workflow";
type WorkflowAskReceipt = {
  historyId: string;
  check: (retry?: boolean) => Promise<boolean | undefined>;
  restoreUnanswered: () => void;
};

const MEDIA_CAPABILITY_PENDING_STORAGE_PREFIX = "chat-capability-pending:";

function hasTerminalChatRun(record?: {
  run_terminal?: { status?: string } | null;
  run_status?: string | null;
}): boolean {
  const status = record?.run_terminal?.status || record?.run_status;
  return status === "completed" || status === "failed" ||
    status === "interrupted" || status === "cancelled";
}

function pendingMediaCapabilityStorageKey(conversationId: string): string {
  return `${MEDIA_CAPABILITY_PENDING_STORAGE_PREFIX}${conversationId}`;
}

interface UseChatConversationOptions {
  canChat: boolean;
  disabledReason?: string;
  onOpenSSE: ChatContainerProps["onOpenSSE"];
  onOpenResumeSSE?: ChatContainerProps["onOpenResumeSSE"];
  onConversationIdChange?: ChatContainerProps["onConversationIdChange"];
  setIsChatContent: ChatContainerProps["setIsChatContent"];
  clearStorePendingMessage: () => void;
  clearCiteMessages: () => void;
  chatInputRef: RefObject<ChatInputImperativeProps>;
  thinkingCollapseMap: Map<string, boolean>;
  getUserEdit: () => UserEditApi | undefined;
  isModelSelectionSaving?: () => boolean;
  isWorkspacePermissionSaving?: () => boolean;
  concurrentStream?: boolean;
  onRequestPendingChange?: (pending: boolean) => void;
  t: (key: string, values?: Record<string, unknown>) => string;
}

export function useChatConversation({
  canChat,
  disabledReason,
  onOpenSSE,
  onOpenResumeSSE,
  onConversationIdChange,
  setIsChatContent,
  clearStorePendingMessage,
  clearCiteMessages,
  chatInputRef,
  thinkingCollapseMap,
  getUserEdit,
  isModelSelectionSaving,
  isWorkspacePermissionSaving,
  concurrentStream = false,
  onRequestPendingChange,
  t,
}: UseChatConversationOptions) {
  const { i18n } = useTranslation();
  const navigate = useNavigate();
  const [modelFallbackNotification, modelFallbackNotificationHolder] = notification.useNotification({
    placement: "bottomRight", duration: 0, pauseOnHover: false, stack: false,
  });
  const seenModelSwitchesRef = useRef(new Set<string>());
  const lastMainSelectionSwitchRef = useRef("");
  const modelFallbackTimersRef = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  const sseRef = useRef<any>(null);
  const activeStreamRef = useRef(false);
  const fileRef = useRef<any>(null);
  const currentConversationIdRef = useRef<string>("");
  const messageListRef = useRef<any[]>([]);
  const pendingStops = useRef(new Set<string>());
  const mailConfirmationReplays = useRef(new MailConfirmationReplayStore());
  const workflowAskReceipts = useRef(new Map<string, WorkflowAskReceipt>());
  const saveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const conversationMessagesCache = useRef<Map<string, any[]>>(new Map());
  const ffmpegErrorBufferRef = useRef("");
  const ffmpegPromptOpenRef = useRef(false);
  const continuedMediaCapabilityFailuresRef = useRef<Set<string>>(new Set());
  const runtimeWaitAbortRef = useRef<AbortController | null>(null);
  const pendingResumeRef = useRef<AbortController | null>(null);
  const regenerateInProgressRef = useRef(false);
  const mediaCapabilityCheckInProgressRef = useRef(false);
  const pendingClientConversationIdRef = useRef("");
  const [creationError, setCreationError] = useState<string>();
  const [draftWorkspace, setDraftWorkspace] = useState<Pick<SendMessageParams, "workspace_id" | "workspace_permission_mode" | "project_name">>();
  const streamRecoveryRegistryRef = useRef(new StreamRecoveryRegistry());
  const streamRecoverySuccessTimerRef = useRef<
    ReturnType<typeof setTimeout> | null
  >(null);

  const [messageList, setMessageList] = useState<any[]>([]);
  const [loading, setLoading] = useState(false);
  const [content, setContent] = useState("");
  const [fileList, setFileList] = useState<ChatFileList[]>([]);
  const [isStreaming, setIsStreaming] = useState(false);
  const [runtimeWaiting, setRuntimeWaiting] = useState(false);
  const [runtimeWaitingOperation, setRuntimeWaitingOperation] =
    useState<RuntimeWaitingOperation>("chat");
  const [streamRecovery, setStreamRecovery] =
    useState<StreamRecoveryViewState>(idleStreamRecoveryState());
  const [mediaCapabilityDependency, setMediaCapabilityDependency] =
    useState<MediaCapabilityDependencyDetail | null>(null);
  const [mediaCapabilityChecking, setMediaCapabilityChecking] = useState(false);

  const workflowDisplay = useWorkflowStore((state) =>
    state.sessionByConversation[currentConversationIdRef.current]?.projection?.display,
  );
  const latestHistoryId = messageList.findLast((item) => item.role === RoleTypes.ASSISTANT)?.history_id;
  // A completed Chat stream can still own a running, handed-off workflow.
  // Do not take control of an independent workflow from another turn.
  const canStopGeneration = isStreaming || runtimeWaiting || Boolean(
    workflowDisplay?.status === 'running' && latestHistoryId
      && workflowDisplay.chat_history_id === latestHistoryId,
  );

  const scroll = useChatScroll({
    chatInputRef,
    messageListLength: messageList.length,
    thinkingCollapseMap,
  });

  function showFFmpegDependencyPrompt() {
    if (ffmpegPromptOpenRef.current) {
      return;
    }
    ffmpegPromptOpenRef.current = true;
    ffmpegErrorBufferRef.current = "";
    Modal.confirm({
      title: t("chat.ffmpegGifRequiredTitle"),
      content: t("chat.ffmpegGifRequiredDesc"),
      okText: t("chat.configureFfmpeg"),
      cancelText: t("common.close"),
      onOk: () => navigate("/settings?section=system_tools#ffmpeg-dependency"),
      afterClose: () => {
        ffmpegPromptOpenRef.current = false;
      },
    });
  }

  function showMediaCapabilityPrompt(detail: MediaCapabilityDependencyDetail) {
    if (detail.missing.length === 0) return;
    const conversationId = detail.conversation_id
      || currentConversationIdRef.current
      || useTaskCenterStore.getState().activeConversationId;
    const normalizedDetail = conversationId
      ? { ...detail, conversation_id: conversationId }
      : detail;
    if (conversationId && !isCurrentCapabilityFailure(
      useWorkflowStore.getState().sessionByConversation[conversationId], normalizedDetail.failure_id,
    )) return;
    const signature = mediaCapabilityDependencySignature(normalizedDetail);
    if (normalizedDetail.failure_id) {
      if (continuedMediaCapabilityFailuresRef.current.has(signature)) return;
      try {
        if (sessionStorage.getItem(`chat-capability-continued:${signature}`)) return;
      } catch {
        // A live in-memory card still works when session storage is unavailable.
      }
    }
    setMediaCapabilityDependency((current) =>
      current && mediaCapabilityDependencySignature(current) === signature
        ? current
        : normalizedDetail,
    );
    if (conversationId) {
      try {
        sessionStorage.setItem(
          pendingMediaCapabilityStorageKey(conversationId),
          `${MEDIA_CAPABILITY_DEPENDENCY_MISSING} ${JSON.stringify(normalizedDetail)}`,
        );
      } catch {
        // The card remains available for the current page lifetime.
      }
    }
  }

  function restorePendingMediaCapability(conversationId: string) {
    if (!conversationId) {
      setMediaCapabilityDependency(null);
      return;
    }
    try {
      const restored = parseMediaCapabilityDependency(
        sessionStorage.getItem(pendingMediaCapabilityStorageKey(conversationId)),
      );
      if (restored) {
        showMediaCapabilityPrompt({ ...restored, conversation_id: conversationId });
        return;
      }
    } catch {
      // Invalid or unavailable session storage should not interrupt chat.
    }
    setMediaCapabilityDependency((current) =>
      current?.conversation_id && current.conversation_id !== conversationId
        ? null
        : current,
    );
  }

  useEffect(() => {
    window.addEventListener(
      CHAT_FFMPEG_DEPENDENCY_MISSING_EVENT,
      showFFmpegDependencyPrompt,
    );
    const handleMediaCapabilityMissing = (event: Event) => {
      const detail = (event as CustomEvent<MediaCapabilityDependencyDetail>).detail;
      if (detail?.missing?.length) showMediaCapabilityPrompt(detail);
    };
    window.addEventListener(
      CHAT_MEDIA_CAPABILITY_MISSING_EVENT,
      handleMediaCapabilityMissing,
    );
    const handleTaskModelSwitch = (event: Event) => {
      const detail = (event as CustomEvent<ChatModelSwitchNoticeDetail>).detail;
      if (detail?.conversationId !== currentConversationIdRef.current) return;
      announceModelSwitch({ model_switches: [detail.record], ...(detail.live ? { runtime_event: {
        type: "model_switched", run_id: detail.runId, event_id: detail.record.event_id,
      } } : {}) });
    };
    window.addEventListener(CHAT_MODEL_SWITCH_EVENT, handleTaskModelSwitch);
    const inspectPersistedCapabilityFailures = () => {
      const taskState = useTaskCenterStore.getState();
      const conversationId = taskState.activeConversationId;
      if (!conversationId) return;
      const session = useWorkflowStore.getState().sessionByConversation[conversationId];
      const currentTaskIds = new Set(
        (session?.steps ?? []).filter((step) => isCurrentCapabilityFailure(session, step.task_id)).map((step) => step.task_id).filter(Boolean),
      );
      if (session && (!isCurrentCapabilityFailure(session) || ((session.steps?.length ?? 0) > 0 && currentTaskIds.size === 0))) {
        setMediaCapabilityDependency((current) => current?.conversation_id === conversationId ? null : current);
        try { sessionStorage.removeItem(pendingMediaCapabilityStorageKey(conversationId)); } catch { /* optional persistence */ }
        return;
      }
      const tasks = (taskState.tasksByConversation[conversationId] ?? [])
        .filter((task) => (
          currentTaskIds.size > 0
            ? currentTaskIds.has(task.task_id)
            : task.agent_type === "workflow_step"
        ))
        .sort((left, right) => (
          new Date(right.updated_at ?? right.created_at ?? 0).getTime() -
          new Date(left.updated_at ?? left.created_at ?? 0).getTime()
        ));
      for (const task of tasks) {
        const detail = parseMediaCapabilityDependency(
          task.ordinary ? task.ordinary.capability_dependency : task,
        );
        if (!detail) continue;
        showMediaCapabilityPrompt({
          ...detail,
          conversation_id: conversationId,
          failure_id: task.task_id,
        });
        break;
      }
    };
    const unsubscribeTasks = useTaskCenterStore.subscribe(inspectPersistedCapabilityFailures);
    const unsubscribeWorkflow = useWorkflowStore.subscribe(inspectPersistedCapabilityFailures);
    inspectPersistedCapabilityFailures();
    return () => {
      for (const timer of modelFallbackTimersRef.current.values()) clearTimeout(timer);
      modelFallbackTimersRef.current.clear();
      cancelPendingResume();
      runtimeWaitAbortRef.current?.abort();
      unsubscribeTasks();
      unsubscribeWorkflow();
      window.removeEventListener(CHAT_MODEL_SWITCH_EVENT, handleTaskModelSwitch);
      window.removeEventListener(
        CHAT_FFMPEG_DEPENDENCY_MISSING_EVENT,
        showFFmpegDependencyPrompt,
      );
      window.removeEventListener(
        CHAT_MEDIA_CAPABILITY_MISSING_EVENT,
        handleMediaCapabilityMissing,
      );
      if (saveTimerRef.current) {
        clearTimeout(saveTimerRef.current);
        const currentId = currentConversationIdRef.current;
        if (currentId && streamManager.hasActiveStream(currentId)) {
          streamManager.saveMessageList(currentId, messageListRef.current);
        }
      }
      streamRecoveryRegistryRef.current.clearAll();
      if (streamRecoverySuccessTimerRef.current) {
        clearTimeout(streamRecoverySuccessTimerRef.current);
        streamRecoverySuccessTimerRef.current = null;
      }

      streamManager.cleanupFinishedStreams();
      conversationMessagesCache.current.clear();

      if (currentConversationIdRef.current) {
        if (streamManager.hasActiveStream(currentConversationIdRef.current)) {
          disconnectConversationStream(currentConversationIdRef.current);
        }
        if (!concurrentStream) {
          streamManager.setActiveConversation(null);
        }
      }
    };
  }, []);

  async function waitForChatRuntime(
    operation: RuntimeWaitingOperation = "chat",
    controller = new AbortController(),
  ) {
    if (runtimeWaitAbortRef.current) {
      return false;
    }

    runtimeWaitAbortRef.current = controller;

    try {
      await waitForRuntimeCapability("chat", {
        signal: controller.signal,
        onWaiting: () => {
          setRuntimeWaitingOperation(operation);
          setRuntimeWaiting(true);
        },
      });
      return true;
    } catch (error) {
      if ((error as Error)?.name !== "AbortError") {
        message.error(getLocalizedErrorMessage(error));
      }
      return false;
    } finally {
      if (runtimeWaitAbortRef.current === controller) {
        runtimeWaitAbortRef.current = null;
        setRuntimeWaiting(false);
      }
    }
  }

  function clearMultiData() {
    setFileList([]);
    fileRef.current?.clear();
  }

  function closeSSE() {
    sseRef.current = null;
    activeStreamRef.current = false;
    setLoading(false);
    setIsStreaming(false);
  }

  function rollbackFailedStreamOpen(conversationId: string, stream?: any) {
    if (streamManager.getStream(conversationId)) {
      streamManager.closeAndCleanup(conversationId);
    } else {
      try {
        stream?.close?.();
      } catch (error) {
        console.error("Failed to close rejected chat stream:", error);
      }
    }
    if (currentConversationIdRef.current === conversationId) {
      if (conversationId.startsWith("temp_")) {
        currentConversationIdRef.current = "";
      }
      closeSSE();
    }
  }

  function disconnectConversationStream(conversationId: string) {
    if (!conversationId) {
      return;
    }

    if (currentConversationIdRef.current === conversationId && sseRef.current) {
      try {
        sseRef.current.close();
      } catch (error) {
        console.error("Error closing active SSE:", error);
      }
    }

    streamManager.closeAndCleanup(conversationId);
    activeStreamRef.current = false;
    setLoading(false);
    setIsStreaming(false);
  }

  function updateAssistantMessage(data: any, id?: string, index?: number) {
    setMessageList((list) => {
      const newList = [...list];
      const targetIndex =
        index !== undefined
          ? index
          : id
            ? newList.findIndex((msg) => msg.id === id || msg.history_id === id)
            : newList.length - 1;
      if (targetIndex >= 0) {
        newList[targetIndex] = { ...newList[targetIndex], ...data };
      }
      messageListRef.current = newList;
      const currentId = currentConversationIdRef.current;
      if (currentId) {
        conversationMessagesCache.current.set(currentId, newList);
      }
      return newList;
    });
    if (!id && scroll.isMouseScrollingRef.current) {
      scroll.scrollToEnd();
    }
  }

  function updateVisibleRecovery(
    conversationId: string,
    entry: StreamRecoveryEntry,
    displayedAttempt = entry.attempt,
  ) {
    if (currentConversationIdRef.current !== conversationId) {
      return;
    }
    setStreamRecovery({
      conversationId,
      status: entry.status,
      attempt: displayedAttempt,
      maxAttempts: STREAM_RECOVERY_MAX_ATTEMPTS,
    });
  }

  function clearStreamRecovery(conversationId: string) {
    streamRecoveryRegistryRef.current.clear(conversationId);
    if (currentConversationIdRef.current === conversationId) {
      if (streamRecoverySuccessTimerRef.current) {
        clearTimeout(streamRecoverySuccessTimerRef.current);
        streamRecoverySuccessTimerRef.current = null;
      }
      setStreamRecovery(idleStreamRecoveryState(conversationId));
    }
  }

  function settleStreamRecoveryFromMessage(
    sourceConversationIds: string[],
    visibleConversationId: string,
    continuesGenerating: boolean,
  ) {
    let recoveredAttempt: number | undefined;
    for (const conversationId of new Set(sourceConversationIds.filter(Boolean))) {
      const entry = streamRecoveryRegistryRef.current.get(conversationId);
      if (entry?.status === "resuming") {
        recoveredAttempt = Math.max(recoveredAttempt ?? 0, entry.attempt);
      }
      streamRecoveryRegistryRef.current.clear(conversationId);
    }
    if (
      recoveredAttempt === undefined ||
      currentConversationIdRef.current !== visibleConversationId
    ) {
      return;
    }

    if (streamRecoverySuccessTimerRef.current) {
      clearTimeout(streamRecoverySuccessTimerRef.current);
      streamRecoverySuccessTimerRef.current = null;
    }
    if (!continuesGenerating) {
      setStreamRecovery(idleStreamRecoveryState(visibleConversationId));
      return;
    }

    setStreamRecovery({
      conversationId: visibleConversationId,
      status: "recovered",
      attempt: recoveredAttempt,
      maxAttempts: STREAM_RECOVERY_MAX_ATTEMPTS,
    });
    streamRecoverySuccessTimerRef.current = setTimeout(() => {
      streamRecoverySuccessTimerRef.current = null;
      if (currentConversationIdRef.current !== visibleConversationId) {
        return;
      }
      setStreamRecovery((current) =>
        current.conversationId === visibleConversationId &&
        current.status === "recovered"
          ? idleStreamRecoveryState(visibleConversationId)
          : current,
      );
    }, STREAM_RECOVERY_SUCCESS_DURATION_MS);
  }

  function conversationHasAuthoritativeTerminal(conversationId: string) {
    const list =
      currentConversationIdRef.current === conversationId
        ? messageListRef.current
        : (conversationMessagesCache.current.get(conversationId) ?? []);
    const latestAssistant = list.findLast(
      (item) => item?.role === RoleTypes.ASSISTANT,
    );
    return hasTerminalChatRun(latestAssistant);
  }

  function applyReconciledHistory(conversationId: string, apiList: any[]) {
    if (apiList.length === 0) {
      return;
    }
    const cached = conversationMessagesCache.current.get(conversationId) ?? [];
    const baseList =
      currentConversationIdRef.current === conversationId
        ? messageListRef.current
        : cached;
    const merged = preserveProviderRetryAfterReconciliation(
      mergeChatMessageLists(apiList, baseList),
      baseList,
      RoleTypes.ASSISTANT,
    );
    conversationMessagesCache.current.set(conversationId, merged);
    streamManager.saveMessageList(conversationId, merged);
    if (currentConversationIdRef.current === conversationId) {
      scroll.trackNewContent(messageListRef.current, merged);
      messageListRef.current = merged;
      setMessageList(merged);
      scroll.scrollToEnd();
    }
  }

  function stopStreamAfterReconciliation(conversationId: string) {
    streamManager.closeAndCleanup(conversationId);
    if (currentConversationIdRef.current === conversationId) {
      try {
        sseRef.current?.close();
      } catch (error) {
        console.error("Error closing reconciled SSE:", error);
      }
      closeSSE();
    }
  }

  async function reconcileStreamRecovery(
    conversationId: string,
    latestTurn = false,
  ): Promise<"terminal" | "generating" | "stopped" | "unavailable"> {
    const [statusResult, historyResult] = await Promise.allSettled([
      ChatServiceApi().conversationServiceGetChatStatus({ conversationId }),
      ChatServiceApi().conversationServiceGetConversationHistory({
        name: conversationId,
      }),
    ]);

    const isGenerating =
      statusResult.status === "fulfilled"
        ? Boolean(statusResult.value.data?.is_generating)
        : undefined;
    if (historyResult.status === "fulfilled") {
      const history = historyResult.value.data.history ?? [];
      const cachedList =
        currentConversationIdRef.current === conversationId
          ? messageListRef.current
          : (conversationMessagesCache.current.get(conversationId) ?? []);
      const activeHistoryId = cachedList.findLast(
        (item) => item?.role === RoleTypes.ASSISTANT,
      )?.history_id;
      const latestHistory =
        (latestTurn ? undefined : history.find((record) => record.id === activeHistoryId)) ??
        history.reduce<(typeof history)[number] | undefined>(
          (latest, record) =>
            !latest || Number(record.seq || 0) > Number(latest.seq || 0)
              ? record
              : latest,
          undefined,
        );
      // History may still end with the previous reply while the new turn starts.
      const previousTurnOnly = latestTurn && isGenerating !== false && latestHistory?.id === activeHistoryId;
      const historyHasTerminal = !previousTurnOnly && hasTerminalChatRun(latestHistory);
      const apiList = buildChatMessageListFromHistory(
        history as Parameters<typeof buildChatMessageListFromHistory>[0],
        {
          isGenerating: isGenerating === true && !historyHasTerminal && !previousTurnOnly,
        },
      );
      applyReconciledHistory(conversationId, apiList);
      if (historyHasTerminal) {
        clearStreamRecovery(conversationId);
        stopStreamAfterReconciliation(conversationId);
        return "terminal";
      }
    }

    if (isGenerating === true) {
      return "generating";
    }
    if (isGenerating === false) {
      return "stopped";
    }
    return "unavailable";
  }

  function markStreamRecoveryFailed(conversationId: string) {
    const entry = streamRecoveryRegistryRef.current.ensure(conversationId);
    if (entry.timer) {
      clearTimeout(entry.timer);
      entry.timer = null;
    }
    entry.status = "failed";
    entry.attempt = STREAM_RECOVERY_MAX_ATTEMPTS;
    const sourceList =
      currentConversationIdRef.current === conversationId
        ? messageListRef.current
        : (conversationMessagesCache.current.get(conversationId) ?? []);
    const preservedList = removeTrailingEmptyAssistantPlaceholder(
      sourceList,
      RoleTypes.ASSISTANT,
    );
    if (preservedList !== sourceList) {
      conversationMessagesCache.current.set(conversationId, preservedList);
      streamManager.saveMessageList(conversationId, preservedList);
      if (currentConversationIdRef.current === conversationId) {
        messageListRef.current = preservedList;
        setMessageList(preservedList);
      }
    }
    updateVisibleRecovery(conversationId, entry);
    stopStreamAfterReconciliation(conversationId);
  }

  function markStructuredChatFailure(
    conversationId: string,
    terminalOrCode: RunTerminal | string,
    reason: "model_failure" | "runtime_failure" = "model_failure",
    historyId?: string,
  ) {
    clearStreamRecovery(conversationId);
    const sourceList =
      currentConversationIdRef.current === conversationId
        ? messageListRef.current
        : (conversationMessagesCache.current.get(conversationId) ?? []);
    const failedList = applyChatStreamFailure(
      sourceList,
      RoleTypes.ASSISTANT,
      terminalOrCode,
      reason,
    );
    if (historyId) {
      // Preflight failures can be persisted before SSE supplies a history ID.
      for (const role of [RoleTypes.USER, RoleTypes.ASSISTANT]) {
        const index = failedList.findLastIndex((item) => item?.role === role);
        if (index >= 0) {
          failedList[index] = { ...failedList[index], history_id: historyId };
        }
      }
    }
    if (conversationId) {
      conversationMessagesCache.current.set(conversationId, failedList);
      streamManager.saveMessageList(conversationId, failedList);
    }
    if (currentConversationIdRef.current === conversationId) {
      messageListRef.current = failedList;
      setMessageList(failedList);
    }
    if (conversationId) {
      stopStreamAfterReconciliation(conversationId);
    } else {
      closeSSE();
    }
  }

  function confirmPendingClientConversation(conversationId: string) {
    if (
      !conversationId ||
      pendingClientConversationIdRef.current !== conversationId
    ) {
      return false;
    }
    pendingClientConversationIdRef.current = "";
    onConversationIdChange?.(conversationId);
    return true;
  }

  function scheduleStreamRecovery(conversationId: string) {
    if (!onOpenResumeSSE) {
      markStreamRecoveryFailed(conversationId);
      return;
    }
    const entry = streamRecoveryRegistryRef.current.ensure(conversationId);
    if (entry.timer || entry.status === "failed") {
      return;
    }
    const nextAttempt = entry.attempt + 1;
    if (nextAttempt > STREAM_RECOVERY_MAX_ATTEMPTS) {
      void handleStreamRecoveryFailure(conversationId, 0, entry.latestTurn);
      return;
    }
    entry.status = "resuming";
    updateVisibleRecovery(conversationId, entry, nextAttempt);
    entry.timer = setTimeout(() => {
      const currentEntry = streamRecoveryRegistryRef.current.get(conversationId);
      if (!currentEntry) {
        return;
      }
      currentEntry.timer = null;
      currentEntry.attempt = nextAttempt;
      void openResumeSSE(conversationId, { recovery: true, latestTurn: currentEntry.latestTurn }).then((opened) => {
        if (!opened && streamRecoveryRegistryRef.current.get(conversationId) === currentEntry) {
          void handleStreamRecoveryFailure(conversationId, 0, currentEntry.latestTurn);
        }
      });
    }, recoveryDelayForAttempt(nextAttempt));
  }

  async function handleStreamRecoveryFailure(
    conversationId: string,
    status: number,
    latestTurn = false,
  ) {
    if (!latestTurn && conversationHasAuthoritativeTerminal(conversationId)) {
      clearStreamRecovery(conversationId);
      stopStreamAfterReconciliation(conversationId);
      return;
    }

    const entry = streamRecoveryRegistryRef.current.ensure(conversationId);
    entry.latestTurn = latestTurn;
    if (!isTemporaryStreamFailure(status)) {
      const result = await reconcileStreamRecovery(conversationId, latestTurn);
      if (result !== "terminal") {
        markStreamRecoveryFailed(conversationId);
      }
      return;
    }

    const action = recoveryActionAfterFailure(entry.attempt);
    if (action === "retry") {
      scheduleStreamRecovery(conversationId);
      return;
    }

    const result = await reconcileStreamRecovery(conversationId, latestTurn);
    if (result === "terminal") {
      return;
    }
    if (action === "reconcile" && result === "generating") {
      scheduleStreamRecovery(conversationId);
      return;
    }
    markStreamRecoveryFailed(conversationId);
  }

  function onError(e: any, isResume = false, latestTurn = false) {
    if (e.type !== "error") {
      return;
    }

    let errorConversationId = currentConversationIdRef.current;
    try {
      const data = (e as any).data;
      if (typeof data === "string") {
        const parsed = JSON.parse(data);
        if (parsed?.result?.conversation_id) {
          errorConversationId = parsed.result.conversation_id;
        }
      }
    } catch {
      // ignore malformed error payload
    }

    if (errorConversationId) {
      const creationErrorKey = pendingClientConversationIdRef.current === errorConversationId
        ? parseWorkspaceCreationError(e.data, e.status) : undefined;
      if (creationErrorKey) {
        clearStreamRecovery(errorConversationId);
        stopStreamAfterReconciliation(errorConversationId);
        conversationMessagesCache.current.delete(errorConversationId);
        pendingClientConversationIdRef.current = "";
        currentConversationIdRef.current = "";
        const kept = removeTrailingEmptyAssistantPlaceholder(messageListRef.current, RoleTypes.ASSISTANT);
        messageListRef.current = kept;
        setMessageList(kept);
        setCreationError(t(creationErrorKey));
        onRequestPendingChange?.(false);
        return;
      }
      const mappedError = parseCoreChatStreamError(
        (e as any).data,
        (e as any).status,
      );
      if (mappedError && !latestTurn && !(isResume && mappedError.terminal.reason === "runtime_failure")) {
        // A pre-creation rejection can include an error code but has no saved turn.
        if (mappedError.historyId) confirmPendingClientConversation(errorConversationId);
        if (!conversationHasAuthoritativeTerminal(errorConversationId)) {
          markStructuredChatFailure(
            errorConversationId,
            mappedError.legacy ? mappedError.terminal.code! : mappedError.terminal,
            mappedError.terminal.reason === "model_failure" ? "model_failure" : "runtime_failure",
            mappedError.historyId,
          );
          return;
        }
      }
      streamManager.removeStreamEntry(errorConversationId);
      void handleStreamRecoveryFailure(
        errorConversationId,
        Number((e as any).status || 0),
        latestTurn,
      );
    }
  }

  function onTimeout(e: any) {
    if (e.type !== "timeout") {
      return;
    }
    onError({ type: "error", data: e.data, status: 0 });
  }

  function clearModelFallbackNotifications() {
    for (const timer of modelFallbackTimersRef.current.values()) clearTimeout(timer);
    modelFallbackTimersRef.current.clear();
    modelFallbackNotification.destroy();
  }

  function announceModelSwitch(result: any) {
    const records: ChatModelSwitchRecord[] = Array.isArray(result.model_switches) ? result.model_switches : [];
    const event = result.runtime_event;
    const record = event?.type === "model_switched"
      ? records.find(item => item.event_id === event.event_id)
      : undefined;
    const alreadySeen = record && seenModelSwitchesRef.current.has(record.event_id);
    for (const item of records) seenModelSwitchesRef.current.add(item.event_id);
    if (event?.type === "run_finished" && event.data?.status !== "completed") {
      const key = `model-fallback:${event.run_id}`;
      const timer = modelFallbackTimersRef.current.get(key);
      if (timer) clearTimeout(timer);
      modelFallbackTimersRef.current.delete(key);
      modelFallbackNotification.destroy(key);
    }
    // Snapshots hydrate silently; only a new successful Host event announces.
    if (!record || !event.run_id || alreadySeen) return;
    const unknownWindow = t("chat.modelFallbackWindowUnknown");
    const reason = record.reason_code === "model_config_unavailable" || record.reason_code === "model_context_not_fit"
      ? t(`chat.modelFallbackReason.${record.reason_code}`)
      : t(`chat.runStatus.codes.${record.reason_code}`, { defaultValue: t("chat.modelFallbackReason.unknown") });
    const key = `model-fallback:${event.run_id}`;
    modelFallbackNotification.open({
      key,
      type: "success",
      role: "status",
      message: t("chat.modelFallbackSucceeded"),
      description: [
        t("chat.modelFallbackDescription", {
          from: formatModelSwitchLabel(record.from, record.from_max_input_tokens, unknownWindow, i18n.language),
          to: formatModelSwitchLabel(record.to, record.to_max_input_tokens, unknownWindow, i18n.language), reason,
        }),
        record.context_compacted === true ? t("chat.modelFallbackContextAdapted") : undefined,
      ].filter(Boolean).join(" "),
      style: { overflowWrap: "anywhere" },
    });
    // AntD keeps the old expiry when updating the same key without hover pause.
    // Own this timer so each new successful switch is visible for five seconds.
    const previousTimer = modelFallbackTimersRef.current.get(key);
    if (previousTimer) clearTimeout(previousTimer);
    modelFallbackTimersRef.current.set(key, setTimeout(() => {
      modelFallbackTimersRef.current.delete(key);
      modelFallbackNotification.destroy(key);
    }, 5000));
  }

  function onMessage(e: any, latestTurn = false) {
    const result = UIUtils.jsonParser(e.data)?.result;
    if (!result) {
      return;
    }
    if (result.tool_configuration) {
      window.dispatchEvent(new CustomEvent("tool-configuration-updated", {
        detail: { conversationId: result.conversation_id, historyId: result.history_id },
      }));
    }
    const mediaDependency = parseMediaCapabilityDependency(result);
    if (mediaDependency) {
      showMediaCapabilityPrompt({
        ...mediaDependency,
        conversation_id: String(
          result.conversation_id || currentConversationIdRef.current || "",
        ) || undefined,
      });
    }
    ffmpegErrorBufferRef.current = (
      ffmpegErrorBufferRef.current + JSON.stringify(result)
    ).slice(-8192);
    if (
      !ffmpegPromptOpenRef.current &&
      ffmpegErrorBufferRef.current.includes("FFMPEG_DEPENDENCY_MISSING")
    ) {
      showFFmpegDependencyPrompt();
    }

    const messageConversationId = result.conversation_id || "";
    const currentConversationIdAtStart = currentConversationIdRef.current;
    const pendingClientConversationId = pendingClientConversationIdRef.current;
    if (
      pendingClientConversationId &&
      messageConversationId &&
      messageConversationId !== pendingClientConversationId
    ) {
      markStructuredChatFailure(
        pendingClientConversationId,
        "protocol_error",
      );
      return;
    }
    const isUsingTempId = currentConversationIdAtStart.startsWith("temp_");
    const isActiveConversation =
      !messageConversationId ||
      messageConversationId === currentConversationIdAtStart ||
      (isUsingTempId && !!messageConversationId);

    // The first frame binds the local placeholder to the server turn. Never
    // send an unscoped stop, or apply a queued stop to another conversation.
    if (isActiveConversation && result.history_id) {
      const stopRequested = pendingStops.current.delete(currentConversationIdAtStart);
      if (stopRequested && result.runtime_event?.type !== 'run_finished') {
        requestTurnStop(messageConversationId || currentConversationIdAtStart, result.history_id);
      }
    }

    const isFirstTimeReceivingId =
      result.conversation_id &&
      isActiveConversation &&
      (result.conversation_id !== currentConversationIdRef.current ||
        result.conversation_id === pendingClientConversationId);

    if (isFirstTimeReceivingId) {
      if (!confirmPendingClientConversation(result.conversation_id)) {
        onConversationIdChange?.(result.conversation_id);
      }

      const previousConversationId = currentConversationIdRef.current;
      const isPreviousTempId = previousConversationId.startsWith("temp_");

      if (pendingStops.current.delete(previousConversationId)) {
        pendingStops.current.add(result.conversation_id);
      }

      if (isPreviousTempId) {
        const currentList = messageListRef.current;
        conversationMessagesCache.current.set(
          previousConversationId,
          currentList,
        );

        currentConversationIdRef.current = result.conversation_id;
        if (!concurrentStream) {
          streamManager.setActiveConversation(result.conversation_id);
        }

        if (sseRef.current) {
          const tempStream = streamManager.getStream(previousConversationId);
          if (tempStream) {
            const tempCallbacks = streamManager.getCallbacks(
              previousConversationId,
            );
            if (tempCallbacks) {
              if (tempCallbacks.message) {
                tempStream.removeEventListener(
                  "message",
                  tempCallbacks.message,
                );
              }
              if (tempCallbacks.error) {
                tempStream.removeEventListener("error", tempCallbacks.error);
              }
              if (tempCallbacks.timeout) {
                tempStream.removeEventListener(
                  "timeout",
                  tempCallbacks.timeout,
                );
              }
            }
          }
          streamManager.clearStreamState(previousConversationId);
          streamManager.removeStreamEntry(previousConversationId);

          const streamCallbacks: Record<string, (event: CustomEvent) => void> =
            {
              message: (event) => onMessage(event),
              error: (event) => onError(event),
              timeout: (event) => onTimeout(event),
            };
          streamManager.registerStream(
            result.conversation_id,
            sseRef.current,
            streamCallbacks,
            e,
            { allowConcurrent: concurrentStream },
          );

          const cachedList = conversationMessagesCache.current.get(
            previousConversationId,
          );
          if (cachedList) {
            conversationMessagesCache.current.set(
              result.conversation_id,
              cachedList,
            );
            conversationMessagesCache.current.delete(previousConversationId);
          }

          streamManager.saveMessageList(result.conversation_id, currentList);
        }
      }

      // Fetch persisted relation/group metadata before adding a new history row.
      // An embedded sidechat remains ephemeral until the explicit retain action.
      if (!concurrentStream) {
        emitConversationListRefresh();
      }
    }

    const runTerminal =
      result.runtime_event?.type === "run_finished"
        ? result.runtime_event.data
        : undefined;
    const legacyTerminal = Boolean(
      result.finish_reason &&
        result.finish_reason !==
          ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
    );
    if (runTerminal || legacyTerminal || result.runtime_event?.type === "model_call_started" || isFirstTimeReceivingId) {
      requestConversationStatusRefresh(messageConversationId || currentConversationIdAtStart);
    }
    const allRunsFinished = Boolean(
      (runTerminal || legacyTerminal) &&
        (messageConversationId || currentConversationIdAtStart) &&
        streamManager.isStreamFinished(
          messageConversationId || currentConversationIdAtStart,
        ),
    );
    const finalRunTerminal = allRunsFinished
      ? streamManager.getAggregatedRunTerminal(
          messageConversationId || currentConversationIdAtStart,
        )
      : undefined;
    const recoveredIntoTerminalFailure = Boolean(
      runTerminal &&
        ["failed", "interrupted", "cancelled"].includes(runTerminal.status),
    );
    settleStreamRecoveryFromMessage(
      [currentConversationIdAtStart, messageConversationId],
      messageConversationId || currentConversationIdAtStart,
      !allRunsFinished && !recoveredIntoTerminalFailure,
    );

    if (allRunsFinished) {
      if (isActiveConversation) {
        setIsStreaming(false);
        closeSSE();
      }

      const cleanupConversationId =
        messageConversationId || currentConversationIdAtStart;
      if (cleanupConversationId) {
        streamManager.closeAndCleanup(cleanupConversationId);
        if (isActiveConversation) {
          conversationMessagesCache.current.delete(cleanupConversationId);
        }
      }
    }

    const updateMessageListInternal = (list: any[]) => {
      const newList = Array.isArray(result.steering_replay)
        ? applySteeringTimeline(list, result.history_id, result.steering_replay, true, result.model_output, result.knowledge_confirmations)
        : Array.isArray(result.steering_applied)
          ? applySteeringTimeline(list, result.history_id, result.steering_applied)
          : [...list];
      const runtimeEventType = result.runtime_event?.type;
      const runtimeEventData = result.runtime_event?.data;
      const scheduledRetry =
        runtimeEventType === "model_retry_scheduled" &&
        runtimeEventData &&
        typeof runtimeEventData === "object"
          ? {
              retry_index: Number(runtimeEventData.retry_index || 0),
              max_attempts: Number(runtimeEventData.max_attempts || 1),
            }
          : undefined;
      const clearsRetry =
        runtimeEventType === "model_call_finished" ||
        runtimeEventType === "run_finished";
      if (result.history_id && !latestTurn) {
        const lastUserIndex = newList.findLastIndex(
          (item) => item?.role === RoleTypes.USER,
        );
        const lastUser = newList[lastUserIndex];
        if (lastUserIndex >= 0 && lastUser && !lastUser.history_id) {
          newList[lastUserIndex] = {
            ...lastUser,
            history_id: result.history_id,
            seq: result.seq,
          };
        }
      }
      let assistantMessage =
        newList.length > 0 ? newList[newList.length - 1] : null;
      let assistantMessageIndex = newList.length - 1;
      let matchesHistory = false;
      if (result.history_id) {
        const existingAssistantIndex = newList.findLastIndex(
          (item) =>
            item?.role === RoleTypes.ASSISTANT &&
            item?.history_id === result.history_id,
        );
        if (existingAssistantIndex >= 0) {
          matchesHistory = true;
          assistantMessageIndex = existingAssistantIndex;
          assistantMessage = newList[existingAssistantIndex];
        }
      }

      const incomingExternalSequence = Number(
        result.external_event_sequence || 0,
      );
      const currentExternalSequence = Number(
        assistantMessage?.external_event_sequence || 0,
      );
      const executionChanged =
        !!result.execution &&
        JSON.stringify(result.execution) !==
          JSON.stringify(assistantMessage?.execution);
      if (
        incomingExternalSequence > 0 &&
        currentExternalSequence >= incomingExternalSequence &&
        (!result.history_id ||
          result.history_id === assistantMessage?.history_id) &&
        !executionChanged
      ) {
        return newList;
      }

      const isLastAssistantCompleted =
        assistantMessage?.role === RoleTypes.ASSISTANT &&
        assistantMessage?.finish_reason ===
          ChatConversationsResponseFinishReasonEnum.FinishReasonStop;

      const hasDifferentHistory = latestTurn && result.history_id && assistantMessage?.history_id && !matchesHistory;
      if (
        !assistantMessage ||
        assistantMessage.role !== RoleTypes.ASSISTANT ||
        hasDifferentHistory ||
        (isLastAssistantCompleted && !matchesHistory)
      ) {
        assistantMessage = {
          role: RoleTypes.ASSISTANT,
          delta: "",
          reasoning_content: "",
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
          answers: [],
        };
        newList.push(assistantMessage);
        assistantMessageIndex = newList.length - 1;
      }

      const previousRawDelta =
        assistantMessage.raw_delta || assistantMessage.delta || "";
      const modelOutput = result.model_output || assistantMessage.model_output;
      const mergedRawDelta = mergeChatStreamDelta(
        previousRawDelta,
        result.delta || "",
        result.delta_mode,
      );
      const fencedReplacement = result.model_output && result.delta_mode === "replace";
      let rawReasoningContent = assistantMessage.raw_reasoning_content || "";
      if (fencedReplacement) rawReasoningContent = result.reasoning_content ?? "";
      else if (modelOutput) rawReasoningContent += result.reasoning_content || "";
      const splitResult = modelOutput
        ? splitModelOutputContent(mergedRawDelta, rawReasoningContent)
        : splitThinkingContent(mergedRawDelta, assistantMessage.reasoning_content || "");

      const thinkingActivity = fencedReplacement
        ? result.thinking_activity
        : (assistantMessage.thinking_activity || "") +
          (result.delta_mode === "replace" ? "" : thinkingActivityDelta(result.reasoning_content, result.delta));

      const questionChanged = result.ask_pending?.ask_id &&
        result.ask_pending.ask_id !== assistantMessage.ask_pending?.ask_id;
      assistantMessage = {
        ...assistantMessage,
        ...result,
        ...(Array.isArray(result.steering_replay) && result.knowledge_confirmations
          ? { knowledge_confirmations: assistantMessage.knowledge_confirmations }
          : {}),
        ...(questionChanged ? {
          ask_answered: false,
          ask_saved_answers: undefined,
          env_input_result: undefined,
        } : {}),
        seq: result.seq ?? assistantMessage.seq,
        // Raw upstream/provider diagnostics must remain server-side only.
        errMessage: undefined,
        error_message: undefined,
        provider_raw_error: undefined,
        model_retry: scheduledRetry ??
          (clearsRetry ? undefined : assistantMessage.model_retry),
        run_terminal:
          (runtimeEventType === "run_finished" && runtimeEventData
            ? runtimeEventData
            : undefined) ||
          finalRunTerminal ||
          assistantMessage.run_terminal,
        run_status: finalRunTerminal?.status || assistantMessage.run_status,
        id: result.messageId,
        raw_delta: mergedRawDelta,
        thinking_activity: thinkingActivity || undefined,
        ...(modelOutput ? { raw_reasoning_content: rawReasoningContent } : {}),
        delta: stripAskUserReceipt(
          splitResult.content,
          !!(result.ask_pending || assistantMessage.ask_pending),
        ),
        reasoning_content: splitResult.reasoning_content,
        sources:
          fencedReplacement || result.sources?.length > 0
            ? result.sources
            : assistantMessage.sources,
        ask_pending: mergeAskPending(
          assistantMessage.ask_pending,
          result.ask_pending,
        ),
      };

      newList[assistantMessageIndex] = assistantMessage;
      return assignSteeringIntent(newList, result.history_id || assistantMessage.history_id, result.intent_updated);
    };

    if (isActiveConversation) {
      const selectionSwitch = result.model_route && Array.isArray(result.model_switches) &&
        result.model_switches.findLast((record: ChatModelSwitchRecord) =>
          record.to.model_id === result.model_route.model_id && record.to.source === result.model_route.source);
      announceModelSwitch(result);
      if (selectionSwitch && lastMainSelectionSwitchRef.current !== selectionSwitch.event_id) {
        lastMainSelectionSwitchRef.current = selectionSwitch.event_id;
        window.dispatchEvent(new CustomEvent(CHAT_MODEL_SELECTION_CHANGED_EVENT, {
          detail: { conversationId: messageConversationId || currentConversationIdAtStart },
        }));
      }
      const previous = messageListRef.current;
      const newList = updateMessageListInternal(previous);
      scroll.trackNewContent(previous, newList);
      messageListRef.current = newList;
      setMessageList(newList);

      const currentId = currentConversationIdRef.current;
      if (currentId) conversationMessagesCache.current.set(currentId, newList);
      if (currentId && streamManager.hasActiveStream(currentId)) {
        if (saveTimerRef.current) clearTimeout(saveTimerRef.current);
        saveTimerRef.current = setTimeout(() => {
          streamManager.saveMessageList(currentId, messageListRef.current);
          saveTimerRef.current = null;
        }, 100);
      }

      if (scroll.isMouseScrollingRef.current) {
        scroll.scrollToEnd();
      }
    }
  }

  const openSSE = async (
    input: any[],
    action: ChatConversationsRequestActionEnum,
    extras?: Record<string, unknown>,
    onSubmissionError?: (event?: CustomEvent) => Promise<void>,
    onSubmissionResponse?: (finished: boolean) => void,
  ) => {
    if (isModelSelectionSaving?.() || isWorkspacePermissionSaving?.()) {
      return false;
    }
    let conversationId = currentConversationIdRef.current;
    if (!conversationId) {
      conversationId = `temp_${Date.now()}_${Math.random().toString(36).substring(2, 15)}`;
      useFeaturedSelectionStore.getState().moveSelection("new", conversationId);
      currentConversationIdRef.current = conversationId;
    }
    clearStreamRecovery(conversationId);
    onRequestPendingChange?.(true);

    const operation = extras?.run_in_background === true ? "workflow" : "chat";
    if (!(await waitForChatRuntime(operation))) {
      if (action === ChatConversationsRequestActionEnum.ChatActionNext) {
        markStructuredChatFailure(
          conversationId,
          "service_unavailable",
        );
      }
      onRequestPendingChange?.(false);
      return false;
    }

    if (isModelSelectionSaving?.() || isWorkspacePermissionSaving?.()) {
      onRequestPendingChange?.(false);
      return false;
    }

    activeStreamRef.current = true;
    setLoading(true);
    setIsStreaming(true);

    let receivedMessage = false;
    const callbacks: Record<string, (e: CustomEvent) => void> = {
      message: (e) => {
        const finished = streamManager.isStreamFinished(conversationId);
        if (!receivedMessage || finished) onSubmissionResponse?.(finished);
        receivedMessage = true;
        onMessage(e);
      },
      error: (e) => {
        if (!receivedMessage && onSubmissionError) void onSubmissionError(e);
        else onError(e);
      },
      timeout: (e) => {
        if (!receivedMessage && onSubmissionError) void onSubmissionError(e);
        else onTimeout(e);
      },
    };

    let sse: any;
    try {
      const requestExtras = {
        ...extras,
        __prepareClientConversationId: (preparedId: unknown) => {
          if (typeof preparedId !== "string" || !preparedId.trim()) {
            return;
          }
          const normalizedId = preparedId.trim();
          useFeaturedSelectionStore.getState().moveSelection(conversationId, normalizedId);
          if (pendingStops.current.delete(conversationId)) {
            pendingStops.current.add(normalizedId);
          }
          conversationId = normalizedId;
          currentConversationIdRef.current = normalizedId;
          pendingClientConversationIdRef.current = normalizedId;
        },
      };
      const sseOrPromise = onOpenSSE(input, action, {}, requestExtras);
      sse =
        sseOrPromise instanceof Promise ? await sseOrPromise : sseOrPromise;
      sseRef.current = sse;

      streamManager.registerStream(conversationId, sse, callbacks, undefined, {
        allowConcurrent: concurrentStream,
      });
      if (!concurrentStream) {
        streamManager.setActiveConversation(conversationId);
      }

      const currentList = messageListRef.current;
      conversationMessagesCache.current.set(conversationId, currentList);
      streamManager.saveMessageList(conversationId, currentList);
    } catch (error) {
      console.error("Failed to open chat SSE:", error);
      if (action === ChatConversationsRequestActionEnum.ChatActionNext) {
        markStructuredChatFailure(conversationId, "transport_error");
      } else {
        rollbackFailedStreamOpen(conversationId, sse);
      }
      onRequestPendingChange?.(false);
      return false;
    }
    return true;
  };

  async function syncResumedHistory(conversationId: string, automaticTurn = false) {
    try {
      const api = ChatServiceApi();
      if (!automaticTurn) {
        const { data } = await api.conversationServiceGetChatStatus({ conversationId });
        if (!data?.is_generating) return;
      }
      const { data } = await api.conversationServiceGetConversationHistory({ name: conversationId });
      applyReconciledHistory(conversationId, buildChatMessageListFromHistory(data.history, {
        // A conversation can be generating before the automatic turn is in history.
        isGenerating: !automaticTurn || data.history?.[0]?.run_status === "generating",
      }));
    } catch {
      // History is best-effort when reconnecting to the stream.
    }
  }

  function cancelPendingResume() {
    const controller = pendingResumeRef.current;
    if (!controller) return;
    pendingResumeRef.current = null;
    controller.abort();
    if (runtimeWaitAbortRef.current === controller) {
      runtimeWaitAbortRef.current = null;
      setRuntimeWaiting(false);
    }
    onRequestPendingChange?.(false);
  }

  async function openResumeSSE(
    conversationId: string,
    { recovery = false, latestTurn = false } = {},
  ): Promise<boolean> {
    if (
      !onOpenResumeSSE ||
      currentConversationIdRef.current !== conversationId ||
      pendingResumeRef.current ||
      isModelSelectionSaving?.() ||
      isWorkspacePermissionSaving?.()
    ) {
      return false;
    }
    const controller = new AbortController();
    pendingResumeRef.current = controller;
    onRequestPendingChange?.(true);
    const ready = await waitForChatRuntime("chat", controller);
    if (pendingResumeRef.current !== controller) return false;
    if (!ready) {
      pendingResumeRef.current = null;
      if (!recovery) {
        void handleStreamRecoveryFailure(conversationId, 0, latestTurn);
      }
      onRequestPendingChange?.(false);
      return false;
    }
    if (isModelSelectionSaving?.() || isWorkspacePermissionSaving?.()) {
      pendingResumeRef.current = null;
      onRequestPendingChange?.(false);
      return false;
    }
    if (streamManager.hasActiveStream(conversationId)) {
      streamManager.closeAndCleanup(conversationId);
    }
    activeStreamRef.current = true;
    setLoading(true);
    setIsStreaming(true);

    let awaitingHistoryId = latestTurn;
    let receivedMessage = false;
    let resumedStream: typeof sseRef.current;
    const workflowAskReceipt = workflowAskReceipts.current.get(conversationId);
    const callbacks: Record<string, (e: CustomEvent) => void> = {
      message: (e) => {
        const finished = streamManager.isStreamFinished(conversationId);
        const shouldCheckReceipt = !receivedMessage || finished;
        receivedMessage = true;
        const replayHistoryId = (workflowAskReceipt || awaitingHistoryId)
          ? UIUtils.jsonParser((e as CustomEvent & { data: string }).data)?.result?.history_id : undefined;
        if (workflowAskReceipt && replayHistoryId === workflowAskReceipt.historyId) {
          // Core can replay the old question when it never received the new answer.
          // Keep that history ID away from the optimistic submission.
          if (shouldCheckReceipt) void workflowAskReceipt.check(true).then(confirmed => {
            if (confirmed === false) workflowAskReceipt.restoreUnanswered();
            else if (finished && streamManager.getStream(conversationId) === resumedStream) {
              streamManager.removeStreamEntry(conversationId);
              void handleStreamRecoveryFailure(conversationId, 0, latestTurn);
            }
          });
          return;
        }
        if (shouldCheckReceipt) void workflowAskReceipt?.check(true);
        onMessage(e, latestTurn);
        if (awaitingHistoryId && replayHistoryId) {
          awaitingHistoryId = false;
        }
      },
      error: (e) => onError(e, true, awaitingHistoryId),
      timeout: (e) => onError({ type: "error", data: (e as CustomEvent & { data: string }).data, status: 0 }, true, awaitingHistoryId),
    };
    const latestAssistant = messageListRef.current.findLast(
      (item) => item?.role === RoleTypes.ASSISTANT,
    );
    try {
      const sseOrPromise = onOpenResumeSSE(
        conversationId,
        {},
        {
          historyId: latestTurn ? undefined : latestAssistant?.history_id,
          afterSequence: latestTurn ? 0 : Number(latestAssistant?.external_event_sequence || 0),
        },
      );
      const sse =
        sseOrPromise instanceof Promise ? await sseOrPromise : sseOrPromise;
      if (pendingResumeRef.current !== controller) {
        sse?.close?.();
        return false;
      }
      resumedStream = sse;
      sseRef.current = sse;

      streamManager.registerStream(conversationId, sse, callbacks, undefined, {
        allowConcurrent: concurrentStream,
      });
      if (!concurrentStream) {
        streamManager.setActiveConversation(conversationId);
      }
      const currentList = messageListRef.current;
      conversationMessagesCache.current.set(conversationId, currentList);
      streamManager.saveMessageList(conversationId, currentList);
      return true;
    } catch (error) {
      if (pendingResumeRef.current !== controller) return false;
      console.error("Failed to open resume SSE:", error);
      rollbackFailedStreamOpen(conversationId, sseRef.current);
      if (!recovery) {
        void handleStreamRecoveryFailure(conversationId, 0, latestTurn);
      }
      onRequestPendingChange?.(false);
      return false;
    } finally {
      if (pendingResumeRef.current === controller) pendingResumeRef.current = null;
    }
  }

  function appendWorkflowStepFeedback(
    conversationId: string,
    feedbackId: string,
    historyId: string | undefined,
    feedbackMessage: string,
  ) {
    const text = feedbackMessage.trim();
    if (!conversationId || !feedbackId || !text) return;

    const cached = conversationMessagesCache.current.get(conversationId) ?? [];
    const sourceList =
      currentConversationIdRef.current === conversationId
        ? messageListRef.current
        : cached;
    let targetIndex = historyId
      ? sourceList.findIndex(
          (item) =>
            item?.role === RoleTypes.ASSISTANT &&
            item?.history_id === historyId,
        )
      : -1;
    if (targetIndex < 0 && !historyId) {
      targetIndex = sourceList.findLastIndex(
        (item) => item?.role === RoleTypes.ASSISTANT,
      );
    }

    const nextList = [...sourceList];
    if (targetIndex < 0) {
      nextList.push({
        id: `workflow-feedback:${feedbackId}`,
        history_id: historyId,
        role: RoleTypes.ASSISTANT,
        delta: text,
        raw_delta: text,
        finish_reason:
          ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
        workflow_step_feedback_ids: [feedbackId],
      });
    } else {
      const target = nextList[targetIndex];
      const feedbackIds = Array.isArray(target?.workflow_step_feedback_ids)
        ? target.workflow_step_feedback_ids
        : [];
      if (feedbackIds.includes(feedbackId) || String(target?.delta || "").includes(text)) {
        return;
      }
      const appendText = (value: unknown) => {
        const existing = String(value || "").trimEnd();
        return existing ? `${existing}\n\n${text}` : text;
      };
      nextList[targetIndex] = {
        ...target,
        delta: appendText(target?.delta),
        raw_delta: appendText(target?.raw_delta || target?.delta),
        workflow_step_feedback_ids: [...feedbackIds, feedbackId],
      };
    }

    conversationMessagesCache.current.set(conversationId, nextList);
    streamManager.saveMessageList(conversationId, nextList);
    if (currentConversationIdRef.current === conversationId) {
      scroll.trackNewContent(messageListRef.current, nextList);
      messageListRef.current = nextList;
      setMessageList(nextList);
      scroll.scrollToEnd();
    }
  }

  useEffect(() => {
    let disposed = false;
    const handleAutoAdvance = (event: Event) => {
      const detail = (event as CustomEvent<ChatAutoAdvanceDetail>).detail;
      if (!detail?.conversationId || detail.conversationId !== currentConversationIdRef.current) return;
      const { conversationId, automaticTurn } = detail;
      // An ask_pending event can also arrive on the active chat stream.
      if (!automaticTurn && streamManager.hasActiveStream(conversationId)) return;
      const stream = streamManager.getStream(conversationId);
      void syncResumedHistory(conversationId, automaticTurn).then(() => {
        if (disposed) return;
        if (streamManager.hasActiveStream(conversationId) &&
            (!automaticTurn || streamManager.getStream(conversationId) !== stream)) return;
        void openResumeSSE(conversationId, { latestTurn: automaticTurn });
      });
    };
    window.addEventListener(CHAT_AUTO_ADVANCE_EVENT, handleAutoAdvance);
    const confirmationsLoading = new Map<string, Promise<void>>();
    const handleKnowledgeConfirmation = (event: Event) => {
      const detail = (event as CustomEvent<ChatKnowledgeConfirmationDetail>).detail;
      if (!detail?.conversationId || !detail.historyId || !detail.confirmationId) return;
      const key = JSON.stringify([detail.conversationId, detail.historyId]);
      // Serialize refreshes for one history; an older response cannot replace a
      // later confirmation or a decision returned by the next authoritative read.
      const previous = confirmationsLoading.get(key) ?? Promise.resolve();
      const loading = previous.then(async () => {
        try {
          const response = await ChatServiceApi().conversationServiceGetConversationHistory({
            name: detail.conversationId, anchorHistoryId: detail.historyId,
          });
          if (disposed) return;
          const history = response.data.history?.find(row => row.id === detail.historyId);
          if (!history) return;
          const restored = buildChatMessageListFromHistory([history]);
          const cards = restored.flatMap(row => row.knowledge_confirmations ?? []);
          if (!cards.some(card => card.confirmation_id === detail.confirmationId)) return;
          const base = currentConversationIdRef.current === detail.conversationId
            ? messageListRef.current : conversationMessagesCache.current.get(detail.conversationId);
          if (!base) return;
          const found = base.some(row => row.role === RoleTypes.ASSISTANT &&
            (row.history_id === detail.historyId || row.original_history_id === detail.historyId));
          let merged: any[];
          if (found) {
            merged = assignKnowledgeConfirmations(base, detail.historyId, cards);
            // Only an applied boundary can own a restored segment. While the
            // guidance is merely accepted, the stream will split the current row.
            for (const row of restored) {
              if (!row.steering_segment || !row.knowledge_confirmations?.length ||
                merged.some(existing => existing.id === row.id)) continue;
              const boundary = merged.findIndex(existing => existing.steering_message && !existing.steering_pending &&
                existing.history_id === detail.historyId && existing.steering_follow_up_id === row.steering_follow_up_id);
              if (boundary >= 0) merged.splice(boundary, 0, row);
            }
          } else {
            // The target turn may be outside the loaded history window. Insert
            // only that turn, preserving every current (possibly streaming) row.
            merged = [...base, ...restored.filter(row => !base.some(old =>
              old.history_id === row.history_id && old.role === row.role))];
            merged.sort((a, b) => (a.seq ?? Infinity) - (b.seq ?? Infinity));
          }
          conversationMessagesCache.current.set(detail.conversationId, merged);
          streamManager.saveMessageList(detail.conversationId, merged);
          if (currentConversationIdRef.current === detail.conversationId) {
            messageListRef.current = merged;
            setMessageList(merged);
          }
        } catch {
          // Keep the current stream and any submitted answer. Reconnect/history
          // restoration can retry this same authoritative read.
        }
      }).finally(() => { if (confirmationsLoading.get(key) === loading) confirmationsLoading.delete(key); });
      confirmationsLoading.set(key, loading);
    };
    window.addEventListener(CHAT_KNOWLEDGE_CONFIRMATION_EVENT, handleKnowledgeConfirmation);
    const handleWorkflowStepFeedback = async (event: Event) => {
      const detail = (
        event as CustomEvent<ChatWorkflowStepFeedbackDetail>
      ).detail;
      if (!detail?.conversationId || !detail.feedbackId) return;
      let feedbackMessage = detail.message;
      if (!feedbackMessage && detail.historyId) {
        try {
          const response = await ChatServiceApi().conversationServiceGetConversationHistory({
            name: detail.conversationId,
            anchorHistoryId: detail.historyId,
          });
          if (disposed) return;
          const history = response.data.history?.find((item) => item.id === detail.historyId);
          // Persisted feedback is delimited by task markers. Append only this
          // block so a history refresh cannot overwrite in-flight chat deltas.
          const marker = `<!-- workflow-step-feedback:${detail.feedbackId} -->`;
          const saved = history?.result || "";
          const start = saved.indexOf(marker);
          if (start < 0) return;
          const block = saved.slice(start + marker.length);
          const end = block.indexOf("<!-- workflow-step-feedback:");
          feedbackMessage = (end < 0 ? block : block.slice(0, end)).trim();
        } catch {
          // Keep current messages; reopening history can recover saved feedback.
          return;
        }
      }
      appendWorkflowStepFeedback(
        detail.conversationId,
        detail.feedbackId,
        detail.historyId,
        feedbackMessage || "",
      );
    };
    window.addEventListener(
      CHAT_WORKFLOW_STEP_FEEDBACK_EVENT,
      handleWorkflowStepFeedback,
    );
    return () => {
      disposed = true;
      window.removeEventListener(CHAT_AUTO_ADVANCE_EVENT, handleAutoAdvance);
      window.removeEventListener(CHAT_KNOWLEDGE_CONFIRMATION_EVENT, handleKnowledgeConfirmation);
      window.removeEventListener(
        CHAT_WORKFLOW_STEP_FEEDBACK_EVENT,
        handleWorkflowStepFeedback,
      );
    };
  }, []);

  async function sendMessage(params: SendMessageParams) {
    const {
      text,
      citeMessage: paramsCiteMessage,
      citeMessages: paramsCiteMessages,
      citeHistoryIds: paramsCiteHistoryIds,
      clearInput = true,
      create_time,
    } = params;
    const normalizedText = text.trim();
    if (!canChat) {
      if (disabledReason) {
        message.warning(disabledReason);
      }
      return false;
    }
    if (
      activeStreamRef.current ||
      runtimeWaitAbortRef.current ||
      loading ||
      isModelSelectionSaving?.() ||
      isWorkspacePermissionSaving?.()
    ) {
      return false;
    }
    const normalizedCiteMessages =
      paramsCiteMessages
        ?.map((item) => item.trim())
        .filter(Boolean)
        .slice(0, MAX_CITE_MESSAGE_COUNT) ??
      (paramsCiteMessage?.trim() ? [paramsCiteMessage.trim()] : []);
    const textWithCitation = buildCitedMessageText(
      normalizedText,
      normalizedCiteMessages,
    );

    const submittedFileList = params.fileList ?? fileList;

    const tempGroup =
      Object.groupBy(submittedFileList, (item) => {
        const name = item.name ?? "";
        const suffix = name.substring(name.lastIndexOf(".")).toLowerCase();
        return allowedImageTypes.includes(suffix) ? "image" : "file";
      }) ?? {};
    const tempFileGroup =
      Object.groupBy(params?.files ?? [], (item) => {
        const name = item.name ?? "";
        const suffix = name.substring(name.lastIndexOf(".")).toLowerCase();
        return allowedImageTypes.includes(suffix) ? "image" : "file";
      }) ?? {};

    const inputs = [
      ...(textWithCitation ? [{ input_type: "text", text: textWithCitation }] : []),
      ...getFileUrls(tempFileGroup?.image, tempGroup?.image).map((image) => ({
        input_type: "image",
        uri: image.uri || "",
        filename: image.name || "",
        input_base64: image.base64 || "",
      })),
      ...getFileUrls(tempFileGroup?.file, tempGroup?.file).map((file) => ({
        input_type: "file",
        uri: file.uri || "",
        filename: file.name || "",
      })),
    ];

    for (const file of params.referencedFiles || []) {
      if (file.uri && !inputs.some(input => 'uri' in input && input.uri === file.uri)) inputs.push(file);
    }
    if (!normalizedText && !inputs.some(input => input.input_type === 'image' && 'uri' in input && input.uri)) return false;
    setCreationError(undefined);
    pendingStops.current.delete(currentConversationIdRef.current);
    if (!currentConversationIdRef.current) {
      setDraftWorkspace(params.workspace_id
        ? { workspace_id: params.workspace_id, workspace_permission_mode: params.workspace_permission_mode, project_name: params.project_name }
        : undefined);
    }
    if (params.fileList) setFileList(submittedFileList);
    if (params.fileListRef) fileRef.current = params.fileListRef.current;
    if (params.featuredSelection) useFeaturedSelectionStore.getState().setSelection(currentConversationIdRef.current || 'new', params.featuredSelection);

    if (clearInput) {
      setContent("");
      clearMultiData();
    }

    const userMessage = {
      delta: normalizedText,
      display_delta: normalizedText,
      cite_message: normalizedCiteMessages.join("\n\n"),
      cite_messages: normalizedCiteMessages,
      cite_history_ids: paramsCiteHistoryIds?.filter(
        (historyId): historyId is string => Boolean(historyId?.trim()),
      ),
      role: RoleTypes.USER,
      images: [...(tempGroup?.image || []), ...(params.referencedFiles || []).filter(file => file.input_type === 'image' && !tempFileGroup?.image?.some(upload => upload.uri === file.uri)).map(file => ({ uid: file.uri, base64: file.input_base64 || file.uri }))],
      files: [...(tempGroup?.file || []).map(file => ({ ...file, uri: tempFileGroup?.file?.find(upload => upload.uid === file.uid)?.uri })), ...(params.referencedFiles || []).filter(file => file.input_type === 'file' && !tempFileGroup?.file?.some(upload => upload.uri === file.uri)).map(file => ({ uid: file.uri, name: file.filename, uri: file.uri }))],
      fileList: submittedFileList,
      inputs,
      finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
      create_time,
      model_mode: "value_engineering",
      mentions: params.mentions || [],
    };
    const assistantMessage = {
      role: RoleTypes.ASSISTANT,
      delta: "",
      reasoning_content: "",
      finish_reason:
        ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
      answers: [],
      sources: [],
      model_mode: "value_engineering",
    };
    const mailConfirmation = mailConfirmationMetadata(params);
    if (mailConfirmation) {
      Object.assign(userMessage, {
        mail_confirmation: mailConfirmation,
        mail_confirmation_replay_key: mailConfirmationReplays.current.put(
          currentConversationIdRef.current,
          mailConfirmationTurnSignature(userMessage),
          { ...mailConfirmation, mail_draft_patch: params.mail_draft_patch },
        ),
      });
    }
    const previousMessages = messageListRef.current;
    const confirmationConversationId = currentConversationIdRef.current;
    const { workflowAskHistoryId } = params;
    const workflowAskId = workflowAskHistoryId && params.ask_answers_structured?.ask_id;
    const updateWorkflowAskMessages = (update: (list: any[]) => any[]) => {
      const visible = currentConversationIdRef.current === confirmationConversationId;
      const list = visible ? messageListRef.current : conversationMessagesCache.current.get(confirmationConversationId);
      if (!list) return false;
      const next = update(list);
      if (next === list) return false;
      conversationMessagesCache.current.set(confirmationConversationId, next);
      streamManager.saveMessageList(confirmationConversationId, next);
      if (visible) {
        messageListRef.current = next;
        setMessageList(next);
      }
      return true;
    };
    const removeRejectedWorkflowAnswer = () => {
      clearWorkflowAskReceipt();
      const removed = updateWorkflowAskMessages(list => {
        const reply = list[list.length - 1];
        if (reply === userMessage) return list.slice(0, -1);
        return list[list.length - 2] === userMessage && reply?.role === RoleTypes.ASSISTANT && !reply.history_id
          ? list.slice(0, -2) : list;
      });
      if (removed) {
        clearStreamRecovery(confirmationConversationId);
        stopStreamAfterReconciliation(confirmationConversationId);
        if (currentConversationIdRef.current === confirmationConversationId) onRequestPendingChange?.(false);
      }
      return removed;
    };
    const readWorkflowAskReceipt = async () => {
      try {
        const response = await ChatServiceApi().conversationServiceGetConversationHistory({
          name: confirmationConversationId, anchorHistoryId: workflowAskHistoryId,
        });
        const card = buildChatMessageListFromHistory(response.data.history ?? []).find(item =>
          item.role === RoleTypes.ASSISTANT && item.history_id === workflowAskHistoryId
          && item.ask_pending?.ask_id === workflowAskId);
        if (!card || !isCurrentWorkflowAskReceipt()) return undefined;
        if (!card.ask_answered) return false;
        updateWorkflowAskMessages(list => list.map(item =>
          item.role === RoleTypes.ASSISTANT && item.history_id === workflowAskHistoryId
          && item.ask_pending?.ask_id === workflowAskId
            ? { ...item, ask_answered: true, ask_saved_answers: card.ask_saved_answers } : item));
        clearWorkflowAskReceipt();
        return true;
      } catch {
        return undefined;
      }
    };
    let workflowReceipt: Promise<boolean | undefined> | undefined;
    const isCurrentWorkflowAskReceipt = () =>
      workflowAskReceipts.current.get(confirmationConversationId)?.check === checkWorkflowAskResponse;
    const clearWorkflowAskReceipt = () => {
      if (isCurrentWorkflowAskReceipt()) {
        workflowAskReceipts.current.delete(confirmationConversationId);
      }
    };
    const checkWorkflowAskResponse = (retry = false): Promise<boolean | undefined> => {
      if (!isCurrentWorkflowAskReceipt()) return Promise.resolve(undefined);
      if (workflowReceipt && retry) {
        return workflowReceipt.then(confirmed => confirmed === true ? true : checkWorkflowAskResponse());
      }
      workflowReceipt ??= readWorkflowAskReceipt().finally(() => { workflowReceipt = undefined; });
      return workflowReceipt;
    };
    const handleWorkflowAskError = async (event?: CustomEvent) => {
      const { data, status, reason } = (event ?? {}) as { data?: string; status?: number; reason?: RealtimeRefusal };
      const refusal = parseCoreChatStreamError(data, status);
      if (refusal?.httpStatus === 503 && String(refusal.appCode) === "2004817") {
        removeRejectedWorkflowAnswer();
        message.warning(t("chat.askCardUpdatePaused"));
        return;
      }
      if (reason) {
        removeRejectedWorkflowAnswer();
        message.error(reason === "offline" ? t("chat.askCardOffline") : t("chat.askCardSubmitRetry"));
        return;
      }
      if (refusal && !refusal.historyId) {
        const confirmed = await checkWorkflowAskResponse();
        if (confirmed !== undefined) {
          removeRejectedWorkflowAnswer();
          if (!confirmed) message.error(getLocalizedErrorMessage({ response: { status, data: { code: refusal.appCode } } }));
          return;
        }
      }
      if (event?.type === "timeout") onTimeout(event);
      else if (event) onError(event);
      void checkWorkflowAskResponse();
    };
    const isEnvConfirmation = !!params.ask_answers_structured && previousMessages.some(
      (item) => item.ask_pending?.user_env_delete &&
        item.ask_pending.ask_id === params.ask_answers_structured?.ask_id,
    );
    let restoringConfirmation = false;
    const restoreEnvConfirmation = async (event?: CustomEvent) => {
      if (restoringConfirmation) return;
      restoringConfirmation = true;
      const failedMessages = currentConversationIdRef.current === confirmationConversationId
        ? messageListRef.current : conversationMessagesCache.current.get(confirmationConversationId);
      const failedAssistant = failedMessages?.[failedMessages.length - 1];
      if (!failedMessages || failedMessages[failedMessages.length - 2] !== userMessage ||
          failedAssistant?.role !== RoleTypes.ASSISTANT) return;
      clearStreamRecovery(confirmationConversationId);
      stopStreamAfterReconciliation(confirmationConversationId);
      message.error(getLocalizedErrorMessage({ response: { status: (event as any)?.status } }));
      try {
        // A confirmation can be consumed before a later preflight error. Never
        // restore its old local state without checking the persisted decision.
        const response = await ChatServiceApi().conversationServiceGetConversationHistory({
          name: confirmationConversationId,
        });
        const restored = buildChatMessageListFromHistory(response.data.history ?? []);
        if (!restored.length) return;
        const currentMessages = currentConversationIdRef.current === confirmationConversationId
          ? messageListRef.current : conversationMessagesCache.current.get(confirmationConversationId);
        // Pagination may add older messages while either request is pending.
        // Only this submission's unchanged tail may be removed; a newer turn wins.
        if (!currentMessages || currentMessages[currentMessages.length - 2] !== userMessage ||
            currentMessages[currentMessages.length - 1] !== failedAssistant) return;
        const retainedMessages = currentMessages.slice(0, -2);
        for (const item of restored) {
          if (item.ask_pending?.ask_id === params.ask_answers_structured?.ask_id && !item.ask_answered) {
            item.ask_saved_answers = retainedMessages.find(
              (previous) => previous.ask_pending?.ask_id === item.ask_pending.ask_id,
            )?.ask_saved_answers ?? item.ask_saved_answers;
          }
        }
        // History is paginated. Preserve the loaded prefix and replace only
        // refreshed records, excluding this submission's optimistic pair.
        const refreshedHistoryIds = new Set(restored.map((item) => item.history_id).filter(Boolean));
        const refreshedAskIds = new Set(restored.map((item) => item.ask_pending?.ask_id).filter(Boolean));
        const merged = [
          ...retainedMessages.filter((item) =>
            !refreshedHistoryIds.has(item.history_id) &&
            !refreshedAskIds.has(item.ask_pending?.ask_id),
          ),
          ...restored,
        ];
        conversationMessagesCache.current.set(confirmationConversationId, merged);
        streamManager.saveMessageList(confirmationConversationId, merged);
        if (currentConversationIdRef.current === confirmationConversationId) {
          messageListRef.current = merged;
          setMessageList(merged);
        }
      } catch {
        // Leave the card locked if the server's decision cannot be verified.
      }
    };
    // Only a locally refused request is known to be unsent. Anything else may
    // have reached the server and must go through normal stream recovery.
    const handleMailSubmissionError = async (event?: CustomEvent) => {
      const reason = (event as { reason?: RealtimeRefusal } | undefined)?.reason;
      if (!reason) {
        if (event?.type === "timeout") onTimeout(event);
        else onError(event);
        return;
      }
      clearStreamRecovery(confirmationConversationId);
      stopStreamAfterReconciliation(confirmationConversationId);
      const withoutSubmission = (list: any[]) => {
        if (list[list.length - 2] !== userMessage || list[list.length - 1]?.role !== RoleTypes.ASSISTANT) return list;
        const retainedMessages = list.slice(0, -2);
        conversationMessagesCache.current.set(confirmationConversationId, retainedMessages);
        streamManager.saveMessageList(confirmationConversationId, retainedMessages);
        return retainedMessages;
      };
      if (currentConversationIdRef.current === confirmationConversationId) {
        setMessageList((list) => {
          const next = withoutSubmission(list);
          messageListRef.current = next;
          return next;
        });
      } else {
        const cached = conversationMessagesCache.current.get(confirmationConversationId);
        if (cached) withoutSubmission(cached);
      }
      params.onMailSubmissionRefused?.(reason);
    };
    const newMessageList = [
      ...previousMessages,
      userMessage,
      assistantMessage,
    ];
    messageListRef.current = newMessageList;
    setMessageList(newMessageList);

    scroll.scrollToEnd();
    // The runtime recognizes rewind commands by step ID. Keep the visible name in history.
    const rewindStepId = params.workflow_control?.kind === 'rewind' && params.workflow_control.step_id;
    if (workflowAskId && workflowAskHistoryId) {
      workflowAskReceipts.current.set(confirmationConversationId, {
        historyId: workflowAskHistoryId,
        check: checkWorkflowAskResponse,
        restoreUnanswered: () => {
          if (isCurrentWorkflowAskReceipt() && removeRejectedWorkflowAnswer()) message.error(t("chat.askCardSubmitRetry"));
        },
      });
    }
    const opened = await openSSE(
      rewindStepId ? inputs.map(input => input.input_type === 'text'
        ? { ...input, text: `${t('chat.workflowRollbackPrefix')}${rewindStepId}` }
        : input) : inputs,
      ChatConversationsRequestActionEnum.ChatActionNext,
      {
        ...(params.chatConfigSnapshot ? { chat_config_snapshot: params.chatConfigSnapshot } : {}),
        ...(params.initial_model_selection ? { initial_model_selection: params.initial_model_selection } : {}),
        ...(rewindStepId ? { display_query: normalizedText } : {}),
        ...(params.workflow_control ? { workflow_control: params.workflow_control } : {}),
        ...(params.run_in_background ? { run_in_background: true } : {}),
        ...(params.workspace_id ? { workspace_id: params.workspace_id, workspace_permission_mode: params.workspace_permission_mode, project_name: params.project_name } : {}),
        ...(params.thinking_depth
          ? { thinking_depth: params.thinking_depth }
          : {}),
        ...(params.mentions?.length ? { mentions: params.mentions } : {}),
        ...(params.document_context ? { document_context: params.document_context } : {}),
        ...(paramsCiteHistoryIds?.length
          ? {
              cite_history_ids: paramsCiteHistoryIds.filter(
                (historyId): historyId is string => Boolean(historyId?.trim()),
              ),
            }
          : {}),
        ...(params.ask_answers_structured
          ? { ask_answers_structured: params.ask_answers_structured }
          : {}),
        ...(params.mail_draft_confirm_id
          ? { mail_draft_confirm_id: params.mail_draft_confirm_id }
          : {}),
        ...(typeof params.mail_draft_confirm_revision === "number" &&
        Number.isFinite(params.mail_draft_confirm_revision) &&
        params.mail_draft_confirm_revision > 0
          ? { mail_draft_confirm_revision: params.mail_draft_confirm_revision }
          : {}),
        ...(params.mail_draft_patch && Object.keys(params.mail_draft_patch).length
          ? { mail_draft_patch: params.mail_draft_patch }
          : {}),
        ...(params.mail_mailbox_confirm
          ? { mail_mailbox_confirm: params.mail_mailbox_confirm }
          : {}),
        ...(params.mail_mailbox_confirm_draft_id
          ? { mail_mailbox_confirm_draft_id: params.mail_mailbox_confirm_draft_id }
          : {}),
      },
      workflowAskId ? handleWorkflowAskError
        : isEnvConfirmation ? restoreEnvConfirmation : params.onMailSubmissionRefused ? handleMailSubmissionError : undefined,
      workflowAskId ? checkWorkflowAskResponse : undefined,
    );
    if (!opened) {
      if (workflowAskId) {
        removeRejectedWorkflowAnswer();
        message.error(t("chat.askCardSubmitRetry"));
      }
      else if (isEnvConfirmation) await restoreEnvConfirmation();
      return false;
    }

    const currentId = currentConversationIdRef.current;
    if (currentId) {
      conversationMessagesCache.current.set(currentId, newMessageList);
      streamManager.saveMessageList(currentId, newMessageList);
      if (!concurrentStream && !currentId.startsWith("temp_")) {
        emitConversationActivity({ conversationId: currentId });
        if (params.workspace_id) emitConversationGroupsChanged();
      }
    }
    return true;
  }

  const mergeHistoryPage: ChatImperativeProps["mergeHistoryPage"] = (id, history) => {
    if (currentConversationIdRef.current !== id || history.length === 0) return;
    scroll.pauseFollowing();
    setMessageList((current) => {
      if (currentConversationIdRef.current !== id) return current;
      const merged = [...current];
      const messageKey = (item: any) => item.steering_follow_up_id
        ? `${item.role}:steering:${item.steering_follow_up_id}`
        : `${item.role}:${item.history_id}`;
      const keys = new Set(current.filter((item) => item.history_id).map(messageKey));
      const records = new Map<string, any>();
      for (const item of current) {
        if (item.history_id && !item.archived_failure && !records.has(item.history_id)) {
          records.set(item.history_id, item);
        }
      }
      for (const record of history) {
        if (record.id && !records.has(record.id)) records.set(record.id, record);
      }
      const pageItems = buildChatMessageListFromHistory(history);
      const pageOrder = new Map(
        pageItems.map((item, index) => [messageKey(item), index]),
      );
      for (const item of pageItems) {
        if (keys.has(messageKey(item))) continue;
        const historyId = item.original_history_id || item.history_id;
        const record = records.get(historyId) || item;
        const position = merged.findIndex((existing) => {
          // Optimistic messages without a persisted identity remain at the tail.
          if (!existing.history_id) return true;
          const existingId = existing.original_history_id || existing.history_id;
          const existingRecord = records.get(existingId) || existing;
          const order = (existingRecord.seq || 0) - (record.seq || 0)
            || String(existingRecord.create_time || "").localeCompare(String(record.create_time || ""))
            || existingId.localeCompare(historyId);
          if (order !== 0) return order > 0;
          const existingPageOrder = pageOrder.get(messageKey(existing));
          const itemPageOrder = pageOrder.get(messageKey(item));
          if (
            existingPageOrder !== undefined &&
            itemPageOrder !== undefined &&
            existingPageOrder !== itemPageOrder
          ) {
            return existingPageOrder > itemPageOrder;
          }
          if (item.role === RoleTypes.USER || item.role === RoleTypes.SYSTEM) return existing.role === RoleTypes.ASSISTANT;
          return item.archived_failure && existing.role === RoleTypes.ASSISTANT && !existing.archived_failure;
        });
        merged.splice(position < 0 ? merged.length : position, 0, item);
        keys.add(messageKey(item));
      }
      if (merged.length === current.length) return current;
      messageListRef.current = merged;
      conversationMessagesCache.current.set(id, merged);
      streamManager.saveMessageList(id, merged);
      return merged;
    });
  };

  function replaceMessageList(id: string, list: any[], preserveScroll = false) {
    const userEdit = getUserEdit();
    const previousConversationId = currentConversationIdRef.current;
    if (previousConversationId !== id) {
      cancelPendingResume();
      clearModelFallbackNotifications();
    }
    if (previousConversationId === id) scroll.trackNewContent(messageListRef.current, list);
    if (previousConversationId && previousConversationId !== id) {
      userEdit?.persistCurrentUserMessageEditDraft(previousConversationId);
      userEdit?.resetEditState();
    }

    if (previousConversationId && previousConversationId !== id) {
      const previousRecovery =
        streamRecoveryRegistryRef.current.get(previousConversationId);
      if (previousRecovery?.status === "resuming") {
        clearStreamRecovery(previousConversationId);
      }
      if (saveTimerRef.current) {
        clearTimeout(saveTimerRef.current);
        saveTimerRef.current = null;
      }

      if (streamManager.hasActiveStream(previousConversationId)) {
        conversationMessagesCache.current.set(
          previousConversationId,
          messageListRef.current,
        );
        streamManager.saveMessageList(
          previousConversationId,
          messageListRef.current,
        );
        disconnectConversationStream(previousConversationId);
      }

      if (!concurrentStream) {
        streamManager.setActiveConversation(null);
      }
    }

    currentConversationIdRef.current = id;
    pendingClientConversationIdRef.current = "";
    setCreationError(undefined);
    setDraftWorkspace(undefined);
    restorePendingMediaCapability(id);
    const selectedRecovery = streamRecoveryRegistryRef.current.get(id);
    setStreamRecovery(
      selectedRecovery
        ? {
            conversationId: id,
            status: selectedRecovery.status,
            attempt: selectedRecovery.attempt,
            maxAttempts: STREAM_RECOVERY_MAX_ATTEMPTS,
          }
        : idleStreamRecoveryState(id),
    );

    if (!concurrentStream) {
      streamManager.setActiveConversation(id || null);
    }
    if (id) {
      // `list` was just loaded from the server and is authoritative. Reusing a
      // cached list here makes A -> B -> A navigation display the previous pane.
      conversationMessagesCache.current.set(id, list);
      streamManager.saveMessageList(id, list);
      messageListRef.current = list;
      setMessageList(list);
    } else {
      messageListRef.current = list;
      setMessageList(list);
    }
    closeSSE();

    onConversationIdChange?.(id);

    if (id) {
      userEdit?.restoreUserMessageEditDraft(id, messageListRef.current);
    }

    if (previousConversationId !== id) scroll.resetUnread();
    if (preserveScroll) scroll.pauseFollowing();
    else if (previousConversationId !== id) scroll.scrollToEndImmediately();
    else scroll.scrollToEnd();
  }

  function createNewChat() {
    cancelPendingResume();
    clearModelFallbackNotifications();
    chatInputRef.current?.clearFiles();
    setFileList([]);
    clearCiteMessages();
    clearStorePendingMessage();

    const previousConversationId = currentConversationIdRef.current;
    if (previousConversationId) {
      if (saveTimerRef.current) {
        clearTimeout(saveTimerRef.current);
        saveTimerRef.current = null;
      }

      if (streamManager.hasActiveStream(previousConversationId)) {
        conversationMessagesCache.current.set(
          previousConversationId,
          messageListRef.current,
        );
        streamManager.saveMessageList(
          previousConversationId,
          messageListRef.current,
        );

        disconnectConversationStream(previousConversationId);
      }

      if (!concurrentStream) {
        streamManager.setActiveConversation(null);
      }
    }

    currentConversationIdRef.current = "";
    pendingClientConversationIdRef.current = "";
    setCreationError(undefined);
    setDraftWorkspace(undefined);
    setMediaCapabilityDependency(null);
    streamRecoveryRegistryRef.current.clearAll();
    setStreamRecovery(idleStreamRecoveryState());
    scroll.resetUnread();
    setMessageList([]);
    messageListRef.current = [];
    scroll.scrollToEndImmediately();
    getUserEdit()?.resetEditState();
    setLoading(false);
    setIsStreaming(false);
    closeSSE();
    onConversationIdChange?.("");
    setIsChatContent(false);
  }

  function stopGeneration() {
    if (runtimeWaitAbortRef.current) {
      runtimeWaitAbortRef.current.abort();
      return;
    }
    const conversationId = currentConversationIdRef.current;

    if (conversationId) {
      const historyId = messageListRef.current.findLast((item: any) => item.role === RoleTypes.ASSISTANT)?.history_id;
      if (!historyId) {
        pendingStops.current.add(conversationId);
        return;
      }
      requestTurnStop(conversationId, historyId);
    }

    // Keep the business stream until the authoritative terminal event arrives.
  }

  function requestTurnStop(conversationId: string, historyId: string) {
    const stopChatGenerationRequest = {
      conversation_id: conversationId,
      history_id: historyId,
    };
    ChatServiceApi()
      .conversationServiceStopChatGeneration({ stopChatGenerationRequest })
      .catch((err) => message.error(getLocalizedErrorMessage(err)));
  }

  async function regenerate() {
    if (!canChat) {
      if (disabledReason) {
        message.warning(disabledReason);
      }
      return false;
    }
    if (
      activeStreamRef.current ||
      loading ||
      runtimeWaitAbortRef.current ||
      regenerateInProgressRef.current ||
      isModelSelectionSaving?.() ||
      isWorkspacePermissionSaving?.()
    ) {
      return false;
    }
    const turnInput = messageListRef.current.findLast(
      (item) => item.role === RoleTypes.USER || item.role === RoleTypes.SYSTEM,
    );
    const previousAssistant = messageListRef.current.at(-1);
    const regenerationInputs = getRegenerationInputs(turnInput);
    if (regenerationInputs.length < 1 || (previousAssistant?.seq ?? 0) > (turnInput?.seq ?? 0)) {
      message.error(t("chat.regenerateInputMissing"));
      return false;
    }

    let mailReplay;
    if (turnInput?.mail_confirmation || turnInput?.mail_confirmation_replay_key) {
      const metadata = mailConfirmationMetadata(turnInput.mail_confirmation);
      if (metadata && ["failed", "interrupted"].includes(previousAssistant?.run_status)) {
        mailReplay = mailConfirmationReplays.current.get(
          turnInput.mail_confirmation_replay_key,
          currentConversationIdRef.current,
          mailConfirmationTurnSignature(turnInput),
          metadata,
        );
      }
      if (!mailReplay) {
        message.warning(t("chat.mailDraft.retryNeedsPreview"));
        return false;
      }
    }

    regenerateInProgressRef.current = true;
    pendingStops.current.delete(currentConversationIdRef.current);

    const currentId = currentConversationIdRef.current;
    const previousMessageList = messageListRef.current;
    if (currentId) {
      clearStreamRecovery(currentId);
      streamManager.closeAndCleanup(currentId);
      conversationMessagesCache.current.delete(currentId);
    }

    const assistantMessage = {
      role: RoleTypes.ASSISTANT,
      delta: "",
      reasoning_content: "",
      finish_reason:
        ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
      answers: [],
      sources: [],
      history_id: undefined,
      id: undefined,
      feed_back: undefined,
      selected_answer_index: undefined,
      answer_preference: undefined,
    };
    const newList = [...messageListRef.current];
    // A rejected request may never have created a history row. Regenerating
    // without a persisted turn would replace the previous successful answer.
    const hasPersistedTurn = Boolean(
      turnInput?.history_id ||
      (previousAssistant?.history_id && !previousAssistant.archived_failure),
    );
    const preservesFailedAttempt =
      previousAssistant?.role === RoleTypes.ASSISTANT &&
      ["failed", "interrupted"].includes(previousAssistant.run_status);
    if (preservesFailedAttempt) {
      const originalHistoryId = previousAssistant.history_id;
      const archivedAttemptId = `${originalHistoryId || "pending"}:failed:${
        previousAssistant.run_id || Date.now()
      }`;
      newList[newList.length - 1] = {
        ...previousAssistant,
        id: archivedAttemptId,
        history_id: archivedAttemptId,
        original_history_id: originalHistoryId,
        archived_failure: true,
      };
      newList.push({
        ...assistantMessage,
        history_id: originalHistoryId,
      });
    } else {
      newList[newList.length - 1] = assistantMessage;
    }
    messageListRef.current = newList;
    setMessageList(newList);

    if (currentId) {
      conversationMessagesCache.current.set(currentId, newList);
      streamManager.saveMessageList(currentId, newList);
    }

    try {
      const opened = await openSSE(
        regenerationInputs,
        hasPersistedTurn
          ? ChatConversationsRequestActionEnum.ChatActionRegeneration
          : ChatConversationsRequestActionEnum.ChatActionNext,
        !hasPersistedTurn ? {
          ...mailReplay,
          ...(turnInput.mentions?.length ? { mentions: turnInput.mentions } : {}),
          ...(turnInput.cite_history_ids?.length
            ? { cite_history_ids: turnInput.cite_history_ids }
            : {}),
        } : mailReplay,
      );
      if (!opened) {
        messageListRef.current = previousMessageList;
        setMessageList(previousMessageList);
        if (currentId) {
          conversationMessagesCache.current.set(
            currentId,
            previousMessageList,
          );
          streamManager.saveMessageList(currentId, previousMessageList);
        }
      }
      return opened;
    } finally {
      regenerateInProgressRef.current = false;
    }
  }

  async function continueAfterMediaCapabilityConfiguration() {
    const dependency = mediaCapabilityDependency;
    if (
      !dependency ||
      mediaCapabilityCheckInProgressRef.current ||
      isModelSelectionSaving?.() ||
      isWorkspacePermissionSaving?.()
    ) return false;

    mediaCapabilityCheckInProgressRef.current = true;
    setMediaCapabilityChecking(true);
    try {
      // The tools endpoint reloads the user's current model configuration from
      // Core before asking the chat service for live capability availability.
      const tools = await listToolAssets({ silentError: true });
      const availability = new Map(
        tools.map((tool) => [tool.id, tool.isAvailable]),
      );
      const isStillMissing = dependency.missing.some(
        (item) => availability.get(item.id) !== true,
      );
      if (isStillMissing) {
        message.warning(t("chat.mediaCapabilityStillMissing"));
        return false;
      }

      const signature = mediaCapabilityDependencySignature(dependency);
      const started = await sendMessage({
        text: "已完成配置，继续工作流",
        clearInput: false,
        fileList: [],
      });
      if (!started) return false;

      if (dependency.failure_id) {
        continuedMediaCapabilityFailuresRef.current.add(signature);
        try {
          sessionStorage.setItem(`chat-capability-continued:${signature}`, "1");
        } catch {
          // The in-memory guard is sufficient for this page lifetime.
        }
      }
      if (dependency.conversation_id) {
        try {
          sessionStorage.removeItem(
            pendingMediaCapabilityStorageKey(dependency.conversation_id),
          );
        } catch {
          // The in-memory card can still be cleared below.
        }
      }
      setMediaCapabilityDependency(null);
      return true;
    } catch {
      message.error(t("chat.mediaCapabilityCheckFailed"));
      return false;
    } finally {
      mediaCapabilityCheckInProgressRef.current = false;
      setMediaCapabilityChecking(false);
    }
  }

  async function retryStreamRecovery() {
    const conversationId = currentConversationIdRef.current;
    if (!conversationId || conversationId.startsWith("temp_")) {
      return;
    }

    const latestTurn = streamRecoveryRegistryRef.current.get(conversationId)?.latestTurn;
    streamRecoveryRegistryRef.current.clear(conversationId);
    const entry = streamRecoveryRegistryRef.current.ensure(conversationId);
    entry.status = "resuming";
    entry.latestTurn = latestTurn;
    updateVisibleRecovery(conversationId, entry, 1);

    const result = await reconcileStreamRecovery(conversationId, latestTurn);
    if (result === "terminal") {
      return;
    }
    if (result === "stopped") {
      markStreamRecoveryFailed(conversationId);
      return;
    }
    scheduleStreamRecovery(conversationId);
  }

  function showAcceptedSteering(item: ConversationFollowUp) {
    if (item.conversation_id !== currentConversationIdRef.current || !item.target_history_id) return;
    const list = appendAcceptedSteering(messageListRef.current, item.target_history_id, {
      id: item.id, text: item.text,
      accepted_at: item.accepted_at ? Date.parse(item.accepted_at) / 1000 : undefined,
    });
    if (list === messageListRef.current) return;
    messageListRef.current = list;
    setMessageList(list);
    conversationMessagesCache.current.set(item.conversation_id, list);
    streamManager.saveMessageList(item.conversation_id, list);
  }

  return {
    modelFallbackNotificationHolder,
    showAcceptedSteering,
    creationError,
    draftWorkspace,
    messageList,
    setMessageList,
    loading,
    isStreaming,
    canStopGeneration,
    runtimeWaiting,
    runtimeWaitingOperation,
    streamRecovery,
    content,
    setContent,
    activeStreamRef,
    messageListRef,
    currentConversationIdRef,
    conversationMessagesCache,
    sendMessage,
    replaceMessageList,
    mergeHistoryPage,
    createNewChat,
    stopGeneration,
    regenerate,
    mediaCapabilityDependency,
    mediaCapabilityChecking,
    continueAfterMediaCapabilityConfiguration,
    retryStreamRecovery,
    updateAssistantMessage,
    openSSE,
    openResumeSSE,
    disconnectConversationStream,
    scroll,
  };
}
