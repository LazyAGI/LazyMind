package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestBootstrapReportsTerminalServiceWhileWaiting(t *testing.T) {
	t.Setenv("PC_API_TOKEN", "fixture-token")
	paths := RuntimePaths{RunDir: t.TempDir()}
	resultDir, err := os.MkdirTemp(paths.RunDir, bootstrapResultsPrefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(bootstrapResultsEnv, filepath.Base(resultDir))
	raw := []byte(`{"service":"sqlite-server","wrapperCode":17,"childCode":17}`)
	if err := os.WriteFile(filepath.Join(resultDir, "123"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	var phase atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/processes" || r.Header.Get("X-PC-Token-Key") != "fixture-token" {
			http.NotFound(w, r)
			return
		}
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `{"data":[{"name":"sqlite-server","namespace":"host","status":"Restarting","is_running":false,"exit_code":1},{"name":"optional","namespace":"host","status":"Error","is_running":false,"exit_code":2}]}`)
		case 1:
			http.Error(w, "starting", http.StatusServiceUnavailable)
		case 3:
			fmt.Fprint(w, `{"data":[{"name":"sqlite-server","namespace":"host","status":"Error","is_running":false,"exit_code":0}]}`)
		case 2:
			fmt.Fprint(w, `{"data":[{"name":"sqlite-server","namespace":"host","status":"Completed","is_running":false,"exit_code":17,"pid":123}]}`)
		}
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	plan := runtimeProcessPlan{HostProcesses: []string{sqliteServerProcessName}}
	for _, n := range []int32{0, 1} {
		phase.Store(n)
		if exited := terminalBootstrapService(t.Context(), server.Client(), port, "fixture-token", plan, resultDir); exited != nil {
			t.Fatalf("premature failure: %v", exited)
		}
	}
	phase.Store(3)
	notStarted := terminalBootstrapService(t.Context(), server.Client(), port, "fixture-token", plan, resultDir)
	if notStarted == nil || !notStarted.StartFailed || notStarted.Service != sqliteServerProcessName {
		t.Fatalf("unexpected launch failure: %v", notStarted)
	}
	phase.Store(1)
	ready, stop := monitorBootstrapServices(t.Context(), port, "different-file-token", plan, resultDir)
	defer stop()
	phase.Store(2)
	select {
	case <-ready.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("continued waiting after service exit")
	}
	var exited *bootstrapServiceExit
	if !errors.As(context.Cause(ready), &exited) || exited.Service != sqliteServerProcessName || exited.ExitCode != 17 {
		t.Fatalf("unexpected failure: %v", context.Cause(ready))
	}
}

func TestServiceCommandPreservesSubprocessExitCode(t *testing.T) {
	if os.Getenv("LAZYMIND_TEST_SERVICE_EXIT_17") == "1" {
		os.Exit(17)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, "-test.run=^TestServiceCommandPreservesSubprocessExitCode$")
	cmd.Env = append(os.Environ(), "LAZYMIND_TEST_SERVICE_EXIT_17=1")
	err = cmd.Run()
	for _, command := range []string{"shell", "internal"} {
		if code := serviceCommandExitCode(command, fmt.Errorf("child exited: %w", err)); code != 17 {
			t.Fatalf("%s exit code=%d", command, code)
		}
		if code := serviceCommandExitCode(command, errors.New("failed to launch")); code != 1 {
			t.Fatalf("unexpected wrapper failure code %d", code)
		}
	}
}

func TestBootstrapUnderlyingServiceResultThroughWrappers(t *testing.T) {
	const roleKey = "LAZYMIND_TEST_STARTUP_WRAPPER_ROLE"
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(role string) *exec.Cmd {
		c := exec.CommandContext(t.Context(), self, "-test.run=^TestBootstrapUnderlyingServiceResultThroughWrappers$")
		c.Env = append(os.Environ(), roleKey+"="+role)
		return c
	}
	switch os.Getenv(roleKey) {
	case "leaf":
		n, _ := strconv.Atoi(os.Getenv("LAZYMIND_TEST_LEAF_EXIT"))
		os.Exit(n)
	case "internal":
		child := command("leaf")
		if os.Getenv("LAZYMIND_TEST_LEAF_EXIT") == "missing" {
			child.Path = filepath.Join(os.Getenv("LAZYMIND_TEST_RESULT_ROOT"), "missing-program")
		}
		runErr := child.Start()
		if runErr == nil {
			exited := make(chan error, 1)
			go func() { exited <- waitForServiceCommand(child) }()
			runErr = waitForCoreServiceHealth(t.Context(), 0, 5*time.Second, exited)
		}
		paths := RuntimePaths{RunDir: os.Getenv("LAZYMIND_TEST_RESULT_ROOT")}
		if err := writeBootstrapServiceResult(paths, coreProcessName, os.Getppid(), runErr); err != nil {
			t.Fatal(err)
		}
		os.Exit(serviceCommandExitCode("internal", runErr))
	case "shell":
		err := command("internal").Run()
		os.Exit(serviceCommandExitCode("shell", err))
	}
	for _, value := range []string{"missing", "0", "17"} {
		t.Run(value, func(t *testing.T) {
			root := t.TempDir()
			dir, err := os.MkdirTemp(root, bootstrapResultsPrefix)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(bootstrapResultsEnv, filepath.Base(dir))
			t.Setenv("LAZYMIND_TEST_RESULT_ROOT", root)
			t.Setenv("LAZYMIND_TEST_LEAF_EXIT", value)
			shell := command("shell")
			_ = shell.Run()
			if shell.ProcessState == nil {
				t.Fatal("shell never started")
			}
			wrapperCode := shell.ProcessState.ExitCode()
			if value == "17" && wrapperCode != 17 || value != "17" && wrapperCode != 1 {
				t.Fatalf("unexpected shell exit %d", wrapperCode)
			}
			fact := completedBootstrapService(dir, coreProcessName, shell.Process.Pid, wrapperCode)
			code, _ := strconv.Atoi(value)
			if fact.StartFailed != (value == "missing") || fact.ExitCode != code {
				t.Fatalf("leaf %q wrapper %d: %+v", value, wrapperCode, fact)
			}
			if _, err := os.Stat(filepath.Join(dir, strconv.Itoa(shell.Process.Pid))); err != nil {
				t.Fatal("missing internal service result", err)
			}
		})
	}
}
