package modelprovider

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"lazymind/core/common/orm"
)

func TestModelCatalogHasNoMaxInputTokens(t *testing.T) {
	yamlBytes, err := os.ReadFile("../config/model_catalog.yaml")
	if err != nil {
		t.Fatalf("read model catalog: %v", err)
	}
	if strings.Contains(string(yamlBytes), "max_input_tokens") {
		t.Fatal("model_catalog.yaml must not define max_input_tokens; use model_context_windows.yaml")
	}
}

func TestTranslationCatalogMatchesRuntimeDeclarations(t *testing.T) {
	seen := map[string]bool{}
	for _, file := range []string{"model_catalog.yaml", "translation_providers_paused.yaml"} {
		data, err := os.ReadFile("../config/" + file)
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := loadModelCatalog(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, supplier := range catalog["translation_providers"].Suppliers {
			spec, ok := TranslationProvider(supplier.Name)
			if !ok {
				t.Errorf("catalog supplier %s has no runtime declaration", supplier.Name)
				continue
			}
			if spec.Available != (file == "model_catalog.yaml") {
				t.Errorf("availability differs for %s", supplier.Name)
			}
			seen[strings.ToLower(supplier.Name)] = true
			keyless := strings.Contains(strings.Join(supplier.Capabilities, ","), "keyless_translation")
			if keyless != spec.Keyless {
				t.Errorf("credential declaration differs for %s", supplier.Name)
			}
		}
	}
	for name := range translationProviders {
		if !seen[name] {
			t.Errorf("runtime provider %s missing from catalog", name)
		}
	}
}

func TestModelCatalogIncludesOpenRouter(t *testing.T) {
	yamlBytes, err := os.ReadFile("../config/model_catalog.yaml")
	if err != nil {
		t.Fatalf("read model catalog: %v", err)
	}
	catalog, err := loadModelCatalog(yamlBytes)
	if err != nil {
		t.Fatalf("load model catalog: %v", err)
	}

	for _, supplier := range catalog["model_providers"].Suppliers {
		if supplier.Name != "OpenRouter" {
			continue
		}
		if supplier.BaseURL != "https://openrouter.ai/api/v1/" {
			t.Fatalf("unexpected OpenRouter base URL: %q", supplier.BaseURL)
		}
		modelsByName := make(map[string]catalogModel, len(supplier.Models))
		for _, model := range supplier.Models {
			modelsByName[model.Name] = model
		}
		expectedTypes := map[string]string{
			"anthropic/claude-fable-5.1":            "llm",
			"anthropic/claude-opus-5":               "llm",
			"z-ai/glm-5.3-flash":                    "llm",
			"z-ai/glm-5.3":                          "llm",
			"deepseek/deepseek-v4-pro":              "llm",
			"nvidia/nemotron-3.5-lightning:free":    "llm",
			"z-ai/glm-5.2:free":                     "llm",
			"openrouter/free":                       "vlm",
			"openrouter/auto":                       "vlm",
			"openai/gpt-5.6-sol":                    "vlm",
			"anthropic/claude-sonnet-5":             "vlm",
			"google/gemini-3.7-flash":               "vlm",
			"x-ai/grok-4.6":                         "vlm",
			"qwen/qwen3.8-max-0902":                 "vlm",
			"qwen/qwen3.8-flash":                    "vlm",
			"moonshotai/kimi-k3":                    "vlm",
			"minimax/minimax-m3":                    "vlm",
			"minimax/minimax-m3:free":               "vlm",
			"deepseek/deepseek-v4-flash-vision-exp": "vlm",
			"thinkingmachines/inkling:free":         "vlm",
			"liquid/lfm-2.5-embedding-350m:free":    "embed",
			"bytedance-seed/seedream-4.5":           "text2image",
			"bytedance-seed/seedream-5-0-lite":      "text2image",
			"bytedance-seed/seedream-5-0-pro":       "text2image",
			"x-ai/grok-imagine-image-2.0":           "text2image",
			"qwen/qwen-image-3-pro":                 "text2image",
			"openai/gpt-image-2":                    "text2image",
			"alibaba/wan-3.0":                       "text2video",
			"bytedance/seedance-2.0-mini":           "text2video",
			"bytedance/seedance-2.5":                "text2video",
			"black-forest-labs/flux-3-video":        "text2video",
			"runway/gen-4.5":                        "text2video",
			"deepgram/flux-tts:free":                "tts",
			"fish-audio/s2.1-pro":                   "tts",
			"microsoft/mai-voice-2-flash":           "tts",
			"qwen/qwen-audio-3.0-tts-flash":         "tts",
			"mistralai/voxtral-mini-tts-2603":       "tts",
			"openai/whisper-large-v3":               "stt",
			"openai/whisper-large-v3-turbo":         "stt",
			"mistralai/voxtral-small-24b-2507-stt":  "stt",
			"qwen/qwen3-asr-1.7b":                   "stt",
			"deepgram/nova-3":                       "stt",
		}
		if len(modelsByName) != len(expectedTypes) {
			t.Fatalf("unexpected OpenRouter model count: got %d, want %d", len(modelsByName), len(expectedTypes))
		}
		for name, modelType := range expectedTypes {
			model, ok := modelsByName[name]
			if !ok || model.Type != modelType {
				t.Fatalf("unexpected OpenRouter model %q: %+v", name, model)
			}
		}
		paidModel := modelsByName["z-ai/glm-5.3-flash"]
		if !paidModel.Vision || paidModel.FreeAutoSelectPriority != 0 {
			t.Fatalf("paid vision model must not be auto-selected as free: %+v", paidModel)
		}
		freeVLM := modelsByName["openrouter/free"]
		if freeVLM.Type != "vlm" || freeVLM.FreeAutoSelectPriority != 1 {
			t.Fatalf("unexpected free OpenRouter VLM config: %+v", freeVLM)
		}
		if modelsByName["liquid/lfm-2.5-embedding-350m:free"].FreeAutoSelectPriority != 1 {
			t.Fatalf("unexpected free OpenRouter embedding config: %+v", modelsByName["liquid/lfm-2.5-embedding-350m:free"])
		}
		return
	}
	t.Fatal("OpenRouter provider is missing from model catalog")
}

func TestModelCatalogIncludesWanVideoSuppliers(t *testing.T) {
	yamlBytes, err := os.ReadFile("../config/model_catalog.yaml")
	if err != nil {
		t.Fatalf("read model catalog: %v", err)
	}
	catalog, err := loadModelCatalog(yamlBytes)
	if err != nil {
		t.Fatalf("load model catalog: %v", err)
	}

	expected := map[string]map[string]string{
		"Qwen": {
			"wan3.0-video":       "text2video",
			"wan3.0-video-prime": "text2video",
			"wan2.6-t2v":         "text2video",
			"wan2.6-i2v":         "text2video",
			"wan2.6-i2v-flash":   "text2video",
		},
		"SiliconFlow": {
			"Wan-AI/Wan2.2-T2V-A14B": "text2video",
			"Wan-AI/Wan2.2-I2V-A14B": "text2video",
		},
	}

	for _, supplier := range catalog["model_providers"].Suppliers {
		models, ok := expected[supplier.Name]
		if !ok {
			continue
		}
		for _, model := range supplier.Models {
			if expectedType, exists := models[model.Name]; exists {
				if model.Type != expectedType {
					t.Fatalf("unexpected %s model type for %q: %q", supplier.Name, model.Name, model.Type)
				}
				delete(models, model.Name)
			}
		}
		if len(models) == 0 {
			delete(expected, supplier.Name)
		}
	}
	if len(expected) != 0 {
		t.Fatalf("missing Wan video catalog entries: %+v", expected)
	}
}

func TestModelCatalogIncludesCurrentSenseNovaModels(t *testing.T) {
	yamlBytes, err := os.ReadFile("../config/model_catalog.yaml")
	if err != nil {
		t.Fatalf("read model catalog: %v", err)
	}
	catalog, err := loadModelCatalog(yamlBytes)
	if err != nil {
		t.Fatalf("load model catalog: %v", err)
	}

	expectedTypes := map[string]string{
		"SenseChat-5":                  "llm",
		"DeepSeek-R1":                  "llm",
		"DeepSeek-R1-Distill-Qwen-14B": "llm",
		"DeepSeek-R1-Distill-Qwen-32B": "llm",
		"DeepSeek-V3":                  "llm",
		"Llama3-70B":                   "llm",
		"Llama3-8B":                    "llm",
		"Qwen2-72B":                    "llm",
		"Qwen2-7B":                     "llm",
		"Qwen3-235B":                   "llm",
		"Qwen3-32B":                    "llm",
		"SenseChat":                    "llm",
		"SenseChat-128K":               "llm",
		"SenseChat-32K":                "llm",
		"SenseChat-5-Cantonese":        "llm",
		"SenseChat-Character":          "llm",
		"SenseChat-Character-Pro":      "llm",
		"SenseChat-Turbo":              "llm",
		"SenseChat-Vision":             "vlm",
		"SenseNova-V6-5-Pro":           "vlm",
		"SenseNova-V6-5-Turbo":         "vlm",
		"SenseNova-V6-Pro":             "vlm",
		"SenseNova-V6-Reasoner":        "vlm",
		"SenseNova-V6-Turbo":           "vlm",
		"nova-embedding-stable":        "embed",
		"deepseek-v4-flash":            "llm",
		"deepseek-flash":               "llm",
		"kimi-k3":                      "llm",
		"glm-5.2":                      "llm",
		"sensenova-6.8-flash-lite":     "llm",
		"sensenova-u1.5-fast":          "image_editing",
		"sensenova-u1.5-lite":          "image_editing",
	}

	for _, supplier := range catalog["model_providers"].Suppliers {
		if supplier.Name != "SenseNova" {
			continue
		}
		modelsByName := make(map[string]catalogModel, len(supplier.Models))
		for _, model := range supplier.Models {
			modelsByName[model.Name] = model
		}
		if len(modelsByName) != len(expectedTypes) {
			t.Fatalf("unexpected SenseNova model count: got %d, want %d", len(modelsByName), len(expectedTypes))
		}
		for name, modelType := range expectedTypes {
			model, ok := modelsByName[name]
			if !ok || model.Type != modelType {
				t.Fatalf("unexpected SenseNova model %q: %+v", name, model)
			}
		}
		return
	}
	t.Fatal("SenseNova provider is missing from model catalog")
}

func TestReconcileSenseNovaCatalogScope(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:sensenova_catalog_scope?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&orm.DefaultModel{},
		&orm.UserModelProvider{},
		&orm.UserModelProviderGroup{},
		&orm.UserModelProviderGroupModel{},
		&orm.UserSelectedModel{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	now := time.Now().UTC()
	if err := db.Create(&[]orm.DefaultModel{
		{ID: "default-classic", DefaultModelProviderID: "provider", ProviderName: "SenseNova", Name: "SenseChat-5", ModelType: "llm", CreatedAt: now, UpdatedAt: now},
		{ID: "default-token", DefaultModelProviderID: "provider", ProviderName: "SenseNova", Name: "sensenova-6.8-flash-lite", ModelType: "llm", CreatedAt: now, UpdatedAt: now},
		{ID: "default-retired", DefaultModelProviderID: "provider", ProviderName: "SenseNova", Name: "SenseChat-5-1202", ModelType: "llm", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatalf("create default models: %v", err)
	}
	if err := db.Create(&orm.UserModelProvider{
		ID: "user-provider", DefaultModelProviderID: "provider", Name: "SenseNova",
		BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatalf("create user provider: %v", err)
	}
	groups := []orm.UserModelProviderGroup{
		{ID: "classic", UserModelProviderID: "user-provider", BaseURL: "https://api.sensenova.cn/compatible-mode/v1/", BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "token", UserModelProviderID: "user-provider", BaseURL: sensenovaNewPlatformBaseURL, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "custom", UserModelProviderID: "user-provider", BaseURL: "https://example.com/v1/", BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
	}
	if err := db.Create(&groups).Error; err != nil {
		t.Fatalf("create groups: %v", err)
	}
	groupModels := []orm.UserModelProviderGroupModel{
		{ID: "classic-current", UserModelProviderID: "user-provider", UserModelProviderGroupID: "classic", ProviderName: "SenseNova", Name: "SenseChat-5", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "classic-token", UserModelProviderID: "user-provider", UserModelProviderGroupID: "classic", ProviderName: "SenseNova", Name: "sensenova-6.8-flash-lite", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "classic-retired", UserModelProviderID: "user-provider", UserModelProviderGroupID: "classic", ProviderName: "SenseNova", Name: "SenseChat-5-1202", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "token-classic", UserModelProviderID: "user-provider", UserModelProviderGroupID: "token", ProviderName: "SenseNova", Name: "SenseChat-5", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "token-current", UserModelProviderID: "user-provider", UserModelProviderGroupID: "token", ProviderName: "SenseNova", Name: "sensenova-6.8-flash-lite", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
		{ID: "custom-retired", UserModelProviderID: "user-provider", UserModelProviderGroupID: "custom", ProviderName: "SenseNova", Name: "SenseChat-5-1202", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", CreatedAt: now, UpdatedAt: now}},
	}
	if err := db.Create(&groupModels).Error; err != nil {
		t.Fatalf("create group models: %v", err)
	}
	if err := db.Create(&orm.UserSelectedModel{
		UserID: "user", ModelKey: "llm", UserModelProviderGroupModelID: "classic-retired",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create selection: %v", err)
	}

	err = reconcileCatalogScope(db, "provider", "SenseNova", "https://api.sensenova.cn/compatible-mode/v1/", []catalogModel{
		{Name: "SenseChat-5", Type: "llm"},
		{Name: "sensenova-6.8-flash-lite", Type: "llm"},
	})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var remainingGroupModels []orm.UserModelProviderGroupModel
	if err := db.Order("id").Find(&remainingGroupModels).Error; err != nil {
		t.Fatalf("load group models: %v", err)
	}
	gotIDs := make([]string, 0, len(remainingGroupModels))
	for _, model := range remainingGroupModels {
		gotIDs = append(gotIDs, model.ID)
	}
	wantIDs := []string{"classic-current", "custom-retired", "token-current"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("remaining group model IDs = %v, want %v", gotIDs, wantIDs)
	}
	var selectionCount int64
	if err := db.Model(&orm.UserSelectedModel{}).Count(&selectionCount).Error; err != nil || selectionCount != 0 {
		t.Fatalf("selection count = %d, err = %v", selectionCount, err)
	}
	var defaultModelNames []string
	if err := db.Model(&orm.DefaultModel{}).Order("name").Pluck("name", &defaultModelNames).Error; err != nil {
		t.Fatalf("load default models: %v", err)
	}
	wantDefaultNames := []string{"SenseChat-5", "sensenova-6.8-flash-lite"}
	if !reflect.DeepEqual(defaultModelNames, wantDefaultNames) {
		t.Fatalf("default model names = %v, want %v", defaultModelNames, wantDefaultNames)
	}
}

// --- normalizeBaseURL ---

// TestNormalizeBaseURL_AddsTrailingSlash appends slash to plain domain.
func TestNormalizeBaseURL_AddsTrailingSlash(t *testing.T) {
	got := normalizeBaseURL("https://api.openai.com")
	want := "https://api.openai.com/"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestNormalizeBaseURL_HasTrailingSlash keeps it as-is.
func TestNormalizeBaseURL_HasTrailingSlash(t *testing.T) {
	got := normalizeBaseURL("https://api.openai.com/")
	want := "https://api.openai.com/"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestNormalizeBaseURL_EndpointPath skips adding slash for endpoint URLs.
func TestNormalizeBaseURL_EndpointPath(t *testing.T) {
	// "/embeddings", "/rerank", "/embed" in the URL → no trailing slash added.
	got := normalizeBaseURL("https://api.openai.com/v1/embeddings")
	want := "https://api.openai.com/v1/embeddings"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestNormalizeBaseURL_RerankEndpoint skips trailing slash for /rerank paths.
func TestNormalizeBaseURL_RerankEndpoint(t *testing.T) {
	got := normalizeBaseURL("https://api.cohere.com/v1/rerank")
	if !strings.Contains(got, "rerank") || strings.HasSuffix(got, "/") {
		t.Fatalf("got %q, expected no trailing slash on rerank endpoint", got)
	}
}

// TestNormalizeBaseURL_EmbedEndpoint skips trailing slash for /embed paths.
func TestNormalizeBaseURL_EmbedEndpoint(t *testing.T) {
	got := normalizeBaseURL("https://api.example.com/v1/embed")
	if !strings.Contains(got, "embed") || strings.HasSuffix(got, "/") {
		t.Fatalf("got %q, expected no trailing slash on embed endpoint", got)
	}
}

// TestNormalizeBaseURL_Empty returns empty.
func TestNormalizeBaseURL_Empty(t *testing.T) {
	got := normalizeBaseURL("")
	if got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// TestNormalizeBaseURL_WhitespaceOnly returns empty.
func TestNormalizeBaseURL_WhitespaceOnly(t *testing.T) {
	got := normalizeBaseURL("   ")
	if got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// TestNormalizeBaseURL_SubstringMatchWithEmbed blocks trailing slash because "/embed" is a marker.
func TestNormalizeBaseURL_SubstringMatchWithEmbed(t *testing.T) {
	// "/embed" in the URL is detected as an endpoint marker → no trailing slash added.
	got := normalizeBaseURL("https://api.example.com/embedding-service")
	want := "https://api.example.com/embedding-service"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A URL without endpoint markers gets a trailing slash.
	got2 := normalizeBaseURL("https://api.example.com/some-path")
	want2 := "https://api.example.com/some-path/"
	if got2 != want2 {
		t.Fatalf("got %q, want %q", got2, want2)
	}
}

// --- loadModelCatalog ---

// TestLoadModelCatalog_EmptyYAML returns nil catalog when YAML is empty (no sections).
func TestLoadModelCatalog_EmptyYAML(t *testing.T) {
	catalog, err := loadModelCatalog([]byte(``))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if catalog != nil {
		t.Fatalf("expected nil catalog for empty YAML, got %v", catalog)
	}
}

// TestLoadModelCatalog_InvalidYAML returns error.
func TestLoadModelCatalog_InvalidYAML(t *testing.T) {
	_, err := loadModelCatalog([]byte(`: bad yaml`))
	if err == nil {
		t.Fatal("expected error for invalid YAML")
	}
}

// TestLoadModelCatalog_MinimalProvider parses a simple model_providers section.
func TestLoadModelCatalog_MinimalProvider(t *testing.T) {
	yaml := []byte(`
model_providers:
  capabilities: [chat]
  suppliers:
    - name: OpenAI
      base_url: https://api.openai.com/v1
      models:
        - name: gpt-4
          type: llm
          free_auto_select_priority: 1
          free_auto_select_base_urls: [https://free.example.com/v1/]
`)
	catalog, err := loadModelCatalog(yaml)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	section, ok := catalog["model_providers"]
	if !ok {
		t.Fatal("expected model_providers section")
	}
	if len(section.Suppliers) != 1 || section.Suppliers[0].Name != "OpenAI" {
		t.Fatalf("unexpected suppliers: %+v", section.Suppliers)
	}
	if len(section.Suppliers[0].Models) != 1 || section.Suppliers[0].Models[0].Name != "gpt-4" {
		t.Fatalf("unexpected models: %+v", section.Suppliers[0].Models)
	}
	model := section.Suppliers[0].Models[0]
	if model.FreeAutoSelectPriority != 1 ||
		len(model.FreeAutoSelectBaseURLs) != 1 ||
		model.FreeAutoSelectBaseURLs[0] != "https://free.example.com/v1/" {
		t.Fatalf("unexpected free auto-selection metadata: %+v", model)
	}
}

func TestCatalogVisionDefaultsAndRoundTrip(t *testing.T) {
	catalog, err := loadModelCatalog([]byte("model_providers:\n  suppliers:\n    - name: OpenAI\n      models:\n        - {name: visual, type: llm, vision: true}\n        - {name: text, type: llm}\n"))
	if err != nil {
		t.Fatal(err)
	}
	models := catalog["model_providers"].Suppliers[0].Models
	if !models[0].Vision || models[1].Vision {
		t.Fatal("catalog vision not parsed correctly")
	}
	db := setupListProviderTestDB(t)
	provider := orm.DefaultModelProvider{ID: "vision-provider", Name: "vision-provider", Description: "test", BaseURL: "https://example.test/"}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		if err := upsertDefaultModel(db, time.Now(), provider.ID, provider.Name, model); err != nil {
			t.Fatal(err)
		}
		var stored orm.DefaultModel
		if err := db.Take(&stored, "name = ?", model.Name).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Vision != model.Vision {
			t.Fatal("catalog vision not persisted")
		}
	}
}

func TestReconcileCatalogPreservesCustomModelsAndEndpoints(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&orm.DefaultModel{}, &orm.UserModelProvider{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}, &orm.UserSelectedModel{}); err != nil {
		t.Fatal(err)
	}
	create := func(value any) {
		t.Helper()
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	create(&[]orm.DefaultModel{
		{ID: "old", DefaultModelProviderID: "provider", Name: "old", ModelType: "llm"},
		{ID: "new", DefaultModelProviderID: "provider", Name: "new", ModelType: "llm"},
		{ID: "other", DefaultModelProviderID: "other-provider", Name: "old", ModelType: "llm"},
	})
	create(&[]orm.UserModelProvider{
		{ID: "user-provider", DefaultModelProviderID: "provider"},
		{ID: "other-user-provider", DefaultModelProviderID: "other-provider"},
	})
	create(&[]orm.UserModelProviderGroup{
		{ID: "official", UserModelProviderID: "user-provider", BaseURL: "https://api.example.com/v1"},
		{ID: "custom", UserModelProviderID: "user-provider", BaseURL: "https://proxy.example.com/v1/"},
		{ID: "other", UserModelProviderID: "other-user-provider", BaseURL: "https://api.example.com/v1/"},
	})
	create(&[]orm.UserModelProviderGroupModel{
		{ID: "retired", UserModelProviderID: "user-provider", UserModelProviderGroupID: "official", Name: "old", ModelType: "llm", IsDefault: true},
		{ID: "current", UserModelProviderID: "user-provider", UserModelProviderGroupID: "official", Name: "new", ModelType: "llm", IsDefault: true},
		{ID: "manual", UserModelProviderID: "user-provider", UserModelProviderGroupID: "official", Name: "user-model", ModelType: "llm", IsDefault: false},
		{ID: "proxy", UserModelProviderID: "user-provider", UserModelProviderGroupID: "custom", Name: "old", ModelType: "llm", IsDefault: true},
		{ID: "other", UserModelProviderID: "other-user-provider", UserModelProviderGroupID: "other", Name: "old", ModelType: "llm", IsDefault: true},
	})
	create(&[]orm.UserSelectedModel{
		{UserID: "user", ModelKey: "llm", UserModelProviderGroupModelID: "retired"},
		{UserID: "user", ModelKey: "vlm", UserModelProviderGroupModelID: "proxy"},
	})
	// An empty/omitted list must never erase the provider's models.
	if err := reconcileCatalogScope(db, "provider", "Example", "https://api.example.com/v1/", nil); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&orm.DefaultModel{}).Count(&count).Error; err != nil || count != 3 {
		t.Fatalf("empty catalog removed defaults: %d, %v", count, err)
	}
	for i := 0; i < 2; i++ {
		if err := reconcileCatalogScope(db, "provider", "Example", "https://api.example.com/v1/", []catalogModel{{Name: "new", Type: "llm"}}); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	if err := db.Unscoped().Model(&orm.UserModelProviderGroupModel{}).Order("id").Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if want := []string{"current", "manual", "other", "proxy"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("group models = %v, want %v", ids, want)
	}
	if err := db.Model(&orm.UserSelectedModel{}).Pluck("user_model_provider_group_model_id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{"proxy"}) {
		t.Fatalf("selections = %v", ids)
	}
	if err := db.Unscoped().Model(&orm.DefaultModel{}).Order("id").Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{"new", "other"}) {
		t.Fatalf("defaults = %v", ids)
	}
}

func TestServiceProfileSeedPreservesSavedURLs(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&orm.DefaultModelProvider{}, &orm.DefaultModel{}, &orm.UserModelProvider{}, &orm.UserModelProviderGroup{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.UserModelProvider{ID: "nova", DefaultModelProviderID: "catalog-nova", BaseURL: "https://token.sensenova.cn/v1/chat/completions"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.DefaultModelProvider{ID: "catalog-nova", Name: "SenseNova"}).Error; err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/catalog.yaml"
	if err := os.WriteFile(path, []byte("model_providers:\n  suppliers:\n    - name: SenseNova\n      description: {zh-CN: '旧服务', en-US: 'Legacy service'}\n      base_url: https://api.sensenova.cn/compatible-mode/v1/\n      models: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	urls := []string{"https://token.sensenova.cn/v1/chat/completions/", "https://token.sensenova.cn/v1/chat/completions", "https://proxy.example/v2/", "https://api.sensenova.cn/compatible-mode/v1/"}
	for _, u := range urls {
		if err := db.Create(&orm.UserModelProviderGroup{ID: u, UserModelProviderID: "nova", BaseURL: u}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := SeedModelCatalog(t.Context(), db, path); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range urls {
		var row orm.UserModelProviderGroup
		if err := db.Where("id = ?", u).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		want := u
		if row.BaseURL != want {
			t.Fatalf("URL = %q, want %q", row.BaseURL, want)
		}
	}
}

func TestCatalogSeedPreservesDeletedModelTombstone(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&orm.DefaultModelProvider{}, &orm.DefaultModel{}, &orm.UserModelProvider{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	catalog := orm.DefaultModelProvider{ID: "catalog", Name: "OpenAI", BaseURL: "https://api.openai.com/v1/"}
	provider := orm.UserModelProvider{ID: "provider", DefaultModelProviderID: catalog.ID, Name: catalog.Name, BaseURL: catalog.BaseURL, Category: "model", BaseModel: orm.BaseModel{CreateUserID: "user"}}
	group := orm.UserModelProviderGroup{ID: "group", UserModelProviderID: provider.ID, Name: "connection", BaseURL: catalog.BaseURL, BaseModel: orm.BaseModel{CreateUserID: "user"}}
	for _, row := range []any{&catalog, &provider, &group} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	models := []orm.UserModelProviderGroupModel{
		{ID: "keep", UserModelProviderID: provider.ID, UserModelProviderGroupID: group.ID, ProviderName: catalog.Name, Name: "keep", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user"}},
		{ID: "deleted", UserModelProviderID: provider.ID, UserModelProviderGroupID: group.ID, ProviderName: catalog.Name, Name: "deleted", ModelType: "llm", IsDefault: true, BaseModel: orm.BaseModel{CreateUserID: "user", DeletedAt: &now}},
	}
	if err := db.Create(&models).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := upsertDefaultModel(db, now, catalog.ID, catalog.Name, catalogModel{Name: "deleted", Type: "llm"}); err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	if err := db.Model(&orm.UserModelProviderGroupModel{}).Where("user_model_provider_group_id = ? AND name = ?", group.ID, "deleted").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("deleted catalog model resurrected: %d %v", count, err)
	}
	var deleted orm.UserModelProviderGroupModel
	db.First(&deleted, "id = ?", "deleted")
	if deleted.DeletedAt == nil {
		t.Fatal("catalog seed cleared user tombstone")
	}
}

// TestOpenAICatalogExcludesRetiredModels guards against seeding OpenAI model
// ids that OpenAI has retired or scheduled for shutdown (issue #1131).
func TestOpenAICatalogExcludesRetiredModels(t *testing.T) {
	data, err := os.ReadFile("../config/model_catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := loadModelCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := LoadContextWindows("../config/model_context_windows.yaml"); err != nil {
		t.Fatal(err)
	}
	for _, supplier := range catalog["model_providers"].Suppliers {
		if supplier.Name != "OpenAI" {
			continue
		}
		models := make(map[string]catalogModel, len(supplier.Models))
		for _, model := range supplier.Models {
			if model.Name == "" {
				continue
			}
			models[model.Name] = model
		}
		// Retired on 2026-12-11: these ids now return 404 from the OpenAI API.
		for _, name := range []string{"gpt-5", "gpt-5-mini", "gpt-5-nano", "gpt-5-pro", "o3"} {
			if _, ok := models[name]; ok {
				t.Errorf("retired OpenAI model %q must not be seeded", name)
			}
		}
		// Deprecated with shutdown dates 2027-01-14 (chat) and 2027-02-26 (stt).
		for _, name := range []string{"gpt-4.1", "gpt-4.1-mini", "gpt-4o-mini", "gpt-4o-mini-transcribe", "gpt-4o-transcribe", "whisper-1"} {
			if _, ok := models[name]; ok {
				t.Errorf("deprecated OpenAI model %q must not be seeded", name)
			}
		}
		replacements := map[string]string{
			"gpt-6-astra":    "llm",
			"gpt-6-luna":     "vlm",
			"gpt-5.6-luna":   "llm",
			"gpt-5.5":        "vlm",
			"gpt-transcribe": "stt",
		}
		for name, wantType := range replacements {
			model, ok := models[name]
			if !ok {
				t.Errorf("OpenAI catalog must offer replacement %q", name)
				continue
			}
			if model.Type != wantType {
				t.Errorf("replacement %q type = %q, want %q", name, model.Type, wantType)
			}
			if wantType == "llm" || wantType == "vlm" {
				if got, found := lookupMaxInputTokens(name, wantType); !found || got == "" {
					t.Errorf("replacement %q must resolve a context window, got %q (found %v)", name, got, found)
				}
			}
		}
		// The opencode allowlist must stay in sync with the catalog chat models.
		spec, ok := openCodeProviders["openai"]
		if !ok {
			t.Fatal("openai opencode spec missing")
		}
		for name, model := range models {
			if model.Type == "llm" || model.Type == "vlm" {
				if _, ok := spec.models[strings.ToLower(name)]; !ok {
					t.Errorf("catalog model %q missing from opencode allowlist", name)
				}
			}
		}
		for name := range spec.models {
			if _, ok := models[name]; !ok {
				t.Errorf("opencode allowlist model %q missing from catalog", name)
			}
		}
		return
	}
	t.Fatal("OpenAI supplier missing from catalog")
}

func TestGLMCatalogUsesSupportedAPIModels(t *testing.T) {
	data, err := os.ReadFile("../config/model_catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := loadModelCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := LoadContextWindows("../config/model_context_windows.yaml"); err != nil {
		t.Fatal(err)
	}
	for _, supplier := range catalog["model_providers"].Suppliers {
		if supplier.Name != "GLM" {
			continue
		}
		models := map[string]catalogModel{}
		for _, model := range supplier.Models {
			models[model.Name] = model
		}
		for _, name := range []string{"glm-5.3-flash", "glm-5.3-flashx", "glm-5.3-flashx-legal"} {
			if model := models[name]; model.Type != "llm" || !model.Vision {
				t.Fatalf("%s must preserve chat and vision capabilities: %+v", name, model)
			}
			if got, ok := lookupMaxInputTokens(name, "llm"); !ok || got != "1M" {
				t.Fatalf("%s context = %s, found=%v", name, got, ok)
			}
		}
		for name, kind := range map[string]string{
			"cogview-4-250304": "text2image", "GLM-Image": "text2image", "GLM-TTS": "tts",
			"GLM-ASR-2512": "stt", "cogvideox-3": "text2video", "cogvideox-flash": "text2video",
			"viduq1-text": "text2video", "viduq1-image": "text2video", "viduq1-start-end": "text2video",
			"vidu2-image": "text2video", "vidu2-start-end": "text2video", "vidu2-reference": "text2video",
		} {
			if models[name].Type != kind {
				t.Fatalf("%s must be %s", name, kind)
			}
		}
		for _, name := range []string{"GLM-4-Voice", "GLM-TTS-Clone", "GLM-Realtime", "GLM-OCR"} {
			if _, ok := models[name]; ok {
				t.Fatalf("%s requires a separate protocol, not a standard model role", name)
			}
		}
		return
	}
	t.Fatal("GLM supplier missing")
}
