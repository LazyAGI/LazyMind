package externalcapability

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"lazymind/core/capability"
	"lazymind/core/common/orm"
)

func TestExternalModelResponsesProtocol(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/prefix/v1/responses" || r.Header.Get("Authorization") != "Bearer test-handle" {
			t.Errorf("unexpected model request: %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Model           string                            `json:"model"`
			Input           []capability.ExternalModelMessage `json:"input"`
			Stream          *bool                             `json:"stream"`
			Store           *bool                             `json:"store"`
			MaxOutputTokens int                               `json:"max_output_tokens"`
			Messages        json.RawMessage                   `json:"messages"`
			MaxTokens       json.RawMessage                   `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != "Qwen/Qwen3.8-Flash-Next" || body.Stream == nil || *body.Stream || body.Store == nil || *body.Store ||
			body.Messages != nil || body.MaxTokens != nil || body.MaxOutputTokens != 128 ||
			len(body.Input) != 2 || body.Input[1].Content != "question" {
			t.Error("expected a non-streaming Responses request with the authorized model and input")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[
			{"type":"reasoning","encrypted_content":"opaque"},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello "},{"type":"output_text","text":"there"}]}
		],"usage":{"input_tokens":11,"output_tokens":2,"total_tokens":13}}`)
	}))
	defer server.Close()
	db := testDB(t)
	seedModel(t, db, server.URL+"/prefix/v1/", "test-handle")
	if err := db.Model(&orm.UserModelProvider{}).Where("id = ?", "provider-1").
		Update("request_config", `{"default_protocol":"openai-responses"}`).Error; err != nil {
		t.Fatal(err)
	}
	svc := New(db, server.Client())
	call := capability.InvocationContext{Principal: capability.Principal{UserID: "user-1"}, ExternalAgent: "codex", InvocationID: "responses"}
	input := capability.InvokeExternalModelInput{ModelID: "model-1", MaxTokens: 128,
		Messages: []capability.ExternalModelMessage{{Role: "system", Content: "instruction"}, {Role: "user", Content: "question"}}}
	result, err := svc.InvokeExternalModel(context.Background(), call, input)
	if err != nil || result.ID != "resp_1" || result.Content != "hello there" || result.FinishReason != "stop" ||
		result.Usage != (capability.ExternalModelUsage{PromptTokens: 11, CompletionTokens: 2, TotalTokens: 13}) {
		t.Fatalf("unexpected model result: %+v, err=%v", result, err)
	}
	var audit orm.ExternalCapabilityInvocation
	if err := db.Take(&audit).Error; err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(audit)
	if strings.Contains(string(record), "opaque") || strings.Contains(string(record), "test-handle") {
		t.Fatal("private provider fields reached the audit")
	}
	if err := db.Model(&orm.UserModelProviderGroup{}).Where("id = ?", "group-1").Update("create_user_id", "user-2").Error; err != nil {
		t.Fatal(err)
	}
	call.InvocationID = "mismatched-owner"
	if _, err := svc.InvokeExternalModel(context.Background(), call, input); err == nil || calls.Load() != 1 {
		t.Fatal("a model must not use another user's provider group")
	}
}

func TestModelResponsesExposeOnlyUsableAssistantText(t *testing.T) {
	const textOutput = `"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial"}]}]`
	result, err := decodeModelResponse([]byte(`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},`+textOutput+`}`), "model")
	if err != nil || result.Content != "partial" || result.FinishReason != "length" {
		t.Fatalf("unexpected limited output: %+v %v", result, err)
	}
	for _, raw := range []string{
		`{"status":"failed","error":{"message":"private"},` + textOutput + `}`,
		`{"status":"incomplete","incomplete_details":{"reason":"content_filter"},` + textOutput + `}`,
		`{"status":"completed","output":[{"type":"reasoning","content":[{"type":"output_text","text":"private"}]}]}`,
		`{"status":"completed","output":[{"type":"message","role":"user","content":[{"type":"output_text","text":"private"}]}]}`,
		`{"status":"completed","output":[]}`,
		`invalid`,
	} {
		result, err := decodeModelResponse([]byte(raw), "model")
		if code, ok := capability.CodeOf(err); !ok || code != capability.Unavailable || strings.Contains(err.Error(), "private") || result.Content != "" {
			t.Fatalf("expected a sanitized model failure, got %+v %v", result, err)
		}
	}
}
