package hosted

import (
	"encoding/json"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	"testing"
)

func TestControlledCancellationPreservesHistoricalReceipt(t *testing.T) {
	service, db, grant := controlledService(t)
	input := executor.Completion{ExecutionHandle: grant.ExecutionHandle, Outcome: "canceled", Summary: "executor canceled"}
	result, err := service.Complete(t.Context(), "owner", "session-1", "attempt-1", input)
	if err != nil || result.AttemptStatus != "canceled" {
		t.Fatalf("complete=%+v err=%v", result, err)
	}
	var row orm.WorkflowSessionStep
	if err := db.First(&row, "id = ?", "attempt-1").Error; err != nil {
		t.Fatal(err)
	}
	legacy := input
	legacy.ExecutionHandle, legacy.Outcome = "", "cancelled"
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if row.SubmissionHash != controlstore.Hash(encoded) {
		t.Fatal("cancellation receipt hash changed across spelling normalization")
	}
	if err := db.Exec("UPDATE plugin_session_steps SET status = 'cancelled' WHERE id = 'attempt-1'").Error; err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []string{"canceled", "cancelled"} {
		input.Outcome = outcome
		replay, err := service.Complete(t.Context(), "owner", "session-1", "attempt-1", input)
		if err != nil || !replay.AlreadyTerminal || replay.AttemptStatus != "canceled" {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	}
	input.Summary = "different result"
	if _, err := service.Complete(t.Context(), "owner", "session-1", "attempt-1", input); err == nil {
		t.Fatal("different completion must still conflict")
	}
}

func TestCancellationSpellingAndHistoricalReplay(t *testing.T) {
	for _, outcome := range []string{"cancel", "canceled", "cancelled"} {
		t.Run(outcome, func(t *testing.T) {
			service, db := hostedTestService(t)
			if _, err := service.Begin(t.Context(), "owner", "session-1", "attempt-1"); err != nil {
				t.Fatal(err)
			}
			result, err := service.Submit(t.Context(), "owner", "session-1", "attempt-1", Submission{Outcome: outcome})
			if err != nil || result.AttemptStatus != "canceled" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if err := db.Exec("UPDATE plugin_session_steps SET status = 'cancelled' WHERE id = 'attempt-1'").Error; err != nil {
				t.Fatal(err)
			}
			replay, err := service.Submit(t.Context(), "owner", "session-1", "attempt-1", Submission{Outcome: "canceled"})
			if err != nil || !replay.AlreadyTerminal || replay.AttemptStatus != "canceled" {
				t.Fatalf("replay=%+v err=%v", replay, err)
			}
		})
	}
}
