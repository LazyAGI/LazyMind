package subagent

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestRemoteToolResultPreservesHostScopeOutsideToolPayload(t *testing.T) {
	role, raw := remoteStepContent(TaskEvent{Type: "tool_results", DurableToolResults: json.RawMessage(`[{"tool_call_id":"read","name":"get_artifact","result":{"workflow_input_scope":{"closed":true}},"workflow_input_scope":{"version":1,"closed":false,"inputs":[]}}]`)})
	if role != "tool" {
		t.Fatal(role)
	}
	var value struct {
		Results []struct {
			Scope struct {
				Closed  bool `json:"closed"`
				Version int  `json:"version"`
			} `json:"workflow_input_scope"`
		} `json:"tool_results"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	if len(value.Results) != 1 || value.Results[0].Scope.Closed || value.Results[0].Scope.Version != 1 {
		t.Fatal(string(raw))
	}
}

func TestRemoteWorkflowScopeSurvivesPersistenceAndRejectsStaleLease(t *testing.T) {
	db := remoteSubagentFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowSession{}, &orm.WorkflowEvent{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSession{ID: "session-1", ConversationID: "conversation-1", CreateUserID: "user-1"}).Error; err != nil {
		t.Fatal(err)
	}
	event := map[string]any{"type": "tool_results", "durable_tool_results": []any{map[string]any{
		"tool_call_id": "read", "name": "get_artifact", "result": map[string]any{"ok": true},
		"workflow_input_scope": map[string]any{"version": 1, "closed": true, "inputs": []any{map[string]string{"material_id": "source", "revision_id": "source-1"}}},
	}}}
	if rec := postRemoteTaskEvent(t, "lease-live", event); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := postRemoteTaskEvent(t, "stale-lease", event); rec.Code != http.StatusConflict {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var rows []orm.SubAgentStep
	if err := db.Where("task_id=? AND role=?", "task-remote", "tool").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !strings.Contains(string(rows[0].Content), `"workflow_input_scope"`) || !strings.Contains(string(rows[0].Content), `"source-1"`) {
		t.Fatalf("lost or duplicated scope: %+v", rows)
	}
}
