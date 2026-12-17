import { ConfigProvider } from "antd";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import { libraryFixture, paperFixture } from "../../paper/__tests__/fixtures";
import SelectedQa from "./index";

// Keep the actual catalog pagination, summary decoder, material index, nested
// picker, locked list and request encoder. Stub only transports and model UI.
const api = vi.hoisted(() => ({ list: vi.fn(), search: vi.fn(), get: vi.fn(), send: vi.fn() }));
vi.mock("@/components/request", () => ({BASE_URL:"", axiosInstance:{get:api.get}}));
vi.mock("@/components/auth", () => ({AgentAppsAuth:{getSessionIdentity:()=>"reader",getAuthHeaders:()=>({})}}));
vi.mock("@/modules/chat/utils/request", () => ({KnowledgeBaseServiceApi:()=>({datasetServiceListDatasets:api.list})}));
vi.mock("@/modules/chat/components/ChatModelSelector", () => ({default:()=>null}));
vi.mock("../../utils/request", () => ({DocumentServiceApi:()=>({documentServiceSearchDocuments:api.search})}));
vi.mock("@/modules/chat/utils/sse", () => ({ Method:{POST:"POST"}, SSE:class {
  constructor(_url:string, private options:{payload:string}){}
  stream(){api.send(JSON.parse(this.options.payload));}
  close(){}
}}));
beforeEach(() => {
  installDesktopTestDOM();
  const getStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => getStyle(element));
  api.list.mockResolvedValueOnce({data:{datasets:[{dataset_id:"docs",display_name:"笔记"}],next_page_token:"next"}})
    .mockResolvedValueOnce({data:{datasets:[{dataset_id:"papers",display_name:"专题",scene:"academic_papers"}]}});
  render(<ConfigProvider theme={{token:{motion:false}}}><SelectedQa
    sources={[{dataset_id:"origin",document_id:"same",file_name:"base.pdf"}]}
    current={()=>true} close={vi.fn()} onAccessFailure={vi.fn()} zh/></ConfigProvider>);
  fireEvent.click(screen.getByText("添加材料"));
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks(); });

async function select(name:string) {
  fireEvent.mouseDown(screen.getByRole("combobox"));
  fireEvent.click(await screen.findByText(name,{selector:".ant-select-item-option-content"}));
}

it("uses the selected document from page two and the verified primary from another collection despite colliding IDs", async () => {
  const data = libraryFixture({papers:[paperFixture({metadata:{title:"Primary",authors:["研究甲"]}}),paperFixture({id:"broken",metadata:{title:"Broken"}})]});
  data.attachments.forEach((file,i)=>{
    file.contentRef = "same";
    file.contentHash = "c".repeat(64);
    file.available = !i;
    data.papers[i].attachmentIds.unshift("extra"+i);
  });
  data.attachments.unshift(...data.attachments.map((file,i)=>({...file,id:"extra"+i,available:true,isPrimary:false,contentRef:"supplement"})));
  api.get.mockResolvedValue({data:{data,summary_only:true,can_write:false,active:false}});
  api.search.mockResolvedValueOnce({data:{total_size:25,documents:Array.from({length:24},(_,i)=>({dataset_id:"docs",document_id:String(i),display_name:i+".md"}))}})
    .mockResolvedValueOnce({data:{total_size:25,documents:[{dataset_id:"docs",document_id:"same",display_name:"p2.md"}]}});
  await select("笔记");
  await screen.findByText("0.md");
  expect(api.list).toHaveBeenLastCalledWith({pageSize:100,pageToken:"next"},expect.anything());
  fireEvent.click(screen.getByText("2",{selector:".ant-pagination-item a"}));
  fireEvent.click(await screen.findByText("p2.md"));
  expect(JSON.parse(atob(api.search.mock.lastCall![0].searchDocumentsRequest.page_token))).toEqual({Start:24,Limit:24,TotalCount:25});
  await select("专题");
  expect(await screen.findByText("没有可用主件")).toBeInTheDocument();
  expect(api.get).toHaveBeenCalledWith("/api/core/academic/library",expect.objectContaining({params:{target_dataset_id:"papers",include_processing:false}}));
  fireEvent.change(screen.getByPlaceholderText(/搜索标题/),{target:{value:"研究甲"}});
  await waitFor(()=>expect(screen.queryByText("没有可用主件")).toBeNull());
  fireEvent.click(await screen.findByText("Primary"));
  fireEvent.click(screen.getByText(/添加所选/));
  await waitFor(()=>expect(screen.getAllByRole("dialog")).toHaveLength(1));
  const modal = within(screen.getByRole("dialog"));
  expect(modal.getByText("材料 · 3/12")).toBeInTheDocument();
  fireEvent.change(modal.getByRole("textbox",{name:"输入问题"}),{target:{value:"比较"}});
  fireEvent.click(modal.getByRole("button",{name:/发\s*送/}));
  expect(api.send.mock.lastCall![0].document_context.document_set).toEqual([
    {dataset_id:"origin",document_id:"same"},{dataset_id:"docs",document_id:"same"},
    {dataset_id:"papers",document_id:"same",source_sha256:"c".repeat(64)},
  ]);
  expect(api.search).toHaveBeenCalledTimes(2);
  expect(api.get).toHaveBeenCalledOnce();
});

it("uses the primary PDF version even when the record and an older attachment match another version", async () => {
  const data = libraryFixture({ papers: [paperFixture({
    metadata: { title: "Versioned study", identifiers: { arxiv: "2407.08608v1" } }, arxivVersion: "v1",
  })] });
  const primary = data.attachments[0];
  Object.assign(primary, { contentRef: "pdf-v2", sourceProvider: "arxiv", sourceVersion: "v2", contentHash: "d".repeat(64) });
  data.papers[0].attachmentIds.push("old");
  data.attachments.push({ ...primary, id: "old", isPrimary: false, contentRef: "pdf-v1", sourceVersion: "v1" });
  api.get.mockResolvedValue({ data: { data, can_write: false, active: false } });
  await select("专题");
  await screen.findByText("Versioned study");
  const search = screen.getByPlaceholderText(/搜索标题/);
  fireEvent.change(search, { target: { value: "2407.08608v1" } });
  expect(await screen.findByText("没有匹配的材料")).toBeInTheDocument();
  expect(screen.queryByText("Versioned study")).toBeNull();
  fireEvent.change(search, { target: { value: "Versioned study v1" } });
  await screen.findByText("没有匹配的材料");
  fireEvent.change(search, { target: { value: "https://arxiv.org/pdf/2407.08608v2.pdf" } });
  fireEvent.click(await screen.findByText("Versioned study"));
  fireEvent.click(screen.getByText(/添加所选/));
  await waitFor(() => expect(screen.getAllByRole("dialog")).toHaveLength(1));
  fireEvent.change(screen.getByRole("textbox", { name: "输入问题" }), { target: { value: "总结" } });
  fireEvent.click(screen.getByRole("button", { name: /发\s*送/ }));
  expect(api.send.mock.lastCall![0].document_context.document_set[1]).toEqual({
    dataset_id: "papers", document_id: "pdf-v2", source_sha256: "d".repeat(64),
  });
});

it.each([
  ["unknown version", { sourceVersion: undefined }],
  ["conflicting URL", { sourceUrl: "https://arxiv.org/pdf/2407.08608v1.pdf" }],
  ["other paper", { sourceUrl: "https://arxiv.org/abs/2307.08691v2" }],
  ["implicit fallback", { isPrimary: false }],
  ["filename only", { sourceVersion: undefined, name: "2407.08608v2.pdf" }],
] as const)("excludes unverified editions on versioned search (%s)", async (_, changes) => {
  const data = libraryFixture({ papers: [paperFixture({
    metadata: { title: "Unverified study", identifiers: { arxiv: "2407.08608v2" } },
  })] });
  Object.assign(data.attachments[0], { contentRef: "doc", sourceVersion: "v2", sourceProvider: "arxiv" }, changes);
  api.get.mockResolvedValue({ data: { data, can_write: false, active: false } });
  await select("专题");
  await screen.findByText("Unverified study");
  fireEvent.change(screen.getByPlaceholderText(/搜索标题/), { target: { value: "2407.08608v2" } });
  expect(await screen.findByText("没有匹配的材料")).toBeInTheDocument();
  expect(api.send).not.toHaveBeenCalled();
});
