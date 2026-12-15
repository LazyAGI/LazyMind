import type { PdfIRBlock, PdfIRDocument } from '../api/pdfIR';

export interface Passage {
    page: number;
    kind: string;
    caption?: string;
    uncertainTable?: boolean;
    rows?: { value: string; match: boolean }[][];
    fragments: { value: string; match?: boolean }[];
}

function blockText(block: PdfIRBlock) {
    const table = block.table;
    return [block.text, block.latex, ...(block.image?.captions || []), ...(block.image?.footnotes || []),
        ...(table?.captions || []), ...(table?.rows || []).map(row => row.cells.map(cell => cell.text).join(' ')),
        ...(table?.footnotes || [])].filter(Boolean).join(' ').normalize('NFKC').replace(/\s+/gu, ' ').trim();
}

// Both signs occupy one UTF-16 unit, so highlights retain the PDF's own glyph.
function searchText(value: string) {
    return value.toLowerCase().replace(/−/gu, '-');
}

export function evidenceTerms(query: string) {
    return Array.from(new Set(searchText(query.normalize('NFKC')).split(/\s+/u).filter(Boolean)));
}

// Keep English names intact (HC vs mHC), without imposing word boundaries
// on Chinese prose. A value can be followed by units or an arXiv revision.
function findTerm(text: string, term: string) {
    if (!term) return -1;
    const startsWord = /^[a-z0-9]/.test(term);
    const endsWord = /[a-z]$/.test(term) || /^[a-z].*\d$/.test(term);
    for (let index = text.indexOf(term); index >= 0; index = text.indexOf(term, index + 1)) {
        const end = index + term.length;
        const before = text.slice(Math.max(0, index - 2), index);
        const after = text.slice(end, end + 4);
        if (startsWord && /[a-z0-9]$/.test(before)) continue;
        if (endsWord && /^[a-z0-9]/.test(after)) continue;
        // Reject partial decimals, grouped thousands, signed values and exponents.
        // A hyphen between numbers separates range endpoints (1.1-1.3×).
        if (/^\d/.test(term) && /(?:\.|\d,|(?:^|\D)-)$/.test(before)) continue;
        if (/^[+-]\d/.test(term) && /\de?$/.test(before)) continue;
        if (/\d$/.test(term) && /^(?:\.?\d|,\d{3}|e[+-]?\d)/.test(after)) continue;
        return index;
    }
    return -1;
}

// Retain row and column labels. Never infer alignment for merged or ragged cells.
function tableContext(block: PdfIRBlock, terms: string[]) {
    const rows = block.table?.rows;
    if (!rows?.length || block.table?.header_review?.length || rows.length > 80 ||
        !rows[0].cells.length || rows[0].cells.length > 18 ||
        rows.some(row => row.cells.length !== rows[0].cells.length ||
            row.cells.some(cell => cell.row_span > 1 || cell.col_span > 1 || cell.text.length > 150))) return;
    const columns = new Set([0]);
    const missing = new Set(terms);
    const values = rows.map(row => row.cells.map(({ text }, column) => {
        const value = text.normalize('NFKC');
        const lower = searchText(value);
        const matches = terms.filter(term => findTerm(lower, term) >= 0);
        matches.forEach(term => missing.delete(term));
        const match = matches.length > 0;
        if (match) columns.add(column);
        return { value, match };
    }));
    if (missing.size) return;
    // Preserve consecutive header rows. OCR can omit the header flags on
    // benchmark tables whose second row describes each task's shot count.
    let headers = 1;
    while (headers < rows.length) {
        const cells = rows[headers].cells;
        const shots = /^#?\s*shots?$/i.test(cells[0].text.trim()) &&
            cells.slice(1).every(cell => /^\d+(?:[ -]?shots?)?$/i.test(cell.text.trim()));
        if (!shots && !cells.every(cell => cell.header)) break;
        headers++;
    }
    // A repeated stub in the first data row can indicate side-by-side
    // tables flattened into rows, including a header fused with its values.
    const stub = values[0][0].value.trim();
    if (stub && values.slice(headers).some(row => row[0].value.trim() === stub)) return;
    let subset = values.filter((row, i) => i < headers || row.some(cell => cell.match));
    if (subset.length === headers && values.length <= 10 && values[0].length <= 5) subset = values;
    if (subset.length <= headers || subset.length > 10 || columns.size > 6) return;
    // Ablation settings often span several columns. In wide tables avoid
    // projecting rows if their first label cannot identify them uniquely.
    const fullWidth = values[0].length <= 5 || values[0].length === columns.size;
    if (!fullWidth) {
        const labels = values.slice(headers).map(row => row[0].value.trim());
        if (columns.size === 1 || labels.includes('') || new Set(labels).size !== labels.length) return;
    }
    return subset.map(row => row.filter((_, column) => fullWidth || columns.has(column)));
}

// Keep each term in view even when the matches are far apart in a long table.
export function originalEvidence(doc: Pick<PdfIRDocument, 'pages' | 'blocks'>, terms: string[], limit = 50) {
    const passages: Passage[] = [];
    const seen = new Set<string>();
    let count = 0;
    let readable = false;
    if (terms.length) for (const block of doc.blocks) {
        if (!Number.isInteger(block.page) || block.page < 0 || block.page >= doc.pages.length) continue;
        const text = blockText(block);
        if (!text) continue;
        readable = true;
        const lower = searchText(text);
        const positions = terms.map(term => ({ start: findTerm(lower, term), length: term.length }));
        if (positions.some(item => item.start < 0)) continue;
        const key = block.page + ':' + text;
        if (seen.has(key)) continue;
        seen.add(key);
        if (++count > limit) continue;
        const fragments: Passage['fragments'] = [];
        let end = 0;
        for (const {start, length} of positions.sort((a,b) => a.start - b.start)) {
            if (start > end + 120) {
                if (end > 0) fragments.push({ value: text.slice(end, end + 55) });
                fragments.push({ value: '…' });
                end = start - 65;
            }
            if (start > end) fragments.push({ value: text.slice(end, start) });
            if (start + length > end) fragments.push({ value: text.slice(Math.max(start, end), start + length), match: true });
            end = Math.max(end, start + length);
        }
        fragments.push({ value: text.slice(end, end + 100) + (text.length > end + 100 ? '…' : '') });
        const visual = block.table || block.image;
        const kind = block.table ? '表格' : block.image ? '图片' : block.latex ? '公式' : '原文';
        const caption = visual?.captions?.join(' ').replace(/\s+/gu, ' ').trim();
        const rows = tableContext(block, terms);
        passages.push({ page: block.page + 1, rows, uncertainTable: !!block.table && !rows, fragments, caption,
            kind: visual?.number ? (block.table ? '表 ' : '图 ') + visual.number : kind });

    }
    return {passages, count, readable};
}

export function formatEvidence(source: { title: string; doi?: string; arxiv?: string; file?: string }, hit: Passage) {
    const identifiers = [source.doi && 'DOI ' + source.doi, source.arxiv && 'arXiv ' + source.arxiv].filter(Boolean);
    const location = ['PDF 第 ' + hit.page + ' 页', hit.kind].join(' · ');
    const excerpt = hit.rows ? hit.rows.map(row => '| ' + row.map(cell => cell.value.replace(/\s+/gu, ' ').replaceAll('|', '｜')).join(' | ') + ' |').join('\n')
        : hit.fragments.map(fragment => fragment.value).join('');
    return [source.title, identifiers.join(' · '), !identifiers.length && source.file, location,
        hit.rows && hit.caption, hit.kind === 'PDF 文字层' ? 'PDF 文字层节选，关键词仅确认同页，请核对原文' : hit.rows ? '解析表格节选（命中行列）' : hit.uncertainTable ? '表格解析文本，行列关系未核实，请核对原表' : '解析文本节选', excerpt].filter(Boolean).join('\n');
}
