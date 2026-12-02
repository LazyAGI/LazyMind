package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
)

func claimInterruptedAssessment(t *testing.T, db *gorm.DB, s *orm.WorkflowSession) orm.WorkflowAdaptiveAssessment {
	t.Helper()
	snapshot, err := adaptiveSnapshot(t.Context(), db, *s)
	if err != nil {
		t.Fatal(err)
	}
	var a orm.WorkflowAdaptiveAssessment
	err = common.TransactionWithSQLiteBusyRetry(t.Context(), db, func(tx *gorm.DB) error {
		var claimed bool
		_, a, claimed, err = claimAdaptiveAssessment(t.Context(), tx, *s, "interrupted-assessment", "a", snapshot)
		if err != nil {
			return err
		}
		if !claimed {
			t.Fatal("fixture assessment was not claimed")
		}
		s.StateVersion++
		s.AdaptiveAttemptID = a.TaskID
		return tx.Model(s).Updates(map[string]any{"state_version": s.StateVersion, "adaptive_attempt_id": a.TaskID}).Error
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&a).Update("lease_expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAdaptiveAssessmentRecoveryFencesLateResultWithoutChargingAgain(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	a := claimInterruptedAssessment(t, db, &s)
	expected := s
	before := adaptiveResult(t, db, s)
	resumed := 0
	resume := func(ctx context.Context, current orm.WorkflowSession, assessment orm.WorkflowAdaptiveAssessment) error {
		resumed++
		if current.StateVersion <= expected.StateVersion || assessment.Verdict != "unknown" {
			t.Fatal("recovery did not fence the old evaluator")
		}
		return nil
	}
	for range 2 {
		if err := recoverAdaptiveAssessments(t.Context(), db, resume); err != nil {
			t.Fatal(err)
		}
	}
	if resumed != 1 {
		t.Fatalf("resumed %d times", resumed)
	}
	if _, err := recordAdaptiveAssessment(t.Context(), db, expected, a, adaptiveProposal{Summary: "late pass", Assessment: testAdaptiveVerdict("passed", 2)}); !errors.Is(err, errAdaptiveConflict) {
		t.Fatalf("late result accepted: %v", err)
	}
	after := adaptiveResult(t, db, s)
	if before.Evaluations != after.Evaluations || before.NoImprovement != after.NoImprovement || after.Acceptance == "passed" {
		t.Fatal("recovery changed budget or invented acceptance")
	}
}

func TestAdaptiveAssessmentRecoveryPreservesUserChanges(t *testing.T) {
	for _, status := range []string{"active", "stopped", "pausing"} {
		t.Run(status, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			a := claimInterruptedAssessment(t, db, &s)
			if err := db.Model(&s).Updates(map[string]any{"state_version": s.StateVersion + 1, "status": status, "intent_context": "new user goal"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error {
				t.Fatal("stale recovery resumed")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&a, "id=?", a.ID).Error; err != nil {
				t.Fatal(err)
			}
			if a.Phase != "error" {
				t.Fatal("abandoned assessment remains active")
			}
		})
	}
}

func TestAdaptiveAssessmentRecoveryRetriesOnlyDelivery(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	a := claimInterruptedAssessment(t, db, &s)
	before := adaptiveResult(t, db, s)
	if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error {
		return context.Canceled
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("delivery error lost: %v", err)
	}
	resumed := 0
	resume := func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error {
		resumed++
		return nil
	}
	if err := recoverAdaptiveAssessments(t.Context(), db, resume); err != nil {
		t.Fatal(err)
	}
	if resumed != 0 {
		t.Fatal("live recovery lease stolen")
	}
	if err := db.Model(&a).Update("lease_expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if err := recoverAdaptiveAssessments(t.Context(), db, resume); err != nil {
		t.Fatal(err)
	}
	if resumed != 1 || adaptiveResult(t, db, s).Evaluations != before.Evaluations {
		t.Fatal("recovery repeated evaluation instead of delivery")
	}
}

func TestAdaptiveComparisonRecoveryRetainsBaselineWithoutNoImprovement(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	completeAdaptiveTrialStep(t, db, s)
	a := claimInterruptedAssessment(t, db, &s)
	before := adaptiveResult(t, db, s)
	if err := recoverAdaptiveAssessments(t.Context(), db, func(_ context.Context, selected orm.WorkflowSession, _ orm.WorkflowAdaptiveAssessment) error {
		if selected.AdaptiveVersionID == v.ID {
			t.Fatal("unverified candidate retained as selected")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&v, "id=?", v.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&a, "id=?", a.ID).Error; err != nil {
		t.Fatal(err)
	}
	if v.Selection != "unverified" || a.Phase != "error" || adaptiveResult(t, db, s).NoImprovement != before.NoImprovement {
		t.Fatal("interrupted judge treated as ineffective candidate")
	}
}

func TestAdaptiveCancelledComparisonSettlesTrial(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	completeAdaptiveTrialStep(t, db, s)
	before := adaptiveResult(t, db, s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changed, err := optimizeAdaptiveBoundary(ctx, db, s.ID, "candidate-task", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		cancel()
		return adaptiveProposal{}, context.Canceled
	})
	// The boundary may report cancellation after settlement while inspecting the
	// next refinement. The durable trial must already have a truthful outcome.
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("cancelled comparison failed to restore baseline")
	}
	if err := db.First(&v, "id=?", v.ID).Error; err != nil {
		t.Fatal(err)
	}
	if v.Selection != "unverified" {
		t.Fatalf("cancelled judge left trial %s", v.Selection)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	after := adaptiveResult(t, db, s)
	if s.AdaptiveVersionID == v.ID || after.NoImprovement != before.NoImprovement || after.Comparisons != before.Comparisons+1 {
		t.Fatal("cancelled judge changed selection or accounting incorrectly")
	}
}

func TestAdaptiveConcurrentBoundariesOnlyAdmitOneJudge(t *testing.T) {
	for _, otherTask := range []string{"first", "other"} {
		t.Run(otherTask, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			entered, release := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				_, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "first", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
					close(entered)
					<-release
					return adaptiveProposal{Summary: "unknown", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
				})
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("assessment ended before inference: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("assessment did not enter inference")
			}
			calls := 0
			_, secondErr := optimizeAdaptiveBoundary(t.Context(), db, s.ID, otherTask, "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				return adaptiveProposal{}, nil
			})
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if secondErr != nil && !errors.Is(secondErr, errAdaptiveConflict) {
				t.Fatal(secondErr)
			}
			if calls != 0 || adaptiveResult(t, db, s).Evaluations != 1 {
				t.Fatal("concurrent boundary charged or invoked another judge")
			}
		})
	}
}

// Exercise the production recovery dispatcher, not only its lease transaction.
// The Chat endpoint is observed; no new evaluation or duplicate task callback
// may occur, and a human-approved next step must still wait for approval.
func TestAdaptiveAssessmentRecoveryDeliversContinuation(t *testing.T) {
	for _, mode := range []string{"auto", "approval", "comparison_rollback"} {
		t.Run(mode, func(t *testing.T) {
			var db *gorm.DB
			var s orm.WorkflowSession
			if mode == "comparison_rollback" {
				db, s, _ = adaptiveTrialFixture(t)
				completeAdaptiveTrialStep(t, db, s)
			} else {
				db, s = adaptiveEvaluatorFixture(t)
				if err := db.Create(&orm.WorkflowSessionStep{ID: "source-attempt", TaskID: "source-task", SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective", Attempt: 1}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&orm.WorkflowSlotRevision{ID: "source", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: 1, Attempt: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"source facts"`)}).Error; err != nil {
					t.Fatal(err)
				}
				if err := freezeRouteDecision(t.Context(), db, s.ID, "a", "source-task"); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "approval" {
				if err := db.Model(&s).Update("approval_preferences", orm.WorkflowApprovalSnapshot{"b": false}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			handOff := true
			params, err := json.Marshal(WorkflowStepParams{SessionID: s.ID, WorkflowID: s.WorkflowID, StepID: "a", WorkflowMode: "auto", HandOff: &handOff})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.SubAgentTask{ID: "source-task", AgentType: "workflow_step", ConversationID: s.ConversationID, CreateUserID: s.CreateUserID, Params: params, Status: "succeeded", InputSlots: json.RawMessage(`{}`), OutputSlots: json.RawMessage(`{}`)}).Error; err != nil {
				t.Fatal(err)
			}
			a := claimInterruptedAssessment(t, db, &s)
			if err := db.Model(&a).Update("boundary_task_id", "source-task").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.WorkflowSessionStep{}).Where("task_id='source-task'").Update("adaptive_boundary_pending", true).Error; err != nil {
				t.Fatal(err)
			}
			before := adaptiveResult(t, db, s)
			var modelCalls atomic.Int32
			requests := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/conversations:chat" {
					modelCalls.Add(1)
					http.Error(w, "unexpected evaluation", 500)
					return
				}
				var body struct {
					Query string `json:"query"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				// Stand in for accepted Chat admission; keep the fixture idle after delivery.
				if err := db.Model(&s).Update("status", "waiting").Error; err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
				requests <- body.Query
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			t.Setenv("LAZYMIND_CORE_SELF_URL", server.URL)
			if mode != "comparison_rollback" {
				OnSubAgentDone(t.Context(), db, nil, "source-task", "succeeded", "duplicate callback", func(string, map[string]any) {}, loadWorkflowChatContextFromDB(t.Context(), db, "source-task"))
				var pending orm.WorkflowSessionStep
				if err := db.Where("task_id='source-task'").First(&pending).Error; err != nil {
					t.Fatal(err)
				}
				if !pending.AdaptiveBoundaryPending {
					t.Fatal("duplicate callback released another evaluator's boundary")
				}
			}
			for range 2 {
				if err := recoverAdaptiveAssessments(t.Context(), db, func(ctx context.Context, current orm.WorkflowSession, assessment orm.WorkflowAdaptiveAssessment) error {
					return resumeAdaptiveAssessmentBoundary(ctx, db, nil, current, assessment)
				}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "approval" {
				if len(requests) != 0 {
					t.Fatal("approval bypassed")
				}
			} else {
				select {
				case message := <-requests:
					if !strings.Contains(message, "未完成验收") {
						t.Fatalf("lost recovery evidence: %s", message)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("recovery did not reach Chat admission")
				}
				// Existing asynchronous driver housekeeping must finish before fixture cleanup.
				time.Sleep(600 * time.Millisecond)
			}
			if len(requests) != 0 || modelCalls.Load() != 0 {
				t.Fatal("recovery replayed delivery or evaluation")
			}
			after := adaptiveResult(t, db, s)
			if before.Evaluations != after.Evaluations || before.NoImprovement != after.NoImprovement {
				t.Fatal("recovery changed evaluation accounting")
			}
			var step orm.WorkflowSessionStep
			if err := db.Where("task_id='source-task'").First(&step).Error; err != nil {
				t.Fatal(err)
			}
			if step.AdaptiveBoundaryPending {
				t.Fatal("recovery left the inline tool blocked")
			}
		})
	}
}

func TestAdaptivePreparationCancellationRecordsUnknown(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	modelconfig.SetConversationResolver(func(ctx context.Context, _ *gorm.DB, _, _ string) (map[string]any, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("preparation has no deadline")
		}
		cancel()
		return nil, ctx.Err()
	})
	_, err := optimizeAdaptiveBoundary(ctx, db, s.ID, "cancelled-preparation", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("model called after cancelled preparation")
		return adaptiveProposal{}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	var a orm.WorkflowAdaptiveAssessment
	if err := db.Where("session_id=?", s.ID).First(&a).Error; err != nil {
		t.Fatal(err)
	}
	if a.Phase != "error" || a.Verdict != "unknown" {
		t.Fatalf("cancelled work not recorded: %+v", a)
	}
}

func TestAdaptiveInFlightAssessmentCannotOverwriteUserTransition(t *testing.T) {
	for _, operation := range []string{"edit", "stop", "retry"} {
		t.Run(operation, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			if err := db.Model(&s).Update("status", "active").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "old-attempt", SessionID: s.ID, TaskID: "old-task", StepID: "a", Status: "failed", Validity: "effective", Attempt: 1}).Error; err != nil {
				t.Fatal(err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				_, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "old-task", "a", "failed", "retryable failure", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
					close(entered)
					<-release
					return updateProposal(), nil
				})
				done <- err
			}()
			defer close(release)
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("assessment not admitted: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("assessment not admitted")
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			switch operation {
			case "edit":
				if err := db.Model(&s).Updates(map[string]any{"intent_context": `{"text":"new goal"}`, "state_version": s.StateVersion + 1}).Error; err != nil {
					t.Fatal(err)
				}
			case "stop":
				if err := StopActiveWorkflowSession(t.Context(), db, nil, s.ConversationID); err != nil {
					t.Fatal(err)
				}
			case "retry":
				response, code := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "user-retry", TaskID: "new-task", Operation: "retry", TargetStepID: "a", RetryOrigin: "user", ExpectedStateVersion: s.StateVersion})
				if code != 200 || !response.Accepted {
					t.Fatalf("retry denied: %d %+v", code, response.Error)
				}
				if err := UpdateStepStatus(t.Context(), db, "new-task", "succeeded"); err != nil {
					t.Fatal(err)
				}
				// The newer attempt may finish before the old model response arrives.
				calls := 0
				if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "new-task", "a", "succeeded", "new output", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
					calls++
					return adaptiveProposal{Summary: "new assessment", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
				}); err != nil || calls != 1 {
					t.Fatalf("superseded lease blocked new boundary: calls=%d err=%v", calls, err)
				}
			}
			// Unblock without closing twice on any earlier test failure.
			release <- struct{}{}
			if err := <-done; !errors.Is(err, errAdaptiveConflict) {
				t.Fatalf("old proposal was not fenced: %v", err)
			}
			var versions int64
			if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&versions).Error; err != nil {
				t.Fatal(err)
			}
			if versions != 1 {
				t.Fatal("old assessment created a candidate after user intervention")
			}
		})
	}
}

func TestAdaptiveBatchRecoveryRejectionPreservesAllowance(t *testing.T) {
	for _, operation := range []string{"retry", "rewind"} {
		t.Run(operation, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			before := exhaustAdaptiveRun(t, db, s)
			req := transitionCommandRequest{CommandID: "invalid-batch", Operation: operation, RetryOrigin: "user", ExpectedStateVersion: s.StateVersion,
				Targets: []transitionTarget{{TargetStepID: "a", TaskID: "batch-a"}, {TargetStepID: "missing", TaskID: "batch-missing"}}}
			for range 2 {
				result, code := transitionWorkflowSession(t.Context(), db, s.ID, req)
				if code != 422 || result.Accepted {
					t.Fatalf("batch recovery accepted: %d %+v", code, result)
				}
			}
			after := adaptiveResult(t, db, s)
			if before.UserRecoveries != after.UserRecoveries || before.ExtraExecutions != after.ExtraExecutions || before.ReservedStepsJSON != after.ReservedStepsJSON || before.Result != after.Result {
				t.Fatal("rejected batch reopened recovery or changed budget")
			}
		})
	}
}
