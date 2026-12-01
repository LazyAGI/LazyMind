import { useMemo, useState } from "react";
import { CheckCircleOutlined, CloseCircleOutlined, LoadingOutlined, MinusCircleOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { activityName, activityContext, activityState, parseToolActivity, resultValue, type ToolActivity } from "./activity";
import "./index.scss";

function printable(value: unknown): string {
  return typeof value === "string" ? value : JSON.stringify(value, null, 2) ?? "";
}

function Fields({ value, result = false }: { value: unknown; result?: boolean }) {
  const { t } = useTranslation();
  if (value === null || value === undefined) return <p>{t("chat.knowledgeExplainer.tools.noContent")}</p>;
  if (typeof value !== "object" || Array.isArray(value)) return <pre>{printable(value)}</pre>;
  const entries = Object.entries(value);
  const primaryKeys = new Set(["text", "content", "entries", "observation", "html", "notes", "plan", "outline", "attachments", "documents", "hits", "matches", "value", "error", "reason", "message", "css", "javascript", "items", "results", "snippet", "limitations", "status"]);
  if (result) {
    const primary = Object.fromEntries(entries.filter(([key]) => primaryKeys.has(key)));
    const metadata = Object.fromEntries(entries.filter(([key]) => !primaryKeys.has(key)));
    if (Object.keys(primary).length) return <>
      <Fields value={primary} />
      {Object.keys(metadata).length > 0 && <details className="knowledge-tool-metadata">
        <summary>{t("chat.knowledgeExplainer.tools.metadata")}</summary><Fields value={metadata} />
      </details>}
    </>;
  }
  if (!entries.length) return <p>{t("chat.knowledgeExplainer.tools.noArguments")}</p>;
  return <dl>{entries.filter(([, v]) => v !== "" && v !== null && v !== undefined).map(([key, content]) =>
    <div className="knowledge-tool-field" key={key}>
      <dt>{t(`chat.knowledgeExplainer.tools.fields.${key}`, { defaultValue: key })}</dt>
      <dd><pre>{printable(content)}</pre></dd>
    </div>)}</dl>;
}

function Activity({ item, streaming }: { item: ToolActivity; streaming: boolean }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const state = activityState(item, streaming);
  const result = resultValue(item.result);
  const value = result && typeof result === "object" ? result as Record<string, unknown> : {};
  const page = value.physical_page || item.arguments.visual_page || (item.name === "view_image" ? item.arguments.page : undefined);
  const context = activityContext(item);
  const range = item.name === "inspect_document" && item.arguments.view === "reading" && typeof value.text === "string"
    ? t("chat.knowledgeExplainer.tools.readRange", { start: Number(value.offset || 0) + 1, end: Number(value.offset || 0) + value.text.length, total: value.total_chars })
    : (item.name === "read_source" || item.name === "read") && value.offset && value.end_line
      ? t("chat.knowledgeExplainer.tools.lineRange", { start: value.offset, end: value.end_line }) : "";
  const icon = state === "running" ? <LoadingOutlined spin /> : state === "failed" ? <CloseCircleOutlined />
    : state === "done" ? <CheckCircleOutlined /> : <MinusCircleOutlined />;
  return <li><details className={`knowledge-tool knowledge-tool--${state}`}
    onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary>
      <span className="knowledge-tool-icon" aria-hidden="true">{icon}</span>
      <span className="knowledge-tool-name">{t(`chat.knowledgeExplainer.tools.names.${activityName(item.name)}`)}</span>
      {context && <span className="knowledge-tool-context" title={context}>{context}</span>}
      {range && <span className="knowledge-tool-page">{range}</span>}
      {!!page && <span className="knowledge-tool-page">{t("chat.knowledgeExplainer.tools.page", { page })}</span>}
      <span className="knowledge-tool-state">{t(`chat.knowledgeExplainer.tools.${state}`)}</span>
    </summary>
    {open && <div className="knowledge-tool-details">
      <h4>{t("chat.knowledgeExplainer.tools.arguments")}</h4>
      <Fields value={item.arguments} />
      {item.received && <><h4>{t("chat.knowledgeExplainer.tools.result")}</h4><Fields value={result} result /></>}
      {!item.received && <p>{t(`chat.knowledgeExplainer.tools.${state === "running" ? "awaiting" : "unfinished"}`)}</p>}
    </div>}
  </details></li>;
}

export default function KnowledgeToolActivity({ raw, streaming }: { raw: string; streaming: boolean }) {
  const { t } = useTranslation();
  const activities = useMemo(() => parseToolActivity(raw), [raw]);
  if (!activities.length) return null;
  return <section className="knowledge-tool-activity" aria-label={t("chat.knowledgeExplainer.tools.activity")}>
    <ol>{activities.map((item) => <Activity key={item.id} item={item} streaming={streaming} />)}</ol>
  </section>;
}
