package coreapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
)

const maxRequestBytes = 32 << 20
const maxResponseBytes = 64 << 20

type Client struct {
	credentials *credentials.Store
	http        *http.Client
}

type Error struct {
	StatusCode int
	Code       string
	Message    string
	Retryable  bool
	Upstream   *UpstreamError
}

type UpstreamError struct {
	HTTPStatus int    `json:"http_status"`
	Code       string `json:"code,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
}

func (e *Error) Error() string {
	if e.Code == "" && e.Message == "" {
		return fmt.Sprintf("HTTP %d %s", e.StatusCode, http.StatusText(e.StatusCode))
	}
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

func New(store *credentials.Store) (*Client, error) {
	if store == nil {
		return nil, errors.New("credential store is required")
	}
	return &Client{credentials: store, http: &http.Client{Transport: &authenticatedTransport{
		base: http.DefaultTransport, credentials: store,
	}}}, nil
}

func (c *Client) AccountScope() (string, error) { return c.credentials.AccountScope() }

func (c *Client) HTTPClient() *http.Client { return c.http }

func (c *Client) ServerURL(ctx context.Context) (string, error) {
	if _, err := connectorconfig.Current(); err != nil {
		return "", err
	}
	server, err := c.credentials.ServerURL(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(server, "/"), nil
}

func (c *Client) WebURL(ctx context.Context) (string, error) {
	server, err := c.ServerURL(ctx)
	if err != nil {
		return "", err
	}
	if connectorconfig.Value("LAZYMIND_WEB_URL") == "" {
		server = localFrontend(ctx, server)
	}
	return connectorconfig.URL("LAZYMIND_WEB_URL", server)
}

// Local credentials can point directly at the API proxy. Ask only that
// loopback origin for its allocated UI port, without sending credentials.
// Older proxies and combined API/UI servers keep their existing origin.
func localFrontend(ctx context.Context, server string) string {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Port() == "" ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return server
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return server
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/_local/healthz", nil)
	if err != nil {
		return server
	}
	client := http.Client{
		Timeout:       500 * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return server
	}
	defer resp.Body.Close()
	port, err := strconv.ParseUint(resp.Header.Get("X-LazyMind-Frontend-Port"), 10, 16)
	if resp.StatusCode != http.StatusOK || err != nil || port == 0 || strconv.FormatUint(port, 10) == u.Port() {
		return server
	}
	return fmt.Sprintf("http://localhost:%d", port)
}

func (c *Client) MCPURL(ctx context.Context) (string, error) {
	server, err := c.ServerURL(ctx)
	if err != nil {
		return "", err
	}
	return connectorconfig.URL("LAZYMIND_MCP_URL", server+"/api/core/mcp/capabilities/v1")
}

func (c *Client) DoJSON(ctx context.Context, method, path string, input, output any) error {
	return c.DoJSONHeaders(ctx, method, path, input, output, nil)
}

// DoJSONHeaders adds protocol-specific headers while retaining authenticated transport.
func (c *Client) DoJSONHeaders(ctx context.Context, method, path string, input, output any, headers http.Header) error {
	server, err := c.ServerURL(ctx)
	if err != nil {
		return err
	}
	var body []byte
	if input != nil {
		body, err = json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode LazyMind request: %w", err)
		}
		if len(body) > maxRequestBytes {
			return errors.New("LazyMind request exceeds 32 MiB")
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, server+"/api/core"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Workflow-Contract-Version", "workflow.v1")
	for name, values := range headers {
		request.Header[name] = append([]string(nil), values...)
	}
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(responseBody) > maxResponseBytes {
		return errors.New("LazyMind response exceeds 64 MiB")
	}
	payload, apiErr := unwrap(response.StatusCode, responseBody)
	if apiErr != nil {
		return apiErr
	}
	if output == nil || len(payload) == 0 || string(payload) == "null" {
		return nil
	}
	if err := json.Unmarshal(payload, output); err != nil {
		return fmt.Errorf("decode LazyMind response: %w", err)
	}
	return nil
}

func unwrap(status int, body []byte) (json.RawMessage, error) {
	var value struct {
		OK     *bool           `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code      string         `json:"code"`
			Message   string         `json:"message"`
			Retryable bool           `json:"retryable"`
			Upstream  *UpstreamError `json:"upstream"`
		} `json:"error"`
		Code    *int            `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		return nil, &Error{StatusCode: status, Message: strings.TrimSpace(string(body))}
	}
	if value.OK != nil {
		if !*value.OK || status < 200 || status >= 300 {
			if value.Error != nil {
				return nil, &Error{StatusCode: status, Code: value.Error.Code, Message: value.Error.Message,
					Retryable: value.Error.Retryable, Upstream: value.Error.Upstream}
			}
			return nil, &Error{StatusCode: status, Message: http.StatusText(status)}
		}
		return value.Result, nil
	}
	if value.Code != nil {
		if *value.Code != 0 || status < 200 || status >= 300 {
			return nil, &Error{StatusCode: status, Code: fmt.Sprintf("CORE_%d", *value.Code), Message: value.Message}
		}
		return value.Data, nil
	}
	if status < 200 || status >= 300 {
		return nil, &Error{StatusCode: status, Message: http.StatusText(status)}
	}
	return append(json.RawMessage(nil), body...), nil
}

type authenticatedTransport struct {
	base        http.RoundTripper
	credentials *credentials.Store
}

func (t *authenticatedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	body, err := readRequestBody(request)
	if err != nil {
		return nil, err
	}
	token, err := t.credentials.AccessToken(request.Context())
	if err != nil {
		return nil, err
	}
	if err := t.validateEndpoint(request); err != nil {
		return nil, err
	}
	response, err := t.base.RoundTrip(cloneRequest(request, body, token))
	if err != nil || response.StatusCode != http.StatusUnauthorized {
		return response, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	_ = response.Body.Close()
	refreshed, err := t.credentials.ForceRefresh(request.Context(), token)
	if err != nil {
		return nil, err
	}
	if err := t.validateEndpoint(request); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(cloneRequest(request, body, refreshed))
}

func readRequestBody(request *http.Request) ([]byte, error) {
	if request.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, maxRequestBytes+1))
	_ = request.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(body) > maxRequestBytes {
		return nil, errors.New("LazyMind request exceeds 32 MiB")
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

func cloneRequest(request *http.Request, body []byte, token string) *http.Request {
	clone := request.Clone(request.Context())
	clone.Header = request.Header.Clone()
	clone.Header.Set("Authorization", "Bearer "+token)
	if provider := strings.ToLower(strings.TrimSpace(connectorconfig.Value("LAZYMIND_AGENT_PROVIDER"))); provider != "" {
		clone.Header.Set("X-LazyMind-Agent-Provider", provider)
	}
	externalRef := strings.TrimSpace(os.Getenv("LAZYMIND_EXTERNAL_REF"))
	conversationID := strings.TrimSpace(os.Getenv("LAZYMIND_CONVERSATION_ID"))
	if externalRef != "" {
		clone.Header.Set("X-LazyMind-External-Ref", externalRef)
	}
	if lease := strings.TrimSpace(os.Getenv("LAZYMIND_EXTERNAL_LEASE")); lease != "" {
		clone.Header.Set("X-LazyMind-External-Lease", lease)
	}
	if hostID := strings.TrimSpace(os.Getenv("LAZYMIND_EXTERNAL_HOST")); hostID != "" {
		clone.Header.Set("X-LazyMind-External-Host", hostID)
	}
	if conversationID != "" {
		clone.Header.Set("X-LazyMind-Conversation-Id", conversationID)
	}
	if invocation, ok := InvocationFromContext(request.Context()); ok {
		clone.Header.Set("X-LazyMind-Invocation-Id", invocation.ID)
		clone.Header.Set("X-LazyMind-Invocation-Client", invocation.ClientName)
		clone.Header.Set("X-LazyMind-Connector-Instance-Id", invocation.ConnectorInstanceID)
		if conversationID := strings.TrimSpace(invocation.ConversationID); conversationID != "" {
			clone.Header.Set("X-LazyMind-Invocation-Conversation-Id", conversationID)
		}
	}
	if body != nil {
		clone.Body = io.NopCloser(bytes.NewReader(body))
		clone.ContentLength = int64(len(body))
		clone.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	}
	return clone
}

// A session may still have an old URL when credentials are handed off. Never send
// the current credential to a server that is no longer configured, even on retry.
func (t *authenticatedTransport) validateEndpoint(request *http.Request) error {
	server, err := t.credentials.ServerURL(request.Context())
	if err != nil {
		return err
	}
	mcpURL, err := connectorconfig.URL("LAZYMIND_MCP_URL", server+"/api/core/mcp/capabilities/v1")
	if err != nil {
		return err
	}
	for _, raw := range []string{server, mcpURL} {
		u, err := url.Parse(raw)
		if err == nil && u.Scheme == request.URL.Scheme && u.Host == request.URL.Host {
			return nil
		}
	}
	return errors.New("LazyMind endpoint changed; reconnect before retrying this operation")
}
