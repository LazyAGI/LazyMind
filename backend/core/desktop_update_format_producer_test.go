package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lazymind/core/internal/updateformattest"
	"lazymind/core/state"
)

func TestDesktopUpdateCoreFormatFixtureMatchesSchemaOwner(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "core.db")
	started := time.Now()
	if err := updateformattest.CreateCoreDatabase(filename); err != nil {
		t.Fatal(err)
	}
	t.Logf("generated Core SQLite fixture in %s", time.Since(started).Round(time.Millisecond))
	if err := verifyBootstrapDatabase(t.Context(), filename, expectedCoreFormatSHA, true, false); err != nil {
		t.Fatalf("Core schema or migration history does not match the pinned format: %v", err)
	}
	t.Run("preserves a mixed Windows database", func(t *testing.T) {
		mixed := filepath.Join(t.TempDir(), "core.db")
		baseline, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mixed, baseline, 0600); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", mixed)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		defer db.Close()
		if _, err := db.Exec("PRAGMA writable_schema=ON"); err != nil {
			t.Fatal(err)
		}
		result, err := db.Exec(`UPDATE sqlite_schema SET sql=replace(sql,char(10),char(13)||char(10))
			WHERE rowid IN (SELECT rowid FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'
			AND instr(sql,char(10))>0 ORDER BY type,name LIMIT 168)`)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 168 {
			t.Fatalf("expected 168 rewritten fixture definitions, got %d (%v)", n, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(mixed)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyBootstrapDatabase(t.Context(), mixed, expectedCoreFormatSHA, true, false); err != nil {
			t.Errorf("mixed schema rejected during Core upgrade handoff: %v", err)
		}
		after, err := os.ReadFile(mixed)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("handoff modified fixture database: %v", err)
		}
	})
	t.Run("rejects schema drift", func(t *testing.T) {
		db, err := sql.Open("sqlite", filename)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec("CREATE TABLE unexpected_core_fixture_table (id INTEGER)")
		if err := errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
		if err := verifyBootstrapDatabase(t.Context(), filename, expectedCoreFormatSHA, true, false); err == nil {
			t.Fatal("accepted Core schema drift against the pinned format")
		}
	})
	kvPath := filepath.Join(root, "core-state.db")
	kv, err := state.NewSQLiteStore(kvPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := kv.Close(); err != nil {
		t.Fatal(err)
	}
	kvDB, err := sql.Open("sqlite", kvPath)
	if err != nil {
		t.Fatal(err)
	}
	defer kvDB.Close()
	checkCoreStateFormatProducer(t, kvDB)
}

func checkCoreStateFormatProducer(t *testing.T, db *sql.DB) {
	t.Helper()
	type object struct{ Type, Name, Table, SQL string }
	var fixture struct {
		Shape struct {
			Schema []object
		}
	}
	file := filepath.Join("..", "..", "local", "local-runtime-manager", "testdata", "update-format", "core-state.json")
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &fixture) != nil {
		t.Fatalf("read update format fixture: %v", err)
	}
	rows, err := db.Query("SELECT type,name,tbl_name,sql FROM sqlite_schema WHERE sql IS NOT NULL AND name NOT GLOB 'sqlite_*' ORDER BY type COLLATE BINARY,name COLLATE BINARY")
	if err != nil {
		t.Fatal(err)
	}
	var actual []object
	for rows.Next() {
		var entry object
		if err := rows.Scan(&entry.Type, &entry.Name, &entry.Table, &entry.SQL); err != nil {
			t.Fatal(err)
		}
		actual = append(actual, entry)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, fixture.Shape.Schema) {
		t.Fatalf("core-state producer drift: actual=%d objects fixture=%d; review the format recipe rather than silently accepting a new schema", len(actual), len(fixture.Shape.Schema))
	}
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
			if err := verifyBootstrapDatabase(t.Context(), path, hashes[1], false, false); (err == nil) != (name == "lf") {
				t.Fatalf("non-Core layout: %v", err)
			}
			err := verifyBootstrapDatabase(t.Context(), path, want, true, false)
			if (err == nil) != expectMatch {
				t.Fatalf("expected match=%t, got %v", expectMatch, err)
			}
		})
	}
}
