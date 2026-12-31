package codex

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/codexplugin"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
)

type configuration struct {
	profile         string
	document        codexplugin.Configuration
	record          codexplugin.Installation
	unreadable      bool
	ownsPlugin      bool
	ownsLegacy      bool
	canSwitchPlugin bool
}

func (a *Adapter) readConfiguration(profile string) configuration {
	snapshot := configuration{profile: profile}
	if profile == "" {
		snapshot.unreadable = true
		return snapshot
	}
	var err error
	snapshot.document, err = codexplugin.ReadConfiguration(profile)
	record, recordErr := codexplugin.Read()
	snapshot.unreadable = err != nil || recordErr != nil && !errors.Is(recordErr, os.ErrNotExist)
	if legacy, exists := snapshot.document.MCPServers[serverName]; exists {
		snapshot.ownsLegacy = a.isOwned(legacy, profile)
	}
	if recordErr == nil {
		snapshot.record = record
		if host := pluginHost(record); host != "" && record.Profile == profile {
			snapshot.ownsPlugin = record.Home == a.home && host == a.hostID
			snapshot.canSwitchPlugin = record.Home != a.home
		}
	}
	return snapshot
}

func (a *Adapter) inspectConfiguration(status *agentintegration.Status, snapshot configuration) []agentintegration.Inspection {
	profile, record := snapshot.profile, snapshot.record
	item := agentintegration.Inspection{Path: filepath.Join(profile, "config.toml")}
	config, exists := snapshot.document.MCPServers[serverName]
	owned, mismatch, occupied := false, false, false
	var launcherErr error
	usesLauncher := false
	checkCommand := func(command string) {
		if filepath.Clean(command) == connectorlauncher.Path(a.home) {
			usesLauncher = true
		} else if !a.ownedCommand(command) {
			launcherErr = os.ErrNotExist
		}
	}
	if exists {
		item.Command = config.Command
		item.Reference = config.Env[connectorconfig.EnvironmentKey]
		owned = snapshot.ownsLegacy
		mismatch = !owned
		occupied = !owned && !a.canSwitchLegacy(config, profile)
		if owned {
			checkCommand(item.Command)
			if status.State == agentintegration.Ready {
				status.Message = "Reconnect to upgrade the existing MCP entry to the LazyMind Workflow plugin."
			}
		}
	}
	if installed, nativeEnabled := snapshot.document.Registration(record.Marketplace); record.Marketplace != "" && installed {
		if snapshot.ownsPlugin {
			checkCommand(record.Self)
		} else if !snapshot.canSwitchPlugin {
			occupied = true
		}
		if snapshot.ownsPlugin && !exists && (status.State == agentintegration.Ready || status.State == agentintegration.RequirementsMissing) {
			status.State = agentintegration.Enabled
			status.Message = "LazyMind Workflow plugin is installed. Open a new Codex task to load its tools."
			status.Connection = &agentintegration.ConnectionStatus{MCPConfigured: true, MCPEnabled: nativeEnabled, MCPTrusted: true}
			a.inspectHostConnection(status)
			if !nativeEnabled {
				status.Issue = &agentintegration.Issue{Code: "mcp_enable_required"}
				status.Message = "Enable the installed plugin in Codex."
			}
		}
		exists = true
		item.Command = record.Self
		item.Reference = connectorconfig.Path(record.Home, "codex", record.Profile)
		owned = owned || snapshot.ownsPlugin
		mismatch = mismatch || !snapshot.ownsPlugin
	}
	if usesLauncher && launcherErr == nil {
		launcherErr = a.LauncherChecks.Check(a.home)
	}
	status.Enabled = &owned
	status.CanDisconnect = owned
	status.CanConnect = !snapshot.unreadable && !occupied && !agentintegration.MissingRequirement(status.Requirements)
	if snapshot.unreadable {
		if !exists {
			status.Enabled = nil
		}
		item.Reason = "configuration_unreadable"
		status.State = agentintegration.Failed
		status.Issue = &agentintegration.Issue{Code: "configuration_unreadable"}
		status.Message = "Unable to read integration configuration."
	} else if mismatch && status.State != agentintegration.ActionRequired &&
		(status.State != agentintegration.Failed || status.RetryAction == "") {
		item.Reason = "installation_mismatch"
		status.State = agentintegration.Conflict
		status.Issue = &agentintegration.Issue{Code: "environment_mismatch"}
		status.Message = "Existing configuration points to another LazyMind environment."
	} else if launcherErr != nil && status.RetryAction == "" && status.State != agentintegration.ActionRequired {
		item.Reason = agentintegration.ErrorReason(launcherErr)
		status.DiagnosticReason = item.Reason
		if status.Issue == nil || status.Issue.Code != "mcp_enable_required" {
			*status = agentintegration.FailError(*status, launcherErr)
			status.Issue = &agentintegration.Issue{Code: "configuration_failed"}
			if errors.Is(launcherErr, os.ErrNotExist) {
				status.Issue.Code = "startup_unavailable"
				status.Message = "Reconnect Codex to update the LazyMind launch path."
			}
		}
	}
	return []agentintegration.Inspection{item}
}

// pluginHost identifies a managed registration without consulting the old CLI.
func pluginHost(record codexplugin.Installation) string {
	if !filepath.IsAbs(record.Self) || !filepath.IsAbs(record.Home) || !filepath.IsAbs(record.Profile) || record.ConnectorID == "" ||
		record.PairingFile != filepath.Join(record.Home, "workflow-hosts", record.ConnectorID+".json") {
		return ""
	}
	root, _, err := codexplugin.Paths()
	if err != nil {
		return ""
	}
	for _, name := range []string{"", ".lazymind-installation.json", ".mcp.json"} {
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil || (name == "" && !info.IsDir()) || (name != "" && !info.Mode().IsRegular()) {
			return ""
		}
	}
	body, err := os.ReadFile(filepath.Join(root, ".mcp.json"))
	var plugin struct {
		MCPServers map[string]codexplugin.MCPEntry
	}
	if err != nil || json.Unmarshal(body, &plugin) != nil {
		return ""
	}
	entry := plugin.MCPServers[serverName]
	if (entry.Command != record.Self && entry.Command != connectorlauncher.Path(record.Home)) ||
		!slices.Equal(entry.Args, []string{"mcp", "codex-workflow"}) {
		return ""
	}
	if reference := entry.Env[connectorconfig.EnvironmentKey]; reference != "" {
		connection, err := connectorconfig.Load(reference)
		if err == nil && connection.Home == record.Home && connection.Profile == record.Profile &&
			connection.Provider == "codex" && connection.PairingFile == record.PairingFile {
			return connection.HostID
		}
	} else if entry.Env["LAZYMIND_HOME"] == record.Home && entry.Env["CODEX_HOME"] == record.Profile &&
		entry.Env["LAZYMIND_AGENT_PROVIDER"] == "codex" && entry.Env["LAZYMIND_WORKFLOW_PAIRING_FILE"] == record.PairingFile {
		return entry.Env["LAZYMIND_AGENT_HOST_ID"]
	}
	return ""
}

func missingCommand(command string) bool {
	if !filepath.IsAbs(command) {
		return false
	}
	_, err := os.Lstat(command)
	return errors.Is(err, os.ErrNotExist)
}

func (a *Adapter) isOwned(entry codexplugin.MCPEntry, profile string) bool {
	if !slices.Equal(entry.Args, []string{"mcp", "proxy"}) {
		return false
	}
	env := entry.Env
	if env[connectorconfig.EnvironmentKey] == "" && env["LAZYMIND_HOME"] == "" &&
		env["LAZYMIND_AGENT_HOST_ID"] == "" && env["LAZYMIND_AGENT_PROVIDER"] == "" {
		return a.ownedCommand(entry.Command)
	}
	if a.hostID == "" || !a.ownedCommand(entry.Command) && !missingCommand(entry.Command) {
		return false
	}
	if reference := env[connectorconfig.EnvironmentKey]; reference != "" {
		connection, err := connectorconfig.Load(reference)
		return err == nil && connection.Home == a.home && connection.HostID == a.hostID &&
			connection.Provider == "codex" && connection.Profile == profile
	}
	return filepath.IsAbs(env["LAZYMIND_HOME"]) && filepath.Clean(env["LAZYMIND_HOME"]) == a.home &&
		env["LAZYMIND_AGENT_HOST_ID"] == a.hostID && env["LAZYMIND_AGENT_PROVIDER"] == "codex" &&
		(env["CODEX_HOME"] == "" || filepath.Clean(env["CODEX_HOME"]) == profile)
}

// A recognized registration from a different deployment can be switched
// explicitly, but cannot be disabled or refreshed by this deployment.
func (a *Adapter) canSwitchLegacy(config codexplugin.MCPEntry, profile string) bool {
	if !filepath.IsAbs(config.Command) || !slices.Equal(config.Args, []string{"mcp", "proxy"}) {
		return false
	}
	env := config.Env
	if reference := env[connectorconfig.EnvironmentKey]; reference != "" {
		home := filepath.Dir(filepath.Dir(reference))
		if !filepath.IsAbs(reference) || reference != connectorconfig.Path(home, "codex", profile) ||
			(filepath.Clean(config.Command) != connectorlauncher.Path(home) && !a.ownedCommand(config.Command)) {
			return false
		}
		record, err := connectorconfig.Load(reference)
		return err == nil && record.Home == home && record.Provider == "codex" && record.Profile == profile
	}
	home, host := env["LAZYMIND_HOME"], env["LAZYMIND_AGENT_HOST_ID"]
	if !filepath.IsAbs(home) || host == "" || env["LAZYMIND_AGENT_PROVIDER"] != "codex" ||
		(env["CODEX_HOME"] != "" && filepath.Clean(env["CODEX_HOME"]) != profile) ||
		(filepath.Clean(config.Command) != connectorlauncher.Path(home) && !a.ownedCommand(config.Command)) {
		return false
	}
	savedHost, err := os.ReadFile(filepath.Join(home, "connector-host-id"))
	return err == nil && strings.TrimSpace(string(savedHost)) == host
}
