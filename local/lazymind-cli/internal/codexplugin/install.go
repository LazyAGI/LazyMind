// Package codexplugin installs and runs the desktop Workflow plugin.
package codexplugin

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workflowhost"
)

const Name = "lazymind-workflow"

//go:embed all:assets/lazymind-workflow
var assets embed.FS

var marketplaceName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type Installation struct {
	BuildID     string `json:"build_id"`
	Home        string `json:"home"`
	Self        string `json:"self"`
	Profile     string `json:"profile"`
	Binary      string `json:"binary"`
	Node        string `json:"node"`
	ConnectorID string `json:"connector_id"`
	PairingFile string `json:"pairing_file"`
	Marketplace string `json:"marketplace"`
	Version     string `json:"version"`
}

func Paths() (root, marketplace string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, "plugins", Name), filepath.Join(home, ".agents", "plugins", "marketplace.json"), nil
}

func Read() (Installation, error) {
	root, _, err := Paths()
	if err != nil {
		return Installation{}, err
	}
	var record Installation
	body, err := os.ReadFile(filepath.Join(root, ".lazymind-installation.json"))
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(body, &record); err != nil {
		return record, err
	}
	if record.Home == "" || record.Profile == "" || !marketplaceName.MatchString(record.Marketplace) {
		return record, errors.New("invalid LazyMind plugin installation record")
	}
	return record, nil
}

func Enabled(profile, marketplace string) (bool, error) {
	_, enabled, err := Registration(profile, marketplace)
	return enabled, err
}

type MCPEntry struct {
	Command string            `toml:"command"`
	Args    []string          `toml:"args"`
	Env     map[string]string `toml:"env"`
}

type Configuration struct {
	MCPServers map[string]MCPEntry `toml:"mcp_servers"`
	Plugins    map[string]struct {
		Enabled bool `toml:"enabled"`
	} `toml:"plugins"`
}

func ReadConfiguration(profile string) (Configuration, error) {
	var config Configuration
	body, err := os.ReadFile(filepath.Join(profile, "config.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	if err := toml.Unmarshal(body, &config); err != nil {
		return Configuration{}, err
	}
	return config, nil
}

func (c Configuration) Registration(marketplace string) (exists, enabled bool) {
	entry, exists := c.Plugins[Name+"@"+marketplace]
	return exists, entry.Enabled
}

func Registration(profile, marketplace string) (exists, enabled bool, err error) {
	config, err := ReadConfiguration(profile)
	exists, enabled = config.Registration(marketplace)
	return exists, enabled, err
}

func FindNode(ctx context.Context) (string, error) { return findNode(ctx, "") }

var discoverNodeExecutables = func() []string { return agentexec.FindExecutables([]string{"node"}) }

func findNode(ctx context.Context, preferred string) (string, error) {
	if override := connectorconfig.Value("LAZYMIND_NODE_BIN"); override != "" {
		node, err := agentexec.CompatibleNode(ctx, override)
		if err != nil {
			return "", fmt.Errorf("LAZYMIND_NODE_BIN: %w", err)
		}
		return node, nil
	}
	candidates := []string{preferred}
	// Validate every discovered installation: an old or broken Node earlier in
	// PATH must not hide a compatible Homebrew or Windows installation.
	candidates = append(candidates, discoverNodeExecutables()...)
	if home, err := os.UserHomeDir(); err == nil {
		if host := strings.TrimSpace(os.Getenv("LAZYMIND_HOST_HOME")); host != "" {
			home = host
		}
		name := "node"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		candidates = append(candidates, filepath.Join(home, ".lazymind", "deps", "node", "bin", name))
		// Compatibility with Node installed in the runtime service HOME.
		root := ""
		switch runtime.GOOS {
		case "darwin":
			root = filepath.Join(home, "Library", "Application Support", "LazyMind")
		case "windows":
			root = os.Getenv("LOCALAPPDATA")
			if root == "" {
				root = filepath.Join(home, "AppData", "Local")
			}
			root = filepath.Join(root, "LazyMind")
		default:
			root = os.Getenv("XDG_DATA_HOME")
			if root == "" {
				root = filepath.Join(home, ".local", "share")
			}
			root = filepath.Join(root, "LazyMind")
		}
		if state := connectorconfig.Value("LAZYMIND_RUNTIME_STATE_FILE"); state != "" {
			root = filepath.Dir(filepath.Dir(state))
		}
		candidates = append(candidates, filepath.Join(root, "data", "homes", "services", ".lazymind", "deps", "node", "bin", name))
	}
	return agentexec.CompatibleNode(ctx, candidates...)
}

// Install uses the personal marketplace. The marker prevents replacing a
// different plugin; atomic writes preserve other personal marketplace entries.
func Install(ctx context.Context, home, self, binary, profile, hostID string) (Installation, error) {
	launcher, err := connectorlauncher.Publish(ctx, home, self)
	if err != nil {
		return Installation{}, err
	}
	root, marketPath, err := Paths()
	if err != nil {
		return Installation{}, err
	}
	if err := os.MkdirAll(filepath.Dir(marketPath), 0700); err != nil {
		return Installation{}, err
	}
	unlock, err := localfile.Lock(marketPath + ".lazymind.lock")
	if err != nil {
		return Installation{}, err
	}
	defer unlock()
	if _, err := os.Stat(root); err == nil {
		_, err := Read()
		if err != nil {
			return Installation{}, errors.New("a different plugin already owns ~/plugins/lazymind-workflow")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Installation{}, err
	}
	market, err := readMarketplace(marketPath)
	if err != nil {
		return Installation{}, err
	}
	node, err := FindNode(ctx)
	if err != nil {
		return Installation{}, err
	}
	store, err := credentials.NewStore(home, "")
	if err != nil {
		return Installation{}, err
	}
	account, err := store.AccountScope()
	if err != nil {
		return Installation{}, err
	}
	pair, err := workflowhost.EnsureForProvider(home, "codex", profile, account)
	if err != nil {
		return Installation{}, err
	}
	record := Installation{BuildID: BuildID(), Home: home, Self: launcher, Profile: profile, Binary: binary, Node: node,
		Marketplace: market["name"].(string), ConnectorID: pair.ConnectorID,
		PairingFile: filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json")}
	configPath, err := connectorconfig.Save(connectorconfig.Config{Home: home, Provider: "codex", HostID: hostID, Profile: profile, PairingFile: record.PairingFile, Controlled: true})
	if err != nil {
		return Installation{}, err
	}
	env := connectorconfig.Environment(configPath)
	mcp := map[string]any{"mcpServers": map[string]any{"lazymind": map[string]any{
		"command": launcher, "args": []string{"mcp", "codex-workflow"}, "env": env}}}
	mcpBytes, _ := json.MarshalIndent(mcp, "", "  ")

	manifestBytes, _ := assets.ReadFile("assets/lazymind-workflow/.codex-plugin/plugin.json")
	sum := sha256.Sum256(append([]byte(record.BuildID), mcpBytes...))
	record.Version = "0.1.0+codex." + hex.EncodeToString(sum[:8])
	// Preserve ownership for retries, including a failed first installation,
	// without advertising the new build as successfully installed.
	pending := record
	pending.BuildID = ""
	if err := writeJSON(filepath.Join(root, ".lazymind-installation.json"), pending); err != nil {
		return Installation{}, err
	}
	if err := fs.WalkDir(assets, "assets/lazymind-workflow", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		relative := strings.TrimPrefix(path, "assets/lazymind-workflow/")
		return writeAtomic(filepath.Join(root, filepath.FromSlash(relative)), data)
	}); err != nil {
		return Installation{}, err
	}
	var manifest map[string]any
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return Installation{}, err
	}
	manifest["version"] = record.Version
	if err := writeJSON(filepath.Join(root, ".codex-plugin", "plugin.json"), manifest); err != nil {
		return Installation{}, err
	}
	if err := writeAtomic(filepath.Join(root, ".mcp.json"), mcpBytes); err != nil {
		return Installation{}, err
	}
	if err := writeJSON(marketPath, market); err != nil {
		return Installation{}, err
	}
	install, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, err := agentexec.Run(install, binary, "plugin", "add", Name+"@"+record.Marketplace, "--json"); err != nil {
		return Installation{}, fmt.Errorf("install Codex plugin: %w", err)
	}
	if err := writeJSON(filepath.Join(root, ".lazymind-installation.json"), record); err != nil {
		return Installation{}, err
	}
	return record, nil
}

func readMarketplace(path string) (map[string]any, error) {
	market := map[string]any{"name": "personal", "interface": map[string]any{"displayName": "Personal"}, "plugins": []any{}}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &market); err != nil {
			return nil, errors.New("invalid personal marketplace JSON")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	name, _ := market["name"].(string)
	if !marketplaceName.MatchString(name) {
		return nil, errors.New("invalid personal marketplace name")
	}
	entries, ok := market["plugins"].([]any)
	if !ok {
		return nil, errors.New("invalid personal marketplace plugins")
	}
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("invalid personal marketplace entry")
		}
		if entry["name"] == Name {
			source, _ := entry["source"].(map[string]any)
			if source["source"] != "local" || source["path"] != "./plugins/"+Name {
				return nil, errors.New("personal marketplace has a conflicting LazyMind plugin")
			}
			return market, nil
		}
	}
	market["plugins"] = append(entries, map[string]any{"name": Name, "source": map[string]any{"source": "local", "path": "./plugins/" + Name},
		"policy": map[string]any{"installation": "AVAILABLE", "authentication": "ON_INSTALL"}, "category": "Productivity"})
	return market, nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(data, '\n'))
}
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".lazymind-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return localfile.Replace(file.Name(), path)
}

// Includes skills and configuration templates so reconnect also refreshes
// cached plugin content when only instructions change.
func BuildID() string {
	hash := sha256.New()
	hash.Write([]byte("connector-config-v1\x00"))
	_ = fs.WalkDir(assets, "assets", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		hash.Write([]byte(path))
		hash.Write([]byte{0})
		hash.Write(data)
		return nil
	})
	return hex.EncodeToString(hash.Sum(nil))
}

// Registered identifies the actual Agent-side installation used by this host.
func Registered(home string) bool {
	record, err := Read()
	if err != nil || record.Home != home {
		return false
	}
	self, err := os.Executable()
	if err != nil || (filepath.Clean(record.Self) != connectorlauncher.Path(home) && !agentexec.SameExecutable(self, record.Self)) {
		return false
	}
	enabled, err := Enabled(record.Profile, record.Marketplace)
	return err == nil && enabled
}

// RefreshNode revalidates the runtime even when the plugin build is unchanged.
func RefreshNode(ctx context.Context) (Installation, error) {
	record, err := Read()
	if err != nil {
		return record, err
	}
	node, err := findNode(ctx, record.Node)
	if err != nil {
		return record, err
	}
	if record.Node != node {
		record.Node = node
		root, _, err := Paths()
		if err != nil {
			return record, err
		}
		if err := writeJSON(filepath.Join(root, ".lazymind-installation.json"), record); err != nil {
			return record, err
		}
	}
	return record, nil
}
