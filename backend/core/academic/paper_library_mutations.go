package academic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

func validateLibraryMetadata(m *paperlibrary.Metadata) error {
	m.Title = strings.TrimSpace(m.Title)
	m.Authors = paperlibrary.TrimAuthors(m.Authors)
	m.Identifiers.DOI = NormalizeDOI(m.Identifiers.DOI)
	rawArxiv := strings.TrimSpace(m.Identifiers.Arxiv)
	m.Identifiers.Arxiv, _ = NormalizeArxivID(rawArxiv)
	if (m.Identifiers.DOI != "" && doiPattern.FindString(m.Identifiers.DOI) != m.Identifiers.DOI) || (rawArxiv != "" && m.Identifiers.Arxiv == "") {
		return invalidLibraryMutation("INVALID_PAPER_LIBRARY", "DOI 或 arXiv 标识符无效")
	}
	if m.Title == "" || len(m.Title) > 4096 || len(m.Abstract) > 2<<20 || len(m.Authors) > paperlibrary.MaxMetadataAuthors || len(m.Venue) > 4096 || m.Year < 0 || m.Year > 10000 || len(m.Identifiers.DOI) > 512 || len(m.Identifiers.Arxiv) > 64 || m.CitationCount != nil && *m.CitationCount < 0 {
		return invalidLibraryMutation("INVALID_PAPER_LIBRARY", "论文题录字段无效或过长")
	}
	for _, a := range m.Authors {
		if len(a) > 2048 {
			return invalidLibraryMutation("INVALID_PAPER_LIBRARY", "作者姓名过长")
		}
	}
	return nil
}
func resolveLibraryWork(ctx context.Context, tx *gorm.DB, dataset, id string, m paperlibrary.Metadata) (orm.AcademicWork, error) {
	input := WorkInput{Title: m.Title, Authors: m.Authors, Year: m.Year, Venue: m.Venue, Abstract: m.Abstract, DOI: m.Identifiers.DOI, ArxivID: m.Identifiers.Arxiv}
	if err := normalizeWorkIdentifiers(&input); err != nil {
		return orm.AcademicWork{}, invalidLibraryMutation("PAPER_IDENTITY_CONFLICT", err.Error())
	}
	if input.DOI != "" || input.ArxivID != "" {
		if tx.Dialector.Name() == "postgres" {
			keys := []string{}
			if input.DOI != "" {
				keys = append(keys, "doi:"+input.DOI)
			}
			if input.ArxivID != "" {
				keys = append(keys, "arxiv:"+input.ArxivID)
			}
			sort.Strings(keys)
			for _, key := range keys {
				if e := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", "academic-library-identity:"+key).Error; e != nil {
					return orm.AcademicWork{}, e
				}
			}
		}
		// Existing public bibliography is not enriched from a local correction.
		var candidates []orm.AcademicWork
		q := tx.Where("doi_normalized=? AND doi_normalized<>''", input.DOI)
		if input.ArxivID != "" {
			q = q.Or("arxiv_id_base=?", input.ArxivID)
		}
		if e := q.Limit(2).Find(&candidates).Error; e != nil {
			return orm.AcademicWork{}, e
		}
		if len(candidates) > 1 {
			return orm.AcademicWork{}, invalidLibraryMutation("PAPER_IDENTITY_CONFLICT", "标识符对应多个既有论文身份，请核对 DOI 与 arXiv")
		}
		if len(candidates) == 1 {
			existing := candidates[0]
			input.Title, input.Year, input.Venue, input.Abstract = existing.CanonicalTitle, existing.PublicationYear, existing.Venue, existing.Abstract
			var existingAuthors []string
			if e := json.Unmarshal(existing.AuthorsJSON, &existingAuthors); e != nil {
				return existing, e
			}
			input.Authors = existingAuthors
		}
		work, _, err := findOrCreateWork(ctx, tx, input)
		if err != nil {
			return work, invalidLibraryMutation("PAPER_IDENTITY_CONFLICT", err.Error())
		}
		return work, nil
	}
	workID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("library-paper:"+dataset+":"+id)).String()
	work := orm.AcademicWork{ID: workID, CanonicalTitle: input.Title, NormalizedTitle: NormalizeTitle(input.Title), AuthorsJSON: marshal(input.Authors), PublicationYear: input.Year, Venue: input.Venue, Abstract: input.Abstract, ExternalIDsJSON: marshal(map[string]string{}), ProvenanceJSON: marshal(map[string]string{"source": "library"}), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if len(input.Authors) > 0 {
		work.FirstAuthorNormalized = normalizeAuthor(input.Authors[0])
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&work).Error; err != nil {
		return work, err
	}
	return work, tx.Where("id=?", workID).Take(&work).Error
}
func confirmedMetadata(m paperlibrary.Metadata) json.RawMessage {
	fields := map[string]any{"title": m.Title, "authors": m.Authors, "venue": m.Venue, "year": m.Year, "abstract": m.Abstract, "citationCount": m.CitationCount}
	if m.TitleSource != "" {
		fields["titleSource"] = m.TitleSource
	}
	if m.AuthorsSource != "" {
		fields["authorsSource"] = m.AuthorsSource
	}
	return marshal(fields)
}
func validateAttachedWork(tx *gorm.DB, dataset, paperID string, work orm.AcademicWork) error {
	var states []orm.AcademicDocumentState
	err := tx.Table("academic_document_states s").Select("s.*").Joins("JOIN paper_library_attachments a ON a.document_id=s.document_id AND a.dataset_id=s.dataset_id AND a.detached_at IS NULL").Where("a.dataset_id=? AND a.paper_id=? AND s.kind='paper'", dataset, paperID).Find(&states).Error
	if err != nil {
		return err
	}
	workIDs := []string{}
	for _, s := range states {
		if s.PaperID != "" {
			workIDs = append(workIDs, s.PaperID)
		}
	}
	var links []orm.AcademicWorkDocument
	if err = tx.Table("academic_work_documents l").Select("l.*").Joins("JOIN paper_library_attachments a ON a.document_id=l.document_id AND a.dataset_id=l.dataset_id AND a.detached_at IS NULL").Where("a.dataset_id=? AND a.paper_id=?", dataset, paperID).Find(&links).Error; err != nil {
		return err
	}
	for _, link := range links {
		workIDs = append(workIDs, link.AcademicWorkID)
	}
	if len(workIDs) == 0 {
		return nil
	}
	var works []orm.AcademicWork
	if err = tx.Where("id IN ?", workIDs).Find(&works).Error; err != nil {
		return err
	}
	for _, identified := range works {
		if paperlibrary.IdentityConflict(paperlibrary.WorkMetadata(work).Identifiers, paperlibrary.WorkMetadata(identified).Identifiers) {
			return invalidLibraryMutation("PAPER_IDENTITY_CONFLICT", "论文身份与已有附件不一致，请核对后再修改")
		}
	}
	return nil
}
func applyLibraryMetadata(ctx context.Context, tx *gorm.DB, row *orm.PaperLibraryEntry, metadata paperlibrary.Metadata) error {
	work, e := resolveLibraryWork(ctx, tx, row.DatasetID, row.ID, metadata)
	if e != nil {
		return e
	}
	if e = validateAttachedWork(tx, row.DatasetID, row.ID, work); e != nil {
		return e
	}
	var duplicates int64
	if e = tx.Model(&orm.PaperLibraryEntry{}).Where("dataset_id=? AND academic_work_id=? AND id<>?", row.DatasetID, work.ID, row.ID).Count(&duplicates).Error; e != nil {
		return e
	}
	if duplicates > 0 {
		return invalidLibraryMutation("PAPER_IDENTITY_CONFLICT", "论文集已有该论文，请核对后编辑已有条目")
	}

	if row.AcademicWorkID != work.ID {
		var members []orm.PaperLibraryAttachment
		if e = tx.Where("dataset_id=? AND paper_id=? AND document_id<>'' AND detached_at IS NULL", row.DatasetID, row.ID).Find(&members).Error; e != nil {
			return e
		}
		for _, member := range members {
			var link orm.AcademicWorkDocument
			if e = tx.Where("dataset_id=? AND document_id=?", row.DatasetID, member.DocumentID).Take(&link).Error; errors.Is(e, gorm.ErrRecordNotFound) {
				continue
			} else if e != nil {
				return e
			}
			link.AcademicWorkID = work.ID
			link.MatchMethod = "manual"
			link.UpdatedAt = time.Now().UTC()
			if e = saveDocumentWorkLink(tx, link); e != nil {
				return e
			}
			if e = tx.Model(&orm.AcademicDocumentState{}).Where("dataset_id=? AND document_id=?", row.DatasetID, member.DocumentID).Updates(map[string]any{"paper_id": work.ID, "manual": true, "revision": gorm.Expr("revision+1"), "updated_at": time.Now().UTC()}).Error; e != nil {
				return e
			}
		}
	}
	row.AcademicWorkID = work.ID
	row.MetadataJSON = confirmedMetadata(metadata)
	return nil
}
func PatchLibraryPaper(w http.ResponseWriter, r *http.Request) {
	dataset, canWrite, ok := libraryAccess(w, r, false)
	if !ok {
		return
	}
	var input struct {
		Revision            int64                  `json:"revision"`
		Metadata            *paperlibrary.Metadata `json:"metadata,omitempty"`
		Status              *string                `json:"status,omitempty"`
		StatusIfUnread      bool                   `json:"status_if_unread,omitempty"`
		Tags                *[]string              `json:"tags,omitempty"`
		PrimaryAttachmentID *string                `json:"primary_attachment_id,omitempty"`
	}
	if !parseJSON(r, &input) || input.Metadata == nil && input.Status == nil && input.Tags == nil && input.PrimaryAttachmentID == nil {
		replyError(w, 400, "INVALID_REQUEST", "修改字段不能为空")
		return
	}
	shared := input.Metadata != nil || input.Tags != nil || input.PrimaryAttachmentID != nil
	if shared && !canWrite {
		replyError(w, 403, "TARGET_DATASET_FORBIDDEN", "没有目标论文库的编辑权限")
		return
	}
	if shared && input.Revision < 1 {
		replyError(w, 400, "INVALID_REQUEST", "共享字段修改需要 revision")
		return
	}
	if input.PrimaryAttachmentID != nil && !paperlibrary.ValidID(*input.PrimaryAttachmentID) {
		replyError(w, 400, "INVALID_REQUEST", "主附件 ID 无效")
		return
	}
	if input.Metadata != nil {
		if err := validateLibraryMetadata(input.Metadata); err != nil {
			replyLibraryError(w, err)
			return
		}
	}
	if (input.Status != nil && *input.Status != "unread" && *input.Status != "reading" && *input.Status != "read") ||
		(input.StatusIfUnread && (input.Status == nil || *input.Status != "reading")) {
		replyError(w, 400, "INVALID_REQUEST", "阅读状态无效")
		return
	}
	if input.Tags != nil {
		if len(*input.Tags) > 100 {
			replyError(w, 400, "INVALID_REQUEST", "标签数量过多")
			return
		}
		for _, tag := range *input.Tags {
			if len(tag) > 255 {
				replyError(w, 400, "INVALID_REQUEST", "标签过长")
				return
			}
		}
	}
	id := mux.Vars(r)["library_paper_id"]
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var row orm.PaperLibraryEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND removed_at IS NULL", dataset, id).Take(&row).Error; err != nil {
			return err
		}
		if shared && row.Revision != input.Revision {
			return paperlibrary.ErrConflict
		}
		if input.Metadata != nil {
			if row.ImportMethod == "upload" {
				var work orm.AcademicWork
				if err := tx.Where("id=?", row.AcademicWorkID).Take(&work).Error; err != nil {
					return err
				}
				previous, err := paperlibrary.EffectiveMetadata(tx, row, work)
				if err != nil {
					return err
				}
				input.Metadata.TitleSource, input.Metadata.AuthorsSource = previous.TitleSource, previous.AuthorsSource
				if input.Metadata.Title != previous.Title {
					input.Metadata.TitleSource = paperlibrary.MetadataSourceManual
				}
				if !slices.Equal(input.Metadata.Authors, previous.Authors) {
					input.Metadata.AuthorsSource = paperlibrary.MetadataSourceManual
				}
			}
			if err := applyLibraryMetadata(r.Context(), tx, &row, *input.Metadata); err != nil {
				return err
			}
		}
		if input.Status != nil {
			state := orm.AcademicUserPaperState{UserID: store.UserID(r), DatasetID: dataset, PaperID: row.AcademicWorkID, ReadingStatus: *input.Status, UpdatedAt: time.Now().UTC()}
			conflict := clause.OnConflict{
				Columns:   []clause.Column{{Name: "user_id"}, {Name: "dataset_id"}, {Name: "paper_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"reading_status", "updated_at"}),
			}
			if input.StatusIfUnread {
				conflict.Where = clause.Where{Exprs: []clause.Expression{clause.Eq{Column: clause.Column{Table: state.TableName(), Name: "reading_status"}, Value: "unread"}}}
			}
			if err := tx.Clauses(conflict).Create(&state).Error; err != nil {
				return err
			}
		}
		if input.Tags != nil {
			if err := rememberPaperTags(tx, dataset, *input.Tags, row.TagsJSON); err != nil {
				return err
			}
			row.TagsJSON = marshal(*input.Tags)
		}
		if input.PrimaryAttachmentID != nil {
			var attachment orm.PaperLibraryAttachment
			if err := tx.Where("dataset_id=? AND paper_id=? AND id=? AND detached_at IS NULL AND kind='pdf' AND document_id<>''", dataset, id, *input.PrimaryAttachmentID).Take(&attachment).Error; err != nil {
				return err
			}
			var document orm.Document
			if err := tx.Where("dataset_id=? AND id=?", dataset, attachment.DocumentID).Take(&document).Error; err != nil {
				return err
			}
			if err := tx.Model(&orm.PaperLibraryAttachment{}).Where("dataset_id=? AND paper_id=? AND detached_at IS NULL", dataset, id).Updates(map[string]any{"is_primary": gorm.Expr("id = ?", attachment.ID), "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if shared {
			return paperlibrary.SaveEntry(tx, &row)
		}
		return nil
	})
	replyLibraryChanges(w, r, dataset, []string{id}, err)
}

// A note write only needs the local paper record and its notes. Do not make
// its response depend on document processing status or the LazyLLM database.
func replyLibraryNoteChanges(w http.ResponseWriter, r *http.Request, dataset, paperID string, err error) {
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	view, err := paperlibrary.Load(r.Context(), store.DB(), dataset, store.UserID(r), []string{paperID}, false)
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	common.ReplyJSON(w, libraryChanges{Data: view.Data})
}

type libraryTarget struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

func libraryTargets(input []libraryTarget) bool {
	if len(input) == 0 || len(input) > 500 {
		return false
	}
	seen := map[string]bool{}
	for _, v := range input {
		if !paperlibrary.ValidID(v.ID) || v.Revision < 1 || seen[v.ID] {
			return false
		}
		seen[v.ID] = true
	}
	sort.Slice(input, func(i, j int) bool { return input[i].ID < input[j].ID })
	return true
}
func MoveLibraryPapers(w http.ResponseWriter, r *http.Request)   { mutateLibraryPapers(w, r, false) }
func RemoveLibraryPapers(w http.ResponseWriter, r *http.Request) { mutateLibraryPapers(w, r, true) }
func mutateLibraryPapers(w http.ResponseWriter, r *http.Request, remove bool) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	var input struct {
		Items    []libraryTarget `json:"items"`
		FolderID *string         `json:"folder_id"`
		Source   json.RawMessage `json:"source_folder_id"`
	}
	if !parseJSON(r, &input) || !libraryTargets(input.Items) {
		replyError(w, 400, "INVALID_REQUEST", "请选择 1 至 500 篇论文并提供版本")
		return
	}
	if !remove && input.FolderID == nil {
		replyError(w, 400, "INVALID_REQUEST", "请指定目标目录")
		return
	}
	// An omitted source is legacy replacement. Reject explicit null rather
	// than accidentally interpreting an invalid scoped operation as a reset.
	var source *string
	if input.Source != nil && (remove || json.Unmarshal(input.Source, &source) != nil || source == nil || *source == "" && *input.FolderID == "") {
		replyError(w, 400, "INVALID_REQUEST", "请指定有效的来源和目标目录")
		return
	}
	target := ""
	if input.FolderID != nil {
		target = *input.FolderID
	}
	ids := []string{}
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if !remove {
			folders := []string{target}
			if source != nil && *source != "" && *source != target {
				folders = append(folders, *source)
			}
			sort.Strings(folders)
			for _, folder := range folders {
				if e := paperlibrary.CheckFolder(tx, dataset, folder); e != nil {
					if source != nil && folder == *source && errors.Is(e, gorm.ErrRecordNotFound) {
						return paperlibrary.ErrConflict
					}
					return e
				}
			}
		}
		rows := make([]orm.PaperLibraryEntry, 0, len(input.Items))
		var removedTags []json.RawMessage
		for _, item := range input.Items {
			row, e := paperlibrary.Entry(tx, dataset, item.ID, item.Revision)
			if e != nil {
				return e
			}
			ids = append(ids, row.ID)
			if !remove {
				rows = append(rows, row)
				continue
			}
			now := time.Now().UTC()
			removedTags = append(removedTags, row.TagsJSON)
			row.RemovedAt = &now
			if e = paperlibrary.SaveEntry(tx, &row); e != nil {
				return e
			}
		}
		if !remove {
			return paperlibrary.MoveEntries(tx, dataset, rows, source, target)
		}
		return rememberPaperTags(tx, dataset, nil, removedTags...)
	})
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	if remove {
		common.ReplyJSON(w, libraryChanges{Data: paperlibrary.EmptyData(), RemovedPaperIDs: ids})
		return
	}
	replyLibraryChanges(w, r, dataset, ids, nil)
}
func DetachLibraryAttachment(w http.ResponseWriter, r *http.Request) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	var input struct {
		Revision int64 `json:"revision"`
	}
	if !parseJSON(r, &input) || input.Revision < 1 {
		replyError(w, 400, "INVALID_REQUEST", "revision 无效")
		return
	}
	id, attachmentID := mux.Vars(r)["library_paper_id"], mux.Vars(r)["attachment_id"]
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var member orm.PaperLibraryAttachment
		if e := tx.Where("dataset_id=? AND paper_id=? AND id=?", dataset, id, attachmentID).Take(&member).Error; e != nil {
			return e
		}
		if member.DetachedAt != nil {
			return nil
		}
		row, e := paperlibrary.Entry(tx, dataset, id, input.Revision)
		if e != nil {
			return e
		}
		now := time.Now().UTC()
		if e = tx.Model(&member).Updates(map[string]any{"detached_at": now, "is_primary": false, "updated_at": now}).Error; e != nil {
			return e
		}
		return paperlibrary.SaveEntry(tx, &row)
	})
	replyLibraryChanges(w, r, dataset, []string{id}, err)
}
func AddLibraryNote(w http.ResponseWriter, r *http.Request) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	id := mux.Vars(r)["library_paper_id"]
	var input struct {
		ID      string                   `json:"id"`
		Content string                   `json:"content"`
		Source  *paperlibrary.NoteSource `json:"source"`
	}
	if !parseJSON(r, &input) || !paperlibrary.ValidID(input.ID) || strings.TrimSpace(input.Content) == "" || len(input.Content) > 2<<20 || !paperlibrary.ValidNoteSource(input.Source) {
		replyError(w, 400, "INVALID_REQUEST", "笔记内容为空或过长")
		return
	}
	sourceJSON := json.RawMessage(`{}`)
	if input.Source != nil {
		var err error
		sourceJSON, err = json.Marshal(input.Source)
		if err != nil {
			replyError(w, 400, "INVALID_REQUEST", "笔记位置无效")
			return
		}
	}
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var entry orm.PaperLibraryEntry
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND removed_at IS NULL", dataset, id).Take(&entry).Error; e != nil {
			return e
		}
		var prior orm.PaperLibraryNote
		if e := tx.Where("dataset_id=? AND id=?", dataset, input.ID).Take(&prior).Error; e == nil {
			if prior.PaperID != id || prior.Content != input.Content || !sameLibraryNoteSource(prior.SourceJSON, sourceJSON) {
				return invalidLibraryMutation("INVALID_PAPER_LIBRARY", "笔记请求与原内容不同")
			}
			return nil
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if input.Source != nil {
			var attachment orm.PaperLibraryAttachment
			if e := tx.Where("dataset_id=? AND paper_id=? AND id=? AND detached_at IS NULL AND kind=?", dataset, id, input.Source.AttachmentID, "pdf").Take(&attachment).Error; e != nil {
				if errors.Is(e, gorm.ErrRecordNotFound) {
					return &libraryMutationError{Status: 400, Code: "INVALID_REQUEST", Message: "笔记来源附件无效"}
				}
				return e
			}
		}
		now := time.Now().UTC()
		if err := tx.Create(&orm.PaperLibraryNote{DatasetID: dataset, ID: input.ID, PaperID: id, Title: "新笔记", Content: input.Content, Kind: "note", SourceJSON: string(sourceJSON), CreatedAt: now, UpdatedAt: now}).Error; err != nil {
			return err
		}
		return paperlibrary.SaveEntry(tx, &entry)
	})
	replyLibraryNoteChanges(w, r, dataset, id, err)
}

// The precondition covers the original UTF-8 text, including legacy Markdown
// quotes. Do not reject edits on account of unrelated paper or reader changes.
type notePrecondition struct {
	ExpectedContentSHA256 *string `json:"expected_content_sha256"`
}

func (condition notePrecondition) valid() bool {
	if condition.ExpectedContentSHA256 == nil {
		return true
	}
	value := *condition.ExpectedContentSHA256
	if len(value) != sha256.Size*2 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (condition notePrecondition) check(content string) error {
	if condition.ExpectedContentSHA256 == nil {
		return nil
	}
	digest := sha256.Sum256([]byte(content))
	if *condition.ExpectedContentSHA256 != hex.EncodeToString(digest[:]) {
		return &libraryMutationError{Status: http.StatusConflict, Code: "PAPER_NOTE_CONFLICT", Message: "这条笔记已被修改，请核对最新内容后再操作。"}
	}
	return nil
}

// UpdateLibraryNote changes only the note body; its original PDF anchor remains immutable.
func UpdateLibraryNote(w http.ResponseWriter, r *http.Request) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	paperID, noteID := mux.Vars(r)["library_paper_id"], mux.Vars(r)["note_id"]
	var input struct {
		notePrecondition
		Content string `json:"content"`
	}
	if !paperlibrary.ValidID(paperID) || !paperlibrary.ValidID(noteID) || !parseJSON(r, &input) || !input.valid() || strings.TrimSpace(input.Content) == "" || len(input.Content) > 2<<20 {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "笔记标识无效、内容为空或过长")
		return
	}
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var entry orm.PaperLibraryEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND removed_at IS NULL", dataset, paperID).Take(&entry).Error; err != nil {
			return err
		}
		var note orm.PaperLibraryNote
		if err := tx.Where("dataset_id=? AND paper_id=? AND id=?", dataset, paperID, noteID).Take(&note).Error; err != nil {
			return err
		}
		if note.Content == input.Content {
			return nil
		}
		if err := input.check(note.Content); err != nil {
			return err
		}
		if err := tx.Model(&note).Updates(map[string]any{"content": input.Content, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		return paperlibrary.SaveEntry(tx, &entry)
	})
	replyLibraryNoteChanges(w, r, dataset, paperID, err)
}

func DeleteLibraryNote(w http.ResponseWriter, r *http.Request) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	paperID, noteID := mux.Vars(r)["library_paper_id"], mux.Vars(r)["note_id"]
	var input notePrecondition
	if !paperlibrary.ValidID(paperID) || !paperlibrary.ValidID(noteID) || (r.ContentLength != 0 && !parseJSON(r, &input)) || !input.valid() {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "笔记标识或版本无效")
		return
	}
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var entry orm.PaperLibraryEntry
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=? AND removed_at IS NULL", dataset, paperID).Take(&entry).Error; e != nil {
			return e
		}
		var note orm.PaperLibraryNote
		if e := tx.Where("dataset_id=? AND paper_id=? AND id=?", dataset, paperID, noteID).Take(&note).Error; e != nil {
			return e
		}
		if err := input.check(note.Content); err != nil {
			return err
		}
		if err := tx.Delete(&note).Error; err != nil {
			return err
		}
		return paperlibrary.SaveEntry(tx, &entry)
	})
	replyLibraryNoteChanges(w, r, dataset, paperID, err)
}

func sameLibraryNoteSource(left string, right json.RawMessage) bool {
	if len(left) == 0 || string(left) == "null" {
		left = `{}`
	}
	var a, b any
	return json.Unmarshal([]byte(left), &a) == nil && json.Unmarshal(right, &b) == nil && reflect.DeepEqual(a, b)
}
func CreateLibraryFolder(w http.ResponseWriter, r *http.Request) { saveLibraryFolder(w, r, false) }
func RenameLibraryFolder(w http.ResponseWriter, r *http.Request) { saveLibraryFolder(w, r, true) }
func saveLibraryFolder(w http.ResponseWriter, r *http.Request, rename bool) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	var input struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
		Revision int64  `json:"revision"`
	}
	if !parseJSON(r, &input) {
		replyError(w, 400, "INVALID_REQUEST", "目录请求无效")
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 255 {
		replyError(w, 400, "INVALID_REQUEST", "目录名称为空或过长")
		return
	}
	id := input.ID
	if rename {
		id = mux.Vars(r)["folder_id"]
	}
	if !paperlibrary.ValidID(id) {
		replyError(w, 400, "INVALID_REQUEST", "目录 ID 无效")
		return
	}
	var row orm.PaperLibraryFolder
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if rename {
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=?", dataset, id).Take(&row).Error; e != nil {
				return e
			}
			if row.Revision != input.Revision {
				return paperlibrary.ErrConflict
			}
		} else {
			if e := paperlibrary.CheckFolder(tx, dataset, input.ParentID); e != nil {
				return e
			}
			row = orm.PaperLibraryFolder{DatasetID: dataset, ID: id, ParentID: input.ParentID, Revision: 1, CreatedAt: time.Now().UTC()}
		}
		var count int64
		if e := tx.Model(&orm.PaperLibraryFolder{}).Where("dataset_id=? AND parent_id=? AND name_key=? AND id<>?", dataset, row.ParentID, strings.ToLower(input.Name), id).Count(&count).Error; e != nil {
			return e
		}
		if count > 0 {
			return invalidLibraryMutation("INVALID_PAPER_LIBRARY", "同一目录下不能存在同名目录")
		}
		row.Name = input.Name
		row.NameKey = strings.ToLower(input.Name)
		row.UpdatedAt = time.Now().UTC()
		if !rename {
			return tx.Create(&row).Error
		}
		previous := row.Revision
		row.Revision++
		result := tx.Model(&orm.PaperLibraryFolder{}).Where("dataset_id=? AND id=? AND revision=?", dataset, id, previous).Select("name", "name_key", "revision", "updated_at").Updates(&row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return paperlibrary.ErrConflict
		}
		return nil
	})
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	data := paperlibrary.EmptyData()
	data.Folders = []paperlibrary.Folder{{ID: row.ID, Name: row.Name, ParentID: paperlibrary.Pointer(row.ParentID), Revision: row.Revision}}
	common.ReplyJSON(w, libraryChanges{Data: data})
}
func DeleteLibraryFolder(w http.ResponseWriter, r *http.Request) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	var input struct {
		Revision int64 `json:"revision"`
	}
	if !parseJSON(r, &input) || input.Revision < 1 {
		replyError(w, 400, "INVALID_REQUEST", "revision 无效")
		return
	}
	id := mux.Vars(r)["folder_id"]
	folderIDs, affected := []string{}, []string{}
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var root orm.PaperLibraryFolder
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND id=?", dataset, id).Take(&root).Error; e != nil {
			return e
		}
		if root.Revision != input.Revision {
			return paperlibrary.ErrConflict
		}
		if e := paperlibrary.CheckFolder(tx, dataset, root.ParentID); e != nil {
			return e
		}
		folderIDs = []string{id}
		level := []string{id}
		for len(level) > 0 {
			var children []orm.PaperLibraryFolder
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND parent_id IN ?", dataset, orm.StringIDSet(tx, level)).Find(&children).Error; e != nil {
				return e
			}
			level = nil
			for _, child := range children {
				folderIDs = append(folderIDs, child.ID)
				level = append(level, child.ID)
			}
		}
		secondary, e := paperlibrary.FolderMemberIDs(tx, dataset, folderIDs)
		if e != nil {
			return e
		}
		var entries []orm.PaperLibraryEntry
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND (folder_id IN ? OR id IN ?) AND removed_at IS NULL", dataset, orm.StringIDSet(tx, folderIDs), orm.StringIDSet(tx, secondary)).Order("id").Find(&entries).Error; e != nil {
			return e
		}
		for _, row := range entries {
			if slices.Contains(folderIDs, row.FolderID) {
				row.FolderID = root.ParentID
			}
			if e := paperlibrary.SaveEntry(tx, &row); e != nil {
				return e
			}
			affected = append(affected, row.ID)
		}
		if e := paperlibrary.RemoveFolderExtras(r.Context(), tx, dataset, folderIDs, root.ParentID); e != nil {
			return e
		}
		return tx.Where("dataset_id=? AND id IN ?", dataset, orm.StringIDSet(tx, folderIDs)).Delete(&orm.PaperLibraryFolder{}).Error
	})
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	out, e := libraryResult(r, store.DB(), dataset, affected)
	if e != nil {
		replyLibraryError(w, e)
		return
	}
	out.RemovedFolderIDs = folderIDs
	common.ReplyJSON(w, out)
}
