package workflowmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
)

func TestDraftToolsUseSharedAuthoringAndPersistedTask(t *testing.T) {
	created, started := 0, 0
	client := readinessClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != "GET" {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
		}
		var result any
		switch r.URL.Path {
		case "/api/core/workflow-authoring/v1/drafts":
			created++
			task := body["task_context"].(map[string]any)
			if body["idempotency_key"] != "create-operation" || task["external_ref"] != "mcp" || task["requests"].([]any)[0] != "Original request" || body["diagnose"] != true {
				t.Errorf("creation lost context: %v", body)
			}
			result = map[string]any{"draft": map[string]any{"id": "draft-1", "version": 1}, "diagnostics": map[string]any{"valid": true, "draft_version": 1}}
		case "/api/core/workflow-drafts/draft-1":
			result = map[string]any{"id": "draft-1", "version": 2, "authoring_context": map[string]any{"external_ref": "mcp", "requests": []string{"Original request", "Confirmed correction"}}}
		case "/api/core/workflow-authoring/v1/drafts/draft-1:start":
			started++
			if body["request_context"] != "Original request\n\nConfirmed correction" || body["control_protocol"] != ControlProtocol || body["expected_version"] != float64(2) || body["adaptive_enabled"] != true {
				t.Errorf("start bypassed shared context/control: %v", body)
			}
			result = map[string]any{"session_id": "draft-1", "workflow_id": "generated-draft-1", "revision_id": "frozen"}
		case "/api/core/workflow-sessions/draft-1/projection":
			result = map[string]any{"session_id": "draft-1", "control": map[string]any{"continuation": "awaiting_assessment"}, "adaptive_run": map[string]any{"acceptance": "unknown"}}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
	readiness := 0
	client.EnsureHostReady = func(context.Context) error { readiness++; return nil }
	session := inputToolSession(t, client)
	result := inputToolCall(t, session, "workflow.draft.create", map[string]any{"name": "Reusable workflow", "files": map[string]string{"workflow.yaml": "id: example"}, "request_context": "Original request", "idempotency_key": "create-operation"})
	if result.IsError {
		t.Fatal(result)
	}
	if readiness != 0 {
		t.Fatal("saving a draft unnecessarily required a live host panel")
	}
	for range 2 {
		result = inputToolCall(t, session, "workflow.draft.start", map[string]any{"draft_id": "draft-1", "expected_version": 2, "workflow_mode": "auto", "adaptive_enabled": true})
		if result.IsError {
			t.Fatal(result)
		}
	}
	if created != 1 || started != 2 || readiness != 2 {
		t.Fatalf("draft start identity/readiness: create=%d start=%d readiness=%d", created, started, readiness)
	}
}

func TestWorkflowReferenceReturnsPinnedSourceWithoutChangingOrdinaryGet(t *testing.T) {
	client := readinessClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("revision_id") != "frozen" {
			t.Error("unbound reference")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"revision_id": "frozen", "files": map[string]string{"workflow.yaml": base64.StdEncoding.EncodeToString([]byte("id: reusable")), "assets/image.bin": base64.StdEncoding.EncodeToString([]byte{255, 0})}})
	})
	reference, err := client.getWorkflow(t.Context(), "example", "frozen", true)
	if err != nil || reference["files"].(map[string]string)["workflow.yaml"] != "id: reusable" {
		t.Fatalf("reference=%v error=%v", reference, err)
	}
	ordinary, err := client.Get(t.Context(), "example", "frozen")
	if err != nil || ordinary["files"] != nil {
		t.Fatalf("ordinary get leaked package: %v %v", ordinary, err)
	}
}
