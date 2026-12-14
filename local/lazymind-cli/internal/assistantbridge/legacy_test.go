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
)

func TestLegacyReleaseOnlyTouchesItsOwnRegistration(t *testing.T) {
	const origin = "http://127.0.0.1:8080"
	for _, tc := range []struct {
		name, scope, version  string
		stopping, browserOnly bool
		serverURL             string
		wantCalls             int32
		wantError             string
	}{
		{name: "stop leaves other owner running", stopping: true, scope: "local", version: "v12", wantCalls: 1},
		{name: "upgrade blocked by another owner", scope: "local", version: "v12", wantError: "stop other deployments"},
		{name: "wrong deployment preserved", stopping: true, scope: "compose", version: "v12", wantError: "cannot verify"},
		{name: "unverifiable v9", stopping: true, scope: "local", version: "v9", wantError: "unsupported previous Assistant Bridge protocol"},
		{name: "unverifiable v10", stopping: true, scope: "local", version: "v10", wantError: "unsupported previous Assistant Bridge protocol"},
		{name: "unverifiable v11", stopping: true, scope: "local", version: "v11", wantError: "unsupported previous Assistant Bridge protocol"},
		{name: "browser-only start offers recovery", scope: "local", version: "v12", browserOnly: true, serverURL: origin, wantError: "only a browser registration remains"},
		{name: "browser-only stop offers recovery", stopping: true, scope: "local", version: "v12", browserOnly: true, serverURL: origin, wantError: "only a browser registration remains"},
		{name: "another browser origin gets no recovery hint", scope: "local", version: "v12", browserOnly: true, serverURL: "http://127.0.0.1:8081", wantError: "another deployment owns"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setDirectTestHome(t)
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.LocalBridgeProfile)
			root := os.Getenv("LAZYMIND_HOME")
			client, err := currentClient(ClientOptions{ID: "first", ServerURL: tc.serverURL})
			if err != nil {
				t.Fatal(err)
			}
			owners := map[string]ClientOptions{"first": client, "second": {ID: "second", Home: root}}
			if tc.browserOnly {
				id := "browser:origin:" + origin
				owners = map[string]ClientOptions{id: {ID: id, Home: client.Home, ServerURL: origin}}
			}
			registry := filepath.Join(root, "bridge-clients.json")
			saved, _ := json.Marshal(owners)
			if err := os.WriteFile(registry, saved, 0600); err != nil {
				t.Fatal(err)
			}
			token, err := bridgeControlToken(root)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/health" && r.Header.Get(managementHeader) == "" {
					writeJSON(w, http.StatusOK, map[string]any{"service": bridgeProduct, "home": root, "platform": runtime.GOOS,
						"isolated": false, "version": tc.version, "scope": tc.scope})
					return
				}
				calls.Add(1)
				var released ClientOptions
				if r.URL.Path != "/v1/clients/release" || r.Header.Get(managementHeader) != token ||
					json.NewDecoder(r.Body).Decode(&released) != nil || released != client {
					t.Error("unexpected legacy control request")
				}
				writeJSON(w, http.StatusOK, map[string]any{"running": true, "remaining_clients": 1})
			}))
			defer server.Close()
			endpoint := connectorconfig.BridgeEndpoint{URL: server.URL, Broker: server.URL}
			if err := connectorconfig.WriteBridgeEndpoint(root, endpoint); err != nil {
				t.Fatal(err)
			}
			if tc.stopping && !tc.browserOnly {
				status, err := migrateLegacy(t.Context(), ClientOptions{ID: "unknown", Home: root}, true)
				verified := tc.scope == "local" && tc.version == "v12"
				if verified && (err != nil || status == nil || !status.Running || status.Released) || !verified && err == nil {
					t.Fatalf("unexpected unknown-owner result %v, %v", status, err)
				}
			}
			handled, err := migrateLegacy(t.Context(), client, tc.stopping)
			if calls.Load() != tc.wantCalls || (err != nil) != (tc.wantError != "") || err != nil && !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("calls %d, handled %v, err %v", calls.Load(), handled, err)
			}
			if err == nil && (handled == nil || !handled.Released || !handled.Running || handled.RemainingClients == nil || *handled.RemainingClients != 1) {
				t.Fatalf("lost the previous service's release result: %+v", handled)
			}
			if tc.browserOnly {
				after, readErr := os.ReadFile(registry)
				oldReceipt, endpointErr := connectorconfig.ReadBridgeEndpoint(root)
				if readErr != nil || string(after) != string(saved) || endpointErr != nil || oldReceipt.Broker != endpoint.Broker {
					t.Fatalf("browser-only migration changed the legacy registry or endpoint: %v, %v", readErr, endpointErr)
				}
				if tc.serverURL == origin && !strings.Contains(err.Error(), "while the old service is running") {
					t.Fatalf("browser-only recovery did not explain the upgrade order: %v", err)
				}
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
