package doc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/readingpolicy"
)

const RootNodeGroup = "lazyllm_root"

const (
	// Keep the synchronous wait below the default 30-second Core client and
	// gateway timeouts. A longer parse keeps running on the shared task and a
	// subsequent read joins it instead of creating duplicate work.
	documentParseWaitTimeout  = 25 * time.Second
	documentParsePollInterval = time.Second
)

type EnsureDocumentParsedRequest struct {
	ObserveOnly bool
	UserID      string
	DatasetID   string
	DocumentID  string
	Caller      DatasetCatalogCaller
}

type EnsureDocumentParsedResult struct {
	currentTaskSucceeded bool                  // Internal evidence; never part of the API response.
	PDFStructure         *pdfStructureStatus   `json:"pdf_structure,omitempty"`
	Error                *ProcessingDiagnostic `json:"error,omitempty"`
	Status               string                `json:"status"`
	TaskID               string                `json:"task_id,omitempty"`
}

func isRetryableParseObservation(uploadStatus, taskStatus string) bool {
	uploadStatus = strings.ToUpper(strings.TrimSpace(uploadStatus))
	if uploadStatus == "SUCCESS" || uploadStatus == "SUCCEEDED" {
		return false
	}
	if uploadStatus == "FAILED" || uploadStatus == "ERROR" {
		return true
	}
	taskStatus = strings.ToUpper(strings.TrimSpace(taskStatus))
	return taskStatus == "FAILED" || taskStatus == "ERROR"
}

// EnsureDocumentParsedAndWait owns the complete on-demand parse lifecycle for
// synchronous readers. Concurrent callers join the same task through
// EnsureDocumentParsed's database latch and wait here for its terminal state.
func (s *DocumentService) EnsureDocumentParsedAndWait(r *http.Request, req EnsureDocumentParsedRequest) error {
	return waitForDocumentParsed(r.Context(), documentParseWaitTimeout, documentParsePollInterval, func() (EnsureDocumentParsedResult, error) {
		return s.EnsureDocumentParsed(r, req)
	})
}

func waitForDocumentParsed(
	ctx context.Context,
	timeout time.Duration,
	pollInterval time.Duration,
	ensure func() (EnsureDocumentParsedResult, error),
) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		result, err := ensure()
		if err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(result.Status)) {
		case "parsed":
			return nil
		case "failed":
			if result.Error != nil && result.Error.Message != "" {
				return &DocumentServiceError{Code: DocumentServiceUnavailable, Message: result.Error.Message}
			}
			return &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "document Reader parsing failed"}
		}

		poll := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			poll.Stop()
			return ctx.Err()
		case <-deadline.C:
			poll.Stop()
			return &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "document parsing is still running"}
		case <-poll.C:
		}
	}
}

// EnsureDocumentParsed is the single on-demand entry point for features that
// consume parsed document roots. It requests processing_level=parsed without
// changing the dataset's default level; Reader selection remains owned by the
// document parsing pipeline (configured OCR Reader, then its built-in fallback).
func (s *DocumentService) EnsureDocumentParsed(r *http.Request, req EnsureDocumentParsedRequest) (EnsureDocumentParsedResult, error) {
	rec, err := s.loadRecord(r.Context(), req.UserID, req.DatasetID, req.DocumentID, req.Caller)
	if err != nil {
		return EnsureDocumentParsedResult{}, err
	}
	if rec.ext.PrebuiltPath != "" {
		if err := prebuiltDocumentReady(rec.ext, rec.processing); err != nil {
			return EnsureDocumentParsedResult{}, err
		}
		return EnsureDocumentParsedResult{Status: "parsed"}, nil
	}
	// Older releases cleared parsed chunks too; only those legacy rows need a full reparse.
	if rec.processing.EmbeddingVersion == embeddingVersionReembedManual && rec.processing.ParseStatus != "succeeded" && rec.processing.ParseStatus != "running" {
		if rec.processing.ParseStatus == "failed" && rec.diagnostic != nil {
			return failedDocumentParseResult(rec.diagnostic), nil
		}
		result := failedDocumentParseResult(&ProcessingDiagnostic{Stage: "parse", Code: "REPARSE_REQUIRED",
			Message: "文档的解析结果已清除，请重新解析。", Recovery: "请有编辑权限的用户重新解析。"})
		if req.ObserveOnly {
			return result, nil
		}
		return result, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: result.Error.Message}
	}
	// Native reader artifacts remain usable while deferred indexing runs or fails.
	if artifact, err := readBaseArtifact(r.Context(), rec); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// An active retry may be replacing the old artifact. Its task state is
			// authoritative until it finishes; absence alone is not a terminal failure.
			if rec.processing.ParseStatus == "running" || NormalizeTaskStateForUI(rec.taskStat) == "WORKING" || NormalizeTaskStateForUI(rec.taskStat) == "WAITING" {
				return s.parseResultWithoutRoots(r.Context(), rec)
			}
			return failedDocumentParseResult(&ProcessingDiagnostic{
				Stage: "parse", Code: "FILE_NOT_FOUND", Message: missingProcessingFileMessage,
				Recovery: "检查原文件是否可读取；原文件存在时重新解析，原文件缺失时重新上传。",
			}), nil
		}
		return EnsureDocumentParsedResult{}, err
	} else if artifact != nil {
		return EnsureDocumentParsedResult{Status: "parsed"}, nil
	}
	var currentResult *EnsureDocumentParsedResult
	if rec.lazy != nil {
		status := strings.ToUpper(strings.TrimSpace(rec.lazy.UploadStatus))
		canReadRoots := status == "SUCCESS" || status == "SUCCEEDED" ||
			(rec.processing.ParseStatus == "succeeded" && rec.diagnostic != nil && rec.diagnostic.Stage == "index")
		if !canReadRoots {
			// DOC_REPARSE leaves the original upload status unchanged. Only a
			// successful current task may supersede that historical failure;
			// roots from a working reparse have no source-generation proof.
			result, queryErr := s.parseResultWithoutRoots(r.Context(), rec)
			if queryErr != nil {
				return EnsureDocumentParsedResult{}, queryErr
			}
			currentResult = &result
			canReadRoots = result.currentTaskSucceeded
		}
		if canReadRoots {
			// Check current service artifacts before historical Core task states:
			// a retry can succeed while an older task still says FAILED or WORKING.
			roots, rootsErr := s.ListDocumentChunks(r.Context(), DocumentChunksRequest{
				UserID: req.UserID, DatasetID: req.DatasetID, DocumentID: req.DocumentID,
				PageSize: 1, SegmentGroup: RootNodeGroup, Caller: req.Caller,
			})
			if rootsErr != nil || len(roots.Chunks) == 0 {
				// UploadStatus is not updated by DOC_REPARSE. Missing roots may
				// mean a failed current task, not merely delayed visibility.
				if currentResult != nil {
					return *currentResult, nil
				}
				return s.parseResultWithoutRoots(r.Context(), rec)
			}
			if !req.ObserveOnly {
				_ = s.updateParseState(r, req.DatasetID, req.DocumentID, "succeeded", "", "")
			}
			return EnsureDocumentParsedResult{Status: "parsed"}, nil
		}
	}
	// A validated current parser task supersedes the historical upload status.
	// loadRecord may project that older failure even while DOC_REPARSE runs.
	if currentResult != nil && currentResult.TaskID != "" {
		return *currentResult, nil
	}
	if rec.processing.ParseStatus == "failed" || (NormalizeTaskStateForUI(rec.taskStat) == "FAILED" && rec.processing.ParseStatus != "succeeded") {
		return failedDocumentParseResult(rec.diagnostic), nil
	}
	if rec.processing.ParseStatus == "running" {
		var active orm.Task
		_ = s.db.WithContext(r.Context()).Where("dataset_id = ? AND doc_id = ? AND deleted_at IS NULL", req.DatasetID, req.DocumentID).Order("created_at DESC, id DESC").Take(&active).Error
		// The local latch only prevents duplicate submission; it is not proof
		// that the remote worker is still running. Its current task snapshot
		// can already be terminal while task projections are catching up.
		var result EnsureDocumentParsedResult
		var err error
		if currentResult != nil {
			result = *currentResult
		} else {
			result, err = s.parseResultWithoutRoots(r.Context(), rec)
		}
		if result.TaskID == "" {
			result.TaskID = active.ID
		}
		return result, err
	}
	if rec.lazy != nil {
		status := strings.ToUpper(strings.TrimSpace(rec.lazy.UploadStatus))
		taskStatus := strings.ToUpper(strings.TrimSpace(rec.taskStat))
		switch status {
		case "FAILED", "ERROR":
			return EnsureDocumentParsedResult{Status: "failed", Error: rec.diagnostic}, nil
		default:
			if isRetryableParseObservation(status, taskStatus) {
				return EnsureDocumentParsedResult{Status: "failed", Error: rec.diagnostic}, nil
			}
			if rec.processing.ParseStatus == "running" {
				return EnsureDocumentParsedResult{Status: "parsing"}, nil
			}
			return EnsureDocumentParsedResult{Status: "unknown"}, nil
		}
	}

	if req.ObserveOnly {
		return EnsureDocumentParsedResult{Status: "not_requested"}, nil
	}
	if rec.dataset.Scene == "academic_papers" {
		if err := readingpolicy.Check(r.Context(), s.db, req.UserID, readingpolicy.ChatPrepare); err != nil {
			return EnsureDocumentParsedResult{}, &DocumentServiceError{Code: DocumentServiceForbidden, Message: err.Error()}
		}
	}
	now := time.Now().UTC()
	taskID := newTaskID()
	filename := firstNonEmpty(rec.row.DisplayName, rec.ext.OriginalFilename, req.DocumentID)
	taskMetadata := taskExt{
		TaskType:       string(TaskTypeParse),
		DisplayName:    filename,
		DataSourceType: "LOCAL_FILE",
		Files: []TaskFile{{DisplayName: filename, StoredName: rec.ext.StoredName, StoredPath: rec.ext.StoredPath,
			ParseStoredPath: rec.ext.ParseStoredPath, FileSize: rec.ext.FileSize, RelativePath: rec.ext.RelativePath, ContentType: rec.ext.ContentType}},
		TaskState:          string(TaskStateCreating),
		ProcessingLevel:    ProcessingLevelParsed,
		ProcessingRevision: rec.dataset.ProcessingRevision,
	}
	task := orm.Task{ID: taskID, DocID: req.DocumentID, KbID: rec.dataset.KbID, AlgoID: parseDatasetAlgo(rec.dataset.Ext).AlgoID,
		DatasetID: req.DatasetID, TaskType: string(TaskTypeParse), DisplayName: filename, Ext: mustJSON(taskMetadata),
		BaseModel: orm.BaseModel{CreateUserID: req.UserID, CreateUserName: rec.row.CreateUserName, CreatedAt: now, UpdatedAt: now}}
	claimed := false
	err = s.db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		// Older imports can lack a processing row. Do not mistake a missing
		// latch for work in progress or create anything during a status read.
		if rec.processing.Revision == 0 {
			if err := lockReadingDocument(tx, req.DatasetID, req.DocumentID); err != nil {
				return err
			}
			initial := newDocumentProcessingState(req.DatasetID, req.DocumentID, now)
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
				return err
			}
			rec.processing.Revision = initial.Revision
		}
		// The conditional update is the document-level parsing latch. Concurrent
		// chats can all call this method, but only one transaction changes the
		// state to running and creates a task; every loser joins that task below.
		claim := tx.Model(&orm.DocumentProcessingState{}).
			Where("dataset_id = ? AND document_id = ? AND parse_status NOT IN ? AND revision = ?", req.DatasetID, req.DocumentID,
				[]string{"running", "failed", "succeeded"}, rec.processing.Revision).
			Updates(map[string]any{"parse_status": "running", "parse_error_code": "", "parse_error_message": "", "updated_at": now})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			return nil
		}
		claimed = true
		if err := tx.Create(&task).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return EnsureDocumentParsedResult{}, err
	}
	if !claimed {
		// Another caller may already have completed or failed by the time
		// our update runs. Observe once, without initiating another attempt.
		req.ObserveOnly = true
		return s.EnsureDocumentParsed(r, req)
	}
	results, startErr := startParseTasksInternalAtLevel(r, req.DatasetID, []string{taskID}, ProcessingLevelParsed)
	if startErr != nil || len(results) == 0 || results[0].Status != "STARTED" {
		var nativeFailure *nativeParseError
		if errors.As(startErr, &nativeFailure) {
			_ = persistParseSubmissionFailure(r.Context(), s.db, task, rec.processing.Revision, nativeFailure.code, nativeFailure.message)
			result := failedDocumentParseResult(&ProcessingDiagnostic{Stage: "parse", Code: nativeFailure.code, Message: nativeFailure.message, TaskID: taskID, Recovery: nativeFailure.message})
			return result, nativeFailure
		}
		message := submissionReasonMissing
		if len(results) > 0 && strings.TrimSpace(results[0].Message) != "" && !isSubmissionSummary(results[0].Message) {
			message = SafeProcessingMessage(results[0].Message)
		} else if startErr != nil {
			message = parseSubmissionMessage(startErr)
		}
		// A CREATING task would otherwise project as running over the failed
		// state on the next GET, keeping the reader polling indefinitely.
		_ = persistParseSubmissionFailure(r.Context(), s.db, task, rec.processing.Revision, "READER_SUBMIT_FAILED", message)
		result := failedDocumentParseResult(&ProcessingDiagnostic{Stage: "submission", Code: "READER_SUBMIT_FAILED",
			Message: message, TaskID: taskID, Recovery: "检查知识库配置和解析服务后重新解析。"})
		return result, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: message, Err: startErr}
	}
	return EnsureDocumentParsedResult{Status: "parsing", TaskID: taskID}, nil
}

func failedDocumentParseResult(diagnostic *ProcessingDiagnostic) EnsureDocumentParsedResult {
	if diagnostic == nil {
		diagnostic = &ProcessingDiagnostic{Stage: "parse", Code: "PROCESSING_FAILED", Message: SafeProcessingMessage(""), Recovery: "请明确发起重新解析。"}
	}
	return EnsureDocumentParsedResult{Status: "failed", TaskID: diagnostic.TaskID, Error: diagnostic}
}

// Roots are authoritative when available. Otherwise consult the parser's
// current task, which can supersede a historical failed Core task after a
// service-side retry. Without that evidence, preserve the observed failure.
func (s *DocumentService) parseResultWithoutRoots(ctx context.Context, rec documentServiceRecord) (EnsureDocumentParsedResult, error) {
	fallback := EnsureDocumentParsedResult{Status: "parsing"}
	if rec.processing.ParseStatus == "failed" || (NormalizeTaskStateForUI(rec.taskStat) == "FAILED" && rec.processing.ParseStatus != "succeeded") {
		fallback = failedDocumentParseResult(rec.diagnostic)
	}
	if s.lazyDB == nil || rec.dataset.KbID == "" {
		return fallback, nil
	}
	queryError := func(err error) (EnsureDocumentParsedResult, error) {
		return EnsureDocumentParsedResult{}, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "query current document parsing task failed", Err: err}
	}
	var current readonlyorm.LazyLLMDocParseStateRow
	err := s.lazyDB.WithContext(ctx).Where("doc_id = ? AND kb_id = ?", rec.row.LazyllmDocID, rec.dataset.KbID).Take(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fallback, nil
	}
	if err != nil {
		return queryError(err)
	}
	if strings.TrimSpace(current.CurrentTaskID) == "" {
		return fallback, nil
	}
	var latest orm.Task
	err = s.db.WithContext(ctx).Where("dataset_id = ? AND doc_id = ? AND deleted_at IS NULL", rec.row.DatasetID, rec.row.ID).
		Order("created_at DESC, id DESC").Take(&latest).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return queryError(err)
	}
	taskID := current.CurrentTaskID
	if latest.ID != "" && latest.LazyllmTaskID == current.CurrentTaskID {
		taskID = latest.ID
	} else if latest.ID != "" {
		// A new Core submission can fail before creating a parser task. Do
		// not let the previous parser snapshot mask that newer local failure.
		var remote readonlyorm.LazyLLMDocServiceTaskRow
		err = s.lazyDB.WithContext(ctx).Where("task_id = ? AND doc_id = ? AND kb_id = ?", current.CurrentTaskID, rec.row.LazyllmDocID, rec.dataset.KbID).
			Order("created_at DESC, id DESC").Take(&remote).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fallback, nil
		}
		if err != nil {
			return queryError(err)
		}
		if !remote.CreatedAt.After(latest.CreatedAt) {
			return fallback, nil
		}
	}
	switch NormalizeTaskStateForUI(strings.ToUpper(strings.TrimSpace(current.Status))) {
	case "FAILED", "ERROR", "CANCELED", "CANCELLED":
		code, message := "PROCESSING_FAILED", ""
		if current.LastErrorCode != nil && *current.LastErrorCode != "" {
			code = *current.LastErrorCode
		}
		if current.LastErrorMsg != nil {
			message = *current.LastErrorMsg
		}
		return failedDocumentParseResult(&ProcessingDiagnostic{Stage: "parse", Code: code, Message: taskProcessingMessage(code, message), TaskID: taskID, Recovery: "请明确发起重新解析。"}), nil
	case "SUCCESS":
		// Success permits a roots check, but is not itself proof that readable
		// roots have reached storage yet.
		return EnsureDocumentParsedResult{Status: "parsing", TaskID: taskID, currentTaskSucceeded: true}, nil
	case "WORKING", "WAITING":
		return EnsureDocumentParsedResult{Status: "parsing", TaskID: taskID}, nil
	default:
		return EnsureDocumentParsedResult{Status: "unknown", TaskID: taskID}, nil
	}
}

// A disconnected reader must not leave a CREATING task or a running
// latch. Never replace a later attempt, a remote receipt or a new artifact.
func persistParseSubmissionFailure(ctx context.Context, db *gorm.DB, task orm.Task, revision int64, code, message string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var ext taskExt
	_ = json.Unmarshal(task.Ext, &ext)
	ext.TaskState, ext.ErrorMessage = string(TaskStateFailed), message
	return db.WithContext(cleanup).Transaction(func(tx *gorm.DB) error {
		saved := tx.Model(&orm.Task{}).
			Where("id = ? AND dataset_id = ? AND deleted_at IS NULL AND COALESCE(lazyllm_task_id, '') = ''", task.ID, task.DatasetID).
			Where("ext ->> 'task_state' IN ?", []string{string(TaskStateCreating), string(TaskStateFailed)}).
			Update("ext", mustJSON(ext))
		if saved.Error != nil || saved.RowsAffected == 0 {
			return saved.Error
		}
		state := tx.Model(&orm.DocumentProcessingState{}).
			Where("dataset_id = ? AND document_id = ? AND parse_status = 'running' AND parse_artifact_ref = ''", task.DatasetID, task.DocID).
			Where(`NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id = ? AND newer.doc_id = ?
				AND newer.deleted_at IS NULL AND `+newerProcessingAttempt+`
				AND (newer.created_at > ? OR (newer.created_at = ? AND newer.id > ?)))`, task.DatasetID, task.DocID, task.CreatedAt, task.CreatedAt, task.ID)
		if revision > 0 {
			state = state.Where("revision = ?", revision)
		}
		return state.Updates(map[string]any{"parse_status": "failed", "parse_error_code": code, "parse_error_message": message, "updated_at": time.Now().UTC()}).Error
	})
}

func (s *DocumentService) updateParseState(r *http.Request, datasetID, documentID, status, code, message string) error {
	updates := map[string]any{"parse_status": status, "parse_error_code": code, "parse_error_message": message, "updated_at": time.Now().UTC()}
	result := s.db.WithContext(r.Context()).Model(&orm.DocumentProcessingState{}).
		Where("dataset_id = ? AND document_id = ?", datasetID, documentID).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		state := newDocumentProcessingState(datasetID, documentID, time.Now().UTC())
		state.ParseStatus, state.ParseErrorCode, state.ParseErrorMessage = status, code, message
		return s.db.WithContext(r.Context()).Create(&state).Error
	}
	return nil
}
