package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

func adaptiveTrialFixture(t *testing.T) (*gorm.DB, orm.WorkflowSession, orm.WorkflowConversationVersion) {
	t.Helper()
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.Model(&s).Update("intent_context", `{"text":"Keep it concise"}`).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	attempt := orm.WorkflowSessionStep{ID: "source-attempt", TaskID: "source-task", SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective", Attempt: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&attempt).Error; err != nil {
		t.Fatal(err)
	}
	slot := orm.WorkflowSlotRevision{ID: "source-old", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: 1, Attempt: 1, Selected: true, Validity: "effective", ChangeSource: "host", ProducerAttemptID: attempt.ID, ContentSnapshot: json.RawMessage(`"original verbose facts"`), CreatedAt: now}
	if err := db.Create(&slot).Error; err != nil {
		t.Fatal(err)
	}
	route := orm.WorkflowRouteDecision{ID: "route-old", SessionID: s.ID, FromStepID: "a", SourceAttemptID: attempt.ID, ActivatedJSON: json.RawMessage(`["b"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective", CreatedAt: now}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	applied, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "source-task", "a", "succeeded", "done", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
		p := updateProposal()
		p.Feedback = groundedFeedback()
		p.Experiment = &adaptiveExperiment{Hypothesis: "Remove redundant repetition", Checks: []adaptiveExecutionCheck{{Kind: "material_changed", StepID: "a", SlotID: "source"}}}
		p.Operations[0].GapID = "g1"
		if err := validateAdaptiveFeedback(r, p); err != nil {
			t.Fatal(err)
		}
		return p, nil
	})
	if err != nil || !applied {
		t.Fatalf("trial did not start: %v", err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	var v orm.WorkflowConversationVersion
	if err := db.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	if v.Selection != "trial" {
		t.Fatalf("candidate promoted before comparison: %+v", v)
	}
	return db, s, v
}
func completeAdaptiveTrialStep(t *testing.T, db *gorm.DB, s orm.WorkflowSession) {
	t.Helper()
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	a := orm.WorkflowSessionStep{ID: "candidate-attempt", TaskID: "candidate-task", SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective", Attempt: 2, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := db.Create(&a).Error; err != nil {
		t.Fatal(err)
	}
	slot := orm.WorkflowSlotRevision{ID: "candidate-slot", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: 2, Attempt: 2, Selected: true, Validity: "effective", ChangeSource: "host", ProducerAttemptID: a.ID, ContentSnapshot: json.RawMessage(`"concise facts"`), CreatedAt: time.Now().UTC()}
	if err := db.Create(&slot).Error; err != nil {
		t.Fatal(err)
	}
}
func TestAdaptiveTrialComparisonAndDurableRestore(t *testing.T) {
	for _, choice := range []string{"improved", "tie", "uncertain", "error", "budget", "disabled"} {
		t.Run(choice, func(t *testing.T) {
			db, s, v := adaptiveTrialFixture(t)
			completeAdaptiveTrialStep(t, db, s)
			before := adaptiveResult(t, db, s)
			if choice == "budget" {
				if err := db.Model(&before).Update("reassessments", before.ReassessmentLimit).Error; err != nil {
					t.Fatal(err)
				}
			}
			if choice == "disabled" {
				if err := db.Model(&s).Update("adaptive_enabled", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				if choice == "budget" {
					t.Fatal("comparison exceeded budget")
				}
				if r.Comparison == nil || r.WorkflowYAML != "" || len(r.History) != 0 {
					t.Fatal("judge received planner context")
				}
				raw, _ := json.Marshal(r.Comparison)
				if strings.Contains(string(raw), "source-old") || strings.Contains(string(raw), "candidate-slot") {
					t.Fatal("judge saw version identity")
				}
				if choice == "error" {
					return adaptiveProposal{}, errors.New("judge unavailable")
				}
				c := &adaptiveComparison{Preferred: "tie", Reason: "no observable improvement", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}
				if choice == "uncertain" {
					c.Preferred = "uncertain"
				}
				if choice == "improved" {
					c.Preferred = "b"
					if strings.Contains(string(r.Comparison.A), "concise facts") {
						c.Preferred = "a"
					}
					c.ImprovedGapIDs = []string{"g1"}
					c.Reason = "Same facts with less repetition"
				}
				return adaptiveProposal{Comparison: c}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if changed != (choice != "improved") {
				t.Fatalf("restore indication %v", changed)
			}
			db.First(&s, "id=?", s.ID)
			db.First(&v, "id=?", v.ID)
			run := adaptiveResult(t, db, s)
			if run.Adjustments != 1 || run.ExtraExecutions != 1 {
				t.Fatalf("rollback refunded spend: %+v", run)
			}
			if choice != "budget" && (calls != 1 || run.Comparisons != 1 || run.Evaluations != 2) {
				t.Fatalf("comparison not bounded or deduplicated: %+v", run)
			}
			wantNoImprovement := 0
			if choice == "tie" || choice == "disabled" {
				wantNoImprovement = 1
			}
			if run.NoImprovement != wantNoImprovement {
				t.Fatalf("non-improvement must require a completed comparison: choice=%s count=%d", choice, run.NoImprovement)
			}
			var selected []orm.WorkflowSlotRevision
			if err := db.Where("session_id=? AND selected=? AND validity='effective'", s.ID, true).Find(&selected).Error; err != nil {
				t.Fatal(err)
			}
			if len(selected) != 1 {
				t.Fatalf("incoherent selection: %+v", selected)
			}
			if choice == "improved" {
				if v.Selection != "adopted" || s.AdaptiveVersionID != v.ID || selected[0].ID != "candidate-slot" || run.NoImprovement != 0 {
					t.Fatal("win was not adopted")
				}
			} else {
				if v.Selection == "trial" || v.Selection == "adopted" || s.AdaptiveVersionID == v.ID || selected[0].ID != "source-old" {
					t.Fatalf("original not restored: %+v %+v", v, run)
				}
				var route orm.WorkflowRouteDecision
				db.First(&route, "id=?", "route-old")
				if route.Validity != "effective" || string(route.ActivatedJSON) != `["b"]` {
					t.Fatal("baseline routing not restored")
				}
				parentFiles, err := adaptiveFiles(db, s.WorkflowRevisionID)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(parentFiles["scenario/state.yml"], "Check the source evidence.") {
					t.Fatal("candidate graph remains selected")
				}
				// Another valid change receives a unique increasing version despite restored parent.
				if choice == "tie" {
					// The next quality round is reserved for final delivery.
					if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("final_evaluations", 1).Error; err != nil {
						t.Fatal(err)
					}
					var parent orm.WorkflowConversationVersion
					db.First(&parent, "id=?", s.AdaptiveVersionID)
					p := updateProposal()
					p.Operations[0].Instruction = "Use a table to retain facts."
					files, affected, err := applyAdaptivePatch(parentFiles, p)
					if err != nil {
						t.Fatal(err)
					}
					if err := commitAdaptiveOptimization(t.Context(), db, s, parent, files, affected, p); err != nil {
						t.Fatal(err)
					}
					var newest orm.WorkflowConversationVersion
					db.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest)
					if newest.DisplayVersion != "v0.5.2" {
						t.Fatalf("version reused: %s", newest.DisplayVersion)
					}
				}
			}
		})
	}
}
func TestAdaptiveTrialHonorsChangedUserGoal(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	completeAdaptiveTrialStep(t, db, s)
	intent := `{"text":"活动时间改为15:00，保留其他要求"}`
	if err := db.Model(&s).Update("intent_context", intent).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := settleAdaptiveTrial(t.Context(), db, s, v, orm.WorkflowAdaptiveAssessment{}, adaptiveDecision{Selection: "rejected", Reason: "tie"})
	if err != nil || changed {
		t.Fatalf("user's new goal was rolled back: %v", err)
	}
	db.First(&s, "id=?", s.ID)
	db.First(&v, "id=?", v.ID)
	if s.IntentContext != intent || v.Selection != "unverified" || adaptiveResult(t, db, s).StopReason != "user_changed" {
		t.Fatal("real user goal change was ignored")
	}
}

func TestAdaptiveTrialWaitsAndHonorsUserChanges(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "unrelated", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("candidate compared before rerun")
		return adaptiveProposal{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	adaptiveMaterial(t, db, s, "user's new material")
	changed, err := settleAdaptiveTrial(t.Context(), db, s, v, orm.WorkflowAdaptiveAssessment{}, adaptiveDecision{Selection: "rejected", Reason: "tie"})
	if err != nil || changed {
		t.Fatalf("manual state was rolled back: %v", err)
	}
	db.First(&v, "id=?", v.ID)
	if v.Selection != "unverified" || adaptiveResult(t, db, s).StopReason != "user_changed" {
		t.Fatal("manual edit not surfaced")
	}
	var human orm.WorkflowSlotRevision
	db.First(&human, "id=?", "material")
	if !human.Selected || human.Validity != "effective" {
		t.Fatal("human output overwritten")
	}
}

func TestAdaptiveNoImprovementStopsAndKeepsBestSnapshot(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	// Exercise final repair rounds; intermediate rounds now preserve that allowance.
	if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("final_evaluations", 1).Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	comparisons := 0
	reject := func(_ context.Context, _ adaptiveEvaluation) (adaptiveProposal, error) {
		comparisons++
		return adaptiveProposal{Comparison: &adaptiveComparison{Preferred: "tie", Reason: "No observable gain", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}}, nil
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", reject); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	var parent orm.WorkflowConversationVersion
	db.First(&parent, "id=?", s.AdaptiveVersionID)
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	p := updateProposal()
	p.Feedback = groundedFeedback()
	p.Operations[0].GapID = "g1"
	p.Operations[0].Instruction = "Use a concise table."
	changed, affected, err := applyAdaptivePatch(files, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, p); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	// A failed trial is a separate attempt, never overwritten on retry.
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "second-trial", TaskID: "second-task", SessionID: s.ID, StepID: "a", Attempt: 3, Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "second-slot", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: 3, Attempt: 3, Selected: true, Validity: "effective", ChangeSource: "host", ProducerAttemptID: "second-trial", ContentSnapshot: json.RawMessage(`"facts in a concise table"`)}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "second-task", "a", "succeeded", "done", reject); err != nil {
		t.Fatal(err)
	}
	run := adaptiveResult(t, db, s)
	if comparisons != 2 || run.NoImprovement != 2 || run.StopReason != "no_improvement" || run.Adjustments != 2 || run.ExtraExecutions != 2 {
		t.Fatalf("no improvement was not bounded: %+v", run)
	}
	var best orm.WorkflowAdaptiveAssessment
	db.First(&best, "id=?", run.BestAssessmentID)
	if !strings.Contains(best.ArtifactsJSON, "original verbose facts") || strings.Contains(best.ArtifactsJSON, "concise facts") {
		t.Fatal("original best snapshot lost")
	}
	db.First(&v, "id=?", v.ID)
	repeated, err := repeatsRejectedAdaptivePlan([]orm.WorkflowConversationVersion{v}, updateProposal())
	if err != nil || !repeated {
		t.Fatalf("ineffective plan was forgotten: %v", err)
	}
	if response := adaptiveRequest(t, GetAdaptiveBest, http.MethodGet, s.ID, "", "another-user", ""); response.Code != http.StatusNotFound {
		t.Fatal("best snapshot leaked across owners")
	}
	if response := adaptiveRequest(t, GetAdaptiveBest, http.MethodGet, s.ID, "", s.CreateUserID, ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "original verbose facts") {
		t.Fatal("best snapshot unavailable to owner")
	}
	// First-time normal downstream execution is not blocked by the optimization stop.
	db.First(&s, "id=?", s.ID)
	if err := reserveAdaptiveExecutions(db, s, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); !errors.Is(err, errAdaptiveBudget) {
		t.Fatalf("retry bypassed stop: %v", err)
	}
}

func TestAdaptiveComparisonSelectionIsAtomicAndFenced(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	completeAdaptiveTrialStep(t, db, s)
	snapshot, err := adaptiveSnapshot(t.Context(), db, s)
	if err != nil {
		t.Fatal(err)
	}
	_, a, claimed, err := claimAdaptiveAssessment(t.Context(), db, s, "comparison", "a", snapshot)
	if err != nil || !claimed {
		t.Fatalf("claim: %v", err)
	}
	a.Phase = "completed"
	a.Verdict = "needs_improvement"
	a.Summary = "No improvement"
	a.ChecksJSON = `[]`
	// Simulate a storage error between saving the assessment and selecting a version.
	hook := "test:adaptive_selection_failure"
	if err := db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "workflow_conversation_versions" {
			tx.AddError(errors.New("selection write failed"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	_, err = settleAdaptiveTrial(t.Context(), db, s, v, a, adaptiveDecision{Selection: "rejected", Reason: "tie"})
	db.Callback().Update().Remove(hook)
	if err == nil {
		t.Fatal("injected storage failure was swallowed")
	}
	var persisted orm.WorkflowAdaptiveAssessment
	db.First(&persisted, "id=?", a.ID)
	db.First(&v, "id=?", v.ID)
	if persisted.Phase != "evaluating" || v.Selection != "trial" || adaptiveResult(t, db, s).NoImprovement != 0 {
		t.Fatal("partial decision committed")
	}
	// A concurrent stop invalidates the old evaluation; it cannot restore a stopped run.
	if err := db.Model(&s).Updates(map[string]any{"state_version": s.StateVersion + 1, "status": "stopped"}).Error; err != nil {
		t.Fatal(err)
	}
	// Updates mutated the local struct; use the original state version for the stale callback.
	s.StateVersion--
	if _, err := settleAdaptiveTrial(t.Context(), db, s, v, a, adaptiveDecision{Selection: "rejected", Reason: "tie"}); !errors.Is(err, errAdaptiveConflict) {
		t.Fatalf("stop fence: %v", err)
	}
}

func TestAdaptiveComparisonRejectsMissingOriginalDeliverables(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	completeAdaptiveTrialStep(t, db, s)
	if err := db.Model(&orm.WorkflowSlotRevision{}).Where("id=?", "candidate-slot").Update("selected", false).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("judge cannot waive missing deliverables")
		return adaptiveProposal{}, nil
	})
	if err != nil || !changed {
		t.Fatalf("missing artifacts did not restore baseline: %v", err)
	}
	db.First(&v, "id=?", v.ID)
	if v.Selection != "unverified" {
		t.Fatal("missing evidence claimed as improvement")
	}
}

func TestAdaptiveTrialPreservesManualListOrder(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	order := orm.WorkflowSlotOrder{SessionID: s.ID, SlotID: "slides", OrderList: json.RawMessage(`[0,1]`), OrderVersion: 1}
	if err := db.Create(&order).Error; err != nil {
		t.Fatal(err)
	}
	trial.Orders = []orm.WorkflowSlotOrder{order}
	raw, _ := json.Marshal(trial)
	if err := db.Model(&v).Update("trial_json", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	if err := ReorderSlot(t.Context(), db, s.ID, "slides", []int{1, 0}, 1); err != nil {
		t.Fatal(err)
	}
	changed, err := settleAdaptiveTrial(t.Context(), db, s, v, orm.WorkflowAdaptiveAssessment{}, adaptiveDecision{Selection: "rejected", Reason: "tie"})
	if err != nil || changed {
		t.Fatalf("manual ordering was rolled back: %v", err)
	}
	db.First(&order, "session_id=? AND slot_id=?", s.ID, "slides")
	var ordering []int
	if err := json.Unmarshal(order.OrderList, &ordering); err != nil {
		t.Fatal(err)
	}
	if len(ordering) != 2 || ordering[0] != 1 || ordering[1] != 0 {
		t.Fatal("user ordering lost")
	}
	db.First(&v, "id=?", v.ID)
	if v.Selection != "unverified" {
		t.Fatal("manual intervention not recorded")
	}
}

func TestAdaptiveOldCallbackCannotRejectAnUnresolvedCandidate(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	completeAdaptiveTrialStep(t, db, s)
	// A replay of the baseline callback is not exhausted comparison allowance.
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "source-task", "a", "succeeded", "replayed", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("duplicate inference")
		return adaptiveProposal{}, nil
	})
	if err != nil || changed {
		t.Fatalf("duplicate callback mutated the trial: %v", err)
	}
	db.First(&v, "id=?", v.ID)
	if v.Selection != "trial" || adaptiveResult(t, db, s).NoImprovement != 0 {
		t.Fatal("replay rejected candidate")
	}
}

func TestAdaptiveInsertedReportWaitsForConsumer(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	// A new report targets its consumer even when that consumer has never run.
	trial.Targets = nil
	if err := finishAdaptiveTrialCapture(db, &trial, adaptiveProposal{Operations: []adaptiveOperation{{Kind: "insert_step", StepID: "check", Before: "b", After: "a"}}}); err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	if err := db.Create(&orm.WorkflowSessionStep{ID: "check-done", SessionID: s.ID, StepID: "check", Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	ready, err := adaptiveTrialReady(db, s, trial)
	if err != nil || ready {
		t.Fatalf("report compared before consumer: %v %v", ready, err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "consumer-done", SessionID: s.ID, StepID: "b", Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	ready, err = adaptiveTrialReady(db, s, trial)
	if err != nil || !ready {
		t.Fatalf("consumer boundary not admitted: %v %v", ready, err)
	}
}

func TestAdaptiveRollbackOfFailedBaselineSettlesWithoutNewCallback(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	trial.Parent.Status = SessionStatusFailed
	trial.Routes = nil
	raw, _ := json.Marshal(trial)
	if err := db.Model(&v).Update("trial_json", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("id=?", "source-attempt").Update("status", "failed").Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{Comparison: &adaptiveComparison{Preferred: "uncertain", Reason: "insufficient evidence", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}}, nil
	})
	if err != nil || !changed {
		t.Fatalf("rollback failed: %v %v", changed, err)
	}
	run := adaptiveResult(t, db, s)
	if run.Result != "partial" || run.Acceptance == "passed" {
		t.Fatalf("failed restored run did not settle: %+v", run)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if s.Status != SessionStatusFailed {
		t.Fatalf("wrong session terminal state: %s", s.Status)
	}
	settled, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, false, false)
	if err != nil || !settled {
		t.Fatalf("callback ignored restored terminal: %v %v", settled, err)
	}
}

func TestAdaptiveUnavailableJudgeDoesNotCountAsNoImprovement(t *testing.T) {
	db, s, _ := adaptiveTrialFixture(t)
	// Exercise final repair rounds; intermediate rounds now preserve that allowance.
	if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("final_evaluations", 1).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if i > 0 {
			var parent orm.WorkflowConversationVersion
			db.First(&parent, "id=?", s.AdaptiveVersionID)
			files, err := adaptiveFiles(db, s.WorkflowRevisionID)
			if err != nil {
				t.Fatal(err)
			}
			p := updateProposal()
			p.Feedback = groundedFeedback()
			p.Operations[0].Instruction = "Use a concise evidence table."
			out, affected, err := applyAdaptivePatch(files, p)
			if err != nil {
				t.Fatal(err)
			}
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, p); err != nil {
				t.Fatal(err)
			}
			db.First(&s, "id=?", s.ID)
		}
		if err := reserveAdaptiveExecutions(db, s, []string{"a"}); err != nil {
			t.Fatal(err)
		}
		task := fmt.Sprintf("candidate-%d", i)
		a := orm.WorkflowSessionStep{ID: task, TaskID: task, SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective", Attempt: i + 2}
		if err := db.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
		slot := orm.WorkflowSlotRevision{ID: task, SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: i + 2, Attempt: i + 2, Selected: true, Validity: "effective", ChangeSource: "host", ProducerAttemptID: a.ID, ContentSnapshot: json.RawMessage(`"concise candidate facts"`)}
		if err := db.Create(&slot).Error; err != nil {
			t.Fatal(err)
		}
		_, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, task, "a", "succeeded", "done", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
			if r.Comparison == nil {
				t.Fatal("expected comparison")
			}
			return adaptiveProposal{}, errors.New("judge returned HTTP 503")
		})
		if err != nil {
			t.Fatal(err)
		}
		db.First(&s, "id=?", s.ID)
	}
	run := adaptiveResult(t, db, s)
	if run.NoImprovement != 0 || run.StopReason == "no_improvement" {
		t.Fatalf("unavailable judge misclassified as measured non-improvement: count=%d stop=%s adjustments=%d", run.NoImprovement, run.StopReason, run.Adjustments)
	}
	if run.Adjustments != 2 || run.Comparisons != 2 || run.ExtraExecutions != 2 {
		t.Fatalf("inconclusive trials must still consume budgets: %+v", run)
	}
}

func TestAdaptiveTrialSkipsEvidenceReadsBeforeComparableBoundary(t *testing.T) {
	for _, boundary := range []string{"live attempt", "unfinished targets", "duplicate callback"} {
		t.Run(boundary, func(t *testing.T) {
			db, s, _ := adaptiveTrialFixture(t)
			if boundary != "unfinished targets" {
				completeAdaptiveTrialStep(t, db, s)
			}
			if boundary == "live attempt" {
				if err := db.Model(&orm.WorkflowSessionStep{}).Where("id=?", "candidate-attempt").Update("status", "running").Error; err != nil {
					t.Fatal(err)
				}
			}
			if boundary == "duplicate callback" {
				s.AdaptiveAttemptID = "candidate-task"
				if err := db.Model(&s).Update("adaptive_attempt_id", s.AdaptiveAttemptID).Error; err != nil {
					t.Fatal(err)
				}
			}
			// An inaccessible artifact must not be read by a callback that cannot yet
			// compare. This also catches needless external/file I/O before readiness.
			missing := "missing-human-artifact"
			if err := db.Create(&orm.WorkflowSlotRevision{ID: "unavailable-evidence", SessionID: s.ID, SlotID: "unused", Slot: "unused", StepID: "a", Revision: 1, Attempt: 1, Selected: true, Validity: "effective", ChangeSource: "human", HumanArtifactID: &missing}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := adaptiveSnapshot(t.Context(), db, s); err == nil {
				t.Fatal("invalid fixture: snapshot unexpectedly readable")
			}
			before := adaptiveResult(t, db, s)
			handled, changed, err := optimizeAdaptiveTrialBoundary(t.Context(), db, s, "candidate-task", "a", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				t.Fatal("premature comparison")
				return adaptiveProposal{}, nil
			})
			if err != nil || !handled || changed {
				t.Fatalf("premature snapshot: handled=%v changed=%v err=%v", handled, changed, err)
			}
			after := adaptiveResult(t, db, s)
			if before.Reassessments != after.Reassessments || before.Comparisons != after.Comparisons || before.NoImprovement != after.NoImprovement {
				t.Fatal("ineligible callback changed budgets")
			}
		})
	}
}

func TestAdaptiveComparisonUsesSameEvidenceForRegression(t *testing.T) {
	for _, outcome := range []string{"shared_unknown", "regression_unknown", "regression_unmet", "explicit_regression"} {
		t.Run(outcome, func(t *testing.T) {
			db, s, v := adaptiveTrialFixture(t)
			completeAdaptiveTrialStep(t, db, s)
			trial, err := decodeAdaptiveTrial(v)
			if err != nil {
				t.Fatal(err)
			}
			// Earlier assessment had more confident evidence. Today's A/B judge
			// cannot establish the same criterion on either side.
			historical, _ := json.Marshal(testAdaptiveVerdict("passed", 2).Checks)
			if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("id=?", trial.BaselineID).Update("checks_json", string(historical)).Error; err != nil {
				t.Fatal(err)
			}
			_, err = optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
				before, after := testAdaptiveVerdict("unknown", 0), testAdaptiveVerdict("unknown", 0)
				if outcome == "regression_unknown" {
					before = testAdaptiveVerdict("passed", 2)
				}
				if outcome == "regression_unmet" {
					before, after = testAdaptiveVerdict("passed", 2), testAdaptiveVerdict("needs_improvement", 1)
				}
				c := &adaptiveComparison{Preferred: "b", Reason: "Observed local content improvement", ImprovedGapIDs: []string{"g1"}, A: before, B: after}
				if outcome == "explicit_regression" {
					c.RegressedRequirementIDs = []string{"criterion:a:0"}
				}
				if strings.Contains(string(request.Comparison.A), "concise facts") {
					c.Preferred, c.A, c.B = "a", after, before
				}
				return adaptiveProposal{Comparison: c}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.First(&v, "id=?", v.ID).Error; err != nil {
				t.Fatal(err)
			}
			if (v.Selection == "adopted") != (outcome == "shared_unknown") {
				t.Fatalf("wrong selection for %s: %s %s", outcome, v.Selection, v.ComparisonJSON)
			}
			if outcome == "shared_unknown" && adaptiveResult(t, db, s).Acceptance != "unknown" {
				t.Fatal("local adoption falsely promoted unknown acceptance to passed")
			}
		})
	}
}

func TestAdaptiveCompletenessCountsPublishedOutputsNotCorrectedInputs(t *testing.T) {
	original := adaptiveArtifact{ID: "published", SlotID: "source", Value: json.RawMessage(`"original"`)}
	corrected := adaptiveArtifact{ID: "input", SlotID: "source", InputFor: []string{"consumer"}, Value: json.RawMessage(`"corrected"`)}
	before := string(mustJSON([]adaptiveArtifact{original, corrected}))
	for _, test := range []struct {
		after    []adaptiveArtifact
		complete bool
	}{
		{[]adaptiveArtifact{original}, true},
		{[]adaptiveArtifact{corrected}, false},
		{[]adaptiveArtifact{original, corrected}, true},
	} {
		complete, err := adaptiveComparableArtifacts(before, string(mustJSON(test.after)))
		if err != nil || complete != test.complete {
			t.Fatalf("detached input confused with delivery: complete=%v err=%v", complete, err)
		}
	}
}
