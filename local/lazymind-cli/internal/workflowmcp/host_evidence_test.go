package workflowmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/agentconnector/internal/hostevidence"
	"net/http"
	"strings"
	"testing"
)

func TestCompletionAttachesConnectorEvidenceOutsideModelArguments(t *testing.T) {
	for _, available := range []bool{true, false} {
		t.Run(map[bool]string{true: "verified", false: "unavailable"}[available], func(t *testing.T) {
			calls := 0
			client := readinessClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, ":complete") {
					calls++
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if available {
						if body["host_evidence"] == nil || r.Header.Get("X-Workflow-Host-Credential") != "private-token" {
							t.Error("lost host evidence or private authorization")
						}
					} else if body["host_evidence"] != nil || r.Header.Get("X-Workflow-Host-Credential") != "" {
						t.Error("fabricated evidence")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"control": map[string]any{"continuation": "completed"}})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"session_id": "run", "control": map[string]any{"continuation": "completed"}})
				}
			})
			client.CollectHostEvidence = func(_ context.Context, input CompleteInput) (*hostevidence.Evidence, http.Header, error) {
				if input.ExecutorRef != "worker" || input.ExecutionID != "attempt" {
					t.Error("lost execution identity")
				}
				if !available {
					return nil, nil, errors.New("PRIVATE_LOCAL_PATH")
				}
				return &hostevidence.Evidence{Source: "codex_rollout.v1"}, http.Header{"X-Workflow-Host-Credential": {"private-token"}}, nil
			}
			result, err := client.Complete(t.Context(), CompleteInput{SessionID: "run", ExecutionID: "attempt", ExecutionHandle: "handle", ExecutorRef: "worker", Outcome: "succeeded"})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || (result.EvidenceUnavailable != "") == available || strings.Contains(result.EvidenceUnavailable, "PRIVATE") {
				t.Fatalf("incorrect completion evidence result: %+v calls=%d", result, calls)
			}
		})
	}
}

func TestCommittedReceiptSurvivesAssessmentAndStateOutage(t *testing.T) {
	for _, control := range []bool{false, true} {
		t.Run(fmt.Sprint(control), func(t *testing.T) {
			calls := 0
			client := readinessClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, ":complete") {
					calls++
					data := map[string]any{"receipt": map[string]any{"command_id": "complete:attempt", "execution_id": "attempt"}, "execution_id": "attempt", "attempt_status": "succeeded", "assessment_error": "assessor unavailable"}
					if control {
						data["control"] = map[string]any{"continuation": "continue", "admission": map[string]any{"can_begin": true}}
					}
					_ = json.NewEncoder(w).Encode(data)
				} else {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			result, err := client.Complete(t.Context(), CompleteInput{SessionID: "run", ExecutionID: "attempt", ExecutionHandle: "handle", Outcome: "succeeded"})
			if err != nil || calls != 1 || result.Receipt == nil || !result.StateUnavailable || result.StateError == "" || result.AssessmentError == "" {
				t.Fatalf("lost receipt/errors: %+v %v calls=%d", result, err, calls)
			}
			if result.Control != nil || result.State.Control != nil {
				t.Fatal("unavailable current state advertised stale admission")
			}
		})
	}
}
