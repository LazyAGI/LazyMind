package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/state"
	"lazymind/core/store"
	"lazymind/core/workflow"
	"lazymind/core/workflow/attempt"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

// Exercise the browser request, persisted card validation, native control
// admission and the actual workflow options sent to the Chat executor.
func TestWorkflowRetryAuthorization(t *testing.T) {
	db := newSkillPolicyTestDB(t)
	t.Chdir(t.TempDir())
	if err := db.AutoMigrate(&orm.WorkflowRevisionEntry{}, &orm.WorkflowBlob{}, &orm.WorkflowReviewCheckpoint{},
		&orm.WorkflowHostAction{}, &orm.WorkflowCommand{}, &orm.WorkflowOutbox{}, &orm.WorkflowInputBinding{},
		&orm.WorkflowAttemptInputBinding{}, &orm.WorkflowRouteDecision{}, &orm.WorkflowStepIntent{}, &orm.WorkflowApprovalPreference{}); err != nil {
		t.Fatal(err)
	}
	graph := graphengine.CompiledStateGraph{SchemaVersion: graphengine.SchemaVersion, GraphHash: "retry-graph", StartRoute: "all",
		Nodes:        map[string]graphengine.CompiledNode{"generate_backgrounds": {ID: "generate_backgrounds", Mode: "auto", Route: "all", LegacyTools: []string{"image_generator"}}},
		ControlEdges: []graphengine.CompiledEdge{{ID: "start", From: "__start__", To: "generate_backgrounds"}, {ID: "end", From: "generate_backgrounds", To: "__end__"}},
	}
	content, hash := []byte("id: ppt-workflow\n"), "retry-yaml"
	for _, row := range []any{
		&orm.WorkflowRevision{ID: "retry-revision", WorkflowResourceID: "retry-resource", RevisionNo: 1, TreeHash: "retry-tree", CompiledGraph: graph.JSON(), GraphHash: graph.GraphHash, GraphSchemaVersion: graph.SchemaVersion},
		&orm.WorkflowBlob{Hash: hash, Content: content, Size: int64(len(content))},
		&orm.WorkflowRevisionEntry{RevisionID: "retry-revision", Path: "workflow.yaml", EntryType: "file", BlobHash: &hash, Size: int64(len(content))},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	exerciseBudget := func(id string) bool {
		return id == "retry-selected" || id == "retry-panel" || id == "retry-multi-choice"
	}
	stateStore, err := state.NewSQLiteStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	store.Init(db.DB, nil, stateStore)
	t.Cleanup(func() {
		store.Init(nil, nil, nil)
		_ = stateStore.Close()
	})
	requests := make(chan ChatWorkflowOptions, 1)
	cardFrames := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat/stream" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "tool_groups": []any{}, "data": map[string]any{"items": []any{}}})
			return
		}
		var req LazyChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		select {
		case frame := <-cardFrames:
			if id := req.Conversation.ConversationID; exerciseBudget(id) {
				session, err := workflow.CreateSession(r.Context(), db.DB, workflow.CreateSessionInput{SessionID: id, ConversationID: id, CreateUserID: "owner",
					WorkflowID: "ppt-workflow", WorkflowRevisionID: "retry-revision", GraphHash: graph.GraphHash, GraphSchemaVersion: graph.SchemaVersion,
					WorkflowMode: "dynamic", TriggerHistoryID: req.Conversation.HistoryID})
				if err != nil {
					t.Error(err)
					return
				}
				if err := db.Model(session).Update("controller_host", "lazymind").Error; err != nil {
					t.Error(err)
					return
				}
				for i := 0; i < workflowstore.MaxAutomaticWorkflowStepAttempts; i++ {
					if err := failBackgroundAttempt(r.Context(), db, id, "automatic", false); err != nil {
						t.Error(err)
						return
					}
				}
				if err := failBackgroundAttempt(r.Context(), db, id, "automatic", true); err != nil {
					t.Error(err)
					return
				}
			}
			fmt.Fprintln(w, frame)
			fmt.Fprintln(w, runFinishedFrame(t, req.Conversation.RunID))
			return
		default:
		}
		select {
		case requests <- req.Workflow:
		default:
			t.Error("unexpected additional executor request")
		}
		if id := req.Conversation.ConversationID; exerciseBudget(id) {
			// Mirror the SDK's one-shot conversion from the actual Chat request.
			origin := "automatic"
			if req.Workflow.WorkflowContext["user_authorized_retry"] == true {
				origin = "user"
			}
			if err := failBackgroundAttempt(r.Context(), db, id, origin, false); err != nil {
				t.Error(err)
				return
			}
			if err := failBackgroundAttempt(r.Context(), db, id, "automatic", true); err != nil {
				t.Error(err)
				return
			}
			fmt.Fprintln(w, runFinishedFrame(t, req.Conversation.RunID))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	for _, name := range []string{"LAZYMIND_CHAT_SERVICE_URL", "LAZYMIND_AUTH_SERVICE_URL", "LAZYMIND_SCAN_CONTROL_PLANE_URL"} {
		t.Setenv(name, server.URL)
	}
	const retry = "再重试一次底图生成"
	const rerun = "从「生成底图」开始重新执行，并继续执行后续步骤。"
	for _, tc := range []struct {
		name, query, choice, source, extra, extraType string
		panel, resume, invocation, want, reject       bool
	}{
		{name: "selected", choice: retry, want: true},
		{name: "other", choice: "改用纯色背景"},
		{name: "denied", choice: "不要重试"},
		{name: "edited", choice: retry},
		{name: "hidden-denial", choice: retry},
		{name: "ambiguous", choice: "再重试一次可以吗"},
		{name: "multi-extra-uncertain", choice: retry, extra: "稍后再说", extraType: "text"},
		{name: "freeform", choice: "__ask_user_other__"},
		{name: "unselected", choice: "跳过"},
		{name: "explanation", choice: "重试失败原因"},
		{name: "cancel", choice: "再重试一次？先不要执行"},
		{name: "multiple", choice: retry},
		{name: "multiple-one", choice: retry, want: true},
		{name: "multi-choice", choice: retry, extra: "蓝色", extraType: "single", want: true},
		{name: "multi-text", choice: retry, extra: "16:9", extraType: "text", want: true},
		{name: "multi-skipped", choice: retry, extraType: "text", want: true},
		{name: "multi-unselected", choice: "不要重试", extra: "蓝色", extraType: "single"},
		{name: "multi-only-freeform", choice: "改用纯色背景", extra: retry, extraType: "text"},
		{name: "multi-conflict", choice: retry, extra: "先不要执行", extraType: "text"},
		{name: "multi-alternative", choice: retry, extra: "改用纯色背景", extraType: "single"},
		{name: "multi-skip", choice: retry, extra: "跳过", extraType: "single"},
		{name: "multi-duplicate", choice: retry, extra: "重试", extraType: "single"},
		{name: "multi-no", choice: retry, extra: "__ask_user_no__", extraType: "boolean"},
		{name: "multi-edited", choice: retry, extra: "蓝色", extraType: "single"},
		{name: "multi-forged", choice: retry, extra: "蓝色", extraType: "single", reject: true},
		{name: "multi-synthetic", choice: retry, extra: "蓝色", extraType: "single", source: "auto_continue"},
		{name: "multi-agent", choice: retry, extra: "蓝色", extraType: "single", invocation: true},
		{name: "active-card", choice: retry},
		{name: "material-card", choice: "改用纯色背景"},
		{name: "stale", choice: retry},
		{name: "forged", choice: retry, reject: true},
		{name: "mixed", choice: "不要重试", panel: true, reject: true},
		{name: "synthetic-card", choice: retry, source: "auto_continue"},
		{name: "agent-card", choice: retry, invocation: true},
		{name: "panel", query: rerun, panel: true, want: true},
		{name: "paused-retry", query: "重试", resume: true, want: true},
		{name: "paused-resume", query: "继续", resume: true},
		{name: "paused-deny", query: "不要重试", resume: true},
		{name: "synthetic-panel", query: rerun, panel: true, source: "driver", reject: true},
		{name: "agent-panel", query: rerun, panel: true, invocation: true, reject: true},
		{name: "panel-text-only", query: rerun},
		{name: "display-only", query: "先不要执行"},
		{name: "cancel-text", query: "重试，算了，先不要执行"},
		{name: "question", query: "重试会消耗多少额度？"},
		{name: "text", query: "重试底图生成", want: true},
		{name: "negative", query: "不要重试底图生成"},
		{name: "negative-continuation", query: "继续执行当前任务不重试"},
		{name: "no-origin", choice: retry},
		{name: "automatic", query: "重试", source: "auto_continue"},
		{name: "agent", query: "重试", invocation: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "retry-" + tc.name
			sidechatTestConversation(t, db.DB, id, "owner", id)
			post := func(payload []byte) *httptest.ResponseRecorder {
				t.Helper()
				req := sidechatRequest(http.MethodPost, "/api/core/conversations:chat", "owner", string(payload), nil)
				if tc.name != "no-origin" {
					req.Header.Set("Origin", "http://localhost:8090")
				}
				if tc.invocation {
					req.Header.Set("X-LazyMind-Invocation-Id", "agent-invocation")
				}
				response := httptest.NewRecorder()
				ChatConversations(response, req)
				return response
			}
			var history orm.ChatHistory
			var card map[string]any
			if tc.choice != "" || tc.name == "panel" {
				// question_card_payload normalizes suggestion wrappers to strings,
				// adds q1, and appends the Other sentinel for a seed question.
				prompt := "接下来怎么处理？"
				if tc.name == "other" || tc.name == "denied" {
					prompt = "重试底图生成，还是选择其他方式？"
				}
				choices := []string{retry, "改用纯色背景", "不要重试", "__ask_user_other__"}
				if tc.choice != "" && !slices.Contains(choices, tc.choice) {
					choices[1] = tc.choice
				}
				kind := "single"
				if tc.name == "multiple" || tc.name == "multiple-one" {
					kind = "multiple"
					choices[1] = "跳过"
				}
				questions := []any{map[string]any{"id": "q1", "text": prompt, "type": kind, "choices": choices, "required": false, "allow_other": true, "choice_policy": "seed"}}
				if tc.extraType != "" {
					extraChoices := []string{}
					switch tc.extraType {
					case "single":
						extraChoices = []string{tc.extra, "取消"}
					case "boolean":
						extraChoices = []string{"__ask_user_yes__", "__ask_user_no__"}
					}
					extra := map[string]any{"id": "q2", "text": "补充说明", "type": tc.extraType, "choices": extraChoices, "required": false}
					if tc.extraType == "single" {
						extra["choice_policy"] = "fixed"
						extra["allow_other"] = false
					}
					// The action is not necessarily the first question.
					questions = append([]any{extra}, questions...)
				}
				frame := map[string]any{"ask_id": id, "questions": questions, "description": "底图生成失败"}
				cardFrames <- algorithmFrame(t, map[string]any{"ask_pending": frame})
				initial, _ := json.Marshal(map[string]any{"conversation_id": id, "stream": true, "query": "生成幻灯片"})
				response := post(initial)
				if err := db.Where("conversation_id = ?", id).Order("seq DESC").First(&history).Error; err != nil || history.RunStatus != "completed" {
					t.Fatalf("persist first turn: %v %s %s", err, history.RunStatus, response.Body.String())
				}
				var ext map[string]any
				if err := json.Unmarshal(history.Ext, &ext); err != nil {
					t.Fatal(err)
				}
				card, _ = ext["ask_pending"].(map[string]any)
				saved, _ := card["questions"].([]any)
				if card["ask_id"] != id || len(saved) != len(questions) || !slices.Equal(askStringSlice(saved[len(saved)-1].(map[string]any)["choices"]), choices) {
					t.Fatalf("unexpected stored card: %+v", card)
				}
			} else {
				history = sidechatTestHistory(t, db.DB, id+"-turn", id, 1, "生成幻灯片", "failed", "completed")
			}
			session := orm.WorkflowSession{ID: id, ConversationID: id, CreateUserID: "owner", WorkflowID: "ppt-workflow",
				Status: "failed", ControllerHost: "lazymind", TriggerHistoryID: history.ID, CurrentStepID: "generate_backgrounds", StateVersion: 9}
			if tc.resume {
				session.Status = "stopped"
			}
			if tc.name == "active-card" || tc.name == "material-card" {
				session.Status = "active"
			}
			if exerciseBudget(id) {
				session = orm.WorkflowSession{}
				if err := db.First(&session, "id = ?", id).Error; err != nil || session.Status != "failed" || session.TriggerHistoryID != history.ID {
					t.Fatalf("exhaustion did not persist failed session for the card: %+v %v", session, err)
				}
			} else if err := db.Create(&session).Error; err != nil {
				t.Fatal(err)
			}
			ctx := map[string]any{"session_id": id}
			if tc.source != "" {
				ctx["synthetic_source"] = tc.source
			}
			if !tc.want {
				ctx["user_authorized_retry"] = true // A caller cannot grant its own retry.
			}
			body := map[string]any{"conversation_id": id, "stream": true, "query": tc.query, "workflow_context": ctx}
			if tc.name == "display-only" {
				body["display_query"] = "重试"
			}
			if tc.resume {
				body["workflow_control"] = map[string]any{"kind": "resume", "session_id": id, "expected_state_version": session.StateVersion}
			}
			if tc.panel {
				body["workflow_control"] = map[string]any{"kind": "retry", "session_id": id, "step_id": "generate_backgrounds", "expected_state_version": session.StateVersion}
			}
			if tc.choice != "" {
				saved := card["questions"].([]any)
				item := saved[len(saved)-1].(map[string]any)
				question := item["text"].(string)
				kind := item["type"].(string)
				choices := askStringSlice(item["choices"])
				display := append([]string(nil), choices...)
				label := tc.choice
				answer := map[string]any{"type": kind, "value": tc.choice}
				switch tc.name {
				case "edited", "multi-edited":
					label = "先不要重试"
					display[0] = label
				case "hidden-denial":
					answer["otherText"] = "不要执行"
				case "freeform":
					label = "重试"
					answer["otherText"] = label
				case "multiple-one":
					answer["value"] = []string{retry}
				case "multiple":
					answer["value"] = []string{retry, "跳过"}
				case "stale":
					sidechatTestHistory(t, db.DB, id+"-new", id, 2, "新任务", "done", "completed")
				case "multi-forged":
					choices[0] = "重试"
					display[0] = "重试"
					answer["value"] = "重试"
				case "forged":
					card["ask_id"] = "not-the-pending-card"
				}
				submitted := []any{map[string]any{"id": item["id"], "text": question, "type": kind, "choices": choices, "custom_choices": display, "answer": answer}}
				body["query"] = question + ": " + label
				if len(saved) > 1 {
					extra := saved[0].(map[string]any)
					var answer any
					if tc.extra != "" {
						answer = map[string]any{"type": tc.extraType, "value": tc.extra}
					}
					extraChoices := askStringSlice(extra["choices"])
					submitted = append([]any{map[string]any{"id": extra["id"], "text": extra["text"], "type": extra["type"], "choices": extraChoices, "custom_choices": extraChoices, "answer": answer}}, submitted...)
					body["query"] = "补充说明: " + tc.extra + "\n" + question + ": " + label
				}
				body["ask_answers_structured"] = map[string]any{"ask_id": card["ask_id"], "questions": submitted}
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			response := post(raw)
			if tc.reject {
				if response.Code != http.StatusBadRequest || len(requests) != 0 {
					t.Fatalf("unexpected request admission: %d", response.Code)
				}
				return
			}
			select {
			case options := <-requests:
				ctx := options.WorkflowContext
				if ctx["session_id"] != id || (ctx["user_authorized_retry"] == true) != tc.want {
					t.Fatalf("received context %+v, want session %s, retry %v", ctx, id, tc.want)
				}
			default:
				t.Fatalf("missing executor request: %d %s", response.Code, response.Body.String())
			}
			if tc.name == "panel" {
				if replay := post(raw); replay.Code != http.StatusConflict || len(requests) != 0 {
					t.Fatalf("replayed panel version admitted: %d %s", replay.Code, replay.Body)
				}
			}
			if tc.name == "selected" || tc.name == "multi-choice" || tc.name == "material-card" {
				var reloaded orm.ChatHistory
				if err := db.First(&reloaded, "id = ?", history.ID).Error; err != nil {
					t.Fatal(err)
				}
				var ext map[string]any
				if json.Unmarshal(reloaded.Ext, &ext) != nil || ext["ask_answered"] != true {
					t.Fatalf("not consumed: %s", reloaded.Ext)
				}
				if replay := post(raw); replay.Code != http.StatusBadRequest || len(requests) != 0 {
					t.Fatalf("replayed answer admitted: %d", replay.Code)
				}
			}
		})
	}
}

// Submit a real advance, lease the new execution and simulate only the failing
// image provider. An exhausted automatic request must never reach the worker.
func failBackgroundAttempt(ctx context.Context, db *orm.DB, id, origin string, blocked bool) error {
	const step = "generate_backgrounds"
	session, err := workflow.GetSession(ctx, db.DB, id)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"operation": "advance", "target_step_id": step, "retry_origin": origin,
		"expected_state_version": session.StateVersion, "hand_off": id == "retry-panel"})
	rec := httptest.NewRecorder()
	workflow.TransitionWorkflowSession(rec, sidechatRequest(http.MethodPost, "/transition", "owner", string(body), map[string]string{"session_id": id}))
	var response struct {
		Data struct {
			Accepted bool   `json:"accepted"`
			TaskID   string `json:"task_id"`
			Error    struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		return err
	}
	if blocked {
		projection := httptest.NewRecorder()
		workflow.GetSessionProjection(projection, sidechatRequest(http.MethodGet, "/projection", "owner", "", map[string]string{"session_id": id}))
		var snapshot struct {
			Data struct {
				Display    displaystate.View
				Projection graphengine.Projection
			}
		}
		if json.Unmarshal(projection.Body.Bytes(), &snapshot) != nil || snapshot.Data.Display.Status != "failed" || !slices.Contains(snapshot.Data.Projection.Retryable, step) {
			return fmt.Errorf("missing retryable failure on reload: %s", projection.Body)
		}
		count, err := workflowstore.New(db.DB).AutomaticAttemptCount(ctx, id, step)
		if err != nil || count != workflowstore.MaxAutomaticWorkflowStepAttempts || rec.Code != http.StatusConflict ||
			response.Data.Accepted || response.Data.TaskID != "" || response.Data.Error.Code != "WORKFLOW_AUTOMATIC_RETRY_LIMIT_EXCEEDED" {
			return fmt.Errorf("expected automatic limit, count=%d err=%v, got %d %s", count, err, rec.Code, rec.Body)
		}
		return nil
	}
	if rec.Code != http.StatusOK || !response.Data.Accepted || response.Data.TaskID == "" {
		return fmt.Errorf("%s advance failed: %d %s", origin, rec.Code, rec.Body)
	}
	var row orm.WorkflowSessionStep
	if err := db.First(&row, "session_id = ? AND task_id = ?", id, response.Data.TaskID).Error; err != nil {
		return err
	}
	executions := attempt.New(db.DB, attempt.Config{})
	claim, err := executions.ClaimAttemptForHost(ctx, row.ID, "retry-worker", "lazymind")
	if err != nil {
		return err
	}
	if err := executions.WithControlTransaction(db.DB).Terminal(ctx, row.ID, claim.LeaseToken, "failed", "", json.RawMessage("{}")); err != nil {
		return err
	}
	return workflow.FinalizeHostAttempt(ctx, db.DB, id, step, row.ID, "failed")
}

func TestGrantBoundWorkflowRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		body map[string]any
		want bool
	}{
		{"matched", map[string]any{"workflow_context": map[string]any{"session_id": "active"}}, true},
		{"other session", map[string]any{"workflow_context": map[string]any{"session_id": "other"}}, false},
		{"missing session", map[string]any{"workflow_context": map[string]any{}}, false},
		{"missing context", map[string]any{}, false},
		{"null context", map[string]any{"workflow_context": nil}, false},
		{"typed nil", map[string]any{"workflow_context": map[string]any(nil)}, false},
		{"invalid context", map[string]any{"workflow_context": "active"}, false},
		{"nil body", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, _ := json.Marshal(tc.body)
			grantBoundWorkflowRetry(tc.body, "active")
			wc, _ := tc.body["workflow_context"].(map[string]any)
			if (wc["user_authorized_retry"] == true) != tc.want {
				t.Fatalf("unexpected retry authorization: %v", tc.body)
			}
			if after, _ := json.Marshal(tc.body); !tc.want && string(after) != string(before) {
				t.Fatalf("unbound request changed from %s to %s", before, after)
			}
		})
	}
}
