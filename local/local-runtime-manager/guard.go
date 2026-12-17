package main

import (
	"context"
	"fmt"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

type runtimeDownFunc func(context.Context, RuntimeConfig, RuntimePaths) error
type ownerAliveFunc func(int) bool

const defaultGuardPollInterval = time.Second

func runRuntimeGuard(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, ownerPID int, pollInterval time.Duration, ownerAlive ownerAliveFunc, down runtimeDownFunc) error {
	if ownerPID <= 0 {
		return fmt.Errorf("--owner-pid must be positive")
	}
	if err := validateRequestedRuntimeOwner(cfg); err != nil {
		return err
	}
	if pollInterval <= 0 {
		pollInterval = defaultGuardPollInterval
	}
	if ownerAlive == nil {
		ownerAlive = ownerProcessAlive
	}
	if down == nil {
		return fmt.Errorf("runtime down function is required")
	}
	// Capture the creation identity while the application still exists.
	owner, _ := desktopupdate.IdentifyProcess(ownerPID)
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if !ownerAlive(ownerPID) {
			if owner.StartID != 0 && updateShutdownConfirmed(cfg, paths, owner) {
				return nil
			}
			return down(context.Background(), cfg, paths)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func updateShutdownConfirmed(cfg RuntimeConfig, paths RuntimePaths, owner desktopupdate.ProcessIdentity) bool {
	if cfg.Profile != "desktop" {
		return false
	}
	state, err := readRuntimeState(paths.StateFile)
	if err != nil || state.Profile != "desktop" || state.OverallStatus != "stopped" ||
		activeRuntimeOwnershipError(state, cfg) != nil || !sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot) {
		return false
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return false
	}
	r, err := desktopupdate.ReadNativeRecord(root)
	if err != nil || r == nil || r.Phase != "installing" || r.SourceActor == nil || *r.SourceActor != owner ||
		r.SourceOwnerDigest != digestOwner(cfg.OwnerToken) || !sameRuntimePath(r.InstallationRoot, paths.ResourcesRoot) ||
		!sameRuntimePath(r.RuntimeRoot, paths.RuntimeRoot) || r.TargetActor != nil || r.RepairTarget != nil {
		return false
	}
	// Windows and the macOS test installer acknowledge the transaction
	// through a separate worker. A crash before that claim still needs Down.
	if r.Mode == "windows-policy" || (r.Platform == "darwin" && desktopupdate.UnsignedTestBuild) {
		return r.HandoffActor != nil && r.HandoffActor.PID > 0 && r.HandoffActor.StartID != 0 &&
			*r.HandoffActor != owner && !r.WindowsInstallVerified && len(r.Activation) == 0 && r.Reason == "" && r.Owner == ""
	}
	return r.AwaitingHandoff()
}

func ownerProcessAlive(pid int) bool {
	return processAlive(pid)
}
