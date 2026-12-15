package academic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/academic/arxivsource"
	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Fence every publication against the current durable job attempt.
func sourceJobFence(tx *gorm.DB, job asyncjob.Job, batchID string) error {
	var current orm.AsyncJob
	if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ? AND attempt_count = ?", job.ID, "running", job.AttemptCount).Take(&current).Error; e != nil {
		return e
	}
	var count int64
	if e := tx.Model(&orm.PaperImportBatch{}).Where("id = ? AND async_job_id = ? AND status <> ?", batchID, job.ID, "canceled").Count(&count).Error; e != nil {
		return e
	}
	if count != 1 {
		return errors.New("import attempt superseded")
	}
	return nil
}
func sourceItemUpdate(ctx context.Context, job asyncjob.Job, b orm.PaperImportBatch, itemID string, updates map[string]any) error {
	return common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		if e := sourceJobFence(tx, job, b.ID); e != nil {
			return e
		}
		updates["updated_at"] = time.Now().UTC()
		return tx.Model(&orm.PaperImportItem{}).Where("id = ? AND batch_id = ?", itemID, b.ID).Updates(updates).Error
	})
}
func completePresentImport(ctx context.Context, job asyncjob.Job, b orm.PaperImportBatch, item orm.PaperImportItem, workID, documentID string) error {
	if isLibraryPDFRequest(b) {
		if item.AcademicWorkID != workID {
			return paperlibrary.ErrConflict
		}
		if err := authorizeLibraryPDFWorker(ctx, b); err != nil {
			return err
		}
	}
	return common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		if isLibraryPDFRequest(b) {
			if _, err := lockSourceTarget(ctx, tx, sourceImportCaller(b), b.TargetDatasetID); err != nil {
				return err
			}
		}
		if e := sourceJobFence(tx, job, b.ID); e != nil {
			return e
		}
		if e := checkEnrichmentMembership(tx, b, item); e != nil {
			return e
		}
		if isLibraryPDFRequest(b) {
			if err := checkDetachedOriginal(tx, b.TargetDatasetID, documentID); err != nil {
				return err
			}
		}
		var d orm.Document
		var work orm.AcademicWork
		if e := tx.Where("id=? AND dataset_id=? AND deleted_at IS NULL", documentID, b.TargetDatasetID).Take(&d).Error; e != nil {
			return e
		}
		if e := tx.Where("id=?", workID).Take(&work).Error; e != nil {
			return e
		}
		var policy struct {
			FolderID string `json:"folder_id"`
		}
		if e := json.Unmarshal(b.PolicySnapshotJSON, &policy); e != nil {
			return e
		}
		var selected savedImportCandidate
		if err := json.Unmarshal(item.SelectedCandidateJSON, &selected); err != nil {
			return err
		}
		// A conversation selection may accept an existing equivalent original
		// from a different source. Keep that document's own verified metadata.
		if b.EntryType != "conversation_sources" {
			if err := bindVerifiedImportMetadata(tx, d, work, item.AcademicWorkID, selected); err != nil {
				return err
			}
		}
		id, e := registerRecognizedLibraryDocument(ctx, tx, d, work, !isMetadataEnrichmentBatch(b), policy.FolderID, item.ID, paperlibrary.ImportMethod(b.EntryType))
		if e != nil {
			return e
		}
		if isLibraryPDFRequest(b) {
			if err := requireAcquisitionBinding(tx, b, item, id, d.ID); err != nil {
				return err
			}
		}
		return tx.Model(&orm.PaperImportItem{}).Where("id=? AND batch_id=?", item.ID, b.ID).Updates(map[string]any{"academic_work_id": workID, "document_id": documentID, "library_paper_id": id, "status": presentImportStatus(b), "stage": "done", "error_code": "already_present", "updated_at": time.Now().UTC()}).Error
	})
}
func activeSourceDocuments(tx *gorm.DB, dataset string) *gorm.DB {
	return tx.Table("documents d").Where("d.dataset_id = ? AND d.deleted_at IS NULL", dataset)
}

func sourcePresentDocument(tx *gorm.DB, dataset, workID, hash string, pdfOnly bool, version ...string) (orm.Document, error) {
	var documents []orm.Document
	q := activeSourceDocuments(tx, dataset).Select("d.*")
	if pdfOnly {
		q = q.Where("d.document_type = ?", "PDF")
	}
	if hash != "" {
		q = q.Joins("JOIN uploaded_files uf ON uf.document_id = d.id AND uf.dataset_id = d.dataset_id").Where("uf.content_hash = ? AND uf.deleted_at IS NULL", hash)
	} else {
		q = q.Joins("JOIN academic_work_documents wd ON wd.document_id = d.id AND wd.dataset_id = d.dataset_id").Where("wd.academic_work_id = ?", workID)
	}
	if hash == "" && len(version) > 0 && version[0] != "" {
		q = q.Where("wd.source_version=?", version[0])
		if len(version) > 1 && version[1] != "" {
			q = q.Where("wd.source_provider=?", version[1])
		}
	}
	if err := q.Find(&documents).Error; err != nil {
		return orm.Document{}, err
	}
	for _, document := range documents {
		if paperlibrary.OriginalAvailable(document) {
			return document, nil
		}
	}
	return orm.Document{}, gorm.ErrRecordNotFound
}

// Recover the item receipt without submitting an already accepted parser task.
// Unknown remote outcomes remain retryable errors, never permission to resubmit.
func sourceImportTaskAccepted(ctx context.Context, document orm.Document, task orm.Task) (bool, error) {
	var control *struct {
		State          string `json:"task_state"`
		Submission     string `json:"market_submission"`
		PreviousTaskID string `json:"market_previous_task_id"`
	}
	if err := json.Unmarshal(task.Ext, &control); err != nil || control == nil {
		return false, errors.New("imported task metadata is unavailable; submission outcome requires verification")
	}
	if control.Submission == "retrying" && (task.LazyllmTaskID == "" || task.LazyllmTaskID == control.PreviousTaskID) {
		return false, errors.New("previous processing submission outcome requires verification")
	}
	raw := strings.ToUpper(strings.TrimSpace(control.State))
	if task.LazyllmTaskID != "" {
		_, observed, _, err := doc.ObserveDocumentProcessingDetails(ctx, store.DB(), store.LazyLLMDB(), document)
		if err != nil {
			return false, err
		}
		raw = strings.ToUpper(strings.TrimSpace(observed))
		if raw == "" || raw == "UNKNOWN" {
			return false, errors.New("remote processing submission outcome requires verification")
		}
	} else if control.Submission == "submitting" {
		return false, errors.New("processing submission outcome requires verification")
	}
	if raw == "" || raw == "CREATING" || raw == "UPLOADING" || raw == "UPLOADED" {
		return false, nil
	}
	switch doc.NormalizeTaskStateForUI(raw) {
	case "SUCCESS", "WORKING", "WAITING":
		return true, nil
	case "FAILED", "CANCELED":
		return false, nil
	default:
		return false, errors.New("processing submission outcome requires verification")
	}
}

// A retained document with a lost original keeps its history and display name.
// Give its replacement a free name instead of deleting or renaming that record.
func sourceImportFilename(tx *gorm.DB, dataset, parent, name string) (string, error) {
	var conflicts []orm.Document
	if err := tx.Where("dataset_id=? AND p_id=? AND display_name=? AND deleted_at IS NULL", dataset, parent, name).Find(&conflicts).Error; err != nil {
		return "", err
	}
	if len(conflicts) == 0 {
		return name, nil
	}
	for _, conflict := range conflicts {
		if paperlibrary.OriginalAvailable(conflict) {
			return name, nil // The ordinary document bridge owns live-name conflicts.
		}
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for index := 1; ; index++ {
		replacement := fmt.Sprintf("%s (recovered %d)%s", base, index, ext)
		var count int64
		if err := tx.Model(&orm.Document{}).Where("dataset_id=? AND p_id=? AND display_name=? AND deleted_at IS NULL", dataset, parent, replacement).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return replacement, nil
		}
	}
}

var errExternalCodeReference = errors.New("external code reference")

func handleImportBatchJob(ctx context.Context, job asyncjob.Job, reporter asyncjob.Reporter, b orm.PaperImportBatch, itemIDs []string) (result asyncjob.Result, jobErr error) {
	// A stale or manually requeued job must never turn a terminal local
	// save into a network request or mark the saved entries as failed.
	if isSaveOnlyBibliography(b) {
		return asyncjob.Result{Permanent: true, ErrorCode: "bibliography_save_only"}, errors.New("仅保存题录的批次不执行后台补全")
	}
	activeItems := func(db *gorm.DB) *gorm.DB {
		q := db.Where("batch_id=? AND status IN ?", b.ID, []string{"pending", "running"})
		if len(itemIDs) != 0 {
			q = q.Where("id IN ?", itemIDs)
		}
		return q
	}
	defer func() {
		if jobErr == nil {
			return
		}
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		persistErr := common.TransactionWithSQLiteBusyRetry(recovery, store.DB(), func(tx *gorm.DB) error {
			if e := sourceJobFence(tx, job, b.ID); e != nil {
				return e
			}
			if e := activeItems(tx.Model(&orm.PaperImportItem{})).Updates(map[string]any{"status": "failed", "error_code": "import_interrupted", "error_details_json": mustSourceJSON(map[string]string{"message": doc.SafeProcessingMessage(jobErr.Error())}), "updated_at": time.Now().UTC()}).Error; e != nil {
				return e
			}
			return tx.Model(&b).Updates(map[string]any{"status": "failed", "updated_at": time.Now().UTC()}).Error
		})
		jobErr = errors.Join(jobErr, persistErr)
	}()

	var items []orm.PaperImportItem
	if e := activeItems(store.DB().WithContext(ctx)).Order("created_at ASC").Find(&items).Error; e != nil {
		return asyncjob.Result{}, e
	}
	caller := sourceImportCaller(b)
	if b.EntryType != "conversation_sources" {
		var target orm.Dataset
		if err := store.DB().WithContext(ctx).Where("id = ? AND deleted_at IS NULL", b.TargetDatasetID).Take(&target).Error; err != nil {
			return asyncjob.Result{}, err
		}
		caller.TenantID = target.TenantID
	}
	if err := common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		if err := sourceJobFence(tx, job, b.ID); err != nil {
			return err
		}
		return tx.Model(&b).Updates(map[string]any{"status": "running", "updated_at": time.Now().UTC()}).Error
	}); err != nil {
		return asyncjob.Result{}, err
	}

	originals, err := doc.NewOriginalService(doc.OriginalServiceDeps{DB: store.DB()})
	if err != nil {
		return asyncjob.Result{}, err
	}
	var deferredIDs []string
	var retryAt time.Time
	for index, item := range items {
		if err = reporter.Heartbeat(ctx); err != nil {
			return asyncjob.Result{}, err
		}
		if err = sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"status": "running", "attempt_count": gorm.Expr("attempt_count + 1")}); err != nil {
			return asyncjob.Result{}, err
		}
		err = processImportItem(ctx, job, b, item, caller, originals)
		if ctx.Err() != nil {
			return asyncjob.Result{}, ctx.Err()
		}
		if errors.Is(err, errExternalCodeReference) {
			if e := sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"status": "skipped", "stage": "done", "error_code": "external_link"}); e != nil {
				return asyncjob.Result{}, e
			}
			err = nil
		}
		if err != nil {
			code := "import_failed"
			if item.ErrorCode == "already_present" {
				code = item.ErrorCode
			}
			var current orm.PaperImportItem
			if e := store.DB().WithContext(ctx).Where("id=?", item.ID).Take(&current).Error; e != nil {
				return asyncjob.Result{}, e
			}
			failure := importItemFailure(err, current)
			if code != "already_present" {
				code = failure.Code
			}
			status, stage := "failed", current.Stage
			if b.EntryType == "conversation_sources" && current.DocumentID == "" && current.AttemptCount == 1 &&
				(code == "provider_rate_limited" || code == "provider_unavailable") {
				due := time.Now().UTC().Add(10 * time.Second)
				if failure.RetryAt != nil && failure.RetryAt.After(due) {
					due = *failure.RetryAt
				}
				failure.RetryAt = &due
				if due.After(retryAt) {
					retryAt = due
				}
				deferredIDs = append(deferredIDs, item.ID)
				status, stage = "pending", "retry_wait"
			}
			if e := sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"status": status, "stage": stage, "error_code": code, "error_details_json": marshal(failure)}); e != nil {
				return asyncjob.Result{}, e
			}
		}
		if err = reporter.SetProgress(ctx, int64(index+1), int64(len(items))); err != nil {
			return asyncjob.Result{}, err
		}
	}
	summary := map[string]any{"batch_id": b.ID}
	err = common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		if e := sourceJobFence(tx, job, b.ID); e != nil {
			return e
		}
		var failed, completed, skipped int64
		if e := tx.Model(&orm.PaperImportItem{}).Where("batch_id = ? AND status = ?", b.ID, "failed").Count(&failed).Error; e != nil {
			return e
		}
		if e := tx.Model(&orm.PaperImportItem{}).Where("batch_id = ? AND status = ?", b.ID, "succeeded").Count(&completed).Error; e != nil {
			return e
		}
		if e := tx.Model(&orm.PaperImportItem{}).Where("batch_id = ? AND status = ?", b.ID, "skipped").Count(&skipped).Error; e != nil {
			return e
		}
		status := "succeeded"
		if len(deferredIDs) > 0 {
			deferred, err := asyncjob.EnqueueInTransaction(ctx, tx, asyncjob.EnqueueRequest{
				JobType: paperImportJobType, ResourceType: "paper_import_batch", ResourceID: b.ID, RunAt: retryAt,
				IdempotencyKey: "source-auto-retry:" + job.ID, CreateUserID: b.CreatedBy,
				Payload: paperImportPayload{BatchID: b.ID, UserID: b.CreatedBy, ItemIDs: deferredIDs},
			})
			if err != nil {
				return err
			}
			if err = tx.Model(&b).Update("async_job_id", deferred.ID).Error; err != nil {
				return err
			}
			status = "pending"
		} else if failed > 0 {
			status = "completed_with_errors"
		}
		if completed == 0 && failed > 0 && b.EntryType != "conversation_sources" {
			status = "failed"
		}
		summary["status"], summary["completed"], summary["failed"], summary["skipped"] = status, completed, failed, skipped
		return tx.Model(&b).Updates(map[string]any{"skipped_items": skipped, "status": status, "completed_items": completed, "failed_items": failed, "updated_at": time.Now().UTC()}).Error
	})
	if err == nil && summary["failed"].(int64) > 0 && b.EntryType != "conversation_sources" {
		return asyncjob.Result{ResultJSON: mustSourceJSON(summary), Permanent: true, ErrorCode: "import_failed"}, errors.New("one or more paper imports failed")
	}
	return asyncjob.Result{ResultJSON: mustSourceJSON(summary)}, err
}
func processImportItem(ctx context.Context, job asyncjob.Job, b orm.PaperImportBatch, item orm.PaperImportItem, caller doc.DatasetCatalogCaller, originals *doc.OriginalService) error {
	requestedPDF := isLibraryPDFRequest(b)
	if requestedPDF {
		if job.CreateUserID != b.CreatedBy {
			return errors.New("任务与请求账号不一致")
		}
		if err := authorizeLibraryPDFWorker(ctx, b); err != nil {
			return err
		}
		caller = sourceImportCaller(b)
	}
	ctx, err := prepareSourceTarget(ctx, caller, b.TargetDatasetID)
	if err != nil {
		return err
	}
	if isMetadataEnrichmentBatch(b) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if err := checkEnrichmentMembership(store.DB().WithContext(ctx), b, item); err != nil {
			return err
		}
		if item.DocumentID == "" {
			var candidate FulltextCandidate
			if err := json.Unmarshal(item.SelectedCandidateJSON, &candidate); err != nil {
				return err
			}
			existing, err := sourcePresentDocument(store.DB().WithContext(ctx), b.TargetDatasetID, item.AcademicWorkID, "", true, candidate.Version, candidate.SourceProvider)
			if err == nil {
				return completePresentImport(ctx, job, b, item, item.AcademicWorkID, existing.ID)
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err := enrichBibliographyItem(ctx, job, b, &item, caller); err != nil {
				return err
			}
		}
	}
	if item.Stage == "reparse" {
		svc, e := doc.NewResourceService(doc.ResourceServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
		if e != nil {
			return e
		}
		result, e := svc.Reparse(ctx, doc.ResourceOperationContext{Caller: caller, OperationKey: "source-reparse:" + sourceHash([]string{job.ID, item.ID})}, doc.ReparseDocumentsRequest{KnowledgeBaseID: b.TargetDatasetID, DocumentIDs: []string{item.DocumentID}})
		if e != nil {
			return e
		}
		for _, receipt := range result.Items {
			if receipt.Error != nil {
				return fmt.Errorf("document reparse failed: %s", receipt.Error.Message)
			}
			code := ""
			if item.ErrorCode == "already_present" {
				code = item.ErrorCode
			}
			return sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"status": "succeeded", "stage": "processing", "document_task_id": receipt.TaskID, "error_code": code, "error_details_json": json.RawMessage("{}")})
		}
		return errors.New("missing reparse receipt")
	}
	var selected savedImportCandidate
	if err = json.Unmarshal(item.SelectedCandidateJSON, &selected); err != nil {
		return err
	}
	if item.DocumentID == "" && b.EntryType == "conversation_sources" && !isMetadataEnrichmentBatch(b) {
		if err := prepareConversationImportCandidate(ctx, job, b, &item, selected, originals); err != nil {
			return err
		}
		if item.Stage == "done" {
			return nil
		}
	}
	if item.DocumentID == "" {
		if err := resolveImportCandidate(ctx, job, b, &item); err != nil {
			return err
		}
		if err = json.Unmarshal(item.SelectedCandidateJSON, &selected); err != nil {
			return err
		}
	}
	var importGuard *arxivImportGuard
	if err = sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"stage": "validate"}); err != nil {
		return err
	}
	if item.DocumentID == "" && selected.SourceProvider == "arxiv" {
		urls, e := canonicalPaperURLs(selected.FulltextCandidate)
		if e != nil {
			return e
		}
		identifier, e := arxivsource.Parse(urls[0])
		if e != nil {
			return e
		}
		var identity orm.AcademicWork
		if e = store.DB().WithContext(ctx).Where("id=?", item.AcademicWorkID).Take(&identity).Error; e != nil {
			return e
		}
		if identity.ArxivIDBase != "" && identity.ArxivIDBase != identifier.BaseID {
			return errors.New("work identity conflict")
		}
		guard, e := lockArxivImport(ctx, store.DB(), identifier.BaseID)
		if e != nil {
			return e
		}
		defer guard.release()
		importGuard = guard
		ctx = guard.ctx
		if selected.VerifiedPaper == nil || selected.VerifiedPaper.SourceVersion == "" {
			metadata, e := lookupImportArxiv(ctx, urls[0])
			if e != nil {
				return e
			}
			ref := PaperRef{PaperID: item.AcademicWorkID, Title: metadata.Title, Abstract: &metadata.Abstract, Authors: metadata.Authors, Year: metadata.Year, Venue: metadata.Venue, DOI: metadata.DOI, ArxivID: metadata.BaseID, SourceProvider: "arxiv", SourceVersion: metadata.Version, PDFURL: metadata.PDFURL}
			selected.VerifiedPaper = &ref
			selected.URL = metadata.PDFURL
			selected.Version = metadata.Version
			item.SelectedCandidateJSON = marshal(selected)
			if e = sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"selected_candidate_json": item.SelectedCandidateJSON}); e != nil {
				return e
			}
		}
	}
	pdfOnly := b.EntryType == "conversation_sources" || requestedPDF
	var metadata WorkInput
	if selected.VerifiedPaper != nil {
		metadata, err = verifiedImportMetadata(selected, item.AcademicWorkID)
		if err != nil {
			return err
		}
	}
	if item.DocumentID == "" {
		presentWork, presentDocument, err := findEquivalentPresentWork(ctx, store.DB(), item.AcademicWorkID, b.TargetDatasetID, pdfOnly, selected.Version, selected.SourceProvider)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			associateReferencesWithWork(ctx, item.ReferenceIDsJSON, presentWork.ID, "presence")
			return completePresentImport(ctx, job, b, item, presentWork.ID, presentDocument.DocumentID)
		}
	}
	var bound doc.OriginalImportResult
	// Resume a committed document after interruption, never acquire a second copy.
	if item.DocumentID != "" {
		if err = store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", item.DocumentID, b.TargetDatasetID).Take(&bound.Document).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return doc.ErrImportedDocumentUnavailable
			}
			return err
		}
		if !paperlibrary.OriginalAvailable(bound.Document) {
			return doc.ErrImportedDocumentUnavailable
		}
		if err = store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND doc_id = ? AND deleted_at IS NULL", item.DocumentTaskID, b.TargetDatasetID, bound.Document.ID).Take(&bound.Task).Error; err != nil {
			return err
		}
		if selected.VerifiedPaper != nil {
			err = common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
				if err := sourceJobFence(tx, job, b.ID); err != nil {
					return err
				}
				var work orm.AcademicWork
				if err := tx.Where("id=?", item.AcademicWorkID).Take(&work).Error; err != nil {
					return err
				}
				return bindVerifiedImportMetadata(tx, bound.Document, work, item.AcademicWorkID, selected)
			})
			if err != nil {
				return err
			}
		}
		accepted, e := sourceImportTaskAccepted(ctx, bound.Document, bound.Task)
		if e != nil {
			return e
		}
		if accepted {
			return sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"status": "succeeded", "stage": "processing", "error_code": "", "error_details_json": json.RawMessage("{}")})
		}
	} else {
		existing, e := sourcePresentDocument(store.DB().WithContext(ctx), b.TargetDatasetID, item.AcademicWorkID, "", pdfOnly, selected.Version, selected.SourceProvider)
		if e == nil {
			return completePresentImport(ctx, job, b, item, item.AcademicWorkID, existing.ID)
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var candidate FulltextCandidate
		if e = json.Unmarshal(item.SelectedCandidateJSON, &candidate); e != nil {
			return e
		}
		if err = sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"stage": "download"}); err != nil {
			return err
		}
		if requestedPDF {
			if e := authorizeLibraryPDFWorker(ctx, b); e != nil {
				return e
			}
			if e := checkEnrichmentMembership(store.DB().WithContext(ctx), b, item); e != nil {
				return e
			}
		}
		var original doc.OriginalRef
		if selected.ConversationOriginal != nil {
			original, e = acquireSavedConversationOriginal(ctx, originals, caller, b, selected)
		} else {
			original, e = acquireImportOriginal(ctx, originals, caller, selected)
		}
		if e != nil {
			return e
		}
		defer func() { _ = originals.ReleaseOriginal(context.WithoutCancel(ctx), caller, original.FileRef) }()
		if pdfOnly && original.ContentType != "application/pdf" {
			return errors.New("paper source did not return a PDF original")
		}
		if selected.ExpectedHash != "" && original.ContentSHA256 != selected.ExpectedHash {
			return errors.New("verified PDF content changed; refresh import preview")
		}
		if selected.SourceType == "published_pdf" {
			pages, err := verifyConversationOriginal(ctx, originals, caller, original)
			if err != nil {
				return err
			}
			if !paperResourceOpeningMatches(*selected.VerifiedPaper, pages[0].Text, "") {
				return errPaperSelectionUnconfirmed
			}
		}
		var work orm.AcademicWork
		if e = store.DB().WithContext(ctx).Where("id = ?", item.AcademicWorkID).Take(&work).Error; e != nil {
			return e
		}
		title := strings.TrimSpace(firstNonEmpty(metadata.Title, work.CanonicalTitle))
		if candidate.SourceProvider == "arxiv" {
			title += " (" + work.ArxivIDBase + candidate.Version + ")"
		} else if candidate.Version != "" {
			title += " (" + candidate.SourceProvider + " " + candidate.Version + ")"
		}
		if title == "" {
			title = work.ArxivIDBase
		}
		tags := []string{"paper"}
		if candidate.SourceProvider == "web" {
			tags = []string{"reference", "web"}
		}
		policy := "skip_same_content"
		if candidate.Version != "" {
			policy = "ask"
		}
		if err = sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"stage": "save"}); err != nil {
			return err
		}
		name, e := sourceImportFilename(store.DB().WithContext(ctx), b.TargetDatasetID, b.TargetPID, safePaperFilename(title)+filepath.Ext(original.Filename))
		if e != nil {
			return e
		}
		prepared, e := originals.PrepareOriginalBinding(ctx, caller, doc.ImportOriginalRequest{FileRef: original.FileRef, DatasetID: b.TargetDatasetID, ParentID: b.TargetPID, DisplayName: name, DataSourceType: "ACADEMIC_PROVIDER", Tags: tags, ConflictPolicy: policy})
		if e != nil {
			return e
		}
		committed := false
		defer func() {
			if !committed || bound.Skipped {
				_ = originals.CleanupPreparedBinding(prepared)
			}
		}()
		if requestedPDF {
			if e := authorizeLibraryPDFWorker(ctx, b); e != nil {
				return e
			}
		}
		ctx, e = doc.PrepareResourceAuthorization(ctx, caller, append(prepared.AuthorizationRequests(), doc.ResourceAuthorizationRequest{DatasetID: b.TargetDatasetID, Action: acl.PermissionDatasetWrite}))
		if e != nil {
			return e
		}
		e = store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if importGuard != nil {
				if e := importGuard.check(); e != nil {
					return e
				}
			}
			if _, e := lockSourceTarget(ctx, tx, caller, b.TargetDatasetID); e != nil {
				return e
			}
			if e := sourceJobFence(tx, job, b.ID); e != nil {
				return e
			}
			if e := checkEnrichmentMembership(tx, b, item); e != nil {
				return e
			}
			var current orm.PaperImportItem
			if e := tx.Where("id = ?", item.ID).Take(&current).Error; e != nil {
				return e
			}
			if current.DocumentID != "" {
				return errors.New("document already bound by a newer attempt")
			}
			existing, e := sourcePresentDocument(tx, b.TargetDatasetID, item.AcademicWorkID, "", pdfOnly, selected.Version, selected.SourceProvider)
			if errors.Is(e, gorm.ErrRecordNotFound) && candidate.Version == "" {
				existing, e = sourcePresentDocument(tx, b.TargetDatasetID, item.AcademicWorkID, original.ContentSHA256, pdfOnly)
			}
			if e == nil {
				bound = doc.OriginalImportResult{Document: existing, ContentSHA256: original.ContentSHA256, Skipped: true}
			} else if errors.Is(e, gorm.ErrRecordNotFound) {
				bound, e = originals.BindOriginalTx(ctx, tx, caller, prepared)
				if e != nil {
					return e
				}
			} else {
				return e
			}
			now := time.Now().UTC()
			version := candidate.Version
			versionKind := "unknown"
			if candidate.SourceProvider == "arxiv" {
				versionKind = "preprint"
			}
			link := orm.AcademicWorkDocument{
				AcademicWorkID: item.AcademicWorkID, DatasetID: b.TargetDatasetID, DocumentID: bound.Document.ID,
				VersionKind: versionKind, SourceVersion: version, SourceProvider: candidate.SourceProvider,
				SourceLocator: firstNonEmpty(original.FinalURL, candidate.URL), ContentSHA256: original.ContentSHA256,
				MatchMethod: "import", MatchConfidence: 1, IsPreferredVersion: true, CreatedAt: now, UpdatedAt: now,
			}
			if e = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link).Error; e != nil {
				return e
			}

			if e = bindVerifiedImportMetadata(tx, bound.Document, work, item.AcademicWorkID, selected); e != nil {
				return e
			}

			var policy struct {
				FolderID string `json:"folder_id"`
			}
			if e = json.Unmarshal(b.PolicySnapshotJSON, &policy); e != nil {
				return e
			}
			libraryID, e := registerRecognizedLibraryDocument(ctx, tx, bound.Document, work, !isMetadataEnrichmentBatch(b), policy.FolderID, item.ID, paperlibrary.ImportMethod(b.EntryType))
			if e != nil {
				return e
			}
			if requestedPDF {
				if err := requireAcquisitionBinding(tx, b, item, libraryID, bound.Document.ID); err != nil {
					return err
				}
			}
			updates := map[string]any{"document_id": bound.Document.ID, "document_task_id": bound.Task.ID, "content_sha256": original.ContentSHA256, "stage": "processing", "updated_at": now, "library_paper_id": libraryID}
			if bound.Skipped {
				updates["error_code"] = "already_present"
				updates["status"] = presentImportStatus(b)
				updates["stage"] = "done"
			}
			return tx.Model(&orm.PaperImportItem{}).Where("id = ?", item.ID).Updates(updates).Error
		})
		if e != nil {
			return e
		}
		committed = true
		associateReferencesWithWork(ctx, item.ReferenceIDsJSON, item.AcademicWorkID, "import")
		if bound.Skipped {
			return nil
		}
	}
	bound = originals.SubmitOriginalProcessing(ctx, caller, bound)
	if bound.SubmissionStatus == "failed" {
		return fmt.Errorf("document processing submission failed: %s", bound.SubmissionError)
	}
	return sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"status": "succeeded", "stage": "processing", "error_code": "", "error_details_json": bibliographyDiagnostics(b, item)})
}

func presentImportStatus(b orm.PaperImportBatch) string {
	if b.EntryType == "conversation_sources" || isLibraryPDFRequest(b) {
		return "succeeded"
	}
	return "skipped"
}

// Both entrypoints normalize missing reference candidates before the shared worker.
func resolveImportCandidate(ctx context.Context, job asyncjob.Job, b orm.PaperImportBatch, item *orm.PaperImportItem) error {
	var candidate savedImportCandidate
	if err := json.Unmarshal(item.SelectedCandidateJSON, &candidate); err != nil {
		return err
	}
	if candidate.URL != "" {
		return nil
	}
	if b.EntryType == "conversation_sources" {
		var work orm.AcademicWork
		if err := store.DB().WithContext(ctx).Where("id=?", item.AcademicWorkID).Take(&work).Error; err != nil {
			return err
		}
		if work.DOINormalized == "" {
			return errors.New("DOI metadata is missing")
		}
		if err := sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"stage": "resolve"}); err != nil {
			return err
		}
		doi := work.DOINormalized
		if candidate.Requested != nil && candidate.Requested.DOI != "" {
			doi = candidate.Requested.DOI
		}
		found := lookupSelectedDOIPDF(ctx, b.CreatedBy, doi, work.CanonicalTitle, candidate.Requested)
		if found.Candidate == nil {
			if found.Err != nil {
				failure := importFailure(found.Err, "resolve", false)
				if found.Retryable || failure.Code == "provider_rate_limited" || failure.Code == "provider_unavailable" || failure.Code == "provider_authorization_failed" {
					return found.Err
				}
				return fmt.Errorf("%w: %v", errFulltextUnavailable, found.Err)
			}
			if len(found.Warnings) > 0 {
				return fmt.Errorf("%w: %s", errFulltextUnavailable, strings.Join(found.Warnings, "; "))
			}
			return errFulltextUnavailable
		}
		ref := paperRef(work)
		ref.SourceProvider, ref.SourceVersion, ref.PDFURL = found.Candidate.SourceProvider, found.Candidate.Version, found.Candidate.URL
		item.SelectedCandidateJSON = marshal(savedImportCandidate{FulltextCandidate: *found.Candidate, VerifiedPaper: &ref, Requested: candidate.Requested})
		return sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"selected_candidate_json": item.SelectedCandidateJSON, "stage": "acquire"})
	}
	var ids []string
	if json.Unmarshal(item.ReferenceIDsJSON, &ids) != nil || len(ids) == 0 {
		return errors.New("reference metadata is missing")
	}
	var ref orm.AcademicReference
	if err := store.DB().WithContext(ctx).Where("id = ?", ids[0]).Take(&ref).Error; err != nil {
		return err
	}
	if ref.DOINormalized != "" && !strings.Contains(strings.ToLower(ref.RawText), "arxiv") {
		ref.ArxivIDBase = ""
		if ref.ResolvedWorkID != "" {
			if err := store.DB().WithContext(ctx).Model(&orm.AcademicWork{}).Where("id = ?", ref.ResolvedWorkID).Updates(map[string]any{"arxiv_id_base": "", "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
	}
	work, _, _, err := resolveReferenceWithExternal(ctx, store.DB().WithContext(ctx), &ref, true)
	if err != nil {
		return err
	}
	candidates := candidatesForWork(work)
	if len(candidates) == 0 {
		pageURL := extractReferenceURL(ref.RawText)
		if pageURL == "" {
			return errors.New("no downloadable reference resource was found")
		}
		if isGitHubReferenceURL(pageURL) {
			return fmt.Errorf("%w: %s", errExternalCodeReference, pageURL)
		}
		candidates = []FulltextCandidate{{URL: pageURL, SourceType: "reference_page", SourceProvider: "web", ExpectedMIME: "text/html"}}
	}
	item.AcademicWorkID = work.ID
	verified := paperRef(work)
	verified.SourceProvider, verified.SourceVersion, verified.PDFURL = candidates[0].SourceProvider, candidates[0].Version, candidates[0].URL
	selected := savedImportCandidate{FulltextCandidate: candidates[0]}
	if candidates[0].SourceType != "reference_page" {
		selected.VerifiedPaper = &verified
	}
	item.SelectedCandidateJSON, err = json.Marshal(selected)
	if err != nil {
		return err
	}
	return sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"academic_work_id": item.AcademicWorkID, "selected_candidate_json": item.SelectedCandidateJSON, "stage": "acquire"})
}

// The paper cache owns identity/version reuse; OriginalService owns bytes and binding.
func acquireImportOriginal(ctx context.Context, originals *doc.OriginalService, caller doc.DatasetCatalogCaller, selected savedImportCandidate) (doc.OriginalRef, error) {
	if selected.SourceProvider != "arxiv" {
		if officialArxivID(selected.URL) != "" {
			return withArxivSource(ctx, func() (doc.OriginalRef, error) {
				return acquireCandidateOriginal(ctx, originals, caller, selected.FulltextCandidate)
			})
		}
		return acquireCandidateOriginal(ctx, originals, caller, selected.FulltextCandidate)
	}
	if selected.VerifiedPaper == nil {
		return doc.OriginalRef{}, errors.New("verified arXiv metadata required")
	}
	path, _, err := acquireCachedPDFLocked(ctx, caller.UserID, *selected.VerifiedPaper, func(ctx context.Context, c FulltextCandidate) (string, int64, error) {
		type download struct {
			path string
			size int64
		}
		f, err := withArxivSource(ctx, func() (download, error) {
			path, size, err := acquirePDF(ctx, caller.UserID, c)
			return download{path, size}, err
		})
		return f.path, f.size, err
	})
	if err != nil {
		return doc.OriginalRef{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return doc.OriginalRef{}, err
	}
	defer file.Close()
	return originals.AcquireOriginal(ctx, caller, doc.AcquireOriginalRequest{Filename: "paper.pdf", ContentType: "application/pdf", Reader: file, FinalURL: selected.VerifiedPaper.PDFURL})
}

// All completion paths preserve the selected source snapshot and manual corrections.
func bindVerifiedImportMetadata(tx *gorm.DB, document orm.Document, work orm.AcademicWork, selectedWorkID string, selected savedImportCandidate) error {
	if selected.VerifiedPaper == nil {
		return nil
	}
	metadata, err := verifiedImportMetadata(selected, selectedWorkID)
	if err != nil {
		return err
	}
	if paperlibrary.IdentityConflict(paperlibrary.WorkMetadata(work).Identifiers, paperlibrary.Identifiers{DOI: metadata.DOI, Arxiv: metadata.ArxivID}) {
		return errors.New("verified paper identity conflict")
	}
	var link orm.AcademicWorkDocument
	if err := tx.Where("dataset_id=? AND document_id=? AND academic_work_id=?", document.DatasetID, document.ID, work.ID).Take(&link).Error; err != nil {
		return err
	}
	if link.SourceProvider != selected.SourceProvider || link.SourceVersion != selected.Version {
		return errors.New("verified paper source version conflict")
	}
	if err := bindImportedPaper(tx, document, work); err != nil {
		return err
	}
	return tx.Model(&orm.AcademicDocumentState{}).Where("document_id=? AND manual=?", document.ID, false).Update("metadata_json", marshal(metadata)).Error
}
