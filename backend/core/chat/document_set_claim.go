package chat

import (
	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// The model input was built from precisely this predecessor. Regeneration
// keeps the same history ID and sequence but replaces the run ID.
type documentTurn struct {
	owner       string
	scope       documentSet
	previousID  string
	previousRun string
}

func newDocumentTurn(owner string, scope documentSet, histories []orm.ChatHistory) *documentTurn {
	turn := &documentTurn{owner: owner, scope: scope}
	if n := len(histories); n != 0 {
		turn.previousID = histories[n-1].ID
		turn.previousRun = histories[n-1].RunID
	}
	return turn
}

// Called inside conversationCheckpoint, after locking the conversation and
// before claiming the run. A second submitter must refresh its model input,
// never silently take a new sequence using a stale transcript.
func checkDocumentTurn(tx *gorm.DB, conversation orm.Conversation, historyID string, target chatPersistTarget) error {
	turn := target.documentTurn
	if turn == nil && conversation.SourceType != documentSetSource {
		return nil
	}
	if turn == nil || turn.owner != conversation.CreateUserID || !turn.scope.compatible(conversation) {
		return errDocumentScope
	}
	var last orm.ChatHistory
	if err := tx.Select("id", "run_id", "seq", "run_status").Where("conversation_id = ?", conversation.ID).Order("seq DESC").Limit(1).Find(&last).Error; err != nil {
		return err
	}
	if last.RunStatus == "generating" || last.ID != turn.previousID || last.RunID != turn.previousRun {
		return errDocumentScope
	}
	if target.IsRegeneration {
		if last.ID == "" || historyID != last.ID || target.Seq != last.Seq {
			return errDocumentScope
		}
	} else if target.Seq != last.Seq+1 {
		return errDocumentScope
	}
	return nil
}
