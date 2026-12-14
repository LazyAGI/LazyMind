import type { TabDef, WorkflowSession } from '@/modules/chat/store/workflowPanel';
import { resolvePendingApprovalStep } from './workflowApproval';

export type WorkflowContinueAction = { kind: 'approval' | 'resume' | 'completed' | 'regenerate' | 'continue' | 'advance'; stepId: string };

/** Waiting alone is not a checkpoint: automatic dispatch also passes through it. */
export function resolveWorkflowContinueAction(
  session: Pick<WorkflowSession, 'status' | 'current_step_id' | 'steps' | 'projection'>,
  displayStatus: string,
  activeTab?: TabDef,
  externalStepId?: string,
): WorkflowContinueAction | undefined {
  if (externalStepId && session.projection?.display?.reason !== 'inputs_changed'
    && (displayStatus === 'active' || displayStatus === 'waiting')) {
    return { kind: 'advance', stepId: externalStepId };
  }
  if (displayStatus === 'active' || displayStatus === 'waiting_input') return undefined;
  const completedStep = resolveCompletedContinueStep(session, activeTab);
  if (completedStep) return { kind: 'completed', stepId: completedStep };
  const approvalStep = resolvePendingApprovalStep(session, displayStatus);
  if (approvalStep) return { kind: 'approval', stepId: approvalStep };
  const nodes = session.projection?.nodes ?? {};
  if (Object.values(nodes).some((node) => node.validity !== 'stale'
    && ['pending', 'queued', 'claimed', 'running', 'failed'].includes(node.execution))) return undefined;
  if (displayStatus === 'waiting' && session.projection?.display?.reason === 'next_step_required'
    && !session.projection.completed) {
    const stepId = session.projection.ready?.[0];
    return stepId ? { kind: 'advance', stepId } : undefined;
  }
  if (session.projection?.display?.reason === 'inputs_changed') {
    const stepId = session.projection.ready?.[0];
    if (!stepId) return undefined;
    // Projection execution is "none" for invalidated attempts too. Only a
    // stale successful attempt means there is a completed result to regenerate.
    const regenerate = nodes[stepId]?.validity === 'stale' && session.steps?.some(step =>
      step.step_id === stepId && step.validity === 'stale' && step.status === 'succeeded');
    return { kind: regenerate ? 'regenerate' : 'continue', stepId };
  }
  const interruptedStep = (session.projection?.current ?? []).find((id) =>
    nodes[id]?.validity !== 'stale' && ['interrupted', 'cancelled', 'canceled'].includes(nodes[id]?.execution),
  );
  if (displayStatus === 'stopped') {
    // Resume releases the pause first. A suspended review must then be approved
    // separately, including at the final checkpoint with no ready successor.
    const stepId = session.projection?.display?.approval_step_id || interruptedStep
      || session.projection?.ready?.[0] || session.current_step_id;
    return stepId ? { kind: 'resume', stepId } : undefined;
  }
  if (displayStatus !== 'waiting' || session.projection?.completed) return undefined;
  return interruptedStep ? { kind: 'resume', stepId: interruptedStep } : undefined;
}

export function resolveCompletedContinueStep(
  session: Pick<WorkflowSession, 'status'>,
  activeTab?: TabDef,
): string | undefined {
  if (session.status !== 'completed') return undefined;
  const stepId = activeTab?.completed_continue_step?.trim();
  return stepId || undefined;
}
