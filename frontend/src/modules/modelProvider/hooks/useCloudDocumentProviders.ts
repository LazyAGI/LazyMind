import { useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { Form, message } from "antd";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import {
	getCloudSession,
	isCloudBusinessAvailable,
	LAZYMIND_CLOUD_SESSION_CHANGED_EVENT,
} from "@/runtime/cloud/session";
import { dataSourceCloudOauthApi } from "@/modules/dataSource/api/clients";
import type { CloudConnectionResponse } from "@/api/generated/auth-client";
import {
  loadFeishuAppSetup,
  loadFeishuAuthAccounts,
  type FeishuAccountFormValues,
  type FeishuAuthAccount,
} from "@/modules/dataSource/common/feishuAccounts";
import {
  FEISHU_DATA_SOURCE_OAUTH_CHANNEL,
  consumeCloudDataSourceOAuthResult,
  consumeFeishuDataSourceOAuthResult,
  type CloudDataSourceProvider,
  type FeishuDataSourceOAuthMessage,
} from "@/modules/dataSource/common/feishuOAuth";
import {
  createOAuthEngine,
  startFeishuCLISession,
} from "@/modules/dataSource/hooks/management/createOAuthEngine";
import type { ManagementContext } from "@/modules/dataSource/hooks/management/context";
import type { FeishuAppSetup, OAuthState, PendingOAuthAttempt } from "@/modules/dataSource/constants/types";
import { loadNotionAppSetup, persistNotionAppSetup } from "@/modules/dataSource/utils/notionSetup";
import { persistFeishuAppSetup } from "@/modules/dataSource/common/feishuAccounts";
import type { CloudSetupIntent } from "@/modules/dataSource/hooks/management/context";
import {
  getCloudConnectionItems,
  mapCloudConnectionToDataSourceConnection,
} from "@/modules/dataSource/mappers/dataSourceConnection";
import {
  CLOUD_DOCUMENTS_FEISHU_PATH,
  CLOUD_DOCUMENTS_GITHUB_PATH,
  CLOUD_DOCUMENTS_GOOGLE_DRIVE_PATH,
  CLOUD_DOCUMENTS_LOCAL_PATH,
  CLOUD_DOCUMENTS_MAIL_PATH,
  CLOUD_DOCUMENTS_WECHAT_OFFICIAL_ACCOUNT_PATH,
  CLOUD_DOCUMENTS_PATH,
} from "../utils/cloudDocumentUrls";
import { useLocalDataSourceSettings } from "./useLocalDataSourceSettings";
import { useGitHubConnections } from "./useGitHubConnections";
import { markCloudDocumentConnectionSuccess } from "../utils/cloudDocumentOnboarding";
import { isDesktopRuntime } from "@/runtime/mode";
import { WorkflowSessionApi } from "@/modules/chat/utils/request";
import {
  clearObsidianRoot,
  obsidianConfigStatus,
  restartRuntime,
  selectObsidianRoot,
  type DesktopObsidianConfig,
} from "@/runtime/desktopBridge";
import { setTransientRequestErrorsSuppressed } from "@/components/request";

const MAIL_PROVIDERS = ["gmailimap", "qqmail", "qqexmail", "netease163", "neteaseqiye"] as const;

export function useCloudDocumentProviders() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const localSettings = useLocalDataSourceSettings({ loadDirectories: false });
  const [feishuSetupForm] = Form.useForm<FeishuAccountFormValues>();
  const [feishuAuthAccounts, setFeishuAuthAccounts] = useState<FeishuAuthAccount[]>(() =>
    loadFeishuAuthAccounts(),
  );
  const [feishuAppSetup, setFeishuAppSetup] = useState<FeishuAppSetup | null>(() =>
    loadFeishuAppSetup(),
  );
  const [notionAppSetup, setNotionAppSetup] = useState<FeishuAppSetup | null>(() =>
    loadNotionAppSetup(),
  );
  const [githubAppSetup, setGitHubAppSetup] = useState<FeishuAppSetup | null>(null);
  const [, setFeishuSecretConfigured] = useState(() =>
    Boolean(loadFeishuAppSetup()?.appSecret.trim()),
  );
  const [, setNotionSecretConfigured] = useState(() =>
    Boolean(loadNotionAppSetup()?.appSecret.trim()),
  );
  const [githubSecretConfigured, setGitHubSecretConfigured] = useState(false);
  const [githubDialogOpen, setGitHubDialogOpen] = useState(false);
  const [githubDialogMode, setGitHubDialogMode] = useState<"quick" | "manual">("quick");
  const [notionOauthConnection, setNotionOauthConnection] =
    useState<ManagementContext["notionOauthConnection"]>(null);
  const [notionAuthAccounts, setNotionAuthAccounts] = useState<
    FeishuAuthAccount[]
  >([]);
  const [googleDriveConnection, setGoogleDriveConnection] =
    useState<ManagementContext["notionOauthConnection"]>(null);
  const [githubConnection, setGitHubConnection] =
    useState<ManagementContext["notionOauthConnection"]>(null);
  const github = useGitHubConnections((items) => {
    setGitHubConnection(previous => {
      const active = items.filter(item => item.status === "ACTIVE");
      const selected = active.find(item => item.connection_id === previous?.connectionId) || active[0];
      return selected ? mapCloudConnectionToDataSourceConnection(selected, "github") : null;
    });
  });
  const [wechatOfficialAccountConnections, setWechatOfficialAccountConnections] =
    useState<CloudConnectionResponse[]>([]);
  const [mailAccounts, setMailAccounts] = useState<string[]>([]);
  const [oauthConnection, setOauthConnection] = useState<ManagementContext["oauthConnection"]>(null);
  const [oauthState, setOauthState] = useState<OAuthState>("pending");
  const [connectionVerified, setConnectionVerified] = useState(false);
  const [cloudSetupProvider, setCloudSetupProvider] =
    useState<CloudDataSourceProvider>("feishu");
  const [feishuSetupModalOpen, setFeishuSetupModalOpen] = useState(false);
  const [feishuSetupIntent, setFeishuSetupIntent] = useState<CloudSetupIntent>(null);
  const [feishuSetupSubmitting, setFeishuSetupSubmitting] = useState(false);
  const [editingFeishuAccountId, setEditingFeishuAccountId] = useState<string | null>(null);
  const [oauthLoading, setOauthLoading] = useState(true);
	const [cloudManagedOAuthAvailable, setCloudManagedOAuthAvailable] = useState(false);
  const desktopRuntime = isDesktopRuntime();
  const [obsidianConfig, setObsidianConfig] = useState<DesktopObsidianConfig | null>(null);
  const [obsidianLoading, setObsidianLoading] = useState(false);
  const obsidianTransitionRef = useRef(false);
  const oauthAttemptRef = useRef<PendingOAuthAttempt | null>(null);
  const feishuAuthAccountsLoadedRef = useRef(false);
  const loading = localSettings.loading || oauthLoading;

  const refreshObsidianConfig = async () => {
    try {
      const [local, response] = await Promise.all([
        desktopRuntime ? obsidianConfigStatus() : Promise.resolve(null),
        WorkflowSessionApi().getObsidianPublicationStatus({ silentError: true }),
      ]);
      const status = response.data.data;
      if (!obsidianTransitionRef.current) {
        setObsidianConfig({ ...local, configured: status.vaults.length > 0, available: status.state === 'ready' });
      }
    } catch {
      if (!obsidianTransitionRef.current) setObsidianConfig(previous => ({ ...previous, configured: previous?.configured ?? false, available: false }));
    }
  };

  const isFeishuSetupReady = true;
  const isNotionSetupReady = true;
  const isGitHubSetupReady = Boolean(
    githubAppSetup?.appId.trim() &&
      (githubAppSetup?.appSecret.trim() || githubSecretConfigured),
  );
  const validFeishuAccounts = feishuAuthAccounts.filter(
    (account) =>
      account.status === "connected" && Boolean(account.connection?.connectionId),
  );
  const isFeishuAuthValid = validFeishuAccounts.length > 0;
  const isNotionAuthValid =
    notionOauthConnection?.status === "connected" &&
    Boolean(notionOauthConnection.connectionId);
  const isGoogleDriveAuthValid =
    googleDriveConnection?.status === "connected" &&
    Boolean(googleDriveConnection.connectionId);
  const isGitHubAuthValid =
    githubConnection?.status === "connected" &&
    Boolean(githubConnection.connectionId);
  const isWeChatOfficialAccountAuthValid = wechatOfficialAccountConnections.some(
    (connection) => connection.status.trim().toUpperCase() === "ACTIVE",
  );
  const isMailAuthValid = mailAccounts.length > 0;
  const ctx = {} as ManagementContext;
  Object.assign(ctx, {
    t,
    navigate,
    form: {} as ManagementContext["form"],
    feishuSetupForm,
    sources: [],
    setSources: () => undefined,
    activeView: "assets" as const,
    setActiveView: () => undefined,
    assetSearchValue: "",
    setAssetSearchValue: () => undefined,
    sourceListPage: 1,
    setSourceListPage: () => undefined,
    sourceListPageSize: 10,
    setSourceListPageSize: () => undefined,
    sourceListTotal: 0,
    setSourceListTotal: () => undefined,
    scanLoading: false,
    setScanLoading: () => undefined,
    wizardOpen: false,
    setWizardOpen: () => undefined,
    wizardStep: 0,
    setWizardStep: () => undefined,
    wizardMode: "create" as const,
    setWizardMode: () => undefined,
    selectedType: null,
    setSelectedType: () => undefined,
    editingId: null,
    setEditingId: () => undefined,
    wizardSaving: false,
    setWizardSaving: () => undefined,
    wizardSavingMode: null,
    setWizardSavingMode: () => undefined,
    createProviderModalOpen: false,
    setCreateProviderModalOpen: () => undefined,
    authSelectModalOpen: false,
    setAuthSelectModalOpen: () => undefined,
    cloudSetupProvider,
    setCloudSetupProvider,
    feishuSetupModalOpen,
    setFeishuSetupModalOpen,
    feishuSetupIntent,
    setFeishuSetupIntent,
    feishuSetupSubmitting,
    setFeishuSetupSubmitting,
    manualOauthModalOpen: false,
    setManualOauthModalOpen: () => undefined,
    manualOauthCallbackValue: "",
    setManualOauthCallbackValue: () => undefined,
    manualOauthSubmitting: false,
    setManualOauthSubmitting: () => undefined,
    oauthState,
    setOauthState,
    connectionVerified,
    setConnectionVerified,
    oauthConnection,
    setOauthConnection,
	cloudManagedOAuthAvailable,
    notionOauthConnection,
    setNotionOauthConnection,
    notionAuthAccounts,
    setNotionAuthAccounts,
    feishuAuthAccounts,
    setFeishuAuthAccounts,
    editingFeishuAccountId,
    setEditingFeishuAccountId,
    feishuAppSetup,
    setFeishuAppSetup,
    notionAppSetup,
    setNotionAppSetup,
    oauthAttemptRef,
    localScanChatEnabled: false,
    setLocalScanChatEnabled: () => undefined,
    localScanChatSaving: false,
    setLocalScanChatSaving: () => undefined,
    validatedAgentId: null,
    setValidatedAgentId: () => undefined,
    canCreateLocalSource: localSettings.canCreateLocalSource,
    scanAgents: [],
    isFeishuSetupReady,
    isNotionSetupReady,
    isFeishuAuthValid,
    isNotionAuthValid,
    sourceListRequestSeqRef: { current: 0 },
    feishuAuthAccountsLoadedRef,
    feishuTargetTreeData: [],
    resetLocalPathBrowseOptions: () => undefined,
    resetFeishuTargetBrowseOptions: () => undefined,
    refreshSources: async () => undefined,
    handleToggleLocalScanChat: async () => undefined,
  });
  Object.assign(ctx, createOAuthEngine(ctx));

  const refreshCloudAppCredential = async (
    provider: Extract<CloudDataSourceProvider, "feishu" | "notion" | "github">,
  ) => {
    try {
      const response =
        await dataSourceCloudOauthApi.getOauthAppCredentialsApiAuthserviceV1CloudProviderOauthAppCredentialsGet({
          provider,
        });
      const appId = (response.data.app_id || "").trim();
      const secretConfigured = Boolean(response.data.secret_configured);
      if (!appId || !secretConfigured) {
        return;
      }
      const setup = { appId, appSecret: "" };
      if (provider === "feishu") {
        setFeishuAppSetup((current) =>
          current?.appId === appId && current.appSecret.trim() ? current : setup,
        );
        setFeishuSecretConfigured(true);
      } else if (provider === "notion") {
        setNotionAppSetup((current) =>
          current?.appId === appId && current.appSecret.trim() ? current : setup,
        );
        setNotionSecretConfigured(true);
      } else {
        setGitHubAppSetup((current) =>
          current?.appId === appId && current.appSecret.trim() ? current : setup,
        );
        setGitHubSecretConfigured(true);
      }
    } catch (error) {
      console.error(`Failed to refresh ${provider} app credentials`, error);
    }
  };

  const refreshProviderConnection = async (
    provider: Extract<CloudDataSourceProvider, "github" | "googledrive">,
  ) => {
    if (provider === "github") {
      await github.refresh();
      return;
    }
    try {
      const response =
        await dataSourceCloudOauthApi.listConnectionsApiAuthserviceV1CloudConnectionsGet({
          provider,
          status: null,
        });
      const nextConnection = getCloudConnectionItems(response.data)
        .map((item) => mapCloudConnectionToDataSourceConnection(item, provider))
        .find(
          (connection) =>
            connection.status === "connected" && Boolean(connection.connectionId),
        ) || null;
      setGoogleDriveConnection(nextConnection);
    } catch {
      setGoogleDriveConnection(null);
    }
  };

  const refreshWeChatOfficialAccountConnections = async () => {
    try {
      const response =
        await dataSourceCloudOauthApi.listConnectionsApiAuthserviceV1CloudConnectionsGet({
          provider: "wechat",
          status: null,
        });
      setWechatOfficialAccountConnections(getCloudConnectionItems(response.data));
    } catch {
      setWechatOfficialAccountConnections([]);
    }
  };

  const refreshMailAccounts = async () => {
    try {
      const names: string[] = [];
      for (const provider of MAIL_PROVIDERS) {
        const response = await dataSourceCloudOauthApi.listConnectionsApiAuthserviceV1CloudConnectionsGet({
          provider,
          status: "ACTIVE",
        });
        const items = getCloudConnectionItems(response.data);
        for (const item of items) {
          const name = String(item.display_name || (item as { client_id?: string }).client_id || "").trim();
          if (name) {
            names.push(name);
          }
        }
      }
      setMailAccounts(names);
    } catch {
      setMailAccounts([]);
    }
  };

  const refreshPageData = async () => {
    setOauthLoading(true);
    try {
	  let managedAvailable = false;
	  try {
		managedAvailable = isCloudBusinessAvailable(await getCloudSession());
	  } catch {
		managedAvailable = false;
	  }
	  ctx.cloudManagedOAuthAvailable = managedAvailable;
	  setCloudManagedOAuthAvailable(managedAvailable);
      await Promise.all([
        refreshCloudAppCredential("feishu"),
        refreshCloudAppCredential("notion"),
        refreshCloudAppCredential("github"),
        ctx.refreshFeishuAuthAccounts(),
        ctx.refreshNotionAuthConnection(),
        refreshProviderConnection("github"),
        refreshProviderConnection("googledrive"),
        refreshWeChatOfficialAccountConnections(),
        refreshMailAccounts(),
        refreshObsidianConfig(),
      ]);
    } finally {
      setOauthLoading(false);
    }
  };
  const openCloudSetupModal = (
    provider: CloudDataSourceProvider,
    intent: CloudSetupIntent = "auth",
    account?: FeishuAuthAccount | null,
  ) => {
    if (provider === "github") {
      setGitHubDialogMode("manual");
      setGitHubDialogOpen(true);
    }
    const activeSetup =
      provider === "feishu"
        ? null
        : provider === "github"
          ? githubAppSetup
          : notionAppSetup;
    setCloudSetupProvider(provider);
    setFeishuSetupIntent(intent);
    setEditingFeishuAccountId(account?.id || null);
    feishuSetupForm.setFieldsValue({
      name: account?.name || "",
      appId: account?.appId || activeSetup?.appId || "",
      appSecret: account?.appSecret || activeSetup?.appSecret || "",
    });
    setFeishuSetupModalOpen(true);
  };

  const handleSaveFeishuSetup = async () => {
    if (feishuSetupSubmitting) {
      return;
    }

    setFeishuSetupSubmitting(true);
    try {
      const values = await feishuSetupForm.validateFields();
      const nextSetup: FeishuAppSetup = {
        appId: values.appId.trim(),
        appSecret: values.appSecret.trim(),
      };
      const provider = cloudSetupProvider;
      const shouldStartOAuth = feishuSetupIntent === "auth";
      const nextAccount =
        provider === "feishu" ? ctx.upsertFeishuAuthAccount(values, "waiting") : null;

      await ctx.saveCloudAppCredentials(provider, nextSetup);
      if (provider === "feishu") {
        persistFeishuAppSetup(nextSetup);
        setFeishuAppSetup(nextSetup);
        setFeishuSecretConfigured(true);
      } else if (provider === "notion") {
        persistNotionAppSetup(nextSetup);
        setNotionAppSetup(nextSetup);
        setNotionSecretConfigured(true);
      } else {
        setGitHubAppSetup(nextSetup);
        setGitHubSecretConfigured(true);
      }
      setFeishuSetupModalOpen(false);
      if (provider === "github") setGitHubDialogOpen(false);
      setFeishuSetupIntent(null);
      setEditingFeishuAccountId(null);
      message.success(
        provider === "feishu"
          ? t("modelProvider.cloudDocuments.feishuCredentialSaved")
          : provider === "github"
            ? t("modelProvider.cloudDocuments.githubCredentialSaved")
            : t("modelProvider.cloudDocuments.notionCredentialSaved"),
      );

      if (shouldStartOAuth) {
        await ctx.startCloudOAuth(provider, {
          setup: nextSetup,
          draftWizardOpen: false,
          draftSelectedType:
            provider === "feishu" || provider === "notion" ? provider : null,
          draftWizardStep: 0,
          previousState: "pending",
          previousVerified: false,
          previousConnection: null,
          accountId: nextAccount?.id,
          appId: nextSetup.appId,
        });
        if (provider === "notion") {
          void ctx.refreshNotionAuthConnection();
        } else if (provider === "github") {
          void refreshProviderConnection("github");
        } else {
          void ctx.refreshFeishuAuthAccounts();
        }
      }
    } finally {
      setFeishuSetupSubmitting(false);
    }
  };

  const refreshManagedAvailability = async () => {
    const available = isCloudBusinessAvailable(await getCloudSession().catch(() => null));
    ctx.cloudManagedOAuthAvailable = available;
    setCloudManagedOAuthAvailable(available);
    return available;
  };

  const handleManageFeishuAuth = async () => {
    if (isFeishuAuthValid) {
      navigate(CLOUD_DOCUMENTS_FEISHU_PATH);
      return;
    }
    if (!await refreshManagedAvailability()) {
      openCloudSetupModal("feishu", "auth");
      return;
    }
    return startFeishuCLISession(undefined, undefined, t)
      .then(async (connectionId) => {
        if (!connectionId) {
          message.error(t("modelProvider.cloudDocuments.feishuManagedAuthorizationFailed"));
          return;
        }
        await ctx.refreshFeishuAuthAccounts();
        markCloudDocumentConnectionSuccess("feishu");
      })
      .catch(() => {
        message.error(t("modelProvider.cloudDocuments.feishuManagedAuthorizationFailed"));
      });
  };

  const handleManageLocalSource = () => {
    navigate(CLOUD_DOCUMENTS_LOCAL_PATH);
  };

  const handleManageGoogleDrive = () => {
    navigate(CLOUD_DOCUMENTS_GOOGLE_DRIVE_PATH);
  };

  const handleManageMail = () => {
    navigate(CLOUD_DOCUMENTS_MAIL_PATH);
  };

  const handleManageWeChatOfficialAccount = () => {
    navigate(CLOUD_DOCUMENTS_WECHAT_OFFICIAL_ACCOUNT_PATH);
  };

  const handleOpenNotionSetup = async () => {
	if (!await refreshManagedAvailability()) {
	  openCloudSetupModal("notion", "auth");
	  return;
	}
    return ctx.startCloudOAuth("notion")
      .then((connected) => {
        if (!connected) {
          message.error(t("modelProvider.cloudDocuments.notionManagedAuthorizationFailed"));
        }
      })
      .catch(() => {
        message.error(t("modelProvider.cloudDocuments.notionManagedAuthorizationFailed"));
      });
  };

  const handleManageNotionAuth = () => {
    const connectionId = notionOauthConnection?.connectionId?.trim();
    if (!connectionId) {
      handleOpenNotionSetup();
      return;
    }
	if (notionOauthConnection?.connectionMethod !== "managed_oauth") {
	  const account = notionAuthAccounts.find(
		(item) => item.connection?.connectionId === connectionId,
	  );
	  openCloudSetupModal("notion", "auth", account);
	  return;
	}
	if (!cloudManagedOAuthAvailable) {
	  message.warning(t("admin.memoryCloudUploadLoginRequired"));
	  return;
	}
    void ctx.startCloudOAuth("notion", { reauthorizeConnectionId: connectionId })
      .then((connected) => {
        if (!connected) {
          message.error(t("modelProvider.cloudDocuments.notionManagedAuthorizationFailed"));
        }
      })
      .catch(() => {
        message.error(t("modelProvider.cloudDocuments.notionManagedAuthorizationFailed"));
      });
  };

  const handleOpenGitHubSetup = () => {
    setGitHubDialogMode("quick");
    setGitHubDialogOpen(true);
  };
  const handleManageGitHubAuth = () => navigate(CLOUD_DOCUMENTS_GITHUB_PATH);
  const handleReauthorizeGitHub = async (connection: CloudConnectionResponse) => {
    if (connection.token_source === "github_cli") {
      setGitHubDialogMode("quick");
      await github.start(connection.connection_id);
    } else {
      await ctx.startCloudOAuth("github", { reauthorizeConnectionId: connection.connection_id,
        draftWizardOpen: false, previousConnection: mapCloudConnectionToDataSourceConnection(connection, "github") });
    }
  };

  const handleManageObsidian = async (onSelectionAccepted?: () => void) => {
    if (obsidianLoading || obsidianTransitionRef.current) {
      return;
    }
    obsidianTransitionRef.current = true;
    setTransientRequestErrorsSuppressed(true);
    try {
      const nextConfig = await selectObsidianRoot();
      if (nextConfig?.canceled || !nextConfig) {
        return;
      }

      flushSync(() => {
        onSelectionAccepted?.();
        setObsidianLoading(true);
      });
      await new Promise<void>((resolve) => {
        window.requestAnimationFrame(() => window.setTimeout(resolve, 0));
      });
      const restartResult = await restartRuntime();
      if (!restartResult.ok) {
        throw restartResult.error || new Error("Failed to restart the Desktop runtime");
      }
      const status = (await WorkflowSessionApi().getObsidianPublicationStatus({ silentError: true })).data.data;
      setObsidianConfig({ ...nextConfig, configured: status.vaults.length > 0, available: status.state === 'ready' });
      if (status.state !== 'ready') throw new Error('Obsidian vault is not writable');
      message.success(t("modelProvider.cloudDocuments.obsidianConnected"));
    } catch {
      message.error(t("modelProvider.cloudDocuments.obsidianConnectFailed"));
    } finally {
      setTransientRequestErrorsSuppressed(false);
      setObsidianLoading(false);
      obsidianTransitionRef.current = false;
    }
  };

  const handleDisconnectObsidian = async () => {
    if (obsidianLoading || obsidianTransitionRef.current) {
      return;
    }
    obsidianTransitionRef.current = true;
    setObsidianLoading(true);
    setTransientRequestErrorsSuppressed(true);
    try {
      const nextConfig = await clearObsidianRoot();
      setObsidianConfig(nextConfig);
      if (nextConfig) {
        message.success(t("modelProvider.cloudDocuments.obsidianDisconnected"));
      }
    } catch {
      message.error(t("modelProvider.cloudDocuments.obsidianDisconnectFailed"));
    } finally {
      setTransientRequestErrorsSuppressed(false);
      setObsidianLoading(false);
      obsidianTransitionRef.current = false;
    }
  };

  useEffect(() => {
    void refreshPageData();
	window.addEventListener(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, refreshPageData);

    const storedResult = consumeFeishuDataSourceOAuthResult();
    if (storedResult) {
      window.setTimeout(() => {
        if (storedResult.status === "success") {
          markCloudDocumentConnectionSuccess(storedResult.connection.provider);
        }
        ctx.applyOauthResult(storedResult);
      }, 0);
    }

    const storedNotionResult = consumeCloudDataSourceOAuthResult("notion");
    if (storedNotionResult) {
      window.setTimeout(() => {
        if (storedNotionResult.status === "success") {
          markCloudDocumentConnectionSuccess(storedNotionResult.connection.provider);
        }
        ctx.applyOauthResult(storedNotionResult);
      }, 0);
    }

    const storedGitHubResult = consumeCloudDataSourceOAuthResult("github");
    if (storedGitHubResult) {
      window.setTimeout(() => {
        if (storedGitHubResult.status === "success") {
          setGitHubConnection(storedGitHubResult.connection);
          void github.refresh();
          markCloudDocumentConnectionSuccess("github");
        }
        ctx.applyOauthResult(storedGitHubResult);
      }, 0);
    }

    const handleMessage = (event: MessageEvent<FeishuDataSourceOAuthMessage>) => {
      if (event.origin !== window.location.origin) {
        return;
      }
      if (!event.data || event.data.channel !== FEISHU_DATA_SOURCE_OAUTH_CHANNEL) {
        return;
      }
      if (event.data.status === "success") {
        if (event.data.connection.provider === "github") {
          setGitHubConnection(event.data.connection);
          void github.refresh();
        }
        markCloudDocumentConnectionSuccess(event.data.connection.provider);
      }
      ctx.applyOauthResult(event.data);
    };

    window.addEventListener("message", handleMessage);

    return () => {
	  window.removeEventListener(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, refreshPageData);
      window.removeEventListener("message", handleMessage);
      ctx.clearOauthAttempt();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return {
    t,
    loading,
    feishuSetupForm,
    cloudSetupProvider,
    feishuSetupModalOpen,
    setFeishuSetupModalOpen,
    feishuSetupIntent,
    setFeishuSetupIntent,
    feishuSetupSubmitting,
    canCreateLocalSource: localSettings.canCreateLocalSource,
    localSourceCount: localSettings.localSourceCount,
    isFeishuAuthValid,
    isNotionAuthValid,
    isGitHubAuthValid,
    isGoogleDriveAuthValid,
    isWeChatOfficialAccountAuthValid,
    hasWeChatOfficialAccount: wechatOfficialAccountConnections.length > 0,
    isMailAuthValid,
    isFeishuSetupReady,
    isNotionSetupReady,
    isGitHubSetupReady,
    validFeishuAccounts,
    notionOauthConnection,
    githubConnection,
    github,
    githubDialogOpen,
    setGitHubDialogOpen,
    githubDialogMode,
    setGitHubDialogMode,
    handleManageGitHubAuth,
    handleReauthorizeGitHub,
    googleDriveConnection,
    mailAccounts,
    handleManageFeishuAuth,
    handleManageLocalSource,
    handleManageGoogleDrive,
    handleManageMail,
    handleManageWeChatOfficialAccount,
    handleManageNotionAuth,
    handleOpenNotionSetup,
    handleOpenGitHubSetup,
    openCloudSetupModal,
    handleSaveFeishuSetup,
    refreshPageData,
    cloudDocumentsPath: CLOUD_DOCUMENTS_PATH,
    isDesktopRuntime: desktopRuntime,
    obsidianConfig,
    obsidianLoading,
    handleManageObsidian,
    handleDisconnectObsidian,
  };
}

export type CloudDocumentProvidersVm = ReturnType<typeof useCloudDocumentProviders>;
