package connectorconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"lazymind/agentconnector/internal/localfile"
)

// These records locate installations and Connectors saved by the old CLI.
type environmentMarker struct {
	Root     string `json:"root"`
	Identity string `json:"identity"`
}

const (
	LocalBridgeProfile   = "local-bridge"
	ComposeBridgeProfile = "compose-bridge"
	DeveloperProtocol    = "v15"
	DesktopProtocol      = "v12"
	BridgeProduct        = "lazymind-assistant-bridge"
)

var ErrDesktopBridgeUnavailable = errors.New("Desktop Agent service is unavailable; open LazyMind Desktop, then reconnect")

type DesktopBridgeEndpoint struct {
	URL string `json:"url,omitempty"`
	PID int    `json:"pid,omitempty"`
}

type BridgeEndpoint struct {
	URL          string `json:"url"`
	Broker       string `json:"broker,omitempty"` // Prior services are recognized but managed by their original CLI.
	PID          int    `json:"pid,omitempty"`
	Scope        string `json:"scope,omitempty"`
	Origin       string `json:"origin,omitempty"`
	InstanceID   string `json:"instance_id,omitempty"`
	BuildID      string `json:"build_id,omitempty"`
	Owner        string `json:"owner,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
}

func Home() (string, error) {
	profile := os.Getenv("LAZYMIND_RUNTIME_PROFILE")
	connection, err := Current()
	if err != nil {
		return "", err
	}
	if connection != nil {
		if profile == LocalBridgeProfile || profile == ComposeBridgeProfile {
			return "", errors.New("managed Assistant Bridge requires its own connector home")
		}
		return connection.Home, nil
	}
	home, err := configuredHome()
	if err != nil {
		return "", err
	}
	switch profile {
	case "desktop":
		return desktopHome(home)
	case LocalBridgeProfile, ComposeBridgeProfile, "bridge":
		return deploymentHome(home, profile)
	default:
		return home, nil
	}
}

func desktopHome(home string) (string, error) {
	if filepath.Base(filepath.Dir(home)) == "environments" && filepath.Base(home) == environmentID("desktop") {
		return home, nil
	}
	root, identity, err := legacyEnvironment(home)
	if err != nil {
		return "", err
	}
	nested := filepath.Join(root, "environments", environmentID("desktop"))
	if identity != "" && identity != "desktop" {
		return nested, nil
	}
	if identity == "desktop" {
		return home, nil
	}
	for _, candidate := range []string{home, nested} {
		if recorded, err := DesktopBridgeRecorded(candidate); err != nil || recorded {
			return candidate, err
		}
	}
	// Before the registry existed, a desktop runtime ID identified desktop
	// credentials. Leave an earlier ordinary login in its existing directory.
	previous, err := readLegacyCredentials(home)
	if err != nil {
		return "", err
	}
	if previous.Server != "" && previous.Runtime == "" {
		return nested, nil
	}
	return home, nil
}

type legacyCredentials struct {
	Server  string `json:"server_url"`
	Runtime string `json:"local_runtime_id"`
}

func readLegacyCredentials(home string) (legacyCredentials, error) {
	var credentials legacyCredentials
	body, err := os.ReadFile(filepath.Join(home, "credentials.json"))
	if errors.Is(err, os.ErrNotExist) {
		return credentials, nil
	}
	if err != nil {
		return credentials, err
	}
	err = json.Unmarshal(body, &credentials)
	return credentials, err
}

func configuredHome() (string, error) {
	home := strings.TrimSpace(os.Getenv("LAZYMIND_HOME"))
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(userHome, ".lazymind")
	}
	return filepath.Abs(home)
}

func RootHome(home string) (string, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	marker, err := readEnvironmentMarker(home)
	return marker.Root, err
}

func readEnvironmentMarker(home string) (environmentMarker, error) {
	body, err := os.ReadFile(filepath.Join(home, "environment.json"))
	if errors.Is(err, os.ErrNotExist) {
		return environmentMarker{Root: home}, nil
	}
	if err != nil {
		return environmentMarker{}, err
	}
	var marker environmentMarker
	if json.Unmarshal(body, &marker) != nil || !filepath.IsAbs(marker.Root) ||
		home != filepath.Join(marker.Root, "environments", environmentID(marker.Identity)) {
		return environmentMarker{}, errors.New("invalid LazyMind environment identity")
	}
	return marker, nil
}

func OriginIdentity(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("LazyMind environment requires an HTTP(S) origin")
	}
	host := strings.ToLower(u.Host)
	if strings.EqualFold(u.Hostname(), "localhost") {
		host = "127.0.0.1"
		if u.Port() != "" {
			host += ":" + u.Port()
		}
	}
	return "origin:" + strings.ToLower(u.Scheme) + "://" + host, nil
}

func LegacyEnvironmentIdentity(home string) (string, error) {
	_, identity, err := legacyEnvironment(home)
	return identity, err
}

func legacyEnvironment(home string) (root, identity string, err error) {
	marker, err := readEnvironmentMarker(home)
	if err != nil || marker.Root != home {
		return marker.Root, marker.Identity, err
	}
	body, err := os.ReadFile(filepath.Join(home, "environments.json"))
	if errors.Is(err, os.ErrNotExist) {
		return home, "", nil
	}
	if err != nil {
		return "", "", err
	}
	var index struct {
		Primary string `json:"primary"`
	}
	if json.Unmarshal(body, &index) != nil || index.Primary == "" {
		return "", "", errors.New("invalid LazyMind environment registry")
	}
	return home, index.Primary, nil
}

func environmentID(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:16])
}

func (e BridgeEndpoint) validate() error {
	const key = "LAZYMIND_ASSISTANT_BRIDGE_URL"
	if err := ValidateURL(key, e.URL); err != nil {
		return err
	}
	if e.Broker != "" {
		return ValidateURL(key, e.Broker)
	}
	if e.PID <= 0 || e.InstanceID == "" || e.BuildID == "" || (e.Scope != "compose" && e.Scope != "local") {
		return errors.New("incomplete Assistant Bridge endpoint")
	}
	return nil
}

// Matches binds callers to the instance that actually published this endpoint.
// An unrelated listener can reuse the port between invocations.
func (e BridgeEndpoint) Matches(status map[string]any, home string) bool {
	return e.Broker == "" && e.Owner != "" && e.InstanceID != "" && e.BuildID != "" && e.PID > 0 &&
		status["service"] == BridgeProduct && status["version"] == DeveloperProtocol &&
		status["platform"] == runtime.GOOS && status["home"] == home &&
		status["scope"] == e.Scope && status["desktop_owned_home"] == false &&
		status["origin"] == e.Origin && status["pid"] == float64(e.PID) &&
		status["build_id"] == e.BuildID && status["instance_id"] == e.InstanceID &&
		status["deployment_id"] == e.DeploymentID && status["owner"] == e.Owner
}

func ReadBridgeEndpoint(home string) (BridgeEndpoint, error) {
	var endpoint BridgeEndpoint
	body, err := os.ReadFile(filepath.Join(home, "bridge-endpoint.json"))
	if err != nil {
		return endpoint, err
	}
	if err := json.Unmarshal(body, &endpoint); err != nil {
		return endpoint, err
	}
	return endpoint, endpoint.validate()
}

func WriteBridgeEndpoint(home string, endpoint BridgeEndpoint) error {
	if err := endpoint.validate(); err != nil {
		return err
	}
	return publishEndpoint(filepath.Join(home, "bridge-endpoint.json"), endpoint)
}

func publishEndpoint(path string, endpoint any) error {
	body, err := json.Marshal(endpoint)
	if err != nil {
		return err
	}
	// On Windows a reader can briefly prevent replacement of the old record.
	// Keep it intact and retry publication only while holding the writer lock.
	const windowsSharingViolation = syscall.Errno(32)
	for attempt := 0; ; attempt++ {
		err := localfile.Write(path, body, 0600)
		if err == nil {
			return nil
		}
		busy := errors.Is(err, os.ErrPermission) || errors.Is(err, windowsSharingViolation)
		if runtime.GOOS != "windows" || !busy || attempt == 4 {
			return &os.PathError{Op: "publish Assistant Bridge endpoint", Path: path, Err: err}
		}
		time.Sleep(10 * time.Millisecond << attempt)
	}
}

const desktopBridgeEndpointFile = "desktop-bridge-endpoint.json"

func ReadDesktopBridgeEndpoint(home string) (DesktopBridgeEndpoint, error) {
	var endpoint DesktopBridgeEndpoint
	body, err := os.ReadFile(filepath.Join(home, desktopBridgeEndpointFile))
	if err != nil {
		return endpoint, err
	}
	if err := json.Unmarshal(body, &endpoint); err != nil {
		return endpoint, err
	}
	if endpoint.PID <= 0 || ValidateURL("LAZYMIND_ASSISTANT_BRIDGE_URL", endpoint.URL) != nil {
		return endpoint, ErrDesktopBridgeUnavailable
	}
	return endpoint, nil
}

func WriteDesktopBridgeEndpoint(home string, endpoint DesktopBridgeEndpoint) error {
	if endpoint.URL != "" || endpoint.PID != 0 {
		if endpoint.PID <= 0 {
			return errors.New("Desktop Agent service requires an owner process")
		}
		if err := ValidateURL("LAZYMIND_ASSISTANT_BRIDGE_URL", endpoint.URL); err != nil {
			return err
		}
	}
	return publishEndpoint(filepath.Join(home, desktopBridgeEndpointFile), endpoint)
}

// DesktopBridgeRecorded distinguishes a Desktop installation even while its
// service is offline. Its old endpoint is never a developer Bridge candidate.
func DesktopBridgeRecorded(home string) (bool, error) {
	_, err := os.Stat(filepath.Join(home, desktopBridgeEndpointFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// DeveloperEnvironmentHome never assigns old credentials to a new deployment.
func DeveloperEnvironmentHome(serverURL string) (string, error) {
	if os.Getenv(EnvironmentKey) != "" && serverURL != "" {
		return "", errors.New("a managed connection cannot switch Assistant Bridge environments")
	}
	if os.Getenv("LAZYMIND_RUNTIME_PROFILE") == "desktop" {
		return "", errors.New("open LazyMind Desktop to manage its local Agent service")
	}
	home, err := Home()
	if err != nil || DeploymentID(home) != "" || os.Getenv(EnvironmentKey) != "" {
		return home, err
	}
	identity := ""
	if serverURL != "" {
		identity, err = OriginIdentity(serverURL)
		if err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(os.Getenv("LAZYMIND_HOME")) == "" {
		manual := filepath.Join(home, LocalBridgeProfile, "manual")
		if identity != "" {
			manual = filepath.Join(manual, environmentID(identity))
		}
		return manual, nil
	}
	return home, checkManualHome(home, identity)
}

func checkManualHome(home, identity string) error {
	saved, err := LegacyEnvironmentIdentity(home)
	if err != nil {
		return err
	}
	credentials, err := readLegacyCredentials(home)
	if err != nil {
		return err
	}
	if saved == "desktop" || credentials.Runtime != "" {
		return errors.New("LazyMind Desktop owns this connector home")
	}
	if identity == "" {
		return nil
	}
	endpoint, _ := ReadBridgeEndpoint(home)
	for _, origin := range []string{strings.TrimPrefix(saved, "origin:"), credentials.Server, endpoint.Origin} {
		if origin == "" {
			continue
		}
		bound, err := OriginIdentity(origin)
		if err != nil || bound != identity {
			return errors.New("Assistant Bridge home is bound to another LazyMind origin; choose a separate LAZYMIND_HOME")
		}
	}
	return nil
}
