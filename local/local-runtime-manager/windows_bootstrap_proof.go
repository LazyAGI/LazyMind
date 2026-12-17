package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

type bootstrapProofKey struct{}

// Each command, including the Up worker, must acquire its own handles before
// it can use a live launcher's verification of the same installation.
type bootstrapActionProof struct {
	owner       string
	root        string
	record      *desktopupdate.NativeRecord
	retired     bool
	config      desktopupdate.Config
	unpin       func()
	checkBundle func(context.Context) error
}

func withBootstrapActionProof(ctx context.Context) (context.Context, func()) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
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
	p.checkBundle = nil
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
	app := filepath.Dir(filepath.Dir(filepath.Dir(paths.ResourcesRoot)))
	mac := runtime.GOOS == "darwin" && r != nil && r.Platform == "darwin" && filepath.Ext(app) == ".app" &&
		paths.ResourcesRoot == filepath.Join(app, "Contents", "Resources", "runtime")
	win := runtime.GOOS == "windows" && r != nil && r.Mode == "windows-policy" && r.WindowsInstallVerified
	if (!mac && !win) || !sameRuntimePath(r.InstallationRoot, paths.ResourcesRoot) ||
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
	if p.checkBundle != nil {
		if err := p.checkBundle(ctx); err != nil {
			return empty, updateStateFailure("build_identity_mismatch")
		}
		return p.config, nil
	}
	if p.unpin != nil {
		return p.config, nil
	}
	var release func()
	var check func(context.Context) error
	var arguments []string
	if mac {
		check, err = desktopupdate.RememberMacFiles(ctx, app)
		if err != nil {
			// An aliased or unreadable tree has no reusable snapshot.
			return readInstalledUpdateConfiguration(ctx, paths, "verify-identity")
		}
	} else {
		expected := startupManifestDigest(r)
		arguments = []string{expected}
		release, err = pinStartupManifest(ctx, paths, expected)
	}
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
	var cfg desktopupdate.Config
	if win && release != nil {
		cfg, err = readPinnedWindowsIdentity(ctx, paths, r, p.owner)
	} else {
		cfg, err = readInstalledUpdateConfiguration(ctx, paths, "verify-identity", arguments...)
	}
	if err != nil {
		return empty, err
	}
	id, version, _, _ := r.EffectiveTarget()
	if paths.RuntimeRoot == "" {
		paths.RuntimeRoot = r.RuntimeRoot
	} // nativeRuntimeOptions is resolving this root.
	if mac && (cfg.ReleaseID != id || cfg.Version != version) {
		// A source or manual repair may open the shell. Do not cache its identity.
		return cfg, nil
	}
	if cfg.ReleaseID != id || cfg.Version != version || cfg.UpdaterProtocol != 2 ||
		!nativeIdentityMatches(r, cfg, paths) {
		return empty, updateStateFailure("update_transaction_conflict")
	}
	if _, err := checkBootstrapRecord(ctx, root, r); err != nil {
		return empty, err
	}
	if check != nil && check(ctx) != nil {
		return empty, updateStateFailure("build_identity_mismatch")
	}
	p.root, p.record, p.config, p.unpin, p.checkBundle = root, current, cfg, release, check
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
