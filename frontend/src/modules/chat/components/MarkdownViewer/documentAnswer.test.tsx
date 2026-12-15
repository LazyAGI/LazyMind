import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import MarkdownViewer from "./index";
import { DocumentAnswer } from "./documentAnswer";
import { PaperCitationNavigation } from "./paperCitation";

afterEach(cleanup);

function answer(text: string, streaming = false) {
  const navigate = vi.fn();
  render(<DocumentAnswer.Provider value>
    <PaperCitationNavigation.Provider value={navigate}>
      <MarkdownViewer IS_STREAMING={streaming}>{text}</MarkdownViewer>
    </PaperCitationNavigation.Provider>
  </DocumentAnswer.Provider>);
  return navigate;
}

const comparison = [
  "| 数字 | 原文对应的实验结果 | 比较对象 / 指标方向 | 精度及配置范围 | 页码 |",
  "|---|---|---|---|---|",
  "| **最高 1.3×** | B200 上 FA4 **前向传播** | cuDNN 9.13.0 | FP16/BF16 | [p. 14](#paper-page-14)、[p. 15](#paper-page-15) |",
  "| 1613 TFLOP/s | 吞吐率 | 绝对值 | 未报告 | [原文](#paper-quote-throughput) |",
].join("\n");

it.each([true, false])("retains native headers and citations in a five-column document answer (streaming=%s)", streaming => {
  const navigate = answer("**不能把 1.3×、2.7× 和 1613 TFLOP/s 当作同一配置的收益相乘。**前两者是加速比。\n\n" + comparison, streaming);
  expect(screen.getByText(/不能把/).tagName).toBe("STRONG");
  expect(screen.getByRole("table")).toHaveAttribute("data-document-rows");
  expect(screen.getAllByRole("columnheader")).toHaveLength(5);
  expect(screen.getAllByRole("cell")).toHaveLength(10);
  const page = screen.getByRole("button", { name: "p. 14" });
  expect(page.closest("td")?.querySelector('[aria-hidden="true"]')).toHaveTextContent("页码");
  fireEvent.click(page);
  fireEvent.click(screen.getByRole("button", { name: "原文" }));
  expect(navigate.mock.calls).toEqual([[{ page: 14 }], [{ quote: "throughput" }]]);
});

it("preserves literal code, escaped markers and incomplete streaming prose", () => {
  answer("`**代码。**保留`\n\n\\*\\*文字。\\*\\*保留\n\n**未完成。*后续", true);
  expect(screen.getByText("**代码。**保留")).toBeVisible();
  expect(screen.getByText("**文字。**保留")).toBeVisible();
  expect(screen.getByText("**未完成。*后续")).toBeVisible();
});

it("leaves other chats and their regular comparison tables unchanged", () => {
  render(<MarkdownViewer>{"**说明。**之后\n\n" + comparison}</MarkdownViewer>);
  expect(screen.getByText("**说明。**之后")).toBeVisible();
  expect(screen.getByRole("table")).not.toHaveAttribute("data-document-rows");
});

it("keeps two-column tables and interactive headers in their original table layout", () => {
  const navigate = answer("| A | B |\n|---|---|\n| 1 | 2 |\n\n| [来源](#paper-page-7) | B | C |\n|---|---|---|\n| 1 | 2 | 3 |");
  for (const table of screen.getAllByRole("table")) expect(table).not.toHaveAttribute("data-document-rows");
  fireEvent.click(screen.getByRole("button", { name: "来源" }));
  expect(navigate).toHaveBeenCalledWith({ page: 7 });
});

it('formats a Chinese emphasis boundary immediately before a measurement', () => {
  answer("**为什么不能相乘？**1.3× 与 2.7× 的基线不同。", false);
  expect(screen.getByText("为什么不能相乘？").tagName).toBe("STRONG");
});
