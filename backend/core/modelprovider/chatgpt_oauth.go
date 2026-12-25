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
	state, authorizationURL           string
	expires                           time.Time
	timer                             *time.Timer
	cancel                            context.CancelFunc // non-nil once the callback consumes the link
}

type chatGPTRuntimeGrant struct {
	user, client string
}

type chatGPTService struct {
	// Serialize profile writes and rotating refresh tokens per local owner.
	// mu only protects the listener, host ID and runtime handle registry.
	storageMu    sync.Mutex // Serialize first-read migration with saves, including during status polling.
	profileLocks sync.Map   // user ID -> *sync.Mutex
	mu           sync.Mutex
	baseURL      string
	callbackURL  string
	grants       map[string]chatGPTRuntimeGrant
	handles      map[chatGPTRuntimeGrant]string

	// Polling and cancellation must remain available during a renewal.
	// Acquire a profile lock before loginMu, never the reverse.
	loginMu  sync.Mutex
	pending  map[string]*chatGPTLogin // state to unconsumed OAuth request
	progress map[string]*chatGPTLogin // owner to pending or exchanging login
	status   map[string]string        // owner to latest completed result

	// Dependencies are replaceable in tests. Production only contacts these fixed OpenAI origins.
	issuer, resource, root string
	client                 *http.Client
}

var chatGPT = newChatGPTService(chatGPTIssuer, chatGPTResource, "")

func (s *chatGPTService) profileLock(user string) *sync.Mutex {
	lock, _ := s.profileLocks.LoadOrStore(user, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func newChatGPTService(issuer, resource, root string) *chatGPTService {
	return &chatGPTService{
		issuer: issuer, resource: resource, root: root,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		pending: make(map[string]*chatGPTLogin), progress: make(map[string]*chatGPTLogin),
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

func (login *chatGPTLogin) attemptID() string {
	return chatGPTID("", login.state)
}

func (login *chatGPTLogin) response() ChatGPTProviderActionResponse {
	return ChatGPTProviderActionResponse{
		AuthorizationURL: login.authorizationURL,
		AttemptID:        login.attemptID(),
		ExpiresAt:        login.expires.Format(time.RFC3339),
	}
}

func (s *chatGPTService) loginHost() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.listenLocked(); err != nil {
		return "", err
	}
	return s.hostIDLocked()
}

func (s *chatGPTService) start(db *gorm.DB, user, name, clientID string) (ChatGPTProviderActionResponse, error) {
	profiles, err := s.load(user)
	if err != nil {
		return ChatGPTProviderActionResponse{}, err
	}
	hostID, err := s.loginHost()
	if err != nil {
		return ChatGPTProviderActionResponse{}, err
	}
	login := &chatGPTLogin{
		db: db, user: user, name: name, client: chatGPTDynamic,
		nonce: chatGPTRandom(), verifier: chatGPTRandom(), redirect: s.callbackURL,
		hostID: hostID, state: chatGPTRandom(),
		expires: time.Now().UTC().Add(chatGPTLoginTTL).Truncate(time.Second),
	}
	query := url.Values{}
	if clientID != "" {
		profile, ok := profiles.Accounts[clientID]
		if !ok {
			return ChatGPTProviderActionResponse{}, errors.New("unknown ChatGPT account")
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
	query.Set("state", login.state)
	query.Set("nonce", login.nonce)
	query.Set("code_challenge_method", "S256")
	query.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))

	login.authorizationURL = s.issuer + "/api/accounts/authorize?" + query.Encode()

	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	s.finishLoginLocked(user, "")
	s.pending[login.state], s.progress[user] = login, login
	login.timer = time.AfterFunc(time.Until(login.expires), func() {
		s.loginMu.Lock()
		defer s.loginMu.Unlock()
		if s.progress[user] == login {
			s.finishLoginLocked(user, "expired")
		}
	})
	return login.response(), nil
}

func (s *chatGPTService) finishLoginLocked(user, result string) {
	if login := s.progress[user]; login != nil {
		login.timer.Stop()
		if login.cancel != nil {
			login.cancel()
		}
		delete(s.pending, login.state)
		delete(s.progress, user)
	}
	if result == "" {
		delete(s.status, user)
	} else {
		s.status[user] = result
	}
}

func (s *chatGPTService) activeLoginLocked(user string) *chatGPTLogin {
	login := s.progress[user]
	if login != nil && !login.expires.After(time.Now()) {
		s.finishLoginLocked(user, "expired")
		return nil
	}
	return login
}

func (s *chatGPTService) resume(user, attemptID string) (ChatGPTProviderActionResponse, error) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	login := s.activeLoginLocked(user)
	if login == nil || login.cancel != nil || attemptID != "" && attemptID != login.attemptID() {
		return ChatGPTProviderActionResponse{}, errChatGPTSignInRequired
	}
	return login.response(), nil
}

func (s *chatGPTService) cancelLogin(user, attemptID string) error {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	login := s.activeLoginLocked(user)
	if attemptID != "" && (login == nil || attemptID != login.attemptID()) {
		return errChatGPTSignInRequired
	}
	s.finishLoginLocked(user, "")
	return nil
}

func (s *chatGPTService) setResult(user, result string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.progress[user] == nil {
		s.status[user] = result
	}
}

func (s *chatGPTService) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	query := r.URL.Query()
	state := query.Get("state")
	s.loginMu.Lock()
	login := s.pending[state]
	if login == nil || s.activeLoginLocked(login.user) != login {
		s.loginMu.Unlock()
		http.Error(w, "This ChatGPT sign-in request has expired. Return to LazyMind and try again.", http.StatusBadRequest)
		return
	}
	delete(s.pending, state)
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	login.authorizationURL, login.cancel = "", cancel
	s.loginMu.Unlock()

	profile, result := s.exchangeLogin(ctx, login, query)
	switch s.completeLogin(ctx, login, profile, result) {
	case "":
		http.Error(w, "This sign-in request is no longer active. Return to LazyMind.", http.StatusConflict)
	case "connected":
		fmt.Fprintln(w, "ChatGPT is connected. You can close this tab and return to LazyMind.")
	default:
		http.Error(w, "ChatGPT sign-in did not complete. Return to LazyMind for details.", http.StatusBadRequest)
	}
}

func (s *chatGPTService) completeLogin(ctx context.Context, login *chatGPTLogin, profile chatGPTAccount, result string) string {
	if profile.ClientID != "" {
		lock := s.profileLock(login.user)
		lock.Lock()
		defer lock.Unlock()
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.activeLoginLocked(login.user) != login {
		return ""
	}
	if ctx.Err() != nil {
		result = "failed"
	} else if profile.ClientID != "" {
		profiles, err := s.load(login.user)
		if prior := profiles.Accounts[profile.ClientID]; prior.Subject == profile.Subject {
			profile.HiddenModels = prior.HiddenModels
		}
		if err == nil && result == "connected" {
			previous := profiles.Active
			profiles.Accounts[profile.ClientID] = profile
			profiles.Active = profile.ClientID
			err = s.saveAndSync(ctx, login.db, login.user, login.name, profiles)
			if err == nil {
				s.dropGrant(login.user, previous)
			}
		} else if err == nil && profiles.Active != profile.ClientID {
			profiles.Accounts[profile.ClientID] = profile
			err = s.save(login.user, profiles)
		}
		if err != nil {
			result = "failed"
		}
	}
	s.finishLoginLocked(login.user, result)
	return result
}

func (s *chatGPTService) exchangeLogin(ctx context.Context, login *chatGPTLogin, query url.Values) (chatGPTAccount, string) {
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
	if response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnauthorized {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&failure)
		switch failure.Error {
		case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused":
			return tokens, errChatGPTSignInRequired
		}
	}
	if response.StatusCode != http.StatusOK {
		return tokens, errors.New("ChatGPT token request failed")
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&tokens); err != nil ||
		tokens.Access == "" || !strings.EqualFold(tokens.TokenType, "Bearer") || tokens.ExpiresIn <= 0 || tokens.ExpiresIn > 86400 {
		return chatGPTTokens{}, errors.New("invalid ChatGPT token response")
	}
	tokens.ExpiresAt = time.Now().Add(time.Duration(tokens.ExpiresIn) * time.Second)
	return tokens, nil
}

func (s *chatGPTService) renewLocked(ctx context.Context, db *gorm.DB, user string, profiles *chatGPTProfiles, account chatGPTAccount) (chatGPTAccount, error) {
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
	if errors.Is(err, errChatGPTSignInRequired) || (err == nil && tokens.Scope != "" && !hasChatGPTScopes(tokens.Scope)) {
		// A revoked refresh token must not make the account appear connected
		// again after a restart. Keep the registration for reauthorization.
		account.Tokens, account.Models = chatGPTTokens{}, nil
		profiles.Accounts[account.ClientID] = account
		s.dropGrant(user, account.ClientID)
		localCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if saveErr := s.saveAndSync(localCtx, db, user, "", *profiles); saveErr != nil {
			return chatGPTAccount{}, saveErr
		}
		return chatGPTAccount{}, errChatGPTSignInRequired
	}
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
	return account, nil
}
