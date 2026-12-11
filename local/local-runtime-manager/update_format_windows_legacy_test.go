package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func TestUpdateFormatV2LegacyWindowsCoreLineEndings(t *testing.T) {
	const (
		published = "format-v2-e5f1ba46c439f67bda43648758f5e860cb9df417a634f789da7f7176c71fa5fc"
		lf        = "3f24e3ad1e3258323a09adb7e9b203cfa3dbbc7b09f15828b7f88d2e628a3d90"
	)
	for _, test := range []struct {
		name       string
		change     func(*testing.T, *sql.DB)
		compatible bool
	}{
		{name: "known Windows migration layout", compatible: true},
		{name: "168 mixed Windows migration definitions", compatible: true, change: func(t *testing.T, db *sql.DB) {
			writeLegacyCoreFixtureSchema(t, db, `UPDATE sqlite_schema SET sql=replace(sql,char(13)||char(10),char(10))
				WHERE rowid=(SELECT min(rowid) FROM sqlite_schema WHERE instr(sql,char(13)||char(10))>0)`)
			var count int
			if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE instr(sql,char(13)||char(10))>0").Scan(&count); err != nil || count != 168 {
				t.Fatalf("mixed fixture: %d CRLF definitions, err=%v", count, err)
			}
		}},
		{name: "all multiline definitions use CRLF", compatible: true, change: func(t *testing.T, db *sql.DB) {
			writeLegacyCoreFixtureSchema(t, db, `UPDATE sqlite_schema SET sql=replace(sql,char(10),char(13)||char(10))
				WHERE instr(sql,char(10))>0 AND instr(sql,char(13)||char(10))=0`)
		}},
		{name: "CRLF inside a quoted default", change: func(t *testing.T, db *sql.DB) {
			writeLegacyCoreFixtureSchema(t, db,
				"UPDATE sqlite_schema SET sql=replace(sql, ?, ?) WHERE type='table' AND name='conversation_followups' AND instr(sql, ?) > 0",
				"DEFAULT 'pending'", "DEFAULT 'pen\r\nding'", "DEFAULT 'pending'")
		}},
		{name: "real DDL change", change: func(t *testing.T, db *sql.DB) {
			if _, err := db.Exec("ALTER TABLE reading_usage ADD COLUMN other TEXT"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "migration history change", change: func(t *testing.T, db *sql.DB) {
			if _, err := db.Exec("UPDATE schema_migration_history SET name='changed' WHERE version=(SELECT MIN(version) FROM schema_migration_history)"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := ownerFormatFixture(t, 2, publishedFormatFixture(t))
			filename := f.paths.CoreDBPath
			readShape := func() updateDatabaseShape {
				t.Helper()
				shape, dirty, err := inspectUpdateSQLite(t.Context(), filename, true)
				if err != nil || dirty || len(shape.Schema) != 640 {
					t.Fatalf("read 640 genuine Core schema objects: count=%d dirty=%t err=%v", len(shape.Schema), dirty, err)
				}
				return shape
			}
			if got := shapeDigest(readShape(), true); got != lf {
				t.Fatalf("fresh Core digest = %s, want %s", got, lf)
			}
			if got := f.measure(t).DataProfile; got != published {
				t.Fatalf("fresh Core profile = %s, want %s", got, published)
			}

			// The migrated Windows layout has CRLF SQL in 169 objects.
			// The Go-created schema and reading_usage still use LF.
			db := f.databases["core"]
			updated := writeLegacyCoreFixtureSchema(t, db, `
				UPDATE sqlite_schema SET sql=replace(sql,char(10),char(13)||char(10))
				WHERE sql IS NOT NULL AND name NOT GLOB 'sqlite_*' AND instr(sql,char(10)) > 0
				  AND name NOT IN ('episode_memories_fts','episode_memories_fts_ad','episode_memories_fts_ai',
					'episode_memories_fts_au','schema_migration_history','schema_migration_lock','reading_usage')
			`)
			if updated != 169 {
				t.Fatalf("recreate 169 Windows CRLF schema objects, updated %d", updated)
			}
			if test.change != nil {
				test.change(t, db)
			}
			before, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			got, err := measureDesktopUpdateState(context.Background(), f.cfg, f.paths)
			after, readErr := os.ReadFile(filename)
			if readErr != nil || !bytes.Equal(before, after) {
				t.Fatalf("update preflight changed the Core database: %v", readErr)
			}
			if !test.compatible {
				if desktopupdate.ErrorCode(err) != "data_unknown" || got.DataProfile != "" {
					t.Fatalf("modified Windows schema or history accepted: profile=%q err=%v", got.DataProfile, err)
				}
				return
			}
			if err != nil || got.Dirty || got.DataProfile != published {
				t.Fatalf("recognized Windows Core profile = %q, dirty=%t, err=%v, want %q", got.DataProfile, got.Dirty, err, published)
			}
		})
	}
}

func writeLegacyCoreFixtureSchema(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	if _, err := db.Exec("PRAGMA writable_schema=ON"); err != nil {
		t.Fatal(err)
	}
	result, err := db.Exec(query, args...)
	if _, offErr := db.Exec("PRAGMA writable_schema=OFF"); offErr != nil {
		t.Fatal(offErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		t.Fatalf("change only the fixture schema: rows=%d err=%v", count, err)
	}
	return count
}

func TestCoreSchemaQuotedLineEndings(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join("..", "..", "desktop", "scripts", "test_core_schema_line_endings.py")
	result, err := exec.Command("python3", fixtures, "--fixtures", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("prepare schema fixtures: %v: %s", err, result)
	}
	hashes := strings.Fields(string(result))
	if len(hashes) != 2 {
		t.Fatalf("unexpected fixture hashes: %q", result)
	}
	want := hashes[0]
	for _, name := range []string{"lf", "mixed", "changed-0", "changed-1", "changed-2", "changed-3", "changed-history"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name+".db")
			expectMatch := !strings.HasPrefix(name, "changed")
			shape, dirty, err := inspectUpdateSQLite(t.Context(), path, true)
			if dirty || err != nil {
				t.Fatalf("read schema: dirty=%t err=%v", dirty, err)
			}
			if got := shapeDigest(shape, false); (got == hashes[1]) != (name == "lf") {
				t.Fatalf("non-Core digest: %s", got)
			}
			got := shapeDigest(shape, true)
			if (got == want) != expectMatch {
				t.Fatalf("expected match=%t, got %s", expectMatch, got)
			}
		})
	}
}
