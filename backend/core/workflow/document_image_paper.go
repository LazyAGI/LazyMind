package workflow

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/document"
	workflowstore "lazymind/core/workflow/store"
)

// Paper publication addresses SVGs by their content hash, while F4 registers
// them as analysis_chart artifacts rather than a Writer media library. Bind
// only those hashes to the current session's authorized, effective originals.
func addPaperChartImageSources(ctx context.Context, target *documentActionContext, artifacts []workflowstore.Artifact, add func(string, imageExportSource)) {
	if target.session.WorkflowID != "paper-writing" {
		return
	}
	for _, artifact := range artifacts {
		if artifact.SlotID != "analysis_chart" || artifact.Validity != "effective" || !artifact.Selected {
			continue
		}
		var carrier struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		}
		if json.Unmarshal(document.ArtifactData(artifact.Value), &carrier) != nil || strings.ToLower(filepath.Ext(carrier.Path)) != ".svg" {
			continue
		}
		data, err := doc.ReadDocumentImage(ctx, carrier.Path, target.owner, maxExportImageBytes)
		if err != nil || imageFileExtension(data) != ".svg" {
			continue
		}
		digest := imageExportHash(data)
		if carrier.SHA256 != "" && !strings.EqualFold(strings.TrimPrefix(carrier.SHA256, "sha256:"), digest) {
			continue
		}
		add("/static-files/paper-charts/"+digest+".svg", imageExportSource{
			Source: carrier.Path, Local: true, ExpectedHash: digest,
		})
	}
}

// Use the manuscript's producing attempt for its published charts and uploaded
// media. The currently selected analysis pool may belong to a later redraw.
func addPaperManuscriptImageSources(ctx context.Context, target *documentActionContext, refs []imageReference, library map[string]imageExportSource) error {
	const chartsPrefix = "/static-files/paper-charts/"
	const mediaPrefix = "/static-files/paper-media/"
	slot := paperPackagePoolSlot(target.artifact.SlotID)
	if target.session.WorkflowID != "paper-writing" || slot == "" {
		return nil
	}
	wanted := map[string]bool{}
	for _, ref := range refs {
		key := imageReferenceKey(ref.Source)
		if _, found := library[key]; !found && (strings.HasPrefix(key, chartsPrefix) || strings.HasPrefix(key, mediaPrefix)) {
			wanted[key] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	query := target.db.WithContext(ctx).Where("session_id = ? AND slot_id = ? AND change_source IN ?",
		target.session.ID, slot, []string{"ai", "host"})
	if target.artifact.ProducerAttemptID != "" {
		query = query.Where("producer_attempt_id = ?", target.artifact.ProducerAttemptID)
	} else if target.artifact.StepID != "" && target.artifact.Attempt > 0 {
		query = query.Where("step_id = ? AND attempt = ?", target.artifact.StepID, target.artifact.Attempt)
	} else {
		return nil
	}
	var revision orm.WorkflowSlotRevision
	if err := query.Order("revision DESC").First(&revision).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	stored, err := controlstore.ResolveValue(target.db.WithContext(ctx), revision)
	if err != nil {
		return nil
	}
	raw, err := document.ReadArtifactValue(stored)
	if err != nil {
		return nil
	}
	type materialRef struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	var pool struct {
		Current   map[string]materialRef `json:"current"`
		Materials []struct {
			materialRef
			Kind    string          `json:"kind"`
			Content json.RawMessage `json:"content"`
		} `json:"materials"`
	}
	if json.Unmarshal(document.ArtifactData(raw), &pool) != nil {
		return nil
	}
	bind := func(uri, digest string) {
		if wanted[uri] {
			library[uri] = imageExportSource{Source: uri, Local: true, ExpectedHash: digest}
		}
	}
	for _, material := range pool.Materials {
		selected, found := pool.Current[material.Kind]
		if !found || selected != material.materialRef {
			continue
		}
		switch material.Kind {
		case "charts":
			var charts []struct {
				SVG string `json:"svg"`
			}
			if json.Unmarshal(material.Content, &charts) == nil {
				for _, chart := range charts {
					digest := imageExportHash([]byte(chart.SVG))
					bind(chartsPrefix+digest+".svg", digest)
				}
			}
		case "media_assets":
			var media struct {
				Assets map[string]imageLibraryAsset `json:"assets"`
			}
			if json.Unmarshal(material.Content, &media) == nil {
				for _, asset := range media.Assets {
					digest := strings.ToLower(asset.Meta.SHA256)
					if _, err := hex.DecodeString(digest); len(digest) == 64 && err == nil &&
						strings.HasPrefix(asset.URI, mediaPrefix) && path.Clean(asset.URI) == asset.URI {
						bind(asset.URI, digest)
					}
				}
			}
		}
	}
	return nil
}
