import { AcademicSummaryContext } from '@/modules/knowledge/components/PaperTasks/academicSummaryContext';
import AcademicChatBanner, { useAcademicChatSummary } from "@/modules/knowledge/components/PaperTasks/ChatBanner";
import {
  TOPIC_EXPLAINER_PROFILE,
  readConversationAgentProfile,
  type AgentProfile,
} from "@/modules/chat/constants/agentProfile";
import { TopicExplainerPreviewContext } from "@/modules/chat/components/MarkdownViewer/TopicExplainerPreviewContext";
import WorkflowShortcuts from "../../components/WorkflowShortcuts";
import { useWorkflowShortcutDrag } from "../../components/WorkflowShortcuts/useWorkflowShortcutDrag";
import { FC, type ReactNode, type CSSProperties, useRef, useState, useEffect, useLayoutEffect, useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { localizeErrorCode } from "@/components/request";
import { Alert, Button, Dropdown, message, Space } from "antd";
import { useLocation } from "react-router-dom";
import { flushWorkflowEdits } from "@/modules/chat/utils/workflowEditFlush";
import { AgentAppsAuth } from "@/components/auth";
import type { ConversationForkCapability } from "@/api/generated/core-client";
import { CONVERSATION_TITLE_CHANGED_EVENT, revealChatConversation, type ConversationTitleChangedDetail } from "@/modules/chat/constants/chat";
import ForkStatus from "@/modules/chat/components/ForkConversation/ForkStatus";
import { useForkConversation } from "@/modules/chat/components/ForkConversation/useForkConversation";
import type { ThinkingDepth } from "@/modules/chat/store/chatThink";
import { MinusOutlined, RightOutlined, LoadingOutlined, MessageOutlined, DownOutlined, AppstoreOutlined, UnorderedListOutlined } from "@ant-design/icons";
import { v4 as uuidv4 } from "uuid";
import {
  ChatConversationsRequestActionEnum,
  Query,
} from "@/api/generated/chatbot-client";

import ChatContainerComponent, {
  ChatImperativeProps,
} from "@/modules/chat/components/newChatContainer";
import "./index.scss";
import UIUtils from "@/modules/chat/utils/ui";
import { workflowUICacheKey } from '@/modules/chat/utils/workflowUIIdentity';
import InitialCard from "@/modules/chat/components/InitialCard";
import { ChatConfig } from "@/modules/chat/components/ChatConfigs";
import { createChatStream } from "@/modules/chat/utils/chatStream";
import {
  CHAT_RESUME_STREAM_URL,
  CHAT_STREAM_URL,
  ChatServiceApi,
  ConversationSettingsApi,
  parseConversationRuntimeSettings,
  resolveConversationThinkingDepth,
  type ConversationRuntimeSettings,
} from "@/modules/chat/utils/request";
import {
  draftStore,
  buildWorkflowSearchConfig,
  filterWorkflowTabs,
  useWorkflowStore,
} from "@/modules/chat/store/workflowPanel";
import { workflowDisplayLabel } from "@/modules/chat/store/workflowStatus";
import { useChatMessageStore } from "@/modules/chat/store/chatMessage";
import {
  DEVELOPER_ACTIVE_EVENT,
  isDeveloperModeActive,
} from "@/utils/developerMode";
import { allowedUploadTypes } from "@/modules/chat/components/ImageUpload";
import {
  CHAT_CONVERSATION_LIST_REFRESH_EVENT,
  CHAT_PENDING_CONVERSATION_GROUP_KEY,
  CHAT_SELECT_CONVERSATION_EVENT,
  CHAT_OPEN_ARTIFACT_PANEL_EVENT,
  WORKFLOW_PANEL_EXPANDED_EVENT,
  type ChatOpenArtifactPanelDetail,
} from "@/modules/chat/constants/chat";
import { buildChatMessageListFromHistory } from "@/modules/chat/utils/message";
import { buildEnvironmentContext } from "@/modules/chat/utils/environment";
import ArtifactPreview from "@/modules/chat/components/ArtifactPreview";
import { ArtifactPreviewContext, useArtifactPreviewController } from "@/modules/chat/components/ArtifactPreview/context";
import ArtifactPanel from "@/modules/chat/components/ArtifactPanel";
import { collectMessageDeliveries } from "@/modules/chat/components/ArtifactPreview/messageDeliveries";
import type { ChatMessage } from "@/modules/chat/components/newChatContainer/types";
import TaskCenter from "@/modules/chat/components/TaskCenter";
import { useTaskRunScope } from "@/modules/chat/components/TaskCenter/useTaskRunScope";
import { taskCenterDisplayCount } from "@/modules/chat/components/TaskCenter/taskTimeline";
import { useTaskCenterStore } from "@/modules/chat/store/taskCenter";
import type { SubAgentTask } from "@/modules/chat/store/taskCenter";
import { useChatInputStore } from "@/modules/chat/store/chatInput";
import { useChatThinkStore } from "@/modules/chat/store/chatThink";
import ConversationRelationBanner from "@/modules/chat/components/ConversationRelationBanner";
import SideChatPanel, {
  type SideChatConversation,
  type SideChatSource,
} from "@/modules/chat/components/SideChatPanel";
import {
  CONVERSATION_RELATION_SIDECHAT,
  canStartSidechat,
  getConversationRelation,
  type ConversationRelation,
} from "@/modules/chat/utils/conversationRelation";
import {
  NEW_CHAT_MODEL_SELECTION_KEY,
  toChatModelSelectionRequest,
  useModelSelectionStore,
  type ChatModelSelectionRequest,
} from "@/modules/chat/store/modelSelection";

// Stable empty reference to avoid returning a fresh array from the zustand
// selector on every render, which (with useSyncExternalStore) would trigger an
// infinite re-render loop (React error #185).
const EMPTY_TASKS: SubAgentTask[] = [];
type ExpandedRailTab = "chat" | "tasks";
const CONVERSATION_HISTORY_RETRY_DELAYS_MS = [0, 500, 1500];
const EMPTY_HISTORY_WINDOW = { older: "", newer: "", next: "" };

async function loadConversationHistory(conversationId: string, anchorHistoryId?: string) {
  let lastError: unknown;
  for (const delayMs of CONVERSATION_HISTORY_RETRY_DELAYS_MS) {
    if (delayMs > 0) {
      await new Promise((resolve) => setTimeout(resolve, delayMs));
    }
    try {
      return await ChatServiceApi()
        .conversationServiceGetConversationHistory({
          name: conversationId,
          anchorHistoryId,
        });
    } catch (error) {
      lastError = error;
    }
  }
  throw lastError;
}

interface IChatLayoutProps {
  launchAgentProfile?: AgentProfile;
  conversationId?: string;
  setIsChatContent: (isChatContent: boolean) => void;
  initchatConfig: ChatConfig;
  setChatConfigFn: (val: ChatConfig) => void;
  canChat: boolean;
  embeddingReady?: boolean | null;
  vlmReady?: boolean | null;
  multimodalEmbeddingReady?: boolean | null;
  rerankReady?: boolean | null;
  chatDisabledReason?: string;
  chatDisabledDescription?: ReactNode;
  chatDisabledAction?: ReactNode;
  /** Workflow settings selected on the welcome screen before the first message is sent. */
  initPendingConversationSettings?: ConversationRuntimeSettings | null;
}

const ChatLayout: FC<IChatLayoutProps> = (props) => {
  const { t, i18n } = useTranslation();
  const {
    conversationId: routeConversationId,
    launchAgentProfile,
    setIsChatContent,
    initchatConfig,
    setChatConfigFn,
    canChat,
    embeddingReady,
    vlmReady,
    multimodalEmbeddingReady,
    rerankReady,
    chatDisabledReason,
    chatDisabledDescription,
    chatDisabledAction,
    initPendingConversationSettings,
  } = props;
  const [sessionId, setSessionId] = useState("");
  const [conversationProfile, setConversationProfile] = useState<{
    id: string;
    profile: AgentProfile | undefined;
  }>();
  const activeConversationId = routeConversationId || sessionId;
  const activeAgentProfile = activeConversationId
    ? (conversationProfile?.id === activeConversationId ? conversationProfile.profile : undefined)
    : launchAgentProfile;
  const isTopicExplainer = activeAgentProfile === TOPIC_EXPLAINER_PROFILE;
  const hasContextPanel = !isTopicExplainer;
  const [academicConversation, setAcademicConversation] = useState("");
  const [previewConversation, setPreviewConversation] = useState<{ id: string; title?: string }>();
  const [waitingForAcademicLaunch, setWaitingForAcademicLaunch] = useState(false);
  const artifactPreview = useArtifactPreviewController(routeConversationId || sessionId);
  const [deliveryMessages, setDeliveryMessages] = useState<{ id: string; items: ChatMessage[] }>();
  const handleDeliveryMessages = useCallback((id: string, items: ChatMessage[]) => {
    setDeliveryMessages({ id, items });
  }, []);
  const messageDeliveries = useMemo(() => deliveryMessages && deliveryMessages.id === activeConversationId
    ? collectMessageDeliveries(deliveryMessages.id, deliveryMessages.items, activeAgentProfile)
    : undefined, [activeAgentProfile, activeConversationId, deliveryMessages]);
  const fork = useForkConversation(routeConversationId || sessionId);
  const location = useLocation();
  const anchorHistoryId = new URLSearchParams(location.search).get("anchor_history_id") || undefined;
  const [forkSupported, setForkSupported] = useState(false);
  const forkMetadataId = useRef("");
  const [forkThinkingDepth, setForkThinkingDepth] = useState<ThinkingDepth>();
  const [savingForkThinkingDepthFor, setSavingForkThinkingDepthFor] = useState<string[]>([]);
  const forkThinkingDepthSavesRef = useRef(new Set<string>());
  const [loadError, setLoadError] = useState(false);
  const [blockedLibraryChat, setBlockedLibraryChat] = useState("");
  const libraryUnavailable = Boolean(activeConversationId && blockedLibraryChat === activeConversationId);
  const [historyWindow, setHistoryWindow] = useState(EMPTY_HISTORY_WINDOW);
  const [windowLoading, setWindowLoading] = useState(false);
  const windowRequestRef = useRef<AbortController | null>(null);

  const [chatConfig, setChatConfig] = useState<ChatConfig>(
    routeConversationId ? { knowledgeBaseId: [] } : initchatConfig || {},
  );
  // Pending workflow settings from the chat config popover before a conversation is created.
  // Initialised from the welcome-screen selection when provided.
  const pendingConversationSettingsRef = useRef<ConversationRuntimeSettings | null>(
    initPendingConversationSettings ?? null,
  );
  // Workflow settings loaded from conversation detail (for existing conversations).
  const [conversationSettings, setConversationSettings] = useState<ConversationRuntimeSettings | undefined>(undefined);
  const [isTaskConversation, setIsTaskConversation] = useState(false);
  const [conversationRelation, setConversationRelation] =
    useState<ConversationRelation | null>(null);
  useEffect(() => {
    const renamed = (event: Event) => {
      const { conversationId, displayName } = (event as CustomEvent<ConversationTitleChangedDetail>).detail;
      setPreviewConversation(current => current?.id === conversationId ? { id: conversationId, title: displayName } : current);
      setConversationRelation(current => current?.parentConversationId === conversationId
        ? { ...current, parentDisplayName: displayName } : current);
    };
    window.addEventListener(CONVERSATION_TITLE_CHANGED_EVENT, renamed);
    return () => window.removeEventListener(CONVERSATION_TITLE_CHANGED_EVENT, renamed);
  }, []);
  const [panelView, setPanelView] = useState<"overview" | "sidechat">("overview");
  const [conversationIntent, setConversationIntent] = useState<Record<string, unknown> | null>(null);
  const [sideChats, setSideChats] = useState<Record<string, SideChatSource>>({});
  const [knowledgeRefreshKey, setKnowledgeRefreshKey] = useState(0);
  const [isTaskPanelCollapsed, setIsTaskPanelCollapsed] = useState(true);
  const [panelWidth, setPanelWidth] = useState<number>(0); // 0 = use CSS default
  const [workflowPanelExpanded, setWorkflowPanelExpanded] = useState(false);
  const [expandedRailTab, setExpandedRailTab] = useState<ExpandedRailTab>("chat");
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [transcriptOpen, setTranscriptOpen] = useState(false);
  const railHidden = workflowPanelExpanded && railCollapsed;
  const floatingTranscript = railHidden && transcriptOpen;
  const shortcutsRef = useRef<HTMLDivElement>(null);
  const transcriptPaneRef = useRef<HTMLDivElement>(null);
  const alignTranscript = useCallback(() => {
    const dock = shortcutsRef.current;
    const launcher = dock?.querySelector<HTMLElement>('[data-tab="chat"]');
    const pane = transcriptPaneRef.current;
    const bounds = dock?.offsetParent;
    if (!launcher || !pane || !bounds) return;
    const parent = bounds.getBoundingClientRect();
    const button = launcher.getBoundingClientRect();
    const x = Math.max(8, button.right - parent.left - pane.offsetWidth);
    const belowDock = dock.getBoundingClientRect().bottom - parent.top + 8;
    const above = button.bottom - parent.top - 8;
    const below = bounds.clientHeight - belowDock - 8;
    const openAbove = above >= below;
    pane.style.setProperty("--transcript-space", Math.max(0, openAbove ? above : below) + "px");
    const y = openAbove ? button.bottom - parent.top - pane.offsetHeight : belowDock;
    pane.style.setProperty("--transcript-x", x + "px");
    pane.style.setProperty("--transcript-y", y + "px");
    const left = button.left - parent.left - x;
    const top = button.top - parent.top - y;
    pane.style.setProperty("--launcher-clip", `inset(${top}px ${pane.offsetWidth - left - button.width}px ${pane.offsetHeight - top - button.height}px ${left}px round 26px)`);
  }, []);
  const transcriptDrag = useWorkflowShortcutDrag("[data-drag-handle]", shortcutsRef, alignTranscript);
  useLayoutEffect(() => {
    const pane = transcriptPaneRef.current;
    if (!railHidden || !pane?.offsetParent) return;
    alignTranscript();
    const observer = new ResizeObserver(alignTranscript);
    observer.observe(pane);
    observer.observe(pane.offsetParent);
    return () => observer.disconnect();
  }, [railHidden, alignTranscript]);
  useLayoutEffect(() => {
    if (!railHidden) setTranscriptOpen(false);
    if (floatingTranscript) transcriptPaneRef.current?.focus({ preventScroll: true });
  }, [floatingTranscript, railHidden]);
  const [taskTabVisited, setTaskTabVisited] = useState(false);
  const [isArtifactPanelRequested, setIsArtifactPanelRequested] = useState(false);
  const [developerModeActive, setDeveloperModeActiveState] = useState(
    isDeveloperModeActive,
  );

  useEffect(() => {
    const handleDeveloperModeChange = (event: Event) => {
      const detail = (event as CustomEvent<{ active?: boolean }>).detail;
      setDeveloperModeActiveState(
        typeof detail?.active === "boolean"
          ? detail.active
          : isDeveloperModeActive(),
      );
    };
    window.addEventListener(DEVELOPER_ACTIVE_EVENT, handleDeveloperModeChange);
    return () => {
      window.removeEventListener(DEVELOPER_ACTIVE_EVENT, handleDeveloperModeChange);
    };
  }, []);

  useLayoutEffect(() => {
    setWorkflowPanelExpanded(false);

    const handleExpandedChange = (event: Event) => {
      const detail = (event as CustomEvent<{ conversationId: string; expanded: boolean }>).detail;
      if (detail.conversationId === sessionId) {
        setWorkflowPanelExpanded(detail.expanded);
      }
    };
    window.addEventListener(WORKFLOW_PANEL_EXPANDED_EVENT, handleExpandedChange);
    return () => window.removeEventListener(WORKFLOW_PANEL_EXPANDED_EVENT, handleExpandedChange);
  }, [sessionId]);

  // Keep pending settings in sync with the welcome screen while no conversation is active.
  useEffect(() => {
    if (!sessionId) {
      pendingConversationSettingsRef.current = initPendingConversationSettings ?? null;
    }
  }, [initPendingConversationSettings, sessionId]);

  // Load persisted workflow settings once a real conversation id is available.
  useEffect(() => {
    if (sessionId && forkMetadataId.current === sessionId) return;
    setForkSupported(false);
    if (!sessionId || sessionId.startsWith('temp_')) {
      setConversationRelation(null);
      if (!sessionId) {
        setConversationSettings(undefined);
      }
      return;
    }
    let cancelled = false;
    ChatServiceApi()
      .conversationServiceGetConversationDetail({ conversation: sessionId })
      .then((detailRes) => {
        if (cancelled) {
          return;
        }
        setConversationProfile({ id: sessionId, profile: readConversationAgentProfile(detailRes.data.conversation) });
        setForkSupported(Boolean((detailRes.data.conversation as { fork_capability?: ConversationForkCapability })?.fork_capability?.supported));
        setConversationSettings(
          parseConversationRuntimeSettings(detailRes.data.conversation),
        );
        setIsTaskConversation(Boolean((detailRes.data.conversation as { is_task_conv?: boolean })?.is_task_conv));
        setPreviewConversation({ id: sessionId, title: detailRes.data.conversation?.display_name });
        revealChatConversation(detailRes.data.conversation);
        setConversationRelation(
          getConversationRelation(detailRes.data.conversation),
        );
        const depth = resolveConversationThinkingDepth(detailRes.data.conversation);
        if (getConversationRelation(detailRes.data.conversation)?.relationType === "fork") {
          setForkThinkingDepth(depth);
        } else {
          useChatThinkStore.getState().setThinkingDepth(depth);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [sessionId]);
  const panelDragRef = useRef<{ startX: number; startW: number } | null>(null);

  const onPanelResizeStart = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    const panel = (e.currentTarget as HTMLElement).parentElement;
    if (!panel) return;
    panelDragRef.current = { startX: e.clientX, startW: panel.offsetWidth };
    const onMove = (me: MouseEvent) => {
      if (!panelDragRef.current) return;
      const delta = panelDragRef.current.startX - me.clientX;
      const next = Math.max(260, Math.min(700, panelDragRef.current.startW + delta));
      setPanelWidth(next);
    };
    const onUp = () => {
      panelDragRef.current = null;
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
    };
    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
  }, []);
  const [isRestoringConversation, setIsRestoringConversation] = useState(
    Boolean(routeConversationId),
  );

  const { pendingMessage, clearPendingMessage } = useChatMessageStore();
  const pendingInitialModelSelectionRef =
    useRef<ChatModelSelectionRequest | null>(null);
  const pendingClientConversationIdRef = useRef("");

  const chatRef = useRef<ChatImperativeProps>(null);
  const sideChatReturnFocusRef = useRef<HTMLElement | null>(null);
  const loadConversationRequestRef = useRef(0);

  const autoRunning = useWorkflowStore((s) =>
    sessionId ? (s.autoRunningByConversation[sessionId] ?? false) : false,
  );
  const workflowSession = useWorkflowStore((s) =>
    sessionId ? s.sessionByConversation[sessionId] ?? null : null,
  );
  const academicSummary = useAcademicChatSummary(
    activeConversationId === academicConversation ? activeConversationId : "",
    sessionId === activeConversationId && workflowSession?.workflow_id === "paper_expansion" && workflowSession.status === "completed",
  );
  useLayoutEffect(() => {
    setExpandedRailTab("chat");
    setRailCollapsed(false);
    setTaskTabVisited(false);
  }, [sessionId, workflowSession?.session_id]);
  const railDisplay = workflowSession?.projection?.display;
  const railStatus = t(workflowDisplayLabel(railDisplay?.status, railDisplay?.reason));
  const railTabsRef = useRef<HTMLDivElement>(null);
  const workflowLanguage = i18n.language || "";
  const workflowUI = useWorkflowStore((s) => {
    const workflowId = workflowSession?.workflow_id;
    return workflowId
      ? s.workflowUIByWorkflow[workflowUICacheKey(workflowId, workflowSession?.pinned_revision_id, workflowLanguage)]
      : undefined;
  });
  const fetchWorkflowUI = useWorkflowStore((s) => s.fetchWorkflowUI);
  useEffect(() => {
    if (!workflowSession?.workflow_id) return;
    void fetchWorkflowUI(workflowSession.workflow_id, workflowSession.pinned_revision_id);
  }, [fetchWorkflowUI, workflowLanguage, workflowSession?.workflow_id, workflowSession?.pinned_revision_id, workflowSession?.session_id]);
  const workflowMilestoneCount = useMemo(() => {
    // Completed sessions may legitimately end on an optional earlier branch;
    // their persisted attempts are then the authoritative final total.
    if (workflowSession?.status === "completed" || !workflowUI?.tabs?.length) {
      return undefined;
    }
    const count = filterWorkflowTabs(
      workflowUI.tabs,
      workflowSession?.slots ?? [],
      workflowUI.tab_visibility_ready_material,
      { steps: workflowSession?.steps, projection: workflowSession?.projection },
      workflowUI.hide_skipped_steps,
    ).filter(tab => {
      const stepIds = tab.status_step_ids?.length ? tab.status_step_ids : [tab.step_id ?? tab.id];
      return stepIds.some(id => !workflowUI.task_presentation?.hidden_steps?.includes(id));
    }).length;
    return count > 0 ? count : undefined;
  }, [workflowSession?.slots, workflowSession?.steps, workflowSession?.status, workflowSession?.projection, workflowUI]);
  const hasWorkflowSession = workflowSession !== null;
  const workflowDefinitionChanged = useWorkflowStore((s) =>
    sessionId
      ? s.sessionByConversation[sessionId]?.runtime_error_code ===
        "WORKFLOW_DEFINITION_CHANGED"
      : false,
  );
  const chatEnabled = canChat && !loadError && !libraryUnavailable && !workflowDefinitionChanged && !isRestoringConversation && !savingForkThinkingDepthFor.includes(sessionId);

  const changeWorkflowKnowledgeSelection = (nextConfig: ChatConfig) => {
    setChatConfig(nextConfig);
    if (!sessionId || sessionId.startsWith("temp_")) return;
    const session = useWorkflowStore.getState().sessionByConversation[sessionId];
    if (session?.session_id && (session.status === "active" || session.status === "waiting")) {
      void useWorkflowStore.getState().syncSessionSearchConfig(
        sessionId, session.session_id, buildWorkflowSearchConfig(nextConfig),
      );
    }
  };

  const tasks = useTaskCenterStore((s) =>
    sessionId ? s.tasksByConversation[sessionId] ?? EMPTY_TASKS : EMPTY_TASKS,
  );
  const taskSnapshotReady = useTaskCenterStore((s) => Boolean(sessionId && s.tasksByConversation[sessionId] !== undefined));
  const workflowMetadataReady = useWorkflowStore((s) => Boolean(sessionId &&
    s.sessionByConversation[sessionId] !== undefined && s.dismissedSessionsByConversation[sessionId] !== undefined));
  const hasDismissedWorkflow = useWorkflowStore((s) =>
    Boolean(sessionId && s.dismissedSessionsByConversation[sessionId]?.length),
  );
  // Dismissing a workflow hides its panel, but does not make its internal files
  // suitable for the ordinary conversation file list.
  const hasConversationWorkflow = hasWorkflowSession || hasDismissedWorkflow ||
    tasks.some((task) => task.agent_type === "workflow_step");
  const { runTasks, runSteps } = useTaskRunScope(sessionId, tasks, workflowSession, workflowSession?.steps);
  const taskDisplayCount = useMemo(
    () => taskCenterDisplayCount(developerModeActive ? tasks : runTasks, runSteps, developerModeActive, workflowMilestoneCount, workflowUI?.task_presentation?.hidden_steps),
    [developerModeActive, tasks, runTasks, runSteps, workflowMilestoneCount, workflowUI?.task_presentation?.hidden_steps],
  );
  const hasActiveSideChat = Boolean(sessionId && sideChats[sessionId]);
  const overviewIsTask = isTaskConversation || hasConversationWorkflow;
  const showingSideChat = !workflowPanelExpanded &&
    !isTaskPanelCollapsed && panelView === "sidechat" && hasActiveSideChat;
  const workbenchHidden = railHidden && !floatingTranscript;
  const tasksSelected = workflowPanelExpanded && expandedRailTab === "tasks";
  const chatPaneHidden = workbenchHidden || tasksSelected;
  const showingTasks = !workflowPanelExpanded && !isTaskPanelCollapsed && panelView === "overview" && overviewIsTask;
  const showingArtifacts = !workflowPanelExpanded && !isTaskPanelCollapsed &&
    panelView === "overview" && !overviewIsTask && workflowMetadataReady && taskSnapshotReady;
  const showOrdinaryRightBox = !workflowPanelExpanded && !isTaskPanelCollapsed;

  const openTaskPanel = useCallback(() => {
    setPanelView("overview");
    setPanelWidth(0);
    setIsArtifactPanelRequested(false);
    setIsTaskPanelCollapsed(false);
    if (workflowPanelExpanded) {
      setTaskTabVisited(true);
      setExpandedRailTab("tasks");
    }
  }, [workflowPanelExpanded]);

  useEffect(() => {
    setIsTaskPanelCollapsed(true);
    setPanelView("overview");
    // The chat container publishes intent (or null) from the current history.
    // Resetting it here would overwrite the child's earlier passive effect.
    setIsArtifactPanelRequested(false);
    setPanelWidth(0);
  }, [sessionId]);

  useEffect(() => {
    if (!hasConversationWorkflow || !isArtifactPanelRequested) return;
    setIsArtifactPanelRequested(false);
    setPanelWidth(0);
    message.info(t("chat.artifactPanelWorkflowHint"));
  }, [hasConversationWorkflow, isArtifactPanelRequested, t]);

  useEffect(() => {
    const handleOpenArtifactPanel = (event: Event) => {
      const detail = (event as CustomEvent<ChatOpenArtifactPanelDetail>).detail;
      if (!hasContextPanel || !detail?.conversationId || detail.conversationId !== sessionId) return;
      if (hasConversationWorkflow || workflowPanelExpanded) {
        message.info(t("chat.artifactPanelWorkflowHint"));
        return;
      }
      setIsTaskPanelCollapsed(false);
      setPanelView("overview");
      setIsArtifactPanelRequested(true);
    };
    window.addEventListener(CHAT_OPEN_ARTIFACT_PANEL_EVENT, handleOpenArtifactPanel);
    return () => window.removeEventListener(CHAT_OPEN_ARTIFACT_PANEL_EVENT, handleOpenArtifactPanel);
  }, [hasContextPanel, hasConversationWorkflow, sessionId, t, workflowPanelExpanded]);

  const refreshConversationExecution = useTaskCenterStore(
    (s) => s.refreshConversationExecution,
  );
  const subscribeConvEvents = useTaskCenterStore((s) => s.subscribeConvEvents);
  const unsubscribeConvEvents = useTaskCenterStore((s) => s.unsubscribeConvEvents);
  const executionConversationId = routeConversationId || sessionId;

  useEffect(() => {
    if (!executionConversationId) return;
    useTaskCenterStore.getState().setViewMode(developerModeActive ? "developer" : "ordinary");
    // Start execution/session loading alongside history on the initial visit too.
    subscribeConvEvents(executionConversationId);
    void refreshConversationExecution(executionConversationId);
    return () => {
      unsubscribeConvEvents(executionConversationId);
    };
  }, [executionConversationId, developerModeActive, refreshConversationExecution, subscribeConvEvents, unsubscribeConvEvents]);

  // A workflow may reveal the overview once. User collapse wins over later updates.
  const revealedWorkflowsRef = useRef(new Set<string>());
  useEffect(() => {
    if (!sessionId || !hasWorkflowSession || revealedWorkflowsRef.current.has(sessionId)) return;
    revealedWorkflowsRef.current.add(sessionId);
    if (!hasActiveSideChat) {
      setPanelView("overview");
      setIsTaskPanelCollapsed(false);
    }
  }, [sessionId, hasWorkflowSession, hasActiveSideChat]);

  const [isDragging, setIsDragging] = useState(false);
  const dragCounterRef = useRef(0);

  useEffect(() => {
    // A routed chat owns its scope. Ignore delayed welcome-screen defaults.
    if (routeConversationId) return;
    setChatConfigFn(initchatConfig);
    setChatConfig(initchatConfig);
  }, [initchatConfig]);

  useEffect(() => {
    if (pendingMessage && chatEnabled) {
      pendingInitialModelSelectionRef.current =
        pendingMessage.initial_model_selection ?? null;
      const timer = setTimeout(() => {
        chatRef.current?.sendMessage(pendingMessage);
        clearPendingMessage();
      }, 100);

      return () => clearTimeout(timer);
    }
    return undefined;
  }, [pendingMessage, chatEnabled, clearPendingMessage]);

  async function onOpenSSE(
    input: Query[],
    action: ChatConversationsRequestActionEnum,
    callbacks: Record<string, (e: CustomEvent) => void>,
    extras?: Record<string, unknown>,
  ) {
    const requestConversationId = activeConversationId || pendingClientConversationIdRef.current || uuidv4();
    const creationProfile = activeConversationId ? undefined : launchAgentProfile;
    const pendingGroupId = !activeConversationId && !creationProfile
      ? sessionStorage.getItem(CHAT_PENDING_CONVERSATION_GROUP_KEY)?.trim() || ""
      : "";
    if (!activeConversationId) {
      pendingClientConversationIdRef.current = requestConversationId;
      const prepareClientConversationId =
        extras?.__prepareClientConversationId;
      if (typeof prepareClientConversationId === "function") {
        prepareClientConversationId(requestConversationId);
      }
    }
    const initialModelSelection = !activeConversationId
      ? pendingInitialModelSelectionRef.current ??
        toChatModelSelectionRequest(
          useModelSelectionStore.getState().selections[
            NEW_CHAT_MODEL_SELECTION_KEY
          ],
        )
      : undefined;
    pendingInitialModelSelectionRef.current = null;
    // Save pending slot edits before Chat resolves the workflow checkpoint.
    const activeWorkflowSession = useWorkflowStore.getState().sessionByConversation[sessionId];
    const draftSessionId = activeWorkflowSession?.session_id ?? sessionId;
    await draftStore.flushAllDrafts(draftSessionId);
    if (activeWorkflowSession && !extras?.workflow_control
      && !await flushWorkflowEdits(draftSessionId)) {
      const error = t("chat.writerMarkdown.saveFailed");
      message.error(error);
      throw new Error(error);
    }

    const hasUploadedFiles = input?.some(
      (q: Query) => q.input_type === "image" || q.input_type === "file",
    );
    const hasWorkflowMention = Array.isArray(extras?.mentions) &&
      extras.mentions.some(
        (mention) => (mention as { type?: unknown })?.type === "workflow",
      );
    const configSnapshot = extras?.chat_config_snapshot as ChatConfig | undefined;
    const effectiveChatConfig = configSnapshot ?? chatConfig;
    if (configSnapshot) {
      // Keep the newly mounted chat composer aligned with the exact selection
      // used for this message; later workflow-session syncs must not overwrite
      // the persisted request scope with an empty transition-state value.
      setChatConfig(configSnapshot);
      setChatConfigFn(configSnapshot);
    }
    const datasetList =
      (hasUploadedFiles && !hasWorkflowMention) ||
      !effectiveChatConfig?.knowledgeBaseId?.length
        ? []
        : effectiveChatConfig.knowledgeBaseId.map((k) => ({ id: k }));

    // Attach active workflow session context so Go/Python can inject advance_step
    // instead of cold-start trigger tools on follow-up messages.
    const activeSession = useWorkflowStore.getState().sessionByConversation[sessionId];
    const workflowContext =
      activeSession?.status === "active" ||
      activeSession?.status === "waiting" ||
      activeSession?.status === "failed" ||
      activeSession?.status === "completed"
        ? {
            session_id: activeSession.session_id,
            workflow_id: activeSession.workflow_id,
            current_step: activeSession.current_step_id,
          }
        : undefined;

    // Attach focused_tab and focused_sort_order so the AI knows what the user is looking at.
    const { focusedTabByConversation, focusedSortOrderByConversation } =
      useWorkflowStore.getState();
    const focusedTab = focusedTabByConversation[sessionId];
    const focusedSortOrder = focusedSortOrderByConversation[sessionId];
    const workflowUIState =
      focusedTab || focusedSortOrder !== undefined
        ? {
            focused_tab: focusedTab,
            focused_sort_order: focusedSortOrder,
          }
        : undefined;

    // Collect pending artifact references from the chat input store.
    const { getArtifactRefs, clearArtifactRefs } = useChatInputStore.getState();
    const artifactRefs = getArtifactRefs(sessionId);
    // Clear after reading so they are not repeated in the next message.
    if (artifactRefs.length > 0) {
      clearArtifactRefs(sessionId);
    }

    return createChatStream(
      CHAT_STREAM_URL,
      {
        action,
        conversation_id: requestConversationId,
        ...(creationProfile ? { agent_profile: creationProfile } : {}),
        conversation: {
          search_config: {
            dataset_list: datasetList,
            database_ids: [effectiveChatConfig?.databaseBaseId]?.filter((id) => !!id),
            creators: effectiveChatConfig?.creators,
            tags: effectiveChatConfig?.tags,
          },
        },
        ...(pendingGroupId && !extras?.workspace_id ? { group_id: pendingGroupId } : {}),
        models: [t("chat.lazyMindModel")],
        thinking_depth:
          extras?.thinking_depth ?? forkThinkingDepth ?? useChatThinkStore.getState().thinkingDepth,
        // enable_thinking: think ? true : false,
        stream: true,
        input,
        ...(conversationRelation?.relationType === "fork" ? {} : { mode: "auto" }),
        create_time: new Date().toISOString(),
        environment_context: buildEnvironmentContext(
          i18n.resolvedLanguage || i18n.language,
        ),
        ...(workflowContext ? { workflow_context: workflowContext } : {}),
        ...(extras?.display_query ? { display_query: extras.display_query } : {}),
        ...(extras?.workflow_control ? { workflow_control: extras.workflow_control } : {}),
        ...(workflowUIState ? { workflow_ui_state: workflowUIState } : {}),
        ...(artifactRefs.length > 0 ? { artifact_refs: artifactRefs } : {}),
        ...(extras?.run_in_background ? { run_in_background: true } : {}),
        ...(typeof extras?.workspace_id === "string" ? {
          workspace_id: extras.workspace_id,
          project_name: extras.project_name,
          workspace_permission_mode: extras.workspace_permission_mode,
        } : {}),
        ...(initialModelSelection
          ? { initial_model_selection: initialModelSelection }
          : {}),
        ...(Array.isArray(extras?.mentions) && extras.mentions.length > 0
          ? { mentions: extras.mentions }
          : {}),
        ...(Array.isArray(extras?.cite_history_ids) && extras.cite_history_ids.length > 0
          ? { cite_history_ids: extras.cite_history_ids }
          : {}),
        ...(extras?.ask_answers_structured
          ? { ask_answers_structured: extras.ask_answers_structured }
          : {}),
        ...(typeof extras?.mail_draft_confirm_id === "string" && extras.mail_draft_confirm_id
          ? { mail_draft_confirm_id: extras.mail_draft_confirm_id }
          : {}),
        ...(typeof extras?.mail_draft_confirm_revision === "number" &&
        Number.isFinite(extras.mail_draft_confirm_revision) &&
        extras.mail_draft_confirm_revision > 0
          ? { mail_draft_confirm_revision: extras.mail_draft_confirm_revision }
          : {}),
        ...(extras?.mail_draft_patch &&
        typeof extras.mail_draft_patch === "object" &&
        !Array.isArray(extras.mail_draft_patch)
          ? { mail_draft_patch: extras.mail_draft_patch }
          : {}),
        ...(typeof extras?.mail_mailbox_confirm === "string" && extras.mail_mailbox_confirm
          ? { mail_mailbox_confirm: extras.mail_mailbox_confirm }
          : {}),
        ...(typeof extras?.mail_mailbox_confirm_draft_id === "string" &&
        extras.mail_mailbox_confirm_draft_id
          ? { mail_mailbox_confirm_draft_id: extras.mail_mailbox_confirm_draft_id }
          : {}),
        // If the user changed workflow settings before a conversation was created,
        // carry them in the first request so Go can persist them on ensureConversation.
        // Only send the three known fields to avoid polluting the payload with API response leftovers.
        ...(() => {
          const pending = pendingConversationSettingsRef.current;
          if (!activeConversationId && !creationProfile && pending) {
            const clean: Record<string, unknown> = {};
            if (pending.enable_workflow != null) clean.enable_workflow = pending.enable_workflow;
            if (pending.enable_subagent != null) clean.enable_subagent = pending.enable_subagent;
            if (pending.workflow_mode != null) clean.workflow_mode = pending.workflow_mode;
            if (pending.chat_executor != null) clean.chat_executor = pending.chat_executor;
            return { initial_conversation_settings: clean };
          }
          return {};
        })(),
      },
      callbacks,
    );
  }

  function onOpenResumeSSE(
    conversationId: string,
    callbacks: Record<string, (e: CustomEvent) => void>,
    cursor?: { historyId?: string; afterSequence?: number },
  ) {
    return createChatStream(
      CHAT_RESUME_STREAM_URL,
      {
        conversation_id: conversationId,
        history_id: cursor?.historyId,
        after_sequence: cursor?.afterSequence || undefined,
      },
      callbacks,
    );
  }

  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;

  const saveForkThinkingDepth = useCallback(async (depth: ThinkingDepth) => {
    if (!sessionId || forkThinkingDepthSavesRef.current.has(sessionId) || depth === forkThinkingDepth) return;
    forkThinkingDepthSavesRef.current.add(sessionId);
    setSavingForkThinkingDepthFor([...forkThinkingDepthSavesRef.current]);
    try {
      await ConversationSettingsApi().patchConversationSettings(
        sessionId, { thinking_depth: depth }, { silentError: true },
      );
      if (sessionIdRef.current === sessionId) setForkThinkingDepth(depth);
    } catch {
      if (sessionIdRef.current === sessionId) message.error(t("settingsPage.saveFailed"));
    } finally {
      forkThinkingDepthSavesRef.current.delete(sessionId);
      setSavingForkThinkingDepthFor([...forkThinkingDepthSavesRef.current]);
    }
  }, [forkThinkingDepth, sessionId, t]);

  const setConversationId = useCallback((id: string) => {
    if (id === sessionIdRef.current) return;
    pendingClientConversationIdRef.current = "";
    sessionIdRef.current = id;
    setSessionId(id);
    sessionStorage.removeItem(CHAT_PENDING_CONVERSATION_GROUP_KEY);
    window.dispatchEvent(
      new CustomEvent(CHAT_SELECT_CONVERSATION_EVENT, {
        detail: { conversationId: id, source: "chat" },
      }),
    );
  }, []);

  const handleOpenSideChat = useCallback((source: SideChatSource = {}) => {
    if (!sessionIdRef.current) return;
    sideChatReturnFocusRef.current =
      document.activeElement instanceof HTMLElement &&
      document.activeElement !== document.body
        ? document.activeElement
        : null;
    setIsArtifactPanelRequested(false);
    setWorkflowPanelExpanded(false);
    setIsTaskPanelCollapsed(false);
    setPanelView("sidechat");
    setSideChats((current) => ({ ...current, [sessionIdRef.current]: source }));
  }, []);

  const handleSideChatRetained = useCallback(
    (_conversation: SideChatConversation) => {
      window.dispatchEvent(new Event(CHAT_CONVERSATION_LIST_REFRESH_EVENT));
    },
    [],
  );

  const handleConversationIdChange = useCallback(
    (id: string) => {
      const pendingId = pendingClientConversationIdRef.current;
      if (pendingId && id !== pendingId) {
        return;
      }
      if (pendingId && !sessionIdRef.current && launchAgentProfile) {
        setConversationProfile({ id, profile: launchAgentProfile });
      }
      setConversationId(id);
    },
    [launchAgentProfile, setConversationId],
  );

  const loadConversation = useCallback(async (conversationId: string) => {
    const requestId = ++loadConversationRequestRef.current;
    setIsRestoringConversation(true);
    setChatConfig({ knowledgeBaseId: [] });
    setLoadError(false);
    setWindowLoading(false);
    setHistoryWindow(EMPTY_HISTORY_WINDOW);
    setForkSupported(false);
    setConversationRelation(null);
    const owner = AgentAppsAuth.getUserInfo()?.userId;
    windowRequestRef.current?.abort();
    windowRequestRef.current = null;
    try {
      const [detailRes, historyRes, isGenerating] = await Promise.all([
        ChatServiceApi().conversationServiceGetConversationDetail({ conversation: conversationId }),
        loadConversationHistory(conversationId, anchorHistoryId),
        ChatServiceApi().conversationServiceGetChatStatus({ conversationId })
          .then(status => !!status.data?.is_generating, () => false),
      ]);
      if (requestId !== loadConversationRequestRef.current || owner !== AgentAppsAuth.getUserInfo()?.userId) return;
      const conversation = detailRes.data.conversation;
      setConversationProfile({ id: conversationId, profile: readConversationAgentProfile(conversation) });
      const isAcademicTask = Boolean((conversation as { academic_task?: boolean })?.academic_task);
      const relation = getConversationRelation(conversation);
      const depth = resolveConversationThinkingDepth(conversation);
      setForkThinkingDepth(relation?.relationType === "fork" ? depth : undefined);
      if (relation?.relationType !== "fork") useChatThinkStore.getState().setThinkingDepth(depth);
      forkMetadataId.current = conversationId;
      setForkSupported(Boolean((conversation as { fork_capability?: ConversationForkCapability })?.fork_capability?.supported));
      setHistoryWindow({
        older: historyRes.data.older_page_token || "",
        newer: historyRes.data.newer_page_token || "",
        next: historyRes.data.next_page_token || "",
      });
      // Match the server's legacy dataset_ids precedence. An existing chat
      // without a selection must never inherit the user's pinned defaults.
      const legacyIds = (conversation?.search_config as { dataset_ids?: string[] } | undefined)?.dataset_ids;
      const tempData = {
        knowledgeBaseId: Array.isArray(legacyIds) && legacyIds.length
          ? legacyIds.filter(Boolean)
          : conversation?.search_config?.dataset_list
              ?.map((dataset: any) => dataset.id)
              .filter((id: string) => !!id) ?? [],
        creators: conversation?.search_config?.creators,
        tags: conversation?.search_config?.tags,
        databaseBaseId: conversation?.search_config?.database_ids?.[0],
      };
      setBlockedLibraryChat((conversation as { library_scope_unavailable?: boolean })?.library_scope_unavailable ? conversationId : "");
      setChatConfig(tempData);
      setChatConfigFn(tempData);
      setKnowledgeRefreshKey((key) => key + 1);
      setConversationSettings(parseConversationRuntimeSettings(conversation));
      setIsTaskConversation(Boolean((conversation as { is_task_conv?: boolean })?.is_task_conv));
      setAcademicConversation(isAcademicTask ? conversationId : "");
      setWaitingForAcademicLaunch(isAcademicTask && !historyRes.data.history?.length);
      setPreviewConversation({ id: conversationId, title: conversation?.display_name });
      revealChatConversation(conversation);
      setConversationRelation(getConversationRelation(conversation));
      setConversationId(conversationId);

      const list = buildChatMessageListFromHistory(historyRes.data.history, {
        fallbackCreateTime: "xxx-xxx-xxx",
        isGenerating,
      });
      if (anchorHistoryId) {
        chatRef.current?.replaceMessageList(conversationId, list, true);
      } else {
        chatRef.current?.replaceMessageList(conversationId, list);
      }
      if (isGenerating && !anchorHistoryId) {
        chatRef.current?.openResumeSSE?.(conversationId);
      }
    } catch {
      if (requestId === loadConversationRequestRef.current) {
        setLoadError(true);
        message.error(localizeErrorCode("2000509"));
      }
    } finally {
      if (requestId === loadConversationRequestRef.current) {
        setIsRestoringConversation(false);
      }
    }
  }, [setConversationId, setChatConfigFn, setIsChatContent, anchorHistoryId]);

  // Paper tasks are queued before navigation; attach to their Chat once it starts.
  useEffect(() => {
    if (!waitingForAcademicLaunch || !routeConversationId || anchorHistoryId) return;
    const timer = window.setInterval(() => void loadConversation(routeConversationId), 3000);
    return () => window.clearInterval(timer);
  }, [waitingForAcademicLaunch, routeConversationId, anchorHistoryId, loadConversation]);

  // Route changes own conversation loading, including browser reload/back/forward.
  useEffect(() => {
    const conversationId = routeConversationId || "";
    if (!conversationId) {
      // The layout also mounts before the first conversation receives a real ID.
      // Nothing needs clearing until a routed/active conversation actually exists.
      if (!sessionIdRef.current) {
        setIsRestoringConversation(false);
        return;
      }
      loadConversationRequestRef.current += 1;
      chatRef.current?.disconnectConversationStream?.(sessionIdRef.current);
      sessionIdRef.current = "";
      setSessionId("");
      setConversationProfile(undefined);
      setIsRestoringConversation(false);
      setConversationSettings(undefined);
      setConversationRelation(null);
      setForkThinkingDepth(undefined);
      setHistoryWindow(EMPTY_HISTORY_WINDOW);
      setChatConfig({});
      setChatConfigFn({});
      chatRef.current?.createNewChat();
      return;
    }
    if (conversationId === sessionIdRef.current && !anchorHistoryId) {
      return;
    }
    if (sessionIdRef.current) {
      chatRef.current?.disconnectConversationStream?.(sessionIdRef.current);
      setConversationId(conversationId);
      chatRef.current?.replaceMessageList(conversationId, []);
    }
    setIsChatContent(true);
    void loadConversation(conversationId);
    return () => {
      loadConversationRequestRef.current += 1;
      windowRequestRef.current?.abort();
      windowRequestRef.current = null;
    };
  }, [loadConversation, routeConversationId, setChatConfigFn, setConversationId, setIsChatContent]);

  useEffect(() => {
    if (!anchorHistoryId || isRestoringConversation) return;
    let timer: ReturnType<typeof setTimeout>;
    const frame = requestAnimationFrame(() => {
      const target = Array.from(document.querySelectorAll<HTMLElement>('[data-chat-role="assistant"]')).find((node) => node.dataset.chatHistoryId === anchorHistoryId);
      if (!target) return;
      target.scrollIntoView({ block: "center" });
      target.classList.add("chat-fork-source-highlight");
      timer = setTimeout(() => target.classList.remove("chat-fork-source-highlight"), 1800);
    });
    return () => { cancelAnimationFrame(frame); clearTimeout(timer); };
  }, [anchorHistoryId, isRestoringConversation]);

  async function loadWindowPage(direction: "older" | "newer") {
    const usesOffset = !anchorHistoryId;
    const token = usesOffset ? historyWindow.next : historyWindow[direction];
    if (windowRequestRef.current || !token || !sessionId || sessionId !== activeConversationId) return;
    const request = new AbortController();
    windowRequestRef.current = request;
    const id = sessionId;
    const owner = AgentAppsAuth.getUserInfo()?.userId;
    setWindowLoading(true);
    try {
      const response = await ChatServiceApi().conversationServiceGetConversationHistory(
        usesOffset ? { name: id, pageToken: token } : { name: id, anchorPageToken: token },
        { signal: request.signal },
      );
      if (request.signal.aborted || owner !== AgentAppsAuth.getUserInfo()?.userId) return;
      const next = usesOffset ? response.data.next_page_token
        : direction === "older" ? response.data.older_page_token : response.data.newer_page_token;
      setHistoryWindow((current) => ({ ...current, [usesOffset ? "next" : direction]: next && next !== token ? next : "" }));
      chatRef.current?.mergeHistoryPage(id, response.data.history || []);
    } catch {
      if (!request.signal.aborted && owner === AgentAppsAuth.getUserInfo()?.userId) message.error(t("chat.fork.historyLoadFailed"));
    } finally {
      if (windowRequestRef.current === request) {
        windowRequestRef.current = null;
        setWindowLoading(false);
      }
    }
  }

  function parseErrorData(data: string) {
    const dataObject = UIUtils.jsonParser(data) || {};
    return localizeErrorCode(
      `${dataObject.error_code || dataObject.code || ""}`,
      localizeErrorCode("2000509"),
    );
  }

  const isFileTypeSupported = (file: File): boolean => {
    const ext = file.name.substring(file.name.lastIndexOf(".")).toLowerCase();
    return allowedUploadTypes.includes(ext);
  };

  const handleDragEnter = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    if (!canChat) {
      return;
    }
    // Ignore internal DOM drag-and-drop (e.g. workflow panel card sorting).
    if (!Array.from(e.dataTransfer.types).includes('Files')) {
      return;
    }
    dragCounterRef.current++;
    if (e.dataTransfer.items && e.dataTransfer.items.length > 0) {
      setIsDragging(true);
    }
  };

  const handleDragLeave = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    dragCounterRef.current--;
    if (dragCounterRef.current === 0) {
      setIsDragging(false);
    }
  };

  const handleDragOver = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
  };

  const handleDrop = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    setIsDragging(false);
    dragCounterRef.current = 0;

    if (!canChat) {
      if (chatDisabledReason) {
        message.warning(chatDisabledReason);
      }
      return;
    }

    const files = Array.from(e.dataTransfer.files);

    if (files.length === 0) {
      return;
    }

    const unsupportedFiles = files.filter((file) => !isFileTypeSupported(file));

    if (unsupportedFiles.length > 0) {
      message.error(t("chat.unsupportedFileTypeDrag"));
      return;
    }

    (chatRef.current as any)?.uploadFiles?.(files);
  };

  const openWorkflowRail = (tab: ExpandedRailTab) => {
    if (tab === "tasks") openTaskPanel();
    else setExpandedRailTab("chat");
    setRailCollapsed(false);
    requestAnimationFrame(() => railTabsRef.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus({ preventScroll: true }));
  };

  const olderHistoryToken = anchorHistoryId ? historyWindow.older : historyWindow.next;
  const newerHistoryToken = anchorHistoryId ? historyWindow.newer : "";
  const sidebarPreview = artifactPreview.target?.workflow ? null : artifactPreview.target;
  const sidebarPreviewProfile = sidebarPreview && messageDeliveries?.some(
    ({ target }) => target.key === sidebarPreview.key && target.mimeType === "text/html" &&
      target.content === sidebarPreview.content,
  ) ? activeAgentProfile : undefined;
  const isTaskPanelRestoreVisible =
    hasContextPanel && Boolean(sessionId) && !workflowPanelExpanded && isTaskPanelCollapsed && !sidebarPreview;
  const isRetainedSidechat =
    conversationRelation?.relationType === CONVERSATION_RELATION_SIDECHAT;
  const canOpenSideChat =
    canChat &&
    !isTopicExplainer &&
    Boolean(sessionId) &&
    !isRestoringConversation &&
    canStartSidechat(conversationRelation);

  const taskCenter = <TaskCenter sessionId={sessionId} showHeader={false} hideFinalArtifacts
    developerMode={developerModeActive} workflowSteps={workflowSession?.steps} plannedCount={workflowMilestoneCount} />;
  const railTabs = (
    <div ref={railTabsRef} className={floatingTranscript ? "workflow-transcript-tabs" : "expanded-rail-tabs"} role="tablist" aria-label={t("chat.workflowRailConversation")}>
      <button type="button" data-drag-handle role="tab" aria-selected={expandedRailTab === "chat"} aria-controls="workflow-chat-content"
        className={expandedRailTab === "chat" ? "active" : ""} onClick={() => setExpandedRailTab("chat")}>
        {railDisplay?.status === "running" ? <LoadingOutlined aria-label={railStatus} /> : <MessageOutlined aria-hidden />}
        <span>{t("chat.workflowRailConversation")}</span>
        {railDisplay?.status === "waiting_input" && <span className="expanded-rail-tabs__count">{t("chat.workflowReplyNeeded")}</span>}
      </button>
      <button type="button" data-drag-handle role="tab" aria-selected={expandedRailTab === "tasks"} aria-controls="workflow-task-content"
        className={expandedRailTab === "tasks" ? "active" : ""} onClick={openTaskPanel}>
        <UnorderedListOutlined aria-hidden />
        <span>{t("taskCenter.panelTitle")}</span>
        {taskDisplayCount > 0 && <span className="expanded-rail-tabs__count">{taskDisplayCount}</span>}
      </button>
    </div>
  );

  return (
    <AcademicSummaryContext.Provider value={academicSummary}>
    <ArtifactPreviewContext.Provider value={artifactPreview}>
    <div
      className={`detail-container${workflowPanelExpanded ? " detail-container--workflow-expanded" : ""}${workflowPanelExpanded && railCollapsed ? " detail-container--rail-collapsed" : ""}`}
      onDragEnter={handleDragEnter}
      style={{ "--context-panel-width": hasContextPanel && panelWidth ? `${panelWidth}px` : undefined } as CSSProperties}
      onDragLeave={handleDragLeave}
      onDragOver={handleDragOver}
      onDrop={handleDrop}
    >
      {}
      {isDragging && (
        <div className="drag-overlay">
          <div className="drag-overlay-content">
            <div className="drag-icon">📁</div>
            <div className="drag-text">{t("chat.dragToUpload")}</div>
            <div className="drag-hint">{t("chat.dragSupportedFormats")}</div>
          </div>
        </div>
      )}
      {workflowPanelExpanded && !railCollapsed && (
        <button type="button" className="workflow-rail-toggle" aria-expanded
          aria-controls="workflow-chat-content workflow-task-content" aria-label={t("chat.workflowRailHide")}
          title={t("chat.workflowRailHide")} onClick={() => setRailCollapsed(true)}>
          <RightOutlined />
        </button>
      )}
      {workflowPanelExpanded && !railCollapsed && railTabs}
      <WorkflowShortcuts visible={railHidden} chatExpanded={floatingTranscript} dockRef={shortcutsRef} selected={expandedRailTab} display={railDisplay} count={taskDisplayCount}
        previewTitle={(previewConversation?.id === sessionId && previewConversation.title) || workflowUI?.name}
        getPreviewText={() => chatRef.current?.getLatestMessageText?.()}
        chatPane="workflow-conversation-pane" taskPane="workflow-task-content" chatLabel={t("chat.expandWorkflowTranscript")}
        dragControls={transcriptDrag} onOpen={tab => {
          if (tab === "chat") {
            setExpandedRailTab("chat");
            setTranscriptOpen(true);
          } else openWorkflowRail("tasks");
        }} />
      <div ref={transcriptPaneRef} {...(floatingTranscript ? transcriptDrag : {})} aria-hidden={workbenchHidden || undefined}
        role={floatingTranscript ? "dialog" : undefined} aria-label={floatingTranscript ? t("chat.workflowTranscript") : undefined}
        tabIndex={floatingTranscript ? -1 : undefined}
        onKeyDown={event => {
          if (floatingTranscript && event.key === "Escape" && !event.defaultPrevented && !event.nativeEvent.isComposing) {
            event.stopPropagation();
            setTranscriptOpen(false);
          }
        }} id="workflow-conversation-pane" className={`chat-conversation-pane${railHidden ? " chat-conversation-pane--floating" : ""}${floatingTranscript ? " chat-conversation-pane--transcript-open" : ""}${workbenchHidden ? " chat-conversation-pane--hidden" : ""}${isTaskPanelRestoreVisible ? " chat-conversation-pane--task-restore-visible" : ""}`}>
        {railHidden && <div className="workflow-transcript-toolbar" data-drag-handle role="group" aria-label={t("chat.workflowRailConversation")}>
          <button type="button" data-drag-handle aria-label={t("chat.workflowRailShow")} title={t("chat.workflowRailShow")} onClick={() => openWorkflowRail("chat")}>
            <span>{(previewConversation?.id === sessionId && previewConversation.title) || t("chat.workflowTranscript")}</span>{railDisplay && <small>{railStatus}</small>}
          </button>
          {floatingTranscript && railTabs}
          <button type="button" data-drag-handle aria-expanded aria-label={t("chat.minimizeWorkflowTranscript")} title={t("chat.minimizeWorkflowTranscript")}
            onClick={() => setTranscriptOpen(false)}><MinusOutlined /></button>
        </div>}
        {workflowPanelExpanded && <div id="workflow-task-content" hidden={!tasksSelected} className="workflow-task-content">
          {taskTabVisited && taskCenter}
        </div>}
        <div id="workflow-chat-content" hidden={tasksSelected} className="workflow-chat-content">
        {isTopicExplainer && (
          <header className="topic-explainer-conversation-header">
            {t("chat.topicExplainer.title")}
          </header>
        )}
        <ForkStatus fork={fork} source={sessionId} />
        <ConversationRelationBanner relation={conversationRelation} />
        <AcademicChatBanner />
        {loadError && <Alert type="error" message={t("chat.fork.historyLoadFailed")} action={<Button onClick={() => loadConversation(routeConversationId || sessionId)}>{t("chat.fork.retryRead")}</Button>} />}
        {!isRestoringConversation && (olderHistoryToken || newerHistoryToken) && <Space style={{ marginBottom: 12 }}>
          {olderHistoryToken && <Button loading={windowLoading} onClick={() => loadWindowPage("older")}>{t("chat.fork.older")}</Button>}
          {newerHistoryToken && <Button loading={windowLoading} onClick={() => loadWindowPage("newer")}>{t("chat.fork.newer")}</Button>}
        </Space>}
        <TopicExplainerPreviewContext.Provider value={activeAgentProfile}>
          <ChatContainerComponent
            ref={chatRef}
            messageFooter={academicSummary && <AcademicChatBanner placement="footer" />}
            canChat={chatEnabled && !(anchorHistoryId && historyWindow.newer)}
            onFork={forkSupported ? fork.begin : undefined}
            forkPending={fork.pending}
            thinkingDepth={forkThinkingDepth}
            onThinkingDepthChange={forkThinkingDepth ? saveForkThinkingDepth : undefined}
            initialCard={isRestoringConversation ? null : <InitialCard />}
            sessionId={sessionId}
            launchAgentProfile={activeConversationId ? undefined : launchAgentProfile}
            onOpenSSE={onOpenSSE}
            onOpenResumeSSE={onOpenResumeSSE}
            onConversationIdChange={handleConversationIdChange}
            parseErrorData={parseErrorData}
            showHistoryButton={false}
            runInBackground={isTaskConversation}
            allowMentions={!isTopicExplainer}
            allowLocalWorkspace={!isTopicExplainer}
            showConversationConfig={!isRetainedSidechat && !isTopicExplainer}
            showSkillDeposit={!isRetainedSidechat && !isTopicExplainer}
            allowKnowledgeBaseSelection={!isRetainedSidechat}
            onOpenSideChat={canOpenSideChat ? handleOpenSideChat : undefined}
            onIntentChange={setConversationIntent}
            onMessageListChange={handleDeliveryMessages}
            setIsChatContent={setIsChatContent}
            chatConfig={chatConfig}
            setChatConfig={changeWorkflowKnowledgeSelection}
            setChatConfigFn={setChatConfigFn}
            onConversationSettingsChange={(settings) => {
              if (!sessionId) {
                pendingConversationSettingsRef.current = settings;
              } else {
                setConversationSettings(settings);
              }
            }}
            initialConversationSettings={conversationSettings}
            paneHidden={chatPaneHidden}
            hasWorkflowSession={hasWorkflowSession}
            lockedWorkflowMode={workflowSession?.workflow_mode}
            knowledgeRefreshKey={knowledgeRefreshKey}
            embeddingReady={embeddingReady}
            vlmReady={vlmReady}
            multimodalEmbeddingReady={multimodalEmbeddingReady}
            rerankReady={rerankReady}
            disabledReason={
              libraryUnavailable ? t("chat.libraryUnavailable", "此对话使用的资料库已删除或无法访问") :
              workflowDefinitionChanged
                ? t("chat.workflowDefinitionChanged")
                : autoRunning
                  ? t("chat.autoAdvanceRunning")
                  : chatDisabledReason
            }
            disabledDescription={
              libraryUnavailable ? t("chat.libraryHistoryProtected", "历史已保留。新对话不带入旧资料。") :
              autoRunning || workflowDefinitionChanged
                ? undefined
                : chatDisabledDescription
            }
            disabledAction={
              libraryUnavailable ? <Space>
                <Button size="small" disabled={isRestoringConversation} onClick={() => loadConversation(activeConversationId)}>
                  {t("chat.recheckLibrary", "重新检查")}
                </Button>
                <Button size="small" type="primary" onClick={() => {
                  // Reset via the existing new-chat path. An explicit [] only
                  // suppresses pinned defaults for this one fresh composer.
                  setIsChatContent(false);
                  setChatConfigFn({ knowledgeBaseId: [] });
                }}>{t("chat.startWithoutLibrary", "新建空白对话")}</Button>
              </Space> :
              autoRunning || workflowDefinitionChanged
                ? undefined
                : chatDisabledAction
            }
          />
        </TopicExplainerPreviewContext.Provider>
        </div>
      </div>
      {hasContextPanel && sessionId && !workflowPanelExpanded && !sidebarPreview && (
        <button
          type="button"
          className={`task-panel-restore-btn${showOrdinaryRightBox ? " is-expanded" : ""}`}
          onClick={() => setIsTaskPanelCollapsed(value => !value)}
          aria-label={t(showOrdinaryRightBox ? "chat.sidebar.close" : "chat.sidebar.open")}
          aria-expanded={showOrdinaryRightBox}
          aria-controls="conversation-context-panel"
        >
          <span className="task-panel-restore-icon" aria-hidden="true">{showOrdinaryRightBox ? "›" : "‹"}</span>
          <span className="task-panel-restore-label">
            {t(showOrdinaryRightBox ? "chat.sidebar.collapse" : "chat.sidebar.expand")}
          </span>
        </button>
      )}
      {hasContextPanel && (sessionId || workflowPanelExpanded) && (
        <div
          hidden={workflowPanelExpanded || Boolean(sidebarPreview)}
          id="conversation-context-panel"
          className={`right-box${!showOrdinaryRightBox && !workflowPanelExpanded ? " right-box--collapsed" : ""}${!developerModeActive && !workflowPanelExpanded ? " right-box--ordinary" : ""}`}
          aria-hidden={workflowPanelExpanded || !showOrdinaryRightBox}
        >
          <div className="right-box-resize-handle" onMouseDown={onPanelResizeStart} />
          {!workflowPanelExpanded && (
            <header className="context-workbench-header">
              <Dropdown trigger={["click"]} overlayClassName="context-workbench-menu" menu={{
                selectedKeys: [panelView],
                items: [
                  { key: "overview", icon: <AppstoreOutlined />, label: t("chat.sidebar.overview", "概览") },
                  ...(canOpenSideChat ? [{ key: "sidechat", icon: <MessageOutlined />, label: t("chat.sidebar.sidechat") }] : []),
                ],
                onClick: ({ key }: { key: string }) => {
                  if (key === "overview") openTaskPanel();
                  else handleOpenSideChat(sideChats[sessionId] || {});
                },
              }}>
                <button type="button" className="context-workbench-switch" aria-label={t("chat.sidebar.switch", "切换侧面面板")}>
                  {panelView === "overview" ? t("chat.sidebar.overview", "概览") : t("chat.sidebar.sidechat")}
                  <DownOutlined />
                </button>
              </Dropdown>
            </header>
          )}
          {(showingTasks || showingArtifacts) && (
            <div className="context-workbench-overview">
              {showingArtifacts && (
                <section className="context-workbench-intent">
                  <h3>{t("chat.sidebar.intent", "用户意图")}</h3>
                  {conversationIntent ? Object.entries(conversationIntent).filter(([, value]) => value != null && value !== "" && (!Array.isArray(value) || value.length)).map(([key, value]) => (
                    <p key={key}><strong>{t({
                      goal: "chat.intentGoal", deliverable: "chat.intentDeliverable",
                      constraints: "chat.intentConstraints", corrections: "chat.intentCorrections",
                      emphasized_points: "chat.intentEmphasizedPoints", execution_mode: "chat.intentExecutionMode",
                    }[key] || key)} </strong>{Array.isArray(value) ? value.join("；") : String(value)}</p>
                  )) : <p className="overview-empty">{t("chat.sidebar.intentEmpty", "对话生成的用户意图会显示在这里")}</p>}
                </section>
              )}
              {showingTasks && (
                <details className="context-workbench-tasks" open>
                  <summary>{t("taskCenter.panelTitle")}<span>{taskDisplayCount}</span></summary>
                  {taskCenter}
                </details>
              )}
              {showingArtifacts && <ArtifactPanel sessionId={sessionId} overview messageDeliveries={messageDeliveries} />}
            </div>
          )}
          {hasActiveSideChat && sessionId && (
            <SideChatPanel
              key={sessionId}
              embedded
              open
              visible={showingSideChat}
              parentConversationId={sessionId}
              source={sideChats[sessionId]}
              onClose={() => {
                setIsTaskPanelCollapsed(true);
                setPanelView("overview");
                setSideChats((current) => {
                  const next = { ...current };
                  delete next[sessionId];
                  return next;
                });
                if (!sideChatReturnFocusRef.current) {
                  requestAnimationFrame(() => chatRef.current?.focusInput?.());
                }
              }}
              onRetained={handleSideChatRetained}
              canChat={canChat}
              embeddingReady={embeddingReady}
              vlmReady={vlmReady}
              multimodalEmbeddingReady={multimodalEmbeddingReady}
              rerankReady={rerankReady}
              returnFocusRef={sideChatReturnFocusRef}
            />
          )}
        </div>
      )}
      {sidebarPreview && <TopicExplainerPreviewContext.Provider value={sidebarPreviewProfile}>
        <ArtifactPreview target={sidebarPreview} onClose={artifactPreview.close}
          onVersions={artifactPreview.onVersions} />
      </TopicExplainerPreviewContext.Provider>}
    </div>
    </ArtifactPreviewContext.Provider>
    </AcademicSummaryContext.Provider>
  );
};

export default ChatLayout;
