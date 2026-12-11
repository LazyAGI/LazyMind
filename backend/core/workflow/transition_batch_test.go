package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

func TestAttemptInputBindingIDFitsSchema(t *testing.T) {
	id := newAttemptInputBindingID()
	if len(id) > 36 {
		t.Fatalf("input binding ID length = %d, exceeds varchar(36): %q", len(id), id)
	}
	if !strings.HasPrefix(id, "pib_") {
		t.Fatalf("input binding ID has unexpected prefix: %q", id)
	}
}

func TestMergeAttemptWitnessesDeduplicatesOnlyExactBindings(t *testing.T) {
	merged := mergeAttemptWitnesses(
		[]graphengine.Witness{
			{MaterialID: "source", RevisionID: "revision-1"},
			{MaterialID: "source", RevisionID: "revision-2"},
		},
		[]graphengine.Witness{
			{MaterialID: "source", RevisionID: "revision-1"},
			{MaterialID: "source", RevisionID: "revision-1", BindAs: "fallback"},
		},
	)
	if len(merged) != 3 {
		t.Fatalf("merged witnesses = %#v, want three distinct bindings", merged)
	}
	if merged[0].RevisionID != "revision-1" || merged[1].RevisionID != "revision-2" || merged[2].BindAs != "fallback" {
		t.Fatalf("merge must preserve stable order and distinct aliases: %#v", merged)
	}
}

func setupBatchTransitionSession(t *testing.T) (*orm.DB, string) {
	t.Helper()
	db := newTestDB(t)
	if err := db.AutoMigrate(
		&orm.Conversation{},
		&orm.ChatHistory{},
		&orm.TaskCenterTask{},
		&orm.WorkflowRevision{},
		&orm.WorkflowInputBinding{},
		&orm.WorkflowAttemptInputBinding{},
		&orm.WorkflowApprovalPreference{},
		&orm.WorkflowRouteDecision{},
		&orm.WorkflowTransitionCommand{},
		&orm.WorkflowOutbox{},
		&orm.WorkflowEvent{},
	); err != nil {
		t.Fatalf("migrate batch transition tables: %v", err)
	}
	graph := &graphengine.CompiledStateGraph{
		SchemaVersion: graphengine.SchemaVersion,
		GraphHash:     "batch-graph-hash",
		StartRoute:    "all",
		Nodes: map[string]graphengine.CompiledNode{
			"branch_b":  {ID: "branch_b", Route: "all"},
			"branch_c":  {ID: "branch_c", Route: "all"},
			"blocked_d": {ID: "blocked_d", Route: "all", Input: &graphengine.Expression{Material: "missing_material"}},
		},
		ControlEdges: []graphengine.CompiledEdge{
			{ID: "start-b", From: "__start__", To: "branch_b"},
			{ID: "start-c", From: "__start__", To: "branch_c"},
			{ID: "start-d", From: "__start__", To: "blocked_d"},
		},
		MaterialProducers: map[string]graphengine.ProducerRef{
			"missing_material": {Kind: "external"},
		},
	}
	now := time.Now().UTC()
	if err := db.Create(&orm.WorkflowRevision{
		ID: "batch-revision", WorkflowResourceID: "batch-resource", RevisionNo: 1,
		TreeHash: "batch-tree", CompiledGraph: graph.JSON(), GraphHash: graph.GraphHash,
		GraphSchemaVersion: graph.SchemaVersion, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create compiled revision: %v", err)
	}
	if _, err := CreateSession(context.Background(), db.DB, CreateSessionInput{
		SessionID: "batch-session", ConversationID: "batch-conversation", WorkflowID: "batch-plugin",
		WorkflowRevisionID: "batch-revision", CreateUserID: "batch-user",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{
		"state_version": 4, "graph_hash": graph.GraphHash, "graph_schema_version": graph.SchemaVersion,
	}).Error; err != nil {
		t.Fatalf("pin graph: %v", err)
	}
	return db, graph.GraphHash
}

func putRevisionWorkflowYAML(t *testing.T, db *orm.DB, revisionID, body string) {
	t.Helper()
	content := []byte(body)
	hash := "yaml-" + revisionID
	if err := db.Create(&orm.WorkflowBlob{Hash: hash, Size: int64(len(content)), Content: content, CreatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowRevisionEntry{RevisionID: revisionID, Path: "workflow.yaml",
		EntryType: "file", BlobHash: &hash, Size: int64(len(content))}).Error; err != nil {
		t.Fatal(err)
	}
}

func beginControlledExternalStep(t *testing.T, db *orm.DB, tools []string, yamlBody string) WorkflowControlResult {
	t.Helper()
	if err := db.AutoMigrate(&orm.WorkflowReviewCheckpoint{}, &orm.WorkflowHostAction{}, &orm.WorkflowCommand{}, &orm.WorkflowRevisionEntry{}, &orm.WorkflowBlob{}); err != nil {
		t.Fatal(err)
	}
	putRevisionWorkflowYAML(t, db, "batch-revision", yamlBody)
	var revision orm.WorkflowRevision
	db.First(&revision, "id = ?", "batch-revision")
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
		t.Fatal(err)
	}
	node := graph.Nodes["branch_b"]
	node.LegacyTools = tools
	graph.Nodes["branch_b"] = node
	if err := db.Model(&revision).Update("compiled_graph", graph.JSON()).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{"control_protocol": "workflow.control.v1", "controller_host": "external-agent"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "prior-native", SessionID: "batch-session", StepID: "branch_c", TaskID: "prior-task", Status: "succeeded", ExecutorHost: "lazymind"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowHostAction{ID: "prior-notification", SessionID: "batch-session", Kind: "continue", ExecutionID: "prior-native", Status: "accepted"}).Error; err != nil {
		t.Fatal(err)
	}
	oldDB, oldState := store.DB(), store.State()
	store.Init(db.DB, db.DB, nil)
	t.Cleanup(func() { store.Init(oldDB, oldDB, oldState) })
	result, err := (WorkflowControlService{DB: db.DB}).Execute(context.Background(), "batch-user", "batch-session", WorkflowControlCommand{CommandID: "host-begin", Kind: "begin", StepID: "branch_b", StateVersion: 4})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func runBatchTransition(t *testing.T, db *orm.DB, graphHash, operation string, targets []map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	oldDB, oldState := store.DB(), store.State()
	store.Init(db.DB, db.DB, nil)
	t.Cleanup(func() { store.Init(oldDB, oldDB, oldState) })

	algo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(algo.Close)
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", algo.URL)

	body, _ := json.Marshal(map[string]any{
		"command_id": "batch-command-" + targets[0]["target_step_id"].(string),
		"operation":  operation, "expected_state_version": 4, "graph_hash": graphHash,
		"targets": targets, "workflow_mode": "dynamic",
	})
	req := httptest.NewRequest(http.MethodPost, "/internal/workflow-sessions/batch-session:transition", bytes.NewReader(body))
	req = mux.SetURLVars(req, map[string]string{"session_id": "batch-session"})
	w := httptest.NewRecorder()
	TransitionWorkflowSession(w, req)
	var envelope map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v body=%s", err, w.Body.String())
	}
	data, _ := envelope["data"].(map[string]any)
	return w, data
}

func TestBatchTransitionAcceptsAllReadyTargetsAtomically(t *testing.T) {
	db, graphHash := setupBatchTransitionSession(t)
	w, data := runBatchTransition(t, db, graphHash, "execute_batch", []map[string]any{
		{"target_step_id": "branch_b", "task_id": "batch-task-b", "objective": "run b", "user_input": "run b"},
		{"target_step_id": "branch_c", "task_id": "batch-task-c", "objective": "run c", "user_input": "run c"},
	})
	if w.Code != http.StatusOK || data["accepted"] != true {
		t.Fatalf("batch rejected: status=%d body=%s", w.Code, w.Body.String())
	}
	var session orm.WorkflowSession
	if err := db.Where("id = ?", "batch-session").First(&session).Error; err != nil {
		t.Fatalf("load session: %v", err)
	}
	if session.StateVersion != 5 {
		t.Fatalf("state version=%d, want one increment to 5", session.StateVersion)
	}
	var attempts int64
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id = ?", session.ID).Count(&attempts).Error; err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts=%d, want 2", attempts)
	}
	if tasks, ok := data["tasks"].([]any); !ok || len(tasks) != 2 {
		t.Fatalf("response tasks=%#v, want 2", data["tasks"])
	}
}

func TestTransitionUsesWorkflowModeLockedAtSessionCreation(t *testing.T) {
	db, graphHash := setupBatchTransitionSession(t)
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").
		Update("workflow_mode", "auto").Error; err != nil {
		t.Fatal(err)
	}
	w, data := runBatchTransition(t, db, graphHash, "execute", []map[string]any{
		{"target_step_id": "branch_b", "task_id": "batch-task-locked-mode", "objective": "run b"},
	})
	if w.Code != http.StatusOK || data["accepted"] != true {
		t.Fatalf("transition rejected: status=%d body=%s", w.Code, w.Body.String())
	}
	var task orm.SubAgentTask
	if err := db.Where("id = ?", "batch-task-locked-mode").First(&task).Error; err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(task.Params, &params); err != nil {
		t.Fatal(err)
	}
	if params["workflow_mode"] != "auto" {
		t.Fatalf("workflow_mode=%v, want immutable session mode auto", params["workflow_mode"])
	}
}

func TestAutomaticRetryRetainsCurrentEdit(t *testing.T) {
	db, graphHash := setupBatchTransitionSession(t)
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").
		Update("intent_context", `{"text":"生成8页深色科研PPT"}`).Error; err != nil {
		t.Fatal(err)
	}
	previous, err := CreateSessionStep(t.Context(), db.DB, "batch-session", "branch_b", "failed-edit", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&previous).Update("status", StepStatusFailed).Error; err != nil {
		t.Fatal(err)
	}
	edit := "我不喜欢黑底ppt 给我换成 白底黑字"
	params, _ := json.Marshal(map[string]string{
		"current_user_input": edit, "launch_user_input": "生成8页深色科研PPT", "retry_hint": "只修改配色，保留内容、页数和讲稿",
	})
	if err := db.Create(&orm.SubAgentTask{ID: "failed-edit", ConversationID: "batch-conversation",
		AgentType: "workflow_step", Title: "edit", Objective: edit, Mode: "manual", Status: "failed",
		Params: params, InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatal(err)
	}
	diagnostic := "FAILAttempt 2 failed with provider 503"
	w, data := runBatchTransition(t, db, graphHash, "retry", []map[string]any{
		{"target_step_id": "branch_b", "task_id": "retry-edit", "user_input": diagnostic},
	})
	if w.Code != http.StatusOK || data["accepted"] != true {
		t.Fatalf("retry rejected: status=%d body=%s", w.Code, w.Body.String())
	}
	var task orm.SubAgentTask
	if err := db.First(&task, "id = ?", "retry-edit").Error; err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(task.Params, &got); err != nil {
		t.Fatal(err)
	}
	if got["current_user_input"] != edit || got["launch_user_input"] != "生成8页深色科研PPT" {
		t.Fatalf("retry lost current/launch identity: %#v", got)
	}
	if !containsAll(got["retry_hint"].(string), edit, diagnostic, "保留内容、页数和讲稿") {
		t.Fatalf("retry lost scope or diagnostics: %v", got["retry_hint"])
	}
	if got["retry_existing_outputs"] != true {
		t.Fatalf("automatic retry must allow validated output recovery: %#v", got)
	}
}

func TestExecuteStaleStepPreservesLaunchIntent(t *testing.T) {
	db, graphHash := setupBatchTransitionSession(t)
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").
		Update("intent_context", `{"text":"写一篇克苏鲁小说"}`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{
		ID: "stale-branch-b", SessionID: "batch-session", StepID: "branch_b", Attempt: 1,
		TaskID: "stale-task-b", Status: StepStatusSucceeded, Validity: "stale",
	}).Error; err != nil {
		t.Fatal(err)
	}

	w, data := runBatchTransition(t, db, graphHash, "execute", []map[string]any{
		{"target_step_id": "branch_b", "task_id": "rerun-task-b", "user_input": "回退到大纲，需要包含二级标题"},
	})
	if w.Code != http.StatusOK || data["accepted"] != true {
		t.Fatalf("stale transition rejected: status=%d body=%s", w.Code, w.Body.String())
	}
	var task orm.SubAgentTask
	if err := db.Where("id = ?", "rerun-task-b").First(&task).Error; err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(task.Params, &params); err != nil {
		t.Fatal(err)
	}
	if params["user_input"] != "写一篇克苏鲁小说" {
		t.Fatalf("user_input=%v, want launch intent", params["user_input"])
	}
	if params["launch_user_input"] != "写一篇克苏鲁小说" || params["current_user_input"] != "回退到大纲，需要包含二级标题" {
		t.Fatalf("lost launch/current request identity: %#v", params)
	}
	if params["rebuild_stale_outputs"] != true {
		t.Fatalf("stale execution did not authorize rebuilding outputs: %#v", params)
	}
	if params["retry_hint"] != "Recovery request for this rerun only: 回退到大纲，需要包含二级标题" {
		t.Fatalf("retry_hint=%v, want current recovery request", params["retry_hint"])
	}
}

func TestRetryKeepsFailedAttemptInput(t *testing.T) {
	for _, tc := range []struct{ name, operation, previous, current, want string }{
		{"button", "retry", "只修改 R1、R3，保留图表", "重试", "只修改 R1、R3，保留图表"},
		{"empty", "retry", "只修改 R1、R3，保留图表", "", "只修改 R1、R3，保留图表"},
		{"english", "retry", "Only revise R2", "Retry!", "Only revise R2"},
		{"new_requirement", "retry", "只修改 R1", "这次只修改 R2", "这次只修改 R2"},
		{"no_confirmed_input", "retry", "", "重试", "重试"},
		{"rewind_is_not_retry", "rewind", "只修改 R1", "重新执行", "重新执行"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("intent_context", `{"text":"原始研究任务"}`)
			previousParams, _ := json.Marshal(map[string]string{"current_user_input": tc.previous, "launch_user_input": "原始研究任务"})
			status := StepStatusFailed
			if tc.operation == "rewind" {
				status = StepStatusSucceeded
			}
			if err := db.Create(&orm.SubAgentTask{ID: "failed-task", Params: previousParams, InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "failed-attempt", SessionID: "batch-session", StepID: "branch_b",
				TaskID: "failed-task", Attempt: 2, Status: status, Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			// A previous successful pass must never supply this retry's instructions.
			if err := db.Create(&orm.SubAgentTask{ID: "old-task", Params: json.RawMessage(`{"current_user_input":"只修改 R9"}`), InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "old-attempt", SessionID: "batch-session", StepID: "branch_b",
				TaskID: "old-task", Attempt: 1, Status: StepStatusSucceeded, Validity: "stale"}).Error; err != nil {
				t.Fatal(err)
			}
			w, data := runBatchTransition(t, db, hash, tc.operation, []map[string]any{
				{"target_step_id": "branch_b", "task_id": "retried-task", "user_input": tc.current},
			})
			if w.Code != http.StatusOK || data["accepted"] != true {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			var task orm.SubAgentTask
			if err := db.First(&task, "id = ?", "retried-task").Error; err != nil {
				t.Fatal(err)
			}
			var params map[string]any
			if err := json.Unmarshal(task.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params["current_user_input"] != tc.want || params["launch_user_input"] != "原始研究任务" {
				t.Fatalf("current=%v launch=%v", params["current_user_input"], params["launch_user_input"])
			}
			wantRecovery := tc.operation == "retry" && !isBareRetryInput(tc.previous) && isBareRetryInput(tc.current)
			if got, _ := params["retry_existing_outputs"].(bool); got != wantRecovery {
				t.Fatalf("retry_existing_outputs=%v, want %v", got, wantRecovery)
			}
		})
	}
}

func TestExecuteFreshStepKeepsCurrentInput(t *testing.T) {
	for _, input := range []string{"当前请求", "继续", "审批通过，继续执行"} {
		t.Run(input, func(t *testing.T) {
			db, graphHash := setupBatchTransitionSession(t)
			if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").
				Update("intent_context", `{"text":"原始请求"}`).Error; err != nil {
				t.Fatal(err)
			}

			w, data := runBatchTransition(t, db, graphHash, "execute", []map[string]any{
				{"target_step_id": "branch_b", "task_id": "fresh-task-b", "user_input": input},
			})
			if w.Code != http.StatusOK || data["accepted"] != true {
				t.Fatalf("fresh transition rejected: status=%d body=%s", w.Code, w.Body.String())
			}
			var task orm.SubAgentTask
			if err := db.Where("id = ?", "fresh-task-b").First(&task).Error; err != nil {
				t.Fatal(err)
			}
			var params map[string]any
			if err := json.Unmarshal(task.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params["user_input"] != input {
				t.Fatalf("user_input=%v, want current input", params["user_input"])
			}
			if params["launch_user_input"] != "原始请求" || params["current_user_input"] != input {
				t.Fatalf("lost launch/current request identity: %#v", params)
			}
			if _, exists := params["retry_hint"]; exists {
				t.Fatalf("fresh execution unexpectedly received retry_hint=%v", params["retry_hint"])
			}
			if params["rebuild_stale_outputs"] != nil {
				t.Fatalf("fresh execution unexpectedly authorized rebuilding stale outputs: %#v", params)
			}
		})
	}
}

func TestRetryUsesUpdatedDurableIntent(t *testing.T) {
	const updated = `{"version":2,"revision":2,"constraints":["生成白猫插画，不发布","尺寸改为1024×1024，取代512×512"],"execution_mode":"仅重试生成"}`
	for _, scope := range []string{"session", "step"} {
		t.Run(scope, func(t *testing.T) {
			for _, tc := range []struct{ name, current, origin, previousLaunch string }{
				{"button", "", "user", "生成512×512白猫插画"},
				{"chat_retry", "重试", "user", "生成512×512白猫插画"},
				{"automatic", "provider failure", "automatic", "生成512×512白猫插画"},
				{"missing_snapshot", "", "user", ""},
				{"new_request", "这次改成1536×1024", "user", "生成512×512白猫插画"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					db, hash := setupBatchTransitionSession(t)
					wantIntent := sessionIntentText(updated)
					if scope == "session" {
						if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("intent_context", updated).Error; err != nil {
							t.Fatal(err)
						}
					} else {
						if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("intent_context", `{"text":"生成512×512白猫插画"}`).Error; err != nil {
							t.Fatal(err)
						}
						if err := db.Create(&orm.WorkflowStepIntent{ID: "intent-b", SessionID: "batch-session", StepID: "branch_b", IntentContext: updated}).Error; err != nil {
							t.Fatal(err)
						}
						wantIntent = "生成512×512白猫插画\n\nStep-specific intent (overrides conflicting workflow requirements):\n" + wantIntent
					}
					previous, _ := json.Marshal(map[string]string{"launch_user_input": tc.previousLaunch, "current_user_input": "生成512×512白猫插画，保留蓝色背景"})
					if err := db.Create(&orm.SubAgentTask{ID: "failed-image", ConversationID: "batch-conversation", Params: previous, InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
						t.Fatal(err)
					}
					if err := db.Create(&orm.WorkflowSessionStep{ID: "failed-image-attempt", SessionID: "batch-session", StepID: "branch_b", TaskID: "failed-image", Attempt: 1, Status: StepStatusFailed, Validity: "effective"}).Error; err != nil {
						t.Fatal(err)
					}
					response, _, _, err := applyWorkflowTransition(t.Context(), db.DB, "batch-session", transitionCommandRequest{
						CommandID: "updated-intent-retry", Operation: "retry", RetryOrigin: tc.origin,
						TargetStepID: "branch_b", TaskID: "retried-image", UserInput: tc.current,
						ExpectedStateVersion: 4, GraphHash: hash,
					})
					if err != nil || !response.Accepted {
						t.Fatalf("retry rejected: %+v %v", response, err)
					}
					var task orm.SubAgentTask
					if err := db.First(&task, "id = ?", "retried-image").Error; err != nil {
						t.Fatal(err)
					}
					var params map[string]any
					if err := json.Unmarshal(task.Params, &params); err != nil {
						t.Fatal(err)
					}
					if params["launch_user_input"] != wantIntent || params["user_input"] != wantIntent {
						t.Fatalf("updated intent not passed to execution: %#v", params)
					}
					current, _ := params["current_user_input"].(string)
					if tc.name == "new_request" {
						if current != tc.current {
							t.Fatalf("explicit new request overwritten: %q", current)
						}
					} else if !containsAll(current, "保留蓝色背景", "Updated workflow intent", "1024×1024", "不发布") {
						t.Fatalf("retry lost saved update or unmodified refinement: %q", current)
					}
					if params["retry_existing_outputs"] == true {
						t.Fatal("changed requirements must not recover old outputs")
					}
				})
			}
		})
	}
}

func TestExternalControllerTransitionQueuesHostedAttemptForBoundConversation(t *testing.T) {
	db, graphHash := setupBatchTransitionSession(t)
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").
		Updates(map[string]any{"controller_host": "external-agent", "intent_context": `{"text":"summarize the attached paper in one slide"}`}).Error; err != nil {
		t.Fatal(err)
	}
	w, data := runBatchTransition(t, db, graphHash, "execute", []map[string]any{
		{"target_step_id": "branch_b", "task_id": "host-task-b", "objective": "run b", "user_input": "hello"},
	})
	if w.Code != http.StatusOK || data["accepted"] != true {
		t.Fatalf("host transition rejected: status=%d body=%s", w.Code, w.Body.String())
	}
	var taskCount int64
	if err := db.Model(&orm.SubAgentTask{}).Where("id = ?", "host-task-b").Count(&taskCount).Error; err != nil {
		t.Fatal(err)
	}
	if taskCount != 0 {
		t.Fatalf("hosted Workflow attempt created %d redundant SubAgent tasks", taskCount)
	}
	var attempt orm.WorkflowSessionStep
	if err := db.Where("id = ?", "host-task-b").First(&attempt).Error; err != nil {
		t.Fatalf("hosted Workflow attempt missing: %v", err)
	}
	if attempt.SessionID != "batch-session" || attempt.StepID != "branch_b" || attempt.Status != "queued" {
		t.Fatalf("unexpected hosted attempt: %#v", attempt)
	}
	var outbox orm.WorkflowOutbox
	if err := db.Where("attempt_id = ?", attempt.ID).First(&outbox).Error; err != nil {
		t.Fatal(err)
	}
	var contract executor.AttemptContext
	if err := json.Unmarshal(outbox.PayloadJSON, &contract); err != nil {
		t.Fatal(err)
	}
	if contract.LaunchRequest != "summarize the attached paper in one slide" || contract.UserRequest != "hello" {
		t.Fatalf("external worker lost launch/current request: %#v", contract)
	}
}

func TestBatchTransitionRejectsWholeBatchWhenOneTargetBlocked(t *testing.T) {
	db, graphHash := setupBatchTransitionSession(t)
	w, data := runBatchTransition(t, db, graphHash, "execute_batch", []map[string]any{
		{"target_step_id": "branch_b", "task_id": "rejected-task-b", "objective": "run b", "user_input": "run b"},
		{"target_step_id": "blocked_d", "task_id": "rejected-task-d", "objective": "run d", "user_input": "run d"},
	})
	if w.Code != http.StatusConflict || data["accepted"] != false {
		t.Fatalf("invalid batch response: status=%d body=%s", w.Code, w.Body.String())
	}
	errorData, _ := data["error"].(map[string]any)
	if errorData["code"] != "BATCH_TRANSITION_REJECTED" {
		t.Fatalf("error=%#v", errorData)
	}
	var attempts int64
	_ = db.Model(&orm.WorkflowSessionStep{}).Where("session_id = ?", "batch-session").Count(&attempts).Error
	if attempts != 0 {
		t.Fatalf("partial batch attempts persisted: %d", attempts)
	}
	var session orm.WorkflowSession
	_ = db.Where("id = ?", "batch-session").First(&session).Error
	if session.StateVersion != 4 {
		t.Fatalf("rejected batch changed state version to %d", session.StateVersion)
	}
}

func TestBatchTransitionDoesNotAllowRetryOrRewind(t *testing.T) {
	for _, operation := range []string{"retry", "rewind"} {
		t.Run(operation, func(t *testing.T) {
			db, graphHash := setupBatchTransitionSession(t)
			w, _ := runBatchTransition(t, db, graphHash, operation, []map[string]any{
				{"target_step_id": "branch_b", "task_id": operation + "-task-b"},
				{"target_step_id": "branch_c", "task_id": operation + "-task-c"},
			})
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s batch status=%d body=%s", operation, w.Code, w.Body.String())
			}
			var attempts int64
			_ = db.Model(&orm.WorkflowSessionStep{}).
				Where("session_id = ?", "batch-session").Count(&attempts).Error
			if attempts != 0 {
				t.Fatalf("%s batch persisted %d attempts", operation, attempts)
			}
		})
	}
}

func TestNormalizedTransitionTargetsRejectsDuplicates(t *testing.T) {
	_, err := normalizedTransitionTargets(&transitionCommandRequest{Targets: []transitionTarget{
		{TargetStepID: "same"}, {TargetStepID: "same"},
	}})
	if err == nil {
		t.Fatal("duplicate target must be rejected")
	}
}

func TestResolveAdvanceOperationFromEffectiveAttempt(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "advance-operation-session", ConversationID: "advance-operation-conversation",
		WorkflowID: "writer-workflow",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	statuses := map[string]string{
		"ready_step":       "",
		"succeeded_step":   StepStatusSucceeded,
		"failed_step":      StepStatusFailed,
		"interrupted_step": StepStatusInterrupted,
		"cancelled_step":   "canceled",
	}
	for stepID, status := range statuses {
		if status == "" {
			continue
		}
		step, err := CreateSessionStep(ctx, db.DB, "advance-operation-session", stepID, "task-"+stepID, 1)
		if err != nil {
			t.Fatalf("create %s: %v", stepID, err)
		}
		if err := db.Model(&orm.WorkflowSessionStep{}).Where("id = ?", step.ID).Update("status", status).Error; err != nil {
			t.Fatalf("set %s status: %v", stepID, err)
		}
	}
	wants := map[string]string{
		"ready_step": "execute", "succeeded_step": "rewind",
		"failed_step": "retry", "interrupted_step": "retry", "cancelled_step": "retry",
	}
	for stepID, want := range wants {
		got, err := resolveAdvanceOperation(ctx, db.DB, "advance-operation-session", stepID)
		if err != nil {
			t.Fatalf("resolve %s: %v", stepID, err)
		}
		if got != want {
			t.Errorf("resolve %s=%q, want %q", stepID, got, want)
		}
	}
}

func TestControlledStepExecutorRouting(t *testing.T) {
	packageYAML := "tool_scripts:\n  - path: scripts/tools.py\n    functions: [package_tool]\n"
	for _, requirement := range []string{"prompt_only", "declared_tools", "terminal_tools", "tools_only", "post_step_check", "shared_contract"} {
		t.Run(requirement, func(t *testing.T) {
			db, _ := setupBatchTransitionSession(t)
			if err := db.AutoMigrate(&orm.WorkflowReviewCheckpoint{}, &orm.WorkflowHostAction{}, &orm.WorkflowCommand{}, &orm.WorkflowRevisionEntry{}, &orm.WorkflowBlob{}); err != nil {
				t.Fatal(err)
			}
			putRevisionWorkflowYAML(t, db, "batch-revision", packageYAML)
			var revision orm.WorkflowRevision
			db.First(&revision, "id = ?", "batch-revision")
			var graph graphengine.CompiledStateGraph
			if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
				t.Fatal(err)
			}
			node := graph.Nodes["branch_b"]
			switch requirement {
			case "declared_tools":
				node.LegacyTools = []string{"package_tool"}
			case "terminal_tools":
				node.TerminalTools = []string{"package_tool"}
			case "tools_only":
				node.ToolsOnly = true
			case "post_step_check":
				graph.Runtime.PostStepChecks = []graphengine.PostStepCheck{{StepID: "branch_b", Tool: "check_ready"}}
			case "shared_contract":
				node.Prompt = "Create and validate the result"
				node.LegacyTools = []string{"package_tool"}
				node.TerminalTools = []string{"package_tool"}
				node.ToolsOnly = true
				node.Execution = &graphengine.StepExecution{Version: "1"}
				graph.Runtime.PostStepChecks = []graphengine.PostStepCheck{{StepID: "branch_b", Tool: "check_ready"}}
			}
			graph.Nodes["branch_b"] = node
			if err := db.Model(&revision).Update("compiled_graph", graph.JSON()).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{"control_protocol": "workflow.control.v1", "controller_host": "external-agent"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "prior-native", SessionID: "batch-session", StepID: "branch_c", TaskID: "prior-task", Status: "succeeded", ExecutorHost: "lazymind"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowHostAction{ID: "prior-notification", SessionID: "batch-session", Kind: "continue", ExecutionID: "prior-native", Status: "accepted"}).Error; err != nil {
				t.Fatal(err)
			}
			result, err := (WorkflowControlService{DB: db.DB}).Execute(context.Background(), "batch-user", "batch-session", WorkflowControlCommand{CommandID: "host-begin", Kind: "begin", StepID: "branch_b", StateVersion: 4})
			if err != nil {
				t.Fatal(err)
			}
			var notification orm.WorkflowHostAction
			if err := db.First(&notification, "id = ?", "prior-notification").Error; err != nil || notification.ConsumedAt == nil {
				t.Fatalf("advancing did not consume prior completion: %+v %v", notification, err)
			}
			var execution orm.WorkflowSessionStep
			if err := db.First(&execution, "id = ?", result.Receipt.ExecutionID).Error; err != nil {
				t.Fatal("receipt must identify the execution, not a SubAgent task", err)
			}
			var taskCount int64
			if err := db.Model(&orm.SubAgentTask{}).Where("id = ?", execution.TaskID).Count(&taskCount).Error; err != nil {
				t.Fatal(err)
			}
			wantNative := requirement == "declared_tools" || requirement == "terminal_tools" || requirement == "post_step_check"
			if wantNative {
				if execution.ExecutorHost != "lazymind" || taskCount != 1 {
					t.Fatalf("tool-dependent step must run inside LazyMind: %+v tasks=%d", execution, taskCount)
				}
			} else if execution.ExecutorHost != "external-agent" || execution.Status != "queued" || result.Control.Continuation == "awaiting_executor" || taskCount != 0 {
				t.Fatalf("wrong dispatch: %+v %+v tasks=%d", execution, result.Control, taskCount)
			}
			if requirement == "shared_contract" {
				contract, err := (executor.DBContextLoader{DB: db.DB}).LoadAttemptContext(t.Context(), execution.ID)
				if err != nil || contract.Execution == nil || contract.ToolsOnly || len(contract.LegacyTools) != 0 || strings.Contains(contract.Objective, "native generator") {
					t.Fatalf("external queue inherited native instructions: %+v %v", contract, err)
				}
			}
		})
	}
}

func TestControlledInternalToolsRunOnLazyMind(t *testing.T) {
	db, _ := setupBatchTransitionSession(t)
	result := beginControlledExternalStep(t, db, []string{"image_generator", "select_image_route"},
		"tool_scripts:\n  - path: scripts/tools.py\n    functions: [select_image_route]\n")
	var execution orm.WorkflowSessionStep
	if err := db.First(&execution, "id = ?", result.Receipt.ExecutionID).Error; err != nil {
		t.Fatal(err)
	}
	var taskCount int64
	if err := db.Model(&orm.SubAgentTask{}).Where("id = ?", execution.TaskID).Count(&taskCount).Error; err != nil {
		t.Fatal(err)
	}
	if execution.ExecutorHost != "lazymind" || taskCount != 1 {
		t.Fatalf("internal-tool step must run inside LazyMind: %+v tasks=%d", execution, taskCount)
	}
}

func TestRetryPreservesOnlyBlockedConfigurationCheckpoint(t *testing.T) {
	for _, test := range []struct {
		name, operation, failure, revision string
		want                               bool
	}{
		{"continue", "advance", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", true},
		{"retry", "retry", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", true},
		{"rewind", "rewind", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", false},
		{"changed_revision", "retry", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "older-revision", false},
		{"execution_failure", "retry", "model failed", "batch-revision", false},
		{"changed_step_intent", "retry", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", false},
		{"missing_snapshot", "retry", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", false},
		{"changed_request", "retry", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", false},
		{"same_request", "retry", "MEDIA_CAPABILITY_DEPENDENCY_MISSING {}", "batch-revision", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			checkpoint := &executor.PostStepCheckpoint{WorkflowRevision: test.revision,
				Result: executor.Result{Summary: "analysis complete", Control: &executor.Control{NextStep: "collect_materials"},
					Artifacts: []executor.Artifact{{Slot: "workflow_routing", ContentType: "text", Seq: 1, Value: json.RawMessage(`{"text":"WORKFLOW: EDIT_UPLOAD"}`)}}}}
			result, err := json.Marshal(map[string]any{"error": test.failure, "post_step_checkpoint": checkpoint})
			if err != nil {
				t.Fatal(err)
			}
			old, err := CreateSessionStep(context.Background(), db.DB, "batch-session", "branch_b", "old-analysis", 1)
			if err != nil {
				t.Fatal(err)
			}
			if test.name != "missing_snapshot" {
				payload, err := json.Marshal(executor.AttemptContext{UserRequest: "生成512x512白猫插画"})
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&orm.WorkflowOutbox{ID: "previous-outbox", AttemptID: old.ID, SessionID: "batch-session", PayloadJSON: payload, Status: "completed"}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if test.name == "changed_step_intent" {
				if err := db.Create(&orm.WorkflowStepIntent{ID: "updated-intent", SessionID: "batch-session", StepID: "branch_b", IntentContext: `{"constraints":["1024x1024"]}`}).Error; err != nil {
					t.Fatal(err)
				}
			}
			status := StepStatusFailed
			if test.operation == "rewind" {
				status = StepStatusSucceeded
			}
			if err := db.Model(&old).Updates(map[string]any{"status": status, "result_json": string(result)}).Error; err != nil {
				t.Fatal(err)
			}
			input := "重试"
			if test.name == "changed_request" {
				input = "改为1024x1024黑猫，重新生成"
			} else if test.name == "same_request" {
				input = "生成512x512白猫插画"
			}
			w, _ := runBatchTransition(t, db, hash, test.operation, []map[string]any{
				{"target_step_id": "branch_b", "task_id": "resume-analysis", "user_input": input},
			})
			if w.Code != http.StatusOK {
				t.Fatalf("transition failed: %d %s", w.Code, w.Body.String())
			}
			var current orm.WorkflowSessionStep
			if err := db.Where("task_id = ?", "resume-analysis").First(&current).Error; err != nil {
				t.Fatal(err)
			}
			var outbox orm.WorkflowOutbox
			if err := db.Where("attempt_id = ?", current.ID).First(&outbox).Error; err != nil {
				t.Fatal(err)
			}
			var payload executor.AttemptContext
			if err := json.Unmarshal(outbox.PayloadJSON, &payload); err != nil {
				t.Fatal(err)
			}
			if (payload.PostStepCheckpoint != nil) != test.want {
				t.Fatalf("checkpoint=%+v want=%v", payload.PostStepCheckpoint, test.want)
			}
			if test.want {
				restored, _ := json.Marshal(payload.PostStepCheckpoint)
				expected, _ := json.Marshal(checkpoint)
				if !bytes.Equal(restored, expected) {
					t.Fatalf("checkpoint changed: %s", restored)
				}
			}
		})
	}
}

func TestParameterFailureAllowsOneAutomaticRerunAndExplicitManualRetry(t *testing.T) {
	for _, tc := range []struct {
		name, origin, operation string
		count, want             int
	}{
		{"first_rerun", "automatic", "retry", 1, 200},
		{"exhausted", "automatic", "retry", 2, 409},
		{"manual", "user", "retry", 2, 200},
		{"rewind_cannot_reset_budget", "automatic", "rewind", 2, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			old, err := CreateSessionStep(t.Context(), db.DB, "batch-session", "branch_b", "old-task", 1)
			if err != nil {
				t.Fatal(err)
			}
			if err = db.Model(&old).Updates(map[string]any{"status": StepStatusFailed, "terminal_code": "TOOL_ARGUMENT_RETRY_EXHAUSTED", "result_json": `{"error":"TOOL_ARGUMENT_RETRY_EXHAUSTED: save_artifacts: expected value"}`}).Error; err != nil {
				t.Fatal(err)
			}
			for i := 0; i < tc.count; i++ {
				if err = db.Create(&orm.WorkflowTransitionCommand{CommandID: fmt.Sprintf("prior-%d", i), SessionID: "batch-session", TargetStepID: "branch_b", Operation: "retry", RetryOrigin: "automatic", Status: "accepted", ResponseJSON: json.RawMessage(`{}`)}).Error; err != nil {
					t.Fatal(err)
				}
			}
			oldDB, oldState := store.DB(), store.State()
			store.Init(db.DB, db.DB, nil)
			t.Cleanup(func() { store.Init(oldDB, oldDB, oldState) })
			body, _ := json.Marshal(map[string]any{"command_id": "new-retry", "operation": tc.operation, "retry_origin": tc.origin,
				"expected_state_version": 4, "graph_hash": hash, "target_step_id": "branch_b", "task_id": "new-task"})
			req := mux.SetURLVars(httptest.NewRequest("POST", "/", bytes.NewReader(body)), map[string]string{"session_id": "batch-session"})
			w := httptest.NewRecorder()
			TransitionWorkflowSession(w, req)
			if w.Code != tc.want {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if tc.want == 409 && !strings.Contains(w.Body.String(), `"max_automatic_attempts":2`) {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestNonRetryableToolFailureRequiresExplicitRetry(t *testing.T) {
	for _, origin := range []string{"automatic", "user"} {
		t.Run(origin, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			old, err := CreateSessionStep(t.Context(), db.DB, "batch-session", "branch_b", "old-task", 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&old).Updates(map[string]any{"status": StepStatusFailed, "terminal_code": "WORKFLOW_TOOL_NON_RETRYABLE",
				"result_json": `{"error":"image_generator failed: invalid size=512x512"}`}).Error; err != nil {
				t.Fatal(err)
			}
			oldDB, oldState := store.DB(), store.State()
			store.Init(db.DB, db.DB, nil)
			t.Cleanup(func() { store.Init(oldDB, oldDB, oldState) })
			body, _ := json.Marshal(map[string]any{"command_id": "new-retry", "operation": "retry", "retry_origin": origin,
				"expected_state_version": 4, "graph_hash": hash, "target_step_id": "branch_b", "task_id": "new-task"})
			req := mux.SetURLVars(httptest.NewRequest("POST", "/", bytes.NewReader(body)), map[string]string{"session_id": "batch-session"})
			w := httptest.NewRecorder()
			TransitionWorkflowSession(w, req)
			want := http.StatusOK
			if origin == "automatic" {
				want = http.StatusConflict
				if !strings.Contains(w.Body.String(), "WORKFLOW_RETRY_REQUIRES_USER") {
					t.Fatal(w.Body.String())
				}
			}
			if w.Code != want {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			var attempts int64
			if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id = ? AND step_id = ?", "batch-session", "branch_b").Count(&attempts).Error; err != nil {
				t.Fatal(err)
			}
			if (origin == "automatic" && attempts != 1) || (origin == "user" && attempts != 2) {
				t.Fatalf("retry origin %s created unexpected attempt count %d", origin, attempts)
			}
		})
	}
}

func TestStepIntentReachesNativeAndExternalAttempts(t *testing.T) {
	for _, host := range []string{"lazymind", "external-agent"} {
		t.Run(host, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{"controller_host": host, "intent_context": `{"text":"generate a white cat"}`}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowStepIntent{ID: "intent-b", SessionID: "batch-session", StepID: "branch_b", IntentContext: `{"constraints":["1024x1024"]}`}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowStepIntent{ID: "intent-c", SessionID: "batch-session", StepID: "branch_c", IntentContext: `{"constraints":["unrelated intent"]}`}).Error; err != nil {
				t.Fatal(err)
			}
			response, _, _, err := applyWorkflowTransition(t.Context(), db.DB, "batch-session", transitionCommandRequest{CommandID: "step-intent", Operation: "execute", TargetStepID: "branch_b", TaskID: "new-attempt", ExpectedStateVersion: 4, GraphHash: hash})
			if err != nil || !response.Accepted {
				t.Fatalf("execute: %+v %v", response, err)
			}
			var attempt orm.WorkflowSessionStep
			if err := db.Where("task_id = ?", "new-attempt").First(&attempt).Error; err != nil {
				t.Fatal(err)
			}
			var outbox orm.WorkflowOutbox
			if err := db.Where("attempt_id = ?", attempt.ID).First(&outbox).Error; err != nil {
				t.Fatal(err)
			}
			var payload executor.AttemptContext
			if err := json.Unmarshal(outbox.PayloadJSON, &payload); err != nil {
				t.Fatal(err)
			}
			if !containsAll(payload.LaunchRequest, "white cat", "1024x1024") || strings.Contains(string(outbox.PayloadJSON), "unrelated intent") {
				t.Fatalf("step intent missing or leaked: %+v", payload)
			}
		})
	}
}

func TestLifecycleIntentPreservesPreparedRequestIdentity(t *testing.T) {
	const original = "写一篇 1000 字的短篇小说\n\nWorkflow clarification answers:\n{\"structure\":\"flat\"}"
	legacy, _ := json.Marshal(map[string]any{"text": original})
	resumed, _ := json.Marshal(map[string]any{"version": 2, "revision": 1, "constraints": []string{original}, "execution_mode": "继续执行当前写作任务"})
	if sessionIntentText(string(legacy)) != sessionIntentText(string(resumed)) {
		t.Fatal("lifecycle-only intent migration changed the prepared request identity")
	}
	db, hash := setupBatchTransitionSession(t)
	if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Update("intent_context", string(resumed)).Error; err != nil {
		t.Fatal(err)
	}
	w, data := runBatchTransition(t, db, hash, "execute", []map[string]any{{"target_step_id": "branch_b", "task_id": "resumed-write", "user_input": ""}})
	if w.Code != http.StatusOK || data["accepted"] != true {
		t.Fatalf("resume dispatch: %s", w.Body.String())
	}
	var task orm.SubAgentTask
	if err := db.First(&task, "id = ?", "resumed-write").Error; err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(task.Params, &params); err != nil {
		t.Fatal(err)
	}
	if params["launch_user_input"] != original || params["user_input"] != original {
		t.Fatalf("request changed: %#v", params)
	}
	if !strings.Contains(fmt.Sprint(params["retry_hint"]), "继续执行当前写作任务") {
		t.Fatalf("lost execution instruction: %#v", params)
	}
	changed, _ := json.Marshal(map[string]any{"version": 2, "constraints": []string{original, "改写成喜剧"}})
	if sessionIntentText(string(changed)) == original {
		t.Fatal("a real content amendment was ignored")
	}
}
