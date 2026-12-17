package academic

import (
	"fmt"
	"testing"

	"lazymind/core/paperlibrary"
	"lazymind/core/pdfir"
)

func TestLibraryProcessingMatchesPrimaryPDFByPaperID(t *testing.T) {
	view := paperlibrary.View{Data: paperlibrary.Data{
		Papers: []paperlibrary.Paper{{ID: "one"}, {ID: "two"}, {ID: "three", Parse: "ready"}},
		Attachments: []paperlibrary.Attachment{
			{Kind: "pdf", PaperID: "two", ContentRef: "bad", IsPrimary: true},
			{Kind: "pdf", PaperID: "one", ContentRef: "ok", IsPrimary: true},
			{Kind: "pdf", PaperID: "one", ContentRef: "draft"},
			{Kind: "pdf", PaperID: "absent", ContentRef: "bad", IsPrimary: true},
			{Kind: "supplement", PaperID: "three", ContentRef: "bad", IsPrimary: true},
		},
	}}
	applyLibraryProcessing(&view, nil, map[string]pdfir.StructureStatus{
		"bad":   {Status: "failed", ErrorMessage: "missing source"},
		"ok":    {Status: "ready"},
		"draft": {Status: "running"},
	})
	if !view.Active || view.Data.Attachments[2].Parse != "parsing" {
		t.Fatal("active secondary PDF was not observed")
	}
	for i, want := range []struct{ status, message string }{
		{"ready", ""}, {"failed", "missing source"}, {"unknown", ""},
	} {
		if got := view.Data.Papers[i]; got.Parse != want.status || got.ProcessingError != want.message {
			t.Errorf("paper %q got %q / %q, want %q / %q", got.ID, got.Parse, got.ProcessingError, want.status, want.message)
		}
	}
}

func BenchmarkLibraryProcessing(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			view := paperlibrary.View{Data: paperlibrary.EmptyData()}
			structures := make(map[string]pdfir.StructureStatus, size)
			for i := range size {
				id := fmt.Sprintf("paper-%08d", i)
				view.Data.Papers = append(view.Data.Papers, paperlibrary.Paper{ID: id})
				view.Data.Attachments = append(view.Data.Attachments, paperlibrary.Attachment{
					Kind: "pdf", PaperID: id, ContentRef: id, IsPrimary: true,
				})
				structures[id] = pdfir.StructureStatus{Status: "ready"}
			}
			b.ReportAllocs()
			for b.Loop() {
				applyLibraryProcessing(&view, nil, structures)
			}
		})
	}
}
