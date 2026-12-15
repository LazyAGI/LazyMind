package academic

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"lazymind/core/academic/arxivsource"
	"lazymind/core/common/orm"
	"lazymind/core/paperlibrary"
)

func isCopyWork(row orm.PaperLibraryEntry) bool {
	return row.ImportMethod == "upload" && row.AcademicWorkID == uuid.NewSHA1(uuid.NameSpaceOID, []byte("library-paper:"+row.DatasetID+":"+row.ID)).String()
}

func privateCopyMetadata(m paperlibrary.Metadata) json.RawMessage {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(confirmedMetadata(m), &fields)
	fields["identifiers"] = marshal(m.Identifiers)
	return marshal(fields)
}

// A printed stamp is useful local evidence, never authority to claim a shared
// identifier. Keep the immutable work ID used for notes, stars and reading.
func publishCopyIdentity(tx *gorm.DB, in bibliographyCompletionInput, row *orm.PaperLibraryEntry, work orm.AcademicWork, m *paperlibrary.Metadata, stamp string, extracted WorkInput) error {
	if !isCopyWork(*row) || work.ID != row.AcademicWorkID || work.DOINormalized != "" || work.ArxivIDBase != "" || row.ArxivVersion != "" || m.Identifiers != (paperlibrary.Identifiers{}) || m.TitleSource != paperlibrary.MetadataSourcePDF || m.Title != extracted.Title {
		return nil
	}
	id, err := arxivsource.Parse(stamp)
	if err != nil || id.Version == "" || id.ID() != stamp {
		return nil
	}
	if extracted.ArxivID != "" {
		reported, e := arxivsource.Parse(extracted.ArxivID)
		if e != nil || reported.BaseID != id.BaseID || reported.Version != "" && reported.Version != id.Version {
			return nil
		}
	}
	if doi := NormalizeDOI(extracted.DOI); strings.HasPrefix(doi, "10.48550/arxiv.") && doi != "10.48550/arxiv."+id.BaseID {
		return nil
	}
	var other int64
	if err := tx.Model(&orm.PaperLibraryEntry{}).Where("academic_work_id=? AND (dataset_id<>? OR id<>?)", work.ID, row.DatasetID, row.ID).Count(&other).Error; err != nil {
		return err
	}
	if other > 0 {
		return nil
	}
	if err := tx.Model(&orm.AcademicWorkDocument{}).Where("academic_work_id=? AND (dataset_id<>? OR document_id<>?)", work.ID, row.DatasetID, in.DocumentID).Count(&other).Error; err != nil {
		return err
	}
	if other > 0 {
		return nil
	}
	now := time.Now().UTC()
	saved := tx.Model(&orm.AcademicWorkDocument{}).Where("dataset_id=? AND document_id=? AND academic_work_id=? AND source_provider='upload' AND source_version='' AND content_sha256=?", row.DatasetID, in.DocumentID, work.ID, in.CopySHA256).
		Updates(map[string]any{"source_version": id.Version, "updated_at": now})
	if saved.Error != nil {
		return saved.Error
	}
	if saved.RowsAffected != 1 {
		return nil
	}
	// Do not populate the shared title/byline/year matching key. The draft's
	// title was just a filename, so the visible canonical title can be repaired.
	saved = tx.Model(&orm.AcademicWork{}).Where("id=? AND canonical_title=? AND doi_normalized='' AND arxiv_id_base=''", work.ID, work.CanonicalTitle).
		Updates(map[string]any{"canonical_title": m.Title, "normalized_title": "", "authors_json": marshal(m.Authors), "publication_year": m.Year, "updated_at": now})
	if saved.Error != nil {
		return saved.Error
	}
	if saved.RowsAffected != 1 {
		return errors.New("private paper identity changed")
	}
	m.Identifiers.Arxiv = id.BaseID
	row.ArxivVersion = id.Version
	return nil
}

// Match only this library's live copied PDF. A public work lookup must never
// inherit the local identifier, attachment, user state, or model metadata.
func printedCopyPresence(tx *gorm.DB, dataset, arxiv, version, title string) (PresenceDocument, string, error) {
	var empty PresenceDocument
	if arxiv == "" || title == "" || dataset == "" {
		return empty, "", nil
	}
	id, err := arxivsource.Parse(arxiv)
	if err != nil || id.Version != "" && version != "" && id.Version != version {
		return empty, "", nil
	}
	version = firstNonEmpty(version, id.Version)
	var rows []struct {
		PaperID, DocumentID, DocumentName, SourceVersion, ContentHash, Title string
		Ext                                                                  []byte
	}
	q := tx.Table("paper_library_entries e").
		Select("e.id AS paper_id, d.id AS document_id, d.display_name AS document_name,l.source_version,l.content_sha256 AS content_hash, e.metadata_json ->> 'title' AS title,d.ext").
		Joins("JOIN paper_library_attachments a ON a.dataset_id=e.dataset_id AND a.paper_id=e.id AND a.detached_at IS NULL AND a.is_primary").
		Joins("JOIN documents d ON d.dataset_id=a.dataset_id AND d.id=a.document_id AND d.deleted_at IS NULL").
		Joins("JOIN academic_work_documents l ON l.dataset_id=d.dataset_id AND l.document_id=d.id AND l.academic_work_id=e.academic_work_id AND l.source_provider='upload' AND l.source_version=e.arxiv_version").
		Joins("JOIN paper_import_items i ON i.id=a.import_item_id AND i.document_id=d.id AND i.stage='original_saved' AND i.content_sha256=l.content_sha256").
		Where("e.dataset_id=? AND e.removed_at IS NULL AND e.arxiv_version<>'' AND e.metadata_json -> 'identifiers' ->> 'arxiv'=?", dataset, id.BaseID)
	if version != "" {
		q = q.Where("e.arxiv_version=?", version)
	}
	if err := q.Limit(2).Scan(&rows).Error; err != nil {
		return empty, "", err
	}
	if len(rows) != 1 {
		return empty, "", nil
	} // never guess among deliberate independent imports
	row := rows[0]
	file := orm.Document{Ext: row.Ext}
	if NormalizeTitle(title) == "" || NormalizeTitle(row.Title) != NormalizeTitle(title) || row.ContentHash == "" || !paperlibrary.OriginalAvailable(file) || documentFileHash(file) != row.ContentHash {
		return empty, "", nil
	}
	return PresenceDocument{DatasetID: dataset, DocumentID: row.DocumentID, DocumentName: row.DocumentName, SourceProvider: "upload", SourceVersion: row.SourceVersion, ContentSHA256: row.ContentHash}, row.PaperID, nil
}
