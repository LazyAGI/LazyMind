import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConfigProvider } from "antd";
import type { DesktopAgent, DesktopAgentIntegrationStatus } from "@/runtime/desktopBridge";

import { createInstance } from "i18next";
import zhCN from "@/i18n/locales/zh-CN";
import enUS from "@/i18n/locales/en-US";
import AgentIntegrationPage from "./AgentIntegrationPage";

const retryI18n = createInstance();

const mocks = vi.hoisted(() => ({
  statuses: vi.fn(),
  action: vi.fn(),
  executors: vi.fn(),
  executorPolicies: vi.fn(),
  executorAction: vi.fn(),
  bindings: vi.fn(),
  bind: vi.fn(),
  clearBinding: vi.fn(),
  selectExecutable: vi.fn(),
  platform: vi.fn(),
  capabilities: vi.fn(),
  invocations: vi.fn(),
  setCapability: vi.fn(),
  nodeDependencyStatus: vi.fn(),
}));

vi.mock("@/runtime/desktopBridge", () => ({
  getExternalBrowserBridge: () => undefined,
  agentIntegrationStatuses: mocks.statuses,
  agentIntegrationAction: mocks.action,
  executorIntegrationPolicies: mocks.executorPolicies,
  executorIntegrationAction: mocks.executorAction,
  agentExecutableBindings: mocks.bindings,
  bindAgentExecutable: mocks.bind,
  clearAgentExecutable: mocks.clearBinding,
  selectExecutable: mocks.selectExecutable,
  getDesktopPlatform: mocks.platform,
}));

vi.mock("@/modules/chat/utils/request", () => ({
  ConversationSettingsApi: () => ({ listChatExecutors: mocks.executors }),
}));

vi.mock("./externalCapabilitiesApi", () => ({
  loadExternalCapabilities: mocks.capabilities,
  loadExternalCapabilityInvocations: mocks.invocations,
  setExternalCapabilityGrant: mocks.setCapability,
}));

vi.mock("@/modules/modelProvider/api/systemDependencies", () => ({
  getNodeDependencyStatus: mocks.nodeDependencyStatus,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, options?: { defaultValue?: string; agent?: string; count?: number }) => {
      if (key.startsWith("chat.executorUnavailableReason.") || key.startsWith("agentIntegration.quitRequired.") || key.startsWith("agentIntegration.dshErrors.") || key.startsWith("agentIntegration.repairRequest.")) return retryI18n.t(key, options);
      if (key.startsWith("agentIntegration.executablePathPlaceholder") || ["agentIntegration.retryDisconnection", "agentIntegration.connected", "agentIntegration.enabledPendingConnection"].includes(key) || key.startsWith("agentIntegration.workbuddyInstallGuide.") || key.startsWith("agentIntegration.codexInstallGuide.") || key.startsWith("agentIntegration.dshInstallGuide.") || key.startsWith("agentIntegration.workbuddyErrors.") || key.startsWith("agentIntegration.connectionErrors.") || key.startsWith("agentIntegration.connectionIssues.") || key.startsWith("agentIntegration.setupFeedback.") || key.startsWith("agentIntegration.waitingForApplication") || key.startsWith("agentIntegration.loginStates.") ||
        key.startsWith("agentIntegration.cliSources.") || ["agentIntegration.selectedCLI", "agentIntegration.reselectCLI"].includes(key)) {
        return retryI18n.t(key, options);
      }
      const agent = options?.agent || "Agent";
      const values: Record<string, string> = {
        "common.refresh": "刷新",
        "common.save": "保存",
        "common.cancel": "取消",
        "agentIntegration.title": "外部 Agent 集成",
        "agentIntegration.statusTimedOut": zhCN.agentIntegration.statusTimedOut,
        "agentIntegration.mergedDescription": "双向集成说明",
        "agentIntegration.capabilityHistoryTitle": "外部调用记录",
        "agentIntegration.capabilityHistoryDescription": "调用统计说明",
        "agentIntegration.capabilityHistoryTotal": "总调用次数",
        "agentIntegration.capabilityHistoryModels": "模型调用",
        "agentIntegration.capabilityHistoryTools": "工具调用",
        "agentIntegration.capabilityHistoryFailed": "失败调用",
        "agentIntegration.capabilityHistoryModel": "模型",
        "agentIntegration.capabilityHistoryTool": "工具",
        "agentIntegration.capabilityHistoryCalls": `${options?.count || 0} 次`,
        "agentIntegration.capabilityHistoryCaller": "调用方",
        "agentIntegration.capabilityHistoryCapability": "能力",
        "agentIntegration.capabilityHistoryStatus": "状态",
        "agentIntegration.capabilityHistoryUsage": "用量",
        "agentIntegration.capabilityHistoryResult": "调用结果",
        "agentIntegration.capabilityHistoryViewResult": "查看结果",
        "agentIntegration.capabilityHistoryResultTitle": `调用结果 · ${options?.defaultValue || "Qwen/Qwen3.8-Flash-Next"}`,
        "agentIntegration.capabilityHistoryFailureReason": "失败原因",
        "agentIntegration.capabilityHistoryResultTruncated": "结果已截断",
        "agentIntegration.capabilityHistoryTime": "调用时间",
        "agentIntegration.capabilityHistoryStatus_succeeded": "成功",
        "agentIntegration.capabilityHistoryStatus_failed": "失败",
        "agentIntegration.capabilityHistoryStatus_running": "执行中",
        "agentIntegration.installed": "已安装",
        "agentIntegration.notInstalled": "未安装",
        "agentIntegration.detectedSummary": `已检测到 ${agent}`,
        "agentIntegration.singleDirectionSummary": `${agent} 已检测，仅支持接入 LazyMind MCP`,
        "agentIntegration.missingSummary": `尚未检测到 ${agent}`,
        "agentIntegration.waitingForDetection": "等待检测结果",
        "agentIntegration.viewInstallGuide": "查看安装指南",
        "agentIntegration.viewExecutorGuide": "查看执行器安装指南",
        "agentIntegration.mcpModeTitle": `${agent} 使用 LazyMind MCP`,
        "agentIntegration.codexModeTitle": "Codex 桌面端使用 LazyMind",
        "agentIntegration.codexModeDescription": "允许 Codex 桌面端使用 LazyMind",
        "agentIntegration.mcpModeDescription": "调用 LazyMind 能力",
        "agentIntegration.executorModeTitle": `LazyMind 调用 ${agent}`,
        "agentIntegration.executorModeDescription": "调用外部 Agent 能力",
        "agentIntegration.mcpGuideTitle": `配置教程：让 ${agent} 使用 LazyMind`,
        "agentIntegration.executorGuideTitle": `配置教程：让 LazyMind 调用 ${agent}`,
        "agentIntegration.clientStageTitle": `${agent} 准备`,
        "agentIntegration.executorStageTitle": `${agent} 执行器准备`,
        "agentIntegration.integrationStageTitle": "集成方式",
        "agentIntegration.stageReady": "配置已完成",
        "agentIntegration.stageActionRequired": "尚有配置待完成",
        "agentIntegration.chooseIntegrationMode": "完成对应配置后可启用",
        "agentIntegration.executorAccountReady": "执行器账号已登录",
        "agentIntegration.executorWaitingForInstall": `请先安装 ${agent}`,
        "agentIntegration.completeConfigurationHint": "请先完成对应流程的配置",
        "agentIntegration.notEnabled": "未启用",
        "agentIntegration.enabled": "已启用",
        "agentIntegration.awaitingConfirmation": "等待确认",
        "agentIntegration.configurationIncomplete": "配置未完成",
        "agentIntegration.configurationIssue": "配置异常",
        "agentIntegration.connectionRequired": "待连接",
        "agentIntegration.bridgeUnavailable": "本机助理桥接器未运行",
        "agentIntegration.bridgePlatformMismatch": "当前检测到的是 WSL/Linux 助理桥接器，请启动 Windows 原生桥接器。",
        "agentIntegration.bridgeVersionMismatch": zhCN.agentIntegration.bridgeVersionMismatch,
        "agentIntegration.sessionPrivacyNotice": `启用后，LazyMind 会读取 ${agent} 的本机会话信息；关闭后停止读取。`,
        "agentIntegration.guideFooter": "完成后重新检测",
        "agentIntegration.checkAgain": "重新检测",
        "agentIntegration.login": "登录",
        "agentIntegration.openLoginTerminal": "打开登录终端",
        "agentIntegration.workbuddyModeTitle": "WorkBuddy 使用 LazyMind",
        "agentIntegration.workbuddyModeDescription": "允许 WorkBuddy 调用 LazyMind",
        "agentIntegration.workbuddyRestartHint": "启用时将重启 WorkBuddy",
        "agentIntegration.openWorkBuddy": "打开 WorkBuddy 登录",
        "agentIntegration.workbuddyRuntimeReady": "已检测到 WorkBuddy 内置 CLI",
        "agentIntegration.workbuddyRuntimeMissing": "未找到 WorkBuddy 内置 CLI",
        "agentIntegration.workbuddySignInReused": "CLI 已复用 WorkBuddy 桌面端登录",
        "agentIntegration.workbuddySignInRequired": "请打开 WorkBuddy 完成登录",
        "agentIntegration.workbuddyRuntimeUnavailable": "WorkBuddy CLI 当前不可用",
        "agentIntegration.interactiveLoginHint": `${agent} 不提供独立的自动登录命令；请输入 /login`,
        "agentIntegration.continueInAgent": `前往 ${agent} 完成`,
        "agentIntegration.executorDetectionReady": "本机 Agent 检测服务已就绪",
        "agentIntegration.executorConnecting": "正在连接",
        "agentIntegration.executorSessionExpired": "LazyMind 登录已失效，请重新登录",
        "agentIntegration.executorBridgeUnavailable": "本机助理连接失败，请重新检测",
        "agentIntegration.executorHostStateStale": "对话服务尚未同步当前 CLI 状态",
        "agentIntegration.executorLoginRequired": "需要登录",
        "agentIntegration.executorStatusCheckFailed": "登录状态检测失败",
        "agentIntegration.compactDetectionStatus": "检测情况",
        "agentIntegration.compactCLIInstalled": "CLI 已安装",
        "agentIntegration.compactCLIMissing": "CLI 未安装",
        "agentIntegration.compactCLILoggedIn": "CLI 已登录",
        "agentIntegration.compactCLINotLoggedIn": "CLI 未登录",
        "agentIntegration.compactHostSynchronized": "对话服务已同步",
        "agentIntegration.compactHostStale": "对话服务状态未同步",
        "agentIntegration.mcpClients.codex": "Codex 桌面端",
        "agentIntegration.mcpClients.cursor": "Cursor 桌面版",
        "agentIntegration.mcpClients.workbuddy": "WorkBuddy 桌面版",
        "agentIntegration.mcpClients.raccoon": "商汤小浣熊桌面版",
        "agentIntegration.mcpClients.traework": "TRAE Work 桌面版",
        "agentIntegration.mcpClients.deepseek-harness": "DeepSeek Harness Web",
        "agentIntegration.requirements.dsh_web.ready": "DeepSeek Harness Web 已安装",
        "agentIntegration.requirements.dsh_web.missing": "DeepSeek Harness Web 未安装",
        "agentIntegration.requirements.dsh_web_initialized.ready": "DeepSeek Harness Web 已完成首次启动",
        "agentIntegration.requirements.dsh_web_initialized.missing": "DeepSeek Harness Web 尚未完成首次启动",
        "agentIntegration.requirements.workbuddy_desktop.missing": "WorkBuddy 桌面版未安装",
        "agentIntegration.requirements.workbuddy_desktop_initialized.missing": "WorkBuddy 桌面版尚未完成首次启动",
        "agentIntegration.locateApplication": "定位桌面应用",
        "agentIntegration.locateCLI": "定位 CLI",
        "agentIntegration.enterExecutablePath": "输入本机路径",
        "agentIntegration.executablePathTitle": "配置本机程序路径",
        "agentIntegration.executablePathDescription": "输入运行 Docker 的主机上的完整可执行文件路径",
        "agentIntegration.restoreAutoDetection": "恢复自动检测",
        "agentIntegration.operationFailed": "操作未完成",
        "agentIntegration.loginStarted": `已打开 ${agent} 登录流程`,
        "agentIntegration.interactiveLoginStarted": `已打开 ${agent} 交互终端`,
        "agentIntegration.enableSuccess": `${agent} 已配置 MCP`,
        "agentIntegration.disconnectSuccess": `已移除 ${agent} MCP`,
        "agentIntegration.executorEnableSuccess": `已允许 LazyMind 使用 ${agent}`,
        "agentIntegration.executorDisableSuccess": `已停止 LazyMind 使用 ${agent}`,
        "agentIntegration.executableBindingSaved": "已保存本机程序路径",
        "agentIntegration.executableBindingCleared": "已恢复自动检测",
        "agentIntegration.guides.codex.mcp.install": "安装 Codex 桌面端",
        "agentIntegration.guides.codex.mcp.connect": "开启 MCP 开关",
        "agentIntegration.guides.codex.mcp.verify": "在 Codex 中验证工具",
        "agentIntegration.guides.codex.executor.install": "安装 Codex CLI",
        "agentIntegration.guides.codex.executor.login": "执行 codex login",
        "agentIntegration.guides.codex.executor.enable": "开启执行器开关",
      };
      return values[key] ?? options?.defaultValue ?? key;
    },
  }),
}));

const readyCodexStatus = {
  agent: "codex",
  display_name: "Codex",
  state: "ready",
  requirements: [
    { id: "codex_desktop", description: "Codex Desktop installed", satisfied: true },
    { id: "codex_desktop_initialized", description: "Codex Desktop initialized", satisfied: true },
  ],
};

const readyCodexExecutor = {
  id: "codex",
  display_name: "Codex CLI",
  kind: "external",
  installed: true,
  host_online: true,
  available: false,
  unavailable_reason: "Disabled in LazyMind settings",
};

function expandAgent(id: string) {
  const panel = screen.getByTestId(`agent-panel-${id}`);
  const toggle = panel.querySelector<HTMLButtonElement>(".agent-integration-card-toggle");
  expect(toggle).not.toBeNull();
  if (toggle?.getAttribute("aria-expanded") === "false") fireEvent.click(toggle);
  return panel;
}

const inboundAgents = ["codex", "cursor", "workbuddy", "raccoon", "traework", "deepseek-harness"] as const;
const inboundAgentNames: Record<DesktopAgent, string> = {
  codex: "Codex", cursor: "Cursor", workbuddy: "WorkBuddy", raccoon: "Raccoon", traework: "TRAE Work", "deepseek-harness": "DeepSeek Harness",
};

function connectedInboundStatus(agent: DesktopAgent): DesktopAgentIntegrationStatus {
  return {
    agent, display_name: inboundAgentNames[agent], state: "enabled", enabled: true, can_connect: true, can_disconnect: true,
    requirements: [{ id: "installed", description: "Desktop app installed", satisfied: true }],
    connection: { mcp_configured: true, mcp_trusted: true, mcp_enabled: true,
      control_ready: true, runtime_state: "connected",
      ...((agent === "codex" || agent === "workbuddy") && { lazymind_state: "connected" }), presentation_status: "available" },
  };
}

describe("AgentIntegrationPage", () => {
  afterEach(() => { vi.useRealTimers(); });
  beforeEach(async () => {
    await retryI18n.init({
      lng: "zh-CN", fallbackLng: false,
      resources: { "zh-CN": { translation: zhCN }, "en-US": { translation: enUS } },
    });
    Object.values(mocks).forEach((mock) => mock.mockReset());
    mocks.nodeDependencyStatus.mockResolvedValue({ installed: true, installSupported: true });
    mocks.platform.mockReturnValue("win32");
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: readyCodexStatus } });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [readyCodexExecutor] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: {
        codex: { provider: "codex", enabled: false, installed: true, ready: true },
        cursor: { provider: "cursor", enabled: false, installed: false, ready: false },
        workbuddy: { provider: "workbuddy", enabled: false, installed: false, ready: false },
      },
    });
    mocks.bindings.mockResolvedValue({ ok: true, data: {} });
    mocks.capabilities.mockResolvedValue({ agent: "codex", capabilities: [] });
    mocks.invocations.mockResolvedValue({
      invocations: [],
      total: 0,
      summary: { total: 0, succeeded: 0, failed: 0, running: 0, model_calls: 0, tool_calls: 0, capabilities: [] },
    });
    mocks.setCapability.mockResolvedValue(undefined);
  });

  it("opens and focuses the integration card requested by the chat guide", async () => {
    const { rerender } = render(<AgentIntegrationPage agentId="deepseek-harness" />);
    const dsh = within(screen.getByTestId("agent-panel-deepseek-harness")).getByRole("button", { name: "DeepSeek Harness" });
    expect(dsh).toHaveAttribute("aria-expanded", "true");
    expect(dsh).toHaveFocus();
    rerender(<AgentIntegrationPage agentId="cursor" />);
    const cursor = within(screen.getByTestId("agent-panel-cursor")).getByRole("button", { name: "Cursor" });
    await waitFor(() => expect(cursor).toHaveAttribute("aria-expanded", "true"));
    expect(cursor).toHaveFocus();
  });

  describe("DSH outbound execution", () => {
    const id = "deepseek-harness";
    const inbound = { name: "DeepSeek Harness Web 使用 LazyMind MCP" };
    const outbound = { name: "LazyMind 调用 DeepSeek Harness" };
    const disabledPolicy = { provider: id, enabled: false };
    const host = { id, display_name: "DeepSeek Harness", kind: "external", available: false, host_online: true, installed: true };

    beforeEach(() => {
      mocks.statuses.mockResolvedValue({ ok: true, data: { [id]: connectedInboundStatus(id) } });
    });

    it.each([
      ["older plugin", false, true, undefined],
      ["older bridge", true, false, "not_activated"],
      ["unavailable default model", true, true, "model_unavailable"],
      ["missing login", true, true, "login_required"],
      ["failed runtime check", true, true, "unavailable"],
    ])("keeps inbound working while outbound is blocked by %s", async (_, reported, policy, reason) => {
      mocks.executorPolicies.mockResolvedValue({ ok: true, data: policy ? { [id]: disabledPolicy } : {} });
      mocks.executors.mockResolvedValue({ data: { data: { executors: reported ? [{ ...host, unavailable_reason_code: reason }] : [] } } });
      render(<AgentIntegrationPage agentId={id} />);
      const panel = within(screen.getByTestId(`agent-panel-${id}`));
      await waitFor(() => expect(panel.getByRole("switch", inbound)).toBeChecked());
      await waitFor(() => expect(mocks.executors).toHaveBeenCalled());
      const toggle = panel.getByRole("switch", outbound);
      expect(toggle).toBeDisabled();
      if (reason && reason !== "not_activated") {
        expect(toggle.closest(".agent-integration-method")).toHaveTextContent(retryI18n.t(`chat.executorUnavailableReason.${reason}`));
      }
      expect(mocks.executorAction).not.toHaveBeenCalled();
    });

    it("changes only the outbound policy when a healthy plugin is waiting for activation", async () => {
      mocks.executorPolicies.mockResolvedValue({ ok: true, data: { [id]: disabledPolicy } });
      mocks.executors.mockResolvedValue({ data: { data: { executors: [{ ...host, unavailable_reason_code: "not_activated" }] } } });
      mocks.executorAction.mockImplementation(async () => {
        const enabled = { ...disabledPolicy, enabled: true };
        mocks.executorPolicies.mockResolvedValue({ ok: true, data: { [id]: enabled } });
        mocks.executors.mockResolvedValue({ data: { data: { executors: [{ ...host, available: true }] } } });
        return { ok: true, data: enabled };
      });
      render(<AgentIntegrationPage agentId={id} />);
      const panel = within(screen.getByTestId(`agent-panel-${id}`));
      const toggle = panel.getByRole("switch", outbound);
      await waitFor(() => expect(toggle).toBeEnabled());
      expect(toggle).not.toBeChecked();
      fireEvent.click(toggle);
      await waitFor(() => expect(toggle).toBeChecked());
      expect(mocks.executorAction).toHaveBeenCalledWith(id, "enable");
      expect(mocks.statuses).toHaveBeenCalledTimes(1);
      expect(mocks.executorPolicies).toHaveBeenLastCalledWith(id);
      expect(mocks.executors).toHaveBeenLastCalledWith(expect.objectContaining({ params: { provider: id } }));
      expect(panel.getByRole("switch", inbound)).toBeChecked();
      expect(mocks.action).not.toHaveBeenCalled();
    });

    it("updates the enabled DSH card when its heartbeat arrives after the initial checks", async () => {
      vi.useFakeTimers();
      mocks.executorPolicies.mockResolvedValue({ ok: true, data: { [id]: { ...disabledPolicy, enabled: true } } });
      mocks.executors.mockResolvedValue({ data: { data: { executors: [{ ...host, installed: false, host_online: false, unavailable_reason_code: "host_offline" }] } } });
      render(<AgentIntegrationPage agentId={id} />);
      await act(async () => { await vi.advanceTimersByTimeAsync(3_000); });
      const panel = within(screen.getByTestId(`agent-panel-${id}`));
      const toggle = panel.getByRole("switch", outbound);
      const status = toggle.closest(".agent-integration-method")!.querySelector(".agent-integration-method-status");
      expect(toggle).toBeChecked();
      expect(status).not.toHaveTextContent(/^已启用$/);

      mocks.executors.mockResolvedValue({ data: { data: { executors: [{ ...host, available: true }] } } });
      await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
      expect(status).toHaveTextContent(/^已启用$/);
      expect(mocks.executorAction).not.toHaveBeenCalled();
    });

    it("reads the saved DSH execution permission again when returning to settings", async () => {
      mocks.executorPolicies.mockResolvedValue({ ok: true, data: { [id]: disabledPolicy } });
      mocks.executors.mockResolvedValue({ data: { data: { executors: [{ ...host, unavailable_reason_code: "not_activated" }] } } });
      render(<AgentIntegrationPage agentId={id} />);
      const toggle = within(screen.getByTestId(`agent-panel-${id}`)).getByRole("switch", outbound);
      await waitFor(() => expect(toggle).toBeEnabled());
      expect(toggle).not.toBeChecked();

      mocks.executorPolicies.mockResolvedValue({ ok: true, data: { [id]: { ...disabledPolicy, enabled: true } } });
      mocks.executors.mockResolvedValue({ data: { data: { executors: [{ ...host, available: true }] } } });
      fireEvent.focus(window);
      await waitFor(() => expect(toggle).toBeChecked());
      expect(mocks.executorAction).not.toHaveBeenCalled();
    });
  });

  describe("uniform inbound connection status", () => {
    it.each(inboundAgents)("shows verified %s inbound connections as connected", async (agent) => {
      const status = connectedInboundStatus(agent);
      mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
      render(<AgentIntegrationPage />);
      const panel = expandAgent(agent);
      const toggle = await within(panel).findByRole("switch", { name: /使用 LazyMind/ });
      await waitFor(() => expect(toggle).toBeChecked());
      const method = toggle.closest<HTMLElement>(".agent-integration-method");
      expect(method).not.toBeNull();
      expect(method?.querySelector(".agent-integration-method-status")).toHaveTextContent("已连接");
      expect(method).toHaveClass("is-ready");
      expect(mocks.action).not.toHaveBeenCalled();
    });

    it.each(inboundAgents.flatMap(agent => (["unavailable", "missing"] as const).map(connection => ({ agent, connection }))))(
      "keeps enabled $agent pending without verified connection evidence ($connection)", async ({ agent, connection }) => {
        const healthy = connectedInboundStatus(agent);
        const status: DesktopAgentIntegrationStatus = { ...healthy,
          connection: connection === "missing" ? undefined : { ...healthy.connection!, control_ready: false, runtime_state: "unavailable" } };
        mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
        render(<AgentIntegrationPage />);
        const panel = expandAgent(agent);
        const toggle = await within(panel).findByRole("switch", { name: /使用 LazyMind/ });
        await waitFor(() => expect(toggle).toBeChecked());
        const method = toggle.closest<HTMLElement>(".agent-integration-method");
        expect(method).not.toBeNull();
        expect(method?.querySelector(".agent-integration-method-status")).toHaveTextContent("已启用，待连接");
        expect(method).not.toHaveClass("is-ready");
        expect(within(panel).queryByText("已连接")).not.toBeInTheDocument();
        expect(toggle).toBeEnabled();
        expect(mocks.action).not.toHaveBeenCalled();
      },
    );

    it.each(inboundAgents)("keeps the specific %s account issue above waiting without disabling inbound access", async (agent) => {
      const healthy = connectedInboundStatus(agent);
      const status: DesktopAgentIntegrationStatus = { ...healthy, issue: { code: "pairing_account_mismatch" },
        connection: { ...healthy.connection!, control_ready: false, runtime_state: "waiting" } };
      mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
      render(<AgentIntegrationPage />);
      const panel = expandAgent(agent);
      const toggle = await within(panel).findByRole("switch", { name: /使用 LazyMind/ });
      await waitFor(() => expect(toggle).toBeChecked());
      const method = toggle.closest<HTMLElement>(".agent-integration-method");
      expect(method).not.toBeNull();
      expect(method?.querySelector(".agent-integration-method-status")).toHaveTextContent("配对账号不一致");
      expect(method?.querySelector(".agent-integration-method-status")).not.toHaveTextContent(/Codex|WorkBuddy|DeepSeek Harness|\bDSH\b/i);
      expect(method).not.toHaveClass("is-ready");
      if (["codex", "workbuddy", "deepseek-harness"].includes(agent)) {
        const group = agent === "codex" ? "connectionErrors" : agent === "workbuddy" ? "workbuddyErrors" : "dshErrors";
        expect(await within(panel).findByRole("alert")).toHaveTextContent(retryI18n.t(`agentIntegration.${group}.pairing_account_mismatch`, { agent: status.display_name }));
      }
      expect(panel).not.toHaveTextContent(retryI18n.t("agentIntegration.waitingForApplicationDescription", { agent: status.display_name }));
      expect(within(panel).queryByText("已启用，待连接")).not.toBeInTheDocument();
      expect(toggle).toBeChecked();
      expect(toggle).toBeEnabled();
      expect(mocks.action).not.toHaveBeenCalled();
    });

    it.each([
      { mcp_configured: false }, { mcp_trusted: false }, { mcp_enabled: false },
      { control_ready: false }, { runtime_state: undefined },
    ])("does not report a connected state with incomplete validation: %j", async (incomplete) => {
      const healthy = connectedInboundStatus("codex");
      const status: DesktopAgentIntegrationStatus = { ...healthy, connection: { ...healthy.connection!, ...incomplete } };
      mocks.statuses.mockResolvedValue({ ok: true, data: { codex: status } });
      render(<AgentIntegrationPage />);
      const toggle = await within(expandAgent("codex")).findByRole("switch", { name: /使用 LazyMind/ });
      const method = toggle.closest<HTMLElement>(".agent-integration-method");
      await waitFor(() => expect(method).toHaveTextContent(zhCN.agentIntegration.enabledPendingConnection));
      expect(method).not.toHaveClass("is-ready");
      expect(toggle).toBeChecked();
    });

    it.each(["codex", "workbuddy"] as const)("shows the specific control connection failure for %s in both layouts", async (agent) => {
      const status: DesktopAgentIntegrationStatus = { ...connectedInboundStatus(agent), state: "error", issue: { code: "cdp_unavailable" } };
      mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
      render(<AgentIntegrationPage />);
      const panel = expandAgent(agent);
      const toggle = await within(panel).findByRole("switch", { name: /使用 LazyMind/ });
      const method = toggle.closest<HTMLElement>(".agent-integration-method");
      expect(method?.querySelector(".agent-integration-method-status")).toHaveTextContent(zhCN.agentIntegration.connectionIssues.cdp_unavailable);
      expect(method).not.toHaveClass("is-ready");
      expect(toggle).toBeChecked();
      fireEvent.click(panel.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
      expect(panel).toHaveTextContent(zhCN.agentIntegration.connectionIssues.cdp_unavailable);
      expect(mocks.action).not.toHaveBeenCalled();
    });

    it.each([
      ...inboundAgents.flatMap(agent => [true, false].map(connected => ({ agent, connected, language: "zh-CN" }))),
      ...[true, false].map(connected => ({ agent: "codex" as const, connected, language: "en-US" })),
    ])("keeps compact status and color consistent for $agent ($connected, $language)", async ({ agent, connected, language }) => {
      await retryI18n.changeLanguage(language);
      const status: DesktopAgentIntegrationStatus = { ...connectedInboundStatus(agent),
        connection: connected ? connectedInboundStatus(agent).connection : undefined };
      mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
      mocks.executors.mockResolvedValue({ data: { data: { executors: ["codex", "cursor", "workbuddy"].map(id => ({
        id, installed: true, host_online: true, available: true,
      })) } } });
      mocks.executorPolicies.mockResolvedValue({ ok: true, data: Object.fromEntries(["codex", "cursor", "workbuddy"].map(provider => [provider, {
        provider, enabled: false, installed: true, ready: true,
      }])) });
      render(<AgentIntegrationPage />);
      const panel = expandAgent(agent);
      await within(panel).findByRole("switch", { name: /使用 LazyMind/ });
      fireEvent.click(panel.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
      const toggle = within(panel).getByRole("switch", { name: /使用 LazyMind/ });
      const control = toggle.closest<HTMLElement>(".agent-integration-compact-control");
      expect(control).not.toBeNull();
      expect(control?.classList.contains("is-ready")).toBe(connected);
      expect(toggle).toBeChecked();
      fireEvent.mouseOver(control!);
      const expected = retryI18n.t(connected ? "agentIntegration.connected" : "agentIntegration.enabledPendingConnection");
      expect(await screen.findByRole("tooltip")).toHaveTextContent(expected);
      expect(mocks.action).not.toHaveBeenCalled();
    });
  });

  it("offers retry for a partial DSH installation without a separate cleanup button", async () => {
    const partial = {
      agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "error",
      can_connect: true, can_disconnect: true, message: "web: installation failed",
      profiles: [{ name: "desktop", state: "enabled" }, { name: "web", state: "error" }],
      requirements: [{ id: "dsh_desktop", description: "DSH Desktop installed", satisfied: true }],
    };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": partial } });
    let finish!: (value: unknown) => void;
    mocks.action.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    render(<AgentIntegrationPage />);
    const panel = expandAgent("deepseek-harness");
    const retry = await within(panel).findByRole("button", { name: "agentIntegration.retryConnection" });
    expect(within(panel).queryByRole("button", { name: "agentIntegration.removePartialConnection" })).not.toBeInTheDocument();
    expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeChecked();
    expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeEnabled();
    fireEvent.click(retry);
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: zhCN.agentIntegration.dshInstallGuide.continue }));
    expect(mocks.action).toHaveBeenCalledWith("deepseek-harness", "connect");
    expect(retry).toBeDisabled();
    const toggle = within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" });
    expect(toggle).toBeDisabled();
    fireEvent.click(toggle);
    fireEvent.click(retry);
    expect(mocks.action).toHaveBeenCalledTimes(1);
    await act(async () => finish({ ok: true, data: { ...partial, state: "enabled", message: "" } }));
    expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeChecked();
    expect(screen.queryByRole("button", { name: "agentIntegration.retryConnection" })).not.toBeInTheDocument();
  });

  it.each([
    ["switch", "zh-CN", "重试关闭"], ["retry", "zh-CN", "重试关闭"], ["refresh", "zh-CN", "重试关闭"],
    ["switch", "en-US", "Retry disconnect"], ["retry", "en-US", "Retry disconnect"], ["refresh", "en-US", "Retry disconnect"],
  ])("continues a failed DSH disconnect via %s in %s", async (method, language, retryLabel) => {
    await retryI18n.changeLanguage(language);
    const enabled = {
      agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "enabled",
      can_connect: true, can_disconnect: true,
      requirements: [{ id: "dsh_desktop", description: "DSH installed", satisfied: true }],
    };
    const partial = { ...enabled, state: "error", retry_action: "disconnect", message: "close failed",
      profiles: [{ name: "desktop", state: "ready" }, { name: "web", state: "error" }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": enabled } });
    mocks.action.mockResolvedValueOnce({ ok: true, data: partial })
      .mockResolvedValue({ ok: true, data: { ...enabled, state: "ready", can_disconnect: false } });
    const view = render(<AgentIntegrationPage />);
    let panel = expandAgent("deepseek-harness");
    await waitFor(() => expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeChecked());
    fireEvent.click(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" }));
    await within(panel).findByRole("button", { name: retryLabel });
    expect(mocks.action).toHaveBeenLastCalledWith("deepseek-harness", "disconnect");
    if (method === "refresh") {
      view.unmount();
      mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": partial } });
      render(<AgentIntegrationPage />);
      panel = expandAgent("deepseek-harness");
      await within(panel).findByRole("button", { name: retryLabel });
    }
    expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeChecked();
    fireEvent.click(method === "switch" ? within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })
      : within(panel).getByRole("button", { name: retryLabel }));
    await waitFor(() => expect(mocks.action).toHaveBeenCalledTimes(2));
    expect(mocks.action).toHaveBeenLastCalledWith("deepseek-harness", "disconnect");
    expect(mocks.action).not.toHaveBeenCalledWith("deepseek-harness", "connect");
    await waitFor(() => expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).not.toBeChecked());
  });

  it.each(["connect", "disconnect"])("keeps both card layouts locked during %s and unlocks after failure", async (operation) => {
    const status = {
      agent: "deepseek-harness", display_name: "DeepSeek Harness",
      state: operation === "connect" ? "ready" : "enabled",
      can_connect: true, can_disconnect: operation === "disconnect",
      requirements: [{ id: "dsh_desktop", description: "DSH installed", satisfied: true }],
    };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": status } });
    let finish!: (value: unknown) => void;
    mocks.action.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    render(<AgentIntegrationPage />);
    const panel = screen.getByTestId("agent-panel-deepseek-harness");
    const compactSwitch = await within(panel).findByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" });
    fireEvent.click(compactSwitch);
    if (operation === "connect") fireEvent.click(screen.getByRole("button", { name: zhCN.agentIntegration.dshInstallGuide.continue }));
    expect(compactSwitch).toBeDisabled();
    fireEvent.click(compactSwitch);
    expandAgent("deepseek-harness");
    const expandedSwitch = within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" });
    expect(expandedSwitch).toBeDisabled();
    fireEvent.click(expandedSwitch);
    expect(mocks.action).toHaveBeenCalledTimes(1);
    expect(mocks.action).toHaveBeenCalledWith("deepseek-harness", operation);
    await act(async () => finish({ ok: false, reason: "request_failed" }));
    expect(expandedSwitch).toBeEnabled();
    if (operation === "connect") fireEvent.click(screen.getByRole("button", { name: zhCN.agentIntegration.dshInstallGuide.retryInstall }));
    else fireEvent.click(expandedSwitch);
    expect(mocks.action).toHaveBeenCalledTimes(2);
    await act(async () => finish({ ok: true, data: status }));
  });

  it.each([
    "unsupported_version",
    "dependency_environment",
    "operation_failed",
  ])("shows one concise DSH %s error and hides raw logs", async (code) => {
    const status = { agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "error",
      issue: { code, path: "/Users/example/DSH 中文/profiles/web" },
      message: "ERR_PNPM_UNEXPECTED_STORE raw stack output that must never appear",
      can_connect: false, requirements: [{ id: "dsh_desktop", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": status } });
    render(<AgentIntegrationPage />);
    const key = retryI18n.t(`agentIntegration.dshErrors.${code}`);
    expect(await screen.findAllByText(retryI18n.t(`agentIntegration.connectionIssues.${code}`))).toHaveLength(1);
    const panel = expandAgent("deepseek-harness");
    expect(within(panel).getAllByText(new RegExp(key))).toHaveLength(1);
    expect(within(panel).queryByText(/raw stack/)).not.toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "agentIntegration.retryConnection" })).not.toBeInTheDocument();
    expect(within(panel).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeDisabled();
    expect(within(panel).queryByText(/DSH 中文/)).not.toBeInTheDocument();
  });

  it("hides per-capability configuration while retaining invocation history", async () => {
    render(<AgentIntegrationPage />);
    expect(screen.getByText("外部调用记录")).toBeInTheDocument();
    const historyToggle = screen.getByRole("button", { name: /外部调用记录/ });
    expect(historyToggle).toHaveAttribute("aria-expanded", "false");
    expect(mocks.invocations).not.toHaveBeenCalled();
    const historyCard = document.querySelector(".external-capability-access-card")!;
    const agents = document.querySelector(".agent-integration-section")!;
    expect(agents.compareDocumentPosition(historyCard) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(historyToggle);
    await waitFor(() => expect(mocks.invocations).toHaveBeenCalledWith("codex"));
    expect(document.querySelector(".external-capability-access-groups")).toBeNull();
    expect(document.querySelector(".external-capability-list")).toBeNull();
    expect(mocks.capabilities).not.toHaveBeenCalled();
    expect(mocks.setCapability).not.toHaveBeenCalled();
  });

  it("shows who called each external capability and the aggregate call count", async () => {
    mocks.invocations.mockResolvedValue({
      invocations: [{
        id: "inv-1",
        agent: "codex",
        capability_type: "model",
        capability_id: "model-1",
        capability_name: "Qwen/Qwen3.8-Flash-Next",
        status: "succeeded",
        usage: { total_tokens: 110 },
        result: { data: { content: "模型回答内容", finish_reason: "stop" }, truncated: false },
        started_at: "2026-09-09T09:00:35Z",
      }],
      total: 2,
      summary: {
        total: 2,
        succeeded: 1,
        failed: 1,
        running: 0,
        model_calls: 2,
        tool_calls: 0,
        capabilities: [{
          agent: "codex",
          capability_type: "model",
          capability_id: "model-1",
          capability_name: "Qwen/Qwen3.8-Flash-Next",
          call_count: 2,
          succeeded: 1,
          failed: 1,
        }],
      },
    });

    render(<AgentIntegrationPage />);

    fireEvent.click(screen.getByRole("button", { name: /外部调用记录/ }));
    expect(await screen.findByText("2 次")).toBeInTheDocument();
    expect(screen.getAllByText("Qwen/Qwen3.8-Flash-Next")).toHaveLength(2);
    expect(screen.getByText("110 tokens")).toBeInTheDocument();
    expect(screen.getAllByText("Codex").length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("button", { name: "查看结果" }));
    expect(await screen.findByText(/模型回答内容/)).toBeInTheDocument();
  });

  it("routes generated result images through the Core static-file endpoint", async () => {
    mocks.invocations.mockResolvedValue({
      total: 1,
      invocations: [{
        id: "image-inv", agent: "codex", capability_type: "tool",
        capability_id: "builtin:image_generator", capability_name: "image_generator",
        status: "succeeded", usage: {}, started_at: "2026-09-15T03:42:50Z",
        result: { data: { image_url: "/static-files/ai_generated/test.png?sig=test" }, truncated: false },
      }],
    });
    render(<AgentIntegrationPage />);
    fireEvent.click(screen.getByRole("button", { name: /外部调用记录/ }));
    fireEvent.click(await screen.findByRole("button", { name: "查看结果" }));
    expect(document.querySelector(".external-capability-result-image")).toHaveAttribute(
      "src", "/api/core/static-files/ai_generated/test.png?sig=test",
    );
  });

  it("keeps Agent rows compact and allows multiple configuration flows to stay expanded", async () => {
    render(<AgentIntegrationPage />);

    expect(await screen.findByText("外部 Agent 集成")).toBeInTheDocument();
    expect(screen.getAllByTestId(/^agent-panel-/)).toHaveLength(6);
    const columns = document.querySelectorAll(".agent-integration-column");
    expect(columns).toHaveLength(2);
    expect(columns[0]?.querySelectorAll(".agent-integration-card")).toHaveLength(3);
    expect(columns[1]?.querySelectorAll(".agent-integration-card")).toHaveLength(3);
    const codex = screen.getByTestId("agent-panel-codex");
    expect(codex.querySelectorAll(".agent-integration-stage")).toHaveLength(3);
    expect(codex.querySelector(".agent-integration-capability")).toBeNull();

    const cursor = expandAgent("cursor");
    expect(cursor.querySelectorAll(".agent-integration-stage")).toHaveLength(3);
    expect(codex.querySelector(".agent-integration-card-detail")).not.toBeNull();

    fireEvent.click(cursor.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
    expect(cursor.querySelector(".agent-integration-card-detail")).toBeNull();
    expect(codex.querySelector(".agent-integration-card-detail")).not.toBeNull();
  });

  it("shows detection details while a collapsed Agent is not fully ready", async () => {
    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const cursor = screen.getByTestId("agent-panel-cursor");
    expect(within(cursor).getByLabelText("检测情况")).toBeInTheDocument();
    expect(within(cursor).getByText("CLI 未安装")).toBeInTheDocument();
    expect(within(cursor).queryByRole("switch")).not.toBeInTheDocument();
  });

  it("shows both connection switches after detection passes and hides a missing version", async () => {
    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    fireEvent.click(codex.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);

    const mcpSwitch = within(codex).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" });
    expect(mcpSwitch).toBeInTheDocument();
    expect(within(codex).getByRole("switch", { name: "LazyMind 调用 Codex CLI" })).toBeInTheDocument();
    expect(codex.querySelector(".agent-integration-card-version")).toBeNull();

    fireEvent.mouseOver(mcpSwitch.closest(".agent-integration-compact-control")!);
    expect(await screen.findByText("允许 Codex 桌面端使用 LazyMind")).toBeInTheDocument();
  });

  it("renders two integration switches and unlocks each only after its prerequisites are ready", async () => {
    mocks.statuses.mockResolvedValue({
      ok: true,
      data: {
        cursor: {
          agent: "cursor",
          display_name: "Cursor",
          state: "requirements_missing",
          requirements: [
            { id: "cursor_desktop", description: "Cursor installed", satisfied: false },
          ],
        },
      },
    });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      id: "cursor",
      display_name: "Cursor Agent CLI",
      kind: "external",
      installed: true,
      host_online: true,
      available: false,
      unavailable_reason: "Disabled in LazyMind settings",
    }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { cursor: {
        provider: "cursor", enabled: false, installed: true, ready: false,
        unavailable_reason: "Cursor Agent CLI is not signed in",
      } },
    });

    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const cursor = expandAgent("cursor");
    expect(within(cursor).getByRole("switch", { name: "Cursor 桌面版 使用 LazyMind MCP" })).toBeDisabled();
    expect(within(cursor).getByRole("switch", { name: "LazyMind 调用 Cursor Agent CLI" })).toBeDisabled();
    expect(within(cursor).getByRole("button", { name: /登录/ })).toBeEnabled();
  });

  it("does not mislabel a Cursor status probe failure as a sign-in requirement", async () => {
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { cursor: {
        provider: "cursor", enabled: false, installed: true, ready: false,
        unavailable_reason: "Cursor Agent CLI status check failed",
      } },
    });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      id: "cursor", display_name: "Cursor Agent CLI", kind: "external",
      installed: true, host_online: true, available: false, unavailable_reason: "status check failed",
    }] } } });

    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const cursor = expandAgent("cursor");
    expect(within(cursor).getByText("登录状态检测失败")).toBeInTheDocument();
    expect(within(cursor).queryByRole("button", { name: /登录/ })).not.toBeInTheDocument();
  });

  it("shows concise configuration feedback and keeps raw errors out of the page", async () => {
    mocks.statuses.mockResolvedValue({
      ok: true,
      data: { codex: {
        ...readyCodexStatus,
        state: "error",
        message: "Codex runtime command is unavailable",
      } },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    expect(within(codex).getByRole("alert")).toHaveTextContent(zhCN.agentIntegration.setupFeedback.enableFailed);
    expect(codex).not.toHaveTextContent("Codex runtime command is unavailable");
  });

  it("keeps WorkBuddy unified and reuses the desktop installation without OAuth configuration", async () => {
    const workbuddyStatus = {
      agent: "workbuddy",
      display_name: "WorkBuddy",
      state: "enabled",
      requirements: [
        { id: "workbuddy_desktop", description: "WorkBuddy installed", satisfied: true },
        { id: "workbuddy_desktop_initialized", description: "WorkBuddy initialized", satisfied: true },
      ],
    };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: workbuddyStatus } });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      id: "workbuddy", display_name: "WorkBuddy", kind: "external",
      installed: true, host_online: true, available: false,
      unavailable_reason: "WorkBuddy is not signed in; open WorkBuddy and complete sign-in",
    }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { workbuddy: {
        provider: "workbuddy", enabled: false, installed: true, ready: false,
        unavailable_reason: "WorkBuddy is not signed in; open WorkBuddy and complete sign-in",
      } },
    });
    mocks.action.mockResolvedValue({ ok: true, data: workbuddyStatus });

    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const workbuddy = expandAgent("workbuddy");
    expect(within(workbuddy).getByText("WorkBuddy")).toBeInTheDocument();
    expect(within(workbuddy).queryByText(/CodeBuddy/)).not.toBeInTheDocument();
    expect(within(workbuddy).queryByText(/OAuth|Client ID|Client Secret/)).not.toBeInTheDocument();
    expect(within(workbuddy).getByText("已检测到 WorkBuddy 内置 CLI")).toBeInTheDocument();
    const login = within(workbuddy).getByRole("button", { name: /打开 WorkBuddy 登录/ });
    fireEvent.click(login);
    await waitFor(() => expect(mocks.action).toHaveBeenCalledWith("workbuddy", "login"));

    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { workbuddy: { provider: "workbuddy", enabled: true, installed: true, ready: true } },
    });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      id: "workbuddy", display_name: "WorkBuddy", kind: "external",
      installed: true, host_online: true, available: true, unavailable_reason: "",
    }] } } });
    await act(async () => fireEvent.click(screen.getByRole("button", { name: /reload刷新/ })));
    await waitFor(() => expect(within(workbuddy).getByRole("switch", { name: "LazyMind 调用 WorkBuddy CLI" })).toBeChecked());
    expect(within(workbuddy).getByText("CLI 已复用 WorkBuddy 桌面端登录")).toBeInTheDocument();
    expect(within(workbuddy).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" })).toBeChecked();
    expect(within(workbuddy).getByRole("switch", { name: "LazyMind 调用 WorkBuddy CLI" })).toBeChecked();
    expect(within(workbuddy).queryByText("启用时将重启 WorkBuddy")).not.toBeInTheDocument();
    expect(within(workbuddy).getByText("CLI 已复用 WorkBuddy 桌面端登录")).toBeInTheDocument();
  });

  it.each([true, false])("requires confirmation before restarting WorkBuddy (expanded: %s)", async (expanded) => {
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "ready",
      requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }] };
    const installed = { ...status, state: "enabled", connection: { mcp_configured: true, control_ready: true, runtime_state: "connected", lazymind_state: "connected", mcp_trusted: false, mcp_enabled: true, presentation_status: "mounted" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{ id: "workbuddy", installed: true, host_online: true, available: true }] } } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { workbuddy: { provider: "workbuddy", enabled: false, installed: true, ready: true } } });
    mocks.action.mockResolvedValue({ ok: true, data: installed });
    render(<ConfigProvider theme={{ token: { motion: false } }}><AgentIntegrationPage /></ConfigProvider>);
    await waitFor(() => expect(screen.getByTestId("agent-panel-workbuddy")).toHaveTextContent("已安装"));
    const card = expanded ? expandAgent("workbuddy") : screen.getByTestId("agent-panel-workbuddy");
    fireEvent.click(within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" }));
    let dialog = await screen.findByRole("dialog");
    expect(mocks.action).not.toHaveBeenCalled();
    expect(dialog).toHaveTextContent(zhCN.agentIntegration.workbuddyInstallGuide.saveDescription);
    fireEvent.click(within(dialog).getByRole("button", { name: /取\s*消/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" }));
    dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "已保存，继续" }));
    await within(dialog).findByText("组件安装成功");
    expect(mocks.action).toHaveBeenCalledTimes(1);
    expect(mocks.action).toHaveBeenCalledWith("workbuddy", "connect");
    fireEvent.click(within(dialog).getByRole("button", { name: "下一步：首次信任" }));
    expect(within(dialog).getByRole("img", { name: /首次连接的信任按钮/ })).toHaveAttribute("src", "/installation-guides/workbuddy/trust.png");
    fireEvent.click(within(dialog).getByRole("button", { name: "已信任或无需信任，继续" }));
    expect(within(dialog).getByRole("img", { name: /开启位置/ })).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "我已确认开启" }));
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: installed } });
    fireEvent.click(within(dialog).getByRole("button", { name: "检查设置" }));
    await within(dialog).findByText("设置尚未完成");
    expect(within(dialog).queryByText("设置完成")).not.toBeInTheDocument();
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: { ...installed, connection: { ...installed.connection, mcp_trusted: true, mcp_enabled: true } } } });
    fireEvent.click(within(dialog).getByRole("button", { name: "重新检查" }));
    await within(dialog).findByText("设置完成");
    fireEvent.click(within(dialog).getByRole("button", { name: /完\s*成/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expandAgent("workbuddy");
    fireEvent.click(within(card).getByRole("button", { name: /安装引导/ }));
    dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("组件安装成功");
    expect(mocks.action).toHaveBeenCalledTimes(1);
    expect(card).not.toHaveTextContent(/待完成信任|继续设置/);
  });

  it.each(["zh-CN", "en-US"])("requires healthy WorkBuddy control before completing setup (%s)", async (language) => {
    await retryI18n.changeLanguage(language);
    const tr = (key: string) => retryI18n.t(`agentIntegration.workbuddyInstallGuide.${key}`);
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "enabled",
      requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }],
      connection: { mcp_configured: true, mcp_trusted: false, mcp_enabled: false, control_ready: false, presentation_status: "host-offline" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><AgentIntegrationPage /></ConfigProvider>);
    const card = expandAgent("workbuddy");
    fireEvent.click(await within(card).findByRole("button", { name: new RegExp(tr("entry")) }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: tr("next") }));
    expect(dialog).toHaveTextContent(tr("trustDescription"));
    fireEvent.click(within(dialog).getByRole("button", { name: tr("trustConfirmation") }));
    fireEvent.click(within(dialog).getByRole("button", { name: tr("enabledConfirmation") }));
    fireEvent.click(within(dialog).getByRole("button", { name: tr("check") }));
    await within(dialog).findByText(tr("trustRequiredDescription"));
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: { ...status, connection: { ...status.connection, mcp_trusted: true } } } });
    fireEvent.click(within(dialog).getByRole("button", { name: tr("retryCheck") }));
    await within(dialog).findByText(tr("enableRequiredDescription"));
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: { ...status, connection: { ...status.connection, mcp_trusted: true, mcp_enabled: true } } } });
    fireEvent.click(within(dialog).getByRole("button", { name: tr("retryCheck") }));
    await within(dialog).findByText(tr("notReadyTitle"));
    expect(dialog).not.toHaveTextContent(tr("successTitle"));
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: { ...status, connection: { ...status.connection, mcp_trusted: true, mcp_enabled: true, control_ready: true, runtime_state: "connected", lazymind_state: "connected" } } } });
    fireEvent.click(within(dialog).getByRole("button", { name: tr("retryCheck") }));
    await within(dialog).findByText(tr("successTitle"));
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it.each(["zh-CN", "en-US"])("keeps installation failure in the guide (%s)", async (language) => {
    await retryI18n.changeLanguage(language);
    const tr = (key: string) => retryI18n.t(`agentIntegration.workbuddyInstallGuide.${key}`);
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "ready", requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...status, state: "error", message: "Installation failed" } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("workbuddy");
    const toggle = await within(card).findByRole("switch", { name: "WorkBuddy 使用 LazyMind" });
    fireEvent.click(toggle);
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(tr("saveDescription"));
    fireEvent.click(within(dialog).getByRole("button", { name: tr("saveAndContinue") }));
    await within(dialog).findByText(tr("installFailedTitle"));
    expect(dialog).toHaveTextContent("Installation failed");
    expect(within(dialog).queryByText(tr("installedTitle"))).not.toBeInTheDocument();
    expect(await within(dialog).findByRole("button", { name: tr("retryInstall") })).toBeEnabled();
  });

  it.each(["zh-CN", "en-US"])("explains WB version and capability failures and keeps cleanup available (%s)", async (language) => {
    await retryI18n.changeLanguage(language);
    const tr = (key: string) => retryI18n.t(`agentIntegration.workbuddyInstallGuide.${key}`);
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "ready", requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...status, state: "error", can_disconnect: true, issue: { code: "unsupported_version" }, message: "raw preflight details" } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><AgentIntegrationPage /></ConfigProvider>);
    const card = expandAgent("workbuddy");
    fireEvent.click(await within(card).findByRole("switch", { name: "WorkBuddy 使用 LazyMind" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: tr("saveAndContinue") }));
    await within(dialog).findByText(retryI18n.t("agentIntegration.workbuddyErrors.unsupported_version"));
    expect(dialog).not.toHaveTextContent("raw preflight details");
    mocks.action.mockResolvedValue({ ok: true, data: { ...status, state: "error", can_disconnect: true, issue: { code: "capability_unavailable" }, message: "raw SDK details" } });
    fireEvent.click(within(dialog).getByRole("button", { name: tr("retryInstall") }));
    await within(dialog).findByText(retryI18n.t("agentIntegration.workbuddyErrors.capability_unavailable"));
    expect(dialog).not.toHaveTextContent("raw SDK details");
    expect(dialog).not.toHaveTextContent("5.8.3");
    fireEvent.click(within(dialog).getByRole("button", { name: tr("later") }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    const toggle = within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" });
    expect(toggle).toBeEnabled();
    expect(toggle).toHaveAttribute("aria-checked", "true");
    fireEvent.click(toggle);
    await waitFor(() => expect(mocks.action).toHaveBeenLastCalledWith("workbuddy", "disconnect"));
  });

  it.each([
    { control_ready: true, presentation_status: "mounted", page_status: "loading" },
    { control_ready: false, presentation_status: "host-offline" },
  ])("keeps WorkBuddy runtime details out of setup: %j", async (connection) => {
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "enabled",
      requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }],
      connection: { mcp_configured: true, ...connection } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{ id: "workbuddy", installed: true, host_online: true, available: true }] } } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { workbuddy: { provider: "workbuddy", enabled: false, installed: true, ready: true } } });
    render(<AgentIntegrationPage />);
    await screen.findByText("外部 Agent 集成");
    const card = expandAgent("workbuddy");
    const toggle = within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" });
    expect(toggle).toBeChecked();
    expect(toggle).not.toBeDisabled();
    expect(card).not.toHaveTextContent(/待完成|修复连接|面板正在|会话控制|工作流工具|workbuddyConnection/);
    expect(card.querySelector(".agent-integration-requirements")?.children).toHaveLength(2);
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it("retries a transient Assistant Bridge failure before showing an error", async () => {
    mocks.statuses
      .mockResolvedValueOnce({ ok: false, reason: "unavailable", error: new Error("connection reset") })
      .mockResolvedValueOnce({ ok: true, data: { codex: readyCodexStatus } });

    render(<AgentIntegrationPage />);

    await waitFor(() => expect(mocks.statuses).toHaveBeenCalledTimes(2));
    expect(screen.queryByText("本机助理桥接器未运行")).not.toBeInTheDocument();
  });

  it("stops loading on a status deadline and checks again only on manual refresh", async () => {
    mocks.statuses
      .mockResolvedValueOnce({ ok: false, reason: "agent_status_timeout" })
      .mockResolvedValueOnce({ ok: true, data: { codex: readyCodexStatus } });
    render(<AgentIntegrationPage />);

    expect(await screen.findByText(zhCN.agentIntegration.statusTimedOut)).toBeInTheDocument();
    const refresh = screen.getByRole("button", { name: /reload刷新/ });
    expect(refresh).toBeEnabled();
    expect(mocks.statuses).toHaveBeenCalledOnce();
    fireEvent.focus(window);
    expect(mocks.statuses).toHaveBeenCalledOnce();
    fireEvent.click(refresh);
    await waitFor(() => expect(mocks.statuses).toHaveBeenLastCalledWith(true));
    await waitFor(() => expect(screen.queryByText(zhCN.agentIntegration.statusTimedOut)).not.toBeInTheDocument());
  });

  it.each([
    ["platform_mismatch", /WSL\/Linux 助理桥接器/],
    ["bridge_version_mismatch", zhCN.agentIntegration.bridgeVersionMismatch],
  ])("reports %s without calling the Bridge unavailable", async (reason, text) => {
    mocks.statuses.mockResolvedValue({ ok: false, reason });

    render(<AgentIntegrationPage />);

    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(screen.queryByText("本机助理桥接器未运行")).not.toBeInTheDocument();
    expect(mocks.statuses).toHaveBeenCalledOnce();
  });

  it("shows refresh progress and coalesces repeated refresh clicks", async () => {
    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    await waitFor(() => expect(mocks.statuses).toHaveBeenCalledTimes(1));
    const codex = screen.getByTestId("agent-panel-codex");
    const refreshButton = screen.getByRole("button", { name: /reload刷新/ });
    const recheckButton = within(codex).getByRole("button", { name: /reload重新检测/ });
    let finishRefresh!: (value: { ok: true; data: { codex: typeof readyCodexStatus } }) => void;
    mocks.statuses.mockImplementationOnce(() => new Promise((resolve) => {
      finishRefresh = resolve;
    }));

    fireEvent.click(refreshButton);

    await waitFor(() => {
      expect(refreshButton).toBeDisabled();
      expect(recheckButton).toBeDisabled();
      expect(refreshButton).toHaveClass("ant-btn-loading");
      expect(recheckButton).toHaveClass("ant-btn-loading");
    });
    fireEvent.click(recheckButton);
    expect(mocks.statuses).toHaveBeenCalledTimes(2);
    expect(mocks.statuses).toHaveBeenNthCalledWith(1, false);
    expect(mocks.statuses).toHaveBeenNthCalledWith(2, true);

    act(() => finishRefresh({ ok: true, data: { codex: readyCodexStatus } }));
    await waitFor(() => {
      expect(refreshButton).toBeEnabled();
      expect(recheckButton).toBeEnabled();
    });
  });

  it("rechecks only the selected card, without letting an older page read replace it", async () => {
    vi.useFakeTimers();
    const cursor = connectedInboundStatus("cursor");
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: readyCodexStatus, cursor } });
    await act(async () => { render(<AgentIntegrationPage />); });
    const codex = expandAgent("codex");
    const other = expandAgent("cursor");
    const recheck = within(codex).getByRole("button", { name: /重新检测/ });
    const otherButton = within(other).getByRole("button", { name: /重新检测/ });
    let finishOld!: (result: unknown) => void;
    let finishOne!: (result: unknown) => void;
    mocks.statuses
      .mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve; }))
      .mockImplementationOnce(() => new Promise(resolve => { finishOne = resolve; }));
    fireEvent.focus(window);
    fireEvent.click(recheck);
    expect(mocks.statuses).toHaveBeenLastCalledWith(true, "codex");
    expect(recheck).toHaveClass("ant-btn-loading");
    expect(otherButton).toBeEnabled();
    expect(otherButton).not.toHaveClass("ant-btn-loading");
    expect(screen.getByRole("button", { name: /reload刷新/ })).toBeEnabled();
    await act(async () => { finishOne({ ok: true, data: { codex: connectedInboundStatus("codex") } }); });
    await act(async () => { finishOld({ ok: true, data: { codex: readyCodexStatus } }); });
    expect(mocks.executorPolicies).toHaveBeenLastCalledWith("codex");
    expect(mocks.executors).toHaveBeenLastCalledWith(expect.objectContaining({ params: { provider: "codex" } }));
    expect(mocks.bindings).toHaveBeenCalledOnce();
    expect(within(codex).getByRole("switch", { name: /使用 LazyMind/ })).toBeChecked();
    expect(within(other).getByRole("switch", { name: /使用 LazyMind/ })).toBeChecked();
    expect(recheck).toBeEnabled();
  });

  it.each(["manual", "timer"])("clears a card timeout on %s recovery for an MCP-only agent", async mode => {
    vi.useFakeTimers();
    await act(async () => { render(<AgentIntegrationPage />); });
    const raccoon = expandAgent("raccoon");
    const recheck = within(raccoon).getByRole("button", { name: /重新检测/ });
    mocks.statuses.mockResolvedValueOnce({ ok: false, reason: "agent_status_timeout" });
    await act(async () => { fireEvent.click(recheck); });
    expect(within(raccoon).getByText(zhCN.agentIntegration.statusTimedOut)).toBeInTheDocument();
    expect(recheck).toBeEnabled();
    mocks.statuses.mockResolvedValueOnce({ ok: true, data: { raccoon: connectedInboundStatus("raccoon") } });
    expect(mocks.statuses).toHaveBeenLastCalledWith(true, "raccoon");
    if (mode === "manual") await act(async () => { fireEvent.click(recheck); });
    else await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
    expect(within(raccoon).queryByText(zhCN.agentIntegration.statusTimedOut)).not.toBeInTheDocument();
    expect(mocks.executors).toHaveBeenCalledTimes(mode === "manual" ? 1 : 2);
    expect(mocks.executorPolicies).toHaveBeenCalledOnce();
  });

  it("keeps the saved switch when a single-card response omits the requested Agent", async () => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { raccoon: connectedInboundStatus("raccoon") } });
    await act(async () => { render(<AgentIntegrationPage />); });
    const card = within(expandAgent("raccoon"));
    mocks.statuses.mockResolvedValueOnce({ ok: true, data: {} });
    await act(async () => { fireEvent.click(card.getByRole("button", { name: /重新检测/ })); });
    expect(card.getByRole("switch", { name: /使用 LazyMind/ })).toBeChecked();
    expect(card.getByText(zhCN.agentIntegration.repairRequest.inspectionUnavailable)).toBeInTheDocument();
  });

  it("does not report a sign-in probe failure before the CLI is installed", async () => {
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { codex: {
        provider: "codex", enabled: false, installed: false, ready: false,
        unavailable_reason: "Codex CLI is not installed",
      } },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    expect(within(codex).getByText("请先安装 Codex CLI")).toBeInTheDocument();
    expect(within(codex).queryByText("登录状态检测失败")).not.toBeInTheDocument();
    expect(within(codex).getByRole("link", { name: /查看执行器安装指南/ })).toHaveAttribute(
      "href", "https://learn.chatgpt.com/docs/app",
    );
  });

  it("shows an expired LazyMind session instead of connecting forever", async () => {
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      ...readyCodexExecutor,
      host_online: false,
    }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { codex: {
        provider: "codex", enabled: true, installed: true, ready: true,
        bridge_state: "authentication_required",
      } },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    expect(within(codex).getByText("LazyMind 登录已失效，请重新登录")).toBeInTheDocument();
    expect(within(codex).queryByText("正在连接")).not.toBeInTheDocument();
  });

  it("does not treat a local Codex check as chat-ready while Core reports it missing", async () => {
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      ...readyCodexExecutor,
      installed: false,
      host_online: true,
      available: false,
      unavailable_reason: "Codex CLI is not installed",
    }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { codex: {
        provider: "codex", enabled: true, installed: true, ready: true,
        bridge_state: "ready",
      } },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    expect(within(codex).getByText("对话服务尚未同步当前 CLI 状态")).toBeInTheDocument();
    expect(within(codex).getByRole("switch", { name: "LazyMind 调用 Codex CLI" })).toBeChecked();
    const toggle = () => within(codex).getByRole("switch", { name: "LazyMind 调用 Codex CLI" });
    expect(toggle().closest(".agent-integration-method")).not.toHaveClass("is-ready");
    fireEvent.click(codex.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
    expect(toggle().closest(".agent-integration-compact-control")).not.toHaveClass("is-ready");
    expect(within(codex).getByText("对话服务状态未同步")).toBeInTheDocument();
  });

  it("binds Codex Desktop independently from the Codex CLI executor", async () => {
    mocks.statuses.mockResolvedValue({
      ok: true,
      data: { codex: {
        ...readyCodexStatus,
        state: "requirements_missing",
        requirements: [
          { id: "codex_desktop", description: "Codex Desktop missing", satisfied: false },
        ],
      } },
    });
    mocks.selectExecutable.mockResolvedValue("D:\\Apps\\ChatGPT.exe");
    mocks.bind.mockResolvedValue({
      ok: true,
      data: { target: "codex-desktop", configured: true, path: "D:\\Apps\\ChatGPT.exe" },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    expect(within(codex).getByRole("link", { name: /查看安装指南/ })).toHaveAttribute(
      "href", "https://learn.chatgpt.com/docs/app",
    );
    fireEvent.click(within(codex).getByRole("button", { name: /定位桌面应用/ }));
    await waitFor(() => expect(mocks.bind).toHaveBeenCalledWith(
      "codex-desktop", "D:\\Apps\\ChatGPT.exe",
    ));
  });

  it("renders stale WorkBuddy state as unmet when the app is not installed", async () => {
    mocks.statuses.mockResolvedValue({
      ok: true,
      data: { workbuddy: {
        agent: "workbuddy",
        display_name: "WorkBuddy",
        state: "requirements_missing",
        requirements: [
          { id: "workbuddy_desktop", description: "Install WorkBuddy", satisfied: false },
          { id: "workbuddy_desktop_initialized", description: "Open WorkBuddy once", satisfied: false },
        ],
      } },
    });

    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const workbuddy = expandAgent("workbuddy");
    expect(within(workbuddy).getByText("WorkBuddy 桌面版未安装")).toBeInTheDocument();
    expect(within(workbuddy).getByText("WorkBuddy 桌面版尚未完成首次启动")).toBeInTheDocument();
  });

  it("moves detailed setup instructions and privacy disclosure behind contextual help", async () => {
    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    expect(screen.queryByText("安装 Codex 桌面端")).not.toBeInTheDocument();

    const helpButtons = within(codex).getAllByRole("button", {
      name: "配置教程：让 Codex 桌面端 使用 LazyMind help",
    });
    fireEvent.click(helpButtons[0]);
    expect(await screen.findByText("安装 Codex 桌面端")).toBeInTheDocument();
    expect(document.querySelector(".agent-integration-help-content")?.textContent).not.toContain("`");

    const executorHelp = within(codex).getAllByRole("button", {
      name: "配置教程：让 LazyMind 调用 Codex CLI help",
    });
    fireEvent.click(executorHelp[0]);
    expect(await screen.findByText(/启用后，LazyMind 会读取 Codex CLI 的本机会话信息/)).toBeInTheDocument();
  });

  it("enables MCP and executor actions from the two switches when configuration is complete", async () => {
    mocks.action.mockResolvedValue({
      ok: true,
      data: { ...readyCodexStatus, state: "enabled" },
    });
    mocks.executorAction.mockResolvedValue({
      ok: true,
      data: { provider: "codex", enabled: true, installed: true, ready: true },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    fireEvent.click(within(codex).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" }));
    expect(mocks.action).not.toHaveBeenCalled();
    const guide = await screen.findByRole("dialog", { name: "在 Codex 中使用 LazyMind" });
    fireEvent.click(within(guide).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.saveAndContinue }));
    await waitFor(() => expect(mocks.action).toHaveBeenCalledWith("codex", "connect"));

    fireEvent.click(within(codex).getByRole("switch", { name: "LazyMind 调用 Codex CLI" }));
    await waitFor(() => expect(mocks.executorAction).toHaveBeenCalledWith("codex", "enable"));
  });

  it("shows only the supported direction for a single-direction Agent", async () => {
    mocks.statuses.mockResolvedValue({
      ok: true,
      data: { raccoon: {
        agent: "raccoon",
        display_name: "Raccoon",
        state: "ready",
        requirements: [{ id: "raccoon_desktop", description: "Raccoon installed", satisfied: true }],
      } },
    });
    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const raccoon = expandAgent("raccoon");
    expect(raccoon.querySelectorAll(".agent-integration-stage")).toHaveLength(2);
    expect(within(raccoon).getByRole("switch", { name: "商汤小浣熊桌面版 使用 LazyMind MCP" })).toBeEnabled();
    expect(within(raccoon).queryByRole("switch", { name: /LazyMind 调用/ })).not.toBeInTheDocument();
  });

  it("rechecks Cursor after returning from its external configuration flow", async () => {
    const ready = {
      agent: "cursor",
      display_name: "Cursor",
      state: "ready",
      requirements: [{ id: "cursor_desktop", description: "Cursor installed", satisfied: true }],
    };
    mocks.statuses.mockResolvedValue({ ok: true, data: { cursor: ready } });
    mocks.action.mockResolvedValue({
      ok: true,
      data: {
        ...ready,
        state: "action_required",
        action: { kind: "open_url", url: "cursor://install-lazymind" },
      },
    });

    render(<AgentIntegrationPage />);

    await screen.findByText("外部 Agent 集成");
    const cursor = expandAgent("cursor");
    fireEvent.click(within(cursor).getByRole("switch", { name: "Cursor 桌面版 使用 LazyMind MCP" }));
    const continueLink = await within(cursor).findByRole("link", { name: /前往 Cursor 完成/ });
    expect(continueLink).toHaveAttribute("href", "cursor://install-lazymind");
    fireEvent.click(continueLink);

    mocks.statuses.mockResolvedValue({ ok: true, data: { cursor: { ...ready, state: "enabled" } } });
    act(() => window.dispatchEvent(new Event("focus")));
    expect(mocks.statuses).toHaveBeenLastCalledWith(false, "cursor");

    await waitFor(() => expect(
      within(cursor).getByRole("switch", { name: "Cursor 桌面版 使用 LazyMind MCP" }),
    ).toBeChecked());
  });

  it.each([
    ["failed", "登录失败"],
    ["cancelled", "登录已取消"],
    ["succeeded", "登录已完成"],
  ])("shows %s login independently of enabled MCP configuration", async (state, label) => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: {
      ...readyCodexStatus, state: "enabled", login: { state, message: "Login operation detail" },
    } } });
    render(<AgentIntegrationPage />);
    const panel = await screen.findByTestId("agent-panel-codex");
    expect(await within(panel).findByText(label)).toBeInTheDocument();
    expect(within(panel).getByText("Login operation detail")).toBeInTheDocument();
    expect(within(panel).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" })).toBeChecked();
    fireEvent.click(panel.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
    expect(within(panel).getByText(label)).toBeInTheDocument();
  });

  it.each(["failed", "cancelled", "succeeded"])("stops polling when login is %s even when the executor is disabled", async (state) => {
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: true, ready: false,
      unavailable_reason: "Codex CLI is not signed in",
    } } });
    mocks.action.mockResolvedValue({ ok: true, data: {
      ...readyCodexStatus, login: { state: "running" },
    } });
    render(<AgentIntegrationPage />);
    const panel = await screen.findByTestId("agent-panel-codex");
    const login = await within(panel).findByRole("button", { name: /登录/ });
    await waitFor(() => expect(screen.getByRole("button", { name: /刷\s*新/ })).toBeEnabled());
    vi.useFakeTimers();
    await act(async () => { fireEvent.click(login); });
    expect(within(panel).getByText("正在登录")).toBeInTheDocument();
    expect(login).toBeDisabled();
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: {
      ...readyCodexStatus, login: { state, message: "Terminal result" },
    } } });
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(within(panel).getByText("Terminal result")).toBeInTheDocument();
    expect(mocks.statuses).toHaveBeenLastCalledWith(false, "codex");
    mocks.statuses.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    // Login checks stop. Only the normal page timer resumes.
    expect(mocks.statuses.mock.calls).toEqual([[false], [false]]);
    expect(mocks.executorPolicies).toHaveBeenCalledTimes(2);
    expect(login).toBeEnabled();
  });

  it("ignores an older terminal status response after login retry starts", async () => {
    const previous = { ...readyCodexStatus, login: { state: "failed", message: "Previous failure" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: previous } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: true, ready: false,
      unavailable_reason: "Codex CLI is not signed in",
    } } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...readyCodexStatus, login: { state: "running" } } });
    render(<AgentIntegrationPage />);
    const panel = await screen.findByTestId("agent-panel-codex");
    const login = await within(panel).findByRole("button", { name: /登录/ });
    expect(within(panel).getByText("Previous failure")).toBeInTheDocument();
    const refreshButton = screen.getByRole("button", { name: /刷\s*新/ });
    await waitFor(() => expect(refreshButton).toBeEnabled());
    let finishOldRefresh!: (value: unknown) => void;
    mocks.statuses.mockImplementationOnce(() => new Promise(resolve => { finishOldRefresh = resolve; }));
    fireEvent.click(refreshButton);
    await waitFor(() => expect(refreshButton).toBeDisabled());
    vi.useFakeTimers();
    await act(async () => { fireEvent.click(login); });
    expect(within(panel).getByText("正在登录")).toBeInTheDocument();
    expect(within(panel).queryByText("Previous failure")).not.toBeInTheDocument();
    await act(async () => { finishOldRefresh({ ok: true, data: { codex: previous } }); });
    expect(within(panel).queryByText("Previous failure")).not.toBeInTheDocument();
    expect(within(panel).getByText("正在登录")).toBeInTheDocument();
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: {
      ...readyCodexStatus, login: { state: "succeeded" },
    } } });
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(within(panel).getByText("登录已完成")).toBeInTheDocument();
  });

  it("does not restore an older login failure after binding another CLI", async () => {
    const previous = { ...readyCodexStatus, login: { state: "failed", message: "Previous binding failure" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: previous } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: false, ready: false,
    } } });
    mocks.selectExecutable.mockResolvedValue("/new/codex");
    mocks.bind.mockResolvedValue({ ok: true, data: { target: "codex-cli", configured: true } });
    render(<AgentIntegrationPage />);
    const panel = await screen.findByTestId("agent-panel-codex");
    const refreshButton = screen.getByRole("button", { name: /刷\s*新/ });
    await waitFor(() => expect(refreshButton).toBeEnabled());
    let finishOldRefresh!: (value: unknown) => void;
    mocks.statuses.mockImplementationOnce(() => new Promise(resolve => { finishOldRefresh = resolve; }));
    fireEvent.click(refreshButton);
    await waitFor(() => expect(refreshButton).toBeDisabled());
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: readyCodexStatus } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: true, ready: true, cli_path: "/new/codex", cli_source: "explicit",
    } } });
    await act(async () => { fireEvent.click(within(panel).getByRole("button", { name: /定位 CLI/ })); });
    await act(async () => { finishOldRefresh({ ok: true, data: { codex: previous } }); });
    expect(within(panel).queryByText("Previous binding failure")).not.toBeInTheDocument();
    expect(mocks.bind).toHaveBeenCalledWith("codex-cli", "/new/codex");
    expect(refreshButton).toBeEnabled();
  });

  it("resumes polling when returning to a login that is already running", async () => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: {
      ...readyCodexStatus, login: { state: "running" },
    } } });
    vi.useFakeTimers();
    await act(async () => { render(<AgentIntegrationPage />); });
    const panel = screen.getByTestId("agent-panel-codex");
    expect(within(panel).getByText("正在登录")).toBeInTheDocument();
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: {
      ...readyCodexStatus, login: { state: "failed", message: "Login completed after navigation" },
    } } });
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(within(panel).getByText("Login completed after navigation")).toBeInTheDocument();
  });

  it("keeps polling a running login after the initial recheck window", async () => {
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: true, ready: false,
      unavailable_reason: "Codex CLI is not signed in",
    } } });
    const running = { ...readyCodexStatus, login: { state: "running" } };
    mocks.action.mockResolvedValue({ ok: true, data: running });
    render(<AgentIntegrationPage />);
    const panel = await screen.findByTestId("agent-panel-codex");
    const login = await within(panel).findByRole("button", { name: /登录/ });
    await waitFor(() => expect(screen.getByRole("button", { name: /刷\s*新/ })).toBeEnabled());
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: running } });
    vi.useFakeTimers();
    await act(async () => { fireEvent.click(login); });
    await act(async () => { await vi.advanceTimersByTimeAsync(130_000); });
    const calls = mocks.statuses.mock.calls.length;
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000); });
    expect(mocks.statuses.mock.calls.length).toBeGreaterThan(calls);
  });

  it("keeps CLI diagnostics without exposing the detected path or replacement button", async () => {
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: true, ready: false,
      unavailable_reason: "Codex CLI failed to start: missing native dependency",
      cli_path: "/broken/bin/codex", cli_source: "path",
    } } });
    render(<AgentIntegrationPage />);
    const panel = await screen.findByTestId("agent-panel-codex");
    expect(await within(panel).findByText("Codex CLI failed to start: missing native dependency")).toBeInTheDocument();
    expect(within(panel).queryByText("/broken/bin/codex")).not.toBeInTheDocument();
    expect(within(panel).queryByText("系统 PATH")).not.toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /重新选择 CLI/ })).not.toBeInTheDocument();
    fireEvent.click(panel.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
    expect(within(panel).queryByText("CLI 未登录")).not.toBeInTheDocument();
    expect(within(panel).getByText("登录状态检测失败")).toBeInTheDocument();
  });

  it("supports explicit CLI location without making it a separate permanent panel", async () => {
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      ...readyCodexExecutor,
      installed: false,
      host_online: true,
      unavailable_reason: "Codex CLI is not installed",
    }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { codex: { provider: "codex", enabled: false, installed: false, ready: false } },
    });
    mocks.selectExecutable.mockResolvedValue("D:\\Agents\\codex.cmd");
    mocks.bind.mockResolvedValue({
      ok: true,
      data: { target: "codex-cli", configured: true, path: "D:\\Agents\\codex.cmd" },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    fireEvent.click(within(codex).getByRole("button", { name: /定位 CLI/ }));
    await waitFor(() => expect(mocks.bind).toHaveBeenCalledWith("codex-cli", "D:\\Agents\\codex.cmd"));
  });

  it("binds a missing Codex Desktop separately from the Codex CLI executor", async () => {
    mocks.platform.mockReturnValue(null);
    Object.defineProperty(navigator, "platform", { configurable: true, value: "MacIntel" });
    mocks.statuses.mockResolvedValue({
      ok: true,
      data: { codex: {
        ...readyCodexStatus,
        state: "requirements_missing",
        requirements: [{ id: "codex_desktop", description: "Codex Desktop installed", satisfied: false }],
      } },
    });
    mocks.bind.mockResolvedValue({
      ok: true,
      data: {
        target: "codex-desktop",
        configured: true,
        path: "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT",
      },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    fireEvent.click(within(codex).getAllByRole("button", { name: /输入本机路径/ })[0]);
    const dialog = screen.getByRole("dialog");
    const input = within(dialog).getByPlaceholderText("例如 /Applications/ChatGPT.app/Contents/MacOS/ChatGPT");
    fireEvent.change(input, { target: { value: "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT" } });
    fireEvent.click(screen.getByRole("button", { name: /保\s*存/ }));
    await waitFor(() => expect(mocks.bind).toHaveBeenCalledWith(
      "codex-desktop",
      "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT",
    ));
    expect(mocks.bind).not.toHaveBeenCalledWith("codex-cli", expect.anything());
  });

  it("shows a macOS path example and accepts a validated host path from the Docker browser", async () => {
    mocks.platform.mockReturnValue(null);
    Object.defineProperty(navigator, "platform", { configurable: true, value: "MacIntel" });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{
      ...readyCodexExecutor,
      installed: false,
      unavailable_reason: "Codex CLI is not installed",
    }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { codex: { provider: "codex", enabled: false, installed: false, ready: false } },
    });
    mocks.bind.mockResolvedValue({
      ok: true,
      data: { target: "codex-cli", configured: true, path: "/opt/homebrew/bin/codex" },
    });

    render(<AgentIntegrationPage />);

    const codex = await screen.findByTestId("agent-panel-codex");
    fireEvent.click(await within(codex).findByRole("button", { name: /输入本机路径/ }));
    expect(within(screen.getByRole("dialog")).getByPlaceholderText("例如 /opt/homebrew/bin/codex")).toBeInTheDocument();
    fireEvent.change(within(screen.getByRole("dialog")).getByRole("textbox"), {
      target: { value: "/opt/homebrew/bin/codex" },
    });
    fireEvent.click(screen.getByRole("button", { name: /保\s*存/ }));

    await waitFor(() => expect(mocks.bind).toHaveBeenCalledWith("codex-cli", "/opt/homebrew/bin/codex"));
  });

  it("finishes the first refresh with a stale Host and picks up its next heartbeat without a retry loop", async () => {
    vi.useFakeTimers();
    const stale = {
      ...readyCodexExecutor,
      available: false,
      unavailable_reason: "Codex CLI is not signed in",
    };
    mocks.executors
      .mockResolvedValueOnce({ data: { data: { executors: [stale] } } })
      .mockResolvedValueOnce({ data: { data: { executors: [{ ...stale, available: true, unavailable_reason: "" }] } } });
    mocks.executorPolicies.mockResolvedValue({
      ok: true,
      data: { codex: { provider: "codex", enabled: true, installed: true, ready: true } },
    });

    await act(async () => { render(<AgentIntegrationPage />); });
    const codex = expandAgent("codex");
    expect(screen.getByRole("button", { name: /reload刷新/ })).toBeEnabled();
    fireEvent.click(codex.querySelector<HTMLButtonElement>(".agent-integration-card-toggle")!);
    const toggle = within(codex).getByRole("switch", { name: "LazyMind 调用 Codex CLI" });
    expect(toggle).toBeChecked();
    expect(within(codex).getByText("对话服务状态未同步")).toBeInTheDocument();
    await act(async () => { await vi.advanceTimersByTimeAsync(4999); });
    expect(mocks.executors).toHaveBeenCalledOnce();
    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    expect(mocks.executors).toHaveBeenCalledTimes(2);
    expect(mocks.executorPolicies).toHaveBeenCalledOnce();
    expect(within(codex).queryByText("对话服务状态未同步")).not.toBeInTheDocument();
    expect(toggle).toBeInTheDocument();
    expect(toggle).toBeChecked();
  });
  it.each(["zh-CN", "en-US"])("guides DSH installation without claiming runtime connectivity (%s)", async (language) => {
    await retryI18n.changeLanguage(language);
    const tr = (key: string) => retryI18n.t(`agentIntegration.dshInstallGuide.${key}`);
    const ready = { agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "ready",
      can_connect: true, requirements: [{ id: "dsh_desktop", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": ready } });
    mocks.action.mockResolvedValueOnce({ ok: true, data: { ...ready, state: "action_required",
      action: { kind: "quit_agent" }, issue: { code: "quit_required" } } })
      .mockResolvedValue({ ok: true, data: { ...ready, state: "enabled", enabled: true } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("deepseek-harness");
    const toggle = await within(card).findByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" });
    expect(toggle).toHaveAccessibleName("DeepSeek Harness Web 使用 LazyMind MCP");
    fireEvent.click(toggle);
    let dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(tr("prepareDescription"));
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: language === "zh-CN" ? /取\s*消/ : tr("cancel") }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(toggle);
    dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: tr("continue") }));
    await within(dialog).findByText(retryI18n.t("agentIntegration.quitRequired.title", { agent: "DeepSeek Harness" }));
    expect(within(dialog).queryByText(tr("installedTitle"))).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: tr("retryInstall") }));
    await within(dialog).findByText(tr("installedTitle"));
    expect(within(dialog).getByText(tr("installedDescription"))).toBeInTheDocument();
    expect(mocks.action).toHaveBeenCalledTimes(2);
    expect(mocks.action).toHaveBeenLastCalledWith("deepseek-harness", "connect");
    expect(within(dialog).getByRole("img", { name: tr("imageAlt") })).toHaveAttribute("src", "/installation-guides/deepseek-harness/enable.png");
    fireEvent.click(within(dialog).getByRole("button", { name: tr("enlargeImage") }));
    const dialogs = await screen.findAllByRole("dialog");
    expect(dialogs).toHaveLength(2);
    expect(within(dialogs[1]).getByRole("img", { name: tr("imageAlt") })).toHaveAttribute("src", "/installation-guides/deepseek-harness/enable.png");
  });

  const guidedAgents = [
    {
      agent: "codex",
      guide: zhCN.agentIntegration.codexInstallGuide,
      image: zhCN.agentIntegration.codexInstallGuide.enableImageAlt,
      dismiss: zhCN.agentIntegration.codexInstallGuide.later,
      prepare: zhCN.agentIntegration.codexInstallGuide.saveDescription,
      confirm: zhCN.agentIntegration.codexInstallGuide.saveAndContinue,
    },
    {
      agent: "workbuddy",
      guide: zhCN.agentIntegration.workbuddyInstallGuide,
      image: zhCN.agentIntegration.workbuddyInstallGuide.entryImageAlt,
      dismiss: zhCN.agentIntegration.workbuddyInstallGuide.later,
      prepare: zhCN.agentIntegration.workbuddyInstallGuide.saveDescription,
      confirm: zhCN.agentIntegration.workbuddyInstallGuide.saveAndContinue,
    },
    {
      agent: "deepseek-harness",
      guide: zhCN.agentIntegration.dshInstallGuide,
      image: zhCN.agentIntegration.dshInstallGuide.imageAlt,
      dismiss: /关\s*闭/,
      prepare: zhCN.agentIntegration.dshInstallGuide.prepareDescription,
      confirm: zhCN.agentIntegration.dshInstallGuide.continue,
    },
  ] as const;

  it.each(guidedAgents)("opens installation help without reconnecting $agent", async ({ agent, guide, image, dismiss }) => {
    const status = connectedInboundStatus(agent);
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    const toggle = await within(card).findByRole("switch", { name: /使用 LazyMind/ });
    expect(toggle).toBeChecked();
    fireEvent.click(within(card).getByRole("button", { name: new RegExp(guide.entry) }));
    const dialog = await screen.findByRole("dialog", { name: guide.title });
    expect(within(dialog).getByRole("img", { name: image })).toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: dismiss }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.action).not.toHaveBeenCalled();
    expect(toggle).toBeChecked();
  });

  it.each(guidedAgents)("reconnects $agent only after confirmation", async ({ agent, guide, prepare, confirm }) => {
    const configured = connectedInboundStatus(agent);
    const waiting = {
      ...configured,
      connection: { ...configured.connection, control_ready: false, runtime_state: "waiting" },
    };
    mocks.statuses.mockResolvedValue({ ok: true, data: {
      [agent]: { ...waiting, issue: { code: "pairing_account_mismatch" } },
    } });
    mocks.action.mockResolvedValue({ ok: true, data: waiting });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    fireEvent.click(await within(card).findByRole("button", { name: guide.reconnect }));
    const dialog = await screen.findByRole("dialog", { name: guide.title });
    expect(dialog).toHaveTextContent(prepare);
    expect(mocks.action).not.toHaveBeenCalled();
    const toggle = within(card).getByRole("switch", { name: /使用 LazyMind/ });
    expect(toggle).toBeChecked();
    fireEvent.click(within(dialog).getByRole("button", { name: confirm }));
    await within(dialog).findByText(guide.installedTitle);
    expect(mocks.action.mock.calls).toEqual([[agent, "connect"]]);
    expect(toggle).toBeChecked();
  });

  it("offers an explicit reconnect while DSH is healthy", async () => {
    const agent = "deepseek-harness";
    const guide = zhCN.agentIntegration.dshInstallGuide;
    const status = connectedInboundStatus(agent);
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    const toggle = await within(card).findByRole("switch", { name: /使用 LazyMind/ });
    await within(card).findByText("已连接");
    fireEvent.click(within(card).getByRole("button", { name: guide.reconnect }));
    expect(await screen.findByRole("dialog", { name: guide.title })).toHaveTextContent(guide.prepareDescription);
    expect(mocks.action).not.toHaveBeenCalled();
    expect(toggle).toBeChecked();
  });

  it("detects DSH from the Web profile and does not ask for a local path", async () => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": {
      agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "ready",
      requirements: [
        { id: "dsh_web", description: "DSH installed", satisfied: true },
        { id: "dsh_web_initialized", description: "DSH launched", satisfied: true },
      ],
    } } });
    render(<AgentIntegrationPage />);
    await screen.findByText("外部 Agent 集成");
    const dsh = expandAgent("deepseek-harness");
    expect(within(dsh).getByText("已安装")).toBeInTheDocument();
    expect(within(dsh).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeEnabled();
    expect(within(dsh).queryByRole("button", { name: /输入本机路径|定位 CLI|查看安装指南/ })).not.toBeInTheDocument();
  });

  it("keeps an enabled DSH connection installed without a path picker", async () => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": {
      agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "enabled",
      requirements: [{ id: "dsh_web", description: "DSH missing", satisfied: false }],
    } } });
    render(<AgentIntegrationPage />);
    await screen.findByText("外部 Agent 集成");
    const dsh = expandAgent("deepseek-harness");
    expect(within(dsh).getByText("已安装")).toBeInTheDocument();
    expect(within(dsh).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeChecked();
    expect(within(dsh).queryByRole("button", { name: /输入本机路径|定位 CLI|查看安装指南/ })).not.toBeInTheDocument();
  });

  it.each(["zh-CN", "en-US"])("uses one screenshot to confirm Codex plugin installation and enablement (%s)", async (language) => {
    await retryI18n.changeLanguage(language);
    const tr = (key: string) => retryI18n.t(`agentIntegration.codexInstallGuide.${key}`);
    const installed = { ...readyCodexStatus, state: "enabled", enabled: true,
      connection: { mcp_configured: true, mcp_enabled: true, mcp_trusted: true, control_ready: true, runtime_state: "connected", lazymind_state: "connected" } };
    mocks.action.mockResolvedValue({ ok: true, data: installed });
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    fireEvent.click(await within(card).findByRole("switch", { name: "Codex 桌面端使用 LazyMind" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("img", { name: tr("enableImageAlt") })).toHaveAttribute("src", "/installation-guides/codex/enable.png");
    fireEvent.click(within(dialog).getByRole("button", { name: tr("saveAndContinue") }));
    const guide = await within(dialog).findByRole("img", { name: tr("enableImageAlt") });
    expect(guide).toHaveAttribute("src", "/installation-guides/codex/enable.png");
    expect(within(dialog).queryByRole("button", { name: tr("next") })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: tr("back") })).not.toBeInTheDocument();
    fireEvent.click(await within(dialog).findByRole("button", { name: tr("enabledConfirmation") }));
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: installed } });
    fireEvent.click(within(dialog).getByRole("button", { name: tr("check") }));
    expect(await within(dialog).findByText(tr("successTitle"))).toBeInTheDocument();
  });

  it("keeps Codex enabled on a control failure and still supports explicit off/on", async () => {
    mocks.statuses.mockResolvedValue({ok:true,data:{codex:{...readyCodexStatus,state:"enabled",enabled:true,message:"CDP offline",issue:{code:"cdp_unavailable"},
      connection:{mcp_configured:true,mcp_enabled:true,mcp_trusted:true,control_ready:false,presentation_status:"host-offline"}}}});
    mocks.action.mockResolvedValue({ok:true,data:{...readyCodexStatus,state:"ready",enabled:false}});
    render(<AgentIntegrationPage />);
    const card=expandAgent("codex");
    await within(card).findByText(retryI18n.t("agentIntegration.connectionErrors.cdp_unavailable", { agent: "Codex" }));
    expect(within(card).queryByRole("button",{name:"agentIntegration.retryConnection"})).not.toBeInTheDocument();
    const toggle=within(card).getByRole("switch",{name:"Codex 桌面端使用 LazyMind"});
    expect(toggle).toBeChecked();
    fireEvent.click(toggle);
    await waitFor(() => expect(toggle).not.toBeChecked());
    expect(mocks.action).toHaveBeenCalledWith("codex","disconnect");
    fireEvent.click(toggle);
    const dialog=await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(zhCN.agentIntegration.codexInstallGuide.saveDescription);
    expect(mocks.action).toHaveBeenCalledTimes(1);
  });

  it("switches Codex from the target deployment after restart confirmation", async () => {
    const agent = "codex";
    const connected = connectedInboundStatus(agent);
    const configured = { ...connected, state: "conflict", enabled: false,
      can_connect: true, can_disconnect: false, message: "An MCP server named lazymind already exists",
      diagnostic_id: "configuration-test", diagnostic_log: "~/logs/agent-setup.log",
      issue: { code: "environment_mismatch" }, connection: undefined };
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: configured } });
    mocks.action.mockResolvedValue({ ok: true, data: connected });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    await within(card).findByText(zhCN.agentIntegration.setupFeedback.codexSwitchDeployment);
    expect(within(card).queryByText(/MCP server named/)).not.toBeInTheDocument();
    const toggle = within(card).getAllByRole("switch")[0];
    expect(toggle).not.toBeChecked();
    expect(toggle).toBeEnabled();
    fireEvent.click(toggle);
    const guide = zhCN.agentIntegration.codexInstallGuide;
    const dialog = await screen.findByRole("dialog", { name: guide.title });
    expect(dialog).toHaveTextContent(guide.saveDescription);
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: guide.saveAndContinue }));
    await waitFor(() => expect(mocks.action.mock.calls).toEqual([[agent, "connect"]]));
    await waitFor(() => expect(toggle).toBeChecked());
  });

  it.each(["cursor", "raccoon", "traework", "deepseek-harness"])("lets %s connect over another deployment's managed registration", async (agent) => {
    const configured = { agent, display_name: agent, state: "conflict", enabled: false, can_connect: true,
      can_disconnect: false, issue: { code: "environment_mismatch" },
      requirements: [{ id: `${agent}_desktop`, satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: configured } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...configured, state: "enabled", enabled: true, issue: undefined } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    await within(card).findByText(zhCN.agentIntegration.setupFeedback.environmentMismatch);
    const toggle = within(card).getAllByRole("switch")[0];
    expect(toggle).not.toBeChecked();
    expect(toggle).toBeEnabled();
    fireEvent.click(toggle);
    if (agent === "deepseek-harness") {
      const dialog = await screen.findByRole("dialog");
      expect(mocks.action).not.toHaveBeenCalled();
      fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.dshInstallGuide.continue }));
    }
    await waitFor(() => expect(mocks.action).toHaveBeenCalledWith(agent, "connect"));
    expect(mocks.action).toHaveBeenCalledOnce();
  });

  it.each([true, false])("switches WorkBuddy to the current deployment with one request (expanded: %s)", async (expanded) => {
    const installed = connectedInboundStatus("workbuddy");
    const occupied = { ...installed, state: "conflict", enabled: false, can_connect: true, can_disconnect: false,
      issue: { code: "environment_mismatch" }, connection: undefined };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: occupied } });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{ id: "workbuddy", installed: true, host_online: true, available: true }] } } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { workbuddy: { provider: "workbuddy", enabled: false, installed: true, ready: true } } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...installed, issue: { code: "mcp_trust_required" },
      connection: { ...installed.connection, mcp_trusted: false } } });
    render(<ConfigProvider theme={{ token: { motion: false } }}><AgentIntegrationPage /></ConfigProvider>);
    const card = expanded ? expandAgent("workbuddy") : screen.getByTestId("agent-panel-workbuddy");
    const toggle = await within(card).findByRole("switch", { name: "WorkBuddy 使用 LazyMind" });
    await waitFor(() => expect(toggle).toBeEnabled());
    expect(toggle).not.toBeChecked();
    if (expanded) {
      await within(card).findByText(zhCN.agentIntegration.setupFeedback.environmentMismatch);
      expect(within(card).queryByText(zhCN.agentIntegration.setupFeedback.workbuddyRegistrationOccupied)).not.toBeInTheDocument();
      expect(within(card).queryByRole("button", { name: zhCN.agentIntegration.workbuddyInstallGuide.reconnect })).not.toBeInTheDocument();
    }
    fireEvent.click(toggle);
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(zhCN.agentIntegration.workbuddyInstallGuide.installedTitle)).toBeInTheDocument();
    expect(dialog).not.toHaveTextContent(zhCN.agentIntegration.workbuddyInstallGuide.saveDescription);
    expect(mocks.action).toHaveBeenCalledTimes(1);
    expect(mocks.action).toHaveBeenCalledWith("workbuddy", "connect");
    expect(toggle).toBeChecked();
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.workbuddyInstallGuide.next }));
    expect(within(dialog).getByRole("img", { name: zhCN.agentIntegration.workbuddyInstallGuide.trustImageAlt })).toBeInTheDocument();
  });

  it("retries failed cleanup after the Agent entry has already been removed", async () => {
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "error", enabled: false,
      retry_action: "disconnect", can_disconnect: false, can_connect: true,
      issue: { code: "configuration_failed" }, message: "startup cleanup failed",
      requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...status, state: "ready", issue: undefined, retry_action: undefined, message: "" } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("workbuddy");
    await within(card).findByText(zhCN.agentIntegration.setupFeedback.disableFailed);
    expect(within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" })).not.toBeChecked();
    fireEvent.click(within(card).getByRole("button", { name: zhCN.agentIntegration.retryDisconnection }));
    await waitFor(() => expect(mocks.action).toHaveBeenCalledWith("workbuddy", "disconnect"));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("reports login request failures using the existing login feedback", async () => {
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { codex: {
      provider: "codex", enabled: false, installed: true, ready: false, unavailable_reason: "Codex CLI is not signed in",
    } } });
    mocks.action.mockResolvedValue({ ok: false, reason: "operation_failed", error: "private login error" });
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    fireEvent.click(await within(card).findByRole("button", { name: /登录/ }));
    await screen.findByText(zhCN.agentIntegration.loginStates.failed);
    expect(screen.queryByText("private login error")).not.toBeInTheDocument();
    expect(screen.queryByText(zhCN.agentIntegration.setupFeedback.enableFailed)).not.toBeInTheDocument();
  });

  it("keeps configuration status unknown when it cannot be read", async () => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { raccoon: {
      agent: "raccoon", display_name: "Raccoon", state: "error", message: "private raw failure",
      issue: { code: "configuration_unreadable" }, requirements: [{ id: "raccoon_desktop", satisfied: true }],
    } } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("raccoon");
    await within(card).findByText(zhCN.agentIntegration.setupFeedback.readFailed);
    expect(within(card).getByText(zhCN.agentIntegration.connectionIssues.configuration_unreadable)).toBeInTheDocument();
    expect(within(card).queryByRole("switch")).not.toBeInTheDocument();
    expect(card).not.toHaveTextContent("private raw failure");
  });

  it("shows a closed app as waiting instead of a connection error", async () => {
    mocks.statuses.mockResolvedValue({ok:true,data:{codex:{...readyCodexStatus,state:"enabled",enabled:true,
      connection:{mcp_configured:true,control_ready:false,presentation_status:"host-offline",runtime_state:"waiting"}}}});
    render(<AgentIntegrationPage />);
    const card=expandAgent("codex");
    await within(card).findByText(zhCN.agentIntegration.enabledPendingConnection);
    expect(within(card).queryByRole("alert")).not.toBeInTheDocument();
    expect(within(card).getByRole("switch",{name:"Codex 桌面端使用 LazyMind"})).toBeChecked();
  });

  it.each(["connection_required", "waiting", "unavailable"])("requires a connection before confirming an installed Codex plugin (%s)", async (runtimeState) => {
    const disconnected = { ...readyCodexStatus, state: "enabled", enabled: true,
      connection: { mcp_configured: true, mcp_enabled: true, mcp_trusted: true,
        control_ready: false, presentation_status: "host-offline", runtime_state: runtimeState } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: disconnected } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...disconnected,
      connection: { ...disconnected.connection, control_ready: true, lazymind_state: "connected", runtime_state: "connected" } } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    await waitFor(() => expect(within(card).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" })).toBeChecked());
    expect(within(card).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" })).toBeChecked();
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(within(card).getByRole("button", { name: /安装引导/ }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(zhCN.agentIntegration.codexInstallGuide.saveDescription);
    expect(within(dialog).queryByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.enabledConfirmation })).not.toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.saveAndContinue }));
    await waitFor(() => expect(mocks.action).toHaveBeenCalledWith("codex", "connect"));
    expect(await within(dialog).findByRole("img", { name: zhCN.agentIntegration.codexInstallGuide.enableImageAlt })).toBeInTheDocument();
  });

  it.each(["cdp_unavailable", "capability_unavailable", undefined])("does not complete Codex setup when session control is lost (%s)", async (issue) => {
    const installed = { ...readyCodexStatus, state: "enabled", enabled: true,
      connection: { mcp_configured: true, mcp_enabled: true, mcp_trusted: true, control_ready: true, runtime_state: "connected", lazymind_state: "connected" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: installed } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    fireEvent.click(await within(card).findByRole("button", { name: /安装引导/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.enabledConfirmation }));
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: { ...installed,
      connection: { ...installed.connection, control_ready: false }, issue: issue ? { code: issue } : undefined } } });
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.check }));
    const labels = zhCN.agentIntegration.codexInstallGuide;
    expect(await within(dialog).findByText(issue === "capability_unavailable" ? labels.controlUnavailableTitle : labels.notReadyTitle)).toBeInTheDocument();
    expect(within(dialog).getByText(issue
      ? retryI18n.t(`agentIntegration.connectionErrors.${issue}`, { agent: "Codex" })
      : zhCN.agentIntegration.codexInstallGuide.controlUnavailableDescription)).toBeInTheDocument();
    expect(within(dialog).queryByText(zhCN.agentIntegration.codexInstallGuide.successTitle)).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.done })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.reconnect }));
    expect(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.saveAndContinue })).toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it("retries Codex connection after a refused quit without getting stuck in the guide", async () => {
    const disconnected = { ...readyCodexStatus, state: "ready", enabled: true };
    const connected = { ...readyCodexStatus, state: "enabled", enabled: true,
      connection: { mcp_configured: true, mcp_enabled: true, mcp_trusted: true, control_ready: true, runtime_state: "connected", lazymind_state: "connected" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: disconnected } });
    mocks.action.mockResolvedValueOnce({ ok: false, reason: "operation_failed", error: "Codex refused to close" })
      .mockResolvedValueOnce({ ok: true, data: connected });
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    fireEvent.click(await within(card).findByRole("button", { name: /安装引导/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.saveAndContinue }));
    await within(dialog).findByText(zhCN.agentIntegration.codexInstallGuide.installFailedTitle);
    expect(within(dialog).getByText(zhCN.agentIntegration.setupFeedback.enableFailed)).toBeInTheDocument();
    expect(mocks.action).toHaveBeenCalledTimes(1);
    // After resolving Codex's quit dialog, an explicit retry must run Connect again.
    fireEvent.click(within(dialog).getByRole("button", { name: zhCN.agentIntegration.codexInstallGuide.retryInstall }));
    await within(dialog).findByText(zhCN.agentIntegration.codexInstallGuide.installedTitle);
    expect(mocks.action).toHaveBeenCalledTimes(2);
    expect(within(dialog).queryByText(zhCN.agentIntegration.codexInstallGuide.installFailedTitle)).not.toBeInTheDocument();
    expect(screen.queryByText(zhCN.agentIntegration.setupFeedback.enableFailed)).not.toBeInTheDocument();
  });

  it.each(["codex", "workbuddy"] as const)("refreshes %s health on focus without changing its enabled choice", async agent => {
    const installed = connectedInboundStatus(agent);
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: installed } });
    await act(async () => { render(<AgentIntegrationPage />); });
    const card = within(expandAgent(agent));
    const toggle = card.getByRole("switch", { name: /使用 LazyMind/ });
    expect(toggle).toBeChecked();
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: {
      ...installed, issue: { code: "startup_unavailable" },
      connection: { ...installed.connection, control_ready: false, runtime_state: "unavailable" },
    } } });
    fireEvent.focus(window);
    const group = agent === "codex" ? "connectionErrors" : "workbuddyErrors";
    await card.findByText(retryI18n.t(`agentIntegration.${group}.startup_unavailable`, { agent: installed.display_name }));
    expect(toggle).toBeChecked();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it.each([
    { language: "zh-CN", code: "mcp_trust_required", field: "mcp_trusted" },
    { language: "en-US", code: "mcp_trust_required", field: "mcp_trusted" },
    { language: "zh-CN", code: "mcp_enable_required", field: "mcp_enabled" },
    { language: "en-US", code: "mcp_enable_required", field: "mcp_enabled" },
  ] as const)("guides WorkBuddy connector setup and clears it after confirmation ($code, $language)", async ({ language, code, field }) => {
    await retryI18n.changeLanguage(language);
    const setupMessage = (language === "zh-CN" ? zhCN : enUS).agentIntegration.workbuddyErrors[code];
    const installed = { agent: "workbuddy", display_name: "WorkBuddy", state: "enabled", enabled: true,
      can_connect: true, can_disconnect: true,
      requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }],
      connection: { mcp_configured: true, mcp_trusted: true, mcp_enabled: true,
        control_ready: true, lazymind_state: "connected", presentation_status: "mounted", runtime_state: "connected" } };
    const unconfirmed = { ...installed, issue: { code }, message: "Complete connector setup.",
      connection: { ...installed.connection, [field]: false } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: unconfirmed } });
    render(<AgentIntegrationPage />);
    await screen.findByText("外部 Agent 集成");
    const card = expandAgent("workbuddy");
    const toggle = within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" });
    const assertSetupRequired = async () => {
      expect(await within(card).findByRole("alert")).toHaveTextContent(setupMessage);
      expect(within(card).queryByText(retryI18n.t("agentIntegration.setupFeedback.connectionUnavailable"))).not.toBeInTheDocument();
      expect(toggle).toBeChecked();
    };
    await assertSetupRequired();
    fireEvent.click(within(card).getByRole("button", { name: new RegExp(retryI18n.t("agentIntegration.workbuddyInstallGuide.entry")) }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(retryI18n.t("agentIntegration.workbuddyInstallGuide.entryDescription"));
    fireEvent.click(within(dialog).getByRole("button", { name: retryI18n.t("agentIntegration.workbuddyInstallGuide.later") }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    for (const status of [installed, unconfirmed, installed]) {
      mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
      fireEvent.focus(window);
      if (status === unconfirmed) await assertSetupRequired();
      else await waitFor(() => expect(within(card).queryByRole("alert")).not.toBeInTheDocument());
      expect(toggle).toBeChecked();
    }
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it.each(["zh-CN", "en-US"].flatMap(language => (["codex", "workbuddy", "deepseek-harness"] as const).map(agent => ({ language, agent }))))("prioritizes account pairing feedback and opens the confirmation guide for $agent ($language)", async ({ language, agent }) => {
    await retryI18n.changeLanguage(language);
    const status = { agent, display_name: inboundAgentNames[agent], state: "enabled", enabled: true,
      can_connect: true, can_disconnect: true, issue: { code: "pairing_account_mismatch" },
      requirements: [{ id: "installed", satisfied: true }],
      connection: { mcp_configured: true, mcp_trusted: true, mcp_enabled: true, control_ready: false, runtime_state: "waiting" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    const group = agent === "codex" ? "connectionErrors" : agent === "workbuddy" ? "workbuddyErrors" : "dshErrors";
    const expected = retryI18n.t(`agentIntegration.${group}.pairing_account_mismatch`, { agent: status.display_name });
    expect(await within(card).findByRole("alert")).toHaveTextContent(expected);
    expect(card.querySelector(".agent-integration-method-status")).not.toHaveTextContent(/Codex|WorkBuddy|DeepSeek Harness|\bDSH\b/i);
    expect(within(card).queryByText(retryI18n.t("agentIntegration.waitingForApplicationDescription", { agent: status.display_name }))).not.toBeInTheDocument();
    expect(within(card).queryByText(zhCN.agentIntegration.setupFeedback.connectionUnavailable)).not.toBeInTheDocument();
    expect(within(card).queryByText("等待应用启动")).not.toBeInTheDocument();
    mocks.statuses.mockResolvedValue({ ok: false, reason: "unavailable" });
    await act(async () => { fireEvent.focus(window); });
    expect(within(card).getByRole("alert")).toHaveTextContent(expected);
    await waitFor(() => expect(within(card).getByRole("alert")).toHaveTextContent(retryI18n.t("agentIntegration.repairRequest.inspectionUnavailable")));
    expect(within(card).getByText(retryI18n.t("agentIntegration.setupFeedback.unknown"))).toBeInTheDocument();
    fireEvent.click(within(card).getByRole("button", { name: retryI18n.t("agentIntegration.workbuddyInstallGuide.reconnect") }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
    expect(within(card).getByRole("switch", { name: /使用 LazyMind/ })).toBeChecked();
  });

  it.each(["codex", "workbuddy"] as const)("explains missing session control and opens its guide without reconnecting %s", async (agent) => {
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: {
      agent, display_name: inboundAgentNames[agent], state: "enabled", enabled: true, can_connect: true,
      requirements: [{ id: "installed", satisfied: true }],
      connection: { mcp_configured: true, mcp_trusted: true, mcp_enabled: true, control_ready: false, runtime_state: "connection_required" },
    } } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    const expected = retryI18n.t("agentIntegration.connectionErrors.connection_required", { agent: retryI18n.t(`agentIntegration.mcpClients.${agent}`) });
    expect(await within(card).findByText(expected)).toBeInTheDocument();
    expect(card.querySelector(".agent-integration-method-status")).not.toHaveTextContent(/Codex|WorkBuddy|DeepSeek Harness|\bDSH\b/i);
    expect(within(card).queryByRole("alert")).not.toBeInTheDocument();
    fireEvent.click(within(card).getByRole("button", { name: "重新连接" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it.each(["host_unavailable", "cdp_unavailable", "configuration_unreadable", "pairing_disabled"])("does not infer incomplete WorkBuddy setup from %s", async (code) => {
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: "enabled", enabled: true,
      message: "Connection check failed.", issue: { code },
      connection: { mcp_configured: true, mcp_trusted: false, mcp_enabled: false, control_ready: false } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    render(<AgentIntegrationPage />);
    await screen.findByText("外部 Agent 集成");
    const card = expandAgent("workbuddy");
    expect(await within(card).findByRole("alert")).toHaveTextContent(retryI18n.t(code === "configuration_unreadable" ? "agentIntegration.setupFeedback.readFailed"
      : `agentIntegration.${code === "cdp_unavailable" ? "connectionErrors" : "workbuddyErrors"}.${code}`, { agent: "WorkBuddy" }));
    expect(within(card).queryByText(zhCN.agentIntegration.workbuddyErrors.mcp_trust_required)).not.toBeInTheDocument();
    expect(within(card).queryByText(zhCN.agentIntegration.workbuddyErrors.mcp_enable_required)).not.toBeInTheDocument();
  });

  it.each(["waiting", "unavailable", "missing"])("preserves configured WorkBuddy state when health is %s", async (scenario) => {
    const status = { agent: "workbuddy", display_name: "WorkBuddy", state: scenario === "missing" ? "ready" : "enabled", enabled: true,
      can_disconnect: true, message: scenario === "waiting" ? "" : "unavailable",
      requirements: [{ id: "workbuddy_desktop", satisfied: true }, { id: "workbuddy_desktop_initialized", satisfied: true }],
      issue: scenario === "waiting" ? undefined : { code: scenario === "missing" ? "installation_unavailable" : "cdp_unavailable" },
      connection: { mcp_configured: true, control_ready: false, presentation_status: "host-offline", runtime_state: scenario === "waiting" ? "waiting" : "unavailable" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { workbuddy: status } });
    mocks.executors.mockResolvedValue({ data: { data: { executors: [{ id: "workbuddy", installed: true, host_online: true, available: true }] } } });
    mocks.executorPolicies.mockResolvedValue({ ok: true, data: { workbuddy: { provider: "workbuddy", enabled: false, installed: true, ready: true } } });
    render(<AgentIntegrationPage />);
    await waitFor(() => expect(screen.getByTestId("agent-panel-workbuddy")).toHaveTextContent("已安装"));
    const card = expandAgent("workbuddy");
    expect(within(card).getByRole("switch", { name: "WorkBuddy 使用 LazyMind" })).toBeChecked();
    if (scenario === "waiting") {
      expect(within(card).getByText(zhCN.agentIntegration.enabledPendingConnection)).toBeInTheDocument();
      expect(within(card).queryByRole("alert")).not.toBeInTheDocument();
    } else expect(within(card).getByText(retryI18n.t(`agentIntegration.connectionErrors.${scenario === "missing" ? "installation_unavailable" : "cdp_unavailable"}`, { agent: "WorkBuddy" }))).toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it.each(["workbuddy", "codex", "deepseek-harness"])("shows a recoverable quit request for %s", async (agent) => {
    const name = agent === "workbuddy" ? "WorkBuddy" : agent === "codex" ? "Codex" : "DeepSeek Harness";
    const status = { agent, display_name: name, state: "action_required", enabled: true,
      action: { kind: "quit_agent" }, issue: { code: "quit_required" }, message: "quit required",
      can_connect: true, can_disconnect: true, requirements: [{ id: "installed", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    await within(card).findByText(retryI18n.t("agentIntegration.quitRequired.waiting", { agent: name }));
    expect(within(card).getByRole("button", { name: zhCN.agentIntegration.quitRequired.retryInstall })).toBeEnabled();
    expect(card.querySelector(".agent-integration-stage-hint.is-warning")).not.toBeNull();
    expect(card.querySelector(".agent-integration-stage-hint.is-error")).toBeNull();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it("keeps a pending DSH disconnect through polls, focus, remount and retry", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const agent = "deepseek-harness";
    const connected = { agent, display_name: "DeepSeek Harness", state: "enabled", enabled: true,
      can_connect: true, can_disconnect: true, requirements: [{ id: "dsh_desktop", satisfied: true }] };
    const quit = { ...connected, state: "action_required", retry_action: "disconnect",
      action: { kind: "quit_agent" }, issue: { code: "quit_required" } };
    const exited = { ...quit, action: undefined, issue: { code: "disconnect_pending" } };
    const disconnected = { ...connected, state: "ready", enabled: false, can_disconnect: false };
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: connected } });
    mocks.action.mockResolvedValue({ ok: true, data: quit });
    const first = render(<AgentIntegrationPage />);
    let card = expandAgent(agent);
    const toggle = await within(card).findByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" });
    await waitFor(() => expect(toggle).toBeChecked());
    fireEvent.click(toggle);
    await within(card).findByRole("button", { name: zhCN.agentIntegration.quitRequired.retryDisconnect });
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: quit } });
    const polls = mocks.statuses.mock.calls.length;
    await act(async () => { await vi.advanceTimersByTimeAsync(5100); });
    expect(mocks.statuses.mock.calls.length).toBeGreaterThan(polls);
    expect(card.querySelector(".agent-integration-stage-hint.is-warning")).not.toBeNull();
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: exited } });
    fireEvent.focus(window);
    await within(card).findByText(retryI18n.t("agentIntegration.quitRequired.exitedDescription", { agent: "DeepSeek Harness" }));
    expect(toggle).toBeChecked();
    expect(mocks.action).toHaveBeenCalledTimes(1);
    first.unmount();
    render(<AgentIntegrationPage />);
    card = expandAgent(agent);
    await within(card).findByText(retryI18n.t("agentIntegration.quitRequired.exitedDescription", { agent: "DeepSeek Harness" }));
    // A failed health refresh must not erase the user action either.
    mocks.statuses.mockResolvedValue({ ok: false, reason: "unavailable" });
    await act(async () => { await vi.advanceTimersByTimeAsync(5100); });
    expect(card.querySelector(".agent-integration-stage-hint.is-warning")).not.toBeNull();
    expect(within(card).getByText(retryI18n.t("agentIntegration.quitRequired.exitedDescription", { agent: "DeepSeek Harness" }))).toBeInTheDocument();
    mocks.action.mockResolvedValue({ ok: true, data: disconnected });
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: disconnected } });
    fireEvent.click(within(card).getByRole("button", { name: zhCN.agentIntegration.quitRequired.retryDisconnect }));
    await waitFor(() => expect(within(card).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).not.toBeChecked());
    expect(card.querySelector(".agent-integration-stage-hint.is-warning")).toBeNull();
    expect(mocks.action).toHaveBeenLastCalledWith(agent, "disconnect");
  });

  it("preserves disconnect intent when retrying a manual quit request", async () => {
    const agent = "deepseek-harness";
    const status = { agent, display_name: "DeepSeek Harness", state: "action_required", enabled: true,
      action: { kind: "quit_agent" }, issue: { code: "quit_required" }, message: "quit required", retry_action: "disconnect",
      can_connect: true, can_disconnect: true, requirements: [{ id: "installed", satisfied: true }] };
    mocks.statuses.mockResolvedValue({ ok: true, data: { [agent]: status } });
    mocks.action.mockResolvedValue({ ok: true, data: { ...status, state: "ready", enabled: false, can_disconnect: false, action: undefined, issue: undefined, message: "" } });
    render(<AgentIntegrationPage />);
    const card = expandAgent(agent);
    fireEvent.click(await within(card).findByRole("button", { name: zhCN.agentIntegration.quitRequired.retryDisconnect }));
    await waitFor(() => expect(mocks.action).toHaveBeenCalledWith(agent, "disconnect"));
    expect(mocks.action).not.toHaveBeenCalledWith(agent, "connect");
  });

  it("keeps a connected Codex through a transient background inspection failure", async () => {
    const result = { ok: true, data: { codex: connectedInboundStatus("codex") } };
    mocks.statuses.mockResolvedValue(result);
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    await within(card).findByText(zhCN.agentIntegration.connected);
    await waitFor(() => expect(mocks.executors).toHaveBeenCalled());
    await act(async () => {});
    mocks.statuses.mockClear().mockResolvedValueOnce({ ok: false, reason: "agent_status_timeout" }).mockResolvedValue(result);
    fireEvent.focus(window);
    await waitFor(() => expect(mocks.statuses).toHaveBeenCalledTimes(2));
    expect(within(card).getByText(zhCN.agentIntegration.connected)).toBeVisible();
    expect(within(card).queryByText(zhCN.agentIntegration.repairRequest.inspectionUnavailable)).toBeNull();
  });

  it("marks DSH health unknown after bridge loss and recovers on focus without changing the enabled choice", async () => {
    const connected = { agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "enabled", enabled: true,
      can_connect: true, can_disconnect: true, requirements: [{ id: "dsh_desktop", satisfied: true }],
      connection: { mcp_configured: true, mcp_trusted: true, mcp_enabled: true, control_ready: true,
        presentation_status: "ready", runtime_state: "connected" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": connected } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("deepseek-harness");
    const toggle = await within(card).findByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" });
    await within(card).findByText(zhCN.agentIntegration.connected);
    mocks.statuses.mockResolvedValue({ ok: false, reason: "unavailable" });
    fireEvent.focus(window);
    await within(card).findByText(zhCN.agentIntegration.repairRequest.inspectionUnavailable);
    expect(within(card).queryByText(zhCN.agentIntegration.dshErrors.host_unavailable)).not.toBeInTheDocument();
    expect(toggle).toBeChecked();
    expect(within(card).getByText(zhCN.agentIntegration.setupFeedback.unknown)).toBeInTheDocument();
    expect(within(card).queryByText(zhCN.agentIntegration.connected)).not.toBeInTheDocument();
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": connected } });
    fireEvent.focus(window);
    await within(card).findByText(zhCN.agentIntegration.connected);
    expect(toggle).toBeChecked();
    expect(within(card).queryByRole("alert")).not.toBeInTheDocument();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it("shows an actionable disabled DSH plugin issue without raw output or an account-expired claim", async () => {
    const disabled = { agent: "deepseek-harness", display_name: "DeepSeek Harness", state: "enabled", enabled: true,
      can_connect: true, can_disconnect: true, requirements: [{ id: "dsh_desktop", satisfied: true }],
      issue: { code: "mcp_enable_required" }, message: "authentication_required private raw output",
      connection: { mcp_configured: true, mcp_trusted: true, mcp_enabled: false, control_ready: false,
        presentation_status: "host-offline", runtime_state: "unavailable" } };
    mocks.statuses.mockResolvedValue({ ok: true, data: { "deepseek-harness": disabled } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("deepseek-harness");
    await within(card).findByText(zhCN.agentIntegration.dshErrors.mcp_enable_required);
    expect(within(card).getByRole("switch", { name: "DeepSeek Harness Web 使用 LazyMind MCP" })).toBeChecked();
    expect(card).not.toHaveTextContent("authentication_required");
    expect(card).not.toHaveTextContent(zhCN.agentIntegration.dshErrors.lazymind_auth_required);
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it.each(["poll", "poll rejection", "refresh", "refresh rejection"])("copies unknown status after an unsuccessful %s and recovers on recheck", async failure => {
    const labels = zhCN.agentIntegration.repairRequest;
    let copied = "";
    const descriptor = Object.getOwnPropertyDescriptor(document, "execCommand");
    Object.defineProperty(document, "execCommand", { configurable: true, value: vi.fn(() => {
      copied = document.getSelection()?.toString() || "";
      return true;
    }) });
    const installed = { ...readyCodexStatus, state: "enabled", enabled: true, diagnostic_id: "healthy-inspection",
      diagnostic_log: "~/logs/agent-setup.log",
      diagnostic_context: { action: "inspect", stage: "inspect", current_cli: "/installed/lazymind",
        environment: { LAZYMIND_HOME: "~/installed-home", LAZYMIND_CONNECTOR_CONFIG: "" } },
      connection: { mcp_configured: true, mcp_enabled: true, mcp_trusted: true,
        control_ready: true, lazymind_state: "connected", presentation_status: "ready", runtime_state: "connected" } };
    try {
      mocks.statuses.mockResolvedValue({ ok: true, data: { codex: installed } });
      render(<AgentIntegrationPage />);
      const card = expandAgent("codex");
      await waitFor(() => expect(within(card).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" })).toBeChecked());
      await waitFor(() => expect(mocks.executors).toHaveBeenCalled());
      await act(async () => {});
      if (failure.endsWith("rejection")) mocks.statuses.mockRejectedValue(new Error("bridge query failed"));
      else mocks.statuses.mockResolvedValue({ ok: false, reason: "failed" });
      if (failure.startsWith("refresh")) fireEvent.click(within(card).getByRole("button", { name: /重新检测/ }));
      else fireEvent.focus(window);
      await within(card).findByText(labels.inspectionUnavailable, {}, { timeout: 3000 });
      expect(within(card).getByRole("switch", { name: "Codex 桌面端使用 LazyMind" })).toBeChecked();
      const copyButton = within(card).getByRole("button", { name: retryI18n.t("agentIntegration.setupFeedback.copyRepairRequest", { agent: "Codex" }) });
      expect(copyButton).toBeVisible();
      fireEvent.click(copyButton);
      await waitFor(() => expect(copied).toContain(labels.inspectionUnavailable));
      for (const key of ["code", "control", "runtime", "diagnosticID"] as const) {
        expect(copied).toContain(`${labels[key]}: ${labels.unknown}`);
      }
      expect(copied).toContain("/installed/lazymind");
      expect(copied).toContain('"LAZYMIND_HOME": "~/installed-home"');
      expect(copied).not.toMatch(/healthy-inspection|host_unavailable|host-offline/);
      mocks.statuses.mockResolvedValue({ ok: true, data: { codex: { ...installed, diagnostic_id: "fresh-inspection" } } });
      await act(async () => {});
      await waitFor(() => {
        fireEvent.focus(window);
        expect(within(card).queryByText(labels.inspectionUnavailable)).not.toBeInTheDocument();
      });
      fireEvent.click(copyButton);
      await waitFor(() => expect(copied).toContain(`${labels.diagnosticID}: fresh-inspection`));
      expect(copied).toContain(`${labels.control}: true`);
      expect(mocks.action).not.toHaveBeenCalled();
    } finally {
      if (descriptor) Object.defineProperty(document, "execCommand", descriptor);
      else Reflect.deleteProperty(document, "execCommand");
    }
  });

  it("preserves a pending disconnect when the status query fails", async () => {
    const pending = { ...readyCodexStatus, state: "action_required", enabled: true, retry_action: "disconnect",
      action: { kind: "quit_agent" }, issue: { code: "quit_required" }, can_disconnect: true };
    mocks.statuses.mockResolvedValue({ ok: true, data: { codex: pending } });
    render(<AgentIntegrationPage />);
    const card = expandAgent("codex");
    await within(card).findByRole("button", { name: zhCN.agentIntegration.quitRequired.retryDisconnect });
    await waitFor(() => expect(mocks.executors).toHaveBeenCalled());
    await act(async () => {});
    mocks.statuses.mockResolvedValue({ ok: false, reason: "failed" });
    fireEvent.focus(window);
    await within(card).findByText(zhCN.agentIntegration.repairRequest.inspectionUnavailable);
    expect(within(card).getByRole("button", { name: zhCN.agentIntegration.quitRequired.retryDisconnect })).toBeEnabled();
    expect(mocks.action).not.toHaveBeenCalled();
  });

});
