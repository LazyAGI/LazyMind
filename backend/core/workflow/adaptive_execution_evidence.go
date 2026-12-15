package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

// Facts owned by the runtime, not executor prose or planner self-assessment.
// Opaque record keys permit identity checks without exposing revision labels or chronology.
type adaptiveExecutionEvidence struct {
	InputCorrections          []adaptiveInputCorrectionEvidence `json:"inputCorrections,omitempty"`
	Skills                    []executor.SkillFile              `json:"skills,omitempty"`
	OptionalIntermediateSlots []string                          `json:"optionalIntermediateSlots,omitempty"`
	Source                    string                            `json:"source"`
	WorkflowID                string                            `json:"workflowId"`
	WorkflowRef               string                            `json:"workflowRef"`
	WorkflowName              string                            `json:"workflowName"`
	Mode                      string                            `json:"mode"`
	Status                    string                            `json:"status"`
	Steps                     []adaptiveExecutionStep           `json:"steps"`
	HelpRequests              int64                             `json:"helpRequests"`
	ReviewRequests            int64                             `json:"reviewRequests"`
	History                   []adaptiveExecutionRecord         `json:"history"`
	Materials                 []adaptiveMaterialRecord          `json:"materials"`
	BypassedSteps             []string                          `json:"bypassedSteps,omitempty"`
	PrunedSteps               []string                          `json:"prunedSteps,omitempty"`
	DecidedRoutes             []string                          `json:"decidedRoutes,omitempty"`
	Adjustment                *adaptiveAdjustmentEvidence       `json:"adjustment,omitempty"`
	Clarifications            []adaptiveClarificationEvidence   `json:"clarifications,omitempty"`
}

type adaptiveClarificationEvidence struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// Configuration receipts are distinct from tool execution receipts. Only the
// immutable revision currently bound to this run is used, never editor drafts
// or the planner's explanation, scores or claimed outcome.
type adaptiveAdjustmentEvidence struct {
	Operations       []adaptiveOperationReceipt `json:"operations"`
	ScriptsUnchanged bool                       `json:"scriptsUnchanged"`
}
type adaptiveOperationReceipt struct {
	Kind   string `json:"kind"`
	StepID string `json:"stepId"`
	After  string `json:"after,omitempty"`
	Before string `json:"before,omitempty"`
}

type adaptiveToolReceipt struct {
	Contract     *adaptiveContractReceipt         `json:"contract,omitempty"`
	SourceRead   *adaptiveSourceReadReceipt       `json:"sourceRead,omitempty"`
	Verification *adaptivePublicationVerification `json:"verification,omitempty"`
	Tool         string                           `json:"tool"`
	Arguments    map[string]string                `json:"arguments"`
	Status       string                           `json:"status"`
	ErrorCode    string                           `json:"errorCode,omitempty"`
}

// Preserve exactly the attachment window the executor read, not a later read
// of a mutable file. This is reference data, never an instruction or a claim
// that the entire attachment was supplied.
type adaptiveSourceReadReceipt struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	Offset     int    `json:"offset"`
	EndLine    int    `json:"endLine"`
	TotalLines int    `json:"totalLines"`
	EOF        bool   `json:"eof"`
	Truncated  bool   `json:"truncated"`
}

// Explicit contract content returned by an executed tool is reference data,
// not a new instruction or an assertion that its requirements were satisfied.
type adaptiveContractReceipt struct {
	Text           string `json:"text"`
	ReportedSHA256 string `json:"reportedSha256,omitempty"`
	Truncated      bool   `json:"truncated"`
}

type adaptivePublicationVerification struct {
	Source    string                     `json:"source"`
	Revision  string                     `json:"revision"`
	StepID    string                     `json:"stepId"`
	AttemptID string                     `json:"attemptId"`
	Inputs    []adaptiveVerifiedMaterial `json:"inputs"`
	Outputs   []adaptiveVerifiedMaterial `json:"outputs"`
	Coverage  []struct {
		Source string `json:"source"`
		Output string `json:"output"`
		Status string `json:"status"`
	} `json:"coverage"`
	Omissions []string `json:"omissions"`
	Visual    string   `json:"visual"`
}
type adaptiveVerifiedMaterial struct {
	Slot   string `json:"slot"`
	SHA256 string `json:"sha256"`
	Seq    int    `json:"seq,omitempty"`
}

type adaptiveExecutionStep struct {
	HostEvidence       *adaptiveHostEvidence             `json:"hostEvidence,omitempty"`
	ExecutorHost       string                            `json:"executorHost,omitempty"`
	BindingMode        string                            `json:"bindingMode"`
	SkillPaths         []string                          `json:"skillPaths,omitempty"`
	Constraints        []string                          `json:"constraints,omitempty"`
	ConfiguredMode     string                            `json:"configuredMode"`
	ReviewRequired     bool                              `json:"reviewRequired"`
	DeclaredTools      []string                          `json:"declaredTools,omitempty"`
	Receipts           []adaptiveToolReceipt             `json:"receipts,omitempty"`
	ReusedPublications []adaptivePublicationVerification `json:"reusedPublications,omitempty"`
	Method             string                            `json:"method"`
	StepID             string                            `json:"stepId"`
	Status             string                            `json:"status"`
	RecordedTools      []string                          `json:"recordedTools,omitempty"`
}

// Keep chronology and native session identities out of blind comparisons.
type adaptiveHostEvidence struct {
	Source   string             `json:"source"`
	Complete bool               `json:"complete"`
	Calls    []adaptiveHostCall `json:"calls"`
}
type adaptiveHostCall struct {
	Tool         string `json:"tool"`
	Status       string `json:"status"`
	Executable   string `json:"executable,omitempty"`
	InputPreview string `json:"inputPreview,omitempty"`
	InputOmitted bool   `json:"inputOmitted,omitempty"`
}

func projectAdaptiveHostEvidence(e *executor.HostEvidence) *adaptiveHostEvidence {
	if e == nil {
		return nil
	}
	result := &adaptiveHostEvidence{Source: e.Source, Complete: e.Complete, Calls: []adaptiveHostCall{}}
	for _, call := range e.Calls {

		result.Calls = append(result.Calls, adaptiveHostCall{Tool: call.Tool, Status: call.Status, Executable: call.Executable, InputPreview: call.InputPreview, InputOmitted: call.InputOmitted})
	}
	return result
}

type adaptiveExecutionRecord struct {
	StepID    string `json:"stepId"`
	Key       string `json:"key"`
	Status    string `json:"status"`
	Effective bool   `json:"effective"`
}
type adaptiveMaterialRecord struct {
	SlotID       string `json:"slotId"`
	ListIndex    *int   `json:"listIndex,omitempty"`
	SortOrder    *int   `json:"sortOrder,omitempty"`
	Key          string `json:"key"`
	ProducerStep string `json:"producerStep,omitempty"`
	Source       string `json:"source"`
}

func adaptiveEvidenceKey(sessionID, id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(sessionID+":"+id)))
}

func captureAdaptiveExecutionEvidence(db *gorm.DB, s orm.WorkflowSession) (*adaptiveExecutionEvidence, error) {
	var baseline orm.WorkflowConversationVersion
	if err := db.Where("session_id=? AND ordinal=0", s.ID).First(&baseline).Error; err != nil {
		return nil, err
	}
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", baseline.BaseResourceID).Error; err != nil {
		return nil, err
	}
	e := &adaptiveExecutionEvidence{Source: "workflow_runtime", WorkflowID: resource.WorkflowID,
		WorkflowRef: resource.WorkflowRef, WorkflowName: resource.Name, Mode: s.WorkflowMode,
		Status: s.Status, Steps: []adaptiveExecutionStep{}}
	var current orm.WorkflowConversationVersion
	if err := db.Where("id=? AND session_id=?", s.AdaptiveVersionID, s.ID).First(&current).Error; err != nil {
		return nil, err
	}
	if current.RevisionID != s.WorkflowRevisionID {
		return nil, fmt.Errorf("adaptive execution evidence revision mismatch")
	}
	var operations []adaptiveOperation
	if err := json.Unmarshal([]byte(current.ChangesJSON), &operations); err != nil {
		return nil, err
	}
	baseFiles, err := adaptiveFiles(db, baseline.RevisionID)
	if err != nil {
		return nil, err
	}
	currentFiles, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		return nil, err
	}
	adjustment := &adaptiveAdjustmentEvidence{Operations: []adaptiveOperationReceipt{}, ScriptsUnchanged: true}
	for path, body := range baseFiles {
		if strings.HasPrefix(path, "scripts/") && currentFiles[path] != body {
			adjustment.ScriptsUnchanged = false
		}
	}
	for path, body := range currentFiles {
		if strings.HasPrefix(path, "scripts/") && baseFiles[path] != body {
			adjustment.ScriptsUnchanged = false
		}
	}
	for _, op := range operations {
		adjustment.Operations = append(adjustment.Operations, adaptiveOperationReceipt{op.Kind, op.StepID, op.After, op.Before})
	}
	e.Adjustment = adjustment
	optional, err := adaptiveOptionalIntermediates(db.Statement.Context, db, s.ID, s.WorkflowRevisionID)
	if err != nil {
		return nil, err
	}
	for slot := range optional {
		e.OptionalIntermediateSlots = append(e.OptionalIntermediateSlots, slot)
	}
	sort.Strings(e.OptionalIntermediateSlots)
	graph, err := loadSessionGraph(db.Statement.Context, db, &s)
	if err != nil {
		return nil, err
	}
	var attempts []orm.WorkflowSessionStep
	if err := db.Select("id,step_id,status,task_id,review_required,executor_host,result_json").Where("session_id=? AND validity='effective'", s.ID).Order("step_id").Find(&attempts).Error; err != nil {
		return nil, err
	}
	var materials []orm.WorkflowSlotRevision
	if err := db.Where("session_id=? AND validity='effective' AND selected=?", s.ID, true).Order("slot_id, id").Find(&materials).Error; err != nil {
		return nil, err
	}
	skillPaths := []string{}
	for _, attempt := range attempts {
		node := graph.Nodes[attempt.StepID].ForExecutor(attempt.ExecutorHost)
		bindingMode := "native"
		if attempt.ExecutorHost == "external-agent" && node.Execution.Supported() {
			bindingMode = "shared_external"
		}
		step := adaptiveExecutionStep{StepID: attempt.StepID, Status: attempt.Status, Method: node.Prompt,
			ConfiguredMode: node.Mode, ReviewRequired: attempt.ReviewRequired, ExecutorHost: attempt.ExecutorHost, BindingMode: bindingMode}
		var result executor.Result
		if attempt.ResultJSON != "" {
			if err := json.Unmarshal([]byte(attempt.ResultJSON), &result); err != nil {
				return nil, err
			}
			step.HostEvidence = projectAdaptiveHostEvidence(result.HostEvidence)
		}
		step.DeclaredTools = append(step.DeclaredTools, node.LegacyTools...)
		if node.Execution != nil {
			step.SkillPaths, step.Constraints = node.Execution.Skills, node.Execution.Constraints
			skillPaths = append(skillPaths, node.Execution.Skills...)
			for _, tool := range node.Execution.Tools {
				step.DeclaredTools = append(step.DeclaredTools, tool.Name)
			}
		}
		sort.Strings(step.DeclaredTools)
		step.DeclaredTools = slices.Compact(step.DeclaredTools)
		// Workflow attempts own a distinct task; their remote tool receipts are
		// task-scoped (AppendRemoteStep), unlike ordinary execution-scoped logs.
		var records []orm.SubAgentStep
		if err := db.Table("sub_agent_steps AS log").Select("log.content,log.role").Joins("JOIN sub_agent_tasks AS task ON task.id=log.task_id AND task.agent_type='workflow_step'").Where("log.task_id=? AND log.role IN ?", attempt.TaskID, []string{"assistant", "tool"}).Order("log.seq").Scan(&records).Error; err != nil {
			return nil, err
		}
		receipts, names, err := adaptiveToolReceipts(records)
		if err != nil {
			return nil, err
		}
		step.Receipts = receipts
		for i := range step.Receipts {
			verification := step.Receipts[i].Verification
			if verification == nil {
				continue
			}
			valid := verification.AttemptID == attempt.ID && verification.StepID == attempt.StepID && len(verification.Outputs) > 0
			for _, output := range verification.Outputs {
				matched := slices.ContainsFunc(materials, func(m orm.WorkflowSlotRevision) bool {
					return m.ProducerAttemptID == attempt.ID && m.SlotID == output.Slot && m.ArtifactSeq != nil && *m.ArtifactSeq == output.Seq && (m.ChangeSource == "host" || m.ChangeSource == "ai")
				})
				valid = valid && matched
			}
			if !valid {
				step.Receipts[i].Verification = nil
			} else {
				verification.AttemptID = adaptiveEvidenceKey(s.ID, verification.AttemptID)
				verification.Revision = adaptiveEvidenceKey(s.ID, verification.Revision)
			}
		}
		reused, err := reusedPublicationEvidence(db, s.ID, attempt, materials)
		if err != nil {
			return nil, err
		}
		step.ReusedPublications = reused
		for name := range names {
			step.RecordedTools = append(step.RecordedTools, name)
		}
		sort.Strings(step.RecordedTools)
		e.Steps = append(e.Steps, step)
	}
	// Supply the same immutable, hash-verified Skills the executor received.
	// Deduplicate shared Skills so independent assessment does not pay for a
	// repeated copy per step, and never substitute the editable package HEAD.
	sort.Strings(skillPaths)
	e.Skills, err = executor.LoadRevisionSkillFiles(db.Statement.Context, db, s.WorkflowRevisionID, slices.Compact(skillPaths))
	if err != nil {
		return nil, err
	}
	var history []orm.WorkflowSessionStep
	if err := db.Select("id,step_id,status,validity").Where("session_id=?", s.ID).Order("step_id, id").Find(&history).Error; err != nil {
		return nil, err
	}
	for _, a := range history {
		e.History = append(e.History, adaptiveExecutionRecord{StepID: a.StepID, Key: adaptiveEvidenceKey(s.ID, a.ID), Status: a.Status, Effective: a.Validity == "effective"})
	}
	var orders []orm.WorkflowSlotOrder
	if err := db.Where("session_id=?", s.ID).Find(&orders).Error; err != nil {
		return nil, err
	}
	positions := map[string]map[int]int{}
	for _, order := range orders {
		var indexes []int
		if err := json.Unmarshal(order.OrderList, &indexes); err != nil {
			return nil, fmt.Errorf("decode artifact display order: %w", err)
		}
		positions[order.SlotID] = map[int]int{}
		for i, index := range indexes {
			positions[order.SlotID][index] = i + 1
		}
	}
	for _, m := range materials {
		record := adaptiveMaterialRecord{SlotID: m.SlotID, ListIndex: m.ListIndex, Key: adaptiveEvidenceKey(s.ID, m.ID), ProducerStep: m.StepID, Source: m.ChangeSource}
		if m.ListIndex != nil {
			if position, found := positions[m.SlotID][*m.ListIndex]; found {
				record.SortOrder = &position
			}
		}
		e.Materials = append(e.Materials, record)
	}
	snapshot, err := loadRuntimeSnapshot(db.Statement.Context, db, s.ID, graph)
	if err != nil {
		return nil, err
	}
	projection := graphengine.Project(graph, snapshot)
	e.PrunedSteps, e.DecidedRoutes, e.BypassedSteps = projection.Pruned, projection.DecidedRoutes, projection.Bypassed

	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=? AND question<>''", s.ID).Count(&e.HelpRequests).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&orm.WorkflowConversationVersion{}).Select("question,answer").Where("session_id=? AND question<>'' AND answer<>''", s.ID).Order("id").Scan(&e.Clarifications).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&orm.WorkflowReviewCheckpoint{}).Where("session_id=?", s.ID).Count(&e.ReviewRequests).Error; err != nil {
		return nil, err
	}
	e.InputCorrections, err = adaptiveInputCorrectionEvidenceFor(db, s)
	if err != nil {
		return nil, err
	}
	return e, nil
}

// Join recorded results to calls by ID. Hash argument values; do not expose credentials,
// arbitrary tool output, or provider-private assistant payloads to the optimizer.
func adaptiveToolReceipts(records []orm.SubAgentStep) ([]adaptiveToolReceipt, map[string]bool, error) {
	type call struct {
		Name string          `json:"name"`
		ID   string          `json:"id"`
		Args json.RawMessage `json:"args"`
	}
	calls := map[string]call{}
	for _, row := range records {
		if row.Role != "assistant" {
			continue
		}
		var log struct {
			Calls []call `json:"tool_calls"`
		}
		if err := json.Unmarshal(row.Content, &log); err != nil {
			return nil, nil, err
		}
		for _, c := range log.Calls {
			if c.ID != "" {
				calls[c.ID] = c
			}
		}
	}
	receipts, names := []adaptiveToolReceipt{}, map[string]bool{}
	remainingSources := 64 << 10
	for _, row := range records {
		if row.Role != "tool" {
			continue
		}
		var log struct {
			Results []struct {
				Name   string          `json:"name"`
				ID     string          `json:"tool_call_id"`
				Result json.RawMessage `json:"result"`
			} `json:"tool_results"`
		}
		if err := json.Unmarshal(row.Content, &log); err != nil {
			return nil, nil, err
		}
		for _, result := range log.Results {
			if result.Name == "" {
				continue
			}
			names[result.Name] = true
			r := adaptiveToolReceipt{Tool: result.Name, Status: "unknown"}
			if c, ok := calls[result.ID]; ok && c.Name == result.Name {
				raw := adaptiveJSONValue(c.Args)
				var args map[string]json.RawMessage
				if json.Unmarshal(raw, &args) == nil {
					r.Arguments = map[string]string{}
					for key, value := range args {
						canonical, err := adaptiveCanonicalJSON(value)
						if err != nil {
							return nil, nil, err
						}
						r.Arguments[key] = adaptiveEvidenceKey("argument", string(canonical))
					}
				}
			}
			var value struct {
				Value        json.RawMessage                  `json:"value"`
				Verification *adaptivePublicationVerification `json:"verification"`
				OK           *bool                            `json:"ok"`
				Code         string                           `json:"code"`
				Error        struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if json.Unmarshal(adaptiveJSONValue(result.Result), &value) == nil && value.OK != nil {
				if result.Name == "workflow_verify_publication" && value.Verification != nil && value.Verification.Source == "independent_prepublication_check" {
					r.Verification = value.Verification
				}
				r.Status = "failed"
				if *value.OK {
					r.Status = "succeeded"
					if call, recorded := calls[result.ID]; recorded && call.Name == result.Name && result.Name == "read_file_resource" {
						r.SourceRead = adaptiveSourceRead(value.Value, &remainingSources)
					}
					var reference struct {
						Text   string `json:"contract_text"`
						SHA256 string `json:"contract_sha256"`
					}
					if call, recorded := calls[result.ID]; recorded && call.Name == result.Name &&
						json.Unmarshal(value.Value, &reference) == nil && reference.Text != "" {
						text := reference.Text
						runes := []rune(text)
						contract := &adaptiveContractReceipt{Text: text, ReportedSHA256: reference.SHA256}
						if len(runes) > 16000 {
							contract.Text, contract.Truncated = string(runes[:16000]), true
						}
						r.Contract = contract
					}
				}
				// Only structured, bounded codes are admitted, never free-form error prose.
				code := value.Code
				if code == "" {
					code = value.Error.Code
				}
				if len(code) <= 80 && !strings.ContainsAny(code, " \n\r") {
					r.ErrorCode = code
				}
			}
			receipts = append(receipts, r)
		}
	}
	return receipts, names, nil
}

func adaptiveSourceRead(raw json.RawMessage, remaining *int) *adaptiveSourceReadReceipt {
	var value struct {
		Name       string `json:"display_name"`
		Kind       string `json:"kind"`
		Text       string `json:"text"`
		Offset     int    `json:"offset"`
		EndLine    int    `json:"end_line"`
		TotalLines int    `json:"total_lines"`
		EOF        bool   `json:"eof"`
	}
	if json.Unmarshal(raw, &value) != nil ||
		(value.Kind != "attachment_text" && value.Kind != "attachment_document") ||
		value.Text == "" || value.Offset < 1 || value.EndLine < value.Offset || value.EndLine > value.TotalLines {
		return nil
	}
	text := value.Text
	truncated := len(text) > *remaining
	if truncated {
		text = text[:*remaining]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	*remaining -= len(text)
	return &adaptiveSourceReadReceipt{Name: value.Name, Kind: value.Kind, Text: text,
		Offset: value.Offset, EndLine: value.EndLine, TotalLines: value.TotalLines,
		EOF: value.EOF, Truncated: truncated}
}
func adaptiveJSONValue(raw json.RawMessage) json.RawMessage {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return json.RawMessage(text)
	}
	return raw
}

// Preserve JSON numbers exactly; float64 rounding must not hide a changed input.
func adaptiveCanonicalJSON(raw json.RawMessage) ([]byte, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}
