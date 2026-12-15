package doc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"

	"lazymind/core/acl"
	"lazymind/core/common/orm"
)

type datasetUploadTest struct {
	db *orm.DB
	id string
}

func newDatasetUploadTest(t *testing.T, size, part int64) *datasetUploadTest {
	t.Helper()
	db := storageDataset(t)
	if err := db.AutoMigrate(&orm.UploadSession{}, &orm.ACLModel{}, &orm.ACLGroupModel{}, &orm.UserGroupModel{}); err != nil {
		t.Fatal(err)
	}
	acl.InitStore(db)
	rec := storageCall(t, InitUpload, InitUploadRequest{Filename: "large.md", FileSize: size, PartSize: part, RelativePath: "folder/large.md"}, 200)
	var init InitUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &init); err != nil || init.UploadID == "" {
		t.Fatalf("init %s %v", rec.Body, err)
	}
	return &datasetUploadTest{db, init.UploadID}
}

func (f *datasetUploadTest) request(handler http.HandlerFunc, user string, n int, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest("PUT", "/", body)
	r.Header.Set("X-User-Id", user)
	rec := httptest.NewRecorder()
	handler(rec, mux.SetURLVars(r, map[string]string{"dataset": "dataset-1", "upload_id": f.id, "part_number": strconv.Itoa(n)}))
	return rec
}
func (f *datasetUploadTest) call(t *testing.T, handler http.HandlerFunc, n int, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := f.request(handler, "user-1", n, strings.NewReader(body))
	if rec.Code != want {
		t.Fatalf("got %d want %d %s", rec.Code, want, rec.Body)
	}
	return rec
}
func (f *datasetUploadTest) complete(t *testing.T) CompleteUploadResponse {
	t.Helper()
	rec := f.call(t, CompleteUpload, 0, "", 200)
	var result CompleteUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.UploadFileID == "" {
		t.Fatalf("result %s %v", rec.Body, err)
	}
	return result
}
func TestDatasetUploadLargeFileLifecycle(t *testing.T) {
	// The ordinary desktop client switches at >10 MiB and uses the
	// server's default 8 MiB parts, starting with part number one.
	f := newDatasetUploadTest(t, 11<<20, 0)
	f.call(t, UploadPart, 1, strings.Repeat("a", 8<<20), 200)
	f.call(t, CompleteUpload, 0, "", 400)
	f.call(t, UploadPart, 2, strings.Repeat("b", 3<<20), 200)
	first := f.complete(t)
	if again := f.complete(t); again.UploadFileID != first.UploadFileID || again.ContentHash != first.ContentHash {
		t.Fatal("replay made another file")
	}
	f.call(t, AbortUpload, 0, "", 409)
	f.call(t, UploadPart, 2, "x", 409)
	storageCall(t, CreateTask, CreateTaskRequest{Items: []CreateTaskItem{{UploadFileID: first.UploadFileID}}}, 200)
	checkStoredFiles(t, f.db, 1)
	if data, err := os.ReadFile(first.StoredPath); err != nil || len(data) != 11<<20 || !bytes.Equal(data[8<<20-1:8<<20+1], []byte("ab")) {
		t.Fatalf("wrong merge %d %v", len(data), err)
	}
	var row orm.UploadedFile
	if err := f.db.Where("upload_file_id=? AND status='BOUND'", first.UploadFileID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	storageCall(t, BatchDeleteDocument, BatchDeleteDocumentRequest{Names: []string{row.DocumentID}}, 200)
	f.call(t, CompleteUpload, 0, "", 409)
	checkStoredFiles(t, f.db, 0)
}

func TestDatasetUploadReplaceAndFailedCommit(t *testing.T) {
	f := newDatasetUploadTest(t, 7, 4)
	f.call(t, UploadPart, 0, "abcd", 400)
	f.call(t, UploadPart, 3, "xyz", 400)
	f.call(t, UploadPart, 2, "abc", 200)
	f.call(t, UploadPart, 1, "test", 200)
	f.call(t, UploadPart, 1, "four", 200)
	f.call(t, UploadPart, 1, "5five", 400)
	f.call(t, UploadPart, 2, "2", 400)
	if err := f.db.Exec("CREATE TRIGGER block_session BEFORE UPDATE ON upload_sessions BEGIN SELECT RAISE(ABORT,'test rollback'); END").Error; err != nil {
		t.Fatal(err)
	}
	f.call(t, CompleteUpload, 0, "", 500)
	var count int64
	if err := f.db.Model(&orm.UploadedFile{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("escaped rollback %d %v", count, err)
	}
	if err := f.db.Exec("DROP TRIGGER block_session").Error; err != nil {
		t.Fatal(err)
	}
	result := f.complete(t)
	if data, err := os.ReadFile(result.StoredPath); err != nil || string(data) != "fourabc" {
		t.Fatalf("recovered %q %v", data, err)
	}
	checkStoredFiles(t, f.db, 1)
}

func TestDatasetUploadConcurrentRequests(t *testing.T) {
	f := newDatasetUploadTest(t, 8, 4)
	results := make(chan *httptest.ResponseRecorder, 2)
	for i := 1; i <= 2; i++ {
		go func() { results <- f.request(UploadPart, "user-1", i, strings.NewReader(fmt.Sprintf("%04d", i))) }()
	}
	for i := 0; i < 2; i++ {
		if rec := <-results; rec.Code != 200 {
			t.Fatalf("part %d %s", rec.Code, rec.Body)
		}
	}
	for i := 0; i < 2; i++ {
		go func() { results <- f.request(CompleteUpload, "user-1", 0, nil) }()
	}
	var first string
	for i := 0; i < 2; i++ {
		rec := <-results
		var res CompleteUploadResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.UploadFileID == "" || (first != "" && first != res.UploadFileID) {
			t.Fatalf("parallel completion %d %s %v", rec.Code, rec.Body, err)
		}
		first = res.UploadFileID
		if data, err := os.ReadFile(res.StoredPath); err != nil || string(data) != "00010002" {
			t.Fatalf("merged %q %v", data, err)
		}
	}
	checkStoredFiles(t, f.db, 1)
}

func TestDatasetUploadOwnerAndRevocation(t *testing.T) {
	f := newDatasetUploadTest(t, 4, 4)
	aclIndependenceGrant(t, f.db, "dataset-1", "other", acl.PermissionDatasetUpload)
	for _, handler := range []http.HandlerFunc{UploadPart, CompleteUpload, AbortUpload} {
		if rec := f.request(handler, "other", 1, strings.NewReader("AAAA")); rec.Code != 404 {
			t.Fatalf("other writer saw session %d %s", rec.Code, rec.Body)
		}
	}
	f.call(t, UploadPart, 1, "abcd", 200)
	if err := f.db.Exec("UPDATE datasets SET create_user_id='other'").Error; err != nil {
		t.Fatal(err)
	}
	for _, handler := range []http.HandlerFunc{UploadPart, CompleteUpload, AbortUpload} {
		f.call(t, handler, 1, "xxxx", 403)
	}
	if err := f.db.Exec("UPDATE datasets SET create_user_id='user-1'").Error; err != nil {
		t.Fatal(err)
	}
	res := f.complete(t)
	if data, err := os.ReadFile(res.StoredPath); err != nil || string(data) != "abcd" {
		t.Fatalf("wrong original %q %v", data, err)
	}
}

func TestDatasetUploadLatePartCannotReopen(t *testing.T) {
	for _, action := range []string{"abort", "complete", "revoke"} {
		t.Run(action, func(t *testing.T) {
			f := newDatasetUploadTest(t, 4, 4)
			f.call(t, UploadPart, 1, "safe", 200)
			reader, writer := io.Pipe()
			defer writer.Close()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- f.request(UploadPart, "user-1", 1, reader) }()
			if _, err := writer.Write([]byte("late")); err != nil {
				t.Fatal(err)
			}
			want := 409
			var result CompleteUploadResponse
			switch action {
			case "abort":
				f.call(t, AbortUpload, 0, "", 200)
			case "complete":
				result = f.complete(t)
			case "revoke":
				if err := f.db.Exec("UPDATE datasets SET create_user_id='other'").Error; err != nil {
					t.Fatal(err)
				}
				want = 403
			}
			writer.Close()
			select {
			case rec := <-done:
				if rec.Code != want {
					t.Fatalf("late PUT %d expected %d %s", rec.Code, want, rec.Body)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("late PUT hung")
			}
			if action == "abort" {
				f.call(t, CompleteUpload, 0, "", 409)
				checkStoredFiles(t, f.db, 0)
			}
			if action == "complete" {
				if data, err := os.ReadFile(result.StoredPath); err != nil || string(data) != "safe" {
					t.Fatalf("late write changed file %q %v", data, err)
				}
				checkStoredFiles(t, f.db, 1)
			}
		})
	}
}

func TestDatasetUploadLegacyAndRedirectedParts(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		t.Run(fmt.Sprint(redirect), func(t *testing.T) {
			f := newDatasetUploadTest(t, 4, 4)
			var row orm.UploadSession
			if err := f.db.Where("upload_id=?", f.id).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			var meta uploadMeta
			if err := json.Unmarshal(row.Ext, &meta); err != nil {
				t.Fatal(err)
			}
			meta.UploadedParts = []int{1}
			if err := f.db.Model(&row).Update("ext", mustJSON(meta)).Error; err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(buildDatasetUploadDir(row.TenantID, row.DatasetID, row.UploadID), "parts")
			target := filepath.Join(dir, "000001.part")
			if redirect {
				other := filepath.Join(uploadRoot(), "other")
				if err := os.Mkdir(other, 0700); err != nil {
					t.Fatal(err)
				}
				target = filepath.Join(other, "000001.part")
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, dir); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(target, []byte("safe"), 0600); err != nil {
				t.Fatal(err)
			}
			if redirect {
				f.call(t, UploadPart, 1, "xxxx", 409)
				f.call(t, CompleteUpload, 0, "", 409)
				f.call(t, AbortUpload, 0, "", 200)
				if data, err := os.ReadFile(target); err != nil || string(data) != "safe" {
					t.Fatalf("redirected original %q %v", data, err)
				}
			} else {
				f.complete(t)
				checkStoredFiles(t, f.db, 1)
			}
		})
	}
}
