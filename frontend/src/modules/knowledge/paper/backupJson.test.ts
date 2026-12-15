import axios from 'axios';
import { expect, it, vi } from 'vitest';
import { parseBackupJson } from './backupJson';
import { librarySnapshotBody, parseLibraryBackup, prepareLibraryRestore, serializeLibraryBackup } from './libraryBackup';
import { readLibraryBackup } from './store';

const api = vi.hoisted(() => ({ get: vi.fn() }));
vi.mock('@/components/request', () => ({ BASE_URL: '', axiosInstance: api }));

const full = '{"schemaVersion":4,"folders":[],"papers":[],"attachments":[],"notes":[],"legacy":{"original":9007199254740993},"future":{"negative":-9223372036854775808,"values":[9007199254740991,18446744073709551615],"text":"9007199254740993"}}';

it('retains large integer tokens through the full response, backup file and Axios restore body', async () => {
    api.get.mockResolvedValueOnce({ data: '{"can_write":true,"data":' + full + '}' });
    const data = await readLibraryBackup('papers');
    expect(api.get).toHaveBeenCalledWith('/api/core/academic/library', expect.objectContaining({ responseType: 'text' }));
    const file = serializeLibraryBackup(data, 'papers');
    expect(file).toContain('"original": 9007199254740993');
    const parsed = parseLibraryBackup(file);
    const restored = prepareLibraryRestore(parsed, 'papers', true, 'key');
    const body = librarySnapshotBody(restored, 'library-backup', 'key');
    const request = await axios.post('/local-test', body, {
        adapter: async config => ({ data: config.data, status: 200, statusText: 'OK', config, headers: {} }),
        responseType: 'text',
    });
    expect(request.data).toBe(JSON.stringify(body));
    expect(request.data.match(/"original":9007199254740993/g)).toHaveLength(2);
    expect(request.data).toContain('"negative":-9223372036854775808');
    expect(request.data).toContain('"values":[9007199254740991,18446744073709551615]');
    expect(request.data).toContain('"text":"9007199254740993"');
});

it('fails closed on a previously rounded response', async () => {
    api.get.mockResolvedValueOnce({ data: { can_write: true, data: JSON.parse(full) } });
    await expect(readLibraryBackup('papers')).rejects.toThrow('未收到备份原文');
});

it('rejects unsafe numeric IDs when the engine lacks raw JSON support, leaving ordinary data usable', () => {
    vi.stubGlobal('JSON', { parse: JSON.parse, stringify: JSON.stringify });
    try {
        expect(() => parseBackupJson(full)).toThrow('大整数');
        expect(parseBackupJson('{"page":5,"ratio":0.1,"id":"9007199254740993"}')).toEqual({ page: 5, ratio: 0.1, id: '9007199254740993' });
    } finally {
        vi.unstubAllGlobals();
    }
});
