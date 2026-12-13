package mcpbridge

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"

	"lazymind/agentconnector/internal/hostevidence"
	"lazymind/agentconnector/internal/workflowmcp"
)

func (b *Bridge) codexExecutionEvidence(ctx context.Context, input workflowmcp.CompleteInput) (*hostevidence.Evidence, http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pair, err := b.codexPairing()
	if err != nil {
		return nil, nil, err
	}
	var state struct {
		Control struct {
			Binding struct {
				Provider string `json:"provider"`
				Driver   string `json:"driver_session_id"`
				Bound    bool   `json:"bound"`
			} `json:"binding"`
		} `json:"control"`
	}
	// Evidence needs only the authoritative binding. Rendering the full panel
	// projection here needlessly consumes the bounded collection budget.
	if err := b.api.DoJSON(ctx, http.MethodGet, "/workflow-sessions/"+url.PathEscape(input.SessionID)+"/control?view=control", nil, &state); err != nil {
		log.Printf("workflow host evidence: binding lookup failed (%T)", err)
		return nil, nil, err
	}
	if !state.Control.Binding.Bound || state.Control.Binding.Provider != "codex" {
		return nil, nil, errors.New("native evidence requires this run's paired Codex host")
	}
	e, err := hostevidence.ReadCodex(ctx, pair.Profile, state.Control.Binding.Driver, input.ExecutorRef, input.SessionID, input.ExecutionID)
	if err != nil {
		log.Printf("workflow host evidence: trace verification failed: %v", err)
		return nil, nil, err
	}
	return e, http.Header{"X-Workflow-Connector-Id": {pair.ConnectorID}, "X-Workflow-Host-Credential": {pair.Token}}, nil
}
