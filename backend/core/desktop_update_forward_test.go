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
	for _, name := range []string{"preserves conversation", "extra table", "failed migration"} {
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
			if name == "extra table" {
				if _, err := db.Exec("CREATE TABLE unexpected_target_object (id INTEGER)"); err != nil {
					t.Fatal(err)
				}
			}
			if name == "failed migration" {
				if _, err := db.Exec("UPDATE schema_migrations SET dirty = 1"); err != nil {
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
					if name != "failed migration" || exitErr == nil || ctx.Err() != nil || !strings.Contains(string(log), "dirty database version") {
						t.Fatalf("Core exited before ready: %v: %s", exitErr, log)
					}
					var dirty bool
					if err := db.QueryRow("SELECT dirty FROM schema_migrations").Scan(&dirty); err != nil || !dirty {
						t.Fatalf("migration failure was cleared: dirty=%v err=%v", dirty, err)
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
				if name == "failed migration" {
					t.Fatal("Core became ready after a failed migration")
				}
				var dirty bool
				if err := db.QueryRow("SELECT dirty FROM schema_migrations").Scan(&dirty); err != nil || dirty {
					t.Fatalf("Core became ready with dirty migration: dirty=%v err=%v", dirty, err)
				}
				if _, err := db.Exec("SELECT report_version FROM external_chat_hosts LIMIT 0"); err != nil {
					t.Fatalf("Core became ready before the target migration: %v", err)
				}
				if name == "extra table" {
					if _, err := db.Exec("SELECT id FROM unexpected_target_object"); err != nil {
						t.Fatal(err)
					}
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
