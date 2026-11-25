/** Conversation-local workflow definitions, distinct from artifact history and app versions. */
export interface WorkflowConversationVersion {
  id: string;
  /** Authoritative workflow version label, e.g. v0.5.2. Never derive this from list position. */
  displayVersion: string;
  summary: string;
  changes: Array<{ stepId: string; stepLabel: string; description: string; kind: 'update_step' | 'insert_step' }>;
  outcome: 'passed' | 'failed' | 'pending';
  publishedVersion?: string;
  /** An editable draft may differ from the immutable snapshot used by an attempt. */
  hasUnvalidatedEdits: boolean;
}

export interface WorkflowConversationVersions {
  sessionId: string;
  enabled: boolean;
  supported?: boolean;
  error?: string;
  currentVersionId: string | null;
  /** Ordered by the service, newest first. */
  versions: WorkflowConversationVersion[];
}
