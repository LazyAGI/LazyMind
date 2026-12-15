import type { PaperLibraryData, PaperRecord } from "../../paper/model";
import { isStoredPdfAttachment } from "../../paper/paperFilters";
import type { Doc } from "@/api/generated/knowledge-client";
import type { Doc as CoreDoc } from "@/api/generated/core-client";
import type { Attachment } from "../../paper/libraryModel";
import type { SelectedSource } from "../../api/selectedQa";

export function selectedPrimary(data: PaperLibraryData, paper: PaperRecord) {
  const ids = new Set(paper.attachmentIds);
  const pdfs = data.attachments.filter(file => file.paperId === paper.id && ids.has(file.id) && file.kind === "pdf");
  return pdfs.find(file => file.isPrimary) || pdfs.find(isStoredPdfAttachment);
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
