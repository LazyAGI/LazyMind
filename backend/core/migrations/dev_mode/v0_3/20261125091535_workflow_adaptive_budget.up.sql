CREATE TABLE workflow_adaptive_runs (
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
CREATE INDEX idx_workflow_adaptive_runs_deadline ON workflow_adaptive_runs(deadline);
CREATE TABLE workflow_adaptive_assessments (
 id VARCHAR(36) PRIMARY KEY,
 session_id VARCHAR(36) NOT NULL,
 task_id VARCHAR(64) NOT NULL,
 version_id VARCHAR(36) NOT NULL,
 revision_id VARCHAR(36) NOT NULL,
 scope VARCHAR(64) NOT NULL,
 phase VARCHAR(16) NOT NULL,
 verdict VARCHAR(32) NOT NULL,
 summary TEXT NOT NULL,
 checks_json TEXT NOT NULL,
 artifacts_json TEXT NOT NULL,
 met INTEGER NOT NULL,
 total INTEGER NOT NULL,
 complete BOOLEAN NOT NULL,
 created_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX uk_adaptive_assessment_task ON workflow_adaptive_assessments(session_id,task_id);
