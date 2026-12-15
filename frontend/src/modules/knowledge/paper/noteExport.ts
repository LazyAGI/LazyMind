import type { Attachment, Note, PaperLibraryData, PaperRecord } from './libraryModel';
import { isStoredPdfAttachment } from './paperFilters';

// IDs from imported data can be ambiguous. Never pick the last match, nor
// substitute the primary PDF for the file on which the annotation was made.
export function uniqueIndex<T extends { id: string }>(items: T[]) {
    const map = new Map<string, T | undefined>();
    for (const item of items) if (item.id) map.set(item.id, map.has(item.id) ? undefined : item);
    return map;
}

function pathPart(id: string) {
    if (!id.trim() || id === '.' || id === '..' || /[/\\]/.test(id)) return '';
    try {
        return encodeURIComponent(id).replace(/[!'()*]/g, char => '%' + char.charCodeAt(0).toString(16));
    } catch { return ''; }
}

export function noteOrigin(dataset: string, note: Note, attachment?: Attachment) {
    const source = note.source;
    if (!source) return;
    const page = Number.isInteger(source.page) && source.page > 0 && source.page <= 100000 ? source.page : undefined;
    const file = attachment?.kind === 'pdf' && attachment.id === source.attachmentId && attachment.paperId === note.paperId
        ? attachment : undefined;
    const doc = file && isStoredPdfAttachment(file) && pathPart(file.contentRef!);
    const library = pathPart(dataset);
    return {
        page,
        label: file && [file.name, file.sourceVersion].filter(Boolean).join(' · '),
        href: doc && page && library ? `/lib/knowledge/knowledge/${library}/${doc}?evidencePage=${page}` : undefined,
        attachmentId: source.attachmentId,
        // The authoritative export read omits transient PDF processing status.
        hash: file?.contentHash,
    };
}

export function collectNotes(dataset: string, data: PaperLibraryData, paperIds: string[]) {
    const papers = uniqueIndex(data.papers);
    const notes = uniqueIndex(data.notes);
    const attachments = uniqueIndex(data.attachments);
    return [...new Set(paperIds)].flatMap(paperId => {
        const paper = papers.get(paperId);
        if (!paper) throw new Error('所选论文已变化');
        const linked = new Set(paper.attachmentIds);
        return [...new Set(paper.noteIds)].flatMap(id => {
            const note = notes.get(id);
            if (!note || note.paperId !== paperId) return [];
            const fileId = note.source?.attachmentId;
            return [noteEntry(paper, note, noteOrigin(dataset, note, fileId && linked.has(fileId) ? attachments.get(fileId) : undefined))];
        });
    });
}

export function noteEntry(paper: PaperRecord, note: Note, origin: ReturnType<typeof noteOrigin>) {
    const { title, authors, year, identifiers } = paper.metadata;
    return {
        id: note.id, paperId: paper.id,
        paper: title || '未命名论文',
        citation: [authors.join(', '), year || '', identifiers.doi && 'DOI ' + identifiers.doi,
            identifiers.arxiv && 'arXiv ' + identifiers.arxiv].filter(Boolean).join(' · '),
        label: note.kind === 'ai_summary' ? 'AI 摘要' : '笔记',
        title: note.title === '新笔记' ? '' : note.title,
        body: note.content,
        quote: note.source?.quote,
        origin,
    };
}
export type NoteEntry = ReturnType<typeof noteEntry>;

// Untrusted notes, filenames and metadata are literal text. Only the application
// builds Markdown links, from the bound document ID and the current web origin.
function literal(value: string) {
    return value.replace(/[\u202a-\u202e\u2066-\u2069]/g, '')
        .replace(/[&<>]/g, c => `&#${c.charCodeAt(0)};`)
        .replace(/[\\`*_{}[\]()#!|~$]/g, '\\$&')
        .replace(/^([ \t]*)([+=-]|\d+\.(?=\s|$))/gm, (_, space, marker) => space + marker.slice(0, -1) + '\\' + marker.slice(-1));
}
const inline = (value: string) => literal(value.replace(/\s+/g, ' ').trim());
const block = (value: string) => literal(value).split(/\r\n?|\n/).map(line => '> ' + line).join('\n');

export function notesMarkdown(entries: NoteEntry[]) {
    const lines: string[] = [];
    let previous: string | undefined;
    for (const entry of entries) {
        if (previous !== entry.paperId) {
            lines.push('## ' + inline(entry.paper));
            if (entry.citation) lines.push(inline(entry.citation));
            previous = entry.paperId;
        }
        lines.push('### ' + entry.label + (entry.title ? ' · ' + inline(entry.title) : ''));
        if (entry.body) lines.push(block(entry.body));
        if (entry.quote) lines.push('**原文摘录**', block(entry.quote));
        const source = entry.origin;
        if (!source) lines.push('未记录原文位置');
        else {
            const page = source.page && `第 ${source.page} 页`;
            const link = source.href && /^https?:$/.test(window.location.protocol)
                ? `[查看原文](${window.location.origin}${source.href})`
                : !source.href ? '无法定位原文' : '';
            lines.push(['**出处**', source.label && inline(source.label), page, link].filter(Boolean).join(' · '));
        }
    }
    return lines.join('\n\n') + '\n';
}
