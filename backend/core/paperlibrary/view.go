package paperlibrary

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"os"
	"strings"
	"sync"
)

type Counts struct {
	PaperCount         int64 `json:"paper_count"`
	PDFAttachmentCount int64 `json:"pdf_attachment_count"`
}
type View struct {
	Data        Data `json:"data"`
	CanWrite    bool `json:"can_write"`
	Active      bool `json:"active"`
	SummaryOnly bool `json:"summary_only,omitempty"`
	Counts
}

// Statistics never loads bibliographic text, notes, identities, or import history.
func Statistics(ctx context.Context, db *gorm.DB, datasets []string) (map[string]Counts, error) {
	result := map[string]Counts{}
	for _, dataset := range datasets {
		if err := EnsureLegacy(ctx, db, dataset); err != nil {
			return result, err
		}
		result[dataset] = Counts{}
	}
	if len(datasets) == 0 {
		return result, nil
	}
	var rows []struct {
		DatasetID          string
		PaperCount         int64
		PDFAttachmentCount int64
	}
	err := db.WithContext(ctx).Table("paper_library_entries e").Select("e.dataset_id, COUNT(DISTINCT e.id) AS paper_count, COUNT(DISTINCT CASE WHEN a.kind='pdf' AND d.id IS NOT NULL THEN d.id END) AS pdf_attachment_count").
		Joins("LEFT JOIN paper_library_attachments a ON a.dataset_id=e.dataset_id AND a.paper_id=e.id AND a.detached_at IS NULL").
		Joins("LEFT JOIN documents d ON d.id=a.document_id AND d.dataset_id=e.dataset_id AND d.deleted_at IS NULL").Where("e.dataset_id IN ? AND e.removed_at IS NULL", orm.StringIDSet(db, datasets)).Group("e.dataset_id").Scan(&rows).Error
	for _, row := range rows {
		result[row.DatasetID] = Counts{PaperCount: row.PaperCount, PDFAttachmentCount: row.PDFAttachmentCount}
	}
	return result, err
}

// Load reads only the requested entries and their children. Nil ids is an initial library read.
func Load(ctx context.Context, db *gorm.DB, dataset, user string, ids []string, includeFolders bool) (View, error) {
	return LoadWithOptions(ctx, db, dataset, user, ids, LoadOptions{IncludeFolders: includeFolders})
}

type LoadOptions struct {
	// DocumentID requests a reader view. It intersects ids with all live
	// memberships of this document and omits folders, archive and unrelated
	// extensions regardless of the other options. Empty preserves library mode.
	DocumentID     string
	IncludeFolders bool
	// OmitArchive skips only the immutable pre-normalization export. Live
	// auxiliary fields and any required first-time conversion are unaffected.
	OmitArchive bool
	// SummaryOnly is an opt-in list projection, never used for readers,
	// backups or mutation results. NoteIDs still identify every live note.
	// Fetch a full snapshot for content search, detail, edit and export.
	SummaryOnly bool
	// NoteSelection reads only entries and their bound notes and attachments.
	// Never accept nil IDs here; in normal library reads nil means everything.
	NoteSelection bool
}

func LoadWithOptions(ctx context.Context, db *gorm.DB, dataset, user string, ids []string, options LoadOptions) (View, error) {
	view := View{Data: EmptyData()}
	if options.NoteSelection && (len(ids) == 0 || options.DocumentID != "" || options.IncludeFolders || options.SummaryOnly) {
		return view, fmt.Errorf("invalid paper selection for notes")
	}
	if err := EnsureLegacy(ctx, db, dataset); err != nil {
		return view, err
	}
	// Legacy conversion can write. Only start the read snapshot after it has
	// finished, and respect a caller's transaction and pending writes.
	docByID := map[string]orm.Document{}
	read := func(tx *gorm.DB) error {
		var err error
		view, err = loadSnapshot(ctx, tx, dataset, user, ids, options, docByID)
		return err
	}
	var err error
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		err = read(db)
	} else {
		opts := &sql.TxOptions{ReadOnly: true}
		if db.Dialector.Name() == "postgres" {
			opts.Isolation = sql.LevelRepeatableRead
		}
		err = db.WithContext(ctx).Transaction(read, opts)
	}
	if err != nil {
		return view, err
	}
	// Do not hold our database connection across filesystem probes.
	availability, err := originalAvailability(ctx, docByID)
	if err != nil {
		return view, err
	}
	primaryByPaper := make(map[string]int, len(view.Data.Papers))
	pdfs := make(map[string]struct{}, len(docByID))
	for i := range view.Data.Attachments {
		a := &view.Data.Attachments[i]
		a.Available = a.ContentRef == "" || availability[a.ContentRef]
		if a.Kind != "pdf" {
			continue
		}
		if _, exists := docByID[a.ContentRef]; exists {
			pdfs[a.ContentRef] = struct{}{}
		}
		// An unavailable designated document is still the original. Only
		// legacy entries with no designation may use a readable fallback.
		if _, exists := primaryByPaper[a.PaperID]; a.IsPrimary || (!exists && a.ContentRef != "" && a.Available) {
			primaryByPaper[a.PaperID] = i
		}
	}
	for _, index := range primaryByPaper {
		view.Data.Attachments[index].IsPrimary = true
	}
	view.Counts = Counts{PaperCount: int64(len(view.Data.Papers)), PDFAttachmentCount: int64(len(pdfs))}
	return view, nil
}

func loadSnapshot(ctx context.Context, db *gorm.DB, dataset, user string, ids []string, options LoadOptions, docByID map[string]orm.Document) (View, error) {
	view := View{Data: EmptyData()}
	view.SummaryOnly = options.SummaryOnly && options.OmitArchive && options.DocumentID == "" && ids == nil
	if options.DocumentID == "" && !options.NoteSelection {
		if err := loadAuxiliary(ctx, db, dataset, &view.Data, options.OmitArchive, view.SummaryOnly); err != nil {
			return view, err
		}
	}
	// An attachment can come from a different provider than its confirmed
	// bibliography. Preserve that provenance before projecting typed fields.
	var auxiliary struct {
		Attachments []struct {
			ID              string `json:"id"`
			PaperID         string `json:"paperId"`
			Source          string `json:"source"`
			ProcessingError string `json:"processingError"`
		} `json:"attachments"`
	}
	if len(view.Data.Extra) > 0 {
		if err := json.Unmarshal(view.Data.Extra, &auxiliary); err != nil {
			return view, err
		}
	}
	attachmentSources := map[string]map[string]string{}
	attachmentErrors := map[string]string{}
	for _, attachment := range auxiliary.Attachments {
		attachmentErrors[attachment.ID] = attachment.ProcessingError
		if attachmentSources[attachment.PaperID] == nil {
			attachmentSources[attachment.PaperID] = map[string]string{}
		}
		attachmentSources[attachment.PaperID][attachment.ID] = attachment.Source
	}
	db = db.WithContext(ctx)
	query := db.Where("dataset_id=? AND removed_at IS NULL", dataset)
	if options.DocumentID != "" {
		// Resolve ownership in this read snapshot. A document may be attached
		// to several entries; never choose one arbitrarily for a note write.
		memberships := db.Table("paper_library_attachments a").Select("a.paper_id").
			Joins("JOIN documents d ON d.id=a.document_id AND d.dataset_id=a.dataset_id AND d.deleted_at IS NULL").
			Where("a.dataset_id=? AND a.document_id=? AND a.detached_at IS NULL", dataset, options.DocumentID)
		query = query.Where("id IN (?)", memberships)
	}
	if ids != nil {
		if len(ids) == 0 {
			return view, nil
		}
		query = query.Where("id IN ?", orm.StringIDSet(db, ids))
	}
	var entries []orm.PaperLibraryEntry
	if err := query.Select("id,academic_work_id,folder_id,tags_json,metadata_json,source,import_method,source_url,arxiv_version,revision").Order("created_at,id").Find(&entries).Error; err != nil {
		return view, err
	}
	if options.IncludeFolders && options.DocumentID == "" {
		var folders []orm.PaperLibraryFolder
		if err := db.Where("dataset_id=?", dataset).Order("created_at,id").Find(&folders).Error; err != nil {
			return view, err
		}
		for _, f := range folders {
			view.Data.Folders = append(view.Data.Folders, Folder{ID: f.ID, Name: f.Name, ParentID: Pointer(f.ParentID), Revision: f.Revision})
		}
	}
	if len(entries) == 0 {
		return view, nil
	}
	entryIDs, workIDs := make([]string, 0, len(entries)), make([]string, 0, len(entries))
	for _, e := range entries {
		entryIDs = append(entryIDs, e.ID)
		workIDs = append(workIDs, e.AcademicWorkID)
	}
	entryKeys, workKeys := orm.StringIDSet(db, entryIDs), orm.StringIDSet(db, workIDs)
	works := make([]orm.AcademicWork, 0, len(entries))
	var members []orm.PaperLibraryAttachment
	var notes []orm.PaperLibraryNote
	abstractColumn := "abstract"
	noteQuery := db.Where("dataset_id=? AND paper_id IN ?", dataset, entryKeys).Order("created_at,id")
	if view.SummaryOnly {
		// Only presence matters for completeness. Preserve the empty/nonempty
		// distinction through mergeMetadata (including explicit local clears),
		// without transferring every full abstract. Never emit this marker.
		abstractColumn = "CASE WHEN abstract <> '' THEN '1' ELSE '' END AS abstract"
		noteQuery = noteQuery.Select("id,paper_id")
	}
	for _, q := range []*gorm.DB{
		db.Select("id,canonical_title,authors_json,publication_year,venue,"+abstractColumn+",doi_normalized,arxiv_id_base,metadata_provenance_json").Where("id IN ?", workKeys).Find(&works),
		db.Select("id,paper_id,document_id,import_item_id,kind,name,source_url,is_primary,created_at").Where("dataset_id=? AND paper_id IN ? AND detached_at IS NULL", dataset, entryKeys).Order("created_at,id").Find(&members),
		noteQuery.Find(&notes),
	} {
		if q.Error != nil {
			return view, q.Error
		}
	}
	if options.DocumentID != "" {
		var err error
		view.Data.Extra, err = readerAnnotations(db, dataset, entryIDs, members)
		if err != nil {
			return view, err
		}
	}
	workByID := make(map[string]*orm.AcademicWork, len(works))
	for i := range works {
		workByID[works[i].ID] = &works[i]
	}
	states := map[string]orm.AcademicUserPaperState{}
	if user != "" {
		var rows []orm.AcademicUserPaperState
		if err := db.Select("paper_id,is_important,reading_status").Where("user_id=? AND dataset_id=? AND paper_id IN ?", user, dataset, workKeys).Find(&rows).Error; err != nil {
			return view, err
		}
		for _, m := range rows {
			states[m.PaperID] = m
		}
	}
	documents, itemIDs := make([]string, 0, len(members)), []string{}
	// Members are ordered by creation time and ID. Resolve the designation
	// before joining live documents so even a deleted row reserves its role.
	designated := make(map[string]string, len(entries))
	for i := range members {
		a := &members[i]
		if a.Kind == "pdf" && a.IsPrimary {
			if _, exists := designated[a.PaperID]; exists {
				a.IsPrimary = false
			} else {
				designated[a.PaperID] = a.ID
			}
		}
		if a.DocumentID != "" {
			documents = append(documents, a.DocumentID)
		}
		if a.ImportItemID != "" {
			itemIDs = append(itemIDs, a.ImportItemID)
		}
	}
	linkByID := map[string]orm.AcademicWorkDocument{}
	stateByID := map[string]orm.AcademicDocumentState{}
	if len(documents) > 0 {
		documentKeys := orm.StringIDSet(db, documents)
		docs := make([]orm.Document, 0, len(documents))
		links := make([]orm.AcademicWorkDocument, 0, len(documents))
		var states []orm.AcademicDocumentState
		for _, q := range []*gorm.DB{
			db.Select("id,ext").Where("dataset_id=? AND id IN ? AND deleted_at IS NULL", dataset, documentKeys).Find(&docs),
			db.Select("document_id,academic_work_id,source_provider,source_version,source_locator,content_sha256").Where("dataset_id=? AND document_id IN ?", dataset, documentKeys).Find(&links),
			db.Select("document_id,metadata_json,kind,status,manual,revision,paper_id,error").Where("dataset_id=? AND document_id IN ?", dataset, documentKeys).Find(&states),
		} {
			if q.Error != nil {
				return view, q.Error
			}
		}
		for _, d := range docs {
			docByID[d.ID] = d
		}
		linkByID = make(map[string]orm.AcademicWorkDocument, len(links))
		stateByID = make(map[string]orm.AcademicDocumentState, len(states))
		for _, l := range links {
			linkByID[l.DocumentID] = l
		}
		for _, s := range states {
			stateByID[s.DocumentID] = s
		}
	}
	origins := map[string]orm.PaperImportBatch{}
	if len(itemIDs) > 0 {
		var rows []struct {
			ItemID string
			orm.PaperImportBatch
		}
		if err := db.Table("paper_import_items i").Select("i.id AS item_id,b.entry_type,b.policy_snapshot_json").Joins("JOIN paper_import_batches b ON b.id=i.batch_id").Where("i.id IN ? AND b.target_dataset_id=?", orm.StringIDSet(db, itemIDs), dataset).Scan(&rows).Error; err != nil {
			return view, err
		}
		for _, r := range rows {
			origins[r.ItemID] = r.PaperImportBatch
		}
	}
	metadataDocuments := make([]documentSource, 0, len(documents))
	for _, member := range members {
		if id, ok := designated[member.PaperID]; member.Kind != "pdf" || (ok && member.ID != id) {
			continue
		}
		if _, exists := docByID[member.DocumentID]; !exists {
			continue
		}
		link, state := linkByID[member.DocumentID], stateByID[member.DocumentID]
		metadataDocuments = append(metadataDocuments, documentSource{
			PaperID: member.PaperID, DocumentID: member.DocumentID,
			LinkedWorkID: link.AcademicWorkID, StateWorkID: state.PaperID,
			Kind: state.Kind, Status: state.Status, MetadataJSON: orm.RawJSON(state.MetadataJSON),
			SourceProvider: link.SourceProvider, SourceVersion: link.SourceVersion,
		})
	}
	metadataSources, err := metadataFromSources(db, dataset, entries, metadataDocuments)
	if err != nil {
		return view, err
	}
	view.Data.Papers = make([]Paper, 0, len(entries))
	view.Data.Attachments = make([]Attachment, 0, len(members))
	if !view.SummaryOnly {
		view.Data.Notes = make([]Note, 0, len(notes))
	}
	paperByID := make(map[string]*Paper, len(entries))
	for _, e := range entries {
		work, exists := workByID[e.AcademicWorkID]
		if !exists {
			return view, fmt.Errorf("paper %s has no scholarly identity", e.ID)
		}
		metadata, err := mergeMetadata(e, *work, metadataSources[e.ID])
		if err != nil {
			return view, err
		}
		incomplete := metadata.Title == "" || len(metadata.Authors) == 0
		if e.ImportMethod == "upload" {
			incomplete = incomplete || metadata.Year == 0 || metadata.Venue == "" || metadata.Abstract == ""
		}
		// Apply source priority and local overrides before deciding whether
		// the bibliography is complete. Trimming earlier changes filters.
		if view.SummaryOnly {
			metadata.Abstract = ""
		}
		p := Paper{ID: e.ID, AcademicWorkID: e.AcademicWorkID, Revision: e.Revision, Metadata: metadata, FolderID: Pointer(e.FolderID), Status: states[e.AcademicWorkID].ReadingStatus, Tags: []string{}, Important: states[e.AcademicWorkID].IsImportant, Source: e.Source, ImportMethod: e.ImportMethod, SourceURL: e.SourceURL, ArxivVersion: e.ArxivVersion, Parse: "unknown", AttachmentIDs: []string{}, NoteIDs: []string{}, Incomplete: incomplete}
		if p.Status == "" {
			p.Status = "unread"
		}
		var origin struct {
			Private bool `json:"legacy_private_identity"`
		}
		if string(work.ProvenanceJSON) != "{}" {
			if err = json.Unmarshal(work.ProvenanceJSON, &origin); err != nil {
				return view, err
			}
		}
		if origin.Private {
			p.AssociationConflict = "既有题录标识符与其他条目重合，原始题录已保留，请核对"
		}
		if string(e.TagsJSON) != "[]" {
			if err = json.Unmarshal(e.TagsJSON, &p.Tags); err != nil {
				return view, err
			}
		}
		if p.Tags == nil {
			p.Tags = []string{}
		}
		view.Data.Papers = append(view.Data.Papers, p)
	}
	for i := range view.Data.Papers {
		p := &view.Data.Papers[i]
		paperByID[p.ID] = p
	}
	for _, a := range members {
		p := paperByID[a.PaperID]
		if p == nil {
			continue
		}
		link := linkByID[a.DocumentID]
		source := defaultText(attachmentSources[a.PaperID][a.ID], defaultText(link.SourceProvider, p.Source))
		attachment := Attachment{ProcessingError: attachmentErrors[a.ID], ID: a.ID, PaperID: a.PaperID, Name: a.Name, Kind: a.Kind, ContentRef: a.DocumentID, Source: source, SourceProvider: link.SourceProvider, SourceVersion: link.SourceVersion, SourceURL: link.SourceLocator, ContentHash: link.ContentSHA256, IsPrimary: a.IsPrimary, AddedAt: a.CreatedAt}
		if link.SourceProvider == "upload" {
			attachment.ImportMethod = "upload"
		}
		if attachment.SourceURL == "" {
			attachment.SourceURL = a.SourceURL
		}
		if origin, ok := origins[a.ImportItemID]; ok {
			attachment.ImportMethod = ImportMethod(origin.EntryType)
			var policy struct {
				ExpansionID      string `json:"expansion_id"`
				ExpansionVersion int64  `json:"expansion_version"`
			}
			if err := json.Unmarshal(origin.PolicySnapshotJSON, &policy); err != nil {
				return view, err
			}
			attachment.ExpansionID, attachment.ExpansionVersion = policy.ExpansionID, policy.ExpansionVersion
		}
		p.AttachmentIDs = append(p.AttachmentIDs, a.ID)
		if state, ok := stateByID[a.DocumentID]; ok {
			attachment.AcademicState = &AcademicState{DocumentID: state.DocumentID, Kind: state.Kind, Status: state.Status, PaperID: state.PaperID, Revision: state.Revision, Manual: state.Manual, Error: state.Error}
			if state.Status == "pending" || state.Status == "processing" {
				view.Active = true
			}
			if state.PaperID != "" && state.PaperID != p.AcademicWorkID {
				p.AssociationConflict = "附件识别结果与已确认题录不同，请核对"
			}
		}
		view.Data.Attachments = append(view.Data.Attachments, attachment)
	}
	for _, n := range notes {
		if p := paperByID[n.PaperID]; p != nil {
			p.NoteIDs = append(p.NoteIDs, n.ID)
			if view.SummaryOnly {
				continue
			}
			var source *NoteSource
			if len(n.SourceJSON) > 0 && n.SourceJSON != "null" && n.SourceJSON != "{}" {
				if err := json.Unmarshal([]byte(n.SourceJSON), &source); err != nil {
					return view, fmt.Errorf("decode note %s source: %w", n.ID, err)
				}
			}
			view.Data.Notes = append(view.Data.Notes, Note{ID: n.ID, PaperID: n.PaperID, Title: n.Title, Content: n.Content, Kind: n.Kind, Source: source, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
		}
	}
	return view, nil
}

// OriginalAvailable distinguishes retained bibliography/document identities from
// a usable original. Missing, malformed, non-regular and symlink files cannot
// satisfy import presence or enable a reader action.
func OriginalAvailable(document orm.Document) bool {
	var original struct {
		StoredPath string `json:"stored_path"`
	}
	if document.DeletedAt != nil || json.Unmarshal(document.Ext, &original) != nil || strings.TrimSpace(original.StoredPath) == "" {
		return false
	}
	info, err := os.Lstat(original.StoredPath)
	return err == nil && info.Mode().IsRegular()
}

// Bound filesystem probes while keeping availability request-scoped: deleted or
// replaced originals must never remain readable through a stale process cache.
func originalAvailability(ctx context.Context, documents map[string]orm.Document) (map[string]bool, error) {
	result := make(map[string]bool, len(documents))
	jobs := make(chan orm.Document)
	var workers sync.WaitGroup
	var mu sync.Mutex
	for i := 0; i < min(4, len(documents)); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for document := range jobs {
				if ctx.Err() != nil {
					continue
				}
				available := OriginalAvailable(document)
				mu.Lock()
				result[document.ID] = available
				mu.Unlock()
			}
		}()
	}
	for _, document := range documents {
		if ctx.Err() != nil {
			break
		}
		select {
		case jobs <- document:
		case <-ctx.Done():
		}
	}
	close(jobs)
	workers.Wait()
	return result, ctx.Err()
}
