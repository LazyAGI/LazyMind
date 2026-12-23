package modelprovider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"gorm.io/gorm"
)

const (
	chatGPTIssuer   = "https://auth.openai.com"
	chatGPTResource = "https://api.openai.com/v1"
	chatGPTDynamic  = "dynamic_agent_client"
	chatGPTScope    = "chatgpt.tokens.use.direct"
	chatGPTCallback = "/auth/callback"
	chatGPTLoginTTL = 10 * time.Minute
)

var errChatGPTSignInRequired = errors.New("ChatGPT sign-in required")

type chatGPTTokens struct {
	Access    string    `json:"access_token,omitempty"`
	Refresh   string    `json:"refresh_token,omitempty"`
	TokenType string    `json:"token_type,omitempty"`
	ID        string    `json:"id_token,omitempty"`
	Scope     string    `json:"scope,omitempty"`
	ExpiresIn int64     `json:"expires_in,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

type chatGPTLogin struct {
	db                                *gorm.DB
	user, name, client, subject       string
	verifier, nonce, redirect, hostID string
	expires                           time.Time
}

type chatGPTRuntimeGrant struct {
	user, client string
}

type chatGPTService struct {
	mu          sync.Mutex
	baseURL     string
	callbackURL string
	pending     map[string]chatGPTLogin // state to pending OAuth request
	progress    map[string]string       // owner to latest attempt state
	status      map[string]string       // owner to latest result
	grants      map[string]chatGPTRuntimeGrant
	handles     map[chatGPTRuntimeGrant]string

	// Dependencies are replaceable in tests. Production only contacts these fixed OpenAI origins.
	issuer, resource, root string
	client                 *http.Client
}

var chatGPT = newChatGPTService(chatGPTIssuer, chatGPTResource, "")

func newChatGPTService(issuer, resource, root string) *chatGPTService {
	return &chatGPTService{
		issuer: issuer, resource: resource, root: root,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		pending: make(map[string]chatGPTLogin), progress: make(map[string]string),
		status: make(map[string]string), grants: make(map[string]chatGPTRuntimeGrant),
		handles: make(map[chatGPTRuntimeGrant]string),
	}
}

func chatGPTRandom() string {
	var data [32]byte
	rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

func (s *chatGPTService) listenLocked() error {
	if s.baseURL != "" {
		return nil
	}
	address := "127.0.0.1:0"
	runtimeHost := "127.0.0.1"
	if port := chatGPTComposePort(); port != "" {
		// Only Docker publishes this listener, bound to the host loopback.
		// The chat container reaches it via Core's private network alias.
		address = net.JoinHostPort("0.0.0.0", port)
		runtimeHost = "core"
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	callbackHost := net.JoinHostPort("127.0.0.1", port)
	responseHost := net.JoinHostPort(runtimeHost, port)
	s.callbackURL = "http://" + callbackHost + chatGPTCallback
	s.baseURL = "http://" + responseHost
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+chatGPTCallback, s.callback)
	mux.HandleFunc("POST /v1/responses", s.responses)
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := callbackHost
			if r.URL.Path == "/v1/responses" {
				host = responseHost
			}
			if r.Host != host {
				http.Error(w, "Invalid host", http.StatusBadRequest)
				return
			}
			mux.ServeHTTP(w, r)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return nil
}

func (s *chatGPTService) start(db *gorm.DB, user, name, clientID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	profiles, err := s.load(user)
	if err != nil {
		return "", err
	}
	hostID, err := s.hostIDLocked()
	if err != nil {
		return "", err
	}
	if err := s.listenLocked(); err != nil {
		return "", err
	}
	state := chatGPTRandom()
	login := chatGPTLogin{
		db: db, user: user, name: name, client: chatGPTDynamic,
		nonce: chatGPTRandom(), verifier: chatGPTRandom(), redirect: s.callbackURL,
		hostID: hostID, expires: time.Now().Add(chatGPTLoginTTL),
	}
	query := url.Values{}
	if clientID != "" {
		profile, ok := profiles.Accounts[clientID]
		if !ok {
			return "", errors.New("unknown ChatGPT account")
		}
		login.client, login.subject = clientID, profile.Subject
		if profile.NeedsConsent {
			query.Set("prompt", "consent")
		}
		if profile.Email != "" {
			query.Set("login_hint", profile.Email)
		}
	} else {
		query.Set("agent_name_hint", "LazyMind")
	}
	challenge := sha256.Sum256([]byte(login.verifier))
	query.Set("client_id", login.client)
	query.Set("ext_agent_host_id", login.hostID)
	query.Set("response_type", "code")
	query.Set("redirect_uri", login.redirect)
	query.Set("scope", "openid profile email offline_access resource.invoke "+chatGPTScope)
	query.Set("resource", s.resource)
	query.Set("state", state)
	query.Set("nonce", login.nonce)
	query.Set("code_challenge_method", "S256")
	query.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))

	delete(s.pending, s.progress[user])
	s.pending[state], s.progress[user], s.status[user] = login, state, "pending"
	time.AfterFunc(chatGPTLoginTTL, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.pending, state)
		if s.progress[user] == state {
			delete(s.progress, user)
			s.status[user] = "expired"
		}
	})
	return s.issuer + "/api/accounts/authorize?" + query.Encode(), nil
}

func (s *chatGPTService) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	query := r.URL.Query()
	state := query.Get("state")
	s.mu.Lock()
	login, ok := s.pending[state]
	delete(s.pending, state)
	s.mu.Unlock()
	if !ok || !login.expires.After(time.Now()) {
		http.Error(w, "This ChatGPT sign-in request has expired. Return to LazyMind and try again.", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	profile, result := s.exchangeLogin(ctx, login, query)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.progress[login.user] != state {
		http.Error(w, "This sign-in request is no longer active. Return to LazyMind.", http.StatusConflict)
		return
	}
	delete(s.progress, login.user)
	if profile.ClientID != "" {
		profiles, err := s.load(login.user)
		if err == nil && result == "connected" {
			profiles.Accounts[profile.ClientID] = profile
			profiles.Active = profile.ClientID
			err = s.saveAndSync(ctx, login.db, login.user, login.name, profiles)
		} else if err == nil && profiles.Active != profile.ClientID {
			profiles.Accounts[profile.ClientID] = profile
			err = s.save(login.user, profiles)
		}
		if err != nil {
			result = "failed"
		}
	}
	s.status[login.user] = result
	if result != "connected" {
		http.Error(w, "ChatGPT sign-in did not complete. Return to LazyMind for details.", http.StatusBadRequest)
		return
	}
	fmt.Fprintln(w, "ChatGPT is connected. You can close this tab and return to LazyMind.")
}

func (s *chatGPTService) exchangeLogin(ctx context.Context, login chatGPTLogin, query url.Values) (chatGPTAccount, string) {
	profile := chatGPTAccount{}
	if query.Get("error") == "access_denied" {
		return profile, "denied"
	}
	if query.Get("error") != "" || query.Get("code") == "" ||
		query.Get("iss") != "" && query.Get("iss") != s.issuer {
		return profile, "failed"
	}
	issued := query.Get("client_id")
	clientID := login.client
	if clientID == chatGPTDynamic {
		if !strings.HasPrefix(issued, "oaiapp_") || len(issued) > 255 {
			return profile, "failed"
		}
		clientID = issued
	} else if issued != "" && issued != clientID {
		return profile, "failed"
	}
	tokens, err := s.exchangeTokens(ctx, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID},
		"code": {query.Get("code")}, "code_verifier": {login.verifier},
		"redirect_uri": {login.redirect}, "resource": {s.resource},
	})
	if err != nil {
		return profile, "failed"
	}
	// Trust discovery only from the configured OpenAI issuer.
	providerContext := oidc.ClientContext(ctx, s.client)
	discovery, err := oidc.NewProvider(providerContext, s.issuer)
	if err != nil {
		return profile, "failed"
	}
	verified, err := discovery.Verifier(&oidc.Config{ClientID: clientID, SupportedSigningAlgs: []string{oidc.RS256}}).Verify(providerContext, tokens.ID)
	if err != nil || verified.Subject == "" || subtle.ConstantTimeCompare([]byte(verified.Nonce), []byte(login.nonce)) != 1 ||
		login.subject != "" && login.subject != verified.Subject {
		return profile, "failed"
	}
	if verified.AccessTokenHash != "" && verified.VerifyAccessToken(tokens.Access) != nil {
		return profile, "failed"
	}
	var identity struct {
		Email string `json:"email"`
	}
	if err := verified.Claims(&identity); err != nil {
		return profile, "failed"
	}
	profile = chatGPTAccount{ClientID: clientID, Subject: verified.Subject, Email: identity.Email}
	if !hasChatGPTScopes(tokens.Scope) {
		profile.Tokens.ID = tokens.ID
		profile.NeedsConsent = true
		return profile, "plan_not_authorized"
	}
	if tokens.Refresh == "" {
		return profile, "failed"
	}
	profile.Tokens = tokens
	profile.Models, err = s.catalog(ctx, tokens.Access)
	if err != nil {
		return profile, "catalog_failed"
	}
	return profile, "connected"
}

func hasChatGPTScopes(values string) bool {
	scopes := strings.Fields(values)
	return containsString(scopes, chatGPTScope) && containsString(scopes, "resource.invoke")
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (s *chatGPTService) postForm(ctx context.Context, path string, form url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.issuer+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return s.client.Do(req)
}

func (s *chatGPTService) exchangeTokens(ctx context.Context, form url.Values) (chatGPTTokens, error) {
	var tokens chatGPTTokens
	response, err := s.postForm(ctx, "/api/accounts/oauth/token", form)
	if err != nil {
		return tokens, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&failure)
		if failure.Error == "invalid_grant" {
			return tokens, errChatGPTSignInRequired
		}
		return tokens, errors.New("ChatGPT token request failed")
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&tokens); err != nil ||
		tokens.Access == "" || !strings.EqualFold(tokens.TokenType, "Bearer") || tokens.ExpiresIn <= 0 || tokens.ExpiresIn > 86400 {
		return chatGPTTokens{}, errors.New("invalid ChatGPT token response")
	}
	tokens.ExpiresAt = time.Now().Add(time.Duration(tokens.ExpiresIn) * time.Second)
	return tokens, nil
}

func (s *chatGPTService) renewLocked(ctx context.Context, user string, profiles *chatGPTProfiles, account chatGPTAccount) (chatGPTAccount, error) {
	if account.Tokens.Access != "" && time.Until(account.Tokens.ExpiresAt) > time.Minute {
		return account, nil
	}
	if account.Tokens.Refresh == "" {
		return chatGPTAccount{}, errChatGPTSignInRequired
	}
	tokens, err := s.exchangeTokens(ctx, url.Values{
		"grant_type": {"refresh_token"}, "client_id": {account.ClientID},
		"refresh_token": {account.Tokens.Refresh}, "resource": {s.resource},
	})
	if err != nil {
		return chatGPTAccount{}, err
	}
	if tokens.Scope == "" {
		tokens.Scope = account.Tokens.Scope
	}
	if tokens.Refresh == "" {
		tokens.Refresh = account.Tokens.Refresh
	}
	// Use only the identity established by the verified authorization transaction.
	tokens.ID = account.Tokens.ID
	account.Tokens = tokens
	profiles.Accounts[account.ClientID] = account
	if err := s.save(user, *profiles); err != nil {
		return chatGPTAccount{}, err
	}
	if !hasChatGPTScopes(tokens.Scope) {
		return chatGPTAccount{}, errChatGPTSignInRequired
	}
	return account, nil
}
