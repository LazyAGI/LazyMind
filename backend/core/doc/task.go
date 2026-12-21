package doc

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	applog "lazymind/core/log"
	"lazymind/core/modelprovider"
	"lazymind/core/readingpolicy"
	"lazymind/core/settings"
	"lazymind/core/store"
	"lazymind/core/systemdeps"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errTextIndexReceiptMissing = errors.New("索引服务未返回任务编号，请检查知识库的索引配置后重试。")

func newTaskID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "task_" + fmtHex(b[:])
}

func newUploadID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "upload_" + fmtHex(b[:])
}

const (
	uploadScopeTask    = "TASK"
	uploadScopeDataset = "DATASET"
	uploadScopeTemp    = "TEMP"
)

func streamUploadedFile(w http.ResponseWriter, r *http.Request, inline bool) {
	datasetID := datasetIDFromPath(r)
	uploadFileID := uploadFileIDFromPath(r)
	if datasetID == "" || uploadFileID == "" {
		common.ReplyErr(w, "missing dataset or upload_file_id", http.StatusBadRequest)
		return
	}
	if _, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead); !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	var row orm.UploadedFile
	if err := store.DB().WithContext(r.Context()).Where("upload_file_id = ? AND dataset_id = ? AND deleted_at IS NULL", uploadFileID, datasetID).Take(&row).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "uploaded file not found", err), http.StatusNotFound)
		return
	}
	var ext uploadedFileExt
	_ = json.Unmarshal(row.Ext, &ext)
	storedPath := strings.TrimSpace(ext.StoredPath)
	if storedPath == "" {
		common.ReplyErr(w, "uploaded file path is empty", http.StatusNotFound)
		return
	}
	filename := firstNonEmpty(strings.TrimSpace(ext.OriginalFilename), filepath.Base(strings.TrimSpace(storedPath)))
	streamLocalFile(w, storedPath, filename, ext.ContentType, inline)
}

func StartTask(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	if _, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload); !ok {
		replyDatasetForbidden(w)
		return
	}

	var req StartTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid body", err), http.StatusBadRequest)
		return
	}
	if len(req.TaskIDs) == 0 {
		common.ReplyErr(w, "task_ids is required", http.StatusBadRequest)
		return
	}
	resp := StartTasksResponse{Tasks: make([]StartTaskResult, 0, len(req.TaskIDs)), RequestedCount: len(req.TaskIDs)}
	results, err := startTasksInternal(r, datasetID, req.TaskIDs)
	if err != nil && len(results) == 0 {
		common.ReplyAppErr(w, common.ResolveAppError(err.Error(), http.StatusBadGateway))
		return
	}
	resp.Tasks = results
	for _, item := range results {
		if item.Status == "STARTED" {
			resp.StartedCount++
		} else {
			resp.FailedCount++
		}
	}
	common.ReplyJSON(w, resp)
}

func SearchTasks(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	if _, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead); !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	var req SearchTasksRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid body", err), http.StatusBadRequest)
		return
	}
	if len(req.TaskIDs) == 0 {
		common.ReplyErr(w, "task_ids is required", http.StatusBadRequest)
		return
	}
	ids := make([]string, 0, len(req.TaskIDs))
	seen := map[string]struct{}{}
	for _, id := range req.TaskIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		common.ReplyErr(w, "task_ids is required", http.StatusBadRequest)
		return
	}
	var rows []orm.Task
	query := store.DB().WithContext(r.Context()).Where("dataset_id = ? AND deleted_at IS NULL", datasetID).Where("id IN ?", ids)
	if err := query.Order("created_at DESC").Find(&rows).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "query tasks failed", err), http.StatusInternalServerError)
		return
	}
	resp := make([]TaskResponse, 0, len(rows))
	filterState := strings.TrimSpace(req.TaskState)
	for _, row := range rows {
		item := buildTaskResponse(r, row)
		if !taskStateMatchesFilter(item.TaskState, filterState) {
			continue
		}
		resp = append(resp, item)
	}
	common.ReplyJSON(w, ListTasksResponse{Tasks: resp, TotalSize: int32(len(resp))})
}

const maxCheckFileHashes = 500

func CheckFileHashes(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	_, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload)
	if !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}

	var req CheckFileHashesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid body", err), http.StatusBadRequest)
		return
	}
	hashes, err := normalizeFileHashes(req.Hashes)
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusBadRequest)
		return
	}

	available, err := findAvailableUploadedFilesByHash(r.Context(), userID, hashes)
	if err != nil {
		common.ReplyErr(w, "query uploaded files failed", http.StatusInternalServerError)
		return
	}
	missing := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		if _, ok := available[hash]; !ok {
			missing = append(missing, hash)
		}
	}
	common.ReplyJSON(w, CheckFileHashesResponse{MissingHashes: missing})
}

func normalizeFileHashes(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("hashes is required")
	}
	if len(values) > maxCheckFileHashes {
		return nil, fmt.Errorf("hashes must contain at most %d items", maxCheckFileHashes)
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		hash := strings.ToLower(strings.TrimSpace(value))
		decoded, err := hex.DecodeString(hash)
		if err != nil || len(decoded) != sha256.Size {
			return nil, fmt.Errorf("invalid SHA-256 hash: %q", value)
		}
		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}
		out = append(out, hash)
	}
	return out, nil
}

func findAvailableUploadedFilesByHash(ctx context.Context, userID string, hashes []string) (map[string]orm.UploadedFile, error) {
	available := make(map[string]orm.UploadedFile, len(hashes))
	if len(hashes) == 0 {
		return available, nil
	}
	var rows []orm.UploadedFile
	err := store.DB().WithContext(ctx).
		Where("create_user_id = ? AND content_hash IN ? AND status IN ? AND deleted_at IS NULL", userID, hashes, []string{UploadedFileStateUploaded, UploadedFileStateBound}).
		Order("created_at ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		hash := strings.ToLower(strings.TrimSpace(row.ContentHash))
		if _, ok := available[hash]; ok {
			continue
		}
		var ext uploadedFileExt
		_ = json.Unmarshal(row.Ext, &ext)
		info, err := os.Lstat(strings.TrimSpace(ext.StoredPath))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		available[hash] = row
	}
	return available, nil
}

func parseDocumentPIDFromParentName(parent string) string {
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return ""
	}
	idx := strings.LastIndex(parent, "/documents/")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(parent[idx+len("/documents/"):])
}

func formValueFirst(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(r.FormValue(key)); v != "" {
			return v
		}
	}
	return ""
}

func resolveMultipartDocumentPID(r *http.Request) string {
	return firstNonEmpty(
		formValueFirst(r, "document_pid", "p_id", "pid"),
		parseDocumentPIDFromParentName(formValueFirst(r, "parent")),
	)
}

func BatchUploadTasks(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	userName := store.UserName(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	ds, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload)
	if !ok {
		replyDatasetForbidden(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, OriginalBatchMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid multipart form", err), http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = flattenMultipartFiles(r.MultipartForm.File)
	}
	if len(files) == 0 {
		common.ReplyErr(w, "no files uploaded", http.StatusBadRequest)
		return
	}
	if err := validateKnowledgeUploadBatch(files); err != nil {
		common.ReplyErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	relativePath := strings.TrimSpace(r.FormValue("relative_path"))
	documentPID := resolveMultipartDocumentPID(r)
	tags := splitCSV(r.FormValue("document_tags"))
	now := time.Now().UTC()
	baseTasks := make([]orm.Task, 0, len(files))

	for _, fh := range files {
		createdTask, _, _, err := createUploadedTaskAndDocument(r, ds, datasetID, userID, userName, now, fh, relativePath, documentPID, tags)
		if err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid request", err), http.StatusBadRequest)
			return
		}
		baseTasks = append(baseTasks, createdTask)
	}

	resp := make([]TaskResponse, 0, len(baseTasks))
	for _, row := range baseTasks {
		resp = append(resp, buildTaskResponse(r, row))
	}
	common.ReplyJSON(w, BatchUploadTasksResponse{Tasks: resp})
}

func UploadFile(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	userName := store.UserName(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	ds, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload)
	if !ok {
		replyDatasetForbidden(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, OriginalBatchMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid multipart form", err), http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	if len(files) == 0 {
		files = flattenMultipartFiles(r.MultipartForm.File)
	}
	if len(files) == 0 {
		common.ReplyErr(w, "no file uploaded", http.StatusBadRequest)
		return
	}
	if err := validateKnowledgeUploadBatch(files); err != nil {
		common.ReplyErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	relativePath := strings.TrimSpace(r.FormValue("relative_path"))
	documentPID := resolveMultipartDocumentPID(r)
	tags := splitCSV(r.FormValue("document_tags"))
	resp := make([]UploadFileResponse, 0, len(files))
	now := time.Now().UTC()
	for _, fh := range files {
		row, ext, err := createUploadedFileRecord(r, ds, datasetID, userID, userName, now, fh, relativePath, documentPID, tags)
		if err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid request", err), http.StatusBadRequest)
			return
		}
		resp = append(resp, UploadFileResponse{
			UploadFileID: row.UploadFileID,
			ContentHash:  row.ContentHash,
			DatasetID:    row.DatasetID,
			Filename:     ext.OriginalFilename,
			StoredName:   ext.StoredName,
			StoredPath:   ext.StoredPath,
			RelativePath: ext.RelativePath,
			DocumentPID:  ext.DocumentPID,
			DocumentTags: ext.DocumentTags,
			FileSize:     ext.FileSize,
			ContentType:  ext.ContentType,
			ContentURL:   uploadedFileContentPath(row.DatasetID, row.UploadFileID),
			DownloadURL:  uploadedFileDownloadPath(row.DatasetID, row.UploadFileID),
			FileURL:      staticFileURLFromFullPath(ext.StoredPath),
			Status:       row.Status,
			UploadScope:  uploadScopeDataset,
		})
	}
	common.ReplyJSON(w, UploadFilesResponse{Files: resp})
}

func UploadTempFile(w http.ResponseWriter, r *http.Request) {
	userID := store.UserID(r)
	userName := store.UserName(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	if err := r.ParseMultipartForm(512 << 20); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid multipart form", err), http.StatusBadRequest)
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	if len(files) == 0 {
		files = flattenMultipartFiles(r.MultipartForm.File)
	}
	if len(files) == 0 {
		common.ReplyErr(w, "no file uploaded", http.StatusBadRequest)
		return
	}
	resp := make([]UploadFileResponse, 0, len(files))
	now := time.Now().UTC()
	for _, fh := range files {
		uploadFileID := newUploadID()
		storedName := storedFileName(fh.Filename, uploadFileID)
		finalDir := buildTempUploadFileDir(userID, uploadFileID)
		if err := os.MkdirAll(finalDir, 0o755); err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "create temp dir failed", err), http.StatusInternalServerError)
			return
		}
		finalPath := filepath.Join(finalDir, storedName)
		file, err := fh.Open()
		if err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "open upload file failed", err), http.StatusBadRequest)
			return
		}
		out, err := os.Create(finalPath)
		if err != nil {
			_ = file.Close()
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "create upload target failed", err), http.StatusInternalServerError)
			return
		}
		size, copyErr := io.Copy(out, file)
		_ = out.Close()
		_ = file.Close()
		if copyErr != nil {
			common.ReplyErr(w, "save upload file failed", http.StatusInternalServerError)
			return
		}
		size, normalizeErr := normalizeUploadedTextFileInPlace(finalPath, fh.Filename, size)
		if normalizeErr != nil {
			_ = os.Remove(finalPath)
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "normalize upload text encoding failed", normalizeErr), http.StatusBadRequest)
			return
		}
		contentType := fh.Header.Get("Content-Type")
		row := orm.UploadedFile{UploadFileID: uploadFileID, DatasetID: "", TenantID: "", TaskID: "", DocumentID: "", Status: UploadedFileStateUploaded, Ext: mustJSON(uploadedFileExt{StoredPath: finalPath, StoredName: storedName, OriginalFilename: fh.Filename, FileSize: size, ContentType: contentType}), BaseModel: orm.BaseModel{CreateUserID: userID, CreateUserName: userName, CreatedAt: now, UpdatedAt: now}}
		if err := store.DB().WithContext(r.Context()).Create(&row).Error; err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "create uploaded file failed", err), http.StatusInternalServerError)
			return
		}
		resp = append(resp, UploadFileResponse{UploadFileID: uploadFileID, Filename: fh.Filename, StoredName: storedName, StoredPath: finalPath, FileSize: size, ContentType: contentType, FileURL: staticFileURLFromFullPath(finalPath), Status: UploadedFileStateUploaded, UploadScope: uploadScopeTemp})
	}
	common.ReplyJSON(w, UploadFilesResponse{Files: resp})
}

func flattenMultipartFiles(form map[string][]*multipart.FileHeader) []*multipart.FileHeader {
	out := make([]*multipart.FileHeader, 0)
	for _, list := range form {
		out = append(out, list...)
	}
	return out
}

func splitCSV(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func ListTasks(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	if _, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead); !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}

	q := r.URL.Query()
	pageToken := strings.TrimSpace(q.Get("page_token"))
	pageSize := 20
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("page_size"))); err == nil && v > 0 {
		pageSize = v
	}
	if pageSize > 1000 {
		pageSize = 1000
	}
	offset := 0
	if pageToken != "" {
		v, err := parseDatasetPageToken(pageToken)
		if err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid page_token", err), http.StatusBadRequest)
			return
		}
		offset = v
	}

	db := store.DB().WithContext(r.Context())
	query := db.Where("dataset_id = ? AND deleted_at IS NULL", datasetID)
	if taskType := strings.TrimSpace(q.Get("task_type")); taskType != "" {
		query = query.Where("task_type = ?", taskType)
	}
	if documentID := strings.TrimSpace(q.Get("document_id")); documentID != "" {
		query = query.Where("doc_id = ?", documentID)
	}
	if documentPID := strings.TrimSpace(q.Get("document_pid")); documentPID != "" {
		query = query.Where("document_pid = ?", documentPID)
	}

	// Filter before pagination, combining optional RAG state with locally tracked tasks.
	if uiStatus := strings.ToLower(strings.TrimSpace(q.Get("task_state"))); uiStatus != "" {
		if internalStates := uiTaskStatusToInternalStates(uiStatus); len(internalStates) > 0 {
			var lazyllmTaskIDs []string
			externalDB := store.LazyLLMDB().WithContext(r.Context())
			if externalDB.Migrator().HasTable(&readonlyorm.LazyLLMDocServiceTaskRow{}) {
				if err := externalDB.Table((readonlyorm.LazyLLMDocServiceTaskRow{}).TableName()).
					Where("kb_id = ? AND status IN ?", datasetID, internalStates).
					Pluck("task_id", &lazyllmTaskIDs).Error; err != nil {
					common.ReplyErr(w, "query external task states failed", http.StatusInternalServerError)
					return
				}
			}
			if uiStatus == "running" {
				// Deleted sources retain history but no longer represent active uploads.
				query = query.Where(`NOT EXISTS (
					SELECT 1 FROM documents
					WHERE documents.id = tasks.doc_id AND documents.dataset_id = tasks.dataset_id
					AND documents.deleted_at IS NOT NULL
				)`)
			}
			var localRows []orm.Task
			if err := query.Session(&gorm.Session{}).Where("lazyllm_task_id = ''").Select("id, ext").Find(&localRows).Error; err != nil {
				common.ReplyErr(w, "query local task states failed", http.StatusInternalServerError)
				return
			}
			var localIDs []string
			for _, row := range localRows {
				var ext taskExt
				_ = json.Unmarshal(row.Ext, &ext)
				state := strings.TrimSpace(ext.TaskState)
				if state == "" {
					state = string(TaskStateCreating)
				}
				if taskStateMatchesFilter(state, uiStatus) {
					localIDs = append(localIDs, row.ID)
				}
			}
			query = query.Where("lazyllm_task_id IN ? OR id IN ?", lazyllmTaskIDs, localIDs)
		}
	}

	var total int64
	if err := query.Model(&orm.Task{}).Count(&total).Error; err != nil {
		common.ReplyErr(w, "count tasks failed", http.StatusInternalServerError)
		return
	}
	var rows []orm.Task
	if err := query.Order("created_at DESC").Offset(offset).Limit(pageSize).Find(&rows).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "query tasks failed", err), http.StatusInternalServerError)
		return
	}

	out := make([]TaskResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, buildTaskResponse(r, row))
	}
	next := ""
	if offset+len(rows) < int(total) {
		next = encodeDatasetPageToken(offset+len(rows), pageSize, int(total))
	}
	common.ReplyJSON(w, ListTasksResponse{Tasks: out, TotalSize: int32(total), NextPageToken: next})
}

type partialTaskCreationKey struct{}

func CreateTask(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	userName := store.UserName(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	ds, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload)
	if !ok {
		replyDatasetForbidden(w)
		return
	}
	var req CreateTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid body", err), http.StatusBadRequest)
		return
	}
	if len(req.Items) == 0 {
		common.ReplyErr(w, "items is required", http.StatusBadRequest)
		return
	}
	var batchID string
	var replay *orm.Task
	var importErr error
	r, batchID, replay, importErr = preparePaperUpload(r, ds, req)
	if importErr != nil {
		common.ReplyErr(w, importErr.Error(), http.StatusBadRequest)
		return
	}
	if replay != nil {
		common.ReplyJSON(w, CreateTasksResponse{Tasks: []TaskResponse{buildTaskResponse(r, *replay)}, PaperImportBatchID: batchID})
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), partialTaskCreationKey{}, req.AllowPartial))
	resp := make([]TaskResponse, 0, len(req.Items))

	// Pre-allocate one new folder per unique relative_path prefix across all items in
	// this request. This ensures that:
	//   - multiple files sharing the same prefix in one request land in the same folder
	//   - a second request with the same prefix creates a separate, independent folder
	folderByPrefix := make(map[string]string) // prefix -> folderID
	for i := range req.Items {
		item := &req.Items[i]
		if item.UploadFileID == "" && item.ContentHash == "" {
			continue
		}
		relPath := strings.TrimSpace(item.Task.RelativePath)
		if relPath == "" || strings.TrimSpace(item.Task.DocumentPID) != "" {
			continue
		}
		normalized := strings.ReplaceAll(relPath, "\\", "/")
		parts := strings.SplitN(normalized, "/", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
			continue
		}
		prefix := strings.TrimSpace(parts[0])
		if _, exists := folderByPrefix[prefix]; !exists {
			folderByPrefix[prefix] = createTopLevelFolder(r.Context(), datasetID, userID, userName, relPath)
		}
		item.Task.DocumentPID = folderByPrefix[prefix]
		if item.UploadFileID != "" {
			item.Task.RelativePath = "" // upload metadata already retains the relative path
		}
	}

	var outcomes []CreateTaskOutcome
	if req.AllowPartial {
		outcomes = make([]CreateTaskOutcome, 0, len(req.Items))
	}
	for inputIndex, item := range req.Items {
		tType := string(item.Task.TaskType)
		if tType == "" {
			tType = string(TaskTypeParseUploaded)
		}
		outcome := CreateTaskOutcome{TargetPID: item.Task.DocumentPID, InputIndex: inputIndex, DisplayName: item.Task.DisplayName, Status: "CREATED", TaskIDs: []string{}}
		itemErr := validateCreateTaskItem(item, datasetID, tType)
		if itemErr == nil {
			for _, expandedItem := range expandCreateTaskItems(item, tType) {
				var taskRows []orm.Task
				if strings.TrimSpace(expandedItem.UploadFileID) != "" {
					taskRows, itemErr = createTaskFromUploadedFile(r, datasetID, userID, userName, expandedItem, tType)
				} else if strings.TrimSpace(expandedItem.ContentHash) != "" {
					taskRows, itemErr = createTaskFromContentHash(r, ds, datasetID, userID, userName, expandedItem, tType)
				} else {
					var taskRow orm.Task
					taskRow, itemErr = createTaskFromExistingDocument(r, datasetID, userID, userName, expandedItem, tType)
					if itemErr == nil {
						taskRows = []orm.Task{taskRow}
					}
				}
				for _, row := range taskRows {
					resp = append(resp, buildTaskResponse(r, row))
					outcome.TaskIDs = append(outcome.TaskIDs, row.ID)
					if outcome.DisplayName == "" {
						outcome.DisplayName = row.DisplayName
					}
				}
				if itemErr != nil {
					break
				}
			}
		}
		if itemErr != nil {
			if !req.AllowPartial {
				common.ReplyErr(w, fmt.Sprintf("invalid request: %v", itemErr), http.StatusBadRequest)
				return
			}
			outcome.Status, outcome.Code, outcome.Message = "FAILED", "IMPORT_FAILED", SafeProcessingMessage(itemErr.Error())
			var originalErr *DatasetServiceError
			if errors.As(itemErr, &originalErr) {
				outcome.Code = string(originalErr.Code)
			}
			// A committed prefix (e.g. ZIP members) must never be uploaded again blindly.
			if len(outcome.TaskIDs) > 0 {
				outcome.Status = "PARTIAL"
			}
		}
		if req.AllowPartial {
			outcomes = append(outcomes, outcome)
		}
	}
	common.ReplyJSON(w, CreateTasksResponse{Tasks: resp, Outcomes: outcomes, PaperImportBatchID: batchID})
}

func GetTask(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	taskID := taskIDFromPath(r)
	if datasetID == "" || taskID == "" {
		common.ReplyErr(w, "missing dataset or task", http.StatusBadRequest)
		return
	}
	if _, userID, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead); !ok {
		if userID == "" {
			common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		} else {
			replyDatasetForbidden(w)
		}
		return
	}
	var row orm.Task
	if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Take(&row).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "task not found", err), http.StatusNotFound)
		return
	}
	common.ReplyJSON(w, buildTaskResponse(r, row))
}

func DeleteTask(w http.ResponseWriter, r *http.Request) {
	updateTaskDeletion(w, r, true)
}

func SuspendTask(w http.ResponseWriter, r *http.Request) {
	updateTaskStateEndpoint(w, r, string(TaskStateCancelled))
}

func ResumeTask(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	taskID := taskIDFromPath(r)
	if datasetID == "" || taskID == "" {
		common.ReplyErr(w, "missing dataset or task", http.StatusBadRequest)
		return
	}
	if _, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload); !ok {
		replyDatasetForbidden(w)
		return
	}

	var raw map[string]any
	if r.Body != nil {
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil && err != io.EOF {
			common.ReplyErr(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}
	bodyTaskIDValue, _ := raw["task_id"].(string)
	bodyTaskID := strings.TrimSpace(bodyTaskIDValue)
	if bodyTaskID != "" && bodyTaskID != taskID {
		common.ReplyErr(w, "task_id in body does not match path", http.StatusBadRequest)
		return
	}

	var taskRow orm.Task
	if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).First(&taskRow).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "task not found", err), http.StatusNotFound)
			return
		}
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), http.StatusInternalServerError)
		return
	}

	state := strings.ToUpper(strings.TrimSpace(buildTaskResponse(r, taskRow).TaskState))
	if state != string(TaskStateFailed) && state != string(TaskStateCancelled) {
		common.ReplyErr(w, "task can only be resumed from FAILED or CANCELED state", http.StatusBadRequest)
		return
	}

	results, err := startTasksInternal(r, datasetID, []string{taskID})
	if err != nil && len(results) == 0 {
		common.ReplyAppErr(w, common.ResolveAppError(err.Error(), http.StatusBadGateway))
		return
	}
	resp := StartTasksResponse{Tasks: results, RequestedCount: 1}
	for _, item := range results {
		if item.Status == "STARTED" {
			resp.StartedCount++
		} else {
			resp.FailedCount++
		}
	}
	common.ReplyJSON(w, resp)
}

func InitUpload(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	if datasetID == "" {
		common.ReplyErr(w, "missing dataset", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	userName := store.UserName(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	ds, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload)
	if !ok {
		replyDatasetForbidden(w)
		return
	}
	var req InitUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid body", err), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Filename) == "" {
		common.ReplyErr(w, "filename is required", http.StatusBadRequest)
		return
	}
	if req.FileSize < 0 {
		common.ReplyErr(w, "file_size must be >= 0", http.StatusBadRequest)
		return
	}
	if req.PartSize < 0 {
		common.ReplyErr(w, "part_size must be >= 0", http.StatusBadRequest)
		return
	}
	resp, row, err := initUploadSession(r.Context(), initUploadSessionArgs{
		Scope:          uploadScopeDataset,
		DatasetID:      datasetID,
		TenantID:       ds.TenantID,
		DocumentPID:    strings.TrimSpace(req.DocumentPID),
		RelativePath:   strings.TrimSpace(req.RelativePath),
		Filename:       req.Filename,
		FileSize:       req.FileSize,
		ContentType:    req.ContentType,
		PartSize:       req.PartSize,
		CreateUserID:   userID,
		CreateUserName: userName,
	})
	if err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), http.StatusInternalServerError)
		return
	}
	_ = row
	common.ReplyJSON(w, resp)
}

func UploadPart(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	uploadID := uploadIDFromPath(r)
	partNumber, err := strconv.Atoi(strings.TrimSpace(mux.Vars(r)["part_number"]))
	if datasetID == "" || uploadID == "" || err != nil || partNumber <= 0 {
		common.ReplyErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	var session orm.UploadSession
	if err := store.DB().WithContext(r.Context()).Where("upload_id = ? AND dataset_id = ? AND deleted_at IS NULL", uploadID, datasetID).Take(&session).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "upload session not found", err), http.StatusNotFound)
		return
	}
	meta, _, metaErr := loadUploadMeta(session)
	if metaErr != nil || strings.TrimSpace(meta.UploadScope) != uploadScopeDataset {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	uploadPartInternal(w, r, session, partNumber)
}

func CompleteUpload(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	uploadID := uploadIDFromPath(r)
	if datasetID == "" || uploadID == "" {
		common.ReplyErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	ds, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload)
	if !ok {
		replyDatasetForbidden(w)
		return
	}
	var session orm.UploadSession
	if err := store.DB().WithContext(r.Context()).Where("upload_id = ? AND dataset_id = ? AND deleted_at IS NULL", uploadID, datasetID).Take(&session).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "upload session not found", err), http.StatusNotFound)
		return
	}
	meta, _, metaErr := loadUploadMeta(session)
	if metaErr != nil || strings.TrimSpace(meta.UploadScope) != uploadScopeDataset {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	resp, statusCode, err := completeUploadInternal(r.Context(), session, completeUploadArgs{Dataset: ds})
	if err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), statusCode)
		return
	}
	common.ReplyJSON(w, resp)
}

func InitTempUpload(w http.ResponseWriter, r *http.Request) {
	userID := store.UserID(r)
	userName := store.UserName(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	var req InitUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "invalid body", err), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Filename) == "" {
		common.ReplyErr(w, "filename is required", http.StatusBadRequest)
		return
	}
	if req.FileSize < 0 {
		common.ReplyErr(w, "file_size must be >= 0", http.StatusBadRequest)
		return
	}
	if req.PartSize < 0 {
		common.ReplyErr(w, "part_size must be >= 0", http.StatusBadRequest)
		return
	}
	resp, _, err := initUploadSession(r.Context(), initUploadSessionArgs{Scope: uploadScopeTemp, Filename: req.Filename, FileSize: req.FileSize, ContentType: req.ContentType, PartSize: req.PartSize, CreateUserID: userID, CreateUserName: userName})
	if err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), http.StatusInternalServerError)
		return
	}
	common.ReplyJSON(w, resp)
}

func UploadTempPart(w http.ResponseWriter, r *http.Request) {
	uploadID := uploadIDFromPath(r)
	partNumber, err := strconv.Atoi(strings.TrimSpace(mux.Vars(r)["part_number"]))
	if uploadID == "" || err != nil || partNumber <= 0 {
		common.ReplyErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	var session orm.UploadSession
	if err := store.DB().WithContext(r.Context()).Where("upload_id = ? AND deleted_at IS NULL", uploadID).Take(&session).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "upload session not found", err), http.StatusNotFound)
		return
	}
	if strings.TrimSpace(session.CreateUserID) != userID {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	meta, _, err := loadUploadMeta(session)
	if err != nil || strings.TrimSpace(meta.UploadScope) != uploadScopeTemp {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	uploadPartInternal(w, r, session, partNumber)
}

func CompleteTempUpload(w http.ResponseWriter, r *http.Request) {
	uploadID := uploadIDFromPath(r)
	if uploadID == "" {
		common.ReplyErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	var session orm.UploadSession
	if err := store.DB().WithContext(r.Context()).Where("upload_id = ? AND deleted_at IS NULL", uploadID).Take(&session).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "upload session not found", err), http.StatusNotFound)
		return
	}
	if strings.TrimSpace(session.CreateUserID) != userID {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	meta, _, err := loadUploadMeta(session)
	if err != nil || strings.TrimSpace(meta.UploadScope) != uploadScopeTemp {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	resp, statusCode, err := completeUploadInternal(r.Context(), session, completeUploadArgs{})
	if err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), statusCode)
		return
	}
	common.ReplyJSON(w, resp)
}

func AbortUpload(w http.ResponseWriter, r *http.Request) {
	datasetID := datasetIDFromPath(r)
	uploadID := uploadIDFromPath(r)
	if datasetID == "" || uploadID == "" {
		common.ReplyErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	var session orm.UploadSession
	if err := store.DB().WithContext(r.Context()).Where("upload_id = ? AND dataset_id = ? AND deleted_at IS NULL", uploadID, datasetID).Take(&session).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "upload session not found", err), http.StatusNotFound)
		return
	}
	meta, _, metaErr := loadUploadMeta(session)
	if metaErr != nil || strings.TrimSpace(meta.UploadScope) != uploadScopeDataset {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	abortUploadSession(r.Context(), session)
	common.ReplyJSON(w, map[string]any{"upload_id": uploadID, "upload_state": string(TaskStateCancelled)})
}

func AbortTempUpload(w http.ResponseWriter, r *http.Request) {
	uploadID := uploadIDFromPath(r)
	if uploadID == "" {
		common.ReplyErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	userID := store.UserID(r)
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	var session orm.UploadSession
	if err := store.DB().WithContext(r.Context()).Where("upload_id = ? AND deleted_at IS NULL", uploadID).Take(&session).Error; err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "upload session not found", err), http.StatusNotFound)
		return
	}
	if strings.TrimSpace(session.CreateUserID) != userID {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	meta, _, err := loadUploadMeta(session)
	if err != nil || strings.TrimSpace(meta.UploadScope) != uploadScopeTemp {
		common.ReplyErr(w, "upload session not found", http.StatusNotFound)
		return
	}
	abortUploadSession(r.Context(), session)
	common.ReplyJSON(w, map[string]any{"upload_id": uploadID, "upload_state": string(TaskStateCancelled)})
}

type initUploadSessionArgs struct {
	Scope          string
	DatasetID      string
	TaskID         string
	DocumentID     string
	TenantID       string
	DocumentPID    string
	RelativePath   string
	Filename       string
	FileSize       int64
	ContentType    string
	PartSize       int64
	CreateUserID   string
	CreateUserName string
}

type completeUploadArgs struct {
	Dataset *orm.Dataset
}

func initUploadSession(ctx context.Context, args initUploadSessionArgs) (InitUploadResponse, orm.UploadSession, error) {
	if args.Scope == uploadScopeDataset && (args.FileSize <= 0 || args.FileSize > OriginalFileMaxBytes) {
		return InitUploadResponse{}, orm.UploadSession{}, fmt.Errorf("empty file or upload size limit exceeded")
	}
	uploadID := newUploadID()
	partSize := args.PartSize
	if partSize <= 0 {
		partSize = 8 * 1024 * 1024
	}
	totalParts := 1
	if args.FileSize > 0 {
		totalParts = int(math.Ceil(float64(args.FileSize) / float64(partSize)))
		if totalParts < 1 {
			totalParts = 1
		}
	}
	storedRef := firstNonEmpty(args.DocumentID, uploadID)
	meta := uploadMeta{
		UploadID:         uploadID,
		TaskID:           args.TaskID,
		DocumentID:       args.DocumentID,
		DatasetID:        args.DatasetID,
		TenantID:         args.TenantID,
		DocumentPID:      args.DocumentPID,
		RelativePath:     args.RelativePath,
		OriginalFilename: args.Filename,
		StoredName:       storedFileName(args.Filename, storedRef),
		FileSize:         args.FileSize,
		ContentType:      args.ContentType,
		PartSize:         partSize,
		TotalParts:       totalParts,
		UploadedParts:    []int{},
		UploadState:      string(TaskStateUploading),
		UploadScope:      strings.ToUpper(strings.TrimSpace(args.Scope)),
		CreateUserID:     args.CreateUserID,
		CreateUserName:   args.CreateUserName,
	}
	if meta.UploadScope == "" {
		meta.UploadScope = uploadScopeTask
	}
	dir := uploadDirForMeta(meta, orm.UploadSession{UploadID: uploadID, TaskID: args.TaskID, DatasetID: args.DatasetID, TenantID: args.TenantID, BaseModel: orm.BaseModel{CreateUserID: args.CreateUserID}})
	if err := os.MkdirAll(filepath.Join(dir, "parts"), 0o755); err != nil {
		return InitUploadResponse{}, orm.UploadSession{}, fmt.Errorf("create upload dir failed")
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), mustJSON(meta), 0o644); err != nil {
		return InitUploadResponse{}, orm.UploadSession{}, fmt.Errorf("write upload meta failed")
	}
	now := time.Now().UTC()
	row := orm.UploadSession{UploadID: uploadID, TaskID: args.TaskID, DatasetID: args.DatasetID, TenantID: args.TenantID, DocumentID: args.DocumentID, UploadState: meta.UploadState, Ext: mustJSON(meta), BaseModel: orm.BaseModel{CreateUserID: args.CreateUserID, CreateUserName: args.CreateUserName, CreatedAt: now, UpdatedAt: now}}
	if err := store.DB().WithContext(ctx).Create(&row).Error; err != nil {
		return InitUploadResponse{}, orm.UploadSession{}, fmt.Errorf("create upload session failed")
	}
	return InitUploadResponse{UploadID: uploadID, TaskID: args.TaskID, DocumentID: args.DocumentID, DatasetID: args.DatasetID, StoredName: meta.StoredName, UploadMode: multipartOrSingle(totalParts), PartSize: partSize, TotalParts: totalParts, UploadState: meta.UploadState, UploadScope: meta.UploadScope}, row, nil
}

func uploadPartInternal(w http.ResponseWriter, r *http.Request, session orm.UploadSession, partNumber int) {
	meta, dir, err := loadUploadMeta(session)
	if err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "load upload meta failed", err), http.StatusInternalServerError)
		return
	}
	partPath := filepath.Join(dir, "parts", fmt.Sprintf("%06d.part", partNumber))
	f, err := os.Create(partPath)
	if err != nil {
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "create part failed", err), http.StatusInternalServerError)
		return
	}
	n, copyErr := io.Copy(f, r.Body)
	_ = f.Close()
	if copyErr != nil {
		common.ReplyErr(w, "write part failed", http.StatusInternalServerError)
		return
	}
	meta.UploadedParts = appendUniquePart(meta.UploadedParts, partNumber)
	sort.Ints(meta.UploadedParts)
	meta.UploadState = string(TaskStateUploading)
	session.Ext = mustJSON(meta)
	session.UploadState = meta.UploadState
	session.UpdatedAt = time.Now().UTC()
	_ = os.WriteFile(filepath.Join(dir, "meta.json"), mustJSON(meta), 0o644)
	_ = store.DB().WithContext(r.Context()).Save(&session).Error
	common.ReplyJSON(w, map[string]any{"upload_id": session.UploadID, "part_number": partNumber, "part_size": n, "uploaded_parts": len(meta.UploadedParts), "total_parts": meta.TotalParts, "upload_state": meta.UploadState})
}

func abortUploadSession(ctx context.Context, session orm.UploadSession) {
	meta, dir, err := loadUploadMeta(session)
	if err == nil {
		_ = os.RemoveAll(dir)
		meta.UploadState = string(TaskStateCancelled)
		session.Ext = mustJSON(meta)
	}
	session.UploadState = string(TaskStateCancelled)
	session.UpdatedAt = time.Now().UTC()
	_ = store.DB().WithContext(ctx).Save(&session).Error
}

func completeUploadInternal(ctx context.Context, session orm.UploadSession, args completeUploadArgs) (CompleteUploadResponse, int, error) {
	meta, dir, err := loadUploadMeta(session)
	if err != nil {
		return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("load upload meta failed")
	}
	if len(meta.UploadedParts) == 0 {
		return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("no uploaded parts")
	}
	if meta.TotalParts > 0 && len(meta.UploadedParts) != meta.TotalParts {
		return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("uploaded parts are incomplete")
	}
	mergedPath := filepath.Join(dir, meta.StoredName)
	merged, err := os.Create(mergedPath)
	if err != nil {
		return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("create merged file failed")
	}
	var totalSize int64
	contentHasher := sha256.New()
	for _, part := range meta.UploadedParts {
		p := filepath.Join(dir, "parts", fmt.Sprintf("%06d.part", part))
		in, openErr := os.Open(p)
		if openErr != nil {
			_ = merged.Close()
			return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("part not found")
		}
		var input io.Reader = in
		if meta.UploadScope == uploadScopeDataset {
			input = io.LimitReader(in, OriginalFileMaxBytes-totalSize+1)
		}
		n, copyErr := io.Copy(io.MultiWriter(merged, contentHasher), input)
		_ = in.Close()
		if copyErr != nil {
			_ = merged.Close()
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("merge part failed")
		}
		totalSize += n
		if meta.UploadScope == uploadScopeDataset && totalSize > OriginalFileMaxBytes {
			_ = merged.Close()
			_ = os.Remove(mergedPath)
			return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("upload size limit exceeded")
		}
	}
	_ = merged.Close()

	switch meta.UploadScope {
	case uploadScopeTemp:
		totalSize, err = normalizeUploadedTextFileInPlace(mergedPath, meta.OriginalFilename, totalSize)
		if err != nil {
			return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("normalize upload text encoding failed: %w", err)
		}
		finalDir := buildTempUploadFileDir(firstNonEmpty(meta.CreateUserID, session.CreateUserID), session.UploadID)
		if err := os.MkdirAll(finalDir, 0o755); err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("create final dir failed")
		}
		finalPath := filepath.Join(finalDir, meta.StoredName)
		if err := os.Rename(mergedPath, finalPath); err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("move file failed")
		}
		meta.UploadState = string(TaskStateUploaded)
		meta.FileSize = totalSize
		session.Ext = mustJSON(meta)
		session.UploadState = meta.UploadState
		session.UpdatedAt = time.Now().UTC()
		_ = store.DB().WithContext(ctx).Save(&session).Error
		return CompleteUploadResponse{UploadID: session.UploadID, StoredPath: finalPath, FileURL: staticFileURLFromFullPath(finalPath), FileSize: totalSize, UploadScope: meta.UploadScope}, http.StatusOK, nil
	case uploadScopeDataset:
		if args.Dataset == nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("dataset context is required")
		}
		uploadFileID := newUploadID()
		finalDir := buildDatasetDocFileDir(args.Dataset.TenantID, session.DatasetID, meta.RelativePath, uploadFileID)
		if err := os.MkdirAll(finalDir, 0o755); err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("create final dir failed")
		}
		finalPath := filepath.Join(finalDir, meta.StoredName)
		totalSize, err = normalizeUploadedTextFileInPlace(mergedPath, meta.OriginalFilename, totalSize)
		if err != nil {
			return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("normalize upload text encoding failed: %w", err)
		}
		if err := os.Rename(mergedPath, finalPath); err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("move file failed")
		}
		meta.UploadState = string(TaskStateUploaded)
		meta.FileSize = totalSize
		session.Ext = mustJSON(meta)
		session.UploadState = meta.UploadState
		session.UpdatedAt = time.Now().UTC()
		_ = store.DB().WithContext(ctx).Save(&session).Error

		normalized, err := os.Open(finalPath)
		if err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, err
		}
		contentHasher.Reset()
		_, err = io.Copy(contentHasher, normalized)
		_ = normalized.Close()
		if err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, err
		}
		now := time.Now().UTC()
		uploadedExt := uploadedFileExt{
			StoredPath:       finalPath,
			StoredName:       meta.StoredName,
			OriginalFilename: meta.OriginalFilename,
			FileSize:         totalSize,
			ContentType:      meta.ContentType,
			RelativePath:     meta.RelativePath,
			DocumentPID:      meta.DocumentPID,
		}
		uploaded := orm.UploadedFile{
			UploadFileID: uploadFileID,
			ContentHash:  hex.EncodeToString(contentHasher.Sum(nil)),
			DatasetID:    session.DatasetID,
			TenantID:     args.Dataset.TenantID,
			TaskID:       "",
			DocumentID:   "",
			Status:       UploadedFileStateUploaded,
			Ext:          mustJSON(uploadedExt),
			BaseModel: orm.BaseModel{
				CreateUserID:   session.CreateUserID,
				CreateUserName: session.CreateUserName,
				CreatedAt:      now,
				UpdatedAt:      now,
			},
		}
		if err := store.DB().WithContext(ctx).Create(&uploaded).Error; err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("create uploaded file failed")
		}
		return CompleteUploadResponse{
			UploadID:     session.UploadID,
			UploadFileID: uploadFileID,
			ContentHash:  uploaded.ContentHash,
			DatasetID:    session.DatasetID,
			StoredPath:   finalPath,
			ContentURL:   uploadedFileContentPath(session.DatasetID, uploadFileID),
			DownloadURL:  uploadedFileDownloadPath(session.DatasetID, uploadFileID),
			FileURL:      staticFileURLFromFullPath(finalPath),
			FileSize:     totalSize,
			UploadScope:  meta.UploadScope,
		}, http.StatusOK, nil
	default:
		if args.Dataset == nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("dataset context is required")
		}
		finalDir := buildDatasetDocFileDir(args.Dataset.TenantID, session.DatasetID, meta.RelativePath, session.DocumentID)
		if err := os.MkdirAll(finalDir, 0o755); err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("create final dir failed")
		}
		finalPath := filepath.Join(finalDir, meta.StoredName)
		totalSize, err = normalizeUploadedTextFileInPlace(mergedPath, meta.OriginalFilename, totalSize)
		if err != nil {
			return CompleteUploadResponse{}, http.StatusBadRequest, fmt.Errorf("normalize upload text encoding failed: %w", err)
		}
		if err := os.Rename(mergedPath, finalPath); err != nil {
			return CompleteUploadResponse{}, http.StatusInternalServerError, fmt.Errorf("move file failed")
		}
		meta.UploadState = string(TaskStateUploaded)
		meta.FileSize = totalSize
		session.Ext = mustJSON(meta)
		session.UploadState = meta.UploadState
		session.UpdatedAt = time.Now().UTC()
		_ = store.DB().WithContext(ctx).Save(&session).Error
		var docRow orm.Document
		var completeExt documentExt
		if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", session.DocumentID, session.DatasetID).Take(&docRow).Error; err == nil {
			completeExt = newDocumentExt(finalPath, meta.StoredName, meta.OriginalFilename, totalSize, meta.ContentType, meta.RelativePath, nil)
			docRow.Ext = mustJSON(completeExt)
			docRow.PDFConvertResult = completeExt.ConvertStatus
			docRow.DisplayName = meta.OriginalFilename
			docRow.PID = meta.DocumentPID
			docRow.UpdatedAt = time.Now().UTC()
			_ = store.DB().WithContext(ctx).Save(&docRow).Error
		}
		previewURL := staticFileURLFromFullPath(firstNonEmpty(strings.TrimSpace(completeExt.ParseStoredPath), finalPath))
		return CompleteUploadResponse{TaskID: session.TaskID, UploadID: session.UploadID, DocumentID: session.DocumentID, DatasetID: session.DatasetID, StoredPath: finalPath, ParseStoredPath: strings.TrimSpace(completeExt.ParseStoredPath), ContentURL: documentContentPath(session.DatasetID, session.DocumentID), DownloadURL: documentDownloadPath(session.DatasetID, session.DocumentID), FileURL: previewURL, FileSize: totalSize, ConvertStatus: completeExt.ConvertStatus, ConvertError: completeExt.ConvertError, UploadScope: meta.UploadScope}, http.StatusOK, nil
	}
}

func startTaskInternal(r *http.Request, datasetID, taskID string) error {
	_, err := startTasksInternal(r, datasetID, []string{taskID})
	return err
}

func startTasksInternal(r *http.Request, datasetID string, taskIDs []string) ([]StartTaskResult, error) {
	resultsByTaskID := make(map[string]StartTaskResult, len(taskIDs))
	parseTasks := make(map[string]orm.Task, len(taskIDs))
	seen := map[string]struct{}{}
	orderedUniqueIDs := make([]string, 0, len(taskIDs))
	parseTaskIDs := make([]string, 0, len(taskIDs))
	reparseTaskIDs := make([]string, 0, len(taskIDs))
	copyTaskIDs := make([]string, 0, len(taskIDs))
	moveTaskIDs := make([]string, 0, len(taskIDs))
	var dataset orm.Dataset
	_ = store.DB().WithContext(r.Context()).Where("id = ? AND deleted_at IS NULL", datasetID).Take(&dataset).Error
	storeOnly := effectiveProcessingLevel(dataset.ProcessingLevel) == ProcessingLevelStored
	prebuiltMarket := isPrebuiltMarketDataset(dataset)
	// Page uploads finish via tasks:start. Their initial parse task is import
	// bookkeeping, not explicit paper preparation; the bounded scheduler owns it.
	storeOriginalOnly := storeOnly || dataset.Scene == "academic_papers"

	for _, rawTaskID := range taskIDs {
		taskID := strings.TrimSpace(rawTaskID)
		if taskID == "" {
			continue
		}
		if _, ok := seen[taskID]; ok {
			continue
		}
		seen[taskID] = struct{}{}
		orderedUniqueIDs = append(orderedUniqueIDs, taskID)

		var taskRow orm.Task
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Take(&taskRow).Error; err != nil {
			resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "task not found"}
			continue
		}

		var control taskExt
		_ = json.Unmarshal(taskRow.Ext, &control)
		if unconfirmedMarketAttempt(taskRow, control) && r.Context().Value(marketRetryDispatchKey{}) != true {
			resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "Previous submission outcome requires verification"}
			continue
		}

		switch TaskType(strings.TrimSpace(taskRow.TaskType)) {
		case TaskTypeParse, TaskTypeParseUploaded:
			if !storeOriginalOnly && !systemdeps.PythonComponentActive("rag") {
				if prebuiltMarket {
					resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName,
						Status: "FAILED", SubmitStatus: "REJECTED", Message: "RAG component is required to import prebuilt text"}
					continue
				}
				result := StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName,
					Status: "STARTED", SubmitStatus: "ACCEPTED", Message: "native parsing and chunks saved; vector indexing deferred"}
				if err := prepareBaseDocument(r, datasetID, taskRow); err != nil {
					result.Status, result.SubmitStatus, result.Message = "FAILED", "FAILED", err.Error()
				}
				resultsByTaskID[taskID] = result
				continue
			}
			if storeOriginalOnly {
				var ext taskExt
				_ = json.Unmarshal(taskRow.Ext, &ext)
				ext.TaskState = string(TaskStateSucceeded)
				ext.ErrorMessage = ""
				ext.MarketSubmission = "submitted"
				ext.MarketPreviousTaskID = ""
				if err := store.DB().WithContext(r.Context()).Model(&orm.Task{}).Where("id = ? AND dataset_id = ?", taskID, datasetID).Update("ext", mustJSON(ext)).Error; err != nil {
					resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "store document task failed"}
				} else {
					resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName, Status: "STARTED", SubmitStatus: "ACCEPTED", Message: "document stored without parsing"}
				}
				continue
			}
			parseTasks[taskID] = taskRow
			parseTaskIDs = append(parseTaskIDs, taskID)
		case TaskTypeReparse:
			if !systemdeps.PythonComponentActive("rag") {
				if storeOnly {
					resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED",
						Message: "select a parsing level before parsing stored documents"}
					continue
				}
				result := StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, Status: "STARTED", SubmitStatus: "ACCEPTED"}
				if err := prepareBaseDocument(r, datasetID, taskRow); err != nil {
					result.Status, result.SubmitStatus, result.Message = "FAILED", "FAILED", err.Error()
				}
				resultsByTaskID[taskID] = result
				continue
			}
			parseTasks[taskID] = taskRow
			reparseTaskIDs = append(reparseTaskIDs, taskID)
		case TaskTypeCopy:
			if !systemdeps.PythonComponentActive("rag") {
				resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "RAG component is required for this operation"}
				continue
			}
			copyTaskIDs = append(copyTaskIDs, taskID)
		case TaskTypeMove:
			if !systemdeps.PythonComponentActive("rag") && firstNonEmpty(taskRow.TargetDatasetID, datasetID) != datasetID {
				resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "RAG component is required for this operation"}
				continue
			}
			moveTaskIDs = append(moveTaskIDs, taskID)
		default:
			resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "unsupported task type"}
		}
	}

	mergeTaskResults := func(items []StartTaskResult) {
		for _, item := range items {
			resultsByTaskID[item.TaskID] = item
		}
	}

	mergeParseResults := func(ids []string, items []StartTaskResult, err error) {
		mergeTaskResults(items)
		if err == nil {
			return
		}
		for _, id := range ids {
			if _, reported := resultsByTaskID[id]; reported {
				continue
			}
			task := parseTasks[id]
			resultsByTaskID[id] = StartTaskResult{
				TaskID: id, DocumentID: task.DocID, DisplayName: task.DisplayName,
				Status: "FAILED", SubmitStatus: "REJECTED", Message: SafeProcessingMessage(err.Error()),
			}
		}
	}

	parsingTaskIDs := append(append([]string{}, parseTaskIDs...), reparseTaskIDs...)
	if len(parsingTaskIDs) > 0 {
		controls, err := settings.LoadFeatureControls(r.Context(), store.DB(), common.UserID(r))
		if err != nil {
			return nil, fmt.Errorf("query document parsing settings failed: %w", err)
		}
		if !controls.DocumentParsingEnabled {
			for _, taskID := range parsingTaskIDs {
				resultsByTaskID[taskID] = StartTaskResult{
					TaskID:       taskID,
					Status:       "FAILED",
					SubmitStatus: "REJECTED",
					Message:      "document parsing is paused in settings",
				}
			}
		} else {
			if len(parseTaskIDs) > 0 {
				items, err := startParseTasksInternal(r, datasetID, parseTaskIDs)
				mergeParseResults(parseTaskIDs, items, err)
			}
			if len(reparseTaskIDs) > 0 {
				items, err := startReparseTasksInternal(r, datasetID, reparseTaskIDs)
				mergeParseResults(reparseTaskIDs, items, err)
			}
		}
	}
	if len(copyTaskIDs) > 0 {
		items, _ := startCopyTasksInternal(r, datasetID, copyTaskIDs)
		mergeTaskResults(items)
	}
	if len(moveTaskIDs) > 0 {
		items, _ := startMoveTasksInternal(r, datasetID, moveTaskIDs)
		mergeTaskResults(items)
	}

	resultsResp := make([]StartTaskResult, 0, len(orderedUniqueIDs))
	startedCount := 0
	for _, taskID := range orderedUniqueIDs {
		if result, ok := resultsByTaskID[taskID]; ok {
			if result.Status == "FAILED" {
				var row orm.Task
				if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Take(&row).Error; err == nil {
					markTaskStartFailed(r.Context(), datasetID, row, result.Message)
				}
			}
			if result.Status == "STARTED" {
				startedCount++
			}
			if result.Status == "FAILED" && result.Message != "" {
				result.Message = SafeProcessingMessage(result.Message)
			}
			resultsResp = append(resultsResp, result)
		}
	}
	if startedCount == 0 {
		return resultsResp, taskSubmissionFailure(resultsResp)
	}
	return resultsResp, nil
}

func taskSubmissionFailure(results []StartTaskResult) error {
	err := common.ResolveAppError("no tasks submitted successfully", http.StatusInternalServerError)
	err.Message = submissionReasonMissing
	for _, result := range results {
		if strings.TrimSpace(result.Message) != "" && !isSubmissionSummary(result.Message) && result.Message != submissionReasonMissing {
			err.Message = SafeProcessingMessage(result.Message)
			break
		}
	}
	return err
}

func startParseTasksInternal(r *http.Request, datasetID string, taskIDs []string) ([]StartTaskResult, error) {
	return startParseTasksInternalAtLevel(r, datasetID, taskIDs, "")
}

// startParseTasksInternalAtLevel allows on-demand readers to request only the
// parsed artifact without changing the dataset's default processing level.
func startParseTasksInternalAtLevel(r *http.Request, datasetID string, taskIDs []string, requestedLevel string) ([]StartTaskResult, error) {
	return startParseTasksAtLevel(r.Context(), common.UserID(r), datasetID, taskIDs, requestedLevel)
}

// Task IDs are durable across lost responses and worker recovery. New reparse
// attempts create new task IDs and therefore a new submission identity.
func parseSubmissionKey(datasetID string, tasks []orm.Task) string {
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	sort.Strings(ids)
	return fmt.Sprintf("parse-%x", sha256.Sum256([]byte(datasetID+":"+strings.Join(ids, ","))))
}

func startParseTasksAtLevel(ctx context.Context, userID, datasetID string, taskIDs []string, requestedLevel string) ([]StartTaskResult, error) {
	if err := checkPaperChatPreparation(ctx, userID, datasetID); err != nil {
		return nil, err
	}
	if ctx.Value(paperProcessingWorker{}) != true {
		var ds orm.Dataset
		if err := store.DB().WithContext(ctx).Select("id,scene,processing_level").Where("id=? AND deleted_at IS NULL", datasetID).Take(&ds).Error; err != nil {
			return nil, err
		}
		if ds.Scene == "academic_papers" && effectiveProcessingLevel(ds.ProcessingLevel) != ProcessingLevelStored {
			return queuePaperProcessing(ctx, store.DB(), userID, datasetID, taskIDs, requestedLevel)
		}
	}

	if !systemdeps.PythonComponentActive("rag") {
		level := requestedLevel
		if strings.TrimSpace(level) == "" {
			var ds orm.Dataset
			if err := store.DB().WithContext(ctx).Where("id=? AND deleted_at IS NULL", datasetID).Take(&ds).Error; err != nil {
				return nil, err
			}
			level = ds.ProcessingLevel
		}
		if effectiveProcessingLevel(level) != ProcessingLevelIndexed {
			return startNativeParseTasks(ctx, userID, datasetID, taskIDs)
		}
		return nil, fmt.Errorf("向量索引需要本地知识库组件，请前往设置中的系统工具安装并启用。原文件和解析结果不受影响。")
	}
	kbID := datasetKbIDByID(datasetID)
	if kbID == "" {
		return nil, fmt.Errorf("dataset kb mapping not found")
	}
	var dataset orm.Dataset
	if err := store.DB().WithContext(ctx).Where("id = ? AND deleted_at IS NULL", datasetID).Take(&dataset).Error; err != nil {
		return nil, fmt.Errorf("dataset not found")
	}
	processingLevel := effectiveProcessingLevel(dataset.ProcessingLevel)
	if strings.TrimSpace(requestedLevel) != "" {
		processingLevel = effectiveProcessingLevel(requestedLevel)
	}
	prebuiltMarket := isPrebuiltMarketDataset(dataset) && processingLevel == ProcessingLevelChunked
	var llmConfig, ocrConfig map[string]any
	if !prebuiltMarket {
		var err error
		llmConfig, err = loadParsingLLMConfig(ctx, store.DB(), userID, processingLevel)
		if errors.Is(err, errEmbeddingStateChanged) {
			return nil, err
		}
		if validationErr := validateParsingLLMConfig(ctx, store.DB(), userID, processingLevel, llmConfig, err); validationErr != nil {
			return nil, validationErr
		}
		if err != nil {
			log.Printf("[startParseTasksInternal] failed to load llm_config for user=%s: %v", userID, err)
		}
		llmConfig = normalizeParsingLLMConfig(llmConfig)
		ocrConfig, err = loadIngestionParser(ctx, userID)
		if err != nil {
			return nil, err
		}
	}
	parseProfile := resolveDocumentParseProfile()
	applog.Logger.Info().
		Str("document_parse_profile", string(parseProfile)).
		Str("document_parse_strategy", documentParseStrategyName(parseProfile)).
		Msg("resolved document parse profile")
	resultsByTaskID := make(map[string]StartTaskResult, len(taskIDs))
	orderedUniqueIDs := make([]string, 0, len(taskIDs))

	type startCandidate struct {
		task   orm.Task
		doc    orm.Document
		docExt documentExt
	}
	candidates := make([]startCandidate, 0, len(taskIDs))
	pdfCandidates := make([]startCandidate, 0, len(taskIDs))
	officeCandidates := make([]startCandidate, 0, len(taskIDs))

	for _, taskID := range taskIDs {
		orderedUniqueIDs = append(orderedUniqueIDs, taskID)
		var taskRow orm.Task
		if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Take(&taskRow).Error; err != nil {
			resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "task not found"}
			continue
		}
		var docRow orm.Document
		if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.DocID, datasetID).Take(&docRow).Error; err != nil {
			log.Printf("[startTask] document not found task=%s doc=%s dataset=%s err=%v", taskID, taskRow.DocID, datasetID, err)
			resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "document not found"}
			continue
		}
		var dExt documentExt
		_ = json.Unmarshal(docRow.Ext, &dExt)
		if strings.TrimSpace(dExt.StoredPath) == "" {
			resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "uploaded file path is empty"}
			continue
		}
		var submittedExt taskExt
		_ = json.Unmarshal(taskRow.Ext, &submittedExt)
		submittedExt.ProcessingLevel = processingLevel
		submittedExt.ProcessingRevision = dataset.ProcessingRevision
		if submittedExt.IndexRequested {
			submittedExt.IndexGeneration, _ = llmConfig["_embedding_generation"].(int64)
		}
		taskRow.Ext = mustJSON(submittedExt)
		if prebuiltMarket {
			if dExt.PrebuiltPath == "" {
				resultsByTaskID[taskID] = StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "prebuilt text object is missing"}
				continue
			}
		} else if !submittedExt.IndexRequested {
			bindNativeIndexTask(ctx, datasetID, docRow.ID, taskRow.ID, processingLevel, llmConfig["_embedding_generation"].(int64))
		}
		if normalizeSpreadsheetDirectParse(&dExt) || normalizeLocalOfficeDirectParse(&dExt, parseProfile) {
			persistDocumentConvertState(ctx, datasetID, docRow.ID, dExt)
		}
		if parseProfile == documentParseProfileLocal && needsOfficeConvertBeforeParse(dExt, ocrConfig, parseProfile) {
			resultsByTaskID[taskID] = StartTaskResult{
				TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName,
				Status: "FAILED", SubmitStatus: "REJECTED",
				Message: "桌面版不支持 Office 转 PDF，请先将文件转换为 DOCX、PPTX 或 PDF 后上传。",
			}
			continue
		}
		candidate := startCandidate{task: taskRow, doc: docRow, docExt: dExt}
		candidates = append(candidates, candidate)
		if needsOfficeConvertBeforeParse(dExt, ocrConfig, parseProfile) {
			officeCandidates = append(officeCandidates, candidate)
		} else {
			pdfCandidates = append(pdfCandidates, candidate)
		}
	}

	if len(candidates) == 0 {
		resultsResp := make([]StartTaskResult, 0, len(orderedUniqueIDs))
		for _, taskID := range orderedUniqueIDs {
			if result, ok := resultsByTaskID[taskID]; ok {
				if result.Status == "FAILED" && result.Message != "" {
					result.Message = SafeProcessingMessage(result.Message)
				}
				resultsResp = append(resultsResp, result)
			}
		}
		return resultsResp, fmt.Errorf("no valid tasks to start")
	}

	if len(pdfCandidates) > 0 {
		baseTasks := make([]orm.Task, 0, len(pdfCandidates))
		baseDocs := make([]orm.Document, 0, len(pdfCandidates))
		baseDocExts := make([]documentExt, 0, len(pdfCandidates))
		items := make([]addFileItem, 0, len(pdfCandidates))
		for _, candidate := range pdfCandidates {
			parsePath := parsePathForIngestion(candidate.docExt, ocrConfig, parseProfile)
			if strings.TrimSpace(parsePath) == "" {
				resultsByTaskID[candidate.task.ID] = StartTaskResult{TaskID: candidate.task.ID, DocumentID: candidate.doc.ID, DisplayName: candidate.doc.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "parse file path is empty"}
				continue
			}
			baseTasks = append(baseTasks, candidate.task)
			baseDocs = append(baseDocs, candidate.doc)
			baseDocExts = append(baseDocExts, candidate.docExt)
			items = append(items, buildAddFileItem(datasetID, candidate.task, candidate.doc, candidate.docExt, parsePath))
		}
		if len(baseTasks) > 0 {
			submissionScope := datasetID
			if attempt, _ := ctx.Value(prebuiltRetryAttemptKey{}).(string); prebuiltMarket && attempt != "" {
				submissionScope += ":" + attempt
			}
			extResults, err := callExternalAddDocsContext(ctx, addRequest{Items: items, KbID: kbID, SourceType: "EXTERNAL", IdempotencyKey: parseSubmissionKey(submissionScope, baseTasks), ModelConfig: llmConfig, OCRConfig: ocrConfig, ProcessingLevel: processingLevel})
			if err != nil {
				reason := parseSubmissionMessage(err)
				for i, taskRow := range baseTasks {
					resultsByTaskID[taskRow.ID] = StartTaskResult{TaskID: taskRow.ID, DocumentID: baseDocs[i].ID, DisplayName: baseDocs[i].DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: reason}
				}
			} else {
				created, bindErr := bindExternalBatchAddResults(datasetID, baseTasks, baseDocs, baseDocExts, extResults)
				if bindErr != nil {
					for i, taskRow := range baseTasks {
						resolved := common.ResolveAppError(bindErr.Error(), http.StatusBadGateway)
						resultsByTaskID[taskRow.ID] = StartTaskResult{TaskID: taskRow.ID, DocumentID: baseDocs[i].ID, DisplayName: baseDocs[i].DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: resolved.Message, Detail: fmt.Sprint(resolved.Detail)}
					}
				} else {
					for _, item := range extResults {
						if item.Rejection != "" {
							resultsByTaskID[item.CoreTaskID] = StartTaskResult{TaskID: item.CoreTaskID, DocumentID: item.CoreDocumentID,
								DisplayName: item.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: item.Rejection}
						}
					}
					for _, row := range created {
						resultsByTaskID[row.ID] = StartTaskResult{TaskID: row.ID, DocumentID: row.DocID, DisplayName: row.DisplayName, Status: "STARTED", SubmitStatus: "SUBMITTED"}
					}
				}
			}
		}
	}

	if len(officeCandidates) > 0 {
		type officeOutcome struct {
			task   orm.Task
			doc    orm.Document
			docExt documentExt
			result StartTaskResult
		}
		outcomes := make([]officeOutcome, len(officeCandidates))
		workerLimit := officeConvertWorkers()
		guard := make(chan struct{}, workerLimit)
		var wg sync.WaitGroup
		for i, candidate := range officeCandidates {
			wg.Add(1)
			guard <- struct{}{}
			go func(idx int, candidate startCandidate) {
				defer wg.Done()
				defer func() { <-guard }()
				dExt := cloneDocumentExt(candidate.docExt)
				callOfficeConvertWithRetry(ctx, &dExt, parseProfile)
				persistDocumentConvertState(ctx, datasetID, candidate.doc.ID, dExt)
				if parseProfile == documentParseProfileLocal && strings.TrimSpace(dExt.ConvertStatus) == ConvertStatusFailed {
					msg := strings.TrimSpace(dExt.ConvertError)
					if msg == "" {
						msg = officeConvertUserError(parseProfile, "local Office to PDF fallback failed")
					}
					outcomes[idx] = officeOutcome{task: candidate.task, doc: candidate.doc, docExt: dExt, result: StartTaskResult{TaskID: candidate.task.ID, DocumentID: candidate.doc.ID, DisplayName: candidate.doc.DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: msg}}
					return
				}
				parsePath := parsePathForAdd(dExt)
				if strings.TrimSpace(parsePath) == "" {
					outcomes[idx] = officeOutcome{task: candidate.task, doc: candidate.doc, docExt: dExt, result: StartTaskResult{TaskID: candidate.task.ID, DocumentID: candidate.doc.ID, DisplayName: candidate.doc.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "parse file path is empty"}}
					return
				}
				item := buildAddFileItem(datasetID, candidate.task, candidate.doc, dExt, parsePath)
				extResults, err := callExternalAddDocsContext(ctx, addRequest{Items: []addFileItem{item}, KbID: kbID, SourceType: "EXTERNAL", IdempotencyKey: newTaskID(), ModelConfig: llmConfig, OCRConfig: ocrConfig, ProcessingLevel: processingLevel})
				if err != nil {
					outcomes[idx] = officeOutcome{task: candidate.task, doc: candidate.doc, docExt: dExt, result: StartTaskResult{TaskID: candidate.task.ID, DocumentID: candidate.doc.ID, DisplayName: candidate.doc.DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: parseSubmissionMessage(err)}}
					return
				}
				created, bindErr := bindExternalBatchAddResults(datasetID, []orm.Task{candidate.task}, []orm.Document{candidate.doc}, []documentExt{dExt}, extResults)
				if bindErr != nil || len(created) == 0 {
					msg := "bind external add result failed"
					if bindErr != nil {
						msg = bindErr.Error()
					}
					outcomes[idx] = officeOutcome{task: candidate.task, doc: candidate.doc, docExt: dExt, result: StartTaskResult{TaskID: candidate.task.ID, DocumentID: candidate.doc.ID, DisplayName: candidate.doc.DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: msg}}
					return
				}
				outcomes[idx] = officeOutcome{task: candidate.task, doc: candidate.doc, docExt: dExt, result: StartTaskResult{TaskID: created[0].ID, DocumentID: created[0].DocID, DisplayName: created[0].DisplayName, Status: "STARTED", SubmitStatus: "SUBMITTED"}}
			}(i, candidate)
		}
		wg.Wait()
		for _, outcome := range outcomes {
			if strings.TrimSpace(outcome.task.ID) == "" {
				continue
			}
			resultsByTaskID[outcome.task.ID] = outcome.result
		}
	}

	resultsResp := make([]StartTaskResult, 0, len(orderedUniqueIDs))
	startedCount := 0
	for _, taskID := range orderedUniqueIDs {
		if result, ok := resultsByTaskID[taskID]; ok {
			if result.Status == "STARTED" {
				startedCount++
			}
			if result.Status == "FAILED" && result.Message != "" {
				result.Message = SafeProcessingMessage(result.Message)
			}
			resultsResp = append(resultsResp, result)
		}
	}
	if startedCount == 0 {
		return resultsResp, taskSubmissionFailure(resultsResp)
	}
	return resultsResp, nil
}

func buildTaskResponse(r *http.Request, row orm.Task) TaskResponse {
	var ext taskExt
	_ = json.Unmarshal(row.Ext, &ext)
	resp := TaskResponse{
		Name:            "datasets/" + row.DatasetID + "/tasks/" + row.ID,
		TaskID:          row.ID,
		DocumentID:      row.DocID,
		DataSourceType:  firstNonEmpty(ext.DataSourceType, "LOCAL_FILE"),
		Creator:         row.CreateUserName,
		TaskInfo:        TaskInfo{TotalDocumentCount: 1},
		CreateTime:      row.CreatedAt.UTC().Format(time.RFC3339),
		DisplayName:     firstNonEmpty(row.DisplayName, ext.DisplayName),
		TaskType:        firstNonEmpty(row.TaskType, ext.TaskType),
		TargetDatasetID: firstNonEmpty(row.TargetDatasetID, ext.TargetDatasetID),
		TargetPID:       firstNonEmpty(row.TargetPID, ext.TargetPID),
	}
	lazyDoc := ""
	var docRow orm.Document
	if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", row.DocID, row.DatasetID).Take(&docRow).Error; err == nil {
		lazyDoc = strings.TrimSpace(docRow.LazyllmDocID)
		docDisplayName := strings.TrimSpace(docRow.DisplayName)
		if TaskType(strings.TrimSpace(row.TaskType)) == TaskTypeReparse && docDisplayName != "" &&
			!strings.Contains(resp.DisplayName, docDisplayName) {
			resp.DisplayName = docDisplayName + " - " + resp.DisplayName
		}
		var dExt documentExt
		_ = json.Unmarshal(docRow.Ext, &dExt)
		resp.PDFConvertResult = strings.TrimSpace(docRow.PDFConvertResult)
		resp.ParseStoredPath = strings.TrimSpace(dExt.ParseStoredPath)
		resp.ConvertRequired = dExt.ConvertRequired
		resp.ConvertStatus = dExt.ConvertStatus
		resp.ConvertError = dExt.ConvertError
		resp.DocumentInfo = []TaskDocumentInfo{{DocumentID: docRow.ID, DisplayName: docRow.DisplayName, DocumentSize: dExt.FileSize}}
		if dExt.StoredName != "" || dExt.StoredPath != "" || dExt.ParseStoredPath != "" {
			resp.Files = []TaskFile{{DisplayName: docRow.DisplayName, StoredName: dExt.StoredName, StoredPath: dExt.StoredPath, ParseStoredPath: dExt.ParseStoredPath, FileSize: dExt.FileSize, RelativePath: dExt.RelativePath, ContentType: dExt.ContentType}}
		}
		resp.TaskInfo.TotalDocumentSize = dExt.FileSize
		resp.TaskInfo.TotalDocumentCount = 1
	}
	var extTask readonlyorm.LazyLLMDocServiceTaskRow
	extTaskFound := false
	lazyTask := strings.TrimSpace(row.LazyllmTaskID)
	if lazyTask != "" && lazyDoc != "" {
		if err := store.LazyLLMDB().WithContext(r.Context()).Table((readonlyorm.LazyLLMDocServiceTaskRow{}).TableName()).Where("task_id = ? AND doc_id = ?", lazyTask, lazyDoc).Take(&extTask).Error; err == nil {
			extTaskFound = true
		}
	}
	if !extTaskFound && lazyTask != "" && lazyDoc == "" {
		// Document was deleted from core DB (lazyDoc is empty) but the lazyllm task record
		// may still exist. Query by task_id alone so we can report the correct terminal state
		// rather than falling back to a misleading CREATING/WAITING default.
		if err := store.LazyLLMDB().WithContext(r.Context()).Table((readonlyorm.LazyLLMDocServiceTaskRow{}).TableName()).Where("task_id = ?", lazyTask).Take(&extTask).Error; err == nil {
			extTaskFound = true
		}
	}
	if !extTaskFound && lazyDoc != "" && TaskType(strings.TrimSpace(row.TaskType)) != TaskTypeReparse {
		if err := store.LazyLLMDB().WithContext(r.Context()).Table((readonlyorm.LazyLLMDocServiceTaskRow{}).TableName()).Where("doc_id = ?", lazyDoc).Order("updated_at DESC").Take(&extTask).Error; err == nil {
			extTaskFound = true
		}
	}
	if extTaskFound {
		resp.TaskState = strings.TrimSpace(extTask.Status)
		if extTask.ErrorMsg != nil && strings.TrimSpace(*extTask.ErrorMsg) != "" {
			resp.ErrMsg = strings.TrimSpace(*extTask.ErrorMsg)
		}
		if extTask.StartedAt != nil {
			resp.StartTime = extTask.StartedAt.UTC().Format(time.RFC3339Nano)
		}
		if extTask.FinishedAt != nil {
			resp.FinishTime = extTask.FinishedAt.UTC().Format(time.RFC3339Nano)
		}
	} else {
		// When there is no lazyllm task record we fall back to the state stored in ext.
		// If ext.TaskState is empty this task was created before state tracking was added.
		// In that case, check whether the associated document exists and has a lazyllm_doc_id;
		// if so the task already completed successfully in the past.  Only default to
		// TaskStateCreating (which renders as WAITING/in-progress) when it really appears to
		// be a brand-new un-submitted task (no lazyllm doc at all and no terminal state in ext).
		rawState := strings.TrimSpace(ext.TaskState)
		if rawState == "" {
			if lazyTask != "" {
				rawState = string(TaskStateRunning)
			} else if lazyDoc != "" {
				// Document was already registered with lazyllm → task must have completed.
				rawState = string(TaskStateSucceeded)
			} else {
				rawState = string(TaskStateCreating)
			}
		}
		resp.TaskState = rawState
		resp.ErrMsg = strings.TrimSpace(ext.ErrorMessage)
	}
	var extDoc readonlyorm.LazyLLMDocRow
	if lazyDoc != "" {
		if err := store.LazyLLMDB().WithContext(r.Context()).Table((readonlyorm.LazyLLMDocRow{}).TableName()).Where("doc_id = ?", lazyDoc).Take(&extDoc).Error; err == nil {
			sz := int64(0)
			if extDoc.SizeBytes != nil {
				sz = int64(*extDoc.SizeBytes)
			}
			if len(resp.DocumentInfo) == 0 {
				resp.DocumentInfo = []TaskDocumentInfo{{DocumentID: row.DocID, DisplayName: extDoc.Filename, DocumentState: strings.TrimSpace(extDoc.UploadStatus), DocumentSize: sz}}
			} else {
				resp.DocumentInfo[0].DisplayName = firstNonEmpty(resp.DocumentInfo[0].DisplayName, extDoc.Filename)
				resp.DocumentInfo[0].DocumentState = strings.TrimSpace(extDoc.UploadStatus)
				resp.DocumentInfo[0].DocumentSize = maxInt64(resp.DocumentInfo[0].DocumentSize, sz)
			}
			if len(resp.Files) == 0 {
				resp.Files = []TaskFile{{DisplayName: extDoc.Filename, StoredName: filepath.Base(extDoc.Path), StoredPath: extDoc.Path, FileSize: sz}}
			} else if resp.Files[0].FileSize == 0 {
				resp.Files[0].FileSize = sz
			}
			resp.TaskInfo.TotalDocumentSize = maxInt64(resp.TaskInfo.TotalDocumentSize, sz)
		}
	}
	if unconfirmedMarketAttempt(row, ext) {
		resp.TaskState = "UNKNOWN"
		resp.ErrMsg = ""
		resp.StartTime = ""
		resp.FinishTime = ""
	}

	if isSuccessState(resp.TaskState) {
		resp.TaskInfo.SucceedDocumentSize = resp.TaskInfo.TotalDocumentSize
		resp.TaskInfo.SucceedDocumentCount = resp.TaskInfo.TotalDocumentCount
	} else if resp.TaskState == string(TaskStateFailed) || strings.EqualFold(resp.TaskState, "FAILED") {
		resp.TaskInfo.FailedDocumentSize = resp.TaskInfo.TotalDocumentSize
		resp.TaskInfo.FailedDocumentCount = resp.TaskInfo.TotalDocumentCount
	}
	resp.TaskState = NormalizeTaskStateForUI(resp.TaskState)
	if resp.TaskState == "FAILED" {
		if resp.ErrMsg == "" {
			resp.ErrMsg = resp.ConvertError
		}
		resp.ErrMsg = mapParseTaskError(resp.ErrMsg)
		if resp.ErrMsg == "" {
			resp.ErrMsg = defaultParseTaskErrCode
		}
	}
	if resp.FinishTime == "" && isTerminalTaskStateForUI(resp.TaskState) {
		resp.FinishTime = row.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return resp
}

func updateTaskDeletion(w http.ResponseWriter, r *http.Request, deleted bool) {
	datasetID := datasetIDFromPath(r)
	taskID := taskIDFromPath(r)
	if datasetID == "" || taskID == "" {
		common.ReplyErr(w, "missing dataset or task", http.StatusBadRequest)
		return
	}
	if _, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload); !ok {
		replyDatasetForbidden(w)
		return
	}
	now := time.Now().UTC()
	if deleted {
		_ = store.DB().WithContext(r.Context()).Model(&orm.Task{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Update("deleted_at", now).Error
	}
	w.WriteHeader(http.StatusOK)
}

func updateTaskStateEndpoint(w http.ResponseWriter, r *http.Request, action string) {
	datasetID := datasetIDFromPath(r)
	taskID := taskIDFromPath(r)
	if datasetID == "" || taskID == "" {
		common.ReplyErr(w, "missing dataset or task", http.StatusBadRequest)
		return
	}
	if _, _, ok := requireDatasetPermission(r, datasetID, acl.PermissionDatasetUpload); !ok {
		replyDatasetForbidden(w)
		return
	}

	var raw map[string]any
	if r.Body != nil {
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil && err != io.EOF {
			common.ReplyErr(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}

	var taskRow orm.Task
	if err := store.DB().WithContext(r.Context()).
		Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).
		First(&taskRow).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			common.ReplyErr(w, "task not found", http.StatusNotFound)
			return
		}
		common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), http.StatusInternalServerError)
		return
	}

	bodyTaskIDValue, _ := raw["task_id"].(string)
	bodyTaskID := strings.TrimSpace(bodyTaskIDValue)
	if bodyTaskID != "" && bodyTaskID != taskID {
		common.ReplyErr(w, "task_id in body does not match path", http.StatusBadRequest)
		return
	}

	externalTaskID := strings.TrimSpace(taskRow.LazyllmTaskID)
	if externalTaskID == "" {
		common.ReplyErr(w, "external task id is empty", http.StatusBadRequest)
		return
	}

	err := callExternalSuspendJob(r, ExternalCancelTaskRequest{TaskID: externalTaskID})
	if err != nil {
		common.ReplyAppErr(w, common.ResolveAppError(err.Error(), http.StatusBadGateway))
		return
	}
	w.WriteHeader(http.StatusOK)
}

func loadUploadMeta(session orm.UploadSession) (uploadMeta, string, error) {
	var meta uploadMeta
	_ = json.Unmarshal(session.Ext, &meta)
	dir := uploadDirForMeta(meta, session)
	if meta.UploadID == "" {
		b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			return meta, dir, err
		}
		if err := json.Unmarshal(b, &meta); err != nil {
			return meta, dir, err
		}
	}
	if strings.TrimSpace(meta.UploadScope) == "" {
		meta.UploadScope = uploadScopeTask
	}
	if strings.TrimSpace(meta.CreateUserID) == "" {
		meta.CreateUserID = strings.TrimSpace(session.CreateUserID)
	}
	if strings.TrimSpace(meta.CreateUserName) == "" {
		meta.CreateUserName = strings.TrimSpace(session.CreateUserName)
	}
	return meta, dir, nil
}

func uploadDirForMeta(meta uploadMeta, session orm.UploadSession) string {
	scope := strings.ToUpper(strings.TrimSpace(meta.UploadScope))
	switch scope {
	case uploadScopeDataset:
		return buildDatasetUploadDir(session.TenantID, session.DatasetID, session.UploadID)
	case uploadScopeTemp:
		return buildTempUploadDir(firstNonEmpty(meta.CreateUserID, session.CreateUserID), session.UploadID)
	default:
		return buildTaskUploadDir(session.TenantID, session.DatasetID, session.TaskID, session.UploadID)
	}
}

func multipartOrSingle(totalParts int) string {
	if totalParts > 1 {
		return "MULTIPART"
	}
	return "SINGLE"
}

func appendUniquePart(parts []int, part int) []int {
	for _, p := range parts {
		if p == part {
			return parts
		}
	}
	return append(parts, part)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isSuccessState(state string) bool {
	s := strings.ToUpper(strings.TrimSpace(state))
	return s == string(TaskStateSucceeded) || s == "SUCCEEDED" || s == "SUCCESS"
}

// NormalizeTaskStateForUI maps core/lazyllm task states to the values expected
// by the knowledge import-task panel and progress aggregation
// (WAITING / WORKING / SUCCESS / FAILED / CANCELED).
func NormalizeTaskStateForUI(state string) string {
	s := strings.ToUpper(strings.TrimSpace(state))
	switch s {
	case string(TaskStateCreating), string(TaskStateUploading), string(TaskStateUploaded):
		return "WAITING"
	case string(TaskStateRunning), "STARTED", "SUBMITTED", "PROCESSING":
		return "WORKING"
	case string(TaskStateSucceeded):
		return "SUCCESS"
	case string(TaskStateFailed):
		return "FAILED"
	case string(TaskStateCancelled), string(TaskStateSuspended):
		return "CANCELED"
	default:
		return strings.TrimSpace(state)
	}
}

// uiTaskStatusToInternalStates maps the three UI-level task status values
// ("running", "success", "failed") to the raw status strings stored in the
// lazyllm_doc_service_tasks table. These are the values used for DB-level
// filtering in ListTasks so that pagination is accurate.
func uiTaskStatusToInternalStates(uiStatus string) []string {
	switch strings.ToLower(strings.TrimSpace(uiStatus)) {
	case "running":
		return []string{"CREATING", "UPLOADING", "UPLOADED", "RUNNING", "STARTED", "SUBMITTED", "PROCESSING", "WAITING", "WORKING"}
	case "success":
		return []string{"SUCCEEDED", "SUCCESS"}
	case "failed":
		return []string{"FAILED", "CANCELED", "SUSPENDED"}
	default:
		return nil
	}
}

func taskStateMatchesFilter(state string, filter string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return true
	}
	if states := uiTaskStatusToInternalStates(filter); len(states) > 0 {
		current := strings.ToUpper(strings.TrimSpace(state))
		for _, candidate := range states {
			if current == strings.ToUpper(strings.TrimSpace(candidate)) {
				return true
			}
		}
		return false
	}
	return strings.EqualFold(strings.TrimSpace(state), filter)
}

func isTerminalTaskStateForUI(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "FAILED", "SUCCESS", "CANCELED", "CANCELLED":
		return true
	default:
		return false
	}
}

func markTaskStartFailed(ctx context.Context, datasetID string, taskRow orm.Task, errMsg string) {
	var ext taskExt
	_ = json.Unmarshal(taskRow.Ext, &ext)
	ext.TaskState = string(TaskStateFailed)
	ext.ErrorMessage = strings.TrimSpace(errMsg)
	if ext.ErrorMessage == "" {
		ext.ErrorMessage = defaultParseTaskErrCode
	}
	now := time.Now().UTC()
	if err := store.DB().WithContext(ctx).Model(&orm.Task{}).
		Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.ID, datasetID).
		Updates(map[string]any{"ext": mustJSON(ext), "updated_at": now}).Error; err != nil {
		applog.Logger.Error().
			Err(err).
			Str("handler", "markTaskStartFailed").
			Str("task_id", taskRow.ID).
			Str("dataset_id", datasetID).
			Msg("failed to persist task failure state")
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func validateCreateTaskItem(item CreateTaskItem, datasetID, taskType string) error {
	if strings.TrimSpace(datasetID) == "" {
		return fmt.Errorf("dataset is required")
	}
	switch TaskType(taskType) {
	case TaskTypeParse, TaskTypeParseUploaded, TaskTypeReparse, TaskTypeCopy, TaskTypeMove:
	default:
		return fmt.Errorf("unsupported task type")
	}
	if strings.TrimSpace(item.Task.DocumentID) != "" && len(item.Task.DocumentIDs) > 0 {
		return fmt.Errorf("document_id and document_ids cannot be set together")
	}
	if (TaskType(taskType) == TaskTypeCopy || TaskType(taskType) == TaskTypeMove) && strings.TrimSpace(item.Task.TargetDatasetID) == "" {
		return fmt.Errorf("target_dataset_id is required for copy/move task")
	}
	// target_pid can be empty for copy/move, which means moving/copying into dataset root.
	uploadFileID := strings.TrimSpace(item.UploadFileID)
	contentHash := strings.ToLower(strings.TrimSpace(item.ContentHash))
	if uploadFileID != "" && contentHash != "" {
		return fmt.Errorf("upload_file_id and content_hash cannot be set together")
	}
	if uploadFileID != "" || contentHash != "" {
		if strings.TrimSpace(item.Task.DocumentID) != "" || len(item.Task.DocumentIDs) > 0 {
			return fmt.Errorf("document_id/document_ids cannot be set when an uploaded file is used")
		}
		for _, f := range item.Task.Files {
			if strings.TrimSpace(f.StoredPath) != "" {
				return fmt.Errorf("stored_path must not be provided when an uploaded file is used")
			}
		}
		if contentHash != "" {
			if TaskType(taskType) != TaskTypeParse && TaskType(taskType) != TaskTypeParseUploaded {
				return fmt.Errorf("content_hash is only supported for parse tasks")
			}
			if _, err := normalizeFileHashes([]string{contentHash}); err != nil {
				return err
			}
		}
		return nil
	}
	if TaskType(taskType) == TaskTypeParse || TaskType(taskType) == TaskTypeParseUploaded {
		if strings.TrimSpace(item.Task.DocumentID) == "" && len(item.Task.DocumentIDs) == 0 {
			return fmt.Errorf("upload_file_id or document_id is required for parse task")
		}
	}
	if strings.TrimSpace(item.Task.DocumentID) == "" && len(item.Task.DocumentIDs) == 0 {
		return fmt.Errorf("document_id is required")
	}
	return nil
}

func expandCreateTaskItems(item CreateTaskItem, taskType string) []CreateTaskItem {
	if strings.TrimSpace(item.UploadFileID) != "" {
		return []CreateTaskItem{item}
	}
	if strings.TrimSpace(item.Task.DocumentID) != "" {
		return []CreateTaskItem{item}
	}
	if len(item.Task.DocumentIDs) <= 1 {
		return []CreateTaskItem{item}
	}
	switch TaskType(taskType) {
	case TaskTypeParse, TaskTypeParseUploaded, TaskTypeReparse, TaskTypeCopy, TaskTypeMove:
		expanded := make([]CreateTaskItem, 0, len(item.Task.DocumentIDs))
		for _, documentID := range item.Task.DocumentIDs {
			docID := strings.TrimSpace(documentID)
			if docID == "" {
				continue
			}
			next := item
			next.Task.DocumentID = docID
			next.Task.DocumentIDs = nil
			expanded = append(expanded, next)
		}
		if len(expanded) > 0 {
			return expanded
		}
	}
	return []CreateTaskItem{item}
}

func bindExternalAddResults(datasetID string, baseTask orm.Task, baseDoc orm.Document, baseDocExt documentExt, results []addResultItem) error {
	_, err := bindExternalBatchAddResults(datasetID, []orm.Task{baseTask}, []orm.Document{baseDoc}, []documentExt{baseDocExt}, results)
	return err
}

var OnAcademicDocumentSubmitted func(*gorm.DB, orm.Document) error

func bindExternalBatchAddResults(datasetID string, baseTasks []orm.Task, baseDocs []orm.Document, baseDocExts []documentExt, results []addResultItem) (published []orm.Task, publishErr error) {
	defer func() {
		if publishErr != nil {
			ids := make([]string, 0, len(results))
			for _, result := range results {
				ids = append(ids, result.DocID)
			}
			if err := rejectExternalPublications(store.DB(), datasetID, ids); err != nil {
				publishErr = errors.Join(publishErr, err)
			}
		}
	}()
	if len(baseTasks) == 0 || len(baseDocs) == 0 || len(baseDocExts) == 0 {
		return nil, fmt.Errorf("empty base task/document set")
	}
	if len(baseTasks) != len(baseDocs) || len(baseDocs) != len(baseDocExts) {
		return nil, fmt.Errorf("base task/document set size mismatch")
	}
	matchedResults, err := matchAddResultsPrecisely(baseTasks, baseDocs, baseDocExts, results)
	if err != nil {
		return nil, err
	}
	created := make([]orm.Task, 0, len(matchedResults))
	now := time.Now().UTC()
	db := store.DB()
	err = common.ImmediateTransactionWithSQLiteBusyRetry(db.Statement.Context, db, func(tx *gorm.DB) error {
		// Keep only results from the transaction attempt that commits.
		created = created[:0]
		for i, result := range matchedResults {
			if result.Rejection != "" {
				continue
			}
			baseTask := baseTasks[i]
			baseDoc := baseDocs[i]
			baseDocExt := baseDocExts[i]
			if err := validateTaskPublication(tx, datasetID, baseTask, baseDoc); err != nil {
				return err
			}
			newLazyllmDoc := strings.TrimSpace(result.DocID)
			newLazyllmTask := strings.TrimSpace(result.TaskID)
			displayName := firstNonEmpty(result.DisplayName, baseDoc.DisplayName)
			docExt := baseDocExt
			updatesDoc := map[string]any{"lazyllm_doc_id": newLazyllmDoc, "file_id": baseDoc.ID, "display_name": displayName, "ext": mustJSON(docExt), "updated_at": now}
			updatedDocument := tx.Model(&orm.Document{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", baseDoc.ID, datasetID).Updates(updatesDoc)
			if updatedDocument.Error != nil {
				return updatedDocument.Error
			}
			if updatedDocument.RowsAffected != 1 {
				return fmt.Errorf("document ownership changed before publication")
			}
			var ext taskExt
			_ = json.Unmarshal(baseTask.Ext, &ext)
			ext.MarketSubmission = "submitted"
			ext.MarketPreviousTaskID = ""
			ext.TaskState = string(TaskStateRunning)
			ext.ErrorMessage = ""
			ext.DisplayName = displayName
			ext.DataSourceType = "LOCAL_FILE"
			updatesTask := map[string]any{"lazyllm_task_id": newLazyllmTask, "display_name": displayName, "ext": mustJSON(ext), "updated_at": now}
			updatedTask := tx.Model(&orm.Task{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", baseTask.ID, datasetID).Updates(updatesTask)
			if updatedTask.Error != nil {
				return updatedTask.Error
			}
			if updatedTask.RowsAffected != 1 {
				return fmt.Errorf("task ownership changed before publication")
			}
			if ext.IndexRequested {
				if newLazyllmTask == "" {
					return errTextIndexReceiptMissing
				}
				if err := markTextIndexQueued(tx, baseTask, ext.ProcessingRevision, ext.IndexGeneration, now); err != nil {
					return err
				}
			}
			if OnAcademicDocumentSubmitted != nil {
				baseDoc.DisplayName = displayName
				if err := OnAcademicDocumentSubmitted(tx, baseDoc); err != nil {
					return err
				}
			}
			created = append(created, orm.Task{ID: baseTask.ID, LazyllmTaskID: newLazyllmTask, DocID: baseTask.DocID, KbID: baseTask.KbID, AlgoID: baseTask.AlgoID, DatasetID: datasetID, TaskType: baseTask.TaskType, DocumentPID: baseTask.DocumentPID, TargetPID: baseTask.TargetPID, TargetDatasetID: baseTask.TargetDatasetID, DisplayName: displayName, Ext: mustJSON(ext), BaseModel: orm.BaseModel{CreateUserID: baseTask.CreateUserID, CreateUserName: baseTask.CreateUserName, CreatedAt: baseTask.CreatedAt, UpdatedAt: now}})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func matchAddResultsPrecisely(baseTasks []orm.Task, baseDocs []orm.Document, baseDocExts []documentExt, results []addResultItem) ([]addResultItem, error) {
	if len(results) == 0 {
		results = make([]addResultItem, 0, len(baseTasks))
		for i := range baseTasks {
			results = append(results, addResultItem{
				TaskID:         baseTasks[i].LazyllmTaskID,
				CoreTaskID:     baseTasks[i].ID,
				DocID:          baseDocs[i].LazyllmDocID,
				CoreDocumentID: baseDocs[i].ID,
				FilePath:       parsePathForAdd(baseDocExts[i]),
				DisplayName:    baseDocs[i].DisplayName,
			})
		}
	}
	byCoreTaskID := make(map[string]addResultItem, len(results))
	byCoreDocumentID := make(map[string]addResultItem, len(results))
	byDocID := make(map[string]addResultItem, len(results))
	byFilePath := make(map[string]addResultItem, len(results))
	used := make(map[int]bool, len(results))
	for i, result := range results {
		if v := strings.TrimSpace(result.CoreTaskID); v != "" {
			byCoreTaskID[v] = result
		}
		if v := strings.TrimSpace(result.CoreDocumentID); v != "" {
			byCoreDocumentID[v] = result
		}
		if v := strings.TrimSpace(result.DocID); v != "" {
			byDocID[v] = result
		}
		if v := strings.TrimSpace(result.FilePath); v != "" {
			byFilePath[v] = result
		}
		_ = i
	}
	matched := make([]addResultItem, 0, len(baseTasks))
	for i := range baseTasks {
		if result, ok := byCoreTaskID[strings.TrimSpace(baseTasks[i].ID)]; ok {
			matched = append(matched, result)
			markMatchedIndex(results, used, result)
			continue
		}
		if result, ok := byCoreDocumentID[strings.TrimSpace(baseDocs[i].ID)]; ok {
			matched = append(matched, result)
			markMatchedIndex(results, used, result)
			continue
		}
		if ld := strings.TrimSpace(baseDocs[i].LazyllmDocID); ld != "" {
			if result, ok := byDocID[ld]; ok {
				matched = append(matched, result)
				markMatchedIndex(results, used, result)
				continue
			}
		}
		parseP := strings.TrimSpace(parsePathForAdd(baseDocExts[i]))
		srcP := strings.TrimSpace(baseDocExts[i].StoredPath)
		if result, ok := byFilePath[parseP]; ok {
			matched = append(matched, result)
			markMatchedIndex(results, used, result)
			continue
		}
		if result, ok := byFilePath[srcP]; ok {
			matched = append(matched, result)
			markMatchedIndex(results, used, result)
			continue
		}
		fallbackIdx := firstUnusedResultIndex(results, used)
		if fallbackIdx < 0 {
			return nil, fmt.Errorf("external add result cannot be matched precisely")
		}
		used[fallbackIdx] = true
		matched = append(matched, results[fallbackIdx])
	}
	return matched, nil
}

func markMatchedIndex(results []addResultItem, used map[int]bool, target addResultItem) {
	for i, result := range results {
		if used[i] {
			continue
		}
		if strings.TrimSpace(result.CoreTaskID) != "" && strings.TrimSpace(result.CoreTaskID) == strings.TrimSpace(target.CoreTaskID) {
			used[i] = true
			return
		}
		if strings.TrimSpace(result.DocID) != "" && strings.TrimSpace(result.DocID) == strings.TrimSpace(target.DocID) {
			used[i] = true
			return
		}
		if strings.TrimSpace(result.CoreDocumentID) != "" && strings.TrimSpace(result.CoreDocumentID) == strings.TrimSpace(target.CoreDocumentID) {
			used[i] = true
			return
		}
		if strings.TrimSpace(result.FilePath) != "" && strings.TrimSpace(result.FilePath) == strings.TrimSpace(target.FilePath) {
			used[i] = true
			return
		}
	}
}

func firstUnusedResultIndex(results []addResultItem, used map[int]bool) int {
	for i := range results {
		if !used[i] {
			return i
		}
	}
	return -1
}

func createUploadedTaskAndDocument(r *http.Request, ds *orm.Dataset, datasetID, userID, userName string, now time.Time, fh *multipart.FileHeader, relativePath, documentPID string, tags []string) (orm.Task, orm.Document, documentExt, error) {
	uploaded, _, err := createUploadedFileRecord(r, ds, datasetID, userID, userName, now, fh, relativePath, documentPID, tags)
	if err != nil {
		return orm.Task{}, orm.Document{}, documentExt{}, err
	}
	caller := datasetCatalogCallerFromRequest(r)
	caller.UserID, caller.UserName = userID, userName
	bound, err := bindPageOriginal(r.Context(), caller, ImportOriginalRequest{FileRef: uploaded.UploadFileID, DatasetID: datasetID, ParentID: documentPID, Tags: tags, RelativePath: relativePath})
	if err != nil {
		return orm.Task{}, orm.Document{}, documentExt{}, err
	}
	var ext documentExt
	_ = json.Unmarshal(bound.Document.Ext, &ext)
	recalcAffectedFolderStats(r.Context(), datasetID, documentPID)
	return bound.Task, bound.Document, ext, nil
}

func createUploadedFileRecord(r *http.Request, ds *orm.Dataset, datasetID, userID, userName string, now time.Time, fh *multipart.FileHeader, relativePath, documentPID string, tags []string) (orm.UploadedFile, uploadedFileExt, error) {
	file, err := fh.Open()
	if err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("open upload file failed")
	}
	defer file.Close()
	uploadFileID := newUploadID()
	storedName := storedFileName(fh.Filename, uploadFileID)
	finalDir := buildDatasetDocFileDir(ds.TenantID, datasetID, relativePath, uploadFileID)
	if err := os.MkdirAll(finalDir, 0o755); err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("create final dir failed")
	}
	finalPath := filepath.Join(finalDir, storedName)
	out, err := os.Create(finalPath)
	if err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("create upload target failed")
	}
	size, contentHash, err := copyWithSHA256(out, io.LimitReader(file, OriginalFileMaxBytes+1))
	if size > OriginalFileMaxBytes {
		_ = out.Close()
		_ = os.RemoveAll(finalDir)
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("upload size limit exceeded")
	}
	_ = out.Close()
	if err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("save upload file failed")
	}
	size, err = normalizeUploadedTextFileInPlace(finalPath, fh.Filename, size)
	if err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("normalize upload text encoding failed: %w", err)
	}
	normalized, err := os.Open(finalPath)
	if err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, err
	}
	_, contentHash, err = copyWithSHA256(io.Discard, normalized)
	_ = normalized.Close()
	if err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, err
	}
	ext := uploadedFileExt{StoredPath: finalPath, StoredName: storedName, OriginalFilename: fh.Filename, FileSize: size, ContentType: fh.Header.Get("Content-Type"), RelativePath: relativePath, DocumentPID: documentPID, DocumentTags: tags}
	row := orm.UploadedFile{UploadFileID: uploadFileID, ContentHash: contentHash, DatasetID: datasetID, TenantID: ds.TenantID, TaskID: "", DocumentID: "", Status: UploadedFileStateUploaded, Ext: mustJSON(ext), BaseModel: orm.BaseModel{CreateUserID: userID, CreateUserName: userName, CreatedAt: now, UpdatedAt: now}}
	if err := store.DB().WithContext(r.Context()).Create(&row).Error; err != nil {
		return orm.UploadedFile{}, uploadedFileExt{}, fmt.Errorf("create uploaded file failed")
	}
	return row, ext, nil
}

func copyWithSHA256(dst io.Writer, src io.Reader) (int64, string, error) {
	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, hasher), src)
	if err != nil {
		return size, "", err
	}
	return size, hex.EncodeToString(hasher.Sum(nil)), nil
}

func createTaskFromContentHash(r *http.Request, ds *orm.Dataset, datasetID, userID, userName string, item CreateTaskItem, tType string) ([]orm.Task, error) {
	hashes, err := normalizeFileHashes([]string{item.ContentHash})
	if err != nil || len(hashes) != 1 {
		return nil, fmt.Errorf("invalid content_hash")
	}
	available, err := findAvailableUploadedFilesByHash(r.Context(), userID, hashes)
	if err != nil {
		return nil, fmt.Errorf("query reusable file failed")
	}
	source, ok := available[hashes[0]]
	if !ok {
		return nil, fmt.Errorf("reusable file not found")
	}

	var sourceExt uploadedFileExt
	if err := json.Unmarshal(source.Ext, &sourceExt); err != nil {
		return nil, fmt.Errorf("reusable file metadata is invalid")
	}
	sourcePath := strings.TrimSpace(sourceExt.StoredPath)
	info, err := os.Lstat(sourcePath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("reusable file is not available")
	}

	displayName := firstNonEmpty(strings.TrimSpace(item.Task.DisplayName), strings.TrimSpace(sourceExt.OriginalFilename), filepath.Base(sourcePath))
	uploadFileID := newUploadID()
	relativePath := strings.TrimSpace(item.Task.RelativePath)
	finalDir := buildDatasetDocFileDir(ds.TenantID, datasetID, relativePath, uploadFileID)
	if err := os.MkdirAll(finalDir, 0o755); err != nil {
		return nil, fmt.Errorf("create reusable file dir failed")
	}
	storedName := storedFileName(displayName, uploadFileID)
	finalPath := filepath.Join(finalDir, storedName)
	if err := os.Link(sourcePath, finalPath); err != nil {
		_ = os.RemoveAll(finalDir)
		return nil, fmt.Errorf("link reusable file failed: %w", err)
	}

	now := time.Now().UTC()
	tags := append([]string(nil), item.Task.DocumentTags...)
	contentType := sourceExt.ContentType
	if format := imageFormatByExtension[strings.ToLower(filepath.Ext(displayName))]; format != "" {
		// A previous, rejected upload may have supplied a MIME type inferred from
		// its wrong suffix. Reuse only the bytes. Binding still decodes the image
		// and checks the actual format against the new filename.
		contentType = "image/" + format
	}
	ext := uploadedFileExt{
		StoredPath:       finalPath,
		StoredName:       storedName,
		OriginalFilename: displayName,
		FileSize:         info.Size(),
		ContentType:      contentType,
		RelativePath:     relativePath,
		DocumentPID:      strings.TrimSpace(item.Task.DocumentPID),
		DocumentTags:     tags,
	}
	row := orm.UploadedFile{
		UploadFileID: uploadFileID,
		ContentHash:  hashes[0],
		DatasetID:    datasetID,
		TenantID:     ds.TenantID,
		Status:       UploadedFileStateUploaded,
		Ext:          mustJSON(ext),
		BaseModel: orm.BaseModel{
			CreateUserID:   userID,
			CreateUserName: userName,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}
	if err := store.DB().WithContext(r.Context()).Create(&row).Error; err != nil {
		_ = os.RemoveAll(finalDir)
		return nil, fmt.Errorf("create reusable upload record failed")
	}

	next := item
	next.ContentHash = ""
	next.UploadFileID = uploadFileID
	return createTaskFromUploadedFile(r, datasetID, userID, userName, next, tType)
}

func createTaskFromUploadedFile(r *http.Request, datasetID, userID, userName string, item CreateTaskItem, tType string) ([]orm.Task, error) {
	if scope, ok := r.Context().Value(paperUploadKey{}).(paperUploadScope); ok {
		if task, err := existingPaperUpload(store.DB().WithContext(r.Context()), scope); err == nil {
			return []orm.Task{task}, nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	uploadFileID := strings.TrimSpace(item.UploadFileID)
	if uploadFileID == "" {
		return nil, fmt.Errorf("upload_file_id is required")
	}
	taskID := strings.TrimSpace(item.TaskID)
	if taskID == "" {
		taskID = newTaskID()
	}
	var uploaded0 orm.UploadedFile
	if err := store.DB().WithContext(r.Context()).Where("upload_file_id = ? AND deleted_at IS NULL", uploadFileID).Take(&uploaded0).Error; err != nil {
		return nil, fmt.Errorf("upload file not found")
	}
	if strings.TrimSpace(uploaded0.DatasetID) != "" && strings.TrimSpace(uploaded0.DatasetID) != datasetID {
		return nil, fmt.Errorf("upload file does not belong to current dataset")
	}
	if strings.TrimSpace(uploaded0.CreateUserID) != userID {
		return nil, fmt.Errorf("upload file does not belong to current user")
	}
	if strings.TrimSpace(uploaded0.Status) != UploadedFileStateUploaded {
		return nil, fmt.Errorf("upload file is not available for binding")
	}
	var upExt uploadedFileExt
	_ = json.Unmarshal(uploaded0.Ext, &upExt)

	documentPID := firstNonEmpty(strings.TrimSpace(item.Task.DocumentPID), strings.TrimSpace(upExt.DocumentPID))
	relativePath := firstNonEmpty(strings.TrimSpace(item.Task.RelativePath), strings.TrimSpace(upExt.RelativePath))
	if relativePath != "" && documentPID == "" {
		documentPID = createTopLevelFolder(r.Context(), datasetID, userID, userName, relativePath)
	}

	if strings.ToLower(filepath.Ext(upExt.OriginalFilename)) == ".zip" {
		if documentPID == "" {
			zipFolderName := strings.TrimSuffix(upExt.OriginalFilename, filepath.Ext(upExt.OriginalFilename))
			zipFolderName = strings.TrimSpace(zipFolderName)
			if zipFolderName == "" {
				zipFolderName = "zip-upload"
			}
			virtualRelPath := zipFolderName + "/__placeholder__"
			documentPID = createTopLevelFolder(r.Context(), datasetID, userID, userName, virtualRelPath)
		}
		return createTasksFromZipUpload(r, datasetID, userID, userName, uploadFileID, upExt, documentPID, item.Task.DocumentTags)
	}

	documentID := strings.TrimSpace(item.Task.DocumentID)
	if documentID == "" {
		if len(item.Task.DocumentIDs) == 1 {
			documentID = strings.TrimSpace(item.Task.DocumentIDs[0])
		} else {
			documentID = newDocID()
		}
	}
	displayName := strings.TrimSpace(item.Task.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(upExt.OriginalFilename)
	}
	if displayName == "" {
		displayName = documentID
	}
	tags := item.Task.DocumentTags
	if len(tags) == 0 {
		tags = append([]string(nil), upExt.DocumentTags...)
	}
	caller := datasetCatalogCallerFromRequest(r)
	caller.UserID, caller.UserName = userID, userName
	conflictPolicy := ""
	if _, isPaperUpload := r.Context().Value(paperUploadKey{}).(paperUploadScope); isPaperUpload {
		// A removed paper may still retain an original with this filename. Keep
		// that original intact and give the newly imported PDF its own name.
		conflictPolicy = "rename"
	}
	bound, err := bindPageOriginal(r.Context(), caller, ImportOriginalRequest{FileRef: uploadFileID, DatasetID: datasetID, ParentID: documentPID, DisplayName: displayName, Tags: tags, DocumentID: documentID, TaskID: taskID, RelativePath: relativePath, DataSourceType: item.Task.DataSourceType, ConflictPolicy: conflictPolicy})
	if err != nil {
		if scope, ok := r.Context().Value(paperUploadKey{}).(paperUploadScope); ok {
			if task, replayErr := existingPaperUpload(store.DB().WithContext(r.Context()), scope); replayErr == nil {
				return []orm.Task{task}, nil
			}
		}
		return nil, err
	}
	recalcAffectedFolderStats(r.Context(), datasetID, documentPID)
	return []orm.Task{bound.Task}, nil
}

func createTasksFromZipUpload(r *http.Request, datasetID, userID, userName, uploadFileID string, upExt uploadedFileExt, documentPID string, tags []string) ([]orm.Task, error) {
	log.Printf("[zip] createTasksFromZipUpload start uploadFileID=%s storedPath=%s documentPID=%s", uploadFileID, upExt.StoredPath, documentPID)
	zipBytes, err := os.ReadFile(upExt.StoredPath)
	if err != nil {
		return nil, fmt.Errorf("read zip file failed: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("parse zip file failed: %w", err)
	}

	type zipEntry struct {
		f    *zip.File
		name string
	}
	var entries []zipEntry
	var totalUncompressed uint64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.Trim(filepath.ToSlash(f.Name), "/")
		if name == "" {
			continue
		}
		// skip macOS metadata: __MACOSX/ prefix or ._* resource fork files
		if strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		base := filepath.Base(name)
		if strings.HasPrefix(base, "._") {
			continue
		}
		totalUncompressed += f.UncompressedSize64
		if f.UncompressedSize64 > uint64(OriginalFileMaxBytes) || totalUncompressed > uint64(OriginalBatchMaxBytes) {
			return nil, fmt.Errorf("ZIP upload size limit exceeded")
		}
		entries = append(entries, zipEntry{f: f, name: name})
	}
	log.Printf("[zip] collected %d file entries from zip (after filtering macOS metadata)", len(entries))

	// test/a.pdf, test/b.pdf  → topDir="test"
	// a.pdf, b.pdf            → topDir=""
	// test/a.pdf, other/b.pdf → topDir=""
	topDir := ""
	for i, e := range entries {
		parts := strings.SplitN(e.name, "/", 2)
		if len(parts) < 2 {
			topDir = ""
			break
		}
		if i == 0 {
			topDir = parts[0]
		} else if parts[0] != topDir {
			topDir = ""
			break
		}
	}
	log.Printf("[zip] topDir detected: %q", topDir)

	now := time.Now().UTC()
	tasks := make([]orm.Task, 0)
	var memberErrors []error
	allowPartial, _ := r.Context().Value(partialTaskCreationKey{}).(bool)
	defer func() {
		if len(tasks) > 0 {
			recalcAffectedFolderStats(r.Context(), datasetID, documentPID)
		}
	}()

	for _, e := range entries {
		name := e.name
		// strip common top-level directory
		if topDir != "" {
			name = strings.TrimPrefix(name, topDir+"/")
		}
		// only keep first-level files: no "/" in path (direct children, ignore subdirectory files)
		if strings.Contains(name, "/") || name == "" {
			log.Printf("[zip] skip entry %q (after strip: %q)", e.name, name)
			continue
		}
		filename := name
		log.Printf("[zip] processing entry %q -> filename=%q", e.name, filename)

		rc, err := e.f.Open()
		if err != nil {
			memberErrors = append(memberErrors, fmt.Errorf("%s: %w", filename, err))
			if !allowPartial {
				return tasks, memberErrors[len(memberErrors)-1]
			}
			continue
		}

		if len(tags) == 0 {
			tags = append([]string(nil), upExt.DocumentTags...)
		}
		caller := datasetCatalogCallerFromRequest(r)
		caller.UserID, caller.UserName = userID, userName
		originals, err := NewOriginalService(OriginalServiceDeps{DB: store.DB()})
		if err != nil {
			_ = rc.Close()
			return tasks, err
		}
		ref, err := originals.AcquireOriginal(r.Context(), caller, AcquireOriginalRequest{Filename: filename, Reader: rc})
		_ = rc.Close()
		if err != nil {
			memberErrors = append(memberErrors, fmt.Errorf("%s: %w", filename, err))
			if !allowPartial {
				return tasks, memberErrors[len(memberErrors)-1]
			}
			continue
		}
		bound, err := bindPageOriginal(r.Context(), caller, ImportOriginalRequest{FileRef: ref.FileRef, DatasetID: datasetID, ParentID: documentPID, Tags: tags})
		if err != nil {
			memberErrors = append(memberErrors, fmt.Errorf("%s: %w", filename, err))
			if !allowPartial {
				return tasks, memberErrors[len(memberErrors)-1]
			}
			continue
		}
		tasks = append(tasks, bound.Task)
	}

	// mark original zip uploaded_file as BOUND
	if len(tasks) > 0 || len(memberErrors) == 0 {
		store.DB().WithContext(r.Context()).Model(&orm.UploadedFile{}).
			Where("upload_file_id = ? AND deleted_at IS NULL", uploadFileID).
			Updates(map[string]any{"status": UploadedFileStateBound, "updated_at": now})
	}

	log.Printf("[zip] createTasksFromZipUpload done, created %d tasks", len(tasks))
	return tasks, errors.Join(memberErrors...)
}

func createTaskFromExistingDocument(r *http.Request, datasetID, userID, userName string, item CreateTaskItem, tType string) (orm.Task, error) {
	taskID := strings.TrimSpace(item.TaskID)
	if taskID == "" {
		taskID = newTaskID()
	}
	documentID := strings.TrimSpace(item.Task.DocumentID)
	if documentID == "" && len(item.Task.DocumentIDs) == 1 {
		documentID = strings.TrimSpace(item.Task.DocumentIDs[0])
	}
	if documentID == "" {
		return orm.Task{}, fmt.Errorf("document_id is required")
	}

	var baseDoc orm.Document
	if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", documentID, datasetID).Take(&baseDoc).Error; err != nil {
		return orm.Task{}, fmt.Errorf("document not found")
	}
	if TaskType(tType) == TaskTypeReparse && isFolderLikeDocument(baseDoc) {
		return orm.Task{}, fmt.Errorf("folder document cannot be reparsed")
	}
	if TaskType(tType) == TaskTypeParse || TaskType(tType) == TaskTypeParseUploaded {
		if isFolderLikeDocument(baseDoc) || strings.TrimSpace(baseDoc.LazyllmDocID) != "" {
			return orm.Task{}, fmt.Errorf("only retained files can be ingested; use reparse for registered documents")
		}
		var ds orm.Dataset
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND deleted_at IS NULL", datasetID).Take(&ds).Error; err != nil {
			return orm.Task{}, err
		}
		if effectiveProcessingLevel(ds.ProcessingLevel) == ProcessingLevelStored {
			return orm.Task{}, fmt.Errorf("select a processing level before ingesting retained files")
		}
	}
	if TaskType(tType) == TaskTypeCopy || TaskType(tType) == TaskTypeMove {
		if err := validateTransferTarget(r.Context(), strings.TrimSpace(item.Task.TargetDatasetID), strings.TrimSpace(item.Task.TargetPID)); err != nil {
			return orm.Task{}, err
		}
	}

	taskRow := existingDocumentTask(baseDoc, datasetID, datasetKbIDByID(datasetID), datasetAlgoIDByID(datasetID), userID, userName, taskID, item, tType)
	now := taskRow.CreatedAt

	if err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&taskRow).Error; err != nil {
			return err
		}
		if TaskType(tType) == TaskTypeReparse {
			if err := tx.Model(&orm.Document{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", baseDoc.ID, datasetID).Update("updated_at", now).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return orm.Task{}, fmt.Errorf("create task failed")
	}
	return taskRow, nil
}

func startReparseTasksInternal(r *http.Request, datasetID string, taskIDs []string) ([]StartTaskResult, error) {
	return startReparseTasksInternalAtLevel(r, datasetID, taskIDs, "")
}

func startReparseTasksInternalAtLevel(r *http.Request, datasetID string, taskIDs []string, requestedLevel string) ([]StartTaskResult, error) {
	if err := checkPaperChatPreparation(r.Context(), store.UserID(r), datasetID); err != nil {
		return nil, err
	}
	kbID := datasetKbIDByID(datasetID)
	var dataset orm.Dataset
	if err := store.DB().WithContext(r.Context()).Where("id = ? AND deleted_at IS NULL", datasetID).Take(&dataset).Error; err != nil {
		return nil, fmt.Errorf("dataset not found")
	}
	processingLevel := effectiveProcessingLevel(dataset.ProcessingLevel)
	if requestedLevel != "" {
		processingLevel = requestedLevel
	}
	results := make([]StartTaskResult, 0, len(taskIDs))
	userID := common.UserID(r)
	applog.Logger.Info().
		Str("handler", "StartReparseTask").
		Str("dataset_id", datasetID).
		Str("kb_id", kbID).
		Int("task_count", len(taskIDs)).
		Strs("task_ids", taskIDs).
		Msg("starting reparse tasks")
	llmConfig, err := loadParsingLLMConfig(r.Context(), store.DB(), userID, processingLevel)
	if errors.Is(err, errEmbeddingStateChanged) {
		return nil, err
	}
	if validationErr := validateParsingLLMConfig(r.Context(), store.DB(), userID, processingLevel, llmConfig, err); validationErr != nil {
		return nil, validationErr
	}
	if err != nil {
		log.Printf("[startReparseTasksInternal] failed to load llm_config for user=%s: %v", userID, err)
	}
	llmConfig = normalizeParsingLLMConfig(llmConfig)
	ocrConfig, err := loadIngestionParser(r.Context(), userID)
	if err != nil {
		return nil, err
	}
	docIDs := make([]string, 0, len(taskIDs))
	taskRows := make([]orm.Task, 0, len(taskIDs))
	docRows := make([]orm.Document, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		var taskRow orm.Task
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Take(&taskRow).Error; err != nil {
			applog.Logger.Warn().Str("handler", "StartReparseTask").Str("task_id", taskID).Msg("task not found")
			results = append(results, StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "task not found"})
			continue
		}
		var docRow orm.Document
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.DocID, datasetID).Take(&docRow).Error; err != nil {
			applog.Logger.Warn().Str("handler", "StartReparseTask").Str("task_id", taskID).Str("doc_id", taskRow.DocID).Msg("document not found")
			markTaskStartFailed(r.Context(), datasetID, taskRow, "document not found")
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "document not found"})
			continue
		}
		if isFolderLikeDocument(docRow) {
			applog.Logger.Warn().Str("handler", "StartReparseTask").Str("task_id", taskID).Str("doc_id", docRow.ID).Msg("folder document cannot be reparsed")
			markTaskStartFailed(r.Context(), datasetID, taskRow, "folder document cannot be reparsed")
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "folder document cannot be reparsed"})
			continue
		}
		if !shouldSubmitReparseToLazyLLM(processingLevel) {
			message := "知识库当前为仅储存模式，请先在编辑中提高处理级别，再重解析。"
			markTaskStartFailed(r.Context(), datasetID, taskRow, message)
			results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: message})
			continue
		}
		if strings.TrimSpace(docRow.LazyllmDocID) == "" {
			// A retained file has never been submitted to RAG. Its first
			// reparse is an add, not a rebuild of a nonexistent remote doc.
			items, err := startParseTasksInternalAtLevel(r, datasetID, []string{taskID}, processingLevel)
			results = append(results, items...)
			if err != nil && len(items) == 0 {
				markTaskStartFailed(r.Context(), datasetID, taskRow, err.Error())
				results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, Status: "FAILED", SubmitStatus: "FAILED", Message: err.Error()})
			}
			continue
		}
		var ext taskExt
		_ = json.Unmarshal(taskRow.Ext, &ext)
		if ext.IndexRequested {
			ext.IndexGeneration = llmConfig["_embedding_generation"].(int64)
			taskRow.Ext = mustJSON(ext)
		}
		docIDs = append(docIDs, strings.TrimSpace(docRow.LazyllmDocID))
		taskRows = append(taskRows, taskRow)
		docRows = append(docRows, docRow)
	}
	if !shouldSubmitReparseToLazyLLM(processingLevel) {
		return results, nil
	}
	if len(taskRows) == 0 {
		return results, fmt.Errorf("no valid tasks to start")
	}
	// Collect ng_names from the first task that has ReparseGroups set.
	// All tasks in a single reparse batch share the same reparse_groups selection.
	var ngNames []string
	reparseMode := "rebuild"
	for _, taskRow := range taskRows {
		var ext taskExt
		_ = json.Unmarshal(taskRow.Ext, &ext)
		if len(ngNames) == 0 && len(ext.ReparseGroups) > 0 {
			ngNames = ext.ReparseGroups
		}
		if mode := strings.TrimSpace(ext.ReparseMode); mode != "" {
			reparseMode = mode
		}
		if len(ngNames) > 0 {
			break
		}
	}
	// Pass reparse_mode through as the strategy string; only
	// "slice_and_embed" is renamed to "reembed" for the algorithm.
	strategy, err := resolveReparseStrategy(processingLevel, reparseMode)
	if err != nil {
		return results, err
	}
	applog.Logger.Info().
		Str("handler", "StartReparseTask").
		Str("dataset_id", datasetID).
		Str("kb_id", kbID).
		Int("doc_count", len(docIDs)).
		Strs("doc_ids", docIDs).
		Strs("ng_names", ngNames).
		Str("reparse_mode", reparseMode).
		Str("strategy", strategy).
		Msg("submitting reparse batch to doc service")
	var ordinaryTasks []orm.Task
	for _, task := range taskRows {
		var ext taskExt
		_ = json.Unmarshal(task.Ext, &ext)
		if !ext.IndexRequested {
			ordinaryTasks = append(ordinaryTasks, task)
		}
	}
	if strategy == "rebuild" && len(ordinaryTasks) > 0 {
		if err := markSourceRebuildPending(r.Context(), store.DB(), datasetID, ordinaryTasks); err != nil {
			return results, err
		}
	}
	for _, task := range ordinaryTasks {
		bindNativeIndexTask(r.Context(), datasetID, task.DocID, task.ID, processingLevel, llmConfig["_embedding_generation"].(int64))
	}
	lazyllmTaskIDs, err := callExternalReparseDocs(r, reparseRequest{DocIDs: docIDs, KbID: kbID, NgNames: ngNames, Strategy: strategy, IdempotencyKey: parseSubmissionKey(datasetID, taskRows), ModelConfig: llmConfig, OCRConfig: ocrConfig, ProcessingLevel: processingLevel})
	if err != nil {
		errMsg := parseSubmissionMessage(err)
		applog.Logger.Error().
			Str("handler", "StartReparseTask").
			Str("dataset_id", datasetID).
			Strs("ng_names", ngNames).
			Msg("reparse batch submission failed")
		for i, taskRow := range taskRows {
			markTaskStartFailed(r.Context(), datasetID, taskRow, errMsg)
			results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: docRows[i].ID, DisplayName: docRows[i].DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: errMsg})
		}
		return results, err
	}
	now := time.Now().UTC()
	for i, taskRow := range taskRows {
		lazyllmTaskID := ""
		if i < len(lazyllmTaskIDs) {
			lazyllmTaskID = strings.TrimSpace(lazyllmTaskIDs[i])
		}
		var ext taskExt
		_ = json.Unmarshal(taskRow.Ext, &ext)
		if len(lazyllmTaskIDs) != len(taskRows) || lazyllmTaskID == "" {
			message := missingParseReceiptMessage
			if ext.IndexRequested {
				message = errTextIndexReceiptMissing.Error()
			} else {
				markTaskStartFailed(r.Context(), datasetID, taskRow, message)
			}
			results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: docRows[i].ID, DisplayName: docRows[i].DisplayName,
				Status: "FAILED", SubmitStatus: "REJECTED", Message: message})
			continue
		}
		publishErr := publishReparseSubmission(r.Context(), store.DB(), dataset, taskRow, docRows[i], processingLevel, lazyllmTaskID, now)
		if publishErr != nil {
			results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: docRows[i].ID, DisplayName: docRows[i].DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: publishErr.Error()})
			continue
		}
		results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: docRows[i].ID, DisplayName: docRows[i].DisplayName, Status: "STARTED", SubmitStatus: "SUBMITTED"})
	}
	applog.Logger.Info().
		Str("handler", "StartReparseTask").
		Str("dataset_id", datasetID).
		Int("started_count", len(taskRows)).
		Strs("ng_names", ngNames).
		Msg("reparse tasks submitted")
	return results, nil
}

func publishReparseSubmission(ctx context.Context, db *gorm.DB, dataset orm.Dataset, taskRow orm.Task,
	document orm.Document, processingLevel, lazyllmTaskID string, now time.Time) error {
	var ext taskExt
	_ = json.Unmarshal(taskRow.Ext, &ext)
	ext.TaskState = string(TaskStateRunning)
	ext.ProcessingRevision = dataset.ProcessingRevision
	ext.ErrorMessage = ""
	ext.ProcessingLevel = processingLevel
	updates := map[string]any{"ext": mustJSON(ext), "updated_at": now}
	if lazyllmTaskID != "" {
		updates["lazyllm_task_id"] = lazyllmTaskID
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := validateTaskPublication(tx, dataset.ID, taskRow, document); err != nil {
			return err
		}
		if err := tx.Model(&orm.Task{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.ID, dataset.ID).Updates(updates).Error; err != nil {
			return err
		}
		if ext.IndexRequested {
			if err := markTextIndexQueued(tx, taskRow, ext.ProcessingRevision, ext.IndexGeneration, now); err != nil {
				return err
			}
		}
		return tx.Model(&orm.Document{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", document.ID, dataset.ID).Update("updated_at", now).Error
	})
}

func shouldSubmitReparseToLazyLLM(processingLevel string) bool {
	return effectiveProcessingLevel(processingLevel) != ProcessingLevelStored
}

func resolveReparseStrategy(processingLevel, reparseMode string) (string, error) {
	level := effectiveProcessingLevel(processingLevel)
	mode := strings.TrimSpace(reparseMode)
	if mode == "" {
		mode = "slice_missing"
	}
	if mode == "slice_and_embed" {
		if level != ProcessingLevelIndexed {
			return "", fmt.Errorf("vector rebuild requires indexed processing level")
		}
		return "reembed", nil
	}
	if level == ProcessingLevelStored || level == ProcessingLevelParsed {
		return "rebuild", nil
	}
	return mode, nil
}

func validateParsingLLMConfig(ctx context.Context, db *gorm.DB, userID, processingLevel string, cfg map[string]any, loadErr error) error {
	if effectiveProcessingLevel(processingLevel) != ProcessingLevelIndexed {
		return nil
	}
	if loadErr != nil {
		return fmt.Errorf("cannot load model configuration for indexed processing: %w", loadErr)
	}
	role, ok := cfg["embed_main"].(map[string]any)
	source, sourceOK := role["source"].(string)
	model, modelOK := role["model"].(string)
	if ok && sourceOK && modelOK && strings.TrimSpace(source) != "" && strings.TrimSpace(model) != "" {
		return nil
	}
	// Static deployments have a built-in embedding role and no database choice.
	// Once a global choice or state exists, an absent runtime config is a hard
	// failure; a static fallback could encode vectors with a different model.
	_, present, err := modelprovider.ResolveGlobalEmbeddingChoice(ctx, db)
	if err != nil {
		return fmt.Errorf("cannot resolve global embedding model: %w", err)
	}
	if !present {
		ready, err := modelprovider.IsModelReady(ctx, db, userID, "embed_main")
		if err != nil {
			return fmt.Errorf("cannot check embedding model for indexed processing: %w", err)
		}
		if ready {
			return nil
		}
	}
	return fmt.Errorf("text embedding model is required for indexed processing")
}

func normalizeParsingLLMConfig(cfg map[string]any) map[string]any {
	if len(cfg) == 0 {
		return cfg
	}
	out := make(map[string]any, len(cfg)+4)
	for k, v := range cfg {
		out[k] = v
	}

	type roleAlias struct {
		from      string
		to        string
		modelType string
	}
	aliases := []roleAlias{
		{from: "stt", to: "speech_to_text", modelType: "stt"},
		{from: "text2image", to: "image_generator", modelType: "text2image"},
		{from: "image_editing", to: "image_editor", modelType: "image_editing"},
		{from: "text2video", to: "video_generator", modelType: "text2video"},
	}
	for _, alias := range aliases {
		value, exists := out[alias.to]
		if !exists {
			value, exists = out[alias.from]
		}
		if !exists {
			continue
		}
		roleConfig, ok := value.(map[string]any)
		if !ok {
			out[alias.to] = value
			continue
		}
		normalized := make(map[string]any, len(roleConfig)+1)
		for key, field := range roleConfig {
			normalized[key] = field
		}
		modelType, _ := normalized["type"].(string)
		if strings.TrimSpace(modelType) == "" {
			normalized["type"] = alias.modelType
		}
		out[alias.to] = normalized
	}
	return out
}

func validateTransferTarget(ctx context.Context, targetDatasetID, targetPID string) error {
	targetDatasetID = strings.TrimSpace(targetDatasetID)
	targetPID = strings.TrimSpace(targetPID)
	if targetDatasetID == "" {
		return fmt.Errorf("target_dataset_id is required")
	}
	if targetPID == "" {
		return nil
	}
	var targetDoc orm.Document
	if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", targetPID, targetDatasetID).Take(&targetDoc).Error; err != nil {
		return fmt.Errorf("target folder not found")
	}
	if !isFolderLikeDocument(targetDoc) {
		return fmt.Errorf("target_pid must be a folder")
	}
	return nil
}

func startCopyTasksInternal(r *http.Request, datasetID string, taskIDs []string) ([]StartTaskResult, error) {
	return startTransferTasksInternal(r, datasetID, taskIDs, "copy")
}

func startMoveTasksInternal(r *http.Request, datasetID string, taskIDs []string) ([]StartTaskResult, error) {
	return startResourceMoveTasks(r, datasetID, taskIDs)
}

func startTransferTasksInternal(r *http.Request, datasetID string, taskIDs []string, mode string) ([]StartTaskResult, error) {
	results := make([]StartTaskResult, 0, len(taskIDs))
	var movedParents []string
	defer func() {
		if len(movedParents) > 0 {
			recalcAffectedFolderStats(r.Context(), datasetID, movedParents...)
		}
	}()
	validTaskRows := make([]orm.Task, 0, len(taskIDs))
	validDocRows := make([]orm.Document, 0, len(taskIDs))
	preparedExts := make([]taskExt, 0, len(taskIDs))
	transferItemsByTask := make([][]transferItem, 0, len(taskIDs))
	allItems := make([]transferItem, 0, len(taskIDs))

	for _, taskID := range taskIDs {
		var taskRow orm.Task
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskID, datasetID).Take(&taskRow).Error; err != nil {
			results = append(results, StartTaskResult{TaskID: taskID, Status: "FAILED", SubmitStatus: "REJECTED", Message: "task not found"})
			continue
		}
		var docRow orm.Document
		if err := store.DB().WithContext(r.Context()).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.DocID, datasetID).Take(&docRow).Error; err != nil {
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: taskRow.DocID, DisplayName: taskRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "document not found"})
			continue
		}
		targetDatasetID := strings.TrimSpace(taskRow.TargetDatasetID)
		if targetDatasetID == "" {
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: "target_dataset_id is required"})
			continue
		}

		if mode == "move" && targetDatasetID == datasetID {
			if err := validateLocalMoveTarget(r.Context(), datasetID, docRow, strings.TrimSpace(taskRow.TargetPID)); err != nil {
				resolved := common.ResolveAppError(err.Error(), http.StatusBadRequest)
				results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: resolved.Message, Detail: fmt.Sprint(resolved.Detail)})
				continue
			}
			now := time.Now().UTC()
			oldPID := strings.TrimSpace(docRow.PID)
			newPID := strings.TrimSpace(taskRow.TargetPID)
			if err := store.DB().WithContext(r.Context()).Model(&orm.Document{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", docRow.ID, datasetID).Updates(map[string]any{"p_id": newPID, "updated_at": now}).Error; err != nil {
				resolved := common.ResolveAppError(err.Error(), http.StatusInternalServerError)
				results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: resolved.Message, Detail: fmt.Sprint(resolved.Detail)})
				continue
			}
			var ext taskExt
			_ = json.Unmarshal(taskRow.Ext, &ext)
			ext.TaskState = string(TaskStateSucceeded)
			_ = store.DB().WithContext(r.Context()).Model(&orm.Task{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.ID, datasetID).Updates(map[string]any{"ext": mustJSON(ext), "updated_at": now}).Error
			movedParents = append(movedParents, oldPID, newPID)
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "STARTED", SubmitStatus: "SUBMITTED", Message: "moved locally"})
			continue
		}

		var ext taskExt
		_ = json.Unmarshal(taskRow.Ext, &ext)
		log.Printf("[transfer] start mode=%s task=%s dataset=%s source_doc=%s source_display=%q source_lazy_doc=%q target_dataset=%s target_pid=%s", mode, taskRow.ID, datasetID, docRow.ID, docRow.DisplayName, strings.TrimSpace(docRow.LazyllmDocID), strings.TrimSpace(taskRow.TargetDatasetID), strings.TrimSpace(taskRow.TargetPID))
		bindings, taskItems, err := prepareTransferTargets(r.Context(), taskRow, docRow, mode)
		if err != nil {
			resolved := common.ResolveAppError(err.Error(), http.StatusInternalServerError)
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: resolved.Message, Detail: fmt.Sprint(resolved.Detail)})
			continue
		}
		if len(taskItems) == 0 {
			log.Printf("[transfer] no transferable items mode=%s task=%s source_doc=%s bindings=%d", mode, taskRow.ID, docRow.ID, len(bindings))
			for idx, binding := range bindings {
				log.Printf("[transfer] binding[%d] source_doc=%s target_doc=%s source_lazy_doc=%q display=%q stored_path=%q status=%s error=%q", idx, strings.TrimSpace(binding.SourceDocumentID), strings.TrimSpace(binding.TargetDocumentID), strings.TrimSpace(binding.SourceLazyDocID), strings.TrimSpace(binding.DisplayName), strings.TrimSpace(binding.StoredPath), strings.TrimSpace(binding.Status), strings.TrimSpace(binding.ErrorMessage))
			}
			ext.TransferBindings = bindings
			ext.TaskState = string(TaskStateFailed)
			errMsg := "no transferable file nodes found"
			for _, binding := range bindings {
				if strings.TrimSpace(binding.SourceDocumentID) == strings.TrimSpace(docRow.ID) && strings.TrimSpace(binding.SourceLazyDocID) == "" {
					errMsg = "source lazyllm doc id is empty"
					break
				}
			}
			ext.ErrorMessage = errMsg
			now := time.Now().UTC()
			_ = store.DB().WithContext(r.Context()).Model(&orm.Task{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.ID, datasetID).Updates(map[string]any{"ext": mustJSON(ext), "updated_at": now}).Error
			results = append(results, StartTaskResult{TaskID: taskID, DocumentID: docRow.ID, DisplayName: docRow.DisplayName, Status: "FAILED", SubmitStatus: "REJECTED", Message: errMsg})
			continue
		}
		ext.TransferBindings = bindings
		validTaskRows = append(validTaskRows, taskRow)
		validDocRows = append(validDocRows, docRow)
		preparedExts = append(preparedExts, ext)
		transferItemsByTask = append(transferItemsByTask, taskItems)
		allItems = append(allItems, taskItems...)
	}
	if len(validTaskRows) == 0 {
		if len(results) == 0 {
			return nil, fmt.Errorf("no valid tasks to start")
		}
		return results, nil
	}
	log.Printf("[transfer] submit external mode=%s dataset=%s task_count=%d items_count=%d", mode, datasetID, len(validTaskRows), len(allItems))
	for i, taskRow := range validTaskRows {
		log.Printf("[transfer] submit task[%d]=%s source_doc=%s target_dataset=%s bindings=%d items=%d", i, taskRow.ID, taskRow.DocID, strings.TrimSpace(taskRow.TargetDatasetID), len(preparedExts[i].TransferBindings), len(transferItemsByTask[i]))
	}
	for i, item := range allItems {
		log.Printf("[transfer] submit item[%d] source_lazy_doc=%s target_doc=%s source_kb=%s target_kb=%s mode=%s", i, strings.TrimSpace(item.DocID), strings.TrimSpace(item.TargetDocID), strings.TrimSpace(item.SourceKbID), strings.TrimSpace(item.TargetKbID), strings.TrimSpace(item.Mode))
	}
	if err := callExternalTransferDocs(r, transferRequest{Items: allItems, IdempotencyKey: newTaskID()}); err != nil {
		for i, taskRow := range validTaskRows {
			results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: validDocRows[i].ID, DisplayName: validDocRows[i].DisplayName, Status: "FAILED", SubmitStatus: "FAILED", Message: common.ResolveAppError(err.Error(), http.StatusBadGateway).Message, Detail: fmt.Sprint(common.ResolveAppError(err.Error(), http.StatusBadGateway).Detail)})
		}
		return results, err
	}
	now := time.Now().UTC()
	for i, taskRow := range validTaskRows {
		ext := preparedExts[i]
		bindings, bindErr := bindTransferTargetsFromReadonly(r.Context(), taskRow, ext.TransferBindings)
		if bindErr == nil && len(bindings) > 0 {
			ext.TransferBindings = bindings
		}
		if mode == "move" && strings.TrimSpace(taskRow.TargetDatasetID) != datasetID {
			_ = cleanupMovedSourceTree(r.Context(), datasetID, ext.TransferBindings)
		}
		recalcTransferFolderStats(r.Context(), datasetID, taskRow, validDocRows[i], ext.TransferBindings, mode)
		ext.TaskState = string(TaskStateRunning)
		ext.ErrorMessage = ""
		_ = transferItemsByTask
		_ = store.DB().WithContext(r.Context()).Model(&orm.Task{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.ID, datasetID).Updates(map[string]any{"ext": mustJSON(ext), "updated_at": now}).Error
		results = append(results, StartTaskResult{TaskID: taskRow.ID, DocumentID: validDocRows[i].ID, DisplayName: validDocRows[i].DisplayName, Status: "STARTED", SubmitStatus: "SUBMITTED"})
	}
	return results, nil
}

func validateLocalMoveTarget(ctx context.Context, datasetID string, sourceDoc orm.Document, targetPID string) error {
	targetPID = strings.TrimSpace(targetPID)
	if targetPID == "" {
		return nil
	}
	if sourceDoc.ID == targetPID {
		return fmt.Errorf("target_pid cannot be the same as source document")
	}
	if !isFolderLikeDocument(sourceDoc) {
		return nil
	}
	current := targetPID
	for current != "" {
		if current == sourceDoc.ID {
			return fmt.Errorf("cannot move folder into its descendant")
		}
		var parent orm.Document
		if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", current, datasetID).Take(&parent).Error; err != nil {
			break
		}
		current = strings.TrimSpace(parent.PID)
	}
	return nil
}

func prepareTransferTargets(ctx context.Context, taskRow orm.Task, rootDoc orm.Document, mode string) ([]transferBinding, []transferItem, error) {
	targetDatasetID := strings.TrimSpace(taskRow.TargetDatasetID)
	log.Printf("[transfer] prepare start mode=%s task=%s source_doc=%s source_display=%q source_lazy_doc=%q target_dataset=%s target_pid=%s", mode, taskRow.ID, rootDoc.ID, rootDoc.DisplayName, strings.TrimSpace(rootDoc.LazyllmDocID), targetDatasetID, strings.TrimSpace(taskRow.TargetPID))
	targetPID := strings.TrimSpace(taskRow.TargetPID)
	if targetDatasetID == "" {
		return nil, nil, fmt.Errorf("target_dataset_id is required")
	}
	nodes, err := loadDocumentSubtree(ctx, taskRow.DatasetID, rootDoc.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(nodes) == 0 {
		nodes = []orm.Document{rootDoc}
	}
	log.Printf("[transfer] prepare loaded nodes task=%s count=%d", taskRow.ID, len(nodes))
	now := time.Now().UTC()
	bindings := make([]transferBinding, 0, len(nodes))
	items := make([]transferItem, 0, len(nodes))
	idMap := map[string]string{}
	for _, node := range nodes {
		newID := newDocID()
		idMap[node.ID] = newID
	}
	for _, node := range nodes {
		newID := idMap[node.ID]
		newPID := targetPID
		if node.ID != rootDoc.ID {
			newPID = idMap[node.PID]
		}
		var ext documentExt
		_ = json.Unmarshal(node.Ext, &ext)
		clone := node
		clone.ID = newID
		clone.LazyllmDocID = ""
		clone.DatasetID = targetDatasetID
		clone.DocumentType = resolveDocumentType(node.DocumentType, firstNonEmpty(node.DisplayName, ext.OriginalFilename))
		clone.PID = newPID
		clone.FileID = newID
		clone.CreatedAt = now
		clone.UpdatedAt = now
		clone.DeletedAt = nil
		if err := store.DB().WithContext(ctx).Create(&clone).Error; err != nil {
			return nil, nil, fmt.Errorf("precreate target document failed")
		}
		sourceLazyDocID := strings.TrimSpace(node.LazyllmDocID)
		storedPath := strings.TrimSpace(firstNonEmpty(ext.ParseStoredPath, ext.StoredPath))
		isFolder := isFolderLikeDocument(node)
		log.Printf("[transfer] node task=%s source_doc=%s target_doc=%s display=%q is_folder=%t source_lazy_doc=%q stored_path=%q pid=%s", taskRow.ID, node.ID, newID, strings.TrimSpace(node.DisplayName), isFolder, sourceLazyDocID, storedPath, strings.TrimSpace(node.PID))
		bindings = append(bindings, transferBinding{SourceDocumentID: node.ID, TargetDocumentID: newID, SourceLazyDocID: sourceLazyDocID, DisplayName: strings.TrimSpace(node.DisplayName), StoredPath: storedPath, Mode: mode, Status: string(TaskStateCreating)})
		if isFolder || sourceLazyDocID == "" {
			log.Printf("[transfer] skip item task=%s source_doc=%s reason=%s", taskRow.ID, node.ID, map[bool]string{true: "folder or empty source lazy doc id", false: ""}[isFolder || sourceLazyDocID == ""])
			continue
		}
		items = append(items, transferItem{DocID: sourceLazyDocID, TargetDocID: newID, SourceKbID: datasetKbIDByID(taskRow.DatasetID), TargetKbID: datasetKbIDByID(targetDatasetID), Mode: mode})
		log.Printf("[transfer] add item task=%s source_doc=%s source_lazy_doc=%s target_doc=%s", taskRow.ID, node.ID, sourceLazyDocID, newID)
	}
	log.Printf("[transfer] prepare done task=%s bindings=%d items=%d", taskRow.ID, len(bindings), len(items))
	return bindings, items, nil
}

func loadDocumentSubtree(ctx context.Context, datasetID, rootID string) ([]orm.Document, error) {
	var all []orm.Document
	if err := store.DB().WithContext(ctx).Where("dataset_id = ? AND deleted_at IS NULL", datasetID).Order("created_at ASC").Find(&all).Error; err != nil {
		return nil, err
	}
	byPID := make(map[string][]orm.Document)
	byID := make(map[string]orm.Document)
	for _, row := range all {
		byID[row.ID] = row
		byPID[strings.TrimSpace(row.PID)] = append(byPID[strings.TrimSpace(row.PID)], row)
	}
	root, ok := byID[rootID]
	if !ok {
		return nil, fmt.Errorf("document not found")
	}
	out := make([]orm.Document, 0)
	queue := []orm.Document{root}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		out = append(out, current)
		if !isFolderLikeDocument(current) {
			continue
		}
		children := byPID[current.ID]
		queue = append(queue, children...)
	}
	return out, nil
}

func isFolderLikeDocument(doc orm.Document) bool {
	var ext documentExt
	_ = json.Unmarshal(doc.Ext, &ext)
	name := strings.TrimSpace(firstNonEmpty(doc.DisplayName, ext.OriginalFilename))
	return resolveDocumentType(doc.DocumentType, name) == "FOLDER"
}

func bindTransferTargetsFromReadonly(ctx context.Context, taskRow orm.Task, bindings []transferBinding) ([]transferBinding, error) {
	if len(bindings) == 0 {
		log.Printf("[transfer-bind] skip empty bindings task=%s target_dataset=%s", taskRow.ID, strings.TrimSpace(taskRow.TargetDatasetID))
		return bindings, nil
	}
	targetKbID := datasetKbIDByID(strings.TrimSpace(taskRow.TargetDatasetID))
	log.Printf("[transfer-bind] start task=%s target_dataset=%s target_kb=%s bindings=%d", taskRow.ID, strings.TrimSpace(taskRow.TargetDatasetID), targetKbID, len(bindings))
	if targetKbID == "" {
		log.Printf("[transfer-bind] target kb empty task=%s target_dataset=%s", taskRow.ID, strings.TrimSpace(taskRow.TargetDatasetID))
		return bindings, fmt.Errorf("target kb id is empty")
	}
	var kbDocs []readonlyorm.LazyLLMKBDocRow
	if err := store.LazyLLMDB().WithContext(ctx).Table((readonlyorm.LazyLLMKBDocRow{}).TableName()).Where("kb_id = ?", targetKbID).Order("created_at DESC").Find(&kbDocs).Error; err != nil {
		log.Printf("[transfer-bind] query kb docs failed task=%s target_kb=%s err=%v", taskRow.ID, targetKbID, err)
		return bindings, err
	}
	log.Printf("[transfer-bind] loaded kb docs task=%s target_kb=%s count=%d", taskRow.ID, targetKbID, len(kbDocs))
	if len(kbDocs) == 0 {
		log.Printf("[transfer-bind] no kb docs task=%s target_kb=%s", taskRow.ID, targetKbID)
		return bindings, nil
	}
	candidateIDs := make([]string, 0, len(kbDocs))
	for _, row := range kbDocs {
		candidateIDs = append(candidateIDs, row.DocID)
	}
	var docs []readonlyorm.LazyLLMDocRow
	if err := store.LazyLLMDB().WithContext(ctx).Table((readonlyorm.LazyLLMDocRow{}).TableName()).Where("doc_id IN ?", candidateIDs).Order("created_at DESC").Find(&docs).Error; err != nil {
		log.Printf("[transfer-bind] query readonly docs failed task=%s candidate_count=%d err=%v", taskRow.ID, len(candidateIDs), err)
		return bindings, err
	}
	log.Printf("[transfer-bind] loaded readonly docs task=%s candidate_count=%d docs_count=%d", taskRow.ID, len(candidateIDs), len(docs))
	for i, binding := range bindings {
		log.Printf("[transfer-bind] binding[%d] source_doc=%s target_doc=%s source_lazy_doc=%q display=%q stored_path=%q", i, strings.TrimSpace(binding.SourceDocumentID), strings.TrimSpace(binding.TargetDocumentID), strings.TrimSpace(binding.SourceLazyDocID), strings.TrimSpace(binding.DisplayName), strings.TrimSpace(binding.StoredPath))
	}
	for i, row := range docs {
		meta := ""
		if row.Meta != nil {
			meta = strings.TrimSpace(*row.Meta)
		}
		log.Printf("[transfer-bind] readonly-doc[%d] doc_id=%s filename=%q path=%q upload_status=%q meta=%q", i, strings.TrimSpace(row.DocID), strings.TrimSpace(row.Filename), strings.TrimSpace(row.Path), strings.TrimSpace(row.UploadStatus), meta)
	}
	updated := append([]transferBinding(nil), bindings...)
	used := map[string]struct{}{}
	for _, binding := range updated {
		if strings.TrimSpace(binding.TargetLazyDocID) != "" {
			used[strings.TrimSpace(binding.TargetLazyDocID)] = struct{}{}
		}
	}
	matched := make([]bool, len(updated))
	for i := range updated {
		for _, row := range docs {
			if _, ok := used[strings.TrimSpace(row.DocID)]; ok {
				continue
			}
			if !matchTransferBindingCandidate(updated[i], row) {
				continue
			}
			updated[i].TargetLazyDocID = strings.TrimSpace(row.DocID)
			updated[i].Status = string(TaskStateRunning)
			used[strings.TrimSpace(row.DocID)] = struct{}{}
			matched[i] = true
			log.Printf("[transfer-bind] precise match task=%s binding_index=%d target_doc=%s matched_lazy_doc=%s", taskRow.ID, i, strings.TrimSpace(updated[i].TargetDocumentID), strings.TrimSpace(row.DocID))
			break
		}
	}
	for i := range updated {
		if matched[i] {
			continue
		}
		for _, row := range docs {
			if _, ok := used[strings.TrimSpace(row.DocID)]; ok {
				continue
			}
			updated[i].TargetLazyDocID = strings.TrimSpace(row.DocID)
			updated[i].Status = string(TaskStateRunning)
			used[strings.TrimSpace(row.DocID)] = struct{}{}
			matched[i] = true
			log.Printf("[transfer-bind] fallback match task=%s binding_index=%d target_doc=%s matched_lazy_doc=%s", taskRow.ID, i, strings.TrimSpace(updated[i].TargetDocumentID), strings.TrimSpace(row.DocID))
			break
		}
	}
	now := time.Now().UTC()
	for i := range updated {
		if strings.TrimSpace(updated[i].TargetLazyDocID) == "" {
			updated[i].Status = string(TaskStateFailed)
			updated[i].ErrorMessage = "target lazy doc id not found"
			log.Printf("[transfer-bind] final unresolved task=%s binding_index=%d target_doc=%s", taskRow.ID, i, strings.TrimSpace(updated[i].TargetDocumentID))
			continue
		}
		log.Printf("[transfer-bind] persist target lazy doc task=%s binding_index=%d target_doc=%s target_lazy_doc=%s", taskRow.ID, i, strings.TrimSpace(updated[i].TargetDocumentID), strings.TrimSpace(updated[i].TargetLazyDocID))
		publishErr := store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var source orm.Document
			if err := tx.Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", taskRow.DocID, taskRow.DatasetID).Take(&source).Error; err != nil {
				return err
			}
			if err := validateTaskPublication(tx, taskRow.DatasetID, taskRow, source); err != nil {
				return err
			}
			var targetDataset orm.Dataset
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND deleted_at IS NULL", taskRow.TargetDatasetID).Take(&targetDataset).Error; err != nil {
				return err
			}
			result := tx.Model(&orm.Document{}).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", updated[i].TargetDocumentID, taskRow.TargetDatasetID).Updates(map[string]any{"lazyllm_doc_id": updated[i].TargetLazyDocID, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("transfer target is no longer active")
			}
			return nil
		})
		if publishErr != nil {
			publishErr = errors.Join(publishErr, rejectExternalPublications(store.DB(), taskRow.TargetDatasetID, []string{updated[i].TargetLazyDocID}))
			updated[i].Status = string(TaskStateFailed)
			updated[i].ErrorMessage = publishErr.Error()
			return updated, publishErr
		}
	}
	log.Printf("[transfer-bind] done task=%s", taskRow.ID)
	return updated, nil
}

func matchTransferBindingCandidate(binding transferBinding, row readonlyorm.LazyLLMDocRow) bool {
	if strings.TrimSpace(binding.TargetDocumentID) != "" && strings.TrimSpace(binding.TargetDocumentID) == strings.TrimSpace(row.DocID) {
		return true
	}
	if strings.TrimSpace(binding.DisplayName) != "" && strings.EqualFold(strings.TrimSpace(binding.DisplayName), strings.TrimSpace(row.Filename)) {
		return true
	}
	if strings.TrimSpace(binding.StoredPath) != "" && strings.TrimSpace(binding.StoredPath) == strings.TrimSpace(row.Path) {
		return true
	}
	if row.Meta != nil && strings.TrimSpace(*row.Meta) != "" {
		meta := strings.TrimSpace(*row.Meta)
		if strings.TrimSpace(binding.TargetDocumentID) != "" && strings.Contains(meta, strings.TrimSpace(binding.TargetDocumentID)) {
			return true
		}
		if strings.TrimSpace(binding.SourceDocumentID) != "" && strings.Contains(meta, strings.TrimSpace(binding.SourceDocumentID)) {
			return true
		}
	}
	return false
}

func cleanupMovedSourceTree(ctx context.Context, datasetID string, bindings []transferBinding) error {
	if len(bindings) == 0 {
		return nil
	}
	ids := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		if binding.Status == string(TaskStateFailed) {
			continue
		}
		if strings.TrimSpace(binding.SourceDocumentID) != "" {
			ids = append(ids, strings.TrimSpace(binding.SourceDocumentID))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UTC()
	return store.DB().WithContext(ctx).Model(&orm.Document{}).Where("dataset_id = ? AND id IN ? AND deleted_at IS NULL", datasetID, ids).Update("deleted_at", now).Error
}

func recalcTransferFolderStats(ctx context.Context, sourceDatasetID string, taskRow orm.Task, sourceRoot orm.Document, bindings []transferBinding, mode string) {
	_ = mode
	touched := map[string]struct{}{}
	appendFolderSelf := func(datasetID, documentID string) {
		docID := strings.TrimSpace(documentID)
		if docID == "" {
			return
		}
		var row orm.Document
		if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", docID, datasetID).Take(&row).Error; err != nil {
			return
		}
		if !isFolderLikeDocument(row) {
			return
		}
		key := datasetID + ":" + docID
		touched[key] = struct{}{}
	}
	appendAncestors := func(datasetID, pid string) {
		current := strings.TrimSpace(pid)
		for current != "" {
			key := datasetID + ":" + current
			if _, ok := touched[key]; ok {
				break
			}
			touched[key] = struct{}{}
			var row orm.Document
			if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", current, datasetID).Take(&row).Error; err != nil {
				break
			}
			current = strings.TrimSpace(row.PID)
		}
	}
	appendAncestors(sourceDatasetID, strings.TrimSpace(sourceRoot.PID))
	appendAncestors(strings.TrimSpace(taskRow.TargetDatasetID), strings.TrimSpace(taskRow.TargetPID))
	appendFolderSelf(sourceDatasetID, sourceRoot.ID)
	for _, binding := range bindings {
		appendAncestors(sourceDatasetID, parentPIDForDocument(ctx, sourceDatasetID, binding.SourceDocumentID))
		appendAncestors(strings.TrimSpace(taskRow.TargetDatasetID), parentPIDForDocument(ctx, strings.TrimSpace(taskRow.TargetDatasetID), binding.TargetDocumentID))
		appendFolderSelf(strings.TrimSpace(taskRow.TargetDatasetID), binding.TargetDocumentID)
	}
	affected := map[string][]string{}
	for key := range touched {
		parts := strings.SplitN(key, ":", 2)
		if len(parts) == 2 {
			affected[parts[0]] = append(affected[parts[0]], parts[1])
		}
	}
	for datasetID, ids := range affected {
		recalcAffectedFolderStats(ctx, datasetID, ids...)
	}
}

// Legacy jobs have already committed their resource changes. A derived-statistics
// failure must be observable without reporting that the committed upload failed.
func recalcAffectedFolderStats(ctx context.Context, datasetID string, pids ...string) {
	if err := store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return refreshFolderStats(tx, map[string][]string{datasetID: pids})
	}); err != nil {
		log.Printf("refresh folder statistics failed after resource commit dataset=%s: %v", datasetID, err)
	}
}

func parentPIDForDocument(ctx context.Context, datasetID, documentID string) string {
	if strings.TrimSpace(documentID) == "" {
		return ""
	}
	var row orm.Document
	if err := store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", documentID, datasetID).Take(&row).Error; err != nil {
		return ""
	}
	return strings.TrimSpace(row.PID)
}

func datasetKbIDByID(datasetID string) string {
	var ds orm.Dataset
	if err := store.DB().Where("id = ? AND deleted_at IS NULL", datasetID).Take(&ds).Error; err != nil {
		return datasetID
	}
	if strings.TrimSpace(ds.KbID) != "" {
		return strings.TrimSpace(ds.KbID)
	}
	return datasetID
}

func datasetAlgoIDByID(datasetID string) string {
	var ds orm.Dataset
	if err := store.DB().Where("id = ? AND deleted_at IS NULL", datasetID).Take(&ds).Error; err != nil {
		return ""
	}
	return parseDatasetAlgo(ds.Ext).AlgoID
}

// ensureTopLevelFolder extracts the first-level directory name from relative_path
// (e.g. "test/subdir/a.doc" -> "test"), then finds or creates the corresponding
// FOLDER document in the database and returns its ID.
// If relative_path is empty or has no directory component, it returns "".
// createTopLevelFolder always creates a new FOLDER document at the dataset root,
// named after the first path component of relativePath.
// Unlike the old "ensure" approach, it never reuses an existing folder —
// each call produces a distinct folder so that separate uploads stay independent.
func createTopLevelFolder(ctx context.Context, datasetID, userID, userName string, relativePath string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(relativePath), "\\", "/")
	parts := strings.SplitN(normalized, "/", 2)
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
		return ""
	}
	folderName := strings.TrimSpace(parts[0])

	folderID := newDocID()
	now := time.Now().UTC()
	folder := orm.Document{
		ID:           folderID,
		DatasetID:    datasetID,
		DisplayName:  folderName,
		DocumentType: "FOLDER",
		PID:          "",
		FileID:       "",
		Ext:          json.RawMessage(`{}`),
		BaseModel: orm.BaseModel{
			CreateUserID:   userID,
			CreateUserName: userName,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}
	if err := store.DB().WithContext(ctx).Create(&folder).Error; err != nil {
		return ""
	}
	return folderID
}

// ensureTopLevelFolder finds an existing root-level folder with the same name in the
// same dataset, or creates one if none exists. Use this only when you need idempotent
// folder lookup within a single upload batch (e.g. multiple files sharing the same
// relative_path prefix submitted together in one CreateTask call).
func ensureTopLevelFolder(ctx context.Context, datasetID, userID, userName string, relativePath string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(relativePath), "\\", "/")
	parts := strings.SplitN(normalized, "/", 2)
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
		return ""
	}
	folderName := strings.TrimSpace(parts[0])

	// look for an existing root-level FOLDER document with the same name
	var existing orm.Document
	err := store.DB().WithContext(ctx).
		Where("dataset_id = ? AND display_name = ? AND p_id = '' AND deleted_at IS NULL", datasetID, folderName).
		Take(&existing).Error
	if err == nil {
		return existing.ID
	}

	// not found — create a new one
	folderID := newDocID()
	now := time.Now().UTC()
	folder := orm.Document{
		ID:           folderID,
		DatasetID:    datasetID,
		DisplayName:  folderName,
		DocumentType: "FOLDER",
		PID:          "",
		FileID:       "",
		Ext:          json.RawMessage(`{}`),
		BaseModel: orm.BaseModel{
			CreateUserID:   userID,
			CreateUserName: userName,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}
	if err := store.DB().WithContext(ctx).Create(&folder).Error; err != nil {
		return ""
	}
	return folderID
}

func existingDocumentTask(baseDoc orm.Document, datasetID, kbID, algoID, userID, userName, taskID string, item CreateTaskItem, tType string) orm.Task {
	displayName := strings.TrimSpace(item.Task.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(baseDoc.DisplayName)
	}
	if displayName == "" {
		displayName = baseDoc.ID
	}

	documentPID := firstNonEmpty(strings.TrimSpace(item.Task.DocumentPID), strings.TrimSpace(baseDoc.PID))
	var tags []string
	_ = json.Unmarshal(baseDoc.Tags, &tags)
	if len(item.Task.DocumentTags) > 0 {
		tags = append([]string(nil), item.Task.DocumentTags...)
	}

	var dExt documentExt
	_ = json.Unmarshal(baseDoc.Ext, &dExt)
	tFiles := item.Task.Files
	if len(tFiles) == 0 && (strings.TrimSpace(dExt.StoredPath) != "" || strings.TrimSpace(dExt.ParseStoredPath) != "") {
		tFiles = []TaskFile{{DisplayName: displayName, StoredName: dExt.StoredName, StoredPath: dExt.StoredPath, ParseStoredPath: dExt.ParseStoredPath, FileSize: dExt.FileSize, RelativePath: dExt.RelativePath, ContentType: dExt.ContentType}}
	}
	tExt := taskExt{TaskState: string(TaskStateCreating), TaskType: tType, DocumentPID: documentPID, DisplayName: displayName, TargetDatasetID: strings.TrimSpace(item.Task.TargetDatasetID), TargetPID: strings.TrimSpace(item.Task.TargetPID), TargetPath: strings.TrimSpace(item.Task.TargetPath), DataSourceType: firstNonEmpty(strings.TrimSpace(item.Task.DataSourceType), "LOCAL_FILE"), Files: tFiles, DocumentTags: tags, ReparseGroups: item.Task.ReparseGroups, ReparseMode: strings.TrimSpace(item.Task.ReparseMode)}
	now := time.Now().UTC()
	taskRow := orm.Task{ID: taskID, LazyllmTaskID: "", DocID: baseDoc.ID, KbID: kbID, AlgoID: algoID, DatasetID: datasetID, TaskType: tType, DocumentPID: documentPID, TargetPID: strings.TrimSpace(item.Task.TargetPID), TargetDatasetID: strings.TrimSpace(item.Task.TargetDatasetID), DisplayName: displayName, Ext: mustJSON(tExt), BaseModel: orm.BaseModel{CreateUserID: userID, CreateUserName: userName, CreatedAt: now, UpdatedAt: now}}
	return taskRow
}

func checkPaperChatPreparation(ctx context.Context, user, dataset string) error {
	var ds orm.Dataset
	if err := store.DB().WithContext(ctx).Where("id=? AND deleted_at IS NULL", dataset).Take(&ds).Error; err != nil {
		return err
	}
	if ds.Scene == "academic_papers" {
		return readingpolicy.Check(ctx, store.DB(), user, readingpolicy.ChatPrepare)
	}
	return nil
}
