package modelprovider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/secretcrypto"
	"lazymind/core/store"
)

const (
	chatGPTProviderName   = "ChatGPT Plan"
	chatGPTProviderPrefix = "chatgpt-plan-"
)

var (
	errChatGPTActiveAccount  = errors.New("Select the active ChatGPT account to manage models")
	errChatGPTModelSelection = errors.New("Select models from the current ChatGPT catalog")
)

type chatGPTModel struct {
	Slug       string `json:"slug"`
	Name       string `json:"display_name"`
	Visibility string `json:"visibility,omitempty"`
}

type chatGPTAccount struct {
	ClientID     string          `json:"client_id"`
	Subject      string          `json:"subject"`
	Email        string          `json:"email"`
	Tokens       chatGPTTokens   `json:"tokens"`
	Models       []chatGPTModel  `json:"models"`
	HiddenModels map[string]bool `json:"hidden_models,omitempty"`
	NeedsConsent bool            `json:"needs_consent,omitempty"`
}

func (a chatGPTAccount) connected() bool {
	return a.Tokens.Refresh != "" && hasChatGPTScopes(a.Tokens.Scope)
}

// Keep local choices separate from the remote catalog. A temporarily missing
// slug stays hidden when the account discovers it again.
func (a *chatGPTAccount) setModelVisibility(slugs []string, hide bool) error {
	if len(slugs) == 0 || len(slugs) > maxBatchGroupModels {
		return errChatGPTModelSelection
	}
	known := make(map[string]bool, len(a.Models))
	for _, model := range a.Models {
		known[model.Slug] = true
	}
	for _, slug := range slugs {
		if !known[slug] {
			return errChatGPTModelSelection
		}
	}
	if hide && a.HiddenModels == nil {
		a.HiddenModels = make(map[string]bool)
	}
	for _, slug := range slugs {
		if hide {
			a.HiddenModels[slug] = true
		} else {
			delete(a.HiddenModels, slug)
		}
	}
	return nil
}

type chatGPTProfiles struct {
	Active   string                    `json:"active"`
	Accounts map[string]chatGPTAccount `json:"accounts"`
}

type chatGPTAccountSummary struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Connected bool   `json:"connected"`
}

type ChatGPTProviderStatus struct {
	Active       string                  `json:"active"`
	Accounts     []chatGPTAccountSummary `json:"accounts"`
	Models       []chatGPTModel          `json:"models"`
	HiddenModels []string                `json:"hidden_models,omitempty"`
	Result       string                  `json:"result"`
	AttemptID    string                  `json:"attempt_id,omitempty"`
	ExpiresAt    string                  `json:"expires_at,omitempty"`
}

type ChatGPTProviderAction struct {
	Action     string   `json:"action"`
	AccountID  string   `json:"account_id,omitempty"`
	ModelSlugs []string `json:"model_slugs,omitempty"`
	AttemptID  string   `json:"attempt_id,omitempty"`
}

type ChatGPTProviderActionResponse struct {
	AuthorizationURL      string `json:"authorization_url,omitempty"`
	AttemptID             string `json:"attempt_id,omitempty"`
	ExpiresAt             string `json:"expires_at,omitempty"`
	RevocationUnconfirmed bool   `json:"revocation_unconfirmed,omitempty"`
}

// A local Compose install needs a fixed, loopback-published port and a
// persistent credential vault. Other server deployments remain opted out.
func chatGPTComposePort() string {
	return strings.TrimSpace(os.Getenv("LAZYMIND_CHATGPT_PLAN_PORT"))
}

func chatGPTDirectory() string {
	if port := chatGPTComposePort(); port != "" {
		keys := strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_KEY_DIR"))
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || !filepath.IsAbs(keys) {
			return ""
		}
		return filepath.Join(filepath.Dir(keys), "chatgpt")
	}
	root := strings.TrimSpace(os.Getenv("LAZYMIND_RUNTIME_ROOT"))
	if !strings.EqualFold(os.Getenv("LAZYMIND_RUNTIME_MODE"), "local") || !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, "provider-connections", "chatgpt")
}

func (s *chatGPTService) directory() string {
	if s.root != "" {
		return s.root
	}
	return chatGPTDirectory()
}

func chatGPTID(prefix, value string) string {
	sum := sha256.Sum256([]byte(value))
	return prefix + hex.EncodeToString(sum[:20])
}

func chatGPTProviderID(user string) string {
	return chatGPTID(chatGPTProviderPrefix, user)
}

func chatGPTGroupID(user, client string) string {
	return chatGPTID("cg-", user+"\x00"+client)
}

func isChatGPTProviderID(id string) bool {
	return strings.HasPrefix(id, chatGPTProviderPrefix)
}

// Compose has a persistent vault but no runtime-manager device key.
func chatGPTUsesDeviceKey() bool {
	return chatGPTComposePort() == "" && strings.EqualFold(os.Getenv("LAZYMIND_RUNTIME_MODE"), "local")
}

// Keep subscriptions bound to their local owner even if profile files are swapped.
func chatGPTDeviceKey(id string) (string, error) {
	key := configuredModelProviderKey()
	if key == "" {
		return "", errors.New("missing local model provider key")
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("lazymind/chatgpt/v1\x00" + id))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (s *chatGPTService) load(user string) (chatGPTProfiles, error) {
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	profiles := chatGPTProfiles{Accounts: make(map[string]chatGPTAccount)}
	dir := s.directory()
	if dir == "" {
		return profiles, errChatGPTSignInRequired
	}
	id := chatGPTProviderID(user)
	ciphertext, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return profiles, nil
	}
	if err != nil {
		return profiles, err
	}
	var data []byte
	var deviceFormat bool
	local := chatGPTUsesDeviceKey()
	if local {
		key, err := chatGPTDeviceKey(id)
		if err != nil {
			return profiles, err
		}
		data, deviceFormat, err = secretcrypto.DecodeAESGCM(ciphertext, key)
		if err != nil {
			return profiles, err
		}
	}
	if !deviceFormat {
		decoded, err := decryptModelProviderAPIKeyForGroup(user, id, 1, string(ciphertext))
		if err != nil {
			return profiles, err
		}
		data = []byte(decoded)
	}
	defer clear(data)
	if err := json.Unmarshal(data, &profiles); err != nil {
		return profiles, err
	}
	if local && !deviceFormat {
		// Preserve the original JSON (including unknown fields). An unsuccessful
		// atomic replacement leaves the old profile readable for the next attempt.
		_ = s.writeProfiles(id, data)
	}
	if profiles.Accounts == nil {
		profiles.Accounts = make(map[string]chatGPTAccount)
	}
	return profiles, nil
}

func writeChatGPTFile(dir, name string, value []byte) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".chatgpt-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(value); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, name))
}

func (s *chatGPTService) hostIDLocked() (string, error) {
	dir := s.directory()
	if dir == "" {
		return "", errChatGPTSignInRequired
	}
	const file = "host-id"
	data, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, os.ErrNotExist) {
		id := "urn:uuid:" + uuid.NewString()
		return id, writeChatGPTFile(dir, file, []byte(id))
	}
	return string(data), err
}

func (s *chatGPTService) save(user string, profiles chatGPTProfiles) error {
	data, err := json.Marshal(profiles)
	if err != nil {
		return err
	}
	defer clear(data)
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	id := chatGPTProviderID(user)
	if chatGPTUsesDeviceKey() {
		return s.writeProfiles(id, data)
	}
	ciphertext, err := encryptModelProviderAPIKeyBytes(credentialKeyManager(), user, id, 1, data)
	if err != nil {
		return err
	}
	return writeChatGPTFile(s.directory(), id+".json", []byte(ciphertext))
}

func (s *chatGPTService) writeProfiles(id string, data []byte) error {
	key, err := chatGPTDeviceKey(id)
	if err != nil {
		return err
	}
	ciphertext, err := secretcrypto.EncodeAESGCM(data, key)
	if err != nil {
		return err
	}
	return writeChatGPTFile(s.directory(), id+".json", ciphertext)
}

func ensureChatGPTProvider(db *gorm.DB, user, name string) error {
	now := time.Now()
	row := orm.UserModelProvider{
		ID: chatGPTProviderID(user), Name: chatGPTProviderName,
		ProtocolName: chatGPTProviderName, Category: defaultProviderCategory,
		BaseURL: chatGPTResource, Capabilities: "has_models",
		BaseModel: orm.BaseModel{CreateUserID: user, CreateUserName: name, CreatedAt: now, UpdatedAt: now},
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

func (s *chatGPTService) saveAndSync(ctx context.Context, db *gorm.DB, user, name string, profiles chatGPTProfiles) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := syncChatGPTModels(tx, user, name, profiles); err != nil {
			return err
		}
		return s.save(user, profiles)
	})
}

func syncChatGPTModels(tx *gorm.DB, user, name string, profiles chatGPTProfiles) error {
	if err := ensureChatGPTProvider(tx, user, name); err != nil {
		return err
	}
	now := time.Now()
	providerID := chatGPTProviderID(user)
	// Serialize changes to the model list and its defaults with SetSelectedModels.
	if err := lockProvider(tx, &orm.UserModelProvider{ID: providerID, BaseModel: orm.BaseModel{CreateUserID: user}}); err != nil {
		return err
	}
	active := profiles.Accounts[profiles.Active]
	activeGroup := ""
	if active.connected() {
		activeGroup = chatGPTGroupID(user, profiles.Active)
	}
	if err := tx.Model(&orm.UserModelProviderGroup{}).
		Where("user_model_provider_id = ? AND create_user_id = ? AND id <> ? AND deleted_at IS NULL", providerID, user, activeGroup).
		Updates(map[string]any{"deleted_at": now, "is_verified": false}).Error; err != nil {
		return err
	}
	if activeGroup == "" {
		return nil
	}
	group := orm.UserModelProviderGroup{
		ID: activeGroup, UserModelProviderID: providerID, Name: chatGPTProviderName, BaseURL: chatGPTResource,
		IsVerified: true, CredentialRevision: 1,
		BaseModel: orm.BaseModel{CreateUserID: user, CreateUserName: name, CreatedAt: now, UpdatedAt: now},
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{"deleted_at": nil, "is_verified": true, "updated_at": now}),
	}).Create(&group).Error; err != nil {
		return err
	}
	names := make([]string, 0, len(active.Models))
	var hiddenIDs []string
	for _, item := range active.Models {
		id := chatGPTID("cgm-", activeGroup+"\x00"+item.Slug)
		if active.HiddenModels[item.Slug] {
			hiddenIDs = append(hiddenIDs, id)
			continue
		}
		names = append(names, item.Slug)
		row := orm.UserModelProviderGroupModel{
			ID:                  id,
			UserModelProviderID: providerID, UserModelProviderGroupID: activeGroup,
			ProviderName: chatGPTProviderName, Name: item.Slug, ModelType: "llm",
			BaseModel: group.BaseModel,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.Assignments(map[string]any{"deleted_at": nil, "updated_at": now}),
		}).Create(&row).Error; err != nil {
			return err
		}
	}
	if len(hiddenIDs) != 0 {
		// Match DeleteGroupModel: re-adding a model never reinstates a default.
		if err := tx.Where("user_id = ? AND user_model_provider_group_model_id IN ?", user, hiddenIDs).
			Delete(&orm.UserSelectedModel{}).Error; err != nil {
			return err
		}
	}
	missing := tx.Model(&orm.UserModelProviderGroupModel{}).
		Where("user_model_provider_group_id = ? AND deleted_at IS NULL", activeGroup)
	if len(names) != 0 {
		missing = missing.Where("name NOT IN ?", names)
	}
	return missing.Update("deleted_at", now).Error
}

// GuardChatGPTProviderMutation keeps OAuth suppliers out of API-key and endpoint management.
func GuardChatGPTProviderMutation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && isChatGPTProviderID(mux.Vars(r)["model_provider_id"]) {
			common.ReplyErr(w, "Manage this supplier through ChatGPT sign-in", http.StatusBadRequest)
			return
		}
		next(w, r)
	}
}

func (s *chatGPTService) dropGrant(user, client string) {
	if client == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grant := chatGPTRuntimeGrant{user: user, client: client}
	delete(s.grants, s.handles[grant])
	delete(s.handles, grant)
}

func (s *chatGPTService) runtimeConfiguration(user, group string) (RuntimeProviderConfiguration, error) {
	lock := s.profileLock(user)
	lock.Lock()
	defer lock.Unlock()
	profiles, err := s.load(user)
	if err != nil {
		return RuntimeProviderConfiguration{}, err
	}
	account, ok := profiles.Accounts[profiles.Active]
	if !ok || !account.connected() || group != chatGPTGroupID(user, account.ClientID) {
		return RuntimeProviderConfiguration{}, ErrProviderKeyDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.listenLocked(); err != nil {
		return RuntimeProviderConfiguration{}, err
	}
	grant := chatGPTRuntimeGrant{user: user, client: account.ClientID}
	key, exists := s.handles[grant]
	if !exists {
		key = chatGPTRandom()
		s.handles[grant], s.grants[key] = key, grant
	}
	return RuntimeProviderConfiguration{BaseURL: s.baseURL + "/v1/", APIKey: key, Protocol: "openai-responses"}, nil
}

func (s *chatGPTService) statusFor(user string) (ChatGPTProviderStatus, error) {
	// Profile writes use atomic replacement so polling can read the last
	// snapshot without waiting for a network request holding the profile lock.
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	profiles, err := s.load(user)
	login := s.activeLoginLocked(user)
	status := ChatGPTProviderStatus{Active: profiles.Active, Result: s.status[user], Accounts: []chatGPTAccountSummary{}, Models: []chatGPTModel{}}
	if login != nil {
		status.Result = "pending"
		if login.cancel != nil {
			status.Result = "exchanging"
		}
		status.AttemptID = login.attemptID()
		status.ExpiresAt = login.expires.Format(time.RFC3339)
	}
	for _, profile := range profiles.Accounts {
		status.Accounts = append(status.Accounts, chatGPTAccountSummary{ID: profile.ClientID, Email: profile.Email,
			Connected: profile.connected()})
		if profile.ClientID == profiles.Active {
			if profile.connected() {
				status.Models = append(status.Models, profile.Models...)
				for _, model := range profile.Models {
					if profile.HiddenModels[model.Slug] {
						status.HiddenModels = append(status.HiddenModels, model.Slug)
					}
				}
			} else if login == nil && (status.Result == "" || status.Result == "connected") {
				status.Result = "reauthorize"
			}
		}
	}
	sort.Slice(status.Accounts, func(i, j int) bool {
		a, b := status.Accounts[i], status.Accounts[j]
		if a.Email == b.Email {
			return a.ID < b.ID
		}
		return a.Email < b.Email
	})
	return status, err
}

func GetChatGPTProvider(w http.ResponseWriter, r *http.Request) {
	user := strings.TrimSpace(store.UserID(r))
	if chatGPTDirectory() == "" || user == "" {
		common.ReplyErr(w, "ChatGPT Plan is available in the local desktop runtime", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	status, err := chatGPT.statusFor(user)
	if err != nil {
		common.ReplyErr(w, "Could not read ChatGPT connections", http.StatusServiceUnavailable)
		return
	}
	common.ReplyOK(w, status)
}

func UpdateChatGPTProvider(w http.ResponseWriter, r *http.Request) {
	user := strings.TrimSpace(store.UserID(r))
	db := store.DB()
	if chatGPTDirectory() == "" || user == "" || db == nil {
		common.ReplyErr(w, "ChatGPT Plan is available in the local desktop runtime", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var request ChatGPTProviderAction
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, batchGroupModelBodyLimit)).Decode(&request); err != nil {
		common.ReplyErr(w, "Invalid ChatGPT connection request", http.StatusBadRequest)
		return
	}
	var response ChatGPTProviderActionResponse
	var err error
	switch request.Action {
	case "signin":
		response, err = chatGPT.start(db, user, store.UserName(r), request.AccountID)
	case "resume":
		response, err = chatGPT.resume(user, request.AttemptID)
	case "cancel", "activate", "refresh", "signout", "remove_models", "add_models":
		response.RevocationUnconfirmed, err = chatGPT.update(r.Context(), db, user, store.UserName(r), request)
	default:
		common.ReplyErr(w, "Unknown ChatGPT connection action", http.StatusBadRequest)
		return
	}
	if err != nil {
		if errors.Is(err, errChatGPTActiveAccount) || errors.Is(err, errChatGPTModelSelection) {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
			return
		}
		if errors.Is(err, errChatGPTSignInRequired) {
			common.ReplyErr(w, "ChatGPT sign-in required", http.StatusConflict)
			return
		}
		common.ReplyErr(w, "Could not update ChatGPT connection", http.StatusServiceUnavailable)
		return
	}
	common.ReplyOK(w, response)
}

func (s *chatGPTService) update(ctx context.Context, db *gorm.DB, user, name string, action ChatGPTProviderAction) (bool, error) {
	if action.Action == "cancel" {
		return false, s.cancelLogin(user, action.AttemptID)
	}
	lock := s.profileLock(user)
	lock.Lock()
	defer lock.Unlock()
	profiles, err := s.load(user)
	if err != nil {
		return false, err
	}
	id := action.AccountID
	if action.Action == "remove_models" || action.Action == "add_models" {
		account := profiles.Accounts[id]
		if id == "" || id != profiles.Active || !account.connected() {
			return false, errChatGPTActiveAccount
		}
		if err := account.setModelVisibility(action.ModelSlugs, action.Action == "remove_models"); err != nil {
			return false, err
		}
		profiles.Accounts[id] = account
		return false, s.saveAndSync(ctx, db, user, name, profiles)
	}
	if id == "" {
		id = profiles.Active
	}
	account, ok := profiles.Accounts[id]
	if !ok {
		return false, errChatGPTSignInRequired
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if action.Action == "signout" {
		return s.signOutLocked(ctx, db, user, name, profiles, account)
	}
	account, err = s.renewLocked(ctx, db, user, &profiles, account)
	if err != nil {
		return false, err
	}
	account.Models, err = s.catalog(ctx, account.Tokens.Access)
	if err != nil {
		return false, err
	}
	previous := profiles.Active
	profiles.Accounts[id], profiles.Active = account, id
	if err := s.saveAndSync(ctx, db, user, name, profiles); err != nil {
		return false, err
	}
	if previous != id {
		s.dropGrant(user, previous)
	}
	s.setResult(user, "connected")
	return false, nil
}

func (s *chatGPTService) signOutLocked(ctx context.Context, db *gorm.DB, user, name string, profiles chatGPTProfiles, account chatGPTAccount) (bool, error) {
	s.loginMu.Lock()
	priorLogin := s.progress[user]
	s.loginMu.Unlock()
	id := account.ClientID
	if profiles.Active == id {
		profiles.Active = ""
	}
	unconfirmed := false
	if account.Tokens.Refresh != "" {
		revokeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		unconfirmed = !s.revoke(revokeCtx, id, account.Tokens.Refresh)
		cancel()
	}
	account.Tokens, account.Models = chatGPTTokens{}, nil
	profiles.Accounts[id] = account
	localCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.saveAndSync(localCtx, db, user, name, profiles); err != nil {
		return false, err
	}
	s.dropGrant(user, id)
	s.loginMu.Lock()
	// Revocation may take seconds. Preserve any newer sign-in from another tab.
	if s.progress[user] == priorLogin {
		s.finishLoginLocked(user, "")
	}
	s.loginMu.Unlock()
	return unconfirmed, nil
}
