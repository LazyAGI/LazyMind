import { message } from "antd";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import ReferenceImportPreview from "./ReferenceImportPreview";

const api = vi.hoisted(() => ({ preview: vi.fn(), send: vi.fn(), close: vi.fn(), current: vi.fn() }));
vi.mock("@/modules/knowledge/api/academicReferences", () => ({
  previewDocumentReferencesImport: api.preview, startReferenceImport: api.send,
  isImportPreviewExpired: (e: unknown) => e === "expired",
}));
const row = (title: string, disposition = "downloadable") => ({
  title, work_id: title, preview_token: "token", disposition, fulltext_candidates: [{ url: "https://example.org/source.pdf" }],
});
function open() {
  render(<ReferenceImportPreview zh dataset="target" name="资料集" documents={["source"]}
    close={api.close} current={api.current} />);
}
beforeEach(() => {
  vi.resetAllMocks();
  installDesktopTestDOM();
  api.current.mockReturnValue(true);
  api.preview.mockResolvedValue([row("A"), row("B"), row("C", "already_present"), row("D", "importing"), row("E", "metadata_only")]);
  api.send.mockResolvedValue({ status: "pending", batch_id: "batch", total_items: 1 });
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });
it("requires an explicit decision and preserves checked references through filtering", async () => {
  open();
  expect((await screen.findByLabelText("C") as HTMLInputElement).disabled).toBe(true);
  expect((screen.getByLabelText("D") as HTMLInputElement).disabled).toBe(true);
  expect((screen.getByLabelText("E") as HTMLInputElement).disabled).toBe(true);
  expect(api.send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByLabelText("B"));
  fireEvent.change(screen.getByPlaceholderText(/搜索标题/), { target: { value: "A" } });
  expect(screen.getByText(/另选 1/)).toBeTruthy();
  fireEvent.click(screen.getByText("导入所选（1）"));
  await waitFor(() => expect(api.close).toHaveBeenCalledOnce());
  expect(api.send).toHaveBeenCalledWith("target", ["source"], [row("B")], expect.any(String), true);
});
it("keeps one key after an uncertain response and stops after a permission change", async () => {
  api.send.mockRejectedValueOnce("lost");
  open();
  fireEvent.click(await screen.findByLabelText("A"));
  const submit = screen.getByText("导入所选（1）");
  fireEvent.click(submit);
  fireEvent.click(submit);
  await screen.findByText(/未收到导入确认/);
  expect(api.send).toHaveBeenCalledOnce();
  api.current.mockReturnValue(false);
  fireEvent.click(submit);
  expect(api.send).toHaveBeenCalledOnce();
  api.current.mockReturnValue(true);
  fireEvent.click(submit);
  await waitFor(() => expect(api.close).toHaveBeenCalledOnce());
  expect(api.send.mock.calls[1][3]).toBe(api.send.mock.calls[0][3]);
});
it("refreshes an expired preview without silently reselecting any works", async () => {
  api.send.mockRejectedValueOnce("expired");
  open();
  fireEvent.click(await screen.findByLabelText("A"));
  fireEvent.click(screen.getByText("导入所选（1）"));
  fireEvent.click(await screen.findByText("重新预览"));
  expect((await screen.findByLabelText("A") as HTMLInputElement).checked).toBe(false);
  expect(api.send).toHaveBeenCalledOnce();
});

it("reports only the accepted count after server deduplication", async () => {
  const success = vi.spyOn(message, "success");
  open();
  fireEvent.click(await screen.findByLabelText("A"));
  fireEvent.click(screen.getByLabelText("B"));
  fireEvent.click(screen.getByText("导入所选（2）"));
  await waitFor(() => expect(success).toHaveBeenCalledWith(expect.stringContaining("已提交 1 篇")));
});

it("acknowledges an already queued selection without reporting a new submission", async () => {
  api.send.mockResolvedValueOnce({ status: "already_queued", total_items: 0 });
  const info = vi.spyOn(message, "info");
  const success = vi.spyOn(message, "success");
  open();
  fireEvent.click(await screen.findByLabelText("A"));
  fireEvent.click(screen.getByText("导入所选（1）"));
  await waitFor(() => expect(api.close).toHaveBeenCalledOnce());
  expect(info).toHaveBeenCalledWith("所选文献已在导入队列中");
  expect(success).not.toHaveBeenCalled();
});
