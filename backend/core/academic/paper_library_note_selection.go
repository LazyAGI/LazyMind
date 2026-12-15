package academic

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"lazymind/core/common"
	"lazymind/core/paperlibrary"
	"lazymind/core/store"
)

// ReadLibraryNotes returns a selection, not a library snapshot. POST keeps
// large sets of IDs out of URLs. The caller checks again at export time.
func ReadLibraryNotes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	dataset, _, ok := libraryAccess(w, r, false)
	if !ok {
		return
	}
	var input struct {
		IDs []string `json:"paper_ids"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || len(input.IDs) == 0 {
		replyError(w, 400, "INVALID_REQUEST", "请选择需要整理笔记的论文")
		return
	}
	seen := make(map[string]bool, len(input.IDs))
	for _, id := range input.IDs {
		if !paperlibrary.ValidID(id) || strings.TrimSpace(id) != id || strings.ContainsRune(id, 0) || seen[id] {
			replyError(w, 400, "INVALID_REQUEST", "论文选择无效，请重新选择")
			return
		}
		seen[id] = true
	}
	view, err := paperlibrary.LoadWithOptions(r.Context(), store.DB(), dataset, "", input.IDs, paperlibrary.LoadOptions{NoteSelection: true, OmitArchive: true})
	if err != nil {
		replyLibraryError(w, err)
		return
	}
	if len(view.Data.Papers) != len(seen) {
		replyError(w, 409, "PAPER_SELECTION_CHANGED", "所选论文已变化，请刷新后重新选择")
		return
	}
	for i := range view.Data.Papers {
		view.Data.Papers[i].Metadata.Abstract = ""
	}
	common.ReplyJSON(w, map[string]any{"dataset_id": dataset, "selection": view.Data})
}
