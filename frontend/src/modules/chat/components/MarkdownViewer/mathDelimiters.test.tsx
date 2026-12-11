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

it("keeps a literal currency amount beside explicit math", () => {
  const source = String.raw`Price $10 and \(x^2\).

Existing math $y^2$.`;
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  expect(container.querySelector("p")?.firstChild?.textContent).toBe("Price $10 and ");
  expect([...container.querySelectorAll(".katex annotation")].map(node => node.textContent))
    .toEqual(["x^2", "y^2"]);
});

it("preserves literal TeX delimiters in blockquote code", () => {
  const code = String.raw`\(\alpha\) costs $10`;
  const source = ["> ~~~text", "> " + code, "> ~~~", "", String.raw`Then \(\beta\).`].join("\n");
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  expect(container.querySelector("blockquote pre code")).toHaveTextContent(code);
  expect(container.querySelectorAll(".katex")).toHaveLength(1);
});

it("does not consume a later display formula while an earlier opener is unpaired", () => {
  const source = [String.raw`\[`, "Unpaired paragraph.", "", String.raw`\[x^2\]`].join("\n");
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  expect(container).toHaveTextContent("[ Unpaired paragraph.");
  expect(container.querySelector(".katex-display annotation")).toHaveTextContent("x^2");
  expect(container.querySelector(".katex-error")).toBeNull();
});

it("keeps escaped Markdown link destinations and renders math in link labels", () => {
  const source = String.raw`[paper](https://example.org/paper\(v2\)) and [see \(x^2\)](https://example.org/math).`;
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  const [paper, math] = container.querySelectorAll("a");
  expect(paper).toHaveTextContent("paper");
  expect(paper).toHaveAttribute("href", "https://example.org/paper(v2)");
  expect(math).toHaveAttribute("href", "https://example.org/math");
  expect(math.querySelector(".katex annotation")).toHaveTextContent("x^2");
});

it("preserves literal TeX delimiters in list code", () => {
  const code = String.raw`\(\alpha\) costs $10`;
  const source = ["- ~~~text", "  " + code, "  ~~~"].join("\n");
  const { container } = render(<MarkdownViewer>{source}</MarkdownViewer>);
  expect(container.querySelector("li pre code")).toHaveTextContent(code);
});
