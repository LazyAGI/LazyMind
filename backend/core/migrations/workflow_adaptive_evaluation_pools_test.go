package migrations_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestAdaptiveEvaluationPoolsMigrationPreservesSpentCredits(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openDatabase(t, dialect)
			applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_budget.up.sql"), dialect)
			applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_untimed.up.sql"), dialect)
			_, err := db.Exec(`INSERT INTO workflow_adaptive_runs(session_id,criteria_json,evaluation_limit,adjustment_limit,execution_limit,added_node_limit,evaluations,adjustments,extra_executions,added_nodes,no_improvement_limit,no_improvement,stop_reason,result,acceptance,best_assessment_id,last_assessment_id,created_at,updated_at) VALUES ('s','[]',12,3,12,3,5,2,4,1,2,1,'evaluation_budget','running','unknown','best','last',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
			if err != nil {
				t.Fatal(err)
			}
			// a first pass, a repeat/error, b first pass, one final pass, plus an imported
			// counted evaluation without a row. The unassessed best snapshot is free.
			for i, item := range []struct {
				scope, phase string
				complete     bool
			}{{"a", "completed", false}, {"a", "error", false}, {"b", "completed", false}, {"__workflow__", "completed", true}, {"__workflow__", "unassessed", true}} {
				complete := "FALSE"
				if item.complete {
					complete = "TRUE"
				}
				query := fmt.Sprintf(`INSERT INTO workflow_adaptive_assessments(id,session_id,task_id,version_id,revision_id,scope,phase,verdict,summary,checks_json,artifacts_json,met,total,complete,created_at) VALUES ('a%d','s','t%d','v','r','%s','%s','unknown','saved','[]','[]',0,1,%s,CURRENT_TIMESTAMP)`, i, i, item.scope, item.phase, complete)
				if _, err := db.Exec(query); err != nil {
					t.Fatal(err)
				}
			}
			up := migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_evaluation_pools.up.sql")
			applySQL(t, db, up, dialect)
			var base, recheck, final, limit, total, adjustments int
			var reason, best string
			if err := db.QueryRow(`SELECT step_evaluations,reassessments,final_evaluations,final_evaluation_limit,evaluations,adjustments,stop_reason,best_assessment_id FROM workflow_adaptive_runs WHERE session_id='s'`).Scan(&base, &recheck, &final, &limit, &total, &adjustments, &reason, &best); err != nil {
				t.Fatal(err)
			}
			if base != 2 || recheck != 2 || final != 1 || limit != 4 || total != 5 || adjustments != 2 || reason != "" || best != "best" {
				t.Fatalf("upgrade lost usage: %d %d %d %d %d %d %q %q", base, recheck, final, limit, total, adjustments, reason, best)
			}
			if _, err := db.Exec(`UPDATE workflow_adaptive_runs SET evaluations=20,stop_reason='final_evaluation_budget' WHERE session_id='s'`); err != nil {
				t.Fatal(err)
			}
			applySQL(t, db, strings.Replace(up, ".up.sql", ".down.sql", 1), dialect)
			if err := db.QueryRow(`SELECT evaluations,evaluation_limit,stop_reason FROM workflow_adaptive_runs WHERE session_id='s'`).Scan(&total, &limit, &reason); err != nil {
				t.Fatal(err)
			}
			if total != 20 || limit != 20 || reason != "evaluation_budget" {
				t.Fatal("rollback replenished or discarded consumed credits")
			}
			if _, err := db.Exec(`SELECT final_evaluations FROM workflow_adaptive_runs`); err == nil {
				t.Fatal("pool column remained after rollback")
			}
			var rows int
			if err := db.QueryRow(`SELECT COUNT(*) FROM workflow_adaptive_assessments`).Scan(&rows); err != nil || rows != 5 {
				t.Fatal("rollback lost assessments")
			}
		})
	}
}
