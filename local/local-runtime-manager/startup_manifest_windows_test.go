//go:build windows && !lazymind_unsigned_test

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The signature provider is isolated. The transaction digest, NT file sharing
// modes, shared result lifetime and executable launch are real.
func TestWindowsStartupSharesPinnedManifest(t *testing.T) {
	app := t.TempDir()
	resources := filepath.Join(app, "resources", "runtime")
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pythonPayloadIdentityConfig("windows-policy", public)
	marker := installPythonPayloadIdentityProbe(t, resources, cfg)
	resource := filepath.Join(resources, "unchanged.bin")
	if err := os.WriteFile(resource, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": "resources/runtime/unchanged.bin"}, {"path": "resources/runtime/bin/lazymind-update-helper.exe"}}})
	raw, _ := json.Marshal(map[string][]byte{"payload": body})
	manifest := filepath.Join(app, "resources", "installed-manifest.json")
	if err := os.WriteFile(manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ln, addr, err := listenIdentityPeer()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := dialIdentityPeer(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	peer, err := identityPeerProcess(conn)
	if err != nil || peer.PID != os.Getpid() {
		t.Fatalf("client peer=%v err=%v", peer, err)
	}
	peer, err = identityPeerProcess(accepted)
	if err != nil || peer.PID != os.Getpid() {
		t.Fatalf("server peer=%v err=%v", peer, err)
	}
	s := startupIdentityServer{ctx: ctx, cancel: cancel, listener: ln, ready: make(chan struct{}), manifestDigest: hex.EncodeToString(digest[:]), paths: RuntimePaths{ResourcesRoot: resources}}
	first := s.join()
	select {
	case <-first.done:
	case <-time.After(30 * time.Second):
		t.Fatal("no verification reply")
	}
	if first.reply.Status != "verified" || first.reply.Config == nil || first.reply.Config.ReleaseID != cfg.ReleaseID {
		t.Fatalf("unverified result: %v", first.reply)
	}
	s.leave(first)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 9; i++ {
		next := s.join()
		if next != first {
			t.Fatal("the same sealed startup launched another verifier")
		}
		s.leave(next)
	}
	for _, name := range []string{resource, manifest} {
		if file, err := os.OpenFile(name, os.O_WRONLY, 0); err == nil {
			file.Close()
			t.Fatalf("verified file became writable: %s", name)
		}
	}
	tryDirectoryDeleteAccess := func() error {
		ptr, err := windows.UTF16PtrFromString(resources)
		if err != nil {
			return err
		}
		h, err := windows.CreateFile(ptr, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err == nil {
			windows.CloseHandle(h)
		}
		return err
	}
	if err := tryDirectoryDeleteAccess(); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("pinned directory delete access: %v", err)
	}
	s.stopAccepting()
	if s.join() != nil {
		t.Fatal("retired startup admitted another caller")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err = tryDirectoryDeleteAccess(); err == nil {
			err = os.WriteFile(resource, []byte("b"), 0600)
		}
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pins remained after readiness: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	wrong := sha256.Sum256([]byte("different manifest"))
	if release, err := pinStartupManifest(ctx, s.paths, hex.EncodeToString(wrong[:])); err == nil {
		release()
		t.Fatal("accepted a different manifest digest")
	}
}
