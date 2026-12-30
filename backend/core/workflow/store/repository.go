package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/core/workflow/publication"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/exporter"
	"lazymind/core/taskcenter"
	"lazymind/core/tasktiming"
	"lazymind/core/workflow/artifactgraph"
	"lazymind/core/workflow/controlpolicy"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/document"
)

var (
	ErrNotFound             error = repositoryError("WORKFLOW_NOT_FOUND")
	ErrPermissionDenied     error = repositoryError("PERMISSION_DENIED")
	ErrPreparationNotReady  error = repositoryError("PREPARATION_NOT_READY")
	ErrIdempotencyConflict  error = repositoryError("IDEMPOTENCY_CONFLICT")
	ErrSessionConflict      error = repositoryError("WORKFLOW_SESSION_CONFLICT")
	ErrArtifactInUse        error = artifactgraph.ErrArtifactInUse
	ErrDraftVersionRequired error = repositoryError("DRAFT_VERSION_REQUIRED")
	ErrDraftVersionConflict error = repositoryError("DRAFT_VERSION_CONFLICT")
)

func normalizeWorkflowMode(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "auto") {
		return "auto"
	}
	return "dynamic"
}

// MaxAutomaticWorkflowStepAttempts limits executions controlled autonomously by AI,
// including the initial execution and subsequent AI retries.
// A retry explicitly requested by the user is a separate control path and is
// deliberately not constrained by this budget.
const MaxAutomaticWorkflowStepAttempts = controlpolicy.MaxAutomaticStepAttempts

// Format failures may restart once. Persisted attempts keep this budget across
// agent recreation and service restarts; explicit user retries remain separate.
func AutomaticWorkflowStepAttemptLimit(ctx context.Context, db *gorm.DB, sessionID, stepID string) (int, error) {
	var latest orm.WorkflowSessionStep
	result := db.WithContext(ctx).Where("session_id=? AND step_id=?", sessionID, stepID).
		Order("attempt DESC").Limit(1).Find(&latest)
	if result.Error != nil {
		return 0, result.Error
	}
	if latest.Status == "failed" && latest.TerminalCode == "WORKFLOW_TOOL_NON_RETRYABLE" {
		return 0, nil
	}
	var count int64
	err := db.WithContext(ctx).Model(&orm.WorkflowSessionStep{}).
		Where("session_id=? AND step_id=? AND status=? AND terminal_code=?", sessionID, stepID, "failed", "TOOL_ARGUMENT_RETRY_EXHAUSTED").Count(&count).Error
	if err != nil {
		return 0, err
	}
	if count > 0 {
		return 2, nil
	}
	return MaxAutomaticWorkflowStepAttempts, nil
}

func (r *Repository) AutomaticAttemptLimit(ctx context.Context, sessionID, stepID string) (int, error) {
	return AutomaticWorkflowStepAttemptLimit(ctx, r.db, sessionID, stepID)
}

type repositoryError string

func (e repositoryError) Error() string { return string(e) }

type Repository struct {
	db        *gorm.DB
	mu        sync.RWMutex
	commandMu sync.Mutex
	subs      map[string]map[chan Event]struct{}
}

// ListWorkflowPackages returns active published Workflows visible to owner.
// Enabled settings are respected when present; absence of a setting keeps an
// owned/public Workflow discoverable so newly published revisions are usable.
func (r *Repository) ListWorkflowPackages(ctx context.Context, owner string) ([]WorkflowPackage, error) {
	type row struct {
		orm.WorkflowResource
		TreeHash           string          `gorm:"column:tree_hash"`
		GraphHash          string          `gorm:"column:graph_hash"`
		GraphSchemaVersion string          `gorm:"column:graph_schema_version"`
		CompiledGraph      json.RawMessage `gorm:"column:compiled_graph"`
		Enabled            *bool           `gorm:"column:enabled"`
	}
	var rows []row
	err := r.db.WithContext(ctx).Table("plugins p").
		Select("p.*, pr.tree_hash, pr.graph_hash, pr.graph_schema_version, pr.compiled_graph, ups.enabled").
		Joins("JOIN plugin_revisions pr ON pr.id = p.head_revision_id").
		Joins("LEFT JOIN user_plugin_settings ups ON ups.plugin_ref = p.plugin_ref AND ups.user_id = ?", owner).
		Where("p.status = 'active' AND (p.owner_user_id = ? OR p.owner_user_id = '') AND (ups.enabled IS NULL OR ups.enabled = ?)", owner, true).
		Order("p.plugin_ref ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]WorkflowPackage, 0, len(rows))
	for _, value := range rows {
		out = append(out, WorkflowPackage{ResourceID: value.ID, WorkflowRef: value.WorkflowRef, WorkflowID: value.WorkflowID,
			Name: value.Name, Description: value.Description, WhenToUse: value.WhenToUse,
			SourceType: value.SourceType, RevisionID: value.HeadRevisionID, RevisionNo: value.Version,
			TreeHash: value.TreeHash, GraphHash: value.GraphHash, GraphVersion: value.GraphSchemaVersion,
			CompiledGraph: append([]byte(nil), value.CompiledGraph...), ContainsScripts: value.ContainsScripts})
	}
	return out, nil
}

func (r *Repository) GetWorkflowPackage(ctx context.Context, owner, refOrID, revisionID string) (WorkflowPackage, error) {
	var resource orm.WorkflowResource
	query := r.db.WithContext(ctx).Where("status = 'active' AND (owner_user_id = ? OR owner_user_id = '')", owner)
	if revisionID != "" {
		query = r.db.WithContext(ctx).Where("((status = 'active' AND (owner_user_id = ? OR owner_user_id = '')) OR (status = 'conversation' AND owner_user_id = ?))", owner, owner).
			Where("id IN (SELECT plugin_resource_id FROM plugin_revisions WHERE id = ?)", revisionID)
	}
	if _, err := uuid.Parse(refOrID); err == nil {
		query = query.Where("plugin_ref = ? OR plugin_id = ? OR id = ?", refOrID, refOrID, refOrID)
	} else {
		query = query.Where("plugin_ref = ? OR plugin_id = ?", refOrID, refOrID)
	}
	if err := query.First(&resource).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return WorkflowPackage{}, ErrNotFound
		}
		return WorkflowPackage{}, err
	}
	if revisionID == "" {
		revisionID = resource.HeadRevisionID
	}
	var revision orm.WorkflowRevision
	if err := r.db.WithContext(ctx).Where("id = ? AND plugin_resource_id = ?", revisionID, resource.ID).First(&revision).Error; err != nil {
		return WorkflowPackage{}, ErrNotFound
	}
	var entries []orm.WorkflowRevisionEntry
	if err := r.db.WithContext(ctx).Where("revision_id = ?", revision.ID).Order("path ASC").Find(&entries).Error; err != nil {
		return WorkflowPackage{}, err
	}
	files := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		if entry.BlobHash == nil || entry.EntryType != "file" {
			continue
		}
		var blob orm.WorkflowBlob
		if err := r.db.WithContext(ctx).Where("hash = ?", *entry.BlobHash).First(&blob).Error; err != nil {
			return WorkflowPackage{}, err
		}
		path := entry.Path
		if path == "workflow.yaml" {
			path = "workflow.yaml"
		}
		files[path] = append([]byte(nil), blob.Content...)
	}
	// Force deterministic JSON/map consumers even when the database returned a
	// non-deterministic entry order.
	keys := make([]string, 0, len(files))
	for key := range files {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ordered := make(map[string][]byte, len(keys))
	for _, key := range keys {
		ordered[key] = files[key]
	}
	return WorkflowPackage{ConversationSessionID: revision.ConversationSessionID, ResourceID: resource.ID, WorkflowRef: resource.WorkflowRef, WorkflowID: resource.WorkflowID,
		Name: resource.Name, Description: resource.Description, WhenToUse: resource.WhenToUse,
		SourceType: resource.SourceType, RevisionID: revision.ID, RevisionNo: revision.RevisionNo,
		TreeHash: revision.TreeHash, GraphHash: revision.GraphHash, GraphVersion: revision.GraphSchemaVersion,
		CompiledGraph: append([]byte(nil), revision.CompiledGraph...), ContainsScripts: resource.ContainsScripts,
		Files: ordered}, nil
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db, subs: map[string]map[chan Event]struct{}{}}
}

func Models() []any {
	return []any{&Preparation{}, &Event{}, &Command{}, &InputResource{}, &InputBinding{}}
}

func InputContentHash(content []byte) string {
	return "sha256:" + controlstore.Hash(content)
}

func (r *Repository) ImportInputResource(ctx context.Context, owner, name, mime, hash string, content []byte) (InputResource, bool, error) {
	var existing InputResource
	err := r.db.WithContext(ctx).Where("owner_user_id = ? AND content_hash = ?", owner, hash).First(&existing).Error
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return InputResource{}, false, err
	}
	created := InputResource{ID: uuid.NewString(), OwnerUserID: owner, Name: name, MimeType: mime,
		Size: int64(len(content)), ContentHash: hash, Revision: 1, Content: content, CreatedAt: time.Now().UTC()}
	if err := r.db.WithContext(ctx).Create(&created).Error; err != nil {
		return InputResource{}, false, err
	}
	return created, true, nil
}

func (r *Repository) BindInput(ctx context.Context, owner string, binding InputBinding) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return r.bindInputTx(tx, owner, binding)
	})
}

func (r *Repository) bindInputTx(tx *gorm.DB, owner string, binding InputBinding) error {
	var session orm.WorkflowSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", binding.WorkflowSessionID).
		First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if session.CreateUserID != owner {
		return ErrPermissionDenied
	}
	var resource InputResource
	if err := tx.Where("id = ? AND owner_user_id = ?", binding.ResourceID, owner).First(&resource).Error; err != nil {
		return ErrPermissionDenied
	}
	if resource.Revision != binding.ResourceRevision || resource.ContentHash != binding.ContentHash {
		return ErrIdempotencyConflict
	}
	var existing InputBinding
	err := tx.Where(
		"workflow_session_id = ? AND material_id = ? AND created_by_command_id = ?",
		binding.WorkflowSessionID, binding.MaterialID, binding.CreatedByCommandID,
	).First(&existing).Error
	if err == nil {
		if existing.ResourceType != binding.ResourceType || existing.ResourceID != binding.ResourceID ||
			existing.ResourceRevision != binding.ResourceRevision || existing.ContentHash != binding.ContentHash {
			return ErrIdempotencyConflict
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	binding.ID = uuid.NewString()
	binding.CreatedAt = time.Now().UTC()
	binding.Validity = "effective"
	return tx.Create(&binding).Error
}

func (r *Repository) GetInputResource(ctx context.Context, owner, id string) (InputResource, error) {
	var resource InputResource
	if err := r.db.WithContext(ctx).Where("id = ? AND owner_user_id = ?", id, owner).First(&resource).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return InputResource{}, ErrNotFound
		}
		return InputResource{}, err
	}
	return resource, nil
}

func (r *Repository) ListInputBindings(ctx context.Context, owner, sessionID string) ([]InputBinding, error) {
	if err := r.AuthorizeSession(ctx, sessionID, owner); err != nil {
		return nil, err
	}
	var values []InputBinding
	err := r.db.WithContext(ctx).Where("workflow_session_id = ? AND validity = 'effective'", sessionID).
		Order("material_id ASC, created_at ASC, created_by_command_id ASC, id ASC").Find(&values).Error
	return values, err
}

func (r *Repository) ListArtifacts(ctx context.Context, owner, sessionID string) ([]Artifact, error) {
	if err := r.AuthorizeSession(ctx, sessionID, owner); err != nil {
		return nil, err
	}
	var revisions []orm.WorkflowSlotRevision
	if err := r.db.WithContext(ctx).Where("session_id = ? AND selected = ?", sessionID, true).
		Order("slot_id ASC, list_index ASC, revision ASC").Find(&revisions).Error; err != nil {
		return nil, err
	}
	revisions, err := controlstore.PresentationSlots(r.db.WithContext(ctx), revisions)
	if err != nil {
		return nil, err
	}
	out := make([]Artifact, 0, len(revisions))
	for _, revision := range revisions {
		value, contentType, caption, draftVersion, err := r.resolveArtifact(ctx, revision)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{ID: revision.ID, SessionID: revision.SessionID, SlotID: revision.SlotID,
			Slot: revision.Slot, StepID: revision.StepID, Attempt: revision.Attempt,
			ProducerAttemptID: revision.ProducerAttemptID, Revision: revision.Revision,
			ListIndex: revision.ListIndex, Selected: revision.Selected, Validity: revision.Validity,
			ChangeSource: revision.ChangeSource, ContentType: contentType, Value: value, DraftVersion: draftVersion,
			Caption: caption, Deleted: revision.Validity == "deleted", CreatedAt: revision.CreatedAt})
	}
	return out, nil
}

func (r *Repository) resolveArtifact(ctx context.Context, revision orm.WorkflowSlotRevision) (json.RawMessage, string, *string, int64, error) {
	if revision.HumanArtifactID != nil {
		var value orm.WorkflowHumanArtifact
		if err := r.db.WithContext(ctx).Where("id = ?", *revision.HumanArtifactID).First(&value).Error; err != nil {
			return nil, "", nil, 0, err
		}
		resolved := common.CanonicalizeTextArtifactValue(value.ContentType, value.Value)
		return append(json.RawMessage(nil), resolved...), value.ContentType, value.Caption, value.DraftVersion, nil
	}
	if revision.ArtifactSeq != nil {
		var step orm.WorkflowSessionStep
		if err := r.db.WithContext(ctx).Where("session_id = ? AND step_id = ? AND attempt = ?",
			revision.SessionID, revision.StepID, revision.Attempt).First(&step).Error; err != nil {
			return nil, "", nil, 0, err
		}
		var value orm.SubAgentArtifact
		if err := r.db.WithContext(ctx).Where("task_id = ? AND slot = ? AND seq = ?",
			step.TaskID, revision.Slot, *revision.ArtifactSeq).First(&value).Error; err != nil {
			return nil, "", nil, 0, err
		}
		resolved := common.CanonicalizeTextArtifactValue(value.ContentType, value.Value)
		return append(json.RawMessage(nil), resolved...), value.ContentType, value.Caption, 0, nil
	}
	return append(json.RawMessage(nil), revision.ContentSnapshot...), "json", nil, 0, nil
}

// WithSelectionVersion reads the row and its selection clock in the same snapshot.
// A historical row must not inherit the clock of the currently selected revision.
func WithSelectionVersion(db *gorm.DB) *gorm.DB {
	return db.Select(`*, CASE WHEN selected THEN
		(SELECT state_version FROM plugin_sessions WHERE id = plugin_slot_revisions.session_id)
		ELSE 0 END AS selection_version`)
}

func (r *Repository) ReadArtifact(ctx context.Context, owner, artifactID string) (Artifact, error) {
	var revision orm.WorkflowSlotRevision
	if err := WithSelectionVersion(r.db.WithContext(ctx)).Where("id = ?", artifactID).First(&revision).Error; err != nil {
		return Artifact{}, ErrNotFound
	}
	if err := r.AuthorizeSession(ctx, revision.SessionID, owner); err != nil {
		return Artifact{}, err
	}
	value, contentType, caption, draftVersion, err := r.resolveArtifact(ctx, revision)
	if err != nil {
		return Artifact{}, err
	}
	return Artifact{ID: revision.ID, SessionID: revision.SessionID, SlotID: revision.SlotID,
		Slot: revision.Slot, StepID: revision.StepID, Attempt: revision.Attempt,
		ProducerAttemptID: revision.ProducerAttemptID, Revision: revision.Revision, SelectionVersion: revision.SelectionVersion,
		ListIndex: revision.ListIndex, Selected: revision.Selected, Validity: revision.Validity,
		ChangeSource: revision.ChangeSource, ContentType: contentType, Value: value, DraftVersion: draftVersion,
		Caption: caption, Deleted: revision.Validity == "deleted", CreatedAt: revision.CreatedAt}, nil
}

// artifactItemMaxRevision includes unselected history and tombstones for this item.
// The caller must hold the Session lock while allocating and inserting a revision.
func artifactItemMaxRevision(tx *gorm.DB, current Artifact) (int, error) {
	query := tx.Model(&orm.WorkflowSlotRevision{}).Select("COALESCE(MAX(revision), 0)").
		Where("session_id = ? AND slot_id = ?", current.SessionID, current.SlotID)
	if current.ListIndex == nil {
		query = query.Where("list_index IS NULL")
	} else {
		query = query.Where("list_index = ?", *current.ListIndex)
	}
	var maxRevision int
	err := query.Scan(&maxRevision).Error
	return maxRevision, err
}

func (r *Repository) PatchArtifact(ctx context.Context, owner, artifactID string, baseRevision int,
	contentType string, value json.RawMessage, caption *string, commandID string, draftVersion ...*int64) (Artifact, error) {
	value = common.CanonicalizeTextArtifactValue(contentType, value)
	current, err := r.ReadArtifact(ctx, owner, artifactID)
	if err != nil {
		return Artifact{}, err
	}
	if !current.Selected || current.Deleted || current.Revision != baseRevision {
		return Artifact{}, ErrIdempotencyConflict
	}
	expectedDraft := current.DraftVersion
	if len(draftVersion) > 0 {
		if draftVersion[0] == nil {
			if current.DraftVersion > 0 {
				return Artifact{}, ErrDraftVersionRequired
			}
		} else {
			expectedDraft = *draftVersion[0]
		}
	}
	value, err = document.PreserveProviderMetadata(current.Value, value, contentType)
	if err != nil {
		return Artifact{}, err
	}
	frozen, directory, err := publication.SnapshotEdit(r.db.WithContext(ctx), current.SessionID, contentType, value)
	if err != nil {
		return Artifact{}, err
	}
	value = frozen
	defer func() {
		if err != nil && directory != "" {
			_ = os.RemoveAll(directory)
		}
	}()
	now := time.Now().UTC()
	humanID, revisionID := uuid.NewString(), uuid.NewString()
	var created orm.WorkflowSlotRevision
	err = common.TransactionWithSQLiteBusyRetry(ctx, r.db, func(tx *gorm.DB) error {
		created = orm.WorkflowSlotRevision{}
		session, err := artifactgraph.LockSession(tx, current.SessionID)
		if err != nil {
			return err
		}
		if session.CreateUserID != owner || session.Dismissed || (ConversationScope(ctx) != "" && ConversationScope(ctx) != session.ConversationID) {
			return ErrPermissionDenied
		}
		var baseline orm.WorkflowSlotRevision
		if err := tx.First(&baseline, "id = ?", artifactID).Error; err != nil {
			return err
		}
		if baseline.HumanArtifactID != nil {
			guard := tx.Model(&orm.WorkflowHumanArtifact{}).Where("id = ? AND draft_version = ?", *baseline.HumanArtifactID, expectedDraft).UpdateColumn("draft_version", gorm.Expr("draft_version"))
			if guard.Error != nil {
				return guard.Error
			}
			if guard.RowsAffected != 1 {
				return ErrDraftVersionConflict
			}
		}
		query := tx.Model(&orm.WorkflowSlotRevision{}).Where(
			"session_id = ? AND slot_id = ? AND selected = ?", current.SessionID, current.SlotID, true)
		if current.ListIndex == nil {
			query = query.Where("list_index IS NULL")
		} else {
			query = query.Where("list_index = ?", *current.ListIndex)
		}
		result := query.Where("revision = ? AND validity = ?", baseRevision, "effective").Update("selected", false)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrIdempotencyConflict
		}
		if err := artifactgraph.InvalidateConsumers(ctx, tx, current.SessionID, current.ID); err != nil {
			return err
		}
		if err := tx.Create(&orm.WorkflowHumanArtifact{ID: humanID, SessionID: current.SessionID,
			Slot: current.Slot, ContentType: contentType, Value: value, Caption: caption, CreatedAt: now}).Error; err != nil {
			return err
		}
		maxRevision, err := artifactItemMaxRevision(tx, current)
		if err != nil {
			return err
		}
		created = orm.WorkflowSlotRevision{ID: revisionID, SessionID: current.SessionID,
			SlotID: current.SlotID, Revision: maxRevision + 1, ListIndex: current.ListIndex, Selected: true,
			HumanArtifactID: &humanID, ChangeSource: "agent", ProducerAttemptID: current.ProducerAttemptID,
			Slot: current.Slot, StepID: current.StepID,
			Attempt: current.Attempt, Validity: "effective", CreatedAt: now}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		stateVersion := session.StateVersion + 1
		if err := tx.Model(session).Updates(map[string]any{"state_version": stateVersion, "updated_at": now}).Error; err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"artifact_id": created.ID, "slot_id": created.SlotID,
			"revision": created.Revision, "state_version": stateVersion})
		if err := controlstore.RefreshReviews(tx, session); err != nil {
			return err
		}
		return tx.Create(&orm.WorkflowEvent{SessionID: current.SessionID, OwnerUserID: owner,
			ContractVersion: "workflow.v1", EventType: "artifact.upsert", EntityID: created.ID,
			StateVersion: stateVersion, CommandID: commandID, PayloadJSON: payload, CreatedAt: now}).Error
	})
	if err != nil {
		return Artifact{}, err
	}
	return r.ReadArtifact(ctx, owner, created.ID)
}

// DeleteArtifact creates an immutable selected tombstone revision. Historical
// revisions and their bytes remain readable by id for lineage and audit.
func (r *Repository) DeleteArtifact(ctx context.Context, owner, artifactID string,
	baseRevision int, commandID string) (Artifact, error) {
	current, err := r.ReadArtifact(ctx, owner, artifactID)
	if err != nil {
		return Artifact{}, err
	}
	if !current.Selected || current.Deleted || current.Revision != baseRevision {
		return Artifact{}, ErrIdempotencyConflict
	}
	now := time.Now().UTC()
	humanID, revisionID := uuid.NewString(), uuid.NewString()
	var created orm.WorkflowSlotRevision
	err = common.TransactionWithSQLiteBusyRetry(ctx, r.db, func(tx *gorm.DB) error {
		created = orm.WorkflowSlotRevision{}
		session, err := artifactgraph.LockSession(tx, current.SessionID)
		if err != nil {
			return err
		}
		query := tx.Model(&orm.WorkflowSlotRevision{}).Where(
			"session_id = ? AND slot_id = ? AND selected = ?", current.SessionID, current.SlotID, true)
		if current.ListIndex == nil {
			query = query.Where("list_index IS NULL")
		} else {
			query = query.Where("list_index = ?", *current.ListIndex)
		}
		result := query.Where("revision = ?", baseRevision).Update("selected", false)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrIdempotencyConflict
		}
		if err := artifactgraph.InvalidateConsumers(ctx, tx, current.SessionID, current.ID); err != nil {
			return err
		}
		caption := "deleted"
		if err := tx.Create(&orm.WorkflowHumanArtifact{ID: humanID, SessionID: current.SessionID,
			Slot: current.Slot, ContentType: "application/x-lazymind-deleted",
			Value: json.RawMessage(`null`), Caption: &caption, CreatedAt: now}).Error; err != nil {
			return err
		}
		maxRevision, err := artifactItemMaxRevision(tx, current)
		if err != nil {
			return err
		}
		created = orm.WorkflowSlotRevision{ID: revisionID, SessionID: current.SessionID,
			SlotID: current.SlotID, Revision: maxRevision + 1, ListIndex: current.ListIndex, Selected: true,
			HumanArtifactID: &humanID, ChangeSource: "agent", ProducerAttemptID: current.ProducerAttemptID,
			Slot: current.Slot, StepID: current.StepID,
			Attempt: current.Attempt, Validity: "deleted", CreatedAt: now}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		stateVersion := session.StateVersion + 1
		if err := tx.Model(session).Updates(map[string]any{
			"state_version": stateVersion, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"artifact_id": created.ID,
			"previous_artifact_id": current.ID, "slot_id": created.SlotID,
			"revision": created.Revision, "deleted": true, "state_version": stateVersion})
		if err := controlstore.RefreshReviews(tx, session); err != nil {
			return err
		}
		return tx.Create(&orm.WorkflowEvent{SessionID: current.SessionID, OwnerUserID: owner,
			ContractVersion: "workflow.v1", EventType: "artifact.delete", EntityID: created.ID,
			StateVersion: stateVersion, CommandID: commandID, PayloadJSON: payload, CreatedAt: now}).Error
	})
	if err != nil {
		return Artifact{}, err
	}
	return r.ReadArtifact(ctx, owner, created.ID)
}

func (r *Repository) CommandByID(ctx context.Context, owner, commandID string) (Command, error) {
	var value Command
	if err := r.db.WithContext(ctx).Where("command_id = ? AND owner_user_id = ?", commandID, owner).First(&value).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Command{}, ErrNotFound
		}
		return Command{}, err
	}
	return value, nil
}

// ReplayHandOff recovers a committed legacy step.begin when its MCP retry
// refreshed the state version. The saved digest still checks all caller input.
func (r *Repository) ReplayHandOff(ctx context.Context, owner, sessionID, commandID, version string, request []byte) (Command, error) {
	saved, err := r.CommandByID(ctx, owner, commandID)
	if errors.Is(err, ErrNotFound) {
		return Command{}, ErrIdempotencyConflict
	}
	if err != nil {
		return Command{}, err
	}
	if saved.SessionID != sessionID || saved.ContractVersion != version || saved.HTTPStatus >= http.StatusBadRequest {
		return Command{}, ErrIdempotencyConflict
	}
	var transition orm.WorkflowTransitionCommand
	err = r.db.WithContext(ctx).Select("expected_state_version").
		First(&transition, "command_id = ? AND session_id = ? AND status = ?", commandID, sessionID, "accepted").Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Command{}, ErrIdempotencyConflict
	}
	if err != nil {
		return Command{}, err
	}
	var original map[string]json.RawMessage
	if err := json.Unmarshal(request, &original); err != nil {
		return Command{}, err
	}
	original["expected_state_version"], _ = json.Marshal(transition.ExpectedStateVersion)
	body, err := json.Marshal(original)
	if err != nil {
		return Command{}, err
	}
	if requestHash(body) != saved.RequestHash {
		return Command{}, ErrIdempotencyConflict
	}
	return saved, nil
}

func (r *Repository) UpdateCommandResponse(ctx context.Context, owner, commandID string, status int, response json.RawMessage) error {
	result := r.db.WithContext(ctx).Model(&Command{}).Where("command_id = ? AND owner_user_id = ?", commandID, owner).
		Updates(map[string]any{"http_status": status, "response_json": response})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrNotFound
	}
	return nil
}

type SessionLifecycleState struct {
	SessionID    string `json:"session_id"`
	Status       string `json:"status"`
	StateVersion int64  `json:"state_version"`
	CommandID    string `json:"command_id"`
	ExecutionID  string `json:"execution_id,omitempty"`
	ActionID     string `json:"action_id,omitempty"`
	ResumeReason string `json:"resume_reason,omitempty"`
}

func (r *Repository) SetSessionStopped(ctx context.Context, owner, sessionID, commandID string, stop bool) (SessionLifecycleState, error) {
	var state SessionLifecycleState
	if err := r.AuthorizeSession(ctx, sessionID, owner); err != nil {
		return state, err
	}
	request, _ := json.Marshal(map[string]any{"session_id": sessionID, "stopped": stop})
	// Lifecycle changes do not delegate writes to another handler, so even
	// SQLite can commit the effects and their idempotency receipt atomically.
	command, _, err := r.commandTransactional(ctx, owner, sessionID, commandID, "workflow.v1", request, func(tx *gorm.DB) (int, json.RawMessage, error) {
		session, err := controlstore.LockSession(tx, sessionID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil, ErrNotFound
		}
		if err != nil {
			return 0, nil, err
		}
		_, changed, err := controlstore.ApplyLifecycle(tx, &session, commandID, stop)
		if err != nil {
			var rejected *controlstore.Error
			if !controlstore.Controlled(session) && errors.As(err, &rejected) {
				err = repositoryError(rejected.Code)
			}
			return 0, nil, err
		}
		if changed {
			session.StateVersion++
			if err := tx.Model(&session).Update("state_version", session.StateVersion).Error; err != nil {
				return 0, nil, err
			}
		}
		response, err := json.Marshal(SessionLifecycleState{SessionID: sessionID, Status: session.Status, StateVersion: session.StateVersion, CommandID: commandID})
		return http.StatusOK, response, err
	})
	if err != nil {
		return state, err
	}
	if json.Unmarshal(command.ResponseJSON, &state) != nil {
		return state, repositoryError("STORED_LIFECYCLE_RESPONSE_INVALID")
	}
	state.CommandID = commandID
	return state, nil
}

func (r *Repository) CreateHostSession(ctx context.Context, owner, sessionID, conversationID, originHost,
	originRef, controllerHost string, workflow WorkflowPackage) (orm.WorkflowSession, bool, error) {
	return r.createHostSession(ctx, owner, sessionID, conversationID, originHost, originRef, controllerHost,
		workflow, "dynamic", "", "", nil, ControlSettings{})
}

type ControlSettings struct {
	Protocol        string
	BindingRequired bool
	Provider        string
}

// CreateInitializedHostSession atomically creates a Host Session and persists
// the preparation-derived intent and input bindings. A validation failure must
// not leave an active, partially initialized Session behind.
func (r *Repository) CreateInitializedHostSession(ctx context.Context, owner, sessionID, conversationID, originHost,
	originRef, controllerHost string, workflow WorkflowPackage, workflowMode, intentContext string,
	bindings []InputBinding, control ControlSettings) (orm.WorkflowSession, bool, error) {
	return r.createHostSession(ctx, owner, sessionID, conversationID, originHost, originRef, controllerHost,
		workflow, workflowMode, "", intentContext, bindings, control)
}

// CreateInitializedHostSessionWithTrigger is the same as
// CreateInitializedHostSession, but attaches the session to an existing chat
// history row so hosted Workflow progress can be projected into the transcript.
func (r *Repository) CreateInitializedHostSessionWithTrigger(ctx context.Context, owner, sessionID, conversationID, originHost,
	originRef, controllerHost string, workflow WorkflowPackage, workflowMode, triggerHistoryID, intentContext string,
	bindings []InputBinding, control ControlSettings) (orm.WorkflowSession, bool, error) {
	return r.createHostSession(ctx, owner, sessionID, conversationID, originHost, originRef, controllerHost,
		workflow, workflowMode, triggerHistoryID, intentContext, bindings, control)
}

// InitializeHostSession lets an installed host seed authoritative external materials
// in the creation transaction, before the first session snapshot is published.
var InitializeHostSession func(context.Context, *gorm.DB, orm.WorkflowSession, WorkflowPackage) error

func (r *Repository) createHostSession(ctx context.Context, owner, sessionID, conversationID, originHost,
	originRef, controllerHost string, workflow WorkflowPackage, workflowMode, triggerHistoryID, intentContext string,
	bindings []InputBinding, control ControlSettings) (orm.WorkflowSession, bool, error) {
	if workflow.ConversationSessionID != "" && workflow.ConversationSessionID != sessionID {
		return orm.WorkflowSession{}, false, ErrPermissionDenied
	}
	if control.Protocol != "" {
		if control.Protocol != controlpolicy.Protocol || controllerHost != "external-agent" {
			return orm.WorkflowSession{}, false, repositoryError("CONTROL_PROTOCOL_UNSUPPORTED")
		}
		if !r.db.Migrator().HasTable(&orm.WorkflowReviewCheckpoint{}) || !r.db.Migrator().HasTable(&orm.WorkflowHostAction{}) {
			return orm.WorkflowSession{}, false, repositoryError("CONTROL_SCHEMA_UNAVAILABLE")
		}
	}
	if scope := ConversationScope(ctx); scope != "" && scope != strings.TrimSpace(conversationID) {
		return orm.WorkflowSession{}, false, ErrPermissionDenied
	}
	if originHost == "" {
		originHost = "lazymind"
	}
	if controllerHost == "" {
		controllerHost = originHost
	}
	workflowMode = normalizeWorkflowMode(workflowMode)
	var created orm.WorkflowSession
	createdNow := false
	err := common.TransactionWithSQLiteBusyRetry(ctx, r.db, func(tx *gorm.DB) error {
		// A failed snapshot must not leak callback-local creation state into a
		// retry. All initialization effects below belong to this transaction.
		created = orm.WorkflowSession{}
		createdNow = false
		if conversationID != "" {
			var conversation struct{ ID string }
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("conversations").
				Select("id").Where("id = ? AND create_user_id = ?", conversationID, owner).
				Take(&conversation).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrPermissionDenied
				}
				return err
			}
		}
		var existing orm.WorkflowSession
		if err := tx.Where("id = ?", sessionID).First(&existing).Error; err == nil {
			// A saved or user-selected approval mode supersedes the preparation's
			// mode. Replaying creation must preserve that run's current setting.
			if existing.CreateUserID != owner || existing.WorkflowRevisionID != workflow.RevisionID ||
				existing.ConversationID != conversationID || (existing.ApprovalMode == "" && existing.WorkflowMode != workflowMode) {
				return ErrIdempotencyConflict
			}
			if triggerHistoryID != "" && existing.TriggerHistoryID == "" {
				if err := tx.Model(&orm.WorkflowSession{}).Where("id = ?", existing.ID).
					Update("trigger_history_id", triggerHistoryID).Error; err != nil {
					return err
				}
				existing.TriggerHistoryID = triggerHistoryID
			}
			created = existing
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		} else {
			now := time.Now().UTC()
			if conversationID != "" {
				var current []orm.WorkflowSession
				if err := tx.Where("conversation_id = ? AND dismissed = false", conversationID).
					Order("created_at ASC").Find(&current).Error; err != nil {
					return err
				}
				if len(current) > 0 {
					if !allTerminalSessions(current) {
						return ErrSessionConflict
					}
					ids := make([]string, 0, len(current))
					for _, session := range current {
						ids = append(ids, session.ID)
					}
					if err := tx.Model(&orm.WorkflowSession{}).Where("id IN ?", ids).
						Updates(map[string]any{"dismissed": true, "updated_at": now}).Error; err != nil {
						return err
					}
				}
			}
			created = orm.WorkflowSession{ID: sessionID, ConversationID: conversationID, OriginHost: originHost,
				OriginRef: originRef, ControllerHost: controllerHost, WorkflowID: workflow.WorkflowID,
				WorkflowRef: workflow.WorkflowRef, WorkflowRevisionID: workflow.RevisionID,
				WorkflowRevisionNo: workflow.RevisionNo, WorkflowTreeHash: workflow.TreeHash,
				StateVersion: 1, GraphHash: workflow.GraphHash, GraphSchemaVersion: workflow.GraphVersion,
				TriggerHistoryID: triggerHistoryID,
				WorkflowMode:     workflowMode, Status: "active", CreateUserID: owner,
				CreatedAt: now, UpdatedAt: now}
			if err := ApplySavedApprovalMode(tx, &created); err != nil {
				return err
			}
			if control.Protocol != "" {
				binding, err := json.Marshal(controlstore.Binding{Required: control.BindingRequired, Provider: control.Provider})
				if err != nil {
					return err
				}
				created.ControlProtocol, created.ControlBindingJSON = control.Protocol, string(binding)
			}
			if err := tx.Create(&created).Error; err != nil {
				return err
			}
			if err := tasktiming.BindWorkflow(ctx, tx, created, now); err != nil {
				return err
			}
			createdNow = true
		}
		if intentContext != "" {
			if err := tx.Model(&orm.WorkflowSession{}).Where("id = ?", created.ID).
				Update("intent_context", intentContext).Error; err != nil {
				return err
			}
			created.IntentContext = intentContext
		}
		for _, binding := range bindings {
			binding.WorkflowSessionID = created.ID
			if err := r.bindInputTx(tx, owner, binding); err != nil {
				return err
			}
		}
		if createdNow && InitializeHostSession != nil {
			if err := InitializeHostSession(ctx, tx, created, workflow); err != nil {
				return err
			}
		}
		if err := taskcenter.EnsureWorkflowTask(ctx, tx, created); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return orm.WorkflowSession{}, false, err
	}
	if !createdNow {
		return created, false, nil
	}
	exporter.PrewarmWorkflow(workflow.Files["workflow.yaml"])
	payload, _ := json.Marshal(map[string]any{"session_id": created.ID, "status": "active", "state_version": 1})
	_ = r.AppendEvent(ctx, &Event{SessionID: created.ID, OwnerUserID: owner, EventType: "workflow.snapshot",
		EntityID: created.ID, StateVersion: 1, PayloadJSON: payload})
	return created, true, nil
}

func allTerminalSessions(sessions []orm.WorkflowSession) bool {
	for _, session := range sessions {
		switch session.Status {
		case "completed", "failed", "stopped":
		default:
			return false
		}
	}
	return true
}

func (r *Repository) UpdateSessionIntent(ctx context.Context, sessionID, intentContext string) error {
	return r.db.WithContext(ctx).Model(&orm.WorkflowSession{}).
		Where("id = ?", sessionID).
		Updates(map[string]any{
			"intent_context": intentContext,
			"updated_at":     time.Now().UTC(),
		}).Error
}

type TaskAttemptStatus struct {
	Validity         string            `json:"validity,omitempty"`
	TaskID           string            `json:"task_id"`
	StepID           string            `json:"step_id"`
	Status           string            `json:"status"`
	Attempt          int               `json:"attempt"`
	TerminalCode     string            `json:"terminal_code,omitempty"`
	FailureReason    string            `json:"failure_reason,omitempty"`
	BackgroundCounts *BackgroundCounts `json:"background_counts,omitempty"`
}

type BackgroundCounts struct {
	Generated *int `json:"generated_count"`
	Reused    *int `json:"reused_count"`
}

const mediaCapabilityDependencyMarker = "MEDIA_CAPABILITY_DEPENDENCY_MISSING"

func markedFailureReason(text string) string {
	markerIndex := strings.Index(text, mediaCapabilityDependencyMarker)
	if markerIndex < 0 {
		return ""
	}
	tail := text[markerIndex:]
	start := strings.IndexByte(tail, '{')
	if start < 0 {
		return strings.TrimSpace(tail)
	}
	depth := 0
	quoted := false
	escaped := false
	for i := start; i < len(tail); i++ {
		char := tail[i]
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if char == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		switch char {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return strings.TrimSpace(tail[:i+1])
			}
		}
	}
	return strings.TrimSpace(tail)
}

func markedFailureFromValue(value any) string {
	switch current := value.(type) {
	case string:
		return markedFailureReason(current)
	case []any:
		for _, item := range current {
			if marked := markedFailureFromValue(item); marked != "" {
				return marked
			}
		}
	case map[string]any:
		for _, key := range []string{"value", "error", "message", "reason", "result"} {
			if marked := markedFailureFromValue(current[key]); marked != "" {
				return marked
			}
		}
		for _, item := range current {
			if marked := markedFailureFromValue(item); marked != "" {
				return marked
			}
		}
	}
	return ""
}

type attemptToolResult struct {
	Name   string `json:"name"`
	Result any    `json:"result"`
}

func attemptToolResults(content json.RawMessage) []attemptToolResult {
	var payload struct {
		ToolResults []attemptToolResult `json:"tool_results"`
	}
	if json.Unmarshal(content, &payload) != nil {
		return nil
	}
	return payload.ToolResults
}

func (r attemptToolResult) text() string {
	if value, ok := r.Result.(string); ok {
		return value
	}
	encoded, _ := json.Marshal(r.Result)
	return string(encoded)
}

func backgroundCounts(content json.RawMessage) *BackgroundCounts {
	results := attemptToolResults(content)
	for i := len(results) - 1; i >= 0; i-- {
		if results[i].Name != "ppt_generate_background_images" {
			continue
		}
		var receipt struct {
			OK    bool             `json:"ok"`
			Value BackgroundCounts `json:"value"`
		}
		if json.Unmarshal([]byte(results[i].text()), &receipt) == nil && receipt.OK &&
			receipt.Value.Generated != nil && receipt.Value.Reused != nil {
			return &receipt.Value
		}
	}
	return nil
}

func toolStepFailureReason(content json.RawMessage) string {
	results := attemptToolResults(content)
	for i := len(results) - 1; i >= 0; i-- {
		result := results[i]
		if marked := markedFailureFromValue(result.Result); marked != "" {
			return marked
		}
		text := result.text()
		// A later call rejected by the guard must not mask the provider failure.
		if result.Name == "ppt_generate_background_images" && strings.Contains(text, "exceeded the per-step call cap") {
			continue
		}
		var receipt struct {
			OK *bool `json:"ok"`
		}
		if json.Unmarshal([]byte(text), &receipt) == nil {
			if receipt.OK == nil || *receipt.OK {
				continue
			}
		} else if !strings.Contains(text, "'ok': False") {
			continue
		}
		text = strings.TrimSpace(text)
		if len(text) > 4000 {
			text = text[:4000]
		}
		if name := strings.TrimSpace(result.Name); name != "" {
			return name + ": " + text
		}
		return text
	}
	return ""
}

func attemptFailureReason(
	row orm.WorkflowSessionStep,
	summaries map[string]string,
	toolFailures map[string]string,
) string {
	if row.Status != "failed" && row.Status != "canceled" && row.Status != "interrupted" {
		return ""
	}
	if reason := strings.TrimSpace(toolFailures[row.TaskID]); reason != "" {
		return reason
	}
	if summary := strings.TrimSpace(summaries[row.TaskID]); summary != "" {
		return summary
	}
	var result map[string]any
	if json.Unmarshal([]byte(row.ResultJSON), &result) == nil {
		for _, key := range []string{"error", "message", "reason"} {
			if text := strings.TrimSpace(fmt.Sprint(result[key])); text != "" && text != "<nil>" {
				return text
			}
		}
		if nested, ok := result["result"].(map[string]any); ok {
			for _, key := range []string{"error", "message", "reason"} {
				if text := strings.TrimSpace(fmt.Sprint(nested[key])); text != "" && text != "<nil>" {
					return text
				}
			}
		}
	}
	return strings.TrimSpace(row.TerminalCode)
}

func (r *Repository) AutomaticAttemptCount(ctx context.Context, sessionID, stepID string) (int64, error) {
	limit, err := r.AutomaticAttemptLimit(ctx, sessionID, stepID)
	if err != nil {
		return 0, err
	}
	operations := []string{"execute", "retry"}
	if limit < MaxAutomaticWorkflowStepAttempts {
		operations = append(operations, "rewind")
	}
	var count int64
	err = r.db.WithContext(ctx).Model(&orm.WorkflowTransitionCommand{}).
		Where("session_id = ? AND target_step_id = ? AND operation IN ? AND retry_origin = ? AND status = ?",
			sessionID, stepID, operations, "automatic", "accepted").Count(&count).Error
	return count, err
}

func (r *Repository) WaitTaskStatuses(ctx context.Context, sessionID string, taskIDs []string) (map[string]TaskAttemptStatus, error) {
	statuses := map[string]TaskAttemptStatus{}
	if len(taskIDs) == 0 {
		return statuses, nil
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		var rows []orm.WorkflowSessionStep
		if err := r.db.WithContext(ctx).Where("session_id = ? AND task_id IN ?", sessionID, taskIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		terminal := len(rows) == len(taskIDs)
		for _, row := range rows {
			statuses[row.TaskID] = TaskAttemptStatus{TaskID: row.TaskID, StepID: row.StepID,
				Status: row.Status, Attempt: row.Attempt, TerminalCode: row.TerminalCode, Validity: row.Validity}
			if (row.AdaptiveBoundaryPending && (row.Status == "succeeded" || row.Status == "failed")) || (row.Status != "succeeded" && row.Status != "failed" && row.Status != "canceled" && row.Status != "interrupted") {
				terminal = false
			}
		}
		if terminal {
			// A stop request fences attempts before their executors have exited.
			// Do not release Chat to summarize until every stop receipt for this
			// session has arrived, including parallel attempts outside this call.
			var pendingStops int64
			if err := r.db.WithContext(ctx).Model(&orm.WorkflowSessionStep{}).
				Where("session_id = ? AND terminal_code = ?", sessionID, "WORKFLOW_STOP_REQUESTED").
				Count(&pendingStops).Error; err != nil {
				return nil, err
			}
			terminal = pendingStops == 0
		}
		if terminal {
			var tasks []orm.SubAgentTask
			_ = r.db.WithContext(ctx).Select("id", "summary").Where("id IN ?", taskIDs).Find(&tasks).Error
			summaries := make(map[string]string, len(tasks))
			for _, task := range tasks {
				summaries[task.ID] = task.Summary
			}
			var toolSteps []orm.SubAgentStep
			_ = r.db.WithContext(ctx).
				Select("task_id", "seq", "content").
				Where("task_id IN ? AND role = ?", taskIDs, "tool").
				Order("task_id ASC, seq DESC").
				Find(&toolSteps).Error
			toolFailures := make(map[string]string, len(toolSteps))
			for _, step := range toolSteps {
				status := statuses[step.TaskID]
				if status.Status == "succeeded" {
					if status.StepID == "generate_backgrounds" && status.Validity != "stale" && status.BackgroundCounts == nil {
						status.BackgroundCounts = backgroundCounts(step.Content)
						statuses[step.TaskID] = status
					}
					continue
				}
				if toolFailures[step.TaskID] != "" {
					continue
				}
				toolFailures[step.TaskID] = toolStepFailureReason(step.Content)
			}
			for _, row := range rows {
				status := statuses[row.TaskID]
				status.FailureReason = attemptFailureReason(row, summaries, toolFailures)
				statuses[row.TaskID] = status
			}
			return statuses, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (r *Repository) AutoMigrate() error { return r.db.AutoMigrate(Models()...) }

func (r *Repository) PreparationByKey(ctx context.Context, owner, key string) (Preparation, error) {
	var prepared Preparation
	err := r.db.WithContext(ctx).Where("owner_user_id = ? AND idempotency_key = ?", owner, key).First(&prepared).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Preparation{}, ErrNotFound
	}
	return prepared, err
}

func (r *Repository) Prepare(ctx context.Context, owner, key, workflowID, version string, request, response json.RawMessage) (Preparation, bool, error) {
	var existing Preparation
	err := r.db.WithContext(ctx).Where("owner_user_id = ? AND idempotency_key = ?", owner, key).First(&existing).Error
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return Preparation{}, false, err
	}
	now := time.Now().UTC()
	created := Preparation{ID: uuid.NewString(), IdempotencyKey: key, OwnerUserID: owner, WorkflowID: workflowID, ContractVersion: version, RequestJSON: request, ResponseJSON: response, CreatedAt: now, UpdatedAt: now}
	result := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&created)
	if result.Error != nil {
		return Preparation{}, false, result.Error
	}
	if result.RowsAffected == 0 {
		if err := r.db.WithContext(ctx).Where("owner_user_id = ? AND idempotency_key = ?", owner, key).First(&existing).Error; err != nil {
			return Preparation{}, false, err
		}
		return existing, false, nil
	}
	return created, true, nil
}

func (r *Repository) Consume(ctx context.Context, id, owner, sessionID string) (Preparation, bool, error) {
	var result Preparation
	consumed := false
	// Reserve SQLite's writer before reading the preparation. FOR UPDATE is
	// ignored there, so a deferred read snapshot cannot safely be promoted after
	// a concurrent writer commits. This callback contains only database effects.
	err := common.ImmediateTransactionWithSQLiteBusyRetry(ctx, r.db, func(tx *gorm.DB) error {
		result, consumed = Preparation{}, false
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&result).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if result.OwnerUserID != owner {
			return ErrPermissionDenied
		}
		var prepared struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(result.ResponseJSON, &prepared) != nil || (prepared.Status != "" && prepared.Status != "ready") {
			return ErrPreparationNotReady
		}
		if result.ConsumedAt != nil {
			return nil
		}
		now := time.Now().UTC()
		if err := tx.Model(&Preparation{}).Where("id = ? AND consumed_at IS NULL", id).Updates(map[string]any{"consumed_at": now, "session_id": sessionID, "updated_at": now}).Error; err != nil {
			return err
		}
		result.ConsumedAt, result.SessionID, result.UpdatedAt = &now, sessionID, now
		consumed = true
		return nil
	})
	return result, consumed, err
}

func requestHash(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }

func (r *Repository) Command(ctx context.Context, owner, sessionID, commandID, version string, request []byte, execute func(*gorm.DB) (int, json.RawMessage, error)) (Command, bool, error) {
	if r.db.Dialector.Name() == "sqlite" {
		// The delegated transition uses the shared Core DB directly. Keeping an
		// outer SQLite transaction open while it executes makes that inner write
		// contend with our own read snapshot and produces SQLITE_BUSY_SNAPSHOT.
		// Serialize local commands, execute without an outer transaction, then
		// persist the facade result in a short retryable transaction.
		r.commandMu.Lock()
		defer r.commandMu.Unlock()
		return r.commandSQLite(ctx, owner, sessionID, commandID, version, request, execute)
	}
	return r.commandTransactional(ctx, owner, sessionID, commandID, version, request, execute)
}

func (r *Repository) commandTransactional(ctx context.Context, owner, sessionID, commandID, version string, request []byte, execute func(*gorm.DB) (int, json.RawMessage, error)) (Command, bool, error) {
	var result Command
	var committedEvent *Event
	hash := requestHash(request)
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("command_id = ?", commandID).First(&result).Error; err == nil {
			if result.OwnerUserID != owner {
				return ErrPermissionDenied
			}
			if result.RequestHash != hash {
				return ErrIdempotencyConflict
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		status, response, err := execute(tx)
		if err != nil {
			return err
		}
		result = Command{CommandID: commandID, OwnerUserID: owner, SessionID: sessionID, ContractVersion: version, RequestHash: hash, HTTPStatus: status, ResponseJSON: response, CreatedAt: time.Now().UTC()}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if status < 400 {
			var responseObject map[string]any
			_ = json.Unmarshal(response, &responseObject)
			stateVersion, _ := responseObject["state_version"].(float64)
			event := &Event{SessionID: sessionID, OwnerUserID: owner, ContractVersion: version, EventType: "workflow.patch", EntityID: sessionID, StateVersion: int64(stateVersion), CommandID: commandID, PayloadJSON: response, CreatedAt: time.Now().UTC()}
			if err := tasktiming.PersistWorkflowEvent(tx, event); err != nil {
				return err
			}
			committedEvent = event
		}
		created = true
		return nil
	})
	if err != nil {
		return Command{}, false, err
	}
	if committedEvent != nil {
		r.publish(*committedEvent)
	}
	return result, created, nil
}

func (r *Repository) commandSQLite(ctx context.Context, owner, sessionID, commandID, version string, request []byte, execute func(*gorm.DB) (int, json.RawMessage, error)) (Command, bool, error) {
	hash := requestHash(request)
	var existing Command
	if err := r.db.WithContext(ctx).Where("command_id = ?", commandID).First(&existing).Error; err == nil {
		if existing.OwnerUserID != owner {
			return Command{}, false, ErrPermissionDenied
		}
		if existing.RequestHash != hash {
			return Command{}, false, ErrIdempotencyConflict
		}
		return existing, false, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return Command{}, false, err
	}

	status, response, err := execute(r.db.WithContext(ctx))
	if err != nil {
		return Command{}, false, err
	}
	result := Command{CommandID: commandID, OwnerUserID: owner, SessionID: sessionID,
		ContractVersion: version, RequestHash: hash, HTTPStatus: status,
		ResponseJSON: response, CreatedAt: time.Now().UTC()}
	var committedEvent *Event
	err = common.TransactionWithSQLiteBusyRetry(ctx, r.db, func(tx *gorm.DB) error {
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if status >= 400 {
			return nil
		}
		var responseObject map[string]any
		_ = json.Unmarshal(response, &responseObject)
		stateVersion, _ := responseObject["state_version"].(float64)
		committedEvent = &Event{SessionID: sessionID, OwnerUserID: owner,
			ContractVersion: version, EventType: "workflow.patch", EntityID: sessionID,
			StateVersion: int64(stateVersion), CommandID: commandID,
			PayloadJSON: response, CreatedAt: time.Now().UTC()}
		return tasktiming.PersistWorkflowEvent(tx, committedEvent)
	})
	if err != nil {
		return Command{}, false, err
	}
	if committedEvent != nil {
		r.publish(*committedEvent)
	}
	return result, true, nil
}

func (r *Repository) AppendEvent(ctx context.Context, event *Event) error {
	if event.ContractVersion == "" {
		event.ContractVersion = "workflow.v1"
	}
	event.CreatedAt = time.Now().UTC()
	db := r.db.WithContext(ctx)
	var session orm.WorkflowSession
	if db.Migrator().HasColumn(&orm.WorkflowSession{}, "control_protocol") {
		if err := db.Where("id = ?", event.SessionID).First(&session).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	if controlstore.Controlled(session) {
		if err := common.TransactionWithSQLiteBusyRetry(ctx, r.db, func(tx *gorm.DB) error {
			if _, err := controlstore.LockSession(tx, event.SessionID); err != nil {
				return err
			}
			return tasktiming.PersistWorkflowEvent(tx, event)
		}); err != nil {
			return err
		}
	} else if err := tasktiming.PersistWorkflowEvent(db, event); err != nil {
		return err
	}
	r.publish(*event)
	return nil
}

func (r *Repository) publish(event Event) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ch := range r.subs[event.SessionID] {
		select {
		case ch <- event:
		default:
		}
	}
}

func (r *Repository) Replay(ctx context.Context, sessionID, owner string, after int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var events []Event
	err := r.db.WithContext(ctx).Where("session_id = ? AND owner_user_id = ? AND id > ?", sessionID, owner, after).Order("id ASC").Limit(limit).Find(&events).Error
	return events, err
}

// LatestEventID returns the cursor represented by a freshly loaded session snapshot.
// It lets a new stream start from current state instead of replaying creation-time
// patches on top of that newer snapshot.
func (r *Repository) LatestEventID(ctx context.Context, sessionID, owner string) (int64, error) {
	var row struct {
		Cursor int64 `gorm:"column:cursor"`
	}
	err := r.db.WithContext(ctx).Model(&orm.WorkflowEvent{}).
		Select("COALESCE(MAX(id), 0) AS cursor").
		Where("session_id = ? AND owner_user_id = ?", sessionID, owner).
		Scan(&row).Error
	return row.Cursor, err
}

func (r *Repository) AuthorizeSession(ctx context.Context, sessionID, owner string) error {
	var session struct {
		CreateUserID   string `gorm:"column:create_user_id"`
		ConversationID string `gorm:"column:conversation_id"`
	}
	result := r.db.WithContext(ctx).Table("plugin_sessions").
		Select("create_user_id, conversation_id").Where("id = ?", sessionID).Take(&session)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if result.Error != nil {
		return result.Error
	}
	if session.CreateUserID != owner {
		return ErrPermissionDenied
	}
	if conversationID := ConversationScope(ctx); conversationID != "" && session.ConversationID != conversationID {
		return ErrPermissionDenied
	}
	return nil
}

func (r *Repository) Subscribe(sessionID string) (<-chan Event, func()) {
	ch := make(chan Event, 32)
	r.mu.Lock()
	if r.subs[sessionID] == nil {
		r.subs[sessionID] = map[chan Event]struct{}{}
	}
	r.subs[sessionID][ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		if _, ok := r.subs[sessionID][ch]; ok {
			delete(r.subs[sessionID], ch)
			close(ch)
		}
		r.mu.Unlock()
	}
}

// Database supplies the existing transaction connection to Core's shared
// Artifact mutation service. It is never exposed through the HTTP contract.
func (r *Repository) Database() *gorm.DB { return r.db }

// AtomicCommand executes a trusted command using the supplied transaction on all DBs.
// Unlike Command's delegated HTTP path, the callback must never write through another DB handle.
func (r *Repository) AtomicCommand(ctx context.Context, owner, sessionID, commandID, version string, request []byte, execute func(*gorm.DB) (int, json.RawMessage, error)) (Command, bool, error) {
	r.commandMu.Lock()
	defer r.commandMu.Unlock()
	return r.commandTransactional(ctx, owner, sessionID, commandID, version, request, execute)
}
