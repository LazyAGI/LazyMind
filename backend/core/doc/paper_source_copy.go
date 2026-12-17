package doc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
)

// PaperSourcePDF deliberately omits original paths, folder names and tags.
type PaperSourcePDF struct {
	Name, SHA256, Version string
	OriginalName          string `json:"-"` // Internal duplicate matching only.
	Size                  int64
}

type paperSource struct {
	document     orm.Document
	file         uploadedFileExt
	info         os.FileInfo
	version      string
	originalName string
	targetTenant string
}

func (s paperSource) access(target string) []ResourceAuthorizationRequest {
	return []ResourceAuthorizationRequest{
		{s.document.DatasetID, acl.PermissionDatasetRead},
		{target, acl.PermissionDatasetUpload},
	}
}

func paperCopyConflict() error {
	return resourceErr("CONFLICT", "来源 PDF 已发生变化，请重新预览")
}

func checkPaperScenes(source, target orm.Dataset) error {
	kind, err := resourceScene(source.Scene)
	if err != nil || kind == "academic_papers" || target.Scene != "academic_papers" ||
		isPrebuiltMarketDataset(source) || isPrebuiltMarketDataset(target) {
		return resourceErr("INVALID_ARGUMENT", "请选择普通资料库中的 PDF 和目标论文集")
	}
	return nil
}

func paperSourceSnapshot(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, sourceID, documentID, targetID string) (paperSource, error) {
	var s paperSource
	if sourceID == "" || targetID == "" || documentID == "" || sourceID == targetID {
		return s, resourceErr("INVALID_ARGUMENT", "请指定来源文档与不同的目标论文集")
	}
	if resourceAccount(caller) != nil || !slices.Contains(caller.Permissions, "document.read") && !slices.Contains(caller.Permissions, "*") {
		return s, resourceErr("FORBIDDEN", "需要资料读取和写入权限")
	}
	src, err := ResolveResourceDataset(ctx, db, caller, sourceID, acl.PermissionDatasetRead)
	if err != nil {
		return s, err
	}
	dst, err := ResolveResourceDataset(ctx, db, caller, targetID, acl.PermissionDatasetUpload)
	if err != nil {
		return s, err
	}
	if err := checkPaperScenes(src, dst); err != nil {
		return s, err
	}
	var row orm.Document
	if err := db.WithContext(ctx).Where("dataset_id=? AND id=? AND deleted_at IS NULL", sourceID, documentID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return s, resourceErr("NOT_FOUND", "来源文档已不存在")
		}
		return s, resourceErr("UNAVAILABLE", "暂时无法核对来源文档")
	}
	var ext documentExt
	if json.Unmarshal(row.Ext, &ext) != nil || !strings.EqualFold(row.DocumentType, "PDF") || ext.PrebuiltPath != "" || ext.PrebuiltSourcePath != "" || ext.PrebuiltSourceURL != "" || ext.PrebuiltVersioned || ext.ConvertRequired ||
		ext.StoredPath == "" || (ext.ParseStoredPath != "" && ext.ParseStoredPath != ext.StoredPath) ||
		!strings.EqualFold(filepath.Ext(firstNonEmpty(ext.OriginalFilename, ext.StoredName, ext.StoredPath)), ".pdf") {
		return s, resourceErr("INVALID_ARGUMENT", "仅支持有可读原件的 PDF 文档")
	}
	name := firstNonEmpty(row.DisplayName, ext.OriginalFilename, ext.StoredName)
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if _, err := originalFilename(name); err != nil {
		return s, resourceErr("INVALID_ARGUMENT", "来源文件名无效")
	}
	if !strings.EqualFold(filepath.Ext(name), ".pdf") {
		name += ".pdf"
	}
	path := ResolveCanonicalUploadPath(ext.StoredPath)
	file, err := openPaperSourceFile(path)
	if err != nil {
		return s, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > OriginalFileMaxBytes || ext.FileSize != 0 && ext.FileSize != info.Size() {
		return s, paperCopyConflict()
	}
	s.document = row
	s.targetTenant = dst.TenantID
	if ext.OriginalFilename != "" {
		s.originalName = filepath.Base(strings.ReplaceAll(ext.OriginalFilename, "\\", "/"))
	}
	s.info = info
	s.file = uploadedFileExt{StoredPath: path, OriginalFilename: name, FileSize: info.Size(), ContentType: "application/pdf"}
	s.version = resourceHash([]any{caller.UserID, resourceTenant(caller.TenantID), targetID, sourceID, row.ID, row.ResourceVersion, row.DisplayName, row.PID, row.FileID, row.UpdatedAt.UTC(), s.originalName, s.file, info.ModTime().UTC()})
	return s, nil
}

func openPaperSourceFile(path string) (*os.File, error) {
	root, err := filepath.EvalSymlinks(uploadRoot())
	rel, relErr := filepath.Rel(uploadRoot(), path)
	real, realErr := filepath.EvalSymlinks(path)
	if err != nil || relErr != nil || realErr != nil || !filepath.IsLocal(rel) || real != filepath.Join(root, rel) {
		return nil, resourceErr("NOT_FOUND", "无法读取来源 PDF 原件")
	}
	if info, err := os.Lstat(real); err != nil || !info.Mode().IsRegular() {
		return nil, resourceErr("NOT_FOUND", "无法读取来源 PDF 原件")
	}
	f, err := openControlledOriginal(path)
	if err != nil {
		return nil, resourceErr("NOT_FOUND", "无法读取来源 PDF 原件")
	}
	return f, nil
}

// Validate the precise authorized snapshot again after slow file IO. Only the
// short publication step runs under the library and source-document locks.
func (s paperSource) checked(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, target string, apply func(*gorm.DB) error) error {
	return paperWithDocumentAccess(ctx, db, caller, s.access(target), func(tx *gorm.DB, ds map[string]orm.Dataset) error {
		if err := checkPaperScenes(ds[s.document.DatasetID], ds[target]); err != nil {
			return err
		}
		var current orm.Document
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND dataset_id=? AND deleted_at IS NULL", s.document.ID, s.document.DatasetID).Take(&current).Error; err != nil {
			return paperCopyConflict()
		}
		if resourceHash(current) != resourceHash(s.document) {
			return paperCopyConflict()
		}
		f, err := openPaperSourceFile(s.file.StoredPath)
		if err != nil {
			return paperCopyConflict()
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !os.SameFile(s.info, info) || info.Size() != s.info.Size() || !info.ModTime().Equal(s.info.ModTime()) {
			return paperCopyConflict()
		}
		return apply(tx)
	})
}

// InspectPaperSource validates both permissions and the actual PDF, without
// creating temporary uploads, tasks, parse jobs or library records.
func InspectPaperSource(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, sourceDatasetID, documentID, targetDatasetID string) (PaperSourcePDF, error) {
	s, err := paperSourceSnapshot(ctx, db, caller, sourceDatasetID, documentID, targetDatasetID)
	if err != nil {
		return PaperSourcePDF{}, err
	}
	f, err := openPaperSourceFile(s.file.StoredPath)
	if err != nil {
		return PaperSourcePDF{}, err
	}
	defer f.Close()
	n, sha, _, err := inspectOriginal(ctx, f, s.file.OriginalFilename, "application/pdf", f, io.Discard, "")
	if err != nil || n != s.info.Size() {
		return PaperSourcePDF{}, resourceErr("INVALID_ARGUMENT", "来源 PDF 不完整或无法读取")
	}
	if err := s.checked(ctx, db, caller, targetDatasetID, func(*gorm.DB) error { return nil }); err != nil {
		return PaperSourcePDF{}, err
	}
	return PaperSourcePDF{Name: s.file.OriginalFilename, OriginalName: s.originalName, SHA256: sha, Version: s.version, Size: n}, nil
}

// CopyPaperSource binds exactly the reviewed bytes. Both callbacks run inside
// the publication transaction. They may run again on a SQLite busy retry.
func CopyPaperSource(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, sourceDatasetID, documentID, targetDatasetID, expectedSHA256, expectedVersion string, check func(tx *gorm.DB, source PaperSourcePDF) (skip bool, err error), commit func(tx *gorm.DB, bound OriginalImportResult) error) error {
	if commit == nil || check == nil || len(expectedSHA256) != 64 || expectedVersion == "" {
		return resourceErr("INVALID_ARGUMENT", "请先预览来源 PDF")
	}
	s, err := paperSourceSnapshot(ctx, db, caller, sourceDatasetID, documentID, targetDatasetID)
	if err != nil {
		return err
	}
	if s.version != expectedVersion {
		return paperCopyConflict()
	}
	service, err := NewOriginalService(OriginalServiceDeps{DB: db})
	if err != nil {
		return resourceErr("UNAVAILABLE", "暂时无法导入 PDF")
	}
	// Reject redirected target directories before writing the independent file.
	parent, err := paperOpenUploadDirectory(filepath.Join(buildDatasetDocDir(s.targetTenant, targetDatasetID, ""), "files"), true)
	if err != nil {
		return resourceErr("UNAVAILABLE", "论文集原件目录不可用")
	}
	parent.Close()
	req := ImportOriginalRequest{DatasetID: targetDatasetID, DisplayName: s.file.OriginalFilename, ConflictPolicy: "rename"}
	prepared, err := service.prepare(ctx, caller, req, orm.UploadedFile{ContentHash: expectedSHA256}, s.file, &s.document)
	if err != nil {
		var typed *ResourceError
		if errors.As(err, &typed) {
			return typed
		}
		var changed *DatasetServiceError
		if errors.As(err, &changed) {
			return paperCopyConflict()
		}
		return resourceErr("UNAVAILABLE", "无法保存 PDF 原件，请稍后重试")
	}
	keep := false
	defer func() {
		if !keep {
			_ = service.CleanupPreparedBinding(prepared)
		}
	}()
	return s.checked(ctx, db, caller, targetDatasetID, func(tx *gorm.DB) error {
		keep = false
		skip, err := check(tx, PaperSourcePDF{Name: s.file.OriginalFilename, OriginalName: s.originalName, SHA256: prepared.hash, Version: s.version, Size: s.file.FileSize})
		if err != nil || skip {
			return err
		}
		bound, err := service.bindOriginalTx(tx.Statement.Context, tx, caller, prepared, true)
		if err != nil {
			var typed *ResourceError
			if errors.As(err, &typed) {
				return typed
			}
			return resourceErr("UNAVAILABLE", "无法保存论文原件")
		}
		bound.SubmissionStatus = "not_requested"
		if err := commit(tx, bound); err != nil {
			return err
		}
		// Leave bytes recoverable if the database cannot confirm its commit.
		keep = true
		return nil
	})
}

func paperOpenUploadDirectory(dir string, create bool) (*os.Root, error) {
	base := uploadRoot()
	rel, err := filepath.Rel(base, dir)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return nil, errors.New("invalid paper copy directory")
	}
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if create {
			if err := root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
				root.Close()
				return nil, err
			}
		}
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() {
			root.Close()
			return nil, errors.New("paper copy directory unavailable")
		}
		next, err := root.OpenRoot(name)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func paperWithDocumentAccess(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, requests []ResourceAuthorizationRequest, apply func(*gorm.DB, map[string]orm.Dataset) error) error {
	ctx = (&ResourceService{db: db}).prepareGroups(ctx, caller, requests)
	ctx, err := PrepareResourceAuthorization(ctx, caller, requests)
	if err != nil {
		return err
	}
	return common.ImmediateTransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		ids := make([]string, 0, len(requests))
		for _, request := range requests {
			ids = append(ids, request.DatasetID)
		}
		var locked []orm.Dataset
		if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ? AND deleted_at IS NULL", ids).Order("id").Find(&locked).Error; err != nil {
			return err
		}
		resolved := map[string]orm.Dataset{}
		for _, request := range requests {
			dataset, err := ResolveResourceDataset(ctx, tx, caller, request.DatasetID, request.Action)
			if err != nil {
				return err
			}
			resolved[dataset.ID] = dataset
		}
		return apply(tx, resolved)
	})
}
