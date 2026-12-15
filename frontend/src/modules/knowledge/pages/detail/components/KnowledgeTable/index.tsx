import {
  type MouseEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
  useImperativeHandle,
  forwardRef,
} from "react";
import {
  Dataset,
  Doc,
  DocDataSourceTypeEnum,
  DocDocumentStageEnum,
  DocTypeEnum,
} from "@/api/generated/knowledge-client";
import {
  DocumentServiceApi,
  TaskServiceApi,
  normalizeProxyableUrl,
} from "@/modules/knowledge/utils/request";
import { localizeErrorCode } from "@/components/request";
import { DocumentState, DocumentName, needsFailureReason } from "./DocumentCells";
import "./DocumentCells.css";
import {
  Alert,
  Button,
  Checkbox,
  message,
  Dropdown,
  Table,
  TablePaginationConfig,
  Tag,
} from "antd";
import type { MenuProps } from "antd";
import type { CheckboxChangeEvent } from "antd/es/checkbox";
import { getLocalizedTablePagination } from "@/components/ui/pagination";
import {
  FOLDER_NAME_REG,
} from "@/modules/knowledge/constants/common";
import {
  DownOutlined,
  EditFilled,
} from "@ant-design/icons";
import { useNavigate } from "react-router-dom";
import { useDocumentList } from "./useDocumentList";
import { useDocumentActions } from "./useDocumentActions";
import { folderDocuments } from "./folderDocuments";
import { useTranslation } from "react-i18next";
import { useRAGComponent } from "@/modules/modelProvider/contexts/RAGComponentContext";
import { ColumnType } from "antd/es/table";
import { AgentAppsAuth } from "@/components/auth";
import FileUtils from "@/modules/knowledge/utils/file";
import { isDocumentDetailUnsupported } from "@/modules/knowledge/utils/document";
import RenameModel, {
  RenameFormItem,
  RenameModalRef,
} from "@/modules/knowledge/components/RenameModel";
import RestartKnowledgeModal, {
  type IRestartKnowledgeProps,
} from "../RestartKnowledgeModal";
import TreeUtils from "@/modules/knowledge/utils/tree";
import { useDatasetPermissionStore } from "@/modules/knowledge/store/dataset_permission";

import CopyMoveModal from "../CopyMoveModal";
import EditTags from "./editTags";
import BatchEditTags from "../batchEditTags";
import BatchMoveModal from "../batchMoveModal";
import ReferenceImportPreview from "./ReferenceImportPreview";

export interface TreeNode extends Doc {
  retained_only?: boolean;
  key: string;
  title: string;
  children?: TreeNode[];
  isLeaf?: boolean;
  level: number;
  loaded?: boolean;
  document_id?: string;
  document_stage: DocDocumentStageEnum;
  processing_error?: { stage: string; message: string };
}

export interface IKnowledgeListRef {
  getTableData: (params?: {
    pId: string;
    level: number;
    parentNode?: TreeNode;
  }) => void;
  updateDocument: (params?: {
    documentId: string;
    level?: number;
    parentNode?: TreeNode;
  }) => void;
  treeData: TreeNode[];
  deleteKnowledge: () => void;
  downloadCheckedKnowledge: () => void;
  restartCheckedKnowledge: () => void;
  openBatchEditTags: () => void;
  openBatchMove: () => void;
  importSelectedPaperReferences: () => void;
  refresh: (keyword: string) => void;
  clearSelection: () => void;
}

export interface BatchMoveDocument {
  documentId: string;
  parentId: string;
  dataSourceType: string;
}

interface Props {
  onSelectedCount?: (count: number) => void;
  detail: Dataset & {
    processing_level?: "stored" | "parsed" | "chunked" | "indexed";
  };
  documentParsingEnabled: boolean | null;
  onImportKnowledge: (data: { p_id?: string; targetPath?: string }) => void;
  getImportingTotal: () => void;
  getDetail: () => void;
}

const DocumentTable = forwardRef<IKnowledgeListRef, Props>((props, ref) => {
  const {
    detail,
    documentParsingEnabled,
    onImportKnowledge,
    getDetail,
    getImportingTotal,
  } = props;
  const { t, i18n } = useTranslation();
  const zh = i18n?.language?.startsWith("zh") ?? true;
  const { availability: ragAvailability } = useRAGComponent();
  const navigate = useNavigate();
  const {
    tableData, selectedRowKeys, setSelectedRowKeys, expandedRowKeys, setExpandedRowKeys,
    pagination, loading, failures, getDocumentData, refresh, handleAccessDenied,
    searching, searchFolder, openSearchFolder, returnToSearch,
  } = useDocumentList(detail.dataset_id, getDetail);
  const actions = useDocumentActions(detail.dataset_id || "", zh, handleAccessDenied);
  const latestSelection = useRef(selectedRowKeys);
  latestSelection.current = selectedRowKeys;
  const selectionCurrent = () => actions.writable() && latestSelection.current === selectedRowKeys;
  const [currentNode, setCurrentNode] = useState<TreeNode | null>(null);
  const knowledgeRenameRef = useRef<RenameModalRef>(null);
  const restartKnowledgeRef = useRef<IRestartKnowledgeProps>(null);
  const [showCopyModal, setShowCopyModal] = useState(false);
  const [currentDocInfo, setCurrentDocInfo] = useState({});
  const [action, setAction] = useState<"copy" | "move">("move");
  const [showTagEditModal, setShowTagEditModal] = useState(false);
  const [tagEditRecord, setTagEditRecord] = useState<TreeNode | null>(null);
  const [failureDetails, setFailureDetails] = useState<{ rows: TreeNode[]; reasons: Record<string, string> }>();

  const [batchTagEditState, setBatchTagEditState] = useState({
    showModal: false,
    documentIds: [] as string[],
    folderIds: [] as string[],
    selectedFileCount: 0,
  });
  const [batchMoveState, setBatchMoveState] = useState({
    showModal: false,
    documents: [] as BatchMoveDocument[],
    selectedFileCount: 0,
  });

  const hasWritePermission = useDatasetPermissionStore((state) =>
    state.hasWritePermission(),
  );
  const hasOnlyReadPermission = useDatasetPermissionStore((state) =>
    state.hasOnlyReadPermission(),
  );
  const hasUploadPermission = useDatasetPermissionStore((state) =>
    state.hasUploadPermission(),
  );
  const isDocumentParsingUnavailable = documentParsingEnabled !== true;

  const rowsById = useMemo(() => {
    const result = new Map<string, TreeNode>();
    function visit(rows: TreeNode[]) {
      for (const row of rows) {
        if (row.document_id) result.set(row.document_id, row);
        if (row.children) visit(row.children);
      }
    }
    visit(tableData);
    return result;
  }, [tableData]);

  // Polling replaces the rows array even when only processing state changed.
  // Retain read previews for the same files, but leave destructive operations
  // on the stricter selectionCurrent guard above.
  const selectionKey = useMemo(() => JSON.stringify(selectedRowKeys.map(id => {
    const row = rowsById.get(id);
    return row ? [row.document_id, row.rel_path, row.display_name, row.type] : null;
  })), [selectedRowKeys, rowsById]);
  const previewKey = useRef(selectionKey);
  previewKey.current = selectionKey;
  const previewCurrent = () => actions.writable() && previewKey.current === selectionKey;
  // Thousands of PDF status widgets would otherwise request their individual
  // structures as soon as a large folder opens, including every offscreen row.
  const virtual = rowsById.size > 50;
  const [scrollHeight, setScrollHeight] = useState(() => Math.max(240, window.innerHeight - 300));
  useEffect(() => {
    if (!virtual) return;
    const resize = () => setScrollHeight(Math.max(240, window.innerHeight - 300));
    resize();
    window.addEventListener("resize", resize);
    return () => window.removeEventListener("resize", resize);
  }, [virtual]);

  useEffect(() => {
    const datasetId = detail.dataset_id;
    setFailureDetails(undefined);
    if (!datasetId || !Array.from(rowsById.values()).some(needsFailureReason)) return;

    let cancelled = false;
    TaskServiceApi()
      .listTasks(
        datasetId,
        { taskStatus: "failed", pageSize: 1000 },
        { silentError: true } as never,
      )
      .then(({ data }) => {
        if (cancelled) return;
        const reasons: Record<string, string> = {};
        for (const task of data.tasks || []) {
          const reason = String(task.err_msg || task.convert_error || "").trim();
          if (!reason) continue;
          const documentIds = new Set<string>();
          if (task.document_id) documentIds.add(task.document_id);
          for (const document of task.document_info || []) {
            if (document.document_id) documentIds.add(document.document_id);
          }
          for (const documentId of documentIds) {
            // Tasks are returned newest first, so preserve the latest failure.
            const row = rowsById.get(documentId);
            if (row && needsFailureReason(row) && !reasons[documentId]) reasons[documentId] = reason;
          }
        }
        setFailureDetails({ rows: tableData, reasons });
      })
      .catch(() => {});

    return () => {
      cancelled = true;
    };
  }, [detail.dataset_id, rowsById, tableData]);

  const notifyDocumentParsingPaused = () => {
    message.warning(documentParsingEnabled === false
      ? "文档解析已暂停，请在设置中重新启用"
      : "正在读取文档解析状态，请稍后再试");
  };

  const getAllChildrenKeys = (node: TreeNode): string[] => {
    const keys: string[] = [];
    if (node.children) {
      node.children.forEach((child) => {
        if (child.document_id) {
          keys.push(child.document_id);
          keys.push(...getAllChildrenKeys(child));
        }
      });
    }
    return keys;
  };

  
  const selectedIds = new Set(selectedRowKeys);

  // A matching folder is a way to navigate. Its unlisted descendants
  // are not part of the current page of search hits.
  const selectableKeys = [...rowsById.keys()].filter(id => !searching || rowsById.get(id)?.isLeaf);
  const selectedRecords = () => {
    const records = selectedRowKeys.map(id => rowsById.get(id));
    return records.every((record): record is TreeNode => !!record) ? records : [];
  };
  const selectedVisibleCount = selectableKeys.filter(id => selectedIds.has(id)).length;

  const { onSelectedCount } = props;
  useEffect(() => { onSelectedCount?.(selectedVisibleCount); }, [onSelectedCount, selectedVisibleCount]);

  const handleSelectAll = (checked: boolean) => {
    if (checked) {
      setSelectedRowKeys(selectableKeys);
    } else {
      setSelectedRowKeys([]);
    }
  };

  const handleSelect = (record: TreeNode, selected: boolean) => {
    if (!record.document_id) return;

    let keys = [...selectedRowKeys];
    const selfAndChildren = [record.document_id, ...getAllChildrenKeys(record)];

    if (selected) {
      keys = [...new Set([...keys, ...selfAndChildren])];
    } else {
      const removed = new Set(selfAndChildren);
      keys = keys.filter((k) => !removed.has(k));
      const ancestorIds = TreeUtils.findAncestorFolderIds(tableData, record.document_id!);
      keys = keys.filter((k) => !ancestorIds.includes(k));
    }
    setSelectedRowKeys(keys);
  };

  const handleExpand = (expanded: boolean, record: TreeNode) => {
    if (!record.document_id) {
      return;
    }

    let newExpandedRowKeys = [...expandedRowKeys];

    if (expanded) {
      newExpandedRowKeys.push(record.document_id);
      getDocumentData({
        pId: record.document_id,
        level: record.level + 1,
        parentNode: record,
      });
    } else {
      newExpandedRowKeys = newExpandedRowKeys.filter(
        (key) => key !== record.document_id,
      );
    }

    setExpandedRowKeys(newExpandedRowKeys);
  };

  const handleDelete = (records: TreeNode[]) => {
    if (records.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    actions.confirmDelete(records, () => {
      message.success(t("knowledge.deleteDocSuccess"));
      setSelectedRowKeys([]);
      setExpandedRowKeys([]);
      void getDocumentData({ pId: "", level: 0, page: 1 });
      getDetail();
    });
  };

  const onRename = (data: RenameFormItem): Promise<void> => {
    if (!currentNode || !actions.writable()) {
      return Promise.resolve();
    }
    DocumentServiceApi()
      .documentServiceUpdateDocument({
        dataset: detail.dataset_id!,
        document: currentNode.document_id!,
        doc: {
          display_name:
            data.name +
            (currentNode.data_source_type === DocDataSourceTypeEnum.LocalFile
              ? FileUtils.getSuffix(currentNode.display_name || "", true)
              : ""),
          tags: data.tags,
        },
      })
      .then(() => {
        if (!currentNode.isLeaf && currentNode.document_id) {
          setExpandedRowKeys((prev) =>
            prev.filter((key) => key !== currentNode.document_id),
          );
        }
        if (currentNode.isLeaf) {
          if (currentNode.p_id) {
            setExpandedRowKeys((prev) =>
              prev.filter((key) => key !== currentNode.p_id),
            );
          }
          getDocumentData({
            pId: "",
            level: 0,
          });
          return;
        }
        getDocumentData({
          pId: currentNode.p_id || "",
          level: currentNode.level,
        });
      })
      .finally(() => {
        setCurrentNode(null);
      });
    return Promise.resolve();
  };

  const handleOpenTagEdit = (record: TreeNode) => {
    setTagEditRecord(record);
    setShowTagEditModal(true);
  };

  const handleCloseTagEdit = () => {
    setShowTagEditModal(false);
    setTagEditRecord(null);
  };

  const handleTagEditSuccess = () => {
    if (tagEditRecord) {
      if (
        tagEditRecord.type === DocTypeEnum.Folder &&
        tagEditRecord.document_id &&
        expandedRowKeys.includes(tagEditRecord.document_id)
      ) {
        setExpandedRowKeys((prev) =>
          prev.filter((k) => k !== tagEditRecord.document_id),
        );
      }

      if (tagEditRecord.p_id) {
        const parentNode = TreeUtils.findNode(
          tableData,
          (node: TreeNode) => node.document_id === tagEditRecord.p_id,
        );
        getDocumentData({
          pId: tagEditRecord.p_id,
          level: tagEditRecord.level,
          parentNode: parentNode || undefined,
        });
        return;
      }
      getDocumentData({
        pId: "",
        level: 0,
      });
    }
  };

  const resolveBatchSelectionMeta = async (ids: string[]) => {
    const datasetId = detail.dataset_id || "";
    const folderIds = new Set<string>();
    const directDocumentIds = new Set<string>();
    const leafMap = new Map<string, BatchMoveDocument>();

    const appendLeafDoc = (
      doc: { document_id?: string; p_id?: string; data_source_type?: string },
      isDirectSelection = false,
    ) => {
      const documentId = doc.document_id || "";
      if (!documentId) {
        return;
      }
      if (isDirectSelection) {
        directDocumentIds.add(documentId);
      }
      leafMap.set(documentId, {
        documentId,
        parentId: doc.p_id || "",
        dataSourceType: (doc.data_source_type as string) || "",
      });
    };

    for (const id of ids) {
      const node = rowsById.get(id);
      if (!node) throw new Error("Selection changed");
      if (node.type === DocTypeEnum.Folder) folderIds.add(id);
      else appendLeafDoc(node, true);
    }

    const visitedFolder = new Set<string>();
    const folderQueue = Array.from(folderIds);
    for (let i = 0; i < folderQueue.length; i += 1) {
      const folderId = folderQueue[i];
      if (visitedFolder.has(folderId)) {
        continue;
      }
      visitedFolder.add(folderId);
      const documents = await folderDocuments(datasetId, folderId, "", selectionCurrent);
      for (const doc of documents) {
        if (doc.type === DocTypeEnum.Folder) {
          if (doc.document_id && !visitedFolder.has(doc.document_id)) folderQueue.push(doc.document_id);
        } else {
          appendLeafDoc(doc);
        }
      }
    }

    return { folderIds, directDocumentIds, leafMap };
  };

  const resolveBatchEditTagsMeta = async (ids: string[]) => {
    const { folderIds, directDocumentIds, leafMap } =
      await resolveBatchSelectionMeta(ids);

    return {
      selectedFileCount: leafMap.size,
      folderIds: Array.from(folderIds),
      documentIds: Array.from(directDocumentIds),
    };
  };

  const doOpenBatchEditTags = async () => {
    if (!selectionCurrent()) return;
    if (selectedRowKeys.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    const key = "batchEditTagsResolving";
    message.open({
      key,
      type: "loading",
      content: t("knowledge.countingSelectedFiles"),
      duration: 0,
    });
    try {
      const { selectedFileCount, folderIds, documentIds } =
        await resolveBatchEditTagsMeta(selectedRowKeys);
      if (!selectionCurrent()) return;
      if (selectedFileCount === 0) {
        message.warning(t("knowledge.noOperableFiles"));
        return;
      }
      setBatchTagEditState({
        showModal: true,
        documentIds,
        folderIds,
        selectedFileCount,
      });
    } catch (error) {
      if (actions.current() && handleAccessDenied(error)) return;
      if (selectionCurrent()) message.error(zh ? "未能完整读取所选文件夹，请刷新后重试。" : "Couldn't load all selected files. Refresh and try again.");
    } finally {
      message.destroy(key);
    }
  };

  const resolveBatchMoveMeta = async (ids: string[]) => {
    const { leafMap } = await resolveBatchSelectionMeta(ids);

    return {
      selectedFileCount: leafMap.size,
      documents: Array.from(leafMap.values()),
    };
  };

  const doOpenBatchMove = async () => {
    if (!selectionCurrent()) {
      message.warning(t("knowledge.noWritePermission"));
      return;
    }
    if (selectedRowKeys.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    const key = "batchMoveResolving";
    message.open({
      key,
      type: "loading",
      content: t("knowledge.countingSelectedFiles"),
      duration: 0,
    });
    try {
      const { selectedFileCount, documents } =
        await resolveBatchMoveMeta(selectedRowKeys);
      if (!selectionCurrent()) return;
      if (selectedFileCount === 0) {
        message.warning(t("knowledge.noMovableFiles"));
        return;
      }
      setBatchMoveState({
        showModal: true,
        documents,
        selectedFileCount,
      });
    } catch (error) {
      if (actions.current() && handleAccessDenied(error)) return;
      if (selectionCurrent()) message.error(zh ? "未能完整读取所选文件夹，请刷新后重试。" : "Couldn't load all selected files. Refresh and try again.");
    } finally {
      message.destroy(key);
    }
  };

  const onDownload = async (record: TreeNode) => {
    if (!actions.current()) return;
    const downloadFileUrl = (record as any).download_file_url || record.uri || "";

    if (!downloadFileUrl) {
      message.error(t("knowledge.fileUrlMissing"));
      return;
    }

    const fileUrl = `${window.location.origin}/api/core${downloadFileUrl}`;

    const resolvedFileUrl = normalizeProxyableUrl(fileUrl);

    const loadingKey = "download-" + record.document_id;
    message.loading({ content: t("knowledge.downloading"), key: loadingKey });

    try {
      const authHeaders = AgentAppsAuth.getAuthHeaders();
      const headers = new Headers();

      Object.entries(authHeaders).forEach(([key, value]) => {
        if (value) {
          headers.set(key, value);
        }
      });

      const response = await fetch(resolvedFileUrl, {
        headers: headers.keys().next().done ? undefined : headers,
      });

      if (!response.ok) {
        if (actions.current()) handleAccessDenied({ response });
        throw new Error(localizeErrorCode("2000509"));
      }

      const blob = await response.blob();
      if (!actions.current()) { message.destroy(loadingKey); return; }
      const blobUrl = URL.createObjectURL(blob);

      const link = document.createElement("a");
      link.href = blobUrl;
      link.download = record.display_name || "download";
      document.body.appendChild(link);
      link.click();
      document.body.removeChild(link);

      setTimeout(() => URL.revokeObjectURL(blobUrl), 100);

      message.success({ content: t("knowledge.downloadSuccess"), key: loadingKey });
    } catch (error) {
      console.error("下载失败:", error);
      message.error({
        content: localizeErrorCode("2000509"),
        key: loadingKey,
      });
    }
  };

  const columns = [
    {
      title: (
        <div className="flex items-center">

          <Checkbox
            aria-label={zh ? "选择本页文档" : "Select this page"}
            disabled={!selectableKeys.length}
            checked={
              selectableKeys.length > 0 && selectedVisibleCount === selectableKeys.length
            }
            indeterminate={
              selectedVisibleCount > 0 && selectedVisibleCount < selectableKeys.length
            }
            onChange={(e: CheckboxChangeEvent) => handleSelectAll(e.target.checked)}
          />
          <span style={{ marginLeft: "12px" }}>{t('paperTasks.name')}</span>
        </div>
      ),
      dataIndex: "display_name",
      render: (_: string, record: TreeNode) => {
        const isFolder = record.type === DocTypeEnum.Folder;
        const isExpanded = expandedRowKeys.includes(record.document_id || "");
        return <DocumentName record={record} expanded={isExpanded}
          searching={searching} selected={selectedIds.has(record.document_id || "")}
          partial={isFolder && !selectedIds.has(record.document_id || "") && getAllChildrenKeys(record).some(id => selectedIds.has(id))}
          onSelect={checked => handleSelect(record, checked)}
          onOpen={() => {
            if (isFolder && searching) return void openSearchFolder(record);
            if (isFolder) return handleExpand(!isExpanded, record);
            if (isDocumentDetailUnsupported(record.display_name)) {
              message.info(t("knowledge.documentDetailUnsupported"));
              return;
            }
            navigate({ pathname: `/lib/knowledge/knowledge/${detail.dataset_id}/${record.document_id}` });
          }}
        />;
      },
    },
    {
      title: t("knowledge.tags"),
      dataIndex: "tags",
      width: 110,
      render: (tags: string[], record: TreeNode) => {
        if (record.type === DocTypeEnum.Folder) {
          return <span>-</span>;
        }
        if (!tags || tags.length === 0) {
          return (
            <div style={{ display: "flex", alignItems: "center", gap: "4px" }}>
              <span>-</span>
              {hasWritePermission && (
                <Button
                  type="text"
                  size="small"
                  aria-label={t('paperTasks.editTags')}
                  title={t('paperTasks.editTags')}
                  icon={<EditFilled style={{ color: "#1890ff" }} />}
                  onClick={(e: MouseEvent<HTMLElement>) => {
                    e.stopPropagation();
                    handleOpenTagEdit(record);
                  }}
                  style={{ padding: 0, minWidth: "auto", height: "auto" }}
                />
              )}
            </div>
          );
        }
        return (
          <div style={{ display: "flex", alignItems: "center", gap: "4px" }}>
            <div
              style={{
                display: "flex",
                gap: "4px",
                overflowX: "auto",
                overflowY: "hidden",
                maxWidth: "100%",
                paddingBottom: "2px",
                WebkitOverflowScrolling: "touch",
                flex: 1,
              }}
              className="tags-scroll-container"
            >
              {tags.map((tag) => (
                <Tag
                  key={tag}
                  style={{ flexShrink: 0, margin: 0, whiteSpace: "nowrap" }}
                >
                  {tag}
                </Tag>
              ))}
            </div>
            {hasWritePermission && (
              <Button
                type="text"
                size="small"
                aria-label={t('paperTasks.editTags')}
                  title={t('paperTasks.editTags')}
                  icon={<EditFilled style={{ color: "#1890ff" }} />}
                onClick={(e: MouseEvent<HTMLElement>) => {
                  e.stopPropagation();
                  handleOpenTagEdit(record);
                }}
                style={{
                  padding: 0,
                  minWidth: "auto",
                  height: "auto",
                  flexShrink: 0,
                }}
              />
            )}
          </div>
        );
      },
    },
    {
      title: zh ? "处理状态" : "Processing",
      dataIndex: "document_stage",
      width: 186,
      render: (_: string, record: TreeNode) => (
        <DocumentState record={record} dataset={detail.dataset_id}
          storageOnly={detail.processing_level === "stored" || (!detail.processing_level && ragAvailability !== "ready")}
          failureReason={record.document_id && failureDetails?.rows === tableData ? failureDetails.reasons[record.document_id] : undefined}
          disabledReason={!hasWritePermission ? "当前文档为只读"
            : documentParsingEnabled === false ? "文档解析服务当前不可用" : undefined}
        />
      ),
    },
    {
      title: t("common.actions"),
      key: "action",
      width: 132,
      fixed: "right",
      render: (record: TreeNode) => {
        const canDownload =
          hasWritePermission || hasOnlyReadPermission || hasUploadPermission;
        if (!canDownload) return null;

        const downloadBtn = (
          <Button type="link" size="small" onClick={() => onDownload(record)}>
            {t("knowledge.download")}
          </Button>
        );
        const importBtn = (
          <Button
            type="link"
            size="small"
            onClick={() => {
              const parents = TreeUtils.findParents(
                tableData,
                record.document_id || "",
              );
              onImportKnowledge({
                targetPath: parents.map((item) => item.display_name).join("/"),
                p_id: record.document_id,
              });
            }}
          >
            {t("knowledge.importFile")}
          </Button>
        );

        if (!hasWritePermission) {
          if (record.isLeaf) return downloadBtn;
          return hasUploadPermission ? importBtn : null;
        }

        const isParsePending =
          record.document_stage === DocDocumentStageEnum.DocumentParsing;
        const isUnParse = record.retained_only === true;

        const defaultItems: MenuProps["items"] = [
          {
            key: "rename",
            label: t(record.isLeaf ? 'paperTasks.editFile' : 'paperTasks.editFolder'),
          },
          {
            key: "move",
            label: t("knowledge.moveTo"),
            disabled: !detail?.acl?.includes("DATASET_WRITE"),
          },
        ];

        const isLeftItems: MenuProps["items"] = hasWritePermission ? [...defaultItems] : [];
        if (hasWritePermission && !isParsePending) {
          if (isUnParse) {
            isLeftItems.push({
              key: "parse",
              label: t("knowledge.ingestRetained"),
              disabled: isDocumentParsingUnavailable,
            });
          } else {
            isLeftItems.push({
              key: "reparse",
              label: t("knowledge.reparse"),
              disabled: isDocumentParsingUnavailable,
            });
          }
        }
        if (hasWritePermission) isLeftItems.push({ key: "delete", label: t("common.delete"), danger: true });
        const notLeafItems: MenuProps["items"] = [
          {
            key: "rename",
            label: t(record.isLeaf ? 'paperTasks.editFile' : 'paperTasks.editFolder'),
          },
          { key: "delete", label: t("common.delete"), danger: true },
        ];
        return (
          <div className="document-cell-actions">
            {record.isLeaf ? downloadBtn : importBtn}
            <Dropdown
              menu={{
                items: record.isLeaf ? isLeftItems : notLeafItems,
                onClick: (e: Parameters<NonNullable<MenuProps["onClick"]>>[0]) => {
                  e.domEvent.preventDefault();
                  handleMenuClick(e, record);
                },
              }}
            >
              <Button
                type="link"
                size="small"
                icon={<DownOutlined />}
                iconPosition="end"
              >
                {t("knowledge.more")}
              </Button>
            </Dropdown>
          </div>
        );
      },
    },
  ];

  const tableDataRefresh = () => {
    setTimeout(() => void getDocumentData({ pId: "", level: 0 }), 300);
  };

  const resetSelectionState = () => {
    setSelectedRowKeys([]);
  };

  const handleMenuClick = (e: { key: string }, record: TreeNode) => {
    if (!e.key || !actions.writable()) {
      return;
    }
    if ((e.key === "parse" || e.key === "reparse") && isDocumentParsingUnavailable) {
      notifyDocumentParsingPaused();
      return;
    }
    if (e.key === "delete") {
      handleDelete([record]);
      return;
    }
    setCurrentNode(record);
    switch (e.key) {
      case "rename": {
        const suffix =
          record.data_source_type === DocDataSourceTypeEnum.LocalFile
            ? FileUtils.getSuffix(record.display_name || "", true)
            : "";
        const reg = new RegExp(suffix.replace(/\./g, "\\.") + "$", "i");
        const nameMaxLen = !record.isLeaf
          ? 30
          : Math.max(300 - suffix.length, 1);
        knowledgeRenameRef.current?.onOpen({
          title: t(record.isLeaf ? 'paperTasks.editFile' : 'paperTasks.editFolder'),
          form: {
            name: !record.isLeaf
              ? t("knowledge.editFolderName")
              : t("knowledge.editKnowledgeName"),
            namePlaceholder: !record.isLeaf
              ? t("knowledge.folderNameRule")
              : t("knowledge.inputKnowledgeName"),
            nameLen: nameMaxLen,
            nameRules: [
              {
                required: true,
                validator: (_: unknown, value: string): Promise<void> => {
                  if (!value) {
                    return Promise.reject(
                      !record.isLeaf
                        ? t("knowledge.inputFolderName")
                        : t("knowledge.inputKnowledgeName"),
                    );
                  }
                  if (!record.isLeaf) {
                    if (!FOLDER_NAME_REG.test(value) || value.length > 30) {
                      return Promise.reject(
                        t("knowledge.folderNameRule"),
                      );
                    }
                  } else {
                    if (value.length + suffix.length > 300) {
                      return Promise.reject(t("knowledge.maxLength300"));
                    }
                  }
                  return Promise.resolve();
                },
              },
            ],
            nameAdd: suffix || undefined,
          },
          data: {
            name: record.display_name?.replace(reg, "") || "",
            tags: record.tags,
          },
        });
        break;
      }
      case "download": {
        onDownload(record);
        break;
      }
      case "parse":
        restartKnowledgeRef.current?.onOpen({
          title: t("knowledge.ingestRetained"),
          dataset: record?.dataset_id || "",
          ids: [record?.document_id || ""],
          names: [record?.display_name || ""],
          processingLevel: detail.processing_level,
          ingest: true,
        });
        break;
      case "reparse":
        restartKnowledgeRef.current?.onOpen({
          title: t("knowledge.reparse"),
          dataset: record?.dataset_id || "",
          ids: [record?.document_id || ""],
          names: [record?.display_name || ""],
          processingLevel: detail.processing_level,
        });
        break;
      case "import": {
        const parents = TreeUtils.findParents(
          tableData,
          record.document_id || "",
        );
        onImportKnowledge({
          targetPath: parents.map((item) => item.display_name).join("/"),
          p_id: record.document_id,
        });
        break;
      }
      case "move": {
        setAction("move");
        setShowCopyModal(true);
        setCurrentDocInfo(record);
        break;
      }
      default:
        break;
    }
  };

  const downloadCheckedKnowledge = () => {
    if (selectedRowKeys.length === 0) {
      return;
    }
    const records = selectedRecords();
    if (records.length === 0) {
      return;
    }
    records.forEach((record) => onDownload(record));
  };

  const restartCheckedKnowledge = () => {
    if (!selectionCurrent()) return;
    if (isDocumentParsingUnavailable) {
      notifyDocumentParsingPaused();
      return;
    }
    if (selectedRowKeys.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    const records = selectedRecords();
    if (records.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    const ingest = records.every((record) => record.retained_only === true);
    restartKnowledgeRef.current?.onOpen({
      title: t(ingest ? "knowledge.ingestRetained" : "knowledge.reparse"),
      dataset: detail.dataset_id!,
      ids: records.map((record) => record.document_id || ""),
      names: records.map((record) => record.display_name || ""),
      processingLevel: detail.processing_level,
      ingest,
    });
  };

  const [referenceSource, setReferenceSource] = useState<{ selection: string; documents: string[]; dataset: string }>();
  useEffect(() => {
    if (referenceSource && (referenceSource.selection !== selectionKey ||
        referenceSource.dataset !== detail.dataset_id || !hasWritePermission)) setReferenceSource(undefined);
  }, [referenceSource, selectionKey, detail.dataset_id, hasWritePermission]);
  const importSelectedPaperReferences = () => {
    if (!selectionCurrent() || !detail.dataset_id) return;
    const documents = selectedRowKeys.filter(id => rowsById.get(id)?.isLeaf);
    if (!documents.length) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    setReferenceSource({ selection: selectionKey, documents, dataset: detail.dataset_id });
  };

  const updateDocument = (params?: {
    documentId: string;
    level?: number;
    parentNode?: TreeNode;
  }) => {
    if (!params?.documentId) {
      return;
    }
    getDocumentData({
      pId: params.documentId,
      level: params.level || 0,
      parentNode: params.parentNode,
    });
  };

  const onTableChange = (newPagination: TablePaginationConfig) => {
    getDocumentData({
      pId: "",
      level: 0,
      page: newPagination.current,
      pageSize: newPagination.pageSize,
    });
  };

  useImperativeHandle(ref, () => ({
    getTableData: (params) => {
      getDocumentData({
        pId: params?.pId || "",
        level: params?.level || 0,
        parentNode: params?.parentNode,
      });
    },
    treeData: tableData,
    clearSelection: () => setSelectedRowKeys([]),
    deleteKnowledge: () => {
      if (selectedRowKeys.length === 0) {
        message.warning(t("knowledge.selectAtLeastOneFile"));
        return;
      }
      handleDelete(selectedRecords());
    },
    downloadCheckedKnowledge,
    updateDocument,
    restartCheckedKnowledge: restartCheckedKnowledge,
    openBatchEditTags: () => {
      void doOpenBatchEditTags();
    },
    openBatchMove: () => {
      void doOpenBatchMove();
    },
    importSelectedPaperReferences: () => {
      void importSelectedPaperReferences();
    },
    refresh,
  }));

  return (
    <div style={{ width: "100%", minWidth: 0 }}>
      {searchFolder && <div className="document-table-scope">
        <Button size="small" onClick={() => void returnToSearch()}>{zh ? "返回搜索结果" : "Back to results"}</Button>
        <strong>{searchFolder.path}</strong>
        <span>{zh ? "文件夹内全部内容" : "All folder contents"}</span>
      </div>}
      {searching && <div className="document-table-scope">
        {zh ? "搜索范围包含子文件夹。全选仅勾选本页文件，点击文件夹可查看全部内容。" :
          "Includes subfolders. Select all applies to files on this page. Open a folder to browse all its contents."}
      </div>}
      {Array.from(failures, ([id, request]) => (
        <Alert key={id} type="error" showIcon
          message={id
            ? (zh ? "无法加载文件夹" : "Could not load folder") + " " + (request.parentNode?.display_name || id)
            : (zh ? "无法加载文档列表" : "Could not load documents")}
          action={<Button size="small" onClick={() => void getDocumentData(request)}>{zh ? "重试" : "Retry"}</Button>}
        />
      ))}
      <Table<TreeNode>
        loading={loading}
        locale={loading || failures.has("") ? { emptyText: <span /> } : undefined}
        columns={columns as ColumnType<TreeNode>[]}
        dataSource={tableData}
        pagination={getLocalizedTablePagination({
          ...pagination,
          showSizeChanger: true,
          showTotal: (total: number) => t("knowledge.totalCount", { total }),
        }, t)}
        onChange={onTableChange}
        rowKey="document_id"
        virtual={virtual}
        scroll={{ x: 760, y: virtual ? scrollHeight : "calc(100vh - 300px)" }}
        expandable={{
          indentSize: 0,
          expandedRowKeys,
          onExpand: (expanded: boolean, record: TreeNode) => handleExpand(expanded, record),
          expandIcon: () => null,
        }}
      />
      {referenceSource && referenceSource.selection === selectionKey &&
        referenceSource.dataset === detail.dataset_id && previewCurrent() && (
        <ReferenceImportPreview dataset={referenceSource.dataset} name={detail.display_name || ""}
          documents={referenceSource.documents} current={previewCurrent} zh={zh}
          close={() => setReferenceSource(undefined)} />
      )}
      <RenameModel ref={knowledgeRenameRef} onSubmit={onRename} />
      <RestartKnowledgeModal
        ref={restartKnowledgeRef}
        onFinish={() => {
          setCurrentNode(null);
          getImportingTotal();
          tableDataRefresh();
        }}
        parsers={detail.parsers}
      />
      {showCopyModal && (
        <CopyMoveModal
          cancelFn={() => setShowCopyModal(false)}
          currentData={currentDocInfo as TreeNode}
          action={action}
          onSuccess={() => {
            resetSelectionState();
            setTimeout(() => {
              getImportingTotal();
              tableDataRefresh();
            }, 3000);
          }}
        />
      )}
      {}
      <EditTags
        open={showTagEditModal}
        record={tagEditRecord}
        datasetId={detail.dataset_id || ""}
        onCancel={handleCloseTagEdit}
        onSuccess={handleTagEditSuccess}
      />
      {}
      <BatchEditTags
        open={batchTagEditState.showModal}
        selectedFileCount={batchTagEditState.selectedFileCount}
        documentIds={batchTagEditState.documentIds}
        folderIds={batchTagEditState.folderIds}
        datasetId={detail.dataset_id || ""}
        onCancel={() => {
          setBatchTagEditState({
            showModal: false,
            documentIds: [],
            folderIds: [],
            selectedFileCount: 0,
          });
        }}
        onSuccess={() => {
          resetSelectionState();
          tableDataRefresh();
        }}
      />
      <BatchMoveModal
        open={batchMoveState.showModal}
        datasetId={detail.dataset_id || ""}
        selectedFileCount={batchMoveState.selectedFileCount}
        documents={batchMoveState.documents}
        onCancel={() => {
          setBatchMoveState({
            showModal: false,
            documents: [],
            selectedFileCount: 0,
          });
        }}
        onSuccess={() => {
          resetSelectionState();
          getImportingTotal();
          tableDataRefresh();
        }}
      />
    </div>
  );
});

DocumentTable.displayName = "DocumentTable";

// Local dialogs and action refs belong to one dataset and permission scope.
const KnowledgeTable = forwardRef<IKnowledgeListRef, Props>((props, ref) => (
  <DocumentTable key={JSON.stringify([props.detail.dataset_id, [...(props.detail.acl || [])].sort()])} {...props} ref={ref} />
));
KnowledgeTable.displayName = "KnowledgeTable";

export default KnowledgeTable;
