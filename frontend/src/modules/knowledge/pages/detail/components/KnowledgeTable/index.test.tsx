import { ConfigProvider } from "antd";
import { createRef } from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktopTestTranslation as t, installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import type { Dataset } from "@/api/generated/knowledge-client";
import KnowledgeTable, { type IKnowledgeListRef } from "./index";

const api = vi.hoisted(() => ({ search: vi.fn(), tasks: vi.fn(), remove: vi.fn(), detail: vi.fn(), readOnly: false }));
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t, i18n: { language: "zh" } }) }));
vi.mock("react-router-dom", () => ({ useNavigate: () => vi.fn() }));
vi.mock("@/modules/modelProvider/contexts/RAGComponentContext", () => ({ useRAGComponent: () => ({ availability: "ready" }) }));
vi.mock("@/modules/knowledge/utils/request", () => ({
  DocumentServiceApi: () => ({ documentServiceSearchDocuments: api.search }),
  TaskServiceApi: () => ({ listTasks: api.tasks }),
}));
vi.mock("@/modules/knowledge/store/dataset_permission", () => ({
  useDatasetPermissionStore: (select: (store: unknown) => boolean) =>
    select({ hasWritePermission: () => !api.readOnly, hasOnlyReadPermission: () => api.readOnly, hasUploadPermission: () => false }),
}));
vi.mock("./useDocumentActions", () => ({
  useDocumentActions: () => ({ current: () => true, writable: () => !api.readOnly, confirmDelete: api.remove }),
}));
vi.mock("@/modules/knowledge/paper/DocumentPdfParseStatus", () => ({
  default: ({ document }: { document: string }) => <span data-status={document} />,
}));
vi.mock("@/components/auth", () => ({ AgentAppsAuth: {} }));
vi.mock("@/components/request", () => ({ localizeErrorCode: (key: string) => key }));
vi.mock("@/modules/knowledge/api/academicReferences", () => ({}));
vi.mock("@/modules/knowledge/components/RenameModel", async () => ({ default: (await import("react")).forwardRef(() => null) }));
vi.mock("../RestartKnowledgeModal", async () => ({ default: (await import("react")).forwardRef(() => null) }));
vi.mock("../CopyMoveModal", () => ({ default: () => null }));
vi.mock("../batchEditTags", () => ({ default: () => null }));
vi.mock("../batchMoveModal", () => ({ default: () => null }));
vi.mock("./editTags", () => ({ default: () => null }));

const folder = { document_id: "f", display_name: "草稿", type: "FOLDER", rel_path: "历史/草稿" };
const file = { document_id: "d", display_name: "草稿.pdf", type: "PDF", document_stage: "SUCCESS", rel_path: "历史/草稿/草稿.pdf", p_id: "f" };
function page(...documents: unknown[]) { return { data: { documents, total_size: documents.length } }; }
function mount(onSelectedCount?: (count: number) => void) {
  const ref = createRef<IKnowledgeListRef>();
  render(<ConfigProvider theme={{ token: { motion: false } }}><KnowledgeTable ref={ref} onSelectedCount={onSelectedCount} detail={{ dataset_id: "ds" } as Dataset}
    documentParsingEnabled getDetail={api.detail} onImportKnowledge={vi.fn()} getImportingTotal={vi.fn()} /></ConfigProvider>);
  return ref;
}
beforeEach(() => {
  api.readOnly = false;
  installDesktopTestDOM();
  const getStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => getStyle(element));
  api.tasks.mockResolvedValue({ data: { tasks: [] } });
  api.search.mockResolvedValueOnce(page(folder));
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks(); });

it("selects only the files on the search page even when their containing folder also matches", async () => {
  const ref = mount();
  await screen.findByText("草稿");
  api.search.mockResolvedValueOnce(page(folder, file));
  await act(async () => ref.current!.refresh("草稿"));
  expect(screen.getByText("历史/草稿")).toBeVisible();
  expect(screen.queryByRole("checkbox", { name: "选择 草稿" })).toBeNull();
  fireEvent.click(screen.getByRole("checkbox", { name: "选择本页文档" }));
  ref.current!.deleteKnowledge();
  expect(api.remove.mock.calls[0][0].map((row: typeof file) => row.document_id)).toEqual(["d"]);
  api.search.mockResolvedValueOnce(page(file));
  fireEvent.click(screen.getByRole("button", { name: "草稿" }));
  const back = await screen.findByRole("button", { name: "返回搜索结果" });
  await waitFor(() => expect(screen.getByRole("checkbox", { name: "选择 草稿.pdf" })).not.toBeChecked());
  api.search.mockResolvedValueOnce(page(folder, file));
  fireEvent.click(back);
  await screen.findByText("草稿");
  expect(api.tasks).not.toHaveBeenCalled();
});

it("keeps all 2501 children selectable without mounting thousands of PDF status requests", async () => {
  const ref = mount();
  const children = Array.from({ length: 2501 }, (_, i) => ({ ...file, document_id: "d" + i, display_name: i + ".pdf" }));
  for (let i = 0; i < children.length; i += 1000) {
    api.search.mockResolvedValueOnce({ data: {
      documents: children.slice(i, i + 1000), total_size: children.length, next_page_token: i < 2000 ? String(i + 1000) : "",
    } });
  }
  fireEvent.click(await screen.findByRole("button", { name: "草稿" }));
  await screen.findByText("0.pdf");
  expect(ref.current!.treeData[0].children).toHaveLength(2501);
  expect(document.querySelectorAll("[data-status]").length).toBeLessThan(50);
  fireEvent.click(screen.getByRole("checkbox", { name: "选择本页文档" }));
  ref.current!.deleteKnowledge();
  expect(api.remove.mock.calls[0][0]).toHaveLength(2502);
  expect(api.search).toHaveBeenCalledTimes(4);
  expect(api.tasks).not.toHaveBeenCalled();
});

it("fetches a new failure reason on task refresh instead of retaining an older task's error", async () => {
  const ref = mount();
  await screen.findByText("草稿");
  const failed = { ...file, document_stage: "FAILED" };
  for (const reason of ["旧错误", "新错误"]) {
    api.tasks.mockResolvedValueOnce({ data: { tasks: [{ document_id: "d", err_msg: reason }] } });
    api.search.mockResolvedValueOnce(page(failed));
    await act(async () => ref.current!.getTableData());
  }
  fireEvent.mouseEnter(screen.getByText(t("knowledge.stageFailed")));
  expect(await screen.findByText("新错误")).toHaveAttribute("role", "tooltip");
  expect(screen.queryByText("旧错误")).toBeNull();
  expect(api.tasks).toHaveBeenCalledTimes(2);
});

it("forgets all cached rows when a recursive batch read loses access", async () => {
  const ref = mount();
  fireEvent.click(await screen.findByRole("checkbox", { name: "选择 草稿" }));
  api.search.mockRejectedValueOnce({ response: { status: 403 } });
  await act(async () => ref.current!.openBatchMove());
  expect(api.detail).toHaveBeenCalledOnce();
  expect(ref.current!.treeData).toEqual([]);
  expect(screen.queryByText("草稿")).toBeNull();
  expect(screen.getByText("无法加载文档列表")).toBeVisible();
});

it("reports effective selection to the library toolbar and clears from it", async () => {
  const count = vi.fn();
  const ref = mount(count);
  await screen.findByText("草稿");
  const all = screen.getByRole("checkbox", { name: "选择本页文档" });
  fireEvent.click(all);
  expect(count).toHaveBeenLastCalledWith(1);
  act(() => ref.current!.clearSelection());
  expect(count).toHaveBeenLastCalledWith(0);
  expect(all).not.toBeChecked();
});
