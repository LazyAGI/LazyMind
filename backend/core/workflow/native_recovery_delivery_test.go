package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/displaystate"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func interruptedNativeRecoveryFixture(t *testing.T, failed bool) (*gorm.DB, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) {
	t.Helper()
	db, s, parent, files := adaptiveFixture(t)
	if failed {
		files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "__start__: [{to: a}]", "__start__: [{to: a}, {to: b}]", 1)
		files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "mode: human", "mode: auto", 1)
		files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "inputs: [{material: source, required: true}], ", "", 1)
		var resource orm.WorkflowResource
		if err := db.First(&resource, "id=?", parent.BaseResourceID).Error; err != nil {
			t.Fatal(err)
		}
		rev, err := saveAdaptiveRevision(db, &resource, files, "parallel fixture", s.CreateUserID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": rev.ID, "graph_hash": rev.GraphHash}).Error; err != nil {
			t.Fatal(err)
		} // workflow-naming: persistence
		if err := db.Model(&parent).Update("revision_id", rev.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&s).Updates(map[string]any{"status": "active", "controller_host": "lazymind", "trigger_history_id": "dead-chat", "approval_preferences": orm.WorkflowApprovalSnapshot{"b": false}}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.ChatHistory{ID: "dead-chat", ConversationID: s.ConversationID, RunStatus: "failed"}).Error; err != nil {
		t.Fatal(err)
	}
	handOff := false
	params, _ := json.Marshal(WorkflowStepParams{SessionID: s.ID, WorkflowID: s.WorkflowID, StepID: "a", WorkflowMode: "auto", HandOff: &handOff})
	status := "succeeded"
	if failed {
		status = "failed"
	}
	if err := db.Create(&orm.SubAgentTask{ID: "source-task", ConversationID: s.ConversationID, CreateUserID: s.CreateUserID, AgentType: "workflow_step", Params: params, Status: status, InputSlots: json.RawMessage(`{}`), OutputSlots: json.RawMessage(`{}`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "source-attempt", TaskID: "source-task", SessionID: s.ID, StepID: "a", Status: status, Validity: "effective", Attempt: 1, AdaptiveBoundaryPending: true}).Error; err != nil {
		t.Fatal(err)
	}
	if failed {
		if err := db.Create(&orm.WorkflowRouteDecision{ID: "start-route", SessionID: s.ID, FromStepID: "__start__", ActivatedJSON: json.RawMessage(`["a","b"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
			t.Fatal(err)
		}
	} else {
		if err := db.Create(&orm.WorkflowSlotRevision{ID: "source", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Revision: 1, Attempt: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"saved facts"`)}).Error; err != nil {
			t.Fatal(err)
		}
		if err := freezeRouteDecision(t.Context(), db, s.ID, "a", "source-task"); err != nil {
			t.Fatal(err)
		}
	}
	a := claimInterruptedAssessment(t, db, &s)
	if err := db.Model(&a).Update("boundary_task_id", "source-task").Error; err != nil {
		t.Fatal(err)
	}
	status = "active"
	if failed {
		status = "failed"
	}
	if err := db.Model(&s).Update("status", status).Error; err != nil {
		t.Fatal(err)
	}
	return db, s, a
}

func TestNativeRecoveryFailedBoundaryContinuesReadySibling(t *testing.T) {
	db, s, a := interruptedNativeRecoveryFixture(t, true)
	before := adaptiveResult(t, db, s)
	requests := make(chan NativeChatRecovery, 4)
	server := nativeRecoveryTestServer(t, db, s, requests)
	defer server.Close()
	t.Setenv("LAZYMIND_CORE_SELF_URL", server.URL)
	for range 2 {
		if err := recoverAdaptiveAssessments(t.Context(), db, func(ctx context.Context, s orm.WorkflowSession, a orm.WorkflowAdaptiveAssessment) error {
			return resumeAdaptiveAssessmentBoundary(ctx, db, nil, s, a)
		}); err != nil {
			t.Fatal(err)
		}
	}
	recovery := awaitNativeRecovery(t, requests)
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&a, "id=?", a.ID).Error; err != nil {
		t.Fatal(err)
	}
	view, err := projectSession(t.Context(), db, &s)
	if err != nil {
		t.Fatal(err)
	}
	if a.Phase != "error" || len(view.Projection.Ready) != 1 || view.Projection.Ready[0] != "b" {
		t.Fatalf("lost failed boundary or ready sibling: %+v phase=%s", view.Projection, a.Phase)
	}
	if err := ValidateNativeRecoveryRequest(t.Context(), db, s.CreateUserID, s.ConversationID, recovery); err == nil {
		t.Fatal("admitted request remained replayable")
	}
	assertNativeRecoveryBudget(t, db, s, before)
	select {
	case <-requests:
		t.Fatal("duplicate continuation")
	case <-time.After(50 * time.Millisecond):
	}
}

func nativeRecoveryTestServer(t *testing.T, db *gorm.DB, s orm.WorkflowSession, requests chan<- NativeChatRecovery) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			WorkflowContext struct {
				Recovery NativeChatRecovery `json:"recovery"`
			} `json:"workflow_context"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		recovery := body.WorkflowContext.Recovery
		if err := ValidateNativeRecoveryRequest(r.Context(), db, s.CreateUserID, s.ConversationID, recovery); err != nil {
			t.Error(err)
			w.WriteHeader(409)
			return
		}
		if err := db.Create(&orm.ChatHistory{ID: recovery.HistoryID, ConversationID: s.ConversationID, RunStatus: "generating"}).Error; err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if _, err := AdmitNativeChatRecovery(r.Context(), db, s.CreateUserID, s.ConversationID, recovery.HistoryID, recovery); err != nil {
			t.Error(err)
			w.WriteHeader(409)
			return
		}
		requests <- recovery
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
	}))
}
func awaitNativeRecovery(t *testing.T, ch <-chan NativeChatRecovery) NativeChatRecovery {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("pending recovery never admitted")
		return NativeChatRecovery{}
	}
}
func assertNativeRecoveryBudget(t *testing.T, db *gorm.DB, s orm.WorkflowSession, before orm.WorkflowAdaptiveRun) {
	t.Helper()
	after := adaptiveResult(t, db, s)
	if before.Evaluations != after.Evaluations || before.Reassessments != after.Reassessments || before.ExtraExecutions != after.ExtraExecutions || before.Adjustments != after.Adjustments || before.NoImprovement != after.NoImprovement {
		t.Fatalf("recovery charged budget: before=%+v after=%+v", before, after)
	}
	var count int64
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=?", s.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("recovery replayed task, attempts=%d", count)
	}
}

func TestNativeRecoveryDeliveryCrashWindows(t *testing.T) {
	for _, stage := range []string{"before send", "after registration", "after admission"} {
		t.Run(stage, func(t *testing.T) {
			db, s, _ := interruptedNativeRecoveryFixture(t, false)
			if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			before := adaptiveResult(t, db, s)
			// The first request is lost after the real reservation transaction committed.
			first := make(chan NativeChatRecovery, 1)
			failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					WorkflowContext struct {
						Recovery NativeChatRecovery `json:"recovery"`
					} `json:"workflow_context"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				w.WriteHeader(503)
				first <- body.WorkflowContext.Recovery
			}))
			defer failed.Close()
			t.Setenv("LAZYMIND_CORE_SELF_URL", failed.URL)
			admitted, err := startNativeChatRecovery(t.Context(), db, nil, s.ID, nil)
			if err != nil || !admitted {
				v, e := displaystate.Read(db, s)
				t.Fatalf("reservation: %v %v view=%+v err=%v status=%s version=%d binding=%s", admitted, err, v, e, s.Status, s.StateVersion, s.ControlBindingJSON)
			}
			old := awaitNativeRecovery(t, first)
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			if s.StateVersion != old.ExpectedStateVersion {
				t.Fatal("reservation advanced execution version")
			}
			var binding nativeTurnBinding
			if err := json.Unmarshal([]byte(s.ControlBindingJSON), &binding); err != nil {
				t.Fatal(err)
			}
			if binding.RecoveredAttemptID != "" {
				t.Fatal("reservation marked delivered")
			}
			if stage != "before send" {
				if err := db.Create(&orm.ChatHistory{ID: old.HistoryID, ConversationID: s.ConversationID, RunStatus: "generating"}).Error; err != nil {
					t.Fatal(err)
				}
				if stage == "after admission" {
					if _, err := AdmitNativeChatRecovery(t.Context(), db, s.CreateUserID, s.ConversationID, old.HistoryID, old); err != nil {
						t.Fatal(err)
					}
					if err := db.First(&s, "id=?", s.ID).Error; err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal([]byte(s.ControlBindingJSON), &binding); err != nil {
						t.Fatal(err)
					}
				}
			}
			binding.RecoveryDelivery.LeaseExpiresAt = time.Now().Add(-time.Minute)
			if err := saveNativeRecoveryBinding(db, s.ID, binding); err != nil {
				t.Fatal(err)
			}
			requests := make(chan NativeChatRecovery, 4)
			server := nativeRecoveryTestServer(t, db, s, requests)
			defer server.Close()
			t.Setenv("LAZYMIND_CORE_SELF_URL", server.URL)
			var reconciled atomic.Int32
			reconcile := func(ctx context.Context, candidate orm.WorkflowSession) error {
				var b nativeTurnBinding
				if err := json.Unmarshal([]byte(candidate.ControlBindingJSON), &b); err != nil {
					return err
				}
				if b.HistoryID != old.HistoryID {
					t.Error("reconciled unrelated owner")
				}
				reconciled.Add(1)
				return db.Model(&orm.ChatHistory{}).Where("id=?", b.HistoryID).Update("run_status", "failed").Error
			}
			var wg sync.WaitGroup
			errs := make(chan error, 2)
			for range 2 {
				wg.Add(1)
				go func() { defer wg.Done(); errs <- recoverNativeRecoveryDeliveries(t.Context(), db, nil, reconcile) }()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			next := awaitNativeRecovery(t, requests)
			if next.Token == old.Token || next.HistoryID == old.HistoryID {
				t.Fatal("expired owner reused")
			}
			if stage != "before send" && reconciled.Load() == 0 {
				t.Fatal("provisional/acknowledged history never reconciled")
			}
			if err := ValidateNativeRecoveryRequest(t.Context(), db, s.CreateUserID, s.ConversationID, old); err == nil {
				t.Fatal("stale delivery token accepted")
			}
			if err := recoverNativeRecoveryDeliveries(t.Context(), db, nil, reconcile); err != nil {
				t.Fatal(err)
			}
			assertNativeRecoveryBudget(t, db, s, before)
			select {
			case <-requests:
				t.Fatal("duplicate worker dispatched twice")
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

func TestNativeRecoveryPendingRespectsIntervention(t *testing.T) {
	for _, change := range []string{"edited", "stopped", "dismissed", "new Chat", "live provisional", "cancelled provisional"} {
		t.Run(change, func(t *testing.T) {
			db, s, _ := interruptedNativeRecoveryFixture(t, false)
			if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			before := adaptiveResult(t, db, s)
			d := newNativeRecoveryDelivery(s, "source-attempt")
			d.LeaseExpiresAt = time.Now().Add(-time.Minute)
			if err := saveNativeRecoveryBinding(db, s.ID, nativeTurnBinding{RecoveryDelivery: &d}); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "edited":
				if err := db.Model(&s).Update("state_version", s.StateVersion+1).Error; err != nil {
					t.Fatal(err)
				}
			case "stopped":
				if err := db.Model(&s).Update("status", "stopped").Error; err != nil {
					t.Fatal(err)
				}
			case "dismissed":
				if err := db.Model(&s).Update("dismissed", true).Error; err != nil {
					t.Fatal(err)
				}
			default:
				id, status := d.HistoryID, "generating"
				if change == "new Chat" {
					id = "user-chat"
				}
				if change == "cancelled provisional" {
					status = "cancelled"
				}
				if err := db.Create(&orm.ChatHistory{ID: id, ConversationID: s.ConversationID, RunStatus: status}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := recoverNativeRecoveryDeliveries(t.Context(), db, nil, func(context.Context, orm.WorkflowSession) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			var b nativeTurnBinding
			if err := json.Unmarshal([]byte(s.ControlBindingJSON), &b); err != nil {
				t.Fatal(err)
			}
			if change == "live provisional" {
				if b.RecoveryDelivery == nil || b.RecoveryDelivery.Token != d.Token {
					t.Fatalf("live owner stolen: s=%s version=%d dVersion=%d binding=%s", s.Status, s.StateVersion, d.StateVersion, s.ControlBindingJSON)
				}
			} else if b.RecoveryDelivery != nil {
				t.Fatal("superseded pending delivery survived")
			}
			assertNativeRecoveryBudget(t, db, s, before)
		})
	}
}

func TestNativeRecoveryNewBoundaryDoesNotWaitForOldDeliveryCleanup(t *testing.T) {
	db, s, _ := interruptedNativeRecoveryFixture(t, true)
	if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	stale := newNativeRecoveryDelivery(s, "previous-attempt")
	stale.StateVersion--
	stale.Admitted = true
	if err := saveNativeRecoveryBinding(db, s.ID, nativeTurnBinding{RecoveredAttemptID: "previous-attempt", RecoveryDelivery: &stale}); err != nil {
		t.Fatal(err)
	}
	requests := make(chan NativeChatRecovery, 1)
	server := nativeRecoveryTestServer(t, db, s, requests)
	defer server.Close()
	t.Setenv("LAZYMIND_CORE_SELF_URL", server.URL)
	admitted, err := startNativeChatRecovery(t.Context(), db, nil, s.ID, nil)
	if err != nil || !admitted {
		t.Fatalf("previous acknowledged delivery blocked new boundary: %v %v", admitted, err)
	}
	if got := awaitNativeRecovery(t, requests); got.AttemptID != "source-attempt" {
		t.Fatalf("wrong boundary: %+v", got)
	}
}

func TestNativeRecoveryFailedBoundaryRespectsOtherOwnersAndApproval(t *testing.T) {
	for _, reason := range []string{"live owner", "cancelled owner", "approval", "manual mode", "no ready target"} {
		t.Run(reason, func(t *testing.T) {
			db, s, _ := interruptedNativeRecoveryFixture(t, true)
			if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "live owner", "cancelled owner":
				status := "generating"
				if reason == "cancelled owner" {
					status = "cancelled"
				}
				if err := db.Model(&orm.ChatHistory{}).Where("id=?", "dead-chat").Update("run_status", status).Error; err != nil {
					t.Fatal(err)
				}
			case "approval":
				s.ApprovalPreferences = orm.WorkflowApprovalSnapshot{"b": true}
				if err := db.Model(&s).Update("approval_preferences", s.ApprovalPreferences).Error; err != nil {
					t.Fatal(err)
				}
			case "manual mode":
				s.WorkflowMode = "dynamic"
				if err := db.Model(&s).Update("workflow_mode", s.WorkflowMode).Error; err != nil {
					t.Fatal(err)
				}
			case "no ready target":
				if err := db.Create(&orm.WorkflowSessionStep{ID: "sibling-done", SessionID: s.ID, StepID: "b", TaskID: "sibling-task", Attempt: 1, Status: "succeeded", Validity: "effective"}).Error; err != nil {
					t.Fatal(err)
				}
			}
			eligible, err := inlineChatNeedsRecovery(t.Context(), db, s)
			if err != nil || eligible {
				t.Fatalf("unsafe takeover (%s): %v %v", reason, eligible, err)
			}
		})
	}
}

func TestNativeRecoverySuccessfulSiblingSettlesEarlierFailure(t *testing.T) {
	for _, done := range []bool{false, true} {
		t.Run(fmt.Sprintf("sibling-done-%v", done), func(t *testing.T) {
			db, s, _ := interruptedNativeRecoveryFixture(t, true)
			if err := recoverAdaptiveAssessments(t.Context(), db, func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error { return nil }); err != nil {
				t.Fatal(err)
			}
			before := adaptiveResult(t, db, s)
			if done {
				if err := db.Create(&orm.WorkflowSessionStep{ID: "sibling-done", SessionID: s.ID, StepID: "b", TaskID: "sibling-task", Attempt: 1, Status: "succeeded", Validity: "effective"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&orm.WorkflowSlotRevision{ID: "sibling-output", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "b", Attempt: 1, Revision: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"retained delivery"`)}).Error; err != nil {
					t.Fatal(err)
				}
			}
			// The last callback is successful; the previous failed attempt is still real.
			settled, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, false, false)
			if err != nil || settled != done {
				t.Fatalf("settled=%v want=%v err=%v", settled, done, err)
			}
			after := adaptiveResult(t, db, s)
			want := "running"
			if done {
				want = "partial"
			}
			if after.Result != want || after.Evaluations != before.Evaluations || after.ExtraExecutions != before.ExtraExecutions {
				t.Fatalf("wrong settlement/budget: %+v", after)
			}
			if done && after.Acceptance == "passed" {
				t.Fatal("partial graph incorrectly passed final acceptance")
			}
		})
	}
}
