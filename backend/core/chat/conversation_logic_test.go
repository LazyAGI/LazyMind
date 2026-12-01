package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"

	"lazymind/core/common/orm"
	"lazymind/core/evolution"
	"lazymind/core/externalcontext"
	"lazymind/core/state"
	"lazymind/core/store"
	"lazymind/core/vocabulary"
)

func TestMailConfirmationHistoryKeepsConsentWithoutPayload(t *testing.T) {
	raw := map[string]any{
		"mail_draft_confirm_id": "draft-retry", "mail_draft_confirm_revision": 3,
		"mail_draft_patch": map[string]any{"body": "private-edited-body", "attachments": []any{
			map[string]any{"filename": "local.txt", "content_base64": "private-upload-base64"},
		}},
	}
	ext := buildChatHistoryExt(raw, "Confirm mail")
	if strings.Contains(string(ext), "private-") {
		t.Fatalf("history persisted the transient mail payload: %s", ext)
	}
	var decoded map[string]any
	if err := json.Unmarshal(ext, &decoded); err != nil {
		t.Fatal(err)
	}
	confirmation, ok := decoded["mail_confirmation"].(map[string]any)
	if !ok || confirmation["mail_draft_confirm_id"] != "draft-retry" || confirmation["mail_draft_confirm_revision"] != float64(3) {
		t.Fatalf("missing original consent marker: %s", ext)
	}
	item := chatHistoryToResponseItem(orm.ChatHistory{Ext: ext})
	if item["mail_confirmation"] == nil {
		t.Fatal("history response dropped mail confirmation marker")
	}
}

func TestMailConfirmationHistoryDoesNotInventRevisionConsent(t *testing.T) {
	for _, raw := range []map[string]any{{}, {"mail_draft_confirm_id": "draft-retry"},
		{"mail_draft_confirm_id": "draft-retry", "mail_draft_confirm_revision": 0}} {
		ext := buildChatHistoryExt(raw, "Confirm mail")
		if strings.Contains(string(ext), "mail_confirmation") {
			t.Fatalf("invented consent: %s", ext)
		}
	}
}

func TestMailConfirmationHistorySurvivesRegenerationWithoutReauthorizing(t *testing.T) {
	previous := orm.ChatHistory{Ext: buildChatHistoryExt(map[string]any{
		"mail_draft_confirm_id": "draft-retry", "mail_draft_confirm_revision": 3,
	}, "Confirm mail")}
	for _, raw := range []map[string]any{{}, {
		"mail_draft_confirm_id": "different-draft", "mail_draft_confirm_revision": 4,
	}} {
		ext := buildChatHistoryExtWithTrail(raw, "Confirm mail", nil, chatPersistTarget{IsRegeneration: true, Existing: &previous})
		var decoded map[string]any
		if err := json.Unmarshal(ext, &decoded); err != nil {
			t.Fatal(err)
		}
		marker, _ := decoded["mail_confirmation"].(map[string]any)
		if marker["mail_draft_confirm_id"] != "draft-retry" || marker["mail_draft_confirm_revision"] != float64(3) {
			t.Fatalf("regeneration changed original consent marker: %s", ext)
		}
	}
}

func TestResolveMailDraftConfirmIDFromDraftCard(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "确认发送", nil, map[string]any{
		"mail_draft_confirm_id": "draft_ac38c2afeac34780",
	}, nil, "", 1)
	if body["mail_draft_confirm_id"] != "draft_ac38c2afeac34780" {
		t.Fatalf("expected draft-card confirm id, got %#v", body["mail_draft_confirm_id"])
	}

	plain := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "确认发送", nil, map[string]any{}, nil, "", 1)
	if _, ok := plain["mail_draft_confirm_id"]; ok {
		t.Fatalf("did not expect confirm id without draft card: %#v", plain["mail_draft_confirm_id"])
	}

	withRevision := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "确认发送", nil, map[string]any{
		"mail_draft_confirm_id":       "draft_ac38c2afeac34780",
		"mail_draft_confirm_revision": 2,
	}, nil, "", 1)
	if withRevision["mail_draft_confirm_revision"] != 2 {
		t.Fatalf("expected draft-card confirm revision, got %#v", withRevision["mail_draft_confirm_revision"])
	}

	withPatch := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "确认发送", nil, map[string]any{
		"mail_draft_confirm_id": "draft_ac38c2afeac34780",
		"mail_draft_patch": map[string]any{
			"subject":          "edited",
			"ignored":          "nope",
			"attachment_paths": []any{"report.pdf"},
			"attachments": []any{
				map[string]any{"filename": "card.txt", "content_base64": "aGVsbG8="},
				map[string]any{"filename": "skip.txt"},
			},
		},
	}, nil, "", 1)
	patch, ok := withPatch["mail_draft_patch"].(map[string]any)
	if !ok || patch["subject"] != "edited" {
		t.Fatalf("expected draft patch subject, got %#v", withPatch["mail_draft_patch"])
	}
	if _, exists := patch["ignored"]; exists {
		t.Fatalf("did not expect unknown patch fields: %#v", patch)
	}
	paths, _ := patch["attachment_paths"].([]string)
	if len(paths) != 1 || paths[0] != "report.pdf" {
		t.Fatalf("expected conversation attachment paths, got %#v", patch["attachment_paths"])
	}
	uploads, _ := patch["attachments"].([]map[string]any)
	if len(uploads) != 1 || uploads[0]["filename"] != "card.txt" || uploads[0]["content_base64"] != "aGVsbG8=" {
		t.Fatalf("expected card upload attachments, got %#v", patch["attachments"])
	}

	withMailbox := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "确认发件邮箱", nil, map[string]any{
		"mail_mailbox_confirm":          "a@qq.com",
		"mail_mailbox_confirm_draft_id": "draft_ac38c2afeac34780",
	}, nil, "", 1)
	if withMailbox["mail_mailbox_confirm"] != "a@qq.com" {
		t.Fatalf("expected mailbox confirm, got %#v", withMailbox["mail_mailbox_confirm"])
	}
	if withMailbox["mail_mailbox_confirm_draft_id"] != "draft_ac38c2afeac34780" {
		t.Fatalf("expected mailbox confirm draft id, got %#v", withMailbox["mail_mailbox_confirm_draft_id"])
	}
}

func TestBuildChatRequestBodyUsesConversationIDDerivedSessionID(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{}, nil, "", 1)
	sessionID, ok := body["session_id"].(string)
	if !ok {
		t.Fatalf("expected session_id string, got %T", body["session_id"])
	}
	if !strings.HasPrefix(sessionID, "conv-1_") {
		t.Fatalf("expected session_id to start with conversation id, got %q", sessionID)
	}
	suffix := strings.TrimPrefix(sessionID, "conv-1_")
	if suffix == "" {
		t.Fatalf("expected timestamp suffix in session_id, got %q", sessionID)
	}
	if _, err := strconv.ParseInt(suffix, 10, 64); err != nil {
		t.Fatalf("expected millisecond timestamp suffix, got %q: %v", suffix, err)
	}
}

func TestEnsureConversationDoesNotReuseAnotherUsersID(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	now := time.Now().UTC()
	if err := db.Create(&orm.Conversation{
		ID: "foreign-conversation", DisplayName: "Private", ChannelID: "default",
		BaseModel: orm.BaseModel{
			CreateUserID: "user-1", CreateUserName: "User 1", CreatedAt: now, UpdatedAt: now,
		},
	}).Error; err != nil {
		t.Fatalf("seed foreign conversation: %v", err)
	}

	if _, _, err := ensureConversation(
		context.Background(), db, "foreign-conversation", "", nil, nil,
		"user-2", "User 2", false, "", nil, nil,
	); !errors.Is(err, errConversationUnavailable) {
		t.Fatalf("cross-user conversation error=%v", err)
	}
}

func TestEphemeralConversationIsHiddenUntilPromoted(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	conversation, _, err := ensureConversation(
		context.Background(), db, "preview-chat", "Preview chat", nil, nil,
		"u1", "User 1", false, "", map[string]any{
			"ephemeral": true, "source_type": "pdf_preview", "source_document_id": "doc-1",
		}, nil,
	)
	if err != nil || !conversation.IsEphemeral || conversation.EphemeralExpiresAt == nil ||
		conversation.SourceType != "pdf_preview" || conversation.SourceDocumentID != "doc-1" {
		t.Fatalf("create ephemeral conversation: conversation=%#v err=%v", conversation, err)
	}

	list := func() []map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/core/conversations", nil)
		req.Header.Set("X-User-Id", "u1")
		rec := httptest.NewRecorder()
		ListConversations(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
		}
		var response struct {
			Conversations []map[string]any `json:"conversations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Conversations
	}
	if got := list(); len(got) != 0 {
		t.Fatalf("ephemeral conversation leaked into history: %#v", got)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/core/conversations/preview-chat:promote", nil)
	req = mux.SetURLVars(req, map[string]string{"conversation_id": "preview-chat"})
	req.Header.Set("X-User-Id", "u1")
	rec := httptest.NewRecorder()
	PromoteConversation(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("promote status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := list(); len(got) != 1 || got[0]["conversation_id"] != "preview-chat" ||
		got[0]["source_type"] != "pdf_preview" || got[0]["source_document_id"] != "doc-1" {
		t.Fatalf("promoted conversation missing from history: %#v", got)
	}
}

func TestSetChatHistoryRemovesRejectedAnswerPerformance(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now().UTC()
	if err := db.Create(&orm.Conversation{
		ID: "conv-multi", DisplayName: "Multi answer",
		BaseModel: orm.BaseModel{
			CreateUserID: "u1", CreateUserName: "User 1", CreatedAt: now, UpdatedAt: now,
		},
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, history := range []orm.MultiAnswersChatHistory{
		{ID: "history-selected", Seq: 1, ConversationID: "conv-multi", Result: "selected answer", RunID: "run-selected", RunStatus: "completed"},
		{ID: "history-rejected", Seq: 1, ConversationID: "conv-multi", Result: "rejected answer", RunID: "run-rejected", RunStatus: "completed"},
	} {
		if err := db.Create(&history).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, metric := range []orm.ChatRunPerformance{
		{RunID: "run-selected", ConversationID: "conv-multi", HistoryID: "history-selected", UserID: "u1", SchemaVersion: 1, Status: "completed", ObservedAt: now, CreatedAt: now, UpdatedAt: now},
		{RunID: "run-rejected", ConversationID: "conv-multi", HistoryID: "history-rejected", UserID: "u1", SchemaVersion: 1, Status: "completed", ObservedAt: now, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.Create(&metric).Error; err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/core/conversations:setChatHistory",
		strings.NewReader(`{"set_history_id":"history-selected","deleted_history_id":"history-rejected"}`),
	)
	req.Header.Set("X-User-Id", "u1")
	rec := httptest.NewRecorder()
	SetChatHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("set chat history status=%d body=%s", rec.Code, rec.Body.String())
	}

	var selectedCount, rejectedCount int64
	if err := db.Model(&orm.ChatRunPerformance{}).Where("run_id = ?", "run-selected").Count(&selectedCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.ChatRunPerformance{}).Where("run_id = ?", "run-rejected").Count(&rejectedCount).Error; err != nil {
		t.Fatal(err)
	}
	if selectedCount != 1 || rejectedCount != 0 {
		t.Fatalf("performance lifecycle mismatch: selected=%d rejected=%d", selectedCount, rejectedCount)
	}
}

func TestConversationPinningOrdersHistoryWithoutChangingUpdatedAt(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	baseTime := time.Date(2026, time.August, 30, 8, 0, 0, 0, time.UTC)
	for _, conversation := range []orm.Conversation{
		{
			ID: "older", DisplayName: "Older conversation",
			BaseModel: orm.BaseModel{CreateUserID: "u1", CreateUserName: "User 1", CreatedAt: baseTime, UpdatedAt: baseTime},
		},
		{
			ID: "newer", DisplayName: "Newer conversation",
			BaseModel: orm.BaseModel{CreateUserID: "u1", CreateUserName: "User 1", CreatedAt: baseTime.Add(time.Hour), UpdatedAt: baseTime.Add(time.Hour)},
		},
		{
			ID: "other-user", DisplayName: "Other user's conversation",
			BaseModel: orm.BaseModel{CreateUserID: "u2", CreateUserName: "User 2", CreatedAt: baseTime, UpdatedAt: baseTime},
		},
	} {
		if err := db.Create(&conversation).Error; err != nil {
			t.Fatal(err)
		}
	}

	callPin := func(conversationID string, pinned bool) *httptest.ResponseRecorder {
		action := PinConversation
		if !pinned {
			action = UnpinConversation
		}
		req := httptest.NewRequest(http.MethodPost, "/api/core/conversations/"+conversationID, nil)
		req = mux.SetURLVars(req, map[string]string{"conversation_id": conversationID})
		req.Header.Set("X-User-Id", "u1")
		rec := httptest.NewRecorder()
		action(rec, req)
		return rec
	}
	list := func() []struct {
		ID       string     `json:"conversation_id"`
		IsPinned bool       `json:"is_pinned"`
		PinnedAt *time.Time `json:"pinned_at"`
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/core/conversations?is_task_conv=false", nil)
		req.Header.Set("X-User-Id", "u1")
		rec := httptest.NewRecorder()
		ListConversations(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
		}
		var response struct {
			Conversations []struct {
				ID       string     `json:"conversation_id"`
				IsPinned bool       `json:"is_pinned"`
				PinnedAt *time.Time `json:"pinned_at"`
			} `json:"conversations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Conversations
	}

	if rec := callPin("older", true); rec.Code != http.StatusOK {
		t.Fatalf("pin status=%d body=%s", rec.Code, rec.Body.String())
	}
	var older orm.Conversation
	if err := db.First(&older, "id = ?", "older").Error; err != nil {
		t.Fatal(err)
	}
	if older.PinnedAt == nil {
		t.Fatal("expected pinned_at to be set")
	}
	if !older.UpdatedAt.Equal(baseTime) {
		t.Fatalf("pin changed updated_at: got %v want %v", older.UpdatedAt, baseTime)
	}
	if got := list(); len(got) != 2 || got[0].ID != "older" || !got[0].IsPinned || got[0].PinnedAt == nil {
		t.Fatalf("pinned conversation was not first: %#v", got)
	}

	if rec := callPin("other-user", true); rec.Code != http.StatusNotFound {
		t.Fatalf("pin other user's conversation status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := callPin("older", false); rec.Code != http.StatusOK {
		t.Fatalf("unpin status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := list(); len(got) != 2 || got[0].ID != "newer" || got[1].ID != "older" || got[1].IsPinned || got[1].PinnedAt != nil {
		t.Fatalf("unpinned conversation did not return to chronological order: %#v", got)
	}
}

func TestPersistentEphemeralConversationHasNoExpiry(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	conversation, _, err := ensureConversation(
		context.Background(), db, "persistent-preview", "Preview chat", nil, nil,
		"u1", "User 1", false, "", map[string]any{
			"ephemeral": true, "persistent_ephemeral": true,
			"source_type": "pdf_preview", "source_document_id": "doc-1",
		}, nil,
	)
	if err != nil {
		t.Fatalf("create persistent ephemeral conversation: %v", err)
	}
	if !conversation.IsEphemeral || conversation.EphemeralExpiresAt != nil {
		t.Fatalf("persistent ephemeral conversation should not expire: %#v", conversation)
	}
}

func TestConversationListSeparatesAssistantOwnershipFromExecutionEngine(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	now := time.Now().UTC()
	for _, conversation := range []orm.Conversation{
		{ID: "native", DisplayName: "LazyMind native", ChatExecutor: ChatExecutorLazyMind,
			BaseModel: orm.BaseModel{CreateUserID: "u1", CreatedAt: now, UpdatedAt: now}},
		{ID: "managed", DisplayName: "LazyMind managed Codex", ChatExecutor: ChatExecutorCodex,
			BaseModel: orm.BaseModel{CreateUserID: "u1", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)}},
		{ID: "external", DisplayName: "Codex native", ChatExecutor: ChatExecutorCodex,
			BaseModel: orm.BaseModel{CreateUserID: "u1", CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second)}},
		{ID: "archived-external", DisplayName: "Archived Codex native", ChatExecutor: ChatExecutorCodex,
			ArchivedAt: &now, BaseModel: orm.BaseModel{CreateUserID: "u1", CreatedAt: now.Add(3 * time.Second), UpdatedAt: now.Add(3 * time.Second)}},
	} {
		if err := db.Create(&conversation).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, binding := range []orm.ExternalAgentBinding{
		{ID: "managed-binding", ConversationID: "managed", Provider: ChatExecutorCodex,
			HostID: "host-1", ProviderThreadID: "managed-thread", ManagedByLazyMind: true,
			CreatedByUserID: "u1", CreatedAt: now, UpdatedAt: now},
		{ID: "external-binding", ConversationID: "external", Provider: ChatExecutorCodex,
			HostID: "host-1", ProviderThreadID: "external-thread",
			CreatedByUserID: "u1", CreatedAt: now, UpdatedAt: now},
		{ID: "archived-external-binding", ConversationID: "archived-external", Provider: ChatExecutorCodex,
			HostID: "host-1", ProviderThreadID: "archived-external-thread", CreatedByUserID: "u1", CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.Create(&binding).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, session := range []orm.ExternalAgentSession{
		{ID: "managed-session", OwnerUserID: "u1", Provider: ChatExecutorCodex, HostID: "host-1",
			ProviderThreadID: "managed-thread", ProjectKey: "codex-project-1", ProjectName: "DataAnnotation",
			DisplayName: "Managed Codex", Active: true, LastSeenAt: now, CreatedAt: now, UpdatedAt: now},
		{ID: "external-session", OwnerUserID: "u1", Provider: ChatExecutorCodex, HostID: "host-1",
			ProviderThreadID: "external-thread", ProjectKey: "codex-project-1", ProjectName: "DataAnnotation",
			DisplayName: "Codex native", TurnCount: 1,
			Active: true, LastSeenAt: now, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
	}

	list := func(assistant string) []struct {
		ID           string `json:"conversation_id"`
		Assistant    string `json:"assistant"`
		ChatExecutor string `json:"chat_executor"`
		ProjectKey   string `json:"project_key"`
		ProjectName  string `json:"project_name"`
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/core/conversations?assistant="+assistant, nil)
		req.Header.Set("X-User-Id", "u1")
		rec := httptest.NewRecorder()
		ListConversations(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("assistant=%s status=%d body=%s", assistant, rec.Code, rec.Body.String())
		}
		var response struct {
			Conversations []struct {
				ID           string `json:"conversation_id"`
				Assistant    string `json:"assistant"`
				ChatExecutor string `json:"chat_executor"`
				ProjectKey   string `json:"project_key"`
				ProjectName  string `json:"project_name"`
			} `json:"conversations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Conversations
	}

	lazyMind := list(ChatExecutorLazyMind)
	if len(lazyMind) != 1 || lazyMind[0].ID != "native" || lazyMind[0].Assistant != ChatExecutorLazyMind {
		t.Fatalf("LazyMind assistant conversations=%#v", lazyMind)
	}
	codex := list(ChatExecutorCodex)
	if len(codex) != 2 || codex[0].ID != "external" || codex[0].Assistant != ChatExecutorCodex ||
		codex[0].ChatExecutor != ChatExecutorCodex || codex[0].ProjectKey != "codex-project-1" ||
		codex[0].ProjectName != "DataAnnotation" || codex[1].ID != "managed" {
		t.Fatalf("Codex assistant conversations=%#v", codex)
	}
}

func TestConversationListKeepsLazyMindManagedExternalConversationWithoutNativeSession(t *testing.T) {
	database := newChatExecutionTestDB(t)
	db := database.DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	now := time.Now().UTC()
	if err := db.Create(&orm.Conversation{
		ID: "managed", DisplayName: "LazyMind managed Codex", ChatExecutor: ChatExecutorCodex,
		BaseModel: orm.BaseModel{CreateUserID: "u1", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := externalcontext.New(db).BindManagedThread(
		context.Background(), "u1", ChatExecutorCodex, "host-1", "managed-thread", "managed",
	); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/core/conversations?assistant=codex", nil)
	req.Header.Set("X-User-Id", "u1")
	rec := httptest.NewRecorder()
	ListConversations(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response struct {
		Conversations []struct {
			ID string `json:"conversation_id"`
		} `json:"conversations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Conversations) != 1 || response.Conversations[0].ID != "managed" {
		t.Fatalf("managed conversation disappeared without a native catalog session: %#v", response.Conversations)
	}
}

func TestWorkflowSessionAvailableForRequest(t *testing.T) {
	tests := []struct {
		name    string
		session *orm.WorkflowSession
		raw     map[string]any
		want    bool
	}{
		{
			name:    "active session is injected without frontend context",
			session: &orm.WorkflowSession{ID: "session-1", Status: "active"},
			raw:     map[string]any{},
			want:    true,
		},
		{
			name:    "failed session remains available for recovery",
			session: &orm.WorkflowSession{ID: "session-1", Status: "failed"},
			raw:     map[string]any{},
			want:    true,
		},
		{
			name:    "completed session is available when explicitly focused",
			session: &orm.WorkflowSession{ID: "session-1", Status: "completed"},
			raw: map[string]any{
				"workflow_context": map[string]any{"session_id": "session-1"},
			},
			want: true,
		},
		{
			name:    "completed session is not sticky without explicit context",
			session: &orm.WorkflowSession{ID: "session-1", Status: "completed"},
			raw:     map[string]any{},
			want:    false,
		},
		{
			name:    "completed session rejects a stale frontend id",
			session: &orm.WorkflowSession{ID: "session-1", Status: "completed"},
			raw: map[string]any{
				"workflow_context": map[string]any{"session_id": "session-old"},
			},
			want: false,
		},
		{
			name:    "dismissed failed session is unavailable",
			session: &orm.WorkflowSession{ID: "session-1", Status: "failed", Dismissed: true},
			raw:     map[string]any{},
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := workflowSessionAvailableForRequest(tt.session, tt.raw); got != tt.want {
				t.Fatalf("workflowSessionAvailableForRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPromoteAgentRuntimeFlagsPrefersExplicitRequest(t *testing.T) {
	body := map[string]any{
		"agentic_config": map[string]any{
			"enable_workflow": true,
			"enable_subagent": false,
		},
	}
	promoteAgentRuntimeFlags(map[string]any{
		"enable_workflow": false,
	}, body)
	if enabled, _ := body["enable_workflow"].(bool); enabled {
		t.Fatalf("explicit enable_workflow=false was overwritten: %#v", body)
	}
	if enabled, _ := body["enable_subagent"].(bool); enabled {
		t.Fatalf("expected persisted enable_subagent=false: %#v", body)
	}
}

func TestApplyChatFeatureControlsKeepsWorkflowsIndependentFromTaskCenter(t *testing.T) {
	db := newChatExecutionTestDB(t)
	now := time.Now().UTC()
	if err := db.Model(&orm.UserUIPreferences{}).Create(map[string]any{
		"user_id": "user-1", "task_center_enabled": false, "skills_enabled": true,
		"workflows_enabled": true, "mcp_enabled": true, "document_parsing_enabled": true,
		"created_at": now, "updated_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"enable_workflow": true,
		"enable_subagent": true,
		"agentic_config": map[string]any{
			"enable_workflow": true,
			"enable_subagent": true,
		},
	}

	if err := applyChatFeatureControls(t.Context(), db.DB, "user-1", body); err != nil {
		t.Fatal(err)
	}
	if enabled, _ := body["enable_workflow"].(bool); !enabled {
		t.Fatalf("workflow must remain enabled when only the task center is off: %#v", body)
	}
	if enabled, _ := body["enable_subagent"].(bool); enabled {
		t.Fatalf("subagents must be disabled by the task center master control: %#v", body)
	}
	agentConfig := body["agentic_config"].(map[string]any)
	if agentConfig["enable_workflow"] != true || agentConfig["enable_subagent"] != false {
		t.Fatalf("agentic config must keep workflow and subagent controls independent: %#v", agentConfig)
	}
}

func TestApplyChatFeatureControlsKeepsSubagentsIndependentFromWorkflows(t *testing.T) {
	db := newChatExecutionTestDB(t)
	now := time.Now().UTC()
	if err := db.Model(&orm.UserUIPreferences{}).Create(map[string]any{
		"user_id": "user-1", "task_center_enabled": true, "skills_enabled": true,
		"workflows_enabled": false, "mcp_enabled": true, "document_parsing_enabled": true,
		"created_at": now, "updated_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"enable_workflow": true,
		"enable_subagent": true,
		"agentic_config": map[string]any{
			"enable_workflow": true,
			"enable_subagent": true,
		},
	}

	if err := applyChatFeatureControls(t.Context(), db.DB, "user-1", body); err != nil {
		t.Fatal(err)
	}
	if enabled, _ := body["enable_workflow"].(bool); enabled {
		t.Fatalf("workflow must be disabled by its own control: %#v", body)
	}
	if enabled, _ := body["enable_subagent"].(bool); !enabled {
		t.Fatalf("subagents must remain enabled when only workflows are off: %#v", body)
	}
	agentConfig := body["agentic_config"].(map[string]any)
	if agentConfig["enable_workflow"] != false || agentConfig["enable_subagent"] != true {
		t.Fatalf("agentic config must keep workflow and subagent controls independent: %#v", agentConfig)
	}
}

func TestBuildChatRequestBodyPropagatesSensitiveFilterBypass(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{"skip_sensitive_filter": true}, nil, "", 1)
	if skip, _ := body["skip_sensitive_filter"].(bool); !skip {
		t.Fatalf("expected skip_sensitive_filter=true, got %#v", body["skip_sensitive_filter"])
	}
	req := buildLazyChatRequest(body)
	if !req.Runtime.SkipSensitiveFilter {
		t.Fatal("expected upstream runtime to skip repeated sensitive filtering")
	}
}

func TestApplyIntentOperationsPreservesUnchangedFields(t *testing.T) {
	doc := map[string]any{
		"version":        2,
		"revision":       3,
		"goal":           "总结经验",
		"execution_mode": "analysis_only",
		"constraints":    []any{"不要执行原任务"},
	}

	updated, err := applyIntentOperations(doc, []IntentOperation{
		{Op: "add", Field: "corrections", Value: "必须检查 GitHub", Evidence: "检查 GitHub"},
	})
	if err != nil {
		t.Fatalf("apply intent operations: %v", err)
	}
	if updated["goal"] != "总结经验" || updated["execution_mode"] != "analysis_only" {
		t.Fatalf("unchanged intent fields were lost: %#v", updated)
	}
	if intentRevision(updated) != 4 {
		t.Fatalf("expected revision 4, got %#v", updated["revision"])
	}
}

func TestApplyIntentOperationsRejectsInvalidBatch(t *testing.T) {
	_, err := applyIntentOperations(map[string]any{}, []IntentOperation{
		{Op: "set", Field: "constraints", Value: "invalid"},
	})
	if err == nil {
		t.Fatal("expected invalid scalar/list operation to fail")
	}
}

func TestMergeIntentUpdatedIntoExtPreservesExistingFields(t *testing.T) {
	ext := json.RawMessage(`{"mentions":[{"id":"m1"}]}`)
	intent := &IntentUpdatedEvent{
		Scope:         "conversation",
		IntentContext: map[string]any{"goal": "总结经验", "revision": 2},
	}

	merged := mergeIntentUpdatedIntoExt(ext, intent)
	var got map[string]any
	if err := json.Unmarshal(merged, &got); err != nil {
		t.Fatalf("unmarshal merged ext: %v", err)
	}
	if got["mentions"] == nil {
		t.Fatalf("existing ext field was lost: %#v", got)
	}
	updated, ok := got["intent_updated"].(map[string]any)
	if !ok || updated["scope"] != "conversation" {
		t.Fatalf("unexpected intent update: %#v", got["intent_updated"])
	}
}

func TestMergeChunksRetainsConversationIntentUpdate(t *testing.T) {
	intent := &IntentUpdatedEvent{Scope: "conversation", IntentContext: map[string]any{"goal": "新目标"}}
	merged := mergeChunksToFirstChunk([]*ChatChunkResponse{
		{Delta: "前", IntentUpdated: intent},
		{Delta: "后"},
	})
	if merged.Delta != "前后" || merged.IntentUpdated != intent {
		t.Fatalf("intent update was not retained: %#v", merged)
	}
}

func TestBuildLazyChatRequestIncludesConversationIntent(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"conversation_id": "conv-1",
		"intent_context": map[string]any{
			"version": 2,
			"goal":    "总结经验",
		},
	})
	if req.Conversation.IntentContext["goal"] != "总结经验" {
		t.Fatalf("unexpected intent context: %#v", req.Conversation.IntentContext)
	}
}

func TestWorkflowStepParamsFromEventParamsPreservesChatSessionID(t *testing.T) {
	params := workflowStepParamsFromEventParams(map[string]any{
		"workflow_id":            "writer-workflow",
		"step_id":                "generate_outline",
		"session_id":             "ps-1",
		"chat_session_id":        "conv-1_123",
		"user_input":             "go",
		"is_cold_start":          false,
		"retry_hint":             "retry",
		"partial_indices":        map[string]any{"outline": []any{float64(1), float64(3)}},
		"history_files_per_turn": map[string]any{"2": []any{"a.png", "b.pdf"}},
		"filters":                map[string]any{"kb_id": "kb-1"},
		"user_id":                "user-1",
	})

	if params.WorkflowID != "writer-workflow" || params.StepID != "generate_outline" || params.SessionID != "ps-1" {
		t.Fatalf("unexpected basic params: %+v", params)
	}
	if params.ChatSessionID != "conv-1_123" {
		t.Fatalf("expected chat_session_id to be preserved, got %q", params.ChatSessionID)
	}
	if got := params.PartialIndices["outline"]; len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("unexpected partial_indices: %#v", params.PartialIndices)
	}
	if got := params.HistoryFilesPerTurn["2"]; len(got) != 2 || got[0] != "a.png" || got[1] != "b.pdf" {
		t.Fatalf("unexpected history_files_per_turn: %#v", params.HistoryFilesPerTurn)
	}
	if params.Filters["kb_id"] != "kb-1" || params.UserID != "user-1" || params.RetryHint != "retry" {
		t.Fatalf("unexpected remaining params: %+v", params)
	}
}

func TestBuildChatRequestBodyUsesDatasetListFilters(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"conversation": map[string]any{
			"search_config": map[string]any{
				"dataset_list": []any{
					map[string]any{"id": "ds_1"},
					map[string]any{"id": "ds_2"},
				},
				"creators": []any{"user_a"},
				"tags":     []any{"tag_a", "tag_b"},
			},
		},
	}, nil, "", 1)

	filters, ok := body["filters"].(map[string]any)
	if !ok {
		t.Fatalf("expected filters map, got %T", body["filters"])
	}

	kbIDs, ok := filters["kb_id"].([]string)
	if !ok {
		t.Fatalf("expected kb_id []string, got %T", filters["kb_id"])
	}
	if len(kbIDs) != 2 || kbIDs[0] != "ds_1" || kbIDs[1] != "ds_2" {
		t.Fatalf("unexpected kb_id: %#v", kbIDs)
	}

	creators, ok := filters["creator"].([]string)
	if !ok {
		t.Fatalf("expected creator []string, got %T", filters["creator"])
	}
	if len(creators) != 1 || creators[0] != "user_a" {
		t.Fatalf("unexpected creator: %#v", creators)
	}

	tags, ok := filters["tags"].([]string)
	if !ok {
		t.Fatalf("expected tags []string, got %T", filters["tags"])
	}
	if len(tags) != 2 || tags[0] != "tag_a" || tags[1] != "tag_b" {
		t.Fatalf("unexpected tags: %#v", tags)
	}
}

func TestBuildLazyChatRequestPreservesDatasetListFilters(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"conversation": map[string]any{
			"search_config": map[string]any{
				"dataset_list": []any{
					map[string]any{"id": "ds_1"},
				},
			},
		},
	}, nil, "", 1)

	req := buildLazyChatRequest(body)

	if req.Retrieval.Filters == nil || len(req.Retrieval.Filters.DatasetIDs) != 1 || req.Retrieval.Filters.DatasetIDs[0] != "ds_1" {
		t.Fatalf("unexpected retrieval filters: %#v", req.Retrieval.Filters)
	}
}

func TestBuildChatRequestBodyScopesDocumentPreviewRetrieval(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "explain", nil, map[string]any{
		"conversation": map[string]any{
			"search_config": map[string]any{
				"dataset_list": []any{map[string]any{"id": "kb-1"}},
			},
		},
		"document_context": map[string]any{"document_id": "doc-1"},
	}, nil, "", 1)

	filters, ok := body["filters"].(map[string]any)
	if !ok {
		t.Fatalf("expected filters map, got %T", body["filters"])
	}
	docIDs, ok := filters["doc_id"].([]string)
	if !ok || len(docIDs) != 1 || docIDs[0] != "doc-1" {
		t.Fatalf("unexpected doc_id filter: %#v", filters["doc_id"])
	}

	req := buildLazyChatRequest(body)
	if req.Retrieval.Filters == nil || len(req.Retrieval.Filters.DocumentIDs) != 1 || req.Retrieval.Filters.DocumentIDs[0] != "doc-1" {
		t.Fatalf("unexpected document retrieval filters: %#v", req.Retrieval.Filters)
	}
}

func TestBuildLazyChatRequestPreservesDocumentSelectionContext(t *testing.T) {
	documentContext := map[string]any{
		"dataset_id": "kb-1", "document_id": "doc-1",
		"selected_text": "batch size tokens", "paragraph_text": "surrounding paragraph",
	}
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "translate", nil, map[string]any{
		"document_context": documentContext,
	}, nil, "", 1)
	body["surface"] = "knowledge_document_preview"

	req := buildLazyChatRequest(body)
	if req.DocumentContext["selected_text"] != "batch size tokens" ||
		req.DocumentContext["paragraph_text"] != "surrounding paragraph" {
		t.Fatalf("document selection context was not forwarded: %#v", req.DocumentContext)
	}
	if req.Conversation.Surface != "knowledge_document_preview" {
		t.Fatalf("conversation surface was not forwarded: %q", req.Conversation.Surface)
	}
}

func TestBuildChatRequestBodyLoadsFiltersFromConversationDB(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{})
	now := time.Now()
	searchConfig := json.RawMessage(`{"dataset_list":[{"id":"ds_db_1"},{"id":"ds_db_2"}],"creators":["u1"]}`)
	if err := db.Create(&orm.Conversation{
		ID:           "conv-db",
		DisplayName:  "test",
		ChannelID:    "default",
		SearchConfig: searchConfig,
		BaseModel: orm.BaseModel{
			CreateUserID: "u1",
			CreatedAt:    now,
			UpdatedAt:    now,
		},
	}).Error; err != nil {
		t.Fatalf("create conversation: %v", err)
	}

	body := buildChatRequestBody(t.Context(), db.DB, "conv-db", "", "hello", nil, map[string]any{}, nil, "", 2)
	filters, ok := body["filters"].(map[string]any)
	if !ok {
		t.Fatalf("expected filters map from DB search_config, got %T", body["filters"])
	}
	kbIDs, ok := filters["kb_id"].([]string)
	if !ok || len(kbIDs) != 2 || kbIDs[0] != "ds_db_1" || kbIDs[1] != "ds_db_2" {
		t.Fatalf("unexpected kb_id from DB: %#v", filters["kb_id"])
	}
}

func TestBuildChatRequestBodyDropsKnowledgeFiltersWhenRAGIsInactive(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "0")
	db := orm.MigrateTestDB(t, &orm.Conversation{})
	now := time.Now()
	if err := db.Create(&orm.Conversation{
		ID:           "conv-with-kb",
		DisplayName:  "test",
		ChannelID:    "default",
		SearchConfig: json.RawMessage(`{"dataset_list":[{"id":"ds-old"}],"creators":["u1"],"tags":["tag"]}`),
		BaseModel: orm.BaseModel{
			CreateUserID: "u1",
			CreatedAt:    now,
			UpdatedAt:    now,
		},
	}).Error; err != nil {
		t.Fatalf("create conversation: %v", err)
	}

	body := buildChatRequestBody(t.Context(), db.DB, "conv-with-kb", "", "hello", nil, map[string]any{
		"filters":          map[string]any{"kb_id": []string{"ds-request"}},
		"document_context": map[string]any{"dataset_id": "ds-request", "document_id": "doc-old", "file_name": "LISA.pdf"},
	}, nil, "u1", 2)
	if body["filters"] != nil {
		t.Fatalf("filters = %#v, want nil without RAG", body["filters"])
	}
	documentContext, ok := body["document_context"].(map[string]any)
	if !ok || documentContext["document_id"] != "doc-old" || documentContext["dataset_id"] != "ds-request" {
		t.Fatalf("document_context = %#v, want current document available for non-RAG read_document", body["document_context"])
	}
	body["surface"] = "knowledge_document_preview"
	req := buildLazyChatRequest(body)
	if req.DocumentContext["document_id"] != "doc-old" || req.DocumentContext["dataset_id"] != "ds-request" ||
		req.Conversation.Surface != "knowledge_document_preview" || req.Retrieval.Filters != nil {
		t.Fatalf("non-RAG preview lost its exact source binding or enabled retrieval: context=%#v surface=%q filters=%#v",
			req.DocumentContext, req.Conversation.Surface, req.Retrieval.Filters)
	}
}

func TestBuildChatRequestBodyKeepsExistingFilters(t *testing.T) {
	existing := map[string]any{"kb_id": []string{"manual"}}
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"filters": existing,
		"conversation": map[string]any{
			"search_config": map[string]any{
				"dataset_list": []any{map[string]any{"id": "ds_1"}},
			},
		},
	}, nil, "", 1)

	filters, ok := body["filters"].(map[string]any)
	if !ok {
		t.Fatalf("expected filters map, got %T", body["filters"])
	}

	kbIDs, ok := filters["kb_id"].([]string)
	if !ok {
		t.Fatalf("expected kb_id []string, got %T", filters["kb_id"])
	}
	if len(kbIDs) != 1 || kbIDs[0] != "manual" {
		t.Fatalf("expected existing filters to be preserved, got %#v", kbIDs)
	}
}

func TestBuildChatRequestBodyAddsResourceContextWithoutLegacyMemory(t *testing.T) {
	ctx := &evolution.ChatResourceContext{
		DisabledTools:      []string{"bing"},
		AvailableSkills:    []string{"coding/git-workflow"},
		SearchableSkills:   []string{"coding/git-workflow", "lab/extra"},
		UsePersonalization: true,
	}
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "session-1", "hello", nil, map[string]any{}, ctx, "user-1", 1)

	if got := body["session_id"]; got != "session-1" {
		t.Fatalf("expected session_id to be preserved, got %#v", got)
	}
	if got := body["user_id"]; got != "user-1" {
		t.Fatalf("expected user_id to be forwarded, got %#v", got)
	}
	if got, ok := body["disabled_tools"].([]string); !ok || len(got) != 1 || got[0] != "bing" {
		t.Fatalf("unexpected disabled_tools: %#v", body["disabled_tools"])
	}
	if got, ok := body["available_skills"].([]string); !ok || len(got) != 1 || got[0] != "coding/git-workflow" {
		t.Fatalf("unexpected available_skills: %#v", body["available_skills"])
	}
	if got, ok := body["searchable_skills"].([]string); !ok || len(got) != 2 || got[1] != "lab/extra" {
		t.Fatalf("unexpected searchable_skills: %#v", body["searchable_skills"])
	}
	if _, ok := body["skill_fs_url"]; ok {
		t.Fatalf("expected skill_fs_url to be omitted")
	}
	if _, ok := body["memory"]; ok {
		t.Fatalf("legacy memory content must not be sent")
	}
	if _, ok := body["user_preference"]; ok {
		t.Fatalf("legacy user_preference content must not be sent")
	}
	if got, ok := body["use_memory"].(bool); !ok || !got {
		t.Fatalf("expected use_memory default true, got %#v", body["use_memory"])
	}
	if got, ok := body["reasoning"].(bool); !ok || !got {
		t.Fatalf("expected reasoning default true, got %#v", body["reasoning"])
	}
}

func TestBuildChatRequestBodyMergesRequestDisabledTools(t *testing.T) {
	ctx := &evolution.ChatResourceContext{DisabledTools: []string{"bing"}}
	body := buildChatRequestBody(
		context.TODO(), nil, "conv-1", "session-1", "hello", nil,
		map[string]any{"disabled_tools": []any{"ask_user"}}, ctx, "user-1", 1,
	)

	disabled, ok := body["disabled_tools"].([]string)
	if !ok || len(disabled) != 2 || disabled[0] != "ask_user" || disabled[1] != "bing" {
		t.Fatalf("expected request and persisted disabled tools to merge, got %#v", body["disabled_tools"])
	}
}

func TestReplaceAskUserToolResultSupportsJSONCarrier(t *testing.T) {
	content := `before<tool_result>{"id":"call-1","name":"ask_user","result":"Question sent"}</tool_result>after`
	replaced := replaceAskUserToolResult(content, "Q1: Purpose\n  Answer: Personal use")

	if strings.Contains(replaced, `"result":"Question sent"`) {
		t.Fatalf("expected placeholder result to be replaced, got %s", replaced)
	}
	if !strings.Contains(replaced, `"result":"Q1: Purpose\n  Answer: Personal use"`) {
		t.Fatalf("expected structured answer context, got %s", replaced)
	}
}

func TestBuildAskUserToolResultIncludesMandatoryLLMReviewProtocol(t *testing.T) {
	pending := map[string]any{
		"review_hook": map[string]any{
			"kind":       "vocabulary_review_llm",
			"session_id": "session-1",
			"items": []any{map[string]any{
				"question_index": 0, "review_item_id": "item-1",
				"weight": 3.0, "grading_criteria": "answer conveys the core meaning",
			}},
		},
	}
	structured := &askAnswersStructuredPayload{Questions: []askAnsweredQuestionItem{{
		Text: "meaning?", Type: "text", Answer: json.RawMessage(`{"value":"多样的"}`),
	}}}

	got := buildAskUserToolResultContent(pending, structured, nil)
	for _, required := range []string{"MANDATORY_REVIEW_GRADING", "register_review_words", "item-1", `"weight":3`} {
		if !strings.Contains(got, required) {
			t.Fatalf("result missing %q: %s", required, got)
		}
	}
}

func TestBuildAskUserToolResultHidesObjectiveReviewAnswer(t *testing.T) {
	pending := map[string]any{
		"review_hook": map[string]any{"kind": "vocabulary_review_objective"},
	}
	structured := &askAnswersStructuredPayload{Questions: []askAnsweredQuestionItem{{
		Text: "diverse 的中文含义？", Type: "single", Answer: json.RawMessage(`{"value":"各；不一样"}`),
	}}}

	got := buildAskUserToolResultContent(pending, structured, nil)
	for _, hidden := range []string{"diverse", "各；不一样", "Answer:"} {
		if strings.Contains(got, hidden) {
			t.Fatalf("objective result leaked %q: %s", hidden, got)
		}
	}
	if !strings.Contains(got, "backend graded and registered") {
		t.Fatalf("objective result did not explain backend registration: %s", got)
	}
}

func TestFormatVocabularyReviewReportUsesBackendValues(t *testing.T) {
	got := formatVocabularyReviewReport(vocabulary.ReviewSessionReport{
		Total: 4, Correct: 3, Incorrect: 1, Accuracy: 0.75,
		AverageIntervalBefore: 2, AverageIntervalAfter: 6.5,
		DifficultWords: []string{"diverse"},
	})
	for _, required := range []string{"Reviewed 4 words", "75.0% accuracy", "2.0 days", "6.5 days", "diverse"} {
		if !strings.Contains(got, required) {
			t.Fatalf("report missing %q: %s", required, got)
		}
	}
}

func TestBuildChatRequestBodySkipsMemoryAndPreferenceWhenPersonalizationDisabled(t *testing.T) {
	ctx := &evolution.ChatResourceContext{
		DisabledTools:      []string{},
		AvailableSkills:    []string{"coding/git-workflow"},
		UsePersonalization: false,
	}
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "session-1", "hello", nil, map[string]any{}, ctx, "", 1)

	if got, ok := body["use_memory"].(bool); !ok || got {
		t.Fatalf("expected use_memory false, got %#v", body["use_memory"])
	}
	if _, ok := body["memory"]; ok {
		t.Fatalf("expected memory to be omitted when personalization is disabled")
	}
	if _, ok := body["user_preference"]; ok {
		t.Fatalf("expected user_preference to be omitted when personalization is disabled")
	}
}

func TestBuildChatRequestBodyPreservesExplicitReasoningFalse(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"reasoning": false,
	}, nil, "", 1)

	if got, ok := body["reasoning"].(bool); !ok || got {
		t.Fatalf("expected reasoning false, got %#v", body["reasoning"])
	}
}

func TestBuildChatRequestBodyForwardsThinkingDepth(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"thinking_depth": "low",
	}, nil, "", 1)

	if got := body["thinking_depth"]; got != "low" {
		t.Fatalf("expected low thinking depth, got %#v", got)
	}
	req := buildLazyChatRequest(body)
	if req.Runtime.ThinkingDepth != "low" {
		t.Fatalf("expected upstream low thinking depth, got %q", req.Runtime.ThinkingDepth)
	}
}

func TestBuildChatRequestBodyDefaultsInvalidThinkingDepth(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"thinking_depth": "turbo",
	}, nil, "", 1)
	if got := body["thinking_depth"]; got != "medium" {
		t.Fatalf("expected medium thinking depth, got %#v", got)
	}
}

func TestBuildChatRequestBodyAcceptsMaxThinkingDepth(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "", "hello", nil, map[string]any{
		"thinking_depth": "MAX",
	}, nil, "", 1)
	if got := body["thinking_depth"]; got != "max" {
		t.Fatalf("expected max thinking depth, got %#v", got)
	}
	if got := buildLazyChatRequest(body).Runtime.ThinkingDepth; got != "max" {
		t.Fatalf("expected upstream max thinking depth, got %q", got)
	}
}

func TestBuildChatHistoryExtPreservesMultimodalInput(t *testing.T) {
	ext := buildChatHistoryExt(map[string]any{
		"input": []any{
			map[string]any{"input_type": "text", "text": "记住这个是王牌超"},
			map[string]any{
				"input_type":   "image",
				"uri":          "/var/lib/lazymind/uploads/tmp/users/u1/files/upload_a.jpg",
				"input_base64": "data:image/jpeg;base64,/9j/abc",
			},
		},
	}, "记住这个是王牌超")

	var payload struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(ext, &payload); err != nil {
		t.Fatalf("unmarshal ext: %v", err)
	}
	if len(payload.Input) != 2 {
		t.Fatalf("expected 2 input items, got %#v", payload.Input)
	}
	if got := payload.Input[1]["input_type"]; got != "image" {
		t.Fatalf("expected image item to be preserved, got %#v", got)
	}
	if got := payload.Input[1]["input_base64"]; got != "data:image/jpeg;base64,/9j/abc" {
		t.Fatalf("expected image base64 to be preserved, got %#v", got)
	}
}

func TestBuildChatHistoryExtPreservesDocumentSelectionContext(t *testing.T) {
	ext := buildChatHistoryExt(map[string]any{
		"input": []any{map[string]any{"input_type": "text", "text": "explain"}},
		"document_context": map[string]any{
			"document_id": "doc-1", "segment_id": "seg-2", "page": float64(3),
		},
	}, "explain")
	var payload struct {
		DocumentContext map[string]any `json:"document_context"`
	}
	if err := json.Unmarshal(ext, &payload); err != nil {
		t.Fatalf("unmarshal ext: %v", err)
	}
	if payload.DocumentContext["document_id"] != "doc-1" ||
		payload.DocumentContext["segment_id"] != "seg-2" {
		t.Fatalf("document context was not preserved: %#v", payload.DocumentContext)
	}
}

func TestBuildChatHistoryExtPreservesSyntheticSource(t *testing.T) {
	for _, source := range []string{"", "driver", "auto_continue"} {
		name := source
		if name == "" {
			name = "user"
		}
		t.Run(name, func(t *testing.T) {
			query := "请重试本步，保留已选论文。"
			raw := map[string]any{"query": query}
			if source != "" {
				raw["workflow_context"] = map[string]any{"synthetic_source": source}
			}
			ext := buildChatHistoryExt(raw, query)
			var payload struct {
				SyntheticSource string `json:"synthetic_source"`
			}
			if err := json.Unmarshal(ext, &payload); err != nil || payload.SyntheticSource != source {
				t.Fatalf("history lost message source: %s %v", ext, err)
			}
			previous := orm.ChatHistory{Ext: ext}
			regenerated := buildChatHistoryExtWithTrail(map[string]any{"query": query}, query, nil,
				chatPersistTarget{IsRegeneration: true, Existing: &previous})
			payload.SyntheticSource = ""
			if err := json.Unmarshal(regenerated, &payload); err != nil || payload.SyntheticSource != source {
				t.Fatalf("regeneration changed message source: %s %v", regenerated, err)
			}
		})
	}
}

func TestBuildChatHistoryExtUsesDisplayQueryForAutomatedContext(t *testing.T) {
	ext := buildChatHistoryExt(map[string]any{
		"input": []any{
			map[string]any{"input_type": "text", "text": "large internal model context"},
			map[string]any{"input_type": "image", "uri": "/uploads/dog.jpg"},
		},
		"display_query": "用户任务描述",
	}, "用户任务描述")
	var payload struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(ext, &payload); err != nil {
		t.Fatalf("unmarshal ext: %v", err)
	}
	if len(payload.Input) != 2 {
		t.Fatalf("expected text+image input items, got %#v", payload.Input)
	}
	if got := payload.Input[0]["text"]; got != "用户任务描述" {
		t.Fatalf("expected display query text, got %#v", got)
	}
	if strings.Contains(string(ext), "large internal model context") {
		t.Fatalf("history ext must not keep internal model text: %s", ext)
	}
	if got := payload.Input[1]["uri"]; got != "/uploads/dog.jpg" {
		t.Fatalf("expected image uri to be preserved, got %#v", got)
	}
}

func TestCollectedInputsForConversationReturnsSnapshotAndSummary(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.TaskCenterTask{}, &orm.TaskRunInput{}, &orm.TaskRunOutput{})
	now := time.Now().UTC()
	if err := db.Create(&orm.TaskCenterTask{ID: "downstream", UserID: "u", ConversationID: "weekly-conv", TaskType: "scheduled", Status: "succeeded", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.TaskRunOutput{ID: "output", TaskID: "upstream", ConversationID: "daily-conv", SummaryText: "日报摘要", OutputStatus: "ready", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	snapshot, _ := json.Marshal(map[string]any{"source_name": "Github调研", "executed_at": now, "mode": "摘要"})
	if err := db.Create(&orm.TaskRunInput{ID: "input", DownstreamTaskID: "downstream", UpstreamTaskID: "upstream", DependencyID: "dep", OutputID: "output", Position: 0, SnapshotJSON: snapshot, CreatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	items := collectedInputsForConversation(context.Background(), db.DB, "weekly-conv")
	if len(items) != 1 || items[0]["summary"] != "日报摘要" || items[0]["source_name"] != "Github调研" || items[0]["conversation_id"] != "daily-conv" {
		t.Fatalf("unexpected collected inputs: %#v", items)
	}
}

func TestGetConversationDetailReturnsStoredMultimodalInput(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.ConversationOpening{}, &orm.ChatHistory{}, &orm.ExternalAgentBinding{}, &orm.ConversationForkOrigin{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now()
	ext := buildChatHistoryExt(map[string]any{
		"input": []any{
			map[string]any{"input_type": "text", "text": "记住这个是王牌超"},
			map[string]any{
				"input_type":   "image",
				"uri":          "/var/lib/lazymind/uploads/tmp/users/u1/files/upload_a.jpg",
				"input_base64": "data:image/jpeg;base64,/9j/abc",
			},
		},
	}, "记住这个是王牌超")
	if err := db.Create(&orm.Conversation{
		ID:            "conv-1",
		DisplayName:   "记住这个是王牌超",
		ChannelID:     "default",
		ThinkingDepth: "high",
		SearchConfig:  json.RawMessage(`{}`),
		BaseModel: orm.BaseModel{
			CreateUserID:   "u1",
			CreateUserName: "User 1",
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}).Error; err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := db.Create(&orm.ChatHistory{
		ID:             "h_1",
		Seq:            1,
		ConversationID: "conv-1",
		RawContent:     "记住这个是王牌超",
		Content:        "记住这个是王牌超",
		Result:         "好的",
		Ext:            ext,
		TimeMixin:      orm.TimeMixin{CreateTime: now, UpdateTime: now},
	}).Error; err != nil {
		t.Fatalf("create history: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/core/conversations/conv-1:detail", nil)
	req.Header.Set("X-User-Id", "u1")
	req = mux.SetURLVars(req, map[string]string{"name": "conv-1:detail"})
	rec := httptest.NewRecorder()

	GetConversationDetail(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Conversation struct {
			ConversationID string `json:"conversation_id"`
			DisplayName    string `json:"display_name"`
			ThinkingDepth  string `json:"thinking_depth"`
		} `json:"conversation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Conversation.ConversationID != "conv-1" {
		t.Fatalf("expected conversation_id conv-1, got %q", resp.Conversation.ConversationID)
	}
	if resp.Conversation.DisplayName != "记住这个是王牌超" {
		t.Fatalf("expected display_name preserved, got %q", resp.Conversation.DisplayName)
	}
	if resp.Conversation.ThinkingDepth != "high" {
		t.Fatalf("expected thinking_depth high, got %q", resp.Conversation.ThinkingDepth)
	}
}

func TestChatHistoryResponseIncludesMentions(t *testing.T) {
	item := chatHistoryToResponseItem(orm.ChatHistory{
		RawContent: "查看知识库1",
		Ext:        json.RawMessage(`{"input":[{"input_type":"text","text":"查看知识库1"}],"mentions":[{"mention_id":"m1","type":"knowledge_base","resource_id":"ds_1","display_name":"知识库1","start":2,"end":7}]}`),
	})
	mentions, ok := item["mentions"].([]any)
	if !ok || len(mentions) != 1 {
		t.Fatalf("mentions missing from history response: %#v", item["mentions"])
	}
}

func TestChatHistoryResponseKeepsAnsweredAskPendingReadOnly(t *testing.T) {
	item := chatHistoryToResponseItem(orm.ChatHistory{
		Ext: json.RawMessage(`{
			"ask_pending":{"ask_id":"ask-1","questions":[]},
			"ask_answered":true,
			"ask_saved_answers":{"0":{"type":"text","value":"done"}}
		}`),
	})
	if _, exists := item["ask_pending"]; !exists {
		t.Fatalf("answered ask_pending missing from history response: %#v", item)
	}
	if answered, _ := item["ask_answered"].(bool); !answered {
		t.Fatalf("answered marker missing from history response: %#v", item)
	}
	if _, exists := item["ask_saved_answers"]; !exists {
		t.Fatalf("answered ask_saved_answers missing from history response: %#v", item)
	}
}

func TestSubmittedAskAnswersPreservesQuestionIndexes(t *testing.T) {
	answers := submittedAskAnswers(map[string]any{"questions": []any{
		map[string]any{"answer": map[string]any{"type": "single", "value": "A"}},
		map[string]any{"answer": nil},
		map[string]any{"answer": map[string]any{"type": "text", "value": "word"}},
	}})
	if len(answers) != 2 || answers["0"] == nil || answers["2"] == nil {
		t.Fatalf("submitted answers were not preserved by index: %#v", answers)
	}
}

func TestSubmittedAskTargetsOlderCompositeAfterMailReceipt(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.ChatHistory{}).DB
	histories := []orm.ChatHistory{
		{ID: "ordinary", ConversationID: "owned", Seq: 1, Result: `<tool_result>Question sent to user (ask_id=ordinary).</tool_result>`,
			Ext: json.RawMessage(`{"ask_pending":{"ask_id":"ordinary","mail_draft_only":false,"questions":[{"text":"Date?","type":"text"}],"mail_drafts":[{"draft_id":"one","status":"draft"}]}}`)},
		{ID: "receipt", ConversationID: "owned", Seq: 2, Result: "Mail sent",
			Ext: json.RawMessage(`{"ask_pending":{"ask_id":"receipt","mail_draft_only":true,"questions":[],"mail_drafts":[{"draft_id":"one","status":"sent"}]}}`)},
	}
	for _, h := range histories {
		if err := db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	submission := map[string]any{"ask_id": "ordinary", "questions": []any{
		map[string]any{"text": "Date?", "type": "text", "answer": map[string]any{"type": "text", "value": "Friday"}},
	}}
	if err := validateWorkspaceAskSubmission(histories, map[string]any{"ask_answers_structured": submission}); err != nil {
		t.Fatalf("older composite answer rejected: %v", err)
	}
	messages := buildHistoryMessages(histories, submission)
	if !strings.Contains(messages[1]["content"].(string), "Friday") || messages[3]["content"] != "Mail sent" {
		t.Fatalf("wrong history rewritten: %#v", messages)
	}
	markLastAskPendingAnswered(context.Background(), db, histories, submission)
	var updated orm.ChatHistory
	if err := db.First(&updated, "id = ?", "ordinary").Error; err != nil {
		t.Fatal(err)
	}
	var ext map[string]any
	if err := json.Unmarshal(updated.Ext, &ext); err != nil {
		t.Fatal(err)
	}
	if ext["ask_answered"] != true || ext["ask_saved_answers"] == nil || !strings.Contains(string(updated.Ext), "Friday") {
		t.Fatalf("submitted answers not persisted: %s", updated.Ext)
	}
	updated = orm.ChatHistory{}
	if err := db.First(&updated, "id = ?", "receipt").Error; err != nil {
		t.Fatal(err)
	}
	assertStoredArtifactValue(t, updated.Ext, string(histories[1].Ext))
	if _, err := submitObjectiveVocabularyAnswers(context.Background(), db, "owner", histories, submission); err != nil {
		t.Fatalf("ordinary submission incorrectly processed as another card: %v", err)
	}
}

func TestSubmittedAskSurvivesAutosaveAfterHistoryLoad(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.ChatHistory{}).DB
	loaded := orm.ChatHistory{ID: "ordinary", ConversationID: "owned", Seq: 1,
		Ext: json.RawMessage(`{"ask_pending":{"ask_id":"ordinary","mail_draft_only":false,"questions":[{"text":"Day?","type":"single","choices":["Mon","Wed"]}],"mail_drafts":[{"draft_id":"one","status":"draft"}]}}`)}
	stored := loaded
	stored.Ext = json.RawMessage(`{"ask_pending":{"ask_id":"ordinary","mail_draft_only":false,"questions":[{"text":"Day?","type":"single","choices":["Mon","Wed"]}],"mail_drafts":[{"draft_id":"one","status":"draft"}]},"ask_saved_answers":{"0":{"type":"single","value":"Wed"}}}`)
	if err := db.Create(&stored).Error; err != nil {
		t.Fatal(err)
	}
	submission := map[string]any{"ask_id": "ordinary", "questions": []any{
		map[string]any{"text": "Day?", "type": "single", "choices": []any{"Mon", "Wed"}, "custom_choices": []any{"Mon", "Wed"},
			"answer": map[string]any{"type": "single", "value": "Wed"}},
	}}
	markLastAskPendingAnswered(context.Background(), db, []orm.ChatHistory{loaded}, submission)
	var updated orm.ChatHistory
	if err := db.First(&updated, "id = ?", "ordinary").Error; err != nil {
		t.Fatal(err)
	}
	var ext map[string]any
	if err := json.Unmarshal(updated.Ext, &ext); err != nil {
		t.Fatal(err)
	}
	if ext["ask_answered"] != true {
		t.Fatalf("answer lost after a concurrent autosave: %s", updated.Ext)
	}
}

func TestObjectiveAskSubmissionRejectsForeignOwnershipBeforeSideEffects(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}).DB
	conversation := orm.Conversation{ID: "foreign", BaseModel: orm.BaseModel{CreateUserID: "other-user"}}
	if err := db.Create(&conversation).Error; err != nil {
		t.Fatal(err)
	}
	histories := []orm.ChatHistory{{ID: "review", ConversationID: "foreign", Ext: json.RawMessage(
		`{"ask_pending":{"ask_id":"review","questions":[],"review_hook":{"kind":"vocabulary_review_objective","session_id":"private"}}}`,
	)}}
	_, err := submitObjectiveVocabularyAnswers(context.Background(), db, "owner", histories, map[string]any{"ask_id": "review", "questions": []any{}})
	if err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("foreign card was not rejected before review processing: %v", err)
	}
	_, err = submitObjectiveVocabularyAnswers(context.Background(), nil, "owner", histories, map[string]any{"ask_id": "wrong", "questions": []any{}})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("wrong id reached review processing: %v", err)
	}
}

func TestInvalidAskSubmissionHasNoPersistenceOrRewriteSideEffects(t *testing.T) {
	for _, scenario := range []string{"wrong_id", "missing_id", "forged_question", "mail_only", "env_input", "answered", "foreign_conversation", "stale_snapshot"} {
		t.Run(scenario, func(t *testing.T) {
			db := orm.MigrateTestDB(t, &orm.ChatHistory{}).DB
			pending := map[string]any{"ask_id": "ordinary", "questions": []any{map[string]any{"text": "Date?", "type": "text"}}}
			ext := map[string]any{"ask_pending": pending}
			submission := map[string]any{"ask_id": "ordinary", "questions": []any{map[string]any{"text": "Date?", "type": "text", "answer": map[string]any{"type": "text", "value": "Friday"}}}}
			switch scenario {
			case "wrong_id":
				submission["ask_id"] = "wrong"
			case "missing_id":
				delete(submission, "ask_id")
			case "forged_question":
				submission["questions"].([]any)[0].(map[string]any)["text"] = "Forged"
			case "mail_only":
				pending["mail_draft_only"] = true
			case "env_input":
				pending["env_input"] = map[string]any{"name": "SECRET"}
			case "answered":
				ext["ask_answered"] = true
			}
			encoded, _ := json.Marshal(ext)
			h := orm.ChatHistory{ID: "target", ConversationID: "owned", Ext: encoded, Result: `<tool_result>Question sent to user (ask_id=ordinary).</tool_result>`}
			stored := h
			if scenario == "foreign_conversation" {
				stored.ConversationID = "foreign"
			}
			if scenario == "stale_snapshot" {
				stored.Ext = json.RawMessage(`{"ask_pending":{"ask_id":"replacement"}}`)
			}
			if err := db.Create(&stored).Error; err != nil {
				t.Fatal(err)
			}
			markLastAskPendingAnswered(context.Background(), db, []orm.ChatHistory{h}, submission)
			var actual orm.ChatHistory
			if err := db.First(&actual, "id = ?", h.ID).Error; err != nil {
				t.Fatal(err)
			}
			assertStoredArtifactValue(t, actual.Ext, string(stored.Ext))
			if scenario != "foreign_conversation" && scenario != "stale_snapshot" {
				if validateWorkspaceAskSubmission([]orm.ChatHistory{h}, map[string]any{"ask_answers_structured": submission}) == nil {
					t.Fatal("invalid submission accepted")
				}
				messages := buildHistoryMessages([]orm.ChatHistory{h}, submission)
				if strings.Contains(messages[1]["content"].(string), "Friday") {
					t.Fatal("invalid answer injected into model history")
				}
			}
		})
	}
}

func TestChatHistoryResponseKeepsLatestUnansweredAskPending(t *testing.T) {
	item := chatHistoryToResponseItem(orm.ChatHistory{
		Ext: json.RawMessage(`{
			"ask_pending":{"ask_id":"ask-1","questions":[]},
			"ask_saved_answers":{"0":{"type":"text","value":"partial"}}
		}`),
	})
	if _, exists := item["ask_pending"]; !exists {
		t.Fatalf("unanswered ask_pending missing from history response: %#v", item)
	}
	if _, exists := item["ask_saved_answers"]; !exists {
		t.Fatalf("unanswered ask_saved_answers missing from history response: %#v", item)
	}
}

func TestChatHistoryResponseIncludesThinkingDuration(t *testing.T) {
	item := chatHistoryToResponseItem(orm.ChatHistory{
		Result:            "<think>分析并调用工具</think>最终答案",
		ThinkingDurationS: 7,
	})
	if got := item["thinking_time_s"]; got != int64(7) {
		t.Fatalf("thinking_time_s: got %#v want 7", got)
	}
	if got := item["reasoning_content"]; got != "分析并调用工具" {
		t.Fatalf("reasoning_content: got %#v", got)
	}
}

func TestArchiveRegeneratedFailedRunAttemptsPreservesOrderAndExt(t *testing.T) {
	firstCreatedAt := time.Date(2026, time.August, 31, 1, 2, 3, 0, time.FixedZone("UTC+8", 8*60*60))
	first := orm.ChatHistory{
		Result:      "first partial answer",
		RunID:       "run-first",
		RunStatus:   "failed",
		RunTerminal: json.RawMessage(`{"status":"failed","reason":"model_failure","code":"authentication_failed","partial_output":true,"provider_raw_error":"secret-first"}`),
		Ext:         json.RawMessage(`{"custom":{"keep":true},"input":[{"text":"old"}],"model_route":{"mode":"auto","strategy":"structured_policy_v1","task_class":"simple","reason":"simple_task","model_id":"model-first","provider_id":"provider-first","provider_name":"First","model_name":"first-model","source":"own"}}`),
		TimeMixin:   orm.TimeMixin{CreateTime: firstCreatedAt},
	}
	archived := archiveRegeneratedFailedRunAttempt(
		json.RawMessage(`{"input":[{"text":"current"}],"new_field":"keep-new"}`),
		chatPersistTarget{IsRegeneration: true, Existing: &first},
	)

	secondCreatedAt := firstCreatedAt.Add(time.Minute)
	second := orm.ChatHistory{
		Result:      "second partial answer",
		RunID:       "run-second",
		RunStatus:   "interrupted",
		RunTerminal: json.RawMessage(`{"status":"interrupted","reason":"model_failure","code":"rate_limited","partial_output":true,"provider_raw_error":"secret-second"}`),
		Ext: mergeChatModelRouteIntoExt(archived, map[string]any{
			chatModelRouteBodyKey: &chatModelRoute{
				Mode: chatModelModeAuto, Strategy: "structured_policy_v1",
				TaskClass: "complex", Reason: "complex_task",
				ModelID: "model-second", ProviderID: "provider-second",
				ProviderName: "Second", ModelName: "second-model", Source: "own",
			},
		}),
		TimeMixin: orm.TimeMixin{CreateTime: secondCreatedAt},
	}
	archived = archiveRegeneratedFailedRunAttempt(
		json.RawMessage(`{"input":[{"text":"latest"}]}`),
		chatPersistTarget{IsRegeneration: true, Existing: &second},
	)

	var payload struct {
		Custom   map[string]any     `json:"custom"`
		Input    []map[string]any   `json:"input"`
		NewField string             `json:"new_field"`
		Attempts []failedRunAttempt `json:"failed_run_attempts"`
	}
	if err := json.Unmarshal(archived, &payload); err != nil {
		t.Fatalf("decode archived history ext: %v", err)
	}
	if keep, _ := payload.Custom["keep"].(bool); !keep || payload.NewField != "keep-new" {
		t.Fatalf("existing ext fields were lost: %#v", payload)
	}
	if len(payload.Input) != 1 || payload.Input[0]["text"] != "latest" {
		t.Fatalf("current ext did not override stale input: %#v", payload.Input)
	}
	if len(payload.Attempts) != 2 {
		t.Fatalf("expected two failed attempts, got %#v", payload.Attempts)
	}
	if payload.Attempts[0].RunID != "run-first" || payload.Attempts[0].RunStatus != "failed" || payload.Attempts[0].Result != "first partial answer" {
		t.Fatalf("unexpected first failed attempt: %#v", payload.Attempts[0])
	}
	if payload.Attempts[1].RunID != "run-second" || payload.Attempts[1].RunStatus != "interrupted" || payload.Attempts[1].Result != "second partial answer" {
		t.Fatalf("unexpected second failed attempt: %#v", payload.Attempts[1])
	}
	if payload.Attempts[0].ModelRoute == nil || payload.Attempts[0].ModelRoute.ModelID != "model-first" ||
		payload.Attempts[1].ModelRoute == nil || payload.Attempts[1].ModelRoute.ModelID != "model-second" {
		t.Fatalf("failed attempt routes were not preserved: %#v", payload.Attempts)
	}
	if !payload.Attempts[0].CreateTime.Equal(firstCreatedAt.UTC()) || !payload.Attempts[1].CreateTime.Equal(secondCreatedAt.UTC()) {
		t.Fatalf("failed attempt timestamps changed: %#v", payload.Attempts)
	}
	if strings.Contains(string(archived), "provider_raw_error") || strings.Contains(string(archived), "secret-") {
		t.Fatalf("archived history leaked provider payload: %s", archived)
	}
}

func TestChatHistoryResponseIncludesSanitizedFailedAttempts(t *testing.T) {
	item := chatHistoryToResponseItem(orm.ChatHistory{
		Ext: json.RawMessage(`{
			"failed_run_attempts":[{
				"result":"partial answer",
				"run_id":"run-1",
				"run_status":"failed",
				"run_terminal":{"status":"failed","reason":"model_failure","code":"authentication_failed","partial_output":true,"provider_raw_error":"do-not-return"},
				"model_route":{"mode":"auto","strategy":"structured_policy_v1","task_class":"simple","reason":"simple_task","model_id":"model-1","provider_id":"provider-1","provider_name":"Provider","model_name":"Model","source":"own"},
				"create_time":"2026-08-31T01:02:03Z"
			}],
			"provider_raw_error":"also-do-not-return"
		}`),
	})

	attempts, ok := item["failed_attempts"].([]failedRunAttempt)
	if !ok || len(attempts) != 1 {
		t.Fatalf("failed attempts missing from history response: %#v", item["failed_attempts"])
	}
	if attempts[0].RunID != "run-1" || attempts[0].RunTerminal.Code != "authentication_failed" {
		t.Fatalf("unexpected failed attempt response: %#v", attempts[0])
	}
	if attempts[0].ModelRoute == nil || attempts[0].ModelRoute.ModelID != "model-1" {
		t.Fatalf("failed attempt route missing from history response: %#v", attempts[0])
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("encode history response: %v", err)
	}
	if strings.Contains(string(encoded), "provider_raw_error") || strings.Contains(string(encoded), "do-not-return") {
		t.Fatalf("history response leaked provider payload: %s", encoded)
	}
}

func TestChatHistoryResponseHidesLegacyCollectedContext(t *testing.T) {
	item := chatHistoryToResponseItem(orm.ChatHistory{
		RawContent: `<collected-task-context>large internal context</collected-task-context>
<current-task-request>
这是当前需要执行的任务要求，请使用上方已完成的历史执行结果作答：
生成本周调研报告
</current-task-request>`,
	})
	if got := item["query"]; got != "生成本周调研报告" {
		t.Fatalf("query = %q", got)
	}
}

func TestElapsedThinkingSecondsRoundsUp(t *testing.T) {
	tests := []struct {
		name    string
		elapsed time.Duration
		want    int64
	}{
		{name: "initial reasoning chunk", elapsed: 0, want: 1},
		{name: "sub-second reasoning", elapsed: 250 * time.Millisecond, want: 1},
		{name: "exact second", elapsed: time.Second, want: 1},
		{name: "partial next second", elapsed: time.Second + time.Millisecond, want: 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := elapsedThinkingSeconds(tc.elapsed); got != tc.want {
				t.Fatalf("elapsedThinkingSeconds(%s) = %d, want %d", tc.elapsed, got, tc.want)
			}
		})
	}
}

func TestGetConversationDetailFiltersMissingDatasets(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.ConversationOpening{}, &orm.ChatHistory{}, &orm.Dataset{}, &orm.ExternalAgentBinding{}, &orm.ConversationForkOrigin{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now()
	deletedAt := now.Add(-time.Hour)
	if err := db.Create([]orm.Dataset{
		{
			ID:          "ds_live",
			KbID:        "ds_live",
			DisplayName: "Live Dataset",
			BaseModel: orm.BaseModel{
				CreateUserID:   "u1",
				CreateUserName: "User 1",
				CreatedAt:      now,
				UpdatedAt:      now,
			},
		},
		{
			ID:          "ds_deleted",
			KbID:        "ds_deleted",
			DisplayName: "Deleted Dataset",
			BaseModel: orm.BaseModel{
				CreateUserID:   "u1",
				CreateUserName: "User 1",
				CreatedAt:      now,
				UpdatedAt:      now,
				DeletedAt:      &deletedAt,
			},
		},
	}).Error; err != nil {
		t.Fatalf("create datasets: %v", err)
	}
	if err := db.Create(&orm.Conversation{
		ID:           "conv-1",
		DisplayName:  "test",
		ChannelID:    "default",
		SearchConfig: json.RawMessage(`{"dataset_list":[{"id":"ds_live"},{"id":"ds_deleted"},{"id":"ds_missing"}],"creators":["u1"],"top_k":3}`),
		BaseModel: orm.BaseModel{
			CreateUserID:   "u1",
			CreateUserName: "User 1",
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}).Error; err != nil {
		t.Fatalf("create conversation: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/core/conversations/conv-1:detail", nil)
	req.Header.Set("X-User-Id", "u1")
	req = mux.SetURLVars(req, map[string]string{"name": "conv-1:detail"})
	rec := httptest.NewRecorder()

	GetConversationDetail(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Conversation struct {
			SearchConfig map[string]any `json:"search_config"`
		} `json:"conversation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	rawList, ok := resp.Conversation.SearchConfig["dataset_list"].([]any)
	if !ok {
		t.Fatalf("expected dataset_list array, got %T", resp.Conversation.SearchConfig["dataset_list"])
	}
	if len(rawList) != 1 {
		t.Fatalf("expected one existing dataset, got %#v", rawList)
	}
	selector, _ := rawList[0].(map[string]any)
	if selector["id"] != "ds_live" {
		t.Fatalf("expected ds_live to remain, got %#v", rawList)
	}
	if resp.Conversation.SearchConfig["top_k"] != float64(3) {
		t.Fatalf("expected top_k preserved, got %#v", resp.Conversation.SearchConfig["top_k"])
	}
}

func TestGetConversationHistoryReturnsStoredMultimodalInput(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.ConversationOpening{}, &orm.ChatHistory{}, &orm.ChatRunPerformance{}, &orm.ConversationFollowUp{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now()
	ext := buildChatHistoryExt(map[string]any{
		"input": []any{
			map[string]any{"input_type": "text", "text": "记住这个是王牌超"},
			map[string]any{
				"input_type":   "image",
				"uri":          "/var/lib/lazymind/uploads/tmp/users/u1/files/upload_a.jpg",
				"input_base64": "data:image/jpeg;base64,/9j/abc",
			},
		},
	}, "记住这个是王牌超")
	if err := db.Create(&orm.Conversation{
		ID:           "conv-1",
		DisplayName:  "记住这个是王牌超",
		ChannelID:    "default",
		SearchConfig: json.RawMessage(`{}`),
		BaseModel: orm.BaseModel{
			CreateUserID:   "u1",
			CreateUserName: "User 1",
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}).Error; err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := db.Create(&orm.ChatHistory{
		ID:             "h_1",
		Seq:            1,
		ConversationID: "conv-1",
		RawContent:     "记住这个是王牌超",
		Content:        "记住这个是王牌超",
		Result:         "好的",
		RunID:          "run-history-performance",
		ToolCallTurns:  8,
		Ext:            ext,
		TimeMixin:      orm.TimeMixin{CreateTime: now, UpdateTime: now},
	}).Error; err != nil {
		t.Fatalf("create history: %v", err)
	}
	// Old accepted steering is no longer actionable queue state, but it must
	// remain part of the durable transcript returned after a service restart.
	acceptedAt := now.Add(-time.Hour)
	seedFollowUp(t, db, orm.ConversationFollowUp{
		ID: "steer-1", ConversationID: "conv-1", Mode: followUpModeSteer, Status: followUpAccepted,
		TargetRunID: "run-history-performance", TargetHistoryID: "h_1", AcceptedAt: &acceptedAt,
	})
	if err := db.Model(&orm.ConversationFollowUp{}).Where("id = ?", "steer-1").
		Update("content", json.RawMessage(`{"text":"guide","_steering_assistant_snapshot":"partial answer before guidance"}`)).Error; err != nil {
		t.Fatalf("persist steering snapshot: %v", err)
	}
	if err := persistRunPerformance(context.Background(), db.DB, runPerformanceRecord{
		RunID: "run-history-performance", ConversationID: "conv-1", HistoryID: "h_1", UserID: "u1",
		Status: "completed", Metrics: &RunPerformanceMetrics{
			SchemaVersion: 1, ModelSteps: 1, ModelMS: metricInt64(500), OutputTokens: metricInt64(10),
		},
	}); err != nil {
		t.Fatalf("create performance history: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/core/conversations/conv-1:history", nil)
	req.Header.Set("X-User-Id", "u1")
	req = mux.SetURLVars(req, map[string]string{"name": "conv-1:history"})
	rec := httptest.NewRecorder()

	GetConversationHistory(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ConversationID string `json:"conversation_id"`
		History        []struct {
			Input              []map[string]any      `json:"input"`
			ToolCallTurns      int                   `json:"tool_call_turns"`
			PerformanceMetrics RunPerformanceMetrics `json:"performance_metrics"`
			SteeringMessages   []struct {
				ID                string     `json:"id"`
				Text              string     `json:"text"`
				TargetHistoryID   string     `json:"target_history_id"`
				AssistantSnapshot string     `json:"assistant_snapshot"`
				AcceptedAt        *time.Time `json:"accepted_at"`
			} `json:"steering_messages"`
		} `json:"history"`
		TotalSize int `json:"total_size"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.ConversationID != "conv-1" {
		t.Fatalf("expected conversation_id conv-1, got %q", resp.ConversationID)
	}
	if resp.TotalSize != 1 {
		t.Fatalf("expected total_size 1, got %d", resp.TotalSize)
	}
	if len(resp.History) != 1 || len(resp.History[0].Input) != 2 {
		t.Fatalf("expected response history input to include 2 items, got %#v", resp.History)
	}
	if got := resp.History[0].Input[1]["input_type"]; got != "image" {
		t.Fatalf("expected image input in history response, got %#v", got)
	}
	if got := resp.History[0].Input[1]["uri"]; got != "/var/lib/lazymind/uploads/tmp/users/u1/files/upload_a.jpg" {
		t.Fatalf("expected image uri in history response, got %#v", got)
	}
	if got := resp.History[0].ToolCallTurns; got != 8 {
		t.Fatalf("expected tool_call_turns 8, got %d", got)
	}
	if len(resp.History[0].SteeringMessages) != 1 ||
		resp.History[0].SteeringMessages[0].ID != "steer-1" ||
		resp.History[0].SteeringMessages[0].Text != "guide" ||
		resp.History[0].SteeringMessages[0].TargetHistoryID != "h_1" ||
		resp.History[0].SteeringMessages[0].AssistantSnapshot != "partial answer before guidance" ||
		resp.History[0].SteeringMessages[0].AcceptedAt == nil {
		t.Fatalf("expected accepted steering message in history, got %#v", resp.History[0].SteeringMessages)
	}
	if resp.History[0].PerformanceMetrics.ModelMS == nil || *resp.History[0].PerformanceMetrics.ModelMS != 500 ||
		resp.History[0].PerformanceMetrics.TokS == nil || *resp.History[0].PerformanceMetrics.TokS != 20 {
		t.Fatalf("expected restored performance metrics, got %#v", resp.History[0].PerformanceMetrics)
	}
}

func TestLoadConversationHistoryPageUsesDatabasePaging(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.ChatHistory{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now()
	histories := make([]orm.ChatHistory, 0, 55)
	for seq := 1; seq <= 55; seq++ {
		histories = append(histories, orm.ChatHistory{
			ID: "h_" + strconv.Itoa(seq), Seq: seq, ConversationID: "conv-page",
			RawContent: "question", Result: "answer",
			TimeMixin: orm.TimeMixin{CreateTime: now.Add(time.Duration(seq) * time.Second), UpdateTime: now},
		})
	}
	if err := db.Create(&histories).Error; err != nil {
		t.Fatalf("create histories: %v", err)
	}

	page, total, err := loadConversationHistoryPage(t.Context(), "conv-page", 10, 20)
	if err != nil {
		t.Fatalf("load page: %v", err)
	}
	if total != 55 || len(page) != 10 {
		t.Fatalf("total=%d page=%d, want 55/10", total, len(page))
	}
	if page[0].Seq != 35 || page[9].Seq != 26 {
		t.Fatalf("unexpected page bounds: first=%d last=%d", page[0].Seq, page[9].Seq)
	}

	if !db.Migrator().HasIndex(&orm.ChatHistory{}, "idx_chat_histories_conversation_seq") {
		t.Fatal("chat history pagination index was not created")
	}
}

func TestLoadConversationHistoryPageMergesGeneratingHistoryWithoutDuplicates(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.ChatHistory{}, &orm.Conversation{})
	stateStore, err := state.NewSQLiteStore(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatalf("open state store: %v", err)
	}
	t.Cleanup(func() { _ = stateStore.Close() })
	store.Init(db.DB, nil, stateStore)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now()
	for seq := 1; seq <= 4; seq++ {
		history := orm.ChatHistory{
			ID: "h_" + strconv.Itoa(seq), Seq: seq, ConversationID: "conv-live",
			RawContent: "question", Result: "answer",
			TimeMixin: orm.TimeMixin{CreateTime: now.Add(time.Duration(seq) * time.Second), UpdateTime: now},
		}
		if err := db.Create(&history).Error; err != nil {
			t.Fatalf("create history %d: %v", seq, err)
		}
	}
	if err := setChatInput(t.Context(), stateStore, "conv-live", "h_5", "generating", 5, nil); err != nil {
		t.Fatalf("set generating input: %v", err)
	}
	if err := setChatStatus(t.Context(), stateStore, "conv-live", "h_5", "generating", ""); err != nil {
		t.Fatalf("set generating status: %v", err)
	}
	if err := setChatInput(t.Context(), stateStore, "conv-live", "h_4", "persisted", 4, nil); err != nil {
		t.Fatalf("set duplicate input: %v", err)
	}
	if err := setChatStatus(t.Context(), stateStore, "conv-live", "h_4", "generating", ""); err != nil {
		t.Fatalf("set duplicate status: %v", err)
	}

	page, total, err := loadConversationHistoryPage(t.Context(), "conv-live", 3, 0)
	if err != nil {
		t.Fatalf("load first page: %v", err)
	}
	if total != 5 || len(page) != 3 {
		t.Fatalf("total=%d page=%d, want 5/3", total, len(page))
	}
	if page[0].ID != "h_5" || page[1].ID != "h_4" || page[2].ID != "h_3" {
		t.Fatalf("unexpected merged order: %#v", []string{page[0].ID, page[1].ID, page[2].ID})
	}

	page, total, err = loadConversationHistoryPage(t.Context(), "conv-live", 3, 3)
	if err != nil {
		t.Fatalf("load second page: %v", err)
	}
	if total != 5 || len(page) != 2 || page[0].ID != "h_2" || page[1].ID != "h_1" {
		t.Fatalf("unexpected second page: total=%d page=%#v", total, page)
	}
}

func TestBuildChatRequestBodyMergesInputURIsIntoFiles(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "sid", "what animal", nil, map[string]any{
		"input": []any{
			map[string]any{"input_type": "text", "text": "hello"},
			map[string]any{"input_type": "image", "uri": "/var/lib/lazymind/uploads/tmp/u1/a.png"},
			map[string]any{"input_type": "file", "uri": "/var/lib/lazymind/uploads/tmp/u1/b.pdf"},
		},
	}, nil, "", 1)

	files, ok := body["files"].(map[string][]string)
	if !ok {
		t.Fatalf("expected files to be map[string][]string, got %#v", body["files"])
	}
	currentFiles := files["1"]
	if len(currentFiles) != 2 {
		t.Fatalf("expected 2 file paths from input, got %#v", currentFiles)
	}
	if currentFiles[0] != "/var/lib/lazymind/uploads/tmp/u1/a.png" || currentFiles[1] != "/var/lib/lazymind/uploads/tmp/u1/b.pdf" {
		t.Fatalf("unexpected files order/content: %#v", currentFiles)
	}
}

func TestBuildChatRequestBodyFilesMergeDedupesAndSkipsHTTP(t *testing.T) {
	body := buildChatRequestBody(context.TODO(), nil, "conv-1", "sid", "q", nil, map[string]any{
		"files": []any{"/data/x.jpg"},
		"input": []any{
			map[string]any{"input_type": "image", "uri": "https://cdn.example.com/p.png"},
			map[string]any{"input_type": "image", "uri": "/data/x.jpg"},
			map[string]any{"input_type": "image", "uri": "/data/y.jpeg"},
		},
	}, nil, "", 1)

	files, ok := body["files"].(map[string][]string)
	if !ok {
		t.Fatalf("expected files to be map[string][]string, got %#v", body["files"])
	}
	currentFiles := files["1"]
	if len(currentFiles) != 2 {
		t.Fatalf("expected 2 paths (dedupe + skip https), got %#v", currentFiles)
	}
	if currentFiles[0] != "/data/x.jpg" || currentFiles[1] != "/data/y.jpeg" {
		t.Fatalf("unexpected files: %#v", currentFiles)
	}
}

func TestBuildLazyChatRequestMapsAllFields(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"query":      "injected context\n\nhello",
		"user_query": "hello",
		"session_id": "conv-1",
		"history": []any{
			map[string]any{"role": "user", "content": "q1"},
			map[string]any{"role": "assistant", "content": "a1"},
		},
		"filters": map[string]any{
			"kb_id":   []any{"ds_1"},
			"creator": []any{"u1"},
			"tags":    []any{"t1"},
		},
		"files":            map[string]any{"1": []any{"f1", "f2"}},
		"current_turn_seq": 7,
		"reasoning":        false,
		"databases":        []any{map[string]any{"name": "db1"}},
		"dataset":          "default",
		"local_fs_sources": []any{
			map[string]any{"source_id": "src-1"},
		},
		"workspace_context": map[string]any{
			"workspace_id": "workspace-1", "root": "/project", "directory_identity": "dir-1",
			"workspace_version": 2, "permission_mode": "always_ask", "permission_version": 3,
		},
		"disabled_tools": []any{"bing"},
		"available_skills": []any{
			"coding/git-workflow",
		},
		"searchable_skills": []any{
			"coding/git-workflow",
			"lab/extra",
		},
		"use_memory": true,
		"environment_context": map[string]any{
			"time": map[string]any{
				"now":      "2026-05-11T11:48:00.000Z",
				"timezone": "Asia/Shanghai",
			},
		},
		"user_id":         "user-1",
		"conversation_id": "conv-id-1",
		"mode":            "manual",
		"debug":           true,
		"priority":        9,
		"trace":           true,
		"llm_config": map[string]any{
			"llm": map[string]any{"source": "openai", "model": "gpt-4o"},
		},
		"ocr_config": map[string]any{
			"ocr_type": "mineru",
			"ocr_url":  "https://mineru.net/api/v4/",
		},
		"tool_config": map[string]any{
			"bing": "token-1",
		},
		"mcp_config": []any{
			map[string]any{
				"id":        "msp_1",
				"name":      "context7",
				"transport": "sse",
				"url":       "https://mcp.example.com/sse",
			},
		},
		"has_subagents":   true,
		"enable_workflow": true,
		"enable_subagent": false,
		"workflow_context": map[string]any{
			"session_id": "workflow-session-1",
		},
	})

	if req.Message.Query != "injected context\n\nhello" || req.Message.UserQuery != "hello" || req.Conversation.SessionID != "conv-1" {
		t.Fatalf("unexpected base fields: %#v", req)
	}
	if len(req.Message.History) != 2 || req.Message.History[0].Role != "user" || req.Message.History[1].Content != "a1" {
		t.Fatalf("unexpected history: %#v", req.Message.History)
	}
	if req.Retrieval.Filters == nil || len(req.Retrieval.Filters.DatasetIDs) != 1 || req.Retrieval.Filters.DatasetIDs[0] != "ds_1" {
		t.Fatalf("unexpected filters: %#v", req.Retrieval.Filters)
	}
	if len(req.Retrieval.Filters.Creators) != 1 || req.Retrieval.Filters.Creators[0] != "u1" {
		t.Fatalf("unexpected creators: %#v", req.Retrieval.Filters.Creators)
	}
	if len(req.Retrieval.Filters.Tags) != 1 || req.Retrieval.Filters.Tags[0] != "t1" {
		t.Fatalf("unexpected tags: %#v", req.Retrieval.Filters.Tags)
	}
	if len(req.Message.Files) != 1 || len(req.Message.Files["1"]) != 2 || req.Message.Files["1"][0] != "f1" || req.Message.Files["1"][1] != "f2" {
		t.Fatalf("unexpected files: %#v", req.Message.Files)
	}
	if req.Message.CurrentTurnSeq != 7 {
		t.Fatalf("unexpected current_turn_seq: %d", req.Message.CurrentTurnSeq)
	}
	if len(req.Retrieval.Databases) != 1 || req.Retrieval.Dataset != "default" {
		t.Fatalf("unexpected retrieval: %#v", req.Retrieval)
	}
	if req.WorkspaceContext == nil || req.WorkspaceContext.WorkspaceID != "workspace-1" || req.WorkspaceContext.Root != "/project" {
		t.Fatalf("unexpected workspace context: %#v", req.WorkspaceContext)
	}
	if req.Runtime.Reasoning {
		t.Fatalf("expected reasoning to be false")
	}
	if !req.Runtime.Debug || req.Runtime.Priority == nil || *req.Runtime.Priority != 9 || !req.Runtime.Trace {
		t.Fatalf("unexpected runtime flags: %#v", req.Runtime)
	}
	if len(req.Agent.DisabledTools) != 1 || req.Agent.DisabledTools[0] != "bing" {
		t.Fatalf("unexpected disabled_tools: %#v", req.Agent.DisabledTools)
	}
	if len(req.Agent.AvailableSkills) != 1 || req.Agent.AvailableSkills[0] != "coding/git-workflow" {
		t.Fatalf("unexpected available_skills: %#v", req.Agent.AvailableSkills)
	}
	if len(req.Agent.SearchableSkills) != 2 || req.Agent.SearchableSkills[1] != "lab/extra" {
		t.Fatalf("unexpected searchable_skills: %#v", req.Agent.SearchableSkills)
	}
	if !req.Agent.HasSubagents || req.Agent.EnableSubagent == nil || *req.Agent.EnableSubagent {
		t.Fatalf("unexpected agent flags: %#v", req.Agent)
	}
	if !req.Personalization.UseMemory {
		t.Fatalf("expected use_memory to be true")
	}
	timeContext, _ := req.Runtime.EnvironmentContext["time"].(map[string]any)
	if timeContext["now"] != "2026-05-11T11:48:00.000Z" || timeContext["timezone"] != "Asia/Shanghai" {
		t.Fatalf("unexpected environment_context: %#v", req.Runtime.EnvironmentContext)
	}
	if req.Conversation.UserID != "user-1" || req.Conversation.ConversationID != "conv-id-1" || req.Conversation.Mode != "manual" {
		t.Fatalf("unexpected conversation: %#v", req.Conversation)
	}
	if req.Runtime.LLMConfig == nil || req.Runtime.LLMConfig["llm"] == nil {
		t.Fatalf("expected llm_config to be forwarded, got %#v", req.Runtime.LLMConfig)
	}
	if req.Runtime.OCRConfig == nil || req.Runtime.OCRConfig["ocr_type"] != "mineru" {
		t.Fatalf("expected ocr_config to be forwarded, got %#v", req.Runtime.OCRConfig)
	}
	if req.Runtime.ToolConfig == nil || req.Runtime.ToolConfig["bing"] != "token-1" {
		t.Fatalf("expected tool_config to be forwarded, got %#v", req.Runtime.ToolConfig)
	}
	if len(req.Runtime.MCPConfig) != 1 {
		t.Fatalf("expected mcp_config to be forwarded, got %#v", req.Runtime.MCPConfig)
	}
	if req.Workflow.EnableWorkflow == nil || !*req.Workflow.EnableWorkflow || req.Workflow.WorkflowContext["session_id"] != "workflow-session-1" {
		t.Fatalf("unexpected workflow options: %#v", req.Workflow)
	}

	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	for _, key := range []string{"message", "conversation", "retrieval", "runtime", "personalization", "agent", "workflow"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("expected grouped key %q in payload: %s", key, payload)
		}
	}
	for _, key := range []string{"query", "history", "session_id", "filters", "llm_config", "workflow_context", "enable_thinking"} {
		if _, ok := raw[key]; ok {
			t.Fatalf("unexpected top-level key %q in payload: %s", key, payload)
		}
	}
}

func TestBuildLLMConfigFromSelectedModels(t *testing.T) {
	llmConfig := buildLLMConfig([]selectedRuntimeModel{
		{ModelType: "llm", ProviderName: "OpenAI", ModelName: "gpt-4o", BaseURL: "https://api.openai.com/v1/", APIKey: "sk-from-db"},
		{ModelType: "evo_llm", TechnicalModelType: "vlm", ProviderName: "OpenAI", ModelName: "gpt-4o-mini", BaseURL: "https://api.openai.com/v1/", APIKey: "sk-from-db"},
		{ModelType: "embed_main", ProviderName: "OpenAI", ModelName: "text-embedding-3-small", BaseURL: "https://api.openai.com/v1/", APIKey: "sk-from-db"},
		{ModelType: "reranker", ProviderName: "OpenAI", ModelName: "rerank-multilingual-v3.0", BaseURL: "https://api.openai.com/v1/", APIKey: "sk-from-db"},
	})

	chatCfg := llmConfig["llm"].(map[string]any)
	evoCfg := llmConfig["evo_llm"].(map[string]any)
	embedCfg := llmConfig["embed_main"].(map[string]any)
	rerankCfg := llmConfig["reranker"].(map[string]any)

	if chatCfg["source"] != "openai" || chatCfg["model"] != "gpt-4o" || chatCfg["api_key"] != "sk-from-db" {
		t.Fatalf("unexpected llm config: %#v", chatCfg)
	}
	if chatCfg["max_input_tokens"] != "128K" {
		t.Fatalf("llm max_input_tokens = %#v, want 128K fallback", chatCfg["max_input_tokens"])
	}
	if evoCfg["model"] != "gpt-4o-mini" {
		t.Fatalf("unexpected evo_llm config: %#v", evoCfg)
	}
	if embedCfg["model"] != "text-embedding-3-small" {
		t.Fatalf("unexpected embed_main config: %#v", embedCfg)
	}
	if rerankCfg["model"] != "rerank-multilingual-v3.0" {
		t.Fatalf("unexpected reranker config: %#v", rerankCfg)
	}
}

func TestBuildLazyChatRequestDefaultsReasoningTrue(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"query":      "hello",
		"session_id": "conv-1",
	})

	if !req.Runtime.Reasoning {
		t.Fatalf("expected reasoning default true")
	}
}

func TestShouldEmitStreamFrame(t *testing.T) {
	tests := []struct {
		name    string
		delta   string
		sources []any
		want    bool
	}{
		{name: "text chunk", delta: "answer", sources: nil, want: true},
		{name: "source-only chunk", delta: "", sources: []any{map[string]any{"index": 1}}, want: true},
		{name: "empty chunk", delta: "", sources: nil, want: false},
	}

	for _, tt := range tests {
		if got := shouldEmitStreamFrame(tt.delta, tt.sources); got != tt.want {
			t.Fatalf("%s: got %v want %v", tt.name, got, tt.want)
		}
	}
}

func TestFeedBackChatHistoryCancelsFeedback(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.ChatHistory{})
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	if err := db.Create(&orm.Conversation{ID: "conv-1"}).Error; err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if err := db.Create(&orm.ChatHistory{
		ID:             "h_1",
		Seq:            1,
		ConversationID: "conv-1",
		RawContent:     "question",
		Content:        "question",
		Result:         "answer",
		FeedBack:       2,
		Reason:         "not helpful",
		ExpectedAnswer: "better answer",
		TimeMixin:      orm.TimeMixin{CreateTime: now, UpdateTime: now},
	}).Error; err != nil {
		t.Fatalf("create history: %v", err)
	}

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/core/conversations:feedBackChatHistory",
		strings.NewReader(`{"history_id":"h_1","type":"FEED_BACK_TYPE_UNSPECIFIED"}`),
	)
	rec := httptest.NewRecorder()

	FeedBackChatHistory(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var history orm.ChatHistory
	if err := db.Where("id = ?", "h_1").First(&history).Error; err != nil {
		t.Fatalf("load history: %v", err)
	}
	if history.FeedBack != 0 {
		t.Fatalf("expected feedback to be cancelled, got %d", history.FeedBack)
	}
	if history.Reason != "" || history.ExpectedAnswer != "" {
		t.Fatalf("expected feedback detail to be cleared, got reason=%q expected_answer=%q", history.Reason, history.ExpectedAnswer)
	}
}

func TestFeedBackChatHistoryReplacesOnlyTargetFeedback(t *testing.T) {
	db, err := orm.Connect(orm.DriverSQLite, t.TempDir()+"/feedback-update.db")
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	if err := db.AutoMigrate(&orm.Conversation{}, &orm.ChatHistory{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	if err := db.Create(&orm.Conversation{ID: "conv-1"}).Error; err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for _, history := range []orm.ChatHistory{
		{
			ID: "h_1", Seq: 1, ConversationID: "conv-1", RawContent: "question", Content: "question", Result: "answer",
			FeedBack: 2, Reason: "old reason", ExpectedAnswer: "old expected answer",
			TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
		},
		{
			ID: "h_2", Seq: 1, ConversationID: "conv-1", RawContent: "question", Content: "question", Result: "another answer",
			FeedBack: 1, TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
		},
	} {
		if err := db.Create(&history).Error; err != nil {
			t.Fatalf("create history: %v", err)
		}
	}

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/core/conversations:feedBackChatHistory",
		strings.NewReader(`{"history_id":"h_1","type":"FEED_BACK_TYPE_UNLIKE","reason":"new reason","expected_answer":"new expected answer"}`),
	)
	rec := httptest.NewRecorder()
	FeedBackChatHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var target, sibling orm.ChatHistory
	if err := db.Where("id = ?", "h_1").First(&target).Error; err != nil {
		t.Fatalf("load target: %v", err)
	}
	if target.FeedBack != 2 || target.Reason != "new reason" || target.ExpectedAnswer != "new expected answer" {
		t.Fatalf("target feedback was not replaced: %#v", target)
	}
	if err := db.Where("id = ?", "h_2").First(&sibling).Error; err != nil {
		t.Fatalf("load sibling: %v", err)
	}
	if sibling.FeedBack != 1 {
		t.Fatalf("sibling feedback was unexpectedly reset: %#v", sibling)
	}
}

func TestWorkflowModeFromReqBody(t *testing.T) {
	tests := []struct {
		name string
		body map[string]any
		want string
	}{
		{
			name: "workflow_context auto wins",
			body: map[string]any{
				"workflow_context": map[string]any{"workflow_mode": "auto"},
				"agentic_config":   map[string]any{"workflow_mode": "dynamic"},
			},
			want: "auto",
		},
		{
			name: "agentic_config fallback",
			body: map[string]any{
				"agentic_config": map[string]any{"workflow_mode": "auto"},
			},
			want: "auto",
		},
		{
			name: "missing defaults to dynamic",
			body: map[string]any{},
			want: "dynamic",
		},
		{
			name: "invalid value defaults to dynamic",
			body: map[string]any{
				"workflow_context": map[string]any{"workflow_mode": "invalid"},
			},
			want: "dynamic",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := workflowModeFromReqBody(tc.body); got != tc.want {
				t.Fatalf("workflowModeFromReqBody() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveWorkflowModeWithFallback(t *testing.T) {
	raw := map[string]any{"workflow_mode": "auto"}
	reqBody := map[string]any{
		"agentic_config": map[string]any{"workflow_mode": "dynamic"},
	}
	if got := resolveWorkflowModeWithFallback(raw, reqBody); got != "auto" {
		t.Fatalf("expected raw body to win, got %q", got)
	}
	if got := resolveWorkflowModeWithFallback(map[string]any{}, reqBody); got != "dynamic" {
		t.Fatalf("expected agentic_config fallback, got %q", got)
	}
}

func TestUserExplicitlyRequestedWorkflowRetry(t *testing.T) {
	for _, query := range []string{"重试", "帮我重试这个失败步骤", "retry the failed step", "try again", "请重新执行步骤 Enhance Image", "Please re-run step Enhance Image"} {
		if !userExplicitlyRequestedWorkflowRetry(query) {
			t.Errorf("expected explicit retry for %q", query)
		}
	}
	for _, query := range []string{"继续", "不要重试", "do not retry", "分析为什么重试失败", "说明按钮“请重新执行步骤 Enhance Image”的含义", "不要执行 Please re-run step Enhance Image"} {
		if userExplicitlyRequestedWorkflowRetry(query) {
			t.Errorf("unexpected retry authorization for %q", query)
		}
	}
}

func TestDirectoryFeatureControlOverridesClientAndReachesChat(t *testing.T) {
	db := newChatExecutionTestDB(t)
	for _, enabled := range []bool{true, false, true} {
		if err := db.Exec("DELETE FROM user_ui_preferences WHERE user_id=?", "directory-user").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&orm.UserUIPreferences{}).Create(map[string]any{"user_id": "directory-user", "document_directories_enabled": enabled, "document_directories_generation": int64(3), "created_at": time.Now().UTC(), "updated_at": time.Now().UTC()}).Error; err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"document_directories_enabled": !enabled}
		if err := applyChatFeatureControls(context.Background(), db.DB, "directory-user", body); err != nil {
			t.Fatal(err)
		}
		req := buildLazyChatRequest(body)
		if req.Agent.DocumentDirectoriesGeneration != 3 || req.Agent.DocumentDirectoriesEnabled == nil || *req.Agent.DocumentDirectoriesEnabled != enabled {
			t.Fatalf("wrong directory control: %+v", req.Agent)
		}
	}
}

func TestPaperAssistantLoadsOnlyTheVisibleConversationAndPaper(t *testing.T) {
	raw := map[string]any{
		"surface": "knowledge_document_preview", "thinking_depth": "low",
		"document_context": map[string]any{"dataset_id": "kb", "document_id": "paper", "paper_assistant": true},
		"use_memory":       true, "workspace_id": "unrelated", "environment_context": map[string]any{"host": "unrelated"},
	}
	history := []orm.ChatHistory{{RawContent: "What changes?", Result: "The authors adapt the encoder.", Seq: 1}}
	body := buildChatRequestBody(context.Background(), nil, "c", "s", "Why?", history, raw, nil, "u", 2)
	if body["query"] != "Why?" || body["use_memory"] != false || !isPaperAssistantTurn(body) {
		t.Fatalf("paper request = %#v", body)
	}
	for _, key := range []string{"environment_context", "workspace_id", "tool_config", "intent_context", "model_context", "available_skills", "files", "workflow_catalog"} {
		if _, ok := body[key]; ok {
			t.Fatalf("unexpected %s in paper request", key)
		}
	}
	messages := body["history"].([]map[string]any)
	if len(messages) != 2 || messages[1]["content"] != history[0].Result {
		t.Fatalf("history = %#v", messages)
	}
}

func TestRegeneratingPaperAnswerUsesOriginalPassage(t *testing.T) {
	document := map[string]any{"document_id": "p", "dataset_id": "d", "selected_text": "different text", "expand_paper_context": true}
	turn := orm.ChatHistory{Ext: json.RawMessage(`{"document_context":{"document_id":"p","dataset_id":"d","page":3,"selected_text":"original quote"}}`)}
	restorePaperSelectionForRegeneration(document, chatPersistTarget{IsRegeneration: true, Existing: &turn})
	if document["selected_text"] != "original quote" || document["page"] != float64(3) || document["expand_paper_context"] != nil {
		t.Fatalf("restored = %#v", document)
	}
}

func TestRestoreReaderExplainerTurn(t *testing.T) {
	saved := &orm.ChatHistory{Ext: json.RawMessage(`{"document_context":{"document_id":"doc","dataset_id":"ds","technical_explainer":"harness_draft","include_current_paper":true,"duration_minutes":15,"selected_text":"from-old-selection"}}`)}
	conv := &orm.Conversation{SourceType: "pdf_preview", SourceDocumentID: "doc", SourceDatasetID: "ds"}
	for _, tc := range []struct {
		name    string
		history *orm.ChatHistory
		regen   bool
		doc     string
		want    string
	}{
		{"same paper retry", saved, true, "doc", "harness_draft"},
		{"different paper", saved, true, "another", ""},
		{"ordinary last turn", &orm.ChatHistory{Ext: json.RawMessage(`{}`)}, true, "doc", ""},
		{"later chat", saved, false, "doc", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := map[string]any{"document_id": tc.doc, "dataset_id": "ds"}
			raw := map[string]any{"surface": "knowledge_document_preview", "document_context": current}
			restoreReaderExplainerTurn(raw, chatPersistTarget{Existing: tc.history, IsRegeneration: tc.regen}, conv)
			current = raw["document_context"].(map[string]any)
			got, _ := current["technical_explainer"].(string)
			if got != tc.want || current["selected_text"] != nil || (got != "" && current["duration_minutes"] != 15) {
				t.Fatalf("wrong restored document scope: %#v", current)
			}
		})
	}
}

func TestTopicOnlyRegenerationDoesNotAttachCurrentPaper(t *testing.T) {
	history := &orm.ChatHistory{Ext: json.RawMessage(`{"document_context":{"technical_explainer":"harness","duration_minutes":15}}`)}
	raw := map[string]any{"surface": "knowledge_document_preview", "document_context": map[string]any{
		"document_id": "doc", "dataset_id": "ds", "file_name": "irrelevant paper", "selected_text": "ignore me"}}
	restoreReaderExplainerTurn(raw, chatPersistTarget{Existing: history, IsRegeneration: true},
		&orm.Conversation{SourceType: "pdf_preview", SourceDocumentID: "doc", SourceDatasetID: "ds"})
	current := raw["document_context"].(map[string]any)
	if current["technical_explainer"] != "harness" || current["include_current_paper"] != false || len(current) != 3 {
		t.Fatalf("topic-only turn inherited paper context: %#v", current)
	}
}

func TestHistoryProjectsOnlyExplainerOptions(t *testing.T) {
	h := orm.ChatHistory{Ext: json.RawMessage(`{"document_context":{"technical_explainer":"harness","include_current_paper":true,"duration_minutes":8,"document_id":"hidden","selected_text":"private","approved_script":"private notes"}}`)}
	scope, ok := chatHistoryToResponseItem(h)["document_context"].(map[string]any)
	if !ok || len(scope) != 3 || scope["technical_explainer"] != "harness" || scope["include_current_paper"] != true || scope["duration_minutes"] != 8 {
		t.Fatalf("incorrect visible explainer context: %#v", scope)
	}
}

func TestApprovedReaderScriptRestoredOnlyFromPersistedTurn(t *testing.T) {
	raw := map[string]any{"surface": "knowledge_document_preview", "document_context": map[string]any{
		"approved_script": "replacement", "selected_text": "unrelated"}}
	h := &orm.ChatHistory{Ext: json.RawMessage(`{"document_context":{"technical_explainer":"harness_draft","approved_script":"## Approved\nExact notes."}}`)}
	restoreReaderExplainerTurn(raw, chatPersistTarget{Existing: h, IsRegeneration: true}, &orm.Conversation{SourceType: "pdf_preview"})
	current := raw["document_context"].(map[string]any)
	if current["approved_script"] != "## Approved\nExact notes." || current["selected_text"] != nil {
		t.Fatalf("incorrect approved script on regeneration: %#v", current)
	}
}

func TestV2BriefDefaultPersistenceAndRegeneration(t *testing.T) {
	const defaultLevel = "该专业大学本科已毕业水平"
	for _, tc := range []struct{ name, audience, level string }{
		{"missing audience", "", defaultLevel},
		{"null audience", `,"audience":null`, defaultLevel},
		{"missing knowledge level", `,"audience":{"background":"physics"}`, defaultLevel},
		{"null knowledge level", `,"audience":{"knowledge_level":null}`, defaultLevel},
		{"whitespace knowledge level", `,"audience":{"knowledge_level":" \t　"}`, defaultLevel},
		{"explicit knowledge level", `,"audience":{"knowledge_level":"无相关基础"}`, "无相关基础"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw map[string]any
			err := json.Unmarshal([]byte(`{"surface":"knowledge_document_preview","document_context":{"technical_explainer":"harness_v2","duration_minutes":9,"include_current_paper":false,"explainer_brief":{"topic":"cache","sources":[{"id":"s1","title":"design","text":"source body"}]`+tc.audience+`}}}`), &raw)
			if err != nil {
				t.Fatal(err)
			}
			normalizeReaderExplainerBrief(raw)
			saved := orm.ChatHistory{Ext: buildChatHistoryExt(raw, "Generate")}
			if !strings.Contains(string(saved.Ext), tc.level) {
				t.Fatalf("knowledge level missing from stored request: %s", saved.Ext)
			}
			current := map[string]any{"surface": "knowledge_document_preview", "document_context": map[string]any{"explainer_brief": "forged", "explainer_revision": "forged", "selected_text": "unrelated"}}
			restoreReaderExplainerTurn(current, chatPersistTarget{IsRegeneration: true, Existing: &saved}, &orm.Conversation{SourceType: "pdf_preview"})
			got := current["document_context"].(map[string]any)
			brief := got["explainer_brief"].(map[string]any)
			audience := brief["audience"].(map[string]any)
			if got["technical_explainer"] != "harness_v2" || got["explainer_revision"] != nil || got["selected_text"] != nil || brief["topic"] != "cache" || audience["knowledge_level"] != tc.level || brief["sources"].([]any)[0].(map[string]any)["text"] != "source body" {
				t.Fatalf("wrong restored context: %+v", got)
			}
			projected := chatHistoryToResponseItem(saved)["document_context"].(map[string]any)
			if projected["technical_explainer"] != "harness_v2" || projected["explainer_brief"] != nil {
				t.Fatalf("unexpected history projection: %+v", projected)
			}
		})
	}
}

func TestV2RevisionOnlyReplaysOriginalTarget(t *testing.T) {
	history := orm.ChatHistory{Ext: json.RawMessage(`{"document_context":{"technical_explainer":"harness_v2","include_current_paper":false,"explainer_revision":{"run_id":"run-1","slide_id":"s03","instruction":"clarify the example"}}}`)}
	raw := map[string]any{"surface": "knowledge_document_preview", "document_context": map[string]any{"explainer_revision": map[string]any{"slide_id": "wrong"}}}
	restoreReaderExplainerTurn(raw, chatPersistTarget{IsRegeneration: true, Existing: &history}, &orm.Conversation{SourceType: "pdf_preview"})
	normalizeReaderExplainerBrief(raw)
	ctx := raw["document_context"].(map[string]any)
	revision := ctx["explainer_revision"].(map[string]any)
	if ctx["explainer_brief"] != nil || revision["run_id"] != "run-1" || revision["slide_id"] != "s03" || revision["instruction"] != "clarify the example" {
		t.Fatalf("wrong revision replay: %+v", ctx)
	}
}

func TestV2ResumeReplaysStoredRunOnly(t *testing.T) {
	const id = "0d5c2bda221f4907b957dab920449832"
	original := map[string]any{"document_context": map[string]any{"technical_explainer": "harness_v2", "explainer_resume_run_id": id, "include_current_paper": false}}
	saved := orm.ChatHistory{Ext: buildChatHistoryExt(original, "Resume run")}
	current := map[string]any{"surface": "knowledge_document_preview", "document_context": map[string]any{"explainer_revision": "forged", "explainer_resume_run_id": "wrong", "explainer_brief": "wrong"}}
	restoreReaderExplainerTurn(current, chatPersistTarget{IsRegeneration: true, Existing: &saved}, &orm.Conversation{SourceType: "pdf_preview"})
	scope := current["document_context"].(map[string]any)
	if scope["explainer_resume_run_id"] != id || scope["explainer_brief"] != nil || scope["explainer_revision"] != nil {
		t.Fatalf("wrong restored run: %+v", scope)
	}
}

func TestPaperAssistantDefersToExplicitExplainers(t *testing.T) {
	for _, tc := range []struct {
		route, profile string
		paper          bool
	}{
		{"", "", true},
		{"harness", "", false},
		{"harness_draft", "", false},
		{"harness_v2", "", false},
		{"", knowledgeExplainerProfile, false},
	} {
		request := map[string]any{
			"surface": "knowledge_document_preview", "agent_profile": tc.profile,
			"document_context": map[string]any{
				"paper_assistant": true, "technical_explainer": tc.route,
				"document_id": "paper", "dataset_id": "dataset",
			},
		}
		if got := isPaperAssistantTurn(request); got != tc.paper {
			t.Errorf("route %q, profile %q: paper assistant = %v, want %v", tc.route, tc.profile, got, tc.paper)
		}
	}
}
