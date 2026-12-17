import type { Attachment } from './libraryModel';
import type { PaperRecord } from './model';

// Only parse a whole identifier. A version in a filename, title, citation,
// repository URL or arbitrary DOI suffix is not evidence for this record.
const identifier = /^(?:https?:\/\/(?:www\.|export\.)?arxiv\.org\/(?:abs|pdf|html)\/|arxiv:\s*|(?:(?:https?:\/\/(?:dx\.)?doi\.org\/|doi:\s*))?10\.48550\/arxiv\.)?((?:\d{4}\.\d{4,5}|[a-z][a-z.-]*\/\d{7}))(v[1-9]\d{0,14})?(?:\.pdf)?(?:[?#].*)?$/i;

export function arxivReference(value?: string) {
    const match = typeof value === 'string' && value.trim().match(identifier);
    return match ? { base: match[1].toLowerCase(), version: match[2]?.toLowerCase() } : undefined;
}

export function paperReference(item: PaperRecord) {
    const { arxiv, doi } = item.metadata.identifiers;
    const fromId = arxivReference(arxiv);
    const fromDoi = doi && /10\.48550\/arxiv\./i.test(doi) ? arxivReference(doi) : undefined;
    const base = (fromId || fromDoi)?.base;
    if (!base) return;
    const saved = /^v[1-9]\d{0,14}$/i.test(item.arxivVersion || '') ? item.arxivVersion?.toLowerCase() : undefined;
    const versions = new Set([fromId?.version, fromDoi?.version, saved].filter(Boolean));
    const conflict = !!item.associationConflict || versions.size > 1 || !!(fromDoi && fromDoi.base !== base);
    return { base, version: !conflict && (fromId?.version || fromDoi?.version || saved) || undefined, conflict };
}

// Bibliography and attachment have separate lifetimes. Use only a primary
// explicitly bound to this paper. Never transfer a secondary file’s edition.
export function primaryReference(item: PaperRecord, attachment?: Attachment) {
    if (!attachment?.isPrimary || attachment.kind !== 'pdf' || !attachment.contentRef || attachment.available === false ||
        attachment.paperId !== item.id || !item.attachmentIds.includes(attachment.id)) return;
    const ref = paperReference(item);
    if (!ref || ref.conflict) return;
    const state = attachment.academicState;
    if (state && (state.document_id !== attachment.contentRef || state.kind === 'other' ||
        state.paper_id && state.paper_id !== item.academicWorkId)) return;
    const link = /^https?:\/\//i.test(attachment.sourceUrl || '') ? arxivReference(attachment.sourceUrl) : undefined;
    if (link && link.base !== ref.base) return;
    const version = attachment.sourceVersion?.toLowerCase() || link?.version;
    if (!version || !/^v[1-9]\d{0,14}$/.test(version) || link?.version && link.version !== version) return;
    if (!link && !(attachment.sourceProvider === 'arxiv' ||
        attachment.sourceProvider === 'upload' && ref.version === version)) return;
    return ref.base + version;
}

export function citationArxiv(item: PaperRecord) {
    const ref = paperReference(item);
    if (!ref) return item.metadata.identifiers.arxiv;
    return ref.base + (ref.version || '');
}

export function preprintOnly(item: PaperRecord) {
    const doi = item.metadata.identifiers.doi;
    return !!paperReference(item) && (!doi || !!arxivReference(doi)) &&
        /^(?:arxiv\b.*|未标注|待补全)?$/i.test(item.metadata.venue?.trim() || '');
}

export function citationVenue(item: PaperRecord) {
    return preprintOnly(item) && /^(?:未标注|待补全)?$/.test(item.metadata.venue?.trim() || '') ? 'arXiv' : item.metadata.venue;
}

export function validBibKey(value: unknown): value is string {
    return typeof value === 'string' && /^[a-z0-9][a-z0-9.:+_/-]*$/i.test(value);
}

// Preserve a safe author-supplied key when possible. Collision resolution is
// independent of the current sort order. Never put raw user text in a key.
export function bibKeys(papers: PaperRecord[]) {
    const used = new Set<string>();
    const result: string[] = [];
    const ordered = papers.map((item, index) => ({ item, index })).sort((a, b) =>
        a.item.id < b.item.id ? -1 : a.item.id > b.item.id ? 1 : 0);
    const reserve = (key: string) => {
        if (used.has(key.toLowerCase())) return false;
        used.add(key.toLowerCase());
        return true;
    };
    for (const { item, index } of ordered) {
        const keys = item.metadata.citationKeys;
        if (!Array.isArray(keys)) continue;
        const key = keys.find(value => validBibKey(value) && reserve(value));
        if (key) result[index] = key;
    }
    for (const { item, index } of ordered) {
        if (result[index]) continue;
        const raw = item.id.replace(/[^a-z0-9.-]/gi, '-');
        const base = 'paper-' + raw;
        let key = base;
        for (let i = 2; !reserve(key); i++) key = base + '-' + i;
        result[index] = key;
    }
    return result;
}

// Export a read-only projection. The paper record may still carry its first
// imported edition after a different original was made primary.
export function citationRecord(item: PaperRecord, primary?: Attachment): PaperRecord {
    const ref = paperReference(item);
    if (!primary || !ref) return item;
    const verified = primaryReference(item, primary);
    if (!verified && !ref.version) return item;
    return { ...item, arxivVersion: verified?.slice(ref.base.length),
        metadata: { ...item.metadata, identifiers: { ...item.metadata.identifiers, arxiv: ref.base } } };
}
