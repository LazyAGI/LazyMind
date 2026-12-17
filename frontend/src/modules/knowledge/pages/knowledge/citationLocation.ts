import type { PdfIRBlock, PdfIRDocument } from "../../api/pdfIR";

// Retrieval can merge text across pages. A raw chunk box alone cannot locate a citation.
export function matchesCitationPage(meta: string | undefined, pages: string[]) {
  if (!meta || pages.length !== 1 || !/^[1-9]\d{0,5}$/.test(pages[0])) return false;
  try {
    const { page, bbox, type } = JSON.parse(meta);
    return type === "table" && page === Number(pages[0]) - 1 && Array.isArray(bbox) &&
      bbox.length === 4 && bbox.every(Number.isFinite) && bbox[0] < bbox[2] && bbox[1] < bbox[3];
  } catch {
    return false;
  }
}

export function uniquePassage(text: string, blocks?: PdfIRBlock[]) {
  const normalize = (value: string) => value.replace(/\s+/gu, "");
  const needle = normalize(text);
  if (needle.length < 48 || !blocks) return;
  let found: PdfIRBlock | undefined;
  for (const block of blocks) {
    if (!block.text || !normalize(block.text).includes(needle)) continue;
    if (found) return;
    found = block;
  }
  return found;
}

// Treat this as an approximate reading position. A parsed paragraph can cross a page break.
export function parsedCitationPage(params: URLSearchParams, ir?: PdfIRDocument) {
  if (!ir || params.has("evidencePage") || params.getAll("segement_id").some(Boolean) || params.has("pdf_page") ||
      params.get("from") !== "chat" || params.get("group_name") !== "paper_ir") return;
  const hashes = params.getAll("pdfHash");
  const pages = params.getAll("parsedPage");
  if (hashes.length !== 1 || !/^[a-f0-9]{64}$/.test(hashes[0]) || hashes[0] !== ir.source_sha256 ||
      pages.length !== 1 || !/^[1-9]\d{0,5}$/.test(pages[0])) return;
  const page = Number(pages[0]);
  if (ir.pages.some(p => p.index === page - 1)) return page;
}

// Legacy retrieval chunks may concatenate several blocks. Require independent
// unique bookends in reading order. No inference about where a claim occurs.
export function citationSpan(text: string, ir?: PdfIRDocument): number[] | undefined {
  if (!ir || !text || text.length > 32000) return;
  const fold = (s: string) => s.normalize("NFKC").replace(/\s+/gu, "");
  const query = fold(text);
  if (query.length < 128) return;
  const anchors = [query.slice(0, 64), query.slice(-64)];
  if (anchors[0] === anchors[1] || anchors.some(a => new Set(a).size < 8)) return;
  const parts = new Map<string, {page: number; text: string}[]>();
  for (const part of ir.evidenceParts || []) {
    const list = parts.get(part.parent_block_id) || [];
    list.push(part);
    parts.set(part.parent_block_id, list);
  }
  type Position = { page: number; order: number; offset: number };
  const hits: Position[][] = [[], []];
  let order = 0;
  for (const block of ir.blocks) {
    if (!block.text || !["text", "formula", "code"].includes(block.type)) continue;
    for (const piece of parts.get(block.id) ?? [block]) {
      order++;
      if (!piece.text) continue;
      const content = fold(piece.text);
      for (const [i, anchor] of anchors.entries()) {
        const offset = content.indexOf(anchor);
        if (offset < 0) continue;
        if (hits[i].length || content.indexOf(anchor, offset + 1) >= 0) return;
        hits[i].push({page: piece.page, order, offset});
      }
    }
  }
  const [first, last] = hits.map(list => list[0]);
  if (!first || !last || first.order > last.order ||
      (first.order === last.order && first.offset + 64 > last.offset) ||
      last.page < first.page || last.page > first.page + 1) return;
  const pages = [...new Set([first.page, last.page])];
  if (pages.every(page => ir.pages.some(p => p.index === page))) return pages.map(p => p + 1);
}
