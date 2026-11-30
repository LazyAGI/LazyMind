package workbuddyhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"lazymind/agentconnector/internal/desktopsetup"

	"lazymind/agentconnector/internal/localfile"
)

const desktopDebugPortEnv = "WORKBUDDY_REMOTE_DEBUGGING_PORT"

type startupEnvironment interface {
	Get() (string, error)
	Set(string) error
	Unset() error
}

type startupOwnership struct {
	Previous string `json:"previous"`
	Managed  string `json:"managed"`
}

var ErrStartupRollback = errors.New("restore WorkBuddy startup settings")

// ConfigureStartup stages the host settings before publishing the registration.
// It holds the same setup lock as startup migration until publication finishes.
func ConfigureStartup(ctx context.Context, home, previousHome, profile string, port int, publish func() error) (func(context.Context) error, error) {
	if previousHome != "" {
		current, currentErr := os.Stat(home)
		previous, previousErr := os.Stat(previousHome)
		if currentErr == nil && previousErr == nil && os.SameFile(current, previous) {
			previousHome = ""
		}
	}
	unlock, err := lockStartupHomes(home, previousHome)
	if err != nil {
		return nil, setupError("startup_unavailable", err)
	}
	defer unlock()
	restoreSettings, err := retireLegacyPlugins(profile)
	var restoreDesktop func(context.Context) error
	restore := func(ctx context.Context) error {
		var err error
		if restoreDesktop != nil {
			err = restoreDesktop(ctx)
		}
		if restoreSettings != nil {
			err = errors.Join(err, restoreSettings())
		}
		return err
	}
	if err != nil {
		err = setupError("configuration_failed", err)
	} else {
		restoreDesktop, err = prepareDesktopStartup(ctx, home, previousHome, port)
		if err != nil {
			err = setupError("startup_unavailable", err)
		} else {
			err = publish()
		}
	}
	if err != nil {
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if restoreErr := restore(rollback); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: %v", ErrStartupRollback, restoreErr))
		}
		return nil, err
	}
	return func(ctx context.Context) error {
		unlock, err := lockStartupHomes(home, previousHome)
		if err != nil {
			return err
		}
		defer unlock()
		return restore(ctx)
	}, nil
}

func lockStartupHomes(home, previousHome string) (func(), error) {
	unlock, err := desktopsetup.Lock(home, "workbuddy")
	if err != nil {
		return nil, err
	}
	if previousHome == "" {
		return unlock, nil
	}
	if _, err := os.Stat(filepath.Dir(ConfigPath(previousHome))); os.IsNotExist(err) {
		return unlock, nil
	} else if err != nil {
		unlock()
		return nil, err
	}
	unlockPrevious, err := desktopsetup.Lock(previousHome, "workbuddy")
	if err != nil {
		unlock()
		return nil, err
	}
	return func() { unlockPrevious(); unlock() }, nil
}

func snapshotStartupFile(path string) (func() error, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return func() error {
			err := os.Remove(path)
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular WorkBuddy startup file: %s", path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return func() error { return localfile.Write(path, body, info.Mode().Perm()) }, nil
}

func startupOwnershipPath(home string) string {
	return filepath.Join(home, "workbuddy-workflow", "startup-environment.json")
}

func readStartupOwnership(path string) (startupOwnership, error) {
	var owned startupOwnership
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return owned, nil
	}
	if err != nil {
		return owned, err
	}
	if json.Unmarshal(body, &owned) != nil {
		return owned, fmt.Errorf("invalid WorkBuddy startup ownership")
	}
	return owned, nil
}

func prepareStartupEnvironment(home, previousHome string, port int, env startupEnvironment, rollbackEnv func(context.Context) startupEnvironment) (func(context.Context) error, error) {
	path := startupOwnershipPath(home)
	restore, err := snapshotStartupFile(path)
	if err != nil {
		return nil, err
	}
	value, err := env.Get()
	if err != nil {
		return nil, err
	}
	var previous startupOwnership
	var restorePrevious func() error
	previousPath := startupOwnershipPath(previousHome)
	if previousHome != "" {
		// Previous records may have disappeared with their deployment. Transfer
		// the baseline only while the actual environment matches their setting.
		previous, err = readStartupOwnership(previousPath)
		if err == nil && previous.Managed != "" && previous.Managed == value {
			restorePrevious, err = snapshotStartupFile(previousPath)
			if err != nil {
				return nil, err
			}
		}
	}
	rollback := func(ctx context.Context) error {
		environment := rollbackEnv(ctx)
		current, err := environment.Get()
		if err == nil && current != value && current == strconv.Itoa(port) {
			if value == "" {
				err = environment.Unset()
			} else {
				err = environment.Set(value)
			}
		} else if err == nil {
			err = refreshStartupEnvironment(environment)
		}
		err = errors.Join(err, restore())
		if restorePrevious != nil {
			err = errors.Join(err, restorePrevious())
		}
		return err
	}
	if restorePrevious != nil {
		body, _ := json.Marshal(previous)
		if err := writeAtomic(path, body); err != nil {
			return rollback, err
		}
	}
	if err := updateStartupEnvironment(home, port, true, env); err != nil {
		return rollback, err
	}
	if restorePrevious != nil {
		err = os.Remove(previousPath)
	}
	return rollback, err
}

// WorkBuddy reads this variable itself before Electron startup. Keep ownership
// outside the app bundle so upgrades do not erase it and disable can restore it.
func updateStartupEnvironment(home string, port int, enabled bool, env startupEnvironment) error {
	path := startupOwnershipPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	unlock, err := localfile.Lock(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	owned, err := readStartupOwnership(path)
	if err != nil {
		return err
	}
	if !enabled && owned.Managed == "" {
		return nil
	}
	current, err := env.Get()
	if err != nil {
		return err
	}
	if !enabled {
		if current == owned.Managed {
			if owned.Previous == "" {
				err = env.Unset()
			} else {
				err = env.Set(owned.Previous)
			}
			if err != nil {
				return err
			}
		} else if err := refreshStartupEnvironment(env); err != nil {
			// A prior restore may have written the registry but failed to
			// notify Explorer. Keep ownership until publication succeeds.
			return err
		}
		return os.Remove(path)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid WorkBuddy startup port")
	}
	desired := strconv.Itoa(port)
	if current == desired {
		// A previous write may have succeeded while notifying the desktop
		// failed. Retry publication without taking ownership of user settings.
		return refreshStartupEnvironment(env)
	}
	// An empty value is expected after logout; reinstall our setting then. Do
	// not replace an environment value someone else changed while enabled.
	if owned.Managed != "" && current != "" && current != owned.Managed {
		return fmt.Errorf("WorkBuddy startup environment changed outside LazyMind")
	}
	if owned.Managed == "" {
		owned.Previous = current
	}
	owned.Managed = desired
	body, _ := json.Marshal(owned)
	if err := writeAtomic(path, body); err != nil {
		return err
	}
	return env.Set(desired)
}

func refreshStartupEnvironment(env startupEnvironment) error {
	if publisher, ok := env.(interface{ Refresh() error }); ok {
		return publisher.Refresh()
	}
	return nil
}
