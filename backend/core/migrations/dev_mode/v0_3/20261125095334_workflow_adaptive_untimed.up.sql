DROP INDEX idx_workflow_adaptive_runs_deadline;
ALTER TABLE workflow_adaptive_runs DROP COLUMN deadline;
ALTER TABLE workflow_adaptive_runs ADD COLUMN reserved_steps_json TEXT NOT NULL DEFAULT '{}';
-- Preserve already-stopped history. Removing the old policy never restarts a run.
UPDATE workflow_adaptive_runs SET stop_reason='previous_time_limit' WHERE stop_reason='deadline';
