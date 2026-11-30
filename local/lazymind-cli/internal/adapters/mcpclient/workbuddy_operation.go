package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workbuddyhost"
	"lazymind/agentconnector/internal/workflowconnector"
)

var errWorkBuddyRegistrationOccupied = errors.New("WorkBuddy already has a different lazymind registration")
var workBuddyConfigureStartup = workbuddyhost.ConfigureStartup
var workBuddyPrepareDesktop = workbuddyhost.PrepareDesktop

func lockWorkBuddyOperation(ctx context.Context) (func(), error) {
	path := configPath(WorkBuddy) + ".lazymind-operation-lock"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	bounded, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	return localfile.LockContext(bounded, path)
}

// A missing record can be retired only when the invocation and the absolute
// reference match the exact shape written by LazyMind.
func workBuddyManagedHome(entry stdioMCPDefinition) string {
	if !isManagedProxy(entry) {
		return ""
	}
	if reference := entry.Env[connectorconfig.EnvironmentKey]; reference != "" {
		record, err := connectorconfig.Load(reference)
		if err == nil && record.Provider == string(WorkBuddy) && record.Profile == "" {
			if reference == connectorconfig.Path(record.Home, string(WorkBuddy), "") {
				return record.Home
			}
		} else if errors.Is(err, os.ErrNotExist) && filepath.IsAbs(reference) {
			home := filepath.Dir(filepath.Dir(reference))
			if reference == connectorconfig.Path(home, string(WorkBuddy), "") {
				return home
			}
		}
		return ""
	}
	home := normalizedManagedHome(entry.Env["LAZYMIND_HOME"])
	if filepath.IsAbs(home) && ownedManagedStdio(entry, home, entry.Env["LAZYMIND_AGENT_HOST_ID"], WorkBuddy, "") {
		return home
	}
	return ""
}

func replaceWorkBuddyRegistration(ctx context.Context, path string, before, after json.RawMessage) error {
	unlock, err := localfile.LockContext(ctx, path+".lazymind-lock")
	if err != nil {
		return err
	}
	defer unlock()
	root, servers, err := readJSONConfig(path)
	if err != nil {
		return err
	}
	var current, expected bytes.Buffer
	_ = json.Compact(&current, servers[serverName])
	_ = json.Compact(&expected, before)
	if !bytes.Equal(current.Bytes(), expected.Bytes()) {
		return errors.New("WorkBuddy registration changed during connection setup")
	}
	if after == nil {
		delete(servers, serverName)
	} else {
		servers[serverName] = after
	}
	return writeJSONConfig(path, root, servers)
}

func (a *Adapter) connectWorkBuddy(ctx context.Context, operation *agentintegration.Operation) (result agentintegration.Status) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	status := agentintegration.Status{Agent: string(WorkBuddy), DisplayName: "WorkBuddy"}
	defer func() {
		if result.State == agentintegration.Failed {
			if result.Issue == nil {
				code := map[string]string{"inspect": "configuration_failed", "probe": "lazymind_unavailable", "pairing": "pairing_required", "configuration": "configuration_failed", "startup": "startup_unavailable", "restart": "launch_failed", "control": "host_unavailable", "verify": "configuration_failed"}[operation.Stage]
				result.Issue = &agentintegration.Issue{Code: code}
			}
			sanitizeWorkBuddyFailure(&result)
		}
	}()
	unlock, err := lockWorkBuddyOperation(ctx)
	if err != nil {
		return workBuddyFailure(status, workBuddyLockError(err))
	}
	defer unlock()

	path := configPath(WorkBuddy)
	status = a.status(ctx)
	operation.Before = a.inspectConfiguration(&status)
	_, servers, err := readJSONConfig(path)
	if err != nil {
		return status
	}
	before := servers[serverName]
	var previousHome string
	var previousPort int
	if len(before) != 0 {
		var current stdioMCPDefinition
		if err := json.Unmarshal(before, &current); err != nil {
			return status
		}
		if !ownedManagedStdio(current, a.home, a.hostID, WorkBuddy, "") {
			previousHome = workBuddyManagedHome(current)
			if previousHome == "" {
				return status
			}
			if previousHome == a.home {
				previousHome = ""
			}
		}
		if previousHome != "" {
			previousPort = workbuddyhost.InstalledControlPort(previousHome)
		} else {
			previousPort = workbuddyhost.InstalledControlPort(a.home)
		}
	}
	if status.Enabled == nil || status.Issue != nil && status.Issue.Code == "configuration_unreadable" ||
		len(status.Requirements) == 0 || agentintegration.MissingRequirement(status.Requirements) {
		return status
	}
	status.State, status.Issue = agentintegration.Ready, nil
	operation.Enter("probe")
	if _, err := a.bridge.Probe(ctx); err != nil {
		return workBuddyFailure(status, err)
	}
	operation.Enter("compatibility")
	if err := workbuddyhost.Preflight(); err != nil {
		return workBuddyFailure(status, err)
	}
	operation.Enter("login")
	auth := workBuddyAuthentication()
	if auth.LoginRequired {
		status.State = agentintegration.ActionRequired
		status.Action = &agentintegration.Action{Kind: "login"}
		status.Issue = &agentintegration.Issue{Code: "workbuddy_login_required"}
		status.Message = workBuddyIssueMessage(status.Issue.Code)
		return status
	}
	if !auth.Ready {
		return workBuddyFailure(status, &workbuddyhost.SetupError{Code: "workbuddy_auth_unreadable", Err: errors.New(auth.Message)})
	}

	operation.Enter("pairing")
	store, err := credentials.NewStore(a.home, "")
	if err != nil {
		return workBuddyFailure(status, err)
	}
	account, err := store.AccountScope()
	if err != nil {
		return workBuddyFailure(status, &workbuddyhost.SetupError{Code: "lazymind_auth_required", Err: err})
	}
	if err := workflowconnector.Ensure(ctx, a.home, a.diagnosticExecutable(), string(WorkBuddy)); err != nil {
		return workBuddyFailure(status, &workbuddyhost.SetupError{Code: "runtime_unavailable", Err: err})
	}
	profile := filepath.Dir(path)
	config, err := workbuddyhost.Prepare(ctx, a.home, profile, account)
	if err != nil {
		return workBuddyFailure(status, err)
	}
	operation.Enter("configuration")
	if a.actualSelf != "" {
		if _, err := connectorlauncher.Publish(ctx, a.home, a.actualSelf); err != nil {
			return workBuddyFailure(status, err)
		}
	}
	if _, err := connectorconfig.Save(connectorconfig.Config{Home: a.home, Provider: string(WorkBuddy), HostID: a.hostID, Controlled: true}); err != nil {
		return workBuddyFailure(status, err)
	}

	// Preserve approval only for a relocation of this deployment's command.
	stdio := managedStdio(a.self, a.home, a.hostID, WorkBuddy)
	old, relocated, fields, err := a.jsonRelocation(servers)
	if err != nil {
		return workBuddyFailure(status, err)
	}
	if fields != nil {
		var cwd string
		if raw := fields["cwd"]; len(raw) != 0 {
			if err := json.Unmarshal(raw, &cwd); err != nil {
				return workBuddyFailure(status, err)
			}
		}
		if err := migrateWorkBuddyApproval(ctx, path, old, relocated, cwd); err != nil {
			return workBuddyFailure(status, err)
		}
	}
	after, err := json.Marshal(stdio)
	if err != nil {
		return workBuddyFailure(status, err)
	}
	operation.Enter("startup")
	restoreStartup, err := workBuddyConfigureStartup(ctx, a.home, previousHome, profile, config.CDPPort, func() error {
		operation.Enter("configuration")
		return replaceWorkBuddyRegistration(ctx, path, before, after)
	})
	if err != nil {
		result := workBuddyFailure(status, err)
		if errors.Is(err, workbuddyhost.ErrStartupRollback) {
			result.DiagnosticReason = "rollback_failed"
		}
		return result
	}

	reloadOnRollback := false
	defer func() {
		if result.State == agentintegration.Enabled {
			return
		}
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		restoreErr := replaceWorkBuddyRegistration(rollback, path, after, before)
		if restoreErr == nil {
			restoreErr = restoreStartup(rollback)
		}
		if restoreErr != nil {
			result.DiagnosticReason = "rollback_failed"
		} else if reloadOnRollback && previousPort > 0 {
			reload, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if err := workBuddyPrepareDesktop(reload, previousPort, true); err != nil {
				result.DiagnosticReason = "rollback_reload_failed"
			}
		}
	}()

	setup, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	operation.Enter("restart")
	if err := workBuddyPrepareDesktop(setup, config.CDPPort, true); err != nil {
		code := workbuddyhost.SetupIssue(err)
		reloadOnRollback = code == "launch_failed" || code == "startup_timeout"
		return workBuddyFailure(status, err)
	}
	reloadOnRollback = true
	operation.Enter("control")
	if err := workbuddyhost.WaitReady(setup, a.home, account, time.Now()); err != nil {
		return workBuddyFailure(status, err)
	}
	operation.Enter("verify")
	status = a.status(ctx)
	if status.State != agentintegration.Enabled && status.Issue == nil {
		return workBuddyFailure(status, fmt.Errorf("WorkBuddy registration did not become active after restart"))
	}
	return status
}

func workBuddyLockError(err error) error {
	code := "configuration_failed"
	if errors.Is(err, context.DeadlineExceeded) {
		code = "operation_busy"
	}
	if errors.Is(err, context.Canceled) {
		code = "operation_cancelled"
	}
	return &workbuddyhost.SetupError{Code: code, Err: err}
}
