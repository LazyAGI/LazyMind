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

var workBuddyConfigureStartup = workbuddyhost.ConfigureStartup
var workBuddyStartupControlPort = workbuddyhost.StartupControlPort
var workBuddyPrepareDesktop = workbuddyhost.PrepareDesktop
var workBuddyWaitReady = workbuddyhost.WaitReady

func lockWorkBuddyOperation(ctx context.Context) (func(), error) {
	path := configPath(WorkBuddy) + ".lazymind-operation-lock"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	bounded, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	return localfile.LockContext(bounded, path)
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
	configurations := a.readConfiguration()
	status, operation.Before = a.savedStatus(ctx, configurations)
	if status.Enabled == nil || status.Issue != nil && status.Issue.Code == "configuration_unreadable" ||
		len(status.Requirements) == 0 || agentintegration.MissingRequirement(status.Requirements) {
		operation.After = operation.Before
		return status
	}
	before := configurations[0].state.raw
	var current stdioMCPDefinition
	var previousHome string
	var previousPort int
	sameDeployment := false
	if len(before) != 0 {
		if err := json.Unmarshal(before, &current); err != nil {
			return status
		}
		home := managedStdioHome(current, WorkBuddy, "")
		if home == "" {
			return status
		}
		sameDeployment = ownedManagedStdio(current, a.home, a.hostID, WorkBuddy, "")
		if !sameManagedPath(home, a.home) {
			previousHome = home
		}
		previousPort = workBuddyStartupControlPort(ctx)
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

	stdio := managedStdio(a.self, a.home, a.hostID, WorkBuddy)
	after, err := json.Marshal(stdio)
	if err != nil {
		return workBuddyFailure(status, err)
	}
	var cwd string
	if sameDeployment {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(before, &fields); err != nil {
			return workBuddyFailure(status, err)
		}
		if raw := fields["cwd"]; len(raw) != 0 {
			if err := json.Unmarshal(raw, &cwd); err != nil {
				return workBuddyFailure(status, err)
			}
		}
		if err := json.Unmarshal(after, &fields); err != nil {
			return workBuddyFailure(status, err)
		}
		after, err = json.Marshal(fields)
		if err != nil {
			return workBuddyFailure(status, err)
		}
	}
	var restoreApproval func(context.Context) error
	operation.Enter("startup")
	restoreStartup, err := workBuddyConfigureStartup(ctx, a.home, previousHome, profile, config.CDPPort, func() error {
		operation.Enter("configuration")
		restoreApproval, err = updateWorkBuddyApproval(ctx, path, current, stdio, cwd, sameDeployment)
		if err != nil {
			return err
		}
		if publishErr := replaceWorkBuddyRegistration(ctx, path, before, after); publishErr != nil {
			if restoreApproval != nil {
				rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				publishErr = errors.Join(publishErr, restoreApproval(rollback))
			}
			return publishErr
		}
		return nil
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
			if restoreApproval != nil {
				restoreErr = restoreApproval(rollback)
			}
			restoreErr = errors.Join(restoreErr, restoreStartup(rollback))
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
	if err := workBuddyWaitReady(setup, a.home, account, time.Now()); err != nil {
		return workBuddyFailure(status, err)
	}
	operation.Enter("verify")
	status = a.verifyStatus(ctx, operation)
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
