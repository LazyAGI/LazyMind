/**
 * StateGraphModal — Modal container for the workflow workflow StateGraph.
 *
 * - Fetches Go's authoritative session projection on open.
 * - When liveRefresh=true, listens for workflow state-change events dispatched
 *   by the task-center SSE handler and re-fetches on each relevant event.
 * - Dagre layout is cached; only node statuses are replaced on refresh.
 */
import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Modal, Spin } from 'antd';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { axiosInstance, BASE_URL } from '@/components/request';
import { localizeErrorCode } from '@/components/request';
import StateGraphView, { type StateGraphData } from './StateGraphView';
import { workflowTaskDisplayStatus } from '@/modules/chat/utils/workflowTaskStatus';
import { workflowNodeStatus } from '@/modules/chat/components/WorkflowPanel/workflowStepStatus';
import { loadWorkflowUI, workflowStageLabels } from '@/modules/chat/store/workflowPanel';
import './index.scss';

export const WORKFLOW_GRAPH_REFRESH_EVENT = 'workflow:graph:refresh';

/** Dispatch this event from the SSE handler to trigger a live graph refresh. */
export function dispatchGraphRefresh(conversationId: string) {
  window.dispatchEvent(
    new CustomEvent(WORKFLOW_GRAPH_REFRESH_EVENT, { detail: { conversationId } }),
  );
}

export interface StateGraphModalProps {
  open: boolean;
  inline?: boolean;
  stepLabels?: Record<string, string>;
  onClose: () => void;
  sessionId: string;
  workflowId: string;
  liveRefresh?: boolean;
  conversationId?: string;
  fallbackSteps?: { step_id: string; status: string }[];
}

const coreApiBase = `${BASE_URL}/api/core`;
const EMPTY_FALLBACK_STEPS: { step_id: string; status: string }[] = [];

type ProjectionEnvelope = {
  display?: import('@/modules/chat/store/workflowStatus').WorkflowDisplayState;
  projection: {
    past?: string[]; current?: string[]; ready?: string[]; blocked?: string[];
    stale?: string[]; pruned?: string[]; bypassed?: string[];
    nodes?: Record<string, {
      execution: string; readiness: string; branch: string; validity?: string;
      evaluation?: { missing_groups?: string[][] };
    }>;
    edges?: { from: string; to: string; state: string; when?: string }[];
    completed?: boolean;
  };
  graph: {
    static_order?: string[];
    nodes?: Record<string, { id: string; label?: string }>;
  };
  attempt_history?: Record<string, {
    attempt: number; status: string; terminal_code?: string; validity?: string; duration_sec: number; artifact_count: number; started_at: string;
  }[]>;
};

function projectionToGraph(raw: ProjectionEnvelope, t: TFunction, stepLabels?: Record<string, string>): StateGraphData {
  const projection = raw.projection ?? {};
  const graphNodes = raw.graph?.nodes ?? {};
  const order = raw.graph?.static_order ?? Object.keys(graphNodes);
  const nodes = [
    { id: '__start__', label: '__start__', step_index: 0, status: 'succeeded', is_current: false },
    ...order.filter((id) => id !== '__start__' && id !== '__end__').map((id, index) => {
      const state = projection.nodes?.[id];
      let status = workflowNodeStatus(state, raw.display, id);
      const hasEffectiveAttempt = state && state.execution !== 'none' && state.validity !== 'stale';
      const statusNotes: string[] = [];
      if (status === 'pending' && !hasEffectiveAttempt) {
        if (state?.validity === 'stale') {
          statusNotes.push(t('chat.workflowGraph.staleNote'));
        } else if (state?.readiness === 'ready') {
          statusNotes.push(t('chat.workflowGraph.readyNote'));
        }
        if (state?.readiness === 'blocked') {
          const missingInputs = [...new Set((state.evaluation?.missing_groups ?? []).flat())];
          statusNotes.push(missingInputs.length
            ? t('chat.workflowGraph.blockedInputsNote', { inputs: missingInputs.join(t('chat.workflowGraph.inputSeparator')) })
            : t('chat.workflowGraph.blockedNote'));
        }
      }
      const attempts = raw.attempt_history?.[id] ?? [];
      const latestAttempt = Math.max(0, ...attempts.filter(attempt => attempt.validity !== 'stale').map(attempt => attempt.attempt));
      status = workflowTaskDisplayStatus(status, raw.display?.status,
        attempts.find(attempt => attempt.validity !== 'stale' && attempt.attempt === latestAttempt)?.terminal_code);
      return {
        id,
        label: stepLabels?.[id] || graphNodes[id]?.label || id,
        step_index: index + 1,
        status,
        status_notes: statusNotes,
        is_current: status === 'waiting_input' || (projection.current ?? []).includes(id),
        step_attempts: attempts.map(attempt => ({ ...attempt, status: workflowTaskDisplayStatus(attempt.status,
          attempt.validity !== 'stale' && attempt.attempt === latestAttempt && status === 'paused' ? 'paused' : undefined, attempt.terminal_code) })),
      };
    }),
    { id: '__end__', label: '__end__', step_index: order.length + 1, status: projection.completed ? 'succeeded' : 'pending', is_current: false },
  ];
  const edges = (projection.edges ?? []).map((edge) => ({
    from: edge.from,
    to: edge.to,
    condition: edge.when ?? '',
    edge_type: edge.state === 'active'
      ? ((projection.past ?? []).includes(edge.to) || edge.to === '__end__' ? 'executed' : 'current_direct')
      : edge.state === 'pruned' ? 'pruned'
      : edge.state === 'bypassed' ? 'bypassed'
      : 'inactive',
  } as const));
  return { nodes, edges, initial: '__start__' };
}

function fallbackStepsToGraph(steps: { step_id: string; status: string }[], stepLabels?: Record<string, string>): StateGraphData {
  const nodes: StateGraphData['nodes'] = [
    { id: '__start__', label: '__start__', step_index: 0, status: 'succeeded', is_current: false },
    ...steps.map((step, index) => ({
      id: `fallback-${index}`,
      label: stepLabels?.[step.step_id] || step.step_id || `Step ${index + 1}`,
      step_index: index + 1,
      status: step.status || 'pending',
      is_current: step.status === 'running',
    })),
    { id: '__end__', label: '__end__', step_index: steps.length + 1, status: steps.every((step) => ['completed', 'succeeded'].includes(step.status)) ? 'succeeded' : 'pending', is_current: false },
  ];
  return {
    nodes,
    edges: nodes.slice(0, -1).map((node, index) => ({
      from: node.id,
      to: nodes[index + 1].id,
      condition: '',
      edge_type: ['completed', 'succeeded'].includes(nodes[index + 1].status) ? 'executed' : 'inactive',
    })),
    initial: '__start__',
  };
}

export default function StateGraphModal({
  open,
  inline = false,
  stepLabels,
  onClose,
  sessionId,
  liveRefresh = false,
  conversationId,
  fallbackSteps = EMPTY_FALLBACK_STEPS,
}: StateGraphModalProps) {
  const { t, i18n } = useTranslation();
  const [data, setData] = useState<StateGraphData | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [labelError, setLabelError] = useState(false);
  // Keep a cached layout anchor so dagre only re-runs when topology changes.
  const cachedDataRef = useRef<StateGraphData | null>(null);

  const fetchGraph = useCallback(async () => {
    if (!sessionId) return;
    setLoading((prev) => !prev ? true : prev);
    try {
      const resp = await axiosInstance.get(
        `${coreApiBase}/workflow-sessions/${encodeURIComponent(sessionId)}/projection`,
        { silentError: true } as never,
      );
      // ReplyOK wraps the payload as { code, message, data: {...} }.
      let labels = stepLabels;
      setLabelError(false);
      if (!labels) {
        try {
          const detail = await axiosInstance.get(`${coreApiBase}/workflow-sessions/${encodeURIComponent(sessionId)}`, { silentError: true } as never);
          const session = (detail.data?.data ?? detail.data).session;
          const ui = await loadWorkflowUI(session.workflow_id, session.pinned_revision_id, { language: i18n.language, silentError: true });
          labels = workflowStageLabels(ui);
        } catch {
          // Names enrich the authoritative graph; their failure must not replace it.
          setLabelError(true);
        }
      }
      const incoming = projectionToGraph(resp.data?.data ?? resp.data, t, labels);
      // Merge: preserve topology reference if node/edge IDs haven't changed,
      // so StateGraphView's useMemo layout cache stays valid.
      if (cachedDataRef.current) {
        const prevIds = cachedDataRef.current.nodes.map((n) => n.id).join(',');
        const nextIds = incoming.nodes.map((n) => n.id).join(',');
        const prevEdges = cachedDataRef.current.edges.map((e) => `${e.from}-${e.to}`).join(',');
        const nextEdges = incoming.edges.map((e) => `${e.from}-${e.to}`).join(',');
        if (prevIds === nextIds && prevEdges === nextEdges) {
          // Same topology — only replace node status fields, keep array identity for layout.
          const updatedNodes = cachedDataRef.current.nodes.map((n) => {
            const updated = incoming.nodes.find((u) => u.id === n.id);
            return updated ?? n;
          });
          const merged: StateGraphData = {
            ...incoming,
            nodes: updatedNodes,
          };
          cachedDataRef.current = merged;
          setData(merged);
          setError(null);
          setLoading(false);
          return;
        }
      }
      cachedDataRef.current = incoming;
      setData(incoming);
      setError(null);
    } catch {
      if (fallbackSteps.length > 0) {
        const fallback = fallbackStepsToGraph(fallbackSteps, stepLabels);
        cachedDataRef.current = fallback;
        setData(fallback);
        setError(null);
      } else {
        setError(localizeErrorCode('2000509'));
      }
    } finally {
      setLoading(false);
    }
  }, [fallbackSteps, sessionId, t, stepLabels, i18n.language]);

  // Fetch on open.
  useEffect(() => {
    if (open && sessionId) {
      void fetchGraph();
    } else if (!open) {
      // Reset on close so next open shows fresh state.
      setData(null);
      cachedDataRef.current = null;
      setError(null);
      setLabelError(false);
    }
  }, [open, sessionId, fetchGraph]);

  // Live refresh — listen for graph refresh events dispatched by SSE handler.
  useEffect(() => {
    if (!open || !liveRefresh || !conversationId) return;
    function handler(e: Event) {
      const detail = (e as CustomEvent<{ conversationId: string }>).detail;
      if (!detail || detail.conversationId !== conversationId) return;
      void fetchGraph();
    }
    window.addEventListener(WORKFLOW_GRAPH_REFRESH_EVENT, handler);
    return () => window.removeEventListener(WORKFLOW_GRAPH_REFRESH_EVENT, handler);
  }, [open, liveRefresh, conversationId, fetchGraph]);

  // Compute Modal width based on node count: more nodes → wider modal.
  const modalWidth = (() => {
    if (!data) return 900;
    const nonTerminal = (data.nodes ?? []).filter((n) => n.id !== '__start__' && n.id !== '__end__').length;
    // Each node is ~148px wide + ~42px gap; clamp between 700 and min(1200, viewport*0.9).
    const estimated = 88 + nonTerminal * (148 + 42) + 88;
    return Math.min(1200, Math.max(700, estimated));
  })();

  const content = (
    <div className='state-graph-modal__content'>
        {loading && !data && (
          <div className='state-graph-modal__loading'>
            <Spin tip={t('common.loading')} />
          </div>
        )}
        {error && !data && (
          <div className='state-graph-modal__error'>{error}</div>
        )}
        {data && labelError && <Alert type='warning' showIcon message={t('chat.workflowGraph.labelsUnavailable')} />}
        {data && <StateGraphView data={data} />}
      </div>
  );
  if (inline) return open ? content : null;
  return (
    <Modal open={open} onCancel={onClose} footer={null} title={t('chat.workflowGraph.title')}
      width={modalWidth} style={{ top: 40 }} className='state-graph-modal' destroyOnClose>
      {content}
    </Modal>
  );
}
