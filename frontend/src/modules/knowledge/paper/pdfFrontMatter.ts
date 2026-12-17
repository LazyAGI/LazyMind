import type { TextItem } from 'pdfjs-dist/types/src/display/api';
import { textLines } from './pdfTitle';
import type { RecognizedPdfMetadata } from '../api/academicReferences';

const referencesHeading = /^[^\S\n]*(?:references|bibliography|参考文献)[^\S\n]*[:：]?[^\S\n]*$/im;

export function beforeReferences(page: string): string {
    const heading = referencesHeading.exec(page);
    return heading ? page.slice(0, heading.index) : page;
}

function frontMatterPages(pages: string[]): string[] {
    const front: string[] = [];
    for (const page of pages) {
        const before = beforeReferences(page);
        if (before !== page) {
            if (before.trim()) front.push(before);
            break;
        }
        front.push(page);
    }
    return front;
}

const abstractLabel = /^\s*[【\[［]?(?:摘\s*要|内容提要|本文提要|抽象的(?=\s*$)|abstract\b)\s*[】\]］:：.．—-]?\s*/im;
const endAbstract = /^\s*[■▪]?\s*(?:[【\[［]?(?:关键词|关键字|key\s*words|index terms|CCS concepts|ACM reference format)|(?:[一1](?:[、.．]\s*|\s+))?(?:引言|绪论|简介|introduction)(?:\s|$))/im;
const platform = /^(?:CNKI(?: Scholar)?|China National Knowledge Infrastructure|中国知网|知网|维普|万方(?:数据)?|arxiv|springerlink|sciencedirect|ieee xplore|jstor)$/i;
export function isPdfPlatformName(name: string): boolean {
    return platform.test(name.trim());
}
const compact = (value: string) => value.normalize('NFKC').replace(/\s/g, '').toLowerCase();

function printedNames(line: string): string[] {
    const byline = line.replace(/^\s*(?:作者|authors?|by)\s*[:：]?\s*/i, '')
        .replace(/[\d¹²³⁴⁵⁶⁷⁸⁹⁰*∗†‡]+/gu, '').trim();
    if (!byline || /[@()（）]|研究|大学|学报|出版社|学院|university|institute|laboratory|corporation|journal|abstract/i.test(byline)) return [];
    let names = byline.split(/\s*(?:[、,，;；]|\band\b|&)\s*/i).filter(Boolean);
    if (!names.length) return [];
    if (names.every(name => /^[\p{Script=Han}\s]+$/u.test(name))) {
        names = names.flatMap(name => {
            const parts = name.trim().split(/\s+/);
            // Chinese typography sometimes inserts spacing between characters of a single name.
            const grouped: string[] = [];
            let short = '';
            for (const part of parts) {
                if (part.length === 1) short += part;
                else {
                    if (short) grouped.push(short);
                    short = '';
                    grouped.push(part);
                }
            }
            if (short) grouped.push(short);
            return grouped;
        });
        return names.every(name => /^[\p{Script=Han}]{2,4}$/u.test(name) && !platform.test(name)) ? names : [];
    }
    return names.every(name => /^(?:\p{Lu}[\p{L}.’'-]*\s+){1,3}\p{Lu}[\p{L}.’'-]*$/u.test(name)
        && !platform.test(name)) ? names : [];
}

// Mathematical italic affiliation letters can be the only separators
// between authors. Require a marker after every name, never before it.
function italicBylineRow(line: string): string[] {
    const parts = line.split(/[\u{1D44E}-\u{1D467}ℎ]/u);
    if (parts.length < 3 || parts.pop()?.trim()) return [];
    const names = parts.map(part => printedNames(part));
    return names.every(group => group.length === 1) ? names.flat() : [];
}

function printedTitleNearByline(lines: string[]): string {
    for (let i = 1; i < lines.length - 1; i++) {
        const next = lines[i + 1];
        if (!abstractLabel.test(next) && !/^doi\s*[:：]/i.test(next)) continue;
        if (!printedNames(lines[i]).length) continue;
        // Some journal layouts repeat their title immediately above the byline as a running head.
        for (let count = 1; count <= Math.min(6, Math.floor(i / 2)); count++) {
            const title = lines.slice(i - count, i).join('');
            const header = lines.slice(i - count * 2, i - count).join('');
            if (compact(title).length >= 7 && compact(header) === compact(title)) return title;
        }
        // In some extracted Chinese PDFs the title/byline block follows keywords, directly above the DOI.
        if (i >= 2 && /^doi\s*[:：]/i.test(next) && /[:：]$/.test(lines[i - 2])
            && /^.{3,120}$/u.test(lines[i - 1]) && /关键词/.test(lines.slice(0, i - 2).join(''))) {
            return lines.slice(i - 2, i).join('');
        }
    }
    return '';
}

// PDF.js may emit each column as name / email / affiliation, or concatenate
// adjacent names separated only by small affiliation markers. Continue below
// the title-derived anchor only when the same byline pattern repeats.
function authorGrid(runs: TextItem[], anchor: TextItem, authors: string[]): string[] | undefined {
    const size = anchor.height;
    if (!(size > 0)) return;
    const y = (item: TextItem) => item.transform[5];
    const x = (item: TextItem) => item.transform[4];
    const center = (item: TextItem) => x(item) + item.width / 2;
    const near = runs.filter(item => y(item) <= y(anchor) + size && y(item) >= y(anchor) - 16 * size
        && Math.abs(Math.atan2(item.transform[1], item.transform[0])) < 0.15);
    const stop = Math.max(-Infinity, ...near.filter(item => y(item) < y(anchor)
        && (abstractLabel.test(item.str) || endAbstract.test(item.str) || referencesHeading.test(item.str))).map(y));
    const emails = near.filter(item => y(item) > stop && /^[^\s@]+@[^\s@]+\.[^\s@]+$/u.test(item.str.trim()));
    const markers = near.filter(item => item.height < size * 0.85 && /^[*∗†‡\d,]+$/u.test(item.str.trim()) && /\d/.test(item.str));
    const hasEmail = (name: TextItem) => emails.some(email => y(name) - y(email) >= size * 0.65
        && y(name) - y(email) <= size * 1.5 && Math.abs(center(name) - center(email)) <= size * 0.7);
    // Affiliations typically have the number on the left, authors on the right.
    const hasSuffix = (name: TextItem) => markers.some(mark => y(mark) > y(name) && y(mark) - y(name) < size
        && Math.abs(x(mark) - x(name) - name.width) <= size * 0.2);
    const contacts = hasEmail(anchor);
    if (!contacts && !hasSuffix(anchor)) return;
    const candidates = near.filter(item => y(item) <= y(anchor) + 2 && y(item) > stop
        && item.fontName === anchor.fontName && Math.abs(item.height - size) < size * 0.05)
        .filter(item => printedNames(item.str).length === 1 && (contacts ? hasEmail(item) : hasSuffix(item)))
        .sort((a, b) => y(b) - y(a));
    const names: string[] = [];
    let last = y(anchor);
    while (candidates.length) {
        const top = y(candidates[0]);
        if (last - top > size * (contacts ? 6 : 1.65)) break;
        const next = candidates.findIndex(item => top - y(item) > size * 0.25);
        const row = candidates.splice(0, next < 0 ? candidates.length : next);
        if (!names.length && row.length < 2) return;
        names.push(...row.sort((a, b) => x(a) - x(b)).flatMap(item => printedNames(item.str)));
        last = top;
    }
    // Preserve every printed name, including a pair the text stream fused.
    if (names.length > authors.length && compact(names.join('')).startsWith(compact(authors.join('')))) return names;
}

// Some bilingual PDFs store the Latin byline, the translated author and the two
// columns in separate content streams. Use positions only when the page itself
// supplies a byline anchor or a standalone abstract heading.
export function readFirstPageLayout(items: TextItem[], view: readonly number[], authors: string[]) {
    const runs = items.filter(item => item.str.trim() && item.transform);
    const anchor = authors.length ? runs.find(item => printedNames(item.str).some(name => authors.includes(name))) : undefined;
    let byline = authors;
    if (anchor) {
        const names = runs.filter(item => Math.abs(item.transform[5] - anchor.transform[5]) <= 3)
            .sort((a, b) => a.transform[4] - b.transform[4]).flatMap(item => printedNames(item.str));
        if (names.length > authors.length && authors.every(name => names.includes(name))) byline = [...new Set(names)];
        byline = authorGrid(runs, anchor, byline) || byline;
    }
    const heading = runs.find(item => /^(?:abstract|摘要|内容提要|本文提要|抽象的)[:：]?$/i.test(item.str.trim()));
    if (!heading) return { authors: byline, abstract: '' };
    const middle = (view[0] + view[2]) / 2;
    const left = heading.transform[4] + heading.width < middle;
    const right = heading.transform[4] > middle;
    if (!left && !right) return { authors: byline, abstract: '' };
    const column = runs.filter(item => item.transform[5] <= heading.transform[5] &&
        (left ? item.transform[4] + item.width <= middle : item.transform[4] >= middle));
    const text = textLines(column, view).map(line => line.text).join('\n');
    return { authors: byline, abstract: readAbstract(text) };
}

const publicationField = /^[ \t]*(?:date|correspondence|corresponding author|project page)[ \t]*[:：]/im;
const figureCaption = /^[ \t]*(?:fig(?:ure)?\.?|table|图|表)[ \t]*\d+[ \t]*(?:[:：|｜]|\.(?=\s|$))/im;

function readAbstract(text: string) {
    const start = abstractLabel.exec(text);
    if (!start) return '';
    const rest = text.slice(start.index + start[0].length);
    let end = Math.min(endAbstract.exec(rest)?.index ?? Infinity, publicationField.exec(rest)?.index ?? Infinity);
    // PDF.js may append the first panel label directly to the last sentence.
    // A caption by itself gives no safe boundary for the preceding figure text.
    const caption = figureCaption.exec(rest);
    if (caption && caption.index < end) {
        const panels = /[。！？.!?](?=\s*\(a\)[^\n]*\(b\))/i.exec(rest.slice(0, caption.index));
        if (!panels) return '';
        end = panels.index + 1;
    }
    if (!Number.isFinite(end)) return '';
    return rest.slice(0, end).trim().replace(/(\p{Script=Han})\s*\n\s*(?=\p{Script=Han}|[。，、])/gu, '$1')
        // A literal URL hyphen belongs to the path even when it ends a line.
        .replace(/(?:https?:\/\/|www\.)\S+(?:(?<=-)\n\S+)*|(\p{L})[-‐]\n(?=\p{Ll})/gu,
            (part, letter) => letter || part.replace(/\n/g, ''))
        .replace(/\s+/g, ' ').trim();
}

// Conservative fallback for an unavailable model. Read only labelled abstracts,
// publication lines, and a byline immediately following the printed title.
export function readPrintedFields(pages: string[], title = ''): RecognizedPdfMetadata {
    const front = frontMatterPages(pages);
    const first = front[0] || '';
    const lines = first.split('\n').map(line => line.trim()).filter(Boolean);
    const bylineTitle = printedTitleNearByline(lines);
    if (!title || (bylineTitle && compact(title).startsWith(compact(bylineTitle)))) title = bylineTitle;
    let authors: string[] = [];
    if (title) {
        for (let end = 0; end < lines.length; end++) {
            const firstLine = Math.max(0, end - 12);
            if (lines.slice(firstLine, end + 1).some((_, i) => compact(lines.slice(firstLine + i, end + 1).join('')) === compact(title))) {
                let byline = lines[end + 1] || '';
                for (let i = end + 2; /[,，、;；]$/.test(byline) && i < lines.length; i++) {
                    if (!printedNames(lines[i]).length) break;
                    byline += ' ' + lines[i];
                }
                authors = italicBylineRow(byline);
                if (authors.length) {
                    for (let i = end + 2; i < lines.length; i++) {
                        const next = italicBylineRow(lines[i]);
                        if (!next.length) break;
                        authors.push(...next);
                    }
                } else authors = printedNames(byline);
                if (authors.length) break;
            }
        }
    }
    const text = front.join('\n');
    const abstract = readAbstract(text);
    let venue = '', year = 0;
    for (const page of front) {
        const issue = page.match(/(?:^|\n)(?:《([^》\n]{2,64})》|([\p{Script=Han}·]{2,32})\s*\n)?\s*(\d{4})\s*年\s*第?\s*\d+\s*[期卷]/u);
        if (issue) {
            year = Number(issue[3]);
            const masthead = (issue[1] || issue[2] || '').trim();
            if (masthead && !platform.test(masthead)) {
                venue = masthead;
                break;
            }
        }
        // Some journal mastheads encode every digit and CJK character as a separate text run.
        const masthead = page.slice(0, 400).normalize('NFKC').replace(/\s+/g, '');
        const issueDate = masthead.match(/^第\d+卷第\d+期((?:18|19|20)\d{2})年(?:1[0-2]|0?[1-9])月/u);
        if (issueDate && !year) year = Number(issueDate[1]);
        const citation = page.match(/^\s*Cite (?:This|as)\s*:\s*([^\n]{2,100}?)\s+((?:18|19|20)\d{2}),\s*\d+/im);
        if (citation) {
            venue = citation[1].trim();
            year = Number(citation[2]);
            break;
        }
        const journal = page.match(/^(Journal of [A-Za-z &-]+?)\s*(?:,\s*|\d+\s*\()(\d{4})\b/im);
        if (journal) {
            venue = journal[1].trim();
            year = Number(journal[2]);
            break;
        }
    }
    return { kind: title ? 'paper' : 'unknown', title, authors, abstract, year, venue };
}
