package doc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestOriginalEvidenceCacheValidity(t *testing.T) {
	d := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", d)
	path := filepath.Join(d, "sample.pdf")
	ir := filepath.Join(d, "ir.json")
	write := func(name string) {
		if err := os.WriteFile(name, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	j := []orm.AsyncJob{{ID: "job", Status: "succeeded", ResultJSON: mustJSON(pdfIRResult{IRPath: ir})}}
	row := orm.Document{DatasetID: "d", ID: "one"}
	stamp := func() evidenceStamp {
		s, ok := evidenceVersion(row, path, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", j)
		if !ok {
			t.Fatal("not cacheable")
		}
		return s
	}
	missing := stamp()
	write(ir)
	s := stamp()
	if missing.same(s) || !s.same(stamp()) {
		t.Fatal("presence")
	}
	c := evidenceCache{limit: 32768}
	lines := []evidenceLine{{0, "text", "Wind", "wind"}}
	c.put(s, lines, 8)
	if got := c.get(stamp()); len(got) != 1 || got[0].raw != "Wind" {
		t.Fatal(got)
	}
	j[0].Status = "running"
	if c.get(stamp()) != nil {
		t.Fatal("job status ignored")
	}
	j[0].Status = "succeeded"
	row.DatasetID = "other"
	if c.get(stamp()) != nil {
		t.Fatal("dataset ignored")
	}
	row.DatasetID = "d"
	write(ir + ".new")
	if err := os.Rename(ir+".new", ir); err != nil {
		t.Fatal(err)
	}
	if c.get(stamp()) != nil {
		t.Fatal("same-sized replacement reused")
	}
	s = stamp()
	for i := 0; i < 100; i++ {
		s.key[0] = byte(i)
		c.put(s, lines, 8)
	}
	if c.used > c.limit || len(c.entries) >= 100 || c.get(s) == nil {
		t.Fatal("limit")
	}
	c.entries[s.key].Value.(*evidenceEntry).until = time.Now().Add(-time.Second)
	if c.get(s) != nil {
		t.Fatal("expired")
	}
}

// Supply the same exported, read-only PDF IR responses for both paths.
// Measures matching only, excluding network, access checks, SHA and ZIP decode.
func BenchmarkOriginalEvidenceCollection(b *testing.B) {
	root := os.Getenv("LAZYMIND_EVIDENCE_SAMPLES")
	if root == "" {
		b.Skip("set LAZYMIND_EVIDENCE_SAMPLES to a directory of PDF IR responses")
	}
	files, err := filepath.Glob(filepath.Join(root, "*.json"))
	if err != nil || len(files) == 0 {
		b.Fatal("missing fixtures")
	}
	var corpus []pdfIRResponse
	var index [][]evidenceLine
	var bytes int
	terms := searchTerms("DeepSpeed 1.70")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		var state pdfIRResponse
		if err = json.Unmarshal(data, &state); err != nil {
			b.Fatal(err)
		}
		var lines []evidenceLine
		ref := OriginalEvidenceResult{SHA: state.SourceSHA256}
		ref.visit(state, func(l evidenceLine) { lines = append(lines, l); bytes += len(l.raw) + len(l.folded) + 64 })
		if len(lines) == 0 {
			b.Fatalf("no lines in %s", f)
		}
		corpus = append(corpus, state)
		index = append(index, lines)
	}
	for _, warm := range []bool{false, true} {
		b.Run(map[bool]string{true: "reuse", false: "reproject"}[warm], func(b *testing.B) {
			b.ReportAllocs()
			b.ReportMetric(float64(bytes)/float64(len(files)), "text-B/file")
			for n := 0; n < b.N; n++ {
				for i := 0; i < 1000; i++ {
					j := i % len(files)
					r := OriginalEvidenceResult{SHA: corpus[j].SourceSHA256}
					if warm {
						for _, line := range index[j] {
							r.matchLine(line, terms)
						}
					} else {
						r.search(corpus[j], terms)
					}
					if r.Status == "changed" {
						b.Fatal("wrong fixture")
					}
				}
			}
		})
	}
}
