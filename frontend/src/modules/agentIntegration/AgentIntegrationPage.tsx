import { externalLinkProps } from '@/runtime/externalNavigation';
import { useSettingsDraft } from "@/modules/settings/SettingsNavigationGuard";
import { executorUnavailableReason, notifyChatExecutorsChanged } from "@/modules/chat/hooks/useChatExecutors";
import { useCallback, useEffect, useRef, useState, type ChangeEvent, type ReactNode } from "react";
import { Alert, Button, Card, Input, Modal, Popover, Space, Switch, Tag, Tooltip, Typography, message } from "antd";
import {
  CheckCircleOutlined,
  DownOutlined,
  FolderOpenOutlined,
  InfoCircleFilled,
  LinkOutlined,
  LoginOutlined,
  QuestionCircleOutlined,
  ReloadOutlined,
  WarningOutlined,
} from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  ASSISTANT_BRIDGE_AMBIGUOUS,
  ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH,
  ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN,
  ASSISTANT_BRIDGE_IDENTITY_CHANGED,
  ASSISTANT_BRIDGE_SESSION_UNVERIFIED,
  ASSISTANT_BRIDGE_PLATFORM_MISMATCH,
  ASSISTANT_BRIDGE_VERSION_MISMATCH,
  retryAssistantBridgeDiscovery,
} from "@/runtime/assistantSession";
import {
  agentIntegrationAction,
  agentIntegrationStatuses,
  agentExecutableBindings,
  bindAgentExecutable,
  clearAgentExecutable,
  executorIntegrationAction,
  executorIntegrationPolicies,
  getDesktopPlatform,
  selectExecutable,
  type DesktopAgent,
  type DesktopAgentBindingTarget,
  type DesktopAgentIntegrationAction,
  type DesktopAgentIntegrationStatus,
  type DesktopExecutorPolicy,
  type DesktopExecutorPolicyAction,
  type DesktopExecutorProvider,
} from "@/runtime/desktopBridge";
import {
  ConversationSettingsApi,
  type ChatExecutorDescriptor,
} from "@/modules/chat/utils/request";
import "./index.scss";
import ExternalCapabilityAccess from "./ExternalCapabilityAccess";
import WorkBuddyInstallationGuide from "./WorkBuddyInstallationGuide";
import DSHInstallationGuide from "./DSHInstallationGuide";
import RepairRequestCopy from "./RepairRequestCopy";
import { isDisconnectPending, requiresAgentQuit } from "./agentActions";
import { dshErrorMessage } from "./dshConnection";
import { agentConnectionReady, agentConnectionStatusKey } from "./agentConnection";
import { codexErrorMessage } from "./codexErrors";
import { workbuddyErrorMessage } from "./workbuddyErrors";
import { AGENTS, type AgentDefinition } from "./catalog";

const EXECUTOR_SYNC_ATTEMPTS = 6;
const EXECUTOR_SYNC_DELAY_MS = 500;
const EXTERNAL_CONFIGURATION_RECHECK_DELAYS_MS = [1_500, 4_000, 10_000];
const LOGIN_RECHECK_DELAYS_MS = [1_000, 2_500, 5_000, 10_000];
const BRIDGE_RETRY_DELAY_MS = 250;
const READ_DEADLINES_MS = { agents: 35_000, policies: 17_000, bindings: 17_000, executors: 10_000 };
const BRIDGE_FAILURE_MESSAGES: Record<string, string> = {
  [ASSISTANT_BRIDGE_AMBIGUOUS]: "bridgeAmbiguous",
  [ASSISTANT_BRIDGE_DEPLOYMENT_MISMATCH]: "bridgeDeploymentMismatch",
  [ASSISTANT_BRIDGE_DEPLOYMENT_UNKNOWN]: "bridgeDeploymentUnknown",
  [ASSISTANT_BRIDGE_PLATFORM_MISMATCH]: "bridgePlatformMismatch",
  [ASSISTANT_BRIDGE_VERSION_MISMATCH]: "bridgeVersionMismatch",
  [ASSISTANT_BRIDGE_IDENTITY_CHANGED]: "bridgeIdentityChanged",
  [ASSISTANT_BRIDGE_SESSION_UNVERIFIED]: "bridgeSessionUnverified",
  agent_status_timeout: "statusTimedOut",
  unavailable: "bridgeUnavailable",
};

type ReadKind = keyof typeof READ_DEADLINES_MS;
type ReadResult<T> = { ok: true; data: T } | { ok: false; reason?: string };
type RefreshOptions = {
  background?: boolean;
  installations?: boolean;
  settings?: boolean;
  agents?: boolean;
  executorChange?: { provider: DesktopExecutorProvider; enabled: boolean };
};
type ReadFlight = { controller: AbortController; request: Promise<void>; installations: boolean };

type StatusMap = Partial<Record<DesktopAgent, DesktopAgentIntegrationStatus>>;
type ExecutorPolicyMap = Partial<Record<DesktopExecutorProvider, DesktopExecutorPolicy>>;
type BindingMap = Partial<Record<DesktopAgentBindingTarget, string>>;

function unavailableInspections(current: StatusMap): StatusMap {
  return Object.fromEntries(Object.entries(current).map(([agent, status]) => [agent, {
    ...status, inspection_unavailable: true, connection: undefined,
  }]));
}

function queryWithDeadline<T>(kind: ReadKind, controller: AbortController, read: () => Promise<ReadResult<T>>): Promise<ReadResult<T>> {
  const start = performance.now();
  let timer: number;
  const deadline = new Promise<ReadResult<T>>(resolve => {
    controller.signal.addEventListener("abort", () => resolve({ ok: false, reason: "cancelled" }), { once: true });
    timer = window.setTimeout(() => {
      resolve({ ok: false, reason: kind === "agents" ? "agent_status_timeout" : "timeout" });
      controller.abort();
    }, READ_DEADLINES_MS[kind]);
  });
  return Promise.race([deadline, Promise.resolve().then((): ReadResult<T> | Promise<ReadResult<T>> =>
    controller.signal.aborted ? { ok: false, reason: "cancelled" } : read())
    .catch((): ReadResult<T> => ({ ok: false, reason: "failed" }))]).then(result => {
    const name = `Assistant Bridge page ${kind}`;
    performance.clearMeasures(name);
    performance.measure(name, {
      start,
      detail: { result: result.ok ? "ok" : result.reason || "failed" },
    });
    return result;
  }).finally(() => window.clearTimeout(timer));
}

function executorRuntimeState(
  agent: AgentDefinition,
  status: ChatExecutorDescriptor | undefined,
  policy: DesktopExecutorPolicy | undefined,
  mcpStatus: DesktopAgentIntegrationStatus | undefined,
) {
  const enabled = policy?.enabled ?? false;
  const hostOnline = Boolean(status?.host_online);
  const hostInstalled = Boolean(status?.installed);
  const hostAvailable = Boolean(status?.available);
  const dshExecutor = agent.id === "deepseek-harness";
  const installed = dshExecutor ? hostInstalled : policy?.installed ?? hostInstalled;
  const ready = dshExecutor
    ? Boolean(policy && agentConnectionReady(mcpStatus) && (hostAvailable ||
      status?.unavailable_reason_code === "not_activated" || status?.unavailable_reason === "Disabled in LazyMind settings"))
    : policy?.ready ?? hostAvailable;
  const hostSynchronized = hostOnline && hostInstalled && (!enabled || hostAvailable);
  return {
    enabled, installed, ready, hostOnline, hostSynchronized,
    prepared: installed && ready && hostSynchronized,
  };
}

export default function AgentIntegrationPage({ agentId }: { agentId?: string | null }) {
  const { t } = useTranslation();
  const targetAgent = AGENTS.find((agent) => agent.id === agentId)?.id;
  const [statuses, setStatuses] = useState<StatusMap>({});
  const [executors, setExecutors] = useState<ChatExecutorDescriptor[]>([]);
  const [executorPolicies, setExecutorPolicies] = useState<ExecutorPolicyMap>({});
  const [bindings, setBindings] = useState<BindingMap>({});
  const [expandedAgents, setExpandedAgents] = useState<Set<DesktopAgent>>(() => new Set([targetAgent ?? "codex"]));
  useEffect(() => {
    if (!targetAgent) return;
    setExpandedAgents((current) => current.has(targetAgent) ? current : new Set([...current, targetAgent]));
    const toggle = document.getElementById(`agent-integration-toggle-${targetAgent}`);
    toggle?.focus({ preventScroll: true });
    toggle?.scrollIntoView?.({ block: "nearest" });
  }, [targetAgent]);
  const [refreshing, setRefreshing] = useState(false);
  const [readResults, setReadResults] = useState<Partial<Record<ReadKind, string>>>({});
  const [action, setAction] = useState("");
  const activeAction = useRef("");
  const [error, setError] = useState("");
  const [manualBindingTarget, setManualBindingTarget] = useState<DesktopAgentBindingTarget | null>(null);
  const [manualBindingPath, setManualBindingPath] = useState("");
  const [workBuddyGuide, setWorkBuddyGuide] = useState<"check" | "connect" | null>(null);
  const [codexGuideOpen, setCodexGuideOpen] = useState(false);
  const [dshGuide, setDSHGuide] = useState<"check" | "connect" | null>(null);
  const openInstallationGuide = (agent: DesktopAgent, reconnect = false) => {
    if (agent === "deepseek-harness") setDSHGuide(reconnect ? "connect" : "check");
    else if (agent === "codex") setCodexGuideOpen(true);
    else if (agent === "workbuddy") setWorkBuddyGuide("check");
  };
  const confirmBindingClose = useSettingsDraft({
    dirty: manualBindingTarget !== null && manualBindingPath !== "",
    saving: Boolean(manualBindingTarget && action === `binding:${manualBindingTarget}`),
    discard: () => setManualBindingPath(""),
  });
  const [externalConfigurationAgent, setExternalConfigurationAgent] = useState<DesktopAgent | null>(null);
  const [pendingLoginAgent, setPendingLoginAgent] = useState<DesktopAgent | null>(null);
  const runningLoginAgent = Object.values(statuses).find((status) => status.login?.state === "running")?.agent;
  const statusDeadlineReached = useRef(false);
  const mounted = useRef(false);
  const reads = useRef(new Map<ReadKind, ReadFlight>());
  const manualRefresh = useRef<Promise<void>>();
  const confirmAgentTimer = useRef<number>();
  const lastReadResults = useRef<Partial<Record<ReadKind, string>>>({});

  const refresh = useCallback((options: RefreshOptions = {}) => {
    if (!mounted.current || activeAction.current) return Promise.resolve();
    const { installations = false, settings = true, agents = true, executorChange, background } = options;
    const read = <T,>(
      kind: ReadKind,
      request: (signal: AbortSignal, publish: (data: T) => void) => Promise<ReadResult<T>>,
      update: (result: ReadResult<T>) => void,
    ) => {
      const existing = reads.current.get(kind);
      const detectInstallations = kind === "agents" && installations;
      if (existing && (!detectInstallations || existing.installations)) return existing.request;
      existing?.controller.abort();
      const controller = new AbortController();
      const isCurrent = () => reads.current.get(kind) === flight;
      const publish = (data: T) => { if (isCurrent()) update({ ok: true, data }); };
      const pending = queryWithDeadline(kind, controller, () => request(controller.signal, publish)).then(result => {
        if (!isCurrent()) return;
        const reason = result.ok ? "ok" : result.reason || "failed";
        lastReadResults.current = { ...lastReadResults.current, [kind]: reason };
        setReadResults(lastReadResults.current);
        update(result);
      }).finally(() => {
        if (isCurrent()) reads.current.delete(kind);
      });
      const flight = { controller, request: pending, installations: detectInstallations };
      reads.current.set(kind, flight);
      return pending;
    };

    const requests: Promise<void>[] = [];
    if (agents && !statusDeadlineReached.current) {
      requests.push(read<StatusMap>("agents", async signal => {
        const result = await agentIntegrationStatuses(installations);
        if (result.ok || (result.reason !== "unavailable" && !(background && result.reason === "agent_status_timeout"))) return result;
        await new Promise(resolve => window.setTimeout(resolve, BRIDGE_RETRY_DELAY_MS));
        return signal.aborted ? result : agentIntegrationStatuses(installations);
      }, result => {
        statusDeadlineReached.current = !result.ok && result.reason === "agent_status_timeout";
        if (result.ok) setStatuses(result.data);
        else setStatuses(unavailableInspections);
      }));
    }

    if (settings || lastReadResults.current.policies !== "ok") {
      requests.push(read<ExecutorPolicyMap>("policies", executorIntegrationPolicies, result => {
        setExecutorPolicies(result.ok ? result.data : {});
      }));
    }
    if (settings || lastReadResults.current.bindings !== "ok") {
      requests.push(read<BindingMap>("bindings", agentExecutableBindings, result => {
        setBindings(result.ok ? result.data : {});
      }));
    }
    requests.push(read<ChatExecutorDescriptor[]>("executors", async (signal, publish) => {
      let values: ChatExecutorDescriptor[] = [];
      for (let attempt = 0; attempt < EXECUTOR_SYNC_ATTEMPTS; attempt += 1) {
        const response = await ConversationSettingsApi().listChatExecutors({ signal, silentError: true });
        values = response.data.data?.executors ?? [];
        publish(values);
        if (!executorChange) break;
        const target = values.find(executor => executor.id === executorChange.provider);
        if (target?.host_online && target.available === executorChange.enabled) break;
        if (attempt + 1 < EXECUTOR_SYNC_ATTEMPTS) {
          await new Promise(resolve => window.setTimeout(resolve, EXECUTOR_SYNC_DELAY_MS));
          if (signal.aborted) break;
        }
      }
      return { ok: true, data: values };
    }, result => setExecutors(result.ok ? result.data : [])));
    return Promise.all(requests).then(() => {});
  }, []);

  const cancelReads = useCallback(() => {
    for (const read of reads.current.values()) read.controller.abort();
    reads.current.clear();
    manualRefresh.current = undefined;
    window.clearTimeout(confirmAgentTimer.current);
  }, []);

  const invalidateRefresh = () => {
    cancelReads();
    setRefreshing(false);
  };

  const requestManualRefresh = (installations: boolean) => {
    if (manualRefresh.current || activeAction.current) return;
    retryAssistantBridgeDiscovery();
    statusDeadlineReached.current = false;
    setError("");
    setRefreshing(true);
    const pending = refresh({ installations });
    manualRefresh.current = pending;
    void pending.finally(() => {
      if (manualRefresh.current !== pending) return;
      manualRefresh.current = undefined;
      setRefreshing(false);
    });
  };

  useEffect(() => {
    mounted.current = true;
    void refresh();
    const check = (settings = false) => {
      if (document.visibilityState === "visible") void refresh({ settings, background: true });
    };
    const timer = window.setInterval(() => check(), 5000);
    const onFocus = () => check(true);
    window.addEventListener("focus", onFocus);
    document.addEventListener("visibilitychange", onFocus);
    return () => {
      mounted.current = false;
      cancelReads();
      window.clearInterval(timer);
      window.removeEventListener("focus", onFocus);
      document.removeEventListener("visibilitychange", onFocus);
    };
  }, [cancelReads, refresh]);

  useEffect(() => {
    const loginAgent = pendingLoginAgent || runningLoginAgent;
    const pendingAgent = loginAgent || externalConfigurationAgent;
    if (!pendingAgent) return undefined;
    const refreshAfterExternalAction = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    window.addEventListener("focus", refreshAfterExternalAction);
    document.addEventListener("visibilitychange", refreshAfterExternalAction);
    let stopped = false;
    let loginTimer: number | undefined;
    let loginAttempt = 0;
    const pollLogin = async () => {
      await refresh();
      if (!stopped && !statusDeadlineReached.current) {
        loginAttempt = Math.min(loginAttempt + 1, LOGIN_RECHECK_DELAYS_MS.length - 1);
        loginTimer = window.setTimeout(() => void pollLogin(), LOGIN_RECHECK_DELAYS_MS[loginAttempt]);
      }
    };
    const timers = loginAgent ? [] : EXTERNAL_CONFIGURATION_RECHECK_DELAYS_MS.map((delay) =>
      window.setTimeout(() => void refresh(), delay));
    if (loginAgent) {
      loginTimer = window.setTimeout(() => void pollLogin(), LOGIN_RECHECK_DELAYS_MS[0]);
    }
    return () => {
      stopped = true;
      window.clearTimeout(loginTimer);
      window.removeEventListener("focus", refreshAfterExternalAction);
      document.removeEventListener("visibilitychange", refreshAfterExternalAction);
      timers.forEach((timer) => window.clearTimeout(timer));
    };
  }, [externalConfigurationAgent, pendingLoginAgent, runningLoginAgent, refresh]);

  useEffect(() => {
    if (externalConfigurationAgent && statuses[externalConfigurationAgent] &&
      statuses[externalConfigurationAgent]?.state !== "action_required") {
      setExternalConfigurationAgent(null);
    }
  }, [externalConfigurationAgent, statuses]);

  useEffect(() => {
    if (!pendingLoginAgent) return;
    const login = statuses[pendingLoginAgent]?.login;
    const policy = executorPolicies[pendingLoginAgent as DesktopExecutorProvider];
    const executor = executors.find((item) => item.id === pendingLoginAgent);
    if (login ? login.state !== "running" : policy?.ready && executor?.host_online && (!policy.enabled || executor.available)) {
      setPendingLoginAgent(null);
    }
  }, [statuses, executors, executorPolicies, pendingLoginAgent]);

  const beginAction = (key: string) => {
    if (activeAction.current) return false;
    activeAction.current = key;
    invalidateRefresh();
    setAction(key);
    setError("");
    statusDeadlineReached.current = false;
    return true;
  };

  const endAction = () => {
    activeAction.current = "";
    setAction("");
  };

  const runAction = async (agent: DesktopAgent, nextAction: DesktopAgentIntegrationAction, restartConfirmed = false) => {
    const status = statuses[agent];
    const retryPendingDisconnect = nextAction === "disconnect" && (isDisconnectPending(status) || requiresAgentQuit(status));
    const executorLogin = nextAction === "login" && Boolean(executorPolicies[agent as DesktopExecutorProvider]?.installed);
    if (!retryPendingDisconnect && !executorLogin && (!status || status.inspection_unavailable)) return;
    if (["workbuddy", "codex", "deepseek-harness"].includes(agent) && nextAction === "connect" && !restartConfirmed) {
      if (agent === "workbuddy" && canSwitchDeployment(statuses.workbuddy)) setWorkBuddyGuide("connect");
      else openInstallationGuide(agent, true);
      return;
    }
    const key = `${agent}:${nextAction}`;
    if (!beginAction(key)) return;
    const failureMessage = nextAction === "login"
      ? t("agentIntegration.loginStates.failed")
      : t(`agentIntegration.setupFeedback.${nextAction === "disconnect" ? "disableFailed" : "enableFailed"}`);
    let updated: DesktopAgentIntegrationStatus | undefined;
    try {
      const result = await agentIntegrationAction(agent, nextAction);
      if (!result.ok) {
        const reason = BRIDGE_FAILURE_MESSAGES[result.reason];
        throw new Error(reason ? t(`agentIntegration.${reason}`) : failureMessage);
      }
      updated = result.data;
      setStatuses((current) => ({ ...current, [agent]: result.data }));
      if (!requiresAgentQuit(result.data) && nextAction === "disconnect" && !result.data.can_disconnect && !["enabled", "error", "conflict"].includes(result.data.state)) {
        message.success(t("agentIntegration.disconnectSuccess", { agent: result.data.display_name }));
      } else if (nextAction === "login") {
        const definition = AGENTS.find((item) => item.id === agent);
        const executorName = definition?.executorName || result.data.display_name;
        if (!result.data.login || result.data.login.state === "running") {
          message.info(t(definition?.executorLoginMode === "interactive"
            ? "agentIntegration.interactiveLoginStarted"
            : "agentIntegration.loginStarted", { agent: executorName }));
          setPendingLoginAgent(agent);
        }
      } else if (result.data.state === "enabled" && !["workbuddy", "codex", "deepseek-harness"].includes(agent)) {
        message.success(t("agentIntegration.enableSuccess", { agent: result.data.display_name }));
      }
      return result.data;
    } catch (cause) {
      const detail = cause instanceof Error ? cause : new Error(failureMessage);
      setError(detail.message);
      if (restartConfirmed) throw detail;
    } finally {
      endAction();
      if (!updated) void refresh();
      else if (mounted.current) {
        void refresh({ agents: false });
        if (nextAction !== "login" && !requiresAgentQuit(updated) && !isDisconnectPending(updated)) {
          confirmAgentTimer.current = window.setTimeout(() => void refresh({ settings: false }), EXECUTOR_SYNC_DELAY_MS);
        }
      }
    }
  };

  const runExecutorAction = async (provider: DesktopExecutorProvider, nextAction: DesktopExecutorPolicyAction) => {
    const key = `executor:${provider}:${nextAction}`;
    if (!executorPolicies[provider] || !beginAction(key)) return;
    let executorChange: RefreshOptions["executorChange"];
    try {
      const result = await executorIntegrationAction(provider, nextAction);
      if (!result.ok) throw new Error(result.reason);
      setExecutorPolicies((current) => ({ ...current, [provider]: result.data }));
      const agentName = AGENTS.find((agent) => agent.id === provider)?.executorName || provider;
      message.success(t(nextAction === "enable"
        ? "agentIntegration.executorEnableSuccess"
        : "agentIntegration.executorDisableSuccess", { agent: agentName }));
      executorChange = { provider, enabled: nextAction === "enable" };
      notifyChatExecutorsChanged();
    } catch {
      setError(t(`agentIntegration.setupFeedback.${nextAction === "disable" ? "disableFailed" : "enableFailed"}`));
    } finally {
      endAction();
      void refresh({ executorChange });
    }
  };

  const saveBinding = async (target: DesktopAgentBindingTarget, path?: string) => {
    if (lastReadResults.current.bindings !== "ok" || !beginAction(`binding:${target}`)) return;
    try {
      const result = path === undefined
        ? await clearAgentExecutable(target)
        : await bindAgentExecutable(target, path);
      if (!result.ok) throw result.error instanceof Error ? result.error : new Error(result.reason);
      message.success(t(path === undefined
        ? "agentIntegration.executableBindingCleared"
        : "agentIntegration.executableBindingSaved"));
      setManualBindingTarget(null);
      setManualBindingPath("");
      setPendingLoginAgent((current) => current && (target.startsWith(`${current}-`) ||
        (current === "workbuddy" && target === "codebuddy-cli")) ? null : current);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t("agentIntegration.operationFailed"));
    } finally {
      endAction();
      void refresh();
    }
  };

  const runBindingAction = async (target: DesktopAgentBindingTarget, clear: boolean) => {
    if (clear) {
      await saveBinding(target);
      return;
    }
    if (!getDesktopPlatform()) {
      setManualBindingTarget(target);
      setManualBindingPath("");
      return;
    }
    const path = await selectExecutable(target);
    if (path) await saveBinding(target, path);
  };

  const readMessages = Object.entries(readResults).flatMap(([kind, reason]) => {
    if (reason === "ok") return [];
    const specific = kind !== "executors" ? BRIDGE_FAILURE_MESSAGES[reason] : undefined;
    return [t(`agentIntegration.${specific ?? `readUnavailable.${kind}`}`)];
  });
  const feedback = [...new Set([...readMessages, ...(error ? [error] : [])])];

  return (
    <div className="agent-integration-page">
      <div className="agent-integration-header">
        <div>
          <Typography.Title level={2}>{t("agentIntegration.title")}</Typography.Title>
          <Typography.Paragraph type="secondary">{t("agentIntegration.mergedDescription")}</Typography.Paragraph>
        </div>
        <Button
          icon={<ReloadOutlined />}
          onClick={() => requestManualRefresh(false)}
          loading={refreshing}
          disabled={Boolean(action) || refreshing}
        >
          {t("common.refresh")}
        </Button>
      </div>

      {feedback.length > 0 && (
        <Alert
          type="error"
          showIcon
          message={t("agentIntegration.operationFailed")}
          description={(
            <div className="agent-integration-error">
              {feedback.map(item => <div key={item}>{item}</div>)}
            </div>
          )}
        />
      )}

      <section className="agent-integration-section">
        <div className="agent-integration-grid">
          {[0, 1].map((column) => (
            <div className="agent-integration-column" key={column}>
              {AGENTS.filter((_, index) => index % 2 === column).map((agent) => (
                <AgentCard
                  key={agent.id}
                  agent={agent}
                  mcpStatus={statuses[agent.id]}
                  executorStatus={executors.find((item) => item.id === agent.id)}
                  executorPolicy={executorPolicies[agent.id as DesktopExecutorProvider]}
                  readResults={readResults}
                  expanded={expandedAgents.has(agent.id)}
                  busyAction={action}
                  refreshing={refreshing}
                  bindings={bindings}
                  onToggle={() => setExpandedAgents((current) => {
                    const next = new Set(current);
                    if (next.has(agent.id)) next.delete(agent.id);
                    else next.add(agent.id);
                    return next;
                  })}
                  onMCPAction={async (agent, operation) => { await runAction(agent, operation); }}
                  onOpenInstallationGuide={(reconnect) => openInstallationGuide(agent.id, reconnect)}
                  onExecutorAction={runExecutorAction}
                  onBindingAction={runBindingAction}
                  onExternalConfigurationStarted={(target) => {
                    setExternalConfigurationAgent(target);
                    if (target === "workbuddy") setPendingLoginAgent(target);
                  }}
                  onRefresh={() => requestManualRefresh(true)}
                  t={t}
                />
              ))}
            </div>
          ))}
        </div>
      </section>
      <ExternalCapabilityAccess />
      {dshGuide && <DSHInstallationGuide
        status={statuses["deepseek-harness"]}
        startWithConnect={dshGuide === "connect"}
        onConnect={() => runAction("deepseek-harness", "connect", true)}
        onStatus={(status) => setStatuses(current => ({ ...current, "deepseek-harness": status }))}
        onClose={() => setDSHGuide(null)}
      />}
      {codexGuideOpen && <WorkBuddyInstallationGuide
        agent="codex"
        status={statuses.codex}
        onConnect={() => runAction("codex", "connect", true)}
        onStatus={(status) => setStatuses(current => ({ ...current, codex: status }))}
        onClose={() => setCodexGuideOpen(false)}
      />}
      {workBuddyGuide && <WorkBuddyInstallationGuide
        status={statuses.workbuddy}
        startWithConnect={workBuddyGuide === "connect"}
        onConnect={() => runAction("workbuddy", "connect", true)}
        onLogin={() => runAction("workbuddy", "login")}
        onStatus={(status) => setStatuses(current => ({ ...current, workbuddy: status }))}
        onClose={() => setWorkBuddyGuide(null)}
      />}
      <Modal
        open={manualBindingTarget !== null}
        title={t("agentIntegration.executablePathTitle")}
        okText={t("common.save")}
        cancelText={t("common.cancel")}
        confirmLoading={Boolean(manualBindingTarget && action === `binding:${manualBindingTarget}`)}
        okButtonProps={{ disabled: manualBindingPath.trim() === "" }}
        onCancel={() => confirmBindingClose(() => {
          setManualBindingTarget(null);
          setManualBindingPath("");
        })}
        onOk={() => {
          if (manualBindingTarget && manualBindingPath.trim()) {
            void saveBinding(manualBindingTarget, manualBindingPath.trim());
          }
        }}
      >
        <Typography.Paragraph type="secondary">
          {t("agentIntegration.executablePathDescription")}
        </Typography.Paragraph>
        <Input
          autoFocus
          value={manualBindingPath}
          placeholder={t(executablePathPlaceholderKey(manualBindingTarget))}
          onChange={(event: ChangeEvent<HTMLInputElement>) => setManualBindingPath(event.target.value)}
        />
      </Modal>
    </div>
  );
}

function executablePathPlaceholderKey(target: DesktopAgentBindingTarget | null): string {
  const desktopPlatform = getDesktopPlatform();
  const browserPlatform = typeof navigator === "undefined"
    ? ""
    : `${navigator.platform || ""} ${navigator.userAgent || ""}`.toLowerCase();
  const isMac = desktopPlatform === "darwin" || (!desktopPlatform && browserPlatform.includes("mac"));
  if (isMac) {
    return target === "codex-desktop"
      ? "agentIntegration.executablePathPlaceholderMacCodexDesktop"
      : target?.endsWith("-cli")
        ? "agentIntegration.executablePathPlaceholderMacCLI"
        : "agentIntegration.executablePathPlaceholderMacDesktop";
  }
  return target?.endsWith("-cli")
    ? "agentIntegration.executablePathPlaceholderWindowsCLI"
    : "agentIntegration.executablePathPlaceholderWindowsDesktop";
}

function canSwitchDeployment(status?: DesktopAgentIntegrationStatus): boolean {
  return status?.enabled === false && status.can_connect === true && status.issue?.code === "environment_mismatch";
}

function integrationErrorMessage(agent: DesktopAgent, status: DesktopAgentIntegrationStatus, t: TFunction): string {
  if (requiresAgentQuit(status)) return t("agentIntegration.quitRequired.description", { agent: status.display_name });
  if (isDisconnectPending(status)) return t("agentIntegration.quitRequired.exitedDescription", { agent: status.display_name });
  if (status.inspection_unavailable && !status.issue) return t("agentIntegration.repairRequest.inspectionUnavailable");
  if (status.issue?.code === "configuration_unreadable") return t("agentIntegration.setupFeedback.readFailed");
  if (agent === "codex" && canSwitchDeployment(status)) return t("agentIntegration.setupFeedback.codexSwitchDeployment");
  if (status.state === "conflict" || status.issue?.code === "environment_mismatch") return t("agentIntegration.setupFeedback.environmentMismatch");
  if (status.retry_action === "disconnect") return t("agentIntegration.setupFeedback.disableFailed");
  if (status.state === "error" && !status.issue) return t("agentIntegration.setupFeedback.enableFailed");
  if (agent === "deepseek-harness") return dshErrorMessage(status, t);
  if (agent === "codex") return codexErrorMessage(status, t);
  if (agent === "workbuddy") return workbuddyErrorMessage(status, t);
  const key = status.state === "error" ? "enableFailed" : "connectionUnavailable";
  return t(`agentIntegration.setupFeedback.${key}`);
}

function AgentCard({
  agent,
  mcpStatus,
  executorStatus,
  executorPolicy,
  readResults,
  expanded,
  busyAction,
  refreshing,
  bindings,
  onToggle,
  onMCPAction,
  onOpenInstallationGuide,
  onExecutorAction,
  onBindingAction,
  onExternalConfigurationStarted,
  onRefresh,
  t,
}: {
  agent: AgentDefinition;
  mcpStatus?: DesktopAgentIntegrationStatus;
  executorStatus?: ChatExecutorDescriptor;
  executorPolicy?: DesktopExecutorPolicy;
  readResults: Partial<Record<ReadKind, string>>;
  expanded: boolean;
  busyAction: string;
  refreshing: boolean;
  bindings: BindingMap;
  onToggle: () => void;
  onMCPAction: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<void>;
  onOpenInstallationGuide: (reconnect?: boolean) => void;
  onExecutorAction: (provider: DesktopExecutorProvider, action: DesktopExecutorPolicyAction) => Promise<void>;
  onBindingAction: (target: DesktopAgentBindingTarget, clear: boolean) => Promise<void>;
  onExternalConfigurationStarted: (agent: DesktopAgent) => void;
  onRefresh: () => void;
  t: TFunction;
}) {
  const requirements = mcpStatus?.requirements || [];
  const mcpInstalled = requirements[0]
    ? requirements[0].satisfied
    : Boolean(mcpStatus && !["requirements_missing", "error"].includes(mcpStatus.state));
  const mcpClientName = t(`agentIntegration.mcpClients.${agent.id}`);
  const mcpState = mcpStatus?.state || "requirements_missing";
  const mcpPrepared = requirements.length > 0 && requirements.every((item) => item.satisfied) &&
    (!["action_required", "conflict", "error"].includes(mcpState) || canSwitchDeployment(mcpStatus));
  const executorSupported = Boolean(agent.executorName);
  const executorRuntime = executorRuntimeState(agent, executorStatus, executorPolicy, mcpStatus);
  const executorEnabled = executorRuntime.enabled;
  const executorPrepared = executorSupported && executorRuntime.prepared;
  const detectionComplete = mcpPrepared && (!executorSupported || agent.id === "deepseek-harness" || executorPrepared);
  const mcpEnabled = mcpState === "enabled";
  const detected = mcpInstalled || mcpEnabled;
  const mcpChecked = mcpStatus?.enabled ?? (mcpEnabled || mcpState === "conflict" || Boolean(mcpStatus?.can_disconnect));
  const mcpCanToggle = mcpStatus?.issue?.code !== "configuration_unreadable" && (mcpState === "ready" || mcpChecked || Boolean(mcpStatus?.can_connect));
  const unknownConnection = !mcpStatus || mcpStatus.inspection_unavailable;
  const mcpUnknownLabel = unknownConnection ? t(readResults.agents
    ? "agentIntegration.setupFeedback.unknown" : "agentIntegration.waitingForDetection") : undefined;
  const executorUnknownLabel = readResults.policies !== "ok" || readResults.executors !== "ok"
    ? t(readResults.policies && readResults.executors ? "agentIntegration.setupFeedback.unknown" : "agentIntegration.waitingForDetection")
    : undefined;

  return (
    <Card
      className={`agent-integration-card${expanded ? " is-expanded" : ""}`}
      data-testid={`agent-panel-${agent.id}`}
    >
      <div className="agent-integration-card-header">
        <button
          type="button"
          className="agent-integration-card-toggle"
          id={`agent-integration-toggle-${agent.id}`}
          aria-expanded={expanded}
          onClick={onToggle}
        >
          <span className="agent-integration-identity">
            <span className="agent-integration-logo" aria-hidden="true"><img alt="" src={agent.icon} /></span>
            <span>
              <Typography.Title level={4}>{agent.name}</Typography.Title>
              {mcpStatus?.version && (
                <span className="agent-integration-card-version">{mcpStatus.version}</span>
              )}
            </span>
          </span>
        </button>
        {!expanded && (
          detectionComplete ? (
            <CompactIntegrationControls
              agent={agent}
              mcpClientName={mcpClientName}
              mcpChecked={mcpChecked}
              mcpUnknown={mcpStatus?.issue?.code === "configuration_unreadable"}
              mcpConnectionStatus={mcpUnknownLabel ?? t(agentConnectionStatusKey(mcpStatus, mcpChecked), { agent: mcpStatus?.display_name || agent.name })}
              mcpConnected={agentConnectionReady(mcpStatus)}
              mcpCanToggle={mcpCanToggle && !unknownConnection}
              executorStatus={executorStatus}
              executorEnabled={executorEnabled}
              executorPrepared={executorPrepared}
              executorUnknownLabel={executorUnknownLabel}
              executorPolicyKnown={Boolean(executorPolicy)}
              busyAction={busyAction}
              onMCPAction={onMCPAction}
              onExecutorAction={onExecutorAction}
              t={t}
            />
          ) : (
            <CollapsedDetectionSummary
              agent={agent}
              mcpStatus={mcpStatus}
              executorStatus={executorStatus}
              executorPolicy={executorPolicy}
              mcpUnknownLabel={mcpUnknownLabel}
              executorUnknownLabel={executorUnknownLabel}
              t={t}
            />
          )
        )}
        {(!expanded || !unknownConnection) && <Tag className={`agent-integration-install-tag${unknownConnection ? "" : detected ? " is-installed" : " is-missing"}`}>
          {mcpUnknownLabel ?? t(detected ? "agentIntegration.installed" : "agentIntegration.notInstalled")}
        </Tag>}
        <button
          type="button"
          className="agent-integration-expand-button"
          aria-label={expanded ? t("common.collapse") : t("common.expand")}
          aria-expanded={expanded}
          onClick={onToggle}
        >
          <DownOutlined className="agent-integration-chevron" aria-hidden="true" />
        </button>
      </div>

      {mcpStatus?.login && (
        <Alert
          showIcon
          type={mcpStatus.login.state === "failed" ? "error"
            : mcpStatus.login.state === "cancelled" ? "warning"
              : mcpStatus.login.state === "succeeded" ? "success" : "info"}
          message={t(`agentIntegration.loginStates.${mcpStatus.login.state}`)}
          description={mcpStatus.login.message}
        />
      )}
      {expanded && (
        <div className="agent-integration-card-detail">
          <AgentConfigurationFlow
            agent={agent}
            mcpStatus={mcpStatus}
            executorStatus={executorStatus}
            executorPolicy={executorPolicy}
            mcpUnknownLabel={mcpUnknownLabel}
            executorUnknownLabel={executorUnknownLabel}
            bindingsKnown={readResults.bindings === "ok"}
            busyAction={busyAction}
            bindings={bindings}
            onMCPAction={onMCPAction}
            onOpenInstallationGuide={onOpenInstallationGuide}
            onExecutorAction={onExecutorAction}
            onBindingAction={onBindingAction}
            onExternalConfigurationStarted={onExternalConfigurationStarted}
            t={t}
          />
          <div className="agent-integration-card-footer">
            <span><InfoCircleFilled />{t("agentIntegration.guideFooter")}</span>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => void onRefresh()}
              loading={refreshing}
              disabled={Boolean(busyAction) || refreshing}
            >
              {t("agentIntegration.checkAgain")}
            </Button>
          </div>
        </div>
      )}
    </Card>
  );
}

function CollapsedDetectionSummary({
  agent,
  mcpStatus,
  executorStatus,
  executorPolicy,
  mcpUnknownLabel,
  executorUnknownLabel,
  t,
}: {
  agent: AgentDefinition;
  mcpStatus?: DesktopAgentIntegrationStatus;
  executorStatus?: ChatExecutorDescriptor;
  executorPolicy?: DesktopExecutorPolicy;
  mcpUnknownLabel?: string;
  executorUnknownLabel?: string;
  t: TFunction;
}) {
  const items = (mcpStatus?.requirements || []).map((requirement) => ({
    id: requirement.id,
    label: t(`agentIntegration.requirements.${requirement.id}.${requirement.satisfied ? "ready" : "missing"}`, {
      defaultValue: requirement.description,
    }),
    ready: requirement.satisfied,
  }));
  if (mcpUnknownLabel && !mcpStatus?.inspection_unavailable) {
    items.push({ id: "mcp-pending", label: mcpUnknownLabel, ready: false });
  }
  if (agent.executorName && executorUnknownLabel) {
    items.push({ id: "executor-pending", label: executorUnknownLabel, ready: false });
  } else if (agent.id === "deepseek-harness") {
    const runtime = executorRuntimeState(agent, executorStatus, executorPolicy, mcpStatus);
    items.push({
      id: "executor-plugin",
      ready: runtime.prepared,
      label: runtime.prepared ? t("agentIntegration.compactHostSynchronized")
        : dshExecutorSetupStatus(agentConnectionReady(mcpStatus), executorStatus, t),
    });
  } else if (agent.executorName) {
    const runtime = executorRuntimeState(agent, executorStatus, executorPolicy, mcpStatus);
    const { installed, ready } = runtime;
    items.push({
      id: "executor-installed",
      label: agent.id === "workbuddy"
        ? t(installed ? "agentIntegration.workbuddyRuntimeReady" : "agentIntegration.workbuddyRuntimeMissing")
        : t(installed ? "agentIntegration.compactCLIInstalled" : "agentIntegration.compactCLIMissing"),
      ready: installed,
    });
    if (installed) {
      items.push({
        id: "executor-login",
        label: agent.id === "workbuddy"
          ? t(ready
            ? "agentIntegration.workbuddySignInReused"
            : executorAuthenticationRequired(executorPolicy?.unavailable_reason)
              ? "agentIntegration.workbuddySignInRequired"
              : "agentIntegration.workbuddyRuntimeUnavailable")
          : t(ready ? "agentIntegration.compactCLILoggedIn"
            : executorAuthenticationRequired(executorPolicy?.unavailable_reason)
              ? "agentIntegration.compactCLINotLoggedIn"
              : "agentIntegration.executorStatusCheckFailed"),
        ready,
      });
    }
    if (installed && ready) {
      items.push({
        id: "executor-host-sync",
        label: t(runtime.hostSynchronized
          ? "agentIntegration.compactHostSynchronized"
          : "agentIntegration.compactHostStale"),
        ready: runtime.hostSynchronized,
      });
    }
  }
  if (mcpStatus && (mcpStatus.inspection_unavailable || ["error", "conflict"].includes(mcpStatus.state) || mcpStatus.issue)) {
    items.push({ id: "mcp-error", label: t(agentConnectionStatusKey(mcpStatus, Boolean(mcpStatus.enabled)), { agent: mcpStatus.display_name || agent.name }), ready: false });
  }
  if (!items.length) {
    items.push({ id: "pending", label: t("agentIntegration.waitingForDetection"), ready: false });
  }
  return (
    <div className="agent-integration-compact-detection" aria-label={t("agentIntegration.compactDetectionStatus")}>
      {items.map((item) => (
        <span key={item.id} className={item.ready ? "is-ready" : "is-missing"}>
          {item.ready ? <CheckCircleOutlined /> : <WarningOutlined />}
          <span>{item.label}</span>
        </span>
      ))}
    </div>
  );
}

function CompactIntegrationControls({
  agent,
  mcpClientName,
  mcpChecked,
  mcpUnknown,
  mcpConnectionStatus,
  mcpConnected,
  mcpCanToggle,
  executorStatus,
  executorEnabled,
  executorPrepared,
  executorUnknownLabel,
  executorPolicyKnown,
  busyAction,
  onMCPAction,
  onExecutorAction,
  t,
}: {
  agent: AgentDefinition;
  mcpClientName: string;
  mcpChecked: boolean;
  mcpUnknown: boolean;
  mcpConnectionStatus: string;
  mcpConnected: boolean;
  mcpCanToggle: boolean;
  executorStatus?: ChatExecutorDescriptor;
  executorEnabled: boolean;
  executorPrepared: boolean;
  executorUnknownLabel?: string;
  executorPolicyKnown: boolean;
  busyAction: string;
  onMCPAction: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<void>;
  onExecutorAction: (provider: DesktopExecutorProvider, action: DesktopExecutorPolicyAction) => Promise<void>;
  t: TFunction;
}) {
  const methods = [{
    id: "mcp",
    title: t(agent.id === "workbuddy" ? "agentIntegration.workbuddyModeTitle" : agent.id === "codex" ? "agentIntegration.codexModeTitle" : "agentIntegration.mcpModeTitle", { agent: mcpClientName }),
    description: t(agent.id === "workbuddy" ? "agentIntegration.workbuddyModeDescription" : agent.id === "codex" ? "agentIntegration.codexModeDescription" : "agentIntegration.mcpModeDescription", { agent: mcpClientName }),
    status: mcpConnectionStatus,
    ready: mcpConnected,
    checked: mcpUnknown ? undefined : mcpChecked,
    disabled: Boolean(busyAction) || !mcpCanToggle,
    loading: busyAction === `${agent.id}:connect` || busyAction === `${agent.id}:disconnect`,
    onChange: (checked: boolean) => void onMCPAction(agent.id, checked ? "connect" : "disconnect"),
  }];
  if (agent.executorName) {
    methods.push({
      id: "executor",
      title: t("agentIntegration.executorModeTitle", { agent: agent.executorName }),
      description: t("agentIntegration.executorModeDescription", { agent: agent.executorName }),
      status: executorUnknownLabel ?? (agent.id === "deepseek-harness" && !executorPrepared
        ? dshExecutorSetupStatus(mcpConnected, executorStatus, t)
        : t(executorEnabled ? "agentIntegration.enabled" : "agentIntegration.notEnabled")),
      ready: executorEnabled && (agent.id !== "deepseek-harness" || executorPrepared),
      checked: executorEnabled,
      disabled: Boolean(busyAction) || !executorPolicyKnown || (!executorEnabled && !executorPrepared),
      loading: busyAction === `executor:${agent.id}:${executorEnabled ? "disable" : "enable"}`,
      onChange: (checked: boolean) => void onExecutorAction(
        agent.id as DesktopExecutorProvider,
        checked ? "enable" : "disable",
      ),
    });
  }
  return (
    <div className="agent-integration-compact-controls">
      {methods.map((method) => (
        <Tooltip
          key={method.id}
          title={<><strong>{method.title}</strong><br /><span>{method.description}</span><br /><span>{method.status}</span></>}
          placement="bottom"
        >
          <div className={`agent-integration-compact-control${method.ready ? " is-ready" : ""}`}>
            <span>{method.title}</span>
            {method.checked === undefined ? <span>{t("agentIntegration.setupFeedback.unknown")}</span> : <Switch
              size="small"
              aria-label={method.title}
              checked={method.checked}
              disabled={method.disabled || method.loading}
              loading={method.loading}
              onChange={method.onChange}
            />}
          </div>
        </Tooltip>
      ))}
    </div>
  );
}

function dshExecutorSetupStatus(connected: boolean, executor: ChatExecutorDescriptor | undefined, t: TFunction): string {
  if (connected && executor?.unavailable_reason_code === "host_offline") {
    return executorUnavailableReason(executor, t);
  }
  if (executor?.host_online && executor.installed && !executor.available &&
      (executor.unavailable_reason_code === "model_unavailable" || executor.unavailable_reason_code === "login_required" ||
        executor.unavailable_reason_code === "unavailable" || executor.unavailable_reason?.startsWith("DSH "))) {
    return executorUnavailableReason(executor, t);
  }
  return t(connected ? "agentIntegration.dshExecutorWaiting" : "agentIntegration.dshExecutorConnect");
}

function AgentConfigurationFlow({
  agent,
  mcpStatus,
  executorStatus,
  executorPolicy,
  mcpUnknownLabel,
  executorUnknownLabel,
  bindingsKnown,
  busyAction,
  bindings,
  onMCPAction,
  onOpenInstallationGuide,
  onExecutorAction,
  onBindingAction,
  onExternalConfigurationStarted,
  t,
}: {
  agent: AgentDefinition;
  mcpStatus?: DesktopAgentIntegrationStatus;
  executorStatus?: ChatExecutorDescriptor;
  executorPolicy?: DesktopExecutorPolicy;
  mcpUnknownLabel?: string;
  executorUnknownLabel?: string;
  bindingsKnown: boolean;
  busyAction: string;
  bindings: BindingMap;
  onMCPAction: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<void>;
  onOpenInstallationGuide: (reconnect?: boolean) => void;
  onExecutorAction: (provider: DesktopExecutorProvider, action: DesktopExecutorPolicyAction) => Promise<void>;
  onBindingAction: (target: DesktopAgentBindingTarget, clear: boolean) => Promise<void>;
  onExternalConfigurationStarted: (agent: DesktopAgent) => void;
  t: TFunction;
}) {
  const mcpState = mcpStatus?.state || "requirements_missing";
  const mcpRequirements = mcpStatus?.requirements || [];
  const mcpPrepared = mcpRequirements.length > 0 && mcpRequirements.every((item) => item.satisfied);
  const mcpEnabled = mcpState === "enabled";
  const mcpChecked = mcpStatus?.enabled ?? (mcpEnabled || mcpState === "conflict" || Boolean(mcpStatus?.can_disconnect));
  const mcpCanToggle = !mcpUnknownLabel && mcpStatus?.issue?.code !== "configuration_unreadable" &&
    (mcpState === "ready" || mcpChecked || Boolean(mcpStatus?.can_connect));
  const retryDisconnect = mcpStatus?.retry_action === "disconnect";
  const quitRequired = requiresAgentQuit(mcpStatus);
  const disconnectPending = isDisconnectPending(mcpStatus);
  const waitingForAction = quitRequired || disconnectPending;
  const mcpBindingConfigured = Boolean(agent.mcpBindingTarget && bindings[agent.mcpBindingTarget]);
  const mcpInstallationMissing = mcpRequirements.length > 0 && !mcpRequirements[0].satisfied;

  const executorSupported = Boolean(agent.executorName);
  const executorRuntime = executorRuntimeState(agent, executorStatus, executorPolicy, mcpStatus);
  const executorEnabled = executorRuntime.enabled;
  const executorInstalled = executorRuntime.installed;
  const executorReady = executorRuntime.ready;
  const executorHostReady = executorRuntime.hostSynchronized;
  const executorBridgeState = executorPolicy?.bridge_state;
  const executorPrepared = executorSupported && executorInstalled && executorReady && executorHostReady;
  const executorBindingConfigured = Boolean(
    agent.executorBindingTarget && bindings[agent.executorBindingTarget],
  );
  const executorNeedsLogin = executorSupported && executorInstalled && !executorReady &&
    Boolean(agent.executorLoginMode || agent.executorLoginURL) &&
    executorAuthenticationRequired(executorPolicy?.unavailable_reason);
  const manualExecutableBinding = !getDesktopPlatform();
  const mcpClientName = t(`agentIntegration.mcpClients.${agent.id}`);
  const mcpGuideSteps = ["install", "connect", "verify"].map((step) =>
    t(`agentIntegration.guides.${agent.id}.mcp.${step}`));
  const executorGuideSteps = executorSupported
    ? ["install", "login", "enable"].map((step) =>
      t(`agentIntegration.guides.${agent.id}.executor.${step}`))
    : [];

  const bindingActions = (
    target: DesktopAgentBindingTarget | undefined,
    missing: boolean,
    configured: boolean,
  ) => {
    if (!target || !bindingsKnown) return null;
    return (
      <>
        {missing && (
          <Button
            size="small"
            icon={<FolderOpenOutlined />}
            loading={busyAction === `binding:${target}`}
            disabled={busyAction !== ""}
            onClick={() => void onBindingAction(target, false)}
          >
            {t(manualExecutableBinding
              ? "agentIntegration.enterExecutablePath"
              : target.endsWith("-cli")
                ? "agentIntegration.locateCLI"
                : "agentIntegration.locateApplication")}
          </Button>
        )}
        {configured && (
          <Button
            size="small"
            disabled={busyAction !== ""}
            onClick={() => void onBindingAction(target, true)}
          >
            {t("agentIntegration.restoreAutoDetection")}
          </Button>
        )}
      </>
    );
  };

  const mcpActions = (
    <Space wrap size={8}>
      {["workbuddy", "codex", "deepseek-harness"].includes(agent.id) && !retryDisconnect && !waitingForAction
        && !((agent.id === "workbuddy" || agent.id === "codex") && canSwitchDeployment(mcpStatus))
        && (mcpStatus?.issue || mcpStatus?.connection?.runtime_state === "connection_required" || (agent.id === "deepseek-harness" && mcpChecked))
        && mcpStatus?.can_connect && (
        <Button size="small" disabled={busyAction !== ""} onClick={() => onOpenInstallationGuide(!mcpUnknownLabel)}>
          {t(`agentIntegration.${agent.id === "deepseek-harness" ? "dshInstallGuide" : agent.id === "codex" ? "codexInstallGuide" : "workbuddyInstallGuide"}.reconnect`)}
        </Button>
      )}
      {!mcpUnknownLabel && !mcpPrepared && !mcpEnabled && (
        <Button size="small" icon={<LinkOutlined />} {...externalLinkProps(agent.installURL)} target="_blank">
          {t("agentIntegration.viewInstallGuide")}
        </Button>
      )}
      {!mcpUnknownLabel && mcpStatus?.action?.kind === "login" && (
        <Button
          size="small"
          type="primary"
          icon={<LoginOutlined />}
          loading={busyAction === `${agent.id}:login` || mcpStatus?.login?.state === "running"}
          disabled={busyAction !== "" || mcpStatus?.login?.state === "running"}
          onClick={() => void onMCPAction(agent.id, "login")}
        >
          {t("agentIntegration.login")}
        </Button>
      )}
      {!mcpUnknownLabel && mcpStatus?.action?.kind === "open_url" && mcpStatus.action.url && (
        <Button
          size="small"
          type="primary"
          icon={<LinkOutlined />}
          href={mcpStatus.action.url}
          target="_blank"
          onClick={() => onExternalConfigurationStarted(agent.id)}
        >
          {t("agentIntegration.continueInAgent", { agent: agent.name })}
        </Button>
      )}
      {!mcpUnknownLabel && bindingActions(agent.mcpBindingTarget, mcpInstallationMissing, mcpBindingConfigured)}
    </Space>
  );

  const executorActions = executorSupported && executorPolicy ? (
    <Space wrap size={8}>
      {!executorInstalled && (
        <Button size="small" icon={<LinkOutlined />} {...externalLinkProps(agent.executorInstallURL || agent.installURL)} target="_blank">
          {t("agentIntegration.viewExecutorGuide")}
        </Button>
      )}
      {executorNeedsLogin && (
        agent.executorLoginURL ? (
          <Button
            size="small"
            type="primary"
            icon={<LoginOutlined />}
            href={agent.executorLoginURL}
            onClick={() => onExternalConfigurationStarted(agent.id)}
          >
            {t("agentIntegration.openWorkBuddy")}
          </Button>
        ) : (
          <Button
            size="small"
            type="primary"
            icon={<LoginOutlined />}
            loading={busyAction === `${agent.id}:login` || mcpStatus?.login?.state === "running"}
            disabled={busyAction !== "" || mcpStatus?.login?.state === "running"}
            onClick={() => void onMCPAction(agent.id, "login")}
          >
            {t(agent.id === "workbuddy" ? "agentIntegration.openWorkBuddy" : agent.executorLoginMode === "interactive"
              ? "agentIntegration.openLoginTerminal"
              : "agentIntegration.login")}
          </Button>
        )
      )}
      {bindingActions(agent.executorBindingTarget, !executorInstalled, executorBindingConfigured)}
    </Space>
  ) : null;

  const preparation = (
    <>
      <ConfigurationStage
        step={1}
        title={t("agentIntegration.clientStageTitle", { agent: mcpClientName })}
        ready={mcpPrepared}
        status={mcpUnknownLabel ? "" : t(mcpPrepared ? "agentIntegration.stageReady" : "agentIntegration.stageActionRequired")}
        help={(
          <ConfigurationHelp
            title={t("agentIntegration.mcpGuideTitle", { agent: mcpClientName })}
            steps={mcpGuideSteps}
          />
        )}
      >
        <RequirementList
          requirements={mcpRequirements.map((requirement) => ({
            id: requirement.id,
            label: t(`agentIntegration.requirements.${requirement.id}.${requirement.satisfied ? "ready" : "missing"}`, {
              defaultValue: requirement.description,
            }),
            ready: requirement.satisfied,
          }))}
        />
        {mcpActions}

      </ConfigurationStage>

      {executorSupported && agent.id !== "deepseek-harness" && (
        <ConfigurationStage
          step={2}
          title={t("agentIntegration.executorStageTitle", { agent: agent.executorName })}
          ready={executorPrepared}
          status={executorUnknownLabel ?? (executorPrepared
            ? t("agentIntegration.stageReady")
            : t("agentIntegration.stageActionRequired"))}
          help={(
            <ConfigurationHelp
              title={t("agentIntegration.executorGuideTitle", { agent: agent.executorName })}
              steps={executorGuideSteps}
              privacy={t("agentIntegration.sessionPrivacyNotice", { agent: agent.executorName })}
            />
          )}
        >
          <RequirementList
            requirements={executorUnknownLabel && !executorPolicy ? [] : [
              {
                id: "host",
                label: executorHostReady
                  ? t("agentIntegration.executorDetectionReady")
                  : executorBridgeState === "authentication_required"
                    ? t("agentIntegration.executorSessionExpired")
                    : executorBridgeState === "unavailable"
                      ? t("agentIntegration.executorBridgeUnavailable")
                      : executorRuntime.hostOnline
                        ? t("agentIntegration.executorHostStateStale")
                        : t("agentIntegration.executorConnecting"),
                ready: executorHostReady,
              },
              {
                id: "installed",
                label: agent.id === "workbuddy"
                  ? t(executorInstalled
                    ? "agentIntegration.workbuddyRuntimeReady"
                    : "agentIntegration.workbuddyRuntimeMissing")
                  : executorInstalled
                    ? t("agentIntegration.executorInstalled", { agent: agent.executorName })
                    : t("agentIntegration.executorMissing", { agent: agent.executorName }),
                ready: executorInstalled,
              },
              {
                id: "login",
                label: agent.id === "workbuddy"
                  ? t(executorReady
                    ? "agentIntegration.workbuddySignInReused"
                    : executorAuthenticationRequired(executorPolicy?.unavailable_reason)
                      ? "agentIntegration.workbuddySignInRequired"
                      : "agentIntegration.workbuddyRuntimeUnavailable")
                  : !executorInstalled
                    ? t("agentIntegration.executorWaitingForInstall", { agent: agent.executorName })
                    : executorReady
                      ? t("agentIntegration.executorAccountReady", { agent: agent.executorName })
                      : executorAuthenticationRequired(executorPolicy?.unavailable_reason)
                        ? t("agentIntegration.executorLoginRequired", { agent: agent.executorName })
                        : t("agentIntegration.executorStatusCheckFailed"),
                ready: executorReady,
              },
            ]}
            emptyLabel={executorUnknownLabel}
          />
          {!executorReady && executorPolicy?.unavailable_reason && (
            <Typography.Paragraph type="secondary">{executorPolicy.unavailable_reason}</Typography.Paragraph>
          )}
          {executorActions}
          {executorNeedsLogin && agent.executorLoginMode === "interactive" && (
            <div className="agent-integration-stage-hint">
              <InfoCircleFilled />
              <GuideText text={t("agentIntegration.interactiveLoginHint", { agent: agent.executorName })} />
            </div>
          )}
        </ConfigurationStage>
      )}

    </>
  );
  return (
    <div className="agent-integration-flow">
      {preparation}

      <ConfigurationStage
        step={executorSupported && agent.id !== "deepseek-harness" ? 3 : 2}
        title={t("agentIntegration.integrationStageTitle")}
        ready={agentConnectionReady(mcpStatus) || executorEnabled}
        status={t("agentIntegration.chooseIntegrationMode")}
      >
        <div className="agent-integration-methods">
          <IntegrationMethod
            title={t(agent.id === "workbuddy" ? "agentIntegration.workbuddyModeTitle" : agent.id === "codex" ? "agentIntegration.codexModeTitle" : "agentIntegration.mcpModeTitle", { agent: mcpClientName })}
            description={t(agent.id === "workbuddy" ? "agentIntegration.workbuddyModeDescription" : agent.id === "codex" ? "agentIntegration.codexModeDescription" : "agentIntegration.mcpModeDescription", { agent: mcpClientName })}
            help={["workbuddy", "codex", "deepseek-harness"].includes(agent.id) ? (
              <Button
                type="text"
                size="small"
                className="agent-integration-installation-help"
                icon={<QuestionCircleOutlined />}
                onClick={() => onOpenInstallationGuide()}
              >
                {t(`agentIntegration.${agent.id === "deepseek-harness" ? "dshInstallGuide" : agent.id === "codex" ? "codexInstallGuide" : "workbuddyInstallGuide"}.entry`)}
              </Button>
            ) : undefined}
            status={mcpUnknownLabel ?? t(agentConnectionStatusKey(mcpStatus, mcpChecked), { agent: mcpStatus?.display_name || agent.name })}
            ready={agentConnectionReady(mcpStatus)}
            disabled={Boolean(busyAction) || !mcpCanToggle}
            loading={busyAction === `${agent.id}:connect` || busyAction === `${agent.id}:disconnect`}
            checked={mcpStatus?.issue?.code === "configuration_unreadable" ? undefined : mcpChecked}
            onChange={(checked) => void onMCPAction(agent.id, checked ? "connect" : "disconnect")}
          />
          {executorSupported && (
            <IntegrationMethod
              title={t("agentIntegration.executorModeTitle", { agent: agent.executorName })}
              description={t("agentIntegration.executorModeDescription", { agent: agent.executorName })}
              status={executorUnknownLabel ?? (agent.id === "deepseek-harness" && !executorPrepared ? dshExecutorSetupStatus(agentConnectionReady(mcpStatus), executorStatus, t)
                : executorEnabled
                ? t("agentIntegration.enabled")
                : executorPrepared
                  ? t("agentIntegration.notEnabled")
                  : t("agentIntegration.configurationIncomplete"))}
              ready={executorEnabled && (agent.id !== "deepseek-harness" || executorPrepared)}
              disabled={Boolean(busyAction) || !executorPolicy || (!executorEnabled && !executorPrepared)}
              loading={busyAction === `executor:${agent.id}:${executorEnabled ? "disable" : "enable"}`}
              checked={executorEnabled}
              onChange={(checked) => void onExecutorAction(
                agent.id as DesktopExecutorProvider,
                checked ? "enable" : "disable",
              )}
            />
          )}
        </div>
        {mcpChecked && !mcpStatus?.issue && mcpStatus?.connection?.runtime_state === "waiting" && (
          <div className="agent-integration-stage-hint" role="status"><InfoCircleFilled />{t("agentIntegration.waitingForApplicationDescription", { agent: agent.name })}</div>
        )}
        {mcpChecked && !mcpStatus?.issue && mcpStatus?.connection?.runtime_state === "connection_required" && (
          <div className="agent-integration-stage-hint" role="status"><InfoCircleFilled />{t("agentIntegration.connectionErrors.connection_required", { agent: mcpClientName })}</div>
        )}
        {mcpStatus && (mcpStatus.inspection_unavailable || (mcpStatus.message || mcpStatus.issue) && (["error", "conflict"].includes(mcpState) || Boolean(mcpStatus.issue))) && (
          <div className={`agent-integration-stage-hint ${waitingForAction ? "is-warning" : "is-error"}`} role={waitingForAction ? "status" : "alert"}>
            <WarningOutlined />
            {integrationErrorMessage(agent.id, mcpStatus, t)}
            {mcpStatus.inspection_unavailable && (waitingForAction || mcpStatus.issue) &&
              <Typography.Text type="secondary">{t("agentIntegration.repairRequest.inspectionUnavailable")}</Typography.Text>}
          </div>
        )}
        <RepairRequestCopy agent={agent.id} status={mcpStatus}
          error={mcpStatus && (mcpStatus.issue || ["error", "conflict"].includes(mcpState))
            ? integrationErrorMessage(agent.id, mcpStatus, t) : undefined} />
        {mcpState !== "enabled" && (
          <Space>
            {(mcpState === "error" || waitingForAction) && (retryDisconnect || mcpStatus?.can_connect) && (
              <Button disabled={Boolean(busyAction)} onClick={() => void onMCPAction(agent.id, retryDisconnect ? "disconnect" : "connect")}>
                {t(waitingForAction ? retryDisconnect ? "agentIntegration.quitRequired.retryDisconnect" : "agentIntegration.quitRequired.retryInstall"
                  : retryDisconnect ? "agentIntegration.retryDisconnection" : "agentIntegration.retryConnection")}
              </Button>
            )}
          </Space>
        )}
        {!mcpCanToggle && !executorPrepared && (
          <div className="agent-integration-stage-hint">
            <InfoCircleFilled />
            {t("agentIntegration.completeConfigurationHint")}
          </div>
        )}
      </ConfigurationStage>
    </div>
  );
}

function ConfigurationStage({
  step,
  title,
  status,
  ready,
  help,
  children,
}: {
  step: number;
  title: string;
  status: string;
  ready: boolean;
  help?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className={`agent-integration-stage${ready ? " is-ready" : ""}`}>
      <div className="agent-integration-stage-rail">
        <span>{step}</span>
      </div>
      <div className="agent-integration-stage-copy">
        <div className="agent-integration-stage-heading">
          <div>
            <strong>{title}</strong>
            {status && <span>{status}</span>}
          </div>
          {help}
        </div>
        <div className="agent-integration-stage-content">{children}</div>
      </div>
    </section>
  );
}

function RequirementList({
  requirements,
  emptyLabel,
}: {
  requirements: Array<{ id: string; label: string; ready: boolean }>;
  emptyLabel?: string;
}) {
  const items = requirements.length
    ? requirements
    : [{ id: "pending", label: emptyLabel || "", ready: false }];
  return (
    <div className="agent-integration-requirements">
      {items.map((item) => (
        <span key={item.id} className={item.ready ? "is-ready" : "is-missing"}>
          {item.ready ? <CheckCircleOutlined /> : <WarningOutlined />}
          <span>{item.label}</span>
        </span>
      ))}
    </div>
  );
}

function IntegrationMethod({
  title,
  description,
  help,
  status,
  ready,
  disabled,
  loading,
  checked,
  onChange,
}: {
  title: string;
  description: string;
  help?: ReactNode;
  status: string;
  ready: boolean;
  disabled: boolean;
  loading: boolean;
  checked: boolean | undefined;
  onChange: (checked: boolean) => void;
}) {
  return (
    <div className={`agent-integration-method${ready ? " is-ready" : ""}`}>
      <div className="agent-integration-method-title">
        <strong>{title}</strong>
      </div>
      <p role={loading ? "status" : undefined}>{description}</p>
      <div className="agent-integration-method-controls">
        <span className="agent-integration-method-status">{status}</span>
        {help && <div className="agent-integration-method-help">{help}</div>}
        {checked !== undefined && <Switch
          aria-label={title}
          checked={checked}
          disabled={disabled || loading}
          loading={loading}
          onChange={onChange}
        />}
      </div>
    </div>
  );
}

function ConfigurationHelp({
  title,
  steps,
  privacy,
}: {
  title: string;
  steps: string[];
  privacy?: string;
}) {
  return (
    <Popover
      trigger="click"
      placement="bottom"
      content={(
        <div className="agent-integration-help-content">
          <strong>{title}</strong>
          <ol>{steps.map((step, index) => (
            <li key={`${index}-${step}`}><GuideText text={step} /></li>
          ))}</ol>
          {privacy && <p><InfoCircleFilled /> {privacy}</p>}
        </div>
      )}
    >
      <Button
        type="text"
        shape="circle"
        size="small"
        icon={<QuestionCircleOutlined />}
        aria-label={`${title} help`}
      />
    </Popover>
  );
}

function GuideText({ text }: { text: string }) {
  return text.split(/(`[^`]+`)/g).map((part, index) => part.startsWith("`") && part.endsWith("`")
    ? <code key={`${index}-${part}`}>{part.slice(1, -1)}</code>
    : part);
}

function executorAuthenticationRequired(reason = "") {
  const normalized = reason.toLowerCase();
  return normalized.includes("not signed in") || normalized.includes("not logged in") ||
    normalized.includes("login required") || normalized.includes("authentication required") || normalized.includes("sign-in has expired");
}
