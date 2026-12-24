import { embedSlideAssetsForExport } from './slideAssets';
import { lazy, Suspense, useCallback, useEffect, useState } from 'react';
import { Checkbox, message, Modal } from 'antd';
import { useTranslation } from 'react-i18next';
import { axiosInstance, BASE_URL } from '@/components/request';
import type {
  SlotRevision,
  TabDef,
  WorkflowSession,
  WorkflowTabAction,
} from '@/modules/chat/store/workflowPanel';
import { resolveCoreAssetUrl, resolveMarkdownImageUrlAsync, isExpiredSignedUrl } from '@/modules/knowledge/utils/imageUrl';
import { downloadWorkflowFile, getWorkflowDownloadHost, WorkflowDownloadCancelled } from '@/modules/chat/utils/workflowDownload';
const AskCard = lazy(() => import('@/modules/chat/components/AskCard'));
import {
  declaredSlideFontFamilies,
  extractHtmlFromArtifact,
  exportHtmlSlidesAsRasterPdf,
  exportHtmlSlidesAsRasterPptx,
} from './exportHtmlToPptx';

type PresentationExportMode = 'editable' | 'raster' | 'pdf';

async function encodePptx(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(reader.error);
    reader.onload = () => resolve(String(reader.result).split(',', 2)[1]);
    reader.readAsDataURL(blob);
  });
}

function getTabSlotRevisions(
  session: WorkflowSession,
  tab: TabDef,
  slotId: string,
): SlotRevision[] {
  const slots = session.slots ?? [];
  if (tab.step_id) {
    return slots.filter((slot) => slot.slot === slotId && slot.step_id === tab.step_id);
  }
  const isStepTab = session.steps?.some((step) => step.step_id === tab.id);
  if (isStepTab) {
    return slots.filter((slot) => slot.slot === slotId && slot.step_id === tab.id);
  }
  return slots.filter((slot) => slot.slot === slotId && slot.selected);
}

function findSlotRevision(
  session: WorkflowSession,
  tab: TabDef,
  slotId: string,
  sortOrder: number,
): SlotRevision | undefined {
  const revisions = getTabSlotRevisions(session, tab, slotId);
  return revisions.find(slot => slot.selected && slot.sort_order === sortOrder)
    ?? revisions.find(slot => slot.sort_order === sortOrder);
}

// Prefer the selected native delivery when it represents the complete visible
// deck. Re-converting its HTML loses native charts and can require another service.
export function selectedNativePresentation(action: WorkflowTabAction, tab: TabDef, session: WorkflowSession, rows: number[]): SlotRevision | undefined {
  const pageSlots = getTabSlotRevisions(session, tab, action.inputs.pages).filter(slot => slot.selected);
  if (pageSlots.length !== rows.length || pageSlots.some(slot => !rows.includes(slot.sort_order ?? -1))) return undefined;
  const declared = action.inputs.native_file ? [action.inputs.native_file] : tab.slots.map(slot => slot.id);
  const candidates = (session.slots ?? []).filter(slot => {
    const value = slot.artifact_value;
    const filename = String(value?.filename ?? value?.name ?? value?.path ?? value?.url ?? '').split('?')[0];
    return slot.selected && declared.includes(slot.slot) && slot.content_type === 'file' && /\.pptx$/i.test(filename);
  });
  if (candidates.length !== 1) return undefined;
  const native = candidates[0];
  const inputs = [...pageSlots, ...getTabSlotRevisions(session, tab, action.inputs.notes ?? '').filter(slot => slot.selected)];
  if (inputs.some(slot => (slot.draft_version ?? 1) > 1 || (!(native.producer_attempt_id && slot.producer_attempt_id === native.producer_attempt_id) && Date.parse(slot.created_at) > Date.parse(native.created_at)))) return undefined;
  return native;
}

async function loadExportText(raw: unknown): Promise<string> {
  if (typeof raw === 'string') return raw;
  if (!raw || typeof raw !== 'object') return '';
  const value = raw as Record<string, unknown>;
  if (typeof value.text === 'string') return value.text;
  // Completed edits from older Connectors uploaded text files in the same
  // envelope as binary artifacts. Decode their bytes, not their metadata.
  if (value.storage === 'inline_base64' && typeof value.content_base64 === 'string') {
    const bytes = Uint8Array.from(atob(value.content_base64), char => char.charCodeAt(0));
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes);
  }
  const path = String(value.path ?? value.url ?? '').trim();
  if (!path) return artifactText(raw);
  const direct = value.url ? resolveCoreAssetUrl(String(value.url)) : '';
  const url = direct && !isExpiredSignedUrl(direct)
    ? direct
    : await resolveMarkdownImageUrlAsync(path);
  const response = await fetch(url);
  if (!response.ok) throw Object.assign(new Error("Failed to load export input"), { response });
  return response.text();
}

class ExportPageError extends Error {
  constructor(readonly page: number, readonly cause?: unknown) {
    super('Export page unavailable');
  }
}

function isApplicationShell(html: string): boolean {
  const document = new DOMParser().parseFromString(html, 'text/html');
  const root = document.querySelector('body > #root, body > #app');
  return Boolean(root && !root.children.length && !root.textContent?.trim()
    && document.querySelector('script[type="module"][src]'));
}

function artifactText(raw: unknown): string {
  if (typeof raw === 'string') return raw;
  if (!raw || typeof raw !== 'object') return '';
  const value = raw as Record<string, unknown>;
  return String(value.text ?? value.content ?? value.value ?? '');
}

async function collectPresentationPages(
  action: WorkflowTabAction,
  tab: TabDef,
  session: WorkflowSession,
  rows: number[],
): Promise<Array<{ html: string; notes: string }>> {
  const pageSlotId = action.inputs.pages;
  if (!pageSlotId) return [];
  const notesSlotId = action.inputs.notes;
  return Promise.all(rows.map(async (sortOrder, index) => {
    const pageRevision = findSlotRevision(session, tab, pageSlotId, sortOrder);
    const notesRevision = notesSlotId
      ? findSlotRevision(session, tab, notesSlotId, sortOrder)
      : undefined;
    try {
      const text = await loadExportText(pageRevision?.artifact_value);
      const html = extractHtmlFromArtifact(text);
      // Never silently drop a missing/invalid page or export an SPA fallback
      // returned with HTTP 200 in place of the requested artifact.
      if (!html || isApplicationShell(html)) {
        throw new ExportPageError(index + 1);
      }
      return { html, notes: await loadExportText(notesRevision?.artifact_value) };
    } catch (error) {
      throw error instanceof ExportPageError ? error : new ExportPageError(index + 1, error);
    }
  }));
}

async function resolveExportError(error: unknown, fallback: string): Promise<string> {
  const responseData = (error as { response?: { data?: unknown } })?.response?.data;
  if (responseData instanceof Blob) {
    try {
      const text = await responseData.text();
      const parsed = JSON.parse(text) as { message?: string; detail?: string };
      return parsed.message || parsed.detail || text || fallback;
    } catch {
      return fallback;
    }
  }
  if (error instanceof Error && error.message) return error.message;
  return fallback;
}

const FORMAT_MODES: Record<string, PresentationExportMode> = {
  'raster-pptx': 'raster',
  pdf: 'pdf',
  'editable-pptx': 'editable',
};

export function PresentationExportAction({
  action,
  tab,
  session,
  rows,
}: {
  action: WorkflowTabAction;
  tab: TabDef;
  session: WorkflowSession;
  rows: number[];
}) {
  const { t } = useTranslation();
  const [exporting, setExporting] = useState(false);
  const [exportError, setExportError] = useState<string | null>(null);
  const [fallback, setFallback] = useState<{ blob: Blob; filename: string } | null>(null);
  const [choiceOpen, setChoiceOpen] = useState(false);
  const [embedFonts, setEmbedFonts] = useState(true);
  const [fontFamilies, setFontFamilies] = useState<string[]>([]);
  const [readabilityChoice, setReadabilityChoice] = useState<{
    askId: string; pages: { html: string; notes?: string }[]; filename: string; embed_fonts: boolean;
  } | null>(null);
  const formatIds = action.formats?.length
    ? action.formats.filter((format) => FORMAT_MODES[format])
    : ['raster-pptx', 'pdf', 'editable-pptx'];
  const editableOffered = formatIds.includes('editable-pptx');

  useEffect(() => {
    if (!choiceOpen || !editableOffered) return;
    let current = true;
    void collectPresentationPages(action, tab, session, rows)
      .then(pages => declaredSlideFontFamilies(pages.map(page => page.html)))
      .then(families => { if (current) setFontFamilies(families); })
      .catch(() => { if (current) setFontFamilies([]); });
    return () => { current = false; };
  }, [action, choiceOpen, editableOffered, rows, session, tab]);

  const requestPptx = useCallback(async (body: Record<string, unknown>, filename: string, reviewOnly = false) => {
    let response: { data: Blob; headers?: Record<string, unknown> };
    try {
      response = await axiosInstance.post(
        `${BASE_URL}/api/core/exporters/${encodeURIComponent(action.provider)}:export${reviewOnly ? '?review_only=true' : ''}`,
        body, { responseType: 'blob', timeout: 20 * 60 * 1000 },
      );
    } catch (error) {
      const received = (error as { response?: { status: number; data: Blob; headers?: Record<string, unknown> } }).response;
      const quality = received?.headers?.['x-lazymind-pptx-quality'];
      if (received?.status !== 422 || !(received.data instanceof Blob) ||
        (quality !== 'needs_revision' && quality !== 'unavailable')) throw error;
      response = received;
    }
    // Delivery and quality acceptance are independent: keep the actual review
    // outcome, but hand over the existing file before offering an improvement.
    await downloadWorkflowFile({ blob: response.data, filename });
    setFallback(null);
    const quality = response.headers?.['x-lazymind-pptx-quality'];
    if (quality === 'needs_revision') setExportError(t('chat.workflowExportDeliveredNeedsRevision'));
    else if (quality !== 'passed') message.warning(t('chat.workflowExportDownloadedUnreviewed'));
    else if (getWorkflowDownloadHost() !== null) message.success(t('chat.workflowExportSaved'));
    return response;
  }, [action.provider, t]);

  const runExport = useCallback(async (mode: PresentationExportMode) => {
    if (exporting) return;
    setExporting(true);
    setExportError(null);
    setFallback(null);
    try {
      const saveInHost = getWorkflowDownloadHost() !== null;
      const checkFinalFile = async (blob: Blob, filename: string) => {
        // A disconnected or unavailable checker must not discard bytes already
        // built by the browser or fetched from the selected native artifact.
        setFallback({ blob, filename });
        await requestPptx({ content_base64: await encodePptx(blob), filename }, filename, true);
      };
      const native = mode === 'editable' ? selectedNativePresentation(action, tab, session, rows) : undefined;
      if (native) {
        const value = native.artifact_value as Record<string, unknown>;
        const direct = value.url ? resolveCoreAssetUrl(String(value.url)) : '';
        const url = direct && !isExpiredSignedUrl(direct) ? direct : await resolveMarkdownImageUrlAsync(String(value.path ?? value.url ?? ''));
        const response = await fetch(url);
        if (!response.ok) throw new Error(t('chat.workflowExportFailed'));
        await checkFinalFile(await response.blob(), String(value.filename ?? value.name ?? 'presentation.pptx'));
        return;
      }
      const pages = await collectPresentationPages(action, tab, session, rows);
      if (!pages.length) throw new Error(t('chat.workflowExportNoHtml'));
      const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
      const filename = `presentation_${stamp}.${mode === 'pdf' ? 'pdf' : 'pptx'}`;
      const slideInputs = pages.map((page, index) => ({ ...page, pageNo: index + 1 }));
      if (mode === 'pdf') {
        await exportHtmlSlidesAsRasterPdf(slideInputs, filename, { sessionId: session.session_id });
        if (saveInHost) message.success(t('chat.workflowExportSaved'));
      } else if (mode === 'raster') {
        await checkFinalFile(await exportHtmlSlidesAsRasterPptx(slideInputs, { sessionId: session.session_id }), filename);
      } else {
        const exportPages = await Promise.all(pages.map(async page => ({
          ...page, html: await embedSlideAssetsForExport(page.html, { embedFonts: false }),
        })));
        const response = await requestPptx({
          format: 'editable-pptx', pages: exportPages, filename, embed_fonts: embedFonts,
          table_overflow: (session.approval_mode ?? session.workflow_mode) === 'auto' ? 'paginate' : 'preserve',
        }, filename);
        // The original file is delivered before this optional improvement is offered.
        if (session.status === 'completed' && response.headers?.['x-pptx-readability-choice'] === 'available') {
          setReadabilityChoice({ askId: crypto.randomUUID(), pages: exportPages, filename, embed_fonts: embedFonts });
        }
      }
    } catch (error) {
      if (error instanceof WorkflowDownloadCancelled) {
        message.info(t('chat.workflowExportSaveCanceled'));
        return;
      }
      setExportError(error instanceof ExportPageError
        ? t('chat.workflowExportPageFailed', { page: error.page }) + ' ' +
          await resolveExportError(error.cause, t('chat.workflowExportInvalidHtml'))
        : await resolveExportError(error, t('chat.workflowExportFailed')));
    } finally {
      setExporting(false);
    }
  }, [action, embedFonts, exporting, requestPptx, rows, session, t, tab]);

  return (
    <>
      <div className='composite-toolbar'>
        <button
          type='button'
          className='composite-toolbar__export'
          disabled={exporting}
          onClick={() => {
            setEmbedFonts(true);
            setFontFamilies([]);
            setChoiceOpen(true);
          }}
        >
          {exporting ? t('chat.workflowExportingPptx') : (action.label || t('chat.workflowExportPptx'))}
        </button>
        {exportError && <span className='composite-toolbar__error'>{exportError}</span>}
        {fallback && <button type='button' disabled={exporting} onClick={async () => {
          try {
            await downloadWorkflowFile(fallback);
          } catch (error) {
            if (error instanceof WorkflowDownloadCancelled) message.info(t('chat.workflowExportSaveCanceled'));
            else setExportError(await resolveExportError(error, t('chat.workflowExportFailed')));
          }
        }}>
          {t('chat.workflowExportDownloadFallback')}
        </button>}
      </div>
      <Modal open={readabilityChoice !== null} footer={null} onCancel={() => setReadabilityChoice(null)}>
        {readabilityChoice && <Suspense fallback={null}><AskCard
          askPending={{
            ask_id: `pptx-readability:${session.session_id}:${readabilityChoice.askId}`,
            title: t('chat.workflowExportReadabilityTitle'),
            description: t('chat.workflowExportReadabilityDelivered'),
            questions: [{ id: 'paginate', text: t('chat.workflowExportReadabilityQuestion'), type: 'boolean',
              choices: ['__ask_user_yes__', '__ask_user_no__'],
              required: true, boolean_labels: { yes: t('chat.workflowExportPaginate'), no: t('chat.workflowExportKeepCompact') } }],
          }}
          disabled={exporting}
          onSubmit={async payload => {
            if (payload.structured.questions[0]?.answer?.value !== '__ask_user_yes__') {
              setReadabilityChoice(null);
              return;
            }
            setExporting(true);
            try {
              const filename = readabilityChoice.filename.replace(/\.pptx$/i, '_readable.pptx');
              setExportError(null);
              await requestPptx({
                pages: readabilityChoice.pages, embed_fonts: readabilityChoice.embed_fonts,
                filename, format: 'editable-pptx', table_overflow: 'paginate',
              }, filename);
              setReadabilityChoice(null);
            } catch (error) {
              if (!(error instanceof WorkflowDownloadCancelled)) {
                setExportError(await resolveExportError(error, t('chat.workflowExportFailed')));
              }
              return false;
            } finally { setExporting(false); }
          }}
        /></Suspense>}
      </Modal>
      <Modal
        open={choiceOpen}
        onCancel={() => setChoiceOpen(false)}
        footer={null}
        title={t('chat.workflowExportSelectModeTitle')}
      >
        <div className='composite-toolbar__export-mode'>
          <p>{t('chat.workflowExportSelectModeDesc')}</p>
          {editableOffered && (
            <>
              <Checkbox checked={embedFonts} onChange={event => setEmbedFonts(event.target.checked)}>
                {t('chat.workflowExportEmbedFonts')}
              </Checkbox>
              {fontFamilies.length > 0 && (
                <p>{t('chat.workflowExportDeclaredFonts', { fonts: fontFamilies.join(', ') })}</p>
              )}
              <p>{t('chat.workflowExportUnembeddedFontsHelp')}</p>
            </>
          )}
          <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end', marginTop: 12 }}>
            {formatIds.map((formatId) => {
              const mode = FORMAT_MODES[formatId];
              return (
                <button
                  key={formatId}
                  type='button'
                  className={`workflow-panel__action-btn workflow-panel__action-btn--${mode === 'editable' ? 'primary' : 'secondary'}`}
                  onClick={() => {
                    setChoiceOpen(false);
                    void runExport(mode);
                  }}
                >
                  {t(`chat.workflowExportMode${mode[0].toUpperCase()}${mode.slice(1)}`)}
                </button>
              );
            })}
          </div>
        </div>
      </Modal>
    </>
  );
}
