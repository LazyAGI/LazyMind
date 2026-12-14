package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/tasktiming"
	"lazymind/core/workflow/artifactgraph"
	"lazymind/core/workflow/graphengine"
)

func TestProjectionReadsDismissedRunWithoutRestoringOrResumingIt(t *testing.T) {
	db, _ := setupBatchTransitionSession(t)
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{
		"dismissed": true, "status": "stopped",
	}).Error; err != nil {
		t.Fatal(err)
	}
	req := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/workflow-sessions/batch-session/projection", nil), map[string]string{"session_id": "batch-session"})
	rec := httptest.NewRecorder()
	GetSessionProjection(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state_version":4`) {
		t.Fatalf("historical projection=%d %s", rec.Code, rec.Body.String())
	}
	var session orm.WorkflowSession
	if err := db.First(&session, "id = ?", "batch-session").Error; err != nil {
		t.Fatal(err)
	}
	if !session.Dismissed || session.Status != "stopped" || session.StateVersion != 4 {
		t.Fatalf("read changed panel or execution state: %+v", session)
	}
}

func TestReadStepProgressKeepsHistoricalAttemptsAfterRevisionRemoval(t *testing.T) {
	db, _ := setupBatchTransitionSession(t)
	session, err := GetSession(t.Context(), db.DB, "batch-session")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&orm.WorkflowRevision{}, "id = ?", session.WorkflowRevisionID).Error; err != nil {
		t.Fatal(err)
	}
	attempts := []orm.WorkflowSessionStep{
		{ID: "search", SessionID: session.ID, StepID: "search", Attempt: 1, Status: "succeeded", Validity: "effective"},
		{ID: "screen-1", SessionID: session.ID, StepID: "screen", Attempt: 1, Status: "failed", Validity: "stale"},
		{ID: "screen-2", SessionID: session.ID, StepID: "screen", Attempt: 2, Status: "interrupted", Validity: "effective"},
		{ID: "analysis", SessionID: session.ID, StepID: "analysis", Attempt: 1, Status: "succeeded", Validity: "stale"},
	}
	for i := range attempts {
		attempts[i].CreatedAt = time.Unix(int64(i+1), 0).UTC()
	}
	if err := db.Create(&attempts).Error; err != nil {
		t.Fatal(err)
	}
	steps, err := ReadStepProgress(t.Context(), db.DB, session)
	want := []StepProgress{{StepID: "search", Status: "succeeded"}, {StepID: "screen", Status: "interrupted"}}
	if err != nil || !reflect.DeepEqual(steps, want) {
		t.Fatalf("progress=%#v, error=%v, want %#v", steps, err, want)
	}
}

func TestSuccessfulStepHandoffPreservesExecutionClock(t *testing.T) {
	for _, tc := range []struct {
		name, initial, mode, next, sibling, wantDisplay string
		wantRunning                                     bool
	}{
		{"ready successor", "active", "", "ready", "", "running", true},
		{"approval", "active", "human", "ready", "", "waiting", false},
		{"blocked successor", "active", "", "blocked", "", "failed", false},
		{"completed", "active", "", "end", "", "completed", false},
		{"failed sibling", "active", "", "ready", "failed", "failed", false},
		{"interrupted sibling", "active", "", "ready", "interrupted", "failed", false},
		{"running sibling", "active", "", "ready", "running", "running", true},
		{"stopping", "pausing", "", "ready", "", "running", true},
		{"paused", "stopped", "", "ready", "", "paused", false},
		{"not admitted", "waiting", "", "ready", "", "failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(db.AutoMigrate(&orm.TaskExecutionTiming{}, &orm.TaskAttemptTiming{}))
			graph := graphengine.CompiledStateGraph{
				SchemaVersion: graphengine.SchemaVersion, GraphHash: hash, StartRoute: "all",
				Nodes: map[string]graphengine.CompiledNode{
					"prepare": {ID: "prepare", Mode: tc.mode, Route: "all"},
					"outline": {ID: "outline", Route: "all"},
				},
				ControlEdges: []graphengine.CompiledEdge{
					{ID: "start", From: "__start__", To: "prepare"},
					{ID: "next", From: "prepare", To: "outline"},
					{ID: "end", From: "outline", To: "__end__"},
				},
			}
			if tc.next == "blocked" {
				node := graph.Nodes["outline"]
				node.Input = &graphengine.Expression{Material: "missing"}
				graph.Nodes["outline"] = node
			} else if tc.next == "end" {
				delete(graph.Nodes, "outline")
				graph.ControlEdges = graph.ControlEdges[:2]
				graph.ControlEdges[1].To = "__end__"
			}
			if tc.sibling != "" {
				graph.Nodes["sibling"] = graphengine.CompiledNode{ID: "sibling"}
				graph.ControlEdges = append(graph.ControlEdges, graphengine.CompiledEdge{ID: "sibling", From: "__start__", To: "sibling"})
				must(db.Create(&orm.WorkflowSessionStep{ID: "sibling", SessionID: "batch-session", StepID: "sibling", Status: tc.sibling, Validity: "effective"}).Error)
			}
			must(db.Model(&orm.WorkflowRevision{}).Where("id = ?", "batch-revision").Update("compiled_graph", graph.JSON()).Error)
			start := time.Now().UTC().Add(-time.Minute)
			must(db.Create(&orm.WorkflowSessionStep{ID: "prepare-attempt", TaskID: "prepare-task", SessionID: "batch-session", StepID: "prepare", Status: "succeeded", Validity: "effective", Attempt: 1, CreatedAt: start, UpdatedAt: start}).Error)
			session, err := GetSession(t.Context(), db.DB, "batch-session")
			must(err)
			session.Status = "active"
			must(tasktiming.BindWorkflow(t.Context(), db.DB, *session, start))
			updates := map[string]any{"status": tc.initial}
			if tc.initial == "stopped" {
				updates["last_stopped_at"] = time.Now().UTC()
			}
			must(db.Model(session).Updates(updates).Error)

			// Persist the real completion snapshot before the driver starts the next step.
			must(freezeRouteDecision(t.Context(), db.DB, session.ID, "prepare", "prepare-task"))
			var event orm.WorkflowEvent
			must(db.Where("session_id = ? AND event_type = ?", session.ID, "workflow.snapshot").Order("created_at DESC").First(&event).Error)
			var payload projectionResponse
			must(json.Unmarshal(event.PayloadJSON, &payload))
			if payload.Display.Status != tc.wantDisplay {
				t.Fatalf("display = %+v, want %s", payload.Display, tc.wantDisplay)
			}
			var intervals []orm.TaskExecutionTiming
			must(db.Where("workflow_session_id = ?", session.ID).Find(&intervals).Error)
			if len(intervals) != 1 || (intervals[0].FinishedAt == nil) != tc.wantRunning {
				t.Fatalf("handoff split or incorrectly stopped the clock: %+v", intervals)
			}
			if tc.name == "ready successor" {
				admitted, err := prepareContinuation(t.Context(), db.DB, session.ID)
				must(err)
				if !admitted {
					t.Fatal("successor continuation rejected")
				}
				must(db.Where("workflow_session_id = ?", session.ID).Find(&intervals).Error)
				if len(intervals) != 1 || intervals[0].FinishedAt != nil {
					t.Fatalf("continuation reopened the clock: %+v", intervals)
				}
				run, err := tasktiming.Snapshot(t.Context(), db.DB, session.CreateUserID, session.ConversationID, session.ID, start.Add(65*time.Second))
				must(err)
				if run == nil || run.Timing.ElapsedMS == nil || *run.Timing.ElapsedMS != 65000 {
					t.Fatalf("step handoff lost elapsed time: %+v", run)
				}
			}
		})
	}
}

func TestFreezeRouteDecisionRetriesContentionAtomically(t *testing.T) {
	db, _ := setupBatchTransitionSession(t)
	if db.Dialector.Name() != orm.DriverSQLite {
		t.Skip("SQLite contention regression")
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "branch-b-attempt", TaskID: "branch-b-task",
		SessionID: "batch-session", StepID: "branch_b", Attempt: 1, Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	attempts := 0
	const callback = "test:route_projection_busy"
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*orm.WorkflowEvent); ok && event.SessionID == "batch-session" {
			attempts++
			if attempts == 1 {
				tx.AddError(errors.New("database is locked (5) (SQLITE_BUSY)"))
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Callback().Create().Remove(callback) })
	if err := freezeRouteDecision(t.Context(), db.DB, "batch-session", "branch_b", "branch-b-task"); err != nil {
		t.Fatal(err)
	}
	var routes []orm.WorkflowRouteDecision
	if err := db.Where("session_id = ? AND from_step_id = ?", "batch-session", "branch_b").Find(&routes).Error; err != nil {
		t.Fatal(err)
	}
	var events int64
	if err := db.Model(&orm.WorkflowEvent{}).Where("session_id = ? AND event_type = ?", "batch-session", "workflow.snapshot").Count(&events).Error; err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || len(routes) != 1 || routes[0].Validity != "effective" || events != 1 {
		t.Fatalf("attempts=%d routes=%+v snapshots=%d", attempts, routes, events)
	}
}

func TestProjectionPreservesInputRequiredQuestion(t *testing.T) {
	db, session, now := ordinaryFixture(t)
	for i, code := range []string{"WORKFLOW_INPUT_REQUIRED", "WORKFLOW_STOPPED"} {
		row := orm.WorkflowSessionStep{
			ID: code, SessionID: session.ID, StepID: "write", Attempt: i + 1,
			Status: "canceled", Validity: "effective", TerminalCode: code,
			ResultJSON: `{"input_required":{"question":"请选择意见","request_sha256":"abc"}}`,
			CreatedAt:  now.Add(time.Duration(i) * time.Second), UpdatedAt: now,
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		ordinary, err := projectOrdinarySession(t.Context(), db.DB, &session)
		if err != nil {
			t.Fatal(err)
		}
		question := ordinary.Tasks[0].InputRequired
		if (code == "WORKFLOW_INPUT_REQUIRED" && question != "请选择意见") || (code != "WORKFLOW_INPUT_REQUIRED" && question != "") {
			t.Fatalf("ordinary waiting state for %s: %q", code, question)
		}
	}
	view, err := projectSession(t.Context(), db.DB, &session)
	if err != nil {
		t.Fatal(err)
	}
	attempts := view.AttemptHistory["write"]
	if len(attempts) != 2 {
		t.Fatalf("attempts: %#v", attempts)
	}
	var pending map[string]string
	if err := json.Unmarshal(attempts[0].InputRequired, &pending); err != nil || pending["question"] != "请选择意见" {
		t.Fatalf("pending question lost: %s (%v)", attempts[0].InputRequired, err)
	}
	if len(attempts[1].InputRequired) != 0 {
		t.Fatalf("ordinary cancellation must not expose a pending question: %s", attempts[1].InputRequired)
	}
}

func TestFreezeRouteDecisionSerializesWithArtifactInvalidation(t *testing.T) {
	db := newTestDB(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires PostgreSQL row locking")
	}
	if err := db.AutoMigrate(
		&orm.WorkflowRevision{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowInputBinding{},
	); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	graph := graphengine.CompiledStateGraph{
		SchemaVersion: graphengine.SchemaVersion, GraphHash: "route-lock-graph", StartRoute: "source-step",
		Nodes: map[string]graphengine.CompiledNode{
			"source-step": {ID: "source-step"},
			"next-step":   {ID: "next-step"},
		},
		ControlEdges: []graphengine.CompiledEdge{{From: "source-step", To: "next-step"}},
	}
	if err := db.Create(&orm.WorkflowRevision{
		ID: "route-lock-revision", WorkflowResourceID: "resource", RevisionNo: 1,
		CompiledGraph: graph.JSON(), GraphHash: graph.GraphHash,
		GraphSchemaVersion: graph.SchemaVersion, CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSession{
		ID: "route-lock-session", ConversationID: "conversation", WorkflowID: "workflow",
		WorkflowRevisionID: "route-lock-revision", GraphHash: graph.GraphHash,
		GraphSchemaVersion: graph.SchemaVersion, Status: SessionStatusActive,
		CreateUserID: "owner", CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowHumanArtifact{
		ID: "route-lock-human", SessionID: "route-lock-session", Slot: "source-material",
		ContentType: "text", Value: []byte(`{"text":"source"}`), CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	humanID := "route-lock-human"
	if err := db.Create(&orm.WorkflowSlotRevision{
		ID: "route-lock-input", SessionID: "route-lock-session", SlotID: "source-material",
		Revision: 1, Selected: true, HumanArtifactID: &humanID, Slot: "source-material",
		StepID: "input", Validity: "effective", ChangeSource: "human", CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{
		ID: "route-lock-attempt", SessionID: "route-lock-session", StepID: "source-step",
		Attempt: 1, TaskID: "route-lock-task", Status: StepStatusSucceeded, Validity: "effective",
		ProgressJSON: `{}`, ResultJSON: `{}`, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowAttemptInputBinding{
		ID: "route-lock-binding", SessionID: "route-lock-session", AttemptID: "route-lock-attempt",
		MaterialID: "source-material", MaterialRevisionID: "route-lock-input",
		SourceType: "artifact", CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}

	mutationTx := db.Begin()
	if mutationTx.Error != nil {
		t.Fatal(mutationTx.Error)
	}
	defer mutationTx.Rollback()
	if _, err := artifactgraph.LockSession(mutationTx, "route-lock-session"); err != nil {
		t.Fatal(err)
	}
	if err := artifactgraph.InvalidateConsumers(
		t.Context(), mutationTx, "route-lock-session", "route-lock-input",
	); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- freezeRouteDecision(
			t.Context(), db.DB, "route-lock-session", "source-step", "route-lock-task",
		)
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("route freeze escaped mutation Session lock: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := mutationTx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("route freeze after invalidation error = %v", err)
	}
	var attempt orm.WorkflowSessionStep
	db.First(&attempt, "id = ?", "route-lock-attempt")
	var decisions int64
	db.Model(&orm.WorkflowRouteDecision{}).Where("session_id = ? AND validity = ?", "route-lock-session", "effective").Count(&decisions)
	if attempt.Validity != "stale" || decisions != 0 {
		t.Fatalf("stale route was resurrected: attempt=%#v decisions=%d", attempt, decisions)
	}
}

func TestLoadSessionGraphFailsWhenLegacyWorkflowResourceIsMissing(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&orm.WorkflowResource{}, &orm.WorkflowRevision{}); err != nil {
		t.Fatalf("migrate revision: %v", err)
	}
	_, err := loadSessionGraph(context.Background(), db.DB, &orm.WorkflowSession{
		WorkflowID:         "workflow-a",
		WorkflowRevisionID: "missing-revision",
	})
	if err == nil || !strings.Contains(err.Error(), "missing-revision") {
		t.Fatalf("missing pinned revision must be rejected, got %v", err)
	}
}

func TestLoadSessionGraphPinsLegacySessionToCoreRevision(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&orm.WorkflowResource{}, &orm.WorkflowRevision{}); err != nil {
		t.Fatalf("migrate catalog: %v", err)
	}
	now := time.Now().UTC()
	graph := &graphengine.CompiledStateGraph{SchemaVersion: graphengine.SchemaVersion,
		GraphHash: "legacy-upgrade-hash", Nodes: map[string]graphengine.CompiledNode{}}
	if err := db.Create(&orm.WorkflowResource{ID: "resource-a", WorkflowRef: "builtin:workflow-a",
		WorkflowID: "workflow-a", Status: "active", HeadRevisionID: "revision-a", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatalf("create resource: %v", err)
	}
	if err := db.Create(&orm.WorkflowRevision{ID: "revision-a", WorkflowResourceID: "resource-a",
		CompiledGraph: graph.JSON(), GraphHash: graph.GraphHash, GraphSchemaVersion: graph.SchemaVersion, CreatedAt: now}).Error; err != nil {
		t.Fatalf("create revision: %v", err)
	}
	session := &orm.WorkflowSession{ID: "legacy-session", WorkflowID: "workflow-a"}
	if err := db.Create(session).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	loaded, err := loadSessionGraph(context.Background(), db.DB, session)
	if err != nil || loaded.GraphHash != graph.GraphHash {
		t.Fatalf("load legacy graph: graph=%#v err=%v", loaded, err)
	}
	var stored orm.WorkflowSession
	if err := db.First(&stored, "id = ?", session.ID).Error; err != nil {
		t.Fatalf("reload session: %v", err)
	}
	if stored.WorkflowRevisionID != "revision-a" || stored.GraphHash != graph.GraphHash {
		t.Fatalf("legacy session was not pinned: %#v", stored)
	}
}

func TestLoadSessionGraphRejectsSessionHashMismatch(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&orm.WorkflowRevision{}); err != nil {
		t.Fatalf("migrate revision: %v", err)
	}
	graph := &graphengine.CompiledStateGraph{
		SchemaVersion: graphengine.SchemaVersion,
		GraphHash:     "revision-hash",
		Nodes:         map[string]graphengine.CompiledNode{},
	}
	if err := db.Create(&orm.WorkflowRevision{
		ID:                 "revision-a",
		CompiledGraph:      graph.JSON(),
		GraphHash:          graph.GraphHash,
		GraphSchemaVersion: graph.SchemaVersion,
		CreatedAt:          time.Now().UTC(),
	}).Error; err != nil {
		t.Fatalf("create revision: %v", err)
	}
	_, err := loadSessionGraph(context.Background(), db.DB, &orm.WorkflowSession{
		WorkflowRevisionID: "revision-a",
		GraphHash:          "different-session-hash",
		GraphSchemaVersion: graphengine.SchemaVersion,
	})
	if err == nil || !strings.Contains(err.Error(), "session graph hash mismatch") {
		t.Fatalf("session hash mismatch must be rejected, got %v", err)
	}
}

func TestLegacySessionRejectsChangedWorkflowDefinition(t *testing.T) {
	session := &orm.WorkflowSession{GraphHash: "hash-at-task-start"}
	graph := &graphengine.CompiledStateGraph{GraphHash: "hash-after-code-change"}
	err := ensureLegacySessionGraphUnchanged(session, graph)
	var changed *workflowDefinitionChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("changed builtin graph must return typed error, got %v", err)
	}
	if changed.expected != session.GraphHash || changed.actual != graph.GraphHash {
		t.Fatalf("unexpected hash details: %#v", changed)
	}
	if !strings.Contains(changed.Error(), "请新建一个对话任务") {
		t.Fatalf("user guidance missing from error: %v", changed)
	}
}

func TestRemoveStepIDHidesExhaustedRetryTarget(t *testing.T) {
	got := removeStepID([]string{"prompt", "review"}, "prompt")
	if len(got) != 1 || got[0] != "review" {
		t.Fatalf("retryable=%v, want [review]", got)
	}
}

func TestRuntimeSnapshotUsesDeclaredProducerForStartupNameCollision(t *testing.T) {
	for _, state := range []string{"absent", "effective", "stale"} {
		t.Run(state, func(t *testing.T) {
			db, session, now := ordinaryFixture(t)
			graph, err := loadSessionGraph(t.Context(), db.DB, &session)
			if err != nil {
				t.Fatal(err)
			}
			graph.MaterialProducers = map[string]graphengine.ProducerRef{
				"normalized_mode": {Kind: "step", StepID: "write"},
				"references":      {Kind: "external"},
			}
			graph.MaterialCardinalities = map[string]string{"normalized_mode": "single", "references": "list"}
			for _, input := range []struct{ id, material string }{
				{"startup-answer", "normalized_mode"}, {"reference-a", "references"}, {"reference-b", "references"},
			} {
				if err := db.Create(&orm.WorkflowInputBinding{ID: input.id, WorkflowSessionID: session.ID,
					MaterialID: input.material, ResourceID: input.id, ResourceRevision: 1, Validity: "effective", CreatedAt: now}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if state != "absent" {
				if err := db.Create(&orm.WorkflowSlotRevision{ID: "normalized-output", SessionID: session.ID,
					SlotID: "normalized_mode", Slot: "normalized_mode", StepID: "write", Revision: 1,
					Selected: true, Validity: state, CreatedAt: now}).Error; err != nil {
					t.Fatal(err)
				}
			}
			snapshot, err := loadRuntimeSnapshot(t.Context(), db.DB, session.ID, graph)
			if err != nil {
				t.Fatal(err)
			}
			mode := graphengine.Evaluate(&graphengine.Expression{Material: "normalized_mode"}, snapshot.Materials)
			if state == "effective" {
				if !mode.Satisfied || len(mode.Witnesses) != 1 || mode.Witnesses[0].RevisionID != "normalized-output" {
					t.Fatalf("normalized output must be the sole witness: %+v", mode)
				}
				binding := attemptInputBindingFromWitness(db.DB, session.ID, "next-attempt", mode.Witnesses[0], now)
				if binding.SourceType != "artifact" || binding.MaterialRevisionID != "normalized-output" || binding.SourceRevision != "1" {
					t.Fatalf("wrong frozen input: %+v", binding)
				}
			} else if mode.Satisfied || len(mode.Witnesses) != 0 {
				t.Fatalf("startup answer must not substitute for %s output: %+v", state, mode)
			}
			refs := graphengine.Evaluate(&graphengine.Expression{Material: "references"}, snapshot.Materials)
			if !refs.Satisfied || len(refs.Witnesses) != 2 {
				t.Fatalf("external list lost bindings: %+v", refs)
			}
			var count int64
			if err := db.Model(&orm.WorkflowInputBinding{}).Where("id = ?", "startup-answer").Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("startup answer was modified: count=%d error=%v", count, err)
			}
		})
	}
}

func TestNativeTerminalHandoffCannotHideGraphCompletion(t *testing.T) {
	db, hash := setupBatchTransitionSession(t)
	graph := graphengine.CompiledStateGraph{
		SchemaVersion: graphengine.SchemaVersion, GraphHash: hash, StartRoute: "all",
		Nodes:        map[string]graphengine.CompiledNode{"finish": {ID: "finish", Route: "choice"}},
		ControlEdges: []graphengine.CompiledEdge{{From: "__start__", To: "finish"}, {From: "finish", To: "__end__", When: "Finish"}},
	}
	if err := db.Model(&orm.WorkflowRevision{}).Where("id = ?", "batch-revision").Update("compiled_graph", graph.JSON()).Error; err != nil {
		t.Fatal(err)
	}
	session, err := GetSession(t.Context(), db.DB, "batch-session")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(session).Updates(map[string]any{"status": "waiting", "controller_host": "lazymind", "trigger_history_id": "completed-turn"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.ChatHistory{ID: "completed-turn", ConversationID: session.ConversationID, RunStatus: "completed"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "finish-attempt", SessionID: session.ID, StepID: "finish", TaskID: "finish-task", Status: "succeeded", Validity: "effective", Attempt: 1}).Error; err != nil {
		t.Fatal(err)
	}
	projected, err := projectSession(t.Context(), db.DB, session)
	if err != nil {
		t.Fatal(err)
	}
	if !projected.Projection.Completed || projected.Display.Status != "completed" {
		t.Fatalf("terminal projection: %+v", projected)
	}
	if err := reconcileRunStatus(t.Context(), db.DB, session); err != nil {
		t.Fatal(err)
	}
	if session.Status != "completed" {
		t.Fatalf("session status = %s", session.Status)
	}
}

func TestProjectionCountsExpandedPublicFiles(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%v", native), func(t *testing.T) {
			db, session, now := ordinaryFixture(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			graph, err := loadSessionGraph(t.Context(), db.DB, &session)
			must(err)
			graph.MaterialTypes["report"] = "file_list"
			must(db.Model(&orm.WorkflowRevision{}).Where("id = ?", session.WorkflowRevisionID).Update("compiled_graph", graph.JSON()).Error)
			row := orm.WorkflowSessionStep{ID: "files-attempt", SessionID: session.ID, StepID: "write", TaskID: "files-task", Attempt: 1, Status: "succeeded", Validity: "effective", CreatedAt: now, UpdatedAt: now}
			must(db.Create(&row).Error)
			value := json.RawMessage(`{"paths":["https://example.com/a.csv","https://example.com/b.png"]}`)
			var seq *int
			want := int64(2)
			if native {
				one := 1
				seq = &one
				must(db.Create(&orm.SubAgentTask{ID: row.TaskID, ConversationID: session.ConversationID, ExecutionID: "current", Status: "succeeded", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`), CreatedAt: now, UpdatedAt: now}).Error)
				for _, artifact := range []orm.SubAgentArtifact{
					{ID: "files", Slot: "report", ContentType: "file_list", Value: value, ExecutionID: "current"},
					{ID: "note", Slot: "note", ContentType: "text", Value: json.RawMessage(`{"text":"Public unbound note"}`), ExecutionID: "current"},
					{ID: "hidden", Slot: "hidden", ContentType: "text", Value: json.RawMessage(`{"text":"Hidden"}`), Hidden: true, ExecutionID: "current"},
					{ID: "old", Slot: "old", ContentType: "text", Value: json.RawMessage(`{"text":"Previous execution"}`), ExecutionID: "previous"},
					{ID: "unsupported", Slot: "unsupported", ContentType: "opaque", Value: json.RawMessage(`{"text":"Internal format"}`), ExecutionID: "current"},
				} {
					artifact.TaskID, artifact.Seq, artifact.CreatedAt = row.TaskID, 1, now
					must(db.Create(&artifact).Error)
				}
				want++
			}
			must(db.Create(&orm.WorkflowSlotRevision{ID: "files-revision", SessionID: session.ID, StepID: row.StepID, Attempt: row.Attempt, ProducerAttemptID: row.ID, SlotID: "report", Slot: "report", ArtifactSeq: seq, Revision: 1, Selected: true, Validity: "effective", ContentSnapshot: value, CreatedAt: now}).Error)
			ordinary, err := projectOrdinarySession(t.Context(), db.DB, &session)
			must(err)
			projection, err := projectSession(t.Context(), db.DB, &session)
			must(err)
			if count := projection.AttemptHistory["write"][0].ArtifactCount; count != want || count != int64(len(ordinary.Tasks[0].StageArtifacts)) {
				t.Fatalf("graph=%d public task=%d want=%d", count, len(ordinary.Tasks[0].StageArtifacts), want)
			}
		})
	}
}
