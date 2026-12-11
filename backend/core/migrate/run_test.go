package migrate

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"
)

func TestRunUpFromAToCRetainsTheOldRowAndAppliesBothNewColumns(t *testing.T) {
	migrationsDir := t.TempDir()
	writeMigrationPair(t, migrationsDir, "20260423120000_create_word",
		"CREATE TABLE words (id INTEGER PRIMARY KEY, body TEXT NOT NULL);", "DROP TABLE words;")
	dbPath := filepath.Join(t.TempDir(), "core.db")
	t.Setenv("ACL_DB_DRIVER", "sqlite")
	t.Setenv("ACL_DB_DSN", dbPath)
	t.Setenv("MIGRATIONS_DIR", migrationsDir)
	if err := RunUp(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO words (id, body) VALUES (1, 'created in A')"); err != nil {
		t.Fatal(err)
	}

	// Version C ships both migrations even though version B was never installed.
	writeMigrationPair(t, migrationsDir, "20260424120000_add_a",
		"ALTER TABLE words ADD COLUMN a INTEGER NOT NULL DEFAULT 1;", "ALTER TABLE words DROP COLUMN a;")
	writeMigrationPair(t, migrationsDir, "20260425120000_add_b",
		"ALTER TABLE words ADD COLUMN b INTEGER NOT NULL DEFAULT 2;", "ALTER TABLE words DROP COLUMN b;")
	for range 2 {
		if err := RunUp(); err != nil {
			t.Fatal(err)
		}
		var text string
		var a, b int
		if err := db.QueryRow("SELECT body, a, b FROM words WHERE id = 1").Scan(&text, &a, &b); err != nil {
			t.Fatal(err)
		}
		if text != "created in A" || a != 1 || b != 2 {
			t.Fatalf("unexpected migrated row: %q, a=%d, b=%d", text, a, b)
		}
	}
}

func TestRunUpAppliesMissingLowerVersionMigrationAfterManualHistoryBackfill(t *testing.T) {
	migrationsDir := filepath.Join(t.TempDir(), "migrations")
	if err := os.MkdirAll(migrationsDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations dir: %v", err)
	}

	writeMigrationPair(t, migrationsDir, "20260423120000_create_word", `
CREATE TABLE words (id integer PRIMARY KEY);
`, `
DROP TABLE words;
`)
	writeMigrationPair(t, migrationsDir, "20260424130000_add_user_personalization_settings", `
SELECT 1;
`, `
SELECT 1;
`)

	dbPath := filepath.Join(t.TempDir(), "acl.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (version uint64, dirty bool);
		CREATE UNIQUE INDEX IF NOT EXISTS version_unique ON schema_migrations (version);
		CREATE TABLE IF NOT EXISTS schema_migration_history (
		  version bigint NOT NULL PRIMARY KEY,
		  name varchar(255) NOT NULL DEFAULT '',
		  applied_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		DELETE FROM schema_migrations;
		INSERT INTO schema_migrations (version, dirty) VALUES (20260424130000, 0);
		DELETE FROM schema_migration_history;
		INSERT INTO schema_migration_history (version, name) VALUES (20260424130000, 'add_user_personalization_settings');
	`); err != nil {
		t.Fatalf("seed migration state: %v", err)
	}

	t.Setenv("ACL_DB_DRIVER", "sqlite")
	t.Setenv("ACL_DB_DSN", dbPath)
	t.Setenv("MIGRATIONS_DIR", migrationsDir)

	if err := RunUp(); err != nil {
		t.Fatalf("RunUp: %v", err)
	}

	var exists int
	if err := db.QueryRow(`
		SELECT COUNT(1)
		FROM sqlite_master
		WHERE type = 'table' AND name = 'words'
	`).Scan(&exists); err != nil {
		t.Fatalf("query words table existence: %v", err)
	}
	if exists != 1 {
		t.Fatalf("expected words table to exist after compensating migration, got count=%d", exists)
	}

	var version uint64
	var dirty bool
	if err := db.QueryRow(`SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&version, &dirty); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if version != 20260424130000 || dirty {
		t.Fatalf("expected schema_migrations to stay at highest applied version 20260424130000 clean, got version=%d dirty=%v", version, dirty)
	}

	var historyCount int
	if err := db.QueryRow(`SELECT COUNT(1) FROM schema_migration_history WHERE version = 20260423120000`).Scan(&historyCount); err != nil {
		t.Fatalf("query schema_migration_history for 20260423120000: %v", err)
	}
	if historyCount != 1 {
		t.Fatalf("expected schema_migration_history to record 20260423120000 after manual backfill path, got count=%d", historyCount)
	}
}

func TestRunnerAppliesLateMergedMigrationAfterHistoryBootstrap(t *testing.T) {
	migrationsDir := filepath.Join(t.TempDir(), "migrations")
	if err := os.MkdirAll(migrationsDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations dir: %v", err)
	}

	writeMigrationPair(t, migrationsDir, "20260401010000_create_alpha", `
CREATE TABLE IF NOT EXISTS alpha (
  id integer PRIMARY KEY
);
`, `
DROP TABLE IF EXISTS alpha;
`)
	writeMigrationPair(t, migrationsDir, "20260403010000_create_gamma", `
CREATE TABLE IF NOT EXISTS gamma (
  id integer PRIMARY KEY
);
`, `
DROP TABLE IF EXISTS gamma;
`)

	dbPath := filepath.Join(t.TempDir(), "acl.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS alpha (id integer PRIMARY KEY);
		CREATE TABLE IF NOT EXISTS gamma (id integer PRIMARY KEY);
		CREATE TABLE IF NOT EXISTS schema_migrations (version uint64, dirty bool);
		CREATE UNIQUE INDEX IF NOT EXISTS version_unique ON schema_migrations (version);
		DELETE FROM schema_migrations;
		INSERT INTO schema_migrations (version, dirty) VALUES (20260403010000, 0);
	`); err != nil {
		t.Fatalf("seed existing schema: %v", err)
	}

	runner, err := NewRunner("sqlite", dbPath, migrationsDir)
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	defer runner.Close()

	if err := runner.Up(0); err != nil {
		t.Fatalf("initial Up bootstrap: %v", err)
	}

	writeMigrationPair(t, migrationsDir, "20260402010000_create_beta", `
CREATE TABLE IF NOT EXISTS beta (
  id integer PRIMARY KEY
);
`, `
DROP TABLE IF EXISTS beta;
`)

	if err := runner.Up(0); err != nil {
		t.Fatalf("late-merge Up: %v", err)
	}

	var betaExists int
	if err := db.QueryRow(`
		SELECT COUNT(1)
		FROM sqlite_master
		WHERE type = 'table' AND name = 'beta'
	`).Scan(&betaExists); err != nil {
		t.Fatalf("query beta table existence: %v", err)
	}
	if betaExists != 1 {
		t.Fatalf("expected beta table to exist after late-merge migration, got count=%d", betaExists)
	}

	var historyCount int
	if err := db.QueryRow(`SELECT COUNT(1) FROM schema_migration_history`).Scan(&historyCount); err != nil {
		t.Fatalf("count history rows: %v", err)
	}
	if historyCount != 3 {
		t.Fatalf("expected 3 history rows after late merge, got %d", historyCount)
	}

	var version uint64
	var dirty bool
	if err := db.QueryRow(`SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&version, &dirty); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if version != 20260403010000 || dirty {
		t.Fatalf("expected current version to stay at highest applied version 20260403010000 clean, got version=%d dirty=%v", version, dirty)
	}
}

func TestRunnerDownAllowsInitialMigrationToDropHistoryTable(t *testing.T) {
	migrationsDir := filepath.Join(t.TempDir(), "migrations")
	if err := os.MkdirAll(migrationsDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations dir: %v", err)
	}

	writeMigrationPair(t, migrationsDir, "20260401010000_init_schema", `
CREATE TABLE IF NOT EXISTS schema_migration_history (
  version bigint NOT NULL PRIMARY KEY,
  name varchar(255) NOT NULL DEFAULT '',
  applied_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS sample_items (
  id integer PRIMARY KEY
);
`, `
DROP TABLE IF EXISTS sample_items;
DROP TABLE IF EXISTS schema_migration_history;
`)

	dbPath := filepath.Join(t.TempDir(), "acl.db")
	runner, err := NewRunner("sqlite", dbPath, migrationsDir)
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	defer runner.Close()

	if err := runner.Up(0); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if err := runner.Down(1); err != nil {
		t.Fatalf("Down: %v", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	defer db.Close()

	var stateCount int
	if err := db.QueryRow(`SELECT COUNT(1) FROM schema_migrations`).Scan(&stateCount); err != nil {
		t.Fatalf("count schema_migrations rows: %v", err)
	}
	if stateCount != 0 {
		t.Fatalf("expected schema_migrations to be empty after down to zero, got %d rows", stateCount)
	}
}

func writeMigrationPair(t *testing.T, dir, base, upSQL, downSQL string) {
	t.Helper()

	upPath := filepath.Join(dir, base+".up.sql")
	if err := os.WriteFile(upPath, []byte("-- +migrate Up\n\n"+strings.TrimSpace(upSQL)+"\n"), 0o644); err != nil {
		t.Fatalf("write up migration %s: %v", upPath, err)
	}

	downPath := filepath.Join(dir, base+".down.sql")
	if err := os.WriteFile(downPath, []byte("-- +migrate Down\n\n"+strings.TrimSpace(downSQL)+"\n"), 0o644); err != nil {
		t.Fatalf("write down migration %s: %v", downPath, err)
	}
}
