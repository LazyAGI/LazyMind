package academic

import (
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestLibraryNoteSelectionScopesPapersAndRechecksRead(t *testing.T) {
	db := paperLibraryTestDB(t)
	for _, id := range []string{"chosen", "unrelated"} {
		importDraft(t, "papers", "create-"+id, libraryDraft(id, id, "10.1234/"+id))
		now := time.Now().UTC()
		if err := db.Create(&orm.PaperLibraryNote{DatasetID: "papers", PaperID: id, ID: "note-" + id, Content: "text-" + id, Kind: "note", CreatedAt: now, UpdatedAt: now, SourceJSON: `{"attachmentId":"old","page":12,"quote":"passage"}`}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		user   string
		ids    []string
		status int
	}{
		{"owner", []string{"chosen"}, 200}, {"stranger", []string{"chosen"}, 403},
		{"owner", nil, 400}, {"owner", []string{}, 400}, {"owner", []string{" "}, 400},
		{"owner", []string{"chosen", "chosen"}, 400}, {"owner", []string{"missing", "chosen"}, 409},
	} {
		w := libraryRequest(t, "POST", "/library/notes:read", "papers", tc.user, map[string]any{"paper_ids": tc.ids})
		data := w.Body.String()
		if w.Code != tc.status || strings.Contains(data, "unrelated") || strings.Contains(data, "text-chosen") != (tc.status == 200) ||
			(tc.status == 200 && (!strings.Contains(data, "passage") || w.Header().Get("Cache-Control") != "private, no-store")) {
			t.Fatalf("%v %d %s", tc, w.Code, data)
		}
	}
}
