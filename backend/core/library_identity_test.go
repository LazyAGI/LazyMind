package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLibraryIdentityChecksLiveReadAndWrite(t *testing.T) {
	for _, tc := range []struct {
		body  string
		write bool
		want  int
	}{
		{`{"sub":"owner","tenant_id":"t","permissions":["document.read"]}`, false, 204},
		{`{"data":{"sub":"owner","tenant_id":"t","permissions":["document.read","document.write"]}}`, true, 204},
		{`{"sub":"owner","tenant_id":"t","permissions":["document.read"]}`, true, 403},
		{`{"sub":"owner","tenant_id":"t","permissions":["document.write"]}`, true, 403},
		{`{"sub":"other","tenant_id":"t","role":"admin"}`, true, 401},
		{`{"sub":"owner","tenant_id":"other","role":"admin"}`, true, 401},
		{`{"sub":"owner","tenant_id":"t","role":"admin"}`, true, 204},
		{`{}`, false, 401},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/authservice/auth/validate" || r.Header.Get("Authorization") != "Bearer sample" {
				t.Error("bad validation request")
			}
			_, _ = io.WriteString(w, tc.body)
		}))
		t.Setenv("LAZYMIND_AUTH_SERVICE_URL", srv.URL)
		h := withLibraryIdentity(tc.write, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("X-User-Id", "owner")
		r.Header.Set("X-User-Role", "admin")
		r.Header.Set("X-Tenant-Id", "t")
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != 401 {
			t.Fatal("no token should be rejected")
		}
		r.Header.Set("Authorization", "Bearer sample")
		w = httptest.NewRecorder()
		h(w, r)
		srv.Close()
		if w.Code != tc.want {
			t.Errorf("%v status=%d", tc, w.Code)
		}
	}
}
