import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { handleError } from '@/components/request';
import { setupAntdStaticCleanup } from '@/test/antdStatic';
import type { WorkflowSession } from '../../store/workflowPanel';
import { WorkflowApprovalSettings } from './WorkflowApprovalSettings';

const save = vi.hoisted(() => vi.fn());
const read = vi.hoisted(() => vi.fn());
vi.mock('../../utils/request', () => ({ WorkflowSessionApi: () => ({ setApprovalPreference: save, getSession: read }) }));
setupAntdStaticCleanup();
afterEach(cleanup);
beforeEach(async () => { save.mockReset().mockResolvedValue({}); read.mockReset().mockResolvedValue({ data: { data: { session: {} } } }); await i18n.changeLanguage('zh-CN'); });
const session = { session_id: 'run', state_version: 7, workflow_mode: 'auto', approval_mode: 'auto' } as WorkflowSession;

it('restores approvals for this run by default and refreshes authoritative state', async () => {
  const refresh = vi.fn(async () => {});
  render(<WorkflowApprovalSettings session={{ ...session, workflow_id: 'paper-writing' }} onRefresh={refresh} disabled={false} />);
  fireEvent.click(screen.getByRole('button', { name: '审批设置' }));
  await waitFor(() => expect(screen.getByRole('radio', { name: '按需审批' })).toBeEnabled());
  fireEvent.click(screen.getByRole('radio', { name: '按需审批' }));
  fireEvent.click(screen.getByRole('button', { name: /应\s*用/ }));
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(save).toHaveBeenCalledWith('run', { scope: 'session', remember: false, approval_required: true, expected_state_version: 7 }, { silentError: true });
});

it('saves future-workflow policy only when explicitly checked', async () => {
  render(<WorkflowApprovalSettings session={session} onRefresh={vi.fn(async () => {})} disabled={false} />);
  fireEvent.click(screen.getByRole('button', { name: '审批设置' }));
  await waitFor(() => expect(screen.getByRole('checkbox')).toBeEnabled());
  fireEvent.click(screen.getByRole('checkbox'));
  fireEvent.click(screen.getByRole('button', { name: /应\s*用/ }));
  await waitFor(() => expect(save).toHaveBeenCalledWith('run', { scope: 'workflow', remember: true, approval_required: false, expected_state_version: 7 }, { silentError: true }));
});

it.each([
  { initialMode: 'dynamic', remember: false, scope: 'session' },
  { initialMode: 'auto', remember: true, scope: 'workflow' },
] as const)('confirms automatic paper writing before applying $scope settings', async ({ initialMode, remember, scope }) => {
  const paper = { ...session, workflow_id: 'paper-writing', approval_mode: initialMode };
  render(<WorkflowApprovalSettings session={paper} onRefresh={vi.fn(async () => {})} disabled={false} />);
  fireEvent.click(screen.getByRole('button', { name: '审批设置' }));
  const automatic = await screen.findByRole('radio', { name: '自动执行' });
  await waitFor(() => expect(automatic).toBeEnabled());
  fireEvent.click(automatic);
  if (remember) fireEvent.click(screen.getByRole('checkbox', { name: '沿用设置' }));

  const apply = screen.getByRole('button', { name: /应\s*用/ });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  fireEvent.click(apply);
  const dialog = await screen.findByRole('dialog');
  expect(within(dialog).getByText('确认跳过论文写作审批？')).toBeInTheDocument();

  fireEvent.click(within(dialog).getByRole('button', { name: '取消' }));
  await waitFor(() => {
    fireEvent.transitionEnd(dialog);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });
  expect(save).not.toHaveBeenCalled();

  fireEvent.click(await screen.findByRole('button', { name: /应\s*用/ }));
  const reopened = await screen.findByRole('dialog');
  fireEvent.click(within(reopened).getByRole('button', { name: '确认' }));
  await waitFor(() => expect(save).toHaveBeenCalledWith('run', {
    scope, remember, approval_required: false, expected_state_version: 7,
  }, { silentError: true }));
  expect(save).toHaveBeenCalledOnce();
});

it('keeps the previous mode and settings open when saving fails', async () => {
  save.mockRejectedValue(new Error('save failed'));
  const refresh = vi.fn(async () => {});
  render(<WorkflowApprovalSettings session={session} onRefresh={refresh} disabled={false} />);
  fireEvent.click(screen.getByRole('button', { name: '审批设置' }));
  await waitFor(() => expect(screen.getByRole('radio', { name: '按需审批' })).toBeEnabled());
  fireEvent.click(screen.getByRole('radio', { name: '按需审批' }));
  fireEvent.click(screen.getByRole('button', { name: /应\s*用/ }));
  await waitFor(() => expect(screen.getByRole('button', { name: /应\s*用/ })).toBeEnabled());
  expect(screen.getByRole('button', { name: '审批设置' })).toHaveTextContent('自动执行');
  expect(refresh).not.toHaveBeenCalled();
});

it('shows saved preference on opening and clears it without changing this run mode', async () => {
  read.mockResolvedValue({ data: { data: { session: { saved_approval_mode: 'auto' } } } });
  render(<WorkflowApprovalSettings session={session} onRefresh={vi.fn(async () => {})} disabled={false} />);
  fireEvent.click(screen.getByRole('button', { name: '审批设置' }));
  await waitFor(() => expect(screen.getByRole('checkbox')).toBeEnabled());
  expect(screen.getByRole('checkbox')).toBeChecked();
  fireEvent.click(screen.getByRole('checkbox'));
  fireEvent.click(screen.getByRole('button', { name: /应\s*用/ }));
  await waitFor(() => expect(save).toHaveBeenCalledWith('run', {
    scope: 'session', remember: false, approval_required: false, expected_state_version: 7,
  }, { silentError: true }));
  expect(await screen.findByText('已切换为自动执行，仅本次运行生效。')).toBeInTheDocument();
});

it('reports a state conflict once, refreshes, and preserves the unsaved selection without retrying', async () => {
  save.mockImplementation((_id, _payload, config) => handleError({ config, response: { status: 409, data: { ok: false, error: { code: 'STATE_VERSION_CONFLICT' } } } } as never));
  const refresh = vi.fn(async () => {});
  render(<WorkflowApprovalSettings session={session} onRefresh={refresh} disabled={false} />);
  fireEvent.click(screen.getByRole('button', { name: '审批设置' }));
  await waitFor(() => expect(screen.getByRole('radio', { name: '按需审批' })).toBeEnabled());
  fireEvent.click(screen.getByRole('radio', { name: '按需审批' }));
  fireEvent.click(screen.getByRole('button', { name: /应\s*用/ }));
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(await screen.findAllByText('工作流状态已更新，请确认设置后重新应用。')).toHaveLength(1);
  expect(screen.getByRole('radio', { name: '按需审批' })).toBeChecked();
  expect(screen.getByRole('button', { name: /应\s*用/ })).toBeEnabled();
  expect(save).toHaveBeenCalledOnce();
  expect(save.mock.calls[0][2]).toEqual({ silentError: true });
});
