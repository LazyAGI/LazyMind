import type { PaperLibraryData, PaperRecord } from "../../paper/model";
import { isStoredPdfAttachment } from "../../paper/paperFilters";
import type { Doc } from "@/api/generated/knowledge-client";
import type { Doc as CoreDoc } from "@/api/generated/core-client";
import type { Attachment } from "../../paper/libraryModel";
import type { SelectedSource } from "../../api/selectedQa";

export function selectedPrimary({ attachments }: Pick<PaperLibraryData, "attachments">, paper: PaperRecord) {
  const ids = new Set(paper.attachmentIds);
  const pdfs = attachments.filter(file => file.paperId === paper.id && ids.has(file.id) && file.kind === "pdf");
  return pdfs.find(file => file.isPrimary) || pdfs.find(isStoredPdfAttachment);
}

// Only parse a whole identifier. A version in a filename, title, citation,
// repository URL or arbitrary DOI suffix is not evidence for this record.
const identifier = /^(?:https?:\/\/(?:www\.|export\.)?arxiv\.org\/(?:abs|pdf|html)\/|arxiv:\s*|(?:(?:https?:\/\/(?:dx\.)?doi\.org\/|doi:\s*))?10\.48550\/arxiv\.)?((?:\d{4}\.\d{4,5}|[a-z][a-z.-]*\/\d{7}))(v[1-9]\d{0,14})?(?:\.pdf)?(?:[?#].*)?$/i;

export function arxivReference(value?: string) {
  const match = typeof value === 'string' && value.trim().match(identifier);
  return match ? { base: match[1].toLowerCase(), version: match[2]?.toLowerCase() } : undefined;
}

function paperReference(item: PaperRecord) {
  const { arxiv, doi } = item.metadata.identifiers;
  const fromId = arxivReference(arxiv);
  const fromDoi = doi && /10\.48550\/arxiv\./i.test(doi) ? arxivReference(doi) : undefined;
  const base = (fromId || fromDoi)?.base;
  if (!base) return;
  const saved = /^v[1-9]\d{0,14}$/i.test(item.arxivVersion || '') ? item.arxivVersion?.toLowerCase() : undefined;
  const versions = new Set([fromId?.version, fromDoi?.version, saved].filter(Boolean));
  const conflict = !!item.associationConflict || versions.size > 1 || !!(fromDoi && fromDoi.base !== base);
  return { base, version: !conflict && (fromId?.version || fromDoi?.version || saved) || undefined, conflict };
}

// Bibliography and attachment have separate lifetimes. Use only a primary
// explicitly bound to this paper. Never transfer a secondary file’s edition.
export function primaryReference(item: PaperRecord, attachment?: Attachment) {
  if (!attachment?.isPrimary || attachment.kind !== 'pdf' || !attachment.contentRef || attachment.available === false ||
    attachment.paperId !== item.id || !item.attachmentIds.includes(attachment.id)) return;
  const ref = paperReference(item);
  if (!ref || ref.conflict) return;
  const state = attachment.academicState;
  if (state && (state.document_id !== attachment.contentRef || state.kind === 'other' ||
    state.paper_id && state.paper_id !== item.academicWorkId)) return;
  const link = /^https?:\/\//i.test(attachment.sourceUrl || '') ? arxivReference(attachment.sourceUrl) : undefined;
  if (link && link.base !== ref.base) return;
  const version = attachment.sourceVersion?.toLowerCase() || link?.version;
  if (!version || !/^v[1-9]\d{0,14}$/.test(version) || link?.version && link.version !== version) return;
  if (!link && !(attachment.sourceProvider === 'arxiv' ||
    attachment.sourceProvider === 'upload' && ref.version === version)) return;
  return ref.base + version;
}

function tooLarge(bytes: number | undefined, pdf: boolean, zh: boolean) {
  const limit = pdf ? 100 : 8;
  return Number(bytes) > limit * 1048576 ? (zh ? `文件超过 ${limit} MB` : `Larger than ${limit} MB`) : undefined;
}

export function sourceForDoc(file: Doc | CoreDoc, dataset: string, datasetName: string, zh: boolean): SelectedSource {
  if (file.dataset_id && file.dataset_id !== dataset) throw new Error("Invalid document scope");
  const name = file.display_name || file.rel_path || "";
  const pdf = file.type === "PDF" || /\.pdf$/i.test(name);
  const text = /\.(md|markdown|txt)$/i.test(name) || ["MD", "TXT", "MARKDOWN"].includes(file.type || "");
  const unavailable = !file.document_id ? (zh ? "文件不可用" : "File unavailable")
    : file.type === "FOLDER" ? (zh ? "请展开并勾选文件" : "Expand and select files")
    : !pdf && !text ? (zh ? "不支持此格式" : "Unsupported format")
    : tooLarge(file.document_size, pdf, zh);
  return { dataset_id: dataset, document_id: file.document_id || "", file_name: name, datasetName, unavailable };
}

export function sourceForPaper(file: Attachment | undefined, title: string, dataset: string, datasetName: string, zh: boolean): SelectedSource {
  return {
    dataset_id: dataset, document_id: file?.contentRef || "", file_name: file?.name || "", title, datasetName,
    source_sha256: file?.contentHash || file?.pdf_structure?.source_sha256,
    unavailable: !file?.contentRef || file.available === false || file.kind !== "pdf"
      ? (zh ? "没有可用主件" : "No available primary PDF") : tooLarge(file.size, true, zh),
  };
}
