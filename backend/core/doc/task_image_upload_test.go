package doc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestImageExtensionCorrectionReusesBytesNotStaleMIME(t *testing.T) {
	db := libraryKindTestDB(t)
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds-kind", "ds-kind", "general_algo", "owner", time.Now().UTC())

	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "photo.png")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data.Bytes())
	hash := hex.EncodeToString(digest[:])
	row := newTestUploadedFile("upload", "owner", hash, UploadedFileStateUploaded, path, time.Now().UTC())
	row.DatasetID = "ds-kind"
	row.Ext = mustJSON(uploadedFileExt{StoredPath: path, StoredName: "photo.png", OriginalFilename: "photo.png", FileSize: int64(data.Len()), ContentType: "image/png"})
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}

	create := func(item CreateTaskItem) CreateTaskOutcome {
		t.Helper()
		body := mustJSON(map[string]any{"allow_partial": true, "items": []CreateTaskItem{item}})
		w := libraryKindRequest(t, CreateTask, http.MethodPost, "/api/core/datasets/ds-kind/tasks", string(body), "owner")
		var result CreateTasksResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Outcomes) != 1 {
			t.Fatalf("missing outcome: %d %s", w.Code, w.Body.String())
		}
		return result.Outcomes[0]
	}
	failed := create(CreateTaskItem{UploadFileID: "upload", Task: TaskPayload{DisplayName: "photo.png"}})
	if failed.Status != "FAILED" || len(failed.TaskIDs) != 0 || !strings.Contains(failed.Message, "image format does not match filename: detected jpeg") {
		t.Errorf("missing format or incorrectly bound: %+v", failed)
	}
	// A wrong second suffix must still fail even when the bytes are already on disk.
	wrong := create(CreateTaskItem{ContentHash: hash, Task: TaskPayload{DisplayName: "photo.gif"}})
	if wrong.Status != "FAILED" || len(wrong.TaskIDs) != 0 {
		t.Fatalf("accepted wrong extension: %+v", wrong)
	}
	for _, name := range []string{"corrected.JPG", "alias.jpeg"} {
		corrected := create(CreateTaskItem{ContentHash: hash, Task: TaskPayload{DisplayName: name}})
		if corrected.Status != "CREATED" || len(corrected.TaskIDs) != 1 {
			t.Fatalf("%s retry failed: %+v", name, corrected)
		}
		var doc orm.Document
		if err := db.Where("display_name = ?", name).Take(&doc).Error; err != nil {
			t.Fatal(err)
		}
		var meta documentExt
		if err := json.Unmarshal(doc.Ext, &meta); err != nil || meta.ContentType != "image/jpeg" {
			t.Fatalf("unexpected corrected metadata: %s", doc.Ext)
		}
		if got, err := os.ReadFile(meta.StoredPath); err != nil || !bytes.Equal(got, data.Bytes()) {
			t.Fatalf("image bytes changed: %v", err)
		}
	}
	var count int64
	if err := db.Model(&orm.Document{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("wrong number of documents: %d (%v)", count, err)
	}
}
