//go:build darwin && lazymind_unsigned_test

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/unix"
)

func writableInstallTarget(app string) error {
	if err := update.NoUnsignedPathAliases(app); err != nil {
		return err
	}
	// Darwin's extended access(2) flag _DELETE_OK checks removal rights on
	// the actual application, including its ACL, in addition to parent writes.
	const deleteOK = 1 << 12
	if err := unix.Access(app, deleteOK); err != nil {
		return err
	}
	return unix.Access(filepath.Dir(app), unix.W_OK|unix.X_OK)
}

func syncInstallDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Create an actual private working directory beside the installation and
// exercise the filesystem operation that will replace the application.
func localInstallDirectory(p update.UnsignedTestPaths, tx string) (*update.UnsignedWorkspace, bool, error) {
	if err := writableInstallTarget(p.Application); err != nil {
		return nil, false, err
	}
	w, err := update.OpenUnsignedWorkspace(p, tx)
	if err != nil {
		return nil, false, err
	}
	probe, err := os.MkdirTemp(w.Directory, ".probe-")
	if err != nil {
		w.Close()
		return nil, false, err
	}
	defer os.RemoveAll(probe)
	a, b := filepath.Join(probe, "a"), filepath.Join(probe, "b")
	if err = os.Mkdir(a, 0700); err == nil {
		err = os.Mkdir(b, 0700)
	}
	if err == nil {
		err = unix.RenamexNp(a, b, unix.RENAME_SWAP)
	}
	if errors.Is(err, unix.ENOTSUP) {
		// HFS+ has exclusive rename but cannot exchange two directories.
		// Check the fallback on this actual volume before asking A to exit.
		err = unix.RenamexNp(a, filepath.Join(probe, "c"), unix.RENAME_EXCL)
		if err == nil {
			return w, false, nil
		}
	}
	if err != nil {
		w.Close()
		return nil, false, err
	}
	return w, true, nil
}

func sourceSeal(ctx context.Context, app string, cfg update.Config) (string, error) {
	if err := update.VerifyUnsignedMacBundle(ctx, app, cfg); err != nil {
		return "", err
	}
	raw, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-dv", "--verbose=4", app).CombinedOutput()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if digest, ok := strings.CutPrefix(line, "CDHash="); ok {
			if bytes, e := hex.DecodeString(digest); e == nil && len(bytes) >= 20 {
				return digest, nil
			}
		}
	}
	return "", errors.New("unsigned_test_source_identity")
}

func isMacCDC(r *update.NativeRecord) bool { return strings.HasSuffix(r.PackagePath, ".mac.zip") }

func backupPath(p update.UnsignedTestPaths, r *update.NativeRecord) string {
	return filepath.Join(stagePath(p, r), "previous", update.TestAppName+".app")
}

// Diagnostic failures must neither block an update nor redirect writes to a
// linked file. Do not write paths, command output or user data to this log.
func recordTiming(p update.UnsignedTestPaths, r *update.NativeRecord, step string, start time.Time) {
	if !isMacCDC(r) {
		return
	}
	name := filepath.Join(p.Updater, "mac-install-timing.jsonl")
	fd, err := unix.Open(name, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_APPEND|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Uid != uint32(os.Getuid()) {
		return
	}
	_ = json.NewEncoder(f).Encode(map[string]any{"transactionId": r.TransactionID, "step": step, "elapsedMs": time.Since(start).Milliseconds(), "time": time.Now().UTC()})
}

func saveSourceBackup(ctx context.Context, p update.UnsignedTestPaths, cfg update.Config, r *update.NativeRecord, seal string) error {
	stage := stagePath(p, r)
	previous := filepath.Join(stage, "previous")
	if err := update.NoUnsignedPathAliases(previous); err != nil {
		return err
	}
	verify := func(dir string) error {
		backup := filepath.Join(dir, update.TestAppName+".app")
		got, err := sourceSeal(ctx, backup, cfg)
		if err != nil {
			return err
		}
		if got != seal {
			return errors.New("unsigned_test_source_changed")
		}
		return nil
	}
	if _, err := os.Lstat(previous); err == nil {
		return verify(previous)
	} else if !os.IsNotExist(err) {
		return err
	}
	temp, err := os.MkdirTemp(stage, ".backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	dest := filepath.Join(temp, update.TestAppName+".app")
	// Prefer an APFS clone. Other volumes still get a verified private copy.
	if !isMacCDC(r) || unix.Clonefile(p.Application, dest, unix.CLONE_NOFOLLOW) != nil {
		if err := exec.CommandContext(ctx, "/usr/bin/ditto", p.Application, dest).Run(); err != nil {
			return err
		}
	}
	if err := verify(temp); err != nil {
		return err
	}
	if err := os.Rename(temp, previous); err != nil {
		return err
	}
	return syncInstallDirectory(stage)
}

type localReplacement struct {
	workspace  *update.UnsignedWorkspace
	swap       bool
	source     os.FileInfo
	checkFiles func(context.Context) error
}

func (r *localReplacement) close() { r.workspace.Close() }

func (plan *localReplacement) checkedCandidate(ctx context.Context, p update.UnsignedTestPaths, cfg update.Config, r *update.NativeRecord, beforeClaim bool) (string, error) {
	dir := filepath.Join(plan.workspace.Directory, "target")
	var app string
	if !isMacCDC(r) && !beforeClaim {
		// Preserve the full-package order: finish extraction before checking
		// the identities of the original app and its backup one last time.
		var err error
		if app, err = candidate(ctx, p, cfg, r, dir); err != nil {
			return "", err
		}
	}
	info, err := os.Lstat(p.Application)
	if err != nil || !os.SameFile(plan.source, info) {
		return "", errors.New("unsigned_test_source_changed")
	}
	backup := backupPath(p, r)
	if !isMacCDC(r) {
		seal, err := sourceSeal(ctx, p.Application, cfg)
		if err != nil {
			return "", err
		}
		if err := plan.workspace.BindSource(seal, info); err != nil {
			return "", err
		}
		if beforeClaim {
			app, err := candidate(ctx, p, cfg, r, dir)
			if err != nil {
				return "", err
			}
			return app, saveSourceBackup(ctx, p, cfg, r, seal)
		}
		saved, err := sourceSeal(ctx, backup, cfg)
		if err != nil {
			return "", err
		}
		if saved != seal {
			return "", errors.New("unsigned_test_source_changed")
		}
		return app, nil
	}
	if err := plan.workspace.CheckPrepared(backup, false); err != nil {
		return "", err
	}
	artifact, err := packageArtifact(ctx, p, cfg, r)
	if err != nil {
		return "", err
	}
	archive := filepath.Join(stagePath(p, r), "package.zip")
	app = filepath.Join(dir, update.TestAppName+".app")
	if beforeClaim {
		plan.checkFiles, err = update.RememberMacFiles(ctx, p.Application, backup, archive, app)
		if err != nil {
			return "", err
		}
	}
	// Source, backup and staged app are independent read-only inputs. Wait for
	// all three before releasing the workspace lock, even on a failed check.
	var group sync.WaitGroup
	var source, saved string
	var sourceErr, backupErr error
	group.Go(func() { source, sourceErr = sourceSeal(ctx, p.Application, cfg) })
	group.Go(func() { saved, backupErr = sourceSeal(ctx, backup, cfg) })
	err = update.VerifyPreparedMacCDC(ctx, archive, dir, artifact, r.PackageUnpackedBytes+update.MacArchiveMetadataAllowance)
	if err == nil {
		err = verifyTarget(ctx, app, cfg, r)
	}
	group.Wait()
	if err := errors.Join(err, sourceErr, backupErr); err != nil {
		return "", err
	}
	if saved != source {
		return "", errors.New("unsigned_test_source_changed")
	}
	if err := plan.workspace.BindSource(source, info); err != nil {
		return "", err
	}
	return app, plan.workspace.CheckPrepared(backup, false)
}

func prepareInstall(ctx context.Context, p update.UnsignedTestPaths, cfg update.Config, r *update.NativeRecord) (*localReplacement, error) {
	start := time.Now()
	w, swap, err := localInstallDirectory(p, r.TransactionID)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(p.Application)
	if err != nil {
		w.Close()
		return nil, err
	}
	plan := &localReplacement{workspace: w, swap: swap, source: info}
	if _, err := plan.checkedCandidate(ctx, p, cfg, r, true); err != nil {
		plan.close()
		return nil, err
	}
	recordTiming(p, r, "preflight", start)
	return plan, nil
}

func install(ctx context.Context, p update.UnsignedTestPaths, cfg update.Config, r *update.NativeRecord, parent update.ProcessIdentity, out io.Writer) error {
	plan, err := prepareInstall(ctx, p, cfg, r)
	if err != nil {
		return err
	}
	defer plan.close()
	return plan.dispatch(ctx, p, cfg, r, parent, out, nil)
}

func (plan *localReplacement) dispatch(ctx context.Context, p update.UnsignedTestPaths, cfg update.Config, r *update.NativeRecord, parent update.ProcessIdentity, out io.Writer, revalidate func() error) error {
	if err := writableInstallTarget(p.Application); err != nil {
		return err
	}
	if plan.checkFiles != nil {
		if err := plan.checkFiles(ctx); err != nil {
			return err
		}
	}
	start := time.Now()
	if err := json.NewEncoder(out).Encode(map[string]string{"status": "accepted"}); err != nil {
		return err
	}
	for {
		alive, err := update.SameProcess(parent)
		if err != nil {
			return err
		}
		if !alive {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	recordTiming(p, r, "wait-exit", start)
	start = time.Now()
	// Source exit can be delayed. Authenticate the prepared bytes again under
	// the same workspace lock immediately before the final policy check.
	app, err := plan.checkedCandidate(ctx, p, cfg, r, false)
	if err != nil {
		return err
	}
	if revalidate != nil {
		if err := revalidate(); err != nil {
			return err
		}
	}
	if err := writableInstallTarget(p.Application); err != nil {
		return err
	}
	if isMacCDC(r) {
		if err := plan.checkFiles(ctx); err != nil {
			return err
		}
		if err := plan.workspace.CheckPrepared(backupPath(p, r), false); err != nil {
			return err
		}
		if current, e := os.Lstat(p.Application); e != nil || !os.SameFile(plan.source, current) {
			return errors.New("unsigned_test_source_changed")
		}
	}
	recordTiming(p, r, "revalidate", start)
	start = time.Now()
	if plan.swap {
		if err := unix.RenamexNp(app, p.Application, unix.RENAME_SWAP); err != nil {
			return err
		}
	} else {
		undoDir := filepath.Join(plan.workspace.Directory, "undo")
		if err := update.NoUnsignedPathAliases(undoDir); err != nil {
			return err
		}
		if err := os.MkdirAll(undoDir, 0700); err != nil {
			return err
		}
		undo := filepath.Join(undoDir, update.TestAppName+".app")
		if revalidate != nil {
			// The guard is a short-lived child of this cached installer.
			// Unexpected process exit closes its pipe and enables recovery.
			finishGuard, e := watchInterruptedReplacement(r.TransactionID)
			if e != nil {
				return e
			}
			defer func() {
				_, e := os.Lstat(p.Application)
				finishGuard(!os.IsNotExist(e))
			}()
		}
		if err := unix.RenamexNp(p.Application, undo, unix.RENAME_EXCL); err != nil {
			return err
		}
		// From this point on, the transaction locator directly identifies the
		// original signed directory, even if this helper is interrupted.
		err = syncInstallDirectory(undoDir)
		if err == nil {
			err = syncInstallDirectory(filepath.Dir(p.Application))
		}
		if err == nil {
			err = unix.RenamexNp(app, p.Application, unix.RENAME_EXCL)
		}
		if err != nil {
			return errors.Join(err, update.RestoreUnsignedWorkspaceSource(plan.workspace, p.Application))
		}
	}
	err = syncInstallDirectory(filepath.Dir(p.Application))
	recordTiming(p, r, "switch", start)
	return err
}

func watchInterruptedReplacement(tx string) (func(bool), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "recover-on-exit", tx)
	cmd.Stdin = reader
	err = cmd.Start()
	_ = reader.Close()
	if err != nil {
		writer.Close()
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	// A byte (rather than EOF) disarms normal completion. Involuntary
	// termination closes the descriptor without that byte.
	return func(disarm bool) {
		if disarm {
			_, _ = writer.Write([]byte{1})
		}
		_ = writer.Close()
	}, nil
}
