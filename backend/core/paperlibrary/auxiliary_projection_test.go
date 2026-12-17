package paperlibrary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func decodedProjection(t *testing.T, d Data) map[string]any {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var projected map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&projected); err != nil {
		t.Fatal(err)
	}
	return projected
}

func TestEmptyAuxiliaryMatchesEntityProjection(t *testing.T) {
	for _, d := range []Data{{}, {
		Legacy:      json.RawMessage(`{"old":{"id":9007199254740993},"papers":[{"id":"removed"}]}`),
		Folders:     []Folder{{ID: "folder", Name: "目录"}},
		Papers:      []Paper{{ID: "paper", Metadata: Metadata{Title: "<A & B>", Identifiers: Identifiers{DOI: "10.1000/a"}}}},
		Attachments: []Attachment{{ID: "pdf", PaperID: "paper", AcademicState: &AcademicState{Revision: 3}}},
		Notes:       []Note{{ID: "note", PaperID: "paper", Source: &NoteSource{Quote: "证据", Page: 2}}},
	}} {
		// Force the existing per-entity projection, without adding any fields.
		d.Extra = json.RawMessage(`{"folders":[],"papers":[],"attachments":[],"notes":[]}`)
		want := decodedProjection(t, d)
		for _, key := range []string{"folders", "papers", "attachments", "notes"} {
			if _, ok := want[key].([]any); !ok {
				t.Fatalf("%s is not an array", key)
			}
		}
		for _, raw := range []string{"", "{}", " { } ", "null"} {
			d.Extra = json.RawMessage(raw)
			if got := decodedProjection(t, d); !reflect.DeepEqual(got, want) {
				t.Fatalf("extra %q: got %#v, want %#v", raw, got, want)
			}
		}
	}
}

func TestAuxiliaryProjectionPreservesUnknownFieldsAndRejectsInvalidJSON(t *testing.T) {
	d := Data{Papers: []Paper{{ID: "p", Metadata: Metadata{Title: "new"}}}, Extra: json.RawMessage(`{"future":9007199254740993,"papers":[{"id":"p","metadata":{"title":"old","identifiers":{"futureID":"x"}}},{"id":"removed"}]}`)}
	got := decodedProjection(t, d)
	papers := got["papers"].([]any)
	meta := papers[0].(map[string]any)["metadata"].(map[string]any)
	if got["future"] != json.Number("9007199254740993") || len(papers) != 1 || meta["title"] != "new" || meta["identifiers"].(map[string]any)["futureID"] != "x" {
		t.Fatalf("lost projected state: %#v", got)
	}
	for _, raw := range []string{" ", "{", "[]", `{"papers":{}}`} {
		d.Extra = json.RawMessage(raw)
		if _, err := json.Marshal(d); err == nil {
			t.Errorf("accepted invalid extras: %q", raw)
		}
	}
}

func BenchmarkLibraryViewEncoding(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		view := View{Data: EmptyData()}
		for i := range n {
			id := fmt.Sprintf("paper-%08d", i)
			view.Data.Papers = append(view.Data.Papers, Paper{ID: id, AcademicWorkID: id, Metadata: Metadata{Title: "Synthetic working paper " + id, Authors: []string{"A. Simple", "B. Extra"}, Abstract: strings.Repeat("abc ", 300), Year: 2024}, AttachmentIDs: []string{id}, NoteIDs: []string{}, Tags: []string{}, Revision: 1})
			view.Data.Attachments = append(view.Data.Attachments, Attachment{ID: id, PaperID: id, Name: id + ".pdf", Kind: "pdf", IsPrimary: true, Available: true, ContentRef: id, Parse: "ready"})
		}
		for _, tc := range []struct{ name, extra string }{{"none", ""}, {"empty", "{}"}} {
			b.Run(fmt.Sprintf("%d/%s", n, tc.name), func(b *testing.B) {
				view.Data.Extra = json.RawMessage(tc.extra)
				b.ReportAllocs()
				for b.Loop() {
					if _, err := json.Marshal(view); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestAuxiliaryProjectionMatchesDecodedIDsOnly(t *testing.T) {
	d := Data{Extra: json.RawMessage(`{"papers":[
		{"id":"a&b","collectionIds":["amp"],"metadata":{"citationKeys":["amp"]}},
		{"id":"a<b","collectionIds":["lt"],"metadata":{"citationKeys":["lt"]}},
		{"id":"a>b","collectionIds":["gt"],"metadata":{"citationKeys":["gt"]}},
		{"id":"\u0061","collectionIds":["escaped"],"metadata":{"citationKeys":["escaped"]}},
		{"collectionIds":["absent"]},{"id":null,"collectionIds":["null"]},{"id":"","collectionIds":["empty"]},{"id":1,"collectionIds":["number"]}
	]}`)}
	for _, id := range []string{"a>b", "a&b", "a<b", "a", "", "1"} {
		d.Papers = append(d.Papers, Paper{ID: id})
	}
	for i, v := range decodedProjection(t, d)["papers"].([]any) {
		p := v.(map[string]any)
		key := []string{"gt", "amp", "lt", "escaped", "", ""}[i]
		var want any
		if key != "" {
			want = []any{key}
		}
		if !reflect.DeepEqual(p["collectionIds"], want) || !reflect.DeepEqual(p["metadata"].(map[string]any)["citationKeys"], want) {
			t.Errorf("wrong extensions on %q: %#v", p["id"], p)
		}
	}
}
