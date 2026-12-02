import { expect, it } from 'vitest';
import { reconcileWorkflowTasks, taskBelongsToWorkflow, workflowTaskDisplayStatus } from './workflowTaskStatus';
import type { WorkflowSessionStep } from '../store/workflowPanel';

it.each(['canceled', 'cancelled'])('normalizes %s without treating cancellation alone as a user pause', status => {
  expect(workflowTaskDisplayStatus(status)).toBe('canceled');
  expect(workflowTaskDisplayStatus(status, 'failed')).toBe('canceled');
  expect(workflowTaskDisplayStatus(status, 'running')).toBe('canceled');
  expect(workflowTaskDisplayStatus(status, 'paused')).toBe('paused');
});

it.each(['succeeded', 'failed', 'pending', 'skipped'])('preserves %s steps when their workflow is paused', status => {
  expect(workflowTaskDisplayStatus(status, 'paused')).toBe(status);
});

it.each(['queued', 'claimed', 'running'])('displays the internal %s execution phase as running', status => {
  expect(workflowTaskDisplayStatus(status)).toBe('running');
});

it('preserves unstarted and unknown statuses instead of inferring execution', () => {
  expect(workflowTaskDisplayStatus('pending')).toBe('pending');
  expect(workflowTaskDisplayStatus('unknown')).toBe('unknown');
});

it.each(['queued', 'claimed'])('keeps a %s workflow task running when reconciling its attempt', status => {
  const tasks = [
    { task_id: 'current', status: 'pending' as const, agent_type: 'workflow_step' },
    { task_id: 'future', status: 'pending' as const, agent_type: 'workflow_step' },
    { task_id: 'ordinary', status: 'pending' as const, agent_type: 'general' },
  ];
  const steps: WorkflowSessionStep[] = [{
    id: 'attempt', session_id: 'session', step_id: 'write', task_id: 'current',
    attempt: 1, status, validity: 'effective', created_at: '', updated_at: '',
  }];
  expect(reconcileWorkflowTasks(tasks, steps).map(task => task.status)).toEqual(['running', 'pending', 'pending']);
  expect(steps[0].status).toBe(status);
  expect(tasks[0].status).toBe('pending');
});

it('classifies abnormal interruptions as failures and confirmed user stops as pauses', () => {
  expect(workflowTaskDisplayStatus('interrupted')).toBe('failed');
  expect(workflowTaskDisplayStatus('interrupted', 'failed')).toBe('failed');
  expect(workflowTaskDisplayStatus('interrupted', 'running')).toBe('failed');
  expect(workflowTaskDisplayStatus('interrupted', 'paused')).toBe('paused');
  expect(workflowTaskDisplayStatus('failed', 'paused')).toBe('failed');
  expect(workflowTaskDisplayStatus('paused', 'failed')).toBe('paused');
});

it('never applies the current pause to another workflow or an older retry', () => {
  const steps: WorkflowSessionStep[] = [1, 2].map(attempt => ({
    id: `attempt-${attempt}`, task_id: `task-${attempt}`, session_id: 'session', step_id: 'write',
    attempt, status: 'interrupted', validity: 'effective', created_at: '', updated_at: '',
  }));
  const session = { session_id: 'session', steps };
  expect(taskBelongsToWorkflow({ task_id: 'task-1', ordinary: { session_id: 'session' } }, session)).toBe(false);
  expect(taskBelongsToWorkflow({ task_id: 'task-2' }, session)).toBe(true);
  expect(taskBelongsToWorkflow({ task_id: 'other', ordinary: { session_id: 'other-session' } }, session)).toBe(false);
  steps[1].validity = 'stale';
  expect(taskBelongsToWorkflow({ task_id: 'task-2' }, session)).toBe(false);
});


it.each(['interrupted', 'canceled'])('retains a confirmed user stop while the workflow resumes (%s)', status => {
  expect(workflowTaskDisplayStatus(status, 'running', 'WORKFLOW_STOPPED')).toBe('paused');
  expect(workflowTaskDisplayStatus(status, 'running', 'WORKFLOW_STOP_REQUESTED')).toBe('paused');
  expect(workflowTaskDisplayStatus(status, 'running', 'EXECUTOR_FAILED')).not.toBe('paused');
  expect(workflowTaskDisplayStatus('running', 'running', 'WORKFLOW_STOPPED')).toBe('running');
});
