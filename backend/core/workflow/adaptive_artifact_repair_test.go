package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

func artifactRepairFixture(t *testing.T) (*gorm.DB, orm.WorkflowSession, adaptiveProposal) {
	t.Helper()
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.Model(&s).Updates(map[string]any{"status": "active", "intent_context": `{"text":"Keep it concise"}`}).Error; err != nil {
		t.Fatal(err)
	}
	for i, step := range []string{"a", "b"} {
		slot := []string{"source", "result"}[i]
		if err := db.Create(&orm.WorkflowSessionStep{ID: step + "-old", SessionID: s.ID, TaskID: step + "-task", StepID: step, Attempt: 1, Status: "succeeded", Validity: "effective", ResultJSON: `{}`, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&orm.WorkflowSlotRevision{ID: slot + "-old", SessionID: s.ID, SlotID: slot, Slot: slot, StepID: step, ProducerAttemptID: step + "-old", Attempt: 1, Revision: 1, Selected: true, Validity: "effective", ChangeSource: "ai", ContentSnapshot: json.RawMessage(`{"text":"Rate: 1.74761%. Preserve everything else."}`)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowAttemptInputBinding{ID: "input-b", SessionID: s.ID, AttemptID: "b-old", MaterialID: "source", MaterialRevisionID: "source-old", SourceType: "artifact"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "baseline", "__workflow__", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{Summary: "Numeric correction needed", Assessment: testAdaptiveVerdict("needs_improvement", 0), Feedback: groundedFeedback()}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Update("status", "completed").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	p := updateProposal()
	p.Feedback = groundedFeedback()
	p.Experiment = &adaptiveExperiment{Hypothesis: "Correct the rate without regenerating the source or consumer", Checks: []adaptiveExecutionCheck{{Kind: "material_changed", StepID: "a", SlotID: "source"}}}
	p.Operations = []adaptiveOperation{{Kind: "repair_artifacts", StepID: "a", StepLabel: "Source", GapID: "g1", Description: "Correct the rate and its existing reference", Instruction: "Correct only the evidenced numeric error.", Edits: []adaptiveTextEdit{{ArtifactID: "source-old", OldText: "Rate: 1.74761%", NewText: "Rate: 1.74760%"}, {ArtifactID: "result-old", OldText: "Rate: 1.74761%", NewText: "Rate: 1.74760%"}}}}
	return db, s, p
}

func TestAdaptiveArtifactRepairUsesRevisionsWithoutReexecutingSteps(t *testing.T) {
	for _, adopt := range []bool{true, false} {
		t.Run(map[bool]string{true: "adopt", false: "rollback"}[adopt], func(t *testing.T) {
			db, s, p := artifactRepairFixture(t)
			var parent orm.WorkflowConversationVersion
			db.First(&parent, "id=?", s.AdaptiveVersionID)
			files, err := adaptiveFiles(db, s.WorkflowRevisionID)
			if err != nil {
				t.Fatal(err)
			}
			unchanged, affected, err := applyAdaptivePatch(files, p)
			if err != nil {
				t.Fatal(err)
			}
			if len(affected) != 0 || unchanged["scenario/state.yml"] != files["scenario/state.yml"] {
				t.Fatal("artifact repair changed the graph")
			}
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, unchanged, affected, p); err != nil {
				t.Fatal(err)
			}
			db.First(&s, "id=?", s.ID)
			var candidate orm.WorkflowConversationVersion
			db.First(&candidate, "id=?", s.AdaptiveVersionID)
			var attempts int64
			db.Model(&orm.WorkflowSessionStep{}).Where("session_id=?", s.ID).Count(&attempts)
			if attempts != 2 || adaptiveResult(t, db, s).ExtraExecutions != 0 {
				t.Fatal("local edit reran successful steps")
			}
			if s.WorkflowRevisionID != parent.RevisionID {
				t.Fatal("local edit rewrote the workflow")
			}
			_, _, err = optimizeAdaptiveTrialBoundary(t.Context(), db, s, "repair-compare", "__workflow__", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
				if r.Comparison == nil {
					t.Fatal("independent comparison missing")
				}
				c := &adaptiveComparison{Preferred: "tie", Reason: "no improvement", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}
				if adopt {
					c.Preferred = "b"
					if strings.Contains(string(r.Comparison.A), "1.74760") {
						c.Preferred = "a"
					}
					c.ImprovedGapIDs = []string{"g1"}
				}
				return adaptiveProposal{Comparison: c}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			db.First(&candidate, "id=?", candidate.ID)
			expected := "rejected"
			number := "1.74761"
			if adopt {
				expected = "adopted"
				number = "1.74760"
			}
			if candidate.Selection != expected {
				t.Fatalf("comparison not settled: %s %s", candidate.Selection, candidate.ComparisonJSON)
			}
			slots, err := LoadSelectedSlots(t.Context(), db, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(slots) != 2 {
				t.Fatalf("missing outputs: %d", len(slots))
			}
			for _, slot := range slots {
				v, err := LoadSlotRevisionValue(t.Context(), db, slot)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(v), number) || !strings.Contains(string(v), "Preserve everything else.") {
					t.Fatal("incorrect or collateral edit", string(v))
				}
			}
			var binding orm.WorkflowAttemptInputBinding
			db.First(&binding, "id=?", "input-b")
			if binding.MaterialRevisionID != "source-old" {
				t.Fatal("original invocation history changed")
			}
		})
	}
}

func TestAdaptiveArtifactRepairRejectsIncompleteOrStaleBundleAtomically(t *testing.T) {
	for _, scenario := range []string{"missing_consumer", "ambiguous", "stale", "carrier", "publisher", "json", "validator"} {
		t.Run(scenario, func(t *testing.T) {
			db, s, p := artifactRepairFixture(t)
			switch scenario {
			case "missing_consumer":
				p.Operations[0].Edits = p.Operations[0].Edits[:1]
			case "ambiguous":
				p.Operations[0].Edits[0].OldText = "e"
			case "stale":
				p.Operations[0].Edits[0].ArtifactID = "old-version"
			case "carrier":
				db.Model(&orm.WorkflowSlotRevision{}).Where("id=?", "source-old").Update("content_snapshot", json.RawMessage(`{"text":"Rate: 1.74761%","path":"/immutable/document"}`))
			case "publisher", "json", "validator":
				var rev orm.WorkflowRevision
				if err := db.First(&rev, "id=?", s.WorkflowRevisionID).Error; err != nil {
					t.Fatal(err)
				}
				var graph graphengine.CompiledStateGraph
				if err := json.Unmarshal(rev.CompiledGraph, &graph); err != nil {
					t.Fatal(err)
				}
				if scenario == "publisher" {
					graph.Runtime.PublisherOwnedSlots = []string{"source"}
				}
				if scenario == "json" {
					graph.MaterialTypes["source"] = "json"
				}
				if scenario == "validator" {
					graph.Runtime.PostStepChecks = []graphengine.PostStepCheck{{StepID: "b", Tool: "verify"}}
				}
				raw, err := json.Marshal(graph)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&rev).Update("compiled_graph", raw).Error; err != nil {
					t.Fatal(err)
				}
			}
			var parent orm.WorkflowConversationVersion
			db.First(&parent, "id=?", s.AdaptiveVersionID)
			files, err := adaptiveFiles(db, s.WorkflowRevisionID)
			if err != nil {
				t.Fatal(err)
			}
			before := adaptiveResult(t, db, s)
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, files, nil, p); err == nil {
				t.Fatal("unsafe repair accepted")
			}
			after := adaptiveResult(t, db, s)
			if before.Adjustments != after.Adjustments {
				t.Fatal("failed preflight charged repair budget")
			}
			var count int64
			db.Model(&orm.WorkflowSlotRevision{}).Where("session_id=?", s.ID).Count(&count)
			if count != 2 {
				t.Fatal("partial write escaped transaction")
			}
		})
	}
}

func TestAdaptiveArtifactRepairComparesBeforeBoundaryReturns(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	calls := 0
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "local-edit", "a", "succeeded", "done", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		if r.Comparison == nil {
			if calls != 1 {
				t.Fatal("unexpected extra planning")
			}
			return p, nil
		}
		comparison := &adaptiveComparison{Preferred: "b", Reason: "Exact numeric correction, untouched content preserved", ImprovedGapIDs: []string{"g1"}, A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("passed", 2)}
		if strings.Contains(string(r.Comparison.A), "1.74760") {
			comparison.Preferred = "a"
			comparison.A, comparison.B = comparison.B, comparison.A
		}
		return adaptiveProposal{Comparison: comparison}, nil
	})
	if err != nil || !changed || calls != 2 {
		t.Fatalf("boundary: changed=%v calls=%d err=%v", changed, calls, err)
	}
	var newest orm.WorkflowConversationVersion
	if err := db.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
		t.Fatal(err)
	}
	if newest.Selection != "adopted" || adaptiveResult(t, db, s).ExtraExecutions != 0 {
		t.Fatalf("unsettled edit escaped boundary: %s", newest.Selection)
	}
}

func TestAdaptiveArtifactRepairDistinguishesActualEditsFromWording(t *testing.T) {
	op := adaptiveOperation{Kind: "repair_artifacts", StepID: "a", Instruction: "Fix the rate", Edits: []adaptiveTextEdit{{ArtifactID: "source-old", OldText: "1.74761%", NewText: "1.74760%"}}}
	key := adaptivePlanKey([]adaptiveOperation{op})
	op.Instruction = "Try a better way to correct the rate"
	if adaptivePlanKey([]adaptiveOperation{op}) != key {
		t.Fatal("rewriting the description bypassed rejection memory")
	}
	op.Edits[0].NewText = "1.74762%"
	if adaptivePlanKey([]adaptiveOperation{op}) == key {
		t.Fatal("a different numeric correction was treated as the same experiment")
	}
}
