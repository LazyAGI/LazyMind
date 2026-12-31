package mcpclient

import (
	"path/filepath"

	"gopkg.in/yaml.v3"

	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/connectorlauncher"
)

type configInspection struct {
	path        string
	state       managedConfigState
	err         error
	dshDocument *yaml.Node
}

func (a *Adapter) readConfiguration() []configInspection {
	paths := []string{configPath(a.kind)}
	desktop := a.desktopDSHMode()
	if desktop {
		paths = []string{filepath.Join(dshHome(), "cordis.patch.yml")}
		for _, profile := range dshDesktopProfiles {
			paths = append(paths, a.forDSHProfile(profile, "").dshConfigPath())
		}
	}
	configurations := make([]configInspection, 0, len(paths))
	for _, path := range paths {
		config := configInspection{path: path}
		if desktop {
			config.dshDocument, config.err = readYAMLDocument(path)
			if config.err == nil {
				config.state = dshConfigState(config.dshDocument, filepath.Dir(path), a.self, a.home, a.hostID)
			}
		} else {
			config.state, config.err = readManagedConfig(a.kind, path, a.self, a.home, a.hostID)
		}
		configurations = append(configurations, config)
	}
	return configurations
}

func (a *Adapter) inspectConfiguration(status *agentintegration.Status, configurations []configInspection) []agentintegration.Inspection {
	configured, unreadable, mismatch := false, false, false
	otherDeployment, occupied := false, false
	launcher := connectorlauncher.Path(a.home)
	var launcherErr error
	launcherChecked := false
	details := make([]agentintegration.Inspection, 0, len(configurations))
	for _, config := range configurations {
		state, err := config.state, config.err
		item := agentintegration.Inspection{Path: config.path, Command: state.command, Reference: state.reference}
		if item.Reference == "" {
			item.Reference = state.workflowReference
			if item.Command == "" {
				item.Command = state.workflowCommand
			}
		}

		if err != nil {
			unreadable = true
			item.Reason = agentintegration.ErrorReason(err)
		} else if state.configured || state.workflowConfigured || state.workflowMismatch {
			configured = true
			if state.configured && !state.owned || state.workflowMismatch {
				mismatch = true
				item.Reason = "installation_mismatch"
				occupied = occupied || state.configured && state.managedHome == "" || state.workflowOccupied
				otherDeployment = true
				if state.workflowMismatch && state.workflowReference != "" {
					item.Command, item.Reference = state.workflowCommand, state.workflowReference
				}
			} else if state.configured && !sameManagedPath(state.command, a.self) ||
				state.workflowConfigured && state.workflowCommand != "" && !sameManagedPath(state.workflowCommand, a.self) {
				mismatch = true
				item.Reason = "connection_mismatch"
			} else if sameManagedPath(state.command, launcher) || sameManagedPath(state.workflowCommand, launcher) {
				if !launcherChecked {
					launcherErr = a.LauncherChecks.Check(a.home)
					launcherChecked = true
				}
				if launcherErr != nil {
					item.Reason = agentintegration.ErrorReason(launcherErr)
				}
			}
		}
		details = append(details, item)
	}
	status.Enabled = &configured
	if unreadable && !configured {
		status.Enabled = nil
	}
	status.CanDisconnect = configured
	if a.desktopDSHMode() {
		status.CanConnect = status.CanConnect && !unreadable
	} else {
		status.CanConnect = !unreadable && !agentintegration.MissingRequirement(status.Requirements)
	}
	if mismatch {
		disabled := false
		status.Enabled = &disabled
		status.CanDisconnect = status.CanDisconnect && !otherDeployment && !occupied
		status.CanConnect = status.CanConnect && !occupied
		status.Connection = nil
	}
	if a.kind == WorkBuddy {
		status.CanConnect = status.CanConnect && status.Enabled != nil && len(status.Requirements) > 0
		if status.Issue != nil && (status.State == agentintegration.Failed || status.State == agentintegration.ActionRequired) {
			return details
		}
	}
	if unreadable {
		status.State = agentintegration.Failed
		status.Issue = &agentintegration.Issue{Code: "configuration_unreadable"}
		status.Message = "Unable to read integration configuration."
	} else if mismatch && (status.State != agentintegration.Failed || status.RetryAction == "") && status.State != agentintegration.ActionRequired {
		status.State = agentintegration.Conflict
		status.Issue = &agentintegration.Issue{Code: "environment_mismatch"}
		status.Message = "Existing configuration points to another LazyMind environment."
	} else if launcherErr != nil && status.State != agentintegration.ActionRequired && status.RetryAction == "" {
		*status = agentintegration.FailError(*status, launcherErr)
		status.Issue = &agentintegration.Issue{Code: "configuration_failed"}
	}
	return details
}
