//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type preflightSignal func([]byte) (int, error)

func (s preflightSignal) Read(b []byte) (int, error) { return s(b) }

func TestCDCPreflightCommit(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for _, scenario := range []string{"accept", "pending", "EOF", "cancel", "changed"} {
			t.Run(platform+"/"+scenario, func(t *testing.T) {
				var f *nativeStateFixture
				bootID, wantBoot := "darwin-session-v1:12345678-1234-1234-1234-123456789abc", ""
				if platform == "windows" {
					f = newWindowsPolicyNativeManifestRecordFixture(t)
					bootID = strings.Repeat("9", 64)
					wantBoot = bootID
				} else {
					f = newNativeStateFixture(t)
				}
				f.create(t)
				pending, err := ReadNativeRecord(f.root)
				if err != nil || pending == nil {
					t.Fatal(err)
				}
				var output bytes.Buffer
				signal := preflightSignal(func(b []byte) (int, error) {
					var ready struct{ Status, TransactionID string }
					if json.Unmarshal(output.Bytes(), &ready) != nil || ready.Status != "preflight_ready" || ready.TransactionID != f.tx {
						t.Fatalf("read before ready: %s", output.Bytes())
					}
					record, err := ReadNativeRecord(f.root)
					if err != nil || record == nil || record.Phase != "pending" || record.HandoffActor != nil {
						t.Fatal("claimed before stop")
					}
					if scenario != "pending" {
						f.command(t, "installing", map[string]any{"transactionId": f.tx, "dataProfile": "format-v2-fixture", "componentMode": "absent", "sourcePaused": true, "sourceActive": 0, "bootId": bootID}, "installing", "")
					}
					if scenario == "changed" {
						record, err = ReadNativeRecord(f.root)
						if err != nil {
							t.Fatal(err)
						}
						record.PolicySequence++
						if err = os.WriteFile(f.filename, nativeJSON(t, record), 0600); err != nil {
							t.Fatal(err)
						}
						if _, err = ReadNativeRecord(f.root); err != nil {
							t.Fatal(err)
						}
					}
					return strings.NewReader(map[string]string{"accept": "1", "pending": "1", "cancel": "0", "changed": "1"}[scenario]).Read(b)
				})
				got, err := AwaitCDCInstall(t.Context(), f.root, pending, signal, &output)
				if output.Len() == 0 {
					t.Fatal("no preflight reply")
				}
				if scenario == "accept" {
					if err != nil || got == nil || got.Phase != "installing" || got.BootID != wantBoot || got.TransactionID != f.tx || got.HandoffActor != nil {
						t.Fatalf("bad handoff: %v %v", got, err)
					}
				} else if err == nil || got != nil {
					t.Fatal("accepted an unconfirmed or stale preflight")
				}
				live, err := ReadNativeRecord(f.root)
				if err != nil || live == nil || live.HandoffActor != nil {
					t.Fatal("preflight claimed the installation")
				}
			})
		}
	}
}
