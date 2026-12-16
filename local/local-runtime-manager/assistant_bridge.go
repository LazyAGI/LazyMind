package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	localAssistantBridgeEnv = "LAZYMIND_LOCAL_ASSISTANT_BRIDGE"
	assistantBridgeWSLEnv   = "LAZYMIND_ASSISTANT_WSL"
)

func frontendOrigin(port int) string {
	return "http://localhost:" + strconv.Itoa(port)
}

func localAssistantDeploymentID(runtimeRoot string) string {
	root := filepath.Clean(runtimeRoot)
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	return fmt.Sprintf("local-%x", sha256.Sum256([]byte(root)))
}

func (m *RuntimeManager) LocalAssistantBridge(ctx context.Context, action string, cfg RuntimeConfig, paths RuntimePaths) error {
	if cfg.Profile != "local" {
		return errors.New("assistant-bridge requires the local runtime profile")
	}
	state, err := readRuntimeState(paths.StateFile)
	if err != nil {
		return fmt.Errorf("read Local runtime state for Assistant Bridge: %w", err)
	}
	if err := activeRuntimeOwnershipError(state, cfg); err != nil {
		return err
	}
	if state.Config.FrontendPort <= 0 || state.Config.FrontendPort > 65535 {
		return errors.New("Local runtime state does not record a valid frontend port")
	}
	if (action == "start" || action == "connect") &&
		(state.OverallStatus != "ready" || state.ProcessCompose.APIPort <= 0 ||
			!m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond) ||
			!m.probeFrontend(state.Config.FrontendPort, 500*time.Millisecond)) {
		return errors.New("Local runtime must be ready to start or connect its Assistant Bridge")
	}
	return m.runLocalAssistantBridge(ctx, action, state.Config.FrontendPort, paths)
}

func (m *RuntimeManager) runLocalAssistantBridge(ctx context.Context, action string, port int, paths RuntimePaths) error {
	origin := frontendOrigin(port)
	deploymentID := localAssistantDeploymentID(paths.RuntimeRoot)
	ownerID := localAssistantDeploymentID(paths.RepoRoot)
	if action != "start" && action != "connect" {
		origin = ""
	}
	command := Command{
		Name: executablePath(paths.BinDir, "lazymind"),
		Dir:  paths.RepoRoot,
		Env: []string{
			"LAZYMIND_RUNTIME_PROFILE=local-bridge", "LAZYMIND_ASSISTANT_ORIGIN=" + origin,
			"LAZYMIND_ASSISTANT_DEPLOYMENT_ID=" + deploymentID,
			"LAZYMIND_ASSISTANT_OWNER_ID=" + ownerID,
		},
	}
	if envBool(assistantBridgeWSLEnv, false) {
		command.Name = "sh"
		command.Args = []string{filepath.Join(paths.RepoRoot, "local", "scripts", "assistant-bridge-wsl.sh"), action}
		command.Env = append(command.Env, "LAZYMIND_ASSISTANT_DEPLOYMENT=local")
	} else if action == "connect" {
		probe := command
		probe.Args = []string{"assistant", "status", "--client-id", ownerID, "--server-url", origin}
		if result, err := m.runner.Run(ctx, probe); err != nil {
			return fmt.Errorf("verify Local Assistant Bridge before connecting: %w (%s)", err, commandResultDetail(result))
		}
		command.Args = []string{"internal", "agent", "codex", "connect"}
	} else {
		if action == "stop" {
			if _, err := os.Stat(command.Name); err != nil {
				return fmt.Errorf("unable to verify Assistant Bridge shutdown: %w", err)
			}
		}
		command.Args = []string{"assistant", action, "--client-id", ownerID}
		if origin != "" {
			command.Args = append(command.Args, "--server-url", origin)
		}
	}
	if action == "stop" {
		stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ctx = stopCtx
	}
	result, err := m.runner.Run(ctx, command)
	if result.Stderr != "" {
		_, _ = io.WriteString(m.errOut, result.Stderr)
	}
	if err != nil {
		if details := strings.TrimSpace(result.Stdout); details != "" {
			_, _ = fmt.Fprintln(m.errOut, details)
		}
		return fmt.Errorf("Assistant Bridge %s: %w", action, err)
	}
	if action != "start" {
		_, _ = io.WriteString(m.out, result.Stdout)
	}
	return nil
}

func (m *RuntimeManager) startOptionalLocalAssistantBridge(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) {
	if cfg.Profile != "local" || os.Getenv(localAssistantBridgeEnv) != "start" {
		return
	}
	if err := m.runLocalAssistantBridge(ctx, "start", cfg.FrontendPort, paths); err != nil {
		_, _ = fmt.Fprintf(m.errOut, "Could not start the optional developer Assistant Bridge: %v\n", err)
		return
	}
	_, _ = fmt.Fprintln(m.out, "Assistant Bridge ready")
}

func (m *RuntimeManager) stopOptionalLocalAssistantBridge(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, state RuntimeState) {
	if cfg.Profile != "local" || os.Getenv(localAssistantBridgeEnv) == "" ||
		state.OverallStatus == "unknown" || state.Config.FrontendPort <= 0 ||
		state.Config.FrontendPort > 65535 || activeRuntimeOwnershipError(state, cfg) != nil {
		return
	}
	if err := m.runLocalAssistantBridge(context.WithoutCancel(ctx), "stop", state.Config.FrontendPort, paths); err != nil {
		_, _ = fmt.Fprintf(m.errOut, "Could not stop the optional developer Assistant Bridge: %v\n", err)
	}
}
