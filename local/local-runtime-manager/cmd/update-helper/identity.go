package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
)

// Build tooling may inspect config before packaging. Runtime authorization uses
// this separate command and checks the installed app's actual signing identity.
func verifyInstalledIdentity(ctx context.Context, encoded, expectedDigest string) error {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	var c update.Config
	if err != nil || json.Unmarshal(raw, &c) != nil || update.ValidateConfig(c) != nil {
		return errors.New("build_identity_mismatch")
	}
	if expectedDigest != "" && (runtime.GOOS != "windows" || c.Mode != "windows-policy") {
		return errors.New("build_identity_mismatch")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	resources := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	// Deep verification competes with the other packaged service startups.
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		app := filepath.Clean(filepath.Join(resources, "..", ".."))
		if update.UnsignedTestBuild {
			paths, systemApps, err := update.UnsignedApplicationLocations()
			if err != nil || !update.IsUnsignedApplication(app, paths, systemApps) || update.VerifyUnsignedMacBundle(bounded, app, c) != nil {
				return errors.New("build_identity_mismatch")
			}
			return nil
		}
		if filepath.Ext(app) != ".app" {
			return errors.New("build_identity_mismatch")
		}
		if exec.CommandContext(bounded, "/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run() != nil {
			return errors.New("build_identity_mismatch")
		}
		command := exec.CommandContext(bounded, "/usr/bin/codesign", "-dv", "--verbose=4", app)
		output, err := command.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "Authority=Developer ID Application:") || !strings.Contains(string(output), "TeamIdentifier="+c.SigningIdentity+"\n") {
			return errors.New("build_identity_mismatch")
		}
		return nil
	}
	if runtime.GOOS == "windows" && c.Mode == "windows-policy" {
		return verifyWindowsPolicyManifestDigest(bounded, executable, c, expectedDigest)
	}
	return errors.New("build_identity_mismatch")
}

func verifyWindowsPolicyInstalledIdentity(ctx context.Context, executable string, c update.Config) error {
	return verifyWindowsPolicyManifestDigest(ctx, executable, c, "")
}

func verifyWindowsPolicyManifestDigest(ctx context.Context, executable string, c update.Config, expectedDigest string) error {
	bin := filepath.Dir(executable)
	resources := filepath.Dir(filepath.Dir(bin))
	app := filepath.Dir(resources)
	expected := filepath.Join(app, "resources", "runtime", "bin", "lazymind-update-helper.exe")
	if !filepath.IsAbs(executable) || !strings.EqualFold(executable, expected) {
		return errors.New("build_identity_mismatch")
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Join("resources", "installed-manifest.json")
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > update.MaxInstalledManifestBytes {
		return errors.New("build_identity_mismatch")
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("build_identity_mismatch")
	}
	manifest, err := io.ReadAll(io.LimitReader(file, update.MaxInstalledManifestBytes+1))
	if err != nil || int64(len(manifest)) != info.Size() {
		return errors.New("build_identity_mismatch")
	}
	if expectedDigest != "" {
		sum := sha256.Sum256(manifest)
		if hex.EncodeToString(sum[:]) != expectedDigest {
			return errors.New("build_identity_mismatch")
		}
	}
	if runtime.GOOS == "windows" {
		logInstalledManifestCheck(app, c)
	}
	return update.VerifyWindowsInstalledManifest(ctx, app, manifest, c, nil)
}

// Count actual verifier entries, including a process that is later timed out.
// Builds and unpacked fixtures do not write to the installed desktop's log.
func logInstalledManifestCheck(app string, c update.Config) {
	data, installed, err := storagepath.Resolve(app)
	if err != nil {
		return
	}
	if !installed {
		base, err := update.RecoveryBase()
		if err != nil || !strings.EqualFold(app, filepath.Join(base, "Programs", "LazyMind")) {
			return
		}
		data = filepath.Join(base, "LazyMind")
	}
	root, err := os.OpenRoot(data)
	if err != nil {
		return
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Join("Logs", "desktop", "desktop-update-recovery.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(map[string]any{"time": time.Now().UTC(), "action": "verify-installed-manifest", "releaseId": c.ReleaseID, "pid": os.Getpid()})
}
