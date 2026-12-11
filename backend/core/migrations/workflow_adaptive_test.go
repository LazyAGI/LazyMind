package migrations_test

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestWorkflowAdaptiveMigration(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			for _, aggregate := range []bool{false, true} {
				db := openDatabase(t, dialect)
				for _, version := range []string{"v0_1", "v0_2"} {
					applySQL(t, db, migrationPath(t, "version_mode/"+version+"/*.up.sql"), dialect)
				}
				if _, err := db.Exec("INSERT INTO plugin_sessions(id, conversation_id, plugin_id, status, created_at, updated_at) VALUES ('existing','chat','workflow','waiting',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)"); err != nil {
					t.Fatal(err)
				}
				up := migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_versions.up.sql")
				if aggregate {
					up = migrationPath(t, "version_mode/v0_3/*.up.sql")
					applySQL(t, db, up, dialect)
				} else {
					paths, err := filepath.Glob("dev_mode/v0_3/*.up.sql")
					if err != nil {
						t.Fatal(err)
					}
					sort.Strings(paths)
					for _, path := range paths {
						if strings.HasSuffix(path, "_workflow_manual_publication.up.sql") {
							if _, err := db.Exec("INSERT INTO workflow_conversation_versions(id,session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at) VALUES ('before-manual','existing',9,'v0.5.9','base','rev','{}','keep history','[]','passed',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)"); err != nil {
								t.Fatal(err)
							}
						}
						applySQL(t, db, path, dialect)
						if strings.HasSuffix(path, "_workflow_manual_publication.up.sql") {
							var summary, source string
							var edit int64
							if err := db.QueryRow("SELECT summary,source_version_id,source_edit_version FROM workflow_conversation_versions WHERE id='before-manual'").Scan(&summary, &source, &edit); err != nil || summary != "keep history" || source != "" || edit != 0 {
								t.Fatalf("manual publication migration lost existing history: %v", err)
							}
							// This column-migration fixture has no executable package;
							// remove it before the older runtime rollback restores sessions.
							if _, err := db.Exec("DELETE FROM workflow_conversation_versions WHERE id='before-manual'"); err != nil {
								t.Fatal(err)
							}
						}
						if strings.HasSuffix(path, "_workflow_adaptive_budget.up.sql") {
							if _, err := db.Exec("INSERT INTO workflow_adaptive_runs(session_id,criteria_json,evaluation_limit,adjustment_limit,execution_limit,added_node_limit,evaluations,adjustments,extra_executions,added_nodes,no_improvement_limit,no_improvement,deadline,stop_reason,result,acceptance,best_assessment_id,last_assessment_id,created_at,updated_at) VALUES ('existing','[]',12,3,12,3,1,0,0,0,2,0,CURRENT_TIMESTAMP,'deadline','partial','unknown','','',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)"); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				var enabled bool
				var version, identity string
				if err := db.QueryRow("SELECT adaptive_enabled, adaptive_version_id, plugin_id FROM plugin_sessions WHERE id='existing'").Scan(&enabled, &version, &identity); err != nil || enabled || version != "" || identity != "workflow" {
					t.Fatalf("upgrade changed existing session: %v", err)
				}
				if _, err := db.Exec("INSERT INTO workflow_conversation_versions(id,session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at) VALUES ('v','existing',0,'v0.5','base','rev','{}','baseline','[]','pending',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)"); err != nil {
					t.Fatal(err)
				}
				var question, answer, questionStep string
				if err := db.QueryRow("SELECT question, answer, question_step_id FROM workflow_conversation_versions WHERE id='v'").Scan(&question, &answer, &questionStep); err != nil || question != "" || answer != "" || questionStep != "" {
					t.Fatalf("help defaults: %v", err)
				}
				var edit int64
				var sourceVersion string
				var sourceEdit int64
				if err := db.QueryRow("SELECT source_version_id,source_edit_version FROM workflow_conversation_versions WHERE id='v'").Scan(&sourceVersion, &sourceEdit); err != nil || sourceVersion != "" || sourceEdit != 0 {
					t.Fatalf("manual publication defaults: %v", err)
				}
				if err := db.QueryRow("SELECT edit_version FROM workflow_conversation_versions WHERE id='v'").Scan(&edit); err != nil || edit != 1 {
					t.Fatalf("invalid default: %v", err)
				}
				if _, err := db.Exec("INSERT INTO workflow_conversation_versions(id,session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at) SELECT 'duplicate',session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at FROM workflow_conversation_versions WHERE id='v'"); err == nil {
					t.Fatal("missing unique session/version constraint")
				}
				if aggregate {
					if _, err := db.Exec("INSERT INTO workflow_adaptive_runs(session_id,criteria_json,evaluation_limit,adjustment_limit,execution_limit,added_node_limit,evaluations,adjustments,extra_executions,added_nodes,no_improvement_limit,no_improvement,stop_reason,result,acceptance,best_assessment_id,last_assessment_id,created_at,updated_at) VALUES ('existing','[]',12,3,12,3,1,0,0,0,2,0,'previous_time_limit','partial','unknown','','',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := db.Exec("SELECT adaptive_boundary_pending FROM plugin_session_steps"); err != nil {
					t.Fatal(err)
				}
				var recoveries int
				var recoverySteps string
				if err := db.QueryRow("SELECT user_recoveries,user_recovery_steps_json FROM workflow_adaptive_runs WHERE session_id='existing'").Scan(&recoveries, &recoverySteps); err != nil || recoveries != 0 || recoverySteps != "{}" {
					t.Fatalf("recovery defaults: %d %s %v", recoveries, recoverySteps, err)
				}
				var poolColumns int
				if err := db.QueryRow("SELECT step_evaluation_limit+reassessment_limit+final_evaluation_limit+step_evaluations+reassessments+final_evaluations FROM workflow_adaptive_runs WHERE session_id='existing'").Scan(&poolColumns); err != nil {
					t.Fatal(err)
				}
				var reserved, stop, result string
				var used int
				if err := db.QueryRow("SELECT reserved_steps_json,stop_reason,result,evaluations FROM workflow_adaptive_runs WHERE session_id='existing'").Scan(&reserved, &stop, &result, &used); err != nil || reserved != "{}" || stop != "previous_time_limit" || result != "partial" || used != 1 {
					t.Fatalf("untimed upgrade lost state: %s %s %s %d %v", reserved, stop, result, used, err)
				}
				if _, err := db.Exec("SELECT deadline FROM workflow_adaptive_runs"); err == nil {
					t.Fatal("total deadline column remains")
				}

				if _, err := db.Exec("INSERT INTO workflow_adaptive_assessments(id,session_id,task_id,version_id,revision_id,scope,phase,verdict,summary,checks_json,artifacts_json,met,total,complete,created_at) VALUES ('a','existing','task','v','rev','a','completed','unknown','saved','[]','[]',0,1,FALSE,CURRENT_TIMESTAMP)"); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec("INSERT INTO workflow_adaptive_assessments(id,session_id,task_id,version_id,revision_id,scope,phase,verdict,summary,checks_json,artifacts_json,met,total,complete,created_at) SELECT 'duplicate',session_id,task_id,version_id,revision_id,scope,phase,verdict,summary,checks_json,artifacts_json,met,total,complete,created_at FROM workflow_adaptive_assessments WHERE id='a'"); err == nil {
					t.Fatal("missing assessment deduplication constraint")
				}
				if !aggregate {
					if _, err := db.Exec("UPDATE workflow_conversation_versions SET source_version_id='parent',source_edit_version=7 WHERE id='v'"); err != nil {
						t.Fatal(err)
					}
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_manual_publication.down.sql"), dialect)
					if err := db.QueryRow("SELECT edit_version FROM workflow_conversation_versions WHERE id='v'").Scan(&edit); err != nil || edit != 1 {
						t.Fatalf("manual publication rollback lost existing data: %v", err)
					}
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_feedback.down.sql"), dialect)
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_boundary.down.sql"), dialect)
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_user_recovery.down.sql"), dialect)
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_evaluation_pools.down.sql"), dialect)
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_untimed.down.sql"), dialect)
					if err := db.QueryRow("SELECT stop_reason FROM workflow_adaptive_runs WHERE session_id='existing'").Scan(&stop); err != nil || stop != "deadline" {
						t.Fatalf("untimed rollback: %s %v", stop, err)
					}
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_budget.down.sql"), dialect)
					if _, err := db.Exec("UPDATE workflow_conversation_versions SET question='Which source?', question_step_id='draft' WHERE id='v'"); err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec("UPDATE plugin_sessions SET adaptive_version_id='v',status='active' WHERE id='existing'"); err != nil {
						t.Fatal(err)
					}
					applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_help.down.sql"), dialect)
					var status, summary string
					if err := db.QueryRow("SELECT status FROM plugin_sessions WHERE id='existing'").Scan(&status); err != nil || status != "stopped" {
						t.Fatalf("rollback did not stop pending help: %s %v", status, err)
					}
					if err := db.QueryRow("SELECT summary FROM workflow_conversation_versions WHERE id='v'").Scan(&summary); err != nil || summary != "baseline" {
						t.Fatalf("rollback lost history: %v", err)
					}
				}
				applySQL(t, db, strings.Replace(up, ".up.sql", ".down.sql", 1), dialect)
				if err := db.QueryRow("SELECT plugin_id FROM plugin_sessions WHERE id='existing'").Scan(&identity); err != nil || identity != "workflow" {
					t.Fatalf("rollback lost session: %v", err)
				}
			}
		})
	}
}
