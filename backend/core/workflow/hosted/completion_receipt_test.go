package hosted

import (
	"errors"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

func TestCommittedCompletionSurvivesFollowupStorageFailureAndReplay(t *testing.T) {
	service, db, claim := controlledService(t)
	if err := db.AutoMigrate(&orm.WorkflowAdaptiveRun{}, &orm.WorkflowAdaptiveAssessment{}, &orm.WorkflowConversationVersion{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowConversationVersion{ID: "pending-assessment", SessionID: "session-1", RevisionID: "revision-1", Outcome: "pending"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSession{}).Where("id=?", "session-1").Updates(map[string]any{"adaptive_version_id": "pending-assessment", "controller_host": "external-agent", "workflow_mode": "auto"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("id=?", "attempt-1").Updates(map[string]any{"adaptive_boundary_pending": true, "review_required": false}).Error; err != nil {
		t.Fatal(err)
	}
	var committed atomic.Bool
	var outage atomic.Bool
	// The receipt is inserted at the end of the business transaction. Fail the
	// subsequent session reads, including settlement and control refresh.
	if err := db.Callback().Create().After("gorm:create").Register("test:receipt-written", func(tx *gorm.DB) {
		if tx.Statement.Table == "workflow_commands" && tx.Error == nil {
			committed.Store(true)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Query().Before("gorm:query").Register("test:post-receipt-outage", func(tx *gorm.DB) {
		if committed.Load() && tx.Statement.Table == "plugin_sessions" && (outage.Load() || tx.Statement.ConnPool == db.ConnPool) {
			outage.Store(true)
			tx.AddError(errors.New("injected post-commit storage outage"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Callback().Create().Remove("test:receipt-written")
		db.Callback().Query().Remove("test:post-receipt-outage")
	})
	input := successfulSubmission(claim.ExecutionHandle)
	result, err := publishAndComplete(service, t.Context(), "owner", "session-1", "attempt-1", input)
	if err != nil || result.Receipt == nil || result.AttemptStatus != "succeeded" || result.AssessmentError == "" || !result.StateUnavailable || result.StateError == "" || result.Control != nil {
		t.Fatalf("completion was revoked or outage hidden: %+v %v", result, err)
	}
	committed.Store(false)
	var row orm.WorkflowSessionStep
	if err := db.First(&row, "id=?", "attempt-1").Error; err != nil || row.Status != "succeeded" || row.SubmissionHash == "" || !row.AdaptiveBoundaryPending {
		t.Fatalf("lost durable terminal result/barrier: %+v %v", row, err)
	}
	// An editing pause makes the follow-up a no-op; replay still recovers the exact
	// receipt without republishing outputs or opening another attempt.
	if err := db.Model(&orm.WorkflowSession{}).Where("id=?", "session-1").Update("control_binding_json", `{"edit_paused":true}`).Error; err != nil {
		t.Fatal(err)
	}
	replay, err := publishAndComplete(service, t.Context(), "owner", "session-1", "attempt-1", input)
	if err != nil || !replay.AlreadyTerminal || replay.Receipt == nil || *replay.Receipt != *result.Receipt {
		t.Fatalf("bad replay: %+v %v", replay, err)
	}
	var count int64
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=?", "session-1").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("repeated execution: %d %v", count, err)
	}
}
