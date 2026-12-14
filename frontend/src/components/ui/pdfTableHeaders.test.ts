import {describe, expect, it} from 'vitest';
import type {PdfIRTable} from '@/modules/knowledge/api/pdfIR';
import {recoverTableHeaders} from './pdfTableHeaders';
import {layoutTable, tableToTSV} from './pdfTableGeometry';

const cell = (text: string, col_span = 1, row_span = 1) => ({text, col_span, row_span});

// Text runs from the physical page, normalized to the original PDF viewport.
const header = [
  {text:'Opus-5 GPT-5.6 Sol', left:.365, right:.502, baseline:.276},
  {text:'K3', left:.511, right:.531, baseline:.276},
  {text:'GLM-5.3 DS-V4-Pro DS-V4-Flash DS-V4.1-Flash', left:.541, right:.881, baseline:.276},
];
const sideHeader = {text:'Benchmark (Metric)',left:.142,right:.263,baseline:.282};
const subheaders = [.3905,.461,.522,.5715,.6445,.7305,.8305].map(center =>
  ({text:'Max', left:center-.015, right:center+.015, baseline:.289}));
const table: PdfIRTable = {
  rows: [{cells:[cell('Benchmark (Metric)',2,2),
    cell('Opus-5 GPT-5.6 Sol K3 GLM-5.3 DS-V4-Pro DS-V4-Flash Max',6), cell('DS-V4.1-Flash Max',1,2)]},
  {cells:Array.from({length:6},()=>cell('Max'))},
  {cells:['Reasoning','GPQA','93.4','94.1','92.9','88.1','92.4','89.9','90.9'].map(text=>cell(text))}],
  captions:[], footnotes:[], related_blocks:[], header_review:[1],
};
describe('source-confirmed table headers', () => {
  it('restores six PDF header columns and preserves the benchmark cell and data mapping', () => {
    const recovered = recoverTableHeaders(table,[...header,sideHeader,...subheaders]);
    const rows = layoutTable(recovered);
    expect(rows[0].map(c=>c.cell.text)).toEqual(['Benchmark (Metric)','Opus-5','GPT-5.6 Sol','K3','GLM-5.3','DS-V4-Pro','DS-V4-Flash','DS-V4.1-Flash Max']);
    expect(rows[0][0]).toMatchObject({colSpan:2,rowSpan:2});
    expect(rows[0].find(c=>c.column===3)?.cell.text).toBe('GPT-5.6 Sol');
    expect(rows[2].find(c=>c.column===3)?.cell.text).toBe('94.1');
    expect(tableToTSV(recovered).split('\n')[0].split('\t')[3]).toBe('GPT-5.6 Sol');
    expect(table.rows[0].cells[1].col_span).toBe(6);
    expect(recovered.header_review).toEqual([]);
  });

  it('keeps the merge if the PDF has no reliable independent mapping', () => {
    expect(recoverTableHeaders(table,header)).toBe(table);
    const conflict = [{...header[0],text:'Different labels'},...header.slice(1),...subheaders];
    expect(recoverTableHeaders(table,conflict)).toBe(table);
    const legitimate = {...table,header_review:[]};
    expect(recoverTableHeaders(legitimate,[...header,sideHeader,...subheaders])).toBe(legitimate);
  });
});
