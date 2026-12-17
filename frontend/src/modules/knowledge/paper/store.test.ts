import { describe, expect, it } from "vitest";
import { isPaperLibrary } from "./store";

describe("persisted scene resolution", () => {
 it("recognizes only the server paper scene", () => {
  expect(isPaperLibrary("academic_papers")).toBe(true);
  expect(isPaperLibrary("general")).toBe(false);
  expect(isPaperLibrary("general")).toBe(false);
  expect(isPaperLibrary()).toBe(false);
 });
});

import { vi } from 'vitest';
import { paperFixture, libraryFixture } from './__tests__/fixtures';
import { confirmLibraryPdf, patchLibraryPaper } from './store';
const request = vi.hoisted(() => vi.fn());
vi.mock('@/components/request', () => ({ BASE_URL: '', axiosInstance: { request } }));

describe('restored bibliography write contract', () => {
 it.each(['edit', 'pdf'] as const)('sends supported metadata when performing %s on a restored paper', async operation => {
  const paper = paperFixture({ metadata: { confidence: { title: 0.9 }, identifiers: { doi: '10.1234/a', pmid: '77', isbn: 'book' } } });
  request.mockResolvedValue({ data: { data: libraryFixture({ papers: [paper] }) } });
  if (operation === 'edit') await patchLibraryPaper('library', paper, { metadata: paper.metadata });
  else await confirmLibraryPdf('library', paper, 'document', 'request');
  const payload = request.mock.lastCall![0].data;
  const metadata = operation === 'edit' ? payload.metadata : payload.items[0].paper.metadata;
  expect(metadata).not.toHaveProperty('confidence');
  expect(metadata.identifiers).toEqual({ doi: '10.1234/a' });
  expect(paper.metadata.confidence).toEqual({ title: 0.9 });
  expect(paper.metadata.identifiers.pmid).toBe('77');
 });
});

it('updates note content through the scoped PATCH endpoint without sending its anchor', async()=>{
 const {updateLibraryNote}=await import('./store');
 const data=libraryFixture({papers:[paperFixture()]});request.mockResolvedValue({data:{data}});
 expect(await updateLibraryNote('library','paper/1','note/1','Revised')).toEqual({data});
 expect(request).toHaveBeenLastCalledWith(expect.objectContaining({method:'patch',url:'/api/core/academic/library/papers/paper%2F1/notes/note%2F1',params:{target_dataset_id:'library'},data:{content:'Revised'}}));
});

it('distinguishes adding, replacing one membership and removing only that membership', async () => {
 const { moveLibraryPapers } = await import('./store');
 const paper = paperFixture({ folderId: 'first', collectionIds: ['first', 'second'] });
 request.mockResolvedValue({ data: { data: libraryFixture({ papers: [paper] }) } });
 for (const [target, source] of [['none', ''], ['other', 'second'], [null, 'first']] as const) {
  await moveLibraryPapers('library', [paper], target, source);
  expect(request.mock.lastCall![0].data).toEqual({
   items: [{ id: paper.id, revision: paper.revision }], source_folder_id: source, folder_id: target ?? '',
  });
 }
});

it('hashes unmodified UTF-8 text for conditional changes and never sends the prior note', async()=>{
 const {updateLibraryNote,deleteLibraryNote}=await import('./store');
 request.mockResolvedValue({data:{data:libraryFixture({papers:[paperFixture()]})}});
 const original='> 原文 (第 4 页)\r\n\r\n我的想法 📖  ';
 const expected_content_sha256='1c46baceda3d29f89569b17f4c5a1b98c696e02c1c014fef2f1d5d7d53f6f026';
 await updateLibraryNote('library','paper','note','Revised',original);
 expect(request.mock.lastCall![0].data).toEqual({content:'Revised',expected_content_sha256});
 await deleteLibraryNote('library','paper','note',original);
 expect(request.mock.lastCall![0].data).toEqual({expected_content_sha256});
});
