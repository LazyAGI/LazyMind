package executor

import (
	"encoding/json"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/taskcenter"
)

func TestArtifactPublicationExposesExternalResultsWithoutChatTrace(t *testing.T) {
	const confirmation = "<send_user_message>\n确认执行\n</send_user_message>"
	for _, test := range []struct {
		name        string
		host        string
		intent      string
		sourceTitle string
		wantTitle   string
	}{
		{name: "original request", host: "external-agent", intent: `{"text":"论文四页总结"}`, wantTitle: "论文四页总结"},
		{name: "bound confirmation title", host: "external-agent", intent: `{"text":"论文四页总结"}`, sourceTitle: confirmation, wantTitle: "论文四页总结"},
		{name: "confirmation only", host: "external-agent", intent: `{"text":"<send_user_message>\n确认执行\n</send_user_message>"}`, wantTitle: "论文简报"},
		{name: "parameters only", host: "external-agent", intent: `{"text":"\n\nConfirmed workflow parameters:\n{\"layout\":\"摘要\"}","clarification_values":{"layout":"摘要"}}`, wantTitle: "论文简报"},
		{name: "native runtime", host: "lazymind", intent: `{"text":"论文四页总结"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.WorkflowSession{}, &orm.WorkflowSlotRevision{}, &orm.WorkflowHumanArtifact{},
				&orm.WorkflowSlotOrder{}, &orm.WorkflowEvent{}, &orm.WorkflowAttemptInputBinding{}, &orm.WorkflowRouteDecision{},
				&orm.WorkflowInputBinding{}, &orm.Conversation{}, &orm.TaskCenterTask{}, &orm.ChatHistory{}, &orm.WorkflowResource{})
			now := time.Now().UTC()
			resource := orm.WorkflowResource{ID: "resource", WorkflowID: "ppt", WorkflowRef: "builtin:ppt",
				OwnerScope: "builtin", SourceType: "builtin", RelativeRoot: "builtin/ppt", Name: "论文简报"}
			if err := db.Create(&resource).Error; err != nil {
				t.Fatal(err)
			}
			session := orm.WorkflowSession{ID: "run", OriginHost: test.host, ControllerHost: test.host, OriginRef: "independent-agent",
				WorkflowID: resource.WorkflowID, WorkflowRef: resource.WorkflowRef, CreateUserID: "owner",
				IntentContext: test.intent, CreatedAt: now, UpdatedAt: now}
			if test.sourceTitle != "" {
				session.ConversationID = "codex-conversation"
				if err := db.Create(&orm.Conversation{ID: session.ConversationID, DisplayName: test.sourceTitle,
					BaseModel: orm.BaseModel{CreateUserID: session.CreateUserID}}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Create(&session).Error; err != nil {
				t.Fatal(err)
			}
			sink := DBArtifactSink{DB: db.DB}
			attempt := AttemptContext{AttemptID: "attempt", SessionID: session.ID, StepID: "outline", AttemptNo: 1,
				OutputCardinality: map[string]string{"outline": "single"}}
			artifact := Artifact{Slot: "outline", Seq: 1, ContentType: "text", Value: json.RawMessage(`{"text":"# Overview"}`)}
			for range 2 {
				if err := sink.Save(t.Context(), attempt, artifact); err != nil {
					t.Fatal(err)
				}
			}
			var conversations []orm.Conversation
			if err := db.Where("source_type = ?", taskcenter.ExternalWorkflowConversationSource).Find(&conversations).Error; err != nil {
				t.Fatal(err)
			}
			if test.wantTitle == "" {
				if len(conversations) != 0 {
					t.Fatal("native runtime created an external result conversation")
				}
			} else if len(conversations) != 1 || taskcenter.ExternalWorkflowSessionID(conversations[0]) != session.ID {
				t.Fatalf("published artifact did not expose one result conversation: %+v", conversations)
			} else if conversations[0].DisplayName != test.wantTitle {
				t.Fatalf("result title = %q, want %q", conversations[0].DisplayName, test.wantTitle)
			}
			var count int64
			if err := db.Model(&orm.ChatHistory{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("artifact publication created chat trace: count=%d err=%v", count, err)
			}
			var storedSession orm.WorkflowSession
			if err := db.First(&storedSession, "id = ?", session.ID).Error; err != nil || storedSession.ConversationID != session.ConversationID {
				t.Fatalf("publication changed runtime conversation scope: %q, want %q, err=%v", storedSession.ConversationID, session.ConversationID, err)
			}
		})
	}
}
