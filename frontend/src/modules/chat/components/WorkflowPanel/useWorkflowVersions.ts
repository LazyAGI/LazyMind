import { useCallback, useEffect, useRef, useState } from 'react';
import { getAdaptiveVersions, setAdaptiveEnabled } from '@/modules/workflow/workflowAdaptiveApi';
import { WORKFLOW_GRAPH_REFRESH_EVENT } from '@/components/StateGraphModal';
import { getLocalizedErrorMessage } from '@/components/request';
import type { WorkflowConversationVersions } from './workflowVersionTypes';

export function useWorkflowVersions(sessionId?: string, stateVersion?: number) {
  const [result, setResult] = useState<{ sessionId: string; state?: WorkflowConversationVersions; error?: string }>({ sessionId: '' });
  const request = useRef(0);
  const currentSession = useRef(sessionId);
  currentSession.current = sessionId;
  const refresh = useCallback(async () => {
    if (!sessionId) return;
    const sequence = ++request.current;
    try {
      const state = await getAdaptiveVersions(sessionId);
      if (sequence === request.current && currentSession.current === sessionId) setResult({ sessionId, state });
    } catch (error) {
      if (sequence === request.current && currentSession.current === sessionId) setResult(previous => ({
        sessionId, state: previous.sessionId === sessionId ? previous.state : undefined,
        error: getLocalizedErrorMessage(error),
      }));
    }
  }, [sessionId]);
  useEffect(() => { void refresh(); }, [refresh, stateVersion]);
  useEffect(() => {
    const update = () => { void refresh(); };
    window.addEventListener('focus', update);
    window.addEventListener(WORKFLOW_GRAPH_REFRESH_EVENT, update);
    const channel = typeof BroadcastChannel === 'undefined' ? undefined : new BroadcastChannel('workflow-versions');
    if (channel) channel.onmessage = event => { if (event.data === sessionId) update(); };
    return () => {
      ++request.current;
      window.removeEventListener('focus', update);
      window.removeEventListener(WORKFLOW_GRAPH_REFRESH_EVENT, update);
      channel?.close();
    };
  }, [refresh, sessionId]);
  const setEnabled = useCallback(async (enabled: boolean) => {
    if (!sessionId) return;
    ++request.current;
    const state = await setAdaptiveEnabled(sessionId, enabled);
    if (currentSession.current === sessionId) { ++request.current; setResult({ sessionId, state }); }
  }, [sessionId]);
  const own = result.sessionId === sessionId ? result : undefined;
  return { state: own?.state, error: own?.error, loading: !own?.state && !own?.error, refresh, setEnabled };
}
