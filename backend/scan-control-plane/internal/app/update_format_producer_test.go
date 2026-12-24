package app

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	scanstate "github.com/lazymind/scan_control_plane/internal/state"
	sourcestore "github.com/lazymind/scan_control_plane/internal/store/source"
)

func TestScanOwnersInitializeTheirStores(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "scan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sourcestore.NewSQLRepositoryWithDriver("sqlite", db).AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("SELECT binding_id FROM source_bindings LIMIT 0"); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(root, "scan-state.db")
	state, err := scanstate.NewSQLiteStore(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	stateDB, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	defer stateDB.Close()
	if _, err := stateDB.Exec("SELECT 1 FROM state_kv LIMIT 0"); err != nil {
		t.Fatal(err)
	}
}
