import { useEffect, useRef, useState } from "react";
import { CheckOutlined, HistoryOutlined, LoadingOutlined, SearchOutlined } from "@ant-design/icons";
import { Button, Input, Popover } from "antd";
import { getDocumentConversations, type DocumentConversation } from "./history";

interface Props {
  dataset: string;
  document: string;
  active?: string;
  zh: boolean;
  onSelect: (row: DocumentConversation) => Promise<boolean>;
}

export default function HistoryMenu({ dataset, document, active, zh, onSelect }: Props) {
  const [open, setOpen] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [query, setQuery] = useState("");
  const [rows, setRows] = useState<DocumentConversation[]>([]);
  const [state, setState] = useState<"loading" | "ready" | "failed">("loading");
  const [opening, setOpening] = useState("");
  const [openFailed, setOpenFailed] = useState(false);
  const selection = useRef(0);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    getDocumentConversations(dataset, document, controller.signal).then(items => {
      if (controller.signal.aborted) return;
      setRows(items);
      setState("ready");
    }).catch(() => { if (!controller.signal.aborted) setState("failed"); });
    return () => controller.abort();
  }, [open, dataset, document, attempt]);

  const label = zh ? "历史对话" : "Chat history";
  const term = query.trim().toLocaleLowerCase();
  const matches = rows.filter(row => [row.display_name, row.summary].some(value => value?.toLocaleLowerCase().includes(term)));
  const changeOpen = (value: boolean) => {
    setOpen(value);
    if (value) {
      setQuery("");
      setState("loading");
      setOpenFailed(false);
    }
  };
  const select = async (row: DocumentConversation) => {
    const version = ++selection.current;
    setOpening(row.conversation_id);
    setOpenFailed(false);
    const success = await onSelect(row);
    if (selection.current !== version) return;
    setOpening("");
    if (success) setOpen(false);
    else setOpenFailed(true);
  };

  return <Popover trigger="click" placement="bottomRight" open={open} onOpenChange={changeOpen} content={
    <section className="document-chat-history" aria-label={label}>
      <Input allowClear prefix={<SearchOutlined aria-hidden />} value={query} onChange={event => setQuery(event.target.value)}
        aria-label={zh ? "搜索历史对话" : "Search chat history"} placeholder={zh ? "搜索标题或摘要" : "Search titles or summaries"} />
      {state === "loading" && <p role="status"><LoadingOutlined aria-hidden spin /> {zh ? "正在加载历史对话…" : "Loading history…"}</p>}
      {state === "failed" && <p role="alert">{zh ? "历史对话加载失败" : "Could not load history"} <Button size="small" aria-label={zh ? "重试" : "Retry"} onClick={() => {
        setState("loading"); setAttempt(value => value + 1);
      }}>{zh ? "重试" : "Retry"}</Button></p>}
      {openFailed && <p role="alert">{zh ? "打开失败，请重试" : "Could not open this chat. Please try again."}</p>}
      {state === "ready" && (matches.length ? <div className="document-chat-history__list">{matches.map(row =>
        <button type="button" key={row.conversation_id} aria-current={row.conversation_id === active || undefined}
          onClick={() => void select(row)} disabled={opening === row.conversation_id}>
          {row.conversation_id === active && <CheckOutlined aria-hidden className="document-chat-history__selected" />}
          <strong title={row.display_name}>{row.display_name}</strong>
          <span className="document-chat-history__excerpt">{row.summary}</span>
          <time dateTime={row.update_time}>{new Date(row.update_time).toLocaleString(zh ? "zh-CN" : "en")}</time>
          {opening === row.conversation_id && <small role="status"><LoadingOutlined aria-hidden spin /> {zh ? "正在打开…" : "Opening…"}</small>}
        </button>)}</div> : <p>{term ? (zh ? "未找到相关对话" : "No matching conversations") : (zh ? "暂无历史对话" : "No conversations yet")}</p>)}
    </section>
  }><Button type="text" size="small" icon={<HistoryOutlined aria-hidden />} aria-label={label} aria-expanded={open}>{label}</Button></Popover>;
}
