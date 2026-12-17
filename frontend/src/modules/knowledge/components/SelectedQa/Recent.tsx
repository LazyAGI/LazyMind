import { useEffect, useRef, useState } from "react";
import { Alert, Button, Empty, Spin, message } from "antd";
import { ArrowRightOutlined, ReloadOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import { AgentAppsAuth, AUTH_LOGOUT_EVENT, AUTH_USER_CHANGE_EVENT } from "@/components/auth";
import { recentSelectedQa, type RecentThread } from "../../api/recentSelectedQa";
import { readSelectedQa, sourceKey, type QaTurn } from "../../api/selectedQa";
import SelectedQa from "./index";
import "./Recent.scss";

export interface RecentProps {
  dataset: string;
  zh: boolean;
  onAccessFailure: () => void;
}

export default function Recent({ dataset, zh, onAccessFailure }: RecentProps) {
  const t = (cn: string, en: string) => zh ? cn : en;
  const [session] = useState(() => AgentAppsAuth.getSessionIdentity());
  const [rows, setRows] = useState<RecentThread[]>([]);
  const [next, setNext] = useState<string>();
  const [active, setActive] = useState<RecentThread & { turns: QaTurn[] }>();
  const [error, setError] = useState("");
  const [pending, setPending] = useState<string | null>("");
  const busy = pending !== null;
  const job = useRef<AbortController>();
  const denied = useRef(false);
  const onDenied = useRef(onAccessFailure);
  onDenied.current = onAccessFailure;
  const current = () => !denied.current && session === AgentAppsAuth.getSessionIdentity();

  function deny() {
    if (denied.current) return;
    denied.current = true;
    job.current?.abort();
    setRows([]);
    setNext(undefined);
    setActive(undefined);
    onDenied.current();
  }

  async function request(thread?: RecentThread, page?: string) {
    if (job.current || !current()) return;
    const controller = new AbortController();
    job.current = controller;
    const { signal } = controller;
    setPending(thread?.id || "");
    setError("");
    if (!thread && !page) {
      setRows([]);
      setNext(undefined);
    }
    try {
      if (thread) {
        const result = await readSelectedQa(thread.id, thread.sources, signal);
        if (!signal.aborted && current()) setActive({ ...thread, ...result });
      } else {
        const result = await recentSelectedQa(dataset, signal, page);
        if (signal.aborted || !current()) return;
        setRows(previous => Array.from(new Map([...previous, ...result.rows].map(item => [item.id, item])).values()));
        setNext(result.next);
      }
    } catch (failure) {
      if (signal.aborted || !current()) return;
      const issue = failure as { response?: { status?: number }; status?: number; message?: string };
      const status = issue?.response?.status || issue?.status;
      if (status === 401 || status === 403 || issue?.message === "STALE_AUTH_SESSION") {
        deny();
        message.warning(t("访问权限已变化，请重新打开资料库。", "Access changed. Reopen the library."));
      } else if (status === 404 || status === 409) {
        setRows(previous => previous.filter(item => item.id !== thread?.id));
        setError(t("原件或会话已变化，请刷新列表。", "Files or conversation changed. Refresh the list."));
      } else {
        setError(t("暂时无法读取问答，请重试。", "Could not read conversations. Try again."));
      }
    } finally {
      if (job.current === controller) {
        job.current = undefined;
        if (!signal.aborted) setPending(null);
      }
    }
  }

  useEffect(() => {
    const changed = () => { if (!current()) deny(); };
    window.addEventListener(AUTH_LOGOUT_EVENT, deny);
    window.addEventListener(AUTH_USER_CHANGE_EVENT, changed);
    void request();
    return () => {
      job.current?.abort();
      job.current = undefined;
      window.removeEventListener(AUTH_LOGOUT_EVENT, deny);
      window.removeEventListener(AUTH_USER_CHANGE_EVENT, changed);
    };
    // Parent keys by dataset. Other renders must preserve the user's position.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return <section className="recent-selected-qa">
    <header><span>{t("包含本库原件的个人问答，按最近更新排序", "Your chats using files from this library, most recent first")}</span>
      <Button type="text" size="small" disabled={busy} icon={<ReloadOutlined/>} onClick={() => request()}>{t("刷新", "Refresh")}</Button>
    </header>
    {error && <Alert showIcon type="warning" message={error}/>}
    {!rows.length && !busy && !error && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={next ? t("本页没有可用问答，可继续加载。", "No available chats on this page. Load more to continue.")
        : t("暂无可用问答。勾选文件或论文，点击「仅问所选」开始。", "Select files or papers and choose “Ask selected” to start.")}/>}
    {rows.map(row => <article key={row.id}>
      <button type="button" disabled={busy} onClick={() => request(row)}>
        <span>{row.question}</span>{pending === row.id ? <Spin size="small"/> : <ArrowRightOutlined aria-hidden/>}
        <time dateTime={row.updated}>{dayjs(row.updated).format("YYYY-MM-DD HH:mm")}</time>
      </button>
      <details>
        <summary>{row.sources.length}{t(" 份原件", " files")} · {row.sources.map(file => file.file_name).join("、")}</summary>
        <ol>{row.sources.map(file => <li key={sourceKey(file)}>{file.file_name} <small>{file.datasetName}</small></li>)}</ol>
      </details>
    </article>)}
    {pending === "" ? <Spin/> : !busy && next && <Button type="link" onClick={() => request(undefined, next)}>{t("加载更多", "Load more")}</Button>}
    {active && <SelectedQa key={active.id} resume={active} sources={active.sources} current={current}
      zh={zh} onAccessFailure={deny} close={() => setActive(undefined)}/>}
  </section>;
}
