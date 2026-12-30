import { WriterHistoryComparison } from './WriterHistoryComparison';
import { HistorySnapshotPreview, createHistoryQueue, type HistoryPreviewKind } from './HistorySnapshotPreview';
import ExternalLink from '@/components/ExternalLink';
import { ArtifactSourceButton } from './ArtifactSourceButton';
import { downloadWorkflowFile, getWorkflowDownloadHost } from '@/modules/chat/utils/workflowDownload';
import { WriterProviderChoice } from "./DocumentProviderChoice";
export { WriterProviderChoice } from "./DocumentProviderChoice";
import { paperChartMediaUrls } from './paperCharts';
import { DocumentArtifactEditor } from "./DocumentArtifactEditor";
import { useState, useCallback, useLayoutEffect, useRef, useEffect, useMemo, createContext, useContext } from "react";
import ReactDOM from "react-dom";
import type { SlotRevision, SlotVersionEntry, SlotWidgetConfig, WorkflowSession } from "@/modules/chat/store/workflowPanel";
import { PaperExpansionArtifactView, canDisplayPaperExpansion, isPaperExpansionSlot, parsePaperExpansionArtifact } from './PaperExpansionArtifactView';
import { useWorkflowStore, draftStore } from "@/modules/chat/store/workflowPanel";
import {
  basenameFromPath,
  resolveCoreAssetUrl,
  resolveMarkdownImageUrlAsync,
  resolveMarkdownImageUrlFromMap,
  isExpiredSignedUrl,
  type MarkdownImageResolver,
} from "@/modules/knowledge/utils/imageUrl";
import { buildDiffLinesWithInline } from "@/modules/memory/shared";
import { DiffLineContent } from "@/modules/memory/components/DiffLineContent";
import { uploadFileInChunks } from "@/modules/chat/utils/chunkUpload";
import {
  WorkflowSessionApi,
  type RenderWriterDocumentResult,
  type RenderedWriterDocument,
  type RewriteSelectionPreview,
  type WriterDocumentSlot,
  type WriterNumberingUpdate,
  type WriterWriteBackProvider,
} from "@/modules/chat/utils/request";
import { FilePreviewDrawer } from "./FilePreviewDrawer";
import {
  WriterArtifactContent,
  unwrapArtifactPayload,
} from './writerArtifactViews';
import { WriterIRControl, type WriterIRSaveMode, type WriterIRSaveResult } from './WriterIRControl';
import {
  WriterDownloadFormatButton,
  WriterDownloadFormatDialog,
  writerDownloadCacheKey,
  writerDownloadFilename,
  writerMarkdownTitle,
} from './WriterDownloadFormat';
import { useDocumentCopy } from './useDocumentCopy';
import { MarkdownArtifactEditor, type MarkdownSaveMode } from './MarkdownArtifactEditor';
import {
  ArtifactRewriteDialog,
  type ArtifactRewriteSelection,
} from './ArtifactRewriteDialog';
import { ArtifactRewriteSelectionAction } from './ArtifactRewriteSelectionAction';
import { selectedMarkdownParagraph, type MarkdownSelection } from './artifactRewriteSelection';
import { restoreWriterMarkdownInternalReferenceLabels } from './writerMarkdownAnchors';
import {
  isWriterDocument,
  normalizeWriterDocumentForSync,
  restoreLegacyWriterImageReference,
  restoreWriterInternalReferenceDisplayText,
  updateWriterBlockContent,
  type WriterBlock,
  type WriterDocument,
} from './writerIR';
import { WorkflowPanelTabActiveContext, SlotEditingContext } from './slotEditingContext';
import MarkdownViewer from '@/modules/chat/components/MarkdownViewer';
import HtmlBlock from '@/modules/chat/components/MarkdownViewer/HtmlBlock';
import i18n from '@/i18n';
import { useTranslation } from 'react-i18next';
import { localizeErrorCode } from '@/components/request';
import { PptPageEditContext, uploadMarkdownArtifact } from './ppt/PptPageEditor';
import { SlotHtmlSlide, type SlideNavigation } from './ppt/SlotHtmlSlide';
import { SlotJsonSlide } from './ppt/SlotJsonSlide';
import { isSlideSpecArtifact } from './ppt/slideSchema';
import type { TaskArtifactStream } from '@/modules/chat/store/taskCenter';
import { Alert, ConfigProvider, Image as AntImage, Modal, Skeleton } from 'antd';
import { CheckCircleFilled, LoadingOutlined, UploadOutlined } from '@ant-design/icons';
import { defaultSvgIcons } from '@mdxeditor/editor';
import { ImageActionToolbar } from './ImageActionToolbar';
import { isVideoArtifactValue } from './artifactMedia';

export { SlotEditingContext } from './slotEditingContext';
export type { SlotEditingContextValue } from './slotEditingContext';

function tr(key: string, options?: Record<string, unknown>): string {
  return i18n.t(key, options);
}

export const SlotDownloadContext = createContext(true);

/**
 * Normalize the content_type returned by the Python backend.
 * Python stores short forms: 'text', 'json', 'image', 'file', 'file_list'.
 */
function normalizeContentType(ct: string): 'image' | 'file' | 'text' {
  if (ct === 'image' || ct.startsWith('image/')) return 'image';
  if (ct === 'file' || ct === 'file_list' || ct.startsWith('application/')) return 'file';
  return 'text';
}

/** True when the URL can be used directly as an <img src> in the browser. */
function isBrowserReadyImageUrl(url: string): boolean {
  const trimmed = (url || '').trim();
  if (!trimmed) return false;
  if (trimmed.startsWith('data:image/')) return true;
  if (/^https?:\/\//i.test(trimmed)) return true;
  return trimmed.includes('/api/core/static-files/') || trimmed.includes('/static-files/');
}

function preloadImageUrl(src: string): Promise<boolean> {
  return new Promise((resolve) => {
    const img = new Image();
    const finish = (ok: boolean) => {
      window.clearTimeout(timer);
      img.onload = null;
      img.onerror = null;
      resolve(ok);
    };
    const timer = window.setTimeout(() => finish(false), 15000);
    img.onload = () => finish(true);
    img.onerror = () => finish(false);
    img.src = src;
  });
}

const SLOT_IMAGE_PRELOAD_RETRIES = 4;
const SLOT_IMAGE_PRELOAD_RETRY_MS = 800;
const MEDIA_LIBRARY_LOAD_RETRIES = 4;
const MEDIA_LIBRARY_LOAD_RETRY_MS = 800;

/**
 * Resolve a slot image URL and preload it before display.
 * Avoids flashing a broken <img> when the API returns a signed URL before the file exists.
 */
export function useSlotImageUrl(raw: Record<string, unknown> | undefined, revision: string | number = 0) {
  const pathForSign = String(raw?.path ?? raw?.url ?? '').trim();
  const apiUrlRaw = raw?.url ? String(raw.url).trim() : '';
  // Only managed Core signatures are transport metadata. Query parameters on
  // arbitrary image URLs may identify different content and must be retained.
  let sourcePath = pathForSign;
  if (!raw?.path && apiUrlRaw) {
    try {
      const parsed = new URL(apiUrlRaw, window.location.href);
      if (parsed.origin === window.location.origin && /^\/(api\/core\/)?static-files\//.test(parsed.pathname)) {
        parsed.searchParams.delete('expires');
        parsed.searchParams.delete('sig');
        sourcePath = parsed.href;
      }
    } catch { /* The normal resolver reports an unusable URL. */ }
  }
  const sourceKey = JSON.stringify([sourcePath, revision]);
  const loaded = useRef<{ sourceKey: string; reload: number; url: string }>();
  const [displayUrl, setDisplayUrl] = useState('');
  const [pending, setPending] = useState(Boolean(pathForSign));
  const [reload, setReload] = useState(0);
  const retry = useCallback(() => setReload((value) => value + 1), []);

  useEffect(() => {
    const recover = () => {
      if (document.visibilityState !== 'hidden' && pathForSign && !displayUrl) retry();
    };
    window.addEventListener('online', recover);
    window.addEventListener('focus', recover);
    document.addEventListener('visibilitychange', recover);
    return () => {
      window.removeEventListener('online', recover);
      window.removeEventListener('focus', recover);
      document.removeEventListener('visibilitychange', recover);
    };
  }, [displayUrl, pathForSign, retry]);


  useEffect(() => {
    if (loaded.current?.sourceKey === sourceKey && loaded.current.reload === reload
      && !isExpiredSignedUrl(loaded.current.url)) return;
    loaded.current = undefined;
    if (!pathForSign) {
      setDisplayUrl('');
      setPending(false);
      return;
    }

    let cancelled = false;

    async function resolveCandidate(): Promise<string> {
      const apiUrl = apiUrlRaw ? resolveCoreAssetUrl(apiUrlRaw) : '';
      if (apiUrl && isBrowserReadyImageUrl(apiUrl) && !isExpiredSignedUrl(apiUrl)) {
        return apiUrl;
      }
      const signed = await resolveMarkdownImageUrlAsync(pathForSign);
      return isBrowserReadyImageUrl(signed) ? signed : '';
    }

    async function load() {
      setPending(true);
      setDisplayUrl('');
      let candidate = await resolveCandidate();
      if (!candidate || cancelled) {
        if (!cancelled) setPending(false);
        return;
      }

      for (let attempt = 0; attempt < SLOT_IMAGE_PRELOAD_RETRIES && !cancelled; attempt++) {
        if (await preloadImageUrl(candidate)) {
          if (!cancelled) {
            loaded.current = { sourceKey, reload, url: candidate };
            setDisplayUrl(candidate);
            setPending(false);
          }
          return;
        }
        if (attempt + 1 >= SLOT_IMAGE_PRELOAD_RETRIES) break;
        await new Promise((r) => setTimeout(r, SLOT_IMAGE_PRELOAD_RETRY_MS));
        candidate = await resolveMarkdownImageUrlAsync(pathForSign);
        if (!isBrowserReadyImageUrl(candidate)) break;
      }

      if (!cancelled) {
        setDisplayUrl('');
        setPending(false);
      }
    }

    const deadline = window.setTimeout(() => {
      if (!cancelled) {
        cancelled = true;
        setPending(false);
      }
    }, 20000);
    void load().catch(() => {
      if (!cancelled) setPending(false);
    }).finally(() => window.clearTimeout(deadline));
    return () => {
      cancelled = true;
      window.clearTimeout(deadline);
    };
  }, [pathForSign, apiUrlRaw, reload, sourceKey]);

  return { displayUrl, pending, retry, hasSource: Boolean(pathForSign) };
}

function useArtifactFileUrl(
  raw: Record<string, unknown> | undefined,
  refreshToken: string | number = 0,
) {
  const pathForSign = String(raw?.path ?? raw?.url ?? '').trim();
  const apiUrlRaw = raw?.url ? String(raw.url).trim() : '';
  const stablePath = raw?.path
    ? String(raw.path).trim()
    : apiUrlRaw.split(/[?#]/, 1)[0];
  const sourceKey = `${stablePath}\n${refreshToken}`;
  const [url, setUrl] = useState('');
  const [resolving, setResolving] = useState(Boolean(pathForSign));
  const [resolvedSourceKey, setResolvedSourceKey] = useState(
    pathForSign ? '' : sourceKey,
  );

  useEffect(() => {
    if (!pathForSign) {
      setUrl('');
      setResolving(false);
      setResolvedSourceKey(sourceKey);
      return;
    }

    let cancelled = false;
    setResolving(true);

    async function resolveCandidate(): Promise<string> {
      const apiUrl = apiUrlRaw ? resolveCoreAssetUrl(apiUrlRaw) : '';
      if (apiUrl && !isExpiredSignedUrl(apiUrl)) {
        return apiUrl;
      }
      return resolveMarkdownImageUrlAsync(pathForSign);
    }

    resolveCandidate()
      .then((resolved) => {
        if (!cancelled) {
          setUrl(resolved);
          setResolvedSourceKey(sourceKey);
          setResolving(false);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setUrl('');
          setResolvedSourceKey(sourceKey);
          setResolving(false);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [apiUrlRaw, pathForSign, refreshToken, sourceKey]);

  const sourceResolved = resolvedSourceKey === sourceKey;
  return {
    url: sourceResolved ? url : '',
    resolving: resolving || !sourceResolved,
    hasSource: Boolean(pathForSign),
    sourceKey,
  };
}

function useWriterMediaLibrary(sessionId?: string): unknown {
  const sessionByConversation = useWorkflowStore((state) => state.sessionByConversation);
  const mediaAssetSlot = useMemo(() => {
    const slots = Object.values(sessionByConversation)
      .find((session) => session?.session_id === sessionId)
      ?.slots;
    return slots?.find(
      (candidate) => candidate.slot_id === 'resolved_media_assets' && candidate.selected,
    ) ?? slots?.find(
      (candidate) => candidate.slot_id === 'media_assets' && candidate.selected,
    );
  }, [sessionByConversation, sessionId]);
  const [fetchedMediaAssetSlot, setFetchedMediaAssetSlot] = useState<SlotRevision>();
  const selectedMediaAssetSlot = mediaAssetSlot ?? fetchedMediaAssetSlot;

  useEffect(() => {
    if (mediaAssetSlot || !sessionId) {
      setFetchedMediaAssetSlot(undefined);
      return;
    }
    let cancelled = false;
    WorkflowSessionApi().getSlots(sessionId)
      .then((response) => {
        const slots = response?.data?.data?.slots ?? [];
        const slot = slots.find(
          (candidate: SlotRevision) => candidate.slot_id === 'resolved_media_assets' && candidate.selected,
        ) ?? slots.find(
          (candidate: SlotRevision) => candidate.slot_id === 'media_assets' && candidate.selected,
        );
        if (!cancelled) setFetchedMediaAssetSlot(slot);
      })
      .catch(() => {
        if (!cancelled) setFetchedMediaAssetSlot(undefined);
      });
    return () => { cancelled = true; };
  }, [mediaAssetSlot, sessionId]);
  const {
    url: mediaLibraryUrl,
    resolving: mediaLibraryResolving,
    hasSource: hasMediaLibrary,
  } = useArtifactFileUrl(
    selectedMediaAssetSlot?.artifact_value,
    selectedMediaAssetSlot?.revision ?? 0,
  );
  const [mediaLibrary, setMediaLibrary] = useState<unknown>(null);

  useEffect(() => {
    if (!hasMediaLibrary || mediaLibraryResolving || !mediaLibraryUrl) {
      setMediaLibrary(null);
      return;
    }
    const controller = new AbortController();

    async function loadMediaLibrary() {
      for (let attempt = 0; attempt < MEDIA_LIBRARY_LOAD_RETRIES; attempt += 1) {
        try {
          const response = await fetch(mediaLibraryUrl, { signal: controller.signal });
          if (!response.ok) throw new Error('media library load failed');
          const json = await response.json();
          if (!controller.signal.aborted) {
            setMediaLibrary(unwrapArtifactPayload(json));
          }
          return;
        } catch (fetchError: unknown) {
          if (controller.signal.aborted || (fetchError instanceof DOMException && fetchError.name === 'AbortError')) {
            return;
          }
          if (attempt + 1 < MEDIA_LIBRARY_LOAD_RETRIES) {
            await new Promise((resolve) => window.setTimeout(resolve, MEDIA_LIBRARY_LOAD_RETRY_MS));
          }
        }
      }
      if (!controller.signal.aborted) setMediaLibrary(null);
    }

    void loadMediaLibrary();
    return () => controller.abort();
  }, [hasMediaLibrary, mediaLibraryResolving, mediaLibraryUrl]);

  return mediaLibrary;
}

function isSpaFallbackHtml(content: string): boolean {
  const normalized = content.trim().toLowerCase();
  return normalized.startsWith('<!doctype html')
    && (normalized.includes('/@vite/client') || normalized.includes('id="root"'));
}

export function isWriterIrSource(source: unknown): boolean {
  const normalized = String(source ?? '')
    .split(/[?#]/, 1)[0]
    .toLowerCase();
  return normalized.endsWith('.lmd') || normalized.endsWith('_ir.json');
}

/** Shown when the slot has no artifact yet (backend returned no artifact_value). */
function SlotPending({ type, cardMode }: { type: 'image' | 'file' | 'text'; cardMode?: boolean }) {
  if (type === 'image') {
    return (
      <div className={`workflow-slot workflow-slot--image workflow-slot--pending${cardMode ? ' workflow-slot--image-card' : ''}`}>
        <span className='workflow-slot__placeholder-icon' aria-hidden='true'>🖼</span>
        <span className='workflow-slot__placeholder'>{tr('chat.slots.inProgress')}</span>
      </div>
    );
  }
  if (type === 'file') {
    return (
      <div className='workflow-slot workflow-slot--file workflow-slot--pending'>
        <span className='workflow-slot__placeholder'>{tr('chat.slots.pendingGeneration')}</span>
      </div>
    );
  }
  return (
    <div className='workflow-slot workflow-slot--text workflow-slot--pending'>
      <p className='workflow-slot__text workflow-slot__text--pending'>{tr('chat.slots.pendingCalculation')}</p>
    </div>
  );
}

// ---------------------------------------------------------------------------
// TextDiffView — 复用 memory 模块的 buildDiffLines 和样式渲染 diff 块
// ---------------------------------------------------------------------------

interface TextDiffViewProps {
  currentText: string;
  otherText: string;
  otherLabel: string;
  currentLabel?: string;
  /** When true, otherText is the newer version (green) and currentText is the older one (red). */
  reversed?: boolean;
}

function TextDiffView({ currentText, otherText, otherLabel, currentLabel, reversed }: TextDiffViewProps) {
  const resolvedCurrentLabel = currentLabel ?? tr('chat.slots.currentVersion');
  const beforeLabel = reversed ? resolvedCurrentLabel : otherLabel;
  const afterLabel = reversed ? otherLabel : resolvedCurrentLabel;
  const diffLines = useMemo(
    () => reversed
      ? buildDiffLinesWithInline(currentText, otherText)
      : buildDiffLinesWithInline(otherText, currentText),
    [currentText, otherText, reversed],
  );

  return (
    <div className='workflow-slot__version-diff'>
      <div className='workflow-slot__version-diff-header'>
        <span className='workflow-slot__version-diff-side'>
          <span className='workflow-slot__version-diff-caption'>{tr('chat.slots.beforeChange')}</span>
          <span className='workflow-slot__version-diff-label workflow-slot__version-diff-label--remove'>
            {beforeLabel}
          </span>
        </span>
        <span className='workflow-slot__version-diff-arrow' aria-hidden='true'>→</span>
        <span className='workflow-slot__version-diff-side'>
          <span className='workflow-slot__version-diff-caption'>{tr('chat.slots.afterChange')}</span>
          <span className='workflow-slot__version-diff-label workflow-slot__version-diff-label--add'>
            {afterLabel}
          </span>
        </span>
      </div>
      <div className='workflow-slot__version-diff-body'>
        {diffLines.map((line, index) => (
          <div
            key={`${index}-${line.type}-${line.text.slice(0, 20)}`}
            className={`memory-diff-line is-${line.type}`}
          >
            <span className='memory-diff-prefix'>
              {line.type === 'add' ? '+' : line.type === 'remove' ? '-' : ' '}
            </span>
            <DiffLineContent line={line} />
          </div>
        ))}
        {diffLines.length === 0 && (
          <div className='workflow-slot__version-diff-empty'>{tr('chat.slots.identicalContent')}</div>
        )}
      </div>
    </div>
  );
}

const snapshotDiffTextCache = new Map<string, Promise<string>>();

function snapshotDiffCacheKey(snapshot: unknown): string {
  if (snapshot == null) return '';
  if (typeof snapshot === 'string') return `s:${snapshot}`;
  if (typeof snapshot !== 'object') return `v:${String(snapshot)}`;
  const record = snapshot as Record<string, unknown>;
  if (record.url || record.path) {
    return `f:${String(record.url ?? '')}\n${String(record.path ?? '')}\n${String(record.size ?? '')}\n${String(record.filename ?? record.name ?? '')}`;
  }
  try {
    return `j:${JSON.stringify(snapshot)}`;
  } catch {
    return `o:${Object.keys(record).join(',')}`;
  }
}

function writerDocumentFromDiffPayload(payload: unknown): WriterDocument | null {
  const unwrapped = unwrapArtifactPayload(payload);
  if (isWriterDocument(unwrapped)) return unwrapped;
  if (isWriterDocument(payload)) return payload;
  if (typeof unwrapped !== 'string') return null;

  const trimmed = unwrapped.trim();
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return null;
  try {
    const parsed = JSON.parse(trimmed);
    const parsedPayload = unwrapArtifactPayload(parsed);
    if (isWriterDocument(parsedPayload)) return parsedPayload;
    if (isWriterDocument(parsed)) return parsed;
  } catch {
    // Keep malformed or non-Writer JSON as its original text below.
  }
  return null;
}

function formatPayloadForDiff(payload: unknown): string {
  const writerDocument = writerDocumentFromDiffPayload(payload);
  if (writerDocument) return writerDocumentDiffText(writerDocument);

  const unwrapped = unwrapArtifactPayload(payload);
  if (typeof unwrapped === 'string') return unwrapped;
  if (unwrapped != null) return JSON.stringify(unwrapped, null, 2);
  if (typeof payload === 'string') return payload;
  return payload == null ? '' : JSON.stringify(payload, null, 2);
}

function writerBlockDiffText(block: WriterBlock, headingLevel = 2): string {
  const content = block.content ?? '';
  let current = content;
  if (block.type === 'heading') {
    const structuralLevel = Number(block.numbering?.level);
    const level = Math.min(6, Math.max(1,
      Number.isFinite(structuralLevel) ? structuralLevel + 1 : headingLevel,
    ));
    current = `${'#'.repeat(level)} ${content}`;
  } else if (block.type === 'list_item') {
    const marker = block.numbering?.ordered ? '1.' : '-';
    current = `${marker} ${content}`;
  } else if (block.type === 'code' && !/^\s*(?:```|~~~)/.test(content)) {
    current = `\`\`\`\n${content}\n\`\`\``;
  } else if (block.type === 'quote') {
    current = content.split('\n').map((line) => `> ${line}`).join('\n');
  }
  const children = (block.children ?? [])
    .map((child) => writerBlockDiffText(child, headingLevel + 1))
    .filter(Boolean)
    .join('\n\n');
  return [current, children].filter(Boolean).join('\n\n');
}

function writerDocumentDiffText(document: WriterDocument): string {
  return [
    document.title ? `# ${document.title}` : '',
    document.blocks.map((block) => writerBlockDiffText(block)).filter(Boolean).join('\n\n'),
  ].filter(Boolean).join('\n\n');
}

export async function resolveSnapshotDiffText(snapshot: unknown): Promise<string> {
  if (snapshot == null) return '';
  if (typeof snapshot === 'string') {
    const trimmed = snapshot.trim();
    if (
      trimmed.startsWith('{')
      || trimmed.startsWith('[')
      || (!trimmed.includes('/static-files/')
        && !trimmed.includes('/api/core/')
        && !trimmed.startsWith('http')
        && !trimmed.startsWith('/var/'))
    ) {
      return formatPayloadForDiff(snapshot);
    }
    const fetchUrl = trimmed.includes('/static-files/') || trimmed.startsWith('http')
      ? resolveCoreAssetUrl(trimmed)
      : await resolveMarkdownImageUrlAsync(trimmed);
    if (!fetchUrl) return snapshot;
    const response = await fetch(fetchUrl);
    if (!response.ok) throw new Error(localizeErrorCode('2000509'));
    const contentType = response.headers.get('content-type') || '';
    if (
      contentType.includes('json')
      || isWriterIrSource(trimmed)
      || trimmed.toLowerCase().includes('.json')
    ) {
      return formatPayloadForDiff(await response.json());
    }
    const text = await response.text();
    if (isSpaFallbackHtml(text)) throw new Error(localizeErrorCode('2000509'));
    return text;
  }

  if (typeof snapshot !== 'object') return String(snapshot);
  const record = snapshot as Record<string, unknown>;
  if (record.text !== undefined) return formatPayloadForDiff(record.text);
  if (record.data !== undefined) {
    return formatPayloadForDiff(record.data);
  }
  if (isWriterDocument(record) || isWriterDocument(unwrapArtifactPayload(record))) {
    return formatPayloadForDiff(record);
  }

  const pathForSign = String(record.url ?? record.path ?? '').trim();
  if (!pathForSign) return JSON.stringify(record, null, 2);

  const apiUrl = record.url ? resolveCoreAssetUrl(String(record.url)) : '';
  const fetchUrl = apiUrl && !isExpiredSignedUrl(apiUrl)
    ? apiUrl
    : await resolveMarkdownImageUrlAsync(pathForSign);
  if (!fetchUrl) throw new Error(localizeErrorCode('2000509'));

  const response = await fetch(fetchUrl);
  if (!response.ok) throw new Error(localizeErrorCode('2000509'));
  const contentType = response.headers.get('content-type') || '';
  const looksJson = contentType.includes('json')
    || isWriterIrSource(pathForSign)
    || isWriterIrSource(record.filename)
    || pathForSign.toLowerCase().includes('.json')
    || String(record.type ?? '').toLowerCase() === 'json'
    || String(record.filename ?? '').toLowerCase().endsWith('.json');
  if (looksJson) {
    return formatPayloadForDiff(await response.json());
  }
  const text = await response.text();
  if (isSpaFallbackHtml(text)) throw new Error(localizeErrorCode('2000509'));
  return text;
}

function loadSnapshotDiffText(snapshot: unknown): Promise<string> {
  const key = snapshotDiffCacheKey(snapshot);
  if (!key) return Promise.resolve('');
  const cached = snapshotDiffTextCache.get(key);
  if (cached) return cached;
  const pending = resolveSnapshotDiffText(snapshot).catch((error) => {
    snapshotDiffTextCache.delete(key);
    throw error;
  });
  snapshotDiffTextCache.set(key, pending);
  return pending;
}

function useResolvedSnapshotText(snapshot: unknown) {
  const [text, setText] = useState('');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    loadSnapshotDiffText(snapshot)
      .then((resolved) => {
        if (!cancelled) {
          setText(resolved);
          setLoading(false);
        }
      })
      .catch((loadError: unknown) => {
        if (!cancelled) {
          setText('');
          setLoading(false);
          setError(
            loadError instanceof Error ? loadError.message : localizeErrorCode('2000509'),
          );
        }
      });
    return () => {
      cancelled = true;
    };
  }, [snapshot]);

  return { text, loading, error };
}

function SnapshotTextPreview({ snapshot }: { snapshot: unknown }) {
  const { text, loading, error } = useResolvedSnapshotText(snapshot);
  if (loading) {
    return <div className='workflow-slot__version-compare-hint'>{tr('common.loading')}</div>;
  }
  if (error) {
    return <div className='workflow-slot__version-compare-hint'>{error || tr('chat.slots.contentLoadFailed')}</div>;
  }
  return (
    <pre className='workflow-slot__version-current-text'>
      {text || tr('chat.slots.noContent')}
    </pre>
  );
}

interface SnapshotTextDiffViewProps {
  currentSnapshot: unknown;
  otherSnapshot?: unknown;
  otherText?: string;
  otherLabel: string;
  currentLabel?: string;
  reversed?: boolean;
}

function SnapshotTextDiffView({
  currentSnapshot,
  otherSnapshot,
  otherText,
  otherLabel,
  currentLabel,
  reversed,
}: SnapshotTextDiffViewProps) {
  const [currentText, setCurrentText] = useState('');
  const [resolvedOtherText, setResolvedOtherText] = useState('');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    Promise.all([
      loadSnapshotDiffText(currentSnapshot),
      otherText !== undefined
        ? Promise.resolve(otherText)
        : loadSnapshotDiffText(otherSnapshot),
    ])
      .then(([current, other]) => {
        if (!cancelled) {
          setCurrentText(current);
          setResolvedOtherText(other);
          setLoading(false);
        }
      })
      .catch((loadError: unknown) => {
        if (!cancelled) {
          setCurrentText('');
          setResolvedOtherText('');
          setLoading(false);
          setError(
            loadError instanceof Error ? loadError.message : localizeErrorCode('2000509'),
          );
        }
      });
    return () => {
      cancelled = true;
    };
  }, [currentSnapshot, otherSnapshot, otherText]);

  if (loading) {
    return <div className='workflow-slot__version-compare-hint'>{tr('common.loading')}</div>;
  }
  if (error) {
    return <div className='workflow-slot__version-compare-hint'>{error || tr('chat.slots.contentLoadFailed')}</div>;
  }
  return (
    <TextDiffView
      currentText={currentText}
      otherText={resolvedOtherText}
      otherLabel={otherLabel}
      currentLabel={currentLabel}
      reversed={reversed}
    />
  );
}

// ---------------------------------------------------------------------------
// Global version popover state — only one popover open at a time.
// ---------------------------------------------------------------------------

type PopoverKey = string; // `${sessionId}:${slotId}:${listIndex}`
let _openPopoverKey: PopoverKey | null = null;
const _popoverListeners = new Set<() => void>();

function _notifyPopoverListeners() {
  _popoverListeners.forEach((fn) => fn());
}

function useGlobalPopoverOpen(key: PopoverKey): [boolean, (open: boolean) => void] {
  const [open, setOpen] = useState(false);

  useEffect(() => {
    const listener = () => {
      setOpen(_openPopoverKey === key);
    };
    _popoverListeners.add(listener);
    return () => { _popoverListeners.delete(listener); };
  }, [key]);

  const setGlobalOpen = useCallback((next: boolean) => {
    if (next) {
      _openPopoverKey = key;
    } else if (_openPopoverKey === key) {
      _openPopoverKey = null;
    }
    _notifyPopoverListeners();
  }, [key]);

  return [open && key === _openPopoverKey, setGlobalOpen];
}

// ---------------------------------------------------------------------------
// SlotVersionPopover — 版本历史浮层 (Portal, 居中全屏遮罩)
// ---------------------------------------------------------------------------

/** Renders a single file revision (icon + name + preview/download) inside the version popover. */
function FileRevisionPreview({
  info,
  label,
}: {
  info: { url: string; name: string; size?: number };
  label: string;
}) {
  const [previewOpen, setPreviewOpen] = useState(false);
  const allowDownload = useContext(SlotDownloadContext);
  return (
    <>
      <div className='workflow-slot__version-file-card'>
        <div className='workflow-slot__version-file-card-header'>
          <span className='workflow-slot__file-icon' aria-hidden='true'>
            {getFileIcon(info.name || '')}
          </span>
          <div className='workflow-slot__version-file-card-info'>
            <span className='workflow-slot__version-file-card-name' title={info.name}>
              {info.name || '—'}
            </span>
            <span className='workflow-slot__version-file-card-meta'>
              {label}
              {typeof info.size === 'number' && info.size > 0 ? ` · ${formatFileSize(info.size)}` : ''}
            </span>
          </div>
        </div>
        {info.url && (
          <div className='workflow-slot__version-file-card-actions'>
            <button
              className='workflow-slot__file-action-btn'
              onClick={() => setPreviewOpen(true)}
              type='button'
            >
              {tr('chat.slots.preview')}
            </button>
            {allowDownload && (
              <a
                className='workflow-slot__file-action-btn'
                href={info.url}
                download={info.name || undefined}
                onClick={(e) => e.stopPropagation()}
              >
                {tr('chat.slots.download')}
              </a>
            )}
          </div>
        )}
      </div>
      <FilePreviewDrawer
        open={previewOpen}
        filename={info.name || ''}
        url={info.url}
        onClose={() => setPreviewOpen(false)}
      />
    </>
  );
}

interface SlotVersionPopoverProps {
  resolveImageUrl?: MarkdownImageResolver;
  previewKind?: HistoryPreviewKind;
  sessionId: string;
  slotId: string;
  /** List index used for backend API calls. Use -1 for single (non-list) slots. */
  listIndex: number;
  /**
   * List index used for draftStore operations (localStorage key).
   * Defaults to listIndex when not provided.
   * Single slots should pass 0 here (the front-end canonical key).
   */
  draftListIndex?: number;
  revisionCount: number;
  /** The revision number of the currently selected version — shown on the badge. */
  currentRevision?: number;
  /** User-visible version number; unlike revision, this excludes mutable Writer drafts. */
  currentVersionNumber?: number;
  currentValue?: any;
  readCurrentValue?: () => unknown;
  triggerLabel?: string;
  pageNumber?: number;
  readOnly?: boolean;
  onRollback?: (revision: number) => Promise<boolean>;
  beforeOpen?: () => Promise<boolean>;
  editingKey?: string;
  currentChangeSource?: SlotRevision['change_source'];
  contentType?: string;
  onRollbackDone?: (revision?: number) => void;
  draftText?: string;
  /** Called when the user clicks "Discard draft" in draft mode. */
  onDiscardDraft?: () => void;
}

// Sentinel value representing the draft entry in the version list.
const DRAFT_REVISION = -1;

export function SlotVersionPopover({
  resolveImageUrl,
  previewKind,
  sessionId,
  slotId,
  listIndex,
  draftListIndex,
  revisionCount,
  currentRevision,
  currentVersionNumber,
  currentValue,
  readCurrentValue,
  beforeOpen,
  editingKey,
  triggerLabel,
  pageNumber,
  readOnly = false,
  onRollback,
  currentChangeSource,
  contentType,
  onRollbackDone,
  draftText,
  onDiscardDraft,
}: SlotVersionPopoverProps) {
  // effectiveDraftIndex: index used for draftStore operations (localStorage key).
  const pageEditor = useContext(PptPageEditContext);
  const { onBrowse, flushPendingEdits } = useContext(SlotEditingContext);
  const effectiveDraftIndex = draftListIndex ?? listIndex;
  const popoverKey: PopoverKey = `${sessionId}:${slotId}:${listIndex}`;
  const [open, setOpen] = useGlobalPopoverOpen(popoverKey);
  const overlayRef = useRef<HTMLDivElement>(null);
  const getHistoryPopupContainer = useCallback(() => overlayRef.current ?? document.body, []);
  const [versions, setVersions] = useState<SlotVersionEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [versionError, setVersionError] = useState('');
  const [openedValue, setOpenedValue] = useState(currentValue);
  // previewIndex: index into versions[] of the currently previewed version
  const [previewIndex, setPreviewIndex] = useState<number>(0);
  const [rolling, setRolling] = useState(false);
  // selectedRevision: the version the user clicked in the left list (text mode)
  // DRAFT_REVISION means the draft entry is selected.
  const [selectedRevision, setSelectedRevision] = useState<number | null>(null);
  const [uploading, setUploading] = useState(false);
  const [flushing, setFlushing] = useState(false);
  const versionUploadRef = useRef<HTMLInputElement>(null);
  const { getSlotVersions, rollbackSlotItem, patchSlotItemValue } = useWorkflowStore();
  const isWriterDraft = slotId === 'draft_document' || slotId === 'flat_draft_document';
  const historyKind = previewKind ?? (isWriterDraft ? 'writer' : undefined);
  const schedulePreview = useMemo(createHistoryQueue, []);
  const allowHistoryDownload = useContext(SlotDownloadContext);
  const requestId = useRef(0);
  useEffect(() => () => { requestId.current++; }, [popoverKey]);
  const hasPersistedWriterDraft = isWriterDraft && currentChangeSource === 'human' && !versions.some(v => v.selected);
  const hasDraftEntry = draftText !== undefined || hasPersistedWriterDraft;
  const versionLabel = (revision: number, version?: number) => isWriterDraft
    ? tr('chat.writerIR.localVersion', { version: version ?? revision })
    : `v${historyKind === 'slide' ? version ?? revision : revision}`;
  const entryVersionLabel = (entry: SlotVersionEntry) => versionLabel(entry.revision, entry.version);
  const historyTitle = isWriterDraft
    ? tr('chat.writerIR.localHistory')
    : tr('chat.slots.versionHistory');
  const publicationEntries = (v: SlotVersionEntry) =>
    Object.entries(v.publications ?? (v.feishu_publication ? { feishu: v.feishu_publication } : {}));
  const publicationLabel = (...providers: string[]) => tr('chat.writerIR.publishedTo', {
    provider: providers.map(provider => tr(`chat.writerIR.providers.${provider}`, { defaultValue: provider }))
      .join(tr('chat.writer.listSeparator')),
  });
  const publicationStatus = (v: SlotVersionEntry) => {
    const entries = publicationEntries(v);
    if (!entries.length) {
      return isWriterDraft && v.provider_synced
        ? <span className='workflow-slot__version-current-tag'>{tr('chat.writerIR.syncedClean')}</span> : null;
    }
    return <span className='workflow-slot__version-publication'>
      <CheckCircleFilled aria-hidden='true' />
      <span>{publicationLabel(...entries.map(([provider]) => provider))}</span>
    </span>;
  };
  const changeSourceLabel = (version: SlotVersionEntry) => {
    if (version.restored_from_version) return tr('chat.writerIR.restoredFrom', { version: version.restored_from_version });
    if (version.change_source === 'writer_edit') return tr('chat.slots.manual');
    if (version.provider_synced) return tr('chat.slots.providerSynced');
    return version.change_source === 'human' ? tr('chat.slots.manual') : tr('chat.slots.ai');
  };

  const handleOpen = useCallback(async (e: React.MouseEvent) => {
    e.stopPropagation();
    if (open) {
      setOpen(false);
      return;
    }
    const id = ++requestId.current;
    if (pageEditor && !await pageEditor.save()) return;
    if (id !== requestId.current) return;
    onBrowse?.();
    if (beforeOpen || (isWriterDraft && editingKey && flushPendingEdits)) {
      try {
        const saved = beforeOpen ? await beforeOpen() : await flushPendingEdits!(editingKey!);
        if (!saved) throw new Error('checkpoint failed');
      } catch {
        if (id === requestId.current) setVersionError(tr('chat.writerIR.saveFailed'));
        return;
      }
      if (id !== requestId.current) return;
    }
    // Always load version history; in draft mode also default-select the draft entry.
    if (historyKind) { setVersions([]); setOpen(true); }
    setLoading(true);
    setVersionError('');
    setOpenedValue(readCurrentValue ? readCurrentValue() : currentValue);
    try {
      const vs = await getSlotVersions(sessionId, slotId, listIndex);
      if (id !== requestId.current) return;
      const formalVersions = isWriterDraft
        ? vs.filter((version) => version.change_source !== 'human')
        : vs;
      const numberedVersions = [...formalVersions]
        .sort((a, b) => a.revision - b.revision)
        .map((version, index) => ({
          ...version,
          version: isWriterDraft ? (version.version ?? index + 1) : version.version,
        }));
      const sorted = numberedVersions.sort((a, b) => b.revision - a.revision);
      setVersions(sorted);
      const currentIdx = sorted.findIndex((v) => v.selected);
      setPreviewIndex(currentIdx >= 0 ? currentIdx : 0);
      // Default selection: draft entry when draft exists, otherwise current version.
      setSelectedRevision(hasDraftEntry && !((beforeOpen || editingKey) && currentIdx >= 0) ? DRAFT_REVISION : null);
      if (!historyKind) setOpen(true);
    } catch {
      if (id !== requestId.current) return;
      if (historyKind) setOpen(false);
      setVersionError(tr('chat.slots.versionActionFailed'));
    } finally {
      if (id === requestId.current) setLoading(false);
    }
  }, [beforeOpen, editingKey, flushPendingEdits, historyKind, pageEditor, getSlotVersions, hasDraftEntry, isWriterDraft, listIndex, open, sessionId, setOpen, slotId, readCurrentValue, currentValue, onBrowse]);

  const handleClose = useCallback(() => { requestId.current++; setLoading(false); setOpen(false); }, [setOpen]);

  useEffect(() => {
    if (!open && historyKind) {
      setVersions([]);
      setOpenedValue(undefined);
    }
  }, [open, historyKind]);

  const handleOverlayClick = useCallback((e: React.MouseEvent) => {
    if (e.target === e.currentTarget) handleClose();
  }, [handleClose]);

  const handleRollback = useCallback(async (revision: number) => {
    if (readOnly || rolling) return;
    setRolling(true);
    setVersionError('');
    try {
      if (onRollback) {
        if (!await onRollback(revision)) return;
      } else {
        const restored = await rollbackSlotItem(sessionId, slotId, listIndex, revision);
        if (typeof restored === 'number') revision = restored;
      }
      setOpen(false);
      onRollbackDone?.(revision);
    } catch {
      setVersionError(tr('chat.slots.versionActionFailed'));
    } finally {
      setRolling(false);
    }
  }, [sessionId, slotId, listIndex, rollbackSlotItem, setOpen, onRollbackDone, onRollback, readOnly, rolling]);

  const handleFlushDraft = useCallback(async () => {
    if (!draftText) return;
    setFlushing(true);
    try {
      const flushed = await draftStore.flushDraft(
        sessionId, slotId, effectiveDraftIndex, listIndex,
      );
      if (!flushed) return;
      onDiscardDraft?.();
      setOpen(false);
      onRollbackDone?.();
    } finally {
      setFlushing(false);
    }
  }, [draftText, sessionId, slotId, effectiveDraftIndex, listIndex, onDiscardDraft, setOpen, onRollbackDone]);

  const handleVersionUploadClick = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    if (readOnly) return;
    versionUploadRef.current?.click();
  }, [readOnly]);

  const isImage = contentType === 'image';
  const isFile = contentType === 'file';

  const handleVersionFileChange = useCallback(async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setUploading(true);
    try {
      const storedPath = await uploadFileInChunks(file);
      const activeVersion = versions.find((version) => version.selected);
      await patchSlotItemValue(
        sessionId,
        slotId,
        listIndex,
        { path: storedPath },
        isImage ? 'image' : undefined,
        'checkpoint',
        activeVersion?.revision ?? currentRevision,
        activeVersion?.draft_version,
      );
      setOpen(false);
      onRollbackDone?.();
    } catch {
      // upload failure — no-op
    } finally {
      setUploading(false);
    }
  }, [currentRevision, isImage, listIndex, onRollbackDone, patchSlotItemValue, sessionId, setOpen, slotId, versions]);

  // Extract plain text/URL from a content_snapshot or artifact_value.
  // For image slots, url/path values are passed through resolveCoreAssetUrl so that
  // relative /static-files/... paths are correctly expanded to absolute browser URLs.
  const extractText = (snapshot: any): string => {
    if (!snapshot) return '';
    if (typeof snapshot === 'string') return snapshot;
    if (snapshot?.url) return isImage ? resolveCoreAssetUrl(snapshot.url) : snapshot.url;
    if (snapshot?.path) return isImage ? resolveCoreAssetUrl(snapshot.path) : snapshot.path;
    if (snapshot?.text !== undefined) return String(snapshot.text);
    if (snapshot?.data !== undefined) {
      return typeof snapshot.data === 'string' ? snapshot.data : JSON.stringify(snapshot.data, null, 2);
    }
    return JSON.stringify(snapshot, null, 2);
  };

  // Extract displayable file info {url, name, size} from a content_snapshot.
  const extractFileInfo = (snapshot: any): { url: string; name: string; size?: number } => {
    const empty = { url: '', name: '' };
    if (!snapshot) return empty;
    if (typeof snapshot === 'string') return { url: resolveCoreAssetUrl(snapshot), name: snapshot.split('/').pop() ?? snapshot };
    const rawPath: string = snapshot.url ?? snapshot.path ?? '';
    return {
      url: rawPath ? resolveCoreAssetUrl(rawPath) : '',
      name: snapshot.filename ?? snapshot.name ?? (rawPath ? rawPath.split('/').pop() : ''),
      size: typeof snapshot.size === 'number' ? snapshot.size : undefined,
    };
  };

  const previewedVersion = versions[previewIndex] ?? null;
  // The currently-selected (active) version
  const currentVersion = versions.find((v) => v.selected) ?? versions[0] ?? null;
  const activeCurrentValue = currentVersion?.content_snapshot ?? openedValue;
  // Whether the previewed version is already the current one
  const isPreviewingCurrent = previewedVersion?.selected ?? false;

  // Format date as MM/DD HH:mm
  const formatDate = (isoStr: string) => {
    const d = new Date(isoStr);
    const mm = String(d.getMonth() + 1).padStart(2, '0');
    const dd = String(d.getDate()).padStart(2, '0');
    const hh = String(d.getHours()).padStart(2, '0');
    const min = String(d.getMinutes()).padStart(2, '0');
    return `${mm}/${dd} ${hh}:${min}`;
  };

  // effectiveSelectedRevision: the revision number clicked in left list, or DRAFT_REVISION for the draft entry.
  // null means default to current version.
  const effectiveSelectedVersion =
    selectedRevision === DRAFT_REVISION
      ? null
      : (versions.find((v) => v.revision === (selectedRevision ?? currentVersion?.revision)) ?? currentVersion);
  const previousSelectedVersion = effectiveSelectedVersion
    ? (versions.find((version) => version.revision < effectiveSelectedVersion.revision) ?? null)
    : null;
  const effectiveSelectedSnapshot = effectiveSelectedVersion?.content_snapshot
    ?? (effectiveSelectedVersion?.selected ? openedValue : undefined);
  const writerPreviewProps = { session: sessionId, schedule: schedulePreview, allowDownload: allowHistoryDownload, resolveImageUrl };
  const historyLabel = (version: SlotVersionEntry) => tr('chat.slots.versionSourceLabel', {
    version: entryVersionLabel(version), source: changeSourceLabel(version),
  });
  const previousComparison = effectiveSelectedVersion && previousSelectedVersion && (
    (historyKind === 'writer' || historyKind === 'markdown')
      ? <WriterHistoryComparison key={'compare-' + effectiveSelectedVersion.revision} {...writerPreviewProps}
          summary={tr('chat.slots.historyComparePrevious')}
          before={{ snapshot: previousSelectedVersion.content_snapshot, label: historyLabel(previousSelectedVersion) }}
          after={{ snapshot: effectiveSelectedSnapshot, label: historyLabel(effectiveSelectedVersion) }} />
      : <SnapshotTextDiffView currentSnapshot={effectiveSelectedSnapshot} otherSnapshot={previousSelectedVersion.content_snapshot}
          otherLabel={historyLabel(previousSelectedVersion)} currentLabel={historyLabel(effectiveSelectedVersion)} />
  );
  // When draft is selected (DRAFT_REVISION), the right pane shows draft vs current diff.
  const isDraftSelected = selectedRevision === DRAFT_REVISION;

  const draftSnapshot = draftText ?? (hasPersistedWriterDraft ? openedValue : undefined);
  const draftComparison = <SnapshotTextDiffView currentSnapshot={activeCurrentValue} otherSnapshot={hasPersistedWriterDraft ? openedValue : undefined} otherText={draftText}
    otherLabel={tr('chat.slots.draft')} reversed />;

  const popoverContent = open ? ReactDOM.createPortal(
    <div
      ref={overlayRef}
      className='workflow-slot__version-overlay'
      onClick={handleOverlayClick}
      role='presentation'
    >
      <div
        className={`workflow-slot__version-popover${historyKind === 'writer' ? ' workflow-slot__version-popover--writer' : ''}${historyKind ? ' workflow-slot__version-popover--visual' : ''}${isImage ? ' workflow-slot__version-popover--image' : ''}${isFile ? ' workflow-slot__version-popover--file' : ''}`}
        role='dialog'
        aria-label={historyTitle}
        aria-modal='true'
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className='workflow-slot__version-popover-header'>
          <span className='workflow-slot__version-popover-title'>
            {pageNumber ? `第 ${pageNumber} 页 · ${historyTitle}` : historyTitle}
          </span>
          <button
            className='workflow-slot__version-popover-close'
            onClick={handleClose}
            aria-label={tr('chat.slots.closeVersionHistory')}
          >×</button>
        </div>

        {versionError && <div className='workflow-slot__version-compare-hint' role='alert'>{versionError}</div>}
        {loading && historyKind ? <div className='history-preview__placeholder' role='status' aria-label={tr('common.loading')}><Skeleton active paragraph={{ rows: 3 }} /></div> : isImage ? (
          /* ── Image mode: top-down layout ── */
          <>
            {currentVersion && (
              <div className='workflow-slot__version-meta-row'>
                <span className='workflow-slot__version-meta-label'>{tr('chat.slots.currentVersionLabel')}</span>
                <span className='workflow-slot__version-meta-badge'>V{currentVersion.revision}</span>
                <span className='workflow-slot__version-meta-time'>
                  {tr('chat.slots.createdAt', { time: formatDate(currentVersion.created_at) })}
                </span>
              </div>
            )}

            <div className='workflow-slot__version-preview-area'>
              {versions.length > 1 && (
                <button
                  className='workflow-slot__version-nav workflow-slot__version-nav--prev'
                  onClick={() => setPreviewIndex((i) => Math.max(0, i - 1))}
                  disabled={previewIndex === 0}
                  aria-label={tr('chat.slots.previousVersion')}
                >‹</button>
              )}
              <div className='workflow-slot__version-preview-img-wrap'>
                {previewedVersion && extractText(previewedVersion.content_snapshot) ? (
                  <img
                    key={previewedVersion.revision}
                    className='workflow-slot__version-preview-img'
                    src={extractText(previewedVersion.content_snapshot)}
                    alt=''
                  />
                ) : previewedVersion ? (
                  <span className='workflow-slot__version-preview-empty'>{tr('chat.slots.noImage')}</span>
                ) : null}
              </div>
              {versions.length > 1 && (
                <button
                  className='workflow-slot__version-nav workflow-slot__version-nav--next'
                  onClick={() => setPreviewIndex((i) => Math.min(versions.length - 1, i + 1))}
                  disabled={previewIndex === versions.length - 1}
                  aria-label={tr('chat.slots.nextVersion')}
                >›</button>
              )}
            </div>

            <div className='workflow-slot__version-strip'>
              {versions.map((v, idx) => (
                <button
                  key={v.revision}
                  className={[
                    'workflow-slot__version-thumb',
                    idx === previewIndex ? 'workflow-slot__version-thumb--active' : '',
                    v.selected ? 'workflow-slot__version-thumb--current' : '',
                  ].join(' ')}
                  onClick={() => setPreviewIndex(idx)}
                  aria-label={tr('chat.slots.versionAria', { version: `V${v.revision}` })}
                >
                  <div className='workflow-slot__version-thumb-img-wrap'>
                    {extractText(v.content_snapshot) ? (
                      <img
                        className='workflow-slot__version-thumb-img'
                        src={extractText(v.content_snapshot)}
                        alt=''
                      />
                    ) : (
                      <span className='workflow-slot__version-thumb-empty'>—</span>
                    )}
                    <span className='workflow-slot__version-thumb-badge'>V{v.revision}</span>
                  </div>
                  {v.selected && (
                    <span className='workflow-slot__version-thumb-current-tag'>{tr('chat.slots.currentVersion')}</span>
                  )}
                </button>
              ))}
              {/* Upload new version card */}
              <button
                className='workflow-slot__version-thumb workflow-slot__version-thumb--upload'
                onClick={handleVersionUploadClick}
                disabled={uploading || readOnly}
                aria-label={tr('chat.slots.uploadAndSelect')}
                type='button'
              >
                <span className='workflow-slot__version-thumb-upload-icon'>+</span>
                <span className='workflow-slot__version-thumb-upload-label'>
                  {uploading ? tr('chat.slots.uploading') : tr('chat.slots.uploadAndSelect')}
                </span>
              </button>
              <input
                ref={versionUploadRef}
                type='file'
                accept='image/*'
                style={{ display: 'none' }}
                onChange={handleVersionFileChange}
                aria-hidden='true'
              />
            </div>

            <div className='workflow-slot__version-footer'>
              <div className='workflow-slot__version-footer-actions'>
                <button className='workflow-slot__version-footer-cancel' onClick={handleClose}>{tr('common.cancel')}</button>
                <button
                  className='workflow-slot__version-footer-apply'
                  disabled={rolling || readOnly || isPreviewingCurrent || !previewedVersion}
                  onClick={() => previewedVersion && handleRollback(previewedVersion.revision)}
                >
                  {rolling ? tr('chat.slots.rollingBack') : tr('chat.slots.setCurrentVersion')}
                </button>
              </div>
              {previewedVersion && !isPreviewingCurrent && (
                <p className='workflow-slot__version-footer-hint'>
                  {tr('chat.slots.setCurrentVersionHint')}
                </p>
              )}
            </div>
          </>
        ) : isFile ? (
          /* ── File mode: left version list + right file preview ── */
          <div className='workflow-slot__version-popover-body'>
            <ul className='workflow-slot__version-list' role='listbox' aria-label={tr('chat.slots.versionList')}>
              {versions.map((v) => {
                const info = extractFileInfo(v.content_snapshot);
                return (
                  <li
                    key={v.revision}
                    role='option'
                    aria-selected={!isDraftSelected && effectiveSelectedVersion?.revision === v.revision}
                    className={[
                      'workflow-slot__version-item',
                      v.selected ? 'workflow-slot__version-item--current' : '',
                      !isDraftSelected && effectiveSelectedVersion?.revision === v.revision ? 'workflow-slot__version-item--focused' : '',
                    ].join(' ')}
                    onClick={() => setSelectedRevision(v.revision)}
                  >
                    <span className='workflow-slot__version-label'>
                      <span className={`workflow-slot__version-source-badge workflow-slot__version-source-badge--${v.change_source}`}>
                        {changeSourceLabel(v)}
                      </span>
                      {entryVersionLabel(v)}
                      {v.selected && <span className='workflow-slot__version-current-tag'>{tr('chat.slots.current')}</span>}
                      {publicationStatus(v)}
                    </span>
                    <span className='workflow-slot__version-file-name' title={info.name}>
                      {info.name || '—'}
                    </span>
                    <span className='workflow-slot__version-time'>
                      {new Date(v.created_at).toLocaleString(i18n.language)}
                    </span>
                  </li>
                );
              })}
            </ul>

            {effectiveSelectedVersion && !effectiveSelectedVersion.selected ? (
              <div className='workflow-slot__version-compare workflow-slot__version-compare--file'>
                <FileRevisionPreview
                  info={extractFileInfo(effectiveSelectedVersion.content_snapshot)}
                  label={tr('chat.slots.versionSourceLabel', {
                    version: entryVersionLabel(effectiveSelectedVersion),
                    source: changeSourceLabel(effectiveSelectedVersion),
                  })}
                />
                <button
                  className='workflow-slot__version-apply-btn'
                  disabled={rolling || readOnly}
                  onClick={() => handleRollback(effectiveSelectedVersion.revision)}
                  aria-label={tr('chat.slots.applyVersionAria', { version: entryVersionLabel(effectiveSelectedVersion) })}
                >
                  {rolling ? tr('chat.slots.rollingBack') : tr('chat.slots.applyVersion', { version: entryVersionLabel(effectiveSelectedVersion) })}
                </button>
              </div>
            ) : (
              <div className='workflow-slot__version-compare workflow-slot__version-compare--file'>
                {effectiveSelectedVersion ? (
                  <FileRevisionPreview
                    info={extractFileInfo(activeCurrentValue)}
                    label={tr('chat.slots.currentVersion')}
                  />
                ) : (
                  <div className='workflow-slot__version-compare-hint'>{tr('chat.slots.selectVersionPreview')}</div>
                )}
              </div>
            )}
          </div>
        ) : (
          /* ── Text mode: left list + right diff (unified, with optional draft entry) ── */
          <div className='workflow-slot__version-popover-body'>
            <ul className='workflow-slot__version-list' role='listbox' aria-label={tr('chat.slots.versionList')}>
              {/* Draft entry — only shown when there is a pending local draft */}
              {hasDraftEntry && (
                <li
                  role='option'
                  aria-selected={isDraftSelected}
                  className={[
                    'workflow-slot__version-item',
                    'workflow-slot__version-item--draft',
                    isDraftSelected ? 'workflow-slot__version-item--focused' : '',
                  ].join(' ')}
                  onClick={() => setSelectedRevision(DRAFT_REVISION)}
                >
                  <span className='workflow-slot__version-label'>
                    {historyKind !== 'writer' && <span className='workflow-slot__version-source-badge workflow-slot__version-source-badge--human'>
                      {tr('chat.slots.draft')}
                    </span>}
                    {tr('chat.slots.draft')}
                  </span>
                  {historyKind === 'writer' && <HistorySnapshotPreview kind='writer' snapshot={draftSnapshot}
                    session={sessionId} label={tr('chat.slots.draft')} selected={isDraftSelected}
                    schedule={schedulePreview} allowDownload={allowHistoryDownload} />}
                  <span className='workflow-slot__version-time'>{tr('chat.slots.notSubmitted')}</span>
                </li>
              )}
              {versions.map((v) => (
                <li
                  key={v.revision}
                  role='option'
                  aria-selected={!isDraftSelected && effectiveSelectedVersion?.revision === v.revision}
                  className={[
                    'workflow-slot__version-item',
                    v.selected ? 'workflow-slot__version-item--current' : '',
                    !isDraftSelected && effectiveSelectedVersion?.revision === v.revision ? 'workflow-slot__version-item--focused' : '',
                  ].join(' ')}
                  onClick={() => setSelectedRevision(v.revision)}
                >
                  <span className='workflow-slot__version-label'>
                    {historyKind !== 'writer' && <span className={`workflow-slot__version-source-badge workflow-slot__version-source-badge--${v.change_source}`}>
                      {changeSourceLabel(v)}
                    </span>}
                    {historyKind === 'writer' ? `v${v.version ?? v.revision}` : entryVersionLabel(v)}
                    {v.selected && <span className='workflow-slot__version-current-tag'>{tr('chat.slots.current')}</span>}
                    {historyKind === 'writer' ? (
                      <time className='workflow-slot__version-time' dateTime={v.created_at}
                        title={`${changeSourceLabel(v)} · ${new Date(v.created_at).toLocaleString(i18n.language)}`}>
                        {new Date(v.created_at).toLocaleString(i18n.language, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}
                      </time>
                    ) : publicationStatus(v)}
                  </span>
                  {historyKind && <HistorySnapshotPreview key={v.revision} kind={historyKind}
                    snapshot={v.content_snapshot ?? (v.selected ? openedValue : undefined)} session={sessionId}
                    selected={!isDraftSelected && v.revision === effectiveSelectedVersion?.revision}
                    label={entryVersionLabel(v)} schedule={schedulePreview} allowDownload={allowHistoryDownload} />}
                  {historyKind === 'writer' && publicationStatus(v)}
                  {historyKind !== 'writer' ? <span className='workflow-slot__version-time'>
                    {new Date(v.created_at).toLocaleString(i18n.language)}
                  </span> : v.restored_from_version && <span className='workflow-slot__version-time'>{changeSourceLabel(v)}</span>}
                </li>
              ))}
            </ul>

            {isDraftSelected && hasDraftEntry ? (
              /* Draft selected: show draft vs current diff with discard + flush actions */
              <div className='workflow-slot__version-compare'>
                {historyKind === 'writer' ? <>
                  <HistorySnapshotPreview key='writer-draft' detail kind='writer' snapshot={draftSnapshot}
                    session={sessionId} label={tr('chat.slots.draft')} resolveImageUrl={resolveImageUrl}
                    schedule={schedulePreview} allowDownload={allowHistoryDownload} />
                  <WriterHistoryComparison {...writerPreviewProps} summary={tr('chat.slots.historyCompareDraft')}
                    before={{ snapshot: currentVersion?.content_snapshot, label: tr('chat.slots.currentVersion') }}
                    after={{ snapshot: draftSnapshot, label: tr('chat.slots.draft') }} />
                </> : draftComparison}
                {draftText !== undefined && !readOnly && (
                  <div className='workflow-slot__version-draft-actions'>
                  <button
                    className='workflow-slot__version-discard-btn'
                    onClick={() => { onDiscardDraft?.(); handleClose(); }}
                    aria-label={tr('chat.slots.discardDraft')}
                  >
                    {tr('chat.slots.discardDraft')}
                  </button>
                  <button
                    className='workflow-slot__version-flush-btn'
                    disabled={flushing}
                    onClick={handleFlushDraft}
                    aria-label={tr('chat.slots.confirmChanges')}
                  >
                    {flushing ? tr('chat.slots.submitting') : tr('chat.slots.confirmChanges')}
                  </button>
                  </div>
                )}
              </div>
            ) : effectiveSelectedVersion ? (
              <div className='workflow-slot__version-compare'>
                {historyKind && <HistorySnapshotPreview key={effectiveSelectedVersion.revision} detail kind={historyKind}
                  snapshot={effectiveSelectedSnapshot} resolveImageUrl={resolveImageUrl} session={sessionId} label={entryVersionLabel(effectiveSelectedVersion)}
                  schedule={schedulePreview} allowDownload={allowHistoryDownload} />}
                {publicationEntries(effectiveSelectedVersion).map(([provider, publication]) => (
                  <p key={provider}>
                    {publicationLabel(provider)} · {new Date(publication.published_at).toLocaleString(i18n.language)}
                    {' '}{publication.target_url && <a href={publication.target_url} target='_blank' rel='noreferrer'>{tr('chat.writerIR.openCloudDocument')}</a>}
                  </p>
                ))}
                {(historyKind === 'writer' || historyKind === 'markdown') && previousComparison}
                {!historyKind && (previousComparison ?? <SnapshotTextPreview snapshot={effectiveSelectedSnapshot} />)}
                {!effectiveSelectedVersion.selected && (
                  <button
                    className='workflow-slot__version-apply-btn'
                    disabled={rolling || readOnly}
                    onClick={() => handleRollback(effectiveSelectedVersion.revision)}
                    aria-label={tr('chat.slots.applyVersionAria', { version: entryVersionLabel(effectiveSelectedVersion) })}
                  >
                    {rolling ? tr('chat.slots.rollingBack') : tr('chat.slots.applyVersion', { version: entryVersionLabel(effectiveSelectedVersion) })}
                  </button>
                )}
              </div>
            ) : (
              <div className='workflow-slot__version-compare workflow-slot__version-compare--same'>
                <div className='workflow-slot__version-compare-hint'>{tr('chat.slots.selectVersionCompare')}</div>
              </div>
            )}
          </div>
        )}
      </div>
    </div>,
    document.body,
  ) : null;

  return (
    <div className='workflow-slot__version-wrap'>
      <button
        className={`workflow-slot__version-btn${hasDraftEntry && !triggerLabel ? ' workflow-slot__version-btn--draft' : ''}`}
        onClick={handleOpen}
        title={triggerLabel ?? (hasDraftEntry ? tr('chat.slots.draftCompareHint') : isWriterDraft ? historyTitle : tr('chat.slots.versionHistoryCount', { count: revisionCount }))}
        aria-label={triggerLabel ?? (hasDraftEntry ? tr('chat.slots.draft') : isWriterDraft ? historyTitle : tr('chat.slots.versionHistoryCount', { count: revisionCount }))}
        disabled={loading}
      >
        <span className='workflow-slot__version-count'>
          {triggerLabel ?? (hasDraftEntry
            ? tr('chat.slots.draft')
            : versionLabel(currentRevision ?? (revisionCount > 1 ? revisionCount : 1), currentVersionNumber))}
        </span>
      </button>
      {popoverContent && <ConfigProvider getPopupContainer={getHistoryPopupContainer}>{popoverContent}</ConfigProvider>}
      {!open && versionError && <span role='alert'>{versionError}</span>}
    </div>
  );
}

// --------------------------------------------------------------------------
// SlotImage with delete, version badge, reference button, drag handle
// --------------------------------------------------------------------------

interface SlotImageProps {
  slot: SlotRevision;
  cardMode?: boolean;
  sessionId?: string;
  slotId?: string;
  /** Number of revisions for this item — shown as version badge. */
  revisionCount?: number;
  isDraggable?: boolean;
  /** Called after delete or rollback so the parent can refresh. */
  onRefresh?: () => void;
  /** Called when the user clicks the reference (cite) button. */
  onReference?: (slot: SlotRevision) => void;
  readOnly?: boolean;
  hideMutationActions?: boolean;
}

export function SlotImage({
  slot,
  cardMode = false,
  sessionId,
  slotId,
  revisionCount,
  isDraggable,
  onRefresh,
  onReference,
  readOnly,
  hideMutationActions,
}: SlotImageProps) {
  const raw = slot.artifact_value;
  const { displayUrl: url, pending, hasSource, retry } = useSlotImageUrl(raw, slot.revision);
  const downloadEnabled = useContext(SlotDownloadContext);
  const alt: string = slot.caption ?? raw?.alt ?? '';
  const { deleteSlotItem, patchSlotCaption, patchSlotItemValue } = useWorkflowStore();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [captionEditing, setCaptionEditing] = useState(false);
  const [captionDraft, setCaptionDraft] = useState('');
  const [uploading, setUploading] = useState(false);
  const [previewVisible, setPreviewVisible] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    setPreviewVisible(false);
  }, [url]);

  // Reset editing state when a different slot item is mapped to this component instance
  // (e.g. after delete+reorder, the same React node may receive a new slot via props).
  const prevListIndexRef = useRef(slot.list_index);
  useEffect(() => {
    if (prevListIndexRef.current !== slot.list_index) {
      prevListIndexRef.current = slot.list_index;
      setCaptionEditing(false);
      setCaptionDraft('');
      setConfirmDelete(false);
    }
  }, [slot.list_index]);

  const handleUploadClick = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    fileInputRef.current?.click();
  }, []);

  const handleFileChange = useCallback(async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file || !sessionId || !slotId || slot.list_index === undefined) return;
    // Reset input so the same file can be re-selected later
    e.target.value = '';
    setUploading(true);
    try {
      const storedPath = await uploadFileInChunks(file);
      await patchSlotItemValue(
        sessionId,
        slotId,
        slot.list_index,
        { path: storedPath },
        'image',
        'checkpoint',
        slot.revision,
        slot.draft_version,
      );
      onRefresh?.();
    } catch {
      // upload failure — no-op, user can retry
    } finally {
      setUploading(false);
    }
  }, [onRefresh, patchSlotItemValue, sessionId, slot.draft_version, slot.list_index, slot.revision, slotId]);

  const handleDeleteClick = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    setConfirmDelete(true);
  }, []);

  const handleDeleteConfirm = useCallback(async (e: React.MouseEvent) => {
    e.stopPropagation();
    if (!sessionId || !slotId || slot.list_index === undefined) return;
    await deleteSlotItem(sessionId, slotId, slot.list_index);
    setConfirmDelete(false);
    onRefresh?.();
  }, [sessionId, slotId, slot.list_index, deleteSlotItem, onRefresh]);

  const handleDeleteCancel = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    setConfirmDelete(false);
  }, []);

  const handleReference = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    onReference?.(slot);
  }, [slot, onReference]);

  const handleCaptionEdit = useCallback(() => {
    setCaptionDraft(slot.caption ?? '');
    setCaptionEditing(true);
  }, [slot.caption]);

  const handleCaptionSave = useCallback(async () => {
    if (!sessionId || !slotId || slot.list_index === undefined) return;
    setCaptionEditing(false);
    await patchSlotCaption(sessionId, slotId, slot.list_index, captionDraft);
    onRefresh?.();
  }, [sessionId, slotId, slot.list_index, captionDraft, patchSlotCaption, onRefresh]);

  const handleCaptionKeyDown = useCallback((e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') handleCaptionSave();
    if (e.key === 'Escape') setCaptionEditing(false);
  }, [handleCaptionSave]);

  if (pending) {
    return <SlotPending type='image' cardMode={cardMode} />;
  }
  if (!hasSource || !url) {
    return (
      <div className='workflow-slot workflow-slot--image' role='status'>
        <span>图片加载失败</span>
        <button type='button' onClick={retry}>重试加载</button>
      </div>
    );
  }

  const hasActions = Boolean(sessionId && slotId && slot.list_index !== undefined) && !readOnly;
  const showMutationActions = hasActions && !hideMutationActions;
  const imagePreview = (
    <AntImage
      src={url}
      alt={alt}
      className={cardMode ? 'workflow-slot__image-card-img' : 'workflow-slot__image'}
      wrapperClassName='workflow-slot__image-preview'
      loading='lazy'
      preview={{ visible: previewVisible, onVisibleChange: setPreviewVisible }}
      role='button'
      tabIndex={0}
      aria-label={alt ? `${tr('chat.previewImage')}：${alt}` : tr('chat.previewImage')}
      onClick={(event: React.MouseEvent<HTMLElement>) => event.stopPropagation()}
      onKeyDown={(event: React.KeyboardEvent<HTMLElement>) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          event.stopPropagation();
          setPreviewVisible(true);
        }
      }}
    />
  );
  const downloadName = String(raw?.name ?? raw?.filename ?? 'workflow-image.png');
  const downloadUrl = url ? `${url}${url.includes('?') ? '&' : '?'}download=1` : '';
  const imageActions = (
    <>
      <ImageActionToolbar download={downloadEnabled && downloadUrl
        ? { href: downloadUrl, filename: downloadName, label: tr('chat.slots.download') }
        : undefined}>
        {showMutationActions && !confirmDelete && (
          <>
            <button type='button' onClick={handleUploadClick}
              disabled={uploading} aria-busy={uploading}
              title={tr('chat.slots.uploadAndSelect')} aria-label={tr('chat.slots.uploadAndSelect')}>
              {uploading ? <LoadingOutlined spin aria-hidden /> : <UploadOutlined aria-hidden />}
            </button>
            <button type='button' className='workflow-slot__delete-btn' onClick={handleDeleteClick}
              title={tr('chat.slots.deleteImage')} aria-label={tr('chat.slots.deleteImage')}>
              {defaultSvgIcons.delete_small}
            </button>
          </>
        )}
      </ImageActionToolbar>
      {showMutationActions && confirmDelete && (
        <span className='workflow-slot__delete-confirm workflow-slot__delete-confirm--overlay'>
          <span className='workflow-slot__delete-confirm-text'>{tr('chat.slots.confirmDeleteQuestion')}</span>
          <button
            className='workflow-slot__delete-confirm-yes'
            onClick={handleDeleteConfirm}
            aria-label={tr('chat.slots.confirmDelete')}
          >{tr('common.delete')}</button>
          <button
            className='workflow-slot__delete-confirm-no'
            onClick={handleDeleteCancel}
            aria-label={tr('chat.slots.cancelDelete')}
          >{tr('common.cancel')}</button>
        </span>
      )}
      {showMutationActions && (
        <input ref={fileInputRef} type='file' accept='image/*' style={{ display: 'none' }}
          onChange={handleFileChange} aria-hidden='true' />
      )}
    </>
  );

  const overlays = hasActions ? (
    <>
      {/* Version badge — bottom-left, always visible, overlaid on image */}
      {revisionCount !== undefined && revisionCount > 0 && (
        <div className='workflow-slot__version-overlay-badge'>
          <SlotVersionPopover
            sessionId={sessionId!}
            slotId={slotId!}
            listIndex={slot.list_index!}
            revisionCount={revisionCount}
            currentRevision={slot.revision}
            currentVersionNumber={slot.version_number}
            currentValue={slot.artifact_value}
            currentChangeSource={slot.change_source}
            contentType='image'
            onRollbackDone={onRefresh}
          />
        </div>
      )}

      {/* Reference button — bottom-right, shown on hover */}
      {onReference && (
        <button
          className='workflow-slot__ref-btn workflow-slot__ref-btn--overlay'
          onClick={handleReference}
          title={tr('chat.slots.referenceImage')}
          aria-label={tr('chat.slots.referenceImage')}
        >📎</button>
      )}

      {/* Drag handle — bottom-left edge, shown on hover */}
      {isDraggable && (
        <span className='workflow-slot__drag-handle workflow-slot__drag-handle--overlay' title={tr('chat.slots.dragToSort')} aria-hidden='true'>⠿</span>
      )}
    </>
  ) : null;

  if (cardMode) {
    return (
      <div className='workflow-slot workflow-slot--image-card-wrap'>
        <div className='workflow-slot workflow-slot--image-card'>
          {imagePreview}
          <ArtifactSourceButton value={raw} fileRecord overlay />
          {alt && <div className='workflow-slot__image-card-caption'>{alt}</div>}
          {overlays}
          {imageActions}
        </div>
        {hasActions && (
          <div className='workflow-slot__caption'>
            {captionEditing ? (
              <input
                className='workflow-slot__caption-input'
                value={captionDraft}
                onChange={(e) => setCaptionDraft(e.target.value)}
                onBlur={handleCaptionSave}
                onKeyDown={handleCaptionKeyDown}
                autoFocus
                aria-label={tr('chat.slots.editDescription')}
                placeholder={tr('chat.slots.addDescription')}
              />
            ) : (
              <span
                className='workflow-slot__caption-text'
                onClick={handleCaptionEdit}
                title={tr('chat.slots.clickToEditDescription')}
                role='button'
                tabIndex={0}
                onKeyDown={(e) => e.key === 'Enter' && handleCaptionEdit()}
              >
                {slot.caption || <span className='workflow-slot__caption-placeholder'>{tr('chat.slots.addDescription')}</span>}
              </span>
            )}
          </div>
        )}
      </div>
    );
  }
  return (
    <div className='workflow-slot workflow-slot--image'>
      {imagePreview}
      <ArtifactSourceButton value={raw} fileRecord overlay />
      {overlays}
      {imageActions}
      {hasActions && (
        <div className='workflow-slot__caption'>
          {captionEditing ? (
            <input
              className='workflow-slot__caption-input'
              value={captionDraft}
              onChange={(e) => setCaptionDraft(e.target.value)}
              onBlur={handleCaptionSave}
              onKeyDown={handleCaptionKeyDown}
              autoFocus
              aria-label={tr('chat.slots.editDescription')}
              placeholder={tr('chat.slots.addDescription')}
            />
          ) : (
            <span
              className='workflow-slot__caption-text'
              onClick={handleCaptionEdit}
              title={tr('chat.slots.clickToEditDescription')}
              role='button'
              tabIndex={0}
              onKeyDown={(e) => e.key === 'Enter' && handleCaptionEdit()}
            >
              {slot.caption || <span className='workflow-slot__caption-placeholder'>{tr('chat.slots.addDescription')}</span>}
            </span>
          )}
        </div>
      )}
    </div>
  );
}

// --------------------------------------------------------------------------
// SlotText with inline editing, draft store, and version badge
// --------------------------------------------------------------------------

// The outline keeps the registered name, while Core stores the image under a hashed path.
function pptMaterialResolver(slots: SlotRevision[]): MarkdownImageResolver {
  const sources = new Map<string, string>();
  for (const slot of slots) {
    if (!slot.selected || slot.slot_id !== 'material_images') continue;
    const value = slot.artifact_value;
    const source = value?.url || value?.path;
    if (typeof source !== 'string') continue;
    const file = basenameFromPath(typeof value.path === 'string' ? value.path : source);
    const original = value.filename || file.replace(/-(?:[a-f0-9]{16}|[a-f0-9]{24})(?=\.[^.]+$)/i, '');
    for (const name of [file, original]) {
      // Ambiguous names must not silently select a different figure.
      sources.set(name, sources.has(name) && sources.get(name) !== source ? '' : source);
    }
  }
  return (url) => {
    const local = !/^(?:[a-z]+:|\/\/)/i.test(url);
    const name = basenameFromPath(url.replace(/\\/g, '/'));
    // List inputs are materialized as 0001_<filename> in the step workspace.
    const source = sources.get(name) ?? sources.get(name.replace(/^\d{4}_/, ''));
    return resolveMarkdownImageUrlAsync((local && source) || url);
  };
}

interface SlotTextProps {
  resolveImageUrl?: MarkdownImageResolver;
  slot: SlotRevision;
  widget?: SlotWidgetConfig;
  sessionId?: string;
  slotId?: string;
  revisionCount?: number;
  onRefresh?: () => void;
  readOnly?: boolean;
}

interface SlotTextEditViewport {
  height: number;
  selectionStart: number;
  scrollContainer: HTMLElement | null;
  scrollTop: number;
}

function nearestRawTextOffset(
  rawText: string,
  renderedText: string,
  renderedOffset: number,
  fallbackRatio: number,
): number {
  const fallbackOffset = Math.round(rawText.length * fallbackRatio);
  if (!renderedText) return fallbackOffset;

  const boundedOffset = Math.max(0, Math.min(renderedOffset, renderedText.length));
  let bestOffset = -1;
  let bestDistance = Number.POSITIVE_INFINITY;
  let matchIndex = rawText.indexOf(renderedText);
  while (matchIndex >= 0) {
    const candidate = matchIndex + boundedOffset;
    const distance = Math.abs(candidate - fallbackOffset);
    if (distance < bestDistance) {
      bestOffset = candidate;
      bestDistance = distance;
    }
    matchIndex = rawText.indexOf(renderedText, matchIndex + 1);
  }
  return bestOffset >= 0 ? bestOffset : fallbackOffset;
}

function rawTextOffsetAtPoint(
  root: HTMLElement,
  rawText: string,
  clientX: number,
  clientY: number,
  fallbackRatio: number,
): number {
  const ownerDocument = root.ownerDocument as Document & {
    caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null;
    caretRangeFromPoint?: (x: number, y: number) => Range | null;
  };
  const caretPosition = ownerDocument.caretPositionFromPoint?.(clientX, clientY);
  const caretRange = caretPosition ? null : ownerDocument.caretRangeFromPoint?.(clientX, clientY);
  const offsetNode = caretPosition?.offsetNode ?? caretRange?.startContainer;
  const offset = caretPosition?.offset ?? caretRange?.startOffset ?? 0;
  if (!offsetNode || offsetNode.nodeType !== Node.TEXT_NODE || !root.contains(offsetNode)) {
    return Math.round(rawText.length * fallbackRatio);
  }
  return nearestRawTextOffset(rawText, offsetNode.textContent ?? '', offset, fallbackRatio);
}

export function SlotText({ resolveImageUrl, slot, widget, sessionId, slotId, revisionCount, onRefresh, readOnly }: SlotTextProps) {
  const raw = slot.artifact_value;
  const pageEdit = useContext(PptPageEditContext);
  const updateNotes = slotId === 'preview_notes' ? pageEdit?.update : undefined;
  const isJsonBlock = widget?.widgetType === 'json-block';
  const { patchSlotCaption, patchSlotItemValue } = useWorkflowStore();
  const { setEditing: notifyEditing } = useContext(SlotEditingContext);
  const editingKey = `${sessionId}:${slotId}:${slot.list_index ?? -1}`;
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const [offloadedText, setOffloadedText] = useState<string | null>(null);
  const [offloadLoading, setOffloadLoading] = useState(false);
  // hasPendingDraft: reactive flag to show/hide the "draft" badge.
  const [hasPendingDraft, setHasPendingDraft] = useState(() => {
    if (!sessionId || !slotId) return false;
    const saved = draftStore.getLocalDraft(sessionId, slotId, slot.list_index ?? 0);
    return saved?.text !== undefined;
  });
  // Caption inline editing state.
  const [captionEditing, setCaptionEditing] = useState(false);
  const [captionDraft, setCaptionDraft] = useState('');
  const [localRevision, setLocalRevision] = useState(slot.revision);
  const [localDraftVersion, setLocalDraftVersion] = useState(slot.draft_version);
  const [currentValue, setCurrentValue] = useState(raw);
  const [rewriteSelection, setRewriteSelection] = useState<ArtifactRewriteSelection | null>(null);
  const [rewritePreview, setRewritePreview] = useState<{
    selection: ArtifactRewriteSelection;
    preview: RewriteSelectionPreview;
  } | null>(null);
  // Flag to skip onBlur save when user presses Escape.
  const cancelledRef = useRef(false);
  const textEditorRef = useRef<HTMLTextAreaElement>(null);
  const editViewportRef = useRef<SlotTextEditViewport | null>(null);

  useEffect(
    () => () => notifyEditing(editingKey, false),
    [editingKey, notifyEditing],
  );

  // Detect large-content offload: {"type":"text"|"json","path":"...","size":N}
  const isOffloaded = raw && typeof raw === 'object' && raw.path && (raw.type === 'text' || raw.type === 'json');

  // Fetch offloaded file content on mount (or when path changes).
  useEffect(() => {
    if (!isOffloaded) return;
    let cancelled = false;
    setOffloadLoading(true);

    const pathForSign = String(raw?.path ?? raw?.url ?? '').trim();
    const apiUrlRaw = raw?.url ? String(raw.url).trim() : '';

    async function loadOffloadedText(): Promise<string> {
      const apiUrl = apiUrlRaw ? resolveCoreAssetUrl(apiUrlRaw) : '';
      const fetchUrl = apiUrl && !isExpiredSignedUrl(apiUrl)
        ? apiUrl
        : await resolveMarkdownImageUrlAsync(pathForSign);
      const response = await fetch(fetchUrl);
      if (!response.ok) {
        throw new Error(localizeErrorCode('2000509'));
      }
      const text = await response.text();
      if (isSpaFallbackHtml(text)) {
        throw new Error('invalid artifact content');
      }
      return text;
    }

    loadOffloadedText()
      .then((t) => {
        if (!cancelled) setOffloadedText(t);
      })
      .catch(() => {
        if (!cancelled) setOffloadedText(localizeErrorCode('2000509'));
      })
      .finally(() => {
        if (!cancelled) setOffloadLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [isOffloaded, raw?.path, raw?.url]);

  const canEdit = Boolean(sessionId && slotId) && !readOnly;
  const isPptPrompt = widget?.widgetType === 'ppt-prompt';
  const canEditMarkdown = canEdit
    && (widget?.widgetType === 'text-markdown' || isPptPrompt);
  const showMarkdownEditor = canEditMarkdown || isPptPrompt;
  // For single slots, list_index is undefined from the backend; use 0 as the canonical index
  // for localStorage keys (front-end only convention).
  const effectiveListIndex = slot.list_index ?? 0;
  // For API calls, single slots must use -1 so the backend queries list_index IS NULL.
  const apiListIndex = slot.list_index ?? -1;

  useEffect(() => {
    setLocalRevision(slot.revision);
    setLocalDraftVersion(slot.draft_version);
    setCurrentValue(raw);
  }, [raw, slot.draft_version, slot.revision]);

  let text = '';
  if (isOffloaded) {
    text = offloadedText ?? '';
  } else if (raw?.text !== undefined) {
    text = String(raw.text);
  } else if (raw?.data !== undefined) {
    text = typeof raw.data === 'string' ? raw.data : JSON.stringify(raw.data, null, 2);
  } else if (raw !== undefined && raw !== null) {
    text = JSON.stringify(raw);
  }

  const showPending =
    (isOffloaded && offloadLoading) ||
    (!isOffloaded && (raw === undefined || raw === null));

  // On mount: restore localStorage draft only if it differs from the current artifact text.
  // Also restart the 60s flush timer so the draft doesn't stay in localStorage forever.
  useEffect(() => {
    if (!canEdit || !sessionId || !slotId || showPending) return;
    const saved = draftStore.getLocalDraft(sessionId, slotId, effectiveListIndex);
    if (saved?.text !== undefined && String(saved.text) !== text) {
      setDraft(String(saved.text));
      setHasPendingDraft(true);
      // Re-register with draftStore to restart the 60s flush timer lost on page reload.
      draftStore.setDraft(
        sessionId, slotId, effectiveListIndex, saved, apiListIndex,
        localRevision, localDraftVersion,
      );
    } else if (saved?.text !== undefined) {
      draftStore.cancelDraft(sessionId, slotId, effectiveListIndex);
      setHasPendingDraft(false);
    }
  // Run only on mount (stable deps).
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleEdit = (
    source?: HTMLElement,
    pointer?: { clientX: number; clientY: number },
  ) => {
    const saved = (sessionId && slotId)
      ? draftStore.getLocalDraft(sessionId, slotId, effectiveListIndex)
      : null;
    const savedText = saved?.text !== undefined ? String(saved.text) : undefined;
    const nextDraft = savedText !== undefined && savedText !== text ? savedText : text;
    if (source) {
      const contentRect = source.getBoundingClientRect();
      const slotElement = source.closest<HTMLElement>('.workflow-slot--text');
      const slotRect = slotElement?.getBoundingClientRect();
      const layoutRect = slotRect && slotRect.height > 0 ? slotRect : contentRect;
      const pointerRatio = pointer && contentRect.height > 0
        ? Math.max(0, Math.min(1, (pointer.clientY - contentRect.top) / contentRect.height))
        : 0;
      const scrollContainer = source.closest<HTMLElement>(
        '.workflow-panel__tab-content, .workflow-panel__auto-grid, .composite-grid',
      );
      editViewportRef.current = {
        height: layoutRect.height,
        selectionStart: pointer
          ? rawTextOffsetAtPoint(
            source,
            nextDraft,
            pointer.clientX,
            pointer.clientY,
            pointerRatio,
          )
          : 0,
        scrollContainer,
        scrollTop: scrollContainer?.scrollTop ?? 0,
      };
    } else {
      editViewportRef.current = null;
    }
    setDraft(nextDraft);
    setEditing(true);
    notifyEditing(editingKey, true);
  };

  const handleChange = (e: React.ChangeEvent<HTMLTextAreaElement>) => {
    const val = e.target.value;
    const minimumHeight = editViewportRef.current?.height ?? 0;
    e.target.style.height = 'auto';
    e.target.style.height = `${Math.max(minimumHeight, e.target.scrollHeight)}px`;
    setDraft(val);
    if (sessionId && slotId) {
      const draftPayload: Record<string, unknown> = { text: val };
      if (isOffloaded) {
        draftPayload._isOffloaded = true;
        draftPayload._originalFilename = (raw as any)?.path
          ? (raw as any).path.split('/').pop() ?? 'artifact.txt'
          : 'artifact.txt';
      }
      draftStore.setDraft(
        sessionId, slotId, effectiveListIndex, draftPayload, apiListIndex,
        localRevision, localDraftVersion,
      );
    }
  };

  const handleSave = () => {
    if (cancelledRef.current) {
      cancelledRef.current = false;
      return;
    }
    if (sessionId && slotId) {
      if (draft !== text) {
        const draftPayload: Record<string, unknown> = { text: draft };
        if (isOffloaded) {
          draftPayload._isOffloaded = true;
          draftPayload._originalFilename = (raw as any)?.path
            ? (raw as any).path.split('/').pop() ?? 'artifact.txt'
            : 'artifact.txt';
        }
        draftStore.setDraft(
          sessionId, slotId, effectiveListIndex, draftPayload, apiListIndex,
          localRevision, localDraftVersion,
        );
        setHasPendingDraft(true);
      } else {
        draftStore.cancelDraft(sessionId, slotId, effectiveListIndex);
        setHasPendingDraft(false);
      }
    }
    setEditing(false);
    notifyEditing(editingKey, false);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 's') {
      e.preventDefault();
      handleSave();
    }
    if (e.key === 'Escape') {
      handleCancel();
    }
  };

  const handleCancel = () => {
    cancelledRef.current = true;
    if (sessionId && slotId) {
      draftStore.cancelDraft(sessionId, slotId, effectiveListIndex);
      setHasPendingDraft(false);
    }
    setEditing(false);
    notifyEditing(editingKey, false);
  };

  // Caption helpers.
  const handleCaptionEdit = () => {
    setCaptionDraft(slot.caption ?? '');
    setCaptionEditing(true);
  };

  const handleCaptionSave = async () => {
    if (!sessionId || !slotId) return;
    setCaptionEditing(false);
    await patchSlotCaption(sessionId, slotId, effectiveListIndex, captionDraft);
    onRefresh?.();
  };

  const handleCaptionKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') handleCaptionSave();
    if (e.key === 'Escape') setCaptionEditing(false);
  };

  // Determine display text: prefer draft if user is not editing (shows unsaved draft).
  const displayText = (() => {
    if (editing) return draft;
    if (sessionId && slotId) {
      const saved = draftStore.getLocalDraft(sessionId, slotId, effectiveListIndex);
      if (saved?.text !== undefined) return String(saved.text);
    }
    return text;
  })();

  useDocumentCopy({
    enabled: !showPending && !isJsonBlock && widget?.widgetType === 'text-markdown',
    editingKey: `${editingKey}:markdown`, sessionId, slotId, listIndex: apiListIndex,
    revision: localRevision, draftVersion: localDraftVersion, document: displayText,
  });

  // Compute the pending draft text for the version badge: non-null only when there
  // is a local draft that differs from the committed artifact text.
  const pendingDraftText = (() => {
    if (!hasPendingDraft || !canEdit || !sessionId || !slotId) return undefined;
    const saved = draftStore.getLocalDraft(sessionId, slotId, effectiveListIndex);
    if (saved?.text !== undefined && String(saved.text) !== text) return String(saved.text);
    return undefined;
  })();

  const reportPageNotes = useCallback((markdown: string, dirty?: boolean) => {
    if (dirty !== undefined) updateNotes?.('notes', dirty ? markdown : displayText, displayText);
  }, [updateNotes, displayText]);

  const saveMarkdown = useCallback(async (
    markdown: string,
    baseRevision: number,
    mode: MarkdownSaveMode = 'draft',
  ) => {
    if (!sessionId || !slotId || readOnly) {
      throw new Error(tr('chat.writerMarkdown.saveFailed'));
    }

    if (updateNotes && pageEdit) {
      updateNotes('notes', markdown, displayText);
      if (!await pageEdit.save()) throw new Error(tr('chat.writerMarkdown.saveFailed'));
      return { markdown };
    }
    let nextValue: Record<string, unknown>;
    if (isOffloaded) {
      const file = await uploadMarkdownArtifact(markdown, raw.path);
      nextValue = { ...raw, ...file, type: 'text' };
      delete nextValue.url;
    } else if (raw && typeof raw === 'object' && raw.data !== undefined && raw.text === undefined) {
      nextValue = { ...raw, data: markdown };
    } else {
      nextValue = {
        ...(raw && typeof raw === 'object' ? raw : {}),
        text: markdown,
      };
    }

    const revision = await patchSlotItemValue(
      sessionId,
      slotId,
      apiListIndex,
      nextValue,
      'text',
      mode,
      baseRevision,
      localDraftVersion,
    );
    draftStore.cancelDraft(sessionId, slotId, effectiveListIndex);
    setHasPendingDraft(false);
    setCurrentValue(nextValue);
    if (typeof revision === 'number' && revision > 0) setLocalRevision(revision);
    return { markdown, revision };
  }, [apiListIndex, displayText, pageEdit, updateNotes, effectiveListIndex, isOffloaded, localDraftVersion, patchSlotItemValue, raw, readOnly, sessionId, slotId]);

  const canRewriteMarkdown = canEditMarkdown
    && localRevision > 0
    && rewriteSelection === null
    && rewritePreview === null;

  const openMarkdownRewrite = useCallback((selection: MarkdownSelection) => {
    if (!canRewriteMarkdown || !selection.text.trim()) return;
    setRewriteSelection({
      type: 'markdown',
      selected_text: selection.text.trim(),
      selectedText: selection.text.trim(),
      anchor: selection.anchor,
      paragraph: selection.paragraph,
      startOffset: selection.startOffset,
      sourceRange: selection.sourceRange,
    });
  }, [canRewriteMarkdown]);

  const handleRewritePreview = useCallback((preview: RewriteSelectionPreview) => {
    if (!rewriteSelection?.paragraph) return;
    setRewritePreview({ selection: rewriteSelection, preview });
  }, [rewriteSelection]);

  const handleRewriteApplied = useCallback((revision?: number, draftVersion?: number) => {
    if (typeof revision === 'number' && revision > 0) setLocalRevision(revision);
    if (typeof draftVersion === 'number') setLocalDraftVersion(draftVersion);
    setRewriteSelection(null);
    setRewritePreview(null);
    onRefresh?.();
  }, [onRefresh]);

  const handleRollbackDone = useCallback((revision?: number) => {
    if (typeof revision === 'number' && revision > 0) setLocalRevision(revision);
    onRefresh?.();
  }, [onRefresh]);

  useLayoutEffect(() => {
    if (!editing) return;
    const editor = textEditorRef.current;
    if (!editor) return;

    const viewport = editViewportRef.current;
    if (viewport) {
      editor.style.height = 'auto';
      editor.style.height = `${Math.max(viewport.height, editor.scrollHeight)}px`;
    }
    const selectionStart = Math.min(viewport?.selectionStart ?? 0, editor.value.length);
    editor.focus({ preventScroll: true });
    editor.setSelectionRange(selectionStart, selectionStart);
    if (viewport) {
      const selectionRatio = selectionStart / Math.max(editor.value.length, 1);
      editor.scrollTop = Math.max(
        0,
        selectionRatio * editor.scrollHeight - editor.clientHeight / 2,
      );
      if (viewport.scrollContainer) {
        viewport.scrollContainer.scrollTop = viewport.scrollTop;
      }
    }
  }, [editing]);

  if (showPending) {
    return <SlotPending type='text' />;
  }

  const textDisplayProps = {
    onClick: canEdit ? (e: React.MouseEvent<HTMLElement>) => handleEdit(
      e.currentTarget,
      { clientX: e.clientX, clientY: e.clientY },
    ) : undefined,
    title: canEdit ? tr('chat.slots.clickToEdit') : undefined,
    role: canEdit ? 'button' as const : undefined,
    tabIndex: canEdit ? 0 : undefined,
    onKeyDown: canEdit ? (e: React.KeyboardEvent<HTMLElement>) => {
      if (e.key === 'Enter') handleEdit(e.currentTarget);
    } : undefined,
    style: typeof widget?.maxHeight === 'number'
      ? { '--workflow-text-max-height': `${widget.maxHeight}px` } as React.CSSProperties
      : undefined,
  };

  const textMeta = (
    <div className='workflow-slot__text-meta'>
      {!showMarkdownEditor && <ArtifactSourceButton value={editing || hasPendingDraft ? displayText : isOffloaded ? offloadedText : currentValue?.text ?? currentValue?.data ?? currentValue} />}
      {!updateNotes && revisionCount !== undefined && revisionCount > 0 && sessionId && slotId && (
        <SlotVersionPopover
          sessionId={sessionId}
          slotId={slotId}
          listIndex={apiListIndex}
          draftListIndex={effectiveListIndex}
          editingKey={canEditMarkdown ? `${editingKey}:markdown` : undefined}
          previewKind={isPptPrompt || widget?.widgetType === 'text-markdown' ? 'markdown' : undefined}
          revisionCount={revisionCount}
          currentRevision={canEditMarkdown ? localRevision : slot.revision}
          currentVersionNumber={slot.version_number}
          currentValue={canEditMarkdown ? currentValue : slot.artifact_value}
          currentChangeSource={slot.change_source}
          contentType='text'
          onRollbackDone={canEditMarkdown ? handleRollbackDone : onRefresh}
          draftText={pendingDraftText}
          onDiscardDraft={pendingDraftText !== undefined ? () => {
            draftStore.cancelDraft(sessionId, slotId, effectiveListIndex);
            setHasPendingDraft(false);
          } : undefined}
        />
      )}
    </div>
  );

  const captionControl = canEdit ? (
    <div className='workflow-slot__caption'>
      {captionEditing ? (
        <input
          className='workflow-slot__caption-input'
          value={captionDraft}
          onChange={(e) => setCaptionDraft(e.target.value)}
          onBlur={handleCaptionSave}
          onKeyDown={handleCaptionKeyDown}
          autoFocus
          aria-label={tr('chat.slots.editDescription')}
          placeholder={tr('chat.slots.addDescription')}
        />
      ) : (
        <span
          className='workflow-slot__caption-text'
          onClick={handleCaptionEdit}
          title={tr('chat.slots.clickToEditDescription')}
          role='button'
          tabIndex={0}
          onKeyDown={(e) => e.key === 'Enter' && handleCaptionEdit()}
        >
          {slot.caption || <span className='workflow-slot__caption-placeholder'>{tr('chat.slots.addDescription')}</span>}
        </span>
      )}
    </div>
  ) : null;

  return (
    <div className={`workflow-slot workflow-slot--text${isJsonBlock ? ' workflow-slot--json-block' : ''}${showMarkdownEditor ? ' workflow-slot--markdown-document' : ''}`}>
      {showMarkdownEditor ? (
        <>
          <MarkdownArtifactEditor
            key={isPptPrompt ? editingKey : updateNotes ? slot.revision : undefined}
            pageManaged={Boolean(updateNotes)}
            onContentChange={updateNotes ? reportPageNotes : undefined}
            markdown={displayText}
            resolveImageUrl={resolveImageUrl}
            writerCheckpoints={isWriterWriteBackSlot(slotId)}
            initialWorkingDraft={slot.change_source === 'human' && isWriterWriteBackSlot(slotId)}
            contentKind={isPptPrompt ? 'prompt' : 'document'}
            readOnly={!canEditMarkdown}
            sourceRevision={localRevision}
            maxHeight={widget?.maxHeight}
            editingKey={`${editingKey}:markdown`}
            onSave={saveMarkdown}
            onRefresh={onRefresh}
            onRewriteSelection={rewriteSelection || rewritePreview ? undefined : openMarkdownRewrite}
            rewriteUnavailableReason={rewriteSelection || rewritePreview || canRewriteMarkdown
              ? undefined
              : tr('chat.artifactRewrite.revisionUnavailable')}
            rewriteDialogOpen={rewriteSelection !== null}
            rewritePreview={rewritePreview?.selection.paragraph ? {
              paragraph: rewritePreview.selection.paragraph,
              startOffset: rewritePreview.selection.startOffset,
              sessionId: sessionId ?? '',
              slotId: slotId ?? '',
              listIndex: apiListIndex,
              preview: rewritePreview.preview,
            } : null}
            onRewritePreviewApplied={handleRewriteApplied}
            onRewritePreviewRejected={() => setRewritePreview(null)}
          />
          {textMeta}
          {captionControl}
        </>
      ) : editing && canEdit ? (
        <textarea
          ref={textEditorRef}
          className='workflow-slot__text-editor'
          value={draft}
          onChange={handleChange}
          onKeyDown={handleKeyDown}
          onBlur={handleSave}
          rows={6}
          style={editViewportRef.current?.height
            ? { minHeight: editViewportRef.current.height, height: editViewportRef.current.height }
            : undefined}
          aria-label={tr('chat.slots.editText')}
        />
      ) : (
        <>
          {widget?.widgetType === 'text-markdown' ? (
            <div
              className={`workflow-slot__text workflow-slot__text--markdown${canEdit ? ' workflow-slot__text--editable' : ''}`}
              {...textDisplayProps}
            >
              <MarkdownViewer resolveImageUrl={resolveImageUrl}>{displayText}</MarkdownViewer>
            </div>
          ) : (
            <p
              className={`workflow-slot__text${canEdit ? ' workflow-slot__text--editable' : ''}`}
              {...textDisplayProps}
            >{displayText}</p>
          )}
          {textMeta}
          {captionControl}
        </>
      )}
      <ArtifactRewriteDialog
        open={rewriteSelection !== null}
        sessionId={sessionId ?? ''}
        slotId={slotId ?? ''}
        listIndex={apiListIndex}
        baseRevision={localRevision}
        baseDraftVersion={localDraftVersion}
        selection={rewriteSelection}
        onClose={() => setRewriteSelection(null)}
        onApplied={handleRewriteApplied}
        onPreviewReady={handleRewritePreview}
      />
    </div>
  );
}

// --------------------------------------------------------------------------
// getFileIcon — maps filename extension to an emoji icon
// --------------------------------------------------------------------------

function getFileIcon(filename: string): string {
  const ext = filename.split('.').pop()?.toLowerCase() ?? '';
  if (ext === 'pdf') return '📕';
  if (ext === 'doc' || ext === 'docx') return '📝';
  if (ext === 'xls' || ext === 'xlsx') return '📊';
  if (ext === 'ppt' || ext === 'pptx') return '📑';
  if (ext === 'txt' || ext === 'md') return '📄';
  if (ext === 'json' || ext === 'lmd' || ext === 'csv') return '📋';
  if (ext === 'zip' || ext === 'tar' || ext === 'gz' || ext === 'rar') return '🗜️';
  if (ext === 'jpg' || ext === 'jpeg' || ext === 'png' || ext === 'gif' || ext === 'webp') return '🖼️';
  return '📎';
}

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

interface SlotFileProps {
  slot: SlotRevision;
  sessionId?: string;
  slotId?: string;
  /** Number of revisions for this item — shown as version badge. */
  revisionCount?: number;
  onRefresh?: () => void;
  readOnly?: boolean;
}

function isJsonArtifactFile(slot: SlotRevision): boolean {
  const raw = slot.artifact_value;
  const name = String(raw?.filename ?? raw?.name ?? '').toLowerCase();
  const path = String(raw?.url ?? raw?.path ?? '').toLowerCase();
  return name.endsWith('.json') || path.endsWith('.json');
}

function isWriterIrArtifactFile(slot: SlotRevision): boolean {
  const raw = slot.artifact_value;
  if (raw?.document_format === 'writer_ir' || raw?.document_format === 'lmd') return true;
  return [
    raw?.filename,
    raw?.name,
    raw?.path,
    raw?.url,
  ].some(isWriterIrSource);
}

function isMarkdownArtifactFile(slot: SlotRevision): boolean {
  const raw = slot.artifact_value;
  if (raw?.document_format === 'markdown') return true;
  const name = String(raw?.filename ?? raw?.name ?? '').toLowerCase();
  const path = String(raw?.url ?? raw?.path ?? '').toLowerCase();
  return name.endsWith('.md')
    || name.endsWith('.markdown')
    || path.endsWith('.md')
    || path.endsWith('.markdown');
}

function isOffloadedArtifactReference(raw: Record<string, unknown>): boolean {
  const hasPath = Boolean(String(raw.path ?? raw.url ?? '').trim());
  return hasPath && (raw.type === 'text' || raw.type === 'json');
}

function getInlineStructuredArtifactPayload(slot: SlotRevision): unknown | null {
  const raw = slot.artifact_value;
  if (!raw || typeof raw !== 'object') return null;
  const record = raw as Record<string, unknown>;

  if (isOffloadedArtifactReference(record)) {
    return null;
  }

  if (isWriterDocument(record)) {
    return record;
  }

  if (record.data !== undefined) {
    const payload = unwrapArtifactPayload(raw);
    if (payload !== null && payload !== undefined && typeof payload === 'object') {
      return payload;
    }
    if (typeof payload === 'string') {
      try {
        return JSON.parse(payload);
      } catch {
        return null;
      }
    }
  }

  if (slot.content_type === 'json' && record.text === undefined) {
    return unwrapArtifactPayload(raw);
  }

  return null;
}

function replaceStructuredArtifactPayload(
  source: unknown,
  document: WriterDocument,
): unknown {
  if (isWriterDocument(source)) return document;
  if (
    source
    && typeof source === 'object'
    && !Array.isArray(source)
    && Object.prototype.hasOwnProperty.call(source, 'data')
  ) {
    return { ...(source as Record<string, unknown>), data: document };
  }
  return document;
}

/** True when the document has a cloud provider target (uri or document_id). */
function hasProviderTarget(document?: WriterDocument | null): boolean {
  const binding = document?.provider_binding;
  if (!binding) return false;

  return (
    (typeof binding.uri === 'string' && binding.uri.trim() !== '')
    || (
      typeof binding.document_id === 'string'
      && binding.document_id.trim() !== ''
    )
  );
}

function ensureWriterIrFilename(name: string): string {
  const trimmed = name.trim() || 'writer-document.lmd';
  if (trimmed.toLowerCase().endsWith('.lmd')) return trimmed;
  if (trimmed.toLowerCase().endsWith('_ir.json')) {
    return `${trimmed.slice(0, -5)}.lmd`;
  }
  return `${trimmed.replace(/\.json$/i, '')}.lmd`;
}

async function syncWriterDocumentSlot(
  sessionId: string,
  slotId: string,
  listIndex: number,
  sourceRevision: string | number | undefined,
  sourceDraftVersion: number | undefined,
  sourceDocument: WriterDocument,
  revisedDocument: WriterDocument,
  mode: WriterIRSaveMode = 'checkpoint',
): Promise<WriterIRSaveResult> {
  if (typeof sourceRevision !== 'number' || sourceRevision <= 0) {
    throw new Error(tr('chat.writerIR.saveFailed'));
  }
  const response = await WorkflowSessionApi().syncWriterDocument(
    sessionId,
    slotId,
    listIndex,
    {
      base_revision: sourceRevision,
      ...(sourceDraftVersion !== undefined ? { base_draft_version: sourceDraftVersion } : {}),
      source_document: normalizeWriterDocumentForSync(sourceDocument),
      revised_document: normalizeWriterDocumentForSync(revisedDocument),
      mode,
    },
    { silentError: true } as never,
  );
  const result = response?.data?.data;
  if (
    response?.data?.code !== 0
    || !result
    || (result.status !== 'synced' && result.status !== 'no_change')
    || typeof result.revision !== 'number'
    || result.revision <= 0
    || typeof result.draft_version !== 'number'
    || result.provider_synced !== true
    || (result.status === 'synced' && result.artifact_saved !== true)
    || (result.status === 'no_change' && result.artifact_saved !== false)
    || result.patch_result?.success !== true
    || !isWriterDocument(result.document)
  ) {
    throw new Error(tr('chat.writerIR.saveFailed'));
  }
  return {
    document: restoreWriterInternalReferenceDisplayText(result.document),
    sourceRevision: result.revision,
    draftVersion: result.draft_version,
  };
}

function writerMarkdownFilename(name: string, title = ''): string {
  return writerDownloadFilename(title, 'md', name);
}

function writerLmdFilename(name: string, title = ''): string {
  return writerDownloadFilename(title, 'lmd', name);
}

function writerLatexFilename(name: string, title = ''): string {
  return writerDownloadFilename(title, 'tex', name);
}

function shouldRenderInlineStructuredContent(
  slot: SlotRevision,
  expectedType?: 'image' | 'file' | 'text',
): boolean {
  const payload = getInlineStructuredArtifactPayload(slot);
  if (payload === null) return false;
  if (isWriterDocument(payload)) {
    return expectedType !== 'image';
  }
  return expectedType === 'text';
}

function shouldRenderJsonFileAsContent(
  slot: SlotRevision,
  expectedType?: 'image' | 'file' | 'text',
): boolean {
  const raw = slot.artifact_value;
  if (!raw || typeof raw !== 'object') return false;
  if (isWriterIrArtifactFile(slot)) return true;
  const declaredJson = slot.content_type === 'json' || raw.type === 'json';
  if (expectedType !== 'text' && !declaredJson) return false;
  if (isJsonArtifactFile(slot)) return true;
  const hasPath = Boolean(String(raw.path ?? raw.url ?? '').trim());
  return hasPath && declaredJson;
}

function shouldRenderMarkdownFileAsContent(
  slot: SlotRevision,
  expectedType?: 'image' | 'file' | 'text',
): boolean {
  return expectedType === 'file' && isMarkdownArtifactFile(slot);
}

interface SlotJsonFileProps {
  slot: SlotRevision;
  sessionId?: string;
  slotId?: string;
  revisionCount?: number;
  onRefresh?: () => void;
  readOnly?: boolean;
}

function isWriterWriteBackSlot(
  slotId?: string,
): slotId is 'flat_draft_document' | 'draft_document' {
  return slotId === 'flat_draft_document' || slotId === 'draft_document';
}

function showWriterLocalPath(localPath: string) {
  Modal.info({
    title: tr('chat.writerIR.openCloudDocument'),
    content: <div style={{ overflowWrap: 'anywhere' }}>{localPath}</div>,
  });
}

function WriterWriteBackSummary({
  slot,
  revision,
  currentChangeSource = slot.change_source,
}: {
  slot: SlotRevision;
  revision: number;
  currentChangeSource?: SlotRevision['change_source'];
}) {
  if (!isWriterWriteBackSlot(slot.slot_id) || !Number.isFinite(revision) || revision <= 0) {
    return null;
  }

  const isWorkingDraft = currentChangeSource === 'human';
  const state = isWorkingDraft && slot.write_back_state === 'synced_clean'
    ? (typeof slot.last_synced_version === 'number' ? 'synced_dirty' : 'initial_delivery')
    : (slot.write_back_state ?? 'blocked');
  const visibleVersion = slot.version_number ?? revision;
  const stateKey = {
    blocked: 'chat.writerIR.writeBackBlocked',
    initial_delivery: 'chat.writerIR.initialDelivery',
    synced_clean: 'chat.writerIR.syncedClean',
    synced_dirty: 'chat.writerIR.syncedDirty',
  }[state] ?? 'chat.writerIR.writeBackBlocked';

  return (
    <div className={`workflow-slot__writer-writeback-summary workflow-slot__writer-writeback-summary--${state}`} role='status' aria-live='polite'>
      <span>{isWorkingDraft
        ? tr('chat.slots.draft')
        : tr('chat.writerIR.localVersion', { version: visibleVersion })}</span>
      {typeof slot.last_synced_version === 'number' && (
        <span>{tr('chat.writerIR.syncedToVersion', { version: slot.last_synced_version })}</span>
      )}
      <span>{tr(stateKey)}</span>
      {slot.write_back_url && (
        <ExternalLink href={slot.write_back_url} target='_blank' rel='noreferrer'>
          {tr('chat.writerIR.openCloudDocument')}
        </ExternalLink>
      )}
      {!slot.write_back_url && slot.write_back_local_path && (
        <a
          href='#'
          onClick={(event) => {
            event.preventDefault();
            showWriterLocalPath(slot.write_back_local_path!);
          }}
        >
          {tr('chat.writerIR.openCloudDocument')}
        </a>
      )}
    </div>
  );
}

function isWriterWriteBackDisabled(
  slot: SlotRevision,
  canWriteBack: boolean,
  revision: number,
  locallyEditing = false,
): boolean {
  if (!canWriteBack) return true;
  if (slot.write_back_state !== 'synced_clean') return false;

  // A local save can advance the displayed revision before the next session
  // projection refresh updates write_back_state to synced_dirty. Keep write-back
  // available for that known newer local revision, and let the shared footer
  // flush an in-progress editor before requesting the server write-back.
  return !locallyEditing && !(
    typeof slot.last_synced_revision === 'number'
    && revision > slot.last_synced_revision
  );
}

export type { WriterWriteBackProvider } from '@/modules/chat/utils/request';

function writerWriteBackProvider(provider?: string): WriterWriteBackProvider {return provider || 'feishu';}

function useRegisterWriterWriteBack({
  enabled,
  initialDelivery,
  synced,
  actionKey,
  flushKey,
  sessionId,
  slotId,
  revision,
  draftVersion,
  getLatestRevision,
  writeBackUrl: serverWriteBackUrl,
  writeBackLocalPath: serverWriteBackLocalPath,
  provider,
  disabled,
  onSuccess,
  onConflict,
}: {
  enabled: boolean;
  initialDelivery?: boolean;
  synced?: boolean;
  actionKey?: string;
  flushKey?: string;
  sessionId?: string;
  slotId?: WriterDocumentSlot;
  revision: number;
  draftVersion?: number;
  getLatestRevision?: () => number;
  writeBackUrl?: string;
  writeBackLocalPath?: string;
  provider?: string;
  disabled?: boolean;
  onSuccess?: (
    revision: number,
    document: RenderedWriterDocument,
    draftVersion: number,
  ) => void;
  onConflict?: () => void;
}) {
  const tabActive = useContext(WorkflowPanelTabActiveContext);
  const { registerFooterAction } = useContext(SlotEditingContext);
  const [status, setStatus] = useState<
    'idle' | 'loading' | 'success' | 'error' | 'conflict' | 'provider-configuration-required'
  >('idle');
  const writeBackUrl = serverWriteBackUrl;
  const [writeBackLocalPath, setWriteBackLocalPath] = useState(
    serverWriteBackLocalPath ?? '',
  );

  useEffect(() => {
    setWriteBackLocalPath(serverWriteBackLocalPath ?? '');
  }, [serverWriteBackLocalPath]);

  const [selectedProvider, setSelectedProvider] = useState<WriterWriteBackProvider>(
    writerWriteBackProvider(provider),
  );

  useEffect(() => {
    setSelectedProvider(writerWriteBackProvider(provider));
  }, [provider]);

  const writeBack = useCallback(async (targetProvider: WriterWriteBackProvider) => {
    if (!sessionId) return;
    setStatus('loading');
    try {
      const currentRevision = getLatestRevision?.() ?? revision;
      const template = initialDelivery && targetProvider === 'wechat'
        ? 'editorial_contrast'
        : undefined;
      const response = await WorkflowSessionApi().writeBackWriterDocument(
        sessionId,
        currentRevision,
        draftVersion,
        undefined,
        undefined,
        slotId,
        targetProvider,
        template,
        { silentError: true } as never,
      );
      const result = response?.data?.data;
      if (
        response?.data?.code !== 0
        || result?.status !== 'synced'
        || result.provider_synced !== true
        || !(result.artifact_saved || (targetProvider === 'feishu' && result.revision === currentRevision))
        || typeof result.revision !== 'number'
        || typeof result.draft_version !== 'number'
        || result.patch_result?.success !== true
        || (result.representation === 'markdown'
          ? typeof result.document !== 'string'
          : result.representation === 'ir'
            ? !isWriterDocument(result.document)
            : true)
      ) {
        throw new Error(tr('chat.writerIR.writeBackFailed'));
      }
      const localPath = result.write_result?.local_path;
      setWriteBackLocalPath(typeof localPath === 'string' ? localPath.trim() : '');
      setStatus('success');
      if (!getLatestRevision || getLatestRevision() === currentRevision) onSuccess?.(result.revision, result.document, result.draft_version);
    } catch (error) {
      const errorResponse = (error as {
        response?: {
          status?: number;
          data?: { data?: { status?: string } };
        };
      })?.response;
      if (errorResponse?.status === 409) {
        setStatus('conflict');
        onConflict?.();
      } else if (errorResponse?.data?.data?.status?.endsWith('_configuration_required')) {
        setStatus('provider-configuration-required');
      } else {
        setStatus('error');
      }
    }
  }, [draftVersion, getLatestRevision, initialDelivery, onConflict, onSuccess, revision, sessionId, slotId]);
  const writeBackRef = useRef(writeBack);
  writeBackRef.current = writeBack;

  useEffect(() => {
    if (!enabled || !tabActive || !actionKey || writeBackUrl || !writeBackLocalPath) return undefined;
    return registerFooterAction(`${actionKey}:local-path`, {
      label: tr('chat.writerIR.openCloudDocument'),
      order: 20,
      tone: 'secondary',
      onClick: () => showWriterLocalPath(writeBackLocalPath),
    });
  }, [actionKey, enabled, registerFooterAction, tabActive, writeBackLocalPath, writeBackUrl]);

  useEffect(() => {
    if (!enabled || !tabActive || !actionKey || !sessionId) return undefined;
    return registerFooterAction(actionKey, {
      label: status === 'loading'
        ? tr(initialDelivery ? 'chat.writerIR.writingToCloudDocument' : 'chat.writerIR.writingBack')
        : tr(initialDelivery ? 'chat.writerIR.writeToCloudDocument' : 'chat.writerIR.writeBack'),
      order: 30,
      tone: 'primary',
      icon: 'write-back',
      disabled: disabled || status === 'loading',
      flushBeforeAction: true,
      flushKey,
      onClick: () => {
        let chosen = selectedProvider;
        Modal.confirm({
          title: tr('chat.writerIR.providerPickerTitle'),
          content: (
            <WriterProviderChoice
              initialProvider={chosen}
              githubEnabled={provider === 'github'}
              onChange={(next) => { chosen = next; }}
            />
          ),
          okText: tr('chat.writerIR.confirmWriteBack'),
          cancelText: tr('common.cancel'),
          onOk: () => {
            setSelectedProvider(chosen);
            void writeBackRef.current(chosen);
          },
        });
      },
      statusText: status === 'success' || (synced && status === 'idle')
        ? tr('chat.writerIR.writeBackSuccess')
        : status === 'provider-configuration-required'
          ? tr('chat.writerIR.providerConfigurationRequired', { provider: tr(`chat.writerIR.providers.${selectedProvider}`) })
          : status === 'error'
            ? tr('chat.writerIR.writeBackFailed')
            : status === 'conflict'
              ? tr('chat.writerIR.revisionConflict')
              : undefined,
      statusTone: status === 'success' || (synced && status === 'idle')
        ? 'success'
        : status === 'error'
          || status === 'conflict'
          || status === 'provider-configuration-required'
          ? 'error'
          : undefined,
      statusLink: writeBackUrl
        ? { href: writeBackUrl, label: tr('chat.writerIR.openCloudDocument') }
        : undefined,
    });
  }, [
    actionKey,
    disabled,
    enabled,
    flushKey,
    initialDelivery,
    provider,
    registerFooterAction,
    sessionId,
    selectedProvider,
    status,
    synced,
    tabActive,
    writeBackUrl,
  ]);
}

function useRegisterArtifactDownload({
  enabled,
  actionKey,
  label,
  onClick,
}: {
  enabled: boolean;
  actionKey?: string;
  label: string;
  onClick: () => void;
}) {
  const tabActive = useContext(WorkflowPanelTabActiveContext);
  const { registerFooterAction } = useContext(SlotEditingContext);
  const onClickRef = useRef(onClick);
  onClickRef.current = onClick;

  useEffect(() => {
    if (!enabled || !tabActive || !actionKey) return undefined;
    return registerFooterAction(actionKey, {
      label,
      order: 10,
      tone: 'secondary',
      icon: 'download',
      onClick: () => onClickRef.current(),
    });
  }, [actionKey, enabled, label, registerFooterAction, tabActive]);
}

function isRenderedWriterDocument(value: unknown): value is RenderWriterDocumentResult {
  if (!value || typeof value !== 'object') return false;
  const result = value as Partial<RenderWriterDocumentResult>;
  const numbering = result.numbering;
  if (!numbering?.ordered_style || !numbering.entries) return false;
  if (result.representation === 'markdown') return typeof result.document === 'string';
  if (result.representation === 'ir') return isWriterDocument(result.document);
  return false;
}

interface SlotWriterDocumentProps {
  slot: SlotRevision;
  sessionId: string;
  slotId: WriterDocumentSlot;
  revisionCount?: number;
  onRefresh?: () => void;
  readOnly?: boolean;
}

/**
 * Writer outline/draft renderer backed by the numbering-aware render/save APIs.
 * The backend owns numbering materialization and reverse materialization; this
 * component only edits the returned representation and tracks its revision.
 */
function SlotWriterDocument({
  slot: incomingSlot,
  sessionId,
  slotId,
  revisionCount,
  onRefresh,
  readOnly,
}: SlotWriterDocumentProps) {
  const [slot, setSlot] = useState(incomingSlot);
  const selection = useRef({ revision: slot.revision, draft: slot.draft_version, clock: slot.selection_version });
  const allowDownload = useContext(SlotDownloadContext);
  const mediaLibrary = useWriterMediaLibrary(sessionId);
  const { setEditing: notifyEditing } = useContext(SlotEditingContext);
  const [rendered, setRendered] = useState<RenderWriterDocumentResult | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [reloadToken, setReloadToken] = useState(0);
  const renderedReloadToken = useRef(-1);
  const [localRevision, setLocalRevision] = useState(slot.revision);
  const [localDraftVersion, setLocalDraftVersion] = useState(slot.draft_version);
  const [localRevisionCount, setLocalRevisionCount] = useState<number | undefined>(revisionCount);
  const [localChangeSource, setLocalChangeSource] = useState(slot.change_source);
  const [writerEditing, setWriterEditing] = useState(false);
  const [downloadFormatOpen, setDownloadFormatOpen] = useState(false);
  const [downloadMarkdownContent, setDownloadMarkdownContent] = useState('');
  const [rewriteSelection, setRewriteSelection] = useState<ArtifactRewriteSelection | null>(null);
  const [rewritePreview, setRewritePreview] = useState<{
    selection: ArtifactRewriteSelection;
    preview: RewriteSelectionPreview;
  } | null>(null);
  const [renderedSelection, setRenderedSelection] = useState<MarkdownSelection | null>(null);
  const [mediaPreviewRevision, setMediaPreviewRevision] = useState(0);
  const markdownPreviewRef = useRef<HTMLDivElement>(null);
  const latestRevisionRef = useRef(slot.revision);
  const writerMediaURLsRef = useRef(rendered?.media_urls);
  const observedMediaURLsRef = useRef(new Set<string>());
  const mediaPreviewRefreshTimerRef = useRef<number | undefined>(undefined);
  const writerDocumentMountedRef = useRef(true);
  writerMediaURLsRef.current = rendered?.media_urls;
  const apiListIndex = -1;
  const editingKey = `${sessionId}:${slotId}:${apiListIndex}:writer-document`;
  const resolveWriterMarkdownImage = useCallback<MarkdownImageResolver>(async (url) => {
    const resolved = await resolveMarkdownImageUrlFromMap(url, writerMediaURLsRef.current);
    if (!resolved || observedMediaURLsRef.current.has(resolved)) return resolved;
    observedMediaURLsRef.current.add(resolved);
    const image = new Image();
    const refresh = () => {
      image.onload = null;
      image.onerror = null;
      if (!writerDocumentMountedRef.current || mediaPreviewRefreshTimerRef.current !== undefined) return;
      mediaPreviewRefreshTimerRef.current = window.setTimeout(() => {
        mediaPreviewRefreshTimerRef.current = undefined;
        if (writerDocumentMountedRef.current) setMediaPreviewRevision((value) => value + 1);
      }, 0);
    };
    image.onload = refresh;
    image.onerror = refresh;
    image.src = resolved;
    if (image.complete) refresh();
    return resolved;
  }, [mediaPreviewRevision]);

  useEffect(() => {
    writerDocumentMountedRef.current = true;
    return () => {
      writerDocumentMountedRef.current = false;
      if (mediaPreviewRefreshTimerRef.current !== undefined) {
        window.clearTimeout(mediaPreviewRefreshTimerRef.current);
        mediaPreviewRefreshTimerRef.current = undefined;
      }
    };
  }, []);

  const applySavedRevision = useCallback((
    revision?: number,
    changeSource: SlotRevision['change_source'] = 'human',
  ) => {
    if (typeof revision !== 'number' || revision <= 0) return;
    latestRevisionRef.current = revision;
    setLocalRevision(revision);
    setLocalChangeSource(changeSource);
    if (!isWriterWriteBackSlot(slotId)) {
      setLocalRevisionCount((current) => Math.max(current ?? 0, revisionCount ?? 0, revision));
    }
  }, [revisionCount, slotId]);

  // Content revisions may go backwards when a checkpoint reselects saved text.
  // Older Core versions without the selection clock retain revision/draft ordering.
  const acceptSelection = useCallback((revision: number, draft: number | undefined, clock: number | undefined) => {
    const current = selection.current;
    if ((clock ?? 0) < (current.clock ?? 0)) return false;
    if ((clock ?? 0) === (current.clock ?? 0)
      && (revision < current.revision || (revision === current.revision && (draft ?? 0) < (current.draft ?? 0)))) return false;
    selection.current = { revision, draft, clock };
    return true;
  }, []);

  useEffect(() => {
    if (acceptSelection(incomingSlot.revision, incomingSlot.draft_version, incomingSlot.selection_version)) {
      setSlot(incomingSlot);
    }
  }, [acceptSelection, incomingSlot]);

  useEffect(() => {
    if (typeof revisionCount !== 'number') return;
    setLocalRevisionCount((current) => Math.max(current ?? 0, revisionCount));
  }, [revisionCount]);

  useEffect(() => {
    // The clock is shared by all slots in the session. Keep this render when
    // another slot changes, but always honour an explicit reload.
    if (renderedReloadToken.current === reloadToken && rendered?.selection_version !== undefined
      && rendered.revision === slot.revision && (rendered.draft_version ?? 0) === (slot.draft_version ?? 0)) {
      setLocalChangeSource(slot.change_source);
      return;
    }
    let active = true;
    const controller = new AbortController();
    const requested = selection.current;
    if (!rendered) setLoading(true);
    setError(null);
    WorkflowSessionApi().renderWriterDocument(
      sessionId,
      slotId,
      { signal: controller.signal, silentError: true } as never,
    ).then((response) => {
      const result = response?.data?.data;
      if (response?.data?.code !== 0 || !isRenderedWriterDocument(result)) {
        throw new Error('invalid writer document response');
      }
      if (!active) return;
      const revision = result.revision ?? requested.revision;
      const draft = result.draft_version ?? requested.draft;
      if (!acceptSelection(revision, draft, result.selection_version ?? requested.clock)) {
        if (!rendered) {
          setError(localizeErrorCode('2000509'));
          setLoading(false);
        }
        return;
      }
      renderedReloadToken.current = reloadToken;
      latestRevisionRef.current = revision;
      setLocalRevision(revision);
      setLocalDraftVersion(draft);
      if (revision === slot.revision && draft === slot.draft_version) setLocalChangeSource(slot.change_source);
      setRendered(result);
      if (result.representation === 'markdown' && typeof result.document === 'string') {
        setDownloadMarkdownContent(result.export_document ?? result.document);
      }
      setError(null);
      setLoading(false);
    }).catch(() => {
      if (!active || controller.signal.aborted || (requested.clock ?? 0) < (selection.current.clock ?? 0)) return;
      setError(localizeErrorCode('2000509'));
      setLoading(false);
    });
    return () => {
      active = false;
      controller.abort();
    };
  }, [acceptSelection, reloadToken, sessionId, slot.revision, slot.draft_version, slot.selection_version, slot.change_source, slotId]);

  const refreshDocument = useCallback(() => {
    setReloadToken((value) => value + 1);
    onRefresh?.();
  }, [onRefresh]);

  const handleRollbackDone = useCallback((revision?: number) => {
    // A rollback receipt from the older API carries no clock; read the authoritative selection.
    if (selection.current.clock === undefined && typeof revision === 'number' && revision > 0) {
      selection.current = { revision, draft: undefined, clock: undefined };
      latestRevisionRef.current = revision;
      setLocalRevision(revision);
    }
    refreshDocument();
  }, [refreshDocument]);

  const writerDocument = useMemo(() => (
    rendered?.representation === 'ir' && isWriterDocument(rendered.document)
      ? restoreWriterInternalReferenceDisplayText(
        restoreLegacyWriterImageReference(rendered.document, mediaLibrary),
      )
      : null
  ), [mediaLibrary, rendered]);
  const markdown = rendered?.representation === 'markdown' && typeof rendered.document === 'string'
    ? rendered.document
    : '';
  const hasWriterMediaURLs = Object.keys(rendered?.media_urls ?? {}).length > 0;
  const currentDraftSnapshot = rendered?.document ?? slot.artifact_value;
  const displayRevision = localRevision;
  const displayRevisionCount = localRevisionCount ?? revisionCount;
  const showVersionBadge = Boolean(displayRevisionCount && displayRevisionCount > 0);
  const canEdit = !readOnly;
  const canEditWriterIR = canEdit && writerDocument !== null;
  const canRewrite = canEdit
    && displayRevision > 0
    && rewriteSelection === null
    && rewritePreview === null;
  const initialDelivery = slot.write_back_state === 'initial_delivery';
  const canWriteBack = isWriterWriteBackSlot(slotId)
    && canEdit
    && slot.write_back_ready === true
    && displayRevision > 0
    && (initialDelivery || slot.write_back_state === 'synced_clean' || slot.write_back_state === 'synced_dirty');
  const writeBackDisabled = isWriterWriteBackDisabled(
    slot,
    canWriteBack,
    displayRevision,
    writerEditing,
  );
  const getLatestRevision = useCallback(() => latestRevisionRef.current, []);

  const saveIRDocument = useCallback(async (
    _sourceDocument: WriterDocument,
    document: WriterDocument,
    sourceRevision?: string | number,
    mode: WriterIRSaveMode = 'checkpoint',
    numberingUpdate?: WriterNumberingUpdate,
  ): Promise<WriterIRSaveResult> => {
    if (readOnly || typeof sourceRevision !== 'number' || sourceRevision <= 0) {
      throw new Error(tr('chat.writerIR.saveFailed'));
    }
    try {
      const requestClock = selection.current.clock;
      const response = await WorkflowSessionApi().saveWriterDocument(
        sessionId,
        sourceRevision,
        localDraftVersion,
        normalizeWriterDocumentForSync(document),
        slotId,
        mode,
        numberingUpdate,
        { silentError: true } as never,
      );
      const result = response?.data?.data;
      if (
        response?.data?.code !== 0
        || !isRenderedWriterDocument(result)
        || result.representation !== 'ir'
        || !isWriterDocument(result.document)
        || typeof result.revision !== 'number'
        || typeof result.draft_version !== 'number'
      ) {
        throw new Error(tr('chat.writerIR.saveFailed'));
      }
      if (!acceptSelection(result.revision, result.draft_version, result.selection_version ?? requestClock)) {
        throw new Error(tr('chat.writerIR.saveFailed'));
      }
      const savedDocument = restoreWriterInternalReferenceDisplayText(
        restoreLegacyWriterImageReference(result.document, mediaLibrary),
      );
      setRendered({ ...result, document: savedDocument });
      applySavedRevision(result.revision, mode === 'checkpoint' && isWriterWriteBackSlot(slotId) ? 'writer_edit' : 'human');
      setLocalDraftVersion(result.draft_version);
      return { document: savedDocument, sourceRevision: result.revision };
    } catch (saveError) {
      if ((saveError as { response?: { status?: number } })?.response?.status === 409) {
        onRefresh?.();
      }
      throw saveError;
    }
  }, [acceptSelection, applySavedRevision, localDraftVersion, mediaLibrary, onRefresh, readOnly, sessionId, slotId]);

  const saveMarkdown = useCallback(async (
    document: string,
    baseRevision: number,
    mode: MarkdownSaveMode = 'checkpoint',
    numberingUpdate?: WriterNumberingUpdate,
  ) => {
    if (readOnly || baseRevision <= 0) {
      throw new Error(tr('chat.writerMarkdown.saveFailed'));
    }
    try {
      const requestClock = selection.current.clock;
      const response = await WorkflowSessionApi().saveWriterDocument(
        sessionId,
        baseRevision,
        localDraftVersion,
        document,
        slotId,
        mode,
        numberingUpdate,
        { silentError: true } as never,
      );
      const result = response?.data?.data;
      if (
        response?.data?.code !== 0
        || !isRenderedWriterDocument(result)
        || result.representation !== 'markdown'
        || typeof result.document !== 'string'
        || typeof result.revision !== 'number'
        || typeof result.draft_version !== 'number'
      ) {
        throw new Error(tr('chat.writerMarkdown.saveFailed'));
      }
      if (!acceptSelection(result.revision, result.draft_version, result.selection_version ?? requestClock)) {
        throw new Error(tr('chat.writerMarkdown.saveFailed'));
      }
      const displayDocument = restoreWriterMarkdownInternalReferenceLabels(result.document, document);
      setRendered({ ...result, document: displayDocument });
      setDownloadMarkdownContent(result.export_document ?? displayDocument);
      applySavedRevision(result.revision, mode === 'checkpoint' && isWriterWriteBackSlot(slotId) ? 'writer_edit' : 'human');
      setLocalDraftVersion(result.draft_version);
      return { markdown: displayDocument, revision: result.revision };
    } catch (saveError) {
      if ((saveError as { response?: { status?: number } })?.response?.status === 409) {
        onRefresh?.();
      }
      throw saveError;
    }
  }, [acceptSelection, applySavedRevision, localDraftVersion, onRefresh, readOnly, sessionId, slotId]);

  const handleWriterEditingChange = useCallback((editing: boolean) => {
    setWriterEditing(editing);
    notifyEditing(editingKey, editing);
  }, [editingKey, notifyEditing]);

  const openIRRewrite = useCallback((selection: {
    nodeId: string;
    selectedText: string;
    anchor?: ArtifactRewriteSelection['anchor'];
  }) => {
    if (!canRewrite) return;
    setRewriteSelection({
      type: 'ir',
      node_id: selection.nodeId,
      selectedText: selection.selectedText,
      anchor: selection.anchor,
    });
  }, [canRewrite]);

  const openMarkdownRewrite = useCallback((selection: MarkdownSelection) => {
    if (!canRewrite || !selection.text.trim()) return;
    setRewriteSelection({
      type: 'markdown',
      selected_text: selection.text.trim(),
      selectedText: selection.text.trim(),
      anchor: selection.anchor,
      paragraph: selection.paragraph,
      startOffset: selection.startOffset,
      sourceRange: selection.sourceRange,
    });
  }, [canRewrite]);

  const handleRewriteApplied = useCallback((revision?: number, draftVersion?: number) => {
    if (selection.current.clock === undefined && revision && acceptSelection(revision, draftVersion, undefined)) {
      applySavedRevision(revision, 'human');
      if (typeof draftVersion === 'number') setLocalDraftVersion(draftVersion);
    }
    setRewriteSelection(null);
    setRewritePreview(null);
    setRenderedSelection(null);
    refreshDocument();
  }, [acceptSelection, applySavedRevision, refreshDocument]);

  const handleRewritePreview = useCallback((preview: RewriteSelectionPreview) => {
    if (!rewriteSelection) return;
    setRewritePreview({ selection: rewriteSelection, preview });
    setRenderedSelection(null);
  }, [rewriteSelection]);

  const handleWriteBackSuccess = useCallback((
    revision: number,
    document: RenderedWriterDocument,
    draftVersion: number,
  ) => {
    if (selection.current.clock !== undefined || !acceptSelection(revision, draftVersion, undefined)) {
      refreshDocument();
      return;
    }
    if (isWriterDocument(document)) {
      setRendered((current) => current ? {
        ...current,
        representation: 'ir',
        document: restoreWriterInternalReferenceDisplayText(
          restoreLegacyWriterImageReference(document, mediaLibrary),
        ),
      } : current);
    }
    applySavedRevision(revision, 'provider_sync');
    setLocalDraftVersion(draftVersion);
    refreshDocument();
  }, [acceptSelection, applySavedRevision, mediaLibrary, refreshDocument]);

  const recordRenderedMarkdownSelection = useCallback(() => {
    const root = markdownPreviewRef.current;
    setRenderedSelection(root ? selectedMarkdownParagraph(root) : null);
  }, []);

  useEffect(() => {
    if (!canRewrite || canEdit || rendered?.representation !== 'markdown') return undefined;
    document.addEventListener('selectionchange', recordRenderedMarkdownSelection);
    return () => document.removeEventListener('selectionchange', recordRenderedMarkdownSelection);
  }, [canEdit, canRewrite, recordRenderedMarkdownSelection, rendered?.representation]);

  useRegisterWriterWriteBack({
    enabled: canWriteBack,
    initialDelivery,
    actionKey: `${editingKey}:writeback`,
    flushKey: editingKey,
    sessionId,
    slotId: isWriterWriteBackSlot(slotId) ? slotId : undefined,
    revision: displayRevision,
    draftVersion: localDraftVersion,
    getLatestRevision,
    writeBackUrl: slot.write_back_url,
    writeBackLocalPath: slot.write_back_local_path,
    provider: slot.provider,
    disabled: writeBackDisabled,
    synced: slot.write_back_state === 'synced_clean',
    onSuccess: handleWriteBackSuccess,
    onConflict: refreshDocument,
  });

  const writerDocumentCacheContent = useMemo(
    () => (writerDocument ? JSON.stringify(normalizeWriterDocumentForSync(writerDocument)) : ''),
    [writerDocument],
  );
  const downloadContent = rendered?.representation === 'markdown'
    ? downloadMarkdownContent || markdown
    : writerDocumentCacheContent;
  const downloadTitle = writerMarkdownTitle(
    rendered?.representation === 'markdown' ? downloadContent : rendered?.title ?? '',
  ) || rendered?.title || '';
  const baseFilename = slot.caption || slotId;
  const downloadMarkdownFilename = writerMarkdownFilename(baseFilename, downloadTitle);
  const lmdFilename = writerLmdFilename(baseFilename, downloadTitle);
  const latexFilename = writerLatexFilename(baseFilename, downloadTitle);

  useDocumentCopy({
    enabled: Boolean(rendered) && !loading,
    editingKey, sessionId, slotId, revision: displayRevision, draftVersion: localDraftVersion,
    document: rendered?.document,
  });

  useRegisterArtifactDownload({
    enabled: allowDownload && rendered?.representation === 'ir',
    actionKey: `${editingKey}:download`,
    label: tr('chat.slots.download'),
    onClick: () => setDownloadFormatOpen(true),
  });

  if (loading && !rendered) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--pending'>
        <span className='workflow-slot__placeholder'>{tr('common.loading')}</span>
      </div>
    );
  }

  if (error || !rendered) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--error'>
        <span className='workflow-slot__placeholder'>{error ?? tr('chat.slots.contentLoadFailed')}</span>
        <button className='workflow-slot__file-action-btn' type='button' onClick={refreshDocument}>
          {tr('common.retry')}
        </button>
      </div>
    );
  }

  return (
    <div className='workflow-slot workflow-slot--artifact'>
      <div className={`workflow-slot__artifact-body${rendered.representation === 'markdown' ? ' workflow-slot__artifact-body--markdown' : ''}`}>
        {writerDocument ? (
          <WriterIRControl
            document={writerDocument}
            numbering={rendered.numbering}
            sourceRevision={displayRevision}
            readOnly={!canEditWriterIR}
            editingKey={editingKey}
            writerCheckpoints={isWriterWriteBackSlot(slotId)}
            initialWorkingDraft={localChangeSource === 'human' && isWriterWriteBackSlot(slotId)}
            onSave={canEditWriterIR ? saveIRDocument : undefined}
            onEditingChange={handleWriterEditingChange}
            onRewriteSelection={canRewrite ? openIRRewrite : undefined}
            rewriteDialogOpen={rewriteSelection !== null}
            rewritePreview={rewritePreview?.selection.type === 'ir' ? {
              nodeId: rewritePreview.selection.node_id,
              sessionId,
              slotId,
              listIndex: apiListIndex,
              preview: rewritePreview.preview,
            } : null}
            onRewritePreviewApplied={handleRewriteApplied}
            onRewritePreviewRejected={() => setRewritePreview(null)}
          />
        ) : canEdit ? (
          <MarkdownArtifactEditor
            markdown={markdown}
            resolveImageUrl={hasWriterMediaURLs ? resolveWriterMarkdownImage : undefined}
            disableImageSettingsButton
            writerCheckpoints={isWriterWriteBackSlot(slotId)}
            initialWorkingDraft={localChangeSource === 'human' && isWriterWriteBackSlot(slotId)}
            numbering={rendered.numbering}
            sourceRevision={displayRevision}
            editingKey={editingKey}
            onSave={saveMarkdown}
            onRefresh={refreshDocument}
            onDownload={allowDownload ? () => setDownloadFormatOpen(true) : undefined}
            onRewriteSelection={rewriteSelection || rewritePreview ? undefined : openMarkdownRewrite}
            rewriteUnavailableReason={rewriteSelection || rewritePreview || canRewrite
              ? undefined
              : tr('chat.artifactRewrite.revisionUnavailable')}
            rewriteDialogOpen={rewriteSelection !== null}
            rewritePreview={rewritePreview?.selection.paragraph ? {
              paragraph: rewritePreview.selection.paragraph,
              startOffset: rewritePreview.selection.startOffset,
              sessionId,
              slotId,
              listIndex: apiListIndex,
              preview: rewritePreview.preview,
            } : null}
            onRewritePreviewApplied={handleRewriteApplied}
            onRewritePreviewRejected={() => setRewritePreview(null)}
          />
        ) : (
          <div
            ref={markdownPreviewRef}
            onMouseUp={recordRenderedMarkdownSelection}
            onKeyUp={recordRenderedMarkdownSelection}
            tabIndex={canRewrite ? 0 : undefined}
          >
            <ArtifactSourceButton value={markdown} />
            <div className='writer-artifact__markdown'>
              <MarkdownViewer resolveImageUrl={hasWriterMediaURLs ? resolveWriterMarkdownImage : undefined}>
                {rendered.export_document ?? markdown}
              </MarkdownViewer>
            </div>
          </div>
        )}
      </div>
      {canRewrite && renderedSelection && (
        <ArtifactRewriteSelectionAction
          anchor={renderedSelection.anchor}
          label={renderedSelection.supported
            ? tr('chat.artifactRewrite.action')
            : tr('chat.artifactRewrite.singleParagraphHint')}
          disabled={!renderedSelection.supported}
          onActivate={() => openMarkdownRewrite(renderedSelection)}
          onDismiss={() => setRenderedSelection(null)}
        />
      )}
      <WriterWriteBackSummary
        slot={slot}
        revision={displayRevision}
        currentChangeSource={localChangeSource}
      />
      <div className='workflow-slot__artifact-footer'>
        <div className='workflow-slot__artifact-footer-left'>
          {showVersionBadge && !writerEditing && (
            <SlotVersionPopover
              sessionId={sessionId}
              slotId={slotId}
              listIndex={apiListIndex}
              revisionCount={displayRevisionCount!}
              currentRevision={displayRevision}
              currentVersionNumber={slot.version_number}
              editingKey={editingKey}
              currentValue={currentDraftSnapshot}
              resolveImageUrl={hasWriterMediaURLs ? resolveWriterMarkdownImage : undefined}
              currentChangeSource={localChangeSource}
              contentType='json'
              onRollbackDone={handleRollbackDone}
            />
          )}
        </div>
      </div>
      <ArtifactRewriteDialog
        open={rewriteSelection !== null}
        sessionId={sessionId}
        slotId={slotId}
        listIndex={apiListIndex}
        baseRevision={displayRevision}
        baseDraftVersion={localDraftVersion}
        selection={rewriteSelection}
        onClose={() => setRewriteSelection(null)}
        onApplied={handleRewriteApplied}
        onPreviewReady={handleRewritePreview}
      />
      {allowDownload && (
        <WriterDownloadFormatDialog
          open={downloadFormatOpen}
          onOpenChange={setDownloadFormatOpen}
          markdown={rendered.representation === 'markdown' ? {
            filename: downloadMarkdownFilename,
            content: downloadContent,
            mimeType: 'text/markdown;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:markdown', downloadContent),
          } : {
            filename: downloadMarkdownFilename,
            mimeType: 'text/markdown;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:ir-markdown', writerDocumentCacheContent),
            conversionSource: writerDocumentCacheContent,
            conversionSourceFormat: 'writer_document',
          }}
          lmd={rendered.representation === 'ir' ? {
            filename: lmdFilename,
            content: writerDocumentCacheContent,
            mimeType: 'application/json;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:ir', writerDocumentCacheContent),
          } : {
            filename: lmdFilename,
            mimeType: 'application/json;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:markdown-lmd', downloadContent),
            conversionSource: downloadContent,
            conversionSourceFormat: 'markdown',
          }}
          latex={rendered.representation === 'markdown' ? {
            filename: latexFilename,
            mimeType: 'application/x-tex;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:latex-canonical', markdown),
            conversionSource: markdown,
            conversionSourceFormat: 'markdown',
            materializedNumbering: false,
          } : undefined}
        />
      )}
    </div>
  );
}

function SlotJsonFile({
  slot,
  sessionId,
  slotId,
  revisionCount,
  onRefresh,
  readOnly,
}: SlotJsonFileProps) {
  const allowDownload = useContext(SlotDownloadContext);
  const raw = slot.artifact_value;
  const name = String(raw?.filename ?? raw?.name ?? slotId ?? slot.slot);
  const [reloadToken, setReloadToken] = useState(0);
  const { url, resolving, hasSource, sourceKey } = useArtifactFileUrl(
    raw,
    `${slot.revision}:${reloadToken}`,
  );
  const workflowStore = useWorkflowStore();
  const { patchSlotItemValue } = workflowStore;
  const mediaLibrary = useWriterMediaLibrary(sessionId);
  const { setEditing: notifyEditing } = useContext(SlotEditingContext);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [payload, setPayload] = useState<unknown>(null);
  const [sourceJson, setSourceJson] = useState<unknown>(null);
  const [loadedSourceKey, setLoadedSourceKey] = useState('');
  const [loadedRevision, setLoadedRevision] = useState<number>();
  const [localDraftVersion, setLocalDraftVersion] = useState(slot.draft_version);
  const [localRevisionCount, setLocalRevisionCount] = useState<number | undefined>(revisionCount);
  const [writerEditing, setWriterEditing] = useState(false);
  const [rewriteSelection, setRewriteSelection] = useState<ArtifactRewriteSelection | null>(null);
  const [rewritePreview, setRewritePreview] = useState<{
    selection: ArtifactRewriteSelection;
    preview: RewriteSelectionPreview;
  } | null>(null);
  const hasPayloadRef = useRef(false);
  const latestRevisionRef = useRef(slot.revision);
  hasPayloadRef.current = payload !== null;

  const applySavedRevision = useCallback((revision?: number) => {
    if (typeof revision !== 'number' || revision <= 0) return;
    latestRevisionRef.current = Math.max(latestRevisionRef.current, revision);
    setLoadedRevision((prev) => (prev === undefined || revision > prev ? revision : prev));
    setLocalRevisionCount((prev) => Math.max(prev ?? 0, revisionCount ?? 0, revision));
  }, [revisionCount]);

  useEffect(() => {
    if (typeof slot.revision === 'number' && slot.revision > 0) {
      latestRevisionRef.current = Math.max(latestRevisionRef.current, slot.revision);
      setLoadedRevision((prev) => (prev === undefined || slot.revision >= prev ? slot.revision : prev));
    }
  }, [slot.revision]);

  useEffect(() => {
    setLocalDraftVersion(slot.draft_version);
  }, [slot.draft_version]);

  useEffect(() => {
    if (typeof revisionCount === 'number' && revisionCount > 0) {
      setLocalRevisionCount((prev) => (prev === undefined || revisionCount >= prev ? revisionCount : prev));
    }
  }, [revisionCount]);

  useEffect(() => {
    if (!hasSource) return;
    setError(null);
  }, [hasSource, sourceKey]);

  useEffect(() => {
    if (!hasSource) {
      setLoading(false);
      setError(localizeErrorCode('2000509'));
      setPayload(null);
      setSourceJson(null);
      setLoadedSourceKey('');
      setLoadedRevision(undefined);
      return;
    }
    if (resolving) return;
    if (!url) {
      setLoading(false);
      setError(localizeErrorCode('2000509'));
      return;
    }

    const controller = new AbortController();
    // Soft refresh: keep the editor mounted when content is already on screen.
    if (!hasPayloadRef.current) setLoading(true);
    setError(null);

    fetch(url, { signal: controller.signal })
      .then((response) => {
        if (!response.ok) {
          throw new Error(localizeErrorCode('2000509'));
        }
        return response.json();
      })
      .then((json) => {
        setSourceJson(json);
        setPayload(unwrapArtifactPayload(json));
        setLoadedSourceKey(sourceKey);
        // Prefer a newer locally-saved revision over a stale session snapshot.
        setLoadedRevision((prev) => (
          typeof prev === 'number' && prev > slot.revision ? prev : slot.revision
        ));
        setLoading(false);
      })
      .catch((fetchError: unknown) => {
        if (fetchError instanceof DOMException && fetchError.name === 'AbortError') return;
        setError(localizeErrorCode('2000509'));
        setLoading(false);
      });

    return () => controller.abort();
  }, [hasSource, reloadToken, resolving, slot.revision, sourceKey, url]);

  const apiListIndex = slot.list_index ?? -1;
  const resolvedSlotId = slotId ?? slot.slot;
  const writerDocument = useMemo(() => isWriterDocument(payload)
    ? restoreWriterInternalReferenceDisplayText(
      restoreLegacyWriterImageReference(payload, mediaLibrary),
    )
    : null, [mediaLibrary, payload]);

  const usesWriterSync = !isWriterWriteBackSlot(resolvedSlotId)
    && apiListIndex === -1
    && hasProviderTarget(writerDocument);
  const displayRevision = loadedRevision ?? slot.revision;
  const displayRevisionCount = localRevisionCount ?? revisionCount;
  const getLatestRevision = useCallback(() => latestRevisionRef.current, []);
  const hasFeishuWriteBackTarget = isWriterWriteBackSlot(resolvedSlotId)
    && Boolean(sessionId)
    && apiListIndex === -1
    && !readOnly
    && slot.write_back_ready === true
    && typeof displayRevision === 'number'
    && displayRevision > 0;
  const initialDelivery = slot.write_back_state === 'initial_delivery';
  const canWriteBack = hasFeishuWriteBackTarget
    && (initialDelivery || slot.write_back_state === 'synced_clean' || slot.write_back_state === 'synced_dirty');
  const writeBackDisabled = isWriterWriteBackDisabled(
    slot,
    canWriteBack,
    displayRevision,
    writerEditing,
  );
  const canEditWriterIR = Boolean(sessionId && slotId)
    && !readOnly
    && writerDocument !== null
    && (loadedSourceKey === sourceKey || writerEditing);
  const editingKey = `${sessionId}:${slotId}:${apiListIndex}:writer-ir`;
  const showVersionBadge =
    displayRevisionCount !== undefined && displayRevisionCount > 0 && Boolean(sessionId && slotId);
  const canRewriteIR = Boolean(sessionId && slotId)
    && !readOnly
    && writerDocument !== null
    && typeof displayRevision === 'number'
    && displayRevision > 0
    && rewriteSelection === null
    && rewritePreview === null;

  const handleSaveWriterDocument = useCallback(async (
    sourceDocument: WriterDocument,
    document: WriterDocument,
    sourceRevision?: string | number,
    mode: WriterIRSaveMode = 'checkpoint',
  ): Promise<WriterIRSaveResult | void> => {
    if (!sessionId || !slotId || readOnly) {
      throw new Error(tr('chat.writerIR.saveFailed'));
    }

    if (usesWriterSync) {
      try {
        const result = await syncWriterDocumentSlot(
          sessionId,
          slot.slot_id,
          apiListIndex,
          sourceRevision,
          localDraftVersion,
          sourceDocument,
          document,
          mode,
        );
        const serialized = replaceStructuredArtifactPayload(sourceJson, result.document);
        setSourceJson(serialized);
        // Prefer the client snapshot reference so WriterIRControl can treat the
        // prop update as identity-equal to its in-flight draft and skip a redraw.
        setPayload(document);
        applySavedRevision(
          typeof result.sourceRevision === 'number' ? result.sourceRevision : undefined,
        );
        setLocalDraftVersion(result.draftVersion);
        // Keep the editor mounted: local payload/revision are already authoritative.
        // Session polling will catch up without a hard refresh.
        return {
          ...result,
          document,
        };
      } catch (syncError) {
        onRefresh?.();
        throw syncError;
      }
    }

    const serialized = replaceStructuredArtifactPayload(sourceJson, document);
    const filename = ensureWriterIrFilename(name);
    const file = new File(
      [JSON.stringify(serialized, null, 2)],
      filename,
      { type: 'application/json' },
    );
    const storedPath = await uploadFileInChunks(file);
    const nextValue: Record<string, unknown> = {
      ...(raw && typeof raw === 'object' ? raw : {}),
      path: storedPath,
      filename,
      size: file.size,
    };
    delete nextValue.url;

    const revision = await patchSlotItemValue(
      sessionId, slotId, apiListIndex, nextValue, 'file', mode,
      typeof sourceRevision === 'number' ? sourceRevision : undefined,
      localDraftVersion,
    );
    setSourceJson(serialized);
    setPayload(document);
    applySavedRevision(revision);
    return {
      document,
      sourceRevision: typeof revision === 'number' ? revision : sourceRevision,
    };
  }, [
    apiListIndex,
    applySavedRevision,
    localDraftVersion,
    name,
    onRefresh,
    patchSlotItemValue,
    raw,
    readOnly,
    resolvedSlotId,
    sessionId,
    slot.slot_id,
    slotId,
    sourceJson,
    usesWriterSync,
  ]);

  const handleWriterEditingChange = useCallback((editing: boolean) => {
    setWriterEditing(editing);
    notifyEditing(editingKey, editing);
  }, [editingKey, notifyEditing]);

  const openIRRewrite = useCallback((selection: {
    nodeId: string;
    selectedText: string;
    anchor?: ArtifactRewriteSelection['anchor'];
  }) => {
    if (!canRewriteIR) return;
    setRewriteSelection({
      type: 'ir',
      node_id: selection.nodeId,
      selectedText: selection.selectedText,
      anchor: selection.anchor,
    });
  }, [canRewriteIR]);

  const handleIRRewriteApplied = useCallback((revision?: number, draftVersion?: number) => {
    if (writerDocument && rewritePreview?.selection.type === 'ir') {
      setPayload(updateWriterBlockContent(
        writerDocument,
        rewritePreview.selection.node_id,
        rewritePreview.preview.preview.new_text,
      ));
    }
    applySavedRevision(revision);
    if (typeof draftVersion === 'number') setLocalDraftVersion(draftVersion);
    setRewriteSelection(null);
    setRewritePreview(null);
    setReloadToken((value) => value + 1);
    onRefresh?.();
  }, [applySavedRevision, onRefresh, rewritePreview, writerDocument]);

  const handleIRRewritePreview = useCallback((preview: RewriteSelectionPreview) => {
    if (rewriteSelection?.type !== 'ir') return;
    setRewritePreview({ selection: rewriteSelection, preview });
  }, [rewriteSelection]);

  const rejectIRRewrite = useCallback(() => {
    setRewritePreview(null);
  }, []);

  const handleWriteBackSuccess = useCallback((
    revision: number,
    persisted: RenderedWriterDocument,
    draftVersion: number,
  ) => {
    if (isWriterDocument(persisted)) {
      setPayload(persisted);
    }
    applySavedRevision(revision);
    setLocalDraftVersion(draftVersion);
    onRefresh?.();
  }, [applySavedRevision, onRefresh]);

  const [downloadFormatOpen, setDownloadFormatOpen] = useState(false);
  const writerDocumentCacheContent = useMemo(
    () => (writerDocument ? JSON.stringify(normalizeWriterDocumentForSync(writerDocument)) : ''),
    [writerDocument],
  );
  const openDownloadFormat = useCallback(() => {
    if (writerDocument) {
      setDownloadFormatOpen(true);
      return;
    }
    if (!url) return;
    if (getWorkflowDownloadHost()) {
      void downloadWorkflowFile({ href: url, filename: name }).catch(error => {
        Modal.error({ title: tr('chat.writer.downloadFormatFailed'), content: String(error.message ?? error) });
      });
      return;
    }
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = name;
    anchor.click();
  }, [name, url, writerDocument]);

  useRegisterWriterWriteBack({
    enabled: canWriteBack,
    initialDelivery,
    actionKey: sessionId && slotId ? `${editingKey}:writeback` : undefined,
    flushKey: editingKey,
    sessionId,
    slotId: isWriterWriteBackSlot(resolvedSlotId) ? resolvedSlotId : undefined,
    revision: displayRevision,
    draftVersion: localDraftVersion,
    getLatestRevision,
    writeBackUrl: slot.write_back_url,
    writeBackLocalPath: slot.write_back_local_path,
    provider: slot.provider,
    disabled: writeBackDisabled,
    synced: slot.write_back_state === 'synced_clean',
    onSuccess: handleWriteBackSuccess,
    onConflict: onRefresh,
  });

  useDocumentCopy({
    enabled: writerDocument !== null,
    editingKey, sessionId, slotId: resolvedSlotId, listIndex: apiListIndex,
    revision: displayRevision, draftVersion: localDraftVersion, document: writerDocument,
  });

  useRegisterArtifactDownload({
    enabled: allowDownload && Boolean(writerDocument || url),
    actionKey: sessionId && slotId ? `${editingKey}:download` : undefined,
    label: tr('chat.slots.download'),
    onClick: openDownloadFormat,
  });

  if (!hasSource) {
    return (
      <div className='workflow-slot workflow-slot--text workflow-slot--pending'>
        <span className='workflow-slot__placeholder'>{tr('chat.slots.pendingGeneration')}</span>
      </div>
    );
  }

  if ((loading || resolving) && payload === null) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--pending'>
        <span className='workflow-slot__placeholder'>{tr('common.loading')}</span>
      </div>
    );
  }

  if (payload === null) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--error'>
        <span className='workflow-slot__placeholder'>{error ?? tr('chat.slots.contentLoadFailed')}</span>
        <button
          className='workflow-slot__file-action-btn'
          type='button'
          onClick={() => setReloadToken((value) => value + 1)}
        >
          {tr('common.retry')}
        </button>
      </div>
    );
  }

  return (
    <div className='workflow-slot workflow-slot--artifact'>
      <div className='workflow-slot__artifact-body'>
        {loadedSourceKey !== sourceKey && !error && payload === null && (
          <div className='writer-ir__notice writer-ir__notice--warning' role='status'>
            {tr('chat.writerIR.refreshing')}
          </div>
        )}
        {error && loadedSourceKey !== sourceKey && (
          <div className='writer-ir__notice writer-ir__notice--error' role='alert'>
            <span>{tr('chat.writerIR.refreshFailed')}</span>
            <button
              className='workflow-slot__file-action-btn'
              type='button'
              onClick={() => setReloadToken((value) => value + 1)}
            >
              {tr('common.retry')}
            </button>
          </div>
        )}
        {writerDocument ? (
          <WriterIRControl
            document={writerDocument}
            sourceRevision={displayRevision}
            readOnly={!canEditWriterIR}
            editingKey={editingKey}
            writerCheckpoints={isWriterWriteBackSlot(resolvedSlotId ?? '')}
            initialWorkingDraft={slot.change_source === 'human' && isWriterWriteBackSlot(resolvedSlotId ?? '')}
            onSave={canEditWriterIR ? handleSaveWriterDocument : undefined}
            onEditingChange={handleWriterEditingChange}
            onRewriteSelection={canRewriteIR ? openIRRewrite : undefined}
            rewriteDialogOpen={rewriteSelection !== null}
            rewritePreview={rewritePreview?.selection.type === 'ir' ? {
              nodeId: rewritePreview.selection.node_id,
              sessionId: sessionId ?? '',
              slotId: slotId ?? '',
              listIndex: apiListIndex,
              preview: rewritePreview.preview,
            } : null}
            onRewritePreviewApplied={handleIRRewriteApplied}
            onRewritePreviewRejected={rejectIRRewrite}
          />
        ) : (
          <>
            <ArtifactSourceButton value={payload} />
            <WriterArtifactContent slotId={resolvedSlotId} data={payload} hideDownload={!allowDownload} />
          </>
        )}
      </div>
      <WriterWriteBackSummary slot={slot} revision={displayRevision} />
      <div className='workflow-slot__artifact-footer'>
        <div className='workflow-slot__artifact-footer-left'>
          {showVersionBadge && !writerEditing && (
            <SlotVersionPopover
              sessionId={sessionId!}
              slotId={slotId!}
              listIndex={apiListIndex}
              revisionCount={displayRevisionCount!}
              currentRevision={displayRevision}
              currentVersionNumber={slot.version_number}
              editingKey={editingKey}
              currentValue={slot.artifact_value}
              currentChangeSource={slot.change_source}
              contentType='json'
              onRollbackDone={onRefresh}
            />
          )}
        </div>
      </div>
      <ArtifactRewriteDialog
        open={rewriteSelection !== null}
        sessionId={sessionId ?? ''}
        slotId={slotId ?? ''}
        listIndex={apiListIndex}
        baseRevision={displayRevision}
        baseDraftVersion={localDraftVersion}
        selection={rewriteSelection}
        onClose={() => setRewriteSelection(null)}
        onApplied={handleIRRewriteApplied}
        onPreviewReady={handleIRRewritePreview}
      />
      {writerDocument && (
        <WriterDownloadFormatDialog
          open={downloadFormatOpen}
          onOpenChange={setDownloadFormatOpen}
          markdown={{
            filename: writerMarkdownFilename(name, writerDocument.title),
            mimeType: 'text/markdown;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:markdown', writerDocumentCacheContent),
            conversionSource: writerDocumentCacheContent,
            conversionSourceFormat: 'writer_document',
          }}
          lmd={{
            filename: writerLmdFilename(name, writerDocument.title),
            mimeType: 'application/json;charset=utf-8',
            cacheKey: writerDownloadCacheKey('writer-document:lmd', writerDocumentCacheContent),
            conversionSource: writerDocumentCacheContent,
            conversionSourceFormat: 'writer_document',
          }}
        />
      )}
    </div>
  );
}

interface SlotInlineStructuredProps {
  slot: SlotRevision;
  sessionId?: string;
  slotId?: string;
  revisionCount?: number;
  onRefresh?: () => void;
  readOnly?: boolean;
}

function SlotInlineStructured({
  slot,
  sessionId,
  slotId,
  revisionCount,
  onRefresh,
  readOnly,
}: SlotInlineStructuredProps) {
  const allowDownload = useContext(SlotDownloadContext);
  const payload = getInlineStructuredArtifactPayload(slot);
  const { patchSlotItemValue } = useWorkflowStore();
  const mediaLibrary = useWriterMediaLibrary(sessionId);
  const { setEditing: notifyEditing } = useContext(SlotEditingContext);
  const [writerEditing, setWriterEditing] = useState(false);
  const [rewriteSelection, setRewriteSelection] = useState<ArtifactRewriteSelection | null>(null);
  const [rewritePreview, setRewritePreview] = useState<{
    selection: ArtifactRewriteSelection;
    preview: RewriteSelectionPreview;
  } | null>(null);
  const [localRevision, setLocalRevision] = useState(slot.revision);
  const [localDraftVersion, setLocalDraftVersion] = useState(slot.draft_version);
  const [localRevisionCount, setLocalRevisionCount] = useState<number | undefined>(revisionCount);
  const apiListIndex = slot.list_index ?? -1;
  const resolvedSlotId = slotId ?? slot.slot;
  const writerDocument = useMemo(() => isWriterDocument(payload)
    ? restoreWriterInternalReferenceDisplayText(
      restoreLegacyWriterImageReference(payload, mediaLibrary),
    )
    : null, [mediaLibrary, payload]);

  const usesWriterSync = !isWriterWriteBackSlot(resolvedSlotId)
    && apiListIndex === -1
    && hasProviderTarget(writerDocument);
  const displayRevision = localRevision ?? slot.revision;
  const displayRevisionCount = localRevisionCount ?? revisionCount;
  const hasFeishuWriteBackTarget = isWriterWriteBackSlot(resolvedSlotId)
    && Boolean(sessionId)
    && apiListIndex === -1
    && !readOnly
    && slot.write_back_ready === true
    && typeof displayRevision === 'number'
    && displayRevision > 0;
  const initialDelivery = slot.write_back_state === 'initial_delivery';
  const canWriteBack = hasFeishuWriteBackTarget
    && (initialDelivery || slot.write_back_state === 'synced_clean' || slot.write_back_state === 'synced_dirty');
  const writeBackDisabled = isWriterWriteBackDisabled(
    slot,
    canWriteBack,
    displayRevision,
    writerEditing,
  );
  const canEditWriterIR = Boolean(sessionId && slotId)
    && !readOnly
    && writerDocument !== null;
  const editingKey = `${sessionId}:${slotId}:${apiListIndex}:writer-ir`;
  const showVersionBadge =
    displayRevisionCount !== undefined && displayRevisionCount > 0 && Boolean(sessionId && slotId);
  const canRewriteIR = Boolean(sessionId && slotId)
    && !readOnly
    && writerDocument !== null
    && typeof displayRevision === 'number'
    && displayRevision > 0
    && rewriteSelection === null
    && rewritePreview === null;
  const [downloadFormatOpen, setDownloadFormatOpen] = useState(false);
  const writerDocumentCacheContent = useMemo(
    () => (writerDocument ? JSON.stringify(normalizeWriterDocumentForSync(writerDocument)) : ''),
    [writerDocument],
  );

  const applySavedRevision = useCallback((revision?: number) => {
    if (typeof revision !== 'number' || revision <= 0) return;
    setLocalRevision((prev) => (prev === undefined || revision > prev ? revision : prev));
    setLocalRevisionCount((prev) => Math.max(prev ?? 0, revisionCount ?? 0, revision));
  }, [revisionCount]);

  useEffect(() => {
    if (typeof slot.revision === 'number' && slot.revision > 0) {
      setLocalRevision((prev) => (prev === undefined || slot.revision >= prev ? slot.revision : prev));
    }
  }, [slot.revision]);

  useEffect(() => {
    setLocalDraftVersion(slot.draft_version);
  }, [slot.draft_version]);

  useEffect(() => {
    if (typeof revisionCount === 'number' && revisionCount > 0) {
      setLocalRevisionCount((prev) => (prev === undefined || revisionCount >= prev ? revisionCount : prev));
    }
  }, [revisionCount]);

  const handleSaveWriterDocument = useCallback(async (
    sourceDocument: WriterDocument,
    document: WriterDocument,
    sourceRevision?: string | number,
    mode: WriterIRSaveMode = 'checkpoint',
  ): Promise<WriterIRSaveResult | void> => {
    if (!sessionId || !slotId || readOnly) {
      throw new Error(tr('chat.writerIR.saveFailed'));
    }
    if (usesWriterSync) {
      try {
        const result = await syncWriterDocumentSlot(
          sessionId,
          slot.slot_id,
          apiListIndex,
          sourceRevision,
          localDraftVersion,
          sourceDocument,
          document,
          mode,
        );
        applySavedRevision(
          typeof result.sourceRevision === 'number' ? result.sourceRevision : undefined,
        );
        setLocalDraftVersion(result.draftVersion);
        // Avoid hard session refresh; WriterIRControl already applied the result.
        return result;
      } catch (syncError) {
        onRefresh?.();
        throw syncError;
      }
    }
    const serialized = replaceStructuredArtifactPayload(slot.artifact_value, document);
    const revision = await patchSlotItemValue(
      sessionId, slotId, apiListIndex, serialized, 'json', mode,
      typeof sourceRevision === 'number' ? sourceRevision : undefined,
      localDraftVersion,
    );
    applySavedRevision(revision);
    return {
      document,
      sourceRevision: typeof revision === 'number' ? revision : sourceRevision,
    };
  }, [
    apiListIndex,
    applySavedRevision,
    localDraftVersion,
    onRefresh,
    patchSlotItemValue,
    readOnly,
    resolvedSlotId,
    sessionId,
    slot,
    slotId,
    usesWriterSync,
  ]);

  const handleWriterEditingChange = useCallback((editing: boolean) => {
    setWriterEditing(editing);
    notifyEditing(editingKey, editing);
  }, [editingKey, notifyEditing]);

  const openIRRewrite = useCallback((selection: {
    nodeId: string;
    selectedText: string;
    anchor?: ArtifactRewriteSelection['anchor'];
  }) => {
    if (!canRewriteIR) return;
    setRewriteSelection({
      type: 'ir',
      node_id: selection.nodeId,
      selectedText: selection.selectedText,
      anchor: selection.anchor,
    });
  }, [canRewriteIR]);

  const handleIRRewriteApplied = useCallback((revision?: number, draftVersion?: number) => {
    applySavedRevision(revision);
    if (typeof draftVersion === 'number') setLocalDraftVersion(draftVersion);
    setRewriteSelection(null);
    setRewritePreview(null);
    onRefresh?.();
  }, [applySavedRevision, onRefresh]);

  const handleIRRewritePreview = useCallback((preview: RewriteSelectionPreview) => {
    if (rewriteSelection?.type !== 'ir') return;
    setRewritePreview({ selection: rewriteSelection, preview });
  }, [rewriteSelection]);

  const rejectIRRewrite = useCallback(() => {
    setRewritePreview(null);
  }, []);

  const handleWriteBackSuccess = useCallback((
    revision: number,
    _persisted: RenderedWriterDocument,
    draftVersion: number,
  ) => {
    applySavedRevision(revision);
    setLocalDraftVersion(draftVersion);
    onRefresh?.();
  }, [applySavedRevision, onRefresh]);

  useRegisterWriterWriteBack({
    enabled: canWriteBack,
    initialDelivery,
    actionKey: sessionId && slotId ? `${editingKey}:writeback` : undefined,
    flushKey: editingKey,
    sessionId,
    slotId: isWriterWriteBackSlot(resolvedSlotId) ? resolvedSlotId : undefined,
    revision: displayRevision,
    draftVersion: localDraftVersion,
    writeBackUrl: slot.write_back_url,
    writeBackLocalPath: slot.write_back_local_path,
    provider: slot.provider,
    disabled: writeBackDisabled,
    synced: slot.write_back_state === 'synced_clean',
    onSuccess: handleWriteBackSuccess,
    onConflict: onRefresh,
  });

  useDocumentCopy({
    enabled: writerDocument !== null,
    editingKey, sessionId, slotId: resolvedSlotId, listIndex: apiListIndex,
    revision: displayRevision, draftVersion: localDraftVersion, document: writerDocument,
  });

  useRegisterArtifactDownload({
    enabled: allowDownload && Boolean(writerDocument),
    actionKey: sessionId && slotId ? `${editingKey}:download` : undefined,
    label: tr('chat.slots.download'),
    onClick: () => setDownloadFormatOpen(true),
  });

  if (payload === null) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--error'>
        <span className='workflow-slot__placeholder'>{tr('chat.slots.contentLoadFailed')}</span>
      </div>
    );
  }

  return (
    <div className='workflow-slot workflow-slot--artifact'>
      <div className='workflow-slot__artifact-body'>
        {writerDocument ? (
          <WriterIRControl
            document={writerDocument}
            sourceRevision={displayRevision}
            readOnly={!canEditWriterIR}
            editingKey={editingKey}
            writerCheckpoints={isWriterWriteBackSlot(resolvedSlotId ?? '')}
            initialWorkingDraft={slot.change_source === 'human' && isWriterWriteBackSlot(resolvedSlotId ?? '')}
            onSave={canEditWriterIR ? handleSaveWriterDocument : undefined}
            onEditingChange={handleWriterEditingChange}
            onRewriteSelection={canRewriteIR ? openIRRewrite : undefined}
            rewriteDialogOpen={rewriteSelection !== null}
            rewritePreview={rewritePreview?.selection.type === 'ir' ? {
              nodeId: rewritePreview.selection.node_id,
              sessionId: sessionId ?? '',
              slotId: slotId ?? '',
              listIndex: apiListIndex,
              preview: rewritePreview.preview,
            } : null}
            onRewritePreviewApplied={handleIRRewriteApplied}
            onRewritePreviewRejected={rejectIRRewrite}
          />
        ) : (
          <>
            <ArtifactSourceButton value={payload} />
            <WriterArtifactContent slotId={resolvedSlotId} data={payload} hideDownload={!allowDownload} />
          </>
        )}
      </div>
      <WriterWriteBackSummary slot={slot} revision={displayRevision} />
      <div className='workflow-slot__artifact-footer'>
        <div className='workflow-slot__artifact-footer-left'>
          {showVersionBadge && !writerEditing && (
            <SlotVersionPopover
              sessionId={sessionId!}
              slotId={slotId!}
              listIndex={apiListIndex}
              revisionCount={displayRevisionCount!}
              currentRevision={displayRevision}
              currentVersionNumber={slot.version_number}
              editingKey={editingKey}
              currentValue={slot.artifact_value}
              currentChangeSource={slot.change_source}
              contentType='json'
              onRollbackDone={onRefresh}
            />
          )}
        </div>
      </div>
      <ArtifactRewriteDialog
        open={rewriteSelection !== null}
        sessionId={sessionId ?? ''}
        slotId={slotId ?? ''}
        listIndex={apiListIndex}
        baseRevision={displayRevision}
        baseDraftVersion={localDraftVersion}
        selection={rewriteSelection}
        onClose={() => setRewriteSelection(null)}
        onApplied={handleIRRewriteApplied}
        onPreviewReady={handleIRRewritePreview}
      />
      {writerDocument && (
        <WriterDownloadFormatDialog
          open={downloadFormatOpen}
          onOpenChange={setDownloadFormatOpen}
          markdown={{
            filename: writerMarkdownFilename(slot.caption || resolvedSlotId, writerDocument.title),
            mimeType: 'text/markdown;charset=utf-8',
            cacheKey: writerDownloadCacheKey('inline-writer-document:markdown', writerDocumentCacheContent),
            conversionSource: writerDocumentCacheContent,
            conversionSourceFormat: 'writer_document',
          }}
          lmd={{
            filename: writerLmdFilename(slot.caption || resolvedSlotId, writerDocument.title),
            mimeType: 'application/json;charset=utf-8',
            cacheKey: writerDownloadCacheKey('inline-writer-document:lmd', writerDocumentCacheContent),
            conversionSource: writerDocumentCacheContent,
            conversionSourceFormat: 'writer_document',
          }}
        />
      )}
    </div>
  );
}

interface SlotMarkdownFileProps {
  slot: SlotRevision;
  originalFileSlot?: SlotRevision;
  sessionId?: string;
  slotId?: string;
  revisionCount?: number;
  onRefresh?: () => void;
  readOnly?: boolean;
}

/** Displays the temporary Markdown emitted by a Writer Task SSE stream. */
export function SlotMarkdownStream({ stream }: { stream: TaskArtifactStream }) {
  const content = stream.final_content ?? stream.content;
  const isAborted = stream.state === 'aborted';
  const showError = isAborted && !content;
  const bodyRef = useRef<HTMLDivElement>(null);
  const autoFollowRef = useRef(true);
  const status = isAborted
    ? stream.message || tr('chat.slots.contentLoadFailed')
    : stream.final_content_error || (stream.state === 'streaming'
      ? tr('chat.slots.inProgress')
      : tr('common.loading'));

  useEffect(() => {
    autoFollowRef.current = true;
  }, [stream.stream_id]);

  useEffect(() => {
    if (!content || !autoFollowRef.current) return undefined;
    const frame = window.requestAnimationFrame(() => {
      const body = bodyRef.current;
      if (!body || !autoFollowRef.current) return;
      body.scrollTop = body.scrollHeight;
    });
    return () => window.cancelAnimationFrame(frame);
  }, [content, stream.stream_id]);

  const handleScroll = useCallback((event: React.UIEvent<HTMLDivElement>) => {
    const body = event.currentTarget;
    const distanceToBottom = body.scrollHeight - body.scrollTop - body.clientHeight;
    autoFollowRef.current = distanceToBottom <= 24;
  }, []);

  return (
    <div className={`workflow-slot workflow-slot--artifact workflow-slot--artifact-stream${showError ? ' workflow-slot--error' : ''}`}>
      <div className='workflow-slot__artifact-stream-status' role='status' aria-live='polite'>
        {!isAborted && stream.state === 'streaming' && (
          <span className='workflow-slot__artifact-stream-cursor' aria-hidden='true' />
        )}
        <span>{status}</span>
      </div>
      {content ? (
        <div
          ref={bodyRef}
          className='workflow-slot__artifact-body'
          onScroll={handleScroll}
        >
          <div className='writer-artifact__markdown'>
            <MarkdownViewer>{content}</MarkdownViewer>
          </div>
        </div>
      ) : null}
    </div>
  );
}

function SlotMarkdownFile({
  slot,
  originalFileSlot,
  sessionId,
  slotId,
  revisionCount,
  onRefresh,
  readOnly,
}: SlotMarkdownFileProps) {
  const allowDownload = useContext(SlotDownloadContext);
  const raw = slot.artifact_value;
  const name: string = raw?.filename ?? raw?.name ?? slotId ?? slot.slot;
  const resolvedSlotId = slotId ?? slot.slot;
  const usesWriterMarkdownSourceProfile =
    slot.editor_profile === 'writer-markdown-source' && resolvedSlotId === 'source_document';
  const [reloadToken, setReloadToken] = useState(0);
  const { url, resolving, hasSource } = useArtifactFileUrl(raw, `${slot.revision}:${reloadToken}`);
  const originalRaw = originalFileSlot?.artifact_value;
  const { url: originalUrl } = useArtifactFileUrl(originalRaw);
  const { patchSlotItemValue } = useWorkflowStore();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [content, setContent] = useState('');
  const [downloadMarkdownContent, setDownloadMarkdownContent] = useState('');
  const [downloadFormatOpen, setDownloadFormatOpen] = useState(false);
  const [currentValue, setCurrentValue] = useState(raw);
  const [localRevision, setLocalRevision] = useState(slot.revision);
  const [localDraftVersion, setLocalDraftVersion] = useState(slot.draft_version);
  const [localRevisionCount, setLocalRevisionCount] = useState<number | undefined>(revisionCount);
  const [rewriteSelection, setRewriteSelection] = useState<ArtifactRewriteSelection | null>(null);
  const [rewritePreview, setRewritePreview] = useState<{
    selection: ArtifactRewriteSelection;
    preview: RewriteSelectionPreview;
  } | null>(null);
  const [renderedSelection, setRenderedSelection] = useState<MarkdownSelection | null>(null);
  const [sourceMediaURLs, setSourceMediaURLs] = useState<Record<string, string>>();
  const [sourceMediaResolving, setSourceMediaResolving] = useState(
    usesWriterMarkdownSourceProfile,
  );
  const markdownPreviewRef = useRef<HTMLDivElement>(null);
  const resolveSourceMarkdownImage = useCallback<MarkdownImageResolver>(
    (imageURL) => resolveMarkdownImageUrlFromMap(imageURL, sourceMediaURLs),
    [sourceMediaURLs],
  );

  useEffect(() => {
    if (!usesWriterMarkdownSourceProfile || !sessionId) {
      setSourceMediaURLs(undefined);
      setSourceMediaResolving(false);
      return;
    }
    let active = true;
    const controller = new AbortController();
    setSourceMediaResolving(true);
    WorkflowSessionApi().renderWriterDocument(
      sessionId,
      'source_document',
      { signal: controller.signal, silentError: true } as never,
    ).then((response) => {
      if (!active) return;
      const result = response?.data?.data;
      setSourceMediaURLs(
        response?.data?.code === 0 && isRenderedWriterDocument(result)
          ? result.media_urls
          : undefined,
      );
      setSourceMediaResolving(false);
    }).catch(() => {
      if (!active || controller.signal.aborted) return;
      setSourceMediaURLs(undefined);
      setSourceMediaResolving(false);
    });
    return () => {
      active = false;
      controller.abort();
    };
  }, [sessionId, slot.revision, usesWriterMarkdownSourceProfile]);

  useEffect(() => {
    if (!hasSource) {
      setLoading(false);
      setError(localizeErrorCode('2000509'));
      return;
    }
    if (resolving || !url) {
      return;
    }

    const controller = new AbortController();
    setLoading(true);
    setError(null);

    fetch(url, { signal: controller.signal })
      .then((response) => {
        if (!response.ok) {
          throw new Error(localizeErrorCode('2000509'));
        }
        return response.text();
      })
      .then((text) => {
        if (isSpaFallbackHtml(text)) {
          throw new Error('invalid artifact content');
        }
        setContent(text);
        setDownloadMarkdownContent(text);
        setLoading(false);
      })
      .catch((fetchError: unknown) => {
        if (fetchError instanceof DOMException && fetchError.name === 'AbortError') return;
        setError(localizeErrorCode('2000509'));
        setLoading(false);
      });

    return () => {
      controller.abort();
    };
  }, [hasSource, resolving, url]);

  useEffect(() => {
    if (slot.revision < localRevision) return;
    setLocalRevision(slot.revision);
    setLocalDraftVersion(slot.draft_version);
    setCurrentValue(raw);
  }, [localRevision, raw, slot.draft_version, slot.revision]);

  useEffect(() => {
    if (typeof revisionCount !== 'number') return;
    setLocalRevisionCount((previous) => Math.max(previous ?? 0, revisionCount));
  }, [revisionCount]);

  const apiListIndex = slot.list_index ?? -1;
  const displayRevision = localRevision;
  const displayRevisionCount = localRevisionCount ?? revisionCount;
  const showVersionBadge =
    displayRevisionCount !== undefined && displayRevisionCount > 0 && Boolean(sessionId && slotId);
  const initialDelivery = slot.write_back_state === 'initial_delivery';
  const canWriteBack = isWriterWriteBackSlot(resolvedSlotId)
    && Boolean(sessionId)
    && apiListIndex === -1
    && !readOnly
    && slot.write_back_ready === true
    && typeof displayRevision === 'number'
    && displayRevision > 0
    && (initialDelivery || slot.write_back_state === 'synced_clean' || slot.write_back_state === 'synced_dirty');
  const writeBackDisabled = isWriterWriteBackDisabled(slot, canWriteBack, displayRevision);

  const canRewriteMarkdown = Boolean(sessionId && slotId)
    && !readOnly
    && typeof displayRevision === 'number'
    && displayRevision > 0
    && rewriteSelection === null
    && rewritePreview === null;
  const canEditMarkdown = Boolean(sessionId && slotId)
    && !readOnly;

  useEffect(() => {
    if (!canEditMarkdown) setDownloadMarkdownContent(content);
  }, [canEditMarkdown, content]);

  const downloadMarkdown = useCallback(() => {
    setDownloadFormatOpen(true);
  }, []);

  const markdownFilename = useMemo(() => writerMarkdownFilename(name), [name]);
  const downloadArticleTitle = useMemo(
    () => writerMarkdownTitle(downloadMarkdownContent),
    [downloadMarkdownContent],
  );
  const downloadMarkdownFilename = useMemo(
    () => writerMarkdownFilename(name, downloadArticleTitle),
    [downloadArticleTitle, name],
  );
  const lmdFilename = useMemo(
    () => writerLmdFilename(name, downloadArticleTitle),
    [downloadArticleTitle, name],
  );
  const latexFilename = useMemo(
    () => writerLatexFilename(name, downloadArticleTitle),
    [downloadArticleTitle, name],
  );
  const markdownCacheKey = useMemo(
    () => writerDownloadCacheKey('markdown-file:markdown', downloadMarkdownContent),
    [downloadMarkdownContent],
  );
  const lmdCacheKey = useMemo(
    () => writerDownloadCacheKey('markdown-file:lmd', downloadMarkdownContent),
    [downloadMarkdownContent],
  );
  const latexCacheKey = useMemo(
    () => writerDownloadCacheKey('markdown-file:latex', downloadMarkdownContent),
    [downloadMarkdownContent],
  );
  const canUseOriginalLmd = Boolean(originalUrl && downloadMarkdownContent === content);
  const handleEditorContentChange = useCallback((markdown: string) => {
    setDownloadMarkdownContent(markdown);
  }, []);

  const saveMarkdown = useCallback(async (
    markdown: string,
    baseRevision: number,
    mode: MarkdownSaveMode = 'checkpoint',
  ) => {
    if (!sessionId || !slotId || readOnly) {
      throw new Error(tr('chat.writerMarkdown.saveFailed'));
    }
    if (
      usesWriterMarkdownSourceProfile
      && mode === 'draft'
      && markdown === content
    ) {
      return { markdown, revision: baseRevision };
    }
    const filename = markdownFilename;
    const file = new File([markdown], filename, { type: 'text/markdown;charset=utf-8' });
    const storedPath = await uploadFileInChunks(file);
    const nextValue: Record<string, unknown> = {
      ...(raw && typeof raw === 'object' ? raw : {}),
      path: storedPath,
      filename,
      size: file.size,
      document_format: 'markdown',
    };
    delete nextValue.url;

    const revision = await patchSlotItemValue(
      sessionId,
      slotId,
      apiListIndex,
      nextValue,
      'file',
      usesWriterMarkdownSourceProfile || isWriterWriteBackSlot(resolvedSlotId) ? mode : 'checkpoint',
      baseRevision,
      localDraftVersion,
    );
    setContent(markdown);
    setCurrentValue(nextValue);
    if (typeof revision === 'number' && revision > 0) {
      setLocalRevision(revision);
      setLocalRevisionCount((previous) => Math.max(previous ?? 0, revisionCount ?? 0, revision));
    }
    return { markdown, revision };
  }, [apiListIndex, content, localDraftVersion, markdownFilename, patchSlotItemValue, raw, readOnly, resolvedSlotId, revisionCount, sessionId, slotId, usesWriterMarkdownSourceProfile]);

  const refreshMarkdown = useCallback(() => {
    setReloadToken((value) => value + 1);
    onRefresh?.();
  }, [onRefresh]);

  const openMarkdownRewrite = useCallback((selection: MarkdownSelection) => {
    if (!canRewriteMarkdown || !selection.text.trim()) return;
    setRewriteSelection({
      type: 'markdown',
      selected_text: selection.text.trim(),
      selectedText: selection.text.trim(),
      anchor: selection.anchor,
      paragraph: selection.paragraph,
      startOffset: selection.startOffset,
      sourceRange: selection.sourceRange,
    });
  }, [canRewriteMarkdown]);

  const recordRenderedMarkdownSelection = useCallback(() => {
    const root = markdownPreviewRef.current;
    setRenderedSelection(root ? selectedMarkdownParagraph(root) : null);
  }, []);

  useEffect(() => {
    if (!canRewriteMarkdown || canEditMarkdown) return undefined;
    document.addEventListener('selectionchange', recordRenderedMarkdownSelection);
    return () => document.removeEventListener('selectionchange', recordRenderedMarkdownSelection);
  }, [canEditMarkdown, canRewriteMarkdown, recordRenderedMarkdownSelection]);

  const handleMarkdownRewriteApplied = useCallback((revision?: number, draftVersion?: number) => {
    if (typeof revision === 'number' && revision > 0) {
      setLocalRevision(revision);
      setLocalRevisionCount((previous) => Math.max(previous ?? 0, revisionCount ?? 0, revision));
    }
    if (typeof draftVersion === 'number') setLocalDraftVersion(draftVersion);
    setRewriteSelection(null);
    setRewritePreview(null);
    setRenderedSelection(null);
    refreshMarkdown();
  }, [refreshMarkdown, revisionCount]);

  const handleMarkdownRewritePreview = useCallback((preview: RewriteSelectionPreview) => {
    if (!rewriteSelection?.paragraph) return;
    setRewritePreview({ selection: rewriteSelection, preview });
    setRenderedSelection(null);
  }, [rewriteSelection]);

  const rejectMarkdownRewrite = useCallback(() => {
    setRewritePreview(null);
  }, []);

  const markdownEditingKey = sessionId && slotId
    ? `${sessionId}:${slotId}:${apiListIndex}:markdown`
    : undefined;

  const handleMarkdownWriteBackSuccess = useCallback((
    revision: number,
    _document: RenderedWriterDocument,
    draftVersion: number,
  ) => {
    setLocalRevision(revision);
    setLocalDraftVersion(draftVersion);
    onRefresh?.();
  }, [onRefresh]);

  useDocumentCopy({
    enabled: !loading && !error,
    editingKey: markdownEditingKey, sessionId, slotId: resolvedSlotId, listIndex: apiListIndex,
    revision: displayRevision, draftVersion: localDraftVersion, document: content,
    sourceKey: readOnly ? (typeof raw === 'string' ? raw : raw?.path ?? raw?.url) : undefined,
  });

  useRegisterWriterWriteBack({
    enabled: canWriteBack,
    initialDelivery,
    actionKey: markdownEditingKey ? `${markdownEditingKey}:writeback` : undefined,
    flushKey: markdownEditingKey,
    sessionId,
    slotId: isWriterWriteBackSlot(resolvedSlotId) ? resolvedSlotId : undefined,
    revision: displayRevision,
    draftVersion: localDraftVersion,
    writeBackUrl: slot.write_back_url,
    writeBackLocalPath: slot.write_back_local_path,
    provider: slot.provider,
    disabled: writeBackDisabled,
    synced: slot.write_back_state === 'synced_clean',
    onSuccess: handleMarkdownWriteBackSuccess,
    onConflict: onRefresh,
  });

  if (!hasSource) {
    return (
      <div className='workflow-slot workflow-slot--text workflow-slot--pending'>
        <span className='workflow-slot__placeholder'>{tr('chat.slots.pendingGeneration')}</span>
      </div>
    );
  }

  if (loading || resolving || sourceMediaResolving) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--pending'>
        <span className='workflow-slot__placeholder'>{tr('common.loading')}</span>
      </div>
    );
  }

  if (error || !content.trim()) {
    return (
      <div className='workflow-slot workflow-slot--artifact workflow-slot--error'>
        <span className='workflow-slot__placeholder'>{error ?? tr('chat.slots.contentLoadFailed')}</span>
        <button
          className='workflow-slot__file-action-btn'
          type='button'
          onClick={refreshMarkdown}
        >
          {tr('common.retry')}
        </button>
      </div>
    );
  }

  return (
    <div className='workflow-slot workflow-slot--artifact'>
      <div className='writer-artifact__output-toolbar' hidden={canEditMarkdown && !allowDownload && !readOnly}>
        {!canEditMarkdown && <ArtifactSourceButton value={content} />}
        {readOnly && (
          <span className='writer-artifact__readonly-badge' role='status'>
            <span aria-hidden='true'>🔒</span>
            {tr('chat.writerMarkdown.readOnly')}
          </span>
        )}
        {!canEditMarkdown && allowDownload && (
          <WriterDownloadFormatButton
            markdown={{
              filename: downloadMarkdownFilename,
              content: downloadMarkdownContent,
              mimeType: 'text/markdown;charset=utf-8',
              cacheKey: markdownCacheKey,
            }}
            lmd={canUseOriginalLmd ? {
              filename: lmdFilename,
              href: originalUrl!,
            } : {
              filename: lmdFilename,
              mimeType: 'application/json;charset=utf-8',
              cacheKey: lmdCacheKey,
              conversionSource: downloadMarkdownContent,
              conversionSourceFormat: 'markdown',
            }}
            latex={{
              filename: latexFilename,
              mimeType: 'application/x-tex;charset=utf-8',
              cacheKey: latexCacheKey,
              conversionSource: downloadMarkdownContent,
              conversionSourceFormat: 'markdown',
            }}
          />
        )}
      </div>
      <div className={`workflow-slot__artifact-body${canEditMarkdown ? ' workflow-slot__artifact-body--markdown' : ''}`}>
        {canEditMarkdown ? (
          <MarkdownArtifactEditor
            markdown={content}
            writerCheckpoints={isWriterWriteBackSlot(resolvedSlotId)}
            initialWorkingDraft={slot.change_source === 'human' && isWriterWriteBackSlot(resolvedSlotId)}
            resolveImageUrl={
              usesWriterMarkdownSourceProfile ? resolveSourceMarkdownImage : undefined
            }
            sourceRevision={displayRevision}
            editingKey={markdownEditingKey}
            onSave={saveMarkdown}
            onRefresh={refreshMarkdown}
            onDownload={allowDownload ? downloadMarkdown : undefined}
            onContentChange={handleEditorContentChange}
            onRewriteSelection={rewriteSelection || rewritePreview ? undefined : openMarkdownRewrite}
            rewriteUnavailableReason={rewriteSelection || rewritePreview || canRewriteMarkdown
              ? undefined
              : tr('chat.artifactRewrite.revisionUnavailable')}
            rewriteDialogOpen={rewriteSelection !== null}
            rewritePreview={rewritePreview?.selection.paragraph ? {
              paragraph: rewritePreview.selection.paragraph,
              startOffset: rewritePreview.selection.startOffset,
              sessionId: sessionId ?? '',
              slotId: slotId ?? '',
              listIndex: apiListIndex,
              preview: rewritePreview.preview,
            } : null}
            onRewritePreviewApplied={handleMarkdownRewriteApplied}
            onRewritePreviewRejected={rejectMarkdownRewrite}
          />
        ) : (
          <div
            ref={markdownPreviewRef}
            onMouseUp={recordRenderedMarkdownSelection}
            onKeyUp={recordRenderedMarkdownSelection}
            tabIndex={canRewriteMarkdown ? 0 : undefined}
          >
            {resolvedSlotId === 'writing_output_md' ? (
              <WriterArtifactContent slotId='writing_output' data={{ content }} hideDownload />
            ) : (
              <div className='writer-artifact__markdown'>
                <MarkdownViewer
                  resolveImageUrl={
                    usesWriterMarkdownSourceProfile ? resolveSourceMarkdownImage : undefined
                  }
                >
                  {content}
                </MarkdownViewer>
              </div>
            )}
          </div>
        )}
      </div>
      {canRewriteMarkdown && renderedSelection && (
        <ArtifactRewriteSelectionAction
          anchor={renderedSelection.anchor}
          label={renderedSelection.supported
            ? tr('chat.artifactRewrite.action')
            : tr('chat.artifactRewrite.singleParagraphHint')}
          disabled={!renderedSelection.supported}
          onActivate={() => openMarkdownRewrite(renderedSelection)}
          onDismiss={() => setRenderedSelection(null)}
        />
      )}
      <WriterWriteBackSummary slot={slot} revision={displayRevision} />
      <div className='workflow-slot__artifact-footer'>
        <div className='workflow-slot__artifact-footer-left'>
          {showVersionBadge && (
            <SlotVersionPopover
              sessionId={sessionId!}
              slotId={slotId!}
              listIndex={apiListIndex}
              revisionCount={displayRevisionCount!}
              currentRevision={displayRevision}
              editingKey={markdownEditingKey}
              currentValue={currentValue}
              currentChangeSource={slot.change_source}
              contentType='file'
              onRollbackDone={onRefresh}
            />
          )}
        </div>
      </div>
      <ArtifactRewriteDialog
        open={rewriteSelection !== null}
        sessionId={sessionId ?? ''}
        slotId={slotId ?? ''}
        listIndex={apiListIndex}
        baseRevision={displayRevision}
        baseDraftVersion={localDraftVersion}
        selection={rewriteSelection}
        onClose={() => setRewriteSelection(null)}
        onApplied={handleMarkdownRewriteApplied}
        onPreviewReady={handleMarkdownRewritePreview}
      />
      {canEditMarkdown && allowDownload && (
        <WriterDownloadFormatDialog
          open={downloadFormatOpen}
          onOpenChange={setDownloadFormatOpen}
          markdown={{
            filename: downloadMarkdownFilename,
            content: downloadMarkdownContent,
            mimeType: 'text/markdown;charset=utf-8',
            cacheKey: markdownCacheKey,
          }}
          lmd={canUseOriginalLmd ? {
            filename: lmdFilename,
            href: originalUrl!,
          } : {
            filename: lmdFilename,
            mimeType: 'application/json;charset=utf-8',
            cacheKey: lmdCacheKey,
            conversionSource: downloadMarkdownContent,
            conversionSourceFormat: 'markdown',
          }}
          latex={{
            filename: latexFilename,
            mimeType: 'application/x-tex;charset=utf-8',
            cacheKey: latexCacheKey,
            conversionSource: downloadMarkdownContent,
            conversionSourceFormat: 'markdown',
          }}
        />
      )}
    </div>
  );
}

export function SlotFile({ slot, sessionId, slotId, revisionCount, onRefresh, readOnly }: SlotFileProps) {
  const allowDownload = useContext(SlotDownloadContext);
  const raw = slot.artifact_value;
  const rawPath: string = raw?.url ?? raw?.path ?? '';
  const url: string = rawPath ? resolveCoreAssetUrl(rawPath) : '';
  const name: string = raw?.filename ?? raw?.name ?? slot.slot;
  const size: number | undefined = raw?.size;
  const textSource = String(raw?.mime_type ?? slot.content_type ?? '').startsWith('text/')
    || /\.(?:txt|md|markdown|json|geojson|lmd|csv|tsv|html?|xml|svg|ya?ml|toml|log|css|js|ts|tsx|jsx|py|sql|tex)$/i.test(name);
  const { deleteSlotItem, patchSlotCaption } = useWorkflowStore();
  const [previewOpen, setPreviewOpen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [captionEditing, setCaptionEditing] = useState(false);
  const [captionDraft, setCaptionDraft] = useState('');

  const canEdit = Boolean(sessionId && slotId && slot.list_index !== undefined) && !readOnly;

  const handlePreview = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    setPreviewOpen(true);
  }, []);

  const handleDeleteClick = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    setConfirmDelete(true);
  }, []);

  const handleDeleteConfirm = useCallback(async (e: React.MouseEvent) => {
    e.stopPropagation();
    if (!sessionId || !slotId || slot.list_index === undefined) return;
    await deleteSlotItem(sessionId, slotId, slot.list_index);
    setConfirmDelete(false);
    onRefresh?.();
  }, [sessionId, slotId, slot.list_index, deleteSlotItem, onRefresh]);

  const handleDeleteCancel = useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    setConfirmDelete(false);
  }, []);

  const handleCaptionEdit = useCallback(() => {
    setCaptionDraft(slot.caption ?? '');
    setCaptionEditing(true);
  }, [slot.caption]);

  const handleCaptionSave = useCallback(async () => {
    if (!sessionId || !slotId || slot.list_index === undefined) return;
    setCaptionEditing(false);
    await patchSlotCaption(sessionId, slotId, slot.list_index, captionDraft);
    onRefresh?.();
  }, [sessionId, slotId, slot.list_index, captionDraft, patchSlotCaption, onRefresh]);

  const handleCaptionKeyDown = useCallback((e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') handleCaptionSave();
    if (e.key === 'Escape') setCaptionEditing(false);
  }, [handleCaptionSave]);

  if (!url) return <SlotPending type='file' />;

  const apiListIndex = slot.list_index ?? -1;
  const showVersionBadge =
    revisionCount !== undefined && revisionCount > 0 && Boolean(sessionId && slotId);

  return (
    <div className='workflow-slot workflow-slot--file workflow-slot--file-enhanced'>
      <div className='workflow-slot__file-card'>
        <div className='workflow-slot__file-card-header'>
          <span className='workflow-slot__file-icon' aria-hidden='true'>{getFileIcon(name)}</span>
          <div className='workflow-slot__file-card-info'>
            <span className='workflow-slot__file-name' title={name}>{name}</span>
            {size !== undefined && (
              <span className='workflow-slot__file-size'>{formatFileSize(size)}</span>
            )}
          </div>
          {showVersionBadge && (
            <SlotVersionPopover
              sessionId={sessionId!}
              slotId={slotId!}
              listIndex={apiListIndex}
              revisionCount={revisionCount!}
              currentRevision={slot.revision}
              currentVersionNumber={slot.version_number}
              currentValue={slot.artifact_value}
              currentChangeSource={slot.change_source}
              contentType='file'
              onRollbackDone={onRefresh}
            />
          )}
        </div>
        <div className='workflow-slot__file-card-actions'>
          <ArtifactSourceButton value={raw} sourceUrl={textSource ? url : undefined} fileRecord={!textSource} />
          {/\.pptx$/i.test(name) ? <span role='note'>网页暂不支持打开 PPTX，请下载后使用 PowerPoint 或 WPS 查看。</span> :
          <button
            className='workflow-slot__file-action-btn'
            onClick={handlePreview}
            title={tr('chat.slots.preview')}
            aria-label={tr('chat.previewNamedFile', { name })}
            type='button'
          >
            {tr('chat.slots.preview')}
          </button>}
          {allowDownload && (
            <a
              href={url}
              download={name}
              className='workflow-slot__file-action-btn'
              aria-label={tr('chat.downloadNamedFile', { name })}
              onClick={(e) => e.stopPropagation()}
            >
              {tr('chat.slots.download')}
            </a>
          )}
          {canEdit && !confirmDelete && (
            <button
              className='workflow-slot__file-action-btn workflow-slot__file-action-btn--danger'
              onClick={handleDeleteClick}
              title={tr('common.delete')}
              aria-label={tr('chat.deleteNamedFile', { name })}
              type='button'
            >
              ×
            </button>
          )}
          {canEdit && confirmDelete && (
            <span className='workflow-slot__delete-confirm'>
              <button className='workflow-slot__delete-confirm-yes' onClick={handleDeleteConfirm} aria-label={tr('chat.slots.confirmDelete')}>{tr('common.delete')}</button>
              <button className='workflow-slot__delete-confirm-no' onClick={handleDeleteCancel} aria-label={tr('chat.slots.cancelDelete')}>{tr('common.cancel')}</button>
            </span>
          )}
        </div>
      </div>
      {canEdit && (
        <div className='workflow-slot__caption'>
          {captionEditing ? (
            <input
              className='workflow-slot__caption-input'
              value={captionDraft}
              onChange={(e) => setCaptionDraft(e.target.value)}
              onBlur={handleCaptionSave}
              onKeyDown={handleCaptionKeyDown}
              autoFocus
              aria-label={tr('chat.slots.editDescription')}
              placeholder={tr('chat.slots.addDescription')}
            />
          ) : (
            <span
              className='workflow-slot__caption-text'
              onClick={handleCaptionEdit}
              title={tr('chat.slots.clickToEditDescription')}
              role='button'
              tabIndex={0}
              onKeyDown={(e) => e.key === 'Enter' && handleCaptionEdit()}
            >
              {slot.caption || <span className='workflow-slot__caption-placeholder'>{tr('chat.slots.addDescription')}</span>}
            </span>
          )}
        </div>
      )}
      <FilePreviewDrawer
        open={previewOpen}
        filename={name}
        url={rawPath}
        onClose={() => setPreviewOpen(false)}
      />
    </div>
  );
}

export function SlotVideo({ slot, sessionId, slotId, revisionCount, onRefresh }: SlotFileProps) {
  const allowDownload = useContext(SlotDownloadContext);
  const raw = slot.artifact_value;
  const rawPath = String(raw?.url ?? raw?.path ?? '').trim();
  const name = String(raw?.filename ?? raw?.name ?? rawPath.split('/').pop() ?? slot.slot);
  const { url, resolving, hasSource } = useArtifactFileUrl(raw);
  const showVersionBadge = revisionCount !== undefined
    && revisionCount > 0
    && Boolean(sessionId && slotId);

  if (!hasSource || resolving || !url) return <SlotPending type='file' />;

  return (
    <div className='workflow-slot workflow-slot--video'>
      <ArtifactSourceButton value={raw} fileRecord overlay />
      <video
        className='workflow-slot__video'
        src={url}
        autoPlay
        loop
        muted
        playsInline
        controls
        preload='auto'
        aria-label={name}
      />
      {showVersionBadge && (
        <div className='workflow-slot__version-overlay-badge'>
          <SlotVersionPopover
            sessionId={sessionId!}
            slotId={slotId!}
            listIndex={slot.list_index ?? -1}
            revisionCount={revisionCount!}
            currentRevision={slot.revision}
            currentVersionNumber={slot.version_number}
            currentValue={slot.artifact_value}
            currentChangeSource={slot.change_source}
            contentType='file'
            onRollbackDone={onRefresh}
          />
        </div>
      )}
      {allowDownload && (
        <a
          className='workflow-slot__download-btn--overlay'
          href={url}
          download={name}
          title={tr('chat.slots.download')}
          aria-label={tr('chat.slots.download')}
          onClick={(event) => event.stopPropagation()}
        >↓</a>
      )}
    </div>
  );
}

function SlotHtmlFilePreview({
  slot,
  sessionId,
  slotId,
  revisionCount,
  onRefresh,
  readOnly,
}: SlotFileProps) {
  const raw = slot.artifact_value;
  const record = raw && typeof raw === 'object'
    ? raw as Record<string, unknown>
    : { path: String(raw ?? '') };
  const inlineHtml = typeof record.text === 'string' ? record.text : '';
  const { url, resolving, hasSource, sourceKey } = useArtifactFileUrl(record, slot.revision);
  const [html, setHtml] = useState(inlineHtml);
  const [loadError, setLoadError] = useState(false);

  useEffect(() => {
    if (inlineHtml) {
      setHtml(inlineHtml);
      setLoadError(false);
      return;
    }
    if (!url) {
      setHtml('');
      if (!resolving) setLoadError(hasSource);
      return;
    }

    const controller = new AbortController();
    setHtml('');
    setLoadError(false);
    fetch(url, { signal: controller.signal })
      .then((response) => {
        if (!response.ok) throw new Error(localizeErrorCode('2000509'));
        return response.text();
      })
      .then((content) => {
        if (isSpaFallbackHtml(content)) throw new Error(localizeErrorCode('2000509'));
        setHtml(content);
      })
      .catch((error) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        setLoadError(true);
      });

    return () => controller.abort();
  }, [hasSource, inlineHtml, resolving, sourceKey, url]);

  // Preserve the existing file-card fallback when an old artifact cannot be
  // fetched as text. Users can still preview/download it instead of seeing a
  // dead HTML pane.
  if (loadError) {
    return (
      <SlotFile
        slot={slot}
        sessionId={sessionId}
        slotId={slotId}
        revisionCount={revisionCount}
        onRefresh={onRefresh}
        readOnly={readOnly}
      />
    );
  }
  if (!html) return <SlotPending type='file' />;

  const showVersionBadge = Boolean(
    sessionId && slotId && revisionCount !== undefined && revisionCount > 0,
  );

  return (
    <div className='workflow-slot workflow-slot--html-preview'>
      <ArtifactSourceButton value={html} />
      <HtmlBlock code={html} />
      {showVersionBadge && (
        <div className='workflow-slot__artifact-footer'>
          <div className='workflow-slot__artifact-footer-left'>
            <SlotVersionPopover
              sessionId={sessionId!}
              slotId={slotId!}
              listIndex={slot.list_index ?? -1}
              revisionCount={revisionCount!}
              currentRevision={slot.revision}
              currentVersionNumber={slot.version_number}
              currentValue={slot.artifact_value}
              currentChangeSource={slot.change_source}
              contentType='file'
              onRollbackDone={onRefresh}
            />
          </div>
        </div>
      )}
    </div>
  );
}

function usePaperArtifactSource(slot?: SlotRevision) {
  // Session updates recreate JSON objects even when the immutable artifact is
  // unchanged. Keep its identity stable so refreshes do not unmount the view.
  const valueKey = JSON.stringify(slot?.artifact_value);
  const value = useMemo<unknown>(() => valueKey === undefined ? undefined : JSON.parse(valueKey), [valueKey]);
  const revision = slot?.revision;
  const [attempt, setAttempt] = useState(0);
  const [loaded, setLoaded] = useState<{ value: unknown; revision?: number; source: string; failed: boolean }>();
  useEffect(() => {
    if (value == null) return;
    let cancelled = false;
    void resolveSnapshotDiffText(value).then(source => {
      if (!cancelled) setLoaded({ value, revision, source, failed: false });
    }).catch(() => {
      if (!cancelled) setLoaded({ value, revision, source: '', failed: true });
    });
    return () => { cancelled = true; };
  }, [value, revision, attempt]);
  const current = loaded?.value === value && loaded?.revision === revision ? loaded : undefined;
  return { source: current?.source, failed: current?.failed, pending: value != null && !current,
    retry: () => { setLoaded(undefined); setAttempt(count => count + 1); } };
}

function SlotPaperExpansion({ slot, session, slotId, revisionCount, onRefresh, readOnly }: {
  slot: SlotRevision; session: WorkflowSession; slotId: string;
  revisionCount?: number; onRefresh?: () => void; readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const artifact = usePaperArtifactSource(slot);
  const data = useMemo(() => parsePaperExpansionArtifact(artifact.source), [artifact.source]);
  // Older screening outputs have no saved diff. Only compare an upstream
  // snapshot that predates this output, never a replacement from a later run.
  const baselineSlot = slotId === 'screened_candidates' && data && !data.selection
    ? session.slots?.find(item => item.slot === 'candidate_set' && item.selected && item.created_at <= slot.created_at)
    : undefined;
  const baselineArtifact = usePaperArtifactSource(baselineSlot);
  const baseline = useMemo(() => parsePaperExpansionArtifact(baselineArtifact.source), [baselineArtifact.source]);
  if (artifact.pending) return <SlotPending type='text' />;
  if (artifact.failed) return <div className='workflow-slot workflow-slot--paper-expansion' role='alert'>
    {t('chat.slots.contentLoadFailed')} <button type='button' onClick={artifact.retry}>{t('common.retry')}</button>
  </div>;
  return <div className='workflow-slot workflow-slot--paper-expansion'>
    {data && canDisplayPaperExpansion(slotId, data)
      ? <PaperExpansionArtifactView key={`${slotId}:${slot.revision}`} slotId={slotId} data={data} baseline={baseline} />
      : <pre className='workflow-slot__text'>{artifact.source}</pre>}
    <div className='workflow-slot__text-meta'>
      <ArtifactSourceButton value={slotId === 'expansion_report' && typeof data?.narrative === 'string' ? data.narrative : artifact.source} />
      {revisionCount !== undefined && revisionCount > 0 && <SlotVersionPopover
        sessionId={session.session_id} slotId={slotId} listIndex={slot.list_index ?? -1}
        revisionCount={revisionCount} currentRevision={slot.revision} currentVersionNumber={slot.version_number}
        currentValue={slot.artifact_value} currentChangeSource={slot.change_source}
        contentType={slot.content_type ?? 'json'} readOnly={readOnly} onRollbackDone={onRefresh}
      />}
    </div>
  </div>;
}

/**
 * SlotRenderer dispatches to the correct slot component based on the artifact
 * content_type returned by the backend.
 * When artifact_value is absent (step not yet complete), shows a pending placeholder.
 * expectedType drives the placeholder appearance before the artifact arrives.
 */
export function SlotRenderer({
  slot,
  widget,
  originalFileSlot,
  cardMode = false,
  expectedType,
  sessionId,
  slotId,
  revisionCount,
  isDraggable,
  onRefresh,
  onReference,
  readOnly,
  hideImageMutationActions,
  slideNavigation,
  workflowSession,
}: {
  slot: SlotRevision;
  workflowSession?: WorkflowSession;
  slideNavigation?: SlideNavigation;
  widget?: SlotWidgetConfig;
  originalFileSlot?: SlotRevision;
  cardMode?: boolean;
  expectedType?: 'image' | 'file' | 'text';
  sessionId?: string;
  slotId?: string;
  revisionCount?: number;
  isDraggable?: boolean;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  readOnly?: boolean;
  hideImageMutationActions?: boolean;
}) {
  useTranslation();
  const page = useContext(PptPageEditContext);
  if (page) {
    if (slot.slot === 'preview_html') slot = page.slide;
    if (slot.slot === 'preview_notes' && page.notes) slot = page.notes;
    revisionCount = slot.revision_count ?? revisionCount;
  }
  if (slot.artifact_value === undefined || slot.artifact_value === null) {
    return <SlotPending type={expectedType ?? 'text'} cardMode={cardMode} />;
  }

  // Reserved PPT text is a generation status, not an editable document.
  // Keep HTML slide placeholders in their existing slide preview renderer.
  const artifactText = typeof slot.artifact_value === 'string'
    ? slot.artifact_value : slot.artifact_value?.text;
  const pptPlaceholder = typeof artifactText === 'string'
    ? /^\s*<!--\s*lazymind-ppt-placeholder\s*-->([\s\S]*)$/.exec(artifactText)
    : null;
  if (pptPlaceholder && pptPlaceholder[1].trim() && !pptPlaceholder[1].trim().startsWith('<')) {
    return <Alert type='info' showIcon message={pptPlaceholder[1].trim()} />;
  }

  // Historical presentation research/outline slots may lack a widget. Use the
  // shared Markdown editor while retaining their revision/permission guards.
  if (['academic_brief', 'deck_outline'].includes(slot.slot)
    && (!widget?.widgetType || widget.widgetType === 'text-markdown')) {
    return <SlotText resolveImageUrl={slot.slot === 'deck_outline' && workflowSession?.workflow_id === 'ppt-workflow'
      ? pptMaterialResolver(workflowSession.slots ?? []) : undefined}
      slot={slot} widget={{ ...widget, widgetType: 'text-markdown' }}
      sessionId={sessionId} slotId={slotId ?? slot.slot} revisionCount={revisionCount}
      onRefresh={onRefresh} readOnly={readOnly || widget?.readOnly || !slot.selected
        || Boolean(slot.document && (!slot.document.editable || !slot.document.capabilities.includes('save')))} />;
  }

  // Render PPT prompts with the shared Markdown editor, preserving literal HTML
  // examples and saving to the original list item for historical documents too.
  if (widget?.widgetType === 'ppt-prompt') {
    return <SlotText slot={slot} widget={widget} sessionId={sessionId} slotId={slotId ?? slot.slot}
      revisionCount={revisionCount} onRefresh={onRefresh}
      readOnly={readOnly || widget.readOnly || !slot.selected
        || Boolean(slot.document && (!slot.document.editable || !slot.document.capabilities.includes('save')))} />;
  }

  if (slot.artifact_id && slot.document) {
    return <DocumentArtifactEditor key={`${sessionId}:${slot.slot_id}:${slot.list_index ?? -1}`} slot={slot} sessionId={sessionId ?? ''} paperDocument={workflowSession?.workflow_id === 'paper-writing'} boundMediaUrls={workflowSession?.workflow_id === 'paper-writing'
      ? paperChartMediaUrls(workflowSession.slots ?? []) : undefined} readOnly={readOnly || widget?.readOnly} onRefresh={onRefresh}
      revisionCount={revisionCount} VersionHistory={SlotVersionPopover} />;
  }
  const effectiveReadOnly = readOnly || widget?.readOnly;
  const resolvedWidgetSlotId = slotId ?? slot.slot;
  if (workflowSession?.workflow_id === 'paper_expansion' && isPaperExpansionSlot(resolvedWidgetSlotId)) {
    return <SlotPaperExpansion slot={slot} session={workflowSession} slotId={resolvedWidgetSlotId}
      revisionCount={revisionCount} onRefresh={onRefresh} readOnly={effectiveReadOnly} />;
  }
  if (
    sessionId
    && (slot.list_index ?? -1) === -1
    && widget?.widgetType === 'writer-document'
  ) {
    return (
      <SlotWriterDocument
        key={`${sessionId}:${resolvedWidgetSlotId}`}
        slot={slot}
        sessionId={sessionId}
        slotId={resolvedWidgetSlotId as WriterDocumentSlot}
        revisionCount={revisionCount}
        onRefresh={onRefresh}
        readOnly={effectiveReadOnly}
      />
    );
  }

  const normalized = normalizeContentType(slot.content_type ?? 'text');
  const artifactSlotKey = slotId || slot.slot;
  if (widget?.widgetType === 'html-preview') {
    return (
      <SlotHtmlFilePreview
        slot={slot}
        sessionId={sessionId}
        slotId={slotId}
        revisionCount={revisionCount}
        onRefresh={onRefresh}
        readOnly={effectiveReadOnly}
      />
    );
  }
  if (widget?.widgetType === 'html-slide') {
    return (
      <>
        {isSlideSpecArtifact(slot.artifact_value) ? <SlotJsonSlide slot={slot} compact={cardMode} /> : (
          <SlotHtmlSlide
            navigation={slideNavigation}
            slot={slot}
            compact={cardMode}
            sessionId={sessionId}
            slotId={artifactSlotKey}
            readOnly={effectiveReadOnly}
            onRefresh={onRefresh}
          />
        )}
        {!cardMode && sessionId && artifactSlotKey && revisionCount !== undefined && revisionCount > 0 && (
          <div className='workflow-slot__artifact-footer'>
            <div className='workflow-slot__artifact-footer-left'>
              {slot.change_source === 'human' && <span>已修改</span>}
              <SlotVersionPopover
                sessionId={sessionId}
                slotId={artifactSlotKey}
                previewKind='slide'
                pageNumber={slot.sort_order}
                listIndex={slot.list_index ?? -1}
                revisionCount={revisionCount}
                currentRevision={slot.revision}
                currentVersionNumber={slot.version_number}
                currentValue={slot.artifact_value}
                currentChangeSource={slot.change_source}
                contentType={slot.content_type}
                readOnly={effectiveReadOnly}
                onRollbackDone={onRefresh}
              />
            </div>
          </div>
        )}
      </>
    );
  }
  if (normalized === 'image') {
    return (
      <SlotImage
        slot={slot}
        cardMode={cardMode}
        sessionId={sessionId}
        slotId={slotId}
        revisionCount={revisionCount}
        isDraggable={isDraggable}
        onRefresh={onRefresh}
        onReference={onReference}
        readOnly={effectiveReadOnly}
        hideMutationActions={hideImageMutationActions}
      />
    );
  }
  if (shouldRenderMarkdownFileAsContent(slot, expectedType)) {
    return (
      <SlotMarkdownFile
        slot={slot}
        originalFileSlot={originalFileSlot}
        sessionId={sessionId}
        slotId={slotId}
        revisionCount={revisionCount}
        onRefresh={onRefresh}
        readOnly={effectiveReadOnly}
      />
    );
  }
  if (shouldRenderJsonFileAsContent(slot, expectedType)) {
    return (
      <SlotJsonFile
        slot={slot}
        sessionId={sessionId}
        slotId={slotId}
        revisionCount={revisionCount}
        onRefresh={onRefresh}
        readOnly={effectiveReadOnly}
      />
    );
  }
  if (shouldRenderInlineStructuredContent(slot, expectedType)) {
    return (
      <SlotInlineStructured
        slot={slot}
        sessionId={sessionId}
        slotId={slotId}
        revisionCount={revisionCount}
        onRefresh={onRefresh}
        readOnly={effectiveReadOnly}
      />
    );
  }
  if (normalized === 'file' && isVideoArtifactValue(slot.artifact_value)) {
    return <SlotVideo slot={slot} sessionId={sessionId} slotId={slotId} revisionCount={revisionCount} onRefresh={onRefresh} readOnly={effectiveReadOnly} />;
  }
  if (normalized === 'file') return <SlotFile slot={slot} sessionId={sessionId} slotId={slotId} revisionCount={revisionCount} onRefresh={onRefresh} readOnly={effectiveReadOnly} />;
  return (
    <SlotText
      slot={slot}
      widget={widget}
      sessionId={sessionId}
      slotId={slotId}
      revisionCount={revisionCount}
      onRefresh={onRefresh}
      readOnly={effectiveReadOnly}
    />
  );
}

// --------------------------------------------------------------------------
// AddSlotItemButton — + button and create modal for list slots
// --------------------------------------------------------------------------

interface AddSlotItemButtonProps {
  sessionId: string;
  slotId: string;
  slotType: 'image' | 'file' | 'text';
  onCreated?: () => void;
}

export function AddSlotItemButton({ sessionId, slotId, slotType, onCreated }: AddSlotItemButtonProps) {
  useTranslation();
  const { createSlotItem } = useWorkflowStore();
  const [open, setOpen] = useState(false);
  const [textValue, setTextValue] = useState('');
  const [caption, setCaption] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const isFileBased = slotType === 'image' || slotType === 'file';

  const handleOpen = () => {
    if (isFileBased) {
      // For image/file slots, open the native file picker directly — no modal needed.
      fileInputRef.current?.click();
      return;
    }
    setTextValue('');
    setCaption('');
    setOpen(true);
  };

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setSubmitting(true);
    try {
      const storedPath = await uploadFileInChunks(file);
      await createSlotItem(sessionId, slotId, { path: storedPath }, undefined, undefined, slotType);
      onCreated?.();
    } catch {
      // upload failure — no-op
    } finally {
      setSubmitting(false);
    }
  };

  const handleSubmit = async () => {
    if (!textValue.trim()) return;
    setSubmitting(true);
    try {
      await createSlotItem(sessionId, slotId, { text: textValue }, caption || undefined, undefined, 'text');
      setOpen(false);
      onCreated?.();
    } finally {
      setSubmitting(false);
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') handleSubmit();
    if (e.key === 'Escape') setOpen(false);
  };

  return (
    <>
      {/* Hidden file input for image/file slots */}
      {isFileBased && (
        <input
          ref={fileInputRef}
          type='file'
          accept={slotType === 'image' ? 'image/*' : undefined}
          style={{ display: 'none' }}
          onChange={handleFileChange}
          aria-hidden='true'
        />
      )}
      <button
        className='workflow-slot__add-btn'
        onClick={handleOpen}
        disabled={submitting}
        title={tr('chat.slots.addItem')}
        aria-label={tr('chat.slots.addItem')}
      >
        {submitting ? '…' : '+'}
      </button>
      {open && (
        <div
          className='workflow-slot__modal-overlay'
          role='dialog'
          aria-modal='true'
          aria-label={tr('chat.slots.addItem')}
          onClick={(e) => { if (e.target === e.currentTarget) setOpen(false); }}
        >
          <div className='workflow-slot__modal'>
            <div className='workflow-slot__modal-header'>
              <span>{tr('chat.slots.addItem')}</span>
              <button
                className='workflow-slot__modal-close'
                onClick={() => setOpen(false)}
                aria-label={tr('common.close')}
              >×</button>
            </div>
            <div className='workflow-slot__modal-body' onKeyDown={handleKeyDown}>
              {slotType === 'text' && (
                <textarea
                  className='workflow-slot__modal-textarea'
                  value={textValue}
                  onChange={(e) => setTextValue(e.target.value)}
                  placeholder={tr('chat.slots.enterTextContent')}
                  rows={5}
                  autoFocus
                  aria-label={tr('chat.slots.itemContent')}
                />
              )}
              <input
                className='workflow-slot__modal-caption'
                value={caption}
                onChange={(e) => setCaption(e.target.value)}
                placeholder={tr('chat.slots.optionalDescription')}
                aria-label={tr('common.description')}
              />
            </div>
            <div className='workflow-slot__modal-footer'>
              <button
                className='workflow-slot__modal-submit'
                onClick={handleSubmit}
                disabled={submitting || (slotType === 'text' && !textValue.trim())}
                aria-label={tr('chat.slots.confirmAdd')}
              >
                {submitting ? tr('chat.slots.adding') : tr('common.confirm')}
              </button>
              <button
                className='workflow-slot__modal-cancel'
                onClick={() => setOpen(false)}
                aria-label={tr('common.cancel')}
              >
                {tr('common.cancel')}
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
