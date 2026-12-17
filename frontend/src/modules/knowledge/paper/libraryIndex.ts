import { primaryPaperIdentity, resolvePrimaryPdf } from './libraryDocuments';
import type { PaperLibraryData } from './model';
import type { Attachment } from './libraryModel';
import { isReadablePdfAttachment, isStoredPdfAttachment } from './paperFilters';

/** Build once per snapshot instead of scanning the attachment graph for every row. */
export function indexLibrary(data: PaperLibraryData) {
  const papers = new Map(data.papers.map(paper => [paper.id, paper]));
  const memberships = new Map(data.papers.map(paper => [paper.id, new Set(paper.attachmentIds)]));
  const attachments = new Map<string, Attachment[]>();
  const valid: Attachment[] = [];
  const failedIdentities = new Map<string, Attachment>();
  for (const attachment of data.attachments) {
    if (!memberships.get(attachment.paperId)?.has(attachment.id)) continue;
    valid.push(attachment);
    const children = attachments.get(attachment.paperId) || [];
    children.push(attachment); attachments.set(attachment.paperId, children);
    if (attachment.available === false) continue;
    const state = attachment.academicState;
    if (attachment.contentRef && state?.status === 'failed' && !state.manual && !failedIdentities.has(attachment.contentRef)) {
      failedIdentities.set(attachment.contentRef, attachment);
    }
  }
  const materials = new Map(data.papers.map(paper => {
    const attached = attachments.get(paper.id) || [];
    const children = attached.filter(item => item.available !== false);
    const pdfs = children.filter(isStoredPdfAttachment);
    const {primary, unavailablePrimary} = resolvePrimaryPdf(attached);
    return [paper.id, { primary, unavailablePrimary, pdfs, links: children.filter(item => isReadablePdfAttachment(item) && !item.contentRef), supplements: children.filter(item => item.kind !== 'pdf'), attachments: children.length, notes: paper.noteIds.length }];
  }));
  const identities = new Map(data.papers.map(paper => {
    const primary = materials.get(paper.id)?.primary;
    const state = primaryPaperIdentity(primary);
    return [paper.id, state ? { state, is_important: !!paper.important } : undefined];
  }));
  return { papers, materials, identities, failedIdentities, attachments: valid };
}

/** Count each paper once in every ancestor, including multi-collection membership. */
export function indexFolderCounts(data: PaperLibraryData) {
  const folders = new Map(data.folders.map(folder => [folder.id, folder]));
  const counts = new Map(data.folders.map(folder => [folder.id, 0]));
  for (const paper of data.papers) {
    const visited = new Set<string>();
    for (const membership of [paper.folderId, ...(paper.collectionIds || [])]) {
      let id = membership;
      while (id && folders.has(id) && !visited.has(id)) {
        visited.add(id); counts.set(id, (counts.get(id) || 0) + 1);
        id = folders.get(id)?.parentId || null;
      }
    }
  }
  return { folders, counts };
}
