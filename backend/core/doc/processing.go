package doc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/modelprovider"
	"lazymind/core/store"
	"lazymind/core/systemdeps"
)

const (
	ProcessingLevelStored  = "stored"
	ProcessingLevelParsed  = "parsed"
	ProcessingLevelChunked = "chunked"
	ProcessingLevelIndexed = "indexed"
	TransitionIdle         = "idle"
)

type DatasetCapabilities struct {
	List     bool `json:"list"`
	Read     bool `json:"read"`
	Search   bool `json:"search"`
	Retrieve bool `json:"retrieve"`
}

type ProcessingCoverage struct {
	Available  int64 `json:"available_documents"`
	Total      int64 `json:"total_documents"`
	Failed     int64 `json:"failed_documents"`
	Processing int64 `json:"processing_documents"`
}

func normalizeProcessingLevel(level string) (string, error) {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "" {
		return ProcessingLevelIndexed, nil
	}
	switch level {
	case ProcessingLevelStored, ProcessingLevelParsed, ProcessingLevelChunked, ProcessingLevelIndexed:
		return level, nil
	default:
		return "", fmt.Errorf("processing_level must be stored, parsed, chunked, or indexed")
	}
}

func effectiveProcessingLevel(level string) string {
	normalized, err := normalizeProcessingLevel(level)
	if err != nil {
		return ProcessingLevelIndexed
	}
	return normalized
}

func effectiveTransitionStatus(status string) string {
	if strings.TrimSpace(status) == "" {
		return TransitionIdle
	}
	return status
}

func capabilitiesForProcessingLevel(level string) DatasetCapabilities {
	level = effectiveProcessingLevel(level)
	return DatasetCapabilities{List: true, Read: true,
		Search:   level == ProcessingLevelChunked || level == ProcessingLevelIndexed,
		Retrieve: level == ProcessingLevelIndexed}
}

func datasetRequiresEmbedding(ds *orm.Dataset) bool {
	return systemdeps.PythonComponentActive("rag") && (ds == nil || effectiveProcessingLevel(ds.ProcessingLevel) == ProcessingLevelIndexed)
}

func newDocumentProcessingState(datasetID, documentID string, now time.Time) orm.DocumentProcessingState {
	return orm.DocumentProcessingState{DatasetID: datasetID, DocumentID: documentID,
		ParseStatus: "pending", ChunkStatus: "pending", IndexStatus: "pending",
		Revision: 1, UpdatedAt: now}
}

func createDocumentProcessingState(db *gorm.DB, datasetID, documentID string, now time.Time) error {
	if !db.Migrator().HasTable(&orm.DocumentProcessingState{}) {
		return nil
	}
	state := newDocumentProcessingState(datasetID, documentID, now)
	return db.Create(&state).Error
}

type processingPreflightRequest struct {
	ProcessingLevel        string `json:"processing_level"`
	ReaderFallbackAccepted bool   `json:"reader_fallback_accepted"`
}
type processingIssue struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Fallback string `json:"fallback,omitempty"`
}
type processingPreflightResponse struct {
	Allowed  bool              `json:"allowed"`
	Blocking []processingIssue `json:"blocking"`
	Warnings []processingIssue `json:"warnings"`
}

func ProcessingPreflight(w http.ResponseWriter, r *http.Request) {
	userID := strings.TrimSpace(store.UserID(r))
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	var req processingPreflightRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	level, err := normalizeProcessingLevel(req.ProcessingLevel)
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := processingPreflightResponse{Allowed: true, Blocking: []processingIssue{}, Warnings: []processingIssue{}}
	if level != ProcessingLevelStored && !req.ReaderFallbackAccepted {
		resp.Warnings = append(resp.Warnings, processingIssue{Code: "OCR_PROVIDER_NOT_CONFIGURED", Fallback: "builtin_pdf_reader", Message: "Scanned or image-only PDFs may not yield reliable text."})
	}
	if level == ProcessingLevelIndexed && systemdeps.PythonComponentActive("rag") {
		ready, checkErr := modelprovider.IsModelReady(r.Context(), store.DB(), userID, "embed_main")
		if checkErr != nil {
			common.ReplyErr(w, "algorithm service unavailable: cannot check embedding model", http.StatusBadGateway)
			return
		}
		if !ready {
			resp.Allowed = false
			resp.Blocking = append(resp.Blocking, processingIssue{Code: "EMBEDDING_MODEL_NOT_READY", Message: "Embedding model is required for indexed knowledge bases."})
		}
	}
	common.ReplyJSON(w, resp)
}

type updateProcessingLevelRequest struct {
	ProcessingLevel        string `json:"processing_level"`
	ReaderFallbackAccepted *bool  `json:"reader_fallback_accepted,omitempty"`
}

func UpdateProcessingLevel(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	ds, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetWrite)
	if !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	var req updateProcessingLevelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	level, err := normalizeProcessingLevel(req.ProcessingLevel)
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateAcademicScenario(r.Context(), store.DB(), userID, ds.Scene, level); err != nil {
		common.ReplyErr(w, err.Error(), 400)
		return
	}
	if systemdeps.PythonComponentActive("rag") && level == ProcessingLevelIndexed && replyEmbedNotReady(w, r, userID) {
		return
	}
	service, op, err := resourcePageService(r)
	if err != nil {
		replyResourceError(w, err)
		return
	}
	_, err = service.UpdateMetadata(r.Context(), op, UpdateMetadataRequest{Items: []ResourceMetadataItem{{Target: ResourceRef{Kind: "knowledge_base", KnowledgeBaseID: datasetID}, Changes: ResourceMetadataChanges{ProcessingLevel: &level, ReaderFallbackAccepted: req.ReaderFallbackAccepted}}}})
	if err != nil {
		replyResourceError(w, err)
		return
	}
	if err = store.DB().WithContext(r.Context()).Where("id = ?", datasetID).First(ds).Error; err != nil {
		replyResourceError(w, err)
		return
	}
	common.ReplyJSON(w, map[string]any{"dataset_id": datasetID, "processing_level": ds.ProcessingLevel, "processing_revision": ds.ProcessingRevision, "transition_status": ds.TransitionStatus, "capabilities": capabilitiesWithRetainedArtifacts(r.Context(), store.DB(), *ds)})
}

// Storage-only datasets may have been created before the optional RAG service
// was installed. Provision their remote counterpart before enabling processing.
func ensureDatasetRAG(ctx context.Context, ds *orm.Dataset) error {
	kbID := strings.TrimSpace(ds.KbID)
	if kbID == "" {
		kbID = ds.ID
	}
	endpoint := common.JoinURL(common.AlgoServiceEndpoint(), "/v1/kbs")
	var remote struct {
		Data struct {
			AlgoIDs []string `json:"algo_ids"`
		} `json:"data"`
	}
	setAlgo := func(id string) {
		var ext map[string]any
		_ = json.Unmarshal(ds.Ext, &ext)
		if ext == nil {
			ext = map[string]any{}
		}
		ext["algo_id"] = id
		ds.Ext = mustJSON(ext)
	}
	kbEndpoint := endpoint + "/" + url.PathEscape(kbID)
	err := common.ApiGet(ctx, kbEndpoint, nil, &remote, 10*time.Second)
	// Only an explicit empty list confirms an existing KB has no binding.
	unbound := err == nil && remote.Data.AlgoIDs != nil && len(remote.Data.AlgoIDs) == 0
	if err == nil && !unbound {
		if parseDatasetAlgo(ds.Ext).AlgoID == "" && len(remote.Data.AlgoIDs) == 1 {
			setAlgo(remote.Data.AlgoIDs[0])
		}
		return nil
	}
	var httpErr *common.HTTPError
	if err != nil && (!errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound) {
		return err
	}
	req := kbCreateRequest{KbID: kbID, DisplayName: algoDatasetDisplayName(ds.CreateUserID, ds.DisplayName), OwnerID: ds.CreateUserID, AlgoID: parseDatasetAlgo(ds.Ext).AlgoID}
	if req.AlgoID == "" {
		var algorithms algoListResp
		if err := common.ApiGet(ctx, common.JoinURL(common.AlgoServiceEndpoint(), "/v1/algo/list"), nil, &algorithms, 10*time.Second); err != nil {
			return err
		}
		for _, algo := range algorithms.Data.Items {
			if algo.AlgoID == "general_algo" || len(algorithms.Data.Items) == 1 {
				req.AlgoID = algo.AlgoID
				break
			}
		}
		if req.AlgoID == "" {
			return fmt.Errorf("algorithm_id required")
		}
	}
	// A retained KB may exist without a binding. Update only its algorithm.
	bind := func() error {
		if err := common.ApiPost(ctx, kbEndpoint, kbUpdateRequest{AlgoID: &req.AlgoID}, nil, nil, 10*time.Second); err != nil {
			return err
		}
		setAlgo(req.AlgoID)
		return nil
	}
	if unbound {
		return bind()
	}
	if err = common.ApiPost(ctx, endpoint, req, nil, nil, 10*time.Second); err != nil {
		// Another request can provision the same KB concurrently.
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict {
			if err := common.ApiGet(ctx, kbEndpoint, nil, &remote, 10*time.Second); err != nil {
				return err
			}
			if remote.Data.AlgoIDs != nil && len(remote.Data.AlgoIDs) == 0 {
				return bind()
			}
			if len(remote.Data.AlgoIDs) == 1 {
				setAlgo(remote.Data.AlgoIDs[0])
			} else {
				setAlgo(req.AlgoID)
			}
			return nil
		}
		return err
	}
	setAlgo(req.AlgoID)
	return nil
}

func GetProcessingStatus(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	ds, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead)
	if !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	coverage, err := datasetProcessingCoverage(r.Context(), store.DB(), store.LazyLLMDB(), *ds)
	if err != nil {
		common.ReplyErr(w, "query documents failed", http.StatusBadGateway)
		return
	}
	level := effectiveProcessingLevel(ds.ProcessingLevel)
	common.ReplyJSON(w, map[string]any{"dataset_id": datasetID, "processing_level": level, "processing_revision": ds.ProcessingRevision, "transition_status": effectiveTransitionStatus(ds.TransitionStatus), "capabilities": capabilitiesWithRetainedArtifacts(r.Context(), store.DB(), *ds), "coverage": coverage})
}

// Explicit index requests carry a level before submission. Only a remote
// receipt or admission to the local queue lets one supersede prior work.
const newerProcessingAttempt = `COALESCE(newer.task_type, '') IN ('', 'TASK_TYPE_PARSE', 'TASK_TYPE_PARSE_UPLOADED', 'TASK_TYPE_REPARSE')
	AND (COALESCE(newer.lazyllm_task_id, '') <> '' OR
		(COALESCE(newer.ext ->> 'processing_level', '') <> '' AND
			(COALESCE(CAST(newer.ext ->> 'index_requested' AS TEXT), '') NOT IN ('true', '1') OR newer.ext ->> 'task_state' = 'RUNNING')))`

// Reconcile only tasks with a recorded submission level. A successful reader
// request must never be mistaken for successful vector indexing.
func syncProcessingTaskStates(r *http.Request, datasetID string) {
	if !systemdeps.PythonComponentActive("rag") || store.LazyLLMDB() == nil {
		return
	}
	db := store.DB().WithContext(r.Context())
	var dataset orm.Dataset
	if err := db.Where("id = ? AND deleted_at IS NULL", datasetID).Take(&dataset).Error; err != nil {
		return
	}
	var tasks []orm.Task
	if err := db.Where("tasks.dataset_id = ? AND tasks.deleted_at IS NULL AND tasks.lazyllm_task_id <> ''", datasetID).
		Where(`NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id = tasks.dataset_id AND newer.doc_id = tasks.doc_id
			AND newer.deleted_at IS NULL AND ` + newerProcessingAttempt + `
			AND (newer.created_at > tasks.created_at OR (newer.created_at = tasks.created_at AND newer.id > tasks.id)))`).
		Find(&tasks).Error; err != nil {
		return
	}
	for _, task := range tasks {
		var ext taskExt
		if json.Unmarshal(task.Ext, &ext) != nil || ext.ProcessingLevel == "" || (ext.ProcessingRevision != 0 && ext.ProcessingRevision != dataset.ProcessingRevision) {
			continue
		}
		var doc orm.Document
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", task.DocID, datasetID).Take(&doc).Error; err != nil {
			continue
		}
		// Read the compare-and-swap baseline before observing the remote task.
		// A concurrent poll that changes the state invalidates this observation.
		var base orm.DocumentProcessingState
		if err := db.Where("dataset_id = ? AND document_id = ?", datasetID, task.DocID).Take(&base).Error; err != nil {
			continue
		}
		var remote readonlyorm.LazyLLMDocServiceTaskRow
		if err := store.LazyLLMDB().WithContext(r.Context()).Where("task_id = ? AND doc_id = ? AND kb_id = ?", task.LazyllmTaskID, doc.LazyllmDocID, dataset.KbID).Order("updated_at DESC, id DESC").Take(&remote).Error; err != nil {
			continue
		}
		raw, code, reason := externalProcessingResult(remote)
		status := "running"
		switch NormalizeTaskStateForUI(raw) {
		case "SUCCESS":
			status = "succeeded"
		case "FAILED":
			status = "failed"
		case "CANCELED", "CANCELLED":
			status = "pending"
		case "WORKING", "WAITING":
		default:
			continue
		}
		updates := map[string]any{"parse_status": status, "updated_at": time.Now().UTC()}
		if ext.ProcessingLevel == ProcessingLevelChunked || ext.ProcessingLevel == ProcessingLevelIndexed {
			updates["chunk_status"] = status
		}
		if ext.ProcessingLevel == ProcessingLevelIndexed {
			updates["index_status"] = status
			if status == "succeeded" {
				updates["index_error_code"] = ""
				updates["index_error_message"] = ""
			}
		}
		if base.ParseArtifactRef != "" || base.EmbeddingVersion == embeddingVersionRebuildRequired ||
			base.EmbeddingVersion == embeddingVersionReembedPending || base.EmbeddingVersion == embeddingVersionReembedManual {
			if base.EmbeddingVersion == embeddingVersionReembedManual || base.EmbeddingVersion == embeddingVersionRebuildRequired {
				if base.IndexArtifactRef != "core-task:"+task.ID {
					continue
				}
				if base.ParseStatus == "succeeded" && ext.ProcessingLevel == ProcessingLevelIndexed {
					delete(updates, "parse_status")
					delete(updates, "chunk_status")
				}
				if status == "succeeded" && (base.EmbeddingVersion != embeddingVersionRebuildRequired || ext.ProcessingLevel == ProcessingLevelIndexed) {
					updates["embedding_version"] = ""
				}
			} else {
				if ext.ProcessingLevel == ProcessingLevelIndexed && base.IndexArtifactRef != "core-task:"+task.ID {
					continue // A previous generation must not complete a newly prepared artifact.
				}
				// A vector failure must not erase independently usable native artifacts.
				delete(updates, "parse_status")
				delete(updates, "chunk_status")
			}
		}
		if ext.ProcessingRevision == 0 && dataset.ProcessingRevision > 1 && base.IndexArtifactRef != "core-task:"+task.ID {
			continue
		}
		vectorFailure := ext.ProcessingLevel == ProcessingLevelIndexed && status == "failed" && isVectorWriteFailure(reason)
		reembed := ext.ProcessingLevel == ProcessingLevelIndexed && ext.ReparseMode == "slice_and_embed" && base.ParseStatus == "succeeded"
		if reembed || vectorFailure {
			delete(updates, "parse_status")
			delete(updates, "chunk_status")
			if vectorFailure {
				updates["parse_status"] = "succeeded"
			}
		}
		if ext.IndexRequested && NormalizeTaskStateForUI(raw) == "WAITING" && ext.ProcessingLevel == ProcessingLevelIndexed {
			updates["index_status"] = "queued"
		}
		if status == "failed" && updates["parse_status"] == "failed" {
			// The parser failed before the dependent stages could finish.
			// Preserve separately completed stages and release active latches.
			for stage, before := range map[string]string{"chunk": base.ChunkStatus, "index": base.IndexStatus} {
				switch before {
				case "queued", "running", "processing":
					updates[stage+"_status"] = "pending"
				default:
					delete(updates, stage+"_status")
				}
			}
		}
		for _, stage := range []string{"parse", "chunk", "index"} {
			if value, ok := updates[stage+"_status"]; ok {
				updates[stage+"_error_code"], updates[stage+"_error_message"] = "", ""
				if value == "failed" && reason != "" {
					updates[stage+"_error_code"], updates[stage+"_error_message"] = code, taskProcessingMessage(code, reason)
				}
			}
		}
		delete(updates, "updated_at")
		unchanged := map[string]any{
			"parse_status": base.ParseStatus, "chunk_status": base.ChunkStatus, "index_status": base.IndexStatus,
			"parse_error_code": base.ParseErrorCode, "parse_error_message": base.ParseErrorMessage,
			"chunk_error_code": base.ChunkErrorCode, "chunk_error_message": base.ChunkErrorMessage,
			"index_error_code": base.IndexErrorCode, "index_error_message": base.IndexErrorMessage, "embedding_version": base.EmbeddingVersion,
		}
		for key, value := range updates {
			if value == unchanged[key] {
				delete(updates, key)
			}
		}
		if len(updates) == 0 {
			continue
		}
		updates["updated_at"] = time.Now().UTC()
		_ = db.Model(&orm.DocumentProcessingState{}).
			Where("dataset_id = ? AND document_id = ? AND revision = ? AND updated_at = ?", datasetID, task.DocID, base.Revision, base.UpdatedAt).
			Where("EXISTS (SELECT 1 FROM datasets d WHERE d.id = ? AND d.deleted_at IS NULL AND d.processing_revision = ?)", datasetID, dataset.ProcessingRevision).
			Where("EXISTS (SELECT 1 FROM tasks current_task WHERE current_task.id = ? AND current_task.deleted_at IS NULL AND current_task.lazyllm_task_id = ?)", task.ID, task.LazyllmTaskID).
			Where(`NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id = ? AND newer.doc_id = ? AND newer.deleted_at IS NULL
				AND `+newerProcessingAttempt+` AND (newer.created_at > ? OR (newer.created_at = ? AND newer.id > ?)))`, datasetID, task.DocID, task.CreatedAt, task.CreatedAt, task.ID).
			Updates(updates).Error
	}
}

// EnsureParsed upgrades one document on demand while preserving the
// knowledge base's configured default processing level.
func EnsureParsed(w http.ResponseWriter, r *http.Request) {
	datasetID, documentID := datasetIDFromPath(r), documentIDFromPath(r)
	_, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead)
	if !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	service, err := NewDocumentService(DocumentServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	caller, err := resolveDatasetCatalogCallerFromRequest(r)
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusForbidden)
		return
	}
	result, err := service.EnsureDocumentParsed(r, EnsureDocumentParsedRequest{
		ObserveOnly: r.Method == http.MethodGet,
		UserID:      userID, DatasetID: datasetID, DocumentID: documentID,
		Caller: caller,
	})
	if err != nil {
		var nativeFailure *nativeParseError
		if errors.As(err, &nativeFailure) && nativeFailure.content {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			common.ReplyJSON(w, result)
			return
		}
		if result.Status == "failed" && result.Error != nil {
			// Keep the failure HTTP status while preserving the task-specific
			// diagnosis for clients that understand parse results.
			common.ReplyErrWithData(w, "submit parse tasks failed", result, http.StatusBadGateway)
			return
		}
		common.ReplyErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	if r.Method == http.MethodGet {
		result.PDFStructure = observePDFStructure(r.Context(), datasetID, documentID)
	}
	if result.Status == "parsing" {
		w.WriteHeader(http.StatusAccepted)
	}
	common.ReplyJSON(w, result)
}

// ReadDocument returns authorized document text for chat and other read-only
// consumers. Unlike :content, this is a JSON endpoint: textual source files are
// read directly, while other formats use parsed root nodes. It intentionally does
// not require semantic chunks or a vector index.
func ReadDocument(w http.ResponseWriter, r *http.Request) {
	datasetID, documentID := datasetIDFromPath(r), documentIDFromPath(r)
	_, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead)
	if !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	service, err := NewDocumentService(DocumentServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	caller, err := resolveDatasetCatalogCallerFromRequest(r)
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusForbidden)
		return
	}
	result, err := service.GetDocument(r.Context(), DocumentReadRequest{
		UserID: userID, DatasetID: datasetID, DocumentID: documentID, IncludeContent: true,
		Caller: caller,
	})
	if err != nil {
		status := http.StatusInternalServerError
		var serviceErr *DocumentServiceError
		if errors.As(err, &serviceErr) {
			switch serviceErr.Code {
			case DocumentServiceInvalidArgument:
				status = http.StatusBadRequest
			case DocumentServiceForbidden:
				status = http.StatusForbidden
			case DocumentServiceNotFound:
				status = http.StatusNotFound
			case DocumentServiceUnavailable:
				status = http.StatusServiceUnavailable
			case DocumentServiceUnsupported:
				status = http.StatusUnprocessableEntity
			}
		}
		common.ReplyErr(w, err.Error(), status)
		return
	}
	common.ReplyJSON(w, map[string]any{
		"document_id":  result.Metadata.ID,
		"dataset_id":   result.Metadata.DatasetID,
		"file_name":    result.Metadata.Name,
		"parse_status": result.Metadata.ParseStatus,
		"content": map[string]any{
			"text":      result.Content.Text,
			"mime_type": result.Content.MIMEType,
			"truncated": result.Content.Truncated,
		},
	})
}
