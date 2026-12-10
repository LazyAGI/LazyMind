import { render } from "@testing-library/react";
import { expect, it } from "vitest";
import MarkdownViewer from "./index";

it("renders the PagedAttention TeX delimiters used in chat replies", () => {
  const source = String.raw`设第 \(b\) 块的第 \(r\) 个有效 token 的分数为：

\[
s_{b,r}=\frac{q^\top k_{b,r}}{\sqrt d}
\]

统一归一化：

\[Z=\sum_b\sum_{r\in\text{valid}(b)}\exp(s_{b,r})\]

再计算：

\[
\begin{aligned}
o &= \sum_b\sum_{r\in\mathrm{valid}(b)}\\
  &\quad \frac{\exp(s_{b,r})}{Z}v_{b,r}
\end{aligned}
\]`;
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  expect(container.querySelectorAll(".katex")).toHaveLength(5);
  expect(container.querySelectorAll(".katex-display")).toHaveLength(3);
  expect(container.querySelector(".katex-error")).toBeNull();
  expect(container.querySelectorAll("mfrac")).toHaveLength(2);
});

it("keeps existing dollar math, code and unpaired delimiters intact", () => {
  const inline = String.raw`\(\$x\) $HOME`;
  const fenced = String.raw`\[ \frac{x}{y} \] $dollar$`;
  const source = [
    "Inline: $x^2$ and \`" + inline + "\`",
    "",
    "$$",
    "y^2",
    "$$",
    "",
    "\`\`\`text",
    fenced,
    "\`\`\`",
    "",
    String.raw`Unpaired \(expression`,
  ].join("\n");
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  expect(container.querySelectorAll(".katex")).toHaveLength(2);
  expect(container.querySelector("code")).toHaveTextContent(inline);
  expect(container.querySelector("pre")).toHaveTextContent(fenced);
  expect(container).toHaveTextContent("Unpaired (expression");
});
