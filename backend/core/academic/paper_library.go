package academic

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
	"net/http"
	"net/url"
	"strings"
)

type libraryMutationError struct {
	Status        int
	Code, Message string
}

func (e *libraryMutationError) Error() string { return e.Message }
func invalidLibraryMutation(code, message string) error {
	return &libraryMutationError{Status: 422, Code: code, Message: message}
}
func libraryAccess(w http.ResponseWriter, r *http.Request, write bool) (string, bool, bool) {
	user, ok := requireUser(w, r)
	if !ok {
		return "", false, false
	}
	dataset := strings.TrimSpace(r.URL.Query().Get("target_dataset_id"))
	if !paperlibrary.ValidID(dataset) {
		replyError(w, 400, "INVALID_REQUEST", "target_dataset_id 不能为空且不得超过 255 字节")
		return "", false, false
	}
	catalog, err := doc.NewDatasetCatalogService(doc.DatasetCatalogServiceDeps{DB: store.DB()})
	if err != nil {
		replyError(w, 500, "PAPER_LIBRARY_UNAVAILABLE", "论文库暂时不可用")
		return "", false, false
	}
	result, err := catalog.GetDatasetAccess(r.Context(), doc.DatasetGetRequest{UserID: user, DatasetID: dataset, Caller: caller(r)})
	if err != nil {
		var access *doc.DatasetServiceError
		if !errors.As(err, &access) || (access.Code != doc.DatasetServiceForbidden && access.Code != doc.DatasetServiceNotFound) {
			replyError(w, 500, "PAPER_LIBRARY_UNAVAILABLE", "论文库暂时不可用")
			return "", false, false
		}
		replyError(w, 403, "TARGET_DATASET_FORBIDDEN", "没有目标论文库的读取权限")
		return "", false, false
	}
	if err := paperlibrary.EnsureLegacy(r.Context(), store.DB(), dataset); err != nil {
		replyError(w, 500, "PAPER_LIBRARY_UNAVAILABLE", "既有论文库转换失败，原始数据已保留")
		return "", false, false
	}
	if result.Scene != "academic_papers" {
		result, err = catalog.GetDatasetAccess(r.Context(), doc.DatasetGetRequest{UserID: user, DatasetID: dataset, Caller: caller(r)})
		if err != nil {
			replyError(w, 500, "PAPER_LIBRARY_UNAVAILABLE", "论文库暂时不可用")
			return "", false, false
		}
	}
	if result.Scene != "academic_papers" {
		replyError(w, 400, "PAPER_LIBRARY_REQUIRED", "目标知识库不是论文库")
		return "", false, false
	}
	canWrite := doc.DatasetAllowsWriteForCaller(r.Context(), caller(r), result)
	if write && !canWrite {
		replyError(w, 403, "TARGET_DATASET_FORBIDDEN", "没有目标论文库的编辑权限")
		return "", false, false
	}
	return dataset, canWrite, true
}
func paperLibraryAccess(w http.ResponseWriter, r *http.Request) (string, bool, bool) {
	return libraryAccess(w, r, false)
}
func GetPaperLibrary(w http.ResponseWriter, r *http.Request) {
	dataset, canWrite, ok := libraryAccess(w, r, false)
	if !ok {
		return
	}
	// Notes need the paper/attachment relationship even when the independent
	// document-processing status store is unavailable. Keep the existing full
	// status view as the default for the library itself.
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	if queryErr != nil {
		replyError(w, 400, "INVALID_REQUEST", "论文库查询参数格式无效")
		return
	}
	documentID := query.Get("document_id")
	if query.Has("document_id") && (len(query["document_id"]) != 1 || !paperlibrary.ValidID(documentID) || strings.TrimSpace(documentID) != documentID || strings.ContainsRune(documentID, 0)) {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "请指定一个有效的文档标识")
		return
	}
	// Partial data is never valid for export, reader or note requests.
	summary := query.Get("summary_only") == "true"
	if query.Has("summary_only") && (len(query["summary_only"]) != 1 ||
		(!summary && query.Get("summary_only") != "false") ||
		(summary && (documentID != "" || len(query["include_archive"]) != 1 ||
			query.Get("include_archive") != "false" || query.Get("include_processing") == "false"))) {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "精简清单仅适用于不含归档、保留处理状态的论文列表")
		return
	}
	db := store.DB()
	view, err := paperlibrary.LoadWithOptions(r.Context(), db, dataset, store.UserID(r), nil, paperlibrary.LoadOptions{
		SummaryOnly: summary, DocumentID: documentID, IncludeFolders: documentID == "", OmitArchive: documentID != "" || query.Get("include_archive") == "false",
	})
	if err == nil && documentID == "" && query.Get("include_processing") != "false" {
		view, err = withLibraryProcessing(r, db, dataset, view)
	}
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	view.CanWrite = canWrite
	w.Header().Set("Cache-Control", "private, no-store")
	if documentID == "" && query.Get("include_archive") == "false" && query.Get("include_processing") != "false" {
		replyPaperList(w, r, store.UserID(r), dataset, view)
		return
	}
	common.ReplyJSON(w, view)
}

// Only revalidate after access checks and projection. Revisions alone miss
// personal flags, processing transitions, missing files and permission changes.
func replyPaperList(w http.ResponseWriter, r *http.Request, user, dataset string, view paperlibrary.View) {
	payload, err := json.Marshal(view)
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "%q %q ", user, dataset)
	digest.Write(payload)
	// The frontend proxy may apply content encoding.
	tag := fmt.Sprintf(`W/"%x"`, digest.Sum(nil))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
}

func replyLibraryError(w http.ResponseWriter, err error) {
	var invalid *libraryMutationError
	switch {
	case errors.As(err, &invalid):
		replyError(w, invalid.Status, invalid.Code, invalid.Message)
	case errors.Is(err, paperlibrary.ErrConflict):
		replyError(w, 409, "PAPER_LIBRARY_CONFLICT", err.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		replyError(w, 404, "PAPER_NOT_FOUND", "论文、目录或附件不存在，请重新加载")
	default:
		replyError(w, 500, "PAPER_LIBRARY_SAVE_FAILED", "论文操作失败，请重试；已保存的数据未被修改")
	}
}

type libraryChanges struct {
	Data             paperlibrary.Data `json:"data"`
	RemovedPaperIDs  []string          `json:"removedPaperIds,omitempty"`
	RemovedFolderIDs []string          `json:"removedFolderIds,omitempty"`
}

func libraryResult(r *http.Request, db *gorm.DB, dataset string, ids []string) (libraryChanges, error) {
	view, err := loadLibraryView(r, db, dataset, ids, false)
	return libraryChanges{Data: view.Data}, err
}
func replyLibraryChanges(w http.ResponseWriter, r *http.Request, dataset string, ids []string, err error) {
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	out, e := libraryResult(r, store.DB(), dataset, ids)
	if e != nil {
		replyLibraryError(w, e)
		return
	}
	common.ReplyJSON(w, out)
}
