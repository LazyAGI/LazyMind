package academic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/asyncjob"
	"lazymind/core/capability"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
)

type bibliographyMode string

const bibliographySaveOnly bibliographyMode = "save_only"

// An unknown or null mode must not accidentally enable online processing.
func (m *bibliographyMode) UnmarshalJSON(raw []byte) error {
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil ||
		(*value != "" && *value != string(bibliographySaveOnly)) || (*m != "" && *value != string(*m)) {
		return errors.New("invalid bibliography_mode")
	}
	*m = bibliographyMode(*value)
	return nil
}

// Historical bibliography batches wrote background_enrichment=false even
// though they queued enrichment. Only a new, explicit mode opts out.
func isSaveOnlyBibliography(b orm.PaperImportBatch) bool {
	if b.EntryType != "bibliography" {
		return false
	}
	var policy struct {
		Mode string `json:"bibliography_mode"`
	}
	return json.Unmarshal(b.PolicySnapshotJSON, &policy) == nil && policy.Mode == string(bibliographySaveOnly)
}

// The policy flag identifies metadata-first DOI imports without changing old
// link-import batches that already carry verified download candidates.
func isMetadataEnrichmentBatch(b orm.PaperImportBatch) bool {
	if b.EntryType == "bibliography" {
		return !isSaveOnlyBibliography(b)
	}
	if b.EntryType != "paper_link" && b.EntryType != "conversation_sources" {
		return false
	}
	var policy struct {
		BackgroundEnrichment bool `json:"background_enrichment"`
	}
	return json.Unmarshal(b.PolicySnapshotJSON, &policy) == nil && policy.BackgroundEnrichment
}

// Background enrichment must never restore a paper the user removed or merged.
// Call again inside the attachment publication transaction to close that race.
func checkEnrichmentMembership(tx *gorm.DB, b orm.PaperImportBatch, item orm.PaperImportItem) error {
	if !isMetadataEnrichmentBatch(b) {
		return nil
	}
	var entry orm.PaperLibraryEntry
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND academic_work_id=? AND removed_at IS NULL", b.TargetDatasetID, item.LibraryPaperID, item.AcademicWorkID).Take(&entry).Error; err != nil {
		return fmt.Errorf("题录已移除或合并，停止后台补全: %w", err)
	}
	if isLibraryPDFRequest(b) {
		return checkAcquisitionEntry(tx, b, item, entry)
	}
	return nil
}

func fillBibliographyMetadata(m paperlibrary.Metadata, in WorkInput) paperlibrary.Metadata {
	if m.Title == "" || m.Title == m.Identifiers.DOI || m.Title == m.Identifiers.Arxiv {
		m.Title = in.Title
	}
	if len(m.Authors) == 0 {
		m.Authors = in.Authors
	}
	if m.Venue == "" || m.Venue == "未标注" {
		m.Venue = in.Venue
	}
	if m.Year == 0 {
		m.Year = in.Year
	}
	if m.Abstract == "" {
		m.Abstract = in.Abstract
	}
	if m.CitationCount == nil {
		m.CitationCount = in.CitationCount
	}
	return m
}

// Metadata and PDF lookups are separate: a Crossref outage cannot prevent a
// DOI with already imported metadata from finding an available PDF.
func enrichBibliographyItem(ctx context.Context, job asyncjob.Job, b orm.PaperImportBatch, item *orm.PaperImportItem, caller doc.DatasetCatalogCaller) error {
	var saved savedImportCandidate
	if err := json.Unmarshal(item.SelectedCandidateJSON, &saved); err != nil {
		return err
	}
	if saved.URL != "" {
		return nil
	} // Durable candidate receipt survives retries.
	// Preserve source-selection keys used by conversation import history.
	snapshot := func(fields map[string]any) json.RawMessage {
		saved := map[string]any{}
		_ = json.Unmarshal(item.PresenceSnapshotJSON, &saved)
		for key, value := range fields {
			saved[key] = value
		}
		return marshal(saved)
	}
	var entry orm.PaperLibraryEntry
	var work orm.AcademicWork
	db := store.DB().WithContext(ctx)
	if err := db.Where("dataset_id=? AND id=? AND removed_at IS NULL", b.TargetDatasetID, item.LibraryPaperID).Take(&entry).Error; err != nil {
		return err
	}
	if isLibraryPDFRequest(b) {
		if entry.AcademicWorkID != item.AcademicWorkID {
			return paperlibrary.ErrConflict
		}
		if err := checkAcquisitionEntry(db, b, *item, entry); err != nil {
			return err
		}
	}
	if err := db.Where("id=?", item.AcademicWorkID).Take(&work).Error; err != nil {
		return err
	}
	m, err := paperlibrary.EffectiveMetadata(db, entry, work)
	if err != nil {
		return err
	}
	published := saved.Requested != nil && publicationRequested(*saved.Requested)
	version := firstNonEmpty(saved.Version, entry.ArxivVersion)
	identifier := m.Identifiers.DOI
	if m.Identifiers.Arxiv != "" && !published {
		identifier = "arXiv:" + m.Identifiers.Arxiv + version
	}
	if identifier == "" {
		venue := m.Venue
		if venue == "未标注" {
			venue = ""
		}
		matchedWork, err := resolveSelectedTitle(ctx, caller.UserID, capability.PaperSelection{Title: m.Title, Authors: m.Authors, Year: m.Year, Venue: venue})
		if err != nil {
			return err
		}
		if isLibraryPDFRequest(b) {
			if err := authorizeLibraryPDFWorker(ctx, b); err != nil {
				return err
			}
		}
		// Resolve a discovered identity only while the imported entry is unchanged.
		err = db.Transaction(func(tx *gorm.DB) error {
			if _, err := lockSourceTarget(ctx, tx, caller, b.TargetDatasetID); err != nil {
				return err
			}
			if err := sourceJobFence(tx, job, b.ID); err != nil {
				return err
			}
			if err := checkEnrichmentMembership(tx, b, *item); err != nil {
				return err
			}
			var current orm.PaperLibraryEntry
			if err := tx.Where("dataset_id=? AND id=? AND revision=?", b.TargetDatasetID, entry.ID, entry.Revision).Take(&current).Error; err != nil {
				return errors.New("题录已变更，请重试补全")
			}
			matched, _, err := findOrCreateWork(ctx, tx, matchedWork)
			if err != nil {
				return err
			}
			var duplicates int64
			if err := tx.Model(&orm.PaperLibraryEntry{}).Where("dataset_id=? AND academic_work_id=? AND id<>?", b.TargetDatasetID, matched.ID, entry.ID).Count(&duplicates).Error; err != nil {
				return err
			}
			if duplicates > 0 {
				return errors.New("题录已保存；匹配到库中已有文献，请核对重复项后合并")
			}
			// Personal marks follow the work ID, not the library entry. Preserve
			// every reader in this dataset, including an explicit unread/unstarred
			// choice already made on the resolved work. Keep the source intact
			// for other references to it. Roll back together with the item.
			if current.AcademicWorkID != matched.ID {
				if err := tx.Exec(`INSERT INTO academic_user_paper_states
 (user_id, dataset_id, paper_id, is_important, reading_status, updated_at)
 SELECT user_id, dataset_id, ?, is_important, reading_status, updated_at
 FROM academic_user_paper_states WHERE dataset_id = ? AND paper_id = ?
 ON CONFLICT (user_id, dataset_id, paper_id) DO NOTHING`, matched.ID, current.DatasetID, current.AcademicWorkID).Error; err != nil {
					return err
				}
			}
			m.Identifiers.DOI, m.Identifiers.Arxiv = matchedWork.DOI, matchedWork.ArxivID
			m = fillBibliographyMetadata(m, matchedWork)
			if err := tx.Model(&current).Updates(map[string]any{"academic_work_id": matched.ID, "metadata_json": confirmedMetadata(m), "revision": gorm.Expr("revision + 1"), "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
			changes := map[string]any{"academic_work_id": matched.ID}
			if isLibraryPDFRequest(b) {
				if err := advanceAcquisitionRevision(item, entry.Revision+1); err != nil {
					return err
				}
				changes["presence_snapshot_json"] = item.PresenceSnapshotJSON
			}
			if err := tx.Model(&orm.PaperImportItem{}).Where("id=?", item.ID).Updates(changes).Error; err != nil {
				return err
			}
			item.AcademicWorkID = matched.ID
			return nil
		})
		if err != nil {
			return err
		}
		entry.Revision++
		identifier = matchedWork.DOI
		if matchedWork.ArxivID != "" && !published {
			identifier = "arXiv:" + matchedWork.ArxivID + version
		}
	}
	if err := sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"stage": "metadata"}); err != nil {
		return err
	}
	metadataCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	resolved, metadataErr := lookupPaperLinkMetadata(metadataCtx, identifier)
	cancel()
	if isLibraryPDFRequest(b) {
		if err := authorizeLibraryPDFWorker(ctx, b); err != nil {
			return err
		}
	}
	if metadataErr == nil {
		if paperlibrary.IdentityConflict(m.Identifiers, paperlibrary.Identifiers{DOI: resolved.DOI, Arxiv: resolved.ArxivID}) {
			return errors.New("在线元信息与题录标识不一致，未修改题录")
		}
		updated := fillBibliographyMetadata(m, resolved)
		if err := validateLibraryMetadata(&updated); err != nil {
			return err
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if _, err := lockSourceTarget(ctx, tx, caller, b.TargetDatasetID); err != nil {
				return err
			}
			if err := sourceJobFence(tx, job, b.ID); err != nil {
				return err
			}
			if err := checkEnrichmentMembership(tx, b, *item); err != nil {
				return err
			}
			// A printed arXiv stamp belongs to the copied entry only. Its work
			// intentionally has no identifier to reconstruct on the next read.
			metadata := confirmedMetadata(updated)
			if isCopyWork(entry) && entry.ArxivVersion != "" && updated.Identifiers.Arxiv != "" {
				metadata = privateCopyMetadata(updated)
			}
			// Do not overwrite edits made while the external request was running.
			write := tx.Model(&orm.PaperLibraryEntry{}).Where("dataset_id=? AND id=? AND revision=? AND removed_at IS NULL", b.TargetDatasetID, entry.ID, entry.Revision).Updates(map[string]any{"metadata_json": metadata, "revision": gorm.Expr("revision + 1"), "updated_at": time.Now().UTC()})
			if write.Error != nil {
				return write.Error
			}
			if isLibraryPDFRequest(b) {
				if write.RowsAffected != 1 {
					return paperlibrary.ErrConflict
				}
				if err := advanceAcquisitionRevision(item, entry.Revision+1); err != nil {
					return err
				}
			}
			return tx.Model(&orm.PaperImportItem{}).Where("id=?", item.ID).Update("presence_snapshot_json", snapshot(map[string]any{"metadata_provider": resolved.Provider, "retrieved_metadata": resolved, "original_metadata": m})).Error
		}); err != nil {
			return err
		}
	}
	if err := sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"stage": "pdf_lookup"}); err != nil {
		return err
	}
	var candidate FulltextCandidate
	var warnings []string
	if m.Identifiers.Arxiv != "" && !published {
		candidate = FulltextCandidate{URL: "https://arxiv.org/pdf/" + m.Identifiers.Arxiv + version, SourceProvider: "arxiv", Version: version, SourceType: "official_pdf", ExpectedMIME: "application/pdf"}
	} else {
		var found paperPDFLookup
		if published {
			found = lookupSelectedDOIPDF(ctx, caller.UserID, m.Identifiers.DOI, m.Title, saved.Requested)
		} else {
			found = lookupDOIPDF(ctx, m.Identifiers.DOI)
		}
		warnings = found.Warnings
		if found.Candidate != nil {
			candidate = *found.Candidate
		}
	}
	if metadataErr != nil {
		warnings = append(warnings, "元信息补全: "+metadataErr.Error())
	}
	if candidate.URL == "" && m.Identifiers.DOI != "" && !published {
		fallback := lookupAuthorPDF(ctx, caller.UserID, m)
		warnings = append(warnings, fallback.Warnings...)
		if fallback.Candidate != nil {
			candidate = *fallback.Candidate
		}
	}
	if candidate.URL == "" {
		return fmt.Errorf("题录已保存，但未找到可用 PDF，可手动上传或重试。%s", strings.Join(warnings, "; "))
	}
	item.SelectedCandidateJSON = marshal(savedImportCandidate{FulltextCandidate: candidate, Requested: saved.Requested})
	item.PresenceSnapshotJSON = snapshot(map[string]any{"metadata_provider": resolved.Provider, "retrieved_metadata": resolved, "original_metadata": m, "lookup_warnings": warnings})
	return sourceItemUpdate(ctx, job, b, item.ID, map[string]any{"selected_candidate_json": item.SelectedCandidateJSON, "stage": "acquire", "presence_snapshot_json": item.PresenceSnapshotJSON})
}

func bibliographyDiagnostics(b orm.PaperImportBatch, item orm.PaperImportItem) json.RawMessage {
	if !isMetadataEnrichmentBatch(b) {
		return json.RawMessage("{}")
	}
	var snapshot struct {
		Warnings []string `json:"lookup_warnings"`
	}
	_ = json.Unmarshal(item.PresenceSnapshotJSON, &snapshot)
	return marshal(map[string]string{"message": strings.Join(snapshot.Warnings, "; ")})
}
