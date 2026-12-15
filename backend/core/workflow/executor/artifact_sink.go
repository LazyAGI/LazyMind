package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/core/workflow/controlstore"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/taskcenter"
	"lazymind/core/workflow/artifactfile"
	"lazymind/core/workflow/artifactgraph"
	"lazymind/core/workflow/publication"
)

// DBArtifactSink is the shared executor output writer. Host implementations
// report values through callbacks and never write Host-private Artifact tables.
type DBArtifactSink struct{ DB *gorm.DB }

func artifactRevisionExists(tx *gorm.DB, attemptID, slot string, seq int) (bool, error) {
	var existing orm.WorkflowSlotRevision
	err := tx.Where("producer_attempt_id = ? AND slot = ? AND artifact_seq = ?", attemptID, slot, seq).
		First(&existing).Error
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func validateDeclaredArtifactType(attempt AttemptContext, artifact Artifact) error {
	declared := strings.ToLower(strings.TrimSpace(attempt.DeclaredOutputTypes[artifact.Slot]))
	actual := strings.ToLower(strings.TrimSpace(artifact.ContentType))
	if declared == "" {
		return nil
	}
	valid := actual == declared ||
		(common.IsTextArtifactContentType(declared) && common.IsTextArtifactContentType(actual))
	if declared == "file" {
		valid = actual == "file" || actual == "file_list"
	} else if actual == "file" && (declared == "text" || declared == "json") {
		// Large logical text/JSON values are intentionally offloaded by the Host.
		// The outer artifact is then a file carrier while its metadata preserves
		// the declared logical type. Accept only that explicit, typed carrier so a
		// plain file cannot silently satisfy an unrelated output contract.
		var carrier struct {
			Type string `json:"type"`
			Path string `json:"path"`
		}
		if json.Unmarshal(artifact.Value, &carrier) == nil {
			valid = strings.EqualFold(strings.TrimSpace(carrier.Type), declared) &&
				strings.TrimSpace(carrier.Path) != ""
		}
	}
	if !valid {
		return fmt.Errorf("artifact slot %q requires content type %q, got %q", artifact.Slot, declared, actual)
	}
	return nil
}

// NormalizeArtifact is the single output contract check for every executor.
func NormalizeArtifact(attempt AttemptContext, artifact Artifact) (Artifact, error) {
	artifact.Slot = strings.TrimSpace(artifact.Slot)
	outputs := attempt.DeclaredOutputs
	if len(outputs) == 0 {
		outputs = attempt.RequiredOutputs
	}
	declared := false
	for _, slot := range outputs {
		if slot == artifact.Slot {
			declared = true
			break
		}
	}
	if !declared {
		return artifact, controlstore.Reject("OUTPUT_SLOT_UNDECLARED", "artifact slot is not declared: "+artifact.Slot)
	}
	if len(artifact.Value) == 0 || !json.Valid(artifact.Value) || bytes.Equal(bytes.TrimSpace(artifact.Value), []byte("null")) {
		return artifact, controlstore.Reject("INVALID_ARTIFACT", "artifact value must be non-null JSON")
	}
	if artifact.Seq < 1 {
		artifact.Seq = 1
	}
	if artifact.ContentType == "" {
		artifact.ContentType = attempt.DeclaredOutputTypes[artifact.Slot]
	}
	if artifact.ContentType == "" {
		artifact.ContentType = "application/json"
	}
	if err := validateDeclaredArtifactType(attempt, artifact); err != nil {
		return artifact, controlstore.Reject("OUTPUT_TYPE_MISMATCH", err.Error())
	}
	value, err := artifactfile.NormalizeImageValue(artifact.ContentType, artifact.Value)
	if err != nil {
		return artifact, controlstore.Reject("INVALID_ARTIFACT", err.Error())
	}
	artifact.Value = value
	return artifact, nil
}

// Immutable files have content hashes; their generated storage path is not identity.
func artifactIdentity(raw json.RawMessage, contentType string) []byte {
	if normalized, err := artifactfile.NormalizeImageValue(contentType, raw); err == nil {
		raw = normalized
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return raw
	}
	// Snapshot materializes only the top-level file carrier, not arbitrary JSON.
	if file, ok := value.(map[string]any); ok && file["storage"] == "managed_file" && contentType != "json" && contentType != "application/json" && !strings.HasPrefix(contentType, "text") {
		if hash, ok := file["sha256"].(string); ok && strings.HasPrefix(hash, "sha256:") {
			delete(file, "path")
		}
	}
	encoded, _ := json.Marshal(value)
	return encoded
}

func (sink DBArtifactSink) Save(ctx context.Context, attempt AttemptContext, artifact Artifact) error {
	if sink.DB == nil || attempt.AttemptID == "" || artifact.Slot == "" {
		return errors.New("artifact sink requires a database, attempt and slot")
	}
	if err := validateDeclaredArtifactType(attempt, artifact); err != nil {
		return err
	}
	now := time.Now().UTC()
	valueID := uuid.NewString()
	var sessionInfo orm.WorkflowSession
	if err := sink.DB.WithContext(ctx).First(&sessionInfo, "id = ?", attempt.SessionID).Error; err != nil {
		return err
	}
	controlled := controlstore.Controlled(sessionInfo)
	if UsesPPTImageContract(attempt) && attempt.StepID == "generate_ppt" {
		switch artifact.Slot {
		case "native_pptx", "preview_html", "preview_notes":
			format, err := pptOption(sink.DB.WithContext(ctx), attempt, "presentation_output_format")
			if err != nil {
				return err
			}
			if !controlstore.PresentationSlotAllowed(format, artifact.Slot) {
				return controlstore.Reject("INVALID_ARTIFACT", "Output slot does not match the selected presentation format: "+artifact.Slot)
			}
		}
	}
	validatePPT := attempt.Metadata["executor_host"] == "external-agent" && UsesPPTImageContract(attempt)
	if validatePPT && (artifact.Slot == "material_images" || artifact.Slot == "background_images") {
		imageValue, err := normalizePPTImageUpload(artifact.Slot, artifact.Value)
		if err != nil {
			return err
		}
		artifact.Value = imageValue
	}
	value, err := artifactfile.NormalizeImageValue(artifact.ContentType, artifact.Value)
	if err != nil {
		return controlstore.Reject("INVALID_ARTIFACT", err.Error())
	}
	artifact.Value = value
	var storedValue json.RawMessage
	var cleanupDirectory string
	transactionalOutputs, err := publication.PublicationEnabled(sink.DB.WithContext(ctx), sessionInfo)
	if err != nil {
		return err
	}
	if controlled || transactionalOutputs {
		artifact, err = NormalizeArtifact(attempt, artifact)
		if err != nil {
			return err
		}
	}
	// Adaptive retention and comparison need immutable files from native hosts
	// too. Materialize alone only handles already-inline external payloads and
	// leaves a native {path, filename, size} publication unfrozen.
	if controlled || transactionalOutputs || sessionInfo.AdaptiveEnabled {
		storedValue, cleanupDirectory, err = artifactfile.Snapshot(attempt.SessionID, valueID, artifact.ContentType, artifact.Value)
	} else {
		storedValue, cleanupDirectory, err = artifactfile.Materialize(attempt.SessionID, valueID, artifact.Value)
	}
	if err != nil {
		return err
	}
	storedValue = common.CanonicalizeTextArtifactValue(artifact.ContentType, storedValue)
	var caption *string
	var metadata map[string]any
	if json.Unmarshal(storedValue, &metadata) == nil {
		if text := strings.TrimSpace(stringValue(metadata["caption"])); text != "" {
			caption = &text
		}
	}
	persisted := false
	err = common.TransactionWithSQLiteBusyRetry(ctx, sink.DB, func(tx *gorm.DB) error {
		persisted = false
		if controlled {
			locked, err := controlstore.LockSession(tx, attempt.SessionID)
			if err != nil {
				return err
			}
			if err := controlstore.ValidateExecution(tx, locked, attempt.AttemptID, attempt.ExecutionHandle); err != nil {
				return err
			}
			var existing orm.WorkflowSlotRevision
			err = tx.Where("producer_attempt_id = ? AND slot = ? AND artifact_seq = ?", attempt.AttemptID, artifact.Slot, artifact.Seq).First(&existing).Error
			if err == nil {
				var saved orm.WorkflowHumanArtifact
				if existing.HumanArtifactID == nil {
					return controlstore.Reject("COMMAND_CONFLICT", "artifact sequence is already used")
				}
				if err := tx.First(&saved, "id = ?", *existing.HumanArtifactID).Error; err != nil {
					return err
				}
				replayValue := storedValue
				if validatePPT {
					replayValue, err = preparePPTOutput(tx, attempt, artifact.Slot, storedValue, existing.ListIndex)
					if err != nil {
						return err
					}
				}
				if saved.ContentType != artifact.ContentType || !bytes.Equal(artifactIdentity(saved.Value, saved.ContentType), artifactIdentity(replayValue, artifact.ContentType)) {
					return controlstore.Reject("COMMAND_CONFLICT", "artifact sequence was already published with different content")
				}
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		exists, err := artifactRevisionExists(tx, attempt.AttemptID, artifact.Slot, artifact.Seq)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		session, err := artifactgraph.LockSession(tx, attempt.SessionID)
		if err != nil {
			return err
		}
		exists, err = artifactRevisionExists(tx, attempt.AttemptID, artifact.Slot, artifact.Seq)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		cardinality := strings.TrimSpace(attempt.OutputCardinality[artifact.Slot])
		if cardinality == "" {
			var loadErr error
			cardinality, loadErr = loadSlotCardinality(tx, session.WorkflowRevisionID, artifact.Slot)
			if loadErr != nil {
				return loadErr
			}
		}
		if cardinality != "list" {
			cardinality = "single"
		}
		listIndex, _, err := artifactListIndex(tx, attempt, artifact, cardinality)
		if err != nil {
			// A batch publisher may repeat an unchanged companion item. This
			// acknowledges exact retained content without allocating a revision,
			// widening the edit scope or replacing its original verification.
			if len(attempt.PartialSelector) > 0 && cardinality == "list" {
				unchanged, checkErr := retainedPublicationMatches(tx, attempt, artifact, storedValue)
				if checkErr != nil {
					return checkErr
				}
				if unchanged {
					return nil
				}
			}
			return err
		}
		preparedValue := storedValue
		if validatePPT {
			preparedValue, err = preparePPTOutput(tx, attempt, artifact.Slot, storedValue, listIndex)
			if err != nil {
				return err
			}
		}
		revision, err := nextArtifactRevision(tx, attempt.SessionID, artifact.Slot, cardinality, listIndex)
		if err != nil {
			return err
		}
		if !transactionalOutputs {
			selected := tx.Model(&orm.WorkflowSlotRevision{}).Where(
				"session_id = ? AND slot_id = ? AND selected = ?", attempt.SessionID, artifact.Slot, true,
			)
			if cardinality == "list" {
				selected = selected.Where("list_index = ?", *listIndex)
			}
			var replaced []orm.WorkflowSlotRevision
			if err := selected.Select("id").Find(&replaced).Error; err != nil {
				return err
			}
			replacedIDs := make([]string, 0, len(replaced))
			for _, revision := range replaced {
				replacedIDs = append(replacedIDs, revision.ID)
			}
			if err := artifactgraph.InvalidateConsumers(ctx, tx, attempt.SessionID, replacedIDs...); err != nil {
				return err
			}
			selected = tx.Model(&orm.WorkflowSlotRevision{}).Where(
				"session_id = ? AND slot_id = ? AND selected = ?", attempt.SessionID, artifact.Slot, true,
			)
			if cardinality == "list" {
				selected = selected.Where("list_index = ?", *listIndex)
			}
			if err := selected.Update("selected", false).Error; err != nil {
				return err
			}
		}
		seq := artifact.Seq
		if err := tx.Create(&orm.WorkflowHumanArtifact{ID: valueID, SessionID: attempt.SessionID,
			Slot: artifact.Slot, ContentType: artifact.ContentType, Value: preparedValue,
			Caption: caption, CreatedAt: now}).Error; err != nil {
			return err
		}
		row := orm.WorkflowSlotRevision{ID: uuid.NewString(), SessionID: attempt.SessionID, SlotID: artifact.Slot,
			Revision: revision, ListIndex: listIndex, Selected: !transactionalOutputs, ArtifactSeq: &seq, HumanArtifactID: &valueID,
			ChangeSource: "host", Slot: artifact.Slot, StepID: attempt.StepID, Attempt: attempt.AttemptNo,
			Validity: "effective", ProducerAttemptID: attempt.AttemptID, CreatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		// The model's selected=true default overrides a zero bool on Create.
		if transactionalOutputs {
			if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("id = ?", row.ID).
				Update("selected", false).Error; err != nil {
				return err
			}
		}
		// Keep list membership durable even when a package publisher supplies an
		// explicit list_index. appendArtifactListOrder is idempotent, so ordinary
		// replacements remain in place while first-time explicit indices become
		// visible to clients that derive sort_order from the durable slot order.
		if cardinality == "list" {
			if err := appendArtifactListOrder(tx, attempt.SessionID, artifact.Slot, *listIndex, now); err != nil {
				return err
			}
		}
		stateVersion := session.StateVersion + 1
		if err := tx.Model(session).Updates(map[string]any{"state_version": stateVersion, "updated_at": now}).Error; err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"artifact_id": row.ID, "attempt_id": attempt.AttemptID,
			"slot": artifact.Slot, "revision": revision, "list_index": listIndex, "state_version": stateVersion})
		if err := tx.Create(&orm.WorkflowEvent{SessionID: attempt.SessionID, OwnerUserID: session.CreateUserID,
			ContractVersion: "workflow.v1", EventType: "artifact.upsert", EntityID: row.ID,
			StateVersion: stateVersion, PayloadJSON: payload, CreatedAt: now}).Error; err != nil {
			return err
		}
		if err := taskcenter.EnsureExternalWorkflowConversation(ctx, tx, *session, now); err != nil {
			return err
		}
		persisted = true
		return nil
	})
	if (err != nil || !persisted) && cleanupDirectory != "" {
		_ = os.RemoveAll(cleanupDirectory)
	}
	return err
}

func retainedPublicationMatches(tx *gorm.DB, attempt AttemptContext, artifact Artifact, value json.RawMessage) (bool, error) {
	var metadata map[string]any
	if json.Unmarshal(value, &metadata) != nil {
		return false, nil
	}
	index := metadataListIndex(metadata)
	if index == nil {
		return false, nil
	}
	var current orm.WorkflowSlotRevision
	err := tx.Where("session_id=? AND slot_id=? AND list_index=? AND producer_attempt_id=? AND selected=? AND validity=? AND change_source=?", attempt.SessionID, artifact.Slot, *index, attempt.AttemptID, true, "effective", "reuse").First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if current.HumanArtifactID == nil {
		return false, nil
	}
	var saved orm.WorkflowHumanArtifact
	if err := tx.First(&saved, "id=?", *current.HumanArtifactID).Error; err != nil {
		return false, err
	}
	return saved.ContentType == artifact.ContentType && bytes.Equal(artifactIdentity(saved.Value, saved.ContentType), artifactIdentity(value, artifact.ContentType)), nil
}

func artifactListIndex(tx *gorm.DB, attempt AttemptContext, artifact Artifact, cardinality string) (*int, bool, error) {
	if cardinality != "list" {
		if len(attempt.PartialSelector) > 0 {
			return nil, false, fmt.Errorf("single output outside partial replacement scope: %s", artifact.Slot)
		}
		return nil, false, nil
	}
	if len(attempt.PartialSelector) > 0 {
		selected := attempt.PartialSelector[artifact.Slot]
		var metadata map[string]any
		if json.Unmarshal(artifact.Value, &metadata) == nil {
			if index := metadataListIndex(metadata); index != nil {
				for _, allowed := range selected {
					if allowed == *index {
						return index, false, nil
					}
				}
				return nil, false, fmt.Errorf("artifact outside partial replacement scope: %s[%d]", artifact.Slot, *index)
			}
		}
		position := artifact.Seq - 1
		if position < 0 || position >= len(selected) {
			return nil, false, gorm.ErrInvalidData
		}
		index := selected[position]
		return &index, false, nil
	}
	var metadata map[string]any
	if json.Unmarshal(artifact.Value, &metadata) == nil {
		if index := metadataListIndex(metadata); index != nil {
			return index, false, nil
		}
	}
	var maxIndex int
	if err := tx.Model(&orm.WorkflowSlotRevision{}).Select("COALESCE(MAX(list_index), -1)").
		Where("session_id = ? AND slot_id = ?", attempt.SessionID, artifact.Slot).Scan(&maxIndex).Error; err != nil {
		return nil, false, err
	}
	index := maxIndex + 1
	return &index, true, nil
}

func nextArtifactRevision(tx *gorm.DB, sessionID, slot, cardinality string, listIndex *int) (int, error) {
	query := tx.Model(&orm.WorkflowSlotRevision{}).Select("COALESCE(MAX(revision), 0)").
		Where("session_id = ? AND slot_id = ?", sessionID, slot)
	if cardinality == "list" {
		query = query.Where("list_index = ?", *listIndex)
	} else {
		query = query.Where("list_index IS NULL")
	}
	var revision int
	if err := query.Scan(&revision).Error; err != nil {
		return 0, err
	}
	return revision + 1, nil
}

func appendArtifactListOrder(tx *gorm.DB, sessionID, slot string, listIndex int, now time.Time) error {
	var order orm.WorkflowSlotOrder
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("session_id = ? AND slot_id = ?", sessionID, slot).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		encoded, _ := json.Marshal([]int{listIndex})
		return tx.Create(&orm.WorkflowSlotOrder{SessionID: sessionID, SlotID: slot,
			OrderList: encoded, UpdatedAt: now}).Error
	}
	if err != nil {
		return err
	}
	var current []int
	if err := json.Unmarshal(order.OrderList, &current); err != nil {
		return err
	}
	for _, index := range current {
		if index == listIndex {
			return nil
		}
	}
	encoded, _ := json.Marshal(append(current, listIndex))
	return tx.Model(&orm.WorkflowSlotOrder{}).Where("session_id = ? AND slot_id = ?", sessionID, slot).
		Updates(map[string]any{"order_list": encoded, "order_version": order.OrderVersion + 1, "updated_at": now}).Error
}

type workflowSlotManifest struct {
	Slots []struct {
		ID          string `yaml:"id"`
		Cardinality string `yaml:"cardinality"`
	} `yaml:"slots"`
}

// loadSlotCardinality keeps compatibility with attempt payloads produced before
// OutputCardinality was embedded in the neutral executor contract.
func loadSlotCardinality(tx *gorm.DB, revisionID, slot string) (string, error) {
	if strings.TrimSpace(revisionID) == "" {
		return "single", nil
	}
	var blob orm.WorkflowBlob
	err := tx.Table("plugin_blobs b").
		Select("b.*").
		Joins("JOIN plugin_revision_entries e ON e.blob_hash = b.hash").
		Where("e.revision_id = ? AND e.path = ?", revisionID, "workflow.yaml").
		First(&blob).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Older hosted attempts can reference revisions whose compiled graph was
		// persisted without the source manifest. They predate OutputCardinality,
		// so retain the historical single-value default when no manifest exists.
		return "single", nil
	}
	if err != nil {
		return "", fmt.Errorf("load workflow slot manifest: %w", err)
	}
	var manifest workflowSlotManifest
	if err := yaml.Unmarshal(blob.Content, &manifest); err != nil {
		return "", fmt.Errorf("parse workflow slot manifest: %w", err)
	}
	for _, item := range manifest.Slots {
		if item.ID == slot {
			if strings.EqualFold(strings.TrimSpace(item.Cardinality), "list") {
				return "list", nil
			}
			return "single", nil
		}
	}
	return "", fmt.Errorf("artifact slot %q is not declared in workflow revision %s", slot, revisionID)
}

func metadataListIndex(metadata map[string]any) *int {
	if metadata == nil {
		return nil
	}
	raw, ok := metadata["list_index"]
	if !ok {
		return nil
	}
	var value int
	switch typed := raw.(type) {
	case float64:
		value = int(typed)
		if float64(value) != typed {
			return nil
		}
	case int:
		value = typed
	default:
		return nil
	}
	if value < 0 {
		return nil
	}
	return &value
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

// ValidateRequiredOutputs keeps completion policy shared by managed, remote,
// and externally hosted execution paths.
func ValidateRequiredOutputs(ctx context.Context, db *gorm.DB, attempt AttemptContext) error {
	validatePPT := attempt.Metadata["executor_host"] == "external-agent" && UsesPPTImageContract(attempt)
	if len(attempt.RequiredOutputs) == 0 && !validatePPT {
		return nil
	}
	var rows []orm.WorkflowSlotRevision
	if err := db.WithContext(ctx).Where(
		"producer_attempt_id = ? AND validity = 'effective'", attempt.AttemptID,
	).Find(&rows).Error; err != nil {
		return err
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		seen[row.SlotID] = true
	}
	for _, slot := range attempt.RequiredOutputs {
		if !seen[slot] {
			return errors.New("required output missing: " + slot)
		}
	}
	if validatePPT {
		return validatePPTCompletion(db.WithContext(ctx), attempt, rows)
	}
	if UsesPaperAgentContract(attempt) {
		return validatePaperCompletion(ctx, db, attempt, rows)
	}
	return nil
}
