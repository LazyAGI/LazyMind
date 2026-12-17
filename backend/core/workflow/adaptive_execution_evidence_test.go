package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
)

func TestAdaptiveAttachmentReadsPreserveActualWindowsWithoutBindingOrFileAccess(t *testing.T) {
	for _, tc := range []struct {
		name, kind         string
		ok, called         bool
		offset, end, total int
		eof                bool
	}{
		{"complete", "attachment_text", true, true, 1, 3, 3, true},
		{"partial", "attachment_document", true, true, 2, 3, 9, false},
		{"failed", "attachment_text", false, true, 1, 3, 3, true},
		{"unmatched", "attachment_text", true, false, 1, 3, 3, true},
		{"workspace is not original evidence", "workspace", true, true, 1, 3, 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := mustJSON(map[string]any{"tool_results": []any{map[string]any{
				"name": "read_file_resource", "tool_call_id": "read", "result": map[string]any{"ok": tc.ok, "value": map[string]any{
					"display_name": "original.txt", "kind": tc.kind, "text": "原始来源内容", "offset": tc.offset,
					"end_line": tc.end, "total_lines": tc.total, "eof": tc.eof, "target": "/private/must-not-leak", "secret": "must-not-leak",
				}},
			}}})
			records := []orm.SubAgentStep{{Role: "tool", Content: payload}}
			if tc.called {
				records = append(records, orm.SubAgentStep{Role: "assistant", Content: json.RawMessage(`{"tool_calls":[{"id":"read","name":"read_file_resource","args":{"target":"original.txt","turn":1}}]}`)})
			}
			receipts, _, err := adaptiveToolReceipts(records)
			if err != nil {
				t.Fatal(err)
			}
			source := receipts[0].SourceRead
			want := tc.ok && tc.called && tc.kind != "workspace"
			if (source != nil) != want {
				t.Fatalf("source evidence = %+v", source)
			}
			if want && (source.Text != "原始来源内容" || source.Offset != tc.offset || source.EndLine != tc.end || source.TotalLines != tc.total || source.EOF != tc.eof || source.Truncated) {
				t.Fatalf("read window changed: %+v", source)
			}
			if strings.Contains(string(mustJSON(receipts)), "must-not-leak") {
				t.Fatal("unselected source fields leaked")
			}
		})
	}
}

func TestAdaptiveAttachmentReadBudgetKeepsUTF8AndExplicitOmissions(t *testing.T) {
	raw := mustJSON(map[string]any{"display_name": "large.txt", "kind": "attachment_text", "text": "字字字", "offset": 1, "end_line": 1, "total_lines": 1, "eof": true})
	remaining := 4
	first := adaptiveSourceRead(raw, &remaining)
	second := adaptiveSourceRead(raw, &remaining)
	if first.Text != "字" || !utf8.ValidString(first.Text) || !first.Truncated || remaining != 1 || second.Text != "" || !second.Truncated {
		t.Fatalf("budget or truncation lost: %+v %+v %d", first, second, remaining)
	}
}

func TestAdaptiveHostEvidencePreservesCallsWithoutBiasingBlindComparison(t *testing.T) {
	input := &executor.HostEvidence{Source: "codex_rollout.v1", Complete: true, DriverSessionID: "PRIVATE_PARENT", TraceID: "PRIVATE_CHILD", RevisionID: "PRIVATE_REVISION", Calls: []executor.HostToolReceipt{{ID: "PRIVATE_CALL", Tool: "image_gen.generation", Status: "completed"}}}
	projected := projectAdaptiveHostEvidence(input)
	data, err := json.Marshal(projected)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "PRIVATE") || !strings.Contains(string(data), "image_gen.generation") || !projected.Complete {
		t.Fatalf("lost receipts or leaked blind identities: %s", data)
	}
}

func TestAdaptiveHostEvidencePreservesCodeAndExplicitOmissions(t *testing.T) {
	code := `["python3","-c","ratio = 12/3; path = '/tmp/picture.png'"]`
	input := &executor.HostEvidence{Calls: []executor.HostToolReceipt{{Tool: "CommandExecution", InputPreview: code}, {Tool: "CommandExecution", InputOmitted: true}}}
	projected := projectAdaptiveHostEvidence(input)
	if projected.Calls[0].InputPreview != code || !projected.Calls[1].InputOmitted {
		t.Fatal("changed the recorded program or concealed missing inputs")
	}
}

func TestAdaptiveEvidenceSharesPinnedExecutionSkills(t *testing.T) {
	db, s, version, files := adaptiveFixture(t)
	files["workflow.yaml"] += "runtime:\n execution:\n  version: '1'\n  skills: [scripts/execution.txt]\n  constraints: ['Preserve exact user wording.']\n  steps: {a: {}, b: {}}\n"
	files["scripts/execution.txt"] = "Use host-native equivalents where the shared contract permits them."
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", version.BaseResourceID).Error; err != nil {
		t.Fatal(err)
	}
	revision, err := saveAdaptiveRevision(db, &resource, files, "shared execution", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": revision.ID, "graph_hash": revision.GraphHash}).Error; err != nil { // workflow-naming: persistence
		t.Fatal(err)
	}
	if err := db.Model(&version).Updates(map[string]any{"revision_id": revision.ID, "files_json": `{"scripts/execution.txt":"UNSAVED_EDITOR_TEXT"}`}).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		host := "external-agent"
		if id == "b" {
			host = "lazymind"
		}
		if err := db.Create(&orm.WorkflowSessionStep{ID: id, SessionID: s.ID, TaskID: id, StepID: id, Status: "succeeded", Validity: "effective", ExecutorHost: host}).Error; err != nil {
			t.Fatal(err)
		}
	}
	evidence, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence.Skills) != 1 || evidence.Skills[0].Content != files["scripts/execution.txt"] || evidence.Skills[0].SHA256 == "" {
		t.Fatalf("missing, duplicated or unpinned Skills: %+v", evidence.Skills)
	}
	for _, step := range evidence.Steps {
		wantHost, wantMode := "external-agent", "shared_external"
		if step.StepID == "b" {
			wantHost, wantMode = "lazymind", "native"
		}
		if step.ExecutorHost != wantHost || step.BindingMode != wantMode || len(step.SkillPaths) != 1 || len(step.Constraints) != 1 || len(step.Receipts) != 0 {
			t.Fatalf("contract lost or execution receipt fabricated: %+v", step)
		}
	}
}

func TestAdaptiveContractReceiptsRequireSuccessfulRecordedCallsAndBoundText(t *testing.T) {
	for _, test := range []struct {
		name       string
		ok, called bool
		size       int
	}{
		{"successful", true, true, 40}, {"failed", false, true, 40},
		{"unmatched", true, false, 40}, {"bounded", true, true, 16001},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := json.Marshal(map[string]any{"tool_results": []any{map[string]any{
				"name": "load_contract", "tool_call_id": "call", "result": map[string]any{"ok": test.ok,
					"value": map[string]any{"contract_text": strings.Repeat("字", test.size), "contract_sha256": strings.Repeat("a", 64), "private": "must-not-leak"}},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			records := []orm.SubAgentStep{{Role: "tool", Content: result}}
			if test.called {
				records = append(records, orm.SubAgentStep{Role: "assistant", Content: json.RawMessage(`{"tool_calls":[{"name":"load_contract","id":"call","args":{}}]}`)})
			}
			receipts, _, err := adaptiveToolReceipts(records)
			if err != nil {
				t.Fatal(err)
			}
			got := receipts[0].Contract
			if (got != nil) != (test.ok && test.called) {
				t.Fatalf("unexpected contract: %+v", got)
			}
			if got != nil && (len([]rune(got.Text)) != min(test.size, 16000) || got.Truncated != (test.size > 16000)) {
				t.Fatalf("unbounded contract: %+v", got)
			}
			raw, _ := json.Marshal(receipts)
			if strings.Contains(string(raw), "must-not-leak") {
				t.Fatal("private tool field leaked")
			}
		})
	}
}

func TestPublicationVerificationOnlyAttestsSelectedUneditedOutputs(t *testing.T) {
	for _, state := range []string{"current", "edited", "replaced", "wrong_attempt"} {
		t.Run(state, func(t *testing.T) {
			db, s, _, _ := adaptiveFixture(t)
			if err := db.Create(&orm.SubAgentTask{ID: "verify-task", AgentType: "workflow_step", Status: "succeeded", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "verify-attempt", SessionID: s.ID, StepID: "a", TaskID: "verify-task", Status: "succeeded", Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			seq := 1
			row := orm.WorkflowSlotRevision{ID: "verified-output", SessionID: s.ID, SlotID: "source", ProducerAttemptID: "verify-attempt", ArtifactSeq: &seq, ChangeSource: "host", Validity: "effective", Selected: true}
			if state == "edited" {
				row.ChangeSource = "human"
			}
			if state == "replaced" {
				seq = 2
			}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			attemptID := "verify-attempt"
			if state == "wrong_attempt" {
				attemptID = "unrelated-attempt"
			}
			record := map[string]any{"tool_results": []any{map[string]any{"name": "workflow_verify_publication", "result": map[string]any{"ok": true, "verification": map[string]any{
				"source": "independent_prepublication_check", "stepId": "a", "attemptId": attemptID, "revision": "private-revision",
				"outputs": []any{map[string]any{"slot": "source", "seq": 1, "sha256": strings.Repeat("a", 64)}},
			}}}}}
			body, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.SubAgentStep{ID: "verification-receipt", TaskID: "verify-task", Role: "tool", Content: body}).Error; err != nil {
				t.Fatal(err)
			}
			evidence, err := captureAdaptiveExecutionEvidence(db, s)
			if err != nil {
				t.Fatal(err)
			}
			got := evidence.Steps[0].Receipts[0].Verification
			if (got != nil) != (state == "current") {
				t.Fatalf("unexpected attestation for %s: %+v", state, got)
			}
			if got != nil && (got.AttemptID == attemptID || got.Revision == "private-revision") {
				t.Fatal("comparison leaked raw run/revision identity")
			}
		})
	}
}

func TestAdaptiveEvidenceUsesPersistedDisplayOrderNotStorageIndex(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	for _, index := range []int{4, 9, 12} {
		if err := db.Create(&orm.WorkflowSlotRevision{ID: fmt.Sprintf("item-%d", index), SessionID: s.ID,
			SlotID: "pages", ListIndex: &index, ChangeSource: "host", Validity: "effective", Selected: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowSlotOrder{SessionID: s.ID, SlotID: "pages", OrderList: json.RawMessage(`[9,4]`)}).Error; err != nil {
		t.Fatal(err)
	}
	evidence, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, record := range evidence.Materials {
		if record.SlotID != "pages" {
			continue
		}
		seen++
		want, found := map[int]int{9: 1, 4: 2}[*record.ListIndex]
		if (record.SortOrder != nil) != found || (found && *record.SortOrder != want) {
			t.Fatalf("incorrect display-order evidence: %+v", record)
		}
	}
	if seen != 3 {
		t.Fatalf("missing material records: %d", seen)
	}
}

func TestAdaptiveExecutionEvidenceIsFrozenAndBoundToAnonymousSide(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil || trial.Execution == nil || len(trial.Execution.Steps) != 1 {
		t.Fatalf("missing durable baseline execution evidence: %+v %v", trial.Execution, err)
	}
	if err := db.Create(&orm.WorkflowReviewCheckpoint{ID: "review", SessionID: s.ID, AttemptID: "review-attempt", StepID: "a", Status: "pending"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&v).Update("question", "Need a decision").Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	s.Status = "completed"
	evidence, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.Steps[0].Method == trial.Execution.Steps[0].Method || !strings.Contains(evidence.Steps[0].Method, "Check the source evidence.") {
		t.Fatal("current method or frozen baseline method is missing")
	}
	if evidence.WorkflowRef != trial.Execution.WorkflowRef || strings.HasPrefix(evidence.WorkflowRef, "conversation:") {
		t.Fatal("private execution lost original workflow identity")
	}
	if evidence.HelpRequests != 1 || evidence.ReviewRequests != 1 || trial.Execution.HelpRequests != 0 || trial.Execution.ReviewRequests != 0 {
		t.Fatal("baseline evidence was overwritten or human interaction omitted")
	}
	if len(evidence.Steps) != 1 || evidence.Steps[0].Status != "succeeded" {
		t.Fatalf("stale attempts leaked: %+v", evidence.Steps)
	}
	base := `[{"id":"private-old","slotId":"notice","value":"old"}]`
	candidate := `[{"id":"private-new","slotId":"notice","value":"new"}]`
	for i := 0; i < 20; i++ {
		input, side, err := adaptiveComparisonRequest(trial, base, candidate, evidence)
		if err != nil {
			t.Fatal(err)
		}
		current, prior := input.ExecutionB, input.ExecutionA
		output := input.B
		if side == "a" {
			current, prior, output = input.ExecutionA, input.ExecutionB, input.A
		}
		if current.Status != "completed" || current.HelpRequests != 1 || prior.HelpRequests != 0 || !strings.Contains(string(output), "new") {
			t.Fatal("A/B randomization detached execution facts from artifacts")
		}
		raw, _ := json.Marshal(input)
		for _, secret := range []string{"private-old", "private-new", "source-attempt", "candidate-attempt", "Need a decision"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("judge received private identity or prompt %s", secret)
			}
		}
	}
}

func TestAdaptiveMissingHistoricalExecutionRemainsMissing(t *testing.T) {
	input, _, err := adaptiveComparisonRequest(adaptiveTrial{}, "[]", "[]", nil)
	if err != nil || input.ExecutionA != nil || input.ExecutionB != nil {
		t.Fatal("invented missing execution evidence", err)
	}
}

func TestAdaptiveAdjustmentReceiptsUseBoundRevisionNotEditorDraft(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	if trial.Execution.Adjustment == nil || len(trial.Execution.Adjustment.Operations) != 0 {
		t.Fatal("frozen baseline acquired candidate operations")
	}
	// An unpublished editor change must not become evidence about the run.
	if err := db.Model(&v).Updates(map[string]any{"files_json": `{"scripts/fake.py":"EDITOR_ONLY_SECRET"}`, "summary": "PLANNER_CLAIM_SECRET"}).Error; err != nil {
		t.Fatal(err)
	}
	e, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if e.Adjustment == nil || len(e.Adjustment.Operations) != 1 || e.Adjustment.Operations[0].Kind != "update_step" || e.Adjustment.Operations[0].StepID != "a" || !e.Adjustment.ScriptsUnchanged {
		t.Fatalf("missing committed configuration receipt: %+v", e.Adjustment)
	}
	raw, _ := json.Marshal(e)
	for _, secret := range []string{"EDITOR_ONLY_SECRET", "PLANNER_CLAIM_SECRET", v.ID, v.DisplayVersion} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("leaked candidate identity or draft: %s", secret)
		}
	}
	s.WorkflowRevisionID = "unrelated-revision"
	if _, err := captureAdaptiveExecutionEvidence(db, s); err == nil {
		t.Fatal("accepted mismatched revision evidence")
	}
}

func TestAdaptiveExecutionEvidenceIncludesOnlyEffectiveToolReceiptsAndRouting(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if err := db.Create(&orm.SubAgentTask{ID: "live-task", AgentType: "workflow_step", ExecutionID: "live-exec", Status: "succeeded", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "live-attempt", SessionID: s.ID, StepID: "a", TaskID: "live-task", Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.SubAgentTask{ID: "old-task", AgentType: "workflow_step", Status: "succeeded", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "old-attempt", SessionID: s.ID, StepID: "a", TaskID: "old-task", Status: "succeeded", Validity: "superseded"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, record := range []orm.SubAgentStep{
		{ID: "live-receipt", TaskID: "live-task", Role: "tool", Content: json.RawMessage(`{"tool_results":[{"name":"select_route","result":"PRIVATE_RESPONSE"},{"name":"save_artifacts"},{"name":"save_artifacts"}]}`)},
		{ID: "old-receipt", TaskID: "old-task", Role: "tool", Content: json.RawMessage(`{"tool_results":[{"name":"stale_tool"}]}`)},
		{ID: "assistant-text", TaskID: "live-task", ExecutionID: "live-exec", Role: "assistant", Content: json.RawMessage(`{"tool_results":[{"name":"invented_tool"}]}`)},
	} {
		if err := db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowRouteDecision{ID: "decision", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "live-attempt", ActivatedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`["b"]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	evidence, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence.Steps) != 1 || strings.Join(evidence.Steps[0].RecordedTools, ",") != "save_artifacts,select_route" {
		t.Fatalf("wrong tool evidence: %+v", evidence)
	}
	if len(evidence.DecidedRoutes) != 1 || evidence.DecidedRoutes[0] != "a" || len(evidence.BypassedSteps) != 1 || evidence.BypassedSteps[0] != "b" || len(evidence.PrunedSteps) != 0 {
		t.Fatalf("missing runtime routing: %+v", evidence)
	}
	raw, _ := json.Marshal(evidence)
	for _, private := range []string{"PRIVATE_RESPONSE", "live-task", "live-exec", "stale_tool", "invented_tool"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("leaked %s", private)
		}
	}
}

func TestAdaptiveEvidencePreservesExecutionAndMaterialIdentity(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "retained-facts", SessionID: s.ID, SlotID: "facts", Slot: "facts", Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"fixed facts"`)}).Error; err != nil {
		t.Fatal(err)
	}
	before, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if trial.Execution.History[0].Key != before.History[0].Key {
		t.Fatal("snapshot lost prior execution identity")
	}
	completeAdaptiveTrialStep(t, db, s)
	after, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.History) != 1 || len(after.History) != 2 {
		t.Fatalf("missing execution history: %+v %+v", before, after)
	}
	found := false
	for _, record := range after.History {
		if record.Key == before.History[0].Key {
			found = true
			if record.Effective {
				t.Fatal("retired attempt presented as effective")
			}
		}
	}
	if !found {
		t.Fatal("lost baseline attempt identity")
	}
	if len(before.Materials) != 1 || len(after.Materials) != 2 {
		t.Fatal("missing stored materials")
	}
	for _, material := range after.Materials {
		if material.SlotID == "facts" && material.Key != before.Materials[0].Key {
			t.Fatal("retained material lost identity")
		}
		if material.SlotID == "source" && material.Key == trial.Execution.Materials[0].Key {
			t.Fatal("regenerated material presented as retained")
		}
	}
	again, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil || again.Materials[0].Key != after.Materials[0].Key {
		t.Fatal("stable stored material lost identity", err)
	}
}

func TestReusedPublicationEvidenceFollowsOnlyExactImmutableRevisions(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			db, s, _, _ := adaptiveFixture(t)
			seq, index, revision := 1, 0, 1
			old := orm.WorkflowSessionStep{ID: "old-verified", SessionID: s.ID, StepID: "a", TaskID: "old-task", Status: "succeeded", Validity: "stale"}
			current := orm.WorkflowSessionStep{ID: "new-verified", SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective"}
			source := orm.WorkflowSlotRevision{ID: "old-page", SessionID: s.ID, SlotID: "pages", StepID: "a", ListIndex: &index, Revision: revision, ProducerAttemptID: old.ID, ArtifactSeq: &seq, ChangeSource: "host", ContentSnapshot: json.RawMessage(`{"text":"original"}`)}
			kept := source
			kept.ID = "kept-page"
			kept.ProducerAttemptID = current.ID
			kept.Revision = 2
			kept.RestoredFromRevision = &revision
			kept.ChangeSource = "reuse"
			kept.ArtifactSeq = nil
			if changed {
				kept.ContentSnapshot = json.RawMessage(`{"text":"changed"}`)
			}
			body, _ := json.Marshal(map[string]any{"tool_results": []any{map[string]any{"name": "workflow_verify_publication", "result": map[string]any{"ok": true, "verification": map[string]any{"source": "independent_prepublication_check", "attemptId": old.ID, "stepId": "a", "revision": "old-revision", "outputs": []any{map[string]any{"slot": "pages", "seq": 1, "sha256": "digest"}, map[string]any{"slot": "pages", "seq": 2, "sha256": "other"}}}}}}})
			for _, v := range []any{&old, &current, &source, &orm.SubAgentTask{ID: old.TaskID, AgentType: "workflow_step", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}, &orm.SubAgentStep{ID: "old-check", TaskID: old.TaskID, Role: "tool", Content: body}} {
				if err := db.Create(v).Error; err != nil {
					t.Fatal(err)
				}
			}
			// Runtime evidence uses persisted revisions on both sides. PostgreSQL
			// normalizes JSONB formatting when the snapshot is stored.
			if err := db.Create(&kept).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&kept, "id = ?", kept.ID).Error; err != nil {
				t.Fatal(err)
			}
			got, err := reusedPublicationEvidence(db, s.ID, current, []orm.WorkflowSlotRevision{kept})
			if err != nil {
				t.Fatal(err)
			}
			if changed {
				if len(got) != 0 {
					t.Fatal("changed bytes inherited attestation")
				}
				return
			}
			if len(got) != 1 || len(got[0].Outputs) != 1 || got[0].Outputs[0].Seq != 1 || got[0].AttemptID == old.ID {
				t.Fatalf("invalid inherited evidence: %+v", got)
			}
		})
	}
}

func TestReusedPublicationEvidenceBatchesAncestryReads(t *testing.T) {
	db, session, _, _ := adaptiveFixture(t)
	old := orm.WorkflowSessionStep{ID: "batch-old", SessionID: session.ID, StepID: "a", TaskID: "batch-task", Status: "succeeded", Validity: "stale"}
	current := orm.WorkflowSessionStep{ID: "batch-new", SessionID: session.ID, StepID: "a", Status: "succeeded", Validity: "effective"}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Create(&old).Error)
	must(db.Create(&orm.SubAgentTask{ID: old.TaskID, AgentType: "workflow_step", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error)
	materials := []orm.WorkflowSlotRevision{}
	verified := []adaptiveVerifiedMaterial{}
	for i := 0; i < 12; i++ {
		seq, firstRevision, secondRevision := i+1, 1, 2
		source := orm.WorkflowSlotRevision{ID: fmt.Sprintf("source-%d", i), SessionID: session.ID, SlotID: "pages", StepID: "a", ListIndex: &i,
			Revision: 1, ProducerAttemptID: old.ID, ArtifactSeq: &seq, ChangeSource: "host", ContentSnapshot: json.RawMessage(`{"text":"same"}`)}
		must(db.Create(&source).Error)
		middle := source
		middle.ID, middle.Revision, middle.ChangeSource, middle.ArtifactSeq = fmt.Sprintf("middle-%d", i), 2, "reuse", nil
		middle.RestoredFromRevision = &firstRevision
		must(db.Create(&middle).Error)
		kept := middle
		kept.ID, kept.Revision, kept.ProducerAttemptID = fmt.Sprintf("kept-%d", i), 3, current.ID
		kept.RestoredFromRevision = &secondRevision
		must(db.Create(&kept).Error)
		verified = append(verified, adaptiveVerifiedMaterial{Slot: "pages", Seq: seq, SHA256: "digest"})
	}
	must(db.Where("session_id = ? AND producer_attempt_id = ?", session.ID, current.ID).Find(&materials).Error)
	body, err := json.Marshal(map[string]any{"tool_results": []any{map[string]any{"name": "workflow_verify_publication",
		"result": map[string]any{"ok": true, "verification": map[string]any{"source": "independent_prepublication_check",
			"attemptId": old.ID, "stepId": "a", "revision": "r1", "outputs": verified}}}}})
	must(err)
	must(db.Create(&orm.SubAgentStep{ID: "batch-check", TaskID: old.TaskID, Role: "tool", Content: body}).Error)
	reads := 0
	must(db.Callback().Query().Before("gorm:query").Register("count_publication_parents", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "WorkflowSlotRevision" {
			reads++
		}
	}))
	got, err := reusedPublicationEvidence(db, session.ID, current, materials)
	must(err)
	if reads != 2 || len(got) != 1 || len(got[0].Outputs) != 12 {
		t.Fatalf("expected two reads with all twelve proofs: reads=%d receipts=%+v", reads, got)
	}
}
