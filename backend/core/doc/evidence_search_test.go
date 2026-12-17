package doc

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
)

func TestOriginalEvidenceBoundaries(t *testing.T) {
	for _, c := range []struct {
		text, term string
		want       bool
	}{
		{"mHC", "HC", false}, {"HC 模型", "hc", true}, {"1.70×", "1.7", false},
		{"11.70×", "1.70", false}, {"−1.70", "1.70", false}, {"1.70×", "1.70", true},
		{"1,230", "230", false}, {"1.1-1.3×", "1.3", true}, {"1e-6", "-6", false},
		{"FlashAttention-3", "FlashAttention", true}, {"CUDA11", "CUDA", false},
	} {
		if (locateEvidence(foldEvidence(c.text), foldEvidence(c.term)) >= 0) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestOriginalEvidenceUsesPhysicalPageAndSeparatesCells(t *testing.T) {
	state := pdfIRResponse{Status: "ready", SourceSHA256: "digest", Document: &pdfir.Document{SourceSHA256: "digest",
		Pages: make([]pdfir.Page, 3), Blocks: []pdfir.Block{
			{ID: "a", Page: 0, Type: "text", Text: "DeepSpeed setup 1.70×"},
			{Page: 2, Type: "table", Table: &pdfir.Table{Rows: []pdfir.TableRow{{Cells: []pdfir.TableCell{{Text: "FP16"}, {Text: "740"}}}}}},
		}}, EvidencePages: []evidenceRegion{{"a", 0, "setup"}, {"a", 1, "DeepSpeed 1.70×"}}}
	for _, c := range []struct {
		q    string
		page int
	}{{"deepspeed 1.70", 2}, {"setup 1.70", 0}, {"fp16 740", 3}, {"fp16740", 0}} {
		out := OriginalEvidenceResult{SHA: "digest"}
		out.search(state, strings.Fields(c.q))
		if out.Status != "ready" || (c.page == 0 && out.Count != 0) || (c.page != 0 && (out.Count != 1 || out.Matches[0].Page != c.page)) {
			t.Errorf("%s: %+v", c.q, out)
		}
	}
}

func TestOriginalEvidenceHandler(t *testing.T) {
	installEvidenceIdentity(t, nil)
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	db := newDocumentTestDB(t)
	db.AutoMigrate(&orm.AsyncJob{})
	seedDocumentListDataset(t, db, "ds", "owner")
	seedDocumentListDoc(t, db, "ds", "doc", "paper.pdf", time.Now(), "owner", nil)
	path := filepath.Join(uploadRoot(), "paper.pdf")
	if err := os.WriteFile(path, []byte("%PDF-one"), 0600); err != nil {
		t.Fatal(err)
	}
	db.Model(&orm.Document{}).Where("id = ?", "doc").Update("ext", mustJSON(documentExt{StoredPath: path, OriginalFilename: "paper.pdf"}))
	hash, _ := pdfir.SourceHash(path)
	ir := pdfir.Document{SourceSHA256: hash, Version: 1, Pages: []pdfir.Page{{Index: 0}}, Blocks: []pdfir.Block{{Page: 0, Type: "text", Text: "Wind calibration result"}}}
	irpath := filepath.Join(t.TempDir(), "ir.json")
	if err := os.WriteFile(irpath, mustJSON(ir), 0600); err != nil {
		t.Fatal(err)
	}
	db.Create(&orm.AsyncJob{ID: "job", JobType: pdfIRJobType, ResourceType: "document_pdf_ir", ResourceID: pdfIRResource("ds", "doc"), Status: "succeeded", PayloadJSON: mustJSON(pdfIRPayload{Revision: pdfir.Revision, DatasetID: "ds", DocumentID: "doc", SourceSHA256: hash}), ResultJSON: mustJSON(pdfIRResult{IRPath: irpath}), CreatedAt: time.Now()})
	call := func(user string, sources ...OriginalEvidenceFile) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/", bytes.NewReader(mustJSON(map[string]any{"query": "wind", "sources": sources})))
		r.Header.Set("X-User-Id", user)
		r.Header.Set("Authorization", "Bearer "+user)
		r = mux.SetURLVars(r, map[string]string{"dataset": "ds"})
		w := httptest.NewRecorder()
		SearchEvidence(w, r)
		return w
	}
	item := OriginalEvidenceFile{"doc", hash}
	if w := call("stranger", item); w.Code < 400 || strings.Contains(w.Body.String(), "calibration") {
		t.Fatal(w.Body)
	}
	if w := call("owner", item, item); w.Code != 400 {
		t.Fatal(w.Body)
	}
	if w := call("owner", item, OriginalEvidenceFile{ID: "missing"}); w.Code != 200 || !strings.Contains(w.Body.String(), "Wind calibration") || !strings.Contains(w.Body.String(), "unavailable") {
		t.Fatal(w.Body)
	}
	if err := os.WriteFile(path, []byte("%PDF-two"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := call("owner", item); strings.Contains(w.Body.String(), "Wind calibration") || !strings.Contains(w.Body.String(), "changed") {
		t.Fatal(w.Body)
	}
}

func TestOriginalEvidenceAcrossTables(t *testing.T) {
	row := func(a, b string) pdfir.TableRow {
		return pdfir.TableRow{Cells: []pdfir.TableCell{{Text: a}, {Text: b}}}
	}
	region := func(page int, rows ...pdfir.TableRow) pdfir.SourceRegion {
		return pdfir.SourceRegion{Kind: "table_body_fragment", ParentBlockID: "table", Page: page, Table: &pdfir.SourceTableFragment{Rows: rows}}
	}
	state := pdfIRResponse{SourceSHA256: "h", Status: "ready", Document: &pdfir.Document{SourceSHA256: "h",
		Pages:     make([]pdfir.Page, 4),
		Blocks:    []pdfir.Block{{ID: "table", Page: 1, Table: &pdfir.Table{Rows: []pdfir.TableRow{row("AAA", "10"), row("BBB", "20")}}}},
		Precision: &pdfir.SourcePrecision{Regions: []pdfir.SourceRegion{region(1, row("AAA", "10")), region(2, row("BBB", "20"), row("CCC", "30"))}},
	}}
	for _, c := range []struct {
		term  string
		count int
	}{{"AAA 20", 0}, {"BBB 30", 0}, {"BBB 20", 1}} {
		out := OriginalEvidenceResult{SHA: "h"}
		out.search(state, searchTerms(c.term))
		if out.Count != c.count || out.Count == 1 && (out.Matches[0].Page != 3 || out.Matches[0].Kind != "table_row") {
			t.Errorf("%s: %+v", c.term, out)
		}
	}
}

func TestOriginalEvidenceOffsets(t *testing.T) {
	text := "mHC 11.70 💡 HC 10³ " + strings.Repeat("中", 900) + " 1.7% Flash Attention"
	state := pdfIRResponse{SourceSHA256: "h", Status: "ready", Document: &pdfir.Document{SourceSHA256: "h", Pages: make([]pdfir.Page, 1), Blocks: []pdfir.Block{{Type: "text", Text: text}}}}
	for _, c := range []struct {
		query string
		hits  int
	}{{"103", 0}, {"1.70", 0}, {`HC 1.7 "flash attention"`, 1}} {
		out := OriginalEvidenceResult{SHA: "h"}
		out.search(state, searchTerms(c.query))
		if out.Count != c.hits {
			t.Fatalf("%s: %+v", c.query, out)
		}
		if c.hits == 0 {
			continue
		}
		hit := out.Matches[0]
		got := []string{}
		for _, m := range hit.Highlights {
			got = append(got, string([]rune(hit.Snippet)[m[0]:m[1]]))
		}
		if strings.Join(got, "/") != "HC/1.7/Flash Attention" || utf8.RuneCountInString(hit.Snippet) > 400 {
			t.Fatal(hit)
		}
	}
}

func TestOriginalEvidenceCaptionCounts(t *testing.T) {
	// FA3 p.11, table 2. The same caption is also a dedicated IR block.
	const caption = "Table 2: Pipelining ablation measurements"
	const image = "Figure 1: Pingpong scheduling"
	table := &pdfir.Table{Captions: []string{caption}, RelatedBlocks: []pdfir.TableRelation{
		{BlockID: "caption", Relation: "caption"}, {BlockID: "ref", Relation: "mention"},
		{BlockID: "other-page", Relation: "caption"}, {BlockID: "text", Relation: "caption"},
		{BlockID: "other-caption", Relation: "caption"},
	}}
	figure := &pdfir.Image{Captions: []string{image}, RelatedBlocks: []pdfir.TableRelation{{BlockID: "figure-caption", Relation: "caption"}}}
	state := pdfIRResponse{Status: "ready", SourceSHA256: "h", Document: &pdfir.Document{
		SourceSHA256: "h", Pages: make([]pdfir.Page, 12), Blocks: []pdfir.Block{
			{ID: "table", Page: 10, Type: "table", Table: table},
			{ID: "figure", Page: 5, Type: "image", Image: figure},
			{ID: "caption", Page: 10, Type: "table_caption", Text: caption},
			{ID: "figure-caption", Page: 5, Type: "image_caption", Text: image},
		},
	}}
	for _, tc := range []struct {
		query string
		page  int
	}{{`"pipelining ablation measurements"`, 11}, {"pingpong scheduling", 6}} {
		result := OriginalEvidenceResult{SHA: "h"}
		result.search(state, searchTerms(tc.query))
		if result.Count != 1 || len(result.Matches) != 1 || result.Matches[0].Page != tc.page {
			t.Fatalf("%s: %+v", tc.query, result)
		}
	}
	state.Document.Blocks = append(state.Document.Blocks,
		pdfir.Block{ID: "ref", Page: 10, Type: "table_caption", Text: caption},
		pdfir.Block{ID: "other-page", Page: 11, Type: "table_caption", Text: caption},
		pdfir.Block{ID: "text", Page: 10, Type: "text", Text: caption},
		pdfir.Block{ID: "other-caption", Page: 10, Type: "table_caption", Text: caption + " (continued)"},
		pdfir.Block{ID: "unrelated", Page: 10, Type: "table_caption", Text: caption})
	result := OriginalEvidenceResult{SHA: "h"}
	result.search(state, searchTerms("ablation"))
	if result.Count != 6 || len(result.Matches) != 3 {
		t.Fatalf("suppressed unrelated content: %+v", result)
	}
}

func TestOriginalEvidenceWrappedTerms(t *testing.T) {
	for _, tc := range []struct {
		parent, first, second, query, highlight string
		page                                    int
	}{
		// FlexMoE p.2, DynaPipe p.1 and DISTFLASHATTN p.6.
		{"widespread adoption of expert parallelism", "widespread adoption of expert paral-\nlelism", "",
			`widespread "expert parallelism"`, "expert parallelism", 1},
		{"packing advocated to alleviate", "packing advocated to allevi-\nate", "", "packing alleviate", "alleviate", 1},
		{"because FlashAttention does not materialize", "because", "FlashAtten-\ntion does not materialize",
			"FlashAttention materialize", "FlashAttention", 2},
		{"template-based", "template-\r\nbased", "", "template-based", "template-based", 1},
		{"template-based", "template-\nbased", "", "templatebased", "", 0},
		{"re-cover recover", "re-\ncover", "", "recover", "", 0},
		{"expert parallelism", "expert paral-", "lelism", "parallelism", "", 0},
		{"parallelism", "paral- lelism", "", "parallelism", "", 0},
		{"parallelism", "paral-\nlelism", "training", "parallelism training", "", 0},
		{"parallelism", "train-\ning", "", "training", "", 0},
	} {
		state := pdfIRResponse{Status: "ready", SourceSHA256: "h", Document: &pdfir.Document{
			SourceSHA256: "h", Pages: make([]pdfir.Page, 2), Blocks: []pdfir.Block{{ID: "a", Type: "text", Text: tc.parent}},
		}, EvidencePages: []evidenceRegion{{"a", 0, tc.first}, {"a", 1, tc.second}}}
		out := OriginalEvidenceResult{SHA: "h"}
		out.search(state, searchTerms(tc.query))
		if state.EvidencePages[0].Text != tc.first || state.EvidencePages[1].Text != tc.second || state.Document.Blocks[0].Text != tc.parent {
			t.Fatal("search changed the source text")
		}
		if tc.page == 0 {
			if out.Count != 0 {
				t.Fatalf("%s: %+v", tc.query, out)
			}
			continue
		}
		if out.Count != 1 || len(out.Matches) != 1 || out.Matches[0].Page != tc.page {
			t.Fatalf("%s: %+v", tc.query, out)
		}
		hit := out.Matches[0]
		found := false
		for _, pair := range hit.Highlights {
			if string([]rune(hit.Snippet)[pair[0]:pair[1]]) == tc.highlight {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: %+v", tc.query, hit)
		}
	}
}
