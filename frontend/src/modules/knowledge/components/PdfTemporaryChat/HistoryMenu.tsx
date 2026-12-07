import { useEffect, useRef, useState } from "react";
import { CheckOutlined, HistoryOutlined, LoadingOutlined } from "@ant-design/icons";
import { Button, Popover } from "antd";
import { getDocumentConversationsPage, type DocumentConversation } from "./history";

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
  const [rows, setRows] = useState<DocumentConversation[]>([]);
  const [state, setState] = useState<"loading" | "ready" | "failed">("loading");
  const [nextPageToken, setNextPageToken] = useState<string>();
  const [loadingMore, setLoadingMore] = useState(false);
  const [opening, setOpening] = useState("");
  const [openFailed, setOpenFailed] = useState(false);
  const [moreFailed, setMoreFailed] = useState(false);
  const selection = useRef(0);
  const scope = useRef(0);
  useEffect(() => {
    const version = ++scope.current;
    const controller = new AbortController();
    setRows([]);
    setState("loading");
    setNextPageToken(undefined);
    getDocumentConversationsPage(dataset, document, controller.signal).then(page => {
      if (controller.signal.aborted || version !== scope.current) return;
      setRows(page.rows);
      setNextPageToken(page.nextPageToken);
      setState("ready");
    }).catch(() => { if (!controller.signal.aborted) setState("failed"); });
    return () => { ++scope.current; controller.abort(); };
  }, [dataset, document, attempt, active]);

  const label = zh ? "历史对话" : "Chat history";
  const changeOpen = (value: boolean) => {
    setOpen(value);
    if (value) {
      setOpenFailed(false);
    }
  };
  const loadMore = async () => {
    if (!nextPageToken || loadingMore) return;
    const controller = new AbortController();
    const version = scope.current;
    setLoadingMore(true);
    setMoreFailed(false);
    try {
      const page = await getDocumentConversationsPage(dataset, document, controller.signal, nextPageToken);
      if (version !== scope.current) return;
      setRows(previous => {
        const seen = new Set(previous.map(row => row.conversation_id));
        return [...previous, ...page.rows.filter(row => !seen.has(row.conversation_id))];
      });
      setNextPageToken(page.nextPageToken);
    } catch {
      if (version === scope.current) setMoreFailed(true);
    } finally {
      if (version === scope.current) setLoadingMore(false);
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
      {state === "loading" && <p role="status"><LoadingOutlined aria-hidden spin /> {zh ? "正在加载历史对话…" : "Loading history…"}</p>}
      {state === "failed" && <p role="alert">{zh ? "历史对话加载失败" : "Could not load history"} <Button size="small" aria-label={zh ? "重试" : "Retry"} onClick={() => {
        setState("loading"); setAttempt(value => value + 1);
      }}>{zh ? "重试" : "Retry"}</Button></p>}
      {openFailed && <p role="alert">{zh ? "打开失败，请重试" : "Could not open this chat. Please try again."}</p>}
      {moreFailed && <p role="alert">{zh ? "加载较早对话失败，请重试" : "Could not load older chats. Please try again."}</p>}
      {state === "ready" && (rows.length ? <div className="document-chat-history__list">{rows.map(row =>
        <button type="button" key={row.conversation_id} aria-current={row.conversation_id === active || undefined}
          onClick={() => void select(row)} disabled={opening === row.conversation_id}>
          {row.conversation_id === active && <CheckOutlined aria-hidden className="document-chat-history__selected" />}
          <strong title={row.display_name}>{row.display_name}</strong>
          {row.summary && <span className="document-chat-history__excerpt">{row.summary}</span>}
          <time dateTime={row.update_time}>{new Date(row.update_time).toLocaleString(zh ? "zh-CN" : "en")}</time>
          {opening === row.conversation_id && <small role="status"><LoadingOutlined aria-hidden spin /> {zh ? "正在打开…" : "Opening…"}</small>}
        </button>)}
        {nextPageToken && <Button className="document-chat-history__more" type="text" size="small" loading={loadingMore} onClick={() => void loadMore()}>
          {zh ? "加载更早的对话" : "Load older chats"}
        </Button>}</div> : <p>{zh ? "暂无历史对话" : "No conversations yet"}</p>)}
    </section>
  }><Button type="text" size="small" icon={<HistoryOutlined aria-hidden />} aria-label={label} aria-expanded={open}>{label}</Button></Popover>;
}
