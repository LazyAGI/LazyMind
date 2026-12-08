package taskcenter

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
)

const ExternalWorkflowConversationSource = "external_workflow"

const (
	externalWorkflowConfirmationTag = "<send_user_message>"
	confirmedWorkflowParameters     = "Confirmed workflow parameters:"
)

// ExternalWorkflowSessionID identifies a result-only conversation, not a host
// binding. The runtime's conversation scope and external identity stay intact.
func ExternalWorkflowSessionID(conversation orm.Conversation) string {
	if conversation.SourceType != ExternalWorkflowConversationSource {
		return ""
	}
	var metadata struct {
		SessionID string `json:"external_workflow_session_id"`
	}
	if json.Unmarshal(conversation.Ext, &metadata) != nil || metadata.SessionID == "" ||
		conversation.ID != externalWorkflowConversationID(conversation.CreateUserID, metadata.SessionID) {
		return ""
	}
	return metadata.SessionID
}

func externalWorkflowConversationID(owner, sessionID string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("lazymind:workflow-results:"+owner+":"+sessionID)).String()
}

// EnsureExternalWorkflowConversation runs in the artifact writer's transaction,
// under its session lock. It only creates a presentation record; it never creates
// Chat histories, invokes a model, or assigns a made-up external host identity.
func EnsureExternalWorkflowConversation(ctx context.Context, tx *gorm.DB, session orm.WorkflowSession, artifactTime time.Time) error {
	if session.OriginHost != "external-agent" ||
		session.ControllerHost != "external-agent" || session.Dismissed || session.CreateUserID == "" {
		return nil
	}
	// Chat is optional in isolated runtime deployments and during schema rollout.
	if !tx.Migrator().HasTable(&orm.Conversation{}) || !tx.Migrator().HasTable(&orm.TaskCenterTask{}) {
		return nil
	}
	if err := EnsureWorkflowTask(ctx, tx, session); err != nil {
		return err
	}
	var task orm.TaskCenterTask
	if err := tx.WithContext(ctx).Where("user_id = ? AND plugin_session_id = ?", session.CreateUserID, session.ID).
		Order("created_at ASC, id ASC").Take(&task).Error; err != nil {
		return err
	}
	// The task points to the result view; the session retains its real host binding.
	conversationID := externalWorkflowConversationID(session.CreateUserID, session.ID)
	if task.ConversationID != "" && task.ConversationID != session.ConversationID {
		// Keep the durable task link even after a conversation is permanently
		// deleted, so a later publication or recovery cannot resurrect it.
		if task.ConversationID != conversationID {
			return nil
		}
		if task.ArchivedAt == nil {
			if err := repairExternalWorkflowConversationTitle(ctx, tx, session, conversationID); err != nil {
				return err
			}
		}
		return tx.WithContext(ctx).Model(&orm.Conversation{}).
			Where("id = ? AND create_user_id = ? AND source_type = ? AND deleted_at IS NULL AND archived_at IS NULL AND updated_at < ?",
				conversationID, session.CreateUserID, ExternalWorkflowConversationSource, artifactTime).
			UpdateColumn("updated_at", artifactTime).Error
	}
	if task.ArchivedAt != nil {
		return nil
	}
	title, err := externalWorkflowConversationTitle(ctx, tx, session)
	if err != nil {
		return err
	}
	ext, _ := json.Marshal(map[string]string{"external_workflow_session_id": session.ID})
	conversation := orm.Conversation{ID: conversationID, DisplayName: title, TitleSource: "user",
		SourceType: ExternalWorkflowConversationSource, Ext: ext, Models: json.RawMessage(`[]`),
		SearchConfig: json.RawMessage(`{}`),
		BaseModel:    orm.BaseModel{CreateUserID: session.CreateUserID, CreatedAt: session.CreatedAt, UpdatedAt: artifactTime}}
	if err := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&conversation).Error; err != nil {
		return err
	}
	var stored orm.Conversation
	if err := tx.WithContext(ctx).Where("id = ? AND create_user_id = ?", conversationID, session.CreateUserID).
		Take(&stored).Error; err != nil {
		return err
	}
	if ExternalWorkflowSessionID(stored) != session.ID {
		return gorm.ErrInvalidData
	}
	return tx.WithContext(ctx).Model(&orm.TaskCenterTask{}).
		Where("id = ? AND user_id = ? AND conversation_id = ?", task.ID, session.CreateUserID, task.ConversationID).
		UpdateColumn("conversation_id", conversationID).Error
}

func externalWorkflowConversationTitle(ctx context.Context, tx *gorm.DB, session orm.WorkflowSession) (string, error) {
	var intent struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(session.IntentContext), &intent) == nil {
		// The preparation handler appends confirmed inputs to the original request.
		request, _, _ := strings.Cut(intent.Text, "\n\n"+confirmedWorkflowParameters+"\n")
		request = strings.TrimSpace(request)
		if request != "" && !strings.HasPrefix(request, externalWorkflowConfirmationTag) {
			title, _, _ := strings.Cut(request, "\n")
			title = strings.TrimSpace(title)
			if runes := []rune(title); len(runes) > 100 {
				return string(runes[:100]) + "…", nil
			}
			return title, nil
		}
	}
	if session.WorkflowRef == "" {
		return session.WorkflowID, nil
	}
	var resource orm.WorkflowResource
	if err := tx.WithContext(ctx).Select("name").
		Where(&orm.WorkflowResource{WorkflowRef: session.WorkflowRef}).
		Where("(owner_user_id = ? OR owner_user_id = '')", session.CreateUserID).
		Find(&resource).Error; err != nil {
		return "", err
	}
	if name := strings.TrimSpace(resource.Name); name != "" {
		return name, nil
	}
	return session.WorkflowRef, nil
}

func externalWorkflowPlaceholderTitles(db *gorm.DB, owner string) *gorm.DB {
	return db.Model(&orm.Conversation{}).
		Where("conversations.create_user_id = ? AND conversations.source_type = ?", owner, ExternalWorkflowConversationSource).
		Where("conversations.deleted_at IS NULL AND conversations.archived_at IS NULL AND conversations.title_revision = 0").
		Where("(SUBSTR(conversations.display_name, 1, ?) = ? OR conversations.display_name = ?)",
			len(externalWorkflowConfirmationTag), externalWorkflowConfirmationTag, confirmedWorkflowParameters)
}

func repairExternalWorkflowConversationTitle(ctx context.Context, tx *gorm.DB, session orm.WorkflowSession, conversationID string) error {
	query := externalWorkflowPlaceholderTitles(tx.WithContext(ctx), session.CreateUserID).
		Where("conversations.id = ?", conversationID).Session(&gorm.Session{})
	var conversation orm.Conversation
	if err := query.Find(&conversation).Error; err != nil {
		return err
	}
	if ExternalWorkflowSessionID(conversation) != session.ID {
		return nil
	}
	title, err := externalWorkflowConversationTitle(ctx, tx, session)
	if err != nil || title == "" {
		return err
	}
	return query.Where("conversations.display_name = ?", conversation.DisplayName).
		UpdateColumns(map[string]any{"display_name": title, "title_revision": gorm.Expr("title_revision + 1")}).Error
}

// RecoverExternalWorkflowConversations exposes historical runs when their owner
// next opens Chat. Only stored outputs qualify; no execution is started here.
func RecoverExternalWorkflowConversations(ctx context.Context, db *gorm.DB, owner string) error {
	if owner == "" || !db.Migrator().HasTable(&orm.WorkflowSession{}) ||
		!db.Migrator().HasTable(&orm.WorkflowSlotRevision{}) || !db.Migrator().HasTable(&orm.TaskCenterTask{}) ||
		!db.Migrator().HasTable(&orm.Conversation{}) {
		return nil
	}
	placeholderTitles := externalWorkflowPlaceholderTitles(db, owner).Select("1").
		Joins("JOIN task_center_tasks linked ON linked.conversation_id = conversations.id AND linked.user_id = conversations.create_user_id").
		Where("linked.plugin_session_id = plugin_sessions.id AND linked.archived_at IS NULL") // workflow-naming: persistence
	var sessions []orm.WorkflowSession
	if err := db.WithContext(ctx).Where("create_user_id = ? AND origin_host = ? AND controller_host = ? AND dismissed = ?",
		owner, "external-agent", "external-agent", false).
		Where("EXISTS (SELECT 1 FROM plugin_slot_revisions outputs WHERE outputs.session_id = plugin_sessions.id AND outputs.validity <> ?)", "deleted").
		Where(`(NOT EXISTS (
			SELECT 1 FROM task_center_tasks linked
			WHERE linked.plugin_session_id = plugin_sessions.id
			AND ((linked.conversation_id <> '' AND linked.conversation_id <> plugin_sessions.conversation_id) OR linked.archived_at IS NOT NULL)
		) OR EXISTS (?))`, placeholderTitles).
		Order("created_at DESC, id ASC").Limit(100).Find(&sessions).Error; err != nil {
		return err
	}
	for _, session := range sessions {
		if err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
			var current orm.WorkflowSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND create_user_id = ?", session.ID, owner).Take(&current).Error; err != nil {
				return err
			}
			var latest orm.WorkflowSlotRevision
			if err := tx.Where("session_id = ? AND validity <> ?", session.ID, "deleted").
				Order("created_at DESC, id ASC").Take(&latest).Error; err != nil {
				return err
			}
			return EnsureExternalWorkflowConversation(ctx, tx, current, latest.CreatedAt)
		}); err != nil {
			return err
		}
	}
	return nil
}
