package mcpclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/localfile"
)

type managedConfigState struct {
	raw                json.RawMessage
	configured         bool
	managedHome        string
	owned              bool
	current            bool
	command            string
	arguments          []string
	reference          string
	workflowConfigured bool
	workflowReference  string
	workflowCommand    string
	workflowMismatch   bool
	workflowOccupied   bool
}

type rawMCPFile map[string]json.RawMessage

func readManagedConfig(kind Kind, path, self, home, hostID string) (managedConfigState, error) {
	if kind == DeepSeekHarness {
		return readDSHConfig(path, self, home, hostID)
	}
	_, servers, err := readJSONConfig(path)
	if err != nil {
		return managedConfigState{}, err
	}
	rawEntry, exists := servers[serverName]
	if !exists {
		return managedConfigState{}, nil
	}
	var entry stdioMCPDefinition
	if err := json.Unmarshal(rawEntry, &entry); err != nil {
		return managedConfigState{}, fmt.Errorf("decode %s in %s: %w", serverName, path, err)
	}
	state := stateForStdio(entry, self, home, hostID, kind)
	state.raw = rawEntry
	return state, nil
}

func writeManagedConfig(kind Kind, path, self, home, hostID string, controlled bool) error {
	if kind == DeepSeekHarness {
		return writeDSHConfig(path, self, home, hostID, controlled)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	unlock, err := localfile.Lock(path + ".lazymind-lock")
	if err != nil {
		return err
	}
	defer unlock()
	root, servers, err := readJSONConfig(path)
	if err != nil {
		return err
	}

	if raw, exists := servers[serverName]; exists {
		var existing stdioMCPDefinition
		if err := json.Unmarshal(raw, &existing); err != nil {
			return err
		}
		if managedStdioHome(existing, kind, "") == "" {
			return fmt.Errorf("MCP server %q already exists outside this integration", serverName)
		}
	}
	if _, err := connectorconfig.Save(connectorconfig.Config{Home: home, Provider: string(kind), HostID: hostID, Controlled: kind == WorkBuddy}); err != nil {
		return err
	}
	entry, err := json.Marshal(managedStdio(self, home, hostID, kind))
	if err != nil {
		return err
	}
	servers[serverName] = entry
	return writeJSONConfig(path, root, servers)
}

func writeJSONConfig(path string, root rawMCPFile, servers map[string]json.RawMessage) error {
	encodedServers, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	root["mcpServers"] = encodedServers
	body, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigFile(path, append(body, '\n'))
}

func removeManagedConfig(kind Kind, path, home, hostID string) error {
	if kind == DeepSeekHarness {
		return removeDSHConfig(path)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	unlock, err := localfile.Lock(path + ".lazymind-lock")
	if err != nil {
		return err
	}
	defer unlock()
	root, servers, err := readJSONConfig(path)
	if err != nil {
		return err
	}
	raw, exists := servers[serverName]
	if !exists {
		return nil
	}
	var entry stdioMCPDefinition
	if err := json.Unmarshal(raw, &entry); err != nil {
		return err
	}
	if !ownedManagedStdio(entry, home, hostID, kind, "") {
		return fmt.Errorf("MCP server %q already exists outside this integration", serverName)
	}

	delete(servers, serverName)
	return writeJSONConfig(path, root, servers)
}

func readJSONConfig(path string) (rawMCPFile, map[string]json.RawMessage, error) {
	root := rawMCPFile{}
	servers := map[string]json.RawMessage{}
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return root, servers, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return root, servers, nil
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if raw := root["mcpServers"]; len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, nil, fmt.Errorf("decode mcpServers in %s: %w", path, err)
		}
	}
	if root == nil {
		root = rawMCPFile{}
	}
	if servers == nil {
		servers = map[string]json.RawMessage{}
	}
	return root, servers, nil
}

func managedStdio(self, home, hostID string, kind Kind) stdioMCPDefinition {
	return stdioMCPDefinition{Type: "stdio", Command: self, Args: []string{"mcp", "proxy"}, Env: connectorconfig.Environment(connectorconfig.Path(home, string(kind), ""))}
}

func stateForStdio(entry stdioMCPDefinition, self, home, hostID string, kind Kind) managedConfigState {
	return stateForProfileStdio(entry, self, home, hostID, kind, "")
}

func stateForProfileStdio(entry stdioMCPDefinition, self, home, hostID string, kind Kind, profile string) managedConfigState {
	owned := ownedManagedStdio(entry, home, hostID, kind, profile)
	current := owned && sameManagedPath(entry.Command, self)
	if reference := entry.Env[connectorconfig.EnvironmentKey]; reference != "" && current && kind == WorkBuddy {
		c, err := connectorconfig.Load(reference)
		current = err == nil && c.Controlled
	}
	state := managedConfigState{
		configured: true, owned: owned,
		current: current,
		command: entry.Command, arguments: append([]string(nil), entry.Args...), reference: entry.Env[connectorconfig.EnvironmentKey],
	}
	state.managedHome = managedStdioHome(entry, kind, profile)
	return state
}

// Identity is independent of an executable's lifetime: an upgrade may have
// removed that executable already. Never infer ownership from its name alone.
func ownedManagedStdio(entry stdioMCPDefinition, home, hostID string, kind Kind, profile string) bool {
	if !isManagedProxy(entry) {
		return false
	}
	if reference := entry.Env[connectorconfig.EnvironmentKey]; reference != "" {
		_, err := loadLocalConnection(reference, home, hostID, kind, profile)
		return err == nil
	}
	if home == "" || hostID == "" || !sameManagedPath(normalizedManagedHome(entry.Env["LAZYMIND_HOME"]), home) ||
		entry.Env["LAZYMIND_AGENT_HOST_ID"] != hostID || entry.Env["LAZYMIND_AGENT_PROVIDER"] != string(kind) {
		return false
	}
	if profile == "" {
		return true
	}
	// Old DSH entries predate connector records. Their scoped pairing provides
	// the profile identity; a home/host match alone must not claim another profile.
	file := entry.Env["LAZYMIND_WORKFLOW_PAIRING_FILE"]
	if filepath.Dir(file) != filepath.Join(home, "workflow-hosts") {
		return false
	}
	var pair struct {
		Provider    string `json:"provider"`
		Profile     string `json:"profile"`
		ConnectorID string `json:"connector_id"`
	}
	body, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(body, &pair) != nil || pair.Profile != profile {
		return false
	}
	return pair.Provider == string(kind) || (pair.Provider == "" && kind == DeepSeekHarness && strings.HasPrefix(pair.ConnectorID, "dsh-"))
}

func isManagedProxy(entry stdioMCPDefinition) bool {
	return (entry.Type == "" || entry.Type == "stdio") && filepath.IsAbs(entry.Command) &&
		len(entry.Args) == 2 && entry.Args[0] == "mcp" && entry.Args[1] == "proxy"
}

func referenceHome(reference string, kind Kind, profile string) string {
	if filepath.IsAbs(reference) {
		home := filepath.Dir(filepath.Dir(reference))
		if sameManagedPath(reference, connectorconfig.Path(home, string(kind), profile)) {
			return home
		}
	}
	return ""
}

func managedStdioHome(entry stdioMCPDefinition, kind Kind, profile string) string {
	if !isManagedProxy(entry) {
		return ""
	}
	if reference := entry.Env[connectorconfig.EnvironmentKey]; reference != "" {
		return referenceHome(reference, kind, profile)
	}
	home := normalizedManagedHome(entry.Env["LAZYMIND_HOME"])
	if filepath.IsAbs(home) && entry.Env["LAZYMIND_AGENT_HOST_ID"] != "" && entry.Env["LAZYMIND_AGENT_PROVIDER"] == string(kind) {
		return home
	}
	return ""
}

func loadLocalConnection(reference, home, hostID string, kind Kind, profile string) (connectorconfig.Config, error) {
	if home == "" || hostID == "" || !sameManagedPath(reference, connectorconfig.Path(home, string(kind), profile)) {
		return connectorconfig.Config{}, errors.New("connection ownership mismatch")
	}
	c, err := connectorconfig.Load(reference)
	if err == nil && (!sameManagedPath(c.Home, home) || c.HostID != hostID || c.Provider != string(kind) || !sameManagedPath(c.Profile, profile)) {
		err = errors.New("connection ownership mismatch")
	}
	return c, err
}

// Compare registered paths without resolving an executable or a foreign mount.
func sameManagedPath(left, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func normalizedManagedHome(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return filepath.Clean(value)
}

func writeConfigFile(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		backup := path + ".lazymind-backup"
		if _, backupErr := os.Stat(backup); errors.Is(backupErr, os.ErrNotExist) {
			original, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if writeErr := os.WriteFile(backup, original, 0o600); writeErr != nil {
				return writeErr
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(body); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return localfile.Replace(temporaryPath, path)
}

func readDSHConfig(path, self, home, hostID string) (managedConfigState, error) {
	document, err := readYAMLDocument(path)
	if err != nil {
		return managedConfigState{}, err
	}
	return dshConfigState(document, filepath.Dir(path), self, home, hostID), nil
}

func dshConfigState(document *yaml.Node, profile, self, home, hostID string) managedConfigState {
	var state managedConfigState
	var mcp stdioMCPDefinition
	entry := findDSHEntry(document)
	if entry != nil {
		mcp = scopedDSHStdio(document, entry)
		state = stateForProfileStdio(mcp, self, home, hostID, DeepSeekHarness, profile)
	}
	for _, row := range yamlSequence(document).Content {
		if scalarValue(row, "id") != dshWorkflowRow {
			continue
		}
		config := mappingValue(row, "config")
		state.workflowConfigured = scalarValue(row, "disabled") != "true"
		state.workflowReference = scalarValue(config, "connectorConfig")
		state.workflowCommand = scalarValue(config, "command")
		if state.workflowReference != "" {
			connection, err := loadLocalConnection(state.workflowReference, home, hostID, DeepSeekHarness, profile)
			state.workflowMismatch = err != nil
			state.workflowOccupied = !filepath.IsAbs(state.workflowCommand) || referenceHome(state.workflowReference, DeepSeekHarness, profile) == ""
			state.workflowMismatch = state.workflowMismatch || state.workflowOccupied
			// A current Workflow registration can identify a generated MCP row
			// with a missing environment. Only explicit connect may adopt it.
			if !state.workflowMismatch && state.workflowConfigured && connection.Controlled &&
				isManagedProxy(mcp) && len(mcp.Env) == 0 && hasEmptyDSHMCPEnvironment(entry) &&
				sameManagedPath(mcp.Command, self) && sameManagedPath(mcp.Command, state.workflowCommand) {
				state.managedHome = home
			}
		} else if config != nil && !state.owned {
			state.workflowOccupied = state.managedHome == "" || scalarValue(config, "pairingFile") == ""
			state.workflowMismatch = true
		}
		break
	}
	return state
}

func writeDSHConfig(path, self, home, hostID string, controlled bool) error {
	document, err := readYAMLDocument(path)
	if err != nil {
		return err
	}
	profile := filepath.Dir(path)
	c := connectorconfig.Config{Home: home, Provider: string(DeepSeekHarness), HostID: hostID, Profile: profile, Controlled: controlled}
	if previous, err := connectorconfig.Load(connectorconfig.Path(home, c.Provider, profile)); err == nil {
		c.PairingFile = previous.PairingFile
	}
	configPath, err := connectorconfig.Save(c)
	if err != nil {
		return err
	}
	entry, err := newDSHEntry(self, configPath)
	if err != nil {
		return err
	}
	sequence := yamlSequence(document)
	replaced := false
	for index, existing := range sequence.Content {
		if dshEntryID(existing) == "mcp-lazymind" {
			sequence.Content[index] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		sequence.Content = append([]*yaml.Node{entry}, sequence.Content...)
	}
	body, err := encodeYAML(document)
	if err != nil {
		return err
	}
	return writeConfigFile(path, body)
}

func removeDSHConfig(path string) error {
	document, err := readYAMLDocument(path)
	if err != nil {
		return err
	}
	sequence := yamlSequence(document)
	for index, item := range sequence.Content {
		if dshEntryID(item) == "mcp-lazymind" {
			sequence.Content = append(sequence.Content[:index], sequence.Content[index+1:]...)
			body, encodeErr := encodeYAML(document)
			if encodeErr != nil {
				return encodeErr
			}
			return writeConfigFile(path, body)
		}
	}
	return nil
}

func readYAMLDocument(path string) (*yaml.Node, error) {
	document := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.SequenceNode}}}
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return document, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return document, nil
	}
	if err := yaml.Unmarshal(body, document); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.SequenceNode {
		return nil, errors.New("DeepSeek Harness profile patch must be a top-level YAML list")
	}
	return document, nil
}

func yamlSequence(document *yaml.Node) *yaml.Node { return document.Content[0] }

func findDSHEntry(document *yaml.Node) *yaml.Node {
	for _, item := range yamlSequence(document).Content {
		if dshEntryID(item) == "mcp-lazymind" {
			return item
		}
	}
	return nil
}

func dshEntryID(item *yaml.Node) string {
	insert := mappingValue(item, "insert")
	if insert == nil || insert.Kind != yaml.SequenceNode || len(insert.Content) != 1 {
		return ""
	}
	return scalarValue(insert.Content[0], "id")
}

func hasEmptyDSHMCPEnvironment(item *yaml.Node) bool {
	config := mappingValue(mappingValue(item, "insert").Content[0], "config")
	env := mappingValue(config, "env")
	if env != nil && (env.Kind != yaml.MappingNode || len(env.Content) != 0) {
		return false
	}
	// A YAML merge can supply env even when the MCP row omits the key.
	var decoded struct {
		Env map[string]any `yaml:"env"`
	}
	return config.Decode(&decoded) == nil && len(decoded.Env) == 0
}

func decodeDSHStdio(item *yaml.Node) stdioMCPDefinition {
	insert := mappingValue(item, "insert")
	if insert == nil || len(insert.Content) != 1 {
		return stdioMCPDefinition{}
	}
	config := mappingValue(insert.Content[0], "config")
	if config == nil {
		return stdioMCPDefinition{}
	}
	result := stdioMCPDefinition{Command: scalarValue(config, "command")}
	if args := mappingValue(config, "args"); args != nil {
		for _, argument := range args.Content {
			result.Args = append(result.Args, argument.Value)
		}
	}
	if environment := mappingValue(config, "env"); environment != nil {
		result.Env = map[string]string{}
		for index := 0; index+1 < len(environment.Content); index += 2 {
			result.Env[environment.Content[index].Value] = environment.Content[index+1].Value
		}
	}
	return result
}

// Older DSH packages kept the pairing reference on the Workflow row rather
// than in MCP's env. Use it only as ownership evidence; never change those keys.
func scopedDSHStdio(document, item *yaml.Node) stdioMCPDefinition {
	entry := decodeDSHStdio(item)
	if entry.Env[connectorconfig.EnvironmentKey] != "" || entry.Env["LAZYMIND_WORKFLOW_PAIRING_FILE"] != "" {
		return entry
	}
	for _, row := range yamlSequence(document).Content {
		if scalarValue(row, "id") != dshWorkflowRow {
			continue
		}
		file := scalarValue(mappingValue(row, "config"), "pairingFile")
		if file != "" {
			if entry.Env == nil {
				entry.Env = map[string]string{}
			}
			entry.Env["LAZYMIND_WORKFLOW_PAIRING_FILE"] = file
		}
		break
	}
	return entry
}

func newDSHEntry(self, configPath string) (*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(dshProfilePatch(self, connectorconfig.Environment(configPath))), &document); err != nil {
		return nil, err
	}
	return document.Content[0].Content[0], nil
}

func mappingValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return mapping.Content[index+1]
		}
	}
	return nil
}

func scalarValue(mapping *yaml.Node, key string) string {
	value := mappingValue(mapping, key)
	if value == nil {
		return ""
	}
	return value.Value
}

func encodeYAML(document *yaml.Node) ([]byte, error) {
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(document); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
