package doc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
	"lazymind/core/store"
)

// Check the authenticated identity again after potentially slow PDF/ZIP reads. The
// dataset ACL by itself cannot detect a revoked account or document.read role.
func confirmEvidenceIdentity(w http.ResponseWriter, r *http.Request) bool {
	token := strings.TrimSpace(r.Header.Get("Authorization"))
	user := strings.TrimSpace(store.UserID(r))
	if token == "" || user == "" {
		replyDatasetForbidden(w)
		return false
	}
	var reply struct {
		common.CurrentIdentity
		Data *common.CurrentIdentity `json:"data"`
	}
	if err := common.ApiPost(r.Context(), common.AuthServiceBaseURL()+"/auth/validate", nil, map[string]string{"Authorization": token}, &reply, 5*time.Second); err != nil {
		common.ReplyErr(w, "paper evidence account verification unavailable", http.StatusServiceUnavailable)
		return false
	}
	id := reply.CurrentIdentity
	if reply.Data != nil {
		id = *reply.Data
	}
	if id.Subject != user || id.TenantID != strings.TrimSpace(r.Header.Get("X-Tenant-Id")) ||
		id.Role != "admin" && !slices.Contains(id.Permissions, "*") && !slices.Contains(id.Permissions, "document.read") {
		replyDatasetForbidden(w)
		return false
	}
	r.Header.Set("X-User-Role", id.Role)
	return true
}

type evidenceSourceSnapshot struct {
	rowHash string
	path    string
	info    os.FileInfo
	digest  string
}

func (s evidenceSourceSnapshot) unchanged(info os.FileInfo) bool {
	return os.SameFile(s.info, info) && s.info.Size() == info.Size() && s.info.ModTime().Equal(info.ModTime())
}

// Resolve the same file for the reader, SHA and parser cache. Office projections
// and prebuilt references are not locally verifiable original PDFs.
func inspectEvidenceSource(ctx context.Context, row *orm.Document) (evidenceSourceSnapshot, bool) {
	var s evidenceSourceSnapshot
	var ext documentExt
	if json.Unmarshal(row.Ext, &ext) != nil || strings.EqualFold(row.DocumentType, "FOLDER") ||
		ext.PrebuiltPath != "" || ext.PrebuiltSourcePath != "" || ext.PrebuiltSourceURL != "" || ext.PrebuiltVersioned || ext.ConvertRequired {
		return s, false
	}
	path := ext.StoredPath
	if path == "" || path != strings.TrimSpace(path) || filepath.Clean(path) != path || pdfIRSource(ext) != path || previewPathForContent(ext) != path {
		return s, false
	}
	s.path = ResolveCanonicalUploadPath(path)
	f, err := openEvidenceFile(s.path)
	if err != nil {
		return s, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < 5 || info.Size() > pdfir.MaxSourceBytes || ext.FileSize != 0 && ext.FileSize != info.Size() {
		return s, false
	}
	s.info = info
	h := sha256.New()
	input := io.TeeReader(io.LimitReader(originalContextReader{ctx: ctx, r: f}, info.Size()+1), h)
	var header [5]byte
	if _, err := io.ReadFull(input, header[:]); err != nil || string(header[:]) != "%PDF-" {
		return s, false
	}
	if n, err := io.Copy(io.Discard, input); err != nil || n+5 != info.Size() {
		return s, false
	}
	after, err := f.Stat()
	if err != nil || !s.unchanged(after) {
		return s, false
	}
	s.digest = hex.EncodeToString(h.Sum(nil))
	s.rowHash = resourceHash(*row)
	if path != s.path {
		// The cache lookup consumes row.Ext too. Resolve only this in-memory copy.
		row.Ext, _ = json.Marshal(documentExt{StoredPath: s.path})
	}
	return s, true
}

// Check live membership in one query after the full batch. Uploaded originals
// are immutable. Re-open each via the controlled path and compare identity,
// size and modification time without reading another 12 x 128 MiB.
func recheckEvidenceSources(ctx context.Context, dataset string, snapshots map[string]evidenceSourceSnapshot, results []OriginalEvidenceResult) error {
	if len(snapshots) == 0 {
		return nil
	}
	ids := make([]string, 0, len(snapshots))
	for id := range snapshots {
		ids = append(ids, id)
	}
	var rows []orm.Document
	if err := store.DB().WithContext(ctx).Where("dataset_id=? AND id IN ? AND deleted_at IS NULL", dataset, ids).Find(&rows).Error; err != nil {
		return err
	}
	current := make(map[string]string, len(rows))
	for _, row := range rows {
		current[row.ID] = resourceHash(row)
	}
	for i, result := range results {
		s, ok := snapshots[result.ID]
		if !ok {
			continue
		}
		status := "changed"
		if version, live := current[result.ID]; !live {
			status = "unavailable"
		} else if version == s.rowHash {
			if f, err := openEvidenceFile(s.path); err == nil {
				info, err := f.Stat()
				f.Close()
				if err == nil && s.unchanged(info) {
					continue
				}
			}
		}
		// A disappeared source must not expose even the computed digest.
		results[i] = OriginalEvidenceResult{ID: result.ID, Status: status}
	}
	return nil
}

func openEvidenceFile(path string) (*os.File, error) {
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
func SearchEvidence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if confirmEvidenceIdentity(w, r) {
		findOriginalEvidence(w, r)
	}
}
