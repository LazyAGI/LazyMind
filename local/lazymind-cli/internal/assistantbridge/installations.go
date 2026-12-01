package assistantbridge

import (
	"context"
	"fmt"
	"os"

	"lazymind/agentconnector/internal/adapters/codex"
	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/mcpbridge"
)

// ReconcileInstallations publishes the current installation once at startup,
// then runs the separate Codex configuration repair.
func ReconcileInstallations(ctx context.Context) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := agentexec.LazyMindHome()
	if err != nil {
		return err
	}
	if _, err := connectorlauncher.Publish(ctx, home, self); err != nil {
		return err
	}
	store, err := credentials.NewStore(home, "")
	if err != nil {
		return err
	}
	bridge, err := mcpbridge.New(store)
	if err != nil {
		return err
	}

	adapter, err := codex.NewWithContext(ctx, "", self, bridge)
	if err == nil {
		err = adapter.Reconcile(ctx)
	}
	if err != nil {
		return fmt.Errorf("codex: %w", err)
	}
	return nil
}
