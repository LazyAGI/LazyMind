package systemdeps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	appLog "lazymind/core/log"
)

// Download addresses and revisions come from the installed app's bound
// catalog. The durable record contains only which optional components to keep.
type selectedComponentUpdate struct {
	ReleaseID        string              `json:"releaseId"`
	CatalogSHA256    string              `json:"componentsSHA256"`
	TransactionID    string              `json:"transactionId"`
	Wanted           []string            `json:"wanted"`
	SourceRevisions  map[string]string   `json:"sourceRevisions,omitempty"`
	RetiredRevisions map[string][]string `json:"retiredRevisions,omitempty"`
	Verified         map[string]string   `json:"verifiedComponents,omitempty"`
}

func (want selectedComponentUpdate) sameRelease(other selectedComponentUpdate) bool {
	return want.ReleaseID == other.ReleaseID && want.CatalogSHA256 == other.CatalogSHA256 &&
		want.TransactionID == other.TransactionID
}

func (want selectedComponentUpdate) save(root string) error {
	raw, err := json.Marshal(want)
	if err != nil {
		return err
	}
	return componentAtomicWrite(selectionFile(root), raw)
}

func (env *PythonComponentMaintenanceContext) componentHelperOutput(ctx context.Context, action string) ([]byte, error) {
	helperName := "lazymind-update-helper"
	if runtime.GOOS == "windows" {
		helperName += ".exe"
	}
	// Allow the helper's bounded 60-second signature verification to finish.
	bounded, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	command := exec.CommandContext(bounded, filepath.Join(env.ResourcesRoot, "bin", helperName), action)
	configureComponentCommand(command)
	return command.Output()
}

func (env *PythonComponentMaintenanceContext) VerifyInstalledRelease(ctx context.Context) error {
	output, err := env.componentHelperOutput(ctx, "verify-identity")
	var identity struct {
		Status string
		Config struct {
			ReleaseID       string
			Version         string
			UpdaterProtocol int
		}
	}
	if err != nil || len(output) > 1024*1024 || json.Unmarshal(output, &identity) != nil ||
		identity.Status != "enabled" || identity.Config.ReleaseID == "" {
		return errors.New("installed component runtime identity unavailable")
	}
	env.ReleaseID = identity.Config.ReleaseID
	env.InstalledVersion = identity.Config.Version
	env.UpdaterProtocol = identity.Config.UpdaterProtocol
	env.artifactOnly = false
	return nil
}

func selectionFile(runtimeRoot string) string {
	return filepath.Join(runtimeRoot, "deps", "python-components", "selected-update.json")
}

func deferSelectedComponents(env PythonComponentMaintenanceContext, record componentMaintenanceRecord) error {
	invalid := errors.New("component_state_unknown")
	if record.RepairTarget != nil && !pythonComponentDigest.MatchString(record.RepairTarget.AcceptanceDigest) {
		return invalid
	}
	catalog, err := readMaintenanceCatalog(record)
	if err != nil {
		return err
	}
	installed, err := componentFileBytes(filepath.Join(env.ResourcesRoot, "config", "python-components.json"), 1024*1024)
	if err != nil {
		return invalid
	}
	if _, err := parseBoundComponentCatalog(installed, record.ComponentsSHA256); err != nil {
		return err
	}
	updates := record.ComponentUpdates
	if record.SourceComponent != nil {
		if updates != nil || record.TargetComponent == nil {
			return invalid
		}
		updates = map[string]componentMaintenanceUpdate{"rag": {Source: *record.SourceComponent, Target: *record.TargetComponent}}
	}
	want := selectedComponentUpdate{ReleaseID: env.ReleaseID, CatalogSHA256: record.ComponentsSHA256, TransactionID: record.TransactionID, Wanted: []string{}}
	wanted := record.WantedComponents
	if wanted == nil {
		wanted = slices.Sorted(maps.Keys(updates))
	}
	if len(wanted) != len(updates) {
		return invalid
	}
	for i, id := range wanted {
		update, ok := updates[id]
		if !ok || pythonComponentRuleFor(id) == nil || slices.Contains(wanted[:i], id) || (update.Source.ID != id && (record.WantedComponents == nil || update.Source.ID != "")) {
			return invalid
		}
		target, exists := catalog.Components[id]
		expected := update.Target
		if repair := record.RepairTarget; repair != nil {
			expected = repair.TargetComponents[id]
			if id == "rag" && repair.TargetComponent != nil {
				expected = *repair.TargetComponent
			}
		}
		if exists != (expected.ID != "") || (exists && !reflect.DeepEqual(target, expected)) {
			return invalid
		}
		want.Wanted = append(want.Wanted, id)
		if update.Source.Revision != "" {
			if want.SourceRevisions == nil {
				want.SourceRevisions = map[string]string{}
			}
			want.SourceRevisions[id] = update.Source.Revision
		}
	}
	if slices.Contains(want.Wanted, "rag") != record.SourceHadRAG {
		return invalid
	}
	slices.Sort(want.Wanted)
	previous, previousErr := readSelectedComponentUpdate(env.RuntimeRoot)
	if previousErr == nil && previous.sameRelease(want) && slices.Equal(previous.Wanted, want.Wanted) {
		return nil
	}
	// An interrupted target may have already written this transaction's receipt.
	keepRetirements := previousErr == nil && (previous.ReleaseID == record.SourceReleaseID ||
		record.RepairTarget != nil && previous.TransactionID == record.TransactionID)
	for _, id := range want.Wanted {
		if keepRetirements {
			for _, revision := range previous.retirementRevisions(id) {
				if revision == want.SourceRevisions[id] {
					continue
				}
				if want.RetiredRevisions == nil {
					want.RetiredRevisions = map[string][]string{}
				}
				want.RetiredRevisions[id] = append(want.RetiredRevisions[id], revision)
			}
		}
		target, exists := catalog.Components[id]
		if !exists || !slices.Contains(want.retirementRevisions(id), target.Revision) ||
			!reusableSelectedComponent(env.RuntimeRoot, target, false) {
			continue
		}
		if err := bindReusedComponent(env.RuntimeRoot, target); err != nil {
			appLog.Logger.Warn().Str("component", id).Err(err).Msg("component.reuse.deferred")
			continue
		}
		if want.Verified == nil {
			want.Verified = map[string]string{}
		}
		want.Verified[id] = target.Revision
	}
	if err := want.save(env.RuntimeRoot); err != nil {
		return invalid
	}
	return nil
}

func readSelectedComponentUpdate(root string) (selectedComponentUpdate, error) {
	var want selectedComponentUpdate
	raw, err := componentFileBytes(selectionFile(root), 2*1024*1024)
	if err != nil {
		return want, err
	}
	if json.Unmarshal(raw, &want) != nil || want.ReleaseID == "" || len(want.TransactionID) != 32 {
		return want, errors.New("component_state_unknown")
	}
	if _, err := hex.DecodeString(want.TransactionID); err != nil {
		return want, err
	}
	for i, id := range want.Wanted {
		if pythonComponentRuleFor(id) == nil || slices.Contains(want.Wanted[:i], id) {
			return want, errors.New("component_state_unknown")
		}
	}
	return want, nil
}

func installedBoundCatalog(resources, digest string) (maintenanceCatalog, error) {
	raw, err := componentFileBytes(filepath.Join(resources, "config", "python-components.json"), 1024*1024)
	if err != nil {
		return maintenanceCatalog{}, err
	}
	return parseBoundComponentCatalog(raw, digest)
}

func (env *PythonComponentMaintenanceContext) selectedCatalog() (selectedComponentUpdate, maintenanceCatalog, error) {
	want, err := readSelectedComponentUpdate(env.RuntimeRoot)
	if err != nil {
		return want, maintenanceCatalog{}, err
	}
	if want.ReleaseID != env.ReleaseID {
		return want, maintenanceCatalog{}, errors.New("update_transaction_conflict")
	}
	catalog, err := installedBoundCatalog(env.ResourcesRoot, want.CatalogSHA256)
	return want, catalog, err
}

// A later explicit installation on the packaged tag supersedes the pending
// choice. Only reuse an existing, locally validated overlay in that case.
func (want selectedComponentUpdate) target(root string, pin PythonComponent) PythonComponent {
	selected := installedPythonDescriptor(root, pin)
	if selected.Revision != pin.Revision && selected.Revision == want.Verified[pin.ID] &&
		reusableSelectedComponent(root, selected, true) {
		return selected
	}
	return pin
}

func (want selectedComponentUpdate) ready(root string, pin, target PythonComponent) bool {
	// target has already validated any explicit override's complete content.
	return want.Verified[target.ID] == target.Revision && exactComponentSelection(root, target) &&
		(target.Revision != pin.Revision || selectedComponentContentMatches(pythonComponentDir(root, target), target))
}

func reusableSelectedComponent(root string, target PythonComponent, allowContentReceipt bool) bool {
	if !realSelectedComponentDir(root, target) {
		return false
	}
	dir := pythonComponentDir(root, target)
	ready, err := componentFileBytes(filepath.Join(dir, ".ready"), 66)
	if err != nil || !pythonComponentDigest.MatchString(strings.TrimSpace(string(ready))) ||
		validatePythonComponent(dir, target) != nil {
		return false
	}
	// Startup reuse requires a match to the signed revision.
	return (allowContentReceipt && strings.TrimSpace(string(ready)) == target.SHA256 &&
		selectedComponentContentMatches(dir, target)) || selectedComponentRevisionMatches(dir, target)
}

func bindReusedComponent(root string, target PythonComponent) error {
	dir := pythonComponentDir(root, target)
	if err := writeSelectedComponentContent(dir, target); err != nil {
		return err
	}
	if err := componentAtomicWrite(filepath.Join(dir, ".ready"), []byte(target.SHA256+"\n")); err != nil {
		return err
	}
	return savePythonDescriptor(root, target)
}

// This read-only preflight avoids a full app signature check on every boot of
// a desktop that has already verified all installed optional components.
func HasPendingSelectedComponentWork(root, resources string) (bool, error) {
	if clusterInstallVersion(root) != "" {
		return true, nil
	}
	if _, err := os.Lstat(selectionFile(root)); os.IsNotExist(err) {
		return false, nil
	}
	want, err := readSelectedComponentUpdate(root)
	if err != nil {
		return false, err
	}
	catalog, err := installedBoundCatalog(resources, want.CatalogSHA256)
	if err != nil {
		return false, err
	}
	for _, id := range want.Wanted {
		if pin, ok := catalog.Components[id]; ok {
			target := want.target(root, pin)
			if !want.ready(root, pin, target) || len(want.sourcesToRelease(root, target)) != 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

// Run once per selected component so an offline mirror for one component
// cannot delay another. A subsequent Core process reopens the same record.
func (env *PythonComponentMaintenanceContext) ReconcileSelectedPythonComponents(ctx context.Context, initialRetry time.Duration) error {
	if version := clusterInstallVersion(env.RuntimeRoot); version != "" {
		if err := env.registerClusterInstall(ctx, version); err != nil {
			return err
		}
		if _, err := os.Lstat(selectionFile(env.RuntimeRoot)); os.IsNotExist(err) {
			return nil
		}
	}
	want, catalog, err := env.selectedCatalog()
	if err != nil {
		return err
	}
	cleanupErr := env.releaseSelectedSources(ctx, want, catalog)
	var workers sync.WaitGroup
	for _, id := range want.Wanted {
		entry, available := catalog.Components[id]
		if !available {
			continue
		}
		workers.Add(1)
		go func(target PythonComponent) {
			defer workers.Done()
			delay := initialRetry
			if delay <= 0 {
				delay = time.Second
			}
			for ctx.Err() == nil {
				current, _, err := env.selectedCatalog()
				if err != nil || !current.sameRelease(want) || !slices.Contains(current.Wanted, target.ID) {
					return
				}
				chosen := current.target(env.RuntimeRoot, target)
				if current.ready(env.RuntimeRoot, target, chosen) {
					return
				}
				err = env.reconcileComponent(ctx, current, catalog.RuntimeBaseFingerprint, target, chosen)
				if err == nil || ctx.Err() != nil {
					return
				}
				appLog.Logger.Warn().Str("component", target.ID).Dur("retry", delay).Err(err).Msg("component.update.retry")
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
				delay = min(5*time.Minute, 2*delay)
			}
		}(entry)
	}
	workers.Wait()
	return errors.Join(ctx.Err(), cleanupErr)
}

// The current Core's environment records the revision selected at service
// startup. A staged or just-verified overlay alone cannot witness cutover.
func (want selectedComponentUpdate) retirementRevisions(id string) []string {
	revisions := append(slices.Clone(want.RetiredRevisions[id]), want.SourceRevisions[id])
	slices.Sort(revisions)
	return slices.DeleteFunc(slices.Compact(revisions), func(revision string) bool {
		return !pythonComponentDigest.MatchString(revision)
	})
}

func (want selectedComponentUpdate) sourcesToRelease(root string, target PythonComponent) []string {
	site := filepath.Join(pythonComponentDir(root, target), "site-packages")
	if want.Verified[target.ID] != target.Revision || !slices.Contains(filepath.SplitList(os.Getenv("LAZYMIND_PYTHON_COMPONENT_PATHS")), site) {
		return nil
	}
	return slices.DeleteFunc(want.retirementRevisions(target.ID), func(revision string) bool { return revision == target.Revision })
}

func (env *PythonComponentMaintenanceContext) releaseSelectedSources(ctx context.Context, want selectedComponentUpdate, catalog maintenanceCatalog) error {
	for _, id := range want.Wanted {
		if pin, ok := catalog.Components[id]; ok && len(want.sourcesToRelease(env.RuntimeRoot, want.target(env.RuntimeRoot, pin))) != 0 {
			return env.pruneSelectedSources(ctx, want)
		}
	}
	return nil
}

func (env *PythonComponentMaintenanceContext) pruneSelectedSources(ctx context.Context, want selectedComponentUpdate) error {
	state, err := componentMaintenanceStateLock(ctx, env.UpdaterRoot)
	if err != nil {
		return err
	}
	defer releaseComponentLock(state)
	if _, err := os.Lstat(filepath.Join(env.UpdaterRoot, "native-v2", "active.json")); !os.IsNotExist(err) {
		return errors.New("update_transaction_busy")
	}
	if !env.componentCutoverReady() {
		return errors.New("component_runtime_not_ready")
	}
	writer, err := acquireComponentWriter(env.RuntimeRoot)
	if err != nil {
		return err
	}
	defer releaseComponentLock(writer)
	current, catalog, err := env.selectedCatalog()
	if err != nil || !current.sameRelease(want) {
		return err
	}
	root, err := os.OpenRoot(env.RuntimeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	var cleanupErr error
	for _, id := range current.Wanted {
		pin, ok := catalog.Components[id]
		if !ok {
			continue
		}
		target := current.target(env.RuntimeRoot, pin)
		previous := current.sourcesToRelease(env.RuntimeRoot, target)
		if len(previous) == 0 || !realSelectedComponentDir(env.RuntimeRoot, target) || !current.ready(env.RuntimeRoot, pin, target) {
			continue
		}
		for _, revision := range previous {
			if err := removeSelectedSource(root, id, revision); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				continue
			}
			if revision == current.SourceRevisions[id] {
				delete(current.SourceRevisions, id)
			}
			remaining := slices.DeleteFunc(current.RetiredRevisions[id], func(old string) bool { return old == revision })
			if len(remaining) == 0 {
				delete(current.RetiredRevisions, id)
			} else {
				current.RetiredRevisions[id] = remaining
			}
		}
	}
	return errors.Join(cleanupErr, current.save(env.RuntimeRoot))
}

// The supervisor only marks the current runtime ready after all of its
// services, including the algorithm workers, have passed readiness checks.
func (env *PythonComponentMaintenanceContext) componentCutoverReady() bool {
	var state struct {
		Profile, OwnerToken, RuntimeRoot, ResourcesRoot, OverallStatus string
	}
	owner := os.Getenv("LAZYMIND_RUNTIME_OWNER_TOKEN")
	raw, err := componentFileBytes(filepath.Join(env.RuntimeRoot, "state", "runtime-state.json"), 1024*1024)
	return owner != "" && err == nil && json.Unmarshal(raw, &state) == nil && state.Profile == "desktop" &&
		state.OwnerToken == owner && state.OverallStatus == "ready" &&
		filepath.Clean(state.RuntimeRoot) == filepath.Clean(env.RuntimeRoot) &&
		filepath.Clean(state.ResourcesRoot) == filepath.Clean(env.ResourcesRoot)
}

func removeSelectedSource(root *os.Root, id, revision string) error {
	parent := filepath.Join("deps", "python-components", id)
	old := filepath.Join(parent, revision)
	if info, err := root.Lstat(old); err == nil && info.Mode().Type() == os.ModeDir {
		if err := root.RemoveAll(old); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return errors.New("component_path_invalid")
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(parent))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "catalog-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(parent, entry.Name())
		raw, err := componentFileBytes(filepath.Join(root.Name(), path), 1024*1024)
		var receipt PythonComponent
		if err == nil && json.Unmarshal(raw, &receipt) == nil && receipt.ID == id && receipt.Revision == revision &&
			pythonComponentDigest.MatchString(receipt.Tag) && entry.Name() == "catalog-"+receipt.Tag+".json" {
			if err := root.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

func (env *PythonComponentMaintenanceContext) reconcileComponent(ctx context.Context, want selectedComponentUpdate, fingerprint string, pin, target PythonComponent) error {
	active := filepath.Join(env.UpdaterRoot, "native-v2", "active.json")
	if _, err := os.Lstat(active); !os.IsNotExist(err) {
		return errors.New("update_transaction_busy")
	}
	root, err := os.OpenRoot(env.RuntimeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	// Per-component locking lets a new worker reclaim a previous process's
	// partial transfer, without blocking another component or an app update.
	id := target.ID
	parent := filepath.Join("deps", "python-components", ".selected-stages", id)
	if err := root.MkdirAll(parent, 0700); err != nil {
		return err
	}
	for dir := parent; dir != "."; dir = filepath.Dir(dir) {
		fi, err := root.Lstat(dir)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return errors.New("component_path_invalid")
		}
	}
	lockPath := filepath.Join(parent, "writer.lock")
	lock, err := root.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	locked, err := tryComponentLock(lock)
	if err != nil || !locked {
		lock.Close()
		return errors.New("update_transaction_busy")
	}
	defer releaseComponentLock(lock)
	work := filepath.Join(parent, "work")
	if err := root.RemoveAll(work); err != nil {
		return err
	}
	defer root.RemoveAll(work)
	pinned := target.Revision == pin.Revision
	final := pythonComponentDir(env.RuntimeRoot, target)
	probe := func(path string) error {
		probes := map[string]componentProbeInput{id: {Path: filepath.Join(path, "site-packages"), Descriptor: target}}
		return verifyTargetComponents(ctx, probes, fingerprint, *env)
	}
	reuse := reusableSelectedComponent(env.RuntimeRoot, target, true)
	if !pinned && !reuse {
		return errors.New("component_selection_changed")
	}
	if reuse {
		if err := probe(final); err != nil {
			if !pinned || ctx.Err() != nil {
				return err
			}
			reuse = false
		}
	}
	var stage componentMaintenanceStageItem
	if !reuse {
		stage, err = downloadTargetComponentIn(ctx, *env, root, target, work)
		if err != nil {
			return err
		}
		path := filepath.Join(env.RuntimeRoot, stage.StagePath)
		if err := writeSelectedComponentContent(path, target); err != nil {
			return err
		}
		if err := probe(path); err != nil {
			return err
		}
	}
	state, err := componentMaintenanceStateLock(ctx, env.UpdaterRoot)
	if err != nil {
		return err
	}
	defer releaseComponentLock(state)
	writer, err := acquireComponentWriter(env.RuntimeRoot)
	if err != nil {
		return err
	}
	defer releaseComponentLock(writer)
	if _, err := os.Lstat(active); !os.IsNotExist(err) {
		return errors.New("update_transaction_busy")
	}
	current, _, err := env.selectedCatalog()
	if err != nil || !current.sameRelease(want) || !slices.Contains(current.Wanted, target.ID) || !reflect.DeepEqual(current.target(env.RuntimeRoot, pin), target) {
		return errors.New("update_transaction_conflict")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reuse {
		if !reusableSelectedComponent(env.RuntimeRoot, target, true) {
			return errors.New("component_selection_changed")
		}
		if !exactComponentSelection(env.RuntimeRoot, target) || !selectedComponentContentMatches(final, target) {
			if err := bindReusedComponent(env.RuntimeRoot, target); err != nil {
				return err
			}
		}
	} else {
		path := filepath.Join(env.RuntimeRoot, stage.StagePath)
		if !selectedComponentContentMatches(path, target) {
			return errors.New("component_file_invalid")
		}
		if !exactComponentSelection(env.RuntimeRoot, target) || !selectedComponentContentMatches(final, target) {
			stages := map[string]componentMaintenanceStageItem{id: stage}
			updates := map[string]componentMaintenanceUpdate{id: {Target: target}}
			if err := replaceSelectedComponent(env.RuntimeRoot, root, parent, target, stages, updates); err != nil {
				return err
			}
		}
	}
	if current.Verified == nil {
		current.Verified = map[string]string{}
	}
	current.Verified[id] = target.Revision
	return current.save(env.RuntimeRoot)
}

// Keep the previous directory intact until the fixed ZIP passes verification.
// This scoped replacement runs under the state and component writer locks.
func replaceSelectedComponent(runtimeRoot string, root *os.Root, parent string, target PythonComponent, stages map[string]componentMaintenanceStageItem, updates map[string]componentMaintenanceUpdate) error {
	final := filepath.Join("deps", "python-components", target.ID, target.Revision)
	for dir := final; dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if !os.IsNotExist(err) && (err != nil || info.Mode().Type() != os.ModeDir) {
			return errors.New("component_path_invalid")
		}
	}
	var backup string
	if _, err := root.Lstat(final); err == nil {
		previous, err := os.MkdirTemp(filepath.Join(runtimeRoot, parent), "previous-")
		if err != nil {
			return err
		}
		backup = filepath.Join(parent, filepath.Base(previous))
		if err := root.Rename(final, filepath.Join(backup, "payload")); err != nil {
			_ = root.Remove(backup)
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	err := activateTargetComponents(runtimeRoot, root, stages, updates, []string{target.ID})
	if backup == "" {
		return err
	}
	if err != nil {
		if rollback := root.RemoveAll(final); rollback != nil {
			return errors.Join(err, rollback)
		}
		if rollback := root.Rename(filepath.Join(backup, "payload"), final); rollback != nil {
			return errors.Join(err, rollback)
		}
	}
	_ = root.RemoveAll(backup)
	return err
}

var errRAGTargetVerification = errors.New("component_target_verification_failed")

// A failed identity check cannot turn a protocol 2 bundle into a legacy
// installation. These files only restrict fallback, never authorize a release.
func legacyRAGInstallationAllowed(resources string) bool {
	if resources == "" {
		return true
	}
	file := filepath.Join(filepath.Dir(resources), "app-update.yml")
	if _, err := os.Lstat(file); os.IsNotExist(err) {
		_, err = os.Lstat(filepath.Join(resources, "config", "update-format-v2.json"))
		return os.IsNotExist(err) // Unconfigured bundle.
	}
	raw, err := componentFileBytes(file, 1024*1024)
	var metadata struct{ LazyMind struct{ Protocol int } }
	return err == nil && json.Unmarshal(raw, &metadata) == nil && metadata.LazyMind.Protocol == 1
}

// Both the first-launch worker and explicit installs hold the component writer
// lock. Preserve existing choices and proofs when adding a deferred component.
func (env *PythonComponentMaintenanceContext) selectForInstall(id string, initial bool) (selectedComponentUpdate, maintenanceCatalog, error) {
	var want selectedComponentUpdate
	var catalog maintenanceCatalog
	var err error
	if initial {
		want, catalog, err = initialComponentSelection(*env)
	} else {
		want, catalog, err = env.selectedCatalog()
	}
	if _, ok := catalog.Components[id]; err == nil && ok && !slices.Contains(want.Wanted, id) {
		want.Wanted = append(want.Wanted, id)
		slices.Sort(want.Wanted)
		err = want.save(env.RuntimeRoot)
	}
	return want, catalog, err
}

// The explicit install path already owns the component writer lock. Persist
// the user's choice before transfer, even if the app has never been upgraded.
func installRequestedPythonComponent(ctx context.Context, env PythonComponentMaintenanceContext, entry PythonComponent) error {
	_, statErr := os.Lstat(selectionFile(env.RuntimeRoot))
	if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	// The unconfigured package's first-launch worker can have registered a
	// selection while the user was opening the manual install dialog.
	var identityErr error
	if statErr == nil {
		identityErr = env.ResolveComponentRelease(ctx)
	} else {
		identityErr = env.VerifyInstalledRelease(ctx)
	}
	if os.IsNotExist(statErr) && (identityErr != nil || env.UpdaterProtocol != 2) {
		if entry.ID == "rag" && !legacyRAGInstallationAllowed(env.ResourcesRoot) {
			return errors.New("component_state_unknown")
		}
		return installPythonComponent(ctx, env.RuntimeRoot, entry, entry.URL)
	}
	if identityErr != nil {
		return identityErr
	}
	want, catalog, err := env.selectForInstall(entry.ID, os.IsNotExist(statErr))
	if err != nil {
		return err
	}
	pin, ok := catalog.Components[entry.ID]
	if !ok {
		return errors.New("component_state_unknown")
	}
	// A new RAG payload must pass the full target probe before .ready or
	// its receipt becomes visible. Reused files are probed in place.
	var verifiedRevision string
	verify := func(dir string, target PythonComponent) error {
		probe := componentProbeInput{Path: filepath.Join(dir, "site-packages"), Descriptor: target}
		if err := verifyTargetComponents(ctx, map[string]componentProbeInput{target.ID: probe}, catalog.RuntimeBaseFingerprint, env); err != nil {
			if target.ID == "rag" {
				return errors.Join(errRAGTargetVerification, err)
			}
			return err
		}
		verifiedRevision = target.Revision
		return writeSelectedComponentContent(dir, target)
	}
	prepare := writeSelectedComponentContent
	if entry.ID == "rag" {
		prepare = verify
	}
	if err := installPythonComponentWithContentCheck(ctx, env.RuntimeRoot, entry, entry.URL, prepare); err != nil {
		return err
	}
	target := installedPythonDescriptor(env.RuntimeRoot, pin)
	if (verifiedRevision != "" && verifiedRevision != target.Revision) || !reusableSelectedComponent(env.RuntimeRoot, target, true) {
		return errors.New("component_state_unknown")
	}
	if verifiedRevision == "" {
		if err := verify(pythonComponentDir(env.RuntimeRoot, target), target); err != nil {
			return err
		}
	}
	// Reusing the packaged overlay skips the download path that writes the
	// online receipt. Bind it only after both content and imports passed.
	if target.ID == "rag" && target.CatalogURL != "" && !exactComponentSelection(env.RuntimeRoot, target) {
		if _, err := os.Lstat(pythonDescriptorPath(env.RuntimeRoot, target)); !os.IsNotExist(err) {
			return errors.New("component_state_unknown")
		}
		if err := savePythonDescriptor(env.RuntimeRoot, target); err != nil {
			return err
		}
	}
	if want.Verified == nil {
		want.Verified = map[string]string{}
	}
	want.Verified[target.ID] = target.Revision
	return want.save(env.RuntimeRoot)
}

func initialComponentSelection(env PythonComponentMaintenanceContext) (selectedComponentUpdate, maintenanceCatalog, error) {
	raw, err := componentFileBytes(filepath.Join(env.ResourcesRoot, "config", "python-components.json"), 1024*1024)
	if err != nil {
		return selectedComponentUpdate{}, maintenanceCatalog{}, err
	}
	hash := sha256.Sum256(raw)
	digest := hex.EncodeToString(hash[:])
	catalog, err := parseBoundComponentCatalog(raw, digest)
	if err != nil {
		return selectedComponentUpdate{}, catalog, err
	}
	var tx [16]byte
	if _, err := rand.Read(tx[:]); err != nil {
		return selectedComponentUpdate{}, catalog, err
	}
	want := selectedComponentUpdate{ReleaseID: env.ReleaseID, CatalogSHA256: digest, TransactionID: hex.EncodeToString(tx[:]),
		Verified: map[string]string{}}
	for _, pin := range catalog.Components {
		chosen := installedPythonDescriptor(env.RuntimeRoot, pin)
		if exactComponentSelection(env.RuntimeRoot, chosen) {
			want.Wanted = append(want.Wanted, pin.ID)
			if reusableSelectedComponent(env.RuntimeRoot, chosen, true) {
				want.Verified[pin.ID] = chosen.Revision
			}
		}
	}
	slices.Sort(want.Wanted)
	return want, catalog, nil
}
