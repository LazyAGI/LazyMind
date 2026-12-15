package academic

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
)

type libraryPDFRequest struct {
	Source       string `json:"source_dataset_id"`
	Document     string `json:"document_id"`
	Target       string `json:"target_dataset_id"`
	SHA256       string `json:"source_sha256,omitempty"`
	Version      string `json:"source_version,omitempty"`
	Confirmed    bool   `json:"confirmed,omitempty"`
	AllowVariant bool   `json:"allow_variant,omitempty"`
	Key          string `json:"idempotency_key,omitempty"`
}

type libraryPDFResult struct {
	Status       string `json:"status"`
	Name         string `json:"name"`
	SHA256       string `json:"source_sha256"`
	Version      string `json:"source_version"`
	Size         int64  `json:"size"`
	PaperID      string `json:"paper_id,omitempty"`
	DocumentID   string `json:"document_id,omitempty"`
	BatchID      string `json:"batch_id,omitempty"`
	MatchedTitle string `json:"matched_title,omitempty"`
	Message      string `json:"message"`
}

type libraryPDFTarget struct {
	ID        string `json:"dataset_id"`
	Name      string `json:"display_name"`
	Creator   string `json:"creator"`
	Owner     bool   `json:"is_owner"`
	ShareType string `json:"share_type"`
}

func ListLibraryPDFTargets(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	c := sourceCaller(r)
	// Keep the picker read-only. The general catalog includes statistics,
	// which can trigger legacy graph conversion even for an unselected library.
	db := store.DB().WithContext(r.Context())
	tenant := strings.TrimSpace(c.TenantID)
	if tenant == "" {
		tenant = "default"
	}
	var ids []string
	if err := db.Model(&orm.Dataset{}).Where("scene='academic_papers' AND deleted_at IS NULL AND COALESCE(NULLIF(TRIM(tenant_id),''),'default')=?", tenant).
		Order("display_name,id").Pluck("id", &ids).Error; err != nil {
		replyLibraryPDFError(w, err)
		return
	}
	targets := []libraryPDFTarget{}
	for _, id := range ids {
		ds, e := doc.ResolveResourceDataset(r.Context(), db, c, id, acl.PermissionDatasetUpload)
		if e != nil {
			var access *doc.ResourceError
			if errors.As(e, &access) && (access.Code == "FORBIDDEN" || access.Code == "NOT_FOUND") {
				continue
			}
			replyLibraryPDFError(w, e)
			return
		}
		var ext struct {
			Prebuilt bool `json:"prebuilt_market"`
		}
		_ = json.Unmarshal(ds.Ext, &ext)
		if ds.Scene == "academic_papers" && !ext.Prebuilt {
			targets = append(targets, libraryPDFTarget{ID: id, Name: ds.DisplayName, Creator: ds.CreateUserName, Owner: ds.CreateUserID == user, ShareType: "SHARE_TYPE_UNSPECIFIED"})
		}
	}
	common.ReplyJSON(w, map[string]any{"items": targets})
}

func PreviewLibraryPDF(w http.ResponseWriter, r *http.Request) { handleLibraryPDF(w, r, false) }
func ImportLibraryPDF(w http.ResponseWriter, r *http.Request)  { handleLibraryPDF(w, r, true) }

func handleLibraryPDF(w http.ResponseWriter, r *http.Request, commit bool) {
	if _, ok := requireUser(w, r); !ok {
		return
	}
	var req libraryPDFRequest
	if !parseJSON(r, &req) || !paperlibrary.ValidID(req.Source) || !paperlibrary.ValidID(req.Document) || !paperlibrary.ValidID(req.Target) || req.Source == req.Target {
		replyError(w, 422, "INVALID_REQUEST", "请选择普通资料库中的一个 PDF 和目标论文集")
		return
	}
	if commit {
		digest, err := hex.DecodeString(req.SHA256)
		if err != nil || len(digest) != 32 || !req.Confirmed || strings.TrimSpace(req.Version) == "" || len(req.Version) > 255 || strings.TrimSpace(req.Key) == "" || len(req.Key) > 128 || req.Key != strings.TrimSpace(req.Key) {
			replyError(w, 422, "INVALID_REQUEST", "请先核对并确认这份 PDF")
			return
		}
	}
	ctx, c, db := r.Context(), sourceCaller(r), store.DB()
	// Distinguish a whole-library permission change from one missing document.
	// CopyPaperSource also resolves both ACLs under the transaction locks.
	if _, err := doc.ResolveResourceDataset(ctx, db, c, req.Source, acl.PermissionDatasetRead); err != nil {
		replyError(w, 403, "SOURCE_DATASET_FORBIDDEN", "来源资料库不可用或无读取权限")
		return
	}
	if _, err := doc.ResolveResourceDataset(ctx, db, c, req.Target, acl.PermissionDatasetUpload); err != nil {
		replyError(w, 403, "TARGET_DATASET_FORBIDDEN", "目标论文集不可用或无上传权限")
		return
	}
	var out libraryPDFResult
	var err error
	if commit {
		out, err = submitLibraryPDF(ctx, db, c, req)
	} else {
		var src doc.PaperSourcePDF
		src, err = doc.InspectPaperSource(ctx, db, c, req.Source, req.Document, req.Target)
		if err == nil {
			out, err = matchLibraryPDF(db.WithContext(ctx), req, src)
		}
	}
	if err != nil {
		replyLibraryPDFError(w, err)
		return
	}
	common.ReplyJSON(w, out)
}

func replyLibraryPDFError(w http.ResponseWriter, err error) {
	var resource *doc.ResourceError
	var mutation *libraryMutationError
	if errors.As(err, &mutation) {
		replyError(w, mutation.Status, mutation.Code, mutation.Message)
		return
	}
	if errors.As(err, &resource) {
		switch resource.Code {
		case "NOT_FOUND":
			replyError(w, 404, "NOT_FOUND", "原件不可用或已删除")
			return
		case "FORBIDDEN":
			replyError(w, 403, "FORBIDDEN", "当前无权复制此原件")
			return
		case "INVALID_ARGUMENT":
			replyError(w, 422, "PDF_REQUIRED", "请选择普通资料库中可读取的 PDF 原件")
			return
		case "SOURCE_CHANGED", "CONFLICT":
			replyError(w, 409, "SOURCE_CHANGED", "原件或资料库已变化，请重新核对")
			return
		}
	}
	replyError(w, 503, "IMPORT_UNAVAILABLE", "暂时无法确认添加结果，请稍后重试")
}
func pdfCopyConflict(code, message string) error {
	return &libraryMutationError{Status: 409, Code: code, Message: message}
}

// A matching filename is a warning only. Only a usable, active target
// attachment with identical bytes can satisfy a request for an original.
func matchLibraryPDF(tx *gorm.DB, req libraryPDFRequest, src doc.PaperSourcePDF) (libraryPDFResult, error) {
	out := libraryPDFResult{Status: "ready", Name: src.Name, Size: src.Size, SHA256: src.SHA256, Version: src.Version, Message: "可添加独立 PDF"}
	// An unconverted archive must be opened through the normal library path
	// first. Otherwise presence checks could miss every legacy attachment.
	var legacy int64
	if err := tx.Table("paper_libraries p").Where("p.dataset_id=? AND NOT EXISTS (SELECT 1 FROM paper_library_legacy_states s WHERE s.dataset_id=p.dataset_id AND s.migrated_at IS NOT NULL)", req.Target).Count(&legacy).Error; err != nil {
		return out, err
	}
	if legacy > 0 {
		return out, pdfCopyConflict("CONFLICT", "请先打开目标论文集完成旧资料读取，再重新核对")
	}
	var rows []struct {
		ID, PaperID, Name string
		Ext               []byte
	}
	// Preserve the original basename for comparison even after display-title edits.
	names := []string{strings.ToLower(src.Name)}
	if src.OriginalName != "" && !strings.EqualFold(src.Name, src.OriginalName) {
		names = append(names, strings.ToLower(src.OriginalName))
	}
	matches := tx.Session(&gorm.Session{NewDB: true}).Where("l.content_sha256=? OR u.content_hash=? OR LOWER(a.name) IN ? OR LOWER(d.display_name) IN ? OR LOWER(d.ext ->> 'original_filename') IN ?", src.SHA256, src.SHA256, names, names, names)
	for _, name := range names {
		matches = matches.Or("i.presence_snapshot_json ->> 'original_name_hash'=?", sourceHash(name))
		if id, _ := NormalizeArxivID(name); id != "" {
			pattern := "%" + id + "%"
			matches = matches.Or("w.arxiv_id_base=? OR e.metadata_json -> 'identifiers' ->> 'arxiv'=? OR LOWER(a.name) LIKE ? OR LOWER(d.ext ->> 'original_filename') LIKE ?", id, id, pattern, pattern)
		}
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		if stem != "" {
			matches = matches.Or("LOWER(e.metadata_json ->> 'title')=? OR w.normalized_title=?", stem, NormalizeTitle(stem))
		}
	}
	// When an ordinary document already has a verified work use it only as a
	// warning. No metadata, identifiers or personal state transfer across libraries.
	matches = matches.Or("e.academic_work_id IN (?)", tx.Model(&orm.AcademicWorkDocument{}).Select("academic_work_id").Where("dataset_id=? AND document_id=? AND content_sha256=?", req.Source, req.Document, src.SHA256))
	base := tx.Table("paper_library_attachments a").Select("d.id,a.paper_id,a.name,d.ext").
		Joins("JOIN paper_library_entries e ON e.dataset_id=a.dataset_id AND e.id=a.paper_id AND e.removed_at IS NULL").
		Joins("LEFT JOIN academic_works w ON w.id=e.academic_work_id").
		Joins("LEFT JOIN paper_import_items i ON i.id=a.import_item_id AND i.document_id=a.document_id").
		Joins("JOIN documents d ON d.dataset_id=a.dataset_id AND d.id=a.document_id AND d.deleted_at IS NULL").
		Joins("LEFT JOIN academic_work_documents l ON l.dataset_id=a.dataset_id AND l.document_id=a.document_id").
		Joins("LEFT JOIN uploaded_files u ON u.dataset_id=a.dataset_id AND u.document_id=a.document_id AND u.deleted_at IS NULL").
		Where("a.dataset_id=? AND a.kind='pdf' AND a.detached_at IS NULL", req.Target).
		Order("a.created_at,a.id").Session(&gorm.Session{})
	// Some legacy attachments have no digest on either record. A matching
	// byte count alone is neither a duplicate nor a warning. Limit disk reads
	// to this narrow fallback and verify the original for every exact match.
	missingDigest := base.Where("COALESCE(l.content_sha256,'')='' AND COALESCE(u.content_hash,'')='' AND CAST(d.ext ->> 'file_size' AS TEXT)=?", strconv.FormatInt(src.Size, 10))
	checked := map[string]bool{}
	for pass, query := range []*gorm.DB{base.Where(matches), missingDigest} {
		rows = nil
		if err := query.Scan(&rows).Error; err != nil {
			return out, err
		}
		for _, row := range rows {
			if checked[row.ID] {
				continue
			}
			checked[row.ID] = true
			file := orm.Document{ID: row.ID, DatasetID: req.Target, Ext: row.Ext}
			if paperlibrary.OriginalAvailable(file) && documentFileHash(file) == src.SHA256 {
				out.Status, out.Message = "already_present", "论文集中已有相同 PDF，已跳过"
				out.PaperID, out.DocumentID, out.MatchedTitle = row.PaperID, row.ID, row.Name
				return out, nil
			}
			if pass == 0 {
				out.Status, out.Message, out.MatchedTitle = "variant", "可能重复，文件内容或编码不同，请确认是否独立添加", row.Name
			}
		}
	}
	return out, nil
}

type libraryPDFReceipt struct {
	RequestHash string           `json:"library_pdf_request_hash"`
	Result      libraryPDFResult `json:"library_pdf_result"`
}

func submitLibraryPDF(ctx context.Context, db *gorm.DB, c doc.DatasetCatalogCaller, req libraryPDFRequest) (libraryPDFResult, error) {
	var out libraryPDFResult
	var originalNameHash string
	// Share the idempotency namespace with other academic import endpoints.
	guard, err := lockArxivImport(ctx, db, "request:"+c.UserID+":"+req.Key)
	if err != nil {
		return out, err
	}
	defer guard.release()
	hash := sourceHash(req)
	check := func(tx *gorm.DB, src doc.PaperSourcePDF) (bool, error) {
		originalNameHash = sourceHash(strings.ToLower(src.OriginalName))
		var previous orm.PaperImportBatch
		err := tx.Where("created_by=? AND idempotency_key=?", c.UserID, req.Key).Take(&previous).Error
		if err == nil {
			var saved libraryPDFReceipt
			if previous.TargetDatasetID != req.Target || json.Unmarshal(previous.PolicySnapshotJSON, &saved) != nil || saved.RequestHash != hash || saved.Result.BatchID != previous.ID {
				return false, pdfCopyConflict("IDEMPOTENCY_CONFLICT", "这次确认与先前的请求不同，请重新核对")
			}
			out = saved.Result
			return true, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		out, err = matchLibraryPDF(tx, req, src)
		if err != nil {
			return false, err
		}
		if out.Status == "variant" && !req.AllowVariant {
			return false, pdfCopyConflict("VARIANT_CONFIRMATION_REQUIRED", "可能已有相同论文，请确认是否独立添加")
		}
		if out.Status == "already_present" {
			return true, saveLibraryPDFReceipt(tx, c, req, &out, orm.PaperImportItem{Status: "skipped", ResultKind: "already_present"})
		}
		return false, nil
	}
	commit := func(tx *gorm.DB, bound doc.OriginalImportResult) error {
		if bound.ContentSHA256 != req.SHA256 || bound.Document.DatasetID != req.Target || bound.Skipped {
			return pdfCopyConflict("CONFLICT", "复制结果与确认内容不一致")
		}
		// A filename cannot establish academic identity. Use an independent work;
		// no submitted IDs or identifiers can replace or restore another membership.
		now := time.Now().UTC()
		title := strings.TrimSpace(strings.TrimSuffix(out.Name, filepath.Ext(out.Name)))
		if title == "" {
			title = out.Name
		}
		draft := paperlibrary.Paper{ID: uuid.NewString(), Source: "local", Tags: []string{}, Metadata: paperlibrary.Metadata{Title: title, TitleSource: paperlibrary.MetadataSourceFilename, Authors: []string{}, AuthorsSource: paperlibrary.MetadataSourceMissing}}
		if err := validateLibraryMetadata(&draft.Metadata); err != nil {
			return err
		}
		work, err := resolveLibraryWork(tx.Statement.Context, tx, req.Target, draft.ID, draft.Metadata)
		if err != nil {
			return err
		}
		entry, err := importedLibraryEntry(tx.Statement.Context, tx, req.Target, work, &draft, "", "upload", false)
		if err != nil {
			return err
		}
		if entry.ID != draft.ID || entry.RemovedAt != nil {
			return pdfCopyConflict("CONFLICT", "目标条目已变化，请重新核对")
		}
		link := orm.AcademicWorkDocument{AcademicWorkID: work.ID, DatasetID: req.Target, DocumentID: bound.Document.ID, SourceProvider: "upload", ContentSHA256: bound.ContentSHA256, MatchMethod: "manual", MatchConfidence: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&link).Error; err != nil {
			return err
		}
		if err := bindImportedPaper(tx, bound.Document, work); err != nil {
			return err
		}
		item := orm.PaperImportItem{ID: uuid.NewString(), PresenceSnapshotJSON: marshal(map[string]string{"original_name_hash": originalNameHash}), AcademicWorkID: work.ID, DocumentTaskID: bound.Task.ID, Status: "succeeded", ResultKind: "imported"}
		out.Status, out.Message = "imported", "已保存独立 PDF，题录将在后台尝试补全"
		out.PaperID, out.DocumentID = entry.ID, bound.Document.ID
		if err := saveLibraryPDFReceipt(tx, c, req, &out, item); err != nil {
			return err
		}
		paperID, err := registerRecognizedLibraryDocument(tx.Statement.Context, tx, bound.Document, work, false, "", item.ID, "upload")
		if err != nil {
			return err
		}
		if paperID != entry.ID {
			return pdfCopyConflict("CONFLICT", "附件身份不一致")
		}
		var current orm.PaperLibraryEntry
		if err := tx.Select("revision").Where("dataset_id=? AND id=?", req.Target, entry.ID).Take(&current).Error; err != nil {
			return err
		}
		return queueBibliographyCompletion(tx.Statement.Context, tx, bibliographyCompletionInput{DatasetID: req.Target, PaperID: entry.ID, DocumentID: bound.Document.ID, CopySHA256: bound.ContentSHA256, CopyRevision: current.Revision}, c.UserID, c.UserName)
	}
	err = doc.CopyPaperSource(guard.ctx, db, c, req.Source, req.Document, req.Target, req.SHA256, req.Version, check, commit)
	return out, err
}

func saveLibraryPDFReceipt(tx *gorm.DB, c doc.DatasetCatalogCaller, req libraryPDFRequest, out *libraryPDFResult, item orm.PaperImportItem) error {
	now := time.Now().UTC()
	out.BatchID = uuid.NewString()
	batch := orm.PaperImportBatch{ID: out.BatchID, CreatedBy: c.UserID, TargetDatasetID: req.Target, EntryType: "pdf_upload", Status: "succeeded", IdempotencyKey: req.Key, TotalItems: 1, CompletedItems: 1,
		SourceContextJSON: marshal(map[string]string{"file_name": out.Name}), SourceDocumentIDsJSON: marshal([]string{}), PolicySnapshotJSON: marshal(libraryPDFReceipt{sourceHash(req), *out}), CreatedAt: now, UpdatedAt: now}
	if item.Status == "skipped" {
		batch.SkippedItems = 1
		batch.CompletedItems = 0
	}
	if err := tx.Create(&batch).Error; err != nil {
		return err
	}
	if item.ID == "" {
		item.ID = uuid.NewString()
	}
	item.BatchID, item.DocumentID, item.LibraryPaperID, item.Stage = batch.ID, out.DocumentID, out.PaperID, "original_saved"
	item.ContentSHA256, item.TitleSnapshot = req.SHA256, out.Name
	if len(item.PresenceSnapshotJSON) == 0 {
		item.PresenceSnapshotJSON = marshal(map[string]string{})
	}
	item.ReferenceIDsJSON, item.SelectedCandidateJSON, item.ErrorDetailsJSON = marshal([]string{}), marshal(map[string]string{"source_provider": "local"}), marshal(map[string]string{})
	item.CreatedAt, item.UpdatedAt = now, now
	return tx.Create(&item).Error
}
