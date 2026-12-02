package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveFailedBoundarySettlesWithoutBudgetStop(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.Model(&s).Update("status", "failed").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "failed", TaskID: "failed-task", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "failed", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	_, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "failed-task", "a", "failed", "service unavailable", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{Summary: "Required service is unavailable; no permitted repair", Assessment: testAdaptiveVerdict("blocked", 0)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if adaptiveResult(t, db, s).StopReason != "" {
		t.Fatal("fixture unexpectedly budget-stopped")
	}
	settled, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, false, true)
	run := adaptiveResult(t, db, s)
	if err != nil || !settled || run.Result != "failed" || run.Acceptance != "blocked" {
		t.Fatalf("unsettled failure: settled=%v run=%+v err=%v", settled, run, err)
	}
}

func TestAdaptiveSkipExplicitOptionalOutputChecksDownstream(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(map[bool]string{false: "optional_only", true: "downstream_requires_output"}[required], func(t *testing.T) {
			db, s, parent, files := adaptiveFixture(t)
			files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "outputs: [source]", "outputs: [{material: source, required: false}]", 1)
			if !required {
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "inputs: [{material: source, required: true}], ", "", 1)
			}
			var resource orm.WorkflowResource
			if err := db.First(&resource, "id=?", parent.BaseResourceID).Error; err != nil {
				t.Fatal(err)
			}
			rev, err := saveAdaptiveRevision(db, &resource, files, "optional formatting", s.CreateUserID)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": rev.ID, "graph_hash": rev.GraphHash}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&parent).Update("revision_id", rev.ID).Error; err != nil {
				t.Fatal(err)
			}
			route := orm.WorkflowRouteDecision{ID: "start", SessionID: s.ID, FromStepID: "__start__", ActivatedJSON: json.RawMessage(`["a"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
			if err := db.Create(&route).Error; err != nil {
				t.Fatal(err)
			}
			p := actionProposal("skip_step", "a")
			changed, affected, err := applyAdaptivePatch(files, p)
			if err != nil {
				t.Fatal(err)
			}
			err = commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, p)
			if required {
				if err == nil {
					t.Fatal("skip stranded a required downstream input")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			view, err := projectSession(t.Context(), db, &s)
			if err != nil {
				t.Fatal(err)
			}
			if view.Projection.Nodes["a"].Branch != "bypassed" || view.Projection.Nodes["b"].Readiness != "ready" {
				t.Fatalf("optional skip did not advance: %+v", view.Projection)
			}
		})
	}
}

func TestAdaptiveComparableRegeneratedListItems(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"regenerated", `[{"slotId":"image","listIndex":0}]`, `[{"slotId":"image","listIndex":1}]`, true},
		{"multiple regenerated", `[{"slotId":"image","listIndex":0},{"slotId":"image","listIndex":1}]`, `[{"slotId":"image","listIndex":2},{"slotId":"image","listIndex":3}]`, true},
		{"lost item", `[{"slotId":"image","listIndex":0},{"slotId":"image","listIndex":1}]`, `[{"slotId":"image","listIndex":2}]`, false},
		{"wrong slot", `[{"slotId":"image","listIndex":0}]`, `[{"slotId":"other","listIndex":1}]`, false},
		{"changed cardinality", `[{"slotId":"image","listIndex":0}]`, `[{"slotId":"image"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := adaptiveComparableArtifacts(tc.before, tc.after)
			if err != nil || got != tc.want {
				t.Fatalf("got %v, want %v: %v", got, tc.want, err)
			}
		})
	}
}

func TestAdaptiveDownstreamRerunContinuesButUserEditStillWaits(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowHumanArtifact{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"intent_context": `{"text":"Keep it concise"}`, "status": "completed"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []orm.WorkflowSessionStep{
		{ID: "source-attempt", TaskID: "source-task", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "succeeded", Validity: "effective"},
		{ID: "result-attempt", TaskID: "result-task", SessionID: s.ID, StepID: "b", Attempt: 1, Status: "succeeded", Validity: "effective"},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []orm.WorkflowSlotRevision{
		{ID: "source-old", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: 1, Attempt: 1, ProducerAttemptID: "source-attempt", ChangeSource: "host", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"original verbose facts"`)},
		{ID: "result-old", SessionID: s.ID, SlotID: "result", Slot: "result", StepID: "b", Revision: 1, Attempt: 1, ProducerAttemptID: "result-attempt", ChangeSource: "host", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"verbose result"`)},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowAttemptInputBinding{ID: "bound", SessionID: s.ID, AttemptID: "result-attempt", MaterialID: "source", MaterialRevisionID: "source-old"}).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "result-task", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		p := updateProposal()
		p.Operations[0].Kind = "rerun_step"
		p.Operations[0].GapID = "g1"
		p.Feedback = groundedFeedback()
		return p, nil
	})
	if err != nil || !changed {
		t.Fatalf("rerun admission: %v", err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	route := orm.WorkflowRouteDecision{ID: "repaired-route", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "candidate-attempt", ActivatedJSON: json.RawMessage(`["b"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Update("status", "waiting").Error; err != nil {
		t.Fatal(err)
	}
	if err := guardRunAdvance(db, s, runAdvanceRecovery{targets: []string{"b"}}); err != nil {
		t.Fatalf("approved downstream rerun treated as human edit: %v", err)
	}
	for _, targets := range [][]string{nil, {"a"}, {"b", "a"}, {"unknown"}} {
		expectControlCode(t, guardRunAdvance(db, s, runAdvanceRecovery{targets: targets}), "EDITS_PENDING_CONTINUE")
	}
	before := adaptiveResult(t, db, s)
	response, code := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "unrelated-trial-target", TaskID: "unrelated-trial-task", Operation: "execute", TargetStepID: "a", ExpectedStateVersion: s.StateVersion})
	if code != 409 || response.Error == nil || response.Error.Code != "EDITS_PENDING_CONTINUE" {
		t.Fatalf("unrelated target borrowed the trial grant: %d %+v", code, response)
	}
	after := adaptiveResult(t, db, s)
	if after.ReservedStepsJSON != before.ReservedStepsJSON || after.ExtraExecutions != before.ExtraExecutions || after.UserRecoveries != before.UserRecoveries {
		t.Fatal("rejected target consumed or reset trial authorization")
	}
	admitted, err := prepareContinuation(t.Context(), db, s.ID)
	if err != nil || !admitted {
		t.Fatalf("continuation blocked: admitted=%v err=%v", admitted, err)
	}
	base := 2
	_, err = WriteSlotRevisionWithHumanArtifact(t.Context(), db, s.ID, "source", "source", "a", 2, "single", nil, "text/plain", json.RawMessage(`"user changed the facts"`), nil, "human", &base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	// The test admits a controller without launching it. Restore its idle
	// scheduling boundary before checking the newly edited inputs.
	if err := db.Model(&s).Update("status", "waiting").Error; err != nil {
		t.Fatal(err)
	}
	expectControlCode(t, guardRunAdvance(db, s), "EDITS_PENDING_CONTINUE")
	admitted, err = prepareContinuation(t.Context(), db, s.ID)
	if err != nil || admitted {
		t.Fatalf("real user edit was bypassed: admitted=%v err=%v", admitted, err)
	}
}
