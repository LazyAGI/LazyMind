import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { WorkflowVersionDetails, WorkflowVersionsToolbar } from './WorkflowVersions';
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
    fireEvent.click(screen.getByRole('switch', { name: '动态工作流' }));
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
