package workflow

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/algo"
	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/store"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

// uuidPattern matches a standard UUID v4 string (8-4-4-4-12 hex digits with hyphens).
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// workflowIDPattern extracts the `id:` field from workflow.yaml.
// Matches bare or single/double-quoted values on a line of its own.
var workflowIDPattern = regexp.MustCompile(`(?m)^id:\s*["']?([^"'\n]+?)["']?\s*$`)

// extractWorkflowID returns the plugin id from a workflow.yaml string, or "" if not found.
func extractWorkflowID(yamlContent string) string {
	if m := workflowIDPattern.FindStringSubmatch(yamlContent); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func setWorkflowYAMLUpdate(updates map[string]any, yamlContent string) {
	// GORM treats map keys as physical column names. The persistence schema
	// deliberately retains plugin_id as a compatibility boundary. // workflow-naming: persistence
	updates["plugin_yaml_content"] = yamlContent          // workflow-naming: persistence
	updates["plugin_id"] = extractWorkflowID(yamlContent) // workflow-naming: persistence
}

func replaceWorkflowYAMLID(content, workflowID string) string {
	idLine := "id: " + workflowID
	if workflowIDPattern.MatchString(content) {
		return workflowIDPattern.ReplaceAllString(content, idLine)
	}
	return idLine + "\n" + content
}

var generatingStatusesForResponse = map[string]bool{
	generateStatusAnalyzing:    true,
	generateStatusGenerating:   true,
	generateStatusBriefDone:    true,
	generateStatusSkeletonDone: true,
	generateStatusStateDone:    true,
}

// isBuiltinWorkflowID returns true when id does not look like a UUID.
// Built-in plugin IDs are human-readable strings (e.g. "image-workflow"),
// while user draft IDs are always UUID v4 strings generated on creation.
// This check is a first-line defence; the DB query's WHERE created_by=userID
// would reject any mistaken match anyway, but returning 403 explicitly avoids
// confusing "not found" responses and makes the intent clear.
func isBuiltinWorkflowID(id string) bool {
	return !uuidPattern.MatchString(strings.ToLower(id))
}

// draftResponse is the JSON shape returned for a single WorkflowDraft.
type draftResponse struct {
	AuthoringContext      json.RawMessage `json:"authoring_context,omitempty"`
	ID                    string          `json:"id"`
	Name                  string          `json:"name"`
	Content               string          `json:"content"`
	WorkflowYAMLContent   string          `json:"workflow_yaml_content"`
	StateYAMLContent      string          `json:"state_yaml_content"`
	StateLayoutContent    string          `json:"state_layout_content"`
	ScenarioContent       string          `json:"scenario_content"`
	DriverContent         string          `json:"driver_content"`
	ScriptsContent        string          `json:"scripts_content"`
	DesignBriefContent    string          `json:"design_brief_content"`
	GenerateStatus        string          `json:"generate_status"`
	GenerateError         string          `json:"generate_error"`
	GenerateWarning       string          `json:"generate_warning"`
	Version               int             `json:"version"`
	CreatedBy             string          `json:"created_by"`
	CreatedAt             string          `json:"created_at"`
	UpdatedAt             string          `json:"updated_at"`
	SourceType            string          `json:"source_type"`
	SourceSkillID         string          `json:"source_skill_id"`
	SourceSkillName       string          `json:"source_skill_name"`
	SourceSkillRevisionID string          `json:"source_skill_revision_id"`
	SourceSkillRevisionNo int64           `json:"source_skill_revision_no"`
	SourceSkillTreeHash   string          `json:"source_skill_tree_hash"`
	SourceAnalysisID      string          `json:"source_analysis_id"`
	Published             bool            `json:"published"`
	PublishedWorkflowRef  string          `json:"published_workflow_ref"`
	CurrentRevisionID     string          `json:"current_revision_id"`
	CurrentRevisionNo     int64           `json:"current_revision_no"`
	PublishedStatus       string          `json:"published_status"`
	BaseRevisionID        string          `json:"base_revision_id"`
	DraftDirty            bool            `json:"draft_dirty"`
	LastRepairRunID       string          `json:"last_repair_run_id"`
	GenerateJobStatus     string          `json:"generate_job_status"`
	GenerateProgress      int64           `json:"generate_progress"`
	GenerateProgressTotal int64           `json:"generate_progress_total"`
	GenerateAttemptCount  int             `json:"generate_attempt_count"`
	GenerateMaxAttempts   int             `json:"generate_max_attempts"`
}

func toDraftResponse(d orm.WorkflowDraft) draftResponse {
	return draftResponse{
		AuthoringContext:      json.RawMessage(d.AuthoringContextJSON),
		ID:                    d.ID,
		Name:                  d.Name,
		Content:               d.Content,
		WorkflowYAMLContent:   d.WorkflowYAMLContent,
		StateYAMLContent:      d.StateYAMLContent,
		StateLayoutContent:    d.StateLayoutContent,
		ScenarioContent:       d.ScenarioContent,
		DriverContent:         d.DriverContent,
		ScriptsContent:        d.ScriptsContent,
		DesignBriefContent:    d.DesignBriefContent,
		GenerateStatus:        d.GenerateStatus,
		GenerateError:         d.GenerateError,
		GenerateWarning:       d.GenerateWarning,
		Version:               d.Version,
		CreatedBy:             d.CreatedBy,
		CreatedAt:             d.CreatedAt.Format(time.RFC3339),
		UpdatedAt:             d.UpdatedAt.Format(time.RFC3339),
		SourceType:            d.SourceType,
		SourceSkillID:         d.SourceSkillID,
		SourceSkillName:       d.SourceSkillName,
		SourceSkillRevisionID: d.SourceSkillRevisionID,
		SourceSkillRevisionNo: d.SourceSkillRevisionNo,
		SourceSkillTreeHash:   d.SourceSkillTreeHash,
		SourceAnalysisID:      d.SourceAnalysisID,
		BaseRevisionID:        d.BaseRevisionID,
	}
}

func toEnrichedDraftResponse(db *gorm.DB, d orm.WorkflowDraft) draftResponse {
	resp := toDraftResponse(d)
	var repairRun orm.WorkflowRepairRun
	if db.Where("draft_id=?", d.ID).Order("created_at DESC").First(&repairRun).Error == nil {
		resp.LastRepairRunID = repairRun.ID
	}
	if generatingStatusesForResponse[d.GenerateStatus] {
		var job orm.AsyncJob
		if db.Where("resource_type=? AND resource_id=? AND job_type=? AND status IN ?", "workflow_draft", d.ID, workflowDraftGenerateJobType, []string{string(asyncjob.StatusPending), string(asyncjob.StatusRunning)}).
			Order("updated_at DESC").
			First(&job).Error == nil {
			resp.GenerateJobStatus = job.Status
			resp.GenerateProgress = job.ProgressCurrent
			resp.GenerateProgressTotal = job.ProgressTotal
			resp.GenerateAttemptCount = job.AttemptCount
			resp.GenerateMaxAttempts = job.MaxAttempts
		}
	}
	if d.WorkflowID != "" {
		var p orm.WorkflowResource
		// Conversation snapshots share workflow ID and owner with the published
		// resource; only the canonical user reference owns the formal head.
		ref := "user:" + d.CreatedBy + ":" + d.WorkflowID
		if db.Where("plugin_ref=? AND owner_user_id=?", ref, d.CreatedBy).First(&p).Error == nil {
			resp.Published, resp.PublishedWorkflowRef = true, p.WorkflowRef
			resp.CurrentRevisionID, resp.CurrentRevisionNo, resp.PublishedStatus = p.HeadRevisionID, p.Version, p.Status
			// The workflow row combines its authoring draft and formal publication.
			// A publication from a conversation also updates that row's timestamp,
			// without changing draft contents or its optimistic-lock version.
			if p.UpdatedAt.After(d.UpdatedAt) {
				resp.UpdatedAt = p.UpdatedAt.Format(time.RFC3339)
			}
			baseID := d.BaseRevisionID
			if baseID == "" {
				baseID = p.HeadRevisionID
			}
			resp.BaseRevisionID = baseID
			var base orm.WorkflowRevision
			if db.Where("id=? AND plugin_resource_id=?", baseID, p.ID).First(&base).Error == nil {
				if files, err := workflowFiles(d); err == nil {
					resp.DraftDirty = workflowTreeHash(files) != base.TreeHash
				}
			}
		}
	}
	return resp
}

// ListWorkflowDrafts handles GET /workflow-drafts
// Returns the drafts owned by the current user, paginated.
func ListWorkflowDrafts(w http.ResponseWriter, r *http.Request) {
	userID := common.UserID(r)
	if userID == "" {
		common.ReplyErr(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("page_size")
	page := 1
	pageSize := 20
	if n, err := strconv.Atoi(pageStr); err == nil && n > 0 {
		page = n
	}
	if n, err := strconv.Atoi(pageSizeStr); err == nil && n > 0 && n <= 100 {
		pageSize = n
	}
	offset := (page - 1) * pageSize

	db := store.DB()
	var total int64
	if err := db.Model(&orm.WorkflowDraft{}).Where("created_by = ? AND deleted_at IS NULL", userID).Count(&total).Error; err != nil {
		common.ReplyErr(w, "query failed", http.StatusInternalServerError)
		return
	}

	var drafts []orm.WorkflowDraft
	if err := db.Where("created_by = ? AND deleted_at IS NULL", userID).
		Order("updated_at DESC").
		Limit(pageSize).
		Offset(offset).
		Find(&drafts).Error; err != nil {
		common.ReplyErr(w, "query failed", http.StatusInternalServerError)
		return
	}

	records := make([]draftResponse, 0, len(drafts))
	for _, d := range drafts {
		records = append(records, toEnrichedDraftResponse(db, d))
	}

	common.ReplyOK(w, map[string]any{
		"records": records,
		"total":   total,
	})
}

// CreateWorkflowDraft handles POST /workflow-drafts
// Body: { "name": "...", "content": "...", "source_type": "blank|ai|skill" }
func CreateWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	userID := common.UserID(r)
	if userID == "" {
		common.ReplyErr(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var body struct {
		Name       string `json:"name"`
		Content    string `json:"content"`
		SourceType string `json:"source_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		common.ReplyErr(w, "name is required", http.StatusBadRequest)
		return
	}
	// Validate source_type; default to blank for unknown values.
	sourceType := body.SourceType
	if sourceType != "ai" && sourceType != "skill" && sourceType != "blank" {
		sourceType = ""
	}

	draft := orm.WorkflowDraft{
		ID:         uuid.New().String(),
		Name:       body.Name,
		Content:    body.Content,
		SourceType: sourceType,
		CreatedBy:  userID,
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}

	if err := store.DB().Create(&draft).Error; err != nil {
		common.ReplyErr(w, "create failed", http.StatusInternalServerError)
		return
	}

	common.ReplyOK(w, toEnrichedDraftResponse(store.DB(), draft))
}

// CopyWorkflowDraft creates an independent, unpublished draft containing all
// editable files from an existing user draft.
func CopyWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	draftID := common.PathVar(r, "draft_id")
	userID := common.UserID(r)
	if draftID == "" || userID == "" {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}

	var source orm.WorkflowDraft
	if err := store.DB().Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&source).Error; err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}
	workflowYAML := source.WorkflowYAMLContent
	if workflowYAML == "" {
		workflowYAML = source.Content
	}
	copyWorkflowDraft(w, r, source.Name, workflowYAML, source.StateYAMLContent,
		source.StateLayoutContent, source.ScenarioContent, source.DriverContent, source.ScriptsContent,
		source.DesignBriefContent)
}

// CopyBuiltinWorkflow creates an editable user draft from an immutable built-in
// workflow package.
func CopyBuiltinWorkflow(w http.ResponseWriter, r *http.Request) {
	workflowID := strings.TrimSpace(common.PathVar(r, "workflow_id"))
	userID := common.UserID(r)
	if workflowID == "" || userID == "" {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}
	pkg, err := workflowstore.New(store.DB()).GetWorkflowPackage(r.Context(), userID, "builtin:"+workflowID, "")
	if err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}
	workflowYAML := string(pkg.Files["workflow.yaml"])
	var spec struct {
		Name string `yaml:"name"`
	}
	_ = yaml.Unmarshal([]byte(workflowYAML), &spec)
	copyWorkflowDraft(w, r, spec.Name, workflowYAML, string(pkg.Files["scenario/state.yml"]), string(pkg.Files["scenario/layout.json"]),
		string(pkg.Files["scenario/scenario.md"]), string(pkg.Files["scenario/driver.md"]), workflowScriptsRaw(pkg.Files), "")
}

func copyWorkflowDraft(w http.ResponseWriter, r *http.Request, sourceName, workflowYAML, stateYAML,
	stateLayout, scenario, driver, scripts, designBrief string) {
	userID := common.UserID(r)
	var body struct {
		Name string `json:"name"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = strings.TrimSpace(sourceName) + " Copy"
	}
	baseID := extractWorkflowID(workflowYAML)
	if baseID == "" {
		baseID = "workflow"
	}
	workflowID := nextWorkflowCopyID(store.DB(), userID, baseID)
	workflowYAML = replaceWorkflowYAMLIdentity(workflowYAML, workflowID, name)
	now := time.Now().UTC()
	draft := orm.WorkflowDraft{
		ID: uuid.NewString(), Name: name, Content: workflowYAML, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
		WorkflowYAMLContent: workflowYAML, StateYAMLContent: stateYAML, StateLayoutContent: stateLayout,
		ScenarioContent: scenario, DriverContent: driver, ScriptsContent: scripts, DesignBriefContent: designBrief,
		WorkflowID: workflowID, SourceType: "blank", Version: 1,
	}
	if draft.ScriptsContent == "" {
		draft.ScriptsContent = "{}"
	}
	if err := store.DB().Create(&draft).Error; err != nil {
		common.ReplyErr(w, "copy failed", http.StatusInternalServerError)
		return
	}
	common.ReplyOK(w, toEnrichedDraftResponse(store.DB(), draft))
}

func nextWorkflowCopyID(db *gorm.DB, userID, sourceID string) string {
	base := strings.Trim(strings.TrimSpace(sourceID), "-") + "-copy"
	if len(base) > 245 {
		base = strings.TrimRight(base[:245], "-") + "-copy"
	}
	for index := 1; ; index++ {
		candidate := base
		if index > 1 {
			candidate = base + "-" + strconv.Itoa(index)
		}
		var count int64
		db.Model(&orm.WorkflowDraft{}).Where("created_by = ? AND plugin_id = ? AND deleted_at IS NULL", userID, candidate).Count(&count)
		var publishedCount int64
		db.Model(&orm.WorkflowResource{}).Where("owner_user_id = ? AND plugin_id = ?", userID, candidate).Count(&publishedCount)
		if count == 0 && publishedCount == 0 {
			return candidate
		}
	}
}

var workflowNamePattern = regexp.MustCompile(`(?m)^name:\s*.*$`)

func replaceWorkflowYAMLIdentity(content, workflowID, name string) string {
	content = replaceWorkflowYAMLID(content, workflowID)
	nameLine := "name: " + strconv.Quote(name)
	if workflowNamePattern.MatchString(content) {
		return workflowNamePattern.ReplaceAllString(content, nameLine)
	}
	return content + "\n" + nameLine + "\n"
}

// GetWorkflowDraft handles GET /workflow-drafts/{draft_id}
func GetWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	draftID := common.PathVar(r, "draft_id")
	userID := common.UserID(r)
	if draftID == "" {
		common.ReplyErr(w, "draft_id required", http.StatusBadRequest)
		return
	}

	var draft orm.WorkflowDraft
	if err := store.DB().Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}

	common.ReplyOK(w, toEnrichedDraftResponse(store.DB(), draft))
}

// SaveWorkflowDraft handles POST /workflow-drafts/{draft_id}:save
//
//	Body: {
//	  "name": "...",
//	  "content": "...",
//	  "workflow_yaml_content": "...",
//	  "state_yaml_content": "...",
//	  "state_layout_content": "...",   // no version check, last-write-wins
//	  "scenario_content": "...",
//	  "scripts_content": "...",
//	  "version": 3                      // required when sending name, workflow_yaml_content or state_yaml_content
//	}
//
// Returns 409 Conflict when version is stale (another write already incremented it).
func SaveWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	draftID := common.PathVar(r, "draft_id")
	userID := common.UserID(r)
	if draftID == "" {
		common.ReplyErr(w, "draft_id required", http.StatusBadRequest)
		return
	}
	if isBuiltinWorkflowID(draftID) {
		common.ReplyErr(w, "built-in workflows cannot be modified", http.StatusForbidden)
		return
	}

	var body struct {
		Name                *string `json:"name"`
		Content             *string `json:"content"`
		WorkflowYAMLContent *string `json:"workflow_yaml_content"`
		StateYAMLContent    *string `json:"state_yaml_content"`
		StateLayoutContent  *string `json:"state_layout_content"`
		ScenarioContent     *string `json:"scenario_content"`
		ScriptsContent      *string `json:"scripts_content"`
		// Version is the caller's last-known version. Required when writing
		// workflow content; layout-only updates are unversioned.
		Version *int `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}

	db := store.DB()
	var draft orm.WorkflowDraft
	if err := db.Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}

	// Generation and repair own the draft until the background job finishes.
	if generatingStatusesForResponse[draft.GenerateStatus] || draft.GenerateStatus == generateStatusRepairing || draft.GenerateStatus == "needs_confirmation" {
		common.ReplyErr(w, "repair in progress, please wait", http.StatusConflict)
		return
	}

	// --- Optimistic-lock check for versioned fields ---
	needsVersionCheck := body.Name != nil || body.WorkflowYAMLContent != nil || body.StateYAMLContent != nil || body.ScenarioContent != nil || body.ScriptsContent != nil
	if needsVersionCheck && body.Version == nil {
		common.ReplyErr(w, "version required", http.StatusBadRequest)
		return
	}

	updates := map[string]any{"updated_at": time.Now().UTC()}
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if name == "" || len([]rune(name)) > 200 {
			common.ReplyErr(w, "invalid name", http.StatusBadRequest)
			return
		}
		updates["name"] = name
	}
	if body.Content != nil {
		updates["content"] = *body.Content
	}
	if body.WorkflowYAMLContent != nil {
		// Keep workflow_id in sync so the per-user unique index can enforce deduplication.
		setWorkflowYAMLUpdate(updates, *body.WorkflowYAMLContent)
	}
	if body.StateYAMLContent != nil {
		updates["state_yaml_content"] = *body.StateYAMLContent
	}
	if body.StateLayoutContent != nil {
		updates["state_layout_content"] = *body.StateLayoutContent
	}
	if body.ScenarioContent != nil {
		updates["scenario_content"] = *body.ScenarioContent
	}
	if body.ScriptsContent != nil {
		updates["scripts_content"] = *body.ScriptsContent
	}
	// A failed repair describes a rejected candidate for the previous content.
	// Invalidate that warning only on an actual content change, not a rename,
	// layout save or no-op autosave. Keep the run itself for audit/retry history.
	contentChanged := (body.WorkflowYAMLContent != nil && *body.WorkflowYAMLContent != draft.WorkflowYAMLContent) ||
		(body.StateYAMLContent != nil && *body.StateYAMLContent != draft.StateYAMLContent) ||
		(body.ScenarioContent != nil && *body.ScenarioContent != draft.ScenarioContent) ||
		(body.ScriptsContent != nil && *body.ScriptsContent != draft.ScriptsContent)
	if contentChanged && strings.HasPrefix(draft.GenerateWarning, "[修复失败]") {
		updates["generate_warning"] = ""
	}
	if needsVersionCheck {
		updates["version"] = gorm.Expr("version + 1")
	}

	query := db.Model(&orm.WorkflowDraft{}).Where("id = ? AND created_by = ? AND generate_status = ? AND deleted_at IS NULL", draftID, userID, draft.GenerateStatus)
	if needsVersionCheck {
		query = query.Where("version = ?", *body.Version)
	}
	result := query.Updates(updates)
	if result.Error != nil {
		err := result.Error
		errText := strings.ToLower(err.Error())
		if strings.Contains(errText, "idx_plugin_drafts_user_plugin_id") || // workflow-naming: persistence
			strings.Contains(errText, "unique") && strings.Contains(errText, "plugin_id") { // workflow-naming: persistence
			common.ReplyErr(w, "plugin id already exists for this user", http.StatusConflict)
			return
		}
		common.ReplyErr(w, "save failed", http.StatusInternalServerError)
		return
	}
	if result.RowsAffected == 0 {
		// The version predicate and update execute as one SQL statement, so two
		// concurrent writers cannot both pass a separate check and overwrite one
		// another. Return the winner's authoritative state to the stale caller.
		if err := db.Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
			common.ReplyErr(w, "reload failed", http.StatusInternalServerError)
			return
		}
		common.ReplyErrWithData(w, "conflict", toDraftResponse(draft), http.StatusConflict)
		return
	}
	// Reload to return the authoritative post-save state.
	if err := db.Where("id = ? AND deleted_at IS NULL", draftID).First(&draft).Error; err != nil {
		common.ReplyErr(w, "reload failed", http.StatusInternalServerError)
		return
	}

	common.ReplyOK(w, toEnrichedDraftResponse(store.DB(), draft))
}

// DeleteWorkflowDraft handles DELETE /workflow-drafts/{draft_id}
func DeleteWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	draftID := common.PathVar(r, "draft_id")
	userID := common.UserID(r)
	if draftID == "" {
		common.ReplyErr(w, "draft_id required", http.StatusBadRequest)
		return
	}
	if isBuiltinWorkflowID(draftID) {
		common.ReplyErr(w, "built-in workflows cannot be modified", http.StatusForbidden)
		return
	}

	db := store.DB()
	var draft orm.WorkflowDraft
	if err := db.Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			common.ReplyErr(w, "not found", http.StatusNotFound)
			return
		}
		common.ReplyErr(w, "delete failed", http.StatusInternalServerError)
		return
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		publishedStatus := ""
		if draft.WorkflowID != "" {
			var resource orm.WorkflowResource
			if err := tx.Where("owner_user_id = ? AND plugin_id = ?", userID, draft.WorkflowID).First(&resource).Error; err == nil {
				publishedStatus = resource.Status
				if err := tx.Model(&resource).Updates(map[string]any{"status": "archived", "updated_at": time.Now().UTC()}).Error; err != nil {
					return err
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		now := time.Now().UTC()
		result := tx.Model(&orm.WorkflowDraft{}).
			Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).
			Updates(map[string]any{
				"deleted_at": now, "trash_expires_at": now.Add(30 * 24 * time.Hour),
				"published_status_before_trash": publishedStatus, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}); err != nil {
		common.ReplyErr(w, "delete failed", http.StatusInternalServerError)
		return
	}

	common.ReplyOK(w, nil)
}

// AIGenerateWorkflowDraft handles POST /workflow-drafts/{draft_id}:ai-generate
// Body: { "description": "..." } or { "skill_id": "..." } (mutually exclusive)
// Sets generate_status to "generating" and enqueues an async job.
// Returns immediately with the current draft (generate_status == "generating").
func AIGenerateWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	draftID, userID := common.PathVar(r, "draft_id"), common.UserID(r)
	if draftID == "" {
		common.ReplyErr(w, "draft_id required", http.StatusBadRequest)
		return
	}
	if isBuiltinWorkflowID(draftID) {
		common.ReplyErr(w, "built-in workflows cannot be modified", http.StatusForbidden)
		return
	}
	var body workflowGenerationRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	var draft orm.WorkflowDraft
	err := store.DB().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var serviceErr *workflowServiceError
		draft, serviceErr = queueWorkflowDraftGeneration(r.Context(), tx, userID, draftID, body)
		if serviceErr != nil {
			return serviceErr
		}
		return nil
	})
	if err != nil {
		status := http.StatusInternalServerError
		var serviceErr *workflowServiceError
		if errors.As(err, &serviceErr) {
			status = serviceErr.Status
		}
		common.ReplyErr(w, err.Error(), status)
		return
	}
	common.ReplyOK(w, toEnrichedDraftResponse(store.DB(), draft))
}

func CancelWorkflowDraftGeneration(w http.ResponseWriter, r *http.Request) {
	draftID := common.PathVar(r, "draft_id")
	userID := common.UserID(r)
	if draftID == "" || userID == "" {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}
	if isBuiltinWorkflowID(draftID) {
		common.ReplyErr(w, "built-in workflows cannot be modified", http.StatusForbidden)
		return
	}

	db := store.DB()
	var draft orm.WorkflowDraft
	if err := db.Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"generate_status":  generateStatusFailed,
		"generate_error":   workflowDraftGenerationCanceledJSON(),
		"generate_warning": "",
		"updated_at":       now,
	}
	err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
			return err
		}
		if !generatingStatusesForResponse[draft.GenerateStatus] && draft.GenerateStatus != "needs_confirmation" {
			return errRepairStaleDraft
		}
		if _, err := asyncjob.CancelResourceJobs(r.Context(), tx, workflowDraftGenerateJobType, "workflow_draft", draftID, "workflow draft generation canceled by user"); err != nil {
			return err
		}
		return tx.Model(&draft).Updates(updates).Error
	})
	if errors.Is(err, errRepairStaleDraft) {
		common.ReplyErr(w, "workflow is not generating", http.StatusConflict)
		return
	}
	if err != nil {
		common.ReplyErr(w, "cancel generation failed", http.StatusInternalServerError)
		return
	}
	if err := db.Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}
	common.ReplyOK(w, toEnrichedDraftResponse(db, draft))
}

func workflowDraftGenerationCanceledJSON() string {
	body, err := json.Marshal(map[string]any{
		"phase":       "canceled",
		"code":        "GENERATION_CANCELED",
		"recoverable": false,
		"message":     "用户已停止本次 Workflow 转换任务。",
		"suggestions": []string{"可以稍后重新发起转换，已生成的草稿内容会保留。"},
	})
	if err != nil {
		return "用户已停止本次 Workflow 转换任务。"
	}
	return string(body)
}

// PolishWorkflowDraftInfo handles POST /workflow-drafts:polish-info
// Loads the current user's llm_config and proxies to the Python polish_info endpoint.
// Body: { "fields": {...}, "target_fields": [...] }
func PolishWorkflowDraftInfo(w http.ResponseWriter, r *http.Request) {
	userID := common.UserID(r)
	if userID == "" {
		common.ReplyErr(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var body struct {
		Fields       map[string]string `json:"fields"`
		TargetFields []string          `json:"target_fields"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	if len(body.TargetFields) == 0 {
		common.ReplyErr(w, "target_fields is required", http.StatusBadRequest)
		return
	}

	llmConfig, err := modelconfig.LoadLLMConfig(r.Context(), store.DB(), userID)
	if err != nil {
		llmConfig = map[string]any{}
	}

	resp, err := algo.PolishWorkflowInfo(r.Context(), algo.PolishWorkflowInfoRequest{
		Fields:       body.Fields,
		TargetFields: body.TargetFields,
		LLMConfig:    llmConfig,
	})
	if err != nil {
		common.ReplyErr(w, "polish failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	common.ReplyOK(w, resp)
}

// AIRepairWorkflowDraft handles POST /workflow-drafts/{draft_id}:ai-repair
// Enqueues an async repair job and returns immediately with status=repairing.
// The client polls generate_status until it leaves the repairing state.
func AIRepairWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	draftID := common.PathVar(r, "draft_id")
	userID := common.UserID(r)
	if draftID == "" {
		common.ReplyErr(w, "draft_id required", http.StatusBadRequest)
		return
	}
	if isBuiltinWorkflowID(draftID) {
		common.ReplyErr(w, "built-in workflows cannot be modified", http.StatusForbidden)
		return
	}

	var body struct {
		RepairHint       string                    `json:"repair_hint"`
		Target           string                    `json:"target"` // 'statemachine' | 'ui' | 'scenario'
		Mode             string                    `json:"mode"`
		DraftVersion     int                       `json:"draft_version"`
		SourceAnalysisID string                    `json:"source_analysis_id"`
		EditContext      *algo.WorkflowEditContext `json:"edit_context,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	if body.Target == "" {
		body.Target = "statemachine"
	}
	if body.Target != "statemachine" && body.Target != "node_integration" && body.Target != "ui" && body.Target != "scenario" && body.Target != "scripts" && body.Target != "full" {
		common.ReplyErr(w, "invalid repair target", http.StatusBadRequest)
		return
	}

	db := store.DB()
	var draft orm.WorkflowDraft
	if err := db.Where("id = ? AND created_by = ? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		common.ReplyErr(w, "not found", http.StatusNotFound)
		return
	}

	if draft.WorkflowYAMLContent == "" || draft.StateYAMLContent == "" {
		common.ReplyErr(w, "draft has no generated content to repair", http.StatusBadRequest)
		return
	}
	preserveCurrent := shouldPreserveCurrentWorkflow(draft, body.Target, body.EditContext)
	if body.DraftVersion == 0 {
		if preserveCurrent {
			common.ReplyErr(w, "draft_version required", http.StatusBadRequest)
			return
		}
		body.DraftVersion = draft.Version
	}
	if body.DraftVersion != draft.Version {
		common.ReplyErr(w, "repair stale draft", http.StatusConflict)
		return
	}
	if body.Mode == "" {
		body.Mode = "workflow_local"
	}
	if generatingStatusesForResponse[draft.GenerateStatus] || draft.GenerateStatus == generateStatusRepairing || draft.GenerateStatus == "needs_confirmation" {
		common.ReplyErr(w, "workflow is not editable", http.StatusConflict)
		return
	}
	if preserveCurrent {
		body.Mode = "workflow_local"
		if err := validateNodeIntegrationContext(draft, body.EditContext, body.RepairHint); err != nil {
			common.ReplyErr(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if body.Mode != "workflow_local" && body.Mode != "source_aware" {
		common.ReplyErr(w, "invalid repair mode", http.StatusBadRequest)
		return
	}
	if body.Mode == "source_aware" {
		if body.SourceAnalysisID == "" {
			body.SourceAnalysisID = draft.SourceAnalysisID
		}
		var analysis orm.WorkflowGenerationAnalysis
		if body.SourceAnalysisID == "" || db.Where("id=? AND draft_id=?", body.SourceAnalysisID, draft.ID).First(&analysis).Error != nil {
			common.ReplyErr(w, "source analysis not found", http.StatusBadRequest)
			return
		}
		body.RepairHint = body.RepairHint + "\nRespect source analysis: " + analysis.CandidatesJSON + "\nCoverage: " + analysis.CoverageReportJSON + "\nTool mappings: " + analysis.ToolMappingReportJSON
	}

	llmConfig, err := modelconfig.LoadLLMConfig(r.Context(), db, userID)
	if err != nil {
		llmConfig = map[string]any{}
	}

	var warnings []string
	if draft.GenerateWarning != "" {
		for _, w := range strings.Split(draft.GenerateWarning, "; ") {
			// Strip stale repair-failure markers: they are not actionable context for the LLM.
			if !strings.HasPrefix(w, "[修复失败]") {
				warnings = append(warnings, w)
			}
		}
	}

	log.Printf("[ai_repair] draft_id=%s target=%q hint_len=%d prev_status=%q warnings=%v workflow_yaml_empty=%v state_yaml_empty=%v",
		draftID, body.Target, len(body.RepairHint), draft.GenerateStatus,
		warnings, draft.WorkflowYAMLContent == "", draft.StateYAMLContent == "")

	prevStatus := draft.GenerateStatus
	beforeDiagnostics := diagnoseWorkflowWithProfile(draft.WorkflowYAMLContent, draft.StateYAMLContent, draft.ScenarioContent, draft.ScriptsContent, graphengine.ProfilePublish)
	if preserveCurrent {
		base := workflowRepairSnapshot{WorkflowYAML: draft.WorkflowYAMLContent, StateYAML: draft.StateYAMLContent, ScenarioMD: draft.ScenarioContent, Scripts: scriptsFromDraft(draft.ScriptsContent)}
		beforeDiagnostics = diagnoseNodeIntegration(base, base)
	}
	payload := workflowDraftRepairPayload{
		DraftID:                 draftID,
		UserID:                  userID,
		Target:                  strings.TrimSpace(body.Target),
		RepairHint:              strings.TrimSpace(body.RepairHint),
		Warnings:                warnings,
		Diagnostics:             repairDiagnosticsPayload(beforeDiagnostics),
		PrevStatus:              prevStatus,
		LLMConfig:               llmConfig,
		DraftVersion:            draft.Version,
		Mode:                    body.Mode,
		EditContext:             body.EditContext,
		PreserveCurrentWorkflow: preserveCurrent,
	}
	repairRun := orm.WorkflowRepairRun{ID: uuid.NewString(), DraftID: draft.ID, UserID: userID, BaseWorkflowRevisionID: draft.BaseRevisionID, DraftVersionBefore: draft.Version, Target: body.Target, Mode: body.Mode, SourceAnalysisID: body.SourceAnalysisID, SourceSkillRevisionID: draft.SourceSkillRevisionID, RepairHint: body.RepairHint, DiagnosticsBeforeJSON: diagnosticsJSON(beforeDiagnostics), ChangesJSON: "{}", DiagnosticsAfterJSON: "{}", Status: "queued", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	payload.RepairRunID = repairRun.ID
	// Claim this exact editable snapshot and enqueue its repair atomically.
	err = db.Transaction(func(tx *gorm.DB) error {
		claimed := tx.Model(&orm.WorkflowDraft{}).Where("id = ? AND version = ? AND generate_status = ? AND deleted_at IS NULL", draft.ID, draft.Version, prevStatus).Update("generate_status", generateStatusRepairing)
		if claimed.Error != nil {
			return claimed.Error
		}
		if claimed.RowsAffected != 1 {
			return errRepairStaleDraft
		}
		// A newly admitted repair owns the draft. Retire any interrupted older
		// owner so its late response can never acquire this same version again.
		if err := tx.Model(&orm.WorkflowRepairRun{}).Where("draft_id = ? AND status IN ?", draft.ID, []string{"queued", "repairing"}).Updates(map[string]any{
			"status": "stale", "updated_at": time.Now().UTC(),
			"diagnostics_after_json": diagnosticsJSON([]repairDiagnostic{{Code: "E_REPAIR_STALE_DRAFT", Severity: "error", Message: "已有新的修复任务，本次修复未应用。"}}),
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&repairRun).Error; err != nil {
			return err
		}
		_, err := asyncjob.EnqueueInTransaction(r.Context(), tx, asyncjob.EnqueueRequest{
			JobType:      workflowDraftRepairJobType,
			ResourceType: "workflow_draft",
			ResourceID:   draftID,
			Payload:      payload,
			MaxAttempts:  1,
			CreateUserID: userID,
		})
		return err
	})
	if err != nil {
		if errors.Is(err, errRepairStaleDraft) {
			common.ReplyErr(w, "repair stale draft", http.StatusConflict)
			return
		}
		log.Printf("[ai_repair] enqueue failed draft_id=%s err=%v", draftID, err)
		common.ReplyErr(w, "enqueue failed", http.StatusInternalServerError)
		return
	}
	log.Printf("[ai_repair] job enqueued draft_id=%s status=repairing", draftID)

	draft.GenerateStatus = generateStatusRepairing
	common.ReplyOK(w, toEnrichedDraftResponse(store.DB(), draft))
}
