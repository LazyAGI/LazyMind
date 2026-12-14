package desktopupdate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsInstallDiagnosticRecordsBothFailedPhases(t *testing.T) {
	f, record := newWindowsUninstallFixture(t)
	writeWindowsUninstallFixture(t, f, record)
	marker := windowsDeltaSwitchPath(f.root)
	if err := os.WriteFile(marker, []byte(record.TransactionID+" prepared"), 0600); err != nil {
		t.Fatal(err)
	}
	preflight := failure("path_invalid", &os.PathError{Op: "open", Path: `C:\private\installer.exe`, Err: windows.ERROR_SHARING_VIOLATION})
	validation := failure("path_invalid", &os.PathError{Op: "open", Path: `D:\private\LazyMind.exe`, Err: windows.ERROR_ACCESS_DENIED})
	RecordWindowsInstallDiagnostic(f.root, record, true, errors.Join(
		windowsInstallPhaseError{error: validation, phase: "source_validation"},
		windowsInstallPhaseError{error: preflight, phase: "preflight"},
	))
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(marker), "windows-install-resume-failure.json"))
	if err != nil {
		t.Fatal(err)
	}
	var diagnostic struct {
		SwitchPhase string                `json:"switchPhase"`
		Causes      []windowsInstallCause `json:"causes"`
	}
	if err := json.Unmarshal(raw, &diagnostic); err != nil {
		t.Fatal(err)
	}
	if diagnostic.SwitchPhase != "prepared" || len(diagnostic.Causes) != 2 || strings.Contains(string(raw), "private") {
		t.Fatalf("unexpected diagnostics: %s", raw)
	}
	want := map[string]uintptr{"preflight": uintptr(windows.ERROR_SHARING_VIOLATION), "source_validation": uintptr(windows.ERROR_ACCESS_DENIED)}
	for _, cause := range diagnostic.Causes {
		if cause.Win32Code != want[cause.Phase] || len(cause.Codes) != 1 || cause.Codes[0] != "path_invalid" {
			t.Fatalf("unexpected cause for %s: %+v", cause.Phase, cause)
		}
		delete(want, cause.Phase)
	}
}
