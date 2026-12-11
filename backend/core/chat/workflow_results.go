package chat

import (
	"errors"

	"gorm.io/gorm"

	"lazymind/core/common/orm"
	"lazymind/core/taskcenter"
)

var errExternalWorkflowConversation = errors.New("this conversation displays external workflow results; use the workflow controls or continue with the external agent")

func mergeExternalWorkflowConversationMetadata(item map[string]any, conversation orm.Conversation) {
	if sessionID := taskcenter.ExternalWorkflowSessionID(conversation); sessionID != "" {
		item["source_type"] = taskcenter.ExternalWorkflowConversationSource
		item["external_workflow_session_id"] = sessionID
		item["execution_owner"] = "external_agent"
	}
}

// A task keeps its result-only conversation for direct links. In history, show the
// conversation with the Codex transcript whenever it matches the same filters.
func preferCodexWorkflowHistory(db, candidates *gorm.DB, owner string) *gorm.DB {
	if !db.Migrator().HasTable(&orm.WorkflowSession{}) || !db.Migrator().HasTable(&orm.TaskCenterTask{}) {
		return candidates
	}
	visibleIDs := candidates.Session(&gorm.Session{}).Select("conversations.id")
	duplicates := db.Model(&orm.TaskCenterTask{}).Select("task_center_tasks.conversation_id").
		Joins("JOIN plugin_sessions AS run ON run.id = task_center_tasks.plugin_session_id AND run.create_user_id = task_center_tasks.user_id"). // workflow-naming: persistence
		Joins("JOIN external_agent_bindings AS binding ON binding.conversation_id = run.conversation_id AND binding.created_by_user_id = run.create_user_id").
		Where("task_center_tasks.user_id = ? AND binding.provider = ?", owner, "codex").
		Where("task_center_tasks.conversation_id <> run.conversation_id AND run.conversation_id IN (?)", visibleIDs)
	return candidates.Where("conversations.source_type <> ? OR conversations.id NOT IN (?)", taskcenter.ExternalWorkflowConversationSource, duplicates)
}
