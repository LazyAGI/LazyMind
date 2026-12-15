import { useEffect, useMemo, useState, type ChangeEvent } from "react";
import { Alert, Button, Checkbox, Input, Modal, Pagination, Select, Spin, Tag } from "antd";
import { FolderOpenOutlined, PlusOutlined } from "@ant-design/icons";
import { AgentAppsAuth } from "@/components/auth";
import { axiosInstance, BASE_URL } from "@/components/request";
import type { Dataset } from "@/api/generated/knowledge-client";
import { loadLibraryPages } from "@/modules/chat/utils/libraryPages";
import { sourceKey, type SelectedSource } from "../../api/selectedQa";
import { DocumentServiceApi } from "../../utils/request";
import UIUtils from "../../utils/ui";
import { decodePersistedLibrary, isPaperLibrary } from "../../paper/store";
import { filterPapers, type PaperLibraryData } from "../../paper/model";
import { arxivReference, primaryReference, selectedPrimary, sourceForDoc, sourceForPaper } from "./sources";
import "./MoreSources.scss";

interface Props {
  selected: SelectedSource[];
  onAdd: (items: SelectedSource[]) => void;
  zh: boolean;
  onAccessFailure: () => void;
}
const size = 24;
type Folder = { id: string; name: string };
type Row = { name: string; hint?: string; folder?: Folder; source?: SelectedSource };

function paperBrowser(data: PaperLibraryData, dataset: string, datasetName: string, zh: boolean) {
  // Resolve the primary once for this loaded snapshot. Filter before pagination
  // so an old bibliography version cannot put another edition on the page.
  const files = new Map<string, PaperLibraryData["attachments"]>();
  for (const file of data.attachments) {
    const group = files.get(file.paperId) ?? [];
    group.push(file);
    files.set(file.paperId, group);
  }
  const primary = new Map(data.papers.map(paper => [
    paper.id, selectedPrimary({ attachments: files.get(paper.id) ?? [] }, paper),
  ]));
  return (keyword: string, page: number) => {
    const tokens = keyword.replace(/(arxiv|doi):\s+/gi, "$1:").split(/\s+/);
    const versions: string[] = [];
    const terms = tokens.filter(token => {
      const ref = arxivReference(token);
      if (ref?.version) versions.push(ref.base + ref.version);
      else if (/^v[1-9]\d*$/i.test(token)) versions.push(token.toLowerCase());
      else return true;
      return false;
    });
    const matches = filterPapers(data.papers, versions.length ? terms.join(" ") : keyword);
    const papers = versions.length ? matches.filter(paper => {
      const edition = primaryReference(paper, primary.get(paper.id));
      return edition && versions.every(v => /^v\d+$/.test(v) ? edition.endsWith(v) : edition === v);
    }) : matches;
    const rows = papers.slice((page - 1) * size, page * size).map((paper): Row => {
      const file = primary.get(paper.id);
      const name = paper.metadata.title;
      const source = sourceForPaper(file, name, dataset, datasetName, zh);
      return source.unavailable ? { name, hint: source.unavailable } :
        { name, hint: [file?.name, file?.sourceVersion].filter(Boolean).join(" · "), source };
    });
    return { rows, total: papers.length };
  };
}

function documentRow(file: Parameters<typeof sourceForDoc>[0], dataset: string, datasetName: string, zh: boolean): Row {
  const name = file.display_name || file.rel_path || "";
  const id = file.document_id;
  if (!id || (file.dataset_id && file.dataset_id !== dataset)) throw new Error("Invalid document scope");
  if (file.type === "FOLDER") return { name, folder: { id, name } };
  const source = sourceForDoc(file, dataset, datasetName, zh);
  return source.unavailable ? { name, hint: source.unavailable } :
    { name, hint: file.rel_path !== name ? file.rel_path : undefined, source };
}

function Picker({ selected, zh, onAdd, onAccessFailure, close }: Props & { close: () => void }) {
  const [session] = useState(() => AgentAppsAuth.getSessionIdentity());
  const [libraries, setLibraries] = useState<Dataset[]>();
  const [library, setLibrary] = useState<Dataset>();
  const dataset = library?.dataset_id;
  const datasetName = library?.display_name || "";
  const papers = isPaperLibrary(library?.scene);
  const [trail, setTrail] = useState<Folder[]>([]);
  const [keyword, setKeyword] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);
  const [docs, setDocs] = useState<{ key: string; rows: Row[]; total: number }>();
  const [browse, setBrowse] = useState<ReturnType<typeof paperBrowser>>();
  const [problem, setProblem] = useState(false);
  const [retry, setRetry] = useState(0);
  const [added, setAdded] = useState<SelectedSource[]>([]);
  const locked = new Set(selected.map(sourceKey));
  const chosen = new Set(added.map(sourceKey));
  const count = locked.size + chosen.size;
  const parent = query ? "" : trail.at(-1)?.id || "";
  const total = docs?.total || 0;
  const token = papers ? "" : UIUtils.generatePageToken({page: page - 1, pageSize: size, total});
  const term = papers ? "" : query;
  const key = JSON.stringify([dataset, parent, term, papers ? 0 : page]);
  const visible = useMemo(() => papers ? browse?.(query, page) : docs?.key === key ? docs : undefined, [key, papers, browse, query, page, docs]);

  useEffect(() => {
    if (keyword.trim() === query) return;
    const timer = setTimeout(() => { setPage(1); setQuery(keyword.trim()); }, 200);
    return () => clearTimeout(timer);
  }, [keyword, query]);

  useEffect(() => {
    const controller = new AbortController();
    const signal = controller.signal;
    const current = () => !signal.aborted && session === AgentAppsAuth.getSessionIdentity();
    setProblem(false);
    async function load() {
      if (!libraries) {
        const list = await loadLibraryPages(signal);
        if (current() && list) setLibraries(list);
        return;
      }
      if (!dataset) return;
      if (papers) {
        const response = await axiosInstance.get(`${BASE_URL}/api/core/academic/library`, {
          params: {target_dataset_id: dataset, include_processing: false},
          signal, timeout: 30000, silentError: true,
        } as never);
        if (!current()) return;
        const data = decodePersistedLibrary(response.data).data;
        const browser = paperBrowser(data, dataset, datasetName, zh);
        setBrowse(() => browser);
      } else {
        const { data } = await DocumentServiceApi().documentServiceSearchDocuments({
          dataset, searchDocumentsRequest: { parent: "", p_id: parent, keyword: term, page_size: size, page_token: token },
        }, { signal, silentError: true } as never);
        if (current()) setDocs({ key, rows: (data.documents || []).map(file => documentRow(file, dataset, datasetName, zh)),
          total: Number(data.total_size ?? data.documents?.length ?? 0) });
      }
    }
    void load().catch(error => {
      if (!current()) return;
      if ([401, 403].includes(error?.response?.status)) { close(); onAccessFailure(); return; }
      setProblem(true);
    });
    return () => controller.abort();
    // Scope is fixed for a picker. Changes to draft selection never re-fetch a page.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, libraries, dataset, datasetName, papers, parent, term, token, retry, session, zh]);

  function navigate(next: Folder[]) {
    setKeyword(""); setQuery(""); setPage(1); setTrail(next); setDocs(undefined);
  }

  return <Modal open title={zh ? "添加材料" : "Add material"} width={670} style={{ top: 38 }} maskClosable={false}
    okButtonProps={{ disabled: !added.length || count > 12 }} okText={zh ? `添加所选 (${added.length})` : `Add (${added.length})`}
    onOk={() => { if (session === AgentAppsAuth.getSessionIdentity() && count <= 12) onAdd(added); close(); }}
    onCancel={close}>
    <div className="qa-source-picker">
      <Select showSearch optionFilterProp="label" value={dataset} loading={!libraries && !problem}
        placeholder={zh ? "选择资料库或论文集" : "Choose a library or collection"}
        options={libraries?.map(item => ({value: item.dataset_id,
          label: [item.display_name, item.creator, libraries.some(other => other !== item && other.display_name === item.display_name && other.creator === item.creator) ? item.dataset_id?.slice(-6) : ""].filter(Boolean).join(" · ")}))}
        onChange={(id: string) => {
          if (id === dataset) return;
          navigate([]); setBrowse(undefined); setLibrary(libraries?.find(item => item.dataset_id === id));
        }} />
      {dataset && <Input allowClear value={keyword} onChange={(event: ChangeEvent<HTMLInputElement>) => setKeyword(event.target.value)}
        placeholder={papers ? (zh ? "搜索标题、作者或标识符" : "Title, author or identifier")
          : (zh ? "在整个库中搜索文件名" : "Search filenames in this library")} />}
      {trail.length > 0 && !query && <Button type="link" onClick={() => navigate(trail.slice(0, -1))}>
        ← {trail.at(-1)?.name}</Button>}
      {problem ? <Alert type="error" showIcon message={zh ? "无法读取列表" : "Could not load list"}
        action={<Button onClick={() => setRetry(n => n + 1)}>{zh ? "重试" : "Retry"}</Button>} /> :
        dataset && (!visible || keyword.trim() !== query ? <Spin/> : <>
          <div className="qa-picker-files" key={JSON.stringify([dataset, parent, query, page])}>
            {!visible.rows.length && <div>{zh ? "没有匹配的材料" : "No matching materials"}</div>}
            {visible.rows.map((item, i) => {
              if (item.folder) return <Button type="text" key={i} icon={<FolderOpenOutlined/>}
                onClick={() => navigate(query ? [item.folder!] : [...trail, item.folder!])}>{item.name}</Button>;
              const id = item.source && sourceKey(item.source);
              const included = !!id && locked.has(id);
              const checked = !!id && chosen.has(id);
              return <Checkbox key={i} checked={included || checked} disabled={!id || included || (!checked && count >= 12)}
                onChange={() => setAdded(prev => checked ? prev.filter(file => sourceKey(file) !== id) : [...prev, item.source!])}>
                {item.name}{item.hint && <small>{item.hint}</small>}
              </Checkbox>;
            })}
          </div>
          {visible.total > size && <Pagination size="small" showSizeChanger={false} current={page}
            pageSize={size} total={visible.total} onChange={(n: number) => setPage(n)}/>}
        </>)}
      <div>{zh ? "已选" : "Selected"} {count} / 12 · PDF ≤ 100 MiB · Markdown / TXT ≤ 8 MiB</div>
      {!!added.length && <div className="qa-picker-chips">{added.map(item => <Tag key={sourceKey(item)} closable
        title={item.datasetName + " / " + item.file_name}
        onClose={() => setAdded(prev => prev.filter(source => sourceKey(source) !== sourceKey(item)))}>
        <span>{item.title || item.file_name}</span></Tag>)}</div>}
    </div>
  </Modal>;
}

export default function MoreSources(props: Props) {
  const [open, setOpen] = useState(false);
  return <>
    <Button type="link" icon={<PlusOutlined/>} size="small" disabled={props.selected.length >= 12}
      onClick={() => setOpen(true)}>{props.zh ? "添加材料" : "Add material"}</Button>
    {open && <Picker {...props} close={() => setOpen(false)}/>}
  </>;
}
