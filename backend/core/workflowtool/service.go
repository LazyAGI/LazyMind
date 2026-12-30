// Package workflowtool exposes tools scoped to one external Workflow attempt.
// It stores invocation receipts, not model decisions or generated content.
package workflowtool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/capability"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/externalcapability"
	workflowcore "lazymind/core/workflow"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	workflowstore "lazymind/core/workflow/store"
)

const maxPackageBytes = 64 << 20
const maxResultBytes = 32 << 20
const maxToolExecutionDuration = 5 * time.Minute
const unresolvedToolGracePeriod = time.Minute

type Tool struct {
	Name        string         `json:"name"`
	Source      string         `json:"source"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
	Available   bool           `json:"available"`
	Reason      string         `json:"reason,omitempty"`
}

type CallInput struct {
	ExecutionHandle string         `json:"execution_handle"`
	ToolName        string         `json:"tool_name"`
	Source          string         `json:"source,omitempty"`
	Arguments       map[string]any `json:"arguments"`
	CommandID       string         `json:"command_id"`
}

type ToolError struct {
	Code      string                    `json:"code"`
	Message   string                    `json:"message"`
	Retryable bool                      `json:"retryable"`
	Upstream  *capability.UpstreamError `json:"upstream,omitempty"`
}

func (e *ToolError) Error() string { return e.Code + ": " + e.Message }

type Result struct {
	Result any        `json:"result,omitempty"`
	Error  *ToolError `json:"error,omitempty"`
}

// ToolAdapter is an audited server implementation selected by the pinned contract.
// Business arguments remain separate from service-owned execution context.
type ToolAdapter interface {
	Prepare(context.Context, executor.AttemptContext, CallInput) (map[string]any, error)
	Reserve(context.Context, executor.AttemptContext, CallInput, orm.WorkflowCommand) (bool, error)
}

type trustedContextKey struct{}

type Service struct {
	Adapters   map[string]ToolAdapter
	DB         *gorm.DB
	HTTPClient *http.Client
	Endpoint   string
}

func (s *Service) client() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{Timeout: maxToolExecutionDuration}
}

func unavailable(message string) error {
	return &ToolError{Code: "CAPABILITY_UNAVAILABLE", Message: message + "; configure the corresponding feature in LazyMind, then retry the affected step"}
}

// Capability errors expose a deliberate public message. Preserve actionable
// input/permission guidance, but never serialize internal causes or details.
func publicToolError(err error) *ToolError {
	var toolErr *ToolError
	if errors.As(err, &toolErr) {
		return toolErr
	}
	var capabilityErr *capability.Error
	if errors.As(err, &capabilityErr) {
		switch capabilityErr.Code {
		case capability.InvalidArgument, capability.Unauthenticated, capability.PermissionDenied,
			capability.NotFound, capability.DeadlineExceeded, capability.Unavailable,
			capability.ResultTooLarge, capability.Unsupported, capability.Conflict, capability.Internal,
			capability.ToolExecutionFailed, capability.ProviderRejected, capability.RateLimited:
			return &ToolError{Code: string(capabilityErr.Code), Message: capabilityErr.Message,
				Retryable: capabilityErr.Retryable, Upstream: capabilityErr.Upstream}
		}
	}
	return &ToolError{Code: "CAPABILITY_UNAVAILABLE", Message: "Tool execution failed; check the corresponding configuration and dependency in LazyMind, then retry the affected step"}
}

func (s *Service) invocation(ctx context.Context, owner, sessionID, attemptID string) (capability.InvocationContext, error) {
	var session orm.WorkflowSession
	if err := s.DB.WithContext(ctx).Where("id = ? AND create_user_id = ?", sessionID, owner).First(&session).Error; err != nil {
		return capability.InvocationContext{}, err
	}
	binding, err := controlstore.DecodeBinding(session)
	if err != nil {
		return capability.InvocationContext{}, err
	}
	provider, err := externalcapability.NormalizeAgent(binding.Provider)
	if err != nil {
		return capability.InvocationContext{}, controlstore.Reject("BINDING_REQUIRED", "a supported external Agent binding is required to call global tools")
	}
	return capability.InvocationContext{Principal: capability.Principal{UserID: owner}, ExternalAgent: provider,
		ConversationID: session.ConversationID, ExecutionKey: attemptID}, nil
}

func (s *Service) List(ctx context.Context, owner, sessionID, attemptID, handle string) ([]Tool, error) {
	contract, err := executor.AuthorizeExternalExecution(ctx, s.DB, owner, sessionID, attemptID, handle)
	if err != nil {
		return nil, err
	}
	result := []Tool{}
	if contract.Execution == nil {
		return result, nil
	}
	var packageTools map[string]Tool
	var globalTools map[string]capability.ExternalToolSummary
	var packageErr, globalErr error
	for _, declared := range contract.Execution.Tools {
		item := Tool{Name: declared.Name, Source: declared.Source}
		switch declared.Source {
		case "package":
			if declared.Name == downloadPPTImage {
				item = pptImageDownloadTool()
				if err := s.validatePPTImageBinding(ctx, contract); err != nil {
					item.Available, item.Reason = false, err.Error()
				}
				break
			}
			if adapter, ok := academicTool(declared.Name); ok {
				item = adapter
				if err := s.validateAcademicBinding(ctx, contract); err != nil {
					item.Available, item.Reason = false, err.Error()
				}
				break
			}
			if adapter, ok := knowledgeTool(declared.Name); ok {
				item = adapter
				if err := s.validateKnowledgeBinding(ctx, contract); err != nil {
					item.Available, item.Reason = false, err.Error()
				}
				break
			}
			if packageTools == nil {
				packageTools = map[string]Tool{}
				var response struct {
					Tools []Tool `json:"tools"`
				}
				packageErr = s.packageRequest(ctx, contract, "list", "", nil, &response)
				for _, tool := range response.Tools {
					packageTools[tool.Name] = tool
				}
			}
			if tool, ok := packageTools[declared.Name]; ok && packageErr == nil {
				item.Description, item.InputSchema, item.Available, item.Reason = tool.Description, tool.InputSchema, tool.Available, tool.Reason
				item = withPPTPageSchema(contract, item)
			} else {
				item.Reason = "Package tool is unavailable; check its adapter and dependencies in LazyMind"
			}
		case "global":
			if globalTools == nil {
				globalTools = map[string]capability.ExternalToolSummary{}
				var call capability.InvocationContext
				call, globalErr = s.invocation(ctx, owner, sessionID, attemptID)
				if globalErr == nil {
					var catalog capability.ListExternalToolsResult
					catalog, globalErr = externalcapability.New(s.DB, s.client()).ListExternalTools(ctx, call)
					for _, tool := range catalog.Items {
						globalTools[tool.ID] = tool
					}
				}
			}
			if tool, ok := globalTools[globalID(declared.Name)]; ok && globalErr == nil {
				item.Description, item.InputSchema, item.Available = tool.Description, tool.InputSchema, true
			} else if declared.Name == "builtin:multimodal" && globalErr == nil {
				item.Reason = "Configure a verified VLM or vision-enabled main model in LazyMind, enable multimodal for the connected Agent, then retry"
			} else {
				item.Reason = "Configure and enable this capability for the connected Agent in LazyMind, then retry"
			}
		}
		result = append(result, withFileResourceSchema(item))
	}
	if _, err = executor.AuthorizeExternalExecution(ctx, s.DB, owner, sessionID, attemptID, handle); err != nil {
		return nil, err
	}
	return result, nil
}

func globalID(name string) string {
	// Only the documented built-in aliases are expanded. Opaque IDs (including
	// custom tools) must reach the capability service without reinterpretation.
	switch name {
	case "image_generator", "image_editor", "video_generator", "speech_to_text", "text_to_speech":
		return "builtin:" + name
	}
	return name
}

// Call reserves an immutable request before executing. A lost response never
// causes a second paid/media call: the same command either replays its receipt
// or reports an unresolved invocation. No database lock spans tool execution.
func (s *Service) Call(ctx context.Context, owner, sessionID, attemptID string, input CallInput) (Result, error) {
	if len(strings.TrimSpace(input.CommandID)) < 1 || len(input.CommandID) > 256 || input.ToolName == "" {
		return Result{}, controlstore.Reject("INVALID_TOOL_CALL", "tool_name and a stable command_id of at most 256 characters are required")
	}
	contract, declared, err := executor.AuthorizeExternalToolCall(ctx, s.DB, owner, sessionID, attemptID, input.ExecutionHandle, input.ToolName)
	if err != nil {
		return Result{}, err
	}
	source := declared.Source
	if input.Source != "" && input.Source != source {
		return Result{}, controlstore.Reject("EXTERNAL_TOOL_UNDECLARED", "tool source does not match the pinned contract")
	}
	var adapter ToolAdapter
	if contract.Execution != nil {
		adapter = s.Adapters[contract.Execution.OutputValidator]
	}
	if adapter != nil {
		trusted, err := adapter.Prepare(ctx, contract, input)
		if err != nil {
			return Result{}, err
		}
		ctx = context.WithValue(ctx, trustedContextKey{}, trusted)
	}
	canonical, err := json.Marshal(map[string]any{"source": source, "tool_name": input.ToolName, "arguments": input.Arguments, "revision": contract.WorkflowRevision})
	if err != nil {
		return Result{}, err
	}
	commandID := "workflow-tool:" + controlstore.Hash([]byte(attemptID+":"+input.CommandID))
	row := orm.WorkflowCommand{CommandID: commandID, OwnerUserID: owner, SessionID: sessionID,
		ContractVersion: "workflow.tool.v1", RequestHash: controlstore.Hash(canonical), HTTPStatus: http.StatusAccepted,
		ResponseJSON: json.RawMessage(`{}`), CreatedAt: time.Now().UTC()}
	created := false
	if adapter != nil {
		created, err = adapter.Reserve(ctx, contract, input, row)
	} else {
		reservation := s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		created, err = reservation.RowsAffected != 0, reservation.Error
	}
	if err != nil {
		return Result{}, err
	}
	if !created {
		var previous orm.WorkflowCommand
		if err := s.DB.WithContext(ctx).Where("command_id = ?", commandID).First(&previous).Error; err != nil {
			return Result{}, err
		}
		if previous.RequestHash != row.RequestHash || previous.OwnerUserID != owner || previous.SessionID != sessionID {
			return Result{}, controlstore.Reject("COMMAND_CONFLICT", "tool command was already used with different arguments")
		}
		if previous.HTTPStatus == http.StatusAccepted {
			if time.Since(previous.CreatedAt) >= maxToolExecutionDuration+unresolvedToolGracePeriod {
				return Result{}, &ToolError{Code: "TOOL_OUTCOME_UNKNOWN", Message: "The tool call exceeded its recovery window and its outcome is unknown. Stop automatic retries, inspect any existing provider results, and obtain user confirmation before retrying as a new operation; this command will never execute again"}
			}
			return Result{}, &ToolError{Code: "TOOL_CALL_IN_PROGRESS", Message: "The tool call is running or its outcome is uncertain; retry this same command to retrieve its receipt", Retryable: true}
		}
		replay, err := decodeReceipt(previous.ResponseJSON)
		if err != nil {
			return Result{}, err
		}
		return s.deliver(ctx, owner, sessionID, attemptID, input, replay)
	}
	var result Result
	// Bound discovery plus execution together, including global tools whose
	// operation may make multiple HTTP requests before its receipt is saved.
	callCtx, cancelCall := context.WithTimeout(ctx, maxToolExecutionDuration)
	defer cancelCall()
	switch source {
	case "package":
		if input.ToolName == downloadPPTImage {
			if err = s.validatePPTImageBinding(callCtx, contract); err == nil {
				result, err = callPPTImageDownload(callCtx, input.Arguments, workflowcore.DownloadPublicImage)
			}
		} else if _, ok := academicTool(input.ToolName); ok {
			result, err = s.callAcademic(callCtx, owner, contract, input.ToolName, input.Arguments)
		} else if _, ok := knowledgeTool(input.ToolName); ok {
			result, err = s.callKnowledge(callCtx, owner, contract, input.ToolName, input.Arguments)
		} else {
			result, err = s.callPackage(callCtx, owner, contract, input.ToolName, input.Arguments)
		}
	case "global":
		var call capability.InvocationContext
		call, err = s.invocation(callCtx, owner, sessionID, attemptID)
		if err == nil {
			call.InvocationID, call.OperationKey = commandID, input.CommandID
			var value capability.InvokeExternalToolResult
			value, err = externalcapability.New(s.DB, s.client()).InvokeExternalTool(callCtx, call, capability.InvokeExternalToolInput{ToolID: globalID(input.ToolName), Arguments: input.Arguments})
			result.Result = value.Result
		}
	}
	if err != nil {
		result = Result{Error: publicToolError(err)}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return Result{}, err
	}
	var directory string
	if len(encoded) > maxResultBytes {
		result = Result{Error: &ToolError{Code: "TOOL_RESULT_TOO_LARGE", Message: "Tool result exceeds the supported resource transport limit"}}
		encoded, _ = json.Marshal(result)
	} else if source == "package" && input.ToolName == preparePPTPage && result.Error == nil {
		compact, dir, err := encodePageReceipt(sessionID, commandID, result)
		if err != nil {
			result = Result{Error: publicToolError(err)}
			encoded, _ = json.Marshal(result)
		} else if compact != nil {
			encoded, directory = compact, dir
		}
	}
	// Record the tool outcome independently of delivery. A disconnected client
	// or an unavailable authorization query must not overwrite a real result.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	save := func(body []byte) *gorm.DB {
		return s.DB.WithContext(saveCtx).Model(&orm.WorkflowCommand{}).
			Where("command_id = ? AND http_status = ?", commandID, http.StatusAccepted).
			Updates(map[string]any{"http_status": http.StatusOK, "response_json": json.RawMessage(body)})
	}
	saved := save(encoded)
	if err := saved.Error; err != nil {
		if directory == "" {
			return Result{}, err
		}
		// A rejected page receipt must not leave its reservation in progress.
		// Only remove the file if we replaced the pending row, never a committed receipt.
		result = Result{Error: &ToolError{Code: "PPT_PAGE_RECEIPT_FAILED", Message: "Could not record the generated page. Check LazyMind storage before regenerating this page."}}
		failure, _ := json.Marshal(result)
		if saved := save(failure); saved.Error != nil || saved.RowsAffected != 1 {
			return Result{}, err
		}
		_ = os.RemoveAll(directory)
	} else if saved.RowsAffected != 1 {
		return Result{}, &ToolError{Code: "TOOL_OUTCOME_UNKNOWN", Message: "The tool reservation changed. Check existing results before retrying."}
	}
	return s.deliver(saveCtx, owner, sessionID, attemptID, input, result)
}

func (s *Service) deliver(ctx context.Context, owner, sessionID, attemptID string, input CallInput, result Result) (Result, error) {
	// Check again at delivery, including replay, because the handle can be
	// revoked while the provider is running or while a receipt is being read.
	contract, declared, err := executor.AuthorizeExternalToolCall(ctx, s.DB, owner, sessionID, attemptID, input.ExecutionHandle, input.ToolName)
	if err != nil {
		var denied *controlstore.Error
		if errors.As(err, &denied) || errors.Is(err, workflowstore.ErrPermissionDenied) || errors.Is(err, workflowstore.ErrNotFound) {
			return Result{Error: &ToolError{Code: "EXECUTION_FENCED", Message: "Execution authorization changed while the tool ran; its result was not delivered"}}, nil
		}
		return Result{}, &ToolError{Code: "TOOL_DELIVERY_UNAVAILABLE", Message: "The tool outcome is saved. Retry the same command to check execution authorization and retrieve it.", Retryable: true}
	}
	if step, _ := imagePublisher(input.ToolName); step != "" && declared.Source == "package" && result.Error == nil {
		contract.ExecutionHandle = input.ExecutionHandle
		return s.publishImageResult(ctx, contract, input.ToolName, result)
	}
	return result, nil
}

func (s *Service) callPackage(ctx context.Context, owner string, contract executor.AttemptContext, name string, arguments map[string]any) (Result, error) {
	var result Result
	if step, _ := imagePublisher(name); step != "" {
		trusted, err := imagePublisherContext(contract, name)
		if err != nil {
			return Result{}, err
		}
		ctx = context.WithValue(ctx, trustedContextKey{}, trusted)
	}
	arguments, err := s.resolveFileArguments(ctx, owner, contract, name, arguments)
	if err != nil {
		return result, err
	}
	arguments, binding, err := s.bindPPTPageArguments(ctx, contract, name, arguments)
	if err != nil {
		return result, err
	}
	if err := s.packageRequest(ctx, contract, "call", name, arguments, &result); err != nil {
		return result, err
	}
	if err := s.finishPPTPage(ctx, binding, &result); err != nil {
		return Result{}, err
	}
	return result, nil
}

func (s *Service) packageFiles(ctx context.Context, revisionID string) (map[string]string, error) {
	// Read the pinned entries and their blobs in one query. A missing blob
	// must still fail the request, so use a left join and check each row.
	rows, err := s.DB.WithContext(ctx).Table("plugin_revision_entries AS entry").
		Select("entry.path, entry.blob_hash, blob.hash, blob.content").
		Joins("LEFT JOIN plugin_blobs AS blob ON blob.hash = entry.blob_hash").
		Where("entry.revision_id = ? AND entry.entry_type = ?", revisionID, "file").
		Order("entry.path").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	files := map[string]string{}
	size := 0
	for rows.Next() {
		var name string
		var expectedHash, foundHash *string
		var content []byte
		if err := rows.Scan(&name, &expectedHash, &foundHash, &content); err != nil {
			return nil, err
		}
		if path.IsAbs(name) || path.Clean(name) != name || strings.HasPrefix(name, "../") || strings.Contains(name, "\\") || expectedHash == nil {
			return nil, errors.New("invalid package entry")
		}
		if foundHash == nil {
			return nil, gorm.ErrRecordNotFound
		}
		digest := sha256.Sum256(content)
		if hex.EncodeToString(digest[:]) != *expectedHash {
			return nil, errors.New("package blob hash mismatch")
		}
		size += len(content)
		if size > maxPackageBytes {
			return nil, errors.New("package code exceeds tool execution limit")
		}
		files[name] = base64.StdEncoding.EncodeToString(content)
	}
	return files, rows.Err()
}

func (s *Service) packageRequest(ctx context.Context, contract executor.AttemptContext, operation, name string, arguments map[string]any, output any) error {
	var revision orm.WorkflowRevision
	if err := s.DB.WithContext(ctx).Select("id", "plugin_resource_id", "tree_hash").
		Where("id = ?", contract.WorkflowRevision).First(&revision).Error; err != nil {
		return err
	}
	files, err := s.packageFiles(ctx, revision.ID)
	if err != nil {
		return err
	}
	payload := map[string]any{"workflow_id": revision.WorkflowResourceID, "revision_id": revision.ID, "tree_hash": revision.TreeHash,
		"step_id": contract.StepID, "package": map[string]any{"files": files, "tree_hash": revision.TreeHash}}
	if operation == "call" {
		payload["tool_name"], payload["arguments"] = name, arguments
		if trusted, ok := ctx.Value(trustedContextKey{}).(map[string]any); ok {
			payload["trusted_context"] = trusted
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	base := s.Endpoint
	if base == "" {
		base = common.ChatServiceEndpoint()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, common.JoinURL(base, "/api/workflow/external-tools/"+operation), bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-LazyMind-Internal-Token", os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN"))
	response, err := s.client().Do(request)
	if err != nil {
		return unavailable("The workflow tool service is unavailable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResultBytes+1))
	if err != nil || len(raw) > maxResultBytes {
		return &ToolError{Code: "TOOL_RESULT_TOO_LARGE", Message: "Tool result is unreadable or exceeds the supported resource transport limit"}
	}
	if response.StatusCode != http.StatusOK {
		type packageError struct {
			Code          string `json:"code"`
			PublicMessage string `json:"public_message"`
		}
		var envelope struct {
			Error  *packageError `json:"error"`
			Detail *packageError `json:"detail"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			failure := envelope.Error
			if failure == nil {
				failure = envelope.Detail
			}
			if failure != nil {
				message := strings.TrimSpace(failure.PublicMessage)
				if len(message) > 1024 {
					message = ""
				}
				switch failure.Code {
				case "DEPENDENCY_MISSING", "TOOL_ADAPTER_UNAVAILABLE":
					if failure.Code == "DEPENDENCY_MISSING" && message != "" {
						return &ToolError{Code: failure.Code, Message: message}
					}
					return &ToolError{Code: failure.Code, Message: "The workflow tool requires a configured capability or installed dependency in LazyMind; configure it, then retry the affected step"}
				case "RENDER_TIMEOUT", "RENDER_BROWSER_TIMEOUT", "RENDER_BROWSER_CLOSED", "RENDER_BROWSER_MISSING",
					"RENDER_NO_CAPTURE_TARGET", "RENDER_PROCESS_EXIT", "RENDER_LAUNCH_FAILED", "RENDER_NO_PREVIEW":
					if message == "" {
						message = "PPT rendering failed: " + failure.Code
					}
					return &ToolError{Code: failure.Code, Message: message}
				case "FONT_UNAVAILABLE":
					return &ToolError{Code: failure.Code, Message: "Install an embeddable font in LazyMind or select an available font that meets the requested formatting."}
				case "INVALID_ARGUMENT":
					if message != "" {
						return &ToolError{Code: failure.Code, Message: message}
					}
					fallthrough
				case "INVALID_PACKAGE", "TOOL_NOT_ALLOWED":
					return &ToolError{Code: failure.Code, Message: "The workflow tool rejected the pinned package or arguments; check its contract before retrying"}
				}
			}
		}
		return unavailable(fmt.Sprintf("The workflow tool could not execute (HTTP %d)", response.StatusCode))
	}
	if err := json.Unmarshal(raw, output); err != nil {
		return errors.New("invalid workflow tool response")
	}
	return nil
}

// ReadSelectedKnowledge reuses the existing ACL and frozen-scope data adapter.
func (s *Service) ReadSelectedKnowledge(ctx context.Context, owner string, contract executor.AttemptContext, name string, arguments map[string]any) (Result, error) {
	return s.callKnowledge(ctx, owner, contract, name, arguments)
}
