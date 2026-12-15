package paperlibrary

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
)

// BibTeXFields contains only publication details with no corresponding editable
// library field. Values are plain text. No TeX, macros or raw records are evaluated.
type BibTeXFields map[string]string

const BibTeXMaxCharacters = 4096

func BibTeXEntryTypes() []string {
	return []string{"article", "inproceedings", "conference", "incollection", "book", "inbook", "proceedings", "phdthesis", "mastersthesis", "techreport", "misc", "unpublished", "manual", "booklet"}
}

// Use Unicode code points for both the API schema and the storage boundary.
func BibTeXFieldLimits() map[string]int {
	return map[string]int{
		"pages": 128, "volume": 128, "number": 128, "edition": 128, "month": 128, "isbn": 128, "issn": 128,
		"publisher": 512, "address": 512, "series": 512, "organization": 512, "school": 512, "institution": 512,
		"editor": 2048,
	}
}

var errInvalidBibTeX = errors.New("invalid BibTeX publication fields")

// A map keeps an absent extension absent from legacy idempotency hashes. Decode
// string tokens explicitly so null, repeated keys and nested objects cannot be
// silently coerced to plain text or override another value.
func (fields *BibTeXFields) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errInvalidBibTeX
	}
	out := BibTeXFields{}
	for dec.More() {
		k, err := dec.Token()
		name, ok := k.(string)
		if err != nil || !ok {
			return errInvalidBibTeX
		}
		if _, exists := out[name]; exists {
			return errInvalidBibTeX
		}
		v, err := dec.Token()
		text, ok := v.(string)
		if err != nil || !ok {
			return errInvalidBibTeX
		}
		out[name] = text
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || !out.valid() {
		return errInvalidBibTeX
	}
	*fields = out
	return nil
}

func (fields BibTeXFields) valid() bool {
	if !slices.Contains(BibTeXEntryTypes(), fields["type"]) {
		return false
	}
	limits := BibTeXFieldLimits()
	total := 0
	for field, value := range fields {
		size := utf8.RuneCountInString(value)
		total += size
		if total > BibTeXMaxCharacters {
			return false
		}
		if field == "type" {
			continue
		}
		limit, known := limits[field]
		if !known || size > limit {
			return false
		}
		for _, r := range value {
			if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
				return false
			}
		}
	}
	return true
}

type BibTeXRecord struct {
	CitationKey string
	Fields      BibTeXFields
}

// SaveBibTeXRecords merges validated facts for newly inserted papers in the
// import transaction. They belong to this library, never the shared work.
func SaveBibTeXRecords(tx *gorm.DB, dataset string, records map[string]BibTeXRecord, now time.Time) error {
	if len(records) == 0 {
		return nil
	}
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	papers := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		record := records[id]
		metadata := map[string]any{}
		if record.CitationKey != "" {
			metadata["citationKeys"] = []string{record.CitationKey}
		}
		if record.Fields != nil {
			if !record.Fields.valid() {
				return errInvalidBibTeX
			}
			metadata["bibtex"] = record.Fields
		}
		papers = append(papers, map[string]any{"id": id, "metadata": metadata})
	}
	return mergeDatasetExtras(tx, dataset, rawJSON(map[string]any{"papers": papers}), now)
}
