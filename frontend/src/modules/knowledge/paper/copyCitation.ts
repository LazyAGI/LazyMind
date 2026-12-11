// Register the write during the click. WebKit can end user activation before the
// request for the current bibliography finishes.
export async function copySavedCitation(text: Promise<string>, failure: string) {
    const clipboard = navigator.clipboard;
    if (clipboard?.write && typeof ClipboardItem !== 'undefined') {
        const blob = text.then(value => new Blob([value], { type: 'text/plain' }));
        try {
            const item = new ClipboardItem({ 'text/plain': blob });
            await Promise.all([blob, clipboard.write([item])]);
            return;
        } catch {
            // Preserve validation and request errors from the bibliography.
            await blob;
        }
    }
    const value = await text;
    if (clipboard?.writeText) {
        try {
            await clipboard.writeText(value);
            return;
        } catch { /* Try selection-based copy on older browsers. */ }
    }
    const area = document.createElement('textarea');
    area.value = value;
    area.readOnly = true;
    document.body.appendChild(area);
    try {
        area.select();
        if (!document.execCommand?.('copy')) throw new Error(failure);
    } finally {
        area.remove();
    }
}
