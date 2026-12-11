-- Preserve historical snapshots, but restore the published baseline for older runtimes.
UPDATE plugin_session_steps SET validity='stale' WHERE session_id IN (
 SELECT session_id FROM workflow_conversation_versions WHERE ordinal > 0
);
UPDATE plugin_slot_revisions SET validity='stale', selected=FALSE WHERE session_id IN (
 SELECT session_id FROM workflow_conversation_versions WHERE ordinal > 0
);
UPDATE plugin_sessions SET
 plugin_revision_id=(SELECT revision_id FROM workflow_conversation_versions WHERE session_id=plugin_sessions.id AND ordinal=0),
 plugin_revision_no=(SELECT r.revision_no FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 plugin_ref=(SELECT p.plugin_ref FROM plugins p JOIN workflow_conversation_versions v ON v.base_resource_id=p.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 plugin_tree_hash=(SELECT r.tree_hash FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 graph_hash=(SELECT r.graph_hash FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 graph_schema_version=(SELECT r.graph_schema_version FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 plugin_remote_root=(SELECT 'remote://' || p.relative_root FROM plugins p JOIN workflow_conversation_versions v ON v.base_resource_id=p.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 current_step_id='',
 status='stopped'
WHERE id IN (SELECT session_id FROM workflow_conversation_versions WHERE ordinal > 0);
DROP TABLE workflow_conversation_versions;
ALTER TABLE plugin_revisions DROP COLUMN conversation_session_id;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_version_id;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_attempt_id;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_error;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_enabled;
