package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type RuntimeManager struct {
	runner                    CommandRunner
	execPath                  string
	now                       func() time.Time
	out                       io.Writer
	errOut                    io.Writer
	probeAPI                  func(port int, timeout time.Duration) bool
	probeLocalProxy           func(port int, timeout time.Duration) bool
	probeFrontend             func(port int, timeout time.Duration) bool
	probeAuth                 func(port int, timeout time.Duration) bool
	probeChannelGateway       func(port int, timeout time.Duration) bool
	probeCore                 func(port int, timeout time.Duration) bool
	probeScan                 func(port int, timeout time.Duration) bool
	probeFileWatch            func(port int, timeout time.Duration) bool
	probeSQLiteServer         func(port int, timeout time.Duration) bool
	waitHostReady             func(context.Context, RuntimeConfig, []AlgorithmServiceSpec) error
	runtimeReady              func(context.Context, RuntimeConfig, RuntimePaths) bool
	processScanner            localProcessScanner
	relocatePythonVenvs       func(RuntimeConfig, RuntimePaths) error
	pollInterval              time.Duration
	upTimeout                 time.Duration
	downTimeout               time.Duration
	processComposeDownTimeout time.Duration
	processCompose            *ProcessComposeManager
	localProxy                *LocalProxyManager
	authService               *AuthServiceManager
	channelGateway            *ChannelGatewayManager
	coreService               *CoreServiceManager
	scanControl               *ScanControlPlaneManager
	fileWatcher               *FileWatcherManager
	frontend                  *FrontendManager
	algorithm                 *AlgorithmServiceManager
	milvusLite                *MilvusLiteManager
	sqliteServer              *SQLiteServerManager
}

const (
	startupProgressInterval         = 10 * time.Second
	pythonPayloadProgressInterval   = time.Second
	maxAutomaticPortStartupAttempts = 3
)

type startupPortConflictError struct {
	Service string
	Address string
	Port    int
	Cause   error
}

func (e *startupPortConflictError) Error() string {
	return fmt.Sprintf(
		"%s could not bind %s:%d because the port was claimed during startup: %v",
		e.Service,
		e.Address,
		e.Port,
		e.Cause,
	)
}

func (e *startupPortConflictError) Unwrap() error {
	return e.Cause
}

func isStartupPortConflict(err error) bool {
	var conflict *startupPortConflictError
	return errors.As(err, &conflict)
}

func runtimePortConflictFailureContext(err error, paths RuntimePaths, attempt int) (runtimeFailureContext, bool) {
	var conflict *startupPortConflictError
	if !errors.As(err, &conflict) {
		return runtimeFailureContext{}, false
	}
	return runtimeFailureContext{
		Operation: runtimeDiagnosticOperationUp, Phase: runtimeDiagnosticPhasePreflight,
		Service: conflict.Service, LogPath: runtimeServiceLogPath(paths, conflict.Service),
		Address: conflict.Address, Port: conflict.Port, Attempt: attempt,
		MaxAttempts: runtimeStartupMaxAttempts(true),
	}, true
}

func runtimeStartupMaxAttempts(allowPortRetry bool) int {
	if !allowPortRetry || envBool(localPortsPinnedEnvVar, false) {
		return 1
	}
	return maxAutomaticPortStartupAttempts
}

type runtimeFailureFactError struct {
	Fact    string
	Cause   error
	Context runtimeFailureContext
}

func (e *runtimeFailureFactError) Error() string { return e.Cause.Error() }
func (e *runtimeFailureFactError) Unwrap() error { return e.Cause }

func runtimeFailureFact(err error) string {
	var factErr *runtimeFailureFactError
	if errors.As(err, &factErr) {
		return factErr.Fact
	}
	return ""
}

func runtimeFailureContextFromError(err error) (runtimeFailureContext, bool) {
	var factErr *runtimeFailureFactError
	if !errors.As(err, &factErr) {
		return runtimeFailureContext{}, false
	}
	context := factErr.Context
	if context.Operation == "" && context.Phase == "" && context.Service == "" && context.Fact == "" && len(context.BlockingServices) == 0 {
		return runtimeFailureContext{}, false
	}
	return context, true
}

func runtimeDownFailureContext(paths RuntimePaths, service string) runtimeFailureContext {
	context := runtimeFailureContext{
		Operation: runtimeDiagnosticOperationDown,
		Phase:     runtimeDiagnosticPhaseShutdown,
		Service:   service,
	}
	context.LogPath = runtimeServiceLogPath(paths, service)
	return context
}

func runtimeServiceLogPath(paths RuntimePaths, service string) string {
	switch service {
	case processComposeServiceName:
		return paths.LogFilePath
	case sqliteServerProcessName:
		return paths.SQLiteServerLog
	case localProxyProcessName:
		return paths.LocalProxyLog
	case authServiceProcessName:
		return paths.AuthServiceLog
	case channelGatewayProcessName:
		return paths.ChannelGatewayLog
	case coreProcessName:
		return paths.CoreLog
	case scanControlPlaneProcessName:
		return paths.ScanControlPlaneLog
	case fileWatcherProcessName:
		return paths.FileWatcherLog
	case frontendProcessName:
		return paths.FrontendLog
	case milvusLiteProcessName:
		return paths.MilvusLiteLog
	default:
		if service == "" {
			return ""
		}
		return algorithmLogPath(paths, service)
	}
}

func NewRuntimeManager(r CommandRunner, execPath string) *RuntimeManager {
	processCompose := NewProcessComposeManager(r, execPath)
	return &RuntimeManager{
		runner:                    r,
		execPath:                  execPath,
		now:                       time.Now,
		out:                       io.Discard,
		errOut:                    io.Discard,
		probeAPI:                  processCompose.ProbeAPI,
		probeLocalProxy:           localProxyHealthAlive,
		probeFrontend:             frontendHealthAlive,
		probeAuth:                 authServiceHealthAlive,
		probeChannelGateway:       channelGatewayHealthAlive,
		probeCore:                 coreServiceHealthAlive,
		probeScan:                 scanControlPlaneHealthAlive,
		probeFileWatch:            fileWatcherHealthAlive,
		probeSQLiteServer:         sqliteServerHealthAlive,
		waitHostReady:             waitForHostAlgorithmReadiness,
		runtimeReady:              nil,
		processScanner:            scanLocalRuntimeProcesses,
		relocatePythonVenvs:       relocateDesktopPythonVenvs,
		pollInterval:              2 * time.Second,
		upTimeout:                 envDuration(localUpTimeoutEnvVar, time.Duration(defaultLocalUpTimeout)*time.Second),
		downTimeout:               envDuration(localDownTimeoutEnvVar, time.Duration(defaultLocalDownTimeout)*time.Second),
		processComposeDownTimeout: envDuration(processComposeDownTimeoutEnvVar, time.Duration(defaultProcessComposeDownTimeout)*time.Second),
		processCompose:            processCompose,
		localProxy:                NewLocalProxyManager(r),
		authService:               NewAuthServiceManager(r),
		channelGateway:            NewChannelGatewayManager(r),
		coreService:               NewCoreServiceManager(r),
		scanControl:               NewScanControlPlaneManager(r),
		fileWatcher:               NewFileWatcherManager(r),
		frontend:                  NewFrontendManager(r),
		algorithm:                 NewAlgorithmServiceManager(r),
		milvusLite:                NewMilvusLiteManager(r),
		sqliteServer:              NewSQLiteServerManager(),
	}
}

func (m *RuntimeManager) SetOutput(out, errOut io.Writer) {
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	m.out = out
	m.errOut = errOut
}

func (m *RuntimeManager) progressf(format string, args ...any) {
	_, _ = fmt.Fprintf(m.out, format+"\n", args...)
}

func (m *RuntimeManager) startupEvent(event, phase string, startedAt time.Time, eventErr error) {
	m.startupEventWithDetails(event, phase, startedAt, eventErr, nil)
}

func (m *RuntimeManager) startupEventWithDetails(
	event, phase string,
	startedAt time.Time,
	eventErr error,
	details map[string]any,
) {
	payload := map[string]any{
		"event":     event,
		"phase":     phase,
		"timestamp": m.now().UTC().Format(time.RFC3339Nano),
	}
	for key, value := range details {
		payload[key] = value
	}
	if !startedAt.IsZero() {
		payload["elapsedMs"] = m.now().Sub(startedAt).Milliseconds()
	}
	if eventErr != nil {
		payload["error"] = eventErr.Error()
	}
	if raw, err := json.Marshal(payload); err == nil {
		m.progressf("[startup-event] %s", raw)
	}
}

func (m *RuntimeManager) startupCapabilityReady(capability string, frontendPort int) {
	payload := map[string]any{
		"event":        "capability.ready",
		"capability":   capability,
		"frontendPort": frontendPort,
		"timestamp":    m.now().UTC().Format(time.RFC3339Nano),
	}
	if raw, err := json.Marshal(payload); err == nil {
		m.progressf("[startup-event] %s", raw)
	}
}

func randomHexToken() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func runtimeServiceProcessAlive(paths RuntimePaths, service string) bool {
	registry, err := readLocalProcessRegistry(paths)
	if err != nil {
		return false
	}
	for _, record := range registry.Processes {
		if record.Service == service && localProcessBelongsToRuntime(record, paths) && processAlive(record.PID) {
			return true
		}
	}
	return false
}

func classifyStartupPortFailure(err error, paths RuntimePaths, service, address string, port int) error {
	if err == nil || port <= 0 || port >= 65536 {
		return err
	}
	if localPortAvailableOn(address, port) || runtimeServiceProcessAlive(paths, service) {
		return err
	}
	return &startupPortConflictError{
		Service: service,
		Address: address,
		Port:    port,
		Cause:   err,
	}
}

func validateRuntimeStartPorts(cfg RuntimeConfig) error {
	return validateRuntimeStartPortsWith(cfg, localPortAvailableOn)
}

func validateRuntimeStartPortsWith(cfg RuntimeConfig, available func(address string, port int) bool) error {
	if err := validatePinnedLocalPorts(cfg); err != nil {
		return err
	}
	if envBool(localPortsPinnedEnvVar, false) {
		return nil
	}
	for _, item := range resolvedLocalPorts(cfg) {
		if !available(item.address, item.port) {
			return &startupPortConflictError{
				Service: item.name,
				Address: item.address,
				Port:    item.port,
				Cause:   errors.New("port became unavailable after allocation"),
			}
		}
	}
	return nil
}

func classifyAlgorithmStartupPortFailure(err error, cfg RuntimeConfig, paths RuntimePaths, plan runtimeProcessPlan) error {
	if err == nil {
		return nil
	}
	if plan.includes(milvusLiteProcessName) {
		classified := classifyStartupPortFailure(err, paths, milvusLiteProcessName, "127.0.0.1", cfg.ModeProfile.VectorStore.Port)
		if isStartupPortConflict(classified) {
			return classified
		}
	}
	for _, spec := range plan.AlgorithmServices {
		classified := classifyStartupPortFailure(err, paths, spec.Name, "127.0.0.1", spec.Port)
		if isStartupPortConflict(classified) {
			return classified
		}
	}
	return err
}

func (m *RuntimeManager) Up(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) (resultErr error) {
	if err := recoverCommittedBootstrap(ctx, m, &cfg, &paths); err != nil {
		return err
	}
	if err := bindNativeStartup(ctx, &cfg, &paths, bootstrapTransaction(cfg), cfg.OwnerToken); err != nil {
		return err
	}
	storage := cloneUpdateStorage(paths.FrozenUpdateStorage)

	var state RuntimeState
	statePersisted := false
	failureContext := runtimeFailureContext{Operation: runtimeDiagnosticOperationUp, Phase: runtimeDiagnosticPhasePreflight}
	startupStartedAt := m.now()
	m.startupEvent("startup.started", "startup", startupStartedAt, nil)
	defer func() {
		if resultErr != nil {
			if marked, ok := runtimeFailureContextFromError(resultErr); ok {
				failureContext = marked
			}
			if fact := runtimeFailureFact(resultErr); fact != "" {
				failureContext.Fact = fact
			}
			resultErr = attachRuntimeDiagnostic(resultErr, failureContext)
			diagnostic, _ := runtimeDiagnosticFromError(resultErr)
			if statePersisted {
				if latest, err := readRuntimeState(paths.StateFile); err == nil && latest.OwnerToken == cfg.OwnerToken {
					state = latest
				}
				failureCfg := applyStateConfig(cfg, state)
				if runtimeFailureStateBelongsTo(paths, failureCfg) {
					state = newStateWithServiceStatus(state, failureCfg, "failed")
					state.OverallStatus = "failed"
					state.Diagnostic = diagnostic
					_ = writeRuntimeState(paths.StateFile, state)
				}
			}
			m.startupEventWithDetails("startup.failed.diagnostic", "startup", startupStartedAt, resultErr, map[string]any{
				"diagnostic": diagnostic,
			})
			m.startupEvent("startup.failed", "startup", startupStartedAt, resultErr)
			return
		}
		m.startupEvent("startup.completed", "startup", startupStartedAt, nil)
	}()
	if err := validateRequestedRuntimeOwner(cfg); err != nil {
		return err
	}
	freshCfg := cfg
	if err := ensureRuntimeDirs(cfg, paths); err != nil {
		return err
	}
	state, err := readOrNewState(paths, cfg)
	if err != nil {
		return err
	}
	if cfg.UpdateBootstrap != nil && state.OverallStatus == "stopped" {
		state.ProcessCompose.APIPort = 0
	}
	stateCfg := applyStateConfig(freshCfg, state)
	if freshCfg.UpdateStorage.Version == 2 {
		stateCfg.UpdateStorage.Version = 2
		stateCfg.UpdateStorage.VectorEngine = stateCfg.ModeProfile.VectorStore.Engine
		stateCfg.UpdateStorage.VectorPath = stateCfg.ModeProfile.VectorStore.DBPath
		stateCfg.UpdateStorage.LayoutSource = "resolved-runtime"
	}
	if storage != nil {
		if err := restoreRuntimeStorage(&stateCfg, &paths, storage); err != nil {
			return err
		}
	}
	if state.ProcessCompose.APIPort > 0 && m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond) {
		if err := activeRuntimeOwnershipError(state, cfg); err != nil {
			failureContext.Fact = runtimeFailureFactInstanceConflict
			failureContext.Service = processComposeServiceName
			failureContext.LogPath = runtimeServiceLogPath(paths, processComposeServiceName)
			return err
		}
	}
	windowsBootstrap := runtime.GOOS == "windows" && cfg.UpdateBootstrap != nil
	if !windowsBootstrap && m.isExistingRuntimeRunning(ctx, state, stateCfg, paths) {
		return m.reportExistingRuntime(ctx, state, stateCfg, paths)
	}
	releaseLock, err := acquireUpLock(paths)
	if err != nil {
		return err
	}
	defer releaseLock()
	if windowsBootstrap {
		if err := recheckWindowsBootstrapOwner(ctx, cfg, paths); err != nil {
			return err
		}
	}

	state, err = readOrNewState(paths, cfg)
	if err != nil {
		return err
	}
	if cfg.UpdateBootstrap != nil && state.OverallStatus == "stopped" {
		state.ProcessCompose.APIPort = 0
	}
	stateCfg = applyStateConfig(freshCfg, state)
	if freshCfg.UpdateStorage.Version == 2 {
		stateCfg.UpdateStorage.Version = 2
		stateCfg.UpdateStorage.VectorEngine = stateCfg.ModeProfile.VectorStore.Engine
		stateCfg.UpdateStorage.VectorPath = stateCfg.ModeProfile.VectorStore.DBPath
		stateCfg.UpdateStorage.LayoutSource = "resolved-runtime"
	}
	if storage != nil {
		if err := restoreRuntimeStorage(&stateCfg, &paths, storage); err != nil {
			return err
		}
	}
	if state.ProcessCompose.APIPort > 0 && m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond) {
		if err := activeRuntimeOwnershipError(state, cfg); err != nil {
			failureContext.Fact = runtimeFailureFactInstanceConflict
			failureContext.Service = processComposeServiceName
			failureContext.LogPath = runtimeServiceLogPath(paths, processComposeServiceName)
			return err
		}
	}
	if m.isExistingRuntimeRunning(ctx, state, stateCfg, paths) {
		return m.reportExistingRuntime(ctx, state, stateCfg, paths)
	}
	if err := m.stopStaleRuntimeIfNeeded(ctx, state, stateCfg, paths); err != nil {
		return err
	}
	m.stopOptionalLocalAssistantBridge(ctx, stateCfg, paths, state)
	if err := m.killStaleRuntimeProcesses(ctx, stateCfg, paths); err != nil {
		return err
	}
	failureContext.Phase = runtimeDiagnosticPhaseConfiguration
	if err := prepareScopedWindowsCredentials(paths); err != nil {
		return err
	}
	if err := prepareDesktopPythonComponents(ctx, cfg, paths); err != nil {
		return err
	}
	state.Runtime = cfg.Profile
	state.Profile = cfg.Profile
	state.OwnerToken = cfg.OwnerToken
	state.RepoRoot = cfg.RepoRoot
	state.ResourcesRoot = cfg.ResourcesRoot
	state.RuntimeRoot = cfg.RuntimeRoot
	committedTx, committedRelease := state.Config.NativeCommittedTx, state.Config.NativeCommittedReleaseID
	state.Config = snapshotRuntimeConfig(stateCfg)
	if storage != nil {
		state.Config.NativeCommittedTx, state.Config.NativeCommittedReleaseID = committedTx, committedRelease
	}
	state = newStateWithServiceStatus(state, stateCfg, "stopped")
	state.OverallStatus = "starting"
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		return err
	}
	statePersisted = true
	pythonPreparationStartedAt := m.now()
	failureContext.Phase = runtimeDiagnosticPhasePythonPayload
	m.progressf("checking bundled Python runtime payload")
	m.startupEvent("phase.started", "python-payload", pythonPreparationStartedAt, nil)
	lastPythonProgressAt := time.Time{}
	lastPythonProgressStage := ""
	if err := prepareBundledPythonRuntime(ctx, paths, func(progress pythonPayloadProgress) {
		now := m.now()
		atBoundary := progress.CompletedFiles == 0 || progress.CompletedFiles == progress.TotalFiles ||
			progress.Stage != lastPythonProgressStage
		if !atBoundary && !lastPythonProgressAt.IsZero() && now.Sub(lastPythonProgressAt) < pythonPayloadProgressInterval {
			return
		}
		lastPythonProgressAt = now
		lastPythonProgressStage = progress.Stage
		m.startupEventWithDetails("phase.progress", "python-payload", pythonPreparationStartedAt, nil, map[string]any{
			"stage":          progress.Stage,
			"completedFiles": progress.CompletedFiles,
			"totalFiles":     progress.TotalFiles,
			"completedBytes": progress.CompletedBytes,
			"totalBytes":     progress.TotalBytes,
			"completedRoots": progress.CompletedRoots,
			"totalRoots":     progress.TotalRoots,
			"retryAttempt":   progress.RetryAttempt,
			"retryElapsedMs": progress.RetryElapsed.Milliseconds(),
		})
	}); err != nil {
		m.startupEvent("phase.failed", "python-payload", pythonPreparationStartedAt, err)
		return fmt.Errorf("prepare bundled Python runtime after %s: %w", m.now().Sub(pythonPreparationStartedAt).Round(time.Millisecond), err)
	}
	m.startupEvent("phase.completed", "python-payload", pythonPreparationStartedAt, nil)
	m.progressf("bundled Python runtime check completed in %s", m.now().Sub(pythonPreparationStartedAt).Round(time.Millisecond))
	startupOptions := RuntimeConfigOptions{
		Profile:                cfg.Profile,
		MaintenanceMode:        cfg.MaintenanceMode,
		OwnerToken:             cfg.OwnerToken,
		RepoRoot:               paths.RepoRoot,
		RuntimeRoot:            cfg.RuntimeRoot,
		ResourcesRoot:          cfg.ResourcesRoot,
		installedLocalDataRoot: paths.installedLocalDataRoot,
	}
	freshCfg, paths, err = NewRuntimeConfigWithOptions(startupOptions)
	if err != nil {
		return err
	}
	if storage != nil {
		freshCfg.UpdateBootstrap = cfg.UpdateBootstrap
		if err := restoreRuntimeStorage(&freshCfg, &paths, storage); err != nil {
			return err
		}
	}
	if err := ensureRuntimeDirs(freshCfg, paths); err != nil {
		return err
	}
	failureContext.Phase = runtimeDiagnosticPhaseConfiguration
	if err := m.prepareStartupGitHubCLI(ctx, freshCfg, paths); err != nil {
		return err
	}
	if err := m.prepareStartupHistoryInjection(ctx, paths); err != nil {
		return err
	}

	relocationStartedAt := m.now()
	failureContext.Phase = runtimeDiagnosticPhasePythonRelocation
	m.progressf("checking relocatable desktop Python environments")
	m.startupEvent("phase.started", "python-relocation", relocationStartedAt, nil)
	if err := m.relocatePythonVenvs(freshCfg, paths); err != nil {
		m.startupEvent("phase.failed", "python-relocation", relocationStartedAt, err)
		return fmt.Errorf("desktop Python relocation failed after %s: %w", m.now().Sub(relocationStartedAt).Round(time.Millisecond), err)
	}
	m.startupEvent("phase.completed", "python-relocation", relocationStartedAt, nil)
	m.progressf("desktop Python environment check completed in %s", m.now().Sub(relocationStartedAt).Round(time.Millisecond))
	failureContext.Phase = runtimeDiagnosticPhaseConfiguration
	if err := ensureLazyLLMSource(ctx, m.runner, paths.RepoRoot, freshCfg.Profile); err != nil {
		return err
	}
	m.prepareDesktopCluster(ctx, freshCfg, paths)
	if err := ctx.Err(); err != nil {
		return err
	}
	// Configuration and Python setup have consumed this CLI's verified files.
	// The supervisor authenticates service callers and pins its own inputs.
	if err := checkActionRecord(ctx); err != nil {
		return err
	}
	releaseActionPins(ctx)
	for attempt := 1; attempt <= maxAutomaticPortStartupAttempts; attempt++ {
		attemptCfg, attemptPaths, configErr := NewRuntimeConfigWithOptions(startupOptions)
		if configErr != nil {
			return configErr
		}
		if storage != nil {
			attemptCfg.UpdateBootstrap = cfg.UpdateBootstrap
			if err := restoreRuntimeStorage(&attemptCfg, &attemptPaths, storage); err != nil {
				return err
			}
		}
		if err := ensureRuntimeDirs(attemptCfg, attemptPaths); err != nil {
			return err
		}
		if err := validateRuntimeStartPorts(attemptCfg); err != nil {
			if !isStartupPortConflict(err) || envBool(localPortsPinnedEnvVar, false) || attempt == maxAutomaticPortStartupAttempts {
				if portContext, ok := runtimePortConflictFailureContext(err, attemptPaths, attempt); ok {
					failureContext = portContext
				}
				return err
			}
			m.progressf("port allocation changed before startup; retrying with a fresh port map (%d/%d): %v", attempt, maxAutomaticPortStartupAttempts, err)
			continue
		}
		failureContext.Phase = runtimeDiagnosticPhaseSupervisorStart
		attemptErr := m.startRuntimeAttempt(ctx, attempt, attemptCfg, attemptPaths, &state)
		if attemptErr == nil {
			return nil
		}
		if !isStartupPortConflict(attemptErr) || envBool(localPortsPinnedEnvVar, false) || attempt == maxAutomaticPortStartupAttempts {
			return attemptErr
		}
		m.progressf("port conflict detected during startup; cleaning up attempt %d/%d before reallocating: %v", attempt, maxAutomaticPortStartupAttempts, attemptErr)
		if cleanupErr := m.cleanupFailedStartupAttempt(attemptCfg, attemptPaths); cleanupErr != nil {
			return fmt.Errorf("cleanup failed startup after %v: %w", attemptErr, cleanupErr)
		}
	}
	return errors.New("local runtime exhausted automatic port allocation attempts")
}

func (m *RuntimeManager) startRuntimeAttempt(ctx context.Context, attempt int, cfg RuntimeConfig, paths RuntimePaths, state *RuntimeState) (resultErr error) {
	plan := buildRuntimeProcessPlan(cfg)
	m.printPortResolutionSummary(cfg)
	if err := writeServiceEndpointFiles(paths, serviceEndpointsFromConfig(cfg)); err != nil {
		return err
	}

	token, err := randomHexToken()
	if err != nil {
		return err
	}
	if err := os.WriteFile(paths.RunDirTokenFile, []byte(token), 0o600); err != nil {
		return err
	}

	m.progressf("preparing local runtime directories and process-compose config")
	generatedFile, err := os.Create(paths.GeneratedConfig)
	if err != nil {
		return err
	}
	if err := m.processCompose.WriteGeneratedConfig(generatedFile, paths.RepoRoot, paths, cfg, paths.RunDirTokenFile, cfg.ProcessComposePort); err != nil {
		_ = generatedFile.Close()
		return err
	}
	if err := generatedFile.Close(); err != nil {
		return err
	}

	state.Profile = cfg.Profile
	state.OwnerToken = cfg.OwnerToken
	state.RepoRoot = cfg.RepoRoot
	state.ResourcesRoot = cfg.ResourcesRoot
	state.RuntimeRoot = cfg.RuntimeRoot
	state.ProcessCompose.APIPort = cfg.ProcessComposePort
	state.ProcessCompose.APIRoot = "http://127.0.0.1:" + strconv.Itoa(cfg.ProcessComposePort)
	state.ProcessCompose.TokenFile = paths.RunDirTokenFile
	state.Config = snapshotRuntimeConfig(cfg)
	*state = newStateWithServiceStatus(*state, cfg, "starting")
	state.OverallStatus = "starting"
	state.Diagnostic = nil
	if err := writeRuntimeState(paths.StateFile, *state); err != nil {
		return err
	}
	allowPortRetry := true
	fail := func(startErr error, failureCtx runtimeFailureContext) error {
		failureCtx.Operation = runtimeDiagnosticOperationUp
		failureCtx.Attempt = attempt
		failureCtx.MaxAttempts = runtimeStartupMaxAttempts(allowPortRetry)
		if fact := runtimeFailureFact(startErr); fact != "" {
			failureCtx.Fact = fact
		}
		return attachRuntimeDiagnostic(startErr, failureCtx)
	}
	attemptContext := func(phase, service, address, path string, port int, timeout time.Duration) runtimeFailureContext {
		failureCtx := runtimeFailureContext{
			Operation: runtimeDiagnosticOperationUp, Phase: phase, Service: service,
			LogPath: runtimeServiceLogPath(paths, service), Address: address, Port: port,
			TimeoutMs: timeout.Milliseconds(), Attempt: attempt,
			MaxAttempts: runtimeStartupMaxAttempts(allowPortRetry),
		}
		if path != "" {
			failureCtx.HealthURL = fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
		}
		return failureCtx
	}
	classifyPortFailure := func(startErr error, failureCtx runtimeFailureContext, service, address string, port int) error {
		classified := classifyStartupPortFailure(startErr, paths, service, address, port)
		if allowPortRetry || !isStartupPortConflict(classified) {
			return classified
		}
		diagnostic := classifyRuntimeFailure(classified, failureCtx)
		return &runtimeDiagnosticError{Cause: startErr, Diagnostic: &diagnostic}
	}

	m.progressf("starting process-compose supervisor on 127.0.0.1:%d", cfg.ProcessComposePort)
	var identityServer *startupIdentityServer
	if _, realSupervisor := m.processCompose.runner.(*ExecRunner); realSupervisor {
		identityServer = newStartupIdentityServer(ctx, cfg, paths)
	}
	if identityServer != nil {
		defer identityServer.cancel()
	}
	resultsDir := ""
	cleanupResults := func() {
		if resultsDir != "" {
			_ = os.RemoveAll(resultsDir)
			resultsDir = ""
		}
	}
	if runtime.GOOS == "windows" && cfg.UpdateBootstrap != nil {
		resultsDir, err = os.MkdirTemp(paths.RunDir, bootstrapResultsPrefix)
		if err != nil {
			return err
		}
		defer cleanupResults()
	}
	if err := m.processCompose.startSupervisor(ctx, cfg, paths, identityServer, resultsDir); err != nil {
		failureCtx := attemptContext(runtimeDiagnosticPhaseSupervisorStart, processComposeServiceName, "127.0.0.1", "", cfg.ProcessComposePort, 15*time.Second)
		return fail(classifyPortFailure(err, failureCtx, processComposeServiceName, "127.0.0.1", cfg.ProcessComposePort), failureCtx)
	}

	m.progressf("waiting for process-compose API on 127.0.0.1:%d", cfg.ProcessComposePort)
	if !m.waitForProcessComposeAPI(ctx, cfg.ProcessComposePort, 15*time.Second) {
		err := fmt.Errorf("process-compose API did not become ready on port %d", cfg.ProcessComposePort)
		failureCtx := attemptContext(runtimeDiagnosticPhaseSupervisorStart, processComposeServiceName, "127.0.0.1", "", cfg.ProcessComposePort, 15*time.Second)
		if ctx.Err() == nil {
			failureCtx.Fact = runtimeFailureFactHealthTimeout
		}
		return fail(classifyPortFailure(err, failureCtx, processComposeServiceName, "127.0.0.1", cfg.ProcessComposePort), failureCtx)
	}
	m.progressf("process-compose API ready on 127.0.0.1:%d", cfg.ProcessComposePort)

	logCtx, stopLogs := context.WithCancel(ctx)
	logErrCh := make(chan error, 1)
	go func() {
		logErrCh <- m.processCompose.FollowLogs(logCtx, cfg, paths, m.out, m.errOut)
	}()

	stopLogs()
	select {
	case logErr := <-logErrCh:
		if logErr != nil {
			return fail(logErr, attemptContext(runtimeDiagnosticPhaseSupervisorStart, processComposeServiceName, "127.0.0.1", "", cfg.ProcessComposePort, 0))
		}
	default:
	}
	startupCtx := ctx
	var stopMonitor func()
	if runtime.GOOS == "windows" && cfg.UpdateBootstrap != nil {
		ctx, stopMonitor = monitorBootstrapServices(ctx, cfg.ProcessComposePort, token, plan, resultsDir)
		defer func() {
			stopMonitor()
			var exit *bootstrapServiceExit
			if errors.As(context.Cause(ctx), &exit) {
				details := attemptContext(runtimeDiagnosticPhaseServiceReadiness, exit.Service, "", "", 0, m.upTimeout)
				details.Fact = runtimeFailureFactProcessExited
				resultErr = fail(exit, details)
			}
		}()
	}
	if plan.includes(sqliteServerProcessName) {
		if err := m.waitForSQLiteServerHealthy(ctx, cfg.SQLiteServerPort, m.upTimeout); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, sqliteServerProcessName, "127.0.0.1", sqliteServerHealthPath, cfg.SQLiteServerPort, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, sqliteServerProcessName, "127.0.0.1", cfg.SQLiteServerPort), failureCtx)
		}
	}
	if plan.includes(localProxyProcessName) {
		if err := m.waitForLocalProxyHealthy(ctx, cfg.LocalProxy.Port, m.upTimeout); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, localProxyProcessName, cfg.LocalProxy.Address, "/_local/healthz", cfg.LocalProxy.Port, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, localProxyProcessName, cfg.LocalProxy.Address, cfg.LocalProxy.Port), failureCtx)
		}
	}
	if cfg.Profile == "desktop" && plan.includes(frontendProcessName) {
		if err := m.waitForFrontendHealthy(ctx, cfg.FrontendPort, m.upTimeout); err != nil {
			address := "127.0.0.1"
			if cfg.NetworkProfile == "lan" {
				address = "0.0.0.0"
			}
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, frontendProcessName, address, "/", cfg.FrontendPort, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, frontendProcessName, address, cfg.FrontendPort), failureCtx)
		}
	}
	if plan.includes(authServiceProcessName) {
		if err := m.waitForAuthServiceHealthy(ctx, cfg.AuthService.Port, m.upTimeout, paths.AuthServicePIDFile); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, authServiceProcessName, "127.0.0.1", authServiceHealthPath, cfg.AuthService.Port, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, authServiceProcessName, "127.0.0.1", cfg.AuthService.Port), failureCtx)
		}
	}
	if cfg.Profile == "desktop" && plan.includes(frontendProcessName) && plan.includes(authServiceProcessName) {
		m.startupCapabilityReady("home", cfg.FrontendPort)
		// A normal Desktop may already be loading this frontend. Do not tear it
		// down for an automatic retry after publishing the capability; occupied
		// downstream ports were already covered by the all-service preflight.
		allowPortRetry = cfg.MaintenanceMode == installerWarmupMaintenanceMode
	}
	if plan.includes(channelGatewayProcessName) {
		if err := m.waitForChannelGatewayHealthy(ctx, cfg.ChannelGateway.Port, m.upTimeout); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, channelGatewayProcessName, "127.0.0.1", "/readyz", cfg.ChannelGateway.Port, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, channelGatewayProcessName, "127.0.0.1", cfg.ChannelGateway.Port), failureCtx)
		}
	}
	if plan.includes(coreProcessName) {
		if err := m.waitForCoreHealthy(ctx, cfg.LocalProxy.CoreHostPort, m.upTimeout); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, coreProcessName, "127.0.0.1", "/health", cfg.LocalProxy.CoreHostPort, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, coreProcessName, "127.0.0.1", cfg.LocalProxy.CoreHostPort), failureCtx)
		}
	}
	if plan.includes(scanControlPlaneProcessName) {
		if err := m.waitForScanControlPlaneHealthy(ctx, cfg.LocalProxy.ScanHostPort, m.upTimeout); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, scanControlPlaneProcessName, "127.0.0.1", "/health", cfg.LocalProxy.ScanHostPort, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, scanControlPlaneProcessName, "127.0.0.1", cfg.LocalProxy.ScanHostPort), failureCtx)
		}
	}
	if plan.includes(fileWatcherProcessName) {
		if err := m.waitForFileWatcherHealthy(ctx, cfg.FileWatcher.Port, m.upTimeout); err != nil {
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, fileWatcherProcessName, "127.0.0.1", "/health", cfg.FileWatcher.Port, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, fileWatcherProcessName, "127.0.0.1", cfg.FileWatcher.Port), failureCtx)
		}
	}
	if waitErr := m.waitHostAlgorithmsReady(ctx, cfg, plan.AlgorithmServices); waitErr != nil {
		failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, algoProcessName, "127.0.0.1", "", cfg.Algorithm.ProcessorPort, m.upTimeout)
		classified := classifyAlgorithmStartupPortFailure(waitErr, cfg, paths, plan)
		if portContext, ok := runtimePortConflictFailureContext(classified, paths, attempt); ok {
			failureCtx.Service = portContext.Service
			failureCtx.LogPath = portContext.LogPath
			failureCtx.Address = portContext.Address
			failureCtx.Port = portContext.Port
		}
		if !allowPortRetry {
			if isStartupPortConflict(classified) {
				diagnostic := classifyRuntimeFailure(classified, failureCtx)
				return &runtimeDiagnosticError{Cause: waitErr, Diagnostic: &diagnostic}
			}
			return fail(waitErr, failureCtx)
		}
		return fail(classified, failureCtx)
	}
	if plan.includes(algoProcessName) {
		if err := markAlgorithmRegistrationVersion(cfg, paths); err != nil {
			return fail(fmt.Errorf("record algorithm registration version: %w", err), attemptContext(runtimeDiagnosticPhaseConfiguration, algoProcessName, "", "", 0, 0))
		}
	}
	if plan.includes(frontendProcessName) {
		if err := m.waitForFrontendHealthy(ctx, cfg.FrontendPort, m.upTimeout); err != nil {
			address := "127.0.0.1"
			if cfg.NetworkProfile == "lan" {
				address = "0.0.0.0"
			}
			failureCtx := attemptContext(runtimeDiagnosticPhaseServiceReadiness, frontendProcessName, address, "/", cfg.FrontendPort, m.upTimeout)
			return fail(classifyPortFailure(err, failureCtx, frontendProcessName, address, cfg.FrontendPort), failureCtx)
		}
	}

	if stopMonitor != nil {
		stopMonitor()
		cleanupResults()
		var exit *bootstrapServiceExit
		if errors.As(context.Cause(ctx), &exit) {
			return exit
		}
	}
	*state = newStateWithServiceStatus(*state, cfg, "running")
	state.OverallStatus = "ready"
	state.Diagnostic = nil
	state.UpdatedAt = m.now().UTC().Format(time.RFC3339)
	if identityServer != nil {
		identityServer.stopAccepting()
	}
	if err := writeRuntimeState(paths.StateFile, *state); err != nil {
		return err
	}
	m.startOptionalLocalAssistantBridge(ctx, cfg, paths)
	m.printReadySummary(cfg)
	if cfg.MaintenanceMode == installerWarmupMaintenanceMode {
		return nil
	}
	if cfg.Profile == "desktop" {
		return m.waitForDesktopRuntimeStop(startupCtx, paths)
	}
	return nil
}

func (m *RuntimeManager) cleanupFailedStartupAttempt(cfg RuntimeConfig, paths RuntimePaths) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := m.rememberRuntimeProcesses(cfg, paths); err != nil {
		return err
	}
	if processComposeSupervisorAlive(paths) {
		if m.probeAPI(cfg.ProcessComposePort, 500*time.Millisecond) {
			_ = m.processCompose.Down(cleanupCtx, cfg, paths, m.out, m.errOut)
		}
		if processComposeSupervisorAlive(paths) {
			_ = m.stopProcessComposeSupervisor(cleanupCtx, paths)
		}
	}
	return m.killStaleRuntimeProcesses(cleanupCtx, cfg, paths)
}

func runtimeFailureStateBelongsTo(paths RuntimePaths, cfg RuntimeConfig) bool {
	state, err := readRuntimeState(paths.StateFile)
	if err != nil {
		return false
	}
	return activeRuntimeOwnershipError(state, cfg) == nil
}

func (m *RuntimeManager) Warmup(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) (err error) {
	if cfg.MaintenanceMode != installerWarmupMaintenanceMode {
		return fmt.Errorf("warmup requires maintenance mode %q", installerWarmupMaintenanceMode)
	}
	if err := bindNativeStartup(ctx, &cfg, &paths, bootstrapTransaction(cfg), cfg.OwnerToken); err != nil {
		return err
	}
	defer func() {
		downErr := m.Down(context.Background(), cfg, paths)
		if err == nil && downErr != nil {
			err = downErr
		}
	}()
	return m.Up(ctx, cfg, paths)
}

func ensureRuntimeDirs(cfg RuntimeConfig, paths RuntimePaths) error {
	if err := paths.EnsureAllDirs(); err != nil {
		return err
	}
	if buildRuntimeProcessPlan(cfg).includes(fileWatcherProcessName) {
		if err := os.MkdirAll(cfg.FileWatcher.WatchHostDir, 0o755); err != nil {
			return fmt.Errorf("create local document scan directory: %w", err)
		}
	}
	return nil
}

func (m *RuntimeManager) waitForDesktopRuntimeStop(ctx context.Context, paths RuntimePaths) error {
	m.progressf("desktop runtime monitor active")
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()
	for {
		state, err := readRuntimeState(paths.StateFile)
		if err == nil && (state.OverallStatus == "stopped" || state.OverallStatus == "failed") {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *RuntimeManager) waitForAuthServiceHealthy(ctx context.Context, port int, timeout time.Duration, pidFile string) error {
	const exitConfirmationChecks = 3
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	observedPID := 0
	exitedChecks := 0
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, authServiceHealthPath)
	nextReport := m.now().Add(startupProgressInterval)
	m.progressf("waiting for auth-service health: %s", url)
	for {
		if m.probeAuth(port, time.Second) {
			m.progressf("auth-service ready: %s", url)
			return nil
		}
		pid := readPIDFileQuiet(pidFile)
		if pid > 0 && processAlive(pid) {
			observedPID = pid
			exitedChecks = 0
		} else if observedPID > 0 && (pid == 0 || pid == observedPID) {
			exitedChecks++
		} else if pid != observedPID {
			// A dead PID that was never observed alive belongs to an earlier
			// runtime attempt. Ignore it while the replacement process starts.
			observedPID = 0
			exitedChecks = 0
		}
		if exitedChecks >= exitConfirmationChecks {
			return &runtimeFailureFactError{Fact: runtimeFailureFactProcessExited, Cause: fmt.Errorf("auth-service process exited before becoming healthy")}
		}
		if !m.now().Before(nextReport) {
			m.progressf("still waiting for auth-service health: %s", url)
			nextReport = m.now().Add(startupProgressInterval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return &runtimeFailureFactError{Fact: runtimeFailureFactHealthTimeout, Cause: fmt.Errorf("auth-service health check timed out on port %d", port)}
		case <-ticker.C:
		}
	}
}

func (m *RuntimeManager) waitForChannelGatewayHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeChannelGateway, port, channelGatewayProcessName, "/readyz", timeout)
}

func (m *RuntimeManager) waitForSQLiteServerHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeSQLiteServer, port, sqliteServerProcessName, sqliteServerHealthPath, timeout)
}

func (m *RuntimeManager) waitForLocalProxyHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeLocalProxy, port, localProxyProcessName, "/_local/healthz", timeout)
}

func (m *RuntimeManager) waitForFrontendHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeFrontend, port, frontendProcessName, "/", timeout)
}

func (m *RuntimeManager) waitForCoreHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeCore, port, "core", "/health", timeout)
}

func (m *RuntimeManager) waitForScanControlPlaneHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeScan, port, scanControlPlaneProcessName, "/health", timeout)
}

func (m *RuntimeManager) waitForFileWatcherHealthy(ctx context.Context, port int, timeout time.Duration) error {
	return m.waitForServiceProbeReady(ctx, m.probeFileWatch, port, fileWatcherProcessName, "/health", timeout)
}

func (m *RuntimeManager) waitForServiceProbeReady(ctx context.Context, probe func(int, time.Duration) bool, port int, service string, path string, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	nextReport := m.now().Add(startupProgressInterval)
	m.progressf("waiting for %s health: %s", service, url)
	for {
		if probe(port, time.Second) {
			m.progressf("%s ready: %s", service, url)
			return nil
		}
		if !m.now().Before(nextReport) {
			m.progressf("still waiting for %s health: %s", service, url)
			nextReport = m.now().Add(startupProgressInterval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return &runtimeFailureFactError{Fact: runtimeFailureFactHealthTimeout, Cause: fmt.Errorf("%s health check timed out on port %d", service, port)}
		case <-ticker.C:
		}
	}
}

func (m *RuntimeManager) waitHostAlgorithmsReady(ctx context.Context, cfg RuntimeConfig, specs []AlgorithmServiceSpec) error {
	m.progressf("waiting for host algorithm services")
	monitorCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.reportHostAlgorithmReadiness(monitorCtx, cfg, specs)
	}()

	waitErr := m.waitHostReady(ctx, cfg, specs)
	cancel()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
	}
	if waitErr != nil {
		if runtimeFailureFact(waitErr) == "" && !errors.Is(waitErr, context.Canceled) && !errors.Is(waitErr, context.DeadlineExceeded) {
			return &runtimeFailureFactError{Fact: runtimeFailureFactHealthTimeout, Cause: waitErr}
		}
		return waitErr
	}
	m.progressf("host algorithm services ready")
	return nil
}

func (m *RuntimeManager) reportHostAlgorithmReadiness(ctx context.Context, cfg RuntimeConfig, specs []AlgorithmServiceSpec) {
	m.progressf("host algorithm status: %s", hostAlgorithmReadinessSummary(ctx, cfg, specs))
	ticker := time.NewTicker(startupProgressInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.progressf("host algorithm status: %s", hostAlgorithmReadinessSummary(ctx, cfg, specs))
		}
	}
}

func hostAlgorithmReadinessSummary(ctx context.Context, cfg RuntimeConfig, specs []AlgorithmServiceSpec) string {
	statuses := make([]string, 0, len(specs)+2)
	if cfg.ModeProfile.VectorStore.ManagedProcess {
		statuses = append(statuses, readinessLabel(milvusLiteProcessName, tcpOK(ctx, "127.0.0.1", cfg.ModeProfile.VectorStore.Port, 500*time.Millisecond)))
	}
	for _, spec := range specs {
		url := fmt.Sprintf("http://127.0.0.1:%d%s", spec.Port, spec.HealthPath)
		statuses = append(statuses, readinessLabel(spec.Name, httpOK(ctx, url, 500*time.Millisecond)))
	}
	for _, spec := range specs {
		if spec.Name == algoProcessName {
			registrationURL := fmt.Sprintf("http://127.0.0.1:%d/algo/list", cfg.Algorithm.ProcessorPort)
			registrationCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			statuses = append(statuses, readinessLabel("algorithm-registration", algorithmRegistered(registrationCtx, registrationURL)))
			cancel()
			break
		}
	}
	return strings.Join(statuses, ", ")
}

func readinessLabel(name string, ready bool) string {
	status := "waiting"
	if ready {
		status = "ready"
	}
	return name + "=" + status
}

func localProxyHealthAlive(port int, timeout time.Duration) bool {
	return httpOK(context.Background(), fmt.Sprintf("http://127.0.0.1:%d/_local/healthz", port), timeout)
}

func frontendHealthAlive(port int, timeout time.Duration) bool {
	return httpOK(context.Background(), fmt.Sprintf("http://127.0.0.1:%d/", port), timeout)
}

func channelGatewayHealthAlive(port int, timeout time.Duration) bool {
	return httpOK(context.Background(), fmt.Sprintf("http://127.0.0.1:%d/readyz", port), timeout)
}

func (m *RuntimeManager) Down(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) (resultErr error) {
	var bridgeErr error
	defer func() {
		if bridgeErr != nil {
			resultErr = errors.Join(resultErr, bridgeErr)
		}
	}()

	shutdownStartedAt := m.now()
	var state RuntimeState
	stateLoaded := false
	failureContext := runtimeDownFailureContext(paths, "")
	defer func() {
		if resultErr == nil {
			return
		}
		resultErr = attachRuntimeDiagnostic(resultErr, failureContext)
		diagnostic, _ := runtimeDiagnosticFromError(resultErr)
		if stateLoaded && runtimeFailureStateBelongsTo(paths, cfg) {
			state = newStateWithServiceStatus(state, cfg, "failed")
			state.OverallStatus = "failed"
			state.Diagnostic = diagnostic
			_ = writeRuntimeState(paths.StateFile, state)
		}
		m.startupEventWithDetails("shutdown.failed.diagnostic", "shutdown", shutdownStartedAt, resultErr, map[string]any{
			"diagnostic": diagnostic,
		})
		m.startupEvent("shutdown.failed", "shutdown", shutdownStartedAt, resultErr)
	}()
	if err := validateRequestedRuntimeOwner(cfg); err != nil {
		return err
	}
	if cfg.Profile == "local" && os.Getenv(localAssistantBridgeEnv) == "stop" {
		bridgeErr = m.LocalAssistantBridge(context.WithoutCancel(ctx), "stop", cfg, paths)
	}
	if err := paths.EnsureAllDirs(); err != nil {
		return err
	}
	state, err := readOrNewState(paths, cfg)
	if err != nil {
		return err
	}
	stateLoaded = true
	if err := activeRuntimeOwnershipError(state, cfg); err != nil {
		active := claimsRuntimeRunning(state) ||
			(state.ProcessCompose.APIPort > 0 && m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond)) ||
			processComposeSupervisorAlive(paths)
		if active {
			failureContext = runtimeDownFailureContext(paths, processComposeServiceName)
			failureContext.Fact = runtimeFailureFactInstanceConflict
			return err
		}
		m.progressf("runtime state belongs to another profile or instance; skipping shutdown")
		return nil
	}
	cfg = applyStateConfig(cfg, state)
	if err := m.rememberRuntimeProcesses(cfg, paths); err != nil {
		return err
	}
	plan := buildRuntimeProcessPlan(cfg)
	if state.ProcessCompose.APIPort > 0 {
		cfg.ProcessComposePort = state.ProcessCompose.APIPort
	}
	var downErr error
	recordFailure := func(err error, context runtimeFailureContext) {
		if err == nil || downErr != nil {
			return
		}
		if marked, ok := runtimeFailureContextFromError(err); ok {
			context = marked
		}
		if fact := runtimeFailureFact(err); fact != "" {
			context.Fact = fact
		}
		downErr = err
		failureContext = context
	}
	apiAlive := m.probeAPI(cfg.ProcessComposePort, 500*time.Millisecond)
	bundledSupervisorMissing := false
	if cfg.Profile == "desktop" && paths.buildRootIsBundledResources() {
		_, err := os.Stat(processComposeCommand(paths))
		bundledSupervisorMissing = os.IsNotExist(err)
	}
	fallbackCleanup := !apiAlive || bundledSupervisorMissing
	if apiAlive && !bundledSupervisorMissing {
		processComposeTimeout := m.effectiveProcessComposeDownTimeout()
		m.progressf("stopping process-compose on 127.0.0.1:%d (timeout %s)", cfg.ProcessComposePort, processComposeTimeout)
		downCtx, cancel := context.WithTimeout(ctx, processComposeTimeout)
		defer cancel()
		recordFailure(m.processComposeDownWithProgress(downCtx, cfg, paths), runtimeDownFailureContext(paths, processComposeServiceName))
		fallbackCleanup = downErr != nil
	} else if !apiAlive {
		m.progressf("process-compose API not reachable on 127.0.0.1:%d; skipping process-compose down", cfg.ProcessComposePort)
	} else {
		m.progressf("bundled process-compose executable was removed; using recorded-process cleanup")
	}
	if !fallbackCleanup {
		recordFailure(m.killStaleRuntimeProcesses(context.Background(), cfg, paths), runtimeDownFailureContext(paths, ""))
		if err := m.waitForRuntimeStopped(ctx, cfg, paths, false); err != nil {
			m.progressf("process-compose supervisor still reachable; stopping recorded supervisor process")
			recordFailure(m.stopProcessComposeSupervisor(context.Background(), paths), runtimeDownFailureContext(paths, processComposeServiceName))
			recordFailure(m.waitForRuntimeStopped(ctx, cfg, paths, false), runtimeDownFailureContext(paths, processComposeServiceName))
		}
	} else {
		if downErr != nil {
			m.progressf("process-compose down failed; running fallback local runtime cleanup")
		} else {
			m.progressf("running fallback local runtime cleanup")
		}
		fallbackErr := error(nil)
		fallbackFailureContext := runtimeFailureContext{}
		recordFallbackFailure := func(err error, context runtimeFailureContext) {
			if err == nil || fallbackErr != nil {
				return
			}
			if marked, ok := runtimeFailureContextFromError(err); ok {
				context = marked
			}
			if fact := runtimeFailureFact(err); fact != "" {
				context.Fact = fact
			}
			fallbackErr = err
			fallbackFailureContext = context
		}
		if apiAlive {
			recordFallbackFailure(m.stopProcessComposeSupervisor(context.Background(), paths), runtimeDownFailureContext(paths, processComposeServiceName))
		}
		recordFallbackFailure(m.killStaleRuntimeProcesses(context.Background(), cfg, paths), runtimeDownFailureContext(paths, ""))
		if plan.includes(frontendProcessName) {
			m.progressf("stopping frontend Caddy on 127.0.0.1:%d", cfg.FrontendPort)
			recordFallbackFailure(m.frontend.Down(ctx, cfg, paths), runtimeDownFailureContext(paths, frontendProcessName))
		}
		if plan.includes(localProxyProcessName) {
			m.progressf("stopping Local Gateway proxy on 127.0.0.1:%d", cfg.LocalProxy.Port)
			recordFallbackFailure(m.localProxy.Down(ctx, cfg, paths), runtimeDownFailureContext(paths, localProxyProcessName))
		}
		for _, spec := range plan.AlgorithmServices {
			m.progressf("stopping algorithm process %s", spec.Name)
			recordFallbackFailure(m.algorithm.Down(ctx, paths, spec.Name), runtimeDownFailureContext(paths, spec.Name))
		}
		if plan.includes(milvusLiteProcessName) {
			m.progressf("stopping Milvus Lite process")
			recordFallbackFailure(m.milvusLite.Down(ctx, paths), runtimeDownFailureContext(paths, milvusLiteProcessName))
		}
		if plan.includes(coreProcessName) {
			m.progressf("stopping core service on 127.0.0.1:%d", cfg.LocalProxy.CoreHostPort)
			recordFallbackFailure(m.coreService.Down(ctx, cfg, paths), runtimeDownFailureContext(paths, coreProcessName))
		}
		if plan.includes(scanControlPlaneProcessName) {
			m.progressf("stopping scan-control-plane on 127.0.0.1:%d", cfg.LocalProxy.ScanHostPort)
			recordFallbackFailure(m.scanControl.Down(ctx, paths), runtimeDownFailureContext(paths, scanControlPlaneProcessName))
		}
		if plan.includes(fileWatcherProcessName) {
			m.progressf("stopping file-watcher on 127.0.0.1:%d", cfg.FileWatcher.Port)
			recordFallbackFailure(m.fileWatcher.Down(ctx, paths), runtimeDownFailureContext(paths, fileWatcherProcessName))
		}
		if plan.includes(authServiceProcessName) {
			m.progressf("stopping auth-service on 127.0.0.1:%d", cfg.AuthService.Port)
			recordFallbackFailure(m.authService.Down(ctx, cfg, paths), runtimeDownFailureContext(paths, authServiceProcessName))
		}
		if plan.includes(channelGatewayProcessName) {
			m.progressf("stopping channel-gateway on 127.0.0.1:%d", cfg.ChannelGateway.Port)
			recordFallbackFailure(m.channelGateway.Down(ctx, paths), runtimeDownFailureContext(paths, channelGatewayProcessName))
		}
		if fallbackErr == nil {
			recordFallbackFailure(m.killStaleRuntimeProcesses(context.Background(), cfg, paths), runtimeDownFailureContext(paths, ""))
		}
		if fallbackErr == nil {
			recordFallbackFailure(m.waitForRuntimeStopped(ctx, cfg, paths, false), runtimeDownFailureContext(paths, processComposeServiceName))
		}
		downErr = fallbackErr
		failureContext = fallbackFailureContext
		if downErr == nil {
			m.progressf("fallback local runtime cleanup completed")
		}
	}
	if downErr != nil {
		return downErr
	}
	// A remaining proxy listener is a shutdown failure. It must not trigger
	// the supervisor's PID-file fallback after that supervisor has stopped.
	if runtime.GOOS == "windows" && cfg.Profile == "desktop" && cfg.LocalProxy.Port > 0 {
		if err := m.waitForRuntimeStopped(ctx, cfg, paths, true); err != nil {
			failureContext = runtimeDownFailureContext(paths, localProxyProcessName)
			return err
		}
	}
	state = newStateWithServiceStatus(state, cfg, "stopped")
	state.OverallStatus = "stopped"
	state.Diagnostic = nil
	state.UpdatedAt = m.now().UTC().Format(time.RFC3339)
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		return err
	}
	_, _ = io.WriteString(m.out, "local runtime stopped\n")
	return nil
}

func (m *RuntimeManager) processComposeDownWithProgress(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- m.processCompose.Down(ctx, cfg, paths, m.out, m.errOut)
	}()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	nextReport := m.now().Add(5 * time.Second)
	for {
		select {
		case err := <-errCh:
			return err
		case <-ticker.C:
			apiAlive := cfg.ProcessComposePort > 0 && m.probeAPI(cfg.ProcessComposePort, 500*time.Millisecond)
			supervisorAlive := processComposeSupervisorAlive(paths)
			if !apiAlive && !supervisorAlive {
				m.progressf("process-compose supervisor stopped on 127.0.0.1:%d", cfg.ProcessComposePort)
				return nil
			}
			if !m.now().Before(nextReport) {
				m.progressf(
					"still waiting for process-compose down on 127.0.0.1:%d: api=%s supervisor=%s; service logs: %s",
					cfg.ProcessComposePort,
					aliveLabel(apiAlive),
					aliveLabel(supervisorAlive),
					displayPath(paths.RepoRoot, paths.LogsDir),
				)
				nextReport = m.now().Add(5 * time.Second)
			}
		case <-ctx.Done():
			m.progressf("process-compose down timed out on 127.0.0.1:%d; switching to fallback cleanup", cfg.ProcessComposePort)
			select {
			case err := <-errCh:
				return err
			case <-time.After(1 * time.Second):
				return ctx.Err()
			}
		}
	}
}

func processComposeSupervisorAlive(paths RuntimePaths) bool {
	pid, err := readPIDFile(paths.ProcessComposePIDFile)
	return err == nil && pid > 0 && processAlive(pid)
}

func aliveLabel(alive bool) string {
	if alive {
		return "alive"
	}
	return "stopped"
}

func (m *RuntimeManager) effectiveProcessComposeDownTimeout() time.Duration {
	timeout := m.processComposeDownTimeout
	if timeout <= 0 {
		timeout = time.Duration(defaultProcessComposeDownTimeout) * time.Second
	}
	if m.downTimeout > 0 && timeout > m.downTimeout {
		return m.downTimeout
	}
	return timeout
}

func (m *RuntimeManager) isExistingRuntimeRunning(ctx context.Context, state RuntimeState, cfg RuntimeConfig, paths RuntimePaths) bool {
	return state.ProcessCompose.APIPort > 0 &&
		m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond) &&
		m.checkRuntimeReady(ctx, cfg, paths)
}

func (m *RuntimeManager) stopStaleRuntimeIfNeeded(ctx context.Context, state RuntimeState, cfg RuntimeConfig, paths RuntimePaths) error {
	if !claimsRuntimeRunning(state) {
		return nil
	}
	if state.ProcessCompose.APIPort <= 0 || !m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond) {
		return nil
	}
	if m.checkRuntimeReady(ctx, cfg, paths) {
		return nil
	}
	staleCfg := cfg
	staleCfg.ProcessComposePort = state.ProcessCompose.APIPort
	downCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err := m.processCompose.Down(downCtx, staleCfg, paths, m.out, m.errOut)
	if err != nil {
		_ = m.stopProcessComposeSupervisor(context.Background(), paths)
		_ = m.killStaleRuntimeProcesses(context.Background(), cfg, paths)
	}
	return nil
}

func (m *RuntimeManager) killStaleRuntimeProcesses(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	startedAt := m.now()
	for pass := 1; ; pass++ {
		records, err := m.runtimeCleanupRecords(cfg, paths)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			if pass > 1 {
				m.progressf("orphan process cleanup verified in %s", m.now().Sub(startedAt).Round(time.Millisecond))
			}
			return nil
		}
		m.progressf("stopping %d orphan local runtime process(es), pass %d: %s", len(records), pass, summarizeLocalProcessRecords(records))
		if err := rememberLocalProcessRecords(paths, records); err != nil {
			return err
		}
		if err := stopLocalProcessRecords(ctx, records); err != nil {
			return err
		}
		cleanupLocalProcessRecords(paths, records)
		if m.now().Sub(startedAt) >= 15*time.Second {
			remaining, scanErr := discoverLocalRuntimeProcessesChecked(paths, cfg, m.processScanner)
			if scanErr != nil {
				return scanErr
			}
			if len(remaining) > 0 {
				return fmt.Errorf("local runtime process cleanup timed out after 15s: %s", summarizeLocalProcessRecords(remaining))
			}
			return nil
		}
	}
}

func (m *RuntimeManager) runtimeCleanupRecords(cfg RuntimeConfig, paths RuntimePaths) ([]LocalProcessRecord, error) {
	return discoverLocalRuntimeProcessesWithDiagnostics(paths, cfg, m.processScanner, func(record LocalProcessRecord) {
		m.progressf("skipping unowned local runtime candidate pid=%d executable=%s", record.PID, record.Executable)
	})
}

func (m *RuntimeManager) rememberRuntimeProcesses(cfg RuntimeConfig, paths RuntimePaths) error {
	records, err := m.runtimeCleanupRecords(cfg, paths)
	if err != nil {
		return err
	}
	return rememberLocalProcessRecords(paths, records)
}

func (m *RuntimeManager) stopProcessComposeSupervisor(ctx context.Context, paths RuntimePaths) error {
	pid, err := readPIDFile(paths.ProcessComposePIDFile)
	if err != nil {
		return err
	}
	if pid <= 0 {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(paths.ProcessComposePIDFile)
		return nil
	}
	if err := stopSupervisorProcess(pid); err != nil {
		_ = proc.Signal(os.Interrupt)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = forceKillProcessTree(pid)
			return ctx.Err()
		case <-deadline.C:
			_ = forceKillProcessTree(pid)
			_ = os.Remove(paths.ProcessComposePIDFile)
			return nil
		case <-ticker.C:
			if !processAlive(pid) {
				_ = os.Remove(paths.ProcessComposePIDFile)
				return nil
			}
		}
	}
}

func (m *RuntimeManager) checkRuntimeReady(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) bool {
	if m.runtimeReady != nil {
		return m.runtimeReady(ctx, cfg, paths)
	}
	plan := buildRuntimeProcessPlan(cfg)
	for _, name := range plan.HostProcesses {
		if !m.plannedServiceHealthy(ctx, cfg, name, AlgorithmServiceSpec{}) {
			return false
		}
	}
	for _, spec := range plan.AlgorithmServices {
		if !m.plannedServiceHealthy(ctx, cfg, spec.Name, spec) {
			return false
		}
	}
	return true
}

func (m *RuntimeManager) plannedServiceHealthy(ctx context.Context, cfg RuntimeConfig, name string, spec AlgorithmServiceSpec) bool {
	switch name {
	case sqliteServerProcessName:
		return m.probeSQLiteServer(cfg.SQLiteServerPort, 500*time.Millisecond)
	case localProxyProcessName:
		return m.probeLocalProxy(cfg.LocalProxy.Port, 500*time.Millisecond)
	case authServiceProcessName:
		return m.probeAuth(cfg.AuthService.Port, 500*time.Millisecond)
	case channelGatewayProcessName:
		return m.probeChannelGateway(cfg.ChannelGateway.Port, 500*time.Millisecond)
	case frontendProcessName:
		return m.probeFrontend(cfg.FrontendPort, 500*time.Millisecond)
	case coreProcessName:
		return m.probeCore(cfg.LocalProxy.CoreHostPort, 500*time.Millisecond)
	case scanControlPlaneProcessName:
		return m.probeScan(cfg.LocalProxy.ScanHostPort, 500*time.Millisecond)
	case fileWatcherProcessName:
		return m.probeFileWatch(cfg.FileWatcher.Port, 500*time.Millisecond)
	case milvusLiteProcessName:
		return tcpOK(ctx, "127.0.0.1", cfg.ModeProfile.VectorStore.Port, 500*time.Millisecond)
	default:
		return spec.Port > 0 && httpOK(ctx, fmt.Sprintf("http://127.0.0.1:%d%s", spec.Port, spec.HealthPath), 500*time.Millisecond)
	}
}

func claimsRuntimeRunning(state RuntimeState) bool {
	svc := state.Services[processComposeServiceName]
	return state.OverallStatus == "ready" || state.OverallStatus == "running" || state.OverallStatus == "starting" ||
		svc.Status == "running" || svc.Status == "starting"
}

func (m *RuntimeManager) reportExistingRuntime(ctx context.Context, state RuntimeState, cfg RuntimeConfig, paths RuntimePaths) error {
	state = newStateWithServiceStatus(state, cfg, "running")
	state.OverallStatus = "ready"
	state.Diagnostic = nil
	state.UpdatedAt = m.now().UTC().Format(time.RFC3339)
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		return err
	}
	m.startOptionalLocalAssistantBridge(ctx, cfg, paths)
	_, _ = fmt.Fprintf(m.out, "local runtime already running\nprocess-compose: %s\n", state.ProcessCompose.APIRoot)
	return nil
}

func (m *RuntimeManager) waitForProcessComposeAPI(ctx context.Context, port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if m.probeAPI(port, 500*time.Millisecond) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (m *RuntimeManager) waitForRuntimeStopped(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, checkProxyPort bool) error {
	timeout := m.downTimeout
	if timeout <= 0 {
		timeout = time.Duration(defaultLocalDownTimeout) * time.Second
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()
	nextReport := m.now()
	m.progressf("waiting up to %s for local runtime processes to stop", timeout)

	for {
		apiAlive := cfg.ProcessComposePort > 0 && m.probeAPI(cfg.ProcessComposePort, 500*time.Millisecond)
		proxyAlive := checkProxyPort && tcpOK(ctx, "127.0.0.1", cfg.LocalProxy.Port, 500*time.Millisecond)
		authAlive := false
		if _, statErr := os.Stat(paths.AuthServicePIDFile); statErr == nil && cfg.AuthService.Port > 0 {
			authAlive = m.probeAuth(cfg.AuthService.Port, 500*time.Millisecond)
		}
		sqliteAlive := false
		if _, statErr := os.Stat(paths.SQLiteServerPIDFile); statErr == nil && cfg.SQLiteServerPort > 0 {
			sqliteAlive = m.probeSQLiteServer(cfg.SQLiteServerPort, 500*time.Millisecond)
		}
		milvusAlive := false
		if _, statErr := os.Stat(paths.MilvusLitePIDFile); statErr == nil && cfg.ModeProfile.VectorStore.ManagedProcess && cfg.ModeProfile.VectorStore.Port > 0 {
			milvusAlive = tcpOK(ctx, "127.0.0.1", cfg.ModeProfile.VectorStore.Port, 500*time.Millisecond)
		}
		if !apiAlive && !proxyAlive && !authAlive && !sqliteAlive && !milvusAlive {
			if checkProxyPort {
				return ctx.Err()
			}
			return nil
		}
		if !m.now().Before(nextReport) {
			blockers := make([]string, 0, 5)
			if apiAlive {
				blockers = append(blockers, "process-compose API")
			}
			if proxyAlive {
				blockers = append(blockers, localProxyProcessName)
			}
			if authAlive {
				blockers = append(blockers, "auth-service")
			}
			if sqliteAlive {
				blockers = append(blockers, sqliteServerProcessName)
			}
			if milvusAlive {
				blockers = append(blockers, "Milvus Lite")
			}
			if len(blockers) == 0 {
				blockers = append(blockers, "runtime probes")
			}
			m.progressf("still waiting for local runtime to stop: %s", strings.Join(blockers, ", "))
			nextReport = m.now().Add(5 * time.Second)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			blockers := make([]string, 0, 4)
			if apiAlive {
				blockers = append(blockers, processComposeServiceName)
			}
			if proxyAlive {
				blockers = append(blockers, localProxyProcessName)
			}
			if authAlive {
				blockers = append(blockers, authServiceProcessName)
			}
			if sqliteAlive {
				blockers = append(blockers, sqliteServerProcessName)
			}
			if milvusAlive {
				blockers = append(blockers, milvusLiteProcessName)
			}
			records, _ := discoverLocalRuntimeProcessesChecked(paths, cfg, m.processScanner)
			blockers = mergeRuntimeStopBlockers(blockers, records)
			return &runtimeFailureFactError{
				Fact:  runtimeFailureFactStopTimeout,
				Cause: fmt.Errorf("timed out after %s waiting for local runtime to stop", timeout),
				Context: runtimeFailureContext{
					Operation:        runtimeDiagnosticOperationDown,
					Phase:            runtimeDiagnosticPhaseShutdownVerification,
					Fact:             runtimeFailureFactStopTimeout,
					Service:          processComposeServiceName,
					LogPath:          paths.LogFilePath,
					TimeoutMs:        timeout.Milliseconds(),
					BlockingServices: blockers,
				},
			}
		case <-ticker.C:
		}
	}
}

func mergeRuntimeStopBlockers(blockers []string, records []LocalProcessRecord) []string {
	merged := append([]string(nil), blockers...)
	for _, record := range records {
		if service := strings.TrimSpace(record.Service); service != "" {
			merged = append(merged, service)
		}
	}
	sort.Strings(merged)
	return uniqueStrings(merged)
}

func (m *RuntimeManager) printReadySummary(cfg RuntimeConfig) {
	_, _ = fmt.Fprintf(m.out, "local runtime ready\n")
	_, _ = fmt.Fprintf(m.out, "process-compose: http://127.0.0.1:%d\n", cfg.ProcessComposePort)
	_, _ = fmt.Fprintf(m.out, "sqlite-server: http://127.0.0.1:%d\n", cfg.SQLiteServerPort)
	_, _ = fmt.Fprintf(m.out, "frontend: %s\n", frontendOrigin(cfg.FrontendPort))
	if cfg.NetworkProfile == "lan" {
		if ip := firstLANIPv4(); ip != "" {
			_, _ = fmt.Fprintf(m.out, "frontend LAN: http://%s:%d\n", ip, cfg.FrontendPort)
		}
	}
	_, _ = fmt.Fprintf(m.out, "status: local-runtime-manager status --json\n")
}

func (m *RuntimeManager) printPortResolutionSummary(cfg RuntimeConfig) {
	for _, resolution := range cfg.PortResolutions {
		name := resolution.Name
		if name == "" {
			name = "local service"
		}
		envName := resolution.EnvName
		if envName == "" {
			envName = "default"
		}
		_, _ = fmt.Fprintf(
			m.errOut,
			"local port moved: %s %s preferred %d, using %d (%s)\n",
			name,
			envName,
			resolution.RequestedPort,
			resolution.ResolvedPort,
			resolution.Reason,
		)
	}
}

func validatePinnedLocalPorts(cfg RuntimeConfig) error {
	if !envBool(localPortsPinnedEnvVar, false) {
		return nil
	}
	seen := map[int]string{}
	for _, item := range resolvedLocalPorts(cfg) {
		if previous, ok := seen[item.port]; ok {
			return &startupPortConflictError{
				Service: item.name, Address: item.address, Port: item.port,
				Cause: fmt.Errorf("local ports are pinned but %s and %s both resolve to port %d", previous, item.name, item.port),
			}
		}
		seen[item.port] = item.name
		if !localPortAvailableOn(item.address, item.port) {
			return &startupPortConflictError{
				Service: item.name, Address: item.address, Port: item.port,
				Cause: fmt.Errorf("local ports are pinned and %s port %d is already in use; unset %s or choose a free port", item.name, item.port, localPortsPinnedEnvVar),
			}
		}
	}
	return nil
}

type localPortItem struct {
	name    string
	port    int
	address string
}

func resolvedLocalPorts(cfg RuntimeConfig) []localPortItem {
	frontendAddress := "127.0.0.1"
	if cfg.NetworkProfile == "lan" {
		frontendAddress = "0.0.0.0"
	}
	items := []localPortItem{
		{name: "process-compose", port: cfg.ProcessComposePort, address: "127.0.0.1"},
		{name: sqliteServerProcessName, port: cfg.SQLiteServerPort, address: "127.0.0.1"},
		{name: "frontend", port: cfg.FrontendPort, address: frontendAddress},
		{name: "local-proxy", port: cfg.LocalProxy.Port, address: "127.0.0.1"},
		{name: "auth-service", port: cfg.AuthService.Port, address: "127.0.0.1"},
		{name: channelGatewayProcessName, port: cfg.ChannelGateway.Port, address: "127.0.0.1"},
		{name: "core", port: cfg.LocalProxy.CoreHostPort, address: "127.0.0.1"},
		{name: "scan-control-plane", port: cfg.LocalProxy.ScanHostPort, address: "127.0.0.1"},
		{name: "file-watcher", port: cfg.FileWatcher.Port, address: "127.0.0.1"},
		{name: "postgres", port: cfg.Algorithm.PostgresPort, address: "127.0.0.1"},
		{name: "document-service", port: cfg.Algorithm.DocPort, address: "127.0.0.1"},
		{name: "processor-server", port: cfg.Algorithm.ProcessorPort, address: "127.0.0.1"},
		{name: "lazyllm-algo", port: cfg.Algorithm.AlgoPort, address: "127.0.0.1"},
		{name: "processor-worker", port: cfg.Algorithm.WorkerPort, address: "127.0.0.1"},
		{name: "chat", port: cfg.Algorithm.ChatPort, address: "127.0.0.1"},
		{name: "milvus-lite", port: cfg.ModeProfile.VectorStore.Port, address: "127.0.0.1"},
		{name: "opensearch", port: cfg.Algorithm.OpenSearchPort, address: "127.0.0.1"},
	}
	if cfg.Algorithm.EnableEvo {
		items = append(items, localPortItem{name: "evo-api", port: cfg.Algorithm.EvoPort, address: "127.0.0.1"})
	}
	if cfg.MaintenanceMode != installerWarmupMaintenanceMode && cfg.Algorithm.RouterPortPoolStart > 0 {
		end := cfg.Algorithm.RouterPortPoolEnd
		if end < cfg.Algorithm.RouterPortPoolStart {
			end = cfg.Algorithm.RouterPortPoolStart
		}
		for port := cfg.Algorithm.RouterPortPoolStart; port <= end; port++ {
			items = append(items, localPortItem{name: "router-port-pool", port: port, address: "127.0.0.1"})
		}
	}
	if cfg.MaintenanceMode == installerWarmupMaintenanceMode {
		filtered := items[:0]
		for _, item := range items {
			switch item.name {
			case "scan-control-plane", "file-watcher", "processor-worker":
				continue
			default:
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	return items
}

func firstLANIPv4() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	candidates := make([]lanIPv4Candidate, 0, len(interfaces))
	for _, networkInterface := range interfaces {
		addrs, addrErr := networkInterface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch value := addr.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			candidates = append(candidates, lanIPv4Candidate{
				name:  networkInterface.Name,
				flags: networkInterface.Flags,
				ip:    ip,
			})
		}
	}
	return selectLANIPv4(candidates)
}

type lanIPv4Candidate struct {
	name  string
	flags net.Flags
	ip    net.IP
}

func selectLANIPv4(candidates []lanIPv4Candidate) string {
	var virtualFallback string
	for _, candidate := range candidates {
		ip := candidate.ip.To4()
		if ip == nil || ip.IsLoopback() || candidate.flags&net.FlagLoopback != 0 || candidate.flags&net.FlagUp == 0 {
			continue
		}
		name := strings.ToLower(candidate.name)
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "virbr") {
			if virtualFallback == "" {
				virtualFallback = ip.String()
			}
			continue
		}
		return ip.String()
	}
	return virtualFallback
}

func acquireUpLock(paths RuntimePaths) (func(), error) {
	if runtime.GOOS != "windows" {
		return acquireUpLockFile(paths, upLockProcessAlive)
	}
	var release func()
	err := withFileLock(paths.StateFile+".lock", func() error {
		var err error
		release, err = acquireUpLockFile(paths, startupUpLockProcessAlive)
		return err
	})
	return release, err
}

func acquireUpLockFile(paths RuntimePaths, ownerAlive func(string) (bool, error)) (func(), error) {
	for {
		f, err := os.OpenFile(paths.UpLockFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if os.IsExist(err) {
				alive, readErr := ownerAlive(paths.UpLockFile)
				if runtime.GOOS == "windows" && os.IsNotExist(readErr) {
					continue
				}
				if readErr != nil {
					return nil, fmt.Errorf("local runtime startup lock could not be read: %w", readErr)
				}
				if alive {
					return nil, &runtimeFailureFactError{
						Fact:  runtimeFailureFactInstanceConflict,
						Cause: fmt.Errorf("local runtime startup is already in progress (lock: %s)", paths.UpLockFile),
						Context: runtimeFailureContext{
							Operation: runtimeDiagnosticOperationUp, Phase: runtimeDiagnosticPhasePreflight,
							Fact: runtimeFailureFactInstanceConflict, Service: processComposeServiceName,
							LogPath: runtimeServiceLogPath(paths, processComposeServiceName),
						},
					}
				}
				if err := os.Remove(paths.UpLockFile); runtime.GOOS == "windows" && err != nil && !os.IsNotExist(err) {
					return nil, err
				}
				continue
			}
			return nil, err
		}

		released := false
		release := func() {
			if released {
				return
			}
			released = true
			_ = f.Close()
			_ = os.Remove(paths.UpLockFile)
		}
		if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
			release()
			return nil, err
		}
		if err := f.Close(); err != nil {
			release()
			return nil, err
		}
		return func() {
			if released {
				return
			}
			released = true
			_ = os.Remove(paths.UpLockFile)
		}, nil
	}
}

func upLockProcessAlive(lockFile string) (bool, error) {
	raw, err := os.ReadFile(lockFile)
	if err != nil {
		return false, err
	}
	return pidFileProcessAlive(raw), nil
}

func envDuration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	return fallback
}

func (m *RuntimeManager) Status(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, asJSON bool) (string, error) {
	_ = ctx
	state, persistedState, err := readStatusState(paths, cfg)
	if err != nil {
		return "", err
	}
	cfg = applyStateConfig(cfg, state)
	if state.Profile == "" {
		state.Profile = cfg.Profile
	}
	if state.RepoRoot == "" {
		state.RepoRoot = cfg.RepoRoot
	}
	if state.ResourcesRoot == "" {
		state.ResourcesRoot = cfg.ResourcesRoot
	}
	if state.RuntimeRoot == "" {
		state.RuntimeRoot = cfg.RuntimeRoot
	}

	resp := StatusResponse{
		Runtime:        state.Profile,
		Profile:        state.Profile,
		OwnerMatched:   cfg.Profile == "desktop" && cfg.OwnerToken != "" && cfg.OwnerToken == state.OwnerToken,
		OverallStatus:  state.OverallStatus,
		RepoRoot:       state.RepoRoot,
		ResourcesRoot:  state.ResourcesRoot,
		BuildRoot:      cfg.BuildRoot,
		RuntimeRoot:    state.RuntimeRoot,
		DataDir:        paths.DataDir,
		LogsDir:        paths.LogsDir,
		ProcessCompose: state.ProcessCompose,
		Config:         snapshotRuntimeConfig(cfg),
		Services:       state.Services,
		Diagnostic:     state.Diagnostic,
		PersistedState: persistedState,
	}
	resp.Services = normalizeRuntimeServices(resp.Services, cfg)
	plan := buildRuntimeProcessPlan(cfg)

	if m.probeAPI(state.ProcessCompose.APIPort, 500*time.Millisecond) {
		s := resp.Services[processComposeServiceName]
		s.Status = "running"
		resp.Services[processComposeServiceName] = s
		hostHealthy := true
		for _, name := range plan.HostProcesses {
			svc := resp.Services[name]
			if m.plannedServiceHealthy(ctx, cfg, name, AlgorithmServiceSpec{}) {
				svc.Status = "running"
			} else {
				hostHealthy = false
				if svc.Status == "running" || svc.Status == "starting" {
					svc.Status = "stale"
				} else if svc.Status == "" || svc.Status == "unknown" {
					svc.Status = "stopped"
				}
			}
			resp.Services[name] = svc
		}
		for _, spec := range plan.AlgorithmServices {
			svc := resp.Services[spec.Name]
			if m.plannedServiceHealthy(ctx, cfg, spec.Name, spec) {
				svc.Status = "running"
			} else {
				hostHealthy = false
				if svc.Status == "running" || svc.Status == "starting" {
					svc.Status = "stale"
				} else if svc.Status == "" || svc.Status == "unknown" {
					svc.Status = "stopped"
				}
			}
			resp.Services[spec.Name] = svc
		}
		resp.OverallStatus = processComposeRuntimeStatus(state.OverallStatus, hostHealthy)
	} else {
		if m.checkRuntimeReady(ctx, cfg, paths) {
			resp.OverallStatus = "ready"
			s := resp.Services[processComposeServiceName]
			if s.Status == "running" || s.Status == "starting" || s.Status == "stale" {
				s.Status = "stopped"
			}
			resp.Services[processComposeServiceName] = s
		} else if resp.OverallStatus == "ready" || resp.OverallStatus == "running" || resp.OverallStatus == "starting" {
			resp.OverallStatus = "stale"
		} else if resp.OverallStatus == "" {
			resp.OverallStatus = "stopped"
		}
		if resp.OverallStatus != "ready" {
			s := resp.Services[processComposeServiceName]
			if s.Status == "running" || s.Status == "starting" {
				s.Status = "stale"
			} else if s.Status == "" || s.Status == "unknown" {
				s.Status = "stopped"
			}
			resp.Services[processComposeServiceName] = s
		}
	}
	if resp.OverallStatus != "failed" {
		resp.Diagnostic = nil
	}

	if !asJSON {
		return m.humanStatus(resp), nil
	}
	b, err := json.MarshalIndent(resp, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func updateProbedService(services map[string]RuntimeServiceState, name string, healthy bool) bool {
	service := services[name]
	service.Kind = "host-process"
	if healthy {
		service.Status = "running"
		services[name] = service
		return true
	}
	if service.Status == "running" || service.Status == "starting" {
		service.Status = "stale"
	} else {
		service.Status = "stopped"
	}
	services[name] = service
	return false
}

func processComposeRuntimeStatus(stateStatus string, hostHealthy bool) string {
	if stateStatus == "failed" {
		if hostHealthy {
			return "ready"
		}
		return "failed"
	}
	if !hostHealthy {
		return "stale"
	}
	if stateStatus == "" || stateStatus == "failed" || stateStatus == "stale" || stateStatus == "stopped" {
		return "ready"
	}
	return stateStatus
}

func (m *RuntimeManager) humanStatus(resp StatusResponse) string {
	lines := []string{
		fmt.Sprintf("runtime: %s", resp.Runtime),
		fmt.Sprintf("profile: %s", resp.Profile),
		fmt.Sprintf("overallStatus: %s", resp.OverallStatus),
		fmt.Sprintf("repoRoot: %s", resp.RepoRoot),
		fmt.Sprintf("resourcesRoot: %s", resp.ResourcesRoot),
		fmt.Sprintf("buildRoot: %s", resp.BuildRoot),
		fmt.Sprintf("runtimeRoot: %s", resp.RuntimeRoot),
		fmt.Sprintf("dataDir: %s", resp.DataDir),
		fmt.Sprintf("logsDir: %s", resp.LogsDir),
	}
	for name, svc := range resp.Services {
		lines = append(lines, fmt.Sprintf("%s.kind=%s status=%s", name, svc.Kind, svc.Status))
	}
	return strings.Join(lines, "\n") + "\n"
}
