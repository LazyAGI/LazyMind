package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/publication"
)

func TestAdaptiveNativeFilePublicationCanBeRetainedWithoutReadingChangedWorkspace(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	path := filepath.Join(root, "speaker-notes.json")
	content := []byte(`{"pages":[{"notes":"keep the approved script"}]}`)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(path, content, 0600))
	must(db.Model(&s).Update("adaptive_enabled", true).Error)
	value := mustJSON(map[string]any{"path": path, "filename": "speaker-notes.json", "size": len(content)})
	sink := executor.DBArtifactSink{DB: db}
	must(sink.Save(t.Context(), executor.AttemptContext{SessionID: s.ID, AttemptID: "a-old", StepID: "a", AttemptNo: 1,
		OutputCardinality: map[string]string{"notes": "single"}}, executor.Artifact{Slot: "notes", Seq: 1, ContentType: "file", Value: value}))
	var file orm.WorkflowSlotRevision
	must(db.First(&file, "session_id=? AND slot_id='notes' AND selected=?", s.ID, true).Error)
	// A later workspace edit must not change the published revision or prevent
	// its retention alongside a different output being repaired.
	must(os.WriteFile(path, []byte("later workspace edit"), 0600))
	p.Operations = updateProposal().Operations
	p.Operations[0].RetainedArtifacts = []adaptiveRetainedArtifact{{ArtifactID: file.ID, Reason: "The file is unaffected by the source edit"}}
	saved, err := captureAdaptiveRetainedOutputs(t.Context(), db, s, p, []string{"a", "b"})
	must(err)
	var old orm.WorkflowSessionStep
	must(db.First(&old, "id='a-old'").Error)
	must(controlstore.InvalidateAttempts(db, &s, []orm.WorkflowSessionStep{old}))
	next := orm.WorkflowSessionStep{ID: "file-retention", SessionID: s.ID, StepID: "a", Attempt: 2, Validity: "effective", Status: "pending"}
	must(db.Create(&next).Error)
	must(carryPartialOutputs(db, next, saved["a"]))
	var retained orm.WorkflowSlotRevision
	must(db.First(&retained, "session_id=? AND slot_id='notes' AND selected=?", s.ID, true).Error)
	actual, err := publication.Bytes(db, retained)
	must(err)
	if string(actual) != string(content) || retained.ProducerAttemptID != next.ID || retained.ListIndex != nil {
		t.Fatalf("file retention lost immutable bytes or singleton identity: %s %+v", actual, retained)
	}
}

func TestAdaptiveMissingDeliveryRestoresThenUsesRemainingFinalBudget(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	checkpoint, err := decodeAdaptiveTrial(v)
	must(err)
	checkpoint.Parent.Status = SessionStatusCompleted
	must(db.Model(&v).Update("trial_json", string(mustJSON(checkpoint))).Error)
	completeAdaptiveTrialStep(t, db, s)
	must(db.Delete(&orm.WorkflowSlotRevision{}, "id='candidate-slot'").Error)
	must(db.Model(&s).Update("status", SessionStatusCompleted).Error)
	plans := 0
	evaluate := func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		if request.Comparison != nil {
			t.Fatal("incomplete candidate reached model comparison")
		}
		plans++
		if !strings.Contains(request.Artifacts, "original verbose facts") {
			t.Fatal("repair lost restored delivery")
		}
		p := updateProposal()
		p.Feedback = groundedFeedback()
		p.Operations[0].GapID = "g1"
		p.Operations[0].Instruction = "Keep the existing output and publish a complete concise revision."
		return p, nil
	}
	_, err = optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", evaluate)
	must(err)
	must(db.First(&v, "id=?", v.ID).Error)
	var decision adaptiveDecision
	must(json.Unmarshal([]byte(v.ComparisonJSON), &decision))
	run := adaptiveResult(t, db, s)
	if decision.FailureCode != "missing_artifacts" || plans != 1 || run.Adjustments != 2 || run.Result != "running" {
		t.Fatalf("remaining final budget was not used: decision=%+v plans=%d run=%+v", decision, plans, run)
	}
	_, err = optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", evaluate)
	must(err)
	if plans != 1 {
		t.Fatal("repeated callback spent another repair")
	}
}

func TestAdaptiveLocalEditCarriesOnlyExplicitUntouchedRevisions(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	index := 0
	must(db.Model(&orm.WorkflowSlotRevision{}).Where("id='source-old'").Update("list_index", 0).Error)
	other := orm.WorkflowSlotRevision{ID: "source-page-2", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Attempt: 1, Revision: 1, ListIndex: &index, Selected: true, Validity: "effective", ChangeSource: "ai", ContentSnapshot: json.RawMessage(`{"text":"page to replace"}`)}
	index = 1
	must(db.Create(&other).Error)
	must(db.Create(&orm.WorkflowSlotOrder{SessionID: s.ID, SlotID: "source", OrderList: json.RawMessage(`[0,1]`)}).Error)
	// Compare persisted snapshots: PostgreSQL jsonb normalizes JSON whitespace.
	var original orm.WorkflowSlotRevision
	must(db.First(&original, "id='source-old'").Error)
	op := updateProposal().Operations[0]
	op.RetainedArtifacts = []adaptiveRetainedArtifact{{ArtifactID: "source-old", Reason: "This page does not contain the corrected number"}}
	p.Operations = []adaptiveOperation{op}
	retained, err := captureAdaptiveRetainedOutputs(t.Context(), db, s, p, []string{"a", "b"})
	must(err)
	if len(retained["a"].Rows) != 1 {
		t.Fatal("unexpected retained set")
	}
	var old orm.WorkflowSessionStep
	must(db.First(&old, "id='a-old'").Error)
	must(controlstore.InvalidateAttempts(db, &s, []orm.WorkflowSessionStep{old}))
	next := orm.WorkflowSessionStep{ID: "replacement-a", SessionID: s.ID, StepID: "a", Attempt: 2, Validity: "effective", Status: "pending"}
	must(db.Create(&next).Error)
	must(carryPartialOutputs(db, next, retained["a"]))
	var rows []orm.WorkflowSlotRevision
	must(db.Where("session_id=? AND slot_id='source' AND selected=? AND validity='effective'", s.ID, true).Find(&rows).Error)
	if len(rows) != 1 || rows[0].ProducerAttemptID != next.ID || *rows[0].ListIndex != 0 || rows[0].ChangeSource != "reuse" {
		t.Fatalf("untouched item lost or changed item inherited: %+v", rows)
	}
	if string(rows[0].ContentSnapshot) != string(original.ContentSnapshot) {
		t.Fatalf("retained snapshot changed: before=%s after=%s", original.ContentSnapshot, rows[0].ContentSnapshot)
	}
}

func TestAdaptiveRetentionRejectsChangedInputBasis(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	if err := db.Model(&orm.WorkflowSlotRevision{}).Where("id='result-old'").Update("list_index", 0).Error; err != nil {
		t.Fatal(err)
	}
	p.Operations = updateProposal().Operations
	p.Operations[0].StepID = "b"
	p.Operations[0].RetainedArtifacts = []adaptiveRetainedArtifact{{ArtifactID: "result-old", Reason: "keep"}}
	if _, err := captureAdaptiveRetainedOutputs(t.Context(), db, s, p, []string{"a", "b"}); err == nil {
		t.Fatal("upstream changed but output retained")
	}
}

func TestAdaptiveKnownDeliveryFailureCanRefineButUnknownComparisonCannot(t *testing.T) {
	for _, code := range []string{"missing_artifacts", "incomplete_delivery", "", "evaluation_timeout"} {
		t.Run(code, func(t *testing.T) {
			db, s, v := adaptiveTrialFixture(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(db.Model(&s).Update("status", SessionStatusCompleted).Error)
			a := orm.WorkflowAdaptiveAssessment{ID: "delivery-failure", SessionID: s.ID, TaskID: "failed-delivery-task", VersionID: v.ID, Phase: "error", Verdict: "unknown", Summary: "candidate incomplete"}
			must(db.Create(&a).Error)
			d := adaptiveDecision{AssessmentID: a.ID, Selection: "unverified", FailureCode: code, Reason: a.Summary}
			must(db.Model(&v).Updates(map[string]any{"selection": "unverified", "comparison_json": string(mustJSON(d))}).Error)
			must(db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Updates(map[string]any{"result": "running", "acceptance": "needs_improvement", "stop_reason": ""}).Error)
			id, err := adaptiveComparisonRefinement(db, s.ID, a.TaskID)
			must(err)
			want := code == "missing_artifacts" || code == "incomplete_delivery"
			if (id != "") != want {
				t.Fatalf("code %q refined=%v", code, id != "")
			}
			id, err = adaptiveComparisonRefinement(db, s.ID, "stale-callback")
			must(err)
			if id != "" {
				t.Fatal("stale callback reopened repair")
			}
		})
	}
}

func TestAdaptiveRetentionCarriesSingletonAlongsideChangedListItem(t *testing.T) {
	db, s, p := artifactRepairFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Keep the singleton source byte-for-byte while replacing a different output.
	index := 0
	changed := orm.WorkflowSlotRevision{ID: "changed-page", SessionID: s.ID, SlotID: "pages", Slot: "pages", StepID: "a", ProducerAttemptID: "a-old", Attempt: 1, Revision: 1, ListIndex: &index, Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`{"text":"replace me"}`)}
	must(db.Create(&changed).Error)
	p.Operations = updateProposal().Operations
	p.Operations[0].RetainedArtifacts = []adaptiveRetainedArtifact{{ArtifactID: "source-old", Reason: "Singleton is unaffected"}}
	saved, err := captureAdaptiveRetainedOutputs(t.Context(), db, s, p, []string{"a", "b"})
	must(err)
	var old orm.WorkflowSessionStep
	must(db.First(&old, "id='a-old'").Error)
	must(controlstore.InvalidateAttempts(db, &s, []orm.WorkflowSessionStep{old}))
	next := orm.WorkflowSessionStep{ID: "replacement-single", SessionID: s.ID, StepID: "a", Attempt: 2, Validity: "effective", Status: "pending"}
	must(db.Create(&next).Error)
	must(carryPartialOutputs(db, next, saved["a"]))
	var selected []orm.WorkflowSlotRevision
	must(db.Where("session_id=? AND step_id='a' AND selected=? AND validity='effective'", s.ID, true).Find(&selected).Error)
	if len(selected) != 1 || selected[0].ListIndex != nil || selected[0].Revision != 2 || selected[0].ProducerAttemptID != next.ID || string(selected[0].ContentSnapshot) != string(saved["a"].Rows[0].ContentSnapshot) {
		t.Fatalf("singleton retention lost identity/content: %+v", selected)
	}
}

func TestAdaptiveRetentionReportsExactReferenceScope(t *testing.T) {
	for _, id := range []string{"unknown", "result-old", "corrected-input"} {
		t.Run(id, func(t *testing.T) {
			db, s, p := artifactRepairFixture(t)
			detached := orm.WorkflowSlotRevision{ID: "corrected-input", SessionID: s.ID, SlotID: "source", StepID: "a", Selected: false, Validity: "effective", ChangeSource: "adaptive_input"}
			if err := db.Create(&detached).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&detached).Update("selected", false).Error; err != nil {
				t.Fatal(err)
			}
			p.Operations = updateProposal().Operations
			p.Operations[0].RetainedArtifacts = []adaptiveRetainedArtifact{{ArtifactID: id, Reason: "keep"}}
			_, err := captureAdaptiveRetainedOutputs(t.Context(), db, s, p, []string{"a", "b"})
			if err == nil || !strings.Contains(err.Error(), "step a artifact "+id) {
				t.Fatalf("lost reference context: %v", err)
			}
		})
	}
}
