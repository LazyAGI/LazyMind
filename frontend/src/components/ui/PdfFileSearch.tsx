import { CloseOutlined, LeftOutlined, RightOutlined, SearchOutlined } from "@ant-design/icons";
import { useEffect, useId, useRef, useState } from "react";
import { usePaperReaderLabels } from "./paperReaderLabels";
import { searchPdfPages, type PdfSearchPage } from "./searchPdfPages";

interface SearchablePdf {
  numPages: number;
  getPage(page: number): Promise<{ getTextContent(): Promise<{ items: unknown[] }> }>;
}

export function PdfFileSearch({ pdf, onJump }: { pdf?: SearchablePdf; onJump: (page: number) => void }) {
  const { label, language } = usePaperReaderLabels();
  const panelId = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [matches, setMatches] = useState<PdfSearchPage[]>([]);
  const [activeIndex, setActiveIndex] = useState(0);
  const [searching, setSearching] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => { if (open) input.current?.focus(); }, [open]);
  useEffect(() => {
    const controller = new AbortController();
    setMatches([]);
    setActiveIndex(0);
    setFailed(false);
    if (!open || !pdf || !query.trim()) {
      setSearching(false);
      return () => controller.abort();
    }
    setSearching(true);
    const timer = window.setTimeout(() => {
      void searchPdfPages(pdf, query, controller.signal).then(found => {
        if (!controller.signal.aborted) setMatches(found);
      }).catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      }).finally(() => {
        if (!controller.signal.aborted) setSearching(false);
      });
    }, 180);
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [pdf, open, query]);

  const close = () => { setOpen(false); trigger.current?.focus(); };
  const jump = (index: number) => {
    if (!matches.length) return;
    const next = (index + matches.length) % matches.length;
    setActiveIndex(next);
    onJump(matches[next].page);
  };
  const status = searching ? label("searching") : failed ? label("searchError")
    : query.trim() && !matches.length ? label("noMatches")
      : matches.length ? `${activeIndex + 1} / ${matches.length} · ${label("pageLabel", { page: matches[activeIndex].page })}` : "";

  return <div className="pdf-file-search">
    <button ref={trigger} type="button" className="pdf-file-search__trigger" aria-label={label("search")}
      title={label("search")} aria-expanded={open} aria-controls={panelId} disabled={!pdf}
      onClick={() => setOpen(value => !value)}><SearchOutlined aria-hidden="true" /></button>
    {open && <div id={panelId} className="pdf-file-search__panel" role="search" onKeyDown={event => {
      if (event.key === "Escape") { event.preventDefault(); close(); }
    }}>
      <div className="pdf-file-search__field">
        <SearchOutlined aria-hidden="true" />
        <input ref={input} type="search" aria-label={label("search")} placeholder={label("search")}
          value={query} onChange={event => setQuery(event.target.value)} onKeyDown={event => {
            if (event.key === "Enter") { event.preventDefault(); jump(event.shiftKey ? activeIndex - 1 : activeIndex); }
          }} />
        <button type="button" aria-label={label("dismiss")} onClick={close}><CloseOutlined aria-hidden="true" /></button>
      </div>
      <div className="pdf-file-search__results">
        <span role="status" aria-live="polite">{status}</span>
        <div className="pdf-file-search__paging">
          <button type="button" aria-label={label("previousMatch")} disabled={!matches.length || searching}
            onClick={() => jump(activeIndex - 1)}><LeftOutlined aria-hidden="true" /></button>
          <button type="button" aria-label={label("nextMatch")} disabled={!matches.length || searching}
            onClick={() => jump(activeIndex + 1)}><RightOutlined aria-hidden="true" /></button>
        </div>
      </div>
      {matches.length > 0 && <small>{language === "zh"
        ? `共 ${matches.reduce((sum, item) => sum + item.count, 0)} 处命中，按页面跳转`
        : `${matches.reduce((sum, item) => sum + item.count, 0)} matches across these pages`}</small>}
    </div>}
  </div>;
}
