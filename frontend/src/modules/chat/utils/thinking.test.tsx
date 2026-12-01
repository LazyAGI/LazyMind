import { render } from "@testing-library/react";
import { expect, it } from "vitest";
import MarkdownViewer from "../components/MarkdownViewer";
import { formatThinkingForDisplay } from "./thinking";

it("renders signed line counts in the default tool result preview", () => {
  const text = formatThinkingForDisplay(
    '<tp>正在编辑文件 **/work/article.html**。</tp><trp>已完成编辑。 +3 −0\n</trp>',
  );
  const { container } = render(<MarkdownViewer>{text}</MarkdownViewer>);
  expect(container.querySelector("strong")).toHaveTextContent("/work/article.html");
  expect(container.querySelector(".tool-lines-added")).toHaveTextContent("+3");
  expect(container.querySelector(".tool-lines-removed")).toHaveTextContent("−0");
});
