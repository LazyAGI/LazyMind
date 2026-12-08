package execution

import (
	"encoding/json"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	"strings"
	"testing"
	"time"
)

func TestHostEvidenceRequiresPairedIdentityAndExactExecution(t *testing.T) {
	now := time.Now().UTC()
	binding, _ := json.Marshal(controlstore.Binding{Provider: "codex", ConnectorID: "connector", DriverSession: "parent", CredentialHash: controlstore.Hash([]byte("secret"))})
	session := orm.WorkflowSession{ID: "run", ControlBindingJSON: string(binding)}
	row := orm.WorkflowSessionStep{ID: "attempt", StepID: "draw", ExecutorHost: "external-agent", CreatedAt: now.Add(-time.Minute)}
	valid := func() executor.Completion {
		return executor.Completion{ExecutorRef: "worker", HostConnectorID: "connector", HostCredential: "secret", HostEvidence: &executor.HostEvidence{
			Source: "codex_rollout.v1", DriverSessionID: "parent", WorkerRef: "worker", TraceID: "child", TraceHash: "sha256:" + strings.Repeat("a", 64), SessionID: "run", AttemptID: "attempt", RevisionID: "rev", StepID: "draw", StartedAt: now.Add(-time.Second), FinishedAt: now, Complete: true,
			Calls: []executor.HostToolReceipt{{ID: "call", Tool: "image_gen.generation", Status: "completed", At: now}},
		}}
	}
	if err := validateHostEvidence(session, row, valid(), "rev"); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*executor.Completion){
		"credential":        func(v *executor.Completion) { v.HostCredential = "forged" },
		"parent":            func(v *executor.Completion) { v.HostEvidence.DriverSessionID = "other" },
		"attempt":           func(v *executor.Completion) { v.HostEvidence.AttemptID = "other" },
		"revision":          func(v *executor.Completion) { v.HostEvidence.RevisionID = "old" },
		"worker":            func(v *executor.Completion) { v.ExecutorRef = "other" },
		"old trace":         func(v *executor.Completion) { v.HostEvidence.StartedAt = now.Add(-time.Hour) },
		"oversized preview": func(v *executor.Completion) { v.HostEvidence.Calls[0].InputPreview = strings.Repeat("x", (16<<10)+1) },
		"contradictory omission": func(v *executor.Completion) {
			v.HostEvidence.Calls[0].InputPreview = "code"
			v.HostEvidence.Calls[0].InputOmitted = true
		},
		"duplicate receipt": func(v *executor.Completion) {
			v.HostEvidence.Calls = append(v.HostEvidence.Calls, v.HostEvidence.Calls[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			v := valid()
			mutate(&v)
			if validateHostEvidence(session, row, v, "rev") == nil {
				t.Fatal("accepted invalid evidence")
			}
		})
	}
}
