package agentexec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type DesktopApplication struct {
	PackageNames    []string
	BindingTarget   BindingTarget
	ExecutableNames []string
	Protocols       []string
	DisplayNames    []string
	StatePaths      []string
	// RequireNamedExecutable makes Windows discovery check the installed executable
	// instead of treating a matching registry display name as sufficient.
	RequireNamedExecutable bool
}

func WorkBuddyDesktopApplication() DesktopApplication {
	return DesktopApplication{
		BindingTarget:          WorkBuddyDesktop,
		DisplayNames:           []string{"WorkBuddy", "WorkBuddy CN", "WorkBuddy AI"},
		ExecutableNames:        []string{"WorkBuddy.exe", "WorkBuddy CN.exe", "WorkBuddyAI.exe"},
		RequireNamedExecutable: true,
	}
}

type DesktopApplicationState struct {
	Installed   bool
	Initialized bool
}

func InspectDesktopApplication(spec DesktopApplication) (DesktopApplicationState, error) {
	state := DesktopApplicationState{}
	initialized := anyPathExists(spec.StatePaths)
	if spec.BindingTarget != "" {
		path, found, err := ExecutableBinding(spec.BindingTarget)
		if err != nil {
			return state, err
		}
		if found {
			if _, err := ResolveDesktopApplication(path); err == nil {
				state.Installed = true
			}
		}
	}
	if !state.Installed {
		state.Installed = platformDesktopInstalled(spec, initialized)
	}
	state.Initialized = state.Installed && initialized
	return state, nil
}

func FindDesktopApplication(spec DesktopApplication) (string, error) {
	if spec.BindingTarget != "" {
		path, found, err := ExecutableBinding(spec.BindingTarget)
		if err != nil {
			return "", err
		}
		if found {
			return ResolveDesktopApplication(path)
		}
	}
	if path := platformDesktopApplication(spec); path != "" {
		return path, nil
	}
	return "", fmt.Errorf("desktop application is not installed")
}

// FindDesktopApplications honors a selected desktop installation; automatic
// discovery considers matching coexisting applications such as ChatGPT and Codex.
func FindDesktopApplications(ctx context.Context, spec DesktopApplication) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if spec.BindingTarget != "" {
		path, found, err := ExecutableBinding(spec.BindingTarget)
		if err != nil {
			return nil, err
		}
		if found {
			resolved, err := ResolveDesktopApplication(path)
			if err != nil {
				return nil, err
			}
			return []string{resolved}, nil
		}
	}
	paths := platformDesktopApplications(ctx, spec)
	return paths, ctx.Err()
}

func ResolveDesktopApplication(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("desktop application path is empty")
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		if runtime.GOOS == "darwin" && strings.EqualFold(filepath.Ext(abs), ".app") {
			return filepath.Clean(abs), nil
		}
		return "", fmt.Errorf("%s is not a desktop application", abs)
	}
	return ResolveExecutable(abs)
}

func anyPathExists(paths []string) bool {
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}
