package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/algo"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/store"
)

var generatePaperFollowUps = algo.GeneratePaperFollowUps
var loadPaperFollowUpsConfig = modelconfig.LoadLLMConfig

func storedPaperFollowUps(ext json.RawMessage) []string {
	var value struct {
		Questions []string `json:"prompt_questions"`
	}
	if json.Unmarshal(ext, &value) != nil || len(value.Questions) != 3 {
		return nil
	}
	return value.Questions
}

func validPaperFollowUps(questions []string) bool {
	if len(questions) != 3 {
		return false
	}
	seen := map[string]bool{}
	for _, question := range questions {
		question = strings.TrimSpace(question)
		if question == "" || len([]rune(question)) > 100 || seen[strings.ToLower(question)] {
			return false
		}
		seen[strings.ToLower(question)] = true
	}
	return true
}

func paperFollowUpsLanguage(question string) string {
	for _, r := range question {
		if r >= 0x3400 && r <= 0x9fff {
			return "zh"
		}
	}
	return "en"
}

// GeneratePaperHistoryFollowUps creates suggestions only after one owned paper turn has completed.
func GeneratePaperHistoryFollowUps(w http.ResponseWriter, r *http.Request) {
	conversationID := strings.TrimSpace(mux.Vars(r)["conversation_id"])
	historyID := strings.TrimSpace(mux.Vars(r)["history_id"])
	userID := store.UserID(r)
	if conversationID == "" || historyID == "" || userID == "" {
		common.ReplyErr(w, "invalid paper history", http.StatusBadRequest)
		return
	}
	db := store.DB().WithContext(r.Context())
	var conversation orm.Conversation
	if err := db.Where("id = ? AND create_user_id = ? AND source_type = ? AND deleted_at IS NULL",
		conversationID, userID, "pdf_preview").First(&conversation).Error; err != nil {
		common.ReplyErr(w, "paper conversation not found", http.StatusNotFound)
		return
	}
	var history orm.ChatHistory
	if err := db.Where("id = ? AND conversation_id = ?", historyID, conversationID).First(&history).Error; err != nil {
		common.ReplyErr(w, "paper answer not found", http.StatusNotFound)
		return
	}
	if history.RunStatus != "completed" || strings.TrimSpace(history.Result) == "" {
		common.ReplyErr(w, "paper answer is not complete", http.StatusConflict)
		return
	}
	if questions := storedPaperFollowUps(history.Ext); questions != nil {
		writeConversationJSON(w, http.StatusOK, map[string]any{"questions": questions})
		return
	}
	question := strings.TrimSpace(displayChatHistoryContent(history.RawContent))
	answer := documentHistoryReadableText(history.Result, question, 3000)
	if question == "" || answer == "" {
		common.ReplyErr(w, "paper answer has no readable text", http.StatusConflict)
		return
	}
	if len([]rune(question)) > 1200 {
		question = string([]rune(question)[:1200])
	}
	config, err := loadPaperFollowUpsConfig(r.Context(), db, userID)
	if err != nil {
		common.ReplyErr(w, "question model unavailable", http.StatusServiceUnavailable)
		return
	}
	result, err := generatePaperFollowUps(r.Context(), question, answer, paperFollowUpsLanguage(question), config)
	if err != nil || result.Status != "succeeded" || !validPaperFollowUps(result.Output.Questions) {
		common.ReplyErr(w, "could not generate follow-up questions", http.StatusServiceUnavailable)
		return
	}
	questions := result.Output.Questions
	err = db.Transaction(func(tx *gorm.DB) error {
		var current orm.ChatHistory
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND conversation_id = ?", historyID, conversationID).First(&current).Error; err != nil {
			return err
		}
		if saved := storedPaperFollowUps(current.Ext); saved != nil {
			questions = saved
			return nil
		}
		fields := map[string]json.RawMessage{}
		if len(current.Ext) > 0 && json.Unmarshal(current.Ext, &fields) != nil {
			return errors.New("invalid history metadata")
		}
		if fields == nil {
			fields = map[string]json.RawMessage{}
		}
		encoded, _ := json.Marshal(questions)
		fields["prompt_questions"] = encoded
		updated, _ := json.Marshal(fields)
		return tx.Model(&current).Update("ext", updated).Error
	})
	if err != nil {
		common.ReplyErr(w, "could not save follow-up questions", http.StatusInternalServerError)
		return
	}
	writeConversationJSON(w, http.StatusOK, map[string]any{"questions": questions})
}
