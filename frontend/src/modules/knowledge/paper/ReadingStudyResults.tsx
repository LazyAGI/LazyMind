import { useEffect, useRef, useState } from 'react';
import { Button, Spin } from 'antd';
import type { Document } from 'react-pdf';
import { formulaNumber } from '@/components/ui/pdfFormulaReferences';
import { getLocalizedErrorMessage } from '@/components/request';
import type { PdfIRBlock, PdfIRDocument, PdfIRTarget } from '../api/pdfIR';
import { getReadingPreparation, type ReadingPreparation, type ReadingStudyResult } from '../api/readingPreparation';
import { studyKinds } from './ReadingPreparationAction';

type PdfDocument = Parameters<NonNullable<React.ComponentProps<typeof Document>['onLoadSuccess']>>[0];
function StudyThumbnail({ block, pdf }: { block: PdfIRBlock; pdf?: PdfDocument }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const element = canvas.current;
    if (!element || !pdf) return;
    let disposed = false;
    let task: ReturnType<Awaited<ReturnType<PdfDocument['getPage']>>['render']> | undefined;
    async function draw() {
      const page = await pdf!.getPage(block.page + 1);
      if (disposed) return;
      const [left, top, right, bottom] = block.bbox || [0, 0, 1, 1];
      const original = page.getViewport({scale: 1});
      if (!(right > left && bottom > top)) return;
      const scale = Math.min(3, 180 / ((right - left) * original.width), 124 / ((bottom - top) * original.height));
      const viewport = page.getViewport({scale});
      element!.width = Math.max(1, Math.ceil(viewport.width * (right - left)));
      element!.height = Math.max(1, Math.ceil(viewport.height * (bottom - top)));
      task = page.render({canvas: element!, viewport, transform: [1, 0, 0, 1, -left * viewport.width, -top * viewport.height]});
      await task.promise;
    }
    const start = () => { void draw().catch(() => {}); };
    const observer = typeof IntersectionObserver === 'undefined' ? undefined : new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) { observer?.disconnect(); start(); }
    });
    if (observer) observer.observe(element); else start();
    return () => { disposed = true; observer?.disconnect(); task?.cancel(); };
  }, [pdf, block]);
  return <canvas ref={canvas} className="study-thumbnail" aria-label="原文缩略图"/>;
}
export default function ReadingStudyResults({ target, ir, pdf, state, statusError, selected, onSelect }: {
  statusError?: string; target: PdfIRTarget; ir?: PdfIRDocument; pdf?: PdfDocument; state?: ReadingPreparation; selected?: string;
  onSelect: (block?: PdfIRBlock) => void;
}) {
  const [detail, setDetail] = useState<ReadingStudyResult>();
  const [error, setError] = useState('');
  const [retry, setRetry] = useState(0);
  const block = ir?.blocks.find(b => b.id === selected);
  const results = state?.capabilities?.flatMap(cap => cap.results || []) || [];
  const summary = results.find(item => item.block_id === selected)?.summary;
  useEffect(() => {
    let stale = false; setDetail(undefined); setError('');
    if (selected) getReadingPreparation(target.dataset, target.document, selected).then(result => {
      if (stale) return;
      const item = result.source_sha256 === ir?.source_sha256 ? result.capabilities?.flatMap(cap => cap.results || []).find(entry => entry.block_id === selected) : undefined;
      if (item?.explanation) setDetail(item); else setError('当前原文的解读尚未就绪。');
    }).catch(err => { if (!stale) setError(getLocalizedErrorMessage(err)); });
    return () => { stale = true; };
  }, [target.dataset, target.document, selected, summary, ir?.source_sha256, retry]);
  function label(b: PdfIRBlock) {
    const number = b.type === 'formula' ? formulaNumber(b) : b.image?.number || b.table?.number;
    const kind = b.type === 'image' ? '图' : b.type === 'table' ? '表' : '公式';
    return number ? `${kind} ${number}` : `${kind}（原文未编号）`;
  }
  const data = detail?.block_id === selected ? detail?.explanation : undefined;
  return <div className="study-result-panel">{block ? <>
    <Button type="link" onClick={() => onSelect()}>返回结果列表</Button>
    <h3>{label(block)} · 第 {block.page + 1} 页</h3>
    <StudyThumbnail block={block} pdf={pdf}/>
    {data && <><p>{data.summary}</p>{'reading' in data && data.reading && <p>{data.reading}</p>}
      {'symbols' in data && !!data.symbols?.length && <dl>{data.symbols.map((s,i) => <div key={i}><dt>{s.symbol}</dt><dd>{s.meaning}</dd></div>)}</dl>}
      <ul>{('observations' in data ? data.observations : data.steps)?.map((step,i) => <li key={i}>{step.text}</li>)}</ul>
      {!!data.evidence?.length && <details><summary>相关原文</summary>{data.evidence.map(source => <blockquote key={source.id}><small>第 {source.page + 1} 页</small><p>{source.text}</p></blockquote>)}</details>}
      {!!data.warnings?.length && <details><summary>解读说明</summary>{data.warnings.map(warning => <p key={warning}>{warning}</p>)}</details>}
    </>}
    {!data && (error ? <p>{error} <Button size="small" onClick={() => setRetry(v => v + 1)}>重试</Button></p> : <Spin/>)}
  </> : !state ? statusError ? <p role="alert">{statusError}</p> : <Spin/> : !results.length ? <p>暂无已生成的解读。点击「研读论文」可查看本篇进度。</p> : !ir ? <p>正在读取原文位置…</p> : studyKinds.map(kind => {
    const cap = state.capabilities?.find(c => c.id === kind.id);
    if (!cap?.results?.length) return null;
    return <section key={kind.id}><h3>{kind.name}解读 · {cap.completed}</h3>{cap.results.map(result => {
      const item = ir.blocks.find(b => b.id === result.block_id);
      return item && <button className="study-result-item" key={item.id} onClick={() => onSelect(item)}><StudyThumbnail block={item} pdf={pdf}/><span><strong>{label(item)} · 第 {item.page + 1} 页</strong><small>{result.summary}</small></span></button>;
    })}</section>;
  })}</div>;
}
