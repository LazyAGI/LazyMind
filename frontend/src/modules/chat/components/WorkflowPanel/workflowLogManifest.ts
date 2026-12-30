import type { LogRecord } from '@/modules/chat/utils/request';

export const maxWorkflowLogArchiveBytes = 4 * 1024 * 1024;
const maxSourceBytes = 256 * 1024;

type Stage = { step: string; available: number; exported: number; failed: number };

export interface WorkflowLogSourceReport {
  file: string;
  status: 'exported' | 'partial' | 'empty' | 'unavailable';
  record_count: number;
  available_record_count: number | null;
  truncated: boolean;
  host_omitted_record_count?: number;
  untimed_steering_record_count?: number;
  truncated_field_counts?: Record<string, number>;
  reason?: string;
  stages?: Stage[];
}

export function encodeWorkflowLogSource(file: string, records: LogRecord[], stageFor?: (row: LogRecord) => string | undefined) {
  const ordered = [...records].sort((a, b) => Date.parse(a.time) - Date.parse(b.time));
  const encoder = new TextEncoder();
  const lines: { index: number; line: string }[] = [];
  const stages = new Map<string, Stage>();
  const fieldCounts: Record<string, number> = {};
  const older: { index: number; stage: Stage }[] = [];
  let bytes = 0;
  function retain(index: number, stage: Stage) {
    const line = JSON.stringify(ordered[index]) + '\n';
    const size = encoder.encode(line).byteLength;
    if (bytes + size > maxSourceBytes) return;
    bytes += size;
    stage.exported++;
    lines.push({ index, line });
  }
  // Reserve a recent record per stage before filling the remaining budget by recency.
  for (let index = ordered.length - 1; index >= 0; index--) {
    const row = ordered[index] as LogRecord & { step_id?: string; status?: string };
    let step = stageFor?.(row) ?? row.step_id ?? 'unresolved';
    if (!stages.has(step) && stages.size >= 128) step = 'other';
    const stage = stages.get(step) ?? { step, available: 0, exported: 0, failed: 0 };
    stages.set(step, stage);
    stage.available++;
    if (row.status === 'failed') stage.failed++;
    for (const field of new Set(row.truncated_fields)) {
      if (field === 'text' || field === 'error_detail' || field === 'error_stack') {
        fieldCounts[field] = (fieldCounts[field] ?? 0) + 1;
      }
    }
    if (!stage.exported) retain(index, stage);
    else older.push({ index, stage });
  }
  for (const { index, stage } of older) retain(index, stage);
  const recordsTruncated = lines.length < records.length;
  const fieldsTruncated = Object.keys(fieldCounts).length > 0;
  const report: WorkflowLogSourceReport = {
    file,
    status: lines.length ? 'exported' : 'empty',
    record_count: lines.length,
    available_record_count: records.length,
    truncated: recordsTruncated || fieldsTruncated,
    ...(recordsTruncated ? { stages: [...stages.values()] } : {}),
    ...(fieldsTruncated ? { truncated_field_counts: fieldCounts } : {}),
    ...(recordsTruncated ? { reason: 'byte_limit' }
      : fieldsTruncated ? { reason: 'field_limit' } : records.length ? {} : { reason: 'no_records' }),
  };
  return { content: lines.sort((a, b) => a.index - b.index).map(row => row.line).join(''), report };
}

export function unavailableWorkflowLogSource(file: string, reason: string): WorkflowLogSourceReport {
  return { file, status: 'unavailable', record_count: 0, available_record_count: null, truncated: false, reason };
}
