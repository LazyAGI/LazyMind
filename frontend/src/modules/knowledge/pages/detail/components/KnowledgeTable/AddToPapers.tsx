import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Alert, Button, Checkbox, Modal, Pagination, Select, Space, message } from "antd";
import type { CheckboxChangeEvent } from "antd/es/checkbox";
import { v4 as uuid } from "uuid";
import {
  importLibraryPdf, pdfOriginalHref, pdfTargets, previewLibraryPdf, type PdfReceipt, type PdfReview, type PdfTarget,
} from "@/modules/knowledge/api/libraryPdfTransfer";
import "./AddToPapers.scss";

export interface TransferFile {
  id: string;
  name: string;
  kind: "pdf" | "folder" | "other";
}
interface Props {
  source: string;
  files: TransferFile[];
  current: () => boolean;
  denied: () => void;
  close: () => void;
  zh: boolean;
}
interface Row extends TransferFile {
  checked?: boolean;
  request?: string;
  review?: PdfReview;
  receipt?: PdfReceipt;
  problem?: string;
}

const pageSize = 30;
const isChecked = (row: Row) => !!row.checked && !!row.review && !row.receipt;
function initialProgress(files: TransferFile[]) {
  const pages: Row[][] = [];
  for (let i = 0; i < files.length; i += pageSize) pages.push(files.slice(i, i + pageSize));
  return { pages, checked: 0, failed: 0, variants: 0, saved: 0, existing: 0 };
}

// Copy just the pages touched by a batch, and update the summary by delta.
// The full selection is only materialized once, on explicit submission.
function applyChanges(previous: ReturnType<typeof initialProgress>, changes: Map<number, Partial<Row>>) {
  const next = { ...previous, pages: previous.pages.slice() };
  function count(row: Row, delta: number) {
    if (isChecked(row)) next.checked += delta;
    if (row.problem) next.failed += delta;
    if (!row.receipt && row.review?.status === "variant") next.variants += delta;
    if (row.receipt?.status === "imported") next.saved += delta;
    if ((row.receipt || row.review)?.status === "already_present") next.existing += delta;
  }
  for (const [index, fields] of changes) {
    const page = Math.floor(index / pageSize), offset = index % pageSize;
    if (next.pages[page] === previous.pages[page]) next.pages[page] = previous.pages[page].slice();
    const old = next.pages[page][offset];
    count(old, -1);
    const row = { ...old, ...fields };
    next.pages[page][offset] = row;
    count(row, 1);
  }
  return next;
}

function errorDetails(error: unknown) {
  const failure = error as { response?: { status?: number; data?: { code?: string } }; message?: string };
  return { status: failure?.response?.status, code: failure?.response?.data?.code || failure?.message };
}

function destination(target: PdfTarget, zh: boolean, duplicate: boolean) {
  const owner = target.is_owner ? (zh ? "我创建的" : "Mine") : target.creator;
  return [target.display_name, owner, duplicate && target.dataset_id.slice(-8)].filter(Boolean).join(" · ");
}

export default function AddToPapers({ source, files, current, denied, close, zh }: Props) {
  const t = (chinese: string, english: string) => zh ? chinese : english;
  const [targets, setTargets] = useState<PdfTarget[]>();
  const [problem, setProblem] = useState("");
  const [target, setTarget] = useState<PdfTarget>();
  const [{ pages, checked, failed, variants, saved, existing }, setProgress] = useState(() => initialProgress(files));
  const positions = useMemo(() => new Map(files.map((row, index) => [row.id, index])), [files]);
  const [busy, setBusy] = useState<"preview" | "submit">();
  const [started, setStarted] = useState(false);
  const [page, setPage] = useState(1);
  const [stopping, setStopping] = useState(false);
  const stop = useRef(false);
  const [reload, setReload] = useState(0);
  const job = useRef<AbortController | null>(null);
  const latest = useRef({ current, denied, close });
  latest.current = { current, denied, close };
  const hasPdf = useMemo(() => files.some(file => file.kind === "pdf"), [files]);
  const options = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of targets || []) counts.set(item.display_name, (counts.get(item.display_name) || 0) + 1);
    return targets?.map(item => ({ value: item.dataset_id, label: destination(item, zh, counts.get(item.display_name)! > 1) }));
  }, [targets, zh]);
  const begin = () => {
    job.current?.abort();
    const controller = new AbortController();
    job.current = controller;
    return { signal: controller.signal, valid: () => !controller.signal.aborted && latest.current.current() };
  };
  useLayoutEffect(() => () => job.current?.abort(), []);
  const invalidate = (error: unknown) => {
    const { code, status } = errorDetails(error);
    if (status === 401 || code === "SOURCE_DATASET_FORBIDDEN" || code === "STALE_AUTH_SESSION") {
      job.current?.abort();
      latest.current.close();
      latest.current.denied();
      message.warning(t("来源库访问权限已变化，请重新选择文件。", "Source access changed. Select the files again."));
      return true;
    }
    if (code !== "TARGET_DATASET_FORBIDDEN") return false;
    job.current?.abort();
    setTargets(undefined);
    setTarget(undefined);
    setProgress(initialProgress(files));
    setBusy(undefined);
    setProblem(t("目标论文集已不可用，已停止添加。已保存的副本不会撤回。", "Destination unavailable. Stopped adding. Saved copies remain."));
    return true;
  };
  useEffect(() => {
    if (!hasPdf || !latest.current.current()) return;
    const { signal, valid } = begin();
    void pdfTargets(signal).then(list => {
      if (valid()) setTargets(list.filter(item => item.dataset_id !== source));
    }, error => {
      if (valid() && !invalidate(error)) setProblem(t("无法获取论文集", "Could not load paper collections"));
    });
    return () => job.current?.abort();
  }, [hasPdf, source, reload]);

  const locked = useRef(false);

  async function process(destination: PdfTarget, items: Row[], submit: boolean) {
    if (locked.current || !current() || !items.length) return;
    locked.current = true;
    stop.current = false;
    setStopping(false);
    const { valid, signal } = begin();
    // Parallel previews can resolve within the same event loop turn. Publish
    // progress at most ten times a second, and always flush before unlocking.
    let pending = new Map<number, Partial<Row>>();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const flush = () => {
      timer = undefined;
      if (!valid() || pending.size === 0) return;
      const changes = pending;
      pending = new Map();
      setProgress(previous => applyChanges(previous, changes));
    };
    const patch = (id: string, fields: Partial<Row>) => {
      pending.set(positions.get(id)!, fields);
      timer ??= setTimeout(flush, 100);
    };
    setBusy(submit ? "submit" : "preview");
    setProblem("");
    try {
      if (submit) {
        const list = await pdfTargets(signal);
        if (!valid()) return;
        const fresh = list.find(candidate => candidate.dataset_id === destination.dataset_id);
        if (!fresh || fresh.display_name !== destination.display_name || fresh.creator !== destination.creator
          || fresh.share_type !== destination.share_type || fresh.is_owner !== destination.is_owner) {
          invalidate({ message: "TARGET_DATASET_FORBIDDEN" });
          return;
        }
        setStarted(true);
      }
      // Serial writes allow later PDFs to see earlier versions from this batch.
      // A new collision must return to preview, never turn into implicit consent.
      let next = 0;
      const worker = async () => {
        while (valid() && !stop.current && next < items.length) {
          const row = items[next++];
          const params = { source_dataset_id: source, target_dataset_id: destination.dataset_id, document_id: row.id };
          try {
            if (submit && row.review && row.request) {
              const receipt = await importLibraryPdf({ ...params, confirmed: true, idempotency_key: row.request,
                source_sha256: row.review.source_sha256, source_version: row.review.source_version,
                allow_variant: row.review.status === "variant" && row.checked === true }, signal);
              if (valid()) patch(row.id, { receipt, checked: false, problem: undefined });
            } else if (!submit) {
              const review = await previewLibraryPdf(params, signal);
              if (valid()) patch(row.id, { review, request: uuid(), checked: review.status === "ready", problem: undefined });
            }
          } catch (error) {
            if (!valid() || invalidate(error)) return;
            const { status, code } = errorDetails(error);
            const retrySubmit = submit && (!status || status >= 500 || status === 429 || status === 408);
            const issue = status === 403 || status === 404 ? t("文件不可用或无权读取", "Unavailable or no access")
              : code === "PDF_REQUIRED" ? t("未找到可用的 PDF 原件", "PDF original unavailable")
              : code === "VARIANT_CONFIRMATION_REQUIRED" ? t("发现可能重复，请重新预检", "Possible duplicate. Check again")
              : status === 409 ? t("文件或目标已变化，请重新预检", "File or destination changed. Check again")
              : retrySubmit ? t("未确认结果，可重试添加", "Result unknown. Retry adding")
              : t("无法处理，请重新预检", "Could not process. Check again");
            if (retrySubmit) patch(row.id, { problem: issue });
            else patch(row.id, { problem: issue, checked: false, review: undefined, request: undefined });
          }
        }
      };
      await Promise.all(Array.from({ length: submit ? 1 : Math.min(3, items.length) }, worker));
    } catch (error) {
      if (valid() && !invalidate(error)) setProblem(t("无法核对目标权限，请重试。", "Could not verify destination access. Retry."));
    } finally {
      clearTimeout(timer);
      flush();
      locked.current = false;
      if (valid()) setBusy(undefined);
    }
  }

  function describe(row: Row) {
    if (row.kind === "folder") return t("跳过文件夹，仅处理已勾选的文件", "Folder skipped. Only checked files are included");
    if (row.kind !== "pdf") return t("已跳过 · 非 PDF", "Skipped · Not PDF");
    if (row.problem) return row.problem;
    const result = row.receipt || row.review;
    const match = result?.matched_title ? ` · ${result.matched_title}` : "";
    switch (result?.status) {
      case "already_present": return t("已有相同 PDF，无需添加", "Identical PDF already present") + match;
      case "imported": return t("已保存 PDF 副本", "PDF copy saved");
      case "ready": return t("可添加", "Ready");
      case "variant": return t("可能重复 · 勾选后单独添加", "Possible duplicate · Check to add separately") + match;
      default: return target ? t("正在预检…", "Checking…") : t("待选择目标", "Choose a destination");
    }
  }

  const submitting = busy === "submit";
  return <Modal open width={680} title={t("添加到论文集", "Add to paper collection")}
    maskClosable={false} closable={!submitting} keyboard={!submitting} onCancel={close}
    footer={<Space>
      {target && !!(saved || existing) && <Button type="link" target="_blank" rel="noopener noreferrer"
        href={`/lib/knowledge/detail/${encodeURIComponent(target.dataset_id)}`}>{t("打开目标论文集 ↗", "Open collection ↗")}</Button>}
      {submitting ? <Button disabled={stopping || checked <= 1}
        onClick={() => { stop.current = true; setStopping(true); }}>
        {stopping ? t("正在结束当前项", "Finishing current file") : t("停止后续添加", "Stop after this file")}
      </Button> : <Button onClick={close}>{started ? t("完成", "Done") : t("取消", "Cancel")}</Button>}
      <Button type="primary" disabled={!target || !!busy || !checked} loading={submitting}
        onClick={() => target && void process(target, pages.flatMap(items => items.filter(isChecked)), true)}>
        {started ? t("继续添加", "Continue") : t("确认添加", "Add")} ({checked})
      </Button>
    </Space>}>
    <div className="add-to-papers">
      {hasPdf && <Select aria-label={t("目标论文集", "Destination collection")} showSearch optionFilterProp="label"
        placeholder={t("选择可上传的论文集", "Choose a collection you can upload to")}
        value={target?.dataset_id} loading={!targets && !problem} disabled={!targets?.length || !!busy || started}
        options={options}
        onChange={(id: string) => {
          const item = targets?.find(candidate => candidate.dataset_id === id);
          if (!item || !current()) return;
          setPage(1);
          setTarget(item);
          setProgress(initialProgress(files));
          void process(item, files.filter(file => file.kind === "pdf"), false);
        }}/>}
      {hasPdf && <div>{t("原文件保留在当前库。目标论文集中有读取权限的人都能看到副本。不会替换或合并已有论文。",
        "Originals stay here. Anyone who can read the destination can see the copies. Existing papers are never replaced or merged.")}</div>}
      {!hasPdf && <Alert type="info" message={t("请选择 PDF 文件。", "Choose PDF files.")}/>}
      {targets?.length === 0 && <Alert type="info" message={t("暂无可上传的论文集。请先创建论文集或申请上传权限。", "Create a paper collection or request upload access.")}/>}
      {problem && <Alert type="warning" message={problem} action={!targets && !started ? <Button size="small"
        onClick={() => { setProblem(""); setReload(value => value + 1); }}>{t("重试", "Retry")}</Button> : undefined}/>}
      <section key={page}>
        {pages[page - 1]?.map(row => {
          const href = target && pdfOriginalHref(target.dataset_id, row.receipt || row.review);
          return <div className="add-to-papers-row" key={row.id}>
            <Checkbox checked={!!row.checked} disabled={!!busy || !row.review || row.review.status === "already_present" || !!row.receipt}
              onChange={(event: CheckboxChangeEvent) => {
                const update = new Map([[positions.get(row.id)!, { checked: event.target.checked }]]);
                setProgress(previous => applyChanges(previous, update));
              }}>
              {row.name}
              {row.review?.name && row.name !== row.review.name && !row.name.endsWith("/" + row.review.name)
                && <small> → {row.review.name}</small>}
            </Checkbox>
            <span className={row.problem ? "problem" : ""}>{describe(row)}</span>
            {href && <a href={href} target="_blank" rel="noopener noreferrer"
              aria-label={t(`打开原件 ${row.name}`, `Open PDF ${row.name}`)}>{t("打开原件 ↗", "Open PDF ↗")}</a>}
            {row.problem && !row.review && target && <Button type="link" size="small" disabled={!!busy}
              onClick={() => void process(target, [row], false)}>{t("重新预检", "Check again")}</Button>}
          </div>;
        })}
      </section>
      {files.length > pageSize && <Pagination size="small" current={page} pageSize={pageSize} total={files.length} showSizeChanger={false}
        onChange={(value: number) => setPage(value)}/>}
      <div role="status">
        {busy === "preview" ? t("正在预检", "Checking") : submitting ? t("正在添加", "Adding") : ""}
        {target && t(` 已保存 ${saved} · 已有 ${existing} · 已选 ${checked}`, ` Saved ${saved} · Existing ${existing} · Selected ${checked}`)}
        {variants > 0 && t(` · 可能重复 ${variants}`, ` · Possible duplicates ${variants}`)}
        {failed > 0 && t(` · 待处理 ${failed}`, ` · Unresolved ${failed}`)}
      </div>
      {saved > 0 && <div>{t("已保存的是独立 PDF。后台将尝试补全题录，研读按个人设置执行。",
        "Independent PDF copies saved. Bibliography completion is attempted separately. Reading follows your preferences.")}</div>}
    </div>
  </Modal>;
}
