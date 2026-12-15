package academic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/academic/arxivsource"
	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
)

const extractorVersion = "bibliography-rules-v4-author-boundaries"

var numberedReferenceStartPattern = regexp.MustCompile(`(?m)^\s*(?:[-•]\s*)?(?:\[(\d{1,4})\]|(\d{1,4})[.)])\s+`)
var bulletReferenceStartPattern = regexp.MustCompile(`(?m)^\s*([-•])\s+`)

func caller(r *http.Request) doc.DatasetCatalogCaller {
	return doc.DatasetCatalogCaller{
		UserID: store.UserID(r), Authorization: r.Header.Get("Authorization"),
		TenantID: r.Header.Get("X-Tenant-Id"), UserRole: r.Header.Get("X-User-Role"),
	}
}

func replyError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message})
}

func requireUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID := strings.TrimSpace(store.UserID(r))
	if userID == "" {
		replyError(w, http.StatusBadRequest, "USER_REQUIRED", "missing X-User-Id")
		return "", false
	}
	return userID, true
}

func parseJSON(r *http.Request, out any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(out) == nil
}

func accessibleDatasets(ctx context.Context, r *http.Request, userID string) (map[string]doc.Dataset, error) {
	service, err := doc.NewDatasetCatalogService(doc.DatasetCatalogServiceDeps{DB: store.DB()})
	if err != nil {
		return nil, err
	}
	out := map[string]doc.Dataset{}
	offset := 0
	for {
		page, err := service.ListDatasets(ctx, doc.DatasetListRequest{UserID: userID, Offset: offset, Limit: 100, Caller: caller(r)})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Datasets {
			out[item.DatasetID] = item
		}
		if !page.HasMore {
			break
		}
		offset = page.NextOffset
	}
	return out, nil
}

func documentDataset(ctx context.Context, documentID string) (string, error) {
	var row orm.Document
	err := store.DB().WithContext(ctx).Select("dataset_id").Where("id = ? AND deleted_at IS NULL", documentID).Take(&row).Error
	return row.DatasetID, err
}

func documentText(ctx context.Context, r *http.Request, userID, datasetID, documentID string) (string, error) {
	text, _, err := documentTextWithLayout(ctx, r, userID, datasetID, documentID)
	return text, err
}

func documentTextWithLayout(ctx context.Context, r *http.Request, userID, datasetID, documentID string) (string, []doc.DocumentLayoutBlock, error) {
	service, err := doc.NewDocumentService(doc.DocumentServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
	if err != nil {
		return "", nil, err
	}
	var chunks []string
	var layoutBlocks []doc.DocumentLayoutBlock
	token := ""
	for pages := 0; pages < 100; pages++ {
		result, readErr := service.ListDocumentChunks(ctx, doc.DocumentChunksRequest{UserID: userID, DatasetID: datasetID, DocumentID: documentID, PageToken: token, PageSize: 200, SegmentGroup: doc.RootNodeGroup, Caller: caller(r)})
		if readErr != nil {
			break
		}
		for _, chunk := range result.Chunks {
			if strings.TrimSpace(chunk.Text) != "" {
				chunks = append(chunks, chunk.Text)
			}
			if chunk.LayoutBlocks != nil {
				layoutBlocks = append(layoutBlocks, (*chunk.LayoutBlocks)...)
			}
		}
		token = result.NextPageToken
		if token == "" {
			break
		}
	}
	if len(chunks) > 0 {
		return strings.Join(chunks, "\n"), layoutBlocks, nil
	}
	content, err := service.ReadDocumentContent(ctx, doc.DocumentContentRequest{UserID: userID, DatasetID: datasetID, DocumentID: documentID, Caller: caller(r)})
	if err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(content.Text) == "" {
		parsed, ensureErr := service.EnsureDocumentParsed(r, doc.EnsureDocumentParsedRequest{UserID: userID, DatasetID: datasetID, DocumentID: documentID, Caller: caller(r)})
		if ensureErr != nil {
			return "", nil, ensureErr
		}
		if parsed.Status == "parsing" {
			return "", nil, errors.New("document parsing has started; parsed root nodes are not ready yet")
		}
		return "", nil, errors.New("parsed PDF root nodes are not available yet")
	}
	return content.Text, nil, nil
}

func referenceLayout(raw string, blocks []doc.DocumentLayoutBlock) (int, json.RawMessage) {
	needle := strings.Join(strings.Fields(raw), " ")
	if len(needle) < 12 {
		return 0, emptyJSON("[]")
	}
	for _, block := range blocks {
		haystack := strings.Join(strings.Fields(block.Text), " ")
		start := strings.Index(haystack, needle)
		if start < 0 || len(block.BBox) != 4 {
			continue
		}
		bbox := append([]float64(nil), block.BBox...)
		// Readers sometimes group several bibliography entries into one list
		// node. Split that node proportionally so each reference owns its own
		// hit region instead of the entire list block.
		if len(haystack) > len(needle) {
			height := bbox[3] - bbox[1]
			bbox[1] += height * float64(start) / float64(len(haystack))
			bbox[3] = bbox[1] + height*float64(len(needle))/float64(len(haystack))
		}
		encoded, _ := json.Marshal(bbox)
		return block.Page, encoded
	}
	return 0, emptyJSON("[]")
}

type referenceRegion struct {
	Page int       `json:"page"`
	BBox []float64 `json:"bbox"`
}

type referenceRegionResult struct {
	Index   int               `json:"index"`
	Regions []referenceRegion `json:"regions"`
}

func nativeReferenceRegions(ctx context.Context, documentID string, references []extractedReference) map[int][]referenceRegion {
	var row orm.Document
	if err := store.DB().WithContext(ctx).Select("ext").Where("id = ?", documentID).Take(&row).Error; err != nil {
		return nil
	}
	var ext struct {
		StoredPath      string `json:"stored_path"`
		ParseStoredPath string `json:"parse_stored_path"`
	}
	if json.Unmarshal(row.Ext, &ext) != nil {
		return nil
	}
	path := strings.TrimSpace(ext.ParseStoredPath)
	if path == "" {
		path = strings.TrimSpace(ext.StoredPath)
	}
	serviceURL := strings.Replace(strings.TrimSpace(os.Getenv("LAZYMIND_OFFICE_CONVERT_URL")),
		"/v1/office/to-pdf", "/v1/pdf/reference-regions", 1)
	if serviceURL == "" || path == "" || !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return nil
	}
	rawReferences := make([]string, len(references))
	for index := range references {
		rawReferences[index] = references[index].Raw
	}
	var response struct {
		References []referenceRegionResult `json:"references"`
	}
	if err := common.ApiPost(ctx, serviceURL, map[string]any{"source_path": path, "references": rawReferences}, nil, &response, 2*time.Minute); err != nil {
		return nil
	}
	result := make(map[int][]referenceRegion, len(response.References))
	for _, item := range response.References {
		if len(item.Regions) > 0 {
			result[item.Index] = item.Regions
		}
	}
	return result
}

func bibliographySection(text string) string {
	lines := strings.Split(text, "\n")
	start := -1
	heading := regexp.MustCompile(`(?i)^\s*(references|bibliography|参考文献)\s*[:：]?\s*$`)
	endHeading := regexp.MustCompile(`(?i)^\s*(appendix|acknowledg(e)?ments?|author biography|附录|致谢)\b`)
	for i, line := range lines {
		if start < 0 && heading.MatchString(line) {
			start = i + 1
			continue
		}
		if start >= 0 && endHeading.MatchString(line) {
			return strings.Join(lines[start:i], "\n")
		}
	}
	if start >= 0 {
		section := strings.Join(lines[start:], "\n")
		// Some readers serialize the final reference and the appendix heading
		// into the same root node/line. Stop at the inline heading instead of
		// absorbing the appendix into the final bibliography entry.
		inlineEnd := regexp.MustCompile(`(?i)(?:\s|^)(?:[A-Z]\s+)?(APPENDIX|ACKNOWLEDG(?:E)?MENTS?|附录|致谢)(?:\s|$)`)
		if location := inlineEnd.FindStringIndex(section); location != nil {
			section = section[:location[0]]
		}
		return section
	}
	return ""
}

type extractedReference struct {
	Key, Raw, DOI, Arxiv string
	Year                 int
}

func mergeReferenceFragments(items []extractedReference) []extractedReference {
	merged := make([]extractedReference, 0, len(items))
	for index := 0; index < len(items); index++ {
		item := items[index]
		if item.Year == 0 && strings.HasSuffix(strings.TrimSpace(item.Raw), ",") && index+1 < len(items) {
			item.Raw = strings.TrimSpace(item.Raw + " " + items[index+1].Raw)
			item.DOI, item.Arxiv, _ = extractStrongIDs(item.Raw)
			item.Year = extractYear(item.Raw)
			index++
		}
		merged = append(merged, item)
	}
	return merged
}

func splitReferences(section string) []extractedReference {
	section = strings.TrimSpace(section)
	if section == "" {
		return nil
	}
	// If the bibliography uses explicit numbers, a dash at the beginning of a
	// new reader block is only layout punctuation. Treating it as a new entry
	// splits references at column/page boundaries (for example, an author list
	// continued on the next page). Only fall back to bullets when no numbered
	// entries exist at all.
	locs := numberedReferenceStartPattern.FindAllStringSubmatchIndex(section, -1)
	bracketed := make([][]int, 0, len(locs))
	for _, loc := range locs {
		if loc[2] >= 0 {
			bracketed = append(bracketed, loc)
		}
	}
	if len(bracketed) > 0 {
		locs = bracketed
	} else {
		indices := locs[:0]
		for _, loc := range locs {
			number := section[loc[4]:loc[5]]
			if len(number) == 4 && yearPattern.MatchString(number) {
				continue
			}
			indices = append(indices, loc)
		}
		locs = indices
	}

	// Bare numbers must form a citation sequence. Page ranges and wrapped URL
	// suffixes (434., 2378.) are not evidence of a numbered bibliography.
	numbered := len(bracketed) >= 2 || len(bracketed) == 1 && strings.TrimSpace(section[:bracketed[0][0]]) == ""
	if !numbered && len(locs) >= 2 {
		first, _ := strconv.Atoi(section[locs[0][4]:locs[0][5]])
		numbered = first <= 2
		for i := 1; i < len(locs) && numbered; i++ {
			previous, _ := strconv.Atoi(section[locs[i-1][4]:locs[i-1][5]])
			current, _ := strconv.Atoi(section[locs[i][4]:locs[i][5]])
			numbered = current == previous+1
		}
	}
	if !numbered {
		locs = bulletReferenceStartPattern.FindAllStringSubmatchIndex(section, -1)
	}
	items := make([]extractedReference, 0, len(locs))
	if len(locs) == 0 {
		// A name-looking continuation is still an author list until the current
		// citation has a year. This also preserves author lists across page breaks.
		authorStart := regexp.MustCompile(`^(?:[A-Z][A-Za-z'’.-]+,\s+(?:[A-Z](?:\.|,)|[A-Z][a-z]+)|[A-Z]\.\s+[A-Z][\p{L}'’.-]+|[A-Z][\p{L}0-9&'’ -]+\.\s+[A-Z])`)
		pageNumber := regexp.MustCompile(`^\d+$`)
		continuationStart := regexp.MustCompile(`^[a-z0-9]`)
		paragraphs := []string{}
		current := ""
		gap := false
		for _, line := range strings.Split(section, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				gap = true
				continue
			}
			if pageNumber.MatchString(line) {
				continue
			}
			complete := extractYear(current) != 0
			// Blank gaps delimit entries too, except when an author/title continues
			// on the next PDF page before its publication year appears.
			if current != "" && complete && (authorStart.MatchString(line) || gap && !strings.HasPrefix(line, "https") && !strings.HasPrefix(line, "http") && !continuationStart.MatchString(line)) {
				paragraphs = append(paragraphs, current)
				current = ""
			}
			current = strings.TrimSpace(current + " " + line)
			gap = false
		}
		if current != "" {
			paragraphs = append(paragraphs, current)
		}
		for i, paragraph := range paragraphs {
			raw := strings.Join(strings.Fields(paragraph), " ")
			if len(raw) < 20 {
				continue
			}
			doi, arxiv, _ := extractStrongIDs(raw)
			items = append(items, extractedReference{Key: fmt.Sprint(i + 1), Raw: raw, DOI: doi, Arxiv: arxiv, Year: extractYear(raw)})
		}
		return mergeReferenceFragments(items)
	}
	for i, loc := range locs {
		end := len(section)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		raw := strings.Join(strings.Fields(section[loc[1]:end]), " ")
		if len(raw) < 10 {
			continue
		}
		key := strconv.Itoa(i + 1)
		if numbered {
			for _, pair := range [][2]int{{loc[2], loc[3]}, {loc[4], loc[5]}} {
				if pair[0] >= 0 {
					key = section[pair[0]:pair[1]]
					break
				}
			}
		}
		doi, arxiv, _ := extractStrongIDs(raw)
		items = append(items, extractedReference{Key: key, Raw: raw, DOI: doi, Arxiv: arxiv, Year: extractYear(raw)})
	}
	return mergeReferenceFragments(items)
}

func emptyJSON(value string) json.RawMessage { return json.RawMessage(value) }

func ListReferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUser(w, r)
	if !ok {
		return
	}
	documentID := mux.Vars(r)["document_id"]
	datasetID, err := documentDataset(r.Context(), documentID)
	if err != nil {
		replyError(w, http.StatusNotFound, "DOCUMENT_NOT_FOUND", "document not found")
		return
	}
	service, _ := doc.NewDocumentService(doc.DocumentServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
	if _, err = service.GetDocumentMetadata(r.Context(), doc.DocumentGetRequest{UserID: userID, DatasetID: datasetID, DocumentID: documentID, Caller: caller(r)}); err != nil {
		replyError(w, http.StatusForbidden, "DOCUMENT_FORBIDDEN", "document is unavailable")
		return
	}
	var rows []orm.AcademicReference
	if err = store.DB().WithContext(r.Context()).Where("source_document_id = ?", documentID).Order("reference_key ASC, created_at ASC").Find(&rows).Error; err != nil {
		replyError(w, http.StatusInternalServerError, "REFERENCE_QUERY_FAILED", "query references failed")
		return
	}
	common.ReplyJSON(w, map[string]any{"document_id": documentID, "references": rows, "total": len(rows)})
}

func ExtractReferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUser(w, r)
	if !ok {
		return
	}
	documentID := mux.Vars(r)["document_id"]
	datasetID, err := documentDataset(r.Context(), documentID)
	if err != nil {
		replyError(w, http.StatusNotFound, "DOCUMENT_NOT_FOUND", "document not found")
		return
	}
	rows, err := extractDocumentReferences(r.Context(), r, userID, datasetID, documentID, true)
	if err != nil {
		replyError(w, http.StatusUnprocessableEntity, "REFERENCE_EXTRACTION_FAILED", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]any{"document_id": documentID, "references": rows, "total": len(rows), "extractor_version": extractorVersion})
}

func extractDocumentReferences(ctx context.Context, r *http.Request, userID, datasetID, documentID string, force bool) ([]orm.AcademicReference, error) {
	service, err := doc.NewDocumentService(doc.DocumentServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
	if err != nil {
		return nil, err
	}
	if _, err = service.GetDocumentMetadata(ctx, doc.DocumentGetRequest{UserID: userID, DatasetID: datasetID, DocumentID: documentID, Caller: caller(r)}); err != nil {
		return nil, err
	}
	if !force {
		var existing []orm.AcademicReference
		if err := store.DB().WithContext(ctx).Where("source_document_id = ?", documentID).Order("reference_key ASC, created_at ASC").Find(&existing).Error; err != nil {
			return nil, err
		}
		if len(existing) > 0 && existing[0].ExtractorVersion == extractorVersion {
			return existing, nil
		}
	}
	text, layoutBlocks, err := documentTextWithLayout(ctx, r, userID, datasetID, documentID)
	if err != nil {
		return nil, fmt.Errorf("parsed text required: %w", err)
	}
	items := splitReferences(bibliographySection(text))
	if len(items) == 0 {
		return nil, errors.New("no reference entries were detected")
	}
	nativeRegions := nativeReferenceRegions(ctx, documentID, items)
	now := time.Now().UTC()
	var previous []orm.AcademicReference
	if err := store.DB().WithContext(ctx).Where("source_document_id = ? AND extractor_name = ?", documentID, "builtin_bibliography").Find(&previous).Error; err != nil {
		return nil, err
	}
	byDOI, byArxiv, byRaw := map[string]orm.AcademicReference{}, map[string]orm.AcademicReference{}, map[string]orm.AcademicReference{}
	for _, ref := range previous {
		// Earlier extraction versions could combine several papers into one row.
		// Never carry that row's resolved identity into the corrected entries.
		if conflictingReferenceIDs(ref.RawText) {
			continue
		}
		if ref.DOINormalized != "" {
			byDOI[ref.DOINormalized] = ref
		}
		if ref.ArxivIDBase != "" {
			byArxiv[ref.ArxivIDBase] = ref
		}
		byRaw[NormalizeTitle(ref.RawText)] = ref
	}
	rows := make([]orm.AcademicReference, 0, len(items))
	usedPreviousIDs := map[string]bool{}
	for itemIndex, item := range items {
		page, bbox := referenceLayout(item.Raw, layoutBlocks)
		if regions := nativeRegions[itemIndex]; len(regions) > 0 {
			page = regions[0].Page
			bbox, _ = json.Marshal(map[string]any{"regions": regions})
		}
		old, matched := byRaw[NormalizeTitle(item.Raw)]
		if item.DOI != "" {
			if candidate, ok := byDOI[item.DOI]; ok {
				old, matched = candidate, true
			}
		}
		if item.Arxiv != "" {
			if candidate, ok := byArxiv[item.Arxiv]; ok {
				old, matched = candidate, true
			}
		}
		if matched && usedPreviousIDs[old.ID] {
			matched = false
			old = orm.AcademicReference{}
		}
		id, createdAt := uuid.NewString(), now
		if matched {
			id, createdAt = old.ID, old.CreatedAt
			usedPreviousIDs[old.ID] = true
		}
		rows = append(rows, orm.AcademicReference{ID: id, SourceDocumentID: documentID, SourceWorkID: old.SourceWorkID, ReferenceKey: item.Key,
			RawText: item.Raw, Title: citationTitle(item.Raw), AuthorsJSON: emptyJSON("[]"), PublicationYear: item.Year, DOINormalized: item.DOI, ArxivIDBase: item.Arxiv,
			ResolvedWorkID: old.ResolvedWorkID, ResolutionStatus: firstNonEmpty(old.ResolutionStatus, "unresolved"), ResolutionMethod: old.ResolutionMethod,
			ResolutionConfidence: old.ResolutionConfidence, Page: page, BBoxJSON: bbox, SegmentIDsJSON: emptyJSON("[]"), ExtractorName: "builtin_bibliography",
			ExtractorVersion: extractorVersion, SourceFingerprint: old.SourceFingerprint, CreatedAt: createdAt, UpdatedAt: now})
	}
	err = store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("source_document_id = ? AND extractor_name = ?", documentID, "builtin_bibliography").Delete(&orm.AcademicReference{}).Error; err != nil {
			return err
		}
		return tx.Create(&rows).Error
	})
	return rows, err
}

type resolveRequest struct {
	ReferenceIDs []string    `json:"reference_ids"`
	Works        []WorkInput `json:"works"`
}

var errConflictingPaperIdentifiers = errors.New("conflicting paper identifiers")

func findOrCreateWork(ctx context.Context, tx *gorm.DB, in WorkInput) (orm.AcademicWork, string, error) {
	provenanceCopy := map[string]any{}
	for k, v := range in.Provenance {
		if k != "trusted_fulltext" {
			provenanceCopy[k] = v
		}
	}
	if in.TrustedFulltext {
		provenanceCopy["trusted_fulltext"] = true
	}
	in.Provenance = provenanceCopy

	if in.WorkID != "" {
		var row orm.AcademicWork
		err := tx.WithContext(ctx).Where("id = ?", in.WorkID).Take(&row).Error
		return row, "id", err
	}
	if err := normalizeWorkIdentifiers(&in); err != nil {
		return orm.AcademicWork{}, "", err
	}
	// A provider can connect two identifiers already owned by separate works.
	// Keep that hit as a conflicting lead instead of violating a unique index.
	if arxiv, _ := NormalizeArxivID(in.ArxivID); in.DOI != "" && arxiv != "" {
		var owners []orm.AcademicWork
		if err := tx.WithContext(ctx).Where("doi_normalized=? OR arxiv_id_base=?", in.DOI, arxiv).Find(&owners).Error; err != nil {
			return orm.AcademicWork{}, "", err
		}
		if len(owners) > 1 {
			return owners[0], "", errConflictingPaperIdentifiers
		}
	}
	if in.Provider != "" && in.ProviderWorkID != "" {
		var possible []orm.AcademicWork
		if err := tx.WithContext(ctx).Where("CAST(external_ids_json AS TEXT) LIKE ?", "%"+in.ProviderWorkID+"%").Find(&possible).Error; err != nil {
			return orm.AcademicWork{}, "", err
		}
		for _, known := range possible {
			ids := map[string]string{}
			_ = json.Unmarshal(known.ExternalIDsJSON, &ids)
			if ids[in.Provider] != in.ProviderWorkID {
				continue
			}
			doi := NormalizeDOI(in.DOI)
			arxiv, _ := NormalizeArxivID(in.ArxivID)
			if doi != "" && known.DOINormalized != "" && doi != known.DOINormalized || arxiv != "" && known.ArxivIDBase != "" && arxiv != known.ArxivIDBase {
				return known, "", errConflictingPaperIdentifiers
			}
			return known, "provider", enrichWorkMissing(ctx, tx, &known, in)
		}
	}
	doi := NormalizeDOI(in.DOI)
	arxiv, _ := NormalizeArxivID(in.ArxivID)
	var row orm.AcademicWork
	if doi != "" && tx.WithContext(ctx).Where("doi_normalized = ?", doi).Take(&row).Error == nil {
		if arxiv != "" && row.ArxivIDBase != "" && arxiv != row.ArxivIDBase {
			return row, "", errConflictingPaperIdentifiers
		}
		updates := map[string]any{"updated_at": time.Now().UTC()}
		if arxiv != "" && row.ArxivIDBase == "" {
			updates["arxiv_id_base"] = arxiv
			row.ArxivIDBase = arxiv
		}
		var existingProvenance map[string]any
		_ = json.Unmarshal(row.ProvenanceJSON, &existingProvenance)
		existingPDF, existingHasPDF := existingProvenance["pdf_url"].(string)
		existingHasPDF = existingHasPDF && strings.TrimSpace(existingPDF) != ""
		incomingPDF, incomingHasPDF := in.Provenance["pdf_url"].(string)
		incomingHasPDF = incomingHasPDF && strings.TrimSpace(incomingPDF) != ""
		if len(in.Provenance) > 0 && (!existingHasPDF || incomingHasPDF) {
			provenance, _ := json.Marshal(in.Provenance)
			updates["metadata_provenance_json"] = provenance
			row.ProvenanceJSON = provenance
		}
		if err := tx.WithContext(ctx).Model(&row).Updates(updates).Error; err != nil {
			return row, "", err
		}
		if err := enrichWorkMissing(ctx, tx, &row, in); err != nil {
			return row, "", err
		}
		return row, "doi", nil
	}
	if arxiv != "" && tx.WithContext(ctx).Where("arxiv_id_base = ?", arxiv).Take(&row).Error == nil {
		if doi != "" && row.DOINormalized != "" && doi != row.DOINormalized {
			return row, "", errConflictingPaperIdentifiers
		}
		if doi != "" && row.DOINormalized == "" {
			if err := tx.WithContext(ctx).Model(&row).Updates(map[string]any{"doi_normalized": doi, "updated_at": time.Now().UTC()}).Error; err != nil {
				return row, "", err
			}
			row.DOINormalized = doi
		}
		if err := enrichWorkMissing(ctx, tx, &row, in); err != nil {
			return row, "", err
		}
		return row, "arxiv", nil
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = firstNonEmpty(doi, arxiv)
	}
	if title == "" {
		return row, "", errors.New("work requires DOI, arXiv ID, or title")
	}
	normalizedTitle := NormalizeTitle(title)
	firstAuthor := ""
	if len(in.Authors) > 0 {
		firstAuthor = normalizeAuthor(in.Authors[0])
	}
	if doi == "" && arxiv == "" && normalizedTitle != "" && firstAuthor != "" && in.Year > 0 {
		q := tx.WithContext(ctx).Where("normalized_title = ?", normalizedTitle)
		if firstAuthor != "" {
			q = q.Where("first_author_normalized = ?", firstAuthor)
		}
		if in.Year > 0 {
			q = q.Where("publication_year = ?", in.Year)
		}
		q = q.Order("(SELECT COUNT(*) FROM academic_work_documents awd WHERE awd.academic_work_id = academic_works.id) DESC")
		if q.Take(&row).Error == nil {
			return row, map[bool]string{true: "title_author_year", false: "title_year"}[firstAuthor != ""], nil
		}
	}
	authors, _ := json.Marshal(in.Authors)
	external, _ := json.Marshal(map[string]string{in.Provider: in.ProviderWorkID})
	provenance, _ := json.Marshal(in.Provenance)
	now := time.Now().UTC()
	row = orm.AcademicWork{ID: uuid.NewString(), CanonicalTitle: title, NormalizedTitle: normalizedTitle, AuthorsJSON: authors,
		FirstAuthorNormalized: firstAuthor, PublicationYear: in.Year, Venue: in.Venue, Abstract: in.Abstract, DOINormalized: doi,
		ArxivIDBase: arxiv, ExternalIDsJSON: external, ProvenanceJSON: provenance, ResolutionConfidence: 1, CreatedAt: now, UpdatedAt: now}
	created := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if created.Error != nil {
		return row, "", created.Error
	}
	if created.RowsAffected == 0 {
		row = orm.AcademicWork{}
		query := tx.WithContext(ctx)
		if doi != "" {
			query = query.Where("doi_normalized=?", doi)
		} else if arxiv != "" {
			query = query.Where("arxiv_id_base=?", arxiv)
		} else {
			return row, "", errors.New("work identity conflict")
		}
		if err := query.Take(&row).Error; err != nil {
			return row, "", err
		}
	}
	return row, firstNonEmpty(map[bool]string{true: "doi", false: ""}[doi != ""], map[bool]string{true: "arxiv", false: ""}[arxiv != ""], "metadata"), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func resolveReference(ctx context.Context, tx *gorm.DB, ref *orm.AcademicReference) (orm.AcademicWork, string, string, error) {
	return resolveReferenceWithExternal(ctx, tx, ref, true)
}

func resolveReferenceWithExternal(ctx context.Context, tx *gorm.DB, ref *orm.AcademicReference, allowExternal bool) (orm.AcademicWork, string, string, error) {
	if !allowExternal && ref.ResolvedWorkID != "" && !conflictingReferenceIDs(ref.RawText) {
		var existing orm.AcademicWork
		if err := tx.WithContext(ctx).Where("id = ?", ref.ResolvedWorkID).Take(&existing).Error; err == nil {
			return existing, "id", ref.ResolutionStatus, nil
		}
	}
	input, err := referenceMetadata(ctx, ref, allowExternal)
	if err != nil {
		return orm.AcademicWork{}, "", "", err
	}
	return saveReferenceResolution(ctx, tx, ref, input)
}

func referenceMetadata(ctx context.Context, ref *orm.AcademicReference, allowExternal bool) (WorkInput, error) {
	if conflictingReferenceIDs(ref.RawText) {
		return WorkInput{}, errConflictingPaperIdentifiers
	}

	input := WorkInput{Title: citationTitle(ref.RawText), Year: extractYear(ref.RawText), DOI: ref.DOINormalized, ArxivID: ref.ArxivIDBase}
	_ = json.Unmarshal(ref.AuthorsJSON, &input.Authors)
	if input.Title == "" {
		input.Title = ref.Title
	}
	if allowExternal && input.ArxivID != "" {
		id := input.ArxivID
		_, base, version := extractStrongIDs(ref.RawText)
		if base == id {
			id += version
		}
		metadata, err := arxivsource.NewClient().Lookup(ctx, id)
		if err != nil {
			return WorkInput{}, err
		}
		doi := input.DOI
		input = arxivWorkInput(metadata)
		input.DOI = firstNonEmpty(doi, input.DOI)
	}
	var providerDiagnostics []string
	if allowExternal && input.ArxivID == "" {
		var providerErrors []error
		openAlex, openAlexOK, err := resolveWithOpenAlex(ctx, ref.RawText)
		if err != nil {
			providerErrors = append(providerErrors, err)
		}
		openAlexHasFulltext := openAlex.ArxivID != ""
		if pdfURL, _ := openAlex.Provenance["pdf_url"].(string); strings.TrimSpace(pdfURL) != "" {
			openAlexHasFulltext = true
		}
		// Optional provider failures must not prevent a usable fallback. Keep
		// diagnostics and report them if no provider can supply a usable result.
		var candidate WorkInput
		var arxivOK bool
		if !openAlexOK || !openAlexHasFulltext {
			candidate, arxivOK, err = resolveWithArxiv(ctx, ref.RawText)
			if err != nil {
				providerErrors = append(providerErrors, err)
			}
		}
		if openAlexOK && openAlexHasFulltext {
			if input.DOI != "" {
				openAlex.DOI = input.DOI
			}
			input = openAlex
		} else if arxivOK {
			candidate.DOI = firstNonEmpty(input.DOI, openAlex.DOI, candidate.DOI)
			input = candidate
		} else if err := errors.Join(providerErrors...); err != nil {
			return WorkInput{}, err
		} else if openAlexOK {
			if input.DOI != "" {
				openAlex.DOI = input.DOI
			}
			input = openAlex
		}
		for _, err := range providerErrors {
			providerDiagnostics = append(providerDiagnostics, err.Error())
		}
	}
	if len(providerDiagnostics) > 0 {
		if input.Provenance == nil {
			input.Provenance = map[string]any{}
		}
		input.Provenance["provider_errors"] = providerDiagnostics
	}
	return input, nil
}

func saveReferenceResolution(ctx context.Context, tx *gorm.DB, ref *orm.AcademicReference, input WorkInput) (orm.AcademicWork, string, string, error) {
	providerDiagnostics, _ := input.Provenance["provider_errors"].([]string)
	work, method, err := findOrCreateWork(ctx, tx, input)
	if err != nil {
		return work, "", "", err
	}
	if len(providerDiagnostics) > 0 {
		var provenance map[string]any
		_ = json.Unmarshal(work.ProvenanceJSON, &provenance)
		if provenance == nil {
			provenance = map[string]any{}
		}
		provenance["provider_errors"] = providerDiagnostics
		work.ProvenanceJSON, _ = json.Marshal(provenance)
		if err := tx.WithContext(ctx).Model(&work).Updates(map[string]any{"metadata_provenance_json": work.ProvenanceJSON, "updated_at": time.Now().UTC()}).Error; err != nil {
			return work, "", "", err
		}
	}
	status, confidence := "unresolved", 0.0
	if input.Provider != "" {
		status, confidence = "high_confidence", 0.9
	}
	if input.Provider != "" && (method == "doi" || method == "arxiv") {
		status, confidence = "exact", 1
	}
	if err := tx.Model(ref).Updates(map[string]any{"resolved_work_id": work.ID, "arxiv_id_base": work.ArxivIDBase, "title": input.Title, "authors_json": marshal(input.Authors), "publication_year": input.Year, "resolution_status": status, "resolution_method": method, "resolution_confidence": confidence, "updated_at": time.Now().UTC()}).Error; err != nil {
		return work, "", "", err
	}
	ref.ResolvedWorkID, ref.ResolutionStatus, ref.ArxivIDBase = work.ID, status, work.ArxivIDBase
	ref.Title, ref.AuthorsJSON, ref.PublicationYear = input.Title, marshal(input.Authors), input.Year
	// Return the verified source metadata without overwriting shared identities.
	if input.Provider != "" {
		if input.Title != "" {
			work.CanonicalTitle = input.Title
		}
		if len(input.Authors) > 0 {
			work.AuthorsJSON = marshal(input.Authors)
		}
		if input.Year > 0 {
			work.PublicationYear = input.Year
		}
		if input.Venue != "" {
			work.Venue = input.Venue
		}
		if input.Abstract != "" {
			work.Abstract = input.Abstract
		}
		work.ProvenanceJSON = marshal(input.Provenance)
	}
	return work, method, status, nil
}

func ResolveReferences(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireUser(w, r); !ok {
		return
	}
	var req resolveRequest
	if !parseJSON(r, &req) || (len(req.ReferenceIDs) == 0 && len(req.Works) == 0) {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "reference_ids or works is required")
		return
	}
	resolved := make([]map[string]any, 0, len(req.ReferenceIDs)+len(req.Works))
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		for _, input := range req.Works {
			work, method, err := findOrCreateWork(r.Context(), tx, input)
			if err != nil {
				return err
			}
			resolved = append(resolved, map[string]any{"work": work, "method": method, "status": "exact"})
		}
		for _, id := range req.ReferenceIDs {
			var ref orm.AcademicReference
			if err := tx.Where("id = ?", id).Take(&ref).Error; err != nil {
				return err
			}
			work, method, status, err := resolveReference(r.Context(), tx, &ref)
			if err != nil {
				return err
			}
			resolved = append(resolved, map[string]any{"reference_id": id, "work": work, "method": method, "status": status})
		}
		return nil
	})
	if err != nil {
		replyError(w, http.StatusUnprocessableEntity, "RESOLUTION_FAILED", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]any{"items": resolved})
}

type presenceRequest struct {
	WorkIDs          []string    `json:"work_ids"`
	Works            []WorkInput `json:"works"`
	CurrentDatasetID string      `json:"current_dataset_id,omitempty"`
}

func presenceForWorks(ctx context.Context, r *http.Request, userID string, workIDs []string, currentDatasetID string, currentOnly bool) ([]PresenceResult, error) {
	visible := map[string]doc.Dataset{}
	var err error
	if currentOnly && currentDatasetID != "" {
		var dataset orm.Dataset
		if err := store.DB().WithContext(ctx).Where("id=?", currentDatasetID).Take(&dataset).Error; err != nil {
			return nil, err
		}
		visible[currentDatasetID] = doc.Dataset{DatasetID: dataset.ID, DisplayName: dataset.DisplayName}
	} else {
		var err error
		visible, err = accessibleDatasets(ctx, r, userID)
		if err != nil {
			return nil, err
		}
	}
	var libraryWorkIDs []string
	if currentDatasetID != "" {
		if e := store.DB().WithContext(ctx).Model(&orm.PaperLibraryEntry{}).Where("dataset_id=? AND academic_work_id IN ? AND removed_at IS NULL", currentDatasetID, workIDs).Pluck("academic_work_id", &libraryWorkIDs).Error; e != nil {
			return nil, e
		}
	}
	libraryMembers := map[string]bool{}
	for _, id := range libraryWorkIDs {
		libraryMembers[id] = true
	}
	results := make([]PresenceResult, 0, len(workIDs))
	for _, workID := range workIDs {
		result := PresenceResult{WorkID: workID, Status: "absent", CoverageComplete: true, CurrentDataset: []PresenceDocument{}, OtherDatasets: []PresenceDocument{}}
		var links []orm.AcademicWorkDocument
		if err := store.DB().WithContext(ctx).Where("academic_work_id = ?", workID).Where("dataset_id IN ?", datasetKeys(visible)).Find(&links).Error; err != nil {
			return nil, err
		}
		for _, link := range links {
			dataset, ok := visible[link.DatasetID]
			if !ok {
				continue
			}
			var document orm.Document
			if store.DB().WithContext(ctx).Where("id = ? AND dataset_id = ? AND deleted_at IS NULL", link.DocumentID, link.DatasetID).Take(&document).Error != nil {
				continue
			}
			item := PresenceDocument{DatasetID: link.DatasetID, DatasetName: dataset.DisplayName, DocumentID: link.DocumentID, DocumentName: document.DisplayName, SourceProvider: link.SourceProvider, SourceVersion: link.SourceVersion, ContentSHA256: link.ContentSHA256}
			if link.DatasetID == currentDatasetID {
				result.CurrentDataset = append(result.CurrentDataset, item)
			} else {
				result.OtherDatasets = append(result.OtherDatasets, item)
			}
		}
		if currentOnly {
			result.Importing, err = activePaperImport(ctx, userID, currentDatasetID, workID, "")
		} else {
			var count int64
			query := store.DB().WithContext(ctx).Table("paper_import_items pi").Joins("JOIN paper_import_batches pb ON pb.id=pi.batch_id").Where("pi.academic_work_id=? AND pb.created_by=? AND pi.status IN ?", workID, userID, []string{"pending", "running"})
			if currentDatasetID != "" {
				query = query.Where("pb.target_dataset_id=?", currentDatasetID)
			}
			err = query.Count(&count).Error
			result.Importing = count > 0
		}
		if err != nil {
			return nil, err
		}

		if len(result.CurrentDataset) > 0 {
			result.Status = "current_dataset"
		} else if len(result.OtherDatasets) > 0 {
			result.Status = "other_dataset"
		} else if result.Importing {
			result.Status = "importing"
		}
		result.MetadataOnly = len(result.CurrentDataset) == 0 && libraryMembers[workID]

		results = append(results, result)
	}
	return results, nil
}

func CheckPresence(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req presenceRequest
	if !parseJSON(r, &req) {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request")
		return
	}
	if req.CurrentDatasetID != "" && !doc.HasDatasetPermission(r, req.CurrentDatasetID, acl.PermissionDatasetRead) {
		replyError(w, 403, "FORBIDDEN", "knowledge base unavailable")
		return
	}
	workIDs := append([]string(nil), req.WorkIDs...)
	if len(req.Works) > 0 {
		err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
			for _, input := range req.Works {
				work, _, err := findOrCreateWork(r.Context(), tx, input)
				if err != nil {
					return err
				}
				workIDs = append(workIDs, work.ID)
			}
			return nil
		})
		if err != nil {
			replyError(w, http.StatusUnprocessableEntity, "RESOLUTION_FAILED", err.Error())
			return
		}
	}
	if len(workIDs) == 0 || len(workIDs) > 500 {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "1 to 500 works are required")
		return
	}
	results, err := presenceForWorks(r.Context(), r, userID, workIDs, req.CurrentDatasetID, false)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "PRESENCE_QUERY_FAILED", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]any{"items": results})
}

func candidatesForWork(work orm.AcademicWork) []FulltextCandidate {
	if work.ArxivIDBase != "" {
		return []FulltextCandidate{{URL: "https://arxiv.org/pdf/" + work.ArxivIDBase + ".pdf", SourceType: "official_pdf", SourceProvider: "arxiv", ExpectedMIME: "application/pdf"}}
	}
	var provenance map[string]any
	_ = json.Unmarshal(work.ProvenanceJSON, &provenance)
	pdfURL, _ := provenance["pdf_url"].(string)
	if strings.TrimSpace(pdfURL) == "" {
		return []FulltextCandidate{}
	}
	license, _ := provenance["pdf_license"].(string)
	version, _ := provenance["pdf_version"].(string)
	provider, _ := provenance["pdf_provider"].(string)
	sourceType, _ := provenance["pdf_source_type"].(string)
	return []FulltextCandidate{{URL: pdfURL, SourceType: firstNonEmpty(sourceType, "open_access_pdf"), SourceProvider: firstNonEmpty(provider, "openalex"), License: license, Version: version, ExpectedMIME: "application/pdf"}}
}

type previewRequest struct {
	ReferenceIDs, SourceDocumentIDs, WorkIDs []string
	TargetDatasetID, TargetPID               string
	Works                                    []WorkInput `json:"works"`
}

func PreviewImport(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Papers            []paperlibrary.Paper `json:"papers,omitempty"`
		ExpansionID       string               `json:"expansion_id,omitempty"`
		ExpansionVersion  *int64               `json:"expansion_version,omitempty"`
		Identifier        string               `json:"identifier,omitempty"`
		LookupFulltext    *bool                `json:"lookup_fulltext,omitempty"`
		ReferenceIDs      []string             `json:"reference_ids"`
		SourceDocumentIDs []string             `json:"source_document_ids"`
		WorkIDs           []string             `json:"work_ids"`
		Works             []WorkInput          `json:"works"`
		TargetDatasetID   string               `json:"target_dataset_id"`
		TargetPID         string               `json:"target_pid,omitempty"`
		ResolveExternal   *bool                `json:"resolve_external,omitempty"`
		VerifyReference   bool                 `json:"verify_reference,omitempty"`
	}
	if !parseJSON(r, &req) || req.TargetDatasetID == "" {
		replyError(w, http.StatusBadRequest, "INVALID_REQUEST", "target_dataset_id is required")
		return
	}
	if !doc.HasDatasetPermission(r, req.TargetDatasetID, acl.PermissionDatasetUpload) {
		replyError(w, http.StatusForbidden, "TARGET_DATASET_FORBIDDEN", "target knowledge base is not writable")
		return
	}
	if len(req.Papers) > 500 {
		replyError(w, 400, "INVALID_REQUEST", "一次最多预览 500 条题录")
		return
	}
	if req.VerifyReference && (len(req.ReferenceIDs) != 1 || len(req.SourceDocumentIDs) > 0 || len(req.WorkIDs) > 0 || len(req.Works) > 0 || len(req.Papers) > 0 || req.Identifier != "") {
		replyError(w, 400, "INVALID_REQUEST", "引用导入一次只能核对一条参考文献")
		return
	}
	lookupSingleReference := req.VerifyReference && len(req.ReferenceIDs) == 1
	lookupSingleWork := len(req.WorkIDs) == 1 && len(req.ReferenceIDs) == 0
	if req.LookupFulltext != nil && *req.LookupFulltext && strings.TrimSpace(req.Identifier) == "" && (!lookupSingleReference && !lookupSingleWork || len(req.Papers) > 0 || len(req.Works) > 0 || len(req.SourceDocumentIDs) > 0) {
		replyError(w, 400, "INVALID_REQUEST", "一次只能查找一篇文献的 PDF 来源")
		return
	}
	var linkInput *WorkInput
	if strings.TrimSpace(req.Identifier) != "" && req.ResolveExternal != nil && !*req.ResolveExternal {
		replyError(w, 422, "UNRESOLVED_REFERENCES", "链接题录尚未解析，请先查询并确认文献")
		return
	}
	if strings.TrimSpace(req.Identifier) != "" {
		lookup := lookupPaperLink
		if req.LookupFulltext != nil && !*req.LookupFulltext {
			lookup = lookupPaperLinkMetadata
		}
		work, err := lookup(r.Context(), req.Identifier)
		if err != nil {
			replyError(w, 422, "RESOLUTION_FAILED", err.Error())
			return
		}
		linkInput = &work
		req.Works = append(req.Works, work)
	}
	var expansion *orm.AcademicExpansion
	expansionPapers := map[string]PaperRef{}
	if req.ExpansionVersion != nil && req.ExpansionID == "" {
		replyError(w, 400, "INVALID_REQUEST", "expansion_id is required with expansion_version")
		return
	}
	if req.ExpansionID != "" {
		record, ok := ownedExpansion(w, r, userID, req.ExpansionID)
		if !ok {
			return
		}
		if record.DatasetID != req.TargetDatasetID {
			replyError(w, 400, "INVALID_REQUEST", "target must be the expansion collection")
			return
		}
		version := record.Version
		if req.ExpansionVersion != nil {
			version = *req.ExpansionVersion
		}
		input, err := completedExpansionInput(store.DB().WithContext(r.Context()), record, version)
		if err != nil {
			replyError(w, 409, "EXPANSION_VERSION_UNAVAILABLE", "所选扩展版本不可用，请刷新扩展结果")
			return
		}
		for _, item := range input.Papers {
			expansionPapers[item.Paper.PaperID] = item.Paper
		}
		if len(req.WorkIDs) == 0 || len(req.Works)+len(req.Papers)+len(req.ReferenceIDs)+len(req.SourceDocumentIDs) > 0 || req.Identifier != "" {
			replyError(w, 400, "INVALID_SELECTION", "select papers from the expansion result")
			return
		}
		for _, id := range req.WorkIDs {
			if _, exists := expansionPapers[id]; !exists {
				replyError(w, 422, "INVALID_SELECTION", "paper is not in the selected expansion version")
				return
			}
		}
		record.Version = version
		expansion = &record
	}
	referenceMap := map[string][]string{}
	previewInputs := map[string]WorkInput{}
	linkedWorkID := ""
	resolveExternal := req.ResolveExternal == nil || *req.ResolveExternal
	workIDs := append([]string(nil), req.WorkIDs...)
	for _, documentID := range req.SourceDocumentIDs {
		datasetID, err := documentDataset(r.Context(), documentID)
		if err != nil {
			replyError(w, http.StatusNotFound, "SOURCE_DOCUMENT_NOT_FOUND", "one or more source documents were not found")
			return
		}
		if _, err = extractDocumentReferences(r.Context(), r, userID, datasetID, documentID, false); err != nil {
			replyError(w, http.StatusUnprocessableEntity, "SOURCE_REFERENCE_EXTRACTION_FAILED", fmt.Sprintf("%s: %v", documentID, err))
			return
		}
	}
	query := store.DB().WithContext(r.Context()).Model(&orm.AcademicReference{})
	if len(req.ReferenceIDs) > 0 {
		query = query.Where("id IN ?", req.ReferenceIDs)
	} else if len(req.SourceDocumentIDs) > 0 {
		query = query.Where("source_document_id IN ?", req.SourceDocumentIDs)
	}
	if len(req.ReferenceIDs) > 0 || len(req.SourceDocumentIDs) > 0 {
		var refs []orm.AcademicReference
		if err := query.Find(&refs).Error; err != nil {
			replyError(w, 500, "REFERENCE_QUERY_FAILED", err.Error())
			return
		}
		if req.VerifyReference && len(refs) != 1 {
			replyError(w, 404, "REFERENCE_NOT_FOUND", "参考文献不存在")
			return
		}
		resolvedInputs := map[string]WorkInput{}
		explicitVersions := map[string]string{}
		for index := range refs {
			ref := &refs[index]
			if req.VerifyReference {
				sourceDatasetID, err := documentDataset(r.Context(), ref.SourceDocumentID)
				if err != nil || !doc.HasDatasetPermission(r, sourceDatasetID, acl.PermissionDatasetRead) {
					replyError(w, 403, "REFERENCE_FORBIDDEN", "参考文献不可访问")
					return
				}
				input, err := verifiedCitationInput(r.Context(), ref)
				if err != nil {
					replyError(w, 422, "RESOLUTION_FAILED", err.Error())
					return
				}
				var work orm.AcademicWork
				err = store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
					var resolveErr error
					work, resolveErr = saveVerifiedCitationResolution(r.Context(), tx, ref, input)
					return resolveErr
				})
				if err != nil {
					replyError(w, 422, "RESOLUTION_FAILED", err.Error())
					return
				}
				referenceMap[work.ID] = append(referenceMap[work.ID], ref.ID)
				previewInputs[work.ID] = input
				workIDs = append(workIDs, work.ID)
				continue
			}
			var resolved orm.AcademicWork
			if ref.ResolvedWorkID == "" || resolveExternal {
				_, rawArxiv, version := extractStrongIDs(ref.RawText)
				key := NormalizeTitle(ref.RawText)
				if ref.ArxivIDBase != "" {
					key = "arxiv:" + ref.ArxivIDBase + version
				}
				input, ok := resolvedInputs[key]
				if !ok {
					var err error
					input, err = referenceMetadata(r.Context(), ref, resolveExternal)
					if err != nil {
						replyError(w, 422, "RESOLUTION_FAILED", err.Error())
						return
					}
					resolvedInputs[key] = input
				}
				err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
					var err error
					resolved, _, _, err = saveReferenceResolution(r.Context(), tx, ref, input)
					return err
				})
				if err != nil {
					replyError(w, 422, "RESOLUTION_FAILED", err.Error())
					return
				}
				if input.Provider != "" {
					previewInputs[resolved.ID] = input
				}
				if version != "" && rawArxiv == ref.ArxivIDBase {
					if old := explicitVersions[resolved.ID]; old != "" && old != version {
						replyError(w, 422, "REFERENCE_VERSION_CONFLICT", "所选参考文献包含同一论文的不同 arXiv 版本，请分别导入")
						return
					}
					explicitVersions[resolved.ID] = version
				}
			}
			if ref.ResolvedWorkID != "" {
				referenceMap[ref.ResolvedWorkID] = append(referenceMap[ref.ResolvedWorkID], ref.ID)
				workIDs = append(workIDs, ref.ResolvedWorkID)
			}
		}
	}
	draftIDs := map[string]string{}
	if len(req.Papers) > 0 {
		err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
			for _, draft := range req.Papers {
				if !paperlibrary.ValidID(draft.ID) {
					return invalidLibraryMutation("INVALID_PAPER_LIBRARY", "论文条目 ID 无效")
				}
				if e := validateLibraryMetadata(&draft.Metadata); e != nil {
					return e
				}
				work, e := resolveLibraryWork(r.Context(), tx, req.TargetDatasetID, draft.ID, draft.Metadata)
				if e != nil {
					return e
				}
				workIDs = append(workIDs, work.ID)
				draftIDs[work.ID] = draft.ID
				m := draft.Metadata
				previewInputs[work.ID] = WorkInput{Title: m.Title, Authors: m.Authors, Venue: m.Venue, Year: m.Year, Abstract: m.Abstract, CitationCount: m.CitationCount}
			}
			return nil
		})
		if err != nil {
			replyLibraryError(w, err)
			return
		}
	}
	if len(req.Works) > 0 {
		err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
			for index, input := range req.Works {
				work, _, err := findOrCreateWork(r.Context(), tx, input)
				if err != nil {
					return err
				}
				workIDs = append(workIDs, work.ID)
				previewInputs[work.ID] = input
				if linkInput != nil && index == len(req.Works)-1 {
					linkedWorkID = work.ID
				}
			}
			return nil
		})
		if err != nil {
			replyError(w, 422, "RESOLUTION_FAILED", err.Error())
			return
		}
	}
	seen := map[string]bool{}
	unique := workIDs[:0]
	for _, id := range workIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	workIDs = unique
	if len(workIDs) == 0 {
		replyError(w, http.StatusUnprocessableEntity, "UNRESOLVED_REFERENCES", "resolve references before creating an import preview")
		return
	}
	presence, err := presenceForWorks(r.Context(), r, userID, workIDs, req.TargetDatasetID, true)
	if err != nil {
		replyError(w, 500, "PRESENCE_QUERY_FAILED", err.Error())
		return
	}
	presenceByID := map[string]PresenceResult{}
	for _, item := range presence {
		presenceByID[item.WorkID] = item
	}
	var works []orm.AcademicWork
	if err := store.DB().WithContext(r.Context()).Where("id IN ?", workIDs).Find(&works).Error; err != nil {
		replyError(w, 500, "WORK_QUERY_FAILED", err.Error())
		return
	}
	items := make([]PreviewItem, 0, len(works))
	verified := map[string]PaperRef{}
	hashes := map[string]string{}
	for _, work := range works {
		p := presenceByID[work.ID]
		ref := paperRef(work)
		if input, exists := previewInputs[work.ID]; exists {
			ref = documentPaperRef(ref, marshal(input))
		}
		if work.ID == linkedWorkID {
			ref = documentPaperRef(ref, marshal(*linkInput))
			work.ProvenanceJSON = marshal(linkInput.Provenance)
		}
		var warnings []string
		var fulltextError *doc.ProcessingDiagnostic
		if work.ID == linkedWorkID {
			if values, ok := linkInput.Provenance["lookup_warnings"].([]string); ok {
				warnings = values
			}
		}
		if req.VerifyReference {
			// The work may predate this lookup. Use only the PDF URL from the
			// verified citation response, not a stale shared-work provenance.
			work.ProvenanceJSON = marshal(previewInputs[work.ID].Provenance)
		}
		candidates := candidatesForWork(work)
		if req.LookupFulltext != nil && *req.LookupFulltext && strings.TrimSpace(req.Identifier) == "" && work.ArxivIDBase == "" && work.DOINormalized != "" {
			found := lookupDOIPDF(r.Context(), work.DOINormalized)
			warnings = found.Warnings
			if found.Candidate == nil && found.Err != nil {
				fulltextError = fulltextLookupDiagnostic(found.Err)
			}
			candidates = []FulltextCandidate{}
			if found.Candidate != nil {
				candidates = []FulltextCandidate{*found.Candidate}
			} else if req.VerifyReference {
				// An exact DOI search can miss a PDF already supplied by the
				// verified OpenAlex record. Retain only that source-bound URL.
				input := previewInputs[work.ID]
				openAlexURL, _ := input.Provenance["pdf_url"].(string)
				if input.Provider == "openalex" && openAlexURL != "" {
					work.ProvenanceJSON = marshal(input.Provenance)
					candidates = candidatesForWork(work)
				}
			}
		}
		if work.ArxivIDBase != "" && expansion == nil {
			var provenance map[string]any
			_ = json.Unmarshal(work.ProvenanceJSON, &provenance)
			version, _ := provenance["pdf_version"].(string)
			if input, exists := previewInputs[work.ID]; exists {
				if requested, ok := input.Provenance["pdf_version"].(string); ok && requested != "" {
					version = requested
				}
			}
			sourceInput, hasSource := previewInputs[work.ID]
			verifiedSource := hasSource && sourceInput.Provider == "arxiv"
			if work.ID != linkedWorkID && resolveExternal && !verifiedSource {
				metadata, e := arxivsource.NewClient().Lookup(r.Context(), work.ArxivIDBase+version)
				if e != nil {
					replyArxivImportError(w, e)
					return
				}
				ref = documentPaperRef(ref, marshal(arxivWorkInput(metadata)))
				version = metadata.Version
				verified[work.ID] = ref
			}
			ref.SourceVersion, ref.SourceProvider = version, "arxiv"
			pinPaperURLs(&ref)
			if work.ID == linkedWorkID || resolveExternal {
				verified[work.ID] = ref
			}
			if version != "" {
				candidates = []FulltextCandidate{{URL: ref.PDFURL, SourceProvider: "arxiv", Version: version, SourceType: "official_pdf", ExpectedMIME: "application/pdf"}}
			} else if !resolveExternal {
				candidates = nil
			}
		}
		if expansion != nil {
			source := paperSource{Paper: expansionPapers[work.ID], DatasetID: expansion.DatasetID}
			if expansion.DiscoveryMode == "external" {
				registered, e := expansionSource(store.DB(), *expansion, work.ID)
				if e != nil {
					replyError(w, 422, "INVALID_SELECTION", e.Error())
					return
				}
				source = registered
				source.Paper = expansionPapers[work.ID]
			}
			ref = source.Paper
			var hash string
			var e error
			candidates, hash, e = expansionImportCandidates(r.Context(), userID, source)
			if e != nil {
				replyError(w, 500, "IMPORT_PREVIEW_FAILED", e.Error())
				return
			}
			if len(candidates) > 0 && hash != "" {
				hashes[work.ID+"|"+candidates[0].URL] = hash
			}
		}
		if len(candidates) > 0 {
			primary := candidates[0]
			if primary.SourceProvider == "arxiv" && primary.Version == "" {
				metadata, e := arxivsource.NewClient().Lookup(r.Context(), primary.URL)
				if e != nil {
					replyArxivImportError(w, e)
					return
				}
				ref = documentPaperRef(ref, marshal(arxivWorkInput(metadata)))
				ref.ArxivID = metadata.BaseID
				primary.URL, primary.Version = metadata.PDFURL, metadata.Version
				candidates[0] = primary
			}
			ref.SourceProvider, ref.SourceVersion, ref.PDFURL = primary.SourceProvider, primary.Version, primary.URL
			pinPaperURLs(&ref)
			verified[work.ID] = ref
		}
		if len(candidates) > 0 && candidates[0].Version != "" {
			matching := []PresenceDocument{}
			for _, document := range p.CurrentDataset {
				if document.SourceVersion == candidates[0].Version && document.SourceProvider == candidates[0].SourceProvider {
					matching = append(matching, document)
				}
			}
			p.CurrentDataset = matching
		}

		if len(candidates) > 0 {
			p.Importing, err = activePaperImport(r.Context(), userID, req.TargetDatasetID, work.ID, candidates[0].Version, candidates[0].SourceProvider)
			if err != nil {
				replyError(w, 500, "IMPORT_QUERY_FAILED", err.Error())
				return
			}
		}
		if work.ID == linkedWorkID && len(p.CurrentDataset) == 0 && ref.SourceProvider == "arxiv" && ref.SourceVersion != "" {
			copy, _, e := printedCopyPresence(store.DB().WithContext(r.Context()), req.TargetDatasetID, work.ArxivIDBase, ref.SourceVersion, ref.Title)
			if e != nil {
				replyError(w, 500, "IMPORT_QUERY_FAILED", "无法核对论文集中的 PDF")
				return
			}
			if copy.DocumentID != "" {
				p.CurrentDataset = []PresenceDocument{copy}
				p.Status, p.MetadataOnly = "current_dataset", false
			}
		}
		disposition := "downloadable"
		if len(p.CurrentDataset) > 0 {
			disposition = "already_present"
		} else if p.Importing {
			disposition = "importing"
		} else if len(candidates) == 0 {
			disposition = "metadata_only"
		}
		if work.ID == linkedWorkID {
			fulltextError = linkInput.FulltextError
		}
		items = append(items, PreviewItem{FulltextError: fulltextError, ManualDownloadURLs: sciHubManualURLs(work.DOINormalized), Warnings: warnings, LibraryPaperID: draftIDs[work.ID], Paper: ref, WorkID: work.ID, ReferenceIDs: referenceMap[work.ID], Title: ref.Title, DOI: work.DOINormalized, ArxivID: work.ArxivIDBase, Presence: p, Candidates: candidates, Disposition: disposition})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Title < items[j].Title })
	token, err := saveImportPreview(r.Context(), userID, req.TargetDatasetID, items, verified, expansion, hashes)
	if err != nil {
		replyError(w, 500, "IMPORT_PREVIEW_FAILED", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]any{"preview_token": token, "target_dataset_id": req.TargetDatasetID, "items": items, "total": len(items)})
}

// Shared identities only gain missing metadata; document-specific corrections
// live in AcademicDocumentState and never overwrite another file's metadata.
func enrichWorkMissing(ctx context.Context, tx *gorm.DB, row *orm.AcademicWork, in WorkInput) error {
	// Provider identities may acquire strong identifiers on a later lookup.
	// Never attach an identifier already owned by another scholarly work.
	doi := NormalizeDOI(in.DOI)
	arxiv, _ := NormalizeArxivID(in.ArxivID)
	identifiers := map[string]any{}
	for _, identity := range []struct{ column, incoming, current string }{
		{"doi_normalized", doi, row.DOINormalized}, {"arxiv_id_base", arxiv, row.ArxivIDBase},
	} {
		if identity.incoming == "" {
			continue
		}
		if identity.current != "" && identity.current != identity.incoming {
			return errConflictingPaperIdentifiers
		}
		if identity.current != "" {
			continue
		}
		var owners int64
		if err := tx.WithContext(ctx).Model(&orm.AcademicWork{}).Where(identity.column+"=? AND id<>?", identity.incoming, row.ID).Count(&owners).Error; err != nil {
			return err
		}
		if owners > 0 {
			return errConflictingPaperIdentifiers
		}
		identifiers[identity.column] = identity.incoming
	}
	if in.Provider != "" && in.ProviderWorkID != "" {
		ids := map[string]string{}
		_ = json.Unmarshal(row.ExternalIDsJSON, &ids)
		ids[in.Provider] = in.ProviderWorkID
		row.ExternalIDsJSON = marshal(ids)
		if err := tx.Model(row).Update("external_ids_json", row.ExternalIDsJSON).Error; err != nil {
			return err
		}
	}
	updates := identifiers
	if value, ok := identifiers["doi_normalized"]; ok {
		row.DOINormalized = value.(string)
	}
	if value, ok := identifiers["arxiv_id_base"]; ok {
		row.ArxivIDBase = value.(string)
	}
	var provenance map[string]any
	_ = json.Unmarshal(row.ProvenanceJSON, &provenance)
	if provenance == nil {
		provenance = map[string]any{}
	}
	changed := false
	for _, key := range []string{"published_at", "source_version_date"} {
		date, _ := in.Provenance[key].(string)
		if date == "" {
			continue
		}
		existing, _ := provenance[key].(string)
		if key == "published_at" && existing != "" && existing <= date {
			continue
		}
		if key == "source_version_date" && provenance["pdf_version"] != nil && provenance["pdf_version"] != in.Provenance["pdf_version"] {
			continue
		}
		if date != existing {
			provenance[key] = date
			changed = true
		}
	}
	if changed {
		row.ProvenanceJSON = marshal(provenance)
		updates["metadata_provenance_json"] = row.ProvenanceJSON
	}
	if row.Abstract == "" && in.Abstract != "" {
		row.Abstract = in.Abstract
		updates["abstract"] = in.Abstract
	}
	if row.PublicationYear == 0 && in.Year > 0 {
		row.PublicationYear = in.Year
		updates["publication_year"] = in.Year
	}
	if row.Venue == "" && in.Venue != "" {
		row.Venue = in.Venue
		updates["venue"] = in.Venue
	}
	if len(in.Authors) > 0 && (len(row.AuthorsJSON) == 0 || string(row.AuthorsJSON) == "null" || string(row.AuthorsJSON) == "[]") {
		row.AuthorsJSON = marshal(in.Authors)
		row.FirstAuthorNormalized = normalizeAuthor(in.Authors[0])
		updates["authors_json"] = row.AuthorsJSON
		updates["first_author_normalized"] = row.FirstAuthorNormalized
	}
	if len(updates) == 0 {
		return nil
	}
	updates["updated_at"] = time.Now().UTC()
	return tx.WithContext(ctx).Model(row).Updates(updates).Error
}

func datasetKeys(datasets map[string]doc.Dataset) []string {
	keys := make([]string, 0, len(datasets))
	for id := range datasets {
		keys = append(keys, id)
	}
	return keys
}
