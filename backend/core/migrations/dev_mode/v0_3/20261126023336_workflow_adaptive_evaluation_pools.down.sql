-- Preserve consumption when restoring the shared allowance.
UPDATE workflow_adaptive_runs SET evaluation_limit=CASE WHEN evaluations>12 THEN evaluations ELSE 12 END;
UPDATE workflow_adaptive_runs SET stop_reason='evaluation_budget' WHERE stop_reason='final_evaluation_budget';
ALTER TABLE workflow_adaptive_runs DROP COLUMN final_evaluations;
ALTER TABLE workflow_adaptive_runs DROP COLUMN reassessments;
ALTER TABLE workflow_adaptive_runs DROP COLUMN step_evaluations;
ALTER TABLE workflow_adaptive_runs DROP COLUMN final_evaluation_limit;
ALTER TABLE workflow_adaptive_runs DROP COLUMN reassessment_limit;
ALTER TABLE workflow_adaptive_runs DROP COLUMN step_evaluation_limit;
