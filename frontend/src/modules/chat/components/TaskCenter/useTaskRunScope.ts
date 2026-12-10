import { useMemo } from 'react';
import { useTaskCenterStore, type SubAgentTask } from '../../store/taskCenter';
import type { WorkflowSession, WorkflowSessionStep } from '../../store/workflowPanel';
import type { OrdinaryRunView } from '../../types/ordinaryTask';
import { mergeRun } from '../../utils/ordinaryTaskState';

export function useTaskRunScope(
  sessionId: string,
  tasks: SubAgentTask[],
  workflowSession: WorkflowSession | null | undefined,
  workflowSteps?: WorkflowSessionStep[],
) {
  const runs = useTaskCenterStore(s => s.runsByConversation?.[sessionId]);
  const currentRun = useMemo(() => {
    const candidates = [...(runs ?? []), ...(workflowSession?.ordinary_runs ?? [])];
    const byRun = new Map<string, OrdinaryRunView>();
    for (const run of candidates) byRun.set(run.run_id, mergeRun(byRun.get(run.run_id), run));
    const latest = [...byRun.values()].filter(run => run.timing).sort((a, b) =>
      Date.parse(b.timing!.requested_at) - Date.parse(a.timing!.requested_at))[0];
    // A continuation/approval Chat round does not own the Workflow clock.
    // After the Workflow ends, new ordinary tasks can own the panel again.
    const workflowFinished = ['completed', 'failed'].includes(workflowSession?.projection?.display?.status ?? '');
    const hasNewChatTasks = latest && workflowFinished && tasks.some(task => task.agent_type !== 'workflow_step'
      && (task.ordinary?.run_id === latest.run_id || task.trigger_history_id === latest.run_id));
    return workflowSession && !hasNewChatTasks ? byRun.get(workflowSession.session_id) : latest;
  }, [runs, tasks, workflowSession]);
  const runTasks = useMemo(() => {
    if (!currentRun) return tasks;
    const runId = currentRun.run_id;
    const stepTaskIds = new Set(workflowSteps?.filter(step => step.session_id === runId).map(step => step.task_id));
    return tasks.filter(task => task.ordinary?.run_id === runId || task.ordinary?.session_id === runId
      || task.trigger_history_id === runId || stepTaskIds.has(task.task_id));
  }, [tasks, currentRun, workflowSteps]);
  const runSteps = currentRun && workflowSession?.session_id !== currentRun.run_id ? undefined : workflowSteps;
  return { runs, currentRun, runTasks, runSteps };
}
