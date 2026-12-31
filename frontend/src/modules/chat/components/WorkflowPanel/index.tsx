import { AcademicSummaryContext } from '@/modules/knowledge/components/PaperTasks/academicSummaryContext';
import { stripConfirmedParameters, workflowIntentText } from '../../utils/workflowRequestText';
import WorkflowInputRequestCard from './WorkflowInputRequest';
import { workflowToolbarTooltipProps } from './workflowToolbarTooltip';
import { answerAdaptiveQuestion, getAdaptiveVersions } from '@/modules/workflow/workflowAdaptiveApi';
import { WorkflowVersionsToolbar } from './WorkflowVersions';
import { useWorkflowVersions } from './useWorkflowVersions';
import { DEVELOPER_ACTIVE_EVENT, isDeveloperModeActive } from '@/utils/developerMode';
import { hiddenUserSlots, workflowTabsForAudience, workflowUIForAudience } from './workflowAudience';
import { WorkflowExtensions } from '../../extensions/WorkflowExtensions';
import { groupDownloadActions } from './groupDownloadActions';
import { WorkflowApprovalSettings } from './WorkflowApprovalSettings';
import { registerWorkflowEditFlush } from '../../utils/workflowEditFlush';
import { WorkflowToolbarIcon } from './WorkflowToolbarIcon';
import { WorkflowApprovalActions } from './WorkflowApprovalActions';
import { CompactWorkflowEmptyStatesContext, type ExternalWorkflowPresentation } from './external/presentation';
import { activeExecutionTasks } from './external/useExecutionActivity';
import { executionPreview, executionPreviewTab } from './external/executionPreview';
import { workflowEmptyStateKey } from './external/workflowEmptyState';
import { useSlotCollapse } from './external/useSlotCollapse';
import { buildDocumentFooterItems } from './documentFooter';
import { DocumentActions, DocumentActionScope } from './DocumentActions';
import { useSlotFooterActions } from './useSlotFooterActions';
import { getLocalizedErrorMessage } from "@/components/request";
import React, { useEffect, useState, useCallback, useRef, useMemo } from 'react';
import { createPortal } from 'react-dom';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useAppVersion } from '@/runtime/useAppVersion';
import WorkflowIcon from '@/modules/workflow/components/WorkflowIcon';
import { message as antdMessage, Popconfirm, Popover, Tooltip, Dropdown, Collapse, Alert, Modal, Checkbox } from 'antd';
import {
  ArrowLeftOutlined,
  ClockCircleOutlined,
  CloseCircleFilled,
  MoreOutlined,
  InfoCircleOutlined,
  DownloadOutlined,
  LoadingOutlined,
  FullscreenOutlined,
  FullscreenExitOutlined,
  RightOutlined,
} from '@ant-design/icons';
import { useWorkflowSession } from '@/modules/chat/hooks/useWorkflow';
import {
  workflowTabAllowsDownload,
  workflowStageLabels,
  useWorkflowStore,
} from '@/modules/chat/store/workflowPanel';
import { workflowCheckpoint, workflowDisplayLabel, type NativeWorkflowControl } from '@/modules/chat/store/workflowStatus';
import { workflowTaskDisplayStatus } from '@/modules/chat/utils/workflowTaskStatus';
import { useTaskCenterStore, type SubAgentTask, type TaskArtifactStream } from '@/modules/chat/store/taskCenter';
import { uploadFileInChunks } from '@/modules/chat/utils/chunkUpload';
import { WorkflowSessionApi } from '@/modules/chat/utils/request';
import { workflowUICacheKey } from '@/modules/chat/utils/workflowUIIdentity';
import StateGraphModal from '@/components/StateGraphModal';
import {
  WORKFLOW_PANEL_EXPANDED_EVENT,
} from '@/modules/chat/constants/chat';
import type {
  WorkflowSession,
  SlotRevision,
  TabDef,
  WorkflowUI,
  SlotDef,
  CompositePanelNode,
  CompositeLayoutNode,
  CompositeColumnNode,
  InnerTabsNode,
} from '@/modules/chat/store/workflowPanel';
import {
  resolveWorkflowTabStepId,
  workflowSlotMatchesTabScope,
} from './workflowTabScope';
import {
  isWriterIrSource,
  SlotRenderer,
  SlotDownloadContext,
  SlotMarkdownStream,
} from './SlotComponents';
import { PptPageEditor } from './ppt/PptPageEditor';
import { isSlideSpecArtifact } from './ppt/slideSchema';
import { SlideThumb, type SlideThumbHandle } from './ppt/SlideThumb';
import { WorkflowTabActions } from './actions/WorkflowTabActions';
import { WorkflowPanelTabActiveContext, SlotEditingContext } from './slotEditingContext';
import { findWriterArtifactStream, shouldShowArtifactStream } from './writerArtifactStream';
import { matchingWriterSourceMaterial } from './writerSourceMaterials';
import { PaperAnalysisProgress } from './PaperAnalysisProgress';
import { resolveCompletedContinueStep, resolveWorkflowContinueAction } from './workflowContinue';
import { workflowStageRerun, workflowTabStatus } from './workflowStepStatus';
import { moveSelectedCompositePages, sameCompositePageOrder } from './compositePageReorder';
import type { WorkflowPanelActionIntent } from '@/modules/chat/utils/workflowControl';
import {
  filterPresentCompositeItems,
  findAlignedCompositeRevision,
} from './compositeArtifactLayout';
import { linkedPageTabs, buildPageOrderChange } from './workflowPageGroup';
import { PreviewContent } from '../ArtifactPreview';
import { useArtifactPreview } from '../ArtifactPreview/context';
import { useWorkflowViewState } from './useWorkflowViewState';
import { resolveWorkflowActiveTabIndex, resolveWorkflowRealTabIndex, workflowTabMatchesStep } from './workflowFollowMode';
import { PaperAnalysisCharts } from './PaperAnalysisCharts';
import { useWorkflowLogExport } from './useWorkflowLogExport';
import './WorkflowPanel.scss';

const PageGroupContext = React.createContext<{ tabs: TabDef[]; pages: Record<string, number>; select: (group: string, page: number) => void }>({ tabs: [], pages: {}, select: () => {} });

const EMPTY_TASK_CENTER_TASKS: SubAgentTask[] = [];
const EMPTY_WORKFLOW_UI: WorkflowUI = {};

/** Fallback: read latest selected text from a slot artifact. */
function parseSelectedSlotText(session: WorkflowSession, slotKey: string, includeUnselected = false): string {
  const candidates = (session.slots ?? [])
    .filter((s) => s.slot === slotKey && (includeUnselected || s.selected))
    .sort((a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime());
  const latest = candidates[0];
  if (!latest) return '';
  const raw = latest.artifact_value;
  if (raw === null || raw === undefined) return '';
  if (typeof raw === 'string') return raw;
  if (typeof raw === 'object') {
    const obj = raw as Record<string, unknown>;
    if (obj.text !== undefined) return String(obj.text);
    if (obj.value !== undefined) return String(obj.value);
  }
  return String(raw);
}

function PptIntentSettings({ context }: { context: string }) {
  const { t } = useTranslation();
  let values: Record<string, unknown> | undefined;
  try {
    values = JSON.parse(context)?.clarification_values;
  } catch {
    return null; // Older sessions can contain just the brief.
  }
  if (!values) return null;
  const format = values.presentation_output_format;
  const background = values.generate_background_images;
  const output = format === 'html' ? t('chat.pptIntent.html')
    : format === 'native_pptx' ? t('chat.pptIntent.pptx') : null;
  const images = background === 'enabled' ? t('chat.pptIntent.enabled')
    : background === 'disabled' ? t('chat.pptIntent.disabled') : null;
  if (!output && !images) return null;
  return (
    <div className='workflow-panel__intent-section'>
      <div className='workflow-panel__intent-section-title'>{t('chat.pptIntent.settings')}</div>
      <dl className='workflow-panel__intent-ppt-settings workflow-panel__intent-section-text'>
        {output && <><dt>{t('chat.pptIntent.format')}</dt><dd>{output}</dd></>}
        {images && <><dt>{t('chat.pptIntent.background')}</dt><dd>{images}</dd></>}
      </dl>
    </div>
  );
}

/** IntentPopover shows global intent + per-step intent inside a floating popover. */
function IntentPopover({
  session,
  tabs,
  onClose,
}: {
  session: WorkflowSession;
  tabs: TabDef[];
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const wrapRef = useRef<HTMLDivElement>(null);
  const isPpt = session.workflow_id === 'ppt-workflow';
  const displayText = (text: string) => {
    if (!isPpt) return text;
    // PPT startup can append the questionnaire without an "Original workflow request" header.
    const end = text.indexOf('\n\nClarification answers:\n');
    return end > 0 ? text.slice(0, end).replace(/^Original workflow request:\n/, '') : text;
  };
  const summaryText = parseSelectedSlotText(session, 'user_intent_summary', true);
  const globalText = displayText(workflowIntentText(session.intent_context, isPpt)
    || stripConfirmedParameters(isPpt ? summaryText.replace(/\r\n/g, '\n') : summaryText));
  const stepIntents = (session.steps ?? [])
    .map((s, idx) => ({
      idx: idx + 1,
      stepId: s.step_id,
      text: displayText(workflowIntentText(s.intent_context, isPpt)),
      tabLabel: tabs.find((t) => getTabStepId(t) === s.step_id)?.label ?? s.step_id,
    })).filter(s => s.text.trim() && s.text.trim() !== globalText.trim());

  useEffect(() => {
    function handleMouseDown(e: MouseEvent) {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        onClose();
      }
    }
    document.addEventListener('mousedown', handleMouseDown);
    return () => document.removeEventListener('mousedown', handleMouseDown);
  }, [onClose]);

  return (
    <div className='workflow-panel__intent-popover' ref={wrapRef} role='dialog' aria-label={t('chat.workflowIntentBtn')}
      onKeyDown={(event) => { if (event.key === 'Escape') { event.stopPropagation(); onClose(); } }}>
      <div className='workflow-panel__intent-header'>
        <div className='workflow-panel__intent-popover-title'>{t('chat.workflowIntentBtn')}</div>
        <button type='button' className='workflow-panel__intent-close' aria-label={t('common.close')} autoFocus onClick={onClose}>×</button>
      </div>
      <div className='workflow-panel__intent-body'>
        {globalText && (
          <div className='workflow-panel__intent-section'>
            <div className='workflow-panel__intent-section-title'>{t(isPpt ? 'chat.pptIntent.brief' : 'chat.workflowIntentGlobalTitle')}</div>
            <div className='workflow-panel__intent-section-text'>{globalText}</div>
          </div>
        )}
        {isPpt && globalText && session.intent_context && <PptIntentSettings context={session.intent_context} />}
        {stepIntents.length > 0 && (
          <div className='workflow-panel__intent-section'>
            <div className='workflow-panel__intent-section-title'>{t('chat.workflowIntentStepTitle')}</div>
            <div className='workflow-panel__intent-step-list'>
              {stepIntents.map((si) => (
                <div key={si.stepId} className='workflow-panel__intent-step-row'>
                  <span className='workflow-panel__intent-step-badge'>{si.idx}</span>
                  <span className='workflow-panel__intent-step-text'>{si.text}</span>
                  <span className='workflow-panel__intent-step-arrow'>→</span>
                  <span className='workflow-panel__intent-step-tab'>{si.tabLabel}</span>
                </div>
              ))}
            </div>
            <div className='workflow-panel__intent-step-note'>{t('chat.workflowIntentStepMapNote')}</div>
          </div>
        )}
        {!globalText && stepIntents.length === 0 && (
          <div className='workflow-panel__intent-empty'>{t('chat.workflowIntentEmpty')}</div>
        )}
      </div>
    </div>
  );
}

export interface WorkflowPanelControlAdapter {
  execute(intent: WorkflowPanelActionIntent): Promise<void>;
  continuationStep?(): string | undefined;
}

interface WorkflowPanelProps {
  /** Optional external host surface; omitted by native chat callers. */
  embedded?: boolean;
  externalPresentation?: ExternalWorkflowPresentation;
  /** Show persisted user-facing artifacts without execution activity or debug slots. */
  resultsOnly?: boolean;
  onRefresh?: () => Promise<void>;
  controlAdapter?: WorkflowPanelControlAdapter;

  conversationId: string;
  /** Called when the user clicks Continue or Retry — simulates sending a user message. */
  onSendMessage?: (text: string, control?: NativeWorkflowControl) => void | Promise<boolean | void>;
  /** Native Chat owns the submitted turn, including before workflow events arrive. */
  chatBusy?: boolean;
  /** The current Chat question may arrive before its workflow snapshot. */
  pendingChatQuestion?: boolean;
  /** Called when the user clicks the reference button on a slot item. */
  onReference?: (slot: SlotRevision) => void;
  /** Called after a session is successfully dismissed. */
  onDismissed?: () => void;
}

/**
 * AutoSlotGrid renders all available slot revisions in a responsive grid,
 * without requiring a pre-defined UI spec.
 */
function AutoSlotGrid({
  session,
  onRefresh,
  onReference,
  readOnly,
}: {
  session: WorkflowSession;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  if (!session.slots || session.slots.length === 0) {
    return (
      <div className='workflow-panel__empty' role='status' aria-live='polite'>
        <span>{t(workflowEmptyStateKey(session, session.current_step_id))}</span>
      </div>
    );
  }

  const bySlot: Record<string, SlotRevision[]> = {};
  for (const s of session.slots) {
    if (!s.selected) continue;
    if (!bySlot[s.slot_id]) bySlot[s.slot_id] = [];
    bySlot[s.slot_id].push(s);
  }

  return (
    <div className='workflow-panel__auto-grid'>
      {Object.entries(bySlot).map(([slotId, revisions]) => (
        <div key={slotId} className='workflow-panel__slot-group'>
          {revisions.every(revision => revision.content_type === 'image') && <span className='workflow-panel__slot-label'>{slotId}</span>}
          <div className='workflow-panel__slot-items'>
            {revisions.map((rev) => (
              <DocumentActionScope
                key={`${rev.slot_id}-${rev.list_index ?? -1}`}
                inline={rev.content_type !== 'image'}
                label={rev.caption || slotId}
              >
                <SlotRenderer
                  slot={rev}
                  workflowSession={session}
                  sessionId={session.session_id}
                  slotId={slotId}
                  revisionCount={rev.revision_count}
                  onRefresh={onRefresh}
                  onReference={onReference}
                  readOnly={readOnly}
                />
              </DocumentActionScope>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}

/**
 * CompositeSlotGrid renders a composite-layout tab where multiple slots are
 * aligned by sort_order. Each row corresponds to one sort_order value; within
 * a row, columns are laid out according to composite_layout.
 */

// ---------------------------------------------------------------------------
// Helpers for composite_layout parsing
// ---------------------------------------------------------------------------

function isInnerTabsNode(node: CompositeLayoutNode): node is InnerTabsNode {
  return typeof node === 'object' && node !== null && 'tabs' in node;
}

function isColumnNode(node: CompositeLayoutNode): node is CompositeColumnNode {
  return typeof node === 'object' && node !== null && 'slot' in node;
}

/** Resolve a leaf node to { slotId, weight }. Returns null for unknown shapes. */
function resolveColumnSlotId(
  node: CompositeLayoutNode,
): { slotId: string | InnerTabsNode; weight: number } | null {
  if (typeof node === 'string') {
    return { slotId: node, weight: 1 };
  }
  if (isColumnNode(node)) {
    if (node.slot === undefined) return null;
    return { slotId: node.slot, weight: node.weight ?? 1 };
  }
  return null;
}

/**
 * Flatten a format-C CompositePanelNode tree into a flat column list.
 * For 'row' nodes, children become columns proportioned by weight.
 * For 'column' nodes at root, we treat the whole tree as one column (single slot fallback).
 * tabs[] leaf nodes become an InnerTabsNode for backward compat rendering.
 */
function flattenFormatCNode(
  node: import('@/modules/chat/store/workflowPanel').CompositePanelNode,
  weight: number,
): Array<{ slotId: string | InnerTabsNode; weight: number }> {
  if (node.slot) {
    return [{ slotId: node.slot, weight }];
  }
  if (node.tabs && node.tabs.length > 0) {
    // Convert format-C tabs (string[]) to legacy InnerTabsNode for rendering
    const innerTabsNode: InnerTabsNode = {
      tabs: node.tabs.map((slotId) => slotId as CompositeLayoutNode),
    };
    return [{ slotId: innerTabsNode, weight }];
  }
  if (node.direction === 'row' && node.children) {
    const childWeight = node.children.reduce((s, c) => s + (c.weight ?? 1), 0);
    return node.children.flatMap((child) =>
      flattenFormatCNode(child, ((child.weight ?? 1) / childWeight) * weight),
    );
  }
  // column direction or unknown: render as a single nested block — just flatten children
  if (node.direction === 'column' && node.children) {
    // For now, render only the first child in column containers (rows handle horizontal splitting)
    // A full nested column render would require CSS grid nesting, handled in the tree renderer.
    return node.children.flatMap((child) => flattenFormatCNode(child, child.weight ?? 1));
  }
  return [];
}

/** Build the effective column list from composite_layout (or fall back to slot ids). */
function buildColumns(
  tab: TabDef,
): Array<{ slotId: string | InnerTabsNode; weight: number }> {
  const layout = tab.composite_layout;
  if (!layout) {
    return tab.slots.map((s) => ({ slotId: s.id, weight: 1 }));
  }

  // Format C: { direction, children } tree
  if (!Array.isArray(layout) && typeof layout === 'object' && 'direction' in layout) {
    const result = flattenFormatCNode(
      layout as import('@/modules/chat/store/workflowPanel').CompositePanelNode,
      1,
    );
    return result.length > 0 ? result : tab.slots.map((s) => ({ slotId: s.id, weight: 1 }));
  }

  // Legacy array format
  if (!Array.isArray(layout) || layout.length === 0) {
    return tab.slots.map((s) => ({ slotId: s.id, weight: 1 }));
  }
  const first = layout[0];
  const cols =
    Array.isArray(first)
      ? (first as CompositeLayoutNode[])
      : layout as CompositeLayoutNode[];
  return cols
    .map((n) => resolveColumnSlotId(n))
    .filter((c): c is NonNullable<typeof c> => c !== null);
}

function getTabStepId(tab: TabDef): string | undefined {
  return tab.step_id ?? tab.id;
}

function revisionMatchesTabScope(
  session: WorkflowSession,
  tab: TabDef,
  slot: SlotRevision,
  scope: 'selected' | 'tab',
): boolean {
  if (scope === 'selected') {
    return Boolean(slot.selected);
  }
  return workflowSlotMatchesTabScope(tab, session.steps, slot);
}

/** Slot ids that currently have at least one revision under the tab's empty-column scope. */
function getPresentSlotIds(
  tab: TabDef,
  session: WorkflowSession,
  scope: 'selected' | 'tab' = 'selected',
): Set<string> {
  const participating = new Set(tab.slots.map((s) => s.id));
  const present = new Set<string>();
  for (const slot of session.slots ?? []) {
    if (!participating.has(slot.slot)) continue;
    if (!revisionMatchesTabScope(session, tab, slot, scope)) continue;
    present.add(slot.slot);
  }
  return present;
}

/**
 * Resolve which slot ids should be visible for a tab from `composite_behavior`.
 * Empty slots are hidden by default; explicit false retains authoring placeholders.
 */
function resolveVisibleSlotIds(
  tab: TabDef,
  session: WorkflowSession,
): Set<string> | null {
  const behavior = tab.composite_behavior ?? {};

  const scope = behavior.empty_column_scope === 'tab' ? 'tab' : 'selected';
  const present = getPresentSlotIds(tab, session, scope);
  // Scoped composites retain historical rows after an upstream edit. Use the
  // same revisions for column visibility, otherwise only the filmstrip survives.
  if (session.workflow_id === 'ppt-workflow' && tab.layout === 'composite' && resolveWorkflowTabStepId(tab, session.steps)) {
    for (const slot of session.slots ?? []) {
      if (!slot.selected && workflowSlotMatchesTabScope(tab, session.steps, slot)) {
        present.add(slot.slot);
      }
    }
  }
  const allowed = new Set(tab.slots.map((s) => s.id));

  for (const group of behavior.mutually_exclusive ?? []) {
    const members = (group.slots ?? []).filter((id) => allowed.has(id));
    if (members.length < 2) continue;
    const prefer = (group.prefer?.length ? group.prefer : members)
      .filter((id) => members.includes(id));
    const winner = prefer.find((id) => present.has(id))
      ?? members.find((id) => present.has(id));
    if (!winner) continue;
    for (const id of members) {
      if (id !== winner) allowed.delete(id);
    }
  }

  if (behavior.hide_empty_columns !== false) {
    for (const id of [...allowed]) {
      if (!present.has(id)) allowed.delete(id);
    }
  }

  return allowed;
}

function filterColumnsByVisibleSlots(
  columns: Array<{ slotId: string | InnerTabsNode; weight: number }>,
  visible: Set<string> | null,
): Array<{ slotId: string | InnerTabsNode; weight: number }> {
  if (!visible) return columns;
  const filtered = columns.filter((col) => {
    if (typeof col.slotId !== 'string') return true;
    return visible.has(col.slotId);
  });
  return filtered;
}

function getTabSlotRevisions(
  session: WorkflowSession,
  tab: TabDef,
  artifactKey: string,
): SlotRevision[] {
  return (session.slots ?? []).filter(
    (slot) => slot.slot === artifactKey
      && workflowSlotMatchesTabScope(tab, session.steps, slot),
  );
}

function isStructuredArtifactRevision(slot: SlotRevision): boolean {
  if (slot.content_type === 'json') return true;
  const raw = slot.artifact_value;
  if (!raw || typeof raw !== 'object') return false;
  if (raw.type === 'json') return true;
  const source = String(raw.filename ?? raw.name ?? raw.path ?? raw.url ?? '');
  const normalized = source.split(/[?#]/, 1)[0].toLowerCase();
  return isWriterIrSource(normalized) || normalized.endsWith('.json');
}

/** Prefer a structured sibling artifact over its Markdown export when both exist. */
function resolvePreferredStructuredSlotDefs(tab: TabDef, session: WorkflowSession): SlotDef[] {
  const declaredSlotIds = new Set(tab.slots.map((slot) => slot.id));

  return tab.slots.flatMap((slotDef) => {
    if (!slotDef.id.endsWith('_md')) return [slotDef];
    const irSlotId = slotDef.id.slice(0, -3);
    const hasIRArtifact = getTabSlotRevisions(session, tab, irSlotId)
      .some(isStructuredArtifactRevision);
    if (!hasIRArtifact) return [slotDef];
    if (declaredSlotIds.has(irSlotId)) return [];

    return [{
      ...slotDef,
      id: irSlotId,
      label: slotDef.label.replace(/\s*[（(]\s*markdown\s*[）)]/i, '').trim() || irSlotId,
      type: 'text',
    }];
  });
}

/** Pick the first HTML material in this composite row for its filmstrip thumbnail. */
function findCompositeHtmlRevision(
  session: WorkflowSession,
  tab: TabDef,
  sortOrder: number,
): SlotRevision | undefined {
  for (const slot of tab.slots) {
    if (slot.widget?.widgetType !== 'html-slide') continue;
    const revision = findSlotRevision(session, tab, slot.id, sortOrder);
    if (revision) return revision;
  }
  return undefined;
}

/** Get all distinct sort_orders present across the participating slots. */
function getCompositeRows(
  tab: TabDef,
  session: WorkflowSession,
): number[] {
  const participating = new Set(tab.slots.map((s) => s.id));
  const repeatedSlots = new Set(tab.composite_behavior?.repeat_single_slots);
  const orders = new Set<number>();
  let hasRepeatedSingle = false;
  const scopeStepId = resolveWorkflowTabStepId(tab, session.steps);
  for (const slot of session.slots ?? []) {
    const matchesTabStep = scopeStepId ? slot.step_id === scopeStepId : slot.selected;
    if (!matchesTabStep || !participating.has(slot.slot) || slot.sort_order === undefined) continue;
    if (slot.sort_order === 0 && slot.list_index == null && repeatedSlots.has(slot.slot)) {
      hasRepeatedSingle = true;
      continue;
    }
    orders.add(slot.sort_order);
  }
  if (!orders.size && hasRepeatedSingle) return [0];
  return Array.from(orders).sort((a, b) => a - b);
}

/** File deliveries belong to the whole result, not to an ordered preview page. */
function compositeFileDeliveries(tab: TabDef, session: WorkflowSession): SlotDef[] {
  if (!tab.composite_tab_position) return [];
  return tab.slots.filter(slot => {
    if (slot.type !== 'file' || slot.cardinality === 'list' || slot.widget?.widgetType === 'html-slide'
      || tab.composite_behavior?.repeat_single_slots?.includes(slot.id)) return false;
    const revisions = getTabSlotRevisions(session, tab, slot.id);
    return slot.cardinality === 'single' || (revisions.length <= 1
      && !revisions.some(revision => revision.list_index != null));
  });
}

/** Preserve the declared tree/legacy layout while removing whole-result files. */
function compositePageLayout(layout: TabDef['composite_layout'], files: Set<string>): TabDef['composite_layout'] {
  const prune = (value: unknown): unknown => {
    if (typeof value === 'string') return files.has(value) ? undefined : value;
    if (Array.isArray(value)) return value.map(prune).filter(item => item !== undefined);
    if (!value || typeof value !== 'object') return value;
    const node = { ...value } as Record<string, unknown>;
    if ('slot' in node) {
      node.slot = prune(node.slot);
      if (node.slot === undefined) return undefined;
    }
    for (const key of ['children', 'tabs']) {
      if (!Array.isArray(node[key])) continue;
      node[key] = prune(node[key]);
      if ((node[key] as unknown[]).length === 0) return undefined;
    }
    return node;
  };
  return prune(layout) as TabDef['composite_layout'];
}

/** Find a slot revision for (slot, sort_order). */
function findSlotRevision(
  session: WorkflowSession,
  tab: TabDef,
  artifactKey: string,
  sortOrder: number,
): SlotRevision | undefined {
  const revisions = getTabSlotRevisions(session, tab, artifactKey);
  const selected = revisions.find(slot => slot.selected && slot.sort_order === sortOrder);
  return selected ?? findAlignedCompositeRevision(
    revisions,
    sortOrder,
    tab.composite_behavior?.repeat_single_slots?.includes(artifactKey) ?? false,
  );
}

// ---------------------------------------------------------------------------
// InnerTabsCell: renders an {tabs: [...]} node for a single row
// ---------------------------------------------------------------------------

function InnerTabsCell({
  tabsNode,
  tab,
  session,
  slotDefs,
  sortOrder,
  onRefresh,
  onReference,
  hideImageMutationActions,
  readOnly,
}: {
  tabsNode: InnerTabsNode;
  tab: TabDef;
  session: WorkflowSession;
  slotDefs: SlotDef[];
  sortOrder: number;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  hideImageMutationActions?: boolean;
  readOnly?: boolean;
}) {
  const [activeIdx, setActiveIdx] = useState(0);

  const innerSlotIds = tabsNode.tabs
    .map((n) => (typeof n === 'string' ? n : isColumnNode(n) ? (typeof n.slot === 'string' ? n.slot : null) : null))
    .filter((id): id is string => id !== null)
    .filter((slotId) => Boolean(findSlotRevision(session, tab, slotId, sortOrder)));

  useEffect(() => {
    if (activeIdx >= innerSlotIds.length) setActiveIdx(0);
  }, [activeIdx, innerSlotIds.length]);

  if (innerSlotIds.length === 0) {
    return <div className='composite-cell__empty'>—</div>;
  }

  return (
    <div className='composite-cell__inner-tabs'>
      <div className='composite-cell__inner-tab-bar' role='tablist'>
        {innerSlotIds.map((slotId, i) => {
          const def = slotDefs.find((s) => s.id === slotId);
          return (
            <button
              key={slotId}
              role='tab'
              aria-selected={i === activeIdx}
              className={`composite-cell__inner-tab-btn${i === activeIdx ? ' composite-cell__inner-tab-btn--active' : ''}`}
              onClick={() => setActiveIdx(i)}
              type='button'
            >
              {def?.label ?? slotId}
            </button>
          );
        })}
      </div>
      {innerSlotIds.map((slotId, i) => {
        const def = slotDefs.find((s) => s.id === slotId);
        const artifactKey = def?.id ?? slotId;
        const rev = findSlotRevision(session, tab, artifactKey, sortOrder);
        return (
          <div key={slotId} role='tabpanel' hidden={i !== activeIdx}>
            {rev ? (
              <DocumentActionScope inline={def?.type !== 'image' && def?.widget?.widgetType !== 'html-slide'} showTitle={false} label={def?.label ?? slotId}>
                <SlotRenderer
                  slot={rev}
                  workflowSession={session}
                  widget={session.workflow_id === 'ppt-workflow' && slotId === 'slide_outline'
                  ? { ...def?.widget, widgetType: 'ppt-prompt' } : def?.widget}
                  expectedType={def?.type}
                  sessionId={session.session_id}
                  slotId={slotId}
                  revisionCount={rev.revision_count}
                  onRefresh={onRefresh}
                  onReference={onReference}
                  hideImageMutationActions={hideImageMutationActions}
                  readOnly={readOnly}
                />
              </DocumentActionScope>
            ) : (
              <div className='composite-cell__empty'>—</div>
            )}
          </div>
        );
      })}
    </div>
  );
}

// ---------------------------------------------------------------------------
// CompositeSlotGrid
// ---------------------------------------------------------------------------

type PageBarPosition = 'top' | 'bottom' | 'left' | 'right';

function CompositeThumbnailRail({
  position,
  pages,
  currentPage,
  onChange,
  onReorder,
  reordering = false,
  tab,
  session,
}: {
  position: PageBarPosition;
  pages: number[];
  currentPage: number;
  onChange: (page: number) => void;
  onReorder?: (nextPages: number[]) => void | Promise<void>;
  reordering?: boolean;
  tab: TabDef;
  session: WorkflowSession;
}) {
  const { t } = useTranslation();
  const isCol = position === 'left' || position === 'right';
  const idx = Math.max(0, pages.indexOf(currentPage));
  const dragPagesRef = useRef<Set<number>>(new Set());
  const thumbnailRefs = useRef(new Map<number, SlideThumbHandle>());
  const [insertIdx, setInsertIdx] = useState<number | null>(null);
  const [selectedPages, setSelectedPages] = useState<Set<number>>(new Set());
  const [draggingPages, setDraggingPages] = useState<Set<number>>(new Set());

  useEffect(() => {
    const available = new Set(pages);
    setSelectedPages((selected) => {
      const next = new Set(Array.from(selected).filter((page) => available.has(page)));
      if (next.size === selected.size) return selected;
      return next;
    });
  }, [pages.join(',')]);

  const computeInsertIdx = useCallback((event: React.DragEvent, itemIdx: number) => {
    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
    if (isCol) return event.clientY < rect.top + rect.height / 2 ? itemIdx : itemIdx + 1;
    return event.clientX < rect.left + rect.width / 2 ? itemIdx : itemIdx + 1;
  }, [isCol]);

  const handlePageClick = (sortOrder: number, event: React.MouseEvent) => {
    if (event.ctrlKey || event.metaKey) {
      setSelectedPages((selected) => {
        const next = new Set(selected);
        if (next.has(sortOrder)) next.delete(sortOrder);
        else next.add(sortOrder);
        return next;
      });
    } else {
      setSelectedPages(new Set([sortOrder]));
    }
    onChange(sortOrder);
  };

  const handleDragStart = (sortOrder: number, event: React.DragEvent) => {
    if (!onReorder || reordering) return;
    const moving = selectedPages.has(sortOrder)
      ? new Set(selectedPages)
      : new Set([sortOrder]);
    dragPagesRef.current = moving;
    setSelectedPages(moving);
    setDraggingPages(moving);
    event.dataTransfer.setData(
      'application/x-workflow-page-sort',
      JSON.stringify(Array.from(moving)),
    );
    event.dataTransfer.effectAllowed = 'move';
  };

  const handleDragOver = (pageIdx: number, event: React.DragEvent) => {
    if (!onReorder || dragPagesRef.current.size === 0) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = 'move';
    setInsertIdx(computeInsertIdx(event, pageIdx));
  };

  const resetDrag = () => {
    dragPagesRef.current = new Set();
    setInsertIdx(null);
    setDraggingPages(new Set());
  };

  const handleDrop = async (pageIdx: number, event: React.DragEvent) => {
    event.preventDefault();
    const moving = dragPagesRef.current;
    const gapIdx = computeInsertIdx(event, pageIdx);
    resetDrag();
    if (!moving.size || !onReorder) return;
    const next = moveSelectedCompositePages(pages, moving, gapIdx);
    if (sameCompositePageOrder(next, pages)) return;
    await onReorder(next);
    setSelectedPages(new Set());
  };

  const canDrag = Boolean(onReorder) && !reordering;
  const hasAnyHtmlPreview = pages.some((sortOrder) =>
    Boolean(findCompositeHtmlRevision(session, tab, sortOrder)),
  );

  return (
    <div
      className={[
        'composite-thumb-rail',
        `composite-thumb-rail--${isCol ? 'col' : 'row'}`,
        `composite-thumb-rail--${position}`,
        !hasAnyHtmlPreview ? 'composite-thumb-rail--compact' : '',
      ].filter(Boolean).join(' ')}
      onDragLeave={canDrag ? (event) => {
        if (!(event.currentTarget as HTMLElement).contains(event.relatedTarget as Node | null)) {
          setInsertIdx(null);
        }
      } : undefined}
    >
      <div className='composite-thumb-rail__nav'>
        <button
          type='button'
          className='composite-thumb-rail__arrow'
          disabled={idx <= 0 || reordering}
          onClick={() => idx > 0 && onChange(pages[idx - 1])}
          aria-label={t('chat.workflowPreviousPage')}
        >
          {isCol ? '↑' : '←'}
        </button>
        <div
          className={`composite-thumb-rail__list composite-thumb-rail__list--${isCol ? 'col' : 'row'}`}
          role='list'
        >
          {canDrag && <div className={`composite-thumb-rail__insert${insertIdx === 0 ? ' composite-thumb-rail__insert--active' : ''}`} aria-hidden='true' />}
          {pages.map((sortOrder, pageIdx) => {
            const revision = findCompositeHtmlRevision(session, tab, sortOrder);
            const hasHtmlPreview = Boolean(revision);
            const selected = selectedPages.has(sortOrder);
            const dragging = draggingPages.has(sortOrder);
            return (
              <React.Fragment key={`${sortOrder}-${pageIdx}`}>
                <button
                  type='button'
                  role='listitem'
                  draggable={canDrag}
                  className={[
                    'composite-thumb-rail__item',
                    sortOrder === currentPage ? 'composite-thumb-rail__item--active' : '',
                    selected ? 'composite-thumb-rail__item--selected' : '',
                    canDrag ? 'composite-thumb-rail__item--draggable' : '',
                    dragging ? 'composite-thumb-rail__item--dragging' : '',
                    !hasHtmlPreview ? 'composite-thumb-rail__item--fallback' : '',
                  ].filter(Boolean).join(' ')}
                  onClick={(event) => {
                    thumbnailRefs.current.get(sortOrder)?.retry();
                    handlePageClick(sortOrder, event);
                  }}
                  onDragStart={(event) => handleDragStart(sortOrder, event)}
                  onDragOver={(event) => handleDragOver(pageIdx, event)}
                  onDrop={(event) => { void handleDrop(pageIdx, event); }}
                  onDragEnd={resetDrag}
                  title={canDrag ? t('chat.workflowPageMultiSelectDragHint') : undefined}
                  aria-label={t('chat.workflowRowAria', { index: pageIdx + 1 })}
                  aria-current={sortOrder === currentPage ? 'true' : undefined}
                  aria-pressed={selected}
                >
                  {hasHtmlPreview && <span className='composite-thumb-rail__badge'>{pageIdx + 1}</span>}
                  {selectedPages.size > 1 && selected && (
                    <span className='composite-thumb-rail__selection-badge' aria-hidden='true'>
                      {selectedPages.size}
                    </span>
                  )}
                  <span
                    className={`composite-thumb-rail__preview${hasHtmlPreview ? '' : ' composite-thumb-rail__preview--fallback'}`}
                    aria-hidden='true'
                  >
                    {revision ? (
                      <SlideThumb slot={revision} sessionId={session.session_id} ref={handle => {
                        if (handle) thumbnailRefs.current.set(sortOrder, handle);
                        else thumbnailRefs.current.delete(sortOrder);
                      }} />
                    ) : (
                      <span className='composite-thumb-rail__page-number'>{pageIdx + 1}</span>
                    )}
                  </span>
                </button>
                {canDrag && <div className={`composite-thumb-rail__insert${insertIdx === pageIdx + 1 ? ' composite-thumb-rail__insert--active' : ''}`} aria-hidden='true' />}
              </React.Fragment>
            );
          })}
        </div>
        <button
          type='button'
          className='composite-thumb-rail__arrow'
          disabled={idx >= pages.length - 1 || reordering}
          onClick={() => idx < pages.length - 1 && onChange(pages[idx + 1])}
          aria-label={t('chat.workflowNextPage')}
        >
          {isCol ? '↓' : '→'}
        </button>
      </div>
    </div>
  );
}

function isPptPreviewRevision(slot: SlotRevision): boolean {
  return slot.step_id === 'generate_ppt' && slot.sort_order !== undefined
    && (slot.slot === 'preview_html' || slot.slot === 'preview_notes');
}

function pptPreviewPosition(slot: SlotRevision): string {
  return `${slot.slot}:${slot.sort_order}`;
}

function usePptPreviewDuringRetry(session: WorkflowSession, tab: TabDef, provisional = false): WorkflowSession {
  const saved = useRef<{ sessionId: string; slots: Map<string, SlotRevision> } | null>(null);
  const enabled = session.workflow_id === 'ppt-workflow' && tab.step_id === 'generate_ppt'
    && tab.slots.some(slot => slot.id === 'preview_html');
  const succeeded = enabled && workflowTabStatus(tab, session) === 'succeeded';
  useEffect(() => {
    if (!enabled || provisional) return;
    const latest = (session.slots ?? []).filter(slot => slot.selected && isPptPreviewRevision(slot));
    const slots = succeeded || saved.current?.sessionId !== session.session_id
      ? new Map<string, SlotRevision>() : new Map(saved.current.slots);
    for (const slot of latest) slots.set(pptPreviewPosition(slot), slot);
    saved.current = { sessionId: session.session_id, slots };
  }, [enabled, succeeded, provisional, session.session_id, session.slots]);

  if (!enabled || succeeded || saved.current?.sessionId !== session.session_id) return session;
  const slots = session.slots ?? [];
  const current = new Set(slots.filter(isPptPreviewRevision).map(pptPreviewPosition));
  // Rewinds can temporarily clear the selected outputs. Keep the last saved
  // previews for display while the replacement attempt publishes its pages.
  const previous = [...saved.current.slots.entries()]
    .filter(([position]) => !current.has(position))
    .map(([, slot]) => ({ ...slot, selected: false }));
  return previous.length ? { ...session, slots: [...slots, ...previous] } : session;
}

function CompositeSlotGrid({
  tab: declaredTab,
  session: activeSession,
  onRefresh,
  onReference,
  onFocusSortOrder,
  readOnly,
}: {
  tab: TabDef;
  session: WorkflowSession;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  onFocusSortOrder?: (sortOrder: number | undefined) => void;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const pageGroups = React.useContext(PageGroupContext);
  const tabActive = React.useContext(WorkflowPanelTabActiveContext);
  const reorderSlotItems = useWorkflowStore((state) => state.reorderSlotItems);
  const session = usePptPreviewDuringRetry(activeSession, declaredTab, readOnly);
  const showingPreviousPreviews = session !== activeSession;
  const fileDefinitions = compositeFileDeliveries(declaredTab, session);
  const fileIds = new Set(fileDefinitions.map(slot => slot.id));
  const tab = fileIds.size ? { ...declaredTab,
    slots: declaredTab.slots.filter(slot => !fileIds.has(slot.id)),
    composite_layout: compositePageLayout(declaredTab.composite_layout, fileIds),
  } : declaredTab;
  const visibleFileIds = resolveVisibleSlotIds(declaredTab, session);
  const fileDeliveries = fileDefinitions.flatMap(definition => {
    if (visibleFileIds && !visibleFileIds.has(definition.id)) return [];
    const revisions = getTabSlotRevisions(session, declaredTab, definition.id);
    const revision = revisions.find(item => item.selected) ?? revisions[0];
    return revision ? [{ definition, revision }] : [];
  });
  const rows = getCompositeRows(tab, session);
  const columns = filterColumnsByVisibleSlots(
    buildColumns(tab),
    resolveVisibleSlotIds(tab, session),
  );
  const hideEmptyCells = tab.composite_behavior?.hide_empty_columns !== false;
  const hideImageMutationActions = ['result', 'generate_image', 'enhance_image'].includes(tab.id);

  // Compute total weight for flex proportions.
  const totalWeight = columns.reduce((s, c) => s + c.weight, 0) || 1;
  const pageBarPosition = tab.composite_tab_position as PageBarPosition | undefined;
  const paged = Boolean(pageBarPosition);
  const stackCompositeCells = Boolean(
    tab.composite_layout
      && !Array.isArray(tab.composite_layout)
      && tab.composite_layout.direction === 'column',
  );
  const flushPptPage = useRef<(() => Promise<boolean>) | null>(null);
  const [slideExpanded, setSlideExpanded] = useState(false);
  const [localPage, setLocalPage] = useState<number | null>(null);
  const currentPage = tab.page_group ? (pageGroups.pages[tab.page_group] ?? null) : localPage;
  const setCurrentPage = (page: number | null) => {
    if (tab.page_group && page !== null) pageGroups.select(tab.page_group, page);
    else setLocalPage(page);
  };
  const [reorderError, setReorderError] = useState<string | null>(null);
  const [reordering, setReordering] = useState(false);

  useEffect(() => {
    if (!paged || !tabActive) return;
    if (!rows.length) {
      setCurrentPage(null);
      return;
    }
    if (currentPage == null || !rows.includes(currentPage)) setCurrentPage(rows[0]);
  }, [paged, tabActive, currentPage, rows.join(',')]);

  useEffect(() => {
    if (paged && tabActive) onFocusSortOrder?.(currentPage ?? undefined);
  }, [paged, tabActive, currentPage, onFocusSortOrder]);

  const activePage = currentPage != null && rows.includes(currentPage) ? currentPage : rows[0];
  const pageSlide = session.workflow_id === 'ppt-workflow' && tab.step_id === 'generate_ppt'
    ? findSlotRevision(session, tab, 'preview_html', activePage) : undefined;
  const pageNotes = pageSlide ? findSlotRevision(session, tab, 'preview_notes', activePage) : undefined;
  const pptRunning = Boolean(pageSlide && workflowTabStatus(tab, session) !== 'succeeded');
  const editPage = pageSlide?.selected && pageSlide.list_index != null && !pptRunning && !readOnly
    && !isSlideSpecArtifact(pageSlide.artifact_value);
  const changePage = async (page: number) => {
    if (!flushPptPage.current || await flushPptPage.current()) setCurrentPage(page);
  };
  const reorderableCompositeSlotIds = tab.slots
    .filter((slot) => slot.cardinality === 'list' && slot.ordered)
    .map((slot) => slot.id)
    .filter((slotId) => getTabSlotRevisions(session, tab, slotId)
      .filter((revision) => revision.selected && revision.list_index !== undefined)
      .length > 1);
  const canReorderPages = paged
    && rows.length > 1
    && reorderableCompositeSlotIds.length > 0
    && !readOnly
    && !showingPreviousPreviews;

  const handlePageReorder = useCallback(async (nextPages: number[]) => {
    if (!canReorderPages || reordering || nextPages.length !== rows.length) return;
    if (flushPptPage.current && !await flushPptPage.current()) return;
    if (nextPages.every((page, index) => page === rows[index])) return;

    const focusedVisualIdx = Math.max(0, nextPages.indexOf(activePage));
    // Composite pagination aligns every participating ordered-list slot by its
    // visual sort_order. Reorder all such slots together so page identity stays
    // aligned for text, images, HTML previews, notes, and future widget types.
    setReordering(true);
    setReorderError(null);
    try {
      const changes = new Map<string, ReturnType<typeof buildPageOrderChange>>();
      for (const linkedTab of linkedPageTabs(tab, pageGroups.tabs)) {
        for (const slot of linkedTab.slots) {
          if (slot.cardinality !== 'list' || !slot.ordered || changes.has(slot.id)) continue;
          const change = buildPageOrderChange(slot.id, getTabSlotRevisions(session, linkedTab, slot.id), nextPages);
          if (change) changes.set(slot.id, change);
        }
      }
      const [first, ...rest] = [...changes.values()].filter((change): change is NonNullable<typeof change> => change !== null);
      if (!first) return;
      await reorderSlotItems(session.session_id, first.slot_id, first.order, first.version, rest);
      await onRefresh?.();
      const nextFocusedPage = focusedVisualIdx + 1;
      setCurrentPage(nextFocusedPage);
      onFocusSortOrder?.(nextFocusedPage);
    } catch (error) {
      setReorderError(error instanceof Error ? error.message : t('chat.workflowPageReorderFailed'));
    } finally {
      setReordering(false);
    }
  }, [activePage, canReorderPages, onFocusSortOrder, onRefresh, reorderSlotItems, reordering, reorderableCompositeSlotIds, rows, session, tab, t, pageGroups]);

  if (rows.length === 0 && fileDeliveries.length === 0) {
    return (
      <div className='workflow-panel__empty' role='status' aria-live='polite'>
        <span>{t(workflowEmptyStateKey(session, resolveWorkflowTabStepId(tab, session.steps)))}</span>
      </div>
    );
  }

  const files = fileDeliveries.length > 0 && <div className='composite-file-deliveries'>
    {fileDeliveries.map(({ definition, revision }) => <section key={definition.id}
      className='composite-file-deliveries__item' aria-label={definition.label}>
      <DocumentActionScope inline label={definition.label}>
        <SlotRenderer slot={revision} workflowSession={session} widget={definition.widget}
          expectedType={definition.type} sessionId={session.session_id} slotId={definition.id}
          revisionCount={revision.revision_count} onRefresh={onRefresh} onReference={onReference}
          readOnly={readOnly} />
      </DocumentActionScope>
    </section>)}
  </div>;

  if (rows.length === 0) return <div className='composite-files-only'>{files}</div>;

  const renderSlotCell = (
    slotId: string,
    sortOrder: number,
    key: React.Key,
    style?: React.CSSProperties,
  ) => {
    const def = tab.slots.find((slot) => slot.id === slotId);
    const rev = findSlotRevision(session, tab, def?.id ?? slotId, sortOrder);
    const documentActions = def?.type !== 'image' && def?.widget?.widgetType !== 'html-slide';
    if (!rev && hideEmptyCells) return null;
    return (
      <div key={key} className='composite-grid__cell' style={style}>
        {def?.label && (!documentActions || !rev) && <span className='composite-grid__cell-label'>{def.label}</span>}
        {rev ? (
          <DocumentActionScope inline={documentActions} label={def?.label ?? slotId}>
            <SlotRenderer
              slot={rev}
              workflowSession={session}
              widget={session.workflow_id === 'ppt-workflow' && slotId === 'slide_outline'
                  ? { ...def?.widget, widgetType: 'ppt-prompt' } : def?.widget}
              slideNavigation={paged ? {
                index: rows.indexOf(activePage),
                total: rows.length,
                expanded: slideExpanded,
                onExpandedChange: setSlideExpanded,
                onChange: (index) => {
                  if (index >= 0 && index < rows.length) void changePage(rows[index]);
                },
              } : undefined}
              expectedType={def?.type}
              sessionId={session.session_id}
              slotId={slotId}
              revisionCount={rev.revision_count}
              onRefresh={onRefresh}
              onReference={onReference}
              hideImageMutationActions={hideImageMutationActions}
              readOnly={readOnly || (pptRunning && isPptPreviewRevision(rev)) || (session.workflow_id === 'ppt-workflow' && isPptPreviewRevision(rev) && !rev.selected)}
            />
          </DocumentActionScope>
        ) : (
          <div className='composite-grid__cell-empty'>—</div>
        )}
      </div>
    );
  };

  const hasNestedContainer = (node: CompositePanelNode): boolean =>
    Boolean(node.children?.some((child) => child.direction || hasNestedContainer(child)));

  const formatCLayout = tab.composite_layout && !Array.isArray(tab.composite_layout)
    ? tab.composite_layout
    : undefined;
  const nodeHasRevision = (node: CompositePanelNode, sortOrder: number): boolean => {
    if (node.slot) return Boolean(findSlotRevision(session, tab, node.slot, sortOrder));
    if (node.tabs?.length) {
      return node.tabs.some((slotId) => Boolean(findSlotRevision(session, tab, slotId, sortOrder)));
    }
    return Boolean(node.children?.some((child) => nodeHasRevision(child, sortOrder)));
  };
  const renderNestedComposite = (
    node: CompositePanelNode,
    sortOrder: number,
    path: string,
    root = false,
  ): React.ReactNode => {
    if (node.slot) return renderSlotCell(node.slot, sortOrder, path);
    if (node.tabs?.length) {
      const tabSlotIds = (node.tabs as unknown[])
        .map((item) => typeof item === 'string'
          ? item
          : String((item as { slot?: string })?.slot ?? ''))
        .filter(Boolean);
      return (
        <div key={path} className='composite-grid__cell'>
          <InnerTabsCell
            tabsNode={{ tabs: tabSlotIds }}
            tab={tab}
            session={session}
            slotDefs={tab.slots}
            sortOrder={sortOrder}
            onRefresh={onRefresh}
            onReference={onReference}
            hideImageMutationActions={hideImageMutationActions}
            readOnly={readOnly}
          />
        </div>
      );
    }
    if (!node.direction || !node.children?.length) {
      return hideEmptyCells ? null : <div key={path} className='composite-grid__cell-empty'>—</div>;
    }
    const children = filterPresentCompositeItems(
      node.children,
      (child) => nodeHasRevision(child, sortOrder),
      hideEmptyCells,
    );
    if (children.length === 0) return null;
    return (
      <div
        key={path}
        className={`composite-grid__tree composite-grid__tree--${node.direction}${root ? ' composite-grid__tree--root' : ''}`}
      >
        {children.map((child, index) => (
          <div
            key={`${path}-${index}`}
            className='composite-grid__tree-child'
            style={{ flex: `${child.weight ?? 1} 1 0` }}
          >
            {renderNestedComposite(child, sortOrder, `${path}-${index}`)}
          </div>
        ))}
      </div>
    );
  };

  const renderRow = (sortOrder: number) => {
    const rowColumns = filterPresentCompositeItems(
      columns,
      (column) => {
        if (typeof column.slotId === 'string') {
          return Boolean(findSlotRevision(session, tab, column.slotId, sortOrder));
        }
        return column.slotId.tabs.some((node) => {
          const slotId = typeof node === 'string'
            ? node
            : isColumnNode(node) && typeof node.slot === 'string'
              ? node.slot
              : undefined;
          return slotId ? Boolean(findSlotRevision(session, tab, slotId, sortOrder)) : false;
        });
      },
      hideEmptyCells,
    );
    const rowTotalWeight = rowColumns.reduce((sum, column) => sum + column.weight, 0) || totalWeight;
    const documentRow = rowColumns.every(column => {
      const def = tab.slots.find(slot => slot.id === column.slotId);
      return def && def.type !== 'image' && def.widget?.widgetType !== 'html-slide';
    });
    return (
        <div
          key={sortOrder}
          className={`composite-grid__row${documentRow ? ' composite-grid__row--documents' : ''}${formatCLayout && hasNestedContainer(formatCLayout) ? ' composite-grid__row--tree' : stackCompositeCells ? ' composite-grid__row--stack' : ''}`}
          onClick={() => onFocusSortOrder?.(sortOrder)}
          role='button'
          tabIndex={0}
          aria-label={t('chat.workflowRowAria', { index: sortOrder })}
        >
          {formatCLayout && hasNestedContainer(formatCLayout)
            ? renderNestedComposite(formatCLayout, sortOrder, `page-${sortOrder}`, true)
            : rowColumns.map((col, colIdx) => {
            const flexBasis = `${(col.weight / rowTotalWeight) * 100}%`;
            if (isInnerTabsNode(col.slotId)) {
              return (
                <div
                  key={colIdx}
                  className='composite-grid__cell'
                  style={{ flexBasis, flexGrow: col.weight, flexShrink: 1 }}
                >
                  <InnerTabsCell
                    tabsNode={col.slotId}
                    tab={tab}
                    session={session}
                    slotDefs={tab.slots}
                    sortOrder={sortOrder}
                    onRefresh={onRefresh}
                    onReference={onReference}
                    hideImageMutationActions={hideImageMutationActions}
                    readOnly={readOnly}
                  />
                </div>
              );
            }
            const slotId = col.slotId as string;
            return renderSlotCell(slotId, sortOrder, slotId, {
              flexBasis,
              flexGrow: col.weight,
              flexShrink: 1,
            });
          })}
        </div>
    );
  };

  if (!paged) {
    return <div className='composite-grid'>{rows.map(renderRow)}</div>;
  }

  const rail = (
    <CompositeThumbnailRail
      position={pageBarPosition!}
      pages={rows}
      currentPage={activePage}
      onChange={changePage}
      onReorder={canReorderPages ? handlePageReorder : undefined}
      reordering={reordering}
      tab={tab}
      session={session}
    />
  );

  return (
    <div className='composite-shell composite-shell--paged'>
      {files}
      <div className={`composite-with-pagebar composite-with-pagebar--${pageBarPosition}`}>
        {(pageBarPosition === 'top' || pageBarPosition === 'left') && rail}
        <div className='composite-main'>
          <WorkflowTabActions actions={declaredTab.actions} tab={declaredTab} session={session} rows={rows} />
          {session.workflow_id === 'ppt-workflow' && tab.slots.some(def => {
            const revision = findSlotRevision(session, tab, def.id, activePage);
            return revision && !revision.selected;
          }) && (
            <div role='status'>{t('chat.workflowStalePreview')}</div>
          )}
          {reorderError && <span className='composite-toolbar__error'>{reorderError}</span>}
          <div className='composite-grid composite-grid--paged'>{editPage && pageSlide
            ? <PptPageEditor key={session.session_id + ':' + pageSlide.list_index} sessionId={session.session_id}
                stateVersion={session.state_version} slide={pageSlide} notes={pageNotes?.selected ? pageNotes : undefined} flushRef={flushPptPage} refresh={onRefresh}>
                {renderRow(activePage)}
              </PptPageEditor>
            : renderRow(activePage)}</div>
        </div>
        {(pageBarPosition === 'bottom' || pageBarPosition === 'right') && rail}
      </div>
    </div>
  );
}

/**
 * TabSlotGrid renders slots according to the workflow UI tab definition.
 * Passes sort_order, sessionId, slotId to each SlotRenderer for Phase 3 actions.
 */
// ---------------------------------------------------------------------------
// SortableImageList — drag-and-drop reordering for image list slots
// Uses HTML5 native drag events; no external library needed.
// Insert indicator is a vertical line between items, not a highlight on the item.
// ---------------------------------------------------------------------------

function SortableImageList({
  revisions,
  session,
  slotDef,
  isDraggable,
  onRefresh,
  onReference,
  onFocusSortOrder,
  onAddItem,
  readOnly,
}: {
  revisions: SlotRevision[];
  session: WorkflowSession;
  slotDef: SlotDef;
  isDraggable: boolean;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  onFocusSortOrder?: (sortOrder: number | undefined) => void;
  onAddItem?: () => void;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const reorderSlotItems = useWorkflowStore((s) => s.reorderSlotItems);
  // localOrder stores list_index values in display order.
  const [localOrder, setLocalOrder] = useState<number[]>(() =>
    revisions.map((r) => r.list_index ?? 0),
  );
  useEffect(() => {
    setLocalOrder(revisions.map((r) => r.list_index ?? 0));
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revisions.map((r) => `${r.list_index}`).join(',')]);

  const dragSrcIdx = useRef<number | null>(null);
  // insertIdx is a gap index: 0 = before first item, n = after last item.
  const [insertIdx, setInsertIdx] = useState<number | null>(null);

  const handleDragStart = useCallback((idx: number, e: React.DragEvent) => {
    e.stopPropagation();
    // Mark as internal sort drag so outer file-upload listeners can ignore it.
    e.dataTransfer.setData('application/x-workflow-sort', String(idx));
    e.dataTransfer.effectAllowed = 'move';
    dragSrcIdx.current = idx;
  }, []);

  const handleDragEnter = useCallback((e: React.DragEvent) => {
    e.stopPropagation();
  }, []);

  // Compute which gap the pointer is closest to based on the drag position
  // relative to the hovered item element.
  const computeInsertIdx = useCallback((e: React.DragEvent, itemIdx: number) => {
    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const midX = rect.left + rect.width / 2;
    return e.clientX < midX ? itemIdx : itemIdx + 1;
  }, []);

  const handleDragOver = useCallback((e: React.DragEvent, itemIdx: number) => {
    e.preventDefault();
    e.stopPropagation();
    setInsertIdx(computeInsertIdx(e, itemIdx));
  }, [computeInsertIdx]);

  const handleContainerDragLeave = useCallback((e: React.DragEvent) => {
    e.stopPropagation();
    // Only clear when leaving the container entirely (not entering a child).
    if (!(e.currentTarget as HTMLElement).contains(e.relatedTarget as Node | null)) {
      setInsertIdx(null);
    }
  }, []);

  const handleDrop = useCallback(async (e: React.DragEvent, itemIdx: number) => {
    e.preventDefault();
    e.stopPropagation();
    const srcIdx = dragSrcIdx.current;
    const gapIdx = computeInsertIdx(e, itemIdx);
    dragSrcIdx.current = null;
    setInsertIdx(null);

    if (srcIdx === null) return;
    // Dropping back into same position is a no-op.
    if (gapIdx === srcIdx || gapIdx === srcIdx + 1) return;

    // next is the new list_index sequence after the move.
    const next = [...localOrder];
    const [moved] = next.splice(srcIdx, 1);
    // After removing srcIdx, adjust gap index if needed.
    const adjustedGap = gapIdx > srcIdx ? gapIdx - 1 : gapIdx;
    next.splice(adjustedGap, 0, moved);
    setLocalOrder(next);
    try {
      // order_version is carried on each revision; use the first available one.
      const orderVersion = revisions[0]?.order_version ?? 0;
      await reorderSlotItems(session.session_id, slotDef.id, next, orderVersion);
      onRefresh?.();
    } catch {
      setLocalOrder(revisions.map((r) => r.list_index ?? 0));
    }
  }, [localOrder, revisions, session.session_id, slotDef.id, reorderSlotItems, onRefresh, computeInsertIdx]);

  const handleDragEnd = useCallback(() => {
    dragSrcIdx.current = null;
    setInsertIdx(null);
  }, []);

  // Fallback handlers on the container so that dragging into the trailing
  // "Add item" card area (which has no per-item handlers) still works.
  const handleContainerDragOver = useCallback((e: React.DragEvent) => {
    // Only handle if we're not already over a child item (those call stopPropagation).
    e.preventDefault();
    // Show the insert indicator at the last position (after all items).
    setInsertIdx(localOrder.length);
  }, [localOrder.length]);

  const handleContainerDrop = useCallback(async (e: React.DragEvent) => {
    e.preventDefault();
    const srcIdx = dragSrcIdx.current;
    dragSrcIdx.current = null;
    setInsertIdx(null);
    if (srcIdx === null) return;
    // Target gap is after all items.
    const gapIdx = localOrder.length;
    // No-op if already at the end.
    if (gapIdx === srcIdx + 1) return;
    const next = [...localOrder];
    const [moved] = next.splice(srcIdx, 1);
    next.push(moved);
    setLocalOrder(next);
    try {
      const orderVersion = revisions[0]?.order_version ?? 0;
      await reorderSlotItems(session.session_id, slotDef.id, next, orderVersion);
      onRefresh?.();
    } catch {
      setLocalOrder(revisions.map((r) => r.list_index ?? 0));
    }
  }, [localOrder, revisions, session.session_id, slotDef.id, reorderSlotItems, onRefresh]);

  const byListIndex: Record<number, SlotRevision> = {};
  for (const r of revisions) {
    if (r.list_index !== undefined) byListIndex[r.list_index] = r;
  }

  const canDrag = isDraggable && !readOnly;
  const useGridLayout = slotDef.widget?.itemLayout === 'grid' && !canDrag;
  const itemWidth = slotDef.widget?.itemWidth;
  const itemHeight = slotDef.widget?.itemHeight;
  const gridMaxCols = slotDef.widget?.gridMaxCols;
  const imageListStyle = {
    ...(typeof itemWidth === 'number'
      ? { '--workflow-image-item-width': `${itemWidth}px` }
      : {}),
    ...(typeof itemHeight === 'number'
      ? { '--workflow-image-item-height': `${itemHeight}px` }
      : {}),
    ...(typeof itemWidth === 'number' && typeof gridMaxCols === 'number'
      ? {
        '--workflow-image-list-max-width': `${
          itemWidth * gridMaxCols + Math.max(0, gridMaxCols - 1) * 12
        }px`,
      }
      : {}),
  } as React.CSSProperties;

  return (
    <div
      className={`workflow-panel__image-list${canDrag ? ' workflow-panel__image-list--sortable' : ''}${useGridLayout ? ' workflow-panel__image-list--grid' : ''}`}
      style={imageListStyle}
      onDragLeave={canDrag ? handleContainerDragLeave : undefined}
      onDragEnter={canDrag ? handleDragEnter : undefined}
      onDragOver={canDrag ? handleContainerDragOver : undefined}
      onDrop={canDrag ? handleContainerDrop : undefined}
    >
      {/* Insert indicator before first item */}
      {canDrag && (
        <div className={`workflow-panel__image-insert-gap${insertIdx === 0 ? ' workflow-panel__image-insert-gap--active' : ''}`} aria-hidden='true' />
      )}
      {localOrder.map((listIndex, idx) => {
        const rev = byListIndex[listIndex];
        if (!rev) return null;
        return (
          <React.Fragment key={`${rev.slot_id}-${rev.sort_order ?? rev.list_index ?? 0}`}>
            <div
              draggable={canDrag}
              onDragStart={canDrag ? (e) => handleDragStart(idx, e) : undefined}
              onDragEnter={canDrag ? handleDragEnter : undefined}
              onDragOver={canDrag ? (e) => handleDragOver(e, idx) : undefined}
              onDrop={canDrag ? (e) => handleDrop(e, idx) : undefined}
              onDragEnd={canDrag ? handleDragEnd : undefined}
              onClick={() => onFocusSortOrder?.(rev.sort_order)}
              role='button'
              tabIndex={0}
              aria-label={t('chat.workflowImageAria', { index: listIndex })}
              className={`workflow-panel__image-list-item${dragSrcIdx.current === idx ? ' workflow-panel__image-list-item--dragging' : ''}`}
            >
              <SlotRenderer
                slot={rev}
                workflowSession={session}
                cardMode
                widget={slotDef.widget}
                expectedType={slotDef.type}
                sessionId={session.session_id}
                slotId={slotDef.id}
                revisionCount={rev.revision_count}
                isDraggable={canDrag}
                onRefresh={onRefresh}
                onReference={onReference}
                readOnly={readOnly}
              />
            </div>
            {/* Insert indicator after each item */}
            {canDrag && (
              <div className={`workflow-panel__image-insert-gap${insertIdx === idx + 1 ? ' workflow-panel__image-insert-gap--active' : ''}`} aria-hidden='true' />
            )}
          </React.Fragment>
        );
      })}
      {/* Add new item card */}
      {onAddItem && !readOnly && (
        <button
          className='workflow-panel__image-add-card'
          onClick={onAddItem}
          title={t('chat.workflowAddAttachment')}
          aria-label={t('chat.workflowAddAttachment')}
          type='button'
        >
          <span className='workflow-panel__image-add-card-icon'>+</span>
          <span className='workflow-panel__image-add-card-label'>{t('chat.workflowAddAttachment')}</span>
        </button>
      )}
    </div>
  );
}

function NamedTabSlot({
  slotDef,
  revisions,
  artifactStream,
  session,
  onRefresh,
  onReference,
  onFocusSortOrder,
  onAddItem,
  readOnly,
  hideLabel = false,
  slotStepId,
}: {
  slotDef: SlotDef;
  hideLabel?: boolean;
  slotStepId?: string;
  revisions: SlotRevision[];
  session: WorkflowSession;
  artifactStream?: TaskArtifactStream;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  onFocusSortOrder?: (sortOrder: number | undefined) => void;
  onAddItem: () => void;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const compactEmptyStates = React.useContext(CompactWorkflowEmptyStatesContext);
  const slotLabel = slotDef.label ?? slotDef.id;
  const isImageList = slotDef.type === 'image' && slotDef.cardinality === 'list';
  const isPaperAnalysisCharts = session.workflow_id === 'paper-writing' && slotDef.id === 'analysis_chart';
  const isDraggable = Boolean(slotDef.ordered) && !readOnly;
  const [nativeCollapsed, setContentCollapsed] = useState(slotDef.widget?.collapsed === true);
  const collapseWhenEmpty = compactEmptyStates && slotDef.widget?.collapseWhenEmpty !== false;
  const [externalCollapsed, toggleExternalCollapsed] = useSlotCollapse(
    revisions.length > 0 || Boolean(artifactStream), collapseWhenEmpty, slotDef.widget?.collapsed === true,
  );
  const contentCollapsed = compactEmptyStates ? externalCollapsed : nativeCollapsed;
  const prefersFullGridRow = isPaperAnalysisCharts || slotDef.type === 'text' || slotDef.type === 'json'
    || slotDef.widget?.itemLayout === 'grid'
    || (slotDef.widget?.itemWidth ?? 0) >= 600
    || slotDef.widget?.collapsed === true;
  const isWriterDocument = slotDef.widget?.widgetType === 'writer-document';
  const documentActions = slotDef.type !== 'image' && slotDef.widget?.widgetType !== 'html-slide';
  const cardTitle = documentActions && !collapseWhenEmpty && slotDef.widget?.collapsed === undefined;
  const showStream = shouldShowArtifactStream(artifactStream, revisions);

  const paperPendingKey = session.workflow_id === 'paper_expansion'
    ? ({ candidate_set: 'chat.paperSearching', screened_candidates: 'chat.paperScreening', relation_analysis: 'chat.paperVerifying',
      expansion_report: 'chat.paperComposing' } as Record<string, string>)[slotDef.id]
    : undefined;
  const stepEmptyStateKey = workflowEmptyStateKey(session, slotStepId);
  const emptyStateKey = compactEmptyStates || paperPendingKey || stepEmptyStateKey === 'chat.workflowEmptyFailed'
    ? stepEmptyStateKey : undefined;

  const pendingMessageKey = emptyStateKey === 'chat.workflowEmptyRunning' && paperPendingKey
    ? paperPendingKey : emptyStateKey;

  const content = showStream && artifactStream ? (
    <SlotMarkdownStream stream={artifactStream} />
  ) : revisions.length === 0 ? (
    <div
      className={`workflow-panel__slot-placeholder${paperPendingKey ? ' workflow-panel__slot-placeholder--paper-status' : ''}`}
      aria-label={`${slotLabel} pending`}
    >
      <span>{pendingMessageKey ? t(pendingMessageKey) : '—'}</span>
    </div>
  ) : isPaperAnalysisCharts ? (
    <PaperAnalysisCharts revisions={revisions} metadataSlots={session.slots ?? []} />
  ) : isImageList ? (
    <SortableImageList
      revisions={revisions}
      session={session}
      slotDef={slotDef}
      isDraggable={isDraggable}
      onRefresh={onRefresh}
      onReference={onReference}
      onFocusSortOrder={onFocusSortOrder}
      onAddItem={readOnly ? undefined : onAddItem}
      readOnly={readOnly}
    />
  ) : (
    revisions.map((rev) => (
      <div
        key={`${rev.slot_id}-${rev.list_index ?? -1}`}
        onClick={() => onFocusSortOrder?.(rev.sort_order)}
        role='button'
        tabIndex={0}
        aria-label={t('chat.workflowContentItemAria', { index: rev.sort_order ?? '' })}
      >
        <DocumentActionScope
          inline={documentActions}
          showTitle={cardTitle && !hideLabel}
          label={slotDef.cardinality === 'list' ? `${slotLabel} · ${(rev.list_index ?? 0) + 1}` : slotLabel}
        >
          <SlotRenderer
            slot={rev}
            workflowSession={session}
            widget={slotDef.widget}
            originalFileSlot={
              slotDef.id === 'delivered_markdown'
                ? session.slots?.find((item) => item.slot === 'final_document' && item.selected)
                : undefined
            }
            expectedType={slotDef.type}
            sessionId={session.session_id}
            slotId={slotDef.id}
            revisionCount={rev.revision_count}
            onRefresh={onRefresh}
            onReference={onReference}
            readOnly={readOnly}
          />
        </DocumentActionScope>
      </div>
    ))
  );

  return (
    <div className={`workflow-panel__named-slot${prefersFullGridRow ? ' workflow-panel__named-slot--full-grid-row' : ''}${isWriterDocument ? ' workflow-panel__named-slot--writer-document' : ''}`}>
      {(!hideLabel || collapseWhenEmpty) && !cardTitle && <div className='workflow-panel__slot-heading'>
        {(slotDef.label || slotDef.id) && (
          <span className='workflow-panel__slot-label'>{slotLabel}</span>
        )}
        {compactEmptyStates && contentCollapsed && revisions.length === 0 && !artifactStream &&
          <span className='workflow-panel__empty-summary' role='status'>{t(workflowEmptyStateKey(session, slotStepId))}</span>}
        {(slotDef.widget?.collapsed !== undefined || collapseWhenEmpty) && (
          <button
            type='button'
            className={`workflow-panel__slot-collapse${contentCollapsed ? ' workflow-panel__slot-collapse--collapsed' : ''}`}
            aria-expanded={!contentCollapsed}
            aria-label={contentCollapsed ? t('chat.workflowPanelExpand') : t('chat.workflowPanelCollapse')}
            onClick={compactEmptyStates ? toggleExternalCollapsed : () => setContentCollapsed((value) => !value)}
          >
            <span aria-hidden='true'>⌃</span>
          </button>
        )}
      </div>}
      {!contentCollapsed && content}
    </div>
  );
}

function TabSlotGrid({
  tab,
  session,
  tasks,
  allowExternalPreviews = true,
  onRefresh,
  onReference,
  onFocusSortOrder,
  readOnly,
}: {
  tab: TabDef;
  session: WorkflowSession;
  tasks: SubAgentTask[];
  allowExternalPreviews?: boolean;
  onRefresh?: () => void;
  onReference?: (slot: SlotRevision) => void;
  onFocusSortOrder?: (sortOrder: number | undefined) => void;
  readOnly?: boolean;
}) {
  const compactEmptyStates = React.useContext(CompactWorkflowEmptyStatesContext);
  const { t } = useTranslation();
  const addFileInputRef = useRef<HTMLInputElement>(null);
  const addingSlotIdRef = useRef<string>('');
  const addingSlotTypeRef = useRef<string>('');
  const { createSlotItem } = useWorkflowStore();

  const handleAddItem = useCallback((slotId: string, slotType: string) => {
    if (readOnly) return;
    addingSlotIdRef.current = slotId;
    addingSlotTypeRef.current = slotType;
    addFileInputRef.current?.click();
  }, [readOnly]);

  const handleAddFileChange = useCallback(async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || readOnly) return;
    const slotId = addingSlotIdRef.current;
    if (!slotId) return;
    const slotType = addingSlotTypeRef.current;
    const ct = slotType === 'image' ? 'image' : slotType === 'file' ? 'file' : undefined;
    try {
      const storedPath = await uploadFileInChunks(file);
      await createSlotItem(session.session_id, slotId, { path: storedPath }, file.name, undefined, ct);
      onRefresh?.();
    } catch {
      // upload failure — no-op
    }
  }, [session.session_id, createSlotItem, onRefresh, readOnly]);
  if (tab.layout === 'composite') {
    return (
      <CompositeSlotGrid
        tab={tab}
        session={session}
        onRefresh={onRefresh}
        onReference={onReference}
        onFocusSortOrder={onFocusSortOrder}
        readOnly={readOnly}
      />
    );
  }
  const resolveVisibleSlots = (slotDefs: SlotDef[]): SlotDef[] => {
    const visible = resolveVisibleSlotIds(tab, session);
    if (!visible) return slotDefs;
    return slotDefs.filter((slotDef) => visible.has(slotDef.id) || Boolean(findWriterArtifactStream(
      session,
      getTabStepId(tab),
      slotDef.id,
      tasks,
      allowExternalPreviews,
    )));
  };
  const isPaperReportTab = session.workflow_id === 'paper_expansion'
    && tab.slots.some(slot => slot.id === 'expansion_report');
  const paperReportReady = isPaperReportTab
    && getTabSlotRevisions(session, tab, 'expansion_report').some(revision => revision.selected);
  const paperResultReady = isPaperReportTab
    && getTabSlotRevisions(session, tab, 'expansion_result').some(revision => revision.selected);
  const visibleSlots = resolveVisibleSlots(resolvePreferredStructuredSlotDefs(tab, session))
    .filter(slot => !isPaperReportTab || slot.id !== 'relation_analysis')
    .filter(slot => slot.id !== 'expansion_result' || !isPaperReportTab || (!paperReportReady && paperResultReady));
  const process = tab.layout === 'list' ? tab.generation_process : undefined;
  const producerRunning = session.steps?.some(step => step.step_id === getTabStepId(tab)
    && step.validity !== 'stale' && (step.status === 'running' || step.status === 'pending'));
  const resultReady = process && !producerRunning
    && getTabSlotRevisions(session, tab, process.result_slot).some(revision => revision.selected)
    && findWriterArtifactStream(session, getTabStepId(tab), process.result_slot, tasks, allowExternalPreviews)?.state !== 'streaming';
  const processSlots = resultReady ? visibleSlots.filter(slot => slot.id !== process.result_slot && process.slots.includes(slot.id)) : [];
  const allHidden = visibleSlots.length === 0 || tab.composite_behavior?.hide_empty_columns !== false
    && visibleSlots.every(def => getTabSlotRevisions(session, tab, def.id).length === 0
      && !findWriterArtifactStream(session, getTabStepId(tab), def.id, tasks, allowExternalPreviews));
  if (allHidden && session.projection?.display?.status === 'running') {
    const activeSteps = session.projection.current ?? [session.current_step_id];
    if (activeSteps.some(id => workflowTabMatchesStep(tab, id))) {
      return <div className='workflow-panel__empty workflow-panel__empty--running' role='status'>
        <span className='workflow-panel__pending-ring' aria-hidden />
        <strong>{t('chat.workflowStepInProgress', { step: tab.label })}</strong>
        <span>{t('chat.workflowResultWillAppear')}</span>
      </div>;
    }
  }
  if (allHidden) {
    const emptyKey = workflowEmptyStateKey(session, resolveWorkflowTabStepId(tab, session.steps));
    if (compactEmptyStates || tab.slots.length === 0
      || emptyKey === 'chat.workflowEmptyNotStarted' || emptyKey === 'chat.workflowEmptyBlocked') {
      return <div className='workflow-panel__empty' role='status'>{t(emptyKey)}</div>;
    }
  }
  const renderSlot = (slotDef: SlotDef) => {
    const artifactKey = slotDef.id;
    const scopedRevisions = getTabSlotRevisions(session, tab, artifactKey);
    const sourceDocument = session.workflow_id === 'writer-workflow'
      ? getTabSlotRevisions(session, tab, 'source_document').find(slot => slot.selected) : undefined;
    const duplicate = slotDef.id === 'source_materials' && sourceDocument
      ? matchingWriterSourceMaterial(sourceDocument, scopedRevisions) : undefined;
    const revisions = duplicate ? scopedRevisions.filter(slot => slot.list_index !== duplicate.list_index) : scopedRevisions;
    const displayDefinition = session.workflow_id === 'writer-workflow' && slotDef.id === 'source_materials'
      ? { ...slotDef, label: tab.slots.find(slot => slot.id === 'source_document')?.label ?? slotDef.label } : slotDef;
    const artifactStream = findWriterArtifactStream(
      session,
      getTabStepId(tab),
      slotDef.id,
      tasks,
      allowExternalPreviews,
    );
    const hideEmpty = tab.composite_behavior?.hide_empty_columns !== false;
    if (hideEmpty && revisions.length === 0 && !artifactStream) {
      return null;
    }
    return (
      <NamedTabSlot
        key={slotDef.id}
        slotDef={displayDefinition}
        slotStepId={resolveWorkflowTabStepId(tab, session.steps)}
        hideLabel={session.workflow_id === 'paper_expansion' || visibleSlots.length === 1 && slotDef.widget?.widgetType === 'writer-document'
          && slotDef.widget?.collapsed === undefined && slotDef.label === tab.label}
        revisions={revisions}
        artifactStream={artifactStream}
        session={session}
        onRefresh={onRefresh}
        onReference={onReference}
        onFocusSortOrder={onFocusSortOrder}
        onAddItem={() => handleAddItem(slotDef.id, slotDef.type)}
        readOnly={readOnly}
      />
    );
  };
  return (
    <div className={`workflow-panel__tab-content workflow-panel__tab-content--${tab.layout ?? 'vertical'}`}>
      {/* Hidden file input for adding new items */}
      <input
        ref={addFileInputRef}
        type='file'
        accept='image/*'
        style={{ display: 'none' }}
        onChange={handleAddFileChange}
        aria-hidden='true'
      />
      {visibleSlots.filter(slot => !processSlots.includes(slot)).map(renderSlot)}
      {processSlots.length > 0 && <Collapse
        className='workflow-panel__generation-process'
        size='small'
        expandIcon={({ isActive }: { isActive?: boolean }) => <RightOutlined rotate={isActive ? 90 : 0} aria-hidden />}
        items={[{ key: 'process', label: t('chat.workflowGenerationProcess'),
          children: <div className='workflow-panel__tab-content'>{processSlots.map(renderSlot)}</div> }]}
      />}
    </div>
  );
}

export function WorkflowPanel({
  conversationId,
  onSendMessage,
  onReference,
  chatBusy = false,
  pendingChatQuestion = false,
  onDismissed,
  embedded = false, onRefresh, controlAdapter, externalPresentation, resultsOnly = false,
}: WorkflowPanelProps) {
  const { t, i18n } = useTranslation();
  const appVersion = useAppVersion();
  const navigate = useNavigate();
  const { session, loading, refresh: refreshConversation } = useWorkflowSession(conversationId, Boolean(onRefresh));
  const academicSummary = React.useContext(AcademicSummaryContext);
  const versions = useWorkflowVersions(session?.session_id, session?.state_version);
  const adaptiveQuestion = versions.state?.workflowMode !== 'auto'
    ? versions.state?.versions.find(version => version.id === versions.state?.currentVersionId && version.question && !version.answer) : undefined;
  const currentWorkflowVersion = versions.state?.versions.find(version => version.id === versions.state?.currentVersionId)?.displayVersion;
  const artifactPreview = useArtifactPreview();
  const previewTarget = artifactPreview?.target?.workflow && artifactPreview.target.workflow.sessionId === session?.session_id
    ? artifactPreview?.target : null;
  const previewFocusRef = useRef<HTMLDivElement>(null);
  const locatedPreview = useRef<string | null>(null);
  const refresh = onRefresh ?? refreshConversation;
  const activities = externalPresentation?.activities ?? {};
  const runningTasks = externalPresentation && !resultsOnly ? activeExecutionTasks(session) : [];
  const latestActivity = runningTasks.map(step => activities[step.task_id]).find(activity => activity?.kind && !activity.finished);
  const taskCenterTasks = useTaskCenterStore((state) =>
    conversationId
      ? state.tasksByConversation[conversationId] ?? EMPTY_TASK_CENTER_TASKS
      : EMPTY_TASK_CENTER_TASKS,
  );
  const bumpDismissedRefresh = useWorkflowStore((s) => s.bumpDismissedRefresh);
  const fetchWorkflowUI = useWorkflowStore((s) => s.fetchWorkflowUI);
  const setFocusedTab = useWorkflowStore((s) => s.setFocusedTab);
  const setFocusedSortOrder = useWorkflowStore((s) => s.setFocusedSortOrder);
  const uiCacheKey = session ? workflowUICacheKey(session.workflow_id, session.pinned_revision_id, i18n.language || '') : '';
  const uiRequestKey = JSON.stringify([session?.session_id, uiCacheKey]);
  const [uiResponse, setUIResponse] = useState<{ requestKey: string; ui: WorkflowUI } | null>(null);
  const uiReady = uiResponse?.requestKey === uiRequestKey && Boolean(session);
  const rawUI = uiReady ? uiResponse!.ui : undefined;
  const [developerModeEnabled, setDeveloperMode] = useState(isDeveloperModeActive);
  const developerMode = developerModeEnabled && !resultsOnly;
  useEffect(() => {
    const update = () => setDeveloperMode(isDeveloperModeActive());
    window.addEventListener(DEVELOPER_ACTIVE_EVENT, update);
    return () => window.removeEventListener(DEVELOPER_ACTIVE_EVENT, update);
  }, []);
  const ui = useMemo(() => workflowUIForAudience(rawUI ?? EMPTY_WORKFLOW_UI, developerMode, session?.projection), [rawUI, developerMode, session?.projection]);
  const hiddenSlots = useMemo(() => developerMode ? new Set<string>() : hiddenUserSlots(rawUI ?? {}), [rawUI, developerMode]);
  const { view, update: updateView, key: viewKey } = useWorkflowViewState(session, ui, uiReady);
  const collapsed = externalPresentation?.collapsed ?? view.collapsed;
  const setCollapsed = useCallback((value: boolean) => updateView({ collapsed: value }), [updateView]);
  const toggleCollapsed = externalPresentation?.onToggleCollapse ?? (() => setCollapsed(!collapsed));
  const activeTabId = view.tabId;
  const tabs = useMemo(() => workflowTabsForAudience(rawUI ?? EMPTY_WORKFLOW_UI,
    { slots: session?.slots, steps: session?.steps, projection: session?.projection, workflow_mode: session?.workflow_mode }, developerMode),
  [rawUI, developerMode, session?.slots, session?.steps, session?.projection, session?.workflow_mode]);
  const singlePaperStep = session?.workflow_id === 'paper_expansion' && session.workflow_mode === 'auto' && tabs.length === 1;
  const chatIsPrimary = !embedded && singlePaperStep && session?.projection?.display?.status === 'running' && !previewTarget;
  useEffect(() => {
    if (chatIsPrimary && view.expanded) updateView({ expanded: false });
  }, [chatIsPrimary, view.expanded, updateView]);
  const expanded = view.expanded && !chatIsPrimary;
  const panelExpanded = embedded ? Boolean(externalPresentation?.expanded) : expanded;
  const runtimeTabIdx = session ? resolveWorkflowRealTabIndex(session, tabs, activeTabId) : -1;
  const runtimeTabId = tabs[runtimeTabIdx]?.id;
  const visibleActiveTabIdx = view.mode === 'following' && !previewTarget && runtimeTabIdx !== -1
    ? runtimeTabIdx
    : resolveWorkflowActiveTabIndex(tabs, activeTabId);
  const navigation = useRef(0);
  const currentView = useRef({ key: viewKey, runtimeTabId });
  currentView.current = { key: viewKey, runtimeTabId };
  const enterBrowse = useCallback((tabId?: string) => {
    navigation.current++;
    updateView({ mode: 'free', tabId: tabId ?? tabs[visibleActiveTabIdx]?.id ?? '' });
  }, [updateView, tabs, visibleActiveTabIdx]);
  const [resumingFollow, setResumingFollow] = useState(false);
  const resumePending = useRef<number | null>(null);
  useEffect(() => {
    setResumingFollow(false);
    return () => { resumePending.current = null; navigation.current++; };
  }, [viewKey]);
  const [dismissing, setDismissing] = useState(false);
  const [stateGraphOpen, setStateGraphOpen] = useState(false);
  const [graphVisible, setGraphVisible] = useState(false);
  useEffect(() => { setGraphVisible(false); setStateGraphOpen(false); }, [session?.session_id]);
  const graphStepLabels = useMemo(() => workflowStageLabels(ui), [ui]);
  // Track which slots are currently being edited; dismiss stays blocked until
  // each editor saves or cancels. Footer retry/continue flushes pending saves.
  const editingSlots = useRef<Set<string>>(new Set());
  const snapshotFns = useRef(new Map<string, () => unknown>());
  const flushFns = useRef<Map<string, () => Promise<boolean>>>(new Map());
  const [anySlotEditing, setAnySlotEditing] = useState(false);
  const [actionPending, setActionPending] = useState(false);
  const [stopSubmitting, setStopSubmitting] = useState(false);
  const { footerActions, registerFooterAction, clearFooterActions } = useSlotFooterActions();
  const moreButtonRef = useRef<HTMLButtonElement>(null);
  const tabsRef = useRef<HTMLDivElement | null>(null);
  const tabsWheelCleanupRef = useRef<(() => void) | null>(null);
  const setTabsScrollRef = useCallback((element: HTMLDivElement | null) => {
    tabsRef.current = element;
    tabsWheelCleanupRef.current?.();
    tabsWheelCleanupRef.current = null;
    if (!element) return;

    const handleWheel = (event: WheelEvent) => {
      // Keep native horizontal gestures, Shift+wheel and pinch zoom intact.
      if (event.defaultPrevented || event.ctrlKey || event.shiftKey || event.deltaX !== 0 || event.deltaY === 0) return;
      const maxScrollLeft = element.scrollWidth - element.clientWidth;
      if (maxScrollLeft <= 0) return;

      const unit = event.deltaMode === WheelEvent.DOM_DELTA_LINE
        ? 16
        : event.deltaMode === WheelEvent.DOM_DELTA_PAGE ? element.clientWidth : 1;
      const nextScrollLeft = Math.max(0, Math.min(maxScrollLeft, element.scrollLeft + event.deltaY * unit));
      // Let the surrounding conversation scroll once this direction reaches an edge.
      if (nextScrollLeft === element.scrollLeft) return;
      element.scrollLeft = nextScrollLeft;
      event.preventDefault();
      event.stopPropagation();
    };

    // React's passive wheel listener cannot prevent simultaneous page scrolling.
    element.addEventListener('wheel', handleWheel, { passive: false });
    tabsWheelCleanupRef.current = () => element.removeEventListener('wheel', handleWheel);
  }, []);

  useEffect(() => {
    const container = tabsRef.current;
    const selected = container?.querySelector('[aria-selected="true"]');
    if (!container || !selected) return;
    const viewport = container.getBoundingClientRect();
    const tab = selected.getBoundingClientRect();
    // Follow runtime stage changes without scrolling the conversation or editor.
    if (tab.left < viewport.left) container.scrollLeft += tab.left - viewport.left;
    else if (tab.right > viewport.right) container.scrollLeft += tab.right - viewport.right;
  }, [activeTabId, ui.tabs, collapsed]);

  const setExpandedMode = useCallback((nextExpanded: boolean) => {
    updateView({ expanded: nextExpanded, ...(nextExpanded ? { collapsed: false } : {}) });
  }, [updateView]);

  useEffect(() => {
    if (embedded) return;
    window.dispatchEvent(new CustomEvent(WORKFLOW_PANEL_EXPANDED_EVENT, {
      detail: { conversationId, expanded },
    }));
  }, [conversationId, embedded, expanded]);

  useEffect(() => {
    // A conversation can contain both ordinary replies and a workflow.
    if (!embedded && expanded && artifactPreview?.target && !artifactPreview.target.workflow) setExpandedMode(false);
  }, [artifactPreview?.target, embedded, expanded, setExpandedMode]);

  useEffect(() => () => {
    if (!embedded) window.dispatchEvent(new CustomEvent(WORKFLOW_PANEL_EXPANDED_EVENT, {
      detail: { conversationId, expanded: false },
    }));
  }, [conversationId, embedded]);

  const handleDismiss = useCallback(async () => {
    if (!session || dismissing || anySlotEditing) return;
    setDismissing(true);
    try {
      await WorkflowSessionApi().dismissSession(session.session_id);
      bumpDismissedRefresh(conversationId);
      onDismissed?.();
      refresh();
    } catch {
      setDismissing(false);
    }
  }, [session, dismissing, anySlotEditing, refresh, t, onDismissed, bumpDismissedRefresh, conversationId]);
  const [intentOpen, setIntentOpen] = useState(false);
  const logExport = useWorkflowLogExport(session?.session_id ?? '');
  const [logOptions, setLogOptions] = useState<{ runId: string; includeConversation: boolean }>();

  const handleSlotEditingChange = useCallback((key: string, editing: boolean) => {
    if (editing) {
      editingSlots.current.add(key);
      enterBrowse();
    } else {
      editingSlots.current.delete(key);
    }
    setAnySlotEditing(editingSlots.current.size > 0);
  }, [enterBrowse]);

  const registerSnapshot = useCallback((key: string, read: () => unknown) => {
    snapshotFns.current.set(key, read);
    return () => { if (snapshotFns.current.get(key) === read) snapshotFns.current.delete(key); };
  }, []);
  const getSnapshot = useCallback((key: string) => snapshotFns.current.get(key)?.(), []);

  const registerFlush = useCallback((key: string, flush: () => Promise<boolean>) => {
    flushFns.current.set(key, flush);
    return () => {
      flushFns.current.delete(key);
    };
  }, []);

  const flushPendingEdits = useCallback(async (flushKey?: string): Promise<boolean> => {
    const selectedFlusher = flushKey ? flushFns.current.get(flushKey) : undefined;
    const flushers = flushKey
      ? (selectedFlusher ? [selectedFlusher] : [])
      : [...flushFns.current.values()];
    if (flushers.length === 0) return true;
    const results = await Promise.all(flushers.map((flush) => flush()));
    return results.every(Boolean);
  }, []);

  useEffect(() => {
    if (session?.session_id) return registerWorkflowEditFlush(session.session_id, flushPendingEdits);
  }, [session?.session_id, flushPendingEdits]);

  useEffect(() => {
    editingSlots.current.clear();
    flushFns.current.clear();
    clearFooterActions();
    setAnySlotEditing(false);
    setActionPending(false);
    setStopSubmitting(false);
  }, [session?.session_id, clearFooterActions]);

  useEffect(() => {
    if (!session?.workflow_id) return;
    let disposed = false;
    const workflowId = session.workflow_id;
    const pinnedRevisionId = session.pinned_revision_id;
    const cached = pinnedRevisionId ? useWorkflowStore.getState().workflowUIByWorkflow[uiCacheKey] : undefined;
    if (cached) setUIResponse({ requestKey: uiRequestKey, ui: cached });
    void fetchWorkflowUI(workflowId, pinnedRevisionId).then(config => {
      if (!disposed) setUIResponse({ requestKey: uiRequestKey, ui: config });
    });
    return () => { disposed = true; };
  }, [session?.workflow_id, session?.pinned_revision_id, fetchWorkflowUI, uiCacheKey, uiRequestKey]);

  useEffect(() => {
    if (!uiReady || !session || !tabs.length || previewTarget) return;
    updateView(current => {
      // Navigation may have switched modes before this passive effect runs.
      if (current.mode === 'following') return runtimeTabId ? { tabId: runtimeTabId } : {};
      // Fall back to the first visible tab; never follow runtime in free mode.
      return tabs.some(tab => tab.id === current.tabId) ? {} : { tabId: tabs[0].id };
    });
  }, [uiReady, session, tabs, previewTarget, view.mode, runtimeTabId, activeTabId, updateView]);

  const resumeFollowing = async () => {
    if (resumePending.current !== null) return;
    const request = ++navigation.current;
    resumePending.current = request;
    setResumingFollow(true);
    const key = viewKey;
    const isCurrent = () => resumePending.current === request && currentView.current.key === key && request === navigation.current;
    try {
      const saved = await flushPendingEdits();
      if (!isCurrent()) return;
      if (!saved) {
        antdMessage.error(t('chat.workflowFollowSaveFailed'));
        return;
      }
      artifactPreview?.close();
      updateView({ mode: 'following', ...(currentView.current.runtimeTabId ? { tabId: currentView.current.runtimeTabId } : {}) });
      setFocusedSortOrder(conversationId, undefined);
      if (view.mode !== 'following') {
        antdMessage.info({ key: 'workflow-follow-mode', content: t('chat.workflowFollowProgressChanged'), duration: 3 });
      }
    } catch {
      if (isCurrent()) antdMessage.error(t('chat.workflowFollowSaveFailed'));
    } finally {
      if (resumePending.current === request) {
        resumePending.current = null;
        setResumingFollow(false);
      }
    }
  };

  const [groupFocus, setGroupFocus] = useState<{ sessionId?: string; pages: Record<string, number> }>({ pages: {} });
  const groupPages = groupFocus.sessionId === session?.session_id ? groupFocus.pages : {};
  const selectGroupPage = useCallback((group: string, page: number) => {
    setGroupFocus(previous => ({ sessionId: session?.session_id, pages: {
      ...(previous.sessionId === session?.session_id ? previous.pages : {}), [group]: page,
    } }));
  }, [session?.session_id]);

  // Track focused tab changes.
  useEffect(() => {
    if (!previewTarget?.workflow) { locatedPreview.current = null; return; }
    if (!uiReady || locatedPreview.current === `${session?.session_id}:${previewTarget.key}`) return;
    const stepId = previewTarget.workflow.stepId;
    const idx = tabs.findIndex(tab => [tab.step_id ?? tab.id, ...(tab.status_step_ids ?? [])].includes(stepId));
    if (tabs.length && idx === -1) {
      antdMessage.info(t('chat.preview.workflowStepUnavailable'));
      artifactPreview?.close();
      return;
    }
    if (idx !== -1) {
      locatedPreview.current = `${session?.session_id}:${previewTarget.key}`;
      enterBrowse(tabs[idx].id);
      updateView({ tabId: tabs[idx].id });
      setFocusedTab(conversationId, tabs[idx].id);
    }
    setFocusedSortOrder(conversationId, undefined);
    if (externalPresentation?.collapsed) externalPresentation.onToggleCollapse?.();
    setCollapsed(false);
    const frame = requestAnimationFrame(() => {
      previewFocusRef.current?.scrollIntoView?.({ block: 'nearest' });
      previewFocusRef.current?.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(frame);
  }, [previewTarget, uiReady, conversationId, session?.session_id, setFocusedTab, setFocusedSortOrder, enterBrowse, updateView, tabs]);

  const handleTabChange = useCallback((idx: number, tabId: string) => {
    setGraphVisible(false);
    if (previewTarget) artifactPreview?.close();
    if (view.mode === 'free' || idx !== runtimeTabIdx) enterBrowse(tabId);
    updateView({ tabId });
    setFocusedTab(conversationId, tabId);
    const group = ui.tabs?.find(tab => tab.id === tabId)?.page_group;
    setFocusedSortOrder(conversationId, group ? groupPages[group] : undefined);
  }, [conversationId, setFocusedTab, setFocusedSortOrder, ui.tabs, groupPages, previewTarget, artifactPreview?.close, view.mode, runtimeTabIdx, enterBrowse, updateView]);

  const handleFocusSortOrder = useCallback((sortOrder: number | undefined) => {
    setFocusedSortOrder(conversationId, sortOrder);
  }, [conversationId, setFocusedSortOrder]);

  const documentFooter = useMemo(
    () => buildDocumentFooterItems(ui?.group_downloads
      ? groupDownloadActions(footerActions, key => {
        const slot = tabs.flatMap(tab => tab.slots).find(item => key.split(':').includes(item.id));
        return slot?.label || (i18n.language.startsWith('en') ? 'Artifact' : '产物');
      }, (action, callback) => { if (action.flushBeforeAction) void runFooterAction(callback, action.flushKey); else callback(); })
      : footerActions),
    [footerActions, ui?.group_downloads, tabs, i18n.language, runFooterAction],
  );

  if (loading && !session) {
    return (
      <div
        className='workflow-panel workflow-panel--loading'
        role='status'
        aria-label={t('chat.workflowPanelLoading')}
      />
    );
  }

  if (!session) return null;

  const hasTabs = tabs.length > 0;
  const completedExpansion = session.workflow_id === 'paper_expansion' && session.status === 'completed'
    && academicSummary?.kind === 'expansion' && academicSummary.status === 'completed';
  const showCompactResult = singlePaperStep && completedExpansion
    && !embedded && !expanded && !previewTarget
    && !tabs[0].slots.some(def => getTabSlotRevisions(session, tabs[0], def.id)
      .some(revision => revision.artifact_value != null));
  const showActions =
    session.status === 'waiting' ||
    session.status === 'active' ||
    session.status === 'pausing' ||
    session.status === 'completed' ||
    session.status === 'failed' ||
    session.status === 'stopped';
  const snapshotDisplay = session.projection?.display;
  const display = pendingChatQuestion && snapshotDisplay?.status === 'waiting'
    && (snapshotDisplay.reason === 'next_step_required' || snapshotDisplay.reason === 'inputs_changed')
    ? { ...snapshotDisplay, status: 'waiting_input' as const, reason: 'user_input_required' }
    : snapshotDisplay;
  const stopping = stopSubmitting || display?.reason === 'pausing';
  const displayStatus = display?.status === 'running' ? 'active'
    : display?.status === 'paused' ? 'stopped' : display?.status ?? 'loading';
  // The shared projection owns approval and execution. A host may also expose
  // Core's continuation after delivery of a completed execution notification.
  const sessionBusy = displayStatus === 'active' || displayStatus === 'loading';
  const approvalStepId = display?.status === 'waiting' ? display.approval_step_id : undefined;
  // A native Chat submission can outlive this panel (it moves to the new reply).
  // Keep controls locked until that turn ends, even before workflow events arrive.
  // Dirty editors do not disable retry — click flushes saves first, then proceeds.
  const buttonsDisabled = sessionBusy || chatBusy || actionPending;
  const dismissDisabled = dismissing || anySlotEditing || actionPending;
  const collapseDisabled = (anySlotEditing || actionPending) && !collapsed;
  const completedContinueStepId = resolveCompletedContinueStep(
    session,
    tabs[visibleActiveTabIdx],
  );
  const continueAction = resolveWorkflowContinueAction(session, displayStatus, tabs[visibleActiveTabIdx], controlAdapter?.continuationStep?.());
  const displayStatusKey = continueAction?.kind === 'continue'
    ? 'chat.workflowStatusNextStep' : workflowDisplayLabel(display?.status, display?.reason);
  const answerContinuation = versions.state?.answerContinuation;
  const showContinue = Boolean(continueAction || answerContinuation);
  const selectedStage = tabs[visibleActiveTabIdx];
  // Workflows without result tabs still expose the current step in the auto-grid.
  const hiddenSteps = ui.task_presentation?.hidden_steps;
  const fallbackStepId = uiReady && !rawUI?.tabs?.length && session.current_step_id;
  const rerunStage = selectedStage ?? (fallbackStepId && !hiddenSteps?.includes(fallbackStepId)
    ? { id: fallbackStepId } : undefined);
  const canSubmit = Boolean(onSendMessage || controlAdapter);
  const canRerunStages = uiReady && canSubmit && !stopping
    && (displayStatus === 'stopped' || displayStatus === 'completed' || displayStatus === 'failed');
  const stageRerun = rerunStage && workflowStageRerun(session, rerunStage, hiddenSteps);

  const showStageRerun = canRerunStages && rerunStage;
  const otherRerunSteps = new Set<string>();
  if (canRerunStages) {
    for (const step of session.steps ?? []) {
      if (step.validity !== 'stale' && workflowStageRerun(session, { id: step.step_id }, hiddenSteps)) {
        otherRerunSteps.add(step.step_id);
      }
    }
    // The selected tab (or current auto-grid step) already has its own action.
    for (const tab of tabs) {
      const target = workflowStageRerun(session, tab, hiddenSteps);
      if (target) otherRerunSteps.delete(target.stepId);
    }
    if (stageRerun) otherRerunSteps.delete(stageRerun.stepId);
  }

  // A failed step cannot be checkpoint-resumed — the SubAgent exited uncleanly and there is
  // no valid checkpoint to restore. Only "重试" (full restart) is meaningful in this case.
  // Note: "interrupted" steps CAN be resumed via checkpoint, so only "failed" is blocked.
  const authoritativeCurrent = session.projection?.current ?? [];
  const currentStepStatus = authoritativeCurrent
    .map((id) => session.projection?.nodes?.[id]?.execution)
    .find((status) => status === 'failed')
    ?? (session.current_step_id
      ? session.steps
        ?.filter((s) => s.step_id === session.current_step_id && s.validity !== 'stale')
        ?.sort((a, b) => b.attempt - a.attempt)[0]?.status
      : undefined);
  const stepLabel = (stepId: string) => {
    const label = ui.stepLabels?.[stepId]?.trim();
    if (label && (label !== stepId || (ui.source_type && ui.source_type !== 'builtin'))) return label;
    return tabs.find(tab => getTabStepId(tab) === stepId)?.label
      ?? tabs.find(tab => tab.status_step_ids?.includes(stepId))?.label ?? stepId;
  };
  const checkpoint = workflowCheckpoint(session.projection);
  const currentIds = session.projection?.current;
  const currentStep = currentIds?.length ? currentIds.map(stepLabel).join(i18n.language.startsWith("en") ? ", " : "、")
    : stepLabel(display?.input_step_id || approvalStepId || session.current_step_id || "");
  const continueDisabled = (answerContinuation || continueAction?.kind === 'advance' ? chatBusy || actionPending : buttonsDisabled) || currentStepStatus === 'failed';

  const showSessionRetry = (displayStatus === 'failed' && !(canSubmit
    && (stageRerun?.kind === 'retry' || tabs.some(tab => workflowStageRerun(session, tab, hiddenSteps)?.kind === 'retry'))))
    || (displayStatus === 'stopped' && Object.values(session.projection?.nodes ?? {})
      .some(node => node.validity !== 'stale' && node.execution === 'failed'));

  async function refreshBeforeAction() {
    if (controlAdapter) {
      try { await refresh(); }
      catch (error) {
        antdMessage.error(getLocalizedErrorMessage(error));
        return false;
      }
    } else await useWorkflowStore.getState().loadActiveSession(conversationId);
    return true;
  }

  async function runFooterAction(action: () => void | Promise<void>, flushKey?: string, flush = true, allowBusy = false) {
    if ((!allowBusy && (sessionBusy || chatBusy)) || actionPending) return;
    setActionPending(true);
    try {
      const saved = !flush || await flushPendingEdits(flushKey);
      if (!saved) return;
      await action();
    } finally {
      setActionPending(false);
    }
  }

  async function handlePause() {
    if (!session) return;
    setStopSubmitting(true);
    try {
      if (controlAdapter) await controlAdapter.execute({ kind: 'stop' });
      else {
        await WorkflowSessionApi().pauseSession(session.session_id);
        await refresh();
      }
    } catch (error) { antdMessage.error(getLocalizedErrorMessage(error)); }
    finally { setStopSubmitting(false); }
  }

  function handleContinue() {
    if (answerContinuation) {
      if (!chatBusy && !actionPending) void continueAdaptiveAnswer(answerContinuation.session_id);
      return;
    }
    if (!session || !isContinuationCurrent()) return;
    const sessionId = session.session_id;
    const message = completedContinueStepId
      ? `${t('chat.workflowRollbackPrefix')}${stepLabel(completedContinueStepId)}`
      : continueAction?.kind === 'regenerate' ? t('chat.workflowRegenerate')
      : t('chat.workflowContinue');
    void runFooterAction(async () => {
      if (!await refreshBeforeAction()) return;
      if (!isContinuationCurrent()) return;
      try {
        if (controlAdapter) {
          await controlAdapter.execute(completedContinueStepId
            ? { kind: 'continue', completedStepId: completedContinueStepId }
            : { kind: display?.status === 'paused' ? 'resume' : 'continue' });
          return;
        }
        const latest = useWorkflowStore.getState().sessionByConversation[conversationId];
        if (latest?.controller_host === 'external-agent' && display?.status === 'paused') {
          await onSendMessage?.(message);
          return;
        }
        await onSendMessage?.(message, completedContinueStepId
          ? { session_id: sessionId, kind: 'rewind', step_id: completedContinueStepId, expected_state_version: latest?.state_version ?? 0 }
          : display?.status === 'paused'
            ? { session_id: sessionId, kind: 'resume', expected_state_version: latest?.state_version ?? 0 }
            : continueAction?.kind === 'regenerate' || continueAction?.kind === 'continue'
              ? { session_id: sessionId, kind: 'continue', expected_state_version: latest?.state_version ?? 0 } : undefined);
      } catch (error) { antdMessage.error(getLocalizedErrorMessage(error)); }
    }, undefined, true, continueAction?.kind === 'advance');
  }

  async function continueAdaptiveAnswer(sessionId: string) {
    setActionPending(true);
    try {
      // Read the durable pending command, not the version from the original answer.
      // Another tab may already have admitted it; CAS rejects any remaining race.
      const current = await getAdaptiveVersions(sessionId);
      if (!current.answerContinuation) return;
      if (chatBusy || !onSendMessage || await onSendMessage(t('chat.workflowAdaptiveAnswerContinue'), current.answerContinuation) === false) {
        antdMessage.warning(t('chat.workflowAdaptiveAnswerUnsent'));
      }
    } catch (error) { antdMessage.error(getLocalizedErrorMessage(error)); }
    finally { await versions.refresh(); setActionPending(false); }
  }

  // Saving edits is asynchronous: execution may have advanced since the click.
  function isContinuationCurrent() {
    if (!continueAction) return false;
    const state = useWorkflowStore.getState();
    const latest = state.sessionByConversation[conversationId];
    if (!latest || latest.session_id !== session?.session_id) return false;
    // Saving edits may increment the version. It must not invalidate the same
    // checkpoint, but a new execution attempt must require a fresh user choice.
    const attempts = (value: WorkflowSession) => (value.steps ?? []).filter(step => step.validity !== 'stale')
      .map(step => `${step.step_id}:${step.task_id}:${step.attempt}`).sort().join('|');
    if (!session || attempts(latest) !== attempts(session)) return false;
    const latestDisplay = latest.projection?.display?.status;
    const action = resolveWorkflowContinueAction(latest,
      latestDisplay === 'paused' ? 'stopped' : latestDisplay === 'running' ? 'active' : latestDisplay ?? 'loading', tabs[visibleActiveTabIdx], controlAdapter?.continuationStep?.());
    return action?.kind === continueAction.kind && action.stepId === continueAction.stepId;
  }

  function handleContinueWithApprovalPreference(scope?: 'step' | 'session' | 'following') {
    if (!session || !approvalStepId || !isContinuationCurrent()) return;
    const sessionId = session.session_id;
    void runFooterAction(async () => {
      if (!await refreshBeforeAction()) return;
      if (!isContinuationCurrent()) return;
      try {
        if (controlAdapter) {
          await controlAdapter.execute({ kind: 'approve', stepId: approvalStepId,
            ...(scope ? { preferenceScope: scope } : {}) });
          return;
        }
        const latest = useWorkflowStore.getState().sessionByConversation[conversationId];
        await onSendMessage?.(t('chat.workflowContinue'), {
          session_id: sessionId, kind: 'approve',
          step_id: approvalStepId,
          expected_state_version: latest?.state_version ?? 0,
          ...(scope ? { preference_scope: scope } : {}),
        });
        void refresh();
      } catch (error) {
        antdMessage.error(getLocalizedErrorMessage(error));
      }
    });
  }

  function handleRetry() {
    if (!session) return;
    const sessionId = session.session_id;
    void runFooterAction(async () => {
      try {
        if (!await refreshBeforeAction()) return;
        const latest = useWorkflowStore.getState().sessionByConversation[conversationId];
        if (!latest || latest.session_id !== sessionId
          || latest.projection?.display?.status !== display?.status) return;
        // A failed parallel branch can coexist with a confirmed user pause.
        // Retry must explicitly release that pause, just like Continue.
        if (controlAdapter) {
          await controlAdapter.execute({ kind: display?.status === 'paused' ? 'resume' : 'retry' });
          return;
        }
        if (latest.controller_host === 'external-agent') {
          // Resume through the original executor with the existing workflow
          // context. Native control commands reject externally owned sessions.
          await onSendMessage?.(t('chat.workflowRetry'));
          return;
        }
        await onSendMessage?.(t('chat.workflowRetry'), display?.status === 'paused'
          ? { session_id: latest.session_id, kind: 'resume', expected_state_version: latest.state_version ?? 0 }
          : display?.status === 'failed'
            ? { session_id: latest.session_id, kind: 'retry', expected_state_version: latest.state_version ?? 0 }
            : undefined);
      } catch (error) { antdMessage.error(getLocalizedErrorMessage(error)); }
    });
  }

  function handleStageRetry(stage: Parameters<typeof workflowStageRerun>[1], historical = false) {
    if (!session) return;
    const action = workflowStageRerun(session, stage, hiddenSteps);
    if (!action) return;
    const { stepId, kind } = action;
    const sessionId = session.session_id;
    void runFooterAction(async () => {
      try {
        if (!await refreshBeforeAction()) return;
        const latest = useWorkflowStore.getState().sessionByConversation[conversationId];
        if (!latest || latest.session_id !== sessionId) return;
        if (historical && !latest.steps?.some(step => step.step_id === stepId && step.validity !== 'stale')) return;
        if (!historical && !selectedStage && latest.current_step_id !== stepId) return;
        const target = workflowStageRerun(latest, stage, hiddenSteps);
        if (target?.kind !== kind || target.stepId !== stepId) return;
        if (controlAdapter) {
          await controlAdapter.execute({ kind, stepId });
          return;
        }
        const message = t('chat.workflowRerunFromStage', { stage: stepLabel(stepId) });
        if (latest.controller_host === 'external-agent' || latest.projection?.display?.status === 'paused') {
          await onSendMessage?.(message);
          return;
        }
        await onSendMessage?.(message, {
          session_id: sessionId, kind, step_id: stepId, expected_state_version: latest.state_version ?? 0,
        });
      } catch (error) { antdMessage.error(getLocalizedErrorMessage(error)); }
    });
  }

  const continueLabel = approvalStepId
    ? t('chat.workflowContinueExecution')
    : continueAction?.kind === 'advance' || continueAction?.kind === 'continue'
      ? t('chat.workflowContinue')
    : continueAction?.kind === 'regenerate'
      ? t('chat.workflowRegenerate')
    : continueAction?.kind === 'resume'
      ? t('chat.workflowContinue')
    : displayStatus === 'waiting'
      ? t('chat.workflowSaveAndContinue')
    : t('chat.workflowContinue');

  const panel = (
    <CompactWorkflowEmptyStatesContext.Provider value={externalPresentation?.compactEmptyStates === true}>
    <SlotEditingContext.Provider value={{
      onBrowse: enterBrowse,
      setEditing: handleSlotEditingChange,
      registerFlush,
      flushPendingEdits,
      registerSnapshot,
      getSnapshot,
      registerFooterAction,
      runFooterAction,
      actionPending,
    }}>
    <div
      className={`workflow-panel workflow-panel--${displayStatus}${collapsed ? ' workflow-panel--collapsed' : ''}${expanded && !embedded ? ' workflow-panel--expanded' : ''}${embedded ? ' workflow-panel--embedded' : ''}${externalPresentation ? ' workflow-panel--external-presentation' : ''}${session.workflow_id === 'paper_expansion' ? ' workflow-panel--paper-expansion' : ''}`}
      data-session-id={session.session_id}
      aria-label={t('chat.workflowPanelTitle')}
    >
      <div className="workflow-panel__topbar">
      {/* Header */}
      <div className='workflow-panel__header'>
        <div className='workflow-panel__header-main'>
        <div className='workflow-panel__header-left'>
          <span className='workflow-panel__logo'><WorkflowIcon name='workflow' size={18} /></span>
          <div className='workflow-panel__heading'>
            <span className='workflow-panel__title'>{ui.name || session.workflow_id}</span>
            {(currentWorkflowVersion || appVersion) && (
              <span className='workflow-panel__app-version'
                title={currentWorkflowVersion ? t('chat.workflowCurrentRunVersion') : t('settingsPage.appVersion', { version: appVersion })}
                aria-label={currentWorkflowVersion ? `${t('chat.workflowCurrentRunVersion')} ${currentWorkflowVersion}` : t('settingsPage.appVersion', { version: appVersion })}>
                {currentWorkflowVersion || `v${appVersion}`}
              </span>
            )}
          </div>
          <span className={`workflow-panel__status workflow-panel__status--${displayStatus}`} role="status"
            aria-label={t('chat.workflowStatusAria', { status: t(displayStatusKey) })}>
            {display?.status === 'running' && <span className='workflow-panel__running-dot' aria-hidden />}
            {t(displayStatusKey)}
          </span>
        </div>
          <div className='workflow-panel__header-tools'>
          <WorkflowVersionsToolbar state={versions.state ?? { sessionId: session.session_id, enabled: false, currentVersionId: null, versions: [] }}
            loading={versions.loading} error={versions.error} onRetry={() => void versions.refresh()}
            onEnabledChange={versions.setEnabled} onSelect={version => navigate(`/memory-management/workflows/conversations/${encodeURIComponent(session.session_id)}/versions/${encodeURIComponent(version.id)}`)} />
          <button type='button' className='workflow-panel__tool' aria-pressed={graphVisible}
            onClick={() => { setGraphVisible(!graphVisible); if (collapsed) setCollapsed(false); }}>
            <WorkflowToolbarIcon name='graph' />{t('chat.workflowExecutionGraph')}
          </button>
          {!resultsOnly && <WorkflowApprovalSettings session={session} onRefresh={refresh} disabled={actionPending}
                onSendMessage={onSendMessage} />}
          {uiReady && <Tooltip {...workflowToolbarTooltipProps} title={t(view.mode === 'following' ? 'chat.workflowFollowProgress' : 'chat.workflowFreeBrowse')}>
            <button type='button' className='workflow-panel__tool workflow-panel__follow-button'
              aria-label={t(view.mode === 'following' ? 'chat.workflowFollowProgress' : 'chat.workflowFreeBrowse')}
              aria-pressed={view.mode === 'following'} disabled={resumingFollow}
              onClick={() => {
                if (view.mode === 'following') {
                  enterBrowse();
                  antdMessage.info({ key: 'workflow-follow-mode', content: t('chat.workflowFreeBrowseChanged'), duration: 3 });
                } else void resumeFollowing();
              }}>
              <WorkflowToolbarIcon name={view.mode === 'following' ? 'following' : 'browse'} />
            </button>
          </Tooltip>}
          </div>
        </div>
        <div className='workflow-panel__window-actions'>
          {logOptions?.runId === session.session_id && (
            <Modal open title={t('chat.workflowLogsExport')} okText={t('chat.workflowLogsExport')}
              onCancel={() => setLogOptions(undefined)}
              onOk={() => {
                setLogOptions(undefined);
                void logExport.exportLogs(logOptions.includeConversation);
              }}>
              <Checkbox checked={logOptions.includeConversation}
                onChange={e => setLogOptions({ ...logOptions, includeConversation: e.target.checked })}>
                {t('chat.workflowLogsIncludeConversation')}
              </Checkbox>
              {logOptions.includeConversation && <p>{t('chat.workflowLogsConversationConfirmation')}</p>}
            </Modal>
          )}
          <Popover open={intentOpen} trigger={[]} placement='bottomRight' arrow={false} destroyOnHidden
            getPopupContainer={() => document.body} rootClassName='workflow-panel-intent-overlay'
            content={intentOpen && <IntentPopover session={session} tabs={tabs} onClose={() => {
              setIntentOpen(false);
              moreButtonRef.current?.focus();
            }} />}>
            <div className='workflow-panel__intent-btn-wrap'>
              <Dropdown trigger={['click']} menu={{
                items: [
                  { key: 'logs', label: t('chat.workflowLogsExport'),
                    icon: logExport.busy ? <LoadingOutlined /> : <DownloadOutlined />,
                    disabled: logExport.busy,
                    onClick: () => setLogOptions({ runId: session.session_id, includeConversation: false }) },
                  { key: 'intent', label: t('chat.workflowIntentBtn'), icon: <InfoCircleOutlined />, onClick: () => setIntentOpen(true) },
                ],
              }}>
                <Tooltip {...workflowToolbarTooltipProps} title={t('chat.workflowMoreActions')}>
                  <button ref={moreButtonRef} type='button' className='workflow-panel__more-btn'
                    aria-label={t('chat.workflowMoreActions')}>
                    <MoreOutlined />
                  </button>
                </Tooltip>
              </Dropdown>
            </div>
          </Popover>
          {!chatIsPrimary && (!embedded || externalPresentation?.onToggleExpand) && <button
            type='button'
            className='workflow-panel__expand-btn'
            onClick={() => externalPresentation?.onToggleExpand ? externalPresentation.onToggleExpand() : setExpandedMode(!expanded)}
            aria-label={t((embedded ? externalPresentation?.expanded : expanded) ? 'chat.workflowPanelShrink' : 'chat.workflowPanelExpand')}
            title={t((embedded ? externalPresentation?.expanded : expanded) ? 'chat.workflowPanelShrink' : 'chat.workflowPanelExpand')}
          >
            {(embedded ? externalPresentation?.expanded : expanded) ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
          </button>}
          {!embedded && !expanded && (
            <Tooltip
              title={anySlotEditing ? t('chat.workflowFinishEditingFirst') : undefined}
              placement='bottomRight'
            >
              <span
                className='workflow-panel__header-action-wrap'
                tabIndex={anySlotEditing ? 0 : undefined}
                aria-label={anySlotEditing ? t('chat.workflowFinishEditingFirst') : undefined}
              >
                <Popconfirm
                  title={t('chat.workflowDismissConfirmTitle')}
                  description={t('chat.workflowDismissConfirmDesc')}
                  onConfirm={handleDismiss}
                  okText={t('chat.workflowDismissConfirmOk')}
                  cancelText={t('chat.workflowDismissConfirmCancel')}
                  okButtonProps={{ danger: true, size: 'small' }}
                  cancelButtonProps={{ size: 'small' }}
                  disabled={dismissDisabled}
                  placement='bottomRight'
                >
                  <button
                    type='button'
                    className='workflow-panel__dismiss-btn'
                    disabled={dismissDisabled}
                    aria-label={t('chat.workflowDismissBtn')}
                    title={anySlotEditing ? undefined : t('chat.workflowDismissBtn')}
                  >
                    <svg width='12' height='12' viewBox='0 0 12 12' fill='none' xmlns='http://www.w3.org/2000/svg' aria-hidden='true'>
                      <path d='M2 2L10 10M10 2L2 10' stroke='currentColor' strokeWidth='1.5' strokeLinecap='round' />
                    </svg>
                  </button>
                </Popconfirm>
              </span>
            </Tooltip>
          )}
          {(!embedded || externalPresentation?.onToggleCollapse) && !panelExpanded && (
            <Tooltip
              title={collapseDisabled ? t('chat.workflowFinishEditingFirst') : undefined}
              placement='bottomRight'
            >
              <span
                className='workflow-panel__header-action-wrap'
                tabIndex={collapseDisabled ? 0 : undefined}
                aria-label={collapseDisabled ? t('chat.workflowFinishEditingFirst') : undefined}
              >
                <button
                  type='button'
                  className='workflow-panel__collapse-btn'
                  onClick={toggleCollapsed}
                  disabled={collapseDisabled}
                  aria-label={collapsed ? t('chat.workflowPanelExpand') : t('chat.workflowPanelCollapse')}
                  title={collapseDisabled
                    ? undefined
                    : collapsed
                      ? t('chat.workflowPanelExpand')
                      : t('chat.workflowPanelCollapse')}
                >
                  <svg
                    width='12'
                    height='12'
                    viewBox='0 0 12 12'
                    fill='none'
                    xmlns='http://www.w3.org/2000/svg'
                    className={`workflow-panel__collapse-icon${collapsed ? ' workflow-panel__collapse-icon--up' : ''}`}
                  >
                    <path d='M2 4L6 8L10 4' stroke='currentColor' strokeWidth='1.5' strokeLinecap='round' strokeLinejoin='round' />
                  </svg>
                </button>
              </span>
            </Tooltip>
          )}
        </div>
      </div>

      {(expanded || externalPresentation) && !collapsed && (
        <div className="workflow-panel__execution-summary" role="status">
          {currentStep && <span>{t('chat.workflowExecutingStep', { step: currentStep })}</span>}
          {display?.status !== 'completed' && display?.status !== 'failed' && display?.status !== 'paused' && (
            <span>{checkpoint ? t('chat.workflowNextCheckpoint', { step: stepLabel(checkpoint) }) : t('chat.workflowUnknownCheckpoint')}</span>
          )}
        </div>
      )}

      {/* Compact step navigation; long workflows scroll horizontally. */}
      {!collapsed && hasTabs && !singlePaperStep && (
        <div className='workflow-panel__tabs' role='tablist'
          aria-label={t(ui.task_presentation?.grouped ? 'chat.workflowOutputs' : 'chat.workflowStages')}
          ref={setTabsScrollRef}
          onKeyDown={(event) => {
            const direction = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0;
            if (!direction && event.key !== 'Home' && event.key !== 'End') return;
            event.preventDefault();
            const nextIndex = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length - 1
              : (visibleActiveTabIdx + direction + tabs.length) % tabs.length;
            handleTabChange(nextIndex, tabs[nextIndex].id);
            const target = event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]')[nextIndex];
            target?.focus();
            target?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
          }}>
          {ui.task_presentation?.grouped && (
            <span className='workflow-panel__tabs-label'>{t('chat.workflowOutputs')}</span>
          )}
          {tabs.map((tab, idx) => {
            const stepStatus = workflowTaskDisplayStatus(workflowTabStatus(tab, session), display?.status);
            const stepStatusLabel = stepStatus ? t(stepStatus === 'waiting_input' ? 'taskCenter.statusWaitingInput' : `taskCenter.status${stepStatus.charAt(0).toUpperCase()}${stepStatus.slice(1)}`, { defaultValue: stepStatus }) : undefined;
            const isCurrentUnselectedTab = idx === runtimeTabIdx && idx !== visibleActiveTabIdx;
            return (
              <React.Fragment key={tab.id}>
                {idx > 0 && (
                  <svg className='workflow-panel__tab-separator' viewBox='0 0 12 12' fill='none' aria-hidden='true'>
                    <path d='M4.5 2.5L8 6L4.5 9.5' stroke='currentColor' strokeWidth='1.25' strokeLinecap='round' strokeLinejoin='round' />
                  </svg>
                )}
                <button
                  role='tab'
                  id={`workflow-tab-${session.session_id}-${tab.id}`}
                  tabIndex={idx === visibleActiveTabIdx ? 0 : -1}
                  aria-selected={idx === visibleActiveTabIdx}
                  aria-controls={`workflow-tab-panel-${tab.id}`}
                  className={`workflow-panel__tab${idx === visibleActiveTabIdx ? ' workflow-panel__tab--active' : ''}`}
                  onClick={() => handleTabChange(idx, tab.id)}
                  title={stepStatusLabel}
                  type='button'
                >
                  {!ui.task_presentation?.grouped && (
                    <span className='workflow-panel__tab-badge' aria-hidden='true'>{idx + 1}</span>
                  )}
                  <span className='workflow-panel__tab-text'>
                    <span className='workflow-panel__tab-label'>{tab.label}</span>
                  </span>
                  {isCurrentUnselectedTab && (
                    <span className='workflow-panel__tab-current' role='img'
                      aria-label={t('chat.workflowCurrentStep')} title={t('chat.workflowCurrentStep')} />
                  )}
                  {!['pending', 'succeeded', 'skipped'].includes(stepStatus) && !isCurrentUnselectedTab && (
                    <span
                      className={`workflow-panel__step-status workflow-panel__step-status--${stepStatus}`}
                      role='img' aria-label={stepStatusLabel}
                      title={stepStatusLabel}
                    >
                      {stepStatus === 'waiting_input' && <ClockCircleOutlined aria-hidden />}
                      {stepStatus === 'failed' && <CloseCircleFilled aria-hidden />}
                    </span>
                  )}
                </button>
              </React.Fragment>
            );
          })}
        </div>
      )}

      </div>

      {!collapsed && adaptiveQuestion && session && <div className='workflow-panel__input-request'>
        <WorkflowInputRequestCard
          request={{ artifact_id: adaptiveQuestion.id, revision: 1, slot: '', title: t('chat.workflowAdaptiveQuestionTitle'),
            questions: [{ id: 'adaptive-help', text: adaptiveQuestion.question!, type: 'text' }] }}
          onAnswer={async answer => {
            try {
              await answerAdaptiveQuestion(session.session_id, adaptiveQuestion.id, versions.state?.stateVersion ?? session.state_version ?? 0, answer);
            } catch (error) { antdMessage.error(getLocalizedErrorMessage(error)); return false; }
            await versions.refresh();
            // The answer is durable; the existing Continue control retries only dispatch.
            await continueAdaptiveAnswer(session.session_id);
            return true;
          }} />
      </div>}

      {!collapsed && display?.status === 'failed'
        && ['execution_not_started', 'external_driver_failed'].includes(display.reason) && (
        <Alert className='workflow-panel__recovery-notice' type='error' showIcon
          message={t(display.reason === 'execution_not_started'
            ? 'chat.workflowStartFailedHint' : 'chat.workflowDriverFailedHint')} />
      )}

      {!collapsed && externalPresentation && runningTasks.length > 0 && <div className='workflow-external-activity'>
        <div className='workflow-external-activity__text' role='status'>
          {latestActivity?.kind ? t(`chat.workflowActivity_${latestActivity.kind}`, { tool: latestActivity.tool }) : t('chat.workflowActivity_working')}
        </div>
        {runningTasks.filter(task => !activities[task.task_id]?.finished).map(task => {
          const progress = activities[task.task_id]?.progress;
          return <div key={task.task_id} className={`workflow-external-activity__progress${progress === undefined ? ' workflow-external-activity__progress--indeterminate' : ''}`}
            role='progressbar' aria-label={t('chat.workflowStepProgress', { step: tabs.find(tab => (tab.status_step_ids ?? [tab.step_id ?? tab.id]).includes(task.step_id))?.label ?? task.step_id })}
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress}>
            <span style={{ width: `${progress ?? 30}%` }} />
          </div>;
        })}
      </div>}

      {!collapsed && graphVisible && <section className='workflow-panel__graph' aria-label={t('chat.workflowGraph.title')}>
        <div className='workflow-panel__graph-heading'>
          <span>{t('chat.workflowGraph.title')}</span>
          <div className='workflow-panel__graph-actions'>
            <button type='button' className='workflow-panel__tool' onClick={() => setGraphVisible(false)}>
              <ArrowLeftOutlined />{t('chat.workflowReturnArtifacts')}
            </button>
            <Tooltip title={t('chat.workflowGraphWindow')}>
              <button type='button' className='workflow-panel__tool workflow-panel__graph-popout' aria-label={t('chat.workflowGraphWindow')}
                onClick={() => setStateGraphOpen(true)}><WorkflowToolbarIcon name='external-link' /></button>
            </Tooltip>
          </div>
        </div>
        <StateGraphModal open inline={!stateGraphOpen} onClose={() => setStateGraphOpen(false)}
          sessionId={session.session_id} workflowId={session.workflow_id} stepLabels={graphStepLabels}
          liveRefresh conversationId={conversationId} />
      </section>}

      {!collapsed && completedExpansion && (
        <div className='paper-workflow-summary'>
          <strong>{t('paperTasks.paperCount', { count: academicSummary.paper_count ?? 0 })}</strong>
          <span>{t('paperTasks.availableCount', { count: academicSummary.ready_count ?? 0 })}</span>
        </div>
      )}
      {/* Body */}
      {!collapsed && !chatIsPrimary && !showCompactResult && (
        <div className={`workflow-panel__body${previewTarget ? ' workflow-panel__body--artifact-preview' : ''}`} key={session.session_id} style={graphVisible ? { display: 'none' } : undefined}
          onFocusCapture={event => {
            const target = event.target as HTMLElement;
            if (target.closest('[contenteditable="true"], textarea:not([readonly]), input[type="text"]:not([readonly])')) enterBrowse();
          }}>
          <PageGroupContext.Provider value={{ tabs: ui.tabs ?? [], pages: groupPages, select: selectGroupPage }}>
          {previewTarget && <div className="workflow-panel__artifact-preview" ref={previewFocusRef} tabIndex={-1}
            onKeyDown={event => { if (event.key === 'Escape') { event.preventDefault(); artifactPreview?.close(); } }}>
            <PreviewContent key={previewTarget.key} target={previewTarget} close={() => artifactPreview?.close()} onVersions={artifactPreview?.onVersions} />
          </div>}
          <WorkflowExtensions names={ui?.extensions} session={session} disabled={actionPending}
            beforeAction={flushPendingEdits} onRefresh={refresh} onSendMessage={onSendMessage} />
          {hasTabs ? (
            tabs.map((tab, idx) => {
              const preview = externalPresentation && !resultsOnly && !anySlotEditing ? executionPreview(session, tab, activities) : session;
              const previewing = preview !== session;
              const isPaperAnalysis = session.workflow_id === 'paper-writing'
                && resolveWorkflowTabStepId(tab, session.steps) === 'data_analysis';
              return <div
                key={tab.id}
                id={`workflow-tab-panel-${tab.id}`}
                role='tabpanel'
                className={isPaperAnalysis ? 'workflow-panel__f4-tab' : undefined}
                tabIndex={isPaperAnalysis ? 0 : undefined}
                aria-label={singlePaperStep ? tab.label : undefined}
                aria-labelledby={singlePaperStep ? undefined : `workflow-tab-${session.session_id}-${tab.id}`}
                hidden={Boolean(previewTarget) || idx !== visibleActiveTabIdx}
              >
                <WorkflowPanelTabActiveContext.Provider value={idx === visibleActiveTabIdx}>
                <SlotDownloadContext.Provider value={!previewing && workflowTabAllowsDownload(tab, idx, tabs.length)}>
                  {isPaperAnalysis && <PaperAnalysisProgress session={session} active={idx === visibleActiveTabIdx} />}
                  {previewing && <div className="workflow-panel__preview-label" role="status">{t('chat.workflowGeneratingPreview')}</div>}
                  {workflowTabStatus(tab, session) === 'skipped' ? (
                    <div className='workflow-panel__empty workflow-panel__empty--skipped' role='status'>
                      <strong>{t('taskCenter.statusSkipped')}</strong>
                      <span>{tab.skip_reason || t('chat.workflowSkipReasonBranch')}</span>
                    </div>
                  ) : <TabSlotGrid
                    tab={executionPreviewTab(tab, session, preview)}
                    session={preview}
                    readOnly={previewing}
                    tasks={taskCenterTasks}
                    allowExternalPreviews={!anySlotEditing}
                    onRefresh={refresh}
                    onReference={onReference}
                    onFocusSortOrder={handleFocusSortOrder}
                  />}
                </SlotDownloadContext.Provider>
                </WorkflowPanelTabActiveContext.Provider>
              </div>;
            })
          ) : (
            <AutoSlotGrid
              session={{ ...session, slots: rawUI || developerMode ? session.slots?.filter(slot => !hiddenSlots.has(slot.slot_id || slot.slot)) : [] }}
              onRefresh={refresh}
              onReference={onReference}
            />
          )}
          </PageGroupContext.Provider>
        </div>
      )}

      {/* Footer */}
      {!collapsed && showActions && (documentFooter.actionItems.length > 0 || documentFooter.statusMessages.length > 0
        || showStageRerun || otherRerunSteps.size > 0 || sessionBusy || (showContinue && !approvalStepId) || showSessionRetry || displayStatus === 'stopped') && (
        <div className='workflow-panel__footer' role='group' aria-label={t('chat.workflowSessionControls')}>
          {!previewTarget && (documentFooter.actionItems.length > 0 || documentFooter.statusMessages.length > 0) ? (
            <DocumentActions documentFooter={documentFooter} actionPending={actionPending} runFooterAction={runFooterAction} />
          ) : null}
          {sessionBusy && !approvalStepId && (
            <span className='workflow-panel__execution-status' role='status'>
              {t('chat.workflowStatusRunning')}{session.current_step_id ? ` · ${stepLabel(session.current_step_id)}` : ''}
              {stopping ? ` · ${t('chat.workflowStoppingHint')}` : ''}
            </span>
          )}
          {displayStatus === 'active' && (controlAdapter || session.controller_host === 'lazymind') && (
            <button
              type='button'
              className='workflow-panel__action-btn workflow-panel__action-btn--danger'
              disabled={actionPending || stopping}
              onClick={() => { void runFooterAction(
                handlePause,
                undefined, false, true,
              ); }}
              title={t('chat.workflowPauseScopeHint')}
            >
              {t(stopping ? 'chat.workflowStopping' : 'chat.workflowStop')}
            </button>
          )}
          {showSessionRetry && (
            <button
              type='button'
              className='workflow-panel__action-btn workflow-panel__action-btn--secondary'
              disabled={buttonsDisabled}
              aria-disabled={buttonsDisabled}
              onClick={handleRetry}
              title={
                actionPending
                  ? t('chat.workflowSavingBeforeAction')
                  : buttonsDisabled
                    ? t('chat.workflowBtnDisabledHint')
                    : anySlotEditing
                      ? t('chat.workflowRetryFlushHint')
                      : t('chat.workflowRetry')
              }
            >
              {actionPending ? t('chat.workflowSavingBeforeAction') : t('chat.workflowRetry')}
            </button>
          )}
          {otherRerunSteps.size > 0 && (
            <Dropdown trigger={['click']} disabled={buttonsDisabled} menu={{
              items: Array.from(otherRerunSteps, id => ({ key: id, label: stepLabel(id) })),
              onClick: ({ key }) => handleStageRetry({ id: key }, true),
            }}>
              <button type='button' className='workflow-panel__action-btn workflow-panel__action-btn--secondary'
                disabled={buttonsDisabled} aria-haspopup='menu'>{t('chat.workflowChooseRerunStage')}</button>
            </Dropdown>
          )}
          {showStageRerun && (
            <button type='button' className='workflow-panel__action-btn workflow-panel__action-btn--secondary'
              disabled={buttonsDisabled || !stageRerun}
              title={t('chat.workflowRerunFromStage', { stage: stageRerun ? stepLabel(stageRerun.stepId) : selectedStage?.label ?? stepLabel(rerunStage.id) })}
              onClick={() => handleStageRetry(rerunStage)}>
              {t('chat.workflowRerun')}
            </button>
          )}
          {showContinue && !approvalStepId && (
            <button
              type='button'
              className='workflow-panel__action-btn workflow-panel__action-btn--primary'
              disabled={continueDisabled}
              aria-disabled={continueDisabled}
              onClick={handleContinue}
              title={
                currentStepStatus === 'failed'
                  ? t('chat.workflowContinueDisabledFailed')
                  : actionPending
                    ? t('chat.workflowSavingBeforeAction')
                    : continueDisabled
                      ? t('chat.workflowBtnDisabledHint')
                      : anySlotEditing
                        ? t('chat.workflowContinueFlushHint')
                        : completedContinueStepId
                          ? t('chat.workflowContinueWithLatestOutline')
                          : continueLabel
              }
            >
              {actionPending ? t('chat.workflowSavingBeforeAction') : continueLabel}
            </button>
          )}
        </div>
      )}
    {!collapsed && approvalStepId && (
      <WorkflowApprovalActions
        key={`${session.session_id}:${approvalStepId}`}
        disabled={continueDisabled}
        confirmApprovalSkip={session.workflow_id === 'paper-writing'}
        onContinue={handleContinueWithApprovalPreference}
      />
    )}
    </div>
    </SlotEditingContext.Provider>
    </CompactWorkflowEmptyStatesContext.Provider>
  );

  if (expanded && !embedded) {
    const host = document.querySelector('.detail-container');
    if (host) return createPortal(panel, host);
  }
  return panel;
}
