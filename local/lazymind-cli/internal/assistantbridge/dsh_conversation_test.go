package assistantbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazymind/agentconnector/internal/chatagent"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/workflowhost"
)

func TestDSHConversationRelaysOnlyWithCurrentAccountAndPairedProfile(t *testing.T) {
	type catalogRequest struct {
		Access   *bool  `json:"session_access_enabled"`
		HostID   string `json:"host_id"`
		Sessions []chatagent.NativeSession
		Visible  []string `json:"visible_thread_ids"`
	}
	var received catalogRequest
	uploadStarted := make(chan struct{})
	finishUpload := make(chan struct{})
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/core/external-chat/providers/deepseek-harness/sessions:sync" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		received = catalogRequest{}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		if len(received.Sessions) == 1 && received.Sessions[0].ThreadID == "in-flight" {
			close(uploadStarted)
			<-finishUpload
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"updated":1,"rejected":0}`))
	}))
	defer upstream.Close()
	home := t.TempDir()
	s := newTestServer(t, home)
	if err := s.store.Save(credentials.Credentials{ServerURL: upstream.URL, AccessToken: "test", RefreshToken: "refresh", SavedAt: float64(time.Now().Unix()), ExpiresIn: 3600}); err != nil {
		t.Fatal(err)
	}
	scope, err := s.store.AccountScope()
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(home, "desktop")
	pair, err := workflowhost.Ensure(home, profile, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connectorconfig.Save(connectorconfig.Config{Version: 1, Home: home, Provider: pair.Provider, HostID: "real-host", Profile: profile, Controlled: true, PairingFile: filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json")}); err != nil {
		t.Fatal(err)
	}
	body := `{"thread_id":"root","host_id":"spoof","execution_host_id":"spoof","can_resume":true,"cwd":"/testing/project","display_name":"topic","turns":[{"turn_id":"m1","user":"hello","assistant":"answer"}]}`
	submit := func(token, payload string) int {
		req := httptest.NewRequest(http.MethodPost, "/v1/workflow-host/conversation", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-LazyMind-Connector-Id", pair.ConnectorID)
		resp := httptest.NewRecorder()
		s.routes().ServeHTTP(resp, req)
		return resp.Code
	}
	accessRevision := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/workflow-host/conversation", nil)
		req.Header.Set("Authorization", "Bearer "+pair.Token)
		req.Header.Set("X-LazyMind-Connector-Id", pair.ConnectorID)
		resp := httptest.NewRecorder()
		s.routes().ServeHTTP(resp, req)
		var access struct {
			Revision *string `json:"revision"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &access); resp.Code != 200 || err != nil || access.Revision == nil {
			t.Fatalf("bad access response: status=%d body=%s", resp.Code, resp.Body.String())
		}
		return *access.Revision
	}
	// Simulate a filesystem that records both activations in the same clock tick.
	setSameMarkerTime := func() {
		t.Helper()
		stamp := time.Unix(1_700_000_000, 0)
		if err := os.Chtimes(filepath.Join(home, "executor-policy", pair.Provider+".enabled"), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if accessRevision() != "" {
		t.Fatal("MCP pairing alone must not grant transcript access")
	}
	if status := submit("wrong", body); status != 403 || calls != 0 {
		t.Fatalf("invalid credential: status=%d upstream=%d", status, calls)
	}
	if status := submit(pair.Token, body); status != http.StatusForbidden || calls != 0 {
		t.Fatalf("pairing alone must not import history: status=%d upstream=%d", status, calls)
	}
	if status := submit(pair.Token, `{"visible_thread_ids":[]}`); status != http.StatusForbidden || calls != 0 {
		t.Fatalf("disabled executor must not reconcile native history: status=%d upstream=%d", status, calls)
	}
	if _, err := SetExecutorEnabled(t.Context(), s.policy, s.store, pair.Provider, true); err != nil {
		t.Fatal(err)
	}
	if status := submit(pair.Token, body); status != 200 || calls != 1 || received.HostID != "real-host" || len(received.Sessions) != 1 {
		t.Fatalf("valid credential: status=%d upstream=%d", status, calls)
	}
	setSameMarkerTime()
	enabledRevision := accessRevision()
	if enabledRevision == "" {
		t.Fatal("enabled executor must allow polling for native conversations")
	}
	record := received.Sessions[0]
	if record.ExecutionHostID != pair.ConnectorID || record.ThreadID != "root" || record.ProjectName != "project" || record.TurnCount != 1 || record.Turns[0].Assistant != "answer" {
		t.Fatalf("bad transcript projection %+v", record)
	}
	if status := submit(pair.Token, `{"host_id":"spoof","visible_thread_ids":[]}`); status != 200 || received.HostID != "real-host" || received.Visible == nil || len(received.Visible) != 0 {
		t.Fatalf("empty visibility manifest: status=%d host=%s visible=%v", status, received.HostID, received.Visible)
	}
	if _, err := SetExecutorEnabled(t.Context(), s.policy, s.store, pair.Provider, false); err != nil {
		t.Fatal(err)
	}
	if accessRevision() != "" || received.Access == nil || *received.Access {
		t.Fatal("disabling the executor must deactivate the catalog even while DSH is closed")
	}
	if status := submit(pair.Token, body); status != http.StatusForbidden {
		t.Fatalf("stale plugin imported after revocation: status=%d", status)
	}
	if status := submit(pair.Token, `{"session_access_enabled":false}`); status != http.StatusOK {
		t.Fatalf("disabled plugin could not retry catalog revocation: status=%d", status)
	}
	if _, err := SetExecutorEnabled(t.Context(), s.policy, s.store, pair.Provider, true); err != nil {
		t.Fatal(err)
	}
	if status := submit(pair.Token, `{"session_access_enabled":false}`); status != http.StatusConflict {
		t.Fatalf("stale revocation cleared the enabled catalog: status=%d", status)
	}
	if status := submit(pair.Token, body); status != http.StatusOK {
		t.Fatalf("reenabled executor failed to import: status=%d", status)
	}
	setSameMarkerTime()
	if revision := accessRevision(); revision == "" || revision == enabledRevision {
		t.Fatal("a reactivation must invalidate the plugin's per-thread revision cache")
	}

	// Exercise the same cross-process lock used by the Desktop settings command.
	uploadStatus := make(chan int, 1)
	go func() { uploadStatus <- submit(pair.Token, strings.Replace(body, `"root"`, `"in-flight"`, 1)) }()
	select {
	case <-uploadStarted:
	case status := <-uploadStatus:
		t.Fatalf("upload returned before reaching Core: status=%d", status)
	case <-time.After(3 * time.Second):
		close(finishUpload)
		t.Fatal("timed out waiting for the upload")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	_, err = SetExecutorEnabled(ctx, s.policy, s.store, pair.Provider, false)
	cancel()
	close(finishUpload)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("revocation overtook an unfinished import: %v", err)
	}
	if status := <-uploadStatus; status != http.StatusOK {
		t.Fatalf("in-flight upload: status=%d", status)
	}
	if _, err := SetExecutorEnabled(t.Context(), s.policy, s.store, pair.Provider, false); err != nil || received.Access == nil || *received.Access {
		t.Fatalf("catalog was not revoked after the import: %v", err)
	}
}
