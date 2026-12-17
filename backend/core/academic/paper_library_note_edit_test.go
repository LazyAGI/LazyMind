package academic

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestEditLibraryNotePreservesIdentityAndSource(t *testing.T) {
	db := paperLibraryTestDB(t)
	importDraft(t, "papers", "edit-note", libraryDraft("paper", "Paper", "10.1234/edit"))
	created := time.Now().UTC().Add(-time.Hour)
	note := orm.PaperLibraryNote{DatasetID: "papers", ID: "note", PaperID: "paper", Content: "Original", Title: "Title", Kind: "note", SourceJSON: `{"attachmentId":"attachment","page":4,"quote":"Original passage","rects":[[0.1,0.2,0.4,0.3]],"color":"yellow"}`, CreatedAt: created, UpdatedAt: created}
	if err := db.Create(&note).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		w := libraryRequest(t, "PATCH", "/library/papers/paper/notes/note", "papers", "owner", map[string]any{"content": "Edited insight"})
		if w.Code != 200 {
			t.Fatalf("edit/retry=%d %s", w.Code, w.Body.String())
		}
		source := noteSourceResponse(t, w.Body.Bytes())
		if source.Page != 4 || source.Quote != "Original passage" || source.AttachmentID != "attachment" {
			t.Fatalf("edit response lost anchor: %+v", source)
		}
	}
	var got orm.PaperLibraryNote
	if err := db.Where("dataset_id=? AND id=?", "papers", "note").Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Content != "Edited insight" || got.SourceJSON != note.SourceJSON || got.Title != note.Title || got.Kind != note.Kind || !got.CreatedAt.Equal(created) {
		t.Fatalf("edit lost note data: %+v", got)
	}
	for _, tc := range []struct {
		dataset, user, paper, content string
		status                        int
	}{{"papers", "stranger", "paper", "forbidden", 403}, {"other", "owner", "paper", "wrong dataset", 404}, {"papers", "owner", "missing", "wrong paper", 404}, {"papers", "owner", "paper", "   ", 400}} {
		w := libraryRequest(t, "PATCH", "/library/papers/"+tc.paper+"/notes/note", tc.dataset, tc.user, map[string]any{"content": tc.content})
		if w.Code != tc.status {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if err := db.Where("dataset_id=? AND id=?", "papers", "note").Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Content != "Edited insight" {
		t.Fatal("rejected edit mutated note")
	}
}

func TestLibraryNoteContentPreconditions(t *testing.T) {
	paperLibraryTestDB(t)
	importDraft(t, "papers", "note-conflict", libraryDraft("paper", "Paper", "10.1234/guard"))
	const base = "/library/papers/paper/notes"
	const old = "> 原文 (第 4 页)\r\n\r\n我的想法 📖  "
	const originalHash = "1c46baceda3d29f89569b17f4c5a1b98c696e02c1c014fef2f1d5d7d53f6f026"
	call := func(method, path string, body any, status int) {
		t.Helper()
		w := libraryRequest(t, method, path, "papers", "owner", body)
		if w.Code != status || (status == 409 && !strings.Contains(w.Body.String(), "PAPER_NOTE_CONFLICT")) {
			t.Fatalf("expected %d, got %d %s", status, w.Code, w.Body.String())
		}
	}
	call("POST", base, map[string]string{"id": "n", "content": old}, 200)
	// Unrelated parent changes since the editor opened must not block this note.
	call("POST", base, map[string]string{"id": "other", "content": "another thought"}, 200)
	edit := func(next, hash string, status int) {
		t.Helper()
		call("PATCH", base+"/n", map[string]string{"content": next, "expected_content_sha256": hash}, status)
	}
	remove := func(hash string, status int) {
		t.Helper()
		call("POST", base+"/n:delete", map[string]string{"expected_content_sha256": hash}, status)
	}
	edit("device A", originalHash, 200)
	revision := readLibrary(t, "papers").Data.Papers[0].Revision
	edit("device A", originalHash, 200)
	edit("device B", originalHash, 409)
	remove(originalHash, 409)
	edit("invalid", "", 400)
	remove(strings.Repeat("z", 64), 400)
	data := readLibrary(t, "papers").Data
	if data.Papers[0].Revision != revision || len(data.Notes) != 2 || data.Notes[0].Content != "device A" {
		t.Fatal("retry or stale write changed data", data)
	}
	digest := func(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }
	edit("merged after review", digest("device A"), 200)
	remove(digest("merged after review"), 200)
	if len(readLibrary(t, "papers").Data.Notes) != 1 {
		t.Fatal("newly confirmed deletion did not apply")
	}
}
