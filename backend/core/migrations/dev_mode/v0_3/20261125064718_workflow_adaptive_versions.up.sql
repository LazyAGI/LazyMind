ALTER TABLE plugin_revisions ADD COLUMN conversation_session_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN adaptive_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE plugin_sessions ADD COLUMN adaptive_error TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN adaptive_attempt_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN adaptive_version_id VARCHAR(36) NOT NULL DEFAULT '';
CREATE TABLE workflow_conversation_versions (
 id VARCHAR(36) PRIMARY KEY,
 session_id VARCHAR(36) NOT NULL,
 ordinal INTEGER NOT NULL,
 display_version VARCHAR(64) NOT NULL,
 base_resource_id VARCHAR(36) NOT NULL,
 revision_id VARCHAR(36) NOT NULL,
 files_json TEXT NOT NULL,
 summary TEXT NOT NULL,
 changes_json TEXT NOT NULL,
 outcome VARCHAR(16) NOT NULL,
 edit_version BIGINT NOT NULL DEFAULT 1,
 has_unvalidated_edits BOOLEAN NOT NULL DEFAULT FALSE,
 published_version VARCHAR(64) NOT NULL DEFAULT '',
 published_revision_id VARCHAR(36) NOT NULL DEFAULT '',
 created_at TIMESTAMP NOT NULL,
 updated_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX uk_workflow_conversation_version ON workflow_conversation_versions(session_id, ordinal);
