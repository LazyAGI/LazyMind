import { ConfigProvider } from "antd";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import CollectionEvidence from "./CollectionEvidence";

const api = vi.hoisted(()=>({select:vi.fn(),post:vi.fn(),denied:vi.fn(),close:vi.fn()}));
vi.mock("@/components/request",()=>({BASE_URL:"",axiosInstance:{post:api.post}}));
beforeEach(()=>{
  installDesktopTestDOM();
  const style=window.getComputedStyle.bind(window);
  vi.spyOn(window,"getComputedStyle").mockImplementation(el=>style(el));
});
afterEach(()=>{cleanup();vi.restoreAllMocks();vi.resetAllMocks();});
const digest="c".repeat(64);
const response=(id="a",sha=digest)=>({data:{dataset_id:"ds",results:[{document_id:id,source_sha256:sha,
  status:"ready",count:1,matches:[{page:3,kind:"text",snippet:"Example 17.5%"}]}]}});
function mount(count=1) {
  render(<ConfigProvider theme={{token:{motion:false}}}><CollectionEvidence dataset="ds"
    initial="17.5" current={()=>true} onSelect={api.select} onAccessFailure={api.denied} close={api.close}
    sources={Array.from({length:count},(_,i)=>({title:"Paper "+i,dataset_id:"ds",document_id:String.fromCharCode(97+i),
      file_name:"file.pdf",source_sha256:digest}))}/></ConfigProvider>);
  fireEvent.click(screen.getByRole("button",{name:/查\s*找/}));
}
it("uses the matching page and hands off the exact original revision",async()=>{
  api.post.mockResolvedValue(response());
  mount();
  expect(await screen.findByRole("link")).toHaveAttribute("href","/lib/knowledge/knowledge/ds/a?evidencePage=3&evidenceSha256="+digest);
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.click(screen.getByRole("button",{name:/在论文列表中选中/}));
  await waitFor(()=>expect(api.select).toHaveBeenCalledWith([expect.objectContaining({document_id:"a",source_sha256:digest})]));
});
it("fails closed on changed revision or wrong document",async()=>{
  api.post.mockResolvedValueOnce(response("a","d".repeat(64))).mockResolvedValueOnce(response("b"));
  mount();
  await screen.findByText(/部分原文未能/);
  fireEvent.click(screen.getByRole("button",{name:"继续查找"}));
  await screen.findByText(/部分原文未能/);
  expect(screen.queryByRole("link")).toBeNull();
});
it("reports unavailable sources separately and ignores responses after stop",async()=>{
  let finish!:(v:unknown)=>void;
  api.post.mockResolvedValueOnce({data:{dataset_id:"ds",results:Array.from({length:12},(_,i)=>({
    document_id:String.fromCharCode(97+i),status:"not_requested",count:0}))}}).mockReturnValueOnce(new Promise(r=>{finish=r}));
  mount(13);
  await waitFor(()=>expect(api.post).toHaveBeenCalledTimes(2));
  fireEvent.click(screen.getByRole("button",{name:/停\s*止/}));
  await act(async()=>finish(response("m")));
  expect(screen.queryByRole("link")).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent("1 份未查");
  expect(screen.getByText("12 篇无法检查")).toBeInTheDocument();
});
it("closes the evidence panel when permission changes",async()=>{
  api.post.mockRejectedValue({response:{status:403}});
  mount();
  await waitFor(()=>expect(api.denied).toHaveBeenCalled());
  expect(api.close).toHaveBeenCalled();
});

it("blocks selection if a hit changes before returning to the library",async()=>{
  api.post.mockResolvedValueOnce(response()).mockResolvedValueOnce({data:{dataset_id:"ds",results:[
    {document_id:"a",status:"changed",count:0},
  ]}});
  mount();
  fireEvent.click(await screen.findByRole("checkbox"));
  fireEvent.click(screen.getByRole("button",{name:/在论文列表中选中/}));
  await waitFor(()=>expect(screen.getByText(/原件或论文列表已变化/)).toBeVisible());
  expect(api.select).not.toHaveBeenCalled();
  expect(api.close).not.toHaveBeenCalled();
});

it("locks all choices during a delayed final check and ignores a stopped check", async () => {
  let finish!: (value: ReturnType<typeof response>) => void;
  api.post.mockResolvedValueOnce({data:{dataset_id:"ds", results:[
    ...response("a").data.results, ...response("b").data.results,
  ]}}).mockReturnValueOnce(new Promise(resolve => {finish = resolve;}))
    .mockResolvedValueOnce(response("b"));
  api.select.mockReturnValue(true);
  mount(2);
  const [first,second] = await screen.findAllByRole("checkbox");
  fireEvent.click(first);
  fireEvent.click(screen.getByRole("button",{name:/在论文列表中选中/}));
  expect(first).toBeDisabled();
  expect(second).toBeDisabled();
  fireEvent.click(screen.getByRole("button",{name:/停\s*止/}));
  fireEvent.click(first);
  fireEvent.click(second);
  await act(async()=>finish(response("a")));
  expect(api.select).not.toHaveBeenCalled();
  expect(api.close).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button",{name:/在论文列表中选中/}));
  await waitFor(()=>expect(api.select).toHaveBeenCalledWith([expect.objectContaining({document_id:"b",source_sha256:digest})]));
  expect(api.select).toHaveBeenCalledTimes(1);
});
