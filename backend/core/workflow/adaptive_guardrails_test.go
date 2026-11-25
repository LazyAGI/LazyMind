package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/core/subagent"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
)

func adaptiveEvaluatorFixture(t *testing.T) (*gorm.DB, orm.WorkflowSession) {
	t.Helper()
	db, s, _, _ := adaptiveFixture(t)
	modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
	t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
	return db, s
}
func adaptiveResult(t *testing.T, db *gorm.DB, s orm.WorkflowSession) orm.WorkflowAdaptiveRun {
	t.Helper()
	var run orm.WorkflowAdaptiveRun
	if err := db.First(&run, "session_id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	return run
}
func adaptiveMaterial(t *testing.T, db *gorm.DB, s orm.WorkflowSession, text string) {
	t.Helper()
	slot := orm.WorkflowSlotRevision{ID: "material", SessionID: s.ID, SlotID: "result", Slot: "result", StepID: "b", Revision: 1, Attempt: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(fmt.Sprintf(`{"text":%q}`, text)), CreatedAt: time.Now().UTC()}
	if err := db.Save(&slot).Error; err != nil {
		t.Fatal(err)
	}
}

func TestAdaptiveBudgetIsDurableDeduplicatedAndCheckedBeforeInference(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	evaluate := func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{Summary: "insufficient evidence", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
	}
	for _, task := range []string{"a", "b", "a"} {
		if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, task, "a", "succeeded", "done", evaluate); err != nil {
			t.Fatal(err)
		}
	}
	run := adaptiveResult(t, db, s)
	if run.Evaluations != 2 {
		t.Fatalf("replayed older callback charged: %+v", run)
	}
	for _, enabled := range []string{"false", "true"} {
		if rec := adaptiveRequest(t, SetAdaptiveEnabled, http.MethodPut, s.ID, "", "user-a", `{"enabled":`+enabled+`}`); rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	reloaded := adaptiveResult(t, db, s)
	if reloaded.Evaluations != 2 || !reloaded.Deadline.Equal(run.Deadline) {
		t.Fatal("toggle reset allowance")
	}
	if err := db.Model(&run).Update("evaluations", run.EvaluationLimit).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "c", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("inference after budget exhaustion")
		return adaptiveProposal{}, nil
	})
	if err != nil || changed {
		t.Fatalf("budget admission: %v", err)
	}
	if adaptiveResult(t, db, s).StopReason != "evaluation_budget" {
		t.Fatal("budget stop not recorded")
	}
}

func TestAdaptiveNoImprovementStopsAndKeepsBestSnapshot(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	adaptiveMaterial(t, db, s, "best original output")
	for i, met := range []int{1, 0, 0} {
		if i > 0 {
			adaptiveMaterial(t, db, s, "regressed output")
		}
		changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, fmt.Sprint(i), "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
			p := updateProposal()
			p.Assessment = testAdaptiveVerdict("needs_improvement", met)
			return p, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if changed != (i < 2) {
			t.Fatalf("unexpected adjustment at round %d", i)
		}
	}
	run := adaptiveResult(t, db, s)
	if run.Adjustments != 2 || run.NoImprovement != 2 || run.StopReason != "no_improvement" {
		t.Fatalf("no improvement policy: %+v", run)
	}
	rec := adaptiveRequest(t, GetAdaptiveBest, http.MethodGet, s.ID, "", "user-a", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "best original output") || strings.Contains(rec.Body.String(), "regressed output") {
		t.Fatal(rec.Body.String())
	}
	if denied := adaptiveRequest(t, GetAdaptiveBest, http.MethodGet, s.ID, "", "another-user", ""); denied.Code != 404 {
		t.Fatal("best snapshot leaked across owners")
	}
	var current orm.WorkflowSlotRevision
	db.First(&current, "id=?", "material")
	if !strings.Contains(string(current.ContentSnapshot), "regressed output") {
		t.Fatal("best view overwrote current output")
	}
	// A normal new step can still run; retries cannot defeat early stopping.
	attempt := orm.WorkflowSessionStep{ID: "old", TaskID: "old", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "succeeded", Validity: "stale"}
	if err := db.Create(&attempt).Error; err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); !errors.Is(err, errAdaptiveBudget) {
		t.Fatalf("retry bypassed stop: %v", err)
	}
}

func TestAdaptiveUnifiedExecutionBudgetCountsAddedAndDependentAttempts(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("execution_limit", 2).Error; err != nil {
		t.Fatal(err)
	}
	// Stale downstream attempts still count as prior work; invalidation cannot erase usage.
	for _, id := range []string{"a", "b"} {
		if err := db.Create(&orm.WorkflowSessionStep{ID: id, TaskID: id, SessionID: s.ID, StepID: id, Attempt: 1, Status: "succeeded", Validity: "stale"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	err = common.TransactionWithSQLiteBusyRetry(t.Context(), db, func(tx *gorm.DB) error { return reserveAdaptiveExecutions(tx, s, []string{"a", "b", "new_check"}) })
	if !errors.Is(err, errAdaptiveBudget) || adaptiveResult(t, db, s).ExtraExecutions != 0 {
		t.Fatal("rejected batch consumed budget or launched")
	}
	if err := common.TransactionWithSQLiteBusyRetry(t.Context(), db, func(tx *gorm.DB) error { return reserveAdaptiveExecutions(tx, s, []string{"b", "new_check"}) }); err != nil {
		t.Fatal(err)
	}
	if adaptiveResult(t, db, s).ExtraExecutions != 2 {
		t.Fatal("inserted/dependent execution not counted")
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); !errors.Is(err, errAdaptiveBudget) {
		t.Fatal("unbounded extra execution")
	}
}

func TestAdaptiveAcceptanceSeparatesCompletionFromSuccess(t *testing.T) {
	for _, verdict := range []string{"passed", "needs_improvement", "unknown", "blocked", "malformed"} {
		t.Run(verdict, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			adaptiveMaterial(t, db, s, "retained output")
			db.Model(&s).Update("status", SessionStatusCompleted)
			_, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "done", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				met := 0
				if verdict == "passed" {
					met = 2
				}
				v := testAdaptiveVerdict(verdict, met)
				if verdict == "blocked" {
					v = testAdaptiveVerdict("unknown", 0)
					v.Verdict = "blocked"
				}
				if verdict == "malformed" {
					v = adaptiveVerdict{}
				}
				return adaptiveProposal{Summary: "assessment", Assessment: v}, nil
			})
			if (verdict == "malformed") != (err != nil) {
				t.Fatalf("assessment error: %v", err)
			}
			if _, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, true, false); err != nil {
				t.Fatal(err)
			}
			run := adaptiveResult(t, db, s)
			if verdict == "passed" {
				if run.Result != "completed" || run.Acceptance != "passed" {
					t.Fatalf("valid pass lost: %+v", run)
				}
			} else {
				if run.Result != "partial" || run.Acceptance == "passed" || run.BestAssessmentID == "" {
					t.Fatalf("false pass or lost result: %+v", run)
				}
			}
		})
	}
}

func TestAdaptiveDeadlineAndLateAssessmentAreFenced(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	_, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "late", "a", "succeeded", "done", func(ctx context.Context, e adaptiveEvaluation) (adaptiveProposal, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Minute {
			t.Fatal("evaluation has no bounded timeout")
		}
		if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("deadline", time.Now().UTC().Add(-time.Second)).Error; err != nil {
			t.Fatal(err)
		}
		return updateProposal(), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	run := adaptiveResult(t, db, s)
	if run.StopReason != "deadline" || run.Adjustments != 0 {
		t.Fatal("late inference changed workflow")
	}
	if _, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, false, false); err != nil {
		t.Fatal(err)
	}
	if adaptiveResult(t, db, s).Result != "failed" {
		t.Fatal("deadline did not settle")
	}
}

func TestAdaptiveAcceptanceRejectsCriterionRemovalAndContradictions(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []adaptiveVerdict{{Verdict: "passed"}, {Verdict: "passed", Checks: testAdaptiveVerdict("needs_improvement", 0).Checks}, {Verdict: "unknown", Checks: []adaptiveCheck{{ID: "invented", Status: "unknown", Evidence: "gap"}}}} {
		if _, _, err := validateAdaptiveVerdict(run.CriteriaJSON, adaptiveProposal{Assessment: v}); err == nil {
			t.Fatal("invalid assessment accepted")
		}
	}
}

func TestAdaptiveBudgetRejectionSettlesAndReplaysThroughTransitionAPI(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("extra_executions", run.ExecutionLimit).Error; err != nil {
		t.Fatal(err)
	}
	prior := orm.WorkflowSessionStep{ID: "prior", TaskID: "prior", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "succeeded", Validity: "stale"}
	if err := db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Update("status", SessionStatusActive).Error; err != nil {
		t.Fatal(err)
	}
	req := transitionCommandRequest{CommandID: "budget-command", TargetStepID: "a", Operation: "execute", ExpectedStateVersion: s.StateVersion, GraphHash: s.GraphHash, TaskID: "should-not-launch"}
	response, status := transitionWorkflowSession(t.Context(), db, s.ID, req)
	if status != http.StatusConflict || response.Accepted || response.Error == nil || response.Error.Code != "ADAPTIVE_BUDGET_EXHAUSTED" {
		t.Fatalf("response=%+v status=%d error=%+v", response, status, response.Error)
	}
	var count int64
	db.Model(&orm.SubAgentTask{}).Where("id=?", req.TaskID).Count(&count)
	if count != 0 {
		t.Fatal("attempt escaped exhausted budget")
	}
	run = adaptiveResult(t, db, s)
	if run.Result != "failed" || run.StopReason != "execution_budget" || run.ExtraExecutions != run.ExecutionLimit {
		t.Fatalf("not settled: %+v", run)
	}
	db.First(&s, "id=?", s.ID)
	version := s.StateVersion
	replay, code := transitionWorkflowSession(t.Context(), db, s.ID, req)
	if code != http.StatusConflict || replay.Error.Code != response.Error.Code {
		t.Fatal("command replay changed")
	}
	db.First(&s, "id=?", s.ID)
	if s.StateVersion != version {
		t.Fatal("replay settled twice")
	}
}

func TestAdaptiveDeadlineRecoveryCancelsAndConfirmsWithoutUserPause(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	adaptiveMaterial(t, db, s, "preserved output")
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("deadline", time.Now().UTC().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"status": "active", "controller_host": "lazymind"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := subagent.CreateTask(t.Context(), db, subagent.CreateTaskInput{TaskID: "live", ConversationID: s.ConversationID, AgentType: "workflow_step", CreateUserID: s.CreateUserID}); err != nil {
		t.Fatal(err)
	}
	step := orm.WorkflowSessionStep{ID: "live-attempt", TaskID: "live", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "running", Validity: "effective", LeaseToken: "lease"}
	if err := db.Create(&step).Error; err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"executor_stopped":false}`))
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	if err := recoverAdaptiveBudgets(t.Context(), db, nil); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	if s.Status != "pausing" || s.LastStoppedAt != nil || calls != 1 {
		t.Fatalf("budget cancellation mislabeled: status=%s userStop=%v calls=%d", s.Status, s.LastStoppedAt, calls)
	}
	if run := adaptiveResult(t, db, s); run.Result != "partial" || run.StopReason != "deadline" {
		t.Fatalf("result not retained: %+v", run)
	}
	if err := ConfirmNativeStop(t.Context(), db, step.ID, step.LeaseToken); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	if s.Status != SessionStatusFailed {
		t.Fatalf("deadline became user input wait: %s", s.Status)
	}
	if err := recoverAdaptiveBudgets(t.Context(), db, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("confirmed deadline was cancelled again")
	}
}

func TestAdaptiveDisablingBeforeFirstUseDoesNotStartATimer(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if rec := adaptiveRequest(t, SetAdaptiveEnabled, http.MethodPut, s.ID, "", "user-a", `{"enabled":false}`); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Count(&count)
	if count != 0 {
		t.Fatal("disabled, unused adaptive mode started a deadline")
	}
}

func TestAdaptiveBestKeepsCompleteDeliveryDuringPartialRerun(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	adaptiveMaterial(t, db, s, "complete delivery")
	if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
		t.Fatal(err)
	}
	evaluate := func(met int) func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
			return adaptiveProposal{Summary: "needs improvement", Assessment: testAdaptiveVerdict("needs_improvement", met)}, nil
		}
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "finished", "b", "succeeded", "done", evaluate(0)); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Update("status", SessionStatusActive).Error; err != nil {
		t.Fatal(err)
	}
	adaptiveMaterial(t, db, s, "better source but no final delivery yet")
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "partial", "a", "succeeded", "done", evaluate(1)); err != nil {
		t.Fatal(err)
	}
	rec := adaptiveRequest(t, GetAdaptiveBest, http.MethodGet, s.ID, "", "user-a", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "complete delivery") || strings.Contains(rec.Body.String(), "better source") {
		t.Fatal("incomplete rerun displaced final delivery: " + rec.Body.String())
	}
}
