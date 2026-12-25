import { getLocalizedErrorMessage } from "@/components/request";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ChangeEvent, ReactNode } from "react";
import { Alert, Button, Empty, Input, Skeleton, Switch, Tabs, Tag, message } from "antd";
import {
  ApiOutlined,
  ApartmentOutlined,
  BellOutlined,
  ArrowLeftOutlined,
  ArrowUpOutlined,
  CheckCircleFilled,
  ClockCircleOutlined,
  CloudOutlined,
  CodeOutlined,
  DatabaseOutlined,
  DeleteOutlined,
  DownloadOutlined,
  ExperimentOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  LinkOutlined,
  SearchOutlined,
  SettingOutlined,
  TeamOutlined,
  ToolOutlined,
  WarningFilled,
} from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import { AgentAppsAuth } from "@/components/auth";
import GroupManagement from "@/modules/admin/pages/group";
import UserManagement from "@/modules/admin/pages/user";
import AgentIntegrationPage from "@/modules/agentIntegration/AgentIntegrationPage";
import { TerminalConnectionPage } from "@/modules/channelGateway";
import { listChannelAccounts } from "@/modules/channelGateway/api";
import { getFFmpegDependencyStatus } from "@/modules/modelProvider/api/systemDependencies";
import DependencyInstallSection from "@/modules/modelProvider/components/DependencyInstallSection";
import ToolManagementSection from "@/modules/modelProvider/components/ToolManagementSection";
import DefaultServicesPage from "@/modules/modelProvider/pages/DefaultServicesPage";
import { CHAT_HOME_PATH } from "@/modules/chat/constants/chat";
import ModelProvidersPage from "@/modules/modelProvider/pages/ModelProvidersPage";
import SettingsScheduleList from "@/modules/taskCenter/SettingsScheduleList";
import ToolRetrievalSetting from "./ToolRetrievalSetting";
import TaskEntryDefaults from "@/modules/taskCenter/TaskEntryDefaults";
import { fetchUserUiPreferences, patchUserUiPreferences } from "@/modules/user/uiPreferencesApi";
import { runtimeFeatures } from "@/runtime/features";
import { useAppVersion } from "@/runtime/useAppVersion";
import {
	getCloudSession,
	isCloudBusinessAvailable,
	LAZYMIND_CLOUD_SESSION_CHANGED_EVENT,
} from "@/runtime/cloud/session";
import { isDesktopRuntime, isLocalRuntime, isVocabularyEnabled } from "@/runtime/mode";
import { setDeveloperModeActive } from "@/utils/developerMode";
import { setSensitiveWordFilterEnabled } from "@/utils/sensitiveWordFilter";
import { setPerformanceStatsEnabled as cachePerformanceStatsEnabled } from "@/utils/performanceStatsPreference";
import MemoryCapabilitySettings, { MemoryCapabilityOverview } from "./MemoryCapabilitySettings";
import { useOverviewHighlight } from "./useOverviewHighlight";
import { useMemoryCapabilities } from "./useMemoryCapabilities";
import { SettingsOverviewCard, SettingsOverviewRow } from "./SettingsOverviewCard";
import { SettingsOverviewModuleRows } from "./SettingsOverviewModules";
import { OverviewEnvironmentRow, OverviewKnowledgeRows, OverviewModelServiceRows } from "./OverviewServiceRows";
import CloudUsageSettings from "./CloudUsageSettings";
import KnowledgeDataSettings from "./KnowledgeDataSettings";
import KnowledgeToolSettings, { isKnowledgeToolView } from "./KnowledgeToolSettings";
import QuickModelSettings from "./QuickModelSettings";
import ModelSharingSettings from "./ModelSharingSettings";
import RecoverySettings from "./RecoverySettings";
import DesktopUpdateSettings from "./DesktopUpdateSettings";
import VocabularySettings from "@/modules/vocabulary/VocabularySettings";
import UserSkillWorkflowSettings, { type ResourceTab } from "./UserSkillWorkflowSettings";
import SkillsPluginsIcon from "./SkillsPluginsIcon";
import WorkflowIcon from "@/modules/workflow/components/WorkflowIcon";
import UserEnvironmentVariablesSettings from "./UserEnvironmentVariablesSettings";
import { resolveMcpReadinessStatus } from "./mcpReadinessStatus";
import { resolveModelNavigationStatus } from "./modelNavigationStatus";
import {
  settingsModelTarget,
  settingsReturnTo,
  settingsRouteParams,
  settingsSupplierModelTypes,
} from "./settingsRouteContext";
import { isSettingsSectionVisible } from "./settingsSectionVisibility";
import {
  fetchSettingsOverview,
  runSettingsChecks,
  type SettingsCheckResult,
  type SettingsOverview,
  type SettingsOverviewSection,
} from "./api";
import "@/modules/knowledge/style.css";
import "@/modules/admin/index.scss";
import "@/modules/modelProvider/index.scss";
import "./index.scss";
import { SettingsNavigationGuard } from "./SettingsNavigationGuard";
import { useSettingsChange } from "./useSettingsChange";
import { CLOUD_DOCUMENTS_GITHUB_PATH } from "@/modules/modelProvider/utils/cloudDocumentUrls";

import NotificationSettings from "@/modules/notifications/NotificationSettings";

type SectionID =
  | "overview"
  | "models"
  | "model_defaults"
  | "tasks"
  | "knowledge"
  | "memory"
  | "env_vars"
  | "external_apps"
  | "skills"
  | "system_tools"
  | "mcp"
  | "assistants"
  | "notifications"
  | "channels"
  | "cloud-usage"
  | "diagnostics"
  | "organization"
  | "recovery"
  | "updates"
  | "developer";
type MasterSetting = "task_center_enabled" | "schedules_enabled" | "skills_enabled" | "workflows_enabled" | "mcp_enabled" | "document_parsing_enabled" | "document_directories_enabled";
type DefaultServiceCategory = "parsing" | "search" | "academic" | "translation";
type Translate = (key: string, options?: Record<string, unknown>) => string;

function defaultServiceCategory(value: string | null): DefaultServiceCategory | null {
  if (value === "parsing" || value === "search" || value === "academic" || value === "translation") return value;
  if (value === "document-parsing") return "parsing";
  if (value === "web-search") return "search";
  if (value === "academic-search") return "academic";
  return null;
}

interface NavigationItem {
  id: SectionID;
  label: string;
  keywords: string;
  icon: ReactNode;
  status?: string;
}

interface NavigationGroup {
  title: string;
  items: NavigationItem[];
}

interface DiagnosticConnectionState {
  wechatConnected: number | null;
  wechatRunning: number | null;
  dependencyInstalled: boolean | null;
  dependencyMessage: string;
}

function controlCopy(t: Translate): Record<MasterSetting, { title: string; summary: string; section: SectionID }> {
  return {
    task_center_enabled: { title: t("settingsPage.controls.taskCenter.title"), summary: t("settingsPage.controls.taskCenter.summary"), section: "tasks" },
    schedules_enabled: { title: t("settingsPage.controls.schedules.title"), summary: t("settingsPage.controls.schedules.summary"), section: "tasks" },
    skills_enabled: { title: t("settingsPage.controls.skills.title"), summary: t("settingsPage.controls.skills.summary"), section: "skills" },
    workflows_enabled: { title: t("settingsPage.controls.workflows.title"), summary: t("settingsPage.controls.workflows.summary"), section: "skills" },
    mcp_enabled: { title: t("settingsPage.controls.mcp.title"), summary: t("settingsPage.controls.mcp.summary"), section: "mcp" },
    document_directories_enabled: { title: t("settingsPage.controls.documentDirectories.title"), summary: t("settingsPage.controls.documentDirectories.summary"), section: "knowledge" },
    document_parsing_enabled: { title: t("settingsPage.controls.documentParsing.title"), summary: t("settingsPage.controls.documentParsing.summary"), section: "knowledge" },
  };
}

function isAdminRole(role?: string) {
  const value = (role || "").trim().toLowerCase();
  return value === "admin" || value === "system-admin" || value === "system_admin" || value.endsWith(".admin");
}

function baseNavigation(isAdmin: boolean, t: Translate, cloudRuntimeAvailable = false): NavigationGroup[] {
  const groups: NavigationGroup[] = [
    {
      title: t("settingsPage.navGroups.gettingStarted"),
      items: [
        { id: "models", label: t("settingsPage.sections.models"), keywords: t("settingsPage.sectionKeywords.models"), icon: <ApiOutlined /> },
        { id: "model_defaults", label: t("settingsPage.sections.defaultModels"), keywords: t("settingsPage.sectionKeywords.defaultModels"), icon: <WorkflowIcon name="sliders-horizontal" size="1em" /> },
        { id: "overview", label: t("settingsPage.sections.overview"), keywords: t("settingsPage.sectionKeywords.overview"), icon: <SettingOutlined />, status: t("settingsPage.sectionStatus.synced") },
      ],
    },
    {
      title: t("settingsPage.navGroups.chatKnowledge"),
      items: [
        { id: "tasks", label: t("settingsPage.sections.tasks"), keywords: t("settingsPage.sectionKeywords.tasks"), icon: <WorkflowIcon name="messages-square" size="1em" /> },
        { id: "knowledge", label: t("settingsPage.sections.knowledge"), keywords: t("settingsPage.sectionKeywords.knowledge"), icon: <DatabaseOutlined /> },
        { id: "memory", label: t("settingsPage.sections.memory"), keywords: t("settingsPage.sectionKeywords.memory"), icon: <ExperimentOutlined /> },
      ],
    },
    {
      title: t("settingsPage.navGroups.capabilities"),
      items: [
        { id: "skills", label: t("settingsPage.sections.skills"), keywords: t("settingsPage.sectionKeywords.skills"), icon: <SkillsPluginsIcon /> },
        { id: "system_tools", label: t("settingsPage.sections.systemTools"), keywords: t("settingsPage.sectionKeywords.systemTools"), icon: <ToolOutlined /> },
        { id: "mcp", label: t("settingsPage.sections.mcp"), keywords: t("settingsPage.sectionKeywords.mcp"), icon: <ApartmentOutlined /> },
        { id: "env_vars", label: t("settingsPage.sections.envVars"), keywords: t("settingsPage.sectionKeywords.envVars"), icon: <KeyOutlined /> },
        { id: "assistants", label: t("settingsPage.sections.assistants"), keywords: t("settingsPage.sectionKeywords.assistants"), icon: <WorkflowIcon name="bot" size="1em" /> },
        ...(isVocabularyEnabled() ? [{ id: "external_apps" as const, label: t("ankiSettings.externalApps"), keywords: "Anki AnkiConnect Eudic MaiMemo 欧路 墨墨 外部应用 词汇表", icon: <WorkflowIcon name="blocks" size="1em" /> }] : []),
        { id: "channels", label: t("settingsPage.sections.channels"), keywords: t("settingsPage.sectionKeywords.channels"), icon: <LinkOutlined /> },
        { id: "notifications", label: t("notifications.title"), keywords: "通知 notification", icon: <BellOutlined /> },
      ],
    },
    {
      title: t("settingsPage.navGroups.management"),
      items: [
        ...(isSettingsSectionVisible("organization", isAdmin) ? [{ id: "organization" as const, label: t("settingsPage.sections.organization"), keywords: t("settingsPage.sectionKeywords.organization"), icon: <TeamOutlined /> }] : []),
		...(isDesktopRuntime() && cloudRuntimeAvailable ? [{ id: "cloud-usage" as const, label: t("settingsPage.sections.cloudUsage"), keywords: t("settingsPage.sectionKeywords.cloudUsage"), icon: <CloudOutlined /> }] : []),
        { id: "recovery", label: t("settingsPage.sections.recovery"), keywords: t("settingsPage.sectionKeywords.recovery"), icon: <DeleteOutlined /> },
        ...(isDesktopRuntime() ? [{ id: "updates" as const, label: t("desktopUpdates.title"), keywords: t("desktopUpdates.keywords"), icon: <DownloadOutlined /> }] : []),
        { id: "diagnostics", label: t("settingsPage.sections.diagnostics"), keywords: t("settingsPage.sectionKeywords.diagnostics"), icon: <CheckCircleFilled /> },
        ...(isSettingsSectionVisible("developer", isAdmin) ? [{ id: "developer" as const, label: t("settingsPage.sections.developer"), keywords: t("settingsPage.sectionKeywords.developer"), icon: <CodeOutlined />, status: t("settingsPage.sectionStatus.activated") }] : []),
      ],
    },
  ];
  return groups.filter((group) => group.items.length > 0);
}

function sectionFallback(section: SectionID, t: Translate): SettingsOverviewSection {
  const item = baseNavigation(true, t).flatMap((group) => group.items).find((entry) => entry.id === section);
  return {
    id: section,
    title: item?.label || t("settingsPage.title"),
    route: "/agent/chat/home",
    counts: { total: 0, enabled: 0, verified: 0, runnable: 0, configured: 0 },
    status: "ready",
    detail: t("settingsPage.fallbackDetail"),
  };
}

function formatCount(section: SettingsOverviewSection, t: Translate) {
  if (section.id === "models") {
    return section.counts.configured
      ? t("settingsPage.counts.configuredItems", { count: section.counts.configured })
      : t("settingsPage.counts.pendingConfig");
  }
  if (section.id === "tasks") return t("settingsPage.counts.automationPlans", { count: section.counts.enabled });
  if (section.id === "skills") return t("settingsPage.counts.enabledResources", { count: section.counts.enabled });
  if (section.id === "mcp") return t("settingsPage.counts.runnableServices", { count: section.counts.runnable });
  return section.detail;
}

export default function SettingsPage() {
  return <SettingsNavigationGuard><SettingsPageContent /></SettingsNavigationGuard>;
}

function SettingsPageContent() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = isAdminRole(AgentAppsAuth.getUserInfo()?.role);
  const hasLocalDependencies = isLocalRuntime() || isDesktopRuntime();
  const appVersion = useAppVersion();
	const [cloudRuntimeAvailable, setCloudRuntimeAvailable] = useState(false);
	const navigationGroups = useMemo(
	  () => baseNavigation(isAdmin, t, cloudRuntimeAvailable),
	  [cloudRuntimeAvailable, isAdmin, t, i18n.language],
	);
  const navigationItems = useMemo(() => navigationGroups.flatMap((group) => group.items), [navigationGroups]);
  const controls = useMemo(() => controlCopy(t), [t, i18n.language]);
  const candidate = searchParams.get("section");
  const legacyServiceCategory = candidate === "knowledge" ? defaultServiceCategory(searchParams.get("tool")) : null;
  const legacyModelDefaults = candidate === "models" && (searchParams.get("view") === "defaults" || (searchParams.has("target") && searchParams.get("view") !== "providers"));
  const section: SectionID = legacyServiceCategory ? "model_defaults" : candidate === "defaults"
    ? "tasks"
    : legacyModelDefaults ? "model_defaults"
    : navigationItems.some((item) => item.id === candidate)
      ? candidate as SectionID
      : "overview";
  const memory = useMemoryCapabilities(section === "overview" || section === "memory");
  const focusedServiceCategory = defaultServiceCategory(searchParams.get("service")) || legacyServiceCategory || undefined;
  const knowledgeToolCandidate = searchParams.get("tool");
  const knowledgeToolView = section === "knowledge" && isKnowledgeToolView(knowledgeToolCandidate)
    ? knowledgeToolCandidate
    : null;
  const headingRef = useRef<HTMLHeadingElement>(null);
  const latestRequest = useRef(0);
  const latestOverviewRequest = useRef(0);
  const [overview, setOverview] = useState<SettingsOverview | null>(null);
  const [developerActive, setDeveloperActive] = useState(false);
  const [performanceStatsEnabled, setPerformanceStatsEnabled] = useState(false);
  const [sensitiveWordFilterEnabled, setSensitiveWordFilterEnabledState] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState(false);
  const [preferenceSaving, setSaving] = useState<"performance_stats" | "sensitive_word_filter" | null>(null);
  const [checks, setChecks] = useState<SettingsCheckResult[] | null>(null);
  const [checking, setChecking] = useState(false);
  const [diagnosticLoading, setDiagnosticLoading] = useState(false);
  const [lastCheckedAt, setLastCheckedAt] = useState<string | null>(null);
  const [diagnosticConnections, setDiagnosticConnections] = useState<DiagnosticConnectionState>({
    wechatConnected: null,
    wechatRunning: null,
    dependencyInstalled: hasLocalDependencies ? null : true,
    dependencyMessage: hasLocalDependencies ? t("settingsPage.diagnostics.readingDeps") : t("settingsPage.diagnostics.cloudDeps"),
  });
  const [keyword, setKeyword] = useState("");

  useEffect(() => {
    if (!legacyServiceCategory) return;
    setSearchParams((current) => {
      const next = new URLSearchParams(current);
      next.set("section", "model_defaults");
      next.set("service", legacyServiceCategory);
      next.delete("tool");
      return next;
    }, { replace: true });
  }, [legacyServiceCategory, setSearchParams]);
  const modelTarget = settingsModelTarget(searchParams.get("target"));
  const modelProviderTarget = searchParams.get("provider_id") || undefined;
  const returnTo = settingsReturnTo(searchParams.get("return_to"));
  const taskView = candidate !== "defaults" && searchParams.get("view") === "tasks" ? "tasks" : "conversation";
  const organizationTabs = [
    { view: "users", label: t("admin.userManagement") },
    { view: "groups", label: t("admin.groupManagement") },
    { view: "sharing", label: t("settingsPage.organization.sharingTab") },
  ] as const;
  const organizationView = organizationTabs.find(({ view }) => view === searchParams.get("view"))?.view ?? "users";
  const setOrganizationView = (view: typeof organizationView) => setSearchParams(
    settingsRouteParams(searchParams, { section: "organization", view }),
  );
  const [mcpRefreshToken, setMcpRefreshToken] = useState(0);

  const modelSection = overview?.sections.find((item) => item.id === "models");
  const modelNavigationStatus = resolveModelNavigationStatus(
    loading || loadError ? undefined : modelSection?.effective_enabled,
  );
  const navigationGroupsWithStatus = useMemo(() => navigationGroups.map((group) => ({
    ...group,
    items: group.items.map((item) => item.id === "models"
      ? {
          ...item,
          status: modelNavigationStatus === "ready"
            ? t("settingsPage.sectionStatus.ready")
            : modelNavigationStatus === "pending"
              ? t("settingsPage.counts.pendingConfig")
              : undefined,
        }
      : item),
  })), [modelNavigationStatus, navigationGroups, t]);

  const refresh = useCallback(async () => {
    const requestID = ++latestRequest.current;
    setLoading(true);
    setLoadError(false);
    try {
      const [nextOverview, preferences] = await Promise.all([fetchSettingsOverview(), fetchUserUiPreferences()]);
      if (requestID !== latestRequest.current) return;
      setOverview(nextOverview);
      setDeveloperActive(preferences.developer_mode_active);
      const performanceEnabled = Boolean(preferences.performance_stats_enabled);
      setPerformanceStatsEnabled(performanceEnabled);
      cachePerformanceStatsEnabled(performanceEnabled);
      const sensitiveWordFilterEnabled = Boolean(preferences.sensitive_word_filter_enabled);
      setSensitiveWordFilterEnabled(sensitiveWordFilterEnabled);
      setSensitiveWordFilterEnabledState(sensitiveWordFilterEnabled);
    } catch {
      if (requestID !== latestRequest.current) return;
      setLoadError(true);
    } finally {
      if (requestID === latestRequest.current) setLoading(false);
    }
  }, []);
	const refreshCloudVisibility = useCallback(async () => {
	  try {
		setCloudRuntimeAvailable(isCloudBusinessAvailable(await getCloudSession()));
	  } catch {
		setCloudRuntimeAvailable(false);
	  }
	}, []);

  useEffect(() => { void refresh(); }, [refresh]);
	useEffect(() => {
	  void refreshCloudVisibility();
	  const handleCloudSessionChanged = () => {
		setCloudRuntimeAvailable(false);
		void refreshCloudVisibility();
	  };
	  window.addEventListener(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, handleCloudSessionChanged);
	  return () => window.removeEventListener(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, handleCloudSessionChanged);
	}, [refreshCloudVisibility]);
  useEffect(() => { headingRef.current?.focus(); }, [section]);
  const overviewContent = useOverviewHighlight(!loading && !loadError);

  const filteredGroups = useMemo(() => {
    const query = keyword.trim().toLowerCase();
    if (!query) return navigationGroupsWithStatus;
    return navigationGroupsWithStatus.map((group) => ({
      ...group,
      items: group.items.filter((item) => `${item.label} ${item.keywords}`.toLowerCase().includes(query)),
    })).filter((group) => group.items.length > 0);
  }, [keyword, navigationGroupsWithStatus]);

  const selectSection = (next: SectionID) => setSearchParams(
    settingsRouteParams(searchParams, { section: next, ...(next === "models" ? {view: "providers"} : {}) }),
  );
  const selectTaskView = (next: "conversation" | "tasks") => {
    setSearchParams(settingsRouteParams(searchParams, next === "tasks"
      ? { section: "tasks", view: "tasks" }
      : { section: "tasks" }));
  };
  const selectedSection = overview?.sections.find((item) => item.id === section) || sectionFallback(section, t);

  const syncOverview = useCallback(async () => {
    const request = ++latestOverviewRequest.current;
    try {
      const next = await fetchSettingsOverview();
      if (request === latestOverviewRequest.current) setOverview(next);
    } catch {
      // The detail view owns its visible state; the next page refresh retries the aggregate sync.
    }
  }, []);

  const refreshDiagnosticConnections = useCallback(async () => {
    setDiagnosticLoading(true);
    const [wechatResult, dependencyResult] = await Promise.allSettled([
      listChannelAccounts("wechat"),
      hasLocalDependencies ? getFFmpegDependencyStatus() : Promise.resolve(null),
    ]);
    setDiagnosticConnections((current) => {
      const next = { ...current };
      if (wechatResult.status === "fulfilled") {
        next.wechatConnected = wechatResult.value.items.filter((account) => account.status === "connected").length;
        next.wechatRunning = wechatResult.value.items.filter((account) => account.status === "connected" && account.runtime_status === "running").length;
      } else {
        next.wechatConnected = null;
        next.wechatRunning = null;
      }
      if (!hasLocalDependencies) {
        next.dependencyInstalled = true;
        next.dependencyMessage = t("settingsPage.diagnostics.cloudDeps");
      } else if (dependencyResult.status === "fulfilled" && dependencyResult.value) {
        next.dependencyInstalled = dependencyResult.value.installed;
        next.dependencyMessage = dependencyResult.value.message || (
          dependencyResult.value.installed
            ? t("settingsPage.diagnostics.ffmpegAvailable")
            : t("settingsPage.diagnostics.ffmpegMissing")
        );
      } else {
        next.dependencyInstalled = null;
        next.dependencyMessage = t("settingsPage.diagnostics.depsReadFailed");
      }
      return next;
    });
    setDiagnosticLoading(false);
  }, [hasLocalDependencies, t]);

  useEffect(() => {
    if (section === "diagnostics") void refreshDiagnosticConnections();
  }, [refreshDiagnosticConnections, section]);

  const settingsChange = useSettingsChange((result) => {
    if (result.preferences) {
      setDeveloperActive(result.preferences.developer_mode_active);
      setDeveloperModeActive(result.preferences.developer_mode_active);
      setOverview((current) => current ? { ...current, controls: {
        ...current.controls,
        ...Object.fromEntries(Object.keys(current.controls).map((key) => [key, result.preferences![key as MasterSetting]])),
      } } : current);
    }
    if (result.key === "mcp_enabled") {
      setOverview((current) => current ? { ...current, controls: { ...current.controls, mcp_enabled: result.enabled } } : current);
      setMcpRefreshToken((value) => value + 1);
    }
    void syncOverview();
    if (result.mcp && result.enabled && result.mcp.skippedUnverifiedCount > 0) {
      message.warning(t("settingsPage.confirm.mcpEnabledToast", { updated: result.mcp.updatedCount, skipped: result.mcp.skippedUnverifiedCount }));
    } else message.success(t("settingsPage.saved"));
  }, () => navigate(CLOUD_DOCUMENTS_GITHUB_PATH));
  const saving = preferenceSaving || (settingsChange.saving === "developer_mode_active" ? "developer" : settingsChange.saving);
  const requestMasterChange = (key: MasterSetting, enabled: boolean) => settingsChange.requestChange(key, enabled);
  const requestDeveloperChange = (enabled: boolean) => settingsChange.requestChange("developer_mode_active", enabled);

  const handleCheckAll = async () => {
    setChecking(true);
    try {
      const response = await runSettingsChecks();
      setChecks(response.results);
      setLastCheckedAt(response.finished_at);
      await Promise.all([syncOverview(), refreshDiagnosticConnections()]);
    } catch (error) {
      message.error(getLocalizedErrorMessage(error));
    } finally {
      setChecking(false);
    }
  };

  const switchControl = (key: MasterSetting, ariaLabel = controls[key].title, descriptionID?: string) => {
    return (
      <span>
        <Switch
          className="settings-ref-switch"
          checked={Boolean(overview?.controls[key])}
          loading={saving === key}
          disabled={saving !== null}
          onChange={(checked: boolean) => requestMasterChange(key, checked)}
          aria-label={ariaLabel}
          aria-describedby={descriptionID}
        />
      </span>
    );
  };

  const dashboardRow = (title: string, description: string, control: ReactNode) => (
    <SettingsOverviewRow key={title} title={title} description={description} control={control} />
  );

  const renderDashboard = () => {
    const open = (params: Record<string, string>, target?: string) => {
      const next = settingsRouteParams(searchParams, params);
      if (params.provider_id) next.set("provider_id", params.provider_id);
      setSearchParams(next, target ? { state: { overviewModule: target } } : undefined);
    };
    const sections = overview?.sections || [];
    const get = (id: string) => sections.find((item) => item.id === id) || sectionFallback(id as SectionID, t);
    const models = sections.find((item) => item.id === "models");
    const tasks = get("tasks");
    const skills = get("skills");
    const mcp = get("mcp");
    const cards = {
      models: {
        description: models?.counts.model_providers != null && models.counts.external_services != null
          ? t("settingsPage.counts.providerBreakdown", { models: models.counts.model_providers, services: models.counts.external_services })
          : t("settingsPage.overview.modelServicesDesc"),
        rows: <OverviewModelServiceRows
          section={models}
          onConfigure={(providerId) => providerId
            ? open({ section: "models", view: "providers", provider_id: providerId })
            : selectSection("models")}
          onConfigureService={(service, item) => open({ section: "model_defaults", service, editor: "service", item })}
        />,
      },
      model_defaults: {
        description: t("settingsPage.overview.modelsDesc"),
        rows: [
          <QuickModelSettings canConfigureEmbedding={isAdmin} key="quick-models" onSaved={syncOverview} />,
          dashboardRow(t("settingsPage.controls.documentParsing.title"), t("settingsPage.overview.documentParsingDesc"), <Button className="settings-dashboard-quick-action" size="small" onClick={() => open({ section: "model_defaults", service: "parsing" })}>{t("settingsPage.quickConfig")}</Button>),
        ],
      },
      tasks: {
        description: t("settingsPage.overview.tasksDesc"),
        rows: [
          dashboardRow(t("settingsPage.tasks.enableSubtasks"), t("settingsPage.tasks.enableSubtasksDesc"), switchControl("task_center_enabled", t("settingsPage.tasks.enableSubtasks"))),
          dashboardRow(t("settingsPage.tasks.enableWorkflows"), t("settingsPage.tasks.enableWorkflowsDesc"), switchControl("workflows_enabled", t("settingsPage.tasks.enableWorkflows"))),
          dashboardRow(t("settingsPage.tasks.enableSchedules"), t("settingsPage.tasks.enableSchedulesDesc", { count: tasks.counts.enabled }), switchControl("schedules_enabled", t("settingsPage.tasks.enableSchedules"))),
        ],
      },
      knowledge: {
        description: t("settingsPage.overview.knowledgeDesc"),
        rows: <OverviewKnowledgeRows documentDirectoriesEnabled={overview?.controls.document_directories_enabled}
          onConfigure={(group) => open({ section: "knowledge", group }, `knowledge:${group}`)} />,
      },
      memory: {
        description: t("settingsPage.overview.memoryDesc"),
        rows: <MemoryCapabilityOverview memory={memory} />,
      },
      skills: {
        description: t("settingsPage.overview.skillsDesc"),
        rows: [
          dashboardRow(t("settingsPage.controls.skills.title"), t("settingsPage.overview.mySkillsDesc"), switchControl("skills_enabled")),
          dashboardRow(t("settingsPage.controls.workflows.title"), t("settingsPage.overview.myWorkflowsDesc"), switchControl("workflows_enabled")),
          dashboardRow(t("settingsPage.overview.enabledResources"), t("settingsPage.overview.enabledResourcesDesc", { count: skills.counts.enabled }), <Tag className="settings-status-tag">{t("settingsPage.separatelyControlled")}</Tag>),
        ],
      },
      system_tools: {
        description: t("settingsPage.overview.systemToolsDesc"),
        rows: [
          dashboardRow(t("settingsPage.overview.builtinTools"), t("settingsPage.overview.builtinToolsDesc"), <Button className="settings-dashboard-quick-action" size="small" onClick={() => open({ section: "system_tools" }, hasLocalDependencies ? "builtin-tools" : undefined)}>{t("settingsPage.manageTools")}</Button>),
          dashboardRow(t("settingsPage.overview.localDeps"), t("settingsPage.overview.localDepsDesc"), <Button className="settings-dashboard-quick-action" size="small" onClick={() => open({ section: "system_tools" }, hasLocalDependencies ? "dependencies" : undefined)}>{hasLocalDependencies ? t("settingsPage.checkDeps") : t("settingsPage.cloudHosted")}</Button>),
        ],
      },
      mcp: {
        description: t("settingsPage.overview.mcpDesc"),
        rows: [
          dashboardRow(t("settingsPage.overview.mcpMaster"), t("settingsPage.overview.mcpMasterDesc"), switchControl("mcp_enabled")),
          dashboardRow(t("settingsPage.overview.verifiedServices"), t("settingsPage.overview.verifiedServicesDesc", { verified: mcp.counts.verified, runnable: mcp.counts.runnable }), <Tag className="settings-status-tag">{formatCount(mcp, t)}</Tag>),
        ],
      },
      env_vars: {
        description: t("settingsPage.envVars.description"),
        rows: <OverviewEnvironmentRow />,
      },
      assistants: {
        description: t("settingsPage.overview.assistantsDesc"),
        rows: [
          dashboardRow(t("settingsPage.overview.assistantMcp"), t("settingsPage.overview.assistantMcpDesc"), <Tag className="settings-status-tag">MCP</Tag>),
          dashboardRow(t("settingsPage.overview.assistantExecutors"), t("settingsPage.overview.assistantExecutorsDesc"), <Button className="settings-dashboard-quick-action" size="small" onClick={() => selectSection("assistants")}>{t("settingsPage.manageAssistants")}</Button>),
        ],
      },
      external_apps: { description: t("ankiSettings.externalAppsDescription"), rows: <SettingsOverviewModuleRows section="external_apps" /> },
      channels: { description: t("notifications.connectHint"), rows: <SettingsOverviewModuleRows section="channels" /> },
      notifications: { description: t("notifications.subtitle"), rows: <SettingsOverviewModuleRows section="notifications" /> },
      organization: {
        description: t("settingsPage.organization.description"),
        rows: organizationTabs.map(({ view, label: title }) => {
          return <SettingsOverviewRow key={view} title={title} control={
            <Button className="settings-dashboard-quick-action" size="small" onClick={() => setOrganizationView(view)}
              aria-label={t("settingsPage.goToDetailAria", { title })}>{t("settingsPage.view")}</Button>
          } />;
        }),
      },
      "cloud-usage": {
        description: t("settingsPage.cloudUsage.currentPeriodDescription"),
        rows: <SettingsOverviewRow title={t("settingsPage.cloudUsage.currentPeriod")}
          description={["quota", "used", "remaining"].map(key => t(`settingsPage.cloudUsage.${key}`)).join(" · ")} />,
      },
      recovery: { description: t("settingsPage.recovery.description"), rows: <SettingsOverviewModuleRows section="recovery" /> },
      updates: {
        description: t("desktopUpdates.description"),
        rows: appVersion && <SettingsOverviewRow title={t("desktopUpdates.currentVersion", { version: appVersion })} />,
      },
      diagnostics: {
        description: t("settingsPage.overview.diagnosticsDesc"),
        rows: [
          dashboardRow(t("settingsPage.checkAll"), t("settingsPage.overview.checkAllDesc"), <Button className="settings-dashboard-quick-action" size="small" loading={checking} onClick={() => { selectSection("diagnostics"); void handleCheckAll(); }}>{t("settingsPage.check")}</Button>),
          dashboardRow(t("settingsPage.overview.recentResults"), checks ? t("settingsPage.overview.recentResultsReady", { count: checks.length }) : t("settingsPage.overview.recentResultsEmpty"), <Button className="settings-dashboard-quick-action" size="small" onClick={() => open({ section: "diagnostics" }, checks ? "results" : undefined)}>{t("settingsPage.viewResults")}</Button>),
        ],
      },
      developer: {
        description: t("settingsPage.overview.developerDesc"),
        rows: [
          dashboardRow(t("settingsPage.overview.enableDeveloper"), t("settingsPage.overview.enableDeveloperDesc"), <Switch className="settings-ref-switch" checked={developerActive} loading={saving === "developer"} disabled={saving !== null} onChange={requestDeveloperChange} aria-label={t("settingsPage.overview.enableDeveloper")} />),
          dashboardRow(t("settingsPage.overview.internalDebug"), t("settingsPage.overview.internalDebugDesc"), <Tag className="settings-status-tag">{developerActive ? t("settingsPage.sectionStatus.activated") : t("settingsPage.sectionStatus.notActivated")}</Tag>),
        ],
      },
    } satisfies Record<Exclude<SectionID, "overview">, { description: string; rows: ReactNode }>;

    return <section className="settings-dashboard">
      <div className="settings-page-heading">
        <div>
          <h1 ref={headingRef} tabIndex={-1}>{t("settingsPage.overview.title")}</h1>
          <p>{t("settingsPage.overview.description")}</p>
        </div>
        <Tag className="settings-sync-tag">{t("settingsPage.syncRealtime")}</Tag>
      </div>
      {overview?.issues.length ? <div className="settings-ref-issues" role="status" aria-live="polite">{overview.issues.map((issue) => <Alert key={issue.id} type={issue.severity === "warning" ? "warning" : "info"} showIcon message={issue.message} action={<Button type="link" size="small" onClick={() => selectSection(issue.section as SectionID)}>{t("settingsPage.view")}</Button>} />)}</div> : null}
      {navigationGroups.map(group => (
        <section key={group.title} className="settings-dashboard-group" aria-label={group.title}>
          <h2>{group.title}</h2>
          <div className="settings-dashboard-grid">
            {group.items.map(({ id, label, icon }) => {
              if (id === "overview") return null;
              const card = cards[id];
              return <SettingsOverviewCard key={id} icon={icon} title={label} description={card.description} onDetail={() => selectSection(id)}>
                {card.rows}
              </SettingsOverviewCard>;
            })}
          </div>
        </section>
      ))}
      {checks ? <CheckResults checks={checks} onLocate={selectSection} /> : null}
    </section>;
  };

  const integratedHeader = (title: string, description: string, action?: ReactNode) => (
    <header className="settings-detail-header">
      <div><h1 ref={headingRef} tabIndex={-1}>{title}</h1><p>{description}</p></div>
      {action}
    </header>
  );

  const masterControl = (key: "mcp_enabled", title = t("settingsPage.masterSwitch", { title: controls[key].title })) => {
    const sectionInfo = overview?.sections.find((item) => item.id === controls[key].section);
    const readinessStatus = resolveMcpReadinessStatus(sectionInfo, overview?.issues);
    const statusText = !overview?.controls[key]
      ? t("settingsPage.master.paused")
      : readinessStatus === "available"
        ? t("settingsPage.master.available")
        : readinessStatus === "needs_authorization"
          ? t("settingsPage.master.waitAuthorize")
          : t("settingsPage.master.waitVerify");
    return <section className="settings-integrated-master" aria-label={title}>
      <div><strong>{title}</strong><p>{controls[key].summary}</p></div>
      <div className="settings-integrated-master-action"><Tag className="settings-status-tag">{statusText}</Tag>{switchControl(key)}</div>
    </section>;
  };

  const taskControl = (
    key: "task_center_enabled" | "workflows_enabled" | "schedules_enabled",
    icon: ReactNode,
    title: string,
    description: string,
  ) => {
    const descriptionID = `settings-task-control-${key}-description`;
    return <div className="settings-task-control" key={key}>
      <span className="settings-task-control-icon" aria-hidden="true">{icon}</span>
      <div className="settings-task-control-copy">
        <strong>{title}</strong>
        <p id={descriptionID}>{description}</p>
      </div>
      <div className="settings-task-control-action">{switchControl(key, title, descriptionID)}</div>
    </div>;
  };

  const integratedSurface = (content: ReactNode, className = "") => (
    <div className={`settings-integrated-surface ${className}`.trim()}>{content}</div>
  );

  const renderDiagnostics = () => {
    const mcp = overview?.sections.find((item) => item.id === "mcp") || sectionFallback("mcp", t);
    const lastCheckedLabel = lastCheckedAt
      ? new Date(lastCheckedAt).toLocaleString(i18n.language === "zh-CN" ? "zh-CN" : "en-US", { hour12: false })
      : t("settingsPage.diagnostics.neverChecked");
    const wechatStatus = diagnosticConnections.wechatConnected == null
      ? t("settingsPage.diagnostics.readFailed")
      : diagnosticConnections.wechatConnected > 0
        ? t("settingsPage.diagnostics.connected")
        : t("settingsPage.diagnostics.notConnected");
    const dependencyStatus = diagnosticConnections.dependencyInstalled == null
      ? t("settingsPage.diagnostics.readFailed")
      : diagnosticConnections.dependencyInstalled
        ? hasLocalDependencies ? t("settingsPage.diagnostics.configured") : t("settingsPage.cloudHosted")
        : t("settingsPage.diagnostics.pendingConfig");
    const mcpReadinessStatus = resolveMcpReadinessStatus(mcp, overview?.issues);
    const rows = [
      {
        id: "mcp",
        title: t("settingsPage.sections.mcp"),
        description: t("settingsPage.diagnostics.mcpVerified", {
          verified: mcp.counts.verified,
          total: mcp.counts.total,
          runnable: mcp.counts.runnable,
        }),
        status: mcp.counts.total === 0
          ? t("settingsPage.diagnostics.notConnected")
          : mcpReadinessStatus === "needs_verification"
            ? t("settingsPage.diagnostics.pendingVerify")
            : mcpReadinessStatus === "needs_authorization"
              ? t("settingsPage.diagnostics.pendingAuthorize")
              : t("settingsPage.diagnostics.runnable"),
        tone: mcp.counts.total === 0
          ? "neutral"
          : mcpReadinessStatus === "available" ? "success" : "warning",
        action: t("settingsPage.diagnostics.viewServices"),
        onClick: () => selectSection("mcp"),
      },
      {
        id: "channels",
        title: t("settingsPage.diagnostics.wechatChannel"),
        description: diagnosticConnections.wechatConnected == null
          ? t("settingsPage.diagnostics.wechatReadFailed")
          : diagnosticConnections.wechatConnected > 0
            ? t("settingsPage.diagnostics.wechatConnected", {
              connected: diagnosticConnections.wechatConnected,
              running: diagnosticConnections.wechatRunning,
            })
            : t("settingsPage.diagnostics.wechatEmpty"),
        status: wechatStatus,
        tone: diagnosticConnections.wechatConnected && diagnosticConnections.wechatConnected > 0 ? "success" : diagnosticConnections.wechatConnected == null ? "warning" : "neutral",
        action: t("settingsPage.diagnostics.viewChannels"),
        onClick: () => selectSection("channels"),
      },
      {
        id: "system_tools",
        title: t("settingsPage.diagnostics.runtimeDeps"),
        description: diagnosticConnections.dependencyMessage,
        status: dependencyStatus,
        tone: diagnosticConnections.dependencyInstalled == null ? "warning" : diagnosticConnections.dependencyInstalled ? "success" : "warning",
        action: t("settingsPage.diagnostics.viewDeps"),
        onClick: () => selectSection("system_tools"),
      },
    ];

    return <>
      {integratedHeader(t("settingsPage.diagnostics.title"), t("settingsPage.diagnostics.description"), <Button type="primary" loading={checking || diagnosticLoading} onClick={handleCheckAll}>{t("settingsPage.checkAll")}</Button>)}
      <div className="settings-diagnostics-notice" role="status">
        <InfoCircleOutlined />
        <span>{t("settingsPage.diagnostics.notice")}</span>
        <em>{t("settingsPage.diagnostics.lastChecked", { time: lastCheckedLabel })}</em>
      </div>
      {checks && <CheckResults checks={checks} onLocate={selectSection} />}
      <section className="settings-diagnostics-section" aria-label={t("settingsPage.diagnostics.connectionStatus")}>
        <h2>{t("settingsPage.diagnostics.connectionStatus")}</h2>
        <div className="settings-diagnostics-list">
          {rows.map((row) => <div className="settings-diagnostics-row" key={row.id}>
            <div className="settings-diagnostics-copy"><strong>{row.title}</strong><p>{row.description}</p></div>
            <Tag className={`settings-diagnostics-state is-${row.tone}`}>{row.status}</Tag>
            <Button onClick={row.onClick}>{row.action}</Button>
          </div>)}
        </div>
      </section>
    </>;
  };

  const renderDetail = () => {
    let content: ReactNode;

    if (section === "organization") {
      content = <>
        {integratedHeader(t("settingsPage.organization.title"), t("settingsPage.organization.description"))}
        <nav className="settings-organization-tabs" aria-label={t("settingsPage.organization.tabsAria")}>
          {organizationTabs.map(({ view, label }) => (
            <button
              key={view}
              className={organizationView === view ? "is-active" : ""}
              type="button"
              role="tab"
              aria-selected={organizationView === view}
              onClick={() => setOrganizationView(view)}
            >
              {label}
            </button>
          ))}
        </nav>
        {integratedSurface(
          organizationView === "sharing" ? <ModelSharingSettings />
            : organizationView === "groups" ? <GroupManagement embedded /> : <UserManagement />,
          "is-organization",
        )}
      </>;
    } else if (section === "models") {
      content = <>
        <h1 className="settings-model-services-heading" ref={headingRef} tabIndex={-1}>{t("settingsPage.sections.models")}</h1>
        {integratedSurface(<ModelProvidersPage
          onConfigurationChanged={syncOverview}
          highlightProviderId={modelProviderTarget}
          onProviderSelect={(id) => {
            if (id === modelProviderTarget) return;
            const next = new URLSearchParams(searchParams);
            next.set("provider_id", id);
            setSearchParams(next, { replace: true, preventScrollReset: true });
          }}
          highlightModelTypes={settingsSupplierModelTypes(searchParams.get("supplier_capability"))}
        />, "is-models")}
      </>;
    } else if (section === "model_defaults") {
      content = <div className="provider-workspace model-defaults-workspace">
        <header className="provider-workspace-topbar">
          <h1 ref={headingRef} tabIndex={-1}>{t("settingsPage.sections.defaultModels")}</h1>
          <Button
            icon={<ArrowUpOutlined rotate={45} aria-hidden="true" />}
            iconPosition="end"
            onClick={() => selectSection("models")}
          >
            {t("modelProvider.defaults.addModels")}
          </Button>
        </header>
        {integratedSurface(<DefaultServicesPage
          onModelSelectionChanged={syncOverview}
          focusServiceCategory={focusedServiceCategory}
          documentParsingEnabled={Boolean(overview?.controls.document_parsing_enabled)}
          documentParsingSaving={saving === "document_parsing_enabled"}
          controlsDisabled={saving !== null}
          onDocumentParsingChange={(enabled) => requestMasterChange("document_parsing_enabled", enabled)}
          highlightTarget={modelTarget}
          onHighlightResolved={() => setSearchParams((current) => {
            const next = new URLSearchParams(current);
            next.set("section", "model_defaults");
            next.delete("view");
            next.delete("target");
            return next;
          }, {replace: true})}
          onConfigureCloudService={(service) => setSearchParams(settingsRouteParams(searchParams, {
            section: "model_defaults",
            service: service === "cloudParsing" ? "parsing" : "search",
          }))}
          onConfigureProviders={(capability) => setSearchParams(settingsRouteParams(searchParams, {
            section: "models",
            view: "providers",
            ...(settingsSupplierModelTypes(capability) ? { supplier_capability: capability } : {}),
          }))}
        />, "is-default-models")}
      </div>;
    } else if (section === "tasks") {
      const schedulesEnabled = Boolean(overview?.controls.schedules_enabled);
      content = <>
        <header className="settings-detail-header settings-task-page-heading">
          <div>
            <h1 ref={headingRef} tabIndex={-1}>{t("settingsPage.tasks.title")}</h1>
            <div className="settings-task-view-description">
              <p>{t(taskView === "conversation"
                ? "settingsPage.tasks.defaultsDescription"
                : "settingsPage.tasks.taskDescription")}</p>
            </div>
          </div>
        </header>
        <Tabs
          className="settings-task-section-tabs"
          activeKey={taskView}
          onChange={(key: string) => selectTaskView(key as "conversation" | "tasks")}
          items={[
            {
              key: "conversation",
              label: t("settingsPage.tasks.conversationView"),
              children: <>
                <ToolRetrievalSetting />
                <TaskEntryDefaults
                  subtasksEnabled={Boolean(overview?.controls.task_center_enabled)}
                  workflowsEnabled={Boolean(overview?.controls.workflows_enabled)}
                  onConnectExecutors={() => selectSection("assistants")}
                />
              </>,
            },
            {
              key: "tasks",
              label: t("settingsPage.tasks.taskView"),
              children: <>
                <section className="settings-task-controls is-schedules" aria-label={t("settingsPage.tasks.scheduleControlsAria")}>
                  {taskControl("schedules_enabled", <ClockCircleOutlined />, t("settingsPage.tasks.enableSchedules"), t("settingsPage.tasks.enableSchedulesDesc", { count: selectedSection.counts.enabled }))}
                </section>
                {integratedSurface(<SettingsScheduleList schedulesEnabled={schedulesEnabled} onChanged={syncOverview} />, "is-tasks")}
              </>,
            },
          ]}
        />
      </>;
    } else if (section === "knowledge") {
      content = knowledgeToolView ? (
        <KnowledgeToolSettings
          headingRef={headingRef}
          onBack={() => selectSection("knowledge")}
          view={knowledgeToolView}
        />
      ) : (
        <KnowledgeDataSettings
        routeParams={searchParams}
          controlsDisabled={saving !== null}
          documentDirectoriesEnabled={overview?.controls.document_directories_enabled ?? false}
          documentDirectoriesSaving={saving === "document_directories_enabled"}
          onDocumentDirectoriesChange={(enabled) => requestMasterChange("document_directories_enabled", enabled)}
          headingRef={headingRef}
        />
      );
    } else if (section === "memory") {
      content = <MemoryCapabilitySettings headingRef={headingRef} memory={memory} />;
    } else if (section === "env_vars") {
      content = <UserEnvironmentVariablesSettings headingRef={headingRef} />;
    } else if (section === "external_apps" && isVocabularyEnabled()) {
      content = <>
        {integratedHeader(t("ankiSettings.externalApps"), t("ankiSettings.externalAppsDescription"))}
        <VocabularySettings />
      </>;
    } else if (section === "skills") {
      content = <UserSkillWorkflowSettings
        activeView={searchParams.get("view") === "workflows" ? "workflows" : "skills"}
        onViewChange={(view) => setSearchParams(settingsRouteParams(searchParams, { section: "skills", view }))}
        skillsEnabled={Boolean(overview?.controls.skills_enabled)}
        workflowsEnabled={Boolean(overview?.controls.workflows_enabled)}
        groupSaving={saving === "skills_enabled" ? "skills" : saving === "workflows_enabled" ? "workflows" : null}
        controlsDisabled={saving !== null}
        onGroupChange={(group: ResourceTab, enabled: boolean) => requestMasterChange(group === "skills" ? "skills_enabled" : "workflows_enabled", enabled)}
        headingRef={headingRef}
        onChanged={syncOverview}
      />;
    } else if (section === "system_tools") {
      content = <>
        {integratedHeader(t("settingsPage.systemTools.title"), t("settingsPage.systemTools.description"))}
        {integratedSurface(
          <div className={`settings-system-tools-stack${hasLocalDependencies ? " has-local-dependencies" : ""}`}>
            <ToolManagementSection
              description={t("settingsPage.systemTools.builtinDesc")}
              title={t("settingsPage.systemTools.builtinTitle")}
              view="builtin"
            />
            <div className="settings-system-tools-dependencies">
              <DependencyInstallSection />
            </div>
          </div>,
          "is-system-tools",
        )}
      </>;
    } else if (section === "mcp") {
      content = <>
        {integratedHeader(t("settingsPage.sections.mcp"), t("settingsPage.overview.mcpDesc"))}
        {masterControl("mcp_enabled")}
        {integratedSurface(
          <ToolManagementSection
            description={t("settingsPage.systemTools.mcpDesc")}
            layout="settings"
            onChanged={syncOverview}
            refreshToken={mcpRefreshToken}
            title={t("settingsPage.systemTools.mcpTitle")}
            view="mcp"
          />,
          "is-mcp",
        )}
      </>;
    } else if (section === "assistants") {
      content = integratedSurface(<AgentIntegrationPage agentId={searchParams.get("agent")} />, "is-assistants");
    } else if (section === "notifications") {
      content = <NotificationSettings />;
    } else if (section === "channels") {
      content = integratedSurface(<TerminalConnectionPage />, "is-channels");
    } else if (section === "cloud-usage") {
      content = <CloudUsageSettings headingRef={headingRef} />;
    } else if (section === "recovery") {
      content = <RecoverySettings headingRef={headingRef} />;
    } else if (section === "updates") {
      content = <DesktopUpdateSettings headingRef={headingRef} />;
    } else if (section === "diagnostics") {
      content = renderDiagnostics();
    } else {
      content = <>
        {integratedHeader(t("settingsPage.sections.developer"), t("settingsPage.developer.description"))}
        <div className="settings-detail-group">
          <div className="settings-detail-row">
            <div>
              <strong>{t(developerActive ? "settingsPage.developer.disableTitle" : "settingsPage.developer.enableTitle")}</strong>
              <p>{t(runtimeFeatures.hideEvo
                ? "settingsPage.developer.enableDescWithoutEvo"
                : "settingsPage.developer.enableDesc")}</p>
            </div>
            <Switch
              className="settings-ref-switch"
              checked={developerActive}
              loading={saving === "developer"}
              disabled={saving !== null}
              onChange={requestDeveloperChange}
              aria-label={t("settingsPage.developer.modeAria")}
            />
          </div>
          <div
            className={`settings-developer-options${developerActive ? "" : " is-master-paused"}`}
            role="group"
            aria-label={t("settingsPage.developer.optionsGroupAria")}
            aria-disabled={!developerActive}
          >
            <div className="settings-detail-row" aria-disabled={!developerActive}>
              <div>
                <strong>{t("settingsPage.developer.sensitiveWordFilter")}</strong>
                <p>{t("settingsPage.developer.sensitiveWordFilterDesc")}</p>
              </div>
              <Switch
                className="settings-ref-switch"
                checked={sensitiveWordFilterEnabled}
                loading={saving === "sensitive_word_filter"}
                disabled={!developerActive || saving !== null}
                onChange={async (enabled) => {
                  setSaving("sensitive_word_filter");
                  try {
                    await patchUserUiPreferences({ sensitive_word_filter_enabled: enabled });
                    setSensitiveWordFilterEnabled(enabled);
                    await refresh();
                    message.success(t("settingsPage.saved"));
                  } catch (error) {
                    message.error(getLocalizedErrorMessage(error));
                  } finally {
                    setSaving(null);
                  }
                }}
                aria-label={t("settingsPage.developer.sensitiveWordFilterAria")}
              />
            </div>
            <div className="settings-detail-row" aria-disabled={!developerActive}>
              <div>
                <strong>{t("settingsPage.developer.performanceTitle")}</strong>
                <p>{t("settingsPage.developer.performanceDesc")}</p>
              </div>
              <Switch
                className="settings-ref-switch"
                checked={performanceStatsEnabled}
                loading={saving === "performance_stats"}
                disabled={!developerActive || saving !== null}
                onChange={async (enabled) => {
                  setPerformanceStatsEnabled(enabled);
                  setSaving("performance_stats");
                  try {
                    await patchUserUiPreferences({ performance_stats_enabled: enabled });
                    cachePerformanceStatsEnabled(enabled);
                    message.success(t("settingsPage.saved"));
                  } catch {
                    setPerformanceStatsEnabled(!enabled);
                    cachePerformanceStatsEnabled(!enabled);
                    message.error(t("settingsPage.saveFailed"));
                  } finally {
                    setSaving(null);
                  }
                }}
                aria-label={t("settingsPage.developer.performanceAria")}
              />
            </div>
          </div>
        </div>
      </>;
    }

    return <section className={`settings-detail-page settings-integrated-page${section === "models" ? " is-models-page" : section === "model_defaults" ? " settings-model-defaults-page" : section === "tasks" ? " is-tasks-page" : section === "knowledge" ? " is-knowledge-page" : section === "memory" ? " is-memory-page" : section === "system_tools" ? " is-system-tools-page" : section === "mcp" ? " is-mcp-page" : ""}`}>
      {content}
      <div className="settings-screenreader-status" role="status" aria-live="polite">
        {saving ? t("settingsPage.savingStatus") : checking ? t("settingsPage.checkingStatus") : ""}
      </div>
    </section>;
  };

  return <main className={`settings-reference${section === "models" || section === "model_defaults" ? " is-model-settings-workspace" : ""}${section === "model_defaults" ? " is-default-model-workspace" : ""}`} aria-label={t("settingsPage.title")}>
    {settingsChange.dialog}
    <aside className="settings-reference-sidebar">
      <button className="settings-back-button" type="button" onClick={() => navigate(returnTo || CHAT_HOME_PATH)}>
        <ArrowLeftOutlined aria-hidden="true" />{t(returnTo ? "settingsPage.backToConversation" : "settingsPage.backToHome")}
      </button>
      <label className="settings-mobile-navigation">
        <span>{t("settingsPage.navAria")}</span>
        <select value={section} onChange={(event) => selectSection(event.target.value as SectionID)}>
          {navigationGroups.map((group) => (
            <optgroup key={group.title} label={group.title}>
              {group.items.map((item) => <option key={item.id} value={item.id}>{item.label}</option>)}
            </optgroup>
          ))}
        </select>
      </label>
      <div className="settings-reference-search">
        <Input
          prefix={<SearchOutlined />}
          value={keyword}
          onChange={(event: ChangeEvent<HTMLInputElement>) => setKeyword(event.target.value)}
          placeholder={t("settingsPage.searchPlaceholder")}
          aria-label={t("settingsPage.searchAria")}
          allowClear
        />
      </div>
      <nav className="settings-reference-nav" aria-label={t("settingsPage.navAria")}>
        {filteredGroups.map((group) => (
          <div className="settings-reference-nav-group" key={group.title}>
            <p>{group.title}</p>
            {group.items.map((item) => (
              <button
                key={item.id}
                type="button"
                className={section === item.id ? "is-active" : ""}
                aria-current={section === item.id ? "page" : undefined}
                onClick={() => selectSection(item.id)}
              >
                <span className="settings-reference-nav-icon">{item.icon}</span>
                <span>{item.label}</span>
                {item.status ? (
                  <em>{item.id === "developer" && !developerActive ? t("settingsPage.sectionStatus.notActivated") : item.status}</em>
                ) : null}
              </button>
            ))}
          </div>
        ))}
        {filteredGroups.length === 0 ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t("settingsPage.noMatch")} /> : null}
      </nav>
      <div className="settings-reference-sidebar-foot">
        <span>LazyAGI/LazyMind<br />{t("settingsPage.sidebarFoot")}</span>
        {appVersion && (
          <span className="settings-app-version" title={t("settingsPage.appVersion", { version: appVersion })} aria-label={t("settingsPage.appVersion", { version: appVersion })}>
            v{appVersion}
          </span>
        )}
      </div>
    </aside>
    <section className="settings-reference-content" aria-busy={loading}>
      <div className="settings-reference-scroll" {...overviewContent}>
        {loading ? (
          <div className="settings-reference-loading"><Skeleton active paragraph={{ rows: 12 }} /></div>
        ) : loadError ? (
          <div className="settings-reference-error">
            <Alert
              type="error"
              showIcon
              message={t("settingsPage.loadFailed")}
              description={t("settingsPage.loadFailedDesc")}
              action={<Button size="small" onClick={() => void refresh()}>{t("settingsPage.retry")}</Button>}
            />
          </div>
        ) : section === "overview" ? renderDashboard() : renderDetail()}
      </div>
    </section>
  </main>;
}

function CheckResults({ checks, onLocate }: { checks: SettingsCheckResult[]; onLocate: (section: SectionID) => void }) {
  const { t } = useTranslation();
  return (
    <section className="settings-check-results" role="status" aria-live="polite">
      <h2 data-overview-anchor="results">{t("settingsPage.lastCheck")}</h2>
      {checks.map((result) => (
        <div className="settings-check-result" key={result.id}>
          <span>{result.status === "attention" ? <WarningFilled /> : <CheckCircleFilled />}</span>
          <p>{result.message}</p>
          <Tag className={result.status === "attention" ? "settings-check-warning" : "settings-status-tag"}>
            {result.status === "passed"
              ? t("settingsPage.passed")
              : result.status === "attention"
                ? t("settingsPage.needsAttention")
                : t("settingsPage.needsManualVerify")}
          </Tag>
          <button type="button" onClick={() => onLocate(result.section as SectionID)}>{t("settingsPage.locate")}</button>
        </div>
      ))}
    </section>
  );
}
