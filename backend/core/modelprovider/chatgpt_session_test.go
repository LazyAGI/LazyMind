package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func registerTestSession(t *testing.T, s *chatGPTService, user string) string {
	t.Helper()
	a := chatGPTAccount{ClientID: "client", Subject: "subject", Models: []chatGPTModel{{Slug: "model"}},
		Tokens: chatGPTTokens{Access: "original", Refresh: "refresh", Scope: chatGPTScope + " resource.invoke", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := s.save(user, chatGPTProfiles{Active: a.ClientID, Accounts: map[string]chatGPTAccount{a.ClientID: a}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.runtimeConfiguration(user, chatGPTGroupID(user, a.ClientID))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.APIKey
}

func TestChatGPTRejectedBearerRefresh(t *testing.T) {
	for _, tc := range []struct {
		name      string
		response  int
		wantCalls int32
	}{
		{"success", 200, 2}, {"second rejection", 401, 2}, {"server error", 503, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls, refreshes atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/accounts/oauth/token":
					refreshes.Add(1)
					_ = json.NewEncoder(w).Encode(chatGPTTokens{Access: "new", Refresh: "rotated", ExpiresIn: 3600, TokenType: "Bearer"})
				case "/v1/responses":
					n := calls.Add(1)
					if n == 1 && tc.response != 503 {
						w.WriteHeader(401)
						return
					}
					if n > 1 && r.Header.Get("Authorization") != "Bearer new" {
						t.Error("retry did not use new access token")
					}
					w.WriteHeader(tc.response)
				default:
					t.Error("unexpected route")
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			s := newChatGPTService(upstream.URL, upstream.URL+"/v1", t.TempDir())
			s.baseURL = "http://core:18082"
			key := registerTestSession(t, s, "alice")
			resp, err := s.requestInference(t.Context(), key, "model", []byte("{}"))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.response || calls.Load() != tc.wantCalls {
				t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
			}
			if tc.wantCalls == 2 {
				if token, err := s.inferenceToken(t.Context(), key, "model", "original"); err != nil || token != "new" {
					t.Fatal("late rejection discarded a rotated token")
				}
				s.noteRejectedToken(key, "original")
			}
			if refreshes.Load() != tc.wantCalls-1 {
				t.Fatalf("unexpected refresh count %d", refreshes.Load())
			}
			status, err := s.statusFor("alice")
			if err != nil || (status.Result == "reauthorize") != (tc.response == 401) || !status.Accounts[0].Connected {
				t.Fatalf("unexpected status after retry: %+v, %v", status, err)
			}
		})
	}
}

func TestChatGPTInvalidGrantSurvivesRestart(t *testing.T) {
	for _, tc := range []struct {
		code     string
		status   int
		terminal bool
	}{
		{"invalid_grant", 400, true},
		{"refresh_token_reused", 401, true},
		{"temporarily_unavailable", 400, false},
		{"invalid_grant", 503, false},
	} {
		t.Run(http.StatusText(tc.status)+"/"+tc.code, func(t *testing.T) {
			db := setupChatGPTTestDB(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": tc.code})
			}))
			defer upstream.Close()
			s := newChatGPTService(upstream.URL, upstream.URL+"/v1", t.TempDir())
			s.baseURL = "http://core:18082"
			key := registerTestSession(t, s, "alice")
			profiles, err := s.load("alice")
			if err != nil || syncChatGPTModels(db, "alice", "Alice", profiles) != nil {
				t.Fatal("could not seed the model catalog")
			}
			_, err = s.inferenceToken(t.Context(), key, "model", "original")
			terminal := tc.terminal
			if err == nil || errors.Is(err, errChatGPTSignInRequired) != terminal {
				t.Fatalf("unexpected error: %v", err)
			}
			restarted := newChatGPTService(s.issuer, s.resource, s.root)
			status, err := restarted.statusFor("alice")
			if err != nil || len(status.Accounts) != 1 || status.Accounts[0].Connected == terminal || (status.Result == "reauthorize") != terminal {
				t.Fatalf("unexpected account status: %+v, err=%v", status, err)
			}
			if terminal && (s.grantForKey(key).user != "" || len(status.Models) != 0) {
				t.Fatal("revoked profile still has usable grants or models")
			}
			var visible int64
			err = db.Table("user_model_provider_groups").Where("id = ? AND deleted_at IS NULL", chatGPTGroupID("alice", "client")).Count(&visible).Error
			if err != nil || (visible == 0) != terminal {
				t.Fatalf("unexpected number of visible groups: %d, %v", visible, err)
			}
		})
	}
}

func TestChatGPTSignOutPreservesNewerLogin(t *testing.T) {
	db := setupChatGPTTestDB(t)
	s := newChatGPTLoginTestService(t)
	registerTestSession(t, s, "alice")
	started, finish := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-finish
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	s.issuer = server.URL
	done := make(chan error, 1)
	go func() {
		_, err := s.update(t.Context(), db, "alice", "", ChatGPTProviderAction{Action: "signout"})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(finish)
		t.Fatal("sign-out did not start revocation")
	}
	login, err := s.start(db, "alice", "", "")
	close(finish)
	if signOutErr := <-done; err != nil || signOutErr != nil {
		t.Fatalf("login=%v signout=%v", err, signOutErr)
	}
	if _, err := s.resume("alice", login.AttemptID); err != nil {
		t.Fatal("sign-out canceled a newer login")
	}
	s.cancelLogin("alice", login.AttemptID)
}

func TestChatGPTRefreshDoesNotBlockOtherOwners(t *testing.T) {
	s := newChatGPTLoginTestService(t)
	key := registerTestSession(t, s, "bob")
	lock := s.profileLock("alice")
	lock.Lock()
	defer lock.Unlock()
	result := make(chan error, 1)
	go func() {
		_, err := s.inferenceToken(context.Background(), key, "model", "")
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("another user's profile lock blocked inference")
	}
}
