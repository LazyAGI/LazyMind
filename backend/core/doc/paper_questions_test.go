package doc

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"testing"

	"lazymind/core/pdfir"
)

func TestPaperQuestionsKeepOnlyDistinctSourceBackedGoals(t *testing.T) {
	first := map[string]string{"title": "Comparison by graph role", "description": "Compare the taxonomy", "question": "How are graph roles compared?", "angle": "process", "dimension": "classification", "basis": "classify graphs by role"}
	second := map[string]string{"title": "Open issues in evaluation", "description": "Trace the evidence", "question": "Which evaluation issue recurs?", "angle": "findings", "dimension": "gaps", "basis": "evaluation remains fragmented"}
	items := []map[string]string{{"title": "Missing fields"}, first, first, second}
	raw, _ := json.Marshal(map[string]any{"paper_type": "review", "questions": items})
	passages := []string{"We classify graphs by role."}
	result := groundedQuestions(raw, "unknown", passages)
	if result.Type != "review" || len(result.Questions) != 1 || result.Questions[0].Angle != "process" {
		t.Fatal(result)
	}
	passages = append(passages, "Cross-study evaluation remains fragmented.")
	if got := groundedQuestions(raw, "unknown", passages); len(got.Questions) != 2 {
		t.Fatal(got)
	}
	empty, _ := json.Marshal(map[string]any{"paper_type": "unknown", "questions": items})
	if got := groundedQuestions(empty, "empirical", passages); got.Type != "unknown" || len(got.Questions) != 0 {
		t.Fatal(got)
	}
}

func TestPaperQuestionsRecoverTypeOnModelFailure(t *testing.T) {
	for title, kind := range map[string]string{"Graphs: A Survey": "review", "A theory of graphs": "theory", "A case study of readers": "qualitative", "An empirical study of readers": "empirical", "Graphs and readers": "unknown"} {
		result := groundedQuestions(nil, inferQuestionType(title, nil), nil)
		if result.Type != kind || len(result.Questions) != 0 {
			t.Errorf("%s: %#v", title, result)
		}
	}
}
func TestPaperQuestionsIncludeConclusionsBeyondOpeningPages(t *testing.T) {
	blocks := []pdfir.Block{}
	for i := 0; i < 15; i++ {
		blocks = append(blocks, pdfir.Block{Type: "text", Text: "Opening paragraphs."})
	}
	blocks = append(blocks, pdfir.Block{Type: "text", Text: "5. Conclusion"}, pdfir.Block{Type: "text", Text: "We identify three competing accounts."}, pdfir.Block{Type: "text", Text: "References"}, pdfir.Block{Type: "text", Text: "Unrelated bibliography."})
	title, passages := questionPassages([]byte(`{"title":"Competing accounts","abstract":"This review compares interpretations."}`), "paper.pdf", &pdfir.Document{Blocks: blocks})
	if title != "Competing accounts" || passages[len(passages)-1] != "We identify three competing accounts." {
		t.Fatal(title, passages)
	}
}

func TestPaperQuestionsHTTPSourceAndLanguageScopedCache(t *testing.T) {
	installOriginalSourceTransport(t)
	db := newDocumentTestDB(t)
	if err := db.AutoMigrate(&orm.AcademicDocumentState{}, &orm.AsyncJob{}); err != nil {
		t.Fatal(err)
	}
	seedDocumentListDataset(t, db, "ds", "owner")
	db.Model(&orm.Dataset{}).Where("id=?", "ds").Update("scene", "academic_papers")
	seedDocumentListDoc(t, db, "ds", "paper", "Review.pdf", time.Now(), "owner", nil)
	source := filepath.Join(t.TempDir(), "review.pdf")
	if err := os.WriteFile(source, []byte("%PDF-original"), 0600); err != nil {
		t.Fatal(err)
	}
	db.Model(&orm.Document{}).Where("id=?", "paper").Update("ext", mustJSON(documentExt{StoredPath: source, OriginalFilename: "review.pdf"}))
	db.Create(&orm.AcademicDocumentState{DatasetID: "ds", DocumentID: "paper", Kind: "paper", Status: "succeeded", MetadataJSON: mustJSON(map[string]string{"title": "A survey of graph systems", "abstract": "We compare graph roles across retrieval and execution."})})
	calls := 0
	generator := formulaExplanationHandler{loadModel: func(context.Context, string) (map[string]any, string, string, error) {
		return nil, "model-identity", "model-name", nil
	}, generate: func(ctx context.Context, content, task string, cfg map[string]any) (string, error) {
		calls++
		if task != "paper.reader.questions" || !strings.Contains(content, "graph roles across retrieval and execution") {
			t.Fatal(task, content)
		}
		return `{"paper_type":"review","questions":[{"angle":"process","dimension":"classification","title":"Graph roles","description":"Compare graph roles","question":"Which roles do graphs play?","basis":"graph roles across retrieval and execution"}]}`, nil
	}}
	call := func(user, lang string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/?language="+lang, nil)
		r.Header.Set("X-User-ID", user)
		servePaperQuestions(w, mux.SetURLVars(r, map[string]string{"dataset": "ds", "document": "paper"}), generator)
		return w
	}
	if w := call("stranger", "zh"); w.Code != 404 || calls != 0 {
		t.Fatal(w.Code, calls)
	}
	for _, lang := range []string{"en", "en", "zh"} {
		w := call("owner", lang)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Graph roles") || strings.Contains(w.Body.String(), "basis") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if calls != 2 {
		t.Fatal("expected separate language cache entries", calls)
	}
	if err := os.WriteFile(source, []byte("%PDF-revised"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := call("owner", "en"); w.Code != 200 || calls != 3 {
		t.Fatal("revised PDF reused old suggestions", calls, w.Body.String())
	}
}
