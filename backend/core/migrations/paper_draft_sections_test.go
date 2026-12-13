package migrations_test

import (
	"path/filepath"
	"testing"
)

func TestPaperDraftSectionMigration(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		for _, mode := range []string{"dev_mode", "version_mode"} {
			t.Run(dialect+"/"+mode, func(t *testing.T) {
				db := openDatabase(t, dialect)
				for _, previous := range []string{"v0_1", "v0_2"} {
					applySQL(t, db, migrationPath(t, "version_mode/"+previous+"/*.up.sql"), dialect)
				}
				if _, err := db.Exec("INSERT INTO plugin_sessions(id, conversation_id, plugin_id, create_user_id, created_at, updated_at) VALUES ('session', 'chat', 'paper-writing', 'user', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)"); err != nil {
					t.Fatal(err)
				}
				paths, err := filepath.Glob(mode + "/v0_3/*.up.sql")
				if err != nil {
					t.Fatal(err)
				}
				for _, path := range paths {
					applySQL(t, db, path, dialect)
				}
				query := "INSERT INTO paper_draft_sections(session_id, scope_id, section_id, markdown, sha256, metadata) VALUES ('session', 'draft', 1, 'original', 'hash', '{}')"
				if _, err := db.Exec(query); err != nil {
					t.Fatal(err)
				}
				// An existing aggregate can be followed by a later dev migration.
				applySQL(t, db, migrationPath(t, "dev_mode/v0_3/*_paper_draft_sections.up.sql"), dialect)
				if _, err := db.Exec(query); err == nil {
					t.Fatal("missing chapter uniqueness")
				}
				down := mode + "/v0_3/*.down.sql"
				if mode == "dev_mode" {
					down = mode + "/v0_3/*_paper_draft_sections.down.sql"
				}
				applySQL(t, db, migrationPath(t, down), dialect)
				if _, err := db.Exec("SELECT * FROM paper_draft_sections"); err == nil {
					t.Fatal("down retained checkpoint table")
				}
				var owner string
				if err := db.QueryRow("SELECT create_user_id FROM plugin_sessions WHERE id='session'").Scan(&owner); err != nil || owner != "user" {
					t.Fatalf("upgrade/rollback lost existing session: %q, %v", owner, err)
				}
			})
		}
	}
}
