package mcpbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"lazymind/agentconnector/internal/coreapi"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/workflowhost"
	"lazymind/agentconnector/internal/workflowmcp"
)

func TestCodexEvidenceRequiresBoundHostWithoutLoadingPanel(t *testing.T) {
	home, profile := t.TempDir(), t.TempDir()
	bound := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/core/workflow-sessions/run/control" || r.URL.Query().Get("view") != "control" {
			t.Errorf("evidence must not load the full panel: %s %s", r.Method, r.URL)
			http.Error(w, "panel unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"control": map[string]any{
			"binding": map[string]any{"bound": bound, "provider": "codex", "driver_session_id": "parent"},
		}}})
	}))
	defer server.Close()
	store, err := credentials.NewStore(home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(credentials.Credentials{ServerURL: server.URL, AccessToken: "access", RefreshToken: "refresh"}); err != nil {
		t.Fatal(err)
	}
	account, err := store.AccountScope()
	if err != nil {
		t.Fatal(err)
	}
	pair, err := workflowhost.EnsureForProvider(home, "codex", profile, account)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", profile)
	t.Setenv("LAZYMIND_WORKFLOW_PAIRING_FILE", filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json"))
	api, err := coreapi.New(store)
	if err != nil {
		t.Fatal(err)
	}
	bridge := &Bridge{home: home, api: api}
	for _, value := range []bool{false, true} {
		bound = value
		evidence, headers, err := bridge.codexExecutionEvidence(t.Context(), workflowmcp.CompleteInput{SessionID: "run", ExecutionID: "attempt"})
		want := "native evidence requires this run's paired Codex host"
		if bound {
			want = "native worker identity is required"
		}
		if evidence != nil || headers != nil || err == nil || err.Error() != want {
			t.Fatalf("binding or worker validation bypassed: evidence=%v err=%v", evidence, err)
		}
	}
}

func TestCodexBindingUsesCurrentAccountAndProfilePairing(t *testing.T) {
	home, profile := t.TempDir(), t.TempDir()
	calls := 0
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/core/workflow-sessions/run-1/host-binding" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&received)
		_, _ = w.Write([]byte(`{"control":{}}`))
	}))
	defer server.Close()
	store, _ := credentials.NewStore(home, "")
	if err := store.Save(credentials.Credentials{ServerURL: server.URL, AccessToken: "access", RefreshToken: "refresh"}); err != nil {
		t.Fatal(err)
	}
	account, err := store.AccountScope()
	if err != nil {
		t.Fatal(err)
	}
	pair, err := workflowhost.EnsureForProvider(home, "codex", profile, account)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", profile)
	t.Setenv("LAZYMIND_WORKFLOW_PAIRING_FILE", filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json"))
	api, _ := coreapi.New(store)
	bridge := &Bridge{home: home, api: api}
	if err := bridge.bindCodexController(context.Background(), "run-1", "thread-1"); err != nil {
		t.Fatal(err)
	}
	if received["provider"] != "codex" || received["driver_session_id"] != "thread-1" || received["connector_id"] != pair.ConnectorID || received["credential"] != pair.Token {
		t.Fatal("binding did not use paired identity")
	}
	if runtime.GOOS != "windows" {
		path := filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json")
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if err := bridge.bindCodexController(context.Background(), "run-1", "thread-1"); err == nil {
			t.Fatal("accepted a publicly readable POSIX pairing file")
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LAZYMIND_WORKFLOW_PAIRING_FILE", t.TempDir())
	if err := bridge.bindCodexController(context.Background(), "run-1", "thread-1"); err == nil {
		t.Fatal("accepted a directory as a pairing file")
	}
	t.Setenv("LAZYMIND_WORKFLOW_PAIRING_FILE", filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json"))
	t.Setenv("CODEX_HOME", t.TempDir())
	if err := bridge.bindCodexController(context.Background(), "run-1", "thread-1"); err == nil {
		t.Fatal("accepted wrong profile")
	}
	t.Setenv("CODEX_HOME", profile)
	if err := workflowhost.Disable(home, pair.ConnectorID); err != nil {
		t.Fatal(err)
	}
	if err := bridge.bindCodexController(context.Background(), "run-1", "thread-1"); err == nil {
		t.Fatal("accepted disabled pairing")
	}
	if calls != 1 {
		t.Fatalf("unexpected bind calls: %d", calls)
	}
}
