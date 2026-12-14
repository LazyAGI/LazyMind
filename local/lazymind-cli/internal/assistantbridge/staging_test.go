package assistantbridge

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/connectorlauncher"
)

func TestPruneOnlyUnreferencedDirectBuilds(t *testing.T) {
	home := t.TempDir()
	if runtime.GOOS != "windows" {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(home, alias); err != nil {
			t.Fatal(err)
		}
		home = alias
	}
	stage := func(c string) string {
		dir := filepath.Join(home, "bridge", "bin", strings.Repeat(c, 64))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	current, previous, target, stale := stage("a"), stage("b"), stage("c"), stage("d")
	for _, dir := range []string{previous, target, stale} {
		if err := os.WriteFile(filepath.Join(dir, directBuildMarker), []byte(filepath.Base(dir)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(target, "lazymind")
	if err := os.WriteFile(executable, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := connectorlauncher.Publish(t.Context(), home, executable); err != nil {
		t.Fatal(err)
	}
	pruneStagedBuilds(home, filepath.Base(current), filepath.Base(previous))
	if mayHaveLegacyBuilds(home) {
		t.Fatal("published direct builds triggered legacy discovery")
	}
	legacy := stage("e")
	if !mayHaveLegacyBuilds(home) {
		t.Fatal("unmarked build did not trigger legacy discovery")
	}
	pruneStagedBuilds(home, filepath.Base(current), filepath.Base(previous))
	for _, dir := range []string{current, previous, target, legacy, stale} {
		if _, err := os.Stat(dir); dir == stale && !os.IsNotExist(err) || dir != stale && err != nil {
			t.Errorf("unexpected build retention for %s: %v", dir, err)
		}
	}
}
