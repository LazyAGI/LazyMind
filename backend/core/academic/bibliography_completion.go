package academic

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/capability"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/modelconfig"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
)

const bibliographyCompletionJob = "academic.bibliography_completion"

type bibliographyCompletionInput struct {
	CopySHA256   string `json:"copy_sha256,omitempty"`
	CopyRevision int64  `json:"copy_revision,omitempty"`
	DatasetID    string `json:"dataset_id"`
	PaperID      string `json:"paper_id"`
	DocumentID   string `json:"document_id"`
}

func init() { asyncjob.Register(bibliographyCompletionJob, runBibliographyCompletion) }

func bibliographyJobKey(dataset, paper, document string) string {
	return "bibliography:" + dataset + ":" + paper + ":" + document
}

func enqueueBibliographyCompletion(ctx context.Context, tx *gorm.DB, dataset, paper, document, user, name string) error {
	return queueBibliographyCompletion(ctx, tx, bibliographyCompletionInput{DatasetID: dataset, PaperID: paper, DocumentID: document}, user, name)
}

func queueBibliographyCompletion(ctx context.Context, tx *gorm.DB, input bibliographyCompletionInput, user, name string) error {
	_, err := asyncjob.EnqueueInTransaction(ctx, tx, asyncjob.EnqueueRequest{
		JobType: bibliographyCompletionJob, ResourceType: "paper_library_entry", ResourceID: input.PaperID,
		IdempotencyKey: bibliographyJobKey(input.DatasetID, input.PaperID, input.DocumentID),
		Payload:        input,
		CreateUserID:   user, CreateUserName: name, MaxAttempts: 3,
	})
	return err
}

func missingPdfTitle(m paperlibrary.Metadata) bool {
	return m.TitleSource == paperlibrary.MetadataSourceFilename
}

func missingPdfAuthors(m paperlibrary.Metadata) bool {
	// Old uploads may have marked an embedded platform name as PDF authors.
	// EffectiveMetadata removes that name, leaving an unresolved author field.
	return len(m.Authors) == 0 && (m.AuthorsSource == paperlibrary.MetadataSourceMissing || m.AuthorsSource == paperlibrary.MetadataSourcePDF)
}

func bibliographyIncomplete(m paperlibrary.Metadata) bool {
	return missingPdfTitle(m) || missingPdfAuthors(m) || m.Year == 0 || m.Venue == "" || m.Abstract == ""
}

func runBibliographyCompletion(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (asyncjob.Result, error) {
	var input bibliographyCompletionInput
	if err := json.Unmarshal(job.PayloadJSON, &input); err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	db := store.DB().WithContext(ctx)
	var entry orm.PaperLibraryEntry
	if err := db.Where("dataset_id=? AND id=? AND removed_at IS NULL", input.DatasetID, input.PaperID).Take(&entry).Error; err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	initialRevision := entry.Revision
	document, err := paperlibrary.BibliographyDocument(db, entry)
	if err != nil || document == "" || document != input.DocumentID {
		return asyncjob.Result{}, err
	}
	var work orm.AcademicWork
	if err := db.Where("id=?", entry.AcademicWorkID).Take(&work).Error; err != nil {
		return asyncjob.Result{}, err
	}
	metadata, err := paperlibrary.EffectiveMetadata(db, entry, work)
	if err != nil {
		return asyncjob.Result{}, err
	}
	if !bibliographyIncomplete(metadata) {
		return asyncjob.Result{}, nil
	}

	var recognized WorkInput
	identifier := metadata.Identifiers.DOI
	if identifier == "" && metadata.Identifiers.Arxiv != "" {
		identifier = "arXiv:" + metadata.Identifiers.Arxiv
	}
	if identifier != "" {
		lookupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		recognized, err = lookupPaperLinkMetadata(lookupCtx, identifier)
		cancel()
		if err == nil && paperlibrary.IdentityConflict(metadata.Identifiers, paperlibrary.Identifiers{DOI: recognized.DOI, Arxiv: recognized.ArxivID}) {
			recognized = WorkInput{}
		}
	}
	// Use the title resolver only when the draft has a real title and byline.
	// An ambiguous or unavailable lookup must never prevent PDF extraction.
	if recognized.Title == "" && !missingPdfTitle(metadata) && strings.TrimSpace(metadata.Title) != "" && len(metadata.Authors) > 0 {
		lookupCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		matched, lookupErr := resolveSelectedTitle(lookupCtx, job.CreateUserID, capability.PaperSelection{
			Title: metadata.Title, Authors: metadata.Authors, Year: metadata.Year, Venue: metadata.Venue,
		})
		cancel()
		if lookupErr == nil && !paperlibrary.IdentityConflict(metadata.Identifiers, paperlibrary.Identifiers{DOI: matched.DOI, Arxiv: matched.ArxivID}) {
			recognized = matched
		}
	}
	var fromPDF struct {
		pdfRecognition
		Stamp  string `json:"printed_arxiv_stamp"`
		Digest string `json:"source_sha256"`
	}
	if missingPdfTitle(metadata) || missingPdfAuthors(metadata) || recognized.Year == 0 || recognized.Venue == "" || recognized.Abstract == "" {
		var uploaded orm.UploadedFile
		if err := db.Where("dataset_id=? AND document_id=? AND deleted_at IS NULL", input.DatasetID, input.DocumentID).Take(&uploaded).Error; err != nil {
			return asyncjob.Result{}, err
		}
		originals, err := doc.NewOriginalService(doc.OriginalServiceDeps{DB: store.DB()})
		if err != nil {
			return asyncjob.Result{}, err
		}
		file, err := originals.OpenOriginal(ctx, doc.DatasetCatalogCaller{UserID: uploaded.CreateUserID, TenantID: uploaded.TenantID}, uploaded.UploadFileID)
		if err != nil {
			return asyncjob.Result{}, err
		}
		bytes, err := io.ReadAll(io.LimitReader(file, 32<<20+1))
		file.Close()
		if err != nil {
			return asyncjob.Result{}, err
		}
		if len(bytes) > 32<<20 {
			return asyncjob.Result{Permanent: true}, errors.New("PDF exceeds bibliography extraction limit")
		}
		if input.CopySHA256 != "" {
			actual := sha256.Sum256(bytes)
			if hex.EncodeToString(actual[:]) != input.CopySHA256 || uploaded.ContentHash != input.CopySHA256 {
				return asyncjob.Result{Permanent: true}, errors.New("copied PDF changed before bibliography extraction")
			}
		}
		config, err := modelconfig.LoadLLMConfig(ctx, db, job.CreateUserID)
		if err != nil {
			return asyncjob.Result{}, err
		}
		err = internalAcademic(ctx, "bibliography:extract", map[string]any{"pdf_base64": base64.StdEncoding.EncodeToString(bytes), "llm_config": config}, &fromPDF)
		if err != nil {
			return asyncjob.Result{}, err
		}
		if fromPDF.Kind != "paper" || paperlibrary.IdentityConflict(metadata.Identifiers, paperlibrary.Identifiers{DOI: fromPDF.DOI, Arxiv: fromPDF.ArxivID}) {
			fromPDF.pdfRecognition = pdfRecognition{}
		}
		recognized.Abstract = firstNonEmpty(recognized.Abstract, fromPDF.Abstract)
		recognized.Venue = firstNonEmpty(recognized.Venue, fromPDF.Venue)
		if recognized.Year == 0 {
			recognized.Year = fromPDF.Year
		}
	}
	if recognized.Year == 0 && recognized.Venue == "" && recognized.Abstract == "" &&
		!(missingPdfTitle(metadata) && strings.TrimSpace(fromPDF.Title) != "") &&
		!(missingPdfAuthors(metadata) && len(paperlibrary.TrimAuthors(fromPDF.Authors)) > 0) {
		return asyncjob.Result{}, errors.New("no additional bibliography fields found")
	}
	return asyncjob.Result{}, db.Transaction(func(tx *gorm.DB) error {
		var current orm.PaperLibraryEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND removed_at IS NULL", input.DatasetID, input.PaperID).Take(&current).Error; err != nil {
			return err
		}
		// If the paper was reassigned meanwhile, the result may describe another work.
		if current.AcademicWorkID != entry.AcademicWorkID {
			return nil
		}
		// A previous primary may still be attached as a supplement.
		document, err := paperlibrary.BibliographyDocument(tx, current)
		if err != nil || document != input.DocumentID {
			return err
		}
		var linked orm.AcademicWork
		if err := tx.Where("id=?", current.AcademicWorkID).Take(&linked).Error; err != nil {
			return err
		}
		m, err := paperlibrary.EffectiveMetadata(tx, current, linked)
		if err != nil {
			return err
		}
		if m.Identifiers != metadata.Identifiers {
			return nil
		}
		updated := m
		if current.Revision == initialRevision {
			updated = fillBibliographyMetadata(m, recognized)
			updated.Title, updated.Authors = m.Title, m.Authors
		}
		// A concurrent edit can change or clear one field. Fill the other only
		// if it still has the same unresolved source.
		if missingPdfTitle(metadata) && missingPdfTitle(m) && m.Title == metadata.Title && strings.TrimSpace(fromPDF.Title) != "" {
			updated.Title = fromPDF.Title
			updated.TitleSource = paperlibrary.MetadataSourcePDF
		}
		if authors := paperlibrary.TrimAuthors(fromPDF.Authors); missingPdfAuthors(metadata) && missingPdfAuthors(m) && len(authors) > 0 {
			updated.Authors = authors
			updated.AuthorsSource = paperlibrary.MetadataSourcePDF
		}
		if err := validateLibraryMetadata(&updated); err != nil {
			return err
		}
		if reflect.DeepEqual(updated, m) {
			return nil
		}
		if input.CopySHA256 != "" && input.CopyRevision == current.Revision && fromPDF.Kind == "paper" && fromPDF.Digest == input.CopySHA256 {
			if err := publishCopyIdentity(tx, input, &current, linked, &updated, fromPDF.Stamp, fromPDF.WorkInput); err != nil {
				return err
			}
		}
		fields := confirmedMetadata(updated)
		if current.ArxivVersion != "" && linked.ArxivIDBase == "" && updated.Identifiers.Arxiv != "" {
			fields = privateCopyMetadata(updated)
		}
		return tx.Model(&current).Updates(map[string]any{"metadata_json": fields, "arxiv_version": current.ArxivVersion, "revision": gorm.Expr("revision + 1"), "updated_at": time.Now().UTC()}).Error
	})
}

func BibliographyCompletion(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	dataset := strings.TrimSpace(r.URL.Query().Get("target_dataset_id"))
	paper := mux.Vars(r)["paper_id"]
	permission := acl.PermissionDatasetRead
	if r.Method == http.MethodPost {
		permission = acl.PermissionDatasetWrite
	}
	if dataset == "" || !doc.HasDatasetPermission(r, dataset, permission) {
		replyError(w, 403, "FORBIDDEN", "paper unavailable")
		return
	}
	db := store.DB().WithContext(r.Context())
	var entry orm.PaperLibraryEntry
	entryQuery := func() *gorm.DB { return db.Where("dataset_id=? AND id=? AND removed_at IS NULL", dataset, paper) }
	if err := entryQuery().Take(&entry).Error; err != nil {
		replyError(w, 404, "NOT_FOUND", "paper unavailable")
		return
	}
	document, err := paperlibrary.BibliographyDocument(db, entry)
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	if r.Method == http.MethodPost {
		if document == "" {
			replyError(w, 409, "PDF_REQUIRED", "paper has no PDF")
			return
		}
		err := store.DB().Transaction(func(tx *gorm.DB) error {
			_, err := asyncjob.EnqueueInTransaction(r.Context(), tx, asyncjob.EnqueueRequest{
				JobType: bibliographyCompletionJob, ResourceType: "paper_library_entry", ResourceID: paper,
				IdempotencyKey: bibliographyJobKey(dataset, paper, document),
				SkipSucceeded:  true, Payload: bibliographyCompletionInput{DatasetID: dataset, PaperID: paper, DocumentID: document},
				CreateUserID: user, CreateUserName: user, MaxAttempts: 3,
			})
			return err
		})
		if err != nil {
			replyError(w, 500, "QUEUE_FAILED", err.Error())
			return
		}
	}
	var latest orm.AsyncJob
	err = gorm.ErrRecordNotFound
	if document != "" {
		err = db.Where("job_type=? AND idempotency_key=?", bibliographyCompletionJob, bibliographyJobKey(dataset, paper, document)).
			Order("updated_at DESC,created_at DESC").Take(&latest).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ReplyOK(w, map[string]string{"status": "idle", "task_name": "补充完整题录"})
		return
	}
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	status := latest.Status
	if status == "succeeded" {
		// Refresh the entry after observing completion so even a polling request
		// that started during the worker transaction reads the saved fields.
		var linked orm.AcademicWork
		if err = entryQuery().Take(&entry).Error; err == nil {
			err = db.Where("id=?", entry.AcademicWorkID).Take(&linked).Error
		}
		if err != nil {
			replyLibraryError(w, err)
			return
		}
		metadata, err := paperlibrary.EffectiveMetadata(db, entry, linked)
		if err != nil {
			replyLibraryError(w, err)
			return
		}
		if bibliographyIncomplete(metadata) {
			status = "incomplete"
		}
	}
	common.ReplyOK(w, map[string]string{"status": status, "error": latest.ErrorMessage, "task_name": "补充完整题录"})
}
