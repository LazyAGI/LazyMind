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
		owned, err := connectorconfig.DesktopBridgeRecordedInRoot(oldRoot)
		if err != nil {
			return nil, err
		}
		if owned {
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
	// Avoid the old root lock and port scan on clean v14 installations.
	registry := filepath.Join(root, "bridge-clients.json")
	endpoint, err := connectorconfig.ReadBridgeEndpoint(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if endpoint.Broker == "" {
		if _, err := os.Stat(registry); errors.Is(err, os.ErrNotExist) {
			// An interrupted old launch may have staged a process before saving its registry.
			if _, err := os.Stat(filepath.Join(root, "bridge", "bin")); developerScope() != "local" || os.IsNotExist(err) {
				return nil, nil
			}
			return nil, checkOtherLegacyListeners(ctx, root, endpoint, requested)
		}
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
		if err := checkOtherLegacyListeners(ctx, root, current, requested); err != nil {
			return nil, err
		}
	}
	child, childErr := connectorconfig.ReadBridgeEndpoint(client.Home)
	if current.Broker == "" && (previous || childErr != nil || child.Broker == "") {
		return nil, nil
	}
	var owners map[string]ClientOptions
	body, err := os.ReadFile(registry)
	if err == nil {
		if err := json.Unmarshal(body, &owners); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	owner, known := owners[client.ID]
	if !known && previous {
		return nil, nil
	}
	base := current.Broker
	if base == "" {
		base = child.Broker
	}
	target, _ := url.Parse(base)
	active := !listenerAbsent(target.Host)
	orphan := !previous && child.Broker == base && child.URL != base && !listenerAbsent(endpointAddress(child))
	// A crashed Local broker may have lost its port to a different program.
	// Only the OS can confirm that the new listener is outside this installation.
	reused := false
	if active && orphan && developerScope() == "local" {
		status, err := Health(ctx, target.Host)
		if err != nil || status["service"] != bridgeProduct || status["home"] != root {
			port, _ := strconv.Atoi(target.Port())
			image := desktopsetup.LoopbackListenerExecutable(ctx, port)
			if image != "" && !legacyImage(root, image) {
				reused, active = true, false
			}
		}
	}
	result := &ClientRelease{OK: true}
	if active || orphan {
		// Never transmit a control token to a listener discovered by port alone.
		if active && current.Broker == "" {
			return nil, errors.New("previous Assistant Bridge lost its registration, stop it with its original checkout")
		}
		if !known && stopping && active {
			// Probe only. An open TCP port does not establish service identity.
			return retireLegacy(ctx, base, root, "", []ClientOptions{})
		}
		oldRoot, err := connectorconfig.RootHome(owner.Home)
		if !known || owner.ID != client.ID || err != nil || oldRoot != root ||
			owner.Home != client.Home && (owner.ServerURL != "" || developerScope() != "local") {
			return nil, errors.New("another deployment owns the previous Assistant Bridge, stop it with its original checkout")
		}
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
			if (!stopping || !active) && id != client.ID && !(strings.HasPrefix(id, "browser:") &&
				(other.Home == owner.Home || id == browserID && ownBrowser)) {
				return nil, errors.New("stop other deployments using the previous Assistant Bridge before upgrading")
			}
		}
		token, err := os.ReadFile(filepath.Join(root, "bridge-control.token"))
		if err != nil || len(token) != 64 {
			return nil, errors.New("cannot authenticate previous Assistant Bridge release")
		}
		if active {
			// Old Local starts could omit --server-url and own a separate browser home.
			clients := []ClientOptions{owner}
			if ownBrowser && browser.Home != owner.Home {
				clients = []ClientOptions{browser, owner}
			}
			result, err = retireLegacy(ctx, base, root, string(token), clients)
		} else {
			result, err = retireLegacy(ctx, child.URL, client.Home, string(token), nil)
		}
		if err != nil {
			return nil, err
		}
		if result.Running {
			if !stopping {
				return nil, errors.New("previous Assistant Bridge is still in use")
			}
			return result, nil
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

func retireLegacy(ctx context.Context, base, home, token string, clients []ClientOptions) (*ClientRelease, error) {
	u, _ := url.Parse(base)
	status, err := Health(ctx, u.Host)
	child := clients == nil
	if err != nil || status["service"] != bridgeProduct || status["scope"] != developerScope() ||
		status["home"] != home || status["platform"] != runtime.GOOS || status["isolated"] != child ||
		status["upgrade_pending"] == true {
		return nil, errors.New("cannot verify the previous Assistant Bridge, stop it with its original checkout")
	}
	pid, _ := status["pid"].(float64)
	result := &ClientRelease{OK: true}
	if child {
		// #1101 Local children can outlive their broker. Require the OS to
		// confirm that the reported staged executable owns this exact socket.
		root, err := connectorconfig.RootHome(home)
		executable, _ := status["executable"].(string)
		port, _ := strconv.Atoi(u.Port())
		if err != nil || developerScope() != "local" || status["version"] != "v13" ||
			!legacyImage(root, executable) || pid <= 0 || !desktopsetup.ListenerProcessMatches(ctx, executable, int(pid), port) {
			return nil, errors.New("previous Assistant Bridge child could not be verified")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/shutdown", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set(managementHeader, token)
		var answer struct{ OK bool }
		if err := connectorconfig.DoBridgeRequest(req, &answer); err != nil || !answer.OK {
			return nil, errors.New("previous Assistant Bridge child did not confirm shutdown")
		}
		result.Released = true
	} else {
		switch status["version"] {
		case "v9", "v10", "v11", "v12":
		default:
			return nil, errors.New("unsupported previous Assistant Bridge protocol")
		}
		if len(clients) == 0 {
			return &ClientRelease{OK: true, Running: true}, nil
		}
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
	}
	if result.Running {
		return result, nil
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for !listenerAbsent(u.Host) || pid > 0 && !ownerExited(int(pid)) {
		select {
		case <-wait.Done():
			return nil, fmt.Errorf("waiting for previous Assistant Bridge: %w", wait.Err())
		case <-time.After(50 * time.Millisecond):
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
