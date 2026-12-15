import { conferencePaper, displayName, publication, type Publication } from './publication.ts';
import { arxivReference, bibKeys, citationArxiv, citationVenue, paperReference, preprintOnly, primaryReference } from './paperVersion.ts';
import { v4 as uuidv4 } from 'uuid';
export type ReadingStatus = "unread" | "reading" | "read";
export type LibraryView = "all" | "important" | "incomplete" | "directory";
export type ImportSource = "local" | "zotero" | "google_scholar" | "semantic_scholar" | "doi" | "arxiv" | "web" | "unknown";
export type PaperImportMethod = "upload" | "link" | "bibliography" | "expansion" | "references" | "conversation";
export type ParseState = "ready" | "parsing" | "failed" | "unknown" | "not_requested" | "queued";
export type CitationStyle = "gbt" | "apa" | "mla";
export const paperSourceVersionLabels: Record<string, string> = { submittedVersion: '投稿稿', acceptedVersion: '录用稿', publishedVersion: '出版稿' };
export interface PaperFolder {
    revision?: number;
    id: string;
    name: string;
    parentId?: string | null;
    zoteroSources?: string[];
}
export interface PaperMetadata {
    citationKeys?: string[];
    bibtex?: Publication;
    title: string;
    authors: string[];
    titleSource?: 'filename' | 'pdf' | 'manual';
    authorsSource?: 'missing' | 'pdf' | 'manual';
    venue: string;
    year: number;
    abstract?: string;
    identifiers: {
        doi?: string;
        arxiv?: string;
        pmid?: string;
        isbn?: string;
    };
    confidence?: Partial<Record<'title' | 'authors' | 'venue' | 'year' | 'abstract', number>>;
    citationCount?: number;
}
export interface PaperRecord {
    id: string;
    revision: number;
    academicWorkId?: string;
    metadata: PaperMetadata;
    folderId: string | null;
    status: ReadingStatus;
    important: boolean;
    tags: string[];
    source: ImportSource;
    importMethod?: PaperImportMethod;
    parse: ParseState;
    arxivVersion?: string;
    sourceUrl?: string;
    processingError?: string;
    incomplete?: boolean;
    associationConflict?: string;
    attachmentIds: string[];
    noteIds: string[];
    collectionIds?: string[];
    annotationIds?: string[];
    relatedPaperIds?: string[];
    zoteroSources?: string[];
}
export function parseAuthorInput(value: string | string[]): string[] {
    const authors = Array.isArray(value) ? value : value.split(/[、;；\n]+/);
    return authors.map(name => name.trim()).filter(name => /[\p{L}\p{N}]/u.test(name));
}
export function createPaperRecord(metadata: Partial<PaperMetadata> & {
    title: string;
}, fields: Partial<Omit<PaperRecord, 'metadata'>> = {}): PaperRecord {
    return { id: uuidv4(), revision: 0, folderId: null, status: 'unread', important: false, tags: [], source: 'unknown', parse: 'unknown', attachmentIds: [], noteIds: [], ...fields,
        metadata: { venue: '', year: 0, ...metadata, authors: parseAuthorInput(metadata.authors || []), identifiers: { ...metadata.identifiers } } };
}
export function descendantFolderIds(folders: PaperFolder[], parentId: string): Set<string> {
    const ids = new Set([parentId]);
    const children = new Map<string, string[]>();
    for (const folder of folders)
        if (folder.parentId)
            children.set(folder.parentId, [...(children.get(folder.parentId) || []), folder.id]);
    const pending = [parentId];
    while (pending.length)
        for (const child of children.get(pending.pop()!) || [])
            if (!ids.has(child)) {
                ids.add(child);
                pending.push(child);
            }
    return ids;
}
export function paperFolderPath(folders: PaperFolder[], folderId?: string | null): string {
    const parts: string[] = [];
    const seen = new Set<string>();
    const byId = new Map(folders.map(folder => [folder.id, folder]));
    while (folderId && !seen.has(folderId)) {
        seen.add(folderId);
        const folder = byId.get(folderId);
        if (!folder)
            break;
        parts.unshift(folder.name);
        folderId = folder.parentId;
    }
    return parts.join(' / ');
}
export interface PaperLibraryData {
    collectionTags?: string[];
    folders: PaperFolder[];
    papers: PaperRecord[];
    attachments: import('./libraryModel').Attachment[];
    notes: import('./libraryModel').Note[];
    collections?: import('./libraryModel').Collection[];
    annotations?: import('./libraryModel').Annotation[];
    relations?: import('./libraryModel').PaperRelation[];
    mergeSnapshots?: unknown[];
    migrationSnapshots?: unknown[];
    hiddenArxivPapers?: PaperRecord[];
    legacy?: unknown;
    backupDatasetId?: string;
}
export interface ImportPlan {
    fresh: PaperRecord[];
    skipped: PaperRecord[];
}
const doiPattern = /10\.\d{4,9}\/[-._;()/:A-Z0-9]+/i;
const arxivPattern = /(?:arxiv(?:\.org)?\/(?:abs|pdf)\/|arxiv[.:]\s*)?((?:\d{4}\.\d{4,5}|[a-z-]+\/\d{7})(?:v\d+)?)/i;
export const sourceLabel: Record<ImportSource, string> = {
    local: "本地",
    zotero: "Zotero",
    google_scholar: "Google Scholar",
    semantic_scholar: "Semantic Scholar",
    doi: "DOI",
    arxiv: "arXiv",
    web: "网站",
    unknown: "未记录",
};
export const importMethodLabel: Record<PaperImportMethod, string> = {
    upload: "上传 PDF", link: "链接导入", bibliography: "题录导入", expansion: "扩展导入", references: "参考文献导入", conversation: "对话来源导入",
};
export const paperSourceProviderLabels: Record<string, string> = { arxiv: 'arXiv', upload: '本地文件', local: '本地 PDF', web: '网页', doi: 'DOI', openalex: 'OpenAlex', crossref: 'Crossref', unpaywall: 'Unpaywall', sciverse: 'SciVerse' };
export function paperImportMethodName(method?: PaperImportMethod): string {
    return method ? importMethodLabel[method] || '未记录' : '未记录';
}
export function safePaperUrl(value?: string): string | undefined {
    if (!value)
        return undefined;
    try {
        const url = new URL(value);
        return ['http:', 'https:'].includes(url.protocol) && !url.username && !url.password ? url.href : undefined;
    }
    catch {
        return undefined;
    }
}
export const statusLabel: Record<ReadingStatus, string> = {
    unread: "未读",
    reading: "阅读中",
    read: "已读",
};
export const citationLabel: Record<CitationStyle, string> = {
    gbt: "国标",
    apa: "APA",
    mla: "MLA",
};
export function papersInView(data: PaperLibraryData, folderId: string | null) {
    if (!folderId)
        return data.papers;
    const ids = descendantFolderIds(data.folders, folderId);
    return data.papers.filter(item => paperBelongsToFolders(item, ids));
}
export function paperBelongsToFolders(paper: PaperRecord, ids: Set<string>): boolean {
    return (!!paper.folderId && ids.has(paper.folderId)) || !!paper.collectionIds?.some(id => ids.has(id));
}
export function filterLibraryView(items: PaperRecord[], view: LibraryView) {
    if (view === "important")
        return items.filter((item) => item.important);
    if (view === "incomplete")
        return items.filter((item) => item.incomplete || item.parse === "failed");
    return items;
}
export function normalizeTitle(value: string) {
    return value.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, " ").trim();
}
export function normalizeDoi(value: string) {
    const stripped = value.trim().toLowerCase()
        .replace(/^https?:\/\/(dx\.)?doi\.org\//, "")
        .replace(/^doi:/, "");
    const match = stripped.match(doiPattern);
    return (match ? match[0] : stripped).replace(/[.,;)\]]+$/g, "").replace(/(\/arxiv\.\d{4}\.\d{4,5})v\d+$/i, "$1");
}
export function normalizeArxiv(value: string) {
    const compact = value.trim().replace(/\s/g, "").replace(/\.pdf$/i, "");
    const match = compact.match(arxivPattern);
    if (!match?.[1])
        return "";
    return match[1].toLowerCase().replace(/v\d+$/, "");
}
export function identifiersInText(text: string) {
    const doi = text.match(doiPattern)?.[0];
    const arxiv = text.match(/(?:arxiv(?:\.org)?\/(?:abs|pdf)\/|arxiv[.:]\s*)((?:\d{4}\.\d{4,5}|[a-z-]+\/\d{7})(v\d+)?)/i);
    const year = Number(text.match(/\b(?:19|20)\d{2}\b/)?.[0] || 0);
    return {
        doi: doi ? normalizeDoi(doi) : undefined,
        arxiv: arxiv?.[1] ? normalizeArxiv(arxiv[1]) : undefined,
        arxivVersion: arxiv?.[2]?.toLowerCase(),
        year: year || undefined,
    };
}
export function classifyIdentifier(raw: string): {
    kind: "doi" | "arxiv";
    value: string;
} | null {
    const doi = normalizeDoi(raw);
    if (doiPattern.test(doi))
        return { kind: "doi", value: doi };
    const arxiv = normalizeArxiv(raw);
    if (arxiv)
        return { kind: "arxiv", value: arxiv };
    return null;
}
export function duplicateOf(existing: PaperRecord[], item: PaperRecord) {
    const doi = normalizeDoi(item.metadata.identifiers.doi || ''), arxiv = normalizeArxiv(item.metadata.identifiers.arxiv || '');
    return existing.find(paper => {
        const otherDoi = normalizeDoi(paper.metadata.identifiers.doi || ''), otherArxiv = normalizeArxiv(paper.metadata.identifiers.arxiv || '');
        if (arxiv && otherArxiv)
            return arxiv === otherArxiv;
        if (doi && otherDoi)
            return doi === otherDoi;
        return !!item.academicWorkId && item.academicWorkId === paper.academicWorkId;
    });
}
export function planImport(existing: PaperRecord[], incoming: PaperRecord[]): ImportPlan {
    const fresh: PaperRecord[] = [];
    const skipped: PaperRecord[] = [];
    incoming.forEach((item) => {
        const hit = duplicateOf([...existing, ...fresh], item);
        if (hit)
            skipped.push(hit);
        else
            fresh.push(item);
    });
    return { fresh, skipped };
}
function searchText(value: string) {
    return value.normalize('NFKC').toLowerCase().replace(/[‐‑‒–—−]/g, '-').replace(/\s+/g, ' ');
}

// Build once per bibliography snapshot. Keep identifiers separate so that a
// pasted link cannot match a different paper with a longer identifier.
const arxivSearchPattern = /^(?:https?:\/\/(?:www\.)?arxiv\.org\/(?:abs|pdf|html)\/|arxiv:|10\.48550\/arxiv\.)?((?:\d{4}\.\d{4,5}|[a-z-]+\/\d{7}))(?:v\d+)?(?:\.pdf)?(?:[?#].*)?$/;

type PrimaryMap = ReadonlyMap<string, { primary?: PaperLibraryData['attachments'][number] }>;
function paperSearchEntry(item: PaperRecord, materials?: PrimaryMap) {
    const { metadata: m, tags } = item;
    const ref = paperReference(item);
    const primary = materials?.get(item.id)?.primary;
    const doi = normalizeDoi(m.identifiers.doi || '');
    return {
        compactTitle: searchText(m.title).replace(/([a-z])[- ]+(?=\d)/g, '$1'),
        text: searchText([m.title, ...m.authors, m.venue, m.year || '', ...tags,
            ...(Array.isArray(m.citationKeys) ? m.citationKeys : []), ...Object.values(m.identifiers)].join(' ')),
        doi,
        arxiv: ref?.base || normalizeArxiv(m.identifiers.arxiv || '') || doi.match(arxivSearchPattern)?.[1],
        // Clicking a title opens the primary; don't equate it with another edition.
        edition: primary ? primaryReference(item, primary) : ref?.version ? ref.base + ref.version : undefined,
    };
}

type SearchEntry = ReturnType<typeof paperSearchEntry>;
function searchTerm(token: string) {
    const doi = /^(?:https?:\/\/(?:dx\.)?doi\.org\/|doi:)?10\.\d{4,9}\//.test(token) ? normalizeDoi(token) : '';
    const ref = arxivReference(token);
    const arxiv = ref?.base || (doi || token).match(arxivSearchPattern)?.[1];
    // A standalone version or year must not match a digit buried in an identifier.
    const number = /^\d+$/.test(token) ? new RegExp(`(?:^|[^a-z0-9.])${token}(?![a-z0-9]|[.]\\d)`) : null;
    const version = /^[a-z]+-?\d+$/.test(token) ? new RegExp(`${token.replace('-', '')}(?![0-9])`) : null;
    return {
        term: token,
        identifier: !!(arxiv || doi),
        arxiv,
        versionBase: ref?.version ? ref.base : undefined,
        matches: (entry: SearchEntry) => ref?.version ? entry.edition === ref.base + ref.version : arxiv ? entry.arxiv === arxiv : doi ? entry.doi === doi :
            number ? number.test(entry.text) : version ? version.test(entry.compactTitle) ||
                entry.text.split(/\s+/).includes(token) : entry.text.includes(token),
    };
}

export type PaperMatch = {
    source: 'abstract' | 'noteTitle' | 'noteContent' | 'noteQuote';
    noteId?: string;
    term: string;
};

interface SearchField {
    source: PaperMatch['source'];
    noteId?: string;
    text: string;
    normalized: string;
}

// Keep exact identifier lookups authoritative even when a note cites another paper.
export function indexPaperQuery(items: PaperRecord[], notes?: PaperLibraryData['notes'], materials?: PrimaryMap) {
    const entries = items.map(item => paperSearchEntry(item, materials));
    const fields = new Map<string, SearchField[]>();
    if (notes) {
        const byId = new Map(notes.map(note => [note.id, note]));
        for (const paper of items) {
            const sources: SearchField[] = [];
            const add = (source: SearchField['source'], text?: string, noteId?: string) => {
                if (typeof text === "string" && text) sources.push({ source, text, normalized: searchText(text), noteId });
            };
            add('abstract', paper.metadata.abstract);
            for (const id of paper.noteIds) {
                const note = byId.get(id);
                if (note?.paperId !== paper.id) continue;
                add('noteTitle', note.title, id);
                add('noteContent', note.content, id);
                add('noteQuote', note.source?.quote, id);
            }
            if (sources.length) fields.set(paper.id, sources);
        }
    }
    return (keyword: string) => {
        const query = searchText(keyword).trim().replace(/(^|\s)(doi|arxiv):\s+/g, '$1$2:');
        // Keep quoted phrases intact, including a line break copied from a PDF.
        // An unfinished quote still lets the reader see results while typing.
        const tokens = Array.from(query.matchAll(/"([^"]*)"?|“([^”]*)”?|([^\s"“”]+)/g),
            m => (m[1] ?? m[2] ?? m[3]).trim()).filter(Boolean);
        const terms = [...new Set(tokens)].map(searchTerm);
        const papers = !terms.length ? items : items.filter((paper, i) => terms.every(({ matches, term, identifier }) =>
            matches(entries[i]) || (!identifier && fields.get(paper.id)?.some(field => field.normalized.includes(term)))));
        // Build excerpts only for the visible page. Show each distinct source
        // needed for a mixed query without listing every repeated occurrence.
        const excerpts = (paper: PaperRecord) => {
            const hits = new Map<string, { match: PaperMatch; text: string }>();
            const sources = fields.get(paper.id);
            if (sources) {
                const entry = paperSearchEntry(paper, materials);
                const missing = terms.filter(token => !token.matches(entry));
                // A short conjunction should not hide the technical term that
                // led a reader here. Prefer the whole excerpt when contiguous.
                const wanted = missing.length ? missing : terms;
                const ordered = [...wanted];
                const phrase = wanted.map(t => t.term).join(' ');
                if (wanted.length > 1 && !wanted.some(t => t.identifier)) ordered.unshift(searchTerm(phrase));
                for (const { term, identifier } of ordered) {
                    if (identifier) continue;
                    for (const { source, noteId, text, normalized } of sources) {
                        if (!normalized.includes(term)) continue;
                        const key = JSON.stringify([noteId, source === 'noteQuote']);
                        if ((hits.get(key)?.match.term.length ?? 0) >= term.length) continue;
                        hits.set(key, { match: { source, noteId, term }, text });
                    }
                }
            }
            return [...hits.values()];
        };
        const allVersions = terms.some(term => term.versionBase)
            ? terms.map(t => t.versionBase || (/\s/.test(t.term) ? '"' + t.term + '"' : t.term)).join(' ') : undefined;
        return { papers, excerpts, allVersions, showEdition: terms.some(t => !!t.arxiv) };
    };
}

export function indexPaperSearch(items: PaperRecord[]) {
    const search = indexPaperQuery(items);
    return (keyword: string) => search(keyword).papers;
}

// Fold for matching but always display original spelling. NFKC can change the
// number of UTF-16 units, e.g. the ligature ﬁ in extracted academic text.
export function paperMatchText(text: string, term: string, preview = false) {
    const normalized = searchText(text);
    let start = normalized.indexOf(term);
    if (start < 0) return null;
    let end = start + term.length;
    if (searchText(text.slice(start, end)) !== term) {
        const offset = (target: number) => {
            let lo = 0, hi = text.length;
            while (lo < hi) {
                const mid = (lo + hi) >>> 1;
                if (searchText(text.slice(0, mid)).length < target) lo = mid + 1;
                else hi = mid;
            }
            return lo;
        };
        end = offset(end);
        start = Math.min(offset(start), end - 1);
    }
    const left = preview ? Math.max(0, start - 28) : 0;
    const right = preview ? Math.min(text.length, end + 52) : text.length;
    return {
        before: (left ? '…' : '') + text.slice(left, start),
        hit: text.slice(start, end),
        after: text.slice(end, right) + (right < text.length ? '…' : ''),
    };
}

export function filterPapers(items: PaperRecord[], keyword = '') {
    return indexPaperSearch(items)(keyword);
}
export function isUserPaperTag(tag: string): boolean {
    return !!tag.trim() && tag !== 'paper' && !tag.startsWith('arxiv:');
}
export function getPaperTags(tags: string[]): string[] {
    return [...new Set(tags.filter(isUserPaperTag))];
}
export const paperTagOrder = new Intl.Collator('zh-CN', { numeric: true });
export function venueName(item: PaperRecord) {
    const venue = (item.metadata.venue || "").trim();
    return venue.replace(new RegExp(`[,\\s]*${item.metadata.year}$`), "").trim() || venue;
}
export function requireCitationFields(papers: PaperRecord[], language: 'zh' | 'en' = 'zh') {
    const issues: string[] = [];
    for (const item of papers) {
        const { metadata, id } = item;
        const fields: string[] = [];
        if (!metadata.title.trim()) fields.push(language === 'zh' ? '题名' : 'title');
        if (!metadata.authors.length || metadata.authors.some(author => !author.trim() || /^(?:佚名|待补全|CNKI|中国知网)$/i.test(author.trim()))) {
            fields.push(language === 'zh' ? '作者' : 'authors');
        }
        if (!metadata.year) fields.push(language === 'zh' ? '发表年份' : 'year');
        if (!citationVenue(item)?.trim() || /^(未标注|待补全)$/.test(citationVenue(item).trim())) fields.push(language === 'zh' ? '期刊／会议' : 'publication');
        if (fields.length) issues.push(language === 'zh'
            ? `《${metadata.title || id}》缺少${fields.join('、')}`
            : `${metadata.title || id} is missing ${fields.join(', ')}`);
    }
    if (issues.length) throw new Error(issues.join('；'));
}
export function formatCitation(item: PaperRecord, style: CitationStyle) {
    requireCitationFields([item]);
    const authors = item.metadata.authors.join("、");
    const title = item.metadata.title;
    const preprint = preprintOnly(item);
    const venue = preprint ? citationVenue(item) : venueName(item);
    const reference = paperReference(item);
    const doi = item.metadata.identifiers.doi;
    const suffix = doi && !arxivReference(doi) ? ' https://doi.org/' + normalizeDoi(doi) :
        reference ? ' https://arxiv.org/abs/' + citationArxiv(item) : '';
    if (style === "gbt")
        return `${authors}. ${title}[${conferencePaper(item.metadata.bibtex) ? "C" : preprint ? "EB/OL" : "J"}]. ${venue}, ${item.metadata.year}.${suffix}`;
    if (style === "apa")
        return `${authors} (${item.metadata.year}). ${title}. ${venue}.${suffix}`;
    return `${authors}. "${title}." ${venue}, ${item.metadata.year}.${suffix}`;
}
export function paperLink(item: PaperRecord) {
    if (item.metadata.identifiers.doi && !arxivReference(item.metadata.identifiers.doi))
        return `https://doi.org/${normalizeDoi(item.metadata.identifiers.doi)}`;
    if (paperReference(item))
        return `https://arxiv.org/abs/${citationArxiv(item)}`;
    return null;
}
export function movePapers(papers: PaperRecord[], ids: string[], folderId: string | null) {
    const wanted = new Set(ids);
    return papers.map((item) => wanted.has(item.id) ? { ...item, folderId } : item);
}
export interface PaperEdits {
    abstract?: string;
    title: string;
    authors: string;
    venue: string;
    year: number;
    doi?: string;
    arxiv?: string;
    tags: string[];
}
export function applyPaperEdits(item: PaperRecord, edits: PaperEdits): PaperRecord {
    const title = edits.title.trim();
    const doi = edits.doi?.trim() ? normalizeDoi(edits.doi) : undefined;
    const arxiv = edits.arxiv?.trim() ? normalizeArxiv(edits.arxiv) : undefined;
    const metadata = {
        ...item.metadata,
        title: title || item.metadata.title,
        abstract: edits.abstract === undefined ? item.metadata.abstract : edits.abstract.trim() || undefined,
        authors: parseAuthorInput(edits.authors),
        venue: edits.venue.trim(),
        year: Number.isFinite(edits.year) && edits.year > 0 ? Math.trunc(edits.year) : 0,
        identifiers: { ...item.metadata.identifiers, doi, arxiv }
    };
    return {
        ...item,
        tags: edits.tags.map(tag => tag.trim()).filter(Boolean),
        incomplete: !metadata.title || !metadata.authors.length ||
            (item.importMethod === 'upload' && !(metadata.venue && metadata.year && metadata.abstract)),
        metadata,
    };
}
function bibRecords(text: string): Map<string, string>[] {
    const records: Map<string, string>[] = [];
    let cursor = 0;
    const fail = () => new Error(`BibTeX 第 ${records.length + 1} 条格式错误，请检查括号、引号和字段`);
    const whitespace = () => {
        while (cursor < text.length) {
            if (/\s/.test(text[cursor]))
                cursor += 1;
            else if (text[cursor] === "%") {
                while (cursor < text.length && text[cursor] !== "\n")
                    cursor += 1;
            }
            else
                break;
        }
    };
    while (cursor < text.length) {
        whitespace();
        if (cursor === text.length)
            break;
        const start = text.slice(cursor).match(/^@(\w+)\s*([({])/);
        if (!start)
            throw fail();
        cursor += start[0].length;
        const close = start[2] === "{" ? "}" : ")";
        if (start[1].toLowerCase() === "comment") {
            let depth = 1;
            while (cursor < text.length && depth) {
                const char = text[cursor++];
                if (char === "\\") {
                    cursor += 1;
                    continue;
                }
                if (char === start[2])
                    depth += 1;
                if (char === close)
                    depth -= 1;
            }
            if (depth)
                throw fail();
            continue;
        }
        if (/^(string|preamble)$/i.test(start[1])) {
            throw new Error(`BibTeX 暂不支持 @${start[1]} 声明，请导出完整的文献题录`);
        }
        const key = text.slice(cursor).match(/^[^\s,{}()]+\s*,/);
        if (!key)
            throw fail();
        cursor += key[0].length;
        const fields = new Map<string, string>();
        while (true) {
            whitespace();
            if (text[cursor] === close) {
                cursor += 1;
                break;
            }
            const field = text.slice(cursor).match(/^([\w-]+)\s*=\s*/);
            if (!field)
                throw fail();
            cursor += field[0].length;
            let value = "";
            const delimiter = text[cursor];
            if (delimiter === "{" || delimiter === '"') {
                cursor += 1;
                let depth = 1;
                while (cursor < text.length && depth) {
                    const char = text[cursor++];
                    if (char === "\\") {
                        value += char + (text[cursor++] || "");
                        continue;
                    }
                    if (delimiter === "{" && char === "{")
                        depth += 1;
                    if ((delimiter === "{" && char === "}") || (delimiter === '"' && char === '"'))
                        depth -= 1;
                    if (depth)
                        value += char;
                }
                if (depth)
                    throw fail();
            }
            else {
                const token = text.slice(cursor).match(/^(?:\d+|jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)\b/i);
                if (!token)
                    throw fail();
                value = token[0];
                cursor += value.length;
            }
            fields.set(field[1].toLowerCase(), value.replace(/\s+/g, " ").trim());
            whitespace();
            if (text[cursor] === ",")
                cursor += 1;
            else if (text[cursor] !== close)
                throw fail();
        }
        if (!fields.get("title"))
            throw new Error(`BibTeX 第 ${records.length + 1} 条缺少标题，导入已停止`);
        fields.set('@type', start[1].toLowerCase());
        fields.set('@key', key[0].slice(0, -1).trim());
        records.push(fields);
    }
    if (!records.length)
        throw new Error("BibTeX 中没有有效文献");
    return records;
}
function draftPaper(partial: Partial<Omit<PaperRecord, 'metadata'>> & {
    metadata: Partial<PaperMetadata> & {
        title: string;
    };
}, source: ImportSource, index: number): PaperRecord {
    const { metadata, ...fields } = partial;
    return createPaperRecord(metadata, { ...fields, id: partial.id || `import-${Date.now()}-${index}`, source });
}
function bibAuthors(value: string): string[] {
    const result: string[] = [];
    let start = 0, depth = 0;
    for (let i = 0; i < value.length; i++) {
        if (value[i] === '\\') {
            i++;
            continue;
        }
        if (value[i] === '{')
            depth++;
        else if (value[i] === '}')
            depth--;
        if (depth === 0 && /^\s+and\s+/i.test(value.slice(i))) {
            const separator = value.slice(i).match(/^\s+and\s+/i)![0];
            result.push(value.slice(start, i).trim());
            i += separator.length - 1;
            start = i + 1;
        }
    }
    result.push(value.slice(start).trim());
    return result.filter(Boolean);
}
export function parseBibTeX(text: string, source: ImportSource): PaperRecord[] {
    return bibRecords(text).map((fields, index) => {
        const year = Number(fields.get("year")) || 0;
        const raw = fields.get("eprint") || fields.get("arxiv") || "";
        const arxiv = normalizeArxiv(raw);
        return draftPaper({
            sourceUrl: safePaperUrl(fields.get("url")),
            arxivVersion: arxivReference(raw)?.version,
            metadata: {
                citationKeys: [fields.get('@key')!],
                bibtex: publication({ ...Object.fromEntries(fields), type: fields.get('@type')! }, index + 1),
                title: displayName(fields.get("title")!),
                authors: bibAuthors(fields.get("author") || ""),
                venue: displayName(fields.get("journal") || fields.get("booktitle") || ""),
                year: year,
                identifiers: { doi: fields.get("doi") || undefined, arxiv: arxiv || undefined }
            }
        }, source, index);
    });
}
function bibEscape(value: string) {
    return value.replace(/[{}]/g, "");
}
export function toBibTeX(items: PaperRecord[]) {
    const keys = bibKeys(items);
    return items.map((item, index) => {
        const meta = item.metadata;
        const extra = publication(meta.bibtex);
        const type = extra?.type || (preprintOnly(item) ? "misc" : "article");
        const container = conferencePaper(extra) || type === "incollection" ? "booktitle" : "journal";
        const entries: [string, string | undefined][] = [
            ["title", meta.title], ["author", meta.authors.join(" and ")],
            [container, citationVenue(item)], ["year", String(meta.year)], ["doi", meta.identifiers.doi],
        ];
        const arxiv = citationArxiv(item);
        if (arxiv) entries.push(["eprint", arxiv], ["archivePrefix", "arXiv"]);
        if (extra) {
            for (const [field, text] of Object.entries(extra))
                if (field !== "type") entries.push([field, text]);
        }
        const body = entries.filter(([, text]) => text).map(([field, text]) => {
            let value = bibEscape(text!);
            if (field === "title" && extra) value = value.replace(/\b[A-Z][A-Z0-9]{1,}\b/g, "{$&}");
            return "  " + field + " = {" + value + "}";
        });
        return "@" + type + "{" + keys[index] + ",\n" + body.join(",\n") + "\n}";
    }).join("\n\n");
}
export function parseRIS(text: string, source: ImportSource): PaperRecord[] {
    const records: Map<string, string[]>[] = [];
    let fields: Map<string, string[]> | null = null;
    let lastTag = "";
    text.replace(/^\uFEFF/, "").split(/\r?\n/).forEach((line, lineIndex) => {
        if (!line.trim())
            return;
        const field = line.match(/^([A-Z0-9]{2})\s+-\s*(.*)$/);
        if (!field) {
            if (fields && lastTag && /^\s+/.test(line)) {
                const values = fields.get(lastTag)!;
                values[values.length - 1] += ` ${line.trim()}`;
                return;
            }
            throw new Error(`RIS 第 ${lineIndex + 1} 行格式错误`);
        }
        const [, tag, value] = field;
        if (tag === "TY") {
            if (fields || !value.trim())
                throw new Error(`RIS 第 ${lineIndex + 1} 行记录未闭合或类型为空`);
            fields = new Map();
        }
        if (!fields)
            throw new Error(`RIS 第 ${lineIndex + 1} 行缺少 TY 记录起始标记`);
        if (tag === "ER") {
            records.push(fields);
            fields = null;
            lastTag = "";
            return;
        }
        fields.set(tag, [...(fields.get(tag) || []), value.trim()]);
        lastTag = tag;
    });
    if (fields)
        throw new Error("RIS 记录缺少 ER 结束标记");
    if (!records.length)
        throw new Error("RIS 中没有有效文献");
    return records.map((fields, index) => {
        const title = fields.get("TI")?.[0] || fields.get("T1")?.[0] || "";
        if (!title)
            throw new Error(`RIS 第 ${index + 1} 条缺少标题，导入已停止`);
        const arxiv = normalizeArxiv((fields.get("UR") || []).join(" ") || fields.get("AN")?.[0] || "");
        return draftPaper({
            sourceUrl: (fields.get("UR") || []).map(safePaperUrl).find(Boolean),
            arxivVersion: [...(fields.get("UR") || []), fields.get("AN")?.[0]].map(arxivReference).find(ref => ref?.base === arxiv)?.version,
            tags: (fields.get("KW") || []).flatMap((value) => value.split(/[;；]/)).map((tag) => tag.trim()).filter(Boolean),
            metadata: {
                title: title,
                ...(["CPAPER", "CONF"].includes(fields.get("TY")?.[0] || "") ? { bibtex: {type:"inproceedings"} } : {}),
                authors: fields.get("AU") || [],
                venue: fields.get("JO")?.[0] || fields.get("T2")?.[0] || "",
                year: Number((fields.get("PY")?.[0] || "").slice(0, 4)) || 0,
                identifiers: { doi: fields.get("DO")?.[0], arxiv: arxiv || undefined }
            }
        }, source, index);
    });
}
export function toRIS(items: PaperRecord[]) {
    return items.map((item) => [
        conferencePaper(item.metadata.bibtex) ? "TY  - CPAPER" : preprintOnly(item) ? "TY  - UNPB" : "TY  - JOUR",
        `TI  - ${item.metadata.title}`,
        ...item.metadata.authors.map((author) => `AU  - ${author}`),
        `${conferencePaper(item.metadata.bibtex) ? "T2" : "JO"}  - ${citationVenue(item)}`,
        `PY  - ${item.metadata.year}`,
        item.metadata.identifiers.doi ? `DO  - ${item.metadata.identifiers.doi}` : "",
        citationArxiv(item) ? `UR  - https://arxiv.org/abs/${citationArxiv(item)}` : "",
        ...item.tags.map((tag) => `KW  - ${tag}`),
        "ER  - ",
    ].filter(Boolean).join("\n")).join("\n\n");
}
const csvHeaders = ["题名", "作者", "出处", "年份", "DOI", "arXiv", "标签", "文件夹"];
function csvRows(text: string) {
    const rows: string[][] = [];
    let cells: string[] = [];
    let current = "";
    let quoted = false;
    let closedQuote = false;
    const pushCell = () => { cells.push(current.trim()); current = ""; closedQuote = false; };
    for (let index = 0; index < text.length; index += 1) {
        const char = text[index];
        if (char === '"') {
            if (quoted && text[index + 1] === '"') {
                current += '"';
                index += 1;
            }
            else if (quoted) {
                quoted = false;
                closedQuote = true;
            }
            else if (!current.trim() && !closedQuote)
                quoted = true;
            else
                throw new Error(`CSV 第 ${rows.length + 1} 行引号格式错误`);
        }
        else if (char === "," && !quoted) {
            pushCell();
        }
        else if ((char === "\n" || char === "\r") && !quoted) {
            if (char === "\r" && text[index + 1] === "\n")
                index += 1;
            pushCell();
            if (cells.some(Boolean) || cells.length > 1)
                rows.push(cells);
            cells = [];
        }
        else {
            if (closedQuote && char.trim())
                throw new Error(`CSV 第 ${rows.length + 1} 行引号后有无效内容`);
            current += char;
        }
    }
    if (quoted)
        throw new Error(`CSV 第 ${rows.length + 1} 行引号未闭合`);
    pushCell();
    if (cells.some(Boolean) || cells.length > 1)
        rows.push(cells);
    return rows;
}
function csvCell(value: string) {
    return /[",\n]/.test(value) ? `"${value.replace(/"/g, '""')}"` : value;
}
export function parseCSV(text: string, source: ImportSource = "local"): {
    papers: PaperRecord[];
    folderNames: Array<string | null>;
} {
    const rows = csvRows(text.replace(/^\uFEFF/, ""));
    if (rows.length < 2)
        throw new Error("CSV 中没有文献记录");
    const header = rows[0].map((cell) => cell.toLowerCase());
    const indexOf = (...names: string[]) => header.findIndex((cell) => names.includes(cell));
    const titleIndex = indexOf("题名", "title");
    if (titleIndex < 0)
        throw new Error("CSV 缺少 title 或题名列");
    const papers: PaperRecord[] = [];
    const folderNames: Array<string | null> = [];
    rows.slice(1).forEach((cells, index) => {
        if (cells.length !== header.length)
            throw new Error(`CSV 第 ${index + 2} 行列数与表头不一致`);
        const title = cells[titleIndex] || "";
        if (!title)
            throw new Error(`CSV 第 ${index + 2} 行缺少标题，导入已停止`);
        const folder = cells[indexOf("文件夹", "folder")] || "";
        papers.push(draftPaper({
            sourceUrl: safePaperUrl(cells[indexOf("链接", "url")]),
            arxivVersion: arxivReference(cells[indexOf("arxiv")])?.version,
            tags: (cells[indexOf("标签", "tags")] || "").split(/[;；]/).map((tag) => tag.trim()).filter(Boolean),
            metadata: {
                title: title,
                authors: parseAuthorInput(cells[indexOf("作者", "authors")] || ""),
                venue: cells[indexOf("出处", "venue")] || "",
                year: Number(cells[indexOf("年份", "year")]) || 0,
                identifiers: { doi: cells[indexOf("doi")] || undefined, arxiv: normalizeArxiv(cells[indexOf("arxiv")] || "") || undefined }
            }
        }, source, index));
        folderNames.push(folder || null);
    });
    return { papers, folderNames };
}
export function toCSV(items: PaperRecord[], folders: PaperFolder[]) {
    const rows = items.map((item) => [
        item.metadata.title,
        item.metadata.authors.join("; "),
        citationVenue(item),
        String(item.metadata.year),
        item.metadata.identifiers.doi || "",
        citationArxiv(item) || "",
        item.tags.join(";"),
        paperFolderPath(folders, item.folderId),
    ].map(csvCell).join(","));
    return [csvHeaders.join(","), ...rows].join("\n");
}
export function assignFolders(data: PaperLibraryData, papers: PaperRecord[], folderNames: Array<string | null>, fallbackFolderId: string | null) {
    const folders = [...data.folders];
    const next = papers.map((item, index) => {
        const name = folderNames[index]?.trim();
        if (!name)
            return { ...item, folderId: item.folderId ?? fallbackFolderId };
        let parentId = fallbackFolderId;
        for (const segment of name.split(/\s+\/\s+/).map(part => part.trim()).filter(Boolean)) {
            let folder = folders.find(entry => entry.name.toLowerCase() === segment.toLowerCase() && (entry.parentId || null) === parentId);
            if (!folder) {
                folder = { id: uuidv4(), name: segment, parentId };
                folders.push(folder);
            }
            parentId = folder.id;
        }
        return { ...item, folderId: parentId };
    });
    return { folders, papers: next };
}
