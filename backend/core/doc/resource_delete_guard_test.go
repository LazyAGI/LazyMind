package doc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func TestResourceOriginalGuardHTTP(t *testing.T) {
	for _, target := range []string{"doc-1", "folder-1"} {
		for _, reason := range []string{"attachment", "reader", "worker", "detached", "foreign"} {
			t.Run(target+"/"+reason, func(t *testing.T) {
				db, path, source := batchOriginalFixture(t)
				installOriginalSourceTransport(t)
				transport := http.DefaultTransport
				http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/v1/docs/delete" {
						t.Error("unexpected external delete for protected document")
					}
					return transport.RoundTrip(req)
				})
				now := time.Now()
				var err error
				attachment := orm.PaperLibraryAttachment{ID: "a", DatasetID: source.DatasetID, PaperID: "p", DocumentID: source.ID}
				switch reason {
				case "reader":
					err = db.Create(&orm.AsyncJob{ID: "job", JobType: ReadingPreparationJob, Status: "pending", PayloadJSON: mustJSON(map[string]string{"dataset_id": source.DatasetID, "document_id": source.ID}), NextRunAt: now}).Error
				case "worker":
					if err = db.Model(&source).Update("lazyllm_doc_id", "remote").Error; err != nil {
						t.Fatal(err)
					}
					if err = db.Model(&orm.Task{}).Where("id=?", "task-1").Update("lazyllm_task_id", "worker").Error; err != nil {
						t.Fatal(err)
					}
					err = db.Create(&readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "worker", DocID: "remote", KbID: "kb-" + source.DatasetID, Status: "WORKING"}).Error
				default:
					if reason == "detached" {
						attachment.DetachedAt = &now
					}
					if reason == "foreign" {
						attachment.DatasetID = "other"
					}
					err = db.Create(&attachment).Error
				}
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest("DELETE", "/datasets/dataset-1/documents/"+target, nil)
				req.Header.Set("X-User-Id", "user-1")
				rec := httptest.NewRecorder()
				DeleteDocument(rec, mux.SetURLVars(req, map[string]string{"dataset": source.DatasetID, "document": target}))
				if reason == "detached" || reason == "foreign" {
					if rec.Code != http.StatusOK {
						t.Fatalf("ordinary deletion rejected: %d %s", rec.Code, rec.Body)
					}
					assertDocumentSoftDeleted(t, db, source.DatasetID, source.ID)
					return
				}
				if rec.Code != http.StatusConflict {
					t.Fatalf("want conflict, got %d %s", rec.Code, rec.Body)
				}
				assertBatchOriginal(t, path)
				for _, model := range []any{&orm.Document{}, &orm.Task{}, &orm.UploadedFile{}} {
					var deleted int64
					if err := db.Model(model).Where("deleted_at IS NOT NULL").Count(&deleted).Error; err != nil || deleted != 0 {
						t.Fatalf("unexpected deletion of %T: %d %v", model, deleted, err)
					}
				}
			})
		}
	}
}

func TestResourceOriginalGuardTransaction(t *testing.T) {
	for _, scenario := range []string{"late-attachment", "revoked", "linked-delete", "linked-rollback", "whole"} {
		t.Run(scenario, func(t *testing.T) {
			db, path, source := batchOriginalFixture(t)
			installOriginalSourceTransport(t)
			s, err := NewResourceService(ResourceServiceDeps{DB: db.DB, LazyDB: db.DB})
			if err != nil {
				t.Fatal(err)
			}
			op := ResourceOperationContext{Caller: DatasetCatalogCaller{UserID: "user-1", Permissions: []string{"document.write"}}}
			req := DeleteResourcesRequest{Targets: []ResourceRef{resourceRef(source)}}
			link := orm.PaperLibraryAttachment{ID: "a", PaperID: "paper", DatasetID: source.DatasetID, DocumentID: source.ID}
			if scenario != "late-attachment" {
				if err = db.Create(&link).Error; err != nil {
					t.Fatal(err)
				}
			}
			want := ""
			switch scenario {
			case "linked-delete", "linked-rollback":
				if scenario == "linked-rollback" {
					want = "CONFLICT"
					if err = db.Create(&orm.PaperLibraryAttachment{ID: "b", PaperID: "another", DatasetID: source.DatasetID, DocumentID: source.ID}).Error; err != nil {
						t.Fatal(err)
					}
				}
				_, err = s.DeleteLibraryOriginals(t.Context(), op, req, func(tx *gorm.DB) error {
					return tx.Model(&orm.PaperLibraryAttachment{}).Where("id=?", "a").Update("detached_at", time.Now()).Error
				})
			case "whole":
				req.Targets = []ResourceRef{{Kind: "knowledge_base", KnowledgeBaseID: source.DatasetID}}
				_, err = s.Delete(t.Context(), op, req)
			default:
				want = "CONFLICT"
				if scenario == "revoked" {
					want = "FORBIDDEN"
				}
				op.ValidateBeforeCommit = func(context.Context) error {
					if scenario == "revoked" {
						return db.Model(&orm.Dataset{}).Where("id=?", source.DatasetID).Update("create_user_id", "other").Error
					}
					return db.Create(&link).Error
				}
				_, err = s.Delete(t.Context(), op, req)
			}
			if want == "" {
				if err != nil {
					t.Fatal(err)
				}
				assertDocumentSoftDeleted(t, db, source.DatasetID, source.ID)
				return
			}
			var typed *ResourceError
			if !errors.As(err, &typed) || typed.Code != want {
				t.Fatalf("want %s got %v", want, err)
			}
			assertBatchOriginal(t, path)
			var count int64
			if err := db.Model(&orm.PaperLibraryAttachment{}).Where("id='a' AND detached_at IS NULL").Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("lost attachment: %d %v", count, err)
			}
		})
	}
}
