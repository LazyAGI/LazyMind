CREATE TABLE workflow_adaptive_runs_restore (
 session_id VARCHAR(36) PRIMARY KEY,
 criteria_json TEXT NOT NULL,
 evaluation_limit INTEGER NOT NULL,
 adjustment_limit INTEGER NOT NULL,
 execution_limit INTEGER NOT NULL,
 added_node_limit INTEGER NOT NULL,
 evaluations INTEGER NOT NULL,
 adjustments INTEGER NOT NULL,
 extra_executions INTEGER NOT NULL,
 added_nodes INTEGER NOT NULL,
 no_improvement_limit INTEGER NOT NULL,
 no_improvement INTEGER NOT NULL,
 deadline TIMESTAMP NOT NULL,
 stop_reason VARCHAR(64) NOT NULL,
 result VARCHAR(16) NOT NULL,
 acceptance VARCHAR(32) NOT NULL,
 best_assessment_id VARCHAR(36) NOT NULL,
 last_assessment_id VARCHAR(36) NOT NULL,
 created_at TIMESTAMP NOT NULL,
 updated_at TIMESTAMP NOT NULL
);

-- +migrate Dialect postgres
INSERT INTO workflow_adaptive_runs_restore SELECT session_id, criteria_json, evaluation_limit, adjustment_limit, execution_limit, added_node_limit, evaluations, adjustments, extra_executions, added_nodes, no_improvement_limit, no_improvement, created_at + INTERVAL '15 minutes', stop_reason, result, acceptance, best_assessment_id, last_assessment_id, created_at, updated_at FROM workflow_adaptive_runs;
-- +migrate Dialect sqlite
INSERT INTO workflow_adaptive_runs_restore SELECT session_id, criteria_json, evaluation_limit, adjustment_limit, execution_limit, added_node_limit, evaluations, adjustments, extra_executions, added_nodes, no_improvement_limit, no_improvement, datetime(created_at, '+15 minutes'), stop_reason, result, acceptance, best_assessment_id, last_assessment_id, created_at, updated_at FROM workflow_adaptive_runs;
-- +migrate Dialect postgres,sqlite
DROP TABLE workflow_adaptive_runs;
ALTER TABLE workflow_adaptive_runs_restore RENAME TO workflow_adaptive_runs;
CREATE INDEX idx_workflow_adaptive_runs_deadline ON workflow_adaptive_runs(deadline);
UPDATE workflow_adaptive_runs SET stop_reason='deadline' WHERE stop_reason='previous_time_limit';
