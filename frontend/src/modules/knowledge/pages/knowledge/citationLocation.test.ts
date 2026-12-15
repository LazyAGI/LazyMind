import { expect, it } from 'vitest';
import { getSourceHref } from '@/modules/chat/utils/sourceAdapter';
import { parsedCitationPage, citationSpan } from './citationLocation';
import type { PdfIRDocument } from '../../api/pdfIR';

it('opens only a unique in-range position in the cited PDF revision', () => {
  const digest = 'a'.repeat(64);
  const ir = {source_sha256:digest, pages:[{index:11}]} as PdfIRDocument;
  const href = getSourceHref({group_name:'paper_ir', metadata:{page:11,source_sha256:digest}});
  const params = new URL(href, 'https://example.org').searchParams;
  expect(params.has('pdf_page')).toBe(false);
  expect(parsedCitationPage(params, ir)).toBe(12);
  expect(parsedCitationPage(params)).toBeUndefined();
  expect(parsedCitationPage(params, {...ir,source_sha256:'b'.repeat(64)})).toBeUndefined();
  for (const extra of ['parsedPage=12','pdfHash='+digest,'evidencePage=12','segement_id=123']) {
    expect(parsedCitationPage(new URLSearchParams(params+'&'+extra),ir)).toBeUndefined();
  }
  params.set('parsedPage','13');
  expect(parsedCitationPage(params,ir)).toBeUndefined();
});

it('matches each end once on the current physical pages, even across a missing code block', () => {
  const a = 'The first coherent paragraph describes the computation cost of one layer per expert.';
  const b = 'The second independent observation reports heterogeneous communication bandwidth.';
  const q = a + ' pseudocode omitted from parsed blocks ' + b;
  const ir = {pages:[{index:10},{index:11},{index:12}], blocks:[
    {id:'a',page:10,type:'text',text:a},{id:'x',page:11,type:'code'},
    {id:'b',page:11,type:'text',text:b},
  ]} as PdfIRDocument;
  expect(citationSpan(q, ir)).toEqual([11,12]);
  expect(citationSpan(q, {...ir, blocks:[...ir.blocks,ir.blocks[0]]})).toBeUndefined();
  expect(citationSpan(q, {...ir, blocks:[...ir.blocks].reverse()})).toBeUndefined();
  expect(citationSpan(q, {...ir, pages:ir.pages.slice(1)})).toBeUndefined();
  expect(citationSpan(a, ir)).toBeUndefined();
  expect(citationSpan(q, {...ir,evidenceParts:[{parent_block_id:'b',page:12,text:b}]})).toBeUndefined();
  expect(citationSpan(q, {...ir,evidenceParts:[{parent_block_id:'a',page:11,text:a}]})).toEqual([12]);
});
