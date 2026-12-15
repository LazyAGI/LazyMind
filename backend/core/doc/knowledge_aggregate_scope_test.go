package doc

import (
	"errors"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func TestAggregateMetadataCoreScope(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	installOriginalSourceTransport(t)
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "allowed", "kb-1", "general_algo", "owner", now)
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "private", "kb-2", "general_algo", "other", now)
	// A Core identifier can also be a different document's external ID.
	docs := []orm.Document{
		{ID: "picked", DatasetID: "allowed", LazyllmDocID: "ext-picked", DisplayName: "Target", DocumentType: "PDF", Tags: mustJSON([]string{"public"})},
		{ID: "second", DatasetID: "allowed", DisplayName: "Second", DocumentType: "PDF", Tags: mustJSON([]string{"second"})},
		{ID: "excluded", DatasetID: "allowed", LazyllmDocID: "second", DisplayName: "Excluded", DocumentType: "PDF", Tags: mustJSON([]string{"excluded"})},
		{ID: "secret", DatasetID: "private", LazyllmDocID: "picked", DisplayName: "Secret", DocumentType: "PDF", Tags: mustJSON([]string{"secret"})},
	}
	if err := db.Create(&docs).Error; err != nil {
		t.Fatal(err)
	}
	size := 123
	if err := db.Create(&readonlyorm.LazyLLMDocRow{DocID: "ext-picked", Filename: "Target.pdf", UploadStatus: "SUCCESS", SizeBytes: &size}).Error; err != nil {
		t.Fatal(err)
	}
	aggregate := func(req AggregateDocumentsRequest, limit int) (AggregateDocumentsResponse, error) {
		req.GroupBy = []string{"tag"}
		return AggregateMetadata(t.Context(), db.DB, db.DB, DatasetCatalogCaller{UserID: "owner"}, req, AggregateBudget{MaxDocuments: limit})
	}
	if _, err := aggregate(AggregateDocumentsRequest{DatasetIDs: []string{"allowed", "private"}}, 10); err == nil {
		t.Fatal("private dataset unexpectedly readable")
	}
	t.Run("catalog-normalized dataset and filtered name", func(t *testing.T) {
		got, err := aggregate(AggregateDocumentsRequest{DatasetIDs: []string{" allowed "}, Name: "Target", Match: "exact"}, 1)
		if err != nil || got.TotalCount != 1 || got.TotalSize != 123 || len(got.Groups) != 1 || got.Groups[0].Key["tag"] != "public" {
			t.Fatalf("expected only the catalog-authorized target: %+v %v", got, err)
		}
	})
	for _, tt := range []struct {
		id, tag string
		size    int64
	}{{"picked", "public", 123}, {"second", "second", 0}} {
		t.Run(tt.id, func(t *testing.T) {
			got, err := aggregate(AggregateDocumentsRequest{DatasetIDs: []string{"allowed"}, ResourceIDs: []string{tt.id}}, 10)
			if err != nil || got.TotalCount != 1 || got.TotalSize != tt.size || len(got.Groups) != 1 || got.Groups[0].Key["tag"] != tt.tag {
				t.Fatalf("scope changed while enriching Core documents: %+v %v", got, err)
			}
		})
	}
	_, err := aggregate(AggregateDocumentsRequest{DatasetIDs: []string{"allowed"}}, 2)
	var failure *ResourceError
	if !errors.As(err, &failure) || failure.Code != "QUERY_TOO_LARGE" {
		t.Fatalf("expected aggregate budget guard, got %v", err)
	}
}
