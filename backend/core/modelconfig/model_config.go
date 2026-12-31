package modelconfig

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/credentialvault"
	"lazymind/core/modelprovider"
	"lazymind/core/modelsettings"
	coreproviderconnection "lazymind/core/providerconnection"
)

const cloudToolTokenTimeout = 5 * time.Second

var cloudToolProviders = []string{"feishu", "github", "googledrive", "notion", "wechat"}

func IsCloudToolProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	for _, candidate := range cloudToolProviders {
		if provider == candidate {
			return true
		}
	}
	return false
}

// gmailimap is IMAP + a Google app password (not Gmail OAuth). App passwords skip
// Google Cloud OAuth client setup and are the more user-friendly connect path.
var mailToolProviders = []string{"gmailimap", "qqmail", "qqexmail", "netease163", "neteaseqiye"}

type cloudConnectionList struct {
	Data struct {
		Items []struct {
			ConnectionID      string `json:"connection_id"`
			Provider          string `json:"provider"`
			DisplayName       string `json:"display_name"`
			ProviderAccountID string `json:"provider_account_id"`
			Scope             string `json:"scope"`
			Status            string `json:"status"`
		} `json:"items"`
	} `json:"data"`
}

type cloudTokenResponse struct {
	Data struct {
		AccessToken string `json:"access_token"`
	} `json:"data"`
}

// LoadCloudToolConfig loads current user-scoped cloud credentials at execution time.
func LoadCloudToolConfig(ctx context.Context, userID string, includeDirectoryScopes ...bool) (map[string]any, error) {
	toolConfig := map[string]any{}
	scopes := map[string][]string{}
	for _, provider := range cloudToolProviders {
		tokens, err := LoadCloudProviderTokens(ctx, provider, userID, scopes)
		if err != nil {
			return nil, err
		}
		if len(tokens) == 1 {
			toolConfig[provider] = tokens[0]
		} else if len(tokens) > 1 {
			toolConfig[provider] = tokens
		}
	}
	if len(scopes) > 0 && len(includeDirectoryScopes) > 0 && includeDirectoryScopes[0] {
		// Tool configuration transports strings or string lists, not nested maps.
		encoded, err := json.Marshal(scopes)
		if err != nil {
			return nil, err
		}
		toolConfig["document_directory_scopes"] = string(encoded)
	}
	mailCredentials, err := LoadMailToolConfig(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(mailCredentials) == 1 {
		toolConfig["mail"] = mailCredentials[0]
	} else if len(mailCredentials) > 1 {
		toolConfig["mail"] = mailCredentials
	}
	return toolConfig, nil
}

// LoadMailToolConfig returns JSON credentials for every chat-enabled mailbox.
func LoadMailToolConfig(ctx context.Context, userID string) ([]string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	credentials := make([]string, 0)
	for _, provider := range mailToolProviders {
		items, err := loadMailProviderCredentials(ctx, provider, userID)
		if err != nil {
			return nil, err
		}
		credentials = append(credentials, items...)
	}
	return credentials, nil
}

func loadMailProviderCredentials(ctx context.Context, provider, userID string) ([]string, error) {
	headers := map[string]string{}
	if token := strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN")); token != "" {
		headers["X-LazyMind-Internal-Token"] = token
	}
	listURL := fmt.Sprintf("%s/v1/cloud/connections/internal/chat-enabled?provider=%s&owner_user_id=%s",
		common.AuthServiceBaseURL(), url.QueryEscape(provider), url.QueryEscape(userID))
	var connections cloudConnectionList
	if err := common.ApiGet(ctx, listURL, headers, &connections, cloudToolTokenTimeout); err != nil {
		return nil, fmt.Errorf("list chat-enabled %s connections: %w", provider, err)
	}
	out := make([]string, 0, len(connections.Data.Items))
	for _, item := range connections.Data.Items {
		connectionID := strings.TrimSpace(item.ConnectionID)
		if connectionID == "" {
			continue
		}
		tokenURL := fmt.Sprintf("%s/v1/cloud/connections/%s/token?user_id=%s",
			common.AuthServiceBaseURL(), url.PathEscape(connectionID), url.QueryEscape(userID))
		var response cloudTokenResponse
		if err := common.ApiGet(ctx, tokenURL, headers, &response, cloudToolTokenTimeout); err != nil {
			continue
		}
		secret := strings.TrimSpace(response.Data.AccessToken)
		if secret == "" {
			continue
		}
		email := strings.TrimSpace(item.DisplayName)
		if email == "" {
			email = strings.TrimSpace(item.ProviderAccountID)
		}
		payload, err := json.Marshal(map[string]string{
			"provider":      provider,
			"email":         email,
			"secret":        secret,
			"scope":         strings.TrimSpace(item.Scope),
			"connection_id": connectionID,
			"status":        strings.TrimSpace(item.Status),
		})
		if err != nil {
			return nil, err
		}
		out = append(out, string(payload))
	}
	return out, nil
}

func LoadCloudProviderTokens(ctx context.Context, provider, userID string, scopeOutput ...map[string][]string) ([]string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	userID = strings.TrimSpace(userID)
	if provider == "" || userID == "" {
		return nil, nil
	}
	headers := map[string]string{}
	if token := strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN")); token != "" {
		headers["X-LazyMind-Internal-Token"] = token
	}
	listURL := fmt.Sprintf("%s/v1/cloud/connections/internal/chat-enabled?provider=%s&owner_user_id=%s",
		common.AuthServiceBaseURL(), url.QueryEscape(provider), url.QueryEscape(userID))
	var connections cloudConnectionList
	if err := common.ApiGet(ctx, listURL, headers, &connections, cloudToolTokenTimeout); err != nil {
		return nil, fmt.Errorf("list chat-enabled %s connections: %w", provider, err)
	}
	tokens := make([]string, 0, len(connections.Data.Items))
	for _, item := range connections.Data.Items {
		connectionID := strings.TrimSpace(item.ConnectionID)
		if connectionID == "" {
			continue
		}
		if len(scopeOutput) > 0 {
			identity := strings.TrimSpace(item.ProviderAccountID)
			if identity == "" {
				identity = "connection:" + connectionID
			}
			scopeOutput[0][provider] = append(scopeOutput[0][provider], identity)
		}
		var bridge *coreproviderconnection.ProviderConnectionBridge = coreproviderconnection.DefaultService()
		if bridge != nil {
			capability := "chat.read"
			if provider == "feishu" {
				capability = "chat.search"
			}
			resolved, err := bridge.ResolveAccessToken(ctx, coreproviderconnection.ResolveRequest{
				AuthConnectionID: connectionID, UserID: userID, SourceID: "chat:" + provider,
				BindingID: "chat:" + connectionID, Consumer: "chat", RequiredCapability: capability,
			})
			if err != nil {
				return nil, fmt.Errorf("resolve %s connection %s: %w", provider, connectionID, err)
			}
			if strings.TrimSpace(resolved.AccessToken) == "" {
				return nil, fmt.Errorf("resolve %s connection %s: empty access token", provider, connectionID)
			}
			tokens = append(tokens, strings.TrimSpace(resolved.AccessToken))
			continue
		}
		legacyTokenURL := fmt.Sprintf("%s/v1/cloud/"+"connections/%s/token?user_id=%s",
			common.AuthServiceBaseURL(), url.PathEscape(connectionID), url.QueryEscape(userID))
		var response cloudTokenResponse
		if err := common.ApiGet(ctx, legacyTokenURL, headers, &response, cloudToolTokenTimeout); err != nil {
			return nil, fmt.Errorf("read %s connection %s token: %w", provider, connectionID, err)
		}
		if strings.TrimSpace(response.Data.AccessToken) == "" {
			return nil, fmt.Errorf("read %s connection %s: empty access token", provider, connectionID)
		}
		tokens = append(tokens, strings.TrimSpace(response.Data.AccessToken))
	}
	return tokens, nil
}

type SelectedRuntimeModel struct {
	RuntimeGroupID     string `gorm:"column:runtime_group_id"`
	RuntimeProviderID  string `gorm:"column:runtime_provider_id"`
	ProviderGroupID    string `gorm:"column:provider_group_id"`
	CredentialRevision int64  `gorm:"column:credential_revision"`
	// RuntimeIdentity is the catalog identity used to choose a LazyLLM
	// adapter. It is separate from ProviderName, which may be an
	// OpenAI-compatible protocol for local vLLM/LMDeploy providers.
	RuntimeIdentity    string `gorm:"column:runtime_identity"`
	ModelType          string
	TechnicalModelType string
	Vision             bool
	ModelSettings      string                                  `gorm:"column:model_settings"`
	RequestAdvanced    credentialvault.ProviderRequestAdvanced `gorm:"-" json:"-"`
	RequestProtocol    string                                  `gorm:"-" json:"-"`
	IsDefault          bool
	ProviderName       string
	ModelName          string
	BaseURL            string
	APIKey             string
	APIKeyCiphertext   string
	SkipAuth           bool `gorm:"-"`
	MaxInputTokens     *string
	InputTokenLimit    *string
	MaxOutputTokens    *string
}

// LoadMaxInputTokens returns the configured context window for a runtime model role.
// It follows the same own-selection then shared-selection precedence as LoadLLMConfig.
func LoadMaxInputTokens(ctx context.Context, db *gorm.DB, userID, modelType string) (*string, error) {
	if db.Migrator().HasTable(&orm.UserSelectedCloudModel{}) {
		var count int64
		if err := db.WithContext(ctx).Model(&orm.UserSelectedCloudModel{}).
			Where("user_id = ? AND model_type = ?", strings.TrimSpace(userID), modelType).
			Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, nil
		}
	}
	var row struct {
		SelectionID    string  `gorm:"column:selection_id"`
		MaxInputTokens *string `gorm:"column:max_input_tokens"`
	}
	err := db.WithContext(ctx).
		Table("user_selected_models usm").
		Select("usm.id AS selection_id, m.max_input_tokens").
		Joins("JOIN user_model_provider_group_models m ON m.id = usm.user_model_provider_group_model_id AND m.create_user_id = usm.user_id AND m.deleted_at IS NULL").
		Where("usm.user_id = ? AND usm.model_type = ?", strings.TrimSpace(userID), modelType).
		Limit(1).Scan(&row).Error
	if err != nil || row.SelectionID != "" {
		return row.MaxInputTokens, err
	}
	row = struct {
		SelectionID    string  `gorm:"column:selection_id"`
		MaxInputTokens *string `gorm:"column:max_input_tokens"`
	}{}
	err = db.WithContext(ctx).
		Table("user_selected_models usm").
		Select("usm.id AS selection_id, m.max_input_tokens").
		Joins("JOIN user_model_provider_group_models m ON m.id = usm.user_model_provider_group_model_id AND m.deleted_at IS NULL").
		Where("usm.share = ? AND usm.model_type = ?", true, modelType).
		Limit(1).Scan(&row).Error
	return row.MaxInputTokens, err
}

func LoadLLMConfig(ctx context.Context, db *gorm.DB, userID string) (map[string]any, error) {
	return loadLLMConfig(ctx, db, userID, false)
}

// LoadLLMConfigWithEvolution replaces only evo_llm, without resolving credentials
// for a default that this task will not use. All other role rules stay unchanged.
func LoadLLMConfigWithEvolution(ctx context.Context, db *gorm.DB, userID string, evolution map[string]any) (map[string]any, error) {
	config, err := loadLLMConfig(ctx, db, userID, true)
	if err != nil {
		return nil, err
	}
	if config == nil {
		config = make(map[string]any)
	}
	config["evo_llm"] = evolution
	return config, nil
}

func loadLLMConfig(ctx context.Context, db *gorm.DB, userID string, omitEvolution bool) (map[string]any, error) {
	return loadLLMConfigWithOptions(ctx, db, userID, omitEvolution, false, runtimeCredentials{})
}

// loadLLMConfigWithOptions keeps the legacy role loading behavior while allowing
// chat runtime preparation to omit the chat role and reuse credential results.
func loadLLMConfigWithOptions(ctx context.Context, db *gorm.DB, userID string, omitEvolution, omitChat bool, credentials runtimeCredentials) (map[string]any, error) {
	globalEmbedding, globalEmbeddingRow, err := loadGlobalEmbeddingRuntime(ctx, db, credentials)
	if err != nil {
		return nil, err
	}
	selectionScope := func(query *gorm.DB) *gorm.DB {
		if globalEmbedding {
			query = query.Where("LOWER(TRIM(usm.model_type)) <> ?", "embed_main")
		}
		if omitEvolution {
			query = query.Where("usm.model_type <> ?", "evo_llm")
		}
		if omitChat {
			query = query.Where("LOWER(TRIM(usm.model_type)) <> ?", "llm")
		}
		return query
	}
	// Step 1: load the user's own selections.
	var ownRows []SelectedRuntimeModel
	err = db.WithContext(ctx).
		Table("user_selected_models usm").
		Scopes(selectionScope).
		Select(
			"usm.model_type, "+
				"m.model_type AS technical_model_type, m.vision, m.model_settings, "+
				"m.is_default, "+
				"m.provider_name, "+
				"m.name AS model_name, m.user_model_provider_id AS runtime_provider_id, "+
				"g.id AS runtime_group_id, g.id AS provider_group_id, g.credential_revision, g.base_url, "+
				"g.api_key, g.api_key_ciphertext, "+
				"m.max_input_tokens, m.input_token_limit, m.max_output_tokens",
		).
		Joins(
			"JOIN user_model_provider_group_models m ON "+
				"m.id = usm.user_model_provider_group_model_id AND "+
				"m.create_user_id = usm.user_id AND "+
				"m.deleted_at IS NULL",
		).
		Joins(
			"JOIN user_model_provider_groups g ON "+
				"g.id = m.user_model_provider_group_id AND "+
				"g.create_user_id = usm.user_id AND "+
				"g.user_model_provider_id = m.user_model_provider_id AND "+
				"g.deleted_at IS NULL",
		).
		Where("usm.user_id = ?", strings.TrimSpace(userID)).
		Scan(&ownRows).Error
	if err != nil {
		return nil, err
	}
	populateRuntimeIdentities(ctx, db, ownRows)
	ownRows = eligibleRuntimeModels(ownRows)
	availableOwn := make([]SelectedRuntimeModel, 0, len(ownRows))
	blockedOwnTypes := make(map[string]struct{})
	var ownCredentialError error
	for _, row := range ownRows {
		candidate := []SelectedRuntimeModel{row}
		if err := decryptRuntimeModelsWithCache(ctx, db, candidate, credentials); err != nil {
			blockedOwnTypes[strings.ToLower(strings.TrimSpace(row.ModelType))] = struct{}{}
			if ownCredentialError == nil {
				ownCredentialError = err
			}
			continue
		}
		availableOwn = append(availableOwn, candidate[0])
	}
	ownRows = availableOwn

	var cloudSelections []orm.UserSelectedCloudModel
	if db.Migrator().HasTable(&orm.UserSelectedCloudModel{}) {
		if err := db.WithContext(ctx).
			Where("user_id = ?", strings.TrimSpace(userID)).
			Order("model_type ASC").
			Find(&cloudSelections).Error; err != nil {
			return nil, err
		}
	}
	activeCloudTypes := make(map[string]struct{}, len(cloudSelections))
	unresolvedCloudTypes := make(map[string]struct{}, len(cloudSelections))
	resolvedCloudRows := make([]SelectedRuntimeModel, 0, len(cloudSelections))
	for _, selection := range cloudSelections {
		if globalEmbedding && strings.EqualFold(strings.TrimSpace(selection.ModelType), "embed_main") {
			continue
		}
		if omitChat && strings.EqualFold(strings.TrimSpace(selection.ModelType), "llm") {
			continue
		}
		resolved, available, err := ResolveCloudRuntimeModel(ctx, selection.ModelType, selection.PublicModelKey)
		if err != nil || !available {
			// Keep the user's stored Cloud preference, but let the dormant local
			// selection (or a shared selection below) serve as a temporary runtime
			// fallback while Cloud is signed out or unavailable.
			unresolvedCloudTypes[strings.ToLower(strings.TrimSpace(selection.ModelType))] = struct{}{}
			continue
		}
		normalized := strings.ToLower(strings.TrimSpace(selection.ModelType))
		activeCloudTypes[normalized] = struct{}{}
		resolvedCloudRows = append(resolvedCloudRows, resolved)
	}
	activeOwnRows := make([]SelectedRuntimeModel, 0, len(ownRows))
	for _, row := range ownRows {
		if _, cloudActive := activeCloudTypes[strings.ToLower(strings.TrimSpace(row.ModelType))]; !cloudActive {
			activeOwnRows = append(activeOwnRows, row)
		}
	}
	ownRows = activeOwnRows

	coveredTypes := make(map[string]struct{}, len(ownRows)+len(resolvedCloudRows))
	rows := make([]SelectedRuntimeModel, 0, len(ownRows)+len(resolvedCloudRows))
	rows = append(rows, ownRows...)
	rows = append(rows, resolvedCloudRows...)
	if len(rows) == 0 && ownCredentialError != nil {
		return nil, ownCredentialError
	}
	for modelType := range blockedOwnTypes {
		// A disabled explicit selection must not silently borrow another user's
		// supplier; unrelated roles can continue with their own credentials.
		coveredTypes[modelType] = struct{}{}
	}
	for _, row := range rows {
		coveredTypes[strings.ToLower(strings.TrimSpace(row.ModelType))] = struct{}{}
	}

	// Step 2: for model_types not covered by the user, fall back to share=true rows.
	var sharedRows []SelectedRuntimeModel
	err = db.WithContext(ctx).
		Table("user_selected_models usm").
		Scopes(selectionScope).
		Select(
			"usm.model_type, "+
				"m.model_type AS technical_model_type, m.vision, m.model_settings, "+
				"m.is_default, "+
				"m.provider_name, "+
				"m.name AS model_name, m.user_model_provider_id AS runtime_provider_id, "+
				"g.id AS runtime_group_id, g.id AS provider_group_id, g.credential_revision, g.base_url, "+
				"g.api_key, g.api_key_ciphertext, "+
				"m.max_input_tokens, m.input_token_limit, m.max_output_tokens",
		).
		Joins(
			"JOIN user_model_provider_group_models m ON "+
				"m.id = usm.user_model_provider_group_model_id AND "+
				"m.create_user_id = usm.user_id AND "+
				"m.deleted_at IS NULL",
		).
		Joins(
			"JOIN user_model_provider_groups g ON "+
				"g.id = m.user_model_provider_group_id AND "+
				"g.create_user_id = usm.user_id AND "+
				"g.user_model_provider_id = m.user_model_provider_id AND "+
				"g.deleted_at IS NULL AND g.is_verified = ?",
			true,
		).
		Where("usm.share = ?", true).
		Scan(&sharedRows).Error
	if err != nil {
		return nil, err
	}
	populateRuntimeIdentities(ctx, db, sharedRows)
	sharedRows = eligibleRuntimeModels(sharedRows)

	// Explicit own/Cloud selections take priority; shared rows fill missing types.
	for _, row := range sharedRows {
		normalized := strings.ToLower(strings.TrimSpace(row.ModelType))
		if _, covered := coveredTypes[normalized]; !covered {
			candidate := []SelectedRuntimeModel{row}
			if err := decryptRuntimeModelsWithCache(ctx, db, candidate, credentials); err != nil {
				continue
			}
			rows = append(rows, candidate[0])
			coveredTypes[normalized] = struct{}{}
		}
	}
	baseCount := len(rows)
	rows = fillMissingRolesFromRuntimeProvider(ctx, rows)
	if len(unresolvedCloudTypes) > 0 && len(rows) > baseCount {
		filtered := append([]SelectedRuntimeModel(nil), rows[:baseCount]...)
		for _, row := range rows[baseCount:] {
			if _, blocked := unresolvedCloudTypes[strings.ToLower(strings.TrimSpace(row.ModelType))]; !blocked {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}

	if omitChat {
		filtered := rows[:0]
		for _, row := range rows {
			if !strings.EqualFold(strings.TrimSpace(row.ModelType), "llm") {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	if globalEmbedding {
		filtered := rows[:0]
		for _, row := range rows {
			if !strings.EqualFold(strings.TrimSpace(row.ModelType), "embed_main") {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
		if globalEmbeddingRow != nil {
			rows = append(rows, *globalEmbeddingRow)
		}
	}
	return BuildLLMConfig(rows), nil
}

func LoadOCRConfig(ctx context.Context, db *gorm.DB, userID string) (map[string]any, error) {
	row, err := loadSelectedProviderConfig(ctx, db, strings.TrimSpace(userID), "ocr", false)
	if err != nil {
		return nil, err
	}
	if row == nil {
		row, err = loadSelectedProviderConfig(ctx, db, "", "ocr", true)
		if err != nil {
			return nil, err
		}
	}
	if row == nil {
		return nil, nil
	}
	ocrType := normalizeOCRType(row.ProviderName)
	if ocrType == "" {
		return nil, nil
	}
	config := map[string]any{
		"ocr_type": ocrType,
		"ocr_url":  row.BaseURL,
	}
	if authValue := normalizeOCRAuthValue(row.APIKey); authValue != nil {
		config["ocr_auth"] = map[string]any{ocrType: authValue}
	}
	return config, nil
}

// DefaultSearchToolConfig uses Keenable's public endpoint without storing a key.
func DefaultSearchToolConfig() map[string]any {
	return map[string]any{"keenable": "public"}
}

// LoadSearchToolConfig returns the selected web-search credential in the
// dynamic tool-auth shape consumed by the algorithm service. Workflow attempts
// use this alongside LoadLLMConfig because their durable/public Attempt context
// intentionally does not persist Host-private credentials.
func LoadSearchToolConfig(ctx context.Context, db *gorm.DB, userID string) (map[string]any, error) {
	row, err := loadSelectedProviderConfig(ctx, db, strings.TrimSpace(userID), "search", false)
	if err != nil {
		return nil, err
	}
	if row == nil {
		row, err = loadSelectedProviderConfig(ctx, db, "", "search", true)
		if err != nil {
			return nil, err
		}
	}
	if row == nil {
		return DefaultSearchToolConfig(), nil
	}
	toolName := normalizeSearchToolName(row.ProviderName)
	if toolName == "" {
		return DefaultSearchToolConfig(), nil
	}
	keys := splitOCRAuthKeys(row.APIKey)
	if len(keys) == 0 {
		return DefaultSearchToolConfig(), nil
	}
	var value any = keys[0]
	if len(keys) > 1 {
		value = keys
	}
	return map[string]any{toolName: value}, nil
}

// LoadAcademicSearchToolConfig returns the selected academic-search
// credential in the dynamic tool-auth shape consumed by the algorithm
// service. Sciverse is configured as a datasource rather than a generic web
// search provider, so it must be resolved independently from
// LoadSearchToolConfig.
func LoadAcademicSearchToolConfig(ctx context.Context, db *gorm.DB, userID string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	row, err := loadSelectedProviderConfig(ctx, db, userID, "datasource", false)
	if err != nil {
		return nil, err
	}
	if row == nil || normalizeSearchToolName(row.ProviderName) != "sciverse" {
		row, err = loadConfiguredSciverseDatasource(ctx, db, userID)
		if err != nil {
			return nil, err
		}
	}
	if row == nil {
		row, err = loadSelectedProviderConfig(ctx, db, "", "datasource", true)
		if err != nil {
			return nil, err
		}
	}
	if row == nil || normalizeSearchToolName(row.ProviderName) != "sciverse" {
		return nil, nil
	}
	value := normalizeOCRAuthValue(row.APIKey)
	if value == nil {
		return nil, nil
	}
	return map[string]any{"sciverse": value}, nil
}

// LoadToolConfigForCapabilities loads Host-private credentials only for tools
// declared by the current Workflow node. The declaration is the SubAgent tool
// allowlist; a local-only step therefore receives no search or cloud secrets.
func LoadToolConfigForCapabilities(
	ctx context.Context,
	db *gorm.DB,
	userID string,
	capabilities []string,
) (map[string]any, error) {
	allowed := make(map[string]struct{}, len(capabilities))
	for _, capability := range capabilities {
		name := strings.ToLower(strings.TrimSpace(capability))
		if name != "" {
			allowed[name] = struct{}{}
		}
	}
	merge := func(target map[string]any, source map[string]any) map[string]any {
		if target == nil && len(source) > 0 {
			target = map[string]any{}
		}
		for key, value := range source {
			target[key] = value
		}
		return target
	}
	has := func(name string) bool {
		_, ok := allowed[name]
		return ok
	}

	var config map[string]any
	if has("web_search") {
		entry, err := LoadSearchToolConfig(ctx, db, userID)
		if err != nil {
			return nil, err
		}
		config = merge(config, entry)
	}
	if has("academic_search") {
		entry, err := LoadAcademicSearchToolConfig(ctx, db, userID)
		if err != nil {
			return nil, err
		}
		config = merge(config, entry)
	}
	for _, provider := range cloudToolProviders {
		if !has("cloud_files") && !has(provider) && !(provider == "github" && has("github_prs")) {
			continue
		}
		tokens, err := LoadCloudProviderTokens(ctx, provider, userID)
		if err != nil {
			return nil, err
		}
		if len(tokens) == 1 {
			config = merge(config, map[string]any{provider: tokens[0]})
		} else if len(tokens) > 1 {
			config = merge(config, map[string]any{provider: tokens})
		}
	}
	return config, nil
}

func loadConfiguredSciverseDatasource(
	ctx context.Context,
	db *gorm.DB,
	userID string,
) (*selectedProviderConfig, error) {
	if db == nil || userID == "" {
		return nil, nil
	}
	var row selectedProviderConfig
	err := db.WithContext(ctx).Table("user_model_provider_groups g").
		Select("p.name AS provider_name, g.base_url, g.api_key, g.api_key_ciphertext").
		Joins(
			"JOIN user_model_providers p ON "+
				"p.id = g.user_model_provider_id AND "+
				"p.create_user_id = g.create_user_id AND "+
				"p.deleted_at IS NULL",
		).
		Where(
			"g.create_user_id = ? AND g.deleted_at IS NULL AND g.is_verified = ? "+
				"AND (TRIM(g.api_key) <> '' OR TRIM(g.api_key_ciphertext) <> '') "+
				"AND p.category = ? AND p.name IN ?",
			userID,
			true,
			"datasource",
			[]string{"Sciverse", "Sciverse Search"},
		).
		Order("g.updated_at DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.ProviderName == "" && row.BaseURL == "" {
		return nil, nil
	}
	row.APIKey, err = modelprovider.ResolveAPIKey(row.APIKey, row.APIKeyCiphertext)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func normalizeSearchToolName(providerName string) string {
	normalized := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return -1
	}, providerName)
	switch normalized {
	case "google", "googlesearch", "googlecustomsearch":
		return "google"
	case "bocha", "bochasearch":
		return "bocha"
	case "bing", "bingsearch":
		return "bing"
	case "tavily":
		return "tavily"
	case "searchapi", "searchapisearch":
		return "searchapi"
	case "keenable", "keenablesearch":
		return "keenable"
	case "sciverse", "sciversesearch":
		return "sciverse"
	default:
		return ""
	}
}

func normalizeOCRAuthValue(raw string) any {
	keys := splitOCRAuthKeys(raw)
	if len(keys) == 0 {
		return nil
	}
	if len(keys) == 1 {
		return keys[0]
	}
	return keys
}

func splitOCRAuthKeys(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

type selectedProviderConfig struct {
	ProviderName       string
	BaseURL            string
	APIKey             string
	APIKeyCiphertext   string
	GroupID            string
	CredentialRevision int64
}

// TranslationConfig contains the selected translation provider and its decrypted
// server-side credential. It must never be returned directly to a client.
type TranslationConfig struct {
	ProviderName string
	BaseURL      string
	APIKey       string
}

// TranslationConfigSnapshot pins a provider group for an asynchronous job.
// It contains only a revocable database reference, never credential material.
type TranslationConfigSnapshot struct {
	GroupID            string `json:"group_id"`
	CredentialRevision int64  `json:"credential_revision"`
	ProviderName       string `json:"provider_name"`
	BaseURLHash        string `json:"base_url_sha256"`
}

// TranslationProviderGroup exposes the name of a usable connection and a
// revocable reference for document jobs. Credential material never leaves Core.
type TranslationProviderGroup struct {
	GroupID      string
	GroupName    string
	ProviderName string
	Snapshot     TranslationConfigSnapshot
}

var ErrTranslationProviderReferenceChanged = errors.New("translation provider group was removed or changed; create a new translation job")

// ListTranslationProviderGroups returns only verified translation connections
// owned by the user with either a stored secret or a known keyless provider.
func ListTranslationProviderGroups(ctx context.Context, db *gorm.DB, userID string) ([]TranslationProviderGroup, error) {
	if strings.TrimSpace(userID) == "" {
		return []TranslationProviderGroup{}, nil
	}
	type row struct {
		GroupID            string
		GroupName          string
		ProviderName       string
		BaseURL            string
		CredentialRevision int64
		APIKey             string
		APIKeyCiphertext   string
	}
	var rows []row
	err := db.WithContext(ctx).Table("user_model_provider_groups g").
		Select("g.id AS group_id, g.name AS group_name, p.name AS provider_name, g.base_url, "+
			"g.credential_revision, g.api_key, g.api_key_ciphertext").
		Joins("JOIN user_model_providers p ON p.id = g.user_model_provider_id AND p.create_user_id = g.create_user_id AND p.deleted_at IS NULL").
		Where("g.create_user_id = ? AND g.deleted_at IS NULL AND g.is_verified = ? AND p.category = ?", userID, true, "translation").
		Order("p.name ASC, g.name ASC, g.id ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	groups := make([]TranslationProviderGroup, 0, len(rows))
	for _, item := range rows {
		apiKey, resolveErr := modelprovider.ResolveAPIKey(item.APIKey, item.APIKeyCiphertext)
		if resolveErr != nil {
			// A damaged credential makes only this connection unavailable.
			continue
		}
		if strings.TrimSpace(apiKey) == "" && !isKeylessTranslationProvider(item.ProviderName) {
			continue
		}
		groups = append(groups, TranslationProviderGroup{
			GroupID: item.GroupID, GroupName: item.GroupName, ProviderName: item.ProviderName,
			Snapshot: TranslationConfigSnapshot{GroupID: item.GroupID, CredentialRevision: item.CredentialRevision,
				ProviderName: item.ProviderName, BaseURLHash: translationEndpointHash(item.BaseURL)},
		})
	}
	return groups, nil
}

func LoadTranslationConfigSnapshot(ctx context.Context, db *gorm.DB, userID string) (*TranslationConfigSnapshot, error) {
	row, err := loadSelectedProviderConfig(ctx, db, strings.TrimSpace(userID), "translation", false)
	if err != nil || row == nil {
		return nil, err
	}
	if strings.TrimSpace(row.APIKey) == "" && !isKeylessTranslationProvider(row.ProviderName) {
		return nil, nil
	}
	return &TranslationConfigSnapshot{GroupID: row.GroupID, CredentialRevision: row.CredentialRevision,
		ProviderName: row.ProviderName, BaseURLHash: translationEndpointHash(row.BaseURL)}, nil
}

func (snapshot TranslationConfigSnapshot) CacheIdentity() string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d", snapshot.ProviderName, snapshot.BaseURLHash, snapshot.GroupID, snapshot.CredentialRevision)
}

func translationEndpointHash(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return fmt.Sprintf("%x", sum)
}

// ResolveTranslationConfigSnapshot loads the exact captured group without
// consulting the user's current selection. Deleted or revised credentials are
// unusable by queued jobs, even if their old payloads remain in the database.
func ResolveTranslationConfigSnapshot(ctx context.Context, db *gorm.DB, userID string, snapshot TranslationConfigSnapshot) (TranslationConfig, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(snapshot.GroupID) == "" {
		return TranslationConfig{}, fmt.Errorf("%w: provider reference is incomplete", ErrTranslationProviderReferenceChanged)
	}
	var row selectedProviderConfig
	err := db.WithContext(ctx).Table("user_model_provider_groups g").
		Select("p.name AS provider_name, g.base_url, g.id AS group_id, g.credential_revision, g.api_key, g.api_key_ciphertext").
		Joins("JOIN user_model_providers p ON p.id = g.user_model_provider_id AND p.create_user_id = g.create_user_id AND p.deleted_at IS NULL").
		Where("g.id = ? AND g.create_user_id = ? AND g.deleted_at IS NULL AND p.category = ?", snapshot.GroupID, userID, "translation").
		Limit(1).Scan(&row).Error
	if err != nil {
		return TranslationConfig{}, err
	}
	if row.GroupID == "" || row.ProviderName != snapshot.ProviderName || translationEndpointHash(row.BaseURL) != snapshot.BaseURLHash ||
		row.CredentialRevision != snapshot.CredentialRevision {
		return TranslationConfig{}, ErrTranslationProviderReferenceChanged
	}
	apiKey, err := modelprovider.ResolveAPIKey(row.APIKey, row.APIKeyCiphertext)
	if err != nil {
		return TranslationConfig{}, err
	}
	if strings.TrimSpace(apiKey) == "" && !isKeylessTranslationProvider(snapshot.ProviderName) {
		return TranslationConfig{}, fmt.Errorf("%w: credential is unavailable", ErrTranslationProviderReferenceChanged)
	}
	return TranslationConfig{ProviderName: snapshot.ProviderName, BaseURL: row.BaseURL, APIKey: apiKey}, nil
}

func LoadTranslationConfig(ctx context.Context, db *gorm.DB, userID string) (*TranslationConfig, error) {
	row, err := loadSelectedProviderConfig(ctx, db, strings.TrimSpace(userID), "translation", false)
	if err != nil || row == nil {
		return nil, err
	}
	if strings.TrimSpace(row.APIKey) == "" && !isKeylessTranslationProvider(row.ProviderName) {
		return nil, nil
	}
	return &TranslationConfig{ProviderName: row.ProviderName, BaseURL: row.BaseURL, APIKey: row.APIKey}, nil
}

// IsTranslationProviderAvailable defines the translators exposed in this release.
// Paused providers retain their saved credentials and implementations for restoration.
func IsTranslationProviderAvailable(name string) bool {
	return modelprovider.IsTranslationProviderAvailable(name)
}

// Only built-in, fixed-endpoint translators may be selected without a secret.
func isKeylessTranslationProvider(name string) bool {
	return modelprovider.IsKeylessTranslationProvider(name)
}

func loadSelectedProviderConfig(
	ctx context.Context,
	db *gorm.DB,
	userID string,
	category string,
	sharedOnly bool,
) (*selectedProviderConfig, error) {
	var row selectedProviderConfig
	q := db.WithContext(ctx).Table("user_selected_providers usp").
		Select(
			"p.name AS provider_name, "+
				"g.base_url, g.id AS group_id, g.credential_revision, "+
				"g.api_key, g.api_key_ciphertext",
		).
		Joins("JOIN user_model_provider_groups g ON g.id = usp.user_model_provider_group_id AND g.deleted_at IS NULL").
		Joins("JOIN user_model_providers p ON p.id = g.user_model_provider_id AND p.deleted_at IS NULL").
		Where("usp.category = ?", category)
	if sharedOnly {
		q = q.Where("usp.share = ?", true)
	} else {
		q = q.Where("usp.user_id = ?", userID)
	}
	err := q.Order("usp.updated_at DESC").Limit(1).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.ProviderName == "" && row.BaseURL == "" {
		return nil, nil
	}
	row.APIKey, err = modelprovider.ResolveAPIKey(row.APIKey, row.APIKeyCiphertext)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func normalizeOCRType(providerName string) string {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(providerName), " ", "")) {
	case "mineru":
		return "mineru"
	case "paddleocr", "paddle":
		return "paddleocr"
	default:
		return ""
	}
}

// LoadAdminEmbedConfig queries the first system-wide default embedding model
// (is_default=true, model_type=embed_main) across all users, and returns it as
// an embed_main config map. This is the admin-configured embedding model shared
// by all users for document parsing and knowledge-base search.
// Returns nil when no default embedding model is configured.
func LoadAdminEmbedConfig(ctx context.Context, db *gorm.DB) (map[string]any, error) {
	var row SelectedRuntimeModel
	err := db.WithContext(ctx).
		Table("user_model_provider_group_models m").
		Select("g.id AS runtime_group_id, m.user_model_provider_id AS runtime_provider_id, m.provider_name, m.name AS model_name, m.model_type AS technical_model_type, m.model_settings, m.max_input_tokens, m.input_token_limit, m.max_output_tokens, g.base_url, g.api_key, g.api_key_ciphertext").
		Joins(
			"JOIN user_model_provider_groups g ON "+
				"g.id = m.user_model_provider_group_id AND "+
				"g.create_user_id = m.create_user_id AND "+
				"g.user_model_provider_id = m.user_model_provider_id AND "+
				"g.deleted_at IS NULL AND g.is_verified = ?", true,
		).
		Where("m.model_type IN ? AND m.is_default = ? AND m.deleted_at IS NULL", []string{"embed", "cross_modal_embed"}, true).
		Order("m.created_at ASC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.ProviderName == "" && row.ModelName == "" {
		return nil, nil
	}
	rows := []SelectedRuntimeModel{row}
	populateRuntimeIdentities(ctx, db, rows)
	if err := decryptRuntimeModels(ctx, db, rows); err != nil {
		return nil, err
	}
	rows[0].ModelType = "embed_main"
	config := BuildLLMConfig(rows)
	cfg, _ := config["embed_main"].(map[string]any)

	return cfg, nil
}

// populateRuntimeIdentities enriches selected rows with the immutable catalog
// identity used by local runtime adapters. Older installations and focused
// test databases may not have the provider catalog tables yet; in that case
// the existing protocol/provider name remains the compatibility fallback.
func populateRuntimeIdentities(ctx context.Context, db *gorm.DB, rows []SelectedRuntimeModel) {
	if db == nil || len(rows) == 0 ||
		!db.Migrator().HasTable(&orm.UserModelProvider{}) ||
		!db.Migrator().HasTable(&orm.DefaultModelProvider{}) {
		return
	}
	ids := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(row.RuntimeProviderID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}
	var providers []struct {
		ID                     string `gorm:"column:id"`
		DefaultModelProviderID string `gorm:"column:default_model_provider_id"`
	}
	if err := db.WithContext(ctx).
		Table("user_model_providers").
		Select("id, default_model_provider_id").
		Where("id IN ? AND deleted_at IS NULL", ids).
		Find(&providers).Error; err != nil {
		return
	}
	defaultIDs := make([]string, 0, len(providers))
	for _, provider := range providers {
		if id := strings.TrimSpace(provider.DefaultModelProviderID); id != "" {
			defaultIDs = append(defaultIDs, id)
		}
	}
	if len(defaultIDs) == 0 {
		return
	}
	var templates []struct {
		ID   string `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}
	if err := db.WithContext(ctx).
		Table("default_model_providers").
		Select("id, name").
		Where("id IN ? AND deleted_at IS NULL", defaultIDs).
		Find(&templates).Error; err != nil {
		return
	}
	nameByID := make(map[string]string, len(templates))
	for _, template := range templates {
		nameByID[template.ID] = strings.TrimSpace(template.Name)
	}
	identityByProvider := make(map[string]string, len(providers))
	for _, provider := range providers {
		if identity := nameByID[provider.DefaultModelProviderID]; identity != "" {
			identityByProvider[provider.ID] = identity
		}
	}
	for i := range rows {
		if identity := identityByProvider[strings.TrimSpace(rows[i].RuntimeProviderID)]; identity != "" {
			rows[i].RuntimeIdentity = identity
		}
	}
}

func decryptRuntimeModels(ctx context.Context, db *gorm.DB, rows []SelectedRuntimeModel) error {
	return decryptRuntimeModelsWithCache(ctx, db, rows, runtimeCredentials{})
}

// decryptRuntimeModelsWithCache resolves the provider runtime once per group
// revision while retaining the advanced request settings used by legacy
// providers. The cache is an optimization; an empty cache keeps old callers
// fully compatible.
func decryptRuntimeModelsWithCache(ctx context.Context, db *gorm.DB, rows []SelectedRuntimeModel, credentials runtimeCredentials) error {
	for i := range rows {
		groupID := strings.TrimSpace(rows[i].RuntimeGroupID)
		if groupID == "" {
			groupID = strings.TrimSpace(rows[i].ProviderGroupID)
		}
		if credentials != nil && groupID != "" {
			key := runtimeCredentialKey{groupID: groupID, revision: rows[i].CredentialRevision}
			if cached, ok := credentials[key]; ok &&
				(cached.err != nil || cached.protocol != "") {
				if cached.err != nil {
					return cached.err
				}
				rows[i].APIKey = cached.key
				rows[i].RequestAdvanced = cached.advanced
				rows[i].RequestProtocol = cached.protocol
				if strings.TrimSpace(cached.baseURL) != "" {
					rows[i].BaseURL = cached.baseURL
				}
				rows[i].SkipAuth = strings.TrimSpace(cached.key) == "" && strings.TrimSpace(rows[i].BaseURL) != ""
				continue
			}
		}
		resolvedKey, resolveErr := credentials.resolve(groupID, rows[i].CredentialRevision, rows[i].APIKey, rows[i].APIKeyCiphertext)
		runtimeConfig, runtimeErr := modelprovider.ResolveProviderRuntimeConfiguration(ctx, db, groupID)
		if runtimeErr == nil {
			rows[i].BaseURL, rows[i].APIKey = runtimeConfig.BaseURL, runtimeConfig.APIKey
			rows[i].RequestAdvanced = runtimeConfig.Advanced
			rows[i].RequestProtocol = runtimeConfig.Protocol
			rows[i].SkipAuth = strings.TrimSpace(runtimeConfig.APIKey) == "" && strings.TrimSpace(runtimeConfig.BaseURL) != ""
			if groupID != "" && credentials != nil {
				credentials[runtimeCredentialKey{groupID: groupID, revision: rows[i].CredentialRevision}] = runtimeCredentialResult{key: runtimeConfig.APIKey, baseURL: runtimeConfig.BaseURL, advanced: runtimeConfig.Advanced, protocol: runtimeConfig.Protocol, runtimeChecked: true}
			}
			continue
		}
		// A legacy envelope can be valid even when the group row predates the
		// current credential-version column. Preserve that key and the stored
		// endpoint instead of rejecting the whole role.
		if resolveErr == nil && strings.TrimSpace(resolvedKey) != "" &&
			!errors.Is(runtimeErr, modelprovider.ErrProviderKeyDisabled) &&
			!errors.Is(runtimeErr, modelprovider.ErrProviderKeyUnverified) {
			rows[i].APIKey = resolvedKey
			rows[i].SkipAuth = strings.TrimSpace(resolvedKey) == "" && strings.TrimSpace(rows[i].BaseURL) != ""
			if groupID != "" && credentials != nil {
				credentials[runtimeCredentialKey{groupID: groupID, revision: rows[i].CredentialRevision}] = runtimeCredentialResult{key: resolvedKey, baseURL: rows[i].BaseURL}
			}
			continue
		}
		if runtimeErr != nil {
			return runtimeErr
		}
		return resolveErr
	}
	return nil
}

func eligibleRuntimeModels(rows []SelectedRuntimeModel) []SelectedRuntimeModel {
	eligible := rows[:0]
	for _, row := range rows {
		if !runtimeModelAdapterAvailable(row) {
			continue
		}
		// Ignore retired metadata selections, including their stored credentials.
		if strings.EqualFold(strings.TrimSpace(row.ModelType), "conversation_metadata") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(row.ModelType), modelprovider.EvoModelKey) {
			if _, ok := openCodeDescriptor(row); !ok {
				continue
			}
		}
		eligible = append(eligible, row)
	}
	return eligible
}

func BuildLLMConfig(rows []SelectedRuntimeModel) map[string]any {
	out := map[string]any{}
	for _, row := range rows {
		if !runtimeModelAdapterAvailable(row) {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(row.ModelType))
		baseURL := modelprovider.LazyLLMBaseURL(row.ProviderName, row.BaseURL)
		cfg := map[string]any{
			"source":   modelprovider.LazyLLMSource(row.ProviderName),
			"model":    row.ModelName,
			"base_url": baseURL,
			"api_key":  row.APIKey,
		}
		if row.RequestProtocol == "openai-responses" && (role == "llm" || role == "vlm" || role == "evo_llm") {
			cfg["source"] = "openai_responses"
		}
		if row.SkipAuth && strings.TrimSpace(row.APIKey) == "" {
			cfg["skip_auth"] = true
		}
		settings, err := modelsettings.Decode(row.ModelSettings)
		if err != nil {
			continue
		}
		technical := row.TechnicalModelType
		if technical == "" {
			technical = role
		}
		// A legacy dedicated vision binding is itself an explicit vision choice.
		// Saved feature overrides still take precedence over that old binding.
		legacyVision := row.Vision || role == "vlm" && isChatTechnicalType(technical)
		features := modelsettings.Effective(settings, legacyVision, technical)
		if role == "vlm" && (features.Vision == nil || !*features.Vision) {
			continue
		}
		cfg["vision"] = features.Vision != nil && *features.Vision
		if technical == "llm" || technical == "vlm" || role == "llm" || role == "vlm" || role == "evo_llm" {
			cfg["features"] = features
		}
		if settings.Embedding != nil {
			cfg["embedding"] = settings.Embedding
		}
		if !row.RequestAdvanced.Empty() {
			cfg["request_advanced"] = row.RequestAdvanced
		}
		if tokens := modelprovider.FallbackMaxInputTokens(role, row.MaxInputTokens); tokens != nil {
			cfg["max_input_tokens"] = *tokens
		}
		if row.InputTokenLimit != nil && strings.TrimSpace(*row.InputTokenLimit) != "" {
			cfg["input_token_limit"] = *row.InputTokenLimit
		}
		if row.MaxOutputTokens != nil && strings.TrimSpace(*row.MaxOutputTokens) != "" {
			cfg["max_output_tokens"] = *row.MaxOutputTokens
		}
		if role == modelprovider.EvoModelKey {
			descriptor, ok := openCodeDescriptor(row)
			if !ok {
				continue
			}
			cfg["opencode"] = descriptor
		}
		out[role] = cfg
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func runtimeModelAdapterAvailable(row SelectedRuntimeModel) bool {
	technical := strings.TrimSpace(row.TechnicalModelType)
	if technical == "" {
		// Stored selections carry a group ID and their actual technical type.
		// A role binding must never classify an unclassified saved model.
		if strings.TrimSpace(row.RuntimeGroupID) != "" {
			return false
		}
		technical = row.ModelType
	}
	identity := strings.TrimSpace(row.RuntimeIdentity)
	if identity == "" {
		identity = row.ProviderName
	}
	return modelprovider.RuntimeSupportsModelType(identity, technical)
}

func openCodeDescriptor(row SelectedRuntimeModel) (modelprovider.OpenCodeModelDescriptor, bool) {
	features := modelprovider.EffectiveModelFeatures(orm.UserModelProviderGroupModel{ModelType: row.TechnicalModelType, Vision: row.Vision, ModelSettings: row.ModelSettings})
	if features.ToolCalling != nil && !*features.ToolCalling {
		return modelprovider.OpenCodeModelDescriptor{}, false
	}
	return modelprovider.ResolveOpenCodeModel(
		row.ProviderName, row.ModelName, row.BaseURL, row.TechnicalModelType, row.IsDefault,
	)
}

func SummarizeLLMConfigForLog(config map[string]any) string {
	if len(config) == 0 {
		return "roles=[]"
	}
	roles := make([]string, 0, len(config))
	for role := range config {
		roles = append(roles, role)
	}
	sort.Strings(roles)

	parts := make([]string, 0, len(roles)+1)
	parts = append(parts, "roles=["+strings.Join(roles, ",")+"]")
	for _, role := range roles {
		roleConfig, _ := config[role].(map[string]any)
		if roleConfig == nil {
			parts = append(parts, fmt.Sprintf("%s(type=%T)", role, config[role]))
			continue
		}
		parts = append(parts, fmt.Sprintf(
			"%s(source=%s, model=%s, base_url=%s, api_key=%s)",
			role,
			stringValue(roleConfig["source"]),
			stringValue(roleConfig["model"]),
			stringValue(roleConfig["base_url"]),
			APIKeyState(roleConfig["api_key"]),
		))
	}
	return strings.Join(parts, " ")
}

func stringValue(value any) string {
	s, _ := value.(string)
	return s
}

// HasRuntimeSource reports whether a role config can actually call a model.
func HasRuntimeSource(role any) bool {
	cfg, ok := role.(map[string]any)
	if !ok {
		return false
	}
	return strings.TrimSpace(stringValue(cfg["source"])) != "" ||
		strings.TrimSpace(stringValue(cfg["model"])) != "" ||
		strings.TrimSpace(stringValue(cfg["base_url"])) != ""
}

func cloneRoleConfig(role map[string]any) map[string]any {
	copied := make(map[string]any, len(role))
	for key, value := range role {
		copied[key] = value
	}
	return copied
}

// ApplyEvolutionOrFallbackLLM puts evo_llm onto the llm role when it is usable.
// Otherwise it keeps llm, or copies fallback (chat default) if llm is empty.
func ApplyEvolutionOrFallbackLLM(configs, fallback map[string]any) map[string]any {
	if configs == nil {
		configs = map[string]any{}
	}
	if evo, ok := configs["evo_llm"].(map[string]any); ok && HasRuntimeSource(evo) {
		configs["llm"] = cloneRoleConfig(evo)
		return configs
	}
	if HasRuntimeSource(configs["llm"]) {
		return configs
	}
	if HasRuntimeSource(fallback) {
		configs["llm"] = cloneRoleConfig(fallback)
	}
	return configs
}

func APIKeyState(value any) string {
	if strings.TrimSpace(stringValue(value)) == "" {
		return "empty"
	}
	return "set"
}

func isChatTechnicalType(technical string) bool {
	technical = strings.ToLower(strings.TrimSpace(technical))
	return technical == "llm" || technical == "vlm"
}

// LoadOpenAlexAPIKey uses the same verified provider groups and shared selection
// as other datasource tools. The key never leaves the server-side adapter.
func LoadOpenAlexAPIKey(ctx context.Context, db *gorm.DB, userID string) (string, error) {
	var row selectedProviderConfig
	err := db.WithContext(ctx).Table("user_model_provider_groups g").Select("p.name AS provider_name,g.base_url,g.api_key,g.api_key_ciphertext").Joins("JOIN user_model_providers p ON p.id=g.user_model_provider_id AND p.create_user_id=g.create_user_id AND p.deleted_at IS NULL").Where("g.create_user_id=? AND g.deleted_at IS NULL AND g.is_verified=? AND p.category='datasource' AND p.name='OpenAlex'", userID, true).Order("g.updated_at DESC").Limit(1).Scan(&row).Error
	if err != nil {
		return "", err
	}
	if row.ProviderName == "" {
		shared, e := loadSelectedProviderConfig(ctx, db, "", "datasource", true)
		if e != nil {
			return "", e
		}
		if shared == nil || shared.ProviderName != "OpenAlex" {
			return "", nil
		}
		row = *shared
	}
	return modelprovider.ResolveAPIKey(row.APIKey, row.APIKeyCiphertext)
}
