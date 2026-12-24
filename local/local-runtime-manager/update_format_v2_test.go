package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

var (
	coreFixtureOnce  sync.Once
	coreFixtureBytes []byte
	coreFixtureErr   error
	// Preserve the caller's Go cache settings before TestMain isolates HOME.
	coreFixtureBuildEnv = append(os.Environ(), "GOWORK=off", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
)

func generateCoreFormatFixture(t *testing.T) ([]byte, error) {
	t.Helper()
	dir, err := os.MkdirTemp("", "lazymind-core-update-fixture-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	coreDir := filepath.Join("..", "..", "backend", "core")
	binary := executablePath(dir, "update-format-producer")
	build := exec.Command(executablePath(filepath.Join(runtime.GOROOT(), "bin"), "go"),
		"build", "-mod=readonly", "-o", binary, "./testdata/update-format-producer")
	build.Dir = coreDir
	build.Env = coreFixtureBuildEnv
	started := time.Now()
	if output, err := build.CombinedOutput(); err != nil {
		t.Logf("build Core SQLite fixture producer: %s", output)
		return nil, err
	}
	buildTime := time.Since(started)

	filename := filepath.Join(dir, "core.db")
	generate := exec.Command(binary, filename)
	generate.Dir = coreDir
	started = time.Now()
	if output, err := generate.CombinedOutput(); err != nil {
		t.Logf("generate Core SQLite fixture: %s", output)
		return nil, err
	}
	t.Logf("Core SQLite fixture: build %s, generate %s", buildTime.Round(time.Millisecond), time.Since(started).Round(time.Millisecond))
	return os.ReadFile(filename)
}

func actualUpdateFormatFixture(t *testing.T, version int) *updateStateFixture {
	t.Helper()
	f := newUpdateStateFixtureLayout(t)
	coreFixtureOnce.Do(func() {
		coreFixtureBytes, coreFixtureErr = generateCoreFormatFixture(t)
	})
	if coreFixtureErr != nil {
		t.Fatalf("prepare Core SQLite fixture: %v", coreFixtureErr)
	}
	for family, filename := range f.cfg.UpdateStorage.Databases {
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if family == "core" {
			if err := os.WriteFile(filename, coreFixtureBytes, 0600); err != nil {
				t.Fatal(err)
			}
		}
		database, err := sql.Open("sqlite", filename)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = database.Close() })
		database.SetMaxOpenConns(1)
		if err := database.Ping(); err != nil {
			t.Fatal(err)
		}
		f.databases[family] = database
		if family == "core" {
			continue
		}
		var captured struct {
			Producer string
			Shape    updateDatabaseShape
		}
		raw, err := os.ReadFile(filepath.Join("testdata", "update-format", family+".json"))
		if err != nil || json.Unmarshal(raw, &captured) != nil || captured.Producer == "" {
			t.Fatalf("read actual %s producer fixture: %v", family, err)
		}
		transaction, err := database.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer transaction.Rollback()
		rank := map[string]int{"table": 0, "index": 1, "view": 2, "trigger": 3}
		sort.SliceStable(captured.Shape.Schema, func(i, j int) bool {
			a, b := captured.Shape.Schema[i], captured.Shape.Schema[j]
			if rank[a.Type] != rank[b.Type] {
				return rank[a.Type] < rank[b.Type]
			}
			return a.Name < b.Name
		})
		for _, entry := range captured.Shape.Schema {
			var exists int
			if err := transaction.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE name = ?", entry.Name).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			// FTS creates its shadow tables; never create a second copy.
			if exists != 0 {
				continue
			}
			if _, err := transaction.Exec(entry.SQL); err != nil {
				t.Fatalf("restore %s object %s: %v", family, entry.Name, err)
			}
		}
		if err := transaction.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	st, err := readRuntimeState(f.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	// Version 1 retains the legacy exact-instance measurement contract.
	// Version 2 delegates database migrations to each service.
	f.cfg.UpdateStorage.Version = version
	st.Config.UpdateStorage.Version = version
	if err := writeRuntimeState(f.paths.StateFile, st); err != nil {
		t.Fatal(err)
	}
	return f
}

func mutateActualSegmentStore(t *testing.T, f *updateStateFixture, action string) {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-I", "-B", filepath.Join("testdata", "update-format", "producer.py"),
		repo, "segments", f.cfg.UpdateStorage.Databases["segments"], action)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("real pinned SQLiteStore %s: %v\n%s", action, err, output)
	}
}

func setActualFixtureRAG(t *testing.T, f *updateStateFixture, revision string) {
	t.Helper()
	entry := pythonComponent{
		ID: "rag", Revision: revision, SHA256: strings.Repeat("b", 64),
		BaseFingerprint: strings.Repeat("c", 64), Platform: runtime.GOOS,
		Arch: runtime.GOARCH, PythonABI: "cp311", Packages: map[string]string{"fixture-package": "1"},
	}
	write := func(filename string, value any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.paths.ResourcesRoot, "config", "python-components.json"),
		pythonComponentCatalog{SchemaVersion: 1, Platform: entry.Platform, Arch: entry.Arch, Components: map[string]pythonComponent{"rag": entry}})
	dir := filepath.Join(f.paths.RuntimeRoot, "deps", "python-components", "rag", revision)
	if err := os.MkdirAll(filepath.Join(dir, "site-packages"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "bundle-manifest.json"), entry)
	if err := os.WriteFile(filepath.Join(dir, ".ready"), []byte(entry.SHA256), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := readRuntimeState(f.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	st.Config.Algorithm.RAGDisabled = false
	if err := writeRuntimeState(f.paths.StateFile, st); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateFormatV2ActualCollectionsDoNotChangeFormat(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	setActualFixtureRAG(t, f, strings.Repeat("a", 64))
	before := f.measure(t).DataProfile
	for _, action := range []string{
		"write:col_finechunk", "write:col_coarsechunk",
		"drop:col_finechunk", "drop:col_coarsechunk",
	} {
		mutateActualSegmentStore(t, f, action)
		if got := f.measure(t).DataProfile; got != before {
			t.Fatalf("normal operation %s changed format: %s -> %s", action, before, got)
		}
	}
}

func TestUpdateFormatV2OptionalRAGIsNotPartOfDataFormat(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	before := f.measure(t).DataProfile
	setActualFixtureRAG(t, f, strings.Repeat("a", 64))
	if got := f.measure(t); got.DataProfile != before || got.Components["rag"] != strings.Repeat("a", 64) {
		t.Fatalf("RAG must be measured separately from format: %+v", got)
	}
}

func TestUpdateFormatV2MeasuresExternalClusterSeparately(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	setActualFixtureRAG(t, f, strings.Repeat("a", 64))
	before := f.measure(t)
	filename := filepath.Join(f.paths.ResourcesRoot, "config", "python-components.json")
	raw, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	var catalog pythonComponentCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	cluster := catalog.Components["rag"]
	cluster.ID = "cluster"
	cluster.Revision = strings.Repeat("d", 64)
	cluster.SHA256 = strings.Repeat("e", 64)
	cluster.Tag = strings.Repeat("f", 64)
	cluster.Packages = map[string]string{"umap-learn": "0.5.7"}
	cluster.CatalogURL = "https://fixture.invalid/cluster/components.json"
	catalog.Components["cluster"] = cluster
	writeJSON := func(filename string, value any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, state := range []string{"not-installed", "installed", "damaged"} {
		t.Run(state, func(t *testing.T) {
			writeJSON(filename, catalog)
			if state != "not-installed" {
				dir := filepath.Join(f.paths.RuntimeRoot, "deps", "python-components", cluster.ID, cluster.Revision)
				if err := os.MkdirAll(filepath.Join(dir, "site-packages"), 0700); err != nil {
					t.Fatal(err)
				}
				writeJSON(filepath.Join(dir, "bundle-manifest.json"), cluster)
				writeJSON(filepath.Join(filepath.Dir(dir), "catalog-"+cluster.Tag+".json"), cluster)
				marker := cluster.SHA256
				if state == "damaged" {
					marker = "wrong hash"
				}
				if err := os.WriteFile(filepath.Join(dir, ".ready"), []byte(marker), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := measureDesktopUpdateState(t.Context(), f.cfg, f.paths)
			if state == "damaged" {
				if desktopupdate.ErrorCode(err) != "component_state_unknown" || got.DataProfile != "" {
					t.Fatalf("strict component measurement missed damaged Cluster: %+v, %v", got, err)
				}
				app, err := measureDesktopUpdateStateForRelease(t.Context(), f.cfg, f.paths, "fixture", false)
				if err != nil || app.Dirty || app.DataProfile != before.DataProfile || len(app.Components) != 0 {
					t.Fatalf("damaged Cluster prevented measuring the business data for App update: %+v, %v", app, err)
				}
				return
			}
			if err != nil || got.DataProfile != before.DataProfile || got.Components["rag"] != before.Components["rag"] {
				t.Fatalf("cluster changed or hid the existing valid format: %+v, %v", got, err)
			}
			if state == "not-installed" && (got.Components["cluster"] != "" || len(got.ComponentMetadata) != 1) {
				t.Fatalf("cluster catalog entry was treated as an active installation: %+v", got)
			}
			if state == "installed" && (got.Components["cluster"] != cluster.Revision || got.ComponentMetadata["cluster"].SHA256 != cluster.SHA256) {
				t.Fatalf("installed cluster identity was lost: %+v", got)
			}
		})
	}
}

func TestUpdateFormatV2RowsAndLegalOptionalAbsenceDoNotChangeFormat(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	before := f.measure(t).DataProfile
	if _, err := f.databases["core-state"].Exec("INSERT INTO state_kv(key,value,expires_at) VALUES ('fixture','synthetic',0)"); err != nil {
		t.Fatal(err)
	}
	for _, family := range []string{"scan", "scan-state"} {
		if err := f.databases[family].Close(); err != nil {
			t.Fatal(err)
		}
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(f.cfg.UpdateStorage.Databases[family] + suffix); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	if got := f.measure(t).DataProfile; got != before {
		t.Fatalf("row/optional-presence changed format: %s -> %s", before, got)
	}
}

func TestUpdateFormatV2ServiceOwnedSchemas(t *testing.T) {
	for _, family := range []string{"core", "core-state", "auth", "auth-state", "scan", "scan-state", "channel", "lazyllm", "segments"} {
		t.Run(family, func(t *testing.T) {
			f := actualUpdateFormatFixture(t, 2)
			before := f.measure(t).DataProfile
			if before != "format-v2-"+hexDigest([]byte(`{"version":2,"migration":"service"}`)) {
				t.Errorf("expected the service migration protocol, got %q", before)
			}
			db := f.databases[family]
			exec := func(statement string) {
				t.Helper()
				if _, err := db.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			exec("CREATE TABLE extra (id INTEGER, note TEXT); INSERT INTO extra VALUES (42, 'saved')")

			if family == "core" {
				exec("UPDATE schema_migration_history SET name='alternate_history' WHERE version=(SELECT MIN(version) FROM schema_migration_history)")
				exec("ALTER TABLE conversations ADD COLUMN existing_flag INTEGER")
			}
			state, err := measureDesktopUpdateState(t.Context(), f.cfg, f.paths)
			if err != nil || state.Dirty || state.DataProfile != before {
				t.Errorf("discovery blocked by local structure: %+v %v", state, err)
			}
			got, dirty, err := inspectStoredUpdateFormat(t.Context(), f.cfg.UpdateStorage, true)
			if err != nil || dirty || got != before {
				t.Errorf("target blocked by local structure: %q %v %v", got, dirty, err)
			}
			var value string
			if err := db.QueryRow("SELECT note FROM extra WHERE id=42").Scan(&value); err != nil || value != "saved" {
				t.Fatalf("update check changed stored data: %q %v", value, err)
			}
		})
	}
}

func TestUpdateFormatV2LeavesMigrationHistoryToCore(t *testing.T) {
	for _, tc := range []struct{ name, change, probe string }{
		{"missing history", "DROP TABLE schema_migration_history", "SELECT NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='schema_migration_history')"},
		{"dirty", "UPDATE schema_migrations SET dirty=1", "SELECT dirty FROM schema_migrations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := actualUpdateFormatFixture(t, 2)
			profile := f.measure(t).DataProfile
			db := f.databases["core"]
			_, err := db.Exec(tc.change)
			requireOwnerFixture(t, err)
			state, err := measureDesktopUpdateState(t.Context(), f.cfg, f.paths)
			if err != nil || state.Dirty || state.DataProfile != profile {
				t.Errorf("discovery inspected migration state: %+v %v", state, err)
			}
			got, dirty, err := inspectStoredUpdateFormat(t.Context(), f.cfg.UpdateStorage, true)
			if err != nil || dirty || got != profile {
				t.Errorf("target inspected migration state: %q %v %v", got, dirty, err)
			}
			var unchanged bool
			if err := db.QueryRow(tc.probe).Scan(&unchanged); err != nil || !unchanged {
				t.Fatalf("update check changed migration state: %v", err)
			}
		})
	}
}

func TestUpdateFormatV2StorageBinding(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	storage := cloneUpdateStorage(f.cfg.UpdateStorage)
	storage.Databases["auth"] = storage.Databases["core"]
	if value, _, err := inspectStoredUpdateFormat(t.Context(), storage, true); err == nil || value != "" {
		t.Fatal("accepted overlapping database paths")
	}
}

func TestLegacyActualProducerShowsWhyV2IsRequired(t *testing.T) {
	f := actualUpdateFormatFixture(t, 1)
	setActualFixtureRAG(t, f, strings.Repeat("a", 64))
	before := f.measure(t).DataProfile
	mutateActualSegmentStore(t, f, "write:col_finechunk")
	if after := f.measure(t).DataProfile; before == after {
		t.Fatal("legacy control no longer represents the frozen exact instance hash")
	}
	// This is a provenance/control check; v2 must keep this operation stable.
}
