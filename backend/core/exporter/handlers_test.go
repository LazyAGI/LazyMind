package exporter

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"lazymind/core/common"
)

func exporterRequest(method, path string) *http.Request {
	request := httptest.NewRequest(method, path, nil)
	return mux.SetURLVars(request, map[string]string{"provider_id": htmlPresentationProviderID})
}

func decodeCapabilities(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response common.APIResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data, ok := response.Data.(map[string]any)
	if !ok {
		t.Fatalf("unexpected data: %#v", response.Data)
	}
	return data
}

func editableFormat(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	formats, ok := data["formats"].([]any)
	if !ok {
		t.Fatalf("formats = %#v", data["formats"])
	}
	for _, raw := range formats {
		format, _ := raw.(map[string]any)
		if format["id"] == "editable-pptx" {
			return format
		}
	}
	t.Fatal("editable-pptx capability missing")
	return nil
}

func TestHTMLPresentationCapabilitiesComeFromChat(t *testing.T) {
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workflow/ppt/capabilities" {
			http.Error(w, "unexpected upstream path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"editable_pptx":true}`))
	}))
	defer chat.Close()

	t.Setenv("LAZYMIND_RUNTIME_MODE", "container")
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", chat.URL)
	recorder := httptest.NewRecorder()
	Capabilities(recorder, exporterRequest(http.MethodGet, "/exporters/html-presentation:capabilities"))

	data := decodeCapabilities(t, recorder)
	if data["provider_id"] != htmlPresentationProviderID {
		t.Fatalf("provider_id = %#v", data["provider_id"])
	}
	if available, _ := editableFormat(t, data)["available"].(bool); !available {
		t.Fatal("editable-pptx should be available")
	}
}

func TestHTMLPresentationCapabilitiesDoNotRedirectToSettings(t *testing.T) {
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_RUNTIME_ROOT", t.TempDir())
	recorder := httptest.NewRecorder()
	Capabilities(recorder, exporterRequest(http.MethodGet, "/exporters/html-presentation:capabilities"))

	format := editableFormat(t, decodeCapabilities(t, recorder))
	if available, _ := format["available"].(bool); available {
		t.Fatal("editable-pptx should be unavailable")
	}
	if _, exists := format["dependency"]; exists {
		t.Fatalf("automatic export preparation must not direct users to settings: %#v", format)
	}
}

func TestExportPreparationFailureStaysInRequestAndCanRetry(t *testing.T) {
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_RUNTIME_ROOT", t.TempDir())
	t.Setenv("LAZYMIND_NODE_EXECUTABLE", "/nonexistent/presentation-node")
	for attempt := 0; attempt < 2; attempt++ {
		recorder := httptest.NewRecorder()
		Export(recorder, exporterRequest(http.MethodPost, "/exporters/html-presentation:export"))
		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Location") != "" {
			t.Fatal("preparation failure must not navigate away")
		}
	}
}

func TestFinalPPTXReviewResponsePreservesFallbackBytesAndStatus(t *testing.T) {
	for _, quality := range []string{"needs_revision", "unavailable", "passed", "legacy"} {
		t.Run(quality, func(t *testing.T) {
			file := bytes.Repeat([]byte("PK\x00retained-final-pptx\xff"), 300)
			requestBody := `{"content_base64":"native-bytes","filename":"native.pptx"}`
			status := http.StatusUnprocessableEntity
			if quality == "passed" || quality == "unavailable" {
				status = http.StatusOK
			}
			upstreamStatus := status
			if quality == "legacy" {
				upstreamStatus = http.StatusOK
			}
			chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/workflow/ppt/export" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				raw, _ := io.ReadAll(r.Body)
				if string(raw) != requestBody {
					t.Errorf("input bytes changed: %s", raw)
				}
				w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.presentationml.presentation")
				w.Header().Set("Content-Disposition", `attachment; filename="native.pptx"`)
				if quality != "legacy" {
					w.Header().Set("X-LazyMind-Pptx-Quality", quality)
					w.Header().Set("X-LazyMind-Pptx-Sha256", strings.Repeat("a", 64))
					w.Header().Set("X-LazyMind-Pptx-Review-Cost", `{"render_calls":1,"model_requests":0}`)
					w.Header().Set("X-Pptx-Readability-Choice", "available")
					w.Header().Set("X-Pptx-Continuation-Pages", "3")
				}
				w.WriteHeader(upstreamStatus)
				_, _ = w.Write(file)
			}))
			defer chat.Close()
			// Checking an existing final file must not require installing the HTML
			// converter, even when the native runtime lacks that optional bundle.
			t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
			t.Setenv("LAZYMIND_RUNTIME_ROOT", t.TempDir())
			t.Setenv("LAZYMIND_NODE_EXECUTABLE", "/nonexistent/presentation-node")
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", chat.URL)
			request := exporterRequest(http.MethodPost, "/exporters/html-presentation:export?review_only=true")
			request.Body = io.NopCloser(strings.NewReader(requestBody))
			recorder := httptest.NewRecorder()
			Export(recorder, request)
			if recorder.Code != status || !bytes.Equal(recorder.Body.Bytes(), file) {
				t.Fatalf("fallback changed: status=%d bytes=%d", recorder.Code, recorder.Body.Len())
			}
			if quality == "legacy" {
				if recorder.Header().Get("X-LazyMind-Pptx-Quality") != "unavailable" ||
					recorder.Header().Get("X-LazyMind-Pptx-Review-Cost") != "" {
					t.Fatal("missing review must stay unknown, not accepted or priced as free")
				}
				return
			}
			for _, header := range []string{"X-LazyMind-Pptx-Quality", "X-LazyMind-Pptx-Sha256", "X-LazyMind-Pptx-Review-Cost", "X-Pptx-Readability-Choice", "X-Pptx-Continuation-Pages"} {
				if recorder.Header().Get(header) == "" || !strings.Contains(recorder.Header().Get("Access-Control-Expose-Headers"), header) {
					t.Fatalf("review metadata not accessible to panel: %s", header)
				}
			}
		})
	}
}
