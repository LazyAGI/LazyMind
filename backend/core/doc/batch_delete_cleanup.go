package doc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/store"

	"gorm.io/gorm"
)

const batchCleanupJob = "document.batch_delete.cleanup"

func init() { asyncjob.Register(batchCleanupJob, runBatchCleanup) }

// No file paths or credentials in the queue. A retry must still prove ownership
// using the retired rows, and use exactly the original KB and Worker request.
type batchCleanup struct {
	Tenant    string                    `json:"tenant_id"`
	Dataset   string                    `json:"dataset_id"`
	Documents []string                  `json:"document_ids"`
	Uploads   []string                  `json:"upload_ids"`
	Request   externalDeleteDocsRequest `json:"request"`
	Deadline  time.Time                 `json:"deadline"`
}

func enqueueBatchCleanup(tx *gorm.DB, ds orm.Dataset, user string, ids []string, remote map[string]string, bindings map[string][]string) error {
	p := batchCleanup{Tenant: ds.TenantID, Dataset: ds.ID, Documents: ids, Deadline: time.Now().UTC().Add(24 * time.Hour)}
	p.Request.KbID = firstNonEmpty(ds.KbID, ds.ID)
	p.Request.IdempotencyKey = newDocID()
	for _, id := range ids {
		p.Uploads = append(p.Uploads, bindings[id]...)
		p.Request.DocIDs = append(p.Request.DocIDs, remote[id])
	}
	if err := p.validate(tx); err != nil {
		return err
	}
	if err := rejectExternalPublications(tx, ds.ID, p.Request.DocIDs); err != nil {
		return err
	}
	_, err := asyncjob.EnqueueInTransaction(tx.Statement.Context, tx, asyncjob.EnqueueRequest{
		JobType: batchCleanupJob, ResourceType: "dataset", ResourceID: ds.ID, CreateUserID: user, MaxAttempts: 12,
		IdempotencyKey: p.Request.IdempotencyKey, Payload: p,
	})
	return err
}

func (p batchCleanup) validate(db *gorm.DB) error {
	conflict := resourceErr("CONFLICT", "文档索引归属已变化或存在重复引用，请核对资料库")
	var ds orm.Dataset
	if err := db.Select("id", "tenant_id", "kb_id").Where("id=? AND deleted_at IS NULL", p.Dataset).Take(&ds).Error; err != nil {
		return err
	}
	if ds.TenantID != p.Tenant || ds.KbID != strings.TrimSpace(ds.KbID) || firstNonEmpty(ds.KbID, ds.ID) != p.Request.KbID {
		return conflict
	}
	// Legacy datasets may use the dataset ID as a fallback KB ID.
	// Refuse ambiguous ownership, even if the other library is not visible to the caller.
	var others int64
	if err := db.Model(&orm.Dataset{}).Where("id<>? AND deleted_at IS NULL AND (TRIM(kb_id)=? OR (id=? AND TRIM(COALESCE(kb_id,''))=''))", p.Dataset, p.Request.KbID, p.Request.KbID).Count(&others).Error; err != nil {
		return err
	}
	if others != 0 {
		return conflict
	}
	var rows []orm.Document
	if err := db.Select("id", "lazyllm_doc_id").Where("dataset_id=? AND id IN ? AND deleted_at IS NOT NULL", p.Dataset, p.Documents).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(p.Documents) {
		return conflict
	}
	known := map[string]string{}
	for _, row := range rows {
		known[row.ID] = strings.TrimSpace(row.LazyllmDocID)
	}
	unique := map[string]bool{}
	for i, id := range p.Documents {
		ref := p.Request.DocIDs[i]
		if ref == "" || known[id] != ref || unique[ref] {
			return conflict
		}
		unique[ref] = true
	}
	var live int64
	if err := db.Model(&orm.Document{}).Where("dataset_id=? AND deleted_at IS NULL AND (TRIM(lazyllm_doc_id) IN ? OR id IN ?)", p.Dataset, p.Request.DocIDs, p.Request.DocIDs).Count(&live).Error; err != nil {
		return err
	}
	if live != 0 {
		return conflict
	}
	return nil
}

func runBatchCleanup(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (asyncjob.Result, error) {
	var p batchCleanup
	if err := json.Unmarshal(job.PayloadJSON, &p); err != nil || len(p.Documents) == 0 || len(p.Documents) != len(p.Request.DocIDs) || p.Dataset == "" || p.Dataset != job.ResourceID || p.Request.IdempotencyKey == "" || time.Now().After(p.Deadline) {
		return asyncjob.Result{Permanent: true}, errors.New("删除清理任务失效，已保留原件")
	}
	db := store.DB().WithContext(ctx)
	if err := p.validate(db); err != nil {
		return asyncjob.Result{}, err
	}
	done, err := confirmBatchDeletion(ctx, p.Request)
	if err != nil {
		return asyncjob.Result{}, err
	}
	if !done {
		return asyncjob.Result{DeferAttempt: true, RetryAt: time.Now().Add(15 * time.Second)}, errors.New("等待索引删除完成")
	}
	if len(p.Uploads) == 0 {
		return asyncjob.Result{}, nil
	}
	if err := p.validate(db); err != nil {
		return asyncjob.Result{}, err
	}
	var uploads []orm.UploadedFile
	for batch := range slices.Chunk(p.Uploads, 500) {
		var rows []orm.UploadedFile
		if err := db.Where("tenant_id=? AND dataset_id=? AND deleted_at IS NOT NULL AND document_id IN ? AND upload_file_id IN ?", p.Tenant, p.Dataset, p.Documents, batch).Find(&rows).Error; err != nil {
			return asyncjob.Result{}, err
		}
		if len(rows) != len(batch) {
			return asyncjob.Result{}, errors.New("原件绑定已变化，已停止清理")
		}
		uploads = append(uploads, rows...)
	}
	external := map[string]string{}
	for i, id := range p.Documents {
		external[id] = p.Request.DocIDs[i]
	}
	return asyncjob.Result{}, cleanupExclusiveBatchOriginals(ctx, db, p.Tenant, p.Dataset, uploads, external)
}

// The Worker caches each idempotent response. DELETING is an acknowledgement,
// not completion. The exact task, KB, document and operation must all agree.
func confirmBatchDeletion(ctx context.Context, req externalDeleteDocsRequest) (bool, error) {
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				DocID     string `json:"doc_id"`
				TaskID    string `json:"task_id"`
				Accepted  bool   `json:"accepted"`
				Status    string `json:"status"`
				ErrorCode string `json:"error_code"`
			} `json:"items"`
		} `json:"data"`
	}
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/delete")
	if err := common.ApiPost(ctx, url, req, nil, &resp, 15*time.Second); err != nil {
		return false, err
	}
	invalid := errors.New("索引服务未确认删除全部文档，已保留原件")
	if resp.Code != 200 || len(resp.Data.Items) != len(req.DocIDs) {
		return false, invalid
	}
	expected := map[string]bool{}
	for _, id := range req.DocIDs {
		expected[id] = true
	}
	pending := map[string]string{}
	var ids []string
	for _, item := range resp.Data.Items {
		if !expected[item.DocID] || !item.Accepted || item.ErrorCode != "" {
			return false, invalid
		}
		delete(expected, item.DocID)
		switch item.Status {
		case "DELETED", "CANCELED": // Worker purges a canceled, never-indexed upload before returning.
		case "DELETING":
			if item.TaskID == "" || pending[item.TaskID] != "" {
				return false, invalid
			}
			ids = append(ids, item.TaskID)
			pending[item.TaskID] = item.DocID
		default:
			return false, invalid
		}
	}
	lazy := store.LazyLLMDB()
	if lazy == nil {
		return false, invalid
	}
	if len(ids) > 0 {
		var tasks []readonlyorm.LazyLLMDocServiceTaskRow
		if err := lazy.WithContext(ctx).Where("task_id IN ?", ids).Find(&tasks).Error; err != nil {
			return false, err
		}
		for _, task := range tasks {
			if pending[task.TaskID] == "" || pending[task.TaskID] != task.DocID || task.KbID != req.KbID || task.TaskType != "DOC_DELETE" {
				return false, invalid
			}
			switch task.Status {
			case "DELETED":
				delete(pending, task.TaskID)
			case "DELETING", "WAITING", "WORKING":
			default:
				return false, invalid
			}
		}
		if len(pending) > 0 {
			return false, nil
		}
	}
	// DOC_DELETE also covers unbinding a single algorithm. In addition the
	// Worker publishes DELETED before it removes the document association.
	// This check applies even to immediate DELETED and CANCELED replies.
	var live int64
	if err := lazy.WithContext(ctx).Model(&readonlyorm.LazyLLMKBDocRow{}).Where("kb_id=? AND doc_id IN ?", req.KbID, req.DocIDs).Count(&live).Error; err != nil {
		return false, err
	}
	return live == 0, nil
}

// Worker copies may share a file even if Core never published a matching
// document. Ignore orphan document metadata, which the Worker retains after
// deletion. Inspect all live KBs, including ones the original user cannot see.
func cleanupExclusiveBatchOriginals(ctx context.Context, db *gorm.DB, tenant, dataset string, uploads []orm.UploadedFile, external map[string]string) error {
	if len(uploads) == 0 {
		return nil
	}
	lazy := store.LazyLLMDB()
	if lazy == nil {
		return errors.New("无法核对原件引用，已保留原件")
	}
	lazy = lazy.WithContext(ctx)
	shared := map[string]bool{}
	if len(external) > 0 {
		ids := make([]string, 0, len(external))
		for _, id := range external {
			ids = append(ids, id)
		}
		var refs []string
		if err := lazy.Model(&readonlyorm.LazyLLMKBDocRow{}).Where("doc_id IN ?", ids).Pluck("doc_id", &refs).Error; err != nil {
			return err
		}
		for _, id := range refs {
			shared[id] = true
		}
	}
	candidates := make(map[string]orm.UploadedFile, len(uploads))
	for _, u := range uploads {
		if !shared[external[u.DocumentID]] && batchUploadID.FindString(u.UploadFileID) == u.UploadFileID && u.UploadFileID != "" {
			candidates[u.UploadFileID] = u
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	refs := lazy.Model(&readonlyorm.LazyLLMKBDocRow{}).Select("doc_id")
	rows, err := lazy.Model(&readonlyorm.LazyLLMDocRow{}).Select("path").Where("doc_id IN (?) AND path LIKE ?", refs, "%upload_%").Rows()
	if err != nil {
		return err
	}
	// Match the unique directory token instead of the configured root: Core
	// and the Worker may see different bind mount prefixes and filenames.
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		for _, id := range batchUploadID.FindAllString(path, -1) {
			delete(candidates, id)
		}
		if len(candidates) == 0 {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	eligible := make([]orm.UploadedFile, 0, len(candidates))
	for _, u := range candidates {
		eligible = append(eligible, u)
	}
	return cleanupBatchOriginals(ctx, db, tenant, dataset, eligible)
}
