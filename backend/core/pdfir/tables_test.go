package pdfir

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func tableArchive(t *testing.T, content, layout string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, _ := w.Create("paper_content_list.json")
	f.Write([]byte(content))
	if layout != "" {
		f, _ = w.Create("layout.json")
		f.Write([]byte(layout))
	}
	w.Close()
	return b.Bytes()
}
func TestTableProjectionSanitizesAndPreservesMergedCells(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"table","page_idx":0,"bbox":[10,10,900,900],"table_caption":["Table 1. Results"],"table_footnote":["<b>Notes</b>"],"table_body":"<table><tr><th rowspan='2'>Model<script>steal()</script></th><th colspan='2'>Score</th></tr><tr><td onclick='bad()'>A &amp; B</td><td>42</td></tr></table>"},{"type":"text","page_idx":1,"text":"We compare results in Table 1."}]`, ""), "sha", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	b := d.Blocks[0]
	if d.ProjectionVersion != ProjectionVersion || b.Table == nil || b.Table.Number != "1" || b.Table.Rows[0].Cells[0].RowSpan != 2 || b.Table.Rows[0].Cells[1].ColSpan != 2 || !b.Table.Rows[0].Cells[0].Header || b.Table.Rows[1].Cells[0].Text != "A & B" {
		t.Fatalf("bad table: %+v", b.Table)
	}
	raw, _ := json.Marshal(b.Table)
	if strings.Contains(string(raw), "steal") || strings.Contains(string(raw), "onclick") || strings.Contains(string(raw), "<b>") {
		t.Fatal("unsafe markup retained")
	}
	found := false
	for _, r := range b.Table.RelatedBlocks {
		found = found || r.BlockID == d.Blocks[1].ID && r.Relation == "mention"
	}
	if !found {
		t.Fatal("explicit mention missing")
	}
}
func TestTableProjectionDoesNotGuessMultipleCaptionsOrDuplicateLabels(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"table","page_idx":0,"table_caption":[],"table_body":"<table><tr><td>x</td></tr></table>"},{"type":"table","page_idx":0,"table_caption":["Table 1: a","Table 2: b"],"table_body":"<table><tr><td>y</td></tr></table>"},{"type":"text","page_idx":0,"text":"Table 1 and Table 2 explain this."}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	for _, b := range d.Blocks {
		if b.Table != nil && (b.Table.Number != "" || len(b.Table.RelatedBlocks) != 0) {
			t.Fatal("ambiguous caption assigned")
		}
	}
}
func TestTableCaptionGeometryRecoversMisgroupedCaptions(t *testing.T) {
	content := `[{"type":"table","page_idx":0,"bbox":[100,100,900,300],"table_body":"<table><tr><td>a</td></tr></table>"},{"type":"table","page_idx":0,"bbox":[100,400,900,600],"table_caption":["Table 1: First","Table 2: Second"],"table_body":"<table><tr><td>b</td></tr></table>"}]`
	layout := `{"pdf_info":[{"page_idx":0,"page_size":[1000,1000],"para_blocks":[{"type":"table","bbox":[100,100,900,300]},{"type":"table","bbox":[100,400,900,600],"blocks":[{"type":"table_caption","bbox":[100,310,900,335],"lines":[{"spans":[{"content":"Table 1: First"}]}]},{"type":"table_caption","bbox":[100,610,900,635],"lines":[{"spans":[{"content":"Table 2: Second"}]}]}]}]}]}`
	d, e := AdaptZIP(tableArchive(t, content, layout), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	if d.Blocks[0].Table.Number != "1" || d.Blocks[1].Table.Number != "2" || len(d.Blocks) != 4 {
		t.Fatalf("caption mapping incorrect: %+v", d.Blocks)
	}
	if d.Blocks[2].Type != "table_caption" || len(d.Blocks[2].BBox) != 4 {
		t.Fatal("missing caption source geometry")
	}
	if d.Blocks[0].ID != Digest("s:" + Revision + ":vlm:0")[:24] {
		t.Fatal("legacy block ID changed")
	}
}
func TestTableProjectionBoundsHostileSpans(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"table","page_idx":0,"table_body":"<table><tr><td rowspan='9999999' colspan='999999'>x</td><td>y</td></tr></table>"}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	tb := d.Blocks[0].Table
	if tb.Rows[0].Cells[0].RowSpan != 1 || tb.Rows[0].Cells[0].ColSpan > 100 || len(tb.Warnings) == 0 {
		t.Fatal("unbounded spans")
	}
}

func TestDuplicateTableNumbersDoNotLinkMentions(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"table","page_idx":0,"table_caption":["Table 1: A"]},{"type":"table","page_idx":1,"table_caption":["Table 1: B"]},{"type":"text","page_idx":0,"text":"See Table 1."}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	for _, b := range d.Blocks {
		if b.Table != nil && (len(b.Table.RelatedBlocks) != 0 || len(b.Table.Warnings) == 0) {
			t.Fatal("duplicate numbered table linked to paragraph")
		}
	}
}
func TestConflictingCaptionDirectionsStayUnverified(t *testing.T) {
	content := `[{"type":"table","page_idx":0,"bbox":[100,100,900,300],"table_caption":["Table 1: a"]},{"type":"table","page_idx":1,"bbox":[100,100,900,300],"table_caption":["Table 2: b"]}]`
	layout := `{"pdf_info":[{"page_idx":0,"page_size":[1000,1000],"para_blocks":[{"type":"table_caption","bbox":[100,310,900,330],"lines":[{"spans":[{"content":"Table 1: a"}]}]}]},{"page_idx":1,"page_size":[1000,1000],"para_blocks":[{"type":"table_caption","bbox":[100,70,900,90],"lines":[{"spans":[{"content":"Table 2: b"}]}]}]}]}`
	d, e := AdaptZIP(tableArchive(t, content, layout), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	for _, b := range d.Blocks {
		if b.Table.Number != "" || len(b.Table.RelatedBlocks) != 0 {
			t.Fatal("mixed caption positions guessed")
		}
	}
}
func TestTableGridBoundsAggregateSpans(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"table","page_idx":0,"table_body":"<table><tr><td colspan='99' rowspan='2'>a</td><td>b</td></tr><tr><td colspan='100'>c</td><td>d</td></tr></table>"}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	tb := d.Blocks[0].Table
	if len(tb.Rows[1].Cells) != 1 || tb.Rows[1].Cells[0].ColSpan != 1 || len(tb.Warnings) == 0 {
		t.Fatal("effective grid exceeds 100 columns")
	}
}
func TestSingleCaptionOnMultipleTablesWithoutGeometryIsUnverified(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"table","page_idx":0},{"type":"table","page_idx":0,"table_caption":["Table 1: May belong to the first table"]},{"type":"text","page_idx":0,"text":"See Table 1."}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	for _, b := range d.Blocks {
		if b.Table != nil && (b.Table.Number != "" || len(b.Table.RelatedBlocks) != 0) {
			t.Fatal("single caption assumed to belong to last table")
		}
	}
}

func TestParagraphCanCaptionOneTableAndMentionAnother(t *testing.T) {
	source := `[
        {"type":"table","page_idx":0,"table_caption":["Table 1: Compare Table 2"]},
        {"type":"table","page_idx":1,"table_caption":["Table 2: Ablation"]},
        {"type":"text","page_idx":0,"text":"<b>Table 1: Compare Table 2</b>"},
        {"type":"text","page_idx":1,"text":"Table 2, Table 1 and Tab. 2."},
        {"type":"formula","page_idx":1,"text":"Table 1"}
    ]`
	d, err := AdaptZIP(tableArchive(t, source, ""), "hash", "vlm")
	if err != nil {
		t.Fatal(err)
	}
	for i, relation := range []string{"caption", "mention"} {
		want := []TableRelation{{d.Blocks[2].ID, relation}, {d.Blocks[3].ID, "mention"}}
		if got := d.Blocks[i].Table.RelatedBlocks; !slices.Equal(got, want) {
			t.Errorf("table %d: got %+v, want %+v", i+1, got, want)
		}
	}
}

func TestWideOwnedTableCaptionKeepsOriginalPositionAndRomanNumber(t *testing.T) {
	content := `[{"type":"table","page_idx":0,"bbox":[391,342,606,422],"table_caption":["Table IV | Effort tiers."],"table_footnote":["Note: Values are presets."],"table_body":"<table><tr><td>A</td><td>B</td></tr></table>"},
		{"type":"text","page_idx":0,"text":"See Table IV for presets."}]`
	layout := `{"pdf_info":[{"page_idx":0,"page_size":[595,842],"para_blocks":[{"type":"table","bbox":[233,288,361,355],"blocks":[
		{"type":"table_caption","bbox":[67,251,525,279],"lines":[{"spans":[{"content":"Table IV | Effort tiers."}]}]},
		{"type":"table_body","bbox":[233,288,361,355]}
	]}]}]}`
	d, err := AdaptZIP(tableArchive(t, content, layout), "sha", "vlm")
	if err != nil {
		t.Fatal(err)
	}
	table := d.Blocks[0].Table
	if table.Number != "IV" || !slices.Equal(table.Captions, []string{"Table IV | Effort tiers."}) ||
		!slices.Equal(table.Footnotes, []string{"Note: Values are presets."}) || len(table.RelatedBlocks) != 2 {
		t.Fatalf("lost the wide caption or links: %+v", table)
	}
	caption := d.Blocks[2]
	if caption.BBox[0] != float64(67)/595 || table.RelatedBlocks[0].BlockID != caption.ID {
		t.Fatalf("lost caption source location: %+v", caption)
	}
}

func TestTableHeaderReviewRetainsCellsAndFlagsJoinedLabels(t *testing.T) {
	content := `[
		{"type":"table","page_idx":0,"table_body":"<table><tr><td rowspan='2'>Benchmark</td><td colspan='3'>Model A Model B Model C Max</td></tr><tr><td>Max</td><td>Max</td><td>Max</td></tr><tr><td>Score</td><td>1</td><td>2</td><td>3</td></tr></table>"},
		{"type":"table","page_idx":1,"table_body":"<table><tr><th colspan='3'>Evaluation score</th></tr><tr><th>Best</th><th>Mean</th><th>Worst</th></tr></table>"}
	]`
	d, err := AdaptZIP(tableArchive(t, content, ""), "sha", "vlm")
	if err != nil {
		t.Fatal(err)
	}
	a, b := d.Blocks[0].Table, d.Blocks[1].Table
	if !slices.Equal(a.HeaderReview, []int{1}) || a.Rows[0].Cells[1].ColSpan != 3 {
		t.Fatalf("ambiguous header should be identified without modifying source: %+v", a)
	}
	if len(b.HeaderReview) != 0 || b.Rows[0].Cells[0].ColSpan != 3 {
		t.Fatalf("legitimate merged header changed: %+v", b)
	}
}

func TestOwnedTableCaptionIsReservedBeforeGeometry(t *testing.T) {
	content := `[
		{"type":"table","page_idx":0,"bbox":[390,200,610,300],"table_caption":["Table 1: Narrow table"]},
		{"type":"table","page_idx":0,"bbox":[100,350,900,550]},
		{"type":"text","page_idx":0,"text":"See Table 1 and Table 2."}
	]`
	const layout = `{"pdf_info":[{"page_idx":0,"page_size":[1000,1000],"para_blocks":[
		{"type":"table","bbox":[390,200,610,300],"blocks":[
			{"type":"table_caption","bbox":[100,310,900,330],"lines":[{"spans":[{"content":"Table 1: Narrow table"}]}]}
		]},
		{"type":"table","bbox":[100,350,900,550]}
		%s
	]}]}`
	for _, tc := range []struct {
		name, extraCaption, secondNumber string
	}{
		{name: "only one source caption"},
		{
			name:         "unclaimed caption still matches by geometry",
			extraCaption: `,{"type":"table_caption","bbox":[100,560,900,580],"lines":[{"spans":[{"content":"Table 2: Wide table"}]}]}`,
			secondNumber: "2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := AdaptZIP(tableArchive(t, content, strings.Replace(layout, "%s", tc.extraCaption, 1)), "sha", "vlm")
			if err != nil {
				t.Fatal(err)
			}
			first, second, paragraph := doc.Blocks[0], doc.Blocks[1], doc.Blocks[2]
			if first.Table.Number != "1" || second.Table.Number != tc.secondNumber {
				t.Fatalf("wrong caption owners: narrow=%+v wide=%+v", first.Table, second.Table)
			}
			want := []TableRelation{{doc.Blocks[3].ID, "caption"}, {paragraph.ID, "mention"}}
			if !slices.Equal(first.Table.RelatedBlocks, want) || doc.Blocks[3].Page != 0 ||
				!slices.Equal(doc.Blocks[3].BBox, []float64{.10, .31, .90, .33}) {
				t.Fatalf("lost caption source or paragraph link: %+v, %+v", first.Table, doc.Blocks[3])
			}
			if tc.secondNumber == "" && (len(doc.Blocks) != 4 || len(second.Table.RelatedBlocks) != 0) {
				t.Fatalf("shared or duplicated caption: %+v", doc.Blocks)
			}
			if tc.secondNumber == "2" && (len(doc.Blocks) != 5 || doc.Blocks[4].ID == doc.Blocks[3].ID ||
				!slices.Equal(second.Table.RelatedBlocks, []TableRelation{{doc.Blocks[4].ID, "caption"}, {paragraph.ID, "mention"}})) {
				t.Fatalf("lost or duplicated independent caption: %+v", doc.Blocks)
			}
		})
	}
}
