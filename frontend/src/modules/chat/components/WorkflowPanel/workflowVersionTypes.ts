/** Conversation-local workflow definitions, distinct from artifact history and app versions. */
export interface WorkflowConversationVersion {
  id: string;
  sourceVersionId?: string;
  /** Authoritative workflow version label, e.g. v0.5.2. Never derive this from list position. */
  displayVersion: string;
  isBaseline?: boolean;
  /** Generated initial versions are editable; published workflow baselines are read-only. */
  editable?: boolean;
  reuseDecisions?: Array<{ stepId: string; reuse: boolean; reason: string }>;
  /** Pinned revision used when this run started, never the latest workflow head. */
  baselineRevisionNo?: number;
  summary: string;
  changes: Array<{ stepId: string; stepLabel: string; description: string; kind: 'update_step' | 'insert_step' | 'replace_step' | 'skip_step' | 'rerun_step' | 'request_help' | 'repair_artifacts' | 'repair_inputs' }>;
  question?: string;
  questionStepId?: string;
  answer?: string;
  outcome: 'passed' | 'failed' | 'pending' | 'unknown';
  selection?: 'trial' | 'adopted' | 'rejected' | 'unverified';
  comparison?: { selection: string; reason: string };
  publishedVersion?: string;
  /** Immutable formal revision number shown at the workflow entry. */
  publishedRevisionNo?: number;
  /** An editable draft may differ from the immutable snapshot used by an attempt. */
  hasUnvalidatedEdits: boolean;
}

export interface WorkflowConversationVersions {
  answerContinuation?: import('@/modules/chat/store/workflowStatus').NativeWorkflowControl;
  run?: WorkflowAdaptiveRun | null;
  sessionId: string;
  enabled: boolean;
  stateVersion?: number;
  workflowMode?: 'auto' | 'dynamic';
  supported?: boolean;
  error?: string;
  currentVersionId: string | null;
  /** Ordered by the service, newest first. */
  versions: WorkflowConversationVersion[];
}

export interface WorkflowRequirement {
  id: string;
  kind: 'constraint' | 'preference' | 'reference' | 'inference';
  source: string;
  quote: string;
  meaning: string;
}
export interface WorkflowAdaptiveAssessment {
  id: string;
  versionId: string;
  revisionId: string;
  phase: string;
  verdict: 'passed' | 'needs_improvement' | 'unknown' | 'blocked';
  summary: string;
  met: number;
  total: number;
  complete: boolean;
  createdAt: string;
  feedback?: { requirements: WorkflowRequirement[]; gaps: Array<{
    id: string; requirementId: string; stepId: string; evidence: string; expectedImprovement: string;
  }> };
  checks: Array<{ id: string; status: 'met' | 'unmet' | 'unknown'; evidence: string }>;
  artifacts?: Array<{ id: string; slotId: string; stepId: string; attempt: number; listIndex?: number; value: unknown }>;
}
export interface WorkflowAdaptiveRun {
  result: 'running' | 'completed' | 'partial' | 'failed' | 'stopped';
  executionStatus: string;
  acceptance: WorkflowAdaptiveAssessment['verdict'];
  stopReason: string;
  requirements?: WorkflowRequirement[];
  comparisons?: number;
  evaluations: number;
  evaluationLimit: number;
  stepEvaluations: number;
  stepEvaluationLimit: number;
  reassessments: number;
  reassessmentLimit: number;
  finalEvaluations: number;
  finalEvaluationLimit: number;
  adjustments: number;
  adjustmentLimit: number;
  extraExecutions: number;
  executionLimit: number;
  addedNodes: number;
  addedNodeLimit: number;
  noImprovement: number;
  noImprovementLimit: number;
  reservedExecutions: number;
  best?: WorkflowAdaptiveAssessment;
  latest?: WorkflowAdaptiveAssessment;
}
