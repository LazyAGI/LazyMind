import { workflowTabStatus } from '../components/WorkflowPanel/workflowStepStatus';
import { buildOrdinaryTaskTimeline } from '../components/TaskCenter/taskTimeline';
import { workflowTaskDisplayStatus } from '../utils/workflowTaskStatus';
import type { WorkflowRuntimeProjection } from './workflowPanel';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ordinary } from '../components/TaskCenter/ordinaryTestFixtures';
import { applyOrdinaryWorkflowSnapshot, workflowSnapshotSteps, useWorkflowStore, type WorkflowSession, type OrdinaryWorkflowSnapshot } from './workflowPanel';
import { emptyWorkflowProjection, reduceWorkflowEvent } from './workflowProjection';

const api = vi.hoisted(() => ({ getProjection: vi.fn() }));
vi.mock('@/modules/chat/utils/request', () => ({
  WorkflowSessionApi: () => api,
  WorkflowInfoApi: vi.fn(),
  TempUploadServiceApi: vi.fn(),
}));

function session(): WorkflowSession {
  return { session_id: 'session', conversation_id: 'conversation', workflow_id: 'writer', workflow_mode: 'auto',
    status: 'active', current_step_id: 'write', created_at: '', updated_at: '', state_version: 1,
    steps: [1, 2].map(attempt => ({ id: `attempt-${attempt}`, session_id: 'session', step_id: 'write',
      task_id: '', attempt, status: attempt === 1 ? 'failed' : 'running', created_at: '', updated_at: '' })) };
}

function snapshot(revision: number, attempt = 'attempt-2'): OrdinaryWorkflowSnapshot {
  return { schema_version: 1, session_id: 'session', revision, runs: [{ run_id: 'session', revision, final_output_refs: [] }],
    tasks: [ordinary('hosted', { display_key: `workflow:session:write:${attempt}`, task_id: null, session_id: 'session',
      workflow_step_id: 'write', attempt_id: attempt, execution_id: attempt, revision })] };
}

describe('ordinary workflow recovery', () => {
  beforeEach(() => {
    api.getProjection.mockReset();
    useWorkflowStore.setState({ sessionByConversation: {}, projectionBySession: {} });
  });

  it('binds hosted public details to the current attempt and never the failed attempt', () => {
    const restored = applyOrdinaryWorkflowSnapshot(session(), snapshot(4));
    expect(restored.steps?.[0].ordinary).toBeUndefined();
    expect(restored.steps?.[1].ordinary?.attempt_id).toBe('attempt-2');
    expect(applyOrdinaryWorkflowSnapshot(restored, snapshot(3))).toBe(restored);
    expect(applyOrdinaryWorkflowSnapshot(restored, { ...snapshot(5), session_id: 'different' })).toBe(restored);
  });

  it('does not attach the previous hosted attempt snapshot to a newly admitted retry', () => {
    const restored = applyOrdinaryWorkflowSnapshot(session(), snapshot(4, 'attempt-1'));
    expect(restored.steps?.[0].ordinary?.attempt_id).toBe('attempt-1');
    expect(restored.steps?.[1].ordinary).toBeUndefined();
  });

  it('attaches a pending logical step only while it has no effective attempt', () => {
    const pending = snapshot(4);
    pending.tasks[0] = { ...pending.tasks[0], display_key: 'workflow:session:write:pending',
      attempt_id: null, execution_id: '', status: 'pending' };
    const stale = { ...session(), steps: session().steps!.map(step => ({ ...step, validity: 'stale' as const })) };
    expect(applyOrdinaryWorkflowSnapshot(stale, pending).steps?.[1].ordinary?.status).toBe('pending');
    expect(applyOrdinaryWorkflowSnapshot(session(), pending).steps?.[1].ordinary).toBeUndefined();
  });

  it('updates legacy run outputs by revision without fabricating timing', () => {
    const current = applyOrdinaryWorkflowSnapshot(session(), snapshot(1));
    const next = snapshot(2);
    next.runs[0].final_output_refs = ['report'];
    next.runs[0].final_artifacts = [{ artifact_id: 'report', revision: 1, producer_display_key: 'workflow:session:write:attempt-2', name: 'report.txt', content_type: 'text/plain', size_bytes: 10, state: 'ready', preview_kind: 'text', capabilities: { preview: true, open: false, download: true }, created_at: '2026-10-20T00:00:00Z' }];
    const updated = applyOrdinaryWorkflowSnapshot(current, next);
    expect(updated.ordinary_runs?.[0].revision).toBe(2);
    expect(updated.ordinary_runs?.[0].final_output_refs).toEqual(['report']);
    expect(updated.ordinary_runs?.[0].final_artifacts).toEqual(next.runs[0].final_artifacts);
    expect(updated.ordinary_runs?.[0].timing).toBeUndefined();
    expect(applyOrdinaryWorkflowSnapshot(updated, snapshot(1))).toBe(updated);
  });

  it('keeps a loaded page when setSession receives the same revision', () => {
    const initial = applyOrdinaryWorkflowSnapshot(session(), snapshot(4));
    useWorkflowStore.getState().setSession('conversation', initial);
    const source = { source_id: 'page-2', platform: '网页', domain: 'example.com', title: 'More', kind: 'web' as const };
    const paged = { ...initial, ordinary_tasks: initial.ordinary_tasks!.map(task => ({ ...task, sources: [source] })) };
    useWorkflowStore.getState().setSession('conversation', paged);
    expect(useWorkflowStore.getState().sessionByConversation.conversation?.ordinary_tasks?.[0].sources).toEqual([source]);
    expect(useWorkflowStore.getState().sessionByConversation.conversation?.steps?.[1].ordinary?.sources).toEqual([source]);
    useWorkflowStore.getState().setSession('conversation', session());
    expect(useWorkflowStore.getState().sessionByConversation.conversation?.ordinary_tasks?.[0].sources).toEqual([source]);
  });

  it('restores saved plans into workflow attempts after reloading', async () => {
    const saved = snapshot(4);
    saved.tasks[0].plan_steps = ['Read requirements', 'Check constraints', 'Write brief'];
    api.getProjection.mockResolvedValue({ data: { data: saved } });
    useWorkflowStore.getState().setSession('conversation', session());
    await useWorkflowStore.getState().refreshOrdinarySession('conversation', 'session');
    const restored = useWorkflowStore.getState().sessionByConversation.conversation!;
    expect(restored.steps?.[0].ordinary).toBeUndefined();
    expect(restored.steps?.[1].ordinary?.plan_steps).toEqual(saved.tasks[0].plan_steps);
    expect(restored.steps?.[1].ordinary?.process_steps).toEqual([]);
  });

  it('does not let a slow REST response overwrite a newer public snapshot', async () => {
    let resolve!: (value: unknown) => void;
    api.getProjection.mockReturnValueOnce(new Promise(value => { resolve = value; }));
    useWorkflowStore.getState().setSession('conversation', session());
    const loading = useWorkflowStore.getState().refreshOrdinarySession('conversation', 'session');
    useWorkflowStore.getState().setSession('conversation', applyOrdinaryWorkflowSnapshot(session(), snapshot(8)));
    resolve({ data: { data: snapshot(6) } });
    await loading;
    expect(useWorkflowStore.getState().sessionByConversation.conversation?.ordinary_revision).toBe(8);
    expect(api.getProjection).toHaveBeenCalledWith('session', expect.objectContaining({ params: { view: 'ordinary' } }));
  });

  it('retains public details on reload failure', async () => {
    const initial = applyOrdinaryWorkflowSnapshot(session(), snapshot(4));
    useWorkflowStore.getState().setSession('conversation', initial);
    api.getProjection.mockRejectedValueOnce(new Error('offline'));
    await useWorkflowStore.getState().refreshOrdinarySession('conversation', 'session');
    const current = useWorkflowStore.getState().sessionByConversation.conversation!;
    expect(current.ordinary_tasks).toEqual(initial.ordinary_tasks);
    expect(current.ordinary_error).toBe(true);
  });

  it('consumes public invalidation cursors without treating them as graph errors', async () => {
    useWorkflowStore.getState().setSession('conversation', session());
    useWorkflowStore.setState({ projectionBySession: { session: emptyWorkflowProjection() } });
    api.getProjection.mockResolvedValue({ data: { data: snapshot(9) } });
    useWorkflowStore.getState().applyWorkflowEvent('conversation', 'session', {
      type: 'attempt.public_display', cursor: 9, state_version: 1, entity_id: 'attempt-2', payload: {},
    });
    await vi.waitFor(() => expect(useWorkflowStore.getState().sessionByConversation.conversation?.ordinary_revision).toBe(9));
    const projection = useWorkflowStore.getState().projectionBySession.session;
    expect(projection.cursor).toBe(9);
    expect(projection.resyncRequired).toBe(false);
  });
});


it.each(['queued', 'claimed', 'running'])('replaces paused history across all surfaces before REST refresh (%s)', status => {
  const oldAttempt = { attempt_id: 'attempt-1', task_id: 'old', attempt: 1, status: 'interrupted',
    terminal_code: 'WORKFLOW_STOPPED', validity: 'effective', started_at: '' };
  const node = { execution: 'interrupted', validity: 'effective', branch: 'active',
    readiness: 'ready', reachability: 'reachable', requires_approval: false };
  const initial = reduceWorkflowEvent(emptyWorkflowProjection(), {
    type: 'workflow.snapshot', cursor: 1, state_version: 1, payload: {
      display: { status: 'paused' }, projection: { current: ['write'], nodes: { write: node } },
      attempt_history: { write: [oldAttempt] },
    },
  });
  const preparing = reduceWorkflowEvent(initial, { type: 'workflow.patch', cursor: 2, state_version: 2,
    payload: { display: { status: 'running', reason: 'preparing' }, status: 'active' } });
  const stepsBefore = workflowSnapshotSteps('session', preparing.projection.attempt_history as WorkflowRuntimeProjection['attempt_history']);
  expect(workflowTabStatus({ id: 'write' }, { steps: stepsBefore, current_step_id: 'write' })).toBe('paused');
  expect(buildOrdinaryTaskTimeline([], stepsBefore).items.map(item => item.state)).toEqual(['paused']);
  const resumed = reduceWorkflowEvent(preparing, { type: 'workflow.patch', cursor: 3, state_version: 3,
    payload: { display: { status: 'running', reason: 'executing' }, current_step_id: 'write',
      projection: { current: ['write'], nodes: { write: { ...node, execution: status } } },
      attempt_history: { write: [{ ...oldAttempt, validity: 'stale' },
        { attempt_id: 'attempt-2', task_id: 'new', attempt: 2, status, validity: 'effective', started_at: '' }] },
    } });
  const steps = workflowSnapshotSteps('session', resumed.projection.attempt_history as WorkflowRuntimeProjection['attempt_history']);
  expect(workflowTaskDisplayStatus(workflowTabStatus({ id: 'write' }, { steps, current_step_id: 'write' }))).toBe('running');
  const timeline = buildOrdinaryTaskTimeline([], steps);
  expect(timeline.items).toHaveLength(1);
  expect(timeline.items[0].state).toBe('running');
  expect(timeline.items[0].step?.id).toBe('attempt-2');
});


it('applies pause request and receipt events to visible attempts without a REST refresh', () => {
  let state = reduceWorkflowEvent(emptyWorkflowProjection(), {
    type: 'workflow.snapshot', cursor: 1, state_version: 1, payload: {
      display: { status: 'running' }, attempt_history: { write: [
        { attempt_id: 'old', task_id: 'old-task', attempt: 1, status: 'failed', validity: 'stale' },
        { attempt_id: 'live', task_id: 'live-task', attempt: 2, status: 'running', validity: 'effective' },
      ] },
    },
  });
  for (const [index, terminal_code] of ['WORKFLOW_STOP_REQUESTED', 'WORKFLOW_STOPPED'].entries()) {
    state = reduceWorkflowEvent(state, { type: 'attempt.patch', cursor: index + 2, state_version: 1,
      entity_id: 'live', payload: { status: 'interrupted', terminal_code } });
    const steps = workflowSnapshotSteps('session', state.projection.attempt_history as WorkflowRuntimeProjection['attempt_history']);
    expect(steps?.[0].status).toBe('failed');
    expect(steps?.[1].terminal_code).toBe(terminal_code);
    expect(workflowTabStatus({ id: 'write' }, { steps, current_step_id: 'write' })).toBe('paused');
    expect(buildOrdinaryTaskTimeline([], steps).items.map(item => item.state)).toEqual(['paused']);
  }
});
