import type { LogRecord } from '@/modules/chat/utils/request';

const maxSourceBytes = 1024 * 1024;

export interface WorkflowLogSourceReport {
  file: string;
  status: 'exported' | 'empty' | 'unavailable';
  record_count: number;
  available_record_count: number | null;
  truncated: boolean;
  reason?: string;
}

export function encodeWorkflowLogSource(file: string, records: LogRecord[]) {
  const ordered = [...records].sort((a, b) => Date.parse(a.time) - Date.parse(b.time));
  const encoder = new TextEncoder();
  const lines: string[] = [];
  let bytes = 0;
  for (let index = ordered.length - 1; index >= 0; index--) {
    const line = JSON.stringify(ordered[index]) + '\n';
    const size = encoder.encode(line).byteLength;
    if (bytes + size > maxSourceBytes) continue;
    bytes += size;
    lines.push(line);
  }
  const truncated = lines.length < records.length;
  const report: WorkflowLogSourceReport = {
    file,
    status: lines.length ? 'exported' : 'empty',
    record_count: lines.length,
    available_record_count: records.length,
    truncated,
    ...(truncated ? { reason: 'byte_limit' } : records.length ? {} : { reason: 'no_records' }),
  };
  return { content: lines.reverse().join(''), report };
}

export function unavailableWorkflowLogSource(file: string, reason: string): WorkflowLogSourceReport {
  return { file, status: 'unavailable', record_count: 0, available_record_count: null, truncated: false, reason };
}
