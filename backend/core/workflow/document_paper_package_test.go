package workflow

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
)

func setPaperPackageFixtureSlot(t *testing.T, f rollbackFixture, slot, attempt string) {
	t.Helper()
	if err := f.db.Model(&orm.WorkflowSlotRevision{}).Where("id = ?", f.currentRevisionID).
		Updates(map[string]any{"slot_id": slot, "slot": slot, "producer_attempt_id": attempt}).Error; err != nil {
		t.Fatal(err)
	}
}

func readPaperPackageFixtureZIP(t *testing.T, f rollbackFixture, state DocumentImageExportState) map[string][]byte {
	t.Helper()
	response := imageExportHTTP(t, DownloadDocumentImageExportHTTP, "owner", f.currentRevisionID, state.ID, "bundle", nil)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("download HTTP %d: %s", response.Code, response.Body.String())
	}
	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[file.Name] = data
	}
	return entries
}

func TestPaperPackageDownloadsExactManuscriptAndItsReferencedAssets(t *testing.T) {
	f, body, charts, paths := paperImageExportFixture(t)
	setPaperPackageFixtureSlot(t, f, "redrawn_manuscript_document", "paper-source-attempt")
	root := filepath.Dir(paths[0])
	oldSVG, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	newSVG, err := os.ReadFile(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&orm.WorkflowSlotRevision{}).Where("id = ?", "paper-chart-0").Update("selected", false).Error; err != nil {
		t.Fatal(err)
	}
	const uploaded = "/static-files/paper-media/batch/uploaded.png"
	const otherUpload = "/static-files/paper-media/another/different.png"
	for ref, file := range map[string][]byte{charts[0].Source: oldSVG, uploaded: exportPNG(), otherUpload: exportPNG()} {
		path := filepath.Join(root, strings.TrimPrefix(ref, "/static-files/"))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, file, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for index, source := range []struct {
		id, producer, svg, uri string
	}{
		{"paper-source-pool", "paper-source-attempt", string(oldSVG), uploaded},
		{"newer-paper-pool", "later-attempt", string(newSVG), otherUpload},
	} {
		pool, err := json.Marshal(map[string]any{
			"current": map[string]any{
				"charts":       map[string]any{"id": "chart-list", "version": 1},
				"media_assets": map[string]any{"id": "media-list", "version": 1},
			},
			"materials": []any{
				map[string]any{"kind": "charts", "id": "chart-list", "version": 1, "content": []any{map[string]string{"id": "chart-001", "svg": source.svg}}},
				map[string]any{"kind": "media_assets", "id": "media-list", "version": 1, "content": map[string]any{"assets": map[string]any{
					"image-upload": map[string]any{"uri": source.uri, "meta": map[string]string{"sha256": imageExportHash(exportPNG())}},
				}}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		poolPath := filepath.Join(root, source.id+".json")
		if err := os.WriteFile(poolPath, pool, 0o600); err != nil {
			t.Fatal(err)
		}
		artifactValue, _ := json.Marshal(map[string]string{"path": poolPath})
		humanID := source.id + "-file"
		if err := f.db.Create(&orm.WorkflowHumanArtifact{ID: humanID, SessionID: "rollback-session", Slot: "data_analysis_pool", ContentType: "file", Value: artifactValue}).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Create(&orm.WorkflowSlotRevision{ID: source.id, SessionID: "rollback-session", SlotID: "data_analysis_pool", Slot: "data_analysis_pool",
			Revision: index + 1, ProducerAttemptID: source.producer, ChangeSource: "host", HumanArtifactID: &humanID}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Model(&orm.WorkflowSlotRevision{}).Where("id = ?", "paper-source-pool").Update("selected", false).Error; err != nil {
		t.Fatal(err)
	}
	const references = "## References\n\n<a id=\"paper-ref-p1\"></a>\n\n[1] The original work."
	markdown := "# Paper\n\nSee [Figure 1](#block-chart-001) and [\\[1\\]](#paper-ref-p1).\n\n" +
		"<a id=\"block-chart-001\"></a>\n![Chart](" + charts[0].Source + ")\n\nCaption stays here.\n\n" +
		"![Uploaded image](" + uploaded + ")\n\n![Same chart](" + charts[0].Source + ")\n\n" +
		"<a id=\"paper-references-start\"></a>\n\n" + references + "\n\n<a id=\"paper-references-end\"></a>"
	body.PaperPackage = true
	body.Document, _ = json.Marshal(markdown)
	created := imageExportReply(t, imageExportHTTP(t, CreateDocumentImageExportHTTP, "owner", f.currentRevisionID, "", "", body))
	job, err := asyncjob.Get(t.Context(), f.db.DB, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(job.PayloadJSON, []byte("Caption stays here.")) {
		t.Fatal("persistent job payload contains the manuscript body")
	}
	repeated := imageExportReply(t, imageExportHTTP(t, CreateDocumentImageExportHTTP, "owner", f.currentRevisionID, "", "", body))
	if repeated.ID != created.ID {
		t.Fatalf("equivalent snapshot queued twice: %s, %s", created.ID, repeated.ID)
	}
	// A later draft must not alter an already queued package.
	if err := f.db.Model(&orm.WorkflowHumanArtifact{}).Where("id = ?", "rollback-current-human").Update("draft_version", 2).Error; err != nil {
		t.Fatal(err)
	}
	ready := completePaperImageExport(t, f, created)
	if ready.Status != "ready" || ready.Total != 2 || ready.Ready != 2 || ready.Filename != "Paper-paper.zip" {
		t.Fatalf("wrong package state: %#v", ready)
	}
	entries := readPaperPackageFixtureZIP(t, f, ready)
	paper := string(entries["paper.md"])
	if len(entries) != 4 || !strings.Contains(paper, references) || strings.TrimSpace(string(entries["references/references.md"])) != references ||
		!strings.Contains(paper, "See [Figure 1](#block-chart-001) and [\\[1\\]](#paper-ref-p1).") || !strings.Contains(paper, "Caption stays here.") {
		t.Fatalf("paper or references changed: %q / %q", paper, entries["references/references.md"])
	}
	for _, expected := range []struct {
		alt string
		raw []byte
	}{{"Chart", oldSVG}, {"Uploaded image", exportPNG()}, {"Same chart", oldSVG}} {
		_, after, found := strings.Cut(paper, "!["+expected.alt+"](")
		ref, _, complete := strings.Cut(after, ")")
		entry, err := url.PathUnescape(strings.Trim(ref, "<>"))
		if !found || !complete || err != nil || !strings.HasPrefix(entry, "figures/") || !bytes.Equal(entries[entry], expected.raw) {
			t.Fatalf("%s links to the wrong bytes: %q", expected.alt, ref)
		}
	}
	if response := imageExportHTTP(t, DownloadDocumentImageExportHTTP, "other", f.currentRevisionID, ready.ID, "bundle", nil); response.Code != http.StatusNotFound {
		t.Fatalf("cross-user ZIP download: HTTP %d", response.Code)
	}
	cache, err := os.ReadDir(imageExportUserRoot("owner"))
	if err != nil || len(cache) != 1 {
		t.Fatalf("repeated request left a separate export cache: %v, %v", cache, err)
	}
	purgeDocumentImageExports(ready.ExpiresAt.Add(time.Second))
	if _, err := os.Stat(filepath.Join(imageExportUserRoot("owner"), cache[0].Name())); !os.IsNotExist(err) {
		t.Fatalf("private export files outlived their expiry: %v", err)
	}
}

func TestPaperPackageMissingPictureNamesTheFailureAndBlocksDownload(t *testing.T) {
	f, body, charts, paths := paperImageExportFixture(t)
	setPaperPackageFixtureSlot(t, f, "write_document_document", "paper-source-attempt")
	body.PaperPackage = true
	const upload = "tmp/users/owner/missing.png"
	body.Document, _ = json.Marshal("# Frozen paper\n\n![Available](" + charts[0].Source + ")\n\n![Missing result](/static-files/" + upload + ")")
	created := imageExportReply(t, imageExportHTTP(t, CreateDocumentImageExportHTTP, "owner", f.currentRevisionID, "", "", body))
	state := completePaperImageExport(t, f, created)
	if state.Status != "failed" || state.Ready != 1 || len(state.Items) != 2 || !strings.Contains(state.Items[1].Filename, "Missing result") || state.Items[1].ErrorCode != "IMAGE_UNAVAILABLE" {
		t.Fatalf("unexpected failure: %#v", state)
	}
	if response := imageExportHTTP(t, DownloadDocumentImageExportHTTP, "owner", f.currentRevisionID, created.ID, "bundle", nil); response.Code != http.StatusConflict {
		t.Fatalf("partial package was downloadable: HTTP %d", response.Code)
	}
	if err := f.db.Model(&orm.WorkflowHumanArtifact{}).Where("id = ?", "rollback-current-human").Update("draft_version", 2).Error; err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(paths[0]), upload)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, exportPNG(), 0o600); err != nil {
		t.Fatal(err)
	}
	retry := imageExportReply(t, imageExportHTTP(t, RetryDocumentImageExportHTTP, "owner", f.currentRevisionID, created.ID, "", nil))
	ready := completePaperImageExport(t, f, retry)
	if ready.Status != "ready" || !strings.HasPrefix(string(readPaperPackageFixtureZIP(t, f, ready)["paper.md"]), "# Frozen paper\n") {
		t.Fatalf("retry did not use the original manuscript snapshot: %#v", ready)
	}
}

func TestPaperPackageWithoutPictures(t *testing.T) {
	f, body, _, _ := paperImageExportFixture(t)
	body.PaperPackage = true
	const markdown = "# Paper\n\nThis manuscript has no images or references."
	body.Document, _ = json.Marshal(markdown)
	if response := imageExportHTTP(t, CreateDocumentImageExportHTTP, "owner", f.currentRevisionID, "", "", body); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("non-manuscript slot accepted: HTTP %d", response.Code)
	}
	setPaperPackageFixtureSlot(t, f, "revise_document_document", "paper-source-attempt")
	created := imageExportReply(t, imageExportHTTP(t, CreateDocumentImageExportHTTP, "owner", f.currentRevisionID, "", "", body))
	ready := completePaperImageExport(t, f, created)
	if ready.Status != "ready" || ready.Total != 0 {
		t.Fatalf("text-only package unavailable: %#v", ready)
	}
	entries := readPaperPackageFixtureZIP(t, f, ready)
	if len(entries) != 1 || string(entries["paper.md"]) != markdown {
		t.Fatalf("text-only package differs: %#v", entries)
	}
}
