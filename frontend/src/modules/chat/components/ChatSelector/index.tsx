import { loadLibraryPages } from "@/modules/chat/utils/libraryPages";
import { Button, Input, message, Popover, Tooltip } from "antd";
import {
  SearchOutlined,
  CloseOutlined,
  CheckOutlined,
  PushpinFilled,
  PushpinOutlined,
} from "@ant-design/icons";
import {
  useEffect,
  useState,
  forwardRef,
  useImperativeHandle,
  useMemo,
  useRef,
  ChangeEvent,
  MouseEvent,
  ReactNode,
} from "react";
import {
  KnowledgeBaseServiceApi,
} from "@/modules/chat/utils/request";
import type { DatasetCapabilities } from "@/api/generated/core-client";
import { Dataset } from "@/api/generated/knowledge-client";
import KnowledgeIcon from "../../assets/icons/knowledge.svg?react";
import "./index.scss";

import { ChatConfig } from "../ChatConfigs";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { AgentAppsAuth, AUTH_LOGOUT_EVENT, AUTH_USER_CHANGE_EVENT } from "@/components/auth";

export interface ChatSelectorProps {
  chatConfig: ChatConfig;
  refreshKey?: number | string;
  sessionId?: string;
  onReturnFocus?: () => void;
  embeddingReady?: boolean | null;
  multimodalEmbeddingReady?: boolean | null;
  disabled?: boolean;
  locked?: boolean;
  disabledReason?: ReactNode;
  onChange?: (
    knowledgeIds: string[],
    creators: string[],
    tags: string[],
  ) => void;
}

export interface ChatSelectorImperativeProps {
  open: (triggerElement: HTMLElement) => void;
  close: () => void;
}

const ChatSelector = forwardRef<ChatSelectorImperativeProps, ChatSelectorProps>(
  (props, ref) => {
    // A conversation change must discard pending pages, search text and open menus,
    // even if the parent reuses the same refresh counter. Never put tokens in keys.
    const [session, setSession] = useState(() => ({ identity: AgentAppsAuth.getSessionIdentity(), generation: 0 }));
    useEffect(() => {
      const sync = () => {
        const identity = AgentAppsAuth.getSessionIdentity();
        setSession(previous => previous.identity === identity ? previous : { identity, generation: previous.generation + 1 });
      };
      const events = [AUTH_LOGOUT_EVENT, AUTH_USER_CHANGE_EVENT, "storage"];
      events.forEach(event => window.addEventListener(event, sync));
      sync();
      return () => events.forEach(event => window.removeEventListener(event, sync));
    }, []);
    return <ScopedSelector {...props} ref={ref} key={JSON.stringify([session.generation, props.sessionId, props.refreshKey])} />;
  },
);

function libraryCapability(item: Dataset & { capabilities?: DatasetCapabilities }) {
  const caps = item.capabilities;
  if (caps?.retrieve) return "chat.librarySemantic";
  if (caps?.retrieve === false && caps.search) return "chat.libraryKeyword";
  if (caps?.retrieve === false && caps.search === false && caps.read) return "chat.libraryRead";
  return null;
}

const ScopedSelector = forwardRef<ChatSelectorImperativeProps, ChatSelectorProps>(
  (props, ref) => {
    const {
      chatConfig,
      refreshKey,
      onReturnFocus,
      onChange,
      embeddingReady,
      multimodalEmbeddingReady,
      disabled = false,
      locked = false,
      disabledReason,
    } = props;
    const { t } = useTranslation();
    const navigate = useNavigate();
    const isAdmin = AgentAppsAuth.getUserInfo()?.role === 'system-admin';
    const isEmbeddingDisabled = embeddingReady === false || multimodalEmbeddingReady === false;
    const isSelectorDisabled = disabled || isEmbeddingDisabled;

    const buildKnowledgeDisabledReason = (): ReactNode => {
      const goConfig = (
        <a
          href="/settings?section=model_defaults"
          style={{ marginLeft: 6, color: '#fff', textDecoration: 'underline' }}
          onClick={(e: MouseEvent<HTMLAnchorElement>) => { e.preventDefault(); navigate('/settings?section=model_defaults'); }}
        >
          {t("knowledge.goToConfig")}
        </a>
      );
      if (embeddingReady === false) {
        return isAdmin
          ? <span>{t("chat.embeddingNotReadyKnowledgeAdmin")}{goConfig}</span>
          : t("chat.embeddingNotReadyKnowledge");
      }
      if (multimodalEmbeddingReady === false) {
        return isAdmin
          ? <span>{t("chat.multimodalEmbeddingNotReadyKnowledgeAdmin")}{goConfig}</span>
          : t("chat.multimodalEmbeddingNotReadyKnowledge");
      }
      return undefined;
    };
    const knowledgeDisabledReason = buildKnowledgeDisabledReason();
    const selectorDisabledReason = disabled ? disabledReason : knowledgeDisabledReason;

    const [knowledgeBaseList, setKnowledgeBaseList] = useState<Dataset[]>([]);
    const [open, setOpen] = useState(false);
    const [loadState, setLoadState] = useState<"loading" | "ready" | "failed">("loading");
    const [retry, setRetry] = useState(0);
    const knowledgeLoading = loadState === "loading";
    const [searchValue, setSearchValue] = useState("");
    const [defaultUpdatingId, setDefaultUpdatingId] = useState("");
    // The send snapshot is authoritative, including an explicitly cleared scope.
    const selectedIds = useMemo(() => mergeSelectedIds(chatConfig.knowledgeBaseId ?? []), [chatConfig.knowledgeBaseId]);
    const defaultKnowledgeId = useMemo(() => getDefaultDatasetIds(knowledgeBaseList), [knowledgeBaseList]);
    const latest = useRef({ chatConfig, onChange, refreshKey });
    latest.current = { chatConfig, onChange, refreshKey };

    useEffect(() => {
      if (isSelectorDisabled || locked) setOpen(false);
    }, [isSelectorDisabled, locked]);

    function getDefaultDatasetIds(datasets: Dataset[]) {
      return (datasets
        ?.filter((it) => it?.default_dataset)
        ?.map((k) => k.dataset_id)
        .filter(Boolean) as string[]) || [];
    }

    function mergeSelectedIds(...groups: Array<Array<string | undefined>>) {
      return [
        ...new Set(groups.flat().filter((id): id is string => Boolean(id))),
      ];
    }

    useEffect(() => {
      const hasDocumentFilters =
        (chatConfig?.creators?.length ?? 0) > 0 ||
        (chatConfig?.tags?.length ?? 0) > 0;

      if (!hasDocumentFilters) {
        return;
      }

      onChange?.(
        selectedIds,
        [],
        [],
      );
    }, [chatConfig, selectedIds, onChange]);

    useImperativeHandle(ref, () => ({
      open: () => {
        if (locked) return;
        if (isSelectorDisabled) {
          message.warning(selectorDisabledReason ?? t("chat.knowledgeBase"));
          return;
        }
        setOpen(true);
      },
      close: () => setOpen(false),
    }), [isSelectorDisabled, selectorDisabledReason, locked, t]);

    useEffect(() => {
      if (isSelectorDisabled) {
        setKnowledgeBaseList([]);
        return;
      }
      const controller = new AbortController();
      setLoadState("loading");
      setKnowledgeBaseList([]);
      loadLibraryPages(controller.signal)
        .then(datasets => {
          if (!datasets || controller.signal.aborted) return;
          setKnowledgeBaseList(datasets);
          setLoadState("ready");
          const defaults = getDefaultDatasetIds(datasets);
          if (defaults.length && latest.current.chatConfig.knowledgeBaseId === undefined) {
            latest.current.onChange?.(defaults, [], []);
          }
        })
        .catch(() => { if (!controller.signal.aborted) setLoadState("failed"); });
      return () => controller.abort();
    }, [isSelectorDisabled, retry]);

    const selected = useMemo(() => new Set(selectedIds), [selectedIds]);
    const filteredList = useMemo(() => {
      let list = [...knowledgeBaseList];
      const originalIndexMap = new Map(
        knowledgeBaseList.map((item, index) => [item.dataset_id || `idx-${index}`, index]),
      );

      if (searchValue.trim()) {
        list = list.filter((item) =>
          item.display_name?.toLowerCase().includes(searchValue.toLowerCase()),
        );
      }

      list.sort((a, b) => {
        const aDefault = !!a.default_dataset;
        const bDefault = !!b.default_dataset;
        const aSelected = selected.has(a.dataset_id || "");
        const bSelected = selected.has(b.dataset_id || "");
        const aIndex = originalIndexMap.get(a.dataset_id || "") ?? 0;
        const bIndex = originalIndexMap.get(b.dataset_id || "") ?? 0;

        if (aDefault && !bDefault) {
          return -1;
        }
        if (!aDefault && bDefault) {
          return 1;
        }

        if (aSelected && !bSelected) {
          return -1;
        }
        if (!aSelected && bSelected) {
          return 1;
        }

        return aIndex - bIndex;
      });

      return list;
    }, [knowledgeBaseList, selected, searchValue]);

    function handleItemClick(item: Dataset) {
      const datasetId = item.dataset_id;
      if (!datasetId) {
        return;
      }

      const isCurrentlySelected = selected.has(datasetId);
      const newSelectedIds = isCurrentlySelected
        ? selectedIds.filter((id) => id !== datasetId)
        : [...selectedIds, datasetId];

      onChange?.(
        newSelectedIds,
        [],
        [],
      );
    }

    async function setDefaultDatasetFn(item: Dataset) {
      const datasetId = item.dataset_id;
      const datasetName = item.display_name || "";
      if (!datasetId || defaultUpdatingId) {
        return;
      }

      const nextDefault = !item.default_dataset;
      setDefaultUpdatingId(datasetId);
      try {
        if (nextDefault) {
          await KnowledgeBaseServiceApi().datasetServiceSetDefaultDataset(
            datasetId,
            datasetName,
          );
        } else {
          await KnowledgeBaseServiceApi().datasetServiceUnsetDefaultDataset(
            datasetId,
            datasetName,
          );
        }

        if (latest.current.refreshKey !== refreshKey) return;
        setKnowledgeBaseList((previous) =>
          previous.map((knowledgeBase) =>
            knowledgeBase.dataset_id === datasetId
              ? { ...knowledgeBase, default_dataset: nextDefault }
              : knowledgeBase,
          ),
        );
      } catch (error) {
        console.error("Set default dataset failed:", error);
      } finally {
        setDefaultUpdatingId("");
      }
    }

    function renderDefaultItem(item: Dataset, isSelected: boolean) {
      if (!isSelected) {
        return null;
      }

      const isDefault = Boolean(item.default_dataset);
      const Icon = isDefault ? PushpinFilled : PushpinOutlined;
      return (
        <Tooltip
          title={isDefault ? t("chat.unpinKnowledgeBase") : t("chat.pinKnowledgeBase")}
        >
          <button type="button"
            aria-label={t(isDefault ? "chat.unpinKnowledgeBase" : "chat.pinKnowledgeBase") + " " + item.display_name}
            className={`chat-selector-pin-icon ${isDefault ? "is-pinned" : ""}`}
            disabled={Boolean(defaultUpdatingId)}
            onClick={() => void setDefaultDatasetFn(item)}
          >
            <Icon />
          </button>
        </Tooltip>
      );
    }

    const allSelected = knowledgeBaseList.length > 0 && knowledgeBaseList.every(item => selected.has(item.dataset_id || ""));
    function renderContent() {
      return (
        <div className="chat-selector-container" onKeyDown={event => {
          if (event.key !== "Escape" || event.nativeEvent.isComposing) return;
          event.stopPropagation();
          setOpen(false);
          onReturnFocus?.();
        }}>
          <div className="chat-selector-search-box">
            <Input
              suffix={<SearchOutlined style={{ color: "#999" }} />}
              placeholder={t("chat.searchKnowledge")}
              value={searchValue}
              onChange={(e: ChangeEvent<HTMLInputElement>) => setSearchValue(e.target.value)}
              className="chat-selector-search-input"
              autoFocus
              disabled={loadState !== "ready"}
            />
            <Button
              type="link"
              className="chat-selector-action-button"
              disabled={loadState !== "ready"}
              onClick={() => onChange?.(defaultKnowledgeId, [], [])}
            >
              {t("chat.reset")}
            </Button>
            <Button
              type="link"
              className="chat-selector-action-button"
              disabled={knowledgeLoading || !knowledgeBaseList.length}
              onClick={() => onChange?.(allSelected ? [] : mergeSelectedIds(knowledgeBaseList.map(item => item.dataset_id)), [], [])}
            >
              {t(allSelected ? "chat.cancelSelectAll" : "chat.selectAll")}
            </Button>
          </div>
          <div className="chat-selector-list-container">
            {filteredList.map((item) => {
              const isSelected = selected.has(item.dataset_id || "");
              const capability = libraryCapability(item);
              return (
                <div
                  key={item.dataset_id}
                  className={`chat-selector-list-item ${isSelected ? "selected" : ""} ${
                    item.default_dataset ? "defaultDataset" : ""
                  }`}
                >
                  <button type="button" aria-pressed={isSelected} onClick={() => handleItemClick(item)}>
                    <span className="chat-selector-item-label">{item.display_name}</span>
                    {capability && <span className="chat-selector-capability">{t(capability)}</span>}
                    {isSelected && <CheckOutlined aria-hidden className="chat-selector-check-icon" />}
                  </button>
                  {renderDefaultItem(item, isSelected)}
                </div>
              );
            })}
            {loadState === "failed" ? (
              <div role="alert" className="chat-selector-empty-text">
                {t("chat.libraryScopeLoadFailed")}
                <Button type="link" onClick={() => setRetry(value => value + 1)}>{t("common.retry")}</Button>
              </div>
            ) : knowledgeLoading ? (
              <div className="chat-selector-empty-text">{t("chat.loadingWait")}</div>
            ) : !filteredList?.length ? (
              <div className="chat-selector-empty-text">{t("chat.noData")}</div>
            ) : null}
          </div>
        </div>
      );
    }

    const labels = useMemo(() => new Map(knowledgeBaseList.map(item => [item.dataset_id, item.display_name])), [knowledgeBaseList]);
    const names = selectedIds.map(id => labels.get(id) || t("chat.libraryScopeUnavailable"));
    const status = isSelectorDisabled ? t("chat.libraryScopeUnavailable")
      : knowledgeLoading ? t("common.loading") : loadState === "failed" ? t("chat.libraryScopeLoadFailed") : "";
    const summary = status || names.slice(0, 2).join(" · ") + (names.length > 2 ? ` +${names.length - 2}` : "");
    return (
      <div className={names.length ? "chat-selector-scope" : "chat-selector-anchor"}>
        <Popover
          content={renderContent}
          classNames={{ root: "knowledgePopover" }}
          trigger="click"
          placement="topLeft"
          destroyOnHidden
          open={open}
          onOpenChange={(value: boolean) => { if (!locked && !isSelectorDisabled) setOpen(value); }}
        >
          <button type="button" className="chat-selector-summary"
            aria-expanded={open} aria-disabled={isSelectorDisabled || locked}
            disabled={locked || isSelectorDisabled || !names.length}
            title={status || names.join(" · ")}
          >
            <KnowledgeIcon aria-hidden />
            {t("chat.selectedLibraries")} {names.length}
            <span>{summary}</span>
          </button>
        </Popover>
        {names.length > 0 && (
          <button type="button" className="chat-selector-clear" disabled={locked}
            title={t("chat.clearSelectedLibraries")}
            aria-label={t("chat.clearSelectedLibraries")}
            onClick={() => { setOpen(false); onChange?.([], [], []); onReturnFocus?.(); }}
          >
            <CloseOutlined />
          </button>
        )}
      </div>
    );
  },
);

export default ChatSelector;
