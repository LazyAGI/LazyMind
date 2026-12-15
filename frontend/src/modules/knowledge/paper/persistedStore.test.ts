import { beforeEach, describe, expect, it, vi } from 'vitest';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import { emptyLibrary } from './libraryModel';
import { loadPersistedPaperLibrary, patchLibraryPaper, mergeLibraryChanges, confirmLibraryPdf, importLibraryPapers } from './store';
const api = vi.hoisted(() => ({ get: vi.fn(), request: vi.fn(), post: vi.fn() }));
vi.mock('@/components/request', () => ({ BASE_URL: '', axiosInstance: api }));
beforeEach(() => { vi.resetAllMocks(); localStorage.clear(); api.request.mockResolvedValue({ data: { data: emptyLibrary() } }); });
describe('entity-based paper storage', () => {
    it('loads authoritative metadata and read permission', async () => { const data = libraryFixture(); api.get.mockResolvedValue({ data: { data, can_write: false, paper_count: 1, pdf_attachment_count: 0, active: false } }); expect(await loadPersistedPaperLibrary('shared')).toMatchObject({ data, canWrite: false }); expect(api.request).not.toHaveBeenCalled(); });
    it('patches only one revision and preserves server conflicts', async () => { const paper = paperFixture(); await patchLibraryPaper('shared', paper, { status: 'read' }); expect(api.request.mock.calls[0][0]).toMatchObject({ method: 'patch', url: '/api/core/academic/library/papers/paper', data: { revision: 1, status: 'read' } }); const error = new Error('conflict'); api.request.mockRejectedValue(error); await expect(patchLibraryPaper('shared', paper, { status: 'read' })).rejects.toBe(error); expect(localStorage.length).toBe(0); });
    it('merges an updated entry in place without losing other entries', () => { const data = libraryFixture({ papers: [paperFixture({ id: 'a' }), paperFixture({ id: 'b' })] }); const fresh = { ...emptyLibrary(), papers: [{ ...data.papers[0], status: 'read' as const, revision: 2 }] }; const result = mergeLibraryChanges(data, { data: fresh }); expect(result.papers.map(p => p.id)).toEqual(['a', 'b']); expect(result.papers[0].revision).toBe(2); expect(result.papers[1]).toEqual(data.papers[1]); });
    it('uses the same import endpoint and key for PDF confirmation and bibliography', async () => { const paper = paperFixture(); await confirmLibraryPdf('shared', paper, 'doc', 'upload-key'); expect(api.request.mock.calls[0][0]).toMatchObject({ url: '/api/core/academic/imports', data: { entry_type: 'pdf_upload', idempotency_key: 'upload-key', items: [{ document_id: 'doc', revision: 1, confirmed: true }] } }); await importLibraryPapers('shared', [paper], [], 'bib-key', 'bib'); expect(api.request.mock.calls[1][0]).toMatchObject({ url: '/api/core/academic/imports', data: { entry_type: 'bibliography', idempotency_key: 'bib-key' } }); });
    it('rejects corrupt server data and propagates read failures', async () => { api.get.mockResolvedValue({ data: { can_write: true, data: { papers: [] } } }); await expect(loadPersistedPaperLibrary('shared')).rejects.toThrow('格式'); const error = new Error('database unavailable'); api.get.mockRejectedValue(error); await expect(loadPersistedPaperLibrary('shared')).rejects.toBe(error); });
});

it('keeps annotations, memberships and archival data through partial paper writes', () => {
    const data = libraryFixture();
    data.annotations = [{ id: 'a', paperId: data.papers[0].id, comment: 'Keep', color: 'yellow', createdAt: '' }];
    data.legacy = { original: 'preserved' };
    data.papers[0].collectionIds = ['collection'];
    const changed = { ...data.papers[0], revision: 2, status: 'read' as const };
    const result = mergeLibraryChanges(data, { data: { ...emptyLibrary(), papers: [changed] } });
    expect(result.annotations).toEqual(data.annotations);
    expect(result.legacy).toEqual(data.legacy);
    expect(result.papers[0].collectionIds).toEqual(['collection']);
});

it('migrates a browser-only legacy graph through the server without erasing its original copy', async () => {
    const legacy = { schemaVersion: 3, folders: [], papers: [{ id: 'old', title: 'Browser record', authors: 'Ada', year: 2024, venue: 'Journal', metadata: { identifiers: {} }, attachmentIds: [], noteIds: [], tags: [] }], attachments: [], notes: [], annotations: [{ id: 'a', paperId: 'old', comment: 'Keep' }] };
    const raw = JSON.stringify(legacy);
    localStorage.setItem('lazymind.paper-library.data.v3.shared', raw);
    api.get.mockResolvedValue({ data: { data: emptyLibrary(), can_write: true, paper_count: 0, pdf_attachment_count: 0, active: false } });
    api.post.mockImplementation(async (_url, input) => ({ data: { data: { ...input.data, papers: input.data.papers.map((paper: object) => ({ ...paper, revision: 1 })) }, can_write: true, paper_count: 1, pdf_attachment_count: 0, active: false } }));
    const preview = await loadPersistedPaperLibrary('shared');
    expect(api.post).not.toHaveBeenCalled();
    const id = preview.browserMigration!.id;
    await expect(loadPersistedPaperLibrary('shared', {id, stillCurrent: () => false})).rejects.toThrow('重新确认');
    await expect(loadPersistedPaperLibrary('shared', {id: 'stale', stillCurrent: () => true})).rejects.toThrow('重新确认');
    expect(api.post).not.toHaveBeenCalled();
    const result = await loadPersistedPaperLibrary('shared', {id, stillCurrent: () => true});
    expect(result.data.papers[0]?.metadata.title).toBe('Browser record');
    expect(result.data.annotations).toEqual(legacy.annotations);
    expect(api.post).toHaveBeenCalledOnce();
    expect(localStorage.getItem('lazymind.paper-library.data.v3.shared')).toBe(raw);
});

it('requests the archive only for complete backups and never falls back to a stale view', async () => {
    const { readLibraryBackup, readSavedPaperLibrary } = await import('./store');
    const data = libraryFixture();
    const saved = { data, can_write: false, paper_count: 1, pdf_attachment_count: 0, active: false };
    api.get.mockResolvedValue({ data: saved });
    await loadPersistedPaperLibrary('shared');
    await readSavedPaperLibrary('shared');
    const full = { ...data, legacy: { original: 'retained' } };
    api.get.mockResolvedValueOnce({ data: JSON.stringify({ ...saved, data: full }) });
    expect(await readLibraryBackup('shared')).toEqual(full);
    expect(api.get.mock.calls.map(([, options]) => options.params.include_archive)).toEqual([false, false, true]);
    api.get.mockRejectedValueOnce(new Error('offline'));
    await expect(readLibraryBackup('shared')).rejects.toThrow('offline');
});

describe('paper list revalidation', () => {
    it('reuses only the same immutable snapshot after a server recheck', async () => {
        const data = libraryFixture();
        const response = { status: 200, headers: { etag: 'W/"revision"' }, data: { data, can_write: true } };
        api.get.mockResolvedValueOnce(response);
        const saved = await loadPersistedPaperLibrary('shared');
        api.get.mockResolvedValueOnce({ status: 304, headers: response.headers });
        const current = await loadPersistedPaperLibrary('shared', undefined, saved.data);
        expect(api.get.mock.calls[1][1].headers['If-None-Match']).toBe(response.headers.etag);
        expect(current.data).toBe(saved.data);
        api.get.mockResolvedValueOnce({ ...response, data: { data: libraryFixture(), can_write: false } });
        expect((await loadPersistedPaperLibrary('shared', undefined, current.data)).canWrite).toBe(false);
        for (const [dataset, snapshot] of [['another', saved.data], ['shared', { ...saved.data }]] as const) {
            api.get.mockResolvedValueOnce({ status: 304, headers: response.headers });
            await expect(loadPersistedPaperLibrary(dataset, undefined, snapshot)).rejects.toThrow('重新加载');
            expect(api.get.mock.calls.at(-1)?.[1].headers?.['If-None-Match']).toBeUndefined();
        }
        api.get.mockRejectedValueOnce(new Error('permission revoked'));
        await expect(loadPersistedPaperLibrary('shared', undefined, saved.data)).rejects.toThrow('permission revoked');
    });
});

describe('on-demand paper library content', () => {
    const summary = () => ({ status: 200, headers: { etag: '"list"' }, data: {
        summary_only: true, can_write: true, data: { ...libraryFixture(), notes: [] },
    } });
    it('uses only a list validator for a list and rejects partial data on complete reads', async () => {
        const { readLibraryBackup, readSavedPaperLibrary } = await import('./store');
        const response = summary();
        api.get.mockResolvedValueOnce(response);
        const first = await loadPersistedPaperLibrary('shared', undefined, undefined, true);
        expect(first.summaryOnly).toBe(true);
        expect(api.get.mock.calls[0][1].params).toMatchObject({ summary_only: true, include_archive: false });
        api.get.mockResolvedValueOnce({ status: 304, headers: response.headers });
        expect(await loadPersistedPaperLibrary('shared', undefined, first.data, true)).toBe(first);
        expect(api.get.mock.calls[1][1].headers['If-None-Match']).toBe('"list"');
        api.get.mockResolvedValueOnce({ status: 304, headers: response.headers });
        await expect(loadPersistedPaperLibrary('shared', undefined, first.data)).rejects.toThrow('重新加载');
        expect(api.get.mock.calls[2][1].headers).toBeUndefined();
        api.get.mockResolvedValue(response);
        await expect(loadPersistedPaperLibrary('shared')).rejects.toThrow('完整');
        await expect(readSavedPaperLibrary('shared', undefined, 'pdf')).rejects.toThrow('完整');
        await expect(loadPersistedPaperLibrary('shared', {id: 'legacy', stillCurrent: () => true}, first.data, true)).rejects.toThrow('完整');
        expect(api.get.mock.calls.at(-1)?.[1].params.summary_only).toBeUndefined();
        api.get.mockResolvedValueOnce({data: JSON.stringify(response.data)});
        await expect(readLibraryBackup('shared')).rejects.toThrow('完整');
        api.request.mockResolvedValueOnce(response);
        await expect(patchLibraryPaper('shared', paperFixture(), {status: 'read'})).rejects.toThrow('不完整');
    });
    it('accepts legacy full responses, retries unsupported queries without a validator and never retries denied reads', async () => {
        const old = {status: 200, headers: {etag: '"full"'}, data: {can_write: false, data: libraryFixture()}};
        api.get.mockResolvedValueOnce(old);
        const full = await loadPersistedPaperLibrary('shared', undefined, undefined, true);
        expect(full.summaryOnly).toBeUndefined();
        api.get.mockRejectedValueOnce({response: {status: 400}}).mockResolvedValueOnce(old);
        expect(await loadPersistedPaperLibrary('shared', undefined, full.data, true)).toEqual(full);
        expect(api.get.mock.calls[1][1].headers).toBeUndefined();
        expect(api.get.mock.calls[2][1].params.summary_only).toBeUndefined();
        expect(api.get.mock.calls[2][1].headers).toBeUndefined();
        const denied = {response: {status: 403}};
        api.get.mockRejectedValueOnce(denied);
        await expect(loadPersistedPaperLibrary('shared', undefined, undefined, true)).rejects.toBe(denied);
        expect(api.get).toHaveBeenCalledTimes(4);
    });
});

it('reads only selected note sources and never treats a whole-library response as a selection', async () => {
    const { readPaperNotes } = await import('./store');
    const selection = libraryFixture({ papers: [paperFixture({ id: 'picked' })] });
    api.post.mockResolvedValue({ data: { dataset_id: 'shared', selection } });
    expect((await readPaperNotes('shared', ['picked'])).data).toBe(selection);
    expect(api.post).toHaveBeenCalledWith('/api/core/academic/library/notes:read',
        { paper_ids: ['picked'] }, expect.objectContaining({ params: { target_dataset_id: 'shared' } }));
    await expect(readPaperNotes('shared', [])).rejects.toThrow();
    await expect(readPaperNotes('shared', ['missing'])).rejects.toThrow();
    await expect(readPaperNotes('other', ['picked'])).rejects.toThrow();
    api.post.mockResolvedValue({ data: { data: selection, can_write: true } });
    await expect(readPaperNotes('shared', ['picked'])).rejects.toThrow();
    expect(api.get).not.toHaveBeenCalled();
});
