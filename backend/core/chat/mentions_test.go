package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow"
)

func TestParseChatMentionsDeduplicatesByTypeAndResource(t *testing.T) {
	raw := map[string]any{"mentions": []any{
		map[string]any{"mention_id": "m1", "type": "tool", "resource_id": "search", "display_name": "Search"},
		map[string]any{"mention_id": "m2", "type": "tool", "resource_id": "search", "display_name": "Search"},
		map[string]any{"mention_id": "m3", "type": "skill", "resource_id": "search", "display_name": "Search skill"},
	}}
	mentions, err := parseChatMentions(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(mentions) != 2 {
		t.Fatalf("len(mentions) = %d, want 2", len(mentions))
	}
}

func TestParseChatMentionsAcceptsWorkflow(t *testing.T) {
	raw := map[string]any{"mentions": []any{
		map[string]any{"mention_id": "m1", "type": "workflow", "resource_id": "builtin:test-workflow", "display_name": "Smoke Test"},
	}}
	mentions, err := parseChatMentions(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(mentions) != 1 || mentions[0].Type != "workflow" {
		t.Fatalf("mentions=%#v", mentions)
	}
}

func TestApplyChatMentionsRejectsRemovedPluginWireType(t *testing.T) {
	raw := map[string]any{"mentions": []any{
		map[string]any{"mention_id": "m1", "type": "plugin", "resource_id": "builtin:test-workflow", "display_name": "Smoke Test"},
	}}
	db := orm.MigrateTestDB(t)
	_, _, err := applyChatMentions(
		context.Background(), db.DB, raw, "user-1", "conversation-1", "session-1", "run", nil,
	)
	if err == nil || !strings.Contains(err.Error(), "unsupported mention type") {
		t.Fatalf("expected removed wire type to fail, got %v", err)
	}
}

func TestApplyChatMentionsIgnoresKnowledgeBaseWhenRAGIsInactive(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "0")
	raw := map[string]any{"mentions": []any{
		map[string]any{"mention_id": "m1", "type": "knowledge_base", "resource_id": "missing-kb", "display_name": "Missing"},
	}}
	db := orm.MigrateTestDB(t)
	_, resolved, err := applyChatMentions(
		context.Background(), db.DB, raw, "user-1", "conversation-1", "session-1", "ask", nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.KnowledgeBaseIDs) != 0 || len(resolved.ResourceMentions) != 0 {
		t.Fatalf("resolved = %#v, want no knowledge-base resources", resolved)
	}
}

func TestApplyChatMentionsResolvesWorkflowWireType(t *testing.T) {
	raw := map[string]any{"mentions": []any{
		map[string]any{"mention_id": "m1", "type": "workflow", "resource_id": "builtin:test-workflow", "display_name": "Workflow Runtime End-to-End Self-Test"},
	}}
	db := orm.MigrateTestDB(t, &orm.WorkflowResource{})
	now := time.Now().UTC()
	if err := db.Create(&orm.WorkflowResource{
		ID: "builtin-test-workflow", WorkflowRef: "builtin:test-workflow", WorkflowID: "test-workflow",
		OwnerScope: "builtin", SourceType: "builtin", RelativeRoot: "workflows/builtin/test-workflow",
		Name: "Workflow Runtime End-to-End Self-Test", Status: "active", CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	_, resolved, err := applyChatMentions(
		context.Background(), db.DB, raw, "user-1", "conversation-1", "session-1",
		"帮我执行一下 Workflow Runtime End-to-End Self-Test", nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.WorkflowRefs) != 1 || resolved.WorkflowRefs[0] != "builtin:test-workflow" {
		t.Fatalf("workflow refs=%#v", resolved.WorkflowRefs)
	}
	if len(resolved.ResourceMentions) != 1 || resolved.ResourceMentions[0]["resource_type"] != "workflow" {
		t.Fatalf("resource mentions=%#v", resolved.ResourceMentions)
	}
}

func TestApplyChatMentionsRejectsWorkflowWhenWorkflowControlIsPaused(t *testing.T) {
	raw := map[string]any{"mentions": []any{
		map[string]any{"mention_id": "m1", "type": "workflow", "resource_id": "builtin:paused-workflow", "display_name": "Paused Workflow"},
	}}
	db := orm.MigrateTestDB(t, &orm.WorkflowResource{}, &orm.UserUIPreferences{})
	now := time.Now().UTC()
	if err := db.Model(&orm.UserUIPreferences{}).Create(map[string]any{"user_id": "user-1", "task_center_enabled": true, "skills_enabled": true, "workflows_enabled": false, "mcp_enabled": true, "created_at": now, "updated_at": now}).Error; err != nil {
		t.Fatal(err)
	}
	_, _, err := applyChatMentions(context.Background(), db.DB, raw, "user-1", "conversation-1", "session-1", "执行 Paused Workflow", nil)
	if err == nil || !strings.Contains(err.Error(), "workflows are paused") {
		t.Fatalf("expected paused master switch error, got %v", err)
	}
}

func TestMergeMentionedWorkflowsAllowsManualAndRejectsPaused(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.UserWorkflowSetting{}, &orm.WorkflowResource{}, &orm.WorkflowRevision{})
	resource := orm.WorkflowResource{
		ID: "image-resource", WorkflowRef: "builtin:image-workflow", WorkflowID: "image-workflow",
		OwnerScope: "builtin", SourceType: "builtin", Name: "Images", Status: "active",
		HeadRevisionID: "image-revision", Description: "Image generation", WhenToUse: "Generate images, then acknowledge briefly",
	}
	if err := db.Create(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowRevision{ID: "image-revision", CompiledGraph: json.RawMessage(`{}`)}).Error; err != nil {
		t.Fatal(err)
	}
	setting := orm.UserWorkflowSetting{
		UserID: "user-1", WorkflowRef: "builtin:image-workflow", Enabled: true,
		CallMode: workflow.WorkflowCallModeManual, UpdatedAt: time.Now().UTC(),
	}
	if err := db.Create(&setting).Error; err != nil {
		t.Fatal(err)
	}
	selected, builtins, err := mergeMentionedWorkflows(
		context.Background(), db.DB, "user-1", []string{"builtin:image-workflow"}, nil,
	)
	if err != nil || len(selected) != 1 || len(builtins) != 1 || builtins[0] != "image-workflow" {
		t.Fatalf("manual mention selected=%#v builtins=%#v err=%v", selected, builtins, err)
	}
	activation := buildWorkflowActivation(selected[0], resource.WorkflowRef)
	if selected[0]["revision_id"] != resource.HeadRevisionID ||
		!strings.Contains(activation["tool_description"].(string), resource.WhenToUse) ||
		!strings.Contains(activation["tool_description"].(string), resource.Description) {
		t.Fatalf("manual builtin lost revision or instructions: %#v", activation)
	}
	if err := db.Model(&orm.UserWorkflowSetting{}).
		Where("user_id=? AND plugin_ref=?", "user-1", "builtin:image-workflow"). // workflow-naming: persistence
		Updates(map[string]any{"enabled": false, "call_mode": workflow.WorkflowCallModeDisabled}).Error; err != nil {
		t.Fatal(err)
	}
	_, _, err = mergeMentionedWorkflows(
		context.Background(), db.DB, "user-1", []string{"builtin:image-workflow"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "workflow is paused") {
		t.Fatalf("paused workflow mention error = %v", err)
	}
}

func TestApplyWorkflowContextCallModeClearsPausedSession(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.UserWorkflowSetting{}, &orm.WorkflowSession{})
	if err := db.Create(&orm.WorkflowSession{ID: "session-1", ConversationID: "chat", WorkflowRef: "builtin:image-workflow", CreateUserID: "user-1", Status: "active"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.UserWorkflowSetting{
		UserID: "user-1", WorkflowRef: "builtin:image-workflow", Enabled: false,
		CallMode: workflow.WorkflowCallModeDisabled, UpdatedAt: time.Now().UTC(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	reqBody := map[string]any{"workflow_context": map[string]any{
		"session_id": "session-1", "workflow_id": "image-workflow",
		"workflow_ref": "builtin:image-workflow", "current_step": "generate",
		"workflow_mode": "dynamic", "workflow_preflight": map[string]any{"status": "ready"},
	}}
	reqBody["enable_workflow"] = true
	if _, err := bindWorkflowSessionContext(t.Context(), db.DB, "user-1", "chat", "hello", nil, reqBody, resolvedChatMentions{}, nil); err != nil {
		t.Fatal(err)
	}
	contextValue := reqBody["workflow_context"].(map[string]any)
	if contextValue["session_id"] != nil || contextValue["workflow_ref"] != nil || contextValue["current_step"] != nil {
		t.Fatalf("paused workflow context still active: %#v", contextValue)
	}
	if contextValue["workflow_mode"] != "dynamic" || contextValue["workflow_preflight"] == nil {
		t.Fatalf("non-runtime workflow context was not preserved: %#v", contextValue)
	}
}

func TestConversationWorkflowBindingSurvivesFollowUpAndClearsAtSessionEnd(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.WorkflowSession{})
	now := time.Now().UTC()
	if err := db.Create(&orm.Conversation{ID: "conversation-1", Ext: json.RawMessage(`{"keep":"value"}`),
		BaseModel: orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now}}).Error; err != nil {
		t.Fatal(err)
	}

	refs, err := resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1",
		[]string{"builtin:image-workflow"}, nil, true, true)
	if err != nil || len(refs) != 1 || refs[0] != "builtin:image-workflow" {
		t.Fatalf("initial binding refs=%v err=%v", refs, err)
	}
	refs, err = resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1",
		nil, nil, true, true)
	if err != nil || len(refs) != 1 || refs[0] != "builtin:image-workflow" {
		t.Fatalf("follow-up binding refs=%v err=%v", refs, err)
	}

	if err := db.Create(&orm.WorkflowSession{ID: "session-1", ConversationID: "conversation-1",
		WorkflowID: "image-workflow", WorkflowRef: "builtin:image-workflow", Status: "completed",
		CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	refs, err = resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1",
		nil, nil, true, true)
	if err != nil || len(refs) != 0 {
		t.Fatalf("terminal session must clear binding refs=%v err=%v", refs, err)
	}
	var conversation orm.Conversation
	if err := db.First(&conversation, "id = ?", "conversation-1").Error; err != nil {
		t.Fatal(err)
	}
	if string(conversation.Ext) != `{"keep":"value"}` {
		t.Fatalf("unrelated conversation ext was not preserved: %s", conversation.Ext)
	}
}

func TestWorkflowMentionRequiresEnabledConversation(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.WorkflowSession{})
	now := time.Now().UTC()
	if err := db.Create(&orm.Conversation{ID: "conversation-1",
		BaseModel: orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now}}).Error; err != nil {
		t.Fatal(err)
	}

	for _, conversationID := range []string{"", "conversation-1"} {
		refs, err := resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", conversationID,
			[]string{"builtin:test-workflow"}, nil, false, true)
		if !errors.Is(err, errConversationWorkflowsDisabled) || len(refs) != 0 {
			t.Fatalf("disabled selection refs=%v err=%v", refs, err)
		}
	}
	bound, err := readConversationWorkflowBinding(context.Background(), db.DB, "conversation-1")
	if err != nil || bound != "" {
		t.Fatalf("disabled selection persisted binding=%q err=%v", bound, err)
	}

	refs, err := resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1",
		[]string{"builtin:test-workflow"}, nil, true, true)
	if err != nil || len(refs) != 1 {
		t.Fatalf("enabled selection refs=%v err=%v", refs, err)
	}
	refs, err = resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1", nil, nil, false, true)
	if err != nil || len(refs) != 0 {
		t.Fatalf("disabled follow-up restored binding refs=%v err=%v", refs, err)
	}
	refs, err = resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1", nil, nil, true, true)
	if err != nil || len(refs) != 1 {
		t.Fatalf("enabled follow-up lost binding refs=%v err=%v", refs, err)
	}
}

func TestWorkflowSelectionDoesNotOverrideDisabledConversation(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.UserUIPreferences{}, &orm.UserWorkflowSetting{})
	body := map[string]any{"enable_workflow": false}
	err := applyWorkflowSelection(context.Background(), db.DB, "user-1", body, []string{"builtin:test-workflow"}, nil)
	if !errors.Is(err, errConversationWorkflowsDisabled) {
		t.Fatalf("selection error=%v", err)
	}
	if body["enable_workflow"] != false || body["allowed_workflow_refs"] != nil || body["workflow_activations"] != nil {
		t.Fatalf("disabled conversation was enabled: %#v", body)
	}
}

func TestConversationWorkflowBindingExplicitCancellationClearsSelection(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.WorkflowSession{})
	now := time.Now().UTC()
	if err := db.Create(&orm.Conversation{ID: "conversation-1",
		BaseModel: orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now}}).Error; err != nil {
		t.Fatal(err)
	}
	if err := writeConversationWorkflowBinding(context.Background(), db.DB, "conversation-1",
		"builtin:image-workflow"); err != nil {
		t.Fatal(err)
	}
	refs, err := resolveConversationWorkflowBinding(context.Background(), db.DB, "user-1", "conversation-1",
		nil, []string{"builtin:image-workflow"}, true, true)
	if err != nil || len(refs) != 0 {
		t.Fatalf("explicit cancellation refs=%v err=%v", refs, err)
	}
}

func TestApplyMentionedToolsOnlyEnablesMentionedNames(t *testing.T) {
	got := applyMentionedTools([]string{"search", "python", "browser"}, []string{"python"})
	want := []string{"search", "browser"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("applyMentionedTools() = %#v, want %#v", got, want)
	}
}

func TestMentionIsDeniedUsesOnlyTheMentionsLocalClause(t *testing.T) {
	query := "不要使用 paper-search，可以使用 web-search"
	denied := chatMention{Type: "tool", ResourceID: "paper-search", DisplayName: "paper-search"}
	allowed := chatMention{Type: "tool", ResourceID: "web-search", DisplayName: "web-search"}
	if !mentionIsDenied(query, denied) {
		t.Fatal("paper-search should be denied")
	}
	if mentionIsDenied(query, allowed) {
		t.Fatal("the earlier denial must not leak into web-search")
	}
}

func TestMentionIsDeniedHandlesConjunctionsAndCommonDenialWords(t *testing.T) {
	tests := []struct {
		query  string
		name   string
		denied bool
	}{
		{"别用 paper-search", "paper-search", true},
		{"我不想使用 paper-search", "paper-search", true},
		{"不能调用 paper-search", "paper-search", true},
		{"忽略 paper-search", "paper-search", true},
		{"do not use paper-search", "paper-search", true},
		{"不要用 paper-search 但可以用 web-search", "web-search", false},
		{"不要用 paper-search 但请使用 web-search", "web-search", false},
	}
	for _, test := range tests {
		mention := chatMention{Type: "workflow", ResourceID: test.name, DisplayName: test.name}
		if got := mentionIsDenied(test.query, mention); got != test.denied {
			t.Errorf("mentionIsDenied(%q, %q) = %v, want %v", test.query, test.name, got, test.denied)
		}
	}
}

func TestRetiredDirectoryMentionDoesNotBindChatResources(t *testing.T) {
	db := orm.MigrateTestDB(t)
	raw := map[string]any{"mentions": []any{
		map[string]any{"type": "document_directory", "resource_id": "old-directory", "display_name": "Old directory"},
	}}
	query, resolved, err := applyChatMentions(context.Background(), db.DB, raw, "user-1", "conversation-1", "session-1", "question", nil)
	if err != nil || query != "question" || len(resolved.ResourceMentions) != 0 {
		t.Fatalf("retired reference should not bind resources: query=%q, resolved=%#v, err=%v", query, resolved, err)
	}
}

func TestApplyExplicitResourceBindingsIncludesOnlyCurrentMentions(t *testing.T) {
	body := map[string]any{}
	applyExplicitResourceBindings(body, resolvedChatMentions{
		SkillNames:       []string{"video/ai-production"},
		KnowledgeBaseIDs: []string{"kb-video"},
		WorkflowRefs:     []string{"video/workflow"},
		ResourceMentions: []map[string]string{{
			"resource_type": "knowledge_base", "resource_ref": "kb-video",
			"display_name": "视频资料库",
		}},
	})
	bindings, ok := body["explicit_resource_bindings"].(map[string]any)
	if !ok {
		t.Fatalf("explicit_resource_bindings = %#v", body["explicit_resource_bindings"])
	}
	if got := bindings["skill_names"].([]string); len(got) != 1 || got[0] != "video/ai-production" {
		t.Fatalf("skill_names = %#v", got)
	}
	if got := bindings["knowledge_base_ids"].([]string); len(got) != 1 || got[0] != "kb-video" {
		t.Fatalf("knowledge_base_ids = %#v", got)
	}
	if got := bindings["workflow_refs"].([]string); len(got) != 1 || got[0] != "video/workflow" {
		t.Fatalf("workflow_refs = %#v", got)
	}
	if got := bindings["mentions"].([]map[string]string); len(got) != 1 || got[0]["display_name"] != "视频资料库" {
		t.Fatalf("mentions = %#v", got)
	}
}

func TestRestoreWorkflowClarificationKnowledgeBaseMentions(t *testing.T) {
	workflowMention := map[string]any{
		"mention_id": "workflow-1", "type": "workflow",
		"resource_id": "builtin:ppt-workflow", "display_name": "AI PPT Planner",
	}
	knowledgeBaseMention := map[string]any{
		"mention_id": "kb-1", "type": "knowledge_base",
		"resource_id": "kb-aaa", "display_name": "aaa", "start": 15, "end": 18,
	}
	currentKnowledgeBaseMention := map[string]any{
		"mention_id": "kb-current", "type": "knowledge_base",
		"resource_id": "kb-aaa", "display_name": "aaa",
	}
	replacementKnowledgeBaseMention := map[string]any{
		"mention_id": "kb-replacement", "type": "knowledge_base",
		"resource_id": "kb-replacement", "display_name": "replacement",
	}
	toolMention := map[string]any{
		"mention_id": "tool-1", "type": "tool",
		"resource_id": "search", "display_name": "Search",
	}
	history := func(mentions ...map[string]any) orm.ChatHistory {
		values := make([]any, 0, len(mentions))
		for _, mention := range mentions {
			values = append(values, mention)
		}
		ext, err := json.Marshal(map[string]any{
			"mentions":     values,
			"ask_pending":  map[string]any{"ask_id": "startup-ask", "questions": []any{}},
			"ask_answered": false,
		})
		if err != nil {
			t.Fatal(err)
		}
		return orm.ChatHistory{Ext: ext}
	}

	tests := []struct {
		name      string
		raw       map[string]any
		histories []orm.ChatHistory
		wantTypes []string
		wantIDs   []string
	}{
		{
			name: "restores knowledge base for matching workflow startup ask",
			raw: map[string]any{"ask_answers_structured": map[string]any{
				"ask_id": "startup-ask", "questions": []any{},
			}},
			histories: []orm.ChatHistory{history(workflowMention, knowledgeBaseMention)},
			wantTypes: []string{"knowledge_base"}, wantIDs: []string{"kb-aaa"},
		},
		{
			name: "does not restore for a different ask",
			raw: map[string]any{"ask_answers_structured": map[string]any{
				"ask_id": "different-ask", "questions": []any{},
			}},
			histories: []orm.ChatHistory{history(workflowMention, knowledgeBaseMention)},
		},
		{
			name: "does not restore without an explicit workflow mention",
			raw: map[string]any{"ask_answers_structured": map[string]any{
				"ask_id": "startup-ask", "questions": []any{},
			}},
			histories: []orm.ChatHistory{history(knowledgeBaseMention)},
		},
		{
			name: "preserves current mentions and deduplicates the knowledge base",
			raw: map[string]any{
				"ask_answers_structured": map[string]any{"ask_id": "startup-ask", "questions": []any{}},
				"mentions":               []any{toolMention, currentKnowledgeBaseMention},
			},
			histories: []orm.ChatHistory{history(workflowMention, knowledgeBaseMention)},
			wantTypes: []string{"tool", "knowledge_base"}, wantIDs: []string{"search", "kb-aaa"},
		},
		{
			name: "current knowledge base replaces the inherited selection",
			raw: map[string]any{
				"ask_answers_structured": map[string]any{"ask_id": "startup-ask", "questions": []any{}},
				"mentions":               []any{replacementKnowledgeBaseMention},
			},
			histories: []orm.ChatHistory{history(workflowMention, knowledgeBaseMention)},
			wantTypes: []string{"knowledge_base"}, wantIDs: []string{"kb-replacement"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			restoreWorkflowClarificationKnowledgeBaseMentions(test.raw, test.histories)
			// Inherited offsets belong to the original prompt, not the AskCard
			// submission text, and therefore must not be revalidated against it.
			mentions, err := parseChatMentions(test.raw, "ok")
			if err != nil {
				t.Fatal(err)
			}
			if len(mentions) != len(test.wantIDs) {
				t.Fatalf("mentions = %#v, want IDs %#v", mentions, test.wantIDs)
			}
			for index := range mentions {
				if mentions[index].Type != test.wantTypes[index] || mentions[index].ResourceID != test.wantIDs[index] {
					t.Fatalf("mention[%d] = %#v, want type=%q id=%q", index, mentions[index], test.wantTypes[index], test.wantIDs[index])
				}
			}
		})
	}
}

func TestResolveExplicitSkillBindingsAcceptsCanonicalUniqueBareAndAliasNames(t *testing.T) {
	available := []string{
		"external/requested-skill",
		"writing/editor",
		"research/reviewer",
	}
	aliases := map[string][]string{
		"external/requested-skill": {"external/old-skill"},
	}
	tests := []struct {
		name     string
		selected []string
		want     []string
	}{
		{name: "canonical", selected: []string{"external/requested-skill"}, want: []string{"external/requested-skill"}},
		{name: "unique bare", selected: []string{"requested-skill"}, want: []string{"external/requested-skill"}},
		{name: "previous runtime alias", selected: []string{"external/old-skill"}, want: []string{"external/requested-skill"}},
		{name: "deduplicated", selected: []string{"requested-skill", "external/requested-skill"}, want: []string{"external/requested-skill"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveExplicitSkillBindings(map[string]any{
				"explicit_resource_bindings": map[string]any{"skill_names": tt.selected},
			}, available, aliases)
			if err != nil {
				t.Fatalf("resolveExplicitSkillBindings returned error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("resolved = %#v, want %#v", got, tt.want)
			}
			for index := range tt.want {
				if got[index] != tt.want[index] {
					t.Fatalf("resolved = %#v, want %#v", got, tt.want)
				}
			}
		})
	}
}

func TestResolveExplicitSkillBindingsRejectsNormalizedAliasCollision(t *testing.T) {
	_, err := resolveExplicitSkillBindings(map[string]any{
		"explicit_resource_bindings": map[string]any{"skill_names": []any{"CODE-REVIEWER"}},
	}, []string{"writing/reviewer-a", "research/reviewer-b"}, map[string][]string{
		"writing/reviewer-a":  {"Code Reviewer"},
		"research/reviewer-b": {"code_reviewer"},
	})
	if err == nil {
		t.Fatal("resolveExplicitSkillBindings succeeded for normalized alias collision")
	}
	appErr, ok := err.(*common.AppError)
	if !ok {
		t.Fatalf("error = %T %v, want *common.AppError", err, err)
	}
	detail, ok := appErr.Detail.(map[string]any)
	if appErr.Code != 2003142 || !ok || detail["reason"] != "skill_binding_ambiguous" || detail["requested_name"] != "CODE-REVIEWER" {
		t.Fatalf("error = %#v, want structured ambiguity", appErr)
	}
	candidates, ok := detail["candidates"].([]string)
	if !ok || fmt.Sprint(candidates) != "[research/reviewer-b writing/reviewer-a]" {
		t.Fatalf("candidates = %#v", detail["candidates"])
	}
}

func TestBuildLazyChatRequestPropagatesExplicitResourceBindings(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"explicit_resource_bindings": map[string]any{
			"skill_names":        []string{"video/ai-production"},
			"knowledge_base_ids": []string{"kb-video"},
			"workflow_refs":      []string{"video/workflow"},
			"mentions": []any{map[string]any{
				"resource_type": "knowledge_base", "resource_ref": "kb-video",
				"display_name": "视频资料库",
			}},
		},
	})
	if got := req.ExplicitResources.SkillNames; len(got) != 1 || got[0] != "video/ai-production" {
		t.Fatalf("SkillNames = %#v", got)
	}
	if got := req.ExplicitResources.KnowledgeBaseIDs; len(got) != 1 || got[0] != "kb-video" {
		t.Fatalf("KnowledgeBaseIDs = %#v", got)
	}
	if got := req.ExplicitResources.WorkflowRefs; len(got) != 1 || got[0] != "video/workflow" {
		t.Fatalf("WorkflowRefs = %#v", got)
	}
	if got := req.ExplicitResources.Mentions; len(got) != 1 || got[0]["resource_ref"] != "kb-video" {
		t.Fatalf("Mentions = %#v", got)
	}
}

func TestBuildLazyChatRequestPropagatesPreviewLLMConfirmation(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"context_usage_preview":             true,
		"context_preview_allow_llm_routing": true,
	})
	if !req.Runtime.ContextUsagePreview || !req.Runtime.ContextPreviewAllowLLMRouting {
		t.Fatalf("runtime preview flags = %#v", req.Runtime)
	}
}

func TestBackendBuildsAndPropagatesWorkflowActivation(t *testing.T) {
	activation := buildWorkflowActivation(map[string]any{
		"workflow_id": "image-workflow", "revision_id": "revision-1", "name": "Image",
		"runtime": map[string]any{"clarification_fields": []map[string]any{{
			"id": "topic", "question": "What is the topic?",
		}}},
	}, "builtin:image-workflow")
	if activation["tool_name"] != "trigger_image_workflow" {
		t.Fatalf("activation = %#v", activation)
	}
	if !strings.Contains(fmt.Sprint(activation["tool_description"]), "executable Workflow") ||
		!strings.Contains(fmt.Sprint(activation["prompt"]), "@workflow") {
		t.Fatalf("workflow execution semantics missing: %#v", activation)
	}
	if activation["runtime"] == nil {
		t.Fatalf("workflow runtime policy missing: %#v", activation)
	}
	req := buildLazyChatRequest(map[string]any{
		"workflow_activations": []map[string]any{activation},
	})
	if len(req.Workflow.Activations) != 1 || req.Workflow.Activations[0]["revision_id"] != "revision-1" {
		t.Fatalf("Activations = %#v", req.Workflow.Activations)
	}
}

func TestBuildWorkflowActivationDoesNotSerializeNilRevision(t *testing.T) {
	activation := buildWorkflowActivation(map[string]any{
		"workflow_id": "test-workflow", "revision_id": nil,
	}, "builtin:test-workflow")
	if got := activation["revision_id"]; got != "" {
		t.Fatalf("revision_id = %#v, want empty string", got)
	}
	if buildWorkflowActivation(nil, "builtin:test-workflow") != nil {
		t.Fatal("nil catalog item must not create an activation")
	}
}

func TestMentionResourceContextMarksWorkflowAsExecutable(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.WorkflowResource{})
	now := time.Now().UTC()
	if err := db.Create(&orm.WorkflowResource{ID: "workflow-1", WorkflowRef: "builtin:test-workflow",
		WorkflowID: "test-workflow", OwnerScope: "builtin", SourceType: "builtin", Status: "active",
		Name: "Workflow Runtime End-to-End Self-Test", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	contextText := buildMentionResourceContext(context.Background(), db.DB, "user-1", nil,
		map[string]any{"mentions": []any{map[string]any{"type": "workflow",
			"resource_id": "builtin:test-workflow", "display_name": "Workflow Runtime End-to-End Self-Test"}}})
	if !strings.Contains(contextText, "semantics=executable_procedure_selected_for_this_turn") ||
		!strings.Contains(contextText, "invoke its bound trigger") {
		t.Fatalf("workflow mention remained ambiguous: %s", contextText)
	}
}

func TestBuildLazyChatRequestPropagatesModelContext(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"model_context": map[string]any{
			"summary_text":        "condensed history",
			"covered_through_seq": float64(12),
			"version":             float64(1),
		},
	})
	if req.ModelContext == nil {
		t.Fatal("ModelContext is nil")
	}
	if got := req.ModelContext["summary_text"]; got != "condensed history" {
		t.Fatalf("summary_text = %#v, want condensed history", got)
	}
	if got := req.ModelContext["covered_through_seq"]; got != float64(12) {
		t.Fatalf("covered_through_seq = %#v, want 12", got)
	}
}

func TestMergeMentionedDatasetsPreservesDefaultsAndDeduplicates(t *testing.T) {
	raw := map[string]any{"conversation": map[string]any{"search_config": map[string]any{
		"dataset_list": []any{map[string]any{"id": "default"}},
	}}}
	mergeMentionedDatasets(raw, []string{"mentioned", "default"})
	conversation := raw["conversation"].(map[string]any)
	search := conversation["search_config"].(map[string]any)
	list := search["dataset_list"].([]any)
	if len(list) != 2 {
		t.Fatalf("dataset_list = %#v, want two unique entries", list)
	}
}

func TestBuildChatHistoryExtPersistsMentions(t *testing.T) {
	raw := map[string]any{
		"input":    []any{map[string]any{"input_type": "text", "text": "use Search"}},
		"mentions": []any{map[string]any{"mention_id": "m1", "type": "tool", "resource_id": "search", "display_name": "Search"}},
	}
	ext := string(buildChatHistoryExt(raw, "use Search"))
	if ext == "" || !containsAll(ext, `"mentions"`, `"resource_id":"search"`) {
		t.Fatalf("history ext did not persist mentions: %s", ext)
	}
}

func TestRecentHistoryMentionsUsesNewestTurnsFirst(t *testing.T) {
	histories := []orm.ChatHistory{
		{Ext: json.RawMessage(`{"mentions":[{"type":"knowledge_base","resource_id":"old","display_name":"Old"}]}`)},
		{Ext: json.RawMessage(`{"mentions":[{"type":"knowledge_base","resource_id":"new","display_name":"New"}]}`)},
	}
	got := recentHistoryMentions(histories, 1)
	if len(got) != 1 || got[0].ResourceID != "new" {
		t.Fatalf("recentHistoryMentions() = %#v, want newest mention", got)
	}
}

func containsAll(value string, parts ...string) bool {
	for _, part := range parts {
		found := false
		for i := 0; i+len(part) <= len(value); i++ {
			if value[i:i+len(part)] == part {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func seedGeneratedWorkflowSession(t *testing.T, db *orm.DB) orm.WorkflowSession {
	t.Helper()
	const owner, cid, ref = "user-1", "chat", "conversation:draft"
	resource := orm.WorkflowResource{ID: "private", WorkflowID: "generated-draft", WorkflowRef: ref, OwnerUserID: owner,
		OwnerScope: owner, SourceType: "generated", SourceDraftID: "draft", Status: "conversation", RelativeRoot: "workflows/conversations/draft", HeadRevisionID: "rev"}
	session := orm.WorkflowSession{ID: "draft", ConversationID: cid, CreateUserID: owner, WorkflowID: resource.WorkflowID,
		WorkflowRef: ref, WorkflowRevisionID: "rev", AdaptiveVersionID: "version", Status: workflow.SessionStatusActive}
	for _, row := range []any{
		&orm.Conversation{ID: cid, BaseModel: orm.BaseModel{CreateUserID: owner}},
		&orm.Conversation{ID: "other-chat", BaseModel: orm.BaseModel{CreateUserID: owner}},
		&resource, &session,
		&orm.WorkflowRevision{ID: "rev", ConversationSessionID: session.ID, WorkflowResourceID: resource.ID, RevisionNo: 1, CompiledGraph: json.RawMessage(`{}`)},
		&orm.WorkflowConversationVersion{ID: "version", SessionID: session.ID, Ordinal: 0, BaseResourceID: resource.ID, RevisionID: "rev"},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return session
}

func TestGeneratedWorkflowHandlersBindAfterSelection(t *testing.T) {
	db := newChatExecutionTestDB(t)
	if err := db.AutoMigrate(&orm.WorkflowConversationVersion{}); err != nil {
		t.Fatal(err)
	}
	session := seedGeneratedWorkflowSession(t, db)
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	t.Chdir(t.TempDir())
	requests := make(chan ChatWorkflowOptions, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/chat/stream" && r.URL.Path != contextUsagePath {
			fmt.Fprint(w, `{"items":[],"tool_groups":[],"data":{"items":[]}}`)
			return
		}
		var payload LazyChatRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		requests <- payload.Workflow
		if r.URL.Path == contextUsagePath {
			fmt.Fprint(w, "{}")
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"code":200,"data":{"text":"answer"}}`)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"runtime_event": completedRunEvent(payload.Conversation.RunID, true)}})
	}))
	defer server.Close()
	for _, name := range []string{"LAZYMIND_CHAT_SERVICE_URL", "LAZYMIND_AUTH_SERVICE_URL", "LAZYMIND_SCAN_CONTROL_PLANE_URL"} {
		t.Setenv(name, server.URL)
	}
	for _, tc := range []struct {
		status                  string
		enabled, selected, want bool
	}{
		{"active", false, true, false}, {"active", true, false, true},
		{"failed", true, false, true}, {"completed", true, true, true}, {"completed", true, false, false},
	} {
		if err := db.Model(&session).Update("status", tc.status).Error; err != nil {
			t.Fatal(err)
		}
		for _, handler := range []http.HandlerFunc{ChatConversations, EstimateContextUsage} {
			body := map[string]any{"conversation_id": session.ConversationID, "query": "hello", "stream": false, "enable_workflow": tc.enabled}
			if tc.selected {
				body["workflow_context"] = map[string]any{"session_id": session.ID, "workflow_id": session.WorkflowID, "revision_id": "untrusted"}
			}
			raw, _ := json.Marshal(body)
			rec := httptest.NewRecorder()
			handler(rec, sidechatRequest(http.MethodPost, "/api/core/conversations:chat", session.CreateUserID, string(raw), nil))
			if rec.Code != http.StatusOK || len(requests) == 0 {
				t.Fatalf("%+v status=%d upstream calls=%d body=%s", tc, rec.Code, len(requests), rec.Body.String())
			}
			wc := (<-requests).WorkflowContext
			if tc.want {
				if wc["session_id"] != session.ID || wc["revision_id"] != session.WorkflowRevisionID {
					t.Fatalf("%+v missing pinned revision: %v", tc, wc)
				}
			} else if wc["session_id"] != nil || wc["revision_id"] != nil {
				t.Fatalf("%+v unexpected session injection: %v", tc, wc)
			}
		}
	}
}

func TestGeneratedWorkflowContinuationUsesOnlyOwnedPinnedSession(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.WorkflowSession{}, &orm.WorkflowConversationVersion{}, &orm.WorkflowResource{}, &orm.WorkflowRevision{}, &orm.UserWorkflowSetting{}, &orm.UserUIPreferences{})
	ctx := context.Background()
	session := seedGeneratedWorkflowSession(t, db)
	owner, cid, ref := session.CreateUserID, session.ConversationID, session.WorkflowRef
	// Older versions persisted the private reference before rejecting the turn.
	if err := writeConversationWorkflowBinding(ctx, db.DB, cid, ref); err != nil {
		t.Fatal(err)
	}
	for _, persist := range []bool{false, true} {
		refs, err := resolveConversationWorkflowBinding(ctx, db.DB, owner, cid, nil, nil, true, persist)
		if err != nil || len(refs) != 0 {
			t.Fatalf("private revision became a catalog selection: refs=%v err=%v", refs, err)
		}
		bound, err := readConversationWorkflowBinding(ctx, db.DB, cid)
		if err != nil || persist && bound != "" || !persist && bound != ref {
			t.Fatalf("persist=%v binding=%q err=%v", persist, bound, err)
		}
	}
	bind := func(user, chat string, mentions resolvedChatMentions) (*orm.WorkflowSession, error) {
		body := map[string]any{"enable_workflow": true, "workflow_context": map[string]any{"workflow_ref": ref, "session_id": session.ID, "revision_id": "client-rev"}}
		active, err := bindWorkflowSessionContext(ctx, db.DB, user, chat, "hello", nil, body, mentions, nil)
		if active == nil && body["workflow_context"].(map[string]any)["revision_id"] != nil {
			t.Fatal("denied private metadata not removed")
		}
		return active, err
	}
	for _, tc := range []struct {
		user, chat string
		mentions   resolvedChatMentions
	}{
		{"other-user", cid, resolvedChatMentions{}}, {owner, "other-chat", resolvedChatMentions{}},
		{owner, cid, resolvedChatMentions{ExcludedWorkflowRefs: []string{ref}}},
		{owner, cid, resolvedChatMentions{WorkflowRefs: []string{"builtin:test-workflow"}}},
	} {
		if active, _ := bind(tc.user, tc.chat, tc.mentions); active != nil {
			t.Fatalf("unrelated private session bound: %+v", tc)
		}
	}
	if _, _, err := mergeMentionedWorkflows(ctx, db.DB, owner, []string{ref}, nil); err == nil {
		t.Fatal("private draft became a selectable workflow")
	}
	if _, err := resolveConversationWorkflowBinding(ctx, db.DB, "other-user", cid, nil, nil, true, true); err == nil {
		t.Fatal("another user could continue a private workflow")
	}
	setting := orm.UserWorkflowSetting{UserID: owner, WorkflowRef: ref, CallMode: workflow.WorkflowCallModeDisabled}
	if err := db.Create(&setting).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := bind(owner, cid, resolvedChatMentions{}); !errors.Is(err, errPrivateWorkflow) {
		t.Fatal("explicitly disabled workflow was allowed")
	}
	if err := db.Delete(&setting).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowRevision{}).Where("id=?", "rev").Update("plugin_resource_id", "different").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := bind(owner, cid, resolvedChatMentions{}); !errors.Is(err, errPrivateWorkflow) {
		t.Fatal("unrelated revision was accepted")
	}
}

func TestAdaptiveContinuationBindsPublishedWorkflowWithoutExposingPrivateVersion(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.WorkflowSession{}, &orm.WorkflowConversationVersion{}, &orm.WorkflowResource{}, &orm.WorkflowRevision{}, &orm.UserWorkflowSetting{})
	ctx := context.Background()
	base := orm.WorkflowResource{ID: "base", WorkflowID: "notice", WorkflowRef: "user:user-1:notice", OwnerUserID: "user-1", OwnerScope: "user-1", RelativeRoot: "workflows/user-1/notice", Status: "active", HeadRevisionID: "base-revision"}
	private := orm.WorkflowResource{ID: "private", WorkflowID: "notice", WorkflowRef: "conversation:session", OwnerUserID: "user-1", OwnerScope: "user-1", RelativeRoot: "conversations/session/workflow", Status: "conversation", HeadRevisionID: "trial-revision"}
	session := orm.WorkflowSession{ID: "session", ConversationID: "conversation", CreateUserID: "user-1", WorkflowRef: private.WorkflowRef, WorkflowRevisionID: "trial-revision", AdaptiveVersionID: "trial", Status: workflow.SessionStatusActive}
	for _, row := range []any{
		&orm.Conversation{ID: "conversation", BaseModel: orm.BaseModel{CreateUserID: "user-1"}}, &base, &private,
		&orm.WorkflowRevision{ID: "base-revision", WorkflowResourceID: "base", RevisionNo: 1, CompiledGraph: json.RawMessage(`{}`)},
		&orm.WorkflowRevision{ID: "trial-revision", WorkflowResourceID: "private", RevisionNo: 1, CompiledGraph: json.RawMessage(`{}`)}, &session,
		&orm.WorkflowConversationVersion{ID: "baseline", SessionID: session.ID, Ordinal: 0, BaseResourceID: base.ID, RevisionID: "base-revision"},
		&orm.UserWorkflowSetting{UserID: "user-1", WorkflowRef: base.WorkflowRef, Enabled: true, CallMode: workflow.WorkflowCallModeAuto},
		&orm.UserWorkflowSetting{UserID: "other-user", WorkflowRef: base.WorkflowRef, Enabled: true, CallMode: workflow.WorkflowCallModeAuto},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Repair the reference persisted by the old continuation path as well.
	if err := writeConversationWorkflowBinding(ctx, db.DB, session.ConversationID, private.WorkflowRef); err != nil {
		t.Fatal(err)
	}
	refs, err := resolveConversationWorkflowBinding(ctx, db.DB, "user-1", session.ConversationID, nil, nil, true, true)
	if err != nil || len(refs) != 1 || refs[0] != base.WorkflowRef {
		t.Fatalf("continuation binding refs=%v err=%v", refs, err)
	}
	selected, _, err := mergeMentionedWorkflows(ctx, db.DB, "user-1", refs, nil)
	if err != nil || len(selected) != 1 || selected[0]["workflow_ref"] != base.WorkflowRef {
		t.Fatalf("continuation catalog=%v err=%v", selected, err)
	}
	bound, err := readConversationWorkflowBinding(ctx, db.DB, session.ConversationID)
	if err != nil || bound != base.WorkflowRef {
		t.Fatalf("persisted binding=%q err=%v", bound, err)
	}
	var pinned orm.WorkflowSession
	if err := db.First(&pinned, "id=?", session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if pinned.WorkflowRevisionID != "trial-revision" || pinned.WorkflowRef != private.WorkflowRef {
		t.Fatal("catalog binding changed the executing version")
	}
	if _, _, err := mergeMentionedWorkflows(ctx, db.DB, "user-1", []string{private.WorkflowRef}, nil); err == nil {
		t.Fatal("private version became independently selectable")
	}
	if _, _, err := mergeMentionedWorkflows(ctx, db.DB, "other-user", refs, nil); err == nil || !strings.Contains(err.Error(), "not accessible") {
		t.Fatal("another user gained access")
	}
	if err := db.Model(&orm.UserWorkflowSetting{}).Where("user_id=? AND plugin_ref=?", "user-1", base.WorkflowRef).Update("call_mode", workflow.WorkflowCallModeDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := mergeMentionedWorkflows(ctx, db.DB, "user-1", refs, nil); err == nil {
		t.Fatal("disabled workflow was allowed")
	}
}
