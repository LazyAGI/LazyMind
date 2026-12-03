package workbuddyhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoginEnvironmentPersistsWithoutLazyMindAndHonorsExplicitDisable(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "state with ' quote")
	oldHome, oldRun := startupUserHome, startupLoginRun
	startupUserHome = func() (string, error) { return root, nil }
	startupLoginRun = func(context.Context, ...string) ([]byte, error) { return nil, fmt.Errorf("no loaded job in fixture") }
	t.Cleanup(func() { startupUserHome = oldHome; startupLoginRun = oldRun })

	if err := configureLoginEnvironment(context.Background(), home, 9333, true); err != nil {
		t.Fatal(err)
	}
	path, _, _ := loginEnvironmentPaths(home)
	if output, err := exec.Command("/usr/bin/plutil", "-lint", path).CombinedOutput(); err != nil {
		t.Fatalf("invalid login job %s %v", output, err)
	}
	body, err := exec.Command("/usr/bin/plutil", "-extract", "ProgramArguments.2", "raw", "-o", "-", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	// Substitute only the effect, executing the actual generated login command.
	marker := filepath.Join(root, "restored")
	script := strings.Replace(string(body), "exec /bin/launchctl setenv WORKBUDDY_REMOTE_DEBUGGING_PORT 9333", "touch '"+marker+"'", 1)
	if output, err := exec.Command("/bin/sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("login script %s %v", output, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("login job did not restore the environment")
	}
	if err := configureLoginEnvironment(context.Background(), home, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("login job not removed")
	}
}

func TestLoginEnvironmentHandoffRestoresOrphanedManagedJob(t *testing.T) {
	root := t.TempDir()
	oldHome, currentHome := filepath.Join(root, "old"), filepath.Join(root, "current")
	oldUser, oldRun := startupUserHome, startupLoginRun
	startupUserHome = func() (string, error) { return root, nil }
	t.Cleanup(func() { startupUserHome, startupLoginRun = oldUser, oldRun })

	ctx := t.Context()
	oldPath, oldLabel, err := loginEnvironmentPaths(oldHome)
	if err != nil {
		t.Fatal(err)
	}
	if err := configureLoginEnvironment(ctx, oldHome, 9333, true); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(oldHome); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(oldHome, oldHome); err != nil {
		t.Fatal(err)
	}
	port, loaded := "9888", true
	startupLoginRun = func(_ context.Context, args ...string) ([]byte, error) {
		switch args[0] {
		case "print", "bootout":
			if !loaded || !strings.HasSuffix(args[1], "/"+oldLabel) {
				return nil, fmt.Errorf("job not loaded: %v", args)
			}
			if args[0] == "bootout" {
				loaded = false
			}
		case "bootstrap":
			if args[2] != oldPath {
				return nil, fmt.Errorf("unexpected job: %v", args)
			}
			loaded = true
			port = "9333"
		case "getenv":
			return []byte(port), nil
		case "setenv":
			port = args[2]
		default:
			t.Fatalf("unexpected launchctl operation %v", args)
		}
		return nil, nil
	}
	currentPath, _, err := loginEnvironmentPaths(currentHome)
	if err != nil {
		t.Fatal(err)
	}
	commitErr := fmt.Errorf("failed to write MCP configuration")
	if _, err := ConfigureStartup(ctx, currentHome, oldHome, root, 9444, func() error {
		if loaded || port != "9444" {
			t.Fatalf("startup was not prepared before publication: port=%s old loaded=%v", port, loaded)
		}
		return commitErr
	}); !errors.Is(err, commitErr) {
		t.Fatalf("expected the publication error, got %v", err)
	}
	if _, err := os.Stat(currentPath); !os.IsNotExist(err) {
		t.Fatalf("failed publication left the new login task: %v", err)
	}
	if _, err := os.Stat(oldPath); err != nil || !loaded || port != "9888" {
		t.Fatalf("old login task and port were not restored: %v, port=%s loaded=%v", err, port, loaded)
	}
	if _, err := ConfigureStartup(ctx, currentHome, oldHome, root, 9444, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) || loaded {
		t.Fatalf("old job survived successful transfer: %v, loaded=%v", err, loaded)
	}
	if _, err := os.Stat(currentPath); err != nil || port != "9444" {
		t.Fatalf("current job missing: %v, port=%s", err, port)
	}
}
