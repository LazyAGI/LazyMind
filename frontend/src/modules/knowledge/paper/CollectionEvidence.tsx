import { useEffect, useRef, useState } from "react";
import { Alert, Button, Checkbox, Input, Modal, Pagination, Spin } from "antd";
import { axiosInstance, BASE_URL } from "@/components/request";
import { needsAccessCheck } from "./libraryAccess";
import type { ChangeEvent, ReactNode } from "react";
import "./CollectionEvidence.scss";

export interface EvidenceSource {
  dataset_id: string;
  document_id: string;
  file_name: string;
  source_sha256?: string;
  paperId?: string;
  title?: string;
  unavailable?: string;
}
function pathId(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && value.length <= 255 && value.trim() === value
    && ![".", ".."].includes(value) && !/[/\\%]/.test(value) && !/\p{Cc}|\p{Cs}/u.test(value);
}
const segment = (id: string) => encodeURIComponent(id).replace(/[!'()*]/g, char => "%" + char.charCodeAt(0).toString(16).toUpperCase());
function originalPath(source: EvidenceSource) {
  if (!pathId(source.dataset_id) || !pathId(source.document_id)) return;
  return `/lib/knowledge/knowledge/${segment(source.dataset_id)}/${segment(source.document_id)}`;
}

interface Props {
  onSelect: (files: EvidenceSource[]) => boolean;

  dataset: string;
  sources: EvidenceSource[];
  initial: string;
  current: () => boolean;
  close: () => void;
  onAccessFailure: () => void;
}
interface Result {
  document_id: string;
  source_sha256?: string;
  status: string;
  count: number;
  matches?: {page: number; kind: string; snippet: string; highlights?: [number, number][]}[];
}
const statusText: Record<string,string> = {
  invalid_hash: "版本标识无效，请刷新论文集", read_error: "原文读取失败，可重新查找",
  not_requested: "尚未解析", queued: "等待解析", running: "正在解析", failed: "解析失败",
  empty: "没有可查文字", changed: "原件版本已变化", unavailable: "原件不可用",
};
const pageSize = 8;

// A bad legacy hash must neither discard the other originals nor become an
// unversioned request. Reassemble by input order, including local failures.
async function searchBatch(dataset: string, files: EvidenceSource[], query: string, signal: AbortSignal, current: () => boolean) {
  const valid = files.filter(file => file.source_sha256 === undefined ||
    (typeof file.source_sha256 === "string" && /^[a-f0-9]{64}$/i.test(file.source_sha256)))
    .map(file => ({...file, source_sha256:file.source_sha256?.toLowerCase()}));
  let consecutiveFailures = 0;
  async function read(group: EvidenceSource[]): Promise<Result[]> {
    if (signal.aborted || !current()) throw new Error("STALE_AUTH_SESSION");
    try {
      const rows = await requestEvidence(dataset, group, query, signal);
      consecutiveFailures = 0;
      return rows;
    } catch (error) {
      const issue = error as { code?:string; response?:{status?:number} };
      const status = issue?.response?.status;
      const canSplit = status ? [400,408,413,422,500,502,504].includes(status)
        : issue?.code === "ECONNABORTED" || issue?.code === "ETIMEDOUT";
      // Never amplify outages, rate limits, authorization or protocol errors.
      // With 12 originals a binary split reaches a singleton in <= 5 calls.
      if (signal.aborted || !current() || !canSplit || ++consecutiveFailures > 5) throw error;
      if (group.length === 1) return [{document_id:group[0].document_id, status:"read_error", count:0}];
      const middle = Math.floor(group.length / 2);
      const first = await read(group.slice(0,middle));
      return first.concat(await read(group.slice(middle)));
    }
  }
  const rows = valid.length ? await read(valid) : [];
  const byId = new Map(rows.map(row => [row.document_id,row]));
  return files.map(file => byId.get(file.document_id) ?? {document_id:file.document_id, status:"invalid_hash", count:0});
}

async function requestEvidence(dataset: string, files: EvidenceSource[], query: string, signal: AbortSignal) {
  const { data } = await axiosInstance.post(
    BASE_URL + "/api/core/datasets/" + encodeURIComponent(dataset) + "/documents:find-evidence",
    {query, sources: files.map(({document_id,source_sha256}) => ({document_id,source_sha256}))},
    {signal, timeout:60000, silentError:true} as never);
  const results: Result[] = data?.results;
  if (data?.dataset_id !== dataset || !Array.isArray(results) || results.length !== files.length ||
    results.some((result, i) => !result || result.document_id !== files[i].document_id ||
      result.status === "ready" && (typeof result.source_sha256 !== "string" || !/^[a-f0-9]{64}$/.test(result.source_sha256) ||
        files[i].source_sha256 && files[i].source_sha256 !== result.source_sha256 ||
        !Number.isSafeInteger(result.count) || result.count < 0 ||
        result.count && (!Array.isArray(result.matches) || !result.matches.length ||
          result.matches.some(m => !Number.isSafeInteger(m.page) || m.page < 1 || typeof m.snippet !== "string")))))
    throw new Error("Invalid evidence batch");
  return results;
}

function highlight(text: string, ranges?: [number, number][]) {
  if (!ranges?.length) return text;
  const chars = Array.from(text);
  const parts: ReactNode[] = [];
  let pos = 0;
  for (const [start,end] of ranges) {
    if (start < pos || end <= start || end > chars.length) return text;
    parts.push(chars.slice(pos,start).join(""), <mark key={start}>{chars.slice(start,end).join("")}</mark>);
    pos = end;
  }
  parts.push(chars.slice(pos).join(""));
  return parts;
}

function wordCount(query: string) {
  return query.replace(/[“”]/g, '"').match(/"[^"]+"|[^"\s]+/gu)?.length || 0;
}

export default function CollectionEvidence({dataset, sources, initial, current, close, onSelect, onAccessFailure}: Props) {
  // Freeze the list during background refreshes. Every response must refer to
  // the same document and revision. A changed original is never a zero hit.
  const [scope] = useState(() => {
    const files = new Map<string,EvidenceSource>();
    const skipped: EvidenceSource[] = [];
    for (const source of sources) {
      if (!source.document_id || source.dataset_id !== dataset || !originalPath(source)) skipped.push(source);
      else if (!files.has(source.document_id)) files.set(source.document_id, source);
    }
    return { files: Array.from(files.values()), skipped };
  });
  const [query,setQuery] = useState(initial);
  const [submitted,setSubmitted] = useState("");
  const [results,setResults] = useState<Result[]>([]);
  const [chosen,setChosen] = useState<EvidenceSource[]>([]);
  const [changed,setChanged] = useState(false);
  const [operation,setOperation] = useState<"search" | "verify">();
  const busy = operation !== undefined;
  const [error,setError] = useState(false);
  const [page,setPage] = useState(1);
  const [skips,setSkips] = useState(false);
  // A library refresh can swap attachments while the final request is in flight.
  const latestSelect = useRef(onSelect);
  latestSelect.current = onSelect;
  const job = useRef<AbortController>();
  useEffect(() => () => job.current?.abort(),[]);
  function stop() {
    job.current?.abort();
    setOperation(undefined);
  }
  function deny() {
    stop();
    close();
    onAccessFailure();
  }
  async function search(resume=false) {
    if (!current()) { deny(); return; }
    const term = query.trim();
    if (!term || term.length>240 || wordCount(term)>8) return;
    job.current?.abort();
    const run = new AbortController();
    job.current = run;
    setOperation("search");
    setError(false);
    setSubmitted(term);
    if (!resume) { setResults([]); setChosen([]); setChanged(false); setPage(1); setSkips(false); }
    try {
      for (let i=resume?results.length:0; i<scope.files.length; i+=12) {
        const rows = await searchBatch(dataset, scope.files.slice(i,i+12), term, run.signal, current);
        if (run.signal.aborted) return;
        if (!current()) { deny(); return; }
        setResults(prev => prev.concat(rows));
      }
    } catch (e) {
      if (run.signal.aborted) return;
      if (needsAccessCheck(e) || !current()) { deny(); return; }
      setError(true);
    } finally {
      if (!run.signal.aborted) setOperation(undefined);
    }
  }

  async function selectMatches() {
    if (!current()) return deny();
    stop();
    const run = new AbortController();
    job.current = run;
    setOperation("verify");
    try {
      const rows = await requestEvidence(dataset, chosen, submitted, run.signal);
      if (run.signal.aborted) return;
      if (!current()) return deny();
      if (rows.every(row => row.status === "ready" && row.count > 0) && latestSelect.current(chosen)) close();
      else setChanged(true);
    } catch (error) {
      if (!run.signal.aborted) {
        if (needsAccessCheck(error)) deny();
        else setChanged(true);
      }
    } finally {
      if (!run.signal.aborted) setOperation(undefined);
    }
  }
  const matches: {file:EvidenceSource; result:Result}[] = [];
  const unavailable = scope.skipped.map(file => ({file, reason:file.unavailable || "无可用主件"}));
  results.forEach((result,i) => {
    const file = scope.files[i];
    if (result.status !== "ready") unavailable.push({file,reason:statusText[result.status] || "无法核对"});
    else if (result.count) matches.push({file:{...file,source_sha256:result.source_sha256},result});
  });
  const inspected = results.length - unavailable.length + scope.skipped.length;
  const remaining = scope.files.length - results.length;
  const total = skips ? unavailable.length : matches.length;
  const start = (page-1)*pageSize;
  const tooLong = query.trim().length>240 || wordCount(query)>8;
  const resume = !!submitted && query.trim()===submitted && remaining>0;
  return <Modal open title="查找论文原文" onCancel={close} width={840} centered footer={null} maskClosable={false}>
    <div className="collection-evidence">
      <small>{scope.files.length} 份主 PDF · 保留当前目录、视图和筛选，忽略列表搜索词。查找同段或同表行内的词。</small>
      <form onSubmit={event=>{event.preventDefault(); if (!busy) void search(resume);}}>
        <Input aria-label="原文关键词" autoFocus allowClear value={query} disabled={busy}
          placeholder="空格分隔多个词，双引号查找短语" onChange={(event:ChangeEvent<HTMLInputElement>)=>setQuery(event.target.value)}/>
        {busy ? <Button htmlType="button" onClick={stop}>停止</Button> :
          <Button type="primary" htmlType="submit" disabled={!wordCount(query) || tooLong || !scope.files.length}>
            {resume ? "继续查找" : "查找"}</Button>}
      </form>
      {tooLong && <div role="alert">最多输入 8 个词、240 个字符。</div>}
      {submitted && <small className="collection-query" title={submitted}>当前结果来自「{submitted}」{query.trim()!==submitted && " · 输入已更改，查找后更新结果"}</small>}
      {error && <Alert type="warning" message="部分原文未能读取，已保留先前结果。可继续查找。"/>}
      <header>
        <div role="status">{busy && <Spin size="small"/>} {submitted && <>已查 {inspected} 份 · </>}
          {matches.length} 份命中{remaining>0 && submitted && <> · {remaining} 份{busy ? "待查" : "未查"}</>}</div>
        {(!!unavailable.length || skips) && <Button type="link" onClick={()=>{setSkips(!skips);setPage(1);}}>
          {skips?"返回命中":unavailable.length+" 篇无法检查"}</Button>}
      </header>
      <div className="collection-evidence-list" key={JSON.stringify([page,skips,submitted])}>
        {skips ? unavailable.slice(start,start+pageSize).map(({file,reason},i)=>
          <section key={i}>{file.title || file.file_name}<small>{reason}</small></section>) :
          matches.slice(start,start+pageSize).map(({file,result})=>{
            const selected=chosen.some(item=>item.document_id===file.document_id);
            return <section key={file.document_id}>
              <Checkbox checked={selected} disabled={operation === "verify" || !!file.unavailable || (!selected && chosen.length>=12)}
                onChange={()=>setChosen(prev=>selected?prev.filter(item=>item.document_id!==file.document_id):[...prev,file])}>
                <strong>{file.title || file.file_name}</strong></Checkbox>
              <small>{file.file_name} · {result.count} 处匹配{result.count>3?"，展示前 3 处":""}{file.unavailable && " · "+file.unavailable}</small>
              {result.matches?.map((m,i)=><a key={i} href={originalPath(file)+"?evidencePage="+m.page+"&evidenceSha256="+result.source_sha256} target="_blank" rel="noopener noreferrer">
                <span>第 {m.page} 页 ↗{m.kind==="table_start" && <small>表格起始页</small>}
                  {m.kind==="text_start" && <small>段落起始页</small>}{m.kind==="table_row" && <small>表格行</small>}</span>
                <div>{highlight(m.snippet,m.highlights)}</div>
              </a>)}
            </section>;
          })}
        {!skips && !matches.length && !busy && <p>{!submitted ? "查找后可直接核对页码，勾选原件进行比较。" :
          inspected ? "已查文本中未命中。识别可能漏字，可减少关键词再查。" : "还没有可核对的文本。"}</p>}
      </div>
      <footer><div>{total>pageSize && <Pagination size="small" current={page} total={total} pageSize={pageSize} showSizeChanger={false} onChange={setPage}/>}</div>
        <Button disabled={!chosen.length || busy} type="primary" onClick={selectMatches}>在论文列表中选中 ({chosen.length}/12)</Button></footer>
    </div>
    {changed && <Alert type="warning" message="原件或论文列表已变化，请重新查找。"/>}
  </Modal>;
}
