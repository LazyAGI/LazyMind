package chat

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"

	"lazymind/core/common/orm"
	"lazymind/core/log"
	"lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/taskcenter"
	"lazymind/core/tasktiming"
)

// claimChatHistoryRun transfers a reused history row to a new run before that
// run can emit progress. Terminal/progress writers must then use the matching
// run_id guard so a late previous run cannot overwrite the current owner.
func claimChatHistoryRun(ctx context.Context, db *gorm.DB, historyID, runID string) error {
	if db == nil || strings.TrimSpace(historyID) == "" || strings.TrimSpace(runID) == "" {
		return nil
	}
	var history orm.ChatHistory
	if err := db.WithContext(ctx).Select("conversation_id").Where("id = ?", historyID).Take(&history).Error; err != nil {
		return err
	}
	return conversationCheckpoint(ctx, db, history.ConversationID, func(tx *gorm.DB) error {
		var previous orm.ChatHistory
		if err := tx.Where("id = ?", historyID).Take(&previous).Error; err != nil {
			return err
		}
		if err := taskcenter.CaptureBackgroundExecution(ctx, tx, previous.ConversationID, previous.ID, previous.RunID); err != nil {
			return err
		}
		now := time.Now()
		return tx.Model(&orm.ChatHistory{}).Where("id = ?", historyID).Updates(map[string]any{
			"run_id": runID, "run_status": "generating", "run_terminal": nil,
			"create_time": now, "update_time": now,
		}).Error
	})
}

func updateOwnedChatHistory(ctx context.Context, db *gorm.DB, historyID, runID string, values map[string]any) (bool, error) {
	if db == nil || strings.TrimSpace(historyID) == "" || strings.TrimSpace(runID) == "" {
		return false, nil
	}
	var history orm.ChatHistory
	if err := db.WithContext(ctx).Select("conversation_id").Where("id = ?", historyID).Take(&history).Error; err != nil {
		return false, err
	}
	var affected int64
	err := conversationCheckpoint(ctx, db, history.ConversationID, func(tx *gorm.DB) error {
		if _, exists := values["ext"]; exists {
			// Decision handlers lock the history row too. Read after obtaining that
			// lock so terminal/progress writes cannot resurrect an answered card.
			if err := tx.Model(&orm.ChatHistory{}).Where("id = ? AND run_id = ?", historyID, runID).UpdateColumn("update_time", gorm.Expr("update_time")).Error; err != nil {
				return err
			}
		}
		var current orm.ChatHistory
		if err := tx.Where("id = ? AND run_id = ?", historyID, runID).Take(&current).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return nil
			}
			return err
		}
		if values["run_status"] == "generating" && terminalHistoryStatus(current.RunStatus) {
			return nil
		}
		if err := preserveHistoryKnowledgeConfirmation(current.Ext, values); err != nil {
			return err
		}
		preserveOwnedTerminalCompletion(values, current.Ext, current.TimeMixin, current.RunStatus, runID)
		result := tx.Model(&orm.ChatHistory{}).Where("id = ? AND run_id = ?", historyID, runID).Updates(values)
		affected = result.RowsAffected
		if result.Error != nil || affected == 0 {
			return result.Error
		}
		if err := taskcenter.CaptureBackgroundExecution(ctx, tx, history.ConversationID, historyID, runID); err != nil {
			return err
		}
		if status, ok := values["run_status"].(string); ok && status != "generating" {
			return tasktiming.FinishChat(ctx, tx, runID, status, time.Now().UTC())
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if affected == 0 {
		log.Logger.Info().Str("history_id", historyID).Str("run_id", runID).
			Msg("ignored stale chat history write")
		return false, nil
	}
	if status, ok := values["run_status"].(string); ok && status != "generating" {
		subagent.EventHooks.CallConversationEvent(ctx, store.State(), history.ConversationID, historyID, "task_run_updated", map[string]any{})
	}
	return true, nil
}

// Call after locking and reading the history row, so stale progress cannot replace a saved decision.
func preserveHistoryKnowledgeConfirmation(currentExt json.RawMessage, values map[string]any) error {
	if incoming, exists := values["ext"]; exists {
		raw, err := json.Marshal(incoming)
		if err != nil {
			return err
		}
		var stored, next map[string]any
		if json.Unmarshal(currentExt, &stored) == nil && json.Unmarshal(raw, &next) == nil && next != nil {
			changed := false
			if cards, ok := stored["knowledge_confirmations"]; ok {
				next["knowledge_confirmations"] = cards
				changed = true
			}
			pending, _ := stored["ask_pending"].(map[string]any)
			incomingPending, _ := next["ask_pending"].(map[string]any)
			if pending["knowledge_management"] != nil && (incomingPending == nil || incomingPending["knowledge_management"] != nil) {
				for _, key := range []string{"ask_pending", "ask_answered", "ask_saved_answers"} {
					delete(next, key)
					if value, ok := stored[key]; ok {
						next[key] = value
					}
				}
				changed = true
			}
			if changed {
				merged, err := json.Marshal(next)
				if err != nil {
					return err
				}
				values["ext"] = json.RawMessage(merged)
			}
		}
	}
	return nil
}

func updateOwnedMultiAnswerHistory(ctx context.Context, db *gorm.DB, historyID, runID string, values any) (bool, error) {
	if db == nil || strings.TrimSpace(historyID) == "" || strings.TrimSpace(runID) == "" {
		return false, nil
	}
	var history orm.MultiAnswersChatHistory
	if err := db.WithContext(ctx).Select("conversation_id").Where("id = ?", historyID).Take(&history).Error; err != nil {
		return false, err
	}
	var affected int64
	err := conversationCheckpoint(ctx, db, history.ConversationID, func(tx *gorm.DB) error {
		var current orm.MultiAnswersChatHistory
		if err := tx.Where("id = ? AND run_id = ?", historyID, runID).Take(&current).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return nil
			}
			return err
		}
		switch update := values.(type) {
		case map[string]any:
			preserveOwnedTerminalCompletion(update, current.Ext, current.TimeMixin, current.RunStatus, runID)
		case *orm.MultiAnswersChatHistory:
			if terminalHistoryStatus(update.RunStatus) {
				at := update.UpdateTime
				if terminalHistoryStatus(current.RunStatus) {
					at = taskcenter.NotificationHistoryCompletedAt(current.CreateTime, current.UpdateTime, current.Ext)
				}
				update.Ext = taskcenter.WithNotificationCompletionTimeForRun(update.Ext, at, runID)
			}
		}
		result := tx.Model(&orm.MultiAnswersChatHistory{}).Where("id = ? AND run_id = ?", historyID, runID).Updates(values)
		affected = result.RowsAffected
		if result.Error != nil || affected == 0 {
			return result.Error
		}
		return taskcenter.CaptureBackgroundExecution(ctx, tx, history.ConversationID, historyID, runID)
	})
	if err != nil {
		return false, err
	}
	if affected == 0 {
		log.Logger.Info().Str("history_id", historyID).Str("run_id", runID).
			Msg("ignored stale multi-answer history write")
		return false, nil
	}
	return true, nil
}

func terminalHistoryStatus(status string) bool {
	switch status {
	case "completed", "failed", "interrupted", "cancelled":
		return true
	default:
		return false
	}
}

// Called only after the history's run ownership is checked under the writer
// checkpoint. A replay of the same terminal keeps its first completion time.
func preserveOwnedTerminalCompletion(values map[string]any, ext json.RawMessage, times orm.TimeMixin, currentStatus, runID string) {
	status, _ := values["run_status"].(string)
	if !terminalHistoryStatus(status) {
		return
	}
	at, _ := values["update_time"].(time.Time)
	if terminalHistoryStatus(currentStatus) {
		at = taskcenter.NotificationHistoryCompletedAt(times.CreateTime, times.UpdateTime, ext)
	}
	if next, ok := values["ext"].(json.RawMessage); ok {
		ext = next
	}
	values["ext"] = taskcenter.WithNotificationCompletionTimeForRun(ext, at, runID)
}

// Fresh terminal creates share the same history/checkpoint transaction as owned
// terminal updates; notification projection happens only after this commits.
func createTerminalChatHistory(ctx context.Context, db *gorm.DB, history *orm.ChatHistory) error {
	return conversationCheckpoint(ctx, db, history.ConversationID, func(tx *gorm.DB) error {
		if err := tx.Create(history).Error; err != nil {
			return err
		}
		return taskcenter.CaptureBackgroundExecution(ctx, tx, history.ConversationID, history.ID, history.RunID)
	})
}
func createTerminalMultiAnswerHistory(ctx context.Context, db *gorm.DB, history *orm.MultiAnswersChatHistory) error {
	return conversationCheckpoint(ctx, db, history.ConversationID, func(tx *gorm.DB) error {
		if err := tx.Create(history).Error; err != nil {
			return err
		}
		return taskcenter.CaptureBackgroundExecution(ctx, tx, history.ConversationID, history.ID, history.RunID)
	})
}
