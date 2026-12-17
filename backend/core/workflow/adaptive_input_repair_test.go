package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

func TestAdaptiveInputRepairPreservesHistoryAndCorrectsFutureBinding(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Delete(&orm.WorkflowAttemptInputBinding{}, "id='input-b'").Error)
	must(db.Delete(&orm.WorkflowSlotRevision{}, "id='result-old'").Error)
	must(db.Delete(&orm.WorkflowSessionStep{}, "id='b-old'").Error)
	must(db.Model(&s).Update("status", SessionStatusActive).Error)
	must(db.First(&s, "id=?", s.ID).Error)
	// Publisher-owned source remains historical. Only its future input is edited.
	var revision orm.WorkflowRevision
	must(db.First(&revision, "id=?", s.WorkflowRevisionID).Error)
	var graph graphengine.CompiledStateGraph
	must(json.Unmarshal(revision.CompiledGraph, &graph))
	graph.Runtime.PublisherOwnedSlots = []string{"source"}
	must(db.Model(&revision).Update("compiled_graph", graph.JSON()).Error)
	baseline, err := adaptiveSnapshot(t.Context(), db, s)
	must(err)
	run := adaptiveResult(t, db, s)
	must(db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("id=?", run.LastAssessmentID).Update("artifacts_json", baseline).Error)
	p.Operations[0].Kind = "repair_inputs"
	p.Operations[0].Consumers = []string{"b"}
	p.Operations[0].Edits = p.Operations[0].Edits[:1]
	var parent orm.WorkflowConversationVersion
	must(db.First(&parent, "id=?", s.AdaptiveVersionID).Error)
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	must(err)
	must(commitAdaptiveOptimization(t.Context(), db, s, parent, files, nil, p))
	must(db.First(&s, "id=?", s.ID).Error)
	var old orm.WorkflowSlotRevision
	must(db.First(&old, "id='source-old'").Error)
	if !old.Selected || old.Validity != "effective" || !strings.Contains(string(old.ContentSnapshot), "1.74761") {
		t.Fatal("historical source changed")
	}
	snapshot, err := adaptiveSnapshot(t.Context(), db, s)
	must(err)
	if !strings.Contains(snapshot, "1.74760") || !strings.Contains(snapshot, `"inputFor":["b"]`) {
		t.Fatal("comparison lost corrected input scope", snapshot)
	}
	var evidence []adaptiveArtifact
	must(json.Unmarshal([]byte(snapshot), &evidence))
	if len(evidence) != 2 || evidence[0].ID != old.ID || len(evidence[0].InputFor) != 0 || len(evidence[1].InputFor) != 1 {
		t.Fatalf("published output and corrected input lost their distinct identities: %+v", evidence)
	}
	// Final feedback may cite the still-published source. It must not become an
	// unknown ID merely because a later reader received a corrected input.
	must(validateAdaptiveFeedback(adaptiveEvaluation{Intent: s.IntentContext, Artifacts: snapshot},
		adaptiveProposal{Feedback: groundedFeedback()}))
	var count int64
	must(db.Model(&orm.WorkflowSessionStep{}).Where("session_id=?", s.ID).Count(&count).Error)
	if count != 1 || adaptiveResult(t, db, s).ExtraExecutions != 0 {
		t.Fatal("upstream execution restarted")
	}
	_, _, err = optimizeAdaptiveTrialBoundary(t.Context(), db, s, "input-repair-judge", "a", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		if request.Comparison == nil {
			t.Fatal("input correction bypassed independent comparison")
		}
		receipts := append(request.Comparison.ExecutionA.InputCorrections, request.Comparison.ExecutionB.InputCorrections...)
		if len(receipts) != 1 || receipts[0].Used || receipts[0].Consumer != "b" {
			t.Fatalf("correction was falsely reported as consumed before execution: %+v", receipts)
		}
		c := &adaptiveComparison{Preferred: "b", Reason: "Corrected future input, historical source retained", ImprovedGapIDs: []string{"g1"}, A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("passed", 2)}
		if strings.Contains(string(request.Comparison.A), "1.74760") {
			c.Preferred = "a"
			c.A, c.B = c.B, c.A
		}
		return adaptiveProposal{Comparison: c}, nil
	})
	must(err)
	var adopted orm.WorkflowConversationVersion
	must(db.First(&adopted, "id=?", s.AdaptiveVersionID).Error)
	if adopted.Selection != "adopted" {
		t.Fatal("corrected input was not independently adopted", adopted.ComparisonJSON)
	}
	must(db.First(&s, "id=?", s.ID).Error)
	// Exercise real admission: launch/outbox creation precedes witness binding.
	// The executor must receive the revised input after that binding is frozen.
	s.ApprovalPreferences = orm.WorkflowApprovalSnapshot{"b": false}
	must(db.Model(&s).Update("approval_preferences", s.ApprovalPreferences).Error)
	response, status := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "corrected-input-consumer", TaskID: "future-b-task", Operation: "execute", TargetStepID: "b", ExpectedStateVersion: s.StateVersion})
	if status != 200 || !response.Accepted {
		t.Fatalf("consumer admission failed: %d %+v", status, response.Error)
	}
	var next orm.WorkflowSessionStep
	must(db.First(&next, "task_id='future-b-task'").Error)
	value, err := (executor.DBContextLoader{DB: db}).LoadAttemptContext(t.Context(), next.ID)
	must(err)
	var binding orm.WorkflowAttemptInputBinding
	must(db.First(&binding, "attempt_id=? AND material_id='source'", next.ID).Error)
	var corrected orm.WorkflowSlotRevision
	must(db.First(&corrected, "id=?", binding.MaterialRevisionID).Error)
	if corrected.ID == old.ID || corrected.Selected || !strings.Contains(string(corrected.ContentSnapshot), "1.74760") || binding.ContentHash == "" {
		t.Fatalf("future reader did not receive corrected immutable content: binding=%+v corrected=%+v", binding, corrected)
	}
	if value.Inputs["source"].(map[string]any)["source_revision_id"] != corrected.ID {
		t.Fatal("outbox disagrees with durable input binding")
	}
	must(db.Model(&next).Update("status", "succeeded").Error)
	must(db.Create(&orm.WorkflowSlotRevision{ID: "future-output", SessionID: s.ID, SlotID: "result", Slot: "result", StepID: "b", ProducerAttemptID: next.ID, Attempt: 1, Revision: 1, Selected: true, Validity: "effective", ChangeSource: "ai", ContentSnapshot: json.RawMessage(`{"text":"Rate: 1.74760%. Preserve everything else."}`)}).Error)
	must(db.First(&s, "id=?", s.ID).Error)
	receipts, err := adaptiveInputCorrectionEvidenceFor(db, s)
	must(err)
	if len(receipts) != 1 || !receipts[0].Used || receipts[0].Consumer != "b" {
		t.Fatalf("missing actual downstream input receipt: %+v", receipts)
	}
	// A failed consumer is an ordinary execution boundary, not a reason to
	// roll back an already adopted input and invalidate normal downstream work.
	must(db.Model(&next).Update("status", "failed").Error)
	handled, changed, err := optimizeAdaptiveTrialBoundary(t.Context(), db, s, "failed-consumer", "b", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("ordinary consumer was still enclosed in the input repair trial")
		return adaptiveProposal{}, nil
	})
	must(err)
	if handled || changed {
		t.Fatal("consumer failure rolled back the adopted correction")
	}
	// Selecting a newer user revision makes the previous correction inapplicable.
	must(db.Model(&binding).Update("material_revision_id", "user-newer").Error)
	value.Inputs = map[string]any{"source": map[string]any{"source_revision_id": "user-newer"}}
	must(bindAdaptiveInputRepairs(t.Context(), db, next, &value))
	must(db.First(&binding, "id=?", binding.ID).Error)
	if binding.MaterialRevisionID != "user-newer" {
		t.Fatal("correction overwrote a newer user revision")
	}
}

func TestAdaptiveInputRepairRejectsExecutedOrUnrelatedConsumers(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	p.Operations[0].Kind = "repair_inputs"
	p.Operations[0].Consumers = []string{"b"}
	p.Operations[0].Edits = p.Operations[0].Edits[:1]
	var parent orm.WorkflowConversationVersion
	db.First(&parent, "id=?", s.AdaptiveVersionID)
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, files, nil, p); err == nil || !strings.Contains(err.Error(), "already executed") {
		t.Fatal("executed consumer accepted", err)
	}
	var count int64
	db.Model(&orm.WorkflowSlotRevision{}).Where("change_source='adaptive_input'").Count(&count)
	if count != 0 {
		t.Fatal("invalid plan left a corrected input")
	}
}

func TestAdaptiveInputRepairUsesProjectedReaders(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	graph, err := loadSessionGraph(t.Context(), db, &s)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes["inactive"] = graph.Nodes["b"]
	var source orm.WorkflowSlotRevision
	if err := db.First(&source, "id='source-old'").Error; err != nil {
		t.Fatal(err)
	}
	op := p.Operations[0]
	op.Kind, op.Consumers, op.Edits = "repair_inputs", []string{"b"}, op.Edits[:1]
	attempts := []orm.WorkflowSessionStep{{ID: source.ProducerAttemptID, StepID: "a", Status: "succeeded"}}
	rows := map[string]orm.WorkflowSlotRevision{source.ID: source}
	for _, projection := range []graphengine.Projection{{Bypassed: []string{"inactive"}}, {Pruned: []string{"inactive"}}} {
		if err := validateAdaptiveInputRepair(graph, projection, attempts, rows, op); err != nil {
			t.Fatal("inactive branch blocked correction", err)
		}
	}
	if err := validateAdaptiveInputRepair(graph, graphengine.Projection{}, attempts, rows, op); err == nil {
		t.Fatal("active future reader was silently omitted")
	}
	op.Consumers = append(op.Consumers, "inactive")
	if err := validateAdaptiveInputRepair(graph, graphengine.Projection{Bypassed: []string{"inactive"}}, attempts, rows, op); err == nil {
		t.Fatal("bypassed node admitted as a consumer")
	}
}

func TestAdaptiveInputRepairSettlesBeforeOrdinaryConsumerAdmission(t *testing.T) {
	for _, outcome := range []string{"improved", "tie", "unavailable"} {
		t.Run(outcome, func(t *testing.T) {
			db, s, p := artifactRepairFixture(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(db.Delete(&orm.WorkflowAttemptInputBinding{}, "id='input-b'").Error)
			must(db.Delete(&orm.WorkflowSlotRevision{}, "id='result-old'").Error)
			must(db.Delete(&orm.WorkflowSessionStep{}, "id='b-old'").Error)
			must(db.Model(&s).Updates(map[string]any{"status": SessionStatusActive, "approval_preferences": orm.WorkflowApprovalSnapshot{"b": false}}).Error)
			must(db.First(&s, "id=?", s.ID).Error)
			p.Operations[0].Kind, p.Operations[0].Consumers = "repair_inputs", []string{"b"}
			p.Operations[0].Edits = p.Operations[0].Edits[:1]
			calls := 0
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "repair-input", "a", "succeeded", "source produced", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				if request.Comparison == nil {
					return p, nil
				}
				var consumers int64
				must(db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id='b'", s.ID).Count(&consumers).Error)
				if consumers != 0 {
					t.Fatal("ordinary consumer executed before input comparison")
				}
				if outcome == "unavailable" {
					return adaptiveProposal{}, context.DeadlineExceeded
				}
				c := &adaptiveComparison{Preferred: "tie", Reason: "no improvement", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}
				if outcome == "improved" {
					c.Preferred, c.ImprovedGapIDs = "b", []string{"g1"}
					if strings.Contains(string(request.Comparison.A), "1.74760") {
						c.Preferred = "a"
					}
				}
				return adaptiveProposal{Comparison: c}, nil
			})
			must(err)
			if !changed || calls != 2 {
				t.Fatalf("input correction did not settle at its own boundary: changed=%v calls=%d", changed, calls)
			}
			must(db.First(&s, "id=?", s.ID).Error)
			run := adaptiveResult(t, db, s)
			if run.Result != "running" || run.ExtraExecutions != 0 || run.Adjustments != 1 {
				t.Fatalf("ordinary continuation or accounting lost: %+v", run)
			}
			var candidate orm.WorkflowConversationVersion
			must(db.Where("session_id=?", s.ID).Order("ordinal DESC").First(&candidate).Error)
			if candidate.Selection == "trial" || (candidate.Selection == "adopted") != (outcome == "improved") {
				t.Fatal("incorrect selection", candidate.Selection)
			}
			response, status := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "after-input-repair", TaskID: "consumer-task", Operation: "execute", TargetStepID: "b", ExpectedStateVersion: s.StateVersion})
			if status != 200 || !response.Accepted {
				t.Fatalf("ordinary continuation blocked after %s: %d %+v", outcome, status, response.Error)
			}
			var next orm.WorkflowSessionStep
			must(db.First(&next, "task_id='consumer-task'").Error)
			value, err := (executor.DBContextLoader{DB: db}).LoadAttemptContext(t.Context(), next.ID)
			must(err)
			revisionID := value.Inputs["source"].(map[string]any)["source_revision_id"]
			if (revisionID == "source-old") == (outcome == "improved") {
				t.Fatalf("wrong consumer binding after %s: %v", outcome, revisionID)
			}
			if adaptiveResult(t, db, s).ExtraExecutions != 0 {
				t.Fatal("first consumer execution was charged as a rerun")
			}
		})
	}
}
