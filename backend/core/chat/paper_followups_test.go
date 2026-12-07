package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/algo"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func TestPaperFollowUpsOwnedCompletedAndPersisted(t *testing.T) {
	db := conversationTitleTestService(t).db
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	oldGenerate, oldConfig := generatePaperFollowUps, loadPaperFollowUpsConfig
	t.Cleanup(func() { generatePaperFollowUps, loadPaperFollowUpsConfig = oldGenerate, oldConfig })
	loadPaperFollowUpsConfig = func(context.Context, *gorm.DB, string) (map[string]any, error) {
		return map[string]any{"llm": map[string]any{"model": "test"}}, nil
	}
	calls := 0
	generatePaperFollowUps = func(_ context.Context, question, answer, language string, _ map[string]any) (algo.PaperFollowUpsResult, error) {
		calls++
		if question != "这篇论文的方法是什么？" || language != "zh" || answer != "它包含选材、排序和整合三个步骤。" {
			t.Fatalf("unexpected model context: %q %q %q", question, answer, language)
		}
		var result algo.PaperFollowUpsResult
		result.Status = "succeeded"
		result.Output.Questions = []string{"选材依据是什么？", "排序如何实现？", "消融实验支持哪一步？"}
		return result, nil
	}
	conv := orm.Conversation{ID: "paper", SourceType: "pdf_preview", SourceDatasetID: "d", SourceDocumentID: "p",
		BaseModel: orm.BaseModel{CreateUserID: "owner", CreatedAt: time.Now(), UpdatedAt: time.Now()}}
	if err := db.Create(&conv).Error; err != nil {
		t.Fatal(err)
	}
	history := orm.ChatHistory{ID: "turn", ConversationID: conv.ID, RawContent: "这篇论文的方法是什么？",
		Result: "<tp id=\"call_1\">正在调用工具</tp>它包含选材、排序和整合三个步骤。", RunStatus: "completed"}
	if err := db.Create(&history).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.ChatHistory{ID: "running", ConversationID: conv.ID, RawContent: "还在生成？",
		Result: "部分回答", RunStatus: "running"}).Error; err != nil {
		t.Fatal(err)
	}
	request := func(user, historyID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/conversations/paper/histories/"+historyID+":prompt-questions", nil)
		req.Header.Set("X-User-Id", user)
		req = mux.SetURLVars(req, map[string]string{"conversation_id": "paper", "history_id": historyID})
		rec := httptest.NewRecorder()
		GeneratePaperHistoryFollowUps(rec, req)
		return rec
	}
	if rec := request("other", "turn"); rec.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("cross-user: %d calls=%d", rec.Code, calls)
	}
	if rec := request("owner", "missing"); rec.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("other turn: %d calls=%d", rec.Code, calls)
	}
	if rec := request("owner", "running"); rec.Code != http.StatusConflict || calls != 0 {
		t.Fatalf("incomplete turn: %d calls=%d", rec.Code, calls)
	}
	for i := 0; i < 2; i++ {
		rec := request("owner", "turn")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Questions []string `json:"questions"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Questions) != 3 {
			t.Fatalf("%s", rec.Body.String())
		}
	}
	if calls != 1 {
		t.Fatalf("model calls = %d", calls)
	}
	if err := db.First(&history, "id = ?", "turn").Error; err != nil {
		t.Fatal(err)
	}
	if got := storedPaperFollowUps(history.Ext); len(got) != 3 {
		t.Fatalf("not persisted: %s", history.Ext)
	}
	if got := chatHistoryToResponseItem(history)["prompt_questions"]; len(got.([]string)) != 3 {
		t.Fatalf("not restored: %#v", got)
	}
}
