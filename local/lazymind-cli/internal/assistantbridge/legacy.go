package assistantbridge

import (
	"context"
	"net/url"
	"path/filepath"
	"runtime"

	"lazymind/agentconnector/internal/connectorconfig"
)

// Observe known old receipts only. Their ports may have been reused after shutdown.
func checkLegacyBridges(ctx context.Context, home string, record connectorconfig.BridgeEndpoint) error {
	if legacyBridgeActive(ctx, home, record) {
		return errStopFromOriginalEnvironment
	}
	if developerScope() == "local" {
		// Old Compose receipts omitted the project and cannot identify this deployment.
		roots, err := connectorconfig.DeveloperLegacyHomes(home)
		if err != nil {
			return err
		}
		for _, root := range roots {
			desktop, err := connectorconfig.DesktopBridgeRecorded(root)
			if err != nil {
				return err
			}
			if desktop {
				continue
			}
			saved, err := readEndpoint(root)
			if err == nil && legacyBridgeActive(ctx, root, saved) {
				return errStopFromOriginalEnvironment
			}
		}
	}
	return ctx.Err()
}

func legacyBridgeActive(ctx context.Context, home string, endpoint connectorconfig.BridgeEndpoint) bool {
	if endpoint.Broker == "" {
		return false
	}
	broker, _ := url.Parse(endpoint.Broker)
	child := endpointAddress(endpoint)
	root, _ := connectorconfig.RootHome(home)
	for _, address := range []string{broker.Host, child} {
		status, err := Health(ctx, address)
		if err == nil && status["service"] == bridgeProduct && status["scope"] == developerScope() &&
			status["platform"] == runtime.GOOS && (status["version"] == "v12" || status["version"] == "v13") {
			if reported, _ := status["home"].(string); reported == home || reported != "" && reported == root {
				return true
			} else if filepath.Dir(reported) == filepath.Join(home, "environments") {
				root, _ := connectorconfig.RootHome(reported)
				if root == home {
					return true
				}
			}
		}
		if broker.Host == child {
			break
		}
	}
	return false
}
