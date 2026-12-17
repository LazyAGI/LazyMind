import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import FileViewer from "./index";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));
vi.mock("@/components/auth", () => ({
  AgentAppsAuth: { getAuthHeaders: () => ({}) },
}));
vi.mock("@/components/request", () => ({ localizeErrorCode: (code: string) => code }));
vi.mock("@/modules/knowledge/utils/request", () => ({ normalizeProxyableUrl: (url: string) => url }));
const pdfProps = vi.hoisted(() => ({ current: {} as Record<string, unknown> }));
vi.mock("@/components/ui", () => ({
  RenderPdf: (props: Record<string,unknown>) => { pdfProps.current=props; return null; },
  exportPdfAsImagePdf: vi.fn(),
  isLearningActionCompatible: () => false,
}));
vi.mock("./renderers", () => {
  const Preview = () => <p>Use capabilities to describe provider behavior.</p>;
  return {
    RenderMarkdown: Preview,
    RenderTxt: Preview,
    RenderHtml: Preview,
    RenderWord: Preview,
    RenderExcel: Preview,
    RenderPpt: Preview,
  };
});

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue({
    ok: true,
    arrayBuffer: async () => new ArrayBuffer(1),
  }));
});
afterEach(() => {
  cleanup();
  window.getSelection()?.removeAllRanges();
  vi.unstubAllGlobals();
});

async function selectPreviewText() {
  const paragraph = await screen.findByText("Use capabilities to describe provider behavior.");
  const range = document.createRange();
  range.setStart(paragraph.firstChild!, 4);
  range.setEnd(paragraph.firstChild!, 16);
  window.getSelection()?.addRange(range);
  fireEvent.mouseUp(paragraph, { clientX: 200, clientY: 100 });
}

describe("document preview selection questions", () => {
  it.each(["md", "txt", "html", "docx", "pptx"])(
    "offers a %s selection question even when translation is not configured",
    async (extension) => {
      const onAsk = vi.fn();
      render(<FileViewer
        file={`https://example.test/source.${extension}`}
        fileName={`source.${extension}`}
        onPdfSelection={onAsk}
        onPdfTranslateSelection={vi.fn()}
        translationConfigured={false}
      />);
      await selectPreviewText();

      const askButton = screen.getByRole("button", { name: "knowledge.askPdfSelection" });
      expect(askButton).toBeEnabled();
      fireEvent.mouseDown(askButton);
      fireEvent.mouseUp(askButton);
      fireEvent.click(askButton);

      expect(onAsk).toHaveBeenCalledOnce();
      expect(onAsk).toHaveBeenCalledWith({
        text: "capabilities",
        context: "Use capabilities to describe provider behavior.",
        page: 1,
      });
      expect(window.getSelection()?.toString()).toBe("");
      expect(screen.queryByRole("button", { name: "knowledge.askPdfSelection" })).not.toBeInTheDocument();
    },
  );

  it("offers selection questions without requiring a translation callback", async () => {
    render(<FileViewer file="https://example.test/source.md" fileName="source.md" onPdfSelection={vi.fn()} />);
    await selectPreviewText();
    expect(screen.getByRole("button", { name: "knowledge.askPdfSelection" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "knowledge.translateSelection" })).not.toBeInTheDocument();
  });

  it("keeps the existing translation action when no question callback is supplied", async () => {
    const onTranslate = vi.fn();
    render(<FileViewer
      file="https://example.test/source.txt"
      fileName="source.txt"
      onPdfTranslateSelection={onTranslate}
      translationConfigured
    />);
    await selectPreviewText();
    expect(screen.queryByRole("button", { name: "knowledge.askPdfSelection" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "knowledge.translateSelection" }));
    expect(onTranslate).toHaveBeenCalledOnce();
    expect(onTranslate).toHaveBeenCalledWith({ text: "capabilities", page: 1 });
  });

  it("offers the vocabulary action when a phrase is selected", async () => {
    const onAddVocabularySelection = vi.fn();
    render(<FileViewer file="https://example.test/source.txt" fileName="source.txt" onPdfTranslateSelection={vi.fn()} onAddVocabularySelection={onAddVocabularySelection} translationConfigured />);
    const paragraph = await screen.findByText("Use capabilities to describe provider behavior.");
    const range = document.createRange();
    range.setStart(paragraph.firstChild!, 4);
    range.setEnd(paragraph.firstChild!, 29);
    window.getSelection()?.addRange(range);
    fireEvent.mouseUp(paragraph, { clientX: 200, clientY: 100 });
    const vocabularyButton = screen.getByRole("button", { name: "加入生词" });
    fireEvent.click(vocabularyButton);
    expect(onAddVocabularySelection).toHaveBeenCalledOnce();
    expect(onAddVocabularySelection.mock.calls[0][0].text).toContain("capabilities to describe");
  });

  it("does not offer a question for a selection extending outside the document preview", async () => {
    render(<><FileViewer file="https://example.test/source.md" fileName="source.md" onPdfSelection={vi.fn()} /><p>Outside preview</p></>);
    const paragraph = await screen.findByText("Use capabilities to describe provider behavior.");
    const outside = screen.getByText("Outside preview");
    const range = document.createRange();
    range.setStart(paragraph.firstChild!, 4);
    range.setEnd(outside.firstChild!, 7);
    window.getSelection()?.addRange(range);
    fireEvent.mouseUp(paragraph);
    expect(screen.queryByRole("button", { name: "knowledge.askPdfSelection" })).not.toBeInTheDocument();
  });
});


it("forwards source outline callbacks and repeated navigation requests to the PDF reader",async()=>{
 const onChange=vi.fn();const props={file:"https://example.test/source.pdf",fileName:"source.pdf",onPdfIRDocumentChange:onChange};
 const {rerender}=render(<FileViewer {...props} pdfNavigateTo={{id:"source-block",requestId:1}}/>);
 await waitFor(()=>expect(pdfProps.current).toMatchObject({onPdfIRDocumentChange:onChange,pdfNavigateTo:{id:"source-block",requestId:1}}));
 rerender(<FileViewer {...props} pdfNavigateTo={{id:"source-block",requestId:2}}/>);
 await waitFor(()=>expect(pdfProps.current.pdfNavigateTo).toEqual({id:"source-block",requestId:2}));
});

it('keeps the library action during PDF fetching and after fetch failure',async()=>{
 let reject!:(reason:Error)=>void;
 vi.stubGlobal('fetch',vi.fn(()=>new Promise((_resolve,fail)=>{reject=fail})));
 const back=vi.fn();
 render(<FileViewer file="https://example.test/missing.pdf" fileName="missing.pdf" pdfHeaderStart={<button onClick={back}>Library</button>}/>);
 expect(screen.getAllByRole('button',{name:'Library'})).toHaveLength(1);
 reject(new Error('offline'));
 await screen.findByText('2000509');
 expect(screen.getAllByRole('button',{name:'Library'})).toHaveLength(1);
 fireEvent.click(screen.getByRole('button',{name:'Library'}));expect(back).toHaveBeenCalledOnce();
});
it('keeps the library action when PDF data is absent',()=>{
 render(<FileViewer fileName="empty.pdf" pdfHeaderStart={<button>Library</button>}/>);
 expect(screen.getAllByRole('button',{name:'Library'})).toHaveLength(1);
});
it('renders a document-menu slot during PDF loading',()=>{
 render(<FileViewer fileName="empty.pdf" pdfHeaderStart={<button>Library</button>} pdfHeaderEnd={<button>Document menu</button>}/>);
 expect(screen.getByRole('button',{name:'Document menu'})).toBeInTheDocument();
});

it('updates selectable PDF text independently of selection actions', async () => {
 const props={file:'https://example.test/translated.pdf',fileName:'translated.pdf'};
 const {rerender}=render(<FileViewer {...props} pdfToolbarMode="navigation" pdfSelectableText/>);
 await waitFor(()=>expect(pdfProps.current).toMatchObject({pdfSelectableText:true,pdfToolbarMode:'navigation'}));
 expect(pdfProps.current.onAskSelection).toBeUndefined();
 expect(pdfProps.current.onTranslateSelection).toBeUndefined();
 rerender(<FileViewer {...props} pdfToolbarMode="full" pdfSelectableText={false}/>);
 await waitFor(()=>expect(pdfProps.current).toMatchObject({pdfSelectableText:false,pdfToolbarMode:'full'}));
});

it("uses the verified PDF extension and checks actual bytes before rendering a renamed source",async()=>{
  pdfProps.current={};
  const hash="6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d";
  render(<FileViewer file="https://example.test/renamed:download" fileName="study" originalExtension="pdf" expectedSha256={hash}/>);
  await waitFor(()=>expect(pdfProps.current.pdfSourceHash).toBe(hash));
  expect(fetch).toHaveBeenCalledOnce();
});

it.each(["pdf","md","txt"] as const)("blocks changed %s bytes before any renderer sees them",async extension=>{
  pdfProps.current={};
  const failed = vi.fn();
  render(<FileViewer file="https://example.test/stale:download" fileName="renamed" originalExtension={extension}
    expectedSha256={"b".repeat(64)} onPreviewError={failed}/>);
  await waitFor(()=>expect(failed).toHaveBeenCalledOnce());
  expect(screen.getByText(/原件版本与问答记录不一致/)).toBeInTheDocument();
  expect(screen.queryByText(/Use capabilities/)).toBeNull();
  expect(pdfProps.current).toEqual({});
  expect(fetch).toHaveBeenCalledOnce();
});
