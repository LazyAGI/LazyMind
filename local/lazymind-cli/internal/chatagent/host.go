package chatagent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/coreapi"
)

const (
	heartbeatInterval = 2 * time.Second
	// Leave room for Core's 10s long poll within its 15s host TTL.
	idleProbeWait            = 2 * time.Second
	availabilityMaxAge       = time.Minute
	claimRequestTimeout      = 15 * time.Second
	heartbeatRequestTimeout  = 5 * time.Second
	eventRequestTimeout      = 5 * time.Second
	attachmentRequestTimeout = 30 * time.Second
	maxAttachmentBytes       = 20 << 20
	leaseLossGrace           = 20 * time.Second
	eventRetryDelay          = 200 * time.Millisecond
	terminalTimeout          = 10 * time.Second
	sessionCatalogInterval   = time.Minute
	executionDisabledReason  = "Disabled in LazyMind settings"
	// Distinguishes availability from legacy Bridges that share this Host ID.
	hostReportVersion = 1
)

type Run struct {
	RunID            string `json:"run_id"`
	ConversationID   string `json:"conversation_id"`
	HistoryID        string `json:"history_id"`
	Provider         string `json:"provider"`
	ProviderThreadID string `json:"provider_thread_id,omitempty"`
	Action           string `json:"action"`
	Prompt           string `json:"prompt"`
	Query            string `json:"query"`
	LeaseToken       string `json:"lease_token"`
	HostID           string `json:"host_id"`
}

type Event struct {
	Type             string      `json:"type"`
	Text             string      `json:"text,omitempty"`
	ProviderThreadID string      `json:"provider_thread_id,omitempty"`
	Error            string      `json:"error,omitempty"`
	Attachment       *Attachment `json:"-"`
}

// Attachment is a Host-local file result. Its path never crosses the Host/Core
// boundary; sendEvent transfers only the file content and display metadata.
type Attachment struct {
	Path      string
	Filename  string
	MediaType string
}

type Runner interface {
	Run(context.Context, Run, func(Event) error) error
}

type Availability struct {
	Ready    bool
	Reason   string
	TimedOut bool
}

type availabilityReporter interface {
	Availability(context.Context) Availability
}

type ExecutionPolicy interface {
	Enabled(provider string) (bool, error)
	Changes() <-chan struct{}
	ProbeRevision(provider string) uint64
}

type NativeSession struct {
	ExecutionHostID string       `json:"execution_host_id,omitempty"`
	ThreadID        string       `json:"thread_id"`
	ProjectKey      string       `json:"project_key"`
	ProjectName     string       `json:"project_name"`
	DisplayName     string       `json:"display_name"`
	NativeUpdated   time.Time    `json:"native_updated_at"`
	TurnCount       int          `json:"turn_count"`
	Turns           []NativeTurn `json:"turns,omitempty"`
}

type NativeTurn struct {
	ID        string        `json:"turn_id"`
	User      string        `json:"user"`
	Assistant string        `json:"assistant"`
	CreatedAt time.Time     `json:"created_at"`
	Managed   bool          `json:"managed,omitempty"`
	Images    []NativeImage `json:"images,omitempty"`
}

type NativeImage struct {
	Name   string `json:"name"`
	Base64 string `json:"base64"`
}

type syncSessionCatalogResponse struct {
	Updated  int `json:"updated"`
	Rejected int `json:"rejected"`
}

type SessionCatalog interface {
	Sessions(context.Context) ([]NativeSession, error)
}

type coreClient interface {
	DoJSON(context.Context, string, string, any, any) error
}

type Host struct {
	api               coreClient
	runner            Runner
	provider          string
	id                string
	installed         bool
	ready             bool
	unavailableReason string
	lastReady         time.Time
	missedProbe       bool
	probeRevision     uint64
	probe             <-chan Availability
	cancelProbe       context.CancelFunc
	policy            ExecutionPolicy
	catalogMu         sync.Mutex
}

func NewHost(api coreClient, runner Runner, policy ExecutionPolicy, provider string) (*Host, error) {
	if api == nil || runner == nil || policy == nil {
		return nil, errors.New("Core client, Agent runner, and execution policy are required")
	}
	id, provider, err := newHostIdentity(provider)
	if err != nil {
		return nil, err
	}
	return &Host{
		api: api, runner: runner, policy: policy, provider: provider, id: id,
		installed: true,
	}, nil
}

func newHostIdentity(provider string) (string, string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return "", "", errors.New("Agent provider is required")
	}
	id, err := agentexec.PersistentHostID()
	return id, provider, err
}

// NewUnavailableHost reports process discovery failures to Core without ever
// claiming a Chat run. This keeps installation knowledge in the local ACL.
func NewUnavailableHost(api coreClient, policy ExecutionPolicy, provider string, reason error) (*Host, error) {
	if api == nil || policy == nil || reason == nil {
		return nil, errors.New("Core client, execution policy, and unavailability reason are required")
	}
	id, provider, err := newHostIdentity(provider)
	if err != nil {
		return nil, err
	}
	return &Host{
		api: api, policy: policy, provider: provider, id: id, unavailableReason: reason.Error(),
	}, nil
}

func (h *Host) Run(ctx context.Context) error {
	defer h.stopProbe()
	catalogCtx, cancelCatalog := context.WithCancel(ctx)
	catalogDone := make(chan struct{})
	go func() {
		defer close(catalogDone)
		h.runSessionCatalog(catalogCtx)
	}()
	defer func() {
		cancelCatalog()
		<-catalogDone
	}()
	for ctx.Err() == nil {
		policyChanges := h.refreshAvailability(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-policyChanges:
			continue
		default:
		}
		var response struct {
			Run *Run `json:"run"`
		}
		path := "/external-chat/hosts/" + url.PathEscape(h.provider) + "/claim"
		err, policyChanged := h.claim(ctx, policyChanges, path, h.availabilityReport(), &response)
		if err != nil {
			if policyChanged {
				continue
			}
			if !waitRetry(ctx) {
				return ctx.Err()
			}
			continue
		}
		if response.Run == nil {
			continue
		}
		if response.Run.HostID != h.id || response.Run.Provider != h.provider {
			// Core is authoritative for both values. Never execute a claimed
			// capability addressed to another Host or provider adapter.
			continue
		}
		if h.runner == nil {
			continue
		}
		h.invalidateStaleProbe()
		// A probe can finish while Core is holding the claim. Honor a
		// definitive failure before starting work on cached readiness.
		select {
		case result := <-h.probe:
			h.applyProbe(result)
		default:
			h.stopProbe()
		}
		if response.Run.Action != "finalize" {
			message := h.executionPolicyIssue()
			if message == "" && !h.ready {
				message = h.unavailableReason
			}
			if message != "" {
				_ = h.sendTerminalEvent(ctx, *response.Run, Event{Type: "failed", Error: message})
				continue
			}
		}
		h.execute(ctx, *response.Run)
		h.syncSessionCatalog(ctx)
	}
	return ctx.Err()
}

func (h *Host) availabilityReport() map[string]any {
	return map[string]any{
		"host_id": h.id, "installed": h.installed, "ready": h.ready,
		"unavailable_reason": h.unavailableReason, "report_version": hostReportVersion,
	}
}

func (h *Host) stopProbe() {
	if h.probe != nil {
		// The buffered result can be discarded without blocking a run's
		// first heartbeat on an external command shutting down.
		h.cancelProbe()
		h.probe = nil
	}
}

func (h *Host) applyProbe(result Availability) {
	h.stopProbe()
	if result.TimedOut && h.ready && !h.missedProbe && time.Since(h.lastReady) < availabilityMaxAge {
		h.missedProbe = true
		return
	}
	h.ready, h.unavailableReason = result.Ready, result.Reason
	if h.ready {
		h.lastReady, h.missedProbe = time.Now(), false
	}
}

func (h *Host) invalidateStaleProbe() {
	if revision := h.policy.ProbeRevision(h.provider); revision != h.probeRevision {
		h.stopProbe()
		h.probeRevision = revision
		h.ready, h.unavailableReason = false, "Checking Agent CLI status"
	}
}

func (h *Host) refreshAvailability(ctx context.Context) <-chan struct{} {
	// Rechecks can wake all providers repeatedly. Keep a single wait budget
	// between claims, even when login or binding changes require a new probe.
	wait := time.After(idleProbeWait)
	for {
		changes := h.policy.Changes()
		if h.runner == nil {
			h.ready = false
			return changes
		}
		h.invalidateStaleProbe()
		if issue := h.executionPolicyIssue(); issue != "" {
			h.stopProbe()
			h.ready, h.unavailableReason = false, issue
			return changes
		}
		status, ok := h.runner.(availabilityReporter)
		if !ok {
			h.ready, h.unavailableReason = true, ""
			return changes
		}
		// Only the host loop publishes results. One slow probe can span
		// multiple claims without running duplicate commands.
		if h.probe == nil {
			probeCtx, cancel := context.WithCancel(ctx)
			result := make(chan Availability, 1)
			h.probe, h.cancelProbe = result, cancel
			go func() { result <- status.Availability(probeCtx) }()
		}
		select {
		case <-ctx.Done():
		case <-changes:
			continue
		case result := <-h.probe:
			h.applyProbe(result)
		case <-wait:
			if h.ready && time.Since(h.lastReady) >= availabilityMaxAge {
				h.ready, h.unavailableReason = false, "Agent CLI status check timed out"
			}
			if !h.ready && h.unavailableReason == "" {
				h.unavailableReason = "Checking Agent CLI status"
			}
		}
		return changes
	}
}

func (h *Host) executionPolicyIssue() string {
	enabled, err := h.policy.Enabled(h.provider)
	if err != nil {
		return "Read LazyMind execution policy: " + err.Error()
	}
	if !enabled {
		return executionDisabledReason
	}
	return ""
}

func (h *Host) claim(ctx context.Context, policyChanges <-chan struct{}, path string, input, output any) (error, bool) {
	requestCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	changed := make(chan struct{}, 1)
	go func(policyChanges <-chan struct{}) {
		select {
		case <-policyChanges:
			changed <- struct{}{}
			cancel()
		case <-done:
		case <-ctx.Done():
		}
	}(policyChanges)
	err := h.doJSON(requestCtx, claimRequestTimeout, http.MethodPost, path, input, output)
	close(done)
	cancel()
	select {
	case <-changed:
		return err, true
	default:
		return err, false
	}
}

func (h *Host) runSessionCatalog(ctx context.Context) {
	if _, ok := h.runner.(SessionCatalog); !ok {
		return
	}
	h.runFullSessionCatalog(ctx)
}

func (h *Host) runFullSessionCatalog(ctx context.Context) {
	delay := time.Duration(0)
	for ctx.Err() == nil {
		if delay > 0 {
			timer := time.NewTimer(delay)
			var policyChanges <-chan struct{}
			if h.policy != nil {
				policyChanges = h.policy.Changes()
			}
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-policyChanges:
				timer.Stop()
			case <-timer.C:
			}
		}
		if h.syncSessionCatalog(ctx) {
			delay = sessionCatalogInterval
		} else {
			delay = 10 * time.Second
		}
	}
}

func (h *Host) syncSessionCatalog(ctx context.Context) bool {
	h.catalogMu.Lock()
	defer h.catalogMu.Unlock()
	catalog, ok := h.runner.(SessionCatalog)
	if !ok {
		return true
	}
	enabled, err := h.sessionCatalogEnabled()
	if err != nil {
		return false
	}
	if !enabled {
		return h.syncSessionBatches(ctx, nil, false)
	}
	sessions, err := catalog.Sessions(ctx)
	if err != nil {
		return false
	}
	enabled, err = h.sessionCatalogEnabled()
	if err != nil {
		return false
	}
	if !enabled {
		return h.syncSessionBatches(ctx, nil, false)
	}
	return h.syncSessionBatches(ctx, sessions, true)
}

func (h *Host) sessionCatalogEnabled() (bool, error) {
	if h.policy == nil {
		return true, nil
	}
	return h.policy.Enabled(h.provider)
}

func (h *Host) syncSessionBatches(ctx context.Context, sessions []NativeSession, sessionAccessEnabled bool) bool {
	batches := sessionCatalogBatches(sessions)
	for index, batch := range batches {
		requestCtx, cancel := context.WithTimeout(ctx, claimRequestTimeout)
		var response syncSessionCatalogResponse
		err := h.api.DoJSON(requestCtx, http.MethodPost, "/external-chat/providers/"+url.PathEscape(h.provider)+"/sessions:sync", map[string]any{
			"host_id": h.id, "sessions": batch, "reset": index == 0,
			"session_access_enabled": sessionAccessEnabled,
		}, &response)
		cancel()
		if err != nil || response.Updated != len(batch) || response.Rejected != 0 {
			return false
		}
	}
	return true
}

func sessionCatalogBatches(sessions []NativeSession) [][]NativeSession {
	const maxBatchBytes = 8 << 20
	if len(sessions) == 0 {
		return [][]NativeSession{{}}
	}
	expanded := make([]NativeSession, 0, len(sessions))
	for _, session := range sessions {
		if session.TurnCount == 0 {
			session.TurnCount = len(session.Turns)
		}
		encoded, _ := json.Marshal(session)
		if len(encoded) <= maxBatchBytes || len(session.Turns) < 2 {
			expanded = append(expanded, session)
			continue
		}
		base := session
		base.Turns = nil
		chunk := base
		for _, turn := range session.Turns {
			candidate := chunk
			candidate.Turns = append(append([]NativeTurn(nil), chunk.Turns...), turn)
			body, _ := json.Marshal(candidate)
			if len(chunk.Turns) > 0 && len(body) > maxBatchBytes {
				expanded = append(expanded, chunk)
				chunk = base
			}
			chunk.Turns = append(chunk.Turns, turn)
		}
		if len(chunk.Turns) > 0 {
			expanded = append(expanded, chunk)
		}
	}
	batches := make([][]NativeSession, 0, len(expanded)/100+1)
	batch := make([]NativeSession, 0, 100)
	batchBytes := 0
	for _, session := range expanded {
		encoded, _ := json.Marshal(session)
		if len(batch) > 0 && (len(batch) >= 250 || batchBytes+len(encoded) > maxBatchBytes) {
			batches = append(batches, batch)
			batch = make([]NativeSession, 0, 100)
			batchBytes = 0
		}
		batch = append(batch, session)
		batchBytes += len(encoded)
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}

func (h *Host) execute(parent context.Context, run Run) {
	if run.Action == "finalize" {
		_ = h.sendTerminalEvent(parent, run, Event{Type: "completed"})
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		lastLeaseConfirmation := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Reuse the last CLI probe so a slow executable cannot delay lease renewal.
				report := h.availabilityReport()
				report["lease_token"] = run.LeaseToken
				if issue := h.executionPolicyIssue(); issue != "" {
					report["ready"], report["unavailable_reason"] = false, issue
				}
				var response struct {
					StopRequested bool `json:"stop_requested"`
				}
				path := "/external-chat/runs/" + url.PathEscape(run.RunID) + ":heartbeat"
				if err := h.doJSON(ctx, heartbeatRequestTimeout, http.MethodPost, path, report, &response); err != nil {
					// Core may be restarting. Continue only inside a window that is
					// strictly shorter than Core's 30-second lease, so another Host
					// can never claim while this process is still executing.
					if time.Since(lastLeaseConfirmation) >= leaseLossGrace {
						cancel()
						return
					}
					continue
				}
				lastLeaseConfirmation = time.Now()
				if response.StopRequested {
					cancel()
					return
				}
			}
		}
	}()
	emit := func(event Event) error {
		return h.sendEvent(ctx, run, event)
	}
	err := h.runner.Run(ctx, run, emit)
	if parent.Err() != nil || errors.Is(err, context.Canceled) {
		cancel()
		<-done
		return
	}
	terminal := Event{Type: "completed"}
	if err != nil {
		terminal = Event{Type: "failed", Error: err.Error()}
	}
	// Keep the heartbeat active until Core durably accepts the terminal event.
	// A transient response loss must not leave a completed provider turn stuck
	// in running state or expose its lease to another Host.
	_ = h.sendTerminalEvent(parent, run, terminal)
	cancel()
	<-done
}

func (h *Host) sendEvent(ctx context.Context, run Run, event Event) error {
	return h.sendEventWithRetry(ctx, run, event, 0)
}

func (h *Host) doJSON(ctx context.Context, timeout time.Duration, method, path string, input, output any) error {
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return h.api.DoJSON(requestCtx, method, path, input, output)
}

func (h *Host) sendEventWithRetry(ctx context.Context, run Run, event Event, maxAttempts int) error {
	eventID, err := newEventID()
	if err != nil {
		return err
	}
	if event.Type == "attachment" {
		return h.sendAttachmentWithRetry(ctx, run, eventID, event.Attachment, maxAttempts)
	}
	path := "/external-chat/runs/" + url.PathEscape(run.RunID) + ":event"
	input := map[string]any{
		"host_id": h.id, "lease_token": run.LeaseToken,
		"event_id": eventID, "type": event.Type,
	}
	if event.Text != "" {
		input["text"] = event.Text
	}
	if event.ProviderThreadID != "" {
		input["provider_thread_id"] = event.ProviderThreadID
	}
	if event.Error != "" {
		input["error"] = event.Error
	}
	for attempt := 0; maxAttempts <= 0 || attempt < maxAttempts; attempt++ {
		if err = h.doJSON(ctx, eventRequestTimeout, http.MethodPost, path, input, nil); err == nil {
			return nil
		}
		if !retryableEventError(err) {
			break
		}
		if maxAttempts > 0 && attempt+1 >= maxAttempts {
			break
		}
		if !waitEventRetry(ctx) {
			break
		}
	}
	return err
}

func (h *Host) sendAttachmentWithRetry(
	ctx context.Context,
	run Run,
	eventID string,
	attachment *Attachment,
	maxAttempts int,
) error {
	if attachment == nil {
		return errors.New("external Agent attachment is required")
	}
	filename := strings.TrimSpace(attachment.Filename)
	if filename == "" || filename == "." || filename == ".." || filepath.Base(filename) != filename {
		return errors.New("external Agent attachment filename is invalid")
	}
	file, err := os.Open(attachment.Path)
	if err != nil {
		return fmt.Errorf("open external Agent attachment: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("external Agent attachment must be a regular file")
	}
	if info.Size() > maxAttachmentBytes {
		return fmt.Errorf("external Agent attachment exceeds %d bytes", maxAttachmentBytes)
	}
	content, err := io.ReadAll(io.LimitReader(file, maxAttachmentBytes+1))
	if err != nil {
		return fmt.Errorf("read external Agent attachment: %w", err)
	}
	if len(content) > maxAttachmentBytes {
		return fmt.Errorf("external Agent attachment exceeds %d bytes", maxAttachmentBytes)
	}
	path := "/external-chat/runs/" + url.PathEscape(run.RunID) + ":attachment"
	input := map[string]any{
		"host_id": h.id, "lease_token": run.LeaseToken, "event_id": eventID,
		"filename": filename, "media_type": strings.TrimSpace(attachment.MediaType),
		"content_base64": base64.StdEncoding.EncodeToString(content),
	}
	for attempt := 0; maxAttempts <= 0 || attempt < maxAttempts; attempt++ {
		if err = h.doJSON(ctx, attachmentRequestTimeout, http.MethodPost, path, input, nil); err == nil {
			return nil
		}
		if !retryableEventError(err) {
			break
		}
		if maxAttempts > 0 && attempt+1 >= maxAttempts {
			break
		}
		if !waitEventRetry(ctx) {
			break
		}
	}
	return err
}

func retryableEventError(err error) bool {
	var apiErr *coreapi.Error
	if !errors.As(err, &apiErr) {
		return true
	}
	return apiErr.Retryable || apiErr.StatusCode == http.StatusRequestTimeout ||
		apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= http.StatusInternalServerError
}

func (h *Host) sendTerminalEvent(parent context.Context, run Run, event Event) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), terminalTimeout)
	defer cancel()
	return h.sendEventWithRetry(ctx, run, event, 0)
}

func newEventID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "evt-" + hex.EncodeToString(value), nil
}

func waitEventRetry(ctx context.Context) bool {
	timer := time.NewTimer(eventRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func waitRetry(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (h *Host) String() string { return fmt.Sprintf("%s/%s", h.provider, h.id) }
