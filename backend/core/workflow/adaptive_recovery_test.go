package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
)

func exhaustAdaptiveRun(t *testing.T, db *gorm.DB, s orm.WorkflowSession) orm.WorkflowAdaptiveRun {
	t.Helper()
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	run.Result, run.StopReason = "failed", "execution_budget"
	run.ExtraExecutions, run.Adjustments = run.ExecutionLimit, run.AdjustmentLimit
	run.StepEvaluations, run.Reassessments, run.FinalEvaluations = run.StepEvaluationLimit, run.ReassessmentLimit, run.FinalEvaluationLimit
	run.Evaluations = run.EvaluationLimit
	if err := db.Save(&run).Error; err != nil {
		t.Fatal(err)
	}
	return run
}

func TestAdaptiveRecoveredAttemptGetsFreshIndependentAssessmentAfterPlanningStops(t *testing.T) {
	for _, reason := range []string{"planner_no_candidate", "execution_budget", "no_improvement"} {
		t.Run(reason, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			calls := 0
			evaluate := func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				if calls == 2 && (!request.AssessmentOnly || request.EvaluationWaitSupported) {
					t.Fatal("recovered attempt must be independently checked without reopening planning")
				}
				return adaptiveProposal{Summary: "Independent input check still fails", Assessment: testAdaptiveVerdict("needs_improvement", 0)}, nil
			}
			if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "before-recovery", "a", "failed", "conflicting input", evaluate); err != nil {
				t.Fatal(err)
			}
			run := adaptiveResult(t, db, s)
			run.Result, run.StopReason = "partial", reason
			if err := db.Save(&run).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := beginAdaptiveUserRecovery(t.Context(), db, s); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "after-recovery", "a", "failed", "new attempt evidence", evaluate); err != nil {
					t.Fatal(err)
				}
			}
			var fresh orm.WorkflowAdaptiveAssessment
			if err := db.Where("session_id=? AND boundary_task_id=?", s.ID, "after-recovery").First(&fresh).Error; err != nil {
				t.Fatal(err)
			}
			after := adaptiveResult(t, db, s)
			if calls != 2 || fresh.Phase != "completed" || fresh.Verdict != "needs_improvement" ||
				after.LastAssessmentID != fresh.ID || after.StopReason != reason || after.Adjustments != run.Adjustments || after.Reassessments != run.Reassessments+1 {
				t.Fatalf("recovery reused acceptance or reopened planning: calls=%d assessment=%+v run=%+v", calls, fresh, after)
			}
		})
	}
}

func TestAdaptiveExplicitContinueCanExecuteReadyStepAfterTrialRollback(t *testing.T) {
	for _, origin := range []string{"automatic", "user"} {
		t.Run(origin, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			// The rejected candidate remains as immutable stale history. There
			// is no effective failed attempt, so advance resolves to execute.
			if err := db.Create(&orm.WorkflowSessionStep{ID: "rejected", TaskID: "rejected", SessionID: s.ID,
				StepID: "a", Attempt: 1, Status: "succeeded", Validity: "stale"}).Error; err != nil {
				t.Fatal(err)
			}
			original := exhaustAdaptiveRun(t, db, s)
			if err := db.Model(&s).Update("status", SessionStatusFailed).Error; err != nil {
				t.Fatal(err)
			}
			req := transitionCommandRequest{CommandID: "continue-ready", TaskID: "recovered-ready", Operation: "advance",
				RetryOrigin: origin, TargetStepID: "a", ExpectedStateVersion: s.StateVersion, UserInput: "继续"}
			response, code := transitionWorkflowSession(t.Context(), db, s.ID, req)
			run := adaptiveResult(t, db, s)
			if origin == "automatic" {
				if code == http.StatusOK || response.Accepted || run.UserRecoveries != 0 {
					t.Fatalf("automatic command reopened recovery: %d %+v %+v", code, response, run)
				}
				return
			}
			if code != http.StatusOK || !response.Accepted || run.UserRecoveries != 1 || run.Result != "running" ||
				run.ExtraExecutions != original.ExtraExecutions || run.Adjustments != original.Adjustments {
				t.Fatalf("explicit continuation did not reserve Ready work: %d %+v %+v", code, response, run)
			}
			replay, code := transitionWorkflowSession(t.Context(), db, s.ID, req)
			if code != http.StatusOK || !replay.Accepted || adaptiveResult(t, db, s).UserRecoveries != 1 {
				t.Fatalf("replay changed recovery allowance: %d %+v", code, replay)
			}
		})
	}
}

func TestAdaptiveExplicitRetriesRemainUnlimitedAndReplayDoesNotReopen(t *testing.T) {
	for _, operation := range []string{"advance", "retry"} {
		t.Run(operation, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			if err := db.Create(&orm.WorkflowSessionStep{ID: "prior", TaskID: "prior", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "failed", Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			for i := range 3 {
				if err := db.Create(&orm.WorkflowTransitionCommand{CommandID: fmt.Sprintf("automatic%d", i), SessionID: s.ID, TargetStepID: "a", Operation: "retry", RetryOrigin: "automatic", Status: "accepted", ResponseJSON: json.RawMessage(`{}`)}).Error; err != nil {
					t.Fatal(err)
				}
			}
			original := exhaustAdaptiveRun(t, db, s)
			for i := range 8 {
				if err := db.Model(&s).Update("status", SessionStatusFailed).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.First(&s, "id=?", s.ID).Error; err != nil {
					t.Fatal(err)
				}
				if operation == "retry" {
					if _, err := BeginNativeControlTurn(t.Context(), db, s.CreateUserID, s.ConversationID, NativeControlCommand{SessionID: s.ID, Kind: "retry", ExpectedStateVersion: s.StateVersion, HistoryID: fmt.Sprintf("retry-turn%d", i)}); err != nil {
						t.Fatalf("panel retry control: %v", err)
					}
					if err := db.First(&s, "id=?", s.ID).Error; err != nil {
						t.Fatal(err)
					}
				}
				req := transitionCommandRequest{CommandID: fmt.Sprintf("manual%d", i), TaskID: fmt.Sprintf("manual-task%d", i), Operation: operation, RetryOrigin: "user", TargetStepID: "a", ExpectedStateVersion: s.StateVersion, GraphHash: s.GraphHash, UserInput: "重试"}
				response, status := transitionWorkflowSession(t.Context(), db, s.ID, req)
				if status != http.StatusOK || !response.Accepted {
					t.Fatalf("manual retry %d: %d %+v", i, status, response.Error)
				}
				run := adaptiveResult(t, db, s)
				if run.UserRecoveries != i+1 || run.Result != "running" || run.ExtraExecutions != original.ExtraExecutions || run.Adjustments != original.Adjustments || run.FinalEvaluationLimit != original.FinalEvaluationLimit+i+1 {
					t.Fatalf("manual retry charged/reset automatic budget or missed final reserve: %+v", run)
				}
				if err := db.Model(&orm.WorkflowSessionStep{}).Where("task_id=?", req.TaskID).Update("status", "failed").Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&orm.SubAgentTask{}).Where("id=?", req.TaskID).Update("status", "failed").Error; err != nil {
					t.Fatal(err)
				}
				if _, err := finishAdaptiveRun(t.Context(), db, s.ID, "execution_budget", true); err != nil {
					t.Fatal(err)
				}
				replay, code := transitionWorkflowSession(t.Context(), db, s.ID, req)
				run = adaptiveResult(t, db, s)
				if code != 200 || !replay.Accepted || run.UserRecoveries != i+1 || run.Result != "failed" {
					t.Fatalf("replay reopened recovery: %+v", run)
				}
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			response, status := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "automatic-again", TaskID: "no-task", Operation: "retry", RetryOrigin: "automatic", TargetStepID: "a", ExpectedStateVersion: s.StateVersion})
			if status != 409 || response.Error == nil || response.Error.Code != "WORKFLOW_AUTOMATIC_RETRY_LIMIT_EXCEEDED" {
				t.Fatalf("automatic retry limit bypassed: %+v", response)
			}
		})
	}
}

func TestAdaptiveUserRecoveryContinuesDownstreamAndGetsFreshFinalAcceptance(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			db, s, _, _ := adaptiveCompletedChain(t)
			s.ApprovalPreferences = orm.WorkflowApprovalSnapshot{"b": false}
			if err := db.Model(&s).Update("approval_preferences", s.ApprovalPreferences).Error; err != nil {
				t.Fatal(err)
			}
			modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
			t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
			initial := exhaustAdaptiveRun(t, db, s)
			if err := db.Model(&s).Updates(map[string]any{"status": SessionStatusFailed, "adaptive_enabled": enabled}).Error; err != nil {
				t.Fatal(err)
			}
			// A rewind invalidates both the producer and its previously executed consumer.
			req := transitionCommandRequest{CommandID: "recover", TaskID: "recover-a", Operation: "rewind", RetryOrigin: "user", TargetStepID: "a", ExpectedStateVersion: s.StateVersion}
			response, code := transitionWorkflowSession(t.Context(), db, s.ID, req)
			if code != 200 || !response.Accepted {
				t.Fatalf("recovery rejected: %d %+v", code, response.Error)
			}
			if err := db.Model(&orm.WorkflowSessionStep{}).Where("task_id=?", req.TaskID).Update("status", "succeeded").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.SubAgentTask{}).Where("id=?", req.TaskID).Update("status", "succeeded").Error; err != nil {
				t.Fatal(err)
			}
			var producer orm.WorkflowSessionStep
			if err := db.First(&producer, "task_id=?", req.TaskID).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSlotRevision{ID: "recovered-source", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Attempt: producer.Attempt, Revision: 2, ProducerAttemptID: producer.ID, Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"fixed source"`)}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowRouteDecision{ID: "recovered-route", SessionID: s.ID, FromStepID: "a", SourceAttemptID: producer.ID, ActivatedJSON: json.RawMessage(`["b"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			response, code = transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "continue", TaskID: "recover-b", Operation: "execute", TargetStepID: "b", ExpectedStateVersion: s.StateVersion})
			if code != 200 || !response.Accepted {
				t.Fatalf("downstream was blocked by exhausted budget: %d %+v", code, response.Error)
			}
			if err := db.Model(&orm.WorkflowSessionStep{}).Where("task_id=?", "recover-b").Update("status", "succeeded").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				t.Fatal(err)
			}
			adaptiveMaterial(t, db, s, "recovered final output")
			calls := 0
			evaluate := func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				proposal := adaptiveProposal{Summary: "recovered final accepted", Assessment: testAdaptiveVerdict("passed", 2)}
				return proposal, nil
			}
			for range 2 {
				if changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "recover-b", "b", "succeeded", "done", evaluate); err != nil || changed {
					t.Fatalf("final acceptance: %v", err)
				}
			}
			stopped, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, true, false)
			run := adaptiveResult(t, db, s)
			if err != nil || !stopped || calls != 1 || run.Result != "completed" || run.Acceptance != "passed" || run.ExtraExecutions != initial.ExtraExecutions || run.FinalEvaluations != initial.FinalEvaluations+1 {
				t.Fatalf("recovery did not reach fresh final acceptance: calls=%d run=%+v err=%v", calls, run, err)
			}
			if run.UserRecoveryStepsJSON != "{}" {
				t.Fatal("terminal recovery left execution grants")
			}
		})
	}
}

func TestAdaptiveFailedRecoveryLaunchRollsBackAllowance(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.Create(&orm.WorkflowSessionStep{ID: "prior", TaskID: "prior", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "failed", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	initial := exhaustAdaptiveRun(t, db, s)
	if err := db.Callback().Create().Before("gorm:create").Register("reject_recovery_launch", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "SubAgentTask" {
			tx.AddError(fmt.Errorf("launch failed"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	response, code := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "recover", TaskID: "recover-a", Operation: "retry", RetryOrigin: "user", TargetStepID: "a", ExpectedStateVersion: s.StateVersion})
	run := adaptiveResult(t, db, s)
	if code == 200 || response.Accepted || run.UserRecoveries != 0 || run.Result != initial.Result || run.FinalEvaluationLimit != initial.FinalEvaluationLimit {
		t.Fatalf("failed launch changed allowance: %+v", run)
	}
	var prior orm.WorkflowSessionStep
	if err := db.First(&prior, "id=?", "prior").Error; err != nil || prior.Validity != "effective" {
		t.Fatalf("failed recovery invalidated original attempt: %+v %v", prior, err)
	}
}

func TestAdaptiveDisabledFinalAssessmentCannotAmendAndRecordsErrors(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			if _, err := ensureAdaptiveRun(db, s); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&s).Updates(map[string]any{"adaptive_enabled": false, "status": SessionStatusCompleted}).Error; err != nil {
				t.Fatal(err)
			}
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "disabled-final", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				if failed {
					return adaptiveProposal{}, fmt.Errorf("assessment provider unavailable")
				}
				return updateProposal(), nil
			})
			if changed || (err != nil) != failed {
				t.Fatalf("disabled assessment: %v %v", changed, err)
			}
			var assessment orm.WorkflowAdaptiveAssessment
			if err := db.First(&assessment, "session_id=? AND task_id=?", s.ID, "disabled-final").Error; err != nil {
				t.Fatal(err)
			}
			expected := "completed"
			if failed {
				expected = "error"
			}
			if assessment.Phase != expected {
				t.Fatalf("assessment was not finalized: %+v", assessment)
			}
			var versions int64
			if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&versions).Error; err != nil || versions != 1 {
				t.Fatalf("disabled assessment created a version: %d %v", versions, err)
			}
		})
	}
}

func TestAdaptiveTerminalCallbackReleasesBoundaryOnStoppedAttempt(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	step := orm.WorkflowSessionStep{ID: "stopped", TaskID: "stopped", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "interrupted", Validity: "effective", TerminalCode: "WORKFLOW_STOPPED", AdaptiveBoundaryPending: true}
	if err := db.Create(&step).Error; err != nil {
		t.Fatal(err)
	}
	OnSubAgentDone(t.Context(), db, nil, step.TaskID, "interrupted", "stopped", nil, &WorkflowChatContext{SessionID: s.ID, StepID: "a"})
	if err := db.First(&step, "id=?", step.ID).Error; err != nil || step.AdaptiveBoundaryPending {
		t.Fatalf("stopped callback retained pending boundary: %+v %v", step, err)
	}
}
