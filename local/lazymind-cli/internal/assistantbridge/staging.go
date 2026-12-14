package assistantbridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workflowconnector"
)

type bridgeBuild struct {
	*os.File
	id       string
	sidecars workflowconnector.Package
}

func openCurrentBuild() (*bridgeBuild, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return openBridgeBuild(self)
}

// Keep the same file handle from identity check to copy, even if a developer
// rebuilds the CLI in the meantime.
func openBridgeBuild(path string) (*bridgeBuild, error) {
	source, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, source); err != nil {
		source.Close()
		return nil, err
	}
	sidecars, err := workflowconnector.ReadPackage(path)
	if err != nil {
		log.Printf("Workflow Connector source package: %v", err)
	}
	hash.Write([]byte(sidecars.Identity()))
	return &bridgeBuild{source, hex.EncodeToString(hash.Sum(nil)), sidecars}, nil
}

// Stage immutable builds only for an approved launch. A reused or blocked
// launch must not modify a running installation or leave new copies behind.
func (b *bridgeBuild) stage(root string) (string, error) {
	path := filepath.Join(root, "bridge", "bin", b.id, filepath.Base(b.Name()))
	if err := b.sidecars.Stage(path); err != nil {
		return "", fmt.Errorf("stage Assistant Bridge sidecars: %w", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return verifiedExecutable(path, b.id)
	}
	if _, err := b.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if err := localfile.WriteExecutable(path, b); err != nil {
		return "", err
	}
	return path, nil
}

func validBridgeBuild(build string) bool {
	_, err := hex.DecodeString(build)
	return len(build) == sha256.Size*2 && err == nil
}

func previousBridgeExecutable(home, build string, health map[string]any) (string, error) {
	if !validBridgeBuild(build) {
		return "", errors.New("invalid previous Assistant Bridge build")
	}
	executable, _ := health["executable"].(string)
	base := filepath.Base(executable)
	if base == "." || base == ".." || !filepath.IsLocal(base) {
		return "", errors.New("Assistant Bridge did not report an executable")
	}
	return verifiedExecutable(filepath.Join(home, "bridge", "bin", build, base), build)
}

func verifiedExecutable(path, build string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("invalid staged Assistant Bridge executable")
	}
	staged, err := openBridgeBuild(path)
	if err != nil {
		return "", err
	}
	defer staged.Close()
	if staged.id != build {
		return "", errors.New("staged Assistant Bridge build could not be verified")
	}
	return path, nil
}

const directBuildMarker = ".direct-build"

// Only the direct service marks a successfully published build. An unknown
// directory must remain protected from cleanup and trigger legacy checks.
func publishedDirectBuild(dir string) bool {
	id := filepath.Base(dir)
	marker := filepath.Join(dir, directBuildMarker)
	if info, err := os.Lstat(marker); !validBridgeBuild(id) || err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(marker)
	return err == nil && string(data) == id
}

func mayHaveLegacyBuilds(root string) bool {
	base := filepath.Join(root, "bridge", "bin")
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil || len(entries) == 0 {
		return true
	}
	for _, entry := range entries {
		if !entry.IsDir() || !publishedDirectBuild(filepath.Join(base, entry.Name())) {
			return true
		}
	}
	return false
}

// Called under the home start lock after a successful publication. Only a
// successful direct launch can tag a build. Legacy directories may still be
// shared with other homes, so an untagged build is never a cleanup candidate.
func pruneStagedBuilds(home, current, previous string) {
	base := filepath.Join(home, "bridge", "bin")
	for _, path := range []string{filepath.Dir(base), base, filepath.Join(base, current)} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return
		}
	}
	// Publish resolves symlinks, including macOS /var -> /private/var.
	// Compare the two paths in the same namespace before deleting anything.
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		return
	}
	if err := localfile.Write(filepath.Join(base, current, directBuildMarker), []byte(current), 0600); err != nil {
		return
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_ = connectorlauncher.WithTarget(ctx, home, func(target string) {
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || id == current || id == previous {
				continue
			}
			dir := filepath.Join(base, id)
			if target != "" {
				if rel, err := filepath.Rel(dir, target); err != nil || filepath.IsLocal(rel) {
					continue
				}
			}
			if publishedDirectBuild(dir) {
				_ = os.RemoveAll(dir)
			}
		}
	})
}
