package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	coreServiceHealthPath    = "/health"
	coreServiceHealthTimeout = 180 * time.Second
)

var coreServiceDBWaitTimeout = 180 * time.Second

type CoreServiceManager struct {
	runner CommandRunner
}

func NewCoreServiceManager(r CommandRunner) *CoreServiceManager {
	return &CoreServiceManager{runner: r}
}

func (m *CoreServiceManager) Run(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	if err := paths.EnsureAllDirs(); err != nil {
		return err
	}
	for _, dir := range []string{
		paths.UploadRoot,
		paths.LazyLLMTempDir,
		paths.OCRCacheDir,
		paths.SubagentDataDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := m.buildCore(ctx, cfg, paths); err != nil {
		return err
	}
	if cfg.SQLiteServerPort > 0 {
		if err := waitForHTTPOnly(ctx, cfg.SQLiteServerPort, sqliteServerHealthPath, sqliteServerProcessName, 5*time.Minute); err != nil {
			return err
		}
	}
	if err := m.waitForCoreDatabase(ctx, cfg, paths); err != nil {
		return err
	}

	environment, err := coreServiceEnv(cfg, paths)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, paths.CoreBin)
	cmd.Dir = filepath.Join(paths.RepoRoot, coreSourceDirName)
	cmd.Env = append(os.Environ(), environment...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	configureChildProcess(cmd, false)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start core failed: %w", err)
	}
	releaseJob, err := attachManagedProcess(paths, coreProcessName, cmd.Process)
	if err != nil {
		_ = forceKillProcessTree(cmd.Process.Pid)
		return fmt.Errorf("attach core process containment failed: %w", err)
	}
	defer releaseJob()
	if err := os.WriteFile(paths.CorePIDFile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	registerLocalProcess(paths, coreProcessName, cmd.Process.Pid, []int{cfg.LocalProxy.CoreHostPort}, []string{paths.CoreBin})

	waitErr := make(chan error, 1)
	go func() {
		waitErr <- waitForServiceCommand(cmd)
	}()

	if err := waitForCoreServiceHealth(ctx, cfg.LocalProxy.CoreHostPort, coreServiceHealthTimeout, waitErr); err != nil {
		_ = cmd.Process.Kill()
		_ = os.Remove(paths.CorePIDFile)
		unregisterLocalProcess(paths, coreProcessName, cmd.Process.Pid)
		return err
	}

	err = <-waitErr
	_ = os.Remove(paths.CorePIDFile)
	unregisterLocalProcess(paths, coreProcessName, cmd.Process.Pid)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("core exited: %w", err)
	}
	return nil
}

func (m *CoreServiceManager) buildCore(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	if cfg.Profile == "desktop" {
		if info, err := os.Stat(paths.CoreBin); err == nil && !info.IsDir() {
			return nil
		}
		return fmt.Errorf("desktop core binary not found: %s", paths.CoreBin)
	}
	// Prepare catalog data before Core can start. Frontend builds also consume
	// this snapshot, but run independently and may finish after Core starts.
	uv, ok := uvCommand()
	if !ok {
		return fmt.Errorf("uv is required to prepare the model catalog; install uv or set %s", authServiceUVEnvVar)
	}
	if res, err := m.runner.Run(ctx, Command{
		Name: uv,
		Args: []string{"run", "--no-project", "--python", cfg.AuthService.PythonVersion, "python",
			filepath.Join(paths.RepoRoot, "frontend", "scripts", "generate_upstream_model_catalog.py"),
			"--backend-out", filepath.Join(paths.RepoRoot, coreSourceDirName, "config", "upstream_model_catalog.json"),
			"--frontend-out", filepath.Join(paths.RepoRoot, "frontend", "src", "modules", "modelProvider", "upstreamModelCatalog.json")},
		Dir: paths.RepoRoot,
		Env: pythonRuntimeEnv(paths),
	}); err != nil {
		return fmt.Errorf("prepare model catalog failed: %w (%s)", err, strings.TrimSpace(res.Stderr))
	}
	if err := os.MkdirAll(filepath.Dir(paths.CoreBin), 0o755); err != nil {
		return err
	}
	goBin := strings.TrimSpace(os.Getenv("GO"))
	if goBin == "" {
		goBin = "go"
	}
	res, err := m.runner.Run(ctx, Command{
		Name: goBin,
		Args: []string{"build", "-buildvcs=false", "-o", paths.CoreBin, "."},
		Dir:  filepath.Join(paths.RepoRoot, coreSourceDirName),
		Env:  goToolEnv(paths),
	})
	if err != nil {
		return fmt.Errorf("build core failed: %w (%s)", err, strings.TrimSpace(res.Stderr))
	}
	return nil
}

func (m *CoreServiceManager) Down(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	if err := paths.EnsureAllDirs(); err != nil {
		return err
	}
	raw, err := os.ReadFile(paths.CorePIDFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		_ = os.Remove(paths.CorePIDFile)
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(paths.CorePIDFile)
		return nil
	}
	_ = proc
	_ = interruptProcess(pid)

	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = forceStopManagedProcess(paths, coreProcessName, pid)
			return ctx.Err()
		case <-deadline.C:
			_ = forceStopManagedProcess(paths, coreProcessName, pid)
			_ = os.Remove(paths.CorePIDFile)
			return nil
		case <-ticker.C:
			alive, err := upLockProcessAlive(paths.CorePIDFile)
			if err != nil || !alive {
				_ = os.Remove(paths.CorePIDFile)
				return nil
			}
		}
	}
}

func coreServiceEnv(cfg RuntimeConfig, paths RuntimePaths) ([]string, error) {
	paths.authCredentialDatabaseURL = firstNonEmpty(cfg.AuthService.DatabaseURL, paths.authCredentialDatabaseURL)
	modelKey, err := modelCredentialKeyForPaths(paths)
	if err != nil {
		return nil, fmt.Errorf("load model credential key: %w", err)
	}
	endpoints := serviceEndpointsFromConfig(cfg)
	coreDSN := "sqliteproxy://core"
	coreURL := "sqliteproxy://core"
	preferredBrowser := strings.TrimSpace(os.Getenv("LAZYMIND_BROWSER_PREFERRED_DEVICE_BROWSER"))
	environment := []string{
		"LAZYMIND_RUNTIME_MODE=local",
		"LAZYMIND_VOCABULARY_ANKI_SYNC_ENABLED=" + envText("LAZYMIND_VOCABULARY_ANKI_SYNC_ENABLED", "true"),
		"LAZYMIND_CLOUD_BASE_URL=" + strings.TrimSpace(os.Getenv("LAZYMIND_CLOUD_BASE_URL")),
		"LAZYMIND_CLOUD_TOKEN_STORE=" + cloudTokenStoreMode(cfg.Profile),
		"LAZYMIND_CREDENTIAL_MANIFEST_TRUST_PUBLIC_KEY_FILE=" + strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_MANIFEST_TRUST_PUBLIC_KEY_FILE")),
		"LAZYMIND_CREDENTIAL_MANIFEST_BOOTSTRAP_PAYLOAD_FILE=" + strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_MANIFEST_BOOTSTRAP_PAYLOAD_FILE")),
		"LAZYMIND_CREDENTIAL_MANIFEST_BOOTSTRAP_SIGNATURE_FILE=" + strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_MANIFEST_BOOTSTRAP_SIGNATURE_FILE")),
		"LAZYMIND_CORE_HOST=127.0.0.1",
		"LAZYMIND_CHANNEL_GATEWAY_BASE_URL=http://127.0.0.1:" + strconv.Itoa(cfg.ChannelGateway.Port),
		"LAZYMIND_CORE_PORT=" + strconv.Itoa(cfg.LocalProxy.CoreHostPort),
		localWorkspaceHostTokenEnvVar + "=" + localWorkspaceHostToken(cfg, paths),
		"ACL_DB_DRIVER=sqlite",
		"ACL_DB_DSN=" + coreDSN,
		"LAZYMIND_CORE_DATABASE_URL=" + coreURL,
		sqliteServerURLEnvVar + "=http://127.0.0.1:" + strconv.Itoa(cfg.SQLiteServerPort),
		sqliteServerTokenFileEnvVar + "=" + paths.RunDirTokenFile,
		"MIGRATIONS_DIR=" + filepath.Join(paths.RepoRoot, coreSourceDirName, "migrations"),
		"LAZYMIND_REDIS_URL=",
		"LAZYMIND_STATE_BACKEND=sqlite",
		"LAZYMIND_STATE_SQLITE_DIR=" + paths.CoreStateDir,
		"LAZYMIND_RUNTIME_ROOT=" + paths.RuntimeRoot,
		"LAZYMIND_PDF_FONT_CATALOG=" + filepath.Join(paths.ResourcesRoot, "config", "pdf-font.json"),
		"LAZYMIND_UPLOAD_ROOT=" + paths.UploadRoot,
		"LAZYMIND_SHARED_UPLOAD_DIR=" + paths.UploadRoot,
		"LAZYMIND_CHAT_MODEL_FALLBACK_ENABLED=" + envText("LAZYMIND_CHAT_MODEL_FALLBACK_ENABLED", "true"),
		"LAZYMIND_HISTORY_INJECTION_ENABLED=" + envText("LAZYMIND_HISTORY_INJECTION_ENABLED", "true"),
		"LAZYMIND_HISTORY_INJECTION_ROOT=" + paths.HistoryInjectionRoot,
		"LAZYMIND_BOOTSTRAP_ADMIN_USERNAME=" + envText("LAZYMIND_BOOTSTRAP_ADMIN_USERNAME", "admin"),
		"LAZYMIND_BOOTSTRAP_ADMIN_PASSWORD=" + envText("LAZYMIND_BOOTSTRAP_ADMIN_PASSWORD", "admin"),
		"LAZYLLM_TEMP_DIR=" + paths.LazyLLMTempDir,
		"LAZYMIND_OCR_CACHE_DIR=" + paths.OCRCacheDir,
		"LAZYMIND_UPLOAD_TEXT_UTF8_CONVERT_ENABLED=" + envText("LAZYMIND_UPLOAD_TEXT_UTF8_CONVERT_ENABLED", "true"),
		"LAZYMIND_PUBLIC_BASE_URL=http://localhost:" + strconv.Itoa(cfg.LocalProxy.Port) + "/api/core",
		"LAZYMIND_FILE_URL_SIGN_SECRET=" + envText("LAZYMIND_FILE_URL_SIGN_SECRET", "changeme-in-production"),
		"LAZYMIND_FILE_URL_EXPIRE_SECONDS=" + envText("LAZYMIND_FILE_URL_EXPIRE_SECONDS", "3600"),
		"LAZYMIND_AUTH_SERVICE_URL=" + endpoints.Host.AuthServiceBaseURL + "/api/authservice",
		"LAZYMIND_ALGO_SERVICE_URL=" + endpoints.Host.DocumentServiceBaseURL,
		"LAZYMIND_DOCUMENT_SERVICE_URL=" + endpoints.Host.DocumentServiceBaseURL,
		"LAZYMIND_DOCUMENT_WORKER_URL=http://127.0.0.1:" + strconv.Itoa(cfg.Algorithm.WorkerPort),
		"LAZYMIND_PARSING_SERVICE_URL=" + endpoints.Host.ProcessorBaseURL,
		"LAZYMIND_PROCESSOR_SERVICE_URL=" + endpoints.Host.ProcessorBaseURL,
		"LAZYMIND_CHAT_SERVICE_URL=" + endpoints.Host.ChatBaseURL,
		"LAZYMIND_EVO_SERVICE_URL=" + endpoints.Host.EvoBaseURL,
		"LAZYMIND_CORE_SELF_URL=" + endpoints.Host.CoreBaseURL,
		"LAZYMIND_BROWSER_ENABLED=" + envText("LAZYMIND_BROWSER_ENABLED", "true"),
		"LAZYMIND_KNOWLEDGE_MANAGEMENT_ENABLED=" + envText("LAZYMIND_KNOWLEDGE_MANAGEMENT_ENABLED", "true"),
		"LAZYMIND_KNOWLEDGE_MOVE_BUDGET_JSON=" + envText("LAZYMIND_KNOWLEDGE_MOVE_BUDGET_JSON", ""),
		"LAZYMIND_BROWSER_MCP_URL=" + endpoints.Host.CoreBaseURL + "/mcp/browser/v1",
		"LAZYMIND_BROWSER_PREFERRED_DEVICE_BROWSER=" + preferredBrowser,
		"LAZYMIND_BROWSER_EXTENSION_SOURCE_DIR=" + filepath.Join(paths.RepoRoot, "browser-extension"),
		"LAZYMIND_SCAN_CONTROL_PLANE_URL=http://127.0.0.1:" + strconv.Itoa(cfg.LocalProxy.ScanHostPort),
		"LAZYMIND_OFFICE_CONVERT_URL=" + endpoints.Host.OfficeConvertURL,
		"LAZYMIND_OFFICE_CONVERT_WORKERS=" + envText("LAZYMIND_OFFICE_CONVERT_WORKERS", "4"),
		"LAZYMIND_SUBAGENT_WORKSPACE=" + paths.SubagentDataDir,
		"LAZYMIND_AGENTIC_WORKSPACE=" + filepath.Join(paths.AlgorithmHome, "agent_workspace"),
		"LAZYMIND_ARTIFACT_STORAGE_ROOT=" + envText("LAZYMIND_ARTIFACT_STORAGE_ROOT", filepath.Join(paths.SubagentDataDir, "artifact-blobs")),
		"LAZYMIND_SUBAGENT_DB_DSN=" + coreURL,
		"LAZYMIND_READONLY_VALIDATE=0",
		"LAZYMIND_READONLY_DB_DRIVER=sqlite",
		"LAZYMIND_READONLY_DB_DSN=sqliteproxy://lazyllm",
		"LAZYMIND_READONLY_SCHEMA=",
		"LAZYMIND_READONLY_TABLES=lazyllm_documents,lazyllm_doc_service_tasks,lazyllm_kb_documents",
		"LAZYMIND_RESOURCE_UPDATE_ENABLED=" + envText("LAZYMIND_RESOURCE_UPDATE_ENABLED", "true"),
		"LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN=" + internalServiceToken(),
		"LAZYMIND_CLIENT_INSTANCE_ID=" + runtimeClientInstanceID(),
		"LAZYMIND_WORKFLOW_EXECUTOR_TOKEN=" + envText("LAZYMIND_WORKFLOW_EXECUTOR_TOKEN", "dev-workflow-executor-token"),
		modelCredentialKeyEnvVar + "=" + modelKey,
		"LAZYMIND_MCP_SECRET_KEY=" + envText("LAZYMIND_MCP_SECRET_KEY", "lazymind-core-mcp-default-secret"),
	}
	environment = append(environment, pythonComponentEnvironment(paths, cfg.Algorithm.RAGDisabled)...)
	environment = append(environment, managedTempEnv(paths)...)
	environment = append(environment, feishuCLIRuntimeEnv(paths)...)
	return append(environment, bootstrapStateEnvironment(cfg, "core-state")...), nil
}

func feishuCLIRuntimeEnv(paths RuntimePaths) []string {
	binaryPath := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_PATH"))
	binarySHA256 := strings.ToLower(strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_SHA256")))
	if binaryPath == "" {
		binaryPath = executablePath(paths.BinDir, "lark-cli")
	}
	if binarySHA256 == "" {
		payload, err := os.ReadFile(filepath.Join(paths.BinDir, "lark-cli.sha256"))
		if err == nil {
			binarySHA256 = strings.ToLower(strings.TrimSpace(string(payload)))
		}
	}
	if info, err := os.Stat(binaryPath); err != nil || !info.Mode().IsRegular() || len(binarySHA256) != 64 {
		binaryPath = ""
		binarySHA256 = ""
	}
	helperPath := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_CREDENTIAL_HELPER_PATH"))
	helperSHA256 := strings.ToLower(strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_CREDENTIAL_HELPER_SHA256")))
	if helperPath == "" {
		helperPath = executablePath(paths.BinDir, "feishu-credential-helper")
	}
	if helperSHA256 == "" {
		if payload, err := os.ReadFile(filepath.Join(paths.BinDir, "feishu-credential-helper.sha256")); err == nil {
			helperSHA256 = strings.ToLower(strings.TrimSpace(string(payload)))
		}
	}
	if info, err := os.Stat(helperPath); err != nil || !info.Mode().IsRegular() || len(helperSHA256) != 64 {
		helperPath, helperSHA256 = "", ""
	}
	return []string{
		"LAZYMIND_FEISHU_CLI_PATH=" + binaryPath,
		"LAZYMIND_FEISHU_CLI_SHA256=" + binarySHA256,
		"LAZYMIND_FEISHU_CLI_RUNTIME_ROOT=" + filepath.Join(paths.RuntimeRoot, "provider-connections", "feishu-cli"),
		"LAZYMIND_FEISHU_CLI_CREDENTIAL_HELPER_PATH=" + helperPath,
		"LAZYMIND_FEISHU_CLI_CREDENTIAL_HELPER_SHA256=" + helperSHA256,
	}
}

func cloudTokenStoreMode(profile string) string {
	if strings.EqualFold(strings.TrimSpace(profile), "local") {
		return "memory"
	}
	return "system"
}

func (m *CoreServiceManager) waitForCoreDatabase(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) error {
	_ = ctx
	_ = cfg
	for _, path := range []string{paths.CoreDBPath, paths.LazyLLMDBPath} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func waitForCoreServiceHealth(ctx context.Context, port int, timeout time.Duration, waitErr <-chan error) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if coreServiceHealthAlive(port, time.Second) {
			return nil
		}
		select {
		case err := <-waitErr:
			if err == nil {
				return cleanPreReadyExit("core exited before becoming healthy")
			}
			return fmt.Errorf("core exited before becoming healthy: %w", err)
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("core health check timed out on port %d", port)
		case <-ticker.C:
		}
	}
}

func coreServiceHealthAlive(port int, timeout time.Duration) bool {
	client := http.Client{Timeout: timeout}
	resp, err := client.Get("http://127.0.0.1:" + strconv.Itoa(port) + coreServiceHealthPath)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
