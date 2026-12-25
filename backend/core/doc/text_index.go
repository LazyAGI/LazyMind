package doc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/systemdeps"
)

// GetTextIndex exposes index evidence independently of the library's default
// processing level: a parse-only paper library may contain explicitly indexed PDFs.
func GetTextIndex(w http.ResponseWriter, r *http.Request) {
	id := datasetIDFromPath(r)
	if _, _, ok := requireDatasetPermission(r, id, acl.PermissionDatasetRead); !ok {
		replyDatasetForbidden(w)
		return
	}
	syncProcessingTaskStates(r, id)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	type row struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		ParseStatus      string `json:"parse_status"`
		IndexStatus      string `json:"index_status"`
		EmbeddingVersion string `json:"embedding_version"`
		Error            string `json:"error"`
	}
	query := store.DB().WithContext(r.Context()).Table("documents d").
		Joins("LEFT JOIN document_processing_states s ON s.dataset_id=d.dataset_id AND s.document_id=d.id").
		Where("d.dataset_id=? AND d.deleted_at IS NULL AND (d.document_type IS NULL OR d.document_type <> ?)", id, "FOLDER")
	// Legacy folders predate document_type. Use the same classifier as parsing,
	// before counting/pagination so they never appear as indexable documents.
	var legacy []orm.Document
	if err := store.DB().WithContext(r.Context()).Select("id", "display_name", "document_type", "ext").
		Where("dataset_id=? AND deleted_at IS NULL AND (document_type IS NULL OR document_type = '')", id).Find(&legacy).Error; err != nil {
		common.ReplyErr(w, "query legacy document types failed", 500)
		return
	}
	var folderIDs []string
	for _, document := range legacy {
		if isFolderLikeDocument(document) {
			folderIDs = append(folderIDs, document.ID)
		}
	}
	if len(folderIDs) > 0 {
		query = query.Where("d.id NOT IN ?", folderIDs)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ReplyErr(w, "query documents failed", 500)
		return
	}
	rows := []row{}
	if err := query.Select("d.id, d.display_name AS name, COALESCE(s.parse_status, '') AS parse_status, COALESCE(s.index_status, '') AS index_status, COALESCE(s.embedding_version, '') AS embedding_version, COALESCE(s.index_error_message, '') AS error").
		Order("d.created_at DESC, d.id").Limit(100).Offset((page - 1) * 100).Scan(&rows).Error; err != nil {
		common.ReplyErr(w, "query documents failed", 500)
		return
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if len(ids) > 0 {
		snapshot, err := loadProcessingSnapshot(r.Context(), store.DB(), store.LazyLLMDB(), id, "", ids)
		if err != nil {
			common.ReplyErr(w, "query processing details failed", 503)
			return
		}
		byID := make(map[string]orm.Document, len(snapshot.documents))
		for _, document := range snapshot.documents {
			byID[document.ID] = document
		}
		for i := range rows {
			document := byID[rows[i].ID]
			state, raw := snapshot.observe(document)

			rows[i].ParseStatus, rows[i].IndexStatus = state.ParseStatus, state.IndexStatus
			if diagnostic := snapshot.diagnostic(document, state, raw); diagnostic != nil {
				rows[i].Error = diagnostic.Message
			} else {
				rows[i].Error = ""
			}
		}
	}
	common.ReplyJSON(w, map[string]any{"documents": rows, "total": total})
}

var errIndexPreparationConflict = errors.New("version conflict")

// Prepare the remote KB once per selection without promoting the default
// processing level. Merge into fresh metadata after the network calls.
func prepareTextIndex(ctx context.Context, ds *orm.Dataset) error {
	previous := parseDatasetAlgo(ds.Ext).AlgoID
	if effectiveProcessingLevel(ds.ProcessingLevel) != ProcessingLevelStored && previous != "" {
		return nil
	}
	if err := ensureDatasetRAG(ctx, ds); err != nil {
		return err
	}
	algo := parseDatasetAlgo(ds.Ext).AlgoID
	if algo == "" {
		return errors.New("algorithm_id required")
	}
	if previous == algo {
		return nil
	}
	return store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current orm.Dataset
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND deleted_at IS NULL", ds.ID).Take(&current).Error; err != nil {
			return err
		}
		existing := parseDatasetAlgo(current.Ext).AlgoID
		if current.ProcessingRevision != ds.ProcessingRevision || current.KbID != ds.KbID || (existing != previous && existing != algo) {
			return errIndexPreparationConflict
		}
		ext := knowledgeExt(current.Ext)
		ext["algo_id"] = algo
		return tx.Model(&current).Update("ext", mustJSON(ext)).Error
	})
}

// ReindexText is explicit and does not promote a parse-only library to indexed.
func ReindexText(w http.ResponseWriter, r *http.Request) {
	id := datasetIDFromPath(r)
	dataset, user, ok := requireDatasetPermission(r, id, acl.PermissionDatasetWrite)
	if !ok {
		replyDatasetForbidden(w)
		return
	}
	var body struct {
		DocumentIDs []string `json:"document_ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil || len(body.DocumentIDs) == 0 || len(body.DocumentIDs) > 20 {
		common.ReplyErr(w, "select one to twenty documents", 400)
		return
	}
	if !systemdeps.PythonComponentActive("rag") {
		common.ReplyErr(w, "RAG component is required for indexing", 409)
		return
	}
	if replyEmbedNotReady(w, r, user) {
		return
	}
	// Validate every selected document before creating any task.
	documents := []orm.Document{}
	if err := store.DB().WithContext(r.Context()).Where("dataset_id=? AND id IN ? AND deleted_at IS NULL AND (document_type IS NULL OR document_type <> ?)", id, body.DocumentIDs, "FOLDER").Find(&documents).Error; err != nil {
		common.ReplyErr(w, "query documents failed", 500)
		return
	}
	if len(documents) != len(body.DocumentIDs) {
		common.ReplyErr(w, "document not found or duplicate selection", 400)
		return
	}
	for _, document := range documents {
		if isFolderLikeDocument(document) {
			common.ReplyErr(w, "folder cannot be indexed", 400)
			return
		}
	}
	results := []StartTaskResult{}
	if err := prepareTextIndex(r.Context(), dataset); err != nil {
		reason := "索引未提交，无法确认资料库的解析算法绑定。请检查 RAG 服务和解析算法配置后重试。"
		if errors.Is(err, errIndexPreparationConflict) {
			reason = "索引未提交，资料库配置已更改。请刷新后重试。"
		}
		for _, document := range documents {
			results = append(results, StartTaskResult{DocumentID: document.ID, DisplayName: document.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: reason})
		}
		common.ReplyJSON(w, map[string]any{"tasks": results})
		return
	}
	for _, document := range documents {
		kind := string(TaskTypeReparse)
		if strings.TrimSpace(document.LazyllmDocID) == "" {
			kind = string(TaskTypeParseUploaded)
		}
		var state orm.DocumentProcessingState
		if err := store.DB().WithContext(r.Context()).Where("dataset_id=? AND document_id=?", id, document.ID).Find(&state).Error; err != nil {
			results = append(results, StartTaskResult{DocumentID: document.ID, Status: "FAILED", DisplayName: document.DisplayName, Message: "读取文档处理状态失败，请刷新后重试。"})
			continue
		}
		task := existingDocumentTask(document, id, dataset.KbID, parseDatasetAlgo(dataset.Ext).AlgoID, user, store.UserName(r), newTaskID(), CreateTaskItem{Task: TaskPayload{
			DocumentID: document.ID, ReparseMode: textIndexReparseMode(state), ReparseGroups: textIndexReparseGroups(state),
		}}, kind)
		var ext taskExt
		_ = json.Unmarshal(task.Ext, &ext)
		ext.ProcessingLevel, ext.ProcessingRevision, ext.IndexRequested = ProcessingLevelIndexed, dataset.ProcessingRevision, true
		task.Ext = mustJSON(ext)
		if err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
			if err := lockReadingDocument(tx, id, document.ID); err != nil {
				return err
			}
			return tx.Create(&task).Error
		}); err != nil {
			results = append(results, StartTaskResult{DocumentID: document.ID, DisplayName: document.DisplayName, Status: "FAILED", Message: SafeProcessingMessage(err.Error())})
			continue
		}
		var submitted []StartTaskResult
		var err error
		if kind == string(TaskTypeReparse) {
			submitted, err = startReparseTasksInternalAtLevel(r, id, []string{task.ID}, ProcessingLevelIndexed)
		} else {
			submitted, err = startParseTasksAtLevel(r.Context(), user, id, []string{task.ID}, ProcessingLevelIndexed)
		}
		outcome := StartTaskResult{TaskID: task.ID, DocumentID: document.ID, DisplayName: document.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED"}
		if len(submitted) > 0 {
			outcome = submitted[0]
			outcome.DisplayName = document.DisplayName
		} else if err != nil {
			outcome.Message = err.Error()
		}
		if outcome.Status != "STARTED" {
			outcome.Message = SafeProcessingMessage(outcome.Message)
			var current orm.Task
			if store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ?", task.ID, id).Take(&current).Error == nil {
				markTaskStartFailed(r.Context(), id, current, outcome.Message)
			}
		}
		results = append(results, outcome)
	}
	common.ReplyJSON(w, map[string]any{"tasks": results})
}

// Commit the accepted index attempt with its receipt. The periodic reconciler
// can now follow it even if the index manager is closed before the first poll.
func markTextIndexQueued(tx *gorm.DB, task orm.Task, revision, generation int64, now time.Time) error {
	// Serialize receipt publication with the global clear's generation change.
	current, err := parsingEmbeddingGeneration(tx.Statement.Context, tx.Clauses(clause.Locking{Strength: "UPDATE"}))
	if err != nil || current != generation {
		return errEmbeddingStateChanged
	}
	return tx.Exec(`INSERT INTO document_processing_states (dataset_id, document_id, index_status, index_artifact_ref, updated_at)
		SELECT ?, ?, 'queued', ?, ?
		WHERE EXISTS (SELECT 1 FROM datasets WHERE id = ? AND deleted_at IS NULL AND processing_revision = ?)
		AND NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id = ? AND newer.doc_id = ? AND newer.deleted_at IS NULL
			AND `+newerProcessingAttempt+` AND (newer.created_at > ? OR (newer.created_at = ? AND newer.id > ?)))
		ON CONFLICT (dataset_id, document_id) DO UPDATE SET index_status = excluded.index_status,
			index_artifact_ref = excluded.index_artifact_ref, index_error_code = '', index_error_message = '',
			updated_at = excluded.updated_at
		WHERE document_processing_states.index_artifact_ref <> excluded.index_artifact_ref`,
		task.DatasetID, task.DocID, "core-task:"+task.ID, now, task.DatasetID, revision,
		task.DatasetID, task.DocID, task.CreatedAt, task.CreatedAt, task.ID).Error
}
