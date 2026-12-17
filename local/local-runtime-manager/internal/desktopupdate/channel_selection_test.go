//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"encoding/json"
	"reflect"
	"testing"
)

func channelFixture(t *testing.T, platform, second, third string) *policyFixture {
	t.Helper()
	var f *policyFixture
	if platform == "windows" {
		f = newWindowsPolicyManifestFixture(t)
	} else {
		f = newV2PolicyFixture(t, false)
	}
	f.config.Channel, f.policy["channel"] = "tag", "tag"
	releases := f.policy["releases"].([]any)
	releases[1].(map[string]any)["version"] = second
	releases[2].(map[string]any)["version"] = third
	edges := f.policy["edges"].([]any)
	var edge map[string]any
	raw, err := json.Marshal(edges[0])
	if err != nil || json.Unmarshal(raw, &edge) != nil {
		t.Fatal("edge fixture")
	}
	edge["targetReleaseId"] = "r3"
	edge["componentTransitions"].(map[string]any)["rag"].(map[string]any)["targetComponentsSHA256"] = fixtureArtifact("r3-components")["sha256"]
	f.policy["edges"] = append(edges, edge)
	return f
}

func channelState(t *testing.T, state LocalState, developer bool, selected string) LocalState {
	t.Helper()
	wire, err := json.Marshal(map[string]any{"developerMode": developer, "selectedReleaseId": selected})
	if err != nil || json.Unmarshal(wire, &state) != nil {
		t.Fatal("selection fixture")
	}
	return state
}

func TestChannelSelection(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for _, tc := range []struct {
			name, second, third string
			developer           bool
			selected, want      string
			choices             []string
		}{
			{"ordinary mixed", "1.1.0", "1.2.0-rc.1", false, "", "r2", nil},
			{"ordinary previews", "1.1.0-alpha.1", "1.2.0-beta.2", false, "", "", nil},
			{"stable recommended", "1.1.0", "1.2.0-rc.1", true, "", "r2", []string{"r2", "r3"}},
			{"confirm stable", "1.1.0", "1.2.0-rc.1", true, "r2", "r2", nil},
			{"dirty", "1.1.0", "1.2.0-rc.1", true, "r3", "", nil},
			{"wrong format", "1.1.0", "1.2.0-rc.1", true, "r3", "", nil},
			{"hide incompatible stable", "1.1.0-rc.1", "1.2.0", true, "", "r2", []string{"r2"}},
			{"hide incompatible preview", "1.1.0-beta.1", "1.2.0-rc.1", true, "", "r2", []string{"r2"}},
			{"nothing compatible", "1.1.0", "1.2.0-rc.1", true, "", "", nil},
			{"choose preview", "1.1.0", "1.2.0-rc.1", true, "r3", "r3", nil},
			{"choose older preview", "1.2.0-beta.2", "1.2.0-beta.10", true, "r2", "r2", nil},
			{"numeric order", "1.2.0-beta.2", "1.2.0-beta.10", true, "", "r3", []string{"r3", "r2"}},
			{"disabled since check", "1.1.0", "1.2.0-rc.1", false, "r3", "", nil},
			{"unknown selection", "1.1.0", "1.2.0-rc.1", true, "forged", "", nil},
			{"revoked", "1.1.0-alpha.2", "1.2.0-rc.1", true, "", "r2", []string{"r2"}},
			{"unreachable", "1.1.0-alpha.2", "1.2.0-rc.1", true, "", "r2", []string{"r2"}},
			{"system", "1.1.0-beta.1", "1.2.0", true, "", "r2", []string{"r2"}},
			{"downgrade", "0.9.0-beta.2", "1.2.0", true, "r2", "", nil},
			{"selected revoked", "1.1.0", "1.2.0-rc.1", true, "r3", "", nil},
			{"selected unreachable", "1.1.0", "1.2.0-rc.1", true, "r3", "", nil},
			{"no preview bridge", "1.1.0-alpha.1", "1.2.0", false, "", "", nil},
			{"stable after disabling", "1.1.0", "1.2.0-beta.1", false, "", "r2", nil},
		} {
			t.Run(platform+"/"+tc.name, func(t *testing.T) {
				f := channelFixture(t, platform, tc.second, tc.third)
				releases := f.policy["releases"].([]any)
				switch tc.name {
				case "dirty":
					f.state.Dirty = true
				case "nothing compatible":
					f.state.DataProfile = "format-v2-other"
				case "wrong format", "hide incompatible stable", "hide incompatible preview":
					edge := f.policy["edges"].([]any)[1].(map[string]any)
					edge["sourceDataProfiles"], edge["targetDataProfile"] = []string{"format-v2-other"}, "format-v2-other"
				case "revoked", "selected revoked":
					f.policy["revoked"] = []string{"r3"}
				case "unreachable", "selected unreachable", "downgrade":
					if tc.name == "downgrade" {
						f.policy["edges"] = f.policy["edges"].([]any)[1:]
					} else {
						f.policy["edges"] = f.policy["edges"].([]any)[:1]
					}
				case "system":
					releases[2].(map[string]any)["minimumSystemVersion"] = "101.0.0"
				case "no preview bridge":
					f.policy["edges"].([]any)[1].(map[string]any)["sourceReleaseId"] = "r2"
				case "stable after disabling":
					f.config.Version = "1.1.0-rc.1"
					releases[0].(map[string]any)["version"] = f.config.Version
				}
				state := channelState(t, f.state, tc.developer, tc.selected)
				d, err := Check(t.Context(), f.envelope(t), f.config, state, f.root, false, policyTime)
				if err != nil {
					t.Fatal(err)
				}
				if tc.want == "" {
					if d.Next != nil || len(d.Route) != 0 || d.Status == "direct" || d.Status == "bridge" {
						t.Fatalf("unexpected route %v (%s)", d.Route, d.Status)
					}
					if tc.name == "ordinary previews" && d.Status != "up_to_date" {
						t.Fatalf("visible preview: %s", d.Status)
					}
				} else if d.Status != "direct" || d.Next == nil || d.Next.ID != tc.want || d.Edge == nil || d.Edge.TargetID != tc.want || !reflect.DeepEqual(d.Route, []string{tc.want}) || d.TargetVersion != d.Next.Version {
					t.Fatalf("wanted %s, got %s %v", tc.want, d.Status, d.Route)
				}
				if tc.selected != "" {
					return
				}
				var view map[string]json.RawMessage
				raw, err := json.Marshal(d)
				if err != nil || json.Unmarshal(raw, &view) != nil {
					t.Fatal("invalid decision wire format")
				}
				var choices, expected []map[string]string
				if wire, ok := view["choices"]; ok && json.Unmarshal(wire, &choices) != nil {
					t.Fatal("invalid choices")
				}
				if _, ok := view["Choices"]; ok {
					t.Fatal("wrong choices key")
				}
				for _, id := range tc.choices {
					expected = append(expected, map[string]string{"releaseId": id, "version": map[string]string{"r2": tc.second, "r3": tc.third}[id]})
				}
				if !reflect.DeepEqual(choices, expected) {
					t.Fatalf("visible choices %v, want %v", choices, expected)
				}
			})
		}
	}
}

func TestChannelDownloadRechecksSelection(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for _, tc := range []struct {
			name      string
			developer bool
			selected  string
			allow     bool
		}{
			{"dirty", true, "r2", false}, {"wrong format", true, "r2", false},
			{"explicit", true, "r2", true}, {"lost eligibility", false, "r2", false}, {"no selection", true, "", false}, {"different selection", true, "r3", false},
		} {
			t.Run(platform+"/"+tc.name, func(t *testing.T) {
				var f *transferFixture
				if platform == "windows" {
					f = newWindowsManifestDownloadFixture(t)
					f.config.Channel, f.policy["channel"] = "tag", "tag"
					f.policy["releases"].([]any)[1].(map[string]any)["version"] = "1.2.0-beta.10"
				} else {
					f = newTransferFixtureForPolicy(t, channelFixture(t, "darwin", "1.2.0-beta.10", "1.2.0-beta.2"))
				}
				f.state = channelState(t, f.state, tc.developer, tc.selected)
				if tc.name == "dirty" {
					f.state.Dirty = true
				}
				if tc.name == "wrong format" {
					f.state.DataProfile = "format-v2-other"
				}
				receipt, err := f.download(t)
				if tc.allow {
					if err != nil || receipt.ReleaseID != "r2" || receipt.Version != "1.2.0-beta.10" || receipt.PackagePath == "" {
						t.Fatalf("receipt=%+v err=%v", receipt, err)
					}
				} else {
					if ErrorCode(err) != "offer_changed" || receipt.PackagePath != "" {
						t.Fatalf("unapproved download: %v %v", receipt.ReleaseID, err)
					}
					f.artifactRequests.Range(func(key, value any) bool { t.Errorf("requested %s", key); return true })
				}
			})
		}
	}
}

func TestChannelSignedHandoff(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			f := channelFixture(t, platform, "1.2.0-rc.1", "1.2.0")
			p, err := ValidatePublication(f.envelope(t), f.config, policyTime)
			if err != nil {
				t.Fatal(err)
			}
			signed, err := SignPublication(p, f.config, "key1", f.private, policyTime)
			if err != nil {
				t.Fatal(err)
			}
			selected := channelState(t, f.state, true, "r2")
			initial, err := Check(t.Context(), signed, f.config, selected, f.root, false, policyTime)
			if err != nil || initial.Next == nil || initial.Next.ID != "r2" {
				t.Fatalf("preview selection: %v %v", initial.Route, err)
			}
			accepted, err := ReadAcceptedEnvelope(f.config, f.root)
			if err != nil {
				t.Fatal(err)
			}
			for _, active := range []bool{true, false} {
				d, err := Check(t.Context(), accepted, f.config, channelState(t, f.state, active, "r2"), f.root, true, policyTime)
				if err != nil || d.PolicyDigest != initial.PolicyDigest || (active && (d.Next == nil || d.Next.ID != "r2")) || (!active && d.Next != nil) {
					t.Fatalf("handoff active=%v route=%v err=%v", active, d.Route, err)
				}
			}
		})
	}
}

func TestChannelLegacyOfficialV2DoesNotGrantDeveloperMode(t *testing.T) {
	for _, channel := range []string{"canary", "beta"} {
		f := channelFixture(t, "darwin", "1.1.0", "1.2.0-beta.1")
		f.config.Channel, f.policy["channel"] = channel, channel
		d, err := f.check(t)
		if err != nil || d.Next == nil || d.Next.ID != "r2" {
			t.Fatalf("ordinary user on %s: route %v err %v", channel, d.Route, err)
		}
	}
}

func TestChannelWindowsInFlightRecovery(t *testing.T) {
	f := newWindowsPolicyInstallProofFixture(t, "installing")
	record, err := ReadNativeRecord(f.native.root)
	if err != nil {
		t.Fatal(err)
	}
	record.Channel, f.policy.config.Channel, f.policy.policy["channel"] = "tag", "tag", "tag"
	record.TargetVersion = "1.1.0-rc.1"
	f.policy.policy["releases"].([]any)[1].(map[string]any)["version"] = record.TargetVersion
	f.policy.policy["policySequence"] = record.PolicySequence + 1
	resume := func() (Decision, error) {
		return windowsDeltaDecisionForSystem(f.policy.envelope(t), f.policy.config, record, policyTime, "10.0.22631")
	}
	d, err := resume()
	if err != nil || d.Next == nil || d.Next.ID != record.TargetReleaseID {
		t.Fatalf("in-flight preview lost: %v %v", d.Route, err)
	}
	f.policy.policy["revoked"] = []string{record.TargetReleaseID}
	if _, err := resume(); err == nil {
		t.Fatal("revoked in-flight preview admitted")
	}
}
