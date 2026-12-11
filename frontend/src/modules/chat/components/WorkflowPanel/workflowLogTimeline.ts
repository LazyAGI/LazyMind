import type JSZip from '@progress/jszip-esm';
import type { LogRecord, WorkflowRunLogExport } from '@/modules/chat/utils/request';
import { encodeWorkflowLogSource } from './workflowLogManifest';

type CorrelatableLog = LogRecord & { attempt_id?: string; step_id?: string; task_id?: string };

const sources = [
  ['lazymind', 'lazymind.jsonl'],
  ['native_agent', 'native-agent.jsonl'],
  ['external_agent', 'external-agent.jsonl'],
] as const;

export async function addWorkflowLogTimeline(zip: JSZip, run: WorkflowRunLogExport) {
  // Read the final included rows so the timeline never reintroduces omitted rows.
  const groups = await Promise.all(sources.map(async ([source, filename]) => {
    const content = await zip.file(filename)?.async('string');
    const rows: CorrelatableLog[] = content ? content.trimEnd().split('\n').map(line => JSON.parse(line)) : [];
    return { source, rows };
  }));
  const retainedAttempts = new Set(groups.flatMap(({ rows }) => rows.map(row => row.attempt_id)));
  const attempts = new Map<string, { attempt_id: string; step_id?: string; task_id?: string }>();
  for (const row of [...run.scheduling, ...run.agent] as CorrelatableLog[]) {
    if (row.attempt_id && retainedAttempts.has(row.attempt_id)) {
      const previous = attempts.get(row.attempt_id);
      attempts.set(row.attempt_id, {
        attempt_id: row.attempt_id,
        step_id: previous?.step_id ?? row.step_id,
        task_id: previous?.task_id ?? row.task_id,
      });
    }
  }
  const timeline = groups.flatMap(({ source, rows }) => rows.map(row => {
    const { attempt_id, step_id, task_id, ...event } = row;
    const attempt = attempt_id ? attempts.get(attempt_id) : undefined;
    const association = attempt ? 'attempt' : source === 'lazymind' ? 'run' : 'unresolved';
    return { ...event, source, run_id: run.run_id, association, ...attempt };
  }));
  // Stable sort retains source and file order when timestamps are equal.
  timeline.sort((a, b) => Date.parse(a.time) - Date.parse(b.time));
  zip.file('correlation.json', JSON.stringify({
    schema_version: 1,
    run_id: run.run_id,
    conversation_id: run.conversation_id ?? null,
    driver_session_id: run.driver_session_id ?? null,
    host_provider: run.host_provider ?? null,
    attempts: [...attempts.values()],
  }, null, 2) + '\n');
  const { content, report } = encodeWorkflowLogSource('timeline.jsonl', timeline);
  zip.file('timeline.jsonl', content);
  return report;
}
