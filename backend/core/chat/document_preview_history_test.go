package chat

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestDocumentPreviewHistoryScopesOrdersAndSummarizes(t *testing.T) {
	db := conversationTitleTestService(t).db
	now := time.Now().UTC()
	for i, id := range []string{"old", "latest", "other-user", "other-paper", "other-dataset", "archived"} {
		row := orm.Conversation{ID: id, SourceType: "pdf_preview", SourceDatasetID: "d", SourceDocumentID: "p",
			DisplayName: "PDF chat: paper.pdf", SourceDisplayName: "paper.pdf", IsEphemeral: true,
			BaseModel: orm.BaseModel{CreateUserID: "alice", CreatedAt: now, UpdatedAt: now.Add(time.Duration(i) * time.Minute)}}
		switch id {
		case "other-user":
			row.CreateUserID = "bob"
		case "other-paper":
			row.SourceDocumentID = "p2"
		case "other-dataset":
			row.SourceDatasetID = "d2"
		case "archived":
			row.ArchivedAt = &now
		case "old":
			row.TitleSource = "auto"
			row.DisplayName = "Generated topic"
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []orm.ChatHistory{
		{ID: "a", ConversationID: "latest", Seq: 1, RawContent: "Why use tiling?"},
		{ID: "b", ConversationID: "latest", Seq: 2, RawContent: "What changed?", Result: "<think>private</think>  Less memory traffic."},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func(offset int) ([]documentHistoryRow, string) {
		req := httptest.NewRequest("GET", "/?source_document_id=p&source_dataset_id=d", nil)
		rec := httptest.NewRecorder()
		listDocumentPreviewHistory(rec, req, db, "alice", offset, 1)
		var body struct {
			Conversations []documentHistoryRow `json:"conversations"`
			Next          string               `json:"next_page_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return body.Conversations, body.Next
	}
	rows, next := read(0)
	if len(rows) != 1 || rows[0].ID != "latest" || rows[0].DisplayName != "Why use tiling?" || rows[0].Summary != "Less memory traffic." || next != "1" {
		t.Fatalf("%+v %q", rows, next)
	}
	rows, next = read(1)
	if len(rows) != 1 || rows[0].DisplayName != "Generated topic" || next != "" {
		t.Fatalf("%+v %q", rows, next)
	}
}

func TestDocumentHistorySummaryUsesReadableAnswer(t *testing.T) {
	tests := []struct {
		name, answer, question, want string
	}{
		{"tool status", `<p id="call_00_XECN">正在调用工具 **search_open_paper**...</p><p>这篇论文提出了新的教学流程。</p>`, "搜索论文", "这篇论文提出了新的教学流程。"},
		{"persisted tool status", `<tp id="call_00_XECN">正在调用工具 **search_open_paper**...</tp><trp id="call_00_XECN">工具 **search_open_paper** 已调用完成。</trp>这篇论文提出了新的教学流程。`, "搜索论文", "这篇论文提出了新的教学流程。"},
		{"tool status then heading", "<tp id=\"call_00_XECN\">正在调用工具</tp><trp id=\"call_00_XECN\">调用完成</trp>## 一句话回答\n核心思路是选材和排序。", "问题", "一句话回答 核心思路是选材和排序。"},
		{"html artifact", "```html\n<!doctype html><html><body>code</body></html>\n```", "请生成解释页面", "请生成解释页面"},
		{"raw html artifact", "<!doctype html><html><body>code</body></html>", "请生成解释页面", "请生成解释页面"},
		{"html question fallback", "```html\n<html></html>\n```", "请生成解释页面\n目标讲述时长：10 分钟", "请生成解释页面"},
		{"markdown", "## 结论\n**核心发现**：见[实验结果](https://example.com)。", "问题", "结论 核心发现：见实验结果。"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := documentHistorySummary(tt.answer, tt.question); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
