import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { WorkflowAdaptiveReport, WorkflowVersionDetails, WorkflowVersionsToolbar } from './WorkflowVersions';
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

  it('shows concise changes and routes editor navigation to the exact selected version', () => {
    const back = vi.fn(), open = vi.fn();
    render(<WorkflowVersionDetails version={state.versions[0]} onReturnToArtifacts={back} onOpenEditor={open} />);
    expect(screen.getByRole('heading', { name: 'v0.5.2' })).toBeInTheDocument();
    expect(screen.getByText('版式检查')).toBeInTheDocument();
    expect(screen.getByText('核对文字溢出。', { exact: false })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '在独立窗口编辑此版本' }));
    expect(open).toHaveBeenCalledWith('newer');
    fireEvent.click(screen.getByRole('button', { name: '返回产物' }));
    expect(back).toHaveBeenCalledOnce();
  });

  it('does not reuse a previous passed verdict after manual edits', () => {
    const { rerender } = render(<WorkflowVersionDetails version={{ ...state.versions[0], hasUnvalidatedEdits: true }}
      onReturnToArtifacts={vi.fn()} onOpenEditor={vi.fn()} />);
    expect(screen.getByText('修改已保存，当前配置待重新验证。')).toBeInTheDocument();
    expect(screen.queryByText('已重新执行受影响步骤，验收通过。')).not.toBeInTheDocument();
    rerender(<WorkflowVersionDetails version={state.versions[1]} onReturnToArtifacts={vi.fn()} onOpenEditor={vi.fn()} />);
    expect(screen.getByText('本轮验收未通过，调整与执行记录已保存。')).toBeInTheDocument();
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
