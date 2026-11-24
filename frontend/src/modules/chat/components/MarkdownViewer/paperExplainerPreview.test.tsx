import { render } from "@testing-library/react";
import { expect, it } from "vitest";
import HtmlBlock from "./HtmlBlock";
import { PaperExplainerPreviewContext } from "./PaperExplainerPreviewContext";

const html = '<!doctype html><html lang="zh" data-lazymind-technical-explainer><body><button>Next</button></body></html>';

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
