import { useModelSelectionStore } from "@/modules/chat/store/modelSelection";
import { ConfigProvider, message } from "antd";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import { askSelectedQa, readSelectedQa, selectedScope, type SelectedSource } from "../../api/selectedQa";
import { sourceForDoc, sourceForPaper } from "./sources";
import SelectedQa from "./index";

const api = vi.hoisted(() => ({
  catalog: vi.fn(), saveDefault: vi.fn(), saveConversation: vi.fn(),
  get: vi.fn(), stream: vi.fn(), streamClose: vi.fn(), close: vi.fn(), access: vi.fn(), current: vi.fn(),
}));
vi.mock("@/modules/chat/components/ChatModelSelector/api", () => ({
  fetchChatModelCatalog: api.catalog, updateDefaultChatModel: api.saveDefault, updateConversationChatModel: api.saveConversation,
}));
vi.mock("react-i18next", () => ({useTranslation: () => ({i18n:{language:"zh"},t:(key:string, params?:{model:string}) => params?.model || key})}));
vi.mock("@/components/request", () => ({ BASE_URL: "", axiosInstance: { get: api.get }}));
vi.mock("@/components/auth", () => ({ AgentAppsAuth: { getAuthHeaders: () => ({}) }}));
vi.mock("@/modules/chat/utils/sse", () => ({
  Method: { POST: "POST" },
  SSE: class {
    constructor(private url: string, private options: object) {}
    stream() { api.stream(this.url, this.options); }
    close() { api.streamClose(); }
  },
}));
const pdf: SelectedSource = {dataset_id:"A", document_id:"shared", file_name:"a.pdf", datasetName:"库甲",source_sha256:"a".repeat(64)};
const txt: SelectedSource = {dataset_id:"B",document_id:"shared", file_name:"b.txt", datasetName:"库乙"};
const md: SelectedSource = {dataset_id:"A",document_id:"md", file_name:"notes.md"};
vi.mock("./MoreSources", () => ({default: ({onAdd}:{onAdd:(sources:SelectedSource[])=>void}) =>
  <button onClick={() => onAdd([txt])}>添加材料</button>}));
const detail = (files: SelectedSource[]) => ({data:{conversation:{conversation_id:"thread",document_context:{paper_assistant:true,document_set:files}}}});
const id = () => JSON.parse(api.stream.mock.lastCall![1].payload).conversation_id;
const click = (name: string|RegExp) => fireEvent.click(screen.getByRole("button",{name}));
function mount(sources = [pdf,txt]) {
  return render(<ConfigProvider theme={{token:{motion:false}}}><SelectedQa sources={sources} zh current={api.current}
    close={api.close} onAccessFailure={api.access}/></ConfigProvider>);
}
function ask(question = "what?") {
  fireEvent.change(screen.getByRole("textbox",{name:"输入问题"}), {target:{value:question}});
  click(/发\s*送/);
}
async function result(data: unknown) {
  await act(async () => api.stream.mock.lastCall![1].callbacks.message({data:JSON.stringify({result:data})}));
}
beforeEach(() => {
  installDesktopTestDOM();
  // Do not leave Ant Design's global notification timers alive after JSDOM exits.
  vi.spyOn(message, "success").mockImplementation(() => undefined as never);
  vi.spyOn(message, "warning").mockImplementation(() => undefined as never);
  const getStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => getStyle(element));
  api.current.mockReturnValue(true);
  api.catalog.mockImplementation(() => new Promise(() => {}));
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks(); });

it("locks the exact ordered originals, accepts only in-scope citations, and sends no general chat tools or search config", async () => {
  mount([pdf, md, pdf, { ...txt, document_id:"folder", unavailable:"请展开并勾选文件" }]);
  expect(screen.getAllByRole("checkbox")).toHaveLength(3);
  expect(screen.getByText(/已排除 1 项/)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("checkbox",{name:"notes.md"}));
  click("添加材料");
  ask();
  expect(api.stream).toHaveBeenCalledTimes(1);
  const conversation = id();
  const expected = { conversation_id:conversation, query:"what?", stream:true, surface:"knowledge_document_preview",
    document_context:{paper_assistant:true,document_set:[
      {dataset_id:"A", document_id:"shared", source_sha256:pdf.source_sha256}, {dataset_id:"B",document_id:"shared"},
    ]}};
  expect(api.stream.mock.calls[0][0]).toBe("/api/core/conversations:chat");
  expect(JSON.parse(api.stream.mock.calls[0][1].payload)).toEqual(expected);
  expect(screen.queryByRole("checkbox")).toBeNull();
  expect(screen.queryByText("添加材料")).toBeNull();
  await result({conversation_id:conversation,delta:"discard"});
  await result({delta_mode:"replace",delta:"[p.4](/lib/knowledge/knowledge/A/shared?evidencePage=4) [txt](/lib/knowledge/knowledge/B/shared) "});
  await result({delta:"[other](/lib/knowledge/knowledge/A/md) [x](https://example.org) ![bad](https://example.org/track) [p.0](/lib/knowledge/knowledge/A/shared?evidencePage=0)"});
  await result({runtime_event:{type:"run_finished",data:{status:"completed"}}});
  expect(screen.getByRole("link",{name:"p.4"})).toHaveAttribute("href",`/lib/knowledge/knowledge/A/shared?evidencePage=4&qaConversation=${conversation}`);
  expect(screen.getByRole("link",{name:/a\.pdf/})).toHaveAttribute("href",`/lib/knowledge/knowledge/A/shared?qaConversation=${conversation}`);
  expect(screen.getByRole("link",{name:"txt"})).toHaveAttribute("target","_blank");
  expect(screen.queryByRole("link",{name:/^(other|x|p\.0)$/})).toBeNull();
  expect(screen.queryByRole("img",{name:"bad"})).toBeNull();
  expect(screen.queryByText(/discard/)).toBeNull();
  ask("why?");
  expect(JSON.parse(api.stream.mock.lastCall![1].payload)).toEqual({...expected, query:"why?"});
  await result({delta:"continued",finish_reason:"FINISH_REASON_STOP"});
  expect(screen.getByText("continued")).toBeInTheDocument();
  click("新建问答");
  expect(screen.getByRole("checkbox",{name:"a.pdf"})).toBeChecked();
  expect(screen.queryByText("continued")).toBeNull();
  ask();
  expect(id()).not.toBe(conversation);
});

it("checks ordered scope before loading all transcript pages and resumes with verified versions", async () => {
  api.get.mockResolvedValueOnce({data:{conversations:[{conversation_id:"thread",display_name:"先前的提问"}]}})
    .mockResolvedValueOnce(detail([pdf,{...txt,source_sha256:"b".repeat(64)}]))
    .mockResolvedValueOnce({data:{history:[{id:"2",query:"followup",result:"[original](/lib/knowledge/knowledge/B/shared)"}],next_page_token:"older"}})
    .mockResolvedValueOnce({data:{history:[{id:"2",query:"followup"},{id:"1",query:"start",result:"first"}]}});
  mount(); click("本组历史");
  fireEvent.click(await screen.findByText("先前的提问"));
  expect(await screen.findByText("first")).toBeInTheDocument();
  expect(screen.getAllByRole("article").map(article=>article.textContent)).toEqual(["startfirst","followuporiginal"]);
  expect(screen.getByRole("link",{name:"original"})).toHaveAttribute("href","/lib/knowledge/knowledge/B/shared?qaConversation=thread");
  expect(api.get.mock.calls.map(([url])=>url)).toEqual(["/api/core/conversations","/api/core/conversations/thread:detail",
    "/api/core/conversations/thread:history","/api/core/conversations/thread:history"]);
  expect(api.get.mock.calls[0][1].params).toMatchObject({view:"document_set_history",document_set:JSON.stringify(selectedScope([pdf,txt]))});
  expect(screen.queryByRole("checkbox")).toBeNull();
  ask("第三轮");
  const body = JSON.parse(api.stream.mock.lastCall![1].payload);
  expect(body.conversation_id).toBe("thread");
  expect(body.document_context.document_set[1].source_sha256).toBe("b".repeat(64));
});

it.each(["wrong-order","wrong-hash","unscoped"])("refuses %s history before reading messages",async reason=>{
  const docs = reason==="wrong-order" ? [txt,pdf] : reason==="wrong-hash" ? [{...pdf,source_sha256:"changed"},txt] : [];
  api.get.mockResolvedValueOnce(detail(docs));
  await expect(readSelectedQa("thread",[pdf,txt],new AbortController().signal)).rejects.toMatchObject({status:409});
  expect(api.get).toHaveBeenCalledTimes(1);
});

it.each([403,409])("does not retry as general chat when the source becomes unavailable (%s)", async status => {
  mount(); ask();
  await act(async () => api.stream.mock.lastCall![1].callbacks.error({status}));
  if (status === 403) { expect(message.warning).toHaveBeenCalledOnce(); expect(api.access).toHaveBeenCalledOnce(); expect(api.close).toHaveBeenCalledOnce(); }
  else { expect(screen.getByText(/原件或会话已变化/)).toBeInTheDocument(); expect(screen.getByRole("textbox",{name:"输入问题"})).toBeDisabled(); }
  expect(api.stream).toHaveBeenCalledTimes(1);
});

it("requires an explicit subset for more than twelve files and renders only one page", () => {
  mount(Array.from({length: 2500}, (_,i)=>({...txt,document_id:String(i),file_name:`${i}.txt`})));
  expect(screen.getAllByRole("checkbox")).toHaveLength(30);
  expect(screen.getByText("材料 · 0/12")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("checkbox",{name:"2.txt"}));
  ask();
  expect(JSON.parse(api.stream.mock.lastCall![1].payload).document_context.document_set).toEqual([{dataset_id:"B",document_id:"2"}]);
});

it("rejects invalid paths, empty, duplicate or oversized scopes before opening the stream", () => {
  for (const files of [[],[txt,txt], [{...pdf,document_id:"../other"}], [{...txt,unavailable:"bad"}],
    Array.from({length:13},(_,i)=>({...txt,document_id:String(i)}))]) {
    expect(() => askSelectedQa("thread",files,"question",new AbortController().signal,vi.fn())).toThrow();
  }
  expect(api.stream).not.toHaveBeenCalled();
});

it("excludes mixed unsupported, oversized and missing originals without guessing a primary", () => {
  const file = {document_id:"d",display_name:"d.md"};
  expect(sourceForDoc(file,"A","docs",true).unavailable).toBeUndefined();
  expect(sourceForDoc({...file,document_size:9*1048576},"A","docs",true).unavailable).toContain("8 MB");
  expect(sourceForDoc({...file,display_name:"doc.xlsx"},"A","docs",true).unavailable).toBeTruthy();
  expect(() => sourceForDoc({...file,dataset_id:"B"},"A","docs",true)).toThrow();
  expect(sourceForPaper(undefined,"paper","A","papers",true).unavailable).toContain("主件");
});

it("aborts the stream on exit and ignores late content",async()=>{
  const view=mount();ask();
  view.unmount();
  await waitFor(()=>expect(api.streamClose).toHaveBeenCalledOnce());
  await result({delta:"late",finish_reason:"FINISH_REASON_STOP"});
  expect(screen.queryByText("late")).toBeNull();
});

it("uses the normal selector as a private draft and sends the override on the first request only", async () => {
  api.catalog.mockResolvedValue({
    selection:{mode:"fixed",model_id:"default",provider_name:"OpenAI",model_name:"Default",version:1},
    providers:[{id:"openai",name:"OpenAI",models:[
      {id:"default",name:"Default",current:true,availability:"available"},
      {id:"alternate",name:"Alternate",availability:"available"},
    ]}],switch_allowed:true,auto_available:true,
  });
  const view = mount();
  fireEvent.click(await screen.findByRole("button",{name:/Default/}));
  fireEvent.click(await screen.findByRole("button",{name:/Alternate/}));
  expect(api.saveConversation).not.toHaveBeenCalled();
  expect(api.saveDefault).not.toHaveBeenCalled();
  expect(useModelSelectionStore.getState().selections.__new_chat__).toBeUndefined();
  ask();
  expect(JSON.parse(api.stream.mock.lastCall![1].payload).initial_model_selection).toMatchObject({model_id:"alternate",mode:"fixed"});
  await result({delta:"answered",finish_reason:"FINISH_REASON_STOP"});
  ask("continue");
  expect(JSON.parse(api.stream.mock.lastCall![1].payload).initial_model_selection).toBeUndefined();
  view.unmount();
  expect(Object.keys(useModelSelectionStore.getState().selections)).toHaveLength(0);
});

it("prevents competing turns while a reopened conversation is generating and can refresh it", async () => {
  api.get.mockResolvedValueOnce({data:{conversations:[{conversation_id:"thread",display_name:"正在生成"}]}})
    .mockResolvedValueOnce(detail([pdf])).mockResolvedValueOnce({data:{history:[{query:"ask",run_status:"generating"}]}})
    .mockResolvedValueOnce(detail([pdf])).mockResolvedValueOnce({data:{history:[{query:"ask",run_status:"completed",result:"finished"}]}});
  mount([pdf]); click("本组历史");
  fireEvent.click(await screen.findByText("正在生成"));
  const refresh = await screen.findByRole("button",{name:"刷新回答"});
  expect(screen.getByRole("textbox",{name:"输入问题"})).toBeDisabled();
  fireEvent.click(refresh);
  await screen.findByText("finished");
  expect(screen.getByRole("textbox",{name:"输入问题"})).not.toBeDisabled();
});

it("sends the displayed order after reselecting the first candidate", () => {
  mount();
  const first = screen.getByRole("checkbox", { name: "a.pdf" });
  fireEvent.click(first);
  fireEvent.click(first);
  expect(screen.getAllByRole("checkbox").map(box => box.getAttribute("aria-label"))).toEqual(["a.pdf", "b.txt"]);
  ask();
  expect(JSON.parse(api.stream.mock.lastCall![1].payload).document_context.document_set).toEqual(selectedScope([pdf, txt]));
});

it("replaces a deselected candidate in place when adding a new version of the same document", () => {
  mount([{ ...txt, file_name: "old.txt", source_sha256: "c".repeat(64) }, pdf]);
  fireEvent.click(screen.getByRole("checkbox", { name: "old.txt" }));
  click("添加材料");
  expect(screen.getAllByRole("checkbox").map(box => box.getAttribute("aria-label"))).toEqual(["b.txt", "a.pdf"]);
  ask();
  expect(JSON.parse(api.stream.mock.lastCall![1].payload).document_context.document_set).toEqual(selectedScope([txt, pdf]));
});
