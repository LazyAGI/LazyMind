import { fireEvent, render } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import HtmlBlock from "./HtmlBlock";
import MarkdownViewer from "./index";
import { TopicExplainerPreviewContext } from "./TopicExplainerPreviewContext";

const html = '<!doctype html><html lang="zh" data-lazymind-topic-explainer><body><button>Next</button></body></html>';

it("offers authored source links outside the opaque preview without exposing unsafe protocols", () => {
  const source = html.replace("</body>", '<a href="https://example.org/paper">Original paper</a>'
    + '<a href="https://example.org/paper">Duplicate</a><a href="javascript:alert(1)">Unsafe</a>'
    + '<a href="file:///secret">Local</a><a href="#section">Section</a></body>');
  const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer"><HtmlBlock code={source} /></TopicExplainerPreviewContext.Provider>);
  expect(view.getByRole("link", { name: /Original paper/ })).toHaveAttribute("href", "https://example.org/paper");
  expect(view.getByRole("link", { name: /Original paper/ })).toHaveAttribute("rel", "noopener noreferrer");
  expect(view.getAllByRole("link")).toHaveLength(1);
  expect(view.container.querySelector("iframe")).toHaveAttribute("sandbox", "allow-scripts");
});

it.each([["````", "```"], ["~~~", "```"]])("preserves script bytes inside %s, including shorter fence examples", (fence, example) => {
  const runtime = ["/*", example, "*/", "const ns = 'http://www.w3.org/2000/svg';"].join("\n");
  const document = html.replace("</body>", `<script>${runtime}</script></body>`);
  const markdown = [fence + "html", document, fence, "", "Outside https://outside.example"].join("\n");
  const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer"><MarkdownViewer>{markdown}</MarkdownViewer></TopicExplainerPreviewContext.Provider>);
  expect(view.container.querySelector("iframe")?.getAttribute("srcdoc")).toContain(`<script>${runtime}</script>`);
  expect(view.getByRole("link", { name: "https://outside.example" })).toHaveAttribute("href", "https://outside.example");
});

it("leaves a URL verbatim in an unfinished streaming code fence", () => {
  const literal = "visit('https://inside.example/test')";
  const view = render(<MarkdownViewer isStreaming>{["~~~text", literal].join("\n")}</MarkdownViewer>);
  expect(view.container.querySelector("pre")).toHaveTextContent(literal);
  expect(view.container.querySelector("pre")?.textContent).not.toContain("[https://");
});

it.each(["data-lazymind-topic-explainer", "data-lazymind-technical-explainer"])(
  "isolates completed %s documents only in the topic profile", marker => {
    const source = html.replace("data-lazymind-topic-explainer", marker);
    const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer"><HtmlBlock code={source} /></TopicExplainerPreviewContext.Provider>);
    const iframe = view.container.querySelector("iframe");
    expect(iframe).toHaveAttribute("sandbox", "allow-scripts");
    expect(iframe?.getAttribute("srcdoc")).toContain("default-src 'none'");
    expect(iframe?.getAttribute("srcdoc")).toContain("<button>Next</button>");
    view.rerender(<TopicExplainerPreviewContext.Provider value="topic_explainer"><HtmlBlock code={source} isStreaming /></TopicExplainerPreviewContext.Provider>);
    expect(view.container.querySelector("iframe")).toBeNull();
    view.rerender(<HtmlBlock code={source} />);
    expect(view.container.querySelector("iframe")).toHaveAttribute("sandbox", "allow-same-origin");
  },
);

it("keeps fragment navigation within the interactive preview document", () => {
  const source = html.replace("<button>Next</button>", `
    <a href="#%E5%85%AC%E5%BC%8F"><strong>Find formula</strong></a>
    <a href="#legacy">Find named anchor</a>
    <a href="#missing">Missing target</a>
    <a href="#">Top</a>
    <a href="https://example.test/#公式">External</a>
    <h2 id="公式">Formula</h2><a name="legacy"></a>
  `);
  const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer"><HtmlBlock code={source} /></TopicExplainerPreviewContext.Provider>);
  const srcdoc = view.container.querySelector("iframe")?.getAttribute("srcdoc") || "";
  const testDocument = document.implementation.createHTMLDocument();
  testDocument.body.innerHTML = srcdoc;
  const heading = testDocument.getElementById("公式")!;
  const named = testDocument.querySelector("a[name]")!;
  const headingScroll = vi.fn();
  const namedScroll = vi.fn();
  heading.scrollIntoView = headingScroll;
  named.scrollIntoView = namedScroll;
  const headingFocus = vi.spyOn(heading, "focus");

  for (const script of testDocument.querySelectorAll("script")) {
    new Function("document", script.textContent || "")(testDocument);
  }

  function click(selector: string) {
    const event = new MouseEvent("click", { bubbles: true, cancelable: true });
    testDocument.querySelector(selector)!.dispatchEvent(event);
    return event.defaultPrevented;
  }

  expect(click("strong")).toBe(true);
  expect(headingScroll).toHaveBeenCalledOnce();
  expect(heading.getAttribute("tabindex")).toBe("-1");
  expect(headingFocus).toHaveBeenCalledWith({ preventScroll: true });
  expect(click('a[href="#legacy"]')).toBe(true);
  expect(namedScroll).toHaveBeenCalledOnce();
  expect(click('a[href="#missing"]')).toBe(true);
  expect(click('a[href="#"]')).toBe(true);
  expect(click('a[href^="https"]')).toBe(false);
});

it("opens archived reader outlines with all levels visible and a prose estimate", async () => {
  const { buildTopicExplainerPreview } = await import("./topicExplainerPreview");
  const source = html.replace("<button>Next</button>", `<aside id="lm-reader">
    <details id="lm-reader-menu"><summary>阅读目录<span id="lm-reader-position">旧标题</span></summary>
    <nav><ol><li><a href="#one">标题</a><button data-reader-disclosure aria-expanded="false"></button>
    <ol hidden><li><a href="#two">子节</a></li></ol></li></ol></nav></details></aside>
    <main><h2 id="one">标题</h2><h3 id="two">子节</h3><p>API 缓存</p>
    <button>操作</button><span hidden>隐藏文字</span></main>`);
  const doc = new DOMParser().parseFromString(buildTopicExplainerPreview(source), "text/html");
  const originalLink = doc.querySelector('a[href="#two"]');
  for (const script of doc.querySelectorAll("script")) new Function("document", script.textContent || "")(doc);
  doc.dispatchEvent(new Event("DOMContentLoaded"));
  expect(doc.querySelector("details")?.open).toBe(true);
  expect(doc.querySelector("summary")?.textContent).toBe("目录");
  expect(doc.getElementById("lm-reader-estimate")?.textContent).toBe("本文约7字，讲解约1分钟");
  expect(doc.querySelector('a[href="#two"]')).toBe(originalLink);
  const toggle = doc.querySelector<HTMLButtonElement>("button[data-reader-disclosure]")!;
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  toggle.click();
  expect(toggle.nextElementSibling?.hasAttribute("hidden")).toBe(true);
});

it("shows article content in chat and restores the reader navigation when enlarged", () => {
  const source = html.replace("<button>Next</button>",
    '<aside id="lm-reader"><details open><summary>目录</summary></details></aside><main><h1>正文</h1></main>');
  const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer"><HtmlBlock code={source} /></TopicExplainerPreviewContext.Provider>);
  const inline = view.container.querySelector("iframe")!.srcdoc;
  expect(inline).toContain("<style data-lm-thumbnail>");
  expect(inline).toContain("<h1>正文</h1>");
  fireEvent.click(view.getByRole("button", { name: "全屏预览" }));
  const expanded = view.getByRole("dialog").querySelector("iframe")!.srcdoc;
  expect(expanded).not.toContain("<style data-lm-thumbnail>");
  expect(expanded).toContain("<summary>目录</summary>");
});

it("routes allowed reader links through the host for each active preview frame", async () => {
  const navigation = await import("@/runtime/externalNavigation");
  const open = vi.spyOn(navigation, "openExternalUrl").mockResolvedValue(undefined);
  const source = html.replace("</body>",
    '<a href="https://example.org/paper">Original paper</a><a href="//example.org/related">Related paper</a><a href="#part">Jump</a></body>');
  const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer">
    <HtmlBlock code={source} />
  </TopicExplainerPreviewContext.Provider>);
  const frame = view.container.querySelector("iframe")!;
  const send = (iframe: HTMLIFrameElement, url: string, source = iframe.contentWindow, nonce?: string) => {
    const actualNonce = iframe.srcdoc.match(/nonce: "([a-f\d]+)"/)?.[1];
    expect(actualNonce).toBeTruthy();
    window.dispatchEvent(new MessageEvent("message", {
      origin: "null", source, data: { type: "lazymind-preview-link", nonce: nonce ?? actualNonce, url },
    }));
  };
  try {
    send(frame, "https://example.org/paper", window);
    send(frame, "https://example.org/paper", frame.contentWindow, "wrong");
    send(frame, "https://unlisted.example/paper");
    send(frame, "file:///tmp/paper");
    expect(open).not.toHaveBeenCalled();
    send(frame, "https://example.org/paper");
    fireEvent.click(view.getByRole("button", { name: "全屏预览" }));
    const expanded = view.getByRole("dialog").querySelector("iframe")!;
    send(expanded, "//example.org/related");
    expect(expanded).toHaveAttribute("sandbox", "allow-scripts");
    expect(open.mock.calls).toEqual([["https://example.org/paper"], [new URL("//example.org/related", location.href).href]]);
  } finally {
    open.mockRestore();
  }
});


it("hands off protocol-relative links from the ordinary static HTML preview", async () => {
  const navigation = await import("@/runtime/externalNavigation");
  const open = vi.spyOn(navigation, "openExternalUrl").mockResolvedValue(undefined);
  const view = render(<HtmlBlock code={'<p><a href="//example.org/static">Static source</a></p>'} />);
  const frame = view.container.querySelector("iframe")!;
  const doc = frame.contentDocument!;
  const links = vi.spyOn(doc, "addEventListener");
  fireEvent.load(frame);
  const click = links.mock.calls.find(([type]) => type === "click")?.[1] as EventListener;
  const anchor = doc.createElement("a");
  anchor.setAttribute("href", "//example.org/static");
  const preventDefault = vi.fn();
  click({ type: "click", isTrusted: true, button: 0, target: anchor, preventDefault } as unknown as Event);
  expect(preventDefault).toHaveBeenCalledOnce();
  expect(open).toHaveBeenCalledWith(new URL("//example.org/static", location.href).href);
  open.mockRestore();
});
