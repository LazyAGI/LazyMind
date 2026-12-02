package migrations_test

import (
	"database/sql"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAdaptiveFeedbackMigrationRoundTripAndAggregate(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dev, aggregate := openDatabase(t, dialect), openDatabase(t, dialect)
			for _, db := range []*sql.DB{dev, aggregate} {
				for _, version := range []string{"v0_1", "v0_2"} {
					applySQL(t, db, migrationPath(t, "version_mode/"+version+"/*.up.sql"), dialect)
				}
			}
			tables := []string{"workflow_conversation_versions", "workflow_adaptive_runs", "workflow_adaptive_assessments"}
			baseline := migrationTableSchema(t, aggregate, dialect, tables)
			paths, err := filepath.Glob("dev_mode/v0_3/*.up.sql")
			if err != nil {
				t.Fatal(err)
			}
			sort.Strings(paths)
			up := migrationPath(t, "dev_mode/v0_3/*_workflow_adaptive_feedback.up.sql")
			for _, path := range paths {
				if !strings.HasSuffix(path, "_workflow_adaptive_feedback.up.sql") {
					applySQL(t, dev, path, dialect)
				}
			}
			before := migrationTableSchema(t, dev, dialect, tables)
			if _, err := dev.Exec(`INSERT INTO workflow_conversation_versions(id,session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at) VALUES ('v','s',0,'v0.5','base','rev','{}','preserved','[]','passed',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`); err != nil {
				t.Fatal(err)
			}
			applySQL(t, dev, up, dialect)
			aggregateUp := migrationPath(t, "version_mode/v0_3/*.up.sql")
			applySQL(t, aggregate, aggregateUp, dialect)
			if a, b := migrationTableSchema(t, dev, dialect, tables), migrationTableSchema(t, aggregate, dialect, tables); a != b {
				t.Fatalf("dev and aggregate diverged\n%s\n%s", a, b)
			}
			var selection, trial, comparison, summary string
			if err := dev.QueryRow(`SELECT selection,trial_json,comparison_json,summary FROM workflow_conversation_versions WHERE id='v'`).Scan(&selection, &trial, &comparison, &summary); err != nil || selection != "adopted" || trial != "{}" || comparison != "{}" || summary != "preserved" {
				t.Fatalf("invalid migrated defaults/data: %s %s %s %s %v", selection, trial, comparison, summary, err)
			}
			applySQL(t, dev, strings.Replace(up, ".up.sql", ".down.sql", 1), dialect)
			if got := migrationTableSchema(t, dev, dialect, tables); got != before {
				t.Fatal("dev down did not restore previous schema")
			}
			if err := dev.QueryRow(`SELECT summary FROM workflow_conversation_versions WHERE id='v'`).Scan(&summary); err != nil || summary != "preserved" {
				t.Fatal("rollback lost history")
			}
			applySQL(t, aggregate, strings.Replace(aggregateUp, ".up.sql", ".down.sql", 1), dialect)
			if got := migrationTableSchema(t, aggregate, dialect, tables); got != baseline {
				t.Fatal("aggregate down did not restore released schema")
			}
		})
	}
}
