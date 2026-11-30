import { externalWebURL, openExternalUrl } from '@/runtime/externalNavigation';
import { DatasetDeletionProgressList, useDatasetDeletions } from "./DatasetDeletionProgress";
import { useRAGComponent } from "@/modules/modelProvider/contexts/RAGComponentContext";
import {
  FC,
  useState,
  useEffect,
  useRef,
  useCallback,
  useMemo,
  MouseEvent,
  ChangeEvent,
} from "react";
import {
  Alert,
  Badge,
  Button,
  Modal,
  Tooltip,
  Flex,
  message,
  notification,
  Input,
  TablePaginationConfig,
  Tag,
  Space,
  Typography,
} from "antd";
import type { ColumnsType } from "antd/es/table";
import { useLocation, useNavigate } from "react-router-dom";
import moment from "moment";
import {
  AppstoreOutlined,
  ArrowLeftOutlined,
  ArrowUpOutlined,
  CloudOutlined,
  CheckOutlined,
  DatabaseOutlined,
  HistoryOutlined,
  PlusOutlined,
  SearchOutlined,
  QuestionCircleOutlined,
} from "@ant-design/icons";

import SyncKnowledgeBaseCreationFlow, {
  useSyncKnowledgeBaseCreation,
} from "@/modules/knowledge/components/SyncKnowledgeBaseCreationFlow";
import TypedConfirmModal, {
  type TypedConfirmModalRef,
} from "@/components/ui/TypedConfirmModal";
import CreateUpdateModal, {
  UpdateImperativeProps,
} from "@/modules/knowledge/components/UpdateModal";
import CreateKnowledgeBaseModal, {
  CreateKnowledgeBaseModalRef,
} from "@/modules/knowledge/components/CreateKnowledgeBaseModal";
import UIUtils from "@/modules/knowledge/utils/ui";
import { runtimeFeatures } from "@/runtime/features";
import {
  KnowledgeBaseServiceApi,
} from "@/modules/knowledge/utils/request";
import { ALL_TAGS } from "@/modules/knowledge/constants/common";
import {
  Dataset as LegacyDataset,
} from "@/api/generated/knowledge-client";
import type { Dataset as CoreDataset, EmbeddingIndexStatusResponse, InstallRequest } from "@/api/generated/core-client";
type Dataset = LegacyDataset & Pick<CoreDataset, "paper_count" | "pdf_attachment_count">;
import KnowledgeLibraryLogo from "@/modules/knowledge/components/KnowledgeLibraryLogo";
import TextIndexManager from "@/modules/knowledge/components/TextIndexManager";
import FileUtils from "@/modules/knowledge/utils/file";
import {
  effectiveProcessingLevel,
  type ProcessingLevel,
} from "@/modules/knowledge/utils/processingLevel";
import { isPaperLibrary } from "@/modules/knowledge/paper/store";
import { downloadPaperCitations, loadPaperLibraryForExport } from "@/modules/knowledge/paper/exportLibrary";
import { getImportErrorMessage } from "@/modules/knowledge/utils/importError";
import KnowledgeLibraryActions from "./KnowledgeLibraryActions";

import { ListPageTable } from "@/components/ui";
import { useTranslation } from "react-i18next";
import { axiosInstance, BASE_URL } from "@/components/request";
import { AgentAppsAuth } from "@/components/auth";
import {
  fetchModelFeatures,
  isImageEmbedRequired,
  MODEL_FEATURES_CHANGED_EVENT,
} from "@/hooks/useModelFeatures";
import { dataSourceScanApi } from "@/modules/dataSource/api/clients";
import type { DataSourceItem, SourceType } from "@/modules/dataSource/constants/types";
import { sourceTypeOptions } from "@/modules/dataSource/constants/sourceTypeOptions";
import { mapScanSourceToDataSource } from "@/modules/dataSource/mappers/scanSourceToDataSource";
import {
  getFirstScanBinding,
  getScanSourceId,
  inferSourceKind,
  type ScanV2Binding,
  type ScanV2Source,
} from "@/modules/dataSource/utils/scanAccessors";
import {
  getConnectionMeta,
  getSourceTypeTitle,
  getStatusMeta,
  getSyncModeLabel,
  normalizeDataSourceStatus,
} from "@/modules/dataSource/utils/status";
import KnowledgeSquare from "./KnowledgeSquare";
import { getCloudKnowledgeMarketDetail, listCloudKnowledgeMarket } from "../../api/cloudKnowledgeMarket";
import { getCloudSession, isCloudBusinessAvailable, LAZYMIND_CLOUD_SESSION_CHANGED_EVENT } from "@/runtime/cloud/session";
import { isDesktopRuntime } from "@/runtime/mode";
import {
  mergeKnowledgeMarketDetail,
  mergeKnowledgeMarketItems,
  type KnowledgeSquareType,
  type OfficialKnowledgeBase,
} from "./knowledgeSquareData";
import KnowledgeMarketTaskModal from "./KnowledgeMarketTaskModal";
import KnowledgeMarketInstallModal from "./KnowledgeMarketInstallModal";
import KnowledgeMarketUpdateModal from "./KnowledgeMarketUpdateModal";
import KnowledgeMineFilterPopover from "./KnowledgeMineFilterPopover";
import {
  getKnowledgeMineOrderBy,
  sortByDatasetOrder,
  type KnowledgeMineCloudSource,
  type KnowledgeMineSort,
} from "./knowledgeMineFilters";
import {
  getLatestKnowledgeMarketTasks,
  isKnowledgeMarketTaskFailed,
  isKnowledgeMarketTaskPartiallyFailed,
  isKnowledgeMarketTaskTerminal,
} from "./knowledgeMarketTaskState";
import {
  getKnowledgeMarketItem,
  getKnowledgeMarketTask,
  installKnowledgeMarketItem,
  listKnowledgeMarket,
  listKnowledgeMarketDomains,
  listKnowledgeMarketInstalls,
  listKnowledgeMarketTasks,
  updateAllKnowledgeMarketItems,
  updateKnowledgeMarketItem,
} from "@/modules/knowledge/api/knowledgeMarket";
import {
  clearCloudKnowledgeCreateParams,
  getCloudKnowledgeCreateProvider,
  isCloudKnowledgeCreateRequest,
} from "@/modules/modelProvider/utils/cloudDocumentKnowledge";
import { useKnowledgeListNavigation } from "../../hooks/useKnowledgeListNavigation";
import { embeddingOfflineMaintenanceInstructions } from "@/modules/modelProvider/embeddingRecovery";
import { parseShowcaseEntryType, SHOWCASE_ENTRY_QUERY_PARAM } from "@/modules/showcase/classification";
import { getLearningCatalog, type CapabilityProfile } from "@/modules/learning/api";
import {
  getKnowledgeListPage,
  readKnowledgeListState,
  writeKnowledgeListState,
  type KnowledgeListState,
  type SourceCategory,
} from "./knowledgeListState";

import { useProcessingTasks } from "./useProcessingTasks";
import { useKnowledgeMarketTasks } from "./useKnowledgeMarketTasks";

import "./index.scss";
import "@/modules/dataSource/index.scss";

const { Text } = Typography;

const marketTaskNoticeOptions = {
  className: "knowledge-task-notification",
  icon: <span className="knowledge-task-notification-icon"><CheckOutlined /></span>,
  closable: false,
  role: "status" as const,
};

interface TrackedKnowledgeMarketJob {
  jobId: string;
  itemId: string;
  jobType: "install" | "update" | "updateAll";
  name: string;
}

interface KnowledgePageProps {
  modelSettingsPath?: string;
}

type EmbeddingIndexState = Pick<EmbeddingIndexStatusResponse, "status"> & Partial<EmbeddingIndexStatusResponse>;
type EmbeddingIndexStatus = EmbeddingIndexState["status"];

interface EmbeddingReadiness {
  ready: boolean;
  reason?: string;
}

interface EmbeddingStatusSnapshot {
  generation: number;
  index: EmbeddingIndexState | null;
  readiness: EmbeddingReadiness | null;
  multimodalReady: boolean | null;
}

const embeddingIndexStatuses = new Set<EmbeddingIndexStatus>([
  "empty", "indexed", "rebuilding", "clearing", "cleared", "unknown",
]);

const indexNoticeDescriptions = {
  rebuilding: "knowledge.embeddingIndexRebuilding",
  clearing: "knowledge.embeddingIndexClearing",
  cleanup_failed: "knowledge.embeddingIndexCleanupFailed",
  cleared: "knowledge.embeddingIndexCleared",
  legacy_unknown: "knowledge.embeddingIndexUnknown",
} as const;
type IndexNoticePhase = keyof typeof indexNoticeDescriptions;

const legacyIndexNotices: Partial<Record<EmbeddingIndexStatus, IndexNoticePhase>> = {
  rebuilding: "rebuilding",
  clearing: "clearing",
  cleared: "cleared",
  unknown: "legacy_unknown",
};

const readinessIndexNotices = new Map<string, IndexNoticePhase>([
  ["index_identity_unverified", "legacy_unknown"],
  ["index_cleanup_in_progress", "clearing"],
  ["index_cleanup_incomplete", "cleanup_failed"],
  ["index_cleared", "cleared"],
]);

type EmbeddingNotice = { kind: "model_unavailable" } | {
  kind: "index";
  phase: IndexNoticePhase;
  key: string;
  showModelWarning: boolean;
};

function getEmbeddingNotice(index: EmbeddingIndexState | null, readiness: EmbeddingReadiness | null): EmbeddingNotice | null {
  const operation = index?.operation_phase;
  const knownOperation = operation && Object.prototype.hasOwnProperty.call(indexNoticeDescriptions, operation)
    ? operation as IndexNoticePhase : undefined;
  const phase = knownOperation
    ?? (index?.index_identity === "legacy_unknown" ? "legacy_unknown" : undefined)
    ?? (!operation && readiness?.ready === false ? readinessIndexNotices.get(readiness.reason || "") : undefined)
    ?? (index ? legacyIndexNotices[index.status] : undefined);
  if (phase) {
    const identity = index?.index_identity ?? (phase === "legacy_unknown" ? "legacy_unknown" : phase === "cleared" ? "empty" : "");
    // Rebuilding can coincide with a separate provider or credentials failure.
    const showModelWarning = phase === "rebuilding" && readiness?.ready === false &&
      Boolean(readiness.reason && !readinessIndexNotices.has(readiness.reason));
    return { kind: "index", phase, key: `${identity}:${phase}`, showModelWarning };
  }
  return readiness?.ready === false ? { kind: "model_unavailable" } : null;
}

const KnowledgePage: FC<KnowledgePageProps> = ({
  modelSettingsPath = "/settings?section=model_defaults",
}) => {
  const navigate = useNavigate();
  const location = useLocation();
  const entryParams = new URLSearchParams(location.search);
  const consumeIndexManagementEntry = useCallback(() => {
    const params = new URLSearchParams(location.search);
    if (params.get("index_management") !== "open") return;
    params.delete("index_management");
    const search = params.size ? `?${params.toString()}` : "";
    const savedScroll = location.state?.knowledgeListScroll;
    // Replace this history entry before a detail page captures its return URL.
    navigate({ pathname: location.pathname, search, hash: location.hash }, {
      replace: true,
      preventScrollReset: true,
      state: {
        ...location.state,
        ...(savedScroll ? { knowledgeListScroll: { ...savedScroll, url: location.pathname + search + location.hash } } : {}),
      },
    });
  }, [location, navigate]);
  const readingEntryType = parseShowcaseEntryType(entryParams.get(SHOWCASE_ENTRY_QUERY_PARAM));
  const fromPaperReading = readingEntryType !== null;
  const listState = useMemo(() => readKnowledgeListState(location.search), [location.search]);
  const {
    view: requestedView, source: requestedSource, scene: mineScene, keyword: mineSearch,
    tag: mineLocalTag, officialTag: mineOfficialTag, sort: mineSort,
    cloudSource: mineCloudSource, page, pageSize,
  } = listState;
  const paperReading = isPaperLibrary(mineScene);
  const activeView = fromPaperReading ? "mine" : requestedView;
  const sourceCategory = fromPaperReading ? "local" : requestedSource;
  const updateListState = useCallback((patch: Partial<KnowledgeListState>, preserveScroll = false) => {
    const search = writeKnowledgeListState(location.search, patch);
    const savedScroll = location.state?.knowledgeListScroll;
    navigate({
      pathname: location.pathname,
      search,
      hash: location.hash,
    }, {
      replace: true,
      state: {
        ...location.state,
        knowledgeListScroll: preserveScroll && savedScroll
          ? { ...savedScroll, url: location.pathname + search + location.hash }
          : undefined,
      },
      preventScrollReset: true,
    });
  }, [location, navigate]);
  const { t } = useTranslation();
  const [sceneCatalog, setSceneCatalog] = useState<CapabilityProfile[]>([]);
  const [sceneStatus, setSceneStatus] = useState<"loading" | "ready" | "error">("loading");
  const [sceneAttempt, setSceneAttempt] = useState(0);
  useEffect(() => {
    let active = true;
    setSceneStatus("loading");
    getLearningCatalog().then((catalog) => {
      if (!active) return;
      setSceneCatalog(catalog.profiles);
      setSceneStatus("ready");
    }).catch(() => { if (active) setSceneStatus("error"); });
    return () => { active = false; };
  }, [sceneAttempt]);
  const sceneOptions = useMemo(() => [
    { value: "", label: t("knowledge.mineAllTypes") },
    ...sceneCatalog.map((scene) => ({ value: scene.key, label: t(scene.name_i18n_key) })),
    { value: "custom", label: t("learning.customProfile") },
  ], [sceneCatalog, t]);
  const [taskNotification, taskNotificationHolder] = notification.useNotification({
    placement: "bottomRight",
    duration: 5,
    pauseOnHover: false,
    stack: false,
  });
  const confirmRef = useRef<TypedConfirmModalRef>(null);
  const createUpdateRef = useRef<UpdateImperativeProps>(null);
  const createKnowledgeRef = useRef<CreateKnowledgeBaseModalRef>(null);

  const [loading, setLoading] = useState(false);
  const [total, setTotal] = useState(0);
  const pagination = { current: page, pageSize, total };
  const tableQueryKey = JSON.stringify([fromPaperReading, sourceCategory, mineScene, mineSearch, mineLocalTag, mineSort, mineCloudSource, page, pageSize]);
  const [loadedTableQuery, setLoadedTableQuery] = useState("");
  const [tableError, setTableError] = useState(false);
  const [dataSource, setDataSource] = useState<Dataset[]>([]);
  const [localTags, setLocalTags] = useState<string[]>([]);
  const [localTagsLoaded, setLocalTagsLoaded] = useState(false);
  const [officialItems, setOfficialItems] = useState<OfficialKnowledgeBase[]>([]);
  const [officialDomains, setOfficialDomains] = useState<
    Record<KnowledgeSquareType, string[]>
  >({ industry: [], evaluation: [] });
  const [officialLoading, setOfficialLoading] = useState(false);
  const [officialError, setOfficialError] = useState(false);
  const [officialLoaded, setOfficialLoaded] = useState(false);
  const [cloudCatalog, setCloudCatalog] = useState<OfficialKnowledgeBase[]>([]);
  const [cloudCatalogLoading, setCloudCatalogLoading] = useState(false);
  const [cloudCatalogError, setCloudCatalogError] = useState(false);
  const [cloudCatalogSettled, setCloudCatalogSettled] = useState(!isDesktopRuntime());
  const cloudCatalogRequest = useRef<AbortController>();
  const cloudDetailRequest = useRef<AbortController>();
  const cloudCatalogAccount = useRef("");
  const [installItem, setInstallItem] = useState<OfficialKnowledgeBase>();
  const [updateItem, setUpdateItem] = useState<OfficialKnowledgeBase>();
  const [marketTaskModalOpen, setMarketTaskModalOpen] = useState(false);
  const [marketTaskRevision, setMarketTaskRevision] = useState(0);
  const [trackedMarketJobs, setTrackedMarketJobs] = useState<
    Record<string, TrackedKnowledgeMarketJob>
  >({});
  const [marketProgress, setMarketProgress] = useState<Record<string, number>>({});
  const [mineFilterOpen, setMineFilterOpen] = useState(false);
  const [cloudSources, setCloudSources] = useState<DataSourceItem[]>([]);
  const [officialDatasetOrder, setOfficialDatasetOrder] = useState<
    string[] | null
  >(null);
  const [officialProcessingLevels, setOfficialProcessingLevels] = useState<Record<string, ProcessingLevel>>({});
  const [officialSortLoading, setOfficialSortLoading] = useState(false);
  const [loadedOfficialSort, setLoadedOfficialSort] = useState<KnowledgeMineSort>();
  const { rootRef, openDetail } = useKnowledgeListNavigation(
    activeView === "square"
      ? officialLoaded && cloudCatalogSettled
      : sourceCategory === "official"
        ? officialLoaded && loadedOfficialSort === mineSort
        : loadedTableQuery === tableQueryKey,
  );
  const [embeddingStatus, setEmbeddingStatus] = useState<EmbeddingStatusSnapshot | null>(null);
  const embeddingReadiness = embeddingStatus?.readiness ?? null;
  const embeddingReady = embeddingReadiness?.ready ?? null;
  const embeddingIndexState = embeddingStatus?.index ?? null;
  const multimodalEmbeddingReady = embeddingStatus?.multimodalReady ?? null;
  const embeddingStatusRequestSeq = useRef(0);
  const [dismissedIndexNotice, setDismissedIndexNotice] = useState<string | null>(null);
  const embeddingNotice = getEmbeddingNotice(embeddingIndexState, embeddingReadiness);
  const indexNotice = embeddingNotice?.kind === "index" ? embeddingNotice : null;
  const indexNoticeKey = indexNotice?.key ?? null;
  useEffect(() => {
    setDismissedIndexNotice((dismissed) => dismissed === indexNoticeKey ? dismissed : null);
  }, [indexNoticeKey]);
  const isAdmin = AgentAppsAuth.getUserInfo()?.role === "system-admin";
  const { deletions, trackDeletion, dismissDeletion } = useDatasetDeletions();
  const syncCreateVm = useSyncKnowledgeBaseCreation({
    onSuccess: () => {
      getTableData();
      createKnowledgeRef.current?.onClose();
    },
  });
  const cloudCreateRequestRef = useRef<string | null>(null);
  const localTagsRequestSeqRef = useRef(0);
  const mineTableRequestSeqRef = useRef(0);
  const officialSortRequestSeqRef = useRef(0);
  const marketRequestSeqRef = useRef(0);
  const finishedMarketJobIds = useRef(new Set<string>());
  const availableUpdateCount = officialItems.filter((item) => item.updateAvailable).length;
  const marketTaskRefreshKey = `${Object.keys(trackedMarketJobs).sort().join(",")}:${marketTaskRevision}`;
  const marketTasks = useKnowledgeMarketTasks(marketTaskModalOpen, marketTaskRefreshKey);
  const processingTasks = useProcessingTasks(marketTaskModalOpen, marketTaskRefreshKey);
  const activeMarketTaskCount = marketTasks.queryFailed || processingTasks.queryFailed ? undefined
    : marketTasks.data && processingTasks.data ? marketTasks.data.unfinished_count + processingTasks.data.unfinished_count : undefined;
  const activeMarketJobTypes = useMemo(() => {
    const types: Record<string, "install" | "update"> = {};
    Object.values(trackedMarketJobs).forEach((job) => {
      if (job.itemId && job.jobType !== "updateAll") {
        types[job.itemId] = job.jobType;
      }
    });
    return types;
  }, [trackedMarketJobs]);
  const isCloudArchiveView = sourceCategory === "cloudArchive";
  const isOfficialView = sourceCategory === "official";
  const { availability: ragAvailability } = useRAGComponent();
  // An empty array is also the initial/loading value, not evidence of an empty library.
  const libraryQueryReady = isOfficialView
    ? officialLoaded && loadedOfficialSort === mineSort
    : loadedTableQuery === tableQueryKey;
  const libraryQueryError = isOfficialView ? officialError : tableError;
  const libraryLoading = isOfficialView
    ? officialLoading || officialSortLoading || (!libraryQueryReady && !libraryQueryError)
    : loading || (!libraryQueryReady && !libraryQueryError && (!isCloudArchiveView || ragAvailability === "ready"));
  const libraryEmptyConfirmed = libraryQueryReady && !libraryLoading && !libraryQueryError;
  const createActionDisabled = ragAvailability === "checking" || ragAvailability === "error";
  const createActionDisabledTooltip = ragAvailability === "checking"
    ? "正在检查本地知识库组件状态"
    : ragAvailability === "error"
      ? "无法确认组件状态，请重试后创建资料库"
      : "请先安装本地知识库组件，并重启本地服务后创建资料库";

  useEffect(() => {
    if (createActionDisabled) createKnowledgeRef.current?.onClose();
  }, [createActionDisabled]);

  useEffect(() => {
    if (
      createActionDisabled ||
      syncCreateVm.cloudConnectionLoading ||
      !isCloudKnowledgeCreateRequest(location.search) ||
      cloudCreateRequestRef.current === location.search
    ) {
      return;
    }

    cloudCreateRequestRef.current = location.search;
    const provider = getCloudKnowledgeCreateProvider(location.search);
    if (provider) {
      syncCreateVm.handleCreateFromCloudDocuments(provider);
    } else {
      createKnowledgeRef.current?.onOpen();
    }
    navigate(
      {
        pathname: location.pathname,
        search: writeKnowledgeListState(clearCloudKnowledgeCreateParams(location.search), {
          view: "mine", source: "cloudArchive", page: 1,
        }),
      },
      { replace: true, state: { ...location.state, knowledgeListScroll: undefined } },
    );
  }, [
    createActionDisabled,
    location.pathname,
    location.search,
    navigate,
    syncCreateVm.cloudConnectionLoading,
    syncCreateVm.handleCreateFromCloudDocuments,
  ]);

  const loadKnowledgeMarket = useCallback(async (showLoading = false) => {
    const requestId = ++marketRequestSeqRef.current;
    if (showLoading) setOfficialLoading(true);
    setOfficialError(false);
    try {
      const [catalog, domainsResponse, installsResponse] = await Promise.all([
        listKnowledgeMarket(),
        listKnowledgeMarketDomains(),
        listKnowledgeMarketInstalls(),
      ]);
      if (requestId !== marketRequestSeqRef.current) return;
      setOfficialItems(
        mergeKnowledgeMarketItems(catalog, installsResponse.items || []),
      );
      setOfficialDomains({
        industry: domainsResponse.domains?.industry || [],
        evaluation: domainsResponse.domains?.evaluation || [],
      });
      setOfficialLoaded(true);
    } catch {
      if (requestId === marketRequestSeqRef.current) setOfficialError(true);
    } finally {
      if (showLoading && requestId === marketRequestSeqRef.current) {
        setOfficialLoading(false);
      }
    }
  }, []);

  const loadCloudCatalog = useCallback(async () => {
    cloudCatalogRequest.current?.abort();
    const controller = new AbortController(); cloudCatalogRequest.current = controller;
    if (!isDesktopRuntime()) return;
    setCloudCatalogLoading(false); setCloudCatalogError(false);
    let businessAvailable = false;
    try {
      const session = await getCloudSession();
      if (controller.signal.aborted) return;
	  businessAvailable = isCloudBusinessAvailable(session);
	  if (!businessAvailable) { setCloudCatalog([]); cloudCatalogAccount.current = ""; return }
      setCloudCatalogLoading(true);
      if (cloudCatalogAccount.current !== session.account_id) { setCloudCatalog([]); cloudDetailRequest.current?.abort() }
      cloudCatalogAccount.current = session.account_id || "";
      const items = await listCloudKnowledgeMarket(controller.signal);
      if (!controller.signal.aborted) setCloudCatalog(items);
    } catch {
      if (!controller.signal.aborted) { setCloudCatalog([]); setCloudCatalogError(businessAvailable) }
    } finally { if (!controller.signal.aborted) { setCloudCatalogLoading(false); setCloudCatalogSettled(true) } }
  }, []);

  useEffect(() => {
    void loadCloudCatalog();
    const changed = () => {
      cloudCatalogRequest.current?.abort();
      cloudDetailRequest.current?.abort();
      setCloudCatalog([]);
      setCloudCatalogLoading(false);
      setCloudCatalogError(false);
      setCloudCatalogSettled(false);
      void loadCloudCatalog();
    };
    const visible = () => { if (document.visibilityState === "visible") void loadCloudCatalog() };
    window.addEventListener(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, changed);
    document.addEventListener("visibilitychange", visible);
    return () => {
      cloudCatalogRequest.current?.abort(); cloudDetailRequest.current?.abort();
      window.removeEventListener(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, changed);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [loadCloudCatalog]);

  const combinedCatalog = useMemo(() => [...officialItems, ...cloudCatalog], [officialItems, cloudCatalog]);
  const combinedDomains = useMemo(() => ({
    industry: [...new Set([...officialDomains.industry, ...cloudCatalog.filter((item) => item.type === "industry").map((item) => item.domain)])],
    evaluation: [...new Set([...officialDomains.evaluation, ...cloudCatalog.filter((item) => item.type === "evaluation").map((item) => item.domain)])],
  }), [officialDomains, cloudCatalog]);

  useEffect(() => {
    void loadKnowledgeMarket(true);
  }, [loadKnowledgeMarket]);

  useEffect(() => {
    void checkEmbeddingReady();

    const onFeaturesChanged = () => {
      void checkEmbeddingReady();
    };
    window.addEventListener(MODEL_FEATURES_CHANGED_EVENT, onFeaturesChanged);
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        void checkEmbeddingReady();
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      embeddingStatusRequestSeq.current += 1;
      window.removeEventListener(
        MODEL_FEATURES_CHANGED_EVENT,
        onFeaturesChanged,
      );
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, []);

  useEffect(() => {
    void getLocalTags();
    return () => { localTagsRequestSeqRef.current += 1; };
  }, [fromPaperReading, mineScene]);

  async function checkEmbeddingReady() {
    const request = ++embeddingStatusRequestSeq.current;
    const indexPromise = axiosInstance
      .get<unknown>(`${BASE_URL}/api/core/model_providers/embedding/index-state`)
      .then((response): EmbeddingIndexState | null => {
        const body = response.data;
        const state = body && typeof body === "object" && "data" in body ? body.data : body;
        return state && typeof state === "object" && "status" in state &&
          typeof state.status === "string" && embeddingIndexStatuses.has(state.status as EmbeddingIndexStatus)
          ? state as EmbeddingIndexState
          : null;
      })
      .catch(() => null);
    const readinessPromise = axiosInstance
      .get<{ data?: EmbeddingReadiness } | EmbeddingReadiness>(
        `${BASE_URL}/api/core/model_providers/models/ready?model_type=embed_main`,
      )
      .catch(() => null);
    const features = await fetchModelFeatures(true).catch(() => null);
    const imageEmbedRequired = features !== null && isImageEmbedRequired(features);
    const multimodalPromise = imageEmbedRequired
      ? axiosInstance
          .get<{ data?: EmbeddingReadiness } | EmbeddingReadiness>(
            `${BASE_URL}/api/core/model_providers/models/ready?model_type=embed_image`,
          )
          .catch(() => null)
      : Promise.resolve(null);
    const [index, readinessResponse, multimodalResponse] = await Promise.all([
      indexPromise,
      readinessPromise,
      multimodalPromise,
    ]);
    if (request !== embeddingStatusRequestSeq.current) return;
    const unwrap = (response: typeof readinessResponse): EmbeddingReadiness | null => {
      if (!response) return null;
      const data = response.data && typeof response.data === "object" && "data" in response.data
        ? (response.data as { data?: EmbeddingReadiness }).data
        : response.data as EmbeddingReadiness;
      return typeof data?.ready === "boolean" ? data : null;
    };
    const readiness = unwrap(readinessResponse);
    const multimodalReadiness = unwrap(multimodalResponse);
    const next: EmbeddingStatusSnapshot = {
      generation: request,
      index,
      readiness,
      // null means unavailable/not applicable and never disables creation by itself.
      multimodalReady: imageEmbedRequired ? multimodalReadiness?.ready ?? null : null,
    };
    const complete = index !== null && readiness !== null &&
      (!imageEmbedRequired || multimodalReadiness !== null);
    setEmbeddingStatus((current) => complete || current === null ? next : current);
  }

  useEffect(() => {
    if (activeView === "mine" && sourceCategory !== "official") {
      getTableData(page, pageSize);
    } else {
      mineTableRequestSeqRef.current += 1;
      setLoading(false);
    }
    return () => {
      mineTableRequestSeqRef.current += 1;
    };
  }, [
    activeView,
    sourceCategory,
    mineSearch,
    mineLocalTag,
    mineSort,
    mineCloudSource,
    fromPaperReading,
    mineScene,
    page,
    pageSize,
  ]);

  const loadCloudSources = useCallback(
    async (
      page = 1,
      pageSize = 10,
      keyword = "",
      selectedSort: KnowledgeMineSort = "all",
      selectedCloudSource: KnowledgeMineCloudSource = "all",
    ) => {
      const requestSeq = mineTableRequestSeqRef.current + 1;
      mineTableRequestSeqRef.current = requestSeq;
      setLoading(true);
      setTableError(false);

      try {
        const orderBy = getKnowledgeMineOrderBy(selectedSort);
        const scanOptions = orderBy
          ? { params: { order_by: orderBy } }
          : undefined;
        const needsClientFilter = selectedCloudSource !== "all";

        const sourceListPromise = (async () => {
          let sourceList: ScanV2Source[] = [];
          let sourceTotal = 0;
          if (needsClientFilter) {
            const scanPageSize = 200;
            let scanPage = 1;
            do {
              const response = await dataSourceScanApi.listSources(
                {
                  page: scanPage,
                  pageSize: scanPageSize,
                  keyword: keyword.trim() || undefined,
                },
                scanOptions,
              );
              const pageItems = (response.data.items || []) as ScanV2Source[];
              sourceList.push(...pageItems);
              sourceTotal = Number(response.data.total || 0);
              if (
                pageItems.length === 0 ||
                sourceList.length >= sourceTotal
              ) {
                break;
              }
              scanPage += 1;
            } while (true);
          } else {
            const response = await dataSourceScanApi.listSources(
              {
                page,
                pageSize,
                keyword: keyword.trim() || undefined,
              },
              scanOptions,
            );
            sourceList = (response.data.items || []) as ScanV2Source[];
            sourceTotal = Number(response.data.total || 0);
          }
          return { sourceList, sourceTotal };
        })();

        const { sourceList, sourceTotal } = await sourceListPromise;
        if (mineTableRequestSeqRef.current !== requestSeq) return;
        const filteredSourceList = sourceList.filter(
          (source) =>
            normalizeDataSourceStatus(source.status) !== "deleted" &&
            (selectedCloudSource === "all" ||
              inferSourceKind(source) === selectedCloudSource),
        );
        const visibleSourceList = needsClientFilter
          ? filteredSourceList.slice((page - 1) * pageSize, page * pageSize)
          : filteredSourceList;
        const filteredTotal = needsClientFilter
          ? filteredSourceList.length
          : sourceTotal;

        if (mineTableRequestSeqRef.current !== requestSeq) return;
        const nextSources = await Promise.all(
          visibleSourceList.map(async (source) => {
            const sourceId = getScanSourceId(source);
            if (!sourceId) {
              return mapScanSourceToDataSource(source, t);
            }
            try {
              const detailResponse = await dataSourceScanApi.getSource({ sourceId });
              const detailSource = {
                ...source,
                ...detailResponse.data.source,
                summary: source.summary,
              } as ScanV2Source;
              const bindings = (detailResponse.data.bindings || []) as ScanV2Binding[];
              return mapScanSourceToDataSource(
                detailSource,
                t,
                undefined,
                getFirstScanBinding(bindings),
                bindings,
              );
            } catch {
              return mapScanSourceToDataSource(source, t);
            }
          }),
        );

        if (mineTableRequestSeqRef.current !== requestSeq) return;
        setCloudSources(nextSources);
        setTotal(filteredTotal);
        const validPage = getKnowledgeListPage(page, pageSize, filteredTotal);
        if (validPage !== page) updateListState({ page: validPage }, true);
        else setLoadedTableQuery(tableQueryKey);
      } catch {
        if (mineTableRequestSeqRef.current !== requestSeq) return;
        setCloudSources([]);
        setTableError(true);
      } finally {
        if (mineTableRequestSeqRef.current === requestSeq) {
          setLoading(false);
        }
      }
    },
    [t, tableQueryKey, updateListState],
  );

  const resolveCloudArchiveDatasetId = useCallback((record: DataSourceItem) => {
    return `${record.datasetId || ""}`.trim();
  }, []);

  const navigateToKnowledgeDetail = useCallback(
    (record: DataSourceItem) => {
      const datasetId = resolveCloudArchiveDatasetId(record);
      if (!datasetId) {
        message.warning(t("knowledge.noData"));
        return;
      }
      openDetail(datasetId);
    },
    [openDetail, resolveCloudArchiveDatasetId, t],
  );

  const handleCloudArchiveEdit = useCallback(
    async (record: DataSourceItem) => {
      if (createActionDisabled) {
        message.warning(createActionDisabledTooltip);
        return;
      }
      const sourceId = `${record.id || ""}`.trim();
      if (!sourceId) {
        message.warning(t("admin.dataSourceDetailNotFound"));
        return;
      }

      try {
        const [detailResponse, summaryResponse] = await Promise.all([
          dataSourceScanApi.getSource({ sourceId }),
          dataSourceScanApi.getSourceSummary({ sourceId }).catch(() => null),
        ]);
        const detailSource = {
          ...record,
          ...detailResponse.data.source,
          summary: summaryResponse?.data,
        } as ScanV2Source;
        const bindings = (detailResponse.data.bindings || []) as ScanV2Binding[];
        const mappedRecord = mapScanSourceToDataSource(
          detailSource,
          t,
          record,
          getFirstScanBinding(bindings),
          bindings,
        );
        syncCreateVm.openEditWizard(mappedRecord);
      } catch {
        // API errors are reported by the shared request interceptor.
      }
    },
    [createActionDisabled, createActionDisabledTooltip, syncCreateVm, t],
  );

  const handleCloudArchiveDelete = useCallback(
    (record: DataSourceItem) => {
      const datasetId = resolveCloudArchiveDatasetId(record);
      if (!datasetId) {
        message.warning(t("knowledge.noData"));
        return;
      }

      const knowledgeName = record.knowledgeBase || record.name || datasetId;
      confirmRef.current?.onOpen({
        id: datasetId,
        title: t("knowledge.deleteTitle", { name: knowledgeName }),
        content: t("knowledge.deleteContent"),
        confirmText: t("knowledge.deleteConfirmText", {
          name: knowledgeName,
        }),
      });
    },
    [resolveCloudArchiveDatasetId, t],
  );

  const cloudSourceColumns = useMemo<ColumnsType<DataSourceItem>>(
    () => [
      {
        title: t("knowledge.knowledgeBaseName"),
        dataIndex: "name",
        key: "name",
        width: 260,
        render: (_value, record) => (
          <div className="data-source-table-name">
            <span className={`data-source-icon data-source-icon-${record.type}`}>
              {sourceTypeOptions.find((item) => item.type === record.type)?.icon}
            </span>
            <div className="data-source-table-copy">
              <Button
                type="link"
                className="data-source-link-button"
                onClick={() => navigateToKnowledgeDetail(record)}
              >
                {record.name}
              </Button>
              <Tooltip title={record.description} placement="topLeft">
                <Text type="secondary" className="data-source-ellipsis" tabIndex={0}>
                  {record.description}
                </Text>
              </Tooltip>
            </div>
          </div>
        ),
      },
      {
        title: t("admin.dataSourceTableType"),
        dataIndex: "type",
        key: "type",
        width: 150,
        render: (type: SourceType) => (
          <Tag className="data-source-type-tag">{getSourceTypeTitle(type, t)}</Tag>
        ),
      },
      {
        title: t("admin.dataSourceTableSyncStrategy"),
        key: "syncMode",
        width: 190,
        render: (_value, record) => (
          <div className="data-source-sync-cell">
            <Text strong>{getSyncModeLabel(record.syncMode, t)}</Text>
            <Text type="secondary">{record.scheduleLabel}</Text>
          </div>
        ),
      },
      {
        title: t("admin.dataSourceTableConnectionStatus"),
        key: "status",
        width: 110,
        render: (_value, record) => {
          const statusMeta = getStatusMeta(record.status, t);
          const connectionMeta = getConnectionMeta(record.connectionState, t);
          return (
            <Space direction="vertical" size={4}>
              <Tag color={statusMeta.color}>{statusMeta.text}</Tag>
              <Tag color={connectionMeta.color}>{connectionMeta.text}</Tag>
            </Space>
          );
        },
      },
      {
        title: t("admin.dataSourceTableLastSync"),
        key: "lastSync",
        width: 180,
        render: (_value, record) => (
          <div className="data-source-sync-cell">
            <Text>{record.lastSync}</Text>
            <Text type="secondary">{record.nextSync}</Text>
          </div>
        ),
      },
      {
        title: t("common.actions"),
        key: "actions",
        width: 140,
        fixed: "right",
        className: "data-source-action-column",
        render: (_value, record) => (
          <Flex gap={10} wrap align="center">
            <Button
              className="link-btn"
              type="link"
              onClick={() => {
                void handleCloudArchiveEdit(record);
              }}
            >
              {t("common.edit")}
            </Button>
            <Button
              className="link-btn"
              type="link"
              danger
              onClick={() => handleCloudArchiveDelete(record)}
            >
              {t("common.delete")}
            </Button>
          </Flex>
        ),
      },
    ],
    [handleCloudArchiveDelete, handleCloudArchiveEdit, navigateToKnowledgeDetail, t],
  );

  const trackMarketJob = useCallback((job: TrackedKnowledgeMarketJob) => {
    setTrackedMarketJobs((current) =>
      current[job.jobId] ? current : { ...current, [job.jobId]: job },
    );
    if (job.itemId) {
      setMarketProgress((current) =>
        job.itemId in current ? current : { ...current, [job.itemId]: 0 },
      );
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let timer: number | undefined;
    const restoreTasks = async () => {
      try {
        const lists = await Promise.all(
          ["install", "update", "update_all"].map((type) =>
            listKnowledgeMarketTasks(`knowledge_market_${type}`, {
              signal: controller.signal,
              silentError: true,
            }),
          ),
        );
        const tasks = await Promise.all(
          getLatestKnowledgeMarketTasks(
            lists.flatMap((list) => list.items || []),
          ).map((task) =>
            getKnowledgeMarketTask(task.job_id, {
              signal: controller.signal,
              silentError: true,
            }).catch(() => null),
          ),
        );
        if (controller.signal.aborted) return;
        tasks.forEach((task) => {
          if (
            !task ||
            finishedMarketJobIds.current.has(task.job_id) ||
            isKnowledgeMarketTaskTerminal({
              jobType: task.job_type,
              jobStatus: task.job_status,
              stage: task.stage,
              overallPercent: task.overall_percent,
              displayState: task.display_state,
              progress: task.progress,
            })
          ) {
            return;
          }
          trackMarketJob({
            jobId: task.job_id,
            itemId: task.market_item_id,
            jobType:
              task.job_type === "knowledge_market_install"
                ? "install"
                : task.job_type === "knowledge_market_update"
                  ? "update"
                  : "updateAll",
            name: task.name || t("knowledge.taskTypeUpdateAll"),
          });
        });
        if (tasks.some((task) => !task)) {
          timer = window.setTimeout(restoreTasks, 2000);
        }
      } catch {
        if (!controller.signal.aborted) {
          timer = window.setTimeout(restoreTasks, 2000);
        }
      }
    };
    void restoreTasks();
    return () => {
      controller.abort();
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [marketTaskRefreshKey, t, trackMarketJob]);

  const handleOfficialInstall = useCallback(
    (item: OfficialKnowledgeBase) => {
      if (createActionDisabled) {
        message.warning(createActionDisabledTooltip);
        return;
      }
      setInstallItem(item);
    },
    [createActionDisabled, createActionDisabledTooltip],
  );
  const closeOfficialInstall = useCallback(() => setInstallItem(undefined), []);
  const submitOfficialInstall = useCallback(
    async (item: OfficialKnowledgeBase, request?: InstallRequest) => {
      const task = request
        ? await installKnowledgeMarketItem(item.id, request, { silentError: true })
        : await installKnowledgeMarketItem(item.id);
      if (task.state === "succeeded") {
        setMarketTaskRevision((value) => value + 1);
        void loadKnowledgeMarket();
        return;
      }
      trackMarketJob({ jobId: task.job_id, itemId: item.id, jobType: "install", name: item.name });
      taskNotification.open({
        ...marketTaskNoticeOptions,
        message: t("knowledge.marketTaskAdded"),
        description: t("knowledge.marketTaskAddedDescription", { name: item.name }),
      });
      void loadKnowledgeMarket();
    },
    [loadKnowledgeMarket, t, taskNotification, trackMarketJob],
  );

  const submitOfficialUpdate = useCallback(
    async (item: OfficialKnowledgeBase, previewDigest?: string) => {
      const task = previewDigest
        ? await updateKnowledgeMarketItem(item.id, previewDigest, { silentError: true })
        : await updateKnowledgeMarketItem(item.id);
      trackMarketJob({ jobId: task.job_id, itemId: item.id, jobType: "update", name: item.name });
      taskNotification.open({
        ...marketTaskNoticeOptions,
        message: t("knowledge.marketTaskAdded"),
        description: t("knowledge.marketUpdateStartedDescription", { name: item.name }),
      });
      void loadKnowledgeMarket();
    },
    [loadKnowledgeMarket, t, taskNotification, trackMarketJob],
  );
  const closeOfficialUpdate = useCallback(() => setUpdateItem(undefined), []);
  const handleOfficialUpdate = useCallback(
    (item: OfficialKnowledgeBase) => {
      if (createActionDisabled) {
        message.warning(createActionDisabledTooltip);
        return;
      }
      if (item.prebuiltInstalled) {
        setUpdateItem(item);
        return;
      }
      void submitOfficialUpdate(item).catch(() => {
        // The shared request interceptor displays the localized error.
      });
    },
    [createActionDisabled, createActionDisabledTooltip, submitOfficialUpdate],
  );

  const handleOfficialOpen = useCallback(
    (item?: OfficialKnowledgeBase) => {
      if (item?.datasetId) {
        openDetail(item.datasetId);
        return;
      }
      updateListState({ view: "mine", source: "official", page: 1 });
    },
    [openDetail, updateListState],
  );

  const handleOfficialQuery = useCallback(
    (item: OfficialKnowledgeBase) => {
      if (item.catalogSource === "cloud") {
        try {
          const url = new URL(item.onlineAccessUrl);
          if (["https:", "http:"].includes(url.protocol) && !url.username && !url.password) {
            if (externalWebURL(url.href)) void openExternalUrl(url.href);
            else window.open(url.href, "_blank", "noopener,noreferrer");
          }
        } catch { message.info(t("knowledge.onlineQueryUnavailable")) }
        return;
      }
      if (!item.onlineAccessUrl) {
        message.info(t("knowledge.onlineQueryUnavailable"));
        return;
      }
      navigate({
        pathname: "/agent/chat/home",
        search: `?officialKnowledge=${encodeURIComponent(item.id)}`,
      });
    },
    [navigate, t],
  );

  const handleOfficialLoadDetail = useCallback(
    async (item: OfficialKnowledgeBase) => {
      cloudDetailRequest.current?.abort();
      if (item.catalogSource === "cloud") {
        const controller = new AbortController(); cloudDetailRequest.current = controller;
        return getCloudKnowledgeMarketDetail(item.catalogKey!, controller.signal);
      }
      try {
        const detail = await getKnowledgeMarketItem(item.id);
        return mergeKnowledgeMarketDetail(item, detail);
      } catch {
        return item;
      }
    },
    [],
  );

  const handleOfficialUninstall = useCallback(
    (item: OfficialKnowledgeBase) => {
      if (!item.datasetId) return;
      Modal.confirm({
        title: t("knowledge.uninstallConfirmTitle", { name: item.name }),
        content: t("knowledge.uninstallConfirmContent"),
        okText: t("knowledge.uninstall"),
        okButtonProps: { danger: true },
        cancelText: t("common.cancel"),
        onOk: async () => {
          await KnowledgeBaseServiceApi().datasetServiceDeleteDataset({
            dataset: item.datasetId,
          });
          trackDeletion(item.datasetId!, item.name);
          message.info(t("knowledge.cleanupAccepted"));
          await loadKnowledgeMarket();
        },
      });
    },
    [loadKnowledgeMarket, t, trackDeletion],
  );

  const loadOfficialDatasetOrder = useCallback(
    async (selectedSort: KnowledgeMineSort) => {
      const requestSeq = officialSortRequestSeqRef.current + 1;
      officialSortRequestSeqRef.current = requestSeq;
      const orderBy = getKnowledgeMineOrderBy(selectedSort);
      setOfficialSortLoading(true);
      try {
        const datasetIds: string[] = [];
        const levels: Record<string, ProcessingLevel> = {};
        const seenPageTokens = new Set<string>();
        let pageToken: string | undefined;
        do {
          const response = await KnowledgeBaseServiceApi().datasetServiceListDatasets(
            {
              pageToken,
              pageSize: 100,
              orderBy,
            },
            { params: { source: "official_installed" } },
          );
          (response.data.datasets || []).forEach((dataset) => {
            if (dataset.dataset_id) {
              datasetIds.push(dataset.dataset_id);
              levels[dataset.dataset_id] = effectiveProcessingLevel((dataset as Dataset & { processing_level?: ProcessingLevel }).processing_level);
            }
          });
          const nextPageToken = response.data.next_page_token || undefined;
          if (!nextPageToken || seenPageTokens.has(nextPageToken)) break;
          seenPageTokens.add(nextPageToken);
          pageToken = nextPageToken;
        } while (pageToken);

        if (officialSortRequestSeqRef.current === requestSeq) {
          setOfficialDatasetOrder(orderBy ? datasetIds : null);
          setOfficialProcessingLevels(levels);
        }
      } catch {
        if (officialSortRequestSeqRef.current === requestSeq) {
          setOfficialDatasetOrder(null);
        }
      } finally {
        if (officialSortRequestSeqRef.current === requestSeq) {
          setOfficialSortLoading(false);
          setLoadedOfficialSort(selectedSort);
        }
      }
    },
    [],
  );

  useEffect(() => {
    if (activeView !== "mine" || sourceCategory !== "official") {
      officialSortRequestSeqRef.current += 1;
      setOfficialSortLoading(false);
      return;
    }
    void loadOfficialDatasetOrder(mineSort);
  }, [activeView, loadOfficialDatasetOrder, mineSort, sourceCategory]);

  const installedOfficialItems = useMemo(() => {
    const items = officialItems.filter(
      (item) => {
        // A failed/processing install can still own a dataset that the user
        // must be able to inspect or uninstall.
        if (!item.datasetId) return false;
        if (
          mineOfficialTag !== ALL_TAGS &&
          !item.tags.includes(mineOfficialTag)
        ) {
          return false;
        }
        const keyword = mineSearch.trim().toLocaleLowerCase();
        return !keyword || [item.name, item.desc, item.domain, ...item.tags]
          .join(" ")
          .toLocaleLowerCase()
          .includes(keyword);
      },
    );
    return sortByDatasetOrder(items, officialDatasetOrder, (item) => item.datasetId);
  }, [mineOfficialTag, mineSearch, officialDatasetOrder, officialItems]);

  const officialFilterTags = useMemo(
    () =>
      Array.from(
        new Set([
          ...officialItems
            .filter((item) => item.installed)
            .flatMap((item) => item.tags),
        ]),
      ).sort((left, right) => left.localeCompare(right, "zh-CN")),
    [officialItems],
  );

  useEffect(() => {
    if (localTagsLoaded && mineLocalTag !== ALL_TAGS && !localTags.includes(mineLocalTag)) {
      updateListState({ tag: ALL_TAGS, ...(sourceCategory === "local" ? { page: 1 } : {}) }, true);
    }
  }, [localTags, localTagsLoaded, mineLocalTag, sourceCategory, updateListState]);

  useEffect(() => {
    if (
      officialLoaded && mineOfficialTag !== ALL_TAGS &&
      !officialFilterTags.includes(mineOfficialTag)
    ) {
      updateListState({ officialTag: ALL_TAGS, ...(sourceCategory === "official" ? { page: 1 } : {}) }, true);
    }
  }, [mineOfficialTag, officialFilterTags, officialLoaded, sourceCategory, updateListState]);

  const handleUpdateAllOfficial = useCallback(async () => {
    if (createActionDisabled) {
      message.warning(createActionDisabledTooltip);
      return;
    }
    try {
      const task = await updateAllKnowledgeMarketItems();
      trackMarketJob({
        jobId: task.job_id,
        itemId: "",
        jobType: "updateAll",
        name: t("knowledge.taskTypeUpdateAll"),
      });
      taskNotification.open({
        ...marketTaskNoticeOptions,
        message: t("knowledge.marketTaskAdded"),
        description: t("knowledge.marketUpdateAllStartedDescription", { count: availableUpdateCount }),
      });
    } catch {
      // The shared request interceptor displays the localized error.
    }
  }, [availableUpdateCount, createActionDisabled, createActionDisabledTooltip, t, taskNotification, trackMarketJob]);

  useEffect(() => {
    const jobs = Object.values(trackedMarketJobs);
    if (jobs.length === 0) return;

    let stopped = false;
    const controller = new AbortController();
    let timer: number | undefined;
    const poll = async () => {
      const taskResults = await Promise.all(
        jobs.map(async (job) => {
          try {
            const detail = await getKnowledgeMarketTask(job.jobId, {
              signal: controller.signal,
              silentError: true,
            });
            return { job, detail };
          } catch {
            return null;
          }
        }),
      );
      if (stopped) return;

      const terminalJobIds = taskResults
        .filter((result) => {
          if (!result) return false;
          return isKnowledgeMarketTaskTerminal(
            {
              jobType: result.job.jobType,
              jobStatus: result.detail.job_status,
              stage: result.detail.stage,
              overallPercent: result.detail.overall_percent,
              displayState: result.detail.display_state,
              progress: result.detail.progress,
            },
          );
        })
        .map((result) => result!.job.jobId);
      setMarketProgress((current) => {
        const next = { ...current };
        taskResults.forEach((result) => {
          if (!result) return;
          const { job, detail } = result;
          const terminal = isKnowledgeMarketTaskTerminal(
            {
              jobType: job.jobType,
              jobStatus: detail.job_status,
              stage: detail.stage,
              overallPercent: detail.overall_percent,
              displayState: detail.display_state,
              progress: detail.progress,
            },
          );
          if (job.itemId) {
            if (terminal) delete next[job.itemId];
            else next[job.itemId] = detail.overall_percent;
          }
        });
        return next;
      });

      taskResults.forEach((result) => {
        if (!result || !terminalJobIds.includes(result.job.jobId)) return;
        if (finishedMarketJobIds.current.has(result.job.jobId)) return;
        finishedMarketJobIds.current.add(result.job.jobId);
        const failed = isKnowledgeMarketTaskFailed({
          jobType: result.job.jobType,
          jobStatus: result.detail.job_status,
          stage: result.detail.stage,
          overallPercent: result.detail.overall_percent,
              displayState: result.detail.display_state,
          progress: result.detail.progress,
        });
        const partiallyFailed = isKnowledgeMarketTaskPartiallyFailed({
          jobType: result.job.jobType,
          jobStatus: result.detail.job_status,
          stage: result.detail.stage,
          overallPercent: result.detail.overall_percent,
              displayState: result.detail.display_state,
          progress: result.detail.progress,
        });
        if (["canceled", "partial_canceled"].includes(result.detail.display_state || "")) {
          taskNotification.open({ ...marketTaskNoticeOptions, message: t("knowledge.taskStopFollowing"), description: result.job.name });
        } else if (partiallyFailed) {
          taskNotification.warning({
            className: marketTaskNoticeOptions.className,
            message: t("knowledge.marketTaskPartiallyFailed", { name: result.job.name }),
          });
        } else if (failed) {
          taskNotification.error({
            className: marketTaskNoticeOptions.className,
            message: t("knowledge.marketTaskFailed", { name: result.job.name }),
          });
        } else {
          const isUpdate = result.job.jobType === "update";
          taskNotification.open({
            ...marketTaskNoticeOptions,
            message: t(isUpdate
              ? "knowledge.marketUpdateCompleted"
              : result.job.jobType === "updateAll"
                ? "knowledge.updateAllChecked"
                : result.detail.index_progress
                  ? "knowledge.marketInstallTextReady"
                  : "knowledge.marketTaskCompleted"),
            description: isUpdate
              ? t("knowledge.marketUpdateCompletedDescription", { name: result.job.name })
              : result.job.name,
            actions: isUpdate ? (
              <Button
                type="link"
                className="knowledge-task-notification-detail"
                onClick={() => {
                  if (result.detail.dataset_id) {
                    openDetail(result.detail.dataset_id);
                  } else {
                    setMarketTaskModalOpen(true);
                  }
                }}
              >
                {t("knowledge.marketUpdateViewDetails")}
              </Button>
            ) : undefined,
          });
        }
      });

      if (terminalJobIds.length > 0) {
        setTrackedMarketJobs((current) => {
          const next = { ...current };
          terminalJobIds.forEach((jobId) => delete next[jobId]);
          return next;
        });
        void loadKnowledgeMarket();
      }
      if (terminalJobIds.length < jobs.length) {
        timer = window.setTimeout(poll, 2000);
      }
    };

    void poll();
    return () => {
      stopped = true;
      controller.abort();
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [loadKnowledgeMarket, openDetail, t, taskNotification, trackedMarketJobs]);

  useEffect(() => {
    if (!officialItems.some((item) => item.active)) return;
    const timer = window.setTimeout(() => {
      void loadKnowledgeMarket();
    }, 2500);
    return () => window.clearTimeout(timer);
  }, [loadKnowledgeMarket, officialItems]);

  const columns: ColumnsType<Dataset> = [
    {
      title: t("knowledge.nameDescription"),
      dataIndex: "display_name",
      render: (name: string, data: Dataset) => {
        return (
          <div className="knowledge-list-name-cell">
            <KnowledgeLibraryLogo scene={data.scene} />
            <span className="knowledge-list-name-copy">
              <Button
                className="knowledge-list-name-button"
                type="link"
                onClick={(event: MouseEvent<HTMLElement>) => {
                  event.stopPropagation();
                  if (data.dataset_id) openDetail(data.dataset_id);
                }}
              >
                <Tooltip title={name}><span>{name}{isPaperLibrary(data.scene) ? " · 论文集" : ""}</span></Tooltip>
              </Button>
              <Tooltip title={data.desc} placement="topLeft">
                <span className="knowledge-list-description">{data.desc || "-"}</span>
              </Tooltip>
            </span>
          </div>
        );
      },
    },
    {
      title: <span>{t("knowledge.processingLevel")} <Tooltip title={t("knowledge.processingLevelHint")}><QuestionCircleOutlined aria-label={t("knowledge.processingLevelHint")} tabIndex={0} /></Tooltip></span>,
      dataIndex: "processing_level",
      width: 170,
      render: (value?: ProcessingLevel) => {
        const level = effectiveProcessingLevel(value);
        return t(`knowledge.processing${level[0].toUpperCase()}${level.slice(1)}`);
      },
    },
    {
      title: t("knowledge.parseSize"),
      dataIndex: "document_size",
      width: 100,
      render: (document_size: string) => {
        return FileUtils.formatFileSize(document_size);
      },
    },
    {
      title: t("knowledge.resourceCountLabel"),
      dataIndex: "document_count",
      width: 180,
      render: (count: number, dataset: Dataset) => isPaperLibrary(dataset.scene)
        ? t('knowledge.paperCollectionCount', { paperCount: dataset.paper_count ?? 0, pdfCount: dataset.pdf_attachment_count ?? 0 })
        : t("knowledge.documentCount", { count: count || 0 }),
    },
    {
      title: t("knowledge.updateDate"),
      dataIndex: "update_time",
      width: 116,
      render: (time: string) => (time ? moment(time).format("YYYY-MM-DD") : "-"),
    },
    {
      title: t("common.actions"),
      key: "action",
      width: 72,
      fixed: "right",
      align: "center",
      render: (data: Dataset) => (
        <KnowledgeLibraryActions
          dataset={data}
          onEdit={() => createUpdateRef.current?.onOpen(data)}
          onAuthorize={runtimeFeatures.hideUserGroupSurfaces ? undefined : () => navigate(`/lib/knowledge/auth/${data.dataset_id}`)}
          onExport={isPaperLibrary(data.scene) ? async (format) => {
            try {
              const library = await loadPaperLibraryForExport(data.dataset_id || "");
              if (!library.papers.length) { message.info("这个论文库还没有可导出的文献"); return; }
              downloadPaperCitations(library, format, data.display_name || "papers");
            } catch (error) {
              message.error(getImportErrorMessage(error, "导出失败，请重试"));
            }
          } : undefined}
          onDelete={() => {
            const knowledgeName = data.display_name || data.dataset_id || "";
            confirmRef.current?.onOpen({
              id: data.dataset_id || "",
              title: t("knowledge.deleteTitle", { name: knowledgeName }),
              content: t("knowledge.deleteContent"),
              confirmText: t("knowledge.deleteConfirmText", { name: knowledgeName }),
            });
          }}
        />
      ),
    },
  ];

  const officialColumns = useMemo<ColumnsType<OfficialKnowledgeBase>>(
    () => [
      {
        title: t("knowledge.nameDescription"),
        dataIndex: "name",
        render: (name, item) => (
          <div className="knowledge-list-name-cell">
            <KnowledgeLibraryLogo scene={`official_${item.type}`} />
            <span className="knowledge-list-name-copy">
              <Button
                className="knowledge-list-name-button"
                type="link"
                onClick={(event) => {
                  event.stopPropagation();
                  handleOfficialOpen(item);
                }}
              >
                <Tooltip title={name}><span>{name}</span></Tooltip>
              </Button>
              {!item.active && item.installState === "failed" && <Tag color="error">{t("knowledge.failed")}</Tag>}
              {!item.active && item.installState === "partial_failed" && <Tag color="warning">{t("knowledge.taskCompletedWithFailures")}</Tag>}
              <Tooltip title={item.desc} placement="topLeft">
                <span className="knowledge-list-description">{item.desc}</span>
              </Tooltip>
            </span>
          </div>
        ),
      },
      {
        title: t("knowledge.source"),
        dataIndex: "source",
        width: 132,
        render: (source: string) => {
          const sourceLabel = source || t("knowledge.officialKnowledge");
          return (
            <Tooltip title={sourceLabel} placement="topLeft">
              <span className="knowledge-list-source is-official">
                <span className="knowledge-list-source-text">{sourceLabel}</span>
              </span>
            </Tooltip>
          );
        },
      },
      {
        title: <span>{t("knowledge.processingLevel")} <Tooltip title={t("knowledge.processingLevelHint")}><QuestionCircleOutlined aria-label={t("knowledge.processingLevelHint")} tabIndex={0} /></Tooltip></span>,
        key: "processing_level",
        width: 170,
        render: (_: unknown, item: OfficialKnowledgeBase) => {
          const level = officialProcessingLevels[item.datasetId || ""];
          return level ? t(`knowledge.processing${level[0].toUpperCase()}${level.slice(1)}`) : "—";
        },
      },
      {
        title: t("knowledge.domainFilter"),
        dataIndex: "domain",
        width: 110,
      },
      {
        title: t("knowledge.updateDate"),
        dataIndex: "updated",
        width: 116,
      },
      {
        title: t("common.actions"),
        key: "actions",
        width: 220,
        fixed: "right",
        render: (_, item) => (
          <Flex gap={10} align="center">
            {item.onlineAccessUrl ? (
              <Button
                className="link-btn"
                type="link"
                onClick={(event) => {
                  event.stopPropagation();
                  handleOfficialQuery(item);
                }}
              >
                {t("knowledge.onlineQuery")}
              </Button>
            ) : null}
            <Button
              className="link-btn"
              type="link"
              loading={item.active || marketProgress[item.id] !== undefined}
              disabled={item.active || marketProgress[item.id] !== undefined}
              onClick={(event) => {
                event.stopPropagation();
                handleOfficialUpdate(item);
              }}
            >
              {t("knowledge.checkForUpdates")}
            </Button>
            <Button
              className="link-btn"
              type="link"
              danger
              disabled={item.active || marketProgress[item.id] !== undefined}
              onClick={(event) => {
                event.stopPropagation();
                handleOfficialUninstall(item);
              }}
            >
              {t("knowledge.uninstall")}
            </Button>
          </Flex>
        ),
      },
    ],
    [
      handleOfficialOpen,
      handleOfficialQuery,
      handleOfficialUninstall,
      handleOfficialUpdate,
      marketProgress,
      officialProcessingLevels,
      t,
    ],
  );

  async function getLocalTags() {
    setLocalTagsLoaded(false);
    const requestSeq = localTagsRequestSeqRef.current + 1;
    localTagsRequestSeqRef.current = requestSeq;
    const nextTags = new Set<string>();
    const seenPageTokens = new Set<string>();
    let pageToken: string | undefined;

    try {
      do {
        const response = await KnowledgeBaseServiceApi().datasetServiceListDatasets(
          { pageToken, pageSize: 100, scene: mineScene || undefined },
          { params: { source: fromPaperReading ? undefined : "manual" } },
        );
        if (localTagsRequestSeqRef.current !== requestSeq) return;
        (response.data.datasets || []).forEach((dataset) => {
          (dataset.tags || []).forEach((tag) => {
            if (tag && tag !== ALL_TAGS) nextTags.add(tag);
          });
        });
        const nextPageToken = response.data.next_page_token || undefined;
        if (!nextPageToken || seenPageTokens.has(nextPageToken)) break;
        seenPageTokens.add(nextPageToken);
        pageToken = nextPageToken;
      } while (pageToken);

      if (localTagsRequestSeqRef.current === requestSeq) {
        setLocalTags(
          Array.from(nextTags).sort((left, right) =>
            left.localeCompare(right, "zh-CN"),
          ),
        );
        setLocalTagsLoaded(true);
      }
    } catch {
      // A failed catalog refresh must not invalidate the selected filter.
    }
  }

  const handleSuccess = (
    data: Dataset[],
    total: number,
    currentPage: number,
    currentPageSize: number,
  ) => {
    setDataSource(data);
    setTotal(total);
    const validPage = getKnowledgeListPage(currentPage, currentPageSize, total);
    if (validPage !== currentPage) updateListState({ page: validPage }, true);
    else setLoadedTableQuery(tableQueryKey);
  };

  const initData = () => {
    setDataSource([]);
    setCloudSources([]);
    setTotal(0);
    setTableError(false);
  };

  function getTableData(currentPage = page, currentPageSize = pageSize) {
    if (sourceCategory === "official") {
      setLoading(false);
      return;
    }

    if (sourceCategory === "cloudArchive") {
      void loadCloudSources(
        currentPage,
        currentPageSize,
        mineSearch,
        mineSort,
        mineCloudSource,
      );
      return;
    }

    const requestSeq = mineTableRequestSeqRef.current + 1;
    mineTableRequestSeqRef.current = requestSeq;
    const pageToken = UIUtils.generatePageToken({
      page: currentPage - 1,
      pageSize: currentPageSize,
      total: pagination.total || 0,
    });

    setLoading(true);
    setTableError(false);

    KnowledgeBaseServiceApi()
      .datasetServiceListDatasets({
        pageToken,
        pageSize: currentPageSize,
        orderBy: getKnowledgeMineOrderBy(mineSort),
        keyword: mineSearch.trim() || undefined,
        tags: mineLocalTag !== ALL_TAGS ? [mineLocalTag] : [],
        scene: mineScene || undefined,
      }, {
        params: { source: fromPaperReading ? undefined : "manual" },
      })
      .then((res) => {
        if (mineTableRequestSeqRef.current !== requestSeq) return;
        handleSuccess(
          (res.data.datasets as unknown as Dataset[]) || [],
          res.data.total_size || 0,
          currentPage,
          currentPageSize,
        );
      })
      .catch(() => {
        if (mineTableRequestSeqRef.current !== requestSeq) return;
        setDataSource([]);
        setTableError(true);
      })
      .finally(() => {
        if (mineTableRequestSeqRef.current === requestSeq) {
          setLoading(false);
        }
      });
  }

  function onDelete(id: string) {
    KnowledgeBaseServiceApi()
      .datasetServiceDeleteDataset({ dataset: id })
      .then((response) => {
        trackDeletion(id, dataSource.find((item) => item.dataset_id === id)?.display_name || t("layout.knowledgeBase"));
        const item = (response.data as { items?: { cleanup_status?: string; error?: unknown }[] })?.items?.[0];
        if (item?.cleanup_status === "failed" || item?.error) message.error(t("knowledge.cleanupFailed"));
        else message.info(t("knowledge.cleanupAccepted"));
        void getLocalTags();
        getTableData();
      });
  }

  async function onUpdate(
    data: Dataset & { processing_level?: ProcessingLevel },
  ): Promise<CoreDataset | void> {
    if (!data.dataset_id && createActionDisabled) return;
    setLoading(true);
    try {
      if (data.dataset_id) {
        const dataset = data;
        return KnowledgeBaseServiceApi()
          .datasetServiceUpdateDataset({
            dataset: data.dataset_id,
            dataset2: dataset,
          })
          .then((response) => {
            const errors = response.data.operation_result?.items?.flatMap(item => item.error ? [item.error.message] : []) || [];
            if (errors.length) message.warning(`配置已保存，但后续同步失败：${errors.join("；")}`);
            else message.success(t("knowledge.editSuccess"));
            void getLocalTags();
            getTableData();
          });
      }
      return KnowledgeBaseServiceApi()
        .datasetServiceCreateDataset({
          dataset: data,
        })
        .then((response) => {
          void getLocalTags();
          getTableData();
          return response.data;
        });
    } finally {
      setLoading(false);
    }
  }
  function onTableChange(newPagination: TablePaginationConfig) {
    updateListState({
      page: newPagination.pageSize !== pageSize ? 1 : newPagination.current || 1,
      pageSize: newPagination.pageSize || pageSize,
    });
  }

  const backgroundTasksButton = (
    <Button
      className="knowledge-background-tasks-button"
      icon={<HistoryOutlined />}
      aria-label={activeMarketTaskCount === undefined ? t("knowledge.backgroundTasks") : t("knowledge.backgroundTasksCount", {
        count: activeMarketTaskCount,
      })}
      aria-haspopup="dialog"
      aria-expanded={marketTaskModalOpen}
      onClick={() => setMarketTaskModalOpen(true)}
    >
      {t("knowledge.backgroundTasks")}
      {activeMarketTaskCount !== undefined && activeMarketTaskCount > 0 ? (
        <Badge
          className="knowledge-task-count"
          count={activeMarketTaskCount}
          overflowCount={Infinity}
          size="small"
        />
      ) : null}
    </Button>
  );
  const createKnowledgeButton = (
    <Tooltip title={createActionDisabled ? createActionDisabledTooltip : undefined}>
      <span>
        <Button
          type="primary"
          icon={<PlusOutlined />}
          disabled={createActionDisabled}
          onClick={() => { if (!createActionDisabled) createKnowledgeRef.current?.onOpen(); }}
        >
          {t("knowledge.createKnowledgeBase")}
        </Button>
      </span>
    </Tooltip>
  );

  const modelSettingsLink = isAdmin ? (
    <a href={modelSettingsPath} style={{ marginLeft: 8, fontWeight: 500 }} onClick={(event) => {
      event.preventDefault();
      navigate(modelSettingsPath);
    }}>
      {t("knowledge.goToDefaultEmbeddingConfig")}
    </a>
  ) : null;
  const showEmbeddingNotice = indexNotice
    ? activeView === "mine" && indexNotice.key !== dismissedIndexNotice
    : embeddingNotice?.kind === "model_unavailable";
  const embeddingReadinessMessage = t(isAdmin ? "knowledge.embeddingNotReadyBannerAdmin" : "knowledge.embeddingNotReadyBanner");

  return (
    <div className="knowledge-list-page" ref={rootRef}>
      {taskNotificationHolder}
      <div className="knowledge-page-header">
        <div className="knowledge-page-heading">
          {new URLSearchParams(location.search).get("from") === "settings-knowledge" ? (
            <Button
              className="knowledge-settings-return"
              icon={<ArrowLeftOutlined />}
              onClick={() => navigate("/settings?section=knowledge")}
              type="text"
            >
              {t("knowledge.backToKnowledgeSettings")}
            </Button>
          ) : null}
          {fromPaperReading ? (
            <Button className="knowledge-settings-return" icon={<ArrowLeftOutlined aria-hidden />} type="text"
              onClick={() => navigate(`/agent/chat/home?showcase_entry=${readingEntryType}`)}>
              {t("showcase.backToHome")}
            </Button>
          ) : null}
          <h1>{t(activeView === "square" ? "knowledge.knowledgeSquare" : fromPaperReading && paperReading ? "showcase.paperReadingTitle" : "layout.knowledgeBase")}</h1>
          <p>{t(activeView === "square" ? "knowledge.knowledgeSquareDescription" : fromPaperReading && paperReading ? "showcase.paperReadingDescription" : "knowledge.pageDescription")}</p>
        </div>
        {!fromPaperReading && <Button className={`knowledge-square-entry${activeView === "square" ? " is-return" : ""}`} icon={activeView === "square" ? <ArrowLeftOutlined /> : <ArrowUpOutlined rotate={45} />} iconPosition={activeView === "square" ? "start" : "end"}
          onClick={() => { setMineFilterOpen(false); updateListState({ view: activeView === "square" ? "mine" : "square" }); }}>
          {activeView !== "square" && <svg className="knowledge-square-mark" width="18" height="18" viewBox="0 0 18 18" fill="currentColor" aria-hidden="true">
            <rect x="1" y="1" width="6.5" height="6.5" rx="1.5" /><rect x="10.5" y="1" width="6.5" height="6.5" rx="1.5" opacity=".6" />
            <rect x="1" y="10.5" width="6.5" height="6.5" rx="1.5" opacity=".6" /><rect x="10.5" y="10.5" width="6.5" height="6.5" rx="1.5" />
          </svg>}
          {t(activeView === "square" ? "knowledge.backToLibrary" : "knowledge.knowledgeSquare")}
        </Button>}

      </div>

      {(showEmbeddingNotice || multimodalEmbeddingReady === false) && <div className="knowledge-retrieval-status">
      {showEmbeddingNotice ? (
        <Alert
          key={indexNotice?.key ?? "model_unavailable"}
          role={indexNotice ? "status" : "alert"}
          aria-label={indexNotice ? t("knowledge.embeddingIndexStateTitle") : undefined}
          banner={!indexNotice}
          className="knowledge-embedding-warning"
          showIcon
          type={!indexNotice?.showModelWarning && (indexNotice?.phase === "rebuilding" || indexNotice?.phase === "clearing") ? "info" : "warning"}
          closable={indexNotice ? { closeIcon: true, "aria-label": t("common.close") } : false}
          onClose={indexNotice ? () => setDismissedIndexNotice(indexNotice.key) : undefined}
          message={indexNotice ? (
            <span>
              <strong>{t("knowledge.embeddingIndexStateTitle")}</strong>
              {embeddingIndexState?.model_name ? ` · ${t("knowledge.embeddingIndexModel", {
                provider: embeddingIndexState.provider_name || t("knowledge.unknown"),
                model: embeddingIndexState.model_name,
              })}` : null}
            </span>
          ) : (
            <span>
              {embeddingReadinessMessage}
              {modelSettingsLink}
            </span>
          )}
          description={indexNotice ? (
            <>
              <div>{t(indexNoticeDescriptions[indexNotice.phase], { count: embeddingIndexState?.pending_knowledge_bases ?? 0 })}</div>
              {indexNotice.showModelWarning ? <div>{embeddingReadinessMessage}</div> : null}
              {isAdmin && (indexNotice.phase === "legacy_unknown" || indexNotice.phase === "cleanup_failed") ? (
                <div>{embeddingOfflineMaintenanceInstructions(t)}</div>
              ) : null}
            </>
          ) : undefined}
          action={indexNotice ? modelSettingsLink : undefined}
        />
      ) : null}
      {multimodalEmbeddingReady === false ? (
        <Alert
          banner
          className="knowledge-embedding-warning"
          message={
            isAdmin ? (
              <span>
                {t("knowledge.multimodalEmbeddingNotReadyBannerAdmin")}
                <a
                  href={modelSettingsPath}
                  style={{ marginLeft: 8, fontWeight: 500 }}
                  onClick={(e: MouseEvent<HTMLAnchorElement>) => {
                    e.preventDefault();
                    navigate(modelSettingsPath);
                  }}
                >
                  {t("knowledge.goToConfig")}
                </a>
              </span>
            ) : (
              t("knowledge.multimodalEmbeddingNotReadyBanner")
            )
          }
          showIcon
          type="warning"
        />
      ) : null}

      </div>}

      <DatasetDeletionProgressList deletions={deletions} onDismiss={dismissDeletion} />

      {activeView === "square" ? (
        <>
        <div className="knowledge-square-actions">{backgroundTasksButton}</div>
        {officialError ? <Alert type="error" showIcon message={t("admin.memoryResourceLocalLoadFailed")} action={<Button onClick={() => void loadKnowledgeMarket(true)}>{t("common.retry")}</Button>} /> : null}
        {cloudCatalogError ? <Alert type="error" showIcon message={t("admin.memoryCloudLoadFailed")} action={<Button onClick={() => void loadCloudCatalog()}>{t("common.retry")}</Button>} /> : null}
        {cloudCatalogLoading ? <div role="status">{t("admin.memoryCloudLoading")}</div> : null}
        <KnowledgeSquare
          filters={listState}
          onFiltersChange={updateListState}
          items={combinedCatalog}
          domains={combinedDomains}
          loading={officialLoading}
          progressByItem={marketProgress}
          activeJobTypeByItem={activeMarketJobTypes}
          onInstall={handleOfficialInstall}
          onUpdate={handleOfficialUpdate}
          onOpen={handleOfficialOpen}
          onQuery={handleOfficialQuery}
          onLoadDetail={handleOfficialLoadDetail}
          actionDisabled={createActionDisabled}
          actionDisabledReason={createActionDisabledTooltip}
        />
        </>
      ) : (
        <div className="knowledge-mine-view">
          <div className="knowledge-source-tabs-row">
            {!fromPaperReading ? <div className="knowledge-source-tabs" role="tablist" aria-label={t("knowledge.sourceCategory")}>
              {([
                ["local", t("knowledge.localUpload")],
                ["cloudArchive", t("knowledge.cloudArchiveCreated")],
                ["official", t("knowledge.installedOfficialKnowledge")],
              ] as Array<[SourceCategory, string]>).map(([value, label]) => (
                <button
                  key={value}
                  type="button"
                  role="tab"
                  className={sourceCategory === value ? "is-active" : ""}
                  aria-selected={sourceCategory === value}
                  aria-disabled={value === "cloudArchive" && createActionDisabled}
                  disabled={value === "cloudArchive" && createActionDisabled}
                  title={value === "cloudArchive" && createActionDisabled
                    ? createActionDisabledTooltip
                    : undefined}
                  onClick={() => {
                    setMineFilterOpen(false);
                    if (value === sourceCategory) return;
                    if (value !== "official") initData();
                    updateListState({ source: value, page: 1, pageSize: value === "official" ? pageSize : 10 });
                  }}
                >
                  {label}
                </button>
              ))}
            </div> : <strong>{t(paperReading ? "showcase.choosePaperLibrary" : "chat.selectKnowledgeBase")}</strong>}
            <div className="knowledge-source-actions" role="group" aria-label={t("knowledge.libraryActions")}>
              <TextIndexManager autoOpen={entryParams.get("index_management") === "open"} onAutoOpen={consumeIndexManagementEntry} />
              {backgroundTasksButton}
              {createKnowledgeButton}
            </div>
          </div>

          <div
            className={`knowledge-mine-toolbar ${isOfficialView ? "has-update-all" : ""}`}
          >
            <Input.Search
              allowClear
              prefix={<SearchOutlined />}
              value={mineSearch}
              placeholder={
                isCloudArchiveView
                  ? t("admin.dataSourceAssetSearchPlaceholder")
                  : t("knowledge.squareSearchPlaceholder")
              }
              onFocus={() => setMineFilterOpen(false)}
              onChange={(event: ChangeEvent<HTMLInputElement>) =>
                updateListState({ keyword: event.target.value, page: 1 })
              }
            />
            {isOfficialView ? (
              <Button
                type="primary"
                disabled={
                  createActionDisabled ||
                  availableUpdateCount === 0 ||
                  Object.values(trackedMarketJobs).some(
                    (job) => job.jobType === "updateAll",
                  )
                }
                onClick={handleUpdateAllOfficial}
              >
                {availableUpdateCount > 0
                  ? t("knowledge.updateAllWithCount", { count: availableUpdateCount })
                  : t("knowledge.updateAll")}
              </Button>
            ) : null}
            <KnowledgeMineFilterPopover
              t={t}
              tags={isOfficialView ? officialFilterTags : localTags}
              primaryFilter={isCloudArchiveView ? "cloudSource" : "tags"}
              open={mineFilterOpen}
              selectedTag={
                isOfficialView ? mineOfficialTag : mineLocalTag
              }
              selectedSort={mineSort}
              selectedCloudSource={mineCloudSource}
              sceneOptions={!isCloudArchiveView && !isOfficialView ? sceneOptions : undefined}
              selectedScene={mineScene}
              sceneStatus={sceneStatus}
              onSceneChange={(scene) => updateListState({ scene, page: 1 })}
              onRetryScenes={() => setSceneAttempt((attempt) => attempt + 1)}
              onOpenChange={setMineFilterOpen}
              onTagChange={(tag) => {
                updateListState(isOfficialView ? { officialTag: tag, page: 1 } : { tag, page: 1 });
              }}
              onSortChange={(sort) => updateListState({ sort, page: 1 })}
              onCloudSourceChange={(cloudSource) => updateListState({ cloudSource, page: 1 })}
            />
            <Button
              onClick={() => {
                if (sourceCategory !== "local") initData();
                updateListState({
                  keyword: "", tag: ALL_TAGS, officialTag: ALL_TAGS, sort: "all",
                  cloudSource: "all", source: "local", scene: "", page: 1,
                });
                setMineFilterOpen(false);
              }}
            >
              {t("common.reset")}
            </Button>
          </div>

          {tableError && !isOfficialView ? (
            <Alert type="error" showIcon message={t("common.requestFailed")}
              action={<Button onClick={() => getTableData()}>{t("common.retry")}</Button>} />
          ) : null}
          {officialError && isOfficialView ? (
            <Alert type="error" showIcon message={t("admin.memoryResourceLocalLoadFailed")}
              action={<Button onClick={() => void loadKnowledgeMarket(true)}>{t("common.retry")}</Button>} />
          ) : null}
          <ListPageTable
            rootClassName={`knowledge-mine-table ${isCloudArchiveView ? "data-source-asset-table" : ""} ${libraryEmptyConfirmed && !(isCloudArchiveView ? cloudSources : isOfficialView ? installedOfficialItems : dataSource).length ? "is-empty" : ""}`}
            rowKey={isCloudArchiveView || isOfficialView ? "id" : "dataset_id"}
            columns={
              (isCloudArchiveView
                ? cloudSourceColumns
                : isOfficialView
                  ? officialColumns
                  : columns) as ColumnsType<any>
            }
            loading={libraryLoading}
            locale={{ emptyText: !libraryEmptyConfirmed ? null : paperReading
              ? t(mineSearch.trim() || mineLocalTag !== ALL_TAGS ? "showcase.noMatchingPaperLibraries" : "showcase.noPaperLibraries")
              : <div className="knowledge-library-empty">
                  <span className="knowledge-library-empty-icon" aria-hidden>{isOfficialView ? <AppstoreOutlined /> : isCloudArchiveView ? <CloudOutlined /> : <DatabaseOutlined />}</span>
                  <h2>{t(mineSearch.trim() ? "knowledge.emptySearchTitle" : isOfficialView ? "knowledge.emptyOfficialTitle" : isCloudArchiveView ? "knowledge.emptyCloudTitle" : "knowledge.emptyLocalTitle")}</h2>
                  <p>{t(isOfficialView ? "knowledge.emptyOfficialDescription" : isCloudArchiveView ? "knowledge.emptyCloudDescription" : "knowledge.emptyLocalDescription")}</p>
                  <Button type="primary" icon={isOfficialView ? <ArrowUpOutlined rotate={45} /> : <PlusOutlined />} disabled={!isOfficialView && createActionDisabled}
                    onClick={() => {
                      if (isOfficialView) updateListState({ view: "square" });
                      else createKnowledgeRef.current?.onOpen(isCloudArchiveView ? "cloud" : "direct");
                    }}>{t(isOfficialView ? "knowledge.openKnowledgeSquare" : isCloudArchiveView ? "knowledge.addCloudSync" : "knowledge.createKnowledgeBase")}</Button>
                </div> }}
            dataSource={
              isCloudArchiveView
                ? cloudSources
                : isOfficialView
                  ? installedOfficialItems
                  : dataSource
            }
            expandable={{ showExpandColumn: false }}
            pagination={
              isOfficialView
                ? false
                : {
                    ...pagination,
                    showSizeChanger: true,
                    showTotal: (total: number) => t("common.totalItems", { total }),
                  }
            }
            onChange={isOfficialView ? undefined : onTableChange}
            onRow={(record: any) => ({
              onClick: () => {
                if (isOfficialView) {
                  handleOfficialOpen(record as OfficialKnowledgeBase);
                  return;
                }
                if (!isCloudArchiveView && "dataset_id" in record && record.dataset_id) {
                  openDetail(record.dataset_id);
                }
              },
            })}
            scroll={(isCloudArchiveView ? cloudSources : isOfficialView ? installedOfficialItems : dataSource).length ? { x: isCloudArchiveView ? 1240 : isOfficialView ? 1080 : 960 } : undefined}
          />
        </div>
      )}

      <TypedConfirmModal ref={confirmRef} onClick={onDelete} />

      <CreateUpdateModal
        ref={createUpdateRef}
        onUpdate={onUpdate}
        embeddingReady={
          embeddingReady === false || multimodalEmbeddingReady === false
            ? false
            : embeddingReady
        }
      />
      <CreateKnowledgeBaseModal
        ref={createKnowledgeRef}
        syncCreateVm={syncCreateVm}
        embeddingReady={embeddingReady === false || multimodalEmbeddingReady === false ? false : embeddingReady}
        onCreate={onUpdate}
      />
      <SyncKnowledgeBaseCreationFlow vm={syncCreateVm} hideProviderModal />
      {installItem && <KnowledgeMarketInstallModal key={installItem.id} item={installItem}
        onClose={closeOfficialInstall} onInstall={submitOfficialInstall} />}
      {updateItem && <KnowledgeMarketUpdateModal key={updateItem.id} item={updateItem}
        onClose={closeOfficialUpdate} onUpdate={submitOfficialUpdate} />}
      <KnowledgeMarketTaskModal
        open={marketTaskModalOpen}
        query={marketTasks}
        processingQuery={processingTasks}
        onClose={() => setMarketTaskModalOpen(false)}
        onTasksChanged={(retriedTask) => {
          if (retriedTask) {
            taskNotification.open({
              ...marketTaskNoticeOptions,
              message: t("knowledge.marketTaskAdded"),
              description: t(retriedTask.index ? "knowledge.marketIndexRetryStarted" : "knowledge.marketRetryStartedDescription", { name: retriedTask.name }),
            });
          }
          finishedMarketJobIds.current.clear();
          setMarketTaskRevision((value) => value + 1);
          void loadKnowledgeMarket();
        }}
      />
    </div>
  );
};

export default KnowledgePage;
