import KnowledgeLibraryLogo from "@/modules/knowledge/components/KnowledgeLibraryLogo";
import type { PaperUploadContext } from "../../api/academicReferences";
import {
  Alert,
  message,
  Modal,
  Button,
  Badge,
  Dropdown,
  Tooltip,
  Input,
} from "antd";
import { axiosInstance, BASE_URL } from "@/components/request";
import { AgentAppsAuth } from "@/components/auth";
import {
  fetchModelFeatures,
  isImageEmbedRequired,
  MODEL_FEATURES_CHANGED_EVENT,
} from "@/hooks/useModelFeatures";
import type { MenuProps } from "antd";
import { useEffect, useRef, useState, useCallback, useMemo, MouseEvent } from "react";
import { useParams } from "react-router-dom";
import {
  CopyOutlined,
  ArrowLeftOutlined,
  FolderAddOutlined,
  PlusOutlined,
  DownOutlined,
  RightOutlined,
} from "@ant-design/icons";
import { Link, useNavigate } from "react-router-dom";
import { useKnowledgeListReturn } from "../../hooks/useKnowledgeListNavigation";
import { useTranslation } from "react-i18next";
import {
  Dataset,
  DocTypeEnum,
} from "@/api/generated/knowledge-client";

import Polling from "@/modules/knowledge/utils/polling";
import RenameModel, {
  RenameFormItem,
  RenameModalRef,
} from "@/modules/knowledge/components/RenameModel";
import KnowledgeTable, {
  IKnowledgeListRef,
  TreeNode,
} from "./components/KnowledgeTable";
import ImportKnowledgeModal, {
  IImportKnowledgeModalRef,
} from "./components/ImportKnowledgeModal";
import ImportTaskManage, {
  IImportTaskManageRef,
} from "./components/ImportTaskManage";
import TreeUtils from "@/modules/knowledge/utils/tree";
import { IMPORT_TASK_POLL_INTERVAL } from "@/modules/knowledge/constants/common";
import { getImportErrorMessage } from "@/modules/knowledge/utils/importError";
import { inspectFinishedImportTasks, mergeTrackedImportTasks, reconcileImportTaskFailures, type ImportTaskFailure, type ImportTaskState } from "./importTaskFailures";
import { TaskTab } from "./components/ImportTaskList";
import { createPaperPdfUploader } from "@/modules/knowledge/paper/pdfUpload";
import { DocumentServiceApi, TaskServiceApi } from "../../utils/request";
import { useDatasetPermissionStore } from "@/modules/knowledge/store/dataset_permission";
import {
  fetchUserUiPreferences,
  USER_UI_PREFERENCES_CHANGED_EVENT,
} from "@/modules/user/uiPreferencesApi";
import {
  DEVELOPER_ACTIVE_EVENT,
  isDeveloperModeActive,
} from "@/utils/developerMode";

import KnowledgeBaseSyncNow from "@/modules/knowledge/components/KnowledgeBaseSyncNow";
import type { ProcessingLevel } from "@/modules/knowledge/utils/processingLevel";
import { useRAGComponent } from "@/modules/modelProvider/contexts/RAGComponentContext";

import "./index.scss";
import PaperLibrary from "@/modules/knowledge/paper/PaperLibrary";
import { isPaperLibrary } from "@/modules/knowledge/paper/store";

type DatasetWithDataSourceFlag = Dataset & {
  created_by_data_source?: boolean;
};

type DatasetWithProcessingLevel = DatasetWithDataSourceFlag & {
  processing_level?: ProcessingLevel;
};

function isDatasetCreatedByDataSource(dataset?: DatasetWithDataSourceFlag) {
  return Boolean(dataset?.created_by_data_source);
}

const { Search } = Input;

async function writeTextToClipboard(text: string) {
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.readOnly = true;
  textarea.style.position = "fixed";
  textarea.style.left = "-9999px";
  textarea.style.top = "0";
  document.body.appendChild(textarea);
  textarea.focus();
  textarea.select();

  let copied = false;
  try {
    if (typeof document.execCommand === "function") {
      copied = document.execCommand("copy");
    }
  } finally {
    document.body.removeChild(textarea);
  }

  if (copied) {
    return;
  }

  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
    return;
  }

  throw new Error("Copy command failed");
}

const Detail = () => {
  const { t, i18n } = useTranslation();
  const [selectedCount, setSelectedCount] = useState(0);
  const { availability: ragAvailability } = useRAGComponent();
  const ragReady = ragAvailability === "ready";
  const knowledgeListRef = useRef<IKnowledgeListRef>(null);
  const createFolderRef = useRef<RenameModalRef>(null);
  const importKnowledgeRef = useRef<IImportKnowledgeModalRef>();
  const importTaskRef = useRef<IImportTaskManageRef>();
  const pollingRef = useRef(new Polling());
  const importingTaskListRef = useRef<ImportTaskState[]>([]);
  const taskInspectionTokensRef = useRef(new Map<string, symbol>());

  const { id = "" } = useParams();
  const currentDataset = useDatasetPermissionStore(state => state.currentDataset);
  const detail = currentDataset?.dataset_id === id ? currentDataset as DatasetWithProcessingLevel : undefined;
  const [runningTotal, setRunningTotal] = useState(0);
  const [developerActive, setDeveloperActive] = useState(isDeveloperModeActive);
  const [embeddingReady, setEmbeddingReady] = useState<boolean | null>(null);
  const [multimodalEmbeddingReady, setMultimodalEmbeddingReady] = useState<
    boolean | null
  >(null);
  const [documentParsingEnabled, setDocumentParsingEnabled] = useState<boolean | null>(null);
  const [uploadingNoticeVisible, setUploadingNoticeVisible] = useState(false);
  const [queuedTotal, setQueuedTotal] = useState(0);
  const [taskPollingError, setTaskPollingError] = useState("");
  const [importTaskFailures, setImportTaskFailures] = useState<ImportTaskFailure[]>([]);
  const isAdmin = AgentAppsAuth.getUserInfo()?.role === "system-admin";

  const uploadPaperPdfTask = useMemo(() => createPaperPdfUploader(id), [id]);
  const activeDatasetIdRef = useRef(id);
  activeDatasetIdRef.current = id;
  const paperLibrary = detail?.dataset_id === id && isPaperLibrary(detail.scene);

  const navigate = useNavigate();
  const { returnToList, listUrl } = useKnowledgeListReturn();

  const loadDataset = useDatasetPermissionStore(state => state.loadDataset);
  const getDetail = useCallback((refresh = true) => {
    void loadDataset(id, refresh).catch(() => {});
  }, [id, loadDataset]);

  useEffect(() => {
    importingTaskListRef.current = [];
    taskInspectionTokensRef.current.clear();
    setTaskPollingError("");
    setImportTaskFailures([]);
    getDetail(false);
    getImportingTotal();
    const unwrap = (
      resp: { data: { data?: { ready: boolean } } | { ready: boolean } } | null,
    ): boolean | null => {
      if (!resp) return null;
      const body = resp.data;
      const d =
        body && typeof body === "object" && "data" in body
          ? (body as { data?: { ready: boolean } }).data
          : (body as { ready: boolean });
      return d?.ready ?? null;
    };
    const loadEmbeddingReady = () => {
      fetchModelFeatures(true)
        .then((features) => {
          const imageEmbedRequired = isImageEmbedRequired(features);
          return Promise.all([
            axiosInstance
              .get<
                { data?: { ready: boolean } } | { ready: boolean }
              >(`${BASE_URL}/api/core/model_providers/models/ready?model_type=embed_main`)
              .catch(() => null),
            imageEmbedRequired
              ? axiosInstance
                  .get<
                    { data?: { ready: boolean } } | { ready: boolean }
                  >(`${BASE_URL}/api/core/model_providers/models/ready?model_type=embed_image`)
                  .catch(() => null)
              : Promise.resolve(null),
          ]).then(([embResp, multiResp]) => {
            setEmbeddingReady(unwrap(embResp));
            setMultimodalEmbeddingReady(
              imageEmbedRequired ? unwrap(multiResp) : null,
            );
          });
        })
        .catch(() => {
          setEmbeddingReady(null);
          setMultimodalEmbeddingReady(null);
        });
    };
    loadEmbeddingReady();
    window.addEventListener(MODEL_FEATURES_CHANGED_EVENT, loadEmbeddingReady);
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        loadEmbeddingReady();
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);

    return () => {
      window.removeEventListener(
        MODEL_FEATURES_CHANGED_EVENT,
        loadEmbeddingReady,
      );
      document.removeEventListener("visibilitychange", onVisibilityChange);
      pollingRef.current.cancel();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [getDetail]);

  useEffect(() => {
    let cancelled = false;
    const loadDocumentParsingState = () => fetchUserUiPreferences({ silentError: true } as never)
      .then((preferences) => {
        if (!cancelled) setDocumentParsingEnabled(preferences.document_parsing_enabled);
      })
      .catch(() => {
        // Keep the existing backend protection authoritative when the optional
        // preference request cannot be read.
      });
    void loadDocumentParsingState();
    window.addEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, loadDocumentParsingState);
    return () => {
      cancelled = true;
      window.removeEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, loadDocumentParsingState);
    };
  }, []);

  useEffect(() => {
    const syncDeveloperActive = () => {
      setDeveloperActive(isDeveloperModeActive());
    };

    const handleDeveloperActiveChange = (event: Event) => {
      const nextActive = (event as CustomEvent<{ active?: boolean }>).detail
        ?.active;
      setDeveloperActive(
        typeof nextActive === "boolean" ? nextActive : isDeveloperModeActive(),
      );
    };

    window.addEventListener("storage", syncDeveloperActive);
    window.addEventListener(
      DEVELOPER_ACTIVE_EVENT,
      handleDeveloperActiveChange,
    );

    return () => {
      window.removeEventListener("storage", syncDeveloperActive);
      window.removeEventListener(
        DEVELOPER_ACTIVE_EVENT,
        handleDeveloperActiveChange,
      );
    };
  }, []);

  function getImportingTotal() {
    pollingRef.current.cancel();
    pollingRef.current.start({
      interval: IMPORT_TASK_POLL_INTERVAL,
      // Filter to running tasks on the backend so total_size is accurate and
      // we are not limited by the default page size of 20.
      request: () =>
        TaskServiceApi().listTasks(id, {
          taskStatus: "running",
          pageSize: 1000,
        }, { silentError: true } as never),
      onSuccess: ({ data = {} }) => {
        setTaskPollingError("");
        const newTaskList = data.tasks || [];
        newTaskList.forEach((task: ImportTaskState) => {
          if (task.task_id) taskInspectionTokensRef.current.delete(task.task_id);
        });
        const queuedTasks = newTaskList.filter(
          (t: any) => t.task_state === "WAITING",
        );
        if (newTaskList.length === 0) {
          pollingRef.current.cancel();
        }
        compareTaskChange(newTaskList, importingTaskListRef.current);
        // Use total_size from the backend for an accurate count; fall back to
        // the length of the current page if total_size is absent.
        setRunningTotal(data.total_size ?? newTaskList.length);
        setQueuedTotal(queuedTasks.length);
        importingTaskListRef.current = newTaskList;
      },
      onError: (error) => {
        setTaskPollingError(getImportErrorMessage(error, "无法查询导入任务状态，请重试"));
      },
    });
  }

  function compareTaskChange(newTaskList: any[], prevTaskList: any[]) {
    const completeTasks = prevTaskList.filter(
      (item) => !newTaskList.some((i) => item.task_id === i.task_id),
    );
    if (!completeTasks.length) {
      return;
    }

    // Update document count.
    if (completeTasks.length > 0) {
      getDetail();
    }
    void notifyImportTaskFailures(completeTasks);

    // There are multiple tasks to complete or the root node needs to be updated.
    if (
      completeTasks.length > 1 ||
      completeTasks.find((item) => !item.target_pid)
    ) {
      knowledgeListRef.current?.getTableData();
      return;
    }

    // Only one task is completed to update the parent node and child node.
    const task = completeTasks[0];
    const parentNode: TreeNode | undefined = TreeUtils.findNode(
      knowledgeListRef.current?.treeData || [],
      (node: TreeNode) => {
        return node.document_id === task.target_pid;
      },
    );
    if (!parentNode) {
      return;
    }
    if (parentNode?.loaded) {
      knowledgeListRef.current!.getTableData({
        pId: parentNode.document_id ?? "",
        level: parentNode.level + 1,
        parentNode: { ...parentNode, loaded: false },
      });
      return;
    }
    knowledgeListRef.current!.updateDocument({
      documentId: parentNode.document_id ?? "",
    });
  }

  async function notifyImportTaskFailures(tasks: any[]) {
    const pending = mergeTrackedImportTasks([], tasks);
    const inspection = Symbol();
    pending.forEach((task) => taskInspectionTokensRef.current.set(String(task.task_id), inspection));
    const requestedDatasetId = id;
    const failures = await inspectFinishedImportTasks(pending, async (taskId) => {
      const response = await TaskServiceApi().getTask(id, taskId, { silentError: true } as never);
      return response.data;
    });
    if (activeDatasetIdRef.current !== requestedDatasetId) return;
    // A retry can reuse the task ID while an earlier inspection is in flight.
    const currentTasks = pending.filter((task) => taskInspectionTokensRef.current.get(String(task.task_id)) === inspection);
    const currentIds = new Set(currentTasks.map((task) => String(task.task_id)));
    currentIds.forEach((taskId) => taskInspectionTokensRef.current.delete(taskId));
    const currentFailures = failures.filter((failure) => currentIds.has(failure.taskId));
    setImportTaskFailures((previous) => reconcileImportTaskFailures(previous, currentTasks, currentFailures));
    if (currentFailures.some((failure) => failure.needsFFmpeg)) {
      Modal.confirm({
        title: t("knowledge.ffmpegRequiredTitle"),
        content: t("knowledge.ffmpegRequiredDesc"),
        okText: t("knowledge.configureFfmpeg"),
        cancelText: t("common.close"),
        onOk: () => navigate("/settings?section=system_tools#ffmpeg-dependency"),
      });
    }
  }

  function openImportModal(data?: any) {
    const modalData = { ...detail, ...data };
    importKnowledgeRef.current?.handleOpen(modalData);
  }

  function onCreateFolder(data: RenameFormItem) {
    DocumentServiceApi()
      .documentServiceCreateDocument({
        dataset: id,
        doc: {
          display_name: data.name,
          name: data.name,
          type: DocTypeEnum.Folder,
        },
      })
      .then(() => {
        message.success(t("knowledge.createFolderSuccess"));
        knowledgeListRef.current?.getTableData();
      });
  }

  function onSearch(value: string) {
    knowledgeListRef.current?.refresh(value);
  }

  const hasWritePermission = useDatasetPermissionStore((state) =>
    state.hasWritePermission(),
  );

  const hasUploadPermission = useDatasetPermissionStore((state) =>
    state.hasUploadPermission(),
  );
  const canImport = hasUploadPermission || hasWritePermission;

  async function uploadPaperPdf(file: File, importContext?: PaperUploadContext): Promise<string | void> {
    if (!canImport) throw new Error("没有向此论文库上传文件的权限");
    if (!file.name.toLowerCase().endsWith(".pdf")) throw new Error("请选择 PDF 文件");
    if (file.size > 500 * 1024 * 1024) throw new Error("单个 PDF 文件不能超过 500 MB");

    const { documentId, tasks } = await uploadPaperPdfTask(file, hasWritePermission ? "DEFAULT" : "UPLOAD", importContext);
    if (activeDatasetIdRef.current === id) {
      importingTaskListRef.current = mergeTrackedImportTasks(importingTaskListRef.current, tasks);
      getImportingTotal();
      getDetail();
    }
    return documentId;
  }

  const storageOnly = !ragReady || detail?.processing_level === "stored";
  // Upload permissions are independent of downstream processing services.
  const importDisabled = false;
  const importDisabledReason: string | undefined = undefined;
  const showDataSourceSync = isDatasetCreatedByDataSource(
    detail as DatasetWithDataSourceFlag | undefined,
  );

  const refreshKnowledgeAfterSync = useCallback(() => {
    getDetail();
    getImportingTotal();
    knowledgeListRef.current?.getTableData();
  }, [getDetail]);

  return (
    <div
      className={`knowledge-detail-page${paperLibrary ? " knowledge-detail-page--paper" : " knowledge-detail-page--documents"}`}
      style={{
        width: "100%",
        minWidth: 0,
        display: "flex",
        flexDirection: "column",
        paddingBottom: paperLibrary ? "12px" : "24px",
      }}
    >
      {!paperLibrary && <header className="document-library-header">
        <div className="document-library-heading">
          <Button type="text" icon={<ArrowLeftOutlined aria-hidden />} aria-label={t("common.back")} onClick={() => returnToList()} />
          <nav aria-label={t("layout.knowledgeBase")}>
            <Link to={listUrl} onClick={(event: MouseEvent<HTMLAnchorElement>) => {
              if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
              event.preventDefault();
              returnToList();
            }}>{t("layout.knowledgeBase")}</Link>
            <span aria-hidden="true">/</span>
            <KnowledgeLibraryLogo scene={detail?.scene} compact />
            <h1 aria-current="page" title={detail?.display_name}>{detail?.display_name}</h1>
          </nav>
        </div>
        {developerActive && detail?.dataset_id && <div className="document-library-id">
          <span>ID: {detail.dataset_id}</span>
          <Button type="text" size="small" icon={<CopyOutlined aria-hidden />} aria-label={`${t("common.copy")} ID`} onClick={async () => {
            try {
              await writeTextToClipboard(detail.dataset_id || "");
              message.success(t("knowledge.copySuccess"));
            } catch {
              message.error(t("knowledge.copyFailedManual"));
            }
          }} />
        </div>}
      </header>}
      {(taskPollingError || importTaskFailures.length > 0) && (
        <Alert
          className="knowledge-parsing-notice knowledge-import-error"
          type="error"
          showIcon
          message={
            <div className="knowledge-import-error__heading">
              <span>{t(importTaskFailures.length ? "knowledge.importFailedTitle" : "knowledge.importProgressUnavailable")}</span>
              {importTaskFailures.length > 0 && (
                <span className="knowledge-import-error__count">
                  {t("knowledge.importFailureCount", { count: importTaskFailures.length })}
                </span>
              )}
            </div>
          }
          description={
            <details className="knowledge-import-error__details">
              <summary>{t("knowledge.importErrorDetails")}<DownOutlined aria-hidden /></summary>
              <div className="knowledge-import-error__messages">
                {taskPollingError && <div>{taskPollingError}</div>}
                {importTaskFailures.map((failure) => <div key={failure.taskId}>{failure.message}</div>)}
              </div>
            </details>
          }
          action={
            <Button size="small" icon={<RightOutlined />} iconPosition="end"
              onClick={() => importTaskRef.current?.handleOpen({ dataset_id: id, initialTab: TaskTab.Failed })}>
              {t("knowledge.viewFailedImportTasks")}
            </Button>
          }
        />
      )}
      {!paperLibrary && uploadingNoticeVisible && (
        <Alert
          className="knowledge-parsing-notice"
          message={t("knowledge.documentUploadingKeepTabOpen")}
          type="warning"
          showIcon
        />
      )}
      {!paperLibrary && !uploadingNoticeVisible && queuedTotal > 0 && (
        <Alert className="knowledge-parsing-notice" type="info" showIcon
          message={t("knowledge.documentsQueuedForParsing", { count: queuedTotal })} />
      )}
      {paperLibrary && detail ? (
        <div className="paper-library-page">
          <PaperLibrary
            key={id}
            datasetId={id}
            title={detail.display_name || "论文库"}
            listHref={listUrl}
            listLabel={t("layout.knowledgeBase")}
            backLabel={t("knowledge.backToLibrary")}
            onOpenAttachment={documentId => navigate(`/lib/knowledge/knowledge/${encodeURIComponent(id)}/${encodeURIComponent(documentId)}`)}
            onBack={() => returnToList()}
            onUploadPdf={uploadPaperPdf}
            canParse={documentParsingEnabled !== false}
          />
        </div>
      ) : null}
      {!paperLibrary && <div className="document-library-layout">
        {detail?.desc && <p className="document-library-description">{detail.desc}</p>}
        <section className="document-library-board" aria-label={detail?.display_name}>
          <div className="document-library-toolbar">
            {(canImport || selectedCount > 0) && <div className="document-library-actions" role="group" aria-label={t("knowledge.libraryActions")}>
              {canImport && showDataSourceSync && detail?.dataset_id ? (
                <KnowledgeBaseSyncNow
                  datasetId={detail.dataset_id}
                  documentParsingEnabled={documentParsingEnabled}
                  onSyncComplete={refreshKnowledgeAfterSync}
                />
              ) : null}
              {canImport && <Badge count={runningTotal} size="small" style={{ zIndex: 2 }}>
                <Tooltip
                  title={
                    importDisabledReason ||
                    (!storageOnly && (embeddingReady === false || multimodalEmbeddingReady === false) ? (
                      isAdmin ? (
                        <span>
                          {embeddingReady === false
                            ? t("knowledge.embeddingNotReadyBannerAdmin")
                            : t(
                                "knowledge.multimodalEmbeddingNotReadyBannerAdmin",
                              )}
                          <a
                            href="/settings?section=model_defaults"
                            style={{
                              marginLeft: 8,
                              color: "#fff",
                              textDecoration: "underline",
                            }}
                            onClick={(e: MouseEvent<HTMLAnchorElement>) => {
                              e.preventDefault();
                              navigate("/settings?section=model_defaults");
                            }}
                          >
                            {t("knowledge.goToConfig")}
                          </a>
                        </span>
                      ) : embeddingReady === false ? (
                        t("knowledge.embeddingNotReadyBanner")
                      ) : (
                        t("knowledge.multimodalEmbeddingNotReadyBanner")
                      )
                    ) : undefined)
                  }
                >
                  <Dropdown
                    menu={{
                      items: [
                        {
                          key: "importFile",
                          label: t("knowledge.importFile"),
                          disabled: importDisabled,
                        },
                        {
                          key: "importFolder",
                          label: t("knowledge.importFolder"),
                          disabled: importDisabled,
                        },
                        {
                          key: "importZip",
                          label: t("knowledge.importZip"),
                          disabled: importDisabled,
                        },
                        {
                          key: "taskManage",
                          label: (
                            <>
                              {t("knowledge.taskManageParse")}
                              {runningTotal > 0 && (
                                <Badge
                                  count={runningTotal}
                                  size="small"
                                  offset={[-4, 6]}
                                >
                                  <span
                                    style={{
                                      marginLeft: runningTotal >= 10 ? 6 : 12,
                                      opacity: 0,
                                    }}
                                  >
                                    {runningTotal}
                                  </span>
                                </Badge>
                              )}
                            </>
                          ),
                        },
                      ],
                      onClick: ({ key }: { key: string }) => {
                        if (key === "importFile") {
                          openImportModal({ importMode: "file" });
                          return;
                        }

                        if (key === "importFolder") {
                          openImportModal({
                            selectDirectory: true,
                            importMode: "folder",
                          });
                          return;
                        }

                        if (key === "importZip") {
                          openImportModal({ importMode: "zip" });
                          return;
                        }

                        if (key === "taskManage") {
                          importTaskRef.current?.handleOpen(detail);
                        }
                      },
                    }}
                    trigger={["click"]}
                  >
                    <Button
                      className="knowledge-toolbar-dropdown-button"
                      type="primary"
                      icon={<PlusOutlined aria-hidden />}
                    >
                      {t("knowledge.importFile")}
                      <DownOutlined aria-hidden />
                    </Button>
                  </Dropdown>
                </Tooltip>
              </Badge>}
              {hasWritePermission && (
                <Button
                  icon={<FolderAddOutlined aria-hidden />}
                  onClick={() => {
                    createFolderRef.current?.onOpen({
                      title: t("knowledge.createFolder"),
                      form: {
                        name: t("knowledge.folderName"),
                        namePlaceholder: t("knowledge.folderNameRule"),
                        nameLen: 30,
                        nameRules: [
                          {
                            required: true,
                            validator: (_: any, value: string) => {
                              if (!value) {
                                return Promise.reject(
                                  t("knowledge.inputFolderName"),
                                );
                              }
                              if (
                                !/^[a-zA-Z\d\u4e00-\u9fa5_]+$/.test(value) ||
                                value.length > 30
                              ) {
                                return Promise.reject(
                                  t("knowledge.folderNameRule"),
                                );
                              }
                              return Promise.resolve();
                            },
                          },
                        ],
                      },
                      data: {
                        name: "",
                      },
                    });
                  }}
                >
                  {t("knowledge.createFolder")}
                </Button>
              )}
              {hasWritePermission && (
                <Dropdown
                  menu={{
                    items: [
                      {
                        key: "importPaperReferences",
                        label: i18n?.language?.startsWith("en") ? "Preview and import references" : "预览并导入参考文献",
                        disabled: !ragReady || !selectedCount,
                        onClick: () => {
                          knowledgeListRef.current?.importSelectedPaperReferences?.();
                        },
                      },
                      {
                        key: "batchMove",
                        label: t("knowledge.batchMove"),
                        onClick: () => {
                          knowledgeListRef.current?.openBatchMove?.();
                        },
                      },
                      {
                        key: "batchDelete",
                        label: t("knowledge.batchDelete"),
                        onClick: () => {
                          knowledgeListRef.current?.deleteKnowledge();
                        },
                      },
                      {
                        key: "batchReparse",
                        label: t("knowledge.batchReparse"),
                        onClick: () => {
                          knowledgeListRef.current?.restartCheckedKnowledge();
                        },
                      },
                      {
                        key: "batchEditTags",
                        label: t("knowledge.batchEditTags"),
                        onClick: () => {
                          knowledgeListRef.current?.openBatchEditTags?.();
                        },
                      },
                    ] as MenuProps["items"],
                  }}
                  trigger={["click"]}
                >
                  <span style={{ display: "inline-flex" }}>
                    <Button
                      className="knowledge-toolbar-dropdown-button"
                    >
                      {t("knowledge.batchActions")}{selectedCount > 0 && ` (${selectedCount})`}
                      <DownOutlined aria-hidden />
                    </Button>
                  </span>
                </Dropdown>
              )}
              {selectedCount > 0 && <Button type="text" onClick={() => knowledgeListRef.current?.clearSelection()}>
                {i18n?.language?.startsWith("en") ? "Clear selection" : "清空选择"}
              </Button>}
            </div>}
            <Search
              className="search-input"
              placeholder={t("knowledge.searchDocPlaceholder")}
              allowClear
              aria-label={t("knowledge.searchDocPlaceholder")}
              onSearch={onSearch}
            />
          </div>
          {detail && (
            <KnowledgeTable
              ref={knowledgeListRef}
              onSelectedCount={setSelectedCount}
              detail={detail}
              documentParsingEnabled={documentParsingEnabled}
              onImportKnowledge={(data) => openImportModal(data)}
              getImportingTotal={getImportingTotal}
              getDetail={getDetail}
            />
          )}
        </section>
      </div>}

      <RenameModel
        ref={createFolderRef}
        onSubmit={async (data) => onCreateFolder(data)}
      />

      <ImportKnowledgeModal
        storageOnly={detail?.processing_level === "stored"}
        ref={importKnowledgeRef}
        onUploadStart={() => setUploadingNoticeVisible(true)}
        onUploadSettled={() => setUploadingNoticeVisible(false)}
        onOk={({ pId, tasks = [] } = {}) => {
          importingTaskListRef.current = mergeTrackedImportTasks(importingTaskListRef.current, tasks);
          getImportingTotal();
          getDetail();

          if (pId) {
            const parentNode = TreeUtils.findNode(
              knowledgeListRef.current?.treeData || [],
              (node: TreeNode) => node.document_id === pId,
            );

            if (parentNode) {
              knowledgeListRef.current?.getTableData({
                pId,
                level: parentNode.level + 1,
                parentNode,
              });
              return;
            }
          }

          knowledgeListRef.current?.getTableData({ pId: "", level: 0 });
        }}
      />

      <ImportTaskManage
        ref={importTaskRef}
        onRetrySuccess={(task) => {
          if (task.task_id) taskInspectionTokensRef.current.delete(task.task_id);
          importingTaskListRef.current = mergeTrackedImportTasks(importingTaskListRef.current, [task]);
          getImportingTotal();
        }}
        onClose={(hasSuspended) => {
          if (hasSuspended) {
            getImportingTotal();
            knowledgeListRef.current?.getTableData({ pId: "", level: 0 });
          } else {
            getImportingTotal();
          }
        }}
      />
    </div>
  );
};

export default Detail;
