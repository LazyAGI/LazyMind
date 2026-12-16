package assistantbridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/localfile"
)

const bridgeProtocol = connectorconfig.DeveloperProtocol
const bridgeProduct = connectorconfig.BridgeProduct
const managementHeader = "X-LazyMind-Bridge-Control"
const foregroundLauncherJobEnv = "LAZYMIND_CONNECTOR_LAUNCHER_JOB"
const bridgeLaunchEnv = "LAZYMIND_BRIDGE_LAUNCH"

type ClientOptions struct {
	ID           string
	Home         string
	ServerURL    string
	deploymentID string
	verifyOwner  bool
}

type bridgeLaunch struct {
	InstanceID string   `json:"instance_id"`
	BuildID    string   `json:"build_id"`
	Origin     string   `json:"origin"`
	Addresses  []string `json:"addresses"`
	Owner      string   `json:"owner"`
}

func ManagedOwner() string {
	switch os.Getenv("LAZYMIND_RUNTIME_PROFILE") {
	case connectorconfig.LocalBridgeProfile, connectorconfig.ComposeBridgeProfile:
		return os.Getenv("LAZYMIND_ASSISTANT_OWNER_ID")
	}
	return ""
}

func DeveloperSettings(serverURL string) (home, origin string, err error) {
	if serverURL == "" {
		serverURL = os.Getenv("LAZYMIND_ASSISTANT_ORIGIN")
	}
	origin, err = developerOrigin(serverURL)
	if err != nil {
		return "", "", err
	}
	home, err = connectorconfig.DeveloperEnvironmentHome(origin)
	return home, origin, err
}

func currentClient(options ClientOptions) (ClientOptions, error) {
	home, origin, err := DeveloperSettings(options.ServerURL)
	if err != nil {
		return options, err
	}
	options.Home, options.ServerURL = home, origin
	options.deploymentID = connectorconfig.DeploymentID(home)
	if options.ID == "" {
		options.ID = ManagedOwner()
	}
	options.verifyOwner = options.ID != ""
	if len(options.ID) > 1024 || strings.HasPrefix(options.ID, "browser:") ||
		strings.ContainsAny(options.ID, "\x00\r\n") || strings.TrimSpace(options.ID) != options.ID {
		return options, errors.New("invalid Assistant Bridge owner")
	}
	if options.ID == "" {
		options.ID = "manual:" + home
	}
	return options, nil
}

func developerOrigin(origin string) (string, error) {
	if origin == "" {
		return "", nil
	}
	identity, err := connectorconfig.OriginIdentity(origin)
	u, parseErr := url.Parse(strings.TrimPrefix(identity, "origin:"))
	if err != nil || parseErr != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return "", errors.New("Assistant Bridge requires a local LazyMind server origin with a port")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 {
		return "", errors.New("Assistant Bridge requires a local LazyMind server origin with a port")
	}
	return "http://127.0.0.1:" + strconv.Itoa(port), nil
}

func readBridgeControlToken(home string) (string, error) {
	body, err := os.ReadFile(filepath.Join(home, "bridge-control.token"))
	if err != nil {
		return "", err
	}
	if len(body) != 64 {
		return "", errors.New("invalid Assistant Bridge control token")
	}
	return string(body), nil
}

func bridgeControlToken(home string) (string, error) {
	token, err := readBridgeControlToken(home)
	if !errors.Is(err, os.ErrNotExist) {
		return token, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token = hex.EncodeToString(raw)
	if err := localfile.Write(filepath.Join(home, "bridge-control.token"), []byte(token), 0600); err != nil {
		return "", err
	}
	return token, nil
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

func listenerAbsent(address string) bool {
	connection, err := net.DialTimeout("tcp", address, 300*time.Millisecond)
	if err == nil {
		_ = connection.Close()
		return false
	}
	return errors.Is(err, connectionRefused)
}

func bridgeEnvironment(home, origin string) []string {
	env := []string{}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		key = strings.ToUpper(key)
		switch key {
		case connectorconfig.EnvironmentKey, "LAZYMIND_HOME", "LAZYMIND_RUNTIME_PROFILE",
			"LAZYMIND_RUNTIME_ROOT", "LAZYMIND_RUNTIME_OWNER_TOKEN", "LAZYMIND_RUNTIME_STATE_FILE", "LAZYMIND_RUNTIME_RESOURCES_ROOT",
			"LAZYMIND_ASSISTANT_ORIGIN", "LAZYMIND_ASSISTANT_BRIDGE_URL", "LAZYMIND_SERVER_URL",
			foregroundLauncherJobEnv:
			continue
		}
		if strings.HasPrefix(key, "LAZYMIND_BRIDGE_") || strings.HasPrefix(key, "LAZYMIND_AGENT_") ||
			strings.HasPrefix(key, "LAZYMIND_WORKFLOW_") || strings.HasPrefix(key, "LAZYMIND_DESKTOP_OWNER_") {
			continue
		}
		env = append(env, item)
	}
	env = append(env, "LAZYMIND_HOME="+home, "LAZYMIND_RUNTIME_PROFILE=bridge", "LAZYMIND_BRIDGE_SCOPE="+developerScope())
	if origin != "" {
		env = append(env, "LAZYMIND_SERVER_URL="+origin)
	}
	return env
}

func bridgeAddress(address string) (string, error) {
	if address == "" {
		value := connectorconfig.Value("LAZYMIND_ASSISTANT_BRIDGE_URL")
		if value == "" {
			return "", nil
		}
		if err := connectorconfig.ValidateURL("LAZYMIND_ASSISTANT_BRIDGE_URL", value); err != nil {
			return "", err
		}
		u, _ := url.Parse(value)
		address = u.Host
	}
	if err := connectorconfig.ValidateURL("LAZYMIND_ASSISTANT_BRIDGE_URL", "http://"+address); err != nil {
		return "", err
	}
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number <= 0 || number > 65535 {
		return "", errors.New("Assistant Bridge requires a valid loopback port")
	}
	if host == "localhost" {
		host = "127.0.0.1"
	} else {
		host = net.ParseIP(host).String()
	}
	return net.JoinHostPort(host, strconv.Itoa(number)), nil
}

func endpointAddress(endpoint connectorconfig.BridgeEndpoint) string {
	u, _ := url.Parse(endpoint.URL)
	return u.Host
}

func bridgeAddresses(requested, previous string) []string {
	if requested != "" {
		return []string{requested}
	}
	var addresses []string
	if previous != "" {
		addresses = append(addresses, previous)
	}
	for port := 19091; port <= 19100; port++ {
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if address != previous {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

func (client ClientOptions) owns(endpoint connectorconfig.BridgeEndpoint) bool {
	return endpoint.Owner == client.ID && client.matchesDeployment(endpoint)
}

func (client ClientOptions) matchesDeployment(endpoint connectorconfig.BridgeEndpoint) bool {
	return endpoint.Broker == "" && endpoint.Owner != "" && endpoint.DeploymentID == client.deploymentID &&
		endpoint.Scope == developerScope() && (endpoint.Origin == client.ServerURL || client.ServerURL == "" && client.deploymentID != "")
}

func DeveloperHealthForClient(ctx context.Context, address string, options ClientOptions) (map[string]any, error) {
	client, err := currentClient(options)
	if err != nil {
		return nil, err
	}
	address, err = bridgeAddress(address)
	if err != nil {
		return nil, err
	}
	endpoint, err := connectorconfig.ReadBridgeEndpoint(client.Home)
	if err != nil {
		return nil, fmt.Errorf("read Assistant Bridge endpoint: %w", err)
	}
	if !client.matchesDeployment(endpoint) || client.verifyOwner && endpoint.Owner != client.ID {
		return nil, errStopFromOriginalEnvironment
	}
	if address != "" && address != endpointAddress(endpoint) {
		return nil, errors.New("Assistant Bridge is registered on another address")
	}
	return verifiedBridge(ctx, client, endpoint)
}

func verifiedBridge(ctx context.Context, client ClientOptions, endpoint connectorconfig.BridgeEndpoint) (map[string]any, error) {
	status, err := Health(ctx, endpointAddress(endpoint))
	if err != nil {
		return nil, fmt.Errorf("cannot verify Assistant Bridge identity: %w", err)
	}
	if !endpoint.Matches(status, client.Home) || status["ready"] != true {
		return nil, errors.New("Assistant Bridge listener does not match its registration")
	}
	status["bridge_url"] = endpoint.URL
	return status, nil
}

func ensureDeveloperHome(home string) error {
	owned, err := connectorconfig.DesktopBridgeRecorded(home)
	if err != nil {
		return err
	}
	if owned {
		return errors.New("LazyMind Desktop owns this connector home")
	}
	return nil
}

func lockBridge(ctx context.Context, home string) (func(), error) {
	if err := ensureDeveloperHome(home); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	return localfile.LockContext(ctx, filepath.Join(home, "bridge-start.lock"))
}

// A refused port or an exited PID means an old direct receipt can be replaced.
func activeEndpoint(endpoint connectorconfig.BridgeEndpoint) bool {
	return endpoint.Broker == "" && endpoint.PID > 0 && !ownerExited(endpoint.PID) && !listenerAbsent(endpointAddress(endpoint))
}

func readEndpoint(home string) (connectorconfig.BridgeEndpoint, error) {
	endpoint, err := connectorconfig.ReadBridgeEndpoint(home)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return endpoint, err
}

func StartWithClient(ctx context.Context, address string, options ClientOptions) (map[string]any, error) {
	client, err := currentClient(options)
	if err != nil {
		return nil, err
	}
	address, err = bridgeAddress(address)
	if err != nil {
		return nil, err
	}
	build, err := openCurrentBuild()
	if err != nil {
		return nil, err
	}
	defer build.Close()
	unlock, err := lockBridge(ctx, client.Home)
	if err != nil {
		return nil, err
	}
	defer unlock()

	endpoint, err := readEndpoint(client.Home)
	if err != nil {
		return nil, err
	}
	owned := client.owns(endpoint)
	if activeEndpoint(endpoint) {
		if !owned || endpoint.BuildID != build.id || address != "" && address != endpointAddress(endpoint) {
			return nil, errStopFromOriginalEnvironment
		}
		return verifiedBridge(ctx, client, endpoint)
	}
	if err := checkLegacyBridges(ctx, client.Home, endpoint); err != nil {
		return nil, err
	}
	var previousAddress, previousBuild string
	if owned {
		previousAddress, previousBuild = endpointAddress(endpoint), endpoint.BuildID
	}
	if address != "" && !listenerAbsent(address) {
		return nil, fmt.Errorf("Assistant Bridge address %s is already in use", address)
	}
	executable, err := build.stage(client.Home)
	if err != nil {
		return nil, err
	}
	launch := bridgeLaunch{
		BuildID: build.id, Origin: client.ServerURL, Addresses: bridgeAddresses(address, previousAddress),
		Owner: client.ID,
	}
	status, err := launchBridge(ctx, client, executable, launch)
	if err != nil {
		return nil, fmt.Errorf("%w; to recover, start the previous build from its original environment", err)
	}
	pruneStagedBuilds(client.Home, build.id, previousBuild)
	return status, nil
}

var errStopFromOriginalEnvironment = errors.New("Assistant Bridge is already running; use its original environment and CLI to stop it before starting another instance")

var errBridgeLaunchUnconfirmed = errors.New("could not confirm detached Assistant Bridge exited")

func launchBridge(ctx context.Context, client ClientOptions, executable string, launch bridgeLaunch) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	launch.InstanceID = rand.Text()
	payload, err := json.Marshal(launch)
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(client.Home, "logs", "assistant-bridge.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	command := exec.Command(executable, "assistant", "serve", "--listen", launch.Addresses[0])
	command.Dir = client.Home
	command.Env = append(bridgeEnvironment(client.Home, launch.Origin), bridgeLaunchEnv+"="+string(payload))
	command.SysProcAttr = detachedProcessAttributes()
	command.Stdout, command.Stderr = file, file
	done, kill, err := startBridgeProcess(command)
	if err != nil {
		return nil, err
	}
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	check := func() (map[string]any, bool) {
		endpoint, err := connectorconfig.ReadBridgeEndpoint(client.Home)
		if endpoint.InstanceID != launch.InstanceID || endpoint.BuildID != launch.BuildID {
			return nil, false
		}
		if err != nil || !client.owns(endpoint) || !slices.Contains(launch.Addresses, endpointAddress(endpoint)) {
			return nil, true
		}
		status, _ := verifiedBridge(context.WithoutCancel(ctx), client, endpoint)
		return status, true
	}
	for {
		if status, _ := check(); status != nil {
			return status, nil
		}
		var interrupted error
		select {
		case err := <-done:
			return nil, fmt.Errorf("Assistant Bridge exited (%v); inspect %s", err, logPath)
		case <-ctx.Done():
			interrupted = ctx.Err()
		case <-deadline.C:
			interrupted = fmt.Errorf("Assistant Bridge startup timed out; inspect %s", logPath)
		case <-ticker.C:
			continue
		}
		// A slow or missed readiness response after publication cannot
		// authorize terminating the service or restoring another instance.
		if status, published := check(); published {
			if status != nil {
				return status, nil
			}
			return nil, errors.Join(interrupted, errBridgeLaunchUnconfirmed)
		}
		return nil, cancelBridgeLaunch(done, kill, interrupted)
	}
}

func cancelBridgeLaunch(done <-chan error, kill func(), reason error) error {
	select {
	case <-done:
		return reason
	default:
	}
	kill()
	select {
	case <-done:
		return reason
	case <-time.After(3 * time.Second):
		return errors.Join(reason, errBridgeLaunchUnconfirmed)
	}
}

type ClientRelease struct {
	OK       bool `json:"ok"`
	Released bool `json:"released"`
	Running  bool `json:"running"`
}

func ReleaseClient(ctx context.Context, options ClientOptions) error {
	_, err := ReleaseClientStatus(ctx, options)
	return err
}

func ReleaseClientStatus(ctx context.Context, options ClientOptions) (ClientRelease, error) {
	client, err := currentClient(options)
	if err != nil {
		return ClientRelease{}, err
	}
	unlock, err := lockBridge(ctx, client.Home)
	if err != nil {
		return ClientRelease{}, err
	}
	defer unlock()

	endpoint, err := readEndpoint(client.Home)
	if err != nil {
		return ClientRelease{}, err
	}
	if !activeEndpoint(endpoint) {
		return ClientRelease{OK: true}, checkLegacyBridges(ctx, client.Home, endpoint)
	}
	if !client.owns(endpoint) {
		return ClientRelease{}, errStopFromOriginalEnvironment
	}
	if _, err := verifiedBridge(ctx, client, endpoint); err != nil {
		return ClientRelease{}, fmt.Errorf("running Assistant Bridge was preserved: %w", err)
	}
	if err := stopBridge(ctx, client.Home, endpoint); err != nil {
		return ClientRelease{}, err
	}
	// Retain the stopped instance's build and last listening address for recovery.
	return ClientRelease{OK: true, Released: true}, nil
}

func stopBridge(ctx context.Context, home string, endpoint connectorconfig.BridgeEndpoint) error {
	token, err := readBridgeControlToken(home)
	if err != nil {
		return err
	}
	target := strings.TrimSuffix(endpoint.URL, "/") + "/v1/shutdown/" + url.PathEscape(endpoint.InstanceID)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		return err
	}
	request.Header.Set(managementHeader, token)
	var result struct{ OK bool }
	if err := connectorconfig.DoBridgeRequest(request, &result); err != nil {
		return err
	}
	if !result.OK {
		return errors.New("Assistant Bridge did not acknowledge shutdown")
	}
	return waitForBridgeExit(ctx, endpoint.PID)
}

// A direct instance is identified by its PID even if another process reuses the port.
func waitForBridgeExit(ctx context.Context, pid int) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for !ownerExited(pid) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for Assistant Bridge shutdown: %w", ctx.Err())
		case <-ticker.C:
		}
	}
	return nil
}
