ALTER TABLE workflow_adaptive_assessments DROP COLUMN feedback_json;
ALTER TABLE workflow_adaptive_runs DROP COLUMN comparisons;
ALTER TABLE workflow_adaptive_runs DROP COLUMN requirements_json;
ALTER TABLE workflow_conversation_versions DROP COLUMN comparison_json;
ALTER TABLE workflow_conversation_versions DROP COLUMN trial_json;
ALTER TABLE workflow_conversation_versions DROP COLUMN selection;
