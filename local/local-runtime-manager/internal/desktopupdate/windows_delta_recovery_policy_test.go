//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsDeltaRecoveryContinuesOnlyAuthorizedInFlightEdge(t *testing.T) {
	f := newWindowsPolicyInstallProofFixture(t, "installing")
	r, err := ReadNativeRecord(f.native.root)
	if err != nil {
		t.Fatal(err)
	}
	base := f.policy.policy["edges"].([]any)[0]
	later := map[string]any{}
	for k, v := range base.(map[string]any) {
		later[k] = v
	}
	later["targetReleaseId"] = "r3"
	rag := base.(map[string]any)["componentTransitions"].(map[string]any)["rag"].(map[string]any)
	later["componentTransitions"] = map[string]any{"rag": map[string]any{"sourceClasses": rag["sourceClasses"], "targetComponentsSHA256": fixtureArtifact("r3-components")["sha256"]}}
	f.policy.policy["edges"] = []any{base, later}
	f.policy.policy["policySequence"] = r.PolicySequence + 1
	env := f.policy.envelope(t)
	fresh, err := Check(t.Context(), env, f.policy.config, f.policy.state, f.native.root, false, policyTime)
	if err != nil || fresh.Next == nil || fresh.Next.ID != "r3" {
		t.Fatalf("new downloads should select C: %+v %v", fresh, err)
	}
	resumed, err := windowsDeltaDecisionForSystem(env, f.policy.config, r, policyTime, "10.0.22631")
	if err != nil || resumed.Next == nil || resumed.Next.ID != "r2" {
		t.Fatalf("ongoing A→B should remain authorized: %+v %v", resumed, err)
	}
	if _, err := windowsDeltaDecisionForSystem(env, f.policy.config, r, policyTime, "6.1.0"); err == nil {
		t.Fatal("ignored B's minimum Windows version")
	}
	f.policy.policy["revoked"] = []string{"r2"}
	if _, err := windowsDeltaDecisionForSystem(f.policy.envelope(t), f.policy.config, r, policyTime, "10.0.22631"); err == nil {
		t.Fatal("revoked B was admitted")
	}
	f.policy.policy["revoked"] = []string{}
	f.policy.policy["edges"] = []any{later}
	if _, err := windowsDeltaDecisionForSystem(f.policy.envelope(t), f.policy.config, r, policyTime, "10.0.22631"); err == nil {
		t.Fatal("removed A→B edge was admitted")
	}
}

func TestWindowsDeltaStopsOnlyWithVerifiedUntouchedSource(t *testing.T) {
	for _, which := range []string{"safe", "optional component changed", "safe preflight failure", "missing witness", "switch already started", "source changed", "dirty data", "wrong registration", "target activation"} {
		t.Run(which, func(t *testing.T) {
			f := newWindowsPolicyInstallProofFixture(t, "installing")
			c := f.policy.config
			root := f.native.root
			r, err := ReadNativeRecord(root)
			if err != nil {
				t.Fatal(err)
			}
			f.disk.manifest["releaseId"], f.disk.manifest["version"] = c.ReleaseID, c.Version
			signed := f.disk.envelope(t, f.policy.private)
			f.disk.writeFile(t, windowsManifestName, signed)
			source := f.disk.target(t, signed)
			source.ID, source.Version = c.ReleaseID, c.Version
			user := filepath.Join(f.disk.root, "third-party.db")
			if err := os.WriteFile(user, []byte("not managed"), 0600); err != nil {
				t.Fatal(err)
			}
			if which != "missing witness" {
				phase := " prepared"
				if which == "switch already started" {
					phase = " switching"
				}
				if err := atomicWrite(windowsDeltaSwitchPath(root), []byte(r.TransactionID+phase)); err != nil {
					t.Fatal(err)
				}
			}
			if which == "source changed" {
				f.disk.writeFile(t, "LazyMind.exe", []byte("partial replacement"))
			}
			if which == "target activation" {
				r.TargetActor = &ProcessIdentity{PID: 232, StartID: 22}
			}
			data := func() (LocalState, error) {
				state := WindowsPolicyRecoverySource(r)
				state.Dirty = which == "dirty data"
				if which == "optional component changed" {
					state.Components["rag"] = "changed"
				}
				return state, nil
			}
			reg := func() error {
				if which == "wrong registration" {
					return failure("native_install_registration", nil)
				}
				return nil
			}
			reason := windowsUnownedContent
			if which == "safe preflight failure" {
				reason = windowsPreflightFailed
			}
			stopped := stopUnmodifiedWindowsDelta(t.Context(), root, f.disk.root, r, &source, c, reason, data, reg)
			active, err := ReadNativeRecord(root)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := ReadWindowsDeltaStop(root)
			if err != nil {
				t.Fatal(err)
			}
			if which == "safe" || which == "optional component changed" || which == "safe preflight failure" {
				if !WindowsDeltaSourceReleased(stopped) || ErrorCode(stopped) != reason || active != nil || receipt == nil || receipt.TransactionID != r.TransactionID || receipt.Reason != reason {
					t.Fatalf("active=%+v receipt=%+v result=%v", active, receipt, stopped)
				}
				if err := CheckStartup(t.Context(), root, r.Scope); err != nil {
					t.Fatalf("intact source fenced off: %v", err)
				}
			} else if WindowsDeltaSourceReleased(stopped) || active == nil || receipt != nil {
				t.Fatalf("unsafe release: active=%+v receipt=%+v err=%v", active, receipt, stopped)
			}
			kept, err := os.ReadFile(user)
			if err != nil || string(kept) != "not managed" {
				t.Fatal("unowned file changed", err)
			}
		})
	}
}

func TestWindowsHandoffPreservesUnownedTerminalAndPartialStates(t *testing.T) {
	for _, release := range []bool{false, true} {
		f := newWindowsPolicyHandoffFixture(t)
		actions := f.processes(t)
		actions.install = func(_ context.Context, _ string, _ []string) error {
			if !release {
				return failure(windowsUnownedContent, nil)
			}
			if err := removeNativeRecord(f.proof.native.root, f.proof.native.tx); err != nil {
				t.Fatal(err)
			}
			return failure(windowsUnownedContent, errWindowsSourceReleased)
		}
		if err := f.run(t.Context(), f.proof.native.tx, f.source, f.worker, actions); ErrorCode(err) != windowsUnownedContent {
			t.Fatalf("handoff lost conflict: %v", err)
		}
		active, err := ReadNativeRecord(f.proof.native.root)
		if err != nil {
			t.Fatal(err)
		}
		if release && active != nil || !release && (active == nil || active.Phase != "repair" || active.Reason != windowsUnownedContent) {
			t.Fatalf("released=%t active=%+v", release, active)
		}
	}
}

func TestWindowsDeltaDifferentSignedBuildCannotAuthorizeFullFallback(t *testing.T) {
	f := newInstalledManifestFixture(t)
	c := f.policy.config
	f.manifest["releaseId"], f.manifest["version"] = c.ReleaseID, c.Version
	raw := f.envelope(t, f.policy.private)
	release := f.target(t, raw)
	if err := verifyWindowsDeltaSourceBuild(raw, c, &release); err != nil {
		t.Fatal(err)
	}
	f.manifest["files"].([]map[string]any)[0]["sha256"] = fixtureArtifact("different-signed-build")["sha256"]
	other := f.envelope(t, f.policy.private)
	if err := verifyWindowsDeltaSourceBuild(other, c, &release); ErrorCode(err) != "windows_source_inventory_unknown" {
		t.Fatal("fallback from mismatched inventory", err)
	}
}

func TestRetainedWindowsUninstallerRequiresCachedFeedAndAuthorizedAncestry(t *testing.T) {
	f := newWindowsPolicyManifestFixture(t)
	c := f.config
	c.ReleaseID, c.Version = "r2", "1.1.0"
	actual := deltaTestEntry(windowsUninstallerName, "old full installer bytes")
	cache := DownloadCacheDirectory(f.root, c)
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	releases := f.policy["releases"].([]any)
	baseline := releases[0].(map[string]any)
	feed := baseline["feed"].(map[string]any)
	packageHash := baseline["package"].(map[string]any)["sha256"]
	data, err := json.Marshal(map[string]any{"windowsInventory": map[string]any{"version": 1, "targetReleaseId": "r1", "targetPackageSHA256": packageHash, "emptyDirectories": []string{}}, "windowsUninstaller": map[string]any{"size": actual.Size, "sha256": actual.SHA256}})
	if err != nil {
		t.Fatal(err)
	}
	desc := deltaTestEntry("feed.json", string(data))
	feed["size"], feed["sha256"] = desc.Size, desc.SHA256
	oldFeed := filepath.Join(cache, desc.SHA256+".feed.json")
	if err := os.WriteFile(oldFeed, data, 0600); err != nil {
		t.Fatal(err)
	}
	current := releases[1].(map[string]any)
	var b Release
	buf, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(buf, &b); err != nil {
		t.Fatal(err)
	}
	d := Decision{Source: &b, Edge: &Edge{SourceDataProfiles: []string{"format-v2-fixture"}}}
	publish := func() {
		t.Helper()
		_, err := Check(t.Context(), f.envelope(t), c, f.state, f.root, false, policyTime)
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		ok, err := authorizedHistoricalWindowsUninstaller(t.Context(), cache, c, d, actual, policyTime)
		if err != nil || ok != want {
			t.Fatalf("historical ownership=%t want %t error=%v", ok, want, err)
		}
	}
	publish()
	check(true)
	if err := os.WriteFile(oldFeed, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := os.WriteFile(oldFeed, data, 0600); err != nil {
		t.Fatal(err)
	}
	f.policy["policySequence"] = 43
	f.policy["revoked"] = []string{"r1"}
	publish()
	check(false)
	f.policy["policySequence"] = 44
	f.policy["revoked"] = []string{}
	edge := f.policy["edges"].([]any)[0].(map[string]any)
	edge["migrationProfile"] = ForwardMigrationProfile
	edge["sourceDataProfiles"] = []string{"format-v2-" + strings.Repeat("1", 64)}
	edge["targetDataProfile"] = "format-v2-" + strings.Repeat("2", 64)
	publish()
	check(false) // The historical route ends at a different installed profile.
	d.Edge.SourceDataProfiles = []string{edge["targetDataProfile"].(string)}
	check(true)
	f.policy["policySequence"] = 45
	f.policy["edges"] = []any{}
	publish()
	check(false)
}
