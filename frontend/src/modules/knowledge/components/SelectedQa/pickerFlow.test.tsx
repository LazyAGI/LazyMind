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
