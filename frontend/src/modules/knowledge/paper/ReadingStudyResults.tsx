import {isPaperFigure} from '@/components/ui/paperReaderLabels';
import { useEffect, useRef } from 'react';
import { Spin } from 'antd';
import type { Document } from 'react-pdf';
import { effectiveStudyFormula, formulaNumber } from '@/components/ui/pdfFormulaReferences';
import type { PdfIRBlock, PdfIRDocument } from '../api/pdfIR';
import type { ReadingPreparation } from '../api/readingPreparation';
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
export default function ReadingStudyResults({ ir, pdf, state, statusError, onSelect }: {
  statusError?: string; ir?: PdfIRDocument; pdf?: PdfDocument; state?: ReadingPreparation;
  onSelect: (block: PdfIRBlock) => void;
}) {
  const results = state?.capabilities?.flatMap(cap => cap.results || []) || [];
  function label(b: PdfIRBlock) {
    const number = b.type === 'formula' ? formulaNumber(b) : b.image?.number || b.table?.number;
    const kind = isPaperFigure(b.type) ? '图' : b.type === 'table' ? '表' : '公式';
    return number ? `${kind} ${number}` : `${kind}（原文未编号）`;
  }
  return <div className="study-result-panel">{!state ? statusError ? <p role="alert">{statusError}</p> : <Spin/> : !results.length ? <p>暂无已生成的解读。点击「研读论文」可查看本篇进度。</p> : !ir ? <p>正在读取原文位置…</p> : studyKinds.map(kind => {
    const cap = state.capabilities?.find(c => c.id === kind.id);
    if (!cap?.results?.length) return null;
    return <section key={kind.id}><h3>{kind.name}解读 · {cap.completed}</h3>{cap.error_message&&<p role="status">{cap.error_message}</p>}{cap.results.map(result => {
      const source = ir.blocks.find(b => b.id === result.block_id);
      const item = source?.type === 'formula' ? effectiveStudyFormula(source) : source;
      return item && <button className="study-result-item" key={item.id} onClick={() => onSelect(item)}><StudyThumbnail block={item} pdf={pdf}/><strong>{label(item)} · 第 {item.page + 1} 页</strong></button>;
    })}</section>;
  })}</div>;
}
