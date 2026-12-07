package assistantbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lazymind/agentconnector/internal/agentcatalog"
	"lazymind/agentconnector/internal/chatagent"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/coreapi"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/executorpolicy"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workflowhost"
)

func (s *Server) dshConnection(w http.ResponseWriter, r *http.Request) (workflowhost.Pairing, connectorconfig.Config, *coreapi.Client, bool) {
	pair, api, ok := s.workflowHost(w, r)
	if !ok {
		return pair, connectorconfig.Config{}, nil, false
	}
	if pair.Provider != workflowhost.DSHProvider {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "DSH pairing required"})
		return pair, connectorconfig.Config{}, nil, false
	}
	home := s.store.Directory()
	cfg, err := connectorconfig.Load(connectorconfig.Path(home, pair.Provider, pair.Profile))
	if err != nil || !cfg.Controlled || cfg.Provider != pair.Provider || cfg.Profile != pair.Profile || cfg.Home != home || filepath.Base(cfg.PairingFile) != pair.ConnectorID+".json" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "DSH connection unavailable"})
		return pair, cfg, nil, false
	}
	return pair, cfg, api, true
}

const dshSessionCatalogPath = "/external-chat/providers/" + workflowhost.DSHProvider + "/sessions:sync"

// Desktop can change policy from another process while a plugin upload is in flight.
func lockDSHCatalog(ctx context.Context, home string) (func(), error) {
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	return localfile.LockContext(ctx, filepath.Join(home, "dsh-session-catalog.lock"))
}

func disableDSHHistory(ctx context.Context, api *coreapi.Client) error {
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return api.DoJSON(requestCtx, http.MethodPost, dshSessionCatalogPath, map[string]bool{"session_access_enabled": false}, nil)
}

// Clear imported history visibility even when the DSH application is closed.
func SetExecutorEnabled(ctx context.Context, policy *executorpolicy.Store, store *credentials.Store, provider string, enabled bool) (executorpolicy.Status, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider != workflowhost.DSHProvider {
		return policy.SetEnabled(provider, enabled)
	}
	unlock, err := lockDSHCatalog(ctx, store.Directory())
	if err != nil {
		return executorpolicy.Status{}, err
	}
	defer unlock()
	status, err := policy.SetEnabled(provider, enabled)
	if err != nil || enabled {
		return status, err
	}
	api, err := coreapi.New(store)
	if err != nil {
		return status, err
	}
	return status, disableDSHHistory(ctx, api)
}

// Bind each native transcript to the authenticated pairing and configured machine.
func (s *Server) handleDSHConversation(w http.ResponseWriter, r *http.Request) {
	pair, cfg, api, ok := s.dshConnection(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		since, err := s.policy.EnabledSince(pair.Provider)
		if err != nil {
			writeError(w, err)
			return
		}
		var revision string
		if !since.IsZero() {
			revision = since.UTC().Format(time.RFC3339Nano)
		}
		writeJSON(w, http.StatusOK, map[string]string{"revision": revision})
		return
	}
	var input struct {
		chatagent.NativeSession
		SessionAccessEnabled *bool    `json:"session_access_enabled"`
		CanResume            bool     `json:"can_resume"`
		CWD                  string   `json:"cwd"`
		VisibleThreadIDs     []string `json:"visible_thread_ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 30<<20)).Decode(&input) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid native conversation"})
		return
	}
	unlock, err := lockDSHCatalog(r.Context(), s.store.Directory())
	if err != nil {
		writeError(w, err)
		return
	}
	defer unlock()
	enabled, err := s.policy.Enabled(pair.Provider)
	if err != nil {
		writeError(w, err)
		return
	}
	if input.SessionAccessEnabled != nil && !*input.SessionAccessEnabled {
		if enabled {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "DSH execution is enabled"})
			return
		}
		if err := disableDSHHistory(r.Context(), api); err != nil {
			workflowHostError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"session_access_enabled": false})
		return
	}
	if !enabled {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": dshExecutionDisabled})
		return
	}
	if input.VisibleThreadIDs != nil && input.ThreadID == "" {
		relayWorkflowHost(w, r, api, http.MethodPost, dshSessionCatalogPath, map[string]any{"host_id": cfg.HostID, "visible_thread_ids": input.VisibleThreadIDs}, nil)
		return
	}
	if input.ThreadID == "" || len(input.Turns) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid native conversation"})
		return
	}
	input.ProjectKey, input.ProjectName = agentcatalog.ProjectPath(pair.Provider, input.CWD, "")
	if input.ProjectKey == "" {
		input.ProjectKey, input.ProjectName = agentcatalog.Project(pair.Provider, "default", "DeepSeek Harness")
	}
	// Only the paired bridge supplies the execution address, including for legacy imports.
	input.ExecutionHostID = ""
	if input.CanResume {
		input.ExecutionHostID = pair.ConnectorID
	}
	input.TurnCount = len(input.Turns)
	relayWorkflowHost(w, r, api, http.MethodPost, dshSessionCatalogPath, map[string]any{"host_id": cfg.HostID, "sessions": []chatagent.NativeSession{input.NativeSession}}, nil)
}
