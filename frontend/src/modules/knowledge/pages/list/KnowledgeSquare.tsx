import {
  useMemo,
  useCallback,
  useEffect,
  useRef,
  useState,
  type ChangeEvent,
  type MouseEvent,
  type ReactNode,
} from "react";
import { Tooltip, Alert, Button, Input, Modal, Select, Spin, Tag } from "antd";
import {
  AuditOutlined,
  BankOutlined,
  BookOutlined,
  BuildOutlined,
  ClockCircleOutlined,
  DatabaseOutlined,
  ExperimentOutlined,
  FileTextOutlined,
  FundOutlined,
  GlobalOutlined,
  MedicineBoxOutlined,
  SearchOutlined,
  ShoppingOutlined,
  TeamOutlined,
  ThunderboltOutlined,
} from "@ant-design/icons";
import { useTranslation } from "react-i18next";

import {
  filterOfficialKnowledgeBases,
  type KnowledgeSquareInstallStatus,
  type KnowledgeSquareType,
  type OfficialKnowledgeBase,
} from "./knowledgeSquareData";
import type { KnowledgeListState } from "./knowledgeListState";

interface KnowledgeSquareProps {
  filters: KnowledgeListState;
  onFiltersChange: (patch: Partial<KnowledgeListState>) => void;
  items: OfficialKnowledgeBase[];
  domains: Record<KnowledgeSquareType, string[]>;
  loading: boolean;
  progressByItem: Record<string, number>;
  activeJobTypeByItem: Record<string, "install" | "update">;
  onInstall: (item: OfficialKnowledgeBase) => void;
  onUpdate: (item: OfficialKnowledgeBase) => void;
  onOpen: (item: OfficialKnowledgeBase) => void;
  onQuery: (item: OfficialKnowledgeBase) => void;
  onLoadDetail: (item: OfficialKnowledgeBase) => Promise<OfficialKnowledgeBase>;
  actionDisabled?: boolean;
  actionDisabledReason?: ReactNode;
}

const iconByType: Record<string, ReactNode> = {
  law: <AuditOutlined />,
  finance: <FundOutlined />,
  government: <BankOutlined />,
  medical: <MedicineBoxOutlined />,
  education: <BookOutlined />,
  internet: <GlobalOutlined />,
  people: <TeamOutlined />,
  manufacturing: <BuildOutlined />,
  retail: <ShoppingOutlined />,
  energy: <ThunderboltOutlined />,
  evaluation: <ExperimentOutlined />,
};

function renderIcon(icon: string) {
  return iconByType[icon] || (icon ? <span>{icon}</span> : <DatabaseOutlined />);
}

function formatDate(value: string) {
  return value ? value.slice(0, 10) : "-";
}

export default function KnowledgeSquare({
  filters,
  onFiltersChange,
  items,
  domains,
  loading,
  progressByItem,
  activeJobTypeByItem,
  onInstall,
  onUpdate,
  onOpen,
  onQuery,
  onLoadDetail,
  actionDisabled = false,
  actionDisabledReason,
}: KnowledgeSquareProps) {
  const { t } = useTranslation();
  const { squareType: type, squareDomain: domain, squareStatus: status, squareKeyword: keyword } = filters;
  const [detailItem, setDetailItem] = useState<OfficialKnowledgeBase | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState(false);
  const detailRequestRef = useRef(0);
  const detailAction = useRef<OfficialKnowledgeBase>();
  const detailActive = Boolean(
    detailItem && (detailItem.active || progressByItem[detailItem.id] !== undefined),
  );

  const actionLabel = (item: OfficialKnowledgeBase, active: boolean) => {
    if (active) {
      const jobType = activeJobTypeByItem[item.id];
      return t(
        jobType === "update"
          ? "knowledge.updating"
          : jobType === "install"
            ? "knowledge.installing"
            : "knowledge.processing",
      );
    }
    return item.installed ? t("knowledge.checkForUpdates") : t("common.install");
  };

  const visibleItems = useMemo(
    () =>
      filterOfficialKnowledgeBases({
        items,
        type,
        domain,
        status,
        keyword,
      }),
    [domain, items, keyword, status, type],
  );

  const setActiveType = (nextType: KnowledgeSquareType) => {
    onFiltersChange({ squareType: nextType, squareDomain: "" });
  };

  const resetFilters = () => {
    onFiltersChange({ squareKeyword: "", squareStatus: "all", squareDomain: "" });
  };

  const openDetail = (item: OfficialKnowledgeBase) => {
    const requestId = ++detailRequestRef.current;
    setDetailItem(item);
    setDetailLoading(true);
    setDetailError(false);
    onLoadDetail(item)
      .then((detail) => {
        if (requestId === detailRequestRef.current) setDetailItem(detail);
      })
      .catch(() => { if (requestId === detailRequestRef.current) setDetailError(true) })
      .finally(() => {
        if (requestId === detailRequestRef.current) setDetailLoading(false);
      });
  };

  const closeDetail = useCallback(() => {
    detailRequestRef.current += 1;
    setDetailItem(null);
    setDetailLoading(false);
    setDetailError(false);
  }, []);

  useEffect(() => {
    if (detailItem?.catalogSource === "cloud" && !items.some((item) => item.id === detailItem.id && item.catalogSource === "cloud")) closeDetail();
  }, [items, detailItem, closeDetail]);

  return (
    <div className="knowledge-square-view">
      <div
        className="knowledge-square-type-tabs"
        role="tablist"
        aria-label={t("knowledge.squareTypeTabs")}
      >
        <button
          className={type === "industry" ? "is-active" : ""}
          type="button"
          role="tab"
          aria-selected={type === "industry"}
          onClick={() => setActiveType("industry")}
        >
          {t("knowledge.industryKnowledge")}
        </button>
        <button
          className={type === "evaluation" ? "is-active" : ""}
          type="button"
          role="tab"
          aria-selected={type === "evaluation"}
          onClick={() => setActiveType("evaluation")}
        >
          {t("knowledge.evaluationKnowledge")}
        </button>
      </div>

      <div className="knowledge-square-toolbar">
        <Input
          allowClear
          value={keyword}
          prefix={<SearchOutlined />}
          placeholder={t("knowledge.squareSearchPlaceholder")}
          aria-label={t("knowledge.squareSearchPlaceholder")}
          onChange={(event: ChangeEvent<HTMLInputElement>) =>
            onFiltersChange({ squareKeyword: event.target.value })
          }
        />
        <Select<KnowledgeSquareInstallStatus>
          value={status}
          aria-label={t("knowledge.installStatus")}
          options={[
            { value: "all", label: t("knowledge.allStatuses") },
            { value: "uninstalled", label: t("knowledge.uninstalled") },
            { value: "installed", label: t("knowledge.installed") },
            { value: "updatable", label: t("knowledge.updateAvailable") },
          ]}
          onChange={(squareStatus: KnowledgeSquareInstallStatus) => onFiltersChange({ squareStatus })}
        />
        <Button onClick={resetFilters}>{t("common.reset")}</Button>
      </div>

      <div
        className="knowledge-square-domain-tabs"
        aria-label={t("knowledge.domainFilter")}
      >
        {["", ...domains[type]].map((item) => (
          <button
            key={item || "all"}
            className={domain === item ? "is-active" : ""}
            type="button"
            onClick={() => onFiltersChange({ squareDomain: item })}
          >
            {item || t("common.all")}
          </button>
        ))}
      </div>

      <Spin spinning={loading}>
        <div className="knowledge-square-grid">
          {visibleItems.map((item) => {
            const active = item.active || progressByItem[item.id] !== undefined;
            const partiallyFailed = item.installState === "partial_failed";
            const progress = progressByItem[item.id];
            const installedVersion =
              item.installedVersion || t("knowledge.versionUnknown");
            return (
              <article
                key={`${item.catalogSource || "local"}:${item.id}`}
                className={`knowledge-square-card ${item.installed ? "is-installed" : ""}`}
                tabIndex={0}
                role="button"
                aria-label={t("knowledge.viewSquareDetail", { name: item.name })}
                data-icon={item.icon}
                onClick={() => openDetail(item)}
                onKeyDown={(event) => {
                  if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault();
                    openDetail(item);
                  }
                }}
              >
                <span className="knowledge-square-card-icon" aria-hidden="true">
                  {renderIcon(item.icon)}
                </span>
                <div className="knowledge-square-card-heading">
                  <div className="knowledge-square-card-title-line">
                    {item.catalogSource === "cloud" ? <Tag color="blue">{t("admin.memoryResourceCloud")}</Tag> : null}
                    <strong>{item.name}</strong>
                    {item.installed ? (
                      <span className="knowledge-square-installed-label">
                        {t("knowledge.installed")}
                      </span>
                    ) : null}
                  </div>
                  <span>{item.domain}</span>
                </div>
                <p>{item.desc}</p>
                <div className="knowledge-square-card-tags">
                  {item.tags.slice(0, 2).map((tag) => (
                    <span key={tag}>{tag}</span>
                  ))}
                </div>
                <div className="knowledge-square-card-meta">
                  <span>
                    <FileTextOutlined />
                    {item.source || t("knowledge.officialKnowledge")}
                  </span>
                  <span>
                    <ClockCircleOutlined />
                    {formatDate(item.updated)}
                  </span>
                  {item.installed ? (
                    <Tooltip title={t("knowledge.installedVersion")}><span>
                      {installedVersion}
                    </span></Tooltip>
                  ) : null}
                </div>
                <div className="knowledge-square-card-actions">
                  <span
                    className={
                      active || partiallyFailed || item.updateAvailable
                        ? "is-update"
                        : "is-ready"
                    }
                  >
                    <i />
                    {item.catalogSource === "cloud" ? t("admin.memoryCloudCatalog") : active
                      ? progress === undefined
                        ? t("knowledge.processing")
                        : t("knowledge.taskProgressPercent", {
                            progress,
                          })
                      : item.installed
                        ? partiallyFailed
                          ? t("knowledge.partialFailed")
                          : item.updateAvailable
                          ? t("knowledge.updateAvailable")
                          : t("knowledge.upToDate")
                        : t("knowledge.uninstalled")}
                  </span>
                  <div>
                    {item.onlineAccessUrl ? (
                      <Button
                        size="small"
                        onClick={(event: MouseEvent<HTMLElement>) => {
                          event.stopPropagation();
                          onQuery(item);
                        }}
                      >
                        {t("knowledge.onlineQuery")}
                      </Button>
                    ) : null}
                    {item.catalogSource === "cloud" ? <Button size="small" onClick={(event: MouseEvent<HTMLElement>) => { event.stopPropagation(); openDetail(item) }}>{t("admin.memoryCloudViewDetail")}</Button> : <Tooltip title={actionDisabled ? String(actionDisabledReason || "") : undefined}><Button
                      size="small"
                      type="primary"
                      loading={active}
                      disabled={active || actionDisabled}
                      onClick={(event: MouseEvent<HTMLElement>) => {
                        event.stopPropagation();
                        if (item.installed) onUpdate(item);
                        else onInstall(item);
                      }}
                    >
                      {actionLabel(item, active)}
                    </Button></Tooltip>}
                  </div>
                </div>
              </article>
            );
          })}
          {!loading && visibleItems.length === 0 ? (
            <div className="knowledge-square-empty">
              <DatabaseOutlined />
              <strong>{t("knowledge.squareEmptyTitle")}</strong>
              <span>{t("knowledge.squareEmptyDescription")}</span>
            </div>
          ) : null}
        </div>
      </Spin>

      <Modal
        className="knowledge-square-detail-modal"
        width={680}
        open={Boolean(detailItem)}
        destroyOnHidden
        title={detailItem?.name}
        centered
        afterClose={() => {
          const item = detailAction.current;
          detailAction.current = undefined;
          if (item?.installed) onUpdate(item);
          else if (item) onInstall(item);
        }}
        footer={
          detailItem ? (
            <>
              {detailItem.onlineAccessUrl ? (
                <Button onClick={() => onQuery(detailItem)}>
                  {t("knowledge.onlineQuery")}
                </Button>
              ) : null}
              {detailItem.installed ? (
                <Button onClick={() => onOpen(detailItem)}>
                  {t("common.open")}
                </Button>
              ) : null}
              {detailItem.catalogSource !== "cloud" ? <Tooltip title={actionDisabled ? String(actionDisabledReason || "") : undefined}><Button
                type="primary"
                loading={detailActive}
                disabled={detailActive || actionDisabled}
                onClick={() => {
                  if (!detailItem.installed || detailItem.prebuiltInstalled) detailAction.current = detailItem;
                  else onUpdate(detailItem);
                  closeDetail();
                }}
              >
                {actionLabel(detailItem, detailActive)}
              </Button></Tooltip> : null}
            </>
          ) : null
        }
        onCancel={closeDetail}
      >
        {detailError ? <Alert type="error" showIcon message={t("admin.memoryCloudDetailFailed")} action={<Button onClick={() => detailItem && openDetail(detailItem)}>{t("common.retry")}</Button>} /> : null}
        <Spin spinning={detailLoading}>
          {detailItem ? (
            <div className="knowledge-square-detail-content">
              <p>{detailItem.desc}</p>
              <dl>
                <div>
                  <dt>{t("knowledge.domainFilter")}</dt>
                  <dd>{detailItem.domain || "-"}</dd>
                </div>
                <div>
                  <dt>{t("knowledge.source")}</dt>
                  <dd>{detailItem.source || "-"}</dd>
                </div>
                <div>
                  <dt>{t("knowledge.updateDate")}</dt>
                  <dd>{formatDate(detailItem.updated)}</dd>
                </div>
                <div>
                  <dt>{t("knowledge.latestVersion")}</dt>
                  <dd>{detailItem.latestVersion || "-"}</dd>
                </div>
                {detailItem.installed ? (
                  <div>
                    <dt>{t("knowledge.installedVersion")}</dt>
                    <dd>
                      {detailItem.installedVersion ||
                        t("knowledge.versionUnknown")}
                    </dd>
                  </div>
                ) : null}
                {detailItem.installed ? (
                  <div>
                    <dt>{t("knowledge.updateStatus")}</dt>
                    <dd>
                      {detailItem.installState === "partial_failed"
                        ? t("knowledge.partialFailed")
                        : detailItem.updateAvailable
                          ? t("knowledge.updateAvailable")
                          : t("knowledge.upToDate")}
                    </dd>
                  </div>
                ) : null}
                {detailItem.installedAt ? (
                  <div>
                    <dt>{t("knowledge.installedAt")}</dt>
                    <dd>{formatDate(detailItem.installedAt)}</dd>
                  </div>
                ) : null}
              </dl>
              {detailItem.questions.length > 0 ? (
                <div className="knowledge-square-detail-questions">
                  <strong>{t("knowledge.exampleQuestions")}</strong>
                  {detailItem.questions.map((question) => (
                    <span key={question}>{question}</span>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}
        </Spin>
      </Modal>
    </div>
  );
}
