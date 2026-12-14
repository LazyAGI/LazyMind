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
	ID        string `json:"id"`
	Home      string `json:"home"`
	ServerURL string `json:"server_url,omitempty"`
}

type bridgeLaunch struct {
	InstanceID     string   `json:"instance_id"`
	BuildID        string   `json:"build_id"`
	Origin         string   `json:"origin"`
	Addresses      []string `json:"addresses"`
	Owners         []string `json:"owners"`
	UpgradePackage bool     `json:"upgrade_package,omitempty"`
}

func currentClient(options ClientOptions) (ClientOptions, error) {
	if options.ServerURL == "" {
		options.ServerURL = os.Getenv("LAZYMIND_ASSISTANT_ORIGIN")
	}
	origin, err := developerOrigin(options.ServerURL)
	if err != nil {
		return options, err
	}
	home, err := connectorconfig.DeveloperEnvironmentHome(origin)
	if err != nil {
		return options, err
	}
	options.Home, options.ServerURL = home, origin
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

// ReadBridgeEndpoint has already validated the PID and build/instance IDs of
// direct endpoints. Check deployment ownership before using the address.
func (client ClientOptions) endpoint() (connectorconfig.BridgeEndpoint, error) {
	endpoint, err := connectorconfig.ReadBridgeEndpoint(client.Home)
	if err == nil && (endpoint.Broker != "" || endpoint.Scope != developerScope() || endpoint.Origin != client.ServerURL) {
		err = errors.New("Assistant Bridge registration belongs to a different deployment")
	}
	return endpoint, err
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
	endpoint, err := client.endpoint()
	if err != nil {
		return nil, fmt.Errorf("read Assistant Bridge endpoint: %w", err)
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
	if _, err := migrateLegacy(ctx, client, false, address); err != nil {
		return nil, err
	}
	unlock, err := lockBridge(ctx, client.Home)
	if err != nil {
		return nil, err
	}
	defer unlock()

	endpoint, err := client.endpoint()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var existing map[string]any
	var previousAddress string
	if err == nil {
		previousAddress = endpointAddress(endpoint)
		if !ownerExited(endpoint.PID) {
			existing, err = verifiedBridge(ctx, client, endpoint)
			if err != nil {
				return nil, fmt.Errorf("running Assistant Bridge was preserved: %w", err)
			}
		}
	}
	portChanged := address != "" && address != previousAddress
	if existing != nil && endpoint.BuildID == build.id && !portChanged {
		if !slices.Contains(endpoint.Owners, client.ID) {
			endpoint.Owners = append(endpoint.Owners, client.ID)
			if err := connectorconfig.WriteBridgeEndpoint(client.Home, endpoint); err != nil {
				return nil, err
			}
		}
		return existing, nil
	}
	if existing != nil && (len(endpoint.Owners) != 1 || endpoint.Owners[0] != client.ID) {
		return nil, errors.New("other deployments own this Assistant Bridge; stop them before changing the build or port")
	}
	// Reject an occupied explicit port before staging or launching a process.
	if address != "" && (existing == nil || portChanged) && !listenerAbsent(address) {
		return nil, fmt.Errorf("Assistant Bridge address %s is already in use", address)
	}
	var restore string
	if existing != nil {
		restore, err = previousBridgeExecutable(client.Home, endpoint.BuildID, existing)
		if err != nil {
			return nil, fmt.Errorf("cannot verify previous Assistant Bridge build: %w", err)
		}
	}
	executable, err := build.stage(client.Home)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if err := stopBridge(ctx, client.Home, endpoint); err != nil {
			return nil, err
		}
	}
	launch := bridgeLaunch{
		BuildID: build.id, Origin: client.ServerURL, Addresses: bridgeAddresses(address, previousAddress),
		Owners: []string{client.ID}, UpgradePackage: true,
	}
	status, launchErr := launchBridge(ctx, client, executable, launch)
	if launchErr == nil {
		pruneStagedBuilds(client.Home, build.id, endpoint.BuildID)
		return status, nil
	}
	if restore == "" || errors.Is(launchErr, errBridgeLaunchUnconfirmed) {
		return nil, launchErr
	}
	// Only the verified build and its endpoint ownership are restored.
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	recovery := bridgeLaunch{BuildID: endpoint.BuildID, Origin: endpoint.Origin, Addresses: []string{previousAddress}, Owners: endpoint.Owners}
	if _, err := launchBridge(restoreCtx, client, restore, recovery); err != nil {
		return nil, errors.Join(launchErr, fmt.Errorf("restore previous Assistant Bridge: %w", err))
	}
	return nil, fmt.Errorf("previous Assistant Bridge build was restored: %w", launchErr)
}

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
		endpoint, err := client.endpoint()
		if endpoint.InstanceID != launch.InstanceID || endpoint.BuildID != launch.BuildID {
			return nil, false
		}
		if err != nil || !slices.Contains(launch.Addresses, endpointAddress(endpoint)) {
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
	OK               bool `json:"ok"`
	Released         bool `json:"released"`
	Running          bool `json:"running"`
	RemainingClients *int `json:"remaining_clients,omitempty"`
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
	legacy, err := migrateLegacy(ctx, client, true)
	if err != nil {
		return ClientRelease{}, err
	}
	if legacy != nil {
		return *legacy, nil
	}
	unlock, err := lockBridge(ctx, client.Home)
	if err != nil {
		return ClientRelease{}, err
	}
	defer unlock()

	inactive := ClientRelease{OK: true}
	endpoint, err := client.endpoint()
	if errors.Is(err, os.ErrNotExist) {
		return inactive, nil
	}
	if err != nil {
		return ClientRelease{}, err
	}
	owner := slices.Index(endpoint.Owners, client.ID)
	if ownerExited(endpoint.PID) {
		if owner >= 0 {
			if err := connectorconfig.RemoveBridgeEndpoint(client.Home); err != nil {
				return ClientRelease{}, err
			}
		}
		return inactive, nil
	}
	if _, err := verifiedBridge(ctx, client, endpoint); err != nil {
		return ClientRelease{}, fmt.Errorf("running Assistant Bridge was preserved: %w", err)
	}
	if owner < 0 {
		return ClientRelease{OK: true, Running: true}, nil
	}

	remaining := len(endpoint.Owners) - 1
	if remaining > 0 {
		endpoint.Owners = slices.Delete(endpoint.Owners, owner, owner+1)
		if err := connectorconfig.WriteBridgeEndpoint(client.Home, endpoint); err != nil {
			return ClientRelease{}, err
		}
	} else {
		if err := stopBridge(ctx, client.Home, endpoint); err != nil {
			return ClientRelease{}, err
		}
		if err := connectorconfig.RemoveBridgeEndpoint(client.Home); err != nil {
			return ClientRelease{}, err
		}
	}
	return ClientRelease{OK: true, Released: true, Running: remaining > 0, RemainingClients: &remaining}, nil
}

func stopBridge(ctx context.Context, home string, endpoint connectorconfig.BridgeEndpoint) error {
	token, err := bridgeControlToken(home)
	if err != nil {
		return err
	}
	target := strings.TrimSuffix(endpoint.URL, "/") + "/v1/shutdown/" + url.PathEscape(endpoint.InstanceID)
	if err := requestShutdown(ctx, target, token); err != nil {
		return err
	}
	return waitForBridgeExit(ctx, endpoint.PID, "", 8*time.Second)
}

func requestShutdown(ctx context.Context, target, token string) error {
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
	return nil
}

// Legacy endpoints also require the old listener to disappear. A direct
// instance is identified by its PID even if another process reuses the port.
func waitForBridgeExit(ctx context.Context, pid int, address string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for (pid > 0 && !ownerExited(pid)) || (address != "" && !listenerAbsent(address)) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for Assistant Bridge shutdown: %w", ctx.Err())
		case <-ticker.C:
		}
	}
	return nil
}
