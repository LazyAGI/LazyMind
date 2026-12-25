package modelprovider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func TestChatGPTStreamContentType(t *testing.T) {
	const data = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	const events = "event: response.completed\n" + data
	for _, tc := range []struct {
		name, contentType, body string
		ok                      bool
	}{
		{"typed", "text/event-stream", events, true},
		{"parameters", "Text/Event-Stream; charset=utf-8", data, true},
		{"missing with event", "", events, true},
		{"missing with data", "", data, true},
		{"comment", "", ": keepalive\n\n" + events, true},
		{"generic text", "text/plain; charset=utf-8", events, true},
		{"binary default", "application/octet-stream", data, true},
		{"empty", "", "", false},
		{"unknown", "", "short", false},
		{"html", "", "<html>event: response.completed</html>", false},
		{"json error", "application/json", `{"error":"failure"}`, false},
		{"conflicting type", "text/html", events, false},
		{"wrong subtype", "text/event-stream-broken", events, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			relayChatGPTResponse(w, tc.contentType, iotest.OneByteReader(strings.NewReader(tc.body)), true)
			if !tc.ok {
				if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "chatgpt_invalid_response") {
					t.Fatalf("unexpected invalid response: %d %q", w.Code, w.Body.String())
				}
				return
			}
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" || !w.Flushed || w.Body.String() != tc.body {
				t.Fatalf("stream changed: %d %q", w.Code, w.Body.String())
			}
			final := httptest.NewRecorder()
			relayChatGPTResponse(final, tc.contentType, strings.NewReader(tc.body), false)
			if final.Code != http.StatusOK || final.Body.String() != `{"status":"completed","output":[]}` {
				t.Fatalf("expected final response: %d %q", final.Code, final.Body.String())
			}
		})
	}
}

func TestChatGPTUnlabelledFailureIsNotACompletion(t *testing.T) {
	const events = "event: response.failed\ndata: " + `{"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limit"}}}` + "\n\n"
	w := httptest.NewRecorder()
	relayChatGPTResponse(w, "", strings.NewReader(events), false)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "subscription_sharing_usage_limit_exceeded") {
		t.Fatalf("quota error lost: %d %q", w.Code, w.Body.String())
	}
}

func TestChatGPTToolHistoryNamespace(t *testing.T) {
	var body map[string]any
	if err := json.Unmarshal([]byte(`{
		"tools":[{"type":"function","name":"lookup"}],
		"tool_choice":{"type":"function","name":"lookup"},
		"input":[
			{"type":"function_call","name":"lookup","call_id":"c1","arguments":"{}"},
			{"type":"function_call_output","call_id":"c1","output":"value"},
			{"type":"function_call","name":"lookup","namespace":"other"},
			{"type":"function_call","name":"another"}
		]
	}`), &body); err != nil {
		t.Fatal(err)
	}
	if err := normalizeChatGPTRequest(body); err != nil {
		t.Fatal(err)
	}
	input := body["input"].([]any)
	if body["tool_choice"].(map[string]any)["namespace"] != "lazymind" || input[0].(map[string]any)["namespace"] != "lazymind" ||
		input[1].(map[string]any)["namespace"] != nil || input[1].(map[string]any)["call_id"] != "c1" ||
		input[2].(map[string]any)["namespace"] != "other" || input[3].(map[string]any)["namespace"] != nil {
		t.Fatalf("incorrectly scoped tool history: %v", body)
	}
}
