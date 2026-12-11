ALTER TABLE workflow_adaptive_assessments ADD COLUMN claim_state_version BIGINT NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_assessments ADD COLUMN boundary_task_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE workflow_adaptive_assessments ADD COLUMN lease_expires_at TIMESTAMP;
CREATE INDEX idx_adaptive_assessment_lease ON workflow_adaptive_assessments(phase, lease_expires_at);
