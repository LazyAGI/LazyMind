import { useChatMessageStore } from "@/modules/chat/store/chatMessage";
import { useState, useEffect, useRef, useCallback, useMemo } from "react";
import "./index.scss";
import DisclaimerIcon from "../../assets/icons/disclaimer_icon.svg?react";
import WarningIcon from "../../assets/icons/warning.svg?react";
import ChatInput, {
  ChatInputImperativeProps,
  type ShowcaseSelection,
} from "@/modules/chat/components/ChatInput";
import ChatLayout from "../chatLayout";
import { ChatConfig } from "@/modules/chat/components/ChatConfigs";
import { Button, Space, Tooltip, message } from "antd";
import {
  CHAT_HOME_PATH,
  CHAT_ENTRY_DEFAULTS_CHANGED_EVENT,
  readChatConversationFilters,
  CHAT_SELECT_CONVERSATION_EVENT,
  selectChatConversationFilter,
  CHAT_SUBMIT_INPUT_EVENT,
  CHAT_PENDING_CONVERSATION_PROMPT_KEY,
} from "@/modules/chat/constants/chat";
import {
  AGENT_PROFILE_PARAM,
  parseAgentProfile,
} from "@/modules/chat/constants/agentProfile";
import { allowedUploadTypes } from "@/modules/chat/components/ImageUpload";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useChatModelProviderGuard } from "@/modules/chat/hooks/useChatModelProviderGuard";
import { localizeErrorCode } from "@/components/request";
import PreferenceConfigNotice from "@/modules/chat/components/PreferenceConfigNotice";
import {
  ConversationSettingsApi,
  FALLBACK_CHAT_ENTRY_DEFAULTS,
  parseChatEntryDefaults,
  type ChatEntryDefaults,
  type ConversationRuntimeSettings,
} from "@/modules/chat/utils/request";
import { ArrowLeftOutlined, RightOutlined, ScheduleOutlined } from "@ant-design/icons";
import { useChatThinkStore } from "@/modules/chat/store/chatThink";
import { useModelSelectionStore } from "@/modules/chat/store/modelSelection";
import FeaturedCases from "@/modules/showcase/FeaturedCases";
import {
  listShowcaseCases,
  type ShowcaseCase,
  type ShowcaseCaseTask,
} from "@/modules/showcase/api";
import {
  buildShowcaseLaunchParams,
  isWritingShowcase,
  matchesShowcaseEntryType,
  parseShowcaseEntryType,
  showcaseEntryType as resolveShowcaseEntryType,
  SHOWCASE_ENTRY_QUERY_PARAM,
  showcasePagePath,
  type ShowcaseEntryType,
} from "@/modules/showcase/classification";
import { useFeaturedCapabilityBinding } from "@/modules/showcase/useFeaturedCapabilityBinding";
import { showBuiltinSkillInstallDetails } from "@/modules/memory/skillInstallFeedback";
import { getKnowledgeMarketItem } from "@/modules/knowledge/api/knowledgeMarket";
import { openCloudTokenPlan } from "@/runtime/desktopBridge";

import { readWorkflowLaunch } from "../../utils/workflowLaunch";
import { readSkillLaunch } from "../../utils/skillLaunch";

const FULL_CAPABILITY_TASK_VALUE = "__full_capability__";
const QUICK_SELECT_CAPABILITY_LIMIT = 5;

function resolveShowcaseTask(item: ShowcaseCase | null, taskId?: string | null) {
  if (!item || taskId === FULL_CAPABILITY_TASK_VALUE) return undefined;
  const task = item.tasks.find((candidate) => candidate.id === taskId);
  return task ?? (isWritingShowcase(item) ? item.tasks[0] : undefined);
}

function readRunInBackgroundMode() {
  return readChatConversationFilters().filter === "task";
}

function persistRunInBackgroundMode(enabled: boolean) {
  selectChatConversationFilter(enabled ? "task" : "normal");
}

export function resolveChatEntryDefault(
  runInBackground: boolean,
  defaults: ChatEntryDefaults,
) {
  return defaults[runInBackground ? "new_task" : "quick_question"];
}

import { useFeaturedSelectionStore } from "@/modules/chat/store/featuredSelection";
import {
  NEW_CHAT_INPUT_DRAFT_KEY,
  useChatInputStore,
  type ChatModeDraft,
} from "@/modules/chat/store/chatInput";

const NewChatPage = () => {
  const { i18n, t } = useTranslation();
  const locale = i18n.resolvedLanguage || i18n.language;
  const navigate = useNavigate();
  const location = useLocation();
  const [workflowLaunch] = useState(() => readWorkflowLaunch(location.state));
  const [skillLaunch] = useState(() => readSkillLaunch(location.state));
  const capabilityLaunchStarted = useRef(false);
  // Mount the conversation view from the route instead of browser storage.
  const { conversationId: routeConversationId = "" } = useParams<{
    conversationId: string;
  }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const launchAgentProfile = routeConversationId
    ? undefined
    : parseAgentProfile(searchParams.get(AGENT_PROFILE_PARAM));
  const isTopicExplainer = Boolean(launchAgentProfile);
  const showcaseCaseId = isTopicExplainer ? null : searchParams.get("showcase_case");
  const showcaseTaskId = isTopicExplainer ? null : searchParams.get("showcase_task");
  const officialKnowledgeId = isTopicExplainer ? null : searchParams.get("officialKnowledge");
  const modelProviderGuard = useChatModelProviderGuard();
  const getGreeting = () => {
    const currentHour = new Date().getHours();
    return currentHour < 12 ? t("chat.greetingMorning") : t("chat.greetingAfternoon");
  };
  const incomingModeDraft = useRef(useChatInputStore.getState().modeDraft);
  useEffect(() => { if (incomingModeDraft.current) { useChatInputStore.getState().setModeDraft(); useFeaturedSelectionStore.getState().setSelection("new", incomingModeDraft.current.featuredSelection); } }, []);
  const [pendingConversationPrompt] = useState(() => {
    const prompt = sessionStorage.getItem(CHAT_PENDING_CONVERSATION_PROMPT_KEY) || "";
    sessionStorage.removeItem(CHAT_PENDING_CONVERSATION_PROMPT_KEY);
    return isTopicExplainer ? "" : prompt;
  });
  const savedWelcomeDraft = useRef(
    useChatInputStore.getState().getInputContent(NEW_CHAT_INPUT_DRAFT_KEY),
  );
  const [inputValue, setInputValue] = useState(() => {
    return incomingModeDraft.current?.text
      ?? (pendingConversationPrompt || savedWelcomeDraft.current);
  });
  const shouldAutoSendGroupPromptRef = useRef(
    !workflowLaunch && !skillLaunch && !incomingModeDraft.current && Boolean(pendingConversationPrompt),
  );
  const [isChatContent, setIsChatContent] = useState(
    !workflowLaunch && !skillLaunch && Boolean(routeConversationId || useChatMessageStore.getState().pendingMessage),
  );

  useEffect(() => {
    if (!shouldAutoSendGroupPromptRef.current) return;
    shouldAutoSendGroupPromptRef.current = false;
    const timer = window.setTimeout(
      () => window.dispatchEvent(new Event(CHAT_SUBMIT_INPUT_EVENT)),
      0,
    );
    return () => window.clearTimeout(timer);
  }, []);
  const [chatConfig, setChatConfig] = useState<ChatConfig>({});
  const requestedShowcaseEntry = isTopicExplainer ? undefined : parseShowcaseEntryType(
    searchParams.get(SHOWCASE_ENTRY_QUERY_PARAM),
  );
  const [chatLayoutMounted, setChatLayoutMounted] = useState(
    Boolean(routeConversationId),
  );
  const [storedRunInBackground, setRunInBackground] = useState(
    skillLaunch ? skillLaunch.entryType === "work" : workflowLaunch ? true : requestedShowcaseEntry
      ? requestedShowcaseEntry === "work"
      : readRunInBackgroundMode,
  );
  const runInBackground = !isTopicExplainer && storedRunInBackground;
  const [entryDefaults, setEntryDefaults] = useState<ChatEntryDefaults>(
    FALLBACK_CHAT_ENTRY_DEFAULTS,
  );
  const [entryDefaultsStatus, setEntryDefaultsStatus] = useState<
    "loading" | "ready" | "error"
  >("loading");
  const entryDefaultsRef = useRef(entryDefaults);
  entryDefaultsRef.current = entryDefaults;
  const preservingModeDraft = useRef(Boolean(
    incomingModeDraft.current
    || pendingConversationPrompt
    || savedWelcomeDraft.current
    || useChatInputStore.getState().inputFiles[NEW_CHAT_INPUT_DRAFT_KEY]?.length,
  ));
  const [transferredDraft, setTransferredDraft] = useState<Omit<ChatModeDraft, "text"> | undefined>(incomingModeDraft.current);
  const entryModeRef = useRef(runInBackground);
  entryModeRef.current = runInBackground;
  const freshEntryRef = useRef(Boolean(showcaseCaseId) || !routeConversationId);
  const [welcomeKnowledgeRefreshKey, setWelcomeKnowledgeRefreshKey] =
    useState(0);
  const newChatInputRef = useRef<ChatInputImperativeProps>(null);
  // Stash workflow settings changed in the welcome-screen ChatInput before a conversation is created.
  const [pendingConversationSettings, setPendingConversationSettings] =
    useState<ConversationRuntimeSettings>(() => ({
      ...resolveChatEntryDefault(
        runInBackground,
        FALLBACK_CHAT_ENTRY_DEFAULTS,
      ).conversation_settings,
    }));

  useEffect(() => {
    if (!routeConversationId) {
      useModelSelectionStore.getState().resetForNewChat();
    }
  }, [routeConversationId]);

  const [isDragging, setIsDragging] = useState(false);
  const [showcaseCases, setShowcaseCases] = useState<ShowcaseCase[]>([]);
  const [showcaseCasesLoading, setShowcaseCasesLoading] = useState(true);
  const activeShowcaseEntryType: ShowcaseEntryType = runInBackground ? "work" : "chat";
  const availableShowcaseCases = useMemo(
    () => showcaseCases.filter(
      (item) => matchesShowcaseEntryType(item.type, activeShowcaseEntryType, item.page_action),
    ),
    [activeShowcaseEntryType, showcaseCases],
  );
  const quickSelectShowcaseCases = useMemo(
    () => availableShowcaseCases
      .filter((item) => item.featured)
      .sort((left, right) => left.featured_order - right.featured_order)
      .slice(0, QUICK_SELECT_CAPABILITY_LIMIT),
    [availableShowcaseCases],
  );
  const showcaseCase = useMemo(
    () => showcaseCases.find((item) => item.id === showcaseCaseId) ?? null,
    [showcaseCaseId, showcaseCases],
  );
  const resolveShowcasePrompt = useCallback((
    item: ShowcaseCase,
    task?: ShowcaseCaseTask,
  ) => {
    if (task) return task.prompt;
    if (isWritingShowcase(item)) return t("showcase.fullWritingCapabilityPrompt", { title: item.title });
    if (item.tasks.length === 1) return item.tasks[0].prompt;
    const capabilities = item.tasks
      .map((candidate) => candidate.title)
      .join(t("showcase.capabilitySeparator"));
    return t("showcase.fullCapabilityPrompt", { title: item.title, capabilities });
  }, [t]);
  const selectedShowcaseTask = resolveShowcaseTask(showcaseCase, showcaseTaskId);
  const selectedShowcaseTaskParam = showcaseTaskId === FULL_CAPABILITY_TASK_VALUE
    ? showcaseTaskId
    : selectedShowcaseTask?.id;
  const selectedShowcasePrompt = useMemo(
    () => showcaseCase ? resolveShowcasePrompt(showcaseCase, selectedShowcaseTask) : "",
    [resolveShowcasePrompt, selectedShowcaseTask, showcaseCase],
  );
  const {
    mentions: showcaseBoundMentions,
    retry: retryShowcaseCapability,
    status: showcaseCapabilityStatus,
    installError: showcaseInstallError,
  } = useFeaturedCapabilityBinding(showcaseCase);
  const applyShowcaseEntryMode = useCallback((entryType: ShowcaseEntryType) => {
    const nextRunInBackground = entryType === "work";
    setRunInBackground(nextRunInBackground);
    persistRunInBackgroundMode(nextRunInBackground);
  }, []);

  useEffect(() => {
    if (!showcaseCaseId || !requestedShowcaseEntry || !freshEntryRef.current) {
      return;
    }
    applyShowcaseEntryMode(requestedShowcaseEntry);
  }, [applyShowcaseEntryMode, requestedShowcaseEntry, showcaseCaseId]);

  const loadEntryDefaults = useCallback(async (signal?: AbortSignal) => {
    setEntryDefaultsStatus("loading");
    try {
      const response = await ConversationSettingsApi().getChatSettings({ signal });
      if (signal?.aborted) return;
      setEntryDefaults(parseChatEntryDefaults(response.data));
      setEntryDefaultsStatus("ready");
    } catch {
      if (!signal?.aborted) {
        setEntryDefaults(FALLBACK_CHAT_ENTRY_DEFAULTS);
        setEntryDefaultsStatus("error");
      }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void loadEntryDefaults(controller.signal);
    const refreshDefaults = () => { void loadEntryDefaults(controller.signal); };
    window.addEventListener(CHAT_ENTRY_DEFAULTS_CHANGED_EVENT, refreshDefaults);
    return () => { controller.abort(); window.removeEventListener(CHAT_ENTRY_DEFAULTS_CHANGED_EVENT, refreshDefaults); };
  }, [loadEntryDefaults]);

  useEffect(() => {
    if (isChatContent || !freshEntryRef.current) return;
    const profile = resolveChatEntryDefault(runInBackground, entryDefaults);
    useChatThinkStore.getState().setThinkingDepth(profile.thinking_depth);
    setPendingConversationSettings({ ...profile.conversation_settings });
  }, [entryDefaults, isChatContent, runInBackground]);
  const dragCounterRef = useRef(0);
  const entryDefaultsLoading = entryDefaultsStatus === "loading";
  const entryDefaultsUnavailable = entryDefaultsStatus !== "ready";
  const isChatDisabled = !modelProviderGuard.canChat;
  const isShowcaseCapabilityPreparing = showcaseCapabilityStatus === "preparing";
  const showcaseCapabilityFailed = showcaseCapabilityStatus === "failed";
  const isWelcomeInputDisabled =
    isChatDisabled
    || isShowcaseCapabilityPreparing
    || showcaseCapabilityFailed
    || entryDefaultsUnavailable;
  useEffect(() => {
    if ((!workflowLaunch && !skillLaunch) || isWelcomeInputDisabled || capabilityLaunchStarted.current) return;
    // Wait for the ready composer and its selection scope to mount (also safe in StrictMode).
    const timer = window.setTimeout(() => {
      if (!newChatInputRef.current) return;
      capabilityLaunchStarted.current = true;
      persistRunInBackgroundMode(skillLaunch ? skillLaunch.entryType === "work" : true);
      useFeaturedSelectionStore.getState().setSelection("new", undefined);
      if (skillLaunch) void newChatInputRef.current.selectSkill(skillLaunch);
      else if (workflowLaunch) void newChatInputRef.current.selectWorkflow(workflowLaunch);
      // Consume immediately, without navigating again after an asynchronous confirmation.
      // Back/refresh must not restore a removed selection.
      navigate(`${location.pathname}${location.search}`, { replace: true, state: null });
    }, 0);
    return () => window.clearTimeout(timer);
  }, [workflowLaunch, skillLaunch, isWelcomeInputDisabled, location.pathname, location.search, navigate]);

  const runtimeInitializingReason = runInBackground
    ? t("runtime.aiServiceInitializingWorkflow")
    : t("runtime.aiServiceInitializingMessage");
  const chatDisabledReason = modelProviderGuard.cloudPlanRequired
    ? t("chat.cloudPlanRequiredTitle")
    : modelProviderGuard.needsModelProviderConfig
    ? t("chat.modelProviderRequiredTitle")
    : modelProviderGuard.status === "error"
      ? localizeErrorCode("2000509")
      : modelProviderGuard.isRuntimeInitializing
        ? runtimeInitializingReason
        : modelProviderGuard.isChecking
          ? t("chat.modelProviderChecking")
          : t("chat.modelProviderRequiredTitle");
  const chatDisabledDescription = modelProviderGuard.cloudPlanRequired
    ? t("chat.cloudPlanRequiredDesc")
    : modelProviderGuard.needsModelProviderConfig
    ? t("chat.modelProviderRequiredDesc")
    : modelProviderGuard.status === "error"
      ? localizeErrorCode("2000509")
      : modelProviderGuard.isRuntimeInitializing
        ? undefined
        : modelProviderGuard.isChecking
          ? t("chat.modelProviderCheckingDesc")
          : t("chat.modelProviderRequiredDesc");
  const chatDisabledAction = modelProviderGuard.isChecking ? null : modelProviderGuard.cloudPlanRequired && modelProviderGuard.cloudPlanURL ? (
    <Button type="primary" size="small" onClick={() => void openCloudTokenPlan(modelProviderGuard.cloudPlanURL as string)}>
      {t("chat.openCloudFreePlan")}
    </Button>
  ) : modelProviderGuard.status === "error" ? (
    <Button size="small" onClick={() => void modelProviderGuard.refresh()}>
      {t("chat.retryCheckModelProvider")}
    </Button>
  ) : (
    <Button type="primary" size="small" onClick={() => navigate("/settings?section=model_defaults")}>
      {t("chat.goConfigureModelProvider")}
    </Button>
  );

  // Warn when knowledge base is selected but embedding is not ready.
  const hasKnowledgeBase = Boolean(chatConfig.knowledgeBaseId?.length);
  const showEmbeddingWarning = hasKnowledgeBase && modelProviderGuard.embeddingReady === false;
  const hideSharedNoticeForRuntime =
    modelProviderGuard.isRuntimeInitializing &&
    !modelProviderGuard.needsModelProviderConfig &&
    modelProviderGuard.status !== "error";
  const inputDisabledReason = entryDefaultsLoading
    ? t("settingsPage.tasks.entryDefaultsLoading")
    : entryDefaultsStatus === "error"
      ? t("settingsPage.tasks.entryDefaultsLoadFailed")
      : isShowcaseCapabilityPreparing
        ? t("showcase.preparingCapability")
        : showcaseCapabilityFailed
          ? t("showcase.capabilityPrepareFailed")
          : hideSharedNoticeForRuntime
            ? undefined
            : chatDisabledReason;
  const inputDisabledDescription =
    entryDefaultsUnavailable
    || isShowcaseCapabilityPreparing
    || showcaseCapabilityFailed
    || hideSharedNoticeForRuntime
    ? undefined
    : chatDisabledDescription;
  const inputDisabledAction = showcaseCapabilityFailed ? (
    <Space size="small" wrap>
      <Button size="small" onClick={retryShowcaseCapability}>
        {t("showcase.retryCapabilityPrepare")}
      </Button>
      {showcaseInstallError != null ? (
        <Button size="small" onClick={() => showBuiltinSkillInstallDetails(showcaseInstallError)}>
          {t("admin.memoryBuiltinSkillDownloadDetails")}
        </Button>
      ) : null}
    </Space>
  ) : entryDefaultsUnavailable || isShowcaseCapabilityPreparing || hideSharedNoticeForRuntime
    ? undefined
    : chatDisabledAction;
  const hidePreferenceConfigNotice =
    !modelProviderGuard.isConfigurationReady;

  useEffect(() => {
    if (showcaseCapabilityStatus === "failed") {
      message.error(t("showcase.capabilityPrepareFailed"));
    }
  }, [showcaseCapabilityStatus, t]);

  useEffect(() => {
    if (!isChatContent && !preservingModeDraft.current
      && !useChatInputStore.getState().inputFiles[NEW_CHAT_INPUT_DRAFT_KEY]?.length) {
      newChatInputRef.current?.clearFiles();
      setInputValue("");
    }
  }, [isChatContent]);

  useEffect(() => {
    const controller = new AbortController();
    setShowcaseCasesLoading(true);
    listShowcaseCases({}, { signal: controller.signal })
      .then((response) => {
        if (!controller.signal.aborted) setShowcaseCases(response.cases ?? []);
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setShowcaseCases([]);
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setShowcaseCasesLoading(false);
        }
      });
    return () => controller.abort();
  }, [locale]);

  useEffect(() => {
    if (!showcaseCaseId) {
      if (!officialKnowledgeId && !preservingModeDraft.current) setInputValue("");
      return;
    }
    if (showcaseCasesLoading) return;
    if (!showcaseCase) {
      setInputValue("");
      setSearchParams({}, { replace: true });
      return;
    }
    const resolvedEntryType = resolveShowcaseEntryType(showcaseCase.type, requestedShowcaseEntry ?? (entryModeRef.current ? "work" : "chat"));
    const pagePath = showcasePagePath(showcaseCase.page_action);
    if (pagePath) {
      navigate(pagePath, { replace: true });
      return;
    }
    applyShowcaseEntryMode(resolvedEntryType);
    if (requestedShowcaseEntry !== resolvedEntryType
      || showcaseTaskId !== (selectedShowcaseTaskParam ?? null)) {
      setSearchParams(
        buildShowcaseLaunchParams(
          showcaseCase.id,
          showcaseCase.type,
          selectedShowcaseTaskParam,
        ),
        { replace: true },
      );
    }
    setInputValue(selectedShowcasePrompt);
  }, [
    applyShowcaseEntryMode,
    navigate,
    officialKnowledgeId,
    requestedShowcaseEntry,
    selectedShowcasePrompt,
    selectedShowcaseTaskParam,
    setSearchParams,
    showcaseCase,
    showcaseCaseId,
    showcaseCasesLoading,
    showcaseTaskId,
  ]);

  useEffect(() => {
    if (!officialKnowledgeId || showcaseCaseId) return;

    const controller = new AbortController();
    getKnowledgeMarketItem(officialKnowledgeId, { signal: controller.signal })
      .then((item) => {
        if (!item.online_access_url) {
          message.info(t("knowledge.onlineQueryUnavailable"));
          return;
        }
        setInputValue(
          t("knowledge.onlineQueryPrompt", {
            name: item.name,
            url: item.online_access_url,
          }),
        );
      })
      .catch(() => {
        // The shared request interceptor displays the localized error.
      });

    return () => controller.abort();
  }, [locale, officialKnowledgeId, showcaseCaseId, t]);

  const selectShowcaseTask = (item: ShowcaseCase, taskId?: string | null) => {
    const pagePath = showcasePagePath(item.page_action);
    if (pagePath) {
      navigate(pagePath);
      return;
    }
    const task = resolveShowcaseTask(item, taskId);
    const selectedTaskParam = taskId === FULL_CAPABILITY_TASK_VALUE ? taskId : task?.id;
    setInputValue(resolveShowcasePrompt(item, task));
    setSearchParams(buildShowcaseLaunchParams(item.id, item.type, selectedTaskParam));
  };

  const handleFeaturedCaseTry = (item: ShowcaseCase) => {
    selectShowcaseTask(item);
  };

  const handleWelcomeInputChange = (value: string) => {
    preservingModeDraft.current = Boolean(value);
    useChatInputStore.getState().saveInputContent(
      NEW_CHAT_INPUT_DRAFT_KEY,
      value,
    );
    setInputValue(value);
  };

  const handleSetIsChatContent = useCallback((value: boolean) => {
    freshEntryRef.current = !value;
    if (value && !chatLayoutMounted) {
      setChatLayoutMounted(true);
    }
    if (!value) {
      // A temporary conversation may still be on /home and therefore cannot
      // rely on a route-param change to clear the previous chat instance.
      useModelSelectionStore.getState().resetForNewChat();
      setChatLayoutMounted(false);
      const nextRunInBackground = readRunInBackgroundMode();
      setRunInBackground(nextRunInBackground);
      setWelcomeKnowledgeRefreshKey((key) => key + 1);
      // Reset pending settings and KB config so a fresh new conversation starts clean.
      setPendingConversationSettings({
        ...resolveChatEntryDefault(
          nextRunInBackground,
          entryDefaultsRef.current,
        ).conversation_settings,
      });
      setChatConfig({});
      if (!launchAgentProfile) setSearchParams({}, { replace: true });
      if (routeConversationId) {
        navigate(CHAT_HOME_PATH, { replace: true });
      }
    }
    setIsChatContent(value);
  }, [chatLayoutMounted, launchAgentProfile, navigate, routeConversationId, setSearchParams]);

  useEffect(() => {
    if (routeConversationId) {
      freshEntryRef.current = false;
      setChatLayoutMounted(true);
      setIsChatContent(true);
    }
  }, [routeConversationId]);

  useEffect(() => {
    const handleConversationSelect = (event: Event) => {
      const detail = (
        event as CustomEvent<{
          conversationId?: string;
          runInBackground?: boolean;
          source?: string;
        }>
      ).detail;
      const conversationId = detail?.conversationId || "";
      const modeDraft = detail?.runInBackground !== undefined ? useChatInputStore.getState().modeDraft : undefined;
      const manualModeSwitch = !conversationId && detail?.source === 'sidebar'
        && detail.runInBackground !== undefined && detail.runInBackground !== entryModeRef.current;
      const hasModeDraftContent = Boolean(
        modeDraft
        && (
          modeDraft.text.trim()
          || modeDraft.mentions.length > 0
          || modeDraft.files.length > 0
        ),
      );
      if (!conversationId && modeDraft && (manualModeSwitch || hasModeDraftContent)) {
        freshEntryRef.current = true;
        if (!routeConversationId) useChatInputStore.getState().setModeDraft();
        preservingModeDraft.current = true;
        setTransferredDraft({ mentions: modeDraft.mentions, files: modeDraft.files, featuredSelection: modeDraft.featuredSelection });
        useFeaturedSelectionStore.getState().setSelection("new", modeDraft.featuredSelection);
        setInputValue(modeDraft.text);
        setRunInBackground(Boolean(detail.runInBackground));
        persistRunInBackgroundMode(Boolean(detail.runInBackground));
        setChatLayoutMounted(false);
        setIsChatContent(false);
        setWelcomeKnowledgeRefreshKey(key => key + 1);
        setSearchParams({}, { replace: true });
        return;
      }
      if (!conversationId && !manualModeSwitch && !routeConversationId && detail?.runInBackground !== undefined && detail.runInBackground !== entryModeRef.current) {
        setRunInBackground(detail.runInBackground);
        persistRunInBackgroundMode(detail.runInBackground);
        setWelcomeKnowledgeRefreshKey(key => key + 1);
        return;
      }
      if (!conversationId) {
        const savedDraft = useChatInputStore.getState().getInputContent(
          NEW_CHAT_INPUT_DRAFT_KEY,
        );
        preservingModeDraft.current = Boolean(savedDraft
          || useChatInputStore.getState().inputFiles[NEW_CHAT_INPUT_DRAFT_KEY]?.length);
        setInputValue(savedDraft);
        useChatInputStore.getState().setModeDraft();
        setTransferredDraft(undefined);
        useModelSelectionStore.getState().resetForNewChat();
        freshEntryRef.current = true;
        setChatLayoutMounted(false);
        const nextRunInBackground =
          detail?.runInBackground ?? readRunInBackgroundMode();
        setRunInBackground(nextRunInBackground);
        persistRunInBackgroundMode(nextRunInBackground);
        setWelcomeKnowledgeRefreshKey((key) => key + 1);
        setIsChatContent(false);
        setChatConfig({});
        setPendingConversationSettings({
          ...resolveChatEntryDefault(
            nextRunInBackground,
            entryDefaultsRef.current,
          ).conversation_settings,
        });
        return;
      }
      freshEntryRef.current = false;
      setChatLayoutMounted(true);
      setIsChatContent(true);
    };

    window.addEventListener(
      CHAT_SELECT_CONVERSATION_EVENT,
      handleConversationSelect,
    );
    return () => {
      window.removeEventListener(
        CHAT_SELECT_CONVERSATION_EVENT,
        handleConversationSelect,
      );
    };
  }, [routeConversationId]);

  const isFileTypeSupported = (file: File): boolean => {
    const ext = file.name.substring(file.name.lastIndexOf(".")).toLowerCase();
    return allowedUploadTypes.includes(ext);
  };

  const handleDragEnter = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    if (isWelcomeInputDisabled) {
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

    if (isWelcomeInputDisabled) {
      message.warning(inputDisabledReason || chatDisabledReason);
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

    newChatInputRef.current?.uploadFiles(files);
  };

  const showcaseSelection: ShowcaseSelection = {
    onClear: () => setSearchParams({}, { replace: true }),
    showTasksOnOpen: Boolean(showcaseCase && isWritingShowcase(showcaseCase)),
    skill: {
      value: showcaseCase?.id,
      selectedLabel: showcaseCase?.title,
      options: quickSelectShowcaseCases.map((item) => ({
        value: item.id,
        label: item.title,
        description: `${item.category}${t("showcase.capabilitySeparator")}${item.output_label}`,
        pageAction: item.page_action,
      })),
      ariaLabel: t("showcase.selectedSkill"),
      placeholder: t("showcase.chooseSkill"),
      heading: t("showcase.quickSelectTitle"),
      subheading: t("showcase.quickSelectDescription"),
      moreLabel: t("showcase.exploreMoreCapabilities"),
      onMore: () => navigate(`/agent/chat/cases?showcase_entry=${activeShowcaseEntryType}`),
      disabled: showcaseCasesLoading || availableShowcaseCases.length === 0,
      onChange: (skillId) => {
        const item = availableShowcaseCases.find((candidate) => candidate.id === skillId);
        if (item) selectShowcaseTask(item);
      },
    },
    task: showcaseCase
      ? {
          value: selectedShowcaseTask?.id ?? FULL_CAPABILITY_TASK_VALUE,
          selectedLabel: selectedShowcaseTask?.title ?? t("showcase.fullCapability"),
          options: [
            {
              value: FULL_CAPABILITY_TASK_VALUE,
              label: t("showcase.fullCapability"),
            },
            ...(showcaseCase.tasks.length > 1
              ? showcaseCase.tasks.map((task) => ({
                  value: task.id,
                  label: task.title,
                  description: task.description,
                }))
              : []),
          ],
          ariaLabel: t("showcase.chooseTask"),
          heading: t("showcase.selectFunction"),
          valuePrefix: t("showcase.functionPrefix"),
          disabled: showcaseCase.tasks.length <= 1,
          onChange: (taskId) => selectShowcaseTask(showcaseCase, taskId),
        }
      : undefined,
  };
  const shouldShowFeaturedCases = !isTopicExplainer &&
    (inputValue.trim().length === 0 || Boolean(showcaseCase));

  return (
    <div className="new-chat-page">
      {}
      {chatLayoutMounted && (
        <div style={{ display: isChatContent ? "block" : "none" }}>
          <ChatLayout
            conversationId={routeConversationId}
            launchAgentProfile={launchAgentProfile}
            setIsChatContent={handleSetIsChatContent}
            setChatConfigFn={setChatConfig}
            initchatConfig={chatConfig}
            canChat={modelProviderGuard.canChat}
            embeddingReady={modelProviderGuard.embeddingReady}
            vlmReady={modelProviderGuard.vlmReady}
            multimodalEmbeddingReady={modelProviderGuard.multimodalEmbeddingReady}
            rerankReady={modelProviderGuard.rerankReady}
            chatDisabledReason={inputDisabledReason}
            chatDisabledDescription={inputDisabledDescription}
            chatDisabledAction={inputDisabledAction}
            initPendingConversationSettings={pendingConversationSettings}
          />
        </div>
      )}
      <div
        style={{ display: isChatContent ? "none" : "block" }}
        onDragEnter={handleDragEnter}
        onDragLeave={handleDragLeave}
        onDragOver={handleDragOver}
        onDrop={handleDrop}
      >
        <div className="new-chat-container">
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
          <div className="new-chat-main">
            <div className="chat-content-container">
              <div className="bg"></div>
              <div className="chat-content">
                <div className="greeting-section">
                  <h1 className="greeting-text">
                    {isTopicExplainer
                      ? t("chat.topicExplainer.title")
                      : `${getGreeting()}${t(runInBackground ? "chat.taskGreetingSuffix" : "chat.greetingSuffix")}`}
                  </h1>
                  {isTopicExplainer && (
                    <>
                      <p className="explainer-welcome-description">{t("chat.topicExplainer.welcome")}</p>
                      <button
                        type="button"
                        className="explainer-exit-button"
                        onClick={() => {
                          applyShowcaseEntryMode("chat");
                          navigate(CHAT_HOME_PATH);
                        }}
                      >
                        <ArrowLeftOutlined aria-hidden="true" />
                        <span>{t("chat.topicExplainer.backToChat")}</span>
                      </button>
                    </>
                  )}
                </div>

                <div className="input-section">
                  {runInBackground ? (
                    <button
                      type="button"
                      className="task-mode-notice"
                      onClick={() => navigate("/task-center")}
                      aria-label={t("chat.taskModeNoticeAction")}
                    >
                      <span className="task-mode-notice-icon" aria-hidden="true">
                        <ScheduleOutlined />
                      </span>
                      <span className="task-mode-notice-text">
                        {t("chat.taskModeNotice")}
                      </span>
                      <RightOutlined className="task-mode-notice-arrow" aria-hidden="true" />
                    </button>
                  ) : null}
                  {entryDefaultsStatus === "loading" ? (
                    <div className="model-provider-warning-banner" role="status">
                      <span className="model-provider-warning-text">
                        {t("settingsPage.tasks.entryDefaultsLoading")}
                      </span>
                    </div>
                  ) : null}
                  {entryDefaultsStatus === "error" ? (
                    <div className="model-provider-warning-banner" role="alert">
                      <span className="model-provider-warning-text">
                        {t("settingsPage.tasks.entryDefaultsLoadFailed")}
                      </span>
                      <Button
                        size="small"
                        className="model-provider-warning-action"
                        onClick={() => void loadEntryDefaults()}
                      >
                        {t("settingsPage.tasks.retryEntryDefaults")}
                      </Button>
                    </div>
                  ) : null}
                  {showEmbeddingWarning ? (
                    <div className="model-provider-warning-banner embedding-warning-banner" role="alert">
                      <span className="model-provider-warning-text">
                        {t("chat.embeddingNotReadyWarning")}
                      </span>
                    </div>
                  ) : null}
                  {modelProviderGuard.isRuntimeInitializing ? (
                    <div
                      className="model-provider-warning-banner"
                      role="status"
                    >
                      <span className="model-provider-warning-text">
                        {runtimeInitializingReason}
                      </span>
                    </div>
                  ) : null}
                  <PreferenceConfigNotice
                    hidden={hidePreferenceConfigNotice}
                  />
                  {showcaseCase ? (
                    <div className="showcase-template-banner" role="status">
                      <div>
                        <strong>{t("showcase.loadedCase", {
                          title: isWritingShowcase(showcaseCase) && selectedShowcaseTask ? selectedShowcaseTask.title : showcaseCase.title,
                        })}</strong>
                        <span>
                          {selectedShowcaseTask?.attachments?.length
                            ? t("showcase.exampleAttachmentsHint")
                            : showcaseCase.attachment_hint && (!isWritingShowcase(showcaseCase) || selectedShowcaseTask)
                            ? t("showcase.uploadSuggestion", { hint: showcaseCase.attachment_hint })
                            : t("showcase.promptReady")}
                        </span>
                      </div>
                      <button
                        type="button"
                        onClick={() => {
                          setInputValue("");
                          if (!isWritingShowcase(showcaseCase)) newChatInputRef.current?.clearFiles();
                          setSearchParams({}, { replace: true });
                        }}
                      >
                        {t("showcase.clearCase")}
                      </button>
                    </div>
                  ) : null}
                  <ChatInput
                    draftKey={NEW_CHAT_INPUT_DRAFT_KEY}
                    launchAgentProfile={launchAgentProfile}
                    placeholder={isTopicExplainer ? t("chat.topicExplainer.placeholder") : undefined}
                    allowMentions={!isTopicExplainer}
                    allowLocalWorkspace={!isTopicExplainer}
                    showConversationConfig={!isTopicExplainer}
                    showSkillDeposit={!isTopicExplainer}
                    transferredDraft={transferredDraft}
                    conversationFiles={transferredDraft?.files}
                    ref={newChatInputRef}
                    value={inputValue}
                    onChange={handleWelcomeInputChange}
                    openHistory={() => handleSetIsChatContent(true)}
                    openNewChat={() => handleSetIsChatContent(false)}
                    isChatContent={isChatContent}
                    showHistoryList={false}
                    showHistoryButton={false}
                    showModelSelector={!isChatContent}
                    knowledgeRefreshKey={welcomeKnowledgeRefreshKey}
                    configResetKey={welcomeKnowledgeRefreshKey}
                    setIsChatContent={(value) => {
                      if (value) {
                        preservingModeDraft.current = false;
                        useChatInputStore.getState().setModeDraft();
                        setTransferredDraft(undefined);
                        setInputValue("");
                        if (!isTopicExplainer) setSearchParams({}, { replace: true });
                      }
                      handleSetIsChatContent(value);
                    }}
                    chatConfig={chatConfig}
                    setChatConfig={setChatConfig}
                    disabled={isWelcomeInputDisabled}
                    disabledLoading={entryDefaultsLoading || (!entryDefaultsUnavailable && isShowcaseCapabilityPreparing)}
                    embeddingReady={modelProviderGuard.embeddingReady}
                    vlmReady={modelProviderGuard.vlmReady}
                    multimodalEmbeddingReady={modelProviderGuard.multimodalEmbeddingReady}
                    rerankReady={modelProviderGuard.rerankReady}
                    disabledReason={inputDisabledReason}
                    disabledDescription={inputDisabledDescription}
                    disabledAction={inputDisabledAction}
                    onConversationSettingsChange={(settings) => {
                      setPendingConversationSettings(settings);
                    }}
                    initialConversationSettings={pendingConversationSettings}
                    runInBackground={runInBackground}
                    showcaseSelection={isTopicExplainer || (!showcaseCase && transferredDraft?.featuredSelection) ? undefined : showcaseSelection}
                    showcaseAttachments={!isChatContent && !showcaseCasesLoading ? selectedShowcaseTask?.attachments : undefined}
                    boundMentions={showcaseBoundMentions}
                    showPromptSuggestions={!isTopicExplainer && !showcaseCase}
                  />
                  {shouldShowFeaturedCases ? (
                    <FeaturedCases
                      type={activeShowcaseEntryType}
                      items={showcaseCases}
                      isLoading={showcaseCasesLoading}
                      onTry={handleFeaturedCaseTry}
                    />
                  ) : null}
                </div>
              </div>
            </div>
            <div className="disclaimer-section">
              <div className="tip-box">
                <DisclaimerIcon />
                <span className="disclaimer-text">
                  {t("chat.disclaimerAI")}
                </span>
              </div>
              <div className="tip-box">
                <WarningIcon />
                <span className="disclaimer-text">
                  {t("chat.disclaimerSecurity")}
                  <Tooltip title={<span>{t("chat.disclaimerTooltip")}</span>}>
                    <span style={{ cursor: "pointer", marginLeft: 4 }}>
                      {t("chat.disclaimerSensitive")}
                    </span>
                  </Tooltip>
                </span>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};

export default NewChatPage;
