package academic

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
)

func acquisitionEnrichment(t *testing.T, db *gorm.DB, p paperlibrary.Paper) error {
	t.Helper()
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", "http://auth.test")
	t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "test")
	w := acquisitionPost("papers", p.ID, "owner", libraryAcquirePDFRequest{p.Revision, "manual"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var b orm.PaperImportBatch
	var item orm.PaperImportItem
	if err := db.Where("idempotency_key=?", "manual").Take(&b).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("batch_id=?", b.ID).Take(&item).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.AsyncJob{}).Where("id=?", b.AsyncJobID).Updates(map[string]any{"status": "running", "attempt_count": 1}).Error; err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	http.DefaultTransport = importErrorTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "auth.test":
			if strings.HasSuffix(r.URL.Path, "/identity/internal") {
				return paperTestResponse(r, 200, `{"sub":"owner","permissions":["document.read","document.write"]}`), nil
			}
		case "api.crossref.org":
			if strings.Contains(r.URL.Path, "/works/") {
				return paperTestResponse(r, 503, `{}`), nil
			}
			return paperTestResponse(r, 200, `{"message":{"items":[{"title":["A useful paper"],"DOI":"10.1234/confirmed","author":[{"given":"Jane","family":"Doe"}],"issued":{"date-parts":[[2024]]}}]}}`), nil
		case "export.arxiv.org":
			if r.URL.Query().Get("id_list") == "2205.14135v2" {
				return paperTestResponse(r, 200, `<feed xmlns="http://www.w3.org/2005/Atom"><entry><id>https://arxiv.org/abs/2205.14135v2</id><title>FlashAttention</title><summary>New abstract</summary><published>2022-01-01T00:00:00Z</published><author><name>Tri Dao</name></author></entry></feed>`), nil
			}
			return paperTestResponse(r, 200, `<feed/>`), nil
		}
		return nil, fmt.Errorf("unexpected request %s", r.URL)
	})
	defer func() { http.DefaultTransport = old }()
	originals, err := doc.NewOriginalService(doc.OriginalServiceDeps{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	return processImportItem(contextWithNoPDF(t), asyncjob.Job{ID: b.AsyncJobID, AttemptCount: 1, CreateUserID: "owner"}, b, item, sourceImportCaller(b), originals)
}

func TestAcquireLibraryPDFTitleState(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		name := "resolved"
		if rollback {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			db := paperLibraryTestDB(t)
			draft := libraryDraft("draft", "A useful paper", "")
			draft.Metadata.Authors = nil
			draft.Metadata.Year = 0
			draft.Metadata.Venue = ""
			input := createImportRequest{EntryType: "bibliography", Format: "bib", BibliographyMode: bibliographySaveOnly, IdempotencyKey: "save", TargetDatasetID: "papers", Items: []selectedImportItem{{Paper: draft}}}
			if w := libraryRequest(t, "POST", "/imports", "papers", "owner", input); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			p := readLibrary(t, "papers").Data.Papers[0]
			if w := libraryRequest(t, "POST", "/papers/"+p.AcademicWorkID+"/importance", "papers", "owner", map[string]any{"dataset_id": "papers", "is_important": true}); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			if w := libraryRequest(t, "PATCH", "/library/papers/draft", "papers", "owner", map[string]any{"revision": p.Revision, "status": "read"}); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			p = readLibrary(t, "papers").Data.Papers[0]
			target, _, err := findOrCreateWork(t.Context(), db, WorkInput{Title: "A useful paper", DOI: "10.1234/confirmed"})
			if err != nil {
				t.Fatal(err)
			}
			if target.ID == p.AcademicWorkID || !p.Important || p.Status != "read" {
				t.Fatal("invalid initial state", p)
			}
			stamp := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
			rows := []orm.AcademicUserPaperState{
				{DatasetID: "papers", PaperID: p.AcademicWorkID, UserID: "reader", ReadingStatus: "reading", UpdatedAt: stamp},
				{DatasetID: "papers", PaperID: p.AcademicWorkID, UserID: "existing", ReadingStatus: "read", IsImportant: true},
				{DatasetID: "papers", PaperID: target.ID, UserID: "existing", ReadingStatus: "unread", UpdatedAt: stamp},
				{DatasetID: "other", PaperID: p.AcademicWorkID, UserID: "foreign", ReadingStatus: "read"},
			}
			if err = db.Create(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if rollback {
				if err = db.Exec("CREATE TRIGGER fail_item BEFORE UPDATE OF academic_work_id ON paper_import_items BEGIN SELECT RAISE(ABORT, 'item rejected'); END").Error; err != nil {
					t.Fatal(err)
				}
			}
			err = acquisitionEnrichment(t, db, p)
			got := readLibrary(t, "papers").Data.Papers[0]
			var states []orm.AcademicUserPaperState
			if e := db.Where("paper_id=?", target.ID).Order("user_id").Find(&states).Error; e != nil {
				t.Fatal(e)
			}
			if rollback {
				if err == nil || !strings.Contains(err.Error(), "item rejected") || got.AcademicWorkID != p.AcademicWorkID || len(states) != 1 || !got.Important || got.Status != "read" {
					t.Fatalf("rollback: %v %+v %+v", err, got, states)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "题录已保存") || got.AcademicWorkID != target.ID || got.Metadata.Identifiers.DOI != "10.1234/confirmed" {
				t.Fatalf("resolution failed: %v %+v", err, got)
			}
			if !got.Important || got.Status != "read" || len(states) != 3 || states[0].UserID != "existing" || states[0].IsImportant || states[0].ReadingStatus != "unread" || !states[0].UpdatedAt.Equal(stamp) || states[2].UserID != "reader" || states[2].ReadingStatus != "reading" || !states[2].UpdatedAt.Equal(stamp) {
				t.Fatalf("lost or overwritten state: important=%t status=%s states=%+v", got.Important, got.Status, states)
			}
		})
	}
}
