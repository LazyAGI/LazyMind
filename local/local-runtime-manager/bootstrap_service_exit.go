package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

type bootstrapServiceExit struct {
	Service        string
	ExitCode       int
	StartFailed    bool
	IdentityFailed bool
}

func (e *bootstrapServiceExit) Error() string {
	if e.IdentityFailed {
		return fmt.Sprintf("%s installed identity verification failed", e.Service)
	}
	if e.StartFailed {
		return fmt.Sprintf("%s failed to start", e.Service)
	}
	return fmt.Sprintf("%s exited before readiness (exit code %d)", e.Service, e.ExitCode)
}

// Only the supervisor started for this attempt owns its service status. Failed
// polls, Pending and Restarting do not establish a terminal service exit.
func monitorBootstrapServices(ctx context.Context, port int, token string, plan runtimeProcessPlan, resultsDir string) (context.Context, func()) {
	// Match process-compose v1.116.0 GetApiToken: a nonempty inherited
	// PC_API_TOKEN takes precedence over the generated --token-file.
	if inherited := os.Getenv("PC_API_TOKEN"); inherited != "" {
		token = inherited
	}
	ready, abort := context.WithCancelCause(ctx)
	watch, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		transport := &http.Transport{DisableKeepAlives: true}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			if exit := terminalBootstrapService(watch, client, port, token, plan, resultsDir); exit != nil {
				abort(exit)
				return
			}
			select {
			case <-watch.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return ready, func() { cancel(); <-done; abort(nil) }
}

func terminalBootstrapService(ctx context.Context, client *http.Client, port int, token string, plan runtimeProcessPlan, resultsDir string) *bootstrapServiceExit {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+processComposeStatesPath, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("X-PC-Token-Key", token)
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var states struct {
		Data []struct {
			Name      string
			PID       int `json:"pid"`
			Namespace string
			Status    string
			Running   *bool `json:"is_running"`
			ExitCode  *int  `json:"exit_code"`
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&states) != nil {
		return nil
	}
	for _, s := range states.Data {
		if s.Namespace != "host" || !plan.includes(s.Name) || s.Name == processComposeServiceName || s.Running == nil || *s.Running {
			continue
		}
		switch s.Status {
		case "Error":
			// The supervisor could not launch the command. Its zero-initialized
			// exit_code does not belong to an actual child process.
			return &bootstrapServiceExit{Service: s.Name, StartFailed: true}
		case "Completed":
			if s.ExitCode != nil {
				return completedBootstrapService(resultsDir, s.Name, s.PID, *s.ExitCode)
			}
		}
	}
	return nil
}
