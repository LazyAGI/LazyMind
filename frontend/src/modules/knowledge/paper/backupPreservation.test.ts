import { expect, it, vi } from 'vitest';
import { message } from 'antd';
import * as exports from './exportLibrary';
import { libraryFixture } from './__tests__/fixtures';

it('round trips the complete normalized library including legacy and Zotero graph data', () => {
  expect(exports.serializeLibraryBackup).toBeTypeOf('function');
  const data = { ...libraryFixture(), annotations: [{ id: 'annotation', paperId: 'paper', quote: 'Result', comment: 'Keep', color: 'yellow' as const, createdAt: '' }], collections: [{ id: 'collection', name: 'Nested', parentId: 'root' }], relations: [{ id: 'related', fromPaperId: 'paper', toPaperId: 'other', kind: 'related' as const }], legacy: { schemaVersion: 3, original: 'preserved' } };
  data.papers[0].zoteroSources = ['users:1:ITEM'];
  data.papers[0].metadata.citationCount = 123;
  expect(exports.parseLibraryBackup(exports.serializeLibraryBackup(data))).toMatchObject(data);
});
it('exports normalized author names and identifiers as CSL JSON', () => {
  expect(exports.toCslJson).toBeTypeOf('function');
  const data = libraryFixture();
  data.papers[0].metadata = { title: 'Study', authors: ['Ada Lovelace'], venue: 'Journal', year: 2024, identifiers: { doi: '10.1/study', arxiv: '2401.12345' } };
  expect(JSON.parse(exports.toCslJson(data.papers))[0]).toMatchObject({ title: 'Study', author: [{ literal: 'Ada Lovelace' }], DOI: '10.1/study', URL: 'https://arxiv.org/abs/2401.12345' });
});

it('reads old schema 3 backups without losing original graph data', () => {
  const old = { schemaVersion: 3, folders: [], attachments: [], notes: [], annotations: [{ id: 'a', comment: 'Keep' }], papers: [{ id: 'p', title: 'Legacy', authors: 'Ada; Grace', venue: 'Journal', year: 2024, doi: '10.1/legacy', citationCount: 12, metadata: { identifiers: { pmid: '123' }, confidence: { title: 1 } }, attachmentIds: [], noteIds: [], tags: [], collectionIds: ['c'], zoteroSources: ['users:1:P'] }] };
  const restored = exports.parseLibraryBackup(JSON.stringify(old));
  expect(restored.papers[0].metadata).toMatchObject({ title: 'Legacy', authors: ['Ada', 'Grace'], identifiers: { doi: '10.1/legacy', pmid: '123' }, citationCount: 12, confidence: { title: 1 } });
  expect(restored.papers[0].collectionIds).toEqual(['c']);
  expect(restored.annotations).toEqual(old.annotations);
  expect(restored.legacy).toEqual(old);
});

it('restores metadata across libraries without attaching another library PDF and keeps the original backup', () => {
  expect(exports.prepareLibraryRestore).toBeTypeOf('function');
  const data = { ...libraryFixture(), backupDatasetId: 'original' };
  data.attachments[0].contentRef = 'original-document';
  const restored = exports.prepareLibraryRestore(data, 'destination', false, 'restore-key');
  expect(restored.attachments[0].contentRef).toBeUndefined();
  expect(restored.attachments[0].available).toBe(false);
  expect(restored.migrationSnapshots?.[0]).toMatchObject({ id: 'restore-key', source: 'library-backup', data });
  expect(data.attachments[0].contentRef).toBeTruthy();
});
it('restores same-library PDF references when explicitly included', () => {
  expect(exports.prepareLibraryRestore).toBeTypeOf('function');
  const data = { ...libraryFixture(), backupDatasetId: 'same' };
  data.attachments[0].contentRef = 'same-document';
  expect(exports.prepareLibraryRestore(data, 'same', true, 'restore-key').attachments).toEqual(data.attachments);
});

it('switches to compact JSON at the UTF-8 threshold without dropping archive or future fields', () => {
  const data = { ...libraryFixture(), legacy: { source: '研'.repeat(7 * 1024 * 1024) }, future: { keep: true } };
  const backup = exports.serializeLibraryBackup(data, 'same');
  expect(backup.includes('\n')).toBe(false);
  const parsed = exports.parseLibraryBackup(backup);
  expect((parsed.legacy as typeof data.legacy).source === data.legacy.source).toBe(true);
  expect(parsed).toHaveProperty('future.keep', true);
  expect(parsed.backupDatasetId).toBe('same');
});

it('checks the exact 48 MiB JSON envelope including the duplicated snapshot and request key', () => {
  const data = { ...libraryFixture(), legacy: '', backupDatasetId: 'same' };
  const restore = (key: string) => exports.prepareLibraryRestore(data, 'same', true, key);
  const bytes = (key: string) => new Blob([JSON.stringify({ data: restore(key), source_id: 'library-backup', idempotency_key: key })]).size;
  const remaining = 48 * 1024 * 1024 - bytes('k');
  // The archive appears once as live data and once as backup history.
  data.legacy = 'a'.repeat(Math.floor(remaining / 2));
  expect(bytes('k')).toBe(48 * 1024 * 1024 - remaining % 2);
  expect(() => restore('kk')).toThrow('超过 48 MiB');
});

it('still downloads the complete archive when restoring it would exceed the request limit', () => {
  const warn = vi.spyOn(message, 'warning').mockReturnValue(undefined as never);
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
  const createObjectURL = vi.fn((_file: Blob) => 'blob:backup');
  vi.stubGlobal('URL', { createObjectURL, revokeObjectURL: vi.fn() });
  try {
    exports.downloadLibraryJson({ ...libraryFixture(), legacy: 'a'.repeat(24 * 1024 * 1024) }, 'large', true, 'ds');
    expect(createObjectURL.mock.calls[0][0].size).toBeGreaterThan(24 * 1024 * 1024);
    expect(click).toHaveBeenCalledOnce();
    expect(warn).toHaveBeenCalledWith(expect.stringContaining('无法直接恢复'), 10);
  } finally {
    vi.unstubAllGlobals();
    warn.mockRestore();
    click.mockRestore();
  }
});
