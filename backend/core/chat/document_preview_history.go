package chat

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
)

type documentHistoryRow struct {
	ID                string    `json:"conversation_id"`
	DisplayName       string    `json:"display_name"`
	UpdatedAt         time.Time `json:"update_time"`
	SourceDisplayName string    `json:"-"`
	TitleSource       string    `json:"-"`
	FirstQuestion     string    `json:"-"`
	LastQuestion      string    `json:"-"`
	LastAnswer        string    `json:"-"`
	Summary           string    `json:"summary" gorm:"-"`
}

func listDocumentPreviewHistory(w http.ResponseWriter, r *http.Request, db *gorm.DB, userID string, offset, limit int) {
	params := r.URL.Query()
	document, dataset := params.Get("source_document_id"), params.Get("source_dataset_id")
	if document == "" || dataset == "" {
		common.ReplyErr(w, "dataset_id and document_id are required", http.StatusBadRequest)
		return
	}
	query := db.WithContext(r.Context()).Model(&orm.Conversation{}).
		Where("create_user_id = ? AND source_type = ? AND source_dataset_id = ? AND source_document_id = ?", userID, "pdf_preview", dataset, document).
		Where("deleted_at IS NULL AND archived_at IS NULL")
	if id := params.Get("conversation_id"); id != "" {
		query = query.Where("id = ?", id)
	}
	var rows []documentHistoryRow
	err := query.Select(`id, display_name, source_display_name, title_source, updated_at,
		(SELECT raw_content FROM chat_histories WHERE conversation_id = conversations.id ORDER BY seq, create_time, id LIMIT 1) AS first_question,
		(SELECT raw_content FROM chat_histories WHERE conversation_id = conversations.id ORDER BY seq DESC, create_time DESC, id DESC LIMIT 1) AS last_question,
		(SELECT result FROM chat_histories WHERE conversation_id = conversations.id ORDER BY seq DESC, create_time DESC, id DESC LIMIT 1) AS last_answer`).
		Order("updated_at DESC, id ASC").Offset(offset).Limit(limit + 1).Scan(&rows).Error
	if err != nil {
		common.ReplyErr(w, "query conversations failed", http.StatusInternalServerError)
		return
	}
	next := ""
	if len(rows) > limit {
		next = strconv.Itoa(offset + limit)
		rows = rows[:limit]
	}
	for i := range rows {
		row := &rows[i]
		if question := strings.TrimSpace(displayChatHistoryContent(row.FirstQuestion)); question != "" && row.TitleSource != "auto" && (row.TitleSource != "user" || row.DisplayName == "PDF 对话："+row.SourceDisplayName || row.DisplayName == "PDF chat: "+row.SourceDisplayName) {
			row.DisplayName = question
		}
		text := conversationTitleText(row.LastAnswer)
		if text == "" {
			text = displayChatHistoryContent(row.LastQuestion)
		}
		chars := []rune(strings.Join(strings.Fields(text), " "))
		if len(chars) > 160 {
			chars = append(chars[:160], '…')
		}
		row.Summary = string(chars)
	}
	writeConversationJSON(w, http.StatusOK, map[string]any{"conversations": rows, "next_page_token": next})
}
