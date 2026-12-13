package execution

import (
	"regexp"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
)

var receiptName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$`)
var receiptHash = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func validateHostEvidence(session orm.WorkflowSession, row orm.WorkflowSessionStep, input executor.Completion, revision string) error {
	e := input.HostEvidence
	if e == nil {
		return nil
	}
	binding, err := controlstore.AuthorizeHost(session, input.HostConnectorID, input.HostCredential)
	if err != nil {
		return err
	}
	invalid := func() error {
		return controlstore.Reject("INVALID_COMMAND", "host execution evidence does not match the granted worker execution")
	}
	if row.ExecutorHost != "external-agent" || binding.Provider != "codex" || e.Source != "codex_rollout.v1" ||
		e.DriverSessionID != binding.DriverSession || e.SessionID != session.ID || e.AttemptID != row.ID ||
		e.StepID != row.StepID || e.RevisionID != revision || e.WorkerRef != input.ExecutorRef ||
		e.TraceID == "" || len(e.TraceID) > 128 || !receiptHash.MatchString(e.TraceHash) ||
		e.StartedAt.Before(row.CreatedAt.Add(-time.Second)) || e.FinishedAt.Before(e.StartedAt) ||
		e.FinishedAt.After(time.Now().Add(time.Second)) || len(e.Calls) > 512 {
		return invalid()
	}
	seen := map[string]bool{}
	previewBytes := 0
	for _, call := range e.Calls {
		previewBytes += len(call.InputPreview)
		if call.ID == "" || len(call.ID) > 256 || seen[call.ID] || !receiptName.MatchString(call.Tool) ||
			(call.Status != "completed" && call.Status != "failed" && call.Status != "interrupted") ||
			call.At.Before(e.StartedAt) || call.At.After(e.FinishedAt) ||
			(call.InputHash != "" && !receiptHash.MatchString(call.InputHash)) ||
			(call.Executable != "" && !receiptName.MatchString(call.Executable)) || len(call.InputPreview) > 16<<10 || previewBytes > 64<<10 || (call.InputOmitted && call.InputPreview != "") {
			return invalid()
		}
		seen[call.ID] = true
	}
	return nil
}
