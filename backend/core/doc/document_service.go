package doc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
	"lazymind/core/systemdeps"
)

const documentContentMaxBytes int64 = 1024 * 1024

type DocumentServiceErrorCode string

const (
	DocumentServiceInvalidArgument DocumentServiceErrorCode = "INVALID_ARGUMENT"
	DocumentServiceNotFound        DocumentServiceErrorCode = "NOT_FOUND"
	DocumentServiceForbidden       DocumentServiceErrorCode = "FORBIDDEN"
	DocumentServiceUnavailable     DocumentServiceErrorCode = "UNAVAILABLE"
	DocumentServiceUnsupported     DocumentServiceErrorCode = "UNSUPPORTED"
	DocumentServiceInternal        DocumentServiceErrorCode = "INTERNAL"
)

type DocumentServiceError struct {
	Code    DocumentServiceErrorCode
	Message string
	Err     error
}

func (e *DocumentServiceError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *DocumentServiceError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type DocumentServiceDeps struct {
	DB     *gorm.DB
	LazyDB *gorm.DB
}

type DocumentService struct {
	db                *gorm.DB
	lazyDB            *gorm.DB
	loadRecordCounter *int
}

func NewDocumentService(deps DocumentServiceDeps) (*DocumentService, error) {
	if deps.DB == nil {
		return nil, &DocumentServiceError{Code: DocumentServiceInternal, Message: "gorm db is required"}
	}
	lazyDB := deps.LazyDB
	if lazyDB == nil {
		lazyDB = deps.DB
	}
	return &DocumentService{db: deps.DB, lazyDB: lazyDB}, nil
}

type DocumentGetRequest struct {
	UserID     string
	DatasetID  string
	DocumentID string
	Caller     DatasetCatalogCaller
}

type DocumentContentRequest struct {
	UserID     string
	DatasetID  string
	DocumentID string
	Caller     DatasetCatalogCaller
}

type DocumentChunksRequest struct {
	UserID     string
	DatasetID  string
	DocumentID string
	PageToken  string
	PageSize   int
	// SegmentGroup lets callers read the same group that is shown in the
	// document UI. Empty keeps the historical auto-selected group.
	SegmentGroup string
	Caller       DatasetCatalogCaller
}

// DocumentReadRequest describes one document read and its optional expansions.
// The individual public methods below remain available for existing callers.
type DocumentReadRequest struct {
	UserID         string
	DatasetID      string
	DocumentID     string
	IncludeContent bool
	IncludeChunks  bool
	PageToken      string
	PageSize       int
	Caller         DatasetCatalogCaller
}

type DocumentReadResult struct {
	Metadata DocumentMetadata
	Content  *DocumentContent
	Chunks   *DocumentChunksResult
}

type DocumentMetadata struct {
	ProcessingError         *ProcessingDiagnostic
	ID                      string
	DatasetID               string
	Name                    string
	RelativePath            string
	Source                  string
	Tags                    []string
	ProcessingLevel         string
	ObservedProcessingLevel string
	ProcessingState         orm.DocumentProcessingState
	OriginalAvailable       bool
	ParseStatus             string
	MIMEType                string
	SizeBytes               int64
	CreatedAt               time.Time
	UpdatedAt               time.Time
	CreatedBy               string
	OriginalFile            *DocumentFileRef
}

type DocumentFileRef struct {
	FileName    string
	DownloadURL string
}

type DocumentContent struct {
	Text         string
	MIMEType     string
	Truncated    bool
	needsParsing bool
}

type DocumentChunk struct {
	ID           string
	Text         string
	Number       int32
	LayoutBlocks *[]DocumentLayoutBlock
}

type DocumentLayoutBlock struct {
	Text string
	Page int
	BBox []float64
}

type DocumentChunksResult struct {
	Chunks        []DocumentChunk
	TotalSize     int32
	NextPageToken string
}

type documentServiceRecord struct {
	diagnostic *ProcessingDiagnostic
	dataset    orm.Dataset
	row        orm.Document
	ext        documentExt
	lazy       *readonlyorm.LazyLLMDocRow
	taskData   string
	taskStat   string
	processing orm.DocumentProcessingState
}

func prebuiltDocumentReady(ext documentExt, state orm.DocumentProcessingState) error {
	if ext.PrebuiltPath != "" && state.ChunkStatus != "succeeded" {
		return &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "预切片正文尚未导入完成"}
	}
	return nil
}

func requirePrebuiltDocumentReady(w http.ResponseWriter, r *http.Request, row orm.Document, ext documentExt) bool {
	if ext.PrebuiltPath == "" {
		return true
	}
	state, _, _, err := ObserveDocumentProcessingDetails(r.Context(), store.DB(), store.LazyLLMDB(), row)
	if err != nil || prebuiltDocumentReady(ext, state) != nil {
		common.ReplyErr(w, "预切片正文尚未导入完成", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func (s *DocumentService) GetDocumentMetadata(ctx context.Context, req DocumentGetRequest) (DocumentMetadata, error) {
	rec, err := s.loadRecord(ctx, req.UserID, req.DatasetID, req.DocumentID, req.Caller)
	if err != nil {
		return DocumentMetadata{}, err
	}
	return rec.metadata(), nil
}

func (s *DocumentService) ReadDocumentContent(ctx context.Context, req DocumentContentRequest) (DocumentContent, error) {
	rec, err := s.loadRecord(ctx, req.UserID, req.DatasetID, req.DocumentID, req.Caller)
	if err != nil {
		return DocumentContent{}, err
	}
	return readDocumentContentFromRecord(rec)
}

func (s *DocumentService) ListDocumentChunks(ctx context.Context, req DocumentChunksRequest) (DocumentChunksResult, error) {
	rec, err := s.loadRecord(ctx, req.UserID, req.DatasetID, req.DocumentID, req.Caller)
	if err != nil {
		return DocumentChunksResult{}, err
	}
	return listDocumentChunksFromRecord(ctx, rec, req.DatasetID, req.DocumentID, req.PageToken, req.PageSize, req.SegmentGroup)
}

// EnsureDocumentChunks asks the parsing service to materialize and persist the
// requested group. It is intended for documents created at a read-only
// processing level, where the source has been parsed but derived chunks have
// not been generated yet.
func (s *DocumentService) EnsureDocumentChunks(r *http.Request, req DocumentChunksRequest) error {
	rec, err := s.loadRecord(r.Context(), req.UserID, req.DatasetID, req.DocumentID, req.Caller)
	if err != nil {
		return err
	}
	kbID := strings.TrimSpace(rec.dataset.KbID)
	if kbID == "" {
		return &DocumentServiceError{Code: DocumentServiceInternal, Message: "knowledge backend id is empty"}
	}
	docID := strings.TrimSpace(rec.row.LazyllmDocID)
	if docID == "" {
		return &DocumentServiceError{Code: DocumentServiceNotFound, Message: "parsed document is not available"}
	}
	group := strings.TrimSpace(req.SegmentGroup)
	if group == "" {
		group = "block"
	}
	_, err = callExternalReparseDocs(r, reparseRequest{
		DocIDs:         []string{docID},
		KbID:           kbID,
		NgNames:        []string{group},
		Strategy:       "rebuild",
		IdempotencyKey: "ensure-chunks-" + req.DatasetID + "-" + req.DocumentID + "-" + group,
	})
	return err
}

// GetDocument loads and authorizes the document once, then evaluates only the
// optional expansions requested by the caller.
func (s *DocumentService) GetDocument(ctx context.Context, req DocumentReadRequest) (DocumentReadResult, error) {
	rec, err := s.loadRecord(ctx, req.UserID, req.DatasetID, req.DocumentID, req.Caller)
	if err != nil {
		return DocumentReadResult{}, err
	}
	result := DocumentReadResult{Metadata: rec.metadata()}
	if req.IncludeContent {
		content, err := readDocumentContentFromRecord(rec)
		if err != nil {
			return DocumentReadResult{}, err
		}
		if content.needsParsing {
			request, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, "/documents:ensure-parsed", nil)
			if requestErr != nil {
				return DocumentReadResult{}, requestErr
			}
			request.Header.Set("X-User-Id", req.UserID)
			request.Header.Set("Authorization", req.Caller.Authorization)
			request.Header.Set("X-Tenant-Id", req.Caller.TenantID)
			request.Header.Set("X-User-Role", req.Caller.UserRole)
			if waitErr := s.EnsureDocumentParsedAndWait(request, EnsureDocumentParsedRequest{
				UserID: req.UserID, DatasetID: req.DatasetID, DocumentID: req.DocumentID, Caller: req.Caller,
			}); waitErr != nil {
				return DocumentReadResult{}, waitErr
			}
			roots, rootErr := s.ListDocumentChunks(ctx, DocumentChunksRequest{UserID: req.UserID, DatasetID: req.DatasetID, DocumentID: req.DocumentID, PageSize: 200, SegmentGroup: RootNodeGroup, Caller: req.Caller})
			if rootErr != nil {
				return DocumentReadResult{}, rootErr
			}
			parts := make([]string, 0, len(roots.Chunks))
			for _, root := range roots.Chunks {
				if value := strings.TrimSpace(root.Text); value != "" {
					parts = append(parts, value)
				}
			}
			content.Text = strings.Join(parts, "\n")
		}
		result.Content = &content
	}
	if req.IncludeChunks {
		chunks, err := listDocumentChunksFromRecord(ctx, rec, req.DatasetID, req.DocumentID, req.PageToken, req.PageSize, "")
		if err != nil {
			return DocumentReadResult{}, err
		}
		result.Chunks = &chunks
	}
	return result, nil
}

func readDocumentContentFromRecord(rec documentServiceRecord) (DocumentContent, error) {
	if err := prebuiltDocumentReady(rec.ext, rec.processing); err != nil {
		return DocumentContent{}, err
	}
	if artifact, err := readBaseArtifact(context.Background(), rec); err != nil {
		return DocumentContent{}, err
	} else if artifact != nil {
		parts := make([]string, 0, len(artifact.Roots))
		for _, node := range artifact.Roots {
			parts = append(parts, node.Text)
		}
		text := strings.Join(parts, "\n")
		truncated := int64(len(text)) > documentContentMaxBytes
		if truncated {
			text = text[:documentContentMaxBytes]
		}
		return DocumentContent{Text: text, MIMEType: "text/plain", Truncated: truncated}, nil
	}
	storedPath := previewPathForContent(rec.ext)
	mimeType := previewContentTypeForContent(rec.ext)
	filename := previewFilenameForContent(rec.ext)
	if filename == "" {
		filename = strings.TrimSpace(rec.row.DisplayName)
	}
	if mimeType == "" {
		mimeType = detectDocumentContentType(filename, storedPath, "")
	}
	if !isSafeTextDocumentContent(mimeType, filename, storedPath) {
		return DocumentContent{MIMEType: mimeType, needsParsing: true}, nil
	}
	if strings.TrimSpace(storedPath) == "" {
		return DocumentContent{}, &DocumentServiceError{Code: DocumentServiceNotFound, Message: "document file not found"}
	}
	text, truncated, err := readDocumentTextFile(storedPath, documentContentMaxBytes)
	if err != nil {
		return DocumentContent{}, err
	}
	return DocumentContent{Text: text, MIMEType: mimeType, Truncated: truncated}, nil
}

func listDocumentChunksFromRecord(ctx context.Context, rec documentServiceRecord, datasetID, documentID, pageToken string, requestedPageSize int, requestedGroup string) (DocumentChunksResult, error) {
	if err := prebuiltDocumentReady(rec.ext, rec.processing); err != nil {
		return DocumentChunksResult{}, err
	}
	if artifact, err := readBaseArtifact(ctx, rec); err != nil {
		return DocumentChunksResult{}, err
	} else if artifact != nil && (rec.row.LazyllmDocID == "" || !systemdeps.PythonComponentActive("rag") ||
		useBaseChunks(ctx, datasetID, documentID)) {
		return baseDocumentChunks(artifact, pageToken, requestedPageSize, requestedGroup)
	}
	lazyDocID := strings.TrimSpace(rec.row.LazyllmDocID)
	if lazyDocID == "" {
		return DocumentChunksResult{Chunks: []DocumentChunk{}, TotalSize: 0}, nil
	}
	pageSize := normalizeDocumentChunkPageSize(requestedPageSize)
	offset, err := parseDatasetPageToken(pageToken)
	if err != nil {
		return DocumentChunksResult{}, &DocumentServiceError{Code: DocumentServiceInvalidArgument, Message: "invalid page_token", Err: err}
	}
	if offset%pageSize != 0 {
		return DocumentChunksResult{}, &DocumentServiceError{Code: DocumentServiceInvalidArgument, Message: "page_token offset must align with page_size", Err: fmt.Errorf("unaligned page token offset")}
	}
	page := offset/pageSize + 1
	kbID := strings.TrimSpace(rec.dataset.KbID)
	if kbID == "" {
		return DocumentChunksResult{}, &DocumentServiceError{Code: DocumentServiceInternal, Message: "knowledge backend id is empty"}
	}
	algoID := parseDatasetAlgo(rec.dataset.Ext).AlgoID
	group := strings.TrimSpace(requestedGroup)
	if group == "" {
		group = resolveDefaultChunkSegmentGroup(ctx, algoID, "DocumentService.ListDocumentChunks")
	}
	queryURL := buildChunksURL(kbID, algoID, lazyDocID, group, page, pageSize)
	raw, err := fetchDocumentChunkPayload(ctx, queryURL)
	if err != nil {
		fallbackURL := buildParserChunksURL(kbID, algoID, lazyDocID, group, page, pageSize)
		fallbackRaw, fallbackErr := fetchDocumentChunkPayload(ctx, fallbackURL)
		if fallbackErr != nil {
			return DocumentChunksResult{}, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "query document chunks failed", Err: fmt.Errorf("%w; fallback parser chunks failed: %v", err, fallbackErr)}
		}
		raw = fallbackRaw
	}
	segments, total, next := parseChunkSearchResponse(datasetID, documentID, raw, page, pageSize)
	chunks := make([]DocumentChunk, 0, len(segments))
	for _, segment := range segments {
		text := segment.Text
		var layoutBlocks []DocumentLayoutBlock
		if group == RootNodeGroup {
			text, layoutBlocks = rootNodeContent(text)
		}
		var layoutBlockPointer *[]DocumentLayoutBlock
		if len(layoutBlocks) > 0 {
			layoutBlockPointer = &layoutBlocks
		}
		chunks = append(chunks, DocumentChunk{ID: segment.SegmentID, Text: text, Number: segment.Number, LayoutBlocks: layoutBlockPointer})
	}
	return DocumentChunksResult{Chunks: chunks, TotalSize: total, NextPageToken: next}, nil
}

// rootNodePlainText unwraps LazyLLM root nodes. A root chunk is commonly a
// JSON array whose elements are themselves JSON-encoded node objects. Feature
// consumers need the nodes' content, not the serialization envelope.
func rootNodePlainText(raw string) string {
	text, _ := rootNodeContent(raw)
	return text
}

func rootNodeContent(raw string) (string, []DocumentLayoutBlock) {
	var entries []json.RawMessage
	if json.Unmarshal([]byte(raw), &entries) != nil || len(entries) == 0 {
		return raw, nil
	}
	parts := make([]string, 0, len(entries))
	blocks := make([]DocumentLayoutBlock, 0, len(entries))
	for _, entry := range entries {
		payload := entry
		var encoded string
		if json.Unmarshal(entry, &encoded) == nil {
			payload = json.RawMessage(encoded)
		}
		var node struct {
			Content  string `json:"content"`
			Metadata struct {
				Page int       `json:"page"`
				BBox []float64 `json:"bbox"`
			} `json:"metadata"`
		}
		if json.Unmarshal(payload, &node) == nil && strings.TrimSpace(node.Content) != "" {
			parts = append(parts, node.Content)
			if len(node.Metadata.BBox) == 4 {
				blocks = append(blocks, DocumentLayoutBlock{Text: node.Content, Page: node.Metadata.Page + 1, BBox: node.Metadata.BBox})
			}
		}
	}
	if len(parts) == 0 {
		return raw, nil
	}
	return strings.Join(parts, "\n\n"), blocks
}

func (s *DocumentService) loadRecord(ctx context.Context, userID, datasetID, documentID string, caller DatasetCatalogCaller) (documentServiceRecord, error) {
	if s != nil && s.loadRecordCounter != nil {
		*s.loadRecordCounter = *s.loadRecordCounter + 1
	}
	if s == nil || s.db == nil {
		return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceInternal, Message: "document service is not configured"}
	}
	userID = strings.TrimSpace(userID)
	datasetID = strings.TrimSpace(datasetID)
	documentID = strings.TrimSpace(documentID)
	if userID == "" {
		return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceInvalidArgument, Message: "user_id is required"}
	}
	if datasetID == "" {
		return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceInvalidArgument, Message: "dataset_id is required"}
	}
	if documentID == "" {
		return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceInvalidArgument, Message: "document_id is required"}
	}
	caller.UserID = firstNonEmpty(strings.TrimSpace(caller.UserID), userID)
	ds, err := s.requireDatasetRead(ctx, userID, datasetID, caller)
	if err != nil {
		return documentServiceRecord{}, err
	}
	var row orm.Document
	if err := s.db.WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", documentID, datasetID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceNotFound, Message: "document not found", Err: err}
		}
		return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "query document failed", Err: err}
	}
	var ext documentExt
	_ = json.Unmarshal(row.Ext, &ext)
	rec := documentServiceRecord{dataset: ds, row: row, ext: ext}
	lazyDocID := strings.TrimSpace(row.LazyllmDocID)
	if lazyDocID != "" {
		if lazy, err := s.loadLazyDocument(ctx, lazyDocID); err != nil {
			return documentServiceRecord{}, err
		} else if lazy != nil {
			rec.lazy = lazy
		}
		rec.taskData = s.latestTaskDataSource(ctx, row.ID)

	}
	rec.processing, rec.taskStat, rec.diagnostic, err = ObserveDocumentProcessingDetails(ctx, s.db, s.lazyDB, row)
	if err != nil {
		return documentServiceRecord{}, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "query document failed", Err: err}
	}
	return rec, nil
}

func (s *DocumentService) requireDatasetRead(ctx context.Context, userID, datasetID string, caller DatasetCatalogCaller) (orm.Dataset, error) {
	var ds orm.Dataset
	if err := s.db.WithContext(ctx).Where("id = ? AND deleted_at IS NULL", datasetID).Take(&ds).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return orm.Dataset{}, &DocumentServiceError{Code: DocumentServiceNotFound, Message: "dataset not found", Err: err}
		}
		return orm.Dataset{}, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "query dataset failed", Err: err}
	}
	if resourceTenant(ds.TenantID) != resourceTenant(caller.TenantID) {
		return orm.Dataset{}, &DocumentServiceError{Code: DocumentServiceNotFound, Message: "dataset not found"}
	}
	if !canAccessDataset(&ds, userID, acl.PermissionDatasetRead) {
		return orm.Dataset{}, &DocumentServiceError{Code: DocumentServiceForbidden, Message: "dataset forbidden"}
	}
	return ds, nil
}

func (s *DocumentService) loadLazyDocument(ctx context.Context, lazyDocID string) (*readonlyorm.LazyLLMDocRow, error) {
	if s.lazyDB == nil {
		return nil, nil
	}
	var row readonlyorm.LazyLLMDocRow
	err := s.lazyDB.WithContext(ctx).Table((readonlyorm.LazyLLMDocRow{}).TableName()).Where("doc_id = ?", lazyDocID).Take(&row).Error
	if err == nil {
		return &row, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return nil, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "query readonly document failed", Err: err}
}

func (s *DocumentService) latestTaskDataSource(ctx context.Context, docID string) string {
	var task orm.Task
	if err := s.db.WithContext(ctx).Where("doc_id = ? AND deleted_at IS NULL", docID).Order("updated_at DESC").Take(&task).Error; err != nil {
		return ""
	}
	var ext taskExt
	_ = json.Unmarshal(task.Ext, &ext)
	return strings.TrimSpace(ext.DataSourceType)
}

func (r documentServiceRecord) metadata() DocumentMetadata {
	row := r.row
	ext := r.ext
	displayName := firstNonEmpty(strings.TrimSpace(row.DisplayName), strings.TrimSpace(ext.OriginalFilename), strings.TrimSpace(ext.StoredName))
	if r.lazy != nil {
		displayName = firstNonEmpty(strings.TrimSpace(row.DisplayName), strings.TrimSpace(r.lazy.Filename), displayName)
	}
	if displayName == "" {
		displayName = row.ID
	}
	size := ext.FileSize
	if size == 0 && r.lazy != nil && r.lazy.SizeBytes != nil {
		size = int64(*r.lazy.SizeBytes)
	}
	source := firstNonEmpty(r.taskData, "LOCAL_FILE")
	if r.lazy != nil && r.taskData == "" {
		source = dataSourceTypeFromSourceType(r.lazy.SourceType)
		if source == "" || source == "DATA_SOURCE_TYPE_UNSPECIFIED" {
			source = "LOCAL_FILE"
		}
	}
	parseStatus := firstNonEmpty(r.taskStat, strings.TrimSpace(row.PDFConvertResult), strings.TrimSpace(ext.ConvertStatus))
	if r.processing.ParseStatus == "succeeded" && r.diagnostic != nil && r.diagnostic.Stage == "index" {
		parseStatus = "SUCCESS"
	}
	if r.lazy != nil {
		parseStatus = firstNonEmpty(parseStatus, strings.TrimSpace(r.lazy.UploadStatus))
	}
	var tags []string
	_ = json.Unmarshal(row.Tags, &tags)
	if tags == nil {
		tags = []string{}
	}
	mimeType := previewContentTypeForContent(ext)
	if mimeType == "" {
		mimeType = detectDocumentContentType(previewFilenameForContent(ext), previewPathForContent(ext), "")
	}
	filename := firstNonEmpty(strings.TrimSpace(ext.OriginalFilename), strings.TrimSpace(ext.StoredName), displayName)
	return DocumentMetadata{
		ID:              row.ID,
		DatasetID:       row.DatasetID,
		Name:            displayName,
		RelativePath:    ext.RelativePath,
		Source:          source,
		Tags:            append([]string(nil), tags...),
		ParseStatus:     parseStatus,
		ProcessingLevel: r.dataset.ProcessingLevel,
		ProcessingState: r.processing,
		ProcessingError: r.diagnostic,
		MIMEType:        mimeType,
		SizeBytes:       size,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
		CreatedBy:       row.CreateUserName,
		OriginalFile: &DocumentFileRef{
			FileName:    filename,
			DownloadURL: documentDownloadPath(row.DatasetID, row.ID),
		},
	}
}

func normalizeDocumentChunkPageSize(pageSize int) int {
	if pageSize <= 0 {
		return 20
	}
	if pageSize > 100 {
		return 100
	}
	return pageSize
}

func isSafeTextDocumentContent(contentType, filename, storedPath string) bool {
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		contentType = detectDocumentContentType(filename, storedPath, "")
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	}
	mediaType = strings.ToLower(mediaType)
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/json", "application/x-ndjson", "application/xml", "application/javascript", "application/x-yaml":
		return true
	}
	return strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml")
}

func readDocumentTextFile(fullPath string, maxBytes int64) (string, bool, error) {
	realPath, err := resolveAllowedDocumentFilePath(fullPath)
	if err != nil {
		return "", false, err
	}
	f, err := os.Open(realPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, &DocumentServiceError{Code: DocumentServiceNotFound, Message: "document file not found", Err: err}
		}
		return "", false, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "open document file failed", Err: err}
	}
	defer f.Close()
	limit := maxBytes
	if limit <= 0 {
		limit = documentContentMaxBytes
	}
	reader := io.LimitReader(f, limit+1)
	data, err := io.ReadAll(reader)
	if err != nil {
		return "", false, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: "read document file failed", Err: err}
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
	}
	data = bytes.ToValidUTF8(data, nil)
	return string(data), truncated, nil
}

func resolveAllowedDocumentFilePath(fullPath string) (string, error) {
	raw := strings.TrimSpace(fullPath)
	if raw == "" {
		return "", &DocumentServiceError{Code: DocumentServiceNotFound, Message: "document file not found"}
	}
	candidateAbs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", &DocumentServiceError{Code: DocumentServiceForbidden, Message: "document file forbidden"}
	}
	candidateReal, err := filepath.EvalSymlinks(candidateAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", &DocumentServiceError{Code: DocumentServiceNotFound, Message: "document file not found", Err: err}
		}
		return "", &DocumentServiceError{Code: DocumentServiceForbidden, Message: "document file forbidden", Err: err}
	}
	candidateReal, err = filepath.Abs(filepath.Clean(candidateReal))
	if err != nil {
		return "", &DocumentServiceError{Code: DocumentServiceForbidden, Message: "document file forbidden"}
	}
	for _, root := range []string{uploadRoot(), subagentWorkspaceRoot()} {
		if rootReal, ok := resolveAllowedDocumentRoot(root); ok && pathWithinRoot(candidateReal, rootReal) {
			return candidateReal, nil
		}
	}
	return "", &DocumentServiceError{Code: DocumentServiceForbidden, Message: "document file forbidden"}
}

func resolveAllowedDocumentRoot(root string) (string, bool) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", false
	}
	rootAbs, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", false
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", false
	}
	rootReal, err = filepath.Abs(filepath.Clean(rootReal))
	if err != nil {
		return "", false
	}
	return rootReal, true
}

func pathWithinRoot(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func fetchDocumentChunkPayload(ctx context.Context, queryURL string) (map[string]any, error) {
	var raw map[string]any
	if err := common.ApiGet(ctx, queryURL, nil, &raw, 10_000_000_000); err != nil {
		return nil, err
	}
	if err := validateDocumentChunkBusinessResponse(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func validateDocumentChunkBusinessResponse(raw map[string]any) error {
	if raw == nil {
		return nil
	}
	if err := validateDocumentChunkCode(raw["code"]); err != nil {
		return err
	}
	if err := validateDocumentChunkStatus(raw["status"]); err != nil {
		return err
	}
	if err := validateDocumentChunkSuccess(raw["success"]); err != nil {
		return err
	}
	return nil
}

func validateDocumentChunkCode(value any) error {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case float64:
		if v == 0 || v == 200 {
			return nil
		}
	case int:
		if v == 0 || v == 200 {
			return nil
		}
	case int32:
		if v == 0 || v == 200 {
			return nil
		}
	case int64:
		if v == 0 || v == 200 {
			return nil
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && (n == 0 || n == 200) {
			return nil
		}
	case string:
		text := strings.ToLower(strings.TrimSpace(v))
		if text == "" || text == "0" || text == "200" || text == "ok" || text == "success" {
			return nil
		}
		if n, err := strconv.Atoi(text); err == nil && (n == 0 || n == 200) {
			return nil
		}
	default:
		return nil
	}
	return errors.New("chunk backend business code failed")
}

func validateDocumentChunkStatus(value any) error {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case bool:
		if v {
			return nil
		}
	case float64:
		if v == 0 || v == 200 {
			return nil
		}
	case int:
		if v == 0 || v == 200 {
			return nil
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "", "0", "200", "ok", "success", "succeeded", "true", "done", "ready":
			return nil
		}
	default:
		return nil
	}
	return errors.New("chunk backend business status failed")
}

func validateDocumentChunkSuccess(value any) error {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case bool:
		if v {
			return nil
		}
	case float64:
		if v != 0 {
			return nil
		}
	case int:
		if v != 0 {
			return nil
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "ok", "success", "succeeded":
			return nil
		}
	default:
		return nil
	}
	return errors.New("chunk backend business success failed")
}

// GetProcessingMetadata batches a scoped status observation without reading originals.
func (s *DocumentService) GetProcessingMetadata(ctx context.Context, caller DatasetCatalogCaller, datasetID string, ids []string) (map[string]DocumentMetadata, error) {
	out := map[string]DocumentMetadata{}
	if len(ids) == 0 {
		return out, nil
	}
	ds, err := s.requireDatasetRead(ctx, caller.UserID, datasetID, caller)
	if err != nil {
		return nil, err
	}
	snapshot, err := loadProcessingSnapshot(ctx, s.db, s.lazyDB, datasetID, "", ids)
	if err != nil {
		return nil, err
	}
	for _, row := range snapshot.documents {
		state, raw := snapshot.observe(row)
		task := snapshot.tasks[row.ID]
		detail := snapshot.diagnostics[[2]string{task.LazyllmTaskID, row.LazyllmDocID}]
		if task.LazyllmTaskID == "" {
			var ext taskExt
			_ = json.Unmarshal(task.Ext, &ext)
			detail[1] = ext.ErrorMessage
		}
		out[row.ID] = DocumentMetadata{ID: row.ID, DatasetID: datasetID, ProcessingLevel: ds.ProcessingLevel, ProcessingState: state,
			ParseStatus:             raw, // Observed current task status, not a seeded processing stage.
			ObservedProcessingLevel: snapshot.observedProcessingLevel(task, state), OriginalAvailable: paperlibrary.OriginalAvailable(row),
			ProcessingError: processingDiagnostic(state, task, raw, detail[0], detail[1])}
	}
	return out, nil
}
