import { externalLinkProps } from '@/runtime/externalNavigation';
import { useSettingsDraft } from "@/modules/settings/SettingsNavigationGuard";
import { notifyChatExecutorsChanged } from "@/modules/chat/hooks/useChatExecutors";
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
import { ASSISTANT_BRIDGE_PLATFORM_MISMATCH, ASSISTANT_BRIDGE_VERSION_MISMATCH } from "@/runtime/assistantSession";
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

const EXTERNAL_CONFIGURATION_RECHECK_DELAYS_MS = [1_500, 2_500, 6_000];
const LOGIN_RECHECK_DELAYS_MS = [1_000, 2_500, 5_000, 10_000];
const BRIDGE_RETRY_DELAYS_MS = [250, 750];

type RefreshScope = DesktopAgent | "all";
type ReadScope = RefreshScope | `executor:${DesktopExecutorProvider}`;
type RefreshMode = "initial" | "manual" | "poll" | "focus" | "verify" | "executor";
type StatusMap = Partial<Record<DesktopAgent, DesktopAgentIntegrationStatus>>;
type ExecutorCheck = { policy?: DesktopExecutorPolicy; failed?: boolean };
type ExecutorControls = Pick<Parameters<typeof IntegrationMethod>[0], "status" | "ready" | "checked" | "disabled" | "loading" | "onChange">;
type BindingMap = Partial<Record<DesktopAgentBindingTarget, string>>;

function inspectionErrorKey(reason: string) {
  if (reason === "agent_status_timeout") return "agentIntegration.statusTimedOut";
  if (reason === ASSISTANT_BRIDGE_PLATFORM_MISMATCH) return "agentIntegration.bridgePlatformMismatch";
  if (reason === ASSISTANT_BRIDGE_VERSION_MISMATCH) return "agentIntegration.bridgeVersionMismatch";
  return "agentIntegration.bridgeUnavailable";
}

async function retryBridgeResult<T extends { ok: boolean; reason?: string }>(
  call: () => Promise<T>, signal: AbortSignal, background = false,
) {
  const read = () => call().catch(() => ({ ok: false as const, reason: "operation_failed" as const }));
  let result = await read();
  for (const delay of BRIDGE_RETRY_DELAYS_MS) {
    if (signal.aborted || result.ok || result.reason === ASSISTANT_BRIDGE_PLATFORM_MISMATCH ||
        result.reason === ASSISTANT_BRIDGE_VERSION_MISMATCH || (!background && result.reason === "agent_status_timeout")) return result;
    await new Promise((resolve) => window.setTimeout(resolve, delay));
    if (signal.aborted) break;
    result = await read();
    if (background) break;
  }
  return result;
}

export default function AgentIntegrationPage({ agentId }: { agentId?: string | null }) {
  const { t } = useTranslation();
  const targetAgent = AGENTS.find((agent) => agent.id === agentId)?.id;
  const [{ statuses, errors: checkErrors }, setInspection] = useState<{
    statuses: StatusMap;
    errors: Partial<Record<RefreshScope, string>>;
  }>({ statuses: {}, errors: {} });
  const [executorChecks, setExecutorChecks] = useState<Partial<Record<DesktopExecutorProvider, ExecutorCheck>>>({});
  const [{ paths: bindings, error: bindingError, checked: bindingsChecked }, setBindings] =
    useState<{ paths?: BindingMap; error?: string; checked?: boolean }>({});
  const updateStatus = (status: DesktopAgentIntegrationStatus) => {
    setInspection(current => ({
      statuses: { ...current.statuses, [status.agent]: status },
      errors: { ...current.errors, [status.agent]: "" },
    }));
  };
  const [expandedAgents, setExpandedAgents] = useState<Set<DesktopAgent>>(() => new Set([targetAgent ?? "codex"]));
  useEffect(() => {
    if (!targetAgent) return;
    setExpandedAgents((current) => current.has(targetAgent) ? current : new Set([...current, targetAgent]));
    const toggle = document.getElementById(`agent-integration-toggle-${targetAgent}`);
    toggle?.focus({ preventScroll: true });
    toggle?.scrollIntoView?.({ block: "nearest" });
  }, [targetAgent]);
  const [action, setAction] = useState("");
  const pendingAgentActions = useRef(new Set<DesktopAgent>());
  const [error, setError] = useState("");
  const [manualBindingTarget, setManualBindingTarget] = useState<DesktopAgentBindingTarget | null>(null);
  const [manualBindingPath, setManualBindingPath] = useState("");
  const [workBuddyGuide, setWorkBuddyGuide] = useState<"check" | "connect" | null>(null);
  const [codexGuideOpen, setCodexGuideOpen] = useState(false);
  const [dshGuide, setDSHGuide] = useState<"check" | "connect" | null>(null);
  const openInstallationGuide = (agent: DesktopAgent, reconnect = false) => {
    invalidateRefresh(agent, "status");
    if (agent === "deepseek-harness") setDSHGuide(reconnect ? "connect" : "check");
    else if (agent === "codex") setCodexGuideOpen(true);
    else if (agent === "workbuddy") setWorkBuddyGuide(reconnect && canSwitchDeployment(statuses.workbuddy) ? "connect" : "check");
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
  const reads = useRef(new Map<ReadScope, {
    controller: AbortController;
    skippedStatuses: Set<DesktopAgent>;
    skippedPolicies: Set<DesktopAgent>;
    changedBindings: Set<DesktopAgentBindingTarget>;
  }>());
  const [checking, setChecking] = useState<Partial<Record<RefreshScope, boolean>>>({});
  const refreshing = Boolean(checking.all);
  const loginAgent = pendingLoginAgent || runningLoginAgent;
  const pendingAgent = loginAgent || externalConfigurationAgent;
  const guideOpen = Boolean(codexGuideOpen || workBuddyGuide || dshGuide);

  // A newer card operation only supersedes that card's part of an earlier full read.
  const invalidateRefresh = useCallback((agent?: DesktopAgent, part: "status" | "policy" | "both" = "both") => {
    for (const [scope, read] of reads.current) {
      if (!agent || (scope === `executor:${agent}` && part !== "status") || (scope === agent && part === "both")) {
        read.controller.abort();
        reads.current.delete(scope);
      } else if (scope === "all" || scope === agent) {
        if (part !== "policy") read.skippedStatuses.add(agent);
        if (part !== "status") read.skippedPolicies.add(agent);
      }
    }
    if (part === "both") setChecking(current => agent ? { ...current, [agent]: false } : {});
  }, []);

  const refresh = useCallback(async (mode: RefreshMode, agent?: DesktopAgent) => {
    const scope = agent ?? "all";
    const background = mode === "poll" || mode === "focus";
    const manual = mode === "manual";
    const policyScope = agent && `executor:${agent as DesktopExecutorProvider}` as const;
    if (agent ? pendingAgentActions.current.has(agent) : pendingAgentActions.current.size) return;
    if (background && (statusDeadlineReached.current || reads.current.size)) return;
    if (manual) invalidateRefresh(agent);
    else if (mode !== "executor" && (reads.current.has(scope) ||
      (policyScope && reads.current.has(policyScope)) ||
      (agent && reads.current.has("all") && !reads.current.get("all")?.skippedStatuses.has(agent)))) return;

    const controller = new AbortController();
    const { signal } = controller;
    const read = {
      controller, skippedStatuses: new Set<DesktopAgent>(), skippedPolicies: new Set<DesktopAgent>(),
      changedBindings: new Set<DesktopAgentBindingTarget>(),
    };
    const readScope = mode === "executor" && policyScope ? policyScope : scope;
    reads.current.set(readScope, read);
    if (manual) setChecking(current => ({ ...current, [scope]: true }));
    const selected = agent ? AGENTS.filter(item => item.id === agent) : AGENTS;
    const provider = agent as DesktopExecutorProvider | undefined;
    const inspect = () => agent ? agentIntegrationStatuses(manual, agent) : agentIntegrationStatuses(manual);
    try {
      await Promise.all([
        mode !== "executor" && retryBridgeResult(inspect, signal, background).then(result => {
          if (signal.aborted) return;
          const failure = result.ok ? "" : inspectionErrorKey(result.reason);
          if (!agent && !background) statusDeadlineReached.current = !result.ok && result.reason === "agent_status_timeout";
          setInspection(current => {
            const statuses = { ...current.statuses };
            const errors = { ...current.errors };
            if (!agent) errors.all = failure;
            for (const { id } of selected) {
              if (read.skippedStatuses.has(id)) continue;
              const status = result.ok ? result.data[id] : undefined;
              if (status) {
                statuses[id] = status;
                errors[id] = "";
              } else if (!result.ok || agent) {
                if (statuses[id]) statuses[id] = { ...statuses[id], inspection_unavailable: true, connection: undefined };
                if (agent && failure) errors[id] = failure;
              }
            }
            return { statuses, errors };
          });
        }),
        mode !== "poll" && selected.some(item => item.executorName) &&
          retryBridgeResult(() => executorIntegrationPolicies(provider), signal, background).then(result => {
            if (signal.aborted) return;
            setExecutorChecks(current => {
              const next = { ...current };
              for (const { id, executorName } of selected) {
                if (!executorName || read.skippedPolicies.has(id)) continue;
                const key = id as DesktopExecutorProvider;
                const policy = result.ok ? result.data[key] : undefined;
                next[key] = policy ? { policy } : { ...current[key], failed: true };
              }
              return next;
            });
          }),
        !agent && !background && retryBridgeResult(agentExecutableBindings, signal).then(result => {
          if (signal.aborted) return;
          setBindings(current => result.ok ? {
            paths: { ...result.data, ...Object.fromEntries(
              [...read.changedBindings].map(target => [target, current.paths?.[target]]),
            ) },
            checked: true,
          } : { ...current, error: inspectionErrorKey(result.reason) });
        }),
      ]);
    } finally {
      if (!signal.aborted) {
        reads.current.delete(readScope);
        if (manual) setChecking(current => ({ ...current, [scope]: false }));
      }
    }
  }, [invalidateRefresh]);

  useEffect(() => {
    void refresh("initial");
    const active = reads.current;
    return () => {
      active.forEach(({ controller }) => controller.abort());
      active.clear();
    };
  }, [refresh]);

  useEffect(() => {
    if (guideOpen) return;
    const onFocus = () => {
      if (document.visibilityState !== "visible") return;
      if (pendingAgent) void refresh("verify", pendingAgent);
      else void refresh("focus");
    };
    window.addEventListener("focus", onFocus);
    document.addEventListener("visibilitychange", onFocus);
    let stopped = false;
    let timer: number;
    let attempt = 0;
    const delays = loginAgent ? LOGIN_RECHECK_DELAYS_MS : pendingAgent ? EXTERNAL_CONFIGURATION_RECHECK_DELAYS_MS : [5000];
    const schedule = () => {
      timer = window.setTimeout(async () => {
        if (document.visibilityState === "visible") {
          if (pendingAgent) await refresh("verify", pendingAgent);
          else await refresh("poll");
        }
        if (stopped) return;
        if (pendingAgent && !loginAgent && attempt === delays.length - 1) {
          setExternalConfigurationAgent(null);
          return;
        }
        attempt = Math.min(attempt + 1, delays.length - 1);
        schedule();
      }, delays[attempt]);
    };
    schedule();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      window.removeEventListener("focus", onFocus);
      document.removeEventListener("visibilitychange", onFocus);
    };
  }, [guideOpen, loginAgent, pendingAgent, refresh]);

  useEffect(() => {
    if (externalConfigurationAgent &&
      statuses[externalConfigurationAgent]?.state !== "action_required") {
      setExternalConfigurationAgent(null);
    }
  }, [externalConfigurationAgent, statuses]);

  useEffect(() => {
    if (!pendingLoginAgent) return;
    const login = statuses[pendingLoginAgent]?.login;
    const policy = executorChecks[pendingLoginAgent as DesktopExecutorProvider];
    if (login ? login.state !== "running" : !policy?.failed && policy?.policy?.ready) {
      setPendingLoginAgent(null);
    }
  }, [statuses, executorChecks, pendingLoginAgent]);

  const runAction = async (agent: DesktopAgent, nextAction: DesktopAgentIntegrationAction, restartConfirmed = false) => {
    if (["workbuddy", "codex", "deepseek-harness"].includes(agent) && nextAction === "connect" && !restartConfirmed) {
      openInstallationGuide(agent, true);
      return;
    }
    if (pendingAgentActions.current.has(agent)) return;
    pendingAgentActions.current.add(agent);
    const key = `${agent}:${nextAction}`;
    const failureMessage = nextAction === "login"
      ? t("agentIntegration.loginStates.failed")
      : t(`agentIntegration.setupFeedback.${nextAction === "disconnect" ? "disableFailed" : "enableFailed"}`);
    try {
      invalidateRefresh(agent, nextAction === "login" ? "both" : "status");
      setAction(key);
      const result = await agentIntegrationAction(agent, nextAction);
      if (!result.ok) throw new Error(failureMessage);
      updateStatus(result.data);
      setError("");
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
      setError(failureMessage);
      const checked = await agentIntegrationStatuses(false, agent);
      if (checked.ok && checked.data[agent]) updateStatus(checked.data[agent]);
      if (["codex", "workbuddy", "deepseek-harness"].includes(agent) && restartConfirmed) throw cause;
    } finally {
      pendingAgentActions.current.delete(agent);
      setAction((current) => current === key ? "" : current);
    }
  };

  const runExecutorAction = async (provider: DesktopExecutorProvider, nextAction: DesktopExecutorPolicyAction) => {
    if (pendingAgentActions.current.has(provider)) return;
    const key = `executor:${provider}:${nextAction}`;
    invalidateRefresh(provider, "policy");
    pendingAgentActions.current.add(provider);
    setAction(key);
    const result = await executorIntegrationAction(provider, nextAction).catch(() => ({ ok: false as const }));
    pendingAgentActions.current.delete(provider);
    setAction(current => current === key ? "" : current);
    if (!result.ok) {
      setError(t(`agentIntegration.setupFeedback.${nextAction === "disable" ? "disableFailed" : "enableFailed"}`));
      await refresh("executor", provider);
      return;
    }
    setExecutorChecks(current => ({
      ...current,
      [provider]: { ...current[provider], policy: { ...current[provider]?.policy, ...result.data } },
    }));
    setError("");
    notifyChatExecutorsChanged();
    const agentName = AGENTS.find((agent) => agent.id === provider)?.executorName || provider;
    message.success(t(nextAction === "enable"
      ? "agentIntegration.executorEnableSuccess"
      : "agentIntegration.executorDisableSuccess", { agent: agentName }));
  };

  const saveBinding = async (target: DesktopAgentBindingTarget, path?: string) => {
    setAction(`binding:${target}`);
    const result = path === undefined
      ? await clearAgentExecutable(target)
      : await bindAgentExecutable(target, path);
    setAction("");
    if (!result.ok) {
      setError(result.error instanceof Error ? result.error.message : result.reason);
      return;
    }
    const agent = AGENTS.find(item => item.mcpBindingTarget === target || item.executorBindingTarget === target)?.id;
    invalidateRefresh(agent);
    reads.current.get("all")?.changedBindings.add(target);
    setBindings(current => ({ ...current, paths: { ...current.paths, [target]: result.data.path } }));
    message.success(t(path === undefined
      ? "agentIntegration.executableBindingCleared"
      : "agentIntegration.executableBindingSaved"));
    setManualBindingTarget(null);
    setManualBindingPath("");
    setPendingLoginAgent((current) => current && (target.startsWith(`${current}-`) ||
      (current === "workbuddy" && target === "codebuddy-cli")) ? null : current);
    if (agent) await refresh("verify", agent);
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

  return (
    <div className="agent-integration-page">
      <div className="agent-integration-header">
        <div>
          <Typography.Title level={2}>{t("agentIntegration.title")}</Typography.Title>
          <Typography.Paragraph type="secondary">{t("agentIntegration.mergedDescription")}</Typography.Paragraph>
        </div>
        <Button
          icon={<ReloadOutlined />}
          onClick={() => void refresh("manual")}
          loading={refreshing}
          disabled={refreshing || Boolean(action)}
        >
          {t("common.refresh")}
        </Button>
      </div>

      {[...new Set([checkErrors.all, bindingError])].map(key => key &&
        <Alert key={key} type="error" showIcon message={t(key)} />
      )}
      {error && (
        <Alert type="error" showIcon closable message={t("agentIntegration.operationFailed")}
          description={error} onClose={() => setError("")} />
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
                  mcpPending={!statuses[agent.id] && checkErrors.all === undefined && !checkErrors[agent.id]}
                  executorCheck={executorChecks[agent.id as DesktopExecutorProvider]}
                  expanded={expandedAgents.has(agent.id)}
                  busyAction={action}
                  refreshing={refreshing || Boolean(checking[agent.id])}
                  checkError={checkErrors[agent.id]}
                  bindings={bindings}
                  bindingsPending={!bindingsChecked && !bindingError}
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
                  onRefresh={() => refresh("manual", agent.id)}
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
        onStatus={updateStatus}
        onClose={() => setDSHGuide(null)}
      />}
      {codexGuideOpen && <WorkBuddyInstallationGuide
        agent="codex"
        status={statuses.codex}
        onConnect={() => runAction("codex", "connect", true)}
        onStatus={updateStatus}
        onClose={() => setCodexGuideOpen(false)}
      />}
      {workBuddyGuide && <WorkBuddyInstallationGuide
        status={statuses.workbuddy}
        startWithConnect={workBuddyGuide === "connect"}
        onConnect={() => runAction("workbuddy", "connect", true)}
        onLogin={() => runAction("workbuddy", "login")}
        onStatus={updateStatus}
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
  mcpPending,
  executorCheck,
  expanded,
  busyAction,
  refreshing,
  checkError,
  bindings,
  bindingsPending,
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
  mcpPending: boolean;
  executorCheck?: ExecutorCheck;
  expanded: boolean;
  busyAction: string;
  refreshing: boolean;
  checkError?: string;
  bindings?: BindingMap;
  bindingsPending: boolean;
  onToggle: () => void;
  onMCPAction: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<void>;
  onOpenInstallationGuide: (reconnect?: boolean) => void;
  onExecutorAction: (provider: DesktopExecutorProvider, action: DesktopExecutorPolicyAction) => Promise<void>;
  onBindingAction: (target: DesktopAgentBindingTarget, clear: boolean) => Promise<void>;
  onExternalConfigurationStarted: (agent: DesktopAgent) => void;
  onRefresh: () => Promise<void>;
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
  const executorPolicy = executorCheck?.policy;
  const dsh = agent.id === "deepseek-harness";
  const executorPrepared = Boolean(executorPolicy && (dsh
    ? agentConnectionReady(mcpStatus) : executorPolicy.installed && executorPolicy.ready));
  const executorStatus = !executorCheck ? "agentIntegration.detecting"
    : executorCheck.failed ? "agentIntegration.detectionFailed"
      : executorPolicy?.enabled ? "agentIntegration.enabled"
        : executorPrepared ? "agentIntegration.notEnabled"
          : dsh ? "agentIntegration.dshExecutorConnect" : "agentIntegration.configurationIncomplete";
  const executor: ExecutorControls = {
    status: t(executorStatus),
    ready: Boolean(executorPolicy?.enabled && executorPrepared && !executorCheck?.failed),
    checked: executorPolicy?.enabled ?? false,
    disabled: !executorPolicy?.enabled && !executorPrepared,
    loading: busyAction.startsWith(`executor:${agent.id}:`),
    onChange: (checked: boolean) => void onExecutorAction(agent.id as DesktopExecutorProvider, checked ? "enable" : "disable"),
  };
  const mcpEnabled = mcpState === "enabled";
  const detected = mcpInstalled || mcpEnabled;
  const mcpChecked = mcpStatus?.enabled ?? (mcpEnabled || mcpState === "conflict" || Boolean(mcpStatus?.can_disconnect));
  const mcpCanToggle = mcpStatus?.issue?.code !== "configuration_unreadable" && (mcpState === "ready" || mcpChecked || Boolean(mcpStatus?.can_connect));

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
          <div className="agent-integration-compact">
            {(mcpPrepared || executorPrepared || executorPolicy?.enabled) && (
              <CompactIntegrationControls
                agent={agent}
                mcpClientName={mcpClientName}
                mcpChecked={mcpChecked}
                mcpUnknown={mcpStatus?.issue?.code === "configuration_unreadable"}
                mcpConnectionStatus={t(agentConnectionStatusKey(mcpStatus, mcpChecked), { agent: mcpStatus?.display_name || agent.name })}
                mcpConnected={agentConnectionReady(mcpStatus)}
                mcpCanToggle={mcpCanToggle}
                showMcp={mcpPrepared}
                executor={agent.executorName && (executorPrepared || executorPolicy?.enabled) ? executor : undefined}
                showExecutorStatus={Boolean(executorCheck?.failed)}
                busyAction={busyAction}
                onMCPAction={onMCPAction}
                t={t}
              />
            )}
            {(!mcpPrepared || agent.executorName && !executorPrepared && !executorPolicy?.enabled) && (
              <CollapsedDetectionSummary
                agent={agent}
                mcpStatus={mcpPrepared ? undefined : mcpStatus}
                executorPolicy={executorPolicy}
                executorStatus={executor.status}
                showExecutor={Boolean(agent.executorName && !executorPrepared && !executorPolicy?.enabled)}
                executorFailed={Boolean(executorCheck?.failed)}
                t={t}
              />
            )}
          </div>
        )}
        <Tag className={`agent-integration-install-tag ${detected ? "is-installed" : mcpPending ? "" : "is-missing"}`}>
          {t(!mcpStatus ? mcpPending ? "agentIntegration.detecting" : "agentIntegration.detectionFailed"
            : detected ? "agentIntegration.installed" : "agentIntegration.notInstalled")}
        </Tag>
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

      {checkError && <Alert type="error" showIcon message={t(checkError)} />}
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
            executor={executor}
            executorPolicy={executorPolicy}
            mcpPending={mcpPending}
            executorPrepared={executorPrepared}
            busyAction={busyAction}
            bindings={bindings}
            onMCPAction={onMCPAction}
            onOpenInstallationGuide={onOpenInstallationGuide}
            onBindingAction={onBindingAction}
            onExternalConfigurationStarted={onExternalConfigurationStarted}
            t={t}
          />
          <div className="agent-integration-card-footer">
            <span><InfoCircleFilled />{t(bindingsPending && (agent.mcpBindingTarget || agent.executorBindingTarget)
              ? "agentIntegration.checkingExecutableBindings" : "agentIntegration.guideFooter")}</span>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => void onRefresh()}
              loading={refreshing}
              disabled={refreshing || busyAction.startsWith(`${agent.id}:`) || busyAction.startsWith(`executor:${agent.id}:`)}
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
  showExecutor,
  executorFailed,
  t,
}: {
  agent: AgentDefinition;
  mcpStatus?: DesktopAgentIntegrationStatus;
  executorStatus: string;
  executorPolicy?: DesktopExecutorPolicy;
  showExecutor: boolean;
  executorFailed: boolean;
  t: TFunction;
}) {
  const items = (mcpStatus?.requirements || []).map((requirement) => ({
    id: requirement.id,
    label: t(`agentIntegration.requirements.${requirement.id}.${requirement.satisfied ? "ready" : "missing"}`, {
      defaultValue: requirement.description,
    }),
    ready: requirement.satisfied,
  }));
  if (showExecutor && (agent.id === "deepseek-harness" || !executorPolicy || executorFailed)) {
    items.push({ id: "executor", label: executorStatus, ready: false });
  } else if (showExecutor && executorPolicy) {
    const { installed = false, ready = false } = executorPolicy;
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
  }
  if (mcpStatus && (mcpStatus.inspection_unavailable || ["error", "conflict"].includes(mcpStatus.state) || mcpStatus.issue)) {
    items.push({ id: "mcp-error", label: t(agentConnectionStatusKey(mcpStatus, Boolean(mcpStatus.enabled)), { agent: mcpStatus.display_name || agent.name }), ready: false });
  }
  if (!items.length) return null;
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
  showMcp,
  executor,
  showExecutorStatus,
  busyAction,
  onMCPAction,
  t,
}: {
  agent: AgentDefinition;
  mcpClientName: string;
  mcpChecked: boolean;
  mcpUnknown: boolean;
  mcpConnectionStatus: string;
  mcpConnected: boolean;
  mcpCanToggle: boolean;
  showMcp: boolean;
  executor?: ExecutorControls;
  showExecutorStatus: boolean;
  busyAction: string;
  onMCPAction: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<void>;
  t: TFunction;
}) {
  const methods = showMcp ? [{
    id: "mcp",
    title: t(agent.id === "workbuddy" ? "agentIntegration.workbuddyModeTitle" : agent.id === "codex" ? "agentIntegration.codexModeTitle" : "agentIntegration.mcpModeTitle", { agent: mcpClientName }),
    description: t(agent.id === "workbuddy" ? "agentIntegration.workbuddyModeDescription" : agent.id === "codex" ? "agentIntegration.codexModeDescription" : "agentIntegration.mcpModeDescription", { agent: mcpClientName }),
    status: mcpConnectionStatus,
    ready: mcpConnected,
    checked: mcpUnknown ? undefined : mcpChecked,
    disabled: !mcpChecked && !mcpCanToggle,
    loading: busyAction === `${agent.id}:connect` || busyAction === `${agent.id}:disconnect`,
    onChange: (checked: boolean): void => void onMCPAction(agent.id, checked ? "connect" : "disconnect"),
  }] : [];
  if (executor) {
    methods.push({
      id: "executor",
      title: t("agentIntegration.executorModeTitle", { agent: agent.executorName }),
      description: t("agentIntegration.executorModeDescription", { agent: agent.executorName }),
      ...executor,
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
            <span>{method.id === "executor" && showExecutorStatus ? method.status : method.title}</span>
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

function AgentConfigurationFlow({
  agent,
  mcpStatus,
  executor,
  executorPolicy,
  mcpPending,
  executorPrepared,
  busyAction,
  bindings,
  onMCPAction,
  onOpenInstallationGuide,
  onBindingAction,
  onExternalConfigurationStarted,
  t,
}: {
  agent: AgentDefinition;
  mcpStatus?: DesktopAgentIntegrationStatus;
  executor: ExecutorControls;
  executorPolicy?: DesktopExecutorPolicy;
  mcpPending: boolean;
  executorPrepared: boolean;
  busyAction: string;
  bindings?: BindingMap;
  onMCPAction: (agent: DesktopAgent, action: DesktopAgentIntegrationAction) => Promise<void>;
  onOpenInstallationGuide: (reconnect?: boolean) => void;
  onBindingAction: (target: DesktopAgentBindingTarget, clear: boolean) => Promise<void>;
  onExternalConfigurationStarted: (agent: DesktopAgent) => void;
  t: TFunction;
}) {
  const mcpState = mcpStatus?.state || "requirements_missing";
  const mcpRequirements = mcpStatus?.requirements || [];
  const mcpPrepared = mcpRequirements.length > 0 && mcpRequirements.every((item) => item.satisfied);
  const mcpEnabled = mcpState === "enabled";
  const mcpChecked = mcpStatus?.enabled ?? (mcpEnabled || mcpState === "conflict" || Boolean(mcpStatus?.can_disconnect));
  const mcpCanToggle = mcpStatus?.issue?.code !== "configuration_unreadable" && (mcpState === "ready" || mcpChecked || Boolean(mcpStatus?.can_connect));
  const retryDisconnect = mcpStatus?.retry_action === "disconnect";
  const quitRequired = requiresAgentQuit(mcpStatus);
  const disconnectPending = isDisconnectPending(mcpStatus);
  const waitingForAction = quitRequired || disconnectPending;
  const mcpBindingConfigured = Boolean(agent.mcpBindingTarget && bindings?.[agent.mcpBindingTarget]);
  const mcpInstallationMissing = mcpRequirements.length > 0 && !mcpRequirements[0].satisfied;

  const executorSupported = Boolean(agent.executorName);
  const executorInstalled = Boolean(executorPolicy?.installed);
  const executorReady = Boolean(executorPolicy?.ready);
  const executorBindingConfigured = Boolean(
    agent.executorBindingTarget && bindings?.[agent.executorBindingTarget],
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
    if (!target) return null;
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
        <Button size="small" disabled={busyAction !== ""} onClick={() => onOpenInstallationGuide(true)}>
          {t(`agentIntegration.${agent.id === "deepseek-harness" ? "dshInstallGuide" : agent.id === "codex" ? "codexInstallGuide" : "workbuddyInstallGuide"}.reconnect`)}
        </Button>
      )}
      {mcpStatus && !mcpPrepared && !mcpEnabled && (
        <Button size="small" icon={<LinkOutlined />} {...externalLinkProps(agent.installURL)} target="_blank">
          {t("agentIntegration.viewInstallGuide")}
        </Button>
      )}
      {mcpStatus?.action?.kind === "login" && (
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
      {mcpStatus?.action?.kind === "open_url" && mcpStatus.action.url && (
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
      {bindingActions(agent.mcpBindingTarget, mcpInstallationMissing, mcpBindingConfigured)}
    </Space>
  );

  const executorActions = executorSupported ? (
    <Space wrap size={8}>
      {executorPolicy && !executorInstalled && (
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
      {bindingActions(agent.executorBindingTarget, Boolean(executorPolicy && !executorInstalled), executorBindingConfigured)}
    </Space>
  ) : null;

  const preparation = (
    <>
      <ConfigurationStage
        step={1}
        title={t("agentIntegration.clientStageTitle", { agent: mcpClientName })}
        ready={mcpPrepared}
        status={mcpPrepared
          ? t("agentIntegration.stageReady")
          : mcpStatus ? t("agentIntegration.stageActionRequired") : ""}
        help={(
          <ConfigurationHelp
            title={t("agentIntegration.mcpGuideTitle", { agent: mcpClientName })}
            steps={mcpGuideSteps}
          />
        )}
      >
        {mcpStatus && <RequirementList
          requirements={mcpRequirements.map((requirement) => ({
            id: requirement.id,
            label: t(`agentIntegration.requirements.${requirement.id}.${requirement.satisfied ? "ready" : "missing"}`, {
              defaultValue: requirement.description,
            }),
            ready: requirement.satisfied,
          }))}
          emptyLabel={t("agentIntegration.waitingForDetection")}
        />}
        {mcpActions}

      </ConfigurationStage>

      {executorSupported && agent.id !== "deepseek-harness" && (
        <ConfigurationStage
          step={2}
          title={t("agentIntegration.executorStageTitle", { agent: agent.executorName })}
          ready={executorPrepared}
          status={executorPrepared
            ? t("agentIntegration.stageReady")
            : executorPolicy ? t("agentIntegration.stageActionRequired") : ""}
          help={(
            <ConfigurationHelp
              title={t("agentIntegration.executorGuideTitle", { agent: agent.executorName })}
              steps={executorGuideSteps}
              privacy={t("agentIntegration.sessionPrivacyNotice", { agent: agent.executorName })}
            />
          )}
        >
          {executorPolicy && <RequirementList
            requirements={[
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
          />}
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
        ready={agentConnectionReady(mcpStatus) || executor.ready}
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
            status={mcpStatus
              ? t(agentConnectionStatusKey(mcpStatus, mcpChecked), { agent: mcpStatus.display_name || agent.name })
              : t(mcpPending ? "agentIntegration.detecting" : "agentIntegration.detectionFailed")}
            ready={agentConnectionReady(mcpStatus)}
            disabled={!mcpCanToggle}
            loading={busyAction === `${agent.id}:connect` || busyAction === `${agent.id}:disconnect`}
            checked={!mcpStatus || mcpStatus.issue?.code === "configuration_unreadable" ? undefined : mcpChecked}
            onChange={(checked) => void onMCPAction(agent.id, checked ? "connect" : "disconnect")}
          />
          {executorSupported && (
            <IntegrationMethod
              title={t("agentIntegration.executorModeTitle", { agent: agent.executorName })}
              description={t("agentIntegration.executorModeDescription", { agent: agent.executorName })}
              {...executor}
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
        {mcpStatus && !mcpCanToggle && (!executorSupported || executorPolicy && !executorPrepared) && (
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
