package doc

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"lazymind/core/common"
	"lazymind/core/log"
)

func TestParseSubmissionMessageOnlyReadsDiagnosticFields(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"doc server conflict", `{"code":409,"msg":"kb has no algorithm binding: private-kb","data":{"biz_code":"E_STATE_CONFLICT"}}`, missingAlgorithmMessage},
		{"nested conflict", `{"message":"Request rejected","data":{"detail":"kb has no algorithm binding: private-kb"}}`, missingAlgorithmMessage},
		{"missing source", `{"msg":"file not found: /private-source/test.pdf"}`, missingProcessingFileMessage},
		{"nested cause", `{"message":"no tasks submitted successfully","detail":{"message":"Reader unavailable","input":"private-document"}}`, "Reader unavailable"},
		{"validation", `{"detail":[{"loc":["body","ocr_config"],"input":{"ocr_auth":{"mineru":["private-key"]}},"msg":"Invalid OCR configuration"}]}`, "Invalid OCR configuration"},
		{"input is not diagnosis", `{"detail":[{"input":"kb has no algorithm binding: private-kb","msg":"Invalid document"}]}`, "Invalid document"},
		{"no diagnostic fields", `{"data":{"input":"private-document","api_key":"private-key"}}`, submissionReasonMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &common.HTTPError{StatusCode: 409, Message: "private-truncated-upstream-summary", Body: []byte(tc.body)}
			if got := parseSubmissionMessage(err); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if got := SafeProcessingMessage(tc.body); strings.Contains(got, "private-") {
				t.Fatalf("persisted diagnostic leaked: %s", got)
			}
		})
	}
}

func TestStoredDiagnosticRejectsCredentialEchoes(t *testing.T) {
	for _, raw := range []string{
		"Reader rejected request Authorization: Basic private-token",
		"Reader rejected request sk-private-key",
		`Reader rejected request {"ocr_auth":{"mineru":["private-a","private-b"]}}`,
		`[{"input":{"mineru":"private-value"},"msg":"Reader rejected request"}]`,
		`[   {"input":"private-value","msg":"Reader rejected request"}]`,
		`[{"input":{"mineru":"private-truncated`,
	} {
		if got := SafeProcessingMessage(raw); got == "" || strings.Contains(got, "private-") {
			t.Errorf("unsafe diagnostic: %q", got)
		}
	}
}

func TestParseSubmissionLogsOmitRequestsResponsesAndCredentials(t *testing.T) {
	var logs bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = prev })
	t.Setenv("LAZYMIND_DOCUMENT_SERVICE_URL", "http://private-user:private-password@doc.test")
	status := http.StatusOK
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if status != http.StatusOK {
			return status, `{"msg":"private-upstream-error"}`
		}
		return status, `{"data":{"items":[{"task_id":"task","metadata":{"file":"private-response"}}],"task_ids":["task"]}}`
	})
	for _, status = range []int{http.StatusOK, http.StatusConflict} {
		_, err := callExternalAddDocsContext(t.Context(), addRequest{
			Items:       []addFileItem{{FilePath: "/private-file.pdf", Metadata: map[string]any{"name": "private-name"}}},
			ModelConfig: map[string]any{"api_key": "private-key"},
			OCRConfig:   map[string]any{"ocr_auth": map[string]any{"mineru": []string{"private-ocr"}}},
		})
		if (err == nil) != (status == http.StatusOK) {
			t.Fatalf("add status %d, err %v", status, err)
		}
		_, err = callExternalReparseDocs(httptest.NewRequest("POST", "/", nil), reparseRequest{DocIDs: []string{"doc"}})
		if (err == nil) != (status == http.StatusOK) {
			t.Fatalf("reparse status %d, err %v", status, err)
		}
	}
	if strings.Contains(logs.String(), "private-") || strings.Count(logs.String(), `"http_status":409`) != 2 {
		t.Fatalf("unsafe or missing submission logs: %s", logs.String())
	}
}
