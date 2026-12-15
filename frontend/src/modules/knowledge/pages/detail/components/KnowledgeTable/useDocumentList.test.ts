import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useDocumentList } from "./useDocumentList";

const search = vi.hoisted(() => vi.fn());
vi.mock("@/modules/knowledge/utils/request", () => ({
  DocumentServiceApi: () => ({ documentServiceSearchDocuments: search }),
}));
vi.mock("@/api/generated/knowledge-client", () => ({ DocTypeEnum: { Folder: "FOLDER" } }));

afterEach(() => { cleanup(); search.mockReset(); });

function deferred() {
  let resolve!: (result: unknown) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise((success, failure) => { resolve = success; reject = failure; });
  search.mockReturnValueOnce(promise);
  return { resolve, reject };
}

function response(...ids: string[]) {
  return { data: { documents: ids.map(document_id => ({ document_id })), total_size: ids.length } };
}

it("applies only the latest query even if older requests finish last or fail", async () => {
  const initial = deferred(), slow = deferred(), fast = deferred();
  const { result } = renderHook(() => useDocumentList("ds"));
  expect(search).toHaveBeenCalledOnce();
  act(() => { void result.current.refresh("old"); void result.current.refresh("new"); });
  await act(async () => initial.resolve(response("initial")));
  expect(result.current.loading).toBe(true);
  await act(async () => fast.resolve(response("latest")));
  await act(async () => slow.reject(new Error("timeout")));
  expect(result.current.tableData.map(doc => doc.document_id)).toEqual(["latest"]);
  expect(result.current.loading).toBe(false);
  expect(result.current.failures.size).toBe(0);
  expect(result.current.pagination.total).toBe(1);
});

it("invalidates existing selections and retries the same failed page and query", async () => {
  search.mockResolvedValueOnce(response("a"));
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  act(() => result.current.setSelectedRowKeys(["a"]));
  search.mockResolvedValueOnce(response("b"));
  await act(async () => result.current.refresh("test"));
  expect(result.current.selectedRowKeys).toEqual([]);
  act(() => result.current.setSelectedRowKeys(["b"]));
  search.mockRejectedValueOnce(new Error("offline"));
  await act(async () => result.current.getDocumentData({ pId: "", level: 0, page: 2, pageSize: 20 }));
  expect(result.current.selectedRowKeys).toEqual([]);
  expect(result.current.tableData).toEqual([]);
  const failed = result.current.failures.get("")!;
  search.mockResolvedValueOnce(response("c"));
  await act(async () => result.current.getDocumentData(failed));
  expect(search.mock.calls[3][0]).toEqual(search.mock.calls[2][0]);
  expect(search.mock.calls[3][0].searchDocumentsRequest.keyword).toBe("test");
  expect(result.current.failures.size).toBe(0);
  expect(result.current.pagination.current).toBe(2);
});

it("loads sibling folders independently and never reselects children after deselection", async () => {
  search.mockResolvedValueOnce(response("a", "b"));
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  const first = deferred(), second = deferred();
  act(() => result.current.setSelectedRowKeys(["a", "b"]));
  act(() => {
    void result.current.getDocumentData({ pId: "a", level: 1 });
    void result.current.getDocumentData({ pId: "b", level: 1 });
    result.current.setSelectedRowKeys(["a"]);
  });
  await act(async () => second.resolve(response("b1")));
  await act(async () => first.resolve(response("a1")));
  expect(result.current.tableData.map(doc => doc.children?.[0].document_id)).toEqual(["a1", "b1"]);
  expect(result.current.selectedRowKeys).toEqual(["a", "a1"]);
});

it("discards old folder requests on dataset changes even with identical IDs", async () => {
  search.mockResolvedValueOnce(response("a"));
  const { result, rerender } = renderHook(id => useDocumentList(id), { initialProps: "A" });
  await act(async () => {});
  const folder = deferred();
  act(() => { void result.current.getDocumentData({ pId: "a", level: 1 }); });
  search.mockResolvedValueOnce(response("a"));
  await act(async () => rerender("B"));
  await act(async () => folder.resolve(response("old")));
  expect(result.current.tableData[0].children).toBeUndefined();
  expect(search.mock.calls[2][0].dataset).toBe("B");
});

it("ignores superseded folder results, retries failures and drops obsolete selected children", async () => {
  search.mockResolvedValueOnce(response("a"));
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  const old = deferred();
  const params = { pId: "a", level: 1 };
  act(() => { void result.current.getDocumentData(params); });
  search.mockRejectedValueOnce(new Error("timeout"));
  await act(async () => result.current.getDocumentData(params));
  expect(result.current.failures.has("a")).toBe(true);
  search.mockResolvedValueOnce(response("current"));
  await act(async () => result.current.getDocumentData(result.current.failures.get("a")!));
  await act(async () => old.resolve(response("stale")));
  expect(result.current.failures.size).toBe(0);
  expect(result.current.tableData[0].children?.[0].document_id).toBe("current");
  act(() => result.current.setSelectedRowKeys(["current"]));
  search.mockResolvedValueOnce(response("replacement"));
  await act(async () => result.current.getDocumentData(params));
  expect(result.current.selectedRowKeys).toEqual([]);
});

it("loads every folder page before applying expansion or inherited selection", async () => {
  search.mockResolvedValueOnce(response("folder"));
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  act(() => result.current.setSelectedRowKeys(["folder"]));
  search.mockResolvedValueOnce({ data: { ...response("a").data, next_page_token: "next", total_size: 2 } });
  search.mockResolvedValueOnce({ data: { ...response("b").data, total_size: 2 } });
  await act(async () => result.current.getDocumentData({ pId: "folder", level: 1 }));
  expect(search.mock.calls[2][0].searchDocumentsRequest.page_token).toBe("next");
  expect(result.current.selectedRowKeys).toEqual(["folder", "a", "b"]);
});

it("rejects partial folder results and drops cached rows on access denial", async () => {
  search.mockResolvedValueOnce(response("folder"));
  const refresh = vi.fn();
  const { result } = renderHook(() => useDocumentList("ds", refresh));
  await act(async () => {});
  act(() => result.current.setSelectedRowKeys(["folder"]));
  search.mockResolvedValueOnce({ data: { ...response("a").data, total_size: 2 } });
  await act(async () => result.current.getDocumentData({ pId: "folder", level: 1 }));
  expect(result.current.failures.has("folder")).toBe(true);
  expect(result.current.tableData[0].children).toBeUndefined();
  search.mockRejectedValueOnce({ response: { status: 403 } });
  await act(async () => result.current.getDocumentData({ pId: "folder", level: 1 }));
  expect(result.current.tableData).toEqual([]);
  expect(result.current.selectedRowKeys).toEqual([]);
  expect(refresh).toHaveBeenCalledOnce();
});

it("keeps a recursive search flat, opens a paged folder and returns to the same result page", async () => {
  const matches = { data: { total_size: 2502, documents: [
    { document_id: "folder", type: "FOLDER", display_name: "Draft", rel_path: "A/Draft" },
    { document_id: "child", type: "PDF", p_id: "folder" },
  ] } };
  search.mockResolvedValueOnce(response("home")).mockResolvedValueOnce(matches).mockResolvedValueOnce(matches);
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  await act(async () => result.current.refresh(" draft "));
  await act(async () => result.current.getDocumentData({ pId: "", level: 0, page: 251 }));
  const lastSearch = search.mock.calls.at(-1)![0];
  expect(lastSearch.searchDocumentsRequest.keyword).toBe("draft");
  // A task finished in the folder. Refresh the search page, never attach duplicate children.
  search.mockResolvedValueOnce(matches);
  await act(async () => result.current.getDocumentData({ pId: "folder", level: 1 }));
  expect(search.mock.calls.at(-1)![0]).toEqual(lastSearch);
  expect(result.current.tableData[0].children).toBeUndefined();
  act(() => result.current.setSelectedRowKeys(["child"]));
  search.mockResolvedValueOnce({ data: { ...response("other").data, total_size: 3120 } });
  await act(async () => result.current.openSearchFolder(result.current.tableData[0]));
  expect(result.current.selectedRowKeys).toEqual([]);
  expect(result.current.pagination).toMatchObject({ current: 1, total: 3120 });
  expect(search.mock.calls.at(-1)![0].searchDocumentsRequest).toMatchObject({ keyword: "", p_id: "folder", page_token: "", page_size: 10 });
  search.mockResolvedValueOnce(response("second"));
  await act(async () => result.current.getDocumentData({ pId: "", level: 0, page: 2 }));
  expect(search.mock.calls.at(-1)![0].searchDocumentsRequest.p_id).toBe("folder");
  search.mockResolvedValueOnce(matches);
  await act(async () => result.current.returnToSearch());
  expect(search.mock.calls.at(-1)![0]).toEqual(lastSearch);
  expect(result.current.pagination.current).toBe(251);
  expect(result.current.searchFolder).toBeUndefined();
});

it("recovers an empty last page after a task or another user removes the final item", async () => {
  search.mockResolvedValueOnce({ data: { ...response("a").data, total_size: 21 } });
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  search.mockResolvedValueOnce({ data: { documents: [], total_size: 19 } })
    .mockResolvedValueOnce({ data: { ...response("last").data, total_size: 19 } });
  await act(async () => result.current.getDocumentData({ pId: "", level: 0, page: 3 }));
  expect(result.current.pagination).toMatchObject({ current: 2, total: 19 });
  expect(JSON.parse(atob(search.mock.calls.at(-1)![0].searchDocumentsRequest.page_token)).Start).toBe(10);
  expect(result.current.tableData[0].document_id).toBe("last");
});

it("drops the folder path and selection on access denial, including on the retry path", async () => {
  const denied = vi.fn();
  search.mockResolvedValueOnce(response("home")).mockResolvedValueOnce(response("folder"));
  const { result } = renderHook(() => useDocumentList("ds", denied));
  await act(async () => {});
  await act(async () => result.current.refresh("draft"));
  const folder = { ...result.current.tableData[0], type: "FOLDER" as const, rel_path: "sensitive name" };
  search.mockRejectedValueOnce({ response: { status: 403 } });
  await act(async () => result.current.openSearchFolder(folder));
  expect(denied).toHaveBeenCalledOnce();
  expect(result.current.searchFolder).toBeUndefined();
  expect(result.current.pagination.total).toBe(0);
  search.mockResolvedValueOnce(response("safe"));
  await act(async () => result.current.getDocumentData(result.current.failures.get("")!));
  expect(search.mock.calls.at(-1)![0].searchDocumentsRequest.p_id).toBe("");
});

it("refuses a recursive selection if a later page reports a different folder size", async () => {
  search.mockResolvedValueOnce(response("folder"));
  const { result } = renderHook(() => useDocumentList("ds"));
  await act(async () => {});
  search.mockResolvedValueOnce({ data: { ...response("a").data, total_size: 3, next_page_token: "next" } });
  search.mockResolvedValueOnce({ data: { ...response("b").data, total_size: 2 } });
  await act(async () => result.current.getDocumentData({ pId: "folder", level: 1 }));
  expect(result.current.failures.has("folder")).toBe(true);
  expect(result.current.tableData[0].children).toBeUndefined();
});
