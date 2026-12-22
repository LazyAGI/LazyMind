package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// A manual first launch has no native transaction. Read local evidence only
// to establish intent: executable targets always come from the newly verified
// installed app. A stale directory or a version marker alone is insufficient.
func migrateManualComponentSelection(paths RuntimePaths, identity desktopupdate.Config, previous *desktopupdate.SelectedComponents) error {
	raw, err := os.ReadFile(filepath.Join(paths.ResourcesRoot, "config", "python-components.json"))
	if err != nil {
		return nil
	}
	catalog, err := resolvePythonComponentCatalog(paths, raw, false)
	if err != nil {
		return nil
	}
	lock, err := desktopupdate.NativeComponentLock(paths.RuntimeRoot)
	if err != nil {
		return nil // An explicit install/uninstall owns this decision.
	}
	defer desktopupdate.ReleaseNativeLock(lock)
	prior, err := desktopupdate.ReadSelectedComponents(paths.RuntimeRoot)
	if err != nil || !reflect.DeepEqual(prior, previous) {
		return nil // A concurrent user choice supersedes the startup snapshot.
	}
	if prior == nil {
		prior = legacyManualSelection(paths, catalog)
		if prior == nil {
			return nil
		}
	} else if prior.ReleaseID == identity.ReleaseID || packagedComponentRelease(paths) != identity.ReleaseID {
		return nil
	}
	// Keep old revisions for Core's post-cutover cleanup. Only its probe of
	// the new release can authorize loading a component, even at the same pin.
	for id, revision := range prior.VerifiedComponents {
		if revision != prior.SourceRevisions[id] && !slices.Contains(prior.RetiredRevisions[id], revision) {
			if prior.RetiredRevisions == nil {
				prior.RetiredRevisions = map[string][]string{}
			}
			prior.RetiredRevisions[id] = append(prior.RetiredRevisions[id], revision)
		}
	}
	tx, err := randomHexToken()
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	prior.ReleaseID, prior.ComponentsSHA256 = identity.ReleaseID, hex.EncodeToString(digest[:])
	prior.TransactionID, prior.VerifiedComponents = tx[:32], nil
	return desktopupdate.SaveSelectedComponents(paths.RuntimeRoot, *prior)
}

func legacyManualSelection(paths RuntimePaths, catalog *pythonComponentCatalog) *desktopupdate.SelectedComponents {
	state, err := readRuntimeState(paths.StateFile)
	known := err == nil && state.Profile == "desktop" && sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot) && sameRuntimePath(state.ResourcesRoot, paths.ResourcesRoot)
	var wanted []string
	revisions := map[string]string{}
	needsReplacement := false
	for _, id := range pythonComponentIDs {
		if !known || id == "rag" && state.Config.Algorithm.RAGDisabled {
			continue
		}
		revision := previousComponentRevision(paths, id)
		if revision == "" {
			continue
		}
		wanted = append(wanted, id)
		revisions[id] = revision
		pin := catalog.Components[id]
		if pin.Revision != revision || installedPythonComponentPath(paths, pin) == "" {
			needsReplacement = true
		}
	}
	// An unchanged manual pin/compatible online selection remains usable
	// through the normal path. An OTA activation always requires a target probe.
	if !needsReplacement {
		return nil
	}
	return &desktopupdate.SelectedComponents{Wanted: wanted, SourceRevisions: revisions}
}

func previousComponentRevision(paths RuntimePaths, id string) string {
	base := filepath.Join(paths.RuntimeRoot, "deps", "python-components", id)
	files, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	valid := map[string]bool{}
	for _, f := range files {
		if f.Type()&os.ModeSymlink != 0 {
			continue
		}
		if !f.IsDir() && strings.HasPrefix(f.Name(), "catalog-") && strings.HasSuffix(f.Name(), ".json") {
			raw, e := os.ReadFile(filepath.Join(base, f.Name()))
			var d pythonComponent
			if e != nil || json.Unmarshal(raw, &d) != nil || d.ID != id || d.Platform != runtime.GOOS || d.Arch != runtime.GOARCH || !componentDigestPattern.MatchString(d.Tag) || f.Name() != "catalog-"+d.Tag+".json" ||
				!componentDigestPattern.MatchString(d.Revision) || !componentDigestPattern.MatchString(d.SHA256) || installedPythonComponentPath(paths, d) == "" {
				return ""
			}
			valid[d.Revision] = true
		}
	}
	if len(valid) > 0 {
		if len(valid) == 1 {
			for revision := range valid {
				return revision
			}
		}
		return ""
	}
	// Older packaged pins can lack a catalog receipt. Admit only one complete
	// revision, with a valid manifest, ready hash and a real site-packages tree.
	for _, f := range files {
		if !f.IsDir() || !componentDigestPattern.MatchString(f.Name()) {
			continue
		}
		dir := filepath.Join(base, f.Name())
		raw, e := os.ReadFile(filepath.Join(dir, "bundle-manifest.json"))
		var d pythonComponent
		if e != nil || json.Unmarshal(raw, &d) != nil || d.ID != id || d.Platform != runtime.GOOS || d.Arch != runtime.GOARCH || d.Revision != f.Name() || !componentDigestPattern.MatchString(d.BaseFingerprint) || d.PythonABI == "" || len(d.Packages) == 0 {
			continue
		}
		ready, e := os.ReadFile(filepath.Join(dir, ".ready"))
		if e != nil {
			continue
		}
		digest := strings.TrimSpace(string(ready))
		if !componentDigestPattern.MatchString(digest) || (d.SHA256 != "" && d.SHA256 != digest) {
			continue
		}
		d.SHA256 = digest
		if installedPythonComponentPath(paths, d) != "" {
			valid[d.Revision] = true
		}
	}
	if len(valid) == 1 {
		for revision := range valid {
			return revision
		}
	}
	return ""
}

// The OTA transaction preserves intent even if a selected overlay no longer
// loads. Only the target catalog can authorize a payload for installation.
func sourceComponentSelection(paths RuntimePaths, identity desktopupdate.Config) ([]string, map[string]desktopupdate.ComponentDescriptor) {
	var catalog struct {
		Components map[string]desktopupdate.ComponentDescriptor
	}
	if raw, err := readUpdateStateBytes(filepath.Join(paths.ResourcesRoot, "config", "python-components.json")); err == nil {
		_ = json.Unmarshal(raw, &catalog)
	}
	prior, _ := desktopupdate.ReadSelectedComponents(paths.RuntimeRoot)
	running, err := readRuntimeState(paths.StateFile)
	usedRAG := err == nil && running.Profile == "desktop" && sameRuntimePath(running.RuntimeRoot, paths.RuntimeRoot) &&
		sameRuntimePath(running.ResourcesRoot, paths.ResourcesRoot) && !running.Config.Algorithm.RAGDisabled
	sources := map[string]desktopupdate.ComponentDescriptor{}
	var wanted []string
	for _, id := range pythonComponentIDs {
		pin := catalog.Components[id]
		base := filepath.Join(paths.RuntimeRoot, "deps", "python-components", id)
		selected := (prior != nil && slices.Contains(prior.Wanted, id)) || (id == "rag" && pin.ID == "rag" && usedRAG)
		// A fixed pin or an online receipt can predate selected-update.json.
		// Revision directories are only published after installation.
		entries, _ := os.ReadDir(base)
		for _, entry := range entries {
			if entry.IsDir() && componentDigestPattern.MatchString(entry.Name()) {
				selected = true
			}
		}
		if componentDigestPattern.MatchString(pin.Tag) {
			receipt := filepath.Join(base, "catalog-"+pin.Tag+".json")
			if info, err := os.Lstat(receipt); err == nil && info.Mode().IsRegular() {
				selected = true
				var old desktopupdate.ComponentDescriptor
				if raw, err := readUpdateStateBytes(receipt); err == nil && json.Unmarshal(raw, &old) == nil &&
					old.Tag == pin.Tag && old.ID == id && old.Platform == identity.Platform && old.Arch == identity.Arch &&
					desktopupdate.ValidUpdateComponent(old) {
					pin = old
				}
			}
		}
		if !selected {
			continue
		}
		wanted = append(wanted, id)
		if pin.ID == id && pin.Platform == identity.Platform && pin.Arch == identity.Arch && desktopupdate.ValidUpdateComponent(pin) {
			sources[id] = pin
		}
	}
	slices.Sort(wanted)
	return wanted, sources
}
