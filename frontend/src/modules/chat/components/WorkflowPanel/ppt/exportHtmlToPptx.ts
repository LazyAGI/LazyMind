import { embedSlideAssetsForExport } from './slideAssets';
import { toPng } from 'html-to-image';
import PptxGenJS from 'pptxgenjs';
import { jsPDF } from 'jspdf';
import { downloadWorkflowFile } from '@/modules/chat/utils/workflowDownload';
import { measureSlideCanvas } from './slideCanvas';

const SLIDE_W_PX = 1600;
const SLIDE_H_PX = 900;
const SLIDE_W_IN = 13.333;
const SLIDE_H_IN = 7.5;

export interface HtmlSlideInput {
  html: string;
  notes?: string;
  pageNo?: number;
}

function looksLikeHtmlDocument(value: string): boolean {
  const s = value.trim().toLowerCase();
  return s.includes('<html') || (s.includes('<!doctype html') && s.includes('<body'));
}

export function extractHtmlFromArtifact(value: unknown): string | null {
  if (value == null) return null;
  const raw =
    typeof value === 'string'
      ? value
      : typeof value === 'object' && typeof (value as { text?: unknown }).text === 'string'
        ? String((value as { text: string }).text)
        : null;
  if (!raw || !looksLikeHtmlDocument(raw)) return null;
  // Strip model think traces / markdown fences before export or preview.
  let s = raw.replace(/<think\b[^>]*>[\s\S]*?<\/think>/gi, '').trim();
  s = s.replace(/^<think\b[^>]*>[\s\S]*?(?=<!doctype|<html\b|```)/i, '').trim();
  const fence = s.match(/```(?:html)?\s*\n([\s\S]*?)```/i);
  if (fence) s = fence[1].trim();
  const doc = s.match(/(<!doctype\s+html\b[\s\S]*?<\/html>|<html\b[\s\S]*?<\/html>)/i);
  return doc ? doc[1].trim() : (looksLikeHtmlDocument(s) ? s : null);
}

export function isHtmlSlideArtifact(value: unknown): boolean {
  return extractHtmlFromArtifact(value) != null;
}

const GENERIC_FONT_FAMILIES = new Set([
  'serif', 'sans-serif', 'monospace', 'cursive', 'fantasy', 'system-ui', 'ui-serif',
  'ui-sans-serif', 'ui-monospace', 'ui-rounded', 'emoji', 'math', 'fangsong',
  '-apple-system', 'blinkmacsystemfont', 'inherit', 'initial', 'unset', 'revert', 'revert-layer',
]);

export function declaredSlideFontFamilies(slides: readonly string[]): string[] {
  const families = new Map<string, string>();
  const template = document.createElement('template');
  const shorthand = document.createElement('span').style;
  const addFamily = (declaration: string) => {
    const value = declaration.replace(/\s*!important\s*$/i, '').trim();
    const first = /^(?:"([^"]+)"|'([^']+)'|([^,]+))/.exec(value);
    const name = (first?.[1] ?? first?.[2] ?? first?.[3] ?? '').trim();
    const key = name.toLowerCase();
    if (name && !name.includes('(') && !GENERIC_FONT_FAMILIES.has(key) && !families.has(key)) {
      families.set(key, name);
    }
  };
  for (const html of slides) {
    // Parse inertly while keeping styles on the document wrappers.
    template.innerHTML = html.replace(/<(\/?)(?:html|head|body)(?=[\s>])/gi, '<$1div');
    const elements = Array.from(template.content.querySelectorAll('style,[style],[font-family],font[face]'));
    const styles = elements.map(element => element.tagName.toLowerCase() === 'style'
      ? element.textContent ?? ''
      : element.getAttribute('style') ?? '');
    const declarations = styles.flatMap(style => [...style
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/@font-face\s*\{[^{}]*\}/gi, '')
      .matchAll(/(?:^|[;{])\s*(font(?:-family)?|--[\w-]+)\s*:\s*([^;}]+)/gi)]);
    const variables = new Map(declarations.filter(([, property]) => property.startsWith('--'))
      .map(([, property, value]) => [property, value.trim()]));
    for (const [, property, value] of declarations) {
      const variable = /^\s*var\(\s*(--[\w-]+)\s*\)\s*$/.exec(value);
      const resolved = variable ? variables.get(variable[1]) ?? '' : value;
      if (property.toLowerCase() === 'font-family') {
        addFamily(resolved);
      } else if (property.toLowerCase() === 'font') {
        shorthand.cssText = 'font:' + resolved;
        addFamily(shorthand.fontFamily);
      }
    }
    for (const element of elements) {
      addFamily(element.getAttribute('font-family') ?? element.getAttribute('face') ?? '');
    }
  }
  return [...families.values()];
}

/** Kill CSS motion so clicking a thumb does not replay entrance sweeps. */
const PREVIEW_STATIC_STYLE =
  '<style data-lazymind-preview-static>' +
  '*,*::before,*::after{' +
  'animation:none!important;' +
  'animation-delay:0s!important;' +
  'animation-duration:0s!important;' +
  'transition:none!important;' +
  'scroll-behavior:auto!important;' +
  'backdrop-filter:none!important;' +
  '-webkit-backdrop-filter:none!important;' +
  'mix-blend-mode:normal!important;' +
  'background-blend-mode:normal!important;' +
  '}' +
  '*::before,*::after{filter:none!important;}' +
  'html,body,.wrapper{isolation:isolate!important;}' +
  'svg [filter]{filter:none!important;}' +
  'object,embed,iframe,video,body svg foreignObject,' +
  '[data-lazymind-unsupported-visual]{' +
  'opacity:0!important;' +
  'visibility:hidden!important;' +
  'background:transparent!important;' +
  '}' +
  'html,body,body *{cursor:pointer!important;}' +
  '</style>';

/** Appended at end of body so CSS wins over late page <style> blocks. */
const PREVIEW_STATIC_TAIL =
  '<style data-lazymind-preview-static-tail>' +
  '*,*::before,*::after{' +
  'animation:none!important;' +
  'animation-duration:0s!important;' +
  'transition:none!important;' +
  'backdrop-filter:none!important;' +
  '-webkit-backdrop-filter:none!important;' +
  'mix-blend-mode:normal!important;' +
  'background-blend-mode:normal!important;' +
  '}' +
  '*::before,*::after{filter:none!important;}' +
  'html,body,.wrapper{isolation:isolate!important;}' +
  'svg [filter]{filter:none!important;}' +
  'object,embed,iframe,video,body svg foreignObject,' +
  '[data-lazymind-unsupported-visual]{' +
  'opacity:0!important;' +
  'visibility:hidden!important;' +
  'background:transparent!important;' +
  '}' +
  'html,body,body *{cursor:pointer!important;}' +
  '</style>';

export function htmlForStaticPreview(html: string): string {
  if (!html) return html;
  let s = html;
  if (!s.includes('data-lazymind-preview-static')) {
    if (/<\/head>/i.test(s)) {
      s = s.replace(/<\/head>/i, `${PREVIEW_STATIC_STYLE}</head>`);
    } else if (/<html\b[^>]*>/i.test(s)) {
      s = s.replace(/<html\b[^>]*>/i, (m) => `${m}<head>${PREVIEW_STATIC_STYLE}</head>`);
    } else {
      s = `${PREVIEW_STATIC_STYLE}${s}`;
    }
  }
  if (!s.includes('data-lazymind-preview-static-tail')) {
    if (/<\/body>/i.test(s)) {
      s = s.replace(/<\/body>/i, `${PREVIEW_STATIC_TAIL}</body>`);
    } else if (/<\/html>/i.test(s)) {
      s = s.replace(/<\/html>/i, `${PREVIEW_STATIC_TAIL}</html>`);
    } else {
      s = `${s}${PREVIEW_STATIC_TAIL}`;
    }
  }
  return s;
}

/**
 * html-to-image hangs / fails on Google Fonts @import, cross-origin CSS,
 * broken relative images (../images/…), and echarts script 404s.
 */
const RASTER_SAFE_STYLE =
  '<style data-lazymind-raster-safe>' +
  '*,*::before,*::after{' +
  'animation:none!important;' +
  'transition:none!important;' +
  '}' +
  '</style>';

/** 1×1 transparent GIF — used when relative/remote images 404 during capture. */
const TRANSPARENT_PIXEL =
  'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7';

const UNSUPPORTED_VISUAL_ATTRIBUTE = 'data-lazymind-unsupported-visual';

function suppressVisualElement(element: Element, reason: string): void {
  element.setAttribute(UNSUPPORTED_VISUAL_ATTRIBUTE, reason);
  const styledElement = element as Element & { style?: CSSStyleDeclaration };
  if (styledElement.style?.setProperty) {
    // Keep the box in layout so a failed decorative renderer cannot reflow the
    // slide. Duck typing is intentional: iframe nodes belong to another realm,
    // so parent-window instanceof HTMLElement checks would reject them. Inline
    // styles also survive html-to-image's deep SVG clone path.
    styledElement.style.setProperty('opacity', '0', 'important');
    styledElement.style.setProperty('visibility', 'hidden', 'important');
    styledElement.style.setProperty('background', 'transparent', 'important');
  }
}

/**
 * Disable visual primitives that Chromium/html-to-image cannot snapshot
 * reliably. A missing decoration is preferable to an opaque black rectangle.
 * The source HTML is not changed; fallbacks only affect this preview document.
 */
export function applyHtmlPreviewCompatibilityFallbacks(doc: Document): number {
  let fallbackCount = 0;
  const suppress = (element: Element, reason: string) => {
    if (element.hasAttribute(UNSUPPORTED_VISUAL_ATTRIBUTE)) return;
    suppressVisualElement(element, reason);
    fallbackCount += 1;
  };

  doc.querySelectorAll('object, embed, iframe, video').forEach((element) => {
    suppress(element, element.tagName.toLowerCase());
  });
  doc.querySelectorAll('svg foreignObject').forEach((element) => {
    suppress(element, 'svg-foreign-object');
  });

  doc.querySelectorAll<HTMLCanvasElement>('canvas').forEach((canvas) => {
    try {
      // A canvas with an existing WebGL/WebGPU context returns null for 2d.
      // Those buffers commonly serialize as opaque black when cloned.
      if (!canvas.getContext('2d')) {
        suppress(canvas, 'non-2d-canvas');
        return;
      }
      // Tainted and over-sized canvases throw or return the empty data URL.
      if (canvas.toDataURL() === 'data:,') suppress(canvas, 'unserializable-canvas');
    } catch {
      suppress(canvas, 'unserializable-canvas');
    }
  });

  const win = doc.defaultView;
  if (win) {
    doc.querySelectorAll<HTMLElement | SVGElement>('html, body, body *').forEach((element) => {
      const computed = win.getComputedStyle(element);
      if (/\bblur\(/i.test(computed.filter || '')) {
        element.style.setProperty('filter', 'none', 'important');
        fallbackCount += 1;
      }
    });
  }
  return fallbackCount;
}

/** html-to-image deep-clones SVG without styling its children. Resolve their
 * inherited/class/custom-property styles before the capture document is cloned. */
export function inlineSvgStylesForRasterCapture(doc: Document): void {
  const win = doc.defaultView;
  if (!win) return;
  const properties = [
    'color', 'fill', 'fill-opacity', 'fill-rule', 'stroke', 'stroke-width',
    'stroke-opacity', 'stroke-linecap', 'stroke-linejoin', 'stroke-dasharray',
    'stroke-dashoffset', 'opacity', 'font-family', 'font-size', 'font-weight',
    'font-style', 'letter-spacing', 'text-anchor', 'dominant-baseline',
    'stop-color', 'stop-opacity', 'paint-order', 'visibility',
  ];
  // Snapshot every computed value first so inlining a parent cannot change a
  // child's inherited opacity, units or custom properties during this walk.
  const snapshots = Array.from(doc.querySelectorAll<SVGElement>('svg, svg *'), node => {
    const computed = win.getComputedStyle(node);
    return { node, values: properties.map(property => [property, computed.getPropertyValue(property)]) };
  });
  for (const { node, values } of snapshots) {
    for (const [property, value] of values) {
      if (value) node.style.setProperty(property, value);
    }
  }
}

/** Prepare slide HTML for html-to-image (static fonts/images; keep chart scripts). */
export function htmlForRasterCapture(html: string): string {
  let s = htmlForStaticPreview(html);
  // Drop @import (esp. fonts.googleapis) — common hang cause for toPng.
  s = s.replace(/@import\s+(?:url\([^)]*\)|["'][^"']+["'])\s*;?/gi, '');
  // Drop external stylesheet links.
  s = s.replace(/<link\b[^>]*rel=["']stylesheet["'][^>]*>/gi, '');
  // Drop external script src (echarts path 404). Keep inlined data-lazymind-echarts
  // and page chart init <script> blocks so bars render before capture.
  s = s.replace(
    /<script\b(?![^>]*data-lazymind-echarts)[^>]*\bsrc=["'][^"']+["'][^>]*>\s*<\/script>/gi,
    '',
  );
  // Broken relative / remote images abort html-to-image — swap to transparent pixel.
  s = s.replace(
    /(<img\b[^>]*\bsrc=["'])(?!data:)([^"']+)(["'])/gi,
    `$1${TRANSPARENT_PIXEL}$3`,
  );
  s = s.replace(
    /url\(\s*(['"]?)(?!data:)(\.\.\/|https?:\/\/|\/)[^)'"]+\1\s*\)/gi,
    `url(${TRANSPARENT_PIXEL})`,
  );
  if (!s.includes('data-lazymind-raster-safe')) {
    if (/<\/head>/i.test(s)) {
      s = s.replace(/<\/head>/i, `${RASTER_SAFE_STYLE}</head>`);
    } else if (/<html\b[^>]*>/i.test(s)) {
      s = s.replace(/<html\b[^>]*>/i, (m) => `${m}<head>${RASTER_SAFE_STYLE}</head>`);
    } else {
      s = `${RASTER_SAFE_STYLE}${s}`;
    }
  }
  return s;
}

/** Normalize speaker notes into a single prose paragraph (no bullet lists). */
export function notesToParagraph(notes: string): string {
  const raw = (notes || '').trim();
  if (!raw) return '';
  const lines = raw
    .split(/\r?\n/)
    .map((line) => line.replace(/^\s*([-*•]|\d+[.)])\s+/, '').trim())
    .filter(Boolean);
  if (lines.length <= 1) return lines[0] || raw;
  return lines.join(' ');
}

function withTimeout<T>(promise: Promise<T>, ms: number, label: string): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = window.setTimeout(() => reject(new Error(`${label} timed out after ${ms}ms`)), ms);
    promise.then(
      (v) => {
        window.clearTimeout(timer);
        resolve(v);
      },
      (err) => {
        window.clearTimeout(timer);
        reject(err);
      },
    );
  });
}

function loadHtmlIframe(
  html: string,
  options?: { allowScripts?: boolean },
): Promise<{ iframe: HTMLIFrameElement; doc: Document; wrapper: HTMLElement }> {
  return new Promise((resolve, reject) => {
    const iframe = document.createElement('iframe');
    // Raster capture: same-origin only (no scripts). Preview paths may enable scripts.
    iframe.setAttribute(
      'sandbox',
      options?.allowScripts ? 'allow-same-origin allow-scripts' : 'allow-same-origin',
    );
    iframe.style.cssText = 'position:fixed;left:-10000px;top:0;width:1600px;height:900px;border:0;opacity:0;pointer-events:none;';
    document.body.appendChild(iframe);

    const cleanupReject = (err: unknown) => {
      window.clearTimeout(loadTimer);
      iframe.onload = null;
      iframe.onerror = null;
      iframe.remove();
      const msg = err instanceof Error
        ? err.message
        : (typeof err === 'string' ? err : 'iframe load failed');
      reject(new Error(msg && !/^\[object\s+\w+\]$/i.test(msg) ? msg : 'iframe load failed'));
    };

    const loadTimer = window.setTimeout(() => cleanupReject(new Error('slide iframe load timed out')), 10000);
    iframe.onload = () => {
      try {
        const doc = iframe.contentDocument;
        if (!doc) {
          cleanupReject(new Error('iframe document unavailable'));
          return;
        }
        const wrapper = (doc.querySelector('.wrapper') || doc.body) as HTMLElement;
        // Match the author's canvas instead of stretching a 1280×720 layout
        // to 1600×900, which changes grid/flex layout and chart sizes.
        const canvas = measureSlideCanvas(doc);
        iframe.style.width = `${canvas.width}px`;
        iframe.style.height = `${canvas.height}px`;
        doc.body.style.margin = '0';
        doc.body.style.width = `${canvas.width}px`;
        doc.body.style.height = `${canvas.height}px`;
        doc.body.style.overflow = 'hidden';
        window.clearTimeout(loadTimer);
        iframe.onload = null;
        iframe.onerror = null;
        resolve({ iframe, doc, wrapper });
      } catch (err) {
        cleanupReject(err);
      }
    };
    iframe.onerror = () => cleanupReject(new Error('iframe failed to load slide HTML'));

    const doc = iframe.contentDocument;
    if (!doc) {
      cleanupReject(new Error('iframe document unavailable'));
      return;
    }
    doc.open();
    doc.write(html);
    doc.close();
  });
}

async function sleep(ms: number): Promise<void> {
  await new Promise((r) => setTimeout(r, ms));
}

export async function waitForAnimationFrames(win: Pick<Window, 'requestAnimationFrame' | 'cancelAnimationFrame'> | null, frames = 2): Promise<void> {
  if (!win) {
    await sleep(32);
    return;
  }
  for (let i = 0; i < frames; i += 1) {
    await new Promise<void>((resolve) => {
      // Browsers suspend rAF in our offscreen/sandboxed capture iframe. Layout
      // can still be cloned; never let that suspend the shared capture queue.
      let frame = 0;
      let settled = false;
      const finish = () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        win.cancelAnimationFrame(frame);
        resolve();
      };
      const timer = setTimeout(finish, 64);
      frame = win.requestAnimationFrame(finish);
    });
  }
}

function countChartContainers(doc: Document): number {
  return doc.querySelectorAll('[id^="chart_"]').length;
}

/** True when each chart_* has a painted SVG/canvas of non-trivial size. */
function chartsHavePainted(doc: Document): boolean {
  const charts = doc.querySelectorAll('[id^="chart_"]');
  if (!charts.length) return true;
  for (const el of Array.from(charts)) {
    const svg = el.querySelector('svg');
    const canvas = el.querySelector('canvas');
    if (!svg && !canvas) return false;
    const box = (svg || canvas)!.getBoundingClientRect();
    if (box.width < 8 || box.height < 8) return false;
    // Empty SVG shells often have no series paths yet.
    if (svg && svg.querySelectorAll('path, rect, circle, text').length < 1) return false;
  }
  return true;
}

function resizeAllCharts(win: Window & { echarts?: { getInstanceByDom: (el: Element) => { resize: () => void } | undefined } }): void {
  const echarts = win.echarts;
  if (!echarts?.getInstanceByDom) return;
  const doc = win.document;
  doc.querySelectorAll('[id^="chart_"]').forEach((el) => {
    try {
      echarts.getInstanceByDom(el)?.resize();
    } catch {
      // ignore
    }
  });
}

/**
 * Wait until the slide is fully ready for raster capture:
 * fonts (bounded) → echarts loaded → __pptxChartsReady / painted SVG → settle frames.
 */
async function waitForSlideReady(
  doc: Document,
  options?: { timeoutMs?: number; settleMs?: number },
): Promise<void> {
  const win = doc.defaultView as (Window & {
    echarts?: unknown;
    __pptxChartsReady?: number;
  }) | null;
  const timeoutMs = options?.timeoutMs ?? 8000;
  const settleMs = options?.settleMs ?? 200;
  const deadline = Date.now() + timeoutMs;
  const expectedCharts = countChartContainers(doc);

  // Fonts: never hang on remote @import.
  await Promise.race([
    (async () => {
      const fonts = (doc as Document & { fonts?: FontFaceSet }).fonts;
      if (fonts?.ready) {
        try {
          await fonts.ready;
        } catch {
          // ignore
        }
      }
    })(),
    sleep(400),
  ]);

  if (expectedCharts > 0 && win) {
    // 1) Wait until echarts global exists (script src rewrite).
    while (Date.now() < deadline) {
      if (win.echarts) break;
      await sleep(50);
    }
    // 2) Wait for page contract counter and/or painted chart DOM.
    while (Date.now() < deadline) {
      const readyCount = Number(win.__pptxChartsReady || 0);
      if (readyCount >= expectedCharts && chartsHavePainted(doc)) break;
      if (chartsHavePainted(doc) && readyCount > 0) break;
      // If setOption ran but SVG still empty, nudge resize.
      if (readyCount >= expectedCharts) {
        resizeAllCharts(win as Parameters<typeof resizeAllCharts>[0]);
      }
      await sleep(80);
    }
    // Final resize + paint after ready.
    resizeAllCharts(win as Parameters<typeof resizeAllCharts>[0]);
  }

  await waitForAnimationFrames(win, 2);
  await sleep(settleMs);
  // One more frame after settle so html-to-image clones the final SVG.
  await waitForAnimationFrames(win, 1);

  // Soft warning path: if charts still empty, wait a bit more once.
  if (expectedCharts > 0 && !chartsHavePainted(doc) && Date.now() < deadline) {
    resizeAllCharts(win as Parameters<typeof resizeAllCharts>[0]);
    await sleep(400);
    await waitForAnimationFrames(win, 2);
  }
}

function captureOptions(pixelRatio: number, wrapper: HTMLElement) {
  const background = wrapper.ownerDocument.defaultView?.getComputedStyle(wrapper).backgroundColor;
  return {
    width: wrapper.offsetWidth || SLIDE_W_PX,
    height: wrapper.offsetHeight || SLIDE_H_PX,
    cacheBust: true,
    skipFonts: true,
    // Transparent or suppressed unsupported regions should reveal a neutral
    // canvas, not the old dark-navy fallback that looked like a render failure
    // on light slides.
    backgroundColor: background && background !== 'rgba(0, 0, 0, 0)' && background !== 'transparent' ? background : '#ffffff',
    pixelRatio,
    imagePlaceholder: TRANSPARENT_PIXEL,
    // Broken imgs used to reject the whole capture as a DOM Event → "[object Event]".
    onImageErrorHandler: (() => undefined) as OnErrorEventHandler,
    // html-to-image calls canvas.toDataURL before cloning styles. Exclude a
    // canvas/embed that compatibility checks already found unsafe, otherwise a
    // tainted canvas can still fail or paint black despite visibility:hidden.
    filter: ((node: HTMLElement) => (
      typeof node?.getAttribute !== 'function'
      || !node.getAttribute(UNSUPPORTED_VISUAL_ATTRIBUTE)
    )),
    style: {
      transform: 'none',
      margin: '0',
    },
  };
}

async function toPngSafe(
  wrapper: HTMLElement,
  options: { pixelRatio: number },
): Promise<string> {
  const run = (pixelRatio: number) =>
    withTimeout(toPng(wrapper, captureOptions(pixelRatio, wrapper)), 20000, 'slide capture');

  try {
    return await run(options.pixelRatio);
  } catch (firstErr) {
    try {
      return await run(1);
    } catch {
      const msg = firstErr instanceof Error
        ? firstErr.message
        : (typeof firstErr === 'string' ? firstErr : 'slide capture failed');
      throw new Error(
        msg && !/^\[object\s+\w+\]$/i.test(msg)
          ? msg
          : 'slide capture failed (image/font embed)',
      );
    }
  }
}

/**
 * Capture a slide HTML document as a PNG data URL (thumbs + raster PPTX export).
 */
export async function captureHtmlSlidePng(
  html: string,
  options?: { pixelRatio?: number; waitMs?: number; timeoutMs?: number; staticOnly?: boolean },
): Promise<string> {
  const pixelRatio = options?.pixelRatio ?? 2;
  // Inline images for rasterization; ordinary slide previews keep URLs.
  // Rewrite echarts src before raster prep so chart_* containers can paint.
  const { htmlWithInlinedEcharts } = await import('./echartsInline');
  const withCharts = await htmlWithInlinedEcharts(await embedSlideAssetsForExport(html,
    options?.staticOnly ? { signal: AbortSignal.timeout(12000) } : undefined));
  const prepared = htmlForRasterCapture(withCharts);
  const needsJs = /data-lazymind-echarts=|data-lazymind-theme=|echarts\.init|id=["']chart_/i.test(prepared);
  if (needsJs && options?.staticOnly) throw new Error('Slide requires an interactive renderer');
  const { iframe, doc, wrapper } = await loadHtmlIframe(prepared, { allowScripts: needsJs });
  try {
    await waitForSlideReady(doc, {
      timeoutMs: options?.timeoutMs ?? (needsJs ? 8000 : 2000),
      settleMs: options?.waitMs ?? (needsJs ? 280 : 120),
    });
    applyHtmlPreviewCompatibilityFallbacks(doc);
    inlineSvgStylesForRasterCapture(doc);
    await waitForAnimationFrames(doc.defaultView, 1);
    return await toPngSafe(wrapper, { pixelRatio });
  } finally {
    iframe.remove();
  }
}

async function buildRasterSlideFromPng(
  pptx: PptxGenJS,
  pngDataUrl: string,
  notes?: string,
): Promise<void> {
  const slide = pptx.addSlide();
  slide.addImage({
    data: pngDataUrl,
    x: 0,
    y: 0,
    w: SLIDE_W_IN,
    h: SLIDE_H_IN,
  });
  const noteText = notesToParagraph(notes || '');
  if (noteText) {
    slide.addNotes(noteText);
  }
}

async function buildRasterSlideFromHtml(
  pptx: PptxGenJS,
  slideInput: HtmlSlideInput,
): Promise<void> {
  const png = await captureHtmlSlidePng(slideInput.html, { pixelRatio: 2, timeoutMs: 8000, waitMs: 280 });
  await buildRasterSlideFromPng(pptx, png, slideInput.notes);
}

/**
 * Browser raster export — each slide is a full-page screenshot image.
 * Build final raster PPTX bytes when editable export is unavailable. The caller
 * owns final-file review, fallback handling and download; this function never
 * downloads unreviewed bytes.
 *
 * Pass sessionId to reuse filmstrip captures from slideRasterCache (skips
 * re-screenshot when thumbs already ran). Missing cache entries are captured
 * on demand and stored for later.
 */
export async function exportHtmlSlidesAsRasterPptx(
  slides: HtmlSlideInput[],
  options?: { sessionId?: string },
): Promise<Blob> {
  if (!slides.length) {
    throw new Error('No HTML slides to export');
  }
  const pptx = new PptxGenJS();
  pptx.defineLayout({ name: 'LAYOUT_16x9', width: SLIDE_W_IN, height: SLIDE_H_IN });
  pptx.layout = 'LAYOUT_16x9';

  const sessionId = options?.sessionId || '';
  // Lazy import avoids circular init with slideRasterCache → captureHtmlSlidePng.
  const cache = sessionId
    ? await import('./slideRasterCache')
    : null;

  for (const slide of slides) {
    let png: string | null = null;
    if (cache) {
      const key = cache.rasterCacheKey(sessionId, cache.fingerprintText(slide.html));
      png = await cache.ensureRasterPng(key, slide.html);
    }
    if (png) {
      await buildRasterSlideFromPng(pptx, png, slide.notes);
    } else {
      await buildRasterSlideFromHtml(pptx, slide);
    }
  }

  // The caller sends these exact final bytes through the delivery check. Do
  // not download here: an HTML screenshot is not a final-PPTX acceptance.
  const blob = await pptx.write({ outputType: 'blob' });
  if (!(blob instanceof Blob)) throw new Error('PPTX export did not produce a file');
  return blob;
}

/** @deprecated Use exportHtmlSlidesAsRasterPptx — name was misleading. */
export const exportHtmlSlidesToEditablePptx = exportHtmlSlidesAsRasterPptx;

export async function exportHtmlSlidesAsRasterPdf(
  slides: HtmlSlideInput[],
  fileName = 'deck.pdf',
  options?: { sessionId?: string },
): Promise<void> {
  if (!slides.length) {
    throw new Error('No HTML slides to export');
  }
  let pdf: jsPDF | null = null;
  const sessionId = options?.sessionId || '';
  const cache = sessionId
    ? await import('./slideRasterCache')
    : null;

  for (const slide of slides) {
    let png: string | null = null;
    if (cache) {
      const key = cache.rasterCacheKey(sessionId, cache.fingerprintText(slide.html));
      png = await cache.ensureRasterPng(key, slide.html);
    }
    if (!png) {
      png = await captureHtmlSlidePng(slide.html, { pixelRatio: 2, timeoutMs: 8000, waitMs: 280 });
    }
    if (!pdf) {
      pdf = new jsPDF({
        orientation: 'landscape',
        unit: 'pt',
        format: [SLIDE_W_IN * 72, SLIDE_H_IN * 72],
        compress: true,
      });
    } else {
      pdf.addPage([SLIDE_W_IN * 72, SLIDE_H_IN * 72], 'landscape');
    }
    pdf.addImage(png, 'PNG', 0, 0, SLIDE_W_IN * 72, SLIDE_H_IN * 72);
  }
  if (!pdf) {
    throw new Error('No slides available to export as PDF');
  }
  await downloadWorkflowFile({ blob: pdf.output('blob'), filename: fileName.endsWith('.pdf') ? fileName : `${fileName}.pdf` });
}
