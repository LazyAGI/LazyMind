package academic

import (
	"encoding/json"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/paperlibrary"
)

func TestLibraryBibTeXKeySurvivesReplayEditAndRestore(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := paperLibraryTestDB(t)
	if err := db.Create(&orm.PaperLibraryLegacyState{DatasetID: "papers", ExtrasJSON: json.RawMessage(`{"custom":{"id":9007199254740993}}`), UpdatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	const key = "Dao:2022/A.v2+_x-y"
	conference := paperlibrary.BibTeXFields{
		"type": "inproceedings", "pages": "12--34", "volume": "5", "number": "3", "publisher": "ACM", "address": "北京",
		"series": "Advances", "edition": "2", "month": "jan", "editor": "Doe, J. and Zhang, L.", "isbn": "978-123", "issn": "1234-5678",
		"organization": "Lab", "school": "University", "institution": "Institute",
	}
	journal := paperlibrary.BibTeXFields{"type": "article", "pages": "99--101"}

	input := createImportRequest{EntryType: "bibliography", Format: "bib", TargetDatasetID: "papers", IdempotencyKey: "save",
		Items: []selectedImportItem{{Paper: libraryDraft("p1", "A study", "10.1234/a"), CitationKey: key, BibTeX: conference}}}
	submit := func() *httptest.ResponseRecorder {
		return libraryRequest(t, "POST", "/imports", input.TargetDatasetID, "owner", input)
	}
	check := func(w *httptest.ResponseRecorder, want string) {
		t.Helper()
		var response struct {
			Data struct {
				Papers []struct {
					Metadata struct {
						Keys   []string          `json:"citationKeys"`
						Fields map[string]string `json:"bibtex"`
					} `json:"metadata"`
				} `json:"papers"`
			} `json:"data"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Data.Papers) != 1 || !slices.Equal(response.Data.Papers[0].Metadata.Keys, []string{want}) {
			t.Fatalf("expected only %q, got %d %s", want, w.Code, w.Body.String())
		}
		expected := conference
		if want == "Other" {
			expected = journal
		}
		if got := response.Data.Papers[0].Metadata.Fields; !maps.Equal(expected, got) {
			t.Fatalf("publication fields changed: want %v, got %v", expected, got)
		}
	}
	check(submit(), key)
	check(submit(), key)
	input.Items[0].CitationKey = "Other"
	if w := submit(); w.Code < 400 {
		t.Fatal("reused receipt accepted different key", w.Body.String())
	}
	input.Items[0].CitationKey = key
	input.Items[0].BibTeX = journal
	if w := submit(); w.Code < 400 {
		t.Fatal("reused receipt accepted different publication", w.Body.String())
	}
	input.Items[0].CitationKey = "Other"
	current := readLibrary(t, "papers").Data.Papers[0]
	current.Metadata.Title = "Manually corrected"
	check(libraryRequest(t, "PATCH", "/library/papers/p1", "papers", "owner", map[string]any{"revision": current.Revision, "metadata": current.Metadata}), key)
	input.Items[0].Paper.ID = "another"
	input.IdempotencyKey = "duplicate"
	check(submit(), key)
	current = readLibrary(t, "papers").Data.Papers[0]
	if w := libraryRequest(t, "POST", "/library/papers:remove", "papers", "owner", map[string]any{"items": []libraryTarget{{ID: current.ID, Revision: current.Revision}}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	input.IdempotencyKey = "restore"
	check(submit(), key)
	input.IdempotencyKey = "other-library"
	input.TargetDatasetID = "other"
	check(submit(), "Other")
	for _, path := range []string{"/library?include_archive=false&summary_only=true", "/library?include_archive=true"} {
		w := libraryRequest(t, "GET", path, "papers", "owner", nil)
		check(w, key)
		if !strings.Contains(w.Body.String(), "Manually corrected") || !strings.Contains(w.Body.String(), "9007199254740993") {
			t.Fatal(w.Body.String())
		}
	}
}

func TestLibraryBibTeXKeyValidation(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	paperLibraryTestDB(t)
	for _, tc := range []struct{ entry, format, key string }{
		{"bibliography", "bib", "x,field"},
		{"bibliography", "bib", "x\n"},
		{"bibliography", "bib", strings.Repeat("a", 256)},
		{"bibliography", "ris", "Key"},
		{"bibliography", "csv", "Key"},
		{"pdf_upload", "bib", "Key"},
	} {
		input := createImportRequest{EntryType: tc.entry, Format: tc.format, TargetDatasetID: "papers", IdempotencyKey: "invalid",
			Items: []selectedImportItem{{Paper: libraryDraft("a", "A", "10.1234/a")}, {Paper: libraryDraft("b", "B", "10.1234/b"), CitationKey: tc.key}}}
		if w := libraryRequest(t, "POST", "/imports", "papers", "owner", input); w.Code != 400 {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if got := readLibrary(t, "papers").Data.Papers; len(got) != 0 {
		t.Fatal("invalid batch partially written", got)
	}
}

func TestLibraryBibTeXPublicationWithoutKey(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	paperLibraryTestDB(t)
	input := createImportRequest{EntryType: "bibliography", Format: "bib", TargetDatasetID: "papers", IdempotencyKey: "mixed",
		Items: []selectedImportItem{
			{Paper: libraryDraft("a", "A", "10.1234/a"), BibTeX: paperlibrary.BibTeXFields{"type": "conference", "pages": "1--3"}},
			{Paper: libraryDraft("b", "B", "10.1234/b"), CitationKey: "OnlyKey"},
			{Paper: libraryDraft("c", "C", "10.1234/c")},
		}}
	w := libraryRequest(t, "POST", "/imports", "papers", "owner", input)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Data struct {
			Papers []struct {
				ID       string `json:"id"`
				Metadata struct {
					Keys   []string          `json:"citationKeys"`
					BibTeX map[string]string `json:"bibtex"`
				} `json:"metadata"`
			} `json:"papers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Data.Papers) != 3 {
		t.Fatal(err, w.Body.String())
	}
	for _, p := range result.Data.Papers {
		switch p.ID {
		case "a":
			if len(p.Metadata.Keys) != 0 || !maps.Equal(p.Metadata.BibTeX, input.Items[0].BibTeX) {
				t.Fatal(p)
			}
		case "b":
			if !slices.Equal(p.Metadata.Keys, []string{"OnlyKey"}) || p.Metadata.BibTeX != nil {
				t.Fatal(p)
			}
		case "c":
			if p.Metadata.Keys != nil || p.Metadata.BibTeX != nil {
				t.Fatal(p)
			}
		default:
			t.Fatal(p)
		}
	}
}

func TestLibraryBibTeXPublicationRejectsInvalidBatch(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	paperLibraryTestDB(t)
	for _, tc := range []struct {
		entry, format string
		fields        any
	}{
		{"bibliography", "bib", nil},
		{"bibliography", "bib", map[string]any{}},
		{"bibliography", "bib", map[string]any{"type": "article", "pages": nil}},
		{"bibliography", "bib", map[string]any{"type": "article", "pages": 1}},
		{"bibliography", "bib", map[string]any{"type": "article", "editor": []string{"A"}}},
		{"bibliography", "bib", map[string]any{"type": "article", "doi": "10.1234/x"}},
		{"bibliography", "bib", map[string]any{"type": "article", "Pages": "1"}},
		{"bibliography", "bib", map[string]any{"type": "article", "raw": "@article{x}"}},
		{"bibliography", "bib", map[string]any{"type": "string"}},
		{"bibliography", "bib", map[string]any{"type": "ARTICLE"}},
		{"bibliography", "bib", map[string]any{"type": "article", "pages": "a\nb"}},
		{"bibliography", "bib", map[string]any{"type": "article", "editor": "a\u0085b"}},
		{"bibliography", "bib", map[string]any{"type": "article", "editor": "a\u202eb"}},
		{"bibliography", "bib", map[string]any{"type": "article", "month": "\u2028"}},
		{"bibliography", "csv", map[string]any{"type": "book"}},
		{"bibliography", "ris", map[string]any{"type": "book"}},
		{"pdf_upload", "bib", map[string]any{"type": "book"}},
	} {
		input := map[string]any{"entry_type": tc.entry, "format": tc.format, "target_dataset_id": "papers", "idempotency_key": "invalid",
			"items": []any{map[string]any{"paper": libraryDraft("a", "A", "10.1234/a")}, map[string]any{"paper": libraryDraft("b", "B", "10.1234/b"), "bibtex": tc.fields}}}
		if w := libraryRequest(t, "POST", "/imports", "papers", "owner", input); w.Code != 400 {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if got := readLibrary(t, "papers").Data.Papers; len(got) != 0 {
		t.Fatal("invalid batch partially written", got)
	}
}

func TestLibraryBibTeXPublicationLimits(t *testing.T) {
	parse := func(fields map[string]string, valid bool) {
		t.Helper()
		var got paperlibrary.BibTeXFields
		err := json.Unmarshal(marshal(fields), &got)
		if (err == nil) != valid || (valid && !maps.Equal(got, fields)) {
			t.Fatalf("valid=%t got error %v fields %v", valid, err, fields)
		}
	}
	for _, kind := range []string{"article", "inproceedings", "conference", "incollection", "book", "inbook", "proceedings", "phdthesis", "mastersthesis", "techreport", "misc", "unpublished", "manual", "booklet"} {
		parse(map[string]string{"type": kind}, true)
	}
	for field, size := range paperlibrary.BibTeXFieldLimits() {
		parse(map[string]string{"type": "book", field: strings.Repeat("著", size)}, true)
		parse(map[string]string{"type": "book", field: strings.Repeat("著", size+1)}, false)
	}
	line := strings.Repeat("Z", 512)
	max := map[string]string{"type": "book", "editor": strings.Repeat("文", 2048), "publisher": line, "address": line, "series": line, "institution": line[:508]}
	parse(max, true)
	max["institution"] += "X"
	parse(max, false)
	var fields paperlibrary.BibTeXFields
	if err := json.Unmarshal([]byte(`{"type":"article","type":"book"}`), &fields); err == nil {
		t.Fatal("duplicate property accepted")
	}
}
