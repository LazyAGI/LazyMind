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

// Environment homes isolate backend credentials and pairings, not business data.
// The first (including legacy) environment retains its existing directory.
type environmentIndex struct {
	Primary string `json:"primary"`
}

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
	if home, err := managedDeploymentHome(); home != "" || err != nil {
		return home, err
	}
	home, err := profileHome()
	if err != nil || os.Getenv(EnvironmentKey) != "" {
		return home, err
	}
	switch os.Getenv("LAZYMIND_RUNTIME_PROFILE") {
	case LocalBridgeProfile, ComposeBridgeProfile:
		return environmentForOrigin(home, os.Getenv("LAZYMIND_ASSISTANT_ORIGIN"))
	}
	return home, nil
}

func profileHome() (string, error) {
	if c, err := Current(); err != nil {
		return "", err
	} else if c != nil {
		if os.Getenv("LAZYMIND_RUNTIME_PROFILE") == ComposeBridgeProfile {
			return "", errors.New("Compose Assistant Bridge requires its own connector home")
		}
		return c.Home, nil
	}
	home, err := configuredHome()
	if err != nil {
		return "", err
	}
	profile := os.Getenv("LAZYMIND_RUNTIME_PROFILE")
	switch profile {
	case ComposeBridgeProfile:
		return filepath.Join(home, ComposeBridgeProfile), nil
	case "desktop", LocalBridgeProfile:
		root, err := RootHome(home)
		if err != nil {
			return "", err
		}
		if root == home {
			home, err = EnvironmentHome(home, "desktop")
			if err != nil {
				return "", err
			}
		}
		if profile == LocalBridgeProfile {
			return localDeveloperHome(home)
		}
	}
	return home, nil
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
	body, err := os.ReadFile(filepath.Join(home, "environment.json"))
	if errors.Is(err, os.ErrNotExist) {
		return home, nil
	}
	if err != nil {
		return "", err
	}
	var marker environmentMarker
	if json.Unmarshal(body, &marker) != nil || !filepath.IsAbs(marker.Root) ||
		filepath.Clean(home) != filepath.Join(marker.Root, "environments", environmentID(marker.Identity)) {
		return "", errors.New("invalid LazyMind environment identity")
	}
	return marker.Root, nil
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

func EnvironmentIdentity(home string) (string, error) {
	root, err := RootHome(home)
	if err != nil {
		return "", err
	}
	if root == home {
		var index environmentIndex
		body, err := os.ReadFile(filepath.Join(root, "environments.json"))
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(body, &index); err != nil {
			return "", err
		}
		return index.Primary, nil
	}
	var marker environmentMarker
	body, err := os.ReadFile(filepath.Join(home, "environment.json"))
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(body, &marker); err != nil {
		return "", err
	}
	return marker.Identity, nil
}

func environmentID(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:16])
}

func EnvironmentHome(root, identity string) (string, error) {
	if identity != "desktop" && !strings.HasPrefix(identity, "origin:") {
		return "", errors.New("invalid environment identity")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	unlock, err := localfile.Lock(filepath.Join(root, "environments.lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	path := filepath.Join(root, "environments.json")
	var index environmentIndex
	body, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(body, &index) != nil || index.Primary == "" {
			return "", errors.New("invalid LazyMind environment registry")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		// Preserve ownership of pre-existing credentials; never move or overwrite them.
		var old struct {
			Server  string `json:"server_url"`
			Runtime string `json:"local_runtime_id"`
		}
		legacy, readErr := os.ReadFile(filepath.Join(root, "credentials.json"))
		if readErr == nil {
			if json.Unmarshal(legacy, &old) != nil {
				return "", errors.New("invalid existing LazyMind credentials")
			}
			if old.Runtime != "" {
				index.Primary = "desktop"
			} else if old.Server != "" {
				index.Primary, err = OriginIdentity(old.Server)
				if err != nil {
					return "", err
				}
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return "", readErr
		}
		if index.Primary == "" {
			index.Primary = identity
		}
		body, _ = json.Marshal(index)
		if err := localfile.Write(path, body, 0600); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	if index.Primary == identity {
		return root, nil
	}
	home := filepath.Join(root, "environments", environmentID(identity))
	marker, _ := json.Marshal(environmentMarker{Root: root, Identity: identity})
	path = filepath.Join(home, "environment.json")
	if previous, err := os.ReadFile(path); err == nil && string(previous) == string(marker) {
		return home, nil
	}
	if err := localfile.Write(path, marker, 0600); err != nil {
		return "", err
	}
	return home, nil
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

// RemoveBridgeEndpoint requires the same home lock used to publish it.
func RemoveBridgeEndpoint(home string) error {
	err := os.Remove(filepath.Join(home, "bridge-endpoint.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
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

func DesktopBridgeRecordedInRoot(root string) (bool, error) {
	if owned, err := DesktopBridgeRecorded(root); err != nil || owned {
		return owned, err
	}
	return DesktopBridgeRecorded(filepath.Join(root, "environments", environmentID("desktop")))
}

// DeveloperEnvironmentHome resolves the explicit deployment once. The caller's
// inherited origin must not create a second environment or select another home.
func DeveloperEnvironmentHome(serverURL string) (string, error) {
	if os.Getenv(EnvironmentKey) != "" && serverURL != "" {
		return "", errors.New("a managed connection cannot switch Assistant Bridge environments")
	}
	if home, err := managedDeploymentHome(); home != "" || err != nil {
		return home, err
	}
	home, err := profileHome()
	if err != nil {
		return "", err
	}
	switch os.Getenv("LAZYMIND_RUNTIME_PROFILE") {
	case LocalBridgeProfile, ComposeBridgeProfile, "bridge":
	default:
		home, err = localDeveloperHome(home)
		if err != nil {
			return "", err
		}
	}
	return environmentForOrigin(home, serverURL)
}

func environmentForOrigin(home, serverURL string) (string, error) {
	if serverURL == "" {
		return home, nil
	}
	identity, err := OriginIdentity(serverURL)
	if err != nil {
		return "", err
	}
	root, err := RootHome(home)
	if err != nil {
		return "", err
	}
	return EnvironmentHome(root, identity)
}

func localDeveloperHome(home string) (string, error) {
	desktop, err := DesktopBridgeRecorded(home)
	if err != nil || !desktop {
		return home, err
	}
	root, err := RootHome(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, LocalBridgeProfile), nil
}
