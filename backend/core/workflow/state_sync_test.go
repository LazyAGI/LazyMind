package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/tasktiming"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

func humanCheckpoint(t *testing.T, final bool) (*orm.DB, string) {
	t.Helper()
	db, hash := setupBatchTransitionSession(t)
	var revision orm.WorkflowRevision
	if err := db.First(&revision, "id = ?", "batch-revision").Error; err != nil {
		t.Fatal(err)
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
		t.Fatal(err)
	}
	node := graph.Nodes["branch_b"]
	node.Mode = "human"
	graph.Nodes["branch_b"] = node
	if final {
		graph.Nodes = map[string]graphengine.CompiledNode{"branch_b": node}
		graph.ControlEdges = []graphengine.CompiledEdge{{ID: "start-b", From: "__start__", To: "branch_b"}, {ID: "b-end", From: "branch_b", To: "__end__"}}
	}
	if err := db.Model(&revision).Update("compiled_graph", graph.JSON()).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "review-attempt", SessionID: "batch-session", StepID: "branch_b", TaskID: "review-task", Attempt: 1, Status: "succeeded", Validity: "effective", CreatedAt: time.Now().UTC().Add(-time.Second)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("status", "waiting").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("controller_host", "lazymind").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.SubAgentTask{InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`), ID: "review-task", ConversationID: "batch-conversation", Params: json.RawMessage(`{"hand_off":true,"workflow_mode":"dynamic","session_id":"batch-session","step_id":"branch_b"}`)}).Error; err != nil {
		t.Fatal(err)
	}
	return db, hash
}

func TestDynamicNextStepDoesNotRequireApproval(t *testing.T) {
	for _, action := range []string{"execute", "continuation"} {
		t.Run(action, func(t *testing.T) {
			db, hash := humanCheckpoint(t, false)
			if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("approval_preferences", `{"*":false}`).Error; err != nil {
				t.Fatal(err)
			}
			session, err := GetSession(t.Context(), db.DB, "batch-session")
			if err != nil {
				t.Fatal(err)
			}
			projected, err := projectSession(t.Context(), db.DB, session)
			if err != nil || projected.Display.Status != "waiting" || projected.Display.Reason != "next_step_required" || projected.Display.ApprovalStepID != "" {
				t.Fatalf("successful yield misreported: %+v %v", projected.Display, err)
			}
			if action == "execute" {
				rec, _ := runBatchTransition(t, db, hash, "execute", []map[string]any{{"target_step_id": "branch_c", "task_id": "next-task"}})
				if rec.Code != http.StatusOK {
					t.Fatalf("next step rejected: %d %s", rec.Code, rec.Body.String())
				}
				step, err := GetLatestStep(t.Context(), db.DB, session.ID, "branch_c")
				if err != nil || step.TaskID != "next-task" || step.Status != "queued" {
					t.Fatalf("next step not dispatched: %+v %v", step, err)
				}
			} else if admitted, err := prepareContinuation(t.Context(), db.DB, session.ID); err != nil || !admitted {
				t.Fatalf("continuation rejected: %v %v", admitted, err)
			}
		})
	}
}

func TestNativeSuccessBetweenDispatchesUsesCurrentChatState(t *testing.T) {
	for _, sample := range []struct{ driver, want, reason string }{
		{"generating", "running", "preparing"},
		{"completed", "waiting", "next_step_required"},
		{"failed", "failed", "controller_failed"},
	} {
		t.Run(sample.driver, func(t *testing.T) {
			db, _ := humanCheckpoint(t, false)
			if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{
				"workflow_mode": "auto", "approval_preferences": `{"*":false}`,
				"trigger_history_id": "original-turn", "control_binding_json": `{"chat_history_id":"answer-turn"}`,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.SubAgentTask{}).Where("id = ?", "review-task").Update("params",
				json.RawMessage(`{"hand_off":false,"workflow_mode":"auto","session_id":"batch-session","step_id":"branch_b"}`)).Error; err != nil {
				t.Fatal(err)
			}
			for _, history := range []orm.ChatHistory{
				{ID: "original-turn", ConversationID: "batch-conversation", RunStatus: "completed"},
				{ID: "answer-turn", ConversationID: "batch-conversation", RunStatus: sample.driver},
			} {
				if err := db.Create(&history).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "old-canceled", SessionID: "batch-session",
				StepID: "branch_b", Status: "canceled", Validity: "stale", TerminalCode: "WORKFLOW_INPUT_REQUIRED",
				CreatedAt: time.Now().UTC().Add(-time.Minute)}).Error; err != nil {
				t.Fatal(err)
			}
			session, err := GetSession(t.Context(), db.DB, "batch-session")
			if err != nil {
				t.Fatal(err)
			}
			projected, err := projectSession(t.Context(), db.DB, session)
			if err != nil || projected.Display.Status != sample.want || projected.Display.Reason != sample.reason {
				t.Fatalf("step success misreported: %+v %v; want %s/%s", projected.Display, err, sample.want, sample.reason)
			}
			if projected.Projection.Nodes["branch_b"].Execution != "succeeded" || len(projected.Projection.Ready) == 0 {
				t.Fatalf("expected successful step with ready successor: %+v", projected.Projection)
			}
			event, err := displaystate.Enrich(db.DB, *session, json.RawMessage(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			var payload struct {
				Display displaystate.View `json:"display"`
			}
			if err := json.Unmarshal(event, &payload); err != nil || payload.Display != projected.Display {
				t.Fatalf("event and reload disagree: %+v %+v %v", payload.Display, projected.Display, err)
			}
		})
	}
}

func TestNativeApprovalRequiresVersionedUserDecision(t *testing.T) {
	db, hash := humanCheckpoint(t, false)
	rec, _ := runBatchTransition(t, db, hash, "execute", []map[string]any{{"target_step_id": "branch_c", "task_id": "ordinary-chat-attempt"}})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "WORKFLOW_APPROVAL_REQUIRED") {
		t.Fatalf("ordinary Chat bypassed approval: %s", rec.Body.String())
	}
	cmd := NativeControlCommand{SessionID: "batch-session", Kind: "approve", StepID: "branch_b", ExpectedStateVersion: 3}
	if _, err := BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", cmd); err == nil {
		t.Fatal("stale approval accepted")
	}
	cmd.ExpectedStateVersion = 4
	if _, err := BeginNativeControlTurn(t.Context(), db.DB, "other", "batch-conversation", cmd); err == nil {
		t.Fatal("other owner accepted")
	}
	version, err := BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", cmd); err == nil {
		t.Fatal("duplicate decision accepted")
	}
	var review orm.WorkflowReviewCheckpoint
	if err := db.First(&review, "attempt_id = ?", "review-attempt").Error; err != nil || review.Status != "accepted" {
		t.Fatalf("approval not durable: %+v %v", review, err)
	}
	if err := FinishNativeControlTurn(t.Context(), db.DB, cmd.SessionID, version); err != nil {
		t.Fatal(err)
	}
	s, _ := GetSession(t.Context(), db.DB, cmd.SessionID)
	view, err := displaystate.Read(db.DB, *s)
	if err != nil || view.Status != "failed" {
		t.Fatalf("failed startup left phantom running: %+v %v", view, err)
	}
	if err := db.Model(s).Updates(map[string]any{"status": "waiting", "last_stopped_at": time.Now().UTC(), "state_version": version + 2}).Error; err != nil {
		t.Fatal(err)
	}
	if err := FinishNativeControlTurn(t.Context(), db.DB, cmd.SessionID, version); err != nil {
		t.Fatal(err)
	}
	s, _ = GetSession(t.Context(), db.DB, cmd.SessionID)
	if s.Status != "waiting" {
		t.Fatal("late turn overwrote pause")
	}
}

func TestHumanApprovalSurvivesPauseAndGraphCompletion(t *testing.T) {
	for _, final := range []bool{false, true} {
		t.Run(map[bool]string{false: "pause", true: "final"}[final], func(t *testing.T) {
			db, _ := humanCheckpoint(t, final)
			if final {
				createExplicitFinalReview(t, db)
				if err := freezeRouteDecision(t.Context(), db.DB, "batch-session", "branch_b", "review-task"); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("last_stopped_at", time.Now().UTC()).Error; err != nil {
					t.Fatal(err)
				}
			}
			s, _ := GetSession(t.Context(), db.DB, "batch-session")
			if err := db.AutoMigrate(&orm.TaskExecutionTiming{}, &orm.TaskAttemptTiming{}); err != nil {
				t.Fatal(err)
			}
			cutoff := time.Now().UTC()
			active := *s
			active.Status = "active"
			if err := tasktiming.BindWorkflow(t.Context(), db.DB, active, cutoff.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := tasktiming.SyncWorkflow(t.Context(), db.DB, s.ID, cutoff); err != nil {
				t.Fatal(err)
			}
			clock, err := tasktiming.Snapshot(t.Context(), db.DB, s.CreateUserID, s.ConversationID, s.ID, cutoff.Add(time.Hour))
			if err != nil || clock.Timing.FinishedAt == nil || *clock.Timing.ElapsedMS != 60000 {
				t.Fatalf("native approval clock did not freeze: %+v %v", clock, err)
			}
			view, err := displaystate.Read(db.DB, *s)
			if err != nil || view.Status != map[bool]string{false: "paused", true: "waiting"}[final] || view.ApprovalStepID != "branch_b" {
				t.Fatalf("approval hidden: %+v %v", view, err)
			}
			cmd := NativeControlCommand{SessionID: s.ID, Kind: "resume", ExpectedStateVersion: s.StateVersion}
			_, err = BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", cmd)
			if final && err == nil {
				t.Fatal("unpaused review accepted resume")
			}
			if !final {
				if err != nil {
					t.Fatal(err)
				}
				s, _ = GetSession(t.Context(), db.DB, s.ID)
				cmd.ExpectedStateVersion = s.StateVersion
				view, err = displaystate.Read(db.DB, *s)
				if err != nil || view.Status != "waiting" || view.ApprovalStepID != "branch_b" {
					t.Fatalf("resume accepted review: %+v %v", view, err)
				}
			}
			cmd.Kind = "approve"
			cmd.StepID = "branch_b"
			if _, err := BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", cmd); err != nil {
				t.Fatal(err)
			}
			s, _ = GetSession(t.Context(), db.DB, s.ID)
			want := "active"
			if final {
				want = "completed"
			}
			if s.Status != want {
				t.Fatalf("after approval: got %s want %s", s.Status, want)
			}
			clock, err = tasktiming.Snapshot(t.Context(), db.DB, s.CreateUserID, s.ConversationID, s.ID, time.Now().UTC())
			if err != nil || (clock.Timing.FinishedAt != nil) != final || *clock.Timing.ElapsedMS < 60000 ||
				(final && *clock.Timing.ElapsedMS != 60000) {
				t.Fatalf("native approval lost accumulated timing: %+v %v", clock, err)
			}
		})
	}
}

func TestChatPauseScopesWorkflowAndProtectsLateDriverCallbacks(t *testing.T) {
	db := newTestDB(t)
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	for _, id := range []string{"foreground", "background"} {
		if err := db.Create(&orm.WorkflowSession{ID: id, ConversationID: "chat", CreateUserID: "owner", WorkflowID: "workflow", TriggerHistoryID: id, Status: "active"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := StopWorkflowTurn(t.Context(), db.DB, nil, "owner", "chat", "foreground"); err != nil {
		t.Fatal(err)
	}
	if err := failIdleSession(t.Context(), db.DB, "foreground"); err != nil {
		t.Fatal(err)
	}
	if admitted, err := prepareContinuation(t.Context(), db.DB, "foreground"); err != nil || admitted {
		t.Fatal("late driver resumed pause", err)
	}
	for _, id := range []string{"foreground", "background"} {
		s, _ := GetSession(t.Context(), db.DB, id)
		view, err := displaystate.Read(db.DB, *s)
		want := "running"
		if id == "foreground" {
			want = "paused"
		}
		if err != nil || view.Status != want {
			t.Fatalf("%s %+v %v", id, view, err)
		}
	}
	s, _ := GetSession(t.Context(), db.DB, "foreground")
	version, err := BeginNativeControlTurn(t.Context(), db.DB, "owner", "chat", NativeControlCommand{SessionID: s.ID, Kind: "resume", ExpectedStateVersion: s.StateVersion})
	if err != nil {
		t.Fatal(err)
	}
	if err := FinishNativeControlTurn(t.Context(), db.DB, s.ID, version); err != nil {
		t.Fatal(err)
	}
	s, _ = GetSession(t.Context(), db.DB, s.ID)
	view, err := displaystate.Read(db.DB, *s)
	if err != nil || view.Status != "failed" {
		t.Fatalf("old pause masked failed resume: %+v %v", view, err)
	}
}

func TestPauseWaitsForEveryExecutorAndRejectsWrongReceipt(t *testing.T) {
	db := newTestDB(t)
	old := OnAcademicRuntimeChanged
	t.Cleanup(func() { OnAcademicRuntimeChanged = old })
	var observed []string
	OnAcademicRuntimeChanged = func(ctx context.Context, db *gorm.DB, sessionID string) {
		session, err := GetSession(ctx, db, sessionID)
		if err != nil {
			t.Fatal(err)
		}
		view, err := displaystate.Read(db, *session)
		if err != nil {
			t.Fatal(err)
		}
		observed = append(observed, view.Status)
	}
	if err := db.AutoMigrate(&orm.TaskExecutionTiming{}, &orm.TaskAttemptTiming{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{SessionID: "pause", ConversationID: "chat", WorkflowID: "test", CreateUserID: "owner"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if _, err := subagent.CreateTask(ctx, db.DB, subagent.CreateTaskInput{TaskID: id, ConversationID: "chat", AgentType: "workflow_step", CreateUserID: "owner"}); err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&orm.WorkflowSessionStep{ID: id, TaskID: id, StepID: id, SessionID: "pause", Status: "running", LeaseToken: "lease-" + id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", srv.URL)
	session, err := GetSession(ctx, db.DB, "pause")
	if err != nil {
		t.Fatal(err)
	}
	if err := stopWorkflowSession(ctx, db.DB, nil, session, ""); err == nil {
		t.Fatal("cancellation transport failure was swallowed")
	}
	if requests != 2 {
		t.Fatalf("did not signal every executor: %d", requests)
	}
	assertStatus := func(want string) {
		t.Helper()
		s, _ := GetSession(ctx, db.DB, "pause")
		if s.Status != want {
			t.Fatalf("got %s want %s", s.Status, want)
		}
	}
	assertStatus("pausing")
	assertClock := func(frozen bool) int64 {
		t.Helper()
		// Reading far in the future must not advance a confirmed paused clock.
		run, err := tasktiming.Snapshot(ctx, db.DB, "owner", "chat", "pause", time.Now().UTC().Add(time.Hour))
		if err != nil || run == nil || (run.Timing.FinishedAt != nil) != frozen {
			t.Fatalf("clock frozen=%v: %+v %v", frozen, run, err)
		}
		return *run.Timing.ElapsedMS
	}
	assertClock(false)
	if active, err := GetActiveSession(ctx, db.DB, "chat"); err != nil || active == nil || active.ID != "pause" {
		t.Fatalf("pausing executor disappeared from active sessions: %+v %v", active, err)
	}
	s, _ := GetSession(ctx, db.DB, "pause")
	if _, err := BeginNativeControlTurn(ctx, db.DB, "owner", "chat", NativeControlCommand{SessionID: s.ID, Kind: "resume", ExpectedStateVersion: s.StateVersion}); err == nil {
		t.Fatal("resumed live executor")
	}
	if err := ConfirmNativeStop(ctx, db.DB, "a", "wrong"); err == nil {
		t.Fatal("accepted wrong receipt")
	}
	if err := ConfirmNativeStop(ctx, db.DB, "a", "lease-a"); err != nil {
		t.Fatal(err)
	}
	assertStatus("pausing")
	assertClock(false)
	if len(observed) != 1 || observed[0] != "running" {
		t.Fatalf("partial stop published a pause: %v", observed)
	}
	if err := ConfirmNativeStop(ctx, db.DB, "b", "lease-b"); err != nil {
		t.Fatal(err)
	}
	assertStatus("waiting")
	frozenElapsed := assertClock(true)
	if err := ConfirmNativeStop(ctx, db.DB, "b", "lease-b"); err != nil {
		t.Fatal(err)
	}
	if assertClock(true) != frozenElapsed {
		t.Fatal("duplicate stop acknowledgement advanced the clock")
	}
	if len(observed) != 2 || observed[1] != "paused" {
		t.Fatalf("final stop must publish once after every executor exits: %v", observed)
	}
	s, _ = GetSession(ctx, db.DB, "pause")
	view, err := displaystate.Read(db.DB, *s)
	if err != nil || view.Status != "paused" {
		t.Fatal(view, err)
	}
}

func TestPausedFinalApprovalResumesWithoutCompletingOrAcceptingReview(t *testing.T) {
	db, _ := humanCheckpoint(t, true)
	createExplicitFinalReview(t, db)
	if err := freezeRouteDecision(t.Context(), db.DB, "batch-session", "branch_b", "review-task"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("last_stopped_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	s, err := GetSession(t.Context(), db.DB, "batch-session")
	if err != nil {
		t.Fatal(err)
	}
	p, err := projectSession(t.Context(), db.DB, s)
	if err != nil {
		t.Fatal(err)
	}
	if p.Display.Status != "paused" || p.Display.ApprovalStepID != "branch_b" || p.Projection.Completed {
		t.Fatalf("pause lost pending final approval: %+v", p)
	}
	if _, err := BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", NativeControlCommand{SessionID: s.ID, Kind: "resume", ExpectedStateVersion: s.StateVersion}); err != nil {
		t.Fatal(err)
	}
	s, _ = GetSession(t.Context(), db.DB, s.ID)
	p, err = projectSession(t.Context(), db.DB, s)
	if err != nil || p.Display.Status != "waiting" || p.Display.ApprovalStepID != "branch_b" || p.Projection.Completed {
		t.Fatalf("resume bypassed final approval: %+v %v", p.Display, err)
	}
	if _, err := BeginNativeControlTurn(t.Context(), db.DB, "batch-user", "batch-conversation", NativeControlCommand{SessionID: s.ID, Kind: "approve", StepID: "branch_b", ExpectedStateVersion: s.StateVersion}); err != nil {
		t.Fatal(err)
	}
	s, _ = GetSession(t.Context(), db.DB, s.ID)
	if s.Status != "completed" {
		t.Fatalf("approved final checkpoint did not complete: %s", s.Status)
	}
}

func createExplicitFinalReview(t *testing.T, db *orm.DB) {
	t.Helper()
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("approval_mode", "dynamic").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowReviewCheckpoint{ID: "explicit-final-review", SessionID: "batch-session", StepID: "branch_b", AttemptID: "review-attempt", Status: "pending"}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestFinalOutputCompletesWithoutImplicitApproval(t *testing.T) {
	db, _ := humanCheckpoint(t, true)
	if err := freezeRouteDecision(t.Context(), db.DB, "batch-session", "branch_b", "review-task"); err != nil {
		t.Fatal(err)
	}
	session, err := GetSession(t.Context(), db.DB, "batch-session")
	if err != nil {
		t.Fatal(err)
	}
	projected, err := projectSession(t.Context(), db.DB, session)
	if err != nil || session.Status != "completed" || !projected.Projection.Completed || projected.Display.Status != "completed" || projected.Display.ApprovalStepID != "" {
		t.Fatalf("final output still requires continuation: session=%+v projection=%+v err=%v", session, projected, err)
	}
	var reviews int64
	if err := db.Model(&orm.WorkflowReviewCheckpoint{}).Count(&reviews).Error; err != nil || reviews != 0 {
		t.Fatalf("manufactured approval: %d %v", reviews, err)
	}
}
