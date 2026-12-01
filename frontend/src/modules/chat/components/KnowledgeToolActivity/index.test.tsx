import { fireEvent, render, screen } from "@testing-library/react";
import { createInstance } from "i18next";
import { I18nextProvider } from "react-i18next";
import zh from "@/i18n/locales/zh-CN";
import { describe, expect, it } from "vitest";
import KnowledgeToolActivity from ".";
import { activityState, parseToolActivity } from "./activity";

const locale = createInstance();
void locale.init({ lng: "zh-CN", resources: { "zh-CN": { translation: zh } }, initImmediate: false });
const renderActivity = (ui: React.ReactNode) => render(<I18nextProvider i18n={locale}>{ui}</I18nextProvider>);

const call = '<tool_call>{"id":"one","name":"read_source","arguments":{"source_id":"attachment-1","visual_page":3}}</tool_call>';
const result = '<tool_result>{"id":"one","name":"read_source","result":{"name":"mHC.pdf","physical_page":3,"observation":"四路残差进入聚合节点"}}</tool_result>';

describe("knowledge tool activity", () => {
  const event = (name: string, args: Record<string, unknown>, value?: unknown) =>
    '<tool_call>' + JSON.stringify({ id: name, name, arguments: args }) + '</tool_call>'
    + (value === undefined ? '' : '<tool_result>' + JSON.stringify({ id: name, name, result: { ok: true, value } }) + '</tool_result>');

  it("shows generic file calls with their paths and numbered read windows", () => {
    const raw = event("read", { path: "/sources/paper.txt", offset: 20 }, {
      path: "/sources/paper.txt", text: "20: evidence", offset: 20, end_line: 20, total_lines: 80, next_offset: 21,
    }) + event("write", { path: "/work/notes.md", content: "Notes" })
      + event("edit", { path: "/work/index.html", old_text: "old", new_text: "new" });
    renderActivity(<KnowledgeToolActivity raw={raw} streaming />);
    expect(screen.getByText("读取文件")).toBeInTheDocument();
    expect(screen.getByText("/sources/paper.txt")).toBeInTheDocument();
    expect(screen.getByText("第 20–20 行")).toBeInTheDocument();
    expect(screen.getByText("/work/notes.md")).toBeInTheDocument();
    expect(screen.getByText("/work/index.html")).toBeInTheDocument();
  });

  it("displays file listings, search results and image observations safely", () => {
    const raw = event("list", { path: "/work" }, { entries: [{path:"/work/a.html",name:"a.html",kind:"file"}], next_page_token: "next" })
      + event("grep", { path: "/sources", pattern: "evidence" }, { matches: [{ path: "/sources/paper.txt", line: 20, text: "evidence" }], next_offset: 1 })
      + event("view_image", { path: "/sources/paper.pdf", page: 3, question: "What is shown?" }, { observation: "A graph", physical_page: 3, source_note: "PDF" })
      + event("publish", { path: "/work/a.html", title: "A" }, "Published")
      + event("write", { path: "/work/b.html", content: '<img src=x onerror="alert(1)">' }, { path: "/work/b.html" });
    const { container } = renderActivity(<KnowledgeToolActivity raw={raw} streaming={false} />);
    expect(screen.getByText("查看文件")).toBeInTheDocument();
    expect(screen.getByText("搜索文件")).toBeInTheDocument();
    expect(screen.getByText("查看图像")).toBeInTheDocument();
    expect(screen.getByText("发布讲解")).toBeInTheDocument();
    expect(screen.getByText("第 3 页")).toBeInTheDocument();
    for (const details of container.querySelectorAll("li > details")) {
      (details as HTMLDetailsElement).open = true;
      fireEvent(details, new Event("toggle"));
    }
    expect(screen.getByText("文件列表")).toBeVisible();
    expect(screen.getByText("匹配内容")).toBeVisible();
    expect(screen.getByText("A graph")).toBeVisible();
    expect(screen.getByText("Published")).toBeVisible();
    expect(screen.getByText('<img src=x onerror="alert(1)">')).toBeVisible();
    expect(container.querySelector("img")).toBeNull();
  });

  it("pairs by identity and handles streaming, failure and restored unfinished calls", () => {
    expect(activityState(parseToolActivity(call)[0], true)).toBe("running");
    expect(activityState(parseToolActivity(call)[0], false)).toBe("stopped");
    expect(parseToolActivity(call + result + call)).toHaveLength(1);
    const failed = '<tool_result>{"id":"one","name":"read_source","result":{"ok":false,"error":"missing PDF"}}</tool_result>';
    expect(activityState(parseToolActivity(call + failed)[0], false)).toBe("failed");
    expect(parseToolActivity(call + '<tool_result>{')).toHaveLength(1);
  });

  it("shows a localized source and page, then exposes safe readable details", () => {
    const { container } = renderActivity(<KnowledgeToolActivity raw={call + result} streaming={false} />);
    expect(screen.getByText("读取资料")).toBeInTheDocument();
    expect(screen.getByText("mHC.pdf")).toBeInTheDocument();
    expect(screen.getByText("第 3 页")).toBeInTheDocument();
    expect(screen.getByText("已完成")).toBeInTheDocument();
    const details = container.querySelector("details")!;
    details.open = true;
    fireEvent(details, new Event("toggle"));
    expect(screen.getByText("四路残差进入聚合节点")).toBeInTheDocument();
    expect(screen.getByText("输入参数")).toBeInTheDocument();
    expect(screen.getByText("返回结果")).toBeInTheDocument();
  });

  it("never executes source HTML and preserves error details", () => {
    const raw = '<tool_call>' + JSON.stringify({id:"w",name:"write_section",arguments:{key:"intro",html:'<img src=x onerror="alert(1)">'}}) + '</tool_call>';
    const { container } = renderActivity(<KnowledgeToolActivity raw={raw} streaming />);
    const details = container.querySelector("details")!;
    details.open = true; fireEvent(details, new Event("toggle"));
    expect(container.querySelector("img")).toBeNull();
    expect(screen.getByText('<img src=x onerror="alert(1)">')).toBeInTheDocument();
  });
  it("shows continuation range and keeps metadata behind disclosure", () => {
    const raw = '<tool_call>' + JSON.stringify({id:"r",name:"inspect_document",arguments:{view:"reading",offset:10}}) + '</tool_call>'
      + '<tool_result>' + JSON.stringify({id:"r",name:"inspect_document",result:{text:"这一段正文",offset:10,total_chars:100,next_offset:15}}) + '</tool_result>';
    const { container } = renderActivity(<KnowledgeToolActivity raw={raw} streaming />);
    expect(screen.getByText("正文 11–15 / 100 字符")).toBeInTheDocument();
    const details = container.querySelector("details")!;
    details.open = true; fireEvent(details, new Event("toggle"));
    expect(screen.getByText("这一段正文")).toBeVisible();
    expect(screen.getByText("下一段位置")).not.toBeVisible();
  });

  it("resolves source names while visual reading is still running", () => {
    const sources = '<tool_result>' + JSON.stringify({id:"sources",name:"list_sources",result:{attachments:[{id:"attachment-1",name:"mHC.pdf"}]}}) + '</tool_result>';
    renderActivity(<KnowledgeToolActivity raw={sources + call} streaming />);
    expect(screen.getByText("mHC.pdf")).toBeInTheDocument();
    expect(screen.getByText("执行中")).toBeInTheDocument();
  });

  it("recognizes exact native search gateways and provider methods only", () => {
    for (const provider of ["GoogleSearch", "BingSearch", "BochaSearch", "TavilySearch", "KeenableSearch"]) {
      for (const name of [`get_${provider}_methods`, `${provider}_search`, `${provider}_get_content`, `${provider}_get_contents`]) {
        expect(parseToolActivity(event(name, {}))).toHaveLength(1);
      }
    }
    expect(parseToolActivity(event("get_WebSearchToolkit_methods", {}))).toHaveLength(1);
    expect(parseToolActivity(event("url_fetch", {}))).toHaveLength(1);
    for (const name of ["Unknown_search", "Unknown_get_content", "get_Unknown_methods", "evil_GoogleSearch_search"]) {
      expect(parseToolActivity(event(name, {}))).toHaveLength(0);
    }
  });

  it("keeps partial, unavailable, wrapped failure and truncated search results distinct from success", () => {
    for (const [value, state] of [
      [{ status: "partial", items: [{ title: "background" }] }, "partial"],
      [{ status: "unavailable", items: [] }, "unavailable"],
      [{ status: "error", message: "failed" }, "failed"],
      [{ status: "failed", message: "failed" }, "failed"],
      [{ items: [], truncated: true }, "partial"],
    ] as const) {
      const item = parseToolActivity(event("KeenableSearch_search", { query: "paper" }, value))[0];
      expect(item).toBeDefined();
      expect(activityState(item, false)).toBe(state);
    }
  });

  it("shows localized web activities, query and URL summaries and safe partial results", () => {
    const unsafe = '<img src=x onerror="alert(1)">';
    const raw = event("get_WebSearchToolkit_methods", {})
      + event("KeenableSearch_search", { query: "paper evidence" }, {
        status: "partial", items: [{ title: unsafe, url: "javascript:alert(1)", snippet: "background only" }],
        limitations: "不能验证最新数据", reason: "rate_limited",
      })
      + event("url_fetch", { url: "https://example.org/paper" }, { title: "Paper", content: unsafe })
      + event("TavilySearch_get_contents", { urls: ["https://example.org/one", "https://example.org/two"] });
    const { container } = renderActivity(<KnowledgeToolActivity raw={raw} streaming={false} />);
    expect(screen.getByText("发现搜索工具")).toBeInTheDocument();
    expect(screen.getByText("搜索网络")).toBeInTheDocument();
    expect(screen.getAllByText("读取网页")).toHaveLength(2);
    expect(screen.getByText("paper evidence")).toBeInTheDocument();
    expect(screen.getByText("https://example.org/paper")).toBeInTheDocument();
    expect(screen.getByText("https://example.org/one, https://example.org/two")).toBeInTheDocument();
    expect(screen.getByText("部分结果")).toBeInTheDocument();
    for (const details of container.querySelectorAll("li > details")) {
      (details as HTMLDetailsElement).open = true;
      fireEvent(details, new Event("toggle"));
    }
    expect(screen.getByText("不能验证最新数据")).toBeVisible();
    expect(screen.getByText(/background only/)).toBeVisible();
    expect(container.querySelector("img, a[href^='javascript:']")).toBeNull();
  });

});
