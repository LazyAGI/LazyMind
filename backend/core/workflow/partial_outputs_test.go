package workflow

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

func TestPartialReplacementPreservesUntouchedItemsAndFencesOldProducer(t *testing.T) {
	db := newTestDB(t)
	s := orm.WorkflowSession{ID: "partial", Status: "completed"}
	old := orm.WorkflowSessionStep{ID: "old", SessionID: s.ID, StepID: "write", Attempt: 1, Status: "succeeded", Validity: "effective"}
	for _, value := range []any{&s, &old} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	graph := &graphengine.CompiledStateGraph{Nodes: map[string]graphengine.CompiledNode{"write": {Outputs: []string{"pages"}}}, MaterialCardinalities: map[string]string{"pages": "list"}}
	for i := 0; i < 3; i++ {
		row := orm.WorkflowSlotRevision{ID: string(rune('a' + i)), SessionID: s.ID, SlotID: "pages", Slot: "pages", ListIndex: &i, StepID: "write", Attempt: 1, ProducerAttemptID: old.ID, Selected: true, Validity: "effective", Revision: 1, ContentSnapshot: json.RawMessage(`{"text":"original"}`)}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	target := transitionTarget{TargetStepID: "write", PartialIndices: map[string][]int{"pages": {1}}}
	saved, err := capturePartialOutputs(db.DB, s.ID, graph, target, "rewind")
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Rows) != 2 {
		t.Fatalf("retained=%d", len(saved.Rows))
	}
	for _, indices := range [][]int{{99}, {1, 1}, {}} {
		bad := target
		bad.PartialIndices = map[string][]int{"pages": indices}
		if _, err := capturePartialOutputs(db.DB, s.ID, graph, bad, "rewind"); err == nil {
			t.Fatalf("accepted invalid scope %v", indices)
		}
	}
	if err := controlstore.InvalidateAttempts(db.DB, &s, []orm.WorkflowSessionStep{old}); err != nil {
		t.Fatal(err)
	}
	next := orm.WorkflowSessionStep{ID: "new", SessionID: s.ID, StepID: "write", Attempt: 2, Status: "running", Validity: "effective"}
	if err := db.Create(&next).Error; err != nil {
		t.Fatal(err)
	}
	if err := carryPartialOutputs(db.DB, next, saved); err != nil {
		t.Fatal(err)
	}
	var selected []orm.WorkflowSlotRevision
	db.Where("session_id = ? AND selected = ?", s.ID, true).Find(&selected)
	if len(selected) != 2 {
		t.Fatalf("selected=%d", len(selected))
	}
	for _, row := range selected {
		var content map[string]string
		if err := json.Unmarshal(row.ContentSnapshot, &content); err != nil {
			t.Fatal(err)
		}
		if row.ProducerAttemptID != next.ID || *row.ListIndex == 1 || row.Revision != 2 || !maps.Equal(content, map[string]string{"text": "original"}) {
			t.Fatalf("bad carry: %+v", row)
		}
	}
	var historical orm.WorkflowSlotRevision
	db.First(&historical, "id = ?", "a")
	if historical.Selected || historical.Validity != "stale" || historical.ProducerAttemptID != old.ID {
		t.Fatalf("history rewritten: %+v", historical)
	}
	// Retaining outputs is forbidden when their input basis is no longer current.
	db.Model(&next).Update("validity", "stale")
	db.Model(&old).Update("validity", "effective")
	db.Create(&orm.WorkflowAttemptInputBinding{ID: "changed-input", SessionID: s.ID, AttemptID: old.ID, MaterialRevisionID: "obsolete"})
	for operation, status := range map[string]string{"rewind": "succeeded", "retry": "failed"} {
		if err := db.Model(&old).Update("status", status).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := capturePartialOutputs(db.DB, s.ID, graph, target, operation); err == nil || !strings.Contains(err.Error(), "input changed") {
			t.Fatalf("%s did not reject changed input: %v", operation, err)
		}
	}
}

func TestPartialRetryRestoresScopeAndRetainsUntouchedOutputs(t *testing.T) {
	for _, status := range []string{"failed", "interrupted", "canceled"} {
		for _, native := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/native=%v", status, native), func(t *testing.T) {
				tools := []string(nil)
				if native {
					tools = []string{"image_generator"}
				}
				db, svc, first := failedControlledRetryFixture(t, tools...)
				var old orm.WorkflowSessionStep
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				must(db.First(&old, "id = ?", first.Receipt.ExecutionID).Error)
				must(db.Model(&old).Update("status", status).Error)
				var revision orm.WorkflowRevision
				must(db.First(&revision, "id = ?", "batch-revision").Error)
				var graph graphengine.CompiledStateGraph
				must(json.Unmarshal(revision.CompiledGraph, &graph))
				node := graph.Nodes[old.StepID]
				node.Outputs = []string{"pages"}
				graph.Nodes[old.StepID] = node
				graph.MaterialCardinalities = map[string]string{"pages": "list"}
				must(db.Model(&revision).Update("compiled_graph", graph.JSON()).Error)
				var outbox orm.WorkflowOutbox
				must(db.Where("attempt_id = ?", old.ID).First(&outbox).Error)
				var payload executor.AttemptContext
				must(json.Unmarshal(outbox.PayloadJSON, &payload))
				payload.PartialSelector = map[string][]int{"pages": {1}}
				raw, err := json.Marshal(payload)
				must(err)
				must(db.Model(&outbox).Update("payload_json", raw).Error)
				for _, index := range []int{0, 2} {
					must(db.Create(&orm.WorkflowSlotRevision{ID: fmt.Sprint("kept-", index), SessionID: old.SessionID,
						StepID: old.StepID, SlotID: "pages", Slot: "pages", ListIndex: &index, Revision: 2,
						ProducerAttemptID: old.ID, Attempt: old.Attempt, Selected: true, Validity: "effective",
						ChangeSource: "reuse", ContentSnapshot: json.RawMessage(`{"text":"unchanged"}`)}).Error)
				}
				must(db.Create(&orm.WorkflowSlotOrder{SessionID: old.SessionID,
					SlotID: "pages", OrderList: json.RawMessage(`[0,1,2]`)}).Error)
				state := retryControlState(t, db)
				result, err := svc.Execute(t.Context(), "batch-user", old.SessionID, WorkflowControlCommand{
					CommandID: "partial-retry", Kind: "retry", StepID: old.StepID, StateVersion: state.StateVersion})
				must(err)
				var nextOutbox orm.WorkflowOutbox
				must(db.Where("attempt_id = ?", result.Receipt.ExecutionID).First(&nextOutbox).Error)
				var next executor.AttemptContext
				must(json.Unmarshal(nextOutbox.PayloadJSON, &next))
				if !slices.Equal(next.PartialSelector["pages"], []int{1}) {
					t.Fatalf("scope lost: %+v", next.PartialSelector)
				}
				var rows []orm.WorkflowSlotRevision
				must(db.Where("session_id = ? AND selected = ?", old.SessionID, true).Find(&rows).Error)
				if len(rows) != 2 {
					t.Fatalf("kept %d outputs", len(rows))
				}
				for _, row := range rows {
					var content map[string]string
					must(json.Unmarshal(row.ContentSnapshot, &content))
					if row.ProducerAttemptID != next.AttemptID || *row.ListIndex == 1 || !maps.Equal(content, map[string]string{"text": "unchanged"}) {
						t.Fatalf("changed retained output: %+v", row)
					}
				}
				var order orm.WorkflowSlotOrder
				must(db.First(&order, "session_id = ? AND slot_id = ?", old.SessionID, "pages").Error)
				var indices []int
				must(json.Unmarshal(order.OrderList, &indices))
				if !slices.Equal(indices, []int{0, 1, 2}) {
					t.Fatalf("order changed: %s", order.OrderList)
				}
			})
		}
	}
}

func TestPartialRetryCannotBroadenSavedScope(t *testing.T) {
	db, _, first := failedControlledRetryFixture(t)
	var old orm.WorkflowSessionStep
	if err := db.First(&old, "id = ?", first.Receipt.ExecutionID).Error; err != nil {
		t.Fatal(err)
	}
	var outbox orm.WorkflowOutbox
	if err := db.Where("attempt_id = ?", old.ID).First(&outbox).Error; err != nil {
		t.Fatal(err)
	}
	var payload executor.AttemptContext
	if err := json.Unmarshal(outbox.PayloadJSON, &payload); err != nil {
		t.Fatal(err)
	}
	payload.PartialSelector = map[string][]int{"pages": {1}}
	raw, _ := json.Marshal(payload)
	if err := db.Model(&outbox).Update("payload_json", raw).Error; err != nil {
		t.Fatal(err)
	}
	target := transitionTarget{PartialIndices: map[string][]int{"pages": {0, 1}}}
	if err := inheritPartialRetryScope(db.DB, old, &target); err == nil {
		t.Fatal("broadened retry scope")
	}
}
