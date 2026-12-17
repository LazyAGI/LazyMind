import { it, expect } from 'vitest';
import type { PdfIRDocument } from '../api/pdfIR';
import { evidenceTerms, formatEvidence, originalEvidence } from './originalEvidence';

const cells = (values: string[]) => ({ cells: values.map(text => ({ text, row_span: 1, col_span: 1 })) });
const doc = {
    pages: [{index: 0}, {index: 1}],
    blocks: [
        {page: 0, text: 'B200 1613 TFLOPs/s'},
        {page: 0, text: 'a semaphore counter'},
        {page: 1, table: { rows: [cells(['Model','GSM8K','MATH']), cells(['HC','53.2','26.4']), cells(['mHC','53.8','26.0'])] }},
    ],
} as PdfIRDocument;
const search = (q: string) => originalEvidence(doc, evidenceTerms(q));
it('keeps terms, decimals and pages together without joining unrelated blocks', () => {
    expect(search('1613 semaphore').count).toBe(0);
    expect(search('６１３').count).toBe(0);
    expect(search('26').count).toBe(0);
    expect(search('B200 １６１３').passages[0].page).toBe(1);
    expect(search('MATH 26.4 26.0').passages[0].rows?.map(row => row.map(cell => cell.value)))
        .toEqual([['Model','GSM8K','MATH'],['HC','53.2','26.4'],['mHC','53.8','26.0']]);
});

function inTable(data: string[][], query: string, header = false) {
    const rows = data.map(cells);
    const table = { rows, captions: [], footnotes: [], related_blocks: [] };
    if (header) Object.assign(rows[1], { cells: rows[1].cells.map(cell => ({ ...cell, header: true })) });
    return originalEvidence({ ...doc, blocks: [{ id: 'a', type: 'table', page: 0, table }] }, evidenceTerms(query)).passages[0];
}

it('keeps all ablation settings even when only one value was requested and copied', () => {
    const data = [['res', 'pre', 'post', 'Loss'], ['√', '', '', '-0.022'], ['√', '√', '', '-0.025']];
    const hit = inTable(data, '-0.025');
    expect(hit.rows?.map(row => row.map(c => c.value))).toEqual([data[0], data[2]]);
    expect(formatEvidence({ title: 'mHC' }, hit)).toContain('| √ | √ |  | -0.025 |');
});

it('retains experimental conditions and explicit subheaders, without adding unrelated data', () => {
    const headings = ['Method', 'A', 'B', 'C', 'D', 'E', 'MATH'];
    const data = [['HC', '1', '2', '3', '4', '5', '26.4'], ['mHC', '1', '2', '3', '4', '5', '26.0']];
    for (const [label, header] of [['# Shots', false], ['Setting', true]] as const) {
        const conditions = [label, '3-shot', '3-shot', '8-shot', '0-shot', '5-shot', '4-shot'];
        const hit = inTable([headings, conditions, ...data], 'MATH 26.4', header);
        expect(hit.rows?.map(row => row.map(cell => cell.value)))
            .toEqual([['Method', 'MATH'], [label, '4-shot'], ['HC', '26.4']]);
        expect(hit.rows?.[1].some(cell => cell.match)).toBe(false);
    }
    expect(inTable([headings, ...data], 'MATH 26.0').rows?.length).toBe(2);
    expect(inTable([headings, ...data, ['HC', '6', '7', '8', '9', '10', '27.0']], 'MATH 26.4').rows)
        .toBeUndefined();
});
it('falls back to the raw excerpt rather than assigning values to merged columns', () => {
    const other = structuredClone(doc);
    other.blocks[2].table!.rows[0].cells[0].col_span = 2;
    const result = originalEvidence(other, ['26.4']);
    expect(result.passages[0].rows).toBeUndefined();
    expect(result.passages[0].fragments.filter(f => f.match).map(f => f.value)).toEqual(['26.4']);
});

function inParagraph(text: string, query: string) {
    return originalEvidence({ ...doc, blocks: [{ id: 'text', type: 'text', page: 0, text }] }, evidenceTerms(query));
}

it.each([
    ['1.1-1.3×', '-1.3×'], ['19.2%', '9.2%'], ['11.3×', '1.3×'], ['-50', '-5'], ['−5', '5'],
    ['.5', '5'], ['1,010', '10'], ['1,010', '1'], ['5e−3', '5'], ['5e-3', '-3'],
    ['B200', '200'], ['B2000', 'B200'], ['B200X', 'B200'], ['mHC', 'HC'], ['HCl', 'HC'],
    ['arXiv:2603.05451v1', '05451'],
])('does not mistake %s for %s', (text, query) => {
    expect(inParagraph(text, query).count).toBe(0);
});

it.each([
    ['B200上达到1613 TFLOPs/s，提升1.3×', 'B200 1613 TFLOPs/s 1.3×'],
    ['1.1-1.3× speedup', '1.3×'], ['arXiv:2603.05451v1', '2603.05451'], ['35% and 1.2 PFLOPs/s', '35% PFLOPs'],
    ['−5.0% and 5e−3', '-5.0% 5e-3'], ['mHC-based 模型', 'mhc 模型'],
])('preserves the original measurements and names in %s', (text, query) => {
    expect(inParagraph(text, query).count).toBe(1);
});

it('skips a misleading substring before the matching acronym in prose and in a table', () => {
    const hit = inParagraph('mHC versus HC', 'hc').passages[0];
    expect(hit.fragments.filter(f => f.match).map(f => f.value)).toEqual(['HC']);
    expect(search('HC').passages[0].rows?.map(row => row[0].value)).toEqual(['Model', 'HC']);
    expect(search('mHC').passages[0].rows?.map(row => row[0].value)).toEqual(['Model', 'mHC']);
});

it('preserves blank cells on small header-only matches and flags fused tables', () => {
    const data = [['res','pre','post','Loss'], ['√','','','-0.022'], ['√','√','','-0.025']];
    expect(inTable(data, 'Loss').rows?.map(row => row.map(cell => cell.value))).toEqual(data);
    const fused = inTable([['MethodRMSE','Baseline FP163.2e-4'], ['MethodRMSE','No block']], 'No block');
    expect(fused.rows).toBeUndefined();
    expect(formatEvidence({ title: 'FA3' }, fused)).toContain('行列关系未核实');
});
