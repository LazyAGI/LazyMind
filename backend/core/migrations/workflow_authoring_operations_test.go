package migrations_test

import (
	"database/sql"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAuthoringOperationsMigrationRoundTripAndAggregate(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dev, aggregate := openDatabase(t, dialect), openDatabase(t, dialect)
			for _, db := range []*sql.DB{dev, aggregate} {
				for _, version := range []string{"v0_1", "v0_2"} {
					applySQL(t, db, migrationPath(t, "version_mode/"+version+"/*.up.sql"), dialect)
				}
			}
			tables := []string{"plugin_drafts"} // workflow-naming: persistence
			baseline := authoringMigrationSchema(t, aggregate, dialect, tables)
			paths, err := filepath.Glob("dev_mode/v0_3/*.up.sql")
			if err != nil {
				t.Fatal(err)
			}
			sort.Strings(paths)
			up := migrationPath(t, "dev_mode/v0_3/*_workflow_authoring_operations.up.sql")
			for _, path := range paths {
				if !strings.HasSuffix(path, "_workflow_authoring_operations.up.sql") {
					applySQL(t, dev, path, dialect)
				}
			}
			before := authoringMigrationSchema(t, dev, dialect, tables)
			if _, err := dev.Exec(`INSERT INTO plugin_drafts(id,name,content,created_by,created_at,updated_at) VALUES ('preserved','draft','keep','owner',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`); err != nil {
				t.Fatal(err)
			}
			applySQL(t, dev, up, dialect)
			aggregateUp := migrationPath(t, "version_mode/v0_3/*.up.sql")
			applySQL(t, aggregate, aggregateUp, dialect)
			if a, b := authoringMigrationSchema(t, dev, dialect, tables), authoringMigrationSchema(t, aggregate, dialect, tables); a != b {
				t.Fatalf("dev and aggregate diverged\n%s\n%s", a, b)
			}
			var hash, context, content string
			if err := dev.QueryRow(`SELECT authoring_request_hash,authoring_context_json,content FROM plugin_drafts WHERE id='preserved'`).Scan(&hash, &context, &content); err != nil || hash != "" || context != "{}" || content != "keep" {
				t.Fatalf("defaults/data: %q %q %q %v", hash, context, content, err)
			}

			applySQL(t, dev, strings.Replace(up, ".up.sql", ".down.sql", 1), dialect)
			if got := authoringMigrationSchema(t, dev, dialect, tables); got != before {
				t.Fatal("dev down did not restore previous schema")
			}
			if err := dev.QueryRow(`SELECT content FROM plugin_drafts WHERE id='preserved'`).Scan(&content); err != nil || content != "keep" {
				t.Fatal("rollback lost history")
			}
			applySQL(t, aggregate, strings.Replace(aggregateUp, ".up.sql", ".down.sql", 1), dialect)
			if got := authoringMigrationSchema(t, aggregate, dialect, tables); got != baseline {
				t.Fatalf("aggregate down did not restore released schema\nBEFORE:\n%s\nAFTER:\n%s", baseline, got)
			}
		})
	}
}

// The pre-existing aggregate rebuilds this index with unquoted identifiers.
// Compare its schema, not SQL whitespace/identifier quoting.
func authoringMigrationSchema(t *testing.T, db *sql.DB, dialect string, tables []string) string {
	schema := migrationTableSchema(t, db, dialect, tables)
	if dialect == "sqlite" {
		schema = strings.ReplaceAll(strings.ReplaceAll(schema, "`", ""), ", ", ",")
	}
	return schema
}
