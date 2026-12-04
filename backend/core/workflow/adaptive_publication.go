package workflow

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common/orm"
)

// Publishing compares package content, not the editor save counter. Notes,
// canvas positions, YAML formatting and the allocated version label do not
// constitute a new workflow. Invalid YAML remains distinguishable and will
// still be rejected by publication validation.
func adaptivePublicationContent(files map[string]string) map[string]any {
	out := map[string]any{}
	for path, body := range adaptiveEditableFiles(files) {
		if path == "scenario/layout.json" || body == "" {
			continue
		}
		if path == "workflow.yaml" || path == "scenario/state.yml" {
			var value map[string]any
			if yaml.Unmarshal([]byte(body), &value) == nil && value != nil {
				delete(value, "x-layout")
				if path == "workflow.yaml" {
					delete(value, "version")
				} else if steps, err := adaptiveStepIndex(value["steps"]); err == nil {
					// The editor uses a list; generated packages may use a map.
					for _, entry := range steps {
						if step, ok := entry.(map[string]any); ok {
							delete(step, "id")
						}
					}
					value["steps"] = steps
				}
				out[path] = value
				continue
			}
		}
		out[path] = body
	}
	return out
}

func sameAdaptivePublication(a, b map[string]string) bool {
	return reflect.DeepEqual(adaptivePublicationContent(a), adaptivePublicationContent(b))
}

func adaptiveCanPublish(db *gorm.DB, v orm.WorkflowConversationVersion, files map[string]string) (bool, error) {
	if v.Ordinal == 0 {
		editable, err := adaptiveVersionEditable(db, v)
		if err != nil || !editable {
			return false, err
		}
	}
	reference := v.PublishedRevisionID
	if reference != "" {
		// Publication may project execution-only skips into reusable routing.
		// An unchanged conversation snapshot still refers to that same release.
		snapshot, err := adaptiveFiles(db, v.RevisionID)
		if err != nil {
			return false, err
		}
		if sameAdaptivePublication(files, snapshot) {
			return false, nil
		}
	}
	if reference == "" {
		if v.SourceVersionID == "" {
			return true, nil
		}
		// A manual draft copied from history has no new content to publish yet.
		reference = v.RevisionID
	}
	published, err := adaptiveFiles(db, reference)
	if err != nil {
		return false, err
	}
	return !sameAdaptivePublication(files, published), nil
}

func adaptiveLabelAfter(a, b string) bool {
	parse := func(label string) [3]int {
		var parts [3]int
		for i, p := range strings.Split(strings.TrimPrefix(label, "v"), ".") {
			if i < len(parts) {
				parts[i], _ = strconv.Atoi(p)
			}
		}
		return parts
	}
	x, y := parse(a), parse(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// Lock the source and formal resource before allocating a label. Conversation
// versions and the ordinary published package share one numeric sequence for
// this owner's workflow; labels are compared numerically, never lexically.
func adaptiveLatestLabel(tx *gorm.DB, s orm.WorkflowSession, baseID string) (string, error) {
	var resources []orm.WorkflowResource
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? OR plugin_ref=?", baseID, "user:"+s.CreateUserID+":"+s.WorkflowID).Order("id").Find(&resources).Error; err != nil {
		return "", err
	}
	latest := "v0.0"
	for _, resource := range resources {
		if resource.HeadRevisionID == "" {
			continue
		}
		files, err := adaptiveFiles(tx, resource.HeadRevisionID)
		if err != nil {
			return "", err
		}
		if label := adaptiveLabel(files, resource.Version); adaptiveLabelAfter(label, latest) {
			latest = label
		}
	}
	var versions []orm.WorkflowConversationVersion
	if err := tx.Table("workflow_conversation_versions AS v").Select("v.*").Joins("JOIN plugin_sessions AS s ON s.id=v.session_id").Where("s.create_user_id=? AND s.plugin_id=?", s.CreateUserID, s.WorkflowID).Find(&versions).Error; err != nil {
		return "", err
	}
	for _, v := range versions {
		for _, label := range []string{v.DisplayVersion, v.PublishedVersion} {
			if adaptiveLabelAfter(label, latest) {
				latest = label
			}
		}
	}
	return latest, nil
}

// The source remains the historical/run snapshot. The published manual edit
// receives its own conversation identity; publication never switches a live run.
func saveManualPublication(tx *gorm.DB, s orm.WorkflowSession, source orm.WorkflowConversationVersion, rev orm.WorkflowRevision, files map[string]string, label string) (string, error) {
	var newest orm.WorkflowConversationVersion
	if err := tx.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
		return "", err
	}
	raw, err := json.Marshal(adaptiveEditableFiles(files))
	if err != nil {
		return "", err
	}
	v := orm.WorkflowConversationVersion{ID: rev.ID, SessionID: s.ID, Ordinal: newest.Ordinal + 1,
		SourceVersionID: source.ID, SourceEditVersion: source.EditVersion, DisplayVersion: label,
		BaseResourceID: source.BaseResourceID, RevisionID: rev.ID, FilesJSON: string(raw),
		Summary: source.Summary, ChangesJSON: "[]", Outcome: "unknown", Selection: "unverified",
		EditVersion: 1, PublishedVersion: label, PublishedRevisionID: rev.ID,
		CreatedAt: rev.CreatedAt, UpdatedAt: rev.CreatedAt}
	if err := tx.Create(&v).Error; err != nil {
		return "", err
	}
	restoreID := source.RevisionID
	if source.PublishedRevisionID != "" {
		restoreID = source.PublishedRevisionID
	}
	restored, err := adaptiveFiles(tx, restoreID)
	if err != nil {
		return "", err
	}
	execution, err := adaptiveFiles(tx, source.RevisionID)
	if err != nil {
		return "", err
	}
	var original orm.WorkflowRevision
	if err := tx.First(&original, "id=?", restoreID).Error; err != nil {
		return "", err
	}
	raw, err = json.Marshal(adaptiveEditableFiles(restored))
	if err != nil {
		return "", err
	}
	if err := tx.Model(&source).Updates(map[string]any{"files_json": string(raw), "summary": original.Message,
		"edit_version": source.EditVersion + 1, "has_unvalidated_edits": !sameAdaptivePublication(restored, execution), "updated_at": rev.CreatedAt}).Error; err != nil {
		return "", err
	}
	return v.ID, nil
}
