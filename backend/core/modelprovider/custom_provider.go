package modelprovider

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/credentialvault"
	"lazymind/core/store"
)

// RuntimeProviderName separates a supplier's editable display identity from the
// protocol adapter used to check credentials and construct runtime model calls.
func RuntimeProviderName(provider orm.UserModelProvider) string {
	if name := strings.TrimSpace(provider.ProtocolName); name != "" {
		return name
	}
	if !provider.IsCustom {
		if profile, ok := providerServiceProfiles[strings.TrimSpace(provider.Name)]; ok {
			return profile.adapter
		}
	}
	return provider.Name
}

var errCanonicalGroupExists = errors.New("model supplier already has credential storage")
var errCustomProviderNameExists = errors.New("model supplier name already exists")

func checkCustomProviderName(tx *gorm.DB, userID, excludeID, name string) error {
	var providers []orm.UserModelProvider
	if err := tx.Select("id", "name").Where("create_user_id = ? AND category = ? AND deleted_at IS NULL", userID, defaultProviderCategory).Find(&providers).Error; err != nil {
		return err
	}
	for _, provider := range providers {
		if provider.ID != excludeID && strings.EqualFold(strings.TrimSpace(provider.Name), name) {
			return errCustomProviderNameExists
		}
	}
	return nil
}

type createCustomProviderRequest struct {
	LogoDataURL      *string `json:"logo_data_url,omitempty"`
	Name             string  `json:"name"`
	SourceProviderID string  `json:"source_provider_id"`
	BaseURL          string  `json:"base_url"`
}
type customProviderResponse struct {
	LogoDataURL string `json:"logo_data_url,omitempty"`
	ID          string `json:"id"`
	GroupID     string `json:"group_id,omitempty"`
	Name        string `json:"name,omitempty"`
}

func validCustomProviderURL(protocol, value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Host != "" && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" && len(value) <= 1024 && !hasOpenAIRequestPath(protocol, value)
}

func CreateCustomProvider(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	user := strings.TrimSpace(store.UserID(r))
	if db == nil {
		common.ReplyErr(w, "store not initialized", 500)
		return
	}
	if user == "" {
		common.ReplyErr(w, "missing X-User-Id", 400)
		return
	}
	var req createCustomProviderRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, customProviderBodyLimit)).Decode(&req) != nil {
		common.ReplyErr(w, "invalid body", 400)
		return
	}
	req.Name, req.SourceProviderID, req.BaseURL = strings.TrimSpace(req.Name), strings.TrimSpace(req.SourceProviderID), strings.TrimSpace(req.BaseURL)
	if req.Name == "" || len(req.Name) > 255 {
		common.ReplyErr(w, "name must contain 1 to 255 bytes", 400)
		return
	}
	logo := ""
	if req.LogoDataURL != nil {
		var err error
		logo, err = normalizeProviderLogo(*req.LogoDataURL)
		if err != nil {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	var source orm.UserModelProvider
	if err := db.WithContext(r.Context()).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL AND category = ?", req.SourceProviderID, user, defaultProviderCategory).Take(&source).Error; err != nil {
		common.ReplyErr(w, "source model provider not found", 404)
		return
	}
	if isChatGPTProviderID(source.ID) {
		common.ReplyErr(w, "ChatGPT Plan cannot be used as a supplier template", http.StatusBadRequest)
		return
	}
	if !validCustomProviderURL(RuntimeProviderName(source), req.BaseURL) {
		common.ReplyErr(w, "base_url must be an HTTP(S) API root", 400)
		return
	}
	now := time.Now().UTC()
	row := orm.UserModelProvider{ID: common.GenerateID(), DefaultModelProviderID: source.DefaultModelProviderID, Name: req.Name, ProtocolName: RuntimeProviderName(source), IsCustom: true, Category: defaultProviderCategory, Capabilities: strings.Join(modelSupplierCapabilities(source.Capabilities), ","), BaseURL: LazyLLMBaseURL(RuntimeProviderName(source), req.BaseURL), BaseModel: orm.BaseModel{CreateUserID: user, CreateUserName: store.UserName(r), CreatedAt: now, UpdatedAt: now}}
	row.LogoDataURL = logo
	group := orm.UserModelProviderGroup{ID: common.GenerateID(), UserModelProviderID: row.ID, Name: row.Name, BaseURL: row.BaseURL, CredentialRevision: 1, BaseModel: row.BaseModel}
	if err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := lockProvider(tx, &source); err != nil {
			return err
		}
		if err := checkCustomProviderName(tx, user, "", row.Name); err != nil {
			return err
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return tx.Create(&group).Error
	}); err != nil {
		if errors.Is(err, errCustomProviderNameExists) {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
			return
		}
		common.ReplyErr(w, "create custom provider failed", 500)
		return
	}
	common.ReplyOK(w, customProviderResponse{ID: row.ID, GroupID: group.ID, Name: row.Name, LogoDataURL: row.LogoDataURL})
}

func customProviderForRequest(w http.ResponseWriter, r *http.Request) (*gorm.DB, orm.UserModelProvider, bool) {
	return mutableProviderForRequest(w, r, false)
}

func mutableProviderForRequest(w http.ResponseWriter, r *http.Request, reset bool) (*gorm.DB, orm.UserModelProvider, bool) {
	db := store.DB()
	var row orm.UserModelProvider
	user := strings.TrimSpace(store.UserID(r))
	if db == nil {
		common.ReplyErr(w, "store not initialized", 500)
		return db, row, false
	}
	if user == "" {
		common.ReplyErr(w, "missing X-User-Id", 400)
		return db, row, false
	}
	if err := db.WithContext(r.Context()).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", strings.TrimSpace(mux.Vars(r)["model_provider_id"]), user).Take(&row).Error; err != nil {
		common.ReplyErr(w, "model provider not found", 404)
		return db, row, false
	}
	if (!reset && !row.IsCustom) || (reset && row.IsCustom) || !hasSharedProviderEndpoint(row) {
		common.ReplyErr(w, "only custom model suppliers can be renamed or deleted", 400)
		return db, row, false
	}
	return db, row, true
}

func UpdateCustomProvider(w http.ResponseWriter, r *http.Request) {
	db, row, ok := customProviderForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Name        *string `json:"name"`
		LogoDataURL *string `json:"logo_data_url,omitempty"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, customProviderBodyLimit)).Decode(&req) != nil {
		common.ReplyErr(w, "invalid body", 400)
		return
	}
	if req.Name == nil && req.LogoDataURL == nil {
		common.ReplyErr(w, "name or logo_data_url is required", 400)
		return
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		req.Name = &trimmed
	}
	if req.Name != nil && (*req.Name == "" || len(*req.Name) > 255) {
		common.ReplyErr(w, "name must contain 1 to 255 bytes", 400)
		return
	}
	logo := ""
	if req.LogoDataURL != nil {
		var err error
		logo, err = normalizeProviderLogo(*req.LogoDataURL)
		if err != nil {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	now := time.Now().UTC()
	err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := lockProvider(tx, &row); err != nil {
			return err
		}
		updates := map[string]any{"updated_at": now}
		if req.LogoDataURL != nil {
			updates["logo_data_url"] = logo
			row.LogoDataURL = logo
		}
		if req.Name == nil || *req.Name == row.Name {
			return tx.Model(&row).Updates(updates).Error
		}
		name := *req.Name
		if err := checkCustomProviderName(tx, row.CreateUserID, row.ID, name); err != nil {
			return err
		}
		var groups []orm.UserModelProviderGroup
		if err := tx.Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Find(&groups).Error; err != nil {
			return err
		}
		for i := range groups {
			key, err := apiKeyForGroup(tx, &groups[i])
			if err != nil {
				return err
			}
			if err := validateSavedKeyPool(row, name, row.BaseURL, key); err != nil {
				return err
			}
		}
		updates["name"] = name
		if err := tx.Model(&row).Updates(updates).Error; err != nil {
			return err
		}
		row.Name = name
		if err := tx.Model(&orm.UserModelProviderGroup{}).Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Updates(map[string]any{"name": name, "updated_at": now}).Error; err != nil {
			return err
		}
		if tx.Migrator().HasTable(&orm.EmbeddingIndexState{}) && tx.Migrator().HasTable(&orm.UserModelProviderGroupModel{}) {
			var modelIDs []string
			if err := tx.Model(&orm.UserModelProviderGroupModel{}).
				Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).
				Pluck("id", &modelIDs).Error; err != nil {
				return err
			}
			if len(modelIDs) > 0 {
				if err := tx.Model(&orm.EmbeddingIndexState{}).
					Where("scope = ? AND active_source = ? AND active_model_id IN ?", globalEmbeddingScope, "own", modelIDs).
					Updates(map[string]any{"active_provider_name": name, "updated_at": now}).Error; err != nil {
					return err
				}
			}
		}
		for _, g := range groups {
			if err := enqueueCredentialBackup(tx, g.ID, max(g.CredentialRevision, 1), credentialvault.BackupUpsert, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errCustomProviderNameExists) {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
			return
		}
		common.ReplyErr(w, "rename custom provider failed", 500)
		return
	}
	common.ReplyOK(w, customProviderResponse{ID: row.ID, Name: row.Name, LogoDataURL: row.LogoDataURL})
}

func DeleteCustomProvider(w http.ResponseWriter, r *http.Request) {
	clearProviderConfiguration(w, r, false)
}

func ResetProvider(w http.ResponseWriter, r *http.Request) {
	clearProviderConfiguration(w, r, true)
}

func clearProviderConfiguration(w http.ResponseWriter, r *http.Request, reset bool) {
	db, row, ok := mutableProviderForRequest(w, r, reset)
	if !ok {
		return
	}
	hasImage := false
	now := time.Now().UTC()
	var downgraded int64
	err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := lockProvider(tx, &row); err != nil {
			return err
		}
		var models []orm.UserModelProviderGroupModel
		if err := tx.Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Find(&models).Error; err != nil {
			return err
		}
		embeddingModelIDs := make([]string, 0)
		for _, model := range models {
			if isTextEmbeddingModelType(model.ModelType) {
				embeddingModelIDs = append(embeddingModelIDs, model.ID)
			}
			hasImage = hasImage || isMultimodalEmbeddingModelType(model.ModelType)
		}
		if err := guardEmbeddingRemoval(tx, row.CreateUserID, embeddingModelIDs...); err != nil {
			return err
		}

		var groups []orm.UserModelProviderGroup
		if err := tx.Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Find(&groups).Error; err != nil {
			return err
		}
		for _, g := range groups {
			if err := enqueueCredentialBackup(tx, g.ID, max(g.CredentialRevision, 1)+1, credentialvault.BackupDelete, now); err != nil {
				return err
			}
		}
		if tx.Migrator().HasTable(&orm.UserSelectedModel{}) {
			var ids []string
			if err := tx.Model(&orm.UserModelProviderGroupModel{}).Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) > 0 {
				if err := tx.Where("user_model_provider_group_model_id IN ?", ids).Delete(&orm.UserSelectedModel{}).Error; err != nil {
					return err
				}
			}
		}
		updates := map[string]any{"deleted_at": now, "updated_at": now}
		if err := tx.Model(&orm.UserModelProviderGroupModel{}).Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&orm.UserModelProviderGroup{}).Where("user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", row.ID, row.CreateUserID).Updates(updates).Error; err != nil {
			return err
		}
		updates["active_key_id"], updates["active_key_group_id"], updates["active_key_initialized"], updates["active_key_revision"] = "", "", true, row.ActiveKeyRevision+1
		if reset {
			var template orm.DefaultModelProvider
			if err := tx.Where("id = ? AND deleted_at IS NULL", row.DefaultModelProviderID).Take(&template).Error; err != nil {
				return err
			}
			delete(updates, "deleted_at")
			updates["base_url"] = template.BaseURL
			updates["request_config"] = ""
			updates["protocol_name"] = ""
			updates["logo_data_url"] = ""
			updates["active_key_initialized"] = false
		}
		if err := tx.Model(&row).Updates(updates).Error; err != nil {
			return err
		}
		return clearEmbeddingStateAfterRemoval(tx, embeddingModelIDs...)
	})
	if err != nil {
		if replyEmbeddingMutationConflict(w, err) {
			return
		}
		common.ReplyErr(w, "delete custom provider failed", 500)
		return
	}
	if hasImage {
		maybeScheduleImageGroupLazyReset(r.Context(), db)
	}
	common.ReplyOK(w, deleteGroupResponse{ID: row.ID, DowngradedKnowledgeBases: downgraded})
}
