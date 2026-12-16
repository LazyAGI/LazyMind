package assistantbridge

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lazymind/agentconnector/internal/adapters/codex"
	cursoradapter "lazymind/agentconnector/internal/adapters/cursor"
	"lazymind/agentconnector/internal/adapters/mcpclient"
	workbuddyadapter "lazymind/agentconnector/internal/adapters/workbuddy"
	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/codexhost"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/executorpolicy"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/mcpbridge"
	"lazymind/agentconnector/internal/workbuddyhost"
)

const (
	DefaultAddress       = "127.0.0.1:19091"
	agentLoginTimeout    = 2 * time.Minute
	bridgeProbeTimeout   = 5 * time.Second
	clientPlatformHeader = "X-LazyMind-Client-Platform"
	platformMismatchCode = "platform_mismatch"
)

type Server struct {
	codexRecovery       codexRecoveryBroker
	workbuddyIdentities workbuddyhost.Broker
	workflowLogsMu      sync.Mutex // Lets workflow polls proceed while agent actions wait for readiness.
	workflowLogs        map[string]*pendingWorkflowLog
	address             string
	bridge              *mcpbridge.Bridge
	executorProbe       bridgeProber
	store               *credentials.Store
	policy              *executorpolicy.Store
	mu                  sync.Mutex
	stop                context.CancelFunc
	scope               string
	desktopOrigin       string
	origin              string
	token               string
	instanceID          string
	buildID             string
	deploymentID        string
	owner               string
	ready               atomic.Bool
	loginMu             sync.Mutex
	logins              map[string]agentLogin
	loginID             uint64

	loginOverride func(context.Context, string) error
}

type agentLogin struct {
	id     uint64
	cancel context.CancelFunc
	status agentintegration.LoginStatus
}

func New(address string, bridge *mcpbridge.Bridge, store *credentials.Store, policy *executorpolicy.Store) (*Server, error) {
	if bridge == nil || store == nil || policy == nil {
		return nil, errors.New("MCP bridge, credential store, and execution policy are required")
	}
	address = strings.TrimSpace(address)
	if address == "" {
		var err error
		address, err = bridgeAddress("")
		if err != nil {
			return nil, err
		}
	}
	if address == "" {
		address = DefaultAddress
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid Assistant Bridge address: %w", err)
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("Assistant Bridge must listen on the loopback interface")
	}
	return &Server{
		address: address, bridge: bridge, executorProbe: bridge, store: store, policy: policy,
		scope:  developerScope(),
		logins: make(map[string]agentLogin),
	}, nil
}

// SetDesktopOwner selects the foreground service before it starts listening.
func (s *Server) SetDesktopOwner(origin string) error {
	if origin != "" {
		identity, err := connectorconfig.OriginIdentity(origin)
		if err != nil || !localOrigin(origin) {
			return errors.New("invalid Desktop Agent service origin")
		}
		s.desktopOrigin = identity
	}
	s.scope = "desktop"
	return nil
}

// SetDeveloperOrigin binds a foreground Assistant Bridge to its LazyMind server.
func (s *Server) SetDeveloperOrigin(origin string) error {
	canonical, err := developerOrigin(origin)
	if err != nil {
		return err
	}
	s.origin = canonical
	return nil
}

func Health(ctx context.Context, address string) (map[string]any, error) {
	return connectorconfig.ProbeBridge(ctx, address)
}

// DesktopHealth checks a published endpoint before clients use it.
func DesktopHealth(ctx context.Context, home string, endpoint connectorconfig.DesktopBridgeEndpoint) (map[string]any, error) {
	target, err := url.Parse(endpoint.URL)
	if err != nil {
		return nil, connectorconfig.ErrDesktopBridgeUnavailable
	}
	status, err := Health(ctx, target.Host)
	if err != nil || !endpoint.Matches(status, home) {
		return nil, connectorconfig.ErrDesktopBridgeUnavailable
	}
	return status, nil
}

func (s *Server) Serve(ctx context.Context, provision func(context.Context, bool), runAgentHosts func(context.Context)) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.stop = cancel
	launch := bridgeLaunch{Addresses: []string{s.address}}
	releaseStart := func() {}
	if s.scope == "desktop" {
		provision(runCtx, false)
	} else {
		payload := os.Getenv(bridgeLaunchEnv)
		if payload == "" {
			unlock, err := lockBridge(runCtx, s.store.Directory())
			if err != nil {
				return err
			}
			releaseStart = sync.OnceFunc(unlock)
			defer releaseStart()
		} else if err := ensureDeveloperHome(s.store.Directory()); err != nil {
			return err
		}

		// The process lock spans startup, publication and the entire serving lifetime.
		lockCtx, stopWaiting := context.WithTimeout(runCtx, time.Second)
		unlock, err := localfile.LockContext(lockCtx, filepath.Join(s.store.Directory(), "bridge-serve.lock"))
		stopWaiting()
		if err != nil {
			return fmt.Errorf("cannot establish exclusive Assistant Bridge ownership: %w", err)
		}
		defer unlock()
		launch, err = s.prepareDeveloperBridge(runCtx, payload)
		if err != nil {
			return err
		}
	}
	listener, err := listenBridge(launch.Addresses)
	if err != nil {
		return err
	}
	defer listener.Close()
	s.address = listener.Addr().String()
	if s.scope == "desktop" {
		endpoint := connectorconfig.DesktopBridgeEndpoint{URL: "http://" + s.address, PID: os.Getpid()}
		if err := connectorconfig.WriteDesktopBridgeEndpoint(s.store.Directory(), endpoint); err != nil {
			return err
		}
		defer func() {
			if err := connectorconfig.WriteDesktopBridgeEndpoint(s.store.Directory(), connectorconfig.DesktopBridgeEndpoint{}); err != nil {
				log.Printf("Desktop Agent service endpoint: %v", err)
			}
		}()
	}

	handler := s.routes()
	httpServer := &http.Server{
		Addr:              s.address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return runCtx },
	}
	if s.scope != "desktop" {
		httpServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.ready.Load() && (r.Method != http.MethodGet || r.URL.Path != "/v1/health") {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Assistant Bridge is starting"})
				return
			}
			handler.ServeHTTP(w, r)
		})
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.Serve(listener) }()
	var workers sync.WaitGroup
	defer func() {
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = httpServer.Shutdown(shutdownCtx)
		workers.Wait()
		s.cancelAgentLogins()
	}()

	if s.scope != "desktop" {
		if err := s.publishDeveloperBridge(runCtx, launch); err != nil {
			return err
		}
		provision(runCtx, os.Getenv(bridgeLaunchEnv) != "")
		if runCtx.Err() != nil {
			return nil
		}
		s.ready.Store(true)
		releaseStart()
	}
	log.Printf("LazyMind Agent service (%s) listening on %s", s.scope, s.address)
	workers.Go(func() { runAgentHosts(runCtx) })
	workers.Go(func() {
		workbuddyhost.Supervise(runCtx, s.store.Directory(), "http://"+s.address, s.store.AccountScope)
	})
	workers.Go(func() {
		codexhost.Supervise(runCtx, s.store.Directory(), "http://"+s.address, s.store.AccountScope)
	})
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-runCtx.Done():
	}
	return nil
}

func (s *Server) prepareDeveloperBridge(ctx context.Context, payload string) (bridgeLaunch, error) {
	home := s.store.Directory()
	var launch bridgeLaunch
	if payload != "" {
		if err := json.Unmarshal([]byte(payload), &launch); err != nil || launch.InstanceID == "" ||
			!validBridgeBuild(launch.BuildID) || len(launch.Addresses) == 0 || launch.Owner == "" {
			return launch, errors.New("invalid Assistant Bridge launch")
		}
		if err := s.SetDeveloperOrigin(launch.Origin); err != nil || s.origin != launch.Origin {
			return launch, errors.New("invalid Assistant Bridge launch origin")
		}
		for _, address := range launch.Addresses {
			canonical, err := bridgeAddress(address)
			if err != nil || canonical != address {
				return launch, errors.New("invalid Assistant Bridge launch address")
			}
		}
	}

	record, err := connectorconfig.ReadBridgeEndpoint(home)
	if err == nil && record.Broker == "" && !ownerExited(record.PID) && !listenerAbsent(endpointAddress(record)) {
		return launch, errStopFromOriginalEnvironment
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return launch, err
	}
	if err := checkLegacyBridges(ctx, ClientOptions{Home: home, ServerURL: s.origin}, s.address); err != nil {
		return launch, err
	}
	if payload == "" {
		build, err := openCurrentBuild()
		if err != nil {
			return launch, err
		}
		defer build.Close()
		if _, err := build.stage(home); err != nil {
			return launch, err
		}
		launch = bridgeLaunch{
			InstanceID: rand.Text(), BuildID: build.id, Origin: s.origin,
			Addresses: []string{s.address}, Owner: "manual:" + home,
		}
	}
	s.instanceID, s.buildID = launch.InstanceID, launch.BuildID
	s.owner = launch.Owner
	s.deploymentID = connectorconfig.DeploymentID(home)
	s.token, err = bridgeControlToken(home)
	return launch, err
}

func listenBridge(addresses []string) (net.Listener, error) {
	var err error
	for _, address := range addresses {
		var listener net.Listener
		listener, err = net.Listen("tcp", address)
		if err == nil {
			return listener, nil
		}
	}
	return nil, fmt.Errorf("Assistant Bridge could not bind a loopback address: %w", err)
}

func (s *Server) publishDeveloperBridge(ctx context.Context, launch bridgeLaunch) error {
	home := s.store.Directory()
	endpoint := connectorconfig.BridgeEndpoint{
		URL: "http://" + s.address, PID: os.Getpid(), Scope: s.scope, InstanceID: s.instanceID,
		BuildID: s.buildID, Origin: s.origin, Owner: launch.Owner, DeploymentID: s.deploymentID,
	}
	status, err := Health(ctx, s.address)
	if err != nil {
		return fmt.Errorf("Assistant Bridge startup self-check: %w", err)
	}
	if !endpoint.Matches(status, home) {
		return errors.New("Assistant Bridge startup self-check returned a different identity")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return connectorconfig.WriteBridgeEndpoint(home, endpoint)
}

func (s *Server) cancelAgentLogins() {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	for _, login := range s.logins {
		login.cancel()
	}
	clear(s.logins)
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(writer http.ResponseWriter, _ *http.Request) {
		executable, _ := os.Executable()
		status := map[string]any{
			"ok": true, "pid": os.Getpid(), "version": bridgeProtocol, "platform": runtime.GOOS,
			"executable": executable, "service": bridgeProduct, "home": s.store.Directory(), "scope": s.scope,
		}
		if s.scope == "desktop" {
			status["version"] = connectorconfig.DesktopProtocol
			status["isolated"] = true
		} else {
			owned, err := connectorconfig.DesktopBridgeRecorded(s.store.Directory())
			status["desktop_owned_home"] = owned || err != nil
			status["instance_id"] = s.instanceID
			status["build_id"] = s.buildID
			status["deployment_id"] = s.deploymentID
			status["owner"] = s.owner
			status["origin"] = s.origin
			status["ready"] = s.ready.Load()
		}
		writeJSON(writer, http.StatusOK, status)
	})
	mux.HandleFunc("POST /v1/workflow-runs/{session}/control", s.handleWorkflowControl)
	mux.HandleFunc("GET /v1/workbuddy/presentation", s.handleWorkBuddyPresentation)
	mux.HandleFunc("GET /v1/workbuddy/frame", s.handleWorkBuddyFrame)
	mux.HandleFunc("GET /v1/codex/presentation", s.handleCodexPresentation)
	mux.HandleFunc("GET /v1/deepseek-harness/presentation", s.handleDSHPresentation)
	mux.HandleFunc("POST /v1/codex/recovery", s.handleCodexRecovery)
	mux.HandleFunc("POST /v1/codex/recovery/{request}/accepted/{intent}", s.handleCodexRecovery)
	mux.HandleFunc("POST /v1/codex/recovery/{request}/complete", s.handleCodexRecovery)
	mux.HandleFunc("POST /v1/codex/recovery/{request}/view-complete", s.handleCodexRecovery)
	mux.HandleFunc("GET /v1/codex/recovery", s.handleCodexRecovery)
	mux.HandleFunc("DELETE /v1/codex/recovery/{request}", s.handleCodexRecovery)
	mux.HandleFunc("GET /v1/codex/frame", s.handleCodexFrame)
	mux.HandleFunc("POST /v1/workbuddy/resolve", s.handleWorkBuddyResolve)
	mux.HandleFunc("GET /v1/workbuddy/identity-requests", s.handleWorkBuddyIdentities)
	mux.HandleFunc("POST /v1/workbuddy/identity-receipts", s.handleWorkBuddyIdentityReceipt)
	mux.HandleFunc("GET /v1/workflow-host/conversation", s.handleDSHConversation)
	mux.HandleFunc("POST /v1/workflow-host/conversation", s.handleDSHConversation)
	mux.HandleFunc("POST /v1/workflow-host/chat/claim", s.handleDSHChatClaim)
	mux.HandleFunc("POST /v1/workflow-host/chat/{run}/heartbeat", s.handleDSHChatHeartbeat)
	mux.HandleFunc("POST /v1/workflow-host/chat/{run}/event", s.handleDSHChatEvent)
	mux.HandleFunc("POST /v1/workflow-host/bind", s.handleWorkflowHostBind)
	mux.HandleFunc("GET /v1/workflow-host/runs/{session}/control", s.handleWorkflowHostState)
	mux.HandleFunc("GET /v1/workflow-host/actions", s.handleWorkflowHostActions)
	mux.HandleFunc("POST /v1/workflow-runs/{session}/host-logs", s.handleWorkflowLogs)
	mux.HandleFunc("POST /v1/workflow-host/logs/{request}", s.handleWorkflowLogResult)
	mux.HandleFunc("POST /v1/workflow-host/heartbeat", s.handleDSHRuntimeHeartbeat)
	mux.HandleFunc("GET /v1/workflow-host/actions/{action}", s.handleWorkflowHostAction)
	mux.HandleFunc("POST /v1/workflow-host/actions/{action}/claim", s.handleWorkflowHostClaim)
	mux.HandleFunc("POST /v1/workflow-host/actions/{action}/settle", s.handleWorkflowHostReceipt)
	mux.HandleFunc("GET /v1/agents", s.handleAgentStatuses)
	mux.HandleFunc("GET /v1/agents/{agent}", s.handleAgentStatus)
	mux.HandleFunc("POST /v1/agents/{agent}/{action}", s.handleAgentAction)
	mux.HandleFunc("GET /v1/executors", s.handleExecutorPolicies)
	mux.HandleFunc("POST /v1/executors/{provider}/{action}", s.handleExecutorPolicyAction)
	mux.HandleFunc("GET /v1/bindings", s.handleExecutableBindings)
	mux.HandleFunc("GET /v1/anki/status", s.handleAnkiStatus)
	mux.HandleFunc("POST /v1/anki/open", s.handleOpenAnki)
	mux.HandleFunc("PUT /v1/bindings/{target}", s.handleExecutableBinding)
	mux.HandleFunc("DELETE /v1/bindings/{target}", s.handleExecutableBinding)
	mux.HandleFunc("POST /v1/session", s.handleSession)
	mux.HandleFunc("DELETE /v1/session", s.handleSession)
	mux.HandleFunc("POST /v1/shutdown", s.handleShutdown)
	mux.HandleFunc("POST /v1/shutdown/{instance}", s.handleShutdown)
	return s.allowLocalBrowser(mux)
}

func (s *Server) handleShutdown(writer http.ResponseWriter, request *http.Request) {
	if s.scope == "desktop" {
		writeJSON(writer, http.StatusForbidden, map[string]string{"error": "Desktop owns this Agent service"})
		return
	}
	if len(request.Header.Values("Origin")) != 0 || s.token == "" ||
		subtle.ConstantTimeCompare([]byte(request.Header.Get(managementHeader)), []byte(s.token)) != 1 {
		writeJSON(writer, http.StatusForbidden, map[string]string{"error": "Assistant Bridge control token required"})
		return
	}
	if s.instanceID == "" || request.PathValue("instance") != s.instanceID {
		writeJSON(writer, http.StatusConflict, map[string]string{"error": "Assistant Bridge process has changed"})
		return
	}
	s.respondAndStop(writer, map[string]any{"ok": true})
}

func ankiExecutableCandidates() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Applications/Anki.app", filepath.Join(home, "Applications", "Anki.app")}
	case "windows":
		return []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Anki", "anki.exe"), filepath.Join(os.Getenv("ProgramFiles"), "Anki", "anki.exe")}
	default:
		return []string{"/usr/bin/anki", "/usr/local/bin/anki"}
	}
}

func findAnkiExecutable() string {
	for _, candidate := range ankiExecutableCandidates() {
		if candidate != "" {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	return ""
}

func ankiConnectAddonCandidates() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{filepath.Join(home, "Library", "Application Support", "Anki2", "addons21", "2055492159")}
	case "windows":
		return []string{filepath.Join(os.Getenv("APPDATA"), "Anki2", "addons21", "2055492159")}
	default:
		return []string{filepath.Join(home, ".local", "share", "Anki2", "addons21", "2055492159")}
	}
}

func isAnkiConnectInstalled() bool {
	for _, candidate := range ankiConnectAddonCandidates() {
		if candidate != "" {
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleAnkiStatus(writer http.ResponseWriter, _ *http.Request) {
	path := findAnkiExecutable()
	writeJSON(writer, http.StatusOK, map[string]any{"installed": path != "", "executable_path": path, "connect_installed": isAnkiConnectInstalled(), "addon_code": "2055492159"})
}

func (s *Server) handleOpenAnki(writer http.ResponseWriter, _ *http.Request) {
	path := findAnkiExecutable()
	if path == "" {
		writeJSON(writer, http.StatusNotFound, map[string]string{"error": "Anki is not installed"})
		return
	}
	var command *exec.Cmd
	if runtime.GOOS == "darwin" {
		command = exec.Command("open", path)
	} else {
		command = exec.Command(path)
	}
	if err := command.Start(); err != nil {
		writeError(writer, err)
		return
	}
	_ = command.Process.Release()
	writeJSON(writer, http.StatusOK, map[string]bool{"opened": true})
}

func (s *Server) handleExecutableBindings(writer http.ResponseWriter, _ *http.Request) {
	bindings, err := agentexec.ExecutableBindings()
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"bindings": bindings})
}

func (s *Server) handleExecutableBinding(writer http.ResponseWriter, request *http.Request) {
	target := agentexec.BindingTarget(request.PathValue("target"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if request.Method == http.MethodDelete {
		if err := agentexec.ClearExecutableBinding(target); err != nil {
			writeError(writer, err)
			return
		}
		s.executableBindingChanged(target)
		writeJSON(writer, http.StatusOK, map[string]any{
			"target": target, "configured": false, "path": "",
		})
		return
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 4<<10)).Decode(&input); err != nil {
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": "invalid executable binding"})
		return
	}
	path, err := agentexec.SetExecutableBinding(target, input.Path)
	if err != nil {
		writeError(writer, err)
		return
	}
	s.executableBindingChanged(target)
	writeJSON(writer, http.StatusOK, map[string]any{
		"target": target, "configured": true, "path": path,
	})
}

func (s *Server) executableBindingChanged(target agentexec.BindingTarget) {
	var agent string
	switch target {
	case agentexec.CodexCLI, agentexec.CodexDesktop:
		agent = "codex"
	case agentexec.CursorCLI, agentexec.CursorDesktop:
		agent = "cursor"
	}
	s.loginMu.Lock()
	if current, ok := s.logins[agent]; ok {
		current.cancel()
		delete(s.logins, agent)
	}
	s.loginMu.Unlock()
	s.policy.Recheck()
}

func (s *Server) handleExecutorPolicies(writer http.ResponseWriter, request *http.Request) {
	s.policy.Recheck()
	statuses, err := ExecutorStatusesWithBridge(request.Context(), s.policy, s.executorProbe)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"executors": statuses})
}

type bridgeProber interface {
	Probe(context.Context) (mcpbridge.ProbeResult, error)
}

func ExecutorStatusesWithBridge(
	ctx context.Context,
	policy *executorpolicy.Store,
	bridge bridgeProber,
) (map[string]executorpolicy.Status, error) {
	statuses, err := ExecutorStatuses(policy)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, bridgeProbeTimeout)
	defer cancel()
	_, probeErr := bridge.Probe(probeCtx)
	state := executorpolicy.BridgeReady
	if credentials.IsAuthenticationRequired(probeErr) {
		state = executorpolicy.BridgeAuthenticationRequired
	} else if probeErr != nil {
		state = executorpolicy.BridgeUnavailable
	}
	for provider, status := range statuses {
		status.BridgeState = state
		statuses[provider] = status
	}
	return statuses, nil
}

func ExecutorStatuses(policy *executorpolicy.Store) (map[string]executorpolicy.Status, error) {
	statuses, err := policy.Statuses()
	if err != nil {
		return nil, err
	}
	codexRuntime := codex.Inspect("")
	codexStatus := statuses["codex"]
	codexStatus.Installed, codexStatus.Ready = &codexRuntime.Installed, &codexRuntime.Ready
	codexStatus.UnavailableReason = codexRuntime.Reason
	codexStatus.CLIPath, codexStatus.CLISource = codexRuntime.Path, codexRuntime.Source
	statuses["codex"] = codexStatus
	probes := map[string]func(string) (bool, bool, string){
		"cursor": cursoradapter.Probe, "workbuddy": workbuddyadapter.Probe,
	}
	for provider, probe := range probes {
		status := statuses[provider]
		installed, ready, reason := probe("")
		status.Installed, status.Ready, status.UnavailableReason = &installed, &ready, reason
		statuses[provider] = status
	}
	return statuses, nil
}

func (s *Server) handleExecutorPolicyAction(writer http.ResponseWriter, request *http.Request) {
	action := strings.ToLower(strings.TrimSpace(request.PathValue("action")))
	if action != "enable" && action != "disable" {
		writeJSON(writer, http.StatusNotFound, map[string]string{"error": "unsupported executor action"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status, err := SetExecutorEnabled(request.Context(), s.policy, s.store, request.PathValue("provider"), action == "enable")
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, status)
}

func (s *Server) handleSession(writer http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodDelete {
		var clear credentials.ClearRequest
		if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1<<20)).Decode(&clear); err != nil || clear.ExpectedSession.AccessToken == "" || clear.ExpectedSession.RefreshToken == "" {
			writeJSON(writer, http.StatusBadRequest, map[string]string{"error": "expected LazyMind session is required"})
			return
		}
		if origin := strings.TrimSpace(request.Header.Get("Origin")); !s.sessionOriginMatches(origin, clear.ExpectedSession.ServerURL) {
			writeJSON(writer, http.StatusForbidden, map[string]string{"error": "LazyMind session server does not match the page origin"})
			return
		}
		cleared, err := s.store.ClearIfCurrent(clear)
		if err != nil {
			writeError(writer, err)
			return
		}
		writeJSON(writer, http.StatusOK, map[string]bool{"ok": true, "cleared": cleared})
		return
	}
	var value credentials.Credentials
	if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1<<20)).Decode(&value); err != nil {
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": "invalid LazyMind session"})
		return
	}
	if origin := strings.TrimSpace(request.Header.Get("Origin")); !s.sessionOriginMatches(origin, value.ServerURL) {
		writeJSON(writer, http.StatusForbidden, map[string]string{"error": "LazyMind session server does not match the page origin"})
		return
	}
	if err := s.store.Save(value); err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) sessionOriginMatches(origin, server string) bool {
	if s.scope != "desktop" && s.origin != "" {
		return s.originMatchesEnvironment(server)
	}
	return origin == "" || sameOrigin(origin, server)
}

func (s *Server) handleAgentStatuses(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Query().Get("refresh_installations") == "true" {
		if err := refreshDesktopApplications(request.Context()); err != nil {
			writeError(writer, err)
			return
		}
	}
	statuses, err := Statuses(request.Context(), s.bridge)
	if err != nil {
		writeError(writer, err)
		return
	}
	for agent, status := range statuses {
		statuses[agent] = s.withLoginStatus(status)
	}
	writeJSON(writer, http.StatusOK, map[string]any{"agents": statuses})
}

func Statuses(ctx context.Context, bridge *mcpbridge.Bridge) (map[string]agentintegration.Status, error) {
	statuses := make(map[string]agentintegration.Status, 6)
	codexAdapter, err := codex.New("", "", bridge)
	if err != nil {
		return nil, err
	}
	statuses["codex"] = codexAdapter.Status(ctx)
	for _, agent := range []string{
		string(mcpclient.Cursor), string(mcpclient.WorkBuddy), string(mcpclient.Raccoon),
		string(mcpclient.TRAEWork), string(mcpclient.DeepSeekHarness),
	} {
		adapter, err := newMCPClient(agent, bridge)
		if err != nil {
			return nil, err
		}
		statuses[agent] = adapter.Status(ctx)
	}
	return statuses, nil
}

func (s *Server) handleAgentStatus(writer http.ResponseWriter, request *http.Request) {
	status, err := s.agentStatus(request.Context(), request.PathValue("agent"))
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, status)
}

func (s *Server) handleAgentAction(writer http.ResponseWriter, request *http.Request) {
	action := strings.ToLower(strings.TrimSpace(request.PathValue("action")))
	if action != "connect" && action != "disconnect" && action != "login" {
		writeJSON(writer, http.StatusNotFound, map[string]string{"error": "unsupported Assistant action"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status, err := s.agentAction(request.Context(), request.PathValue("agent"), action)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, status)
}

func (s *Server) agentStatus(ctx context.Context, agent string) (agentintegration.Status, error) {
	agent = strings.ToLower(strings.TrimSpace(agent))
	if agent == "codex" {
		adapter, err := codex.New("", "", s.bridge)
		if err != nil {
			return agentintegration.Status{}, err
		}
		return s.withLoginStatus(adapter.Status(ctx)), nil
	}
	adapter, err := s.mcpClient(agent)
	if err != nil {
		return agentintegration.Status{}, err
	}
	return s.withLoginStatus(adapter.Status(ctx)), nil
}

func (s *Server) agentAction(ctx context.Context, agent, action string) (agentintegration.Status, error) {
	agent = strings.ToLower(strings.TrimSpace(agent))
	if action == "connect" {
		if err := refreshDesktopApplications(ctx); err != nil {
			return agentintegration.Status{}, err
		}
	}
	if agent == "codex" {
		adapter, err := codex.New("", "", s.bridge)
		if err != nil {
			return agentintegration.Status{}, err
		}
		switch action {
		case "connect":
			return adapter.Connect(ctx), nil
		case "disconnect":
			return adapter.Disconnect(ctx), nil
		case "login":
			status := adapter.Status(ctx)
			s.startAgentLogin(agent, func(loginCtx context.Context) error {
				status := adapter.Login(loginCtx)
				if status.State == agentintegration.Failed {
					return errors.New(status.Message)
				}
				return nil
			})
			return s.withLoginStatus(status), nil
		default:
			return agentintegration.Status{}, fmt.Errorf("unsupported Codex action %q", action)
		}
	}
	adapter, err := s.mcpClient(agent)
	if err != nil {
		return agentintegration.Status{}, err
	}
	switch action {
	case "connect":
		return adapter.Connect(ctx), nil
	case "disconnect":
		return adapter.Disconnect(ctx), nil
	case "login":
		var login func(context.Context) error
		switch mcpclient.Kind(agent) {
		case mcpclient.Cursor:
			login = func(loginCtx context.Context) error { return cursoradapter.Login(loginCtx, "") }
		case mcpclient.WorkBuddy:
			login = workbuddyadapter.Login
		default:
			return agentintegration.Status{}, fmt.Errorf("unsupported %s action %q", agent, action)
		}
		s.startAgentLogin(agent, login)
		return s.withLoginStatus(adapter.Status(ctx)), nil
	default:
		return agentintegration.Status{}, fmt.Errorf("unsupported %s action %q", agent, action)
	}
}

var invalidateDesktopApplications = agentexec.InvalidateDesktopApplications

// Cache maintenance must not disable explicit bindings or unrelated integrations.
// Cancellation still stops the caller's operation, unlike a cache-local timeout.
func refreshDesktopApplications(ctx context.Context) error {
	if err := invalidateDesktopApplications(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("Desktop discovery cache refresh: %v", err)
	}
	return nil
}

func (s *Server) withLoginStatus(status agentintegration.Status) agentintegration.Status {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if login, ok := s.logins[status.Agent]; ok {
		outcome := login.status
		status.Login = &outcome
	}
	return status
}

func (s *Server) startAgentLogin(agent string, login func(context.Context) error) {
	s.loginMu.Lock()
	if current, ok := s.logins[agent]; ok {
		current.cancel()
	}
	loginCtx, cancel := context.WithTimeout(context.Background(), agentLoginTimeout)
	s.loginID++
	id := s.loginID
	s.logins[agent] = agentLogin{id: id, cancel: cancel, status: agentintegration.LoginStatus{
		State: "running", Message: "Login is starting. Complete authentication when prompted, then return to LazyMind and check again.",
	}}
	override := s.loginOverride
	s.loginMu.Unlock()

	go func() {
		defer cancel()
		defer s.policy.Recheck()
		var err error
		if override != nil {
			err = override(loginCtx, agent)
		} else {
			err = login(loginCtx)
		}
		if loginCtx.Err() != nil {
			err = loginCtx.Err()
		}
		outcome := agentintegration.LoginStatus{State: "succeeded"}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			outcome = agentintegration.LoginStatus{State: "failed", Message: "Login timed out. Try again and complete authentication before the timeout."}
		case errors.Is(err, context.Canceled):
			outcome = agentintegration.LoginStatus{State: "cancelled", Message: "Login was cancelled. Try again when ready."}
		case err != nil:
			message := []rune(strings.TrimSpace(err.Error()))
			if len(message) > 2048 {
				message = append(message[:2047], '…')
			}
			outcome = agentintegration.LoginStatus{State: "failed", Message: string(message)}
		}
		s.loginMu.Lock()
		if current, ok := s.logins[agent]; ok && current.id == id {
			current.status = outcome
			s.logins[agent] = current
		}
		s.loginMu.Unlock()
	}()
}

func (s *Server) mcpClient(agent string) (*mcpclient.Adapter, error) {
	return newMCPClient(agent, s.bridge)
}

func newMCPClient(agent string, bridge *mcpbridge.Bridge) (*mcpclient.Adapter, error) {
	kind := mcpclient.Kind(agent)
	switch kind {
	case mcpclient.Cursor, mcpclient.WorkBuddy, mcpclient.Raccoon, mcpclient.TRAEWork, mcpclient.DeepSeekHarness:
		return mcpclient.New(kind, "", bridge)
	default:
		return nil, fmt.Errorf("unsupported Assistant %q", agent)
	}
}

func (s *Server) allowLocalBrowser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		origins := request.Header.Values("Origin")
		origin := strings.TrimSpace(request.Header.Get("Origin"))
		if len(origins) > 1 || len(origins) == 1 && !localOrigin(origin) {
			writeJSON(writer, http.StatusForbidden, map[string]string{"error": "Assistant Bridge only accepts local LazyMind pages"})
			return
		}
		if selfWorkflowLogRequest(request, origin) {
			// The loopback presentation wrapper uses this Bridge's account.
			// The run grant is still verified by handleWorkflowLogs.
			request = request.Clone(request.Context())
			request.Header.Del("Origin")
			origin = ""
		}
		healthProbe := request.Method == http.MethodGet && request.URL.Path == "/v1/health" && (s.scope == "desktop" || s.origin != "")
		if origin != "" && !healthProbe && !s.originMatchesEnvironment(origin) {
			writeJSON(writer, http.StatusForbidden, map[string]string{"error": "Assistant Bridge belongs to another deployment"})
			return
		}
		if origin != "" {
			writer.Header().Set("Access-Control-Allow-Origin", origin)
			allowed := "Content-Type, " + clientPlatformHeader
			if s.scope != "desktop" {
				allowed += ", " + bridgeInstanceHeader + ", " + bridgeDeploymentHeader
			}
			writer.Header().Set("Access-Control-Allow-Headers", allowed)
			writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			writer.Header().Set("Vary", "Origin")
		}
		if request.Method == http.MethodOptions {
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		if origin != "" && s.scope != "desktop" && !healthProbe &&
			(!singleHeaderMatches(request.Header, bridgeDeploymentHeader, s.deploymentID) ||
				!singleHeaderMatches(request.Header, bridgeInstanceHeader, s.instanceID)) {
			writeJSON(writer, http.StatusConflict, map[string]string{
				"code": "BRIDGE_IDENTITY_CHANGED", "error": "Assistant Bridge deployment or instance has changed",
			})
			return
		}
		if request.URL.Path != "/v1/health" && clientPlatformMismatch(request) {
			clientPlatform := strings.ToLower(strings.TrimSpace(request.Header.Get(clientPlatformHeader)))
			writeJSON(writer, http.StatusConflict, map[string]string{
				"code":            platformMismatchCode,
				"client_platform": clientPlatform,
				"bridge_platform": runtime.GOOS,
				"error": fmt.Sprintf(
					"LazyMind is open on %s, but Assistant Bridge is running on %s. Stop the current bridge and start the native %s Assistant Bridge; cross-platform desktop MCP paths are not executable.",
					clientPlatform, runtime.GOOS, clientPlatform,
				),
			})
			return
		}
		next.ServeHTTP(writer, request)
	})
}

const bridgeInstanceHeader = "X-LazyMind-Bridge-Instance"
const bridgeDeploymentHeader = "X-LazyMind-Bridge-Deployment"

func singleHeaderMatches(header http.Header, name, value string) bool {
	values := header.Values(name)
	return value != "" && len(values) == 1 && values[0] == value
}

func (s *Server) originMatchesEnvironment(origin string) bool {
	if s.scope == "desktop" {
		identity, err := connectorconfig.OriginIdentity(origin)
		return err == nil && identity == s.desktopOrigin
	}
	canonical, err := developerOrigin(origin)
	return err == nil && canonical != "" && canonical == s.origin
}

func selfWorkflowLogRequest(r *http.Request, origin string) bool {
	if r.Method != http.MethodPost || r.Header.Get("Sec-Fetch-Site") != "same-origin" || !sameOrigin(origin, "http://"+r.Host) {
		return false
	}
	path, prefix := strings.CutPrefix(r.URL.Path, "/v1/workflow-runs/")
	run, suffix := strings.CutSuffix(path, "/host-logs")
	return prefix && suffix && presentationID.MatchString(run)
}

func clientPlatformMismatch(request *http.Request) bool {
	clientPlatform := strings.ToLower(strings.TrimSpace(request.Header.Get(clientPlatformHeader)))
	if clientPlatform == "" {
		return false
	}
	return clientPlatform != runtime.GOOS
}

func localOrigin(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	host := parsed.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sameOrigin(left, right string) bool {
	leftURL, leftErr := url.Parse(left)
	rightURL, rightErr := url.Parse(right)
	return leftErr == nil && rightErr == nil &&
		strings.EqualFold(leftURL.Scheme, rightURL.Scheme) && strings.EqualFold(leftURL.Host, rightURL.Host)
}

func writeError(writer http.ResponseWriter, err error) {
	writeJSON(writer, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func (s *Server) respondAndStop(writer http.ResponseWriter, value map[string]any) {
	body, err := json.Marshal(value)
	if err != nil {
		writeError(writer, err)
		return
	}
	body = append(body, '\n')

	// The process can exit before the handler returns. Send a complete response
	// without relying on the final chunk or buffered writes from handler cleanup.
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if _, err := writer.Write(body); err != nil {
		return
	}
	if err := http.NewResponseController(writer).Flush(); err != nil {
		return
	}
	if s.stop != nil {
		go s.stop()
	}
}
