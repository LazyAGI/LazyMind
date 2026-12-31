import OverflowTooltip from "@/modules/knowledge/components/OverflowTooltip";
import {
  useEffect,
  useRef,
  useState,
  useImperativeHandle,
  forwardRef,
} from "react";
import {
  Dataset,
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
import DocumentPdfParseStatus from "@/modules/knowledge/paper/DocumentPdfParseStatus";
import {
  Button,
  message,
  Modal,
  Dropdown,
  Tooltip,
  Table,
  TablePaginationConfig,
  Tag,
} from "antd";
import type { MenuProps } from "antd";
import moment from "moment";
import { getLocalizedTablePagination } from "@/components/ui/pagination";
import {
  FOLDER_NAME_REG,
  TIME_FORMAT,
} from "@/modules/knowledge/constants/common";
import {
  BookOutlined,
  DownOutlined,
  EditOutlined,
  CloseOutlined,
  DeleteOutlined,
  FolderOpenOutlined,
} from "@ant-design/icons";
import { useNavigate } from "react-router-dom";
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
import UIUtils from "@/modules/knowledge/utils/ui";
import { useDatasetPermissionStore } from "@/modules/knowledge/store/dataset_permission";

import CopyMoveModal from "../CopyMoveModal";
import EditTags from "./editTags";
import BatchEditTags from "../batchEditTags";
import BatchMoveModal from "../batchMoveModal";
import { previewDocumentReferencesImport, startReferenceImport } from "@/modules/knowledge/api/academicReferences";

import type { Doc } from "@/api/generated/core-client";
import type { LibraryFolder } from "../DocumentFolders";

export type TreeNode = Doc;

export interface IKnowledgeListRef {
  getTableData: () => void;
  folderAction: (key: string, folder: LibraryFolder) => void;
  refresh: (keyword: string) => void;
}

export interface BatchMoveDocument {
  documentId: string;
  parentId: string;
  dataSourceType: string;
}

interface Props {
  detail: Dataset & {
    processing_level?: "stored" | "parsed" | "chunked" | "indexed";
  };
  documentParsingEnabled: boolean | null;
  folderId: string;
  folders: LibraryFolder[];
  refreshFolders: () => void;
  getImportingTotal: () => void;
  getDetail: () => void;
}

const DocumentStageEnum = {
  WAITING: "knowledge.pending",
  WORKING: "knowledge.stageParsing",
  SUCCESS: "knowledge.stageParsed",
  FAILED: "knowledge.stageFailed",
  CANCELED: "knowledge.stageCanceled",
  DELETING: "knowledge.stageDeleting",
  DELETED: "knowledge.stageDeleted",
  DOCUMENT_REPARSE_REQUIRED: "knowledge.stageReparseRequired",

  [DocDocumentStageEnum.DocumentUploaded]: "knowledge.pending",
  [DocDocumentStageEnum.DocumentQueued]: "knowledge.pending",
  [DocDocumentStageEnum.DocumentCrawlingQueued]: "knowledge.pending",
  [DocDocumentStageEnum.DocumentParsing]: "knowledge.stageParsing",
  [DocDocumentStageEnum.DocumentCrawling]: "knowledge.stageParsing",
  [DocDocumentStageEnum.DocumentParseSuccessfully]: "knowledge.stageParsed",
  [DocDocumentStageEnum.DocumentParsingFailed]: "knowledge.stageFailed",
  [DocDocumentStageEnum.DocumentCrawlingFailed]: "knowledge.stageFailed",
  [DocDocumentStageEnum.DocumentFailed]: "knowledge.stageFailed",
  [DocDocumentStageEnum.DocumentParsingCancelled]: "knowledge.stageCanceled",
} as const;

const DocumentStageTagColorMap = {
  WAITING: "default",
  WORKING: "processing",
  SUCCESS: "success",
  FAILED: "error",
  CANCELED: "warning",
  DELETING: "processing",
  DELETED: "default",
  DOCUMENT_REPARSE_REQUIRED: "warning",

  [DocDocumentStageEnum.DocumentUploaded]: "default",
  [DocDocumentStageEnum.DocumentQueued]: "default",
  [DocDocumentStageEnum.DocumentCrawlingQueued]: "default",
  [DocDocumentStageEnum.DocumentParsing]: "processing",
  [DocDocumentStageEnum.DocumentCrawling]: "processing",
  [DocDocumentStageEnum.DocumentParseSuccessfully]: "success",
  [DocDocumentStageEnum.DocumentParsingFailed]: "error",
  [DocDocumentStageEnum.DocumentCrawlingFailed]: "error",
  [DocDocumentStageEnum.DocumentFailed]: "error",
  [DocDocumentStageEnum.DocumentParsingCancelled]: "warning",
} as const;

const KnowledgeTable = forwardRef<IKnowledgeListRef, Props>((props, ref) => {
  const {
    detail,
    documentParsingEnabled,
    folderId, folders, refreshFolders,
    getDetail,
    getImportingTotal,
  } = props;
  const { t } = useTranslation();
  const { availability: ragAvailability } = useRAGComponent();
  const navigate = useNavigate();
  const [tableData, setTableData] = useState<TreeNode[]>([]);
  const [selection, setSelection] = useState<Doc[]>([]);
  const selectedRowKeys = selection.map(doc => doc.document_id);
  const [revision, setRevision] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const reload = () => setRevision(n => n + 1);
  const [currentNode, setCurrentNode] = useState<TreeNode | null>(null);
  const fileListRef = useRef<HTMLDivElement>(null);
  const knowledgeRenameRef = useRef<RenameModalRef>(null);
  const restartKnowledgeRef = useRef<IRestartKnowledgeProps>(null);
  const [keyword, setKeyword] = useState("");
  const [pagination, setPagination] = useState<TablePaginationConfig>({
    current: 1,
    pageSize: 10,
    total: 0,
  });

  const [showCopyModal, setShowCopyModal] = useState(false);
  const [currentDocInfo, setCurrentDocInfo] = useState({});
  const [action, setAction] = useState<"copy" | "move">("move");
  const [showTagEditModal, setShowTagEditModal] = useState(false);
  const [tagEditRecord, setTagEditRecord] = useState<TreeNode | null>(null);
  const [parseFailureReasons, setParseFailureReasons] = useState<Record<string, string>>({});

  const [batchEditOpen, setBatchEditOpen] = useState(false);
  const [batchMoveOpen, setBatchMoveOpen] = useState(false);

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

  useEffect(() => {
    const datasetId = detail.dataset_id;
    if (!datasetId) return;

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
            if (!reasons[documentId]) reasons[documentId] = reason;
          }
        }
        setParseFailureReasons(reasons);
      })
      .catch(() => {
        if (!cancelled) setParseFailureReasons({});
      });

    return () => {
      cancelled = true;
    };
  }, [detail.dataset_id]);

  const notifyDocumentParsingPaused = () => {
    message.warning(documentParsingEnabled === false
      ? "文档解析已暂停，请在设置中重新启用"
      : "正在读取文档解析状态，请稍后再试");
  };

  const handleDelete = (records: TreeNode[]) => {
    if (records.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    Modal.confirm({
      title: t("knowledge.deleteDoc"),
      content:
        records.length > 1
          ? t("knowledge.deleteDocConfirm")
          : t("knowledge.deleteDocConfirmWithName", {
              name: `【${records[0].display_name}】`,
            }),
      okText: t("common.confirm"),
      cancelText: t("common.cancel"),
      onOk: () => {
        DocumentServiceApi()
          .documentServiceBatchDeleteDocument({
            dataset: detail?.dataset_id || "",
            batchDeleteDocumentRequest: {
              parent: "",
              names: records.map((item) => item.document_id!),
            },
          })
          .then(() => {
            message.success(t("knowledge.deleteDocSuccess"));
            setSelection([]);
            if (records.some(doc => doc.type === DocTypeEnum.Folder)) refreshFolders();
            reload();
            getDetail();
          })
          .catch(() => {});
      },
    });
  };

  const onRename = (data: RenameFormItem): Promise<void> => {
    if (!currentNode) {
      return Promise.resolve();
    }
    DocumentServiceApi()
      .documentServiceUpdateDocument({
        dataset: detail.dataset_id!,
        document: currentNode.document_id!,
        doc: {
          display_name:
            data.name +
            (currentNode.type !== DocTypeEnum.Folder && currentNode.data_source_type === DocDataSourceTypeEnum.LocalFile
              ? FileUtils.getSuffix(currentNode.display_name || "", true)
              : ""),
          tags: data.tags,
        },
      })
      .then(() => {
        if (currentNode.type === DocTypeEnum.Folder) refreshFolders();
        else reload();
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

  const onDownload = async (record: TreeNode) => {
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
        throw new Error(localizeErrorCode("2000509"));
      }

      const blob = await response.blob();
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
      title: t("paperTasks.name"),
      dataIndex: "display_name",
      className: "document-info",
      render: (text: string, record: Doc) => (
        <>
          <button
            type="button"
            className="paper-library-title paper-library-title-button document-file-name"
            onClick={() => {
              if (isDocumentDetailUnsupported(text)) {
                message.info(t("knowledge.documentDetailUnsupported"));
                return;
              }
              navigate(`/lib/knowledge/knowledge/${detail.dataset_id}/${record.document_id}`);
            }}
          >
            <BookOutlined />
            {record.rel_path && record.rel_path !== text
              ? <Tooltip title={record.rel_path}><span>{text}</span></Tooltip>
              : <OverflowTooltip title={text}><span>{text}</span></OverflowTooltip>}
          </button>
          <div className="paper-library-meta document-metadata">
            <span>{FileUtils.getSuffix(text) || t("knowledge.unknown")}</span>
            <span>{FileUtils.formatFileSize(record.document_size)}</span>
            {record.update_time && <time>{moment(record.update_time).format(TIME_FORMAT)}</time>}
            {record.creator && <span>{record.creator}</span>}
          </div>
          <div className="paper-library-meta document-tags">
            {record.tags?.map(tag => <Tag key={tag}>{tag}</Tag>)}
            {hasWritePermission && (
              <Tooltip title={t("paperTasks.editTags")}><Button type="text" size="small" aria-label={t("paperTasks.editTags")}
                icon={<EditOutlined />} onClick={() => handleOpenTagEdit(record)} /></Tooltip>
            )}
          </div>
        </>
      ),
    },
    {
      title:
        (ragAvailability !== "ready" || detail.processing_level === "stored")
          ? t("knowledge.storageStatus")
          : t("knowledge.parseStatus"),
      dataIndex: "document_stage",
      className: "document-status",
      width: 136,
      render: (document_stage: string, record: TreeNode) => {
        const structure = detail.dataset_id && record.document_id && /\.pdf$/i.test(record.display_name || '') &&
          <DocumentPdfParseStatus dataset={detail.dataset_id} document={record.document_id}
            disabledReason={!hasWritePermission ? '当前文档为只读'
              : documentParsingEnabled === false ? '文档解析服务当前不可用' : undefined} />;
        const withStructure = (retrievalStatus: React.ReactNode) =>
          structure ? <div className="knowledge-pdf-processing"><div>{retrievalStatus}</div>{structure}</div> : retrievalStatus;
        if (
          ragAvailability !== "ready" || detail.processing_level === "stored"
        ) {
          const parsed = [
            DocDocumentStageEnum.DocumentParseSuccessfully,
            "SUCCESS",
          ].includes(document_stage);
          return withStructure(<Tag color="success">
            {t(parsed ? "knowledge.stageParsed" : "knowledge.stageStored")}
          </Tag>);
        }
        const text =
          (DocumentStageEnum[document_stage as keyof typeof DocumentStageEnum]
            ? t(
                DocumentStageEnum[
                  document_stage as keyof typeof DocumentStageEnum
                ],
              )
            : document_stage) ||
          "-";
        const color =
          DocumentStageTagColorMap[
            document_stage as keyof typeof DocumentStageTagColorMap
          ] || "default";

        const isFailed = [
          DocDocumentStageEnum.DocumentParsingFailed,
          DocDocumentStageEnum.DocumentCrawlingFailed,
          DocDocumentStageEnum.DocumentFailed,
          "FAILED",
        ].includes(document_stage);
        const tag = <Tag color={color}>{text}</Tag>;


        const diagnostic = record.processing_error;
        const reason = diagnostic?.message || (record.document_id ? parseFailureReasons[record.document_id] : "");
        const retrievalStatus = isFailed ? (
          <Tooltip title={reason || t("knowledge.parseFailureReasonUnavailable")} placement="top">
            <span>{tag}</span>
          </Tooltip>
        ) : tag;
        const indexFailure = diagnostic?.stage === "index" && (
          <Tooltip title={diagnostic.message} placement="top">
            <span><Tag color="error">{t("knowledge.indexStageFailed")}</Tag></span>
          </Tooltip>
        );
        return withStructure(<>{retrievalStatus}{indexFailure}</>);
      },
    },
    {
      title: t("common.actions"),
      key: "action",
      className: "document-actions",
      width: 148,
      align: "right",
      render: (record: TreeNode) => {
        const canDownload =
          hasWritePermission || hasOnlyReadPermission || hasUploadPermission;
        if (!canDownload) return null;

        const downloadBtn = (
          <Button type="link" size="small" onClick={() => onDownload(record)}>
            {t("knowledge.download")}
          </Button>
        );
        if (!hasWritePermission) return downloadBtn;

        const isParsePending =
          record.document_stage === DocDocumentStageEnum.DocumentParsing;
        const isUnParse = record.retained_only === true;

        const defaultItems: MenuProps["items"] = [
          {
            key: "rename",
            label: t("paperTasks.editFile"),
          },
          {
            key: "move",
            label: t("knowledge.moveTo"),
            disabled: !detail?.acl?.includes("DATASET_WRITE"),
          },
        ];

        const isLeftItems: MenuProps["items"] = [...defaultItems];
        if (!isParsePending) {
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
        isLeftItems.push({ key: "delete", label: t("common.delete"), danger: true });
        return (
          <div className="paper-library-row-actions">
            {downloadBtn}
            <Dropdown
              menu={{
                items: isLeftItems,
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
    setSelection([]);
    reload();
  };

  const handleMenuClick = (e: { key: string }, record: TreeNode) => {
    if (!e.key) {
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
        const isFolder = record.type === DocTypeEnum.Folder;
        const suffix =
          !isFolder && record.data_source_type === DocDataSourceTypeEnum.LocalFile
            ? FileUtils.getSuffix(record.display_name || "", true)
            : "";
        const reg = new RegExp(suffix.replace(/\./g, "\\.") + "$", "i");
        const nameMaxLen = isFolder
          ? 30
          : Math.max(300 - suffix.length, 1);
        knowledgeRenameRef.current?.onOpen({
          title: t(isFolder ? 'paperTasks.editFolder' : 'paperTasks.editFile'),
          form: {
            name: isFolder
              ? t("knowledge.editFolderName")
              : t("knowledge.editKnowledgeName"),
            namePlaceholder: isFolder
              ? t("knowledge.folderNameRule")
              : t("knowledge.inputKnowledgeName"),
            nameLen: nameMaxLen,
            nameRules: [
              {
                required: true,
                validator: (_: unknown, value: string): Promise<void> => {
                  if (!value) {
                    return Promise.reject(
                      isFolder
                        ? t("knowledge.inputFolderName")
                        : t("knowledge.inputKnowledgeName"),
                    );
                  }
                  if (isFolder) {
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

  const page = pagination.current || 1;
  const pageSize = pagination.pageSize || 10;
  useEffect(() => {
    const board = fileListRef.current?.parentElement;
    if (board) board.scrollTop = 0;
  }, [page, pageSize, keyword]);


  useEffect(() => {
    if (!detail.dataset_id) return;
    let cancelled = false;
    setLoading(true);
    setLoadFailed(false);
    DocumentServiceApi().documentServiceSearchDocuments({
      dataset: detail.dataset_id,
      searchDocumentsRequest: {
        parent: "", entry_kind: "file", p_id: folderId, recursive: !folderId, keyword,
        page_size: pageSize,
        page_token: UIUtils.generatePageToken({ page: page - 1, pageSize, total: 0 }),
      },
    }).then(({ data }) => {
      if (cancelled) return;
      const total = data.total_size ?? 0;
      const current = Math.min(page, Math.max(1, Math.ceil(total / pageSize)));
      setPagination({ current, pageSize, total });
      // Ant Table treats even an empty children array as an expandable row.
      setTableData((data.documents ?? [])
        .filter(doc => doc.type !== DocTypeEnum.Folder)
        .map(({ children: _children, ...file }) => file));
    }).catch(() => {
      if (!cancelled) {
        setTableData([]);
        setLoadFailed(true);
      }
    }).finally(() => {
      if (!cancelled) setLoading(false);
    });
    return () => { cancelled = true; };
  }, [detail.dataset_id, folderId, keyword, page, pageSize, revision]);

  const restartCheckedKnowledge = () => {
    if (isDocumentParsingUnavailable) {
      notifyDocumentParsingPaused();
      return;
    }
    const records = selection;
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

  const importSelectedPaperReferences = async () => {
    if (selectedRowKeys.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    const documentIds = selectedRowKeys;
    const key = "paper-reference-import";
    message.loading({ key, content: "正在提取并检查所选论文的参考文献…", duration: 0 });
    try {
      const preview = await previewDocumentReferencesImport(documentIds, detail.dataset_id || "");
      const downloadable = preview.filter((item) => item.disposition === "downloadable" && item.fulltext_candidates.length > 0);
      if (!downloadable.length) {
        message.info({ key, content: "未发现可下载且尚未入库的参考文献" });
        return;
      }
      const result = await startReferenceImport(detail.dataset_id || "", documentIds, downloadable);
      message.success({ key, content: `已创建 ${downloadable.length} 篇论文的导入任务：${result.batch_id}` });
    } catch (error) {
      message.error({ key, content: error instanceof Error ? error.message : "参考文献批量导入失败" });
    }
  };

  useImperativeHandle(ref, () => ({
    getTableData: tableDataRefresh,
    folderAction: (key, folder) => handleMenuClick({ key }, folder),
    refresh: value => {
      setSelection([]);
      setPagination(prev => ({ ...prev, current: 1 }));
      setKeyword(value);
      reload();
    },
  }));

  return (
    <div ref={fileListRef} className="document-file-list">
      {hasWritePermission && selection.length > 0 && (
        <div className="paper-library-selection-bar" role="group" aria-label={t("knowledge.batchActions")}>
          <div className="paper-library-selection-summary">
            <Button type="text" size="small" aria-label={t("paperTasks.clearSelection")}
              icon={<CloseOutlined />} onClick={() => setSelection([])} />
            <span>{t("knowledge.selectedFiles", { count: selection.length })}</span>
          </div>
          <Button type="text" size="small" icon={<FolderOpenOutlined aria-hidden />} onClick={() => setBatchMoveOpen(true)}>
            {t("knowledge.batchMove")}
          </Button>
          <Button type="text" size="small" onClick={() => setBatchEditOpen(true)}>{t("knowledge.batchEditTags")}</Button>
          <Button type="text" size="small" onClick={restartCheckedKnowledge}>{t("knowledge.batchReparse")}</Button>
          <Dropdown trigger={["click"]} menu={{ items: [{
            key: "importPaperReferences", label: "导入所选论文的参考文献",
            disabled: ragAvailability !== "ready", onClick: () => void importSelectedPaperReferences(),
          }] }}>
            <Button type="text" size="small">{t("knowledge.more")}<DownOutlined /></Button>
          </Dropdown>
          <Button type="text" size="small" danger icon={<DeleteOutlined aria-hidden />} onClick={() => handleDelete(selection)}>
            {t("knowledge.batchDelete")}
          </Button>
        </div>
      )}
      <Table<TreeNode>
        columns={columns as ColumnType<TreeNode>[]}
        dataSource={tableData}
        loading={loading}
        tableLayout="fixed"
        locale={{ emptyText: !loading && (
          <div className="paper-library-empty">
            {loadFailed ? <Button type="link" onClick={reload}>{t("knowledge.loadingFailedReload")}</Button>
              : keyword ? t("knowledge.noDocumentResults")
              : hasWritePermission || hasUploadPermission ? t("knowledge.emptyDocumentsImport")
              : t("knowledge.emptyDocuments")}
          </div>
        ) }}
        rowSelection={hasWritePermission ? {
          columnWidth: 48,
          selectedRowKeys,
          preserveSelectedRowKeys: true,
          onChange: (_: React.Key[], rows: Doc[]) => setSelection(rows),
          getCheckboxProps: (record: Doc) => ({ "aria-label": record.display_name }),
        } : undefined}
        pagination={getLocalizedTablePagination({
          ...pagination,
          showSizeChanger: true,
          showTotal: (total: number) => t("knowledge.totalCount", { total }),
        }, t)}
        onChange={(next: TablePaginationConfig) => setPagination(next)}
        rowKey="document_id"
      />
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
          folders={folders}
          action={action}
          onSuccess={() => {
            setSelection([]);
            setTimeout(() => {
              getImportingTotal();
              tableDataRefresh();
            }, 3000);
          }}
        />
      )}
      <EditTags
        open={showTagEditModal}
        record={tagEditRecord}
        datasetId={detail.dataset_id || ""}
        onCancel={handleCloseTagEdit}
        onSuccess={reload}
      />
      <BatchEditTags
        open={batchEditOpen}
        selectedFileCount={selection.length}
        documentIds={selectedRowKeys}
        folderIds={[]}
        datasetId={detail.dataset_id || ""}
        onCancel={() => setBatchEditOpen(false)}
        onSuccess={tableDataRefresh}
      />
      <BatchMoveModal
        open={batchMoveOpen}
        folders={folders}
        datasetId={detail.dataset_id || ""}
        selectedFileCount={selection.length}
        documents={selection.map(doc => ({
          documentId: doc.document_id, parentId: doc.p_id, dataSourceType: doc.data_source_type,
        }))}
        onCancel={() => setBatchMoveOpen(false)}
        onSuccess={() => {
          getImportingTotal();
          tableDataRefresh();
        }}
      />
    </div>
  );
});

KnowledgeTable.displayName = "KnowledgeTable";

export default KnowledgeTable;
