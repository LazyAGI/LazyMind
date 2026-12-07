// Older expansion records store provider and parser diagnostics as free text.
export function fulltextFailureKey(reason: string) {
    if (/标识与目标论文冲突|题录尚未匹配|补充文件或幻灯片/.test(reason)) return 'paperTasks.fulltextFailure.identity';
    if (/解析|乱码|parser|yielded no full text/i.test(reason)) return 'paperTasks.fulltextFailure.parse';
    if (/\b(401|403)\b|forbidden|access denied|限制访问/i.test(reason)) return 'paperTasks.fulltextFailure.restricted';
    if (/\b429\b|rate.limit|too many requests/i.test(reason)) return 'paperTasks.fulltextFailure.rateLimit';
    if (/\b404\b|no registered PDF|not found/i.test(reason)) return 'paperTasks.fulltextFailure.missing';
    if (/timed?\s*out|timeout|deadline|connection|\b5\d\d\b/i.test(reason)) return 'paperTasks.fulltextFailure.connection';
    return 'paperTasks.fulltextFailure.unknown';
}
