import { describe, expect, it, vi } from "vitest";
import type { ManagementContext } from "./context";
import { createSaveActions } from "./createSaveActions";

const scan = vi.hoisted(() => ({
  createSource: vi.fn(),
  triggerSourceSync: vi.fn(),
}));

vi.mock("../../api/clients", () => ({ dataSourceScanApi: scan }));
vi.mock("@/runtime/desktopBridge", () => ({ authorizeLocalFolders: async () => null }));
vi.mock("antd", () => ({ message: { warning: vi.fn(), error: vi.fn(), success: vi.fn() } }));

describe("saving a local directory when initial sync cannot be started", () => {
  it.each([false, true])("only closes the wizard for the local documents page (%s)", async (localDocumentsPage) => {
    scan.createSource.mockResolvedValue({ data: { source: { source_id: "local-source" } } });
    scan.triggerSourceSync.mockRejectedValue({ isAxiosError: true });
    const handleCloseWizard = vi.fn();
    const refreshSources = vi.fn();
    const ctx = {
      t: (key: string) => key,
      form: {
        validateFields: vi.fn(),
        getFieldsValue: () => ({ knowledgeBase: "Notes", path: ["/allowed/notes"] }),
      },
      scanAgents: [],
      wizardMode: "create",
      selectedType: "local",
      canCreateLocalSource: true,
      showSavedLocalDirectoryOnSyncFailure: localDocumentsPage,
      setWizardSaving: vi.fn(),
      setWizardSavingMode: vi.fn(),
      setValidatedAgentId: vi.fn(),
      handleCloseWizard,
      refreshSources,
    } as unknown as ManagementContext;

    await createSaveActions(ctx).handleSave("createAndSync");

    expect(refreshSources).toHaveBeenCalledTimes(localDocumentsPage ? 1 : 0);
    expect(handleCloseWizard).toHaveBeenCalledTimes(localDocumentsPage ? 1 : 0);
  });
});
