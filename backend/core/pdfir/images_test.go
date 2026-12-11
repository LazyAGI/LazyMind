package pdfir

import (
	"strings"
	"testing"
)

func TestImageCaptionsRemainSafeAndLinkExplicitMentions(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"image","page_idx":0,"bbox":[100,100,900,500],"image_caption":["Figure 1. <b>Architecture</b><script>bad()</script>"],"image_footnote":["A note"]},{"type":"text","page_idx":0,"text":"Figure 1 illustrates the method."}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	b := d.Blocks[0]
	if b.Image == nil || b.Image.Number != "1" || len(b.Image.RelatedBlocks) != 1 || b.Image.RelatedBlocks[0].BlockID != d.Blocks[1].ID || strings.Contains(b.Image.Captions[0], "bad") {
		t.Fatalf("bad image projection: %+v", b.Image)
	}
	if b.ID != Digest("s:" + Revision + ":vlm:0")[:24] {
		t.Fatal("source ID changed")
	}
}
func TestImageProjectionDoesNotAssignMultipleFigureNumbers(t *testing.T) {
	d, e := AdaptZIP(tableArchive(t, `[{"type":"image","page_idx":0,"image_caption":["Figure 1. First","Figure 2. Second"]},{"type":"text","page_idx":0,"text":"Figure 1 and Figure 2."}]`, ""), "s", "vlm")
	if e != nil {
		t.Fatal(e)
	}
	if d.Blocks[0].Image.Number != "" || len(d.Blocks[0].Image.Captions) != 0 || len(d.Blocks[0].Image.RelatedBlocks) != 0 {
		t.Fatal("ambiguous figure labels were assigned")
	}
}

func TestChartProjectionRetainsSourceTypeAndOwnedCaption(t *testing.T) {
	const content = `[
		{"type":"chart","page_idx":0,"bbox":[100,100,450,350],"chart_caption":["(a)"]},
		{"type":"chart","page_idx":0,"bbox":[500,100,900,350],"chart_caption":["(b)","Figure 1 | Measurements"],"chart_footnote":["Higher is better."]},
		{"type":"image","page_idx":1,"bbox":[100,100,900,500],"image_caption":["Figure 2 | Architecture"]}
	]`
	d, err := AdaptZIP(tableArchive(t, content, ""), "s", "vlm")
	if err != nil {
		t.Fatal(err)
	}
	a, b, image := d.Blocks[0], d.Blocks[1], d.Blocks[2]
	if a.Type != "chart" || a.Image == nil || len(a.Image.Captions) != 0 || len(a.Image.Warnings) != 1 {
		t.Fatalf("panel marker must not certify a caption: %+v", a)
	}
	if b.Type != "chart" || b.ID != Digest("s:" + Revision + ":vlm:1")[:24] || b.Image == nil ||
		b.Image.Number != "1" || b.Image.Captions[0] != "Figure 1 | Measurements" || b.Image.Footnotes[0] != "Higher is better." {
		t.Fatalf("lost the chart's identity or caption: %+v", b)
	}
	if image.Image == nil || image.Image.Number != "2" {
		t.Fatalf("image projection regressed: %+v", image)
	}
}
