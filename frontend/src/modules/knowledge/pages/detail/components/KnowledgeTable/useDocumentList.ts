import { useLayoutEffect, useRef, useState, type SetStateAction } from "react";
import { DocTypeEnum } from "@/api/generated/knowledge-client";
import { DocumentServiceApi } from "@/modules/knowledge/utils/request";
import UIUtils from "@/modules/knowledge/utils/ui";
import type { TreeNode } from "./index";
import { folderDocuments } from "./folderDocuments";

interface Request {
  pId: string;
  parentNode?: TreeNode;
  level: number;
  page?: number;
  pageSize?: number;
  restoredTotal?: number;
}

const initialPage = { current: 1, pageSize: 10, total: 0 };
interface SearchFolder {
  id: string;
  path: string;
  results: typeof initialPage;
}
const initialScope = { keyword: "", folder: undefined as SearchFolder | undefined };
const initialTree = { rows: [] as TreeNode[], selected: [] as string[], expanded: [] as string[] };

function replaceChildren(rows: TreeNode[], id: string, children: TreeNode[]): TreeNode[] {
  return rows.map(row => {
    if (row.document_id === id) return { ...row, children, loaded: true };
    return row.children ? { ...row, children: replaceChildren(row.children, id, children) } : row;
  });
}

function collectIds(rows: TreeNode[], ids = new Set<string>()) {
  for (const row of rows) {
    if (row.document_id) ids.add(row.document_id);
    if (row.children) collectIds(row.children, ids);
  }
  return ids;
}

export function useDocumentList(dataset?: string, onAccessDenied?: () => void) {
  const [tree, setTree] = useState(initialTree);
  const [pagination, setPagination] = useState(initialPage);
  const [scope, setScope] = useState(initialScope);
  const [loading, setLoading] = useState(false);
  const [failures, setFailures] = useState(new Map<string, Request>());
  // A root request replaces the entire tree. Separate folder requests may
  // complete in either order, but only within that root's lifetime.
  const requests = useRef(new Map<string, symbol>());
  const view = useRef({ dataset, ...initialScope, ...initialPage });
  const alive = useRef(false);

  function setKeys(key: "selected" | "expanded", update: SetStateAction<string[]>) {
    setTree(prev => ({ ...prev, [key]: typeof update === "function" ? update(prev[key]) : update }));
  }

  function handleAccessDenied(error: unknown) {
    const status = (error as { response?: { status?: number } })?.response?.status;
    if (status !== 401 && status !== 403) return false;
    if (!alive.current || dataset !== view.current.dataset) return true;
    requests.current.clear();
    setLoading(false);
    // Preserve the user's submitted filter, never a server-supplied path,
    // selection, count, or cached document after losing access.
    const reset = { ...initialScope, keyword: view.current.keyword };
    view.current = { dataset, ...reset, ...initialPage };
    setScope(reset);
    setPagination(initialPage);
    setTree(initialTree);
    setFailures(new Map([["", { pId: "", level: 0 }]]));
    onAccessDenied?.();
    return true;
  }

  async function getDocumentData(params: Request, target: typeof initialScope = view.current): Promise<void> {
    if (!alive.current || !dataset || view.current.dataset !== dataset) return;
    const { keyword, folder } = target;
    // Core keyword searches already include all matching descendants. An
    // import/rename refresh for a folder must not append them a second time.
    const pId = keyword && (!folder || params.pId === folder.id) ? "" : params.pId;
    const level = pId ? params.level : 0;
    const previous = view.current;
    const switching = keyword !== previous.keyword || folder !== previous.folder;
    const page = params.page ?? previous.current;
    const pageSize = params.pageSize ?? previous.pageSize;
    const changed = switching || page !== previous.current || pageSize !== previous.pageSize;
    const id = Symbol();
    const pending = requests.current;
    if (!pId) {
      pending.clear();
      view.current = { dataset, keyword, folder, current: page, pageSize, total: switching ? params.restoredTotal ?? 0 : previous.total };
      if (switching) setScope({ keyword, folder });
      setPagination({ current: page, pageSize, total: view.current.total });
      setLoading(true);
      setFailures(new Map());
      if (changed) setTree(initialTree);
    } else {
      if (pending.has("")) return;
      setFailures(prev => {
        const next = new Map(prev);
        next.delete(pId);
        return next;
      });
    }
    pending.set(pId, id);
    try {
      const data = pId
        ? { documents: await folderDocuments(dataset, pId, "", () => pending.get(pId) === id), total_size: undefined }
        : (await DocumentServiceApi().documentServiceSearchDocuments({
          dataset,
          searchDocumentsRequest: {
            parent: "", p_id: folder?.id || "", keyword: folder ? "" : keyword, page_size: pageSize,
            page_token: UIUtils.generatePageToken({ page: page - 1, pageSize, total: view.current.total }),
          },
        })).data;
      if (pending.get(pId) !== id) return;
      const documents = (data.documents ?? []).map(doc => ({
        ...doc, level, isLeaf: doc.type !== DocTypeEnum.Folder, loaded: false,
      })) as TreeNode[];
      if (!pId) {
        view.current.total = data.total_size ?? documents.length;
        const last = Math.max(1, Math.ceil(view.current.total / pageSize));
        if (!documents.length && page > last) {
          return getDocumentData({ pId: "", level: 0, page: last });
        }
        setPagination({ current: page, pageSize, total: view.current.total });
      }
      setTree(prev => {
        const rows = pId ? replaceChildren(prev.rows, pId, documents) : documents;
        const ids = collectIds(rows);
        const selected = new Set(prev.selected.filter(key => ids.has(key)));
        // The user may have deselected the folder while it was loading.
        if (pId && selected.has(pId)) {
          for (const doc of documents) if (doc.document_id) selected.add(doc.document_id);
        }
        return { rows, selected: [...selected], expanded: pId ? prev.expanded.filter(key => ids.has(key)) : [] };
      });
    } catch (error) {
      if (pending.get(pId) !== id) return;
      if (handleAccessDenied(error)) return;
      if (!pId) setTree(initialTree);
      setFailures(prev => new Map(prev).set(pId, params));
    } finally {
      if (pending.get(pId) === id) {
        pending.delete(pId);
        if (!pId) setLoading(false);
      }
    }
  }

  useLayoutEffect(() => {
    alive.current = true;
    const pending = requests.current;
    view.current = { dataset, ...initialScope, ...initialPage };
    setTree(initialTree);
    setScope(initialScope);
    setPagination(initialPage);
    setFailures(new Map());
    setLoading(false);
    void getDocumentData({ pId: "", level: 0 });
    return () => {
      alive.current = false;
      pending.clear();
    };
    // Only dataset changes reset navigation. Search and pagination are explicit.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dataset]);

  return {
    tableData: tree.rows,
    selectedRowKeys: tree.selected,
    expandedRowKeys: tree.expanded,
    setSelectedRowKeys: (update: SetStateAction<string[]>) => setKeys("selected", update),
    setExpandedRowKeys: (update: SetStateAction<string[]>) => setKeys("expanded", update),
    pagination, loading, failures, getDocumentData, handleAccessDenied,
    searchFolder: scope.folder,
    searching: !!scope.keyword && !scope.folder,
    refresh: (keyword: string) => getDocumentData({ pId: "", level: 0, page: 1 }, { keyword: keyword.trim(), folder: undefined }),
    openSearchFolder: (record: TreeNode) => {
      const id = record.document_id;
      if (!id || record.type !== DocTypeEnum.Folder || !scope.keyword || scope.folder) return;
      return getDocumentData({ pId: "", level: 0, page: 1 }, {
        keyword: scope.keyword, folder: { id, path: record.rel_path || record.display_name || id, results: pagination },
      });
    },
    returnToSearch: () => {
      if (!scope.folder) return;
      const { current, pageSize, total } = scope.folder.results;
      return getDocumentData({ pId: "", level: 0, page: current, pageSize, restoredTotal: total }, { keyword: scope.keyword, folder: undefined });
    },
  };
}
