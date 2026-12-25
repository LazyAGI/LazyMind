package displaystate

import (
	"encoding/json"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestNativeRetryCompletionExposesNextStep(t *testing.T) {
	for _, sample := range []struct {
		name, driver, step, successor, want, reason string
	}{
		{"successful retry", "completed", "succeeded", "", "waiting", "next_step_required"},
		{"completed without steps", "completed", "", "", "waiting", "next_step_required"},
		{"failed owner after child success", "failed", "succeeded", "", "failed", "controller_failed"},
		{"failed without steps", "failed", "", "", "failed", "controller_failed"},
		{"live owner without steps", "generating", "", "", "running", "preparing"},
		{"failed owner with live child", "failed", "succeeded", "running", "running", "executing"},
		{"driver still coordinating", "generating", "succeeded", "", "running", "preparing"},
		{"missing bound driver", "", "succeeded", "", "running", "preparing"},
		{"failed retry", "completed", "failed", "", "failed", "failed"},
		{"queued successor", "completed", "succeeded", "queued", "running", "executing"},
		{"running successor", "completed", "succeeded", "running", "running", "executing"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.WorkflowSessionStep{}, &orm.ChatHistory{})
			session := orm.WorkflowSession{ID: "session", ConversationID: "conversation", Status: "active",
				ControllerHost: "lazymind", TriggerHistoryID: "original-turn",
				ControlBindingJSON: `{"chat_history_id":"retry-turn"}`}
			original := orm.ChatHistory{ID: "original-turn", ConversationID: session.ConversationID, RunStatus: "completed"}
			if err := db.Create(&original).Error; err != nil {
				t.Fatal(err)
			}
			if sample.driver != "" {
				retry := orm.ChatHistory{ID: "retry-turn", ConversationID: session.ConversationID, RunStatus: sample.driver}
				if err := db.Create(&retry).Error; err != nil {
					t.Fatal(err)
				}
			}
			for attempt := 1; attempt <= 3 && sample.step != ""; attempt++ {
				status, validity := "failed", "stale"
				if attempt == 3 {
					status, validity = sample.step, "effective"
				}
				row := orm.WorkflowSessionStep{ID: string(rune('a' + attempt)), SessionID: session.ID,
					StepID: "experiment", TaskID: string(rune('a' + attempt)), Attempt: attempt,
					Status: status, Validity: validity, CreatedAt: time.Now().UTC()}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			if sample.successor != "" {
				row := orm.WorkflowSessionStep{ID: "next", SessionID: session.ID, StepID: "analyze",
					TaskID: "next", Status: sample.successor, Validity: "effective", CreatedAt: time.Now().UTC()}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			view, err := Read(db.DB, session)
			if err != nil || view.Status != sample.want || view.Reason != sample.reason {
				t.Fatalf("view=%+v err=%v want=%s/%s", view, err, sample.want, sample.reason)
			}
			event, err := Enrich(db.DB, session, json.RawMessage(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			var payload struct {
				Display View `json:"display"`
			}
			if err := json.Unmarshal(event, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Display != view {
				t.Fatalf("reload and event disagree: %+v %+v", view, payload.Display)
			}
		})
	}
}

func TestNativeQuestionOverridesNextStepOnlyForCurrentUnansweredCard(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.WorkflowSessionStep{}, &orm.ChatHistory{}, &orm.SubAgentTask{})
	session := orm.WorkflowSession{ID: "session", ConversationID: "chat", ControllerHost: "lazymind",
		WorkflowMode: "dynamic", CurrentStepID: "collect", TriggerHistoryID: "first", ControlBindingJSON: `{"chat_history_id":"owner"}`}
	card := json.RawMessage(`{"ask_pending":{"ask_id":"card","questions":[{"id":"fact","text":"补充素材？"}]}}`)
	for _, history := range []orm.ChatHistory{
		{ID: "first", Seq: 1, ConversationID: "chat", RunStatus: "completed", Ext: card},
		{ID: "owner", Seq: 2, ConversationID: "chat", RunStatus: "completed", Ext: card},
	} {
		if err := db.Create(&history).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "attempt", StepID: "collect", TaskID: "task",
		SessionID: session.ID, Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.SubAgentTask{ID: "task", ConversationID: "chat", InputSlots: json.RawMessage("[]"),
		OutputSlots: json.RawMessage("[]"), Params: json.RawMessage(`{"hand_off":true,"workflow_mode":"dynamic","session_id":"session","step_id":"collect"}`)}).Error; err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"active", "waiting"} {
		session.Status = status
		for _, tc := range []struct {
			ext     json.RawMessage
			pending bool
		}{
			{card, true},
			{json.RawMessage(`{"ask_pending":{"ask_id":"card","questions":[{}]},"ask_answered":true}`), false},
			{json.RawMessage(`{"ask_pending":{"ask_id":"mail","mail_draft_only":true,"questions":[{}]}}`), false},
			{json.RawMessage(`{"ask_pending":{"ask_id":"mail","mail_draft":{},"questions":[{}]}}`), false},
			{json.RawMessage(`{"ask_pending":{"ask_id":"env","env_input":{},"questions":[{}]}}`), false},
			{json.RawMessage("{}"), false},
		} {
			if err := db.Model(&orm.ChatHistory{}).Where("id = ?", "owner").Update("ext", tc.ext).Error; err != nil {
				t.Fatal(err)
			}
			got, err := Read(db.DB, session)
			if err != nil || got.ChatHistoryID != "owner" || got.InputRequest != nil {
				t.Fatalf("Chat owns its card: %+v %v", got, err)
			}
			if tc.pending {
				if got.Status != "waiting_input" || got.InputStepID != "collect" || got.Reason != "user_input_required" {
					t.Errorf("%s: pending card shows %+v", status, got)
				}
			} else if got.Status != "waiting" || got.Reason != "next_step_required" {
				t.Errorf("%s: no pending card: %+v", status, got)
			}
		}
	}
	if err := db.Model(&orm.ChatHistory{}).Where("id = ?", "owner").Update("ext", card).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.ChatHistory{ID: "next", ConversationID: "chat", Seq: 3, RunStatus: "completed"}).Error; err != nil {
		t.Fatal(err)
	}
	if got, err := Read(db.DB, session); err != nil || got.Reason != "next_step_required" {
		t.Fatalf("superseded card should be read-only: %+v %v", got, err)
	}
}
