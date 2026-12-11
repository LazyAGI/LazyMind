UPDATE plugin_sessions SET status='stopped', state_version=state_version+1 WHERE adaptive_version_id IN (SELECT id FROM workflow_conversation_versions WHERE question<>'' AND answer='');
ALTER TABLE workflow_conversation_versions DROP COLUMN answer;
ALTER TABLE workflow_conversation_versions DROP COLUMN question_step_id;
ALTER TABLE workflow_conversation_versions DROP COLUMN question;
