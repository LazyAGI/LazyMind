package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
)

func testRepo(t *testing.T) *Repository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if err := repo.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.AutoMigrate(&orm.WorkflowAttemptInputBinding{}, &orm.WorkflowRouteDecision{}, &orm.WorkflowApprovalPreference{}); err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestWaitTaskStatusesReturnsConcreteFailureReason(t *testing.T) {
	repo := testRepo(t)
	if err := repo.db.AutoMigrate(&orm.SubAgentTask{}, &orm.SubAgentStep{}, &orm.WorkflowSessionStep{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	taskID := "task-image"
	summary := "image_generator: provider returned no generated image files"
	if err := repo.db.Table("sub_agent_tasks").Create(map[string]any{
		"id": taskID, "conversation_id": "conversation-1", "agent_type": "workflow_step",
		"seq_in_conversation": 1, "title": "image-workflow:generate_image", "mode": "manual", "status": "failed",
		"summary": summary, "last_heartbeat": now, "created_at": now, "updated_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	step := orm.WorkflowSessionStep{
		ID: "attempt-image", SessionID: "session-image", StepID: "generate_image",
		Attempt: 1, TaskID: taskID, Status: "failed", Validity: "effective",
		TerminalCode: "LAZYMIND_EXECUTION_FAILED", ResultJSON: `{}`,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.db.Create(&step).Error; err != nil {
		t.Fatal(err)
	}
	toolStep := orm.SubAgentStep{
		ID: "tool-step-image", TaskID: taskID, Seq: 1, Role: "tool",
		Content:   json.RawMessage(`{"tool_results":[{"name":"check_image_workflow_capabilities","result":{"ok":false,"value":"MEDIA_CAPABILITY_DEPENDENCY_MISSING {\"status\":\"blocked\",\"missing\":[{\"id\":\"video_generator\"}]}"}}]}`),
		CreatedAt: now,
	}
	if err := repo.db.Create(&toolStep).Error; err != nil {
		t.Fatal(err)
	}

	statuses, err := repo.WaitTaskStatuses(t.Context(), step.SessionID, []string{taskID})
	if err != nil {
		t.Fatal(err)
	}
	want := `MEDIA_CAPABILITY_DEPENDENCY_MISSING {"status":"blocked","missing":[{"id":"video_generator"}]}`
	if got := statuses[taskID].FailureReason; got != want {
		t.Fatalf("failure reason = %q, want %q", got, want)
	}
}

func TestBackgroundAttemptReceipts(t *testing.T) {
	repo := testRepo(t)
	if err := repo.db.AutoMigrate(&orm.SubAgentTask{}, &orm.SubAgentStep{}, &orm.WorkflowSessionStep{}); err != nil {
		t.Fatal(err)
	}
	for i, status := range []string{"failed", "succeeded"} {
		step := orm.WorkflowSessionStep{
			ID: status, SessionID: "session", StepID: "generate_backgrounds",
			Attempt: i + 1, TaskID: status, Status: status, Validity: "effective", ResultJSON: "{}",
		}
		if err := repo.db.Create(&step).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i, event := range []struct{ task, result string }{
		{"failed", `{"ok": false, "value": "provider HTTP 402"}`},
		{"failed", `{"ok":false,"value":"exceeded the per-step call cap (1)"}`},
		{"succeeded", `{"ok":true,"value":{"generated_count":4,"reused_count":0}}`},
	} {
		content, _ := json.Marshal(map[string]any{"tool_results": []any{attemptToolResult{
			Name: "ppt_generate_background_images", Result: event.result,
		}}})
		row := orm.SubAgentStep{ID: fmt.Sprint(i), TaskID: event.task, Role: "tool", Seq: i + 1, Content: content}
		if err := repo.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	statuses, err := repo.WaitTaskStatuses(t.Context(), "session", []string{"failed", "succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses["failed"].FailureReason; !strings.Contains(got, "HTTP 402") {
		t.Fatalf("original failure lost: %q", got)
	}
	if counts := statuses["succeeded"].BackgroundCounts; counts == nil || *counts.Generated != 4 || *counts.Reused != 0 {
		t.Fatalf("wrong background counts: %+v", counts)
	}
}

func TestWaitTaskStatusesWaitsForAllPauseReceipts(t *testing.T) {
	for _, pendingTask := range []string{"selected", "parallel"} {
		t.Run(pendingTask, func(t *testing.T) {
			repo := testRepo(t)
			if err := repo.db.AutoMigrate(&orm.SubAgentTask{}, &orm.SubAgentStep{}, &orm.WorkflowSessionStep{}); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"selected", "parallel"} {
				code := "WORKFLOW_STOPPED"
				if id == pendingTask {
					code = "WORKFLOW_STOP_REQUESTED"
				}
				if err := repo.db.Create(&orm.WorkflowSessionStep{
					ID: id, SessionID: "session", TaskID: id, StepID: id, Attempt: 1,
					Status: "interrupted", TerminalCode: code,
				}).Error; err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if _, err := repo.WaitTaskStatuses(ctx, "session", []string{"selected"}); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Chat was released before executor exit: %v", err)
			}
			if err := repo.db.Model(&orm.WorkflowSessionStep{}).Where("id = ?", pendingTask).
				Update("terminal_code", "WORKFLOW_STOPPED").Error; err != nil {
				t.Fatal(err)
			}
			statuses, err := repo.WaitTaskStatuses(t.Context(), "session", []string{"selected"})
			if err != nil || statuses["selected"].TerminalCode != "WORKFLOW_STOPPED" {
				t.Fatalf("confirmed pause did not release Chat: %+v, %v", statuses, err)
			}
		})
	}
}

func TestAttemptFailureReasonFallsBackToHostedResult(t *testing.T) {
	row := orm.WorkflowSessionStep{
		Status:       "failed",
		ResultJSON:   `{"error":"video_generator authentication failed"}`,
		TerminalCode: "EXECUTION_FAILED",
	}
	if got := attemptFailureReason(row, nil, nil); got != "video_generator authentication failed" {
		t.Fatalf("failure reason = %q", got)
	}
}

func createTestConversation(t *testing.T, repo *Repository, id, owner string) {
	t.Helper()
	if err := repo.db.AutoMigrate(&orm.Conversation{}, &orm.WorkflowSession{}, &orm.TaskCenterTask{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.db.Create(&orm.Conversation{ID: id, BaseModel: orm.BaseModel{
		CreateUserID: owner, CreatedAt: now, UpdatedAt: now,
	}}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeConversationScopesWorkflowBindingToOwner(t *testing.T) {
	repo := testRepo(t)
	if err := repo.db.AutoMigrate(&orm.Conversation{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.db.Create(&orm.Conversation{ID: "conversation-1", BaseModel: orm.BaseModel{
		CreateUserID: "owner", CreatedAt: now, UpdatedAt: now,
	}}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.AuthorizeConversation(t.Context(), "conversation-1", "owner"); err != nil {
		t.Fatalf("owner could not bind Workflow to conversation: %v", err)
	}
	if err := repo.AuthorizeConversation(t.Context(), "conversation-1", "other"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("another owner could bind Workflow to conversation: %v", err)
	}
}

func TestDeleteArtifactCreatesTombstoneAndPreservesHistory(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := repo.db.AutoMigrate(&orm.WorkflowSession{}, &orm.WorkflowHumanArtifact{},
		&orm.WorkflowSlotRevision{}, &orm.WorkflowSessionStep{}, &orm.WorkflowAttemptInputBinding{}, &orm.WorkflowRouteDecision{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&orm.WorkflowSession{ID: "s1", CreateUserID: "u1",
		WorkflowID: "wf", Status: "active", StateVersion: 8, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	caption := "original"
	if err := repo.db.Create(&orm.WorkflowHumanArtifact{ID: "h1", SessionID: "s1", Slot: "report",
		ContentType: "text/plain", Value: json.RawMessage(`{"text":"kept"}`), Caption: &caption,
		CreatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	humanID := "h1"
	if err := repo.db.Create(&orm.WorkflowSlotRevision{ID: "a1", SessionID: "s1", SlotID: "report",
		Slot: "report", StepID: "draft", Revision: 1, Selected: true, HumanArtifactID: &humanID,
		Validity: "effective", ChangeSource: "agent", CreatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	current, err := repo.ReadArtifact(ctx, "u1", "a1")
	if err != nil || !current.Selected || current.SelectionVersion != 8 {
		t.Fatalf("selected artifact lost its session clock: %#v err=%v", current, err)
	}
	deleted, err := repo.DeleteArtifact(ctx, "u1", "a1", 1, "cmd-delete")
	if err != nil {
		t.Fatal(err)
	}
	if !deleted.Deleted || deleted.Revision != 2 || deleted.Validity != "deleted" || !deleted.Selected || deleted.SelectionVersion != 9 {
		t.Fatalf("unexpected tombstone: %#v", deleted)
	}
	original, err := repo.ReadArtifact(ctx, "u1", "a1")
	if err != nil || original.Selected || original.SelectionVersion != 0 || original.Deleted || string(original.Value) != `{"text":"kept"}` {
		t.Fatalf("history was not preserved: %#v err=%v", original, err)
	}
	if _, err := repo.DeleteArtifact(ctx, "u1", deleted.ID, 2, "cmd-again"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("repeated delete must conflict: %v", err)
	}
}

func TestPatchArtifactCanonicalizesCaseInsensitiveTextMIME(t *testing.T) {
	repo := testRepo(t)
	now := time.Now().UTC()
	if err := repo.db.AutoMigrate(&orm.WorkflowSession{}, &orm.WorkflowHumanArtifact{},
		&orm.WorkflowSlotRevision{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&orm.WorkflowSession{
		ID: "text-shape-session", CreateUserID: "u1", WorkflowID: "wf", Status: "active",
		StateVersion: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	humanID := "text-shape-human-1"
	if err := repo.db.Create(&orm.WorkflowHumanArtifact{
		ID: humanID, SessionID: "text-shape-session", Slot: "report", ContentType: "text",
		Value: json.RawMessage(`{"text":"original"}`), CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&orm.WorkflowSlotRevision{
		ID: "text-shape-revision-1", SessionID: "text-shape-session", SlotID: "report",
		Slot: "report", StepID: "draft", Revision: 1, Selected: true, HumanArtifactID: &humanID,
		Validity: "effective", ChangeSource: "agent", CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}

	patched, err := repo.PatchArtifact(
		t.Context(), "u1", "text-shape-revision-1", 1,
		"TeXt/MaRkDoWn; charset=UTF-8", json.RawMessage(`"# Patched\nBody"`), nil, "cmd-text-shape",
	)
	if err != nil {
		t.Fatal(err)
	}
	if patched.Revision != 2 || !patched.Selected || patched.ContentType != "TeXt/MaRkDoWn; charset=UTF-8" {
		t.Fatalf("patched artifact = %#v", patched)
	}
	var revision orm.WorkflowSlotRevision
	if err := repo.db.First(&revision, "id = ?", patched.ID).Error; err != nil {
		t.Fatal(err)
	}
	if revision.HumanArtifactID == nil {
		t.Fatalf("patched revision has no human artifact: %#v", revision)
	}
	var persisted orm.WorkflowHumanArtifact
	if err := repo.db.First(&persisted, "id = ?", *revision.HumanArtifactID).Error; err != nil {
		t.Fatal(err)
	}
	var persistedValue any
	if err := json.Unmarshal(persisted.Value, &persistedValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(persistedValue, map[string]any{"text": "# Patched\nBody"}) {
		t.Fatalf("persisted value = %#v", persistedValue)
	}
	var got any
	if err := json.Unmarshal(patched.Value, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"text": "# Patched\nBody"}) {
		t.Fatalf("patched value = %#v", got)
	}
}

func TestFacadeArtifactMutationsUseDependencyInvalidation(t *testing.T) {
	for _, testCase := range []struct {
		name           string
		operation      string
		consumerStatus string
		wantInUse      bool
	}{
		{name: "patch terminal", operation: "patch", consumerStatus: "succeeded"},
		{name: "patch running", operation: "patch", consumerStatus: "running", wantInUse: true},
		{name: "delete terminal", operation: "delete", consumerStatus: "succeeded"},
		{name: "delete running", operation: "delete", consumerStatus: "running", wantInUse: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			repo := testRepo(t)
			now := time.Now().UTC()
			if err := repo.db.AutoMigrate(
				&orm.WorkflowSession{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowSlotRevision{},
				&orm.WorkflowSessionStep{}, &orm.WorkflowAttemptInputBinding{}, &orm.WorkflowRouteDecision{},
			); err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowSession{
				ID: "dependency-session", CreateUserID: "u1", WorkflowID: "wf", Status: "active",
				StateVersion: 1, CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			humanID := "dependency-human"
			if err := repo.db.Create(&orm.WorkflowHumanArtifact{
				ID: humanID, SessionID: "dependency-session", Slot: "document-key", ContentType: "text",
				Value: json.RawMessage(`{"text":"source"}`), CreatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowSlotRevision{
				ID: "dependency-revision", SessionID: "dependency-session", SlotID: "document-slot",
				Slot: "document-key", StepID: "source", Revision: 1, Selected: true,
				HumanArtifactID: &humanID, Validity: "effective", ChangeSource: "agent", CreatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowSessionStep{
				ID: "dependency-consumer", SessionID: "dependency-session", StepID: "consumer",
				Attempt: 1, TaskID: "dependency-task", Status: testCase.consumerStatus,
				Validity: "effective", CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowAttemptInputBinding{
				ID: "dependency-binding", SessionID: "dependency-session", AttemptID: "dependency-consumer",
				MaterialID: "document-slot", MaterialRevisionID: "dependency-revision",
				SourceType: "artifact", CreatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}

			var err error
			if testCase.operation == "patch" {
				_, err = repo.PatchArtifact(
					t.Context(), "u1", "dependency-revision", 1, "text",
					json.RawMessage(`{"text":"replacement"}`), nil, "cmd-patch",
				)
			} else {
				_, err = repo.DeleteArtifact(t.Context(), "u1", "dependency-revision", 1, "cmd-delete")
			}
			var consumer orm.WorkflowSessionStep
			if loadErr := repo.db.First(&consumer, "id = ?", "dependency-consumer").Error; loadErr != nil {
				t.Fatal(loadErr)
			}
			if testCase.wantInUse {
				if err == nil || err.Error() != "ARTIFACT_IN_USE" {
					t.Fatalf("running consumer error = %v", err)
				}
				var old orm.WorkflowSlotRevision
				repo.db.First(&old, "id = ?", "dependency-revision")
				var revisions, events int64
				repo.db.Model(&orm.WorkflowSlotRevision{}).Where("session_id = ?", "dependency-session").Count(&revisions)
				repo.db.Model(&orm.WorkflowEvent{}).Where("session_id = ?", "dependency-session").Count(&events)
				var session orm.WorkflowSession
				repo.db.First(&session, "id = ?", "dependency-session")
				if consumer.Validity != "effective" || !old.Selected || revisions != 1 || events != 0 || session.StateVersion != 1 {
					t.Fatalf("mutation leaked: consumer=%#v old=%#v revisions=%d events=%d state=%d", consumer, old, revisions, events, session.StateVersion)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if consumer.Validity != "stale" {
				t.Fatalf("terminal consumer validity = %q, want stale", consumer.Validity)
			}
		})
	}
}

func TestFacadeArtifactMutationSerializesWithConcurrentConsumerBinding(t *testing.T) {
	for _, operation := range []string{"patch", "delete"} {
		t.Run(operation, func(t *testing.T) {
			models := []any{
				&orm.WorkflowEvent{}, &orm.WorkflowSession{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowSlotRevision{},
				&orm.WorkflowSessionStep{}, &orm.WorkflowAttemptInputBinding{}, &orm.WorkflowRouteDecision{},
			}
			testDB := orm.MigrateTestDB(t, models...)
			if testDB.Dialector.Name() != "postgres" {
				t.Skip("requires PostgreSQL row locking")
			}
			db := testDB.DB
			repo := New(db)
			now := time.Now().UTC()
			if err := db.Create(&orm.WorkflowSession{
				ID: "facade-binding-race", CreateUserID: "u1", WorkflowID: "workflow",
				Status: "active", StateVersion: 1, CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			humanID := "facade-binding-race-human"
			if err := db.Create(&orm.WorkflowHumanArtifact{
				ID: humanID, SessionID: "facade-binding-race", Slot: "document", ContentType: "text",
				Value: json.RawMessage(`{"text":"source"}`), CreatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSlotRevision{
				ID: "facade-binding-race-revision", SessionID: "facade-binding-race", SlotID: "document",
				Revision: 1, Selected: true, HumanArtifactID: &humanID, Slot: "document",
				StepID: "source", Validity: "effective", ChangeSource: "agent", CreatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}

			bindingTx := db.Begin()
			if bindingTx.Error != nil {
				t.Fatal(bindingTx.Error)
			}
			defer bindingTx.Rollback()
			var locked orm.WorkflowSession
			if err := bindingTx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ?", "facade-binding-race").First(&locked).Error; err != nil {
				t.Fatal(err)
			}
			if err := bindingTx.Create(&orm.WorkflowSessionStep{
				ID: "facade-binding-race-consumer", SessionID: "facade-binding-race", StepID: "consumer",
				Attempt: 1, TaskID: "consumer-task", Status: "running", Validity: "effective",
				CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := bindingTx.Create(&orm.WorkflowAttemptInputBinding{
				ID: "facade-binding-race-binding", SessionID: "facade-binding-race",
				AttemptID: "facade-binding-race-consumer", MaterialID: "document",
				MaterialRevisionID: "facade-binding-race-revision", SourceType: "artifact", CreatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}

			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				close(started)
				if operation == "patch" {
					_, err := repo.PatchArtifact(
						t.Context(), "u1", "facade-binding-race-revision", 1,
						"text", json.RawMessage(`{"text":"replacement"}`), nil, "cmd-patch",
					)
					done <- err
					return
				}
				_, err := repo.DeleteArtifact(
					t.Context(), "u1", "facade-binding-race-revision", 1, "cmd-delete",
				)
				done <- err
			}()
			<-started
			select {
			case err := <-done:
				t.Fatalf("mutation escaped uncommitted Session lock: %v", err)
			case <-time.After(150 * time.Millisecond):
			}
			if err := bindingTx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			err := <-done
			if err == nil || err.Error() != "ARTIFACT_IN_USE" {
				t.Fatalf("mutation after binding commit error = %v", err)
			}
			var old orm.WorkflowSlotRevision
			db.First(&old, "id = ?", "facade-binding-race-revision")
			var consumer orm.WorkflowSessionStep
			db.First(&consumer, "id = ?", "facade-binding-race-consumer")
			var revisions, events, artifacts int64
			db.Model(&orm.WorkflowSlotRevision{}).Where("session_id = ?", "facade-binding-race").Count(&revisions)
			db.Model(&orm.WorkflowEvent{}).Where("session_id = ?", "facade-binding-race").Count(&events)
			db.Model(&orm.WorkflowHumanArtifact{}).Where("session_id = ?", "facade-binding-race").Count(&artifacts)
			var original orm.WorkflowHumanArtifact
			db.First(&original, "id = ?", humanID)
			var originalValue any
			if err := json.Unmarshal(original.Value, &originalValue); err != nil {
				t.Fatal(err)
			}
			var session orm.WorkflowSession
			db.First(&session, "id = ?", "facade-binding-race")
			if !old.Selected || consumer.Validity != "effective" || revisions != 1 || events != 0 ||
				artifacts != 1 || !reflect.DeepEqual(originalValue, map[string]any{"text": "source"}) || session.StateVersion != 1 {
				t.Fatalf("race mutation leaked: old=%#v consumer=%#v original=%#v revisions=%d events=%d artifacts=%d state=%d", old, consumer, original, revisions, events, artifacts, session.StateVersion)
			}
		})
	}
}

func TestFacadeMutationAfterRollbackUsesHistoricalMaxRevision(t *testing.T) {
	for _, operation := range []string{"patch", "delete"} {
		t.Run(operation, func(t *testing.T) {
			repo := testRepo(t)
			now := time.Now().UTC()
			if err := repo.db.AutoMigrate(
				&orm.WorkflowSession{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowSlotRevision{},
			); err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowSession{
				ID: "rollback-history-session", CreateUserID: "u1", WorkflowID: "workflow",
				Status: "active", StateVersion: 1, CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			for revision := 1; revision <= 3; revision++ {
				humanID := fmt.Sprintf("rollback-history-human-%d", revision)
				if err := repo.db.Create(&orm.WorkflowHumanArtifact{
					ID: humanID, SessionID: "rollback-history-session", Slot: "document",
					ContentType: "text", Value: json.RawMessage(fmt.Sprintf(`{"text":"revision-%d"}`, revision)),
					CreatedAt: now,
				}).Error; err != nil {
					t.Fatal(err)
				}
				selected := revision == 1
				rowID := fmt.Sprintf("rollback-history-revision-%d", revision)
				if err := repo.db.Create(&orm.WorkflowSlotRevision{
					ID: rowID, SessionID: "rollback-history-session", SlotID: "document",
					Revision: revision, Selected: selected, HumanArtifactID: &humanID,
					Slot: "document", StepID: "source", Attempt: revision,
					Validity: "effective", ChangeSource: "agent", CreatedAt: now,
				}).Error; err != nil {
					t.Fatal(err)
				}
				if !selected {
					if err := repo.db.Model(&orm.WorkflowSlotRevision{}).Where("id = ?", rowID).
						Update("selected", false).Error; err != nil {
						t.Fatal(err)
					}
				}
			}

			var result Artifact
			var err error
			if operation == "patch" {
				result, err = repo.PatchArtifact(
					t.Context(), "u1", "rollback-history-revision-1", 1,
					"text", json.RawMessage(`{"text":"new"}`), nil, "cmd-patch",
				)
			} else {
				result, err = repo.DeleteArtifact(
					t.Context(), "u1", "rollback-history-revision-1", 1, "cmd-delete",
				)
			}
			if err != nil {
				t.Fatalf("%s after rollback: %v", operation, err)
			}
			if result.Revision != 4 || !result.Selected {
				t.Fatalf("%s result=%#v, want revision 4 selected", operation, result)
			}
			var selected []orm.WorkflowSlotRevision
			if err := repo.db.Where(
				"session_id = ? AND slot_id = ? AND selected = ?",
				"rollback-history-session", "document", true,
			).Find(&selected).Error; err != nil {
				t.Fatal(err)
			}
			if len(selected) != 1 || selected[0].ID != result.ID {
				t.Fatalf("selected revisions=%#v", selected)
			}
		})
	}
}

func TestFacadeListMutationAfterRollbackUsesItemHistoricalMaxRevision(t *testing.T) {
	for _, operation := range []string{"patch", "delete"} {
		t.Run(operation, func(t *testing.T) {
			repo := testRepo(t)
			now := time.Now().UTC()
			if err := repo.db.AutoMigrate(
				&orm.WorkflowSession{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowSlotRevision{},
			); err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowSession{
				ID: "rollback-list-session", CreateUserID: "u1", WorkflowID: "workflow",
				Status: "active", StateVersion: 1, CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				t.Fatal(err)
			}
			index0, index1 := 0, 1
			type revisionSeed struct {
				id        string
				listIndex *int
				revision  int
				selected  bool
			}
			seeds := []revisionSeed{
				{id: "list-current-0", listIndex: &index0, revision: 1, selected: true},
				{id: "list-history-0-2", listIndex: &index0, revision: 2},
				{id: "list-history-0-3", listIndex: &index0, revision: 3},
				{id: "list-current-1", listIndex: &index1, revision: 1, selected: true},
				{id: "list-history-1-10", listIndex: &index1, revision: 10},
			}
			for _, seed := range seeds {
				humanID := seed.id + "-human"
				if err := repo.db.Create(&orm.WorkflowHumanArtifact{
					ID: humanID, SessionID: "rollback-list-session", Slot: "items",
					ContentType: "text", Value: json.RawMessage(`{"text":"value"}`), CreatedAt: now,
				}).Error; err != nil {
					t.Fatal(err)
				}
				if err := repo.db.Create(&orm.WorkflowSlotRevision{
					ID: seed.id, SessionID: "rollback-list-session", SlotID: "items",
					ListIndex: seed.listIndex, Revision: seed.revision, Selected: seed.selected,
					HumanArtifactID: &humanID, Slot: "items", StepID: "source", Attempt: seed.revision,
					Validity: "effective", ChangeSource: "agent", CreatedAt: now,
				}).Error; err != nil {
					t.Fatal(err)
				}
				if !seed.selected {
					if err := repo.db.Model(&orm.WorkflowSlotRevision{}).Where("id = ?", seed.id).
						Update("selected", false).Error; err != nil {
						t.Fatal(err)
					}
				}
			}

			var result Artifact
			var err error
			if operation == "patch" {
				result, err = repo.PatchArtifact(
					t.Context(), "u1", "list-current-0", 1,
					"text", json.RawMessage(`{"text":"new"}`), nil, "cmd-patch-list",
				)
			} else {
				result, err = repo.DeleteArtifact(
					t.Context(), "u1", "list-current-0", 1, "cmd-delete-list",
				)
			}
			if err != nil {
				t.Fatalf("%s list item after rollback: %v", operation, err)
			}
			if result.Revision != 4 || result.ListIndex == nil || *result.ListIndex != 0 || !result.Selected {
				t.Fatalf("%s list result=%#v", operation, result)
			}
			var selected []orm.WorkflowSlotRevision
			if err := repo.db.Where(
				"session_id = ? AND slot_id = ? AND selected = ?",
				"rollback-list-session", "items", true,
			).Order("list_index ASC").Find(&selected).Error; err != nil {
				t.Fatal(err)
			}
			if len(selected) != 2 || selected[0].ID != result.ID || selected[1].ID != "list-current-1" {
				t.Fatalf("selected list revisions=%#v", selected)
			}
		})
	}
}

func TestPreparationIsOwnerScopedAndConsumedOnce(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	p1, created, err := repo.Prepare(ctx, "u1", "same", "writer", "workflow.v1", json.RawMessage(`{"x":1}`), json.RawMessage(`{"ready":true}`))
	if err != nil || !created {
		t.Fatalf("prepare: created=%v err=%v", created, err)
	}
	p2, created, err := repo.Prepare(ctx, "u1", "same", "writer", "workflow.v1", json.RawMessage(`{"x":1}`), json.RawMessage(`{"ready":true}`))
	if err != nil || created || p1.ID != p2.ID {
		t.Fatalf("idempotent prepare: %#v %v", p2, err)
	}
	if _, _, err := repo.Consume(ctx, p1.ID, "u2", "s1"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("owner check: %v", err)
	}
	got, consumed, err := repo.Consume(ctx, p1.ID, "u1", "s1")
	if err != nil || !consumed || got.SessionID != "s1" {
		t.Fatalf("consume: %#v %v", got, err)
	}
	got, consumed, err = repo.Consume(ctx, p1.ID, "u1", "other")
	if err != nil || consumed || got.SessionID != "s1" {
		t.Fatalf("second consume: %#v %v", got, err)
	}
}

func TestPreparationMissingClarificationCannotBeConsumed(t *testing.T) {
	repo := testRepo(t)
	prepared, _, err := repo.Prepare(context.Background(), "owner", "missing", "workflow", "workflow.v1",
		json.RawMessage(`{}`), json.RawMessage(`{"status":"needs_input"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, consumed, err := repo.Consume(context.Background(), prepared.ID, "owner", "session"); !errors.Is(err, ErrPreparationNotReady) || consumed {
		t.Fatalf("incomplete preparation consumed: %v, %v", consumed, err)
	}
	got, err := repo.PreparationByKey(context.Background(), "owner", "missing")
	if err != nil || got.ConsumedAt != nil || got.SessionID != "" {
		t.Fatalf("rejected consume changed state: %#v %v", got, err)
	}
}

func TestConsumeReservesSQLiteWriterBeforeReading(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "prepare.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, handle := range []*gorm.DB{db, other} {
		sqlDB, err := handle.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := db.AutoMigrate(&Preparation{}); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	prepared, _, err := repo.Prepare(t.Context(), "owner", "key", "workflow", "workflow.v1",
		json.RawMessage(`{}`), json.RawMessage(`{"status":"ready"}`))
	if err != nil {
		t.Fatal(err)
	}
	var competingErr error
	var queried bool
	if err := db.Callback().Query().After("gorm:query").Register("test:competing_writer", func(tx *gorm.DB) {
		if queried || tx.Statement.Table != "workflow_preparations" {
			return
		}
		queried = true
		competingErr = other.Model(&Preparation{}).Where("id = ?", prepared.ID).
			Update("updated_at", time.Now().UTC()).Error
	}); err != nil {
		t.Fatal(err)
	}
	got, consumed, err := repo.Consume(t.Context(), prepared.ID, "owner", "session")
	if err != nil || !consumed || got.SessionID != "session" {
		t.Fatalf("consume under writer contention: consumed=%v session=%q err=%v", consumed, got.SessionID, err)
	}
	if !queried || !common.IsSQLiteBusy(competingErr) {
		t.Fatalf("writer was not reserved before read: queried=%v competing error=%v", queried, competingErr)
	}
	got, consumed, err = repo.Consume(t.Context(), prepared.ID, "owner", "other-session")
	if err != nil || consumed || got.SessionID != "session" {
		t.Fatalf("consume replay changed owner session: consumed=%v session=%q err=%v", consumed, got.SessionID, err)
	}
}

func TestCreateHostSessionReplacesOnlyTerminalExternalSessions(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	workflow := WorkflowPackage{WorkflowID: "wf", WorkflowRef: "builtin:wf", RevisionID: "rev-1"}
	for _, status := range []string{"active", "waiting", "stopped", "failed", "completed"} {
		t.Run(status, func(t *testing.T) {
			conversationID := "conversation-" + status
			createTestConversation(t, repo, conversationID, "u1")
			now := time.Now().UTC()
			existing := orm.WorkflowSession{ID: "existing-" + status, ConversationID: conversationID,
				OriginHost: "external-agent", ControllerHost: "external-agent",
				WorkflowID: "wf", Status: status, CreateUserID: "u1", CreatedAt: now, UpdatedAt: now}
			if err := repo.db.Create(&existing).Error; err != nil {
				t.Fatal(err)
			}
			created, ok, err := repo.CreateHostSession(ctx, "u1", "new-"+status, conversationID,
				"external-agent", conversationID, "external-agent", workflow)
			if status == "active" || status == "waiting" {
				if !errors.Is(err, ErrSessionConflict) || ok {
					t.Fatalf("status %q must block replacement: created=%#v ok=%v err=%v", status, created, ok, err)
				}
				return
			}
			if err != nil || !ok || created.ID != "new-"+status {
				t.Fatalf("status %q must be replaced: created=%#v ok=%v err=%v", status, created, ok, err)
			}
			var archived orm.WorkflowSession
			if err := repo.db.First(&archived, "id = ?", existing.ID).Error; err != nil || !archived.Dismissed {
				t.Fatalf("terminal session was not archived: %#v err=%v", archived, err)
			}
		})
	}
}

func TestCreateHostSessionAllowsReplacementAfterDismiss(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	createTestConversation(t, repo, "conversation", "u1")
	now := time.Now().UTC()
	if err := repo.db.Create(&orm.WorkflowSession{ID: "dismissed", ConversationID: "conversation",
		WorkflowID: "wf", Status: "stopped", Dismissed: true, CreateUserID: "u1",
		CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	created, ok, err := repo.CreateHostSession(ctx, "u1", "replacement", "conversation",
		"lazymind", "conversation", "lazymind",
		WorkflowPackage{WorkflowID: "wf", WorkflowRef: "builtin:wf", RevisionID: "rev-1"})
	if err != nil || !ok || created.ID != "replacement" {
		t.Fatalf("dismissed history must not block replacement: created=%#v ok=%v err=%v", created, ok, err)
	}
}

func TestCreateHostSessionArchivesDuplicateTerminalHistoryAtomically(t *testing.T) {
	repo := testRepo(t)
	createTestConversation(t, repo, "conversation", "u1")
	now := time.Now().UTC()
	for _, session := range []orm.WorkflowSession{
		{ID: "completed", ConversationID: "conversation", OriginHost: "external-agent", ControllerHost: "external-agent",
			WorkflowID: "image", Status: "completed", CreateUserID: "u1", CreatedAt: now, UpdatedAt: now},
		{ID: "stopped", ConversationID: "conversation", OriginHost: "external-agent", ControllerHost: "external-agent",
			WorkflowID: "writer", Status: "stopped", CreateUserID: "u1", CreatedAt: now, UpdatedAt: now},
	} {
		if err := repo.db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
	}
	created, ok, err := repo.CreateHostSession(t.Context(), "u1", "replacement", "conversation",
		"external-agent", "run", "external-agent",
		WorkflowPackage{WorkflowID: "writer", WorkflowRef: "builtin:writer", RevisionID: "rev-1"})
	if err != nil || !ok || created.ID != "replacement" {
		t.Fatalf("replacement failed: created=%#v ok=%v err=%v", created, ok, err)
	}
	var current, archived int64
	if err := repo.db.Model(&orm.WorkflowSession{}).Where("conversation_id = ? AND dismissed = false", "conversation").Count(&current).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Model(&orm.WorkflowSession{}).Where("conversation_id = ? AND dismissed = true", "conversation").Count(&archived).Error; err != nil {
		t.Fatal(err)
	}
	if current != 1 || archived != 2 {
		t.Fatalf("conversation aggregate is inconsistent: current=%d archived=%d", current, archived)
	}
}

func TestCreateInitializedHostSessionRollsBackSessionIntentAndBindings(t *testing.T) {
	repo := testRepo(t)
	createTestConversation(t, repo, "conversation", "u1")
	now := time.Now().UTC()
	existing := orm.WorkflowSession{
		ID: "completed", ConversationID: "conversation", WorkflowID: "old-workflow",
		Status: "completed", CreateUserID: "u1", CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	resource, _, err := repo.ImportInputResource(
		t.Context(), "u1", "source.txt", "text/plain", "sha256:valid", []byte("source"),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, created, err := repo.CreateInitializedHostSession(
		t.Context(), "u1", "new-session", "conversation", "lazymind", "conversation", "lazymind",
		WorkflowPackage{WorkflowID: "writer", WorkflowRef: "builtin:writer", RevisionID: "rev-1"},
		"auto",
		`{"text":"draft carefully"}`,
		[]InputBinding{
			{MaterialID: "valid", ResourceType: "input_resource", ResourceID: resource.ID,
				ResourceRevision: resource.Revision, ContentHash: resource.ContentHash,
				CreatedByCommandID: "prepare:1"},
			{MaterialID: "invalid", ResourceType: "input_resource", ResourceID: resource.ID,
				ResourceRevision: resource.Revision, ContentHash: "sha256:wrong",
				CreatedByCommandID: "prepare:1"},
		},
		ControlSettings{},
	)
	if !errors.Is(err, ErrIdempotencyConflict) || created {
		t.Fatalf("invalid initialization created a Session: created=%v err=%v", created, err)
	}
	var newSessionCount, bindingCount int64
	if err := repo.db.Model(&orm.WorkflowSession{}).Where("id = ?", "new-session").Count(&newSessionCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Model(&InputBinding{}).Where("workflow_session_id = ?", "new-session").Count(&bindingCount).Error; err != nil {
		t.Fatal(err)
	}
	var preserved orm.WorkflowSession
	if err := repo.db.First(&preserved, "id = ?", existing.ID).Error; err != nil {
		t.Fatal(err)
	}
	if newSessionCount != 0 || bindingCount != 0 || preserved.Dismissed {
		t.Fatalf(
			"initialization rollback incomplete: sessions=%d bindings=%d old_dismissed=%v",
			newSessionCount, bindingCount, preserved.Dismissed,
		)
	}
}

func TestCreateHostSessionRejectsInvocationConversationMismatch(t *testing.T) {
	repo := testRepo(t)
	createTestConversation(t, repo, "conversation-1", "u1")
	ctx := WithConversationScope(t.Context(), "conversation-2")
	_, created, err := repo.CreateHostSession(ctx, "u1", "session", "conversation-1",
		"external-agent", "run", "external-agent",
		WorkflowPackage{WorkflowID: "writer", WorkflowRef: "builtin:writer", RevisionID: "rev-1"})
	if !errors.Is(err, ErrPermissionDenied) || created {
		t.Fatalf("mismatched invocation scope created a session: created=%v err=%v", created, err)
	}
}

func TestAuthorizeSessionDistinguishesMissingFromWrongOwner(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	if err := repo.db.Exec(`CREATE TABLE plugin_sessions (id TEXT PRIMARY KEY, create_user_id TEXT NOT NULL, conversation_id TEXT NOT NULL DEFAULT '')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Exec(`INSERT INTO plugin_sessions(id, create_user_id, conversation_id) VALUES ('s1','u1','conversation-1')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.AuthorizeSession(ctx, "missing", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing session error=%v", err)
	}
	if err := repo.AuthorizeSession(ctx, "s1", "u2"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong owner error=%v", err)
	}
	if err := repo.AuthorizeSession(ctx, "s1", "u1"); err != nil {
		t.Fatalf("owner authorization error=%v", err)
	}
	if err := repo.AuthorizeSession(WithConversationScope(ctx, "conversation-2"), "s1", "u1"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("cross-conversation authorization error=%v", err)
	}
	if err := repo.AuthorizeSession(WithConversationScope(ctx, "conversation-1"), "s1", "u1"); err != nil {
		t.Fatalf("conversation authorization error=%v", err)
	}
}

func TestCommandExecutesOnceAndRejectsPayloadConflict(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	var calls atomic.Int32
	execute := func(_ *gorm.DB) (int, json.RawMessage, error) {
		calls.Add(1)
		return 200, json.RawMessage(`{"accepted":true}`), nil
	}
	first, created, err := repo.Command(ctx, "u1", "s1", "cmd", "workflow.v1", []byte(`{"step":"a"}`), execute)
	if err != nil || !created {
		t.Fatalf("first: %#v %v", first, err)
	}
	second, created, err := repo.Command(ctx, "u1", "s1", "cmd", "workflow.v1", []byte(`{"step":"a"}`), execute)
	if err != nil || created || string(second.ResponseJSON) != string(first.ResponseJSON) {
		t.Fatalf("replay: %#v %v", second, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("execute calls=%d", calls.Load())
	}
	events, err := repo.Replay(ctx, "s1", "u1", 0, 100)
	if err != nil || len(events) != 1 || events[0].CommandID != "cmd" || events[0].EventType != "workflow.patch" {
		t.Fatalf("durable command event=%#v err=%v", events, err)
	}
	_, _, err = repo.Command(ctx, "u1", "s1", "cmd", "workflow.v1", []byte(`{"step":"b"}`), execute)
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflict=%v", err)
	}
}

func TestConcurrentPreparationDeduplicates(t *testing.T) {
	repo := testRepo(t)
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, _, err := repo.Prepare(context.Background(), "u", "key", "wf", "workflow.v1", json.RawMessage(`{}`), json.RawMessage(`{}`))
			if err != nil {
				t.Errorf("prepare: %v", err)
				return
			}
			ids <- p.ID
		}()
	}
	wg.Wait()
	close(ids)
	var want string
	for id := range ids {
		if want == "" {
			want = id
		}
		if id != want {
			t.Fatalf("ids differ: %q != %q", id, want)
		}
	}
}

func TestEventReplayUsesPersistentCursorAndOwner(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	for _, typ := range []string{"snapshot", "attempt.running", "artifact.saved"} {
		if err := repo.AppendEvent(ctx, &Event{SessionID: "s1", OwnerUserID: "u1", EventType: typ, PayloadJSON: json.RawMessage(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := repo.Replay(ctx, "s1", "u1", 0, 100)
	if err != nil || len(all) != 3 {
		t.Fatalf("all=%d err=%v", len(all), err)
	}
	replay, err := repo.Replay(ctx, "s1", "u1", all[0].ID, 100)
	if err != nil || len(replay) != 2 || replay[0].ID <= all[0].ID {
		t.Fatalf("replay=%#v err=%v", replay, err)
	}
	other, err := repo.Replay(ctx, "s1", "u2", 0, 100)
	if err != nil || len(other) != 0 {
		t.Fatalf("owner leak: %#v %v", other, err)
	}
}

func TestAutomaticAttemptCountExcludesUserAuthorizedCommands(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	rows := []orm.WorkflowTransitionCommand{
		{CommandID: "initial", SessionID: "s1", TargetStepID: "draft", Operation: "execute", RetryOrigin: "automatic", Status: "accepted", ResponseJSON: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
		{CommandID: "auto-1", SessionID: "s1", TargetStepID: "draft", Operation: "retry", RetryOrigin: "automatic", Status: "accepted", ResponseJSON: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
		{CommandID: "user-1", SessionID: "s1", TargetStepID: "draft", Operation: "retry", RetryOrigin: "user", Status: "accepted", ResponseJSON: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
	}
	if err := repo.db.AutoMigrate(&orm.WorkflowTransitionCommand{}, &orm.WorkflowSessionStep{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	got, err := repo.AutomaticAttemptCount(ctx, "s1", "draft")
	if err != nil || got != 2 {
		t.Fatalf("automatic retries=%d err=%v, want 2", got, err)
	}
}

func TestArgumentFailureBudgetSurvivesRepositoryRecreationAndManualRetry(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	if err := repo.db.AutoMigrate(&orm.WorkflowSessionStep{}); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.AutomaticAttemptLimit(ctx, "s", "draft"); err != nil || got != 3 {
		t.Fatal(got, err)
	}
	if err := repo.db.Create(&orm.WorkflowSessionStep{ID: "failed", SessionID: "s", StepID: "draft", Attempt: 1, Status: "failed", TerminalCode: "TOOL_ARGUMENT_RETRY_EXHAUSTED", ResultJSON: `{"error":"TOOL_ARGUMENT_RETRY_EXHAUSTED: save_artifacts: required value"}`}).Error; err != nil {
		t.Fatal(err)
	}
	restarted := New(repo.db)
	if got, err := restarted.AutomaticAttemptLimit(ctx, "s", "draft"); err != nil || got != 2 {
		t.Fatal(got, err)
	}
	if got, err := restarted.AutomaticAttemptLimit(ctx, "s", "other"); err != nil || got != 3 {
		t.Fatal(got, err)
	}
	// New manual attempts do not remove the historical parameter failure.
	if err := repo.db.Create(&orm.WorkflowSessionStep{ID: "manual", SessionID: "s", StepID: "draft", Attempt: 2, Status: "succeeded", ResultJSON: `{}`}).Error; err != nil {
		t.Fatal(err)
	}
	if got, err := New(repo.db).AutomaticAttemptLimit(ctx, "s", "draft"); err != nil || got != 2 {
		t.Fatal(got, err)
	}
}

func TestAutomaticArgumentBudgetUsesTerminalCodeInsteadOfDisplayText(t *testing.T) {
	for _, test := range []struct {
		name, code, result string
		limit              int
	}{
		{"structured", "TOOL_ARGUMENT_RETRY_EXHAUSTED", `{"error":"参数修复次数已耗尽"}`, 2},
		{"non_retryable_tool", "WORKFLOW_TOOL_NON_RETRYABLE", `{"error":"image size is invalid"}`, 0},
		{"ordinary_failure", "LAZYMIND_EXECUTION_FAILED", `{"error":"network failure","debug":"TOOL_ARGUMENT_RETRY_EXHAUSTED: quoted example"}`, MaxAutomaticWorkflowStepAttempts},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := testRepo(t)
			if err := repo.db.AutoMigrate(&orm.WorkflowSessionStep{}); err != nil {
				t.Fatal(err)
			}
			if err := repo.db.Create(&orm.WorkflowSessionStep{ID: "attempt", SessionID: "session", StepID: "draft", Status: "failed", TerminalCode: test.code, ResultJSON: test.result}).Error; err != nil {
				t.Fatal(err)
			}
			limit, err := repo.AutomaticAttemptLimit(context.Background(), "session", "draft")
			if err != nil || limit != test.limit {
				t.Fatal(limit, err)
			}
		})
	}
}

func TestWaitTaskStatusesWaitsForAdaptiveBoundary(t *testing.T) {
	for _, validity := range []string{"effective", "stale"} {
		t.Run(validity, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.WorkflowSessionStep{}, &orm.SubAgentTask{}, &orm.SubAgentStep{}).DB
			repo := New(db)
			step := orm.WorkflowSessionStep{ID: "attempt", TaskID: "task", SessionID: "session", StepID: "draft", Attempt: 1, Status: "succeeded", Validity: validity, AdaptiveBoundaryPending: true}
			if err := db.Create(&step).Error; err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			defer cancel()
			if _, err := repo.WaitTaskStatuses(ctx, "session", []string{"task"}); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Chat was released before adaptive processing: %v", err)
			}
			if err := db.Model(&step).Update("adaptive_boundary_pending", false).Error; err != nil {
				t.Fatal(err)
			}
			statuses, err := repo.WaitTaskStatuses(t.Context(), "session", []string{"task"})
			if err != nil || statuses["task"].Validity != validity {
				t.Fatalf("finished boundary not released: %+v %v", statuses, err)
			}
		})
	}
}
