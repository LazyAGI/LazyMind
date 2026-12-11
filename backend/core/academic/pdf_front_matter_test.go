package academic

import (
	"net/http/httptest"
	"strings"
	"testing"

	"lazymind/core/doc"
)

func TestFrontMatterSampleKeepsTheFirstFourPagesInPrintOrder(t *testing.T) {
	blocks := []doc.DocumentLayoutBlock{
		{Page: 5, Text: "later pages"}, {Page: 2, Text: "journal masthead"},
		{Page: 1, Text: "title"}, {Page: 1, Text: "byline"}, {Page: 3, Text: "third"}, {Page: 4, Text: "fourth"},
	}
	if got := frontMatterSample("raw", blocks); got != "title\nbyline\fjournal masthead\fthird\ffourth" {
		t.Fatalf("front matter %q", got)
	}
}

func TestFrontMatterSampleExcludesLaterPagesWhenLayoutIsSparse(t *testing.T) {
	blocks := []doc.DocumentLayoutBlock{{Page: 2, Text: "masthead"}, {Page: 17, Text: "cited title"}}
	if got := frontMatterSample("raw", blocks); got != "masthead" {
		t.Fatalf("sparse front matter %q", got)
	}
	if got := frontMatterSample("one\ftwo\fthree\ffour\fcited title", nil); got != "one\ftwo\fthree\ffour" {
		t.Fatalf("plain text front matter %q", got)
	}
}

func TestFrontMatterSampleStopsAtBibliographyBeforeTruncation(t *testing.T) {
	first := strings.Repeat("字", 8200) + "\n参考文献：\nfirst citation"
	blocks := []doc.DocumentLayoutBlock{{Page: 1, Text: first}, {Page: 2, Text: "continued citations"}}
	if got := frontMatterSample("", blocks); got != strings.Repeat("字", 7999) {
		t.Fatal("page after clipped reference heading was included")
	}
	if got := frontMatterSample("Title\fBibliography\nCited work", nil); strings.Contains(got, "Cited work") {
		t.Fatal("plain text bibliography was included")
	}
}

func TestMetadataPreviewRejectsMissingInputBeforeCallingModel(t *testing.T) {
	for _, body := range []string{`{"dataset_id":"papers","text":""}`, `{"dataset_id":"papers","page_images":["x","y","z"]}`} {
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		request.Header.Set("X-User-Id", "reader")
		response := httptest.NewRecorder()
		RecognizePDFMetadata(response, request)
		if response.Code != 400 {
			t.Fatalf("%s -> %d", body, response.Code)
		}
	}
}
