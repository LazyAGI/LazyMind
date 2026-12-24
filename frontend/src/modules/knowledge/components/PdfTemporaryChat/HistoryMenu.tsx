import { type ChangeEvent, useCallback, useEffect, useRef, useState } from "react";
import { CheckOutlined, DeleteOutlined, HistoryOutlined, LoadingOutlined } from "@ant-design/icons";
import { Button, Input, Modal, Popover, Tooltip } from "antd";
import { getDocumentConversationsPage, type DocumentConversation } from "./history";

interface Props {
  dataset: string;
  document: string;
  active?: string;
  zh: boolean;
  onSelect: (row: DocumentConversation) => Promise<boolean>;
  onDelete?: (id: string) => Promise<void>;
}

export default function HistoryMenu({ dataset, document, active, zh, onSelect, onDelete }: Props) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [rows, setRows] = useState<DocumentConversation[]>([]);
  const [state, setState] = useState<"loading" | "ready" | "failed">("loading");
  const [nextPageToken, setNextPageToken] = useState<string>();
  const [loadingMore, setLoadingMore] = useState(false);
  const [opening, setOpening] = useState("");
  const [openFailed, setOpenFailed] = useState(false);
  const [moreFailed, setMoreFailed] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<DocumentConversation>();
  const [deleteFailed, setDeleteFailed] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const deleteInFlight = useRef(false);
  const selection = useRef(0);
  const scope = useRef(0);
  useEffect(() => {
    const version = ++scope.current;
    const controller = new AbortController();
    setRows([]);
    setState("loading");
    setNextPageToken(undefined);
    setLoadingMore(false);
    setMoreFailed(false);
    getDocumentConversationsPage(dataset, document, controller.signal).then(page => {
      if (controller.signal.aborted || version !== scope.current) return;
      setRows(page.rows);
      setNextPageToken(page.nextPageToken);
      setState("ready");
    }).catch(() => { if (!controller.signal.aborted) setState("failed"); });
    return () => { ++scope.current; controller.abort(); };
  }, [dataset, document, attempt, active]);

  const keyword = query.trim().toLowerCase();
  const matchingRows = keyword ? rows.filter(row =>
    row.display_name.toLowerCase().includes(keyword) || row.summary.toLowerCase().includes(keyword),
  ) : rows;
  const searchLabel = zh ? "搜索历史对话" : "Search chat history";
  const label = zh ? "历史对话" : "Chat history";
  const changeOpen = (value: boolean) => {
    if (!value && deleteTarget) return;
    setOpen(value);
    if (value) {
      setQuery("");
      setOpenFailed(false);
    }
  };
  const loadMore = useCallback(async () => {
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
  }, [dataset, document, nextPageToken, loadingMore]);
  useEffect(() => {
    if (open && keyword && state === "ready" && nextPageToken && !moreFailed) void loadMore();
  }, [open, keyword, state, nextPageToken, moreFailed, loadMore]);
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

  const confirmDelete = async () => {
    if (!onDelete || !deleteTarget || deleteInFlight.current) return;
    deleteInFlight.current = true;
    setDeleting(true);
    setDeleteFailed(false);
    try {
      await onDelete(deleteTarget.conversation_id);
      setDeleteTarget(undefined);
      setAttempt(value => value + 1);
    } catch {
      setDeleteFailed(true);
    } finally {
      deleteInFlight.current = false;
      setDeleting(false);
    }
  };

  return <><Popover trigger="click" placement="bottomRight" open={open} onOpenChange={changeOpen} content={
    <section className="document-chat-history" aria-label={label}>
      <Input type="search" aria-label={searchLabel} placeholder={zh ? "搜索标题或摘要" : "Search titles or summaries"}
        allowClear value={query} onChange={(event: ChangeEvent<HTMLInputElement>) => setQuery(event.target.value)} />
      {state === "loading" && <p role="status"><LoadingOutlined aria-hidden spin /> {zh ? "正在加载历史对话…" : "Loading history…"}</p>}
      {state === "failed" && <p role="alert">{zh ? "历史对话加载失败" : "Could not load history"} <Button size="small" aria-label={zh ? "重试" : "Retry"} onClick={() => {
        setState("loading"); setAttempt(value => value + 1);
      }}>{zh ? "重试" : "Retry"}</Button></p>}
      {openFailed && <p role="alert">{zh ? "打开失败，请重试" : "Could not open this chat. Please try again."}</p>}
      {moreFailed && <p role="alert">{zh ? "加载较早对话失败，请重试" : "Could not load older chats. Please try again."}</p>}
      {state === "ready" && <div className="document-chat-history__list">{matchingRows.map(row =>
        <div className="document-chat-history__row" key={row.conversation_id}>
          <button className="document-chat-history__open" type="button" aria-current={row.conversation_id === active || undefined}
            onClick={() => void select(row)} disabled={opening === row.conversation_id}>
            {row.conversation_id === active && <CheckOutlined aria-hidden className="document-chat-history__selected" />}
            <Tooltip title={row.display_name} placement="topLeft" destroyOnHidden>
              <strong>{row.display_name}</strong>
            </Tooltip>
            {row.summary && <span className="document-chat-history__excerpt">{row.summary}</span>}
            <time dateTime={row.update_time}>{new Date(row.update_time).toLocaleString(zh ? "zh-CN" : "en")}</time>
            {opening === row.conversation_id && <small role="status"><LoadingOutlined aria-hidden spin /> {zh ? "正在打开…" : "Opening…"}</small>}
          </button>
          {onDelete && <Button type="text" size="small" danger icon={<DeleteOutlined />}
            aria-label={zh ? `删除对话：${row.display_name}` : `Delete chat: ${row.display_name}`}
            disabled={Boolean(opening)} onClick={() => {
              setDeleteFailed(false);
              setDeleteTarget(row);
            }} />}
        </div>)}
        {keyword && nextPageToken && !moreFailed && <p role="status">{zh ? "正在搜索较早的对话…" : "Searching older chats…"}</p>}
        {!matchingRows.length && !nextPageToken && <p role="status">{keyword
          ? (zh ? "未找到相关对话" : "No matching conversations")
          : (zh ? "暂无历史对话" : "No conversations yet")}</p>}
        {nextPageToken && (!keyword || moreFailed) && <Button className="document-chat-history__more" type="text" size="small" loading={loadingMore} onClick={() => void loadMore()}>
          {zh ? "加载更早的对话" : "Load older chats"}
        </Button>}</div>}
    </section>
  }><Button type="text" size="small" icon={<HistoryOutlined aria-hidden />} aria-label={label} aria-expanded={open}>{label}</Button></Popover>
    <Modal open={Boolean(deleteTarget)} title={zh ? "删除对话" : "Delete chat"}
      okText={zh ? "删除" : "Delete"} cancelText={zh ? "取消" : "Cancel"}
      okButtonProps={{ danger: true }} confirmLoading={deleting}
      onCancel={() => { if (!deleteInFlight.current) setDeleteTarget(undefined); }}
      onOk={() => void confirmDelete()}>
      <p>{zh ? `删除「${deleteTarget?.display_name}」？` : `Delete “${deleteTarget?.display_name}”?`}</p>
      {deleteFailed && <p role="alert">{zh ? "删除失败，请重试。" : "Could not delete this chat. Please try again."}</p>}
    </Modal>
  </>;
}
