package modelprovider

import (
	"context"
	"sync"

	"gorm.io/gorm"
)

const (
	CloudSystemProviderID   = "lazymind-cloud"
	CloudSystemProviderName = "LazyMind Cloud"
)

type CloudCatalogModel struct {
	ModelKey       string
	DisplayName    string
	ModelType      string
	Capabilities   []string
	Status         string
	Lifecycle      string
	DefaultForType bool
}

type CloudModelCatalog struct {
	Known           bool
	Available       bool
	HasTokenPlan    bool
	Reason          string
	PlanURL         string
	ProviderID      string
	ProviderName    string
	CatalogRevision string
	Models          []CloudCatalogModel
}

type CloudCatalogProvider interface {
	CloudModelCatalog(context.Context) (CloudModelCatalog, error)
}

var cloudCatalogState struct {
	sync.RWMutex
	provider CloudCatalogProvider
}

func SetCloudCatalogProvider(provider CloudCatalogProvider) {
	cloudCatalogState.Lock()
	cloudCatalogState.provider = provider
	cloudCatalogState.Unlock()
}

func ResolveCloudModelCatalog(ctx context.Context) (CloudModelCatalog, error) {
	cloudCatalogState.RLock()
	provider := cloudCatalogState.provider
	cloudCatalogState.RUnlock()
	if provider == nil {
		return CloudModelCatalog{}, nil
	}
	return provider.CloudModelCatalog(ctx)
}

func FindCloudCatalogModel(catalog CloudModelCatalog, modelType, modelKey string) *CloudCatalogModel {
	for index := range catalog.Models {
		model := &catalog.Models[index]
		if model.ModelType == modelType && model.ModelKey == modelKey {
			return model
		}
	}
	return nil
}

func DefaultCloudCatalogModel(catalog CloudModelCatalog, modelType string) *CloudCatalogModel {
	var fallback *CloudCatalogModel
	for index := range catalog.Models {
		model := &catalog.Models[index]
		if model.ModelType != modelType || !cloudCatalogModelSelectable(*model) {
			continue
		}
		if fallback == nil {
			fallback = model
		}
		if model.DefaultForType {
			return model
		}
	}
	return fallback
}

func cloudCatalogModelUsable(model CloudCatalogModel) bool {
	return (model.Status == "available" || model.Status == "degraded") && model.Lifecycle != "retired"
}

func cloudCatalogModelSelectable(model CloudCatalogModel) bool {
	return cloudCatalogModelUsable(model) && (model.Lifecycle == "" || model.Lifecycle == "active")
}

// The desktop Cloud session resolves credentials for an exact catalog entry.
type cloudProbeResolver interface {
	CloudProbeConnection(context.Context, string, string) (baseURL, token string, available bool, err error)
}

func loadCloudProbeSnapshot(ctx context.Context, groupID, modelID string) (modelProbeSnapshot, *ModelProbeResponse, error) {
	var empty modelProbeSnapshot
	if groupID != "cloud-system" {
		return empty, nil, gorm.ErrRecordNotFound
	}
	cloudCatalogState.RLock()
	provider := cloudCatalogState.provider
	cloudCatalogState.RUnlock()
	resolver, ok := provider.(cloudProbeResolver)
	if !ok {
		return empty, &ModelProbeResponse{Status: "failed", Code: "permission_denied"}, nil
	}
	catalog, err := provider.CloudModelCatalog(ctx)
	if err != nil {
		return empty, nil, err
	}
	for _, model := range catalog.Models {
		if model.ModelKey != modelID || !cloudCatalogModelSelectable(model) {
			continue
		}
		url, token, available, err := resolver.CloudProbeConnection(ctx, model.ModelType, modelID)
		if err != nil {
			return empty, nil, err
		}
		if !available {
			break
		}
		kind := normalizedDeclaredModelType(model.ModelType)
		return modelProbeSnapshot{Model: modelID, ModelType: kind, Source: "OpenAI", Vision: kind == "vlm", URL: url, APIKey: token}, nil, nil
	}
	return empty, &ModelProbeResponse{Status: "failed", Code: "model_not_found"}, nil
}
