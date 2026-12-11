package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/credentialvault"
	"lazymind/core/store"
)

func hasSharedProviderEndpoint(provider orm.UserModelProvider) bool {
	return strings.EqualFold(strings.TrimSpace(provider.Category), defaultProviderCategory)
}

// Groups retain a mirrored URL for runtime/backward compatibility. Model
// suppliers own the URL; connection instances only own their name and keys.
func connectionBaseURL(provider orm.UserModelProvider, fallback string) string {
	if hasSharedProviderEndpoint(provider) && strings.TrimSpace(provider.BaseURL) != "" {
		return LazyLLMBaseURL(RuntimeProviderName(provider), strings.TrimSpace(provider.BaseURL))
	}
	return LazyLLMBaseURL(RuntimeProviderName(provider), strings.TrimSpace(fallback))
}

func lockProvider(tx *gorm.DB, provider *orm.UserModelProvider) error {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", provider.ID, provider.CreateUserID).Take(provider).Error
}

type updateProviderEndpointRequest struct {
	BaseURL string `json:"base_url"`
}
type updateProviderEndpointResponse struct {
	ID      string `json:"id"`
	BaseURL string `json:"base_url"`
}

// UpdateProviderEndpoint changes the shared endpoint for all of a supplier's
// connections atomically. Existing keys, models, and selected-model IDs survive.
func UpdateProviderEndpoint(w http.ResponseWriter, r *http.Request) {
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
	providerID := strings.TrimSpace(mux.Vars(r)["model_provider_id"])
	var req updateProviderEndpointRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	var parent orm.UserModelProvider
	if err := db.WithContext(r.Context()).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", providerID, userID).Take(&parent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ReplyErr(w, "model provider not found", http.StatusNotFound)
		} else {
			common.ReplyErr(w, "query model provider failed", http.StatusInternalServerError)
		}
		return
	}
	if !hasSharedProviderEndpoint(parent) {
		common.ReplyErr(w, "only model suppliers have a shared endpoint", http.StatusBadRequest)
		return
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || len(baseURL) > 1024 || hasOpenAIRequestPath(RuntimeProviderName(parent), baseURL) {
		common.ReplyErr(w, "base_url must be an HTTP(S) API root without credentials, query, fragment, or request path", http.StatusBadRequest)
		return
	}
	baseURL = LazyLLMBaseURL(RuntimeProviderName(parent), baseURL)
	if err := setProviderEndpoint(r.Context(), db, &parent, baseURL, time.Now()); err != nil {
		if replyEmbeddingMutationConflict(w, err) {
			return
		}
		common.ReplyErr(w, "update model provider endpoint failed", http.StatusInternalServerError)
		return
	}
	common.ReplyOK(w, updateProviderEndpointResponse{ID: parent.ID, BaseURL: parent.BaseURL})
}

func setProviderEndpoint(ctx context.Context, db *gorm.DB, parent *orm.UserModelProvider, baseURL string, now time.Time) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockProvider(tx, parent); err != nil {
			return err
		}
		if err := initializeProviderActiveKey(tx, parent); err != nil {
			return err
		}
		if parent.RequestConfig != "" {
			config := savedRequestConfig(tx, *parent)
			if normalizeBaseURLForCompare(parent.BaseURL) != normalizeBaseURLForCompare(baseURL) {
				previousDefaults := config.Defaults
				updated := *parent
				updated.BaseURL = baseURL
				config.Defaults = providerRequestDefaults(tx, updated)
				for protocol, value := range config.Endpoints {
					if protocol != config.DefaultProtocol && normalizeBaseURLForCompare(value) == normalizeBaseURLForCompare(previousDefaults[protocol]) {
						config.Endpoints[protocol] = ""
					}
				}
			}
			config.Endpoints[config.DefaultProtocol] = baseURL
			encoded, err := json.Marshal(config)
			if err != nil {
				return err
			}
			parent.RequestConfig = string(encoded)
		}
		return updateProviderEndpointLocked(tx, parent, baseURL, now, false, false)
	})
}

// The caller holds the supplier lock. A protocol/metadata update refreshes the
// encrypted backup revision even when the active endpoint has not changed.
func updateProviderEndpointLocked(tx *gorm.DB, parent *orm.UserModelProvider, baseURL string, now time.Time, refresh, invalidate bool) error {
	changed := normalizeBaseURLForCompare(parent.BaseURL) != normalizeBaseURLForCompare(baseURL)
	if changed {
		if err := guardEmbeddingRuntimeMutation(tx, parent.CreateUserID, parent.ID, "", ""); err != nil {
			if !errors.Is(err, errEmbeddingIdentityInUse) {
				return err
			}
			if emptyErr := invalidateEmptyEmbeddingEndpoint(tx, parent.ID, now); emptyErr != nil {
				if errors.Is(emptyErr, errEmbeddingIdentityInUse) {
					return err
				}
				return emptyErr
			}
		}
	}
	var groups []orm.UserModelProviderGroup
	if err := tx.Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", parent.ID, parent.CreateUserID).
		Order("created_at ASC, id ASC").Find(&groups).Error; err != nil {
		return err
	}
	for i := range groups {
		group := &groups[i]
		mirrorChanged := normalizeBaseURLForCompare(group.BaseURL) != normalizeBaseURLForCompare(baseURL)
		if !refresh && !changed && !mirrorChanged {
			continue
		}
		key, err := apiKeyForGroup(tx, group)
		if err != nil {
			return err
		}
		if err := validateSavedKeyPool(*parent, group.Name, baseURL, key); err != nil {
			return err
		}
		revision := max(group.CredentialRevision, 1) + 1
		updates, err := encryptedAPIKeyUpdates(parent.CreateUserID, group.ID, revision, key, group.CredentialVersion)
		if err != nil {
			return err
		}
		updates["base_url"], updates["is_verified"], updates["updated_at"] = baseURL, group.IsVerified && !changed && !mirrorChanged && !invalidate, now
		if err := tx.Model(group).Updates(updates).Error; err != nil {
			return err
		}
		if err := enqueueCredentialBackup(tx, group.ID, revision, credentialvault.BackupUpsert, now); err != nil {
			return err
		}
	}
	if err := tx.Model(parent).Updates(map[string]any{"base_url": baseURL, "request_config": parent.RequestConfig, "updated_at": now}).Error; err != nil {
		return err
	}
	parent.BaseURL = baseURL
	return nil
}

// Called inside the supplier update transaction after the active embedding
// guard rejects a changed URL. A saved selection alone is not knowledge data.
// Invalidate its old fingerprint and fence stale parsing jobs atomically with
// the URL change; any later model selection still performs the signed probe
// and empty-index cleanup before it can use a different vector space.
func invalidateEmptyEmbeddingEndpoint(tx *gorm.DB, providerID string, now time.Time) error {
	for _, model := range []any{&orm.EmbeddingIndexState{}, &orm.Dataset{}, &orm.Document{}, &orm.DocumentProcessingState{}} {
		if !tx.Migrator().HasTable(model) {
			return errEmbeddingIdentityInUse
		}
	}
	var state orm.EmbeddingIndexState
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope = ?", globalEmbeddingScope).Take(&state).Error
	missing := errors.Is(err, gorm.ErrRecordNotFound)
	if missing {
		state, err = loadGlobalEmbeddingState(tx.Statement.Context, tx)
	}
	if err != nil {
		return err
	}
	if state.Phase == "clearing" || state.Phase == "cleanup_failed" || state.TargetModelID != "" {
		return errEmbeddingIdentityInUse
	}
	status, err := loadEmbeddingIndexStatus(tx.Statement.Context, tx)
	if err != nil {
		return err
	}
	if status.AffectedKnowledgeBases > 0 {
		return errEmbeddingIdentityInUse
	}
	if state.ActiveSource != "own" || state.ActiveModelID == "" {
		return nil
	}
	var affected int64
	if err := tx.Model(&orm.UserModelProviderGroupModel{}).
		Where("id = ? AND user_model_provider_id = ?", state.ActiveModelID, providerID).Count(&affected).Error; err != nil {
		return err
	}
	if affected == 0 {
		return nil
	}
	state.Signature = ""
	state.Generation++
	state.UpdatedAt = now
	if missing {
		return tx.Create(&state).Error
	}
	return tx.Model(&orm.EmbeddingIndexState{}).Where("scope = ?", globalEmbeddingScope).Updates(map[string]any{
		"signature": "", "generation": state.Generation, "updated_at": now,
	}).Error
}

var errConnectionChanged = errors.New("connection changed; reload and retry")

// All connection credential writers share the supplier lock. Optimistic checks
// additionally reject work verified against credentials/URLs that changed while
// a slow upstream check was in flight.
func updateConnectionSafely(tx *gorm.DB, parent *orm.UserModelProvider, row *orm.UserModelProviderGroup, expectedURL string, updates map[string]any) error {
	if hasSharedProviderEndpoint(*parent) {
		if err := lockProvider(tx, parent); err != nil {
			return err
		}
		if normalizeBaseURLForCompare(connectionBaseURL(*parent, expectedURL)) != normalizeBaseURLForCompare(expectedURL) {
			return errConnectionChanged
		}
	}
	result := tx.Model(&orm.UserModelProviderGroup{}).
		Where("id = ? AND user_model_provider_id = ? AND create_user_id = ? AND credential_revision = ? AND base_url = ? AND deleted_at IS NULL", row.ID, parent.ID, row.CreateUserID, row.CredentialRevision, row.BaseURL).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errConnectionChanged
	}
	if parent.Category == "ocr" && !row.IsVerified && updates["is_verified"] == true {
		return selectSoleVerifiedOCR(tx, *row)
	}
	return nil
}
