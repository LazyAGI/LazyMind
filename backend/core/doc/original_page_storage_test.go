package doc

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func storageDataset(t *testing.T) *orm.DB {
	t.Helper()
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_RAG_ENABLED", "0")
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	db := newDocumentTestDB(t)
	if err := db.AutoMigrate(&readonlyorm.LazyLLMKBDocRow{}); err != nil {
		t.Fatal(err)
	}
	seedDocumentListDataset(t, db, "dataset-1", "user-1")
	installOriginalSourceTransport(t)
	return db
}

func uploadForStorage(t *testing.T, name, body, relative string) UploadFileResponse {
	t.Helper()
	var b bytes.Buffer
	writer := multipart.NewWriter(&b)
	part, err := writer.CreateFormFile("files", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("relative_path", relative); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", &b)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-User-Id", "user-1")
	rec := httptest.NewRecorder()
	UploadFile(rec, mux.SetURLVars(req, map[string]string{"dataset": "dataset-1"}))
	var resp UploadFilesResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || len(resp.Files) != 1 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	return resp.Files[0]
}

func storageCall(t *testing.T, handler http.HandlerFunc, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/", bytes.NewReader(mustJSON(body)))
	r.Header.Set("X-User-Id", "user-1")
	rec := httptest.NewRecorder()
	handler(rec, mux.SetURLVars(r, map[string]string{"dataset": "dataset-1"}))
	if rec.Code != want {
		t.Fatalf("got %d want %d: %s", rec.Code, want, rec.Body)
	}
	return rec
}

func checkStoredFiles(t *testing.T, db *orm.DB, want int) {
	t.Helper()
	var n int64
	if err := db.Model(&orm.UploadedFile{}).Where("deleted_at IS NULL").Count(&n).Error; err != nil || n != int64(want) {
		t.Errorf("active uploads %d, want %d: %v", n, want, err)
	}
	files := 0
	if err := filepath.WalkDir(uploadRoot(), func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files++
		}
		return err
	}); err != nil || files != want {
		t.Errorf("stored files %d, want %d: %v", files, want, err)
	}
}

func TestPageStorageOneOriginalPerUpload(t *testing.T) {
	db := storageDataset(t)
	first := uploadForStorage(t, "first.md", "# first", "")
	second := uploadForStorage(t, "second.md", "# second", "folder/second.md")
	req := CreateTaskRequest{Items: []CreateTaskItem{{UploadFileID: first.UploadFileID}, {UploadFileID: second.UploadFileID, Task: TaskPayload{RelativePath: second.RelativePath}}}}
	storageCall(t, CreateTask, req, 200)
	checkStoredFiles(t, db, 2)
	var firstID string
	for i, file := range []UploadFileResponse{first, second} {
		var bound orm.UploadedFile
		if err := db.Where("upload_file_id=? AND status=?", file.UploadFileID, UploadedFileStateBound).Take(&bound).Error; err != nil {
			t.Fatal(err)
		}
		var doc orm.Document
		var ext documentExt
		if err := db.Where("id=?", bound.DocumentID).Take(&doc).Error; err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(doc.Ext, &ext); err != nil || ext.StoredPath != file.StoredPath || ext.RelativePath != file.RelativePath || bound.ContentHash != file.ContentHash {
			t.Errorf("original was not adopted: %+v %v", ext, err)
		}
		if i == 0 {
			firstID = doc.ID
		}
	}
	storageCall(t, BatchDeleteDocument, BatchDeleteDocumentRequest{Names: []string{firstID}}, 200)
	checkStoredFiles(t, db, 1)
	if b, err := os.ReadFile(second.StoredPath); err != nil || string(b) != "# second" {
		t.Fatalf("kept sample: %q %v", b, err)
	}
	var secondRow orm.UploadedFile
	if err := db.Where("upload_file_id=?", second.UploadFileID).Take(&secondRow).Error; err != nil {
		t.Fatal(err)
	}
	storageCall(t, BatchDeleteDocument, BatchDeleteDocumentRequest{Names: []string{secondRow.DocumentID}}, 200)
	checkStoredFiles(t, db, 0)
}

func TestPageStorageFailedBindRetryByHash(t *testing.T) {
	db := storageDataset(t)
	file := uploadForStorage(t, "draft.md", "same bytes", "")
	if err := db.Exec("CREATE TRIGGER block_task BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT, 'injected failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	storageCall(t, CreateTask, CreateTaskRequest{Items: []CreateTaskItem{{UploadFileID: file.UploadFileID}}}, 400)
	checkStoredFiles(t, db, 1)
	var pending orm.UploadedFile
	if err := db.Where("upload_file_id=? AND status=? AND document_id=''", file.UploadFileID, UploadedFileStateUploaded).Take(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DROP TRIGGER block_task").Error; err != nil {
		t.Fatal(err)
	}
	retry := CreateTaskRequest{Items: []CreateTaskItem{{ContentHash: file.ContentHash, Task: TaskPayload{DisplayName: "draft.md"}}}}
	storageCall(t, CreateTask, retry, 200)
	storageCall(t, CreateTask, retry, 400)
	checkStoredFiles(t, db, 1)
	if err := db.Where("upload_file_id=? AND status=?", file.UploadFileID, UploadedFileStateBound).Take(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if pending.TaskID == "" || pending.DocumentID == "" {
		t.Fatal("retry failed to bind pending upload")
	}
}

func TestPageStorageRejectsInvalidSources(t *testing.T) {
	for _, item := range []struct{ name, body, replacement string }{
		{"fake.pdf", "not a pdf", ""}, {"changed.md", "abcd", "wxyz"}, {"short.md", "abcd", "a"},
	} {
		t.Run(item.name, func(t *testing.T) {
			db := storageDataset(t)
			file := uploadForStorage(t, item.name, item.body, "")
			if item.replacement != "" {
				if err := os.WriteFile(file.StoredPath, []byte(item.replacement), 0600); err != nil {
					t.Fatal(err)
				}
			}
			storageCall(t, CreateTask, CreateTaskRequest{Items: []CreateTaskItem{{UploadFileID: file.UploadFileID}}}, 400)
			checkStoredFiles(t, db, 1)
			var n int64
			if err := db.Model(&orm.Document{}).Count(&n).Error; err != nil || n != 0 {
				t.Fatalf("visible invalid source %d %v", n, err)
			}
		})
	}
}

func TestPageStorageHashRequiresLiveSource(t *testing.T) {
	for _, cause := range []string{"deleted-library", "deleted-document", "revoked", "foreign-tenant", "foreign-upload", "other-owner", "expired", "temporary", "rebound", "success"} {
		t.Run(cause, func(t *testing.T) {
			db := storageDataset(t)
			seedDocumentListDataset(t, db, "target", "user-1")
			file := uploadForStorage(t, "example.md", "# science", "")
			storageCall(t, CreateTask, CreateTaskRequest{Items: []CreateTaskItem{{UploadFileID: file.UploadFileID}}}, 200)
			var err error
			switch cause {
			case "deleted-library":
				err = db.Exec("UPDATE datasets SET deleted_at=CURRENT_TIMESTAMP WHERE id='dataset-1'").Error
			case "deleted-document":
				err = db.Exec("UPDATE documents SET deleted_at=CURRENT_TIMESTAMP").Error
			case "revoked":
				err = db.Exec("UPDATE datasets SET create_user_id='other' WHERE id='dataset-1'").Error
			case "foreign-tenant":
				err = db.Exec("UPDATE datasets SET tenant_id='other' WHERE id='dataset-1'").Error
			case "foreign-upload":
				err = db.Exec("UPDATE uploaded_files SET tenant_id='other'").Error
			case "other-owner":
				err = db.Exec("UPDATE uploaded_files SET create_user_id='other'").Error
			case "temporary":
				err = db.Exec("UPDATE uploaded_files SET dataset_id='', document_id='',task_id='',status='UPLOADED'").Error
			case "expired":
				err = db.Exec("UPDATE uploaded_files SET ext=CAST(json_set(ext,'$.original_expires_at','2000-01-01T00:00:00Z') AS BLOB)").Error
			}
			if err != nil {
				t.Fatal(err)
			}
			post := func(handler http.HandlerFunc, body any) *httptest.ResponseRecorder {
				r := httptest.NewRequest("POST", "/", bytes.NewReader(mustJSON(body)))
				r.Header.Set("X-User-Id", "user-1")
				rec := httptest.NewRecorder()
				handler(rec, mux.SetURLVars(r, map[string]string{"dataset": "target"}))
				return rec
			}
			probe := post(CheckFileHashes, CheckFileHashesRequest{Hashes: []string{file.ContentHash}})
			var result CheckFileHashesResponse
			if err := json.Unmarshal(probe.Body.Bytes(), &result); err != nil || probe.Code != 200 || (len(result.MissingHashes) == 0) != (cause == "success" || cause == "rebound") {
				t.Fatalf("hash visibility %d %s %v", probe.Code, probe.Body, err)
			}
			injected := false
			if cause == "rebound" {
				// Swap a binding after selection and preparation but before the
				// transaction's source check. A failed bind must roll everything back.
				err = db.Callback().Query().Before("gorm:query").Register("test:swap", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Clauses["FOR"]; ok && !injected && tx.Statement.Table == "datasets" {
						injected = true
						if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE uploaded_files SET task_id='changed'").Error; err != nil {
							tx.AddError(err)
						}
					}
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			rec := post(CreateTask, CreateTaskRequest{Items: []CreateTaskItem{{ContentHash: file.ContentHash, Task: TaskPayload{DisplayName: "copy.md"}}}})
			if (rec.Code == 200) != (cause == "success") || (cause == "rebound" && !injected) {
				t.Fatalf("unexpected result: %d %s injection=%v", rec.Code, rec.Body, injected)
			}
			if cause != "success" {
				checkStoredFiles(t, db, 1)
				return
			}
			checkStoredFiles(t, db, 2)
			var src, dst orm.UploadedFile
			if err := db.Where("dataset_id='dataset-1'").Take(&src).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Where("dataset_id='target' AND status='BOUND'").Take(&dst).Error; err != nil {
				t.Fatal(err)
			}
			var ext uploadedFileExt
			if err := json.Unmarshal(dst.Ext, &ext); err != nil {
				t.Fatal(err)
			}
			storageCall(t, BatchDeleteDocument, BatchDeleteDocumentRequest{Names: []string{src.DocumentID}}, 200)
			checkStoredFiles(t, db, 1)
			if b, err := os.ReadFile(ext.StoredPath); err != nil || string(b) != "# science" {
				t.Fatalf("cross-library original: %q %v", b, err)
			}
		})
	}
}
