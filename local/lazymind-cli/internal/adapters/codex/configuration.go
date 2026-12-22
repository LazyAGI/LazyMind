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

func (a *Adapter) inspectConfiguration(status *agentintegration.Status) []agentintegration.Inspection {
	profile, err := codexHome()
	item := agentintegration.Inspection{Path: filepath.Join(profile, "config.toml")}
	config, exists, readErr := a.getConfig()
	unreadable := err != nil || readErr != nil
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
		owned = a.isOwned(config)
		mismatch = !owned
		occupied = !owned && !a.canSwitchLegacy(config, profile)
		if owned {
			checkCommand(item.Command)
			if status.State == agentintegration.Ready {
				status.Message = "Reconnect to upgrade the existing MCP entry to the LazyMind Workflow plugin."
			}
		}
	}
	record, recordErr := codexplugin.Read()
	if recordErr == nil {
		installed, nativeEnabled, e := codexplugin.Registration(profile, record.Marketplace)
		if e != nil {
			unreadable = true
		}
		if installed {
			ownsPlugin := a.ownsPlugin(record, profile)
			if ownsPlugin {
				checkCommand(record.Self)
			} else if record.Home == a.home && record.Profile == profile {
				occupied = true
			}
			if ownsPlugin && !exists && (status.State == agentintegration.Ready || status.State == agentintegration.RequirementsMissing) {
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
			owned = owned || ownsPlugin
			mismatch = mismatch || !ownsPlugin
		}
	} else if !errors.Is(recordErr, os.ErrNotExist) {
		unreadable = true
	}
	if usesLauncher && launcherErr == nil {
		launcherErr = a.LauncherChecks.Check(a.home)
	}
	status.Enabled = &owned
	status.CanDisconnect = owned
	status.CanConnect = !unreadable && !occupied && !agentintegration.MissingRequirement(status.Requirements)
	if unreadable {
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

func (a *Adapter) ownsPlugin(record codexplugin.Installation, profile string) bool {
	if record.Home != a.home || record.Profile != profile {
		return false
	}
	if a.ownedCommand(record.Self) {
		return true
	}
	// Old plugins could point directly at a removed CLI. Match the plugin,
	// its MCP entry and its pairing before allowing removal or reinstallation.
	if !missingCommand(record.Self) || record.ConnectorID == "" ||
		record.PairingFile != filepath.Join(a.home, "workflow-hosts", record.ConnectorID+".json") {
		return false
	}
	root, _, err := codexplugin.Paths()
	if err != nil {
		return false
	}
	for _, name := range []string{"", ".lazymind-installation.json", ".mcp.json"} {
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil || (name == "" && !info.IsDir()) || (name != "" && !info.Mode().IsRegular()) {
			return false
		}
	}
	body, err := os.ReadFile(filepath.Join(root, ".mcp.json"))
	var plugin struct{ MCPServers map[string]mcpConfig }
	if err != nil || json.Unmarshal(body, &plugin) != nil {
		return false
	}
	entry := plugin.MCPServers[serverName]
	if (entry.Command != record.Self && entry.Command != connectorlauncher.Path(a.home)) ||
		!slices.Equal(entry.Args, []string{"mcp", "codex-workflow"}) {
		return false
	}
	return a.ownsConnection(entry.Env[connectorconfig.EnvironmentKey], profile, record.PairingFile)
}

func missingCommand(command string) bool {
	if !filepath.IsAbs(command) {
		return false
	}
	_, err := os.Lstat(command)
	return errors.Is(err, os.ErrNotExist)
}

func (a *Adapter) ownsConnection(reference, profile, pairing string) bool {
	c, err := connectorconfig.Load(reference)
	return err == nil && c.Home == a.home && c.HostID == a.hostID && c.Provider == "codex" &&
		c.Profile == profile && (pairing == "" || c.PairingFile == pairing)
}

func (a *Adapter) isOwned(entry mcpConfig) bool {
	if !slices.Equal(entry.Args, []string{"mcp", "proxy"}) {
		return false
	}
	env := entry.Env
	if env[connectorconfig.EnvironmentKey] == "" && env["LAZYMIND_HOME"] == "" &&
		env["LAZYMIND_AGENT_HOST_ID"] == "" && env["LAZYMIND_AGENT_PROVIDER"] == "" {
		return a.ownedCommand(entry.Command)
	}
	profile, err := codexHome()
	if err != nil || !a.ownedCommand(entry.Command) && !missingCommand(entry.Command) {
		return false
	}
	if reference := env[connectorconfig.EnvironmentKey]; reference != "" {
		return a.ownsConnection(reference, profile, "")
	}
	return filepath.IsAbs(env["LAZYMIND_HOME"]) && filepath.Clean(env["LAZYMIND_HOME"]) == a.home &&
		env["LAZYMIND_AGENT_HOST_ID"] == a.hostID && env["LAZYMIND_AGENT_PROVIDER"] == "codex" &&
		(env["CODEX_HOME"] == "" || filepath.Clean(env["CODEX_HOME"]) == profile)
}

// A recognized registration from a different deployment can be switched
// explicitly, but cannot be disabled or refreshed by this deployment.
func (a *Adapter) canSwitchLegacy(config mcpConfig, profile string) bool {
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
