import { message } from 'antd';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import ChatConfigPopover from './ChatConfigModal';
import { useWorkflowStore } from '../../store/workflowPanel';
import type { WorkflowSession } from '../../store/workflowPanel';
import { MemoryRouter } from 'react-router-dom';

const mocks = vi.hoisted(() => ({
  fetchUserUiPreferences: vi.fn(),
  getChatSettings: vi.fn(),
  listChatExecutors: vi.fn(),
  executorIntegrationPolicies: vi.fn(),
  patchConversationSettings: vi.fn(),
  onSave: vi.fn(),
  getSession: vi.fn(),
  applyApproval: vi.fn(),
  refresh: vi.fn(),
}));

vi.mock('@/runtime/desktopBridge', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/runtime/desktopBridge')>(),
  executorIntegrationPolicies: mocks.executorIntegrationPolicies,
}));

vi.mock('../../utils/workflowApprovalSettings', async () => ({
  ...await vi.importActual<typeof import('../../utils/workflowApprovalSettings')>('../../utils/workflowApprovalSettings'),
  applyWorkflowApprovalSettings: mocks.applyApproval,
}));

vi.mock('antd', async () => {
  const actual = await vi.importActual<typeof import('antd')>('antd');
  return {
    ...actual,
    message: { error: vi.fn(), success: vi.fn() },
  };
});

vi.mock('react-i18next', async () => ({
  ...await vi.importActual<typeof import('react-i18next')>('react-i18next'),
  useTranslation: () => ({
    t: (key: string, values?: { name?: string }) => ({
      'chat.executorGuide.title': '对话执行者配置指南',
      'chat.executorGuide.helpFor': `查看 ${values?.name} 的配置指南`,
      'chat.executorGuide.openSettings': `打开 ${values?.name} 集成设置`,
      'chat.executorGuide.connectTitle': '连接 LazyMind 插件',
      'chat.executorUnavailableReason.login_required': '未登录',
      'chat.executorUnavailableReason.not_installed': '未安装',
      'chat.executorUnavailableReason.not_activated': '未激活',
      'chat.executorUnavailableReason.inbound_only': '仅支持 MCP',
      'chat.executorGuide.inboundDescription': `${values?.name} 仅支持通过 MCP 调用 LazyMind`,

      'chat.conversationConfig': '对话配置',
      'chat.conversationConfigExecutor': '对话执行者',
      'chat.conversationConfigExecutorTooltip': '执行者说明',
      'chat.conversationConfigExecutorLazyMindDesc': '使用 LazyMind 内置 ChatAgent。',
      'chat.conversationConfigExecutorUnavailable': '执行者不可用',
      'chat.conversationConfigWorkflowExecution': '工作流执行方式',
      'chat.conversationConfigWorkflowExecutionTooltip': '工作流说明',
      'chat.conversationConfigWorkflowAutoDesc': 'AI 可直接使用工作流连续完成任务。',
      'chat.conversationConfigWorkflowApprovalDesc': '仅在敏感或关键操作前请你确认。',
      'chat.conversationConfigWorkflowDisabledDesc': 'AI 不会使用工作流。',
      'chat.conversationConfigWorkflowAuto': '自动执行',
      'chat.conversationConfigWorkflowApproval': '按需审批',
      'chat.conversationConfigWorkflowDisabled': '禁用',
      'chat.conversationConfigEnableSubagent': '允许子任务',
      'chat.conversationConfigEnableSubagentTooltip': '子任务说明',
      'chat.conversationConfigFeatureControlsLoading': '正在读取任务中心状态…',
      'chat.conversationConfigFeatureControlsUnavailable': '任务中心状态不可用',
      'chat.conversationConfigTaskCenterDisabled': '任务中心已关闭，子任务暂不可用。',
      'chat.conversationConfigWorkflowMasterDisabled': '工作流总开关已关闭。',
    }[key] ?? key),
  }),
}));

vi.mock('../../utils/request', () => ({
  WorkflowSessionApi: () => ({ getSession: mocks.getSession }),
  ChatServiceApi: () => ({
    conversationServiceGetConversationDetail: vi.fn(),
  }),
  ConversationSettingsApi: () => ({
    getChatSettings: mocks.getChatSettings,
    listChatExecutors: mocks.listChatExecutors,
    patchConversationSettings: mocks.patchConversationSettings,
  }),
  parseConversationRuntimeSettings: vi.fn(),
}));

vi.mock('@/modules/user/uiPreferencesApi', () => ({
  USER_UI_PREFERENCES_CHANGED_EVENT: 'lazymind:user-ui-preferences-changed',
  fetchUserUiPreferences: mocks.fetchUserUiPreferences,
}));

describe('ChatConfigPopover feature control independence', () => {
  beforeEach(() => {
    vi.mocked(message.error).mockClear();
    mocks.fetchUserUiPreferences.mockReset();
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: false,
      workflows_enabled: false,
    });
    mocks.getChatSettings.mockReset();
    mocks.getChatSettings.mockResolvedValue({ data: { data: {} } });
    mocks.listChatExecutors.mockReset();
    mocks.executorIntegrationPolicies.mockReset().mockResolvedValue({ ok: true, data: {} });
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [] } } });
    mocks.patchConversationSettings.mockReset();
    mocks.onSave.mockReset();
    mocks.getSession.mockReset().mockResolvedValue({ data: { data: { session: { saved_approval_mode: 'dynamic' } } } });
    mocks.applyApproval.mockReset().mockResolvedValue(undefined);
    mocks.refresh.mockReset().mockResolvedValue(undefined);
    useWorkflowStore.setState({ sessionByConversation: {}, loadActiveSession: mocks.refresh });
  });

  it.each([['codex', 'Codex'], ['deepseek-harness', 'DeepSeek Harness']])(
    'disables %s when local execution is off even if its host is available', async (id, name) => {
      const host = { id, display_name: name, kind: 'external', installed: true, host_online: true, available: true };
      mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [host] } } });
      mocks.executorIntegrationPolicies.mockResolvedValue({ ok: true, data: { [id]: { provider: id, enabled: false } } });
      render(<MemoryRouter><ChatConfigPopover conversationId="test-chat" initialSettings={{ chat_executor: 'lazymind' }} onSave={mocks.onSave} /></MemoryRouter>);
      fireEvent.click(screen.getByRole('button', { name: '对话配置' }));
      await waitFor(() => expect(screen.getByRole('radio', { name })).toHaveAccessibleDescription('未激活'));
      const disabled = screen.getByRole('radio', { name });
      expect(disabled).toBeDisabled();
      fireEvent.click(disabled);
      expect(screen.getByRole('radio', { name: 'LazyMind' })).toBeChecked();
      expect(mocks.patchConversationSettings).not.toHaveBeenCalled();

      mocks.executorIntegrationPolicies.mockResolvedValue({ ok: true, data: { [id]: { provider: id, enabled: true } } });
      act(() => { window.dispatchEvent(new Event('focus')); });
      await waitFor(() => expect(screen.getByRole('radio', { name })).toBeEnabled());
    },
  );

  it('shows the reason for each disabled executor and opens its specific guide without switching the chat', async () => {
    const core = (id: string, unavailable_reason_code: string) => ({
      id, display_name: id, kind: 'external', installed: true, host_online: true, available: false, unavailable_reason_code,
    });
    const statuses = [core('codex', 'not_activated'), core('cursor', 'not_installed'), core('workbuddy', 'login_required')];
    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: statuses } } });
    render(<MemoryRouter><ChatConfigPopover conversationId="test-chat" initialSettings={{ chat_executor: 'lazymind' }} onSave={mocks.onSave} /></MemoryRouter>);
    fireEvent.click(screen.getByRole('button', { name: '对话配置' }));
    const group = await screen.findByRole('radiogroup', { name: '对话执行者' });
    expect(within(group).getAllByRole('radio')).toHaveLength(5);
    expect(within(group).queryByRole('radio', { name: /Raccoon|TRAE Work/ })).toBeNull();
    for (const [name, reason] of [['Codex', '未激活'], ['Cursor', '未安装'], ['WorkBuddy', '未登录']]) {
      const radio = within(group).getByRole('radio', { name });
      await waitFor(() => expect(radio).toHaveAccessibleDescription(reason));
      expect(radio).toBeDisabled();
    }

    fireEvent.click(within(group).getByRole('button', { name: '查看 Cursor 的配置指南' }));
    const guide = await screen.findByRole('dialog');
    expect(within(guide).getByText('对话执行者配置指南')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '对话配置' })).toHaveAttribute('aria-expanded', 'false');
    expect(within(guide).getAllByRole('listitem')).toHaveLength(3);
    const link = within(guide).getByRole('link', { name: '打开 Cursor 集成设置' });
    expect(link).toHaveAttribute('href', '/settings?section=assistants&agent=cursor');
    expect(link).toHaveAttribute('target', '_blank');
    fireEvent.click(within(guide).getByRole('button', { name: /close/i }));
    expect(mocks.patchConversationSettings).not.toHaveBeenCalled();

    mocks.listChatExecutors.mockResolvedValue({ data: { data: { executors: [{ ...statuses[1], available: true }] } } });
    act(() => { window.dispatchEvent(new Event('focus')); });
    const reopenedGroup = await screen.findByRole('radiogroup', { name: '对话执行者' });
    const installed = within(reopenedGroup).getByRole('group', { name: 'chat.executorInstalled' });
    const cursor = await within(installed).findByRole('radio', { name: 'Cursor' });
    expect(cursor).toBeEnabled();
    expect(within(reopenedGroup).getAllByRole('radio').slice(0, 2).map(option => option.textContent)).toEqual(['LazyMind', 'Cursor']);
    fireEvent.click(cursor);
    await waitFor(() => expect(mocks.patchConversationSettings).toHaveBeenCalledWith('test-chat', { chat_executor: 'cursor' }));
  });

  it('opens the DSH plugin guide from the header question mark', async () => {
    render(<MemoryRouter><ChatConfigPopover initialSettings={{ chat_executor: 'deepseek-harness' }} /></MemoryRouter>);
    fireEvent.click(screen.getByRole('button', { name: '对话配置' }));
    fireEvent.click(await screen.findByRole('button', { name: '对话执行者配置指南' }));
    const guide = await screen.findByRole('dialog');
    expect(within(guide).getByText(/连接 LazyMind 插件/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '对话配置' })).toHaveAttribute('aria-expanded', 'false');
    expect(within(guide).getByAltText('agentIntegration.dshInstallGuide.imageAlt')).toHaveAttribute('src', '/installation-guides/deepseek-harness/enable.png');
    expect(within(guide).getByRole('link')).toHaveAttribute('href', '/settings?section=assistants&agent=deepseek-harness');
    fireEvent.click(within(guide).getByRole('button', { name: /close/i }));
    expect(screen.getByRole('button', { name: '对话配置' })).toHaveAttribute('aria-expanded', 'true');

    expect(screen.queryByRole('button', { name: /查看 (Raccoon|TRAE Work) 的配置指南/ })).toBeNull();
  });

  it('stays closed after being disabled while open', async () => {
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: true,
      workflows_enabled: true,
    });

    const { rerender } = render(
      <ChatConfigPopover
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: '对话配置' }));
    expect(
      await screen.findByRole('radiogroup', { name: '对话执行者' }),
    ).toBeInTheDocument();

    rerender(
      <ChatConfigPopover
        disabled
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: '对话配置' })).toBeDisabled();
      expect(
        screen.getByRole('tooltip').closest('.ant-popover'),
      ).toHaveStyle({ pointerEvents: 'none' });
    });

    rerender(
      <ChatConfigPopover
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
      />,
    );

    expect(screen.getByRole('button', { name: '对话配置' })).toBeEnabled();
    expect(
      screen.getByRole('tooltip').closest('.ant-popover'),
    ).toHaveStyle({ pointerEvents: 'none' });
  });

  it('disables only subtasks when the task center is off and workflows are on', async () => {
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: false,
      workflows_enabled: true,
    });

    render(
      <ChatConfigPopover
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
        onSave={mocks.onSave}
      />,
    );

    fireEvent.click(screen.getByText('对话配置'));

    const taskControlsNotice = await screen.findByText('任务中心已关闭，子任务暂不可用。');
    const subagentSwitch = screen.getByRole('switch', { name: '允许子任务' });
    expect(subagentSwitch).toBeDisabled();
    expect(subagentSwitch).not.toBeChecked();
    expect(subagentSwitch).toHaveAttribute('aria-describedby', taskControlsNotice.id);

    const workflowControl = screen.getByLabelText('工作流执行方式');
    expect(workflowControl).not.toHaveAttribute('aria-describedby');
    expect(
      within(workflowControl).getAllByRole('radio').every(
        (radio) => !radio.hasAttribute('disabled'),
      ),
    ).toBe(true);
    expect(within(workflowControl).getByRole('radio', { name: '自动执行' })).toBeChecked();
    expect(screen.queryByText('工作流总开关已关闭。')).not.toBeInTheDocument();
    expect(mocks.onSave).not.toHaveBeenCalled();
    expect(mocks.patchConversationSettings).not.toHaveBeenCalled();
  });

  it('disables only workflows when the workflow master is off and the task center is on', async () => {
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: true,
      workflows_enabled: false,
    });

    render(
      <ChatConfigPopover
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
        onSave={mocks.onSave}
      />,
    );

    fireEvent.click(screen.getByText('对话配置'));

    const workflowControlsNotice = await screen.findByText('工作流总开关已关闭。');
    const subagentSwitch = screen.getByRole('switch', { name: '允许子任务' });
    expect(subagentSwitch).toBeEnabled();
    expect(subagentSwitch).toBeChecked();
    expect(subagentSwitch).not.toHaveAttribute('aria-describedby');

    const workflowControl = screen.getByLabelText('工作流执行方式');
    expect(workflowControl).toHaveAttribute('aria-describedby', workflowControlsNotice.id);
    expect(
      within(workflowControl).getAllByRole('radio').every(
        (radio) => radio.hasAttribute('disabled'),
      ),
    ).toBe(true);
    expect(within(workflowControl).getByRole('radio', { name: '禁用' })).toBeChecked();
    expect(screen.queryByText('任务中心已关闭，子任务暂不可用。')).not.toBeInTheDocument();
    expect(mocks.onSave).not.toHaveBeenCalled();
    expect(mocks.patchConversationSettings).not.toHaveBeenCalled();
  });

  it('updates master availability without overwriting saved chat choices', async () => {
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: true,
      workflows_enabled: true,
    });

    render(
      <ChatConfigPopover
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
        onSave={mocks.onSave}
      />,
    );

    fireEvent.click(screen.getByText('对话配置'));

    const subagentSwitch = screen.getByRole('switch', { name: '允许子任务' });
    const workflowControl = screen.getByLabelText('工作流执行方式');
    const autoMode = within(workflowControl).getByRole('radio', { name: '自动执行' });
    const disabledMode = within(workflowControl).getByRole('radio', { name: '禁用' });

    await waitFor(() => expect(subagentSwitch).toBeEnabled());
    expect(subagentSwitch).toBeChecked();
    expect(autoMode).toBeChecked();

    act(() => {
      window.dispatchEvent(new CustomEvent('lazymind:user-ui-preferences-changed', {
        detail: { task_center_enabled: false, workflows_enabled: false },
      }));
    });

    await waitFor(() => expect(subagentSwitch).toBeDisabled());
    expect(subagentSwitch).not.toBeChecked();
    expect(disabledMode).toBeChecked();

    act(() => {
      window.dispatchEvent(new CustomEvent('lazymind:user-ui-preferences-changed', {
        detail: { task_center_enabled: true, workflows_enabled: false },
      }));
    });

    await waitFor(() => expect(subagentSwitch).toBeEnabled());
    expect(subagentSwitch).toBeChecked();
    expect(disabledMode).toBeChecked();

    act(() => {
      window.dispatchEvent(new CustomEvent('lazymind:user-ui-preferences-changed', {
        detail: { task_center_enabled: true, workflows_enabled: true },
      }));
    });

    await waitFor(() => {
      expect(
        within(workflowControl).getAllByRole('radio').every((radio) => !radio.hasAttribute('disabled')),
      ).toBe(true);
    });
    expect(subagentSwitch).toBeChecked();
    expect(autoMode).toBeChecked();
    expect(mocks.onSave).not.toHaveBeenCalled();
    expect(mocks.patchConversationSettings).not.toHaveBeenCalled();
  });

  it('keeps subtask and workflow choices independent', async () => {
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: true,
      workflows_enabled: true,
    });
    mocks.patchConversationSettings.mockResolvedValue(undefined);

    render(
      <ChatConfigPopover
        conversationId="conversation-1"
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
        onSave={mocks.onSave}
      />,
    );

    fireEvent.click(screen.getByText('对话配置'));

    const subagentSwitch = screen.getByRole('switch', { name: '允许子任务' });
    const workflowControl = screen.getByLabelText('工作流执行方式');
    const autoMode = within(workflowControl).getByRole('radio', { name: '自动执行' });
    const disabledMode = within(workflowControl).getByRole('radio', { name: '禁用' });

    await waitFor(() => expect(subagentSwitch).toBeEnabled());
    fireEvent.click(subagentSwitch);

    await waitFor(() => {
      expect(mocks.patchConversationSettings).toHaveBeenNthCalledWith(1, 'conversation-1', {
        enable_workflow: true,
        workflow_mode: 'auto',
        enable_subagent: false,
      });
    });
    expect(subagentSwitch).not.toBeChecked();
    expect(autoMode).toBeChecked();
    expect(
      within(workflowControl).getAllByRole('radio').every(
        (radio) => !radio.hasAttribute('disabled'),
      ),
    ).toBe(true);

    fireEvent.click(disabledMode);

    await waitFor(() => {
      expect(mocks.patchConversationSettings).toHaveBeenNthCalledWith(2, 'conversation-1', {
        enable_workflow: false,
        workflow_mode: 'auto',
        enable_subagent: false,
      });
    });
    expect(subagentSwitch).not.toBeChecked();
    expect(disabledMode).toBeChecked();

    fireEvent.click(subagentSwitch);

    await waitFor(() => {
      expect(mocks.patchConversationSettings).toHaveBeenNthCalledWith(3, 'conversation-1', {
        enable_workflow: false,
        workflow_mode: 'auto',
        enable_subagent: true,
      });
    });
    expect(subagentSwitch).toBeChecked();
    expect(disabledMode).toBeChecked();
  });

  it.each([false, true])('updates active settings without changing defaults; conflict=%s', async conflict => {
    if (conflict) mocks.applyApproval.mockRejectedValue({ response: { status: 409, data: { error: { code: 'STATE_VERSION_CONFLICT' } } } });
    mocks.fetchUserUiPreferences.mockResolvedValue({
      task_center_enabled: true,
      workflows_enabled: true,
    });

    const active = { session_id: 'run', workflow_mode: 'dynamic', approval_mode: 'dynamic', state_version: 3 } as WorkflowSession;
    useWorkflowStore.setState({ sessionByConversation: { 'conversation-1': active } });
    render(
      <ChatConfigPopover
        conversationId="conversation-1"
        hasWorkflowSession
        lockedWorkflowMode="dynamic"
        initialSettings={{
          enable_workflow: true,
          workflow_mode: 'auto',
          enable_subagent: true,
        }}
      />,
    );

    fireEvent.click(screen.getByText('对话配置'));
    const workflowControl = await screen.findByLabelText('工作流执行方式');
    await waitFor(() => {
      expect(within(workflowControl).getByRole('radio', { name: '按需审批' })).toBeChecked();
      expect(within(workflowControl).getByRole('radio', { name: '自动执行' })).toBeEnabled();
      expect(within(workflowControl).getByRole('radio', { name: '禁用' })).toBeDisabled();
    });
    fireEvent.click(within(workflowControl).getByRole('radio', { name: '自动执行' }));
    await waitFor(() => expect(mocks.applyApproval).toHaveBeenCalledWith(active, 'auto', true, undefined));
    if (conflict) {
      await waitFor(() => expect(message.error).toHaveBeenCalledOnce());
      expect(mocks.refresh).toHaveBeenCalledWith('conversation-1', { silentError: true });
      expect(within(workflowControl).getByRole('radio', { name: '按需审批' })).toBeChecked();
      expect(mocks.applyApproval).toHaveBeenCalledOnce();
    } else {
      expect(mocks.refresh).toHaveBeenCalledWith('conversation-1');
    }
    expect(mocks.patchConversationSettings).not.toHaveBeenCalled();
  });
});
