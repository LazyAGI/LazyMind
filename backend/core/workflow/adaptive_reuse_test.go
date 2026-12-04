package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/workflow/artifactgraph"
	"lazymind/core/workflow/graphengine"
)

func selectiveReuseFixture(t *testing.T, initialInput ...string) (*gorm.DB, orm.WorkflowSession, map[string]string) {
	source := "original source"
	if len(initialInput) > 0 {
		source = initialInput[0]
	}
	return selectiveReuseFixtureWithContext(t, source, "", "")
}

func selectiveReuseFixtureWithContext(t *testing.T, source, oldIntent, currentIntent string, executionContract ...bool) (*gorm.DB, orm.WorkflowSession, map[string]string) {
	return selectiveReuseFixtureConfigured(t, source, oldIntent, currentIntent, nil, executionContract...)
}

func selectiveReuseFixtureConfigured(t *testing.T, source, oldIntent, currentIntent string, alter func(*gorm.DB, orm.WorkflowSession), executionContract ...bool) (*gorm.DB, orm.WorkflowSession, map[string]string) {
	t.Helper()
	db, s, baseline, files := adaptiveFixture(t)
	files["workflow.yaml"] = `id: adaptive-test
name: Selective replay
version: '0.5'
slots: [{id: source, type: text}, {id: result, type: text}, {id: report, type: text}]
steps: [{id: a}, {id: b}, {id: c}]
`
	if len(executionContract) > 0 && executionContract[0] {
		files["workflow.yaml"] += "runtime:\n execution:\n  version: '1'\n  steps: {a: {}, b: {}, c: {}}\n"
	}
	files["scenario/state.yml"] = `transitions:
 __start__: [{to: a}]
 a: [{to: b}]
 b: [{to: c}]
 c: [{to: __end__}]
steps:
 a: {mode: auto, prompt: 'Analyze sources.', outputs: [source]}
 b: {mode: auto, prompt: 'Compute a grounded result.', inputs: [{material: source, required: true}], outputs: [result]}
 c: {mode: auto, prompt: 'Write a report.', inputs: [{material: result, required: true}], outputs: [report]}
`
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", baseline.BaseResourceID).Error; err != nil {
		t.Fatal(err)
	}
	revision, err := saveAdaptiveRevision(db, &resource, files, "chain", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	intent, _ := json.Marshal(map[string]string{"text": currentIntent})
	if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": revision.ID, "graph_hash": revision.GraphHash, "status": "completed", "intent_context": string(intent)}).Error; err != nil { // workflow-naming: persistence
		t.Fatal(err)
	}
	if err := db.Model(&baseline).Update("revision_id", revision.ID).Error; err != nil {
		t.Fatal(err)
	}
	for index, step := range []string{"a", "b", "c"} {
		attempt := orm.WorkflowSessionStep{ID: step + "-old", TaskID: step + "-old", SessionID: s.ID,
			StepID: step, Attempt: 1, Status: "succeeded", Validity: "effective", CreatedAt: time.Now().UTC().Add(time.Duration(index) * time.Microsecond), UpdatedAt: time.Now().UTC()}
		if err := db.Create(&attempt).Error; err != nil {
			t.Fatal(err)
		}
		var graph graphengine.CompiledStateGraph
		if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
			t.Fatal(err)
		}
		node := graph.Nodes[step]
		params, _ := json.Marshal(WorkflowStepParams{UserInput: oldIntent})
		if err := db.Create(&orm.SubAgentTask{ID: attempt.TaskID, ConversationID: s.ConversationID, AgentType: "workflow_step",
			Objective: workflowStepObjectiveWithRuntimeBoundaries(node.Prompt, "", oldIntent, node.Capabilities, node.LegacyTools, node.TerminalTools),
			Params:    params, InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`), Status: "succeeded", Mode: "auto"}).Error; err != nil {
			t.Fatal(err)
		}
		slot := []string{"source", "result", "report"}[index]
		values := []string{source, "stable result", "existing report"}
		value, _ := json.Marshal(values[index])
		if err := db.Create(&orm.WorkflowSlotRevision{ID: slot + "-old", SessionID: s.ID, StepID: step,
			Attempt: 1, SlotID: slot, Slot: slot, Revision: 1, ProducerAttemptID: attempt.ID, Selected: true,
			Validity: "effective", ChangeSource: "ai", ContentSnapshot: value}).Error; err != nil {
			t.Fatal(err)
		}
		if index > 0 {
			input := []string{"source", "result"}[index-1]
			if err := db.Create(&orm.WorkflowAttemptInputBinding{ID: "input-" + step, SessionID: s.ID,
				AttemptID: attempt.ID, MaterialID: input, MaterialRevisionID: input + "-old", SourceType: "artifact"}).Error; err != nil {
				t.Fatal(err)
			}
			witness := []graphengine.Witness{{MaterialID: input, RevisionID: input + "-old"}}
			scope := map[string]any{"version": 1, "closed": true, "inputs": witness}
			calls, _ := json.Marshal(map[string]any{"tool_calls": []any{
				map[string]any{"id": "read", "name": "get_artifact", "args": map[string]any{"key": input, "start_line": 1}},
				map[string]any{"id": "save", "name": "save_artifacts", "args": map[string]any{"artifacts": []any{map[string]any{"key": slot, "content_type": "text", "value": values[index]}}}},
			}})
			results, _ := json.Marshal(map[string]any{"tool_results": []any{
				map[string]any{"tool_call_id": "read", "name": "get_artifact", "workflow_input_scope": scope},
				map[string]any{"tool_call_id": "save", "name": "save_artifacts", "workflow_input_scope": scope},
			}})
			for seq, row := range []orm.SubAgentStep{{ID: step + "-calls", Role: "assistant", Content: calls}, {ID: step + "-results", Role: "tool", Content: results}} {
				row.TaskID, row.Seq = attempt.TaskID, seq
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, edge := range [][2]string{{"__start__", "a"}, {"a", "b"}, {"b", "c"}, {"c", "__end__"}} {
		active, _ := json.Marshal([]string{edge[1]})
		source := edge[0] + "-old"
		if edge[0] == "__start__" {
			source = ""
		}
		if err := db.Create(&orm.WorkflowRouteDecision{ID: "route-" + edge[0], SessionID: s.ID,
			FromStepID: edge[0], SourceAttemptID: source, ActivatedJSON: active, PrunedJSON: json.RawMessage(`[]`),
			BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective", CreatedAt: time.Now().UTC()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	proposal := updateProposal()
	if alter != nil {
		alter(db, s)
	}
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, baseline, changed, affected, proposal); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) {
		return map[string]any{}, nil
	})
	t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
	return db, s, files
}

func completeReuseProducer(t *testing.T, db *gorm.DB, s orm.WorkflowSession, value string) {
	t.Helper()
	if err := db.Create(&orm.WorkflowSessionStep{ID: "a-new", TaskID: "a-new", SessionID: s.ID,
		StepID: "a", Attempt: 2, Status: "succeeded", Validity: "effective", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(value)
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "source-new", SessionID: s.ID, StepID: "a", Attempt: 2,
		SlotID: "source", Slot: "source", Revision: 2, ProducerAttemptID: "a-new", Selected: true,
		Validity: "effective", ChangeSource: "ai", ContentSnapshot: raw}).Error; err != nil {
		t.Fatal(err)
	}
	if err := freezeRouteDecision(t.Context(), db, s.ID, "a", "a-new"); err != nil {
		t.Fatal(err)
	}
}

func assertReusedChain(t *testing.T, db *gorm.DB, s orm.WorkflowSession) {
	t.Helper()
	for _, step := range []string{"b", "c"} {
		var attempt orm.WorkflowSessionStep
		if err := db.First(&attempt, "id=?", step+"-old").Error; err != nil || attempt.Status != "succeeded" || attempt.Validity != "effective" {
			t.Fatalf("completed attempt not retained: %+v %v", attempt, err)
		}
		var count int64
		if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=?", s.ID, step).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("reuse fabricated an execution for %s: %d %v", step, count, err)
		}
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	view, err := projectSession(t.Context(), db, &s)
	if err != nil || !view.Projection.Completed || len(view.Projection.Bypassed) != 0 {
		t.Fatalf("reuse became a bypass: %+v %v", view.Projection, err)
	}
	var version orm.WorkflowConversationVersion
	if err := db.First(&version, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	if records, ok := versionPayload(version)["reuseDecisions"].([]adaptiveReuseDecision); !ok || len(records) != 2 || !records[0].Reuse || !records[1].Reuse {
		t.Fatalf("missing reuse decisions: %+v", records)
	}
}

func TestAdaptiveReuseUnchangedInputsRetainsCompletedChainWithoutModel(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	completeReuseProducer(t, db, s, "original source")
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("identical input must not invoke a model")
		return adaptiveProposal{}, nil
	})
	if err != nil || !changed {
		t.Fatalf("reuse did not converge: %v %v", changed, err)
	}
	assertReusedChain(t, db, s)
	var amended orm.WorkflowSessionStep
	if err := db.First(&amended, "id=?", "a-old").Error; err != nil || amended.Validity != "stale" {
		t.Fatal("explicitly amended step was reused", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return artifactgraph.InvalidateConsumers(t.Context(), tx, s.ID, "source-new")
	}); err != nil {
		t.Fatal(err)
	}
	var attempt orm.WorkflowSessionStep
	if err := db.First(&attempt, "id=?", "b-old").Error; err != nil || attempt.Validity != "stale" {
		t.Fatal("reuse did not bind the new source for future invalidation", err)
	}
}

func TestAdaptiveReuseDisabledBeforeOrDuringEvaluationKeepsRerun(t *testing.T) {
	for _, when := range []string{"before_exact", "before_review", "during_review"} {
		t.Run(when, func(t *testing.T) {
			db, s, _ := selectiveReuseFixture(t)
			input := "changed source"
			if when == "before_exact" {
				input = "original source"
			}
			completeReuseProducer(t, db, s, input)
			disable := func() {
				// The public toggle deliberately does not change StateVersion.
				if err := db.Model(&s).Update("adaptive_enabled", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			if when != "during_review" {
				disable()
			}
			calls := 0
			changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				if when != "during_review" {
					t.Fatal("disabled optimization invoked an evaluator")
				}
				disable()
				return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "b", Reuse: true, Reason: "formatting only"}}}, nil
			})
			if err != nil || changed || (when == "during_review" && calls != 1) {
				t.Fatalf("disabled optimization restored results: changed=%v calls=%d err=%v", changed, calls, err)
			}
			for _, step := range []string{"b", "c"} {
				var attempt orm.WorkflowSessionStep
				if err := db.First(&attempt, "id=?", step+"-old").Error; err != nil || attempt.Validity != "stale" {
					t.Fatalf("disabled optimization reused %s: %+v %v", step, attempt, err)
				}
			}
			var pending int64
			if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND phase='reuse_evaluating'", s.ID).Count(&pending).Error; err != nil || pending != 0 {
				t.Fatalf("evaluation claim leaked: %d %v", pending, err)
			}
		})
	}
}

func TestAdaptiveReuseDuplicateBoundaryHasOneEvaluator(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	completeReuseProducer(t, db, s, "changed formatting")
	calls := 0
	var evaluator func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)
	evaluator = func(ctx context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		if _, err := coordinateAdaptiveReuse(ctx, db, s.ID, "a-new", evaluator); !errors.Is(err, errAdaptiveConflict) {
			t.Fatalf("duplicate boundary escaped its lease: %v", err)
		}
		return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "b", Reuse: true, Reason: "格式变化不影响现有结果"}}}, nil
	}
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", evaluator); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", evaluator); err != nil || calls != 1 {
		t.Fatalf("duplicate inference: %d %v", calls, err)
	}
}

func TestAdaptiveReuseLateOriginalWorkerCallbackDoesNotAdvanceAgain(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	completeReuseProducer(t, db, s, "original source")
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("exact reuse must not evaluate")
		return adaptiveProposal{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	OnSubAgentDone(t.Context(), db, nil, "b-old", "succeeded", "late old completion", func(string, map[string]any) {
		t.Fatal("reused attempt's original callback emitted a new workflow event")
	}, &WorkflowChatContext{SessionID: s.ID, StepID: "b", ConvID: s.ConversationID, WorkflowMode: "auto"})
	var current orm.WorkflowSession
	if err := db.First(&current, "id=?", s.ID).Error; err != nil || current.StateVersion != s.StateVersion {
		t.Fatal("late original callback changed current workflow state", err)
	}
}

func TestAdaptiveReusePersistedExecutionContractRetainsCompletedChain(t *testing.T) {
	db, s, _ := selectiveReuseFixtureWithContext(t, "original source", "", "", true)
	completeReuseProducer(t, db, s, "original source")
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("unchanged execution contracts must not require model review")
		return adaptiveProposal{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	assertReusedChain(t, db, s)
}

func TestAdaptiveReuseReviewsNewlyReadyCandidatesAtSameBoundary(t *testing.T) {
	db, s, _ := selectiveReuseFixtureWithContext(t, "original source", "old intent", "current intent", true)
	completeReuseProducer(t, db, s, "original source")
	var reviewed []string
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		decisions := []adaptiveReuseDecision{}
		for _, candidate := range request.Reuse {
			reviewed = append(reviewed, candidate.StepID)
			decisions = append(decisions, adaptiveReuseDecision{StepID: candidate.StepID, Reuse: true, Reason: "现有输出仍满足当前要求"})
		}
		return adaptiveProposal{Reuse: decisions}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reviewed, []string{"b", "c"}) {
		t.Fatalf("newly ready candidates were left for unnecessary rerun: %v", reviewed)
	}
	assertReusedChain(t, db, s)
}

func TestAdaptiveReuseFileInputsRequireExecutionTimeEvidenceBeforeReview(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	before, after := filepath.Join(root, "before.txt"), filepath.Join(root, "after.txt")
	for _, path := range []string{before, after} {
		if err := os.WriteFile(path, []byte("verified content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, s, _ := selectiveReuseFixture(t, before)
	completeReuseProducer(t, db, s, after)
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("an evaluator cannot reconstruct an unrecorded file read")
		return adaptiveProposal{}, nil
	})
	if changed || err != nil {
		t.Fatalf("changed file accepted: %v %v", changed, err)
	}
	var attempt orm.WorkflowSessionStep
	if err := db.First(&attempt, "id=?", "b-old").Error; err != nil || attempt.Validity != "stale" {
		t.Fatal("unverified file allowed reuse", err)
	}
}

func TestAdaptiveReuseExpiredLeaseResumesWithoutAdoptingOrRepeatingInference(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	completeReuseProducer(t, db, s, "changed source")
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	key := "interrupted-reuse"
	expired := time.Now().UTC().Add(-time.Minute)
	a := orm.WorkflowAdaptiveAssessment{ID: key, SessionID: s.ID, TaskID: key, VersionID: s.AdaptiveVersionID,
		RevisionID: s.WorkflowRevisionID, Phase: "reuse_evaluating", ClaimStateVersion: s.StateVersion,
		BoundaryTaskID: "a-new", LeaseExpiresAt: &expired, ChecksJSON: `[{"stepId":"b","reuse":false,"reason":""}]`,
		ArtifactsJSON: "[]", Complete: true, CreatedAt: expired}
	if err := db.Create(&a).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Update("adaptive_attempt_id", key).Error; err != nil {
		t.Fatal(err)
	}
	resumed := 0
	if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error {
		resumed++
		return nil
	}); err != nil || resumed != 1 {
		t.Fatalf("interrupted reuse was not recovered: %d %v", resumed, err)
	}
	var version orm.WorkflowConversationVersion
	if err := db.First(&version, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	var trial adaptiveTrial
	if err := json.Unmarshal([]byte(version.TrialJSON), &trial); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range trial.Reuse.Candidates {
		if candidate.StepID == "b" && (candidate.Decision == nil || candidate.Decision.Reuse) {
			t.Fatal("interrupted review became an adoption")
		}
	}
}

func TestAdaptiveReuseExactResultsRemainAvailableWhenReviewBudgetIsExhausted(t *testing.T) {
	for _, changedInput := range []bool{false, true} {
		t.Run(fmt.Sprint(changedInput), func(t *testing.T) {
			db, s, _ := selectiveReuseFixture(t)
			input := "original source"
			if changedInput {
				input = "changed source"
			}
			completeReuseProducer(t, db, s, input)
			if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("reassessments", gorm.Expr("reassessment_limit")).Error; err != nil {
				t.Fatal(err)
			}
			changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				t.Fatal("no semantic budget remains")
				return adaptiveProposal{}, nil
			})
			if err != nil || changed == changedInput {
				t.Fatalf("wrong exact/budget behavior: %v %v", changed, err)
			}
		})
	}
}

func TestAdaptiveReusePublicEvaluatorTransportPreservesDecisionShape(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request adaptiveEvaluation
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Reuse) != 1 || request.Reuse[0].StepID != "b" {
			t.Errorf("invalid reuse request: %+v %v", request, err)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"reuse": []adaptiveReuseDecision{{StepID: "b", Reuse: true, Reason: "当前输入仍适用已有输出"}}})
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	proposal, err := evaluateAdaptive(t.Context(), adaptiveEvaluation{SessionID: "s", Reuse: []adaptiveReuseRequest{{StepID: "b"}}})
	if err != nil || len(proposal.Reuse) != 1 || !proposal.Reuse[0].Reuse || len(proposal.Operations) != 0 {
		t.Fatalf("reuse was parsed as an amendment: %+v %v", proposal, err)
	}
}

func TestAdaptiveReuseRollbackRestoresOriginalInvocationMetadata(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	var version orm.WorkflowConversationVersion
	if err := db.First(&version, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	var checkpoint adaptiveTrial
	if err := json.Unmarshal([]byte(version.TrialJSON), &checkpoint); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"a", "b", "c"} {
		checkpoint.Attempts = append(checkpoint.Attempts, adaptiveAttemptCheckpoint{ID: step + "-old", StepID: step, Validity: "effective", ResultJSON: "{}"})
	}
	for _, slot := range []string{"source", "result", "report"} {
		checkpoint.Slots = append(checkpoint.Slots, adaptiveSlotCheckpoint{ID: slot + "-old", Selected: true, Validity: "effective"})
	}
	if err := db.Where("session_id=? AND id LIKE ?", s.ID, "route-%").Find(&checkpoint.Routes).Error; err != nil {
		t.Fatal(err)
	}
	for i := range checkpoint.Routes {
		checkpoint.Routes[i].Validity = "effective"
	}
	completeReuseProducer(t, db, s, "original source")
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("exact reuse needs no model")
		return adaptiveProposal{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return restoreAdaptiveCheckpoint(t.Context(), tx, &s, checkpoint)
	}); err != nil {
		t.Fatal(err)
	}
	var attempt orm.WorkflowSessionStep
	if err := db.First(&attempt, "id=?", "b-old").Error; err != nil || attempt.ResultJSON != "{}" || attempt.Validity != "effective" {
		t.Fatalf("rollback retained candidate dependency metadata: %+v %v", attempt, err)
	}
}

func TestAdaptiveReuseCoordinatorReviewsChangedInputsAndStopsPropagation(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	completeReuseProducer(t, db, s, "original source with irrelevant formatting")
	calls := 0
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		if len(request.Reuse) != 1 || request.Reuse[0].StepID != "b" || !strings.Contains(string(request.Reuse[0].After[0].Value), "formatting") {
			t.Fatalf("wrong coordinator evidence: %+v", request.Reuse)
		}
		return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "b", Reuse: true, Reason: "仅排版变化，已有计算结果仍满足全部要求"}}}, nil
	})
	if err != nil || !changed || calls != 1 {
		t.Fatalf("semantic review failed: changed=%v calls=%d err=%v", changed, calls, err)
	}
	assertReusedChain(t, db, s)
	var run orm.WorkflowAdaptiveRun
	if err := db.First(&run, "session_id=?", s.ID).Error; err != nil || run.Reassessments != 1 || run.ExtraExecutions != 0 {
		t.Fatalf("wrong reuse accounting: %+v %v", run, err)
	}
}

func TestAdaptiveReuseChangedUserRequirementNeedsReviewEvenWithIdenticalMaterials(t *testing.T) {
	db, s, _ := selectiveReuseFixtureWithContext(t, "original source", "用中文写作", "改为英文写作")
	completeReuseProducer(t, db, s, "original source")
	calls := 0
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		if len(request.Reuse) != 1 || request.Reuse[0].Intent != "改为英文写作" {
			t.Fatalf("current step requirements were omitted: %+v", request.Reuse)
		}
		return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "b", Reason: "输出语言要求已变，旧结果需要重新生成"}}}, nil
	})
	if changed || err != nil || calls != 1 {
		t.Fatalf("same material bypassed a changed requirement: %v %d %v", changed, calls, err)
	}
}

func TestAdaptiveReuseJSONEqualityPreservesNumericPrecision(t *testing.T) {
	values := func(raw string) map[string][]string {
		return reuseArtifactGroups([]adaptiveArtifact{{SlotID: "metrics", Value: json.RawMessage(raw)}})
	}
	if !reflect.DeepEqual(values(`{"b":2,"a":1}`), values(`{"a":1,"b":2}`)) {
		t.Fatal("JSON object formatting forced a rerun")
	}
	if reflect.DeepEqual(values(`{"value":9007199254740992}`), values(`{"value":9007199254740993}`)) {
		t.Fatal("different large integers were mistaken for identical inputs")
	}
}

func TestAdaptiveReuseUncertainOrInvalidEvaluationKeepsRerun(t *testing.T) {
	for _, outcome := range []string{"declined", "error", "invalid", "stopped"} {
		t.Run(outcome, func(t *testing.T) {
			db, s, _ := selectiveReuseFixture(t)
			completeReuseProducer(t, db, s, "changed facts")
			changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				if outcome == "error" {
					return adaptiveProposal{}, errors.New("evaluator unavailable")
				}
				if outcome == "invalid" {
					return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "unrelated", Reuse: true, Reason: "wrong target"}}}, nil
				}
				if outcome == "stopped" {
					if err := db.Model(&orm.WorkflowSession{}).Where("id=?", s.ID).Updates(map[string]any{"state_version": gorm.Expr("state_version+1"), "status": "stopped"}).Error; err != nil {
						t.Fatal(err)
					}
				}
				return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "b", Reuse: outcome == "stopped", Reason: "输入事实已变化，需要重算"}}}, nil
			})
			if changed || (err == nil) != (outcome == "declined" || outcome == "stopped") {
				t.Fatalf("unexpected settlement: %v %v", changed, err)
			}
			var attempt orm.WorkflowSessionStep
			if err := db.First(&attempt, "id=?", "b-old").Error; err != nil || attempt.Validity != "stale" {
				t.Fatal("unverified result was reused", err)
			}
			var pending int64
			if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND phase='reuse_evaluating'", s.ID).Count(&pending).Error; err != nil || pending != 0 {
				t.Fatalf("evaluation claim leaked: %d %v", pending, err)
			}
		})
	}
}

func TestAdaptiveReuseDeclinedStepRunsButUnchangedOutputPreservesFollowingStep(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	completeReuseProducer(t, db, s, "changed facts")
	if _, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "a-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{Reuse: []adaptiveReuseDecision{{StepID: "b", Reason: "需要重新计算"}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "b-new", TaskID: "b-new", SessionID: s.ID, StepID: "b", Attempt: 2, Status: "succeeded", Validity: "effective", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "result-new", SessionID: s.ID, StepID: "b", Attempt: 2,
		SlotID: "result", Slot: "result", Revision: 2, ProducerAttemptID: "b-new", Selected: true, Validity: "effective", ChangeSource: "ai", ContentSnapshot: json.RawMessage(`"stable result"`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := freezeRouteDecision(t.Context(), db, s.ID, "b", "b-new"); err != nil {
		t.Fatal(err)
	}
	changed, err := coordinateAdaptiveReuse(t.Context(), db, s.ID, "b-new", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{}, fmt.Errorf("unchanged downstream input must not call model")
	})
	if err != nil || !changed {
		t.Fatalf("propagation did not stop: %v %v", changed, err)
	}
	var attempt orm.WorkflowSessionStep
	if err := db.First(&attempt, "id=?", "c-old").Error; err != nil || attempt.Validity != "effective" || attempt.Status != "succeeded" {
		t.Fatal("unchanged result caused unnecessary report generation", err)
	}
}

func TestAdaptiveReuseBatchesEvidenceWithoutRelaxingWitnessChecks(t *testing.T) {
	db, s, _ := selectiveReuseFixture(t)
	witnesses := make([]graphengine.Witness, 0, 205)
	for i := range 205 {
		id := fmt.Sprintf("batch-%03d", i)
		value, _ := json.Marshal(id)
		row := orm.WorkflowSlotRevision{ID: id, SessionID: s.ID, SlotID: id, Slot: id, Revision: 1, Selected: true, Validity: "effective", ContentSnapshot: value}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		witnesses = append(witnesses, graphengine.Witness{MaterialID: id, RevisionID: id})
	}
	reads := 0
	if err := db.Callback().Query().After("gorm:query").Register("count-evidence-reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_slot_revisions" {
			reads++
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Query().Remove("count-evidence-reads")
	got, err := replayArtifacts(t.Context(), db, s.ID, witnesses)
	if err != nil || len(got) != len(witnesses) || reads != 2 {
		t.Fatalf("evidence len=%d queries=%d err=%v", len(got), reads, err)
	}
	for i, artifact := range got {
		if artifact.ID != witnesses[i].RevisionID {
			t.Fatal("witness order changed")
		}
	}
	if _, err := replayArtifacts(t.Context(), db, "other-session", witnesses); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("foreign evidence accepted", err)
	}
	witnesses[0].MaterialID = "wrong-material"
	if _, err := replayArtifacts(t.Context(), db, s.ID, witnesses); err == nil {
		t.Fatal("wrong material witness accepted")
	}
}
