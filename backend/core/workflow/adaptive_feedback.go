package workflow

import (
	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
	"mime"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"
)

type adaptiveRequirement struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`   // constraint, preference, reference, inference
	Source  string `json:"source"` // intent or a fixed criterion ID
	Quote   string `json:"quote"`
	Meaning string `json:"meaning"`
}
type adaptiveGap struct {
	ID                  string   `json:"id"`
	RequirementID       string   `json:"requirementId"`
	StepID              string   `json:"stepId"`
	ArtifactIDs         []string `json:"artifactIds"`
	Evidence            string   `json:"evidence"`
	ExpectedImprovement string   `json:"expectedImprovement"`
}
type adaptiveFeedback struct {
	Wait         *adaptiveEvaluationWait `json:"wait,omitempty"`
	Planning     *adaptivePlanningRecord `json:"planning,omitempty"`
	Requirements []adaptiveRequirement   `json:"requirements"`
	Gaps         []adaptiveGap           `json:"gaps"`
}
type adaptiveComparison struct {
	Preferred               string          `json:"preferred"` // a, b, tie, uncertain; never "new"
	Reason                  string          `json:"reason"`
	A                       adaptiveVerdict `json:"a"`
	B                       adaptiveVerdict `json:"b"`
	ImprovedGapIDs          []string        `json:"improvedGapIds"`
	RegressedRequirementIDs []string        `json:"regressedRequirementIds"`
}
type adaptiveComparisonInput struct {
	ExecutionA   *adaptiveExecutionEvidence `json:"executionA,omitempty"`
	ExecutionB   *adaptiveExecutionEvidence `json:"executionB,omitempty"`
	Requirements []adaptiveRequirement      `json:"requirements"`
	Gaps         []adaptiveGap              `json:"gaps"`
	A            json.RawMessage            `json:"a"`
	B            json.RawMessage            `json:"b"`
}

// Quotes and artifact references are checked against trusted, frozen inputs.
// An interpretation remains a model judgment; it cannot change fixed acceptance.
func validateAdaptiveFeedback(request adaptiveEvaluation, proposal adaptiveProposal) error {
	if err := validateAdaptiveExperiment(request, proposal); err != nil {
		return err
	}
	f := proposal.Feedback
	if f == nil || len(f.Requirements) == 0 || len(f.Requirements) > 16 || len(f.Gaps) > 2 {
		return fmt.Errorf("feedback requires 1–16 grounded requirements and at most two gaps")
	}
	sources := map[string]string{"intent": sessionIntentText(request.Intent)}
	for _, criterion := range request.Criteria {
		sources[criterion.ID] = criterion.Requirement
	}
	requirements := map[string]adaptiveRequirement{}
	for _, r := range f.Requirements {
		if strings.HasPrefix(r.ID, "criterion:") {
			return fmt.Errorf("criterion requirement IDs are reserved for fixed runtime criteria")
		}
		if r.ID == "" || len(r.ID) > 64 || r.Quote == "" || len(r.Quote) > 2000 || strings.TrimSpace(r.Meaning) == "" || len(r.Meaning) > 2000 || !strings.Contains(sources[r.Source], r.Quote) {
			return fmt.Errorf("requirement %s lacks a verifiable source quote", r.ID)
		}
		if _, duplicate := requirements[r.ID]; duplicate {
			return fmt.Errorf("duplicate requirement %s", r.ID)
		}
		switch r.Kind {
		case "constraint", "preference", "reference", "inference":
		default:
			return fmt.Errorf("invalid requirement kind")
		}
		requirements[r.ID] = r
	}
	if len(request.Requirements) > 0 && !reflect.DeepEqual(request.Requirements, f.Requirements) {
		return fmt.Errorf("frozen demand basis cannot be rewritten by the optimizer")
	}
	// Fixed acceptance is independently frozen by Core. Initial model extraction
	// must not make an omitted acceptance clause ineligible for later repair.
	for _, criterion := range request.Criteria {
		id := "criterion:" + criterion.ID
		requirements[id] = adaptiveRequirement{ID: id, Kind: "constraint", Source: criterion.ID,
			Quote: criterion.Requirement, Meaning: criterion.Requirement}
	}
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(request.Artifacts), &artifacts); err != nil {
		return err
	}
	known := map[string]bool{}
	for _, a := range artifacts {
		known[a.ID] = true
	}
	gaps := map[string]adaptiveGap{}
	for _, g := range f.Gaps {
		r, exists := requirements[g.RequirementID]
		if !exists || r.Kind == "inference" || g.ID == "" || g.StepID == "" || strings.TrimSpace(g.Evidence) == "" || strings.TrimSpace(g.ExpectedImprovement) == "" {
			return fmt.Errorf("gap must identify an explicit demand, affected step and concrete evidence")
		}
		if _, duplicate := gaps[g.ID]; duplicate {
			return fmt.Errorf("duplicate gap")
		}
		for _, id := range g.ArtifactIDs {
			if !known[id] {
				return fmt.Errorf("gap references unknown artifact %s", id)
			}
		}
		gaps[g.ID] = g
	}
	used := map[string]bool{}
	for _, op := range proposal.Operations {
		g, exists := gaps[op.GapID]
		if !exists || (g.StepID != op.StepID && g.StepID != op.After && g.StepID != op.Before && !adaptiveRepairsUpstreamInput(request, op, g.StepID)) {
			return fmt.Errorf("every amendment must address a grounded gap at the affected step")
		}
		used[op.GapID] = true
	}
	if len(used) > 1 {
		return fmt.Errorf("one trial must address one gap; related operations may be grouped")
	}
	return nil
}

// Keep symptom location separate from repair location. Only declared material
// dependencies authorize an upstream repair; unrelated and downstream nodes do
// not become editable merely because the model names an existing gap.
func adaptiveRepairsUpstreamInput(request adaptiveEvaluation, op adaptiveOperation, symptom string) bool {
	target := op.StepID
	if op.Kind == "insert_step" {
		options, err := adaptiveInsertionOptions(map[string]string{"scenario/state.yml": request.StateYAML})
		if err != nil {
			return false
		}
		eligible := false
		for _, option := range options {
			eligible = eligible || (option.After == op.After && option.Before == op.Before)
		}
		if !eligible {
			return false
		}
		// The report becomes an input of Before. That consumer must in turn
		// supply a declared input of the observed defect, directly or transitively.
		target = op.Before
	} else if op.Kind != "update_step" && op.Kind != "rerun_step" && op.Kind != "replace_step" && op.Kind != "repair_artifacts" && op.Kind != "repair_inputs" {
		return false
	}
	compiled := graphengine.Compile(request.WorkflowYAML, request.StateYAML, "", graphengine.ProfileRuntimeLoad)
	if !compiled.Valid || compiled.Graph == nil {
		return false
	}
	graph := compiled.Graph
	if _, exists := graph.Nodes[target]; !exists {
		return false
	}
	visited := map[string]bool{}
	var dependsOn func(string) bool
	dependsOn = func(id string) bool {
		if visited[id] {
			return false
		}
		visited[id] = true
		node, exists := graph.Nodes[id]
		if !exists {
			return false
		}
		inputs := graphengine.Materials(node.Input)
		for _, input := range node.OptionalInputs {
			inputs = append(inputs, input.Material)
		}
		for _, material := range inputs {
			producer := graph.MaterialProducers[material]
			if producer.Kind == "step" && (producer.StepID == target || dependsOn(producer.StepID)) {
				return true
			}
		}
		return false
	}
	return dependsOn(symptom)
}

// Ignore labels and generated gap IDs when recognizing a previously failed plan.
func adaptivePlanKey(ops []adaptiveOperation) string {
	type action struct {
		Kind, Step, After, Before, Instruction string
		Outputs                                []adaptiveInsertedOutput
		Acceptance                             []string
		Edits                                  []adaptiveTextEdit
		Consumers                              []string
		Retained                               []adaptiveRetainedArtifact
	}
	actions := make([]action, 0, len(ops))
	for _, op := range ops {
		instruction := strings.Join(strings.Fields(op.Instruction), " ")
		if op.Kind == "repair_artifacts" || op.Kind == "repair_inputs" {
			instruction = "" // The exact edit, not its description, defines this experiment.
		}
		actions = append(actions, action{op.Kind, op.StepID, op.After, op.Before, instruction, op.Outputs, op.AcceptanceCriteria, op.Edits, op.Consumers, op.RetainedArtifacts})
	}
	raw, _ := json.Marshal(actions)
	return string(raw)
}
func repeatsRejectedAdaptivePlan(versions []orm.WorkflowConversationVersion, p adaptiveProposal) (bool, error) {
	key := adaptivePlanKey(p.Operations)
	for _, v := range versions {
		if v.Selection != "rejected" && v.Selection != "unverified" {
			continue
		}
		var ops []adaptiveOperation
		if err := json.Unmarshal([]byte(v.ChangesJSON), &ops); err != nil {
			return false, err
		}
		if key == adaptivePlanKey(ops) {
			return true, nil
		}
	}
	return false, nil
}

type adaptiveReference struct {
	ContentBase64 []byte `json:"contentBase64,omitempty"`
	MaterialID    string `json:"materialId"`
	Name          string `json:"name"`
	MimeType      string `json:"mimeType"`
	Content       string `json:"content,omitempty"`
	Available     bool   `json:"available"`
	Truncated     bool   `json:"truncated"`
}

// Use pinned input resources as common evidence for both planner and judge.
// Pinned image bytes are passed to the visual evaluator. Other binary inputs
// remain explicitly unavailable instead of treating filenames as content.
func adaptiveReferences(tx *gorm.DB, s orm.WorkflowSession) ([]adaptiveReference, error) {
	var bindings []orm.WorkflowInputBinding
	if err := tx.Where("workflow_session_id=? AND validity='effective'", s.ID).Order("material_id,id").Find(&bindings).Error; err != nil {
		return nil, err
	}
	refs := make([]adaptiveReference, 0, len(bindings))
	remaining := 64 << 10
	remainingImages := 32 << 20
	for _, binding := range bindings {
		ref := adaptiveReference{MaterialID: binding.MaterialID}
		if binding.ResourceType != "input_resource" {
			refs = append(refs, ref)
			continue
		}
		var resource orm.WorkflowInputResource
		if err := tx.Where("id=? AND owner_user_id=? AND revision=? AND content_hash=?", binding.ResourceID, s.CreateUserID, binding.ResourceRevision, binding.ContentHash).First(&resource).Error; err != nil {
			return nil, err
		}
		ref.Name, ref.MimeType = resource.Name, adaptiveReferenceMIME(resource.MimeType, resource.Content)
		textual := strings.HasPrefix(ref.MimeType, "text/") || ref.MimeType == "application/json"
		if textual && utf8.Valid(resource.Content) {
			content := resource.Content
			limit := min(remaining, 32<<10)
			if len(content) > limit {
				ref.Truncated = true
				content = content[:limit]
				for len(content) > 0 && !utf8.Valid(content) {
					content = content[:len(content)-1]
				}
			}
			ref.Content = string(content)
			ref.Available = len(content) > 0
			remaining -= len(content)
		}
		if (ref.MimeType == "image/png" || ref.MimeType == "image/jpeg" || ref.MimeType == "image/webp") && len(resource.Content) <= adaptiveContentMaxBytes && len(resource.Content) <= remainingImages {
			ref.ContentBase64 = append([]byte(nil), resource.Content...)
			ref.Available = len(resource.Content) > 0
			remainingImages -= len(resource.Content)
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// Generic upload metadata does not make UTF-8 text unreadable. Inspect the
// pinned bytes, never the filename or a mutable host path, and keep known
// binary formats unavailable to the text evaluator.
func adaptiveReferenceMIME(declared string, content []byte) string {
	mediaType, _, err := mime.ParseMediaType(declared)
	if err != nil {
		return declared
	}
	if mediaType == "application/octet-stream" {
		detected, _, _ := mime.ParseMediaType(http.DetectContentType(content))
		if strings.HasPrefix(detected, "text/") && utf8.Valid(content) {
			return detected
		}
	}
	return mediaType
}
