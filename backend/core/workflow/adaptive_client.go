package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"lazymind/core/common"
)

type adaptiveEvaluation struct {
	EvaluationWaitSupported bool                       `json:"evaluation_wait_supported,omitempty"`
	Reuse                   []adaptiveReuseRequest     `json:"reuse,omitempty"`
	MechanismVersion        int                        `json:"mechanism_version,omitempty"`
	Experiments             []adaptiveExperimentMemory `json:"experiments,omitempty"`
	Execution               *adaptiveExecutionEvidence `json:"execution,omitempty"`
	References              []adaptiveReference        `json:"references,omitempty"`
	Requirements            []adaptiveRequirement      `json:"requirements,omitempty"`
	Comparison              *adaptiveComparisonInput   `json:"comparison,omitempty"`
	Criteria                []adaptiveCriterion        `json:"criteria,omitempty"`
	WorkflowMode            string                     `json:"workflow_mode"`
	Runtime                 string                     `json:"runtime"`
	SessionID               string                     `json:"session_id"`
	StepID                  string                     `json:"step_id"`
	Result                  string                     `json:"result"`
	Intent                  string                     `json:"intent"`
	WorkflowYAML            string                     `json:"workflow_yaml"`
	StateYAML               string                     `json:"state_yaml"`
	Artifacts               string                     `json:"artifacts"`
	LLMConfig               map[string]any             `json:"llm_config"`
	History                 []string                   `json:"history,omitempty"`
}

func evaluateAdaptive(ctx context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
	// Execution and independent acceptance must read the same active intent.
	// Retired requirements are audit history, not additional acceptance criteria.
	request.Intent = string(mustJSON(map[string]string{"text": sessionIntentText(request.Intent)}))
	body, err := json.Marshal(request)
	if err != nil {
		return adaptiveProposal{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, common.ChatServiceEndpoint()+"/api/workflow/optimize", bytes.NewReader(body))
	if err != nil {
		return adaptiveProposal{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return adaptiveProposal{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnprocessableEntity {
			var failure struct {
				Detail struct {
					Code string `json:"code"`
				} `json:"detail"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure); err == nil {
				switch failure.Detail.Code {
				case "WORKFLOW_OPTIMIZER_INVALID_OUTPUT":
					return adaptiveProposal{}, fmt.Errorf("模型返回的调整方案格式不符合要求，本次方案未应用")
				case "WORKFLOW_OPTIMIZER_EVIDENCE_UNAVAILABLE":
					return adaptiveProposal{}, fmt.Errorf("产物内容无法完整读取或未配置可用视觉模型，本次未判定通过或采用调整")
				}
			}
		}
		return adaptiveProposal{}, fmt.Errorf("workflow optimizer returned HTTP %d", resp.StatusCode)
	}
	var out adaptiveProposal
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		return out, err
	}
	if len(request.Reuse) > 0 {
		if out.Reuse == nil {
			return out, fmt.Errorf("reuse response is missing")
		}
	} else if request.Comparison == nil {
		if err := validateAdaptiveFeedback(request, out); err != nil {
			return out, err
		}
	} else if out.Comparison == nil {
		return out, fmt.Errorf("comparison response is missing")
	}
	return out, nil
}
