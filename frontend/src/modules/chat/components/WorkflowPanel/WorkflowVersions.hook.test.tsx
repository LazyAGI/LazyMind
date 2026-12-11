import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useWorkflowVersions } from './useWorkflowVersions';
import type { WorkflowConversationVersions } from './workflowVersionTypes';

const api = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn() }));
vi.mock('@/modules/workflow/workflowAdaptiveApi', () => ({ getAdaptiveVersions: api.get, setAdaptiveEnabled: api.set }));
vi.mock('@/components/StateGraphModal', () => ({ WORKFLOW_GRAPH_REFRESH_EVENT: 'workflow:graph:refresh' }));
vi.mock('@/components/request', () => ({ getLocalizedErrorMessage: (error: Error) => error.message }));
const state: WorkflowConversationVersions = { sessionId: 'a', enabled: false, currentVersionId: null, versions: [] };
beforeEach(() => { api.get.mockReset().mockResolvedValue(state); api.set.mockReset(); });
afterEach(cleanup);

it('does not let a stale read undo an acknowledged toggle', async () => {
  const { result } = renderHook(() => useWorkflowVersions('a', 1));
  await waitFor(() => expect(result.current.state).toEqual(state));
  let finish!: (value: WorkflowConversationVersions) => void;
  api.get.mockImplementationOnce(() => new Promise<WorkflowConversationVersions>(resolve => { finish = resolve; }));
  let refresh!: Promise<void>;
  act(() => { refresh = result.current.refresh(); });
  api.set.mockResolvedValue({ ...state, enabled: true });
  await act(async () => { await result.current.setEnabled(true); });
  await act(async () => { finish(state); await refresh; });
  expect(result.current.state?.enabled).toBe(true);
});

it('drops late version data from the previous conversation', async () => {
  let finish!: (value: WorkflowConversationVersions) => void;
  api.get.mockImplementationOnce(() => new Promise<WorkflowConversationVersions>(resolve => { finish = resolve; }));
  const { result, rerender } = renderHook(({ session }) => useWorkflowVersions(session), { initialProps: { session: 'a' } });
  api.get.mockResolvedValue({ ...state, sessionId: 'b', enabled: true });
  rerender({ session: 'b' });
  await waitFor(() => expect(result.current.state?.sessionId).toBe('b'));
  await act(async () => { finish(state); });
  expect(result.current.state?.sessionId).toBe('b');
});

it('preserves the disabled state when persistence fails', async () => {
  const { result } = renderHook(() => useWorkflowVersions('a'));
  await waitFor(() => expect(result.current.state).toEqual(state));
  api.set.mockRejectedValue(new Error('write failed'));
  await expect(result.current.setEnabled(true)).rejects.toThrow('write failed');
  expect(result.current.state?.enabled).toBe(false);
});
