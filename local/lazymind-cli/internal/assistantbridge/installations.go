package assistantbridge

import (
	"context"
	"os"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/connectorlauncher"
)

// PublishLauncher updates the shared target without reading any Agent configuration.
func PublishLauncher(ctx context.Context) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := agentexec.LazyMindHome()
	if err != nil {
		return err
	}
	_, err = connectorlauncher.Publish(ctx, home, self)
	return err
}
