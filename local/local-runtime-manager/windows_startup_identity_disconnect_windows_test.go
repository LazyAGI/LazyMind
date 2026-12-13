//go:build windows && !lazymind_unsigned_test

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// Use a genuine installed manager as the authenticated server, with the actual
// service child and signed verifier from the cross-process fixture. Only its
// response is controlled: once it has received the correct transaction binding
// the test can distinguish an interrupted transport from an explicit refusal.
func TestWindowsStartupIdentityAuthenticatedDisconnect(t *testing.T) {
	root := os.Getenv(winPeerFixture)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if root == "" {
		root = makeWinPeerFixture(t)
		exe := filepath.Join(winPeerPaths(root).ResourcesRoot, "bin", "local-runtime-manager.exe")
		startWinPeerChild(t, ctx, exe, root, "", "-test.run=^TestWindowsStartupIdentityAuthenticatedDisconnect$", "-test.v").wait(t)
		return
	}
	r, err := update.ReadNativeRecord(filepath.Join(root, "updater"))
	requireOwnerFixture(t, err)
	if r == nil {
		t.Fatal("expected activated fixture")
	}
	manager, err := os.Executable()
	requireOwnerFixture(t, err)
	actor, err := update.CurrentProcessIdentity()
	requireOwnerFixture(t, err)
	log, _ := observeWinVerifiers(t, false)
	for _, tc := range []struct {
		name, wire       string
		fallback, cancel bool
	}{
		{name: "EOF", fallback: true},
		{name: "truncated", wire: `{"status":`, fallback: true},
		{name: "malformed", wire: `{"status":!}`},
		{name: "invalid config", wire: `{"status":"verified","config":{}}`},
		{name: "verification failed", wire: `{"status":"verification-failed"}`},
		{name: "caller cancelled", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, addr, err := listenIdentityPeer()
			requireOwnerFixture(t, err)
			defer ln.Close()
			acceptCtx, stop := context.WithTimeout(ctx, 10*time.Second)
			defer stop()
			stopAccept := context.AfterFunc(acceptCtx, func() { ln.Close() })
			defer stopAccept()
			hint := string(replacementJSON(t, startupIdentityLocator{Address: addr, Manager: actor}))
			args := []string{"win-peer-service"}
			if tc.cancel {
				args = append(args, "cancel-running")
			}
			log.mu.Lock()
			before := len(log.calls)
			log.mu.Unlock()
			child := startWinPeerChild(t, ctx, manager, root, hint, args...)
			conn, err := ln.Accept()
			requireOwnerFixture(t, err)
			defer conn.Close()
			requireOwnerFixture(t, conn.SetDeadline(time.Now().Add(8*time.Second)))
			expected, err := update.IdentifyProcess(child.pid)
			requireOwnerFixture(t, err)
			if err := checkWinKernelPeer(conn, expected, manager); err != nil {
				t.Fatal(err)
			}
			if !identityPeerDescends(ctx, expected, actor) {
				t.Fatal("wrong service ancestry")
			}
			binding := startupIdentityBinding(r)
			got := make([]byte, len(binding))
			_, err = io.ReadFull(conn, got)
			requireOwnerFixture(t, err)
			if !bytes.Equal(got, binding[:]) {
				t.Fatal("incorrect client binding")
			}
			if tc.cancel {
				child.signal(t)
				child.wait(t)
			} else {
				if tc.wire != "" {
					_, err = io.WriteString(conn, tc.wire)
					requireOwnerFixture(t, err)
				}
				requireOwnerFixture(t, conn.Close())
				<-child.done
				if tc.fallback {
					if child.err != nil {
						t.Fatalf("independent verifier failed: %v %s", child.err, child.output.String())
					}
				} else if child.err == nil || !strings.Contains(child.output.String(), "native_install_unavailable") {
					t.Fatalf("invalid reply not rejected: %v %s", child.err, child.output.String())
				}
			}
			log.mu.Lock()
			defer log.mu.Unlock()
			calls := log.calls[before:]
			if tc.fallback {
				if len(calls) != 1 || calls[0].Parent != child.pid || len(calls[0].Args) != 2 || calls[0].Args[0] != "verify-identity" || calls[0].Args[1] != r.InstalledManifestSHA256 {
					t.Fatalf("missing independent bound verifier: %+v", calls)
				}
			} else if len(calls) != 0 {
				t.Fatalf("inappropriate fallback: %+v", calls)
			}
		})
	}
}
