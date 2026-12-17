import { ConfigProvider } from "antd";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import CollectionEvidence from "./CollectionEvidence";

const api = vi.hoisted(() => ({ select:vi.fn(),post:vi.fn(), denied:vi.fn() }));
vi.mock("@/components/request", () => ({ BASE_URL:"", axiosInstance:{post:api.post} }));

const digest = "a".repeat(64);
const ok = (document_id:string) => ({
  document_id, source_sha256:digest, status:"ready", count:1,
  matches:[{page:5, kind:"text", snippet:"baseline results"}],
});
function mount(hashes: (string | undefined)[]) {
  render(<ConfigProvider theme={{token:{motion:false}}}>
    <CollectionEvidence dataset="ds" initial="baseline" current={()=>true} close={vi.fn()} onSelect={api.select} onAccessFailure={api.denied}
      sources={hashes.map((source_sha256,index) => ({
        dataset_id:"ds", document_id:String(index), file_name:index+".pdf", source_sha256,
      }))}/>
  </ConfigProvider>);
  fireEvent.click(screen.getByRole("button", {name:/查\s*找/}));
}
beforeEach(() => {
  vi.resetAllMocks();
  installDesktopTestDOM();
  const style = window.getComputedStyle.bind(window);
  vi.spyOn(window,"getComputedStyle").mockImplementation(element => style(element));
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it("isolates malformed legacy hashes instead of requesting the latest version for those rows", async () => {
  api.post.mockResolvedValue({data:{dataset_id:"ds",results:[ok("0"),ok("2")]}});
  mount([digest.toUpperCase(), "not-a-hash", undefined]);
  const links = await screen.findAllByRole("link");
  expect(api.post.mock.calls[0][1].sources).toEqual([
    {document_id:"0",source_sha256:digest}, {document_id:"2",source_sha256:undefined},
  ]);
  expect(links.map(link=>link.getAttribute("href"))).toEqual(["0","2"].map(id=>
    "/lib/knowledge/knowledge/ds/"+id+"?evidencePage=5&evidenceSha256="+digest));
  fireEvent.click(screen.getByText(/1 篇无法检查/));
  await waitFor(() => expect(screen.getByText(/版本标识无效/)).toBeVisible(), { timeout: 2000 });
});

it.each([{code:"ECONNABORTED"},{response:{status:400}}])("bisects an unreadable batch and still reaches the next batch (%o)", async failure => {
  const requests: string[][] = [];
  api.post.mockImplementation((_url, {sources}:{sources:{document_id:string}[]}) => {
    const ids = sources.map(source => source.document_id);
    requests.push(ids);
    if (ids.includes("5")) return Promise.reject(failure);
    return Promise.resolve({data:{dataset_id:"ds",results:ids.map(ok)}});
  });
  mount(Array(13).fill(digest));
  await waitFor(() => expect(requests.at(-1)).toEqual(["12"]));
  expect(requests).toContainEqual(["5"]);
  expect(requests.length).toBeLessThanOrEqual(10);
  fireEvent.click(await screen.findByText(/1 篇无法检查/));
  await waitFor(() => expect(screen.getByText(/原文读取失败/)).toBeVisible(), { timeout: 2000 });
  await waitFor(() => expect(screen.getByText("5.pdf")).toBeVisible(), { timeout: 2000 });
});

it("never retries denied subsets or continues reading other files", async () => {
  api.post.mockRejectedValueOnce({response:{status:504}}).mockRejectedValueOnce({response:{status:403}});
  mount(Array(15).fill(digest));
  await waitFor(() => expect(api.denied).toHaveBeenCalledOnce());
  expect(api.post).toHaveBeenCalledTimes(2);
});

it("stops repeated server errors without scanning the whole collection", async () => {
  api.post.mockRejectedValue({response:{status:500}});
  mount(Array(120).fill(digest));
  await screen.findByText("继续查找");
  expect(api.post.mock.calls.length).toBeLessThanOrEqual(6);
  expect(screen.queryByRole("link")).toBeNull();
});
