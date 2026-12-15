import { describe, expect, it } from 'vitest';
import { libraryFixture } from './__tests__/fixtures';
import { paperDocument } from './libraryDocuments';

describe('paper document selection and explicit restoration', () => {
  it('keeps the pending primary identity until another PDF becomes primary', () => {
    const data = libraryFixture();
    data.attachments[0].contentRef = 'pending';
    data.attachments[0].academicState = { document_id: 'pending', kind: 'unknown', status: 'pending', paper_id: '', manual: false };
    data.attachments.push({ ...data.attachments[0], id: 'confirmed', isPrimary: false, contentRef: 'pdf', academicState: { document_id: 'pdf', kind: 'paper', status: 'succeeded', paper_id: 'work', manual: true } });
    data.papers[0].attachmentIds.push('confirmed');
    expect(paperDocument(data, data.papers[0].id)?.state.document_id).toBe('pending');
    data.attachments[0].isPrimary = false;
    data.attachments[1].isPrimary = true;
    expect(paperDocument(data, data.papers[0].id)?.state.document_id).toBe('pdf');
    data.attachments[1].available = false;
    expect(paperDocument(data, data.papers[0].id)).toBeUndefined();
    // Only legacy records with no explicit primary can default to the first PDF.
    data.attachments[1].isPrimary = false;
    expect(paperDocument(data, data.papers[0].id)?.state.document_id).toBe('pending');
  });
  it('does not select an unassociated original file', () => {
    const data = libraryFixture();
    data.attachments[0].contentRef = 'raw';
    data.attachments[0].academicState = { document_id: 'raw', kind: 'paper', status: 'succeeded', paper_id: 'paper', manual: true };
    data.papers[0].attachmentIds = [];
    expect(paperDocument(data, 'paper')).toBeUndefined();
  });
});

it('does not replace an unuploaded Zotero primary with the only uploaded supplement', () => {
  const data = libraryFixture();
  const first = data.attachments[0];
  Object.assign(first, {isPrimary:true, source:'zotero', available:true, contentRef:undefined});
  data.attachments.push({...first, id:'other', isPrimary:false, contentRef:'other',
    academicState:{document_id:'other', kind:'paper', status:'succeeded', manual:true, paper_id:'x'}});
  data.papers[0].attachmentIds.push('other');
  expect(paperDocument(data, data.papers[0].id)).toBeUndefined();
});
