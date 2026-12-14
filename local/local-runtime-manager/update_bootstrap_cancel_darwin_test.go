package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func TestDarwinBootstrapSignalReleasesStartupLock(t *testing.T) {
	const fixtureDir = "LAZYMIND_TEST_DARWIN_BOOTSTRAP_DIR"
	if dir := os.Getenv(fixtureDir); dir != "" {
		paths := RuntimePaths{LogsDir: dir, StateFile: filepath.Join(dir, "state.json")}
		cli := NewCLI(io.Discard, os.Stderr, &ExecRunner{}, filepath.Join(dir, "worker"))
		err := cli.startSealedRuntime(context.Background(), RuntimeConfig{}, paths, "test-transaction")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelling bootstrap returned %v", err)
		}
		return
	}

	dir := t.TempDir()
	paths := RuntimePaths{UpLockFile: filepath.Join(dir, "up.lock")}
	worker := `#!/bin/sh
set -eu
printf '%s\n' "$$" > "$LAZYMIND_TEST_DARWIN_BOOTSTRAP_DIR/up.lock"
exec /bin/sleep 60
`
	if err := os.WriteFile(filepath.Join(dir, "worker"), []byte(worker), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDarwinBootstrapSignalReleasesStartupLock$")
	cmd.Env = append(os.Environ(), fixtureDir+"="+dir)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	var workerPID int
	for workerPID == 0 {
		if err := ctx.Err(); err != nil {
			t.Fatalf("bootstrap worker did not acquire the startup lock: %v", err)
		}
		raw, err := os.ReadFile(paths.UpLockFile)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		workerPID, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if workerPID == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	identity, err := desktopupdate.IdentifyProcess(workerPID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if alive, err := desktopupdate.SameProcess(identity); err == nil && alive {
			_ = syscall.Kill(workerPID, syscall.SIGKILL)
		}
	})
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	bootstrapErr := <-done
	release, err := acquireUpLock(paths)
	if err != nil {
		t.Fatalf("cancelled bootstrap still holds the startup lock: %v (coordinator: %v)\n%s", err, bootstrapErr, output.String())
	}
	defer release()
	if bootstrapErr != nil {
		t.Fatalf("bootstrap did not handle SIGTERM: %v\n%s", bootstrapErr, output.String())
	}
}
