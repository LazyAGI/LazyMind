import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import DetailPage from "./DetailPage";
import * as navigation from "@/runtime/externalNavigation";
import { getShowcaseCase, listShowcaseCases, type ShowcaseCase } from "./api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    i18n: { language: "zh-CN", resolvedLanguage: "zh-CN" },
    t: (key: string, values?: Record<string, string>) => values?.output || key,
  }),
}));
vi.mock("./api", () => ({
  getShowcaseCase: vi.fn(),
  listShowcaseCases: vi.fn(),
}));

const getShowcaseCaseMock = vi.mocked(getShowcaseCase);
const listShowcaseCasesMock = vi.mocked(listShowcaseCases);

function task(id: string, title: string, resultTitle: string, template = "generic_report_v1") {
  return {
    id,
    title,
    description: `${title} description`,
    output_label: `${title} output`,
    prompt: `${title} prompt`,
    prompt_short: `${title} user task`,
    steps: [{ title: `${title} flow`, description: `${title} flow description` }],
    result: {
      template,
      eyebrow: `${title} eyebrow`,
      title: resultTitle,
      summary: `${title} summary`,
      highlights: [`${title} highlight`],
      product_report: template === "product_report_v1" ? {
        metrics: [{ label: "Configured metric", value: "42", hint: "Configured hint" }],
        sections: [{
          title: "Configured section",
          marker: "number",
          items: [{ label: "Configured label", description: "Configured description" }],
        }],
        deliverables: "Configured deliverables",
      } : undefined,
      html_url: template === "html_preview_v1" ? "/showcase-assets/demo/1.0.0/preview.html" : undefined,
    },
  };
}

function showcaseCase(tasks: ShowcaseCase["tasks"]): ShowcaseCase {
  return {
    id: "demo",
    source_url: "https://skillhub.example/demo",
    title: "Card title",
    description: "Card description",
    detail_title: "Configured detail title",
    detail_description: "Configured detail description",
    category: "Demo",
    featured: true,
    featured_order: 1,
    gallery: true,
    hot: false,
    image_url: "/showcase/demo.png",
    output_label: "Report",
    output_type: "report",
    provider: "SkillHub",
    result_summary: tasks[0].result.summary,
    tasks,
    type: "chat",
  };
}

function LocationProbe() {
  const location = useLocation();
  return <div>{`${location.pathname}${location.search}`}</div>;
}

type DetailInitialEntry = string | {
  pathname: string;
  state?: { showcaseReturnTo?: string };
};

function renderDetail(initialEntry: DetailInitialEntry = "/agent/chat/cases/demo") {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <Routes>
        <Route path="/agent/chat/cases/:caseId" element={<DetailPage />} />
        <Route path="/agent/chat/cases" element={<LocationProbe />} />
        <Route path="/agent/chat/home" element={<LocationProbe />} />
        <Route path="/memory-management/workflows/builtin/:id" element={<LocationProbe />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("Showcase DetailPage", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  beforeEach(() => {
    vi.clearAllMocks();
    listShowcaseCasesMock.mockResolvedValue({ cases: [], categories: [], total: 0 });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn(() => ({ matches: true })),
    });
  });

  it("renders a single-task experience without a task selector", async () => {
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([task("single", "Single", "Single result")]));
    renderDetail();

    expect(await screen.findByText("Configured detail title")).toBeInTheDocument();
    const sourceLink = screen.getByRole("link", { name: "Configured detail title" });
    expect(sourceLink).toHaveAttribute("href", "https://skillhub.example/demo");
    expect(sourceLink).toHaveAttribute("target", "_blank");
    expect(sourceLink).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.queryByText("showcase.chooseTask")).not.toBeInTheDocument();
    expect(await screen.findByText("Single result")).toBeInTheDocument();
  });

  it("keeps a visible back button and returns to the capability entry route", async () => {
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([task("single", "Single", "Single result")]));
    renderDetail({
      pathname: "/agent/chat/cases/demo",
      state: { showcaseReturnTo: "/agent/chat/home?from=featured" },
    });

    const backButton = await screen.findByRole("button", { name: "showcase.detail.back" });
    fireEvent.click(backButton);

    expect(await screen.findByText("/agent/chat/home?from=featured")).toBeInTheDocument();
  });

  it("opens the bound paper workflow from its case details", async () => {
    getShowcaseCaseMock.mockResolvedValue({
      ...showcaseCase([task("outline", "Paper outline", "Paper draft")]),
      type: "workflow",
      workflow_ref: "builtin:paper-writing",
    });
    renderDetail();

    expect(await screen.findByRole("button", { name: "showcase.detail.loadExample" })).toBeEnabled();
    fireEvent.click(screen.getByRole("link", { name: "showcase.detail.viewWorkflow" }));

    expect(await screen.findByText("/memory-management/workflows/builtin/paper-writing")).toBeInTheDocument();
  });

  it("distinguishes Writer examples from the canonical workflow and loads the selected example", async () => {
    const weekly = { name: "inspection-notes.md", url: "/showcase-assets/writer-workflow/2.0.0/inspection-notes.md" };
    const outline = { name: "workshop-outline.md", url: "/showcase-assets/writer-workflow/2.0.0/workshop-outline.md" };
    getShowcaseCaseMock.mockResolvedValue({
      ...showcaseCase([
        { ...task("weekly", "Inspection report", "Example report"), attachments: [weekly] },
        { ...task("outline", "Follow an outline", "Example outline"), attachments: [outline] },
      ]),
      id: "writer-workflow",
      type: "workflow",
      workflow_ref: "builtin:writer-workflow",
    });
    renderDetail();

    expect(await screen.findByRole("link", { name: "showcase.detail.viewWorkflow" }))
      .toHaveAttribute("href", "/memory-management/workflows/builtin/writer-workflow");
    expect(screen.getByRole("heading", { name: "showcase.detail.examplePreview" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: weekly.name })).toHaveAttribute("href", weekly.url);
    fireEvent.click(screen.getByRole("button", { name: /Follow an outline/ }));
    expect(screen.queryByRole("link", { name: weekly.name })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: outline.name })).toHaveAttribute("href", outline.url);
    expect(screen.getByRole("link", { name: "showcase.detail.downloadExampleAttachment" })).toHaveAttribute("download", outline.name);
    fireEvent.click(screen.getByRole("button", { name: "showcase.detail.loadExample" }));

    expect(await screen.findByText("/agent/chat/home?showcase_case=writer-workflow&showcase_task=outline&showcase_entry=work"))
      .toBeInTheDocument();
  });

  it("falls back to the capability center when opened directly", async () => {
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([task("single", "Single", "Single result")]));
    renderDetail();

    fireEvent.click(await screen.findByRole("button", { name: "showcase.detail.back" }));

    expect(await screen.findByText("/agent/chat/cases")).toBeInTheDocument();
  });

  it("shows the final result immediately while the replay runs once", async () => {
    vi.useFakeTimers();
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn(() => ({ matches: false })),
    });
    const animatedTask = task("single", "Single", "Single result");
    animatedTask.steps = [
      { title: "First flow", description: "First flow description" },
      { title: "Second flow", description: "Second flow description" },
    ];
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([animatedTask]));

    renderDetail();
    await act(async () => {
      await Promise.resolve();
    });

    expect(screen.getByText("Single result")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "showcase.detail.viewResult" })).not.toBeInTheDocument();
    const replay = screen.getByRole("list", { name: "showcase.executionFlow" });
    const replayItems = within(replay).getAllByRole("listitem");
    expect(replayItems[0]).toHaveClass("is-active");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(480);
    });
    expect(replayItems[0]).toHaveClass("is-visible");
    expect(replayItems[1]).toHaveClass("is-active");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(420);
    });
    expect(replayItems[1]).toHaveClass("is-visible");
    expect(vi.getTimerCount()).toBe(0);
  });

  it("does not render an internal Skill source as a link", async () => {
    const item = showcaseCase([task("single", "Single", "Single result")]);
    item.source_url = "builtin://featured/market-researcher/skill";
    getShowcaseCaseMock.mockResolvedValue(item);
    renderDetail();

    expect(await screen.findByRole("heading", { name: "Configured detail title" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Configured detail title" })).not.toBeInTheDocument();
  });

  it("navigates to the previous and next featured capabilities", async () => {
    const firstCase = showcaseCase([task("first-task", "First task", "First result")]);
    firstCase.id = "first-case";
    firstCase.title = "First capability";
    firstCase.detail_title = "First detail";
    const secondCase = showcaseCase([task("second-task", "Second task", "Second result")]);
    secondCase.id = "second-case";
    secondCase.title = "Second capability";
    secondCase.detail_title = "Second detail";
    const casesById = new Map([
      [firstCase.id, firstCase],
      [secondCase.id, secondCase],
    ]);
    listShowcaseCasesMock.mockResolvedValue({
      cases: [firstCase, secondCase],
      categories: [],
      total: 2,
    });
    getShowcaseCaseMock.mockImplementation(async (id) => casesById.get(id)!);

    renderDetail("/agent/chat/cases/first-case");

    expect(await screen.findByRole("heading", { name: "First detail" })).toBeInTheDocument();
    const previousButton = await screen.findByRole("button", { name: "showcase.detail.previousCase" });
    const nextButton = await screen.findByRole("button", { name: "showcase.detail.nextCase" });
    const navigation = screen.getByRole("navigation", { name: "showcase.detail.caseNavigation" });
    expect(navigation.parentElement).toHaveClass("showcase-detail-page");
    expect(navigation.previousElementSibling).toHaveClass("showcase-detail-workbench");
    await waitFor(() => expect(nextButton).toBeEnabled());
    expect(previousButton).toBeDisabled();

    fireEvent.click(nextButton);
    expect(await screen.findByRole("heading", { name: "Second detail" })).toBeInTheDocument();
    const returnButton = await screen.findByRole("button", { name: "showcase.detail.previousCase" });
    const finalNextButton = await screen.findByRole("button", { name: "showcase.detail.nextCase" });
    await waitFor(() => expect(returnButton).toBeEnabled());
    expect(finalNextButton).toBeDisabled();

    fireEvent.click(returnButton);
    expect(await screen.findByRole("heading", { name: "First detail" })).toBeInTheDocument();
  });

  it("switches replay and result content for a multi-task experience", async () => {
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([
      task("first", "First", "First result"),
      task("second", "Second", "Second result"),
    ]));
    renderDetail();

    fireEvent.click(await screen.findByRole("button", { name: /Second/ }));
    await waitFor(() => expect(screen.getAllByText("Second flow")).toHaveLength(2));
    expect(await screen.findByText("Second result")).toBeInTheDocument();
  });

  it("launches a workflow detail in the New task entry with its selected demo", async () => {
    const item = showcaseCase([task("single", "Single", "Single result")]);
    item.type = "workflow";
    getShowcaseCaseMock.mockResolvedValue(item);
    renderDetail();

    fireEvent.click(await screen.findByRole("button", { name: "showcase.try" }));

    expect(await screen.findByText(
      "/agent/chat/home?showcase_case=demo&showcase_task=single&showcase_entry=work",
    )).toBeInTheDocument();
  });

  it("uses the mouse wheel to scroll an overflowing task list horizontally", async () => {
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([
      task("first", "First", "First result"),
      task("second", "Second", "Second result"),
    ]));
    renderDetail();

    const taskList = await screen.findByRole("group", { name: "showcase.chooseTask" });
    Object.defineProperties(taskList, {
      clientWidth: { configurable: true, value: 300 },
      scrollWidth: { configurable: true, value: 800 },
      scrollLeft: { configurable: true, value: 0, writable: true },
    });

    const taskSection = taskList.closest(".showcase-detail-tasks");
    expect(taskSection).not.toBeNull();
    fireEvent.wheel(taskSection!, { deltaY: 120 });

    expect(taskList.scrollLeft).toBe(120);
  });

  it("renders product report text entirely from configured slots", async () => {
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([
      task("product", "Product", "Configured product result", "product_report_v1"),
    ]));
    renderDetail();

    expect(await screen.findByText("Configured product result")).toBeInTheDocument();
    expect(screen.getByText("Configured metric")).toBeInTheDocument();
    expect(screen.getByText("Configured section")).toBeInTheDocument();
    expect(screen.getByText("Configured deliverables")).toBeInTheDocument();
  });

  it("opens only links in the active showcase asset through the host", async () => {
    const source = "http://www.news.cn/fortune/";
    const fetchAsset = vi.spyOn(window, "fetch").mockResolvedValue(new Response(
      '<!doctype html><a href="' + source + '">新华网</a><a href="//example.org/report">Report</a><a href="#details">Details</a><a href="file:///tmp/demo">File</a>',
      { headers: { "Content-Type": "text/html" } },
    ));
    const open = vi.spyOn(navigation, "openExternalUrl").mockResolvedValue(undefined);
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([
      task("html", "HTML", "Interactive result", "html_preview_v1"),
    ]));
    try {
      renderDetail();
      const preview = await screen.findByTitle<HTMLIFrameElement>("Interactive result");
      await waitFor(() => expect(preview.srcdoc).toContain('>新华网</a>'));
      expect(fetchAsset).toHaveBeenCalledWith(
        new URL("/showcase-assets/demo/1.0.0/preview.html", location.href).href,
        expect.objectContaining({ credentials: "omit", redirect: "error", signal: expect.any(AbortSignal) }),
      );
      expect(preview).toHaveAttribute("sandbox", "allow-scripts");
      expect(preview.closest(".showcase-result-body")).toHaveClass("is-html-preview");
      const nonce = preview.srcdoc.match(/nonce: "([a-f\d]+)"/)?.[1];
      expect(nonce).toBeTruthy();
      const send = (url: string, origin = "null", frame = preview.contentWindow, token = nonce) =>
        window.dispatchEvent(new MessageEvent("message", {
          origin, source: frame, data: { type: "lazymind-preview-link", nonce: token, url },
        }));
      send(source, location.origin);
      send(source, "null", window);
      send(source, "null", preview.contentWindow, "wrong");
      send("https://unlisted.example/");
      send("file:///tmp/demo");
      send("#details");
      expect(open).not.toHaveBeenCalled();
      send(source);
      send("//example.org/report");
      expect(open.mock.calls).toEqual([[source], [new URL("//example.org/report", location.href).href]]);
    } finally {
      open.mockRestore();
      fetchAsset.mockRestore();
    }
  });

  it("does not fetch a showcase preview outside the pinned asset path", async () => {
    const fetchAsset = vi.spyOn(window, "fetch");
    const result = task("html", "HTML", "Interactive result", "html_preview_v1");
    result.result.html_url = "//outside.example/showcase-assets/demo/1.0.0/preview.html";
    getShowcaseCaseMock.mockResolvedValue(showcaseCase([result]));
    try {
      renderDetail();
      expect(await screen.findByRole("alert")).toHaveTextContent("showcase.detailLoadError");
      expect(screen.queryByTitle("Interactive result")).not.toBeInTheDocument();
      expect(fetchAsset).not.toHaveBeenCalled();
    } finally {
      fetchAsset.mockRestore();
    }
  });

});
