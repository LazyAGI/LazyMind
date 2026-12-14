import { Fragment } from "react";
import type { PdfIRBlock } from "@/modules/knowledge/api/pdfIR";
import { paperVisualLabel, usePaperReaderLabels } from "./paperReaderLabels";
import "./PdfFigureLayer.css";

interface FigureLayerProps {
  blocks: PdfIRBlock[];
  allBlocks: PdfIRBlock[];
  onSelect: (block: PdfIRBlock) => void;
  onAsk?: (block: PdfIRBlock) => void;
  selectedId?: string;
}

export function PdfFigureLayer({ blocks, allBlocks, onSelect, onAsk, selectedId }: FigureLayerProps) {
  const { label, language } = usePaperReaderLabels();
  return <div className="pdf-figure-layer">{blocks.map(block => {
    const box = block.bbox;
    if (!box || box.length !== 4 || !box.every(n => Number.isFinite(n) && n >= 0 && n <= 1)
        || box[0] >= box[2] || box[1] >= box[3]) return null;
    const title = paperVisualLabel(block, allBlocks, label);
    const ask = language === "zh" ? "发送到聊天" : "Send to chat";
    return <Fragment key={block.id}>
      <button type="button" style={{ left: `${Math.min(94, box[2] * 100)}%`, top: `${box[1] * 100}%` }}
        aria-label={title} onClick={() => onSelect(block)}>▧</button>
      {onAsk && <button type="button" className="pdf-figure-ask" aria-label={`${ask} · ${title}`}
        aria-pressed={selectedId === block.id}
        style={{ left: `${box[0] * 100}%`, top: `${box[1] * 100}%`, width: `${(box[2]-box[0])*100}%`, height: `${(box[3]-box[1])*100}%` }}
        onClick={() => onAsk(block)}><span>{ask}</span></button>}
    </Fragment>;
  })}</div>;
}
