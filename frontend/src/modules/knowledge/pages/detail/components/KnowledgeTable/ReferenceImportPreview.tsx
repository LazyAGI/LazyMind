import { useEffect, useRef, useState } from "react";
import { Alert, Button, Input, Modal, Space, Table, Typography, message } from "antd";
import {
  isImportPreviewExpired, previewDocumentReferencesImport, startReferenceImport, type ImportPreviewItem,
} from "@/modules/knowledge/api/academicReferences";

interface Props {
  dataset: string;
  name: string;
  documents: string[];
  current: () => boolean;
  close: () => void;
  zh: boolean;
}

function available(item: ImportPreviewItem) {
  return item.disposition === "downloadable" && !!item.preview_token && !!item.work_id &&
    !!item.fulltext_candidates[0]?.url;
}

export default function ReferenceImportPreview({ dataset, name, documents, current, close, zh }: Props) {
  const [items, setItems] = useState<ImportPreviewItem[]>([]);
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [refresh, setRefresh] = useState(0);
  const [loading, setLoading] = useState(true);
  const [problem, setProblem] = useState<"preview" | "expired" | "submit">();
  const [sending, setSending] = useState(false);
  const pending = useRef(false);
  const request = useRef<string>();
  const active = useRef(false);
  const valid = useRef(current);
  valid.current = current;

  useEffect(() => {
    active.current = true;
    let stale = false;
    setLoading(true);
    setProblem(undefined);
    setSelected([]);
    request.current = undefined;
    setItems([]);
    void previewDocumentReferencesImport(documents, dataset).then(rows => {
      if (stale || !valid.current()) return;
      if (rows.some(row => !row.preview_token)) setProblem("preview");
      else setItems(rows);
    }, () => {
      if (!stale && valid.current()) setProblem("preview");
    }).finally(() => { if (!stale) setLoading(false); });
    return () => { stale = true; active.current = false; };
  }, [documents, dataset, refresh]);

  const keyword = query.trim().toLowerCase();
  const filtered = items.filter(item =>
    [item.title, item.doi, item.arxiv_id].join(" ").toLowerCase().includes(keyword));
  const keys = new Set(selected);
  const chosen = items.filter(item => keys.has(item.work_id) && available(item));
  const hidden = chosen.length - filtered.filter(item => keys.has(item.work_id)).length;
  const blocked = loading || !chosen.length || chosen.length > 500 || problem === "expired" || problem === "preview";

  async function submit() {
    if (blocked || pending.current || !valid.current()) return;
    pending.current = true;
    setSending(true);
    try {
      // Keep the same request identity across a lost response, until the selection changes.
      request.current ??= crypto.randomUUID();
      const result = await startReferenceImport(dataset, documents, chosen, request.current, true);
      if (!active.current || !valid.current()) return;
      if (result.status === "already_queued") {
        message.info(zh ? "所选文献已在导入队列中" : "These references are already queued.");
      } else {
        if (!result.batch_id) throw new Error("Missing import receipt");
        const count = result.total_items ?? chosen.length;
        message.success(zh ? `已提交 ${count} 篇，下载完成后可在「${name}」中查看` :
          `Submitted ${count} references. Check ${name} after download.`);
      }
      close();
    } catch (error) {
      if (active.current && valid.current()) setProblem(isImportPreviewExpired(error) ? "expired" : "submit");
    } finally {
      pending.current = false;
      setSending(false);
    }
  }

  return <Modal open width={760} style={{ top: 40 }} title={zh ? "导入参考文献" : "Import references"}
    onCancel={close} closable={!sending} maskClosable={false} keyboard={!sending}
    cancelButtonProps={{ disabled: sending }} confirmLoading={sending} onOk={submit}
    okButtonProps={{ disabled: blocked }} okText={zh ? `导入所选（${chosen.length}）` : `Import selected (${chosen.length})`}>
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <div style={{ overflowWrap: "anywhere" }}>{zh ?
        `从 ${documents.length} 个文件中提取参考文献，将勾选的全文下载到「${name}」。` :
        `Download selected references from ${documents.length} files into “${name}”.`}</div>
      {problem && <Alert type="warning" showIcon message={problem === "submit"
        ? (zh ? "未收到导入确认。可原样重试。" : "Import not confirmed. Retry with the same selection.")
        : problem === "expired" ? (zh ? "预览已过期，请重新检查。" : "Preview expired. Check again.")
          : (zh ? "无法提取参考文献，请检查文件是否已解析。" : "Unable to extract references. Check file processing.")}
        action={problem !== "submit" && <Button size="small" onClick={() => setRefresh(n => n + 1)}>
          {zh ? "重新预览" : "Refresh"}</Button>} />}
      {!!items.length && <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
        <Input type="search" allowClear value={query} style={{ width: 260 }} onChange={(e: React.ChangeEvent<HTMLInputElement>) => setQuery(e.target.value)}
          placeholder={zh ? "搜索标题、DOI 或 arXiv 编号" : "Title, DOI or arXiv ID"} />
        <span>{zh ? `共 ${items.length} 篇 · 可下载 ${items.filter(available).length} 篇` :
          `${items.length} references · ${items.filter(available).length} available`}</span>
        {hidden > 0 && <span>{zh ? `另选 ${hidden} 篇不在搜索结果中` : `${hidden} selected outside results`}</span>}
      </div>}
      {loading && <div role="status">{zh ? "正在提取文献并检查全文来源…" : "Checking references and sources…"}</div>}
      {!loading && !problem && !items.length && <div>{zh ? "未识别到参考文献" : "No references found."}</div>}
      {!!items.length && <Table<ImportPreviewItem> size="small" rowKey="work_id" dataSource={filtered}
        pagination={{ pageSize: 10, showSizeChanger: false, hideOnSinglePage: true }} scroll={{ y: "40vh" }}
        rowSelection={{ selectedRowKeys: selected, preserveSelectedRowKeys: true,
          getCheckboxProps: (row: ImportPreviewItem) => ({ disabled: sending || !available(row), "aria-label": row.title }),
          onChange: (next: React.Key[]) => {
            if (pending.current) return;
            setSelected(next.map(String));
            request.current = undefined;
            if (problem === "submit") setProblem(undefined);
          } }}
        columns={[
          { title: zh ? "文献" : "Reference", render: (_: unknown, row: ImportPreviewItem) => <div style={{ overflowWrap: "anywhere" }}>
            {row.title || row.doi || row.arxiv_id || (zh ? "题名未知" : "Unknown title")}
            <div><Typography.Text type="secondary">{[row.doi, row.arxiv_id].filter(Boolean).join(" · ")}</Typography.Text></div>
          </div> },
          { title: zh ? "状态 / 全文来源" : "Status / source", width: 175, render: (_: unknown, row: ImportPreviewItem) => {
            if (row.disposition === "already_present") return zh ? "本库已有" : "In library";
            if (row.disposition === "importing") return zh ? "导入中" : "Importing";
            if (!available(row)) return zh ? "暂无可下载全文" : "No full text";
            const source = row.fulltext_candidates[0];
            return [source.source_provider || source.source_type || (zh ? "可下载" : "Available"), source.version].filter(Boolean).join(" · ");
          } },
        ]} />}
      {chosen.length > 500 && <Alert type="warning" message={zh ? "每次最多导入 500 篇" : "Limit selection to 500."} />}
    </Space>
  </Modal>;
}
