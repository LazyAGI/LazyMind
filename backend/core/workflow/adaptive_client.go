package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"lazymind/core/common"
)

// Independent acceptance includes evidence rendering and a model call (whose
// normal transport limit is three minutes). Do not reuse the shorter two-minute
// routing timeout. Claims and recovery leases use this same total budget.
const adaptiveEvaluationTimeout = 5 * time.Minute

type adaptiveEvaluation struct {
	TimeoutSeconds          float64                    `json:"timeout_seconds"`
	AssessmentOnly          bool                       `json:"assessment_only,omitempty"`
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
	ctx, cancel := context.WithTimeout(ctx, adaptiveEvaluationTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	// Leave time for the HTTP response and durable assessment settlement. Chat
	// propagates the remaining budget through rendering and the model transport.
	request.TimeoutSeconds = time.Until(deadline).Seconds() - 5
	if request.TimeoutSeconds <= 0 {
		return adaptiveProposal{}, fmt.Errorf("动态评估剩余时间不足，未启动模型调用")
	}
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
		if resp.StatusCode == http.StatusUnprocessableEntity || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			var failure struct {
				Detail struct {
					Code    string `json:"code"`
					Failure struct {
						Code string `json:"code"`
					} `json:"failure"`
				} `json:"detail"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure); err == nil {
				switch failure.Detail.Code {
				case "WORKFLOW_OPTIMIZER_TIMEOUT":
					return adaptiveProposal{}, fmt.Errorf("动态评估证据准备或模型调用超时，评估未完成")
				case "WORKFLOW_OPTIMIZER_MODEL_FAILED":
					switch failure.Detail.Failure.Code {
					case "balance_exhausted", "quota_exhausted", "usage_limit_exceeded", "organization_spend_limit_exceeded", "project_spend_limit_exceeded":
						return adaptiveProposal{}, fmt.Errorf("动态评估模型额度不足，评估未完成；恢复额度后可继续")
					case "rate_limited", "concurrency_limited":
						return adaptiveProposal{}, fmt.Errorf("动态评估模型暂时限流，评估未完成；稍后可继续")
					case "authentication_failed", "permission_denied":
						return adaptiveProposal{}, fmt.Errorf("动态评估模型鉴权或权限异常，请检查模型配置后继续")
					case "request_timeout":
						return adaptiveProposal{}, fmt.Errorf("动态评估模型请求超时，评估未完成；稍后可继续")
					default:
						return adaptiveProposal{}, fmt.Errorf("动态评估模型调用失败，评估未完成；请检查模型服务后继续")
					}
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
