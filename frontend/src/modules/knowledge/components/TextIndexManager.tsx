import { useCallback, useEffect, useRef, useState } from "react";
import { Alert, Button, Empty, Modal, Select, Table, Tag, Tooltip, message } from "antd";
import { DatabaseOutlined, FileTextOutlined, ReloadOutlined, SettingOutlined, DeleteOutlined, SearchOutlined } from "@ant-design/icons";
import "./TextIndexManager.scss";
import { axiosInstance, BASE_URL } from "@/components/request";
import { AgentAppsAuth } from "@/components/auth";
import { useRAGComponent } from "@/modules/modelProvider/contexts/RAGComponentContext";
import { clearEmbeddingChunks } from "@/modules/modelProvider/api";

type IndexDocument = { id: string; name: string; parse_status: string; index_status: string; embedding_version: string; error: string };
type IndexState = { generation: number; model_name?: string; provider_name?: string; indexed_knowledge_bases: number; operation_phase: string; index_identity: string };
const statusNames: Record<string, string> = { succeeded: "已完成", pending: "未建立", queued: "排队中", running: "处理中", processing: "处理中", failed: "失败" };

const inProgress = (row: IndexDocument) => [row.parse_status, row.index_status].some(status => ["queued", "running", "processing"].includes(status));

export default function TextIndexManager({ datasetId, paperTitle, autoOpen = false, onAutoOpen }: { datasetId?: string; paperTitle?: string; autoOpen?: boolean; onAutoOpen?: () => void }) {
  const { availability: ragAvailability, refresh: refreshRAG } = useRAGComponent();
  const [open, setOpen] = useState(false);
  const [chosenDataset, setDataset] = useState<string>();
  const dataset = datasetId || chosenDataset;
  const [libraries, setLibraries] = useState<{ label: string; value: string }[]>([]);
  const [state, setState] = useState<IndexState>();
  const [rows, setRows] = useState<IndexDocument[]>([]);
  const [selected, setSelected] = useState<React.Key[]>([]);
  const [page, setPage] = useState(1);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [librariesLoading, setLibrariesLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const revision = useRef(0);
  const refreshing = useRef(false);
  const confirmedState = useRef<IndexState>();
  const [librariesFailed, setLibrariesFailed] = useState(false);
  const [libraryAttempt, setLibraryAttempt] = useState(0);
  const [writeRevision, setWriteRevision] = useState(0);
  const isAdmin = !datasetId && AgentAppsAuth.getUserInfo()?.role === "system-admin";
  const refresh = useCallback(async () => {
    // An automatic tick must not invalidate a slower request for this page.
    if (refreshing.current) return;
    refreshing.current = true;
    confirmedState.current = undefined;
    const current = ++revision.current;
    setLoading(true);
    try {
      const [index, documents] = await Promise.all([
        axiosInstance.get(`${BASE_URL}/api/core/model_providers/embedding/index-state`),
        dataset ? axiosInstance.get(`${BASE_URL}/api/core/datasets/${encodeURIComponent(dataset)}/text-index`, { params: { page } }) : Promise.resolve(undefined),
      ]);
      if (current !== revision.current) return;
      setLoadError("");
      confirmedState.current = index.data.data ?? index.data;
      setState(confirmedState.current);
      const next: IndexDocument[] = documents?.data.documents ?? [];
      setRows(next);
      setSelected(ids => ids.filter(id => next.some(row => row.id === id && !inProgress(row))));
      setTotal(documents?.data.total ?? 0);
    } catch {
      if (current === revision.current) {
        confirmedState.current = undefined;
        setState(undefined);
        setRows([]); setSelected([]); setTotal(0);
        setLoadError("索引状态读取失败，请刷新重试。");
      }
    } finally {
      if (current === revision.current) {
        refreshing.current = false;
        setLoading(false);
      }
    }
  }, [dataset, page]);
  useEffect(() => {
    if (!open || busy || librariesLoading || librariesFailed) return;
    void refresh();
    const timer = window.setInterval(() => { void refresh(); }, 5000);
    return () => {
      window.clearInterval(timer);
      revision.current++;
      refreshing.current = false;
      confirmedState.current = undefined;
    };
  }, [open, refresh, busy, librariesLoading, librariesFailed, writeRevision]);
  useEffect(() => {
    setDataset(undefined); setRows([]); setTotal(0); setSelected([]); setPage(1);
    setState(undefined); setError(""); setLoadError("");
    if (!open) setLoading(false);
  }, [datasetId, open]);

  const autoOpened = useRef(false);
  const show = useCallback(() => {
    setLibrariesLoading(!datasetId);
    setLibrariesFailed(false);
    setOpen(true);
  }, [datasetId]);
  useEffect(() => {
    if (!open || datasetId) {
      setLibraries([]);
      setLibrariesLoading(false);
      setLibrariesFailed(false);
      return;
    }
    let active = true;
    const load = async () => {
      const items = new Map<string, string>();
      const seen = new Set<string>();
      let token = "";
      do {
        if (seen.has(token)) throw new Error("重复的分页标识");
        seen.add(token);
        const response = await axiosInstance.get(`${BASE_URL}/api/core/datasets`, { params: { page_size: 100, page_token: token } });
        if (!active) return;
        for (const kb of response.data.datasets ?? []) items.set(kb.dataset_id, kb.display_name);
        token = response.data.next_page_token || "";
      } while (token);
      const choices = Array.from(items, ([value, label]) => ({ value, label }));
      setLibraries(choices);
      setDataset(choices[0]?.value);
    };
    void load().catch(() => {
      if (active) setLibrariesFailed(true);
    }).finally(() => {
      if (active) setLibrariesLoading(false);
    });
    return () => { active = false; };
  }, [open, datasetId, libraryAttempt]);
  const retry = () => {
    if (!librariesFailed) { void refresh(); return; }
    setLibrariesLoading(true);
    setLibrariesFailed(false);
    setLibraryAttempt(value => value + 1);
  };
  useEffect(() => {
    if (!autoOpen) {
      autoOpened.current = false;
    } else if (!autoOpened.current) {
      autoOpened.current = true;
      onAutoOpen?.();
      void show();
    }
  }, [autoOpen, onAutoOpen, show]);
  const ready = !busy && !loading && !loadError && !librariesLoading && !librariesFailed;
  const canSubmit = !!dataset && !!selected.length && ready &&
    !["clearing", "cleanup_failed"].includes(state?.operation_phase || "") && ragAvailability === "ready" && !!state?.model_name &&
    selected.every(id => rows.some(row => row.id === id && !inProgress(row)));
  const reindex = async () => {
    if (!dataset || !canSubmit || refreshing.current) return;
    setBusy(true);
    setError("");
    try {
      const response = await axiosInstance.post(`${BASE_URL}/api/core/datasets/${encodeURIComponent(dataset)}/text-index`, { document_ids: selected });
      const tasks = response.data.tasks as { document_id: string; display_name?: string; status: string; message?: string }[] | undefined;
      const results = new Map(tasks?.map(task => [task.document_id, task]));
      const accepted = new Set(selected.filter(id => results.get(String(id))?.status === "STARTED"));
      const failures = selected.filter(id => !accepted.has(id)).map(id => {
        const task = results.get(String(id));
        const name = task?.display_name || rows.find(row => row.id === id)?.name || id;
        return `${name}：${task?.message || "索引服务未确认受理，请刷新状态后检查。"}`;
      });
      if (failures.length) setError(failures.join("；"));
      if (accepted.size) {
        setSelected(current => current.filter(id => !accepted.has(id)));
        if (failures.length) message.warning(`已提交 ${accepted.size} 份文档的索引任务，${failures.length} 份提交失败。`);
        else message.success(`已提交 ${accepted.size} 份文档的索引任务。`);
      }
    } catch { setError("无法确认索引任务是否受理，请刷新状态后再重试。原文件不受影响。"); }
    finally { setBusy(false); setWriteRevision(value => value + 1); }
  };
  const clear = () => Modal.confirm({
    title: "清除全部文本向量索引？",
    content: "影响所有知识库的文本向量检索。原文件、解析文本、切片及图像向量均保留。清除后可切换或移除旧模型，再按需选择文档重新索引。",
    okText: "清除文本向量", cancelText: "取消", okButtonProps: { danger: true },
    onOk: async () => {
      if (!state || confirmedState.current?.generation !== state.generation ||
          confirmedState.current?.operation_phase === "clearing" || AgentAppsAuth.getUserInfo()?.role !== "system-admin") {
        message.warning("索引状态已变化，请刷新后重新确认。");
        return;
      }
      setBusy(true);
      try {
        await clearEmbeddingChunks({ model_id: "", source: "own", generation: state.generation, confirm_clear_chunks: true });
        message.success("文本向量已清除，原件和解析结果已保留。");
      } catch (err) { setError("清除未完成，请刷新状态后重试；运行中的索引任务需要先结束。"); throw err; }
      finally { setBusy(false); setWriteRevision(value => value + 1); }
    },
  });
  const maintenance = ["clearing", "cleanup_failed"].includes(state?.operation_phase || "");
  const readFailure = librariesFailed ? "资料库列表读取失败，请刷新重试。" : loadError;
  const statusLabel = state?.operation_phase === "clearing" ? "正在清理"
    : state?.operation_phase === "cleanup_failed" ? "清理未完成"
      : state?.index_identity === "verified" ? "模型已确认" : state?.model_name ? "索引待确认" : "未配置模型";
  const statusTag = (value: string, row?: IndexDocument) => {
    const manual = ["reembed:manual", "rebuild:manual"].includes(row?.embedding_version || "") && !["queued", "running", "processing", "failed"].includes(value);
    return <Tag color={manual ? "default" : value === "succeeded" ? "success" : value === "failed" ? "error" : ["queued", "running", "processing"].includes(value) ? "processing" : "default"}>
      {manual ? "待重新索引" : statusNames[value] || "待核实"}
    </Tag>;
  };
  return <>
    {paperTitle ? <Button type="text" className="paper-library-tool" aria-label="语义索引" icon={<DatabaseOutlined />}
      title="查看本论文集的语义检索覆盖范围，选择文档建立索引" onClick={() => void show()}>语义索引</Button>
      : <Button icon={<DatabaseOutlined />} onClick={() => void show()}>索引管理</Button>}
    <Modal title="文本向量索引管理" open={open} width={960} className="text-index-manager" footer={isAdmin && <section className="text-index-cleanup" aria-label="全局索引清理">
        <div><strong>清理全部文本向量</strong><p>影响所有资料库的向量检索。原文件、解析正文、切片和图片向量保留。</p></div>
      </section>}
      onCancel={() => { if (!busy) setOpen(false); }} destroyOnHidden>
      <p className="text-index-intro">{paperTitle ? "论文列表的“已解析”表示可阅读 PDF 结构。要在对话中按语义检索正文，请为需要的文档建立向量索引。" : "管理用于语义检索的文档。上传和解析不依赖向量模型。"}</p>
      {state?.index_identity === "legacy_unknown" && <Alert className="text-index-error" type="warning" showIcon message="旧向量索引待处理" description="模型已移除或旧索引身份尚未确认。原文件、解析正文和旧向量保留；选择新模型后，按提示清理旧向量并重新索引。" />}
      {ragAvailability !== "ready" && <Alert type="info" showIcon
        message={ragAvailability === "missing" ? "向量索引需要本地知识库组件" : "正在确认知识库组件状态"}
        description="原文件上传、原生解析和阅读仍可使用。安装并启用组件后再建立向量索引。"
        action={ragAvailability === "missing" ? <a href="/settings?section=system_tools#python-rag-dependency">安装并启用组件</a> : <Button onClick={refreshRAG}>重新检查</Button>} />}
      {state && !state.model_name && <Alert type="info" showIcon message="尚未选择默认向量模型"
        description="清空索引后可以重新选择原模型，也可以选择其他模型。"
        action={<a href="/settings?section=model_defaults">配置向量模型</a>} />}
      <section className="text-index-overview" aria-label="当前向量模型">
        <div className="text-index-model">
          <span className="text-index-model-icon" aria-hidden><DatabaseOutlined /></span>
          <div>
            <span className="text-index-caption">当前向量模型</span>
            <strong>{state?.model_name || (readFailure ? "模型状态暂不可用" : loading || librariesLoading ? "正在读取模型…" : "尚未配置向量模型")}</strong>
            <span className="text-index-model-meta">{state?.provider_name || (state ? "选择模型后即可建立向量索引" : "")}{state && <> <Tag>{statusLabel}</Tag></>}</span>
          </div>
        </div>
        <div className="text-index-model-actions">
          <span><strong>{state?.indexed_knowledge_bases ?? "—"}</strong> 个资料库已索引</span>
          {!datasetId && <a href="/settings?section=model_defaults"><SettingOutlined /> 切换默认模型</a>}
        </div>
      </section>
      {(error || readFailure) && <Alert className="text-index-error" type="error" showIcon message={readFailure || error} />}
      <div className="text-index-documents">
        <div className="text-index-library-toolbar">
          {!datasetId ? <div className="text-index-library-select">
            <label htmlFor="text-index-library">资料库</label>
            <Select id="text-index-library" aria-label="选择知识库" placeholder="选择资料库" showSearch optionFilterProp="label"
              options={libraries} value={dataset} loading={librariesLoading} disabled={busy} suffixIcon={<SearchOutlined />}
              onChange={(value: string) => { setDataset(value); setPage(1); setSelected([]); setRows([]); setTotal(0); setError(""); }} />
          </div> : <h3>{paperTitle || "文档索引"}</h3>}
          <div className="text-index-library-actions">
            <Button aria-label="刷新状态" icon={<ReloadOutlined spin={loading} />} onClick={retry} disabled={busy || loading || librariesLoading}>刷新状态</Button>
            {isAdmin && <Button danger icon={<DeleteOutlined />} disabled={!ready || !state || state.operation_phase === "clearing"} onClick={clear}>清理全部向量</Button>}
          </div>
        </div>
        <div className="text-index-selection-bar">
          <span>{selected.length ? <>已选择 <strong>{selected.length}</strong> 份文档</> : "选择需要参与向量检索的文档"}<small>每次最多 20 份</small></span>
          <Button type="primary" loading={busy} disabled={!canSubmit} onClick={() => void reindex()}>
            {selected.length ? `建立索引（${selected.length}）` : "建立索引"}
          </Button>
        </div>
        <Table<IndexDocument> rowKey="id" size="middle" dataSource={rows} loading={loading && rows.length === 0}
          scroll={{ x: 620 }} pagination={total ? { current: page, pageSize: 100, total, showSizeChanger: false,
            showTotal: (count: number) => `共 ${count} 份文档`, disabled: busy, onChange: (value: number) => { setPage(value); setRows([]); setSelected([]); } } : false}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={readFailure ? "暂时无法读取文档" : !dataset ? "选择资料库，查看文档的解析与索引状态" : "这个资料库还没有可索引的文档"} /> }}
          rowSelection={{ selectedRowKeys: selected, onChange: (keys: React.Key[]) => setSelected(keys.slice(0, 20)),
            getCheckboxProps: (row: IndexDocument) => ({ disabled: busy || maintenance || inProgress(row) || (selected.length >= 20 && !selected.includes(row.id)) }) }}
          columns={[
            { title: "文档", dataIndex: "name", width: "44%", render: (name: string, row: IndexDocument) => <div className="text-index-document-name"><FileTextOutlined /><span title={name || row.id}>{name || row.id}</span></div> },
            { title: paperTitle ? "检索文本" : "解析状态", dataIndex: "parse_status", width: 110, render: (value: string) => statusTag(value) },
            { title: "向量索引", dataIndex: "index_status", width: 130, render: (value: string, row: IndexDocument) => statusTag(value, row) },
            { title: "说明", dataIndex: "error", render: (value: string) => value ? <Tooltip title={value}><span className="text-index-document-error">{value}</span></Tooltip> : <span className="text-index-muted">—</span> },
          ]} />
      </div>

    </Modal>
  </>;
}
