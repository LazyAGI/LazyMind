package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Runtime startup and shutdown may also launch unrelated services.
func assertAssistantCommands(t *testing.T, calls []Command, paths RuntimePaths, frontendPort int, actions ...string) {
	t.Helper()
	binary := executablePath(paths.BinDir, "lazymind")
	port := strconv.Itoa(frontendPort)
	for _, call := range calls {
		if call.Name != binary {
			continue
		}
		if len(actions) == 0 {
			t.Fatalf("unexpected Assistant Bridge command %v", call.Args)
		}
		action := actions[0]
		origin := ""
		if action == "start" || action == "connect" || action == "verify" {
			origin = "http://localhost:" + port
		}
		if action == "connect" {
			assertCommand(t, call, binary, "internal", "agent", "codex", "connect")
		} else {
			if action == "verify" {
				action = "status"
			}
			args := []string{"assistant", action, "--client-id", localAssistantDeploymentID(paths.RepoRoot)}
			if origin != "" {
				args = append(args, "--server-url", origin)
			}
			assertCommand(t, call, binary, args...)
		}
		if !containsEnv(call.Env, "LAZYMIND_RUNTIME_PROFILE=local-bridge") || !containsEnv(call.Env, "LAZYMIND_ASSISTANT_ORIGIN="+origin) ||
			!containsEnv(call.Env, "LAZYMIND_ASSISTANT_DEPLOYMENT_ID="+localAssistantDeploymentID(paths.RuntimeRoot)) {
			t.Fatalf("Assistant Bridge %v did not use %s", call.Args, origin)
		}
		actions = actions[1:]
	}
	if len(actions) > 0 {
		t.Fatalf("missing Assistant Bridge commands %v", actions)
	}
}

func TestExistingLocalRuntimeAssistantBridgeUsesPersistedOrigin(t *testing.T) {
	t.Setenv(localAssistantBridgeEnv, "start")
	t.Setenv(assistantBridgeWSLEnv, "false")
	cfg, paths, state := newRunningRuntimeFixture(t)
	cfg.FrontendPort = 8090
	state.Config.FrontendPort = 28090
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{
		t: t,
		handlers: []func(Command) (CommandResult, error){
			func(Command) (CommandResult, error) { return CommandResult{}, errors.New("startup failed") },
		},
	}
	manager := NewRuntimeManager(runner, "local-runtime-manager")
	manager.probeAPI = func(int, time.Duration) bool { return true }
	manager.probeFrontend = func(port int, _ time.Duration) bool { return port == 28090 }
	manager.runtimeReady = func(context.Context, RuntimeConfig, RuntimePaths) bool { return true }
	var output strings.Builder
	manager.SetOutput(&output, &output)
	if err := manager.Up(t.Context(), cfg, paths); err != nil {
		t.Fatalf("optional Assistant Bridge failure blocked reuse of the Local runtime: %v", err)
	}
	if !strings.Contains(output.String(), "Could not start the optional developer Assistant Bridge") {
		t.Fatalf("optional Assistant Bridge failure was not reported: %s", output.String())
	}
	for _, action := range []string{"status", "connect"} {
		if err := manager.LocalAssistantBridge(t.Context(), action, cfg, paths); err != nil {
			t.Fatalf("Assistant Bridge %s: %v", action, err)
		}
	}

	runner.assertCommandCount(4)

	// A missing launcher must report failure without running another command.
	if err := manager.LocalAssistantBridge(t.Context(), "stop", cfg, paths); err == nil ||
		!strings.Contains(err.Error(), "unable to verify Assistant Bridge shutdown") {
		t.Fatalf("missing launcher produced %v", err)
	}
	runner.assertCommandCount(4)
	if err := os.WriteFile(executablePath(paths.BinDir, "lazymind"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	const reply = `{"ok":true,"released":false,"running":true,"remaining_clients":1}` + "\n"
	runner.handlers = append(runner.handlers, func(Command) (CommandResult, error) {
		return CommandResult{Stdout: reply}, nil
	})
	if err := manager.LocalAssistantBridge(t.Context(), "stop", cfg, paths); err != nil {
		t.Fatal(err)
	}
	runner.assertCommandCount(5)
	assertAssistantCommands(t, runner.calls, paths, 28090, "start", "status", "verify", "connect", "stop")
	if output.String() != reply {
		t.Fatalf("Assistant Bridge output = %q, want %q", output.String(), reply)
	}
}

func TestRuntimeManagerDownCompletesWhenAssistantBridgeStopCannotBeVerified(t *testing.T) {
	t.Setenv(localAssistantBridgeEnv, "stop")
	t.Setenv(assistantBridgeWSLEnv, "false")
	cfg, paths, _ := newRunningRuntimeFixture(t)
	manager := NewRuntimeManager(&fakeRunner{t: t}, "local-runtime-manager")
	manager.probeAPI = func(int, time.Duration) bool { return false }
	manager.processScanner = func(RuntimePaths) ([]LocalProcessRecord, error) { return nil, nil }

	if err := manager.Down(t.Context(), cfg, paths); err == nil ||
		!strings.Contains(err.Error(), "unable to verify Assistant Bridge shutdown") {
		t.Fatalf("local-down did not report the missing Assistant Bridge launcher: %v", err)
	}
	state, err := readRuntimeState(paths.StateFile)
	if err != nil || state.OverallStatus != "stopped" || state.Diagnostic != nil {
		t.Fatalf("Local Runtime state = %+v, err = %v", state, err)
	}
}
