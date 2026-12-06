package chat

import (
	"encoding/json"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestUnstartedWorkflowContinuationUsesExactOwnedPreparation(t *testing.T) {
	for _, scenario := range []string{"recover", "new-task", "other-owner", "other-conversation", "older-turn", "consumed", "needs-input", "other-workflow"} {
		t.Run(scenario, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.WorkflowPreparation{})
			now := time.Now().UTC()
			history := []orm.ChatHistory{{ID: "launch", TimeMixin: orm.TimeMixin{CreateTime: now.Add(-time.Second)}}}
			request := map[string]any{"origin_host": "lazymind", "origin_ref": "conversation", "trigger_history_id": "launch",
				"request_context": "Original capacity 6; retain existing records.\nConfirmed stage: specification",
				"revision_id":     "revision", "clarification_values": map[string]any{"stage": "specification"}}
			response := map[string]any{"status": "ready", "workflow_ref": "builtin:example"}
			prepared := orm.WorkflowPreparation{ID: "prepared", IdempotencyKey: "key", OwnerUserID: "owner", WorkflowID: "example", ContractVersion: "workflow.v1", CreatedAt: now, UpdatedAt: now}
			query := "继续"
			var refs []string
			switch scenario {
			case "new-task":
				query = "继续做一个新任务"
			case "other-owner":
				prepared.OwnerUserID = "other"
			case "other-conversation":
				request["origin_ref"] = "other"
			case "older-turn":
				request["trigger_history_id"] = "older"
			case "consumed":
				prepared.ConsumedAt = &now
			case "needs-input":
				response["status"] = "needs_input"
			case "other-workflow":
				refs = []string{"builtin:other"}
			}
			prepared.RequestJSON, _ = json.Marshal(request)
			prepared.ResponseJSON, _ = json.Marshal(response)
			if err := db.Create(&prepared).Error; err != nil {
				t.Fatal(err)
			}
			got, err := workflowUnstartedContinuation(t.Context(), db.DB, history, query, "owner", "conversation", refs)
			if err != nil {
				t.Fatal(err)
			}
			if scenario != "recover" {
				if got != nil {
					t.Fatalf("restored unrelated preparation: %#v", got)
				}
				return
			}
			if got["original_request"] != request["request_context"] || got["workflow_ref"] != response["workflow_ref"] ||
				got["revision_id"] != "revision" || got["values"].(map[string]any)["stage"] != "specification" {
				t.Fatalf("lost prepared launch context: %#v", got)
			}
		})
	}
}

func workflowQuestionFixture(t *testing.T) ([]orm.ChatHistory, map[string]any) {
	t.Helper()
	pending := map[string]any{"ask_id": "ask", "workflow": map[string]string{
		"workflow_ref": "builtin:academic", "revision_id": "r1", "startup_request_id": "launch-1",
		"original_request": "Write a paper", "values_json": `{"research_topic":"RAG","output_format":"docx"}`,
	}, "questions": []any{map[string]any{"id": "word_target", "text": "Length?", "type": "text",
		"required": true, "validation": map[string]any{"format": "positive_integer", "max": 500000}}}}
	ext, err := json.Marshal(map[string]any{"ask_pending": pending})
	if err != nil {
		t.Fatal(err)
	}
	submitted := map[string]any{"ask_id": "ask", "questions": []any{map[string]any{
		"id": "word_target", "text": "Length?", "type": "text", "choices": []any{}, "custom_choices": []any{},
		"answer": map[string]any{"type": "text", "value": "8000"},
	}}}
	return []orm.ChatHistory{{ID: "owned", Ext: ext}}, submitted
}

func TestWorkflowAskContinuationUsesOwnedIdentityAndStableField(t *testing.T) {
	history, submission := workflowQuestionFixture(t)
	submission["workflow"] = map[string]any{"workflow_ref": "forged", "revision_id": "r2"}
	if err := validateWorkspaceAskSubmission(history, map[string]any{"ask_answers_structured": submission}); err != nil {
		t.Fatal(err)
	}
	state := workflowAskContinuation(history, submission)
	values, _ := state["values"].(map[string]any)
	if state["workflow_ref"] != "builtin:academic" || state["revision_id"] != "r1" ||
		state["startup_request_id"] != "launch-1" || state["original_request"] != "Write a paper" ||
		values["word_target"] != "8000" || values["research_topic"] != "RAG" || values["output_format"] != "docx" {
		t.Fatalf("invalid continuation: %#v", state)
	}
}

func TestGenericAskContinuationKeepsOwnedOriginalWithoutSelectingWorkflow(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		history, submission := workflowQuestionFixture(t)
		var ext map[string]any
		if err := json.Unmarshal(history[0].Ext, &ext); err != nil {
			t.Fatal(err)
		}
		pending := ext["ask_pending"].(map[string]any)
		delete(pending, "workflow")
		history[0].Content = "Original capacity 6, open 9-18; preserve booking on conflict."
		expected := history[0].Content
		if persisted {
			expected += "\nClarification answers: no reference document"
			pending["original_request"] = expected
			history[0].Content = "no reference document"
		}
		history[0].Ext, _ = json.Marshal(ext)
		submission["workflow"] = map[string]any{"original_request": "forged", "workflow_ref": "forged"}
		state := workflowAskContinuation(history, submission)
		if state["original_request"] != expected || state["workflow_ref"] != nil || state["values"] != nil {
			t.Fatalf("generic continuation lost provenance or selected a workflow: %#v", state)
		}
	}
}

func TestWorkflowAskRejectsMissingInvalidStaleOrForgedAnswer(t *testing.T) {
	for _, scenario := range []string{"missing", "zero", "fraction", "overflow", "field", "ask", "type", "stale"} {
		t.Run(scenario, func(t *testing.T) {
			history, submission := workflowQuestionFixture(t)
			question := submission["questions"].([]any)[0].(map[string]any)
			answer := question["answer"].(map[string]any)
			switch scenario {
			case "missing":
				question["answer"] = nil
			case "zero":
				answer["value"] = "0"
			case "fraction":
				answer["value"] = "1.5"
			case "overflow":
				answer["value"] = "500001"
			case "field":
				question["id"] = "other_field"
			case "ask":
				submission["ask_id"] = "unknown"
			case "type":
				answer["value"] = 8000
			case "stale":
				var ext map[string]any
				if err := json.Unmarshal(history[0].Ext, &ext); err != nil {
					t.Fatal(err)
				}
				ext["ask_answered"] = true
				history[0].Ext, _ = json.Marshal(ext)
			}
			if validateWorkspaceAskSubmission(history, map[string]any{"ask_answers_structured": submission}) == nil ||
				workflowAskContinuation(history, submission) != nil {
				t.Fatal("invalid answer accepted")
			}
		})
	}
	if validateWorkspaceAskSubmission(nil, map[string]any{"ask_answers_structured": "invalid"}) == nil {
		t.Fatal("malformed payload accepted")
	}
}
