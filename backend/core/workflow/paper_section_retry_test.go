package workflow

import (
	"encoding/json"
	"fmt"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

func TestPaperSectionRetry(t *testing.T) {
	for _, host := range []string{"lazymind", "external-agent"} {
		t.Run(host, func(t *testing.T) {
			db, hash := setupBatchTransitionSession(t)
			oldDB, oldState := store.DB(), store.State()
			store.Init(db.DB, db.DB, nil)
			t.Cleanup(func() { store.Init(oldDB, oldDB, oldState) })
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var revision orm.WorkflowRevision
			must(db.First(&revision, "id = ?", "batch-revision").Error)
			var graph graphengine.CompiledStateGraph
			must(json.Unmarshal(revision.CompiledGraph, &graph))
			step := "write_document"
			graph.Nodes[step] = graphengine.CompiledNode{ID: step, Route: "all", Execution: &graphengine.StepExecution{
				Version: "1", OutputValidator: graphengine.PaperAgentOutputValidator,
				Tools: []graphengine.ExecutionTool{{Name: "paper_save_section", Source: "package"}},
			}}
			graph.ControlEdges = append(graph.ControlEdges, graphengine.CompiledEdge{ID: "start-write", From: "__start__", To: step})
			must(db.Model(&revision).Update("compiled_graph", graph.JSON()).Error)
			must(db.Model(&orm.WorkflowSession{}).Where("id = ?", "batch-session").Updates(map[string]any{
				"controller_host": host, "intent_context": `{"text":"write a paper"}`,
			}).Error)
			version := int64(4)
			begin := func(operation, request string) orm.WorkflowSessionStep {
				t.Helper()
				task := fmt.Sprintf("chapter-task-%d", version)
				response, _ := transitionWorkflowSession(t.Context(), db.DB, "batch-session", transitionCommandRequest{
					CommandID: task, Operation: operation, RetryOrigin: "user", ExpectedStateVersion: version, GraphHash: hash,
					Targets: []transitionTarget{{TargetStepID: step, TaskID: task, UserInput: request}},
				})
				if !response.Accepted {
					t.Fatalf("transition rejected: %+v", response.Error)
				}
				version = response.StateVersion
				var row orm.WorkflowSessionStep
				must(db.First(&row, "task_id = ?", response.TaskID).Error)
				return row
			}
			contextOf := func(row orm.WorkflowSessionStep) executor.AttemptContext {
				t.Helper()
				value, err := (executor.DBContextLoader{DB: db.DB}).LoadAttemptContext(t.Context(), row.ID)
				must(err)
				return value
			}
			first := begin("execute", "use these results")
			must(db.Model(&first).Update("status", StepStatusFailed).Error)
			retry := begin("retry", "重试")
			if got := contextOf(retry); got.PaperDraftRoot != first.ID || got.UserRequest != "use these results" {
				t.Fatalf("retry lost generation or request: %+v", got)
			}
			must(db.Model(&retry).Update("status", StepStatusFailed).Error)
			changed := begin("retry", "write in English instead")
			if got := contextOf(changed); got.PaperDraftRoot != "" || got.UserRequest != "write in English instead" {
				t.Fatal("changed request reused the old draft")
			}
			must(db.Model(&changed).Update("status", StepStatusFailed).Error)
			must(db.Where("attempt_id = ?", changed.ID).Delete(&orm.WorkflowOutbox{}).Error)
			fresh := begin("retry", "重试")
			if got := contextOf(fresh); got.PaperDraftRoot != "" {
				t.Fatalf("retry without the previous outbox should start a fresh draft: %+v", got)
			}
		})
	}
}
