//go:build darwin && lazymind_unsigned_test

package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func stageOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Create a stored Mac ZIP independent of the full package, then pin it via the
// accepted policy, feed and compressed CDC recipe. No helper mocks or network.
func signedMacStage(t *testing.T, c update.Config, key ed25519.PrivateKey, src, dst string, target update.Config, updater string) update.NativeRecord {
	t.Helper()
	cache := update.DownloadCacheDirectory(updater, c)
	stageOK(t, os.MkdirAll(cache, 0700))
	full := filepath.Join(cache, "package.zip")
	runInPlaceFixture(t, "/usr/bin/ditto", "-c", "-k", "--norsrc", "--noextattr", "--keepParent", dst, full)
	raw, err := os.ReadFile(full)
	stageOK(t, err)
	r := update.NativeRecord{TransactionID: strings.Repeat("1", 32), SourceReleaseID: c.ReleaseID, SourceVersion: c.Version, TargetReleaseID: target.ReleaseID, TargetVersion: target.Version, InstallationRoot: filepath.Join(src, "Contents/Resources/runtime"), PackagePath: full, PackageSize: int64(len(raw)), PackageSHA256: update.CDCDigest(raw), TrustDomain: c.TrustDomain, Audience: c.Audience, Channel: c.Channel, SigningIdentity: c.SigningIdentity, Platform: c.Platform, Arch: c.Arch, SourceDataProfile: "format-v2-fixture", TargetDataProfile: "format-v2-fixture"}
	inPlaceSignedOffer(t, c, key, updater, dst, &r)
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	stageOK(t, filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name, err = filepath.Rel(filepath.Dir(dst), path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			h.Name += "/"
		}
		w, err := zw.CreateHeader(h)
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_, err = w.Write([]byte(link))
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}))
	stageOK(t, zw.Close())
	data := archive.Bytes()
	r.PackagePath = filepath.Join(cache, update.CDCDigest(data)+".mac.zip")
	stageOK(t, os.WriteFile(r.PackagePath, data, 0600))
	// Reconstruct the layout offsets directly from the archive directory.
	m := update.CDCManifest{Version: 1, TargetReleaseID: target.ReleaseID, TargetPackageSHA256: r.PackageSHA256, Platform: c.Platform, Arch: c.Arch, Chunks: map[string]update.CDCSpan{}}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	stageOK(t, err)
	var layout, packed bytes.Buffer
	var fields []map[string]any
	var end int64
	for _, entry := range zr.File {
		if !entry.Mode().IsRegular() {
			continue
		}
		start, err := entry.DataOffset()
		stageOK(t, err)
		layout.Write(data[end:start])
		end = start + int64(entry.UncompressedSize64)
		body := data[start:end]
		f := update.CDCFile{Path: strings.TrimPrefix(entry.Name, "LazyMind.app/"), Size: int64(len(body)), SHA256: update.CDCDigest(body)}
		fields = append(fields, map[string]any{"path": f.Path, "at": layout.Len(), "size": f.Size})
		for len(body) > 0 {
			n := min(len(body), 128<<10)
			hash := update.CDCDigest(body[:n])
			f.Chunks = append(f.Chunks, hash)
			m.Chunks[hash] = update.CDCSpan{Pack: hash, PackSize: int64(n), Length: int64(n), Size: int64(n)}
			body = body[n:]
		}
		m.Files = append(m.Files, f)
	}
	layout.Write(data[end:])
	z := zlib.NewWriter(&packed)
	_, err = z.Write(layout.Bytes())
	stageOK(t, err)
	stageOK(t, z.Close())
	pin := func(suffix string, value any) map[string]any {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		stageOK(t, json.NewEncoder(gz).Encode(value))
		stageOK(t, gz.Close())
		digest := update.CDCDigest(b.Bytes())
		stageOK(t, os.WriteFile(filepath.Join(cache, digest+suffix), b.Bytes(), 0600))
		return map[string]any{"size": b.Len(), "sha256": digest}
	}
	index := pin(".cdc-manifest.json.gz", m)
	index["version"] = 1
	recipe := pin(".cdc-mac-install.json.gz", map[string]any{"sha256": update.CDCDigest(data), "size": len(data), "layout": packed.Bytes(), "files": fields})
	feed, err := json.Marshal(map[string]any{"cdc": index, "macInstall": recipe})
	stageOK(t, err)
	stageOK(t, os.WriteFile(filepath.Join(cache, update.CDCDigest(feed)+".feed.json"), feed, 0600))
	accepted, err := update.ReadAcceptedEnvelope(c, updater)
	stageOK(t, err)
	var envelope struct{ Payload []byte }
	stageOK(t, json.Unmarshal(accepted, &envelope))
	var policy update.Policy
	stageOK(t, json.Unmarshal(envelope.Payload, &policy))
	policy.Sequence++
	policy.Releases[1].Feed.Size = int64(len(feed))
	policy.Releases[1].Feed.SHA256 = update.CDCDigest(feed)
	payload, err := json.Marshal(policy)
	stageOK(t, err)
	signed, err := json.Marshal(map[string]any{"keyId": "fixture", "payload": payload, "signature": ed25519.Sign(key, payload)})
	stageOK(t, err)
	decision, err := update.Check(t.Context(), signed, c, update.LocalState{DataProfile: r.SourceDataProfile, SystemVersion: "15.0.0", Components: map[string]string{}}, updater, false, time.Now().UTC())
	stageOK(t, err)
	r.PolicyDigest, r.PolicySequence = decision.PolicyDigest, decision.PolicySequence
	artifact, err := update.UnsignedDeliveryArtifact(t.Context(), c, updater, &r)
	stageOK(t, err)
	if artifact.SHA256 == r.PackageSHA256 || artifact.SHA256 != update.CDCDigest(data) {
		t.Fatal("expected distinct signed CDC ZIP")
	}
	return r
}

type stageACK func([]byte)

func (accept stageACK) Write(raw []byte) (int, error) { accept(raw); return len(raw), nil }

func TestAdhocCDCPreparedSwitch(t *testing.T) {
	c, key := inPlaceSourceConfig(t)
	target := c
	target.ReleaseID, target.Version = "fixture-target", "0.5.230"
	base, err := filepath.EvalSymlinks(t.TempDir())
	stageOK(t, err)
	src := inPlaceBundle(t, filepath.Join(base, "old"), c, update.TestAppName, update.TestAppID)
	dst := inPlaceBundle(t, filepath.Join(base, "new"), target, update.TestAppName, update.TestAppID)
	const witness = "Contents/Resources/release-witness"
	stageOK(t, os.Symlink("release-witness", filepath.Join(dst, "Contents/Resources/current")))
	runInPlaceFixture(t, "/usr/bin/codesign", "--force", "--deep", "--sign", "-", dst)
	updater := filepath.Join(base, "cache")
	initial := signedMacStage(t, c, key, src, dst, target, updater)
	for _, scenario := range []string{"success", "missing target", "resigned target", "hard link", "lost backup", "tampered archive", "after ack resigned", "after ack lost backup", "after ack replaced source", "after ack link changed", "after ack archive", "after ack identical replacement", "final policy rejected"} {
		t.Run(scenario, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			stageOK(t, err)
			p := update.UnsignedTestPaths{Home: root, Application: filepath.Join(root, "Applications", update.TestAppName+".app"), Runtime: filepath.Join(root, "data"), Updater: filepath.Join(root, "updater")}
			stageOK(t, os.MkdirAll(p.Runtime, 0700))
			runInPlaceFixture(t, "/usr/bin/ditto", src, p.Application)
			runInPlaceFixture(t, "/usr/bin/ditto", updater, p.Updater)
			r := initial
			r.InstallationRoot = filepath.Join(p.Application, "Contents/Resources/runtime")
			r.RuntimeRoot = p.Runtime
			r.PackagePath = strings.Replace(r.PackagePath, updater, p.Updater, 1)
			r.ComponentsPath = strings.Replace(r.ComponentsPath, updater, p.Updater, 1)
			proc := exec.CommandContext(t.Context(), filepath.Join(p.Application, "Contents/MacOS/LazyMindApp"))
			stageOK(t, proc.Start())
			stop := sync.OnceFunc(func() { _ = proc.Process.Kill(); _ = proc.Wait() })
			t.Cleanup(stop)
			actor, err := update.IdentifyProcess(proc.Process.Pid)
			stageOK(t, err)
			r.SourceActor = &actor
			stageOK(t, prepare(t.Context(), p, c, &r))
			alive, err := update.SameProcess(actor)
			stageOK(t, err)
			if !alive {
				t.Fatal("prepare stopped the source")
			}
			w, err := update.OpenUnsignedWorkspace(p, r.TransactionID)
			stageOK(t, err)
			app := filepath.Join(w.Directory, "target", update.TestAppName+".app")
			w.Close()
			backup := filepath.Join(stagePath(p, &r), "previous", update.TestAppName+".app")
			read := func(path string) string {
				raw, err := os.ReadFile(filepath.Join(path, witness))
				stageOK(t, err)
				return string(raw)
			}
			if read(app) != target.ReleaseID || read(p.Application) != c.ReleaseID {
				t.Fatal("invalid pre-stop bundles")
			}
			pin := func(path string) func(string) {
				f, err := os.Open(path)
				stageOK(t, err)
				t.Cleanup(func() { f.Close() })
				info, err := f.Stat()
				stageOK(t, err)
				return func(after string) {
					got, err := os.Lstat(after)
					if err != nil || !os.SameFile(info, got) {
						t.Errorf("recreated or lost %s: %v", filepath.Base(path), err)
					}
				}
			}
			old := pin(p.Application)
			staged := pin(app)
			member := pin(filepath.Join(app, witness))
			if scenario == "final policy rejected" {
				plan, err := prepareInstall(t.Context(), p, c, &r)
				stageOK(t, err)
				defer plan.close()
				saved := pin(backup)
				stageOK(t, update.CheckUnsignedHandoffOffer(t.Context(), c, p.Updater, &r))
				accepted, rechecked := false, false
				err = plan.dispatch(t.Context(), p, c, &r, actor, stageACK(func(raw []byte) {
					var ack struct{ Status string }
					stageOK(t, json.Unmarshal(raw, &ack))
					if ack.Status != "accepted" {
						t.Fatal("expected handoff before final policy check")
					}
					accepted = true
					stop()
				}), func() error {
					if alive, e := update.SameProcess(actor); e != nil || alive || !accepted {
						t.Fatal("final verification did not follow source exit")
					}
					// Invalidate the signed catalog at the final policy boundary.
					stageOK(t, os.WriteFile(r.ComponentsPath, []byte("changed"), 0600))
					e := update.CheckUnsignedHandoffOffer(t.Context(), c, p.Updater, &r)
					if e == nil {
						t.Fatal("changed catalog accepted")
					}
					rechecked = true
					return e
				})
				if err == nil || !rechecked {
					t.Fatal("final policy rejection ignored")
				}
				old(p.Application)
				saved(backup)
				if read(p.Application) != c.ReleaseID || read(backup) != c.ReleaseID {
					t.Fatal("policy failure lost recovery material")
				}
				return
			}
			if scenario == "success" {
				if _, err := os.Stat(backup); err != nil {
					t.Errorf("rollback backup unavailable before stop: %v", err)
				}
				var saved func(string)
				if _, err := os.Stat(backup); err == nil {
					if read(backup) != c.ReleaseID {
						t.Fatal("wrong backup")
					}
					stageOK(t, update.VerifyUnsignedMacBundle(t.Context(), backup, c))
					saved = pin(filepath.Join(backup, witness))
				}
				stageOK(t, inPlaceDispatch(t, p, c, &r, actor, stop))
				staged(p.Application)
				member(filepath.Join(p.Application, witness))
				if saved != nil {
					saved(filepath.Join(backup, witness))
				}
				if read(p.Application) != target.ReleaseID || read(backup) != c.ReleaseID {
					t.Fatal("wrong versions after switch")
				}
				timings, err := os.ReadFile(filepath.Join(p.Updater, "mac-install-timing.jsonl"))
				stageOK(t, err)
				seen := map[string]int{}
				for line := range bytes.Lines(timings) {
					var event struct {
						TransactionID, Step string
						ElapsedMs           *int64
					}
					stageOK(t, json.Unmarshal(line, &event))
					if event.TransactionID != r.TransactionID || event.ElapsedMs == nil || *event.ElapsedMs < 0 || bytes.Contains(line, []byte(root)) {
						t.Fatal("invalid timing record")
					}
					seen[event.Step]++
				}
				for _, step := range []string{"extract", "backup", "preflight", "wait-exit", "revalidate", "switch"} {
					if seen[step] != 1 {
						t.Errorf("wanted one %s, got %v", step, seen)
					}
				}
				return
			}
			mutate := func() {
				switch scenario {
				case "missing target":
					stageOK(t, os.RemoveAll(app))
				case "lost backup", "after ack lost backup":
					stageOK(t, os.RemoveAll(backup))
				case "after ack identical replacement":
					original := filepath.Join(root, "relocated.app")
					stageOK(t, os.Rename(app, original))
					runInPlaceFixture(t, "/usr/bin/ditto", original, app)
				case "tampered archive", "after ack archive":
					stageOK(t, os.WriteFile(filepath.Join(stagePath(p, &r), "package.zip"), []byte("broken"), 0600))
				case "hard link":
					stageOK(t, os.Link(filepath.Join(app, witness), filepath.Join(root, "outside")))
				case "after ack replaced source":
					stageOK(t, os.Rename(p.Application, filepath.Join(root, "moved.app")))
					runInPlaceFixture(t, "/usr/bin/ditto", src, p.Application)
				case "after ack link changed":
					path := filepath.Join(app, "Contents/Resources/current")
					stageOK(t, os.Remove(path))
					stageOK(t, os.Symlink(filepath.Join(src, witness), path))
				case "resigned target", "after ack resigned":
					stageOK(t, os.WriteFile(filepath.Join(app, witness), []byte("fixture-forged"), 0600))
					runInPlaceFixture(t, "/usr/bin/codesign", "--force", "--deep", "--sign", "-", app)
					stageOK(t, update.VerifyUnsignedMacBundle(t.Context(), app, target))
				}
			}
			post := strings.HasPrefix(scenario, "after ack")
			if !post {
				mutate()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			accepted := false
			err = install(ctx, p, c, &r, actor, stageACK(func(raw []byte) {
				var ack struct{ Status string }
				stageOK(t, json.Unmarshal(raw, &ack))
				if ack.Status != "accepted" || !post {
					t.Fatalf("invalid preparation reached ACK: %s", raw)
				}
				if alive, err := update.SameProcess(actor); err != nil || !alive {
					t.Fatal("source exited before ACK")
				}
				accepted = true
				mutate()
				stop()
			}))
			if err == nil || ctx.Err() != nil || accepted != post {
				t.Fatalf("unsafe switch or wrong failure boundary, accepted=%v: %v", accepted, err)
			}
			if !post {
				if alive, err := update.SameProcess(actor); err != nil || !alive {
					t.Fatal("failure stopped source")
				}
			}
			if scenario != "after ack replaced source" {
				old(p.Application)
			}
			if read(p.Application) != c.ReleaseID {
				t.Fatal("changed installed application on failure")
			}
		})
	}
}
