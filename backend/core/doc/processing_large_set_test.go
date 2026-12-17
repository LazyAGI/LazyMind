package doc

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
)

func TestLargeProcessingSetKeepsOwnershipAndPDFStatus(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	_, db, op := resourceFixture(t)
	if err := db.AutoMigrate(&orm.AsyncJob{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(path, []byte("%PDF-mock"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := pdfir.SourceHash(path)
	if err != nil {
		t.Fatal(err)
	}
	ext := mustJSON(documentExt{StoredPath: path, OriginalFilename: "paper.pdf"})
	const selected = "中文?\\'&01"
	ids := []string{selected, selected, "foreign", "01"}
	rows := []orm.Document{{ID: selected, DatasetID: "source", Ext: ext}, {ID: "foreign", DatasetID: "target", Ext: ext}, {ID: "1", DatasetID: "source", Ext: ext}, {ID: "01", DatasetID: "source", Ext: ext}}
	// Enough real rows to also trigger the resource-ID set in the second
	// query. Only the two selected PDFs require filesystem reads.
	for i := range 512 {
		id := fmt.Sprintf("paper-%d", i)
		rows = append(rows, orm.Document{ID: id, DatasetID: "source"})
		ids = append(ids, id)
	}
	for len(ids) < 70000 {
		ids = append(ids, "missing")
	}
	if err := db.CreateInBatches(&rows, 50).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&orm.DocumentProcessingState{DatasetID: "source", DocumentID: selected, ParseStatus: "failed"},
		&orm.DocumentProcessingState{DatasetID: "target", DocumentID: selected, ParseStatus: "succeeded"},
		&orm.Task{DatasetID: "source", DocID: selected, ID: "mine", Ext: mustJSON(taskExt{ProcessingLevel: "parsed"})},
		&orm.Task{DatasetID: "target", DocID: selected, ID: "other"},
		&orm.AsyncJob{ID: "ir", JobType: pdfIRJobType, ResourceType: "document_pdf_ir", ResourceID: pdfIRResource("source", selected), Status: "pending", PayloadJSON: mustJSON(pdfIRPayload{Revision: pdfir.Revision, SourceSHA256: hash})},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	snap, err := loadProcessingSnapshot(ctx, db.DB, nil, "source", "", ids)
	if err != nil || len(snap.documents) != 514 || snap.tasks[selected].ID != "mine" || snap.states[selected].ParseStatus != "failed" {
		t.Fatalf("docs=%d task=%s status=%s err=%v", len(snap.documents), snap.tasks[selected].ID, snap.states[selected].ParseStatus, err)
	}
	svc, err := NewDocumentService(DocumentServiceDeps{DB: db.DB, LazyDB: db.DB})
	if err != nil {
		t.Fatal(err)
	}
	status, err := svc.GetProcessingMetadata(ctx, op.Caller, "source", ids)
	if err != nil || len(status) != 514 || status[selected].DatasetID != "source" || status["01"].ID != "01" || status["1"].ID != "" || status["foreign"].ID != "" {
		t.Fatalf("metadata count=%d err=%v", len(status), err)
	}
	if _, err := svc.GetProcessingMetadata(ctx, DatasetCatalogCaller{UserID: "other"}, "source", ids); err == nil {
		t.Fatal("bypassed permissions")
	}
	ir, err := ObservePDFStructures(ctx, db.DB, "source", ids)
	if err != nil || len(ir) != 2 || ir[selected].Status != "queued" || ir["01"].Status != "not_requested" {
		t.Fatalf("IR statuses=%+v err=%v", ir, err)
	}
}
