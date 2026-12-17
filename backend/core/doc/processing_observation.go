package doc

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/store"
)

type processingSnapshot struct {
	dataset     orm.Dataset
	documents   []orm.Document
	states      map[string]orm.DocumentProcessingState
	tasks       map[string]orm.Task
	diagnostics map[[2]string][2]string
	external    map[[2]string]string // exact external task ID and document ID
	coreLoaded  bool
}

// Core ownership, latest tasks and processing revision are loaded together.
// External observations are bounded batches after the read-only Core snapshot;
// none of these results is published back into mutable stage state.
func loadProcessingSnapshot(ctx context.Context, db, lazyDB *gorm.DB, datasetID, documentID string, documentIDs ...[]string) (processingSnapshot, error) {
	return loadProcessingSnapshotWithReceipts(ctx, db, lazyDB, datasetID, documentID, false, documentIDs...)
}

type processingReadInTransaction struct{}

func loadProcessingSnapshotWithReceipts(ctx context.Context, db, lazyDB *gorm.DB, datasetID, documentID string, requireReceipt bool, documentIDs ...[]string) (processingSnapshot, error) {
	snapshot := processingSnapshot{diagnostics: map[[2]string][2]string{}, states: map[string]orm.DocumentProcessingState{}, tasks: map[string]orm.Task{}, external: map[[2]string]string{}}
	read := func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND deleted_at IS NULL", datasetID).Take(&snapshot.dataset).Error; err != nil {
			return err
		}
		var requestedIDs any
		docs := tx.Where("dataset_id = ? AND deleted_at IS NULL", datasetID)
		if documentID != "" {
			docs = docs.Where("id = ?", documentID)
		} else if len(documentIDs) > 0 {
			requestedIDs = orm.StringIDSet(tx, documentIDs[0])
			docs = docs.Where("id IN ?", requestedIDs)
		} else {
			docs = docs.Where("document_type <> ?", "FOLDER")
		}
		if err := docs.Find(&snapshot.documents).Error; err != nil {
			return err
		}
		if len(snapshot.documents) == 0 || (documentID == "" && len(documentIDs) == 0 && effectiveProcessingLevel(snapshot.dataset.ProcessingLevel) == ProcessingLevelStored) {
			return nil
		}
		var states []orm.DocumentProcessingState
		q := tx.Where("dataset_id = ?", datasetID)
		if documentID != "" {
			q = q.Where("document_id = ?", documentID)
		} else if len(documentIDs) > 0 {
			q = q.Where("document_id IN ?", requestedIDs)
		}
		if err := q.Find(&states).Error; err != nil {
			return err
		}
		for _, state := range states {
			snapshot.states[state.DocumentID] = state
		}
		var tasks []orm.Task
		q = tx.Where("tasks.dataset_id = ? AND tasks.deleted_at IS NULL", datasetID).
			Where("EXISTS (SELECT 1 FROM documents owned WHERE owned.id = tasks.doc_id AND owned.dataset_id = tasks.dataset_id AND owned.deleted_at IS NULL)")
		if documentID != "" {
			q = q.Where("tasks.doc_id = ?", documentID)
		} else if len(documentIDs) > 0 {
			q = q.Where("tasks.doc_id IN ?", requestedIDs)
		}
		if requireReceipt {
			q = q.Where("tasks.lazyllm_task_id <> ''")
		}
		// Creation order, not update order: an older task finishing late cannot win.
		q = q.Where(`NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id = tasks.dataset_id AND newer.doc_id = tasks.doc_id
			AND newer.deleted_at IS NULL AND (newer.created_at > tasks.created_at OR (newer.created_at = tasks.created_at AND newer.id > tasks.id))
			AND (` + newerProcessingAttempt + ` OR (COALESCE(tasks.lazyllm_task_id, '') = '' AND COALESCE(tasks.ext ->> 'processing_level', '') = '')))`)
		if err := q.Order("tasks.created_at DESC, tasks.id DESC").Find(&tasks).Error; err != nil {
			return err
		}
		for _, task := range tasks {
			selected, exists := snapshot.tasks[task.DocID]
			if exists {
				var selectedExt taskExt
				_ = json.Unmarshal(selected.Ext, &selectedExt)
				// A rejected explicit request is still useful when there is no
				// accepted index binding. Its diagnostic must not mask that binding.
				if selectedExt.IndexRequested && selected.LazyllmTaskID == "" && selectedExt.TaskState != string(TaskStateRunning) &&
					snapshot.states[task.DocID].IndexArtifactRef != "core-task:"+task.ID {
					continue
				}
				var ext taskExt
				_ = json.Unmarshal(task.Ext, &ext)
				if task.LazyllmTaskID == "" && ext.ProcessingLevel == "" {
					continue
				}
			}
			snapshot.tasks[task.DocID] = task
		}
		return nil
	}
	var err error
	// SQLite BEGIN IMMEDIATE already owns the connection. Opening a nested
	// read transaction here fails instead of sharing the deletion snapshot.
	if ctx.Value(processingReadInTransaction{}) == db {
		err = read(db)
	} else {
		err = db.WithContext(ctx).Transaction(read, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	if err != nil {
		return snapshot, err
	}
	snapshot.coreLoaded = true
	if lazyDB == nil || snapshot.dataset.KbID == "" {
		return snapshot, nil
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, document := range snapshot.documents {
		task := snapshot.tasks[document.ID]
		if document.LazyllmDocID != "" && task.LazyllmTaskID != "" && !seen[task.LazyllmTaskID] {
			ids = append(ids, task.LazyllmTaskID)
			seen[task.LazyllmTaskID] = true
		}
	}
	const batchSize = 500
	for start := 0; start < len(ids); start += batchSize {
		end := min(start+batchSize, len(ids))
		var rows []readonlyorm.LazyLLMDocServiceTaskRow
		if err := lazyDB.WithContext(ctx).Where("task_id IN ? AND kb_id = ?", ids[start:end], snapshot.dataset.KbID).Order("updated_at DESC, id DESC").Find(&rows).Error; err != nil {
			return snapshot, err
		}
		for _, row := range rows {
			key := [2]string{row.TaskID, row.DocID}
			if _, exists := snapshot.external[key]; !exists {
				status, code, message := externalProcessingResult(row)
				snapshot.external[key] = status
				snapshot.diagnostics[key] = [2]string{code, message}
			}
		}
	}
	return snapshot, nil
}

// The external task is scoped to the exact task and document. Ordinary success
// callbacks carry code 200 and must not be treated as errors.
func externalProcessingResult(row readonlyorm.LazyLLMDocServiceTaskRow) (status, code, message string) {
	status = strings.TrimSpace(row.Status)
	if row.ErrorCode != nil && strings.TrimSpace(*row.ErrorCode) != "200" {
		code = strings.TrimSpace(*row.ErrorCode)
	}
	if row.ErrorMsg != nil && !strings.EqualFold(strings.TrimSpace(*row.ErrorMsg), "success") {
		message = strings.TrimSpace(*row.ErrorMsg)
	}
	if code != "" || message != "" {
		status = "FAILED"
	}
	if message == "" && row.Message != nil && !strings.EqualFold(strings.TrimSpace(*row.Message), "success") {
		message = strings.TrimSpace(*row.Message)
	}
	return
}

func unknownProcessingState(document orm.Document) orm.DocumentProcessingState {
	return orm.DocumentProcessingState{DatasetID: document.DatasetID, DocumentID: document.ID, ParseStatus: "unknown", ChunkStatus: "unknown", IndexStatus: "unknown"}
}

// Views can still show local evidence during a parser outage. Mutations and
// deletion guards use the strict loader so a failed lookup never admits work.
func loadDisplaySnapshot(ctx context.Context, db, lazyDB *gorm.DB, datasetID string, ids ...[]string) (processingSnapshot, error) {
	snapshot, err := loadProcessingSnapshot(ctx, db, lazyDB, datasetID, "", ids...)
	if err != nil && snapshot.coreLoaded && ctx.Err() == nil {
		// Never combine a partial external read with a missing receipt.
		snapshot.external = nil
		snapshot.diagnostics = nil
		return snapshot, nil
	}
	return snapshot, err
}

func (snapshot processingSnapshot) display(document orm.Document) (orm.DocumentProcessingState, string) {
	state, raw := snapshot.observe(document)
	task := snapshot.tasks[document.ID]
	if snapshot.external == nil && task.LazyllmTaskID != "" && raw == "WAITING" {
		// An unavailable parser database cannot confirm that a submitted
		// request is still waiting. Preserve independent completed stages.
		raw = "UNKNOWN"
		for _, stage := range []*string{&state.ParseStatus, &state.ChunkStatus, &state.IndexStatus} {
			if *stage == "queued" || *stage == "running" {
				*stage = "unknown"
			}
		}
	}
	if state.EmbeddingVersion == embeddingVersionReembedManual && state.IndexArtifactRef != "core-task:"+task.ID &&
		(state.ParseStatus == "running" || state.ParseStatus == "queued") {
		// Clearing vectors can leave an old dispatch latch behind. A prior
		// receipt alone cannot establish that its text survived that reset.
		state.ParseStatus = "unknown"
		var ext taskExt
		_ = json.Unmarshal(task.Ext, &ext)
		if state.ChunkStatus == "succeeded" && task.LazyllmTaskID != "" && ext.ProcessingRevision == snapshot.dataset.ProcessingRevision &&
			NormalizeTaskStateForUI(snapshot.external[[2]string{task.LazyllmTaskID, document.LazyllmDocID}]) == "SUCCESS" {
			state.ParseStatus = "succeeded"
			state.ParseErrorCode, state.ParseErrorMessage = "", ""
		}
	}
	return state, raw
}

// Project current failures and resets after pagination using exact task
// bindings. An index failure leaves the document's parsed content available.
func applyDocumentProcessingStages(ctx context.Context, datasetID string, rows []mergedDocRow) error {
	if len(rows) == 0 {
		return nil
	}
	rowByDocument := make(map[string]int, len(rows))
	ids := make([]string, 0, len(rows))
	for i, row := range rows {
		rowByDocument[row.DocID] = i
		ids = append(ids, row.DocID)
	}
	db := store.DB()
	var candidates []string
	if err := db.WithContext(ctx).Model(&orm.DocumentProcessingState{}).
		Where("dataset_id = ? AND document_id IN ?", datasetID, orm.StringIDSet(db, ids)).
		Where("embedding_version IN ? OR index_status IN ? OR parse_status IN ?", []string{embeddingVersionReembedManual, embeddingVersionRebuildRequired}, []string{"failed", "queued", "running"}, []string{"running", "queued", "failed"}).
		Pluck("document_id", &candidates).Error; err != nil {
		return err
	}
	for _, row := range rows {
		// Even SUCCESS can be a late receipt from a superseded task.
		switch strings.ToUpper(strings.TrimSpace(row.DocumentStage)) {
		case "SUCCESS", "SUBMITTED", "SUSPENDED", "STARTED", "PROCESSING", "CANCELED", "WAITING", "WORKING", "RUNNING", "DOCUMENT_PARSING", "DOCUMENT_QUEUED", "FAILED", "DOCUMENT_PARSING_FAILED", "DOCUMENT_FAILED":
			candidates = append(candidates, row.DocID)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	snapshot, err := loadDisplaySnapshot(ctx, db, store.LazyLLMDB(), datasetID, candidates)
	if err != nil {
		return err
	}
	for _, document := range snapshot.documents {
		if isFolderLikeDocument(document) {
			continue
		}
		row := &rows[rowByDocument[document.ID]]
		state, raw := snapshot.display(document)
		row.ProcessingError = snapshot.diagnostic(document, state, raw)
		version := snapshot.states[document.ID].EmbeddingVersion
		if state.ParseStatus == "succeeded" && (state.IndexStatus == "queued" || state.IndexStatus == "running" ||
			(row.ProcessingError != nil && row.ProcessingError.Stage == "index")) {
			row.DocumentStage = "SUCCESS"
		} else if task := snapshot.tasks[document.ID]; task.LazyllmTaskID != "" && raw != "" {
			// The merged row can contain an older callback that arrived late.
			// Use the exact receipt selected by Core creation order instead.
			switch current := NormalizeTaskStateForUI(raw); current {
			case "SUCCESS", "FAILED", "WAITING", "WORKING", "CANCELED", "UNKNOWN":
				row.DocumentStage = current
			}
		}
		if version != embeddingVersionReembedManual && version != embeddingVersionRebuildRequired {
			continue
		}
		switch state.ParseStatus {
		case "running":
			row.DocumentStage = "DOCUMENT_PARSING"
		case "succeeded":
			row.DocumentStage = "SUCCESS"
		case "failed":
			row.DocumentStage = "DOCUMENT_PARSING_FAILED"
		default:
			row.DocumentStage = "DOCUMENT_REPARSE_REQUIRED"
		}
	}
	return nil
}

func (snapshot processingSnapshot) observe(document orm.Document) (orm.DocumentProcessingState, string) {
	state, exists := snapshot.states[document.ID]
	if !exists {
		state = unknownProcessingState(document)
	}
	task, hasTask := snapshot.tasks[document.ID]
	var ext taskExt
	_ = json.Unmarshal(task.Ext, &ext)
	if ext.IndexRequested && ext.ProcessingRevision == snapshot.dataset.ProcessingRevision &&
		task.LazyllmTaskID == "" && ext.TaskState == string(TaskStateFailed) {
		state.IndexStatus = "failed"
		state.IndexErrorCode = "INDEX_SUBMIT_FAILED"
		state.IndexErrorMessage = ext.ErrorMessage
		return state, ""
	}
	if state.EmbeddingVersion == embeddingVersionReembedManual && (!hasTask || state.IndexArtifactRef != "core-task:"+task.ID) {
		state.IndexStatus = "pending"
		return state, ""
	}
	if state.EmbeddingVersion == embeddingVersionRebuildRequired {
		state.IndexStatus = "pending"
	}
	// Pending defaults are not evidence that an unrequested stage is queued.
	// Preserve persisted terminal results, then overlay proven current task stages.
	for _, stage := range []*string{&state.ChunkStatus, &state.IndexStatus} {
		if stage == &state.IndexStatus && state.EmbeddingVersion == embeddingVersionRebuildRequired {
			continue
		}
		if *stage != "succeeded" && *stage != "failed" {
			*stage = "unknown"
		}
	}
	if !hasTask {
		return state, ""
	}
	if ext.ProcessingLevel == ProcessingLevelStored {
		return state, ""
	}
	// An upload receipt for an original-only paper is not a parser result.
	// Older receipts have no submitted level or remote task ID.
	if snapshot.dataset.Scene == "academic_papers" && task.TaskType == string(TaskTypeParseUploaded) &&
		task.LazyllmTaskID == "" && ext.ProcessingLevel == "" && ext.TaskState == string(TaskStateSucceeded) {
		return state, ""
	}
	nativeIndexing := (state.ParseArtifactRef != "" || (state.EmbeddingVersion == embeddingVersionRebuildRequired && state.ParseStatus == "succeeded") || state.EmbeddingVersion == embeddingVersionReembedPending || (state.EmbeddingVersion == embeddingVersionReembedManual && state.ParseStatus == "succeeded")) && ext.ProcessingLevel == ProcessingLevelIndexed
	if nativeIndexing && (state.IndexArtifactRef != "core-task:"+task.ID || ext.ProcessingRevision != snapshot.dataset.ProcessingRevision) {
		return state, ""
	}
	raw := strings.TrimSpace(ext.TaskState)
	key := [2]string{task.LazyllmTaskID, document.LazyllmDocID}
	detail := snapshot.diagnostics[key]
	if task.LazyllmTaskID != "" {
		// Submission alone is not evidence that the external task is running.
		raw = snapshot.external[key]
		if raw == "" {
			raw = "UNKNOWN"
			if ext.IndexRequested && ext.TaskState == string(TaskStateRunning) {
				raw = "WAITING"
			}
		}
	} else if ext.IndexRequested {
		if ext.TaskState == string(TaskStateRunning) {
			raw = "WAITING"
		}
		detail[1] = ext.ErrorMessage
	}
	status := ""
	switch NormalizeTaskStateForUI(raw) {
	case "SUCCESS":
		status = "succeeded"
	case "FAILED", "CANCELED":
		status = "failed"
	case "WORKING", "WAITING":
		status = "running"
	case "UNKNOWN":
		status = "unknown"
	}
	if status == "" {
		return state, raw
	}
	currentIndex := ext.ProcessingLevel == ProcessingLevelIndexed && ext.ProcessingRevision == snapshot.dataset.ProcessingRevision
	vectorFailure := currentIndex && status == "failed" && isVectorWriteFailure(detail[1])
	reembed := currentIndex && ext.ReparseMode == "slice_and_embed" && state.ParseStatus == "succeeded"
	// The vector store receives records after text persistence on this path.
	// For a reembed, the earlier successful parse is still usable.
	if nativeIndexing || reembed || vectorFailure {
		if vectorFailure {
			state.ParseStatus = "succeeded"
			state.ParseErrorCode, state.ParseErrorMessage = "", ""
		}
		state.IndexStatus = status
		if ext.IndexRequested && NormalizeTaskStateForUI(raw) == "WAITING" {
			state.IndexStatus = "queued"
		}
		if status == "failed" && detail[1] != "" {
			state.IndexErrorCode, state.IndexErrorMessage = detail[0], detail[1]
		} else if !task.CreatedAt.Before(state.UpdatedAt) || status != "failed" {
			state.IndexErrorCode, state.IndexErrorMessage = "", ""
		}
		return state, raw
	}
	// A newer task must not inherit an older attempt's failure details.
	if !task.CreatedAt.Before(state.UpdatedAt) || status != "failed" {
		state.ParseErrorCode = ""
		state.ParseErrorMessage = ""
		state.ChunkErrorCode = ""
		state.ChunkErrorMessage = ""
		state.IndexErrorCode = ""
		state.IndexErrorMessage = ""
	}
	state.ParseStatus = status
	if status == "failed" && detail[1] != "" {
		state.ParseErrorCode, state.ParseErrorMessage = detail[0], detail[1]
		for _, stage := range []*string{&state.ChunkStatus, &state.IndexStatus} {
			if *stage != "succeeded" {
				*stage = "unknown"
			}
		}
		return state, raw
	}
	// Historical tasks prove parsing only. Other stages require the level and
	// revision actually submitted, not today's library default.
	if ext.ProcessingRevision != snapshot.dataset.ProcessingRevision {
		return state, raw
	}
	if ext.ProcessingLevel == ProcessingLevelChunked || ext.ProcessingLevel == ProcessingLevelIndexed {
		state.ChunkStatus = status
	}
	if ext.ProcessingLevel == ProcessingLevelIndexed {
		state.IndexStatus = status
		if ext.IndexRequested && NormalizeTaskStateForUI(raw) == "WAITING" {
			state.IndexStatus = "queued"
		}
	}
	return state, raw
}

func (snapshot processingSnapshot) observedProcessingLevel(task orm.Task, state orm.DocumentProcessingState) string {
	var ext taskExt
	_ = json.Unmarshal(task.Ext, &ext)
	if ext.ProcessingRevision == snapshot.dataset.ProcessingRevision {
		switch ext.ProcessingLevel {
		case ProcessingLevelParsed, ProcessingLevelChunked, ProcessingLevelIndexed:
			return ext.ProcessingLevel
		}
	}
	// Legacy tasks can still prove a completed stage through the observed
	// document state. Seeded pending values alone do not prove a submission.
	switch {
	case state.IndexStatus == "succeeded" || state.IndexStatus == "failed":
		return ProcessingLevelIndexed
	case state.ChunkStatus == "succeeded" || state.ChunkStatus == "failed":
		return ProcessingLevelChunked
	case state.ParseStatus == "succeeded" || state.ParseStatus == "failed" || state.ParseStatus == "running",
		task.LazyllmTaskID != "", ext.MarketSubmission == "submitting":
		return ProcessingLevelParsed
	default:
		return ProcessingLevelStored
	}
}

func ObserveDocumentProcessingDetails(ctx context.Context, db, lazyDB *gorm.DB, document orm.Document) (orm.DocumentProcessingState, string, *ProcessingDiagnostic, error) {
	snapshot, err := loadProcessingSnapshot(ctx, db, lazyDB, document.DatasetID, document.ID)
	if err != nil {
		return unknownProcessingState(document), "UNKNOWN", nil, err
	}
	if len(snapshot.documents) == 0 {
		return unknownProcessingState(document), "UNKNOWN", nil, gorm.ErrRecordNotFound
	}
	current := snapshot.documents[0]
	if current.ResourceVersion != document.ResourceVersion || current.LazyllmDocID != document.LazyllmDocID {
		return unknownProcessingState(document), "UNKNOWN", nil, nil
	}
	state, raw := snapshot.observe(current)
	return state, raw, snapshot.diagnostic(current, state, raw), nil
}

func (snapshot processingSnapshot) diagnostic(document orm.Document, state orm.DocumentProcessingState, raw string) *ProcessingDiagnostic {
	task := snapshot.tasks[document.ID]
	detail := snapshot.diagnostics[[2]string{task.LazyllmTaskID, document.LazyllmDocID}]
	if task.LazyllmTaskID == "" {
		var ext taskExt
		_ = json.Unmarshal(task.Ext, &ext)
		detail[1] = ext.ErrorMessage
	}
	return processingDiagnostic(state, task, raw, detail[0], detail[1])
}

func datasetProcessingCoverage(ctx context.Context, db, lazyDB *gorm.DB, dataset orm.Dataset) (ProcessingCoverage, error) {
	snapshot, err := loadDisplaySnapshot(ctx, db, lazyDB, dataset.ID)
	if err != nil {
		return ProcessingCoverage{}, err
	}
	result := ProcessingCoverage{Total: int64(len(snapshot.documents))}
	level := effectiveProcessingLevel(snapshot.dataset.ProcessingLevel)
	for _, row := range snapshot.documents {
		if level == ProcessingLevelStored {
			result.Available++
			continue
		}
		state, _ := snapshot.display(row)
		status := state.ParseStatus
		if level == ProcessingLevelChunked {
			status = state.ChunkStatus
		} else if level == ProcessingLevelIndexed {
			status = state.IndexStatus
		}
		if status == "succeeded" {
			result.Available++
		}
		if state.ParseStatus == "failed" || state.ChunkStatus == "failed" || state.IndexStatus == "failed" {
			result.Failed++
		} else if state.ParseStatus == "running" || state.ChunkStatus == "running" || (state.IndexStatus == "running" || state.IndexStatus == "queued") {
			result.Processing++
		}
	}
	return result, nil
}
