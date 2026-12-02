package workflowconnector_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
)

func TestProvisionDesktopIsolatesDamagedPackagesAndKeepsLocalRepairs(t *testing.T) {
	for _, hosts := range []struct{ damaged, healthy string }{
		{"codex", "workbuddy"},
		{"workbuddy", "codex"},
	} {
		t.Run(hosts.damaged, func(t *testing.T) {
			home, distribution := t.TempDir(), t.TempDir()
			executable := filepath.Join(distribution, "lazymind")
			pack := func(host, version string) workflowconnector.Manifest {
				t.Helper()
				return connectortest.WritePackage(t, executable, host, version, map[string]string{
					"main.mjs": "// " + host + " " + version, "adapter.mjs": "", "presentation.mjs": "",
				})
			}
			selected := func(expected workflowconnector.Manifest) workflowconnector.Installation {
				t.Helper()
				got, err := workflowconnector.Resolve(home, expected.Host)
				if err != nil || got.Release != expected.Release || got.Version != expected.Version {
					t.Fatalf("%s selected %s (%s), want %s (%s): %v", expected.Host, got.Version, got.Release, expected.Version, expected.Release, err)
				}
				return got
			}

			old := pack(hosts.damaged, "0.1.0")
			otherOld := pack(hosts.healthy, "0.1.0")
			if err := workflowconnector.Provision(t.Context(), home, executable, false); err != nil {
				t.Fatal(err)
			}
			retainedEntry := selected(old).EntryPath()
			const repair = "// local repair"
			if err := os.WriteFile(retainedEntry, []byte(repair), 0600); err != nil {
				t.Fatal(err)
			}
			checkRepair := func(stage string) {
				t.Helper()
				if body, err := os.ReadFile(retainedEntry); err != nil || string(body) != repair {
					t.Fatalf("%s discarded the local repair: %q %v", stage, body, err)
				}
			}
			if err := workflowconnector.ProvisionDesktop(t.Context(), home, executable); err != nil {
				t.Fatal(err)
			}
			selected(old)
			selected(otherOld)
			checkRepair("first Desktop startup")

			next := pack(hosts.damaged, "0.2.0")
			otherNext := pack(hosts.healthy, "0.2.0")
			badEntry := filepath.Join(distribution, "workflow-connectors", hosts.damaged, next.Entry)
			if err := os.WriteFile(badEntry, []byte("// corrupted"), 0600); err != nil {
				t.Fatal(err)
			}
			err := workflowconnector.ProvisionDesktop(t.Context(), home, executable)
			if err == nil || !strings.Contains(err.Error(), "release digest mismatch") || !strings.Contains(err.Error(), filepath.Dir(badEntry)) {
				t.Fatalf("bad package was not identified: %v", err)
			}
			selected(old)
			selected(otherNext)
			checkRepair("rejected Desktop update")

			pack(hosts.damaged, "0.2.0")
			if err := workflowconnector.ProvisionDesktop(t.Context(), home, executable); err != nil {
				t.Fatal(err)
			}
			selected(next)
			selected(otherNext)
			checkRepair("repaired Desktop update")
		})
	}
}
