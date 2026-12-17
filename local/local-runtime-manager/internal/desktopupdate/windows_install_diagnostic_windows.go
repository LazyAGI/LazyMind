package desktopupdate

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type windowsInstallPhaseError struct {
	error
	phase string
}

func (e windowsInstallPhaseError) Unwrap() error { return e.error }

type windowsRenameStatus struct {
	error
	status uint32
}

func (e windowsRenameStatus) Unwrap() error { return e.error }

type windowsInstallFileError struct {
	error
	operation, item string
	ordinal         int
}

func (e windowsInstallFileError) Unwrap() error { return e.error }

func windowsFileError(err error, operation, name string, ordinal int) error {
	if _, ok := err.(windowsInstallFileError); ok {
		return err
	}
	// Only the fixed manager name is safe to log. The ordinal identifies
	// other entries in the deterministic write/unlink order.
	e := windowsInstallFileError{error: err, operation: operation, ordinal: ordinal}
	if strings.EqualFold(name, windowsManagerName) {
		e.item = filepath.Base(windowsManagerName)
	}
	return e
}

type windowsInstallCause struct {
	Phase     string   `json:"phase,omitempty"`
	Operation string   `json:"operation,omitempty"`
	Item      string   `json:"item,omitempty"`
	Ordinal   int      `json:"ordinal,omitempty"`
	NTStatus  uint32   `json:"ntStatus,omitempty"`
	Codes     []string `json:"codes"`
	ExitCode  *int     `json:"exitCode,omitempty"`
	Win32Code uintptr  `json:"win32Code,omitempty"`
}

// Follow each branch of a joined error independently so an error from
// restoring the source cannot hide the original Win32 or exit status.
func windowsInstallCauses(err error) []windowsInstallCause {
	var causes []windowsInstallCause
	var visit func(error, windowsInstallCause)
	visit = func(err error, cause windowsInstallCause) {
		switch e := err.(type) {
		case windowsInstallPhaseError:
			cause.Phase = e.phase
		case windowsInstallFileError:
			cause.Operation, cause.Item, cause.Ordinal = e.operation, e.item, e.ordinal
		case windowsRenameStatus:
			cause.NTStatus = e.status
		case *Failure:
			cause.Codes = append(cause.Codes, e.Code)
		case syscall.Errno:
			cause.Win32Code = uintptr(e)
		case *exec.ExitError:
			code := e.ExitCode()
			cause.ExitCode = &code
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, branch := range joined.Unwrap() {
				visit(branch, cause)
			}
			return
		}
		if inner := errors.Unwrap(err); inner != nil {
			visit(inner, cause)
			return
		}
		if err == errWindowsSourceReleased {
			return
		}
		if len(cause.Codes) == 0 {
			cause.Codes = []string{ErrorCode(err)}
		} else {
			cause.Codes = slices.Clone(cause.Codes)
		}
		causes = append(causes, cause)
	}
	visit(err, windowsInstallCause{})
	return causes
}

// RecordWindowsInstallDiagnostic keeps bounded diagnostics apart from the
// transaction schema understood by earlier signed installers. It stores codes
// and bounded operation details, never a command line, stderr, or a data path.
func RecordWindowsInstallDiagnostic(root string, record *NativeRecord, resume bool, err error) {
	if err == nil {
		return
	}
	attempt := "handoff"
	if resume {
		attempt = "resume"
	}
	phase := "unknown"
	name := windowsDeltaSwitchPath(root)
	directory := filepath.Dir(name)
	pin, pinErr := PinWindowsUpdatePath(directory, true)
	if pinErr != nil {
		return
	}
	defer pin()
	current, readErr := ReadNativeRecord(root)
	if readErr != nil || current == nil && !WindowsDeltaSourceReleased(err) || current != nil && current.TransactionID != record.TransactionID {
		return
	}
	for _, candidate := range []string{"prepared", "switching"} {
		witness := record.TransactionID + " " + candidate
		raw, readErr := readInstallProofManifest(context.Background(), directory, filepath.Base(name), int64(len(witness)))
		if readErr == nil && string(raw) == witness {
			phase = candidate
			break
		}
	}
	diagnostic := struct {
		TransactionID string                `json:"transactionId"`
		Time          string                `json:"time"`
		SwitchPhase   string                `json:"switchPhase"`
		Causes        []windowsInstallCause `json:"causes"`
	}{TransactionID: record.TransactionID, Time: time.Now().UTC().Format(time.RFC3339Nano), SwitchPhase: phase, Causes: windowsInstallCauses(err)}
	raw, marshalErr := json.Marshal(diagnostic)
	if marshalErr == nil {
		_ = atomicWrite(filepath.Join(directory, "windows-install-"+attempt+"-failure.json"), raw)
	}
}
