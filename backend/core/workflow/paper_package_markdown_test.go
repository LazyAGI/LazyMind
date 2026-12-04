package workflow

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestPaperPackageMarkdownLocalizesRenderedImagesOnly(t *testing.T) {
	source := strings.Join([]string{
		"# Paper",
		"",
		"[Figure 1](#block-fig-1) and [the original][photo].",
		"",
		"<a id=\"block-fig-1\"></a>",
		"![First](/static-files/paper-charts/sha.svg \"Caption\")",
		"![Nested [brackets]](<https://example.com/photo\\(1\\).png> 'Keep title')",
		"![Repeated][photo] ![photo][] ![photo]",
		"",
		"> ![Multi-line](",
		"> <asset://another> \"Quote figure\"",
		"> )",
		"",
		"<div>",
		"<IMG data-example=' src=\"ignored\"' ",
		" SRC = \"https://example.com/other.png?a=1&amp;b=2\" alt='HTML'>",
		"</div>",
		"",
		"Another <img src=asset://another> inline.",
		"",
		"[photo]: /static-files/paper-charts/sha.svg 'Shared \"title\"'",
		"",
		"```md",
		"![First](/static-files/paper-charts/sha.svg \"Caption\")",
		"<img src=\"ignored\">",
		"```",
		"",
		"`![First](/static-files/paper-charts/sha.svg)` and <!-- <img src='ignored'> -->",
	}, "\n")
	paths := map[string]string{
		"/static-files/paper-charts/sha.svg":    "figures/001-chart.svg",
		"https://example.com/photo(1).png":      "figures/002-图 (v1).png",
		"asset://another":                       "figures/003-photo.png",
		"https://example.com/other.png?a=1&b=2": "figures/004-html.png",
	}
	document, references, err := paperPackageMarkdown(source, paths)
	if err != nil || references != "" {
		t.Fatalf("references=%q err=%v", references, err)
	}
	parts := strings.SplitN(source, "```md", 2)
	want := strings.NewReplacer(
		"![First](/static-files/paper-charts/sha.svg", "![First](figures/001-chart.svg",
		"<https://example.com/photo\\(1\\).png>", "<figures/002-%E5%9B%BE%20%28v1%29.png>",
		"![Repeated][photo]", "![Repeated](figures/001-chart.svg \"Shared &quot;title&quot;\")",
		"![photo][]", "![photo](figures/001-chart.svg \"Shared &quot;title&quot;\")",
		"![photo]\n", "![photo](figures/001-chart.svg \"Shared &quot;title&quot;\")\n",
		"<asset://another>", "<figures/003-photo.png>",
		"\"https://example.com/other.png?a=1&amp;b=2\"", "\"figures/004-html.png\"",
		"<img src=asset://another>", "<img src=figures/003-photo.png>",
	).Replace(parts[0]) + "```md" + parts[1]
	if document != want {
		t.Fatalf("document:\n%s\nwant:\n%s", document, want)
	}
	raw, _ := json.Marshal(document)
	images, _, err := documentImageReferences(raw)
	var resolved []string
	for _, image := range images {
		path, decodeErr := url.PathUnescape(image.Source)
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		resolved = append(resolved, path)
	}
	expected := []string{
		"figures/001-chart.svg", "figures/002-图 (v1).png", "figures/003-photo.png", "figures/004-html.png",
	}
	if err != nil || !reflect.DeepEqual(resolved, expected) {
		t.Fatalf("rendered images=%#v err=%v", resolved, err)
	}
}

func TestPaperPackageMarkdownReferencesUseManuscriptOrderAndBoundaries(t *testing.T) {
	const managed = "## References\n\n<a id=\"paper-ref-second\"></a>\n\n[1] Second.\n\n<a id=\"paper-ref-first\"></a>\n\n[2] First."
	for _, tt := range []struct {
		name, source, references string
		wantError                bool
	}{
		{
			name:       "program-managed",
			source:     "# Paper\n\nSee [\\[1\\]](#paper-ref-second).\n\n<a id=\"paper-references-start\"></a>\n\n" + managed + "\n\n<a id=\"paper-references-end\"></a>\n",
			references: managed + "\n",
		},
		{
			name:       "traditional section with appendix",
			source:     "# Paper\n\n## 参考文献\n\n[4] 保留原序号。\n\n## 附录\n\n其余正文。",
			references: "## 参考文献\n\n[4] 保留原序号。\n",
		},
		{
			name:       "older bold bibliography section",
			source:     "# Paper\n\n**Bibliography**\n\n- An existing citation.\n",
			references: "**Bibliography**\n\n- An existing citation.\n",
		},
		{
			name:       "setext bibliography section",
			source:     "# Paper\n\nReferences\n----------\n\n[1] Existing.",
			references: "References\n----------\n\n[1] Existing.\n",
		},
		{
			name:   "empty setext bibliography",
			source: "# Paper\n\nReferences\n----------\n",
		},
		{
			name:   "lookalikes in code",
			source: "# Paper\n\n```md\n## References\n<a id=\"paper-references-start\"></a>\n```\n\n`<a id=\"paper-references-end\"></a>`",
		},
		{
			name:      "broken generated boundaries",
			source:    "# Paper\n\n<a id=\"paper-references-start\"></a>\n\n" + managed,
			wantError: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			document, references, err := paperPackageMarkdown(tt.source, nil)
			if (err != nil) != tt.wantError || document != tt.source || references != tt.references {
				t.Fatalf("document=%q references=%q err=%v", document, references, err)
			}
		})
	}
}

func TestPaperPackageMarkdownLocalizesBibliographyImagesRelativeToEachFile(t *testing.T) {
	source := "# Paper\n\n## References\n\n![A facsimile][first]\n\n[first]: asset://one"
	document, references, err := paperPackageMarkdown(source, map[string]string{"asset://one": "figures/001-first.png"})
	if err != nil || !strings.Contains(document, "![A facsimile](figures/001-first.png)") ||
		!strings.Contains(references, "![A facsimile](../figures/001-first.png)") {
		t.Fatalf("document=%q references=%q err=%v", document, references, err)
	}
}

func TestPaperPackageMarkdownLocalizesResizedHTMLImageWithEntityLikeQuery(t *testing.T) {
	const remote = "https://example.test/image.png?id=1&copy=2"
	const local = "figures/001-image.png"
	const source = "# Paper\n\n<img width=\"80\" src=\"" + remote + "\" />"
	document, _, err := paperPackageMarkdown(source, map[string]string{remote: local})
	if want := strings.Replace(source, remote, local, 1); err != nil || document != want {
		t.Fatalf("document=%q want=%q err=%v", document, want, err)
	}
}

func TestPaperPackageMarkdownRejectsMissingImage(t *testing.T) {
	if _, _, err := paperPackageMarkdown("# Paper\n\n![Missing](missing.svg)", nil); err == nil {
		t.Fatal("archived paper with a missing image")
	}
}
