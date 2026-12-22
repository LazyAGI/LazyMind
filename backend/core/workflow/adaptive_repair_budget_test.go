package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveDeferredProcessRepairDoesNotStopTheRun(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	if err := db.Model(&s).Update("status", SessionStatusActive).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("adjustments", 2).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "deferred-edit", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) { return p, nil })
	if err != nil || changed {
		t.Fatalf("deferral: changed=%v err=%v", changed, err)
	}
	run := adaptiveResult(t, db, s)
	if run.StopReason != "" || run.Adjustments != 2 || run.Result != "running" {
		t.Fatalf("ordinary execution stopped: %+v", run)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if s.Status != SessionStatusActive {
		t.Fatal("deferral changed session state")
	}
	var trials int64
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=? AND selection='trial'", s.ID).Count(&trials).Error; err != nil {
		t.Fatal(err)
	}
	if trials != 0 {
		t.Fatal("deferred repair created a partial trial")
	}
}

func TestAdaptiveRepairBudgetDefersProcessButKeepsFinalRepairs(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if err := reserveAdaptiveAdjustment(db, s, updateProposal()); err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveAdjustment(db, s, updateProposal()); !errors.Is(err, errAdaptiveRepairDeferred) {
		t.Fatalf("second intermediate repair should defer: %v", err)
	}
	run := adaptiveResult(t, db, s)
	if run.Adjustments != 1 || run.StopReason != "" || run.Result != "running" {
		t.Fatalf("deferral consumed final allowance or stopped ordinary execution: %+v", run)
	}
	s.Status = SessionStatusCompleted
	if err := reserveAdaptiveAdjustment(db, s, updateProposal()); err != nil {
		t.Fatal("first final repair", err)
	}
	// Final repairs can reopen the graph, but must retain access to their pool.
	s.Status = SessionStatusActive
	if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("final_evaluations", 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveAdjustment(db, s, updateProposal()); err != nil {
		t.Fatal("second final repair", err)
	}
	if err := reserveAdaptiveAdjustment(db, s, updateProposal()); !errors.Is(err, errAdaptiveBudget) {
		t.Fatal("total limit must still apply", err)
	}
	if adaptiveResult(t, db, s).Adjustments != 3 {
		t.Fatal("incorrect charged repairs")
	}
}

func TestAdaptiveFinalAssessmentResetsOnlyIntermediateNonImprovement(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("no_improvement", 2).Error; err != nil {
		t.Fatal(err)
	}
	s.Status = SessionStatusCompleted
	_, assessment, claimed, err := claimAdaptiveAssessment(t.Context(), db, s, "final-first", "__workflow__", "[]")
	if err != nil || !claimed {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if adaptiveResult(t, db, s).NoImprovement != 0 {
		t.Fatal("intermediate failures consumed final quality allowance")
	}
	if err := db.Model(&assessment).Update("phase", "completed").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("no_improvement", 1).Error; err != nil {
		t.Fatal(err)
	}
	_, _, claimed, err = claimAdaptiveAssessment(t.Context(), db, s, "final-second", "__workflow__", "[]")
	if err != nil || !claimed || adaptiveResult(t, db, s).NoImprovement != 1 {
		t.Fatalf("later final assessment reset the limit: %v %v", claimed, err)
	}
}

func TestAdaptivePlannerAllowanceMatchesFinalAdmission(t *testing.T) {
	for _, used := range []int{1, 2} {
		t.Run(string(rune('0'+used)), func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			run, err := ensureAdaptiveRun(db, s)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&run).Updates(map[string]any{"adjustments": used, "final_evaluations": 1}).Error; err != nil {
				t.Fatal(err)
			}
			// A reopened graph still owns final-stage capacity.
			s.Status = SessionStatusActive
			files, err := adaptiveFiles(db, s.WorkflowRevisionID)
			if err != nil {
				t.Fatal(err)
			}
			for remaining := 3 - used; remaining > 0; remaining-- {
				raw, err := adaptiveRuntimeEvidence(t.Context(), db, s, files)
				if err != nil {
					t.Fatal(err)
				}
				var runtime struct {
					RepairBudget adaptiveRepairAllowance `json:"repairBudget"`
				}
				if err := json.Unmarshal([]byte(raw), &runtime); err != nil {
					t.Fatal(err)
				}
				b := runtime.RepairBudget
				if !b.FinalPhase || b.AdjustmentsRemaining != remaining || b.RevisionOnlyAdjustmentsRemaining != remaining || b.FinalEvaluationsRemaining < 1 {
					t.Fatalf("incorrect final allowance: %+v", b)
				}
				if err := reserveAdaptiveAdjustment(db, s, updateProposal()); err != nil {
					t.Fatal("advertised repair refused", err)
				}
			}
			if err := reserveAdaptiveAdjustment(db, s, updateProposal()); !errors.Is(err, errAdaptiveBudget) {
				t.Fatal("total budget bypassed", err)
			}
		})
	}
}
