package assistantbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/desktopsetup"
	"lazymind/agentconnector/internal/localfile"
)

// The old broker owned all environments below root. Only a verified explicit
// registration can authorize a release. Browser traffic never calls this path.
func migrateLegacy(ctx context.Context, client ClientOptions, stopping bool, requested ...string) (*ClientRelease, error) {
	root, err := connectorconfig.RootHome(client.Home)
	if err != nil {
		return nil, err
	}
	var prior *ClientRelease
	if developerScope() == "local" && filepath.Base(root) == connectorconfig.LocalBridgeProfile {
		oldRoot := filepath.Dir(root)
		if owned, err := connectorconfig.DesktopBridgeRecordedInRoot(oldRoot); err != nil {
			return nil, err
		} else if owned {
			prior, err = releaseLegacy(ctx, oldRoot, client, stopping, true, requested)
			if err != nil {
				return nil, err
			}
		}
	}
	result, err := releaseLegacy(ctx, root, client, stopping, false, requested)
	if result != nil || err != nil || prior == nil {
		return result, err
	}
	if _, err := connectorconfig.ReadBridgeEndpoint(client.Home); errors.Is(err, os.ErrNotExist) {
		return prior, nil
	}
	return nil, nil
}

func releaseLegacy(ctx context.Context, root string, client ClientOptions, stopping, previous bool, requested []string) (*ClientRelease, error) {
	endpoint, err := connectorconfig.ReadBridgeEndpoint(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	registry := filepath.Join(root, "bridge-clients.json")
	if _, err := os.Stat(registry); endpoint.Broker == "" && errors.Is(err, os.ErrNotExist) {
		// An interrupted old launch can stage a process before saving its registry.
		if developerScope() != "local" || !mayHaveLegacyBuilds(root) {
			return nil, nil
		}
		return nil, checkOtherLegacyListeners(ctx, root, endpoint, requested)
	}
	unlock, err := localfile.LockContext(ctx, filepath.Join(root, "bridge-start.lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := connectorconfig.ReadBridgeEndpoint(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if current.Broker != endpoint.Broker {
		return nil, errors.New("Assistant Bridge changed during migration, retry startup")
	}
	if developerScope() == "local" {
		err = checkOtherLegacyListeners(ctx, root, current, requested)
		if err != nil {
			return nil, err
		}
	}
	child := current
	if !previous && client.Home != root {
		if child, err = connectorconfig.ReadBridgeEndpoint(client.Home); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	base := current.Broker
	if base == "" {
		base = child.Broker
	}
	if base == "" {
		return nil, nil
	}
	var owners map[string]ClientOptions
	if body, err := os.ReadFile(registry); err == nil {
		if err := json.Unmarshal(body, &owners); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	owner, registered := owners[client.ID]
	if !registered && previous {
		return nil, nil
	}
	origin, _ := connectorconfig.OriginIdentity(client.ServerURL)
	browser := owners["browser:"+origin]
	browserOrigin, _ := connectorconfig.OriginIdentity(browser.ServerURL)
	browserHome := browser.Home == client.Home
	if previous && browser.ID != "" {
		identity, _ := connectorconfig.EnvironmentIdentity(browser.Home)
		parent, _ := connectorconfig.RootHome(browser.Home)
		browserHome = identity == origin && parent == root
	}
	ownBrowser := origin != "" && browser.ID == "browser:"+origin && browserOrigin == origin && browserHome
	broker, _ := url.Parse(base)
	active := !listenerAbsent(broker.Host)
	orphan := !previous && child.Broker == base && child.URL != base && !listenerAbsent(endpointAddress(child))
	var brokerHealth map[string]any
	reused := false
	if active {
		brokerHealth, _ = Health(ctx, broker.Host)
		// A crashed Local broker may have lost its port to another program.
		if orphan && developerScope() == "local" && (brokerHealth["service"] != bridgeProduct || brokerHealth["home"] != root) {
			port, _ := strconv.Atoi(broker.Port())
			image := desktopsetup.LoopbackListenerExecutable(ctx, port)
			reused = image != "" && !legacyImage(root, image)
			active = !reused
		}
	}
	result := &ClientRelease{OK: true}
	if active || orphan {
		if active && current.Broker == "" {
			return nil, errors.New("previous Assistant Bridge lost its registration, stop it with its original checkout")
		}
		address, home, health := broker.Host, root, brokerHealth
		if !active {
			address, home = endpointAddress(child), client.Home
			health, _ = Health(ctx, address)
		}
		pid, err := verifyLegacyListener(ctx, address, home, health, !active)
		if err != nil {
			return nil, err
		}
		if !registered && active {
			if len(owners) == 1 && ownBrowser && developerScope() == "local" {
				return nil, errors.New("only a browser registration remains. Restart the old Local checkout with the same connector directory, ports and client ID, then start the new version while the old service is running")
			}
			if stopping {
				return &ClientRelease{OK: true, Running: true}, nil
			}
		}
		ownerRoot, _ := connectorconfig.RootHome(owner.Home)
		ownerOrigin, originErr := connectorconfig.OriginIdentity(owner.ServerURL)
		if !registered || owner.ID != client.ID || ownerRoot != root ||
			owner.ServerURL != "" && (originErr != nil || ownerOrigin != origin) ||
			owner.Home != client.Home && (owner.ServerURL != "" || developerScope() != "local") {
			return nil, errors.New("another deployment owns the previous Assistant Bridge, stop it with its original checkout")
		}
		if !stopping || !active {
			for id, other := range owners {
				sameDeployment := id == client.ID || other.ID == id && strings.HasPrefix(id, "browser:") &&
					(other.Home == owner.Home || ownBrowser && id == browser.ID)
				if !sameDeployment {
					return nil, errors.New("stop other deployments using the previous Assistant Bridge before upgrading")
				}
			}
		}
		token, err := os.ReadFile(filepath.Join(root, "bridge-control.token"))
		if err != nil || len(token) != 64 {
			return nil, errors.New("cannot authenticate previous Assistant Bridge release")
		}
		if active {
			clients := []ClientOptions{owner}
			if ownBrowser && browser.Home != owner.Home {
				// Old Local could register the browser in a separate home.
				clients = []ClientOptions{browser, owner}
			}
			result, err = releaseLegacyClients(ctx, base, string(token), clients)
			if err != nil {
				return nil, err
			}
		} else {
			if err := requestShutdown(ctx, strings.TrimSuffix(child.URL, "/")+"/v1/shutdown", string(token)); err != nil {
				return nil, fmt.Errorf("previous Assistant Bridge child did not confirm shutdown: %w", err)
			}
			result.Released = true
		}
		if result.Running && !stopping {
			return nil, errors.New("previous Assistant Bridge is still in use")
		}
		if result.Running {
			return result, nil
		}
		if err := waitForBridgeExit(ctx, pid, address, 5*time.Second); err != nil {
			return nil, fmt.Errorf("waiting for previous Assistant Bridge: %w", err)
		}
	}
	for _, home := range []string{client.Home, root} {
		if home != root && previous {
			continue
		}
		if old, err := connectorconfig.ReadBridgeEndpoint(home); err == nil && old.Broker == base {
			if !(reused && home == root && old.URL == base) && !listenerAbsent(endpointAddress(old)) {
				return nil, errors.New("previous Assistant Bridge listener is still active")
			}
			if err := connectorconfig.RemoveBridgeEndpoint(home); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func verifyLegacyListener(ctx context.Context, address, home string, status map[string]any, isolated bool) (int, error) {
	version := status["version"]
	if version != "v12" && !isolated || isolated && (version != "v13" || developerScope() != "local") {
		return 0, errors.New("unsupported previous Assistant Bridge protocol, stop it with its original checkout")
	}
	if status["service"] != bridgeProduct || status["scope"] != developerScope() ||
		status["home"] != home || status["platform"] != runtime.GOOS || status["isolated"] != isolated ||
		status["upgrade_pending"] == true {
		return 0, errors.New("cannot verify the previous Assistant Bridge, stop it with its original checkout")
	}
	pid, _ := status["pid"].(float64)
	if !isolated {
		return int(pid), nil
	}
	// #1101 children need OS proof that this socket belongs to the staged process.
	root, err := connectorconfig.RootHome(home)
	executable, _ := status["executable"].(string)
	_, port, _ := net.SplitHostPort(address)
	number, _ := strconv.Atoi(port)
	if err != nil || pid <= 0 || pid != float64(int(pid)) || !legacyImage(root, executable) ||
		!desktopsetup.ListenerProcessMatches(ctx, executable, int(pid), number) {
		return 0, errors.New("cannot verify the previous Assistant Bridge process, stop it with its original checkout")
	}
	return int(pid), nil
}

func releaseLegacyClients(ctx context.Context, base, token string, clients []ClientOptions) (*ClientRelease, error) {
	result := &ClientRelease{OK: true}
	for _, client := range clients {
		body, _ := json.Marshal(client)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+"/v1/clients/release", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set(managementHeader, token)
		var answer struct {
			Running   *bool `json:"running"`
			Remaining *int  `json:"remaining_clients"`
		}
		if err := connectorconfig.DoBridgeRequest(req, &answer); err != nil {
			return nil, err
		}
		if answer.Running == nil {
			return nil, errors.New("previous Assistant Bridge did not confirm release")
		}
		result.Running, result.RemainingClients = *answer.Running, answer.Remaining
		result.Released = !result.Running || answer.Remaining != nil
		if !result.Running {
			break
		}
	}
	return result, nil
}

func legacyImage(root, path string) bool {
	stage, err := filepath.EvalSymlinks(filepath.Join(root, "bridge", "bin"))
	if err != nil {
		return false
	}
	image, err := filepath.EvalSymlinks(path)
	return err == nil && filepath.Dir(filepath.Dir(image)) == stage && validBridgeBuild(filepath.Base(filepath.Dir(image)))
}

// A displaced broker may own different clients from those in the published
// registry. Stop before changing either process when the owner is ambiguous.
func checkOtherLegacyListeners(ctx context.Context, root string, published connectorconfig.BridgeEndpoint, requested []string) error {
	registered, _ := connectorconfig.OriginIdentity(published.Broker)
	current, _ := connectorconfig.OriginIdentity(published.URL)
	for _, address := range append(bridgeAddresses("", ""), requested...) {
		key := "origin:http://" + address
		if address == "" || key == current || key == registered || listenerAbsent(address) {
			continue
		}
		status, err := Health(ctx, address)
		if err != nil {
			_, port, _ := net.SplitHostPort(address)
			number, _ := strconv.Atoi(port)
			if legacyImage(root, desktopsetup.LoopbackListenerExecutable(ctx, number)) {
				return fmt.Errorf("a staged Local Assistant Bridge still listens at %s without a usable health response", address)
			}
			continue
		}
		if status["service"] == bridgeProduct && status["home"] == root && status["scope"] == "local" &&
			status["isolated"] == false && status["platform"] == runtime.GOOS {
			return fmt.Errorf("another Local Assistant Bridge still listens at %s, stop it with its original checkout", address)
		}
	}
	return ctx.Err()
}
