import { afterEach, expect, it, vi } from 'vitest';
import { copySavedCitation } from './copyCitation';

afterEach(() => vi.unstubAllGlobals());

it('starts the clipboard write during the click while the saved citation is loading', async () => {
    const write = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { clipboard: { write } });
    vi.stubGlobal('ClipboardItem', class {
        constructor(public data: Record<string, Promise<Blob>>) {}
    });
    let resolve!: (value: string) => void;
    const text = new Promise<string>(done => { resolve = done; });
    const copied = copySavedCitation(text, 'Copy failed');
    expect(write).toHaveBeenCalledOnce();
    resolve('Updated citation');
    await copied;
    expect((await write.mock.calls[0][0][0].data['text/plain']).size).toBe('Updated citation'.length);
});

it('reports failure when the browser rejects both clipboard writes', async () => {
    vi.stubGlobal('navigator', { clipboard: { writeText: vi.fn().mockRejectedValue(new Error()) } });
    await expect(copySavedCitation(Promise.resolve('Citation'), 'Copy failed')).rejects.toThrow('Copy failed');
    expect(document.querySelector('textarea')).toBeNull();
});
