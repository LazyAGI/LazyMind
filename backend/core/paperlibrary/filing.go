package paperlibrary

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common/orm"
)

// FolderMemberIDs finds supplementary memberships that a folder_id query misses.
// The caller holds the folders locked, so no concurrent move can add these IDs.
func FolderMemberIDs(tx *gorm.DB, dataset string, folders []string) ([]string, error) {
	var state orm.PaperLibraryLegacyState
	err := tx.Where("dataset_id=?", dataset).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var graph struct {
		Papers []struct {
			ID            string
			CollectionIDs []string
		}
	}
	if err := json.Unmarshal(state.ExtrasJSON, &graph); err != nil {
		return nil, err
	}
	removed := map[string]bool{}
	for _, id := range folders {
		removed[id] = true
	}
	var ids []string
	for _, paper := range graph.Papers {
		for _, id := range paper.CollectionIDs {
			if removed[id] {
				ids = append(ids, paper.ID)
				break
			}
		}
	}
	return ids, nil
}

// MoveEntries updates a whole batch after its entry revisions have been locked.
// The normalized folder is the primary membership. Auxiliary IDs may or may
// not repeat it. Keep the full membership set and write the graph only once.
func MoveEntries(tx *gorm.DB, dataset string, rows []orm.PaperLibraryEntry, source *string, target string) error {
	state := orm.PaperLibraryLegacyState{DatasetID: dataset, ExtrasJSON: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&state).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=?", dataset).Take(&state).Error; err != nil {
		return err
	}
	var graph map[string]any
	if err := decodeAuxiliaryJSON(state.ExtrasJSON, &graph); err != nil {
		return err
	}
	items, ok := graph["papers"].([]any)
	if graph == nil || !ok && graph["papers"] != nil {
		return ErrConflict
	}
	// Older archives could contain collection IDs outside the folder tree.
	// Preserve them, but do not promote one to the normalized primary.
	var valid map[string]bool
	if source != nil && target == "" {
		var ids []string
		if err := tx.Model(&orm.PaperLibraryFolder{}).Where("dataset_id=?", dataset).Pluck("id", &ids).Error; err != nil {
			return err
		}
		valid = make(map[string]bool, len(ids))
		for _, id := range ids {
			valid[id] = true
		}
	}
	byID := make(map[string]map[string]any, len(items))
	for _, item := range items {
		entity, _ := item.(map[string]any)
		id, _ := entity["id"].(string)
		byID[id] = entity
	}
	changed := false
	for _, row := range rows {
		entity := byID[row.ID]
		primary, members, update, err := moveMembership(row.FolderID, entity["collectionIds"], source, target, valid)
		if err != nil {
			return err
		}
		if !update {
			continue
		}
		changed = true
		if entity == nil {
			entity = map[string]any{"id": row.ID}
			items = append(items, entity)
		}
		entity["collectionIds"] = members
		row.FolderID = primary
		if err := SaveEntry(tx, &row); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	graph["papers"] = items
	raw, err := json.Marshal(graph)
	if err != nil {
		return err
	}
	return tx.Model(&state).Updates(map[string]any{"extras_json": raw, "updated_at": time.Now().UTC()}).Error
}

func moveMembership(primary string, raw any, source *string, target string, valid map[string]bool) (string, []string, bool, error) {
	members := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			members = append(members, id)
			seen[id] = true
		}
	}
	// Legacy clients requested replacement of every membership.
	if source == nil {
		add(target)
		return target, members, true, nil
	}
	add(primary)
	if raw != nil {
		ids, ok := raw.([]any)
		if !ok {
			return "", nil, false, ErrConflict
		}
		for _, v := range ids {
			id, ok := v.(string)
			if !ok {
				return "", nil, false, ErrConflict
			}
			add(id)
		}
	}
	if *source != "" && !seen[*source] {
		return "", nil, false, ErrConflict
	}
	if *source == target || *source == "" && seen[target] {
		return primary, members, false, nil
	}
	if *source != "" {
		members = slices.DeleteFunc(members, func(id string) bool { return id == *source })
	}
	add(target)
	if primary == "" || primary == *source {
		primary = target
		if primary == "" {
			for _, id := range members {
				if valid[id] {
					primary = id
					break
				}
			}
		}
	}
	if primary != "" && members[0] != primary {
		members = slices.DeleteFunc(members, func(id string) bool { return id == primary })
		members = append([]string{primary}, members...)
	}
	return primary, members, true, nil
}
