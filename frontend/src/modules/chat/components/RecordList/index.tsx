import { TASKS_REMOVED_EVENT, WORKFLOW_TASKS_CHANGED } from '@/modules/taskCenter/events';
import { getLocalizedErrorMessage } from "@/components/request";
import { AGENTS } from "@/modules/agentIntegration/catalog";
import { executorIntegrationPolicies } from "@/runtime/desktopBridge";
import {
  DndContext, PointerSensor, KeyboardSensor, closestCenter, pointerWithin, useSensor, useSensors,
  type DragEndEvent, type DragStartEvent, type DragOverEvent, type DragMoveEvent, type CollisionDetection,
} from "@dnd-kit/core";
import { SortableContext, sortableKeyboardCoordinates, verticalListSortingStrategy } from "@dnd-kit/sortable";
import SortableConversationRow from "./SortableConversationRow";
import ScopedConversationList from "./ScopedConversationList";
import { conversationMenuClassName, useConversationMenuDismissal } from "../useConversationMenuDismissal";
import { conversationDropPlacement, moveConversationItems, type ConversationPlacement } from "./conversationReorder";
import ConversationRunningIndicator from "./ConversationRunningIndicator";
import { useConversationRunningStore } from "@/modules/chat/store/conversationRunning";
import { applyConversationOrder, isConversationPinned, sortConversationHistory, type SidebarConversation } from "./conversationHistory";
import { readConversationAgentProfile } from "@/modules/chat/constants/agentProfile";
import { readConversationSelection } from "./conversationSelection";
import {
  CloudDownloadOutlined,
  DeleteOutlined,
  EditOutlined,
  DownOutlined,
  FilterOutlined,
  FolderOutlined,
  InboxOutlined,
  FilePdfOutlined,
  ApiOutlined,
  MoreOutlined,
  PushpinFilled,
  PushpinOutlined,
  ReadOutlined,
  RightOutlined,
} from "@ant-design/icons";
import classnames from "classnames";
import {
  Button,
  Checkbox,
  Col,
  Dropdown,
  Input,
  message,
  Modal,
  Popover,
  Row,
  Spin,
  Tooltip,
} from "antd";
import type { MenuProps } from "antd";
import { Conversation } from "@/api/generated/chatbot-client";
import {
  Configuration as CoreConfiguration,
  ConversationsApiFactory,
  DefaultApiFactory,
} from "@/api/generated/core-client";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useId,
  forwardRef,
  useImperativeHandle,
} from "react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import InfiniteScroll from "react-infinite-scroll-component";
import { axiosInstance, BASE_URL } from "@/components/request";
import { useChatThinkStore } from "@/modules/chat/store/chatThink";
import { useChatNewMessageStore } from "@/modules/chat/store/chatNewMessage";

import dayjs from "dayjs";

import {
  ChatServiceApi,
  ConversationSettingsApi,
} from "@/modules/chat/utils/request";
import {
  bumpConversationToTop,
  emitConversationListRefresh,
} from "@/modules/chat/utils/conversationActivity";
import {
  CHAT_CONVERSATION_ACTIVITY_EVENT,
  CHAT_CONVERSATION_FILTER_EVENT,
  readChatConversationFilters,
  rememberConversationSources,
  selectChatConversationSources,
  type ChatConversationActivityDetail,
  type ChatConversationFilters,
} from "@/modules/chat/constants/chat";
import "./index.scss";
import { downloadStream } from "@/modules/chat/utils/download";
import ArchiveConversationModal from "../ArchiveConversationModal";
import { showBatchArchiveFeedback } from "../BatchArchiveFeedback";
import ConversationTrashConfirmContent from "../ConversationTrashConfirmContent";
import { unarchiveConversation } from "@/modules/settings/recoveryApi";
import {
  CONVERSATION_GROUPS_CHANGED_EVENT,
  emitConversationGroupsChanged,
  assignConversation,
} from "@/modules/chat/conversationOrganizer/api";
import { CONVERSATION_DRAG, readConversationDrag, startConversationDrag } from "@/modules/chat/conversationOrganizer/drag";
import { removeConversation } from "@/modules/chat/conversationOrganizer/api";
import { conversationGroupSubmenu } from "@/modules/chat/conversationOrganizer/ConversationGroupPicker";
import ConversationTitleEditor from "../ConversationTitleEditor";
import ConversationPreview from "../ConversationPreview";
import { CONVERSATION_TITLE_CHANGED_EVENT, type ConversationTitleChangedDetail } from "../../constants/chat";
import ConversationMembershipModal from "@/modules/chat/conversationOrganizer/ConversationMembershipModal";
import ConversationGroups from "@/modules/chat/conversationOrganizer/ConversationGroups";
import type { GroupBatchSelection } from "@/modules/chat/conversationOrganizer/SidebarGroups";
import { getRecoveryArchivePath } from "@/modules/settings/recoveryRoute";
import {
  getConversationRelation,
  isChildConversation,
} from "@/modules/chat/utils/conversationRelation";

const EXPORT_FILE_TYPE_XLSX = "EXPORT_FILE_TYPE_XLSX";
const SIDEBAR_SEARCH_DEBOUNCE_MS = 300;
const conversationsClient = ConversationsApiFactory(
  new CoreConfiguration({ basePath: BASE_URL }),
  BASE_URL,
  axiosInstance,
);
const defaultCoreClient = DefaultApiFactory(
  new CoreConfiguration({ basePath: BASE_URL }),
  BASE_URL,
  axiosInstance,
);

function getExportFileId(uri?: string) {
  if (!uri) return "";
  const matched = uri.match(/\/conversation:export\/files\/([^/?#]+)/);
  return matched?.[1] ?? "";
}

function getDownloadFileName(contentDisposition?: string) {
  if (!contentDisposition) return "conversations-export";
  const utf8Matched = contentDisposition.match(/filename\*=UTF-8''([^;]+)/i);
  if (utf8Matched?.[1]) {
    return decodeURIComponent(utf8Matched[1]);
  }
  const matched = contentDisposition.match(/filename="?([^"]+)"?/i);
  return matched?.[1] ?? "conversations-export";
}

interface IRecordList {
  currentSessionId: string;
  onSelected: (props: Conversation) => void;
  onRemove: (props: Pick<Conversation, "conversation_id">) => void;
  compact?: boolean;
  hideHeader?: boolean;
  hideSearch?: boolean;
  showBatchActions?: boolean;
  searchText?: string;
  title?: string;
  groupSection?: (batchSelection: GroupBatchSelection | undefined, filters: string[], assistants?: string) => React.ReactNode;
}

export interface RecordListImperativeProps {
  refresh: () => void;
}

const { Search } = Input;

type SidebarConversationNode = {
  conversation: SidebarConversation;
  children: SidebarConversation[];
  isPlaceholderParent?: boolean;
};

const RecordList = forwardRef<RecordListImperativeProps, IRecordList>(
  (props, ref) => {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const [modal, modalContextHolder] = Modal.useModal();
    const {
      currentSessionId,
      onSelected,
      onRemove,
      compact = false,
      hideHeader = false,
      hideSearch = false,
      showBatchActions = !compact,
      searchText,
      title,
      groupSection,
    } = props;
    const [historyList, setHistoryList] = useState<SidebarConversation[]>([]);
    const [renamingId, setRenamingId] = useState<string | null>(null);
    const [openMenuId, setOpenMenuId] = useState<string | null>(null);
    useConversationMenuDismissal(openMenuId, setOpenMenuId);
    const [movingConversation, setMovingConversation] = useState<SidebarConversation | null>(null);
    const statusWatcherId = useId();
    useEffect(() => {
      useConversationRunningStore.getState().watch(statusWatcherId, historyList.flatMap((item) => [
        item.conversation_id || "", getConversationRelation(item)?.parentConversationId || "",
      ]));
    }, [historyList, statusWatcherId]);
    useEffect(() => () => useConversationRunningStore.getState().unwatch(statusWatcherId), [statusWatcherId]);
    const [keyword, setKeyword] = useState(searchText?.trim() ?? "");
    const [pageToken, setPageToken] = useState("");
    const [historyRevision, setHistoryRevision] = useState(0);
    const [checkedList, setCheckedListState] = useState<string[]>([]);
    const checkedListRef = useRef(checkedList);
    const setCheckedList = useCallback((next: string[] | ((previous: string[]) => string[])) => {
      const ids = typeof next === "function" ? next(checkedListRef.current) : next;
      checkedListRef.current = ids;
      setCheckedListState(ids);
    }, []);
    const restoringSelectionRef = useRef<string[] | null>(null);
    const [showBatchExport, setShowBatchExport] = useState(false);
    const [allBatchConversations, setAllBatchConversations] = useState<SidebarConversation[] | null>(null);
    const [isSelectingAll, setIsSelectingAll] = useState(false);
    const [selectionNeedsRefresh, setSelectionNeedsRefresh] = useState(false);
    const batchSelectionRequestRef = useRef(0);
    const selectingAllRef = useRef(false);
    const [isHistoryLoading, setIsHistoryLoading] = useState(true);
    const [historyPageFailed, setHistoryPageFailed] = useState(false);
    const [batchArchiveIds, setBatchArchiveIds] = useState<string[] | null>(null);
    const [isBatchArchiving, setIsBatchArchiving] = useState(false);
    const batchArchiveGenerationRef = useRef(0);
    const batchArchiveGeneration = batchArchiveGenerationRef.current;
    const removeHistoryItemsRef = useRef<((ids: string[]) => void) | null>(removeHistoryItems);
    removeHistoryItemsRef.current = removeHistoryItems;
    useEffect(() => {
      removeHistoryItemsRef.current = removeHistoryItems;
      return () => { removeHistoryItemsRef.current = null; };
    }, []);
    useEffect(() => {
      if (batchArchiveIds === null || allBatchConversations === null || isBatchArchiving) return;
      const availableIds = new Set(allBatchConversations.filter(item => !item.organizing_run_id).map(item => item.conversation_id));
      if (batchArchiveIds.some(id => !availableIds.has(id))) closeBatchArchive();
    }, [batchArchiveIds, allBatchConversations, isBatchArchiving]);
    const [archiveItem, setArchiveItem] = useState<Conversation | null>(null);
    const [pinningConversationId, setPinningConversationId] = useState("");
    useEffect(() => {
      const isLocked = (id?: string) => historyList.some((item) => item.conversation_id === id && item.organizing_run_id);
      if (archiveItem && isLocked(archiveItem.conversation_id)) {
        setArchiveItem(null);
        message.warning(t("conversationOrganizer.deleteLocked"));
      }
      if (movingConversation && isLocked(movingConversation.conversation_id)) {
        setMovingConversation(null);
        message.warning(t("conversationOrganizer.deleteLocked"));
      }
    }, [historyList, archiveItem, movingConversation, t]);

    const [expandedParentIds, setExpandedParentIds] = useState<Set<string>>(
      () => new Set(),
    );
    const [conversationFilters, setConversationFilters] = useState(readChatConversationFilters);
    const conversationFiltersRef = useRef(conversationFilters);
    conversationFiltersRef.current = conversationFilters;
    const knownSources = useRef<string[]>([]);
    const [visibleSources, setVisibleSources] = useState<string[] | null>(null);
    const [filterState, setFilterState] = useState<"closed" | "preparing" | "open">("closed");
    const filterPopoverOpen = filterState === "open";
    const discoverSources = filterState !== "closed";
    useEffect(() => {
      if (!discoverSources) {
        setVisibleSources(null);
        return;
      }
      const controller = new AbortController();
      void Promise.all([
        ConversationSettingsApi().listChatExecutors({ signal: controller.signal, silentError: true }).catch(() => undefined),
        executorIntegrationPolicies(),
      ]).then(([response, policies]) => {
        if (controller.signal.aborted) return;
        const catalog = response?.data.data.executors;
        const connected = catalog?.filter(executor => executor.connected).map(executor => executor.id) ?? [];
        const selected = conversationFiltersRef.current.sources;
        const discovered = rememberConversationSources([...connected, ...(selected ?? [])]);
        const options = new Set(["lazymind", ...knownSources.current, ...discovered]);
        for (const id of ["codex", "deepseek-harness"] as const) {
          const enabled = policies.ok ? policies.data[id]?.enabled : undefined;
          const executor = catalog?.find(item => item.id === id);
          const disabled = enabled === false || (enabled === undefined && executor?.unavailable_reason_code === "not_activated");
          if (disabled || (catalog ? !executor?.connected : !selected?.includes(id))) options.delete(id);
        }
        setVisibleSources([...options]);
        if (selected?.some(id => !options.has(id))) {
          const remaining = selected.filter(id => options.has(id));
          selectChatConversationSources(remaining.length ? remaining : ["lazymind"]);
        }
      });
      return () => controller.abort();
    }, [discoverSources]);
    const scrollableTargetId = compact
      ? "sidebarConversationScrollableDiv"
      : "scrollableDiv";
    const deleteHistoryInFlightRef = useRef(false);
    const batchDeleteInFlightRef = useRef(false);
    const pinningConversationRef = useRef(false);
    const historyRequestRef = useRef(0);
    const selectionKeyword = (searchText ?? keyword).trim();
    const selectionScope = JSON.stringify([conversationFilters, selectionKeyword]);
    const selectionScopeRef = useRef(selectionScope);
    selectionScopeRef.current = selectionScope;
    useEffect(() => {
      exitBatchMode();
      setMovingConversation(null);
      setArchiveItem(null);
      setHistoryList([]);
      setPageToken("");
      setIsHistoryLoading(true);
      return () => { ++batchSelectionRequestRef.current; ++batchArchiveGenerationRef.current; };
    }, [selectionScope]);
    const historyRefreshRequiredRef = useRef(false);
    const groupedSidebar = Boolean(compact && groupSection);
    useEffect(() => {
      if (!groupedSidebar || !pageToken || isHistoryLoading || historyPageFailed || historyRefreshRequiredRef.current) return;
      const sidebar = document.getElementById(scrollableTargetId);
      if (!sidebar) return;

      // Entire pages can disappear from Recent when their conversations belong to groups.
      const requestId = historyRequestRef.current;
      const fillSidebar = () => {
        if (requestId !== historyRequestRef.current || sidebar.clientHeight === 0) return;
        if (sidebar.scrollHeight <= sidebar.clientHeight) void getHistory({ isMore: true });
      };
      fillSidebar();
      if (typeof ResizeObserver === "undefined") return;
      const observer = new ResizeObserver(fillSidebar);
      observer.observe(sidebar);
      // Collapsing groups can remove overflow without resizing the sidebar itself.
      for (const child of sidebar.children) observer.observe(child);
      return () => observer.disconnect();
    }, [groupedSidebar, scrollableTargetId, pageToken, isHistoryLoading, historyPageFailed]);

    const historyViewToRestore = useRef<{ scrollTop: number; focusId?: string } | null>(null);
    useLayoutEffect(() => {
      const view = historyViewToRestore.current;
      if (!view) return;
      historyViewToRestore.current = null;
      const container = document.getElementById(scrollableTargetId);
      if (!container) return;
      container.scrollTop = view.scrollTop;
      if (view.focusId) {
        const row = Array.from(container.querySelectorAll<HTMLElement>(".record-sortable"))
          .find(item => item.dataset.conversationId === view.focusId);
        row?.querySelector<HTMLButtonElement>(".record-drag-handle")?.focus({ preventScroll: true });
      }
    }, [historyRevision, scrollableTargetId]);
    const [reorderingConversationId, setReorderingConversationId] = useState("");
    const reorderingConversationRef = useRef(false);
    const [pendingOrder, setPendingOrder] = useState<ConversationPlacement | null>(null);
    const [dropPlacement, setDropPlacement] = useState<ConversationPlacement | null>(null);
    const [activeDragId, setActiveDragId] = useState("");
    const orderRequestRef = useRef(0);
    const orderView = JSON.stringify([conversationFilters, keyword]);
    const orderViewRef = useRef(orderView);
    orderViewRef.current = orderView;
    useEffect(() => {
      ++orderRequestRef.current;
      reorderingConversationRef.current = false;
      setPendingOrder(null); setDropPlacement(null); setActiveDragId(""); setReorderingConversationId("");
      return () => { ++orderRequestRef.current; };
    }, [orderView]);
    const sensors = useSensors(
      useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
      useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
    );
    const sameSectionCollision: CollisionDetection = (args) => {
      const groups = pointerWithin({ ...args, droppableContainers: args.droppableContainers.filter(container => container.data.current?.kind === 'conversation-group') });
      if (groups.length) return groups;
      return closestCenter({
        ...args,
        droppableContainers: args.droppableContainers.filter((container) =>
          container.data.current?.kind !== 'conversation-group' &&
          container.data.current?.scope === args.active.data.current?.scope,
        ),
      });
    };
    const { setThink } = useChatThinkStore();
    const { setNewMessage } = useChatNewMessageStore();

    useEffect(() => {
      const handleFilterChange = (event: Event) => {
        const next = (event as CustomEvent<ChatConversationFilters>).detail;
        if (next?.filter !== "normal" && next?.filter !== "task") return;
        if (next.filter !== conversationFiltersRef.current.filter) setFilterState("closed");
        knownSources.current = rememberConversationSources([
          ...(conversationFiltersRef.current.sources ?? []), ...(next.sources ?? []),
        ]);
        conversationFiltersRef.current = next;
        setConversationFilters(next);
        setHistoryList([]);
        getHistory({ isFirst: true, searchText: keyword });
      };
      window.addEventListener(
        CHAT_CONVERSATION_FILTER_EVENT,
        handleFilterChange,
      );
      return () =>
        window.removeEventListener(
          CHAT_CONVERSATION_FILTER_EVENT,
          handleFilterChange,
        );
    }, [keyword]);

    useEffect(() => {
      const refresh = () => getHistory({ isFirst: true, searchText: keyword });
      window.addEventListener(CONVERSATION_GROUPS_CHANGED_EVENT, refresh);
      window.addEventListener(TASKS_REMOVED_EVENT, refresh);
      return () => { window.removeEventListener(CONVERSATION_GROUPS_CHANGED_EVENT, refresh); window.removeEventListener(TASKS_REMOVED_EVENT, refresh); };
    }, [keyword, conversationFilters]);

    useEffect(() => {
      const renamed = (event: Event) => {
        const { conversationId, displayName, titleRevision } = (event as CustomEvent<ConversationTitleChangedDetail>).detail;
        setHistoryList(current => current.map(item => ({
          ...item,
          ...(item.conversation_id === conversationId ? { display_name: displayName, title_revision: titleRevision } : {}),
          ...(item.parent_conversation_id === conversationId ? { parent_display_name: displayName } : {}),
        })));
      };
      window.addEventListener(CONVERSATION_TITLE_CHANGED_EVENT, renamed);
      return () => window.removeEventListener(CONVERSATION_TITLE_CHANGED_EVENT, renamed);
    }, []);

    const orderedHistory = useMemo(() => pendingOrder ? moveConversationItems(historyList, pendingOrder) : historyList, [historyList, pendingOrder]);
    const { conversationTree, childrenByParent } = useMemo(() => {
      const visibleHistory = orderedHistory.filter(
        (item) => (showBatchExport && !(compact && groupSection)) || isConversationPinned(item) || !item.group_id,
      );
      const conversationsById = new Map(
        visibleHistory.map((item) => [item.conversation_id || "", item]),
      );
      const childrenByParent = new Map<string, SidebarConversation[]>();
      const nestedChildIds = new Set<string>();
      visibleHistory.forEach((item) => {
        const relation = getConversationRelation(item);
        const itemId = item.conversation_id || "";
        if (
          !isChildConversation(item) || !relation ||
          !itemId ||
          relation.parentConversationId === itemId
        ) {
          return;
        }
        const children = childrenByParent.get(relation.parentConversationId) || [];
        children.push(item);
        childrenByParent.set(relation.parentConversationId, children);
        nestedChildIds.add(itemId);
      });
      const nodes: SidebarConversationNode[] = visibleHistory
        .filter((item) => !nestedChildIds.has(item.conversation_id || ""))
        .map((conversation) => ({
          conversation,
          children: childrenByParent.get(conversation.conversation_id || "") || [],
        }));
      childrenByParent.forEach((children, parentConversationId) => {
        if (conversationsById.has(parentConversationId) || children.length === 0) {
          return;
        }
        const firstChild = children[0];
        const relation = getConversationRelation(firstChild);
        nodes.push({
          conversation: {
            ...firstChild,
            conversation_id: parentConversationId,
            display_name: relation?.parentDisplayName || parentConversationId,
            parent_conversation_id: undefined,
            parent_display_name: undefined,
            relation_type: undefined,
            is_pinned: false,
            pinned_at: null,
          },
          children,
          isPlaceholderParent: true,
        });
      });
      return { conversationTree: nodes, childrenByParent };
    }, [orderedHistory, showBatchExport, compact, groupSection]);

    useEffect(() => {
      if (!keyword.trim()) {
        return;
      }
      const placeholderParentIds = conversationTree
        .filter((node) => node.isPlaceholderParent)
        .map((node) => node.conversation.conversation_id || "")
        .filter(Boolean);
      if (placeholderParentIds.length === 0) {
        return;
      }
      setExpandedParentIds((previous) => {
        const next = new Set(previous);
        let changed = false;
        placeholderParentIds.forEach((id) => {
          if (!next.has(id)) {
            next.add(id);
            changed = true;
          }
        });
        return changed ? next : previous;
      });
    }, [conversationTree, keyword]);

    const groupedHistoryList = useMemo(() => [
      { key: "pinned", title: t("chat.conversationGroupPinned"), items: conversationTree.filter(node => isConversationPinned(node.conversation)) },
      { key: "recent", title: t("chat.conversationGroupRecent"), items: conversationTree.filter(node => !isConversationPinned(node.conversation)) },
    ].filter(group => group.items.length > 0), [conversationTree, t]);

    const allBatchIds = useMemo(() => allBatchConversations?.map(item => item.conversation_id!) ?? [], [allBatchConversations]);
    const matchingGroupMemberIds = useMemo(() => {
      if (allBatchConversations === null) return undefined;
      const groups: Record<string, string[]> = {};
      allBatchConversations.forEach(item => {
        if (item.group_id && item.conversation_id && !isConversationPinned(item)) {
          (groups[item.group_id] ??= []).push(item.conversation_id);
        }
      });
      return groups;
    }, [allBatchConversations]);
    const selectedIds = new Set(checkedList);
    const allBatchSelected = allBatchIds.length > 0 && allBatchIds.length === selectedIds.size && allBatchIds.every(id => selectedIds.has(id));

    function cancelSelectAll() {
      ++batchSelectionRequestRef.current;
      restoringSelectionRef.current = null;
      selectingAllRef.current = false;
      setIsSelectingAll(false);
    }

    function beginGroupSelection() {
      // Version user intent when it begins, so an older group response cannot
      // cancel a later global selection (and vice versa).
      cancelSelectAll();
      const requestId = batchSelectionRequestRef.current;
      const scope = selectionScopeRef.current;
      return () => requestId === batchSelectionRequestRef.current && scope === selectionScopeRef.current;
    }

    const invalidateBatchSelection = useCallback(() => {
      const previousIds = restoringSelectionRef.current ?? checkedListRef.current;
      cancelSelectAll();
      setAllBatchConversations(null);
      setSelectionNeedsRefresh(false);
      setCheckedList([]);
      // Reconcile against the complete current set, never against a loaded page.
      // Temporarily disable actions; a new user selection cancels restoration.
      if (previousIds.length) void loadBatchSelection(previousIds);
    }, []);

    async function loadBatchSelection(previousIds?: string[]) {
      restoringSelectionRef.current = previousIds ?? null;
      selectingAllRef.current = true;
      setIsSelectingAll(true);
      const requestId = ++batchSelectionRequestRef.current;
      const scope = selectionScopeRef.current;
      const [filters, query] = JSON.parse(scope) as [ChatConversationFilters, string];
      const isCurrent = () => requestId === batchSelectionRequestRef.current && scope === selectionScopeRef.current;
      try {
        const conversations = await readConversationSelection(query, filters.filter === "task", filters.sources?.join(","));
        if (!isCurrent()) return;
        const ids = new Set(conversations.map(item => item.conversation_id!));
        setAllBatchConversations(conversations);
        setCheckedList(previousIds ? previousIds.filter(id => ids.has(id)) : [...ids]);
        setSelectionNeedsRefresh(false);
      } catch {
        if (!isCurrent()) return;
        if (previousIds) {
          // Keep the user's choices on failure, but do not submit IDs whose
          // current visibility could not be checked. Full select can retry.
          setCheckedList(previousIds);
          setSelectionNeedsRefresh(true);
        }
        message.error(t("chat.fork.historyLoadFailed"));
      } finally {
        if (isCurrent()) {
          restoringSelectionRef.current = null;
          selectingAllRef.current = false;
          setIsSelectingAll(false);
        }
      }
    }

    async function selectAllConversations(checked: boolean) {
      if (!checked) {
        cancelSelectAll();
        setCheckedList([]);
        setSelectionNeedsRefresh(false);
        return;
      }
      if (selectingAllRef.current) return;
      await loadBatchSelection();
    }

    function toggleBatchConversation(id: string, checked: boolean) {
      toggleBatchConversations([id], checked);
    }

    function toggleBatchConversations(ids: string[], checked: boolean) {
      cancelSelectAll();
      const selectedIds = new Set(ids);
      const previous = selectionNeedsRefresh ? [] : checkedListRef.current;
      const next = checked ? [...new Set([...previous, ...ids])] : previous.filter(item => !selectedIds.has(item));
      setCheckedList(next);
      setSelectionNeedsRefresh(false);
    }

    useEffect(() => {
      const selected = historyList.find(
        (item) => item.conversation_id === currentSessionId,
      );
      const parentIds = new Set<string>();
      let parentId = selected?.parent_conversation_id;
      while (parentId && !parentIds.has(parentId)) {
        parentIds.add(parentId);
        parentId = historyList.find(item => item.conversation_id === parentId)?.parent_conversation_id;
      }
      if (!parentIds.size) return;
      setExpandedParentIds(previous => [...parentIds].every(id => previous.has(id))
        ? previous : new Set([...previous, ...parentIds]));
    }, [currentSessionId, historyList]);
    useImperativeHandle(ref, () => ({
      refresh: () => {
        getHistory({ isFirst: true, searchText: keyword });
      },
    }));

    const refreshWhenIdle = useRef<() => boolean>(() => false);
    refreshWhenIdle.current = () => {
      if (isHistoryLoading || showBatchExport || renamingId || openMenuId || activeDragId
        || archiveItem || movingConversation || deleteHistoryInFlightRef.current
        || pinningConversationRef.current || reorderingConversationRef.current) return false;
      void getHistory({ isFirst: true, searchText: keyword, preserveWindow: true, silent: true });
      return true;
    };
    const hasDSHRows = historyList.some(item => item.assistant === 'deepseek-harness');
    useEffect(() => {
      if (!hasDSHRows) return;
      const timer = window.setInterval(() => {
        if (!document.hidden) refreshWhenIdle.current();
      }, 15_000);
      return () => window.clearInterval(timer);
    }, [hasDSHRows]);

    useEffect(() => {
      let timer: ReturnType<typeof setTimeout> | undefined;
      const refresh = () => {
        timer = undefined;
        if (document.hidden) return;
        // A refresh must not interrupt a selection, drag or title edit.
        if (!refreshWhenIdle.current()) timer = setTimeout(refresh, 500);
      };
      const schedule = () => { clearTimeout(timer); timer = setTimeout(refresh, 200); };
      window.addEventListener(WORKFLOW_TASKS_CHANGED, schedule);
      window.addEventListener('focus', schedule);
      document.addEventListener('visibilitychange', schedule);
      return () => {
        clearTimeout(timer);
        window.removeEventListener(WORKFLOW_TASKS_CHANGED, schedule);
        window.removeEventListener('focus', schedule);
        document.removeEventListener('visibilitychange', schedule);
      };
    }, []);


    useEffect(() => {
      if (
        !historyList?.some(
          (history) => history.conversation_id === currentSessionId,
        )
      ) {
        getHistory({ isFirst: true, searchText: keyword });
      }
    }, [currentSessionId]);

    useEffect(() => {
      const handleConversationActivity = (event: Event) => {
        const detail =
          (event as CustomEvent<ChatConversationActivityDetail>).detail || {};
        const conversationId = detail.conversationId?.trim();
        if (!conversationId) {
          return;
        }

        setHistoryList((prev) => {
          // Activity does not carry task/source metadata. Only reorder known
          // rows optimistically; the filtered server query owns membership.
          if (!prev.some((item) => item.conversation_id === conversationId)) return prev;
          const next = bumpConversationToTop(prev, conversationId);
          if (prev.find((item) => item.conversation_id === conversationId)?.history_order == null) {
            window.requestAnimationFrame(() => {
              document.getElementById(scrollableTargetId)?.scrollTo({
                top: 0,
                behavior: "smooth",
              });
            });
          }
          return sortConversationHistory(next);
        });
        getHistory({ isFirst: true, searchText: keyword });
      };

      window.addEventListener(
        CHAT_CONVERSATION_ACTIVITY_EVENT,
        handleConversationActivity,
      );
      return () => {
        window.removeEventListener(
          CHAT_CONVERSATION_ACTIVITY_EVENT,
          handleConversationActivity,
        );
      };
    }, [keyword, scrollableTargetId]);

    // The initial history request already uses the initial query. Only debounce changes.
    const previousSearchText = useRef(searchText);
    useEffect(() => {
      if (searchText === undefined || searchText === previousSearchText.current) return;
      previousSearchText.current = searchText;
      const timer = window.setTimeout(() => {
        setKeyword(searchText.trim());
        getHistory({ searchText: searchText.trim(), isFirst: true });
      }, SIDEBAR_SEARCH_DEBOUNCE_MS);
      return () => window.clearTimeout(timer);
    }, [searchText]);

    function fetchConversationPage(activeFilter: ChatConversationFilters, query: string, token: string) {
      return ChatServiceApi().conversationServiceListConversations(
        { keyword: query.trim(), pageToken: token, pageSize: 50 },
        { params: { is_task_conv: activeFilter.filter === "task" ? "true" : "false", ...(activeFilter.sources ? { assistants: activeFilter.sources.join(",") } : {}) } },
      );
    }

    async function getHistory(params?: {
      isMore?: boolean;
      isFirst?: boolean;
      searchText?: string;
      preserveWindow?: boolean;
      silent?: boolean;
    }) {
      const { isMore = false, isFirst = false, searchText, preserveWindow = false, silent = false } = params ?? {};
      const activeFilter = conversationFiltersRef.current;
      const requestId = ++historyRequestRef.current;
      const scope = JSON.stringify([activeFilter, (searchText ?? keyword).trim()]);
      const isCurrent = () => requestId === historyRequestRef.current && scope === selectionScopeRef.current;
      const replaceHistory = isFirst || historyRefreshRequiredRef.current;
      if (replaceHistory) invalidateBatchSelection();
      const visibleCount = preserveWindow ? Math.max(1, historyList.length) : 50;
      const rememberView = () => {
        if (!preserveWindow) return;
        const container = document.getElementById(scrollableTargetId);
        const focused = document.activeElement as HTMLElement | null;
        historyViewToRestore.current = {
          scrollTop: container?.scrollTop || 0,
          focusId: focused?.matches(".record-drag-handle") && container?.contains(focused)
            ? focused.closest<HTMLElement>(".record-sortable")?.dataset.conversationId : undefined,
        };
      };
      if (replaceHistory) historyRefreshRequiredRef.current = true;
      setHistoryPageFailed(false);
      setIsHistoryLoading(true);
      try {
        let token = replaceHistory ? "" : pageToken;
        const conversations: SidebarConversation[] = [];
        do {
          const res = await fetchConversationPage(activeFilter, searchText ?? keyword, token);
          if (!isCurrent()) return;
          conversations.push(...(res?.data?.conversations ?? []));
          const next = res.data.next_page_token || "";
          if (next === token) { token = ""; break; }
          token = next;
        } while (preserveWindow && token && conversations.length < visibleCount);
        rememberView();
        knownSources.current = rememberConversationSources(conversations.map(conversation => conversation.assistant || "lazymind"));
        setHistoryList(previous => sortConversationHistory([...new Map((isMore && !replaceHistory ? [...previous, ...conversations] : conversations).map(item => [item.conversation_id, item])).values()]));
        setPageToken(token);
        historyRefreshRequiredRef.current = false;
        if (replaceHistory) setHistoryRevision(revision => revision + 1);
      } catch {
        if (!isCurrent()) return;
        rememberView();
        setHistoryPageFailed(isMore);
        if (!silent) message.error(t("chat.fork.historyLoadFailed"));
        setHistoryRevision(revision => revision + 1);
      } finally {
        if (isCurrent()) setIsHistoryLoading(false);
      }
    }

    function removeHistoryItems(ids: string[]) {
      const removedIds = new Set(ids);
      // Side chats follow their parent; independent fork conversations do not.
      let size = 0;
      while (size !== removedIds.size) {
        size = removedIds.size;
        historyList.forEach((item) => {
          if (item.parent_conversation_id && removedIds.has(item.parent_conversation_id)) {
            removedIds.add(item.conversation_id || "");
          }
        });
      }
      ++historyRequestRef.current;
      setHistoryList((previous) => previous.filter((item) => !removedIds.has(item.conversation_id || "")));
      setAllBatchConversations(previous => previous?.filter(item => !removedIds.has(item.conversation_id || "")) ?? null);
      setCheckedList((previous) => previous.filter((id) => !removedIds.has(id)));
      if (removedIds.has(currentSessionId)) {
        onRemove(historyList.find((item) => item.conversation_id === currentSessionId)
          || { conversation_id: currentSessionId });
      }
      emitConversationGroupsChanged();
      getHistory({ isFirst: true });
    }

    function deleteHistory(data: Conversation) {
      if (deleteHistoryInFlightRef.current) return;
      deleteHistoryInFlightRef.current = true;
      return ChatServiceApi()
        .conversationServiceDeleteConversation({
          conversation: data.conversation_id || "",
        })
        .then(() => {
          message.success(t("chat.deleteConversationSuccess"));
          removeHistoryItems([data.conversation_id || ""]);
        })
        .catch((error) => {
          message.error(t("settingsPage.recovery.operationFailed"));
          throw error;
        })
        .finally(() => {
          deleteHistoryInFlightRef.current = false;
        });
    }

    function setConversationPinned(
      conversation: SidebarConversation,
      pinned: boolean,
    ) {
      if (pinningConversationRef.current || reorderingConversationRef.current) {
        return;
      }
      const conversationId = conversation.conversation_id || "";
      if (!conversationId) {
        return;
      }
      pinningConversationRef.current = true;
      ++historyRequestRef.current;
      setIsHistoryLoading(false);
      setPinningConversationId(conversationId);
      return ChatServiceApi()
        .conversationServiceSetPinned(conversationId, pinned)
        .then((res) => {
          setHistoryList((previous) => applyConversationOrder(previous, {
            ...res.data,
            conversation_id: conversationId,
            is_pinned: pinned,
            pinned_at: pinned ? res.data?.pinned_at : null,
          }));
          if (conversation.group_id) {
            emitConversationGroupsChanged();
          } else {
            getHistory({ isFirst: true });
          }
          message.success(
            t(
              pinned
                ? "chat.pinConversationSuccess"
                : "chat.unpinConversationSuccess",
            ),
          );
          document.getElementById(scrollableTargetId)?.scrollTo({ top: 0 });
        })
        .catch((error) => {
          message.error(getLocalizedErrorMessage(error));
        })
        .finally(() => {
          pinningConversationRef.current = false;
          setPinningConversationId("");
        });
    }

    async function handleReorder(event: DragEndEvent) {
      const { active, over } = event;
      if (!over || showBatchExport || keyword || active.id === over.id || reorderingConversationRef.current || pinningConversationRef.current) return;
      const moved = historyList.find((item) => item.conversation_id === active.id);
      const targetGroupId = over.data?.current?.kind === 'conversation-group' ? over.data.current.groupId as string : '';
      if (moved && targetGroupId) {
        if (Boolean(moved.is_task_conv) !== Boolean(over.data?.current?.isTaskConv)) return;
        if (moved.group_kind === "project" || moved.group_id === targetGroupId || moved.organizing_run_id || isChildConversation(moved)) return;
        reorderingConversationRef.current = true;
        setReorderingConversationId(String(active.id));
        try {
          await assignConversation(targetGroupId, String(active.id));
          emitConversationGroupsChanged();
        } catch { /* The shared request interceptor displays the API error. */ }
        finally { reorderingConversationRef.current = false; setReorderingConversationId(''); }
        return;
      }
      const target = historyList.find(item => item.conversation_id === over.id);
      if (!moved || !target || isConversationPinned(moved) !== isConversationPinned(target)) return;
      const move = conversationDropPlacement(event, historyList.map(item => item.conversation_id || ""));
      if (!move) return;
      const token = ++orderRequestRef.current;
      const view = orderViewRef.current;
      reorderingConversationRef.current = true;
      ++historyRequestRef.current;
      setIsHistoryLoading(false);
      setReorderingConversationId(String(active.id));
      setPendingOrder(move);
      try {
        const response = await ChatServiceApi().conversationServiceReorder(move.movedId, move.targetId, move.position);
        if (token !== orderRequestRef.current || view !== orderViewRef.current) return;
        setHistoryList(previous => applyConversationOrder(previous, response.data));
      } catch {
        if (token === orderRequestRef.current && view === orderViewRef.current) message.error(t("chat.reorderConversationFailed"));
      } finally {
        if (token === orderRequestRef.current && view === orderViewRef.current) {
          reorderingConversationRef.current = false;
          setReorderingConversationId(""); setPendingOrder(null);
          void getHistory({ isFirst: true, preserveWindow: true });
        }
      }
    }

    async function confirmDeleteHistory(data: Conversation) {
      if ((data as SidebarConversation).organizing_run_id) {
        message.warning(t("conversationOrganizer.deleteLocked"));
        return;
      }
      let hasForks = false;
      try {
        const response = await ChatServiceApi().conversationServiceGetConversationDetail({ conversation: data.conversation_id || "" });
        hasForks = Boolean((response.data.conversation as { has_fork_descendants?: boolean })?.has_fork_descendants);
      } catch { message.error(t("chat.fork.historyLoadFailed")); return; }
      await modal.confirm({
        className: "conversation-trash-confirm",
        width: 420,
        title: t("settingsPage.recovery.moveToTrashTitle"),
        content: <ConversationTrashConfirmContent name={data.display_name} showForkNotice={hasForks} />,
        okText: t("common.delete"),
        cancelText: t("common.cancel"),
        okButtonProps: { danger: true },
        onOk: () => deleteHistory(data),
      });
    }

    function showArchivedFeedback(data: SidebarConversation) {
      const conversationId = data.conversation_id || "";
      const messageKey = `archived:${conversationId}`;
      message.open({
        key: messageKey,
        type: "success",
        duration: 8,
        content: (
          <span className="archive-feedback">
            {t("settingsPage.recovery.archivedSuccess")}
            <Button type="link" size="small" onClick={() => {
              void unarchiveConversation(conversationId)
                .then(() => {
                  message.destroy(messageKey);
                  message.success(t("settingsPage.recovery.unarchived"));
                  emitConversationListRefresh();
                  emitConversationGroupsChanged();
                  getHistory({ isFirst: true });
                })
                .catch((error) => message.error(getLocalizedErrorMessage(error)));
            }}>{t("settingsPage.recovery.undo")}</Button>
            <Button type="link" size="small" onClick={() => navigate(getRecoveryArchivePath(data.is_task_conv ? "task" : "dialog"))}>{t("settingsPage.recovery.viewArchived")}</Button>
          </span>
        ),
      });
    }

    async function batchDeleteHistory() {
      if (!checkedList.length) {
        message.warning(t("chat.selectConversationToDelete"));
        return;
      }
      if (batchDeleteInFlightRef.current) {
        return;
      }
      await modal.confirm({
        title: t("chat.batchDeleteConversationTitle", {
          count: checkedList.length,
        }),
        content: t("chat.batchDeleteConversationContent") + " " + t("chat.fork.deleteNotice"),
        okText: t("common.delete"),
        cancelText: t("common.cancel"),
        okButtonProps: { danger: true },
        onOk: () => {
          batchDeleteInFlightRef.current = true;
          return defaultCoreClient
            .apiCoreConversationsBatchDeletePost({
              conversationBatchDeleteRequest: {
                conversation_ids: checkedList,
              },
            })
            .then((res) => {
              const deletedIds = res.data?.deleted_ids ?? checkedList;
              const remainingIds = checkedList.filter((id) => !deletedIds.includes(id));
              message.success(t("chat.batchDeleteConversationSuccess", { count: res.data?.deleted_count ?? deletedIds.length }));
              removeHistoryItems(deletedIds);
              setCheckedList(remainingIds);
              if (remainingIds.length) message.error(t("settingsPage.recovery.operationFailed"));
              else exitBatchMode();
            })
            .catch((error) => {
              message.error(t("settingsPage.recovery.operationFailed"));
              throw error;
            })
            .finally(() => {
              batchDeleteInFlightRef.current = false;
            });
        },
      });
    }

    function exitBatchMode() {
      cancelSelectAll();
      closeBatchArchive();
      setShowBatchExport(false);
      setCheckedList([]);
      setAllBatchConversations(null);
      setSelectionNeedsRefresh(false);
    }

    function closeBatchArchive() {
      ++batchArchiveGenerationRef.current;
      setBatchArchiveIds(null);
    }

    const hasLockedBatchSelection = [...(allBatchConversations ?? []), ...historyList].some(
      item => selectedIds.has(item.conversation_id || "") && Boolean(item.organizing_run_id),
    );

    const batchActionMenuItems: MenuProps["items"] = [
      {
        key: "export",
        label: t("chat.export"),
        icon: <CloudDownloadOutlined />,
        disabled: isSelectingAll || selectionNeedsRefresh || !checkedList.length,
        onClick: () => {
          if (checkedList?.length) {
            exportHistoryFn();
          } else {
            message.warning(t("chat.selectConversationToExport"));
          }
        },
      },
      {
        key: "archive",
        label: t("chat.batchArchive"),
        icon: <InboxOutlined />,
        disabled: isSelectingAll || selectionNeedsRefresh || !checkedList.length || hasLockedBatchSelection,
        onClick: () => {
          ++batchArchiveGenerationRef.current;
          setBatchArchiveIds([...checkedList]);
        },
      },
      {
        key: "delete",
        label: t("common.delete"),
        icon: <DeleteOutlined />,
        danger: true,
        disabled: isSelectingAll || selectionNeedsRefresh || !checkedList.length || hasLockedBatchSelection,
        onClick: () => batchDeleteHistory(),
      },
    ];

    function exportHistoryFn() {
      conversationsClient
        .apiCoreConversationExportPost({
          exportConversationsRequest: {
            conversation_ids: checkedList,
            file_types: [EXPORT_FILE_TYPE_XLSX],
          },
        })
        .then(async (res) => {
          const { uris = [] } = res.data;
          if (uris?.length) {
            const fileId = getExportFileId(uris[0]);
            if (!fileId) {
              message.error(t("chat.exportFileUrlInvalid"));
              return;
            }
            const downloadRes =
              await conversationsClient.apiCoreConversationExportFilesFileIdGet(
                { fileId },
                { responseType: "blob" },
              );
            downloadStream(
              downloadRes.data as Blob,
              getDownloadFileName(downloadRes.headers["content-disposition"]),
            );
          } else {
            message.warning(t("chat.noConversationToExport"));
          }
        })
        .finally(() => {
          cancelSelectAll();
          setCheckedList([]);
        });
    }

    function renderItemText(params: {
      item: SidebarConversation;
      selected: boolean;
      childCount?: number;
      isChild?: boolean;
      hideActions?: boolean;
    }) {
      const {
        item,
        selected,
        childCount = 0,
        isChild = false,
        hideActions = false,
      } = params;
      const source = item;
      const pinned = isConversationPinned(item);
      const conversationId = item.conversation_id || "";
      const childrenExpanded = expandedParentIds.has(conversationId);
      const relation = getConversationRelation(item);
      const conversationTitle = item.display_name || conversationId;
      const ownershipActionItems: MenuProps["items"] = relation
        ? []
        : [
            ...(pinned || !item.group_id || item.group_kind === "project" ? [{
              key: pinned ? "unpin" : "pin",
              icon: pinned ? <PushpinFilled aria-hidden /> : <PushpinOutlined aria-hidden />,
              label: t(
                pinned ? "chat.unpinConversation" : "chat.pinConversation",
              ),
              disabled: Boolean(pinningConversationId || reorderingConversationId),
              onClick: () => setConversationPinned(item, !pinned),
            }] : []),
            ...(item.group_kind === "project" ? [] : [{
              key: "move-to-group",
              icon: <FolderOutlined aria-hidden />,
              label: t("conversationOrganizer.groups"),
              disabled: Boolean(item.organizing_run_id),
              children: conversationGroupSubmenu({ conversationId, groupId: item.group_id, title: item.display_name, isTaskConv: Boolean(item.is_task_conv) }, () => setMovingConversation(item)),
            }]),
          ];
      const activateConversation = () => {
        if (showBatchExport || selected) return;
        onSelected(item);
        setThink(false);
        setNewMessage(false);
      };
      return (
        <ConversationPreview conversationId={conversationId} title={conversationTitle} summary={item.summary} updateTime={item.update_time} isTask={Boolean(item.is_task_conv)} relation={relation} disabled={showBatchExport || renamingId === conversationId || openMenuId === conversationId}>
        <div
          aria-busy={item.metadata_pending || undefined}
          data-title-revision={item.title_revision}
          data-conversation-actions={conversationId}
          className={classnames("record", {
            selected,
            "record-child": isChild,
          })}
          key={item.conversation_id}
          role={showBatchExport || renamingId === conversationId ? undefined : "button"}
          tabIndex={showBatchExport ? undefined : 0}
          aria-current={selected ? "page" : undefined}
          onContextMenu={(event) => {
            if (showBatchExport || hideActions || renamingId) return;
            event.preventDefault();
            event.stopPropagation();
            setOpenMenuId(conversationId);
          }}
          onClick={(e) => {
            // Portaled menu clicks bubble through React, outside the row's DOM.
            if (!e.currentTarget.contains(e.target as Node)) return;
            e.preventDefault();
            activateConversation();
          }}
          onKeyDown={(event) => {
            if (
              event.target !== event.currentTarget ||
              (event.key !== "Enter" && event.key !== " ")
            ) {
              return;
            }
            event.preventDefault();
            activateConversation();
          }}
        >
          {childCount > 0 ? (
            <Tooltip
              title={t(
                childrenExpanded
                  ? "chat.collapseChildConversations"
                  : "chat.expandChildConversations",
                { count: childCount },
              )}
            >
              <button
                type="button"
                className="record-children-toggle"
                aria-expanded={childrenExpanded}
                aria-controls={`record-children-${conversationId}`}
                aria-label={t(
                  childrenExpanded
                    ? "chat.collapseChildConversations"
                    : "chat.expandChildConversations",
                  { count: childCount },
                )}
                onClick={(event) => {
                  event.preventDefault();
                  event.stopPropagation();
                  setExpandedParentIds((previous) => {
                    const next = new Set(previous);
                    if (next.has(conversationId)) {
                      next.delete(conversationId);
                    } else {
                      next.add(conversationId);
                    }
                    return next;
                  });
                }}
              >
                {childrenExpanded ? <DownOutlined /> : <RightOutlined />}
                <span>{childCount}</span>
              </button>
            </Tooltip>
          ) : null}
          <span className="title">{conversationTitle}</span>
          <ConversationRunningIndicator conversationId={conversationId} />
          {readConversationAgentProfile(item) && (
            <Tooltip title={t("chat.topicExplainer.title")}>
              <ReadOutlined className="record-source-icon" aria-label={t("chat.topicExplainer.title")} />
            </Tooltip>
          )}
          {source.source_type === "pdf_preview" ? (
            <Tooltip title={source.source_display_name || t("knowledge.pdfChatSavedSource")}>
              <FilePdfOutlined className="record-source-icon" aria-label={t("knowledge.pdfChatSavedSource")} />
            </Tooltip>
          ) : null}
          {source.external_workflow_session_id && <Tooltip title={t('chat.externalWorkflowResult')}>
            <ApiOutlined className='record-source-icon' aria-label={t('chat.externalWorkflowResult')} />
          </Tooltip>}
          <span className="update-time">
            {dayjs(item.update_time).format("MM/DD")}
          </span>
          {!showBatchExport && !hideActions ? (
            <Dropdown
              destroyPopupOnHide
              overlayClassName={conversationMenuClassName(conversationId)}
              trigger={["hover", "click", "contextMenu"]}
              open={!renamingId && openMenuId === conversationId}
              onOpenChange={open => setOpenMenuId(current => open && !renamingId ? conversationId : current === conversationId ? null : current)}
              menu={{
                rootClassName: conversationMenuClassName(conversationId),
                onClick: ({ domEvent }) => { domEvent.stopPropagation(); setOpenMenuId(null); },
                items: [
                  { key: "rename", icon: <EditOutlined aria-hidden />, label: t("conversationOrganizer.renameConversation"), onClick: () => setRenamingId(conversationId) },
                  ...ownershipActionItems,
                  ...(!isChildConversation(item) ? [{
                    key: "archive",
                    icon: <InboxOutlined aria-hidden />,
                    label: t("settingsPage.recovery.archiveAction"),
                    disabled: Boolean(item.organizing_run_id),
                    onClick: () => setArchiveItem(item),
                  }] : []),
                  {
                    key: "trash",
                    icon: <DeleteOutlined aria-hidden />,
                    danger: true,
                    label: t("common.delete"),
                    disabled: Boolean(item.organizing_run_id),
                    onClick: () => confirmDeleteHistory(item),
                  },
                ],
              }}
            >
              <Button
                type="text"
                size="small"
                className="close"
                icon={<MoreOutlined />}
                aria-label={t("settingsPage.recovery.moreActions")}
                onClick={(event: React.MouseEvent<HTMLElement>) => {
                  event.preventDefault();
                  event.stopPropagation();
                }}
              />
            </Dropdown>
          ) : null}
        </div>
        </ConversationPreview>
      );
    }

    function renderItem(pinnedOnly?: boolean) {
      function renderChild(child: SidebarConversation): React.ReactNode {
        const children = childrenByParent.get(child.conversation_id || "") || [];
        const row = renderItemText({ item: child, selected: child.conversation_id === currentSessionId, isChild: true, childCount: children.length });
        if (!children.length || !expandedParentIds.has(child.conversation_id || "")) return row;
        return <>{row}{renderChildren(child, children)}</>;
      }

      function renderChildren(item: SidebarConversation, children: SidebarConversation[]): React.ReactNode {
        const conversationId = item.conversation_id || "";
        return (
          <div
            id={`record-children-${conversationId}`}
            className="record-children"
            role="group"
            aria-label={t("chat.childConversationsLabel", {
              parent: item.display_name || conversationId,
            })}
          >
            {showBatchExport ? children.map(child => <Checkbox key={child.conversation_id} className="export-checkbox-item record-child-checkbox" disabled>
              {renderChild(child)}
            </Checkbox>) : <ScopedConversationList items={children.filter((child): child is SidebarConversation & { conversation_id: string } => Boolean(child.conversation_id))}
              scope={`${orderView}:children:${conversationId}`} disabled={Boolean(keyword || renamingId || pinningConversationId || reorderingConversationId || isHistoryLoading)}
              isItemDisabled={child => Boolean(child.organizing_run_id)}
              onSavingChange={saving => { if (saving) ++historyRequestRef.current; reorderingConversationRef.current = saving; setReorderingConversationId(saving ? conversationId : ""); }}
              onCommitted={(_move, result) => setHistoryList(previous => applyConversationOrder(previous, result))}
              onRefresh={() => getHistory({ isFirst: true, preserveWindow: true })}>
              {renderChild}
            </ScopedConversationList>}

          </div>
        );
      }
      const renderNode = (node: SidebarConversationNode) => {
        const item = node.conversation;
        const conversationId = item.conversation_id || "";
        const selected = conversationId === currentSessionId;
        const record = showBatchExport ? (
          <Checkbox
            className="export-checkbox-item"
            checked={checkedList.includes(conversationId)}
            onChange={event => toggleBatchConversation(conversationId, event.target.checked)}
            disabled={isChildConversation(item) || node.isPlaceholderParent}
          >
            {renderItemText({
              item,
              selected,
              childCount: node.children.length,
              hideActions: node.isPlaceholderParent,
            })}
          </Checkbox>
        ) : (
          renderItemText({
            item,
            selected,
            childCount: node.children.length,
            hideActions: node.isPlaceholderParent,
          })
        );
        return (
          <SortableConversationRow
            key={conversationId}
            id={conversationId}
            title={item.display_name || conversationId}
            hideDragHandle={showBatchExport || renamingId === conversationId}
            scope={`${Boolean(item.is_task_conv)}:${isConversationPinned(item) ? "pinned" : item.group_id || "recent"}`}
            dropPosition={dropPlacement?.targetId === conversationId ? dropPlacement.position : undefined}
            disabled={showBatchExport || Boolean(renamingId) || (isHistoryLoading && !activeDragId) || Boolean(keyword || pinningConversationId || reorderingConversationId || item.organizing_run_id) || Boolean(node.isPlaceholderParent)}
          >
            <Col span={24} draggable={item.group_kind !== "project" && renamingId !== conversationId && !showBatchExport && !keyword && !item.organizing_run_id && !isChildConversation(item) && !node.isPlaceholderParent} onDragStart={(e: React.DragEvent<HTMLElement>) => startConversationDrag(e, conversationId, item.group_id, Boolean(item.is_task_conv))}>{record}</Col>
            {node.children.length > 0 && expandedParentIds.has(conversationId) && <Col span={24}>{renderChildren(item, node.children)}</Col>}
          </SortableConversationRow>
        );
      };

      const visibleSections = groupedHistoryList.filter(group => pinnedOnly === undefined || (group.key === "pinned") === pinnedOnly);
      const content = compact ? (
        <SortableContext items={visibleSections.flatMap(group => group.items.map(node => node.conversation.conversation_id || ""))} strategy={verticalListSortingStrategy}>
          <div className="record-groups">
            {visibleSections.map((group) => (
              <div className="record-group" key={group.key}>
                {(group.key !== "recent" || hideHeader) && !(group.key === "pinned" && hasGlobalToolbar) && <div className="record-group-title">{group.title}</div>}
                <Row>
                  {group.items.map((node) => renderNode(node))}
                </Row>
              </div>
            ))}
          </div>
        </SortableContext>
      ) : <Row>{conversationTree.map((node) => renderNode(node))}</Row>;
      return compact ? content : (
        <SortableContext items={conversationTree.map((node) => node.conversation.conversation_id || "")} strategy={verticalListSortingStrategy}>
          {content}
        </SortableContext>
      );
    }

    const hasGlobalToolbar = compact && !hideHeader && showBatchActions;
    const splitSections = compact && (Boolean(groupSection) || hasGlobalToolbar);
    const prepareSourceFilter = () => setFilterState(state => state === "closed" ? "preparing" : state);
    const cancelSourcePreparation = () => setFilterState(state => state === "preparing" ? "closed" : state);
    const toolbarActions = showBatchActions ? (
      <div className="record-toolbar-actions">
        {showBatchExport ? (
          <>
            <Dropdown
              menu={{ items: batchActionMenuItems }}
              trigger={["click"]}
              placement="bottomRight"
            >
              <Tooltip title={t("common.actions")}><Button size="small" type="link" className="record-batch-actions-trigger">
                {t("common.actions")}
                <DownOutlined className="record-batch-actions-caret" />
              </Button></Tooltip>
            </Dropdown>
            <Tooltip title={t("common.cancel")}><Button size="small" type="text" onClick={exitBatchMode}>
              {t("common.cancel")}
            </Button></Tooltip>
          </>
        ) : (
          <>
            <Popover
              open={filterPopoverOpen}
              onOpenChange={open => setFilterState(open ? "open" : "closed")}
              trigger="click"
              placement="bottomRight"
              content={
                <div style={{ width: 180, maxWidth: "calc(100vw - 48px)" }}>
                  <div style={{ marginBottom: 6, fontWeight: 500, fontSize: 12, color: '#666' }}>{t("chat.filterConversationType")}</div>
                  {visibleSources === null ? (
                    <div role="status" style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <Spin size="small" />{t("chat.loadingConversationSources")}
                    </div>
                  ) : (
                    <Checkbox.Group
                      value={conversationFilters.sources ?? visibleSources}
                      onChange={(vals) => {
                        const next = vals as string[];
                        if (next.length === 0) {
                          message.warning(t("chat.selectAtLeastOneConvType"));
                          return;
                        }
                        selectChatConversationSources(next);
                      }}
                      style={{ display: 'flex', flexDirection: 'column', gap: 8 }}
                    >
                      {visibleSources.map((source) => (
                        <Checkbox key={source} value={source}>
                          {source === "lazymind" ? t("chat.lazyMindConversation")
                            : AGENTS.find(agent => agent.id === source)?.conversationSourceLabel ?? source}
                        </Checkbox>
                      ))}
                    </Checkbox.Group>
                  )}
                </div>
              }
            >
              <Button
                size="small"
                type="text"
                icon={<FilterOutlined />}
                onMouseEnter={prepareSourceFilter}
                onMouseLeave={cancelSourcePreparation}
                onFocus={prepareSourceFilter}
                onBlur={cancelSourcePreparation}
                aria-label={t("chat.filterConversationType")}
                title={filterPopoverOpen ? undefined : t("chat.filterConversationType")}
                style={{ padding: '0 4px' }}
              />
            </Popover>
            <Tooltip title={t("settingsPage.recovery.viewArchived")}>
              <Button size="small" type="text" icon={<InboxOutlined />}
                aria-label={t("settingsPage.recovery.viewArchived")}
                onClick={() => navigate(getRecoveryArchivePath(conversationFilters.filter === "task" ? "task" : "dialog"))} />
            </Tooltip>
            <Tooltip title={t("chat.batch")}>
              <Button
                size="small"
                type="link"
                style={{ padding: 0 }}
                onClick={() => setShowBatchExport(true)}
              >
                {t("chat.batch")}
              </Button>
            </Tooltip>
          </>
        )}
      </div>
    ) : null;
    const batchSelectRow = showBatchExport && (
      <div className="record-batch-select-row" aria-busy={isSelectingAll}>
        <Checkbox
          indeterminate={checkedList.length > 0 && !allBatchSelected}
          checked={allBatchSelected}
          disabled={isSelectingAll}
          onChange={(e: { target: { checked: boolean } }) => selectAllConversations(e.target.checked)}
        >
          {t("chat.selectAll")}
          {checkedList.length > 0 && <span className="record-selected-count">{checkedList.length}</span>}
        </Checkbox>
        {isSelectingAll && <Spin size="small" />}
      </div>
    );

    const showOrganizerEntry = compact && !showBatchExport;
    return (
      <DndContext sensors={sensors} collisionDetection={sameSectionCollision} onDragEnd={(event: DragEndEvent) => { setActiveDragId(""); setDropPlacement(null); return handleReorder(event); }}
        onDragStart={(event: DragStartEvent) => setActiveDragId(String(event.active.id))}
        onDragCancel={() => { setActiveDragId(""); setDropPlacement(null); }}
        onDragMove={(event: DragMoveEvent) => setDropPlacement(conversationDropPlacement(event, historyList.map(item => item.conversation_id || "")))}
        onDragOver={(event: DragOverEvent) => setDropPlacement(conversationDropPlacement(event, historyList.map(item => item.conversation_id || "")))}
        accessibility={{
          screenReaderInstructions: { draggable: t("chat.reorderConversationHint") },
          announcements: {
            onDragStart: ({ active }: DragStartEvent) => t("chat.reorderConversationStarted", { name: historyList.find(item => item.conversation_id === active.id)?.display_name }),
            onDragOver: ({ over }: DragOverEvent) => over ? t("chat.reorderConversationOver", { name: over.data.current?.label || historyList.find(item => item.conversation_id === over.id)?.display_name }) : undefined,
            onDragEnd: () => t("chat.reorderConversationEnded"),
            onDragCancel: () => t("chat.reorderConversationCanceled"),
          },
        }}>
      <div id={compact && groupSection ? scrollableTargetId : undefined} className={classnames("record-container", { compact, "grouped-sidebar": compact && groupSection })} onDragOver={e => { if (!showBatchExport && !keyword && e.dataTransfer.types.includes(CONVERSATION_DRAG)) e.preventDefault(); }} onDrop={async e => { const item = readConversationDrag(e); if (!item || keyword || showBatchExport) return; e.preventDefault(); if (item.groupId) { await removeConversation(item.groupId, item.id); emitConversationGroupsChanged(); } }}>
        {modalContextHolder}
        {renamingId && <ConversationTitleEditor key={renamingId} conversationId={renamingId}
          initialTitle={historyList.find(item => item.conversation_id === renamingId)?.display_name}
          onClose={() => { setOpenMenuId(null); setRenamingId(null); }} />}
        <ArchiveConversationModal
          open={Boolean(archiveItem)}
          conversationId={archiveItem?.conversation_id}
          title={archiveItem?.display_name}
          itemKind={(archiveItem as (Conversation & { is_task_conv?: boolean }) | null)?.is_task_conv ? "task" : "dialog"}
          onCancel={() => setArchiveItem(null)}
          onArchived={(_archivedIds, _failedIds, affectedIds) => {
            const archived = archiveItem;
            setArchiveItem(null);
            if (!archived) return;
            removeHistoryItems(affectedIds?.affectedIds || _archivedIds);
            showArchivedFeedback(archived);
          }}
        />
        <ArchiveConversationModal
          open={batchArchiveIds !== null}
          conversationIds={batchArchiveIds || []}
          submitDisabled={isSelectingAll || selectionNeedsRefresh}
          onSubmittingChange={setIsBatchArchiving}
          onCancel={closeBatchArchive}
          onArchived={(archivedIds, failedIds, batch) => {
            const isCurrent = batchArchiveGeneration === batchArchiveGenerationRef.current && selectionScope === selectionScopeRef.current;
            if (isCurrent) {
              // Seed the refresh with failures before clearing successful writes.
              // Failed targets may have left this scope while the batch ran.
              if (failedIds.length) {
                closeBatchArchive();
                cancelSelectAll();
                setCheckedList(failedIds);
              } else exitBatchMode();
            }
            // Successful writes still refresh the current view. Only the batch
            // that opened this dialog may change its selection or close it.
            if (removeHistoryItemsRef.current) removeHistoryItemsRef.current([...archivedIds, ...(batch?.affectedIds || []), ...(batch?.skippedIds || [])]);
            else emitConversationGroupsChanged();
            if (!isCurrent) return;
            if (archivedIds.length) {
              showBatchArchiveFeedback({
                count: archivedIds.length,
                receipts: batch?.receipts || [],
                onViewArchived: () => navigate(getRecoveryArchivePath(conversationFilters.filter === "task" ? "task" : "dialog")),
              });
            } else message.info(t("chat.batchArchiveStateChanged"));
          }}
        />
        <ConversationMembershipModal conversation={movingConversation?.conversation_id ? { conversationId: movingConversation.conversation_id, groupId: movingConversation.group_id, title: movingConversation.display_name, isTaskConv: Boolean(movingConversation.is_task_conv) } : null} onClose={() => setMovingConversation(null)} />
        {hasGlobalToolbar && <div className="record-global-header record-header-top">
          <div className="record-group-title">{t("chat.conversationGroupPinned")}</div>
          {toolbarActions}
        </div>}
        {hasGlobalToolbar && batchSelectRow}
        {splitSections && <div className={showBatchExport ? "export-checkbox-group" : undefined}>
          {renderItem(true)}
          {groupSection?.(showBatchExport ? { checkedIds: checkedList, matchingGroupMemberIds, onToggle: toggleBatchConversation, onToggleMany: toggleBatchConversations, onInvalidate: invalidateBatchSelection, beginSelection: beginGroupSelection } : undefined, [conversationFilters.filter], conversationFilters.sources?.join(","))}
        </div>}
        {!hideHeader && (
          <div className="record-header">
            {(!compact || showBatchActions || showOrganizerEntry) && (
              <div className={classnames("record-header-top", { "record-header-top--organizer": showOrganizerEntry })}>
                <div className="list-title">
                  {compact ? t("chat.conversationGroupRecent") : title || t("chat.chatHistory")}
                </div>
                {showOrganizerEntry && <ConversationGroups key={conversationFilters.filter} isTaskConv={conversationFilters.filter === "task"} mode="organizer" onChanged={emitConversationGroupsChanged} />}
                {!compact && toolbarActions}
              </div>
            )}
            {!hideSearch && (
              <div className="record-toolbar">
                <Search
                  className="record-toolbar-search"
                  placeholder={t("chat.searchConversation")}
                  allowClear
                  onSearch={(value: string) => {
                    getHistory({ searchText: value, isFirst: true });
                    setKeyword(value.trim());
                  }}
                />
              </div>
            )}
          </div>
        )}
        {!hasGlobalToolbar && batchSelectRow}
        <div className="record-list" id={compact && groupSection ? undefined : scrollableTargetId}>
          {!isHistoryLoading && !historyList?.length && !(showBatchExport && compact && groupSection) ? (
            <div className="record-empty" role="status">
              {t("chat.noConversations")}
            </div>
          ) : (
            <InfiniteScroll
              key={historyRevision}
              dataLength={historyList?.length || 0}
              next={() => getHistory({ isMore: true })}
              hasMore={!!pageToken}
              loader={historyPageFailed
                ? <Button type="link" onClick={() => getHistory({ isMore: true })}>{t("common.retry")}</Button>
                : isHistoryLoading ? <Spin /> : null}
              scrollableTarget={scrollableTargetId}
            >
              {showBatchExport ? (
                <div className="export-checkbox-group">
                  {renderItem(splitSections ? false : undefined)}
                </div>
              ) : (
                renderItem(splitSections ? false : undefined)
              )}
            </InfiniteScroll>
          )}
        </div>
      </div>
      </DndContext>
    );
  },
);

export default RecordList;
