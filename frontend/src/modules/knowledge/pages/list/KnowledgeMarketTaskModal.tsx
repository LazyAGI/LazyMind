import OverflowTooltip from "@/modules/knowledge/components/OverflowTooltip";
import { useEffect, useRef, useState, type MouseEvent } from "react";
import { Button, Empty, Modal, Popconfirm, Progress, Table, Typography, message } from "antd";
import { MinusOutlined, PlusOutlined } from "@ant-design/icons";
import type { ColumnsType } from "antd/es/table";
import { useTranslation } from "react-i18next";
import { cancelKnowledgeMarketTask, deleteKnowledgeMarketTask, retryKnowledgeMarketTask, type KnowledgeMarketTaskListItem } from "@/modules/knowledge/api/knowledgeMarket";
import type { KnowledgeMarketTasksQuery } from "./useKnowledgeMarketTasks";
import { getKnowledgeMarketTaskPercent, isKnowledgeMarketTaskCompleted, isKnowledgeMarketTaskFailed, isKnowledgeMarketTaskPartiallyFailed } from "./knowledgeMarketTaskState";
import KnowledgeMarketTaskFiles from "./KnowledgeMarketTaskFiles";
import KnowledgeMarketTaskPagination from "./KnowledgeMarketTaskPagination";
import "./KnowledgeMarketTaskModal.scss";
import ProcessingTaskPanel from "./ProcessingTaskPanel";
import type { ProcessingTasksQuery } from "./useProcessingTasks";

type TaskRow = KnowledgeMarketTaskListItem;
interface KnowledgeMarketTaskModalProps {
  open: boolean;
  processingQuery?: ProcessingTasksQuery;
  query: KnowledgeMarketTasksQuery;
  onClose: () => void;
  onTasksChanged: (retriedTask?: { name: string; index?: boolean }) => void;
}
function toTaskState(task: TaskRow) {
  return { jobType: task.job_type, jobStatus: task.job_status, stage: task.stage, overallPercent: task.overall_percent, progress: task.progress, displayState: task.display_state };
}
function displayState(task: TaskRow) {
  const value = toTaskState(task);
  return task.display_state || (isKnowledgeMarketTaskPartiallyFailed(value) ? "partial_failed" : isKnowledgeMarketTaskFailed(value) ? "failed" : isKnowledgeMarketTaskCompleted(value) ? "done" : task.job_status === "pending" ? "pending" : "processing");
}

export default function KnowledgeMarketTaskModal({ open, query, processingQuery, onClose, onTasksChanged }: KnowledgeMarketTaskModalProps) {
  const { t } = useTranslation();
  const [tab, setTab] = useState("processing");
  const showProcessing = !!processingQuery && tab === "processing";
  const [messageApi, messageHolder] = message.useMessage();
  const { data, setPage, refresh, loading, queryFailed } = query;
  const [expanded, setExpanded] = useState<string>();
  const [busyJob, setBusyJob] = useState<string>();
  const [bodyHeight, setBodyHeight] = useState(440);
  const [table, setTable] = useState<HTMLDivElement | null>(null);
  const tableRef = useRef<HTMLDivElement | null>(null);
  const busy = useRef(false);
  const mounted = useRef(false);
  const session = useRef(0);
  const followJob = useRef<string>();
  const warned = useRef(false);
  const tasks = (data?.items || []).map((task) => queryFailed ? { ...task, display_state: "unknown", can_cancel: false, can_cancel_index: false, can_retry: false, can_delete: false } : task);
  const queryFailedHint = t(data ? "knowledge.taskQueryFailedHint" : "knowledge.taskInitialQueryFailedHint");

  useEffect(() => { tableRef.current = table; }, [table]);
  useEffect(() => { mounted.current = open; session.current += 1; if (!open) setBusyJob(undefined); return () => { mounted.current = false; session.current += 1; }; }, [open]);
  useEffect(() => {
    if (!open || !data || queryFailed) return;
    if (followJob.current && (data.items || []).some((task) => task.job_id === followJob.current)) {
      setExpanded(followJob.current);
      followJob.current = undefined;
      tableRef.current?.querySelector(".ant-table-body")?.scrollTo?.({ top: 0 });
    } else {
      setExpanded((value) => value && (data.items || []).some((task) => task.job_id === value) ? value : undefined);
    }
  }, [open, data, queryFailed]);

  useEffect(() => {
    if (open && queryFailed && !warned.current) void messageApi.warning(queryFailedHint);
    warned.current = open && queryFailed;
  }, [open, queryFailed, queryFailedHint, messageApi]);

  useEffect(() => {
    if (!open || !table) return;
    const content = table.closest<HTMLElement>(".ant-modal-content");
    const footer = content?.querySelector<HTMLElement>(".ant-modal-footer");
    if (!content || !footer) return;
    const measure = () => {
      const maxHeight = Math.min(704, window.innerHeight - 32);
      const top = table.getBoundingClientRect().top - content.getBoundingClientRect().top;
      setBodyHeight(Math.max(0, maxHeight - top - footer.offsetHeight - 44));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(content);
    observer.observe(table);
    observer.observe(footer);
    window.addEventListener("resize", measure);
    return () => { observer.disconnect(); window.removeEventListener("resize", measure); };
  }, [open, table, tab]);

  const runAction = async (task: TaskRow, action: "delete" | "retry" | "cancel" | "cancelIndex") => {
    if (busy.current) return;
    const actionSession = session.current;
    const isCurrent = () => mounted.current && session.current === actionSession;
    busy.current = true;
    setBusyJob(task.job_id);
    try {
      if (action === "delete") {
        await deleteKnowledgeMarketTask(task.job_id);
      } else if (action === "retry") {
        const next = await retryKnowledgeMarketTask(task.job_id);
        if (!isCurrent()) return;
        if (next.job_id === task.job_id && next.state === "succeeded") {
          onTasksChanged();
          return;
        }
        const indexRetry = displayState(task) === "done" && ["failed", "partial_failed", "unknown"].includes(task.index_progress?.state || "");
        const parentJobId = next.parent_job_id || (indexRetry ? task.job_id : undefined);
        followJob.current = parentJobId || next.job_id;
        if (!parentJobId) {
          setExpanded(undefined);
          setPage(1);
        }
        onTasksChanged({ name: task.name || t("knowledge.taskTypeUpdateAll"), index: Boolean(parentJobId) });
        return;
      } else {
        const index = action === "cancelIndex";
        const result = index ? await cancelKnowledgeMarketTask(task.job_id, "index") : await cancelKnowledgeMarketTask(task.job_id);
        if (!isCurrent()) return;
        const counts = { canceled: result.canceled, running: result.running, unknown: result.unknown };
        if (index) {
          const outcome = t("knowledge.marketIndexCancelResult", counts);
          void messageApi.info(result.stop_requested ? `${t("knowledge.marketIndexStopRequested")} ${outcome}` : outcome);
        } else {
          void messageApi.info(result.stop_requested ? t("knowledge.taskStopRequested") : t("knowledge.taskCancelResult", counts));
        }
      }
      if (!isCurrent()) return;
      if (action === "delete") void messageApi.success(t("knowledge.taskDeleteSuccess"));
      onTasksChanged();
    } catch {
      if (isCurrent()) void messageApi.warning(t(action === "cancel" || action === "cancelIndex" ? "knowledge.taskCancelUnavailable" : "knowledge.taskActionFailed"));
    } finally {
      busy.current = false;
      if (isCurrent()) setBusyJob(undefined);
    }
  };
  const columns: ColumnsType<TaskRow> = [
    { title: t("knowledge.taskName"), dataIndex: "name", ellipsis: true, render: (name: string, task) => {
      const label = name || (task.job_type === "knowledge_market_update_all" ? t("knowledge.taskTypeUpdateAll") : "-");
      if (task.dataset_deleted) return <span>{label} · {t("knowledge.deletedDataset")}</span>;
      return query.canOpenDataset && task.dataset_id ? <OverflowTooltip title={label}><Typography.Link className="market-task-name" href={`/lib/knowledge/detail/${encodeURIComponent(task.dataset_id)}`}>{label}</Typography.Link></OverflowTooltip> : <OverflowTooltip title={label}><span>{label}</span></OverflowTooltip>;
    } },
    { title: t("knowledge.taskType"), dataIndex: "job_type", width: 96, render: (kind: string) => t(kind === "knowledge_market_install" ? "knowledge.taskTypeInstall" : kind === "knowledge_market_update" ? "knowledge.taskTypeUpdate" : "knowledge.taskTypeUpdateAll") },
    { title: t("knowledge.status"), width: 176, render: (_, task) => <span className={`market-task-state ${displayState(task)}`}>{t(`knowledge.taskState_${displayState(task)}`)}</span> },
    { title: t("knowledge.taskProgress"), width: 136, render: (_, task) => {
      const state = displayState(task);
      const percent = Math.min(100, Math.max(0, getKnowledgeMarketTaskPercent(toTaskState(task))));
      const color = state === "failed" ? "#f54a45" : ["partial_failed", "partial_canceled", "blocked"].includes(state) ? "#faad14" : ["unknown", "canceled"].includes(state) ? "#8f959e" : "#1677ff";
      const index = task.index_progress;
      return <div>
        {index && <Typography.Text className="market-task-progress-label" type="secondary">{t("knowledge.marketTextProgress")}</Typography.Text>}
        <div className="market-task-progress"><Progress percent={percent} showInfo={false} size="small" strokeColor={color} /><span>{percent}%</span></div>
        {index && <div className="market-task-index-progress">
          <Typography.Text className="market-task-progress-label" type={index.state === "failed" && !queryFailed ? "danger" : "secondary"}>
            {t(`knowledge.marketIndexState_${queryFailed ? "unknown" : index.state}`)}
          </Typography.Text>
          {!queryFailed && <Typography.Text className="market-task-progress-label" type="secondary">
            {t("knowledge.marketIndexProgress", { done: index.done, total: index.total })}
            {index.failed > 0 && ` · ${t("knowledge.marketIndexFailures", { count: index.failed })}`}
          </Typography.Text>}
        </div>}
      </div>;
    } },
    { title: t("knowledge.taskCreatedAt"), dataIndex: "created_at", width: 184, render: (value: string) => value ? new Date(value).toLocaleString() : "-" },
    { title: t("common.actions"), width: 210, align: "center", render: (_, task) => <div className="market-task-actions">
      {task.can_cancel_index === true && displayState(task) === "done" && <Popconfirm title={t("knowledge.marketIndexCancelTitle")} description={t("knowledge.marketIndexCancelHint")} disabled={!!busyJob} onConfirm={() => runAction(task, "cancelIndex")}>
        <Button size="small" disabled={!!busyJob} loading={busyJob === task.job_id}>{t("knowledge.marketIndexCancel")}</Button>
      </Popconfirm>}
      <div>{task.can_cancel === true ? <Popconfirm title={t("knowledge.taskCancelTitle")} description={t("knowledge.taskCancelHint")} disabled={!!busyJob} onConfirm={() => runAction(task, "cancel")}>
        <Button size="small" disabled={!!busyJob} loading={busyJob === task.job_id} aria-label={t(["pending", "running"].includes(task.job_status) ? "knowledge.taskStopFollowing" : "knowledge.taskCancelWaiting")}>{t("knowledge.taskFileStatus_canceled")}</Button>
      </Popconfirm> : task.can_delete === true && <Popconfirm title={t("knowledge.taskDeleteConfirm")} description={t("knowledge.taskDeleteHint")} disabled={!!busyJob} onConfirm={() => runAction(task, "delete")}>
        <Button size="small" danger disabled={!!busyJob}>{t("common.delete")}</Button>
      </Popconfirm>}</div>
      <div>{task.can_retry === true && <Button size="small" loading={busyJob === task.job_id} disabled={!!busyJob} onClick={() => void runAction(task, "retry")}>{t("knowledge.taskRetry")}</Button>}</div>
    </div> },
  ];
  return <Modal className="knowledge-market-task-modal" width={1100} open={open} title={t("knowledge.backgroundTasks")} onCancel={onClose} destroyOnHidden footer={showProcessing ? null : <KnowledgeMarketTaskPagination scope="tasks" page={data?.page || 1} total={data?.total || 0} disabled={loading || !!busyJob} onChange={(value) => { setPage(value); setExpanded(undefined); refresh(); }} />}>
    {messageHolder}
    {processingQuery && <div className="knowledge-task-tabs" role="tablist" aria-label="后台任务类型">
      <button type="button" role="tab" aria-selected={showProcessing} onClick={() => setTab("processing")}>文档处理</button>
      <button type="button" role="tab" aria-selected={!showProcessing} onClick={() => setTab("market")}>安装与更新</button>
    </div>}
    {showProcessing ? <ProcessingTaskPanel query={processingQuery!} /> : <div className="market-task-table" ref={setTable}>
      <Table<TaskRow> rowKey="job_id" columns={columns} dataSource={tasks} loading={loading} pagination={false} tableLayout="fixed" locale={{ emptyText: <Empty description={queryFailed ? queryFailedHint : t("knowledge.taskEmpty")} /> }} rowClassName={(task: TaskRow) => expanded === task.job_id ? "market-task-selected" : ""} scroll={{ x: 1030, y: bodyHeight }} expandable={{
        columnWidth: 48,
        expandedRowKeys: expanded ? [expanded] : [],
        onExpand: (value: boolean, task: TaskRow) => setExpanded(value ? task.job_id : undefined),
        expandIcon: ({ expanded: isExpanded, onExpand, record }: { expanded: boolean; onExpand: (record: TaskRow, event: MouseEvent<HTMLElement>) => void; record: TaskRow }) => <button type="button" className="market-task-expand" aria-label={`${t(isExpanded ? "knowledge.taskCollapse" : "knowledge.taskExpand")} ${record.name || t("knowledge.taskTypeUpdateAll")}`} aria-expanded={isExpanded} onClick={(event) => onExpand(record, event)}>{isExpanded ? <MinusOutlined /> : <PlusOutlined />}</button>,
        expandedRowRender: (task: TaskRow) => <KnowledgeMarketTaskFiles key={task.job_id} task={task} height={Math.max(358, bodyHeight - tasks.length * 48)} busy={!!busyJob} onRetry={() => void runAction(task, "retry")} />,
      }} />
    </div>}
  </Modal>;
}
