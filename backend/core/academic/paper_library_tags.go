package academic

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func userLibraryTag(tag string) bool {
	return strings.TrimSpace(tag) != "" && tag != "paper" && !strings.HasPrefix(tag, "arxiv:")
}

// Keep the reusable names alongside the other per-library graph fields.
// RawMessage preserves unrelated fields in older or imported libraries.
func updateLibraryTagCatalog(tx *gorm.DB, dataset string, additions []string, remove string) error {
	state := orm.PaperLibraryLegacyState{DatasetID: dataset, ExtrasJSON: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&state).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=?", dataset).Take(&state).Error; err != nil {
		return err
	}
	var graph map[string]json.RawMessage
	if err := json.Unmarshal(state.ExtrasJSON, &graph); err != nil {
		return err
	}
	if graph == nil {
		graph = map[string]json.RawMessage{}
	}
	var catalog []string
	if raw := graph["collectionTags"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &catalog); err != nil {
			return err
		}
	}
	names := map[string]bool{}
	kept := []string{}
	for _, tag := range append(catalog, additions...) {
		if userLibraryTag(tag) && tag != remove && !names[tag] {
			names[tag] = true
			kept = append(kept, tag)
		}
	}
	graph["collectionTags"] = marshal(kept)
	return tx.Model(&state).Updates(map[string]any{"extras_json": marshal(graph), "updated_at": time.Now().UTC()}).Error
}

func rememberPaperTags(tx *gorm.DB, dataset string, names []string, existing ...json.RawMessage) error {
	for _, raw := range existing {
		var tags []string
		if err := json.Unmarshal(raw, &tags); err != nil {
			return err
		}
		names = append(names, tags...)
	}
	if !slices.ContainsFunc(names, userLibraryTag) {
		return nil
	}
	return updateLibraryTagCatalog(tx, dataset, names, "")
}

func DeleteLibraryTag(w http.ResponseWriter, r *http.Request) {
	dataset, _, ok := libraryAccess(w, r, true)
	if !ok {
		return
	}
	var input struct {
		Tag string `json:"tag"`
	}
	if !parseJSON(r, &input) || !userLibraryTag(input.Tag) || len(input.Tag) > 255 {
		replyError(w, 400, "INVALID_REQUEST", "请选择有效的论文集标签")
		return
	}
	ids := []string{}
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var entries []orm.PaperLibraryEntry
		if err := tx.Select("id", "tags_json", "removed_at").Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=?", dataset).Order("id").Find(&entries).Error; err != nil {
			return err
		}
		for _, entry := range entries {
			var tags []string
			if err := json.Unmarshal(entry.TagsJSON, &tags); err != nil {
				return err
			}
			if !slices.Contains(tags, input.Tag) {
				continue
			}
			tags = slices.DeleteFunc(tags, func(tag string) bool { return tag == input.Tag })
			if err := tx.Model(&orm.PaperLibraryEntry{}).Where("dataset_id=? AND id=?", dataset, entry.ID).Updates(map[string]any{
				"tags_json": marshal(tags), "revision": gorm.Expr("revision+1"), "updated_at": time.Now().UTC(),
			}).Error; err != nil {
				return err
			}
			if entry.RemovedAt == nil {
				ids = append(ids, entry.ID)
			}
		}
		return updateLibraryTagCatalog(tx, dataset, nil, input.Tag)
	})
	replyLibraryChanges(w, r, dataset, ids, err)
}
