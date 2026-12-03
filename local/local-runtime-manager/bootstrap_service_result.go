package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

const bootstrapServiceIdentityFailed = "update_service_identity_failed"

var errBootstrapServiceIdentity = &desktopupdate.Failure{Code: bootstrapServiceIdentityFailed}

const bootstrapResultsEnv = "LAZYMIND_UPDATE_SERVICE_RESULTS"
const bootstrapResultsPrefix = "startup-results-"

// The service's Wait returned nil before readiness. The wrapper still fails
// its readiness check, but the underlying process really exited with code 0.
type cleanPreReadyExit string

func (e cleanPreReadyExit) Error() string { return string(e) }

// Mark only the status of the actual service executable. A preparation tool
// can also return an exec.ExitError, but its exit code does not describe the service.
type observedServiceExit struct{ *exec.ExitError }

func (e *observedServiceExit) Unwrap() error { return e.ExitError }

func observedServiceCommandError(err error) error {
	var child *exec.ExitError
	if errors.As(err, &child) {
		return &observedServiceExit{child}
	}
	return err
}

func waitForServiceCommand(cmd *exec.Cmd) error { return observedServiceCommandError(cmd.Wait()) }

type bootstrapServiceResult struct {
	Service        string `json:"service"`
	WrapperCode    int    `json:"wrapperCode"`
	ChildCode      *int   `json:"childCode,omitempty"`
	IdentityFailed bool   `json:"identityFailed,omitempty"`
}

func writeBootstrapServiceResult(paths RuntimePaths, service string, wrapperPID int, runErr error) error {
	attempt := os.Getenv(bootstrapResultsEnv)
	if attempt == "" {
		return nil
	}
	if !strings.HasPrefix(attempt, bootstrapResultsPrefix) || filepath.Base(attempt) != attempt || !filepath.IsLocal(attempt) || wrapperPID <= 0 {
		return errors.New("invalid startup result location")
	}
	code := 0
	result := bootstrapServiceResult{Service: service, ChildCode: &code}
	if runErr != nil {
		result.WrapperCode = serviceCommandExitCode("internal", runErr)
		var child *observedServiceExit
		var early cleanPreReadyExit
		switch {
		case errors.As(runErr, &child) && child.ExitCode() >= 0:
			code = child.ExitCode()
		case errors.As(runErr, &early): // Keep the observed zero exit code.
		default:
			result.ChildCode = nil
			result.IdentityFailed = errors.Is(runErr, errBootstrapServiceIdentity)
		}
	}
	root, err := os.OpenRoot(paths.RunDir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Join(attempt, strconv.Itoa(wrapperPID)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(f).Encode(result)
	return errors.Join(encodeErr, f.Close())
}

// A report supplies diagnostics only after the supervisor confirms that the
// matching shell has finished. Each attempt owns its own private directory.
func completedBootstrapService(directory, name string, pid, wrapperCode int) *bootstrapServiceExit {
	failure := &bootstrapServiceExit{Service: name, StartFailed: true}
	if pid <= 0 || directory == "" {
		return failure
	}
	file, err := os.Open(filepath.Join(directory, strconv.Itoa(pid)))
	if err != nil {
		return failure
	}
	defer file.Close()
	var result bootstrapServiceResult
	if err = json.NewDecoder(io.LimitReader(file, 2048)).Decode(&result); err != nil || result.Service != name ||
		result.WrapperCode != wrapperCode {
		return failure
	}
	if result.IdentityFailed && result.ChildCode != nil {
		return failure
	}
	if result.ChildCode == nil {
		failure.IdentityFailed = result.IdentityFailed && wrapperCode != 0
		return failure
	}
	return &bootstrapServiceExit{Service: name, ExitCode: *result.ChildCode}
}

func reportBootstrapServiceResult(paths RuntimePaths, service string, runErr error) {
	if err := writeBootstrapServiceResult(paths, service, os.Getppid(), runErr); err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "could not record service startup result")
	}
}
