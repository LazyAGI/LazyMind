ALTER TABLE workflow_adaptive_runs ADD COLUMN user_recoveries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_runs ADD COLUMN user_recovery_steps_json TEXT NOT NULL DEFAULT '{}';
