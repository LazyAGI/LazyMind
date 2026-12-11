package workflow

import (
	"lazymind/core/common/orm"
	"net/http"
	"testing"
)

func TestNativeAdvanceRetriesCancelledAttempt(t *testing.T) {
	for _, status := range []string{"cancelled", "canceled", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			prior, err := CreateSessionStep(t.Context(), db.DB, "batch-session", "branch_b", "cancelled-task", 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&prior).Updates(map[string]any{"status": status, "terminal_code": "WORKFLOW_STOPPED"}).Error; err != nil {
				t.Fatal(err)
			}
			w, data := runBatchTransition(t, db, hash, "advance", []map[string]any{
				{"target_step_id": "branch_b", "task_id": "replacement-task", "user_input": "Continue after interruption"},
			})
			if w.Code != http.StatusOK || data["accepted"] != true {
				t.Fatalf("cancelled native advance rejected: status=%d body=%s", w.Code, w.Body.String())
			}
			if err := db.First(&prior, "id = ?", prior.ID).Error; err != nil {
				t.Fatal(err)
			}
			if prior.Validity != "stale" {
				t.Fatalf("prior attempt retained authority: %+v", prior)
			}
			var next orm.WorkflowSessionStep
			if err := db.Where("task_id = ?", "replacement-task").First(&next).Error; err != nil {
				t.Fatal(err)
			}
			if next.Attempt != 2 || next.Validity != "effective" {
				t.Fatalf("invalid replacement: %+v", next)
			}
			// This response is also the workflow.patch payload. Replace old
			// execution facts before a separate REST refresh arrives.
			history, ok := data["attempt_history"].(map[string]any)
			if !ok {
				t.Fatalf("admission omitted attempt history: %s", w.Body.String())
			}
			attempts := history["branch_b"].([]any)
			if len(attempts) != 2 || attempts[0].(map[string]any)["validity"] != "stale" ||
				attempts[0].(map[string]any)["terminal_code"] != "WORKFLOW_STOPPED" ||
				attempts[1].(map[string]any)["attempt_id"] != next.ID || attempts[1].(map[string]any)["status"] != next.Status {
				t.Fatalf("admission did not replace interrupted attempt: %+v", attempts)
			}
			if data["display"].(map[string]any)["status"] != "running" {
				t.Fatalf("admitted attempt not executing: %+v", data["display"])
			}
		})
	}
}
