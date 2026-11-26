import { render } from "@testing-library/react";
import { expect, it } from "vitest";
import HtmlBlock from "./HtmlBlock";
import MarkdownViewer from "./index";
import { PaperExplainerPreviewContext } from "./PaperExplainerPreviewContext";

const html = '<!doctype html><html lang="zh" data-lazymind-technical-explainer><body><button>Next</button></body></html>';

it.each([["````", "```"], ["~~~", "```"]])("preserves script bytes inside %s, including shorter fence examples", (fence, example) => {
  const runtime = ["/*", example, "*/", "const ns = 'http://www.w3.org/2000/svg';"].join("\n");
  const document = html.replace("</body>", `<script>${runtime}</script></body>`);
  const markdown = [fence + "html", document, fence, "", "Outside https://outside.example"].join("\n");
  const view = render(<PaperExplainerPreviewContext.Provider value><MarkdownViewer>{markdown}</MarkdownViewer></PaperExplainerPreviewContext.Provider>);
  expect(view.container.querySelector("iframe")?.getAttribute("srcdoc")).toContain(`<script>${runtime}</script>`);
  expect(view.getByRole("link", { name: "https://outside.example" })).toHaveAttribute("href", "https://outside.example");
});

it("leaves a URL verbatim in an unfinished streaming code fence", () => {
  const literal = "visit('https://inside.example/test')";
  const view = render(<MarkdownViewer isStreaming>{["~~~text", literal].join("\n")}</MarkdownViewer>);
  expect(view.container.querySelector("pre")).toHaveTextContent(literal);
  expect(view.container.querySelector("pre")?.textContent).not.toContain("[https://");
});

it("renders a completed paper explainer in an opaque iframe with inline scripts and blocked network resources", () => {
  const view = render(<PaperExplainerPreviewContext.Provider value><HtmlBlock code={html} /></PaperExplainerPreviewContext.Provider>);
  const iframe = view.container.querySelector("iframe");
  expect(iframe).toHaveAttribute("sandbox", "allow-scripts");
  expect(iframe?.getAttribute("srcdoc")).toContain("default-src 'none'");
  expect(iframe?.getAttribute("srcdoc")).toContain("<button>Next</button>");
  view.rerender(<PaperExplainerPreviewContext.Provider value><HtmlBlock code={html} isStreaming /></PaperExplainerPreviewContext.Provider>);
  expect(view.container.querySelector("iframe")).toBeNull();
  view.rerender(<HtmlBlock code={html} />);
  expect(view.container.querySelector("iframe")).toHaveAttribute("sandbox", "allow-same-origin");
});
