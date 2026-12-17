package academic

import (
	"lazymind/core/paperlibrary"
	"net/http/httptest"
	"testing"
)

func TestPaperListRevalidation(t *testing.T) {
	v := paperlibrary.View{Data: paperlibrary.EmptyData(), CanWrite: true}
	send := func(user, dataset, previous string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/core/academic/library", nil)
		if previous != "" {
			r.Header.Set("If-None-Match", previous)
		}
		w := httptest.NewRecorder()
		replyPaperList(w, r, user, dataset, v)
		return w
	}
	first := send("u", "d", "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || first.Body.Len() == 0 || first.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("initial %v", first)
	}
	if w := send("u", "d", tag); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
		t.Fatalf("recheck %v", w)
	}
	for _, pair := range [][2]string{{"other", "d"}, {"u", "other"}} {
		if w := send(pair[0], pair[1], tag); w.Code != 200 || w.Header().Get("ETag") == tag {
			t.Fatal("validator crossed principal or collection")
		}
	}
	v.CanWrite = false
	if w := send("u", "d", tag); w.Code != 200 || w.Header().Get("ETag") == tag {
		t.Fatal("permission change missed")
	}
	v.CanWrite = true
	v.Data.Notes = append(v.Data.Notes, paperlibrary.Note{ID: "new"})
	if w := send("u", "d", tag); w.Code != 200 || w.Header().Get("ETag") == tag {
		t.Fatal("note change missed")
	}
}
