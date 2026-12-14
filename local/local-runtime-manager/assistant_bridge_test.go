package main

import (
	"context"
	"errors"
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
