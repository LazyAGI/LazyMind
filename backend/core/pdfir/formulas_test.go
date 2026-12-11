package pdfir

import (
	"strings"
	"testing"
)

func TestFormulaStudyProjectionKeepsRawBlocksAndPairsOnlyAProvenRow(t *testing.T) {
	const content = `[
		{"type":"equation","page_idx":0,"bbox":[200,100,340,118],"latex":"x = h(y)"},
		{"type":"equation","page_idx":0,"bbox":[500,100,780,118],"latex":"\\text { Coefficients, contraction over } n d\\tag{4}"},
		{"type":"equation","page_idx":0,"bbox":[200,130,340,150],"latex":"y = z"},
		{"type":"equation","page_idx":0,"bbox":[500,130,780,150],"latex":"w = v\\tag{8}"},
		{"type":"equation","page_idx":1,"bbox":[200,100,340,118],"latex":"\\text { Input mixing, contraction over } n\\tag{5}"},
		{"type":"equation","page_idx":2,"bbox":[200,110,800,150],"latex":"\\begin{array}{c} x=1 \\\\ \\qquad \\qend{array}"},
		{"type":"equation","page_idx":3,"bbox":[200,110,800,150],"latex":"\\begin{aligned}x&=1\\\\ y&=2\\end{aligned}"}
	]`
	d, err := AdaptZIP(tableArchive(t, content, ""), "s", "vlm")
	if err != nil {
		t.Fatal(err)
	}
	anchor, note := d.Blocks[0], d.Blocks[1]
	if anchor.Latex != "x = h(y)" || note.Type != "formula" || anchor.ID != Digest("s:" + Revision + ":vlm:0")[:24] ||
		anchor.FormulaStudy == nil || !strings.Contains(anchor.FormulaStudy.Latex, `\tag{4}`) ||
		anchor.FormulaStudy.BBox[2] != 0.78 || note.FormulaStudy == nil || note.FormulaStudy.CombinedInto != anchor.ID {
		t.Fatalf("formula association changed source or lost its label: %+v %+v", anchor, note)
	}
	for _, i := range []int{2, 3, 4, 6} {
		if d.Blocks[i].FormulaStudy != nil {
			t.Errorf("independent or complete formula was altered at index %d", i)
		}
	}
	if f := d.Blocks[5].FormulaStudy; f == nil || !f.Incomplete || f.Latex != "" {
		t.Fatalf("malformed extraction was not disclosed: %+v", f)
	}
}

func TestFormulaStudyRecoversRetainedMultilineWithSameSource(t *testing.T) {
	const content = `[{"type":"equation","page_idx":0,"bbox":[200,100,800,150],"latex":"\\begin{aligned}x&=1\\\\"}]`
	const layout = `{"pdf_info":[{"page_idx":0,"page_size":[1000,1000],"para_blocks":[
		{"type":"interline_equation","bbox":[200,100,800,150],"lines":[{"spans":[{"type":"interline_equation","content":"\\begin{aligned}x&=1\\\\ y&=2\\end{aligned}"}]}]},
		{"type":"interline_equation","bbox":[200,300,800,350],"lines":[{"spans":[{"type":"interline_equation","content":"\\begin{aligned}x&=1\\\\ z&=3\\end{aligned}"}]}]}
	]}]}`
	d, err := AdaptZIP(tableArchive(t, content, layout), "s", "vlm")
	if err != nil {
		t.Fatal(err)
	}
	b := d.Blocks[0]
	if f := b.FormulaStudy; f == nil || f.Incomplete || !strings.Contains(f.Latex, "y&=2") || strings.Contains(f.Latex, "z&=3") || strings.Contains(b.Latex, "y") {
		t.Fatalf("retained second line not restored safely: %+v", f)
	}
}
