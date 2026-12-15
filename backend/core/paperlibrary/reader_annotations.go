package paperlibrary

import (
	"encoding/json"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// Annotations still live inside the legacy extensions column. Project only
// matching objects in SQL so historical snapshots, unrelated entries and
// notes are never materialized by a reader request. Keep the original JSON
// for highlight geometry and extension values beyond JS integer precision.
func readerAnnotations(db *gorm.DB, dataset string, ids []string, attachments []orm.PaperLibraryAttachment) (json.RawMessage, error) {
	if len(ids) == 0 || !db.Migrator().HasTable(&orm.PaperLibraryLegacyState{}) {
		return nil, nil
	}
	query := `SELECT a.value AS annotation FROM paper_library_legacy_states s,
 json_each(CAST(s.extras_json AS TEXT), '$.annotations') a
 WHERE s.dataset_id=? AND json_type(CAST(s.extras_json AS TEXT), '$.annotations')='array'
 AND CASE WHEN a.type='object' THEN json_extract(a.value,'$.paperId') END IN ?`
	if db.Dialector.Name() == "postgres" {
		query = `SELECT a.value::text AS annotation FROM paper_library_legacy_states s
  CROSS JOIN LATERAL json_array_elements(
   CASE WHEN json_typeof(s.extras_json::json->'annotations')='array'
   THEN s.extras_json::json->'annotations' ELSE '[]'::json END
  ) AS a(value)
  WHERE s.dataset_id=? AND a.value->>'paperId' IN ?`
	}
	var rows []struct{ Annotation string }
	if err := db.Raw(query, dataset, orm.StringIDSet(db, ids)).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	papers := map[string]bool{}
	owners := map[string]string{}
	for _, id := range ids {
		papers[id] = true
	}
	for _, a := range attachments {
		owners[a.ID] = a.PaperID
	}
	var extra struct {
		Annotations []json.RawMessage `json:"annotations"`
	}
	for _, row := range rows {
		raw := json.RawMessage(row.Annotation)
		var ref struct {
			PaperID      string `json:"paperId"`
			AttachmentID string `json:"attachmentId"`
		}
		if err := json.Unmarshal(raw, &ref); err != nil {
			return nil, err
		}
		if !papers[ref.PaperID] || (ref.AttachmentID != "" && owners[ref.AttachmentID] != ref.PaperID) {
			continue
		}
		extra.Annotations = append(extra.Annotations, raw)
	}
	if len(extra.Annotations) == 0 {
		return nil, nil
	}
	return json.Marshal(extra)
}
