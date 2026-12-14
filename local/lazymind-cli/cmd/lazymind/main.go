package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"lazymind/agentconnector/internal/adapters/codex"
	"lazymind/agentconnector/internal/adapters/cursor"
	"lazymind/agentconnector/internal/adapters/mcpclient"
	"lazymind/agentconnector/internal/adapters/workbuddy"
	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/assistantbridge"
	"lazymind/agentconnector/internal/chatagent"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/coreapi"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/executorpolicy"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/mcpbridge"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowhost"
	"lazymind/agentconnector/internal/workflowmcp"
)

const agentDiscoveryRetryDelay = 2 * time.Second
const ownerProcessPollInterval = time.Second

const maxInternalSessionBytes = 1 << 20

var invalidateDesktopApplications = agentexec.InvalidateDesktopApplications

func main() {
	if handled, code, err := connectorlauncher.Forward(os.Args[1:]); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
		}
		os.Exit(code)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		usage(stderr)
		return errors.New("a command is required")
	}
	switch args[0] {
	case "mcp":
		return runMCP(ctx, args[1:])
	case "agent":
		return runAgent(ctx, args[1:], stdout, stderr)
	case "assistant":
		return runAssistant(ctx, args[1:], stdout, stderr)
	case "internal":
		return runInternal(ctx, args[1:], stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return nil
	default:
		return fmt.Errorf("unknown Go CLI command %q", args[0])
	}
}

func runInternal(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "workflow-connectors" {
		return runWorkflowConnectors(ctx, args[1:], stdout)
	}
	if len(args) > 0 && args[0] == "codex-recovery" {
		return runCodexRecovery(ctx, args[1:], stdout)
	}
	if len(args) == 2 && args[0] == "connection" && args[1] == "resolve" {
		return resolveConnection(ctx, stdout)
	}
	if len(args) > 0 && args[0] == "codex-workflow-pair" {
		return runCodexWorkflowPair(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "session" {
		return runInternalSession(args[1:], os.Stdin, stdout)
	}
	if len(args) > 0 && args[0] == "binding" {
		return runInternalBinding(args[1:], stdout, stderr)
	}
	if len(args) < 3 {
		return errors.New("invalid internal command")
	}
	if args[0] == "executor" {
		return runInternalExecutor(ctx, args[1:], stdout)
	}
	if args[0] != "agent" {
		return errors.New("invalid internal command")
	}
	agent := strings.ToLower(args[1])
	action := strings.ToLower(args[2])
	if agent == "deepseek-harness" && action == "repair-log" {
		return workflowhost.RepairLog(ctx, args[3:], stdout, stderr)
	}
	flags := flag.NewFlagSet("internal agent "+agent+" "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	agentBinary := flags.String("agent-bin", "", "external Agent CLI executable")
	refreshInstallations := flags.Bool("refresh-installations", false, "refresh cached desktop installation discovery")
	if err := flags.Parse(args[3:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected internal command arguments")
	}
	if *refreshInstallations || action == "connect" {
		if err := invalidateDesktopApplications(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(stderr, "Desktop discovery cache refresh: %v\n", err)
		}
	}
	store, err := credentials.NewStore("", "")
	if err != nil {
		return err
	}
	bridge, err := mcpbridge.New(store)
	if err != nil {
		return err
	}
	if agent == "all" {
		if action != "status" {
			return fmt.Errorf("unsupported all action %q", action)
		}
		statuses, err := assistantbridge.Statuses(ctx, bridge)
		if err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{"agents": statuses})
	}
	switch agent {
	case "codex":
		return runInternalCodex(ctx, action, *agentBinary, bridge, stdout)
	case string(mcpclient.Cursor), string(mcpclient.WorkBuddy), string(mcpclient.Raccoon), string(mcpclient.TRAEWork), string(mcpclient.DeepSeekHarness):
		if action == "login" {
			var loginErr error
			switch mcpclient.Kind(agent) {
			case mcpclient.Cursor:
				loginErr = cursor.Login(ctx, *agentBinary)
			case mcpclient.WorkBuddy:
				loginErr = workbuddy.Login(ctx)
			default:
				return fmt.Errorf("unsupported %s action %q", agent, action)
			}
			if loginErr != nil {
				return loginErr
			}
		}
		adapter, err := mcpclient.New(mcpclient.Kind(agent), "", bridge)
		if err != nil {
			return err
		}
		var status agentintegration.Status
		switch action {
		case "connect":
			status = adapter.Connect(ctx)
		case "status":
			status = adapter.Status(ctx)
		case "disconnect":
			status = adapter.Disconnect(ctx)
		case "login":
			status = adapter.Status(ctx)
		default:
			return fmt.Errorf("unsupported %s action %q", agent, action)
		}
		return printJSON(stdout, status)
	default:
		return fmt.Errorf("unsupported external Agent %q", agent)
	}
}

func runInternalSession(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: internal session <set|clear|clear-if-current|renew|snapshot>")
	}
	store, err := credentials.NewStore("", "")
	if err != nil {
		return err
	}
	switch strings.ToLower(args[0]) {
	case "snapshot":
		value, err := store.DesktopSnapshot()
		if err != nil {
			return printJSON(stdout, map[string]bool{"ok": false})
		}
		return printJSON(stdout, map[string]any{"ok": true, "session": value})
	case "renew":
		body, err := io.ReadAll(io.LimitReader(stdin, maxInternalSessionBytes+1))
		var input struct {
			credentials.Credentials
			UserID  string                   `json:"user_id"`
			Pending *credentials.Credentials `json:"pending_session,omitempty"`
		}
		if err != nil || len(body) > maxInternalSessionBytes || json.Unmarshal(body, &input) != nil {
			return printJSON(stdout, map[string]any{"ok": false, "code": "DESKTOP_SESSION_INVALID"})
		}
		value, err := store.RenewDesktopCandidate(context.Background(), input.Credentials, input.UserID, input.Pending)
		if err != nil {
			code := "DESKTOP_SESSION_RENEWAL_UNAVAILABLE"
			if credentials.IsAuthenticationRequired(err) {
				code = "DESKTOP_SESSION_AUTHENTICATION_REQUIRED"
			}
			if code == "DESKTOP_SESSION_RENEWAL_UNAVAILABLE" && value.AccessToken != "" {
				return printJSON(stdout, map[string]any{"ok": false, "code": code, "pending_session": value})
			}
			return printJSON(stdout, map[string]any{"ok": false, "code": code})
		}
		return printJSON(stdout, map[string]any{"ok": true, "session": value})
	case "set":
		body, err := io.ReadAll(io.LimitReader(stdin, maxInternalSessionBytes+1))
		if err != nil {
			return fmt.Errorf("read LazyMind session: %w", err)
		}
		if len(body) > maxInternalSessionBytes {
			return errors.New("LazyMind session is too large")
		}
		var value credentials.Credentials
		if err := json.Unmarshal(body, &value); err != nil {
			return fmt.Errorf("decode LazyMind session: %w", err)
		}
		if os.Getenv("LAZYMIND_RUNTIME_PROFILE") == "desktop" {
			err = store.SaveDesktop(value, os.Getenv("LAZYMIND_RUNTIME_ROOT"))
		} else {
			value.LocalRuntimeID = ""
			err = store.Save(value)
		}
		if err != nil {
			return err
		}
	case "clear-if-current":
		var request credentials.ClearRequest
		body, err := io.ReadAll(io.LimitReader(stdin, maxInternalSessionBytes+1))
		if err != nil || len(body) > maxInternalSessionBytes || json.Unmarshal(body, &request) != nil {
			return errors.New("expected LazyMind session is required")
		}
		cleared, err := store.ClearIfCurrent(request)
		if err != nil {
			return err
		}
		return printJSON(stdout, map[string]bool{"ok": true, "cleared": cleared})
	case "clear":
		if err := store.Clear(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported internal session action %q", args[0])
	}
	return printJSON(stdout, map[string]bool{"ok": true})
}

func runInternalBinding(args []string, stdout, stderr io.Writer) error {
	if len(args) < 2 {
		return errors.New("invalid internal binding command")
	}
	target := agentexec.BindingTarget(strings.ToLower(args[0]))
	action := strings.ToLower(args[1])
	flags := flag.NewFlagSet("internal binding "+string(target)+" "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("path", "", "external Agent executable path")
	if err := flags.Parse(args[2:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected internal binding arguments")
	}
	if target == "all" {
		if action != "status" {
			return fmt.Errorf("unsupported all binding action %q", action)
		}
		bindings, err := agentexec.ExecutableBindings()
		if err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{"bindings": bindings})
	}
	switch action {
	case "status":
		value, configured, err := agentexec.ExecutableBinding(target)
		if err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{
			"target": target, "configured": configured, "path": value,
		})
	case "set":
		if strings.TrimSpace(*path) == "" {
			return errors.New("--path is required")
		}
		value, err := agentexec.SetExecutableBinding(target, *path)
		if err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{
			"target": target, "configured": true, "path": value,
		})
	case "clear":
		if err := agentexec.ClearExecutableBinding(target); err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{
			"target": target, "configured": false, "path": "",
		})
	default:
		return fmt.Errorf("unsupported %s binding action %q", target, action)
	}
}

func runInternalExecutor(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New("invalid internal executor command")
	}
	provider := strings.ToLower(args[0])
	action := strings.ToLower(args[1])
	policy, err := newExecutorPolicy()
	if err != nil {
		return err
	}
	if provider == "all" {
		if action != "status" {
			return fmt.Errorf("unsupported all executor action %q", action)
		}
		store, storeErr := credentials.NewStore("", "")
		if storeErr != nil {
			return storeErr
		}
		bridge, bridgeErr := mcpbridge.New(store)
		if bridgeErr != nil {
			return bridgeErr
		}
		statuses, err := assistantbridge.ExecutorStatusesWithBridge(ctx, policy, bridge)
		if err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{"executors": statuses})
	}
	var enabled bool
	switch action {
	case "enable":
		enabled = true
	case "disable":
		enabled = false
	case "status":
		enabled, err = policy.Enabled(provider)
		if err != nil {
			return err
		}
		return printJSON(stdout, executorpolicy.Status{Provider: provider, Enabled: enabled})
	default:
		return fmt.Errorf("unsupported %s executor action %q", provider, action)
	}
	store, err := credentials.NewStore("", "")
	if err != nil {
		return err
	}
	status, err := assistantbridge.SetExecutorEnabled(ctx, policy, store, provider, enabled)
	if err != nil {
		return err
	}
	return printJSON(stdout, status)
}

func newExecutorPolicy() (*executorpolicy.Store, error) {
	home, err := agentexec.LazyMindHome()
	if err != nil {
		return nil, err
	}
	return executorpolicy.New(home)
}

func runInternalCodex(ctx context.Context, action, binary string, bridge *mcpbridge.Bridge, stdout io.Writer) error {
	adapter, err := codex.New(binary, "", bridge)
	if err != nil {
		return err
	}
	var status agentintegration.Status
	switch action {
	case "connect":
		status = adapter.Connect(ctx)
	case "refresh":
		status = adapter.Refresh(ctx)
	case "status":
		status = adapter.Status(ctx)
	case "disconnect":
		status = adapter.Disconnect(ctx)
	case "login":
		status = adapter.Login(ctx)
	default:
		return fmt.Errorf("unsupported Codex action %q", action)
	}
	if err := printJSON(stdout, status); err != nil {
		return err
	}
	if (action == "connect" || action == "refresh") && status.State != agentintegration.Enabled {
		return fmt.Errorf("Codex plugin installation did not complete: %s", status.Message)
	}
	return nil
}

func runAssistant(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: lazymind assistant <start|serve|status|stop>")
	}
	action := strings.ToLower(args[0])
	flags := flag.NewFlagSet("assistant "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	address := flags.String("listen", "", "Assistant Bridge loopback address")
	clientID := flags.String("client-id", "", "deployment that owns this Assistant Bridge start")
	serverURL := flags.String("server-url", "", "deployment origin (credentials remain isolated)")
	desktop := flags.Bool("desktop", false, "use the Desktop-owned Agent service")
	ownerPID := flags.Int("owner-pid", 0, "direct Desktop parent process ID")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected Assistant Bridge arguments")
	}
	if *desktop {
		if os.Getenv("LAZYMIND_RUNTIME_PROFILE") != "desktop" || os.Getenv(connectorconfig.EnvironmentKey) != "" {
			return errors.New("Desktop service requires the desktop runtime profile")
		}
		switch action {
		case "serve":
			if *ownerPID <= 0 || *clientID != "" || *serverURL != "" {
				return errors.New("Desktop service requires its direct parent and does not accept Bridge client registration")
			}
			if *address == "" {
				*address = "127.0.0.1:0"
			}
			ownerCtx, stop, err := contextWithOwnerProcess(ctx, *ownerPID, os.Getppid, ownerProcessPollInterval)
			if err != nil {
				return err
			}
			defer stop()
			// Electron retains the write end for its lifetime, including when
			// its windows are closed. EOF also works after a Windows crash.
			go func() {
				_, _ = io.Copy(io.Discard, os.Stdin)
				stop()
			}()
			return serveAssistant(ownerCtx, *address, true, "", stderr)
		case "status":
			if *ownerPID != 0 || *address != "" || *clientID != "" || *serverURL != "" {
				return errors.New("Desktop service status uses the current installation")
			}
			home, err := connectorconfig.Home()
			if err != nil {
				return err
			}
			endpoint, err := connectorconfig.ReadDesktopBridgeEndpoint(home)
			if errors.Is(err, os.ErrNotExist) {
				return connectorconfig.ErrDesktopBridgeUnavailable
			}
			if err != nil {
				return err
			}
			status, err := assistantbridge.DesktopHealth(ctx, home, endpoint)
			if err != nil {
				return err
			}
			return printJSON(stdout, status)
		default:
			return errors.New("Open LazyMind Desktop to start its local Agent service")
		}
	}
	if *ownerPID != 0 {
		return errors.New("--owner-pid requires assistant serve --desktop")
	}
	if os.Getenv("LAZYMIND_DESKTOP_OWNER_PID") != "" && action != "status" {
		return errors.New("Open LazyMind Desktop to manage its local Agent service")
	}
	client := assistantbridge.ClientOptions{ID: *clientID, ServerURL: *serverURL}
	switch action {
	case "serve":
		return serveAssistant(ctx, *address, false, *serverURL, stderr)
	case "start":
		status, err := assistantbridge.StartWithClient(ctx, *address, client)
		if err != nil {
			return err
		}
		return printJSON(stdout, status)
	case "status":
		status, err := assistantbridge.DeveloperHealthForClient(ctx, *address, client)
		if err != nil {
			return err
		}
		return printJSON(stdout, status)
	case "stop":
		if err := assistantbridge.ReleaseClient(ctx, client); err != nil {
			return err
		}
		return printJSON(stdout, map[string]any{"ok": true, "released": true})
	default:
		return fmt.Errorf("unsupported Assistant Bridge action %q", action)
	}
}

func serveAssistant(ctx context.Context, address string, desktop bool, serverURL string, stderr io.Writer) error {
	var home string
	if serverURL != "" {
		var err error
		home, err = connectorconfig.DeveloperEnvironmentHome(serverURL)
		if err != nil {
			return err
		}
		// Foreground serve runs in this process. Agent setup must resolve the
		// same directory as its HTTP handlers, including nested environments.
		if profile := os.Getenv("LAZYMIND_RUNTIME_PROFILE"); profile == connectorconfig.ComposeBridgeProfile || profile == connectorconfig.LocalBridgeProfile {
			err = os.Setenv("LAZYMIND_ASSISTANT_ORIGIN", serverURL)
		} else {
			err = os.Setenv("LAZYMIND_HOME", home)
		}
		if err != nil {
			return err
		}
	}
	store, err := credentials.NewStore(home, "")
	if err != nil {
		return err
	}
	if desktop {
		unlock, err := localfile.LockContext(ctx, filepath.Join(store.Directory(), "desktop-bridge.lock"))
		if err != nil {
			return err
		}
		defer unlock()
	}
	bridge, err := mcpbridge.New(store)
	if err != nil {
		return err
	}
	policy, err := executorpolicy.New(store.Directory())
	if err != nil {
		return err
	}
	server, err := assistantbridge.New(address, bridge, store, policy)
	if err != nil {
		return err
	}
	if desktop {
		if err := server.SetDesktopOwner(os.Getenv("LAZYMIND_DESKTOP_OWNER_ORIGIN")); err != nil {
			return err
		}
	} else if serverURL != "" {
		if err := server.SetDeveloperOrigin(serverURL); err != nil {
			return err
		}
	}
	api, err := coreapi.New(store)
	if err != nil {
		return err
	}
	provision := func(ctx context.Context, upgrade bool) {
		// Only an explicit developer start selects an updated package.
		// Restoring the previous build preserves the selected release.
		if self, selfErr := os.Executable(); selfErr == nil {
			var packageErr error
			if desktop {
				packageErr = workflowconnector.ProvisionDesktop(ctx, store.Directory(), self)
			} else {
				packageErr = workflowconnector.Provision(ctx, store.Directory(), self, upgrade)
			}
			if packageErr != nil {
				_, _ = fmt.Fprintln(stderr, "Workflow Connector package:", packageErr)
			}
		}
	}
	runHosts := func(ctx context.Context) {
		if hostErr := runAgentHosts(ctx, api, policy, []string{"codex", "cursor", "workbuddy"}, "", stderr); hostErr != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintln(stderr, "LazyMind Assistant host stopped:", hostErr)
		}
	}
	return server.Serve(ctx, provision, runHosts)
}

func runAgent(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) >= 2 && args[0] == "host" {
		action := strings.ToLower(args[1])
		if action != "run" && action != "status" {
			return errors.New("usage: lazymind agent host <run|status>")
		}
		flags := flag.NewFlagSet("agent host "+action, flag.ContinueOnError)
		flags.SetOutput(stderr)
		provider := flags.String("provider", "codex", "Chat Agent provider: codex, cursor, workbuddy, or all")
		agentBinary := flags.String("agent-bin", "", "selected external Agent CLI executable")
		ownerPID := flags.Int("owner-pid", 0, "exit when this direct parent process exits")
		if err := flags.Parse(args[2:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected agent host arguments")
		}
		credentialStore, err := credentials.NewStore("", "")
		if err != nil {
			return err
		}
		api, err := coreapi.New(credentialStore)
		if err != nil {
			return err
		}
		providers, err := hostProviders(*provider)
		if err != nil {
			return err
		}
		if len(providers) > 1 && strings.TrimSpace(*agentBinary) != "" {
			return errors.New("--agent-bin requires one explicit --provider")
		}
		if action == "status" {
			if *ownerPID != 0 {
				return errors.New("--owner-pid is only supported by agent host run")
			}
			statuses := make(map[string]any, len(providers))
			for _, name := range providers {
				var status map[string]any
				if err := api.DoJSON(ctx, "GET", "/external-chat/hosts/"+name+"/status", nil, &status); err != nil {
					return err
				}
				statuses[name] = status
			}
			if len(providers) == 1 {
				return printJSON(stdout, statuses[providers[0]])
			}
			return printJSON(stdout, map[string]any{"hosts": statuses})
		}
		policy, err := newExecutorPolicy()
		if err != nil {
			return err
		}
		hostCtx, stopOwnerWatch, err := contextWithOwnerProcess(
			ctx, *ownerPID, os.Getppid, ownerProcessPollInterval,
		)
		if err != nil {
			return err
		}
		defer stopOwnerWatch()
		return runAgentHosts(hostCtx, api, policy, providers, *agentBinary, stderr)
	}
	return errors.New("usage: lazymind agent host <run|status>")
}

func contextWithOwnerProcess(
	ctx context.Context,
	ownerPID int,
	parentPID func() int,
	pollInterval time.Duration,
) (context.Context, context.CancelFunc, error) {
	if ownerPID == 0 {
		return ctx, func() {}, nil
	}
	if ownerPID < 0 {
		return nil, nil, errors.New("--owner-pid must be a positive process ID")
	}
	if parentPID() != ownerPID {
		return nil, nil, fmt.Errorf("owner pid %d is not the current parent process", ownerPID)
	}
	ownerCtx, cancel := context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ownerCtx.Done():
				return
			case <-ticker.C:
				if parentPID() != ownerPID {
					cancel()
					return
				}
			}
		}
	}()
	return ownerCtx, cancel, nil
}

func hostProviders(value string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "codex":
		return []string{"codex"}, nil
	case "cursor":
		return []string{"cursor"}, nil
	case "workbuddy":
		return []string{"workbuddy"}, nil
	case "all":
		return []string{"codex", "cursor", "workbuddy"}, nil
	default:
		return nil, fmt.Errorf("unsupported external Agent provider %q", value)
	}
}

func newAgentRunner(ctx context.Context, provider, binary string) (chatagent.Runner, error) {
	switch provider {
	case "codex":
		return codex.NewChatRunnerWithContext(ctx, binary)
	case "cursor":
		return cursor.NewChatRunner(binary)
	case "workbuddy":
		return workbuddy.NewChatRunner(binary)
	default:
		return nil, fmt.Errorf("unsupported external Agent provider %q", provider)
	}
}

func runAgentHosts(ctx context.Context, api *coreapi.Client, policy *executorpolicy.Store, providers []string, binary string, stderr io.Writer) error {
	// This runs once per desktop/Assistant startup, rather than in a provider's
	// retry loop. A still-running older process must not republish its location.
	reconcileErr := assistantbridge.ReconcileInstallations(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if reconcileErr != nil {
		_, _ = fmt.Fprintln(stderr, "LazyMind Agent installation migration:", reconcileErr)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, len(providers))
	for _, provider := range providers {
		go func() { results <- runAgentProvider(runCtx, api, policy, provider, binary, stderr) }()
	}
	err := <-results
	cancel()
	for range providers[1:] {
		<-results
	}
	return err
}

func runAgentProvider(ctx context.Context, api *coreapi.Client, policy *executorpolicy.Store, provider, binary string, stderr io.Writer) error {
	lastDiscoveryError := ""
	for ctx.Err() == nil {
		runner, discoveryErr := newAgentRunner(ctx, provider, binary)
		if err := ctx.Err(); err != nil {
			return err
		}
		if discoveryErr != nil {
			if message := discoveryErr.Error(); message != lastDiscoveryError {
				_, _ = fmt.Fprintf(stderr, "LazyMind %s Agent unavailable: %v\n", provider, discoveryErr)
				lastDiscoveryError = message
			}
			host, err := chatagent.NewUnavailableHost(api, policy, provider, discoveryErr)
			if err != nil {
				return err
			}
			reportCtx, cancel := context.WithTimeout(ctx, agentDiscoveryRetryDelay)
			_ = host.Run(reportCtx)
			cancel()
			continue
		}

		lastDiscoveryError = ""
		host, err := chatagent.NewHost(api, runner, policy, provider)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stderr, "LazyMind external Agent host ready:", host)
		if err := host.Run(ctx); ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil {
			_, _ = fmt.Fprintf(stderr, "LazyMind %s Agent host stopped: %v\n", provider, err)
		}
		if !waitAgentDiscovery(ctx) {
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func waitAgentDiscovery(ctx context.Context) bool {
	timer := time.NewTimer(agentDiscoveryRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func runMCP(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "workflow-worker" {
		store, err := credentials.NewStore("", "")
		if err != nil {
			return err
		}
		return workflowmcp.RunToolWorker(ctx, store, args[1])
	}

	if len(args) == 1 && args[0] == "codex-workflow" {
		return runCodexWorkflowMCP(ctx)
	}
	if len(args) != 1 || args[0] != "proxy" {
		return errors.New("usage: lazymind mcp proxy")
	}
	store, err := credentials.NewStore("", "")
	if err != nil {
		return err
	}
	bridge, err := mcpbridge.New(store)
	if err != nil {
		return err
	}
	return bridge.RunStdio(ctx)
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func usage(out io.Writer) {
	_, _ = fmt.Fprint(out, `LazyMind external Agent connector

Usage:
  lazymind mcp proxy
  lazymind assistant <start|serve|status|stop>
  lazymind agent host <run|status> [--provider codex|cursor|workbuddy|all]

LazyMind Desktop manages local Agent services and connections in Settings ->
Assistants. Developers can start a separate Assistant Bridge on demand.
External Chat supports Codex, Cursor, and the CLI bundled with WorkBuddy.
Raccoon, TRAE Work, and DeepSeek Harness
remain MCP clients rather than Chat executors.
Internal Adapter commands are not a public CLI.
`)
}
