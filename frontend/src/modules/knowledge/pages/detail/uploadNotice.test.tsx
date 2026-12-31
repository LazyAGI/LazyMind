import { act, cleanup, fireEvent, render, screen, within, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktopTestTranslation as t, installDesktopTestDOM } from "@/test/desktopResourceFixtures";
const mocks = vi.hoisted(() => ({ availability: "ready", write: true, start: vi.fn(), search: vi.fn(), open: vi.fn(), readOnly: false, scene: "general", load: vi.fn().mockResolvedValue(undefined) }));
vi.mock("react-i18next", async (importOriginal) => ({ ...await importOriginal<typeof import("react-i18next")>(), useTranslation: () => ({ t }) }));
vi.mock("@/components/auth", () => ({ AgentAppsAuth: { getUserInfo: () => ({}) } }));
vi.mock("@/components/request", () => ({ BASE_URL: "", axiosInstance: { get: vi.fn().mockResolvedValue({ data: { ready: true } }) }, localizeErrorCode: (_code: string, fallback: string) => fallback }));
vi.mock("@/modules/knowledge/utils/polling", () => ({ default: class { start = mocks.start; cancel() {} } }));
vi.mock("@/modules/knowledge/utils/request", () => ({ TaskServiceApi: () => ({ listTasks: vi.fn().mockResolvedValue({ data: { tasks: [] } }) }), DocumentServiceApi: () => ({ documentServiceSearchDocuments: mocks.search, documentServiceAllDocumentTags: vi.fn().mockResolvedValue({ data: { tags: [] } }) }) }));
vi.mock("@/modules/knowledge/store/dataset_permission", () => ({ useDatasetPermissionStore: (selector: (state: unknown) => unknown) => selector({ currentDataset: { dataset_id: "ds", display_name: "手册", scene: mocks.scene }, loadDataset: mocks.load, hasOnlyReadPermission: () => mocks.readOnly, hasUploadPermission: () => !mocks.readOnly, hasWritePermission: () => !mocks.readOnly && mocks.write }) }));
vi.mock("@/hooks/useModelFeatures", () => ({ fetchModelFeatures: vi.fn().mockResolvedValue({}), isImageEmbedRequired: () => false, MODEL_FEATURES_CHANGED_EVENT: "features" }));
vi.mock("@/modules/modelProvider/contexts/RAGComponentContext", () => ({ useRAGComponent: () => ({ availability: mocks.availability }) }));
vi.mock("@/modules/user/uiPreferencesApi", () => ({ fetchUserUiPreferences: vi.fn().mockResolvedValue({ document_parsing_enabled: true }), USER_UI_PREFERENCES_CHANGED_EVENT: "preferences" }));
vi.mock("./components/ImportKnowledgeModal", async () => {
  const { forwardRef, useImperativeHandle } = await import("react");
  return { default: forwardRef((_props, ref) => {
    useImperativeHandle(ref, () => ({ handleOpen: mocks.open }));
    return null;
  }) };
});
vi.mock("./components/ImportTaskManage", async () => ({ default: (await import("react")).forwardRef(() => null) }));
vi.mock("./components/ImportTaskList", () => ({ TaskTab: {} }));
vi.mock("@/modules/knowledge/paper/PaperLibrary", () => ({ default: () => <div data-testid="paper-library" /> }));
vi.mock("@/modules/knowledge/paper/pdfUpload", () => ({ createPaperPdfUploader: () => vi.fn() }));
vi.mock("@/modules/knowledge/components/KnowledgeBaseSyncNow", () => ({ default: () => null }));
vi.mock("@/components/ui", () => ({ DetailPageHeader: ({ title }: { title: React.ReactNode }) => <header>{title}</header> }));
import Detail from "./index";
afterEach(cleanup);
beforeEach(() => { mocks.availability = "ready"; mocks.write = true; mocks.readOnly = false; mocks.scene = "general"; vi.clearAllMocks();
  mocks.search.mockImplementation(async ({ searchDocumentsRequest: query }) => {
    const folder = { document_id: "folder", display_name: "指南", type: "FOLDER", rel_path: "指南" };
    const file = { document_id: "file", display_name: "guide.md", type: "MD", p_id: "folder", children: [] };
    const documents = query.entry_kind === "folder" ? [folder] : query.entry_kind === "file" ? [file] : [folder, file];
    return { data: { documents, total_size: documents.length } };
  });
});
async function renderDetail() {
  installDesktopTestDOM();
  await act(async () => { render(<MemoryRouter initialEntries={["/ds"]}><Routes><Route path="/:id" element={<Detail />} /></Routes></MemoryRouter>); });
}

it.each([false, true])("renders files with empty children without a row expander (readOnly=%s)", async (readOnly) => {
  mocks.readOnly = readOnly;
  await renderDetail();
  const name = screen.getByRole("button", { name: /guide\.md/ });
  expect(name).toBeEnabled();
  expect(name.closest("td")!.querySelector("button[aria-expanded]")).toBeNull();
});

it("keeps folders out of the file table and scopes search and import to the selected folder", async () => {
  await renderDetail();
  const rail = screen.getByRole("complementary", { name: t("knowledge.libraryActions") });
  expect(screen.getByText("guide.md")).toBeVisible();
  expect(within(screen.getByRole("region", { name: "手册" })).queryByText("指南")).toBeNull();
  fireEvent.click(within(rail).getByText("指南"));
  const search = screen.getByRole("searchbox", { name: t("knowledge.searchDocPlaceholder") });
  fireEvent.change(search, { target: { value: "guide" } });
  fireEvent.keyDown(search, { key: "Enter", code: "Enter", charCode: 13, keyCode: 13 });
  await waitFor(() => expect(mocks.search).toHaveBeenCalledWith(expect.objectContaining({
    searchDocumentsRequest: expect.objectContaining({ entry_kind: "file", p_id: "folder", keyword: "guide" }),
  })));
  fireEvent.click(screen.getByRole("button", { name: t("knowledge.importFile") }));
  fireEvent.click(await screen.findByRole("menuitem", { name: t("knowledge.importFile") }));
  expect(mocks.open).toHaveBeenCalledWith(expect.objectContaining({ p_id: "folder", targetPath: "指南" }));
});

it("joins folders across pages and scopes the file list to a nested folder", async () => {
  mocks.search.mockImplementation(async ({ searchDocumentsRequest: query }) => {
    if (query.entry_kind === "file") return { data: { documents: [], total_size: 0 } };
    const child = { document_id: "nested", display_name: "入门", type: "FOLDER", p_id: "parent" };
    const parent = { document_id: "parent", display_name: "指南", type: "FOLDER" };
    return { data: query.page_token === "next"
      ? { documents: [parent] }
      : { documents: [child], next_page_token: "next" } };
  });
  await renderDetail();
  const rail = screen.getByRole("navigation", { name: t("knowledge.folder") });
  expect(within(rail).queryByText("入门")).toBeNull();
  fireEvent.click(within(rail).getByRole("img", { name: "caret-down" }));
  fireEvent.click(await within(rail).findByText("入门"));
  await waitFor(() => expect(mocks.search).toHaveBeenCalledWith(expect.objectContaining({
    searchDocumentsRequest: expect.objectContaining({ entry_kind: "file", p_id: "nested", recursive: false }),
  })));
  fireEvent.click(within(rail).getByRole("button", { name: new RegExp(t("knowledge.documentList")) }));
  await waitFor(() => expect(mocks.search).toHaveBeenLastCalledWith(expect.objectContaining({
    searchDocumentsRequest: expect.objectContaining({ entry_kind: "file", p_id: "", recursive: true }),
  })));
});

it("returns the document panel to the top when paging through files", async () => {
  mocks.search.mockImplementation(async ({ searchDocumentsRequest: query }) => ({
    data: query.entry_kind === "folder" ? { documents: [] } : {
      documents: [{ document_id: "file", display_name: "guide.md", type: "MD" }], total_size: 11,
    },
  }));
  await renderDetail();
  const panel = screen.getByRole("region", { name: "手册" });
  panel.scrollTop = 500;
  fireEvent.click(within(panel).getByText("2"));
  await waitFor(() => expect(panel.scrollTop).toBe(0));
});

it("shows file details together and keeps tag editing available", async () => {
  mocks.search.mockImplementation(async ({ searchDocumentsRequest: query }) => ({
    data: { documents: query.entry_kind === "folder" ? [] : [{
      document_id: "file", display_name: "project.md", type: "MD", tags: ["项目"],
      document_stage: "SUCCESS", creator: "admin", update_time: "2026-12-16T05:30:00Z",
    }] },
  }));
  await renderDetail();
  const file = screen.getByText("project.md").closest("td")!;
  expect(file).toHaveTextContent("admin");
  expect(file).toHaveTextContent("2026-12-16");
  expect(file).toHaveTextContent("项目");
  expect(within(file).getByRole("button", { name: t("paperTasks.editTags") })).toBeEnabled();
  expect(screen.getByText(t("knowledge.stageParsed"))).toBeVisible();
});

it("suggests importing only for writable empty libraries and distinguishes empty search results", async () => {
  mocks.search.mockResolvedValue({ data: { documents: [], total_size: 0 } });
  await renderDetail();
  expect(screen.getByText(t("knowledge.emptyDocumentsImport"))).toBeVisible();
  const search = screen.getByRole("searchbox");
  fireEvent.change(search, { target: { value: "missing" } });
  fireEvent.keyDown(search, { key: "Enter", keyCode: 13 });
  expect(await screen.findByText(t("knowledge.noDocumentResults"))).toBeVisible();
  cleanup();
  mocks.readOnly = true;
  await renderDetail();
  expect(screen.getByText(t("knowledge.emptyDocuments"))).toBeVisible();
  expect(screen.queryByText(t("knowledge.emptyDocumentsImport"))).toBeNull();
});

it("shows batch actions only for selected files and clears them when switching folders", async () => {
  await renderDetail();
  expect(screen.queryByRole("button", { name: t("knowledge.batchMove") })).toBeNull();
  fireEvent.click(screen.getByRole("checkbox", { name: "guide.md" }));
  fireEvent.click(screen.getByRole("button", { name: t("knowledge.batchMove") }));
  expect(await screen.findByRole("dialog")).toHaveTextContent(t("knowledge.selectedDocCount", { count: 1 }));
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  fireEvent.click(screen.getByRole("button", { name: t("paperTasks.clearSelection") }));
  expect(screen.queryByRole("button", { name: t("knowledge.batchMove") })).toBeNull();
  fireEvent.click(screen.getByRole("checkbox", { name: "guide.md" }));
  fireEvent.click(screen.getByText("指南"));
  expect(screen.queryByRole("button", { name: t("knowledge.batchMove") })).toBeNull();
});

it("keeps read-only documents searchable without mutation controls", async () => {
  mocks.readOnly = true;
  await renderDetail();
  expect(screen.getByText("指南")).toBeVisible();
  expect(screen.queryByRole("checkbox")).toBeNull();
  expect(screen.getByRole("searchbox", { name: t("knowledge.searchDocPlaceholder") })).toBeVisible();
  expect(screen.queryByRole("button", { name: t("knowledge.importFile") })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: t("knowledge.createFolder") })).not.toBeInTheDocument();
});

it("continues rendering paper collections with their own library", async () => {
  mocks.scene = "academic_papers";
  await renderDetail();
  expect(screen.getByTestId("paper-library")).toBeVisible();
  expect(mocks.search).not.toHaveBeenCalled();
});
it("shows WAITING tasks as background queueing without an upload warning", async () => {
  installDesktopTestDOM();
  await act(async () => { render(<MemoryRouter initialEntries={["/ds"]}><Routes><Route path="/:id" element={<Detail />} /></Routes></MemoryRouter>); });
  const poll = mocks.start.mock.calls[mocks.start.mock.calls.length - 1]![0];
  await act(async () => poll.onSuccess({ data: { tasks: [{ task_id: "queued", task_state: "WAITING" }], total_size: 1 } }));
  expect(screen.queryByText(t("knowledge.documentUploadingKeepTabOpen"))).not.toBeInTheDocument();
  expect(screen.getByText(t("knowledge.documentsQueuedForParsing", { count: 1 }))).toBeVisible();
});

for (const availability of ["missing", "checking", "error"]) {
  it(`keeps local folder and task operations usable when RAG is ${availability}`, async () => {
    installDesktopTestDOM();
    mocks.availability = availability;
    mocks.write = true;
    await act(async () => { render(<MemoryRouter initialEntries={["/ds"]}><Routes><Route path="/:id" element={<Detail />} /></Routes></MemoryRouter>); });
    expect(screen.getByRole("button", { name: t("knowledge.createFolder") })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: t("knowledge.importFile") }));
    expect(await screen.findByRole("menuitem", { name: t("knowledge.taskManageParse") })).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(screen.getByRole("checkbox", { name: "guide.md" }));
    expect(await screen.findByRole("button", { name: t("knowledge.batchMove") })).toBeEnabled();
    expect(screen.getByRole("button", { name: t("knowledge.batchDelete") })).toBeEnabled();
  });
}
it("does not grant folder or batch write operations to an upload-only user", async () => {
  installDesktopTestDOM();
  mocks.availability = "missing";
  mocks.write = false;
  await act(async () => { render(<MemoryRouter initialEntries={["/ds"]}><Routes><Route path="/:id" element={<Detail />} /></Routes></MemoryRouter>); });
  expect(screen.queryByRole("button", { name: t("knowledge.createFolder") })).not.toBeInTheDocument();
  expect(screen.queryByRole("checkbox")).toBeNull();
  expect(screen.queryByRole("button", { name: t("knowledge.batchMove") })).toBeNull();
});
