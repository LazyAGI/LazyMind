package assistantbridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
)

func TestLegacyReleaseOnlyTouchesItsOwnRegistration(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stopping  bool
		scope     string
		wantCalls int32
	}{
		{"stop leaves other owner running", true, "local", 1},
		{"upgrade blocked by another owner", false, "local", 0},
		{"wrong deployment preserved", true, "compose", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
			client := ClientOptions{ID: "first", Home: home}
			owners, _ := json.Marshal(map[string]ClientOptions{"first": client, "second": {ID: "second", Home: home}})
			if err := os.WriteFile(filepath.Join(home, "bridge-clients.json"), owners, 0600); err != nil {
				t.Fatal(err)
			}
			token, err := bridgeControlToken(home)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/health" {
					writeJSON(w, 200, map[string]any{"service": bridgeProduct, "home": home, "platform": runtime.GOOS,
						"isolated": false, "version": "v12", "scope": tc.scope})
					return
				}
				calls.Add(1)
				var released ClientOptions
				if r.URL.Path != "/v1/clients/release" || r.Header.Get(managementHeader) != token ||
					json.NewDecoder(r.Body).Decode(&released) != nil || released != client {
					t.Error("unexpected legacy control request")
				}
				writeJSON(w, 200, map[string]any{"running": true, "remaining_clients": 1})
			}))
			defer server.Close()
			if err := connectorconfig.WriteBridgeEndpoint(home, connectorconfig.BridgeEndpoint{URL: server.URL, Broker: server.URL}); err != nil {
				t.Fatal(err)
			}
			if tc.stopping {
				unknown := ClientOptions{ID: "unknown", Home: home}
				status, err := migrateLegacy(t.Context(), unknown, true)
				if tc.scope == "local" && (err != nil || status == nil || !status.Running || status.Released) || tc.scope != "local" && err == nil {
					t.Fatalf("unexpected unknown-owner result %v, %v", status, err)
				}
			}
			handled, err := migrateLegacy(t.Context(), client, tc.stopping)
			if calls.Load() != tc.wantCalls || (err == nil) != (tc.wantCalls == 1) {
				t.Fatalf("calls %d, handled %v, err %v", calls.Load(), handled, err)
			}
			if err == nil && (handled == nil || !handled.Released || !handled.Running || handled.RemainingClients == nil || *handled.RemainingClients != 1) {
				t.Fatalf("lost the previous service's release result: %+v", handled)
			}
		})
	}
}

func TestUnpublishedLegacyListenerIsPreserved(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "local-bridge")
	if err := os.MkdirAll(filepath.Join(root, "bridge", "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get(managementHeader) != "" {
			writes.Add(1)
		}
		writeJSON(w, 200, map[string]any{"service": bridgeProduct, "scope": "local", "isolated": false,
			"platform": runtime.GOOS, "version": "v12", "home": root})
	}))
	defer old.Close()
	for _, stop := range []bool{false, true} {
		result, err := migrateLegacy(t.Context(), ClientOptions{ID: "fixture", Home: root}, stop, old.Listener.Addr().String())
		if err == nil || result != nil || writes.Load() != 0 {
			t.Fatalf("stop=%t, result=%v, err=%v, control requests=%d", stop, result, err, writes.Load())
		}
	}
}

func TestPruneOnlyUnreferencedDirectBuilds(t *testing.T) {
	home := t.TempDir()
	if runtime.GOOS != "windows" {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(home, alias); err != nil {
			t.Fatal(err)
		}
		home = alias
	}
	stage := func(c string) string {
		dir := filepath.Join(home, "bridge", "bin", strings.Repeat(c, 64))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	current, previous, target, stale, legacy := stage("a"), stage("b"), stage("c"), stage("d"), stage("e")
	for _, dir := range []string{previous, target, stale} {
		if err := os.WriteFile(filepath.Join(dir, ".direct-build"), []byte(filepath.Base(dir)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(target, "lazymind")
	if err := os.WriteFile(executable, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := connectorlauncher.Publish(t.Context(), home, executable); err != nil {
		t.Fatal(err)
	}
	pruneStagedBuilds(home, filepath.Base(current), filepath.Base(previous))
	for _, dir := range []string{current, previous, target, legacy, stale} {
		if _, err := os.Stat(dir); dir == stale && !os.IsNotExist(err) || dir != stale && err != nil {
			t.Errorf("unexpected build retention for %s: %v", dir, err)
		}
	}
}
