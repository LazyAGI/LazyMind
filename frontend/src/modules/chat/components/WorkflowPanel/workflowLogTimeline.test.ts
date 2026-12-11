import { expect, it } from 'vitest';
import JSZip from '@progress/jszip-esm';
import { addWorkflowLogTimeline } from './workflowLogTimeline';

it('joins only explicit attempts and preserves the source logs', async () => {
  const zip = new JSZip();
  const time = '2026-11-26T01:00:00Z';
  const core = { time, event: 'step.attempt_created', attempt_id: 'attempt', step_id: 'analysis', task_id: 'task' };
  const host = { time, event: 'tool.result', attempt_id: 'attempt', turn_id: 'turn' };
  const unknown = { time, event: 'tool.result', attempt_id: 'another-attempt', turn_id: 'turn' };
  const external = [host, unknown].map(row => JSON.stringify(row)).join('\n') + '\n';
  zip.file('lazymind.jsonl', JSON.stringify(core) + '\n');
  zip.file('external-agent.jsonl', external);
  await addWorkflowLogTimeline(zip, {
    run_id: 'run', conversation_id: 'conversation', driver_session_id: 'driver', cutoff: time,
    host_required: true, host_provider: 'codex', scheduling: [core], agent: [],
  });
  const timeline = (await zip.file('timeline.jsonl')!.async('string')).trim().split('\n').map(row => JSON.parse(row));
  expect(timeline).toEqual([
    { ...core, run_id: 'run', source: 'lazymind', association: 'attempt' },
    { ...host, step_id: 'analysis', task_id: 'task', run_id: 'run', source: 'external_agent', association: 'attempt' },
    { time, event: 'tool.result', turn_id: 'turn', run_id: 'run', source: 'external_agent', association: 'unresolved' },
  ]);
  expect(JSON.parse(await zip.file('correlation.json')!.async('string'))).toMatchObject({
    run_id: 'run', conversation_id: 'conversation', driver_session_id: 'driver',
    attempts: [{ attempt_id: 'attempt', step_id: 'analysis', task_id: 'task' }],
  });
  expect(await zip.file('external-agent.jsonl')!.async('string')).toBe(external);
});

it('retains known attempt mappings even when the scheduling record was truncated', async () => {
  const zip = new JSZip();
  const time = '2026-11-26T01:00:00Z';
  const attempt = { time, event: 'step.attempt_created', attempt_id: 'early', step_id: 'draft', task_id: 'task' };
  zip.file('external-agent.jsonl', JSON.stringify({ time, event: 'tool.result', attempt_id: 'early' }));
  await addWorkflowLogTimeline(zip, {
    run_id: 'run', cutoff: time, host_required: true, scheduling: [attempt], agent: [],
  });
  expect(JSON.parse(await zip.file('timeline.jsonl')!.async('string'))).toMatchObject({
    attempt_id: 'early', step_id: 'draft', task_id: 'task', association: 'attempt',
  });
});
