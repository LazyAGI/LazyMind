package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazymind/core/migrate"
)

// Start the regular Core entry point with a real earlier migration and a saved
// conversation. Ready must mean the on-disk target schema is already usable.
func TestDesktopUpdateForwardCoreMigratesBeforeReady(t *testing.T) {
	for _, drift := range []bool{false, true} {
		name := "preserves conversation"
		if drift {
			name = "rejects unexpected target schema"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "core.db")
			runner, err := migrate.NewRunner("sqlite", path, "migrations")
			if err != nil {
				t.Fatal(err)
			}
			if err := runner.Up(1); err != nil {
				t.Fatal(err)
			}
			if err := runner.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			_, err = db.Exec("INSERT INTO conversations (id,create_user_id,create_user_name,created_at,updated_at) VALUES ('forward-test','owner','saved conversation',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
			if err != nil {
				t.Fatal(err)
			}
			if drift {
				if _, err := db.Exec("CREATE TABLE unexpected_target_object (id INTEGER)"); err != nil {
					t.Fatal(err)
				}
			}
			statePath := filepath.Join(dir, "core-state.db")
			storage, err := json.Marshal(map[string]any{"version": 2, "databases": map[string]string{"core": path, "core-state": statePath}})
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := listener.Addr().String()
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				t.Fatal(err)
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			logfile, err := os.Create(filepath.Join(dir, "core.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer logfile.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestComponentMaintenanceEntrypointChild$")
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"), "SystemRoot=" + os.Getenv("SystemRoot"), "HOME=" + dir, "USERPROFILE=" + dir,
				"LAZYMIND_UNIT_COMPONENT_ENTRY=1", "LAZYMIND_UNIT_CORE_BOOTSTRAP_ENTRY=1",
				"LAZYMIND_UPDATE_BOOTSTRAP_TRANSACTION=" + strings.Repeat("a", 32), "LAZYMIND_UPDATE_BOOTSTRAP_OWNER=fixture-owner",
				"LAZYMIND_UPDATE_BOOTSTRAP_STORAGE=" + string(storage), "LAZYMIND_UPDATE_BOOTSTRAP_FORWARD=1",
				"LAZYMIND_RUNTIME_MODE=local", "LAZYMIND_RUNTIME_ROOT=" + dir, "ACL_DB_DRIVER=sqlite", "ACL_DB_DSN=" + path,
				"LAZYMIND_STATE_BACKEND=sqlite", "LAZYMIND_STATE_SQLITE_PATH=" + statePath,
				"LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN=fixture-token", "LAZYMIND_CORE_HOST=127.0.0.1", "LAZYMIND_CORE_PORT=" + port,
			}
			cmd.Stdout, cmd.Stderr = logfile, logfile
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var exitErr error
			go func() { exitErr = cmd.Wait(); close(done) }()
			defer func() { cancel(); <-done }()
			client := &http.Client{Timeout: 250 * time.Millisecond}
			for {
				select {
				case <-done:
					log, _ := os.ReadFile(logfile.Name())
					if !drift || exitErr == nil || ctx.Err() != nil || !strings.Contains(string(log), "update_bootstrap_invalid") {
						t.Fatalf("Core exited before ready: %v: %s", exitErr, log)
					}
					// An early rejection before the migrator ran would also produce this error.
					var count int
					if err := db.QueryRow("SELECT count(*) FROM schema_migration_history").Scan(&count); err != nil || count <= 1 {
						t.Fatalf("target was rejected before existing migrations ran: history=%d err=%v", count, err)
					}
					return
				case <-time.After(50 * time.Millisecond):
				}
				response, err := client.Get("http://" + addr + "/health")
				if err != nil {
					continue
				}
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
				if response.StatusCode != http.StatusOK {
					continue
				}
				if drift {
					t.Fatal("Core became ready with unexpected target schema")
				}
				if err := verifyBootstrapDatabase(ctx, path, expectedCoreFormatSHA, true, false); err != nil {
					t.Fatalf("Core became ready before target schema verification: %v", err)
				}
				var saved string
				if err := db.QueryRow("SELECT create_user_name FROM conversations WHERE id='forward-test'").Scan(&saved); err != nil || saved != "saved conversation" {
					t.Fatalf("saved conversation after update: %q err=%v", saved, err)
				}
				return
			}
		})
	}
}
