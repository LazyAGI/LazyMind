import { expect, it } from 'vitest';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import { indexFolderCounts, indexLibrary } from './libraryIndex';

it('indexes attachments by confirmed owner and ignores detached or unavailable files', () => {
  const data = libraryFixture();
  data.attachments[0].contentRef = "stored";
  data.attachments.push({ ...data.attachments[0], id: 'unconfirmed' });
  expect(indexLibrary(data).materials.get(data.papers[0].id)?.pdfs).toHaveLength(1);
  data.attachments[0].available = false;
  expect(indexLibrary(data).materials.get(data.papers[0].id)?.pdfs).toHaveLength(0);
});
it('deduplicates ancestor counts for papers in several nested collections', () => {
  const data = libraryFixture({ folders: [{ id:'root',name:'Root',parentId:null },{id:'a',name:'A',parentId:'root'},{id:'b',name:'B',parentId:'root'}], papers: [paperFixture({folderId:'a',collectionIds:['a','b','root']})] });
  expect(Object.fromEntries(indexFolderCounts(data).counts)).toEqual({root:1,a:1,b:1});
});
it('indexes ten thousand papers without repeatedly scanning the attachment array', () => {
  const base = libraryFixture();
  const papers = Array.from({length:10000},(_,i)=>paperFixture({id:`p${i}`,attachmentIds:[`a${i}`]}));
  const attachments = papers.map((paper,i)=>({...base.attachments[0],id:`a${i}`,paperId:paper.id}));
  let reads=0;
  const counted = new Proxy(attachments,{get(target,key,receiver){if (typeof key === 'string' && /^\d+$/.test(key)) reads++;return Reflect.get(target,key,receiver);}});
  const index=indexLibrary({...base,papers,attachments:counted});
  expect(index.materials.size).toBe(10000);expect(reads).toBeLessThanOrEqual(10000);
});

it('never substitutes a supplement identity for the PDF opened by the reader', () => {
  const data = libraryFixture();
  const base = data.attachments[0];
  base.contentRef = 'other';
  base.isPrimary = false;
  base.academicState = { kind: 'paper', paper_id: 'work', document_id: 'other', status: 'succeeded', manual: true };
  data.attachments.push({ ...base, id: 'main', isPrimary: true, contentRef: 'main', academicState: undefined });
  data.papers[0].attachmentIds.push('main');
  const index = indexLibrary(data);
  expect(index.materials.get(base.paperId)?.primary?.id).toBe('main');
  expect(index.identities.get(base.paperId)).toBeUndefined();
});

it('reports a failed document once even when a detached copy comes first', () => {
  const data = libraryFixture();
  const file = data.attachments[0];
  file.contentRef = 'doc';
  file.academicState = { document_id: 'doc', status: 'failed', kind: 'unknown', paper_id: '', manual: false };
  data.attachments.unshift({ ...file, id: 'removed', available: false });
  data.attachments.push({ ...file, id: 'another' });
  data.papers[0].attachmentIds.push('another');
  expect([...indexLibrary(data).failedIdentities.values()]).toEqual([file]);
  file.academicState.manual = true;
  expect(indexLibrary(data).failedIdentities.size).toBe(0);
});

it('does not pass a different file to reading, evidence, or task selection after a primary disappears', () => {
  const data = libraryFixture();
  const main = data.attachments[0];
  Object.assign(main, {contentRef:'missing', available:false, isPrimary:true});
  data.attachments.push({...main, id:'other', contentRef:'other', available:true, isPrimary:false,
    academicState:{document_id:'other',kind:'paper',paper_id:'other-work',status:'succeeded',manual:true}});
  data.papers[0].attachmentIds.push('other');
  const index = indexLibrary(data);
  expect(index.materials.get(main.paperId)?.primary).toBeUndefined();
  expect(index.materials.get(main.paperId)?.unavailablePrimary).toBe(main);
  expect(index.identities.get(main.paperId)).toBeUndefined();
  expect(index.materials.get(main.paperId)?.pdfs).toHaveLength(1);
});
