package doc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/store"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const documentCopyJob = "document.copy"

func init() { asyncjob.Register(documentCopyJob, runDocumentCopy) }

type copyDestination struct {
	target             orm.Dataset
	sourceKB, targetKB string
	rows               []orm.Document
	digest             string
}

type copyPayload struct {
	Deadline                                                       time.Time
	Dataset, Task, Target, Parent, Source, Tenant, Digest, Attempt string
	Items                                                          []transferItem
}

type copyState struct {
	taskExt
	Attempt  string        `json:"copy_attempt,omitempty"`
	Receipts []copyReceipt `json:"copy_receipts,omitempty"`
}

func withCopyAccess(ctx context.Context, caller DatasetCatalogCaller, task orm.Task, tree bool, apply func(*gorm.DB, copyDestination) error) error {
	requests := []ResourceAuthorizationRequest{{task.DatasetID, acl.PermissionDatasetUpload}, {task.TargetDatasetID, acl.PermissionDatasetUpload}}
	return withDocumentAccess(ctx, store.DB(), caller, requests, func(tx *gorm.DB, datasets map[string]orm.Dataset) error {
		source, target := datasets[task.DatasetID], datasets[task.TargetDatasetID]
		var parent orm.Document
		if task.TargetPID != "" {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND deleted_at IS NULL", target.ID, task.TargetPID).Take(&parent).Error; err != nil || !isFolderLikeDocument(parent) {
				return errors.New("复制目标文件夹不可用")
			}
		}
		var root orm.Document
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND deleted_at IS NULL", source.ID, task.DocID).Take(&root).Error; err != nil {
			return errors.New("复制源文档不可用")
		}
		d := copyDestination{target: target, sourceKB: firstNonEmpty(source.KbID, source.ID), targetKB: firstNonEmpty(target.KbID, target.ID), rows: []orm.Document{root}}
		if tree && isFolderLikeDocument(root) {
			rows, err := readDocumentSubtree(tx, source.ID, root.ID)
			if err != nil {
				return err
			}
			if err := lockDocumentMembership(tx, source.ID, rows); err != nil {
				return err
			}
			d.rows = rows
		}
		d.digest = resourceHash([]any{d.sourceKB, d.targetKB, parent.ID, parent.PID, parent.ResourceVersion, d.rows})
		return apply(tx, d)
	})
}

func readCopyState(tx *gorm.DB, task orm.Task) (copyState, error) {
	var current orm.Task
	var state copyState
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND dataset_id=? AND doc_id=? AND target_dataset_id=? AND target_pid=? AND task_type=? AND deleted_at IS NULL", task.ID, task.DatasetID, task.DocID, task.TargetDatasetID, task.TargetPID, TaskTypeCopy).Take(&current).Error
	if err != nil {
		return state, err
	}
	if len(current.Ext) > 0 {
		err = json.Unmarshal(current.Ext, &state)
	}
	return state, err
}

func saveCopyState(tx *gorm.DB, task orm.Task, state copyState) error {
	r := tx.Model(&orm.Task{}).Where("id=? AND dataset_id=? AND deleted_at IS NULL", task.ID, task.DatasetID).Updates(map[string]any{"ext": mustJSON(state), "updated_at": time.Now().UTC()})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errors.New("复制任务已失效")
	}
	return nil
}

func (p copyPayload) targetID(source string) string {
	return "doc_" + resourceHash([]string{p.Attempt, source})[:32]
}

func startCopyTasksInternal(r *http.Request, dataset string, ids []string) ([]StartTaskResult, error) {
	caller, err := resolveDatasetCatalogCallerFromRequest(r)
	if err != nil {
		return nil, err
	}
	var results []StartTaskResult
	for _, id := range ids {
		var task orm.Task
		result := StartTaskResult{TaskID: id, Status: "FAILED", SubmitStatus: "REJECTED"}
		if err := store.DB().WithContext(r.Context()).Where("id=? AND dataset_id=? AND task_type=? AND deleted_at IS NULL", id, dataset, TaskTypeCopy).Take(&task).Error; err != nil {
			result.Message = "复制任务不存在"
		} else {
			result.DocumentID, result.DisplayName = task.DocID, task.DisplayName
			if err := queueDocumentCopy(r.Context(), caller, task); err != nil {
				result.Message = SafeProcessingMessage(err.Error())
			} else {
				result.Status, result.SubmitStatus = "STARTED", "ACCEPTED"
			}
		}
		results = append(results, result)
	}
	return results, nil
}

func queueDocumentCopy(ctx context.Context, caller DatasetCatalogCaller, task orm.Task) error {
	return withCopyAccess(ctx, caller, task, true, func(tx *gorm.DB, d copyDestination) error {
		state, err := readCopyState(tx, task)
		if err != nil {
			return err
		}
		if state.TaskState == string(TaskStateSucceeded) {
			return nil
		}
		if state.TaskState == string(TaskStateRunning) {
			if state.Attempt == "" {
				return errors.New("历史复制任务结果未知，请核对目标后重新创建任务")
			}
			active, err := copyJobStatuses(tx, []string{state.Attempt})
			if err != nil {
				return err
			}
			if !copyJobInterrupted(active[state.Attempt]) {
				return nil
			}
		}
		p := copyPayload{Deadline: time.Now().UTC().Add(24 * time.Hour), Dataset: task.DatasetID, Task: task.ID, Target: task.TargetDatasetID, Parent: task.TargetPID, Source: task.DocID, Tenant: caller.TenantID, Digest: d.digest, Attempt: newTaskID()}
		for _, row := range d.rows {
			if isFolderLikeDocument(row) {
				continue
			}
			if row.LazyllmDocID == "" {
				return errors.New("所选文件尚未解析，无法复制")
			}
			p.Items = append(p.Items, transferItem{DocID: row.LazyllmDocID, TargetDocID: p.targetID(row.ID), SourceKbID: d.sourceKB, TargetKbID: d.targetKB, Mode: "copy"})
		}
		if len(p.Items) == 0 {
			return errors.New("没有可复制的文件")
		}
		// Fence late remote side effects from ownership backfill even if the
		// source task is deleted or the process exits after the Worker accepts.
		for batch := range slices.Chunk(p.targetIDs(), 500) {
			if err := rejectExternalPublications(tx, p.Target, batch); err != nil {
				return err
			}
		}
		if _, err := asyncjob.EnqueueInTransaction(tx.Statement.Context, tx, asyncjob.EnqueueRequest{
			JobType: documentCopyJob, ResourceType: "document", ResourceID: task.DocID, IdempotencyKey: p.Attempt, Payload: p, CreateUserID: caller.UserID, MaxAttempts: 4,
		}); err != nil {
			return err
		}
		state.TaskState, state.ErrorMessage, state.Attempt, state.Receipts = string(TaskStateRunning), "", p.Attempt, nil
		return saveCopyState(tx, task, state)
	})
}

func (p copyPayload) targetIDs() []string {
	ids := make([]string, 0, len(p.Items))
	for _, item := range p.Items {
		ids = append(ids, item.TargetDocID)
	}
	return ids
}

func (p copyPayload) task() orm.Task {
	return orm.Task{ID: p.Task, DatasetID: p.Dataset, DocID: p.Source, TargetDatasetID: p.Target, TargetPID: p.Parent}
}

// A copy may outlive the browser, an access grant, or the original itself.
// Revalidate before external submission and again in the publication write.
func (p copyPayload) checkpoint(ctx context.Context, job asyncjob.Job, apply func(*gorm.DB, copyDestination, copyState) error) error {
	identity, err := common.GetCurrentIdentity(ctx, job.CreateUserID)
	if err != nil || resourceTenant(identity.TenantID) != resourceTenant(p.Tenant) {
		return errors.New("复制账户已失效或租户已变化")
	}
	caller := DatasetCatalogCaller{UserID: job.CreateUserID, TenantID: identity.TenantID, Permissions: identity.Permissions}
	if err := resourceAccount(caller); err != nil {
		return err
	}
	return withCopyAccess(ctx, caller, p.task(), true, func(tx *gorm.DB, d copyDestination) error {
		state, err := readCopyState(tx, p.task())
		if err != nil {
			return err
		}
		if state.Attempt != p.Attempt || state.TaskState != string(TaskStateRunning) {
			return errors.New("复制任务已变化")
		}
		if p.Digest != d.digest {
			return errors.New("复制来源或目标已变化，请重新复制")
		}
		return apply(tx, d, state)
	})
}

// Never use the latest task of the source file or a same-named target as proof
// of completion. A folder is published atomically only after every file succeeds.
func copyComplete(ctx context.Context, receipts []copyReceipt) (bool, error) {
	waiting := map[string]copyReceipt{}
	for _, receipt := range receipts {
		switch NormalizeTaskStateForUI(receipt.Status) {
		case "SUCCESS":
		case "WAITING", "WORKING":
			if _, exists := waiting[receipt.TaskID]; exists {
				return false, errors.New("复制任务回执重复")
			}
			waiting[receipt.TaskID] = receipt
		default:
			return false, errors.New("复制服务未能完成任务")
		}
	}
	ids := make([]string, 0, len(waiting))
	for id := range waiting {
		ids = append(ids, id)
	}
	for batch := range slices.Chunk(ids, 500) {
		var rows []readonlyorm.LazyLLMDocServiceTaskRow
		if err := store.LazyLLMDB().WithContext(ctx).Where("task_id IN ?", batch).Find(&rows).Error; err != nil {
			return false, err
		}
		for _, row := range rows {
			receipt, ok := waiting[row.TaskID]
			if !ok || receipt.TargetDocID != row.DocID || receipt.TargetKbID != row.KbID {
				return false, errors.New("复制任务与目标文档不匹配")
			}
			switch NormalizeTaskStateForUI(row.Status) {
			case "SUCCESS":
				delete(waiting, row.TaskID)
			case "WAITING", "WORKING":
			default:
				return false, errors.New("目标文件复制失败")
			}
		}
	}
	return len(waiting) == 0, nil
}

func (p copyPayload) publish(tx *gorm.DB, d copyDestination, state copyState) error {
	now := time.Now().UTC()
	clones := make([]orm.Document, 0, len(d.rows))
	for _, row := range d.rows {
		clone := row
		clone.ID, clone.DatasetID = p.targetID(row.ID), p.Target
		clone.PID = p.Parent
		if row.ID != p.Source {
			clone.PID = p.targetID(row.PID)
		}
		clone.FileID, clone.ResourceVersion = clone.ID, 1
		clone.LazyllmDocID = ""
		if !isFolderLikeDocument(row) {
			clone.LazyllmDocID = clone.ID
		}
		clone.CreatedAt, clone.UpdatedAt = now, now
		clones = append(clones, clone)
	}
	if err := lockResourceDataset(tx, d.target); err != nil {
		return err
	}
	for batch := range slices.Chunk(p.targetIDs(), 500) {
		if err := tx.Where("dataset_id=? AND external_doc_id IN ?", p.Target, batch).Delete(&orm.RejectedDocumentPublication{}).Error; err != nil {
			return err
		}
	}
	if err := tx.CreateInBatches(&clones, 100).Error; err != nil {
		return err
	}
	if p.Parent != "" {
		if err := refreshFolderStats(tx, map[string][]string{p.Target: {p.Parent}}); err != nil {
			return err
		}
	}
	state.TaskState, state.ErrorMessage = string(TaskStateSucceeded), ""
	return saveCopyState(tx, p.task(), state)
}

func runDocumentCopy(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (asyncjob.Result, error) {
	var p copyPayload
	if err := json.Unmarshal(job.PayloadJSON, &p); err != nil || len(p.Items) == 0 || p.Attempt == "" {
		return asyncjob.Result{Permanent: true}, errors.New("复制任务内容不完整")
	}
	var state copyState
	if err := store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		state, err = readCopyState(tx, p.task())
		return err
	}); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return asyncjob.Result{Permanent: true}, errors.New("复制任务已不存在")
		}
		return deferCopy(err)
	}
	if state.Attempt != p.Attempt || state.TaskState != string(TaskStateRunning) {
		return asyncjob.Result{}, nil
	}
	if time.Now().After(p.Deadline) {
		return p.fail(ctx, errors.New("等待复制回执超时，请核对后重新复制"))
	}
	if len(state.Receipts) == 0 {
		err := p.checkpoint(ctx, job, func(*gorm.DB, copyDestination, copyState) error { return nil })
		if err != nil {
			return p.fail(ctx, err)
		}
		receipts, err := callExternalTransferDocs(ctx, transferRequest{Items: p.Items, IdempotencyKey: p.Attempt})
		if err != nil {
			if job.AttemptCount < job.MaxAttempts {
				return asyncjob.Result{}, err
			}
			return p.fail(ctx, errors.New("复制服务未能确认全部文件"))
		}
		err = p.checkpoint(ctx, job, func(tx *gorm.DB, _ copyDestination, current copyState) error {
			current.Receipts = receipts
			return saveCopyState(tx, p.task(), current)
		})
		if err != nil {
			return p.fail(ctx, err)
		}
		state.Receipts = receipts
	}
	done, err := copyComplete(ctx, state.Receipts)
	if err != nil {
		return p.fail(ctx, err)
	}
	if !done {
		return deferCopy(errors.New("等待复制完成"))
	}
	if err := p.checkpoint(ctx, job, p.publish); err != nil {
		return p.fail(ctx, err)
	}
	return asyncjob.Result{}, nil
}

func deferCopy(err error) (asyncjob.Result, error) {
	return asyncjob.Result{DeferAttempt: true, RetryAt: time.Now().Add(5 * time.Second)}, err
}

func (p copyPayload) fail(ctx context.Context, cause error) (asyncjob.Result, error) {
	if ctx.Err() != nil {
		return deferCopy(ctx.Err())
	}
	err := common.TransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		state, err := readCopyState(tx, p.task())
		if err != nil {
			return err
		}
		if state.Attempt != p.Attempt || state.TaskState != string(TaskStateRunning) {
			return nil
		}
		state.TaskState, state.ErrorMessage = string(TaskStateFailed), SafeProcessingMessage(cause.Error())
		return saveCopyState(tx, p.task(), state)
	})
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return deferCopy(err)
	}
	return asyncjob.Result{Permanent: true}, cause
}

// A second caller can be denied while an earlier authorized copy is running.
// Only the owner of a never-started task may record that rejection.
func rejectUnstartedCopy(ctx context.Context, task orm.Task, actor, reason string) error {
	if actor == "" || task.CreateUserID != actor {
		return nil
	}
	return common.ImmediateTransactionWithSQLiteBusyRetry(ctx, store.DB(), func(tx *gorm.DB) error {
		state, err := readCopyState(tx, task)
		if err != nil {
			return err
		}
		if state.Attempt != "" || state.TaskState != string(TaskStateCreating) {
			return nil
		}
		state.TaskState, state.ErrorMessage = string(TaskStateFailed), reason
		return saveCopyState(tx, task, state)
	})
}

// The runner can exhaust its last lease during process termination, before a
// handler gets to update the user-facing task. Report this as a failed copy,
// without mutating the task on a GET. A deliberate retry gets a new attempt.
func copyJobStatuses(db *gorm.DB, attempts []string) (map[string]string, error) {
	statuses := make(map[string]string, len(attempts))
	for batch := range slices.Chunk(attempts, 500) {
		var jobs []orm.AsyncJob
		if err := db.Select("idempotency_key", "status").Where("job_type=? AND idempotency_key IN ?", documentCopyJob, batch).Find(&jobs).Error; err != nil {
			return nil, err
		}
		for _, job := range jobs {
			statuses[job.IdempotencyKey] = job.Status
		}
	}
	return statuses, nil
}

func copyJobInterrupted(status string) bool {
	return status == "" || status == string(asyncjob.StatusFailed) || status == string(asyncjob.StatusCanceled)
}

func projectCopyFailures(db *gorm.DB, rows []orm.Task) {
	var attempts []string
	indices := map[string]int{}
	for i, row := range rows {
		if row.TaskType != string(TaskTypeCopy) {
			continue
		}
		var state copyState
		if json.Unmarshal(row.Ext, &state) == nil && state.TaskState == string(TaskStateRunning) && state.Attempt != "" {
			indices[state.Attempt] = i
			attempts = append(attempts, state.Attempt)
		}
	}
	statuses, err := copyJobStatuses(db, attempts)
	if err != nil {
		return
	}
	for attempt, i := range indices {
		if !copyJobInterrupted(statuses[attempt]) {
			continue
		}
		var state copyState
		_ = json.Unmarshal(rows[i].Ext, &state)
		state.TaskState, state.ErrorMessage = string(TaskStateFailed), "复制任务已中断，请核对目标文件夹后重试"
		rows[i].Ext = mustJSON(state)
	}
}
