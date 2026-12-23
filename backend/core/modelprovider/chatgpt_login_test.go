package modelprovider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"lazymind/core/store"
)

func newChatGPTLoginTestService(t *testing.T) *chatGPTService {
	t.Helper()
	s := newChatGPTService(chatGPTIssuer, chatGPTResource, t.TempDir())
	// Exercise the callback directly, including in tests using virtual time.
	s.baseURL = "http://127.0.0.1:12345"
	s.callbackURL = s.baseURL + chatGPTCallback
	return s
}

func chatGPTTestCallback(link string) *http.Request {
	parsed, _ := url.Parse(link)
	query := url.Values{"state": {parsed.Query().Get("state")}, "code": {"test"}, "client_id": {"oaiapp_test"}}
	return httptest.NewRequest(http.MethodGet, chatGPTCallback+"?"+query.Encode(), nil)
}

func TestChatGPTResumeLoginActions(t *testing.T) {
	db := setupListProviderTestDB(t)
	previousDB, previousLLM, previousState := store.DB(), store.LazyLLMDB(), store.State()
	store.Init(db, db, nil)
	t.Cleanup(func() { store.Init(previousDB, previousLLM, previousState) })
	original := chatGPT
	chatGPT = newChatGPTLoginTestService(t)
	t.Cleanup(func() { chatGPT = original })
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_RUNTIME_ROOT", chatGPT.root)
	t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", "")

	request := func(user, action, attemptID string, want int) string {
		t.Helper()
		method, handler := http.MethodPost, UpdateChatGPTProvider
		if action == "status" {
			method, handler = http.MethodGet, GetChatGPTProvider
		}
		body, _ := json.Marshal(ChatGPTProviderAction{Action: action, AttemptID: attemptID})
		req := httptest.NewRequest(method, "/model_providers/chatgpt-plan", strings.NewReader(string(body)))
		req.Header.Set("X-User-Id", user)
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s returned HTTP %d, want %d with no-store", action, w.Code, want)
		}
		if (method == http.MethodGet || want != http.StatusOK) && strings.Contains(w.Body.String(), "authorization_url") {
			t.Fatalf("%s disclosed an authorization URL", action)
		}
		return w.Body.String()
	}
	authorize := func(action, attemptID string) ChatGPTProviderActionResponse {
		t.Helper()
		var response struct{ Data ChatGPTProviderActionResponse }
		body := request("alice", action, attemptID, http.StatusOK)
		if json.Unmarshal([]byte(body), &response) != nil || response.Data.AuthorizationURL == "" {
			t.Fatalf("missing %s link", action)
		}
		return response.Data
	}

	first := authorize("signin", "")
	parsed, _ := url.Parse(first.AuthorizationURL)
	state := parsed.Query().Get("state")
	deadline, err := time.Parse(time.RFC3339, first.ExpiresAt)
	if err != nil || deadline.Location() != time.UTC || !deadline.After(time.Now()) ||
		state == "" || first.AttemptID != chatGPTID("", state) {
		t.Fatal("invalid attempt metadata")
	}
	for _, id := range []string{"", first.AttemptID} {
		body := request("alice", "status", "", http.StatusOK)
		var response struct{ Data ChatGPTProviderStatus }
		if json.Unmarshal([]byte(body), &response) != nil || response.Data.Result != "pending" ||
			response.Data.AttemptID != first.AttemptID || response.Data.ExpiresAt != first.ExpiresAt {
			t.Fatal("polling changed the pending attempt")
		}
		for _, secret := range []string{state, parsed.Query().Get("nonce"), "verifier", "code_challenge"} {
			if strings.Contains(body, secret) {
				t.Fatal("polling exposed OAuth data")
			}
		}
		if resumed := authorize("resume", id); resumed != first {
			t.Fatal("resuming changed the pending attempt")
		}
	}
	request("bob", "resume", "", http.StatusConflict)
	request("bob", "resume", first.AttemptID, http.StatusConflict)
	request("bob", "cancel", first.AttemptID, http.StatusConflict)
	if body := request("bob", "status", "", http.StatusOK); strings.Contains(body, first.AttemptID) {
		t.Fatal("another user could see the login")
	}
	second := authorize("signin", "")
	if first.AttemptID == second.AttemptID {
		t.Fatal("new sign-in reused an existing attempt")
	}
	request("alice", "resume", first.AttemptID, http.StatusConflict)
	request("alice", "cancel", first.AttemptID, http.StatusConflict)
	w := httptest.NewRecorder()
	chatGPT.callback(w, chatGPTTestCallback(first.AuthorizationURL))
	if w.Code != http.StatusBadRequest || authorize("resume", "") != second {
		t.Fatal("a superseded attempt affected the new login")
	}
	request("alice", "cancel", second.AttemptID, http.StatusOK)
	request("alice", "resume", "", http.StatusConflict)
}

func TestChatGPTLoginExpiration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newChatGPTLoginTestService(t)
		for _, user := range []string{"timer", "lazy"} {
			link, err := s.start(nil, user, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if user == "lazy" {
				s.progress[user].timer.Stop() // simulate a delayed timer
			}
			time.Sleep(chatGPTLoginTTL)
			synctest.Wait()
			if user == "timer" && (len(s.pending) != 0 || len(s.progress) != 0) {
				t.Fatal("expiry timer left a pending login")
			}
			if response, err := s.resume(user, ""); err == nil || response.AuthorizationURL != "" {
				t.Fatal("resumed an expired link")
			}
			w := httptest.NewRecorder()
			s.callback(w, chatGPTTestCallback(link.AuthorizationURL))
			status, err := s.statusFor(user)
			if w.Code != http.StatusBadRequest || err != nil || status.Result != "expired" ||
				status.AttemptID != "" || status.ExpiresAt != "" || len(s.pending) != 0 || len(s.progress) != 0 {
				t.Fatal("expired login was not cleaned up")
			}
		}
	})
}

type chatGPTBlockedExchange struct{ started chan struct{} }

func (transport chatGPTBlockedExchange) RoundTrip(r *http.Request) (*http.Response, error) {
	close(transport.started)
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestChatGPTLoginDuringExchange(t *testing.T) {
	for _, action := range []string{"cancel", "replace", "expire", "timeout"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newChatGPTLoginTestService(t)
				started := make(chan struct{})
				s.client.Transport = chatGPTBlockedExchange{started}
				link, err := s.start(nil, "alice", "", "")
				if err != nil {
					t.Fatal(err)
				}
				if action == "expire" {
					time.Sleep(chatGPTLoginTTL - time.Second)
				}
				original := s.progress["alice"]
				w := httptest.NewRecorder()
				go s.callback(w, chatGPTTestCallback(link.AuthorizationURL))
				<-started
				status, err := s.statusFor("alice")
				if err != nil || status.Result != "exchanging" || status.AttemptID != link.AttemptID || status.ExpiresAt != link.ExpiresAt {
					t.Fatal("the consumed login was not marked as exchanging")
				}
				if response, err := s.resume("alice", link.AttemptID); err == nil || response.AuthorizationURL != "" {
					t.Fatal("resumed a consumed link")
				}
				replay := httptest.NewRecorder()
				s.callback(replay, chatGPTTestCallback(link.AuthorizationURL))
				if replay.Code != http.StatusBadRequest {
					t.Fatal("replayed callback during exchange")
				}
				var want string
				wantCode := http.StatusConflict
				switch action {
				case "cancel":
					// Simulate an unrelated account's blocked token renewal.
					s.mu.Lock()
					_, pollErr := s.statusFor("alice")
					_, err = s.update(context.Background(), nil, "alice", "", ChatGPTProviderAction{Action: "cancel", AttemptID: link.AttemptID})
					s.mu.Unlock()
					if pollErr != nil || err != nil {
						t.Fatal("could not poll or cancel during renewal")
					}
				case "replace":
					if _, err := s.start(nil, "alice", "", ""); err != nil {
						t.Fatal(err)
					}
					want = "pending"
				case "expire":
					time.Sleep(time.Second)
					want = "expired"
				case "timeout":
					time.Sleep(46 * time.Second)
					want, wantCode = "failed", http.StatusBadRequest
				}
				synctest.Wait()
				if result := s.completeLogin(context.Background(), original, chatGPTAccount{ClientID: "oaiapp_test"}, "connected"); result != "" {
					t.Fatal("a late successful exchange was accepted")
				}
				status, err = s.statusFor("alice")
				if err != nil || status.Result != want || status.AttemptID == link.AttemptID || w.Code != wantCode {
					t.Fatalf("late callback changed the result after %s", action)
				}
			})
		})
	}
}
