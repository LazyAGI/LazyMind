package modelprovider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/gorilla/mux"
	"gorm.io/gorm"

	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func setupSelectedProviderTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dbName := "selected_provider_" + strings.ReplaceAll(t.Name(), "/", "_")
	db, err := gorm.Open(sqlite.Open("file:"+dbName+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&orm.DefaultModelProvider{},
		&orm.UserModelProvider{},
		&orm.UserModelProviderGroup{},
		&orm.UserSelectedProvider{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store.Init(db, nil, nil)
	return db
}

func seedProviderGroup(t *testing.T, db *gorm.DB, userID, providerID, groupID, name, category string) {
	t.Helper()

	now := time.Now()
	provider := orm.UserModelProvider{
		ID:       providerID,
		Name:     name,
		Category: category,
		BaseModel: orm.BaseModel{
			CreateUserID: userID,
			CreatedAt:    now,
			UpdatedAt:    now,
		},
	}
	group := orm.UserModelProviderGroup{
		ID:                  groupID,
		UserModelProviderID: providerID,
		Name:                name,
		BaseURL:             "https://example.test/" + category,
		APIKey:              "secret",
		IsVerified:          true,
		BaseModel: orm.BaseModel{
			CreateUserID: userID,
			CreatedAt:    now,
			UpdatedAt:    now,
		},
	}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if err := db.Create(&group).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
}

func performSetSelectedProvider(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/api/core/model_providers/selected_providers", strings.NewReader(body))
	req.Header.Set("X-User-Id", "user-1")
	req.Header.Set("X-User-Name", "User 1")
	rec := httptest.NewRecorder()
	SetSelectedProvider(rec, req)
	return rec
}

func TestSetSelectedProviderUsesSelectionsShape(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	seedProviderGroup(t, db, "user-1", "provider-ocr", "group-ocr", "MinerU", "ocr")
	seedProviderGroup(t, db, "user-1", "provider-search", "group-search", "Bing", "search")

	rec := performSetSelectedProvider(`{"selections":[{"category":"ocr","group_id":"group-ocr"},{"category":"search","group_id":"group-search"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var rows []orm.UserSelectedProvider
	if err := db.Order("category ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query selections: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 selections, got %d", len(rows))
	}
	if rows[0].Category != "ocr" || rows[0].UserModelProviderGroupID != "group-ocr" {
		t.Fatalf("unexpected ocr row: %#v", rows[0])
	}
	if rows[1].Category != "search" || rows[1].UserModelProviderGroupID != "group-search" {
		t.Fatalf("unexpected search row: %#v", rows[1])
	}
}

func TestSetSelectedProviderClearsCategoryWithEmptyGroupID(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	seedProviderGroup(t, db, "user-1", "provider-ocr", "group-ocr", "MinerU", "ocr")

	rec := performSetSelectedProvider(`{"selections":[{"category":"ocr","group_id":"group-ocr"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected initial status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = performSetSelectedProvider(`{"selections":[{"category":"ocr","group_id":""}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected clear status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var count int64
	if err := db.Model(&orm.UserSelectedProvider{}).Where("user_id = ? AND category = ?", "user-1", "ocr").Count(&count).Error; err != nil {
		t.Fatalf("count selections: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected selection to be cleared, got %d rows", count)
	}
}

func TestSetSelectedProviderRejectsLegacyGroupIDOnlyShape(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	seedProviderGroup(t, db, "user-1", "provider-ocr", "group-ocr", "MinerU", "ocr")

	rec := performSetSelectedProvider(`{"group_id":"group-ocr"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSetSelectedProviderRejectsDefaultBaseURLWithoutAPIKey(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	now := time.Now()
	if err := db.Create(&orm.DefaultModelProvider{
		ID:          "default-search",
		Name:        "Search",
		Description: "Search",
		BaseURL:     "https://api.search.test",
		Category:    "search",
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("create default provider: %v", err)
	}
	if err := db.Create(&orm.UserModelProvider{
		ID:                     "provider-search",
		DefaultModelProviderID: "default-search",
		Name:                   "Search",
		Category:               "search",
		BaseModel:              orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if err := db.Create(&orm.UserModelProviderGroup{
		ID:                  "group-search",
		UserModelProviderID: "provider-search",
		Name:                "Search",
		BaseURL:             "https://api.search.test",
		APIKey:              "",
		IsVerified:          true,
		BaseModel:           orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}

	rec := performSetSelectedProvider(`{"selections":[{"category":"search","group_id":"group-search"}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSetSelectedProviderAcceptsBuiltInKeylessTranslation(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	now := time.Now()
	if err := db.Create(&orm.DefaultModelProvider{
		ID: "default-google-web", Name: "Google Translate Web", Description: "Keyless translation",
		BaseURL: "https://translate.googleapis.com/", Category: "translation", Capabilities: "keyless_translation",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.UserModelProvider{
		ID: "provider-google-web", DefaultModelProviderID: "default-google-web", Name: "Google Translate Web",
		Category: "translation", Capabilities: "keyless_translation",
		BaseModel: orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.UserModelProviderGroup{
		ID: "group-google-web", UserModelProviderID: "provider-google-web", Name: "Google Translate Web",
		BaseURL: "https://translate.googleapis.com/", APIKey: "", IsVerified: true,
		BaseModel: orm.BaseModel{CreateUserID: "user-1", CreatedAt: now, UpdatedAt: now},
	}).Error; err != nil {
		t.Fatal(err)
	}
	rec := performSetSelectedProvider(`{"selections":[{"category":"translation","group_id":"group-google-web"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected keyless translation selection, got %d: %s", rec.Code, rec.Body.String())
	}
	selected, err := loadSelectedProviders(t.Context(), db, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].ProviderName != "Google Translate Web" {
		t.Fatalf("selection = %#v", selected)
	}
	var provider orm.UserModelProvider
	if err := db.Where("id = ?", "provider-google-web").Take(&provider).Error; err != nil {
		t.Fatal(err)
	}
	items := buildListItems(t.Context(), db, []orm.UserModelProvider{provider}, "zh-CN")
	if len(items) != 1 || !items[0].IsConfigured {
		t.Fatalf("keyless translation card should show configured: %#v", items)
	}
}

func TestLoadSelectedProvidersSkipsUnverifiedGroups(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	seedProviderGroup(t, db, "user-1", "provider-search", "group-search", "Bing", "search")
	if err := db.Model(&orm.UserModelProviderGroup{}).
		Where("id = ?", "group-search").
		Update("is_verified", false).Error; err != nil {
		t.Fatalf("mark group unverified: %v", err)
	}
	now := time.Now()
	if err := db.Create(&orm.UserSelectedProvider{
		UserID:                   "user-1",
		UserName:                 "User 1",
		Category:                 "search",
		UserModelProviderGroupID: "group-search",
		CreatedAt:                now,
		UpdatedAt:                now,
	}).Error; err != nil {
		t.Fatalf("create selected provider: %v", err)
	}

	out, err := loadSelectedProviders(t.Context(), db, "user-1")
	if err != nil {
		t.Fatalf("loadSelectedProviders: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("expected unverified selected provider to be hidden, got %#v", out)
	}
}

func TestLoadSelectedProvidersSkipsCrossUserGroups(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	seedProviderGroup(t, db, "admin", "provider-search", "group-search", "Tavily", "search")

	now := time.Now()
	if err := db.Create(&orm.UserSelectedProvider{
		UserID:                   "user-1",
		UserName:                 "User 1",
		Category:                 "search",
		UserModelProviderGroupID: "group-search",
		CreatedAt:                now,
		UpdatedAt:                now,
	}).Error; err != nil {
		t.Fatalf("create selected provider: %v", err)
	}

	out, err := loadSelectedProviders(t.Context(), db, "user-1")
	if err != nil {
		t.Fatalf("loadSelectedProviders: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("expected cross-user selected provider to be hidden, got %#v", out)
	}
}

func TestOCRProvidersAreMutuallyExclusive(t *testing.T) {
	db := setupSelectedProviderTestDB(t)
	seedProviderGroup(t, db, "user-1", "provider-mineru", "group-mineru", "MinerU", "ocr")
	seedProviderGroup(t, db, "user-1", "provider-paddle", "group-paddle", "PaddleOCR", "ocr")
	for _, group := range []string{"group-mineru", "group-paddle", "group-mineru"} {
		rec := performSetSelectedProvider(`{"selections":[{"category":"ocr","group_id":"` + group + `"}]}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("select: %d %s", rec.Code, rec.Body.String())
		}
		var rows []orm.UserSelectedProvider
		if err := db.Where("user_id = ? AND category = ?", "user-1", "ocr").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].UserModelProviderGroupID != group {
			t.Fatalf("expected only %s, got %#v", group, rows)
		}
	}
}

func TestFirstConfiguredOCRBecomesDefault(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		existing, selected, addKey bool
	}{
		{"first verified service", false, false, false},
		{"first key on an existing empty connection", false, false, true},
		{"keep chosen default", true, true, false},
		{"multiple without default", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupSelectedProviderTestDB(t)
			t.Setenv("LAZYMIND_MODEL_PROVIDER_SECRET_KEY", "ocr-selection-test")
			t.Cleanup(func() { store.Init(nil, nil, nil) })
			if tc.existing {
				seedProviderGroup(t, db, "user-1", "paddle", "existing", "PaddleOCR", "ocr")
			}
			if tc.selected {
				if rec := performSetSelectedProvider(`{"selections":[{"category":"ocr","group_id":"existing"}]}`); rec.Code != http.StatusOK {
					t.Fatal(rec.Body.String())
				}
			}
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"code":0,"data":{}}`)) }))
			defer endpoint.Close()
			parent := orm.UserModelProvider{ID: "mineru", Name: "MinerU", Category: "ocr", BaseURL: endpoint.URL, BaseModel: orm.BaseModel{CreateUserID: "user-1"}}
			if err := db.Create(&parent).Error; err != nil {
				t.Fatal(err)
			}
			payload := map[string]any{"name": "MinerU", "base_url": endpoint.URL}
			if !tc.addKey {
				payload["api_key"], payload["verify"] = "fixture", true
			}
			body, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/groups", strings.NewReader(string(body)))
			req.Header.Set("X-User-Id", "user-1")
			rec := httptest.NewRecorder()
			CreateGroup(rec, mux.SetURLVars(req, map[string]string{"model_provider_id": parent.ID}))
			if rec.Code != http.StatusOK {
				t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
			}
			if tc.addKey {
				var group orm.UserModelProviderGroup
				if err := db.Take(&group, "user_model_provider_id = ?", parent.ID).Error; err != nil {
					t.Fatal(err)
				}
				add := httptest.NewRequest(http.MethodPost, "/keys", strings.NewReader(`{"api_key":"fixture"}`))
				add.Header.Set("X-User-Id", "user-1")
				response := httptest.NewRecorder()
				AddKey(response, mux.SetURLVars(add, map[string]string{"model_provider_id": parent.ID, "group_id": group.ID}))
				if response.Code != http.StatusOK {
					t.Fatalf("add: %d %s", response.Code, response.Body.String())
				}
			}
			selected, err := loadSelectedProviders(t.Context(), db, "user-1")
			if err != nil {
				t.Fatal(err)
			}
			if tc.existing && !tc.selected {
				if len(selected) != 0 {
					t.Fatalf("unexpected default: %+v", selected)
				}
			} else if len(selected) != 1 || (tc.selected && selected[0].GroupID != "existing") || (!tc.selected && selected[0].ProviderName != "MinerU") {
				t.Fatalf("wrong default after configuration: %+v", selected)
			}
		})
	}
}
