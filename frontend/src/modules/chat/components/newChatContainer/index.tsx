import { useConversationUnreadStore } from "@/modules/chat/store/conversationUnread";
import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { WheelEvent as ReactWheelEvent } from "react";
import { useTranslation } from "react-i18next";
import i18n from "@/i18n";
import { message } from "antd";
import { ChatConversationsResponseFinishReasonEnum } from "@/api/generated/chatbot-client";
import { useChatMessageStore } from "@/modules/chat/store/chatMessage";
import { RoleTypes } from "@/modules/chat/constants/common";
import { collectConversationFiles } from "../ChatInput/composerReferences";
import ChatInput, {
  ChatInputImperativeProps,
  SKILL_DEPOSIT_MIN_TOOL_CALL_TURNS,
  SKILL_DEPOSIT_MIN_USER_TURNS,
  type SkillDepositStats,
} from "../ChatInput";
import FollowUpQueue from "../ChatInput/FollowUpQueue";
import "./index.scss";
import MessageList from "./components/MessageList";
import ChatMessageContent from "./components/ChatMessageContent";
import ScrollToBottomButton from "./components/ScrollToBottomButton";
import ConversationTrail from "./components/ConversationTrail";
import StreamRecoveryBanner from "./components/StreamRecoveryBanner";
import CapabilityConfigCard from "../CapabilityConfigCard";
import { useChatConversation } from "./hooks/useChatConversation";
import { useCiteMessagesInput } from "./hooks/useCiteMessagesInput";
import { useThinkingCollapse } from "./hooks/useThinkingCollapse";
import { useUserMessageEdit } from "./hooks/useUserMessageEdit";
import { useConversationFollowUps } from "./hooks/useConversationFollowUps";
import { hasMessageDeliveries } from "../ArtifactPreview/messageDeliveries";
import type { ChatContainerProps, ChatImperativeProps, ChatMessage } from "./types";
import { useConversationTrail } from "./hooks/useConversationTrail";
import { ChatServiceApi } from "@/modules/chat/utils/request";
import { mergeConversationTrailIntoMessageList } from "@/modules/chat/utils/message";
import { foldSessionPerformanceStats } from "@/modules/chat/utils/performanceStats";
import {
  DEVELOPER_ACTIVE_EVENT,
  isDeveloperModeActive,
} from "@/utils/developerMode";
import {
  fetchUserUiPreferences,
  USER_UI_PREFERENCES_CHANGED_EVENT,
} from "@/modules/user/uiPreferencesApi";
import {
  isPerformanceStatsEnabled,
  PERFORMANCE_STATS_EVENT,
} from "@/utils/performanceStatsPreference";

export type { ChatImperativeProps, ChatMessage } from "./types";

const SKILL_DEPOSIT_REMINDER_KEY_PREFIX = "skill-deposit-reminded:";
const SKILL_DEPOSIT_PROMPT_PREFIXES = ["zh-CN", "en-US"].map((language) =>
  String(
    i18n.getResource(language, "translation", "chat.skillDepositPrompt") ?? "",
  ).split("\n")[0],
);

function getSkillDepositStats(messageList: any[]): SkillDepositStats {
  const toolTurnsByHistory = new Map<string, number>();
  return messageList.reduce<SkillDepositStats>(
    (stats, item) => {
      if (item?.role === RoleTypes.USER && !item?.is_resumed) {
        const hasText = Boolean((item.delta || item.display_delta || "").trim());
        const hasInputs = Array.isArray(item.inputs) && item.inputs.length > 0;
        if (hasText || hasInputs) {
          stats.userTurns += 1;
        }
      }
      if (item?.role === RoleTypes.ASSISTANT && !item?.archived_failure) {
        const toolCallTurns = Number(item.tool_call_turns ?? 0);
        if (Number.isFinite(toolCallTurns) && toolCallTurns > 0) {
          // Steering splits one history into several displayed replies, but
          // their tool counts are cumulative observations of the same run.
          const historyId = item.original_history_id || item.history_id;
          const previous = historyId ? toolTurnsByHistory.get(historyId) ?? 0 : 0;
          stats.toolCallTurns += Math.max(0, toolCallTurns - previous);
          if (historyId) toolTurnsByHistory.set(historyId, Math.max(previous, toolCallTurns));
        }
      }
      return stats;
    },
    { userTurns: 0, toolCallTurns: 0 },
  );
}

function isSkillDepositPromptMessage(item: any, currentPrompt: string) {
  if (!item || item.role !== RoleTypes.USER) {
    return false;
  }

  const text = String(
    item.display_delta ||
      item.delta ||
      item.inputs?.find((input: any) => input?.input_type === "text")?.text ||
      "",
  ).trim();
  const prompt = currentPrompt.trim();
  return (
    Boolean(text) &&
    (text === prompt ||
      SKILL_DEPOSIT_PROMPT_PREFIXES.some((prefix) => text.startsWith(prefix)))
  );
}

function canScrollVertically(element: HTMLElement, deltaY: number) {
  const style = window.getComputedStyle(element);
  if (style.overflowY !== "auto" && style.overflowY !== "scroll") {
    return false;
  }

  const maxScrollTop = element.scrollHeight - element.clientHeight;
  if (maxScrollTop <= 1) {
    return false;
  }

  return deltaY < 0 ? element.scrollTop > 0 : element.scrollTop < maxScrollTop;
}

const ChatContainerComponent = forwardRef<ChatImperativeProps, ChatContainerProps>(
  (props, ref) => {
    const { t } = useTranslation();
    const {
      canChat = true,
      initialCard,
      sessionId = "",
      onOpenSSE,
      onOpenResumeSSE,
      onConversationIdChange,
      setShowHistoryList,
      showHistoryList,
      showHistoryButton = true,
      runInBackground = false,
      setIsChatContent,
      chatConfig,
      setChatConfig,
      setChatConfigFn,
      knowledgeRefreshKey,
      allowKnowledgeBaseSelection = true,
      allowMentions = true,
      allowLocalWorkspace = true,
      embeddingReady,
      vlmReady,
      multimodalEmbeddingReady,
      rerankReady,
      disabledReason,
      disabledDescription,
      disabledAction,
      onConversationSettingsChange,
      initialConversationSettings,
      paneHidden = false,
      hasWorkflowSession,
      lockedWorkflowMode,
      conversationTrailEnabled = true,
      showThinkingDepth = true,
      showSkillDeposit = true,
      showConversationConfig = true,
      showModelSelector = true,
      composerVariant = "default",
      paperFollowUps = false,
      modelSelectionDraft = false,
      fixedThinkingDepth,
      concurrentStream = false,
      thinkingDepth,
      onThinkingDepthChange,
      onStreamingChange,
      onRequestPendingChange,
      onOpenSideChat,
      onIntentChange,
      onMessageListChange,
    } = props;

    const { clearPendingMessage: clearStorePendingMessage } =
      useChatMessageStore();
    const chatInputRef = useRef<ChatInputImperativeProps>(null);
    const userEditRef = useRef<ReturnType<typeof useUserMessageEdit>>();
    const modelSelectionSavingRef = useRef(false);
    const [modelSelectionSaving, setModelSelectionSaving] = useState(false);
    const handleModelSelectionSavingChange = useCallback((saving: boolean) => {
      modelSelectionSavingRef.current = saving;
      setModelSelectionSaving(saving);
    }, []);
    const workspacePermissionSavingRef = useRef(false);
    const [workspacePermissionSaving, setWorkspacePermissionSaving] = useState(false);
    const [steeringSuspended, setSteeringSuspended] = useState(false);
    const handleWorkspacePermissionSavingChange = useCallback((saving: boolean) => {
      workspacePermissionSavingRef.current = saving;
      setWorkspacePermissionSaving(saving);
    }, []);
    const skillDepositWasReadyRef = useRef(false);
    const skillDepositMessageCountRef = useRef(0);
    const [developerModeActive, setDeveloperModeActive] = useState(isDeveloperModeActive());
    const [performanceStatsEnabled, setPerformanceStatsEnabled] = useState(
      isPerformanceStatsEnabled(),
    );

    useEffect(() => {
      const syncDeveloper = (event?: Event) => {
        const detail = (event as CustomEvent<{ active?: boolean }>)?.detail;
        setDeveloperModeActive(
          typeof detail?.active === "boolean" ? detail.active : isDeveloperModeActive(),
        );
      };
      const syncPreferences = (event?: Event) => {
        const detail = (event as CustomEvent<{ performance_stats_enabled?: boolean }>)?.detail;
        if (typeof detail?.performance_stats_enabled === "boolean") {
          setPerformanceStatsEnabled(detail.performance_stats_enabled);
          return;
        }
        void fetchUserUiPreferences()
          .then((prefs) => setPerformanceStatsEnabled(Boolean(prefs.performance_stats_enabled)))
          .catch(() => undefined);
      };
      window.addEventListener(DEVELOPER_ACTIVE_EVENT, syncDeveloper);
      window.addEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, syncPreferences);
      const syncPerformancePreference = (event: Event) => {
        const detail = (event as CustomEvent<{ performance_stats_enabled?: boolean }>)?.detail;
        if (typeof detail?.performance_stats_enabled === "boolean") {
          setPerformanceStatsEnabled(detail.performance_stats_enabled);
        }
      };
      window.addEventListener(PERFORMANCE_STATS_EVENT, syncPerformancePreference);
      syncPreferences();
      return () => {
        window.removeEventListener(DEVELOPER_ACTIVE_EVENT, syncDeveloper);
        window.removeEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, syncPreferences);
        window.removeEventListener(PERFORMANCE_STATS_EVENT, syncPerformancePreference);
      };
    }, []);


    const {
      thinkingCollapseMap,
      toggleThinkingCollapse,
      isThinkingCollapsed,
      collapseAllThinking,
    } = useThinkingCollapse();

    const {
      citeMessages,
      citeHistoryIds,
      handleAddCiteMessage,
      handleRemoveCiteMessage,
      clearCiteMessages,
    } = useCiteMessagesInput(chatInputRef);

    const conversation = useChatConversation({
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
      getUserEdit: () => userEditRef.current,
      isModelSelectionSaving: () => modelSelectionSavingRef.current,
      isWorkspacePermissionSaving: () => workspacePermissionSavingRef.current,
      concurrentStream,
      onRequestPendingChange,
      t,
    });

    useEffect(() => {
      onStreamingChange?.(conversation.isStreaming);
      if (conversation.isStreaming) {
        onRequestPendingChange?.(false);
      } else {
        setSteeringSuspended(false);
      }
    }, [conversation.isStreaming, onRequestPendingChange, onStreamingChange]);

    const stopGeneration = useCallback(() => {
      // Stop is asynchronous, but guidance accepted after this point would be
      // canceled before the runtime can consume it. Hide/disable steering as
      // soon as the user requests stop while keeping queue auto-dispatch tied
      // to the authoritative terminal stream event.
      setSteeringSuspended(true);
      conversation.stopGeneration();
    }, [conversation.stopGeneration]);

    const unreadConversationId = conversation.currentConversationIdRef.current || sessionId;
    useEffect(() => {
      if (!concurrentStream) useConversationUnreadStore.getState().setCount(unreadConversationId, conversation.scroll.unreadCount || 0);
    }, [concurrentStream, unreadConversationId, conversation.scroll.unreadCount]);
    useEffect(() => () => {
      if (!concurrentStream) useConversationUnreadStore.getState().setCount(unreadConversationId, 0);
    }, [concurrentStream, unreadConversationId]);

    const handleRegenerate = useCallback(() => {
      if (modelSelectionSavingRef.current || workspacePermissionSavingRef.current) {
        return;
      }

      void conversation.regenerate();
    }, [conversation.regenerate]);

    const chatContentRef = conversation.scroll.chatContentRef;
    const visibleScroll = useRef<{ sessionId?: string; top: number }>();
    const hiddenScroll = useRef<{ sessionId?: string; top: number }>();
    const pauseFollowing = conversation.scroll.pauseFollowing;
    useLayoutEffect(() => {
      const container = chatContentRef.current;
      if (!container) return;
      if (paneHidden) {
        if (!hiddenScroll.current || hiddenScroll.current.sessionId !== sessionId) {
          // A floating composer removes the transcript from layout before this effect runs.
          const lastVisible = visibleScroll.current;
          hiddenScroll.current = lastVisible && lastVisible.sessionId === sessionId
            ? lastVisible : { sessionId, top: container.scrollTop };
        }
      } else {
        const saved = hiddenScroll.current;
        hiddenScroll.current = undefined;
        // A streaming reply may have advanced the hidden list while it followed the tail.
        if (saved && saved.sessionId === sessionId && saved.top !== container.scrollTop) {
          pauseFollowing();
          container.scrollTop = saved.top;
        }
      }
    }, [chatContentRef, paneHidden, pauseFollowing, sessionId]);
    const handleConversationWheel = useCallback(
      (event: ReactWheelEvent<HTMLDivElement>) => {
        if (event.deltaY === 0) {
          return;
        }

        const target = event.target;
        const messageContainer = chatContentRef.current;
        if (
          !(target instanceof Node) ||
          !messageContainer ||
          !event.currentTarget.contains(target)
        ) {
          return;
        }

        if (messageContainer.contains(target)) {
          return;
        }

        const targetElement =
          target instanceof Element ? target : target.parentElement;
        if (
          targetElement?.closest(".input-wrapper") ||
          targetElement?.closest(".chat-source-panel") ||
          targetElement?.closest(".conversation-trail") ||
          targetElement?.closest(".writer-markdown-editor")
        ) {
          return;
        }

        let ancestor: HTMLElement | null =
          targetElement instanceof HTMLElement
            ? targetElement
            : targetElement?.parentElement ?? null;
        while (ancestor && ancestor !== event.currentTarget) {
          if (canScrollVertically(ancestor, event.deltaY)) {
            return;
          }
          ancestor = ancestor.parentElement;
        }

        if (event.deltaY < 0) conversation.scroll.pauseFollowing();
        messageContainer.scrollBy({ top: event.deltaY, behavior: "auto" });
      },
      [chatContentRef, conversation.scroll.pauseFollowing],
    );

    const trailLocateRequestRef = useRef(0);
    useEffect(() => {
      trailLocateRequestRef.current += 1;
      return () => { trailLocateRequestRef.current += 1; };
    }, [sessionId]);

    const loadTrailHistory = async (historyId: string) => {
      const id = conversation.currentConversationIdRef.current;
      if (!id) return false;
      const request = ++trailLocateRequestRef.current;
      try {
        const response = await ChatServiceApi().conversationServiceGetConversationHistory({ name: id, anchorHistoryId: historyId });
        if (request !== trailLocateRequestRef.current || conversation.currentConversationIdRef.current !== id) return false;
        conversation.mergeHistoryPage(id, response.data.history || []);
        return true;
      } catch {
        if (request === trailLocateRequestRef.current) message.error(t("chat.fork.historyLoadFailed"));
        return false;
      }
    };

    useEffect(() => {
      const latest = conversation.messageList.findLast(item => item.intent_updated?.scope === "conversation");
      onIntentChange?.(latest?.intent_updated?.intent_context ?? null);
    }, [sessionId, conversation.messageList, onIntentChange]);

    const deliveryMessagesRef = useRef<{ id: string; items: ChatMessage[] }>();
    useEffect(() => {
      const id = conversation.currentConversationIdRef.current;
      if (!id || !onMessageListChange) return;
      const items = conversation.messageList.filter(hasMessageDeliveries);
      const previous = deliveryMessagesRef.current;
      if (previous?.id === id && previous.items.length === items.length &&
          previous.items.every((item, index) => item === items[index])) return;
      deliveryMessagesRef.current = { id, items };
      onMessageListChange(id, items);
    }, [conversation.currentConversationIdRef, conversation.messageList, onMessageListChange]);

    const trailRefreshKey = `${conversation.messageList.length}:${conversation.isStreaming ? "streaming" : "idle"}`;
    const conversationTrail = useConversationTrail({
      conversationId: sessionId,
      refreshKey: trailRefreshKey,
      enabled: Boolean(sessionId) && conversationTrailEnabled,
    });
    useEffect(() => {
      if (conversationTrail.items.length === 0) {
        return;
      }
      const merged = mergeConversationTrailIntoMessageList(
        conversation.messageList,
        conversationTrail.items,
      );
      if (merged === conversation.messageList) {
        return;
      }
      conversation.messageListRef.current = merged;
      conversation.setMessageList(merged);
      const currentId = conversation.currentConversationIdRef.current;
      if (currentId) {
        conversation.conversationMessagesCache.current.set(currentId, merged);
      }
    }, [
      conversation.messageList,
      conversationTrail.items,
    ]);

    const userEdit = useUserMessageEdit({
      canChat: canChat && !modelSelectionSaving && !workspacePermissionSaving,
      disabledReason: modelSelectionSaving || workspacePermissionSaving
        ? modelSelectionSaving
          ? t("chat.modelSelectorSwitching")
          : t("chat.workspace.saving")
        : disabledReason,
      loading: conversation.loading || modelSelectionSaving || workspacePermissionSaving,
      activeStreamRef: conversation.activeStreamRef,
      messageList: conversation.messageList,
      messageListRef: conversation.messageListRef,
      setMessageList: conversation.setMessageList,
      currentConversationIdRef: conversation.currentConversationIdRef,
      conversationMessagesCache: conversation.conversationMessagesCache,
      openSSE: conversation.openSSE,
      scrollToEnd: conversation.scroll.scrollToEnd,
    });

    const sendNow = useCallback(
      (params: Parameters<typeof conversation.sendMessage>[0]) => {
        if (modelSelectionSavingRef.current || workspacePermissionSavingRef.current) {
          return Promise.resolve(false);
        }
        collapseAllThinking();
        return conversation.sendMessage(params);
      },
      [collapseAllThinking, conversation.sendMessage],
    );

    // PDF previews reserve the final ID locally. The queue exists only after
    // the first SSE acknowledgement, when the same ID stops being a draft.
    const followUps = useConversationFollowUps({
      conversationId: modelSelectionDraft ? "" : sessionId,
      isStreaming: conversation.isStreaming,
      sendNow,
      onSteerAccepted: conversation.showAcceptedSteering,
    });

    const sendMessage = useCallback(
      (params: Parameters<typeof conversation.sendMessage>[0]) => {
        const activeConversationId =
          conversation.currentConversationIdRef.current || sessionId;
        if (
          (conversation.isStreaming || conversation.activeStreamRef.current) &&
          activeConversationId &&
          !activeConversationId.startsWith("temp_")
        ) {
          if (modelSelectionDraft || params.workflowAskHistoryId) return Promise.resolve(false);
          return followUps.enqueue(params, activeConversationId);
        }
        return sendNow(params);
      },
      [
        conversation.activeStreamRef,
        conversation.currentConversationIdRef,
        conversation.isStreaming,
        followUps.enqueue,
        modelSelectionDraft,
        sendNow,
        sessionId,
      ],
    );

    userEditRef.current = userEdit;

    const skillDepositStats = useMemo(
      () => getSkillDepositStats(conversation.messageList),
      [conversation.messageList],
    );
    const performanceStats = useMemo(
      () => foldSessionPerformanceStats(conversation.messageList),
      [conversation.messageList],
    );
    const isLastUserMessageSkillDepositPrompt = useMemo(() => {
      const lastUserMessage = conversation.messageList.findLast(
        (item) => item?.role === RoleTypes.USER,
      );
      return isSkillDepositPromptMessage(
        lastUserMessage,
        t("chat.skillDepositPrompt"),
      );
    }, [conversation.messageList, t]);
    const canSkillDeposit =
      skillDepositStats.userTurns >= SKILL_DEPOSIT_MIN_USER_TURNS &&
      skillDepositStats.toolCallTurns >= SKILL_DEPOSIT_MIN_TOOL_CALL_TURNS &&
      !isLastUserMessageSkillDepositPrompt;
    const isSkillDepositTurnFinished = useMemo(() => {
      const lastAssistantMessage = conversation.messageList.findLast(
        (item) => item?.role === RoleTypes.ASSISTANT,
      );
      return Boolean(
        lastAssistantMessage &&
          (lastAssistantMessage.run_status ||
            lastAssistantMessage.finish_reason !==
              ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified),
      );
    }, [conversation.messageList]);
    const shouldRemindSkillDeposit =
      canSkillDeposit &&
      isSkillDepositTurnFinished &&
      !conversation.isStreaming &&
      !conversation.loading;

    useEffect(() => {
      const previousMessageCount = skillDepositMessageCountRef.current;
      skillDepositMessageCountRef.current = conversation.messageList.length;
      if (
        previousMessageCount === 0 &&
        conversation.messageList.length > 0 &&
        canSkillDeposit &&
        !conversation.isStreaming &&
        !conversation.loading
      ) {
        skillDepositWasReadyRef.current = true;
      }
    }, [
      canSkillDeposit,
      conversation.isStreaming,
      conversation.loading,
      conversation.messageList.length,
    ]);

    useEffect(() => {
      if (!canSkillDeposit) {
        skillDepositWasReadyRef.current = false;
        return;
      }
      if (!shouldRemindSkillDeposit || skillDepositWasReadyRef.current) {
        return;
      }

      const conversationId =
        conversation.currentConversationIdRef.current || sessionId;
      if (!conversationId || conversationId.startsWith("temp_")) {
        return;
      }

      skillDepositWasReadyRef.current = true;
      const reminderKey = `${SKILL_DEPOSIT_REMINDER_KEY_PREFIX}${conversationId}`;
      if (sessionStorage.getItem(reminderKey)) {
        return;
      }
      sessionStorage.setItem(reminderKey, "1");
      message.info(t("chat.skillDepositReminder"));
    }, [
      canSkillDeposit,
      conversation.currentConversationIdRef,
      sessionId,
      shouldRemindSkillDeposit,
      t,
    ]);

    useImperativeHandle(ref, () => ({
      getLatestMessageText: () => {
        const last = conversation.messageListRef.current.findLast(item =>
          (item.role === RoleTypes.USER || item.role === RoleTypes.ASSISTANT) &&
          !item.is_resumed && (item.display_delta || item.delta)?.trim());
        return (last?.display_delta || last?.delta)?.trim().slice(0, 240);
      },
      replaceMessageList: conversation.replaceMessageList,
      mergeHistoryPage: conversation.mergeHistoryPage,
      createNewChat: conversation.createNewChat,
      sendMessage,
      prepareMessage: ({
        text,
        citeMessage,
        citeMessages: nextCiteMessages,
        appendCitations = false,
        appendText = false,
      }) => {
        if (text !== undefined) {
          conversation.setContent(current => appendText && current.trim() ? `${current}\n\n${text}` : text);
        }
        if (!appendCitations) {
          clearCiteMessages();
        }
        const citations = nextCiteMessages ?? (citeMessage ? [citeMessage] : []);
        citations.forEach((citation) => handleAddCiteMessage(citation));
        requestAnimationFrame(() => chatInputRef.current?.focus());
      },
      disconnectConversationStream: conversation.disconnectConversationStream,
      uploadFiles: (files: File[]) => {
        chatInputRef.current?.uploadFiles(files);
      },
      openResumeSSE: onOpenResumeSSE
        ? conversation.openResumeSSE
        : undefined,
      focusInput: () => chatInputRef.current?.focus(),
    }));

    const renderText = useCallback(
      (item: any, uniqueKey?: string) => (
        <ChatMessageContent
          item={item}
          uniqueKey={uniqueKey}
          conversationId={conversation.currentConversationIdRef.current || sessionId}
          onCiteMessage={handleAddCiteMessage}
          isThinkingCollapsed={isThinkingCollapsed}
          onToggleThinkingCollapse={toggleThinkingCollapse}
        />
      ),
      [conversation, handleAddCiteMessage, isThinkingCollapsed, sessionId, toggleThinkingCollapse],
    );

    const handleSkillDeposit = useCallback(() => {
      clearCiteMessages();
      sendMessage({
        text: t("chat.skillDepositPrompt"),
        clearInput: true,
        create_time: new Date().toISOString(),
      });
    }, [clearCiteMessages, sendMessage, t]);

    return (
      <div
        className="chat-chat-container"
        onWheelCapture={handleConversationWheel}
      >
        {conversation.modelFallbackNotificationHolder}
        <div className="chat-box">
          <div className="chat-main-column">
            <MessageList
              paperFollowUps={paperFollowUps}
              footer={props.messageFooter}
              vlmReady={vlmReady}
              onFork={props.onFork}
              forkPending={props.forkPending}
              messageList={conversation.messageList}
              initialCard={initialCard}
              suppressAskPending={Boolean(conversation.mediaCapabilityDependency)}
              capabilityConfigCard={(
                <CapabilityConfigCard
                  detail={conversation.mediaCapabilityDependency}
                  continueDisabled={
                    !canChat ||
                    conversation.loading ||
                    conversation.isStreaming ||
                    conversation.runtimeWaiting ||
                    modelSelectionSaving ||
                    workspacePermissionSaving
                  }
                  continueLoading={conversation.mediaCapabilityChecking}
                  onContinue={() => {

                    void conversation.continueAfterMediaCapabilityConfiguration();
                  }}
                />
              )}
              sendMessage={(text, clearInput, extras) => {
                return sendMessage({ text, clearInput, ...(extras ?? {}) });
              }}
              regenerate={handleRegenerate}
              regenerateDisabled={
                !canChat ||
                conversation.loading ||
                conversation.isStreaming ||
                conversation.runtimeWaiting ||
                modelSelectionSaving ||
                workspacePermissionSaving
              }
              stopGeneration={conversation.stopGeneration}
              chatBusy={conversation.loading || conversation.isStreaming || conversation.runtimeWaiting}
              renderText={renderText}
              updateAssistantMessage={conversation.updateAssistantMessage}
              onCiteMessage={handleAddCiteMessage}
              onOpenSideChat={onOpenSideChat}
              onScroll={() => {
                if (!paneHidden && chatContentRef.current) visibleScroll.current = { sessionId, top: chatContentRef.current.scrollTop };
                conversation.scroll.handleScroll();
              }}
              chatContentRef={conversation.scroll.chatContentRef}
              sessionId={sessionId}
              editingUserMessageIndex={userEdit.editingUserMessageIndex}
              editingUserMessageText={userEdit.editingUserMessageText}
              editingUserMessageCites={userEdit.editingUserMessageCites}
              onUserMessageEditTextChange={userEdit.setEditingUserMessageText}
              onRemoveEditingUserMessageCite={
                userEdit.handleRemoveEditingUserMessageCite
              }
              onStartEditUserMessage={userEdit.handleStartEditUserMessage}
              onCancelEditUserMessage={userEdit.handleCancelEditUserMessage}
              onResendEditedUserMessage={userEdit.handleResendEditedUserMessage}
              onCopyUserMessage={userEdit.handleCopyUserMessage}
            />

            {conversation.messageList.length > 0 && (
              <ScrollToBottomButton
                visible={conversation.scroll.showScrollButton}
                inputHeight={conversation.scroll.inputHeight}
                onClick={conversation.scroll.handleToBottom}
              />
            )}

            <StreamRecoveryBanner
              recovery={conversation.streamRecovery}
              onReconnect={conversation.retryStreamRecovery}
            />

            {conversation.creationError && <p role="alert">{conversation.creationError}</p>}
            <ChatInput
              conversationFiles={collectConversationFiles(conversation.messageList)}
              draftWorkspace={conversation.draftWorkspace}
              sideChatAction={props.sideChatAction}
              value={conversation.content}
              onChange={conversation.setContent}
              onSend={props.onComposerSend ?? sendMessage}
              followUpQueue={(
                <FollowUpQueue
                  items={followUps.items}
                  isStreaming={conversation.isStreaming && !steeringSuspended && followUps.supportsSteering}
                  onSteer={(item) => void followUps.steer(item)}
                  onRetry={(item) => void followUps.retry(item)}
                  onRemove={(item) => void followUps.remove(item)}
                  onUpdate={(item, text) => void followUps.update(item, text)}
                  onReorder={(orderedIds) => void followUps.reorder(orderedIds)}
                />
              )}
              openHistory={
                setShowHistoryList ? () => setShowHistoryList(true) : undefined
              }
              isChatContent={true}
              showHistoryList={showHistoryList}
              showHistoryButton={showHistoryButton}
              showPromptSuggestions={false}
              openNewChat={conversation.createNewChat}
              ref={chatInputRef}
              onHeightChange={conversation.scroll.handleInputHeightChange}
              chatConfig={chatConfig}
              setChatConfig={setChatConfig}
              setChatConfigFn={setChatConfigFn}
              knowledgeRefreshKey={knowledgeRefreshKey}
              allowKnowledgeBaseSelection={allowKnowledgeBaseSelection}
              allowMentions={allowMentions}
              allowLocalWorkspace={allowLocalWorkspace}
              embeddingReady={embeddingReady}
              vlmReady={vlmReady}
              multimodalEmbeddingReady={multimodalEmbeddingReady}
              rerankReady={rerankReady}
              sessionId={sessionId}
              launchAgentProfile={props.launchAgentProfile}
              isStreaming={conversation.isStreaming}
              canStopGeneration={conversation.canStopGeneration}
              onStopGeneration={stopGeneration}
              disabled={!canChat || conversation.runtimeWaiting}
              disabledReason={canChat ? undefined : disabledReason}
              disabledDescription={canChat ? undefined : disabledDescription}
              disabledAction={canChat ? undefined : disabledAction}
              citeMessages={citeMessages}
              citeHistoryIds={citeHistoryIds}
              onRemoveCiteMessage={handleRemoveCiteMessage}
              onClearCiteMessage={clearCiteMessages}
              skillDepositStats={skillDepositStats}
              skillDepositDisabledReason={
                isLastUserMessageSkillDepositPrompt
                  ? t("chat.skillDepositAlreadyRequestedTooltip")
                  : undefined
              }
              onSkillDeposit={handleSkillDeposit}
              onConversationSettingsChange={onConversationSettingsChange}
              initialConversationSettings={initialConversationSettings}
              hasWorkflowSession={hasWorkflowSession}
              lockedWorkflowMode={lockedWorkflowMode}
              showThinkingDepth={showThinkingDepth}
              showSkillDeposit={showSkillDeposit}
              showConversationConfig={showConversationConfig}
              showModelSelector={showModelSelector}
              placeholder={composerVariant === "paper" ? t("paperShell.askPlaceholder") : undefined}
              composerVariant={composerVariant}
              modelSelectionDraft={modelSelectionDraft}
              modelSelectorBusy={conversation.runtimeWaiting}
              onModelSelectionSavingChange={handleModelSelectionSavingChange}
              onWorkspacePermissionSavingChange={handleWorkspacePermissionSavingChange}
              fixedThinkingDepth={fixedThinkingDepth}
              showPerformanceStats={developerModeActive && performanceStatsEnabled}
              performanceStats={performanceStats}
              thinkingDepth={thinkingDepth}
              onThinkingDepthChange={onThinkingDepthChange}
              runInBackground={runInBackground}
            />
          </div>
        </div>
        <ConversationTrail
          key={sessionId || "new-conversation"}
          items={conversationTrail.items}
          scrollContainerRef={conversation.scroll.chatContentRef}
          messageListLength={conversation.messageList.length}
          loading={conversationTrail.loading}
          error={conversationTrail.error}
          onRetry={conversationTrail.retry}
          onLocate={loadTrailHistory}
          onNavigate={conversation.scroll.pauseFollowing}
        />
      </div>
    );
  },
);

ChatContainerComponent.displayName = "ChatContainerComponent";

export default ChatContainerComponent;
