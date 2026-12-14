package assistantbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/localfile"
)

// Pre-v13 brokers reject shutdown. Only release a previously recorded owner
// through their authenticated interface. Never use this path for direct services.
func migrateLegacy(ctx context.Context, client ClientOptions, stopping bool) (bool, error) {
	if current, err := connectorconfig.ReadBridgeEndpoint(client.Home); err == nil && current.Broker == "" {
		return false, nil
	}
	root, err := connectorconfig.RootHome(client.Home)
	if err != nil {
		return false, err
	}
	if developerScope() == "local" && filepath.Base(root) == connectorconfig.LocalBridgeProfile {
		prior := filepath.Dir(root)
		if owned, err := connectorconfig.DesktopBridgeRecordedInRoot(prior); err != nil {
			return false, err
		} else if owned {
			if _, err := releaseLegacy(ctx, prior, client, stopping, true); err != nil {
				return false, err
			}
		}
	}
	handled, err := releaseLegacy(ctx, root, client, stopping, false)
	if err != nil || handled || client.Home == root {
		return handled, err
	}
	// A broker stopped through a sibling may have left its child receipt.
	unlock, err := lockBridge(ctx, client.Home)
	if err != nil {
		return false, err
	}
	defer unlock()
	if old, err := connectorconfig.ReadBridgeEndpoint(client.Home); err == nil && old.Broker != "" && listenerAbsent(endpointAddress(old)) {
		return true, connectorconfig.RemoveBridgeEndpoint(client.Home)
	}
	return false, nil
}

func releaseLegacy(ctx context.Context, root string, client ClientOptions, stopping, previous bool) (bool, error) {
	endpoint, err := connectorconfig.ReadBridgeEndpoint(root)
	if errors.Is(err, os.ErrNotExist) || err == nil && endpoint.Broker == "" {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	unlock, err := localfile.LockContext(ctx, filepath.Join(root, "bridge-start.lock"))
	if err != nil {
		return false, err
	}
	defer unlock()
	current, err := connectorconfig.ReadBridgeEndpoint(root)
	if errors.Is(err, os.ErrNotExist) || err == nil && current.Broker == "" {
		return false, nil
	}
	if err != nil || current.Broker != endpoint.Broker {
		return false, errors.New("Assistant Bridge changed during migration; retry startup")
	}

	var owners map[string]ClientOptions
	body, err := os.ReadFile(filepath.Join(root, "bridge-clients.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil {
		if err := json.Unmarshal(body, &owners); err != nil {
			return false, err
		}
	}
	owner, known := owners[client.ID]
	if !known && (previous || stopping) {
		return true, nil
	}
	target, _ := url.Parse(current.Broker)
	if !listenerAbsent(target.Host) {
		oldRoot, err := connectorconfig.RootHome(owner.Home)
		if !known || owner.ID != client.ID || strings.HasPrefix(owner.ID, "browser:") ||
			err != nil || oldRoot != root || owner.Home != client.Home && (owner.ServerURL != "" || developerScope() != "local") {
			return false, errors.New("another deployment owns the previous Assistant Bridge; stop it with its original checkout")
		}
		status, err := Health(ctx, target.Host)
		version, _ := status["version"].(string)
		if err != nil || status["service"] != bridgeProduct || status["scope"] != developerScope() ||
			status["home"] != root || status["platform"] != runtime.GOOS || status["isolated"] != false ||
			status["upgrade_pending"] == true || (version != "v9" && version != "v10" && version != "v11" && version != "v12") {
			return false, errors.New("cannot verify the previous Assistant Bridge; stop it with its original checkout")
		}
		token, err := os.ReadFile(filepath.Join(root, "bridge-control.token"))
		if err != nil || len(token) != 64 {
			return false, errors.New("cannot authenticate previous Assistant Bridge release")
		}
		// Old Local start omitted --server-url. Its browser could therefore
		// belong to a separate credential directory under the same root.
		identity, _ := connectorconfig.OriginIdentity(client.ServerURL)
		browserID := "browser:" + identity
		browser, found := owners[browserID]
		ownBrowser := found && identity != "" && browser.ID == browserID && browser.Home == client.Home
		if previous && found && browser.ID == browserID && identity != "" {
			origin, err := connectorconfig.EnvironmentIdentity(browser.Home)
			parent, parentErr := connectorconfig.RootHome(browser.Home)
			ownBrowser = err == nil && parentErr == nil && origin == identity && parent == root
		}
		for id, other := range owners {
			if !stopping && id != client.ID && !(strings.HasPrefix(id, "browser:") &&
				(other.Home == owner.Home || id == browserID && ownBrowser)) {
				return false, errors.New("stop other deployments using the previous Assistant Bridge before upgrading")
			}
		}
		if ownBrowser && browser.Home != owner.Home {
			if _, err := releasePreviousClient(ctx, current.Broker, string(token), browser); err != nil {
				return false, err
			}
		}
		running, err := releasePreviousClient(ctx, current.Broker, string(token), owner)
		if err != nil {
			return false, err
		}
		if running {
			if stopping {
				return true, nil
			}
			return false, errors.New("previous Assistant Bridge is still in use")
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		pid, _ := status["pid"].(float64)
		for !listenerAbsent(target.Host) || pid > 0 && !ownerExited(int(pid)) {
			select {
			case <-wait.Done():
				return false, fmt.Errorf("waiting for previous Assistant Bridge: %w", wait.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	for _, home := range []string{client.Home, root} {
		if home != root && previous {
			continue
		}
		if old, err := connectorconfig.ReadBridgeEndpoint(home); err == nil && old.Broker == current.Broker {
			address, _ := url.Parse(old.URL)
			if !listenerAbsent(address.Host) {
				return false, errors.New("previous Assistant Bridge listener is still active")
			}
			if err := connectorconfig.RemoveBridgeEndpoint(home); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func releasePreviousClient(ctx context.Context, base, token string, client ClientOptions) (bool, error) {
	body, _ := json.Marshal(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+"/v1/clients/release", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set(managementHeader, token)
	var result struct{ Running *bool }
	if err := connectorconfig.DoBridgeRequest(req, &result); err != nil {
		return false, err
	}
	if result.Running == nil {
		return false, errors.New("previous Assistant Bridge did not confirm release")
	}
	return *result.Running, nil
}
