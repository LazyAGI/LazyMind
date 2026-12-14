import { describe, expect, it } from 'vitest';

import type { TabDef, WorkflowSession } from '@/modules/chat/store/workflowPanel';
import { resolveCompletedContinueStep, resolveWorkflowContinueAction } from './workflowContinue';

const outlineTab: TabDef = {
  id: 'outline',
  step_id: 'outline',
  label: 'Outline',
  slots: [],
  completed_continue_step: 'write_document',
};

describe('resolveCompletedContinueStep', () => {
  it('uses the workflow-declared completed continuation', () => {
    expect(resolveCompletedContinueStep({
      status: 'completed',
    }, outlineTab)).toBe('write_document');
  });

  it('does not invent a continuation for undeclared or active tabs', () => {
    expect(resolveCompletedContinueStep({
      status: 'completed',
    }, { ...outlineTab, completed_continue_step: undefined })).toBeUndefined();
    expect(resolveCompletedContinueStep({ status: 'active' }, outlineTab)).toBeUndefined();
  });
});

function checkpoint(requiresApproval: boolean, execution = 'succeeded'): WorkflowSession {
  return {
    session_id: 's', conversation_id: 'c', workflow_id: 'image', workflow_mode: 'auto',
    status: 'waiting', current_step_id: 'analyze', created_at: '', updated_at: '',
    steps: [{ id: 'a', task_id: 'a', session_id: 's', step_id: 'analyze', attempt: 1,
      status: execution, validity: 'effective', created_at: '', updated_at: '' }],
    projection: { display: { status: requiresApproval && execution === 'succeeded' ? 'waiting' : 'failed', reason: '', approval_step_id: requiresApproval && execution === 'succeeded' ? 'analyze' : '' }, current: execution === 'succeeded' ? [] : ['analyze'], ready: ['collect'], nodes: {
      analyze: { requires_approval: requiresApproval, execution, validity: 'effective',
        reachability: 'reachable', readiness: 'not_applicable', branch: 'active' },
      collect: { requires_approval: true, execution: 'none', validity: 'effective',
        reachability: 'reachable', readiness: 'ready', branch: 'active' },
    } },
  };
}

describe('workflow continuation checkpoints', () => {
  it('resumes a confirmed pause before dispatch but not an unclassified failure', () => {
    const session = checkpoint(false, 'none');
    session.steps = [];
    expect(resolveWorkflowContinueAction(session, 'stopped')).toEqual({ kind: 'resume', stepId: 'collect' });
    expect(resolveWorkflowContinueAction(checkpoint(false), 'stopped')).toEqual({ kind: 'resume', stepId: 'collect' });
    expect(resolveWorkflowContinueAction(checkpoint(false), 'failed')).toBeUndefined();
    expect(resolveWorkflowContinueAction(checkpoint(false, 'interrupted'), 'failed')).toBeUndefined();
  });
  it('hides continue between automatic steps even when a later step requires approval', () => {
    const session = checkpoint(false);
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
    session.projection!.ready = [];
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
  });

  it('only offers approval after the approval step succeeds, and hides it after skipping approval', () => {
    const session = checkpoint(true);
    expect(resolveWorkflowContinueAction(session, 'waiting')).toEqual({ kind: 'approval', stepId: 'analyze' });
    session.projection!.nodes!.analyze.requires_approval = false;
    session.projection!.display = { status: 'failed', reason: 'no_advance', approval_step_id: '' };
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
  });

  it.each(['pending', 'queued', 'claimed', 'running'])('hides stale approval when the next step is %s', (execution) => {
    const session = checkpoint(true);
    session.projection!.nodes!.collect.execution = execution;
    session.projection!.display = { status: 'running', reason: 'executing', approval_step_id: '' };
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
  });

  it('does not offer continue before initial dispatch, while running, or after failure', () => {
    const initial = checkpoint(false, 'none');
    initial.steps = [];
    expect(resolveWorkflowContinueAction(initial, 'waiting')).toBeUndefined();
    expect(resolveWorkflowContinueAction(checkpoint(true), 'active')).toBeUndefined();
    expect(resolveWorkflowContinueAction(checkpoint(true, 'failed'), 'waiting')).toBeUndefined();
  });

  it('preserves explicit recovery after interruption and declared completed follow-on actions', () => {
    expect(resolveWorkflowContinueAction(checkpoint(false, 'interrupted'), 'waiting'))
      .toEqual({ kind: 'resume', stepId: 'analyze' });
    expect(resolveWorkflowContinueAction(checkpoint(false, 'interrupted'), 'stopped'))
      .toEqual({ kind: 'resume', stepId: 'analyze' });
    const completed = { ...checkpoint(false), status: 'completed' as const, projection: { completed: true } };
    expect(resolveWorkflowContinueAction(completed, 'completed')).toBeUndefined();
    expect(resolveWorkflowContinueAction(completed, 'completed', outlineTab))
      .toEqual({ kind: 'completed', stepId: 'write_document' });
  });

  it('offers the projected successor after a successful retry ends its driver', () => {
    const session = checkpoint(false);
    session.status = 'active';
    session.steps![0].attempt = 3;
    session.projection!.display = { status: 'waiting', reason: 'next_step_required', approval_step_id: '' };
    session.steps!.unshift({ ...session.steps![0], id: 'old-failure', task_id: 'old-failure',
      attempt: 2, status: 'failed', validity: 'stale' });
    expect(resolveWorkflowContinueAction(session, 'waiting')).toEqual({ kind: 'advance', stepId: 'collect' });
    session.projection!.ready = [];
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
  });

  it('does not reuse a stale current step pointer after a newer automatic attempt succeeds', () => {
    const session = checkpoint(true);
    session.steps!.push({ ...session.steps![0], id: 'b', task_id: 'b', step_id: 'collect', attempt: 2 });
    session.projection!.nodes!.collect.execution = 'succeeded';
    session.projection!.nodes!.collect.requires_approval = false;
    session.projection!.display = { status: 'failed', reason: 'no_advance', approval_step_id: '' };
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
  });
});

it('does not offer a continue shortcut while a question card is unanswered', () => {
  expect(resolveWorkflowContinueAction({
    status: 'completed', current_step_id: 'outline', steps: [],
  }, 'waiting_input', outlineTab)).toBeUndefined();
});

describe('continuing edited inputs', () => {
  it('regenerates the ready downstream step without approving its obsolete results', () => {
    const session = checkpoint(false);
    session.projection!.display = { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' };
    session.projection!.nodes!.collect.validity = 'stale';
    session.steps!.push({ ...session.steps![0], id: 'old-collect', step_id: 'collect', validity: 'stale' });
    expect(resolveWorkflowContinueAction(session, 'waiting')).toEqual({ kind: 'regenerate', stepId: 'collect' });
    session.projection!.ready = [];
    expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
  });

  it.each(['effective', 'stale'])('continues to an unexecuted next step even when its projection is %s', validity => {
    const session = checkpoint(false);
    session.workflow_id = 'ppt-workflow';
    session.projection!.display = { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' };
    session.projection!.nodes!.collect.validity = validity;
    session.steps!.push({ ...session.steps![0], id: 'other-stale', step_id: 'other', validity: 'stale' });
    expect(resolveWorkflowContinueAction(session, 'waiting')).toEqual({ kind: 'continue', stepId: 'collect' });
  });

  it('does not call an invalidated failed attempt a completed result', () => {
    const session = checkpoint(false);
    session.projection!.display = { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' };
    session.projection!.nodes!.collect.validity = 'stale';
    session.steps!.push({ ...session.steps![0], id: 'failed-collect', step_id: 'collect', status: 'failed', validity: 'stale' });
    expect(resolveWorkflowContinueAction(session, 'waiting')).toEqual({ kind: 'continue', stepId: 'collect' });
  });

  it('uses the ready target after input edits instead of an external delivery continuation', () => {
    const session = checkpoint(false);
    session.projection!.display = { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' };
    expect(resolveWorkflowContinueAction(session, 'waiting', undefined, 'analyze')).toEqual({ kind: 'continue', stepId: 'collect' });
    session.projection!.nodes!.collect.validity = 'stale';
    session.steps!.push({ ...session.steps![0], id: 'old-collect', step_id: 'collect', validity: 'stale' });
    expect(resolveWorkflowContinueAction(session, 'waiting', undefined, 'analyze')).toEqual({ kind: 'regenerate', stepId: 'collect' });
  });

  it('does not offer regeneration over a running or failed effective branch', () => {
    const session = checkpoint(false);
    session.projection!.display = { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' };
    for (const execution of ['running', 'failed']) {
      session.projection!.nodes!.analyze.execution = execution;
      expect(resolveWorkflowContinueAction(session, 'waiting')).toBeUndefined();
    }
  });
});
