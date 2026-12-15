package doc

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/store"
)

// A plain directory has exactly one list row per live Core document. Page
// before fetching external storage and task metadata. Keyword searches still
// need merged names, paths and tags, including external-only fields.
func loadDatasetDocuments(ctx context.Context, datasetID, keyword, pid string, applyPIDFilter bool, limit, offset int) ([]mergedDocRow, int64, error) {
	db := store.DB()
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	var docs []orm.Document
	var rows []mergedDocRow
	var total int64
	err := libraryRead(ctx, db, func(tx *gorm.DB) error {
		base := func() *gorm.DB {
			return tx.Model(&orm.Document{}).Where("dataset_id = ? AND deleted_at IS NULL", datasetID)
		}
		if keyword == "" {
			q := base()
			if applyPIDFilter {
				q = q.Where("COALESCE(p_id, '') = ?", pid)
			}
			if err := q.Count(&total).Error; err != nil || int64(offset) >= total {
				return err
			}
			return q.Order("updated_at DESC, id ASC").Limit(limit).Offset(offset).Find(&docs).Error
		}
		if !applyPIDFilter {
			pid = ""
		}
		candidates, err := libraryCandidates(base(), pid, keyword)
		if err != nil {
			return err
		}
		return withKeywordSource(ctx, db, tx, candidates, func(external *gorm.DB) error {
			ids, count, err := keywordPage(external, candidates, keyword, limit, offset)
			if err != nil {
				return err
			}
			total = count
			if len(ids) == 0 {
				return nil
			}
			if err := base().Where("id IN ?", orm.StringIDSet(tx, ids)).Find(&docs).Error; err != nil {
				return err
			}
			rows, _, err = mergeLibraryDocuments(ctx, tx, external, docs, datasetID, "", limit, 0)
			return err
		})
	})
	if err != nil {
		return nil, 0, err
	}
	if keyword == "" {
		rows, _, err = mergeLibraryDocuments(ctx, db, store.LazyLLMDB(), docs, datasetID, "", limit, 0)
		if err != nil {
			return nil, 0, err
		}
	} else if rows == nil {
		rows = []mergedDocRow{}
	}
	if err := applyDocumentProcessingStages(ctx, datasetID, rows); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func buildDocumentTreeRelPaths(ctx context.Context, rows []mergedDocRow) map[string]string {
	paths := make(map[string]string, len(rows))
	if len(rows) == 0 {
		return paths
	}
	byID := make(map[string]mergedDocRow, len(rows))
	for _, row := range rows {
		byID[row.DocID] = row
	}

	// Fetch missing parents a level at a time, scoped by library. Do not infer
	// membership from a matching ID in another library's global search results.
	seen := map[[2]string]bool{}
	frontier := rows
	for len(frontier) > 0 && ctx.Err() == nil {
		grouped := map[string][]string{}
		for _, row := range frontier {
			pid := strings.TrimSpace(row.PID)
			key := [2]string{row.DatasetID, pid}
			if _, ok := byID[pid]; ok || pid == "" || seen[key] {
				continue
			}
			seen[key] = true
			grouped[row.DatasetID] = append(grouped[row.DatasetID], pid)
		}
		frontier = nil
		for dataset, ids := range grouped {
			var parents []orm.Document
			db := store.DB()
			if err := db.WithContext(ctx).Select("id", "dataset_id", "p_id", "display_name").Where("dataset_id = ? AND id IN ? AND deleted_at IS NULL", dataset, orm.StringIDSet(db, ids)).Find(&parents).Error; err != nil {
				continue
			}
			for _, parent := range parents {
				row := mergedDocRow{DocID: parent.ID, DatasetID: parent.DatasetID, PID: parent.PID, DisplayName: parent.DisplayName}
				byID[parent.ID] = row
				frontier = append(frontier, row)
			}
		}
	}
	getDisplayName := func(row mergedDocRow) string {
		name := strings.TrimSpace(row.DisplayName)
		if name == "" {
			name = strings.TrimSpace(row.Filename)
		}
		if name == "" {
			name = row.DocID
		}
		return name
	}

	// A cycle or a dangling/cross-library parent is not a valid path. Preserve
	// the document's own name so it can still be identified and repaired.
	invalid := map[string]bool{}
	var build func(string) (string, bool)
	build = func(id string) (string, bool) {
		if path, ok := paths[id]; ok {
			return path, !invalid[id]
		}
		row, ok := byID[id]
		if !ok || invalid[id] {
			return "", false
		}
		invalid[id] = true
		name := getDisplayName(row)
		paths[id] = name
		if pid := strings.TrimSpace(row.PID); pid != "" {
			if parent, present := byID[pid]; !present || parent.DatasetID != row.DatasetID {
				return name, false
			}
			path, valid := build(pid)
			if !valid {
				return name, false
			}
			paths[id] = path + "/" + name
		}
		delete(invalid, id)
		return paths[id], true
	}
	for _, row := range rows {
		build(row.DocID)
	}
	return paths
}

func libraryRead(ctx context.Context, db *gorm.DB, read func(*gorm.DB) error) error {
	db = db.WithContext(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return read(db)
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if db.Dialector.Name() == orm.DriverPostgres {
		opts.Isolation = sql.LevelRepeatableRead
	}
	return db.Transaction(read, opts)
}

// Match and hydrate each source from the same snapshot. In local deployments
// the parser and Core often share one SQLite connection.
func withKeywordSource(ctx context.Context, db, tx *gorm.DB, candidates []libraryCandidate, read func(*gorm.DB) error) error {
	lazy := store.LazyLLMDB()
	if lazy.Statement.ConnPool == db.Statement.ConnPool {
		return read(tx)
	}
	for _, candidate := range candidates {
		if candidate.external != "" {
			return libraryRead(ctx, lazy, read)
		}
	}
	// A Core-only search remains available with the external service offline.
	return read(lazy)
}

type libraryCandidate struct {
	id, external        string
	updated             time.Time
	matched, storedPath bool
}

// Stream the Core fields once. Do not keep extension JSON, tags or display
// strings for every document. Matching in Go preserves Unicode case folding,
// literal '%' and '_' and the existing JSON decoding rules on both databases.
func libraryCandidates(query *gorm.DB, root, keyword string) ([]libraryCandidate, error) {
	rows, err := query.Select("id,lazyllm_doc_id,updated_at,display_name,create_user_name,tags,ext,p_id,document_type").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []libraryCandidate
	children := map[string][]int{}
	folders := map[string]bool{}
	rootIndex := -1
	for rows.Next() {
		var item libraryCandidate
		var name, creator string
		var parent, kind sql.NullString
		var tags, raw sql.RawBytes
		if err := rows.Scan(&item.id, &item.external, &item.updated, &name, &creator, &tags, &raw, &parent, &kind); err != nil {
			return nil, err
		}
		item.external = strings.TrimSpace(item.external)
		item.matched = mergedDocMatchesKeyword(mergedDocRow{DisplayName: name, Creator: creator, Tags: []byte(tags)}, keyword)
		var ext struct {
			StoredPath       string `json:"stored_path"`
			OriginalFilename string `json:"original_filename"`
		}
		if !item.matched || (root != "" && strings.TrimSpace(name) == "") {
			_ = json.Unmarshal(raw, &ext)
			path := strings.TrimSpace(ext.StoredPath)
			item.storedPath = path != ""
			item.matched = item.matched || strings.Contains(strings.ToLower(path), keyword)
		}
		if root != "" {
			pid := strings.TrimSpace(parent.String)
			children[pid] = append(children[pid], len(candidates))
			if resolveDocumentType(kind.String, strings.TrimSpace(firstNonEmpty(name, ext.OriginalFilename))) == "FOLDER" {
				folders[item.id] = true
			}
			if item.id == root {
				rootIndex = len(candidates)
			}
		}
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if root == "" {
		return candidates, nil
	}
	if rootIndex < 0 {
		return nil, fmt.Errorf("document not found")
	}
	// As in loadDocumentSubtree, include the root but never descend through
	// files, even in an inconsistent historical directory.
	scoped := []libraryCandidate{candidates[rootIndex]}
	for i := 0; i < len(scoped); i++ {
		id := scoped[i].id
		if !folders[id] {
			continue
		}
		for _, j := range children[id] {
			if j == rootIndex {
				return nil, fmt.Errorf("cycle in document subtree at %q", root)
			}
			scoped = append(scoped, candidates[j])
		}
	}
	return scoped, nil
}

func keywordPage(db *gorm.DB, candidates []libraryCandidate, keyword string, limit, offset int) ([]string, int64, error) {
	var externalIDs []string
	for _, item := range candidates {
		if item.external != "" && (!item.matched || item.updated.IsZero()) {
			externalIDs = append(externalIDs, item.external)
		}
	}
	type match struct {
		updated        time.Time
		filename, path bool
	}
	byID := make(map[string]match, len(externalIDs))
	if len(externalIDs) > 0 {
		rows, err := db.Table((readonlyorm.LazyLLMDocRow{}).TableName()).Select("doc_id,filename,path,updated_at").Where("doc_id IN ?", orm.StringIDSet(db, externalIDs)).Rows()
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, filename, path string
			var updated time.Time
			if err := rows.Scan(&id, &filename, &path, &updated); err != nil {
				return nil, 0, err
			}
			byID[id] = match{updated: updated, filename: strings.Contains(strings.ToLower(filename), keyword), path: strings.Contains(strings.ToLower(path), keyword)}
		}
		if err := rows.Err(); err != nil {
			return nil, 0, err
		}
	}
	hits := candidates[:0]
	for _, item := range candidates {
		if f, ok := byID[item.external]; ok {
			item.updated = firstNonZeroTime(item.updated, f.updated)
			// Display names never hide an external filename. Stored paths,
			// however, supersede the external path in mergeLibraryDocuments.
			item.matched = item.matched || f.filename || (!item.storedPath && f.path)
		}
		if item.matched {
			hits = append(hits, item)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].updated.Equal(hits[j].updated) {
			return hits[i].id < hits[j].id
		}
		return hits[i].updated.After(hits[j].updated)
	})
	total := int64(len(hits))
	if offset >= len(hits) {
		return nil, total, nil
	}
	page := hits[offset:][:min(limit, len(hits)-offset)]
	ids := make([]string, len(page))
	for i, hit := range page {
		ids[i] = hit.id
	}
	return ids, total, nil
}
