package doc

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

func TestLibraryPageHydratesOnlyCurrentDocuments(t *testing.T) {
	db := newDocumentTestDB(t)
	const n = 10000
	const pageSize = 20
	now := time.Now().UTC().Truncate(time.Second)
	docs := make([]orm.Document, 0, n+3)
	for i := 0; i < n+3; i++ {
		doc := orm.Document{ID: fmt.Sprintf("doc%05d", i), DatasetID: "large", DisplayName: fmt.Sprintf("Paper %d", i), DocumentType: "PDF", Ext: []byte(`{"original_filename":"` + strings.Repeat("x", 300) + `.pdf"}`)}
		doc.UpdatedAt = now
		docs = append(docs, doc)
	}
	docs[n].PID = "folder"
	docs[n+1].DatasetID = "other"
	docs[n+2].DeletedAt = &now
	if err := db.CreateInBatches(docs, 100).Error; err != nil {
		t.Fatal(err)
	}
	loaded := 0
	if err := db.Callback().Query().After("gorm:query").Register("observe_page", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]orm.Document); ok {
			loaded += int(tx.RowsAffected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	rows, total, err := loadDatasetDocuments(t.Context(), "large", "", "", true, pageSize, 5000)
	t.Logf("docs=%d page=%d hydrated=%d elapsed=%v", n, len(rows), loaded, time.Since(start))
	if err != nil || total != n || len(rows) != pageSize || loaded > pageSize {
		t.Fatalf("total=%d loaded=%d err=%v", total, loaded, err)
	}
	for i, row := range rows {
		if row.DocID != docs[5000+i].ID {
			t.Fatalf("tie order %d: %s", i, row.DocID)
		}
	}
	rows, total, err = loadDatasetDocuments(t.Context(), "large", "", "", true, pageSize, n)
	if err != nil || len(rows) != 0 || total != n {
		t.Fatalf("past end: %d %d %v", len(rows), total, err)
	}
}

func TestLibraryPathsBatchAncestorsAndRejectCycles(t *testing.T) {
	db := newDocumentTestDB(t)
	docs := []orm.Document{{ID: "root", DatasetID: "a", DisplayName: "Lab"}}
	var rows []mergedDocRow
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("dir%d", i)
		docs = append(docs, orm.Document{ID: id, DatasetID: "a", PID: "root", DisplayName: id})
		rows = append(rows, mergedDocRow{DocID: "file" + id, DatasetID: "a", PID: id, DisplayName: "report"})
	}
	if err := db.CreateInBatches(docs, 50).Error; err != nil {
		t.Fatal(err)
	}
	rows = append(rows, mergedDocRow{DocID: "x", DatasetID: "a", PID: "y", DisplayName: "X"},
		mergedDocRow{DocID: "y", DatasetID: "a", PID: "x", DisplayName: "Y"},
		mergedDocRow{DocID: "z", DatasetID: "b", PID: "x", DisplayName: "Z"})
	queries := 0
	if err := db.Callback().Query().After("gorm:query").Register("observe_ancestors", func(tx *gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	paths := buildDocumentTreeRelPaths(t.Context(), rows)
	if queries != 2 || paths["filedir59"] != "Lab/dir59/report" || paths["x"] != "X" || paths["y"] != "Y" || paths["z"] != "Z" {
		t.Fatalf("queries %d, paths %v", queries, paths)
	}
}
