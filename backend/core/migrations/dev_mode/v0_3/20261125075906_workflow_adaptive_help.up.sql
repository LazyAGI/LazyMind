ALTER TABLE workflow_conversation_versions ADD COLUMN question TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_conversation_versions ADD COLUMN question_step_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE workflow_conversation_versions ADD COLUMN answer TEXT NOT NULL DEFAULT '';
