package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

func TestAdaptiveReuseOpaqueDependenciesNeverReachEvaluator(t *testing.T) {
	for _, scenario := range []string{"missing_history", "missing_scope", "ambient_context", "different_binding", "external_read", "incomplete_call", "undeclared_input", "foreign_task"} {
		t.Run(scenario, func(t *testing.T) {
			db, s, _ := selectiveReuseFixtureConfigured(t, "original source", "", "", func(db *gorm.DB, s orm.WorkflowSession) {
				var calls, results orm.SubAgentStep
				if err := db.First(&calls, "id=?", "b-calls").Error; err != nil {
					t.Fatal(err)
				}
				if err := db.First(&results, "id=?", "b-results").Error; err != nil {
					t.Fatal(err)
				}
				var callLog, resultLog map[string]any
				if err := json.Unmarshal(calls.Content, &callLog); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(results.Content, &resultLog); err != nil {
					t.Fatal(err)
				}
				call := callLog["tool_calls"].([]any)[0].(map[string]any)
				result := resultLog["tool_results"].([]any)[0].(map[string]any)
				scope := result["workflow_input_scope"].(map[string]any)
				switch scenario {
				case "missing_history":
					if err := db.Delete(&orm.SubAgentStep{}, "task_id=?", "b-old").Error; err != nil {
						t.Fatal(err)
					}
					return
				case "missing_scope":
					delete(result, "workflow_input_scope")
				case "ambient_context":
					scope["closed"] = false
				case "different_binding":
					scope["inputs"] = []any{}
				case "external_read":
					call["name"], result["name"] = "read_file_resource", "read_file_resource"
				case "incomplete_call":
					resultLog["tool_results"] = resultLog["tool_results"].([]any)[1:]
				case "undeclared_input":
					call["args"].(map[string]any)["key"] = "outside"
				case "foreign_task":
					call["args"].(map[string]any)["task_ref"] = "other task"
				}
				for id, content := range map[string]any{"b-calls": callLog, "b-results": resultLog} {
					raw, _ := json.Marshal(content)
					if err := db.Model(&orm.SubAgentStep{}).Where("id=?", id).Update("content", json.RawMessage(raw)).Error; err != nil {
						t.Fatal(err)
					}
				}
			})
			completeReuseProducer(t, db, s, "original source")
			changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				t.Fatal("unrecorded external facts cannot be guessed by a reuse evaluator")
				return adaptiveProposal{}, nil
			})
			if err != nil || changed {
				t.Fatalf("opaque scope reused: %v %v", changed, err)
			}
			var attempt orm.WorkflowSessionStep
			if err := db.First(&attempt, "id=?", "b-old").Error; err != nil || attempt.Validity != "stale" {
				t.Fatal(attempt, err)
			}
			var version orm.WorkflowConversationVersion
			if err := db.First(&version, "id=?", s.AdaptiveVersionID).Error; err != nil {
				t.Fatal(err)
			}
			var trial adaptiveTrial
			if err := json.Unmarshal([]byte(version.TrialJSON), &trial); err != nil {
				t.Fatal(err)
			}
			if trial.Reuse.Candidates[0].Decision == nil || trial.Reuse.Candidates[0].Decision.Reuse {
				t.Fatal("missing explicit no-reuse receipt")
			}
		})
	}
}

func TestAdaptiveReuseLegacyPlanCannotBypassInputProof(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	var v orm.WorkflowConversationVersion
	if err := db.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	var trial adaptiveTrial
	if err := json.Unmarshal([]byte(v.TrialJSON), &trial); err != nil {
		t.Fatal(err)
	}
	for i := range trial.Reuse.Candidates {
		trial.Reuse.Candidates[i].InputsClosed = false
	}
	if err := persistAdaptiveReuse(db, &v, trial); err != nil {
		t.Fatal(err)
	}
	completeReuseProducer(t, db, s, "original source")
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("legacy evidence cannot grant reuse")
		return adaptiveProposal{}, nil
	})
	if err != nil || changed {
		t.Fatal(changed, err)
	}
}

func TestAdaptiveReuseScopeReadsAreBatchedAndClosedChainNeedsNoModel(t *testing.T) {
	reads := 0
	db, s, _ := selectiveReuseFixtureConfigured(t, "original source", "", "", func(db *gorm.DB, s orm.WorkflowSession) {
		if err := db.Callback().Query().After("gorm:query").Register("reuse-trace-reads", func(tx *gorm.DB) {
			if tx.Statement.Table == "sub_agent_steps" {
				reads++
			}
		}); err != nil {
			t.Fatal(err)
		}
	})
	defer db.Callback().Query().Remove("reuse-trace-reads")
	if reads != 1 {
		t.Fatalf("expected one batched history read, got %d", reads)
	}
	completeReuseProducer(t, db, s, "original source")
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("proven unchanged inputs should not add model round trips")
		return adaptiveProposal{}, nil
	})
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	assertReusedChain(t, db, s)
	if reads != 1 {
		t.Fatalf("reuse reread immutable worker histories: %d", reads)
	}
}
