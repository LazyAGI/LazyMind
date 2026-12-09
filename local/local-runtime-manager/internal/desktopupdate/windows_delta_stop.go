package desktopupdate

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
)

const windowsUnownedContent = "windows_delta_unowned_content"
const windowsPreflightFailed = "windows_update_preflight_failed"

// A stop receipt communicates an outcome to the restarted UI. Startup
// admission always uses the active record, independently of this receipt.
type WindowsDeltaStop struct {
	TransactionID   string `json:"transactionId"`
	SourceReleaseID string `json:"sourceReleaseId"`
	SourceVersion   string `json:"sourceVersion"`
	TargetReleaseID string `json:"targetReleaseId"`
	TargetVersion   string `json:"targetVersion"`
	Reason          string `json:"reason"`
}

func windowsDeltaSwitchPath(root string) string {
	return filepath.Join(root, "native-v2", "windows-delta-switch")
}

func windowsDeltaPrepared(ctx context.Context, root string, r *NativeRecord) bool {
	name := windowsDeltaSwitchPath(root)
	prepared := r.TransactionID + " prepared"
	marker, err := readInstallProofManifest(ctx, filepath.Dir(name), filepath.Base(name), int64(len(prepared)))
	return err == nil && string(marker) == prepared
}

func windowsDeltaStopPath(root string) string {
	return filepath.Join(root, "native-v2", "windows-delta-stopped.json")
}

func ReadWindowsDeltaStop(root string) (*WindowsDeltaStop, error) {
	var stop WindowsDeltaStop
	err := readMetadata(windowsDeltaStopPath(root), &stop)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(stop.TransactionID) != 32 || !digestPattern.MatchString(stop.TransactionID+stop.TransactionID) || !identifier.MatchString(stop.SourceReleaseID) || !identifier.MatchString(stop.TargetReleaseID) || stop.SourceVersion == "" || stop.TargetVersion == "" || (stop.Reason != windowsUnownedContent && stop.Reason != windowsPreflightFailed) {
		return nil, failure("update_record_read", nil)
	}
	return &stop, nil
}

var errWindowsSourceReleased = errors.New("verified Windows source installation released")

func WindowsDeltaSourceReleased(err error) bool { return errors.Is(err, errWindowsSourceReleased) }

// The caller holds the native state, policy and cache locks. A missing marker
// from an older handoff cannot prove that its worker never started replacing
// files. Checking the original manifest alone would miss target-only additions.
func stopUnmodifiedWindowsDelta(ctx context.Context, root, app string, r *NativeRecord, source *Release, c Config, reason string, verifyData func() (LocalState, error), verifyRegistration func() error) error {
	if r.Mode != "windows-policy" || r.Phase != "installing" || r.WindowsInstallVerified || r.Owner != "" || r.TargetActor != nil || r.RepairTarget != nil || len(r.Activation) != 0 || r.SourceReleaseID != c.ReleaseID || r.SourceVersion != c.Version || source == nil || source.ID != c.ReleaseID || source.InstalledManifest == nil {
		return failure("update_transaction_conflict", nil)
	}
	marker := r.TransactionID + " prepared"
	raw, err := readInstallProofManifest(ctx, filepath.Join(root, "native-v2"), filepath.Base(windowsDeltaSwitchPath(root)), int64(len(marker)))
	if err != nil || string(raw) != marker {
		return failure(windowsUnownedContent, err)
	}
	manifest, err := readInstallProofManifest(ctx, app, filepath.FromSlash(windowsManifestName), source.InstalledManifest.Size)
	if err != nil {
		return err
	}
	if err := VerifyWindowsInstalledManifest(ctx, app, manifest, c, source); err != nil {
		return err
	}
	state, err := verifyData()
	if err != nil {
		return err
	}
	expected := WindowsPolicyRecoverySource(r)
	if state.Dirty || state.DataProfile != r.SourceDataProfile || !maps.Equal(state.Components, expected.Components) || !maps.EqualFunc(state.ComponentMetadata, expected.ComponentMetadata, func(a, b ComponentDescriptor) bool { return reflect.DeepEqual(a, b) }) {
		return failure("update_storage_mismatch", failure("source_state_changed", nil))
	}
	if err := verifyRegistration(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	out, err := json.Marshal(WindowsDeltaStop{r.TransactionID, r.SourceReleaseID, r.SourceVersion, r.TargetReleaseID, r.TargetVersion, reason})
	if err != nil {
		return err
	}
	if err := atomicWrite(windowsDeltaStopPath(root), out); err != nil {
		return failure("update_record_write", err)
	}
	if err := removeNativeRecord(root, r.TransactionID); err != nil {
		return failure("update_record_write", err)
	}
	releaseNativeComponentFiles(r, nil)
	return failure(reason, errWindowsSourceReleased)
}
