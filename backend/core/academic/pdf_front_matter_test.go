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
