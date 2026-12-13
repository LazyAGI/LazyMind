import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import MarkdownViewer from "./index";
import { PaperCitationNavigation, parsePaperCitation } from "./paperCitation";

describe("paper answer citations", () => {
  it("opens page and verbatim excerpt references from rendered answer Markdown", () => {
    const navigate = vi.fn();
    const view = render(<PaperCitationNavigation.Provider value={navigate}>
      <MarkdownViewer>{"作者报告了 “consistent gains” [第 3 页](#paper-page-3)。另见[原文](#paper-quote-consistent%20gains)。"}</MarkdownViewer>
    </PaperCitationNavigation.Provider>);
    fireEvent.click(view.getByRole("button", {name:"第 3 页"}));
    fireEvent.click(view.getByRole("button", {name:"原文"}));
    expect(navigate.mock.calls).toEqual([[{page:3}], [{quote:"consistent gains"}]]);
  });

  it("ignores invalid and off-document targets", () => {
    for (const target of ["https://example.org/#paper-page-3", "#paper-page-0", "#paper-page-1.5", "#paper-quote-%"]) {
      expect(parsePaperCitation(target)).toBeUndefined();
    }
  });
});
