package main

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func TestStableTagCoverageBeforePublication(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		for _, scenario := range []string{"first", "first upgrade", "missing edge only", "forward chain", "incoming reversed", "complete forward", "old omitted", "preview omitted", "wrong historical format", "wrong incoming format", "only stable bridge", "other signer", "revoked", "preview target"} {
			t.Run(platform+"/"+scenario, func(t *testing.T) {
				dir := t.TempDir()
				write := func(name string, value any) string {
					t.Helper()
					path := filepath.Join(dir, name)
					raw, ok := value.([]byte)
					if !ok {
						var err error
						raw, err = json.Marshal(value)
						if err != nil {
							t.Fatal(err)
						}
					}
					if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, raw, 0600); err != nil {
						t.Fatal(err)
					}
					return path
				}
				records, p, key := publisherFixture(t)
				hash := strings.Repeat("a", 64)
				oldProfile := "format-v2-" + hash
				nextProfile := "format-v2-" + strings.Repeat("b", 64)
				class := update.ComponentSourceClass{Tag: hash, PythonABI: "cp311", BaseFingerprint: hash, Packages: map[string]string{"fixture": "1"}}
				transitions := map[string]update.ComponentTransition{"rag": {SourceClasses: []update.ComponentSourceClass{class}, TargetComponentsSHA256: hash}}
				build := func(id, version, profile string) record {
					r := records["r1"]
					r.Config.Channel, r.Config.UpdaterProtocol, r.Config.ReleaseID, r.Config.Version = "tag", 2, id, version
					r.Release.ID, r.Release.Version, r.Release.UpdaterProtocol, r.Release.MinUpdaterProtocol = id, version, 2, 2
					r.FormatProfile = profile
					r.ComponentDescriptor = &update.ComponentDescriptor{ID: "rag", Tag: hash, PythonABI: class.PythonABI, BaseFingerprint: hash, Packages: class.Packages}
					prefix := "https://fixture.invalid/releases/" + id + "/"
					r.Release.Package.URL, r.Release.Feed.URL, r.Release.Components.URL = prefix+"package.zip", prefix+"feed.json", prefix+"components.json"
					r.Release.Package.UnpackedBytes = 100
					r.Release.Package.SHA256 = map[string]string{"old": hash, "preview": strings.Repeat("e", 64), "target": strings.Repeat("f", 64), "other": strings.Repeat("9", 64)}[id]
					if platform == "windows" {
						r.Config.Platform, r.Config.Arch, r.Config.Mode = "windows", "amd64", "windows-policy"
						r.Release.Platform, r.Release.Arch, r.Release.MinimumSystemVersion = "windows", "amd64", "10.0.19045"
						r.Release.Package.URL = prefix + "package.exe"
						r.Release.InstalledManifest = &update.Artifact{URL: prefix + "installed-manifest.json", SHA256: hash, Size: 10}
					}
					return r
				}
				old, preview := build("old", "1.0.0", oldProfile), build("preview", "1.1.0-rc.1", oldProfile)
				if scenario == "only stable bridge" {
					preview = build("preview", "1.0.1", oldProfile)
				}
				targetVersion := "1.1.0"
				if scenario == "preview target" {
					targetVersion = "1.1.0-rc.2"
				}
				if scenario == "first upgrade" {
					nextProfile = oldProfile
				}
				target := build("target", targetVersion, nextProfile)
				prior := update.Policy{SchemaVersion: 2, MinUpdaterProtocol: 2, Sequence: 1, Channel: "tag", Audience: "official", TrustDomain: old.Config.TrustDomain,
					IssuedAt: p.IssuedAt, ExpiresAt: p.ExpiresAt, Releases: []update.Release{old.Release, preview.Release},
					Edges: []update.Edge{{SourceID: "old", TargetID: "preview", MigrationProfile: "format-v2", SourceDataProfiles: []string{oldProfile}, TargetDataProfile: oldProfile, ComponentTransitions: transitions}}}
				if scenario == "first upgrade" {
					prior.Releases, prior.Edges = []update.Release{old.Release}, nil
				}
				if scenario == "forward chain" || scenario == "incoming reversed" {
					preview.FormatProfile = "format-v2-" + strings.Repeat("d", 64)
					prior.Edges[0].TargetDataProfile = preview.FormatProfile
					prior.Edges[0].MigrationProfile = update.ForwardMigrationProfile
				}
				if scenario == "other signer" {
					other := build("other", "0.9.0", oldProfile).Release
					other.SigningIdentity = "OTHER_TEAM"
					prior.Releases = append(prior.Releases, other)
				}
				if scenario == "revoked" {
					prior.Revoked = []string{"old"}
				}
				now := time.Now().UTC()
				history, err := update.SignPublication(prior, old.Config, "fixture", key, now)
				if err != nil {
					t.Fatal(err)
				}
				p.Sequence, p.ReleaseMetadata, p.ReleaseIDs, p.Edges = 2, true, []string{"target"}, nil
				write("records/target/release.json", target)
				var missing string
				if scenario == "missing edge only" || scenario == "old omitted" || scenario == "wrong historical format" || scenario == "only stable bridge" {
					missing = "old"
				}
				if scenario == "incoming reversed" || scenario == "preview omitted" || scenario == "wrong incoming format" {
					missing = "preview"
				}
				for _, source := range []record{old, preview} {
					id := source.Release.ID
					if scenario == "first" || (id == "old" && (scenario == "revoked" || scenario == "old omitted" || scenario == "only stable bridge" || scenario == "preview target")) || (id == "preview" && (scenario == "preview omitted" || scenario == "first upgrade")) {
						continue
					}
					if (id == "old" && scenario == "wrong historical format") || (id == "preview" && scenario == "wrong incoming format") {
						source.FormatProfile = "format-v2-" + strings.Repeat("c", 64)
					}
					if id == "preview" && scenario == "incoming reversed" {
						source.FormatProfile = oldProfile
					}
					p.ReleaseIDs = append(p.ReleaseIDs, id)
					write("records/"+id+"/release.json", source)
					if scenario == "missing edge only" && id == "old" {
						continue
					}
					if scenario == "first upgrade" {
						p.Edges = append(p.Edges, edgePlan{Source: id, Target: "target", DataProfile: nextProfile, ComponentTransitions: transitions})
						continue
					}
					evidence := write(id+".json", map[string]any{"sourceReleaseId": id, "targetReleaseId": "target", "sourceDataProfile": source.FormatProfile,
						"dataProfile": nextProfile, "targetComponentsSHA256": hash, "fixtureSHA256": hash, "sourceClasses": []update.ComponentSourceClass{class},
						"readOnly": true, "passed": true, "packagePair": packagePair{SourcePackageSHA256: source.Release.Package.SHA256, TargetPackageSHA256: target.Release.Package.SHA256}})
					p.Edges = append(p.Edges, edgePlan{Source: id, Target: "target", DataProfile: nextProfile, ComponentTransitions: transitions, FormatEvidence: evidence})
				}
				der, err := x509.MarshalPKCS8PrivateKey(key)
				if err != nil {
					t.Fatal(err)
				}
				policyFile, configFile := filepath.Join(dir, "policy.json"), filepath.Join(dir, "config.json")
				args := []string{"sign", "--records", filepath.Join(dir, "records"), "--plan", write("plan.json", p), "--key-id", "fixture",
					"--key-file", write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "--output", policyFile, "--config-output", configFile}
				if scenario != "first" {
					args = append(args, "--previous-envelope", write("previous.json", history))
				}
				err = run(args)
				if missing != "" {
					if err == nil || !strings.Contains(err.Error(), missing) {
						t.Errorf("expected blocked publication naming %s, got %v", missing, err)
					}
					for _, path := range []string{policyFile, configFile} {
						if _, e := os.Stat(path); !os.IsNotExist(e) {
							t.Errorf("published %s despite missing route", filepath.Base(path))
						}
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(policyFile)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = update.ValidatePublication(raw, target.Config, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				if scenario != "first" && scenario != "preview target" {
					for _, source := range []record{old, preview} {
						if source.Release.ID == "old" && scenario == "revoked" {
							continue
						}
						want := update.ForwardMigrationProfile
						if scenario == "first upgrade" {
							if source.Release.ID == "preview" {
								continue
							}
							want = "format-v2"
						}
						d, err := update.Check(t.Context(), raw, source.Config, update.LocalState{SystemVersion: "14.0.0", DataProfile: source.FormatProfile}, t.TempDir(), false, time.Now().UTC())
						if err != nil || d.Status != "direct" || d.Next == nil || d.Next.ID != "target" || d.Edge == nil || d.Edge.MigrationProfile != want || d.Edge.TargetDataProfile != nextProfile {
							t.Errorf("ordinary %s cannot reach stable: %v %v", source.Release.ID, d.Route, err)
						}
					}
				}
			})
		}
	}
}
