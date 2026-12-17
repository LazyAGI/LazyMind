import type { Doc } from "@/api/generated/core-client";
import { DocumentServiceApi } from "@/modules/knowledge/utils/request";

// Core caps search pages at 1000, regardless of the requested page size.
// Never present an incomplete set as the full folder for a batch operation.
export async function folderDocuments(dataset: string, folder: string, keyword: string, current: () => boolean) {
  const documents: Doc[] = [];
  const ids = new Set<string>();
  const tokens = new Set<string>();
  let token = "";
  let total: number | undefined;
  do {
    if (!current()) throw new Error("Document request superseded");
    if (tokens.has(token)) throw new Error("Repeated folder cursor");
    tokens.add(token);
    const { data } = await DocumentServiceApi().documentServiceSearchDocuments({
      dataset,
      searchDocumentsRequest: {
        parent: "", p_id: folder, keyword, page_size: 1000,
        ...(token && { page_token: token }),
      },
    });
    total ??= data.total_size;
    if (data.total_size != null && total !== data.total_size || data.next_page_token && !data.documents?.length) {
      throw new Error("Folder contents changed");
    }
    for (const doc of data.documents ?? []) {
      if (!doc.document_id || ids.has(doc.document_id)) throw new Error("Folder contents changed");
      ids.add(doc.document_id);
      documents.push(doc);
    }
    token = data.next_page_token || "";
    if (!token && total != null && total !== documents.length) {
      throw new Error("Incomplete folder listing");
    }
  } while (token);
  return documents;
}
