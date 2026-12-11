import type { ImportOperation } from '../api/academicReferences';

// A PDF has its own durable upload receipt. Group only receipts from the same
// upload dialog; old single-PDF records and other import sources stay separate.
export function groupPdfImports(operations: ImportOperation[]): ImportOperation[] {
  const groups = new Map<string, ImportOperation[]>();
  for (const item of operations) {
    const id = item.entry_type === 'pdf_upload' ? item.source.batch_group_id : undefined;
    if (id) groups.set(id, [...(groups.get(id) || []), item]);
  }
  const seen = new Set<string>();
  return operations.flatMap(item => {
    const id = item.entry_type === 'pdf_upload' ? item.source.batch_group_id : undefined;
    if (!id || seen.has(id)) return id ? [] : [item];
    seen.add(id);
    const members = groups.get(id)!;
    if (members.length === 1) return [item];
    const summary = { ...item.summary };
    for (const member of members.slice(1)) {
      for (const key of Object.keys(summary) as Array<keyof typeof summary>) summary[key] += member.summary[key];
    }
    const status = summary.needs_action ? 'failed' : summary.active ? 'running'
      : summary.failed ? 'partial_failed' : summary.skipped === summary.total ? 'skipped'
        : summary.canceled === summary.total ? 'canceled' : 'succeeded';
    return [{ ...item, source: { batch_group_id: id }, summary, status, member_operations: members }];
  });
}
