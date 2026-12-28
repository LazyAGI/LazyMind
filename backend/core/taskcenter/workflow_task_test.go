package taskcenter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/graphengine"
)

func TestHistoricalBackgroundTaskResolvesWorkflowStepsAndStatus(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.Conversation{}, &orm.UserSchedule{},
		&orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.SubAgentTask{}, &orm.SubAgentArtifact{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	now := time.Now().UTC().Add(-time.Minute)
	finished := now.Add(30 * time.Second)
	conversation := orm.Conversation{ID: "conv", BaseModel: orm.BaseModel{CreateUserID: "owner", CreatedAt: now, UpdatedAt: now}}
	task := orm.TaskCenterTask{ID: "background", UserID: "owner", ConversationID: "conv", TaskType: "background_chat",
		Status: "succeeded", CreatedAt: now, UpdatedAt: finished, FinishedAt: &finished}
	session := orm.WorkflowSession{ID: "writer", ConversationID: "conv", CreateUserID: "owner", WorkflowID: "writer",
		Status: "waiting", CreatedAt: now.Add(10 * time.Second), UpdatedAt: now.Add(20 * time.Second)}
	step := orm.WorkflowSessionStep{ID: "prepare-attempt", SessionID: "writer", StepID: "prepare", TaskID: "prepare-task",
		Status: "succeeded", CreatedAt: now, UpdatedAt: now}
	for _, value := range []any{&conversation, &task, &session, &step} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/task-center/tasks?status=failed", "/task-center/workbench", "/task-center/tasks/background"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-User-Id", "owner")
		rec := httptest.NewRecorder()
		var got taskResponse
		if path == "/task-center/tasks?status=failed" {
			ListTasks(rec, req)
			var response struct {
				Items  []taskResponse `json:"items"`
				Counts map[string]int `json:"status_counts"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if len(response.Items) != 1 || response.Counts["failed"] != 1 {
				t.Fatalf("non-approval waiting must be failed: %s", rec.Body.String())
			}
			got = response.Items[0]
		} else if path == "/task-center/workbench" {
			Workbench(rec, req)
			var response struct {
				Groups map[string]*workbenchGroup `json:"groups"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			group := response.Groups["failed"]
			if group == nil || group.Total != 1 || len(group.Items) != 1 {
				t.Fatalf("workbench must use live workflow state: %s", rec.Body.String())
			}
			got = group.Items[0]
		} else {
			GetTaskByID(rec, req)
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		if rec.Code != http.StatusOK || got.WorkflowSessionID == nil || *got.WorkflowSessionID != "writer" ||
			got.Status != "failed" || got.FinishedAt == nil || len(got.Steps) != 1 || got.Steps[0].StepID != "prepare" {
			t.Fatalf("%s: incorrect task detail: %#v", path, got)
		}
	}
	var stored orm.TaskCenterTask
	if err := db.First(&stored, "id = ?", task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.WorkflowSessionID != nil || stored.Status != "succeeded" {
		t.Fatal("read-time compatibility must not rewrite historical tasks")
	}
}

func TestNextStepHandoffBelongsToAttentionWithoutApproval(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.SubAgentTask{})
	now := time.Now().UTC()
	session := orm.WorkflowSession{ID: "handoff", ConversationID: "chat", CreateUserID: "owner", ControllerHost: "lazymind", WorkflowMode: "dynamic", Status: "waiting", CreatedAt: now, UpdatedAt: now}
	step := orm.WorkflowSessionStep{ID: "done", SessionID: session.ID, StepID: "analysis", TaskID: "step-task", Status: "succeeded", Validity: "effective", CreatedAt: now}
	worker := orm.SubAgentTask{ID: "step-task", ConversationID: "chat", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`), Params: json.RawMessage(`{"hand_off":true,"workflow_mode":"dynamic","session_id":"handoff","step_id":"analysis"}`)}
	for _, value := range []any{&session, &step, &worker} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	task := orm.TaskCenterTask{ID: "task", UserID: "owner", ConversationID: "chat", WorkflowSessionID: &session.ID, TaskType: "workflow_run", Status: "waiting", CreatedAt: now}
	got, err := resolveTaskForResponse(t.Context(), db.DB, task)
	if err != nil || got.Status != "pending" || workbenchCategory(got, now) != "attention" || !taskMatchesStatusFilter(got.Status, "attention") {
		t.Fatalf("ordinary handoff mislabeled: %+v %v", got, err)
	}
}

func TestHistoricalWorkflowMatchingDoesNotStealOtherRuns(t *testing.T) {
	for _, scenario := range []string{"before", "after", "other_owner", "next_task", "already_linked", "ambiguous", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.WorkflowSession{})
			now := time.Now().UTC().Add(-time.Minute)
			finished := now.Add(30 * time.Second)
			task := orm.TaskCenterTask{ID: "background", UserID: "owner", ConversationID: "conv", TaskType: "background_chat",
				Status: "succeeded", CreatedAt: now, UpdatedAt: finished, FinishedAt: &finished}
			session := orm.WorkflowSession{ID: "writer", ConversationID: "conv", CreateUserID: "owner", WorkflowID: "writer",
				Status: "waiting", CreatedAt: now.Add(10 * time.Second), UpdatedAt: now}
			switch scenario {
			case "before":
				session.CreatedAt = now.Add(-time.Second)
			case "after":
				session.CreatedAt = finished.Add(time.Second)
			case "other_owner":
				session.CreateUserID = "someone-else"
			case "canceled":
				task.Status = "canceled"
			case "next_task":
				task.FinishedAt = nil
				other := task
				other.ID = "next"
				other.CreatedAt = now.Add(time.Second)
				if err := db.Create(&other).Error; err != nil {
					t.Fatal(err)
				}
			case "already_linked":
				other := task
				other.ID = "linked"
				other.WorkflowSessionID = &session.ID
				other.CreatedAt = session.CreatedAt
				if err := db.Create(&other).Error; err != nil {
					t.Fatal(err)
				}
			case "ambiguous":
				other := session
				other.ID = "second-workflow"
				if err := db.Create(&other).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Create(&task).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&session).Error; err != nil {
				t.Fatal(err)
			}
			got, err := resolveTaskForResponse(context.Background(), db.DB, task)
			if err != nil {
				t.Fatal(err)
			}
			if got.WorkflowSessionID != nil || got.Status != task.Status {
				t.Fatalf("incorrect association in %s: %#v", scenario, got)
			}
		})
	}
}

func TestLinkedTaskUsesWorkflowLifecycleWithoutRevivingCanceledTasks(t *testing.T) {
	for _, sample := range []struct{ task, workflow, want string }{
		{"succeeded", "waiting", "running"}, {"succeeded", "active", "running"},
		{"running", "completed", "succeeded"}, {"running", "failed", "failed"},
		{"running", "stopped", "paused"}, {"canceled", "active", "canceled"},
	} {
		t.Run(sample.task+"_"+sample.workflow, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.WorkflowSession{}, &orm.WorkflowSessionStep{})
			now := time.Now().UTC()
			session := orm.WorkflowSession{ID: "writer", ConversationID: "conv", CreateUserID: "owner", WorkflowID: "writer",
				Status: sample.workflow, CreatedAt: now.Add(-time.Minute), UpdatedAt: now}
			if err := db.Create(&session).Error; err != nil {
				t.Fatal(err)
			}
			task := orm.TaskCenterTask{ID: "background", UserID: "owner", ConversationID: "conv", TaskType: "background_chat",
				WorkflowSessionID: &session.ID, Status: sample.task, CreatedAt: session.CreatedAt, UpdatedAt: now, FinishedAt: &now}
			got, err := resolveTaskForResponse(t.Context(), db.DB, task)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != sample.want {
				t.Fatalf("status=%q want=%q", got.Status, sample.want)
			}
			if !isTerminal(got.Status) && got.FinishedAt != nil {
				t.Fatal("unfinished workflow must not have a finish time")
			}
		})
	}
}

func TestLinkedTaskUsesDurableSessionStatusWhenHistoricalRevisionWasRemoved(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.WorkflowRevision{})
	now := time.Now().UTC()
	session := orm.WorkflowSession{
		ID: "historical-session", ConversationID: "conv", CreateUserID: "owner", WorkflowID: "removed-workflow",
		WorkflowRevisionID: "removed-revision", Status: "waiting", CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{
		ID: "completed-step", SessionID: session.ID, StepID: "review", TaskID: "task", Attempt: 1,
		Status: "succeeded", Validity: "effective", CreatedAt: now.Add(-time.Second), UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	task := orm.TaskCenterTask{
		ID: "historical-task", UserID: "owner", ConversationID: "conv", TaskType: "workflow_run",
		WorkflowSessionID: &session.ID, Status: "running", CreatedAt: session.CreatedAt, UpdatedAt: session.CreatedAt,
	}
	got, err := resolveTaskForResponse(t.Context(), db.DB, task)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "waiting" {
		t.Fatalf("status=%q want waiting", got.Status)
	}
}

func TestStoppedWorkflowIsPausedUntilExplicitRetry(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.Conversation{}, &orm.UserSchedule{},
		&orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.SubAgentTask{}, &orm.SubAgentArtifact{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	now := time.Now().UTC().Add(-time.Minute)
	session := orm.WorkflowSession{ID: "stopped-workflow", ConversationID: "conv", CreateUserID: "owner", WorkflowID: "writer", Status: "waiting", CreatedAt: now, UpdatedAt: now}
	task := orm.TaskCenterTask{ID: "stopped-task", UserID: "owner", ConversationID: "conv", TaskType: "workflow_run", WorkflowSessionID: &session.ID, Status: "running", CreatedAt: now, UpdatedAt: now}
	conversation := orm.Conversation{ID: "conv", BaseModel: orm.BaseModel{CreateUserID: "owner"}}
	stopped := orm.WorkflowSessionStep{ID: "stopped-attempt", SessionID: session.ID, StepID: "write", TaskID: "subtask", Attempt: 1, Status: "interrupted", TerminalCode: "WORKFLOW_STOPPED", CreatedAt: now, UpdatedAt: now}
	for _, value := range []any{&session, &task, &conversation, &stopped} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, filter := range []string{"waiting", "paused"} {
		req := httptest.NewRequest(http.MethodGet, "/task-center/tasks?status="+filter, nil)
		req.Header.Set("X-User-Id", "owner")
		rec := httptest.NewRecorder()
		ListTasks(rec, req)
		var response struct {
			Items  []taskResponse `json:"items"`
			Counts map[string]int `json:"status_counts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || response.Counts["waiting"] != 0 || response.Counts["paused"] != 1 || response.Counts["canceled"] != 0 {
			t.Fatalf("%s: %s", filter, rec.Body.String())
		}
		if filter == "waiting" && len(response.Items) != 0 {
			t.Fatal("stopped workflow leaked into approvals")
		}
		if filter == "paused" && (len(response.Items) != 1 || response.Items[0].FinishedAt != nil) {
			t.Fatal("paused workflow must remain resumable")
		}
	}
	// Read-time status must not permanently cancel the resumable workflow task.
	var persisted orm.TaskCenterTask
	if err := db.First(&persisted, "id = ?", task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.Status != "running" {
		t.Fatalf("read mutated stored task to %q", persisted.Status)
	}
	// An untouched parallel branch retains the earlier stop after retrying write.
	stoppedBranch := stopped
	stoppedBranch.ID, stoppedBranch.StepID, stoppedBranch.TaskID = "stopped-branch", "outline", "outline-task"
	if err := db.Create(&stoppedBranch).Error; err != nil {
		t.Fatal(err)
	}
	// Explicit retry creates a newer attempt; old cancellation must not mask it.
	retry := stopped
	retry.ID = "retry-attempt"
	retry.TaskID = "retry-task"
	retry.Attempt = 2
	retry.Status = "running"
	retry.TerminalCode = ""
	retry.CreatedAt = now.Add(time.Second)
	if err := db.Create(&retry).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&session).Update("status", "active").Error; err != nil {
		t.Fatal(err)
	}
	if got, err := resolveTaskForResponse(t.Context(), db.DB, task); err != nil || got.Status != "running" {
		t.Fatalf("retry status=%s", got.Status)
	}
	if err := db.Model(&retry).Update("status", "succeeded").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&session).Update("status", "waiting").Error; err != nil {
		t.Fatal(err)
	}
	if got, err := resolveTaskForResponse(t.Context(), db.DB, task); err != nil || got.Status != "failed" {
		t.Fatalf("waiting without an approval checkpoint status=%s error=%v", got.Status, err)
	}
}

func TestRecoverExternalWorkflowTasksPreservesOwnerAndArchivedRecords(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.WorkflowSession{})
	now := time.Now().UTC()
	for _, session := range []orm.WorkflowSession{
		{ID: "visible", CreateUserID: "owner", OriginHost: "external-agent", ControllerHost: "external-agent", IntentContext: `{"text":"四页论文总结\n参数"}`, Status: "completed", CreatedAt: now, UpdatedAt: now},
		{ID: "other", CreateUserID: "other", OriginHost: "external-agent", ControllerHost: "external-agent", CreatedAt: now, UpdatedAt: now},
		{ID: "dismissed", CreateUserID: "owner", OriginHost: "external-agent", ControllerHost: "external-agent", Dismissed: true, CreatedAt: now, UpdatedAt: now},
		{ID: "archived", CreateUserID: "owner", OriginHost: "external-agent", ControllerHost: "external-agent", CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
	}
	archived := "archived"
	if err := db.Create(&orm.TaskCenterTask{ID: "old-task", UserID: "owner", WorkflowSessionID: &archived, TaskType: "workflow_run", Status: "succeeded", ArchivedAt: &now, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	// An unrelated conversation-free trigger must not be claimed by recovery.
	if err := db.Create(&orm.TaskCenterTask{ID: "trigger", UserID: "owner", TaskType: "scheduled", Status: "running", CreatedAt: now.Add(-time.Minute), UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := RecoverExternalWorkflowTasks(t.Context(), db.DB, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	var tasks []orm.TaskCenterTask
	if err := db.Find(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 {
		t.Fatalf("unexpected task recovery: %#v", tasks)
	}
	var found bool
	for _, task := range tasks {
		if task.ID == "trigger" && task.WorkflowSessionID != nil {
			t.Fatal("unrelated trigger was claimed")
		}
		if task.WorkflowSessionID != nil && *task.WorkflowSessionID == "visible" {
			found = true
			if task.ConversationID != "" || task.Title == nil || *task.Title != "四页论文总结" {
				t.Fatalf("invalid recovered task: %#v", task)
			}
		}
	}
	if !found {
		t.Fatal("historical external run was not recovered")
	}
}

func TestWorkflowInputCheckpointBelongsToAttention(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.WorkflowRevision{}, &orm.WorkflowApprovalPreference{}, &orm.WorkflowReviewCheckpoint{}, &orm.WorkflowSlotRevision{})
	now := time.Now().UTC()
	session := orm.WorkflowSession{ID: "input-session", ConversationID: "conv", CreateUserID: "owner", WorkflowID: "workflow", WorkflowRevisionID: "revision", ControllerHost: "lazymind", Status: "active", CreatedAt: now, UpdatedAt: now}
	graph := graphengine.CompiledStateGraph{Nodes: map[string]graphengine.CompiledNode{"collect": {ID: "collect", Mode: "auto"}}, Runtime: graphengine.RuntimePolicy{InputCheckpoint: &graphengine.InputCheckpoint{AfterStep: "collect", BeforeSteps: []string{"outline"}, Slot: "questions"}}}
	for _, row := range []any{&session, &orm.WorkflowRevision{ID: "revision", CompiledGraph: graph.JSON()}, &orm.WorkflowSessionStep{ID: "attempt", SessionID: session.ID, StepID: "collect", Status: "succeeded", Validity: "effective", CreatedAt: now}, &orm.WorkflowSlotRevision{ID: "slot", SessionID: session.ID, SlotID: "questions", Slot: "questions", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`{"checkpoint_token":"card","questions":[{"text":"Date?"}]}`)}} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	task := orm.TaskCenterTask{ID: "task", UserID: "owner", ConversationID: "conv", WorkflowSessionID: &session.ID, Status: "running", TaskType: "workflow_run", CreatedAt: now}
	got, err := resolveTaskForResponse(context.Background(), db.DB, task)
	if err != nil || got.Status != "waiting_input" || !taskMatchesStatusFilter(got.Status, "attention") || workbenchCategory(got, now) != "attention" {
		t.Fatalf("input task must belong to attention: %+v err=%v", got, err)
	}
}

func TestWorkflowQuestionAndScheduleDependencyInTaskCenter(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.Conversation{}, &orm.UserSchedule{}, &orm.ChatHistory{},
		&orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.SubAgentTask{}, &orm.SubAgentArtifact{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	now := time.Now().UTC()
	session := orm.WorkflowSession{ID: "ppt", ConversationID: "chat", CreateUserID: "owner", ControllerHost: "lazymind", WorkflowMode: "dynamic", Status: "active", TriggerHistoryID: "card", CurrentStepID: "collect", CreatedAt: now, UpdatedAt: now}
	for _, row := range []any{
		&session,
		&orm.ChatHistory{ID: "card", ConversationID: "chat", Seq: 1, RunStatus: "completed", Ext: json.RawMessage(`{"ask_pending":{"ask_id":"materials","questions":[{"text":"补充素材？"}]}}`)},
		&orm.TaskCenterTask{ID: "workflow", UserID: "owner", TaskType: "workflow_run", ConversationID: "chat", WorkflowSessionID: &session.ID, Status: "running", CreatedAt: now},
		&orm.TaskCenterTask{ID: "schedule", UserID: "owner", TaskType: "scheduled", Status: "waiting_inputs", CreatedAt: now.Add(-time.Minute)},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	get := func(handler http.HandlerFunc, path string, dst any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/task-center/"+path, nil)
		req.Header.Set("X-User-Id", "owner")
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	var list struct {
		Items  []taskResponse
		Total  int
		Counts map[string]int `json:"status_counts"`
	}
	get(ListTasks, "tasks?status=attention", &list)
	if list.Total != 2 || len(list.Items) != 2 || list.Items[0].Status != "waiting_input" || list.Items[1].Status != "waiting_inputs" ||
		list.Counts["all"] != 2 || list.Counts["waiting_input"] != 1 || list.Counts["waiting_inputs"] != 1 || list.Counts["running"] != 0 {
		t.Fatalf("attention list: %+v", list)
	}
	var detail taskResponse
	get(GetTaskByID, "tasks/workflow", &detail)
	if detail.Status != "waiting_input" || detail.WaitingReason != "" {
		t.Fatalf("detail: %+v", detail)
	}
	var board struct{ Groups map[string]workbenchGroup }
	get(Workbench, "workbench", &board)
	group := board.Groups["attention"]
	if group.Total != 2 || len(group.Items) != 2 || group.Items[0].Status != "waiting_input" || group.Items[1].Status != "waiting_inputs" || board.Groups["running"].Total != 0 {
		t.Fatalf("workbench: %+v", board)
	}
	// A later turn retires the old question. The handoff still needs attention.
	if err := db.Create(&orm.ChatHistory{ID: "newer", ConversationID: "chat", Seq: 2, RunStatus: "completed"}).Error; err != nil {
		t.Fatal(err)
	}
	get(ListTasks, "tasks?status=attention", &list)
	if list.Total != 2 || len(list.Items) != 2 || list.Items[0].Status != "pending" || list.Counts["pending"] != 1 || list.Counts["waiting_input"] != 0 || list.Counts["waiting_inputs"] != 1 {
		t.Fatalf("stale question: %+v", list)
	}
}
