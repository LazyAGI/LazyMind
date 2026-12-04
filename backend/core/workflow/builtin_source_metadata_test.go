package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestBuiltinWorkflowSourceMetadataMatchesPackages(t *testing.T) {
	for wantHash, source := range builtinWorkflowSources {
		t.Run(source.Path, func(t *testing.T) {
			files, err := readBuiltinPackageFiles(filepath.Join("../../..", source.Path))
			if err != nil {
				t.Fatal(err)
			}
			paths := make([]string, 0, len(files))
			for path := range files {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			tree := sha256.New()
			for _, path := range paths {
				sum := sha256.Sum256(files[path])
				_, _ = tree.Write([]byte(path + "\x00" + hex.EncodeToString(sum[:]) + "\n"))
			}
			if got := hex.EncodeToString(tree.Sum(nil)); got != wantHash {
				t.Fatalf("source metadata does not match Core package digest: got %s want %s", got, wantHash)
			}
			if _, err := time.Parse(time.RFC3339, source.UpdatedAt); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBuiltinCatalogUsesPublishedRevisionAndSourceDateAcrossImports(t *testing.T) {
	db := newHandlerTestDB(t)
	root := filepath.Join("../../..", "workflows/paper-writing")
	if _, err := seedBuiltinWorkflow(context.Background(), db.DB, root); err != nil {
		t.Fatal(err)
	}
	var revision orm.WorkflowRevision
	if err := db.First(&revision).Error; err != nil {
		t.Fatal(err)
	}
	source, ok := builtinWorkflowSources[revision.TreeHash]
	if !ok {
		t.Fatal("paper-writing source provenance is missing")
	}
	// The displayed number comes from the actual revision, not a hard-coded v1
	// or the number of source commits. Installation dates are deliberately different.
	if err := db.Model(&revision).Updates(map[string]any{"revision_no": 7, "created_at": time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	for importCount := 0; importCount < 2; importCount++ {
		if _, err := seedBuiltinWorkflow(context.Background(), db.DB, root); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		ListWorkflows(rec, httptest.NewRequest(http.MethodGet, "/workflows", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var response struct {
			Workflows []struct {
				Status       string `json:"status"`
				RevisionNo   int64  `json:"revision_no"`
				UpdatedAt    string `json:"updated_at"`
				SourceCommit string `json:"source_commit"`
			} `json:"workflows"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if len(response.Workflows) != 1 {
			t.Fatalf("catalog=%s", rec.Body.String())
		}
		got := response.Workflows[0]
		if got.Status != "published" || got.RevisionNo != 7 || got.UpdatedAt != source.UpdatedAt || got.SourceCommit != source.Commit {
			t.Fatalf("incorrect source metadata: %+v", got)
		}
	}
	// Unknown/locally modified bytes must never reuse the bundled source date.
	if err := db.Model(&revision).Update("tree_hash", "different-package").Error; err != nil {
		t.Fatal(err)
	}
	spec, err := loadWorkflowCatalogSpec(httptest.NewRequest(http.MethodGet, "/workflows/paper-writing", nil), "paper-writing", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := spec["updated_at"]; exists {
		t.Fatalf("mismatched package received a source date: %v", spec["updated_at"])
	}
}
