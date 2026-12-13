package paperadapter

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

func TestPaperSectionDataReusesSavedChapter(t *testing.T) {
	service, _ := workflowToolFixture(t, nil)
	db := service.DB
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(&orm.PaperDraftSection{}))
	step := "write_document"
	graph := graphengine.CompiledStateGraph{Nodes: map[string]graphengine.CompiledNode{step: {
		ID: step, Execution: &graphengine.StepExecution{Version: "1", OutputValidator: graphengine.PaperAgentOutputValidator,
			Tools: []graphengine.ExecutionTool{{Name: "paper_save_section", Source: "package"}}},
	}}}
	must(db.Model(&orm.WorkflowRevision{}).Where("id = ?", "pinned-revision").Update("compiled_graph", graph.JSON()).Error)
	var retry orm.WorkflowSessionStep
	must(db.First(&retry, "id = ?", "attempt").Error)
	must(db.Model(&retry).Update("step_id", step).Error)

	t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "internal-test")
	call := func(id string, args map[string]any, want int) []byte {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"tool_name": "draft_sections", "arguments": args,
			"lease_hash": fmt.Sprintf("%x", sha256.Sum256([]byte("lease"))),
		})
		must(err)
		req := httptest.NewRequest(http.MethodPost, "/paper-data", bytes.NewReader(payload))
		req.Header.Set("X-LazyMind-Internal-Token", "internal-test")
		req.Header.Set("X-LazyMind-Paper-Data", "draft_sections")
		resp := httptest.NewRecorder()
		(&Adapter{DB: db}).Data(resp, mux.SetURLVars(req, map[string]string{"attempt_id": id}))
		if resp.Code != want {
			t.Fatalf("paper-data returned %d, want %d: %s", resp.Code, want, resp.Body.String())
		}
		return resp.Body.Bytes()
	}

	markdown := "## 方法\r\n\r\n" + strings.Repeat("原文  \n", 1200)
	chapter := map[string]any{"section_id": 1, "markdown": markdown}
	call("attempt", chapter, http.StatusOK)
	call("attempt", chapter, http.StatusOK)
	must(db.Model(&orm.WorkflowSessionStep{}).Where("id = ?", "attempt").Update("status", "failed").Error)
	call("attempt", map[string]any{"section_id": 2, "markdown": "late write"}, http.StatusConflict)

	retry.ID, retry.TaskID, retry.Attempt = "retry", "retry", 2
	must(db.Create(&retry).Error)
	must(db.Create(&orm.WorkflowOutbox{ID: "retry-outbox", AttemptID: retry.ID, SessionID: retry.SessionID,
		PayloadJSON: json.RawMessage(`{"paper_draft_root":"attempt"}`)}).Error)
	call(retry.ID, map[string]any{"section_id": 1, "markdown": "changed"}, http.StatusConflict)
	var read struct {
		Result struct{ Result []orm.PaperDraftSection }
	}
	must(json.Unmarshal(call(retry.ID, map[string]any{"include_text": true}, http.StatusOK), &read))
	if rows := read.Result.Result; len(rows) != 1 || rows[0].SectionID != 1 || rows[0].Markdown != markdown {
		t.Fatal("retry did not reuse the original chapter")
	}
}
