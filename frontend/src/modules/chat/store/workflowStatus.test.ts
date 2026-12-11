import { describe, expect, it } from 'vitest';
import { workflowCheckpoint, reconcileWorkflowSessionStatus, workflowDisplayLabel } from './workflowStatus';

it('distinguishes waiting for the next step from a real approval checkpoint', () => {
  expect(workflowDisplayLabel('waiting', 'next_step_required')).toBe('chat.workflowStatusNextStep');
  expect(workflowDisplayLabel('waiting', 'inputs_changed')).toBe('chat.workflowStatusInputsChanged');
  expect(workflowDisplayLabel('waiting', 'approval_required')).toBe('chat.workflowStatusWaiting');
  expect(workflowDisplayLabel('failed', 'no_advance')).toBe('chat.workflowStatusFailed');
});

describe('reconcileWorkflowSessionStatus', () => {
  it('does not infer a completed pause from an interrupted attempt', () => {
    expect(reconcileWorkflowSessionStatus('active', {
      status: 'pausing', current: ['edit'],
      nodes: { edit: { execution: 'interrupted' } },
    })).toBe('pausing');
  });
  it('changes a stale active session to waiting when the next step is ready', () => {
    expect(reconcileWorkflowSessionStatus('active', {
      current: [],
      ready: ['typed-artifact'],
      blocked: [],
    })).toBe('waiting');
  });

  it('keeps a session active while an attempt is current', () => {
    expect(reconcileWorkflowSessionStatus('active', {
      current: ['script-tool'],
      ready: [],
      blocked: [],
    })).toBe('active');
  });

  it('uses a completed projection when the persisted status is stale', () => {
    expect(reconcileWorkflowSessionStatus('active', {
      completed: true,
      current: [],
      ready: [],
      blocked: [],
    })).toBe('completed');
  });

  it.each(['completed', 'failed', 'stopped'] as const)(
    'reopens a %s session when the store supplies a newer running snapshot',
    (status) => {
      expect(reconcileWorkflowSessionStatus(status, {
        status: 'running',
        current: ['prompt'],
        ready: [],
        blocked: [],
      })).toBe('active');
    },
  );

  it('uses actual attempt execution when the projection has no status field', () => {
    expect(reconcileWorkflowSessionStatus('waiting', {
      current: ['edit'], nodes: { edit: { execution: 'running' } },
    })).toBe('active');
    expect(reconcileWorkflowSessionStatus('active', {
      current: ['edit'], nodes: { edit: { execution: 'failed' } },
    })).toBe('failed');
    expect(reconcileWorkflowSessionStatus('active', {
      current: ['edit'], nodes: { edit: { execution: 'interrupted' } },
    })).toBe('waiting');
    expect(reconcileWorkflowSessionStatus('failed', { completed: true })).toBe('completed');
  });

  it('allows a waiting session to become active when execution resumes', () => {
    expect(reconcileWorkflowSessionStatus('waiting', {
      status: 'running',
      current: ['script-tool'],
      ready: [],
      blocked: [],
    })).toBe('active');
  });
});

describe('input checkpoint display', () => {
  it('labels user input separately from approval and execution', async () => {
    const { workflowDisplayLabel } = await import('./workflowStatus');
    expect(workflowDisplayLabel('waiting_input')).toBe('chat.workflowStatusWaitingInput');
    expect(workflowDisplayLabel('waiting')).toBe('chat.workflowStatusWaiting');
    expect(workflowDisplayLabel('running')).toBe('chat.workflowStatusRunning');
  });
});

describe('workflow checkpoint', () => {
  const node = { requires_approval: true, execution: 'running', validity: 'effective', readiness: '', reachability: '', branch: 'active' };
  const running = { display: { status: 'running' as const, reason: '', approval_step_id: '' }, current: ['topic'], nodes: { topic: node } };
  it('shows the single confirmed stop, ignoring other possible branches', () => {
    expect(workflowCheckpoint({ ...running, ready: ['experiment', 'literature'] })).toBe('topic');
    expect(workflowCheckpoint({ ...running, current: ['topic', 'experiment'] })).toBeUndefined();
    expect(workflowCheckpoint({ ...running, nodes: { topic: { ...node, requires_approval: false } } })).toBeUndefined();
    expect(workflowCheckpoint({ ...running, nodes: { topic: { ...node, validity: 'stale' } } })).toBeUndefined();
  });
  it('uses the pending approval or input returned by Core and clears terminal stops', () => {
    expect(workflowCheckpoint({ ...running, display: { status: 'waiting', reason: 'approval_required', approval_step_id: 'outline' } })).toBe('outline');
    expect(workflowCheckpoint({ ...running, display: { status: 'waiting_input', reason: '', input_step_id: 'question', approval_step_id: '' } })).toBe('question');
    expect(workflowCheckpoint({ ...running, display: { status: 'completed', reason: '', approval_step_id: '' } })).toBeUndefined();
  });
});
