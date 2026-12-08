package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/workflowhost"
)

// Binding occurs within workflow.start, using the same paired connector as
// the CDP connector. Revalidate the account and pairing on every bind.
func (b *Bridge) bindCodexController(ctx context.Context, runID, threadID string) error {
	pair, err := b.codexPairing()
	if err != nil {
		return err
	}
	var result map[string]any
	return b.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(runID)+"/host-binding", map[string]any{
		"connector_id": pair.ConnectorID, "credential": pair.Token, "provider": pair.Provider,
		"driver_session_id": threadID, "cancellation": "session",
	}, &result)
}

func (b *Bridge) codexPairing() (workflowhost.Pairing, error) {
	var empty workflowhost.Pairing
	path := connectorconfig.Value("LAZYMIND_WORKFLOW_PAIRING_FILE")
	if path == "" {
		return empty, errors.New("set LAZYMIND_WORKFLOW_PAIRING_FILE to the CDP connector's pairing file")
	}
	info, err := os.Stat(path)
	if err != nil {
		return empty, err
	}
	// Windows reports synthetic POSIX mode bits; access is governed by the
	// profile's ACL, as with the credential store, not chmod permissions.
	if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return empty, errors.New("Codex pairing must be a private file (0600)")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return empty, err
	}
	var pair workflowhost.Pairing
	if json.Unmarshal(body, &pair) != nil || pair.Provider != "codex" {
		return empty, errors.New("invalid Codex pairing file")
	}
	store, err := credentials.NewStore(b.home, "")
	if err != nil {
		return empty, err
	}
	account, err := store.AccountScope()
	if err != nil {
		return empty, err
	}
	pair, err = workflowhost.Verify(b.home, pair.ConnectorID, pair.Token, account)
	if err != nil {
		return empty, err
	}
	profile := connectorconfig.Value("CODEX_HOME")
	if profile == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return empty, err
		}
		profile = filepath.Join(home, ".codex")
	}
	profile, err = filepath.Abs(profile)
	if err != nil {
		return empty, err
	}
	if pair.Provider != "codex" || pair.Profile != profile {
		return empty, errors.New("pairing does not match this Codex profile")
	}
	return pair, nil
}
