import type { Descriptor } from "@/api/generated/core-client";
import { create } from "zustand";
import { WorkflowInfoApi, WorkflowSessionApi, TempUploadServiceApi } from "@/modules/chat/utils/request";
import i18n from "@/i18n";
import { workflowUICacheKey } from '@/modules/chat/utils/workflowUIIdentity';
import type { ChatConfig } from "@/modules/chat/components/ChatConfigs";
import { extractErrorCode, getLocalizedErrorMessage } from "@/components/request";
import {
  emptyWorkflowProjection,
  markWorkflowResyncRequired,
  reduceWorkflowEvent,
  type WorkflowProjectionState,
  type WorkflowStreamEvent,
} from '@/modules/chat/store/workflowProjection';
import {
  subscribeWorkflowEventStream,
  type WorkflowEventStreamSubscription,
} from '@/modules/chat/utils/workflowEventStream';
import { reconcileWorkflowSessionStatus, type WorkflowDisplayState } from '@/modules/chat/store/workflowStatus';
import type { OrdinaryTaskView, OrdinaryRunView } from '@/modules/chat/types/ordinaryTask';
import { mergeRun, mergeOrdinarySnapshot, readOrdinaryTask } from '@/modules/chat/utils/ordinaryTaskState';

export function buildWorkflowSearchConfig(
  chatConfig?: Pick<ChatConfig, "knowledgeBaseId" | "creators" | "tags">,
): Record<string, unknown> {
  const kbIds = chatConfig?.knowledgeBaseId?.filter(Boolean) ?? [];
  return {
    dataset_list: kbIds.map((id) => ({ id })),
    creators: chatConfig?.creators ?? [],
    tags: chatConfig?.tags ?? [],
  };
}

// ---------------------------------------------------------------------------
// DraftStore — two-layer draft management for slot text editing
// key format: `${sessionId}:${slotId}:${listIndex}`
// ---------------------------------------------------------------------------

interface DraftEntry {
  value: Record<string, unknown>;
  timer: ReturnType<typeof setTimeout> | null;
  /** The list_index to use when calling the backend API (-1 for single/NULL slots). */
  apiListIndex: number;
  baseRevision?: number;
  baseDraftVersion?: number;
}

const DRAFT_FLUSH_DELAY_MS = 60_000;
const DRAFT_LS_PREFIX = 'slotDraft:';
const DRAFT_BASELINE_LS_PREFIX = 'slotDraftBaseline:';

const _drafts = new Map<string, DraftEntry>();

function readDraftBaseline(key: string): Pick<DraftEntry, 'baseRevision' | 'baseDraftVersion'> {
  try {
    const raw = localStorage.getItem(DRAFT_BASELINE_LS_PREFIX + key);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as { baseRevision?: unknown; baseDraftVersion?: unknown };
    return {
      baseRevision: typeof parsed.baseRevision === 'number' ? parsed.baseRevision : undefined,
      baseDraftVersion: typeof parsed.baseDraftVersion === 'number'
        ? parsed.baseDraftVersion
        : undefined,
    };
  } catch {
    return {};
  }
}

// A write-back can finish while a session request that started earlier is still
// in flight. Do not discard the refresh in that case: queue one follow-up load
// so the selected artifact eventually converges to the new provider_sync revision.
const _activeSessionLoads = new Map<string, Promise<void>>();
const _queuedActiveSessionLoads = new Map<string, { silentError?: boolean }>();

function _draftKey(sessionId: string, slotId: string, listIndex: number): string {
  return `${sessionId}:${slotId}:${listIndex}`;
}

export const draftStore = {
  /** Write value to localStorage and reset the 60s auto-flush timer.
   *  apiListIndex: the list_index to use for the backend PATCH call.
   *  Pass -1 for single (non-list) slots. Defaults to listIndex when omitted.
   */
  setDraft(
    sessionId: string,
    slotId: string,
    listIndex: number,
    value: Record<string, unknown>,
    apiListIndex?: number,
    baseRevision?: number,
    baseDraftVersion?: number,
  ) {
    const key = _draftKey(sessionId, slotId, listIndex);
    const existing = _drafts.get(key);
    if (existing?.timer) clearTimeout(existing.timer);
    try {
      localStorage.setItem(DRAFT_LS_PREFIX + key, JSON.stringify(value));
    } catch { /* storage full — ignore */ }
    const effectiveApiIndex = apiListIndex ?? existing?.apiListIndex ?? listIndex;
    const persistedBaseline = existing ? {} : readDraftBaseline(key);
    const effectiveBaseRevision = existing?.baseRevision
      ?? persistedBaseline.baseRevision
      ?? baseRevision;
    const effectiveBaseDraftVersion = existing?.baseDraftVersion
      ?? persistedBaseline.baseDraftVersion
      ?? baseDraftVersion;
    try {
      localStorage.setItem(DRAFT_BASELINE_LS_PREFIX + key, JSON.stringify({
        baseRevision: effectiveBaseRevision,
        baseDraftVersion: effectiveBaseDraftVersion,
      }));
    } catch { /* storage full — ignore */ }
    const timer = setTimeout(() => {
      draftStore.flushDraft(sessionId, slotId, listIndex, effectiveApiIndex);
    }, DRAFT_FLUSH_DELAY_MS);
    _drafts.set(key, {
      value,
      timer,
      apiListIndex: effectiveApiIndex,
      baseRevision: effectiveBaseRevision,
      baseDraftVersion: effectiveBaseDraftVersion,
    });
  },

  /** Clear timer and call patchSlotItemValue to produce a human revision. Does NOT clear localStorage.
   *  apiListIndex: when provided, used for the backend PATCH call (e.g. -1 for single slots);
   *  otherwise falls back to the stored entry's apiListIndex, then listIndex.
   *
   *  When the original artifact value contained a `path` field (large content was offloaded),
   *  the draft text is first uploaded via POST /temp/uploads, then the PATCH carries the new
   *  stored_path instead of the raw text — preserving the large-content offload contract.
   */
  async flushDraft(sessionId: string, slotId: string, listIndex: number, apiListIndex?: number): Promise<boolean> {
    const key = _draftKey(sessionId, slotId, listIndex);
    let value: Record<string, unknown> | null = null;
    let baseline: Pick<DraftEntry, 'baseRevision' | 'baseDraftVersion'> = {};
    let targetIndex = apiListIndex ?? listIndex;
    const entry = _drafts.get(key);
    if (entry) {
      if (entry.timer) clearTimeout(entry.timer);
      _drafts.set(key, { ...entry, timer: null });
      value = entry.value;
      baseline = entry;
      targetIndex = apiListIndex ?? entry.apiListIndex;
    } else {
      value = draftStore.getLocalDraft(sessionId, slotId, listIndex);
      baseline = readDraftBaseline(key);
    }
    if (!value) return false;

    // Detect large-content (offloaded) draft: value carries {text: string, _isOffloaded: true}
    // When the original artifact had a `path` field the SlotText component sets _isOffloaded=true
    // so we know to re-upload the edited text instead of writing it inline to the DB.
    let patchValue = value;
    if (value._isOffloaded && typeof value.text === 'string') {
      try {
        const text = value.text as string;
        const blob = new Blob([text], { type: 'text/plain' });
        const filename = (value._originalFilename as string | undefined) ?? 'artifact.txt';
        const api = TempUploadServiceApi();
        const initRes = await api.initUpload({ filename, size: blob.size, content_type: 'text/plain' });
        const uploadId: string = initRes.data?.data?.upload_id ?? initRes.data?.upload_id;
        await api.uploadPart(uploadId, 1, blob);
        const completeRes = await api.completeUpload(uploadId, { parts: [{ part_number: 1, size: blob.size }] });
        const storedPath: string = completeRes.data?.data?.stored_path ?? completeRes.data?.stored_path;
        patchValue = { type: 'text', path: storedPath, size: blob.size };
      } catch {
        // Upload failed — fall back to inline patch so user doesn't lose their edit
        patchValue = { text: value.text as string };
      }
    }

    try {
      await useWorkflowStore.getState().patchSlotItemValue(
        sessionId,
        slotId,
        targetIndex,
        patchValue,
        undefined,
        'checkpoint',
        baseline.baseRevision,
        baseline.baseDraftVersion,
      );
    } catch {
      return false;
    }
    _drafts.delete(key);
    try { localStorage.removeItem(DRAFT_LS_PREFIX + key); } catch { /* ignore */ }
    try { localStorage.removeItem(DRAFT_BASELINE_LS_PREFIX + key); } catch { /* ignore */ }
    return true;
  },

  /** Flush all pending drafts for a session in parallel. Used before sending chat. */
  async flushAllDrafts(sessionId: string): Promise<void> {
    const prefix = `${sessionId}:`;
    const tasks: Promise<boolean>[] = [];
    for (const key of Array.from(_drafts.keys())) {
      if (!key.startsWith(prefix)) continue;
      const parts = key.split(':');
      if (parts.length < 3) continue;
      const slotId = parts[1];
      const listIndex = Number(parts[2]);
      if (!slotId || isNaN(listIndex)) continue;
      tasks.push(draftStore.flushDraft(sessionId, slotId, listIndex));
    }
    await Promise.all(tasks);
  },

  /** Discard draft without producing a revision. Clears localStorage and timer. */
  cancelDraft(sessionId: string, slotId: string, listIndex: number) {
    const key = _draftKey(sessionId, slotId, listIndex);
    const existing = _drafts.get(key);
    if (existing?.timer) clearTimeout(existing.timer);
    _drafts.delete(key);
    try {
      localStorage.removeItem(DRAFT_LS_PREFIX + key);
      localStorage.removeItem(DRAFT_BASELINE_LS_PREFIX + key);
    } catch { /* ignore */ }
  },

  /** Read a persisted draft from localStorage (for mount-time restore). */
  getLocalDraft(sessionId: string, slotId: string, listIndex: number): Record<string, unknown> | null {
    const key = _draftKey(sessionId, slotId, listIndex);
    try {
      const raw = localStorage.getItem(DRAFT_LS_PREFIX + key);
      if (!raw) return null;
      return JSON.parse(raw) as Record<string, unknown>;
    } catch {
      return null;
    }
  },
};

export interface SlotRevision {
  selection_version?: number;
  producer_attempt_id?: string;
  attempt?: number;
  artifact_id?: string;
  document?: Descriptor;
  document_error?: { code: string; retryable: boolean };
  slot_id: string;
  revision: number;
  draft_version?: number;
  list_index?: number;
  /** 1-based display position within a list slot; computed from order_list. */
  sort_order?: number;
  /** Optimistic-lock version of the slot order row; present on list-slot items. */
  order_version?: number;
  selected: boolean;
  slot: string;
  step_id?: string;
  created_at: string;
  /** Artifact content type returned by the backend (e.g. 'text', 'image', 'file'). */
  content_type?: string;
  /** Artifact value as returned by the backend — shape depends on content_type. */
  artifact_value?: any;
  /** Human-readable description for image/file artifacts. */
  caption?: string;
  /** change_source: ai / human / provider_sync (cloud-provider-confirmed). */
  change_source?: "ai" | "human" | "provider_sync" | "writer_edit" | "writer_restore";
  /** Whether this draft has a server-owned cloud-provider baseline. */
  write_back_ready?: boolean;
  /** Whether the selected draft differs from that cloud-provider baseline. */
  write_back_dirty?: boolean;
  /** Server-owned delivery state for the selected draft. */
  write_back_state?: 'initial_delivery' | 'synced_clean' | 'synced_dirty' | 'blocked';
  /** Public cloud document URL resolved by the server from source_document. */
  write_back_url?: string;
  /** Host-local path for a provider target backed by a local file. */
  write_back_local_path?: string;
  /** Cloud provider bound to source_document, for example "feishu". */
  provider?: string;
  /** Stable cloud-document identity. It is never a local revision number. */
  provider_document_id?: string;
  /** Most recent local revision confirmed equal to the cloud document. */
  last_synced_revision?: number;
  /** User-visible version number for the selected revision. Mutable drafts reuse the previous number. */
  version_number?: number;
  /** User-visible version number most recently confirmed equal to the cloud document. */
  last_synced_version?: number;
  /** Server-selected editing capability; it does not expose the backing provider. */
  editor_profile?: string;
  /** Number of user-visible versions for this (slot_id, list_index). */
  revision_count?: number;
}

export interface WorkflowSession {
  session_id: string;
  state_version?: number;
  conversation_id: string;
  workflow_id: string;
  /** Current execution mode; changed only by explicit workflow approval settings. */
  workflow_mode: 'auto' | 'dynamic';
  approval_mode?: 'auto' | 'dynamic';
  saved_approval_mode?: 'auto' | 'dynamic';
  controller_host?: string;
  /** Immutable package revision selected when this session was created. */
  pinned_revision_id?: string;
  status: "active" | "pausing" | "completed" | "failed" | "waiting" | "stopped";
  current_step_id: string;
  /** Global intent/constraint for this session, JSON string e.g. {"text":"..."} */
  intent_context?: string;
  created_at: string;
  updated_at: string;
  slots?: SlotRevision[];
  /** Steps for this session, used in completed/waiting state to render rollback step list. */
  steps?: WorkflowSessionStep[];
  ordinary_tasks?: OrdinaryTaskView[];
  ordinary_runs?: OrdinaryRunView[];
  ordinary_revision?: number;
  ordinary_error?: boolean;
  /** Go-authoritative runtime projection. Never derive Ready/Past from steps locally. */
  projection?: WorkflowRuntimeProjection;
  /** Fatal runtime error that makes this conversation's pinned workflow graph unusable. */
  runtime_error_code?: string;
  runtime_error_message?: string;
  /** UI focus state mirrored onto the session for legacy readers; the source of
   *  truth lives in `focusedTabByConversation` / `focusedSortOrderByConversation`
   *  so it survives `setSession()` refreshes. */
  focusedTab?: string;
  focusedSortOrder?: number;
}

/** A single step execution record from workflow_session_steps. */
export interface WorkflowSessionStep {
  fencing_generation?: number;
  terminal_code?: string;
  executor_host?: string;
  id: string;
  session_id: string;
  step_id: string;
  attempt: number;
  task_id: string;
  status: string;
  validity?: "effective" | "stale";
  /** Step-level intent/constraint, JSON string e.g. {"text":"..."} */
  intent_context?: string;
  created_at: string;
  updated_at: string;
  ordinary?: OrdinaryTaskView;
}

export interface OrdinaryWorkflowSnapshot {
  schema_version: 1;
  session_id: string;
  revision: number;
  tasks: OrdinaryTaskView[];
  runs: OrdinaryRunView[];
}

function attachOrdinarySteps(steps: WorkflowSessionStep[] | undefined, tasks: OrdinaryTaskView[]): WorkflowSessionStep[] | undefined {
  if (!steps) return steps;
  const latest = new Map<string, number>();
  const effective = new Set(steps.filter(step => step.validity !== 'stale').map(step => step.step_id));
  for (const step of steps) latest.set(step.step_id, Math.max(latest.get(step.step_id) ?? 0, step.attempt));
  // A hosted snapshot has no task_id; its attempt_id must still match exactly.
  // A pending logical view belongs only to a step with no effective attempt.
  return steps.map(step => ({ ...step, ordinary: tasks.find(task => task.workflow_step_id === step.step_id
    && (task.attempt_id ? task.attempt_id === step.id : step.attempt === latest.get(step.step_id)
      && (task.task_id ? task.task_id === step.task_id : !effective.has(step.step_id)))) }));
}

export function applyOrdinaryWorkflowSnapshot(session: WorkflowSession, snapshot: OrdinaryWorkflowSnapshot): WorkflowSession {
  if (snapshot?.schema_version !== 1 || snapshot.session_id !== session.session_id
    || !Number.isSafeInteger(snapshot.revision) || snapshot.revision < (session.ordinary_revision ?? -1)
    || !Array.isArray(snapshot.tasks) || !Array.isArray(snapshot.runs)) return session;
  const existing = new Map((session.ordinary_tasks ?? []).map(task => [task.display_key, task]));
  const tasks = snapshot.tasks.map(readOrdinaryTask).filter((task): task is OrdinaryTaskView => !!task)
    .map(task => mergeOrdinarySnapshot(existing.get(task.display_key), task));
  return { ...session, ordinary_tasks: tasks, ordinary_runs: snapshot.runs.map(run => mergeRun(session.ordinary_runs?.find(current => current.run_id === run.run_id), run)),
    ordinary_revision: snapshot.revision, ordinary_error: false, steps: attachOrdinarySteps(session.steps, tasks) };
}

export interface WorkflowArtifactPreview {
  attempt_id: string;
  step_id: string;
  attempt: number;
  slot: string;
  stream_id: string;
  seq: number;
  content: string;
  state: 'streaming' | 'ended' | 'aborted';
}

export interface WorkflowRuntimeProjection {
  artifact_previews?: Record<string, WorkflowArtifactPreview>;
  decided_routes?: string[];
  display?: WorkflowDisplayState;
  status?: string;
  current_step_id?: string;
  attempt_history?: Record<string, Array<{ attempt: number; terminal_code?: string; fencing_generation?: number; executor_host?: string; attempt_id?: string; task_id: string; status: string; validity: string; started_at: string; updated_at?: string; intent_context?: string }>>;
  completed?: boolean;
  past?: string[];
  current?: string[];
  reachable?: string[];
  ready?: string[];
  continue?: string[];
  blocked?: string[];
  stale?: string[];
  pruned?: string[];
  bypassed?: string[];
  nodes?: Record<string, {
    requires_approval: boolean;
    execution: string;
    validity: string;
    reachability: string;
    readiness: string;
    branch: string;
  }>;
}

export function workflowSnapshotSteps(sessionId: string, history: WorkflowRuntimeProjection['attempt_history']): WorkflowSessionStep[] | undefined {
  if (!history) return undefined;
  return Object.entries(history).flatMap(([stepId, attempts]) => stepId === '__end__' ? [] : attempts.map((attempt) => ({
    fencing_generation: attempt.fencing_generation, executor_host: attempt.executor_host, id: attempt.attempt_id ?? attempt.task_id, session_id: sessionId, step_id: stepId, task_id: attempt.task_id,
    attempt: attempt.attempt, status: attempt.status, terminal_code: attempt.terminal_code, validity: attempt.validity === "stale" ? "stale" as const : "effective" as const,
    created_at: attempt.started_at, updated_at: attempt.updated_at ?? attempt.started_at,
    intent_context: attempt.intent_context,
  })));
}

// UI tab/slot declaration from workflow.yaml.
export interface SlotDef {
  /** Hide internal outputs from ordinary users; omitted means visible. */
  user_visible?: boolean;
  id: string;
  label: string;
  type: "image" | "text" | "file";
  cardinality?: "single" | "list";
  /** Whether this list slot supports drag-reorder. */
  ordered?: boolean;
  /** The slot key used for the caption of this slot's items. */
  caption_key?: string;
  /** Maximum characters shown in the artifact summary injected into the AI prompt. */
  summary_max_chars?: number;
  /** Runtime widget configuration from ui.slots, hydrated when the workflow UI is loaded. */
  widget?: SlotWidgetConfig;
}

export interface SlotWidgetConfig {
  widgetType?: string;
  readOnly?: boolean;
  maxHeight?: number;
  collapsed?: boolean;
  itemLayout?: 'scroll' | 'grid';
  gridMaxCols?: number;
  itemWidth?: number;
  itemHeight?: number;
  [key: string]: unknown;
}

// composite_layout node types (recursive) — format C.
export interface CompositePanelNode {
  /** Leaf: single slot id. */
  slot?: string;
  /** Leaf: tab-switching area, each item is a slot id. Tab title is derived from slot label. */
  tabs?: string[];
  /** Container: split direction. */
  direction?: 'row' | 'column';
  children?: CompositePanelNode[];
  weight?: number;
}

// Legacy composite layout types kept for backward-compat parsing in buildColumns.
export type CompositeLayoutNode =
  | string
  | CompositeColumnNode
  | InnerTabsNode;

export interface CompositeColumnNode {
  slot?: string | InnerTabsNode;
  weight?: number;
}

export interface InnerTabsNode {
  tabs: CompositeLayoutNode[];
}

/** Declarative action rendered for a workflow tab. */
export interface WorkflowTabAction {
  id: string;
  type: 'export';
  provider: string;
  label?: string;
  /** Provider input names mapped to declared slot ids. */
  inputs: Record<string, string>;
  formats?: string[];
  /** Align mapped list slots by their shared sort_order. */
  alignment?: 'sort_order';
}

export interface TabDef {
  id: string;
  /** A separately titled result page may still track a step for progress. */
  label_source?: 'tab';
  /** Optional workflow step id represented by this tab. Falls back to id when omitted. */
  step_id?: string;
  /** Artifact producer scope. `selected` lets a composite join adjacent workflow steps. */
  slot_scope?: 'step' | 'selected';
  status_step_ids?: string[];
  /** Explain the route decision only when this tab is authoritatively skipped. */
  skip_reason?: string;
  label: string;
  layout?: 'grid' | 'list' | 'vertical' | 'composite' | 'horizontal';
  slots: SlotDef[];
  /** List layout: fold intermediate materials after the result is available. */
  generation_process?: { result_slot: string; slots: string[] };
  /** Composite layout tree (format C) or legacy array (will be normalised at runtime). */
  composite_layout?: CompositePanelNode | CompositeLayoutNode[];
  /** Composite mode: global tab-bar position. */
  composite_tab_position?: 'top' | 'bottom' | 'left' | 'right';
  /** Tabs in a group share page focus and reorder their lists atomically. */
  page_group?: string;
  /**
   * Generic composite display rules declared by the workflow.
   * WorkflowPanel must not special-case workflow IDs; it only executes these rules.
   */
  composite_behavior?: CompositeBehavior;
  /** Hide this tab once the named material has a selected revision. */
  hide_when_material?: string;
  /** Hide an unexecuted dependent tab when its prerequisite branch was skipped. */
  hide_when_step_skipped?: string;
  /** Defer this conditional tab until the named step has a persisted route decision. */
  show_after_route?: string;
  /** Explicitly enable or disable artifact downloads for this tab. */
  allow_download?: boolean;
  /** Actions are rendered through provider modules; the composite stays domain-neutral. */
  actions?: WorkflowTabAction[];
  /** Optional next step exposed after this tab completes; declared by the workflow package. */
  completed_continue_step?: string;
}

export function workflowTabAllowsDownload(
  tab: TabDef,
  index: number,
  total: number,
): boolean {
  return typeof tab.allow_download === 'boolean'
    ? tab.allow_download
    : index === total - 1;
}

/** Current execution facts, independent of whether a step produced visible artifacts. */
export function workflowStepWasExecuted(projection: WorkflowRuntimeProjection | undefined, id: string): boolean {
  const node = projection?.nodes?.[id];
  return node?.validity !== 'stale' && Boolean(projection?.past?.includes(id) || projection?.current?.includes(id)
    || (node?.execution && node.execution !== 'none'));
}

/**
 * Apply workflow-declared tab visibility without workflow-specific frontend logic.
 *
 * When readyMaterial is configured, conditional tabs stay hidden until that
 * material exists. This avoids flashing the complete graph while an initial
 * planning step is still deriving skip materials from the launch parameters.
 */
export function filterWorkflowTabs(
  tabs: TabDef[] = [],
  slots: SlotRevision[] = [],
  readyMaterial?: string,
  runtimeState?: Pick<WorkflowSession, 'steps' | 'projection'> | WorkflowRuntimeProjection,
  hideSkippedSteps = false,
  hideUnstartedSteps = false,
): TabDef[] {
  const present = new Set(
    slots.filter((slot) => slot.selected).map((slot) => slot.slot),
  );
  const visibilityReady = !readyMaterial || present.has(readyMaterial);
  const runtime = runtimeState && ('projection' in runtimeState || 'steps' in runtimeState
    ? runtimeState as Pick<WorkflowSession, 'steps' | 'projection'>
    : { projection: runtimeState as WorkflowRuntimeProjection });
  const projection = runtime?.projection;
  const skipped = new Set([...(projection?.pruned ?? []), ...(projection?.bypassed ?? [])]);
  const retained = new Set([...(projection?.past ?? []), ...(projection?.current ?? [])]);
  const wasExecuted = (id: string) => workflowStepWasExecuted(projection, id);
  const wasSkipped = (id: string) => {
    const node = projection?.nodes?.[id];
    return node ? ['pruned', 'bypassed'].includes(node.branch) : skipped.has(id);
  };
  const executionStarted = retained.size > 0 || Object.keys(projection?.nodes ?? {}).some(wasExecuted);
  return tabs.filter((tab) => {
    const steps = tab.status_step_ids?.length ? tab.status_step_ids : [tab.step_id || tab.id];
    if (tab.show_after_route && !projection?.decided_routes?.includes(tab.show_after_route)
        && !steps.some(wasExecuted)) return false;
    if (hideUnstartedSteps && executionStarted && !steps.some(wasExecuted)
        && !tab.slots.some((slot) => present.has(slot.id))) return false;
    // Branch exclusion is a runtime fact, not a package display preference.
    // Keep actual work/results visible; a future or blocked step is not skipped.
    if (steps.every(id => wasSkipped(id) && !wasExecuted(id))) return false;
    if (hideSkippedSteps) {
      if (projection?.completed && !steps.some(wasExecuted)
          && !tab.slots.some((slot) => present.has(slot.id))) return false;
      if (tab.hide_when_step_skipped && wasSkipped(tab.hide_when_step_skipped)
          && !steps.some(wasExecuted)) return false;
    }
    if (!tab.hide_when_material) return true;
    const stepIds = new Set([tab.step_id ?? tab.id, ...(tab.status_step_ids ?? [])]);
    const effective = (id: string) => {
      // The stale list includes historical attempts even after a valid retry.
      const validity = projection?.nodes?.[id]?.validity;
      if (validity) return validity !== 'stale';
      if (runtime?.steps?.some(step => step.step_id === id && step.validity !== 'stale')) return true;
      return !projection?.stale?.includes(id);
    };
    if (runtime?.steps?.some(step => step.validity !== 'stale' && effective(step.step_id) && stepIds.has(step.step_id))
      || [...(runtime?.projection?.current ?? []), ...(runtime?.projection?.past ?? [])]
        .some(id => effective(id) && stepIds.has(id))) return true;
    // The runtime evaluates the complete skip expression, including alternate
    // completion materials that a tab's single visibility marker cannot express.
    if ([...stepIds].every(id => runtime?.projection?.bypassed?.includes(id))) return false;
    if (!visibilityReady) return false;
    return !present.has(tab.hide_when_material);
  });
}

/** Mutually exclusive column group: keep the first preferred slot that has data. */
export interface CompositeMutuallyExclusiveGroup {
  slots: string[];
  /** Preference order when multiple group members have data. Defaults to `slots`. */
  prefer?: string[];
}

/**
 * Workflow-declared composite display behavior (UI schema).
 * - hide_empty_columns: drop columns with no matching revisions
 * - empty_column_scope: which revisions count as non-empty
 * - mutually_exclusive: among a group, show only one winner column
 */
export interface CompositeBehavior {
  hide_empty_columns?: boolean;
  empty_column_scope?: 'selected' | 'tab';
  /** Reuse a slot's sole revision on every composite page when no exact sort_order exists. */
  repeat_single_slots?: string[];
  mutually_exclusive?: CompositeMutuallyExclusiveGroup[];
}

export interface WorkflowUI {
  /** Step names from the pinned workflow declaration, independent of result tabs. */
  stepLabels?: Record<string, string>;
  /** Root slot metadata, including slots not referenced by a tab. */
  slotDefinitions?: SlotDef[];
  source_type?: string;
  default_panel_mode?: 'compact' | 'expanded';
  follow_mode?: { default?: 'following' | 'free' };
  extensions?: string[];
  group_downloads?: boolean;
  task_presentation?: { grouped?: boolean; hide_final_artifacts?: boolean; hidden_steps?: string[] };
  name?: string;
  tabs?: TabDef[];
  /** Defer tabs with hide_when_material until this planning material exists. */
  tab_visibility_ready_material?: string;
  /** Opt in to hiding tabs whose runtime steps were explicitly skipped. */
  hide_skipped_steps?: boolean;
  /** Show started steps and existing results once execution begins. */
  hide_unstarted_steps?: boolean;
  /** Global widget config keyed by slot id. */
  slots?: Record<string, Record<string, unknown>>;
}

export function workflowStageLabels(ui: WorkflowUI): Record<string, string> {
  const labels = { ...ui.stepLabels };
  for (const tab of ui.tabs ?? []) {
    const id = tab.step_id ?? tab.id;
    // Older pinned builtins can arrive without a source_type. Only an
    // identified custom workflow overrides the localized panel title.
    if (tab.label && (!ui.source_type || ui.source_type === 'builtin' || !labels[id])) labels[id] = tab.label;
  }
  return labels;
}

function restoreLegacyPptMaterialImages(ui: WorkflowUI, slotDefs: Map<string, SlotDef>): WorkflowUI {
  const images = slotDefs.get('material_images');
  const materials = ui.tabs?.find(tab => tab.id === 'materials' && tab.step_id === 'collect_materials');
  if (images?.user_visible !== false || images.type !== 'image' || images.cardinality !== 'list'
    || !Array.isArray(materials?.slots) || !materials.slots.some(slot => slot.id === 'material_summary')
    || materials.slots.some(slot => slot.id === images.id)) return ui;

  // Older pinned PPT definitions hid images that the material step already saved.
  const visibleImages = { ...images, user_visible: true };
  slotDefs.set(images.id, visibleImages);
  return {
    ...ui,
    slots: { ...ui.slots, [images.id]: { widgetType: 'image-gallery' } },
    tabs: ui.tabs?.map(tab => tab === materials ? { ...tab, slots: [...tab.slots, visibleImages] } : tab),
  };
}

/** Fill tab slot references with root slot metadata and widget configuration. */
export function hydrateWorkflowUI(raw: unknown, fallbackName?: string): WorkflowUI {
  if (!raw || typeof raw !== 'object') return {};
  const spec = raw as Record<string, unknown>;
  const rawUI = spec.ui;
  if (rawUI != null && (typeof rawUI !== 'object' || Array.isArray(rawUI))) {
    return typeof spec.source_type === 'string' ? { source_type: spec.source_type } : {};
  }

  let ui = typeof spec.source_type === 'string'
    ? { ...(rawUI ?? {}) as WorkflowUI, source_type: spec.source_type }
    : (rawUI ?? {}) as WorkflowUI;
  const custom = ui.source_type && ui.source_type !== 'builtin';
  if (Array.isArray(spec.steps)) {
    const labels = spec.steps.flatMap(step => {
      if (typeof step?.id !== 'string') return [];
      const label = typeof step.label === 'string' && step.label.trim() ? step.label : custom ? step.id : undefined;
      return label ? [[step.id, label]] : [];
    });
    if (labels.length) ui = { ...ui, stepLabels: Object.fromEntries(labels) };
  }
  if (custom && ui.stepLabels && Array.isArray(ui.tabs)) {
    const labels = ui.stepLabels;
    ui = { ...ui, tabs: ui.tabs.map(tab => {
      if (tab.label_source === 'tab' || tab.slot_scope === 'selected' || (tab.status_step_ids?.length ?? 0) > 1) return tab;
      const label = labels[tab.step_id ?? tab.id];
      return label && label !== tab.label ? { ...tab, label } : tab;
    }) };
  }
  const slotDefs = new Map<string, SlotDef>();
  if (Array.isArray(spec.slots)) {
    for (const value of spec.slots) {
      if (!value || typeof value !== 'object' || Array.isArray(value)) continue;
      const slot = value as SlotDef;
      if (typeof slot.id === 'string' && slot.id) slotDefs.set(slot.id, slot);
    }
  }

  if (spec.id === 'ppt-workflow' && spec.source_type === 'builtin' && Array.isArray(ui.tabs)) {
    ui = restoreLegacyPptMaterialImages(ui, slotDefs);
  }
  // Pinned paper packages already contain the full plan, but older UI settings hide its future stages.
  if (spec.id === 'paper-writing' && spec.source_type === 'builtin'
      && ui.hide_skipped_steps && ui.hide_unstarted_steps && Array.isArray(ui.tabs)) {
    ui = {
      ...ui,
      hide_unstarted_steps: false,
      tabs: ui.tabs.map(tab => tab.step_id === 'data_analysis' && !tab.hide_when_step_skipped
        ? { ...tab, hide_when_step_skipped: 'experiment' } : tab),
    };
  }

  const name = typeof spec.name === 'string' ? spec.name : fallbackName;
  const metadata = slotDefs.size ? { slotDefinitions: [...slotDefs.values()] } : {};
  if (!Array.isArray(ui.tabs)) {
    return name === undefined && !slotDefs.size ? ui : { ...ui, ...metadata, ...(name === undefined ? {} : { name }) };
  }
  const hasWidgetConfigs = Boolean(ui.slots && Object.keys(ui.slots).length > 0);
  if (slotDefs.size === 0 && !hasWidgetConfigs) {
    return name === undefined && !slotDefs.size ? ui : { ...ui, ...metadata, ...(name === undefined ? {} : { name }) };
  }
  return {
    ...ui,
    ...(name === undefined ? {} : { name }),
    ...metadata,
    tabs: ui.tabs.map((tab) => ({
      ...tab,
      slots: Array.isArray(tab.slots)
        ? tab.slots.map((slot) => {
          const widget = ui.slots?.[slot.id];
          return {
            ...slotDefs.get(slot.id),
            ...slot,
            ...(widget ? { widget } : {}),
          } as SlotDef;
        })
        : [],
    })),
  };
}

export interface VersionPublication {
  target_url: string;
  published_at: string;
}

export interface SlotVersionEntry {
  revision: number;
  draft_version?: number;
  /** User-visible version number. Writer working drafts are excluded from this sequence. */
  version?: number;
  change_source: "ai" | "human" | "provider_sync" | "writer_edit" | "writer_restore";
  created_at: string;
  selected: boolean;
  /** Whether this historical Writer revision was provider-confirmed. */
  provider_synced?: boolean;
  restored_from_version?: number;
  publications?: Record<string, VersionPublication>;
  feishu_publication?: VersionPublication;
  content_snapshot?: any;
}

interface WorkflowStore {
  // Latest session per conversation (any status, not just active).
  sessionByConversation: Record<string, WorkflowSession | null>;
  loadingByConversation: Record<string, boolean>;
  // Whether auto-advance is running (driver agent triggered next chat turn).
  // Keyed by conversation_id. True = input should be disabled.
  autoRunningByConversation: Record<string, boolean>;
  // Workflow UI definitions keyed by workflow, immutable revision and locale.
  workflowUIByWorkflow: Record<string, WorkflowUI>;
  // Incremented each time a session is dismissed, keyed by conversation_id.
  // DismissedWorkflowRestoreButton subscribes to this to re-fetch the dismissed list.
  dismissedRefreshTrigger: Record<string, number>;
  // Cached dismissed sessions per conversation. Survives component remounts.
  dismissedSessionsByConversation: Record<string, Array<{ session_id: string; workflow_id: string }>>;

  /** UI focus state keyed by conversation_id; held outside `sessionByConversation`
   *  so server refreshes don't overwrite the user's tab / sort_order focus. */
  focusedTabByConversation: Record<string, string | undefined>;
  focusedSortOrderByConversation: Record<string, number | undefined>;
  /** Canonical Event Stream projection shared by in-chat and standalone panels. */
  projectionBySession: Record<string, WorkflowProjectionState>;

  setSession: (conversationId: string, session: WorkflowSession | null) => void;
  updateSlot: (conversationId: string, slot: SlotRevision) => void;
  applySavedPptPage: (sessionId: string, stateVersion: number, changes: SlotRevision[]) => void;
  loadActiveSession: (
    conversationId: string,
    options?: { silentError?: boolean },
  ) => Promise<void>;
  refreshSlots: (conversationId: string, sessionId: string) => Promise<void>;
  patchSlot: (conversationId: string, sessionId: string, slotId: string, revision: number) => Promise<void>;
  syncSessionSearchConfig: (conversationId: string, sessionId: string, searchConfig: Record<string, unknown>) => Promise<void>;
  setAutoRunning: (conversationId: string, running: boolean) => void;
  fetchWorkflowUI: (workflowId: string, pinnedRevisionId?: string) => Promise<WorkflowUI>;
  bumpDismissedRefresh: (conversationId: string) => void;
  fetchDismissedSessions: (conversationId: string) => Promise<void>;
  // Phase 3: slot item management.
  deleteSlotItem: (sessionId: string, slotId: string, listIndex: number, orderVersion?: number) => Promise<void>;
  patchSlotItemValue: (
    sessionId: string,
    slotId: string,
    listIndex: number,
    value: any,
    contentType?: string,
    mode?: 'draft' | 'checkpoint',
    baseRevision?: number,
    baseDraftVersion?: number,
  ) => Promise<number | undefined>;
  reorderSlotItems: (sessionId: string, slotId: string, newSortOrderSeq: number[], version: number, linkedOrders?: { slot_id: string; order: number[]; version: number }[]) => Promise<void>;
  getSlotVersions: (sessionId: string, slotId: string, listIndex: number) => Promise<SlotVersionEntry[]>;
  rollbackSlotItem: (sessionId: string, slotId: string, listIndex: number, revision: number) => Promise<number | void>;
  createSlotItem: (sessionId: string, slotId: string, value: any, caption?: string, insertBefore?: number, contentType?: string) => Promise<void>;
  patchSlotCaption: (sessionId: string, slotId: string, listIndex: number, caption: string) => Promise<void>;
  // Track focused tab and sort_order for the AI. Held in sibling maps so the
  // value persists across `setSession()` refreshes that would otherwise wipe it.
  setFocusedTab: (conversationId: string, tabId: string) => void;
  setFocusedSortOrder: (conversationId: string, sortOrder: number | undefined) => void;
  applyWorkflowEvent: (conversationId: string, sessionId: string, event: WorkflowStreamEvent) => void;
  subscribeWorkflowSession: (conversationId: string, sessionId: string) => () => void;
  refreshOrdinarySession: (conversationId: string, sessionId: string) => Promise<void>;
}

const workflowStreams = new Map<string, { refs: number; subscription: WorkflowEventStreamSubscription }>();
const ordinaryLoads = new Map<string, Promise<void>>();
const ordinaryReloads = new Set<string>();
const workflowUILoads = new Map<string, Promise<WorkflowUI>>();

/** Share immutable definitions and concurrent reads; failed reads remain retryable. */
export function loadWorkflowUI(
  workflowId: string,
  pinnedRevisionId?: string,
  options: { language?: string; silentError?: boolean } = {},
): Promise<WorkflowUI> {
  const lang = options.language ?? i18n.language ?? '';
  const cacheKey = workflowUICacheKey(workflowId, pinnedRevisionId, lang);
  const cached = useWorkflowStore.getState().workflowUIByWorkflow[cacheKey];
  if (pinnedRevisionId && cached) return Promise.resolve(cached);
  const pending = workflowUILoads.get(cacheKey);
  if (pending) return pending;
  const request = WorkflowInfoApi().getWorkflow(workflowId, {
    params: pinnedRevisionId ? { revision_id: pinnedRevisionId } : undefined,
    headers: lang ? { 'Accept-Language': lang } : undefined,
    ...(options.silentError ? { silentError: true } : {}),
  }).then(res => {
    const ui = hydrateWorkflowUI(res?.data?.data ?? res?.data ?? {}, workflowId);
    useWorkflowStore.setState(state => ({ workflowUIByWorkflow: { ...state.workflowUIByWorkflow, [cacheKey]: ui } }));
    return ui;
  }).finally(() => { workflowUILoads.delete(cacheKey); });
  workflowUILoads.set(cacheKey, request);
  return request;
}

export const useWorkflowStore = create<WorkflowStore>()((set, get) => ({
  sessionByConversation: {},
  loadingByConversation: {},
  autoRunningByConversation: {},
  workflowUIByWorkflow: {},
  dismissedRefreshTrigger: {},
  dismissedSessionsByConversation: {},
  focusedTabByConversation: {},
  focusedSortOrderByConversation: {},
  projectionBySession: {},

  bumpDismissedRefresh: (conversationId) => {
    set((s) => ({
      dismissedRefreshTrigger: {
        ...s.dismissedRefreshTrigger,
        [conversationId]: (s.dismissedRefreshTrigger[conversationId] ?? 0) + 1,
      },
    }));
  },

  fetchDismissedSessions: async (conversationId) => {
    try {
      const resp = await WorkflowSessionApi().listDismissedSessions(conversationId);
      const sessions = (resp.data?.data?.sessions ?? []) as Array<{ session_id: string; workflow_id: string }>;
      set((s) => ({
        dismissedSessionsByConversation: {
          ...s.dismissedSessionsByConversation,
          [conversationId]: sessions,
        },
      }));
    } catch {
      // silently ignore — stale cache is fine
    }
  },

  setSession: (conversationId, session) => {
    set((state) => {
      const previous = state.sessionByConversation[conversationId];
      if (session && previous?.session_id === session.session_id
        && (session.state_version ?? 0) < (previous.state_version ?? 0)) return state;
      if (session && previous?.session_id === session.session_id && previous.ordinary_revision !== undefined
        && (session.ordinary_revision ?? -1) < previous.ordinary_revision) {
        session = { ...session, ordinary_tasks: previous.ordinary_tasks, ordinary_runs: previous.ordinary_runs,
          ordinary_revision: previous.ordinary_revision, ordinary_error: previous.ordinary_error,
          steps: attachOrdinarySteps(session.steps, previous.ordinary_tasks ?? []) };
      }
      if (session?.ordinary_tasks) {
        session = { ...session, steps: attachOrdinarySteps(session.steps, session.ordinary_tasks) };
      }
      const next: Partial<WorkflowStore> = {
        sessionByConversation: { ...state.sessionByConversation, [conversationId]: session },
      };
      // REST and SSE must advance the same cached projection. Otherwise the
      // next entity event can resurrect the graph from before the REST load.
      if (session?.projection && session.state_version !== undefined) {
        const cached = state.projectionBySession[session.session_id] ?? emptyWorkflowProjection();
        if (session.state_version >= cached.stateVersion) {
          next.projectionBySession = { ...state.projectionBySession, [session.session_id]: {
            ...cached, stateVersion: session.state_version,
            projection: { ...session.projection, status: session.status, current_step_id: session.current_step_id },
          } };
        }
      }
      if (session && session.status !== 'active') {
        if (state.autoRunningByConversation[conversationId]) {
          next.autoRunningByConversation = {
            ...state.autoRunningByConversation,
            [conversationId]: false,
          };
        }
      }
      return next;
    });
  },

  updateSlot: (conversationId, slot) => {
    set((state) => {
      const session = state.sessionByConversation[conversationId];
      if (!session) return state;
      const slots = session.slots ?? [];
      const idx = slots.findIndex(
        (s) => s.slot_id === slot.slot_id && (s.list_index ?? -1) === (slot.list_index ?? -1),
      );
      let nextSlots: SlotRevision[];
      if (idx >= 0) {
        nextSlots = slots.slice();
        nextSlots[idx] = slot;
      } else {
        nextSlots = [...slots, slot];
      }
      return {
        sessionByConversation: {
          ...state.sessionByConversation,
          [conversationId]: { ...session, slots: nextSlots },
        },
      };
    });
  },

  applySavedPptPage: (sessionId, stateVersion, changes) => {
    if (!changes.length) return;
    set(state => {
      const sessions = { ...state.sessionByConversation };
      let updated = false;
      for (const [key, session] of Object.entries(sessions)) {
        if (session?.session_id !== sessionId || (session.state_version ?? 0) > stateVersion) continue;
        const slots = session.slots?.map(slot => slot.selected
          ? changes.find(change => change.slot_id === slot.slot_id && change.list_index === slot.list_index) ?? slot
          : slot);
        sessions[key] = { ...session, slots, state_version: stateVersion };
        updated = true;
      }
      return updated ? { sessionByConversation: sessions } : state;
    });
  },

  loadActiveSession: async (conversationId, options) => {
    if (!conversationId) return;
    const activeLoad = _activeSessionLoads.get(conversationId);
    if (activeLoad) {
      const queuedOptions = _queuedActiveSessionLoads.get(conversationId);
      _queuedActiveSessionLoads.set(conversationId, {
        silentError: queuedOptions
          ? Boolean(queuedOptions.silentError && options?.silentError)
          : options?.silentError,
      });
      await activeLoad;
      return;
    }

    const load = (async () => {
      set((s) => ({
        loadingByConversation: { ...s.loadingByConversation, [conversationId]: true },
      }));
      const startSession = get().sessionByConversation[conversationId];
      const startCursor = startSession ? get().projectionBySession[startSession.session_id]?.cursor ?? 0 : 0;
      try {
        const requestOptions = options?.silentError
          ? ({ silentError: true } as never)
          : undefined;
        const res = await WorkflowSessionApi().getLatestSession(
          conversationId,
          requestOptions,
        );
        const session: WorkflowSession | null = res?.data?.data?.session ?? null;
        // The pinned UI definition does not depend on the runtime projection.
        // Warm its shared cache while reading runtime state, rather than making
        // the panel start another serial request after this load completes.
        if (session?.workflow_id) void get().fetchWorkflowUI(session.workflow_id, session.pinned_revision_id);
        // Runtime controls and rollback candidates come from Go's projection.
        // Steps are attempt history only; they never define Past/Ready locally.
        if (session?.session_id) {
          try {
            const loadedVersion = session.state_version ?? 0;
            const projectionRes = await WorkflowSessionApi().getProjection(
              session.session_id, { silentError: true } as never,
            );
            const snapshot = projectionRes?.data?.data ?? {};
            session.state_version = snapshot.state_version;
            session.projection = { ...snapshot.projection, display: snapshot.display, status: snapshot.status,
              current_step_id: snapshot.current_step_id, attempt_history: snapshot.attempt_history, artifact_previews: snapshot.artifact_previews };
            session.steps = workflowSnapshotSteps(session.session_id, snapshot.attempt_history) ?? [];
            session.current_step_id = snapshot.current_step_id ?? session.current_step_id;
            session.status = reconcileWorkflowSessionStatus(snapshot.status ?? session.status, session.projection);
            // Publication may commit between the session and projection reads.
            // Fetch slots after that commit instead of pairing new success with old content.
            if ((snapshot.state_version ?? 0) > loadedVersion) {
              const result = await WorkflowSessionApi().getSlots(session.session_id);
              session.slots = result?.data?.data?.slots ?? session.slots;
            }
          } catch (error) {
            const cached = get().sessionByConversation[conversationId];
            session.steps = cached?.session_id === session.session_id ? cached.steps : [];
            session.projection = cached?.session_id === session.session_id ? cached.projection : {};
            if (cached?.session_id === session.session_id) session.status = cached.status;
            const errorCode = extractErrorCode(error);
            if (errorCode === "WORKFLOW_DEFINITION_CHANGED") {
              session.runtime_error_code = errorCode;
              session.runtime_error_message = getLocalizedErrorMessage(error);
            }
          }
        }
        const streamed = session ? get().projectionBySession[session.session_id] : undefined;
        if (!streamed || streamed.cursor <= startCursor || (session?.state_version ?? 0) > streamed.stateVersion) {
          get().setSession(conversationId, session);
          if (session) await get().refreshOrdinarySession(conversationId, session.session_id);
        } else {
          _queuedActiveSessionLoads.set(conversationId, { silentError: true });
        }
        // Also refresh dismissed sessions so the restore button appears immediately on load.
        get().fetchDismissedSessions(conversationId);
      } catch {
        // ignore
      } finally {
        set((s) => ({
          loadingByConversation: { ...s.loadingByConversation, [conversationId]: false },
        }));
      }
    })();

    _activeSessionLoads.set(conversationId, load);
    try {
      await load;
    } finally {
      if (_activeSessionLoads.get(conversationId) === load) {
        _activeSessionLoads.delete(conversationId);
      }
      const queuedOptions = _queuedActiveSessionLoads.get(conversationId);
      if (queuedOptions) {
        _queuedActiveSessionLoads.delete(conversationId);
        await get().loadActiveSession(conversationId, queuedOptions);
      }
    }
  },

  refreshSlots: async (conversationId, sessionId) => {
    try {
      const version = get().sessionByConversation[conversationId]?.state_version ?? 0;
      const res = await WorkflowSessionApi().getSlots(sessionId);
      const slots: SlotRevision[] = res?.data?.data?.slots ?? [];
      const current = get().sessionByConversation[conversationId];
      if (current?.session_id === sessionId && (current.state_version ?? 0) > version) {
        await get().loadActiveSession(conversationId, { silentError: true });
        return;
      }
      set((state) => {
        const session = state.sessionByConversation[conversationId];
        if (!session || session.session_id !== sessionId) return state;
        return {
          sessionByConversation: {
            ...state.sessionByConversation,
            [conversationId]: { ...session, slots },
          },
        };
      });
    } catch {
      // ignore
    }
  },

  patchSlot: async (conversationId, sessionId, slotId, revision) => {
    try {
      await WorkflowSessionApi().patchSlot(sessionId, slotId, revision);
      get().refreshSlots(conversationId, sessionId);
    } catch {
      // ignore
    }
  },

  syncSessionSearchConfig: async (_conversationId, sessionId, searchConfig) => {
    try {
      await WorkflowSessionApi().syncSessionSearchConfig(sessionId, searchConfig);
    } catch {
      // ignore
    }
  },

  setAutoRunning: (conversationId, running) => {
    set((state) => {
      const status = state.sessionByConversation[conversationId]?.status;
      const effective = running && !['completed', 'failed', 'stopped'].includes(status ?? '');
      return { autoRunningByConversation: { ...state.autoRunningByConversation, [conversationId]: effective } };
    });
  },

  fetchWorkflowUI: async (workflowId, pinnedRevisionId) => {
    try {
      return await loadWorkflowUI(workflowId, pinnedRevisionId);
    } catch {
      return {};
    }
  },

  deleteSlotItem: async (sessionId, slotId, listIndex, orderVersion) => {
    await WorkflowSessionApi().deleteSlotItem(sessionId, slotId, listIndex, orderVersion);
  },

  patchSlotItemValue: async (
    sessionId, slotId, listIndex, value, contentType, mode, baseRevision, baseDraftVersion,
  ) => {
    const res = await WorkflowSessionApi().patchSlotItem(
      sessionId, slotId, listIndex, value, contentType, mode, baseRevision, baseDraftVersion,
    );
    const revision = res?.data?.data?.revision;
    const draftVersion = res?.data?.data?.draft_version;
    if (typeof revision === 'number' && typeof draftVersion === 'number') {
      set((state) => {
        let changed = false;
        const sessions = { ...state.sessionByConversation };
        Object.entries(sessions).forEach(([conversationId, session]) => {
          if (!session || session.session_id !== sessionId) return;
          let sessionChanged = false;
          const slots = (session.slots ?? []).map((slot) => {
            if (
              slot.slot_id !== slotId
              || (slot.list_index ?? -1) !== listIndex
            ) return slot;
            changed = true;
            sessionChanged = true;
            return { ...slot, revision, draft_version: draftVersion };
          });
          if (sessionChanged) sessions[conversationId] = { ...session, slots };
        });
        return changed ? { sessionByConversation: sessions } : state;
      });
    }
    return typeof revision === 'number' ? revision : undefined;
  },

  reorderSlotItems: async (sessionId, slotId, newSortOrderSeq, version, linkedOrders) => {
    await WorkflowSessionApi().reorderSlotItems(sessionId, slotId, newSortOrderSeq, version, undefined, linkedOrders);
  },

  getSlotVersions: async (sessionId, slotId, listIndex) => {
    const res = await WorkflowSessionApi().getSlotItemVersions(sessionId, slotId, listIndex);
    return res?.data?.data?.versions ?? [];
  },

  rollbackSlotItem: async (sessionId, slotId, listIndex, revision) => {
    const response = await WorkflowSessionApi().rollbackSlotItem(sessionId, slotId, listIndex, revision);
    return response?.data?.data?.revision;
  },

  createSlotItem: async (sessionId, slotId, value, caption, insertBefore, contentType) => {
    await WorkflowSessionApi().createSlotItem(sessionId, slotId, value, caption, insertBefore, contentType);
  },

  patchSlotCaption: async (sessionId, slotId, listIndex, caption) => {
    await WorkflowSessionApi().patchSlotCaption(sessionId, slotId, listIndex, caption);
  },

  setFocusedTab: (conversationId, tabId) => {
    set((state) => {
      // Write to the sibling map; mirror onto the session as a fallback so
      // legacy readers (chatLayout request assembly) still see the value.
      const nextFocusedMap = {
        ...state.focusedTabByConversation,
        [conversationId]: tabId,
      };
      const session = state.sessionByConversation[conversationId];
      const nextSessionMap = session
        ? {
            ...state.sessionByConversation,
            [conversationId]: { ...session, focusedTab: tabId },
          }
        : state.sessionByConversation;
      return {
        focusedTabByConversation: nextFocusedMap,
        sessionByConversation: nextSessionMap,
      };
    });
  },

  setFocusedSortOrder: (conversationId, sortOrder) => {
    set((state) => {
      const nextFocusedMap = {
        ...state.focusedSortOrderByConversation,
        [conversationId]: sortOrder,
      };
      const session = state.sessionByConversation[conversationId];
      const nextSessionMap = session
        ? {
            ...state.sessionByConversation,
            [conversationId]: { ...session, focusedSortOrder: sortOrder },
          }
        : state.sessionByConversation;
      return {
        focusedSortOrderByConversation: nextFocusedMap,
        sessionByConversation: nextSessionMap,
      };
    });
  },

  applyWorkflowEvent: (conversationId, sessionId, event) => {
    if (event.type === 'ordinary.task_changed' || event.type === 'attempt.public_display') {
      // These additive notifications invalidate public data only. The graph
      // reducer deliberately rejects unknown control events.
      set(state => {
        const previous = state.projectionBySession[sessionId] ?? emptyWorkflowProjection();
        if (event.cursor <= previous.cursor) return state;
        return { projectionBySession: { ...state.projectionBySession,
          [sessionId]: { ...previous, cursor: event.cursor } } };
      });
      void get().refreshOrdinarySession(conversationId, sessionId);
      return;
    }
    set((state) => {
      const previous = state.projectionBySession[sessionId] ?? emptyWorkflowProjection();
      const projectionState = reduceWorkflowEvent(previous, event);
      const session = state.sessionByConversation[conversationId];
      if (!session || session.session_id !== sessionId) {
        return { projectionBySession: { ...state.projectionBySession, [sessionId]: projectionState } };
      }
      if (event.type === 'artifact.preview' && !projectionState.resyncRequired) {
        return { projectionBySession: { ...state.projectionBySession, [sessionId]: projectionState },
          sessionByConversation: { ...state.sessionByConversation, [conversationId]: { ...session,
            projection: { ...session.projection, artifact_previews: projectionState.projection.artifact_previews as WorkflowRuntimeProjection['artifact_previews'] } } } };
      }
      const projection = projectionState.projection as WorkflowRuntimeProjection & { status?: string };
      if (projectionState === previous || projectionState.resyncRequired
        || projectionState.stateVersion < (session.state_version ?? 0)) {
        return { projectionBySession: { ...state.projectionBySession, [sessionId]: projectionState } };
      }
      const reconciledStatus = reconcileWorkflowSessionStatus(session.status, projection);
      const steps = attachOrdinarySteps(workflowSnapshotSteps(sessionId, projection.attempt_history) ?? session.steps, session.ordinary_tasks ?? []);
      return {
        projectionBySession: { ...state.projectionBySession, [sessionId]: projectionState },
        ...(reconciledStatus !== 'active' ? {
          autoRunningByConversation: { ...state.autoRunningByConversation, [conversationId]: false },
        } : {}),
        sessionByConversation: {
          ...state.sessionByConversation,
          [conversationId]: { ...session, status: reconciledStatus, projection, steps,
            state_version: projectionState.stateVersion,
            current_step_id: projection.current_step_id ?? session.current_step_id },
        },
      };
    });
    if (event.type === 'artifact.preview') return;
    const projectionState = get().projectionBySession[sessionId];
    if (projectionState?.resyncRequired) {
      // Closing and reconnecting without Last-Event-ID asks the server for a fresh snapshot.
      workflowStreams.get(sessionId)?.subscription.resync();
    }
    if (['attempt.patch', 'step.patch', 'workflow.patch', 'workflow.snapshot', 'workflow.waiting',
      'workflow.completed', 'artifact.upsert', 'artifact.stale'].includes(event.type)) {
      void get().loadActiveSession(conversationId, { silentError: true });
    }
    void get().refreshOrdinarySession(conversationId, sessionId);
  },

  refreshOrdinarySession: async (conversationId, sessionId) => {
    const running = ordinaryLoads.get(sessionId);
    if (running) { ordinaryReloads.add(sessionId); await running; return; }
    const load = (async () => {
      try {
        const response = await WorkflowSessionApi().getProjection(sessionId, { params: { view: 'ordinary' }, silentError: true } as never);
        const snapshot = response?.data?.data as OrdinaryWorkflowSnapshot;
        set(state => {
          const session = state.sessionByConversation[conversationId];
          if (!session || session.session_id !== sessionId) return state;
          const next = applyOrdinaryWorkflowSnapshot(session, snapshot);
          if (next === session) return state;
          return { sessionByConversation: { ...state.sessionByConversation, [conversationId]: next } };
        });
      } catch {
        set(state => {
          const session = state.sessionByConversation[conversationId];
          return session?.session_id === sessionId
            ? { sessionByConversation: { ...state.sessionByConversation, [conversationId]: { ...session, ordinary_error: true } } }
            : state;
        });
      }
    })();
    ordinaryLoads.set(sessionId, load);
    try { await load; } finally {
      ordinaryLoads.delete(sessionId);
      if (ordinaryReloads.delete(sessionId) && get().sessionByConversation[conversationId]?.session_id === sessionId) {
        await get().refreshOrdinarySession(conversationId, sessionId);
      }
    }
  },

  subscribeWorkflowSession: (conversationId, sessionId) => {
    const existing = workflowStreams.get(sessionId);
    if (existing) {
      existing.refs += 1;
    } else {
      const current = get().projectionBySession[sessionId] ?? emptyWorkflowProjection();
      const subscription = subscribeWorkflowEventStream(
        sessionId,
        current.resyncRequired ? 0 : current.cursor,
        (event) => get().applyWorkflowEvent(conversationId, sessionId, event),
        () => set((state) => ({
          projectionBySession: {
            ...state.projectionBySession,
            [sessionId]: markWorkflowResyncRequired(state.projectionBySession[sessionId] ?? emptyWorkflowProjection()),
          },
        })),
        { additionalEvents: ['ordinary.task_changed', 'attempt.public_display'] },
      );
      workflowStreams.set(sessionId, { refs: 1, subscription });
    }
    return () => {
      const current = workflowStreams.get(sessionId);
      if (!current) return;
      current.refs -= 1;
      if (current.refs <= 0) {
        current.subscription.close();
        workflowStreams.delete(sessionId);
      }
    };
  },
}));
