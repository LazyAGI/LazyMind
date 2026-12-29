import { useCallback, useEffect, useRef, useState } from "react";
import { DownOutlined, RightOutlined } from "@ant-design/icons";
import { Button, Checkbox, Empty } from "antd";
import {
  listSkillOrganizeApprovals,
  resolveSkillOrganizeApprovals,
  type SkillOrganizeApprovalItem,
  type SkillOrganizeApprovalTask,
} from "../../skillApi";
import { StatusMark, type StatusKind } from "./OriginMark";
import SkillModuleState from "./SkillModuleState";
import "./skillDraftReview.scss";

interface Props {
  t: (key: string, options?: Record<string, unknown>) => string;
  hiddenRequestId?: string;
  expanded: boolean;
  refreshToken: number;
  onExpandedChange: (expanded: boolean) => void;
  onApplied?: () => void | Promise<void>;
  onPendingCountChange?: (count: number) => void;
  onApplyingChange?: (busy: boolean) => void;
}

const typeLabel = (type: string) => {
  if (type === "merge") return "admin.memorySkillOrganizeApprovalMerge";
  if (type === "delete_duplicate") return "admin.memorySkillOrganizeApprovalDelete";
  return "admin.memorySkillOrganizeApprovalRefactor";
};

const typeKind = (type: string): StatusKind => {
  if (type === "merge") return "merge";
  if (type === "delete_duplicate") return "delete";
  return "refactor";
};

type ApprovalRow = { task: SkillOrganizeApprovalTask; item: SkillOrganizeApprovalItem };
const rowKey = (task: SkillOrganizeApprovalTask, item: SkillOrganizeApprovalItem) => JSON.stringify([task.requestId, item.id]);
const requestFailed = "admin.memorySkillOrganizeApprovalRequestFailed";
const expectedStatus = { accept: "accepted", reject: "rejected", revoke: "pending" };

export default function SkillOrganizeApprovalPanel({
  t,
  hiddenRequestId = "",
  expanded,
  refreshToken,
  onExpandedChange,
  onApplied,
  onPendingCountChange,
  onApplyingChange,
}: Props) {
  const [tasks, setTasks] = useState<SkillOrganizeApprovalTask[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState<{ succeeded: number; failed: number }>();
  const [requestErrors, setRequestErrors] = useState(new Map<string, { status: string; message: string }>());
  const reloadSequence = useRef(0);
  const applying = useRef(false);
  const [openItems, setOpenItems] = useState<Set<string>>(new Set());
  const [selectedPending, setSelectedPending] = useState<Set<string>>(new Set());
  const [selectedAccepted, setSelectedAccepted] = useState<Set<string>>(new Set());

  const reload = useCallback(async () => {
    const sequence = ++reloadSequence.current;
    setLoading(true);
    setError("");
    try {
      const next = await listSkillOrganizeApprovals();
      if (sequence !== reloadSequence.current) return;
      setTasks(next);
      const keysFor = (status: string) => new Set(next.flatMap((task) =>
        task.requestId === hiddenRequestId ? [] :
          task.items.filter((item) => item.status === status).map((item) => rowKey(task, item)),
      ));
      const pendingKeys = keysFor("pending");
      const acceptedKeys = keysFor("accepted");
      setSelectedPending((previous) => new Set([...previous].filter((key) => pendingKeys.has(key))));
      setSelectedAccepted((previous) => new Set([...previous].filter((key) => acceptedKeys.has(key))));
    } catch {
      if (sequence === reloadSequence.current) setError(requestFailed);
    } finally {
      if (sequence === reloadSequence.current) setLoading(false);
    }
  }, [hiddenRequestId]);

  useEffect(() => {
    void reload();
    return () => { reloadSequence.current += 1; };
  }, [reload, refreshToken]);

  const visible = tasks.filter((task) => task.requestId !== hiddenRequestId && (task.items.length > 0 || task.error));
  const rows = visible.flatMap((task) => task.items.map((item) => ({ task, item })));
  const pending = rows.filter(({ item }) => item.status === "pending");
  const accepted = rows.filter(({ item }) => item.status === "accepted");
  const pendingSelection = pending.filter(({ task, item }) => selectedPending.has(rowKey(task, item)));
  const acceptedSelection = accepted.filter(({ task, item }) => selectedAccepted.has(rowKey(task, item)));
  useEffect(() => { onPendingCountChange?.(pending.length); }, [pending.length, onPendingCountChange]);
  useEffect(() => { onApplyingChange?.(busy); }, [busy, onApplyingChange]);

  const toggle = (bucket: "pending" | "accepted", key: string, checked: boolean) => {
    const update = bucket === "pending" ? setSelectedPending : setSelectedAccepted;
    update((previous) => {
      const next = new Set(previous);
      if (checked) next.add(key);
      else next.delete(key);
      return next;
    });
  };

  const resolve = async (action: "accept" | "reject" | "revoke", selection: ApprovalRow[]) => {
    if (applying.current || !selection.length) return;
    applying.current = true;
    reloadSequence.current += 1;
    setBusy(true);
    setNotice(undefined);
    setError("");
    const groups = new Map<string, ApprovalRow[]>();
    const changed = new Map<string, string>();
    const unresolved = new Map<string, { status: string; message: string }>();
    for (const row of selection) {
      const requestId = row.task.requestId;
      const group = groups.get(requestId) ?? [];
      group.push(row);
      groups.set(requestId, group);
    }
    let succeeded = 0;
    try {
      for (const [requestId, group] of groups) {
        const ids = group.map(({ item }) => item.id);
        const results = await resolveSkillOrganizeApprovals(requestId, ids, action).catch(() => []);
        const byId = new Map(results.map((result) => [result.id, result]));
        for (const { task, item } of group) {
          const result = byId.get(item.id);
          const key = rowKey(task, item);
          if (result?.status === expectedStatus[action] && !result.error) {
            succeeded += 1;
            changed.set(key, result.status);
          } else if (result?.status === "stale" && action === "accept") {
            changed.set(key, "stale");
          } else {
            unresolved.set(key, { status: item.status, message: result?.error || "" });
          }
        }
      }
      setTasks((previous) => previous.map((task) => ({
        ...task,
        items: task.items.flatMap((item) => {
          const status = changed.get(rowKey(task, item));
          if (status === "rejected") return [];
          return status ? [{ ...item, status, error: "" }] : [item];
        }),
      })));
      setSelectedPending((previous) => new Set([...previous].filter((key) => !changed.has(key))));
      setSelectedAccepted((previous) => new Set([...previous].filter((key) => !changed.has(key))));
      setRequestErrors((previous) => {
        const next = new Map(previous);
        for (const { task, item } of selection) next.delete(rowKey(task, item));
        for (const [key, failure] of unresolved) next.set(key, failure);
        return next;
      });
      setNotice({ succeeded, failed: selection.length - succeeded });
      await reload();
      if (succeeded) await onApplied?.();
    } catch {
      setError(requestFailed);
    } finally {
      applying.current = false;
      setBusy(false);
    }
  };

  if (!expanded) return null;

  const renderItem = (task: SkillOrganizeApprovalTask, item: SkillOrganizeApprovalItem, bucket: "pending" | "accepted") => {
    const key = rowKey(task, item);
    const name = item.targetName || item.sourceKeys[0] || item.id;
    const hasContent = bucket === "pending" && Boolean(item.content);
    const open = openItems.has(key);
    const label = t(open ? "common.collapse" : "common.expand");
    const stale = item.status === "stale";
    const failure = requestErrors.get(key);
    const reason = item.error || (failure?.status === item.status ? failure.message || t(requestFailed) : "");
    const selected = bucket === "pending" ? selectedPending : selectedAccepted;
    return (
      <article key={key} className="skill-draft-review__package">
        <header>
          <Checkbox
            aria-label={name}
            checked={!stale && selected.has(key)}
            disabled={busy || loading || stale}
            onChange={(event) => toggle(bucket, key, event.target.checked)}
          >
            {name}
          </Checkbox>
          <StatusMark kind={typeKind(item.type)}>{t(typeLabel(item.type))}</StatusMark>
          {stale ? <StatusMark kind="failed">{t("admin.memorySkillOrganizeApprovalStale")}</StatusMark> : null}
          {item.deleteKeys.length ? <span>{t("admin.memorySkillOrganizeApprovalSources", { keys: item.deleteKeys.join("、") })}</span> : null}
          {item.dependsOn.length ? <span>{t("admin.memorySkillOrganizeApprovalDepends", { ids: item.dependsOn.join("、") })}</span> : null}
          {hasContent && (
            <Button
              type="text"
              size="small"
              className="skill-draft-review__toggle"
              aria-expanded={open}
              aria-label={`${label} ${name}`}
              icon={open ? <DownOutlined /> : <RightOutlined />}
              onClick={() => setOpenItems((previous) => {
                const next = new Set(previous);
                if (next.has(key)) next.delete(key);
                else next.add(key);
                return next;
              })}
            >
              {label}
            </Button>
          )}
        </header>
        {stale ? <SkillModuleState tone="warning">{t("admin.memorySkillOrganizeApprovalStaleHint")}</SkillModuleState> :
          reason ? <SkillModuleState tone="warning">{reason}</SkillModuleState> : null}
        {hasContent && open && (
          <div className="skill-draft-review__file">
            <pre><code>{item.content}</code></pre>
          </div>
        )}
      </article>
    );
  };

  return (
    <section className="skill-draft-review" aria-label={t("admin.memorySkillOrganizeApprovalTitle")}>
      <header className="skill-draft-review__header">
        <div>
          <h3>{t("admin.memorySkillOrganizeApprovalTitle")}</h3>
          <p>{t("admin.memorySkillOrganizeApprovalDescription")}</p>
        </div>
        <Button onClick={() => onExpandedChange(false)} disabled={busy}>{t("common.close")}</Button>
      </header>
      <div className="skill-draft-review__actions">
        <Checkbox
          disabled={busy || loading || !pending.length}
          checked={pending.length > 0 && pendingSelection.length === pending.length}
          indeterminate={pendingSelection.length > 0 && pendingSelection.length < pending.length}
          onChange={(event) => setSelectedPending(event.target.checked ? new Set(pending.map(({ task, item }) => rowKey(task, item))) : new Set())}
        >
          {t("admin.memorySkillOrganizeApprovalSelectAll")}
        </Checkbox>
        <Button onClick={() => void reload()} disabled={loading || busy}>{t("admin.memorySkillOrganizeApprovalReload")}</Button>
        <Button type="primary" loading={busy} disabled={loading || !pendingSelection.length} onClick={() => void resolve("accept", pendingSelection)}>
          {t("admin.memorySkillOrganizeApprovalAccept", { count: pendingSelection.length })}
        </Button>
        <Button danger disabled={busy || loading || !pendingSelection.length} onClick={() => void resolve("reject", pendingSelection)}>
          {t("admin.memorySkillOrganizeApprovalReject", { count: pendingSelection.length })}
        </Button>
      </div>
      {error ? <SkillModuleState tone="error">{error.startsWith("admin.") ? t(error) : error}</SkillModuleState> : null}
      {notice ? <SkillModuleState tone={notice.failed > 0 ? "warning" : "success"}>{t("admin.memorySkillOrganizeApprovalResult", notice)}</SkillModuleState> : null}
      {loading ? <SkillModuleState tone="loading">{t("admin.memorySkillDraftReviewLoading")}</SkillModuleState> : null}
      {!loading && !visible.length ? <Empty description={t("admin.memorySkillOrganizeApprovalEmpty")} /> : null}
      {visible.map((task) => (
        <div key={task.requestId} className="skill-draft-review__task">
          <h4>{t("admin.memorySkillOrganizeApprovalTask", { id: task.requestId })}</h4>
          {task.error ? <SkillModuleState tone="error">{task.error}</SkillModuleState> : null}
          {task.items.filter((item) => item.status !== "accepted").map((item) => renderItem(task, item, "pending"))}
        </div>
      ))}
      {accepted.length ? (
        <div>
          <div className="skill-draft-review__actions">
            <Checkbox
              disabled={busy || loading}
              checked={acceptedSelection.length === accepted.length}
              indeterminate={acceptedSelection.length > 0 && acceptedSelection.length < accepted.length}
              onChange={(event) => setSelectedAccepted(event.target.checked ? new Set(accepted.map(({ task, item }) => rowKey(task, item))) : new Set())}
            >
              {t("admin.memorySkillOrganizeApprovalSelectAccepted")}
            </Checkbox>
            <span>{t("admin.memorySkillOrganizeApprovalAccepted")}</span>
            <Button disabled={busy || loading || !acceptedSelection.length} onClick={() => void resolve("revoke", acceptedSelection)}>
              {t("admin.memorySkillOrganizeApprovalRevoke", { count: acceptedSelection.length })}
            </Button>
          </div>
          {accepted.map(({ task, item }) => renderItem(task, item, "accepted"))}
        </div>
      ) : null}
    </section>
  );
}
