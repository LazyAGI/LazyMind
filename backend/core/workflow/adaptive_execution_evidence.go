package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

// Facts owned by the runtime, not executor prose or planner self-assessment.
// Opaque record keys permit identity checks without exposing revision labels or chronology.
type adaptiveExecutionEvidence struct {
	Source         string                          `json:"source"`
	WorkflowID     string                          `json:"workflowId"`
	WorkflowRef    string                          `json:"workflowRef"`
	WorkflowName   string                          `json:"workflowName"`
	Mode           string                          `json:"mode"`
	Status         string                          `json:"status"`
	Steps          []adaptiveExecutionStep         `json:"steps"`
	HelpRequests   int64                           `json:"helpRequests"`
	ReviewRequests int64                           `json:"reviewRequests"`
	History        []adaptiveExecutionRecord       `json:"history"`
	Materials      []adaptiveMaterialRecord        `json:"materials"`
	BypassedSteps  []string                        `json:"bypassedSteps,omitempty"`
	PrunedSteps    []string                        `json:"prunedSteps,omitempty"`
	DecidedRoutes  []string                        `json:"decidedRoutes,omitempty"`
	Adjustment     *adaptiveAdjustmentEvidence     `json:"adjustment,omitempty"`
	Clarifications []adaptiveClarificationEvidence `json:"clarifications,omitempty"`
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
	Tool      string            `json:"tool"`
	Arguments map[string]string `json:"arguments"`
	Status    string            `json:"status"`
	ErrorCode string            `json:"errorCode,omitempty"`
}

type adaptiveExecutionStep struct {
	DeclaredTools []string              `json:"declaredTools,omitempty"`
	Receipts      []adaptiveToolReceipt `json:"receipts,omitempty"`
	Method        string                `json:"method"`
	StepID        string                `json:"stepId"`
	Status        string                `json:"status"`
	RecordedTools []string              `json:"recordedTools,omitempty"`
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
	graph, err := loadSessionGraph(db.Statement.Context, db, &s)
	if err != nil {
		return nil, err
	}
	var attempts []orm.WorkflowSessionStep
	if err := db.Select("step_id,status,task_id").Where("session_id=? AND validity='effective'", s.ID).Order("step_id").Find(&attempts).Error; err != nil {
		return nil, err
	}
	for _, attempt := range attempts {
		node := graph.Nodes[attempt.StepID]
		step := adaptiveExecutionStep{StepID: attempt.StepID, Status: attempt.Status, Method: node.Prompt}
		step.DeclaredTools = append(step.DeclaredTools, node.LegacyTools...)
		if node.Execution != nil {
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
		for name := range names {
			step.RecordedTools = append(step.RecordedTools, name)
		}
		sort.Strings(step.RecordedTools)
		e.Steps = append(e.Steps, step)
	}
	var history []orm.WorkflowSessionStep
	if err := db.Select("id,step_id,status,validity").Where("session_id=?", s.ID).Order("step_id, id").Find(&history).Error; err != nil {
		return nil, err
	}
	for _, a := range history {
		e.History = append(e.History, adaptiveExecutionRecord{StepID: a.StepID, Key: adaptiveEvidenceKey(s.ID, a.ID), Status: a.Status, Effective: a.Validity == "effective"})
	}
	var materials []orm.WorkflowSlotRevision
	if err := db.Select("id,slot_id,list_index,step_id,change_source").Where("session_id=? AND validity='effective' AND selected=?", s.ID, true).Order("slot_id, id").Find(&materials).Error; err != nil {
		return nil, err
	}
	for _, m := range materials {
		e.Materials = append(e.Materials, adaptiveMaterialRecord{SlotID: m.SlotID, ListIndex: m.ListIndex, Key: adaptiveEvidenceKey(s.ID, m.ID), ProducerStep: m.StepID, Source: m.ChangeSource})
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
				OK    *bool  `json:"ok"`
				Code  string `json:"code"`
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if json.Unmarshal(adaptiveJSONValue(result.Result), &value) == nil && value.OK != nil {
				r.Status = "failed"
				if *value.OK {
					r.Status = "succeeded"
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
