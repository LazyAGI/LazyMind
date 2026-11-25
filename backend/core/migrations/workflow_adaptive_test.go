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
						applySQL(t, db, path, dialect)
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
				var edit int64
				if err := db.QueryRow("SELECT edit_version FROM workflow_conversation_versions WHERE id='v'").Scan(&edit); err != nil || edit != 1 {
					t.Fatalf("invalid default: %v", err)
				}
				if _, err := db.Exec("INSERT INTO workflow_conversation_versions(id,session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at) SELECT 'duplicate',session_id,ordinal,display_version,base_resource_id,revision_id,files_json,summary,changes_json,outcome,created_at,updated_at FROM workflow_conversation_versions WHERE id='v'"); err == nil {
					t.Fatal("missing unique session/version constraint")
				}
				applySQL(t, db, strings.Replace(up, ".up.sql", ".down.sql", 1), dialect)
				if err := db.QueryRow("SELECT plugin_id FROM plugin_sessions WHERE id='existing'").Scan(&identity); err != nil || identity != "workflow" {
					t.Fatalf("rollback lost session: %v", err)
				}
			}
		})
	}
}
