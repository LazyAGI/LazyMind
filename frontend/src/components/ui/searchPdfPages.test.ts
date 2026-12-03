import { describe, expect, it } from "vitest";
import { searchPdfPages } from "./searchPdfPages";

describe("searchPdfPages", () => {
  it("finds matching pages across PDF text spans without duplicate page stops", async () => {
    const pdf = {
      numPages: 3,
      getPage: async (page: number) => ({
        getTextContent: async () => ({ items: page === 1
          ? [{ str: "Activa" }, { str: "tion checkpointing" }, { str: " and activation" }]
          : page === 3 ? [{ str: "ACTIVATION in appendix" }] : [{ str: "Unrelated" }] }),
      }),
    };
    const result = await searchPdfPages(pdf, "activation", new AbortController().signal);
    expect(result).toEqual([{ page: 1, count: 2 }, { page: 3, count: 1 }]);
  });

  it("stops between pages when a newer query cancels the scan", async () => {
    const controller = new AbortController();
    const visited: number[] = [];
    const pdf = {
      numPages: 4,
      getPage: async (page: number) => {
        visited.push(page);
        if (page === 1) controller.abort();
        return { getTextContent: async () => ({ items: [{ str: "target" }] }) };
      },
    };
    expect(await searchPdfPages(pdf, "target", controller.signal)).toEqual([]);
    expect(visited).toEqual([1]);
  });

  it("reuses extracted page text for the next query in the same PDF", async () => {
    let reads = 0;
    const pdf = { numPages: 2, getPage: async (page: number) => ({
      getTextContent: async () => { reads++; return { items: [{ str: `alpha beta page ${page}` }] }; },
    }) };
    const signal = new AbortController().signal;
    expect(await searchPdfPages(pdf, "alpha", signal)).toHaveLength(2);
    expect(await searchPdfPages(pdf, "beta", signal)).toHaveLength(2);
    expect(reads).toBe(2);
  });
});
