ALTER TABLE workflow_adaptive_runs ADD COLUMN step_evaluation_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_runs ADD COLUMN reassessment_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_runs ADD COLUMN final_evaluation_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_runs ADD COLUMN step_evaluations INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_runs ADD COLUMN reassessments INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_adaptive_runs ADD COLUMN final_evaluations INTEGER NOT NULL DEFAULT 0;

-- Restore consumed logical assessments, including errors; unassessed snapshots cost nothing.
UPDATE workflow_adaptive_runs SET
 step_evaluations=(SELECT COUNT(DISTINCT scope) FROM workflow_adaptive_assessments a WHERE a.session_id=workflow_adaptive_runs.session_id AND a.complete=FALSE AND a.phase<>'unassessed'),
 final_evaluations=(SELECT COUNT(*) FROM workflow_adaptive_assessments a WHERE a.session_id=workflow_adaptive_runs.session_id AND a.complete=TRUE AND a.phase<>'unassessed');
UPDATE workflow_adaptive_runs SET reassessments=CASE WHEN evaluations>step_evaluations+final_evaluations THEN evaluations-step_evaluations-final_evaluations ELSE 0 END;
-- The pinned runtime graph recalculates N at the next read/admission. Never erase spent credits.
UPDATE workflow_adaptive_runs SET step_evaluation_limit=step_evaluations,
 reassessment_limit=CASE WHEN reassessments>6 THEN reassessments ELSE 6 END,
 final_evaluation_limit=CASE WHEN final_evaluations>adjustment_limit+1 THEN final_evaluations ELSE adjustment_limit+1 END;
UPDATE workflow_adaptive_runs SET evaluation_limit=step_evaluation_limit+reassessment_limit+final_evaluation_limit;
UPDATE workflow_adaptive_runs SET stop_reason='' WHERE stop_reason='evaluation_budget' AND result='running';
