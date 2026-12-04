ALTER TABLE workflow_conversation_versions ADD COLUMN source_version_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE workflow_conversation_versions ADD COLUMN source_edit_version BIGINT NOT NULL DEFAULT 0;
