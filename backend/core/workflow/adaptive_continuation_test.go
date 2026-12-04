package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/workflow/graphengine"
)

func TestAdaptiveFailedBoundaryPreservesReadySibling(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "__start__: [{to: a}]", "__start__: [{to: a}, {to: b}]", 1)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "a: [{to: b}]", "a: [{to: __end__}]", 1)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "inputs: [{material: source, required: true}], ", "", 1)
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", parent.BaseResourceID).Error; err != nil {
		t.Fatal(err)
	}
	rev, err := saveAdaptiveRevision(db, &resource, files, "parallel review", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": rev.ID, "graph_hash": rev.GraphHash, "status": "failed"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&parent).Update("revision_id", rev.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "a1", TaskID: "task-a", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "failed", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("stop_reason", "no_improvement").Error; err != nil {
		t.Fatal(err)
	}
	possible, err := adaptiveCanContinue(t.Context(), db, s, run)
	if err != nil || !possible {
		t.Fatalf("bad fixture: possible=%v err=%v", possible, err)
	}
	settled, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if settled {
		t.Fatalf("failed boundary terminated workflow with an executable sibling: %+v", adaptiveResult(t, db, s))
	}
	s.ApprovalPreferences = orm.WorkflowApprovalSnapshot{"b": false}
	if err := db.Model(&s).Update("approval_preferences", s.ApprovalPreferences).Error; err != nil {
		t.Fatal(err)
	}
	response, status := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "continue-sibling", TaskID: "task-b", Operation: "execute", TargetStepID: "b", ExpectedStateVersion: s.StateVersion})
	if status != 200 || !response.Accepted {
		t.Fatalf("ready sibling could not actually dispatch: %d %+v", status, response.Error)
	}
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("task_id=?", "task-b").Update("status", "failed").Error; err != nil {
		t.Fatal(err)
	}
	settled, err = adaptiveBoundaryShouldStop(t.Context(), db, s.ID, false, true)
	if err != nil || !settled || adaptiveResult(t, db, s).Result != "failed" {
		t.Fatalf("blocked workflow did not settle after all branches failed: settled=%v err=%v", settled, err)
	}
}

func TestAdaptiveAutoContinuationDoesNotEvaluateTwice(t *testing.T) {
	for _, mode := range []string{"assessed", "amended", "assessment_error", "budget_stopped", "disabled", "disabled_during_assessment"} {
		t.Run(mode, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			run, err := ensureAdaptiveRun(db, s)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "budget_stopped" {
				if err := db.Model(&run).Update("stop_reason", "no_improvement").Error; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "disabled" {
				if err := db.Model(&s).Update("adaptive_enabled", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			evaluations := 0
			_, evaluationErr := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "terminal-task", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				evaluations++
				if mode == "disabled_during_assessment" {
					if response := adaptiveRequest(t, SetAdaptiveEnabled, http.MethodPut, s.ID, "", s.CreateUserID, `{"enabled":false}`); response.Code != http.StatusOK {
						t.Fatal(response.Body.String())
					}
				}
				if mode == "assessment_error" {
					return adaptiveProposal{}, fmt.Errorf("assessment provider unavailable")
				}
				if mode == "amended" {
					return updateProposal(), nil
				}
				return adaptiveProposal{Summary: "Persisted boundary assessment", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
			})
			if (evaluationErr != nil) != (mode == "assessment_error") {
				t.Fatalf("assessment setup: %v", evaluationErr)
			}
			// A reused adaptive assessment must retain the package's deterministic
			// check evidence just as the ordinary driver path does.
			withChecks := mode == "assessed" || mode == "disabled"
			if withChecks {
				graph, err := loadSessionGraph(t.Context(), db, &s)
				if err != nil {
					t.Fatal(err)
				}
				graph.Runtime.PostStepChecks = []graphengine.PostStepCheck{{StepID: "a", Tool: "check_ready"}}
				if err := db.Model(&orm.WorkflowRevision{}).Where("id=?", s.WorkflowRevisionID).Update("compiled_graph", graph.JSON()).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&orm.WorkflowSessionStep{ID: "checked-attempt", SessionID: s.ID, StepID: "a", TaskID: "terminal-task", Attempt: 1, Status: "succeeded", Validity: "effective"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&orm.SubAgentStep{ID: "check-result", TaskID: "terminal-task", Role: "tool", Seq: 1, Content: json.RawMessage(`{"tool_results":[{"tool_call_id":"post-step-check-1","name":"check_ready","result":{"ok":true,"value":"deterministic-ready"}}]}`)}).Error; err != nil {
					t.Fatal(err)
				}
			}
			var driverCalls atomic.Int32
			driverRequests := make(chan string, 1)
			requests := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/workflow/driver" {
					driverCalls.Add(1)
					var body struct {
						StepResult string `json:"step_result"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						http.Error(w, err.Error(), 400)
						return
					}
					driverRequests <- body.StepResult
					_ = json.NewEncoder(w).Encode(map[string]string{"message": "Legacy quality assessment"})
					return
				}
				if r.URL.Path == "/conversations:chat" {
					var body struct {
						Query string `json:"query"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						http.Error(w, err.Error(), 400)
						return
					}
					requests <- body.Query
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: [DONE]\n\n")
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			t.Setenv("LAZYMIND_CORE_SELF_URL", server.URL)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := make(chan struct{}, 1)
			advanceAutoMode(ctx, db, nil, "terminal-task", "succeeded", "done", func(kind string, payload map[string]any) {
				if kind == "auto_chat_started" {
					cancel()
					ready <- struct{}{}
				}
			}, &WorkflowChatContext{SessionID: s.ID, WorkflowID: s.WorkflowID, StepID: "a", ConvID: s.ConversationID, UserID: s.CreateUserID, WorkflowMode: "auto"})
			var message string
			select {
			case message = <-requests:
			case <-time.After(3 * time.Second):
				t.Fatal("continuation was not dispatched")
			}
			select {
			case <-ready:
			case <-time.After(3 * time.Second):
				t.Fatal("continuation not acknowledged")
			}
			want := map[string]string{"assessed": "Persisted boundary assessment", "amended": "本轮工作流版本已变更", "assessment_error": "assessment provider unavailable", "budget_stopped": "no_improvement", "disabled": "Legacy quality assessment", "disabled_during_assessment": "动态优化已关闭"}[mode]
			if !strings.Contains(message, want) {
				t.Fatalf("wrong continuation: %s", message)
			}
			expectedDriver, expectedEvaluation := int32(0), 1
			if mode == "disabled" {
				expectedDriver, expectedEvaluation = 1, 0
			}
			if mode == "budget_stopped" {
				expectedEvaluation = 0
			}
			if withChecks {
				evidence := message
				if mode == "disabled" {
					select {
					case evidence = <-driverRequests:
					default:
						t.Fatal("driver did not receive check evidence")
					}
				}
				if !strings.Contains(evidence, "check_ready") || !strings.Contains(evidence, "deterministic-ready") {
					t.Fatalf("lost deterministic checks: %s", evidence)
				}
			}
			if driverCalls.Load() != expectedDriver || evaluations != expectedEvaluation {
				t.Fatalf("duplicate or unexpected evaluator: driver=%d adaptive=%d", driverCalls.Load(), evaluations)
			}
		})
	}
}

func TestAdaptiveContinuationDoesNotReuseAnotherTaskAssessment(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "previous-task", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		return adaptiveProposal{Summary: "Previous task assessment", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	message, reused, err := adaptiveContinuationMessage(t.Context(), db, s, "unassessed-task")
	if err != nil || !reused || strings.Contains(message, "Previous task assessment") {
		t.Fatalf("stale assessment reused: %q %v", message, err)
	}
	if err := db.Model(&s).Update("adaptive_attempt_id", "newer-task").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := adaptiveContinuationMessage(t.Context(), db, s, "previous-task"); !errors.Is(err, errAdaptiveConflict) {
		t.Fatalf("superseded callback was allowed to continue: %v", err)
	}
}

func TestAdaptiveSkipFinalComparisonCanRestoreAndContinue(t *testing.T) {
	db, s, _, _ := adaptiveCompletedChain(t)
	// The fake continuation accepts the request but dispatches no worker. Wait
	// for its normal idle settlement before closing the fixture database.
	settled := make(chan struct{}, 1)
	previousRuntimeChanged := OnAcademicRuntimeChanged
	OnAcademicRuntimeChanged = func(ctx context.Context, db *gorm.DB, sessionID string) {
		var current orm.WorkflowSession
		if sessionID == s.ID && db.WithContext(ctx).First(&current, "id=?", sessionID).Error == nil && current.Status == SessionStatusFailed {
			select {
			case settled <- struct{}{}:
			default:
			}
		}
	}
	t.Cleanup(func() { OnAcademicRuntimeChanged = previousRuntimeChanged })
	if err := db.Delete(&orm.WorkflowSessionStep{}, "id=?", "b1").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&orm.WorkflowAttemptInputBinding{}, "attempt_id=?", "b1").Error; err != nil {
		t.Fatal(err)
	}
	s.ApprovalPreferences = orm.WorkflowApprovalSnapshot{"b": false}
	if err := db.Model(&s).Update("approval_preferences", s.ApprovalPreferences).Error; err != nil {
		t.Fatal(err)
	}
	adaptiveMaterial(t, db, s, "supplied final delivery")
	var optimizerCalls, driverCalls atomic.Int32
	continued := make(chan string, 1)
	failures := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workflow/optimize":
			count := optimizerCalls.Add(1)
			var request adaptiveEvaluation
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			p := actionProposal("skip_step", "b")
			p.Experiment = &adaptiveExperiment{Hypothesis: "Existing output makes this step unnecessary", Checks: []adaptiveExecutionCheck{{Kind: "step_skipped", StepID: "b"}}}
			p.Assessment = testAdaptiveVerdict("needs_improvement", 0)
			p.Feedback = groundedFeedback()
			p.Feedback.Requirements[0] = adaptiveRequirement{ID: "r1", Kind: "constraint", Source: "a:0", Quote: "Source must be grounded.", Meaning: "Keep sourced outputs"}
			p.Feedback.Gaps[0].StepID = "b"
			p.Feedback.Gaps[0].ArtifactIDs = nil
			p.Operations[0].GapID = "g1"
			if count == 2 {
				if request.Comparison == nil {
					failures <- "missing independent comparison after skip"
				}
				p = adaptiveProposal{Comparison: &adaptiveComparison{Preferred: "tie", Reason: "Skipping adds no improvement to the delivery", A: testAdaptiveVerdict("needs_improvement", 0), B: testAdaptiveVerdict("needs_improvement", 0)}}
			}
			if count > 2 {
				failures <- "unexpected extra optimization"
			}
			_ = json.NewEncoder(w).Encode(p)
		case "/api/workflow/driver":
			driverCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "unexpected second evaluator"})
		case "/conversations:chat":
			var body struct {
				Query string `json:"query"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			continued <- body.Query
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	t.Setenv("LAZYMIND_CORE_SELF_URL", server.URL)
	modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
	t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
	acknowledged := make(chan struct{}, 1)
	OnSubAgentDone(t.Context(), db, nil, "task-a", "succeeded", "source ready", func(kind string, payload map[string]any) {
		if kind == "workflow_error" {
			failures <- fmt.Sprint(payload["message"])
		}
		if kind == "auto_chat_started" {
			acknowledged <- struct{}{}
		}
	}, &WorkflowChatContext{SessionID: s.ID, WorkflowID: s.WorkflowID, StepID: "a", ConvID: s.ConversationID, UserID: s.CreateUserID, WorkflowMode: "auto"})
	select {
	case message := <-continued:
		if !strings.Contains(message, "本轮工作流版本已变更") {
			t.Fatalf("wrong assessment forwarded: %s", message)
		}
	case failure := <-failures:
		t.Fatal(failure)
	case <-time.After(5 * time.Second):
		t.Fatal("post-skip amendment did not continue")
	}
	select {
	case <-acknowledged:
	case <-time.After(3 * time.Second):
		t.Fatal("continuation not acknowledged")
	}
	if optimizerCalls.Load() != 2 || driverCalls.Load() != 0 {
		t.Fatalf("wrong calls: optimizer=%d driver=%d", optimizerCalls.Load(), driverCalls.Load())
	}
	select {
	case <-settled:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted continuation did not finish its idle settlement")
	}
}
