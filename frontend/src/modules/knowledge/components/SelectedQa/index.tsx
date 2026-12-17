import ChatModelSelector from "@/modules/chat/components/ChatModelSelector";
import { toChatModelSelectionRequest, useModelSelectionStore } from "@/modules/chat/store/modelSelection";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { Alert, Button, Checkbox, Input, Modal, Pagination, Spin, message } from "antd";
import type { ChangeEvent, KeyboardEvent } from "react";
import { v4 as uuid } from "uuid";
import { askSelectedQa, boundOriginal, listSelectedQa, originalPath, readSelectedQa, sourceKey,
  type QaHistory, type QaTurn, type SelectedSource } from "../../api/selectedQa";
import Answer from "./Answer";
import MoreSources from "./MoreSources";
import "./index.scss";

export interface SelectedQaProps {
  resume?: { id: string; turns: QaTurn[] };
  sources: SelectedSource[];
  zh: boolean;
  current: () => boolean;
  onAccessFailure: () => void;
  close: () => void;
}

function usable(item: SelectedSource) { return !item.unavailable && !!originalPath(item); }
const limit = 12;
const pageSize = 30;
function distinct(items: SelectedSource[]) {
  const seen = new Set<string>();
  return items.filter(item => {
    if (!usable(item)) return true;
    const key = sourceKey(item);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

export default function SelectedQa({ resume, sources, zh, current, onAccessFailure, close }: SelectedQaProps) {
  const t = (cn: string, en: string) => zh ? cn : en;
  const [candidates, setCandidates] = useState(() => distinct(sources));
  const [keys, setKeys] = useState(() => {
    const valid = candidates.filter(usable);
    return new Set(valid.length <= limit ? valid.map(sourceKey) : []);
  });
  // Citation numbers follow the visible list, never the order of checkbox clicks.
  const chosen = useMemo(() => candidates.filter(item => usable(item) && keys.has(sourceKey(item))), [candidates, keys]);
  const [page, setPage] = useState(1);
  const [conversation, setConversation] = useState(resume?.id ?? "");
  // Never use the composer's shared new-chat key. A private draft key also
  // keeps the selector from PATCHing account defaults on a fixed-model choice.
  const [modelDraft, setModelDraft] = useState(() => "selected-qa-" + uuid());
  useLayoutEffect(() => () => useModelSelectionStore.getState().clearSelection(modelDraft), [modelDraft]);
  const [turns, setTurns] = useState<QaTurn[]>(resume?.turns ?? []);
  const [draft, setDraft] = useState("");
  const [error, setError] = useState("");
  const [blocked, setBlocked] = useState(false);
  const [history, setHistory] = useState<QaHistory[]>();
  const [next, setNext] = useState<string>();
  const [busy, setBusy] = useState<"history" | "reading" | "asking">();
  const job = useRef<AbortController | null>(null);
  const live = useRef(current);
  live.current = current;
  const transcript = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const excluded = useMemo(() => candidates.filter(item => !usable(item)).length, [candidates]);
  const fixed = !!conversation || history !== undefined || !!busy;
  const show = fixed ? chosen : candidates;
  const generating = turns.some(turn => turn.generating);
  const canSend = !generating && !!chosen.length && !!draft.trim() && !busy && !blocked;
  useLayoutEffect(() => () => job.current?.abort(), []);
  useLayoutEffect(() => {
    const box = transcript.current;
    if (box && follow.current) box.scrollTop = box.scrollHeight;
  }, [turns]);

  function deny() {
    job.current?.abort();
    close();
    onAccessFailure();
    message.warning(t("材料访问权限已变化，请重新选择。", "Access changed. Select the files again."));
  }
  async function run(mode: NonNullable<typeof busy>, task: (signal: AbortSignal, valid: () => boolean) => Promise<void>) {
    if (busy || job.current || !current()) return;
    const request = new AbortController();
    job.current = request;
    const valid = () => !request.signal.aborted && live.current();
    setBusy(mode);
    setError("");
    try {
      await task(request.signal, valid);
    } catch (failure) {
      if (!valid()) return;
      const issue = failure as { response?: { status?: number }; status?: number; message?: string };
      const status = issue?.response?.status || issue?.status;
      if (status === 401 || status === 403 || issue?.message === "STALE_AUTH_SESSION") { deny(); return; }
      if (status === 404 || status === 409) {
        setBlocked(true);
        setError(t("原件或会话已变化，无法继续。请重新核对材料后新建问答。", "The files or conversation changed. Check the originals and start a new chat."));
      } else if (status === 400 || status === 413 || status === 422) {
        setBlocked(true);
        setError(t("无法使用这组材料。请核对文件格式、大小和可用性。", "Check file types, sizes and availability."));
      } else {
        setError(mode === "asking"
          ? t("未收到完整回答。可在本组历史中核对结果，或重新发送。", "Incomplete answer. Check history or send again.")
          : t("读取历史失败，请重试。", "Could not read history. Retry."));
      }
    } finally {
      if (valid()) setBusy(undefined);
      if (job.current === request) job.current = null;
    }
  }

  function startNew() {
    setConversation("");
    setModelDraft("selected-qa-" + uuid());
    setTurns([]);
    setPage(1);
    setError("");
    setBlocked(false);
    setHistory(undefined);
    setNext(undefined);
  }

  function browse(token?: string) {
    void run("history", async (signal, valid) => {
      const result = await listSelectedQa(chosen, signal, token);
      if (!valid()) return;
      setHistory(old => token && old ? [...old, ...result.rows] : result.rows);
      setNext(result.next);
    });
  }

  function open(id: string) {
    void run("reading", async (signal, valid) => {
      const result = await readSelectedQa(id, chosen, signal);
      if (!valid()) return;
      setConversation(id);
      // readSelectedQa verified each position before returning these bindings.
      const verified = new Map(result.sources.map(item => [sourceKey(item), item]));
      setCandidates(old => old.map(item => usable(item) ? verified.get(sourceKey(item)) ?? item : item));
      setTurns(result.turns);
      setHistory(undefined);
      setDraft("");
      setBlocked(false);
      follow.current = true;
    });
  }

  function submit() {
    if (!canSend) return;
    void run("asking", async (signal, valid) => {
      const model = !conversation ? toChatModelSelectionRequest(useModelSelectionStore.getState().selections[modelDraft]) : undefined;
      const id = conversation || uuid();
      const question = draft.trim();
      setConversation(id);
      setDraft("");
      follow.current = true;
      const render = (answer: string, failed = false) => setTurns([...turns, { question, answer, failed }]);
      render("");
      let partial = "";
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        const answer = await askSelectedQa(id, chosen, question, signal, text => {
          partial = text;
          timer ??= setTimeout(() => {
            timer = undefined;
            if (valid()) render(partial);
          }, 80);
        }, model);
        if (valid()) render(answer);
      } catch (failure) {
        if (valid()) { render(partial, true); setDraft(question); }
        throw failure;
      } finally { clearTimeout(timer); }
    });
  }

  function add(items: SelectedSource[]) {
    if (fixed || !current()) return;
    const additions = distinct(items).filter(item => usable(item) && !keys.has(sourceKey(item)));
    if (chosen.length + additions.length > limit) return;
    const replacements = new Map(additions.map(item => [sourceKey(item), item]));
    const updated = distinct([...candidates.map(item => replacements.get(sourceKey(item)) ?? item), ...additions]);
    setCandidates(updated);
    setKeys(new Set([...keys, ...replacements.keys()]));
    const last = additions[additions.length - 1];
    if (last) {
      const position = updated.findIndex(item => sourceKey(item) === sourceKey(last));
      setPage(Math.floor(position / pageSize) + 1);
    }
  }

  return <Modal open centered width={960} footer={null} onCancel={close} maskClosable={false}
    title={<>{resume && <Button type="link" onClick={close}>← {t("返回近期问答", "Back to recent Q&A")}</Button>}{t("仅问所选", "Ask selected files")}</>}>
    <div className="selected-qa">
      <aside>
        <header>
          <strong>{t("材料", "Files")} · {chosen.length}/{limit}</strong>
          {!fixed && chosen.length < limit && <MoreSources selected={chosen} onAdd={add} zh={zh} onAccessFailure={deny}/>}
        </header>
        <div className="qa-hint">{fixed
          ? t("本组已锁定。更换材料请新建问答。", "Scope locked. Start a new chat to change files.")
          : t("勾选 1–12 份原件。发送后锁定范围。", "Select 1–12 files. Scope locks on send.")}</div>
        {!fixed && excluded > 0 && <small>{t(`已排除 ${excluded} 项，原因见清单`, `${excluded} unavailable. See list below.`)}</small>}
        <div className="qa-files" key={fixed ? "locked" : page}>
          {(fixed ? show : show.slice((page - 1) * pageSize, page * pageSize)).map((item, index) => {
            const key = sourceKey(item), href = originalPath(item);
            const active = usable(item) && keys.has(key);
            return <div className="qa-file" key={index + key}>
              {fixed ? <small>{index + 1}</small> : <Checkbox checked={active}
                aria-label={item.title || item.file_name} disabled={!usable(item) || !active && chosen.length === limit}
                onChange={() => setKeys(old => {
                  const next = new Set(old);
                  if (active) next.delete(key);
                  else next.add(key);
                  return next;
                })}/>}
              <div>
                {item.title && <strong title={item.title}>{item.title}</strong>}
                {href && usable(item) ? <a href={conversation ? boundOriginal(href, conversation) : href} target="_blank" rel="noopener noreferrer" title={item.file_name}>{item.file_name} ↗</a>
                  : <span>{item.file_name}</span>}
                <small>{item.datasetName}</small>
                {!usable(item) && <small className="qa-reason">{item.unavailable || t("原件不可用", "File unavailable")}</small>}
              </div>
            </div>;
          })}
        </div>
        {!fixed && show.length > pageSize && <Pagination simple size="small" current={page} pageSize={pageSize}
          total={show.length} showSizeChanger={false} onChange={(value: number) => setPage(value)}/>}
        <small>{t("PDF ≤ 100 MB · MD / TXT ≤ 8 MB", "PDF ≤ 100 MB · MD / TXT ≤ 8 MB")}</small>
      </aside>
      <main>
        <header>
          <div>{t("按当前材料和顺序保存问答", "Chats saved for these files in order")}</div>
          {history !== undefined ? <Button type="link" size="small" disabled={!!busy} onClick={() => { setHistory(undefined); setError(""); }}>{t("返回", "Back")}</Button>
            : <Button type="link" size="small" disabled={!chosen.length || !!busy} onClick={() => browse()}>{t("本组历史", "History")}</Button>}
          {(conversation || blocked) && <Button size="small" disabled={!!busy} onClick={startNew}>{t("新建问答", "New chat")}</Button>}
        </header>
        {history !== undefined ? <div className="qa-scroll">
          {history.length === 0 && <p>{t("这组材料还没有问答记录。", "No saved chats for this set.")}</p>}
          {history.map(row => <button key={row.conversation_id} type="button" className="qa-history-row"
            disabled={!!busy} onClick={() => open(row.conversation_id)}>
            {row.display_name || row.summary || t("未命名问答", "Untitled chat")}
            {row.update_time && <small>{new Date(row.update_time).toLocaleString()}</small>}
          </button>)}
          {next && <Button type="link" disabled={!!busy} onClick={() => browse(next)}>{t("加载更多", "Load more")}</Button>}
        </div> : <div className="qa-scroll" ref={transcript} onScroll={event => {
          const box = event.currentTarget;
          follow.current = box.scrollHeight - box.scrollTop - box.clientHeight < 60;
        }}>
          {!turns.length && <div className="qa-empty">
            <strong>{t("只在勾选的材料中查找依据", "Use only checked originals")}</strong>
            <p>{t("点击材料名可核对原件。回答中的页码按 PDF 实际页序计算。", "Open a file to check it. Page numbers refer to physical PDF pages.")}</p>
            <Button type="text" onClick={() => setDraft(chosen.length > 1
              ? t("对比各份材料的主要结论、依据与适用条件，逐条标明出处。", "Compare claims, evidence and assumptions. Cite each source.")
              : t("概括主要结论和支持它的依据，逐条标明出处。", "Summarize the main claims and evidence with citations."))}>
              {chosen.length > 1 ? t("对比结论与依据", "Compare evidence") : t("提炼结论与依据", "Summarize evidence")}
            </Button>
          </div>}
          {turns.map((turn, index) => <article key={index}>
            <div className="qa-question">{turn.question}</div>
            {turn.answer && <Answer text={turn.answer} sources={chosen} conversation={conversation}/>}
            {turn.generating && <div role="status">{t("本轮正在生成", "Answer in progress")}
              <Button type="link" size="small" disabled={!!busy} onClick={() => open(conversation)}>{t("刷新回答", "Refresh answer")}</Button>
            </div>}
            {turn.failed && <small>{t("本轮未完成", "Incomplete turn")}</small>}
          </article>)}
        </div>}
        {busy && <div role="status"><Spin size="small"/> {busy === "asking" ? t("正在查阅所选材料…", "Reading selected files…") : t("正在读取历史…", "Loading history…")}</div>}
        {error && <Alert type="warning" message={error}/>}
        {history === undefined && !conversation && <div className="qa-model">
          <small>{t("本次问答模型", "Model for this chat")}</small>
          <ChatModelSelector key={modelDraft} draftSelectionKey={modelDraft} menuHeight={340} disabled={!!busy}/>
        </div>}
        {history === undefined && <footer>
          <Input.TextArea value={draft} autoSize={{minRows:2,maxRows:4}} disabled={!!busy || blocked || generating}
            aria-label={t("输入问题", "Question")} placeholder={conversation ? t("继续追问…", "Ask a follow-up…") : t("输入问题，Shift + Enter 换行", "Ask a question. Shift + Enter for a new line")}
            onChange={(event: ChangeEvent<HTMLTextAreaElement>) => setDraft(event.target.value)}
            onKeyDown={(event: KeyboardEvent<HTMLTextAreaElement>) => {
              if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                event.preventDefault();
                submit();
              }
            }}/>
          <Button type="primary" disabled={!canSend} onClick={submit}>{t("发送", "Send")}</Button>
        </footer>}
      </main>
    </div>
  </Modal>;
}
