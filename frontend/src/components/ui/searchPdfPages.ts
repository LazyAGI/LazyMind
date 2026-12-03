export interface PdfSearchPage {
  page: number;
  count: number;
}

interface SearchablePdf {
  numPages: number;
  getPage(page: number): Promise<{ getTextContent(): Promise<{ items: unknown[] }> }>;
}

function normalize(value: string) {
  return value.normalize("NFKC").toLowerCase().replace(/[\s\u00ad]/gu, "");
}

const pageTextCache = new WeakMap<SearchablePdf, Map<number, Promise<string>>>();

function pageText(pdf: SearchablePdf, page: number): Promise<string> {
  let pages = pageTextCache.get(pdf);
  if (!pages) { pages = new Map(); pageTextCache.set(pdf, pages); }
  let text = pages.get(page);
  if (!text) {
    text = pdf.getPage(page).then(source => source.getTextContent()).then(content =>
      normalize(content.items.map(item => item && typeof item === "object" && "str" in item
        ? String(item.str) : "").join("")));
    pages.set(page, text);
    void text.catch(() => pages?.delete(page));
  }
  return text;
}

export async function searchPdfPages(pdf: SearchablePdf, query: string, signal: AbortSignal): Promise<PdfSearchPage[]> {
  const needle = normalize(query.trim());
  if (!needle || signal.aborted) return [];
  const hits: PdfSearchPage[] = [];
  for (let page = 1; page <= pdf.numPages && !signal.aborted; page++) {
    const text = await pageText(pdf, page);
    if (signal.aborted) return [];
    let count = 0;
    for (let offset = text.indexOf(needle); offset >= 0; offset = text.indexOf(needle, offset + needle.length)) count++;
    if (count) hits.push({page, count});
  }
  return signal.aborted ? [] : hits;
}
