package modelprovider

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestChatGPTModelVisibility(t *testing.T) {
	ctx := t.Context()
	db := setupChatGPTTestDB(t)
	if err := db.AutoMigrate(&orm.UserSelectedModel{}); err != nil {
		t.Fatal(err)
	}
	const user = "owner"
	catalog := []chatGPTModel{{Slug: "alpha", Visibility: "list"}, {Slug: "beta", Visibility: "list"}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected upstream call: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": catalog})
	}))
	defer upstream.Close()
	s := newChatGPTLoginTestService(t)
	s.issuer, s.resource = upstream.URL, upstream.URL+"/v1"
	original := chatGPT
	chatGPT = s
	t.Cleanup(func() { chatGPT = original })
	first := chatGPTAccount{ClientID: "first", Subject: "subject", Models: catalog,
		Tokens: chatGPTTokens{Access: "access", Refresh: "refresh", Scope: chatGPTScope + " resource.invoke", ExpiresAt: time.Now().Add(time.Hour)}}
	second := first
	second.ClientID, second.Subject = "second", "other"
	profiles := chatGPTProfiles{Active: first.ClientID, Accounts: map[string]chatGPTAccount{first.ClientID: first, second.ClientID: second}}
	if err := s.saveAndSync(ctx, db, user, "", profiles); err != nil {
		t.Fatal(err)
	}
	group := chatGPTGroupID(user, first.ClientID)
	cfg, err := s.runtimeConfiguration(user, group)
	if err != nil {
		t.Fatal(err)
	}
	liveIDs := func() []string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/model_providers/models", nil)
		r.Header.Set("X-User-Id", user)
		w := httptest.NewRecorder()
		ListUserModelsByModelType(w, r)
		var result struct{ Data groupModelListResponse }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("model picker returned HTTP %d", w.Code)
		}
		var ids []string
		for _, model := range result.Data.Models {
			if model.ProviderGroupID == group {
				ids = append(ids, model.ID)
			}
		}
		return ids
	}
	initial := liveIDs()
	if len(initial) != 2 {
		t.Fatal("new accounts should start with every discovered model enabled")
	}
	if err := db.Create(&orm.UserSelectedModel{UserID: user, ModelKey: "llm", UserModelProviderGroupModelID: initial[0]}).Error; err != nil {
		t.Fatal(err)
	}
	update := func(action, id string, slugs ...string) {
		t.Helper()
		if _, err := s.update(ctx, db, user, "", ChatGPTProviderAction{Action: action, AccountID: id, ModelSlugs: slugs}); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	checkStatus := func(id string, hidden ...string) {
		t.Helper()
		status, err := s.statusFor(user)
		if err != nil || status.Active != id || len(status.Models) != 2 || !slices.Equal(status.HiddenModels, hidden) {
			t.Fatalf("active=%s catalog=%d hidden=%v err=%v", status.Active, len(status.Models), status.HiddenModels, err)
		}
	}
	update("remove_models", "first", "beta", "alpha", "beta")
	checkStatus("first", "alpha", "beta")
	if len(liveIDs()) != 0 {
		t.Fatal("removed models are still in the picker")
	}
	if token, err := s.inferenceToken(ctx, cfg.APIKey, "alpha", ""); err == nil || token != "" {
		t.Fatal("an existing handle can still invoke the removed model")
	}
	update("add_models", "first", "beta")
	if !slices.Equal(liveIDs(), initial[1:]) {
		t.Fatal("adding one model did not restore just its original ID")
	}
	if token, err := s.inferenceToken(ctx, cfg.APIKey, "beta", ""); err != nil || token == "" {
		t.Fatal("restored model remains unavailable for inference")
	}
	update("refresh", "first")
	checkStatus("first", "alpha")
	update("activate", "second")
	checkStatus("second")
	update("activate", "first")
	checkStatus("first", "alpha")
	if _, err := s.start(db, user, "", first.ClientID); err != nil {
		t.Fatal(err)
	}
	if result := s.completeLogin(ctx, s.progress[user], first, "connected"); result != "connected" {
		t.Fatal("could not simulate reauthorization")
	}
	checkStatus("first", "alpha")
	update("add_models", "first", "alpha", "beta")
	checkStatus("first")
	if !slices.Equal(liveIDs(), initial) {
		t.Fatal("restoring the catalog did not reuse stable model IDs")
	}
	var defaults int64
	if err := db.Model(&orm.UserSelectedModel{}).Where("user_id=?", user).Count(&defaults).Error; err != nil || defaults != 0 {
		t.Fatalf("removing a default model must clear its selection: %d, %v", defaults, err)
	}
}

func TestChatGPTModelActionRequiresActiveAccountAndKnownSlugs(t *testing.T) {
	db := setupChatGPTTestDB(t)
	if err := db.AutoMigrate(&orm.UserSelectedModel{}); err != nil {
		t.Fatal(err)
	}
	original := chatGPT
	chatGPT = newChatGPTLoginTestService(t)
	t.Cleanup(func() { chatGPT = original })
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_MODEL_PROVIDER_SECRET_KEY", "test-device-key")
	t.Setenv("LAZYMIND_RUNTIME_ROOT", chatGPT.root)
	t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", "")
	key := registerTestSession(t, chatGPT, "alice")
	for _, tc := range []struct {
		user, action, id string
		slugs            []string
		code             int
	}{
		{"alice", "remove_models", "", []string{"model"}, 2005716},
		{"alice", "remove_models", "other", []string{"model"}, 2005716},
		{"bob", "add_models", "client", []string{"model"}, 2005716},
		{"alice", "remove_models", "client", nil, 2005717},
		{"alice", "remove_models", "client", []string{"model", "missing"}, 2005717},
		{"alice", "add_models", "client", []string{""}, 2005717},
		{"alice", "remove_models", "client", []string{"model"}, 0},
	} {
		body, _ := json.Marshal(ChatGPTProviderAction{Action: tc.action, AccountID: tc.id, ModelSlugs: tc.slugs})
		req := httptest.NewRequest(http.MethodPost, "/model_providers/chatgpt-plan", bytes.NewReader(body))
		req.Header.Set("X-User-Id", tc.user)
		w := httptest.NewRecorder()
		UpdateChatGPTProvider(w, req)
		if tc.code == 0 {
			if w.Code != http.StatusOK {
				t.Fatalf("valid model action returned %d", w.Code)
			}
			continue
		}
		var result struct{ Code int }
		if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Code != tc.code {
			t.Fatalf("expected HTTP 400 with code %d, got HTTP %d code %d", tc.code, w.Code, result.Code)
		}
		if _, err := chatGPT.inferenceToken(t.Context(), key, "model", ""); err != nil {
			t.Fatal("rejected action changed the original selection")
		}
	}
}
