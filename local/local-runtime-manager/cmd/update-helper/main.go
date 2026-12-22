package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

var embeddedConfig string
var resolveRecoveryBase = desktopupdate.RecoveryBase

// embeddedConfig is populated with -X at build time. The runtime never reads
// trust keys, policy URLs or the trust-root location from command-line flags.
func main() {
	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	verifyIdentity := (len(os.Args) == 2 || len(os.Args) == 3) && os.Args[1] == "verify-identity"
	limit := 30 * time.Second
	if len(os.Args) == 2 && os.Args[1] == "download" {
		limit = 2 * time.Hour
	} else if verifyIdentity {
		limit = 75 * time.Second
	} else if len(os.Args) == 3 && os.Args[1] == "windows-preflight" {
		limit = 10 * time.Minute
	} else if len(os.Args) == 3 && os.Args[1] == "windows-handoff" {
		limit = 3 * time.Minute
	} else if len(os.Args) == 3 && (os.Args[1] == "windows-handoff-worker" || os.Args[1] == "windows-delta-resume") {
		limit = 2 * time.Hour
	}
	ctx, cancel := context.WithTimeout(signals, limit)
	defer cancel()
	if verifyIdentity {
		var expected string
		if len(os.Args) == 3 {
			expected = os.Args[2]
			if len(expected) != 64 {
				os.Exit(1)
			}
		}
		if err := verifyInstalledIdentity(ctx, embeddedConfig, expected); err != nil {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"status": "check_failed", "reason": "build_identity_mismatch"})
			os.Exit(1)
		}
		os.Args = []string{os.Args[0], "config"}
	}
	var root string
	var err error
	if desktopupdate.UnsignedTestBuild {
		root, err = desktopupdate.UpdaterRoot()
	} else {
		var base string
		base, err = resolveRecoveryBase()
		root = filepath.Join(base, "LazyMindUpdater")
	}
	if err == nil {
		err = run(ctx, os.Args[1:], os.Stdin, os.Stdout, embeddedConfig, root, time.Now().UTC())
	}
	if err != nil {
		response := map[string]any{"status": "check_failed", "reason": desktopupdate.ErrorCode(err)}
		var publishErr *desktopupdate.StagePublishError
		if errors.As(err, &publishErr) {
			response["diagnostic"] = map[string]any{"stage": "publish_delta_stage", "win32Code": publishErr.Win32Code, "retries": publishErr.Retries}
		}
		_ = json.NewEncoder(os.Stdout).Encode(response)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, input io.Reader, output io.Writer, encodedConfig, trustRoot string, now time.Time) error {
	if len(args) == 1 && args[0] == "recovery-status" {
		journals, err := desktopupdate.ReadUpdateJournals(ctx, trustRoot)
		if err != nil {
			return err
		}
		type summary struct {
			ID            string `json:"id"`
			Stage         string `json:"stage"`
			SourceVersion string `json:"sourceVersion"`
			TargetVersion string `json:"targetVersion"`
		}
		transactions := []summary{}
		for _, j := range journals {
			if j.Stage != "COMMITTED" && j.Stage != "RECOVERED" && j.Stage != "ABORTED" {
				transactions = append(transactions, summary{j.ID, j.Stage, j.Plan.SourceVersion, j.Plan.TargetVersion})
			}
		}
		return json.NewEncoder(output).Encode(struct {
			Status       string    `json:"status"`
			Transactions []summary `json:"transactions"`
		}{"recovery_status", transactions})
	}
	handoff := len(args) == 2 && (args[0] == "windows-preflight" || args[0] == "windows-handoff" || args[0] == "windows-handoff-worker" || args[0] == "windows-delta-resume")
	if !handoff && (len(args) != 1 || (args[0] != "config" && args[0] != "cdc-capability" && args[0] != "check" && args[0] != "discover" && args[0] != "download")) {
		return fmt.Errorf("usage: update-helper config|check|discover|download")
	}
	if encodedConfig == "" {
		if handoff {
			return &desktopupdate.Failure{Code: "configuration_invalid"}
		}
		return json.NewEncoder(output).Encode(map[string]string{"status": "disabled", "reason": "not_configured"})
	}
	raw, err := base64.StdEncoding.DecodeString(encodedConfig)
	if err != nil {
		return &desktopupdate.Failure{Code: "configuration_invalid", Cause: err}
	}
	var config desktopupdate.Config
	if len(raw) > desktopupdate.MaxEnvelopeBytes {
		return &desktopupdate.Failure{Code: "configuration_invalid"}
	}
	if err := decodeInput(raw, &config); err != nil {
		return &desktopupdate.Failure{Code: "configuration_invalid", Cause: err}
	}
	if config.Platform == "windows" && config.Mode != "windows-policy" {
		return &desktopupdate.Failure{Code: "configuration_invalid"}
	}
	if err := desktopupdate.ValidateConfig(config); err != nil {
		return err
	}
	if handoff {
		return runWindowsHandoff(ctx, args, output, config, trustRoot)
	}
	if args[0] == "cdc-capability" {
		if config.Mode != "windows-policy" || config.UpdaterProtocol != 2 {
			return &desktopupdate.Failure{Code: "native_install_unavailable"}
		}
		return json.NewEncoder(output).Encode(map[string]any{"releaseId": config.ReleaseID, "windowsCDC": 1, "windowsGuardedFull": 1, "windowsCDCGuard": 1})
	}
	if args[0] == "config" {
		return json.NewEncoder(output).Encode(struct {
			Status string               `json:"status"`
			Config desktopupdate.Config `json:"config"`
		}{"enabled", config})
	}
	var request struct {
		Envelope        json.RawMessage          `json:"envelope"`
		State           desktopupdate.LocalState `json:"state"`
		RequireExisting bool                     `json:"requireExisting"`
		CDC             bool                     `json:"cdc,omitempty"`
		ReleaseID       string                   `json:"releaseId"`
	}
	// The envelope itself is bounded again by the verifier. This outer bound
	// also prevents an oversized local state from exhausting the helper.
	var data []byte
	var control *bufio.Scanner
	if args[0] == "download" {
		control = bufio.NewScanner(input)
		control.Buffer(make([]byte, 4096), 2*desktopupdate.MaxEnvelopeBytes)
		if !control.Scan() {
			return &desktopupdate.Failure{Code: "request_invalid", Cause: control.Err()}
		}
		data = append([]byte{}, control.Bytes()...)
	} else {
		data, err = io.ReadAll(io.LimitReader(input, 2*desktopupdate.MaxEnvelopeBytes+1))
	}
	if err != nil {
		return err
	}
	if len(data) > 2*desktopupdate.MaxEnvelopeBytes {
		return &desktopupdate.Failure{Code: "request_too_large"}
	}
	if err := decodeInput(data, &request); err != nil {
		return &desktopupdate.Failure{Code: "request_invalid", Cause: err}
	}
	if args[0] == "download" {
		downloadCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		// One bounded control message (or EOF when the parent disappears) ends
		// this operation. No general-purpose process or filesystem command exists.
		go func() {
			if control.Scan() {
				var message struct {
					Cancel bool `json:"cancel"`
				}
				_ = decodeInput(control.Bytes(), &message)
			}
			cancel()
		}()
		encoder := json.NewEncoder(output)
		var installation string
		if request.CDC || config.Mode == "windows-policy" {
			self, e := os.Executable()
			if e != nil {
				return e
			}
			installation = filepath.Dir(filepath.Dir(self))
		}
		receipt, err := desktopupdate.DownloadForDesktop(downloadCtx, config, request.State, trustRoot, request.ReleaseID, nil, now, func(progress desktopupdate.Progress) {
			if err := encoder.Encode(progress); err != nil {
				cancel()
			}
		}, request.CDC, installation)
		if err != nil {
			return err
		}
		if err := downloadCtx.Err(); err != nil {
			return err
		}
		return encoder.Encode(receipt)
	}
	var decision desktopupdate.Decision
	if args[0] == "discover" {
		decision, err = desktopupdate.Discover(ctx, config, request.State, trustRoot, nil, now)
	} else {
		decision, err = desktopupdate.Check(ctx, request.Envelope, config, request.State, trustRoot, request.RequireExisting, now)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(decision)
}

func decodeInput(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("extra JSON value")
	}
	return nil
}

// Report a timeout while the installer is still active. Keep the supervisor
// alive until the child exits so recovery cannot race an unfinished install.
func waitForWindowsPolicyInstaller(ctx context.Context, wait func() error, markTimeout func(context.Context) error) error {
	done := make(chan error, 1)
	go func() { done <- wait() }()
	select {
	case err := <-done:
		if ctx.Err() == nil {
			return err
		}
		return &desktopupdate.Failure{Code: "native_install_timeout", Cause: errors.Join(ctx.Err(), markTimeout(context.WithoutCancel(ctx)))}
	case <-ctx.Done():
		err := markTimeout(context.WithoutCancel(ctx))
		<-done
		return &desktopupdate.Failure{Code: "native_install_timeout", Cause: errors.Join(ctx.Err(), err)}
	}
}
