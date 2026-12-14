package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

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
		t.Fatalf("optional Bridge failure blocked reuse of the Local runtime: %v", err)
	}
	if !strings.Contains(output.String(), "Could not start the optional developer Assistant Bridge") {
		t.Fatalf("optional Bridge failure was not reported: %s", output.String())
	}
	for _, action := range []string{"status", "connect"} {
		if err := manager.LocalAssistantBridge(t.Context(), action, cfg, paths); err != nil {
			t.Fatalf("Assistant Bridge %s: %v", action, err)
		}
	}

	if len(runner.calls) != 3 {
		t.Fatalf("Assistant Bridge commands = %v", runner.calls)
	}
	binary := executablePath(paths.BinDir, "lazymind")
	for i, action := range []string{"start", "status"} {
		assertCommand(t, runner.calls[i], binary, "assistant", action, "--client-id", "local:"+paths.RepoRoot+":28090",
			"--server-url", "http://localhost:28090")
	}
	assertCommand(t, runner.calls[2], binary, "internal", "agent", "codex", "connect")
	for _, call := range runner.calls {
		if !containsEnv(call.Env, "LAZYMIND_RUNTIME_PROFILE=local-bridge") ||
			!containsEnv(call.Env, "LAZYMIND_ASSISTANT_ORIGIN=http://localhost:28090") {
			t.Fatalf("Assistant Bridge %v did not use the persisted environment: %v", call.Args, call.Env)
		}
	}
}

func TestLocalAssistantBridgeStopReturnsLauncherFeedback(t *testing.T) {
	t.Setenv(assistantBridgeWSLEnv, "false")
	cfg, paths, state := newRunningRuntimeFixture(t)
	cfg.FrontendPort = 8090
	state.Config.FrontendPort = 28090
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	const reply = `{"ok":true,"released":false,"running":true,"remaining_clients":1}` + "\n"
	runner := &fakeRunner{
		t: t,
		handlers: []func(Command) (CommandResult, error){
			func(Command) (CommandResult, error) { return CommandResult{Stdout: reply}, nil },
		},
	}
	manager := NewRuntimeManager(runner, "local-runtime-manager")
	var output strings.Builder
	manager.SetOutput(&output, &output)

	if err := manager.LocalAssistantBridge(t.Context(), "stop", cfg, paths); err == nil ||
		!strings.Contains(err.Error(), "unable to verify Assistant Bridge shutdown") || len(runner.calls) != 0 {
		t.Fatalf("missing launcher produced %v and %v", err, runner.calls)
	}
	binary := executablePath(paths.BinDir, "lazymind")
	if err := os.WriteFile(binary, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manager.LocalAssistantBridge(t.Context(), "stop", cfg, paths); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("Assistant Bridge commands = %v", runner.calls)
	}
	assertCommand(t, runner.calls[0], binary, "assistant", "stop", "--client-id",
		"local:"+paths.RepoRoot+":28090", "--server-url", "http://localhost:28090")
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
