import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ConfigProvider, Modal } from "antd";
import { afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
const mocks = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), clear: vi.fn(), rag: "ready", role: "system-admin" }));
vi.mock("@/components/request", () => ({ BASE_URL: "", axiosInstance: { get: mocks.get, post: mocks.post } }));
vi.mock("@/components/auth", () => ({ AgentAppsAuth: { getUserInfo: () => ({ role: mocks.role }) } }));
vi.mock("@/modules/modelProvider/api", () => ({ clearEmbeddingChunks: mocks.clear }));
vi.mock("@/modules/modelProvider/contexts/RAGComponentContext", () => ({ useRAGComponent: () => ({ availability: mocks.rag, refresh: vi.fn() }) }));
import TextIndexManager from "./TextIndexManager";
beforeAll(installDesktopTestDOM);
afterEach(() => { vi.restoreAllMocks(); Modal.destroyAll(); cleanup(); });
beforeEach(() => {
  installDesktopTestDOM(); vi.clearAllMocks(); mocks.role = "system-admin"; mocks.rag = "ready";
  mocks.get.mockImplementation(async (url: string) => ({ data: url.endsWith("index-state")
    ? { data: { generation: 7, model_name: "example-embedding", provider_name: "Example", indexed_knowledge_bases: 1, operation_phase: "ready", index_identity: "verified" } }
    : url.endsWith("/datasets") ? { datasets: [{ dataset_id: "library", display_name: "示例资料库" }] }
      : { documents: [{ id: "doc", name: "示例.pdf", parse_status: "succeeded", index_status: "pending" }], total: 1 } }));
  mocks.post.mockResolvedValue({ data: { tasks: [{ document_id: "doc", status: "STARTED" }] } });
});
async function open() {
  render(<ConfigProvider theme={{ token: { motion: false } }}><TextIndexManager /></ConfigProvider>);
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: /索引管理/ })); });
  return screen.findByRole("dialog", { name: "文本向量索引管理" });
}
it("loads the selected library, keeps parsing visible, and submits only selected documents", async () => {
  const dialog = within(await open());
  await waitFor(() => expect(dialog.getByText("示例.pdf")).toBeVisible());
  expect(dialog.getByText("example-embedding")).toBeVisible();
  expect(dialog.getByRole("button", { name: "建立索引" })).toBeDisabled();
  fireEvent.click(within(dialog.getByRole("row", { name: /示例.pdf/ })).getByRole("checkbox"));
  fireEvent.click(dialog.getByRole("button", { name: "建立索引（1）" }));
  await waitFor(() => expect(mocks.post).toHaveBeenCalledWith("/api/core/datasets/library/text-index", { document_ids: ["doc"] }));
  expect(mocks.clear).not.toHaveBeenCalled();
});
it("keeps global cleanup explicit and explains what is retained", async () => {
  const confirm = vi.spyOn(Modal, "confirm").mockImplementation(() => ({ destroy: vi.fn(), update: vi.fn() }));
  const dialog = within(await open());
  await dialog.findByText("示例.pdf");
  fireEvent.click(dialog.getByRole("button", { name: /清理全部向量/ }));
  expect(confirm).toHaveBeenCalledWith(expect.objectContaining({
    title: "清除全部文本向量索引？",
    content: expect.stringContaining("原文件、解析文本、切片及图像向量均保留"),
    okButtonProps: { danger: true },
    onOk: expect.any(Function),
  }));
  expect(mocks.clear).not.toHaveBeenCalled();
});
it("shows an actionable empty selection and hides administrator cleanup for members", async () => {
  mocks.role = "member";
  mocks.get.mockResolvedValue({ data: { datasets: [], documents: [], total: 0 } });
  const dialog = within(await open());
  await waitFor(() => expect(dialog.getByText("选择资料库，查看文档的解析与索引状态")).toBeVisible());
  expect(dialog.getByRole("button", { name: "建立索引" })).toBeDisabled();
  expect(dialog.queryByRole("button", { name: /清理全部向量/ })).not.toBeInTheDocument();
});
it("explains retained old vectors when the model has been removed", async () => {
  const get = mocks.get.getMockImplementation()!;
  mocks.get.mockImplementation((url: string, ...args: unknown[]) => url.endsWith("index-state")
    ? Promise.resolve({ data: { data: { generation: 8, indexed_knowledge_bases: 1, operation_phase: "idle", index_identity: "legacy_unknown" } } })
    : get(url, ...args));
  const dialog = within(await open());
  expect(await dialog.findByText("旧向量索引待处理")).toBeInTheDocument();
  expect(dialog.getByText(/原文件、解析正文和旧向量保留/)).toBeInTheDocument();
  expect(dialog.getByRole("link", { name: /切换默认模型/ })).toBeInTheDocument();
  expect(await dialog.findByText("示例.pdf")).toBeInTheDocument();
});

it("keeps documents readable while missing RAG blocks only indexing with an installation link", async () => {
  mocks.rag = "missing";
  const dialog = within(await open());
  await waitFor(() => expect(dialog.getByText("示例.pdf")).toBeVisible());
  fireEvent.click(within(dialog.getByRole("row", { name: /示例.pdf/ })).getByRole("checkbox"));
  expect(dialog.getByRole("button", { name: "建立索引（1）" })).toBeDisabled();
  expect(dialog.getByRole("link", { name: "安装并启用组件" })).toHaveAttribute("href", "/settings?section=system_tools#python-rag-dependency");
  expect(mocks.post).not.toHaveBeenCalled();
});

it("opens from the library deep link and stays closed after dismissal", async () => {
  render(<ConfigProvider theme={{ token: { motion: false } }}><TextIndexManager autoOpen /></ConfigProvider>);
  const dialog = await screen.findByRole("dialog", { name: "文本向量索引管理" });
  await within(dialog).findByText("示例.pdf");
  fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
});

it("refreshes accepted documents and keeps rejected documents selected with their reasons", async () => {
  const get = mocks.get.getMockImplementation()!;
  let submitted = false;
  mocks.get.mockImplementation(async (url: string, ...args: unknown[]) => url.endsWith("/text-index")
    ? { data: { documents: [
      { id: "doc", name: "已受理.png", parse_status: "succeeded", index_status: submitted ? "queued" : "failed", embedding_version: "reembed:manual", error: submitted ? "" : "旧失败" },
      { id: "bad", name: "未受理.txt", parse_status: "succeeded", index_status: "failed" },
    ], total: 2 } }
    : get(url, ...args));
  mocks.post.mockImplementationOnce(async () => {
    submitted = true;
    return { data: { tasks: [
      { document_id: "doc", status: "STARTED" },
      { document_id: "bad", status: "FAILED", message: "缺少索引配置" },
    ] } };
  });
  const dialog = within(await open());
  await dialog.findByText("已受理.png");
  const row = (name: RegExp) => within(dialog.getByRole("row", { name }));
  fireEvent.click(row(/已受理.png/).getByRole("checkbox"));
  fireEvent.click(row(/未受理.txt/).getByRole("checkbox"));
  fireEvent.click(dialog.getByRole("button", { name: "建立索引（2）" }));
  expect(await dialog.findByText("未受理.txt：缺少索引配置")).toBeVisible();
  expect(await row(/已受理.png/).findByText("排队中")).toBeVisible();
  expect(row(/已受理.png/).queryByText("旧失败")).not.toBeInTheDocument();
  expect(row(/已受理.png/).getByRole("checkbox")).toBeDisabled();
  expect(row(/未受理.txt/).getByRole("checkbox")).toBeChecked();
});

it("opens only the current paper collection and keeps global actions outside", async () => {
  render(<ConfigProvider theme={{ token: { motion: false } }}><TextIndexManager datasetId="specific" paperTitle="论文对照" /></ConfigProvider>);
  expect(mocks.get).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "语义索引" }));
  const dialog = within(await screen.findByRole("dialog"));
  await dialog.findByText("示例.pdf");
  await waitFor(() => expect(dialog.getByText("论文对照")).toBeVisible());
  expect(dialog.getByText(/论文列表的“已解析”/)).toBeVisible();
  expect(dialog.queryByRole("combobox")).toBeNull();
  expect(dialog.queryByRole("button", { name: /清理全部/ })).toBeNull();
  expect(mocks.get.mock.calls.every(([url]) => url.endsWith("/index-state") || url.endsWith("/specific/text-index"))).toBe(true);
  fireEvent.click(within(dialog.getByRole("row", { name: /示例.pdf/ })).getByRole("checkbox"));
  fireEvent.click(dialog.getByRole("button", { name: "建立索引（1）" }));
  await waitFor(() => expect(mocks.post).toHaveBeenCalledWith("/api/core/datasets/specific/text-index", {document_ids:["doc"]}));
});

it("removes stale selected documents when a refresh is denied", async () => {
  const dialog = within(await open());
  await dialog.findByText("示例.pdf");
  fireEvent.click(within(dialog.getByRole("row", { name: /示例.pdf/ })).getByRole("checkbox"));
  mocks.get.mockRejectedValue(new Error("no access"));
  fireEvent.click(dialog.getByRole("button", { name:"刷新状态" }));
  await dialog.findByText("索引状态读取失败，请刷新重试。");
  expect(dialog.queryByText("示例.pdf")).toBeNull();
  expect(dialog.getByRole("button", { name:"建立索引" })).toBeDisabled();
  expect(mocks.post).not.toHaveBeenCalled();
});

it("keeps a slow page request alive across automatic polls and switches collections safely", async () => {
  let poll!: () => void;
  const original = window.setInterval.bind(window);
  vi.spyOn(window, "setInterval").mockImplementation(((callback: TimerHandler, ms?: number, ...args: unknown[]) => {
    if (ms === 5000 && typeof callback === "function") { poll = () => callback(); return 42; }
    return original(callback, ms, ...args);
  }) as typeof window.setInterval);
  const get = mocks.get.getMockImplementation()!;
  let finish!: () => void;
  mocks.get.mockImplementation((url: string) => url.endsWith("/slow/text-index")
    ? new Promise(resolve => { finish = () => resolve(get(url)); })
    : url.endsWith("/other/text-index") ? { data: { documents: [{ id: "next", name: "另一篇.pdf" }], total: 1 } } : get(url));
  const panel = (id: string) => <ConfigProvider theme={{ token: { motion: false } }}><TextIndexManager datasetId={id} paperTitle={id} /></ConfigProvider>;
  const view = render(panel("slow"));
  fireEvent.click(screen.getByRole("button", { name: "语义索引" }));
  const dialog = within(await screen.findByRole("dialog"));
  act(() => { poll(); poll(); });
  expect(mocks.get.mock.calls.filter(([url]) => url.endsWith("/slow/text-index"))).toHaveLength(1);
  await act(async () => finish());
  await dialog.findByText("示例.pdf");
  act(() => poll());
  view.rerender(panel("other"));
  await dialog.findByText("另一篇.pdf");
  await act(async () => finish());
  expect(dialog.queryByText("示例.pdf")).toBeNull();
  expect(dialog.getByText("另一篇.pdf")).toBeInTheDocument();
});

it("stops repeated pagination tokens and retries from the first page", async () => {
  const get = mocks.get.getMockImplementation()!;
  let pages = 0;
  mocks.get.mockImplementation(async (url: string) => {
    if (!url.endsWith("/datasets")) return get(url);
    if (++pages > 3) throw new Error("pagination did not stop");
    return { data: { datasets: [{ dataset_id: "lib", display_name: "名称" }], next_page_token: "same" } };
  });
  const dialog = within(await open());
  await dialog.findByText("资料库列表读取失败，请刷新重试。");
  expect(pages).toBe(2);
  expect(dialog.getByRole("button", { name: /清理全部向量/ })).toBeDisabled();
  mocks.get.mockImplementation(get);
  fireEvent.click(dialog.getByRole("button", { name: "刷新状态" }));
  await dialog.findByText("示例.pdf");
  expect(mocks.get).toHaveBeenCalledWith("/api/core/datasets/library/text-index", { params: { page: 1 } });
});

it("discards late library pages after closing and reopening", async () => {
  const get = mocks.get.getMockImplementation()!;
  let finish!: () => void;
  mocks.get.mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ data: { datasets: [{ dataset_id: "old", display_name: "旧资料库" }], next_page_token: "stale" } });
  }));
  const first = within(await open());
  fireEvent.click(first.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  mocks.get.mockImplementation(get);
  fireEvent.click(screen.getByRole("button", { name: /索引管理/ }));
  const next = within(await screen.findByRole("dialog"));
  await next.findByText("示例.pdf");
  await act(async () => finish());
  expect(next.queryByText("旧资料库")).toBeNull();
  expect(mocks.get.mock.calls.filter(([url]) => url.endsWith("/datasets"))).toHaveLength(2);
  expect(mocks.get.mock.calls.some(([url]) => url.endsWith("/old/text-index"))).toBe(false);
});

it("invalidates a cleanup confirmation and blocks writes on a pending or denied refresh", async () => {
  const confirm = vi.spyOn(Modal, "confirm").mockImplementation(() => ({ destroy: vi.fn(), update: vi.fn() }));
  const dialog = within(await open());
  await dialog.findByText("示例.pdf");
  fireEvent.click(within(dialog.getByRole("row", { name: /示例.pdf/ })).getByRole("checkbox"));
  const clear = dialog.getByRole("button", { name: /清理全部向量/ });
  fireEvent.click(clear);
  const get = mocks.get.getMockImplementation()!;
  let deny!: () => void;
  mocks.get.mockImplementation((url:string) => url.endsWith("/text-index")
    ? new Promise((_, reject) => { deny = () => reject({ response: {status: 403} }); }) : get(url));
  fireEvent.click(dialog.getByRole("button", { name: "刷新状态" }));
  expect(clear).toBeDisabled();
  expect(dialog.getByRole("button", { name: "建立索引（1）" })).toBeDisabled();
  await act(async () => deny());
  expect(dialog.queryByText("example-embedding")).toBeNull();
  expect(clear).toBeDisabled();
  await act(async () => { await confirm.mock.calls[0][0].onOk?.(); });
  expect(mocks.clear).not.toHaveBeenCalled();
  expect(mocks.post).not.toHaveBeenCalled();
});
