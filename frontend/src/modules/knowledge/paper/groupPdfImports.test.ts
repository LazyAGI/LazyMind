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
});
