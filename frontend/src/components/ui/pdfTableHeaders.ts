import type { PdfIRBlock, PdfIRTable } from '@/modules/knowledge/api/pdfIR';
import {isPdfTextItem, type PdfCitationPreviewDocument} from './pdfCitationPreview';
import {layoutTable} from './pdfTableGeometry';

interface TextRun {text: string; left: number; right: number; baseline: number}

const normalize = (text: string) => text.normalize('NFKC').trim().replace(/\s+/g, ' ');
const midpoint = (run: TextRun) => (run.left + run.right) / 2;

function sourceLines(runs: TextRun[]): TextRun[][] {
  const lines: TextRun[][] = [];
  for (const run of [...runs].sort((a,b)=>a.baseline-b.baseline)) {
    const line = lines[lines.length-1];
    if (line && Math.abs(line[0].baseline-run.baseline) <= .002) line.push(run);
    else lines.push([run]);
  }
  return lines.map(line=>line.sort((a,b)=>a.left-b.left));
}

function labelsAbove(line: TextRun[], centers: number[], start: number, width: number): string[] | undefined {
  const boundaries = [
    centers[0] - (centers[1]-centers[0])/2,
    ...centers.slice(1).map((center,i)=>(centers[i]+center)/2),
    centers[centers.length-1] + (centers[centers.length-1]-centers[centers.length-2])/2,
  ];
  const labels: string[][] = Array.from({length: width},()=>[]);
  const origins = new Set<number>();
  line.forEach((run,index)=>{
    // PDF.js can combine adjacent headings in one run. Use proportional word
    // positions only to propose a split; the whole extracted header must match.
    for (const token of run.text.matchAll(/\S+/g)) {
      const middle = run.left+(run.right-run.left)*((token.index ?? 0)+token[0].length/2)/run.text.length;
      const column = boundaries.findIndex((position,i)=>i>0 && middle>=boundaries[i-1] && middle<position)-1;
      if (column>=start && column<start+width) {
        labels[column-start].push(token[0]);
        origins.add(index);
      }
    }
  });
  const text = labels.map(words=>normalize(words.join(' ')));
  if (origins.size < 2 || text.some(label=>!/\p{L}/u.test(label)) || new Set(text).size !== width) return;
  return text;
}

export function recoverTableHeaders(table: PdfIRTable, runs: TextRun[]): PdfIRTable {
  if (!table.header_review?.length || table.rows.length < 2) return table;
  const [head, subhead] = layoutTable(table);
  const lines = sourceLines(runs);
  const unresolved: number[] = [];
  let recoveredOffset = 0;
  const first = head.flatMap((header,index)=>{
    if (!table.header_review!.includes(index)) return [header.cell];
    const lower = subhead.filter(cell=>cell.column>=header.column&&cell.column<header.column+header.colSpan);
    const repeated = normalize(lower[0]?.cell.text || '');
    const expected = normalize(header.cell.text);
    const matches: string[][] = [];
    if (header.colSpan >= 2 && lower.length === header.colSpan && repeated && lower.every(cell=>cell.colSpan===1 && normalize(cell.cell.text)===repeated)) {
      for (let i=1; i<lines.length; i++) {
        const below = lines[i].filter(run=>normalize(run.text)===repeated);
        if (below.length<header.colSpan) continue;
        const centers = below.map(midpoint);
        for (let start=0; start<=centers.length-header.colSpan; start++) {
          for (let j=i-1; j>=0 && lines[i][0].baseline-lines[j][0].baseline<=.024; j--) {
            const labels = labelsAbove(lines[j], centers, start, header.colSpan);
            if (!labels) continue;
            const joined = labels.join(' ');
            if (expected === joined || expected === joined+' '+repeated) matches.push(labels);
          }
        }
      }
    }
    if (matches.length===1) {
      recoveredOffset += matches[0].length-1;
      return matches[0].map(text=>({text,row_span:1,col_span:1,header:true}));
    }
    unresolved.push(index+recoveredOffset);
    return [header.cell];
  });
  if (unresolved.length===table.header_review.length) return table;
  return {...table, rows:[{cells:first},...table.rows.slice(1)], header_review:unresolved};
}

export async function readTableHeadersFromPDF(document: PdfCitationPreviewDocument, block: PdfIRBlock): Promise<PdfIRTable | undefined> {
  const table = block.table;
  if (!table?.header_review?.length || !block.bbox) return table;
  const [x1,y1,x2,y2] = block.bbox;
  const page = await document.getPage(block.page+1);
  const viewport = page.getViewport({scale:1});
  const point = viewport.convertToViewportPoint?.bind(viewport);
  if (page.rotate !== 0 || !point || !page.getTextContent) return table;
  const {items} = await page.getTextContent();
  const runs = items.flatMap(item=>{
    if (!isPdfTextItem(item) || !item.str.trim() || item.width<=0 || item.transform[1]!==0 || item.transform[2]!==0) return [];
    const [x,y] = point(item.transform[4],item.transform[5]);
    const baseline = y/viewport.height, left = x/viewport.width, right = (x+item.width)/viewport.width;
    if (left<x1-.004 || right>x2+.004 || baseline<y1-.002 || baseline>Math.min(y2,y1+.05)) return [];
    return [{text:item.str,left,right,baseline}];
  });
  return recoverTableHeaders(table,runs);
}
