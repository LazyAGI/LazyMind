/** Conversation-local workflow definitions, distinct from artifact history and app versions. */
export interface WorkflowConversationVersion {
  id: string;
  /** Authoritative workflow version label, e.g. v0.5.2. Never derive this from list position. */
  displayVersion: string;
  summary: string;
  changes: Array<{ stepId: string; stepLabel: string; description: string; kind: 'update_step' | 'insert_step' | 'replace_step' | 'skip_step' | 'rerun_step' | 'request_help' }>;
  question?: string;
  questionStepId?: string;
  answer?: string;
  outcome: 'passed' | 'failed' | 'pending' | 'unknown';
  publishedVersion?: string;
  /** An editable draft may differ from the immutable snapshot used by an attempt. */
  hasUnvalidatedEdits: boolean;
}

export interface WorkflowConversationVersions {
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
  checks: Array<{ id: string; status: 'met' | 'unmet' | 'unknown'; evidence: string }>;
  artifacts?: Array<{ id: string; slotId: string; stepId: string; attempt: number; listIndex?: number; value: unknown }>;
}
export interface WorkflowAdaptiveRun {
  result: 'running' | 'completed' | 'partial' | 'failed' | 'stopped';
  executionStatus: string;
  acceptance: WorkflowAdaptiveAssessment['verdict'];
  stopReason: string;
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
