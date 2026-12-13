interface SearchablePdf {
  numPages: number;
  getPage(page: number): Promise<{ getTextContent(): Promise<{ items: unknown[] }> }>;
}

function normalize(value: string) {
  return value.normalize("NFKC").toLowerCase().replace(/[\s\u00ad]/gu, "");
}

// Used only on click for older parsed documents that carry no page metadata.
export async function findPdfQuotePage(pdf: SearchablePdf, quote: string, signal: AbortSignal) {
  const needle = normalize(quote);
  if (!needle) return;
  for (let page = 1; page <= pdf.numPages && !signal.aborted; page++) {
    const content = await (await pdf.getPage(page)).getTextContent();
    const text = content.items.map(item => item && typeof item === "object" && "str" in item ? String(item.str) : "").join("");
    if (!signal.aborted && normalize(text).includes(needle)) return page;
  }
}
