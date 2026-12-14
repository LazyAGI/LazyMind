package connectorconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"
)

var bridgeClient = http.Client{
	Timeout:       15 * time.Second,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func ProbeBridge(ctx context.Context, address string) (map[string]any, error) {
	requestCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, "http://"+address+"/v1/health", nil)
	if err != nil {
		return nil, err
	}
	var status map[string]any
	if err := DoBridgeRequest(request, &status); err != nil {
		return nil, err
	}
	if status == nil {
		return nil, errors.New("Assistant Bridge returned an invalid health response")
	}
	status["running"] = true
	return status, nil
}

// DoBridgeRequest uses a fresh connection, refuses redirects and bounds
// response size for both health checks and authenticated lifecycle calls.
func DoBridgeRequest(request *http.Request, output any) error {
	response, err := bridgeClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Assistant Bridge %s returned HTTP %d", request.URL.Path, response.StatusCode)
	}
	const maxResponseSize = 8192
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseSize+1))
	if err != nil {
		return err
	}
	if len(body) > maxResponseSize {
		return errors.New("Assistant Bridge response exceeds size limit")
	}
	return json.Unmarshal(body, output)
}

func (e DesktopBridgeEndpoint) Matches(status map[string]any, home string) bool {
	return status["service"] == BridgeProduct && status["version"] == DesktopProtocol &&
		status["platform"] == runtime.GOOS && status["home"] == home && status["isolated"] == true &&
		status["scope"] == "desktop" && status["pid"] == float64(e.PID)
}

// CheckedBridgeURL is used before handing a pairing to a Connector or sending
// recovery credentials. Never fall back to an unregistered default port.
func CheckedBridgeURL(ctx context.Context, home string) (string, error) {
	var raw string
	var matches func(map[string]any, string) bool
	desktop, err := ReadDesktopBridgeEndpoint(home)
	switch {
	case err == nil:
		raw, matches = desktop.URL, desktop.Matches
	case errors.Is(err, os.ErrNotExist):
		if os.Getenv("LAZYMIND_DESKTOP_OWNER_PID") != "" || os.Getenv("LAZYMIND_RUNTIME_PROFILE") == "desktop" {
			return "", ErrDesktopBridgeUnavailable
		}
		endpoint, err := ReadBridgeEndpoint(home)
		if err != nil {
			return "", fmt.Errorf("read Assistant Bridge endpoint: %w", err)
		}
		if endpoint.Broker != "" {
			return "", errors.New("restart Assistant Bridge with the current CLI")
		}
		raw, matches = endpoint.URL, endpoint.Matches
	default:
		return "", err
	}
	if configured := Value("LAZYMIND_ASSISTANT_BRIDGE_URL"); configured != "" {
		expected, _ := OriginIdentity(raw)
		actual, err := OriginIdentity(configured)
		if err != nil || expected != actual {
			return "", errors.New("configured Assistant Bridge URL does not match this connection")
		}
	}
	u, _ := url.Parse(raw)
	status, err := ProbeBridge(ctx, u.Host)
	if err != nil || !matches(status, home) || desktop.URL == "" && status["ready"] != true {
		if desktop.URL != "" {
			return "", ErrDesktopBridgeUnavailable
		}
		return "", errors.New("Assistant Bridge is unavailable or has changed; restart the current deployment")
	}
	return strings.TrimSuffix(raw, "/"), nil
}
