package displaystate

import (
	"encoding/json"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
	"testing"
	"time"
)

func TestCanceledUserStopDisplay(t *testing.T) {
	for _, tc := range []struct {
		name, session, step, task, summary, terminal, want string
		stopMarker, newer                                  bool
	}{
		{name: "legacy British cancellation", session: "waiting", step: "cancelled", task: "cancelled", summary: legacyUserStopSummary, want: "paused"},
		{name: "canonical cancellation", session: "waiting", step: "canceled", task: "canceled", summary: legacyUserStopSummary, want: "paused"},
		{name: "controller failure after legacy stop", session: "failed", step: "cancelled", task: "canceled", summary: legacyUserStopSummary, want: "failed"},
		{name: "durable user stop reason", session: "waiting", step: "canceled", terminal: "WORKFLOW_STOPPED", want: "paused"},
		{name: "durable session stop", session: "waiting", step: "canceled", stopMarker: true, want: "paused"},
		{name: "ordinary cancellation", session: "waiting", step: "canceled", task: "canceled", summary: "task execution interrupted", want: "failed"},
		{name: "unexplained legacy cancellation", session: "waiting", step: "cancelled", want: "failed"},
		{name: "actual execution failure", session: "failed", step: "failed", stopMarker: true, want: "failed"},
		{name: "new attempt after stop", session: "failed", step: "canceled", stopMarker: true, newer: true, want: "failed"},
		{name: "resume owns new preparation", session: "active", step: "canceled", stopMarker: true, want: "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.WorkflowSessionStep{}, &orm.WorkflowRevision{}, &orm.WorkflowApprovalPreference{}, &orm.WorkflowReviewCheckpoint{}, &orm.SubAgentTask{})
			now := time.Now().UTC()
			session := orm.WorkflowSession{ID: "session", Status: tc.session, WorkflowRevisionID: "revision"}
			if tc.stopMarker {
				session.LastStoppedAt = &now
			}
			graph := graphengine.CompiledStateGraph{Nodes: map[string]graphengine.CompiledNode{"step": {ID: "step"}}}
			if err := db.Create(&orm.WorkflowRevision{ID: "revision", WorkflowResourceID: "resource", RevisionNo: 1, CompiledGraph: graph.JSON()}).Error; err != nil {
				t.Fatal(err)
			}
			created := now.Add(-time.Second)
			if tc.newer {
				created = now.Add(time.Second)
			}
			step := orm.WorkflowSessionStep{ID: "attempt", SessionID: session.ID, StepID: "step", TaskID: "task", Status: tc.step, TerminalCode: tc.terminal, Validity: "effective", Attempt: 1, CreatedAt: created, UpdatedAt: now}
			if err := db.Create(&step).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Exec("UPDATE plugin_session_steps SET status = ? WHERE id = ?", tc.step, step.ID).Error; err != nil {
				t.Fatal(err)
			}
			if tc.task != "" {
				if err := db.Create(&orm.SubAgentTask{InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`), ID: "task", ConversationID: "conversation", Status: tc.task, Summary: tc.summary, CreatedAt: created, UpdatedAt: now}).Error; err != nil {
					t.Fatal(err)
				}
			}
			view, err := Read(db.DB, session)
			if err != nil {
				t.Fatal(err)
			}
			if view.Status != tc.want {
				t.Fatalf("display=%+v want=%s", view, tc.want)
			}
			if tc.want == "paused" && view.Reason != "user_stopped" {
				t.Fatalf("missing stop reason: %+v", view)
			}
		})
	}
}
