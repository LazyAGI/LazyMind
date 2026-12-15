package doc

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/pdfir"
)

// The client can progressively examine a directory without downloading full
// structures. A batch has one result per requested original, in input order.
type OriginalEvidenceRequest struct {
	Sources []OriginalEvidenceFile `json:"sources"`
	Query   string                 `json:"query"`
}

type OriginalEvidenceResponse struct {
	Dataset string                   `json:"dataset_id"`
	Results []OriginalEvidenceResult `json:"results"`
}
type OriginalEvidenceFile struct {
	ID  string `json:"document_id"`
	SHA string `json:"source_sha256,omitempty"`
}
type OriginalEvidenceMatch struct {
	Page       int      `json:"page"`
	Kind       string   `json:"kind"`
	Snippet    string   `json:"snippet"`
	Highlights [][2]int `json:"highlights"`
}
type OriginalEvidenceResult struct {
	ID      string                  `json:"document_id"`
	SHA     string                  `json:"source_sha256,omitempty"`
	Status  string                  `json:"status"`
	Count   int                     `json:"count"`
	Matches []OriginalEvidenceMatch `json:"matches,omitempty"`
}

var evidenceHash = regexp.MustCompile("^[a-f0-9]{64}$")
var evidenceTrailingNumber = regexp.MustCompile(`^(?:\.?\d|,\d{3}|e[+-]?\d)`)
var evidenceNumberPrefix = regexp.MustCompile(`(?:\.|\d,|(?:^|\D)-)$`)
var evidenceWordEnd = regexp.MustCompile(`[a-z]$|^[a-z].*[0-9]$`)

func foldEvidence(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '−' {
			return '-'
		}
		if r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, strings.ToLower(s))
}
func evidenceWord(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

// Keep HC distinct from mHC, 1.7 from 11.70 and positive from negative
// values. Do not require western word boundaries in Chinese sentences.
func locateEvidence(text, term string) int {
	if term == "" {
		return -1
	}
	suffix := evidenceWordEnd.MatchString(term)
	for i := 0; i < len(text); {
		pos := strings.Index(text[i:], term)
		if pos < 0 {
			return -1
		}
		pos += i
		end := pos + len(term)
		i = pos + 1
		if pos > 0 && evidenceWord(term[0]) && evidenceWord(text[pos-1]) || end < len(text) && suffix && evidenceWord(text[end]) {
			continue
		}
		if term[0] >= '0' && term[0] <= '9' && evidenceNumberPrefix.MatchString(text[max(0, pos-6):pos]) {
			continue
		}
		if term[len(term)-1] >= '0' && term[len(term)-1] <= '9' && evidenceTrailingNumber.MatchString(text[end:min(len(text), end+6)]) {
			continue
		}
		if len(term) > 1 && (term[0] == '+' || term[0] == '-') && term[1] >= '0' && term[1] <= '9' && pos > 0 && (text[pos-1] >= '0' && text[pos-1] <= '9' || pos > 1 && text[pos-1] == 'e' && text[pos-2] >= '0' && text[pos-2] <= '9') {
			continue
		}
		return pos
	}
	return -1
}

func evidenceText(b pdfir.Block) string {
	fields := []string{b.Text, b.Latex}
	if b.Image != nil {
		fields = append(fields, b.Image.Captions...)
		fields = append(fields, b.Image.Footnotes...)
	}
	return strings.Join(fields, " ")
}

// The projector appends dedicated caption blocks in addition to the caption
// on the table/image itself. Keep the latter in document order. Text equality
// alone must never suppress ordinary paragraphs, repeated labels or mentions.
func duplicateEvidenceCaptions(blocks []pdfir.Block) map[string]bool {
	captions := make(map[string]*pdfir.Block)
	for i := range blocks {
		b := &blocks[i]
		if b.ID != "" && (b.Type == "table_caption" || b.Type == "image_caption") {
			captions[b.ID] = b
		}
	}
	duplicate := make(map[string]bool)
	mark := func(page int, kind string, labels []string, links []pdfir.TableRelation) {
		for _, link := range links {
			c := captions[link.BlockID]
			if link.Relation != "caption" || c == nil || c.Page != page || c.Type != kind || c.Latex != "" {
				continue
			}
			if slices.Contains(labels, c.Text) {
				duplicate[c.ID] = true
			}
		}
	}
	for _, b := range blocks {
		if b.Table != nil {
			mark(b.Page, "table_caption", b.Table.Captions, b.Table.RelatedBlocks)
		} else if b.Image != nil {
			mark(b.Page, "image_caption", b.Image.Captions, b.Image.RelatedBlocks)
		}
	}
	return duplicate
}

func (out *OriginalEvidenceResult) matchLine(line evidenceLine, terms []string) {
	page, kind, raw, folded := line.page, line.kind, line.raw, line.folded
	var offsets [][2]int
	for _, term := range terms {
		pos := locateEvidence(folded, term)
		if pos < 0 {
			return
		}
		offsets = append(offsets, [2]int{pos, pos + len(term)})
	}
	out.Count++
	if len(out.Matches) >= 3 {
		return
	}
	hit := OriginalEvidenceMatch{Page: page + 1, Kind: kind}
	hit.excerpt(raw, folded, offsets)
	out.Matches = append(out.Matches, hit)
}
func (out *OriginalEvidenceResult) search(state pdfIRResponse, terms []string) {
	out.visit(state, func(line evidenceLine) { out.matchLine(line, terms) })
}
func (out *OriginalEvidenceResult) visit(state pdfIRResponse, emit func(evidenceLine)) {
	out.Status = state.Status
	if state.Status != "ready" {
		return
	}
	if state.Document == nil || state.Document.SourceSHA256 != out.SHA || state.SourceSHA256 != out.SHA {
		out.Status = "changed"
		return
	}
	regions := map[string][]evidenceRegion{}
	for _, r := range state.EvidencePages {
		regions[r.Parent] = append(regions[r.Parent], r)
	}
	out.Status = "empty"
	scan := func(page int, kind, value string) {
		if page < 0 || page >= len(state.Document.Pages) {
			return
		}
		raw := strings.Join(strings.Fields(norm.NFC.String(value)), " ")
		if raw == "" {
			return
		}
		out.Status = "ready"
		folded := foldEvidence(raw)
		emit(evidenceLine{page, kind, raw, folded})
	}
	tableRows := func(page int, kind string, rows []pdfir.TableRow) {
		for _, row := range rows {
			fields := make([]string, len(row.Cells))
			for i, c := range row.Cells {
				fields[i] = c.Text
			}
			scan(page, kind, strings.Join(fields, " | "))
		}
	}
	fragments := map[string][]pdfir.SourceRegion{}
	if state.Document.Precision != nil {
		for _, part := range state.Document.Precision.Regions {
			if part.Table != nil {
				fragments[part.ParentBlockID] = append(fragments[part.ParentBlockID], part)
			}
		}
	}
	duplicate := duplicateEvidenceCaptions(state.Document.Blocks)
	for _, block := range state.Document.Blocks {
		if duplicate[block.ID] {
			continue
		}
		if block.Table != nil {
			for _, caption := range append(append([]string{}, block.Table.Captions...), block.Table.Footnotes...) {
				scan(block.Page, "table_start", caption)
			}
			if parts := fragments[block.ID]; len(parts) > 0 {
				for _, part := range parts {
					tableRows(part.Page, "table_row", part.Table.Rows)
				}
			} else {
				tableRows(block.Page, "table_start", block.Table.Rows)
			}
		} else if parts := regions[block.ID]; len(parts) > 0 && block.Image == nil {
			var words evidenceSpelling
			for _, part := range parts {
				scan(part.Page, block.Type, part.searchText(block.Text, &words))
			}
		} else {
			kind := block.Type
			if kind == "text" {
				kind = "text_start"
			}
			scan(block.Page, kind, evidenceText(block))
		}
	}
}

func (s *pdfIRResponse) addSearchRegions() {
	if s.Status != "ready" || s.Document == nil || s.SourceSHA256 == "" || s.Document.SourceSHA256 != s.SourceSHA256 {
		return
	}
	regions := s.sourceRegions()
	if len(regions) > 0 {
		d := *s.Document
		d.Precision = &pdfir.SourcePrecision{Regions: regions}
		s.Document = &d
	}
	if s.Document.Precision == nil {
		return
	}
	for _, r := range s.Document.Precision.Regions {
		if r.Kind == "body_text" {
			s.EvidencePages = append(s.EvidencePages, evidenceRegion{r.ParentBlockID, r.Page, r.Text})
		}
	}
}

// Positions in the response count Unicode scalars, including astral symbols.
// Keep the original glyphs, not the length-changing UTF-8 bytes used to search.
// Show one verified occurrence of each term, even in a very long paragraph.
func (hit *OriginalEvidenceMatch) excerpt(raw, folded string, offsets [][2]int) {
	sort.Slice(offsets, func(i, j int) bool { return offsets[i][0] < offsets[j][0] })
	source := []rune(raw)
	var excerpt []rune
	last := 0
	for _, pair := range offsets {
		start := utf8.RuneCountInString(folded[:pair[0]])
		end := start + utf8.RuneCountInString(folded[pair[0]:pair[1]])
		if start < last {
			if end > last {
				hit.Highlights[len(hit.Highlights)-1][1] += end - last
				excerpt = append(excerpt, source[last:end]...)
				last = end
			}
			continue
		}
		if start-last > 160 || last == 0 && start > 90 {
			if last > 0 {
				excerpt = append(excerpt, source[last:last+75]...)
			}
			excerpt = append(excerpt, '…')
			last = start - 75
		}
		excerpt = append(excerpt, source[last:start]...)
		hit.Highlights = append(hit.Highlights, [2]int{len(excerpt), len(excerpt) + end - start})
		excerpt = append(excerpt, source[start:end]...)
		last = end
	}
	end := min(len(source), last+135)
	excerpt = append(excerpt, source[last:end]...)
	if end < len(source) {
		excerpt = append(excerpt, '…')
	}
	hit.Snippet = string(excerpt)
}

// Bound concurrent decoding of potentially large parser archives. A canceled
// search never launches parsing, changes document state or switches editions.
var evidenceReaders = make(chan struct{}, 2)

func findOriginalEvidence(w http.ResponseWriter, r *http.Request) {
	dataset := datasetIDFromPath(r)
	if _, _, ok := requireDatasetPermission(r, dataset, acl.PermissionDatasetRead); !ok {
		replyDatasetForbidden(w)
		return
	}
	var req OriginalEvidenceRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF || len(req.Sources) < 1 || len(req.Sources) > 12 || utf8.RuneCountInString(req.Query) > 240 {
		common.ReplyErr(w, "invalid paper evidence search", 400)
		return
	}
	terms := searchTerms(req.Query)
	if len(terms) == 0 || len(terms) > 8 {
		common.ReplyErr(w, "invalid paper evidence query", 400)
		return
	}
	seen := map[string]bool{}
	for _, item := range req.Sources {
		if item.ID == "" || len(item.ID) > 255 || seen[item.ID] || item.SHA != "" && !evidenceHash.MatchString(item.SHA) {
			common.ReplyErr(w, "invalid paper evidence document selection", 400)
			return
		}
		seen[item.ID] = true
	}
	select {
	case evidenceReaders <- struct{}{}:
		defer func() { <-evidenceReaders }()
	case <-r.Context().Done():
		return
	}
	results := make([]OriginalEvidenceResult, len(req.Sources))
	snapshots := make(map[string]evidenceSourceSnapshot, len(req.Sources))
	for i, item := range req.Sources {
		if r.Context().Err() != nil {
			return
		}
		out := &results[i]
		out.ID, out.SHA = item.ID, item.SHA
		out.Status = "unavailable"
		row, _, err := loadDocumentFileMeta(r.Context(), dataset, item.ID)
		if err != nil {
			continue
		}
		snapshot, ok := inspectEvidenceSource(r.Context(), &row)
		if !ok {
			continue
		}
		snapshots[item.ID] = snapshot
		hash := snapshot.digest
		if item.SHA != "" && item.SHA != hash {
			out.Status = "changed"
			continue
		}
		out.SHA = hash
		out.searchCurrent(r.Context(), row, snapshot.path, terms)
	}
	if r.Context().Err() != nil || !confirmEvidenceIdentity(w, r) {
		return
	}
	if _, _, ok := requireDatasetPermission(r, dataset, acl.PermissionDatasetRead); !ok {
		replyDatasetForbidden(w)
		return
	}
	if err := recheckEvidenceSources(r.Context(), dataset, snapshots, results); err != nil {
		common.ReplyErr(w, "could not verify paper evidence documents", http.StatusServiceUnavailable)
		return
	}
	common.ReplyJSON(w, OriginalEvidenceResponse{Dataset: dataset, Results: results})
}

var evidencePhrase = regexp.MustCompile(`"([^"]+)"|[^" ]+`)

func searchTerms(query string) []string {
	query = strings.NewReplacer("“", "\"", "”", "\"").Replace(strings.Join(strings.Fields(query), " "))
	query = foldEvidence(norm.NFC.String(query))
	var terms []string
	for _, part := range evidencePhrase.FindAllString(query, -1) {
		if term := strings.TrimSpace(strings.Trim(part, "\"")); term != "" {
			terms = append(terms, term)
		}
	}
	return terms
}
