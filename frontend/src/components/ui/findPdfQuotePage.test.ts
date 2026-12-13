import { expect, it, vi } from "vitest";
import { findPdfQuotePage } from "./findPdfQuotePage";

it("finds a passage across PDF text runs and stops at the first match", async () => {
  const getPage = vi.fn(async (page: number) => ({
    getTextContent: async () => ({items: page === 2 ? [{str:"Efﬁcient"}, {str:"attention"}] : [{str:"Introduction"}]})
  }));
  const pdf = {getPage, numPages: 3};
  expect(await findPdfQuotePage(pdf, "efficient attention", new AbortController().signal)).toBe(2);
  expect(getPage).toHaveBeenCalledTimes(2);
  const cancelled = new AbortController();
  cancelled.abort();
  expect(await findPdfQuotePage(pdf, "Introduction", cancelled.signal)).toBeUndefined();
  expect(getPage).toHaveBeenCalledTimes(2);
});
