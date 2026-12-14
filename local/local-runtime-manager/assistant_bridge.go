package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func (m *RuntimeManager) LocalAssistantBridge(ctx context.Context, action string, cfg RuntimeConfig, paths RuntimePaths) error {
	if cfg.Profile != "local" {
		return errors.New("assistant-bridge requires the local runtime profile")
	}
	state, err := readRuntimeState(paths.StateFile)
	if errors.Is(err, os.ErrNotExist) && action == "stop" {
		return nil
	}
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
	command := Command{
		Name: executablePath(paths.BinDir, "lazymind"),
		Dir:  paths.RepoRoot,
		Env:  []string{"LAZYMIND_RUNTIME_PROFILE=local-bridge", "LAZYMIND_ASSISTANT_ORIGIN=" + origin},
	}
	if envBool(assistantBridgeWSLEnv, false) {
		command.Name = "sh"
		command.Args = []string{filepath.Join(paths.RepoRoot, "local", "scripts", "assistant-bridge-wsl.sh"), action}
		command.Env = append(command.Env, "LAZYMIND_ASSISTANT_DEPLOYMENT=local", "LAZYMIND_FRONTEND_PORT="+strconv.Itoa(port))
	} else if action == "connect" {
		command.Args = []string{"internal", "agent", "codex", "connect"}
	} else {
		if action == "stop" {
			if _, err := os.Stat(command.Name); errors.Is(err, os.ErrNotExist) {
				return nil
			}
		}
		clientID := "local:" + paths.RepoRoot + ":" + strconv.Itoa(port)
		command.Args = []string{"assistant", action, "--client-id", clientID, "--server-url", origin}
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
	if action == "status" || action == "connect" {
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
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := m.runLocalAssistantBridge(stopCtx, "stop", state.Config.FrontendPort, paths); err != nil {
		_, _ = fmt.Fprintf(m.errOut, "Could not stop the optional developer Assistant Bridge: %v\n", err)
	}
}
