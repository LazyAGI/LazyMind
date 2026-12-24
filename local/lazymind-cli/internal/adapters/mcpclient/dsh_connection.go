package mcpclient

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowhost"
)

// Inspect only the selected host. A running Web profile cannot make Desktop
// appear connected, and disk configuration alone is never an online signal.
func (a *Adapter) inspectDSHConnection(ctx context.Context, status *agentintegration.Status) {
	if status.State != agentintegration.Enabled || status.Issue != nil {
		return
	}
	status.Connection = &agentintegration.ConnectionStatus{MCPConfigured: true,
		RuntimeState: "unavailable", LazyMindState: "pending", PresentationStatus: "host-offline"}
	target := a
	desktop := a.desktopDSHMode()
	if desktop {
		target = a.forDSHProfile("desktop", "")
	}
	document, err := readYAMLDocument(target.dshConfigPath())
	if err != nil {
		dshConnectionIssue(status, "configuration_unreadable")
		return
	}
	entry := findDSHEntry(document)
	insert := mappingValue(entry, "insert")
	mcpEnabled := entry != nil && scalarValue(entry, "disabled") != "true" && insert != nil && len(insert.Content) == 1 && scalarValue(insert.Content[0], "disabled") != "true"
	var reference string
	for _, row := range yamlSequence(document).Content {
		if scalarValue(row, "id") == dshWorkflowRow {
			reference = scalarValue(mappingValue(row, "config"), "connectorConfig")
			status.Connection.MCPEnabled = mcpEnabled && scalarValue(row, "disabled") != "true"
			break
		}
	}
	if desktop {
		enabled, err := dshBundleEnabled(filepath.Dir(target.dshConfigPath()))
		if err != nil {
			dshConnectionIssue(status, "configuration_unreadable")
			return
		}
		status.Connection.MCPEnabled = status.Connection.MCPEnabled && enabled
	}
	if !status.Connection.MCPEnabled {
		dshConnectionIssue(status, "mcp_enable_required")
		return
	}
	config, err := loadLocalConnection(reference, a.home, a.hostID, DeepSeekHarness, filepath.Dir(target.dshConfigPath()))
	if err != nil || !config.Controlled {
		dshConnectionIssue(status, "configuration_unreadable")
		return
	}
	store, err := credentials.NewStore(a.home, "")
	if err != nil {
		dshConnectionIssue(status, "lazymind_unavailable")
		return
	}
	account, err := store.AccountScopeSnapshot()
	if err != nil {
		code := "lazymind_unavailable"
		if credentials.IsAuthenticationRequired(err) {
			code = "lazymind_auth_required"
		}
		dshConnectionIssue(status, code)
		return
	}
	id := strings.TrimSuffix(filepath.Base(config.PairingFile), ".json")
	pair, err := workflowhost.Load(a.home, id, account)
	if err != nil {
		code := workBuddyPairingIssue(err)
		if code == "" {
			code = "pairing_invalid"
		}
		dshConnectionIssue(status, code)
		return
	}
	if pair.Provider != string(DeepSeekHarness) || pair.Profile != config.Profile {
		dshConnectionIssue(status, "pairing_invalid")
		return
	}
	// DSH has no separate trust dialog. This field records the valid scoped
	// pairing, so consumers still require both native enablement and live control.
	status.Connection.MCPTrusted = true
	build, err := target.readDSHBuild()
	if err != nil {
		dshConnectionIssue(status, "configuration_unreadable")
		return
	}
	if selected, err := workflowconnector.Read(a.home, workflowconnector.DSHHost); err == nil &&
		(build.Release != selected.Release || build.Build != selected.Version) {
		status.Connection.RuntimeState = "connection_required"
		status.Connection.ControlReady = false
		status.Message = "Reconnect DeepSeek Harness to install the selected LazyMind plugin build " + selected.Version + "."
		return
	}
	if live, err := workflowhost.ReadRuntimeStatus(a.home, pair); err == nil {
		if build.Build != "" && !build.matchesLoad(live) {
			status.Connection.RuntimeState = "waiting"
			status.Message = "Fully quit and restart the selected DeepSeek Harness profile to load the installed LazyMind plugin."
			return
		}
		status.Connection.ControlReady = true
		status.Connection.MCPReady = &live.MCPReady
		status.Connection.RuntimeState = "connected"
		switch {
		case live.Panel == "unavailable", build.Build != "" && live.ClientBuild != "" && live.ClientBuild != build.Build:
			status.Connection.PresentationStatus = "binding-unavailable"
		case live.Panel == "access-denied", live.Panel == "unbound", live.Panel == "waiting-session":
			status.Connection.PresentationStatus = live.Panel
		default:
			status.Connection.PresentationStatus = "available"
		}
		issue := live.ConnectionIssue(pair)
		agentintegration.SetLazyMindIssue(status, issue)
		if live.ToolIssue != "" {
			live.MCPReady = false
			status.Connection.RuntimeState = "unavailable"
			status.Issue = dshIssue(live.ToolIssue, "")
			status.Message = "LazyMind workflow tools are unavailable in DeepSeek Harness. Check the plugin compatibility and registration."
		} else if !live.MCPReady {
			status.Connection.RuntimeState = "unavailable"
			if status.Issue == nil {
				status.Issue = dshIssue("mcp_unavailable", "")
			}
			status.Message = "DeepSeek Harness has not loaded the LazyMind MCP tools."
		} else if issue == "" {
			status.Message = "DeepSeek Harness is connected to LazyMind."
		} else {
			status.Message = "DeepSeek Harness session control is available. Check the LazyMind connection."
		}
		return
	}
	if build.Build != "" {
		observed, err := workflowhost.ReadLastRuntimeStatus(a.home, pair)
		if err != nil || !build.matchesLoad(observed) {
			status.Connection.RuntimeState = "waiting"
			status.Message = "Fully quit and restart the selected DeepSeek Harness profile to load the installed LazyMind plugin."
			return
		}
	}
	if desktop {
		cli, err := agentexec.FindDSHDesktopCLI()
		if err != nil {
			dshConnectionIssue(status, "process_inspection_failed")
			return
		}
		running, err := a.isDSHDesktopRunning(ctx, cli)
		if err != nil {
			dshConnectionIssue(status, "process_inspection_failed")
			return
		}
		if !running {
			status.Connection.RuntimeState = "waiting"
			status.Message = "Start DeepSeek Harness and enable the LazyMind plugin to connect."
			return
		}
	}
	dshConnectionIssue(status, "host_unavailable")
}

func (a *Adapter) isDSHDesktopRunning(ctx context.Context, cli string) (bool, error) {
	inspect := a.dshRunning
	if inspect == nil {
		inspect = agentexec.DSHDesktopRunning
	}
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return inspect(bounded, cli)
}

func dshConnectionIssue(status *agentintegration.Status, code string) {
	status.Connection.RuntimeState = "unavailable"
	status.Connection.ControlReady = false
	if code == "lazymind_auth_required" || code == "lazymind_unavailable" || code == workflowconnector.ConnectionPending {
		agentintegration.SetLazyMindIssue(status, code)
	}
	status.Issue = &agentintegration.Issue{Code: code}
	status.Message = "The DeepSeek Harness connection is unavailable. Check the installation guide and retry."
}
