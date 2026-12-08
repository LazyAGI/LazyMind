import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import LocalDataSourcePage from "./LocalDataSourcePage";

const scan = vi.hoisted(() => ({
  listSources: vi.fn(),
  listBindingChatSettings: vi.fn(),
  getSource: vi.fn(),
  getSourceSummary: vi.fn(),
  listSourceDocuments: vi.fn(),
  createSource: vi.fn(),
  triggerSourceSync: vi.fn(),
  updateBindingChatSetting: vi.fn(),
}));

vi.mock("react-i18next", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-i18next")>()),
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("@/components/auth", () => ({
  AgentAppsAuth: { getUserInfo: () => ({ role: "system-admin" }) },
}));

vi.mock("@/modules/dataSource/api/clients", () => ({
  dataSourceScanApi: scan,
  dataSourceCloudOauthApi: {},
}));

vi.mock("@/modules/dataSource/api/localPathRecommendations", () => ({
  listLocalPathRecommendations: async () => ({
    data: { items: [{ target_ref: "/allowed/notes", display_name: "Notes folder" }] },
  }),
}));

const configure = "modelProvider.cloudDocuments.localChatDirectoriesConfigure";
const source = { source_id: "source-1", name: "Notes", source_options: { source_type: "local" } };
const binding = {
  binding_id: "binding-1",
  connector_type: "local_fs",
  target_type: "local_path",
  target_ref: "/allowed/notes",
  status: "ACTIVE",
};

function openLocalDocuments() {
  return render(
    <MemoryRouter initialEntries={["/cloud-documents/local"]}>
      <LocalDataSourcePage />
    </MemoryRouter>,
  );
}

describe("local documents", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    scan.listSources.mockResolvedValue({ data: { items: [], total: 0 } });
    scan.listBindingChatSettings.mockResolvedValue({ data: { sources: [] } });
    scan.getSource.mockResolvedValue({ data: { source, bindings: [binding] } });
    scan.getSourceSummary.mockResolvedValue({ data: { last_success_at: "2026-12-08T00:00:00Z" } });
    scan.listSourceDocuments.mockResolvedValue({ data: { items: [], total: 0 } });
    scan.triggerSourceSync.mockResolvedValue({ data: {} });
  });

  it("selects and saves a first directory on the page and shows the synced document", async () => {
    scan.createSource.mockImplementation(async () => {
      scan.listSources.mockResolvedValue({ data: { items: [source], total: 1 } });
      return { data: { source } };
    });
    scan.getSourceSummary.mockResolvedValueOnce({
      data: { last_success_at: "2026-12-08T00:00:00Z", pending_task_count: 0 },
    });
    scan.listSourceDocuments
      .mockResolvedValueOnce({
        data: {
          items: [{
            object_key: "notes.md",
            display_name: "notes.md",
            effective_parse_status: "PENDING_PARSE",
          }],
          total: 1,
        },
      })
      .mockResolvedValue({
        data: { items: [{ object_key: "notes.md", display_name: "notes.md" }], total: 1 },
      });

    openLocalDocuments();
    await screen.findByText("modelProvider.cloudDocuments.localDirectoriesEmpty");
    fireEvent.click(screen.getByRole("button", { name: new RegExp(configure) }));
    expect(await screen.findByLabelText("admin.dataSourceAccessPath")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("admin.dataSourceKnowledgeBaseName"), {
      target: { value: "Notes" },
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: /Notes folder/ }));
    fireEvent.click(screen.getByRole("button", {
      name: "modelProvider.cloudDocuments.localSaveAndSync",
    }));

    await screen.findByRole("region", { name: binding.target_ref });
    expect(scan.createSource).toHaveBeenCalledWith({
      createSourceRequest: expect.objectContaining({
        name: "Notes",
        bindings: [expect.objectContaining({ target_ref: binding.target_ref })],
      }),
    });
    expect(scan.triggerSourceSync).toHaveBeenCalledWith(expect.objectContaining({
      sourceId: source.source_id,
    }), expect.anything());
    expect(await screen.findByText("modelProvider.cloudDocuments.localSyncProcessingPending"))
      .toBeInTheDocument();
    expect(screen.queryByText("modelProvider.cloudDocuments.localSyncRunning")).not.toBeInTheDocument();
    expect(await screen.findByText(
      "modelProvider.cloudDocuments.localSyncComplete", {}, { timeout: 4000 },
    )).toBeInTheDocument();
    expect(screen.getByText("notes.md")).toBeInTheDocument();
  });

  it("refreshes a failed first scan when the backend retries successfully", async () => {
    scan.listSources.mockResolvedValue({ data: { items: [source], total: 1 } });
    scan.getSourceSummary.mockResolvedValueOnce({
      data: { last_error: { code: "2000509" } },
    });

    openLocalDocuments();
    expect(await screen.findByText("modelProvider.cloudDocuments.localSyncFailed")).toBeInTheDocument();
    expect(await screen.findByText(
      "modelProvider.cloudDocuments.localDocumentsEmpty", {}, { timeout: 4000 },
    )).toBeInTheDocument();
  });

  it("keeps scanned documents visible when subsequent document processing fails", async () => {
    scan.listSources.mockResolvedValue({ data: { items: [source], total: 1 } });
    scan.getSourceSummary.mockResolvedValue({
      data: { last_success_at: "2026-12-08T00:00:00Z", failed_task_count: 1 },
    });
    scan.listSourceDocuments.mockResolvedValue({
      data: { items: [{ object_key: "notes.md", display_name: "notes.md" }], total: 1 },
    });

    openLocalDocuments();
    expect(await screen.findByText("modelProvider.cloudDocuments.localSyncProcessingFailed"))
      .toBeInTheDocument();
    expect(screen.getByText("notes.md")).toBeInTheDocument();
  });

  it.each([
    { status: "PARSED", failedTasks: 1 },
    { status: "PARSE_FAILED", failedTasks: 0 },
  ])("shows newer document failure evidence ($status, $failedTasks tasks)", async ({ status, failedTasks }) => {
    scan.listSources.mockResolvedValue({ data: { items: [source], total: 1 } });
    scan.getSourceSummary.mockResolvedValue({
      data: { last_success_at: "2026-12-08T00:00:00Z", failed_task_count: 0 },
    });
    scan.listSourceDocuments.mockResolvedValue({
      data: {
        items: [{ object_key: "notes.md", display_name: "notes.md", effective_parse_status: status }],
        total: 21,
        summary: { failed_task_count: failedTasks },
      },
    });

    openLocalDocuments();
    expect(await screen.findByText("modelProvider.cloudDocuments.localSyncProcessingFailed"))
      .toBeInTheDocument();
    expect(screen.queryByText("modelProvider.cloudDocuments.localSyncComplete")).not.toBeInTheDocument();
  });

  it("shows active sync when the newer document response includes a queued task", async () => {
    scan.listSources.mockResolvedValue({ data: { items: [source], total: 1 } });
    scan.listSourceDocuments.mockResolvedValue({
      data: {
        items: [{
          object_key: "notes.md",
          display_name: "notes.md",
          effective_parse_status: "PENDING_PARSE",
        }],
        total: 1,
        summary: { pending_task_count: 1 },
      },
    });

    openLocalDocuments();
    expect(await screen.findByText("modelProvider.cloudDocuments.localSyncRunning")).toBeInTheDocument();
  });

  it("shows the persisted empty directory when chat retrieval is disabled", async () => {
    scan.listSources.mockResolvedValue({ data: { items: [source], total: 1 } });
    scan.listBindingChatSettings.mockResolvedValue({
      data: { sources: [{ ...source, bindings: [{ ...binding, chat_enabled: true }] }] },
    });
    scan.updateBindingChatSetting.mockImplementation(async () => {
      scan.listBindingChatSettings.mockResolvedValue({
        data: { sources: [{ ...source, bindings: [{ ...binding, chat_enabled: false }] }] },
      });
    });

    const view = openLocalDocuments();
    await screen.findByText("modelProvider.cloudDocuments.localDocumentsEmpty");
    fireEvent.click(screen.getByRole("button", {
      name: /modelProvider.cloudDocuments.localChatDirectoriesTitle/,
    }));
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select /allowed/notes" }));
    fireEvent.click(screen.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(scan.updateBindingChatSetting).toHaveBeenCalledWith({
      bindingId: binding.binding_id,
      updateBindingChatSettingRequest: { chat_enabled: false },
    }));
    expect(screen.getByRole("region", { name: binding.target_ref })).toBeInTheDocument();

    view.unmount();
    openLocalDocuments();
    await screen.findByRole("region", { name: binding.target_ref });
    expect(await screen.findByText("modelProvider.cloudDocuments.localDocumentsEmpty")).toBeInTheDocument();
  });
});
