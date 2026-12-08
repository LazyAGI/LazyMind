package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

var errAdaptiveConflict = errors.New("workflow changed; reload before saving or publishing")

func adaptiveFiles(db *gorm.DB, revisionID string) (map[string]string, error) {
	var entries []orm.WorkflowRevisionEntry
	if err := db.Where("revision_id=?", revisionID).Find(&entries).Error; err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, e := range entries {
		if e.BlobHash == nil || e.EntryType != "file" {
			continue
		}
		var b orm.WorkflowBlob
		if err := db.First(&b, "hash=?", *e.BlobHash).Error; err != nil {
			return nil, err
		}
		files[e.Path] = string(b.Content)
	}
	if files["workflow.yaml"] == "" || files["scenario/state.yml"] == "" {
		return nil, fmt.Errorf("workflow package is incomplete")
	}
	return files, nil
}

// Caller holds the resource lock. Both local and published revisions use the
// existing content-addressed package store, preserving skills and runtime files.
func saveAdaptiveRevision(tx *gorm.DB, resource *orm.WorkflowResource, files map[string]string, message, owner string) (orm.WorkflowRevision, error) {
	compiled := graphengine.Compile(files["workflow.yaml"], files["scenario/state.yml"], files["scenario/scenario.md"], graphengine.ProfilePublish)
	if !compiled.Valid {
		return orm.WorkflowRevision{}, fmt.Errorf("invalid workflow: %v", compiled.Diagnostics)
	}
	bytes := map[string][]byte{}
	for p, b := range files {
		bytes[p] = []byte(b)
	}
	now := time.Now().UTC()
	rev := orm.WorkflowRevision{ID: uuid.NewString(), WorkflowResourceID: resource.ID, ParentRevisionID: resource.HeadRevisionID, RevisionNo: resource.Version + 1, TreeHash: workflowTreeHash(bytes), CompiledGraph: compiled.Graph.JSON(), GraphHash: compiled.GraphHash, GraphSchemaVersion: graphengine.SchemaVersion, Message: message, CreatedBy: owner, CreatedAt: now}
	if resource.Status == "conversation" {
		rev.ConversationSessionID = strings.TrimPrefix(resource.WorkflowRef, "conversation:")
	}
	if err := tx.Create(&rev).Error; err != nil {
		return rev, err
	}
	for path, body := range files {
		sum := sha256.Sum256([]byte(body))
		hash := hex.EncodeToString(sum[:])
		blob := orm.WorkflowBlob{Hash: hash, Size: int64(len(body)), Content: []byte(body), Mime: "text/plain", FileType: "text", CreatedAt: now}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&blob).Error; err != nil {
			return rev, err
		}
		entry := orm.WorkflowRevisionEntry{RevisionID: rev.ID, Path: path, EntryType: "file", BlobHash: &hash, Size: int64(len(body)), Mode: 420, Mime: blob.Mime, FileType: blob.FileType}
		if err := tx.Create(&entry).Error; err != nil {
			return rev, err
		}
	}
	if err := tx.Model(resource).Updates(map[string]any{"head_revision_id": rev.ID, "version": rev.RevisionNo, "updated_at": now, "name": yamlScalar(files["workflow.yaml"], "name"), "description": yamlScalar(files["workflow.yaml"], "description"), "when_to_use": yamlScalar(files["workflow.yaml"], "when_to_use"), "contains_scripts": workflowContainsScripts(bytes), "status": resource.Status}).Error; err != nil {
		return rev, err
	}
	return rev, nil
}

func adaptiveEditableFiles(files map[string]string) map[string]string {
	out := map[string]string{}
	for path, body := range files {
		if path == "workflow.yaml" || path == "scenario/state.yml" || path == "scenario/scenario.md" || path == "scenario/driver.md" || path == "scenario/layout.json" || strings.HasPrefix(path, "scripts/") {
			out[path] = body
		}
	}
	return out
}
func adaptiveScripts(files map[string]string) map[string]string {
	out := map[string]string{}
	for path, body := range files {
		if strings.HasPrefix(path, "scripts/") {
			out[path] = body
		}
	}
	return out
}

func adaptiveLabel(files map[string]string, revisionNo int64) string {
	value := strings.TrimPrefix(yamlScalar(files["workflow.yaml"], "version"), "v")
	parts := strings.Split(value, ".")
	valid := len(parts) == 2 || len(parts) == 3
	for _, p := range parts {
		n, e := strconv.Atoi(p)
		if e != nil || n < 0 {
			valid = false
		}
	}
	if valid {
		return "v" + value
	}
	return fmt.Sprintf("v0.%d", revisionNo)
}
func nextAdaptiveLabel(label string) string {
	parts := strings.Split(strings.TrimPrefix(label, "v"), ".")
	if len(parts) == 2 {
		parts = append(parts, "0")
	}
	patch, _ := strconv.Atoi(parts[2])
	return fmt.Sprintf("v%s.%s.%d", parts[0], parts[1], patch+1)
}
func versionPayload(v orm.WorkflowConversationVersion) map[string]any {
	var out map[string]any
	raw, _ := json.Marshal(v)
	_ = json.Unmarshal(raw, &out)
	var changes []adaptiveOperation
	_ = json.Unmarshal([]byte(v.ChangesJSON), &changes)
	if changes == nil {
		changes = []adaptiveOperation{}
	}
	out["changes"] = changes
	out["isBaseline"] = v.Ordinal == 0
	var trial adaptiveTrial
	if json.Unmarshal([]byte(v.TrialJSON), &trial) == nil {
		if trial.Experiment != nil {
			out["experiment"] = trial.Experiment
		}
		decisions := []adaptiveReuseDecision{}
		if trial.Reuse != nil {
			for _, candidate := range trial.Reuse.Candidates {
				if candidate.Decision != nil {
					decisions = append(decisions, *candidate.Decision)
				}
			}
		}
		out["reuseDecisions"] = decisions
	}
	var comparison adaptiveDecision
	if json.Unmarshal([]byte(v.ComparisonJSON), &comparison) == nil && comparison.Selection != "" {
		out["comparison"] = comparison
	}
	return out
}

// Resolve each publication's immutable revision, not the resource's latest head.
// Content labels (v0.9.x) and formal revision numbers (v1, v2) are distinct.
func adaptiveVersionPayloads(db *gorm.DB, versions []orm.WorkflowConversationVersion) ([]map[string]any, error) {
	ids := []string{}
	for _, v := range versions {
		if v.Ordinal == 0 {
			ids = append(ids, v.RevisionID)
		}
		if v.PublishedRevisionID != "" {
			ids = append(ids, v.PublishedRevisionID)
		}
	}
	numbers := map[string]int64{}
	if len(ids) > 0 {
		var revisions []orm.WorkflowRevision
		if err := db.Select("id", "revision_no").Where("id IN ?", ids).Find(&revisions).Error; err != nil {
			return nil, err
		}
		for _, revision := range revisions {
			numbers[revision.ID] = revision.RevisionNo
		}
	}
	items := make([]map[string]any, 0, len(versions))
	for _, v := range versions {
		item := versionPayload(v)
		editable, err := adaptiveVersionEditable(db, v)
		if err != nil {
			return nil, err
		}
		item["editable"] = editable
		if v.Ordinal == 0 {
			number, ok := numbers[v.RevisionID]
			if !ok {
				return nil, gorm.ErrRecordNotFound
			}
			if !editable {
				item["baselineRevisionNo"] = number
			}
		}
		if v.PublishedRevisionID != "" {
			number, ok := numbers[v.PublishedRevisionID]
			if !ok {
				return nil, gorm.ErrRecordNotFound
			}
			item["publishedRevisionNo"] = number
		}
		items = append(items, item)
	}
	return items, nil
}
func ownedAdaptiveSession(db *gorm.DB, r *http.Request) (orm.WorkflowSession, error) {
	var s orm.WorkflowSession
	err := db.Where("id=? AND create_user_id=?", common.PathVar(r, "session_id"), common.UserID(r)).First(&s).Error
	return s, err
}
func adaptiveReplyError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, gorm.ErrRecordNotFound) {
		status = http.StatusNotFound
	}
	if errors.Is(err, errAdaptiveConflict) {
		status = http.StatusConflict
	}
	common.ReplyErr(w, err.Error(), status)
}
func adaptiveState(db *gorm.DB, s orm.WorkflowSession) (map[string]any, error) {
	var versions []orm.WorkflowConversationVersion
	if err := db.Where("session_id=?", s.ID).Order("ordinal DESC").Find(&versions).Error; err != nil {
		return nil, err
	}
	items, err := adaptiveVersionPayloads(db, versions)
	if err != nil {
		return nil, err
	}
	run, err := adaptiveRunPayload(db, s)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"run": run, "sessionId": s.ID, "stateVersion": s.StateVersion, "workflowMode": s.WorkflowMode, "enabled": s.AdaptiveEnabled, "currentVersionId": s.AdaptiveVersionID, "versions": items, "error": s.AdaptiveError, "supported": adaptiveHostSupported(s)}
	// Saving an answer and admitting its Chat turn are separate transactions.
	// Expose the unsent continuation durably, including after a page reload.
	if s.Status == SessionStatusActive && !s.Dismissed && s.WorkflowMode != "auto" && !controlstore.Controlled(s) && s.ControllerHost != "external-agent" {
		var binding nativeTurnBinding
		if s.ControlBindingJSON != "" {
			if err := json.Unmarshal([]byte(s.ControlBindingJSON), &binding); err != nil {
				return nil, err
			}
		}
		for _, v := range versions {
			if v.ID == s.AdaptiveVersionID && v.Question != "" && v.Answer != "" && v.Selection == "trial" && binding.AnswerVersionID != v.ID {
				out["answerContinuation"] = NativeControlCommand{SessionID: s.ID, Kind: "adaptive_answer", QuestionVersionID: v.ID, ExpectedStateVersion: s.StateVersion}
				break
			}
		}
	}
	return out, nil
}
func GetAdaptiveVersions(w http.ResponseWriter, r *http.Request) {
	s, err := ownedAdaptiveSession(store.DB().WithContext(r.Context()), r)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	out, err := adaptiveState(store.DB(), s)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	common.ReplyOK(w, out)
}
func SetAdaptiveEnabled(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	db := store.DB().WithContext(r.Context())
	err := common.TransactionWithSQLiteBusyRetry(r.Context(), db, func(tx *gorm.DB) error {
		s, err := ownedAdaptiveSession(tx.Clauses(clause.Locking{Strength: "UPDATE"}), r)
		if err != nil {
			return err
		}
		return ConfigureAdaptiveSession(r.Context(), tx, &s, req.Enabled)
	})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	GetAdaptiveVersions(w, r)
}
func GetAdaptiveVersion(w http.ResponseWriter, r *http.Request) {
	getAdaptiveVersion(w, r, common.PathVar(r, "version_id"))
}

func getAdaptiveVersion(w http.ResponseWriter, r *http.Request, versionID string) {
	s, err := ownedAdaptiveSession(store.DB(), r)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	var v orm.WorkflowConversationVersion
	if err := store.DB().Where("session_id=? AND id=?", s.ID, versionID).First(&v).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	items, err := adaptiveVersionPayloads(store.DB(), []orm.WorkflowConversationVersion{v})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	out := items[0]
	var files map[string]string
	if err := json.Unmarshal([]byte(v.FilesJSON), &files); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	out["files"] = files
	canPublish, err := adaptiveCanPublish(store.DB(), v, files)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	published, err := adaptivePublishedResource(store.DB(), s, v)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	if published != nil {
		out["publishedWorkflowRef"] = published.WorkflowRef
		out["currentRevisionId"] = published.HeadRevisionID
		out["currentRevisionNo"] = published.Version
	}
	if v.Ordinal == 0 {
		out["baselineRevisionId"] = v.RevisionID
	}
	out["canPublish"] = canPublish
	out["conversationId"] = s.ConversationID
	out["workflowName"] = yamlScalar(files["workflow.yaml"], "name")
	var baseline orm.WorkflowConversationVersion
	if err := store.DB().Where("session_id=? AND ordinal=0", s.ID).First(&baseline).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	// Use the pinned initial revision even for baselines edited by older clients.
	baseFiles, err := adaptiveFiles(store.DB(), baseline.RevisionID)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	if v.Ordinal == 0 && out["editable"] != true {
		files = adaptiveEditableFiles(baseFiles)
		out["files"] = files
	}
	out["baselineVersion"] = baseline.DisplayVersion
	out["baselineChanges"] = adaptiveBaselineChanges(adaptiveEditableFiles(baseFiles), files)
	// Only editable text files from the authorized, immutable baseline are exposed.
	// The UI compares these snapshots; planner prose is never treated as a diff.
	out["baselineFiles"] = adaptiveEditableFiles(baseFiles)
	if v.TrialJSON != "" {
		var trial adaptiveTrial
		if err := json.Unmarshal([]byte(v.TrialJSON), &trial); err != nil {
			adaptiveReplyError(w, err)
			return
		}
		out["adjustmentFeedback"] = trial.Feedback
	}
	common.ReplyOK(w, out)
}

type adaptiveEditRequest struct {
	ExpectedVersion int64  `json:"expectedVersion"`
	WorkflowYAML    string `json:"workflowYaml"`
	StateYAML       string `json:"stateYaml"`
	Scenario        string `json:"scenarioContent"`
	Scripts         string `json:"scriptsContent"`
	Layout          string `json:"stateLayoutContent"`
	Summary         string `json:"summary"`
}

func SaveAdaptiveVersion(w http.ResponseWriter, r *http.Request) {
	var req adaptiveEditRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	if utf8.RuneCountInString(req.Summary) > 600 {
		adaptiveReplyError(w, fmt.Errorf("version summary must be at most 600 characters"))
		return
	}
	err := common.TransactionWithSQLiteBusyRetry(r.Context(), store.DB(), func(tx *gorm.DB) error {
		s, err := ownedAdaptiveSession(tx.Clauses(clause.Locking{Strength: "UPDATE"}), r)
		if err != nil {
			return err
		}
		var v orm.WorkflowConversationVersion
		if err := tx.Where("session_id=? AND id=?", s.ID, common.PathVar(r, "version_id")).First(&v).Error; err != nil {
			return err
		}
		editable, err := adaptiveVersionEditable(tx, v)
		if err != nil {
			return err
		}
		if !editable {
			return fmt.Errorf("initial workflow version is read-only")
		}
		if v.EditVersion != req.ExpectedVersion {
			return errAdaptiveConflict
		}
		var files map[string]string
		if err := json.Unmarshal([]byte(v.FilesJSON), &files); err != nil {
			return err
		}
		// Partial invalid graphs can be saved while editing; publication validates.
		files["workflow.yaml"] = req.WorkflowYAML
		files["scenario/state.yml"] = req.StateYAML
		files["scenario/scenario.md"] = req.Scenario
		files["scenario/layout.json"] = req.Layout
		var scripts map[string]string
		if err := json.Unmarshal([]byte(req.Scripts), &scripts); err != nil {
			return err
		}
		for p := range files {
			if strings.HasPrefix(p, "scripts/") {
				delete(files, p)
			}
		}
		for p, b := range scripts {
			if !strings.HasPrefix(p, "scripts/") || strings.Contains(p, "..") || strings.Contains(p, "\\") {
				return fmt.Errorf("invalid script path")
			}
			files[p] = b
		}
		raw, _ := json.Marshal(adaptiveEditableFiles(files))
		summary := strings.TrimSpace(req.Summary)
		if summary == "" {
			summary = v.Summary
		}
		if string(raw) == v.FilesJSON && summary == v.Summary {
			return nil
		}
		snapshot, err := adaptiveFiles(tx, v.RevisionID)
		if err != nil {
			return err
		}
		hasUnvalidatedEdits := !sameAdaptivePublication(snapshot, files)
		// Editing the conversation copy never mutates a published revision. A
		// subsequent publish creates a new immutable revision from these edits.
		return tx.Model(&v).Updates(map[string]any{"files_json": string(raw), "summary": summary, "edit_version": v.EditVersion + 1, "has_unvalidated_edits": hasUnvalidatedEdits, "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	GetAdaptiveVersion(w, r)
}
func adaptiveDraft(files map[string]string, base orm.WorkflowResource) orm.WorkflowDraft {
	scripts := map[string]string{}
	for p, b := range files {
		if strings.HasPrefix(p, "scripts/") {
			scripts[p] = b
		}
	}
	raw, _ := json.Marshal(scripts)
	return orm.WorkflowDraft{WorkflowYAMLContent: files["workflow.yaml"], StateYAMLContent: files["scenario/state.yml"], ScenarioContent: files["scenario/scenario.md"], DriverContent: files["scenario/driver.md"], StateLayoutContent: files["scenario/layout.json"], ScriptsContent: string(raw), SourceType: base.SourceType, SourceSkillID: base.SourceSkillID, SourceSkillName: base.SourceSkillName, SourceSkillRevisionID: base.SourceSkillRevisionID, SourceSkillRevisionNo: base.SourceSkillRevisionNo, SourceSkillTreeHash: base.SourceSkillTreeHash}
}
func PublishAdaptiveVersion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExpectedVersion int64 `json:"expectedVersion"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	publishedID := common.PathVar(r, "version_id")
	err := common.TransactionWithSQLiteBusyRetry(r.Context(), store.DB(), func(tx *gorm.DB) error {
		s, err := ownedAdaptiveSession(tx.Clauses(clause.Locking{Strength: "UPDATE"}), r)
		if err != nil {
			return err
		}
		var v orm.WorkflowConversationVersion
		if err := tx.Where("session_id=? AND id=?", s.ID, common.PathVar(r, "version_id")).First(&v).Error; err != nil {
			return err
		}
		editable, err := adaptiveVersionEditable(tx, v)
		if err != nil {
			return err
		}
		if !editable {
			return fmt.Errorf("initial workflow version cannot be published")
		}
		// A lost response can be retried with the exact consumed editor revision.
		var prior orm.WorkflowConversationVersion
		lookup := tx.Where("session_id=? AND source_version_id=? AND source_edit_version=?", s.ID, v.ID, req.ExpectedVersion).First(&prior).Error
		if lookup == nil {
			publishedID = prior.ID
			return nil
		}
		if !errors.Is(lookup, gorm.ErrRecordNotFound) {
			return lookup
		}
		if v.EditVersion != req.ExpectedVersion {
			return errAdaptiveConflict
		}
		var files map[string]string
		if err := json.Unmarshal([]byte(v.FilesJSON), &files); err != nil {
			return err
		}
		canPublish, err := adaptiveCanPublish(tx, v, files)
		if err != nil || !canPublish {
			return err
		}
		latestLabel, err := adaptiveLatestLabel(tx, s, v.BaseResourceID)
		if err != nil {
			return err
		}
		var base orm.WorkflowResource
		if err := tx.First(&base, "id=?", v.BaseResourceID).Error; err != nil {
			return err
		}
		if extractWorkflowID(files["workflow.yaml"]) != base.WorkflowID {
			return fmt.Errorf("workflow identity cannot be changed when publishing a version")
		}
		snapshot, err := adaptiveFiles(tx, v.RevisionID)
		if err != nil {
			return err
		}
		// A generated initial version keeps its identity for its first release,
		// including edits made before publication. Later manual releases branch.
		initialPublication := v.Ordinal == 0 && v.PublishedRevisionID == ""
		manual := !initialPublication && (v.PublishedRevisionID != "" || !sameAdaptivePublication(snapshot, files))
		// Noneditable runtime assets stay byte-for-byte in the content-addressed store.
		inheritedScripts := reflect.DeepEqual(adaptiveScripts(snapshot), adaptiveScripts(files))
		for path := range adaptiveEditableFiles(snapshot) {
			delete(snapshot, path)
		}
		for path, body := range files {
			snapshot[path] = body
		}
		files = snapshot
		files, err = adaptivePortableFiles(tx, v, files)
		if err != nil {
			return err
		}
		diagnostics := authoringDiagnosticsForDraftWithOptions(r.Context(), tx, adaptiveDraft(files, base), authoringDiagnosticsOptions{
			AllowUnauditedScripts: common.RequestUserIsAdmin(r), PublishedScriptsUnchanged: inheritedScripts,
		})
		if !diagnostics.Valid {
			return fmt.Errorf("publication validation failed: %v", diagnostics.Diagnostics)
		}
		ref := "user:" + s.CreateUserID + ":" + base.WorkflowID
		var resource orm.WorkflowResource
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("plugin_ref=?", ref).First(&resource).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			resource = base
			resource.ID = uuid.NewString()
			resource.WorkflowRef = ref
			resource.OwnerUserID = s.CreateUserID
			resource.OwnerScope = ownerScope(s.CreateUserID)
			resource.RelativeRoot = "workflows/" + resource.OwnerScope + "/" + base.WorkflowID
			resource.HeadRevisionID = ""
			resource.Version = 0
			resource.Status = "active"
			resource.SourceDraftID = ""
			if resource.SourceType == "builtin" || resource.SourceType == generatedWorkflowSource {
				resource.SourceType = "user"
			}
			resource.CreatedAt = time.Now().UTC()
			resource.UpdatedAt = resource.CreatedAt
			inserted := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "plugin_ref"}}, DoNothing: true}).Create(&resource)
			if inserted.Error != nil {
				return inserted.Error
			}
			if inserted.RowsAffected == 0 {
				resource = orm.WorkflowResource{}
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("plugin_ref=?", ref).First(&resource).Error; err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		}
		label := v.DisplayVersion
		if manual {
			label = nextAdaptiveLabel(latestLabel)
		}
		if resource.HeadRevisionID != "" {
			head, err := adaptiveFiles(tx, resource.HeadRevisionID)
			if err != nil {
				return err
			}
			if !adaptiveLabelAfter(label, adaptiveLabel(head, resource.Version)) {
				label = nextAdaptiveLabel(latestLabel)
			}
		}
		var manifest map[string]any
		if err := yaml.Unmarshal([]byte(files["workflow.yaml"]), &manifest); err != nil {
			return err
		}
		manifest["version"] = strings.TrimPrefix(label, "v")
		body, err := yaml.Marshal(manifest)
		if err != nil {
			return err
		}
		files["workflow.yaml"] = string(body)
		resource.Status = "active"
		rev, err := saveAdaptiveRevision(tx, &resource, files, v.Summary, s.CreateUserID)
		if err != nil {
			return err
		}
		if resource.Version == 1 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&orm.UserWorkflowSetting{UserID: s.CreateUserID, WorkflowRef: resource.WorkflowRef, Enabled: false, CallMode: WorkflowCallModeDisabled, UpdatedAt: rev.CreatedAt}).Error; err != nil {
				return err
			}
		}
		if manual {
			publishedID, err = saveManualPublication(tx, s, v, rev, files, label)
			return err
		}
		return tx.Model(&v).Updates(map[string]any{"display_version": label, "published_version": label, "published_revision_id": rev.ID, "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	getAdaptiveVersion(w, r, publishedID)
}

// A transaction-local owner check is deliberately retained in addition to the
// route middleware: a version identifier from another conversation never works.

func ValidateAdaptiveVersion(w http.ResponseWriter, r *http.Request) {
	s, err := ownedAdaptiveSession(store.DB(), r)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	var v orm.WorkflowConversationVersion
	if err := store.DB().Where("session_id=? AND id=?", s.ID, common.PathVar(r, "version_id")).First(&v).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	var files map[string]string
	if err := json.Unmarshal([]byte(v.FilesJSON), &files); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	compiled := graphengine.Compile(files["workflow.yaml"], files["scenario/state.yml"], files["scenario/scenario.md"], graphengine.ProfileEditor)
	common.ReplyOK(w, compiled)
}

// Answers are idempotent by immutable question version and exact answer text.
func AnswerAdaptiveQuestion(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpectedStateVersion int64  `json:"expectedStateVersion"`
		Answer               string `json:"answer"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&input); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	input.Answer = strings.TrimSpace(input.Answer)
	if input.Answer == "" || len(input.Answer) > 16000 {
		adaptiveReplyError(w, fmt.Errorf("answer must contain 1–16000 bytes"))
		return
	}
	var out map[string]any
	err := common.TransactionWithSQLiteBusyRetry(r.Context(), store.DB(), func(tx *gorm.DB) error {
		s, err := ownedAdaptiveSession(tx.Clauses(clause.Locking{Strength: "UPDATE"}), r)
		if err != nil {
			return err
		}
		var version orm.WorkflowConversationVersion
		if err := tx.First(&version, "id=? AND session_id=?", common.PathVar(r, "version_id"), s.ID).Error; err != nil {
			return err
		}
		if version.Question == "" || s.WorkflowMode == "auto" || s.Dismissed {
			return errAdaptiveConflict
		}
		if version.Answer != "" {
			if version.Answer != input.Answer {
				return errAdaptiveConflict
			}
			out, err = adaptiveState(tx, s)
			return err
		}
		if s.StateVersion != input.ExpectedStateVersion || s.AdaptiveVersionID != version.ID {
			return errAdaptiveConflict
		}
		request, err := displaystate.PendingInput(tx, s)
		if err != nil {
			return err
		}
		if request == nil || !request.Adaptive {
			return errAdaptiveConflict
		}
		if err := answerAdaptiveInput(r.Context(), tx, &s, request, input.Answer); err != nil {
			return err
		}
		out, err = adaptiveState(tx, s)
		return err
	})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	common.ReplyOK(w, out)
}

// ConfigureAdaptiveSession initializes the shared version/run boundary under the session lock.
func ConfigureAdaptiveSession(ctx context.Context, tx *gorm.DB, s *orm.WorkflowSession, enabled bool) error {
	if enabled && !adaptiveHostSupported(*s) {
		return fmt.Errorf("automatic optimization requires the current workflow control protocol")
	}
	if enabled == s.AdaptiveEnabled {
		return nil
	}
	initialVersionID := s.AdaptiveVersionID
	if enabled && s.AdaptiveVersionID == "" {
		if _, err := loadSessionGraph(ctx, tx, s); err != nil {
			return err
		}
		var rev orm.WorkflowRevision
		if err := tx.First(&rev, "id=?", s.WorkflowRevisionID).Error; err != nil {
			return err
		}
		files, err := adaptiveFiles(tx, rev.ID)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(adaptiveEditableFiles(files))
		now := time.Now().UTC()
		v := orm.WorkflowConversationVersion{ID: uuid.NewString(), SessionID: s.ID, Ordinal: 0, DisplayVersion: adaptiveLabel(files, rev.RevisionNo), BaseResourceID: rev.WorkflowResourceID, RevisionID: rev.ID, FilesJSON: string(raw), Summary: "初始工作流版本", ChangesJSON: "[]", Outcome: "pending", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		s.AdaptiveVersionID = v.ID
	}
	if enabled {
		// A first opt-in may happen after dispatch. Protect those live attempts
		// too; historical terminal attempts must never acquire a pending barrier.
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Update("adaptive_boundary_pending", true).Error; err != nil {
			return err
		}
	}
	// A toggle controls future amendments, not the validity of an assessment
	// already reading the same execution snapshot. Commit checks this flag
	// under the session lock. Only creating the baseline changes graph state.
	updates := map[string]any{"adaptive_enabled": enabled, "adaptive_version_id": s.AdaptiveVersionID, "adaptive_error": ""}
	if s.AdaptiveVersionID != initialVersionID {
		updates["state_version"] = gorm.Expr("state_version + 1")
	}
	return tx.Model(s).Updates(updates).Error
}
