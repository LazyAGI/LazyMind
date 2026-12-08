package main

import (
	"context"
	"errors"
	"os"
	"reflect"
	"runtime"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

type bootstrapProofKey struct{}

// Only the synchronous startup action owns these handles. A second process,
// including the Up worker, starts with no proof. The service peer has its own
// separately authenticated lifetime.
type bootstrapActionProof struct {
	root    string
	record  *desktopupdate.NativeRecord
	retired bool
	config  desktopupdate.Config
	unpin   func()
}

func withBootstrapActionProof(ctx context.Context) (context.Context, func()) {
	if runtime.GOOS != "windows" {
		return ctx, func() {}
	}
	p := &bootstrapActionProof{}
	return context.WithValue(ctx, bootstrapProofKey{}, p), p.close
}

func (p *bootstrapActionProof) close() {
	if p.retired {
		return
	}
	p.retired = true
	if p.unpin != nil {
		p.unpin()
		p.unpin = nil
	}
}

func actionProof(ctx context.Context) *bootstrapActionProof {
	p, _ := ctx.Value(bootstrapProofKey{}).(*bootstrapActionProof)
	return p
}

// After handing off to a worker, only its own verification can authorize its
// operations. Do not hold the parent's files while waiting for that process.
func releaseActionPins(ctx context.Context) {
	if p := actionProof(ctx); p != nil {
		p.close()
	}
}

func checkActionRecord(ctx context.Context) error {
	if p := actionProof(ctx); p != nil && p.record != nil {
		_, err := checkBootstrapRecord(ctx, p.root, p.record)
		return err
	}
	return ctx.Err()
}

// All callers still check live transaction, storage and component permission.
// Only the result of hashing the installed files may be reused.
func readBootstrapRecordIdentity(ctx context.Context, root string, paths RuntimePaths, r *desktopupdate.NativeRecord) (desktopupdate.Config, error) {
	var empty desktopupdate.Config
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	p := actionProof(ctx)
	if p == nil || p.retired {
		return readInstalledUpdateConfiguration(ctx, paths, "verify-identity")
	}
	if p.record != nil && (p.root != root || !reflect.DeepEqual(p.record, r)) {
		return empty, updateStateFailure("update_transaction_conflict")
	}
	if r == nil || r.Mode != "windows-policy" || !r.WindowsInstallVerified || !sameRuntimePath(r.InstallationRoot, paths.ResourcesRoot) ||
		(paths.RuntimeRoot != "" && !sameRuntimePath(r.RuntimeRoot, paths.RuntimeRoot)) {
		return readInstalledUpdateConfiguration(ctx, paths, "verify-identity")
	}
	if !sameNativeDirectory(r.InstallationRoot, paths.ResourcesRoot) || (paths.RuntimeRoot != "" && !sameNativeDirectory(r.RuntimeRoot, paths.RuntimeRoot)) {
		return empty, updateStateFailure("update_transaction_conflict")
	}
	current, err := checkBootstrapRecord(ctx, root, r)
	if err != nil {
		return empty, err
	}
	if p.unpin != nil {
		return p.config, nil
	}
	expected := startupManifestDigest(r)
	release, err := pinStartupManifest(ctx, paths, expected)
	if err != nil && !errors.Is(err, os.ErrPermission) && !startupManifestBusy(err) {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, updateStateFailure("native_install_unavailable")
	}
	// Windows sometimes cannot grant deny-write handles (e.g. an existing
	// incompatible open). Then verify independently on every use, still
	// requiring the transaction's exact manifest.
	keep := false
	defer func() {
		if !keep && release != nil {
			release()
		}
	}()
	cfg, err := readInstalledUpdateConfiguration(ctx, paths, "verify-identity", expected)
	if err != nil {
		return empty, err
	}
	id, version, _, _ := r.EffectiveTarget()
	if paths.RuntimeRoot == "" {
		paths.RuntimeRoot = r.RuntimeRoot
	} // nativeRuntimeOptions is resolving this root.
	if cfg.ReleaseID != id || cfg.Version != version || cfg.UpdaterProtocol != 2 ||
		!nativeIdentityMatches(r, cfg, paths) {
		return empty, updateStateFailure("update_transaction_conflict")
	}
	if _, err := checkBootstrapRecord(ctx, root, r); err != nil {
		return empty, err
	}
	p.root, p.record, p.config, p.unpin = root, current, cfg, release
	keep = true
	return cfg, nil
}

func checkBootstrapRecord(ctx context.Context, root string, expected *desktopupdate.NativeRecord) (*desktopupdate.NativeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(current, expected) {
		return nil, updateStateFailure("update_transaction_conflict")
	}
	return current, nil
}
