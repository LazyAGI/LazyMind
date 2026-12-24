package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

// Exact, revision-addressed edits are deliberately narrower than generation.
// They cannot replace a file, change an output contract, or synthesize tool receipts.
type adaptiveTextEdit struct {
	ArtifactID string `json:"artifactId"`
	OldText    string `json:"oldText"`
	NewText    string `json:"newText"`
}
type adaptiveRetainedArtifact struct {
	ArtifactID string `json:"artifactId"`
	Reason     string `json:"reason"`
}

func isAdaptiveArtifactRepair(v orm.WorkflowConversationVersion) bool {
	var ops []adaptiveOperation
	return json.Unmarshal([]byte(v.ChangesJSON), &ops) == nil && len(ops) == 1 && (ops[0].Kind == "repair_artifacts" || ops[0].Kind == "repair_inputs")
}

func adaptiveRepairText(raw json.RawMessage) (string, map[string]json.RawMessage, error) {
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "", nil, fmt.Errorf("local repair requires an inline text artifact")
	}
	// A file carrier or a provider document must use its declared editor and
	// publication checks, not a text replacement that would leave stale bytes.
	for _, key := range []string{"path", "url", "file_path", "storage", "provider", "document_id"} {
		if _, ok := value[key]; ok {
			return "", nil, fmt.Errorf("artifact carrier requires its declared editor")
		}
	}
	var text string
	if json.Unmarshal(value["text"], &text) != nil {
		return "", nil, fmt.Errorf("local repair requires a text field")
	}
	return text, value, nil
}

func adaptiveRepairScope(graph *graphengine.CompiledStateGraph, root string) map[string]bool {
	scope := map[string]bool{root: true}
	for changed := true; changed; {
		changed = false
		for id, node := range graph.Nodes {
			if scope[id] {
				continue
			}
			materials := graphengine.Materials(node.Input)
			for _, input := range node.OptionalInputs {
				materials = append(materials, input.Material)
			}
			for _, material := range materials {
				if scope[graph.MaterialProducers[material].StepID] {
					scope[id] = true
					changed = true
					break
				}
			}
		}
	}
	return scope
}

func commitAdaptiveArtifactRepair(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, parent orm.WorkflowConversationVersion, p adaptiveProposal) error {
	op := p.Operations[0]
	forward := op.Kind == "repair_inputs"
	if p.Feedback == nil || p.Experiment == nil {
		return fmt.Errorf("artifact repair requires grounded feedback and independent comparison")
	}
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return err
	}
	if _, ok := graph.Nodes[op.StepID]; !ok {
		return fmt.Errorf("unknown artifact repair step")
	}
	rows, err := LoadSelectedSlots(ctx, tx, s.ID)
	if err != nil {
		return err
	}
	if forward {
		rows, err = adaptiveInputView(tx, s, rows)
		if err != nil {
			return err
		}
	}
	scope := adaptiveRepairScope(graph, op.StepID)
	// Runtime reads can add dependencies beyond the declared input expression.
	// Include those successful consumers in the same atomic consistency bundle.
	var bindings []orm.WorkflowAttemptInputBinding
	if err := tx.Where("session_id=?", s.ID).Find(&bindings).Error; err != nil {
		return err
	}
	var attempts []orm.WorkflowSessionStep
	if err := tx.Where("session_id=? AND validity='effective'", s.ID).Find(&attempts).Error; err != nil {
		return err
	}
	attemptSteps := map[string]string{}
	for _, a := range attempts {
		attemptSteps[a.ID] = a.StepID
	}
	for changed := true; changed; {
		changed = false
		for _, binding := range bindings {
			consumer := attemptSteps[binding.AttemptID]
			if consumer == "" || scope[consumer] {
				continue
			}
			for _, row := range rows {
				if row.ID == binding.MaterialRevisionID && scope[row.StepID] {
					for step := range adaptiveRepairScope(graph, consumer) {
						scope[step] = true
					}
					changed = true
					break
				}
			}
		}
	}
	byID := map[string]orm.WorkflowSlotRevision{}
	for _, row := range rows {
		if (scope[row.StepID] || forward) && row.Validity == "effective" {
			byID[row.ID] = row
		}
	}
	if forward {
		snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
		if err != nil {
			return err
		}
		if err := validateAdaptiveInputRepair(graph, graphengine.Project(graph, snapshot), attempts, byID, op); err != nil {
			return err
		}
	}
	edits := map[string][]adaptiveTextEdit{}
	for _, edit := range op.Edits {
		if _, ok := byID[edit.ArtifactID]; !ok {
			return fmt.Errorf("repair references a stale or unrelated artifact")
		}
		if strings.TrimSpace(edit.OldText) == "" || edit.OldText == edit.NewText || len(edit.OldText) > 4096 || len(edit.NewText) > 4096 {
			return fmt.Errorf("repair needs a bounded nonempty exact change")
		}
		edits[edit.ArtifactID] = append(edits[edit.ArtifactID], edit)
	}
	retained := map[string]bool{}
	for _, item := range op.RetainedArtifacts {
		if _, ok := byID[item.ArtifactID]; !ok || retained[item.ArtifactID] || len(edits[item.ArtifactID]) > 0 || strings.TrimSpace(item.Reason) == "" || len(item.Reason) > 2000 {
			return fmt.Errorf("invalid retained artifact decision")
		}
		retained[item.ArtifactID] = true
	}
	nextValues := map[string]json.RawMessage{}
	rootChanged := false
	for id, row := range byID {
		if forward && len(edits[id]) == 0 {
			continue
		}
		if len(edits[id]) == 0 && !retained[id] {
			return fmt.Errorf("repair must cover every existing dependent artifact: %s", id)
		}
		// Completed validators/publication gates are never reclassified as ordinary
		// editable text. Their declared execution path must verify changed inputs.
		for _, check := range graph.Runtime.PostStepChecks {
			if !forward && check.StepID == row.StepID {
				return fmt.Errorf("dependent validation requires the declared repair/publisher path: %s", row.StepID)
			}
		}
		if !forward && graph.Runtime.Publication != nil && graph.Runtime.Publication.Step == row.StepID {
			return fmt.Errorf("published delivery requires its declared editor")
		}
		if len(edits[id]) == 0 {
			continue
		}
		if graph.MaterialTypes[row.SlotID] != "text" {
			return fmt.Errorf("local repair only supports declared text artifacts")
		}
		for _, owned := range graph.Runtime.PublisherOwnedSlots {
			if !forward && owned == row.SlotID {
				return fmt.Errorf("publisher-owned artifact requires its declared editor: %s", row.SlotID)
			}
		}
		raw, err := LoadSlotRevisionValue(ctx, tx, row)
		if err != nil {
			return err
		}
		text, value, err := adaptiveRepairText(raw)
		if err != nil {
			return err
		}
		original := text
		for _, edit := range edits[id] {
			if strings.Count(text, edit.OldText) != 1 {
				return fmt.Errorf("repair excerpt is missing or ambiguous; inspect the current artifact")
			}
			text = strings.Replace(text, edit.OldText, edit.NewText, 1)
		}
		if text == original {
			return fmt.Errorf("repair must make an observable text change")
		}
		value["text"], _ = json.Marshal(text)
		nextValues[id], err = json.Marshal(value)
		if err != nil {
			return err
		}
		rootChanged = rootChanged || row.StepID == op.StepID
	}
	if !rootChanged {
		return fmt.Errorf("repair must change an artifact of its grounded target step")
	}
	// Every affected producer must be a successful, quiescent execution. The
	// immutable original attempts are retained; editing is not another execution.
	for _, a := range attempts {
		if !forward && scope[a.StepID] && a.Status != "succeeded" {
			return fmt.Errorf("artifact repair requires successful dependent attempts")
		}
	}
	trial, err := captureAdaptiveTrial(tx, s, p)
	if err != nil {
		return err
	}
	label, err := adaptiveLatestLabel(tx, s, parent.BaseResourceID)
	if err != nil {
		return err
	}
	var newest orm.WorkflowConversationVersion
	if err := tx.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	changes, _ := json.Marshal(p.Operations)
	v := orm.WorkflowConversationVersion{ID: uuid.NewString(), SessionID: s.ID, Ordinal: newest.Ordinal + 1, DisplayVersion: nextAdaptiveLabel(label), BaseResourceID: parent.BaseResourceID, RevisionID: s.WorkflowRevisionID, FilesJSON: parent.FilesJSON, Summary: op.Description, ChangesJSON: string(changes), Selection: "trial", Outcome: "pending", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
	replacements := map[string]string{}
	// Iteration follows selected slot order, not Go map order.
	for _, row := range rows {
		value, ok := nextValues[row.ID]
		if !ok {
			continue
		}
		if forward {
			revised := row
			revised.ID, revised.ChangeSource = uuid.NewString(), "adaptive_input"
			revised.Selected, revised.HumanArtifactID, revised.ArtifactSeq = false, nil, nil
			revised.ContentSnapshot, revised.CreatedAt = value, now
			revised.RestoredFromRevision = &row.Revision
			if err := tx.Model(&orm.WorkflowSlotRevision{}).Select("COALESCE(MAX(revision),0)+1").Where("session_id=? AND slot_id=?", s.ID, row.SlotID).Scan(&revised.Revision).Error; err != nil {
				return err
			}
			if err := tx.Create(&revised).Error; err != nil {
				return err
			}
			// The ORM's schema default for ordinary revisions is selected=true.
			// Detached input revisions must never become the visible source output.
			if err := tx.Model(&revised).Update("selected", false).Error; err != nil {
				return err
			}
			consumers := []string{}
			for _, step := range op.Consumers {
				if adaptiveNodeReads(graph, step, row.SlotID) {
					consumers = append(consumers, step)
				}
			}
			trial.InputRepairs = append(trial.InputRepairs, adaptiveInputRevision{SourceID: row.ID, RevisionID: revised.ID, Consumers: consumers})
			continue
		}
		cardinality := "single"
		if row.ListIndex != nil {
			cardinality = "list"
		}
		var draft *int64
		if row.HumanArtifactID != nil {
			var human orm.WorkflowHumanArtifact
			if err := tx.First(&human, "id=?", *row.HumanArtifactID).Error; err != nil {
				return err
			}
			draft = &human.DraftVersion
		}
		revised, err := writeSlotRevisionWithHumanArtifact(ctx, tx, s.ID, row.SlotID, row.Slot, row.StepID, row.Attempt, cardinality, row.ListIndex, "text", value, nil, "adaptive_repair", &row.Revision, draft, false, nil, slotWriteOptions{verifiedAdaptiveRepair: true})
		if err != nil {
			return err
		}
		replacements[row.ID] = revised.ID
	}
	// Preserve original invocation bindings. Additional dependency edges ensure
	// later edits invalidate consumers of the newly synchronized revisions too.
	for _, binding := range bindings {
		replacement, ok := replacements[binding.MaterialRevisionID]
		if !ok {
			continue
		}
		binding.ID = uuid.NewString()
		binding.MaterialRevisionID = replacement
		binding.SourceType = "adaptive_reuse"
		binding.SourceID = v.ID
		binding.CreatedAt = now
		if err := tx.Create(&binding).Error; err != nil {
			return err
		}
	}
	trial.Targets = []string{op.StepID}
	// Compare the edited material at this boundary. Future consumers read only
	// the independently adopted revision; they are not speculative executions
	// to roll back with this zero-execution repair.
	raw, err := json.Marshal(trial)
	if err != nil {
		return err
	}
	v.TrialJSON = string(raw)
	if err := tx.Create(&v).Error; err != nil {
		return err
	}
	// Slot edits advance the session clock; never reset it to the caller's old clock.
	if err := tx.First(&s, "id=?", s.ID).Error; err != nil {
		return err
	}
	if err := tx.Model(&s).Updates(map[string]any{"adaptive_version_id": v.ID, "adaptive_error": "", "state_version": s.StateVersion + 1, "updated_at": now}).Error; err != nil {
		return err
	}
	return appendSessionStateEvent(tx, s, "workflow.patch", json.RawMessage(`{}`))
}
