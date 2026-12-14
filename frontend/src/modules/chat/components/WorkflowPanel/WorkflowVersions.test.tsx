import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfigProvider } from 'antd';
import i18n from '@/i18n';
import { WorkflowAdaptiveReport, WorkflowVersionsToolbar } from './WorkflowVersions';
import type { WorkflowConversationVersions } from './workflowVersionTypes';

const state: WorkflowConversationVersions = {
  sessionId: 'session-1', enabled: false, currentVersionId: 'older',
  versions: [
    { id: 'newer', displayVersion: 'v0.5.2', summary: '增加生成前的版式检查。', outcome: 'passed', hasUnvalidatedEdits: false,
      changes: [{ stepId: 'check', stepLabel: '版式检查', description: '核对文字溢出。', kind: 'insert_step' }] },
    { id: 'older', displayVersion: 'v0.5.1', summary: '收紧每页提示词。', outcome: 'failed', hasUnvalidatedEdits: false,
      changes: [{ stepId: 'prompt', stepLabel: '每页提示词', description: '保留用户指定的要点。', kind: 'update_step' }] },
  ],
};
const props = () => ({ state, onRetry: vi.fn(), onEnabledChange: vi.fn(async () => {}), onSelect: vi.fn() });

beforeEach(async () => { await i18n.changeLanguage('zh-CN'); });
afterEach(cleanup);

describe('conversation workflow versions', () => {
  it('opens a generated initial version with dynamic optimization disabled', () => {
    const version = { ...state.versions[0], id: 'initial', displayVersion: 'v0.1', isBaseline: true, editable: true, changes: [] };
    const p = props();
    render(<WorkflowVersionsToolbar {...p} state={{ ...state, enabled: false, currentVersionId: version.id, versions: [version] }} />);
    expect(screen.getByRole('switch')).not.toBeChecked();
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    fireEvent.click(screen.getByRole('button', { name: /v0.1/ }));
    expect(p.onSelect).toHaveBeenCalledWith(version);
    expect(p.onEnabledChange).not.toHaveBeenCalled();
  });

  it('shows versions only while dynamic mode is enabled or adjustment history exists', () => {
    const baseline = { ...state.versions[0], id: 'baseline', isBaseline: true, changes: [] };
    const p = props();
    const view = render(<WorkflowVersionsToolbar {...p} state={{ ...state, versions: [] }} />);
    expect(screen.queryByRole('button', { name: '工作流版本' })).not.toBeInTheDocument();
    view.rerender(<WorkflowVersionsToolbar {...p} state={{ ...state, versions: [baseline] }} />);
    expect(screen.queryByRole('button', { name: '工作流版本' })).not.toBeInTheDocument();
    view.rerender(<WorkflowVersionsToolbar {...p} state={{ ...state, enabled: true, versions: [baseline] }} />);
    expect(screen.getByRole('button', { name: '工作流版本' })).toBeInTheDocument();
    view.rerender(<WorkflowVersionsToolbar {...p} state={{ ...state, enabled: false, versions: [state.versions[0]] }} />);
    expect(screen.getByRole('button', { name: '工作流版本' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    expect(screen.getByRole('button', { name: 'v0.5.2' })).toBeInTheDocument();
  });

  it('uses concise shared toolbar tooltips for dynamic mode and version history', async () => {
    const p = props();
    const toolbar = (enabled: boolean) => <ConfigProvider theme={{ token: { motion: false } }}>
      <WorkflowVersionsToolbar {...p} state={{ ...state, enabled }} />
    </ConfigProvider>;
    const view = render(toolbar(true));
    const toggle = screen.getByRole('switch').closest('label')!;
    fireEvent.mouseEnter(toggle);
    const dynamicTip = await screen.findByRole('tooltip');
    expect(dynamicTip).toHaveTextContent('自动调整流程，并保存优化记录。');
    expect(dynamicTip.closest('.ant-tooltip')).toHaveClass('workflow-panel-tooltip');
    expect(dynamicTip.closest('.ant-tooltip')?.querySelector('.ant-tooltip-arrow')).toBeNull();
    fireEvent.mouseLeave(toggle);
    const versions = screen.getByRole('button', { name: '工作流版本' });
    fireEvent.mouseEnter(versions);
    await waitFor(() => expect(screen.getByText('开启动态后，自动保存调整版本。')).toBeVisible());
    view.rerender(toolbar(false));
    await waitFor(() => expect(screen.getByText('动态已关闭，可查看历史版本。')).toBeVisible());
  });

  it('shows a colored manual-adjustment badge without claiming the new publication is running', async () => {
    const manual = { ...state.versions[0], id: 'manual', sourceVersionId: 'previous', displayVersion: 'v0.5.3', publishedVersion: 'v0.5.3', publishedRevisionNo: 6, selection: 'unverified' as const };
    render(<WorkflowVersionsToolbar {...props()} state={{ ...state, versions: [manual, ...state.versions] }} />);
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    expect(await screen.findByText('手动调整')).toHaveClass('workflow-versions__selection', 'workflow-versions__selection--manual');
    const item = screen.getByRole('button', { name: 'v0.5.3' });
    expect(within(item).getByText('已发布')).toBeInTheDocument();
    expect(within(item).getByText('v6')).toHaveClass('workflow-versions__revision');
    expect(item).not.toHaveTextContent('已发布 v0.5.3');
    expect(item).not.toHaveTextContent('当前运行版本');
  });
  it('highlights only the running version with a plain caption, without an adopted badge', async () => {
    // jsdom does not run the modal entrance animation.
    render(<ConfigProvider theme={{ token: { motion: false } }}>
      <WorkflowVersionsToolbar {...props()} state={{ ...state, versions: state.versions.map(v => ({ ...v, selection: 'adopted' })) }} />
    </ConfigProvider>);
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    await waitFor(() => expect(screen.getByText('当前运行版本')).toBeVisible());
    expect(screen.queryByText('已采用')).not.toBeInTheDocument();
    expect(screen.getByText('v0.5.1')).toHaveClass('workflow-versions__number--current');
    expect(screen.getByText('v0.5.2')).not.toHaveClass('workflow-versions__number--current');
    const current = screen.getByRole('button', { name: 'v0.5.1 当前运行版本' });
    expect(within(current).getByText('未发布')).toBeInTheDocument();
    expect(current.querySelector('[data-workflow-icon="circle-check"]')).toBeNull();
    expect(screen.getByText('当前运行版本')).toHaveClass('workflow-versions__current');
    expect(screen.queryByText('已自动保存')).not.toBeInTheDocument();
  });

  it('shows the pinned initial revision separately from published and unpublished states', async () => {
    const baseline = { ...state.versions[0], id: 'baseline', isBaseline: true, baselineRevisionNo: 3, displayVersion: 'v0.5', summary: '本次运行初始版本' };
    render(<WorkflowVersionsToolbar {...props()} state={{ ...state, versions: [...state.versions, baseline] }} />);
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    const row = await screen.findByRole('button', { name: 'v0.5' });
    expect(within(row).getByText('初始版本')).toBeInTheDocument();
    expect(within(row).getByText('v3')).toHaveClass('workflow-versions__revision');
    expect(row.querySelector('[data-workflow-icon="flag"]')).toHaveAttribute('fill', 'none');
    expect(within(row).queryByText('未发布')).not.toBeInTheDocument();
    const unpublished = screen.getByRole('button', { name: 'v0.5.2' });
    expect(within(unpublished).getByText('未发布')).toBeInTheDocument();
    expect(unpublished.querySelector('.workflow-versions__revision')).toBeNull();
  });

  it('keeps optimization diagnostics out of the toolbar layout and opens them in versions', async () => {
    const error = '自动优化未完成：workflow optimizer returned HTTP 503';
    // jsdom does not run the modal's CSS entrance animation.
    const { container } = render(<ConfigProvider theme={{ token: { motion: false } }}>
      <WorkflowVersionsToolbar {...props()} state={{ ...state, error }} />
    </ConfigProvider>);
    expect(container).not.toHaveTextContent(error);
    fireEvent.click(screen.getByRole('button', { name: '查看动态优化异常' }));
    await waitFor(() => expect(screen.getByText(error)).toBeVisible());
    expect(container).not.toHaveTextContent(error);
    expect(screen.getByRole('button', { name: /v0.5.1 当前运行版本/ })).toBeVisible();
  });

  it('uses server version names and current identity, rather than assuming the newest version is running', async () => {
    const p = props(); render(<WorkflowVersionsToolbar {...p} />);
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    const current = await screen.findByRole('button', { name: /v0.5.1 当前运行版本/ });
    expect(screen.getByRole('button', { name: /v0.5.2/ })).not.toHaveTextContent('当前运行版本');
    fireEvent.click(current);
    expect(p.onSelect).toHaveBeenCalledWith(state.versions[1]);
    expect(screen.getByRole('button', { name: '工作流版本' })).toHaveAttribute('aria-expanded', 'false');
  });

  it('keeps the authoritative switch unchanged until persistence and parent refresh complete', async () => {
    let resolve!: () => void;
    const p = { ...props(), onEnabledChange: vi.fn(() => new Promise<void>(done => { resolve = done; })) };
    const { rerender } = render(<WorkflowVersionsToolbar {...p} />);
    fireEvent.click(screen.getByRole('switch', { name: '动态' }));
    expect(p.onEnabledChange).toHaveBeenCalledWith(true);
    expect(screen.getByRole('switch')).toHaveAttribute('aria-checked', 'false');
    expect(screen.getByRole('switch')).toBeDisabled();
    await act(async () => { resolve(); });
    rerender(<WorkflowVersionsToolbar {...p} state={{ ...state, enabled: true }} />);
    expect(screen.getByRole('switch')).toHaveAttribute('aria-checked', 'true');
  });

  it('reports failed writes and allows retry without claiming that dynamic mode was enabled', async () => {
    const p = props(); p.onEnabledChange.mockRejectedValueOnce(new Error('network failure'));
    render(<WorkflowVersionsToolbar {...p} />);
    fireEvent.click(screen.getByRole('switch'));
    expect(await screen.findByRole('alert')).toHaveTextContent('设置保存失败');
    expect(screen.getByRole('switch')).toHaveAttribute('aria-checked', 'false');
    fireEvent.click(screen.getByRole('switch'));
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
    expect(p.onEnabledChange).toHaveBeenCalledTimes(2);
  });

  it('does not present stale versions as fresh data when loading fails', async () => {
    const p = props(); render(<WorkflowVersionsToolbar {...p} error='无法读取版本' />);
    fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
    expect(await screen.findByText('无法读取版本')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /v0.5.2/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(p.onRetry).toHaveBeenCalledOnce();
  });

  it('resets controls when changing sessions during an outstanding write', async () => {
    let reject!: (error: Error) => void;
    const p = { ...props(), onEnabledChange: vi.fn(() => new Promise<void>((_, fail) => { reject = fail; })) };
    const { rerender } = render(<WorkflowVersionsToolbar {...p} />);
    fireEvent.click(screen.getByRole('switch'));
    rerender(<WorkflowVersionsToolbar {...p} state={{ ...state, sessionId: 'session-2', enabled: true }} />);
    await act(async () => { reject(new Error('old session failed')); });
    expect(screen.getByRole('switch')).toHaveAttribute('aria-checked', 'true');
    expect(screen.getByRole('switch')).not.toBeDisabled();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });


});

const bestApi = vi.hoisted(() => ({ getAdaptiveBest: vi.fn() }));
vi.mock('@/modules/workflow/workflowAdaptiveApi', () => bestApi);

const runState = (): WorkflowConversationVersions => ({ ...state, run: {
  result: 'partial', executionStatus: 'completed', acceptance: 'needs_improvement', stopReason: 'no_improvement',
  evaluations: 3, evaluationLimit: 8, stepEvaluations: 1, stepEvaluationLimit: 2, reassessments: 1, reassessmentLimit: 2, finalEvaluations: 1, finalEvaluationLimit: 4, adjustments: 2, adjustmentLimit: 3, extraExecutions: 4, executionLimit: 12,
  addedNodes: 1, addedNodeLimit: 3, noImprovement: 2, noImprovementLimit: 2, reservedExecutions: 2,
  latest: { id: 'assessment', versionId: 'newer', revisionId: 'revision', phase: 'completed', verdict: 'needs_improvement',
    summary: '文字溢出问题仍未解决', met: 1, total: 2, complete: true, createdAt: '2026-11-25T10:00:00Z',
    checks: [{ id: 'layout', status: 'unmet', evidence: '第二页文字仍超出边界' }] },
  best: { id: 'best', versionId: 'older', revisionId: 'old-revision', phase: 'completed', verdict: 'needs_improvement',
    summary: '上一轮内容更完整', met: 1, total: 2, complete: true, createdAt: '2026-11-25T09:59:00Z', checks: [] },
} });

describe('adaptive execution report', () => {
  it('distinguishes partial completion and unmet acceptance, showing budget and stopping reason', () => {
    render(<WorkflowAdaptiveReport state={runState()} />);
    expect(screen.getByText('部分完成 · 已保留结果')).toBeInTheDocument();
    expect(screen.getByText('验收：未达标')).toBeInTheDocument();
    expect(screen.getByText(/步骤评估 1\/2 · 复评 1\/2 · 最终验收 1\/4 · 调整 2\/3/)).toBeInTheDocument();
    expect(screen.getByText(/已为获准调整预留 2 次执行/)).toBeInTheDocument();
    expect(screen.queryByText(/预算截止/)).not.toBeInTheDocument();
    expect(screen.getByText(/连续两轮未增加达标项/)).toBeInTheDocument();
    fireEvent.click(screen.getByText('验收说明'));
    expect(screen.getByText('未达标 · 第二页文字仍超出边界')).toBeInTheDocument();
    expect(screen.queryByText('已完成 · 验收通过')).not.toBeInTheDocument();
  });

  it('opens the immutable best snapshot with retry on read failure', async () => {
    bestApi.getAdaptiveBest.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ ...runState().run!.best,
      artifacts: [{ id: 'frozen', slotId: '需求分析', value: '历史最佳产物内容', stepId: 'a', attempt: 1 }] });
    render(<WorkflowAdaptiveReport state={runState()} />);
    fireEvent.click(screen.getByRole('button', { name: '查看最佳结果' }));
    expect(await screen.findByText('最佳结果读取失败，请重试。')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText('历史最佳产物内容')).toBeInTheDocument();
    expect(screen.getByText(/只读历史快照/)).toBeInTheDocument();
    expect(bestApi.getAdaptiveBest).toHaveBeenLastCalledWith('session-1', expect.any(AbortSignal));
  });

  it('cancels snapshot requests when changing conversations', async () => {
    let resolve!: (value: unknown) => void;
    bestApi.getAdaptiveBest.mockImplementationOnce(() => new Promise(done => { resolve = done; }));
    const { rerender } = render(<WorkflowAdaptiveReport state={runState()} />);
    fireEvent.click(screen.getByRole('button', { name: '查看最佳结果' }));
    const signal = bestApi.getAdaptiveBest.mock.calls[bestApi.getAdaptiveBest.mock.calls.length - 1][1] as AbortSignal;
    rerender(<WorkflowAdaptiveReport state={{ ...runState(), sessionId: 'another-session' }} />);
    expect(signal.aborted).toBe(true);
    await act(async () => { resolve({ ...runState().run!.best, summary: '不应泄漏的旧会话结果', artifacts: [] }); });
    expect(screen.queryByText('不应泄漏的旧会话结果')).not.toBeInTheDocument();
  });
});

it('distinguishes a saved rejected candidate from the currently adopted version', async () => {
  const p = props();
  const candidate = { ...state.versions[0], selection: 'rejected' as const,
    comparison: { selection: 'rejected', reason: '文字更短，但遗漏了用户要求的出处。' } };
  render(<WorkflowVersionsToolbar {...p} state={{ ...state, versions: [candidate, state.versions[1]] }} />);
  fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
  const row = await screen.findByRole('button', { name: /v0.5.2/ });
  expect(row).toHaveTextContent('未采用 · 已保留原结果');
  expect(row).not.toHaveTextContent('当前运行版本');
  fireEvent.click(row);
  expect(p.onSelect).toHaveBeenCalledWith(candidate);
  cleanup();

});
