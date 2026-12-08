package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

const AuthoringContractVersion = "workflow.authoring.v1"

type authoringDiagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

type authoringDiagnostics struct {
	ContractVersion       string                `json:"contract_version"`
	Valid                 bool                  `json:"valid"`
	DraftVersion          int                   `json:"draft_version"`
	SourceSkillRevisionID string                `json:"source_skill_revision_id"`
	SourceSkillTreeHash   string                `json:"source_skill_tree_hash"`
	Diagnostics           []authoringDiagnostic `json:"diagnostics"`
}

type authoringDiagnosticsOptions struct {
	AllowUnauditedScripts     bool
	PublishedScriptsUnchanged bool
	// Capabilities reuses a resolution already performed by draft finalization so a
	// single request rescans the pinned Skill snapshot at most once.
	Capabilities *draftCapabilityMappings
}

func authoringDiagnosticsForDraft(ctx context.Context, db *gorm.DB, draft orm.WorkflowDraft) authoringDiagnostics {
	return authoringDiagnosticsForDraftWithOptions(ctx, db, draft, authoringDiagnosticsOptions{})
}

func authoringDiagnosticsForRequest(db *gorm.DB, draft orm.WorkflowDraft, r *http.Request, capabilities *draftCapabilityMappings) authoringDiagnostics {
	allowUnauditedScripts := false
	if files, err := workflowFiles(draft); err == nil && workflowContainsScripts(files) {
		allowUnauditedScripts = common.RequestUserIsAdmin(r)
	}
	return authoringDiagnosticsForDraftWithOptions(r.Context(), db, draft, authoringDiagnosticsOptions{
		AllowUnauditedScripts: allowUnauditedScripts,
		Capabilities:          capabilities,
	})
}

func authoringDiagnosticsForDraftWithOptions(ctx context.Context, db *gorm.DB, draft orm.WorkflowDraft, options authoringDiagnosticsOptions) authoringDiagnostics {
	capabilities := options.Capabilities
	if capabilities == nil {
		resolved := resolveDraftCapabilityMappings(ctx, db, draft)
		capabilities = &resolved
	}
	out := authoringDiagnostics{ContractVersion: AuthoringContractVersion, DraftVersion: draft.Version, SourceSkillRevisionID: draft.SourceSkillRevisionID, SourceSkillTreeHash: draft.SourceSkillTreeHash, Diagnostics: []authoringDiagnostic{}}
	if draft.SourceType == "skill" {
		if draft.SourceSkillRevisionID == "" || draft.SourceSkillTreeHash == "" {
			out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: "SKILL_SNAPSHOT_REQUIRED", Severity: "error", Message: "a fixed Skill revision and tree hash are required"})
		} else if !strings.HasPrefix(draft.SourceSkillRevisionID, "builtin:") {
			var treeHash string
			err := db.Table("skill_revisions").Select("tree_hash").Where("id=? AND skill_id=?", draft.SourceSkillRevisionID, draft.SourceSkillID).Scan(&treeHash).Error
			if err != nil || treeHash != draft.SourceSkillTreeHash {
				out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: "SKILL_SNAPSHOT_CHANGED", Severity: "error", Message: "the fixed Skill snapshot is unavailable or changed"})
			}
		}
	}
	if _, err := workflowFiles(draft); err != nil {
		out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: "PACKAGE_INCOMPLETE", Severity: "error", Message: err.Error()})
	}
	compiled := graphengine.Compile(draft.WorkflowYAMLContent, draft.StateYAMLContent, draft.ScenarioContent, graphengine.ProfilePublish)
	blocking := false
	for _, diagnostic := range compiled.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: diagnostic.Code, Severity: diagnostic.Severity, Path: diagnostic.Path, Message: diagnostic.Message})
		if diagnostic.Severity == "error" {
			blocking = true
		}
	}
	for _, diagnostic := range builtinArtifactActionDiagnostics(draft.WorkflowYAMLContent) {
		out.Diagnostics = append(out.Diagnostics, diagnostic)
		if diagnostic.Severity == "error" {
			blocking = true
		}
	}
	if !frameworkToolsAvailableForPublish(db, draft) {
		out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: "FRAMEWORK_TOOL_UNAVAILABLE", Severity: "error", Message: "a mapped framework tool is unavailable"})
	}
	out.Diagnostics = append(out.Diagnostics, requiredCapabilityPublishDiagnostics(*capabilities, compiled)...)
	files, _ := workflowFiles(draft)
	if workflowContainsScripts(files) {
		switch {
		case options.PublishedScriptsUnchanged:
		case scriptsApprovedForPublish(db, draft):
		case options.AllowUnauditedScripts:
			out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: "SCRIPT_ADMIN_APPROVED", Severity: "warning", Message: "custom scripts will be published with administrator permission"})
		default:
			out.Diagnostics = append(out.Diagnostics, authoringDiagnostic{Code: "SCRIPT_APPROVAL_REQUIRED", Severity: "error", Message: "custom scripts require administrator permission or a matching deterministic audit"})
		}
	}
	sort.SliceStable(out.Diagnostics, func(i, j int) bool {
		if out.Diagnostics[i].Code == out.Diagnostics[j].Code {
			return out.Diagnostics[i].Message < out.Diagnostics[j].Message
		}
		return out.Diagnostics[i].Code < out.Diagnostics[j].Code
	})
	for _, diagnostic := range out.Diagnostics {
		if diagnostic.Severity == "error" {
			blocking = true
			break
		}
	}
	out.Valid = compiled.Valid && !blocking
	return out
}

func GetSkillConversionContext(w http.ResponseWriter, r *http.Request) {
	userID, skillID, revisionID := common.UserID(r), r.URL.Query().Get("skill_id"), r.URL.Query().Get("revision_id")
	var snapshot workflowSourceSkillSnapshot
	var err error
	if revisionID == "" {
		snapshot, err = loadWorkflowSourceSkill(r.Context(), store.DB(), userID, skillID)
	} else {
		snapshot, err = loadWorkflowSourceSkillRevision(r.Context(), store.DB(), userID, skillID, revisionID)
	}
	if err != nil {
		if isWorkflowBuiltinPackageDownload(err) {
			common.ReplyErr(w, err.Error(), http.StatusBadGateway)
			return
		}
		common.ReplyErr(w, "plugin source skill not found", http.StatusNotFound)
		return
	}
	common.ReplyOK(w, map[string]any{"contract_version": AuthoringContractVersion, "snapshot": snapshot})
}

type CreateAuthoringDraftRequest struct {
	Name           string                `json:"name"`
	SourceType     string                `json:"source_type"`
	SkillID        string                `json:"skill_id"`
	RevisionID     string                `json:"revision_id"`
	TreeHash       string                `json:"tree_hash"`
	Files          map[string]string     `json:"files"`
	IdempotencyKey string                `json:"idempotency_key,omitempty"`
	TaskContext    *AuthoringTaskContext `json:"task_context,omitempty"`
	Diagnose       bool                  `json:"diagnose,omitempty"`
}

// Task facts belong to the draft, never to the published reusable package.
type AuthoringTaskContext struct {
	ExternalRef    string   `json:"external_ref,omitempty"`
	ConversationID string   `json:"conversation_id"`
	HistoryID      string   `json:"history_id,omitempty"`
	Requests       []string `json:"requests"`
	AttachmentRefs []string `json:"attachment_refs,omitempty"`
}

// validateAuthoringTaskContext applies the same ownership checks to creation and
// first binding of an imported draft. No task facts enter the published package.
func validateAuthoringTaskContext(w http.ResponseWriter, r *http.Request, c *AuthoringTaskContext) bool {
	if (c.ConversationID == "" && c.ExternalRef == "") || len(c.Requests) == 0 {
		common.ReplyErr(w, "task context requires conversation or external_ref and requests", 400)
		return false
	}
	userID := common.UserID(r)
	if scope := workflowstore.ConversationScope(r.Context()); scope != "" && scope != c.ConversationID {
		common.ReplyErr(w, "forbidden", 403)
		return false
	}
	if c.ConversationID == "" {
		if c.HistoryID != "" {
			common.ReplyErr(w, "history requires conversation", 400)
			return false
		}
		return true
	}
	var count int64
	if err := store.DB().WithContext(r.Context()).Model(&orm.Conversation{}).Where("id=? AND create_user_id=?", c.ConversationID, userID).Count(&count).Error; err != nil {
		common.ReplyErr(w, "read conversation failed", 500)
		return false
	} else if count != 1 {
		common.ReplyErr(w, "forbidden", 403)
		return false
	}
	if c.HistoryID != "" {
		if err := store.DB().WithContext(r.Context()).Raw(`SELECT COUNT(*) FROM (
    SELECT id FROM chat_histories WHERE id=? AND conversation_id=? UNION ALL
    SELECT id FROM multi_answers_chat_histories WHERE id=? AND conversation_id=?) AS source`, c.HistoryID, c.ConversationID, c.HistoryID, c.ConversationID).Scan(&count).Error; err != nil {
			common.ReplyErr(w, "read source history failed", 500)
			return false
		} else if count != 1 {
			common.ReplyErr(w, "forbidden", 403)
			return false
		}
	}
	return true
}

func CreateAuthoringWorkflowDraft(w http.ResponseWriter, r *http.Request) {
	userID := common.UserID(r)
	var body CreateAuthoringDraftRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body) != nil || body.Name == "" || len(body.IdempotencyKey) > 255 {
		common.ReplyErr(w, "invalid body", 400)
		return
	}
	if body.SourceType == "" {
		body.SourceType = "skill"
	}
	if body.SourceType != "skill" && body.SourceType != "blank" && body.SourceType != "import" {
		common.ReplyErr(w, "invalid source_type", 400)
		return
	}
	for path := range body.Files {
		if !validAuthoringPath(path) {
			common.ReplyErr(w, "invalid resource path", 400)
			return
		}
	}
	if c := body.TaskContext; c != nil {
		if body.IdempotencyKey == "" {
			common.ReplyErr(w, "task context requires idempotency_key", 400)
			return
		}
		if !validateAuthoringTaskContext(w, r, c) {
			return
		}
	}
	// Diagnostic retries do not change the immutable creation request identity.
	fingerprint := body
	fingerprint.Diagnose = false
	raw, _ := json.Marshal(fingerprint)
	sum := sha256.Sum256(raw)
	requestHash := hex.EncodeToString(sum[:])
	draftID := uuid.NewString()
	if body.IdempotencyKey != "" {
		identity, _ := json.Marshal([]string{"workflow-authoring-v1", userID, body.IdempotencyKey})
		draftID = uuid.NewSHA1(uuid.NameSpaceOID, identity).String()
		var existing orm.WorkflowDraft
		err := store.DB().WithContext(r.Context()).Where("id=?", draftID).First(&existing).Error
		if err == nil {
			if existing.CreatedBy != userID || existing.DeletedAt != nil || existing.AuthoringRequestHash != requestHash {
				common.ReplyErr(w, "idempotency key already used for a different or deleted draft", 409)
				return
			}
			replyAuthoringDraft(w, r, existing, body.Diagnose)
			return
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			common.ReplyErr(w, "read operation failed", 500)
			return
		}
	}
	var snapshot workflowSourceSkillSnapshot
	if body.SourceType == "skill" {
		if body.SkillID == "" || body.RevisionID == "" || body.TreeHash == "" {
			common.ReplyErr(w, "skill_id, revision_id and tree_hash are required", http.StatusBadRequest)
			return
		}
		var err error
		snapshot, err = loadWorkflowSourceSkillRevision(r.Context(), store.DB(), userID, body.SkillID, body.RevisionID)
		if err != nil || snapshot.TreeHash != body.TreeHash {
			common.ReplyErr(w, "draft snapshot changed", http.StatusConflict)
			return
		}
	}

	contextJSON := "{}"
	if body.TaskContext != nil {
		raw, _ := json.Marshal(body.TaskContext)
		contextJSON = string(raw)
	}
	draft := orm.WorkflowDraft{ID: draftID, Name: body.Name, CreatedBy: userID, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), Version: 1, SourceType: body.SourceType, SourceSkillID: body.SkillID, SourceSkillName: snapshot.Name, SourceSkillRevisionID: snapshot.RevisionID, SourceSkillRevisionNo: snapshot.RevisionNo, SourceSkillTreeHash: snapshot.TreeHash, ScriptsContent: "{}", AuthoringRequestHash: requestHash, AuthoringContextJSON: contextJSON}
	if err := applyAuthoringFiles(&draft, body.Files); err != nil {
		common.ReplyErr(w, "invalid package files", 400)
		return
	}
	result := store.DB().WithContext(r.Context()).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(&draft)
	if result.Error != nil {
		common.ReplyErr(w, "create failed", 500)
		return
	}
	if result.RowsAffected == 0 {
		if err := store.DB().WithContext(r.Context()).Where("id=?", draftID).First(&draft).Error; err != nil {
			common.ReplyErr(w, "read operation failed", 500)
			return
		}
		if draft.CreatedBy != userID || draft.DeletedAt != nil || draft.AuthoringRequestHash != requestHash {
			common.ReplyErr(w, "idempotency key already used for a different or deleted draft", 409)
			return
		}
	}
	replyAuthoringDraft(w, r, draft, body.Diagnose)
}

// Saving and diagnostics are distinct outcomes: a failed diagnostic must never
// invite another create. Diagnostics refer to this exact saved version.
func replyAuthoringDraft(w http.ResponseWriter, r *http.Request, draft orm.WorkflowDraft, diagnose bool) {
	result := map[string]any{"contract_version": AuthoringContractVersion, "draft": toDraftResponse(draft)}
	if diagnose {
		if err := builtinDraftPackageDownloadError(r.Context(), draft); err != nil {
			result["diagnostic_error"] = map[string]string{"code": "DIAGNOSTICS_UNAVAILABLE", "message": err.Error()}
		} else {
			finalized, final := finalizedAuthoringDraft(r.Context(), store.DB(), draft)
			result["diagnostics"] = authoringDiagnosticsForRequest(store.DB(), finalized, r, &final.Capabilities)
		}
	}
	common.ReplyOK(w, result)
}

func applyAuthoringFiles(draft *orm.WorkflowDraft, files map[string]string) error {
	scripts := map[string]string{}
	if draft.ScriptsContent != "" {
		if err := json.Unmarshal([]byte(draft.ScriptsContent), &scripts); err != nil {
			return err
		}
	}
	if scripts == nil {
		scripts = map[string]string{}
	}
	for path, content := range files {
		path = filepath.ToSlash(filepath.Clean(path))
		switch path {
		case "workflow.yaml":
			draft.WorkflowYAMLContent = content
		case "scenario/state.yml":
			draft.StateYAMLContent = content
		case "scenario/scenario.md":
			draft.ScenarioContent = content
		case "scenario/driver.md":
			draft.DriverContent = content
		case "scenario/layout.json":
			draft.StateLayoutContent = content
		default:
			if strings.HasPrefix(path, "scripts/") && !strings.Contains(path, "..") {
				scripts[path] = content
			}
		}
	}
	if len(scripts) > 0 {
		encoded, _ := json.Marshal(scripts)
		draft.ScriptsContent = string(encoded)
	}
	return nil
}

func validAuthoringPath(path string) bool {
	clean := filepath.ToSlash(filepath.Clean(path))
	if clean != path || filepath.IsAbs(path) || strings.HasPrefix(clean, "../") {
		return false
	}
	switch clean {
	case "workflow.yaml", "scenario/state.yml", "scenario/scenario.md", "scenario/driver.md", "scenario/layout.json":
		return true
	}
	return strings.HasPrefix(clean, "scripts/") && len(strings.TrimPrefix(clean, "scripts/")) > 0
}

type UpdateAuthoringDraftFilesRequest struct {
	Path            string                `json:"path,omitempty"`
	Content         string                `json:"content,omitempty"`
	Files           map[string]string     `json:"files,omitempty"`
	ExpectedVersion int                   `json:"expected_version"`
	Diagnose        bool                  `json:"diagnose,omitempty"`
	RequestUpdate   string                `json:"request_update,omitempty"`
	TaskContext     *AuthoringTaskContext `json:"task_context,omitempty"`
}

func UpdateAuthoringWorkflowDraftFile(w http.ResponseWriter, r *http.Request) {
	userID, draftID := common.UserID(r), common.PathVar(r, "draft_id")
	var body UpdateAuthoringDraftFilesRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body) != nil || body.ExpectedVersion < 1 || (body.Path != "" && body.Files != nil) {
		common.ReplyErr(w, "invalid body", 400)
		return
	}
	files := body.Files
	if body.Path != "" {
		files = map[string]string{body.Path: body.Content}
	}
	if len(files) == 0 && body.TaskContext == nil {
		common.ReplyErr(w, "files or task_context required", 400)
		return
	}
	for path := range files {
		if !validAuthoringPath(path) {
			common.ReplyErr(w, "invalid resource path", 400)
			return
		}
	}
	var draft orm.WorkflowDraft
	if err := store.DB().WithContext(r.Context()).Where("id=? AND created_by=? AND deleted_at IS NULL", draftID, userID).First(&draft).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ReplyErr(w, "not found", 404)
		} else {
			common.ReplyErr(w, "read failed", 500)
		}
		return
	}
	if draft.Version != body.ExpectedVersion {
		common.ReplyErrWithData(w, "conflict", toDraftResponse(draft), 409)
		return
	}
	if err := applyAuthoringFiles(&draft, files); err != nil {
		common.ReplyErr(w, "invalid stored package files", 500)
		return
	}
	// One conditional row update commits the entire patch. Omitted paths,
	// including independently edited layout, are never overwritten.
	updates := map[string]any{"version": gorm.Expr("version + 1"), "updated_at": time.Now().UTC()}
	var source AuthoringTaskContext
	if draft.AuthoringContextJSON != "" {
		if err := json.Unmarshal([]byte(draft.AuthoringContextJSON), &source); err != nil {
			common.ReplyErr(w, "invalid stored task context", 500)
			return
		}
	}
	if source.ConversationID != "" || source.ExternalRef != "" {
		if scope := workflowstore.ConversationScope(r.Context()); scope != "" && source.ConversationID != scope {
			common.ReplyErr(w, "forbidden", 403)
			return
		}
	}
	if incoming := body.TaskContext; incoming != nil {
		if !validateAuthoringTaskContext(w, r, incoming) {
			return
		}
		if source.ConversationID != "" || source.ExternalRef != "" {
			// Binding is immutable. Amendments use RequestUpdate, never replacement
			// of the original task or its attachments/history identity.
			existing, _ := json.Marshal(source)
			proposed, _ := json.Marshal(incoming)
			if string(existing) != string(proposed) {
				common.ReplyErr(w, "task context already bound", 409)
				return
			}
		} else {
			source = *incoming
		}
	}
	if source.ConversationID != "" || source.ExternalRef != "" {
		if body.RequestUpdate != "" && (len(source.Requests) == 0 || source.Requests[len(source.Requests)-1] != body.RequestUpdate) {
			source.Requests = append(source.Requests, body.RequestUpdate)
		}
		raw, _ := json.Marshal(source)
		draft.AuthoringContextJSON = string(raw)
		updates["authoring_context_json"] = draft.AuthoringContextJSON
	}

	for path := range files {
		switch path {
		case "workflow.yaml":
			setWorkflowYAMLUpdate(updates, draft.WorkflowYAMLContent)
			draft.WorkflowID = extractWorkflowID(draft.WorkflowYAMLContent)
		case "scenario/state.yml":
			updates["state_yaml_content"] = draft.StateYAMLContent
		case "scenario/scenario.md":
			updates["scenario_content"] = draft.ScenarioContent
		case "scenario/driver.md":
			updates["driver_content"] = draft.DriverContent
		case "scenario/layout.json":
			updates["state_layout_content"] = draft.StateLayoutContent
		default:
			updates["scripts_content"] = draft.ScriptsContent
		}
	}
	result := store.DB().WithContext(r.Context()).Model(&orm.WorkflowDraft{}).Where("id=? AND created_by=? AND deleted_at IS NULL AND version=?", draftID, userID, body.ExpectedVersion).Updates(updates)
	if result.Error != nil {
		common.ReplyErr(w, "save failed", 500)
		return
	}
	if result.RowsAffected == 0 {
		common.ReplyErr(w, "conflict", 409)
		return
	}
	draft.Version++
	draft.UpdatedAt = updates["updated_at"].(time.Time)
	replyAuthoringDraft(w, r, draft, body.Diagnose)
}

func GetAuthoringWorkflowDiagnostics(w http.ResponseWriter, r *http.Request) {
	var draft orm.WorkflowDraft
	if store.DB().Where("id=? AND created_by=? AND deleted_at IS NULL", common.PathVar(r, "draft_id"), common.UserID(r)).First(&draft).Error != nil {
		common.ReplyErr(w, "not found", 404)
		return
	}
	if err := builtinDraftPackageDownloadError(r.Context(), draft); err != nil {
		common.ReplyErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	finalized, final := finalizedAuthoringDraft(r.Context(), store.DB(), draft)
	common.ReplyOK(w, authoringDiagnosticsForRequest(store.DB(), finalized, r, &final.Capabilities))
}

func builtinDraftPackageDownloadError(ctx context.Context, draft orm.WorkflowDraft) error {
	if draft.SourceType != "skill" || !strings.HasPrefix(draft.SourceSkillRevisionID, "builtin:") {
		return nil
	}
	_, err := loadWorkflowBuiltinSkillPackage(ctx, draft.SourceSkillID)
	if isWorkflowBuiltinPackageDownload(err) {
		return err
	}
	return nil
}

func PublishAuthoringWorkflow(w http.ResponseWriter, r *http.Request) {
	userID := common.UserID(r)
	result, diagnostics, err := publishAuthoringWorkflow(r.Context(), store.DB(), userID, common.PathVar(r, "draft_id"), false, func() bool {
		return common.RequestUserIsAdmin(r)
	})
	if err != nil {
		if diagnostics != nil {
			common.ReplyErrWithData(w, err.Message, diagnostics, err.Status)
		} else {
			common.ReplyErr(w, err.Message, err.Status)
		}
		return
	}
	common.ReplyOK(w, result)
}

func publishAuthoringWorkflow(ctx context.Context, db *gorm.DB, userID, draftID string, reusePublished bool, allowScripts func() bool) (map[string]any, *authoringDiagnostics, *workflowServiceError) {
	db = db.WithContext(ctx)
	var draft orm.WorkflowDraft
	if userID == "" || db.Where("id=? AND created_by=? AND deleted_at IS NULL", draftID, userID).First(&draft).Error != nil {
		return nil, nil, &workflowServiceError{http.StatusNotFound, "not found"}
	}
	if err := builtinDraftPackageDownloadError(ctx, draft); err != nil {
		return nil, nil, &workflowServiceError{http.StatusBadGateway, err.Error()}
	}
	final, err := finalizeAuthoringWorkflowDraft(ctx, db, &draft)
	if err != nil {
		return nil, nil, &workflowServiceError{http.StatusInternalServerError, "finalize draft failed: " + err.Error()}
	}
	options := authoringDiagnosticsOptions{Capabilities: &final.Capabilities}
	if files, err := workflowFiles(draft); err == nil && workflowContainsScripts(files) && allowScripts != nil {
		options.AllowUnauditedScripts = allowScripts()
	}
	diagnostics := authoringDiagnosticsForDraftWithOptions(ctx, db, draft, options)
	if !diagnostics.Valid {
		return nil, &diagnostics, &workflowServiceError{http.StatusUnprocessableEntity, "plugin validation failed"}
	}
	result, publishErr := commitWorkflowDraft(ctx, db, userID, draft, diagnostics, reusePublished)
	return result, nil, publishErr
}

func GenerateAuthoringFixture(w http.ResponseWriter, r *http.Request) {
	treeHash := r.URL.Query().Get("tree_hash")
	if treeHash == "" {
		common.ReplyErr(w, "invalid body", 400)
		return
	}
	sum := sha256.Sum256([]byte(treeHash))
	id := hex.EncodeToString(sum[:16])
	files := map[string]string{"workflow.yaml": "id: " + id + "\nslots: []\nsteps:\n  - {id: execute, label: Execute}\n", "scenario/state.yml": "transitions:\n  __start__: [{to: execute}]\n  execute: [{to: __end__}]\nsteps:\n  execute: {outputs: []}\n", "scenario/scenario.md": "# Deterministic fixture\n\nThe execute step produces the requested result.\n"}
	common.ReplyOK(w, map[string]any{"contract_version": AuthoringContractVersion, "generator": "deterministic-fixture-v1", "files": files})
}
