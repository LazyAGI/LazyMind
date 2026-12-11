package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	algorithmHealthTimeout = 15 * time.Minute
	tiktokenReadyFileName  = "tiktoken-gpt2.ready"
)

func lazyLLMVersion(repoRoot string) (string, error) {
	if version := strings.TrimSpace(os.Getenv("LAZYMIND_LAZYLLM_VERSION")); version != "" {
		return version, nil
	}
	path := filepath.Join(repoRoot, "LAZYLLM_VERSION")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read LazyLLM version from %s: %w", path, err)
	}
	version := strings.TrimSpace(string(data))
	if version == "" {
		return "", fmt.Errorf("LazyLLM version file %s is empty", path)
	}
	return version, nil
}

type AlgorithmServiceSpec struct {
	Name       string
	Module     []string
	Port       int
	HealthPath string
}

type AlgorithmServiceManager struct {
	runner CommandRunner
}

func NewAlgorithmServiceManager(r CommandRunner) *AlgorithmServiceManager {
	return &AlgorithmServiceManager{runner: r}
}

func algorithmProcessSpecs(cfg AlgorithmConfig) []AlgorithmServiceSpec {
	specs := []AlgorithmServiceSpec{
		{Name: processorServerProcessName, Module: []string{"-m", "lazymind.processor.service.server"}, Port: cfg.ProcessorPort, HealthPath: "/ready"},
		{Name: processorWorkerProcessName, Module: []string{"-m", "lazymind.processor.service.worker"}, Port: cfg.WorkerPort, HealthPath: "/ready"},
		{Name: algoProcessName, Module: []string{"-m", "lazymind.parsing.app"}, Port: cfg.AlgoPort, HealthPath: "/docs"},
		{Name: docServerProcessName, Module: []string{filepath.Join("backend", "core", "doc", "doc_server.py"), "--port", strconv.Itoa(cfg.DocPort), "--parser-url", fmt.Sprintf("http://127.0.0.1:%d", cfg.ProcessorPort)}, Port: cfg.DocPort, HealthPath: "/v1/ready"},
		{Name: chatProcessName, Module: []string{"-m", "lazymind.chat.app", "--host", "0.0.0.0", "--port", strconv.Itoa(cfg.ChatPort)}, Port: cfg.ChatPort, HealthPath: "/health"},
	}
	if cfg.EnableEvo {
		specs = append(specs, AlgorithmServiceSpec{
			Name:       evoProcessName,
			Module:     []string{"-m", "uvicorn", "evo.service.api:get_app", "--factory", "--host", "127.0.0.1", "--port", strconv.Itoa(cfg.EvoPort)},
			Port:       cfg.EvoPort,
			HealthPath: "/healthz",
		})
	}
	if cfg.RAGDisabled {
		base := make([]AlgorithmServiceSpec, 0, 2)
		for _, spec := range specs {
			if spec.Name == chatProcessName || spec.Name == evoProcessName {
				base = append(base, spec)
			}
		}
		return base
	}
	return specs
}

func algorithmSpecByName(cfg AlgorithmConfig, name string) (AlgorithmServiceSpec, bool) {
	for _, spec := range algorithmProcessSpecs(cfg) {
		if spec.Name == name {
			return spec, true
		}
	}
	return AlgorithmServiceSpec{}, false
}

func algorithmLogPath(paths RuntimePaths, service string) string {
	switch service {
	case docServerProcessName:
		return paths.DocServerLog
	case processorServerProcessName:
		return paths.ProcessorServerLog
	case processorWorkerProcessName:
		return paths.ProcessorWorkerLog
	case algoProcessName:
		return paths.AlgoLog
	case chatProcessName:
		return paths.ChatLog
	case evoProcessName:
		return paths.EvoLog
	default:
		return filepath.Join(paths.LogsDir, service+".log")
	}
}

func (m *AlgorithmServiceManager) Run(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, service string) error {
	spec, ok := algorithmSpecByName(cfg.Algorithm, service)
	if !ok {
		return fmt.Errorf("unknown algorithm service: %s", service)
	}
	if err := paths.EnsureAllDirs(); err != nil {
		return err
	}
	if err := ensureAlgorithmDataDirs(paths); err != nil {
		return err
	}
	if err := m.preparePython(ctx, cfg, paths, cfg.Algorithm.EnableEvo); err != nil {
		return err
	}
	if err := m.ensureTiktokenCache(ctx, paths); err != nil {
		return err
	}
	if err := m.waitForDependencies(ctx, cfg, spec.Name); err != nil {
		return err
	}

	serviceArgs := algorithmServiceCommandArgs(cfg, spec)
	cmd := exec.CommandContext(ctx, paths.AlgorithmPython, serviceArgs...)
	cmd.Dir = paths.RepoRoot
	cmd.Env = append(os.Environ(), algorithmServiceEnv(cfg, paths, spec.Name)...)
	configureChildProcess(cmd, false)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s failed: %w", service, err)
	}
	releaseJob, err := attachManagedProcess(paths, service, cmd.Process)
	if err != nil {
		_ = killAlgorithmProcess(cmd.Process)
		return fmt.Errorf("attach %s process containment failed: %w", service, err)
	}
	defer releaseJob()
	pidFile := algorithmPIDFile(paths, service)
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		_ = killAlgorithmProcess(cmd.Process)
		return err
	}
	registerLocalProcess(paths, service, cmd.Process.Pid, []int{spec.Port}, append([]string{paths.AlgorithmPython}, serviceArgs...))

	waitErr := make(chan error, 1)
	go func() {
		waitErr <- waitForServiceCommand(cmd)
	}()
	if err := waitForHTTPHealth(ctx, spec.Port, spec.HealthPath, service, algorithmHealthTimeout, waitErr); err != nil {
		_ = killAlgorithmProcess(cmd.Process)
		_ = os.Remove(pidFile)
		unregisterLocalProcess(paths, service, cmd.Process.Pid)
		return err
	}
	if service == algoProcessName {
		if err := waitForAlgorithmRegistration(ctx, cfg.Algorithm.ProcessorPort, algorithmHealthTimeout); err != nil {
			_ = killAlgorithmProcess(cmd.Process)
			_ = os.Remove(pidFile)
			unregisterLocalProcess(paths, service, cmd.Process.Pid)
			return err
		}
	}

	err = <-waitErr
	_ = os.Remove(pidFile)
	unregisterLocalProcess(paths, service, cmd.Process.Pid)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s exited: %w", service, err)
	}
	return nil
}

func algorithmServiceCommandArgs(cfg RuntimeConfig, spec AlgorithmServiceSpec) []string {
	args := append([]string(nil), spec.Module...)
	if runtime.GOOS != "windows" || cfg.Profile != "desktop" {
		return args
	}
	return append([]string{"-m", "lazymind.windows_runtime", "--"}, args...)
}

func (m *AlgorithmServiceManager) Down(ctx context.Context, paths RuntimePaths, service string) error {
	pidFile := algorithmPIDFile(paths, service)
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		_ = os.Remove(pidFile)
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(pidFile)
		return nil
	}
	if err := interruptProcess(pid); err != nil {
		_ = proc.Signal(os.Interrupt)
	}
	if !processAlive(pid) {
		_ = os.Remove(pidFile)
		return nil
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = forceStopManagedProcess(paths, service, pid)
			return ctx.Err()
		case <-deadline.C:
			_ = forceStopManagedProcess(paths, service, pid)
			_ = os.Remove(pidFile)
			return nil
		case <-ticker.C:
			if !processAlive(pid) {
				_ = os.Remove(pidFile)
				return nil
			}
		}
	}
}

func killAlgorithmProcess(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	return forceKillProcessTree(proc.Pid)
}

func (m *AlgorithmServiceManager) preparePython(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths, includeEvo bool) error {
	if cfg.Profile == "desktop" {
		if info, err := os.Stat(paths.AlgorithmPython); err == nil && !info.IsDir() {
			return nil
		}
		return fmt.Errorf("desktop algorithm Python not found: %s", paths.AlgorithmPython)
	}
	if err := validateLocalPythonPaths(paths, paths.AlgorithmVenv); err != nil {
		return err
	}
	if err := ensureLazyLLMSubmodule(ctx, m.runner, paths.RepoRoot); err != nil {
		return err
	}
	release, err := acquireAlgorithmPythonLock(ctx, paths)
	if err != nil {
		return err
	}
	defer release()
	includeRAG := !cfg.Algorithm.RAGDisabled
	stamp, err := algorithmReadyStamp(paths, includeEvo, includeRAG)
	if err != nil {
		return err
	}
	if _, err := os.Stat(stamp); err == nil {
		if m.pythonModuleAvailable(ctx, paths, "pkg_resources") {
			return validatePythonEnvironment(ctx, m.runner, paths, paths.AlgorithmVenv, true)
		}
	}
	_, pythonErr := os.Stat(paths.AlgorithmPython)
	newVenv := os.IsNotExist(pythonErr)
	if newVenv {
		if err := m.createVenv(ctx, paths, false); err != nil {
			return err
		}
	}
	if err := m.installAlgorithmPythonDeps(ctx, paths, includeEvo, includeRAG); err != nil {
		if !newVenv {
			return fmt.Errorf("prepare algorithm python failed; preserving existing venv: %w", err)
		}
		if rebuildErr := m.createVenv(ctx, paths, true); rebuildErr != nil {
			return fmt.Errorf("prepare algorithm python failed and venv rebuild failed: %w (original install error: %v)", rebuildErr, err)
		}
		if retryErr := m.installAlgorithmPythonDeps(ctx, paths, includeEvo, includeRAG); retryErr != nil {
			return fmt.Errorf("prepare algorithm python failed after venv rebuild: %w (original install error: %v)", retryErr, err)
		}
	}
	return os.WriteFile(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

func tiktokenCacheDir(paths RuntimePaths) string {
	return filepath.Join(paths.LazyLLMHome, "tiktoken")
}

func tiktokenCacheHasFile(paths RuntimePaths) bool {
	entries, err := os.ReadDir(tiktokenCacheDir(paths))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return true
		}
	}
	return false
}

func tiktokenCacheReady(paths RuntimePaths) bool {
	if _, err := os.Stat(filepath.Join(paths.PythonStateDir, tiktokenReadyFileName)); err != nil {
		return false
	}
	return tiktokenCacheHasFile(paths)
}

func (m *AlgorithmServiceManager) ensureTiktokenCache(ctx context.Context, paths RuntimePaths) error {
	readyFile := filepath.Join(paths.PythonStateDir, tiktokenReadyFileName)
	if tiktokenCacheReady(paths) {
		return nil
	}

	release, err := acquireAlgorithmPythonLock(ctx, paths)
	if err != nil {
		return fmt.Errorf("acquire tiktoken cache lock: %w", err)
	}
	defer release()
	if tiktokenCacheReady(paths) {
		return nil
	}

	cacheDir := tiktokenCacheDir(paths)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return fmt.Errorf("create tiktoken cache directory: %w", err)
	}
	command := Command{
		Name: paths.AlgorithmPython,
		Args: []string{"-c", "import tiktoken; tiktoken.get_encoding('gpt2')"},
		Dir:  paths.RepoRoot,
		Env:  []string{"TIKTOKEN_CACHE_DIR=" + cacheDir},
	}
	result, err := m.runner.Run(ctx, command)
	if err != nil {
		detail := strings.TrimSpace(result.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(result.Stdout)
		}
		return fmt.Errorf("pre-warm tiktoken gpt2 cache failed: %w (%s)", err, detail)
	}
	if !tiktokenCacheHasFile(paths) {
		return fmt.Errorf("pre-warm tiktoken gpt2 cache produced no cache file in %s", cacheDir)
	}
	if err := os.MkdirAll(paths.PythonStateDir, 0o755); err != nil {
		return fmt.Errorf("create Python state directory: %w", err)
	}
	if err := os.WriteFile(readyFile, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
		return fmt.Errorf("write tiktoken cache ready marker: %w", err)
	}
	return nil
}

func (m *AlgorithmServiceManager) installAlgorithmPythonDeps(ctx context.Context, paths RuntimePaths, includeEvo, includeRAG bool) error {
	if err := validatePythonEnvironment(ctx, m.runner, paths, paths.AlgorithmVenv, false); err != nil {
		return err
	}
	version, err := lazyLLMVersion(paths.RepoRoot)
	if err != nil {
		return err
	}
	lazyllm := venvExecutable(paths.AlgorithmVenv, "lazyllm")
	uv, ok := uvCommand()
	if !ok {
		return fmt.Errorf("uv is required to install algorithm requirements; install uv or set %s", authServiceUVEnvVar)
	}
	installSteps := []Command{
		{Name: uv, Args: localPythonPipInstallArgs(paths.AlgorithmPython, "setuptools<81"), Dir: paths.RepoRoot, Env: pythonRuntimeEnv(paths)},
		{Name: uv, Args: localPythonPipInstallArgs(paths.AlgorithmPython, "lazyllm=="+version), Dir: paths.RepoRoot, Env: pythonRuntimeEnv(paths)},
	}
	if includeRAG {
		installSteps = append(installSteps, Command{Name: lazyllm, Args: []string{"install", "rag"}, Dir: paths.RepoRoot, Env: pythonDependencyCacheEnv(paths)})
	}
	installSteps = append(installSteps, Command{Name: uv, Args: localPythonPipInstallArgs(paths.AlgorithmPython, "-r", filepath.Join(paths.RepoRoot, "algorithm", "requirements.txt")), Dir: paths.RepoRoot, Env: pythonRuntimeEnv(paths)})
	if includeRAG {
		installSteps = append(installSteps, Command{Name: uv, Args: localPythonPipInstallArgs(paths.AlgorithmPython, "-r", filepath.Join(paths.RepoRoot, "algorithm", "requirements-local.txt")), Dir: paths.RepoRoot, Env: pythonRuntimeEnv(paths)})
	}
	if includeEvo {
		installSteps = append(installSteps, Command{Name: uv, Args: localPythonPipInstallArgs(paths.AlgorithmPython, "-r", filepath.Join(paths.RepoRoot, "evo", "requirements.txt")), Dir: paths.RepoRoot, Env: pythonRuntimeEnv(paths)})
	}
	for _, step := range installSteps {
		res, err := m.runner.Run(ctx, step)
		if err != nil {
			return fmt.Errorf("prepare algorithm python failed at %s %s: %w (%s)", step.Name, strings.Join(step.Args, " "), err, strings.TrimSpace(res.Stderr))
		}
	}
	return validatePythonEnvironment(ctx, m.runner, paths, paths.AlgorithmVenv, true)
}

func algorithmReadyStamp(paths RuntimePaths, includeEvo, includeRAG bool) (string, error) {
	version, err := lazyLLMVersion(paths.RepoRoot)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte("lazyllm==" + version))
	_, _ = hash.Write([]byte{0})
	files := []string{filepath.Join(paths.RepoRoot, "algorithm", "requirements.txt")}
	if includeRAG {
		files = append(files, filepath.Join(paths.RepoRoot, "algorithm", "requirements-local.txt"))
	}
	prefix := "algorithm"
	if !includeRAG {
		prefix = "algorithm-no-rag"
	}
	if includeEvo {
		files = append(files, filepath.Join(paths.RepoRoot, "evo", "requirements.txt"))
		prefix += "-evo"
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		_, _ = hash.Write([]byte(filepath.ToSlash(path)))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(data)
		_, _ = hash.Write([]byte{0})
	}
	digest := hex.EncodeToString(hash.Sum(nil))[:16]
	return filepath.Join(paths.PythonStateDir, prefix+"-"+digest+".ready"), nil
}

func (m *AlgorithmServiceManager) pythonModuleAvailable(ctx context.Context, paths RuntimePaths, module string) bool {
	if _, err := os.Stat(paths.AlgorithmPython); err != nil {
		return false
	}
	_, err := m.runner.Run(ctx, Command{Name: paths.AlgorithmPython, Args: []string{"-c", "import " + module}, Dir: paths.RepoRoot})
	return err == nil
}

func (m *AlgorithmServiceManager) createVenv(ctx context.Context, paths RuntimePaths, clear bool) error {
	python, err := ensureLocalPythonRuntime(ctx, m.runner, paths, envText(localPythonVersionEnvVar, defaultLocalPythonVersion))
	if err != nil {
		return err
	}
	uv, ok := uvCommand()
	if !ok {
		return fmt.Errorf("uv is required to create algorithm venv; install uv or set %s", authServiceUVEnvVar)
	}
	if res, err := m.runner.Run(ctx, Command{Name: uv, Args: localPythonVenvArgs(python, clear, paths.AlgorithmVenv), Dir: paths.RepoRoot, Env: pythonRuntimeEnv(paths)}); err != nil {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		return fmt.Errorf("create algorithm venv with uv failed: %w (%s)", err, detail)
	}
	return nil
}

func acquireAlgorithmPythonLock(ctx context.Context, paths RuntimePaths) (func(), error) {
	lockFile := filepath.Join(paths.RunDir, "algorithm-python.lock")
	for {
		f, err := os.OpenFile(lockFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			return func() { _ = os.Remove(lockFile) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		alive, readErr := upLockProcessAlive(lockFile)
		if readErr == nil && !alive {
			_ = os.Remove(lockFile)
			continue
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (m *AlgorithmServiceManager) waitForDependencies(ctx context.Context, cfg RuntimeConfig, service string) error {
	if cfg.SQLiteServerPort > 0 {
		if err := waitForHTTPOnly(
			ctx,
			cfg.SQLiteServerPort,
			sqliteServerHealthPath,
			sqliteServerProcessName,
			5*time.Minute,
		); err != nil {
			return err
		}
	}
	switch service {
	case processorServerProcessName:
		return nil
	case processorWorkerProcessName:
		return nil
	case algoProcessName:
		return nil
	case docServerProcessName:
		return nil
	case chatProcessName:
		if err := waitForHTTPOnly(ctx, cfg.LocalProxy.CoreHostPort, "/health", "core", 5*time.Minute); err != nil {
			return err
		}
		return waitForRAGReadiness(ctx, cfg, 15*time.Minute)
	case evoProcessName:
		return waitForHTTPOnly(ctx, cfg.Algorithm.ChatPort, "/health", "chat", 5*time.Minute)
	}
	return nil
}

func waitForRAGReadiness(ctx context.Context, cfg RuntimeConfig, timeout time.Duration) error {
	if cfg.Algorithm.RAGDisabled {
		return nil
	}
	for _, check := range ragReadinessChecks(cfg) {
		if err := waitForHTTPOnly(ctx, check.port, check.path, check.label, timeout); err != nil {
			return err
		}
	}
	return waitForAlgorithmRegistration(ctx, cfg.Algorithm.ProcessorPort, timeout)
}

type ragReadinessCheck struct {
	port  int
	path  string
	label string
}

func ragReadinessChecks(cfg RuntimeConfig) []ragReadinessCheck {
	checks := []ragReadinessCheck{
		{cfg.Algorithm.ProcessorPort, "/ready", "processor-server"},
		{cfg.Algorithm.DocPort, "/v1/ready", "doc-server"},
		{cfg.Algorithm.AlgoPort, "/docs", "algo"},
	}
	if cfg.MaintenanceMode != installerWarmupMaintenanceMode &&
		!envBool(installerWarmupSkipProcessorWorkerEnvVar, false) {
		checks = append(checks, ragReadinessCheck{
			port: cfg.Algorithm.WorkerPort, path: "/ready", label: "processor-worker",
		})
	}
	return checks
}

func localSegmentStorePath(paths RuntimePaths) string {
	return filepath.Join(paths.AlgorithmHome, "sqlite", "segment-store.db")
}

func localSegmentStoreBackingPath(paths RuntimePaths) string {
	if paths.FrozenUpdateStorage != nil {
		return paths.FrozenUpdateStorage.Databases["segments"]
	}
	configured := strings.TrimSpace(os.Getenv("LAZYMIND_SEGMENT_STORE_URI_OR_PATH"))
	if configured == "" || strings.HasPrefix(configured, "sqliteproxy://") {
		return localSegmentStorePath(paths)
	}
	return configured
}

func localSegmentStoreURIOrPath(cfg RuntimeConfig, paths RuntimePaths) string {
	if strings.EqualFold(localSegmentStoreType(), "opensearch") {
		return envText("LAZYMIND_SEGMENT_STORE_URI_OR_PATH", fmt.Sprintf("https://127.0.0.1:%d", cfg.Algorithm.OpenSearchPort))
	}
	return "sqliteproxy://segments"
}

func ensureAlgorithmDataDirs(paths RuntimePaths) error {
	dirs := []string{
		paths.UploadRoot,
		paths.LazyLLMTempDir,
		paths.OCRCacheDir,
		paths.TracesDir,
		paths.SubagentDataDir,
		paths.LazyLLMHome,
		tiktokenCacheDir(paths),
		paths.EvoDataDir,
		filepath.Join(paths.AlgorithmHome, "agent_workspace"),
		filepath.Join(paths.AlgorithmHome, "sqlite"),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func ensureLazyLLMSubmodule(ctx context.Context, runner CommandRunner, repoRoot string) error {
	required := filepath.Join(repoRoot, "algorithm", "lazyllm", "lazyllm")
	if info, err := os.Stat(required); err == nil && info.IsDir() {
		return nil
	}
	res, err := runner.Run(ctx, Command{
		Name: "git",
		Args: []string{"submodule", "update", "--init", "algorithm/lazyllm"},
		Dir:  repoRoot,
	})
	if err != nil {
		return fmt.Errorf("initialize algorithm/lazyllm submodule failed: %w (%s)", err, strings.TrimSpace(res.Stderr))
	}
	if info, err := os.Stat(required); err == nil && info.IsDir() {
		return nil
	}
	return fmt.Errorf("algorithm/lazyllm submodule is still not checked out after git submodule update --init algorithm/lazyllm")
}

func ensureLazyLLMSource(ctx context.Context, runner CommandRunner, repoRoot string, profile string) error {
	if profile == "desktop" {
		return nil
	}
	required := filepath.Join(repoRoot, "algorithm", "lazyllm", "lazyllm")
	if info, err := os.Stat(required); err == nil && info.IsDir() {
		return nil
	}
	return ensureLazyLLMSubmodule(ctx, runner, repoRoot)
}

func algorithmServiceEnv(cfg RuntimeConfig, paths RuntimePaths, service string) []string {
	exportSrc := filepath.Join(paths.RepoRoot, "workflows", "ppt-workflow", "runtime", "scripts", "export_pptx")
	exportDeps := filepath.Join(paths.RuntimeRoot, "deps", "editable-ppt")
	linkExporterDependencies := cfg.Profile != "desktop"
	if cfg.Profile == "desktop" {
		staged, err := stageEditablePPTExporter(exportSrc, exportDeps)
		if err != nil {
			fmt.Fprintf(os.Stderr, "editable-ppt exporter staging failed: %v\n", err)
			// Do not expose the sealed source as a fallback: the exporter itself
			// can install dependencies beside its entry point when executed.
			exportSrc = filepath.Join(exportDeps, "export-runtime", "unavailable")
		} else {
			exportSrc = staged
			linkExporterDependencies = !pathIsUnderRoot(exportSrc, paths.RepoRoot)
		}
	}
	// Packaged application resources are sealed by code signing. Never create
	// dependency links in them, including when staging the writable copy fails.
	if linkExporterDependencies {
		if err := ensureEditablePPTNodeModulesLink(exportSrc, exportDeps); err != nil {
			fmt.Fprintf(os.Stderr, "editable-ppt node_modules link skipped: %v\n", err)
		}
	}
	pythonPaths := append([]string{filepath.Join(paths.RepoRoot, "algorithm"), paths.RepoRoot}, pythonComponentSites(paths)...)
	lazyLLMSource := filepath.Join(paths.RepoRoot, "algorithm", "lazyllm")
	if info, err := os.Stat(filepath.Join(lazyLLMSource, "lazyllm")); err == nil && info.IsDir() {
		pythonPaths = append([]string{lazyLLMSource}, pythonPaths...)
	}
	pythonPath := strings.Join(pythonPaths, string(os.PathListSeparator))
	lazyLLMDBURL := "sqliteproxy://lazyllm"
	coreDBURL := "sqliteproxy://core"
	noProxy := envText("no_proxy", "127.0.0.1,localhost,::1,core,chat,evo-api,doc-server,lazyllm-algo,parsing,milvus,opensearch,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16")
	noProxyUpper := envText("NO_PROXY", noProxy)
	routerPoolStart, routerPoolEnd := localRouterPortPool(cfg)
	trustedLocalMode := paths.TrustedLocalMode || envBool("LAZYMIND_TRUSTED_LOCAL_MODE", false)
	env := []string{
		runtimeProcessOwnerEnvVar + "=" + paths.RuntimeRoot,
		"LAZYMIND_RUNTIME_MODE=local",
		"LAZYMIND_TRUSTED_LOCAL_MODE=" + strconv.FormatBool(trustedLocalMode),
		"PYTHONPATH=" + pythonPath,
		"LAZYMIND_HOME=" + paths.AlgorithmHome,
		"LAZYLLM_HOME=" + paths.LazyLLMHome,
		"TIKTOKEN_CACHE_DIR=" + tiktokenCacheDir(paths),
		"LAZYMIND_DATABASE_URL=" + lazyLLMDBURL,
		"LAZYMIND_CORE_DATABASE_URL=" + coreDBURL,
		"LAZYMIND_ACL_DB_DSN=" + coreDBURL,
		sqliteServerURLEnvVar + "=http://127.0.0.1:" + strconv.Itoa(cfg.SQLiteServerPort),
		sqliteServerTokenFileEnvVar + "=" + paths.RunDirTokenFile,
		"LAZYMIND_SHARED_UPLOAD_DIR=" + paths.UploadRoot,
		"LAZYMIND_UPLOAD_DIR=" + paths.UploadRoot,
		"LAZYMIND_UPLOAD_ROOT=" + paths.UploadRoot,
		"LAZYMIND_DOCUMENT_SERVICE_STORAGE_DIR=" + paths.UploadRoot,
		"LAZYMIND_OBSERVABILITY_DIR=" + filepath.Join(paths.DataDir, "observability"),
		"http_proxy=" + envText("http_proxy", ""),
		"https_proxy=" + envText("https_proxy", ""),
		"HTTP_PROXY=" + envText("HTTP_PROXY", ""),
		"HTTPS_PROXY=" + envText("HTTPS_PROXY", ""),
		"no_proxy=" + noProxy,
		"NO_PROXY=" + noProxyUpper,
		"LAZYLLM_OPENAI_API_KEY=" + envText("LAZYLLM_OPENAI_API_KEY", ""),
		"LAZYLLM_GLM_API_KEY=" + envText("LAZYLLM_GLM_API_KEY", ""),
		"LAZYLLM_QWEN_API_KEY=" + envText("LAZYLLM_QWEN_API_KEY", ""),
		"LAZYLLM_SENSENOVA_API_KEY=" + envText("LAZYLLM_SENSENOVA_API_KEY", ""),
		"LAZYLLM_SENSENOVA_SECRET_KEY=" + envText("LAZYLLM_SENSENOVA_SECRET_KEY", ""),
		"LAZYLLM_KIMI_API_KEY=" + envText("LAZYLLM_KIMI_API_KEY", ""),
		"LAZYLLM_DEEPSEEK_API_KEY=" + envText("LAZYLLM_DEEPSEEK_API_KEY", ""),
		"LAZYLLM_DOUBAO_API_KEY=" + envText("LAZYLLM_DOUBAO_API_KEY", ""),
		"LAZYLLM_SILICONFLOW_API_KEY=" + envText("LAZYLLM_SILICONFLOW_API_KEY", ""),
		"LAZYLLM_MINIMAX_API_KEY=" + envText("LAZYLLM_MINIMAX_API_KEY", ""),
		"LAZYLLM_AIPING_API_KEY=" + envText("LAZYLLM_AIPING_API_KEY", ""),
		"LAZYMIND_MAAS_API_KEY=" + envText("LAZYMIND_MAAS_API_KEY", ""),
		"LAZYLLM_TEMP_DIR=" + paths.LazyLLMTempDir,
		"LAZYMIND_OCR_CACHE_DIR=" + paths.OCRCacheDir,
		"LAZYMIND_MOUNT_BASE_DIR=" + paths.UploadRoot,
		"TZ=" + envText("TZ", "Asia/Shanghai"),
		"LANGFUSE_HOST=" + envText("LANGFUSE_HOST", ""),
		"LANGFUSE_BASE_URL=" + envText("LANGFUSE_BASE_URL", ""),
		"LANGFUSE_PUBLIC_KEY=" + envText("LANGFUSE_PUBLIC_KEY", ""),
		"LANGFUSE_SECRET_KEY=" + envText("LANGFUSE_SECRET_KEY", ""),
		"LAZYLLM_TRACE_ENABLED=" + envText("LAZYLLM_TRACE_ENABLED", "1"),
		"LAZYLLM_TRACE_LOCAL_STORAGE_DIR=" + paths.TracesDir,
		"LAZYLLM_TRACE_CONSUME_BACKEND=local",
		"LAZYLLM_TRACE_BACKEND=local",
		"OTEL_EXPORTER_OTLP_TIMEOUT=" + envText("OTEL_EXPORTER_OTLP_TIMEOUT", "60"),
		"OTEL_EXPORTER_OTLP_TRACES_TIMEOUT=" + envText("OTEL_EXPORTER_OTLP_TRACES_TIMEOUT", "60"),
		"LAZYMIND_LANGFUSE_FORCE_FLUSH_TIMEOUT_MS=" + envText("LAZYMIND_LANGFUSE_FORCE_FLUSH_TIMEOUT_MS", "70000"),
		"LAZYMIND_OCR_SERVER_URL=" + envText("LAZYMIND_OCR_SERVER_URL", ""),
		"LAZYMIND_MINERU_BACKEND=" + envText("LAZYMIND_MINERU_BACKEND", "pipeline"),
		"LAZYMIND_MINERU_SERVER_PORT=" + envText("LAZYMIND_MINERU_SERVER_PORT", "8000"),
		"LAZYLLM_MINERU_BACKEND=" + envText("LAZYLLM_MINERU_BACKEND", envText("LAZYMIND_MINERU_BACKEND", "pipeline")),
		"LAZYLLM_MINERU_API_KEY=" + envText("LAZYLLM_MINERU_API_KEY", ""),
		"LAZYLLM_PADDLE_API_KEY=" + envText("LAZYLLM_PADDLE_API_KEY", ""),
		"LAZYLLM_INIT_DOC=False",
		"LAZYLLM_EXPECTED_LOG_MODULES=all",
		"LAZYMIND_MODEL_CONFIG_PATH=" + envText("LAZYMIND_MODEL_CONFIG_PATH", "dynamic"),
		"LAZYMIND_DOCUMENT_PROCESSOR_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.Algorithm.ProcessorPort),
		"LAZYMIND_DOCUMENT_PROCESSOR_PORT=" + strconv.Itoa(cfg.Algorithm.ProcessorPort),
		"LAZYMIND_DOCUMENT_WORKER_PORT=" + strconv.Itoa(cfg.Algorithm.WorkerPort),
		"LAZYMIND_DOCUMENT_WORKER_NUM_WORKERS=" + envText("LAZYMIND_DOCUMENT_WORKER_NUM_WORKERS", "1"),
		"LAZYMIND_DOCUMENT_WORKER_LEASE_DURATION=" + envText("LAZYMIND_DOCUMENT_WORKER_LEASE_DURATION", "300"),
		"LAZYMIND_DOCUMENT_WORKER_LEASE_RENEW_INTERVAL=" + envText("LAZYMIND_DOCUMENT_WORKER_LEASE_RENEW_INTERVAL", "60"),
		"LAZYMIND_DOCUMENT_WORKER_HIGH_PRIORITY_TASK_TYPES=" + envText("LAZYMIND_DOCUMENT_WORKER_HIGH_PRIORITY_TASK_TYPES", ""),
		"LAZYMIND_DOCUMENT_WORKER_HIGH_PRIORITY_ONLY=" + envText("LAZYMIND_DOCUMENT_WORKER_HIGH_PRIORITY_ONLY", "false"),
		"LAZYMIND_DOCUMENT_WORKER_POLL_MODE=" + envText("LAZYMIND_DOCUMENT_WORKER_POLL_MODE", "direct"),
		"LAZYMIND_DOCUMENT_SERVICE_PORT=" + strconv.Itoa(cfg.Algorithm.DocPort),
		"LAZYMIND_ALGO_SERVER_PORT=" + strconv.Itoa(cfg.Algorithm.AlgoPort),
		"LAZYLLM_ALGO_REGISTER_POLICY=" + algorithmRegisterPolicy(cfg, paths),
		"LAZYMIND_USE_INNER_MODEL=true",
		"LAZYMIND_RESET_ALGO_ON_STARTUP=" + envText("LAZYMIND_RESET_ALGO_ON_STARTUP", "false"),
		"LAZYMIND_RESET_ALL_ON_STARTUP=" + envText("LAZYMIND_RESET_ALL_ON_STARTUP", "false"),
		"LAZYMIND_MILVUS_URI=" + cfg.ModeProfile.VectorStore.Endpoint,
		"LAZYMIND_OPENSEARCH_URI=" + envText("LAZYMIND_OPENSEARCH_URI", fmt.Sprintf("https://127.0.0.1:%d", cfg.Algorithm.OpenSearchPort)),
		"LAZYMIND_OPENSEARCH_USER=" + envText("LAZYMIND_OPENSEARCH_USER", "admin"),
		"LAZYMIND_OPENSEARCH_PASSWORD=" + envText("LAZYMIND_OPENSEARCH_PASSWORD", "LazyRAG_OpenSearch123!"),
		"LAZYMIND_SEGMENT_STORE_TYPE=" + localSegmentStoreType(),
		"LAZYMIND_SEGMENT_STORE_URI_OR_PATH=" + localSegmentStoreURIOrPath(cfg, paths),
		"LAZYMIND_SEGMENT_STORE_USER=" + envText("LAZYMIND_SEGMENT_STORE_USER", "admin"),
		"LAZYMIND_SEGMENT_STORE_PASSWORD=" + envText("LAZYMIND_SEGMENT_STORE_PASSWORD", "LazyRAG_OpenSearch123!"),
		"LAZYMIND_DOCUMENT_SERVER_URL=" + fmt.Sprintf("http://127.0.0.1:%d,general_algo", cfg.Algorithm.AlgoPort),
		"LAZYMIND_AGENTIC_KB_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.Algorithm.AlgoPort),
		"LAZYMIND_DEFAULT_CHAT_DATASET=algo",
		"LAZYMIND_CORE_API_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.LocalProxy.CoreHostPort),
		"LAZYMIND_CORE_SERVICE_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.LocalProxy.CoreHostPort),
		"LAZYMIND_F4_GATEWAY_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.LocalProxy.Port),
		"LAZYMIND_AUTH_SERVICE_URL=" + fmt.Sprintf("http://127.0.0.1:%d/api/authservice", cfg.AuthService.Port),
		"LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN=" + internalServiceToken(),
		"LAZYMIND_WORKFLOW_EXECUTOR_TOKEN=" + envText("LAZYMIND_WORKFLOW_EXECUTOR_TOKEN", "dev-workflow-executor-token"),
		"LAZYMIND_FILE_URL_SIGN_SECRET=" + envText("LAZYMIND_FILE_URL_SIGN_SECRET", "changeme-in-production"),
		"LAZYMIND_FILE_URL_EXPIRE_SECONDS=" + envText("LAZYMIND_FILE_URL_EXPIRE_SECONDS", "3600"),
		"LAZYMIND_MAX_RETRIES=" + envText("LAZYMIND_MAX_RETRIES", "20"),
		"LAZYMIND_AGENTIC_MAX_ROUNDS_LOW=" + envText("LAZYMIND_AGENTIC_MAX_ROUNDS_LOW", "6"),
		"LAZYMIND_AGENTIC_MAX_ROUNDS_MEDIUM=" + envText("LAZYMIND_AGENTIC_MAX_ROUNDS_MEDIUM", "20"),
		"LAZYMIND_AGENTIC_MAX_ROUNDS_HIGH=" + envText("LAZYMIND_AGENTIC_MAX_ROUNDS_HIGH", "60"),
		"LAZYMIND_REVIEW_MAX_RETRIES=" + envText("LAZYMIND_REVIEW_MAX_RETRIES", "5"),
		"LAZYMIND_SKILL_REVIEW_DEBUG=" + envText("LAZYMIND_SKILL_REVIEW_DEBUG", "false"),
		"LAZYMIND_MAX_CONCURRENCY=" + envText("LAZYMIND_MAX_CONCURRENCY", "10"),
		"LAZYMIND_LLM_PRIORITY=" + envText("LAZYMIND_LLM_PRIORITY", "0"),
		"LAZYMIND_ENABLE_ROUTER=false",
		"LAZYMIND_ROUTER_HOST=" + envText("LAZYMIND_ROUTER_HOST", "127.0.0.1"),
		routerPortPoolStartEnvVar + "=" + strconv.Itoa(routerPoolStart),
		routerPortPoolEndEnvVar + "=" + strconv.Itoa(routerPoolEnd),
		routerPortsPerInstanceEnvVar + "=" + strconv.Itoa(defaultRouterPortsPerInstance),
		"LAZYMIND_ROUTER_DEFAULT_ALGO_PATH=" + filepath.Join(paths.RepoRoot, "algorithm", "lazymind", "chat"),
		"LAZYMIND_ROUTER_DEFAULT_INSTANCE_COUNT=1",
		"LAZYMIND_WORKFLOWS_DIR=" + filepath.Join(paths.RepoRoot, "workflows"),
		"LAZYMIND_PPT_EXPORT_CLI=" + filepath.Join(exportSrc, "html_to_pptx.mjs"),
		"LAZYMIND_PPT_EXPORT_DEPS=" + filepath.Join(paths.RuntimeRoot, "deps", "editable-ppt"),
		"LAZYMIND_PPT_EXPORT_NODE=" + envText("LAZYMIND_NODE_EXECUTABLE", "node"),
		"LAZYMIND_NODE_RUN_AS_NODE=" + envText("LAZYMIND_NODE_RUN_AS_NODE", "false"),
		"PLAYWRIGHT_BROWSERS_PATH=" + filepath.Join(paths.RuntimeRoot, "deps", "editable-ppt", "browsers"),
		"LAZYMIND_AGENTIC_WORKSPACE=" + filepath.Join(paths.AlgorithmHome, "agent_workspace"),
		"LAZYMIND_SUBAGENT_WORKSPACE=" + paths.SubagentDataDir,
		"LAZYMIND_SUBAGENT_WORKSPACE_ROOT=" + paths.SubagentDataDir,
		"LAZYMIND_EVO_API_PORT=" + strconv.Itoa(cfg.Algorithm.EvoPort),
		"LAZYMIND_EVO_BASE_DIR=" + paths.EvoDataDir,
		"LAZYMIND_EVO_CHAT_SOURCE=" + filepath.Join(paths.RepoRoot, "algorithm", "lazymind", "chat"),
		"LAZYMIND_EVO_CODE_TIMEOUT_S=" + envText("LAZYMIND_EVO_CODE_TIMEOUT_S", "900"),
		"LAZYMIND_EVO_LLM_ROLE=" + envText("LAZYMIND_EVO_LLM_ROLE", "evo_llm"),
		"LAZYMIND_EVO_KB_BASE_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.Algorithm.DocPort),
		"LAZYMIND_EVO_CHUNK_BASE_URL=" + fmt.Sprintf("http://127.0.0.1:%d", cfg.Algorithm.DocPort),
		"LAZYMIND_EVO_ROUTER_CHAT_URL=" + fmt.Sprintf("http://127.0.0.1:%d/api/chat/stream", cfg.Algorithm.ChatPort),
		"LAZYMIND_WORD_GROUP_APPLY_URL=" + envText("LAZYMIND_WORD_GROUP_APPLY_URL", ""),
	}
	// RelayServer serializes Python callables into command-line arguments. The
	// payload can exceed CreateProcess' command-line limit on Windows in both
	// packaged Desktop and source/local profiles, so always spill it to files.
	if runtime.GOOS == "windows" {
		env = append(env, "LAZYLLM_PASS_ARGS_BY_FILE=1")
	}
	if service == docServerProcessName {
		env = append(env, "LAZYMIND_DOCUMENT_SERVICE_CALLBACK_URL=http://127.0.0.1:"+strconv.Itoa(cfg.Algorithm.DocPort)+"/v1/internal/callbacks/tasks")
	}
	if libPath := editablePPTLibraryPath(exportDeps); libPath != "" {
		env = append(env, "LD_LIBRARY_PATH="+joinPathList(libPath, os.Getenv("LD_LIBRARY_PATH")))
	}
	if pandocPath := strings.TrimSpace(paths.PandocBin); pandocPath != "" {
		env = append(env, "LAZYMIND_PANDOC_PATH="+pandocPath)
	}
	return append(env, pythonComponentEnvironment(paths, cfg.Algorithm.RAGDisabled)...)
}

func ensureEditablePPTNodeModulesLink(exportSrc, exportDeps string) error {
	target := filepath.Join(exportDeps, "node_modules")
	link := filepath.Join(exportSrc, "node_modules")
	if _, err := os.Stat(target); err != nil {
		return err
	}
	if current, ok := directoryLinkTarget(link); ok {
		if sameExporterDirectory(current, target) {
			return nil
		}
		_ = os.Remove(link)
	} else if info, err := os.Lstat(link); err == nil {
		if info.IsDir() {
			return nil
		}
		_ = os.Remove(link)
	}
	return createDirectoryLink(target, link)
}

func editablePPTLibraryPath(exportDeps string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	candidates := []string{
		filepath.Join(exportDeps, "linux-sysroot", "usr", "lib", "x86_64-linux-gnu"),
		filepath.Join(exportDeps, "linux-sysroot", "lib", "x86_64-linux-gnu"),
	}
	existing := make([]string, 0, len(candidates))
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			existing = append(existing, path)
		}
	}
	return strings.Join(existing, string(os.PathListSeparator))
}

func joinPathList(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, string(os.PathListSeparator))
}

func algorithmRegisterPolicy(cfg RuntimeConfig, paths RuntimePaths) string {
	// Desktop packages may reuse a version while changing registration fingerprints.
	// This opt-out override only replaces definitions; it never resets knowledge data.
	if envBool("LAZYMIND_FORCE_ALGO_REGISTER", cfg.Profile == "desktop") {
		return "force"
	}
	if policy := strings.TrimSpace(os.Getenv("LAZYLLM_ALGO_REGISTER_POLICY")); policy != "" {
		return policy
	}
	if cfg.Profile != "desktop" {
		return "update"
	}

	appVersion := strings.TrimSpace(os.Getenv(desktopAppVersionEnvVar))
	if appVersion == "" {
		// Development and legacy launchers do not provide an install version. Avoid
		// treating every ordinary restart as an upgrade in that case.
		return "update"
	}
	registeredVersion, err := os.ReadFile(filepath.Join(paths.StateDir, algoRegistrationVersionFileName))
	if err == nil && strings.TrimSpace(string(registeredVersion)) == appVersion {
		return "update"
	}
	return "force"
}

func markAlgorithmRegistrationVersion(cfg RuntimeConfig, paths RuntimePaths) error {
	if cfg.Profile != "desktop" {
		return nil
	}
	appVersion := strings.TrimSpace(os.Getenv(desktopAppVersionEnvVar))
	if appVersion == "" {
		return nil
	}
	return os.WriteFile(
		filepath.Join(paths.StateDir, algoRegistrationVersionFileName),
		[]byte(appVersion+"\n"),
		0o644,
	)
}

func localRouterPortPool(cfg RuntimeConfig) (int, int) {
	if cfg.Algorithm.RouterPortPoolStart > 0 {
		end := cfg.Algorithm.RouterPortPoolEnd
		if end < cfg.Algorithm.RouterPortPoolStart {
			end = cfg.Algorithm.RouterPortPoolStart + defaultRouterPortsPerInstance - 1
		}
		return cfg.Algorithm.RouterPortPoolStart, end
	}
	if strings.TrimSpace(os.Getenv(routerPortPoolStartEnvVar)) != "" {
		start := envPort(routerPortPoolStartEnvVar, defaultRouterPortPoolStart)
		end := envPort(routerPortPoolEndEnvVar, start+defaultRouterPortsPerInstance-1)
		return start, end
	}
	offset := cfg.ProcessComposePort - defaultProcessComposePort
	start := defaultRouterPortPoolStart + offset*defaultRouterPortsPerInstance
	if start < 1024 || start+defaultRouterPortsPerInstance-1 >= 65536 {
		start = defaultRouterPortPoolStart
	}
	end := start + defaultRouterPortsPerInstance - 1
	if strings.TrimSpace(os.Getenv(routerPortPoolEndEnvVar)) != "" {
		end = envPort(routerPortPoolEndEnvVar, end)
	}
	return start, end
}

func algorithmPIDFile(paths RuntimePaths, service string) string {
	return filepath.Join(paths.AlgorithmPIDDir, service+".pid")
}

func waitForHostAlgorithmReadiness(ctx context.Context, cfg RuntimeConfig, specs []AlgorithmServiceSpec) error {
	for _, spec := range specs {
		if err := waitForHTTPOnly(ctx, spec.Port, spec.HealthPath, spec.Name, algorithmHealthTimeout); err != nil {
			return err
		}
	}
	for _, spec := range specs {
		if spec.Name == algoProcessName {
			return waitForAlgorithmRegistration(ctx, cfg.Algorithm.ProcessorPort, algorithmHealthTimeout)
		}
	}
	return nil
}

func waitForAlgorithmRegistration(ctx context.Context, processorPort int, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	url := fmt.Sprintf("http://127.0.0.1:%d/algo/list", processorPort)
	for {
		if algorithmRegistered(ctx, url) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for algorithm registration at %s", url)
		case <-ticker.C:
		}
	}
}

func algorithmRegistered(ctx context.Context, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	var payload struct {
		Data []struct {
			AlgoID string `json:"algo_id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false
	}
	for _, item := range payload.Data {
		if item.AlgoID == "general_algo" {
			return true
		}
	}
	return false
}

func waitForHTTPOnly(ctx context.Context, port int, path string, label string, timeout time.Duration) error {
	return waitForHTTPHealth(ctx, port, path, label, timeout, nil)
}

func waitForHTTPHealth(ctx context.Context, port int, path string, label string, timeout time.Duration, waitErr <-chan error) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	for {
		if httpOK(ctx, url, 3*time.Second) {
			return nil
		}
		select {
		case err := <-waitErr:
			if err != nil {
				return fmt.Errorf("%s exited before becoming healthy: %w", label, err)
			}
			return cleanPreReadyExit(label + " exited before becoming healthy")
		default:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for %s at %s", label, url)
		case <-ticker.C:
		}
	}
}

func httpOK(ctx context.Context, url string, timeout time.Duration) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	client := http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 500
}

func waitForTCP(ctx context.Context, host string, port int, label string, timeout time.Duration) error {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	dialer := net.Dialer{Timeout: time.Second}
	for {
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for %s at %s", label, address)
		case <-ticker.C:
		}
	}
}

func tcpOK(ctx context.Context, host string, port int, timeout time.Duration) bool {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func sameExporterDirectory(left, right string) bool {
	a, err := os.Stat(left)
	if err != nil {
		return false
	}
	b, err := os.Stat(right)
	return err == nil && os.SameFile(a, b)
}
