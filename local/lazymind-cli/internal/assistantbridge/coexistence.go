package assistantbridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/desktopsetup"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workflowconnector"
)

const bridgeProtocol = "v12"
const localBridgeChildProtocol = "v13"
const bridgeProduct = "lazymind-assistant-bridge"
const managementHeader = "X-LazyMind-Bridge-Control"
const foregroundLauncherJobEnv = "LAZYMIND_CONNECTOR_LAUNCHER_JOB"
const bridgeUpgradeEnv = "LAZYMIND_BRIDGE_UPGRADE_PENDING"

type ClientOptions struct {
	ID        string `json:"id"`
	Home      string `json:"home"`
	OwnerPID  int    `json:"owner_pid,omitempty"`
	ServerURL string `json:"server_url,omitempty"`
}

type sharedBridge struct {
	mu             sync.Mutex
	server         *Server
	root           string
	token          string
	clients        map[string]ClientOptions
	children       map[string]bridgeChild
	stopping       bool
	upgradePending atomic.Bool
}

type bridgeChild struct {
	url      string
	pid      int
	launchID string // Recorded for children started by the upgrade candidate.
}

func currentClient(options ClientOptions) (ClientOptions, string, error) {
	home, err := connectorconfig.DeveloperBridgeHome()
	if err != nil {
		return options, "", err
	}
	root, err := connectorconfig.RootHome(home)
	if err != nil {
		return options, "", err
	}
	if options.ServerURL != "" {
		identity, err := connectorconfig.OriginIdentity(options.ServerURL)
		if err != nil {
			return options, "", err
		}
		home, err = connectorconfig.EnvironmentHome(root, identity)
		if err != nil {
			return options, "", err
		}
	}
	options.Home = home
	if options.ID == "" {
		if owner := os.Getenv("LAZYMIND_DESKTOP_OWNER_PID"); owner != "" {
			options.OwnerPID, err = strconv.Atoi(owner)
			if err != nil || options.OwnerPID <= 0 {
				return options, "", errors.New("invalid Desktop owner PID")
			}
			options.ID = "desktop:" + owner + ":" + os.Getenv("LAZYMIND_RUNTIME_OWNER_TOKEN")
		} else {
			options.ID = "manual:" + home
		}
	}
	if options.ServerURL == "" && options.OwnerPID > 0 && os.Getenv("LAZYMIND_RUNTIME_PROFILE") == "desktop" {
		options.ServerURL = os.Getenv("LAZYMIND_DESKTOP_OWNER_ORIGIN")
		if options.ServerURL != "" && !localOrigin(options.ServerURL) {
			return options, "", errors.New("invalid Desktop Assistant Bridge origin")
		}
	}
	return options, root, nil
}

func bridgeControlToken(root string) (string, error) {
	path := filepath.Join(root, "bridge-control.token")
	body, err := os.ReadFile(path)
	if err == nil {
		if len(body) != 64 {
			return "", errors.New("invalid Assistant Bridge control token")
		}
		return string(body), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	if err := localfile.Write(path, []byte(token), 0600); err != nil {
		return "", err
	}
	return token, nil
}

// Immutable copies let an application upgrade leave an in-use shared daemon intact.
func stageBridgeExecutable(root string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	source, err := os.Open(self)
	if err != nil {
		return "", err
	}
	defer source.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, source); err != nil {
		return "", err
	}
	sidecars, err := workflowconnector.ReadPackage(self)
	if err != nil {
		log.Printf("Workflow Connector source package: %v", err)
	}
	hash.Write([]byte(sidecars.Identity()))
	path := filepath.Join(root, "bridge", "bin", hex.EncodeToString(hash.Sum(nil)), filepath.Base(self))
	if err := sidecars.Stage(path); err != nil {
		log.Printf("Workflow Connector staged package: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".bridge-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	if _, err := io.Copy(temp, source); err != nil {
		_ = temp.Close()
		return "", err
	}
	if err := temp.Chmod(0700); err != nil {
		_ = temp.Close()
		return "", err
	}
	if err := temp.Close(); err != nil {
		return "", err
	}
	if err := localfile.Replace(temp.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func developerScope() string {
	switch os.Getenv("LAZYMIND_RUNTIME_PROFILE") {
	case connectorconfig.ComposeBridgeProfile:
		return "compose"
	case "bridge":
		if os.Getenv("LAZYMIND_BRIDGE_SCOPE") == "compose" {
			return "compose"
		}
	}
	return "local"
}

func bridgeEnvironment(home string, isolated bool) []string {
	env := []string{}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if key == connectorconfig.EnvironmentKey || key == "LAZYMIND_HOME" || key == "LAZYMIND_RUNTIME_PROFILE" || key == "LAZYMIND_RUNTIME_ROOT" || key == "LAZYMIND_RUNTIME_OWNER_TOKEN" ||
			key == "LAZYMIND_BRIDGE_ISOLATED" || key == "LAZYMIND_BRIDGE_SCOPE" || strings.EqualFold(key, bridgeUpgradeEnv) || strings.EqualFold(key, foregroundLauncherJobEnv) || strings.HasPrefix(key, "LAZYMIND_AGENT_") ||
			strings.HasPrefix(key, "LAZYMIND_WORKFLOW_") || strings.HasPrefix(key, "LAZYMIND_DESKTOP_OWNER_") {
			continue
		}
		env = append(env, item)
	}
	return append(env, "LAZYMIND_HOME="+home, "LAZYMIND_RUNTIME_PROFILE=bridge",
		"LAZYMIND_BRIDGE_ISOLATED="+strconv.FormatBool(isolated), "LAZYMIND_BRIDGE_SCOPE="+developerScope())
}

func bridgeMatchesScope(status map[string]any, home string, isolated bool) bool {
	return status["service"] == bridgeProduct &&
		status["home"] == home && status["isolated"] == isolated && status["platform"] == runtime.GOOS
}

func compatibleBridge(status map[string]any, home string, isolated bool) bool {
	scope := developerScope()
	return status["version"] == bridgeVersion(scope, isolated) && status["scope"] == scope && bridgeMatchesScope(status, home, isolated)
}

func bridgeVersion(scope string, isolated bool) string {
	if scope == "local" && isolated {
		// Earlier Local brokers must not adopt or stop replacement children.
		return localBridgeChildProtocol
	}
	return bridgeProtocol
}

func currentDeveloperBridge(status map[string]any, home string, isolated bool) bool {
	return compatibleBridge(status, home, isolated) &&
		(developerScope() != "local" || status["desktop_owned_home"] == false)
}

func usesBridgeExecutable(status map[string]any, executable string) bool {
	running, _ := status["executable"].(string)
	if running == executable {
		return true
	}
	actual, err := os.Stat(running)
	if err != nil {
		return false
	}
	expected, err := os.Stat(executable)
	return err == nil && os.SameFile(actual, expected)
}

func DeveloperHealth(ctx context.Context, address string) (map[string]any, error) {
	home, err := connectorconfig.DeveloperBridgeHome()
	if err != nil {
		return nil, err
	}
	root, err := connectorconfig.RootHome(home)
	if err != nil {
		return nil, err
	}
	status, err := Health(ctx, address)
	if err != nil {
		return nil, err
	}
	if status["scope"] != developerScope() ||
		(!bridgeMatchesScope(status, root, false) && !bridgeMatchesScope(status, home, root != home)) {
		return nil, errors.New("Assistant Bridge endpoint belongs to a different deployment")
	}
	return status, nil
}

func releasableBridge(status map[string]any, home string) bool {
	// Older scoped brokers still support authenticated deployment release.
	version := status["version"]
	return (version == bridgeProtocol || version == "v11" || version == "v10" || version == "v9") && bridgeMatchesScope(status, home, false)
}

func launchBridge(ctx context.Context, executable, home, address string, isolated bool) (map[string]any, error) {
	return launchBridgeProcess(ctx, executable, home, address, isolated, "", func(status map[string]any) bool {
		return currentDeveloperBridge(status, home, isolated)
	})
}

func launchBridgeProcess(ctx context.Context, executable, home, address string, isolated bool, upgrade string, ready func(map[string]any) bool) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	logPath := filepath.Join(home, "logs", "assistant-bridge.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0700); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	command := exec.Command(executable, "assistant", "serve", "--listen", address)
	command.Dir = home
	command.Env = bridgeEnvironment(home, isolated)
	var launchID string
	if upgrade != "" {
		launchID = rand.Text()
		command.Env = append(command.Env, bridgeUpgradeEnv+"="+upgrade+"/"+launchID)
	}
	command.SysProcAttr = detachedProcessAttributes()
	command.Stdout, command.Stderr = log, log
	done, kill, err := startBridgeProcess(command)
	if err != nil {
		return nil, err
	}
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for {
		if status, err := Health(ctx, address); err == nil && usesBridgeExecutable(status, executable) && ready(status) &&
			(upgrade == "" && status["upgrade_pending"] != true ||
				upgrade != "" && status["upgrade_pending"] == true && status["upgrade_launch"] == launchID) {
			return status, nil
		}
		select {
		case err := <-done:
			return nil, fmt.Errorf("Assistant Bridge exited (%v); inspect %s", err, logPath)
		case <-ctx.Done():
			kill()
			return nil, ctx.Err()
		case <-timeout.C:
			kill()
			return nil, fmt.Errorf("Assistant Bridge startup timed out; inspect %s", logPath)
		case <-ticker.C:
		}
	}
}

func StartWithClient(ctx context.Context, address string, options ClientOptions) (map[string]any, error) {
	client, root, err := currentClient(options)
	if err != nil {
		return nil, err
	}
	if desktop, err := connectorconfig.DesktopBridgeRecorded(client.Home); err != nil {
		return nil, err
	} else if desktop {
		return nil, errors.New("LazyMind Desktop owns this connector home; use a separate LAZYMIND_HOME for the developer Bridge")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	unlock, err := localfile.LockContext(ctx, filepath.Join(root, "bridge-start.lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()
	token, err := bridgeControlToken(root)
	if err != nil {
		return nil, err
	}
	var executable string
	if developerScope() == "local" {
		executable, err = stageBridgeExecutable(root)
		if err != nil {
			return nil, err
		}
	}
	candidates := []string{}
	var registeredAddress string
	if record, err := connectorconfig.ReadBridgeEndpoint(root); err == nil {
		u, _ := url.Parse(record.Broker)
		registeredAddress = u.Host
		candidates = append(candidates, registeredAddress)
	}
	// A context endpoint is never used as the shared broker's listening address.
	if record, err := connectorconfig.ReadBridgeEndpoint(client.Home); err == nil && record.URL == "http://"+address {
		u, _ := url.Parse(record.Broker)
		address = u.Host
	}
	if address == "" {
		address = DefaultAddress
	}
	if err := connectorconfig.ValidateURL("LAZYMIND_ASSISTANT_BRIDGE_URL", "http://"+address); err != nil {
		return nil, err
	}
	candidates = append(candidates, address)
	explicitCandidates := len(candidates)
	local := developerScope() == "local"
	fallback := address == DefaultAddress || strings.HasPrefix(address, "127.0.0.1:1909")
	if local {
		for _, candidate := range candidates {
			if literal := ipv4LoopbackAlias(candidate); literal != "" {
				candidates = append(candidates, literal)
			}
		}
	}
	if fallback || local {
		candidates = append(candidates, standardBridgeAddresses()...)
	}
	seen := map[string]bool{}
	var available []string
	var selected string
	var status, legacy map[string]any
	type bridgeInstance struct {
		address string
		status  map[string]any
	}
	var localInstances []bridgeInstance
	localPIDs := map[string]float64{}
	for index, candidate := range candidates {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		current, err := Health(ctx, candidate)
		if err != nil {
			if local && unresponsiveStagedLocalBridge(ctx, root, candidate) {
				return nil, fmt.Errorf("cannot verify startup: a staged Local Assistant Bridge still listens at %s without a usable health response", candidate)
			}
			if index < explicitCandidates || fallback {
				available = append(available, candidate)
			}
			continue
		}
		if selected == "" && current["upgrade_pending"] != true && currentDeveloperBridge(current, root, false) &&
			(executable == "" || usesBridgeExecutable(current, executable)) &&
			(!local || candidate == registeredAddress || verifiedLocalListener(ctx, candidate, root, current)) {
			selected, status = candidate, current
			if !local {
				break
			}
		}
		if local && current["scope"] == "local" && bridgeMatchesScope(current, root, false) {
			localInstances = append(localInstances, bridgeInstance{candidate, current})
			localPIDs[candidate], _ = current["pid"].(float64)
			if candidate == registeredAddress && releasableBridge(current, root) {
				legacy = current
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Reuse the registered port when restarting an owned broker. Existing
	// connectors keep their home and only reconnect to its refreshed endpoint.
	if selected == "" && legacy != nil {
		selected = registeredAddress
	}
	chosen := status
	if chosen == nil {
		chosen = legacy
	}
	retireDisplaced := func(previousClients map[string]ClientOptions) error {
		var retirementErr error
		restoreClients := false
		for _, instance := range localInstances {
			if instance.address == selected {
				continue
			}
			// The same broker can be reachable under localhost and its literal address.
			pid, _ := instance.status["pid"].(float64)
			if pid > 0 && (chosen["pid"] == pid || localPIDs[ipv4LoopbackAlias(instance.address)] == pid) {
				continue
			}
			restoreClients = status != nil
			if err := releaseDisplacedLocalBridge(ctx, instance.address, root, token, client, instance.status, previousClients); err != nil {
				retirementErr = fmt.Errorf("Local Assistant Bridge at %s blocks startup: %w", instance.address, err)
				break
			}
		}
		if restoreClients {
			// Legacy release can write the shared registry. Republish the selected
			// broker's live registrations even if the peer retained other clients.
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			err := manageBridge(restoreCtx, selected, token, "persist-clients", client, nil)
			cancel()
			if err != nil {
				retirementErr = errors.Join(retirementErr, fmt.Errorf("persist active Local Bridge clients: %w", err))
			}
		}
		return retirementErr
	}
	if selected == "" {
		for _, candidate := range available {
			listener, err := net.Listen("tcp", candidate)
			if err == nil {
				_ = listener.Close()
				selected = candidate
				break
			}
		}
	}
	if selected == "" {
		return nil, errors.New("Assistant Bridge unavailable: no usable loopback address")
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	provision := func() {
		if err := workflowconnector.Provision(ctx, client.Home, self, true); err != nil {
			log.Printf("Workflow Connector package: %v", err)
		}
	}
	replaced := status == nil && legacy != nil
	if !replaced {
		if err := retireDisplaced(nil); err != nil {
			return nil, err
		}
		provision()
	}
	if status == nil {
		if executable == "" {
			executable, err = stageBridgeExecutable(root)
			if err != nil {
				return nil, err
			}
		}
		if replaced {
			status, err = replaceLocalBridge(ctx, executable, selected, root, token, client, legacy, retireDisplaced)
		} else {
			status, err = launchBridge(ctx, executable, root, selected, false)
		}
		if err != nil {
			return nil, err
		}
		if replaced {
			// Keep the current package selection if replacing the Bridge fails.
			provision()
		}
	}
	if !replaced {
		if err := registerBridgeClient(ctx, selected, root, token, client, status); err != nil {
			return nil, err
		}
	}
	if local {
		if err := retirePreviousLocalHome(ctx, root, client); err != nil {
			log.Printf("Previous Local Assistant Bridge was preserved: %v", err)
		}
	}
	return status, nil
}

func ipv4LoopbackAlias(address string) string {
	host, port, err := net.SplitHostPort(address)
	if err == nil && strings.EqualFold(host, "localhost") {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return ""
}

func releaseDisplacedLocalBridge(ctx context.Context, address, root, token string, client ClientOptions, previous map[string]any, previousClients map[string]ClientOptions) error {
	if !releasableBridge(previous, root) || previous["upgrade_pending"] == true {
		return errors.New("the existing instance must be stopped by its owner before continuing")
	}
	if !verifiedLocalListener(ctx, address, root, previous) {
		return errors.New("the listener's Local Bridge ownership could not be verified")
	}
	// A legacy broker's private, in-memory leases may differ from the file
	// already written by the replacement. Legacy release also deletes every
	// browser lease sharing the requested home. Only the default Local home
	// has no browser origin of its own, so displaced origin-scoped brokers
	// must be stopped through their original owner.
	identity, err := connectorconfig.EnvironmentIdentity(client.Home)
	if err != nil || client.ServerURL != "" || identity != "desktop" {
		return errors.New("could not verify the displaced instance's same-home browser registrations; stop it through its original owner")
	}
	registered, err := readBridgeClients(root)
	if err != nil {
		return err
	}
	for id, item := range registered {
		if item.Home == client.Home && strings.HasPrefix(id, "browser:") {
			return errors.New("could not verify the displaced instance's same-home browser registrations; stop it through its original owner")
		}
	}
	saved, ok := registered[client.ID]
	if !ok {
		// Replacing the published broker can clear the shared file before
		// we retire its displaced peer. Keep that verified snapshot.
		saved, ok = previousClients[client.ID]
	}
	if !ok || saved.ID != client.ID || saved.Home != client.Home {
		return errors.New("could not verify a recoverable Local registration for the displaced instance; stop it through its original owner")
	}
	recovery := []ClientOptions{saved}
	// Use the legacy broker's in-memory registration. The endpoint and the
	// on-disk client registry may already describe the replacement.
	released, err := releaseBridgeClient(ctx, address, token, client)
	if err != nil {
		return errors.Join(err, restoreDisplacedRegistrations(ctx, address, root, token, previous, recovery))
	}
	if !released.Running {
		return waitBridgeStopped(ctx, address, root, previous)
	}
	if !released.Released {
		return errors.New("the existing instance has no matching Local registration")
	}
	retirementErr := errors.New("the existing instance still has clients")
	if released.RemainingClients != nil && *released.RemainingClients == 1 {
		// A successful release persists the old process's live registration
		// map. Only attempt to release this deployment's own browser origin.
		clients, err := readBridgeClients(root)
		identity, _ := connectorconfig.OriginIdentity(localClientOrigin(client))
		if browser, ok := clients["browser:"+identity]; err == nil && identity != "" && ok && len(clients) == 1 {
			recovery = append(recovery, browser)
			result, err := releaseBridgeClient(ctx, address, token, browser)
			if err != nil {
				retirementErr = errors.Join(retirementErr, err)
			} else if !result.Running {
				return waitBridgeStopped(ctx, address, root, previous)
			}
		}
	}
	return errors.Join(retirementErr, restoreDisplacedRegistrations(ctx, address, root, token, previous, recovery))
}

func restoreDisplacedRegistrations(ctx context.Context, address, root, token string, previous map[string]any, clients []ClientOptions) error {
	if len(clients) == 0 {
		return nil
	}
	pid, _ := previous["pid"].(float64)
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if current, err := Health(restoreCtx, address); err != nil || current["pid"] != pid ||
		!verifiedLocalListener(restoreCtx, address, root, current) {
		return errors.New("could not verify the existing instance to restore its Local registrations")
	}
	var restoreErr error
	for _, client := range clients {
		restoreErr = errors.Join(restoreErr, manageBridge(restoreCtx, address, token, "acquire", client, nil))
	}
	return restoreErr
}

func verifiedLocalListener(ctx context.Context, address, root string, status map[string]any) bool {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return false
	}
	pid, _ := status["pid"].(float64)
	port, _ := strconv.Atoi(portText)
	executable, err := previousBridgeExecutable(root, status)
	return err == nil && pid > 0 && desktopsetup.ListenerProcessMatches(ctx, executable, int(pid), port)
}

func unresponsiveStagedLocalBridge(ctx context.Context, root, address string) bool {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" || listenerAbsent(address) {
		return false
	}
	port, _ := strconv.Atoi(portText)
	image := desktopsetup.LoopbackListenerExecutable(ctx, port)
	_, err = previousBridgeExecutable(root, map[string]any{"executable": image})
	return err == nil
}

func standardBridgeAddresses() []string {
	addresses := make([]string, 0, 10)
	for port := 19091; port <= 19100; port++ {
		addresses = append(addresses, "127.0.0.1:"+strconv.Itoa(port))
	}
	return addresses
}

func localClientOrigin(client ClientOptions) string {
	if client.ServerURL != "" {
		return client.ServerURL
	}
	if strings.HasPrefix(client.ID, "local:") {
		portText := client.ID[strings.LastIndexByte(client.ID, ':')+1:]
		if port, err := strconv.Atoi(portText); err == nil && port > 0 && port <= 65535 {
			return "http://127.0.0.1:" + portText
		}
	}
	return ""
}

func registerBridgeClient(ctx context.Context, address, root, token string, client ClientOptions, status map[string]any) error {
	var registered struct {
		URL    string `json:"url"`
		Broker string `json:"broker,omitempty"`
	}
	if err := manageBridge(ctx, address, token, "acquire", client, &registered); err != nil {
		return err
	}
	broker := registered.Broker
	if broker == "" {
		broker = "http://" + address
	}
	endpoint := connectorconfig.BridgeEndpoint{URL: registered.URL, Broker: broker}
	if err := connectorconfig.WriteBridgeEndpoint(client.Home, endpoint); err != nil {
		return err
	}
	if client.Home != root {
		if err := connectorconfig.WriteBridgeEndpoint(root, connectorconfig.BridgeEndpoint{URL: broker, Broker: broker}); err != nil {
			return err
		}
	}
	status["bridge_url"] = registered.URL
	return nil
}

func previousBridgeExecutable(root string, status map[string]any) (string, error) {
	reported, _ := status["executable"].(string)
	stage, err := filepath.EvalSymlinks(filepath.Join(root, "bridge", "bin"))
	if err != nil {
		return "", err
	}
	executable, err := filepath.EvalSymlinks(reported)
	if err != nil {
		return "", errors.New("the previous Local Bridge executable could not be located")
	}
	relative, err := filepath.Rel(stage, executable)
	parts := strings.Split(relative, string(filepath.Separator))
	if err != nil || len(parts) != 2 || len(parts[0]) != sha256.Size*2 {
		return "", errors.New("the previous Local Bridge executable was not staged by this installation")
	}
	if _, err := hex.DecodeString(parts[0]); err != nil {
		return "", errors.New("the previous Local Bridge executable was not staged by this installation")
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("the previous staged Local Bridge executable is unavailable")
	}
	return executable, nil
}

func replaceLocalBridge(ctx context.Context, executable, address, root, token string, client ClientOptions, legacy map[string]any, retireDisplaced func(map[string]ClientOptions) error) (map[string]any, error) {
	previous, err := previousBridgeExecutable(root, legacy)
	if err != nil {
		return nil, fmt.Errorf("upgrade Local Assistant Bridge: %w", err)
	}
	clients, upgradeErr := retireLocalBridge(ctx, address, root, token, client, legacy)
	if upgradeErr != nil && clients == nil {
		return nil, fmt.Errorf("upgrade Local Assistant Bridge: %w", upgradeErr)
	}
	var status map[string]any
	if upgradeErr == nil {
		upgradeErr = retireDisplaced(clients)
	}
	if upgradeErr == nil {
		status, upgradeErr = launchBridgeProcess(ctx, executable, root, address, false, "true", func(status map[string]any) bool {
			return currentDeveloperBridge(status, root, false)
		})
	}
	upgrade := ClientOptions{ID: client.ID, Home: root}
	if pid, ok := status["pid"].(float64); ok {
		upgrade.OwnerPID = int(pid)
	}
	if upgradeErr == nil {
		upgradeErr = registerBridgeClient(ctx, address, root, token, client, status)
	}
	if upgradeErr == nil {
		upgradeErr = manageBridge(ctx, address, token, "commit-upgrade", upgrade, nil)
		if upgradeErr == nil {
			delete(status, "upgrade_pending")
			return status, nil
		}
	}
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()
	if status != nil {
		current, err := Health(restoreCtx, address)
		if err == nil && current["pid"] == status["pid"] && currentDeveloperBridge(current, root, false) && current["upgrade_pending"] != true {
			delete(status, "upgrade_pending")
			return status, nil // The commit succeeded even though its reply was lost.
		}
		abortErr := manageBridge(restoreCtx, address, token, "abort-upgrade", upgrade, nil)
		if err := waitBridgeStopped(restoreCtx, address, root, status); err != nil {
			return nil, errors.Join(upgradeErr, abortErr, fmt.Errorf("cannot restore previous Bridge: %w", err))
		}
	}
	if err := restoreLocalBridge(restoreCtx, previous, address, root, token, clients, legacy["version"]); err != nil {
		return nil, errors.Join(upgradeErr, fmt.Errorf("cannot restore previous Bridge: %w", err))
	}
	return nil, fmt.Errorf("Local Assistant Bridge upgrade failed; the previous instance was restored: %w", upgradeErr)
}

func restoreLocalBridge(ctx context.Context, executable, address, root, token string, clients map[string]ClientOptions, version any) error {
	body, err := json.Marshal(clients)
	if err != nil {
		return err
	}
	if err := localfile.Write(filepath.Join(root, "bridge-clients.json"), body, 0600); err != nil {
		return err
	}
	if !listenerAbsent(address) {
		for port := 19091; port <= 19100; port++ {
			candidate := fmt.Sprintf("127.0.0.1:%d", port)
			if listenerAbsent(candidate) {
				address = candidate
				break
			}
		}
	}
	status, err := launchBridgeProcess(ctx, executable, root, address, false, "", func(status map[string]any) bool {
		return status["scope"] == "local" && status["version"] == version && bridgeMatchesScope(status, root, false)
	})
	if err != nil {
		return err
	}
	for _, client := range clients {
		if err := registerBridgeClient(ctx, address, root, token, client, status); err != nil {
			return err
		}
	}
	return nil
}

func retireLocalBridge(ctx context.Context, address, root, token string, client ClientOptions, status map[string]any) (map[string]ClientOptions, error) {
	clients, err := readBridgeClients(root)
	if err != nil {
		return nil, err
	}
	owner, ok := clients[client.ID]
	if !ok || owner.ID != client.ID {
		return nil, errors.New("the running service has no matching Local client registration")
	}
	ownerRoot, err := connectorconfig.RootHome(owner.Home)
	if err != nil || ownerRoot != root {
		return nil, errors.New("the previous Local registration belongs to a different connector directory")
	}
	identity, _ := connectorconfig.OriginIdentity(localClientOrigin(client))
	var browsers []ClientOptions
	for id, registered := range clients {
		if id == owner.ID {
			continue
		}
		if id != registered.ID || !strings.HasPrefix(id, "browser:") ||
			(registered.Home != owner.Home && (identity == "" || id != "browser:"+identity)) {
			return nil, errors.New("the running service still has clients outside this Local deployment")
		}
		browsers = append(browsers, registered)
	}
	var releaseErr error
	for _, browser := range browsers {
		if releaseErr = manageBridge(ctx, address, token, "release", browser, nil); releaseErr != nil {
			break
		}
	}
	if releaseErr == nil {
		var released ClientRelease
		released, releaseErr = releaseBridgeClient(ctx, address, token, owner)
		if releaseErr == nil && released.Running {
			releaseErr = errors.New("the running service acquired another client during upgrade")
		}
	}
	if releaseErr != nil {
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		current, probeErr := Health(restoreCtx, address)
		if probeErr == nil && bridgeMatchesScope(current, root, false) && current["scope"] == "local" &&
			current["pid"] == status["pid"] && current["executable"] == status["executable"] {
			var restoreErr error
			for _, registration := range append([]ClientOptions{owner}, browsers...) {
				restoreErr = errors.Join(restoreErr, manageBridge(restoreCtx, address, token, "acquire", registration, nil))
			}
			if restoreErr == nil {
				return nil, releaseErr
			}
			releaseErr = errors.Join(releaseErr, fmt.Errorf("restore the Local registrations: %w", restoreErr))
		}
		if stopErr := waitBridgeStopped(context.WithoutCancel(ctx), address, root, status); stopErr != nil {
			return nil, errors.Join(releaseErr, stopErr)
		}
		return clients, releaseErr
	}
	if err := waitBridgeStopped(context.WithoutCancel(ctx), address, root, status); err != nil {
		return nil, err
	}
	return clients, nil
}

// Desktop can claim the original directory between two Local launches. The new
// directory is already live at this point and only this Local client may retire
// the previous broker through its own receipt and control token.
func retirePreviousLocalHome(ctx context.Context, root string, client ClientOptions) error {
	if filepath.Base(root) != connectorconfig.LocalBridgeProfile {
		return nil
	}
	previous := filepath.Dir(root)
	owned, err := connectorconfig.DesktopBridgeRecordedInRoot(previous)
	if err != nil || !owned {
		return err
	}
	unlock, err := localfile.LockContext(ctx, filepath.Join(previous, "bridge-start.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	clients, err := readBridgeClients(previous)
	if err != nil {
		return err
	}
	if _, ok := clients[client.ID]; !ok {
		return nil
	}
	endpoint, err := connectorconfig.ReadBridgeEndpoint(previous)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	u, _ := url.Parse(endpoint.Broker)
	status, err := Health(ctx, u.Host)
	if err != nil || status["scope"] != "local" || !releasableBridge(status, previous) {
		return nil
	}
	token, err := bridgeControlToken(previous)
	if err != nil {
		return err
	}
	clients, err = retireLocalBridge(ctx, u.Host, previous, token, client, status)
	if clients != nil {
		return nil // This old home was retired after the new home was published.
	}
	return err
}

func manageBridge(ctx context.Context, address, token, action string, client ClientOptions, output any) error {
	body, _ := json.Marshal(client)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/v1/clients/"+action, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set(managementHeader, token)
	response, err := bridgeHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("Assistant Bridge %s failed (HTTP %d): %s", action, response.StatusCode, strings.TrimSpace(string(body)))
	}
	if output != nil {
		return decodeBridgeResponse(response.Body, output)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(response.Body, 8192))
	return err
}

type ClientRelease struct {
	OK               bool `json:"ok"`
	Released         bool `json:"released"`
	Running          bool `json:"running"`
	RemainingClients *int `json:"remaining_clients,omitempty"`
}

func releaseBridgeClient(ctx context.Context, address, token string, client ClientOptions) (ClientRelease, error) {
	var response struct {
		Running          *bool `json:"running"`
		RemainingClients *int  `json:"remaining_clients"`
	}
	if err := manageBridge(ctx, address, token, "release", client, &response); err != nil {
		return ClientRelease{}, err
	}
	if response.Running == nil {
		return ClientRelease{}, errors.New("Assistant Bridge did not report whether it is still running")
	}
	return ClientRelease{
		OK: true, Running: *response.Running, RemainingClients: response.RemainingClients,
		// A running legacy broker omits the count when it did not recognize the client.
		Released: !*response.Running || response.RemainingClients != nil,
	}, nil
}

func ReleaseClient(ctx context.Context, options ClientOptions) error {
	_, err := ReleaseClientStatus(ctx, options)
	return err
}

func ReleaseClientStatus(ctx context.Context, options ClientOptions) (ClientRelease, error) {
	inactive := ClientRelease{OK: true}
	client, root, err := currentClient(options)
	if err != nil {
		return ClientRelease{}, err
	}
	endpoint, err := connectorconfig.ReadBridgeEndpoint(root)
	if errors.Is(err, os.ErrNotExist) {
		return verifyLocalBridgeRelease(ctx, root, "", 0, inactive)
	}
	if err != nil {
		return ClientRelease{}, err
	}
	u, _ := url.Parse(endpoint.Broker)
	status, err := Health(ctx, u.Host)
	if err != nil {
		if listenerAbsent(u.Host) {
			return verifyLocalBridgeRelease(ctx, root, u.Host, 0, inactive)
		}
		return ClientRelease{}, fmt.Errorf("cannot verify Assistant Bridge before release; service was preserved: %w", err)
	}
	if !releasableBridge(status, root) {
		return ClientRelease{}, errors.New("existing Assistant Bridge is not managed by this installation; it was preserved")
	}
	token, err := bridgeControlToken(root)
	if err != nil {
		return ClientRelease{}, err
	}
	released, err := releaseBridgeClient(ctx, u.Host, token, client)
	if err != nil {
		return ClientRelease{}, err
	}
	if !released.Running {
		if err := waitBridgeStopped(ctx, u.Host, root, status); err != nil {
			return ClientRelease{}, err
		}
	}
	pid, _ := status["pid"].(float64)
	return verifyLocalBridgeRelease(ctx, root, u.Host, pid, released)
}

func verifyLocalBridgeRelease(ctx context.Context, root, published string, publishedPID float64, result ClientRelease) (ClientRelease, error) {
	if developerScope() != "local" {
		return result, nil
	}
	for _, address := range standardBridgeAddresses() {
		if address == published {
			continue
		}
		status, err := Health(ctx, address)
		if err != nil && unresponsiveStagedLocalBridge(ctx, root, address) {
			return result, fmt.Errorf("cannot verify shutdown: a staged Local Assistant Bridge still listens at %s without a usable health response", address)
		}
		pid, _ := status["pid"].(float64)
		if err == nil && status["scope"] == "local" && bridgeMatchesScope(status, root, false) &&
			(publishedPID == 0 || pid != publishedPID) {
			return result, fmt.Errorf("another Local Assistant Bridge still listens at %s; rerun startup to reconcile it or stop it through its owner", address)
		}
	}
	return result, ctx.Err()
}

func waitBridgeStopped(ctx context.Context, address, root string, status map[string]any) error {
	pid, _ := status["pid"].(float64)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		if status, err := Health(ctx, address); (err != nil || !releasableBridge(status, root)) &&
			(pid > 0 && ownerExited(int(pid)) || pid <= 0 && listenerAbsent(address)) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("Assistant Bridge shutdown timed out; inspect the bridge log")
		case <-ticker.C:
		}
	}
}

func readBridgeClients(root string) (map[string]ClientOptions, error) {
	body, err := os.ReadFile(filepath.Join(root, "bridge-clients.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]ClientOptions{}, nil
	}
	if err != nil {
		return nil, err
	}
	var clients map[string]ClientOptions
	if err := json.Unmarshal(body, &clients); err != nil {
		return nil, err
	}
	if clients == nil {
		return nil, errors.New("invalid Assistant Bridge client registry")
	}
	return clients, nil
}

func newSharedBridge(server *Server) (*sharedBridge, error) {
	root := server.store.Directory()
	token, err := bridgeControlToken(root)
	if err != nil {
		return nil, err
	}
	clients, err := readBridgeClients(root)
	if err != nil {
		return nil, err
	}
	shared := &sharedBridge{server: server, root: root, token: token, clients: clients, children: map[string]bridgeChild{}}
	if server.upgradeLaunch != "" {
		shared.upgradePending.Store(true)
		return shared, nil // An upgrade can only abort children it launches.
	}
	for _, client := range clients {
		if endpoint, err := connectorconfig.ReadBridgeEndpoint(client.Home); err == nil && client.Home != root {
			shared.children[client.Home] = bridgeChild{url: endpoint.URL}
		}
	}
	return shared, nil
}

func (b *sharedBridge) saveClients() error {
	body, err := json.Marshal(b.clients)
	if err != nil {
		return err
	}
	return localfile.Write(filepath.Join(b.root, "bridge-clients.json"), body, 0600)
}

func (b *sharedBridge) watchOwners(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	pendingCleanup := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if b.upgradePending.Load() {
			continue
		}
		b.mu.Lock()
		removed := map[string]bool{}
		for id, client := range b.clients {
			if client.OwnerPID > 0 && ownerExited(client.OwnerPID) {
				delete(b.clients, id)
				removed[client.Home] = true
			}
		}
		if len(removed) > 0 {
			pendingCleanup = true
			for _, client := range b.clients {
				if !strings.HasPrefix(client.ID, "browser:") {
					delete(removed, client.Home)
				}
			}
			for id, client := range b.clients {
				if strings.HasPrefix(id, "browser:") && removed[client.Home] {
					delete(b.clients, id)
				}
			}
		}
		if pendingCleanup && b.saveClients() == nil {
			pendingCleanup = false
			if len(b.clients) == 0 && !b.stopping {
				shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if b.stopChildren(shutdownCtx) == nil {
					b.stopping = true
					if b.server.stop != nil {
						b.server.stop()
					}
				} else {
					pendingCleanup = true
				}
				cancel()
			}
		}
		b.mu.Unlock()
	}
}

func (b *sharedBridge) endpoint(ctx context.Context, home string) (string, error) {
	if home == b.root {
		return "http://" + b.server.address, nil
	}
	root, err := connectorconfig.RootHome(home)
	if err != nil || root != b.root {
		return "", errors.New("environment does not belong to this bridge")
	}
	previous := b.children[home]
	upgrading := b.upgradePending.Load()
	var savedEndpoint connectorconfig.BridgeEndpoint
	if !upgrading {
		savedEndpoint, _ = connectorconfig.ReadBridgeEndpoint(home)
		if savedEndpoint.URL != "" && savedEndpoint.URL != previous.url {
			previous = bridgeChild{url: savedEndpoint.URL}
		}
	}
	if previous.url != "" {
		u, _ := url.Parse(previous.url)
		if status, err := Health(ctx, u.Host); err == nil && compatibleBridge(status, home, true) &&
			(previous.pid == 0 || status["pid"] == float64(previous.pid) && status["upgrade_launch"] == previous.launchID) &&
			(status["upgrade_pending"] == true) == upgrading {
			// A Local broker holds the root lifetime lock, and legacy brokers
			// cannot own a child with the new Local child protocol. A verified
			// child can therefore survive a move to another broker port.
			broker := "http://" + b.server.address
			if !upgrading && b.server.scope == "local" && savedEndpoint.Broker != broker {
				endpoint := connectorconfig.BridgeEndpoint{URL: previous.url, Broker: broker}
				if err := connectorconfig.WriteBridgeEndpoint(home, endpoint); err != nil {
					return "", err
				}
			}
			b.children[home] = previous
			return previous.url, nil
		}
		if upgrading {
			return "", errors.New("pending environment Bridge could not be verified")
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := listener.Addr().String()
	_ = listener.Close()
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	var upgrade string
	if upgrading {
		upgrade = strconv.Itoa(os.Getpid()) + "@" + b.server.address + "@" + b.server.upgradeLaunch
	}
	status, err := launchBridgeProcess(ctx, executable, home, address, true, upgrade, func(status map[string]any) bool {
		return currentDeveloperBridge(status, home, true)
	})
	if err != nil {
		return "", err
	}
	endpoint := connectorconfig.BridgeEndpoint{URL: "http://" + address, Broker: "http://" + b.server.address}
	child := bridgeChild{url: endpoint.URL}
	if upgrading {
		pid, _ := status["pid"].(float64)
		child.pid = int(pid)
		child.launchID, _ = status["upgrade_launch"].(string)
		b.children[home] = child // Abort must drain this child even if publishing its endpoint fails.
	}
	if err := connectorconfig.WriteBridgeEndpoint(home, endpoint); err != nil {
		return "", err
	}
	b.children[home] = child
	return endpoint.URL, nil
}

func (b *sharedBridge) handleManagement(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Origin") != "" ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get(managementHeader)), []byte(b.token)) != 1 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Assistant Bridge lifecycle credentials required"})
		return
	}
	var client ClientOptions
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&client) != nil || client.ID == "" || len(client.ID) > 1024 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bridge client"})
		return
	}
	root, err := connectorconfig.RootHome(client.Home)
	if err != nil || root != b.root {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "unknown bridge environment"})
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopping {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "bridge is stopping; retry startup"})
		return
	}
	switch r.URL.Path {
	case "/v1/clients/persist-clients":
		if b.server.scope != "local" || b.upgradePending.Load() {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Local Assistant Bridge is not active"})
			return
		}
		if err := b.saveClients(); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case "/v1/clients/commit-upgrade", "/v1/clients/abort-upgrade":
		if !b.upgradePending.Load() || client.OwnerPID != os.Getpid() {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "no matching Assistant Bridge upgrade"})
			return
		}
		if r.URL.Path == "/v1/clients/commit-upgrade" {
			if _, ok := b.clients[client.ID]; !ok {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "upgrade client has not been registered"})
				return
			}
			b.upgradePending.Store(false)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
		defer cancel()
		if err := b.stopChildren(ctx); err != nil {
			writeError(w, err)
			return
		}
		b.stopping = true
		b.server.respondAndStop(w, map[string]any{"ok": true})
	case "/v1/clients/acquire":
		if old, ok := b.clients[client.ID]; ok && old.Home != client.Home {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "client is already bound to another deployment"})
			return
		}
		endpoint, err := b.endpoint(r.Context(), client.Home)
		if err != nil {
			writeError(w, err)
			return
		}
		b.clients[client.ID] = client
		if err := b.saveClients(); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"url": endpoint, "broker": "http://" + b.server.address})
	case "/v1/clients/release":
		if _, ok := b.clients[client.ID]; !ok {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": true})
			return
		}
		if existing, ok := b.clients[client.ID]; ok && existing.Home != client.Home {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "bridge client ownership mismatch"})
			return
		}
		before := maps.Clone(b.clients)
		delete(b.clients, client.ID)
		// Browser leases belong to the deployment being explicitly stopped, not to other deployments.
		for id, consumer := range b.clients {
			if (strings.HasPrefix(id, "browser:") && consumer.Home == client.Home) || (consumer.OwnerPID > 0 && ownerExited(consumer.OwnerPID)) {
				delete(b.clients, id)
			}
		}
		if err := b.saveClients(); err != nil {
			b.clients = before
			writeError(w, err)
			return
		}
		if len(b.clients) == 0 {
			if err := b.stopChildren(r.Context()); err != nil {
				b.clients = before
				writeError(w, errors.Join(err, b.saveClients()))
				return
			}
			b.stopping = true
			b.server.respondAndStop(w, map[string]any{"ok": true, "running": false, "remaining_clients": 0})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": true, "remaining_clients": len(b.clients)})
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown lifecycle action"})
	}
}

func (b *sharedBridge) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/clients/") {
			b.handleManagement(w, r)
			return
		}
		if r.URL.Path == "/v1/shutdown" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "shared bridge requires releasing this deployment's client; other deployments may still be using it"})
			return
		}
		origin := r.Header.Get("Origin")
		if b.upgradePending.Load() && r.URL.Path != "/v1/health" && r.Method != http.MethodOptions {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Assistant Bridge upgrade is not committed"})
			return
		}
		if origin == "" || r.Method == http.MethodOptions || r.URL.Path == "/v1/health" {
			next.ServeHTTP(w, r)
			return
		}
		identity, err := connectorconfig.OriginIdentity(origin)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid LazyMind origin"})
			return
		}
		b.mu.Lock()
		if b.stopping {
			b.mu.Unlock()
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "bridge is stopping; retry startup"})
			return
		}
		home, err := b.browserHome(identity)
		if err != nil {
			b.mu.Unlock()
			writeError(w, err)
			return
		}
		endpoint, err := b.endpoint(r.Context(), home)
		if err == nil {
			b.clients["browser:"+identity] = ClientOptions{ID: "browser:" + identity, Home: home, ServerURL: origin}
			err = b.saveClients()
		}
		b.mu.Unlock()
		if err != nil {
			writeError(w, err)
			return
		}
		if home == b.root {
			next.ServeHTTP(w, r)
			return
		}
		target, _ := url.Parse(endpoint)
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.ModifyResponse = func(response *http.Response) error {
			// The broker's browser middleware already wrote these headers.
			response.Header.Del("Access-Control-Allow-Origin")
			response.Header.Del("Access-Control-Allow-Headers")
			response.Header.Del("Access-Control-Allow-Methods")
			return nil
		}
		proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "this environment's Assistant Bridge is unavailable; retry to reconnect"})
		}
		proxy.ServeHTTP(w, r)
	})
}

// The caller holds b.mu. Browser requests may reuse an active registration, but
// never establish ownership of a Desktop environment from saved credentials.
func (b *sharedBridge) browserHome(identity string) (string, error) {
	if home, err := registeredBrowserHome(b.clients, identity); home != "" || err != nil {
		return home, err
	}
	if b.server.scope == "compose" {
		return "", errors.New("this browser origin has no Compose Assistant Bridge registration")
	}
	return connectorconfig.EnvironmentHome(b.root, identity)
}

func registeredBrowserHome(clients map[string]ClientOptions, identity string) (string, error) {
	var home string
	for _, client := range clients {
		if client.ServerURL == "" || strings.HasPrefix(client.ID, "browser:") {
			continue
		}
		configured, err := connectorconfig.OriginIdentity(client.ServerURL)
		if err != nil || configured != identity || (client.OwnerPID > 0 && ownerExited(client.OwnerPID)) {
			continue
		}
		if home != "" && home != client.Home {
			return "", errors.New("multiple LazyMind deployments registered this browser origin")
		}
		home = client.Home
	}
	return home, nil
}

func (s *Server) validLifecycleRequest(r *http.Request) bool {
	if r.Header.Get("Origin") != "" {
		return false
	}
	root, err := connectorconfig.RootHome(s.store.Directory())
	if err != nil {
		return false
	}
	token, err := bridgeControlToken(root)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get(managementHeader)), []byte(token)) == 1
}

func (b *sharedBridge) stopChildren(ctx context.Context) error {
	for home, child := range b.children {
		if child.pid > 0 && ownerExited(child.pid) {
			continue
		}
		u, err := url.Parse(child.url)
		if err != nil {
			return err
		}
		status, err := Health(ctx, u.Host)
		if child.pid > 0 {
			if err == nil && compatibleBridge(status, home, true) &&
				status["pid"] == float64(child.pid) && status["upgrade_launch"] == child.launchID {
				// Verify identity again inside the recipient, in case the
				// process changed after the health check.
				shutdown := child.url + "/v1/shutdown/" + strconv.Itoa(child.pid) + "/" + child.launchID
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, shutdown, nil)
				if err != nil {
					return err
				}
				req.Header.Set(managementHeader, b.token)
				if resp, err := bridgeHTTPClient.Do(req); err == nil {
					_ = resp.Body.Close()
				}
			}
			if err := waitUpgradeChildStopped(ctx, child.pid); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			if listenerAbsent(u.Host) {
				continue
			}
			return errors.New("cannot verify environment bridge; service was preserved, retry when it responds")
		}
		if !compatibleBridge(status, home, true) {
			return errors.New("environment bridge identity changed; service was preserved")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, child.url+"/v1/shutdown", nil)
		if err != nil {
			return err
		}
		req.Header.Set(managementHeader, b.token)
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			if stopErr := waitBridgeStopped(ctx, u.Host, home, status); stopErr != nil {
				return errors.Join(err, stopErr)
			}
			continue // The child stopped before its response arrived.
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("environment bridge refused shutdown: HTTP %d", resp.StatusCode)
		}
		deadline := time.Now().Add(5 * time.Second)
		pid, _ := status["pid"].(float64)
		for !listenerAbsent(u.Host) || (pid > 0 && !ownerExited(int(pid))) {
			if time.Now().After(deadline) {
				return errors.New("environment bridge shutdown timed out")
			}
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return nil
}

func waitUpgradeChildStopped(ctx context.Context, pid int) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !ownerExited(pid) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("upgrade environment Bridge did not stop")
		case <-ticker.C:
		}
	}
	return nil
}

func listenerAbsent(address string) bool {
	connection, err := net.DialTimeout("tcp", address, 300*time.Millisecond)
	if err == nil {
		_ = connection.Close()
		return false
	}
	return errors.Is(err, connectionRefused)
}

func (s *Server) originMatchesEnvironment(origin string) bool {
	if s.scope == "desktop" {
		expected, err := connectorconfig.OriginIdentity(origin)
		return err == nil && s.desktopOrigin == expected
	}
	identity, err := connectorconfig.EnvironmentIdentity(s.store.Directory())
	if err != nil {
		return false
	}
	expected, err := connectorconfig.OriginIdentity(origin)
	if err != nil {
		return false
	}
	if identity == "desktop" {
		root, err := connectorconfig.RootHome(s.store.Directory())
		if err != nil {
			return false
		}
		clients, err := readBridgeClients(root)
		if err != nil {
			return false
		}
		home, err := registeredBrowserHome(clients, expected)
		return err == nil && home == s.store.Directory()
	}
	return expected == identity
}
