package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winfile"
)

type RuntimeUpdateBootstrap struct {
	ForwardMigration bool                           `json:"forwardMigration,omitempty"`
	TransactionID    string                         `json:"transactionId"`
	Owner            string                         `json:"owner"`
	ReleaseID        string                         `json:"releaseId"`
	DataProfile      string                         `json:"dataProfile"`
	Storage          *UpdateStorageSnapshot         `json:"storage"`
	ExpectedPeers    []string                       `json:"expectedPeers"`
	Actor            *desktopupdate.ProcessIdentity `json:"actor,omitempty"`
}

func bootstrapTransaction(cfg RuntimeConfig) string {
	if cfg.UpdateBootstrap != nil {
		return cfg.UpdateBootstrap.TransactionID
	}
	return ""
}
func updateBootstrapEnvironment(cfg RuntimeConfig) []string {
	if cfg.UpdateBootstrap == nil {
		if cfg.clearInheritedBootstrap {
			return []string{"LAZYMIND_UPDATE_BOOTSTRAP_TRANSACTION=", "LAZYMIND_UPDATE_BOOTSTRAP_OWNER=", "LAZYMIND_UPDATE_BOOTSTRAP_STORAGE=", "LAZYMIND_UPDATE_BOOTSTRAP_FORWARD="}
		}
		return nil
	}
	raw, _ := json.Marshal(cfg.UpdateBootstrap.Storage)
	forward := ""
	if cfg.UpdateBootstrap.ForwardMigration {
		forward = "1"
	}
	return []string{"LAZYMIND_UPDATE_BOOTSTRAP_FORWARD=" + forward, "LAZYMIND_UPDATE_BOOTSTRAP_TRANSACTION=" + cfg.UpdateBootstrap.TransactionID, "LAZYMIND_UPDATE_BOOTSTRAP_OWNER=" + cfg.UpdateBootstrap.Owner, "LAZYMIND_UPDATE_BOOTSTRAP_STORAGE=" + string(raw)}
}
func readNativeConfiguration(ctx context.Context, paths RuntimePaths) (desktopupdate.Config, error) {
	// Nested consumers such as Python payload retention may use only the same
	// live installation's proof and must recheck its current transaction.
	if p := actionProof(ctx); p != nil && !p.retired && p.record != nil {
		return readBootstrapRecordIdentity(ctx, p.root, paths, p.record)
	}
	return readInstalledUpdateConfiguration(ctx, paths, "verify-identity")
}

// A config query reads the packaged mode only. A verified identity requires
// verify-identity, which never accepts a disabled configuration.
func readInstalledUpdateConfiguration(ctx context.Context, paths RuntimePaths, action string, arguments ...string) (desktopupdate.Config, error) {
	var result struct {
		Status string
		Config desktopupdate.Config
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return result.Config, err
	}
	// Allow the helper's bounded 60-second signature verification to finish.
	bounded, cancel := context.WithTimeout(ctx, nativeIdentityTimeout)
	defer cancel()
	cmd := exec.CommandContext(bounded, filepath.Join(paths.ResourcesRoot, "bin", executableName("lazymind-update-helper")), append([]string{action}, arguments...)...)
	configureRunnerProcess(cmd)
	var output bytes.Buffer
	cmd.Stdout = &output
	err = desktopupdate.StartInstalledIdentityHelper(bounded, root, paths.ResourcesRoot, func() error {
		if err := cmd.Start(); err != nil {
			return updateStateFailure("native_install_unavailable")
		}
		return nil
	})
	if err != nil {
		return result.Config, err
	}
	if err := cmd.Wait(); err != nil || output.Len() > 1024*1024 || json.Unmarshal(output.Bytes(), &result) != nil {
		return result.Config, updateStateFailure("native_install_unavailable")
	}
	if action == "config" && result.Status == "disabled" {
		return desktopupdate.Config{}, nil
	}
	if result.Status != "enabled" || desktopupdate.ValidateConfig(result.Config) != nil {
		return result.Config, updateStateFailure("native_install_unavailable")
	}
	return result.Config, nil
}
func nativeIdentityMatches(record *desktopupdate.NativeRecord, c desktopupdate.Config, paths RuntimePaths) bool {
	return (c.Mode == "windows-policy") == (record.Mode == "windows-policy") && c.TrustDomain == record.TrustDomain && c.Audience == record.Audience && c.Channel == record.Channel && c.SigningIdentity == record.SigningIdentity && c.Platform == record.Platform && c.Arch == record.Arch && sameRuntimePath(paths.ResourcesRoot, record.InstallationRoot) && sameRuntimePath(paths.RuntimeRoot, record.RuntimeRoot)
}
func nativeStorageSnapshot(record *desktopupdate.NativeRecord) *UpdateStorageSnapshot {
	return &UpdateStorageSnapshot{Version: 2, Databases: record.SourceStorage.Databases, SegmentStore: record.SourceStorage.SegmentStore, VectorEngine: record.SourceStorage.VectorEngine, VectorPath: record.SourceStorage.VectorPath, LayoutSource: record.SourceStorage.LayoutSource, OptionalAbsent: append([]string(nil), record.SourceStorage.OptionalAbsent...)}
}
func compareNativeStorage(cfg RuntimeConfig, record *desktopupdate.NativeRecord) error {
	if cfg.UpdateStorage == nil || len(cfg.UpdateStorage.Databases) != 9 || cfg.UpdateStorage.SegmentStore != record.SourceStorage.SegmentStore || cfg.ModeProfile.VectorStore.Engine != record.SourceStorage.VectorEngine || !sameRuntimePath(cfg.ModeProfile.VectorStore.DBPath, record.SourceStorage.VectorPath) {
		return updateStateFailure("update_storage_mismatch")
	}
	for family, path := range record.SourceStorage.Databases {
		if !sameRuntimePath(cfg.UpdateStorage.Databases[family], path) {
			return updateStateFailure("update_storage_mismatch")
		}
	}
	return nil
}
func nativeScopeIntersects(cfg RuntimeConfig, paths RuntimePaths, record *desktopupdate.NativeRecord) bool {
	scope, err := runtimeUpdateScope(cfg, paths)
	if err != nil {
		return true
	}
	intersects, err := desktopupdate.ScopesIntersect(scope, record.Scope)
	return err != nil || intersects
}

func guardNativeMutation(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return err
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return err
	}
	if record != nil && nativeScopeIntersects(cfg, paths, record) {
		return updateStateFailure("update_incomplete")
	}
	return ctx.Err()
}
func bindNativeStartup(ctx context.Context, cfg *RuntimeConfig, paths *RuntimePaths, tx, owner string) error {
	if p := actionProof(ctx); p != nil && p.owner == "" {
		p.owner = owner
	}
	return bindStartup(ctx, cfg, paths, tx, owner, false)
}

// Up already verified the installed identity. Recheck its transaction binding
// with the same startup lock held by Windows activation and owner changes.
func recheckWindowsBootstrapOwner(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	bootstrap := cfg.UpdateBootstrap
	if bootstrap == nil || bootstrap.Owner != cfg.OwnerToken || bootstrap.Actor == nil {
		return updateStateFailure("update_transaction_conflict")
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return err
	}
	scope, err := runtimeUpdateScope(cfg, paths)
	if err != nil {
		return err
	}
	record, err := desktopupdate.NativeStartupPermission(ctx, root, scope, bootstrap.ReleaseID, bootstrap.TransactionID)
	if err != nil {
		return err
	}
	if record == nil || record.Mode != "windows-policy" || record.Owner != bootstrap.Owner || record.TargetActor == nil ||
		*record.TargetActor != *bootstrap.Actor || !sameRuntimePath(record.InstallationRoot, paths.ResourcesRoot) ||
		!sameRuntimePath(record.RuntimeRoot, paths.RuntimeRoot) || !reflect.DeepEqual(bootstrap.Storage, nativeStorageSnapshot(record)) {
		return updateStateFailure("update_transaction_conflict")
	}
	return nil
}

func bindServiceStartup(ctx context.Context, cfg *RuntimeConfig, paths *RuntimePaths) error {
	if err := inheritCommittedRuntimeStorage(cfg, paths); err != nil {
		return err
	}
	return bindStartup(ctx, cfg, paths, bootstrapTransaction(*cfg), cfg.OwnerToken, true)
}

func bindStartup(ctx context.Context, cfg *RuntimeConfig, paths *RuntimePaths, tx, owner string, service bool) error {
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return err
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return err
	}
	if record == nil {
		if tx != "" {
			return updateStateFailure("update_incomplete")
		}
		return nil
	}
	if !nativeScopeIntersects(*cfg, *paths, record) {
		if tx != "" {
			return updateStateFailure("update_transaction_conflict")
		}
		return nil
	}
	var identity desktopupdate.Config
	if service && cfg.UpdateBootstrap != nil && record.Phase == "activated" && record.TransactionID == tx && owner != "" && record.Owner == owner {
		identity, err = readServiceStartupIdentity(ctx, *paths, record)
		if err != nil && record.Mode == "windows-policy" && ctx.Err() == nil && desktopupdate.ErrorCode(err) == "native_install_unavailable" {
			return errBootstrapServiceIdentity
		}
	} else {
		identity, err = readBootstrapRecordIdentity(ctx, root, *paths, record)
	}
	if err != nil {
		return err
	}
	if !nativeIdentityMatches(record, identity, *paths) {
		return updateStateFailure("update_transaction_conflict")
	}
	scope, err := runtimeUpdateScope(*cfg, *paths)
	if err != nil {
		return err
	}
	admitted, err := desktopupdate.NativeStartupPermission(ctx, root, scope, identity.ReleaseID, tx)
	if err != nil {
		return err
	}
	if admitted == nil {
		if tx != "" {
			return updateStateFailure("update_incomplete")
		}
		return nil
	}
	// The record may have changed during signature verification. Use the
	// record whose component selection and startup permission were checked.
	if (service && startupIdentityBinding(record) != startupIdentityBinding(admitted)) ||
		(record.Mode == "windows-policy" && !reflect.DeepEqual(record, admitted)) {
		return updateStateFailure("update_transaction_conflict")
	}
	record = admitted
	release, version, want, _ := record.EffectiveTarget()
	if !nativeIdentityMatches(record, identity, *paths) || release != identity.ReleaseID || version != identity.Version || identity.UpdaterProtocol != 2 {
		return updateStateFailure("update_transaction_conflict")
	}
	if owner == "" || owner != cfg.OwnerToken || (record.Owner != "" && record.Owner != owner) {
		return updateStateFailure("update_transaction_conflict")
	}
	if service && (cfg.UpdateBootstrap == nil || record.Owner != owner || cfg.UpdateBootstrap.ReleaseID != release ||
		!reflect.DeepEqual(cfg.UpdateBootstrap.Actor, record.TargetActor) || !reflect.DeepEqual(cfg.UpdateBootstrap.Storage, nativeStorageSnapshot(record))) {
		return updateStateFailure("update_transaction_conflict")
	}
	if err := resolveBootstrapStorage(cfg, paths, record); err != nil {
		return err
	}
	if err := compareNativeStorage(*cfg, record); err != nil {
		return err
	}
	if err := checkBootstrapInput(ctx, root, identity, record, service); err != nil {
		return err
	}
	cfg.UpdateStorage = nativeStorageSnapshot(record)
	cfg.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: tx, Owner: owner, ReleaseID: release, DataProfile: want, ForwardMigration: record.ForwardMigration(), Storage: cloneUpdateStorage(cfg.UpdateStorage), ExpectedPeers: append([]string(nil), record.ExpectedPeers...), Actor: record.TargetActor}
	return nil
}

// Before services start, a forward update may contain both migrated and unmigrated
// databases. Keep ownership, path, readable-storage and dirty-state checks here;
// verifyNativeStartup measures the complete target profile before completion.
func checkBootstrapInput(ctx context.Context, root string, identity desktopupdate.Config, record *desktopupdate.NativeRecord, service bool) error {
	_, _, target, _ := record.EffectiveTarget()
	if record.ForwardMigration() {
		if err := desktopupdate.VerifyForwardInstall(root, identity, record, time.Now().UTC()); err != nil {
			return err
		}
		recipe, err := packagedFormatRecipe()
		if err != nil || recipe.profile() != target {
			return updateStateFailure("update_startup_failed")
		}
		if service {
			// The supervisor already admitted the bound files. A sibling service
			// may now be writing migration history; measure again after readiness.
			return nil
		}
		storage := nativeStorageSnapshot(record)
		_, dirty, err := inspectStorageShapes(ctx, storage, recordedOptionalDatabases(record, storage))
		if err != nil {
			return err
		}
		if dirty {
			return updateStateFailure("data_dirty")
		}
		return nil
	}
	measured, dirty, err := inspectRecordedUpdateFormat(ctx, record)
	if err != nil {
		return err
	}
	if dirty || measured != target {
		return updateStateFailure("update_startup_failed")
	}
	return nil
}

func nativeShellStartup(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return err
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil || record == nil {
		return err
	}
	if !nativeScopeIntersects(cfg, paths, record) {
		return nil
	}
	identity, err := readBootstrapRecordIdentity(ctx, root, paths, record)
	if err != nil {
		return err
	}
	if !nativeIdentityMatches(record, identity, paths) {
		return updateStateFailure("update_transaction_conflict")
	}
	// Shell admission is only for diagnostics/maintenance. Normal up separately
	// requires an activated record and exact effective target.
	return nil
}
func localUpdateSystemVersion(ctx context.Context) (string, error) {
	var raw []byte
	var err error
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		raw, err = exec.CommandContext(bounded, "/usr/bin/sw_vers", "-productVersion").Output()
	} else if runtime.GOOS == "windows" {
		raw, err = exec.CommandContext(bounded, "cmd.exe", "/c", "ver").Output()
	} else {
		return "", updateStateFailure("unsupported_storage")
	}
	if err != nil {
		return "", updateStateFailure("system_unknown")
	}
	version := regexp.MustCompile(`[0-9]+\.[0-9]+(?:\.[0-9]+)?`).FindString(string(raw))
	if strings.Count(version, ".") == 1 {
		version += ".0"
	}
	if version == "" {
		return "", updateStateFailure("system_unknown")
	}
	return version, nil
}
func sourceUpdateState(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, identity desktopupdate.Config) (desktopupdate.LocalState, error) {
	var verifiedRelease string
	if identity.UpdaterProtocol == 2 {
		verifiedRelease = identity.ReleaseID
	}
	state, err := measureDesktopUpdateStateForRelease(ctx, cfg, paths, verifiedRelease, identity.UpdaterProtocol != 2)
	if err != nil {
		return state, err
	}
	state.SystemVersion, err = localUpdateSystemVersion(ctx)
	return state, err
}

// The handoff worker holds the native state lock and pins the signed source manager
// through this read-only measurement. Starting another identity helper here would
// re-enter the installation fence.
func windowsDeltaSourceState(ctx context.Context, root, executable, tx string) (desktopupdate.LocalState, error) {
	empty := desktopupdate.LocalState{}
	r, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return empty, err
	}
	if r == nil || r.Mode != "windows-policy" || r.TransactionID != tx ||
		(r.Phase != "installing" && r.Phase != "repair") || !(desktopupdate.IsWindowsFileSwitch(r.PackagePath) || strings.HasSuffix(r.PackagePath, ".guarded.exe")) ||
		r.SourceActor == nil || r.RepairTarget != nil || r.TargetActor != nil || r.WindowsInstallVerified || len(r.Activation) != 0 ||
		!sameRuntimePath(executable, filepath.Join(r.InstallationRoot, "bin", "local-runtime-manager.exe")) {
		return empty, updateStateFailure("update_transaction_conflict")
	}
	stateFile := filepath.Join(r.RuntimeRoot, "state", stateFileName)
	before, err := readUpdateStateBytes(stateFile)
	if err != nil {
		return empty, err
	}
	var persisted RuntimeState
	if json.Unmarshal(before, &persisted) != nil || persisted.Profile != "desktop" || persisted.OverallStatus != "stopped" ||
		persisted.OwnerToken == "" || digestOwner(persisted.OwnerToken) != r.SourceOwnerDigest ||
		persisted.Config.UpdateBootstrap != nil || persisted.Config.NativeCommittedTx == tx || persisted.Config.MaintenanceMode != "" ||
		!sameRuntimePath(persisted.RuntimeRoot, r.RuntimeRoot) || !sameRuntimePath(persisted.ResourcesRoot, r.InstallationRoot) ||
		!filepath.IsAbs(persisted.RepoRoot) || persisted.Config.UpdateStorage == nil || persisted.Config.UpdateStorage.Version != 2 {
		return empty, updateStateFailure("runtime_owner_mismatch")
	}
	cfg, paths, err := newRuntimeConfigWithOptions(RuntimeConfigOptions{Profile: "desktop", RepoRoot: persisted.RepoRoot,
		ResourcesRoot: r.InstallationRoot, BuildRoot: r.InstallationRoot, RuntimeRoot: r.RuntimeRoot, OwnerToken: persisted.OwnerToken}, true)
	if err != nil {
		return empty, err
	}
	cfg = applyStateConfig(cfg, persisted)
	if err := compareNativeStorage(cfg, r); err != nil {
		return empty, err
	}
	if err := restoreRuntimeStorage(&cfg, &paths, nativeStorageSnapshot(r)); err != nil {
		return empty, err
	}
	measured, err := measureDesktopUpdateStateForRelease(ctx, cfg, paths, r.SourceReleaseID, false)
	if err != nil {
		return empty, err
	}
	after, err := readUpdateStateBytes(stateFile)
	if err != nil || !bytes.Equal(before, after) {
		return empty, updateStateFailure("data_unknown")
	}
	current, err := desktopupdate.ReadNativeRecord(root)
	if err != nil || !reflect.DeepEqual(current, r) {
		return empty, updateStateFailure("update_transaction_conflict")
	}
	return measured, ctx.Err()
}

func readTargetCatalog(ctx context.Context, filename string, artifact desktopupdate.Artifact) ([]byte, map[string]desktopupdate.ComponentDescriptor, error) {
	if artifact.Size > 1024*1024 {
		return nil, nil, updateStateFailure("artifact_size")
	}
	if err := desktopupdate.VerifyArtifact(ctx, filename, artifact); err != nil {
		return nil, nil, err
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		return nil, nil, updateStateFailure("component_update_incompatible")
	}
	digest := sha256.Sum256(raw)
	if int64(len(raw)) != artifact.Size || hex.EncodeToString(digest[:]) != artifact.SHA256 {
		return nil, nil, updateStateFailure("artifact_hash")
	}
	var catalog struct {
		SchemaVersion  int
		Platform, Arch string
		Components     map[string]desktopupdate.ComponentDescriptor
	}
	if json.Unmarshal(raw, &catalog) != nil || catalog.SchemaVersion != 1 || catalog.Platform != runtime.GOOS || catalog.Arch != runtime.GOARCH {
		return nil, nil, updateStateFailure("component_update_incompatible")
	}
	for id, entry := range catalog.Components {
		if !desktopupdate.IsUpdateComponent(id) || entry.ID != id || entry.Platform != catalog.Platform || entry.Arch != catalog.Arch ||
			!componentDigestPattern.MatchString(entry.Revision) || !componentDigestPattern.MatchString(entry.SHA256) ||
			!componentDigestPattern.MatchString(entry.BaseFingerprint) || !componentDigestPattern.MatchString(entry.Tag) ||
			entry.PythonABI == "" || entry.SizeBytes <= 0 || entry.UnpackedBytes <= 0 || len(entry.Packages) == 0 {
			return nil, nil, updateStateFailure("component_update_incompatible")
		}
	}
	return raw, catalog.Components, nil
}

func descriptorIDs(components map[string]desktopupdate.ComponentDescriptor) []string {
	ids := make([]string, 0, len(components))
	for id := range components {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func selectTargetComponents(source, catalog map[string]desktopupdate.ComponentDescriptor) (map[string]desktopupdate.ComponentDescriptor, error) {
	return targetsForWanted(descriptorIDs(source), catalog), nil
}

func targetsForWanted(ids []string, catalog map[string]desktopupdate.ComponentDescriptor) map[string]desktopupdate.ComponentDescriptor {
	targets := map[string]desktopupdate.ComponentDescriptor{}
	for _, id := range ids {
		if d, ok := catalog[id]; ok {
			targets[id] = d
		}
	}
	return targets
}

func equalComponentDescriptors(a, b map[string]desktopupdate.ComponentDescriptor) bool {
	return maps.EqualFunc(a, b, func(a, b desktopupdate.ComponentDescriptor) bool { return reflect.DeepEqual(a, b) })
}

func componentRevisions(components map[string]desktopupdate.ComponentDescriptor) map[string]string {
	revisions := make(map[string]string, len(components))
	for id, component := range components {
		revisions[id] = component.Revision
	}
	return revisions
}
func invokeCoreMaintenance(ctx context.Context, paths RuntimePaths, action, tx string) (*desktopupdate.NativeComponentStage, error) {
	request, _ := json.Marshal(map[string]string{"transactionId": tx})
	command := exec.Command(paths.CoreBin, "--component-maintenance", action)
	command.Env = append(os.Environ(), "LAZYMIND_RUNTIME_ROOT="+paths.RuntimeRoot, "LAZYMIND_RUNTIME_RESOURCES_ROOT="+paths.ResourcesRoot)
	input, err := command.StdinPipe()
	if err != nil {
		return nil, updateStateFailure("component_maintenance_failed")
	}
	var output boundedUpdateOutput
	command.Stdout = &output
	command.Stderr = io.Discard
	if err := command.Start(); err != nil {
		input.Close()
		return nil, updateStateFailure("component_maintenance_failed")
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_, _ = input.Write([]byte{10})
			_ = input.Close()
		case <-done:
		}
	}()
	if _, err := input.Write(append(request, byte(10))); err != nil {
		_ = input.Close()
	}
	waitErr := command.Wait()
	close(done)
	_ = input.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if waitErr != nil {
		return nil, updateStateFailure("component_maintenance_failed")
	}
	var response struct {
		desktopupdate.NativeComponentStage
		Reason string
	}
	if json.Unmarshal(output.Bytes(), &response) != nil {
		return nil, updateStateFailure("component_maintenance_failed")
	}
	if response.Status == "blocked" {
		return nil, updateStateFailure(response.Reason)
	}
	if response.TransactionID != tx || (action == "stage" && response.Status != "prepared") || (action == "activate" && response.Status != "activated") || (action == "defer" && response.Status != "deferred") {
		return nil, updateStateFailure("component_maintenance_failed")
	}
	return &response.NativeComponentStage, nil
}

type boundedUpdateOutput struct{ data []byte }

func (w *boundedUpdateOutput) Write(raw []byte) (int, error) {
	count := len(raw)
	if len(w.data) < 1024*1024 {
		remaining := 1024*1024 - len(w.data)
		if len(raw) > remaining {
			raw = raw[:remaining]
		}
		w.data = append(w.data, raw...)
	}
	return count, nil
}
func (w *boundedUpdateOutput) Bytes() []byte { return w.data }

// The caller has already verified the signed identity, data format and exact target selections.
func activateVerifiedTarget(ctx context.Context, manager *RuntimeManager, cfg RuntimeConfig, paths RuntimePaths, root string, record *desktopupdate.NativeRecord) error {
	effective, _, profile, _ := record.EffectiveTarget()
	components := record.EffectiveComponents()
	if record.Mode == "windows-policy" || len(record.WantedComponents) == 0 && len(components) != 0 {
		release, err := acquireUpLock(paths)
		if err != nil {
			if record.Mode == "windows-policy" && runtimeFailureFact(err) == runtimeFailureFactInstanceConflict {
				return updateStateFailure("update_startup_timeout")
			}
			return updateStateFailure("update_transaction_conflict")
		}
		defer release()
	}
	if record.Mode == "windows-policy" {
		latest, err := desktopupdate.ReadNativeRecord(root)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(record, latest) {
			return updateStateFailure("update_transaction_conflict")
		}
		if record.Phase == "activated" && record.Owner != cfg.OwnerToken {
			if record.TargetActor == nil {
				return updateStateFailure("runtime_owner_mismatch")
			}
			alive, err := desktopupdate.SameProcess(*record.TargetActor)
			if err != nil || alive {
				return updateStateFailure("runtime_owner_mismatch")
			}
		}
	}
	if len(record.WantedComponents) != 0 {
		if _, err := invokeCoreMaintenance(ctx, paths, "defer", record.TransactionID); err != nil {
			return err
		}
		proof, err := desktopupdate.NativeComponentProof(record)
		if err != nil {
			return err
		}
		actor, err := desktopupdate.IdentifyProcess(os.Getppid())
		if err != nil {
			return err
		}
		return nativeCommand(ctx, root, "activated", map[string]any{"transactionId": record.TransactionID, "releaseId": effective, "dataProfile": profile, "componentMode": record.ComponentMode, "components": proof.Components, "pendingComponents": proof.PendingComponents, "unavailableComponents": proof.UnavailableComponents, "owner": cfg.OwnerToken, "actor": actor})
	}
	if len(components) != 0 {
		// A Windows simple install leaves Python archived. Activation runs
		// before Up, so prepare the target interpreter before Core probes it.
		err := prepareBundledPythonRuntime(ctx, paths, nil)
		if err == nil {
			err = manager.relocatePythonVenvs(cfg, paths)
		}
		if err != nil {
			_ = nativeCommand(ctx, root, "repair", map[string]string{"transactionId": record.TransactionID, "reason": "component_target_verification_failed"})
			return updateStateFailure("component_target_verification_failed")
		}
		if _, err := invokeCoreMaintenance(ctx, paths, "activate", record.TransactionID); err != nil {
			_ = nativeCommand(ctx, root, "repair", map[string]string{"transactionId": record.TransactionID, "reason": "component_target_verification_failed"})
			return err
		}
	}
	actor, err := desktopupdate.IdentifyProcess(os.Getppid())
	if err != nil {
		return err
	}
	return nativeCommand(ctx, root, "activated", map[string]any{"transactionId": record.TransactionID, "releaseId": effective, "dataProfile": profile, "componentMode": record.ComponentMode, "components": componentRevisions(components), "owner": cfg.OwnerToken, "actor": actor})
}

func nativeCommand(ctx context.Context, root, action string, value any) error {
	if err := checkActionRecord(ctx); err != nil {
		return err
	}
	raw, _ := json.Marshal(value)
	return nativeCommandError(desktopupdate.NativeUpdateStateCommand(ctx, root, action, raw))
}

func nativeCommandError(output []byte, err error) error {
	if err != nil {
		return err
	}
	var response struct{ Status, Reason string }
	if json.Unmarshal(output, &response) != nil {
		return updateStateFailure("update_record_read")
	}
	if response.Status == "blocked" {
		return updateStateFailure(response.Reason)
	}
	return nil
}
func nativeSummary(record *desktopupdate.NativeRecord, owner string) map[string]any {
	target, version, profile, rag := record.EffectiveTarget()
	view := map[string]any{"runtimeRoot": record.RuntimeRoot, "version": 2, "phase": record.Phase, "transactionId": record.TransactionID, "owner": owner, "sourceVersion": record.SourceVersion, "releaseId": target, "nextVersion": version, "targetReleaseId": target, "targetVersion": version, "dataProfile": profile, "packagePath": record.PackagePath, "sourceHadRAG": record.SourceHadRAG, "componentMode": record.ComponentMode, "expectedPeers": record.ExpectedPeers, "componentsPrepared": record.ComponentStage != nil}
	if len(record.WantedComponents) != 0 {
		var unavailable []string
		known := record.EffectiveComponents()
		for _, id := range record.WantedComponents {
			if _, ok := known[id]; !ok {
				unavailable = append(unavailable, id)
			}
		}
		if len(unavailable) != 0 {
			view["unavailableComponents"] = unavailable
		}
	}
	if components := record.EffectiveComponents(); len(components) != 0 {
		view["targetComponents"] = components
	}
	if rag != nil {
		view["targetRAG"] = rag
		view["targetRAGRevision"] = rag.Revision
	}
	return view
}

func verifyPreparedInstalledManifest(ctx context.Context, root string, identity desktopupdate.Config, path string, artifact *desktopupdate.Artifact, record *desktopupdate.NativeRecord) error {
	if identity.Mode != "windows-policy" {
		if path != "" {
			return updateStateFailure("update_request_invalid")
		}
		return nil
	}
	if artifact == nil || artifact.Size > desktopupdate.MaxInstalledManifestBytes {
		return updateStateFailure("offer_changed")
	}
	if record != nil && (record.InstalledManifestPath != path || record.InstalledManifestSHA256 != artifact.SHA256 || record.InstalledManifestSize != artifact.Size) {
		return updateStateFailure("offer_changed")
	}
	expected := filepath.Join(desktopupdate.DownloadCacheDirectory(root, identity), artifact.SHA256+".json")
	if !filepath.IsAbs(path) || path != expected {
		return updateStateFailure("update_request_invalid")
	}
	if err := desktopupdate.ValidateWindowsPolicyDownloadCache(root, identity); err != nil {
		return err
	}
	return desktopupdate.VerifyArtifact(ctx, path, *artifact)
}

type nativePreparation struct {
	manifestPath, selectedID string
}

// Electron checks the current account before each admission. Only the exact
// selection crosses the process boundary, never a token or a saved preference.
func checkNativeSelection(ctx context.Context, envelope []byte, identity desktopupdate.Config, local desktopupdate.LocalState, root, target, selected string) (desktopupdate.Decision, error) {
	if selected != "" {
		if selected != target || identity.UpdaterProtocol != 2 || identity.Audience != "official" {
			return desktopupdate.Decision{}, updateStateFailure("offer_changed")
		}
		local.DeveloperMode, local.SelectedReleaseID = true, selected
	}
	return desktopupdate.Check(ctx, envelope, identity, local, root, true, time.Now().UTC())
}

func (c *CLI) prepareNativeComponents(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, identity desktopupdate.Config, root, releaseID, packagePath, componentsPath string, options ...nativePreparation) (*desktopupdate.NativeRecord, error) {
	var manifestPath, selected string
	if len(options) != 0 {
		manifestPath, selected = options[0].manifestPath, options[0].selectedID
	}
	if manifestPath != "" && identity.Mode != "windows-policy" {
		return nil, updateStateFailure("update_request_invalid")
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return nil, err
	}
	if record != nil {
		if !nativeIdentityMatches(record, identity, paths) {
			return nil, updateStateFailure("update_transaction_conflict")
		}
		effective, _, _, _ := record.EffectiveTarget()
		if record.Phase == "repair" && record.RepairTarget != nil && identity.ReleaseID == effective {
			if identity.Mode == "windows-policy" {
				return nil, updateStateFailure("native_install_unavailable")
			}
			if len(record.WantedComponents) != 0 {
				return record, nil
			}
			stage, err := invokeCoreMaintenance(ctx, paths, "stage", record.TransactionID)
			if err != nil {
				return nil, err
			}
			if err := nativeCommand(ctx, root, "prepared", map[string]any{"transactionId": record.TransactionID, "stage": stage}); err != nil {
				return nil, err
			}
			return desktopupdate.ReadNativeRecord(root)
		}
		if record.Phase != "pending" || identity.ReleaseID != record.SourceReleaseID || (releaseID != "" && record.TargetReleaseID != releaseID) {
			return nil, updateStateFailure("update_incomplete")
		}
	}
	running, _, err := desktopUpdateRuntime(cfg, paths)
	if err != nil {
		return nil, err
	}
	cfg = running
	if record != nil {
		if releaseID == "" {
			releaseID = record.TargetReleaseID
		}
		if packagePath == "" {
			packagePath = record.PackagePath
		} else if packagePath != record.PackagePath && (desktopupdate.IsFileDeltaDelivery(packagePath) || desktopupdate.IsFileDeltaDelivery(record.PackagePath)) {
			return nil, updateStateFailure("update_transaction_conflict")
		}
		if componentsPath == "" {
			componentsPath = record.ComponentsPath
		}
		if manifestPath == "" {
			manifestPath = record.InstalledManifestPath
		}
	}
	local, err := sourceUpdateState(ctx, cfg, paths, identity)
	if err != nil {
		return nil, err
	}
	if cfg.UpdateStorage == nil || cfg.UpdateStorage.Version != 2 {
		return nil, updateStateFailure("updater_protocol")
	}
	envelope, err := desktopupdate.ReadAcceptedEnvelope(identity, root)
	if err != nil {
		return nil, err
	}
	decision, err := checkNativeSelection(ctx, envelope, identity, local, root, releaseID, selected)
	if err != nil {
		return nil, err
	}
	if (decision.Status != "direct" && decision.Status != "bridge") || decision.Next == nil || decision.Next.ID != releaseID {
		return nil, updateStateFailure("offer_changed")
	}
	target := decision.Next
	if record == nil && target.Package.UnpackedBytes <= 0 {
		return nil, updateStateFailure("native_space_unknown")
	}
	if err := desktopupdate.VerifyDelivery(ctx, root, identity, decision, packagePath); err != nil {
		return nil, err
	}
	if err := verifyPreparedInstalledManifest(ctx, root, identity, manifestPath, target.InstalledManifest, record); err != nil {
		return nil, err
	}
	_, catalog, err := readTargetCatalog(ctx, componentsPath, target.Components)
	if err != nil {
		return nil, err
	}
	if record == nil {
		tx, err := randomHexToken()
		if err != nil {
			return nil, err
		}
		if len(tx) > 32 {
			tx = tx[:32]
		}
		actor, err := desktopupdate.IdentifyProcess(os.Getppid())
		if err != nil {
			return nil, err
		}
		scope, err := runtimeUpdateScope(cfg, paths)
		if err != nil {
			return nil, err
		}
		peers := []string{"core"}
		if buildRuntimeProcessPlan(cfg).includes(scanControlPlaneProcessName) {
			peers = append(peers, "scan")
		}
		record = &desktopupdate.NativeRecord{Version: 2, TransactionID: tx, Phase: "pending", SourceReleaseID: identity.ReleaseID, SourceVersion: identity.Version, TargetReleaseID: target.ID, TargetVersion: target.Version, TrustDomain: identity.TrustDomain, Audience: identity.Audience, Channel: identity.Channel, SigningIdentity: identity.SigningIdentity, Platform: identity.Platform, Arch: identity.Arch, RuntimeRoot: paths.RuntimeRoot, InstallationRoot: paths.ResourcesRoot, Scope: scope, SourceDataProfile: local.DataProfile, TargetDataProfile: decision.Edge.TargetDataProfile, SourceStorage: desktopupdate.NativeStorage{Version: 2, Databases: cloneUpdateStorage(cfg.UpdateStorage).Databases, SegmentStore: cfg.UpdateStorage.SegmentStore, VectorEngine: cfg.ModeProfile.VectorStore.Engine, VectorPath: cfg.ModeProfile.VectorStore.DBPath, LayoutSource: "resolved-runtime", OptionalAbsent: []string{}}, ComponentMode: "absent", ExpectedPeers: peers, PackagePath: packagePath, PackageSHA256: target.Package.SHA256, PackageSize: target.Package.Size, PackageUnpackedBytes: target.Package.UnpackedBytes, ComponentsPath: componentsPath, ComponentsSHA256: target.Components.SHA256, ComponentsSize: target.Components.Size, PolicyDigest: decision.PolicyDigest, PolicySequence: decision.PolicySequence, SourceOwnerDigest: digestOwner(cfg.OwnerToken), SourceActor: &actor}
		if identity.Mode == "windows-policy" {
			record.Mode = identity.Mode
			record.InstalledManifestPath = manifestPath
			record.InstalledManifestSHA256 = target.InstalledManifest.SHA256
			record.InstalledManifestSize = target.InstalledManifest.Size
		}
		selectComponents := func(candidate *desktopupdate.NativeRecord) error {
			wanted, source := sourceComponentSelection(paths, identity)
			if len(wanted) == 0 {
				return nil
			}
			candidate.WantedComponents = wanted
			candidate.SourceHadRAG = slices.Contains(wanted, "rag")
			if candidate.SourceHadRAG {
				candidate.ComponentMode = "sync-target"
			}
			if cfg.Algorithm.RAGDisabled {
				for _, family := range []string{"scan", "scan-state"} {
					if _, e := os.Lstat(candidate.SourceStorage.Databases[family]); os.IsNotExist(e) {
						candidate.SourceStorage.OptionalAbsent = append(candidate.SourceStorage.OptionalAbsent, family)
					} else if e != nil {
						return updateStateFailure("data_unknown")
					}
				}
			}
			candidate.ComponentUpdates = make(map[string]desktopupdate.NativeComponentUpdate, len(wanted))
			for _, id := range wanted {
				candidate.ComponentUpdates[id] = desktopupdate.NativeComponentUpdate{Source: source[id], Target: catalog[id]}
			}
			return nil
		}
		if err := nativeCommandError(desktopupdate.CreateNativeRecord(ctx, root, record, selectComponents)); err != nil {
			return nil, err
		}
	} else {
		wanted := record.WantedComponents
		if len(wanted) == 0 {
			wanted = descriptorIDs(record.SourceComponents())
		}
		targetComponents := targetsForWanted(wanted, catalog)
		if record.SourceDataProfile != local.DataProfile || decision.Edge == nil || decision.Edge.TargetDataProfile != record.TargetDataProfile || record.PackageSHA256 != target.Package.SHA256 || record.ComponentsSHA256 != target.Components.SHA256 ||
			!equalComponentDescriptors(record.EffectiveComponents(), targetComponents) {
			return nil, updateStateFailure("offer_changed")
		}
	}
	if len(record.WantedComponents) != 0 || len(record.EffectiveComponents()) == 0 {
		return desktopupdate.ReadNativeRecord(root)
	}
	stage, err := invokeCoreMaintenance(ctx, paths, "stage", record.TransactionID)
	if err != nil {
		return nil, err
	}
	if err := nativeCommand(ctx, root, "prepared", map[string]any{"transactionId": record.TransactionID, "stage": stage}); err != nil {
		return nil, err
	}
	return desktopupdate.ReadNativeRecord(root)
}
func digestOwner(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return hex.EncodeToString(sum[:])
}

// The source still owns a failed stop. Windows cannot execute the installed
// identity helper until the installation is verified, so bind the live parent.
func handleSourceFailure(ctx context.Context, opts RuntimeConfigOptions, tx string, cancelFailedStop bool) (bool, error) {
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return true, err
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return true, err
	}
	if cancelFailedStop {
		if !record.AwaitingHandoff() {
			return true, updateStateFailure("update_transaction_conflict")
		}
	} else if record == nil || record.Mode != "windows-policy" || (record.Phase != "installing" && record.Phase != "repair") {
		return false, nil
	}
	resources := firstNonEmpty(opts.ResourcesRoot, os.Getenv(runtimeResourcesRootEnvVar))
	runtimeRoot := firstNonEmpty(opts.RuntimeRoot, os.Getenv(runtimeRootEnvVar))
	owner := strings.TrimSpace(firstNonEmpty(opts.OwnerToken, os.Getenv(runtimeOwnerTokenEnvVar)))
	if tx != record.TransactionID || !sameRuntimePath(resources, record.InstallationRoot) ||
		((cancelFailedStop || runtimeRoot != "") && !sameRuntimePath(runtimeRoot, record.RuntimeRoot)) ||
		owner == "" || digestOwner(owner) != record.SourceOwnerDigest || record.SourceActor == nil {
		return true, updateStateFailure("update_transaction_conflict")
	}
	actor, err := desktopupdate.IdentifyProcess(os.Getppid())
	if err != nil || actor != *record.SourceActor {
		return true, updateStateFailure("update_transaction_conflict")
	}
	if cancelFailedStop {
		return true, desktopupdate.CancelFailedStop(ctx, root, record)
	}
	return true, desktopupdate.MarkWindowsPolicyHandoffSourceRejected(ctx, root, tx, actor, "update_incomplete")
}

func (c *CLI) updateBootstrapCommand(ctx context.Context, manager *RuntimeManager, args []string) error {
	flags := flag.NewFlagSet("update-bootstrap", flag.ContinueOnError)
	flags.SetOutput(c.errOut)
	options := addRuntimeFlags(flags)
	action := flags.String("action", "inspect", "")
	tx := flags.String("transaction-id", "", "")
	releaseID := flags.String("release-id", "", "")
	selectedID := flags.String("selected-release-id", "", "")
	packagePath := flags.String("package", "", "")
	componentsPath := flags.String("components", "", "")
	manifestPath := flags.String("installed-manifest", "", "")
	epoch := flags.Uint64("epoch", 0, "")
	controlStdin := flags.Bool("control-stdin", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	emit := func(value any) error { return json.NewEncoder(c.out).Encode(value) }
	blocked := func(err error) error {
		var exit *bootstrapServiceExit
		if errors.As(err, &exit) {
			if exit.IdentityFailed {
				return emit(map[string]any{"status": "blocked", "reason": bootstrapServiceIdentityFailed, "service": exit.Service})
			}
			if exit.StartFailed {
				return emit(map[string]any{"status": "blocked", "reason": "update_service_start_failed", "service": exit.Service})
			}
			return emit(map[string]any{"status": "blocked", "reason": "update_service_exited", "service": exit.Service, "exitCode": exit.ExitCode})
		}
		return emit(map[string]string{"status": "blocked", "reason": desktopupdate.ErrorCode(err)})
	}
	var manifestSupplied bool
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "installed-manifest" {
			manifestSupplied = true
		}
	})
	if len(flags.Args()) != 0 || manifestSupplied && (*action != "prepare-components" || *manifestPath == "") {
		return blocked(updateStateFailure("update_request_invalid"))
	}
	if *controlStdin {
		controlled, cancel := context.WithCancel(ctx)
		defer cancel()
		ctx = controlled
		go func() { var one [1]byte; _, _ = os.Stdin.Read(one[:]); cancel() }()
	}
	switch *action {
	case "inspect", "inspect-store", "activate", "up", "verify", "complete":
		var release func()
		ctx, release = withBootstrapActionProof(ctx)
		defer release()
	}
	opts := options()
	if (*action == "repair" || *action == "cancel-failed-stop") && opts.Profile == "desktop" {
		if handled, err := handleSourceFailure(ctx, opts, *tx, *action == "cancel-failed-stop"); handled {
			if err != nil {
				return blocked(err)
			}
			if *action == "cancel-failed-stop" {
				return emit(map[string]string{"status": "cancelled"})
			}
			return emit(map[string]string{"status": "repair"})
		}
	}
	opts, err := nativeRuntimeOptions(ctx, opts)
	if err != nil {
		return blocked(err)
	}
	cfg, paths, err := newRuntimeConfigWithOptions(opts, true)
	if err != nil {
		return blocked(updateStateFailure("data_unknown"))
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return blocked(err)
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return blocked(err)
	}
	if err := checkActionRecord(ctx); err != nil {
		return blocked(err)
	}
	if *action == "cleanup-committed" && runtime.GOOS == "darwin" && desktopupdate.UnsignedTestBuild {
		// Only a durable post-release receipt authorizes deferred cleanup. The
		// remover rechecks the absence of a live intent under the native lock.
		state, err := readRuntimeState(paths.StateFile)
		if err != nil || record != nil || cfg.Profile != "desktop" || state.Profile != cfg.Profile ||
			cfg.OwnerToken == "" || state.OwnerToken != cfg.OwnerToken || state.Config.UpdateBootstrap != nil ||
			len(*tx) != 32 || !componentDigestPattern.MatchString(*tx+*tx) ||
			state.Config.NativeCommittedTx != *tx || state.Config.NativeCommittedReleaseID == "" ||
			!sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot) || !sameRuntimePath(state.ResourcesRoot, paths.ResourcesRoot) {
			return blocked(updateStateFailure("update_transaction_conflict"))
		}
		desktopupdate.ReleaseCompletedUnsignedInstall(ctx, root, *tx)
		return emit(map[string]string{"status": "accepted", "transactionId": *tx})
	}
	if *action == "inspect" || *action == "inspect-store" {
		if record == nil {
			if err := recoverCommittedBootstrap(ctx, manager, &cfg, &paths); err != nil {
				return blocked(err)
			}
			view := map[string]any{"status": "allowed", "runtimeRoot": paths.RuntimeRoot}
			if runtime.GOOS == "windows" && *action == "inspect" {
				// Informational only. An unreadable old notification cannot prevent startup.
				if stop, e := desktopupdate.ReadWindowsDeltaStop(root); e == nil && stop != nil {
					view["stoppedUpdate"] = stop
				}
			}
			return emit(view)
		}
		if !nativeScopeIntersects(cfg, paths, record) {
			return emit(map[string]any{"status": "allowed"})
		}
		identity, err := readBootstrapRecordIdentity(ctx, root, paths, record)
		if err != nil {
			return blocked(err)
		}
		if !nativeIdentityMatches(record, identity, paths) {
			return blocked(updateStateFailure("update_transaction_conflict"))
		}
		view := nativeSummary(record, cfg.OwnerToken)
		effective, _, _, _ := record.EffectiveTarget()
		status := "repair"
		if record.Phase == "pending" && identity.ReleaseID == record.SourceReleaseID {
			status = "allowed"
		} else if record.Phase != "repair" && identity.ReleaseID == effective {
			status = "maintenance_required"
		}
		view["status"] = status
		view["currentReleaseId"] = identity.ReleaseID
		return emit(view)
	}
	identity, err := readBootstrapRecordIdentity(ctx, root, paths, record)
	if err != nil {
		return blocked(err)
	}
	if *action == "prepare-components" {
		if record != nil && *tx != "" && *tx != record.TransactionID {
			return blocked(updateStateFailure("update_transaction_conflict"))
		}
		prepared, err := c.prepareNativeComponents(ctx, cfg, paths, identity, root, *releaseID, *packagePath, *componentsPath, nativePreparation{*manifestPath, *selectedID})
		if err != nil {
			return blocked(err)
		}
		view := nativeSummary(prepared, cfg.OwnerToken)
		view["status"] = "prepared"
		return emit(view)
	}
	if record == nil || *tx == "" || record.TransactionID != *tx || !nativeIdentityMatches(record, identity, paths) {
		return blocked(updateStateFailure("update_transaction_conflict"))
	}
	effective, version, _, _ := record.EffectiveTarget()
	switch *action {
	case "verify-components", "installing":
		if record.Phase != "pending" || identity.ReleaseID != record.SourceReleaseID {
			return blocked(updateStateFailure("update_incomplete"))
		}
		local, err := sourceUpdateState(ctx, cfg, paths, identity)
		if err != nil {
			return blocked(err)
		}
		if local.Dirty || local.DataProfile != record.SourceDataProfile {
			return blocked(updateStateFailure("offer_changed"))
		}
		envelope, err := desktopupdate.ReadAcceptedEnvelope(identity, root)
		if err != nil {
			return blocked(err)
		}
		decision, err := checkNativeSelection(ctx, envelope, identity, local, root, record.TargetReleaseID, *selectedID)
		if err != nil {
			return blocked(err)
		}
		if decision.Edge == nil || decision.Edge.TargetDataProfile != record.TargetDataProfile || decision.Next == nil || decision.Next.ID != record.TargetReleaseID || decision.Next.Package.SHA256 != record.PackageSHA256 || decision.Next.Components.SHA256 != record.ComponentsSHA256 {
			return blocked(updateStateFailure("offer_changed"))
		}
		if err := desktopupdate.VerifyDelivery(ctx, root, identity, decision, record.PackagePath); err != nil {
			return blocked(err)
		}
		if err := verifyPreparedInstalledManifest(ctx, root, identity, record.InstalledManifestPath, decision.Next.InstalledManifest, record); err != nil {
			return blocked(err)
		}
		_, catalog, err := readTargetCatalog(ctx, record.ComponentsPath, decision.Next.Components)
		if err != nil {
			return blocked(err)
		}
		wanted := record.WantedComponents
		if len(wanted) == 0 {
			wanted = descriptorIDs(record.SourceComponents())
		}
		components := targetsForWanted(wanted, catalog)
		if !equalComponentDescriptors(components, record.EffectiveComponents()) {
			return blocked(updateStateFailure("offer_changed"))
		}
		if *action == "installing" {
			if *epoch == 0 {
				return blocked(updateStateFailure("update_request_invalid"))
			}
			running, _, err := desktopUpdateRuntime(cfg, paths)
			if err != nil {
				return blocked(err)
			}
			paused, err := controlDesktopUpdate(ctx, running, "pause", *epoch)
			if err != nil {
				return blocked(err)
			}
			if paused.Active != 0 || !paused.Paused {
				return blocked(updateStateFailure("tasks_active"))
			}
			boot, err := currentUpdateBootID(ctx)
			if err != nil {
				return blocked(err)
			}
			if err := nativeCommand(ctx, root, "installing", map[string]any{"transactionId": *tx, "dataProfile": local.DataProfile, "componentMode": record.ComponentMode, "sourcePaused": true, "sourceActive": 0, "bootId": boot}); err != nil {
				return blocked(err)
			}
		}
		return emit(map[string]any{"status": map[bool]string{true: "installing", false: "compatible"}[*action == "installing"], "dataProfile": local.DataProfile})
	case "activate":
		if runtime.GOOS == "windows" && record.Mode == "windows-policy" && record.Phase == "activated" {
			if identity.ReleaseID != effective || identity.Version != version {
				return blocked(updateStateFailure("update_incomplete"))
			}
			if record.Owner == cfg.OwnerToken {
				actor, err := desktopupdate.IdentifyProcess(os.Getppid())
				if err != nil || record.TargetActor == nil || *record.TargetActor != actor {
					return blocked(updateStateFailure("runtime_owner_mismatch"))
				}
				return emit(map[string]any{"status": "activated", "transactionId": *tx, "owner": cfg.OwnerToken})
			}
			// The durable activation can exist before the old Up publishes its
			// runtime state. Its target actor, not a lock PID, authorizes recovery.
			previous := &RuntimeUpdateBootstrap{TransactionID: *tx, Owner: record.Owner, ReleaseID: effective, Actor: record.TargetActor}
			if err := stopWindowsBootstrap(ctx, manager, cfg, paths, previous); err != nil {
				return blocked(err)
			}
		} else if err := stopPreviousBootstrap(ctx, manager, cfg, paths, record.TransactionID); err != nil {
			return blocked(err)
		}
		if identity.ReleaseID != effective || identity.Version != version || record.Phase == "pending" {
			return blocked(updateStateFailure("update_incomplete"))
		}
		if err := resolveBootstrapStorage(&cfg, &paths, record); err != nil {
			return blocked(err)
		}
		if err := compareNativeStorage(cfg, record); err != nil {
			return blocked(err)
		}
		if err := checkBootstrapInput(ctx, root, identity, record, false); err != nil {
			return blocked(err)
		}
		artifact := desktopupdate.Artifact{SHA256: record.ComponentsSHA256, Size: record.ComponentsSize}
		filename := record.ComponentsPath
		if record.RepairTarget != nil {
			artifact.SHA256 = record.RepairTarget.ComponentsSHA256
			artifact.Size = record.RepairTarget.ComponentsSize
			filename = record.RepairTarget.ComponentsPath
		}
		// The final installed bundle must contain the exact artifact already bound.
		if err := desktopupdate.VerifyArtifact(ctx, filepath.Join(paths.ResourcesRoot, "config", "python-components.json"), artifact); err != nil {
			return blocked(err)
		}
		_, catalog, err := readTargetCatalog(ctx, filename, artifact)
		if err != nil {
			return blocked(err)
		}
		wanted := record.WantedComponents
		if wanted == nil {
			wanted = descriptorIDs(record.SourceComponents())
		}
		components := targetsForWanted(wanted, catalog)
		if !equalComponentDescriptors(components, record.EffectiveComponents()) {
			return blocked(updateStateFailure("component_update_incompatible"))
		}
		if err := activateVerifiedTarget(ctx, manager, cfg, paths, root, record); err != nil {
			return blocked(err)
		}
		return emit(map[string]any{"status": "activated", "transactionId": *tx, "owner": cfg.OwnerToken})
	case "up":
		if record.Phase != "activated" || identity.ReleaseID != effective {
			return blocked(updateStateFailure("update_incomplete"))
		}
		if runtime.GOOS != "windows" {
			if err := stopPreviousBootstrap(ctx, manager, cfg, paths, *tx); err != nil {
				return blocked(err)
			}
		}
		if err := bindNativeStartup(ctx, &cfg, &paths, *tx, cfg.OwnerToken); err != nil {
			return blocked(err)
		}
		if err := c.startSealedRuntime(ctx, cfg, paths, *tx); err != nil {
			return blocked(err)
		}
		if err := checkActionRecord(ctx); err != nil {
			return blocked(err)
		}
		return emit(map[string]any{"status": "ready", "transactionId": *tx, "owner": cfg.OwnerToken, "bootstrap": true})
	case "verify":
		proof, err := verifyNativeStartup(ctx, root, cfg, paths, record)
		if err != nil {
			return blocked(err)
		}
		return emit(proof)
	case "complete":
		proof, err := verifyNativeStartup(ctx, root, cfg, paths, record)
		if err != nil {
			return blocked(err)
		}
		// This terminal ACK receipt lives in the existing runtime state, not a second
		// install journal. An active intent always takes precedence over it.
		state, err := readRuntimeState(paths.StateFile)
		if err != nil {
			return blocked(err)
		}
		state.Config.NativeCommittedTx = *tx
		state.Config.NativeCommittedReleaseID = identity.ReleaseID
		storage := nativeStorageSnapshot(record)
		state.Config.UpdateStorage = cloneUpdateStorage(storage)
		state.Config.ModeProfile.VectorStore.Engine = storage.VectorEngine
		state.Config.ModeProfile.VectorStore.DBPath = storage.VectorPath
		state.Config.AuthService.DatabaseURL = "sqlite:///" + filepath.ToSlash(storage.Databases["auth"])
		if err := writeRuntimeState(paths.StateFile, state); err != nil {
			return blocked(err)
		}
		// The native ACK accepts the verified facts, not public response metadata.
		delete(proof, "status")
		delete(proof, "version")
		if err := nativeCommand(ctx, root, "complete", proof); err != nil {
			return blocked(err)
		}
		if err := releaseNativePeers(ctx, applyStateConfig(cfg, state), *tx, cfg.OwnerToken); err != nil {
			return blocked(err)
		}
		released := map[string]bool{}
		for _, peer := range record.ExpectedPeers {
			released[peer] = true
		}
		state.Config.UpdateBootstrap = nil
		if err := writeRuntimeState(paths.StateFile, state); err != nil {
			return blocked(err)
		}
		result := map[string]any{"status": "completed", "transactionId": *tx, "owner": cfg.OwnerToken, "peersReleased": released}
		if desktopupdate.UnsignedTestBuild && identity.Mode == "unsigned-test" && strings.HasSuffix(record.PackagePath, ".mac.zip") {
			result["cleanupPending"] = true
		} else {
			desktopupdate.ReleaseCompletedUnsignedInstall(ctx, root, *tx)
		}
		return emit(result)
	case "cancel":
		if identity.ReleaseID != record.SourceReleaseID {
			return blocked(updateStateFailure("update_incomplete"))
		}
		if err := nativeCommand(ctx, root, "cancel", map[string]string{"transactionId": *tx}); err != nil {
			return blocked(err)
		}
		return emit(map[string]string{"status": "cancelled"})
	case "repair":
		if err := nativeCommand(ctx, root, "repair", map[string]string{"transactionId": *tx, "reason": "update_incomplete"}); err != nil {
			return blocked(err)
		}
		return emit(map[string]string{"status": "repair"})
	case "repair-adopt-current":
		adopted, err := adoptNativeRepair(ctx, cfg, paths, identity, record, root)
		if err != nil {
			return blocked(err)
		}
		view := nativeSummary(adopted, cfg.OwnerToken)
		view["status"] = "adopted"
		view["originalSourceReleaseId"] = record.SourceReleaseID
		view["originalTargetReleaseId"] = record.TargetReleaseID
		return emit(view)
	default:
		return blocked(updateStateFailure("update_request_invalid"))
	}
}

type nativePeerProof struct {
	TransactionID string `json:"transactionId"`
	Owner         string `json:"owner"`
	Ready         bool   `json:"ready"`
	Sealed        bool   `json:"sealed"`
}

func bootstrapPeerRequest(ctx context.Context, cfg RuntimeConfig, name, action, tx, owner string) (nativePeerProof, error) {
	port := cfg.LocalProxy.CoreHostPort
	if name == "scan" {
		port = cfg.LocalProxy.ScanHostPort
	}
	raw, _ := json.Marshal(map[string]any{"action": action, "transactionId": tx, "owner": owner})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(port)+"/internal/desktop-update", bytes.NewReader(raw))
	if err != nil {
		return nativePeerProof{}, err
	}
	request.Header.Set("X-LazyMind-Internal-Token", internalServiceToken())
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return nativePeerProof{}, updateStateFailure("update_startup_failed")
	}
	defer response.Body.Close()
	var wire struct {
		Active    int64
		Bootstrap struct {
			TransactionID, Owner string
			Sealed               bool
		}
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&wire) != nil {
		return nativePeerProof{}, updateStateFailure("update_startup_failed")
	}
	if action == "bootstrap-complete" {
		if wire.Bootstrap.Sealed {
			return nativePeerProof{}, updateStateFailure("update_release_failed")
		}
		return nativePeerProof{TransactionID: tx, Owner: owner, Ready: true, Sealed: false}, nil
	}
	proof := nativePeerProof{TransactionID: wire.Bootstrap.TransactionID, Owner: wire.Bootstrap.Owner, Ready: wire.Active == 0, Sealed: wire.Bootstrap.Sealed}
	if proof.TransactionID != tx || proof.Owner != owner || !proof.Ready || !proof.Sealed {
		return proof, updateStateFailure("update_startup_failed")
	}
	return proof, nil
}
func verifyNativeStartup(ctx context.Context, root string, cfg RuntimeConfig, paths RuntimePaths, record *desktopupdate.NativeRecord) (map[string]any, error) {
	identity, err := readBootstrapRecordIdentity(ctx, root, paths, record)
	if err != nil {
		return nil, err
	}
	target, version, want, _ := record.EffectiveTarget()
	if record.Phase != "activated" || identity.ReleaseID != target || identity.Version != version || !nativeIdentityMatches(record, identity, paths) {
		return nil, updateStateFailure("update_startup_failed")
	}
	state, err := readRuntimeState(paths.StateFile)
	if err != nil || state.OverallStatus != "ready" || state.OwnerToken != cfg.OwnerToken || state.Config.UpdateBootstrap == nil || state.Config.UpdateBootstrap.TransactionID != record.TransactionID {
		return nil, updateStateFailure("update_startup_failed")
	}
	running := applyStateConfig(cfg, state)
	if err := compareNativeStorage(running, record); err != nil {
		return nil, err
	}
	profile, dirty, err := inspectRecordedUpdateFormat(ctx, record)
	if err != nil {
		return nil, err
	}
	if dirty || profile != want {
		return nil, updateStateFailure("update_startup_failed")
	}
	proof, err := desktopupdate.NativeComponentProof(record)
	if err != nil {
		return nil, err
	}
	components := proof.Components
	if len(record.WantedComponents) == 0 && len(record.EffectiveComponents()) != 0 {
		components, err = measureInstalledComponents(ctx, paths, running.Algorithm.RAGDisabled, identity.ReleaseID)
	} else if len(record.WantedComponents) != 0 {
		var catalog *pythonComponentCatalog
		catalog, err = loadPythonComponentCatalog(paths)
		components = map[string]string{}
		if err == nil && catalog != nil {
			for id, d := range catalog.Components {
				if (id != "rag" || !running.Algorithm.RAGDisabled) && installedPythonComponentPath(paths, d) != "" {
					components[id] = d.Revision
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if !maps.Equal(components, proof.Components) {
		return nil, updateStateFailure("component_state_unknown")
	}
	expected := []string{"core"}
	if buildRuntimeProcessPlan(running).includes(scanControlPlaneProcessName) {
		expected = append(expected, "scan")
	}
	if !reflect.DeepEqual(expected, record.ExpectedPeers) {
		return nil, updateStateFailure("update_startup_failed")
	}
	peers := map[string]nativePeerProof{}
	for _, name := range expected {
		proof, err := bootstrapPeerRequest(ctx, running, name, "status", record.TransactionID, cfg.OwnerToken)
		if err != nil {
			return nil, err
		}
		peers[name] = proof
	}
	if err := checkActionRecord(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"status": "ready", "transactionId": record.TransactionID, "owner": cfg.OwnerToken, "releaseId": target, "version": version, "dataProfile": profile, "dirty": false, "components": components, "pendingComponents": proof.PendingComponents, "unavailableComponents": proof.UnavailableComponents, "peers": peers}, nil
}
func releaseNativePeers(ctx context.Context, cfg RuntimeConfig, tx, owner string) error {
	expected := []string{"core"}
	if cfg.UpdateBootstrap != nil {
		expected = cfg.UpdateBootstrap.ExpectedPeers
	}
	for _, name := range expected {
		if _, err := bootstrapPeerRequest(ctx, cfg, name, "bootstrap-complete", tx, owner); err != nil {
			return err
		}
	}
	return nil
}
func currentUpdateBootID(ctx context.Context) (string, error) {
	timeout := 5 * time.Second
	if runtime.GOOS == "windows" {
		// A cold PowerShell/CIM provider can take longer to start during an update.
		timeout = 30 * time.Second
	}
	bounded, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var command *exec.Cmd
	if runtime.GOOS == "darwin" {
		command = exec.CommandContext(bounded, "/usr/sbin/sysctl", "-n", "kern.bootsessionuuid")
	} else if runtime.GOOS == "windows" {
		command = exec.CommandContext(bounded, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "(Get-CimInstance Win32_OperatingSystem -Property LastBootUpTime -ErrorAction Stop).LastBootUpTime.ToFileTimeUtc()")
	} else {
		return "", updateStateFailure("unsupported_storage")
	}
	raw, err := command.Output()
	if err != nil || len(raw) > 4096 {
		return "", updateStateFailure("handoff_state_unknown")
	}
	raw = bytes.TrimSpace(raw)
	if runtime.GOOS == "darwin" {
		return desktopupdate.DarwinBootSession(string(raw))
	}
	// Windows receipts already contain the digest of the decimal UTC FILETIME.
	stamp, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil || stamp == 0 || strconv.FormatUint(stamp, 10) != string(raw) {
		return "", updateStateFailure("handoff_state_unknown")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
func adoptNativeRepair(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, identity desktopupdate.Config, record *desktopupdate.NativeRecord, root string) (*desktopupdate.NativeRecord, error) {
	if (record.Phase != "repair" && record.Phase != "installing") || !nativeIdentityMatches(record, identity, paths) {
		return nil, updateStateFailure("repair_target_not_accepted")
	}
	for _, previous := range []*desktopupdate.ProcessIdentity{record.SourceActor, record.HandoffActor} {
		if previous == nil {
			continue
		}
		alive, err := desktopupdate.SameProcess(*previous)
		if err != nil || alive {
			return nil, updateStateFailure("handoff_state_unknown")
		}
	}
	// Compare an OS-provided session under the native record lock only after
	// validating the scope, signed repair permission and installed target.
	var boot string
	if record.SourceActor == nil || record.HandoffActor == nil {
		var err error
		boot, err = currentUpdateBootID(ctx)
		if err != nil {
			return nil, updateStateFailure("handoff_restart_required")
		}
	}
	if err := compareNativeStorage(cfg, record); err != nil {
		return nil, err
	}
	profile, dirty, err := inspectRecordedUpdateFormat(ctx, record)
	if err != nil {
		return nil, err
	}
	if dirty || profile != record.SourceDataProfile {
		return nil, updateStateFailure("repair_target_not_accepted")
	}
	metadata := record.SourceComponents()
	system, err := localUpdateSystemVersion(ctx)
	if err != nil {
		return nil, err
	}
	// Explicit adoption refreshes only the signed policy; it never installs an app.
	local := desktopupdate.LocalState{SystemVersion: system, DataProfile: profile, Components: map[string]string{}}
	if _, err := desktopupdate.Discover(ctx, identity, local, root, nil, time.Now().UTC()); err != nil {
		return nil, err
	}
	envelope, err := desktopupdate.ReadAcceptedEnvelope(identity, root)
	if err != nil {
		return nil, err
	}
	request, _ := json.Marshal(map[string]any{"sourceReleaseId": record.SourceReleaseID, "failedTargetReleaseId": record.TargetReleaseID, "currentReleaseId": identity.ReleaseID, "dataProfile": profile})
	accepted, err := desktopupdate.CheckRepairAcceptance(ctx, envelope, identity, request, root, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if accepted.Status != "accepted" || accepted.Next == nil {
		return nil, updateStateFailure("repair_target_not_accepted")
	}
	target := accepted.Next
	filename := filepath.Join(paths.ResourcesRoot, "config", "python-components.json")
	_, catalog, err := readTargetCatalog(ctx, filename, target.Components)
	if err != nil {
		return nil, err
	}
	targetComponents, err := selectTargetComponents(metadata, catalog)
	if err != nil {
		return nil, err
	}
	if len(record.WantedComponents) != 0 {
		targetComponents = targetsForWanted(record.WantedComponents, catalog)
	}
	repair := &desktopupdate.NativeRepairTarget{ReleaseID: target.ID, Version: target.Version, PackageSHA256: target.Package.SHA256, ComponentsSHA256: target.Components.SHA256, ComponentsSize: target.Components.Size, ComponentsPath: filename, DataProfile: profile}
	if len(record.ComponentUpdates) != 0 {
		repair.TargetComponents = targetComponents
	} else if rag, ok := targetComponents["rag"]; ok {
		repair.TargetComponent = &rag
	}
	if err := nativeCommand(ctx, root, "adopt-repair", map[string]any{"transactionId": record.TransactionID, "sourceReleaseId": record.SourceReleaseID, "failedTargetReleaseId": record.TargetReleaseID, "acceptanceDigest": accepted.PolicyDigest, "handoffTerminated": boot == "", "bootId": boot, "repairTarget": repair}); err != nil {
		return nil, err
	}
	return desktopupdate.ReadNativeRecord(root)
}

// Only an already-verified bootstrap from this transaction may be cleaned up
// after its owner died. Ordinary running instances retain their existing guard.
func stopPreviousBootstrap(ctx context.Context, manager *RuntimeManager, cfg RuntimeConfig, paths RuntimePaths, tx string) error {
	state, err := readRuntimeState(paths.StateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	old := state.Config.UpdateBootstrap
	if old == nil || old.TransactionID != tx || state.OwnerToken == cfg.OwnerToken ||
		(runtime.GOOS != "windows" && state.OverallStatus == "stopped") {
		return nil
	}
	if !sameRuntimePath(state.ResourcesRoot, paths.ResourcesRoot) || !sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot) {
		return updateStateFailure("runtime_owner_mismatch")
	}
	if runtime.GOOS == "windows" {
		if old.Owner != state.OwnerToken {
			return updateStateFailure("runtime_owner_mismatch")
		}
		return stopWindowsBootstrap(ctx, manager, cfg, paths, old)
	}
	if old.Actor == nil {
		return updateStateFailure("runtime_owner_mismatch")
	}
	alive, err := desktopupdate.SameProcess(*old.Actor)
	if err != nil || alive {
		return updateStateFailure("runtime_owner_mismatch")
	}
	owned := applyStateConfig(cfg, state)
	owned.OwnerToken = state.OwnerToken
	return manager.Down(ctx, owned, paths)
}

func stopWindowsBootstrap(ctx context.Context, manager *RuntimeManager, cfg RuntimeConfig, paths RuntimePaths, previous *RuntimeUpdateBootstrap) error {
	if previous.Actor == nil || previous.Owner == "" {
		return updateStateFailure("runtime_owner_mismatch")
	}
	alive, err := desktopupdate.SameProcess(*previous.Actor)
	if err != nil || alive {
		return updateStateFailure("runtime_owner_mismatch")
	}
	state, err := waitForBootstrapStartup(ctx, paths, previous, manager.out)
	if err != nil || state == nil {
		return err
	}
	if state.OverallStatus != "stopped" {
		owned := applyStateConfig(cfg, *state)
		owned.OwnerToken = state.OwnerToken
		if err := manager.Down(ctx, owned, paths); err != nil {
			return err
		}
	}
	return waitForBootstrapUpLock(ctx, paths)
}

func runtimeMatchesBootstrap(state RuntimeState, paths RuntimePaths, expected *RuntimeUpdateBootstrap) bool {
	actual := state.Config.UpdateBootstrap
	return expected != nil && expected.Actor != nil && actual != nil && actual.Actor != nil && *actual.Actor == *expected.Actor &&
		actual.TransactionID == expected.TransactionID && actual.Owner == expected.Owner && state.OwnerToken == expected.Owner &&
		actual.ReleaseID == expected.ReleaseID && sameRuntimePath(state.ResourcesRoot, paths.ResourcesRoot) && sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot)
}

func waitForBootstrapStartup(ctx context.Context, paths RuntimePaths, expected *RuntimeUpdateBootstrap, diagnostics io.Writer) (*RuntimeState, error) {
	if expected == nil || expected.Owner == "" || expected.Actor == nil {
		return nil, updateStateFailure("runtime_owner_mismatch")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	reported := false
	for {
		state, err := readRuntimeState(paths.StateFile)
		// Replacing the state file can temporarily block a Windows reader.
		// Wait for a readable snapshot before deciding whether to start a worker.
		if !winfile.IsSharingViolation(err) {
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			actual := state.Config.UpdateBootstrap
			matches := actual != nil && actual.TransactionID == expected.TransactionID && state.OwnerToken == expected.Owner
			if matches {
				if !runtimeMatchesBootstrap(state, paths, expected) {
					return nil, updateStateFailure("runtime_owner_mismatch")
				}
				// Ready monitors retain the lock until stopped. A stopped or failed
				// snapshot can still precede the next worker's starting write.
				if state.OverallStatus == "ready" {
					return &state, nil
				}
			}
			live, err := bootstrapWorkerAlive(paths)
			if err != nil {
				return nil, err
			}
			if !live {
				if matches {
					return &state, nil
				}
				return nil, nil
			}
		}
		if !reported {
			_, _ = io.WriteString(diagnostics, "waiting for the existing bootstrap startup to finish\n")
			reported = true
		}
		select {
		case <-ctx.Done():
			return nil, updateStateFailure("update_startup_timeout")
		case <-ticker.C:
		}
	}
}

func bootstrapWorkerAlive(paths RuntimePaths) (bool, error) {
	alive, err := startupUpLockProcessAlive(paths.UpLockFile)
	if os.IsNotExist(err) {
		return false, nil
	}
	return alive, err
}

func waitForBootstrapUpLock(ctx context.Context, paths RuntimePaths) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		live, err := bootstrapWorkerAlive(paths)
		if err == nil && !live {
			// The real Up still owns atomic lock acquisition and stale-lock cleanup.
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return updateStateFailure("update_startup_timeout")
		case <-ticker.C:
		}
	}
}

func (c *CLI) startSealedRuntime(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, tx string) error {
	if runtime.GOOS == "windows" {
		state, err := waitForBootstrapStartup(ctx, paths, cfg.UpdateBootstrap, c.errOut)
		if err != nil {
			return err
		}
		if state != nil && state.OverallStatus == "ready" {
			return nil
		}
	} else if state, err := readRuntimeState(paths.StateFile); err == nil && state.OwnerToken == cfg.OwnerToken && state.OverallStatus == "ready" && state.Config.UpdateBootstrap != nil && state.Config.UpdateBootstrap.TransactionID == tx {
		return nil
	}
	if runtime.GOOS == "darwin" {
		// Electron times out this command with SIGTERM. The startup worker runs
		// in a separate session and must be stopped before the coordinator exits.
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, syscall.SIGTERM)
		defer stop()
	}
	if err := os.MkdirAll(paths.LogsDir, 0700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(paths.LogsDir, "update-bootstrap.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	args := []string{"up", "--profile", "desktop", "--owner-token", cfg.OwnerToken, "--repo-root", paths.RepoRoot, "--resources-root", paths.ResourcesRoot, "--runtime-root", paths.RuntimeRoot, "--update-bootstrap", tx, "--bootstrap-owner", cfg.OwnerToken}
	command := exec.Command(c.execPath, args...)
	command.Env = os.Environ()
	command.Stdout = log
	command.Stderr = log
	configureChildProcess(command, true)
	if err := command.Start(); err != nil {
		log.Close()
		return updateStateFailure("update_startup_failed")
	}
	releaseActionPins(ctx)
	worker, workerErr := desktopupdate.IdentifyProcess(command.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- command.Wait(); log.Close() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if state, err := readRuntimeState(paths.StateFile); err == nil && state.OwnerToken == cfg.OwnerToken && state.OverallStatus == "ready" && state.Config.UpdateBootstrap != nil && state.Config.UpdateBootstrap.TransactionID == tx {
			if runtime.GOOS == "windows" && !runtimeMatchesBootstrap(state, paths, cfg.UpdateBootstrap) {
				return updateStateFailure("runtime_owner_mismatch")
			}
			if runtime.GOOS != "darwin" || ctx.Err() == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			killErr := command.Process.Kill()
			if runtime.GOOS == "darwin" {
				if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
					return errors.Join(ctx.Err(), killErr)
				}
				<-done
			}
			return ctx.Err()
		case <-done:
			if runtime.GOOS == "windows" && workerErr == nil {
				state, err := readRuntimeState(paths.StateFile)
				d := state.Diagnostic
				if err == nil && runtimeMatchesBootstrap(state, paths, cfg.UpdateBootstrap) && state.OverallStatus == "failed" &&
					d != nil && d.Code == runtimeDiagnosticCodeProcessExited && d.Details != nil && d.Details.Worker != nil &&
					*d.Details.Worker == worker && buildRuntimeProcessPlan(cfg).includes(d.Service) {
					if d.Details.IdentityFailed && d.Details.StartFailed && d.Details.ExitCode == nil {
						return &bootstrapServiceExit{Service: d.Service, StartFailed: true, IdentityFailed: true}
					}
					if d.Details.StartFailed {
						return &bootstrapServiceExit{Service: d.Service, StartFailed: true}
					}
					if d.Details.ExitCode != nil {
						return &bootstrapServiceExit{Service: d.Service, ExitCode: *d.Details.ExitCode}
					}
				}
			}
			return updateStateFailure("update_startup_failed")
		case <-ticker.C:
		}
	}
}

func recoverCommittedBootstrap(ctx context.Context, manager *RuntimeManager, cfg *RuntimeConfig, paths *RuntimePaths) error {
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return err
	}
	active, err := desktopupdate.ReadNativeRecord(root)
	if err != nil || active != nil {
		return err
	}
	state, err := readRuntimeState(paths.StateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	bootstrap := state.Config.UpdateBootstrap
	if bootstrap == nil {
		storage, err := committedRuntimeStorage(*cfg, *paths, state)
		if err != nil || storage == nil {
			return err
		}
		if _, err := readNativeConfiguration(ctx, *paths); err != nil {
			return err
		}
		if _, dirty, err := inspectStoredUpdateFormat(ctx, storage, state.Config.Algorithm.RAGDisabled); err != nil {
			return err
		} else if dirty {
			return updateStateFailure("update_startup_failed")
		}
		if err := resolveRuntimeStorage(cfg, paths, storage); err != nil {
			return err
		}
		desktopupdate.ReleaseCompletedUnsignedInstall(ctx, root, state.Config.NativeCommittedTx)
		return nil
	}
	if state.Config.NativeCommittedTx != bootstrap.TransactionID {
		return updateStateFailure("update_record_read")
	}
	identity, err := readNativeConfiguration(ctx, *paths)
	if err != nil {
		return err
	}
	if identity.ReleaseID != bootstrap.ReleaseID || !sameRuntimePath(state.ResourcesRoot, paths.ResourcesRoot) || !sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot) {
		return updateStateFailure("runtime_owner_mismatch")
	}
	profile, dirty, err := inspectStoredUpdateFormat(ctx, bootstrap.Storage, state.Config.Algorithm.RAGDisabled)
	if err != nil {
		return err
	}
	if dirty || profile != bootstrap.DataProfile {
		return updateStateFailure("update_startup_failed")
	}
	owned := applyStateConfig(*cfg, state)
	owned.OwnerToken = state.OwnerToken
	if state.OwnerToken == cfg.OwnerToken {
		if err := releaseNativePeers(ctx, owned, bootstrap.TransactionID, bootstrap.Owner); err != nil {
			return err
		}
	} else {
		if bootstrap.Actor == nil {
			return updateStateFailure("runtime_owner_mismatch")
		}
		alive, err := desktopupdate.SameProcess(*bootstrap.Actor)
		if err != nil || alive {
			return updateStateFailure("runtime_owner_mismatch")
		}
		var stopErr error
		if runtime.GOOS == "windows" {
			stopErr = stopWindowsBootstrap(ctx, manager, *cfg, *paths, bootstrap)
		} else {
			stopErr = manager.Down(ctx, owned, *paths)
		}
		if stopErr != nil {
			return stopErr
		}
	}
	state, err = readRuntimeState(paths.StateFile)
	if err != nil {
		return err
	}
	state.Config.UpdateBootstrap = nil
	// Releasing the seal does not discard its verified runtime configuration.
	state.Config.UpdateStorage = cloneUpdateStorage(bootstrap.Storage)
	state.Config.ModeProfile.VectorStore.Engine = bootstrap.Storage.VectorEngine
	state.Config.ModeProfile.VectorStore.DBPath = bootstrap.Storage.VectorPath
	state.Config.AuthService.DatabaseURL = "sqlite:///" + filepath.ToSlash(bootstrap.Storage.Databases["auth"])
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		return err
	}
	cfg.UpdateBootstrap = nil
	if err := resolveRuntimeStorage(cfg, paths, state.Config.UpdateStorage); err != nil {
		return err
	}
	desktopupdate.ReleaseCompletedUnsignedInstall(ctx, root, bootstrap.TransactionID)
	return nil
}

func committedRuntimeStorage(cfg RuntimeConfig, paths RuntimePaths, state RuntimeState) (*UpdateStorageSnapshot, error) {
	if state.Config.NativeCommittedTx == "" && state.Config.NativeCommittedReleaseID == "" {
		return nil, nil
	}
	if len(state.Config.NativeCommittedTx) != 32 || !componentDigestPattern.MatchString(state.Config.NativeCommittedTx+state.Config.NativeCommittedTx) || state.Config.NativeCommittedReleaseID == "" {
		return nil, updateStateFailure("update_record_read")
	}
	if cfg.Profile != "desktop" || state.Profile != "desktop" || !sameRuntimePath(state.RuntimeRoot, paths.RuntimeRoot) || !sameRuntimePath(state.ResourcesRoot, paths.ResourcesRoot) {
		return nil, updateStateFailure("runtime_owner_mismatch")
	}
	storage := state.Config.UpdateStorage
	if storage == nil || storage.Version != 2 || len(storage.Databases) != 9 || storage.SegmentStore != "SQLiteStore" || storage.VectorEngine != "milvus-lite" || !filepath.IsAbs(storage.VectorPath) {
		return nil, updateStateFailure("update_storage_mismatch")
	}
	for _, family := range []string{"core", "auth", "lazyllm", "segments", "channel", "scan", "core-state", "auth-state", "scan-state"} {
		if !filepath.IsAbs(storage.Databases[family]) {
			return nil, updateStateFailure("update_storage_mismatch")
		}
	}
	return storage, nil
}

// A managed service uses the owning supervisor's persisted configuration after
// bootstrap has ended. This restores paths without restoring its admission seal.
func inheritCommittedRuntimeStorage(cfg *RuntimeConfig, paths *RuntimePaths) error {
	if cfg.UpdateBootstrap != nil {
		return nil
	}
	state, err := readRuntimeState(paths.StateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	storage, err := committedRuntimeStorage(*cfg, *paths, state)
	if err != nil || storage == nil {
		return err
	}
	if cfg.OwnerToken == "" || cfg.OwnerToken != state.OwnerToken {
		return updateStateFailure("runtime_owner_mismatch")
	}
	return resolveRuntimeStorage(cfg, paths, storage)
}

func (c *CLI) installComponentCommand(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("install-component", flag.ContinueOnError)
	flags.SetOutput(c.errOut)
	options := addRuntimeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg, paths, err := newRuntimeConfigWithOptions(options(), true)
	if err != nil {
		return err
	}
	if cfg.Profile != "desktop" {
		return updateStateFailure("component_state_unknown")
	}
	if err := checkRuntimeUpdateAdmission(ctx, cfg, paths); err != nil {
		return err
	}
	command := exec.Command(paths.CoreBin, "--component-maintenance", "independent")
	configureRunnerProcess(command)
	input, err := command.StdinPipe()
	if err != nil {
		return err
	}
	command.Env = append(os.Environ(), "LAZYMIND_RUNTIME_ROOT="+paths.RuntimeRoot, "LAZYMIND_RUNTIME_RESOURCES_ROOT="+paths.ResourcesRoot)
	var output boundedUpdateOutput
	command.Stdout = &output
	command.Stderr = io.Discard
	if err := command.Start(); err != nil {
		input.Close()
		return err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_, _ = input.Write([]byte{10})
			input.Close()
		case <-done:
		}
	}()
	request, _ := json.Marshal(map[string]string{"id": "rag"})
	_, _ = input.Write(append(request, byte(10)))
	err = command.Wait()
	close(done)
	input.Close()
	if err != nil {
		return err
	}
	var result struct{ Status, InstalledRevision string }
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		return err
	}
	if result.Status == "installed" {
		// cfg predates installation. Apply the same selection rules as the
		// next desktop start while the current services are still running.
		catalog, err := loadPythonComponentCatalog(paths)
		if err != nil || catalog == nil || catalog.Components["rag"].Revision != result.InstalledRevision ||
			installedPythonComponentPath(paths, catalog.Components["rag"]) == "" {
			return json.NewEncoder(c.out).Encode(map[string]string{"status": "blocked", "reason": "component_state_unknown"})
		}
	}
	_, err = c.out.Write(output.Bytes())
	return err
}

// Resolve from the single fixed intent when native relaunch dropped the old
// custom-runtime argument. Only a matching packaged trust/installation may use it.
func nativeRuntimeOptions(ctx context.Context, options RuntimeConfigOptions) (RuntimeConfigOptions, error) {
	if p := actionProof(ctx); p != nil && runtime.GOOS == "windows" {
		p.owner = strings.TrimSpace(firstNonEmpty(options.OwnerToken, os.Getenv(runtimeOwnerTokenEnvVar)))
	}
	if options.Profile != "desktop" || options.RuntimeRoot != "" || os.Getenv(runtimeRootEnvVar) != "" {
		return options, nil
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return options, err
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return options, err
	}
	resources := options.ResourcesRoot
	if resources == "" {
		resources = os.Getenv(runtimeResourcesRootEnvVar)
	}
	if record == nil {
		runtimeRoot, err := committedRuntimeRoot(ctx, root, resources)
		if err != nil {
			return options, err
		}
		options.RuntimeRoot = runtimeRoot
		return options, nil
	}
	if !sameRuntimePath(resources, record.InstallationRoot) {
		return options, nil
	}
	identity, err := readBootstrapRecordIdentity(ctx, root, RuntimePaths{ResourcesRoot: resources}, record)
	if err != nil {
		return options, err
	}
	if identity.TrustDomain != record.TrustDomain || identity.Audience != record.Audience || identity.SigningIdentity != record.SigningIdentity || identity.Platform != record.Platform || identity.Arch != record.Arch {
		return options, updateStateFailure("update_transaction_conflict")
	}
	options.RuntimeRoot = record.RuntimeRoot
	return options, nil
}

func committedRuntimeRoot(ctx context.Context, updaterRoot, resources string) (string, error) {
	if !filepath.IsAbs(resources) {
		return "", nil
	}
	scopes, err := desktopupdate.RegisteredCoordinatorScopes(ctx, updaterRoot)
	if err != nil {
		return "", err
	}
	var candidates []RuntimeState
	seen := map[string]bool{}
	for _, scope := range scopes {
		same, err := desktopupdate.ScopesIntersect(desktopupdate.UpdateScope{Installation: resources}, desktopupdate.UpdateScope{Installation: scope.Installation})
		if err != nil || !same {
			continue
		}
		for _, dataRoot := range scope.DataRoots {
			if seen[dataRoot] {
				continue
			}
			seen[dataRoot] = true
			info, err := os.Stat(dataRoot)
			if err != nil || !info.IsDir() {
				continue
			}
			filename := filepath.Join(dataRoot, "state", stateFileName)
			info, err = os.Lstat(filename)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Size() > 2*1024*1024 {
				return "", updateStateFailure("update_record_read")
			}
			state, err := readRuntimeState(filename)
			if err != nil {
				return "", updateStateFailure("update_record_read")
			}
			if state.Profile != "desktop" || !sameNativeDirectory(state.RuntimeRoot, dataRoot) || !sameNativeDirectory(state.ResourcesRoot, resources) || len(state.Config.NativeCommittedTx) != 32 || !componentDigestPattern.MatchString(state.Config.NativeCommittedTx+state.Config.NativeCommittedTx) {
				continue
			}
			if state.Config.NativeCommittedReleaseID == "" && state.Config.UpdateBootstrap == nil {
				continue
			}
			candidates = append(candidates, state)
		}
	}
	if len(candidates) == 0 {
		return "", nil
	}
	identity, err := readNativeConfiguration(ctx, RuntimePaths{ResourcesRoot: resources})
	if err != nil {
		return "", err
	}
	var selected string
	for _, state := range candidates {
		release := state.Config.NativeCommittedReleaseID
		if release == "" && state.Config.UpdateBootstrap != nil && state.Config.UpdateBootstrap.TransactionID == state.Config.NativeCommittedTx {
			release = state.Config.UpdateBootstrap.ReleaseID
		}
		if release != identity.ReleaseID {
			continue
		}
		if selected != "" && !sameNativeDirectory(selected, state.RuntimeRoot) {
			return "", updateStateFailure("update_transaction_conflict")
		}
		selected = state.RuntimeRoot
	}
	return selected, nil
}

func sameNativeDirectory(a, b string) bool {
	left, e1 := os.Stat(a)
	right, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && left.IsDir() && right.IsDir() && os.SameFile(left, right)
}

func restoreRuntimeStorage(cfg *RuntimeConfig, paths *RuntimePaths, storage *UpdateStorageSnapshot) error {
	if storage == nil || storage.Version != 2 || len(storage.Databases) != 9 {
		return updateStateFailure("update_storage_mismatch")
	}
	cfg.UpdateStorage = cloneUpdateStorage(storage)
	paths.CoreDBPath = storage.Databases["core"]
	paths.AuthServiceDBPath = storage.Databases["auth"]
	paths.LazyLLMDBPath = storage.Databases["lazyllm"]
	paths.ChannelGatewayDBPath = storage.Databases["channel"]
	paths.ScanDBPath = storage.Databases["scan"]
	paths.CoreStateDir = filepath.Dir(storage.Databases["core-state"])
	paths.AuthServiceStateDir = filepath.Dir(storage.Databases["auth-state"])
	paths.ScanControlPlaneStateDir = filepath.Dir(storage.Databases["scan-state"])
	paths.FrozenUpdateStorage = cloneUpdateStorage(storage)
	cfg.AuthService.DatabaseURL = "sqlite:///" + filepath.ToSlash(storage.Databases["auth"])
	cfg.ModeProfile.VectorStore.Engine = storage.VectorEngine
	cfg.ModeProfile.VectorStore.DBPath = storage.VectorPath
	return nil
}
func resolveBootstrapStorage(cfg *RuntimeConfig, paths *RuntimePaths, record *desktopupdate.NativeRecord) error {
	return resolveRuntimeStorage(cfg, paths, nativeStorageSnapshot(record))
}

func resolveRuntimeStorage(cfg *RuntimeConfig, paths *RuntimePaths, storage *UpdateStorageSnapshot) error {
	// Explicit new overrides conflict; absent overrides inherit the frozen layout.
	if storage == nil {
		return updateStateFailure("update_storage_mismatch")
	}
	if os.Getenv(authServiceDatabaseURLEnvVar) != "" && !sameRuntimePath(updateAuthSQLitePath(cfg.AuthService.DatabaseURL), storage.Databases["auth"]) {
		return updateStateFailure("update_storage_mismatch")
	}
	if os.Getenv(localSQLiteDirEnvVar) != "" && !sameRuntimePath(cfg.UpdateStorage.Databases["core"], storage.Databases["core"]) {
		return updateStateFailure("update_storage_mismatch")
	}
	if (os.Getenv(localMilvusLiteDataDirEnvVar) != "" || os.Getenv(localMilvusLiteDBPathEnvVar) != "") && !sameRuntimePath(cfg.ModeProfile.VectorStore.DBPath, storage.VectorPath) {
		return updateStateFailure("update_storage_mismatch")
	}
	segment := strings.TrimSpace(os.Getenv("LAZYMIND_SEGMENT_STORE_URI_OR_PATH"))
	if segment != "" && !strings.HasPrefix(segment, "sqliteproxy://") && !sameRuntimePath(localSegmentStoreBackingPath(*paths), storage.Databases["segments"]) {
		return updateStateFailure("update_storage_mismatch")
	}
	return restoreRuntimeStorage(cfg, paths, storage)
}

// Managed process restarts inherit their verified startup config. Once the
// single intent is committed, clear the inherited fence instead of resealing.
func inheritBootstrapRuntime(cfg *RuntimeConfig, paths *RuntimePaths, serviceStop bool) error {
	tx := os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_TRANSACTION")
	if tx == "" {
		return nil
	}
	owner := os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_OWNER")
	var storage UpdateStorageSnapshot
	if json.Unmarshal([]byte(os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_STORAGE")), &storage) != nil || storage.Version != 2 || owner == "" || cfg.OwnerToken != owner {
		return updateStateFailure("update_bootstrap_invalid")
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return err
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		return err
	}
	// Process Compose retains the previous bootstrap environment for the
	// supervisor's lifetime. Only its shutdown commands may use that committed
	// layout while the same installation is stopping for a subsequent update.
	if record == nil || (serviceStop && record.TransactionID != tx && record.AwaitingHandoff()) {
		state, err := readRuntimeState(paths.StateFile)
		if err != nil || state.Config.NativeCommittedTx != tx || state.OwnerToken != owner {
			return updateStateFailure("update_record_read")
		}
		if record != nil {
			committed, err := committedRuntimeStorage(*cfg, *paths, state)
			if err != nil || !reflect.DeepEqual(committed, &storage) || state.Config.UpdateBootstrap != nil ||
				state.Config.NativeCommittedReleaseID != record.SourceReleaseID || record.SourceOwnerDigest != digestOwner(owner) ||
				!sameRuntimePath(paths.ResourcesRoot, record.InstallationRoot) || !sameRuntimePath(paths.RuntimeRoot, record.RuntimeRoot) {
				return updateStateFailure("update_bootstrap_invalid")
			}
		}
		if err := restoreRuntimeStorage(cfg, paths, &storage); err != nil {
			return err
		}
		if record != nil && compareNativeStorage(*cfg, record) != nil {
			return updateStateFailure("update_storage_mismatch")
		}
		cfg.clearInheritedBootstrap = true
		return nil
	}
	if record.TransactionID != tx || record.Phase != "activated" || record.Owner != owner || !reflect.DeepEqual(nativeStorageSnapshot(record), &storage) {
		return updateStateFailure("update_bootstrap_invalid")
	}
	if err := restoreRuntimeStorage(cfg, paths, &storage); err != nil {
		return err
	}
	target, _, profile, _ := record.EffectiveTarget()
	cfg.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: tx, Owner: owner, ReleaseID: target, DataProfile: profile, ForwardMigration: record.ForwardMigration(), Storage: cloneUpdateStorage(&storage), ExpectedPeers: record.ExpectedPeers, Actor: record.TargetActor}
	return nil
}
func bootstrapStateEnvironment(cfg RuntimeConfig, family string) []string {
	result := updateBootstrapEnvironment(cfg)
	if cfg.UpdateStorage != nil && cfg.UpdateStorage.Version == 2 && cfg.UpdateStorage.Databases[family] != "" {
		result = append(result, "LAZYMIND_STATE_SQLITE_PATH="+cfg.UpdateStorage.Databases[family])
	}
	return result
}
