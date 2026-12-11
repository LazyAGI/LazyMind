ALTER TABLE workflow_conversation_versions ADD COLUMN selection VARCHAR(16) NOT NULL DEFAULT 'adopted';
ALTER TABLE workflow_conversation_versions ADD COLUMN trial_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE workflow_conversation_versions ADD COLUMN comparison_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE workflow_adaptive_runs ADD COLUMN requirements_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE workflow_adaptive_runs ADD COLUMN comparisons INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_assessments ADD COLUMN feedback_json TEXT NOT NULL DEFAULT '{}';
