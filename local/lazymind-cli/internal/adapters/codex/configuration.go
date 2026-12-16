package codex

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/codexplugin"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/workflowconnector"
)

func (a *Adapter) inspectConfiguration(status *agentintegration.Status) []agentintegration.Inspection {
	profile, err := codexHome()
	item := agentintegration.Inspection{Path: filepath.Join(profile, "config.toml")}
	config, exists, readErr := a.getConfig()
	unreadable := err != nil || readErr != nil
	owned, mismatch, occupied := false, false, false
	var launcherErr error
	if exists {
		item.Command = config.Transport.Command
		item.Reference = config.Transport.Env[connectorconfig.EnvironmentKey]
		owned = a.ownsSavedMCP(config)
		mismatch = !owned
		occupied = !owned && !a.recognizesLegacy(config, profile)
		if owned && filepath.Clean(item.Command) == connectorlauncher.Path(a.home) {
			launcherErr = connectorlauncher.Check(a.home)
		} else if owned && !a.isOwned(config) {
			launcherErr = errors.New("the saved Codex executable was moved or removed; reconnect to repair it")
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
			if ownsPlugin && filepath.Clean(record.Self) == connectorlauncher.Path(a.home) {
				launcherErr = connectorlauncher.Check(a.home)
			}
			if ownsPlugin && !nativeEnabled && status.State != agentintegration.Failed && status.State != agentintegration.ActionRequired {
				status.State = agentintegration.Enabled
				status.Connection = &agentintegration.ConnectionStatus{MCPConfigured: true, MCPTrusted: true}
				a.inspectHostConnection(status)
				status.Issue = &agentintegration.Issue{Code: "mcp_enable_required"}
				status.Message = "Enable the installed plugin in Codex."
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
	} else if launcherErr != nil {
		item.Reason = agentintegration.ErrorReason(launcherErr)
		status.DiagnosticReason = item.Reason
		if status.Issue == nil || status.Issue.Code == workflowconnector.ConnectionPending {
			*status = agentintegration.FailError(*status, launcherErr)
			status.Issue = &agentintegration.Issue{Code: "configuration_failed"}
		}
	}
	return []agentintegration.Inspection{item}
}

func (a *Adapter) ownsPlugin(record codexplugin.Installation, profile string) bool {
	return record.Home == a.home && record.Profile == profile && a.ownedCommand(record.Self)
}

func (a *Adapter) recognizesLegacy(config mcpConfig, profile string) bool {
	if a.isOwned(config) {
		return true
	}
	if !filepath.IsAbs(config.Transport.Command) || !slices.Equal(config.Transport.Args, []string{"mcp", "proxy"}) {
		return false
	}
	env := config.Transport.Env
	if reference := env[connectorconfig.EnvironmentKey]; reference != "" {
		home := filepath.Dir(filepath.Dir(reference))
		if !filepath.IsAbs(reference) || reference != connectorconfig.Path(home, "codex", profile) ||
			(filepath.Clean(config.Transport.Command) != connectorlauncher.Path(home) && !a.ownedCommand(config.Transport.Command)) {
			return false
		}
		record, err := connectorconfig.Load(reference)
		return err == nil && record.Home == home && record.Provider == "codex" && record.Profile == profile
	}
	home, host := env["LAZYMIND_HOME"], env["LAZYMIND_AGENT_HOST_ID"]
	if !filepath.IsAbs(home) || host == "" || env["LAZYMIND_AGENT_PROVIDER"] != "codex" ||
		(env["CODEX_HOME"] != "" && filepath.Clean(env["CODEX_HOME"]) != profile) ||
		(filepath.Clean(config.Transport.Command) != connectorlauncher.Path(home) && !a.ownedCommand(config.Transport.Command)) {
		return false
	}
	savedHost, err := os.ReadFile(filepath.Join(home, "connector-host-id"))
	return err == nil && strings.TrimSpace(string(savedHost)) == host
}
