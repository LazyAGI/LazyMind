package chat

import (
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
)

var historyToolParagraph = regexp.MustCompile(`(?is)<p\b[^>]*\bid=["']call_[^"']+["'][^>]*>.*?</p>`)
var historyToolStatus = regexp.MustCompile(`(?is)<(?:tp|trp)\b[^>]*>.*?</(?:tp|trp)>`)
var historyCodeFence = regexp.MustCompile("(?ms)^\\s*```[^\\n]*\\n.*?^\\s*```")
var historyHTMLDocument = regexp.MustCompile(`(?is)<!doctype\s+html[^>]*>|<html\b[^>]*>`)
var historyHTMLTag = regexp.MustCompile(`<[^>]+>`)
var historyMarkdownLink = regexp.MustCompile(`!?\[([^]]+)\]\([^)]*\)`)
var historyMarkdownMarks = regexp.MustCompile("(?m)^\\s{0,3}(?:#{1,6}\\s+|[-*+]\\s+|\\d+\\.\\s+)|[*_`~]")

func documentHistoryReadableText(answer, question string, limit int) string {
	text := conversationTitleText(answer)
	text = historyToolStatus.ReplaceAllString(text, " ")
	text = historyToolParagraph.ReplaceAllString(text, " ")
	text = historyCodeFence.ReplaceAllString(text, " ")
	if start := historyHTMLDocument.FindStringIndex(text); start != nil {
		text = text[:start[0]]
	}
	text = historyMarkdownLink.ReplaceAllString(text, "$1")
	text = html.UnescapeString(historyHTMLTag.ReplaceAllString(text, " "))
	text = strings.TrimSpace(text)
	text = historyMarkdownMarks.ReplaceAllString(text, "")
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		text = strings.Join(strings.Fields(strings.SplitN(displayChatHistoryContent(question), "\n", 2)[0]), " ")
	}
	chars := []rune(text)
	if len(chars) > limit {
		chars = append(chars[:limit], '…')
	}
	return string(chars)
}

func documentHistorySummary(answer, question string) string {
	return documentHistoryReadableText(answer, question, 160)
}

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
	kind := "pdf_preview"
	if params.Get("view") == "document_set_history" {
		w.Header().Set("Cache-Control", "private, no-store")
		scope, err := decodeDocumentSet([]byte(params.Get("document_set")))
		if err != nil {
			common.ReplyAppErr(w, err)
			return
		}
		scope, err = resolveDocumentSet(r, db, userID, scope)
		if err != nil {
			common.ReplyAppErr(w, err)
			return
		}
		kind, dataset, document = documentSetSource, "", scope.key()
	} else if document == "" || dataset == "" {
		common.ReplyErr(w, "dataset_id and document_id are required", http.StatusBadRequest)
		return
	}
	query := db.WithContext(r.Context()).Model(&orm.Conversation{}).
		Where("create_user_id = ? AND source_type = ? AND source_dataset_id = ? AND source_document_id = ?", userID, kind, dataset, document).
		Where("deleted_at IS NULL AND archived_at IS NULL")
	if kind == documentSetSource {
		query = query.Where("is_ephemeral=? AND EXISTS (SELECT 1 FROM chat_histories WHERE conversation_id=conversations.id)", true)
	}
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
		row.Summary = documentHistorySummary(row.LastAnswer, row.LastQuestion)
	}
	writeConversationJSON(w, http.StatusOK, map[string]any{"conversations": rows, "next_page_token": next})
}
