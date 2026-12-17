package academic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
)

type libraryAcquirePDFRequest struct {
	Revision int64  `json:"revision"`
	Key      string `json:"idempotency_key"`
}

func AcquireLibraryPDF(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, ok := requireUser(w, r); !ok {
		return
	}
	dataset := r.URL.Query().Get("target_dataset_id")
	paper := mux.Vars(r)["library_paper_id"]
	var input libraryAcquirePDFRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if !paperlibrary.ValidID(dataset) || len(r.URL.Query()["target_dataset_id"]) != 1 || !paperlibrary.ValidID(paper) ||
		dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Revision < 1 || input.Key == "" || strings.TrimSpace(input.Key) != input.Key || len(input.Key) > 128 || strings.ContainsAny(input.Key, "\x00\n\r") {
		replyError(w, 400, "INVALID_REQUEST", "请指定目标论文库、论文、当前修订号和请求标识")
		return
	}
	batch, err := queueLibraryPDF(r.Context(), sourceCaller(r), dataset, paper, input)
	if err != nil {
		var resource *doc.ResourceError
		if errors.As(err, &resource) && (resource.Code == "FORBIDDEN" || resource.Code == "NOT_FOUND") {
			replyError(w, 403, "TARGET_DATASET_FORBIDDEN", "没有目标论文库的编辑权限")
			return
		}
		replyLibraryError(w, err)
		return
	}
	common.ReplyJSON(w, map[string]string{"batch_id": batch.ID, "status": batch.Status})
}

// Unlike an explicit bibliography import, a request on an existing row must
// never create, restore, or change its membership, even after a delayed retry.
func queueLibraryPDF(ctx context.Context, caller doc.DatasetCatalogCaller, dataset, paper string, input libraryAcquirePDFRequest) (orm.PaperImportBatch, error) {
	var batch orm.PaperImportBatch
	guard, err := lockArxivImport(ctx, store.DB(), "request:"+caller.UserID+":"+input.Key)
	if err != nil {
		return batch, err
	}
	defer guard.release()
	ctx, err = prepareSourceTarget(guard.ctx, caller, dataset)
	if err != nil {
		return batch, err
	}
	hash := sourceHash([]any{"acquire_pdf", dataset, paper, input.Revision})
	replay := errors.New("replay existing PDF receipt")
	err = common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		batch = orm.PaperImportBatch{}
		ds, err := lockSourceTarget(ctx, tx, caller, dataset)
		if err != nil {
			return err
		}
		if ds.Scene != "academic_papers" {
			return invalidLibraryMutation("PAPER_LIBRARY_REQUIRED", "目标资料库不是论文库")
		}
		var entry orm.PaperLibraryEntry
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND removed_at IS NULL", dataset, paper).Take(&entry).Error; err != nil {
			return err
		}
		err = tx.Where("created_by=? AND idempotency_key=?", caller.UserID, input.Key).Take(&batch).Error
		if err == nil {
			if batch.TargetDatasetID != dataset || !isLibraryPDFRequest(batch) || sourcePolicy(batch).RequestHash != hash {
				return &libraryMutationError{409, "IDEMPOTENCY_CONFLICT", "请求标识已用于其他操作"}
			}
			// Replay remains valid after the worker advances the revision. Roll back
			// the dataset locking update so a duplicate POST has no write side effect.
			return replay
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if entry.Revision != input.Revision {
			return paperlibrary.ErrConflict
		}
		if err = eligibleLibraryPDF(tx, entry); err != nil {
			return err
		}
		if err = checkActiveLibraryPDF(tx, entry, ""); err != nil {
			return err
		}
		var work orm.AcademicWork
		if err = tx.Where("id=?", entry.AcademicWorkID).Take(&work).Error; err != nil {
			return err
		}
		meta, err := paperlibrary.EffectiveMetadata(tx, entry, work)
		if err != nil {
			return err
		}
		if err = validateLibraryMetadata(&meta); err != nil {
			return err
		}
		candidate := FulltextCandidate{}
		if meta.Identifiers.Arxiv != "" && entry.ArxivVersion != "" {
			if !arxivVersionOnlyPattern.MatchString(entry.ArxivVersion) {
				return invalidLibraryMutation("INVALID_REQUEST", "请先核对 arXiv 版本")
			}
			candidate.Version, candidate.SourceProvider = entry.ArxivVersion, "arxiv"
		}
		if err := checkDetachedAcquisition(tx, dataset, entry.AcademicWorkID, candidate); err != nil {
			return err
		}
		now := time.Now().UTC()
		batch = orm.PaperImportBatch{
			ID: uuid.NewString(), TargetDatasetID: dataset, CreatedBy: caller.UserID, IdempotencyKey: input.Key, EntryType: "bibliography",
			Status: "pending", TotalItems: 1, CreatedAt: now, UpdatedAt: now,
			SourceContextJSON: marshal(map[string]string{"title": meta.Title}), SourceDocumentIDsJSON: marshal([]string{}),
			PolicySnapshotJSON: marshal(map[string]any{"acquire_pdf": true, "request_hash": hash, "tenant_id": caller.TenantID, "paper_ids": []string{entry.ID}, "folder_id": entry.FolderID, "revision": entry.Revision, "work_id": entry.AcademicWorkID}),
		}
		item := orm.PaperImportItem{
			ID: uuid.NewString(), BatchID: batch.ID, LibraryPaperID: entry.ID, AcademicWorkID: entry.AcademicWorkID, TitleSnapshot: meta.Title,
			Status: "pending", Stage: "metadata", ResultKind: "enrichment", ReferenceIDsJSON: marshal([]string{}), SelectedCandidateJSON: marshal(candidate),
			PresenceSnapshotJSON: marshal(map[string]string{"acquire_revision": strconv.FormatInt(entry.Revision, 10)}), ErrorDetailsJSON: marshal(map[string]any{}), CreatedAt: now, UpdatedAt: now,
		}
		if err = tx.Create(&batch).Error; err != nil {
			return err
		}
		if err = tx.Create(&item).Error; err != nil {
			return err
		}
		queued, err := asyncjob.EnqueueInTransaction(ctx, tx, asyncjob.EnqueueRequest{JobType: paperImportJobType, ResourceType: "paper_import_batch", ResourceID: batch.ID, IdempotencyKey: "paper-import:" + batch.ID, Payload: paperImportPayload{BatchID: batch.ID, UserID: caller.UserID, UserName: caller.UserName}, CreateUserID: caller.UserID, CreateUserName: caller.UserName})
		if err != nil {
			return err
		}
		if err = guard.check(); err != nil {
			return err
		}
		batch.AsyncJobID = queued.ID
		return tx.Model(&batch).Update("async_job_id", queued.ID).Error
	})
	if errors.Is(err, replay) {
		err = nil
	}
	return batch, err
}

func isLibraryPDFRequest(b orm.PaperImportBatch) bool {
	if b.EntryType != "bibliography" {
		return false
	}
	var p struct {
		Acquire bool `json:"acquire_pdf"`
	}
	return json.Unmarshal(b.PolicySnapshotJSON, &p) == nil && p.Acquire
}

func checkActiveLibraryPDF(tx *gorm.DB, entry orm.PaperLibraryEntry, except string) error {
	var count int64
	err := tx.Table("paper_import_items i").Joins("JOIN paper_import_batches b ON b.id=i.batch_id").
		Where("b.target_dataset_id=? AND b.id<>? AND (i.library_paper_id=? OR i.academic_work_id=?)", entry.DatasetID, except, entry.ID, entry.AcademicWorkID).
		Where("b.status IN ? AND i.status IN ?", []string{"pending", "running"}, []string{"pending", "running"}).Count(&count).Error
	if err != nil {
		return err
	}
	if count > 0 {
		return &libraryMutationError{409, "PDF_ACQUISITION_ACTIVE", "这篇论文已有任务，请在通知中查看进度"}
	}
	return nil
}

// An unavailable primary is still an existing designation. Do not silently
// substitute a supplement or bypass a conflict displayed by the library.
func eligibleLibraryPDF(tx *gorm.DB, entry orm.PaperLibraryEntry) error {
	var conflict int64
	if err := tx.Table("paper_library_attachments a").
		Joins("LEFT JOIN academic_document_states s ON s.dataset_id=a.dataset_id AND s.document_id=a.document_id").
		Where("a.dataset_id=? AND a.paper_id=? AND a.detached_at IS NULL AND (a.kind='pdf' OR a.is_primary=? OR (s.paper_id<>'' AND s.paper_id<>?))", entry.DatasetID, entry.ID, true, entry.AcademicWorkID).
		Count(&conflict).Error; err != nil {
		return err
	}
	if conflict != 0 {
		return &libraryMutationError{409, "PAPER_ATTACHMENT_CONFLICT", "已有 PDF 或附件关联冲突，请先核对附件"}
	}
	var work orm.AcademicWork
	if err := tx.Select("metadata_provenance_json").Where("id=?", entry.AcademicWorkID).Take(&work).Error; err != nil {
		return err
	}
	var origin struct {
		Private bool `json:"legacy_private_identity"`
	}
	if json.Unmarshal(work.ProvenanceJSON, &origin) != nil || origin.Private {
		return &libraryMutationError{409, "PAPER_IDENTITY_CONFLICT", "请先核对题录标识"}
	}
	return nil
}

// Workers do not inherit the browser authority. Refresh the actual account and
// ensure it can still edit this exact library before performing external IO.
func authorizeLibraryPDFWorker(ctx context.Context, b orm.PaperImportBatch) error {
	identity, err := common.GetCurrentIdentity(ctx, b.CreatedBy)
	if err != nil || identity.TenantID != sourcePolicy(b).TenantID || identity.Role != "admin" && !slices.Contains(identity.Permissions, "*") && (!slices.Contains(identity.Permissions, "document.read") || !slices.Contains(identity.Permissions, "document.write")) {
		return errors.New("账号或资料库权限已变化，请重新登录后再试")
	}
	ds, err := doc.ResolveResourceDataset(ctx, store.DB(), sourceImportCaller(b), b.TargetDatasetID, acl.PermissionDatasetWrite)
	if err != nil || ds.Scene != "academic_papers" {
		return errors.New("目标论文库已不可编辑")
	}
	return nil
}

// The worker may fill gaps twice (identification, then metadata lookup).
// Advance its fence only in the same transactions as its own successful edits.
// A user edit, removal/restoration or competing upload invalidates the request.
func advanceAcquisitionRevision(item *orm.PaperImportItem, revision int64) error {
	var values map[string]json.RawMessage
	if json.Unmarshal(item.PresenceSnapshotJSON, &values) != nil || values == nil {
		return paperlibrary.ErrConflict
	}
	values["acquire_revision"] = marshal(strconv.FormatInt(revision, 10))
	item.PresenceSnapshotJSON = marshal(values)
	return nil
}

func checkAcquisitionEntry(tx *gorm.DB, b orm.PaperImportBatch, item orm.PaperImportItem, entry orm.PaperLibraryEntry) error {
	var policy struct {
		PaperIDs []string `json:"paper_ids"`
	}
	if json.Unmarshal(b.PolicySnapshotJSON, &policy) != nil || len(policy.PaperIDs) != 1 || policy.PaperIDs[0] != entry.ID || item.BatchID != b.ID {
		return paperlibrary.ErrConflict
	}
	if item.DocumentID != "" {
		return requireAcquisitionBinding(tx, b, item, entry.ID, item.DocumentID)
	}
	var snapshot struct {
		Revision string `json:"acquire_revision"`
	}
	if json.Unmarshal(item.PresenceSnapshotJSON, &snapshot) != nil || snapshot.Revision != strconv.FormatInt(entry.Revision, 10) {
		return paperlibrary.ErrConflict
	}
	return eligibleLibraryPDF(tx, entry)
}

// General imports can discover an equivalent work or an old detached file.
// For an explicit request, neither is a successful association with this row.
func requireAcquisitionBinding(tx *gorm.DB, b orm.PaperImportBatch, item orm.PaperImportItem, paper, document string) error {
	if paper != item.LibraryPaperID || paper == "" || document == "" {
		return paperlibrary.ErrConflict
	}
	var count int64
	err := tx.Table("paper_library_attachments a").
		Joins("JOIN documents d ON d.id=a.document_id AND d.dataset_id=a.dataset_id AND d.deleted_at IS NULL").
		Where("a.dataset_id=? AND a.paper_id=? AND a.document_id=? AND a.kind='pdf' AND a.detached_at IS NULL AND a.is_primary=?", b.TargetDatasetID, paper, document, true).
		Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("PDF 未关联到指定题录，请先核对附件")
	}
	return nil
}

const reassociationRequired = "PDF_REASSOCIATION_REQUIRED"

var errDetachedAcquisition = &libraryMutationError{http.StatusConflict, reassociationRequired, "原件已解除关联，请在论文详情中使用“添加 PDF”手动重新关联。"}

// Mirror the worker's version and provider selection. A detached upload
// must not prevent looking up a different, explicitly requested edition.
func checkDetachedAcquisition(tx *gorm.DB, dataset, work string, candidate FulltextCandidate) error {
	document, err := sourcePresentDocument(tx, dataset, work, "", true, candidate.Version, candidate.SourceProvider)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return checkDetachedOriginal(tx, dataset, document.ID)
}

func checkDetachedOriginal(tx *gorm.DB, dataset, document string) error {
	var count int64
	if err := tx.Model(&orm.PaperLibraryAttachment{}).Where("dataset_id=? AND document_id=? AND detached_at IS NOT NULL", dataset, document).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return errDetachedAcquisition
	}
	return nil
}

func recheckLibraryPDFRetry(ctx context.Context, tx *gorm.DB, b orm.PaperImportBatch, caller doc.DatasetCatalogCaller) error {
	ds, err := lockSourceTarget(ctx, tx, caller, b.TargetDatasetID)
	if err != nil {
		return err
	}
	if ds.Scene != "academic_papers" || sourcePolicy(b).TenantID != caller.TenantID {
		return paperlibrary.ErrConflict
	}
	var item orm.PaperImportItem
	if err := tx.Where("batch_id=?", b.ID).Take(&item).Error; err != nil {
		return err
	}
	if err := checkEnrichmentMembership(tx, b, item); err != nil {
		return err
	}
	if item.ErrorCode == reassociationRequired {
		return errDetachedAcquisition
	}
	if item.DocumentID == "" {
		var candidate FulltextCandidate
		if err := json.Unmarshal(item.SelectedCandidateJSON, &candidate); err != nil {
			return err
		}
		if err := checkDetachedAcquisition(tx, b.TargetDatasetID, item.AcademicWorkID, candidate); err != nil {
			return err
		}
	}
	return checkActiveLibraryPDF(tx, orm.PaperLibraryEntry{DatasetID: b.TargetDatasetID, ID: item.LibraryPaperID, AcademicWorkID: item.AcademicWorkID}, b.ID)
}
