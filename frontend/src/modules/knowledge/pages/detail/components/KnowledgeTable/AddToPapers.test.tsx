import { ConfigProvider } from "antd";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import { pdfOriginalHref } from "@/modules/knowledge/api/libraryPdfTransfer";
import AddToPapers, { type TransferFile } from "./AddToPapers";

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), close: vi.fn(), denied: vi.fn(), current: vi.fn() }));
vi.mock("@/components/request", () => ({ BASE_URL: "", axiosInstance: { get: api.get, post: api.post } }));
const target = { dataset_id: "ds-papers", display_name: "研究文献", creator: "王", is_owner: false, share_type: "SHARE_TYPE_UNSPECIFIED" };
const digest = "b".repeat(64);
const review = (status = "ready", source_version = "v1") => ({ data: { status, source_sha256: digest, source_version } });
const error = (status: number, code: string) => ({ response: { status, data: { code } } });
const pdf = (id: string): TransferFile => ({ kind: "pdf", name: id + ".pdf", id });
const imported = { data: { status: "imported" } };
const open = (files: TransferFile[] = [pdf("one")]) => render(<ConfigProvider theme={{token:{motion:false}}}><AddToPapers source="ordinary" files={files} zh
  close={api.close} current={api.current} denied={api.denied}/></ConfigProvider>);
const button = (name: RegExp) => screen.getByRole("button", { name });
const writes = () => api.post.mock.calls.filter(([url]) => url.endsWith(":import"));
async function select() {
  await waitFor(() => expect(screen.getByRole("combobox")).not.toBeDisabled());
  fireEvent.mouseDown(screen.getByRole("combobox"));
  fireEvent.click(await screen.findByText(/研究文献 · 王/));
}
beforeEach(() => {
  installDesktopTestDOM();
  const getStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => getStyle(element));
  api.current.mockReturnValue(true);
  api.get.mockResolvedValue({data: { items: [target] }});
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks(); });

it("previews only explicit PDFs and requires opt-in for a separate version, never importing existing PDFs", async () => {
  api.post.mockResolvedValueOnce(review()).mockResolvedValueOnce(review("variant"))
    .mockResolvedValueOnce(review("already_present")).mockRejectedValueOnce(error(422, "PDF_REQUIRED"))
    .mockResolvedValue(imported);
  open([pdf("one"), pdf("two"), pdf("three"), pdf("four"), {id:"text", kind:"other", name:"txt"}, {id:"dir",kind:"folder",name:"dir"}]);
  await waitFor(() => expect(screen.getByText(/有读取权限的人/)).toBeVisible());
  expect(screen.getByText(/非 PDF/)).toBeVisible();
  expect(screen.getByText(/跳过文件夹/)).toBeVisible();
  await select();
  await screen.findByText(/未找到可用/);
  expect(api.post).toHaveBeenCalledTimes(4);
  expect(api.post).toHaveBeenCalledWith("/api/core/academic/library-pdfs:preview", {
    document_id: "one", source_dataset_id: "ordinary", target_dataset_id: "ds-papers",
  }, expect.objectContaining({ signal: expect.any(AbortSignal) }));
  expect(screen.getByText(/已有相同/)).toBeVisible();
  const variant = screen.getByRole("checkbox", { name:"two.pdf" });
  expect(variant).not.toBeChecked();
  expect(screen.getByRole("checkbox", { name:"three.pdf" })).toBeDisabled();
  fireEvent.click(variant);
  const add = button(/确认添加.*2/);
  fireEvent.click(add);
  fireEvent.click(add);
  await screen.findByText(/已保存 2/);
  expect(writes().map(([, body]) => body)).toEqual(["one", "two"].map((id, i) => ({
    document_id: id, source_dataset_id: "ordinary", target_dataset_id: "ds-papers",
    confirmed: true, source_sha256: digest, source_version: "v1", allow_variant: i === 1,
    idempotency_key: expect.any(String),
  })));
  expect(writes()[0][1].idempotency_key).not.toBe(writes()[1][1].idempotency_key);
  expect(screen.getByRole("link")).toHaveAttribute("href", "/lib/knowledge/detail/ds-papers");
  expect(screen.getByText(/尝试补全题录/)).toBeVisible();
});

it("retries an unconfirmed write with the identical key and never resends successes", async () => {
  api.post.mockResolvedValueOnce(review()).mockResolvedValueOnce(review()).mockResolvedValueOnce(imported)
    .mockRejectedValueOnce(error(503, "IMPORT_UNAVAILABLE")).mockResolvedValueOnce(imported);
  open([pdf("one"), pdf("two")]); await select();
  fireEvent.click(await screen.findByRole("button", { name: /确认添加.*2/ }));
  await screen.findByText(/未确认结果/);
  fireEvent.click(button(/继续添加.*1/));
  await screen.findByText(/已保存 2/);
  expect(writes().map(([, body]) => body.document_id)).toEqual(["one", "two", "two"]);
  expect(writes()[1][1]).toEqual(writes()[2][1]);
});

it("requires a new review and explicit version choice after a concurrent change", async () => {
  api.post.mockResolvedValueOnce(review()).mockRejectedValueOnce(error(409, "SOURCE_CHANGED"))
    .mockResolvedValueOnce(review("variant", "v2")).mockResolvedValueOnce(imported);
  open(); await select();
  fireEvent.click(await screen.findByRole("button", { name: /确认添加.*1/ }));
  fireEvent.click(await screen.findByRole("button", {name:"重新预检"}));
  await screen.findByText(/可能重复 · 勾选/);
  expect(button(/继续添加/)).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.click(button(/继续添加/));
  await screen.findByText(/已保存 1/);
  expect(writes()[1][1]).toMatchObject({allow_variant:true, source_version:"v2"});
  expect(writes()[1][1].idempotency_key).not.toBe(writes()[0][1].idempotency_key);
});

it.each(["TARGET_DATASET_FORBIDDEN","SOURCE_DATASET_FORBIDDEN"])("stops queued writes on %s", async code => {
  api.post.mockResolvedValueOnce(review()).mockResolvedValueOnce(review()).mockRejectedValueOnce(error(403, code));
  open([pdf("one"),pdf("two")]); await select();
  fireEvent.click(await screen.findByRole("button", { name:/确认添加.*2/ }));
  if (code.startsWith("SOURCE")) await waitFor(() => expect(api.denied).toHaveBeenCalledOnce());
  else await screen.findByText(/已停止添加/);
  expect(writes()).toHaveLength(1);
});

it("does not write to a destination that changed after preview", async () => {
  api.post.mockResolvedValueOnce(review());
  open(); await select();
  api.get.mockResolvedValueOnce({data:{items:[{...target,display_name:"changed"}]}});
  fireEvent.click(await screen.findByRole("button", { name:/确认添加.*1/ }));
  await screen.findByText(/已停止添加/);
  expect(writes()).toHaveLength(0);
});

it("ignores stale results and stops on a selection change during submission", async () => {
  let resolve!: (value: unknown) => void;
  api.post.mockResolvedValueOnce(review()).mockResolvedValueOnce(review()).mockImplementationOnce(() => new Promise(done => {resolve=done;}));
  open([pdf("one"),pdf("two")]); await select();
  fireEvent.click(await screen.findByRole("button", { name:/确认添加.*2/ }));
  await waitFor(() => expect(writes()).toHaveLength(1));
  api.current.mockReturnValue(false);
  await act(async () => resolve(imported));
  expect(writes()).toHaveLength(1);
  expect(screen.queryByRole("link")).toBeNull();
});

it("does not query destinations or previews without a PDF", async () => {
  open([{kind:"other",id:"txt",name:"a.txt"}]);
  await waitFor(() => expect(screen.getByText(/请选择 PDF/)).toBeVisible());
  expect(api.get).not.toHaveBeenCalled();
  expect(api.post).not.toHaveBeenCalled();
});

it("stops after an in-flight copy and allows continuing only the remaining PDFs", async () => {
  let resolve!: (value: unknown) => void;
  api.post.mockResolvedValueOnce(review()).mockResolvedValueOnce(review())
    .mockImplementationOnce(() => new Promise(done => { resolve = done; })).mockResolvedValueOnce(imported);
  open([pdf("one"), pdf("two")]); await select();
  fireEvent.click(await screen.findByRole("button", {name:/确认添加.*2/}));
  await waitFor(() => expect(writes()).toHaveLength(1));
  fireEvent.click(button(/停止后续添加/));
  await act(async () => resolve(imported));
  expect(writes()).toHaveLength(1);
  fireEvent.click(button(/继续添加.*1/));
  await screen.findByText(/已保存 2/);
  expect(writes().map(([, body]) => body.document_id)).toEqual(["one", "two"]);
});

it("bounds mounted rows on large selections and keeps the entire reviewed scope", async () => {
  api.post.mockResolvedValue(review());
  const diagnostics = vi.spyOn(console, "error");
  open(Array.from({length: 240}, (_, i) => pdf(String(i))));
  await select();
  await screen.findByRole("button", {name:/确认添加.*240/});
  expect(screen.getAllByRole("checkbox")).toHaveLength(30);
  fireEvent.click(screen.getByText("2"));
  expect(screen.getByRole("checkbox", {name:"30.pdf"})).toBeChecked();
  expect(api.post).toHaveBeenCalledTimes(240);
  expect(diagnostics.mock.calls.some(args => String(args[0]).includes("Maximum update depth exceeded"))).toBe(false);
});

it("opens saved and existing originals in the destination, keeping the collection link", async () => {
  api.post.mockResolvedValueOnce({data:{status:"already_present",document_id:"existing #1"}})
    .mockResolvedValueOnce(review())
    .mockResolvedValueOnce({data:{status:"imported",document_id:"new-pdf"}});
  open([pdf("one"),pdf("two")]); await select();
  const existing = await screen.findByRole("link", {name:"打开原件 one.pdf"});
  expect(existing).toHaveAttribute("href", "/lib/knowledge/knowledge/ds-papers/existing%20%231");
  expect(existing).toHaveAttribute("target", "_blank");
  expect(screen.queryByRole("link", {name:"打开原件 two.pdf"})).toBeNull();
  fireEvent.click(button(/确认添加.*1/));
  const copied = await screen.findByRole("link", {name:"打开原件 two.pdf"});
  expect(copied).toHaveAttribute("href", "/lib/knowledge/knowledge/ds-papers/new-pdf");
  expect(copied).toHaveAttribute("rel", "noopener noreferrer");
  expect(screen.getByRole("link", {name:/打开目标论文集/})).toHaveAttribute("href", "/lib/knowledge/detail/ds-papers");
  expect(screen.getAllByRole("link")).toHaveLength(3);
});

it("never links uncertain, cross-library or malformed destination IDs", () => {
  const result = {status:"already_present" as const, document_id:"existing"};
  for (const id of ["", " ", ".", "..", "a/b", "a\\b", "%2e%2e", "a\nb", "\ud800"]) {
    expect(pdfOriginalHref(id, result)).toBeUndefined();
    expect(pdfOriginalHref("papers", {...result,document_id:id})).toBeUndefined();
  }
  expect(pdfOriginalHref("papers", {...result, dataset_id:"unrelated"})).toBeUndefined();
  expect(pdfOriginalHref("papers", {...result, target_dataset_id:"unrelated"})).toBeUndefined();
  expect(pdfOriginalHref("papers", {status:"imported"})).toBeUndefined();
  expect(pdfOriginalHref("papers", {...result, name:"x", source_sha256:digest, source_version:"v1", status:"variant"})).toBeUndefined();
});
