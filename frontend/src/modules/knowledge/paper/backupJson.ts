// JSON.parse supplies the original numeric token in modern desktop engines.
// Axios deep-copies plain objects, stripping the internal brand of JSON.rawJSON.
// Keep the token in a non-plain value until JSON.stringify writes the request.
class PreservedNumber {
    constructor(private readonly token: unknown) {}
    toJSON() {
        return this.token;
    }
}

export function parseBackupJson(text: string) {
    if (typeof text !== 'string') throw new Error('未收到备份原文，无法确认数据精度');
    const { rawJSON } = JSON as JSON & { rawJSON?: (source: string) => unknown };
    return JSON.parse(text, (_key: string, value: unknown, context?: { source?: string }) => {
        if (typeof value !== 'number' || Math.abs(value) <= Number.MAX_SAFE_INTEGER) return value;
        if (!context?.source || typeof rawJSON !== 'function') {
            throw new Error('当前浏览器无法精确保留备份中的大整数，请升级浏览器后重试。原始备份未修改。');
        }
        return new PreservedNumber(rawJSON(context.source));
    });
}
