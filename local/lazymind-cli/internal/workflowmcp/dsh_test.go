package workflowmcp

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"lazymind/agentconnector/internal/coreapi"
)

func TestDSHStartUsesInvocationConversation(t *testing.T) {
	const nativeSessionID = "session-native-test"
	const conversationID = "core-conversation"
	client := readinessClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/core/workflow-control/capabilities":
			_, _ = io.WriteString(w, `{"protocol":"workflow.control.v1","schema_ready":true}`)
		case "/api/core/workflow-preparations":
			var request struct {
				OriginRef      string `json:"origin_ref"`
				ConversationID string `json:"conversation_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode preparation: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if request.OriginRef != "deepseek-harness:"+nativeSessionID {
				t.Errorf("unexpected DSH origin: %q", request.OriginRef)
			}
			scope := r.Header.Get("X-LazyMind-Invocation-Conversation-Id")
			if scope != conversationID || request.ConversationID != scope {
				t.Errorf("preparation conversation = %q, scope = %q, want %q", request.ConversationID, scope, conversationID)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, `{"preparation_id":"prep-1","status":"ready"}`)
		case "/api/core/workflow-preparations/prep-1:consume":
			_, _ = io.WriteString(w, `{"session_id":"run-1","workflow_id":"test-workflow"}`)
		case "/api/core/workflow-sessions/run-1/projection":
			_, _ = io.WriteString(w, `{"session_id":"run-1","control":{}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	client.HostProvider = "deepseek-harness"
	client.RequireHostBinding = true
	client.origin = StartOrigin{ConversationID: "unrelated-configured-chat"}
	ctx := coreapi.WithInvocation(t.Context(), coreapi.InvocationMetadata{
		ID: "dsh-invocation", ConversationID: conversationID, ExternalRef: "external-chat-run",
	})
	result, err := client.Start(ctx, StartInput{WorkflowID: "test-workflow", DriverSessionID: nativeSessionID})
	if err != nil || result.Status != "started" || result.SessionID != "run-1" {
		t.Fatalf("start returned %+v, error: %v", result, err)
	}
}
