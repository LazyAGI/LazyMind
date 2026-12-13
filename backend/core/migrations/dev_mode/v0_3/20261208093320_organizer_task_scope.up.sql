ALTER TABLE conversation_organizer_runs ADD COLUMN is_task_conv BOOLEAN NOT NULL DEFAULT FALSE;
DROP INDEX uk_conversation_organizer_active_user;
CREATE UNIQUE INDEX uk_conversation_organizer_active_user ON conversation_organizer_runs(user_id,is_task_conv) WHERE status IN ('pending','running','applying');
