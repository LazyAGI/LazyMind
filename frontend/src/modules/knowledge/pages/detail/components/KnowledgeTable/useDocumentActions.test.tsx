import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useDocumentActions } from "./useDocumentActions";
import { DocTypeEnum, type Doc } from "@/api/generated/knowledge-client";

const api = vi.hoisted(() => ({
  session: "A", dataset: "ds", write: true,
  confirm: vi.fn(), destroy: vi.fn(), clear: vi.fn(), reload: vi.fn(), remove: vi.fn(),
}));
vi.mock("antd", () => ({ Modal: { confirm: api.confirm }, message: { error: vi.fn() } }));
vi.mock("@/components/auth", () => ({
  AgentAppsAuth: { getSessionIdentity: () => api.session, isLoggedIn: () => !!api.session },
  AUTH_USER_CHANGE_EVENT: "user-change", AUTH_LOGOUT_EVENT: "logout",
}));
vi.mock("@/modules/knowledge/store/dataset_permission", () => ({
  useDatasetPermissionStore: { getState: () => ({
    currentDataset: { dataset_id: api.dataset }, hasWritePermission: () => api.write,
    clearDataset: api.clear, loadDataset: api.reload,
  }) },
}));
vi.mock("@/modules/knowledge/utils/request", () => ({
  DocumentServiceApi: () => ({ documentServiceBatchDeleteDocument: api.remove }),
}));

const items = [{ document_id: "folder", type: DocTypeEnum.Folder }, { document_id: "file" }] as Doc[];
beforeEach(() => {
  api.session = "A";
  api.dataset = "ds";
  api.write = true;
  api.confirm.mockReturnValue({ destroy: api.destroy });
  api.reload.mockResolvedValue({});
  api.remove.mockResolvedValue({});
});
afterEach(() => { cleanup(); vi.clearAllMocks(); });

it.each(["user-change", "storage", "logout", "permission", "dataset", "unmount"])(
  "blocks stale confirmation after %s", async reason => {
    const { result, unmount } = renderHook(() => useDocumentActions("ds", true));
    const done = vi.fn();
    result.current.confirmDelete(items, done);
    const modal = api.confirm.mock.calls[0][0];
    if (reason === "permission") api.write = false;
    else if (reason === "dataset") api.dataset = "other";
    else if (reason === "unmount") unmount();
    else {
      if (reason !== "logout") api.session = "B";
      act(() => { window.dispatchEvent(new Event(reason)); });
      expect(api.clear).toHaveBeenCalledOnce();
      expect(api.destroy).toHaveBeenCalledOnce();
    }
    await modal.onOk();
    expect(api.remove).not.toHaveBeenCalled();
    expect(done).not.toHaveBeenCalled();
  },
);

it("deduplicates targets, waits for deletion and does not refresh a later login", async () => {
  const { result } = renderHook(() => useDocumentActions("ds", true));
  const done = vi.fn();
  result.current.confirmDelete([...items, ...items], done);
  const modal = api.confirm.mock.calls[0][0];
  const request = modal.onOk();
  await modal.onOk();
  expect(api.remove).toHaveBeenCalledOnce();
  expect(api.remove).toHaveBeenCalledWith({ dataset: "ds", batchDeleteDocumentRequest: { parent: "", names: ["folder", "file"] } });
  await request;
  expect(done).toHaveBeenCalledOnce();
  modal.afterClose();
  result.current.confirmDelete(items, done);
  const pending = api.confirm.mock.calls[1][0].onOk();
  api.session = "B";
  await pending;
  expect(done).toHaveBeenCalledOnce();
});

it("invalidates the listing and closes a stale delete confirmation on a server permission change", async () => {
  const denied = vi.fn().mockReturnValue(true);
  const { result } = renderHook(() => useDocumentActions("ds", true, denied));
  const done = vi.fn();
  const error = { response: { status: 403 } };
  api.remove.mockRejectedValueOnce(error);
  result.current.confirmDelete(items, done);
  await api.confirm.mock.calls[0][0].onOk();
  expect(denied).toHaveBeenCalledWith(error);
  expect(done).not.toHaveBeenCalled();
});
