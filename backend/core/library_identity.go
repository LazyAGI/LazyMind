package main

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"lazymind/core/common"
)

// The gateway checks a generated route map. During a rolling update that map
// may predate these endpoints. A cross-library copy needs BOTH permissions,
// while listing two permissions in the route map only requires one of them.
func withLibraryIdentity(write bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		user := common.UserID(r)
		token := strings.TrimSpace(r.Header.Get("Authorization"))
		if user == "" || token == "" {
			common.ReplyErr(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var reply struct {
			common.CurrentIdentity
			Data *common.CurrentIdentity `json:"data"`
		}
		if err := common.ApiPost(r.Context(), common.AuthServiceBaseURL()+"/auth/validate", nil,
			map[string]string{"Authorization": token}, &reply, 5*time.Second); err != nil {
			common.ReplyErr(w, "account verification unavailable", http.StatusServiceUnavailable)
			return
		}
		id := reply.CurrentIdentity
		if reply.Data != nil {
			id = *reply.Data
		}
		if id.Subject != user || id.TenantID != strings.TrimSpace(r.Header.Get("X-Tenant-Id")) {
			common.ReplyErr(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if id.Role != "admin" && !slices.Contains(id.Permissions, "*") &&
			(!slices.Contains(id.Permissions, "document.read") || write && !slices.Contains(id.Permissions, "document.write")) {
			common.ReplyErr(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Header.Set("X-User-Role", id.Role)
		next(w, r)
	}
}
