package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
)

func (s *Store) configuredOrigin() (string, error) {
	if s.deploymentID == "" {
		return s.fixedOrigin, nil
	}
	if os.Getenv(connectorconfig.DeploymentIDEnv) == s.deploymentID {
		if origin := os.Getenv("LAZYMIND_ASSISTANT_ORIGIN"); origin != "" {
			return origin, nil
		}
		if os.Getenv("LAZYMIND_RUNTIME_PROFILE") == "bridge" {
			if origin := os.Getenv("LAZYMIND_SERVER_URL"); origin != "" {
				return origin, nil
			}
		}
	}
	endpoint, err := connectorconfig.ReadBridgeEndpoint(s.home)
	if err != nil || endpoint.DeploymentID != s.deploymentID || endpoint.Origin == "" {
		return "", ErrAuthenticationRequired
	}
	return endpoint.Origin, nil
}

// VerifyDeploymentServer checks the current same-origin deployment before
// sending any managed credential. Host ports can be reassigned while a
// Connector or a stopped Compose project's Assistant Bridge is still around.
func (s *Store) VerifyDeploymentServer(ctx context.Context, server string) error {
	if s.deploymentID == "" {
		return nil
	}
	if err := s.validateEnvironmentServer(server); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, normalizeServerURL(server)+"/_local/assistant-bridge-deployment", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cache-Control", "no-cache")
	response, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var reported struct {
		ID string `json:"deployment_id"`
	}
	if response.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(response.Body, 512)).Decode(&reported) != nil ||
		reported.ID != s.deploymentID {
		return errors.New("LazyMind server deployment changed; open the active deployment and sign in again")
	}
	return nil
}
