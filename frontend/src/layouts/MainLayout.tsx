import { TASKS_REMOVED_EVENT, type TasksRemovedDetail } from '@/modules/taskCenter/events';
import { useWorkflowChanges } from '@/modules/taskCenter/useWorkflowChanges';
import WorkflowIcon from '@/modules/workflow/components/WorkflowIcon';
import { useChatInputStore } from "@/modules/chat/store/chatInput";
import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Button, Dropdown, Form, Input, Layout, Modal, Popover, Spin, Tooltip, message } from "antd";
import type { InputRef } from "antd";
import {
  CodeOutlined,
  SettingOutlined,
  SearchOutlined,
  AppstoreOutlined,
  DatabaseOutlined,
  TableOutlined,
  ApiOutlined,
  UserOutlined,
  GlobalOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  PlusOutlined,
  FormOutlined,
  RightOutlined,
  FolderOpenOutlined,
  UnorderedListOutlined,
  HistoryOutlined,
  BookOutlined,
  CloudOutlined,
  LinkOutlined,
  LoginOutlined,
  LogoutOutlined,
} from "@ant-design/icons";
import { matchPath, Navigate, Outlet, useLocation, useNavigate } from "react-router-dom";
import type { UserDetailResponse } from "@/api/generated/auth-client";
import type { Conversation } from "@/api/generated/chatbot-client";
import { AUTH_USER_CHANGE_EVENT, AgentAppsAuth } from "@/components/auth";
import { AUTH_USER_STORAGE_KEY, principalFor } from "@/components/authPrincipal";
import {
  changeCurrentUserPassword,
  fetchCurrentUser,
  fetchCurrentUserDetail,
  updateCurrentUserProfile,
} from "@/modules/signin/utils/request";
import { validatePassword } from "@/modules/signin/utils/formRules";
import logoImage from "@/public/Lazy.png";
import { useTranslation } from "react-i18next";
import { fetchUserUiPreferences, USER_UI_PREFERENCES_CHANGED_EVENT } from "@/modules/user/uiPreferencesApi";
import LanguageSwitcher from "@/components/LanguageSwitcher";
import { isVocabularyEnabled } from "@/runtime/mode";
import {
	DEVELOPER_ACTIVE_EVENT,
  isDeveloperModeActive,
  syncDeveloperModeFromServer,
} from "@/utils/developerMode";
import { syncSensitiveWordFilterFromServer } from "@/utils/sensitiveWordFilter";
import RecordList, {
  type RecordListImperativeProps,
} from "@/modules/chat/components/RecordList";
import { useConversationRunningSync } from "@/modules/chat/store/conversationRunning";
import GitHubStarProvider from '@/modules/githubStar/GitHubStarProvider';
import {
  CHAT_CONVERSATION_FILTER_EVENT,
  CHAT_CONVERSATION_LIST_REFRESH_EVENT,
  type ChatConversationFilter,
  CHAT_HOME_PATH,
  CHAT_PENDING_CONVERSATION_GROUP_KEY,
  CHAT_SELECT_CONVERSATION_EVENT,
  CHAT_CAPTURE_MODE_DRAFT_EVENT,
  getChatConversationPath,
  selectChatConversationFilter,
  readChatConversationFilters,
} from "@/modules/chat/constants/chat";
import { runtimeFeatures } from "@/runtime/features";
import { shouldHideLocalUserControls } from "@/runtime/localSession";
import { useLocalSessionGate } from "@/runtime/useLocalSessionGate";
import UserAgreementConsentModal, {
  useUserAgreementConsentGate,
} from "@/components/UserAgreementConsentModal";
import TerminalConnectionQuickPanel from "@/modules/channelGateway/components/TerminalConnectionQuickPanel";
import { DesktopUpdateNotice } from "@/modules/settings/DesktopUpdateSettings";
import { beginCloudLogin, getCloudSession, LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, logoutCloudSession, type CloudSessionState } from "@/runtime/cloud/session";
import {
  closeCloudLoginPopup,
  openCloudLogin,
  openCloudRegister,
  reserveCloudLoginPopup,
} from "@/runtime/desktopBridge";
import { useAppVersion } from "@/runtime/useAppVersion";
import { useConversationOpening } from "@/modules/chat/hooks/useConversationOpening";
import ConversationGroups from "@/modules/chat/conversationOrganizer/ConversationGroups";
import { useDatasetPermissionStore } from "@/modules/knowledge/store/dataset_permission";
import SidebarResizeHandle, { normalizeSidebarWidth, SIDEBAR_MAX_WIDTH, SIDEBAR_MIN_WIDTH } from "./SidebarResizeHandle";
import "./index.scss";

const { Content, Sider } = Layout;
const MAINLAND_CHINA_PHONE_REGEX = /^1[3-9]\d{9}$/;
const PROFILE_NICKNAME_MAX_LENGTH = 50;
const PROFILE_EMAIL_MAX_LENGTH = 30;
const PROFILE_PHONE_MAX_LENGTH = 11;
const PROFILE_DESCRIPTION_MAX_LENGTH = 200;
const PROFILE_PASSWORD_MAX_LENGTH = 32;
const SIDEBAR_HOVER_DELAY = 0.1;

function isAdminRole(role?: string) {
  const normalizedRole = (role || "").trim().toLowerCase();
  return (
    normalizedRole === "admin" ||
    normalizedRole === "system-admin" ||
    normalizedRole === "system_admin" ||
    normalizedRole.endsWith(".admin")
  );
}

function readChatConversationMode(): ChatConversationFilter {
  return readChatConversationFilters().filter;
}
interface ProfileFormValues {
  username: string;
  displayName?: string;
  email?: string;
  phone?: string;
  remark?: string;
  roleName?: string;
  status?: string;
  currentPassword?: string;
  newPassword?: string;
  confirmPassword?: string;
}

function normalizeFieldValue(value?: string | null) {
  return (value || "").trim();
}

export default function MainLayout() {
  const location = useLocation();
  const navigate = useNavigate();
  const { t } = useTranslation();
  const [profileForm] = Form.useForm<ProfileFormValues>();
  const pathname = location.pathname || "/agent/chat";
  // The detail URL is the source of truth for sidebar selection across reloads.
  const routeConversationId =
    matchPath(`${CHAT_HOME_PATH}/:conversationId`, pathname)?.params
      .conversationId || "";

  const [userInfo, setUserInfo] = useState(() => AgentAppsAuth.getUserInfo());
  const conversationPrincipal = principalFor(userInfo);
  const appVersion = useAppVersion();
  const versionLabel = appVersion && `v${appVersion}`;
  const isLoggedIn = Boolean(userInfo?.token);
  const datasetUserKey = JSON.stringify([
    userInfo?.userId || userInfo?.username || '',
    userInfo?.tenantId || userInfo?.tenant_id || userInfo?.tenantKey || userInfo?.tenant_key || '',
  ]);
  const [directoryPreference, setDirectoryPreference] = useState<{ user: string; enabled: boolean } | null>(null);
  const directoryUser = userInfo?.userId || userInfo?.username || "";
  const directoriesEnabled = isLoggedIn && directoryPreference?.user === directoryUser ? directoryPreference.enabled : null;
  useEffect(() => {
    if (!isLoggedIn) { setDirectoryPreference(null); return; }
    let disposed = false;
    let sequence = 0;
    const load = async () => {
      const request = ++sequence;
      try {
        const prefs = await fetchUserUiPreferences({ silentError: true } as never);
        if (!disposed && request === sequence) setDirectoryPreference({ user: directoryUser, enabled: prefs.document_directories_enabled ?? false });
      } catch { /* Keep the feature unavailable until preferences can be read. */ }
    };
    const changed = (event: Event) => {
      const prefs = (event as CustomEvent).detail;
      if (typeof prefs?.document_directories_enabled === "boolean") {
        sequence++;
        setDirectoryPreference({ user: directoryUser, enabled: prefs.document_directories_enabled });
      } else { void load(); }
    };
    void load();
    window.addEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, changed);
    return () => { disposed = true; window.removeEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, changed); };
  }, [isLoggedIn, directoryUser]);
  useConversationRunningSync(isLoggedIn ? userInfo?.userId || userInfo?.username || "" : "", routeConversationId);
  useWorkflowChanges(isLoggedIn ? userInfo?.userId || userInfo?.username || '' : '');
  const userName = userInfo?.username || "";
  const isAdminUser = isAdminRole(userInfo?.role);
  const hideLocalUserControls = shouldHideLocalUserControls();
  const accountDisplayName = userInfo?.displayName || userName || "LazyMind";
  const accountRoleLabel = isAdminUser
    ? t("layout.systemAdministrator")
    : t("layout.normalUser");

  const [currentSidebarConversationId, setCurrentSidebarConversationId] =
    useState(routeConversationId);
  useEffect(() => {
    const removed = (event: Event) => {
      if (routeConversationId && (event as CustomEvent<TasksRemovedDetail>).detail.trashed_conversation_ids.includes(routeConversationId)) navigate(CHAT_HOME_PATH);
    };
    window.addEventListener(TASKS_REMOVED_EVENT, removed);
    return () => window.removeEventListener(TASKS_REMOVED_EVENT, removed);
  }, [routeConversationId, navigate]);
  const currentSidebarConversationIdRef = useRef(
    currentSidebarConversationId,
  );
  const recordListRef = useRef<RecordListImperativeProps>(null);
  const refreshOpeningTitles = useCallback(() => { window.dispatchEvent(new Event(CHAT_CONVERSATION_LIST_REFRESH_EVENT)); }, []);
  useConversationOpening(isLoggedIn ? userName : "", refreshOpeningTitles);
  currentSidebarConversationIdRef.current = currentSidebarConversationId;
  const [profileModalOpen, setProfileModalOpen] = useState(false);
  const [profileLoading, setProfileLoading] = useState(false);
  const [profileSubmitting, setProfileSubmitting] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [createMenuOpen, setCreateMenuOpen] = useState(false);
  const [terminalConnectionOpen, setTerminalConnectionOpen] = useState(false);
  const [sidebarSearchText, setSidebarSearchText] = useState("");
  const [chatConversationMode, setChatConversationMode] =
    useState<ChatConversationFilter>(readChatConversationMode);
  const isWorkflowDetail = Boolean(
    matchPath("/memory-management/workflows/:workflowId", pathname) ||
    matchPath("/memory-management/workflows/builtin/:workflowId", pathname) ||
    matchPath("/memory-management/workflows/published/:workflowRef", pathname) ||
    matchPath("/memory-management/workflows/cloud/:resourceId", pathname),
  );
  const knowledgeDatasetId = matchPath("/lib/knowledge/detail/:id", pathname)?.params.id
    || matchPath("/lib/knowledge/knowledge/:knowledgeBaseId/:knowledgeId", pathname)?.params.knowledgeBaseId;
  const { currentDataset: currentKnowledgeDataset, requestedDatasetId, datasetLoading, datasetError, datasetErrorStatus, loadDataset, clearDataset } = useDatasetPermissionStore();
  const datasetOwner = useRef(datasetUserKey);
  const knowledgeDatasetReady = datasetOwner.current === datasetUserKey && currentKnowledgeDataset?.dataset_id === knowledgeDatasetId;
  const startsWithCompactSidebar = isWorkflowDetail || Boolean(knowledgeDatasetId) || Boolean(matchPath("/document-directories/:directoryId", pathname));
  const defaultSidebarWidth = startsWithCompactSidebar ? SIDEBAR_MIN_WIDTH : SIDEBAR_MAX_WIDTH;
  const [sidebarSize, setSidebarSize] = useState({
    pathname,
    startsCompact: startsWithCompactSidebar,
    manuallyResized: false,
    width: defaultSidebarWidth,
    normalWidth: SIDEBAR_MAX_WIDTH,
  });
  // Reading and workflow pages start narrow while preserving the user's width elsewhere.
  const returningToLibraries = pathname === "/lib/knowledge/list" && sidebarSize.pathname.startsWith("/lib/knowledge/");
  const normalWidth = returningToLibraries && sidebarSize.normalWidth === SIDEBAR_MIN_WIDTH
    ? SIDEBAR_MAX_WIDTH : sidebarSize.normalWidth;
  const routeSidebarWidth = startsWithCompactSidebar ? SIDEBAR_MIN_WIDTH : normalWidth;
  const sidebarRouteChanged = sidebarSize.pathname !== pathname;
  if (sidebarRouteChanged || sidebarSize.startsCompact !== startsWithCompactSidebar) {
    setSidebarSize({
      ...sidebarSize,
      normalWidth,
      pathname,
      startsCompact: startsWithCompactSidebar,
      manuallyResized: sidebarRouteChanged ? false : sidebarSize.manuallyResized,
      width: sidebarRouteChanged || !sidebarSize.manuallyResized ? routeSidebarWidth : sidebarSize.width,
    });
  }
  const sidebarWidth = normalizeSidebarWidth(
    sidebarSize.pathname === pathname ? sidebarSize.width : routeSidebarWidth,
  );
  const isMenuCollapsed = sidebarWidth === SIDEBAR_MIN_WIDTH;
  const resizeSidebar = (width: number) => setSidebarSize({
    pathname,
    startsCompact: startsWithCompactSidebar,
    manuallyResized: true,
    width,
    normalWidth: startsWithCompactSidebar ? sidebarSize.normalWidth : width,
  });
  const sidebarSearchRef = useRef<InputRef>(null);
  const sidebarHistoryRef = useRef<HTMLDivElement>(null);
  const [sidebarFocusTarget, setSidebarFocusTarget] = useState<"search" | "history" | null>(null);
  const [developerActive, setDeveloperActive] = useState(isDeveloperModeActive);
  const [cloudSessionState, setCloudSessionState] = useState<CloudSessionState>("signed_out");
  const updateCloudSessionState = useCallback((state: CloudSessionState) => {
    setCloudSessionState(state);
    window.dispatchEvent(new CustomEvent(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, {detail: {state}}));
  }, []);
  const [cloudAccountName, setCloudAccountName] = useState("");
  const [cloudRegistrationURL, setCloudRegistrationURL] = useState("");
  const [cloudLoginLoading, setCloudLoginLoading] = useState(false);
  const [profileDetail, setProfileDetail] = useState<UserDetailResponse | null>(null);

  const settingsMenuItems = [
    {
      key: "/settings?section=overview",
      label: t("layout.settings"),
      icon: (
        <SettingOutlined className="settings-popover-icon" aria-hidden="true" />
      ),
    },
    {
      key: "/settings?section=model_defaults",
      label: t("layout.modelProviderManagement"),
      icon: (
        <ApiOutlined className="settings-popover-icon" aria-hidden="true" />
      ),
    },
    {
      key: "/settings?section=developer",
      label: t("layout.developer"),
      icon: (
        <CodeOutlined
          className="settings-popover-icon"
          aria-hidden="true"
        />
      ),
    },
  ];
  const showSettingsTrigger =
    settingsMenuItems.length > 0 || !hideLocalUserControls;
  const resourceNavItems = [
    ...(directoriesEnabled ? [{ key: "/document-directories", label: t("directories.title"), icon: <WorkflowIcon name="folder-tree" size={14} /> }] : []),
    {
      key: "/lib/knowledge",
      label: t("layout.knowledgeBase"),
      icon: <AppstoreOutlined />,
    },
    {
      key: "/cloud-documents",
      label: t("layout.cloudDocuments"),
      icon: <CloudOutlined />,
    },
    ...(isVocabularyEnabled() ? [{
      key: "/lib/vocabulary",
      label: t("vocabularyPage.title"),
      icon: <WorkflowIcon name="notebook-tabs" size={14} />,
    }] : []),
    ...(developerActive ? [{
      key: "/dataset-management",
      label: t("layout.datasetManagement"),
      icon: <TableOutlined />,
    }, {
      key: "/databases",
      label: t("layout.database"),
      icon: <DatabaseOutlined />,
    }] : []),
  ];
  const hideEvo = runtimeFeatures.hideEvo;
  const canAccessSelfEvolution = !hideEvo && developerActive && isAdminUser;
  const logoSrc =
    (import.meta.env as ImportMetaEnv & { VITE_APP_LOGO?: string })
      .VITE_APP_LOGO || "";
  const isChatPage = pathname.startsWith("/agent/chat");
  const contentClassName = [
    "main-layout-content",
    isChatPage ? "is-chat-page" : "",
  ]
    .filter(Boolean)
    .join(" ");

  const refreshLayoutUser = useCallback(async () => {
    if (!AgentAppsAuth.isLoggedIn()) {
      setUserInfo(AgentAppsAuth.getUserInfo());
      return;
    }

    try {
      await fetchCurrentUser();
      const [devActive] = await Promise.all([
        syncDeveloperModeFromServer(),
        syncSensitiveWordFilterFromServer(),
      ]);
      setDeveloperActive(devActive);
    } catch (error) {
      console.error("Failed to refresh current user:", error);
    } finally {
      setUserInfo(AgentAppsAuth.getUserInfo());
    }
  }, []);
  const refreshCloudSession = useCallback(async () => {
    try {
      const session = await getCloudSession();
      updateCloudSessionState(session.state);
      setCloudAccountName(session.username || session.email_masked || "");
      setCloudRegistrationURL(session.registration_url || "");
    } catch {
      updateCloudSessionState("offline");
      setCloudAccountName("");
      setCloudRegistrationURL("");
    }
  }, [updateCloudSessionState]);
  const localSessionGate = useLocalSessionGate(refreshLayoutUser);
  const {
    needsConsent,
    markAccepted,
    loading: agreementLoading,
    checkFailed: agreementCheckFailed,
    retryCheck: retryAgreementCheck,
  } = useUserAgreementConsentGate(isLoggedIn, versionLabel);

  useEffect(() => {
    if (datasetOwner.current !== datasetUserKey) {
      datasetOwner.current = datasetUserKey;
      clearDataset();
    }
    if (!isLoggedIn || !knowledgeDatasetId) {
      clearDataset();
      return;
    }
    if (localSessionGate.loading || localSessionGate.error || agreementLoading || agreementCheckFailed) return;
    void loadDataset(knowledgeDatasetId, true).catch(() => {});
  }, [knowledgeDatasetId, datasetUserKey, isLoggedIn, localSessionGate.loading, localSessionGate.error, agreementLoading, agreementCheckFailed, loadDataset, clearDataset]);

  useEffect(() => {
    if (!localSessionGate.enabled) {
      refreshLayoutUser();
    }
    void refreshCloudSession();

    const handleVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        refreshLayoutUser();
        void refreshCloudSession();
      }
    };
    const handleFocus = () => {
      refreshLayoutUser();
      void refreshCloudSession();
    };
    const handleStorage = (event: StorageEvent) => {
      if (!event.key || event.key === AUTH_USER_STORAGE_KEY) {
        setUserInfo(AgentAppsAuth.getUserInfo());
      }
    };
    const handleUserChange = () => {
      setUserInfo(AgentAppsAuth.getUserInfo());
    };
    const handleDeveloperModeChange = (event: Event) => {
      setDeveloperActive(
        Boolean((event as CustomEvent<{ active?: boolean }>).detail?.active),
      );
    };

    document.addEventListener("visibilitychange", handleVisibilityChange);
    window.addEventListener("focus", handleFocus);
    window.addEventListener("storage", handleStorage);
    window.addEventListener(AUTH_USER_CHANGE_EVENT, handleUserChange);
    window.addEventListener(DEVELOPER_ACTIVE_EVENT, handleDeveloperModeChange);

    return () => {
      document.removeEventListener("visibilitychange", handleVisibilityChange);
      window.removeEventListener("focus", handleFocus);
      window.removeEventListener("storage", handleStorage);
      window.removeEventListener(AUTH_USER_CHANGE_EVENT, handleUserChange);
      window.removeEventListener(DEVELOPER_ACTIVE_EVENT, handleDeveloperModeChange);
    };
  }, [localSessionGate.enabled, refreshCloudSession, refreshLayoutUser]);

  useEffect(() => {
    if (pathname.startsWith("/self-evolution") && !canAccessSelfEvolution) {
      navigate("/agent/chat", { replace: true });
    }
  }, [pathname, navigate, canAccessSelfEvolution]);

  useEffect(() => {
    if (!pathname.startsWith("/agent/chat")) {
      setCurrentSidebarConversationId("");
    }
  }, [pathname]);

  useEffect(() => {
    if (isMenuCollapsed || !sidebarFocusTarget) return;
    if (sidebarFocusTarget === "search") sidebarSearchRef.current?.focus();
    else sidebarHistoryRef.current?.focus();
    setSidebarFocusTarget(null);
  }, [isMenuCollapsed, sidebarFocusTarget]);

  useEffect(() => {
    setChatConversationMode(readChatConversationMode());
    const handleFilterChange = (event: Event) => {
      const filter = (
        event as CustomEvent<{ filter?: ChatConversationFilter }>
      ).detail?.filter;
      if (filter !== "normal" && filter !== "task") {
        return;
      }
      setChatConversationMode(filter);
    };

    window.addEventListener(
      CHAT_CONVERSATION_FILTER_EVENT,
      handleFilterChange,
    );
    return () => {
      window.removeEventListener(
        CHAT_CONVERSATION_FILTER_EVENT,
        handleFilterChange,
      );
    };
  }, [conversationPrincipal]);

  useEffect(() => {
    const handleConversationListRefresh = () => {
      recordListRef.current?.refresh();
    };

    window.addEventListener(
      CHAT_CONVERSATION_LIST_REFRESH_EVENT,
      handleConversationListRefresh,
    );
    return () => {
      window.removeEventListener(
        CHAT_CONVERSATION_LIST_REFRESH_EVENT,
        handleConversationListRefresh,
      );
    };
  }, []);

  useEffect(() => {
    const handleConversationSelect = (event: Event) => {
      const detail = (
        event as CustomEvent<{ conversationId?: string; source?: string }>
      ).detail;
      const conversationId = detail?.conversationId || "";

      if (
        !pathname.startsWith(CHAT_HOME_PATH) ||
        (detail?.source !== "chat" && detail?.source !== "mention")
      ) {
        return;
      }
      const targetPath = conversationId
        ? getChatConversationPath(conversationId)
        : CHAT_HOME_PATH;
      if (pathname !== targetPath) {
        navigate(targetPath, { replace: detail.source === "chat" });
      }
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
  }, [navigate, pathname]);

  useEffect(() => {
    currentSidebarConversationIdRef.current = routeConversationId;
    setCurrentSidebarConversationId(routeConversationId);
  }, [routeConversationId]);

  const toggleMenu = () => {
    resizeSidebar(isMenuCollapsed ? SIDEBAR_MAX_WIDTH : SIDEBAR_MIN_WIDTH);
  };

  const openSidebarSection = (target: "search" | "history") => {
    resizeSidebar(SIDEBAR_MAX_WIDTH);
    setSidebarFocusTarget(target);
  };

  const emitConversationSelection = (
    conversationId: string,
    runInBackground = false,
  ) => {
    window.dispatchEvent(
      new CustomEvent(CHAT_SELECT_CONVERSATION_EVENT, {
        detail: { conversationId, runInBackground, source: "sidebar" },
      }),
    );
  };

  const handleNewChat = (runInBackground = false, preserveModeDraft = true) => {
    useChatInputStore.getState().setModeDraft();
    if (preserveModeDraft) window.dispatchEvent(new CustomEvent(CHAT_CAPTURE_MODE_DRAFT_EVENT, { detail: { runInBackground } }));
    setCreateMenuOpen(false);
    sessionStorage.removeItem(CHAT_PENDING_CONVERSATION_GROUP_KEY);
    selectChatConversationFilter(runInBackground ? "task" : "normal");
    setCurrentSidebarConversationId("");
    emitConversationSelection("", runInBackground);
    navigate(CHAT_HOME_PATH);
  };

  const handleNewChatInGroup = (groupId: string, isTaskConv = false) => {
    handleNewChat(isTaskConv, false);
    sessionStorage.setItem(CHAT_PENDING_CONVERSATION_GROUP_KEY, groupId);
  };

  const handleSidebarConversationSelected = (conversation: Conversation) => {
    const conversationId = conversation.conversation_id || "";
    if (!conversationId) {
      return;
    }
    setCurrentSidebarConversationId(conversationId);
    navigate(getChatConversationPath(conversationId));
  };

  const handleSidebarConversationRemoved = (conversation: Pick<Conversation, "conversation_id">) => {
    const conversationId = conversation.conversation_id || "";
    if (
      !conversationId ||
      conversationId !== currentSidebarConversationIdRef.current
    ) {
      return;
    }
    currentSidebarConversationIdRef.current = "";
    setCurrentSidebarConversationId("");
    emitConversationSelection("");
    navigate(CHAT_HOME_PATH, { replace: true });
  };

  const handleModuleNavigate = (targetPath: string) => {
    setCurrentSidebarConversationId("");
    navigate(targetPath);
  };

  const isTaskMode = chatConversationMode === "task";

  const renderModulePopover = (
    items: Array<{ key: string; label: string; icon: ReactNode }>,
  ) => (
    <div className="sider-module-popover">
      {items.map((item) => (
        <Button
          key={item.key}
          type="text"
          className="sider-module-popover-item"
          icon={item.icon}
          onClick={() => handleModuleNavigate(item.key)}
        >
          {item.label}
        </Button>
      ))}
    </div>
  );

  const renderAiEvolutionPopover = () => (
    <div className="sider-module-popover sider-module-popover--grouped">
      <div className="sider-module-popover-group">
        <div className="sider-module-popover-group-header">
          <WorkflowIcon name="tree-deciduous" size={14} />
          <span>{t("layout.memoryManagement")}</span>
        </div>
        {[
          { key: "/memory-management/skills", label: t("admin.memoryTabSkills"), icon: <WorkflowIcon name="component" size={14} /> },
          { key: "/memory-management/experience", label: t("admin.memoryTabExperience"), icon: <HistoryOutlined /> },
          { key: "/memory-management/glossary", label: t("admin.memoryTabGlossary"), icon: <BookOutlined /> },
        ].map((item) => (
          <Button
            key={item.key}
            type="text"
            className="sider-module-popover-item sider-module-popover-item--sub"
            onClick={() => handleModuleNavigate(item.key)}
          >
            {item.icon}
            {item.label}
          </Button>
        ))}
      </div>
      {canAccessSelfEvolution && (
        <div className="sider-module-popover-group">
          <Button
            type="text"
            className="sider-module-popover-item"
            icon={<CodeOutlined />}
            onClick={() => handleModuleNavigate("/self-evolution")}
          >
            {t("layout.selfEvolution")}
          </Button>
        </div>
      )}
    </div>
  );

  const handleSettingsNavigate = (targetPath: string) => {
    setSettingsOpen(false);
    navigate(targetPath);
  };

  const handleLogout = () => {
    AgentAppsAuth.logout(
      `${window.location.origin}${window.BASENAME || ""}/login`,
    );
  };

  const handleGoLogin = () => {
    setSettingsOpen(false);
    navigate("/login");
  };

  const handleCloudLogout = async () => {
    try {
      updateCloudSessionState((await logoutCloudSession()).state);
      setCloudAccountName("");
      message.success(t("layout.cloudLogoutSuccess"));
    } catch {
      updateCloudSessionState("signed_out");
      setCloudAccountName("");
    }
  };

  const handleCloudLogin = async () => {
    const popup = reserveCloudLoginPopup();
    if (popup === null) {
      message.error(t("layout.cloudOpenFailed"));
      return;
    }
    setCloudLoginLoading(true);
    try {
      const login = await beginCloudLogin();
      const result = await openCloudLogin(login.authorization_url, popup);
      if (!result.ok) {
        await logoutCloudSession().catch(() => undefined);
        throw result.error || new Error(result.reason);
      }
      updateCloudSessionState("authorizing");
      setSettingsOpen(false);
    } catch {
      closeCloudLoginPopup(popup);
      message.error(t("layout.cloudLoginFailed"));
      await refreshCloudSession();
    } finally {
      setCloudLoginLoading(false);
    }
  };

  const handleCloudRegister = async () => {
    let registrationURL = cloudRegistrationURL;
    if (!registrationURL) {
      try {
        registrationURL = (await getCloudSession()).registration_url || "";
      } catch {
        registrationURL = "";
      }
    }
    const result = await openCloudRegister(registrationURL);
    if (!result.ok) {
      message.error(t("layout.cloudOpenFailed"));
    }
  };

  const currentPasswordRule = ({ getFieldValue }: any) => ({
    validator(_: any, value: string) {
      const newPassword = getFieldValue("newPassword");
      const confirmPassword = getFieldValue("confirmPassword");
      if (!newPassword && !confirmPassword && !value) {
        return Promise.resolve();
      }
      if (!value) {
        return Promise.reject(new Error(t("profile.pleaseInputCurrentPasswordRequired")));
      }
      return Promise.resolve();
    },
  });

  const passwordRequiredRule = ({ getFieldValue }: any) => ({
    validator(_: any, value: string) {
      const currentPassword = getFieldValue("currentPassword");
      const confirmPassword = getFieldValue("confirmPassword");
      if (!currentPassword && !confirmPassword && !value) {
        return Promise.resolve();
      }
      if (!value) {
        return Promise.reject(new Error(t("profile.pleaseInputNewPasswordRequired")));
      }
      return validatePassword(value);
    },
  });

  const confirmPasswordRule = ({ getFieldValue }: any) => ({
    validator(_: any, value: string) {
      const currentPassword = getFieldValue("currentPassword");
      const newPassword = getFieldValue("newPassword");
      if (!currentPassword && !newPassword && !value) {
        return Promise.resolve();
      }
      if (!value) {
        return Promise.reject(new Error(t("profile.pleaseConfirmNewPassword")));
      }
      if (value !== newPassword) {
        return Promise.reject(new Error(t("profile.passwordNotMatch")));
      }
      return Promise.resolve();
    },
  });

  const phoneRule = {
    validator(_: any, value?: string) {
      const phone = normalizeFieldValue(value);
      if (!phone || MAINLAND_CHINA_PHONE_REGEX.test(phone)) {
        return Promise.resolve();
      }
      return Promise.reject(new Error(t("profile.invalidPhone")));
    },
  };

  const clearPasswordFields = () => {
    profileForm.setFieldsValue({
      currentPassword: "",
      newPassword: "",
      confirmPassword: "",
    });
  };

  const schedulePasswordFieldClear = () => {
    window.setTimeout(() => {
      clearPasswordFields();
    }, 0);
    window.setTimeout(() => {
      clearPasswordFields();
    }, 300);
  };

  const applyProfileToForm = (detail: UserDetailResponse) => {
    profileForm.setFieldsValue({
      username: detail.username,
      displayName: detail.display_name || "",
      email: detail.email || "",
      phone: detail.phone || "",
      remark: (detail as any).remark || "",
      roleName: detail.role_name || "",
      status: detail.status || "",
    });
    clearPasswordFields();
  };

  const refreshCurrentProfile = async () => {
    const detail = await fetchCurrentUserDetail();
    setUserInfo(AgentAppsAuth.getUserInfo());
    setProfileDetail(detail);
    applyProfileToForm(detail);
    return detail;
  };

  const handleOpenProfile = async () => {
    setProfileModalOpen(true);
    setProfileLoading(true);
    try {
      await refreshCurrentProfile();
    } catch {
      setProfileModalOpen(false);
    } finally {
      setProfileLoading(false);
    }
  };

  const handleCloseProfile = () => {
    setProfileModalOpen(false);
    setProfileLoading(false);
    setProfileSubmitting(false);
    setProfileDetail(null);
    profileForm.resetFields();
  };

  const handleProfileSubmit = async () => {
    try {
      const values = await profileForm.validateFields();
      if (!profileDetail?.user_id) {
        message.error(t("profile.noUserInfo"));
        return;
      }

      const payload: {
        display_name?: string;
        email?: string;
        phone?: string;
        remark?: string;
      } = {};
      const nextDisplayName = normalizeFieldValue(values.displayName);
      const nextEmail = normalizeFieldValue(values.email);
      const nextPhone = normalizeFieldValue(values.phone);
      const nextRemark = normalizeFieldValue(values.remark);
      const currentPassword = values.currentPassword || "";
      const newPassword = values.newPassword || "";

      if (
        nextDisplayName !== normalizeFieldValue(profileDetail.display_name || "")
      ) {
        payload.display_name = nextDisplayName;
      }
      if (nextEmail !== normalizeFieldValue(profileDetail.email || "")) {
        payload.email = nextEmail;
      }
      if (nextPhone !== normalizeFieldValue(profileDetail.phone || "")) {
        payload.phone = nextPhone;
      }
      if (nextRemark !== normalizeFieldValue((profileDetail as any).remark || "")) {
        payload.remark = nextRemark;
      }

      const shouldUpdateProfile = Object.keys(payload).length > 0;
      const shouldUpdatePassword = Boolean(currentPassword || newPassword);

      if (!shouldUpdateProfile && !shouldUpdatePassword) {
      message.info(t("profile.noChanges"));
        return;
      }

      setProfileSubmitting(true);

      if (shouldUpdateProfile) {
        await updateCurrentUserProfile(payload);
      }

      if (shouldUpdatePassword) {
        await changeCurrentUserPassword(currentPassword, newPassword);
      }

      await refreshCurrentProfile();
      message.success(t("profile.updateSuccess"));
      handleCloseProfile();
    } catch (error: any) {
      if (!error?.errorFields) {
        console.error("Failed to update current user profile:", error);
      }
    } finally {
      setProfileSubmitting(false);
    }
  };

  if (localSessionGate.enabled && (localSessionGate.loading || localSessionGate.error)) {
    return (
      <div className="local-session-gate">
        <div className="local-session-panel">
          {localSessionGate.loading ? <Spin /> : null}
          <div className="local-session-title">LazyMind</div>
          <div className="local-session-message">
            {localSessionGate.error || t("layout.preparingLocalSession", "Preparing local session...")}
          </div>
          {localSessionGate.error ? (
            <Button
              type="primary"
              loading={localSessionGate.loading}
              onClick={localSessionGate.retry}
            >
              {t("common.retry", "Retry")}
            </Button>
          ) : null}
        </div>
      </div>
    );
  }

  if (!isLoggedIn) {
    return <Navigate to="/login" replace state={location.pathname === "/cloud-documents"
      ? { cloudDocumentReturnTo: `${location.pathname}${location.search}` }
      : undefined} />;
  }

  if (agreementLoading || agreementCheckFailed) {
    return (
      <div className="local-session-gate">
        <div className="local-session-panel">
          {agreementLoading ? <Spin /> : null}
          <div className="local-session-title">LazyMind</div>
          <div className="local-session-message">
            {agreementCheckFailed
              ? t("legal.consentCheckFailed")
              : t("legal.consentChecking")}
          </div>
          {agreementCheckFailed ? (
            <Button type="primary" onClick={retryAgreementCheck}>
              {t("common.retry", "Retry")}
            </Button>
          ) : null}
        </div>
      </div>
    );
  }

  if (knowledgeDatasetId && !knowledgeDatasetReady) {
    const error = requestedDatasetId === knowledgeDatasetId ? datasetError : '';
    const deleted = Boolean(error) && datasetErrorStatus === 410;
    const forbidden = Boolean(error) && datasetErrorStatus === 403;
    return <div className="local-session-gate" role="status">
      <div className="local-session-panel">
        {(datasetLoading || !error) && <Spin />}
        <div className="local-session-message">{deleted ? t('knowledge.deletedDataset') : forbidden ? t('common.accessDenied') : error ? t('layout.knowledgeLoadFailed') : t('layout.loadingKnowledge')}</div>
        {(deleted || forbidden) && <Button type="primary" onClick={() => navigate("/lib/knowledge/list")}>{t("knowledge.backToLibrary")}</Button>}
        {error && !deleted && !forbidden && <Button type="primary" onClick={() => void loadDataset(knowledgeDatasetId, true).catch(() => {})}>{t('common.retry')}</Button>}
      </div>
    </div>;
  }

  return (
    <Layout hasSider className="main-layout">
      <Sider
        id="main-navigation"
        width={sidebarWidth}
        trigger={null}
        className={`sider-bar-style${isMenuCollapsed ? " is-collapsed" : ""}${!sidebarRouteChanged && sidebarSize.manuallyResized ? " is-manually-resized" : ""}`}
      >
        <div className="sider-inner">
          <div className="sider-brand-row">
            <Tooltip title="LazyMind" placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
              <button
                type="button"
                className="sider-brand"
                onClick={() => handleNewChat(false)}
                aria-label="LazyMind"
              >
                <img src={logoSrc || logoImage} alt="logo" />
              </button>
            </Tooltip>
            <Tooltip title={isMenuCollapsed ? t("layout.expandMenu") : t("layout.collapseMenu")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
              <button
                type="button"
                className="sider-inline-toggle"
                onClick={toggleMenu}
                aria-label={isMenuCollapsed ? t("layout.expandMenu") : t("layout.collapseMenu")}
              >
                {isMenuCollapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              </button>
            </Tooltip>
          </div>
          <div className="sider-primary-action">
            {isMenuCollapsed ? (
              <Dropdown
                trigger={["click"]}
                placement="bottomLeft"
                align={{ points: ["tl", "tr"], offset: [8, 0] }}
                open={createMenuOpen}
                onOpenChange={setCreateMenuOpen}
                menu={{
                  items: [
                    { key: "normal", label: t("layout.newChat"), icon: <FormOutlined aria-hidden="true" /> },
                    { key: "task", label: t("layout.newTask"), icon: <UnorderedListOutlined aria-hidden="true" /> },
                  ],
                  selectable: true,
                  selectedKeys: [isTaskMode ? "task" : "normal"],
                  onClick: ({ key }: { key: string }) => handleNewChat(key === "task"),
                }}
              >
                <Tooltip title={!createMenuOpen && t("common.create")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                  <Button
                    type="text"
                    className="sider-new-chat-button"
                    icon={<PlusOutlined />}
                    aria-label={t("common.create")}
                    aria-haspopup="menu"
                    aria-expanded={createMenuOpen}
                  />
                </Tooltip>
              </Dropdown>
            ) : (
              <>
                <Tooltip title={t("layout.newChat")} mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                  <Button
                    type="text"
                    className={`sider-new-chat-button${!isTaskMode ? " is-active" : ""}`}
                    icon={<PlusOutlined />}
                    onClick={() => handleNewChat(false)}
                    aria-pressed={!isTaskMode}
                    aria-label={t("layout.newChat")}
                  >
                    {t("layout.newChat")}
                  </Button>
                </Tooltip>
                <Tooltip title={t("layout.newTask")} mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                  <Button
                    type="text"
                    className={`sider-new-chat-button${isTaskMode ? " is-active" : ""}`}
                    icon={<PlusOutlined />}
                    onClick={() => handleNewChat(true)}
                    aria-pressed={isTaskMode}
                    aria-label={t("layout.newTask")}
                  >
                    {t("layout.newTask")}
                  </Button>
                </Tooltip>
              </>
            )}
          </div>
          <div className="sider-module-actions">
            <Popover
              content={renderModulePopover(resourceNavItems)}
              title={isMenuCollapsed ? t("layout.resourceLib") : undefined}
              arrow={false}
              placement="rightTop"
              trigger={["hover", "click"]}
              mouseEnterDelay={SIDEBAR_HOVER_DELAY}
              mouseLeaveDelay={0.25}
              align={{ offset: [-4, 0] }}
              overlayClassName="sider-module-overlay"
            >
              <button type="button" className={`sider-module-trigger${resourceNavItems.some(item => matchPath(`${item.key}/*`, pathname)) ? " is-active" : ""}`} aria-label={t("layout.resourceLib")}>
                <span className="sider-module-icon">
                  <FolderOpenOutlined />
                </span>
                <span className="sider-module-text">{t("layout.resourceLib")}</span>
                <RightOutlined className="sider-module-arrow" />
              </button>
            </Popover>
            <Popover
              content={renderAiEvolutionPopover()}
              title={isMenuCollapsed ? t("layout.aiEvolution") : undefined}
              arrow={false}
              placement="rightTop"
              trigger={["hover", "click"]}
              mouseEnterDelay={SIDEBAR_HOVER_DELAY}
              mouseLeaveDelay={0.25}
              align={{ offset: [-4, 0] }}
              overlayClassName="sider-module-overlay"
            >
              <button type="button" className={`sider-module-trigger${matchPath("/memory-management/*", pathname) || (canAccessSelfEvolution && matchPath("/self-evolution/*", pathname)) ? " is-active" : ""}`} aria-label={t("layout.aiEvolution")}>
                <span className="sider-module-icon">
                  <WorkflowIcon name="orbit" size={15} />
                </span>
                <span className="sider-module-text">{t("layout.aiEvolution")}</span>
                <RightOutlined className="sider-module-arrow" />
              </button>
            </Popover>
            <Tooltip title={isMenuCollapsed && t("layout.taskCenter")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
              <button
                type="button"
                className={`sider-module-trigger${pathname.startsWith("/task-center") ? " is-active" : ""}`}
                onClick={() => handleModuleNavigate("/task-center")}
                aria-label={t("layout.taskCenter")}
              >
                <span className="sider-module-icon">
                  <UnorderedListOutlined />
                </span>
                <span className="sider-module-text">{t("layout.taskCenter")}</span>
              </button>
            </Tooltip>
          </div>
          {isMenuCollapsed && (
            <div className="sider-compact-history">
              <Tooltip title={t("layout.searchConversations")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                <button type="button" className="sider-module-trigger" aria-label={t("layout.searchConversations")} onClick={() => openSidebarSection("search")}>
                  <SearchOutlined />
                </button>
              </Tooltip>
              <Tooltip title={t("layout.conversationHistory")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                <button type="button" className="sider-module-trigger" aria-label={t("layout.conversationHistory")} onClick={() => openSidebarSection("history")}>
                  <HistoryOutlined />
                </button>
              </Tooltip>
            </div>
          )}
          <div className="sider-history-search" hidden={isMenuCollapsed}>
            <Input
              ref={sidebarSearchRef}
              className="sider-history-search-input"
              type="search"
              prefix={<SearchOutlined />}
              allowClear
              value={sidebarSearchText}
              placeholder={t("conversationOrganizer.searchPlaceholder")}
              aria-label={t("conversationOrganizer.searchPlaceholder")}
              onChange={(event) => setSidebarSearchText(event.target.value)}
            />
          </div>
          <div className="sider-history" ref={sidebarHistoryRef} tabIndex={-1} aria-label={t("layout.conversationHistory")} hidden={isMenuCollapsed}>
            <RecordList
              key={conversationPrincipal}
              ref={recordListRef}
              groupSection={(batchSelection, filters, assistants) => {
                const types = filters.filter(value => value === "normal" || value === "task");
                return (types.length ? types : ["projects"]).map((type) => <ConversationGroups
                  key={`${filters.join(",")}:${type}:${assistants ?? "all"}`}
                  assistants={assistants}
                  isTaskConv={type === "task"}
                  projectsOnly={type === "projects"}
                  includeProjects
                  showTypeHeading={types.length > 1}
                  batchSelection={batchSelection}
                  mode="groups"
                  searchText={sidebarSearchText}
                  currentConversationId={currentSidebarConversationId}
                  onChanged={() => recordListRef.current?.refresh()}
                  onNewChatInGroup={handleNewChatInGroup}
                />);
              }}
              compact
              hideSearch
              showBatchActions
              title={t("chat.recentConversations")}
              searchText={sidebarSearchText}
              currentSessionId={currentSidebarConversationId}
              onSelected={handleSidebarConversationSelected}
              onRemove={handleSidebarConversationRemoved}
            />
          </div>
          <div className="sider-bar-bottom">
            {showSettingsTrigger && (
              <Popover
                content={
                  <div className="settings-popover" role="menu">
                    {userName && !hideLocalUserControls && (
                      <button
                        type="button"
                        className="settings-popover-account"
                        role="menuitem"
                        onClick={() => {
                          setSettingsOpen(false);
                          void handleOpenProfile();
                        }}
                      >
                        <span className="settings-popover-avatar" aria-hidden="true">
                          <UserOutlined />
                        </span>
                        <span className="settings-popover-account-copy">
                          <strong>{accountDisplayName}</strong>
                          <small>{accountRoleLabel}</small>
                        </span>
                      </button>
                    )}
                    <div className="settings-popover-cloud" data-cloud-session={cloudSessionState}>
                      <CloudOutlined className="settings-popover-icon" />
                      <span className="settings-popover-cloud-copy">
                        <strong>LazyMind Cloud</strong>
                        <small>
                          {cloudSessionState === "signed_in"
                            ? cloudAccountName || t("layout.cloudSignedIn")
                            : t("layout.cloudSignedOut")}
                        </small>
                      </span>
                      {cloudSessionState === "signed_in" ? (
                        <Button size="small" type="link" onClick={() => void handleCloudLogout()}>
                          {t("layout.cloudLogout")}
                        </Button>
                      ) : (
                        <span className="settings-popover-cloud-actions">
                          <Button size="small" type="link" loading={cloudLoginLoading} onClick={() => void handleCloudLogin()}>
                            {t("layout.cloudLogin")}
                          </Button>
                          <Button size="small" type="link" onClick={() => void handleCloudRegister()}>
                            {t("layout.cloudRegister")}
                          </Button>
                        </span>
                      )}
                    </div>
                    {settingsMenuItems.map((item) => {
                      const btn = (
                        <Button
                          key={item.key}
                          type="text"
                          role="menuitem"
                          className={`settings-popover-button${
                            item.key === "/settings?section=developer" && developerActive ? " is-active" : ""
                          }`}
                          onClick={() => handleSettingsNavigate(item.key)}
                        >
                          {item.icon}
                          <span className="settings-popover-label">{item.label}</span>
                          {item.key === "/settings?section=developer" && developerActive && (
                            <span className="settings-active-badge">{t("admin.developerActiveTag")}</span>
                          )}
                          {[
                            "/settings?section=overview",
                            "/settings?section=model_defaults",
                            "/settings?section=developer",
                          ].includes(item.key) && (
                            <RightOutlined
                              className="settings-popover-accessory"
                              aria-hidden="true"
                            />
                          )}
                        </Button>
                      );
                      return btn;
                    })}
                    <div className="settings-popover-language">
                      <GlobalOutlined
                        className="settings-popover-icon"
                        aria-hidden="true"
                      />
                      <LanguageSwitcher />
                    </div>
                    {!hideLocalUserControls && (
                      <div
                        className="settings-popover-separator"
                        role="separator"
                      />
                    )}
                    {!hideLocalUserControls && (
                      isLoggedIn ? (
                        <Button
                          type="text"
                          role="menuitem"
                          className="settings-popover-button settings-popover-button--session"
                          onClick={handleLogout}
                        >
                          <LogoutOutlined
                            className="settings-popover-icon"
                            aria-hidden="true"
                          />
                          <span className="settings-popover-label">
                            {t("layout.logout")}
                          </span>
                        </Button>
                      ) : (
                        <Button
                          type="text"
                          role="menuitem"
                          className="settings-popover-button settings-popover-button--session"
                          onClick={handleGoLogin}
                        >
                          <LoginOutlined
                            className="settings-popover-icon"
                            aria-hidden="true"
                          />
                          <span className="settings-popover-label">
                            {t("layout.goLogin")}
                          </span>
                        </Button>
                      )
                    )}
                  </div>
                }
                arrow={false}
                overlayClassName="settings-popover-overlay"
                placement={isMenuCollapsed ? "rightTop" : "topLeft"}
                trigger="click"
                open={settingsOpen}
                onOpenChange={(open) => {
                  setSettingsOpen(open);
                  if (open) setTerminalConnectionOpen(false);
                }}
              >
                <Tooltip title={isMenuCollapsed && !settingsOpen && t("layout.settings")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                  <button
                    type="button"
                    className={`sider-account-trigger${
                      pathname.startsWith("/settings") ? " is-active" : ""
                    }`}
                    aria-label={t("layout.settings")}
                    aria-haspopup="menu"
                    aria-expanded={settingsOpen}
                  >
                    <span className="sider-account-avatar" aria-hidden="true">
                      {isMenuCollapsed ? <SettingOutlined /> : <UserOutlined />}
                    </span>
                    {!isMenuCollapsed && (
                      <span className="sider-account-copy">
                        <strong>{accountDisplayName}</strong>
                        <small>{accountRoleLabel}</small>
                      </span>
                    )}
                  </button>
                </Tooltip>
              </Popover>
            )}
            {!isMenuCollapsed && appVersion && (
              <Tooltip title={t("settingsPage.appVersion", { version: appVersion })}>
                <span className="sider-app-version" aria-label={t("settingsPage.appVersion", { version: appVersion })}>
                  {versionLabel}
                </span>
              </Tooltip>
            )}
            <div className="sider-account-actions">
              <Popover
                content={(
                  <TerminalConnectionQuickPanel
                    onManage={() => {
                      setTerminalConnectionOpen(false);
                      handleModuleNavigate("/settings?section=channels");
                    }}
                  />
                )}
                arrow={false}
                overlayClassName="terminal-quick-popover-overlay"
                placement={isMenuCollapsed ? "rightTop" : "topLeft"}
                trigger="click"
                destroyOnHidden
                open={terminalConnectionOpen}
                onOpenChange={(open) => {
                  setTerminalConnectionOpen(open);
                  if (open) setSettingsOpen(false);
                }}
              >
                <Tooltip title={!terminalConnectionOpen && t("layout.terminalConnection")} placement="right" mouseEnterDelay={SIDEBAR_HOVER_DELAY}>
                  <button
                    type="button"
                    className={`sider-account-action${
                      terminalConnectionOpen || pathname.startsWith("/channels")
                        ? " is-active"
                        : ""
                    }`}
                    aria-label={t("layout.terminalConnection")}
                    aria-haspopup="dialog"
                    aria-expanded={terminalConnectionOpen}
                  >
                    <LinkOutlined />
                  </button>
                </Tooltip>
              </Popover>
            </div>
          </div>
        </div>
        <SidebarResizeHandle key={pathname} width={sidebarWidth} onResize={resizeSidebar} />
      </Sider>
      <Layout className={contentClassName}>
        <DesktopUpdateNotice />
        <Content className="main-layout-body">
          <div className="sub-app-container">
            <GitHubStarProvider key={userInfo?.userId || ''} userId={isLoggedIn ? userInfo?.userId || '' : ''} conversationId={routeConversationId}>
            <Suspense fallback={<div className="main-layout-page-loading"><Spin /></div>}>
              {pathname.startsWith("/document-directories") && !directoriesEnabled ? (
                directoriesEnabled === false ? <Navigate to="/settings?section=knowledge" replace /> : <Spin />
              ) : <Outlet
                context={{
                  isMenuCollapsed,
                  toggleMenu,
                }}
              />}
            </Suspense>
            </GitHubStarProvider>
          </div>
        </Content>
      </Layout>
      <Modal
        title={t("profile.title")}
        open={profileModalOpen}
        onCancel={handleCloseProfile}
        onOk={handleProfileSubmit}
        confirmLoading={profileSubmitting}
        destroyOnHidden
        maskClosable={false}
        afterOpenChange={(open) => {
          if (open) {
            schedulePasswordFieldClear();
          }
        }}
      >
        <Form
          form={profileForm}
          layout="vertical"
          disabled={profileLoading || profileSubmitting}
          autoComplete="off"
        >
          <Form.Item name="username" label={t("profile.username")}>
            <Input disabled autoComplete="username" />
          </Form.Item>
          <Form.Item
            name="displayName"
            label={t("profile.nickname")}
            rules={[
              {
                max: PROFILE_NICKNAME_MAX_LENGTH,
                message: t("profile.nicknameMax", { max: PROFILE_NICKNAME_MAX_LENGTH }),
              },
            ]}
          >
            <Input
              placeholder={t("profile.pleaseInputNickname")}
              autoComplete="nickname"
              maxLength={PROFILE_NICKNAME_MAX_LENGTH}
              showCount
            />
          </Form.Item>
          <Form.Item
            name="email"
            label={t("profile.email")}
            rules={[
              { type: "email", message: t("profile.invalidEmail") },
              {
                max: PROFILE_EMAIL_MAX_LENGTH,
                message: t("profile.emailMax", { max: PROFILE_EMAIL_MAX_LENGTH }),
              },
            ]}
          >
            <Input
              placeholder={t("profile.pleaseInputEmail")}
              autoComplete="email"
              maxLength={PROFILE_EMAIL_MAX_LENGTH}
              showCount
            />
          </Form.Item>
          <Form.Item
            name="phone"
            label={t("profile.phone")}
            rules={[phoneRule]}
          >
            <Input
              placeholder={t("profile.pleaseInputPhone")}
              autoComplete="tel"
              inputMode="numeric"
              maxLength={PROFILE_PHONE_MAX_LENGTH}
              showCount
            />
          </Form.Item>
          <Form.Item
            name="remark"
            label={t("profile.description")}
            rules={[
              {
                max: PROFILE_DESCRIPTION_MAX_LENGTH,
                message: t("profile.descriptionMax", { max: PROFILE_DESCRIPTION_MAX_LENGTH }),
              },
            ]}
          >
            <Input.TextArea
              placeholder={t("profile.pleaseInputDescription")}
              maxLength={PROFILE_DESCRIPTION_MAX_LENGTH}
              showCount
            />
          </Form.Item>
          <Form.Item name="roleName" label={t("profile.role")}>
            <Input disabled />
          </Form.Item>
          <Form.Item name="status" label={t("profile.status")}>
            <Input disabled />
          </Form.Item>
          <Form.Item
            name="currentPassword"
            label={t("profile.currentPassword")}
            rules={[currentPasswordRule]}
          >
            <Input.Password
              placeholder={t("profile.pleaseInputCurrentPassword")}
              autoComplete="new-password"
              name="profile-current-password"
              maxLength={PROFILE_PASSWORD_MAX_LENGTH}
              showCount
            />
          </Form.Item>
          <Form.Item
            name="newPassword"
            label={t("profile.newPassword")}
            dependencies={["currentPassword", "confirmPassword"]}
            rules={[passwordRequiredRule]}
          >
            <Input.Password
              placeholder={t("profile.pleaseInputNewPassword")}
              autoComplete="new-password"
              name="profile-new-password"
              maxLength={PROFILE_PASSWORD_MAX_LENGTH}
              showCount
            />
          </Form.Item>
          <Form.Item
            name="confirmPassword"
            label={t("profile.confirmNewPassword")}
            dependencies={["currentPassword", "newPassword"]}
            rules={[confirmPasswordRule]}
          >
            <Input.Password
              placeholder={t("profile.pleaseInputConfirmPassword")}
              autoComplete="new-password"
              name="profile-confirm-password"
              maxLength={PROFILE_PASSWORD_MAX_LENGTH}
              showCount
            />
          </Form.Item>
        </Form>
      </Modal>
      {versionLabel && (
        <UserAgreementConsentModal
          open={needsConsent}
          version={versionLabel}
          onAccepted={markAccepted}
        />
      )}
    </Layout>
  );
}
