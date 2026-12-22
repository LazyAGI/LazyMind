package chatagent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"lazymind/agentconnector/internal/coreapi"
	"lazymind/agentconnector/internal/executorpolicy"
)

type retryingCoreClient struct {
	mu     sync.Mutex
	inputs []map[string]any
	paths  []string
	fail   int
}

type countingRunner struct{ calls int }

type availableRunner struct{ countingRunner }

func (*availableRunner) Availability(context.Context) Availability { return Availability{Ready: true} }

type probingRunner struct {
	countingRunner
	probe func(context.Context) Availability
}

func (r *probingRunner) Availability(ctx context.Context) Availability {
	return r.probe(ctx)
}

type idleCore struct {
	lastSeen time.Time
	reports  []map[string]any
	maxGap   time.Duration
	offerRun bool
	terminal map[string]any
}

func (c *idleCore) DoJSON(ctx context.Context, _, path string, input, output any) error {
	if path == "/external-chat/runs/job:event" {
		c.terminal = input.(map[string]any)
		return nil
	}
	if path != "/external-chat/hosts/cursor/claim" {
		panic(path)
	}
	if !c.lastSeen.IsZero() {
		c.maxGap = max(c.maxGap, time.Since(c.lastSeen))
	}
	c.lastSeen = time.Now()
	c.reports = append(c.reports, input.(map[string]any))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second): // Core's idle long poll
		if c.offerRun && len(c.reports) == 2 {
			return json.Unmarshal([]byte(`{"run":{"run_id":"job","provider":"cursor","host_id":"host"}}`), output)
		}
		return nil
	}
}

func enabledCursorPolicy(t *testing.T) *executorpolicy.Store {
	t.Helper()
	policy, err := executorpolicy.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.SetEnabled("cursor", true); err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestIdleHostKeepsReportingDuringSlowProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core := &idleCore{}
		probes := 0
		policy := enabledCursorPolicy(t)
		runner := &probingRunner{probe: func(ctx context.Context) Availability {
			probes++
			if probes > 1 {
				select {
				case <-ctx.Done():
					return Availability{}
				case <-time.After(6 * time.Second):
				}
			}
			return Availability{Ready: true}
		}}
		host := &Host{api: core, provider: "cursor", id: "host", installed: true,
			policy: policy, runner: runner}
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		go func() {
			// Unrelated policy changes during a probe share its wait budget.
			time.Sleep(11800 * time.Millisecond)
			policy.InvalidateProbe("codex")
			time.Sleep(1800 * time.Millisecond)
			policy.InvalidateProbe("workbuddy")
		}()
		_ = host.Run(ctx)
		synctest.Wait()
		if probes < 2 || len(core.reports) < 3 || core.maxGap >= 15*time.Second {
			t.Fatalf("%d probes, %d reports, longest gap %s", probes, len(core.reports), core.maxGap)
		}
		for _, report := range core.reports {
			if report["ready"] != true || report["report_version"] != hostReportVersion {
				t.Fatalf("slow successful probe disrupted availability: %v", report)
			}
		}
	})
}

func TestIdleHostDiscardsBufferedSuccessAfterBindingChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := enabledCursorPolicy(t)
		core := &idleCore{}
		bindingChanged := false
		runner := &probingRunner{probe: func(context.Context) Availability {
			if bindingChanged {
				return Availability{Reason: "new executable is signed out"}
			}
			time.Sleep(6 * time.Second)
			return Availability{Ready: true}
		}}
		host := &Host{api: core, provider: "cursor", policy: policy, runner: runner, installed: true}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go host.Run(ctx)
		time.Sleep(7 * time.Second)
		synctest.Wait()
		if len(core.reports) != 1 || core.reports[0]["ready"] != false {
			t.Fatalf("unverified host: %v", core.reports)
		}
		bindingChanged = true
		policy.InvalidateProbe("cursor")
		synctest.Wait()
		if len(core.reports) != 2 || core.reports[1]["ready"] != false || core.reports[1]["unavailable_reason"] != "new executable is signed out" {
			t.Fatalf("stale probe after binding change: %v", core.reports)
		}
	})
}

func TestIdleHostChecksPendingProbeWhenClaimReturns(t *testing.T) {
	for _, test := range []struct {
		name       string
		probeDelay time.Duration
		wantCalls  int
		wantEvent  string
	}{
		{"already signed out", 6 * time.Second, 0, "failed"},
		{"still probing", time.Minute, 1, "completed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				core := &idleCore{offerRun: true}
				first := true
				runner := &probingRunner{probe: func(ctx context.Context) Availability {
					if first {
						first = false
						return Availability{Ready: true}
					}
					select {
					case <-ctx.Done():
						return Availability{}
					case <-time.After(test.probeDelay):
						return Availability{Reason: "not signed in"}
					}
				}}
				host := &Host{api: core, provider: "cursor", id: "host", installed: true,
					policy: newTogglePolicy(true), runner: runner}
				ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
				defer cancel()
				_ = host.Run(ctx)
				if runner.calls != test.wantCalls || core.terminal["type"] != test.wantEvent {
					t.Fatalf("calls=%d, terminal=%v", runner.calls, core.terminal)
				}
			})
		})
	}
}

func TestIdleHostOnlyToleratesOneTimeoutAfterSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := newTogglePolicy(true)
		var result Availability
		runner := &probingRunner{probe: func(context.Context) Availability { return result }}
		host := &Host{policy: policy, runner: runner, installed: true}
		ready := Availability{Ready: true}
		timeout := Availability{TimedOut: true, Reason: "status check failed"}
		signedOut := Availability{Reason: "not signed in"}
		for i, step := range []struct{ probe, want Availability }{
			{timeout, timeout}, {ready, ready}, {timeout, ready}, {timeout, timeout},
			{ready, ready}, {timeout, ready}, {signedOut, signedOut}, {timeout, timeout},
		} {
			result = step.probe
			host.refreshAvailability(t.Context())
			if host.ready != step.want.Ready || host.unavailableReason != step.want.Reason {
				t.Fatalf("step %d: report=%v, want %+v", i, host.availabilityReport(), step.want)
			}
		}
	})
}

func TestIdleHostBoundsStaleReadinessAndCancelsSlowProbeOnDisable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := newTogglePolicy(true)
		probes := 0
		canceled := false
		runner := &probingRunner{probe: func(ctx context.Context) Availability {
			probes++
			if probes > 1 {
				<-ctx.Done()
				canceled = true
			}
			return Availability{Ready: true}
		}}
		core := &idleCore{}
		host := &Host{api: core, provider: "cursor", policy: policy, runner: runner, installed: true}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go host.Run(ctx)
		time.Sleep(75 * time.Second)
		synctest.Wait()
		last := core.reports[len(core.reports)-1]
		if last["ready"] != false || last["unavailable_reason"] == "" || probes != 2 || core.maxGap >= 15*time.Second {
			t.Fatalf("stuck probe: probes=%d gap=%s last=%v", probes, core.maxGap, last)
		}
		policy.setEnabled(false)
		synctest.Wait()
		last = core.reports[len(core.reports)-1]
		if !canceled || last["ready"] != false || last["unavailable_reason"] != executionDisabledReason {
			t.Fatalf("disabled: canceled=%v last=%v", canceled, last)
		}
	})
}

type togglePolicy struct {
	mu      sync.Mutex
	enabled bool
	changed chan struct{}
}

func (*togglePolicy) ProbeRevision(string) uint64 { return 0 }

func newTogglePolicy(enabled bool) *togglePolicy {
	return &togglePolicy{enabled: enabled, changed: make(chan struct{})}
}

func (p *togglePolicy) Enabled(string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enabled, nil
}

func (p *togglePolicy) Changes() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changed
}

func (p *togglePolicy) setEnabled(enabled bool) {
	p.mu.Lock()
	p.enabled = enabled
	close(p.changed)
	p.changed = make(chan struct{})
	p.mu.Unlock()
}

type catalogRunner struct{ countingRunner }

func (catalogRunner) Sessions(context.Context) ([]NativeSession, error) {
	return []NativeSession{{
		ThreadID: "thread-1", ProjectKey: "project-1", ProjectName: "LazyRAG",
		DisplayName: "真实会话",
		Turns:       []NativeTurn{{ID: "turn-1", User: "问题", Assistant: "回答"}},
	}}, nil
}

type privacyCatalogRunner struct {
	countingRunner
	calls int
}

func (runner *privacyCatalogRunner) Sessions(context.Context) ([]NativeSession, error) {
	runner.calls++
	return catalogRunner{}.Sessions(context.Background())
}

type blockingCoreClient struct{}

type permanentFailureCoreClient struct{ calls int }

type claimBlockingCoreClient struct{ started chan struct{} }

type pendingMirrorCoreClient struct {
	paths  []string
	inputs []map[string]any
	reject int
}

func (r *countingRunner) Run(context.Context, Run, func(Event) error) error {
	r.calls++
	return nil
}

func (blockingCoreClient) DoJSON(ctx context.Context, _, _ string, _, _ any) error {
	<-ctx.Done()
	return ctx.Err()
}

func (client *permanentFailureCoreClient) DoJSON(context.Context, string, string, any, any) error {
	client.calls++
	return &coreapi.Error{StatusCode: 409, Message: "conflict"}
}

func (c claimBlockingCoreClient) DoJSON(ctx context.Context, _, _ string, _, _ any) error {
	close(c.started)
	<-ctx.Done()
	return ctx.Err()
}

func (c *pendingMirrorCoreClient) DoJSON(_ context.Context, _, path string, input, output any) error {
	c.paths = append(c.paths, path)
	request := input.(map[string]any)
	c.inputs = append(c.inputs, request)
	if response, ok := output.(*syncSessionCatalogResponse); ok {
		response.Updated = len(request["sessions"].([]NativeSession)) - c.reject
		response.Rejected = c.reject
	}
	return nil
}

func (c *retryingCoreClient) DoJSON(_ context.Context, _, path string, input, output any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	copyInput := make(map[string]any, len(input.(map[string]any)))
	for key, value := range input.(map[string]any) {
		copyInput[key] = value
	}
	c.inputs = append(c.inputs, copyInput)
	c.paths = append(c.paths, path)
	if len(c.inputs) <= c.fail {
		return errors.New("response was lost")
	}
	if response, ok := output.(*syncSessionCatalogResponse); ok {
		response.Updated = len(copyInput["sessions"].([]NativeSession))
	}
	return nil
}

func TestHostSynchronizesProviderNativeSessions(t *testing.T) {
	client := &retryingCoreClient{}
	host := &Host{api: client, runner: &catalogRunner{}, provider: "codex", id: "host-1"}
	if !host.syncSessionCatalog(context.Background()) {
		t.Fatal("session catalog sync failed")
	}
	if len(client.paths) != 1 || client.paths[0] != "/external-chat/providers/codex/sessions:sync" {
		t.Fatalf("paths=%#v", client.paths)
	}
	sessions, ok := client.inputs[0]["sessions"].([]NativeSession)
	if !ok || len(sessions) != 1 || sessions[0].ProjectName != "LazyRAG" || len(sessions[0].Turns) != 1 {
		t.Fatalf("sessions=%#v", client.inputs[0]["sessions"])
	}
	if client.inputs[0]["host_id"] != "host-1" {
		t.Fatalf("host identity=%#v", client.inputs[0])
	}
}

func TestHostDoesNotReadNativeSessionsUntilExecutorIsEnabled(t *testing.T) {
	client := &retryingCoreClient{}
	runner := &privacyCatalogRunner{}
	policy := newTogglePolicy(false)
	host := &Host{
		api: client, runner: runner, policy: policy, provider: "codex", id: "host-1",
	}
	if !host.syncSessionCatalog(context.Background()) {
		t.Fatal("disabled catalog reset failed")
	}
	if runner.calls != 0 {
		t.Fatalf("disabled executor read native sessions %d times", runner.calls)
	}
	if len(client.inputs) != 1 || client.inputs[0]["reset"] != true ||
		client.inputs[0]["session_access_enabled"] != false || len(client.inputs[0]["sessions"].([]NativeSession)) != 0 {
		t.Fatalf("disabled sync payload=%#v", client.inputs)
	}

	policy.setEnabled(true)
	if !host.syncSessionCatalog(context.Background()) {
		t.Fatal("enabled catalog sync failed")
	}
	if runner.calls != 1 {
		t.Fatalf("enabled executor read native sessions %d times", runner.calls)
	}
}

func TestHostDoesNotAcceptPartialNativeCatalogImport(t *testing.T) {
	client := &pendingMirrorCoreClient{reject: 1}
	host := &Host{api: client, runner: &catalogRunner{}, provider: "cursor", id: "host-1"}
	if host.syncSessionCatalog(context.Background()) {
		t.Fatal("partial native catalog import was accepted")
	}
}

func TestHostEventRetryKeepsIdempotencyAndLeaseTokens(t *testing.T) {
	client := &retryingCoreClient{fail: 1}
	host := &Host{api: client, id: "host-1"}
	run := Run{RunID: "run-1", LeaseToken: "lease-1"}
	if err := host.sendEvent(context.Background(), run, Event{Type: "message", Text: "answer"}); err != nil {
		t.Fatalf("send event: %v", err)
	}
	if len(client.inputs) != 2 {
		t.Fatalf("attempts=%d, want 2", len(client.inputs))
	}
	first, second := client.inputs[0], client.inputs[1]
	if first["event_id"] == "" || first["event_id"] != second["event_id"] {
		t.Fatalf("event retry changed id: %#v %#v", first, second)
	}
	if first["lease_token"] != run.LeaseToken || first["host_id"] != host.id {
		t.Fatalf("event lost lease ownership: %#v", first)
	}
}

func TestHostDoesNotRetryPermanentEventRejection(t *testing.T) {
	client := &permanentFailureCoreClient{}
	host := &Host{api: client, id: "host-1"}
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	if err := host.sendEvent(ctx, Run{RunID: "run-1", LeaseToken: "lease-1"}, Event{
		Type: "thread_started", ProviderThreadID: "thread-1",
	}); err == nil {
		t.Fatal("permanent event rejection was ignored")
	}
	if client.calls != 1 {
		t.Fatalf("permanent event attempts=%d, want 1", client.calls)
	}
}

func TestHostUploadsAttachmentWithoutExposingItsLocalPath(t *testing.T) {
	client := &retryingCoreClient{}
	host := &Host{api: client, id: "host-1"}
	run := Run{RunID: "run-1", LeaseToken: "lease-1"}
	path := filepath.Join(t.TempDir(), "generated.png")
	content := []byte("image-content")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.sendEvent(context.Background(), run, Event{
		Type: "attachment", Attachment: &Attachment{
			Path: path, Filename: "generated.png", MediaType: "image/png",
		},
	}); err != nil {
		t.Fatalf("send attachment: %v", err)
	}
	if len(client.inputs) != 1 || client.paths[0] != "/external-chat/runs/run-1:attachment" {
		t.Fatalf("attachment requests: paths=%#v inputs=%#v", client.paths, client.inputs)
	}
	input := client.inputs[0]
	if input["path"] != nil || input["filename"] != "generated.png" || input["media_type"] != "image/png" ||
		input["content_base64"] != base64.StdEncoding.EncodeToString(content) {
		t.Fatalf("attachment payload=%#v", input)
	}
}

func TestHostTerminalEventRetriesForTheDeliveryWindow(t *testing.T) {
	client := &retryingCoreClient{fail: 4}
	host := &Host{api: client, id: "host-1"}
	run := Run{RunID: "run-1", LeaseToken: "lease-1"}
	if err := host.sendTerminalEvent(context.Background(), run, Event{Type: "completed"}); err != nil {
		t.Fatalf("send terminal event: %v", err)
	}
	if len(client.inputs) != 5 {
		t.Fatalf("attempts=%d, want 5", len(client.inputs))
	}
	firstID := client.inputs[0]["event_id"]
	for _, input := range client.inputs[1:] {
		if input["event_id"] != firstID {
			t.Fatalf("terminal retry changed event id: %#v", client.inputs)
		}
	}
}

func TestHostFinalizesDurableProviderCheckpointWithoutRunningAgentAgain(t *testing.T) {
	client := &retryingCoreClient{}
	runner := &countingRunner{}
	host := &Host{api: client, runner: runner, id: "host-2"}
	host.execute(context.Background(), Run{
		RunID: "run-1", Action: "finalize", HostID: "host-2", LeaseToken: "lease-2",
	})
	if runner.calls != 0 {
		t.Fatalf("provider runner called %d times", runner.calls)
	}
	if len(client.inputs) != 1 || client.inputs[0]["type"] != "completed" ||
		client.inputs[0]["host_id"] != "host-2" || client.inputs[0]["lease_token"] != "lease-2" {
		t.Fatalf("unexpected finalization event: %#v", client.inputs)
	}
}

func TestHostBoundsBlockedCoreRequestByOperationTimeout(t *testing.T) {
	host := &Host{api: blockingCoreClient{}}
	started := time.Now()
	err := host.doJSON(context.Background(), 20*time.Millisecond, "POST", "/blocked", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked request error=%v, want deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("blocked request exceeded its operation timeout: %s", elapsed)
	}
}

func TestHostPolicyOverridesProviderAvailability(t *testing.T) {
	policy := newTogglePolicy(false)
	host := &Host{runner: &availableRunner{}, provider: "codex", policy: policy}
	host.refreshAvailability(t.Context())
	if host.ready || host.unavailableReason != executionDisabledReason {
		t.Fatalf("disabled host ready=%v reason=%q", host.ready, host.unavailableReason)
	}
	policy.setEnabled(true)
	host.refreshAvailability(t.Context())
	if !host.ready || host.unavailableReason != "" {
		t.Fatalf("enabled host ready=%v reason=%q", host.ready, host.unavailableReason)
	}
}

func TestHostPolicyChangeCancelsOutstandingClaim(t *testing.T) {
	policy := newTogglePolicy(true)
	client := claimBlockingCoreClient{started: make(chan struct{})}
	host := &Host{api: client, provider: "cursor", policy: policy}
	result := make(chan struct {
		err     error
		changed bool
	}, 1)
	go func() {
		err, changed := host.claim(context.Background(), policy.Changes(), "/claim", map[string]any{}, &struct{}{})
		result <- struct {
			err     error
			changed bool
		}{err: err, changed: changed}
	}()
	<-client.started
	policy.setEnabled(false)
	select {
	case outcome := <-result:
		if !outcome.changed || !errors.Is(outcome.err, context.Canceled) {
			t.Fatalf("claim err=%v changed=%v", outcome.err, outcome.changed)
		}
	case <-time.After(time.Second):
		t.Fatal("policy change did not cancel claim")
	}
}

func TestHostObservesPolicyChangeBetweenSubscriptionAndClaim(t *testing.T) {
	policy := newTogglePolicy(true)
	changes := policy.Changes()
	policy.setEnabled(false)
	client := claimBlockingCoreClient{started: make(chan struct{})}
	host := &Host{api: client, provider: "codex", policy: policy}
	host.refreshAvailability(t.Context())
	err, changed := host.claim(context.Background(), changes, "/claim", map[string]any{}, &struct{}{})
	if !changed || !errors.Is(err, context.Canceled) || host.ready {
		t.Fatalf("claim err=%v changed=%v ready=%v", err, changed, host.ready)
	}
}

func TestHeartbeatFailureWindowStaysBelowCoreLease(t *testing.T) {
	const coreLeaseDuration = 30 * time.Second
	if heartbeatRequestTimeout >= leaseLossGrace {
		t.Fatalf("heartbeat request timeout %s must be shorter than loss grace %s", heartbeatRequestTimeout, leaseLossGrace)
	}
	if leaseLossGrace+heartbeatRequestTimeout >= coreLeaseDuration {
		t.Fatalf("heartbeat failure window %s must be shorter than Core lease %s", leaseLossGrace+heartbeatRequestTimeout, coreLeaseDuration)
	}
}
