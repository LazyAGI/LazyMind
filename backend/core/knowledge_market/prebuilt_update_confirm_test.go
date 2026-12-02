package knowledge_market

import (
	"encoding/json"
	"net/http"
	"testing"

	"lazymind/core/common/orm"
)

func TestMarketUpdateConfirmsThePreviewedManifests(t *testing.T) {
	oldDoc := previewDocument("note", "v1", 100)
	old, oldManifest := previewRelease(t, "v1", []prebuiltDocument{oldDoc})
	updated := previewDocument("note", "v2", 120)
	updated.Title = "Quarterly reading notice"
	shown, shownManifest := previewRelease(t, "v2", []prebuiltDocument{updated})
	replaced, _ := previewRelease(t, "v2", []prebuiltDocument{previewDocument("note", "replacement", 130)})
	db, router := previewMarket(t, old)
	router.HandleFunc("/knowledge-market/items/{market_item_id}:update", MarketUpdate).Methods(http.MethodPost)
	files := map[string]json.RawMessage{
		"/latest.json":         previewJSON(t, shown),
		"/" + old.ManifestPath: oldManifest, "/" + shown.ManifestPath: shownManifest,
	}
	interceptPreviewRequests(t, files)
	detail := mustData(t, performGetWithUser(t, router, previewRoute, previewUserID))
	previewDigest, _ := detail["preview_digest"].(string)
	titles, _ := detail["document_titles"].(map[string]any)
	if len(previewDigest) != 64 || titles[updated.ID] != updated.Title {
		t.Errorf("the preview did not identify its exact download and readable titles: %+v", detail)
	}
	if previewDigest == "" {
		previewDigest = previewHash("not-the-previewed-manifest")
	}
	url := "/knowledge-market/items/" + previewItemID + ":update?preview_digest=" + previewDigest
	for _, invalid := range []string{"%", "", previewDigest + "&preview_digest=" + previewDigest} {
		response := performPost(t, router, "/knowledge-market/items/"+previewItemID+":update?preview_digest="+invalid, previewUserID)
		if response.Code != http.StatusBadRequest {
			t.Errorf("a malformed digest must not fall back to an unconfirmed update: HTTP %d %s", response.Code, response.Body.String())
		}
	}
	files["/latest.json"] = previewJSON(t, replaced)
	response := performPost(t, router, url, previewUserID)
	type errorResponse struct {
		Data map[string]any `json:"data"`
	}
	var reply errorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil || response.Code != http.StatusConflict ||
		reply.Data["reason"] != "KNOWLEDGE_MARKET_UPDATE_PREVIEW_STALE" {
		t.Errorf("a same-version manifest replacement must require a new preview: HTTP %d %s", response.Code, response.Body.String())
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("the stale confirmation must not enqueue any job: %d (%v)", count, err)
	}
	files["/latest.json"] = previewJSON(t, old)
	noUpdate := mustData(t, performGetWithUser(t, router, previewRoute, previewUserID))
	if noUpdate["has_update"] != false || noUpdate["preview_digest"] != "" {
		t.Fatalf("an unchanged release must not return an actionable confirmation: %+v", noUpdate)
	}
	response = performPost(t, router, "/knowledge-market/items/"+previewItemID+":update?preview_digest="+previewHash("unused"), previewUserID)
	if response.Code != http.StatusConflict {
		t.Fatalf("an unchanged release must reject a confirmed update: HTTP %d %s", response.Code, response.Body.String())
	}
	invalidMetadata := oldDoc
	invalidMetadata.Title = "Cannot rename a document while reusing the exact same object"
	invalid, invalidManifest := previewRelease(t, "v3", []prebuiltDocument{invalidMetadata})
	files["/latest.json"] = previewJSON(t, invalid)
	files["/"+invalid.ManifestPath] = invalidManifest
	response = performGetWithUser(t, router, previewRoute, previewUserID)
	if response.Code != http.StatusBadGateway {
		t.Fatalf("an unapplicable release must fail the preview: HTTP %d %s", response.Code, response.Body.String())
	}
	files["/latest.json"] = previewJSON(t, shown)
	transport := http.DefaultTransport
	changeInstalledDataset := true
	http.DefaultTransport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/latest.json" && changeInstalledDataset {
			changeInstalledDataset = false
			err := db.Model(&orm.KnowledgeMarketInstall{}).Where("market_item_id = ?", previewItemID).
				UpdateColumn("dataset_id", "replaced-library").Error
			if err != nil {
				return nil, err
			}
		}
		return transport.RoundTrip(request)
	})
	response = performPost(t, router, url, previewUserID)
	var installChangedReply errorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &installChangedReply); err != nil || response.Code != http.StatusConflict ||
		installChangedReply.Data["reason"] != "KNOWLEDGE_MARKET_UPDATE_PREVIEW_STALE" {
		t.Fatalf("installation changes before enqueue must invalidate the preview: HTTP %d %s", response.Code, response.Body.String())
	}
	if err := db.Model(&orm.AsyncJob{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("rejected previews must leave the queue empty: %d (%v)", count, err)
	}
	if err := db.Model(&orm.KnowledgeMarketInstall{}).Where("market_item_id = ?", previewItemID).
		UpdateColumn("dataset_id", previewDatasetID).Error; err != nil {
		t.Fatal(err)
	}
	response = performPost(t, router, url, previewUserID)
	if response.Code != http.StatusOK {
		t.Fatalf("the matching preview must enqueue: HTTP %d %s", response.Code, response.Body.String())
	}
	var job orm.AsyncJob
	if err := db.Take(&job, "job_type = ?", updateJobType).Error; err != nil {
		t.Fatal(err)
	}
	payload, err := decodeUpdatePayload(job.PayloadJSON)
	if err != nil || payload.PrebuiltTarget == nil || payload.PrebuiltTarget.ManifestSHA256 != shown.ManifestSHA256 ||
		payload.PrebuiltFrom == nil || payload.PrebuiltFrom.ManifestSHA256 != old.ManifestSHA256 {
		t.Fatalf("job must retain the previewed manifests: %+v (%v)", payload, err)
	}
}
