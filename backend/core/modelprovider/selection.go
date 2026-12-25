package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

// Allowed keys match runtime_models.yaml role keys (selection slot types).
var allowedSelectionModelTypes = map[string]struct{}{
	"llm":           {},
	"evo_llm":       {},
	"vlm":           {},
	"text2image":    {},
	"text2video":    {},
	"embed_main":    {},
	"tts":           {},
	"image_editing": {},
	"stt":           {},
	"reranker":      {},
	"embed_image":   {},
}

// autoShareModelTypes are set share=true when an admin saves a selection so other users can use them.
var autoShareModelTypes = map[string]struct{}{
	"embed_main":  {},
	"embed_image": {},
}

var (
	errSelectedModelNotFound   = errors.New("model not found in selected models")
	errOpenCodeModelIneligible = errors.New("selected evo model is not supported by OpenCode")
)

type selectedModelUpsertItem struct {
	ModelKey string `json:"model_key"`
	ModelID  string `json:"model_id"`
	Source   string `json:"source,omitempty"`
}

type setSelectedModelsRequest struct {
	Selections []selectedModelUpsertItem `json:"selections"`
}

type selectedModelItem struct {
	ModelKey                 string         `json:"model_key" gorm:"column:model_type"`
	ModelID                  string         `json:"model_id" gorm:"column:model_id"`
	Source                   string         `json:"source" gorm:"-"`
	ProviderID               string         `json:"provider_id" gorm:"-"`
	ProviderGroupID          string         `json:"provider_group_id,omitempty" gorm:"-"`
	UserModelProviderID      string         `json:"user_model_provider_id,omitempty" gorm:"column:user_model_provider_id"`
	UserModelProviderGroupID string         `json:"user_model_provider_group_id,omitempty" gorm:"column:user_model_provider_group_id"`
	Name                     string         `json:"name" gorm:"column:name"`
	LogoDataURL              string         `json:"logo_data_url,omitempty" gorm:"column:logo_data_url"`
	ModelSettingsRaw         string         `json:"-" gorm:"column:model_settings"`
	ModelSettings            *ModelSettings `json:"model_settings,omitempty" gorm:"-"`
	Vision                   *bool          `json:"vision,omitempty" gorm:"column:vision"`
	ProviderName             string         `json:"provider_name" gorm:"column:provider_name"`
	BrandKey                 string         `json:"brand_key,omitempty" gorm:"-"`
	ServiceKey               string         `json:"service_key,omitempty" gorm:"-"`
	IsCustom                 bool           `json:"is_custom" gorm:"-"`
	GroupName                string         `json:"group_name,omitempty" gorm:"column:group_name"`
	BaseURL                  string         `json:"base_url,omitempty" gorm:"column:base_url"`
	Share                    bool           `json:"share" gorm:"column:share"`
	IsEditable               bool           `json:"is_editable" gorm:"-"`
	MaxInputTokens           *string        `json:"max_input_tokens" gorm:"column:max_input_tokens"`
	Availability             string         `json:"availability" gorm:"-"`
	UnavailableReason        string         `json:"unavailable_reason,omitempty" gorm:"-"`
	ReadOnly                 bool           `json:"read_only" gorm:"-"`
	TechnicalModelType       string         `json:"model_type,omitempty" gorm:"column:technical_model_type"`
	IsDefault                bool           `json:"is_default" gorm:"column:is_default"`
	Enabled                  bool           `json:"enabled" gorm:"column:enabled"`
	GroupVerified            bool           `json:"-" gorm:"column:group_verified"`
	CreateUserID             string         `json:"-" gorm:"column:create_user_id"`
}

type selectedModelsResponse struct {
	Selections []selectedModelItem `json:"selections"`
}

type setSharedModelRequest struct {
	ModelID  string `json:"model_id"`
	ModelKey string `json:"model_key"`
	Share    bool   `json:"share"`
}

type modelReadyResponse struct {
	Ready        bool   `json:"ready"`
	Source       string `json:"source,omitempty"` // "own" | "shared" | "cloud"
	FallbackFrom string `json:"fallback_from,omitempty"`
	Reason       string `json:"reason,omitempty"`
	CloudPlanURL string `json:"cloud_plan_url,omitempty"`
	SharedByName string `json:"shared_by_name,omitempty"` // sharer's display name
	SharedByID   string `json:"shared_by_id,omitempty"`   // sharer's user_id
	ProviderName string `json:"provider_name,omitempty"`  // e.g. "OpenAI"
	ModelName    string `json:"model_name,omitempty"`     // e.g. "text-embedding-3-small"
	LogoDataURL  string `json:"logo_data_url,omitempty"`
}

type selectedModelCandidate struct {
	LogoDataURL         string `gorm:"column:logo_data_url" json:"logo_data_url,omitempty"`
	ModelID             string `gorm:"column:model_id"`
	RuntimeGroupID      string `gorm:"column:runtime_group_id"`
	UserID              string `gorm:"column:user_id"`
	UserName            string `gorm:"column:user_name"`
	ProviderName        string `gorm:"column:provider_name"`
	ModelName           string `gorm:"column:model_name"`
	BaseURL             string `gorm:"column:base_url"`
	TechnicalModelType  string `gorm:"column:technical_model_type"`
	UserModelProviderID string `gorm:"column:user_model_provider_id"`
	ModelSettings       string `gorm:"column:model_settings"`
	IsDefault           bool   `gorm:"column:is_default"`
}

func openCodeCandidateQuery(ctx context.Context, db *gorm.DB) *gorm.DB {
	return db.WithContext(ctx).
		Table("user_model_provider_group_models m").
		Select(
			"m.id AS model_id, m.provider_name, m.name AS model_name, " +
				"m.model_type AS technical_model_type, m.model_settings, m.is_default, g.id AS runtime_group_id, g.base_url",
		).
		Joins("JOIN user_model_provider_groups g ON g.id = m.user_model_provider_group_id AND g.user_model_provider_id = m.user_model_provider_id AND g.create_user_id = m.create_user_id AND g.deleted_at IS NULL").
		Where("m.deleted_at IS NULL")
}

func (row selectedModelCandidate) isOpenCodeEligible() bool {
	features := EffectiveModelFeatures(orm.UserModelProviderGroupModel{ModelType: row.TechnicalModelType, ModelSettings: row.ModelSettings})
	if features.ToolCalling != nil && !*features.ToolCalling {
		return false
	}
	_, ok := ResolveOpenCodeModel(row.ProviderName, row.ModelName, row.BaseURL, row.TechnicalModelType, row.IsDefault)
	return ok
}

func loadEligibleOpenCodeSelection(ctx context.Context, db *gorm.DB, userID string, sharedOnly bool) (*selectedModelCandidate, error) {
	if sharedOnly && strings.TrimSpace(userID) != "" {
		blocked, err := hasUnavailableOwnCredentialSelection(ctx, db, userID, EvoModelKey)
		if err != nil || blocked {
			return nil, err
		}
	}
	var rows []selectedModelCandidate
	q := openCodeCandidateQuery(ctx, db).
		Select(
			"m.id AS model_id, usm.user_id, usm.user_name, "+
				"m.provider_name, m.name AS model_name, m.model_type AS technical_model_type, m.model_settings, m.is_default, g.id AS runtime_group_id, g.base_url",
		).
		Joins("JOIN user_selected_models usm ON usm.user_model_provider_group_model_id = m.id AND usm.user_id = m.create_user_id").
		Where("usm.model_type = ?", EvoModelKey)
	if sharedOnly {
		q = q.Where("usm.share = ? AND g.is_verified = ?", true, true)
	} else {
		q = q.Where("usm.user_id = ? AND m.create_user_id = usm.user_id", userID)
	}
	if err := q.Order("usm.updated_at DESC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		baseURL, _, credentialErr := ResolveProviderRuntimeCredential(ctx, db, row.RuntimeGroupID)
		row.BaseURL = baseURL
		if credentialErr == nil && row.isOpenCodeEligible() {
			return row, nil
		}
	}
	return nil, nil
}

func openCodeModelEligible(ctx context.Context, db *gorm.DB, modelID, userID string) (bool, error) {
	var row selectedModelCandidate
	err := openCodeCandidateQuery(ctx, db).
		Where("m.id = ? AND m.create_user_id = ?", modelID, userID).
		Limit(1).Scan(&row).Error
	if err != nil || row.ModelID == "" {
		return false, err
	}
	baseURL, _, credentialErr := ResolveProviderRuntimeCredential(ctx, db, row.RuntimeGroupID)
	row.BaseURL = baseURL
	return credentialErr == nil && row.isOpenCodeEligible(), nil
}

// getSharedModelDetail returns the detail of the active shared selection for the given model_type.
// Returns nil (no error) if no shared selection exists.
func getSharedModelDetail(ctx context.Context, db *gorm.DB, modelType string) (*selectedModelCandidate, error) {
	if modelType == EvoModelKey {
		row, err := loadEligibleOpenCodeSelection(ctx, db, "", true)
		if err != nil || row == nil {
			return nil, err
		}
		setCandidateProviderLogo(ctx, db, row)
		return row, nil
	}
	var rows []selectedModelCandidate
	err := db.WithContext(ctx).
		Table("user_selected_models usm").
		Joins("JOIN user_model_provider_group_models m ON m.id = usm.user_model_provider_group_model_id AND m.deleted_at IS NULL").
		Where("usm.model_type = ? AND usm.share = ?", modelType, true).
		Select("m.id AS model_id, usm.user_id, usm.user_name, m.user_model_provider_id, m.provider_name, m.name AS model_name, m.model_type AS technical_model_type").
		Order("usm.updated_at DESC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		var provider orm.UserModelProvider
		if err := db.WithContext(ctx).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", rows[i].UserModelProviderID, rows[i].UserID).Take(&provider).Error; err != nil {
			continue
		}
		if RuntimeSupportsModelTypeForProvider(ctx, db, provider, rows[i].TechnicalModelType) {
			setCandidateProviderLogo(ctx, db, &rows[i])
			return &rows[i], nil
		}
	}
	return nil, nil
}

// A shared selection's display image follows its supplier through the same
// visible model, without changing runtime selection or credential resolution.
func setCandidateProviderLogo(ctx context.Context, db *gorm.DB, row *selectedModelCandidate) {
	if row == nil || row.ModelID == "" {
		return
	}
	var logo struct{ LogoDataURL string }
	if db.WithContext(ctx).Table("user_model_provider_group_models m").Select("p.logo_data_url").Joins("JOIN user_model_providers p ON p.id=m.user_model_provider_id AND p.create_user_id=m.create_user_id AND p.deleted_at IS NULL").Where("m.id = ? AND m.deleted_at IS NULL", row.ModelID).Take(&logo).Error == nil {
		row.LogoDataURL = logo.LogoDataURL
	}
}

// GetSelectedModels returns selected model rows for the current user.
func GetSelectedModels(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}
	userID := strings.TrimSpace(store.UserID(r))
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	out, err := loadSelectedModels(r.Context(), db, userID)
	if err != nil {
		common.ReplyErr(w, "query selected models failed", http.StatusInternalServerError)
		return
	}
	common.ReplyOK(w, selectedModelsResponse{Selections: out})
}

// SetSelectedModels saves selected model rows by model_type for the current user.
func SetSelectedModels(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}
	userID := strings.TrimSpace(store.UserID(r))
	userName := strings.TrimSpace(store.UserName(r))
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}

	var req setSelectedModelsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	if len(req.Selections) == 0 {
		common.ReplyErr(w, "selections required", http.StatusBadRequest)
		return
	}

	modelIDSet := make(map[string]struct{}, len(req.Selections))
	selectionByType := make(map[string]string, len(req.Selections))
	sourceByType := make(map[string]string, len(req.Selections))
	modelIDs := make([]string, 0, len(req.Selections))
	for _, item := range req.Selections {
		modelKey := strings.TrimSpace(item.ModelKey)
		modelID := strings.TrimSpace(item.ModelID)
		source := strings.ToLower(strings.TrimSpace(item.Source))
		if source == "" {
			source = "own"
		}
		if modelKey == "" {
			common.ReplyErr(w, "model_key is required", http.StatusBadRequest)
			return
		}
		if _, ok := allowedSelectionModelTypes[modelKey]; !ok {
			common.ReplyErr(w, "invalid model_key", http.StatusBadRequest)
			return
		}
		if _, exists := selectionByType[modelKey]; exists {
			common.ReplyErr(w, "duplicate model_type in selections", http.StatusBadRequest)
			return
		}
		if source != "own" && source != "cloud" {
			common.ReplyErr(w, "invalid model source", http.StatusBadRequest)
			return
		}
		selectionByType[modelKey] = modelID
		sourceByType[modelKey] = source
		if modelID == "" || source == "cloud" {
			continue
		}
		if _, exists := modelIDSet[modelID]; !exists {
			modelIDSet[modelID] = struct{}{}
			modelIDs = append(modelIDs, modelID)
		}
	}
	if _, switchesEmbedding := selectionByType["embed_main"]; switchesEmbedding && !common.RequestUserIsAdmin(r) {
		common.ReplyErr(w, "admin role required for global embedding selection", http.StatusForbidden)
		return
	}
	if selectionByType["embed_main"] != "" && sourceByType["embed_main"] == "cloud" {
		common.ReplyErr(w, "embedding_signature_unsupported", http.StatusConflict)
		return
	}

	var models []orm.UserModelProviderGroupModel
	if len(modelIDs) > 0 {
		if err := db.WithContext(r.Context()).
			Where("id IN ? AND create_user_id = ? AND deleted_at IS NULL", modelIDs, userID).
			Find(&models).Error; err != nil {
			common.ReplyErr(w, "query models failed", http.StatusInternalServerError)
			return
		}
	}
	modelByID := make(map[string]orm.UserModelProviderGroupModel, len(models))
	for _, m := range models {
		modelByID[m.ID] = m
	}
	for modelType, modelID := range selectionByType {
		if modelID == "" {
			continue
		}
		if sourceByType[modelType] == "cloud" {
			continue
		}
		if model, ok := modelByID[modelID]; !ok {
			common.ReplyErr(w, "model not found", http.StatusBadRequest)
			return
		} else if isChatGPTProviderID(model.UserModelProviderID) && modelType != "llm" {
			common.ReplyErr(w, "ChatGPT Plan supports the chat model role", http.StatusBadRequest)
			return
		}
	}
	if modelID := selectionByType[EvoModelKey]; modelID != "" && sourceByType[EvoModelKey] == "own" {
		eligible, err := openCodeModelEligible(r.Context(), db, modelID, userID)
		if err != nil {
			common.ReplyErr(w, "validate evo model failed", http.StatusInternalServerError)
			return
		}
		if !eligible {
			common.ReplyErr(w, "selected evo model is not supported by OpenCode", http.StatusBadRequest)
			return
		}
	}

	cloudSelections := make(map[string]CloudCatalogModel)
	cloudCatalog := CloudModelCatalog{}
	for modelType, source := range sourceByType {
		if source == "cloud" && selectionByType[modelType] != "" {
			var err error
			cloudCatalog, err = ResolveCloudModelCatalog(r.Context())
			if err != nil {
				common.ReplyErr(w, "Cloud model catalog unavailable", http.StatusServiceUnavailable)
				return
			}
			break
		}
	}
	for modelType, source := range sourceByType {
		if source != "cloud" || selectionByType[modelType] == "" {
			continue
		}
		model := FindCloudCatalogModel(cloudCatalog, modelType, selectionByType[modelType])
		if model == nil || !cloudCatalogModelUsable(*model) || model.Lifecycle != "active" {
			common.ReplyErr(w, "Cloud model unavailable", http.StatusBadRequest)
			return
		}
		cloudSelections[modelType] = *model
	}
	// Fingerprint the saved embedding runtime before entering the database
	// transaction. The transaction later rechecks index state and generation;
	// no network request is made while holding the global selection lock.
	embeddingModelID, hasEmbeddingSelection := selectionByType["embed_main"]
	embeddingSource := sourceByType["embed_main"]
	if embeddingModelID == "" {
		embeddingSource = ""
	}
	embeddingModelName, embeddingSignature := "", ""
	var embeddingSnapshot *modelProbeSnapshot
	if hasEmbeddingSelection && db.Migrator().HasTable(&orm.EmbeddingIndexState{}) {
		var signatureStatus string
		var err error
		embeddingModelName, embeddingSignature, signatureStatus, embeddingSnapshot, err = probeSelectedEmbedding(r.Context(), db, userID, embeddingModelID, embeddingSource)
		if err != nil {
			common.ReplyErr(w, "embedding signature failed", http.StatusConflict)
			return
		}
		if embeddingModelID != "" && embeddingSource == "own" && embeddingSignature == "" {
			common.ReplyErr(w, errEmbeddingSignatureFailed.Error()+": "+signatureStatus, http.StatusConflict)
			return
		}
		if embeddingSource == "cloud" {
			embeddingModelName = cloudSelections["embed_main"].DisplayName
		}
	}

	if hasEmbeddingSelection && embeddingSignature != "" && db.Migrator().HasTable(&orm.EmbeddingIndexState{}) {
		state, err := loadGlobalEmbeddingState(r.Context(), db)
		if err != nil {
			common.ReplyErr(w, "embedding state unavailable", 503)
			return
		}
		status, err := loadEmbeddingIndexStatus(r.Context(), db)
		if err != nil {
			common.ReplyErr(w, "embedding state unavailable", 503)
			return
		}
		if needsEmptyEmbeddingReset(state, status.AffectedKnowledgeBases, embeddingSignature) {
			if err := clearEmbeddingChunks(r.Context(), db, state, embeddingModelID, embeddingSource, embeddingSignature, true); err != nil {
				common.ReplyErr(w, err.Error(), 409)
				return
			}
		}
	}

	// When embed_image is configured for the first time, clear lazy_mode so
	// image embedding runs immediately. When it is cleared, reset lazy_mode to embed.
	multimodalModelID, hasMultimodalSelection := selectionByType["embed_image"]
	triggerLazyModeClear := false
	checkLazyModeResetAfterSave := false
	if hasMultimodalSelection {
		if multimodalModelID == "" {
			checkLazyModeResetAfterSave = true
		} else {
			wasReady, err := IsModelReady(r.Context(), store.DB(), userID, "embed_image")
			if err == nil && !wasReady {
				hadAny, gerr := HasAnyMultimodalEmbeddingSelection(r.Context(), store.DB())
				if gerr == nil && !hadAny {
					triggerLazyModeClear = true
				}
			}
		}
	}

	now := time.Now()
	if err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		// Model edit and role selection use the same provider lock order. The
		// earlier inventory may be stale by the time this transaction commits.
		providerIDs := make(map[string]struct{})
		for _, model := range models {
			providerIDs[model.UserModelProviderID] = struct{}{}
		}
		orderedProviders := make([]string, 0, len(providerIDs))
		for id := range providerIDs {
			orderedProviders = append(orderedProviders, id)
		}
		sort.Strings(orderedProviders)
		for _, id := range orderedProviders {
			parent := orm.UserModelProvider{ID: id, BaseModel: orm.BaseModel{CreateUserID: userID}}
			if err := lockProvider(tx, &parent); err != nil {
				return errConnectionChanged
			}
		}
		currentModels := make(map[string]orm.UserModelProviderGroupModel, len(modelIDs))
		if len(modelIDs) > 0 {
			var current []orm.UserModelProviderGroupModel
			if err := tx.Where("id IN ? AND create_user_id = ? AND deleted_at IS NULL", modelIDs, userID).Find(&current).Error; err != nil {
				return err
			}
			for _, model := range current {
				currentModels[model.ID] = model
			}
		}
		for slot, id := range selectionByType {
			if id == "" || sourceByType[slot] != "own" {
				continue
			}
			model, ok := currentModels[id]
			if !ok {
				return errConnectionChanged
			}
			var group orm.UserModelProviderGroup
			if err := tx.Where("id = ? AND user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", model.UserModelProviderGroupID, model.UserModelProviderID, userID).Take(&group).Error; err != nil {
				return errConnectionChanged
			}
			baseURL := group.BaseURL
			if isChatGPTProviderID(model.UserModelProviderID) {
				if !group.IsVerified {
					return ErrProviderKeyDisabled
				}
			} else {
				endpoint, _, err := ResolveProviderRuntimeCredential(r.Context(), tx, group.ID)
				if err != nil {
					return err
				}
				baseURL = endpoint
			}
			var parent orm.UserModelProvider
			if err := tx.Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", model.UserModelProviderID, userID).Take(&parent).Error; err != nil {
				return errConnectionChanged
			}
			if !modelSupportsSelectionForProvider(r.Context(), tx, parent, model, slot, baseURL) {
				return errSelectionModelType
			}
		}
		if embeddingSnapshot != nil {
			model := currentModels[embeddingModelID]
			currentSnapshot, unavailable, err := loadProbeSnapshot(r.Context(), tx, userID, model.UserModelProviderID, model.UserModelProviderGroupID, embeddingModelID)
			if err != nil || unavailable != nil || currentSnapshot != *embeddingSnapshot {
				return errConnectionChanged
			}
		}
		if hasEmbeddingSelection && tx.Migrator().HasTable(&orm.EmbeddingIndexState{}) {
			var state orm.EmbeddingIndexState
			lookupErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope = ?", globalEmbeddingScope).Take(&state).Error
			stateMissing := errors.Is(lookupErr, gorm.ErrRecordNotFound)
			if stateMissing {
				state = orm.EmbeddingIndexState{Scope: globalEmbeddingScope}
				choice, present, err := ResolveGlobalEmbeddingChoice(r.Context(), tx)
				if err != nil {
					return err
				}
				if present && choice.Legacy {
					state.ActiveModelID, state.ActiveSource = choice.ModelID, choice.Source
					state.ActiveModelName, state.ActiveProviderName = choice.ModelName, choice.ProviderName
				}
			} else if lookupErr != nil {
				return lookupErr
			}
			status, err := loadEmbeddingIndexStatus(r.Context(), tx)
			if err != nil {
				return err
			}
			outcome := assessEmbeddingSwitch(state, status.AffectedKnowledgeBases, embeddingModelID, embeddingSource, embeddingSignature)
			if embeddingModelID == "" && status.AffectedKnowledgeBases > 0 || outcome == "clear_required" {
				return errEmbeddingSwitchNeedsClear
			}
			providerName := ""
			if embeddingModelID != "" {
				if embeddingSource == "cloud" {
					providerName = CloudSystemProviderName
				} else {
					model := currentModels[embeddingModelID]
					var provider orm.UserModelProvider
					if err := tx.Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", model.UserModelProviderID, userID).Take(&provider).Error; err != nil {
						return errConnectionChanged
					}
					providerName = provider.Name
				}
			}
			if stateMissing ||
				(state.ActiveModelID != embeddingModelID || state.ActiveSource != embeddingSource || state.Signature != embeddingSignature ||
					state.ActiveModelName != embeddingModelName || state.ActiveProviderName != providerName) {
				changedSpace := state.Signature != embeddingSignature
				state.ActiveModelID, state.ActiveSource = embeddingModelID, embeddingSource
				state.ActiveModelName, state.ActiveProviderName = embeddingModelName, providerName
				state.Signature, state.Phase = embeddingSignature, "ready"
				state.TargetModelID, state.TargetSource, state.TargetSignature = "", "", ""
				if state.Generation < 1 {
					state.Generation = 1
				} else if changedSpace {
					state.Generation++
				}
				state.UpdatedAt = now
				if stateMissing {
					if err := tx.Create(&state).Error; err != nil {
						return err
					}
				} else if err := tx.Save(&state).Error; err != nil {
					return err
				}
			}
		}
		for modelType, modelID := range selectionByType {
			if modelID == "" {
				if err := tx.Where("user_id = ? AND model_type = ?", userID, modelType).
					Delete(&orm.UserSelectedModel{}).Error; err != nil {
					return err
				}
				if err := tx.Where("user_id = ? AND model_type = ?", userID, modelType).
					Delete(&orm.UserSelectedCloudModel{}).Error; err != nil {
					return err
				}
				continue
			}
			if sourceByType[modelType] == "cloud" {
				model := cloudSelections[modelType]
				if err := tx.Model(&orm.UserSelectedModel{}).
					Where("user_id = ? AND model_type = ?", userID, modelType).
					Updates(map[string]any{"share": false, "updated_at": now}).Error; err != nil {
					return err
				}
				var row orm.UserSelectedCloudModel
				err := tx.Where("user_id = ? AND model_type = ?", userID, modelType).Take(&row).Error
				fields := map[string]any{
					"user_name": userName, "public_model_key": model.ModelKey,
					"display_name_snapshot":     model.DisplayName,
					"catalog_revision_snapshot": cloudCatalog.CatalogRevision,
					"updated_at":                now,
				}
				if errors.Is(err, gorm.ErrRecordNotFound) {
					fields["user_id"] = userID
					fields["model_type"] = modelType
					fields["created_at"] = now
					if err := tx.Model(&orm.UserSelectedCloudModel{}).Create(fields).Error; err != nil {
						return err
					}
				} else if err != nil {
					return err
				} else if err := tx.Model(&orm.UserSelectedCloudModel{}).Where("id = ?", row.ID).Updates(fields).Error; err != nil {
					return err
				}
				continue
			}
			_, autoShare := autoShareModelTypes[modelType]
			private := isChatGPTProviderID(currentModels[modelID].UserModelProviderID)
			autoShare = autoShare && !private
			if autoShare {
				if err := tx.Model(&orm.UserSelectedModel{}).
					Where("model_type = ? AND share = ?", modelType, true).
					Updates(map[string]any{"share": false, "updated_at": now}).Error; err != nil {
					return err
				}
			}
			var row orm.UserSelectedModel
			err := tx.Where("user_id = ? AND model_type = ?", userID, modelType).Take(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				createFields := map[string]any{
					"user_id":                            userID,
					"model_type":                         modelType,
					"user_model_provider_group_model_id": modelID,
					"user_name":                          userName,
					"created_at":                         now,
					"updated_at":                         now,
				}
				if autoShare {
					createFields["share"] = true
				}
				if err := tx.Model(&orm.UserSelectedModel{}).Create(createFields).Error; err != nil {
					return err
				}
			} else if err != nil {
				return err
			} else {
				updateFields := map[string]any{
					"user_model_provider_group_model_id": modelID,
					"user_name":                          userName,
					"updated_at":                         now,
				}
				if autoShare || private {
					updateFields["share"] = autoShare
				}
				if err := tx.Model(&orm.UserSelectedModel{}).
					Where("id = ?", row.ID).
					Updates(updateFields).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("user_id = ? AND model_type = ?", userID, modelType).
				Delete(&orm.UserSelectedCloudModel{}).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		if errors.Is(err, errSelectionModelType) || errors.Is(err, ErrProviderKeyDisabled) || errors.Is(err, ErrProviderKeyUnverified) {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
		} else if errors.Is(err, errEmbeddingSwitchNeedsClear) || errors.Is(err, errEmbeddingSignatureFailed) {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
		} else if errors.Is(err, errConnectionChanged) {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
		} else {
			common.ReplyErr(w, "save selected models failed", http.StatusInternalServerError)
		}
		return
	}

	if triggerLazyModeClear {
		scheduleImageGroupLazyClear(r.Context())
	}
	if checkLazyModeResetAfterSave {
		maybeScheduleImageGroupLazyReset(r.Context(), db)
	}

	out, err := loadSelectedModels(r.Context(), db, userID)
	if err != nil {
		common.ReplyErr(w, "query selected models failed", http.StatusInternalServerError)
		return
	}
	common.ReplyOK(w, selectedModelsResponse{Selections: out})
}

func loadSelectedModels(ctx context.Context, db *gorm.DB, userID string) ([]selectedModelItem, error) {
	return loadSelectedModelsInternal(ctx, db, userID, true)
}

func loadSelectedModelsInternal(ctx context.Context, db *gorm.DB, userID string, projectGlobalEmbedding bool) ([]selectedModelItem, error) {
	out := make([]selectedModelItem, 0)
	err := db.WithContext(ctx).
		Table("user_selected_models usm").
		Select(
			"usm.model_type, "+
				"usm.user_model_provider_group_model_id AS model_id, "+
				"usm.share, "+
				"m.user_model_provider_id, "+
				"m.user_model_provider_group_id, "+
				"m.name, "+
				"m.vision, m.model_settings, "+
				"m.provider_name, m.create_user_id, "+
				"m.model_type AS technical_model_type, "+
				"m.is_default, "+
				"m.enabled, "+
				"m.max_input_tokens, "+
				"g.name AS group_name, "+
				"g.base_url, "+
				"g.is_verified AS group_verified",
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
		Order("usm.model_type ASC").
		Scan(&out).Error
	if err != nil {
		return nil, err
	}
	providerIDs := make([]string, 0, len(out))
	for _, item := range out {
		providerIDs = append(providerIDs, item.UserModelProviderID)
	}
	identities, err := loadModelProviderIdentities(ctx, db, providerIDs)
	if err != nil {
		return nil, err
	}
	eligible := out[:0]
	for _, item := range out {
		identity := identities[item.UserModelProviderID]
		if identity.IsCustom && item.IsDefault && !item.GroupVerified {
			continue
		}
		item.BrandKey, item.ServiceKey, item.IsCustom = identity.BrandKey, identity.ServiceKey, identity.IsCustom
		item.LogoDataURL = identity.LogoDataURL
		item.ModelSettings = modelSettingsResponse(item.ModelSettingsRaw)
		item.Source = "own"
		item.ProviderID = item.UserModelProviderID
		item.ProviderGroupID = item.UserModelProviderGroupID
		item.Availability = "available"
		if !item.Enabled {
			item.Availability = "unavailable"
			item.UnavailableReason = "disabled"
		} else {
			var provider orm.UserModelProvider
			if err := db.WithContext(ctx).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", item.UserModelProviderID, item.CreateUserID).Take(&provider).Error; err != nil || !RuntimeSupportsModelTypeForProvider(ctx, db, provider, item.TechnicalModelType) {
				item.Availability = "unavailable"
				item.UnavailableReason = "runtime_unsupported"
			} else if baseURL, _, credentialErr := ResolveProviderRuntimeCredential(ctx, db, item.UserModelProviderGroupID); credentialErr != nil {
				item.Availability = "unavailable"
				item.UnavailableReason = "credentials_unavailable"
			} else {
				item.BaseURL = baseURL
			}
		}
		item.ReadOnly = isChatGPTProviderID(item.ProviderID)
		item.IsEditable = strings.EqualFold(strings.TrimSpace(item.ModelKey), "image_editing")
		if item.ModelKey == "vlm" {
			f := EffectiveModelFeatures(orm.UserModelProviderGroupModel{ModelType: item.TechnicalModelType, ModelSettings: item.ModelSettingsRaw, Vision: isChatTechnicalType(item.TechnicalModelType) || item.Vision != nil && *item.Vision})
			if f.Vision == nil || !*f.Vision {
				item.Availability = "unavailable"
				item.UnavailableReason = "runtime_unsupported"
			}
		}
		if item.ModelKey == EvoModelKey {
			features := EffectiveModelFeatures(orm.UserModelProviderGroupModel{ModelType: item.TechnicalModelType, ModelSettings: item.ModelSettingsRaw})
			if features.ToolCalling != nil && !*features.ToolCalling {
				continue
			}
			if _, ok := ResolveOpenCodeModel(item.ProviderName, item.Name, item.BaseURL, item.TechnicalModelType, item.IsDefault); !ok {
				continue
			}
		}
		eligible = append(eligible, item)
	}
	out = eligible
	cloudRows, err := loadSelectedCloudModels(ctx, db, userID)
	if err != nil {
		return nil, err
	}
	catalog, _ := ResolveCloudModelCatalog(ctx)
	byType := make(map[string]int, len(out))
	for index := range out {
		byType[out[index].ModelKey] = index
	}
	for _, row := range cloudRows {
		item := selectedModelItem{
			ModelKey: row.ModelType, ModelID: row.PublicModelKey, Source: "cloud",
			ProviderID: CloudSystemProviderID, Name: row.DisplayNameSnapshot,
			ProviderName: CloudSystemProviderName, Availability: "unavailable", ReadOnly: true,
			UnavailableReason: "model_unavailable", IsEditable: row.ModelType == "image_editing",
		}
		if model := FindCloudCatalogModel(catalog, row.ModelType, row.PublicModelKey); model != nil {
			item.Name = model.DisplayName
			item.Availability = model.Status
			if cloudCatalogModelUsable(*model) {
				item.UnavailableReason = ""
			} else {
				item.Availability = "unavailable"
			}
		} else if catalog.Reason != "" {
			item.UnavailableReason = catalog.Reason
		}
		if index, exists := byType[row.ModelType]; exists {
			out[index] = item
		} else {
			byType[row.ModelType] = len(out)
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModelKey < out[j].ModelKey })
	if projectGlobalEmbedding {
		return projectGlobalSelectedEmbedding(ctx, db, userID, out)
	}
	return out, nil
}

func projectGlobalSelectedEmbedding(ctx context.Context, db *gorm.DB, userID string, selected []selectedModelItem) ([]selectedModelItem, error) {
	choice, present, err := ResolveGlobalEmbeddingChoice(ctx, db)
	if err != nil {
		return nil, err
	}
	if !present {
		return selected, nil
	}
	filtered := make([]selectedModelItem, 0, len(selected))
	persistedEmbedding := make([]selectedModelItem, 0, 1)
	for _, item := range selected {
		if item.ModelKey == "embed_main" {
			persistedEmbedding = append(persistedEmbedding, item)
			continue
		}
		filtered = append(filtered, item)
	}
	if choice.ModelID == "" {
		if choice.Phase == "detached" || choice.indexState.StrictlyCleared {
			return filtered, nil
		}
		reason := choice.indexState.ReadinessReason
		if reason == "" {
			reason = "model_unavailable"
		}
		for _, item := range persistedEmbedding {
			item.Availability = "unavailable"
			item.UnavailableReason = reason
			filtered = append(filtered, item)
		}
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].ModelKey < filtered[j].ModelKey })
		return filtered, nil
	}
	if choice.Source == "cloud" {
		cloudItem := selectedModelItem{
			ModelKey: "embed_main", ModelID: choice.ModelID, Source: "cloud",
			ProviderID: CloudSystemProviderID, ProviderName: CloudSystemProviderName,
			Name: choice.ModelName, Availability: "unavailable", UnavailableReason: "model_unavailable", ReadOnly: true,
		}
		catalog, _ := ResolveCloudModelCatalog(ctx)
		if model := FindCloudCatalogModel(catalog, "embed_main", choice.ModelID); model != nil {
			cloudItem.Name = model.DisplayName
			if cloudCatalogModelUsable(*model) {
				cloudItem.Availability = model.Status
				cloudItem.UnavailableReason = ""
			}
		} else if catalog.Reason != "" {
			cloudItem.UnavailableReason = catalog.Reason
		}
		filtered = append(filtered, cloudItem)
	} else if choice.Source == "own" {
		ownerSelections := selected
		if choice.OwnerID != "" && choice.OwnerID != userID {
			ownerSelections, err = loadSelectedModelsInternal(ctx, db, choice.OwnerID, false)
			if err != nil {
				return nil, err
			}
		}
		active := selectedModelItem{
			ModelKey: "embed_main", ModelID: choice.ModelID, Source: "own",
			Name: choice.ModelName, ProviderName: choice.ProviderName,
			Availability: "unavailable", UnavailableReason: "model_unavailable", ReadOnly: true,
		}
		for _, item := range ownerSelections {
			if item.ModelKey == "embed_main" && item.ModelID == choice.ModelID && item.Source == "own" {
				active = item
				active.ReadOnly = choice.OwnerID != userID
				break
			}
		}
		filtered = append(filtered, active)
	}
	if choice.indexState.ReadinessReason != "" {
		for i := range filtered {
			if filtered[i].ModelKey == "embed_main" {
				filtered[i].Availability = "unavailable"
				filtered[i].UnavailableReason = choice.indexState.ReadinessReason
			}
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].ModelKey < filtered[j].ModelKey })
	return filtered, nil
}

func loadSelectedCloudModels(ctx context.Context, db *gorm.DB, userID string) ([]orm.UserSelectedCloudModel, error) {
	if db == nil || !db.Migrator().HasTable(&orm.UserSelectedCloudModel{}) {
		return nil, nil
	}
	rows := make([]orm.UserSelectedCloudModel, 0)
	err := db.WithContext(ctx).
		Where("user_id = ?", strings.TrimSpace(userID)).
		Order("model_type ASC").
		Find(&rows).Error
	return rows, err
}

func selectedCloudModel(ctx context.Context, db *gorm.DB, userID, modelType string) (*orm.UserSelectedCloudModel, error) {
	rows, err := loadSelectedCloudModels(ctx, db, userID)
	if err != nil {
		return nil, err
	}
	for index := range rows {
		if rows[index].ModelType == modelType {
			return &rows[index], nil
		}
	}
	return nil, nil
}

// SetSharedModel sets or clears the share flag for a selected model row.
// Protected by document.write permission (admin only).
var errChatGPTShare = errors.New("ChatGPT Plan models are private to the connected account")

func SetSharedModel(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}
	var req setSharedModelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	modelKey := strings.TrimSpace(req.ModelKey)
	if modelKey == "" {
		common.ReplyErr(w, "model_key is required", http.StatusBadRequest)
		return
	}
	if _, ok := allowedSelectionModelTypes[modelKey]; !ok {
		common.ReplyErr(w, "invalid model_key", http.StatusBadRequest)
		return
	}
	if modelKey == "embed_main" {
		common.ReplyErr(w, "embedding sharing follows the global selection", http.StatusBadRequest)
		return
	}
	userID := strings.TrimSpace(store.UserID(r))
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	if cloud, err := selectedCloudModel(r.Context(), db, userID, modelKey); err != nil {
		common.ReplyErr(w, "query selected models failed", http.StatusInternalServerError)
		return
	} else if cloud != nil {
		common.ReplyErr(w, "Cloud models cannot be shared", http.StatusBadRequest)
		return
	}
	now := time.Now()
	err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		// Look up the exact row by (user_id, model_type) — the unique key — so we
		// never accidentally touch another user's row for the same model_id.
		var row orm.UserSelectedModel
		if err := tx.Where("user_id = ? AND model_type = ?", userID, modelKey).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errSelectedModelNotFound
			}
			return err
		}
		if req.Share {
			var model orm.UserModelProviderGroupModel
			err := tx.Select("user_model_provider_id").Where("id = ? AND create_user_id = ?", row.UserModelProviderGroupModelID, userID).Take(&model).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if isChatGPTProviderID(model.UserModelProviderID) {
				return errChatGPTShare
			}
		}
		if req.Share && modelKey == EvoModelKey {
			eligible, err := openCodeModelEligible(
				r.Context(), tx, row.UserModelProviderGroupModelID, userID,
			)
			if err != nil {
				return err
			}
			if !eligible {
				return errOpenCodeModelIneligible
			}
		}
		if req.Share {
			// Clear any existing share=true for this model_key globally first.
			if err := tx.Model(&orm.UserSelectedModel{}).
				Where("model_type = ? AND share = ?", modelKey, true).
				Updates(map[string]any{"share": false, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		// Update only this specific row by primary key.
		return tx.Model(&orm.UserSelectedModel{}).
			Where("id = ?", row.ID).
			Updates(map[string]any{"share": req.Share, "updated_at": now}).Error
	})
	if err != nil {
		if errors.Is(err, errSelectedModelNotFound) {
			common.ReplyErr(w, "model not found in selected models", http.StatusNotFound)
			return
		}
		if errors.Is(err, errOpenCodeModelIneligible) {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
			return
		}
		if errors.Is(err, errChatGPTShare) {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
			return
		}
		common.ReplyErr(w, "update share failed", http.StatusInternalServerError)
		return
	}
	common.ReplyOK(w, map[string]any{"ok": true})
}

// GetModelReady checks whether a model of the given model_type is ready for the current user.
// If the role is source=static in the runtime config yaml it is always ready (no user selection
// required). Otherwise it checks the user's own selection first, then falls back to share=true.
func GetModelReady(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}
	userID := strings.TrimSpace(store.UserID(r))
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	modelType := strings.TrimSpace(r.URL.Query().Get("model_type"))
	if modelType == "" {
		common.ReplyErr(w, "model_type is required", http.StatusBadRequest)
		return
	}
	if modelType == "embed_main" {
		ready, present, err := globalEmbeddingReadiness(r.Context(), db, userID)
		if err != nil {
			common.ReplyErr(w, "query failed", http.StatusInternalServerError)
			return
		}
		if present {
			common.ReplyOK(w, ready)
			return
		}
	}
	if cloud, cloudErr := selectedCloudModel(r.Context(), db, userID, modelType); cloudErr != nil {
		common.ReplyErr(w, "query failed", http.StatusInternalServerError)
		return
	} else if cloud != nil {
		catalog, _ := ResolveCloudModelCatalog(r.Context())
		response := modelReadyResponse{
			Source: "cloud", Reason: "model_unavailable", CloudPlanURL: catalog.PlanURL,
			ProviderName: CloudSystemProviderName, ModelName: cloud.DisplayNameSnapshot,
		}
		if model := FindCloudCatalogModel(catalog, modelType, cloud.PublicModelKey); model != nil {
			response.ModelName = model.DisplayName
			response.Ready = cloudCatalogModelUsable(*model)
			if response.Ready {
				response.Reason = ""
			}
		} else if catalog.Reason != "" {
			response.Reason = catalog.Reason
		}
		if response.Ready {
			common.ReplyOK(w, response)
			return
		}
		ownReady, err := hasValidModelSelection(r.Context(), db, userID, modelType, false)
		if err != nil {
			common.ReplyErr(w, "query failed", http.StatusInternalServerError)
			return
		}
		if ownReady {
			common.ReplyOK(w, modelReadyResponse{
				Ready: true, Source: "own", FallbackFrom: "cloud", Reason: response.Reason,
			})
			return
		}
		sharedReady, err := hasValidModelSelection(r.Context(), db, userID, modelType, true)
		if err != nil {
			common.ReplyErr(w, "query failed", http.StatusInternalServerError)
			return
		}
		if sharedReady {
			fallback := modelReadyResponse{
				Ready: true, Source: "shared", FallbackFrom: "cloud", Reason: response.Reason,
			}
			if detail, detailErr := getSharedModelDetail(r.Context(), db, modelType); detailErr == nil && detail != nil {
				fallback.SharedByName = detail.UserName
				fallback.SharedByID = detail.UserID
				fallback.ProviderName = detail.ProviderName
				fallback.ModelName = detail.ModelName
				fallback.LogoDataURL = detail.LogoDataURL
			}
			common.ReplyOK(w, fallback)
			return
		}
		common.ReplyOK(w, response)
		return
	}

	// Static-source roles do not require a user selection — they are always ready.
	// A failure to reach the algorithm service is a deployment bug; surface it as
	// 502 Bad Gateway rather than silently returning ready=false.
	isDynamic, err := requiresDynamicSelection(r.Context(), modelType)
	if err != nil {
		common.ReplyErr(w, "algorithm service unavailable: cannot determine model source", http.StatusBadGateway)
		return
	}
	if !isDynamic {
		common.ReplyOK(w, modelReadyResponse{Ready: true, Source: "static"})
		return
	}
	ownReady, err := hasValidModelSelection(r.Context(), db, userID, modelType, false)
	if err != nil {
		common.ReplyErr(w, "query failed", http.StatusInternalServerError)
		return
	}
	if ownReady {
		common.ReplyOK(w, modelReadyResponse{Ready: true, Source: "own"})
		return
	}

	sharedReady, err := hasValidModelSelection(r.Context(), db, userID, modelType, true)
	if err != nil {
		common.ReplyErr(w, "query failed", http.StatusInternalServerError)
		return
	}
	if sharedReady {
		detail, detailErr := getSharedModelDetail(r.Context(), db, modelType)
		if detailErr != nil {
			common.ReplyOK(w, modelReadyResponse{Ready: true, Source: "shared"})
			return
		}
		resp := modelReadyResponse{Ready: true, Source: "shared"}
		if detail != nil {
			resp.SharedByName = detail.UserName
			resp.SharedByID = detail.UserID
			resp.ProviderName = detail.ProviderName
			resp.ModelName = detail.ModelName
			resp.LogoDataURL = detail.LogoDataURL
		}
		common.ReplyOK(w, resp)
		return
	}

	if modelType == "vlm" {
		ready, err := hasVisionLLMSelection(r.Context(), db, userID)
		if err != nil {
			common.ReplyErr(w, "query failed", http.StatusInternalServerError)
			return
		}
		if ready {
			common.ReplyOK(w, modelReadyResponse{Ready: true})
			return
		}
	}

	cloud, err := resolveCloudModelReadiness(r.Context(), modelType)
	if err == nil && cloud.Known {
		common.ReplyOK(w, modelReadyResponse{
			Ready: cloud.Ready, Source: "cloud", Reason: cloud.Reason, CloudPlanURL: cloud.PlanURL,
		})
		return
	}

	common.ReplyOK(w, modelReadyResponse{Ready: false})
}

// HasAnyMultimodalEmbeddingSelection reports whether any user still has a valid
// embed_image selection (joined model row not soft-deleted).
func HasAnyMultimodalEmbeddingSelection(ctx context.Context, db *gorm.DB) (bool, error) {
	var rows []orm.UserModelProviderGroupModel
	err := db.WithContext(ctx).
		Table("user_selected_models usm").
		Joins(
			"JOIN user_model_provider_group_models m ON "+
				"m.id = usm.user_model_provider_group_model_id AND "+
				"m.deleted_at IS NULL",
		).
		Where("usm.model_type = ?", "embed_image").
		Select("m.user_model_provider_id, m.create_user_id, m.provider_name, m.model_type").Scan(&rows).Error
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		var provider orm.UserModelProvider
		if err := db.WithContext(ctx).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", row.UserModelProviderID, row.CreateUserID).Take(&provider).Error; err != nil {
			continue
		}
		if RuntimeSupportsModelTypeForProvider(ctx, db, provider, row.ModelType) {
			return true, nil
		}
	}
	if !db.Migrator().HasTable(&orm.UserSelectedCloudModel{}) {
		return false, nil
	}
	var count int64
	err = db.WithContext(ctx).Model(&orm.UserSelectedCloudModel{}).
		Where("model_type = ?", "embed_image").Count(&count).Error
	return count > 0, err
}

func maybeScheduleImageGroupLazyReset(ctx context.Context, db *gorm.DB) {
	if !GetCachedModelFeatures().ImageEmbedEnabled {
		return
	}
	hasAny, err := HasAnyMultimodalEmbeddingSelection(ctx, db)
	if err != nil || hasAny {
		return
	}
	scheduleImageGroupLazyEmbed(ctx)
}

func hasUnavailableOwnCredentialSelection(ctx context.Context, db *gorm.DB, userID, modelType string) (bool, error) {
	var rows []orm.UserModelProviderGroupModel
	err := db.WithContext(ctx).Table("user_model_provider_group_models m").
		Select("m.*").
		Joins("JOIN user_selected_models usm ON usm.user_model_provider_group_model_id = m.id AND usm.user_id = m.create_user_id").
		Where("usm.user_id = ? AND usm.model_type = ? AND m.deleted_at IS NULL", userID, modelType).
		Scan(&rows).Error
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		var provider orm.UserModelProvider
		if err := db.WithContext(ctx).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", row.UserModelProviderID, row.CreateUserID).Take(&provider).Error; err != nil {
			continue
		}
		if RuntimeSupportsModelTypeForProvider(ctx, db, provider, row.ModelType) {
			if _, _, credentialErr := ResolveProviderRuntimeCredential(ctx, db, row.UserModelProviderGroupID); credentialErr != nil {
				return true, nil
			}
		}
	}
	return false, nil
}

// hasValidModelSelection reports whether a non-deleted selection exists.
// When sharedOnly is true, only share=true rows are considered.
func hasValidModelSelection(ctx context.Context, db *gorm.DB, userID, modelType string, sharedOnly bool) (bool, error) {
	if modelType == EvoModelKey {
		row, err := loadEligibleOpenCodeSelection(ctx, db, userID, sharedOnly)
		return row != nil, err
	}
	if sharedOnly {
		blocked, err := hasUnavailableOwnCredentialSelection(ctx, db, userID, modelType)
		if err != nil || blocked {
			return false, err
		}
	}
	var rows []struct {
		UserModelProviderID string
		CreateUserID        string
		ProviderName        string
		ModelType           string
		Vision              bool
		ModelSettings       string
		RuntimeGroupID      string
	}
	q := db.WithContext(ctx).
		Table("user_selected_models usm").
		Joins(
			"JOIN user_model_provider_group_models m ON "+
				"m.id = usm.user_model_provider_group_model_id AND "+
				"m.create_user_id = usm.user_id AND "+
				"m.deleted_at IS NULL",
		).
		Joins("JOIN user_model_provider_groups g ON g.id = m.user_model_provider_group_id AND g.user_model_provider_id = m.user_model_provider_id AND g.create_user_id = m.create_user_id AND g.deleted_at IS NULL").
		Where("usm.model_type = ?", modelType)
	if sharedOnly {
		q = q.Where("usm.share = ? AND g.is_verified = ?", true, true)
	} else {
		q = q.Where("usm.user_id = ?", userID)
	}
	if err := q.Select("m.user_model_provider_id, m.create_user_id, m.provider_name, m.model_type, m.vision, m.model_settings, g.id AS runtime_group_id").Scan(&rows).Error; err != nil {
		return false, err
	}
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(modelType), "vlm") {
			features := EffectiveModelFeatures(orm.UserModelProviderGroupModel{ModelType: row.ModelType, Vision: row.Vision || isChatTechnicalType(row.ModelType), ModelSettings: row.ModelSettings})
			if features.Vision == nil || !*features.Vision {
				continue
			}
		}
		var provider orm.UserModelProvider
		if err := db.WithContext(ctx).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", row.UserModelProviderID, row.CreateUserID).Take(&provider).Error; err != nil {
			continue
		}
		if RuntimeSupportsModelTypeForProvider(ctx, db, provider, row.ModelType) {
			if _, _, err := ResolveProviderRuntimeCredential(ctx, db, row.RuntimeGroupID); err == nil {
				return true, nil
			}
		}
	}
	return false, nil
}

// IsModelReady checks whether a model of the given model_type is available for the user.
// Static-source roles (non-dynamic yaml entries) are always ready without a DB selection.
// For dynamic roles it first checks the user's own valid selection, then falls back to any
// valid share=true row.
// An error is returned when the algorithm service is unreachable — callers should surface
// this as a 502 rather than treating it as "not ready".
func IsModelReady(ctx context.Context, db *gorm.DB, userID, modelType string) (bool, error) {
	if modelType == "embed_main" {
		ready, present, err := globalEmbeddingReadiness(ctx, db, userID)
		if err != nil || present {
			return ready.Ready, err
		}
	}
	if cloud, err := selectedCloudModel(ctx, db, userID, modelType); err != nil {
		return false, err
	} else if cloud != nil {
		catalog, _ := ResolveCloudModelCatalog(ctx)
		model := FindCloudCatalogModel(catalog, modelType, cloud.PublicModelKey)
		return model != nil && cloudCatalogModelUsable(*model), nil
	}
	isDynamic, err := requiresDynamicSelection(ctx, modelType)
	if err != nil {
		return false, err
	}
	if !isDynamic {
		return true, nil
	}
	ownReady, err := hasValidModelSelection(ctx, db, userID, modelType, false)
	if err != nil {
		return false, err
	}
	if ownReady {
		return true, nil
	}
	sharedReady, err := hasValidModelSelection(ctx, db, userID, modelType, true)
	if err != nil {
		return false, err
	}
	if !sharedReady && modelType == "vlm" {
		return hasVisionLLMSelection(ctx, db, userID)
	}
	return sharedReady, nil
}

func requiresDynamicSelection(ctx context.Context, modelType string) (bool, error) {
	if modelType == EvoModelKey {
		return true, nil
	}
	return FetchRoleIsDynamic(ctx, modelType)
}

// Match main-model selection precedence: a text-only own LLM must not inherit
// the vision flag of somebody else's shared LLM.
func hasVisionLLMSelection(ctx context.Context, db *gorm.DB, userID string) (bool, error) {
	type candidate struct {
		ID             string
		Vision         bool
		ModelType      string
		ModelSettings  string
		RuntimeGroupID string
	}
	for _, shared := range []bool{false, true} {
		var rows []candidate
		q := db.WithContext(ctx).Table("user_selected_models usm").
			Select("m.id, m.vision, m.model_type, m.model_settings, g.id AS runtime_group_id").
			Joins("JOIN user_model_provider_group_models m ON m.id = usm.user_model_provider_group_model_id AND m.deleted_at IS NULL AND m.create_user_id = usm.user_id").
			Joins("JOIN user_model_provider_groups g ON g.id = m.user_model_provider_group_id AND g.user_model_provider_id = m.user_model_provider_id AND g.create_user_id = m.create_user_id AND g.deleted_at IS NULL").
			Where("usm.model_type = ?", "llm")
		if shared {
			q = q.Where("usm.share = ? AND g.is_verified = ?", true, true)
		} else {
			q = q.Where("usm.user_id = ?", userID)
		}
		if err := q.Order("usm.updated_at DESC").Scan(&rows).Error; err != nil {
			return false, err
		}
		for _, row := range rows {
			if _, _, err := ResolveProviderRuntimeCredential(ctx, db, row.RuntimeGroupID); err == nil {
				features := EffectiveModelFeatures(orm.UserModelProviderGroupModel{ModelType: row.ModelType, Vision: row.Vision, ModelSettings: row.ModelSettings})
				return features.Vision != nil && *features.Vision, nil
			}
		}
		if !shared && len(rows) > 0 {
			return false, nil
		}
	}
	return false, nil
}
