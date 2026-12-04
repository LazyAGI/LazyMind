package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/algo"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/store"
)

// Only the owner's formal resource is exposed here. Conversation revisions are
// never treated as online releases or offered by the ordinary history API.
func adaptivePublishedResource(db *gorm.DB, s orm.WorkflowSession, v orm.WorkflowConversationVersion) (*orm.WorkflowResource, error) {
	var base orm.WorkflowResource
	if err := db.First(&base, "id=?", v.BaseResourceID).Error; err != nil {
		return nil, err
	}
	var published orm.WorkflowResource
	err := db.Where("plugin_ref=? AND owner_user_id=?", "user:"+s.CreateUserID+":"+base.WorkflowID, s.CreateUserID).First(&published).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &published, nil
}

// Restore only the editable conversation draft. Published and executed revisions
// remain immutable; the read-only baseline requires a separate draft.
func EditAdaptiveHistoricalVersion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExpectedVersion int64  `json:"expectedVersion"`
		RevisionID      string `json:"revisionId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	id := uuid.NewString()
	err := common.TransactionWithSQLiteBusyRetry(r.Context(), store.DB(), func(tx *gorm.DB) error {
		s, err := ownedAdaptiveSession(tx.Clauses(clause.Locking{Strength: "UPDATE"}), r)
		if err != nil {
			return err
		}
		var source orm.WorkflowConversationVersion
		if err := tx.First(&source, "session_id=? AND id=?", s.ID, common.PathVar(r, "version_id")).Error; err != nil {
			return err
		}
		if source.EditVersion != req.ExpectedVersion {
			return errAdaptiveConflict
		}
		var baseline orm.WorkflowConversationVersion
		if err := tx.First(&baseline, "session_id=? AND ordinal=0", s.ID).Error; err != nil {
			return err
		}
		var revision orm.WorkflowRevision
		if err := tx.First(&revision, "id=?", req.RevisionID).Error; err != nil {
			return err
		}
		if revision.ID != baseline.RevisionID {
			published, err := adaptivePublishedResource(tx, s, source)
			if err != nil {
				return err
			}
			if published == nil || revision.WorkflowResourceID != published.ID {
				return gorm.ErrRecordNotFound
			}
		}
		files, err := adaptiveFiles(tx, revision.ID)
		if err != nil {
			return err
		}
		editable, err := adaptiveVersionEditable(tx, source)
		if err != nil {
			return err
		}
		if editable {
			raw, err := json.Marshal(adaptiveEditableFiles(files))
			if err != nil {
				return err
			}
			snapshot, err := adaptiveFiles(tx, source.RevisionID)
			if err != nil {
				return err
			}
			id = source.ID
			return tx.Model(&source).Updates(map[string]any{"files_json": string(raw), "edit_version": source.EditVersion + 1,
				"has_unvalidated_edits": !sameAdaptivePublication(snapshot, files), "summary": fmt.Sprintf("从发布修订 v%d 恢复会话草稿。", revision.RevisionNo), "updated_at": time.Now().UTC()}).Error
		}
		label, err := adaptiveLatestLabel(tx, s, source.BaseResourceID)
		if err != nil {
			return err
		}
		var latest orm.WorkflowConversationVersion
		if err := tx.Where("session_id=?", s.ID).Order("ordinal DESC").First(&latest).Error; err != nil {
			return err
		}
		raw, err := json.Marshal(adaptiveEditableFiles(files))
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		draft := orm.WorkflowConversationVersion{ID: id, SessionID: s.ID, Ordinal: latest.Ordinal + 1, SourceVersionID: source.ID,
			DisplayVersion: nextAdaptiveLabel(label), BaseResourceID: source.BaseResourceID, RevisionID: revision.ID, FilesJSON: string(raw),
			Summary: fmt.Sprintf("基于发布修订 v%d 创建会话草稿。", revision.RevisionNo), ChangesJSON: "[]", Outcome: "unknown", Selection: "unverified", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
		return tx.Create(&draft).Error
	})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	getAdaptiveVersion(w, r, id)
}

type adaptiveRepairRequest struct {
	ExpectedVersion int64                     `json:"expectedVersion"`
	Target          string                    `json:"target"`
	Hint            string                    `json:"hint"`
	EditContext     *algo.WorkflowEditContext `json:"editContext,omitempty"`
}

// Repair returns a validated candidate. Saving uses the same optimistic edit
// version as the request, so a late model response cannot overwrite another tab.
func RepairAdaptiveVersion(w http.ResponseWriter, r *http.Request) {
	var req adaptiveRepairRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	switch req.Target {
	case "statemachine", "ui", "scenario", "scripts", "full":
	default:
		adaptiveReplyError(w, fmt.Errorf("invalid repair target"))
		return
	}
	s, err := ownedAdaptiveSession(store.DB(), r)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	var v orm.WorkflowConversationVersion
	if err := store.DB().First(&v, "session_id=? AND id=?", s.ID, common.PathVar(r, "version_id")).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	editable, err := adaptiveVersionEditable(store.DB(), v)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	if !editable {
		adaptiveReplyError(w, fmt.Errorf("initial workflow version is read-only"))
		return
	}
	if v.EditVersion != req.ExpectedVersion {
		adaptiveReplyError(w, errAdaptiveConflict)
		return
	}
	var files map[string]string
	if err := json.Unmarshal([]byte(v.FilesJSON), &files); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	draft := adaptiveDraft(files, orm.WorkflowResource{})
	if err := validateNodeIntegrationContext(draft, req.EditContext, req.Hint); err != nil {
		adaptiveReplyError(w, err)
		return
	}
	config, err := modelconfig.LoadConversationLLMConfig(r.Context(), store.DB(), s.CreateUserID, s.ConversationID)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	base := workflowRepairSnapshot{WorkflowYAML: draft.WorkflowYAMLContent, StateYAML: draft.StateYAMLContent, ScenarioMD: draft.ScenarioContent, Scripts: scriptsFromDraft(draft.ScriptsContent)}
	diagnostics := diagnoseWorkflow(base.WorkflowYAML, base.StateYAML, base.ScenarioMD, draft.ScriptsContent)
	response, err := algo.RepairStateMachine(r.Context(), algo.RepairStateMachineRequest{
		WorkflowYAML: base.WorkflowYAML, StateYAML: base.StateYAML, ScenarioMD: base.ScenarioMD, Scripts: base.Scripts,
		Target: req.Target, RepairHint: req.Hint, EditContext: req.EditContext, LLMConfig: config, Diagnostics: repairDiagnosticsPayload(diagnostics),
		PreserveCurrentWorkflow: true, RepairContext: currentWorkflowRepairContext(base, req.EditContext), MaxModelCalls: 2,
	})
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	if strings.TrimSpace(response.NeedsInput) != "" {
		adaptiveReplyError(w, fmt.Errorf("%s", response.NeedsInput))
		return
	}
	candidate := mergeWorkflowRepairResponse(base, response)
	diagnostics = diagnoseAuthorizedNodeIntegration(base, candidate, req.EditContext)
	for _, issue := range response.ScriptErrors {
		diagnostics = append(diagnostics, repairDiagnostic{Code: "E_REPAIR_SCRIPT_INVALID", Path: issue.Path, Message: issue.Message, Severity: "error"})
	}
	var latest orm.WorkflowConversationVersion
	if err := store.DB().First(&latest, "id=? AND session_id=?", v.ID, s.ID).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	if latest.EditVersion != req.ExpectedVersion {
		adaptiveReplyError(w, errAdaptiveConflict)
		return
	}
	scripts, err := json.Marshal(candidate.Scripts)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	common.ReplyOK(w, map[string]any{"expectedVersion": req.ExpectedVersion, "diagnostics": diagnostics, "valid": !hasDiagnosticErrors(diagnostics), "payload": map[string]string{
		"workflowYaml": candidate.WorkflowYAML, "stateYaml": candidate.StateYAML, "scenarioContent": candidate.ScenarioMD, "scriptsContent": string(scripts), "stateLayoutContent": files["scenario/layout.json"],
	}})
}
