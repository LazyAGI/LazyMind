import { useLayoutEffect, useRef, useState } from "react";
import { Modal, message } from "antd";
import { AgentAppsAuth, AUTH_LOGOUT_EVENT, AUTH_USER_CHANGE_EVENT } from "@/components/auth";
import { useDatasetPermissionStore } from "@/modules/knowledge/store/dataset_permission";
import { DocumentServiceApi } from "@/modules/knowledge/utils/request";
import { DocTypeEnum, type Doc } from "@/api/generated/knowledge-client";

// The static Ant dialog lives outside the table. An old confirmation must
// never submit with the credentials of a later login or a different dataset.
export function useDocumentActions(dataset: string, zh: boolean, handleAccessDenied?: (error: unknown) => boolean) {
  const [session] = useState(() => AgentAppsAuth.getSessionIdentity());
  const mounted = useRef(false);
  const dialog = useRef<ReturnType<typeof Modal.confirm>>();
  const current = () => mounted.current && session === AgentAppsAuth.getSessionIdentity()
    && !!dataset && useDatasetPermissionStore.getState().currentDataset?.dataset_id === dataset;
  const writable = () => current() && useDatasetPermissionStore.getState().hasWritePermission();

  useLayoutEffect(() => {
    mounted.current = true;
    const invalidate = (reload: boolean) => {
      if (!mounted.current) return;
      mounted.current = false;
      dialog.current?.destroy();
      dialog.current = undefined;
      const store = useDatasetPermissionStore.getState();
      if (store.currentDataset?.dataset_id !== dataset) return;
      store.clearDataset();
      if (reload && AgentAppsAuth.isLoggedIn()) void store.loadDataset(dataset, true).catch(() => {});
    };
    const sync = () => {
      if (session !== AgentAppsAuth.getSessionIdentity()) invalidate(true);
    };
    // Logout is dispatched before local credentials are removed.
    const logout = () => invalidate(false);
    window.addEventListener(AUTH_USER_CHANGE_EVENT, sync);
    window.addEventListener(AUTH_LOGOUT_EVENT, logout);
    window.addEventListener("storage", sync);
    sync();
    return () => {
      mounted.current = false;
      dialog.current?.destroy();
      dialog.current = undefined;
      window.removeEventListener(AUTH_USER_CHANGE_EVENT, sync);
      window.removeEventListener(AUTH_LOGOUT_EVENT, logout);
      window.removeEventListener("storage", sync);
    };
  }, [dataset, session]);

  function confirmDelete(records: Doc[], onSuccess: () => void) {
    if (!writable() || dialog.current) return;
    const targets = new Map(records.map(item => [item.document_id, item]));
    if (!targets.size || [...targets.keys()].some(id => !id)) return;
    const names = [...targets.keys()] as string[];
    const recursive = records.some(item => item.type === DocTypeEnum.Folder);
    let submitting = false;
    dialog.current = Modal.confirm({
      title: zh ? "确认删除所选内容？" : "Delete the selected items?",
      content: <>
        <ul style={{ maxHeight: 180, overflow: "auto", paddingLeft: 18 }}>
          {[...targets.values()].map(item => <li key={item.document_id}>{item.rel_path || item.display_name || item.document_id}</li>)}
        </ul>
        {recursive && <p>{zh ? "将删除所选文件夹内的全部内容，包括未展开和不匹配搜索条件的文件。" :
          "This includes all folder contents, even collapsed items and files outside the search results."}</p>}
        {zh ? "此操作无法撤销。" : "This cannot be undone."}
      </>,
      okText: zh ? "删除" : "Delete",
      cancelText: zh ? "取消" : "Cancel",
      okButtonProps: { danger: true },
      afterClose: () => { dialog.current = undefined; },
      onOk: async () => {
        if (submitting || !writable()) return;
        submitting = true;
        try {
          await DocumentServiceApi().documentServiceBatchDeleteDocument({
            dataset, batchDeleteDocumentRequest: { parent: "", names },
          });
        } catch (error) {
          submitting = false;
          if (current() && handleAccessDenied?.(error)) {
            message.error(zh ? "权限已变化，未能删除。" : "Access changed. Deletion failed.");
            return;
          }
          if (current()) message.error(zh ? "删除未完成，请刷新后核对。" : "Deletion failed. Refresh to check the items.");
          throw error;
        }
        if (current()) onSuccess();
      },
    });
  }
  return { current, writable, confirmDelete };
}
