import React, { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';

type Point = { x: number; y: number };
type Anchor = Point & { screenX: number; screenY: number };
type View = { width: number; height: number; scale: number; stageW: number; stageH: number; graphW: number; graphH: number };
const HIDE_DELAY = 900;

/** Shared viewport for embedded and modal graphs. Topology stays in StateGraphView. */
export default function GraphViewport({ width, height, children }: {
  width: number; height: number; children: (scale: number) => React.ReactNode;
}) {
  const { t } = useTranslation();
  const id = useId();
  const scrollRef = useRef<HTMLDivElement>(null);
  const [viewport, setViewport] = useState({ width: 0, height: 0 });
  const [zoom, setZoom] = useState<number | null>(null);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  const [barsVisible, setBarsVisible] = useState(false);
  const [panning, setPanning] = useState(false);
  const previousView = useRef<View | null>(null);
  const pendingAnchor = useRef<Anchor | null>(null);
  const hideTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const userScrollUntil = useRef(0);
  const drag = useRef<{ id: number; x: number; y: number; left: number; top: number } | null>(null);
  const barDragging = useRef(false);
  const dragged = useRef(false);
  const touches = useRef(new Map<number, Point>());
  const pinch = useRef<{ distance: number; scale: number; anchor: Anchor } | null>(null);

  const hideLater = useCallback(() => {
    clearTimeout(hideTimer.current);
    hideTimer.current = setTimeout(() => {
      if (!drag.current && !barDragging.current) setBarsVisible(false);
    }, HIDE_DELAY);
  }, []);
  const reveal = useCallback(() => { setBarsVisible(true); hideLater(); }, [hideLater]);
  useEffect(() => () => clearTimeout(hideTimer.current), []);

  useLayoutEffect(() => {
    const scroll = scrollRef.current!;
    const measure = () => setViewport({ width: scroll.clientWidth, height: scroll.clientHeight });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(scroll);
    return () => observer.disconnect();
  }, []);

  const fitZoom = viewport.width > 0 && viewport.height > 0
    ? Math.min(1, viewport.width / width, viewport.height / height) : 1;
  const scale = zoom ?? fitZoom;
  const scaleRef = useRef(scale);
  const minZoom = Math.min(0.1, fitZoom);
  const stageW = Math.max(viewport.width, width * scale) + viewport.width;
  const stageH = Math.max(viewport.height, height * scale) + viewport.height;

  const pointAt = useCallback((screenX: number, screenY: number): Anchor => {
    const scroll = scrollRef.current!, view = previousView.current!;
    return {
      x: (scroll.scrollLeft + screenX - (view.stageW - view.graphW * view.scale) / 2) / view.scale,
      y: (scroll.scrollTop + screenY - (view.stageH - view.graphH * view.scale) / 2) / view.scale,
      screenX, screenY,
    };
  }, []);
  const zoomAt = useCallback((next: number, anchor?: Anchor) => {
    const scroll = scrollRef.current!;
    const clamped = Math.max(minZoom, Math.min(2, next));
    // Capture the anchor before resizing the scroll surface (the browser may
    // otherwise clamp scroll offsets before the layout effect can read them).
    pendingAnchor.current = anchor ?? pointAt(scroll.clientWidth / 2, scroll.clientHeight / 2);
    scaleRef.current = clamped;
    setZoom(clamped);
    // A pinch at the zoom limit can still pan as its midpoint moves.
    if (clamped === previousView.current?.scale && anchor) {
      scroll.scrollLeft = (stageW - width * clamped) / 2 + anchor.x * clamped - anchor.screenX;
      scroll.scrollTop = (stageH - height * clamped) / 2 + anchor.y * clamped - anchor.screenY;
      pendingAnchor.current = null;
    }
    reveal();
  }, [minZoom, pointAt, reveal, stageW, stageH, width, height]);

  useLayoutEffect(() => {
    const scroll = scrollRef.current!, previous = previousView.current;
    if (zoom === null || !previous || previous.graphW !== width || previous.graphH !== height) {
      scroll.scrollLeft = (stageW - viewport.width) / 2;
      scroll.scrollTop = (stageH - viewport.height) / 2;
    } else {
      const anchor = pendingAnchor.current ?? pointAt(previous.width / 2, previous.height / 2);
      scroll.scrollLeft = (stageW - width * scale) / 2 + anchor.x * scale - (pendingAnchor.current ? anchor.screenX : viewport.width / 2);
      scroll.scrollTop = (stageH - height * scale) / 2 + anchor.y * scale - (pendingAnchor.current ? anchor.screenY : viewport.height / 2);
    }
    pendingAnchor.current = null;
    previousView.current = { ...viewport, scale, stageW, stageH, graphW: width, graphH: height };
    scaleRef.current = scale;
    setOffset({ x: scroll.scrollLeft, y: scroll.scrollTop });
  }, [viewport.width, viewport.height, scale, stageW, stageH, width, height, zoom, pointAt]);

  useEffect(() => {
    const scroll = scrollRef.current!;
    const wheel = (event: WheelEvent) => {
      userScrollUntil.current = Date.now() + 1600;
      reveal();
      // Precision trackpads send pinch as Ctrl+wheel. Plain wheel/two-finger
      // translation keeps the browser's native scrolling and momentum.
      if (!event.ctrlKey) return;
      event.preventDefault();
      const rect = scroll.getBoundingClientRect();
      const delta = event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? scroll.clientHeight : 1);
      zoomAt(scaleRef.current * Math.exp(-delta * 0.01), pointAt(event.clientX - rect.left, event.clientY - rect.top));
    };
    scroll.addEventListener('wheel', wheel, { passive: false });
    return () => scroll.removeEventListener('wheel', wheel);
  }, [pointAt, reveal, zoomAt]);

  const beginPinch = () => {
    const [a, b] = [...touches.current.values()];
    const rect = scrollRef.current!.getBoundingClientRect();
    pinch.current = { distance: Math.max(1, Math.hypot(b.x - a.x, b.y - a.y)), scale: scaleRef.current,
      anchor: pointAt((a.x + b.x) / 2 - rect.left, (a.y + b.y) / 2 - rect.top) };
    drag.current = null;
    dragged.current = true;
  };
  const endPointer = (event: React.PointerEvent<HTMLDivElement>) => {
    touches.current.delete(event.pointerId);
    pinch.current = null;
    if (touches.current.size >= 2) beginPinch();
    else if (touches.current.size === 1) {
      const [id, point] = [...touches.current.entries()][0], scroll = scrollRef.current!;
      drag.current = { id, ...point, left: scroll.scrollLeft, top: scroll.scrollTop };
    } else { drag.current = null; setPanning(false); hideLater(); }
    if (event.currentTarget.hasPointerCapture(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
  };

  return <div className={`state-graph-view__canvas${barsVisible ? ' state-graph-view__canvas--bars-visible' : ''}`}
    onPointerMove={event => {
      const rect = event.currentTarget.getBoundingClientRect();
      if (rect.right - event.clientX < 20 || rect.bottom - event.clientY < 20) reveal();
    }} onPointerLeave={hideLater}>
    <div ref={scrollRef} id={id} className={`sgv-scroll${panning ? ' sgv-scroll--panning' : ''}`}
      tabIndex={0} role='region' aria-label={t('chat.workflowGraph.title')}
      onScroll={event => {
        setOffset({ x: event.currentTarget.scrollLeft, y: event.currentTarget.scrollTop });
        if (Date.now() < userScrollUntil.current || drag.current || barDragging.current) reveal();
      }}
      onKeyDown={() => { userScrollUntil.current = Date.now() + 1600; reveal(); }}
      onPointerDown={event => {
        if (event.button !== 0) return;
        if (touches.current.size === 0) dragged.current = false;
        // Popover controls belong to node details, not the canvas gesture surface.
        if ((event.target as Element).closest('.ant-popover, .ant-tooltip')) return;
        if (event.pointerType === 'touch') {
          touches.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
          if (touches.current.size === 2) beginPinch();
        }
        if (touches.current.size < 2) drag.current = { id: event.pointerId, x: event.clientX, y: event.clientY,
          left: event.currentTarget.scrollLeft, top: event.currentTarget.scrollTop };
      }}
      onPointerMove={event => {
        if (touches.current.has(event.pointerId)) {
          touches.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
          if (touches.current.size >= 2 && pinch.current) {
            const [a, b] = [...touches.current.values()], rect = event.currentTarget.getBoundingClientRect();
            event.currentTarget.setPointerCapture(event.pointerId);
            zoomAt(pinch.current.scale * Math.hypot(b.x - a.x, b.y - a.y) / pinch.current.distance,
              { ...pinch.current.anchor, screenX: (a.x + b.x) / 2 - rect.left, screenY: (a.y + b.y) / 2 - rect.top });
            return;
          }
        }
        const start = drag.current;
        if (!start || start.id !== event.pointerId) return;
        if (event.buttons !== 1) { endPointer(event); return; }
        const dx = event.clientX - start.x, dy = event.clientY - start.y;
        if (!dragged.current && Math.hypot(dx, dy) < 4) return;
        dragged.current = true;
        event.currentTarget.setPointerCapture(event.pointerId);
        setPanning(true);
        event.currentTarget.scrollLeft = start.left - dx;
        event.currentTarget.scrollTop = start.top - dy;
        reveal();
      }} onPointerUp={endPointer} onPointerCancel={endPointer} onLostPointerCapture={event => { if (event.target === event.currentTarget) endPointer(event); }}
      onClickCapture={event => { if (dragged.current) { event.preventDefault(); event.stopPropagation(); } }}>
      <div className='state-graph-view__stage' style={{ width: stageW, height: stageH }}>{children(scale)}</div>
    </div>
    <div className='state-graph-view__controls' role='toolbar' aria-label={t('chat.workflowGraph.zoomControls')}>
      <button type='button' aria-label={t('chat.workflowGraph.zoomOut')} disabled={scale <= minZoom} onClick={() => zoomAt(scale / 1.25)}>−</button>
      <span>{Math.round(scale * 100)}%</span>
      <button type='button' aria-label={t('chat.workflowGraph.zoomIn')} disabled={scale >= 2} onClick={() => zoomAt(scale * 1.25)}>+</button>
    </div>
    {(['horizontal', 'vertical'] as const).map(axis => <OverlayScrollbar key={axis} axis={axis} controls={id}
      label={t(`chat.workflowGraph.${axis}Scroll`)} viewport={axis === 'horizontal' ? viewport.width : viewport.height}
      total={axis === 'horizontal' ? stageW : stageH} offset={axis === 'horizontal' ? offset.x : offset.y}
      onActivity={reveal} onEnd={() => { barDragging.current = false; hideLater(); }}
      onStart={() => { barDragging.current = true; reveal(); }}
      onChange={value => { scrollRef.current![axis === 'horizontal' ? 'scrollLeft' : 'scrollTop'] = value; reveal(); }} />)}
  </div>;
}

function OverlayScrollbar({ axis, label, controls, viewport, total, offset, onChange, onActivity, onStart, onEnd }: {
  axis: 'horizontal' | 'vertical'; label: string; controls: string; viewport: number; total: number; offset: number;
  onChange: (value: number) => void; onActivity: () => void; onStart: () => void; onEnd: () => void;
}) {
  const horizontal = axis === 'horizontal';
  const max = Math.max(0, total - viewport), length = Math.max(0, viewport - 24);
  const thumb = Math.min(length, Math.max(32, length * viewport / total));
  const position = max > 0 ? Math.max(0, Math.min(1, offset / max)) * (length - thumb) : 0;
  const drag = useRef<{ id: number; point: number; offset: number } | null>(null);
  const end = () => { drag.current = null; onEnd(); };
  if (max <= 0 || length <= thumb) return null;
  return <div className={`sgv-scrollbar sgv-scrollbar--${axis}`} role='scrollbar' aria-label={label}
    aria-controls={controls} aria-orientation={axis} aria-valuemin={0} aria-valuemax={100}
    aria-valuenow={Math.round(Math.max(0, Math.min(1, offset / max)) * 100)} tabIndex={0}
    onFocus={onActivity} onBlur={onEnd}
    onPointerDown={event => {
      if (event.button !== 0) return;
      event.preventDefault();
      const rect = event.currentTarget.getBoundingClientRect(), point = horizontal ? event.clientX : event.clientY;
      let start = offset;
      if (event.target === event.currentTarget) {
        start = Math.max(0, Math.min(max, (point - (horizontal ? rect.left : rect.top) - thumb / 2) * max / (length - thumb)));
        onChange(start);
      }
      drag.current = { id: event.pointerId, point, offset: start };
      event.currentTarget.setPointerCapture(event.pointerId);
      onStart();
    }}
    onPointerMove={event => {
      if (!drag.current || drag.current.id !== event.pointerId) return;
      onChange(Math.max(0, Math.min(max, drag.current.offset + ((horizontal ? event.clientX : event.clientY) - drag.current.point) * max / (length - thumb))));
    }} onPointerUp={end} onPointerCancel={end} onLostPointerCapture={end}
    onKeyDown={event => {
      const backwards = horizontal ? 'ArrowLeft' : 'ArrowUp', forwards = horizontal ? 'ArrowRight' : 'ArrowDown';
      if (![backwards, forwards, 'Home', 'End', 'PageUp', 'PageDown'].includes(event.key)) return;
      event.preventDefault();
      const next = event.key === 'Home' ? 0 : event.key === 'End' ? max : offset +
        (event.key === backwards ? -40 : event.key === forwards ? 40 : event.key === 'PageUp' ? -viewport : viewport);
      onChange(Math.max(0, Math.min(max, next)));
    }}>
    <div className='sgv-scrollbar__thumb' style={horizontal ? { width: thumb, transform: `translateX(${position}px)` }
      : { height: thumb, transform: `translateY(${position}px)` }} />
  </div>;
}
