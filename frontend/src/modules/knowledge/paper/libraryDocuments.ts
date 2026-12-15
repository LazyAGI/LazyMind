import type { DocumentAcademic } from '../api/paperWorkflows';
import type { Attachment, PaperLibraryData } from './libraryModel';
import { isStoredPdfAttachment } from './paperFilters';

export function primaryPaperIdentity(primary?: Attachment) {
  const state = primary?.academicState;
  return state && state.document_id === primary?.contentRef ? state : undefined;
}

// Resolve among all attached files before excluding missing originals. A
// readable supplement cannot stand in for a user-selected version.
export function resolvePrimaryPdf(attachments: Attachment[]) {
  const chosen = attachments.find(item => item.kind === 'pdf' && item.isPrimary);
  if (chosen && !isStoredPdfAttachment(chosen)) return { unavailablePrimary: chosen, primary: undefined };
  return { primary: chosen || attachments.find(isStoredPdfAttachment), unavailablePrimary: undefined };
}

export function paperDocument(data: PaperLibraryData, id: string): DocumentAcademic | undefined {
  const paper = data.papers.find(item => item.id === id);
  if (!paper) return undefined;
  const ids = new Set(paper.attachmentIds);
  const attached = data.attachments.filter(item => item.paperId === id && ids.has(item.id));
  const state = primaryPaperIdentity(resolvePrimaryPdf(attached).primary);
  return state ? { state, is_important: !!paper.important } : undefined;
}
