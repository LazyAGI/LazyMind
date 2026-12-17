//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCDCPreflightBindsWindowsClaim(t *testing.T) {
	for _, scenario := range []string{"exact", "replaced CDC with signed full package", "same package with changed policy"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWindowsPolicyHandoffFixture(t)
			// The live record has a valid, cached, signed full installer. Model what
			// the dispatcher saw before the worker acquired the state lock.
			processes := f.processes(t)
			confirmed := f.record(t)
			switch scenario {
			case "replaced CDC with signed full package":
				confirmed.PackagePath = filepath.Join(filepath.Dir(f.packagePath), strings.Repeat("1", 64)+cdcManifestSuffix)
			case "same package with changed policy":
				confirmed.PolicySequence++
			}
			bound, err := confirmed.WindowsHandoffDigest()
			if err != nil {
				t.Fatal(err)
			}
			current, err := f.record(t).WindowsHandoffDigest()
			if err != nil || (bound == current) != (scenario == "exact") {
				t.Fatal("worker binding does not distinguish records", err)
			}
			processes.expected = confirmed
			err = f.run(t.Context(), confirmed.TransactionID, f.source, f.worker, processes)
			if scenario == "exact" {
				if err != nil {
					t.Fatal(err)
				}
				f.assertCalls(t, "ready", "wait for A", "wait for NSIS", "launch B")
				return
			}
			if ErrorCode(err) != "update_transaction_conflict" || f.record(t).HandoffActor != nil {
				t.Fatalf("claimed another record: %v, calls %v", err, f.calls)
			}
			f.assertCalls(t)
		})
	}
}
