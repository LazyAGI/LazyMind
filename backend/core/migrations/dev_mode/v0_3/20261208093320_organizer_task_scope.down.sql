DROP INDEX uk_conversation_organizer_active_user;
CREATE UNIQUE INDEX uk_conversation_organizer_active_user ON conversation_organizer_runs(user_id) WHERE status IN ('pending','running','applying');
ALTER TABLE conversation_organizer_runs DROP COLUMN is_task_conv;
