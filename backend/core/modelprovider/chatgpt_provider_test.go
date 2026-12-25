package modelprovider

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"gorm.io/gorm"

	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func setupChatGPTTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupListProviderTestDB(t)
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	previousDB, previousLLM, previousState := store.DB(), store.LazyLLMDB(), store.State()
	store.Init(db, db, nil)
	t.Cleanup(func() {
		store.Init(previousDB, previousLLM, previousState)
		// A shared in-memory SQLite database survives repeated runs of the
		// same test until the last connection closes.
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestChatGPTComposeCallbackAndRuntimeHosts(t *testing.T) {
	t.Setenv("LAZYMIND_RUNTIME_MODE", "")
	t.Setenv("LAZYMIND_CREDENTIAL_KEY_DIR", "")
	t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", "18082")
	if chatGPTDirectory() != "" {
		t.Fatal("server without a credential vault enabled sign-in")
	}
	root := t.TempDir()
	t.Setenv("LAZYMIND_CREDENTIAL_KEY_DIR", filepath.Join(root, "keys"))
	for _, invalid := range []string{"", "0", "65536", "http://localhost"} {
		t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", invalid)
		if chatGPTDirectory() != "" {
			t.Fatalf("server with port %q enabled sign-in", invalid)
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	listener.Close()
	t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", port)
	if chatGPTDirectory() != filepath.Join(root, "chatgpt") {
		t.Fatal("missing persistent Compose profile directory")
	}
	service := newChatGPTService(chatGPTIssuer, chatGPTResource, "")
	link, err := service.start(nil, "user", "User", "")
	if err != nil {
		t.Fatal(err)
	}
	auth, err := url.Parse(link.AuthorizationURL)
	local := "127.0.0.1:" + port
	internal := "core:" + port
	if err != nil || auth.Query().Get("redirect_uri") != "http://"+local+chatGPTCallback || service.baseURL != "http://"+internal {
		t.Fatal("unexpected callback or inference URL")
	}
	for _, tc := range []struct {
		method, path, host string
		want               int
	}{
		{"POST", "/v1/responses", local, http.StatusBadRequest},
		{"POST", "/v1/responses", internal, http.StatusUnauthorized},
		{"GET", chatGPTCallback, internal, http.StatusBadRequest},
		{"GET", chatGPTCallback, local, http.StatusBadRequest},
	} {
		req, err := http.NewRequest(tc.method, "http://"+local+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		res, err := service.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.want || (strings.Contains(string(body), "Invalid host") !=
			(tc.path == chatGPTCallback && tc.host == internal || tc.path == "/v1/responses" && tc.host == local)) {
			t.Errorf("%s via %s: %d %s", tc.path, tc.host, res.StatusCode, body)
		}
	}
}

func TestChatGPTPlanConnectionAndInference(t *testing.T) {
	db := setupChatGPTTestDB(t)
	if err := db.AutoMigrate(&orm.UserSelectedModel{}, &orm.UserSelectedCloudModel{}); err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signingOptions := (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "key")
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, signingOptions)
	if err != nil {
		t.Fatal(err)
	}
	var upstream *httptest.Server
	var authorize url.Values
	var revoked bool
	const clientID = "oaiapp_test-registration"
	const scopes = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	const slug = "test-chat-model"
	ctx := context.Background()
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		encode := json.NewEncoder(w)
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = encode.Encode(map[string]any{"issuer": upstream.URL, "jwks_uri": upstream.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
		case "/keys":
			_ = encode.Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "key", Algorithm: "RS256", Use: "sig"}}})
		case "/api/accounts/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("client_id") != clientID || r.Form.Get("resource") != upstream.URL+"/v1" {
				t.Error("unexpected token exchange client or resource")
			}
			if r.Form.Get("grant_type") == "refresh_token" {
				if r.Form.Get("refresh_token") != "refresh-original" {
					t.Error("incorrect refresh token")
				}
				_ = encode.Encode(chatGPTTokens{Access: "access-rotated", Refresh: "refresh-rotated", ExpiresIn: 3600, TokenType: "Bearer"})
				return
			}
			challenge := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(challenge[:]) != authorize.Get("code_challenge") ||
				r.Form.Get("redirect_uri") != authorize.Get("redirect_uri") {
				t.Error("authorization transaction binding was lost")
			}
			token, err := jwt.Signed(signer).Claims(map[string]any{
				"iss": upstream.URL, "sub": "signed-account", "aud": clientID,
				"exp": time.Now().Add(time.Hour).Unix(), "nonce": authorize.Get("nonce"), "email": "user@example.test",
			}).Serialize()
			if err != nil {
				t.Error(err)
			}
			_ = encode.Encode(chatGPTTokens{Access: "access-original", Refresh: "refresh-original", ID: token, Scope: scopes, TokenType: "Bearer", ExpiresIn: 3600})
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer access-original" {
				t.Error("model catalog must use the account access token")
			}
			_ = encode.Encode(map[string]any{"models": []chatGPTModel{
				{Slug: slug, Name: "Test Chat Model", Visibility: "list"},
				{Slug: "hidden", Visibility: "hidden"},
			}})
		case "/v1/responses":
			if r.Header.Get("Authorization") != "Bearer access-rotated" {
				t.Error("inference must use the renewed access token")
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["store"] != false || body["stream"] != true || body["model"] != slug || body["max_output_tokens"] != nil ||
				!strings.Contains(fmt.Sprint(body["input"]), "developer") || !strings.Contains(fmt.Sprint(body["tools"]), "namespace") {
				t.Errorf("unexpected ChatGPT Responses body: %v", body)
			}
			// The subscription endpoint can send valid events without a Content-Type.
			w.Header()["Content-Type"] = nil
			fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}]}}\n\n")
		case "/api/accounts/oauth/revoke":
			_ = r.ParseForm()
			revoked = r.Form.Get("token") == "refresh-rotated" && r.Form.Get("client_id") == clientID
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	root := t.TempDir()
	service := newChatGPTService(upstream.URL, upstream.URL+"/v1", root)
	original := chatGPT
	chatGPT = service
	t.Cleanup(func() { chatGPT = original })
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_MODEL_PROVIDER_SECRET_KEY", "test-device-key")
	t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", "")
	defer SetCredentialKeyManager(nil)()
	t.Setenv("LAZYMIND_RUNTIME_ROOT", root)

	user := "chatgpt-user"
	list := httptest.NewRecorder()
	listRequest := httptest.NewRequest("GET", "/model_providers", nil)
	listRequest.Header.Set("X-User-Id", user)
	ListUserProviders(list, listRequest)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), chatGPTProviderID(user)) {
		t.Fatalf("ChatGPT supplier missing from the regular list: %d %s", list.Code, list.Body)
	}

	authURL, err := service.start(db, user, "", "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(authURL.AuthorizationURL)
	authorize = parsed.Query()
	if authorize.Get("client_id") != chatGPTDynamic || authorize.Get("code_challenge_method") != "S256" ||
		!strings.HasPrefix(authorize.Get("ext_agent_host_id"), "urn:uuid:") {
		t.Fatal("unexpected authorization request")
	}
	callback := authorize.Get("redirect_uri")
	getCode := func(target string) int {
		t.Helper()
		res, err := http.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	if status := getCode(callback + "?state=wrong&code=test"); status != http.StatusBadRequest {
		t.Fatalf("wrong state returned %d", status)
	}
	callback += "?" + (url.Values{"code": {"test"}, "state": {authorize.Get("state")}, "client_id": {clientID}}).Encode()
	if status := getCode(callback); status != http.StatusOK {
		t.Fatalf("callback returned %d", status)
	}
	if status := getCode(callback); status != http.StatusBadRequest {
		t.Fatalf("replayed callback returned %d", status)
	}
	if resumed, err := service.resume(user, ""); err == nil || resumed.AuthorizationURL != "" {
		t.Fatal("completed login still had a resumable link")
	}
	status, err := service.statusFor(user)
	if err != nil || status.Active != clientID || len(status.Models) != 1 || status.Models[0].Name != "Test Chat Model" {
		t.Fatalf("status after login = %+v, %v", status, err)
	}
	file, err := os.ReadFile(filepath.Join(root, chatGPTProviderID(user)+".json"))
	if err != nil || bytes.Contains(file, []byte("access-original")) || bytes.Contains(file, []byte("refresh-original")) {
		t.Fatalf("OAuth credentials must be encrypted: %v", err)
	}
	gid := chatGPTGroupID(user, clientID)
	modelID := chatGPTID("cgm-", gid+"\x00"+slug)

	models := httptest.NewRecorder()
	modelRequest := httptest.NewRequest("GET", "/model_providers/models?model_type=llm", nil)
	modelRequest.Header.Set("X-User-Id", user)
	ListUserModelsByModelType(models, modelRequest)
	if models.Code != http.StatusOK || !strings.Contains(models.Body.String(), modelID) {
		t.Fatalf("ChatGPT model missing from the regular picker: %d %s", models.Code, models.Body)
	}
	// Replacing a previously shared chat model must reset its share flag.
	if err := db.Create(&orm.UserSelectedModel{UserID: user, ModelKey: "llm", UserModelProviderGroupModelID: "previous", Share: true}).Error; err != nil {
		t.Fatal(err)
	}
	selection := httptest.NewRecorder()
	selectionRequest := httptest.NewRequest("PUT", "/model_providers/selected_models", strings.NewReader(fmt.Sprintf(`{"selections":[{"model_key":"llm","model_id":%q}]}`, modelID)))
	selectionRequest.Header.Set("X-User-Id", user)
	SetSelectedModels(selection, selectionRequest)
	if selection.Code != http.StatusOK {
		t.Fatalf("select ChatGPT model: %d %s", selection.Code, selection.Body)
	}
	var selected orm.UserSelectedModel
	if err := db.Where("user_id = ? AND model_type = ?", user, "llm").Take(&selected).Error; err != nil || selected.Share {
		t.Fatalf("ChatGPT selection must be private: %v %v", selected.Share, err)
	}

	share := httptest.NewRecorder()
	shareRequest := httptest.NewRequest("PUT", "/model_providers/selected_models/share",
		strings.NewReader(`{"model_key":"llm","share":true}`))
	shareRequest.Header.Set("X-User-Id", user)
	SetSharedModel(share, shareRequest)
	if share.Code != http.StatusBadRequest {
		t.Fatalf("sharing a ChatGPT model returned %d", share.Code)
	}

	profiles, err := service.load(user)
	if err != nil {
		t.Fatal(err)
	}
	account := profiles.Accounts[clientID]
	account.Tokens.ExpiresAt = time.Now().Add(-time.Second)
	profiles.Accounts[clientID] = account
	if err := service.save(user, profiles); err != nil {
		t.Fatal(err)
	}
	config, err := ResolveProviderRuntimeConfiguration(ctx, db, gid)
	if err != nil || config.Protocol != "openai-responses" || strings.Contains(config.APIKey, "access-") {
		t.Fatalf("ChatGPT runtime config invalid: %v", err)
	}
	infer := func(stream bool) *http.Response {
		t.Helper()
		payload := fmt.Sprintf(`{"model":%q,"input":[{"role":"system","content":"Help"}],"store":true,"stream":%t,"max_output_tokens":4,"tools":[{"type":"function","name":"hello"}]}`, slug, stream)
		request, _ := http.NewRequest("POST", config.BaseURL+"responses", strings.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+config.APIKey)
		res, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, stream := range []bool{true, false} {
		res := infer(stream)
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if needle := "resp_test"; res.StatusCode != http.StatusOK || !strings.Contains(string(data), needle) {
			t.Fatalf("inference with stream=%v: %d %s", stream, res.StatusCode, data)
		}
	}
	unconfirmed, err := service.update(ctx, db, user, "", ChatGPTProviderAction{Action: "signout", AccountID: clientID})
	if err != nil || unconfirmed || !revoked {
		t.Fatalf("disconnect: unconfirmed=%t revoked=%t err=%v", unconfirmed, revoked, err)
	}
	res := infer(true)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old runtime handle after disconnect returned %d", res.StatusCode)
	}
}

func TestChatGPTFinalResponseRequiresCompletion(t *testing.T) {
	result := httptest.NewRecorder()
	writeChatGPTFinalResponse(result, strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"))
	if result.Code != http.StatusBadGateway {
		t.Fatalf("partial stream returned %d", result.Code)
	}
}

func TestChatGPTPlanSwitchingKeepsRuntimeGrantsSeparate(t *testing.T) {
	db := setupChatGPTTestDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer second-access" {
			t.Errorf("unexpected catalog request for switched account: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []chatGPTModel{
			{Slug: "second-model", Name: "Second model", Visibility: "list"},
		}})
	}))
	defer upstream.Close()
	service := newChatGPTService(upstream.URL, upstream.URL+"/v1", t.TempDir())
	const user = "switch-user"
	first := chatGPTAccount{ClientID: "oaiapp_first", Subject: "first", Models: []chatGPTModel{{Slug: "first-model"}},
		Tokens: chatGPTTokens{Access: "first-access", Refresh: "first-refresh", Scope: chatGPTScope + " resource.invoke", ExpiresAt: time.Now().Add(time.Hour)}}
	second := chatGPTAccount{ClientID: "oaiapp_second", Subject: "second",
		Tokens: chatGPTTokens{Access: "second-access", Refresh: "second-refresh", Scope: chatGPTScope + " resource.invoke", ExpiresAt: time.Now().Add(time.Hour)}}
	profiles := chatGPTProfiles{Active: first.ClientID, Accounts: map[string]chatGPTAccount{first.ClientID: first, second.ClientID: second}}
	ctx := context.Background()
	if err := service.saveAndSync(ctx, db, user, "", profiles); err != nil {
		t.Fatal(err)
	}
	oldConfig, err := service.runtimeConfiguration(user, chatGPTGroupID(user, first.ClientID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.update(ctx, db, user, "", ChatGPTProviderAction{Action: "activate", AccountID: second.ClientID}); err != nil {
		t.Fatal(err)
	}
	if token, err := service.inferenceToken(ctx, oldConfig.APIKey, "first-model", "first-access"); err == nil || token != "" {
		t.Fatal("a stale handle retained inference access after switching accounts")
	}
	next, err := service.runtimeConfiguration(user, chatGPTGroupID(user, second.ClientID))
	if err != nil {
		t.Fatal(err)
	}
	token, err := service.inferenceToken(ctx, next.APIKey, "second-model", "")
	if err != nil || token != "second-access" || next.APIKey == oldConfig.APIKey {
		t.Fatal("the active runtime must use only its own account's access token")
	}
	status, err := service.statusFor(user)
	if err != nil || status.Active != second.ClientID || status.Result != "connected" || len(status.Accounts) != 2 || len(status.Models) != 1 {
		t.Fatalf("unexpected status after switch: %+v, %v", status, err)
	}
}
