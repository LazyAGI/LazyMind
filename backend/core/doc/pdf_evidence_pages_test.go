package doc

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"lazymind/core/pdfir"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEvidencePagesReadOnly(t *testing.T) {
	line := func(text string, top int, cross bool) map[string]any {
		return map[string]any{"spans": []any{map[string]any{"type": "text", "content": text, "bbox": []int{10, top, 90, top + 10}, "cross_page": cross}}}
	}
	block := func(top int, lines ...any) map[string]any {
		return map[string]any{"type": "text", "bbox": []int{10, top, 90, top + 10}, "lines": lines}
	}
	first := line("We report", 80, false)
	second := line("the new result.", 10, false)
	layout := map[string]any{"_backend": "hybrid", "_version_name": "3.4.4", "pdf_info": []any{
		map[string]any{"page_idx": 0, "page_size": []int{100, 100}, "preproc_blocks": []any{block(80, first)}, "para_blocks": []any{block(80, first, line("the new result.", 10, true))}},
		map[string]any{"page_idx": 1, "page_size": []int{100, 100}, "preproc_blocks": []any{block(10, second)}, "para_blocks": []any{}},
	}}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	entry, _ := w.Create("layout.json")
	json.NewEncoder(entry).Encode(layout)
	entry, _ = w.Create("test_content_list.json")
	entry.Write([]byte(`[{"type":"text","text":"We report the new result.","page_idx":0,"bbox":[100,800,900,900]}]`))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	d, e := pdfir.AdaptZIP(buf.Bytes(), hash, "vlm")
	if e != nil {
		t.Fatal(e)
	}
	before, _ := json.Marshal(d)
	dir := t.TempDir()
	path := filepath.Join(dir, "raw.zip")
	if e = os.WriteFile(path, buf.Bytes(), 0600); e != nil {
		t.Fatal(e)
	}
	for _, artifact := range []pdfIRResult{{RawPath: path}, {archive: buf.Bytes()}} {
		s := pdfIRResponse{Artifact: artifact, Status: "ready", SourceSHA256: hash, Document: &d}
		s.addEvidencePages()
		if !reflect.DeepEqual(s.EvidencePages, []evidenceRegion{{d.Blocks[0].ID, 0, "We report"}, {d.Blocks[0].ID, 1, "the new result."}}) {
			t.Fatalf("regions: %+v", s.EvidencePages)
		}
		after, _ := json.Marshal(d)
		if !bytes.Equal(after, before) {
			t.Fatal("modified canonical document")
		}
	}
	files, _ := os.ReadDir(dir)
	raw, _ := os.ReadFile(path)
	if len(files) != 1 || !bytes.Equal(raw, buf.Bytes()) {
		t.Fatal("modified artifact directory")
	}
	for _, fault := range []string{"queued", "digest", "corrupt", "missing", "mismatch"} {
		var copyDoc pdfir.Document
		json.Unmarshal(before, &copyDoc)
		s := pdfIRResponse{Artifact: pdfIRResult{RawPath: path}, Status: "ready", SourceSHA256: hash, Document: &copyDoc}
		switch fault {
		case "queued":
			s.Status = "queued"
		case "digest":
			s.SourceSHA256 = "other"
		case "corrupt":
			s.Artifact.archive = []byte("broken")
		case "missing":
			s.Artifact.RawPath = ""
		case "mismatch":
			copyDoc.Blocks[0].Text = "changed"
		}
		s.addEvidencePages()
		if len(s.EvidencePages) != 0 {
			t.Fatalf("accepted %s", fault)
		}
	}
}
