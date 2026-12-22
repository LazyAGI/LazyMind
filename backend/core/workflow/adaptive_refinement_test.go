package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveAcceptedIncompleteResultContinuesAtFinalBoundary(t *testing.T) {
	for _, mode := range []string{"repair", "no_plan", "passed", "disabled", "final_budget", "adjustment_budget"} {
		t.Run(mode, func(t *testing.T) {
			db, s, v := adaptiveTrialFixture(t)
			completeAdaptiveTrialStep(t, db, s)
			if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				t.Fatal(err)
			}
			run := adaptiveResult(t, db, s)
			if mode == "disabled" {
				if err := db.Model(&s).Update("adaptive_enabled", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "final_budget" {
				if err := db.Model(&run).Update("final_evaluations", run.FinalEvaluationLimit-1).Error; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "adjustment_budget" {
				if err := db.Model(&run).Update("adjustments", run.AdjustmentLimit).Error; err != nil {
					t.Fatal(err)
				}
			}
			comparisons, plans := 0, 0
			evaluate := func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
				if r.Comparison != nil {
					comparisons++
					c := &adaptiveComparison{Preferred: "b", Reason: "Less repetition, but still redundant", ImprovedGapIDs: []string{"g1"}, A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}
					if strings.Contains(string(r.Comparison.A), "concise facts") {
						c.Preferred = "a"
					}
					if mode == "passed" {
						if c.Preferred == "a" {
							c.A = testAdaptiveVerdict("passed", 2)
						} else {
							c.B = testAdaptiveVerdict("passed", 2)
						}
					}
					return adaptiveProposal{Comparison: c}, nil
				}
				plans++
				if r.StepID != "__workflow__" || !strings.Contains(r.Artifacts, "concise facts") {
					t.Fatalf("follow-up lost selected evidence: %+v", r)
				}
				p := updateProposal()
				p.Summary = "Remove remaining repetition"
				p.Feedback = groundedFeedback()
				p.Feedback.Gaps[0].ArtifactIDs = []string{"candidate-slot"}
				p.Operations[0].GapID = "g1"
				p.Operations[0].Instruction = "Keep each fact only once."
				if mode == "no_plan" {
					p.Operations = nil
				}
				return p, nil
			}
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", evaluate)
			if err != nil {
				t.Fatal(err)
			}
			wantPlans := 1
			if mode == "passed" || mode == "disabled" || mode == "final_budget" {
				wantPlans = 0
			}
			if comparisons != 1 || plans != wantPlans || changed != (mode == "repair") {
				t.Fatalf("comparison=%d planning=%d changed=%v", comparisons, plans, changed)
			}
			if err := db.First(&v, "id=?", v.ID).Error; err != nil {
				t.Fatal(err)
			}
			if v.Selection != "adopted" {
				t.Fatal("improvement not retained")
			}
			run = adaptiveResult(t, db, s)
			if run.NoImprovement != 0 || run.BestAssessmentID == "" {
				t.Fatal("improved evidence lost")
			}
			expectedReason := map[string]string{"no_plan": "planner_no_candidate", "final_budget": "final_evaluation_budget", "adjustment_budget": "adjustment_budget"}[mode]
			if run.StopReason != expectedReason {
				t.Fatalf("stop reason %q, want %q", run.StopReason, expectedReason)
			}
			if mode == "repair" {
				var versions []orm.WorkflowConversationVersion
				if err := db.Where("session_id=?", s.ID).Order("ordinal").Find(&versions).Error; err != nil {
					t.Fatal(err)
				}
				if len(versions) != 3 || versions[2].Selection != "trial" || run.Adjustments != 2 {
					t.Fatalf("second round not admitted: %+v", versions)
				}
			}
			before := run.Evaluations
			// Delivery of the same callback cannot spend or create another round.
			if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", evaluate); err != nil {
				t.Fatal(err)
			}
			if adaptiveResult(t, db, s).Evaluations != before || plans != wantPlans || comparisons != 1 {
				t.Fatal("replayed callback spent another evaluation")
			}
		})
	}
}

func TestAdaptiveRejectedFinalTrialUsesNoImprovementLimit(t *testing.T) {
	for _, prior := range []int{0, 1} {
		t.Run(fmt.Sprint(prior), func(t *testing.T) {
			db, s, v := adaptiveTrialFixture(t)
			// Exercise a terminal baseline; intermediate rollback is covered separately.
			checkpoint, err := decodeAdaptiveTrial(v)
			if err != nil {
				t.Fatal(err)
			}
			checkpoint.Parent.Status = SessionStatusCompleted
			last := orm.WorkflowSessionStep{ID: "baseline-last", TaskID: "baseline-last-task", SessionID: s.ID, StepID: "b", Attempt: 1, Status: "succeeded", Validity: "effective"}
			if err := db.Create(&last).Error; err != nil {
				t.Fatal(err)
			}
			checkpoint.Attempts = append(checkpoint.Attempts, adaptiveAttemptCheckpoint{ID: last.ID, StepID: "b", Validity: "effective"})
			output := orm.WorkflowSlotRevision{ID: "baseline-result", SessionID: s.ID, SlotID: "result", Slot: "result", StepID: "b", Revision: 1, Attempt: 1, ProducerAttemptID: last.ID, Selected: true, Validity: "effective", ChangeSource: "host", ContentSnapshot: json.RawMessage(`"retained result"`)}
			if err := db.Create(&output).Error; err != nil {
				t.Fatal(err)
			}
			checkpoint.Slots = append(checkpoint.Slots, adaptiveSlotCheckpoint{ID: output.ID, Validity: "effective", Selected: true})
			route := orm.WorkflowRouteDecision{ID: "baseline-end", SessionID: s.ID, FromStepID: "b", SourceAttemptID: last.ID, ActivatedJSON: json.RawMessage(`["__end__"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
			if err := db.Create(&route).Error; err != nil {
				t.Fatal(err)
			}
			checkpoint.Routes = append(checkpoint.Routes, route)
			raw, err := json.Marshal(checkpoint)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&v).Update("trial_json", string(raw)).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("id=?", checkpoint.BaselineID).Update("complete", true).Error; err != nil {
				t.Fatal(err)
			}
			completeAdaptiveTrialStep(t, db, s)
			if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				t.Fatal(err)
			}
			run := adaptiveResult(t, db, s)
			if err := db.Model(&run).Updates(map[string]any{"no_improvement": prior, "final_evaluations": 1}).Error; err != nil {
				t.Fatal(err)
			}
			plans := 0
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
				if r.Comparison != nil {
					return adaptiveProposal{Comparison: &adaptiveComparison{Preferred: "tie", Reason: "No observable improvement", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}}, nil
				}
				plans++
				if !strings.Contains(r.Artifacts, "original verbose facts") || strings.Contains(r.Artifacts, "concise facts") {
					t.Fatal("planner did not receive restored evidence")
				}
				p := updateProposal()
				p.Feedback = groundedFeedback()
				p.Operations[0].GapID = "g1"
				p.Operations[0].Instruction = "Try a concise table instead."
				return p, nil
			})
			if err != nil || !changed {
				t.Fatalf("rollback: %v", err)
			}
			run = adaptiveResult(t, db, s)
			if prior == 0 {
				if plans != 1 || run.Adjustments != 2 || run.Result != "running" || run.NoImprovement != 1 {
					t.Fatalf("stopped after first tie: %+v plans=%d", run, plans)
				}
			} else {
				if plans != 0 || run.StopReason != "no_improvement" || run.Result != "partial" || run.NoImprovement != 2 {
					t.Fatalf("ignored no-improvement limit: %+v plans=%d", run, plans)
				}
			}
			if err := db.First(&v, "id=?", v.ID).Error; err != nil {
				t.Fatal(err)
			}
			if v.Selection != "rejected" {
				t.Fatal("failed candidate was retained")
			}
		})
	}
}
