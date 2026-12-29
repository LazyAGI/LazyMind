package modelprovider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"lazymind/core/store"
)

func (s *chatGPTService) catalog(ctx context.Context, token string) ([]chatGPTModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.resource+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var catalog struct {
		Models []chatGPTModel `json:"models"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&catalog) != nil ||
		catalog.Models == nil {
		return nil, errors.New("could not load ChatGPT model catalog")
	}
	seen := make(map[string]bool)
	result := make([]chatGPTModel, 0, len(catalog.Models))
	for _, item := range catalog.Models {
		if item.Visibility != "list" || item.Slug == "" || len(item.Slug) > 512 || seen[item.Slug] {
			continue
		}
		seen[item.Slug] = true
		if item.Name == "" {
			item.Name = item.Slug
		}
		result = append(result, item)
	}
	return result, nil
}

func (s *chatGPTService) revoke(ctx context.Context, clientID, token string) bool {
	for _, delay := range []time.Duration{0, 250 * time.Millisecond, time.Second} {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
		resp, err := s.postForm(ctx, "/api/accounts/oauth/revoke", url.Values{
			"token": {token}, "token_type_hint": {"refresh_token"}, "client_id": {clientID},
		})
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode < 500 {
			return resp.StatusCode == http.StatusOK
		}
	}
	return false
}

func (s *chatGPTService) grantForKey(key string) chatGPTRuntimeGrant {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.grants[key]
}

func (s *chatGPTService) inferenceToken(ctx context.Context, key, model, rejected string) (string, error) {
	grant := s.grantForKey(key)
	if grant.user == "" {
		return "", errChatGPTSignInRequired
	}
	lock := s.profileLock(grant.user)
	lock.Lock()
	defer lock.Unlock()
	// The owner may have switched accounts while we waited for a refresh.
	if s.grantForKey(key) != grant {
		return "", errChatGPTSignInRequired
	}
	profiles, err := s.load(grant.user)
	if err != nil {
		return "", err
	}
	account, ok := profiles.Accounts[grant.client]
	if !ok || profiles.Active != grant.client || !account.connected() {
		return "", errChatGPTSignInRequired
	}
	allowed := false
	for _, item := range account.Models {
		if model == item.Slug {
			allowed = true
			break
		}
	}
	if !allowed || account.HiddenModels[model] {
		return "", errors.New("model is unavailable for this ChatGPT account")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// A late 401 from an older request must not invalidate a new session.
	if rejected != "" && rejected == account.Tokens.Access {
		account.Tokens.Access = ""
	}
	account, err = s.renewLocked(ctx, store.DB(), grant.user, &profiles, account)
	return account.Tokens.Access, err
}

func normalizeChatGPTRequest(body map[string]any) error {
	input, ok := body["input"].([]any)
	if inputText, isText := body["input"].(string); isText {
		input, ok = []any{map[string]any{"role": "user", "content": inputText}}, true
	}
	if !ok || len(input) == 0 {
		return errors.New("ChatGPT Plan requires an input array")
	}
	for _, value := range input {
		if item, ok := value.(map[string]any); ok {
			if role, _ := item["role"].(string); role == "system" {
				item["role"] = "developer"
			}
		}
	}
	body["input"], body["store"], body["stream"] = input, false, true
	for _, name := range strings.Fields("background conversation max_output_tokens max_tool_calls metadata moderation multi_agent previous_response_id prompt prompt_cache_retention safety_identifier temperature top_logprobs top_p truncation user") {
		delete(body, name)
	}
	if include, ok := body["include"].([]any); ok {
		clean := include[:0]
		for _, value := range include {
			if tag, ok := value.(string); ok && tag != "message.output_text.logprobs" {
				clean = append(clean, value)
			}
		}
		body["include"] = clean
	}
	return namespaceChatGPTTools(body)
}

func namespaceChatGPTTools(body map[string]any) error {
	const namespace = "lazymind"
	tools, _ := body["tools"].([]any)
	functions := make([]any, 0, len(tools))
	grouped := make([]any, 0, len(tools))
	names := make(map[string]bool)
	for _, value := range tools {
		tool, ok := value.(map[string]any)
		if !ok {
			return errors.New("invalid ChatGPT Plan tool")
		}
		kind, _ := tool["type"].(string)
		switch kind {
		case "function", "custom":
			name, ok := tool["name"].(string)
			if !ok || name == "" {
				return errors.New("invalid ChatGPT Plan tool name")
			}
			delete(tool, "programmatic_tool_calling")
			names[name] = true
			functions = append(functions, tool)
		case "namespace", "web_search", "web_search_preview":
			grouped = append(grouped, tool)
		default:
			return errors.New("unsupported ChatGPT Plan tool")
		}
	}
	if len(functions) != 0 {
		grouped = append(grouped, map[string]any{
			"type": "namespace", "name": namespace, "description": "Tools provided by LazyMind", "tools": functions,
		})
		body["tools"] = grouped
		if choice, ok := body["tool_choice"].(map[string]any); ok {
			if name, ok := choice["name"].(string); ok && names[name] && choice["namespace"] == nil {
				choice["namespace"] = namespace
			}
		}
		// Chat-format history only retains the function name and call ID.
		// Restore the namespace of our tools when replaying that history.
		input, _ := body["input"].([]any)
		for _, value := range input {
			item, _ := value.(map[string]any)
			name, _ := item["name"].(string)
			if item["type"] == "function_call" && names[name] && item["namespace"] == nil {
				item["namespace"] = namespace
			}
		}
	}
	return nil
}

func chatGPTResponseError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (s *chatGPTService) responses(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || key == "" || r.Header.Get("Origin") != "" {
		chatGPTResponseError(w, 401, "chatgpt_sign_in_required", "ChatGPT sign-in required")
		return
	}
	defer r.Body.Close()
	var body map[string]any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil || body == nil {
		chatGPTResponseError(w, 400, "invalid_request", "Invalid Responses request")
		return
	}
	model, _ := body["model"].(string)
	stream, _ := body["stream"].(bool)
	if err := normalizeChatGPTRequest(body); err != nil {
		chatGPTResponseError(w, 400, "invalid_request", err.Error())
		return
	}
	payload, err := json.Marshal(body)
	if err != nil {
		chatGPTResponseError(w, 400, "invalid_request", "Invalid Responses request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	resp, err := s.requestInference(ctx, key, model, payload)
	if errors.Is(err, errChatGPTSignInRequired) {
		chatGPTResponseError(w, 401, "chatgpt_sign_in_required", "Reconnect your account in the ChatGPT Plan supplier")
		return
	}
	if err != nil {
		chatGPTResponseError(w, 502, "chatgpt_plan_unavailable", "ChatGPT request failed")
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Cache-Control", "no-store")
	for _, header := range []string{"X-Request-Id", "Retry-After"} {
		if value := resp.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
		return
	}
	relayChatGPTResponse(w, resp.Header.Get("Content-Type"), resp.Body, stream)
}

func relayChatGPTResponse(w http.ResponseWriter, contentType string, body io.Reader, stream bool) {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if contentType == "" || mediaType == "text/plain" || mediaType == "application/octet-stream" {
		// The subscription endpoint can omit Content-Type. Peek only far
		// enough to identify an SSE field and replay the entire first event.
		reader := bufio.NewReader(body)
		prefix, _ := reader.Peek(len("event:"))
		if bytes.HasPrefix(prefix, []byte("event:")) || bytes.HasPrefix(prefix, []byte("data:")) ||
			bytes.HasPrefix(prefix, []byte(":")) {
			mediaType = "text/event-stream"
		}
		body = reader
	}
	if mediaType != "text/event-stream" {
		chatGPTResponseError(w, 502, "chatgpt_invalid_response", "ChatGPT did not return a Responses stream")
		return
	}
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(flushingChatGPTWriter{w}, body)
		return
	}
	writeChatGPTFinalResponse(w, body)
}

// Retry only a rejected bearer, once and before any output has been accepted.
func (s *chatGPTService) requestInference(ctx context.Context, key, model string, payload []byte) (*http.Response, error) {
	rejected := ""
	for {
		token, err := s.inferenceToken(ctx, key, model, rejected)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.resource+"/responses", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		resp, err := s.client.Do(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized {
			return resp, err
		}
		if rejected != "" {
			s.noteRejectedToken(key, token)
			return resp, nil
		}
		resp.Body.Close()
		rejected = token
	}
}

// A second rejection warrants a prompt, but only the token endpoint can
// confirm revocation. A late rejection must not affect a newer login.
func (s *chatGPTService) noteRejectedToken(key, token string) {
	grant := s.grantForKey(key)
	if grant.user == "" {
		return
	}
	lock := s.profileLock(grant.user)
	lock.Lock()
	defer lock.Unlock()
	profiles, err := s.load(grant.user)
	if err == nil && s.grantForKey(key) == grant && profiles.Active == grant.client && profiles.Accounts[grant.client].Tokens.Access == token {
		s.setResult(grant.user, "reauthorize")
	}
}

type flushingChatGPTWriter struct{ http.ResponseWriter }

func (w flushingChatGPTWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if err == nil {
		_ = http.NewResponseController(w.ResponseWriter).Flush()
	}
	return n, err
}

// The local Responses adapter also supports callers that expect one JSON response.
func writeChatGPTFinalResponse(w http.ResponseWriter, body io.Reader) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type     string          `json:"type"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		switch event.Type {
		case "response.completed":
			if len(event.Response) != 0 && string(event.Response) != "null" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(event.Response)
				return
			}
		case "response.failed":
			var failure struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			if json.Unmarshal(event.Response, &failure) == nil && failure.Error.Code != "" {
				status := http.StatusBadGateway
				if failure.Error.Code == "subscription_sharing_usage_limit_exceeded" {
					status = http.StatusTooManyRequests
				}
				chatGPTResponseError(w, status, failure.Error.Code, failure.Error.Message)
				return
			}
		case "response.incomplete", "error":
			chatGPTResponseError(w, 502, "chatgpt_incomplete", "ChatGPT did not complete the response")
			return
		}
	}
	chatGPTResponseError(w, 502, "chatgpt_incomplete", "ChatGPT stream ended before completion")
}
