import { describe, expect, it } from 'vitest';
import type { ImportOperation } from '../api/academicReferences';
import { groupPdfImports } from './groupPdfImports';

const receipt = (id: string, group?: string): ImportOperation => ({
  id, entry_type: 'pdf_upload', target_dataset_id: 'papers', source: { batch_group_id: group }, status: 'succeeded', created_at: '2026-12-02T10:00:00Z',
  summary: { total: 1, ready: 1, metadata_only: 0, skipped: 0, active: 0, failed: 0, canceled: 0, deleted: 0, removed: 0, resolved_later: 0, retryable: 0, needs_action: 0 },
});

describe('PDF import history', () => {
  it('shows one persisted record for receipts from one dialog', () => {
    const grouped = groupPdfImports([receipt('a', 'upload-1'), receipt('b', 'upload-1'), receipt('old')]);
    expect(grouped).toHaveLength(2);
    expect(grouped[0].summary.total).toBe(2);
    expect(grouped[0].member_operations?.map(item => item.id)).toEqual(['a', 'b']);
    expect(grouped[1].id).toBe('old');
  });
  it('keeps mixed outcomes in one record and totals every member status', () => {
    const ready = receipt('ready', 'upload-2');
    const failed = { ...receipt('failed', 'upload-2'), status: 'failed' as const,
      summary: { ...ready.summary, ready: 0, failed: 1, retryable: 1, needs_action: 1 } };
    const skipped = { ...receipt('skipped', 'upload-2'), status: 'skipped' as const,
      summary: { ...ready.summary, ready: 0, skipped: 1 } };
    const grouped = groupPdfImports([ready, failed, skipped]);
    expect(grouped).toHaveLength(1);
    expect(grouped[0]).toMatchObject({ status: 'failed', summary: {
      total: 3, ready: 1, failed: 1, skipped: 1, retryable: 1, needs_action: 1,
    } });
    expect(grouped[0].member_operations?.map(item => item.id)).toEqual(['ready', 'failed', 'skipped']);
  });
});
