package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/workflow/controlpolicy"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

const generatedWorkflowSource = "generated"

type StartGeneratedWorkflowRequest struct {
	ControlProtocol     string         `json:"control_protocol,omitempty"`
	HostBindingRequired bool           `json:"host_binding_required,omitempty"`
	HostProvider        string         `json:"host_provider,omitempty"`
	OriginRef           string         `json:"origin_ref,omitempty"`
	AdaptiveEnabled     bool           `json:"adaptive_enabled,omitempty"`
	ExpectedVersion     int            `json:"expected_version" required:"true"`
	ConversationID      string         `json:"conversation_id,omitempty"`
	RequestContext      string         `json:"request_context" required:"true"`
	WorkflowMode        string         `json:"workflow_mode" required:"true" enum:"auto,dynamic"`
	TriggerHistoryID    string         `json:"trigger_history_id,omitempty"`
	InputBindings       map[string]any `json:"input_bindings,omitempty"`
}

type GeneratedWorkflowStartResult struct {
	SessionID    string `json:"session_id"`
	WorkflowID   string `json:"workflow_id"`
	WorkflowRef  string `json:"workflow_ref"`
	RevisionID   string `json:"revision_id"`
	WorkflowMode string `json:"workflow_mode"`
	VersionID    string `json:"version_id"`
	Status       string `json:"status"`
}

func generatedInputIdentities(bindings []workflowstore.InputBinding) map[[2]string]string {
	out := map[[2]string]string{}
	for _, binding := range bindings {
		out[[2]string{binding.MaterialID, binding.CreatedByCommandID}] = fmt.Sprintf("%s:%d:%s", binding.ResourceID, binding.ResourceRevision, binding.ContentHash)
	}
	return out
}

// Initial generated packages are conversation drafts, not online releases.
// Their editable copy is independent of the immutable revision pinned by the run.
func adaptiveVersionEditable(db *gorm.DB, v orm.WorkflowConversationVersion) (bool, error) {
	if v.Ordinal != 0 {
		return true, nil
	}
	var base orm.WorkflowResource
	if err := db.First(&base, "id=?", v.BaseResourceID).Error; err != nil {
		return false, err
	}
	return base.Status == "conversation" && base.SourceType == generatedWorkflowSource, nil
}

// StartGeneratedWorkflow freezes an authored draft and starts it without publishing.
// One draft owns one session identity, making retries safe even after a lost response.
func StartGeneratedWorkflow(w http.ResponseWriter, r *http.Request) {
	var req StartGeneratedWorkflowRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || req.ExpectedVersion < 1 || (req.ConversationID == "" && req.ControlProtocol != controlpolicy.Protocol) {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	if req.WorkflowMode != "auto" && req.WorkflowMode != "dynamic" {
		common.ReplyErr(w, "workflow_mode must be 'auto' or 'dynamic'", http.StatusBadRequest)
		return
	}
	if req.ControlProtocol != "" && req.ControlProtocol != controlpolicy.Protocol {
		common.ReplyErr(w, "unsupported control protocol", http.StatusBadRequest)
		return
	}
	originHost, originRef, controller := "lazymind", req.ConversationID, "lazymind"
	if req.ControlProtocol == controlpolicy.Protocol {
		originHost, originRef, controller = "external-agent", req.OriginRef, "external-agent"
		if originRef == "" {
			common.ReplyErr(w, "origin_ref required for external workflow", http.StatusBadRequest)
			return
		}
	}
	owner, draftID := common.UserID(r), common.PathVar(r, "draft_id")
	var session orm.WorkflowSession
	err := common.TransactionWithSQLiteBusyRetry(r.Context(), store.DB(), func(tx *gorm.DB) error {
		if req.ConversationID != "" {
			var conversation orm.Conversation
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND create_user_id=?", req.ConversationID, owner).First(&conversation).Error; err != nil {
				return err
			}
			if conversation.EnableWorkflow != nil && !*conversation.EnableWorkflow {
				return fmt.Errorf("workflow is disabled")
			}
		}
		if scope := workflowstore.ConversationScope(r.Context()); scope != "" && scope != req.ConversationID {
			return workflowstore.ErrPermissionDenied
		}
		var draft orm.WorkflowDraft
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND created_by=? AND deleted_at IS NULL", draftID, owner).First(&draft).Error; err != nil {
			return err
		}
		if draft.Version != req.ExpectedVersion {
			return errAdaptiveConflict
		}
		if draft.AuthoringContextJSON != "" && draft.AuthoringContextJSON != "{}" {
			var source AuthoringTaskContext
			if err := json.Unmarshal([]byte(draft.AuthoringContextJSON), &source); err != nil {
				return err
			}
			if source.ConversationID != req.ConversationID || (source.ExternalRef != "" && source.ExternalRef != originRef) {
				return workflowstore.ErrPermissionDenied
			}
		}
		repository := workflowstore.New(tx)
		bindings, err := repository.ResolveInputBindings(r.Context(), owner, req.InputBindings, "generated:"+draft.ID)
		if err != nil {
			return err
		}
		draft, final := finalizedAuthoringDraft(r.Context(), tx, draft)
		// Reference packages supply structure, never the new workflow's identity.
		workflowID := "generated-" + draft.ID
		var manifest map[string]any
		if err := yaml.Unmarshal([]byte(draft.WorkflowYAMLContent), &manifest); err != nil {
			return err
		}
		if manifest == nil {
			return fmt.Errorf("workflow package is incomplete")
		}
		manifest["id"], manifest["version"] = workflowID, "0.1"
		body, err := yaml.Marshal(manifest)
		if err != nil {
			return err
		}
		draft.WorkflowYAMLContent = string(body)
		bytes, err := workflowFiles(draft)
		if err != nil {
			return err
		}
		files := map[string]string{}
		for path, body := range bytes {
			files[path] = string(body)
		}
		intent, _ := json.Marshal(map[string]string{"text": req.RequestContext})
		if err := tx.First(&session, "id=?", draft.ID).Error; err == nil {
			if session.ControlProtocol != req.ControlProtocol || session.ControllerHost != controller || session.OriginRef != originRef || session.CreateUserID != owner || session.ConversationID != req.ConversationID || session.IntentContext != string(intent) || session.WorkflowMode != req.WorkflowMode {
				return errAdaptiveConflict
			}
			// Compare the immutable initial package, never the editable version copy
			// or the current adaptive revision. A changed draft is not a retry.
			var initial orm.WorkflowConversationVersion
			if err := tx.Select("revision_id").Where("session_id=? AND ordinal=0", session.ID).First(&initial).Error; err != nil {
				return err
			}
			var frozen orm.WorkflowRevision
			if err := tx.Select("tree_hash").First(&frozen, "id=?", initial.RevisionID).Error; err != nil {
				return err
			}
			if frozen.TreeHash != workflowTreeHash(bytes) {
				return errAdaptiveConflict
			}
			var existing []workflowstore.InputBinding
			if err := tx.Where("workflow_session_id=? AND validity='effective'", session.ID).Find(&existing).Error; err != nil {
				return err
			}
			if !reflect.DeepEqual(generatedInputIdentities(existing), generatedInputIdentities(bindings)) {
				return errAdaptiveConflict
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if req.TriggerHistoryID != "" {
			var count int64
			if err := tx.Raw(`SELECT COUNT(*) FROM (
				SELECT id FROM chat_histories WHERE id=? AND conversation_id=?
				UNION ALL SELECT id FROM multi_answers_chat_histories WHERE id=? AND conversation_id=?
			) AS trigger_history`, req.TriggerHistoryID, req.ConversationID, req.TriggerHistoryID, req.ConversationID).Scan(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return workflowstore.ErrPermissionDenied
			}
		}
		if diagnostics := authoringDiagnosticsForRequest(tx, draft, r, &final.Capabilities); !diagnostics.Valid {
			return fmt.Errorf("publication validation failed: %v", diagnostics.Diagnostics)
		}
		now := time.Now().UTC()
		resource := orm.WorkflowResource{ID: uuid.NewString(), WorkflowID: workflowID,
			WorkflowRef: "conversation:" + draft.ID, OwnerUserID: owner, OwnerScope: ownerScope(owner),
			SourceType: generatedWorkflowSource, SourceDraftID: draft.ID, Status: "conversation",
			RelativeRoot: "workflows/conversations/" + draft.ID, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&resource).Error; err != nil {
			return err
		}
		revision, err := saveAdaptiveRevision(tx, &resource, files, "从零构建的初始工作流版本", owner)
		if err != nil {
			return err
		}
		pkg, err := repository.GetWorkflowPackage(r.Context(), owner, resource.WorkflowRef, revision.ID)
		if err != nil {
			return err
		}
		var graph graphengine.CompiledStateGraph
		if err := json.Unmarshal(pkg.CompiledGraph, &graph); err != nil {
			return err
		}
		for material, raw := range req.InputBindings {
			if graph.MaterialProducers[material].Kind != "external" {
				return fmt.Errorf("input must name an external material: %s", material)
			}
			if items, list := raw.([]any); list && len(items) > 1 && graph.MaterialCardinalities[material] != "list" {
				return fmt.Errorf("multiple resources require a list material: %s", material)
			}
		}
		session, _, err = repository.CreateInitializedHostSessionWithTrigger(r.Context(), owner, draft.ID,
			req.ConversationID, originHost, originRef, controller, pkg, req.WorkflowMode,
			req.TriggerHistoryID, string(intent), bindings, workflowstore.ControlSettings{Protocol: req.ControlProtocol, BindingRequired: req.HostBindingRequired, Provider: req.HostProvider})
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(adaptiveEditableFiles(files))
		version := orm.WorkflowConversationVersion{ID: uuid.NewString(), SessionID: session.ID, Ordinal: 0,
			DisplayVersion: "v0.1", BaseResourceID: resource.ID, RevisionID: revision.ID, FilesJSON: string(raw),
			Summary: revision.Message, ChangesJSON: "[]", Outcome: "pending", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&version).Error; err != nil {
			return err
		}
		session.AdaptiveVersionID = version.ID
		if err := tx.Model(&session).Update("adaptive_version_id", version.ID).Error; err != nil {
			return err
		}
		return ConfigureAdaptiveSession(r.Context(), tx, &session, req.AdaptiveEnabled)
	})
	if err != nil {
		if errors.Is(err, workflowstore.ErrPermissionDenied) {
			common.ReplyErr(w, "forbidden", http.StatusForbidden)
		} else if errors.Is(err, workflowstore.ErrSessionConflict) {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
		} else {
			adaptiveReplyError(w, err)
		}
		return
	}
	if session.ConversationID != "" && subagent.EventHooks != nil {
		if err := subagent.EventHooks.CallConversationEventChecked(r.Context(), store.State(), session.ConversationID, "", "workflow_session_created", map[string]any{
			"conversation_id": session.ConversationID, "session_id": session.ID, "workflow_id": session.WorkflowID,
			"workflow_mode": session.WorkflowMode, "status": session.Status, "state_version": session.StateVersion,
		}); err != nil {
			common.ReplyErr(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
	}
	common.ReplyOK(w, GeneratedWorkflowStartResult{SessionID: session.ID, WorkflowID: session.WorkflowID,
		WorkflowRef: session.WorkflowRef, RevisionID: session.WorkflowRevisionID,
		WorkflowMode: session.WorkflowMode, VersionID: session.AdaptiveVersionID, Status: session.Status})
}
