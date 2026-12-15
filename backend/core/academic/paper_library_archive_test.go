package academic

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/paperlibrary"
)

func TestLibraryReadCanSkipOnlyImmutableArchive(t *testing.T) {
	db := paperLibraryTestDB(t)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.PaperLibrary{DatasetID: "papers", DataJSON: json.RawMessage(`{"old":"archive"}`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.PaperLibraryLegacyState{}).Where("dataset_id=?", "papers").Update("migrated_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	reads := 0
	if err := db.Callback().Query().After("gorm:query").Register("test:count_archive_reads", func(q *gorm.DB) {
		if q.Statement.Table == "paper_libraries" {
			reads++
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, processing := range []string{"true", "false"} {
		var baseline map[string]json.RawMessage
		for _, option := range []string{"", "&include_archive=true", "&include_archive=false"} {
			reads = 0
			w := libraryRequest(t, http.MethodGet, "/library?include_processing="+processing+option, "papers", "owner", nil)
			var response struct{ Data map[string]json.RawMessage }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
				t.Fatal(w.Code, w.Body.String())
			}
			legacy := response.Data["legacy"]
			if option == "&include_archive=false" {
				if reads != 0 || legacy != nil {
					t.Fatalf("archive unexpectedly read or returned: %d %s", reads, legacy)
				}
			} else if reads != 1 || string(legacy) != `{"old":"archive"}` {
				t.Fatalf("archive missing: %d %s", reads, legacy)
			}
			delete(response.Data, "legacy")
			if baseline == nil {
				baseline = response.Data
			} else if !reflect.DeepEqual(baseline, response.Data) {
				t.Fatalf("live data changed with %s", option)
			}
		}
	}
}

func TestLibraryReaderRestrictsTheSnapshotToLinkedPapers(t *testing.T) {
	db := paperLibraryTestDB(t)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.Document{ID: "doc-2", DatasetID: "papers", DisplayName: "paper.pdf", DocumentType: "PDF"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.PaperLibraryAttachment{DatasetID: "papers", ID: "a1", PaperID: "two", DocumentID: "doc-2", Name: "paper.pdf", Kind: "pdf"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"", "%20", "doc-2&document_id=doc-1", "%00"} {
		w := libraryRequest(t, http.MethodGet, "/library?document_id="+option, "papers", "owner", nil)
		if w.Code != 400 {
			t.Fatalf("invalid document scope %q returned %d", option, w.Code)
		}
	}
	for document, count := range map[string]int{"doc-2": 1, "missing": 0} {
		w := libraryRequest(t, http.MethodGet, "/library?document_id="+document, "papers", "owner", nil)
		var response struct {
			Data struct {
				Papers  []filingPaper
				Folders []json.RawMessage
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Data.Papers == nil || len(response.Data.Papers) != count || len(response.Data.Folders) != 0 || (count == 1 && response.Data.Papers[0].ID != "two") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestPaperLibrarySummaryRequiresAnExplicitListRead(t *testing.T) {
	db := paperLibraryTestDB(t)
	seed := strings.Replace(filingSnapshot, `"title":"One"`, `"title":"One","abstract":"research abstract"`, 1)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(seed)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"summary_only=true", "include_archive=true&summary_only=true",
		"include_archive=false&summary_only=true&document_id=doc", "include_archive=false&summary_only=true&include_processing=false",
		"include_archive=false&summary_only=true&summary_only=false", "include_archive=false&summary_only=typo"} {
		if w := libraryRequest(t, http.MethodGet, "/library?"+query, "papers", "owner", nil); w.Code != http.StatusBadRequest {
			t.Fatalf("unsafe summary request %s returned %d", query, w.Code)
		}
	}
	tags := map[bool]string{}
	for _, option := range []string{"", "&summary_only=true", "&summary_only=false"} {
		w := libraryRequest(t, http.MethodGet, "/library?include_archive=false"+option, "papers", "owner", nil)
		want := option == "&summary_only=true"
		var v struct {
			SummaryOnly bool `json:"summary_only"`
			PaperCount  int  `json:"paper_count"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.PaperCount != 3 || v.SummaryOnly != want ||
			strings.Contains(w.Body.String(), "research abstract") == want {
			t.Fatalf("invalid projection %s: %d %s", option, w.Code, w.Body.String())
		}
		tag := w.Header().Get("ETag")
		if tag == "" || tags[!want] == tag || (tags[want] != "" && tags[want] != tag) {
			t.Fatalf("inconsistent projection validators %s %v", tag, tags)
		}
		tags[want] = tag
	}
}
