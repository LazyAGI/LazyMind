package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveContentSnapshotAndAnonymousComparisonPreserveFileIdentity(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	path := filepath.Join(root, "image.png")
	data := []byte("image content owned by this artifact")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	db, s := adaptiveEvaluatorFixture(t)
	adaptiveMaterial(t, db, s, "old")
	value, _ := json.Marshal(map[string]string{"path": path})
	if err := db.Model(&orm.WorkflowSlotRevision{}).Where("id=?", "material").Update("content_snapshot", json.RawMessage(value)).Error; err != nil {
		t.Fatal(err)
	}
	snapshot, err := adaptiveSnapshot(t.Context(), db, s)
	if err != nil {
		t.Fatal(err)
	}
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(snapshot), &artifacts); err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || artifacts[0].Content == nil || artifacts[0].Content.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("missing frozen content identity: %s", snapshot)
	}
	anonymous, err := anonymousAdaptiveArtifacts(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(anonymous), `"id"`) || !strings.Contains(string(anonymous), artifacts[0].Content.SHA256) {
		t.Fatalf("comparison lost content or leaked identity: %s", anonymous)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := verifyAdaptiveContentSnapshot(cancelled, snapshot); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled content verification must not report a user edit: %v", err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := adaptiveSnapshot(t.Context(), db, s)
	if err != nil {
		t.Fatal(err)
	}
	if changed == snapshot {
		t.Fatal("file overwrite invisible to snapshot fencing")
	}
}

func TestAdaptiveContentRejectsUnmanagedMissingAndOversizedFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.png")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(root, "large.png")
	file, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(adaptiveContentMaxBytes + 1); err != nil {
		t.Fatal(err)
	}
	file.Close()
	for _, path := range []string{outside, link, large, filepath.Join(root, "missing.png"), "https://example.com/image.png"} {
		raw, _ := json.Marshal(map[string]string{"path": path})
		remaining := int64(64 << 20)
		got := snapshotAdaptiveContent(t.Context(), raw, &remaining)
		if got == nil || got.Error == "" || got.Path != "" || got.SHA256 != "" {
			t.Fatalf("unsafe content accepted: %+v", got)
		}
	}
}

func TestAdaptiveNewVersionIncrementsBaselineLabel(t *testing.T) {
	for _, base := range []string{"v0.5", "v0.9"} {
		t.Run(base, func(t *testing.T) {
			db, s, parent, files := adaptiveFixture(t)
			if err := db.Model(&parent).Update("display_version", base).Error; err != nil {
				t.Fatal(err)
			}
			proposal := updateProposal()
			patched, affected, err := applyAdaptivePatch(files, proposal)
			if err != nil {
				t.Fatal(err)
			}
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, patched, affected, proposal); err != nil {
				t.Fatal(err)
			}
			var versions []orm.WorkflowConversationVersion
			if err := db.Where("session_id=?", s.ID).Order("ordinal DESC").Find(&versions).Error; err != nil {
				t.Fatal(err)
			}
			if len(versions) != 2 || versions[0].DisplayVersion != base+".1" || versions[1].DisplayVersion != base {
				t.Fatalf("unexpected version list: %+v", versions)
			}
		})
	}
}

func TestAdaptiveFileChangeDuringInferenceCannotApplyAmendment(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	path := filepath.Join(root, "image.png")
	if err := os.WriteFile(path, []byte("original pixels"), 0600); err != nil {
		t.Fatal(err)
	}
	db, s := adaptiveEvaluatorFixture(t)
	adaptiveMaterial(t, db, s, "old")
	raw, _ := json.Marshal(map[string]string{"path": path})
	if err := db.Model(&orm.WorkflowSlotRevision{}).Where("id=?", "material").Update("content_snapshot", json.RawMessage(raw)).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "test-task", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		if err := os.WriteFile(path, []byte("changed pixels"), 0600); err != nil {
			t.Fatal(err)
		}
		return updateProposal(), nil
	})
	if changed || err == nil || !strings.Contains(err.Error(), "评估期间发生变化") {
		t.Fatalf("stale amendment accepted: changed=%v err=%v", changed, err)
	}
	var count int64
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("a new version was committed from stale content")
	}
}
