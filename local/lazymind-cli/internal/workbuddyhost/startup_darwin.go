package workbuddyhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lazymind/agentconnector/internal/desktopsetup"
)

type launchEnvironment struct{ ctx context.Context }

func (e launchEnvironment) Get() (string, error) {
	output, err := startupLoginRun(e.ctx, "getenv", desktopDebugPortEnv)
	// launchctl returns 1 with no output for an unset variable.
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 && len(output) == 0 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read WorkBuddy launch environment: %s: %w", output, err)
	}
	return strings.TrimSpace(string(output)), nil
}
func (e launchEnvironment) Set(value string) error {
	return e.run("setenv", desktopDebugPortEnv, value)
}
func (e launchEnvironment) Unset() error { return e.run("unsetenv", desktopDebugPortEnv) }
func (e launchEnvironment) run(args ...string) error {
	output, err := startupLoginRun(e.ctx, args...)
	if err != nil {
		return fmt.Errorf("configure WorkBuddy launch environment: %s: %w", output, err)
	}
	return nil
}
func configureDesktopStartup(ctx context.Context, home string, port int, enabled bool) error {
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	unlock, err := desktopsetup.Lock(home, "workbuddy")
	if err != nil {
		return err
	}
	defer unlock()
	if err := configureLoginEnvironment(bounded, home, port, enabled); err != nil {
		return err
	}
	return updateStartupEnvironment(home, port, enabled, launchEnvironment{bounded})
}

func prepareDesktopStartup(ctx context.Context, home, previousHome string, port int) (func(context.Context) error, error) {
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path, _, err := loginEnvironmentPaths(home)
	if err != nil {
		return nil, err
	}
	restoreFile, err := snapshotStartupFile(path)
	if err != nil {
		return nil, err
	}
	restoreJournal, err := snapshotStartupFile(loginEnvironmentJournal(home))
	if err != nil {
		return nil, err
	}
	var restorePrevious, restoreEnvironment func(context.Context) error
	restore := func(ctx context.Context) error {
		err := errors.Join(restoreFile(), restoreJournal())
		if restorePrevious != nil {
			err = errors.Join(err, restorePrevious(ctx))
		}
		if restoreEnvironment != nil {
			err = errors.Join(err, restoreEnvironment(ctx))
		}
		return err
	}
	if err := configureLoginEnvironment(bounded, home, port, true); err != nil {
		return restore, err
	}
	var loginPort int
	if previousHome != "" {
		restorePrevious, loginPort, err = retireLoginEnvironment(bounded, previousHome)
		if err != nil {
			return restore, err
		}
	}
	restoreEnvironment, err = prepareStartupEnvironment(home, previousHome != "", port, launchEnvironment{bounded}, func(ctx context.Context) startupEnvironment {
		return launchEnvironment{ctx}
	}, loginPort)
	return restore, err
}

var startupPortPattern = regexp.MustCompile(desktopDebugPortEnv + ` ([0-9]{1,5})</string>`)

// A retired deployment may have lost its journal. The exact generated plist
// for its label is sufficient to identify this one LazyMind-owned login task.
func retireLoginEnvironment(ctx context.Context, home string) (func(context.Context) error, int, error) {
	path, label, err := loginEnvironmentPaths(home)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	match := startupPortPattern.FindSubmatch(body)
	if len(match) == 0 {
		return nil, 0, nil
	}
	port, _ := strconv.Atoi(string(match[1]))
	if port < 1 || port > 65535 || !bytes.Equal(body, loginEnvironmentPlist(label, port)) {
		return nil, 0, nil
	}
	restoreFile, err := snapshotStartupFile(path)
	if err != nil {
		return nil, 0, err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	_, printErr := startupLoginRun(ctx, "print", domain+"/"+label)
	if printErr == nil {
		if output, err := startupLoginRun(ctx, "bootout", domain+"/"+label); err != nil {
			return nil, 0, fmt.Errorf("remove WorkBuddy login configuration: %s: %w", output, err)
		}
	}
	restore := func(ctx context.Context) error {
		if err := restoreFile(); err != nil {
			return err
		}
		if printErr == nil {
			if output, err := startupLoginRun(ctx, "bootstrap", domain, path); err != nil {
				return fmt.Errorf("restore WorkBuddy login configuration: %s: %w", output, err)
			}
		}
		return nil
	}
	// Bootstrapping a previously loaded task can republish its configured port
	// before the surrounding rollback restores the actual pre-click setting.
	if printErr != nil {
		port = 0
	}
	return restore, port, os.Remove(path)
}

func loginEnvironmentJournal(home string) string {
	return filepath.Join(home, "workbuddy-workflow", "login-files.json")
}

var startupUserHome = os.UserHomeDir
var startupLoginRun = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
}

func loginEnvironmentPaths(home string) (string, string, error) {
	user, err := startupUserHome()
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(home))
	label := fmt.Sprintf("com.lazymind.workbuddy-startup.%x", sum[:6])
	return filepath.Join(user, "Library", "LaunchAgents", label+".plist"), label, nil
}
func configureLoginEnvironment(ctx context.Context, home string, port int, enabled bool) error {
	path, label, err := loginEnvironmentPaths(home)
	if err != nil {
		return err
	}
	files, err := desktopsetup.Load(loginEnvironmentJournal(home))
	if err != nil {
		return err
	}
	if !enabled {
		if len(files.Entries) == 0 {
			return nil
		}
		service := "gui/" + strconv.Itoa(os.Getuid()) + "/" + label
		if _, err := startupLoginRun(ctx, "print", service); err == nil {
			if output, err := startupLoginRun(ctx, "bootout", service); err != nil {
				return fmt.Errorf("remove WorkBuddy login configuration: %s: %w", output, err)
			}
		}
		return files.Restore()
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid WorkBuddy startup port")
	}
	if _, err := os.Stat(path); err == nil && len(files.Entries) == 0 {
		return fmt.Errorf("WorkBuddy login configuration already exists outside this installation")
	}
	return files.Put(path, loginEnvironmentPlist(label, port), 0600)
}

func loginEnvironmentPlist(label string, port int) []byte {
	script := "exec /bin/launchctl setenv " + desktopDebugPortEnv + " " + strconv.Itoa(port)
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(script))
	body := `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>` + label + `</string><key>ProgramArguments</key><array><string>/bin/sh</string><string>-c</string><string>` + escaped.String() + `</string></array><key>RunAtLoad</key><true/></dict></plist>`
	return []byte(body)
}

func checkDesktopStartup(ctx context.Context, home string, port int) error {
	files, err := desktopsetup.Load(loginEnvironmentJournal(home))
	if err != nil {
		return err
	}
	if err = files.Check(); err != nil {
		return err
	}
	current, err := (launchEnvironment{ctx}).Get()
	if err != nil {
		return err
	}
	if current != strconv.Itoa(port) {
		return fmt.Errorf("WorkBuddy startup environment is unavailable")
	}
	return nil
}

func readDesktopStartupPort(ctx context.Context) (string, error) {
	return (launchEnvironment{ctx}).Get()
}
