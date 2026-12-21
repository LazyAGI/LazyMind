package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/identitypeer"
)

// The caller has pinned the complete tree for this exact digest and keeps
// those handles through the action (or until the service batch drains).
func readPinnedWindowsIdentity(ctx context.Context, paths RuntimePaths, r *update.NativeRecord, owner string) (update.Config, error) {
	independent := func() (update.Config, error) {
		return readInstalledUpdateConfiguration(ctx, paths, "verify-identity", startupManifestDigest(r))
	}
	token := os.Getenv(identitypeer.LaunchEnv)
	if token == "" || r.RepairTarget != nil || (r.Phase != "installing" && r.Phase != "activated") {
		return independent()
	}
	if owner == "" || (r.Owner != "" && r.Owner != owner) {
		return update.Config{}, updateStateFailure("runtime_owner_mismatch")
	}

	// Trust the pinned local helper's build keys, never keys sent by a peer.
	cfg, err := readInstalledUpdateConfiguration(ctx, paths, "config")
	if err != nil {
		return update.Config{}, err
	}
	app := filepath.Dir(filepath.Dir(paths.ResourcesRoot))
	raw, err := os.ReadFile(filepath.Join(app, "resources", "installed-manifest.json"))
	if err != nil || int64(len(raw)) != r.InstalledManifestSize ||
		update.VerifyWindowsStartupProvider(ctx, app, raw, cfg, r.InstalledManifestSHA256) != nil {
		return update.Config{}, updateStateFailure("build_identity_mismatch")
	}
	bounded, cancel := context.WithTimeout(ctx, nativeIdentityTimeout)
	defer cancel()
	conn, err := identitypeer.Dial(bounded, token)
	if err != nil {
		windowsIdentityDiagnostic("launcher_dial", "unavailable", err)
		return independent()
	}
	defer conn.Close()
	stop := context.AfterFunc(bounded, func() { conn.Close() })
	defer stop()
	launcher, err := identityPeerProcess(conn)
	if err != nil {
		return independent()
	}
	self, err := update.CurrentProcessIdentity()
	var electron update.ProcessIdentity
	if r.TargetActor != nil {
		electron = *r.TargetActor
	}
	if err != nil || !identitypeer.LaunchChain(self, electron, launcher, paths.ResourcesRoot) {
		return update.Config{}, updateStateFailure("build_identity_mismatch")
	}
	req := identitypeer.LaunchRequest{Owner: sha256.Sum256([]byte(owner)), Binding: identitypeer.LaunchBinding(r, cfg)}
	var verdict [1]byte
	if binary.Write(conn, binary.LittleEndian, req) != nil {
		return independent()
	}
	if _, err := io.ReadFull(conn, verdict[:]); err != nil || verdict[0] == identitypeer.Independent {
		return independent()
	}
	if verdict[0] != identitypeer.Verified {
		return update.Config{}, updateStateFailure("update_transaction_conflict")
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return update.Config{}, err
	}
	if _, err := checkBootstrapRecord(ctx, root, r); err != nil {
		return update.Config{}, err
	}
	if live, _ := update.SameProcess(launcher); !live {
		return independent()
	}
	return cfg, nil
}
