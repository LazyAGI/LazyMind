package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"lazymind/core/doc"
)

// File identity is frozen alongside the selected artifact, so the independent
// judge cannot accidentally compare a replacement file with itself.
type adaptiveContent struct {
	Path   string `json:"path,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Error  string `json:"error,omitempty"`
}

const adaptiveContentMaxBytes = 20 << 20

var errAdaptiveContentChanged = fmt.Errorf("产物文件在评估期间发生变化，本次评估不可用于调整工作流")

func adaptiveFileLocator(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if !strings.ContainsAny(text, "\r\n") && (filepath.IsAbs(text) || strings.HasPrefix(text, "https://") || strings.HasPrefix(text, "http://")) {
			return text
		}
		return ""
	}
	var object map[string]any
	if json.Unmarshal(raw, &object) != nil {
		return ""
	}
	for _, key := range []string{"path", "image_url", "url"} {
		if value, ok := object[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func snapshotAdaptiveContent(ctx context.Context, raw json.RawMessage, remaining *int64) *adaptiveContent {
	locator := adaptiveFileLocator(raw)
	if locator == "" {
		return nil
	}
	content := &adaptiveContent{}
	// Remote references need ingestion first. Never fetch arbitrary URLs from a
	// generated artifact, or turn its pathname into authority to read host files.
	if !filepath.IsAbs(locator) || strings.HasPrefix(locator, "/static-files/") || strings.HasPrefix(locator, "/api/core/static-files/") {
		content.Error = "artifact is not a managed local file"
		return content
	}
	path, err := filepath.EvalSymlinks(locator)
	if err != nil {
		content.Error = "artifact file is unavailable"
		return content
	}
	if doc.StaticFileReferenceFromAnyStoragePath(path) == "" {
		content.Error = "artifact file is outside managed storage"
		return content
	}
	file, err := os.Open(path)
	if err != nil {
		content.Error = "artifact file is unreadable"
		return content
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		content.Error = "artifact is not a readable regular file"
		return content
	}
	if info.Size() > adaptiveContentMaxBytes || info.Size() > *remaining {
		content.Error = "artifact exceeds content evaluation limit"
		return content
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(adaptiveContextReader{ctx: ctx, reader: file}, adaptiveContentMaxBytes+1))
	if err != nil || n != info.Size() {
		content.Error = "artifact changed while reading"
		return content
	}
	*remaining -= n
	content.Path, content.SHA256 = path, fmt.Sprintf("%x", hash.Sum(nil))
	return content
}

func verifyAdaptiveContentSnapshot(ctx context.Context, raw string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(raw), &artifacts); err != nil {
		return err
	}
	remaining := int64(64 << 20)
	cache := map[string]*adaptiveContent{}
	for _, a := range artifacts {
		if a.Content == nil || a.Content.Error != "" {
			continue
		}
		path := adaptiveFileLocator(a.Value)
		current, seen := cache[path]
		if !seen {
			current = snapshotAdaptiveContent(ctx, a.Value, &remaining)
			cache[path] = current
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if current == nil || current.Error != "" || current.SHA256 != a.Content.SHA256 {
			return errAdaptiveContentChanged
		}
	}
	return nil
}

// Regular managed files are size-bounded; check cancellation between reads too.
type adaptiveContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r adaptiveContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
