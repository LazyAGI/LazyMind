import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import WorkflowRunPage from './index';
import type { WorkflowPanelControlAdapter } from '@/modules/chat/components/WorkflowPanel';

// Exercise the real run-page command/receipt/error path, without dispatching a
// live Agent. Panel controls themselves are covered by WorkflowPanel.layout.
const fixture = vi.hoisted(() => ({
  load: vi.fn(), control: vi.fn(), setSession: vi.fn(), reload: () => {},
  activity: vi.fn(), panel: vi.fn(),
  review: { id: 'review', step_id: 'analyze', execution_id: 'attempt', status: 'pending', version: 1, manifest_hash: 'test-hash' },
}));
vi.mock('@/modules/chat/components/TaskCenter', () => ({ default: (props: any) =>
  <div data-testid='external-tasks'>{props.workflowSteps?.map((step: any) =>
    <span key={step.id}>{step.step_id}: {step.status}</span>)}</div> }));
vi.mock('@/modules/identityAvatar', () => ({ IdentityAvatar: () => <span data-testid='user-avatar' /> }));
vi.mock('react-router-dom', () => ({ useParams: () => ({ sessionId: 'acceptance-test' }) }));
vi.mock('@/components/auth', () => ({ AgentAppsAuth: { getUserInfo: () => ({ userId: 'test-user' }) } }));
vi.mock('@/modules/chat/utils/request', () => ({ WorkflowSessionApi: () => ({ control: fixture.control }) }));
vi.mock('@/modules/chat/store/workflowPanel', () => ({ useWorkflowStore: (select: any) => select({
  setSession: fixture.setSession,
  workflowUIByWorkflow: { '["ppt-workflow","fixed-revision","zh-CN"]': { name: '汇报 PPT' } },
}) }));
vi.mock('./loadRun', () => ({
  loadWorkflowRunSnapshot: (...args: unknown[]) => fixture.load(...args),
  watchWorkflowRun: (_id: string, reload: () => void) => { fixture.reload = reload; return () => {}; },
}));
vi.mock('@/modules/chat/components/ImageUpload', () => ({ default: () => null, allowedImageTypes: [] }));
vi.mock('@/modules/chat/components/WorkflowPanel/external/useExecutionActivity', () => ({ useExecutionActivity: (...args: unknown[]) => { fixture.activity(...args); return {}; } }));
vi.mock('@/modules/chat/components/WorkflowPanel', () => ({ WorkflowPanel: (props: { controlAdapter: WorkflowPanelControlAdapter }) => {
  fixture.panel(props);
  return <button onClick={() => props.controlAdapter.execute({ kind: 'approve', stepId: 'analyze' })}>确认测试审核</button>;
},
}));
beforeEach(async () => {
  vi.clearAllMocks();
  await i18n.changeLanguage('zh-CN');
  fixture.load.mockResolvedValue({
    session: { session_id: 'acceptance-test', status: 'waiting', steps: [] },
    control: { protocol: 'workflow.control.v1', session_id: 'acceptance-test', state_version: 1,
      continuation: 'awaiting_user', reviews: [fixture.review], admission: {}, binding: {}, delivery: null,
      active_executions: 0, active_execution_ids: [], available_actions: ['confirm'] },
  });
  fixture.control.mockImplementation(async (_id, command) => ({ data: { data: { receipt: { command_id: command.command_id } } } }));
});
afterEach(cleanup);

it('shows results for the explicitly linked run without subscribing to execution trace', async () => {
  render(<WorkflowRunPage sessionId='external-run' resultsOnly title='Paper summary' />);
  await screen.findByRole('button', { name: '确认测试审核' });
  expect(fixture.load.mock.calls[0][0]).toBe('external-run');
  expect(fixture.activity).toHaveBeenLastCalledWith(undefined);
  expect(fixture.panel).toHaveBeenLastCalledWith(expect.objectContaining({ resultsOnly: true, embedded: true }));
  expect(screen.getByText('Paper summary').closest('.chat-user')).not.toBeNull();
  expect(screen.queryByRole('region', { name: '工作流面板' })).not.toBeInTheDocument();
  expect(screen.queryByRole('heading')).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: /刷\s*新/ })).not.toBeInTheDocument();
});

it('reports a successful WorkBuddy Stop with a manual interruption hint', async () => {
  const baseline = await fixture.load();
  baseline.session.status = 'active';
  baseline.control.continuation = 'continue';
  baseline.control.binding = { provider: 'workbuddy', bound: true };
  baseline.control.reviews = [];
  baseline.control.available_actions = ['stop'];
  fixture.load.mockResolvedValue(baseline);
  fixture.control.mockImplementation(async (_id, command) => {
    fixture.load.mockResolvedValue({
      session: { ...baseline.session, status: 'stopped' },
      control: { ...baseline.control, state_version: 2, continuation: 'stopped',
        delivery: { id: 'cancel', kind: 'cancel', status: 'failed' } },
    });
    return { data: { data: { receipt: { command_id: command.command_id } } } };
  });
  render(<WorkflowRunPage />);
  await screen.findByRole('button', { name: '确认测试审核' });
  const adapter: WorkflowPanelControlAdapter = fixture.panel.mock.lastCall?.[0].controlAdapter;
  await act(async () => { await adapter.execute({ kind: 'stop' }); });
  expect(fixture.control).toHaveBeenCalledWith('acceptance-test', expect.objectContaining({ kind: 'stop' }), expect.anything());
  expect(await screen.findByText('工作流已停止，当前回复可在 WorkBuddy 手动停止。')).toBeVisible();
});

it('shows and copies the complete original request as a native user bubble', async () => {
  const baseline = await fixture.load();
  const text = '根据附件生成四页 PPT，并覆盖论文方法、证据和局限。'.repeat(8);
  baseline.session.intent_context = JSON.stringify({ text: text + '\n\nConfirmed workflow parameters:\n{"slide_count":"4"}', clarification_values: { slide_count: '4' } });
  baseline.session.created_at = '2026-11-06T08:00:00Z';
  fixture.load.mockResolvedValue(baseline);
  const copy = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: copy } });
  render(<WorkflowRunPage resultsOnly title='截断的标题…' />);
  expect((await screen.findByText(text)).closest('.chat-user')).not.toBeNull();
  expect(screen.queryByText('截断的标题…')).not.toBeInTheDocument();
  expect(screen.getByTestId('user-avatar')).toBeVisible();
  expect(document.querySelector('time')).toHaveAttribute('datetime', baseline.session.created_at);
  fireEvent.click(screen.getByRole('button', { name: '复制' }));
  expect(copy).toHaveBeenCalledWith(text);
});

it.each(['stopped', 'awaiting_user'])('saves real Ask answers without auto-resuming (%s)', async continuation => {
  const baseline = await fixture.load();
  fixture.load.mockClear();
  baseline.control.continuation = continuation;
  baseline.control.binding = { bound: false };
  baseline.control.input_request = { artifact_id: 'input-1', revision: 2, slot: 'runtime.input_checkpoint', title: '确认演示文稿要求',
    questions: [{ id: 'slides', text: '需要几页？', type: 'text', required: true }] };
  fixture.load.mockImplementation(async () => structuredClone(baseline));
  fixture.control.mockImplementation(async (_id, command) => {
    baseline.control.input_request = null;
    baseline.control.state_version += 1;
    return { data: { data: { receipt: { command_id: command.command_id } } } };
  });
  render(<WorkflowRunPage resultsOnly />);
  await screen.findByText('需要几页？');
  expect(screen.getByRole('button', { name: /提\s*交/ })).toBeDisabled();
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '4 页' } });
  fireEvent.click(screen.getByRole('button', { name: /提\s*交/ }));
  await waitFor(() => expect(fixture.control).toHaveBeenCalledOnce());
  expect(fixture.control.mock.calls[0][1]).toMatchObject({ kind: 'answer_input', expected_state_version: 1,
    input_artifact_id: 'input-1', input_revision: 2, answer_text: expect.stringContaining('4 页') });
  expect(await screen.findByText(continuation === 'stopped'
    ? '答案已保存，工作流仍处于暂停状态。准备好后可继续。'
    : '答案已保存。请回到执行此工作流的外部 Agent 继续。')).toBeVisible();
  expect(screen.queryByText('需要几页？')).not.toBeInTheDocument();
});

it('keeps an uncommitted Ask answer editable after a control error', async () => {
  const baseline = await fixture.load();
  baseline.control.input_request = { artifact_id: 'input-1', revision: 2, slot: 'runtime.input_checkpoint',
    questions: [{ id: 'style', text: '请选择风格', type: 'single', choices: ['简洁', '详细'], required: true, choice_policy: 'fixed' }] };
  fixture.load.mockResolvedValue(baseline);
  fixture.control.mockRejectedValue({ response: { status: 409, data: { error: { code: 'STATE_VERSION_CONFLICT', message: 'State changed' } } } });
  render(<WorkflowRunPage resultsOnly />);
  fireEvent.click(await screen.findByRole('radio', { name: '简洁' }));
  fireEvent.click(screen.getByRole('button', { name: /提\s*交/ }));
  await screen.findByText('State changed');
  expect(screen.getByRole('radio', { name: '简洁' })).toBeChecked();
  expect(screen.getByRole('button', { name: /提\s*交/ })).toBeEnabled();
});

it('refreshes after the matching receipt without adding a routine confirmation banner', async () => {
  let acknowledge!: () => void;
  fixture.control.mockImplementation((_id, command) => new Promise(resolve => {
    acknowledge = () => resolve({ data: { data: { receipt: { command_id: command.command_id } } } });
  }));
  render(<WorkflowRunPage embedded />);
  fireEvent.click(await screen.findByRole('button', { name: '确认测试审核' }));
  await waitFor(() => expect(fixture.control).toHaveBeenCalledOnce());
  expect(fixture.control.mock.calls[0][1]).toMatchObject({ kind: 'confirm_and_continue', step_id: 'analyze', expected_state_version: 1, review_id: 'review', review_version: 1, manifest_hash: 'test-hash' });
  expect(fixture.load).toHaveBeenCalledTimes(2);
  act(() => acknowledge());
  await waitFor(() => expect(fixture.load).toHaveBeenCalledTimes(3));
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
});

it.each(['missing', 'changed'])('keeps the approval unsubmitted when the displayed review is %s', async scenario => {
  const baseline = await fixture.load();
  fixture.load.mockClear();
  const fresh = structuredClone(baseline);
  if (scenario === 'missing') baseline.control.reviews = [];
  else fresh.control.reviews[0] = { ...fixture.review, version: 2, manifest_hash: 'changed' };
  fixture.load.mockResolvedValueOnce(baseline).mockResolvedValue(fresh);
  render(<WorkflowRunPage embedded />);
  fireEvent.click(await screen.findByRole('button', { name: '确认测试审核' }));
  expect(await screen.findByText('内容已保存或发生变化。请检查更新后的内容，再确认当前步骤。')).toBeVisible();
  expect(fixture.control).not.toHaveBeenCalled();
});

it.each(['STATE_VERSION_CONFLICT', 'REVIEW_VERSION_CONFLICT'])(
  'shows %s without claiming approval succeeded', async code => {
    fixture.control.mockRejectedValue({ response: { status: 409, data: { error: { code, message: 'State changed; refresh required' } } } });
    render(<WorkflowRunPage embedded />);
    fireEvent.click(await screen.findByRole('button', { name: '确认测试审核' }));
    expect(await screen.findByText(code === 'REVIEW_VERSION_CONFLICT'
      ? '内容已保存或发生变化。请检查更新后的内容，再确认当前步骤。' : 'State changed; refresh required')).toBeVisible();
    expect(screen.queryByText('当前步骤已确认。')).not.toBeInTheDocument();
    await waitFor(() => expect(fixture.load.mock.calls.length).toBeGreaterThanOrEqual(3));
  },
);

it('does not accept a mismatched receipt as success', async () => {
  fixture.control.mockResolvedValue({ data: { data: { receipt: { command_id: 'another-command' } } } });
  render(<WorkflowRunPage embedded />);
  fireEvent.click(await screen.findByRole('button', { name: '确认测试审核' }));
  expect(await screen.findByText('Workflow command acknowledgement is unavailable')).toBeVisible();
  expect(screen.queryByText('当前步骤已确认。')).not.toBeInTheDocument();
});

it('clears a failed authentication/read warning after a successful resynchronization', async () => {
  fixture.load.mockRejectedValueOnce(new Error('401 Unauthorized'));
  render(<WorkflowRunPage embedded />);
  expect(await screen.findByText('401 Unauthorized')).toBeVisible();
  act(() => fixture.reload());
  expect(await screen.findByRole('button', { name: '确认测试审核' })).toBeVisible();
  expect(screen.queryByText('401 Unauthorized')).not.toBeInTheDocument();
});

it('keeps the task-center panel in its column and refreshes from the page header', async () => {
  render(<WorkflowRunPage />);
  await screen.findByRole('button', { name: '确认测试审核' });
  const header = screen.getByRole('heading', { name: '工作流面板' }).closest('header')!;
  expect(header).not.toBeNull();
  fireEvent.click(within(header).getByRole('button', { name: /刷\s*新/ }));
  await waitFor(() => expect(fixture.load).toHaveBeenCalledTimes(2));
  expect(fixture.control).not.toHaveBeenCalled();
  const props = () => fixture.panel.mock.lastCall![0];
  expect(props()).toMatchObject({ embedded: true, externalPresentation: { expanded: false, collapsed: false } });
  act(() => props().externalPresentation.onToggleExpand());
  expect(screen.getByRole('button', { name: '展开对话面板' })).toBeVisible();
  expect(props().externalPresentation.expanded).toBe(true);
  act(() => props().externalPresentation.onToggleExpand());
  expect(screen.getByRole('tab', { name: '对话' })).toBeVisible();
});

it('keeps refresh callbacks stable and prevents duplicate manual refresh while pending', async () => {
  render(<WorkflowRunPage />);
  await screen.findByRole('button', { name: '确认测试审核' });
  const original = fixture.panel.mock.lastCall![0].onRefresh;
  let finish!: (value: unknown) => void;
  const baseline = fixture.load.mock.results[0].value;
  fixture.load.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  const button = screen.getByRole('button', { name: /刷\s*新/ });
  fireEvent.click(button);
  expect(button).toBeDisabled();
  fireEvent.click(button);
  expect(fixture.load).toHaveBeenCalledTimes(2);
  await act(async () => { finish(await baseline); });
  expect(button).toBeEnabled();
  expect(fixture.panel.mock.lastCall![0].onRefresh).toBe(original);
});

it.each([true, false])('opens both shortcuts in the run workbench (resultsOnly=%s)', async resultsOnly => {
  const baseline = await fixture.load();
  baseline.session.steps = [{ id: 'step-1', step_id: 'generate_ppt', status: 'failed', attempt: 1 }];
  baseline.session.projection = { display: { status: 'running', reason: '', approval_step_id: '' } };
  fixture.load.mockResolvedValue(baseline);
  const { container, unmount } = render(<WorkflowRunPage resultsOnly={resultsOnly} title='Original request' />);
  await screen.findByRole('tab', { name: '对话' });
  expect(container.querySelector('.workflow-run__canvas .chat-user')).toBeNull();
  expect(container.querySelector('.workflow-run__rail .chat-user')).not.toBeNull();
  fireEvent.click(screen.getByRole('button', { name: '收起对话面板' }));
  const shortcuts = within(screen.getByRole('group', { name: '对话' }));
  expect(shortcuts.getAllByRole('button')[0]).toHaveAccessibleName('展开对话面板');
  expect(shortcuts.getByRole('img', { name: '执行中' })).toBeVisible();
  for (const [status, label] of [['failed', '执行失败'], ['completed', '已完成']]) {
    fixture.load.mockResolvedValue({ ...baseline, session: { ...baseline.session,
      projection: { display: { status, reason: '', approval_step_id: '' } } } });
    act(() => fixture.reload());
    expect(await shortcuts.findByRole('img', { name: label })).toBeVisible();
  }
  fireEvent.click(shortcuts.getByRole('button', { name: '展开子任务面板' }));
  expect(await screen.findByText('generate_ppt: failed')).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: '收起对话面板' }));
  const [chatShortcut, taskShortcut] = within(screen.getByRole('group', { name: '对话' })).getAllByRole('button');
  expect(chatShortcut).toHaveAccessibleName('展开对话面板');
  expect(taskShortcut).toHaveAccessibleName('展开子任务面板');
  expect(taskShortcut).toHaveFocus();
  fireEvent.click(taskShortcut);
  expect(screen.getByRole('tab', { name: '子任务' })).toHaveAttribute('aria-selected', 'true');
  fireEvent.click(screen.getByRole('tab', { name: '对话' }));
  expect(container.querySelector('.workflow-run__rail .chat-user')).toBeVisible();
  unmount();
  render(<WorkflowRunPage embedded />);
  await screen.findByRole('button', { name: '确认测试审核' });
  expect(screen.queryByRole('tab', { name: '子任务' })).not.toBeInTheDocument();
});

it('keeps an external conversation visible before the first snapshot, on failure, and after recovery', async () => {
  const baseline = await fixture.load();
  baseline.session.steps = [{ id: 'one', step_id: 'write', status: 'running' }];
  let fail!: (error: Error) => void;
  fixture.load.mockImplementationOnce(() => new Promise((_resolve, reject) => { fail = reject; }))
    .mockResolvedValue(baseline);
  render(<WorkflowRunPage resultsOnly title='Fallback request' conversationContent={<p>DSH second turn</p>} />);
  const originalTurn = screen.getByText('DSH second turn');
  expect(originalTurn).toBeVisible();
  expect(screen.getByRole('tab', { name: '子任务' })).toHaveAttribute('aria-disabled', 'true');
  await act(async () => fail(new Error('snapshot unavailable')));
  expect(await screen.findByText('snapshot unavailable')).toBeVisible();
  expect(originalTurn).toBeVisible();
  act(() => fixture.reload());
  await screen.findByRole('button', { name: '确认测试审核' });
  expect(screen.getByText('DSH second turn')).toBe(originalTurn);
  expect(screen.queryByText('Fallback request')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('tab', { name: '子任务' }));
  expect(await screen.findByText('write: running')).toBeVisible();
  fireEvent.click(screen.getByRole('tab', { name: '对话' }));
  expect(originalTurn).toBeVisible();
});
