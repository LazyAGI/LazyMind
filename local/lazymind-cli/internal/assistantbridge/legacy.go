package assistantbridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/desktopsetup"
)

// Legacy records are observations only. A stopped service can leave an endpoint
// or client registry behind, and an unrelated service may have reused its port.
func checkLegacyBridges(ctx context.Context, client ClientOptions, requested string) error {
	homes := []string{client.Home}
	local := developerScope() == "local"
	// Local has known historical roots. Historical Compose records do not
	// identify their project, so check only the selected Compose home.
	if local {
		legacyHomes, err := connectorconfig.DeveloperLegacyHomes(client.Home)
		if err != nil {
			return err
		}
		homes = append(homes, legacyHomes...)
	}
	for _, home := range homes {
		if home != client.Home {
			desktopOwned, err := connectorconfig.DesktopBridgeRecorded(home)
			if err != nil {
				return err
			}
			if desktopOwned {
				continue
			}
		}
		record, err := connectorconfig.ReadBridgeEndpoint(home)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			if home == client.Home {
				return err
			}
			continue
		}
		if record.Broker != "" {
			broker, _ := url.Parse(record.Broker)
			root, err := connectorconfig.RootHome(home)
			if err != nil {
				return err
			}
			if legacyListener(ctx, endpointAddress(record), home) ||
				(broker.Host != endpointAddress(record) || root != home) && legacyListener(ctx, broker.Host, root) {
				return errStopFromOriginalEnvironment
			}
		} else if home != client.Home && record.Scope == developerScope() && !ownerExited(record.PID) &&
			legacyListener(ctx, endpointAddress(record), home) {
			return errStopFromOriginalEnvironment
		}
		// A #1101 Local child could be listening even if its broker crashed
		// before saving the child registration.
		if local && mayHaveLegacyBuilds(home) {
			addresses := bridgeAddresses("", "")
			if requested != "" {
				addresses = append(addresses, requested)
			}
			for _, address := range addresses {
				if legacyListener(ctx, address, home) {
					return fmt.Errorf("a previous Assistant Bridge listens at %s: %w", address, errStopFromOriginalEnvironment)
				}
			}
		}
	}
	return ctx.Err()
}

func legacyListener(ctx context.Context, address, home string) bool {
	if listenerAbsent(address) {
		return false
	}
	status, err := Health(ctx, address)
	if err == nil {
		switch status["version"] {
		case "v12", "v13", "v14":
			if status["service"] == bridgeProduct && status["scope"] == developerScope() && status["platform"] == runtime.GOOS {
				serviceHome, _ := status["home"].(string)
				if serviceHome == home {
					return true
				}
				if filepath.Dir(serviceHome) != filepath.Join(home, "environments") {
					return false
				}
				root, _ := connectorconfig.RootHome(serviceHome)
				return root == home
			}
		}
		return false
	}
	_, port, _ := net.SplitHostPort(address)
	number, _ := strconv.Atoi(port)
	return legacyImage(home, desktopsetup.LoopbackListenerExecutable(ctx, number))
}

func legacyImage(home, path string) bool {
	if path == "" {
		return false
	}
	stage, err := filepath.EvalSymlinks(filepath.Join(home, "bridge", "bin"))
	if err != nil {
		return false
	}
	image, err := filepath.EvalSymlinks(path)
	return err == nil && filepath.Dir(filepath.Dir(image)) == stage && validBridgeBuild(filepath.Base(filepath.Dir(image)))
}
