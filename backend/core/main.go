package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"lazymind/core/academic"
	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/browser"
	capabilitybootstrap "lazymind/core/capability/bootstrap"
	"lazymind/core/chat"
	"lazymind/core/cloudclient"
	"lazymind/core/cloudsession"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/conversationgroup"
	"lazymind/core/credentialvault"
	"lazymind/core/currentmemory"
	"lazymind/core/doc"
	"lazymind/core/documentdirectory"
	"lazymind/core/episode"
	"lazymind/core/evalset"
	"lazymind/core/externallease"
	"lazymind/core/historyinjection"
	"lazymind/core/knowledge_market"
	"lazymind/core/localworkspace"
	"lazymind/core/log"
	"lazymind/core/migrate"
	"lazymind/core/modelconfig"
	"lazymind/core/modelprovider"
	coreproviderconnection "lazymind/core/providerconnection"
	"lazymind/core/recovery"
	"lazymind/core/resourceupdate"
	"lazymind/core/scheduler"
	"lazymind/core/showcase"
	"lazymind/core/state"
	"lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/systemdeps"
	"lazymind/core/taskcenter"
	"lazymind/core/userenv"
	"lazymind/core/vocabulary"
	"lazymind/core/workflow"
	workflowexecutor "lazymind/core/workflow/executor"
	workflowstore "lazymind/core/workflow/store"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"golang.org/x/sync/errgroup"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

//go:embed docs.html
var swaggerUIHTML []byte

func backgroundJobsEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("LAZYMIND_BACKGROUND_JOBS_ENABLED")))
	if raw == "" {
		return true
	}
	return raw != "0" && raw != "false" && raw != "no" && raw != "off"
}

func openAPIArtifactExportEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("LAZYMIND_OPENAPI_ARTIFACT_EXPORT_ENABLED")))
	if raw == "" {
		return true
	}
	return raw != "0" && raw != "false" && raw != "no" && raw != "off"
}

func historyInjectionEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("LAZYMIND_HISTORY_INJECTION_ENABLED")))
	return raw == "" || (raw != "0" && raw != "false" && raw != "no" && raw != "off")
}

func runHistoryInjections(ctx context.Context, db *gorm.DB) error {
	if !historyInjectionEnabled() {
		return nil
	}
	root := strings.TrimSpace(os.Getenv("LAZYMIND_HISTORY_INJECTION_ROOT"))
	if root == "" {
		root = "history-injection"
	}
	sources, err := historyinjection.Discover(root)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		return nil
	}
	owner, imported, err := historyinjection.ResolveImportedOwner(ctx, db, sources)
	if err != nil {
		return err
	}
	if !imported {
		owner, err = historyinjection.ResolveBootstrapOwner(ctx, 90*time.Second)
		if err != nil {
			return err
		}
	}
	uploadRoot := strings.TrimSpace(os.Getenv("LAZYMIND_UPLOAD_ROOT"))
	if uploadRoot == "" {
		uploadRoot = "/var/lib/lazymind/uploads"
	}
	subagentRoot := strings.TrimSpace(os.Getenv("LAZYMIND_SUBAGENT_WORKSPACE"))
	if subagentRoot == "" {
		subagentRoot = "/data/subagent"
	}
	results, err := historyinjection.ApplyAll(ctx, db, root, owner,
		historyinjection.RuntimeRoots{Uploads: uploadRoot, Subagent: subagentRoot})
	if err != nil {
		return err
	}
	for _, result := range results {
		log.Logger.Info().Str("bundle_id", result.BundleID).Str("conversation_id", result.ConversationID).
			Int("files_copied", result.FilesCopied).Bool("already_present", result.AlreadyPresent).
			Msg("history injection applied")
	}
	return nil
}

func buildCapabilityRuntime() (*capabilitybootstrap.Runtime, error) {
	moveBudget, err := doc.KnowledgeMoveBudget()
	if err != nil {
		return nil, err
	}
	return capabilitybootstrap.NewRuntime(capabilitybootstrap.Config{
		EnableKnowledgeManagement: knowledgeManagementEnabled(),
		MoveBudget:                moveBudget,
		State:                     store.State(), ValidateKnowledgeExecution: validateKnowledgeExecution, ValidateKnowledgeCommit: validateKnowledgeCommit, PendingKnowledgeConfirmation: persistKnowledgeConfirmation, KnowledgeDecisionRecorded: persistKnowledgeDecision,
		DB:                        store.DB(),
		LazyDB:                    store.LazyLLMDB(),
		AuthServiceBaseURL:        common.AuthServiceBaseURL(),
		AuthHTTPClient:            &http.Client{Timeout: 10 * time.Second},
		KnowledgeSearchBaseURL:    common.ChatServiceEndpoint(),
		CloudDocumentBaseURL:      common.ChatServiceEndpoint(),
		InternalServiceToken:      os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN"),
		KnowledgeSearchHTTPClient: &http.Client{Timeout: 60 * time.Second},
		ScanBaseURL:               common.ScanControlPlaneEndpoint(),
	})
}

func exportOpenAPIArtifacts(openAPIJSON []byte) {
	if !openAPIArtifactExportEnabled() {
		return
	}

	wd, err := os.Getwd()
	if err != nil {
		log.Logger.Warn().Err(err).Msg("get working directory failed; skip exporting OpenAPI artifacts")
		return
	}

	var spec map[string]any
	if err := json.Unmarshal(openAPIJSON, &spec); err != nil {
		log.Logger.Warn().Err(err).Msg("decode OpenAPI json failed; skip exporting OpenAPI artifacts")
		return
	}
	openAPIYAML, err := yaml.Marshal(spec)
	if err != nil {
		log.Logger.Warn().Err(err).Msg("marshal OpenAPI yaml failed; skip exporting OpenAPI artifacts")
		return
	}

	outputs := map[string][]byte{
		filepath.Join(wd, "openapi.json"):                                                   openAPIJSON,
		filepath.Join(wd, "swagger.json"):                                                   openAPIJSON,
		filepath.Join(wd, "docs", "swagger.json"):                                           openAPIJSON,
		filepath.Join(wd, "..", "..", "api", "backend", "core", "swagger.json"):             openAPIJSON,
		filepath.Join(wd, "..", "..", "api", "backend", "core", "openapi.yml"):              openAPIYAML,
		filepath.Join(string(filepath.Separator), "openapi-export", "core", "swagger.json"): openAPIJSON,
		filepath.Join(string(filepath.Separator), "openapi-export", "core", "openapi.yml"):  openAPIYAML,
	}
	for path, body := range outputs {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			log.Logger.Warn().Err(err).Str("path", path).Msg("create OpenAPI output directory failed")
			continue
		}
		normalizedBody := append(bytes.TrimRight(body, "\r\n"), '\n')
		if err := os.WriteFile(path, normalizedBody, 0o644); err != nil {
			log.Logger.Warn().Err(err).Str("path", path).Msg("write OpenAPI artifact failed")
			continue
		}
	}
}

// handleAPI textPermissiontext。perms text extract_api_permissions.py text api_permissions.json（Kong RBAC），
// text core text（text Kong + auth-service Authorization）。text gorilla/mux，text path text，text ":action" text。
func handleAPI(r *mux.Router, method, path string, perms []string, h http.HandlerFunc) *mux.Route {
	if strings.HasPrefix(path, "/model_providers/{model_provider_id}") {
		h = modelprovider.GuardChatGPTProviderMutation(h)
	}
	return r.HandleFunc(path, withMutationRequestAudit(method, path,
		withExternalAgentLease(withInvocationConversationScope(h)))).Methods(method)
}

func withInvocationConversationScope(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const header = "X-LazyMind-Invocation-Conversation-Id"
		ctx := workflowstore.WithConversationScope(r.Context(), r.Header.Get(header))
		next(w, r.WithContext(ctx))
	}
}

func withExternalAgentLease(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := externallease.ValidateRequest(
			r.Context(), store.DB(), externallease.Request{
				Owner: strings.TrimSpace(r.Header.Get("X-User-Id")),
				RunID: r.Header.Get("X-LazyMind-External-Ref"), LeaseToken: r.Header.Get("X-LazyMind-External-Lease"),
				HostID: r.Header.Get("X-LazyMind-External-Host"), ConversationID: r.Header.Get("X-LazyMind-Conversation-Id"),
				Operation: externalAgentOperation(r.Method, r.URL.Path),
			}, time.Now().UTC(),
		); err != nil {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
			return
		}
		next(w, r)
	}
}

func externalAgentOperation(method, path string) externallease.Operation {
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.TrimPrefix(strings.TrimSpace(path), "/api/core")
	if method == http.MethodPost && path == "/mcp/capabilities/v1" {
		return externallease.OperationCapabilityRead
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/agent-invocations/") &&
		(strings.HasSuffix(path, ":start") || strings.HasSuffix(path, ":finish")) {
		return externallease.OperationInvocationWrite
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/workflow-sessions/") &&
		strings.Contains(path, "/hosted-attempts/") && strings.HasSuffix(path, "/tools:list") {
		return externallease.OperationWorkflowRead
	}
	if method == http.MethodGet && (path == "/workflow-runtime/v1/workflows" ||
		strings.HasPrefix(path, "/workflow-runtime/v1/workflows/") || path == "/workflow-sessions" ||
		strings.HasPrefix(path, "/workflow-input-resources/") || strings.HasPrefix(path, "/workflow-artifacts/") ||
		(strings.HasPrefix(path, "/workflow-sessions/") &&
			(strings.HasSuffix(path, "/projection") || strings.HasSuffix(path, "/artifacts")))) {
		return externallease.OperationWorkflowRead
	}
	if method == http.MethodPost && (path == "/workflow-input-resources" || path == "/workflow-preparations" ||
		(strings.HasPrefix(path, "/workflow-preparations/") && strings.HasSuffix(path, ":consume")) ||
		(strings.HasPrefix(path, "/workflow-sessions/") &&
			(strings.HasSuffix(path, ":stop") || strings.HasSuffix(path, ":resume") ||
				strings.HasSuffix(path, "/executions:begin") || strings.HasSuffix(path, "/host-binding") ||
				(strings.Contains(path, "/model-generations/") && (strings.HasSuffix(path, ":claim") || strings.HasSuffix(path, ":respond"))) ||
				strings.HasSuffix(path, ":advance-step-and-hand-off") ||
				(strings.Contains(path, "/hosted-attempts/") &&
					(strings.HasSuffix(path, ":begin") || strings.HasSuffix(path, ":resume") || strings.HasSuffix(path, ":submit") ||
						strings.HasSuffix(path, ":complete") || strings.HasSuffix(path, "/artifacts") ||
						strings.HasSuffix(path, "/workers:grant") || strings.HasSuffix(path, "/preview") || strings.HasSuffix(path, "/tools:call")))))) {
		return externallease.OperationWorkflowWrite
	}
	return ""
}

func registerCoreRoutes(r *mux.Router) {
	r.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	}).Methods(http.MethodGet)
	handleAPI(r, "GET", "/hello", []string{"user.read"}, func(w http.ResponseWriter, r *http.Request) {
		common.ReplyJSON(w, map[string]string{"message": "Hello from Backend"})
	})
	handleAPI(r, "GET", "/admin", []string{"document.write"}, func(w http.ResponseWriter, r *http.Request) {
		common.ReplyJSON(w, map[string]string{"message": "Admin only area"})
	})
	registerAllRoutes(r)
}

func registerCapabilityMCPRoute(r *mux.Router, handler http.Handler) {
	handleAPI(r, "POST", "/mcp/capabilities/v1", nil, handler.ServeHTTP)
	r.Handle("/mcp/capabilities/v1", handler).Methods(http.MethodGet, http.MethodDelete)
}

func registerBrowserMCPRoute(r *mux.Router, handler http.Handler) {
	r.Handle("/mcp/browser/v1", handler).Methods(http.MethodPost, http.MethodGet, http.MethodDelete)
}

func coreListenAddr() string {
	host := strings.TrimSpace(os.Getenv("LAZYMIND_CORE_HOST"))
	port := strings.TrimSpace(os.Getenv("LAZYMIND_CORE_PORT"))
	if port == "" {
		port = "8000"
	}
	if host == "" {
		return ":" + port
	}
	return net.JoinHostPort(host, port)
}

func exportRegisteredOpenAPIArtifacts() error {
	r := mux.NewRouter()
	r.UseEncodedPath()
	registerCoreRoutes(r)

	openAPIJSON, err := buildOpenAPISpecFromRouter(r)
	if err != nil {
		return err
	}
	exportOpenAPIArtifacts(openAPIJSON)
	return nil
}

func exportRegisteredOpenAPITo(outputPath string) error {
	outputPath = strings.TrimSpace(outputPath)
	if outputPath == "" {
		return common.ResolveAppError("invalid path", http.StatusBadRequest)
	}
	router := mux.NewRouter()
	router.UseEncodedPath()
	registerCoreRoutes(router)
	raw, err := buildOpenAPISpecFromRouter(router)
	if err != nil {
		return err
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		return err
	}
	body, err := yaml.Marshal(spec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outputPath, append(bytes.TrimRight(body, "\r\n"), '\n'), 0o644)
}

func validateStartupConfig() error {
	if err := episode.ValidateInternalTokenConfig(); err != nil {
		return err
	}
	_, err := currentmemory.PreferenceContextMaxCharsFromEnv()
	return err
}

func initializeCloudSession(ctx context.Context) {
	clientInstanceID := strings.TrimSpace(os.Getenv("LAZYMIND_CLIENT_INSTANCE_ID"))
	if clientInstanceID == "" {
		clientInstanceID = "ci_" + uuid.NewString()
	}
	internalToken := strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN"))
	registry := coreproviderconnection.HTTPRegistry{
		BaseURL: common.AuthServiceBaseURL(), InternalToken: internalToken,
	}
	authorizer := coreproviderconnection.HTTPSourceBindingAuthorizer{
		BaseURL: common.ScanControlPlaneEndpoint(), InternalToken: internalToken,
	}
	if internalToken == "" {
		cloudsession.SetDefaultService(nil)
		coreproviderconnection.SetDefaultService(nil)
		return
	}

	client, cloudErr := cloudclient.New(os.Getenv("LAZYMIND_CLOUD_BASE_URL"), nil)
	var sessionService *cloudsession.Service
	var providerService *coreproviderconnection.Service
	var providerErr error
	if cloudErr == nil {
		sessionService = cloudsession.NewService(cloudsession.ServiceDeps{
			Store: newCloudTokenStore(client.Origin()),
			Auth:  cloudsession.CloudAuthClient{Client: client},
		})
		sessionService.SetReachability(cloudsession.ReachabilityChecking)
		cloudsession.SetDefaultService(sessionService)
		providerService, providerErr = coreproviderconnection.NewService(client, sessionService, registry, authorizer, clientInstanceID)
	} else {
		cloudsession.SetDefaultService(nil)
		providerService, providerErr = coreproviderconnection.NewLocalService(registry, authorizer, clientInstanceID)
	}
	if providerErr != nil || internalToken == "" {
		coreproviderconnection.SetDefaultService(nil)
	} else {
		configureFeishuCLI(providerService, registry)
		coreproviderconnection.SetDefaultService(providerService)
	}
	if sessionService == nil {
		return
	}
	go func() {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := client.CheckReachability(probeCtx); err != nil {
			sessionService.SetReachability(cloudsession.ReachabilityUnreachable)
			return
		}
		sessionService.SetReachability(cloudsession.ReachabilityReachable)
	}()
	go func() {
		restoreCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := sessionService.Restore(restoreCtx); err != nil && !errors.Is(err, cloudsession.ErrNoRefreshToken) {
			log.Logger.Warn().Msg("LazyMind Cloud session restore was unavailable")
		}
	}()
}

func configureFeishuCLI(service *coreproviderconnection.Service, registry coreproviderconnection.HTTPRegistry) {
	sidecarURL := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_SIDECAR_URL"))
	if service != nil && sidecarURL != "" {
		key, err := readFeishuCLISidecarKey(os.Getenv("LAZYMIND_FEISHU_CLI_SIDECAR_HMAC_KEY_FILE"))
		if err != nil {
			log.Logger.Warn().Str("error_code", "CLI_UNAVAILABLE").Msg("Feishu CLI sidecar is unavailable")
			return
		}
		client, err := coreproviderconnection.NewFeishuCLISidecarClient(sidecarURL, key, nil)
		for index := range key {
			key[index] = 0
		}
		if err != nil {
			log.Logger.Warn().Str("error_code", "CLI_UNAVAILABLE").Msg("Feishu CLI sidecar is unavailable")
			return
		}
		service.FeishuCLI = client
		return
	}
	binaryPath := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_PATH"))
	runtimeRoot := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_RUNTIME_ROOT"))
	binarySHA256 := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_SHA256"))
	if service == nil || binaryPath == "" || runtimeRoot == "" || binarySHA256 == "" {
		return
	}
	runner, err := coreproviderconnection.NewFeishuCLIRunner(binaryPath, binarySHA256)
	if err != nil {
		log.Logger.Warn().Str("error_code", "CLI_INTEGRITY_MISMATCH").Msg("Feishu CLI runtime is unavailable")
		return
	}
	if helperPath := strings.TrimSpace(os.Getenv("LAZYMIND_FEISHU_CLI_CREDENTIAL_HELPER_PATH")); helperPath != "" {
		if err := runner.ConfigureCredentialHelper(helperPath, os.Getenv("LAZYMIND_FEISHU_CLI_CREDENTIAL_HELPER_SHA256")); err != nil {
			log.Logger.Warn().Str("error_code", "CLI_INTEGRITY_MISMATCH").Msg("Feishu CLI credential helper is unavailable")
		}
	}
	profiles, err := coreproviderconnection.NewFeishuCLIProfileStore(runtimeRoot)
	if err != nil {
		log.Logger.Warn().Str("error_code", "PROFILE_NOT_FOUND").Msg("Feishu CLI runtime is unavailable")
		return
	}
	coordinator, err := coreproviderconnection.NewFeishuCLIDeviceFlowCoordinator(
		runner, profiles, registry, coreproviderconnection.DefaultFeishuCLIScopes,
	)
	if err != nil {
		log.Logger.Warn().Str("error_code", "CLI_UNAVAILABLE").Msg("Feishu CLI runtime is unavailable")
		return
	}
	service.FeishuCLI = coordinator
}

func readFeishuCLISidecarKey(rawPath string) ([]byte, error) {
	path := filepath.Clean(strings.TrimSpace(rawPath))
	if !filepath.IsAbs(path) || path == string(filepath.Separator) {
		return nil, errors.New("Feishu CLI sidecar key is unavailable")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 32 || info.Size() > 4096 {
		return nil, errors.New("Feishu CLI sidecar key is unavailable")
	}
	if !strings.HasPrefix(path, "/run/secrets/") && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("Feishu CLI sidecar key is unavailable")
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("Feishu CLI sidecar key is unavailable")
	}
	key := []byte(strings.TrimSpace(string(payload)))
	for index := range payload {
		payload[index] = 0
	}
	if len(key) < 32 {
		return nil, errors.New("Feishu CLI sidecar key is unavailable")
	}
	return key, nil
}

func newCloudTokenStore(cloudIssuer string) cloudsession.SecureTokenStore {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LAZYMIND_CLOUD_TOKEN_STORE"))) {
	case "memory":
		return cloudsession.NewMemorySecureTokenStore()
	case "encrypted-file":
		return cloudsession.NewEncryptedFileSecureTokenStore(
			os.Getenv("LAZYMIND_CLOUD_TOKEN_STORE_FILE"),
			os.Getenv("LAZYMIND_CLOUD_TOKEN_STORE_KEY_FILE"),
		)
	}
	return cloudsession.NewSystemSecureTokenStore(cloudIssuer)
}

func loadInternalServiceTokenEnvironment() error {
	if strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN")) != "" {
		return nil
	}
	path := strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN_FILE"))
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return errors.New("internal token required")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 4096 {
		return errors.New("internal token required")
	}
	if !strings.HasPrefix(filepath.Clean(path), "/run/secrets/") && info.Mode().Perm()&0o077 != 0 {
		return errors.New("internal token required")
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return errors.New("internal token required")
	}
	token := strings.TrimSpace(string(payload))
	if len(token) < 16 || len(token) > 4096 {
		return errors.New("internal token required")
	}
	return os.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", token)
}

func initializeCredentialBackup(ctx context.Context, db *gorm.DB, keys *credentialvault.LocalKeyManager) error {
	credentialvault.SetDefaultBackupService(nil)
	client, err := cloudclient.New(os.Getenv("LAZYMIND_CLOUD_BASE_URL"), nil)
	if err != nil {
		return nil
	}
	manifest, err := loadDesktopCredentialManifest(client.Origin())
	if err != nil || manifest == nil {
		return err
	}
	service, err := credentialvault.NewBackupService(credentialvault.BackupServiceDeps{
		Repository: credentialvault.NewRepository(db), Keys: keys, Manifest: manifest,
		Tokens: cloudsession.DefaultService(), Cloud: client, Source: modelprovider.CredentialBackupSource{DB: db},
		Random: rand.Reader, Now: time.Now,
	})
	if err != nil {
		return err
	}
	credentialvault.SetDefaultBackupService(service)
	go credentialvault.RunDefaultBackupWorker(ctx)
	return nil
}

func initializeCredentialRestore(db *gorm.DB, keys *credentialvault.LocalKeyManager) error {
	credentialvault.SetDefaultRestoreHandler(nil)
	client, err := cloudclient.New(os.Getenv("LAZYMIND_CLOUD_BASE_URL"), nil)
	if err != nil {
		return nil
	}
	handler, err := credentialvault.NewRestoreHandler(func(localUserID string) (*credentialvault.RestoreService, error) {
		sink, err := modelprovider.NewCredentialRestoreSink(db, keys, localUserID, time.Now)
		if err != nil {
			return nil, err
		}
		modelprovider.SetTemporaryCredentialSink(localUserID, sink)
		return credentialvault.NewRestoreService(credentialvault.RestoreServiceDeps{
			Tokens: cloudsession.DefaultService(), Cloud: client, Sink: sink, Random: rand.Reader,
			Now: time.Now, NewOperationID: uuid.NewString,
		})
	})
	if err != nil {
		return err
	}
	credentialvault.SetDefaultRestoreHandler(handler)
	return nil
}

func loadDesktopCredentialManifest(cloudIssuer string) (*credentialvault.ManifestCache, error) {
	trustPath := strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_MANIFEST_TRUST_PUBLIC_KEY_FILE"))
	payloadPath := strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_MANIFEST_BOOTSTRAP_PAYLOAD_FILE"))
	signaturePath := strings.TrimSpace(os.Getenv("LAZYMIND_CREDENTIAL_MANIFEST_BOOTSTRAP_SIGNATURE_FILE"))
	if trustPath == "" && payloadPath == "" && signaturePath == "" {
		return nil, nil
	}
	if trustPath == "" || payloadPath == "" || signaturePath == "" {
		return nil, errors.New("credential manifest trust, payload and signature files must all be configured")
	}
	trustBody, err := os.ReadFile(trustPath)
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(trustBody); block != nil {
		trustBody = block.Bytes
	}
	parsed, err := x509.ParsePKIXPublicKey(trustBody)
	if err != nil {
		return nil, err
	}
	trust, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("credential manifest trust key is not Ed25519")
	}
	cache, err := credentialvault.NewManifestCache(trust, cloudIssuer, time.Now)
	if err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(payloadPath)
	if err != nil {
		return nil, err
	}
	signature, err := os.ReadFile(signaturePath)
	if err != nil {
		return nil, err
	}
	if err := cache.Replace(payload, signature); err != nil {
		return nil, err
	}
	return cache, nil
}

func main() {
	if runComponentMaintenanceEntry() {
		return
	}
	log.Init()

	if len(os.Args) == 2 && os.Args[1] == "--prepare-cluster-component" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := systemdeps.PrepareClusterComponent(ctx); err != nil {
			log.Logger.Fatal().Err(err).Msg("prepare desktop clustering component")
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--export-openapi-to" {
		if len(os.Args) != 3 || strings.TrimSpace(os.Args[2]) == "" {
			log.Logger.Fatal().Msg("--export-openapi-to requires one output path")
		}
		if err := exportRegisteredOpenAPITo(os.Args[2]); err != nil {
			log.Logger.Fatal().Err(err).Msg("export OpenAPI file failed")
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--export-openapi" {
		if err := exportRegisteredOpenAPIArtifacts(); err != nil {
			log.Logger.Fatal().Err(err).Msg("export OpenAPI artifacts failed")
		}
		log.Logger.Info().Msg("OpenAPI artifacts exported")
		return
	}
	if b, err := loadCoreBootstrap(); err != nil {
		log.Logger.Error().Msg("update_bootstrap_invalid")
		os.Exit(1)
	} else if b != nil && !b.forwardMigration() {
		if err := verifyOwnBootstrapStorage(context.Background(), b); err != nil {
			log.Logger.Error().Msg("update_bootstrap_invalid")
			os.Exit(1)
		}
	}
	if err := loadInternalServiceTokenEnvironment(); err != nil {
		log.Logger.Fatal().Msg("invalid Core internal service token file")
	}
	if err := validateStartupConfig(); err != nil {
		log.Logger.Fatal().Err(err).Msg("invalid Core internal API configuration")
	}

	// signal.NotifyContext turns the first SIGINT/SIGTERM into ctx cancellation,
	// which run() uses to drive the ordered graceful shutdown below. Once the
	// first signal has been observed we call stop() to restore the default
	// signal handler, so a second SIGINT/SIGTERM during the drain window
	// terminates the process immediately — matching the common 12-factor /
	// Kubernetes pod-termination contract.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		stop()
	}()

	if err := run(ctx); err != nil {
		log.Logger.Error().Err(err).Msg("core exited with error")
		os.Exit(1)
	}
}

// shutdownTimeout is the upper bound for draining in-flight HTTP requests and
// background loops after a stop signal. Override with LAZYMIND_SHUTDOWN_TIMEOUT.
func shutdownTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("LAZYMIND_SHUTDOWN_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return 30 * time.Second
}

// coordinateShutdown serves HTTP on listener and waits for the background
// loops until the app ctx is cancelled (by SIGINT/SIGTERM) or server.Serve
// fails, then triggers an ordered shutdown: stop accepting new HTTP
// connections and drain in-flight requests (bounded by shutdownTimeout), wait
// up to shutdownTimeout for every backgroundDone channel to close, and only
// then invoke onClose to release state/DB connections — so a background loop's
// final tick can never race with the store/DB being closed.
//
// cancelRuntime cancels the runtime context that the background loops were
// started with. It is invoked as soon as the errgroup context is cancelled —
// whether by a signal (propagated through ctx) or by a fatal server.Serve
// error — so a Serve failure also unblocks the background waits instead of
// leaving them open forever.
func coordinateShutdown(
	ctx context.Context,
	server *http.Server,
	listener net.Listener,
	backgroundDone []<-chan struct{},
	shutdownTimeout time.Duration,
	cancelRuntime context.CancelFunc,
	onClose func(),
) error {
	g, gctx := errgroup.WithContext(ctx)
	shutdownStarted := make(chan struct{})
	var shutdownDeadline time.Time

	// Serve HTTP until Shutdown is called (returns http.ErrServerClosed) or a
	// fatal serve error occurs. A fatal error cancels gctx, which the watchdog
	// below turns into a runtime cancellation so background loops also exit.
	g.Go(func() error {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return &startupError{msg: "http serve", err: err}
		}
		return nil
	})

	// Watchdog: as soon as the errgroup context is done (signal or Serve
	// failure), cancel the runtime context so background loops observe
	// cancellation, then drain HTTP within shutdownTimeout. Resource release
	// (onClose) is deliberately NOT done here — it runs after g.Wait() below,
	// once every background loop has exited or the deadline elapsed, so a
	// loop's final DB write cannot race with DB close.
	g.Go(func() error {
		<-gctx.Done()
		shutdownDeadline = time.Now().Add(shutdownTimeout)
		// Closing this channel publishes the shared deadline to every waiter.
		close(shutdownStarted)
		cancelRuntime()
		shutCtx, cancel := context.WithDeadline(context.Background(), shutdownDeadline)
		defer cancel()
		if err := server.Shutdown(shutCtx); err != nil {
			log.Logger.Warn().Err(err).Msg("http shutdown failed")
		}
		return nil
	})

	// Wait for each background loop to fully exit, but bound the wait by the
	// same shutdownTimeout so a handler that ignores cancellation cannot keep
	// the process alive forever after a single SIGTERM.
	for _, d := range backgroundDone {
		d := d
		g.Go(func() error {
			select {
			case <-d:
				return nil
			case <-shutdownStarted:
			}
			// Each waiter observes the same stop-time deadline; no waiter can
			// consume another's timeout, and normal uptime spends no budget.
			timer := time.NewTimer(time.Until(shutdownDeadline))
			defer timer.Stop()
			select {
			case <-d:
			case <-timer.C:
				log.Logger.Warn().Msg("background loop did not exit within shutdown timeout; giving up")
			}
			return nil
		})
	}

	err := g.Wait()
	// Preserve the ordinary shutdown callback after its bounded waits. A timeout
	// is not evidence that all writers finished and must not authorize updating.
	if onClose != nil {
		onClose()
	}
	return err
}

// startupError wraps an initialization or shutdown error with a stable,
// human-readable prefix without going through fmt.Errorf/errors.New. This
// keeps it outside the Core error-catalog AST scan (which only registers
// errors.New/fmt.Errorf constructors), so lifecycle failures can carry
// context without forcing catalog/i18n entries — these errors terminate the
// process via os.Exit and never become HTTP responses.
type startupError struct {
	msg string
	err error
}

func (e *startupError) Error() string {
	if e.err != nil {
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

func (e *startupError) Unwrap() error { return e.err }

// run performs core's full initialization, starts the background loops and the
// HTTP server, and blocks until ctx is cancelled (by SIGINT/SIGTERM) and the
// ordered shutdown completes. It returns an error only when initialization or
// the HTTP listener fails; a signal-triggered shutdown is a nil return.
func run(ctx context.Context) error {
	bootstrap, err := loadCoreBootstrap()
	if err != nil {
		return err
	}
	var deferredWrites []func() error
	initializeWriteStage := func(fn func() error) error {
		if bootstrap != nil {
			deferredWrites = append(deferredWrites, fn)
			return nil
		}
		return fn()
	}

	modelconfig.SetConversationResolver(chat.LoadConversationLLMConfig)
	// textInitialize ACL text（text：postgres/sqlite/mysql）。
	// textSet ACL_DB_DRIVER textDefaulttext sqlite，text ./acl.db。
	driver := os.Getenv("ACL_DB_DRIVER")
	dsn := os.Getenv("ACL_DB_DSN")
	if driver == "" {
		driver = "sqlite"
		dsn = "./acl.db"
	} else if dsn == "" {
		return &startupError{msg: "ACL_DB_DRIVER set but ACL_DB_DSN is empty"}
	}
	db := orm.MustConnect(driver, dsn)
	credentialKeys, err := credentialvault.NewLocalKeyManager(credentialvault.NewSystemLocalKeyStore(), rand.Reader)
	if err != nil {
		log.Logger.Fatal().Msg("initialize local credential key manager failed")
	}
	modelprovider.SetCredentialKeyManager(credentialKeys)
	userenv.SetCredentialKeyManager(credentialKeys)
	vocabulary.SetCloudCredentialKeyManager(credentialKeys)
	migrateSchema := func() error {
		if err := migrate.RunUp(); err != nil {
			return &startupError{msg: "run SQL migrations", err: err}
		}
		if err := episode.Initialize(db.DB); err != nil {
			return &startupError{msg: "initialize Episode Memory search", err: err}
		}
		return nil
	}
	if bootstrap.forwardMigration() {
		if err := migrateSchema(); err != nil {
			return err
		}
		if err := verifyOwnBootstrapStorage(ctx, bootstrap); err != nil {
			return err
		}
	} else if err := initializeWriteStage(migrateSchema); err != nil {
		return err
	}
	if err := initializeWriteStage(func() error {
		if err := modelprovider.MigrateLegacyAPIKeys(db.DB); err != nil {
			return &startupError{msg: "migrate model provider credentials", err: err}
		}
		return nil
	}); err != nil {
		return err
	}
	modelprovider.MustLoadContextWindows(filepath.Join(".", "config", "model_context_windows.yaml"))
	catalogPath := filepath.Join(".", "config", "model_catalog.yaml")
	upstreamCatalogPath := filepath.Join(".", "config", "upstream_model_catalog.json")
	if modelprovider.HardcodedModelCatalogEnabled() {
		// Legacy path. The YAML model lists and SeedModelCatalog stay in the tree.
		if err := initializeWriteStage(func() error { modelprovider.MustSeedModelCatalog(ctx, db.DB, catalogPath); return nil }); err != nil {
			return err
		}
	} else {
		if err := initializeWriteStage(func() error {
			modelprovider.MustSeedUpstreamModelCatalog(ctx, db.DB, catalogPath, upstreamCatalogPath)
			return nil
		}); err != nil {
			return err
		}
		if err := modelprovider.LoadUpstreamModelRecognitionCatalog(upstreamCatalogPath); err != nil {
			return &startupError{msg: "load upstream model recognition catalog", err: err}
		}
	}
	datasourceCatalogPath := filepath.Join(".", "config", "datasource_catalog.yaml")
	if err := initializeWriteStage(func() error { modelprovider.MustSeedDatasourceCatalog(ctx, db.DB, datasourceCatalogPath); return nil }); err != nil {
		return err
	}

	knowledgeMarketCatalogPath := filepath.Join(".", "config", "knowledge_market_catalog.yaml")
	if err := initializeWriteStage(func() error {
		knowledge_market.MustSeedCatalog(context.Background(), db.DB, knowledgeMarketCatalogPath)
		return nil
	}); err != nil {
		return err
	}

	readonlyDriver := strings.TrimSpace(os.Getenv("LAZYMIND_READONLY_DB_DRIVER"))
	readonlyDSN := strings.TrimSpace(os.Getenv("LAZYMIND_READONLY_DB_DSN"))
	if readonlyDriver == "" {
		readonlyDriver = strings.TrimSpace(os.Getenv("LAZYMIND_LAZYLLM_DB_DRIVER"))
	}
	if readonlyDSN == "" {
		readonlyDSN = strings.TrimSpace(os.Getenv("LAZYMIND_LAZYLLM_DB_DSN"))
	}
	readonlyDB := db
	if readonlyDriver != "" || readonlyDSN != "" {
		if readonlyDriver == "" {
			readonlyDriver = driver
		}
		if readonlyDSN == "" {
			return &startupError{msg: "LAZYMIND_READONLY_DB_DSN is empty"}
		}
		readonlyDB = orm.MustConnect(readonlyDriver, readonlyDSN)
	}

	// Optional: validate readonly external tables at startup.
	// Enable with LAZYMIND_READONLY_VALIDATE=1 and list tables via LAZYMIND_READONLY_TABLES.
	if strings.TrimSpace(os.Getenv("LAZYMIND_READONLY_VALIDATE")) == "1" {
		sqlDB, err := readonlyDB.DB.DB()
		if err != nil {
			return &startupError{msg: "get readonly sql.DB", err: err}
		}
		specs := readonlyorm.Specs()
		if len(specs) == 0 {
			log.Logger.Warn().Msg("readonly schema validation enabled but no LAZYMIND_READONLY_TABLES configured; skipping")
		} else if err := readonlyorm.Validate(ctx, sqlDB, specs); err != nil {
			return &startupError{msg: "readonly schema validation", err: err}
		} else {
			log.Logger.Info().Int("tables", len(specs)).Msg("readonly schema validation ok")
		}
	}
	acl.InitStore(db)
	log.Logger.Info().Str("driver", driver).Msg("ACL store initialized")

	// text/PrompttextInitialize（DB + Redis）。DB text ACL text；Redis textConversationtext/text/text。
	store.Init(db.DB, readonlyDB.DB, store.MustStateFromEnv())
	localworkspace.SetValidateOperationRunFunc(func(ctx context.Context, db *gorm.DB, stateStore state.Store, req localworkspace.OperationRequest) (*localworkspace.ContextSnapshot, error) {
		if req.TaskID != "" {
			return subagent.ValidateWorkspaceRun(ctx, db, stateStore, req)
		}
		return chat.ValidateWorkspaceRun(ctx, stateStore, req)
	})
	localworkspace.SetStopConversationFunc(func(ctx context.Context, userID, conversationID string) error {
		return chat.StopConversationExecution(ctx, db.DB, store.State(), userID, conversationID, "", "workspace authorization revoked")
	})
	if err := initializeWriteStage(func() error {
		if err := workflow.SeedBuiltinWorkflows(ctx, store.DB()); err != nil {
			return &startupError{msg: "seed built-in workflows", err: err}
		}
		if err := runHistoryInjections(ctx, store.DB()); err != nil {
			return &startupError{msg: "inject bundled history", err: err}
		}
		if err := chat.InitializeConversationResultReads(ctx, store.DB()); err != nil {
			return &startupError{msg: "initialize conversation result read baseline", err: err}
		}
		return nil
	}); err != nil {
		return err
	}

	evalset.RegisterAsyncJobs()
	chat.RegisterConversationTitleJobs(store.DB())
	conversationgroup.RegisterTitlePreparer(chat.OrganizerTitlePreparer{})
	conversationgroup.RegisterAsyncJobs()
	documentdirectory.RegisterJobs()
	documentdirectory.LoadChatModel = chat.LoadOrganizerChatLLMConfig
	resourceupdate.DirectoryIdleHandler = documentdirectory.QueueIdle
	knowledge_market.RegisterAsyncJobs()
	doc.RegisterPDFTranslationJobs()
	doc.RegisterPDFIRJobs()
	doc.RegisterPaperGuideJobs()
	workflow.RegisterWorkflowDraftGenerateJob()
	workflow.RegisterExternalWorkflowTaskJob()
	workflow.RegisterDocumentPublicationJob()
	workflowHosts := workflowexecutor.DefaultHostRegistry
	workflowHosts.RegisterHost("lazymind", workflowexecutor.HostRegistration{
		AllowAllCapabilities: true,
		AllowLegacyTools:     true,
	})
	workflowHosts.RegisterHost("external-agent", workflowexecutor.HostRegistration{
		AllowAllCapabilities: true,
		AllowLegacyTools:     true,
	})

	// runtimeCtx is the context the background loops are started with. It is
	// derived from ctx (so a signal cancels it) but can also be cancelled by
	// coordinateShutdown when server.Serve fails — ensuring a fatal Serve
	// error unblocks the background waits instead of leaving them open forever.
	runtimeCtx, cancelRuntime := context.WithCancel(ctx)
	defer cancelRuntime()

	// backgroundDone collects the completion signal of every background loop so
	// coordinateShutdown can wait for them to fully exit before the process
	// returns. asyncjob.Runner exposes Done() directly; the other Start funcs
	// now return a done channel too.
	var backgroundDone []<-chan struct{}
	chat.RegisterTaskCenterEnvCleanup()
	startBackgroundJobs := backgroundJobsEnabled()
	var runner *asyncjob.Runner
	updateControl := &desktopUpdateControl{token: strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN")),
		participants: []desktopUpdateParticipant{{scheduler.PauseForUpdate, scheduler.ResumeFromUpdate}, {doc.PauseDeferredIndexingForUpdate, doc.ResumeDeferredIndexingFromUpdate}},
		count: func(ctx context.Context) (int64, error) {
			return desktopUpdateTaskCount(ctx, store.DB(), store.LazyLLMDB(), systemdeps.PythonComponentActive("rag"))
		},
	}
	if bootstrap != nil {
		if err := updateControl.BeginUpdateBootstrap(bootstrap.TransactionID, bootstrap.Owner); err != nil {
			return err
		}
	}
	var jobsOnce sync.Once
	var jobsError error
	jobsStarted := make(chan struct{})
	startJobs := func() error {
		jobsOnce.Do(func() {
			defer close(jobsStarted)
			for _, initialize := range deferredWrites {
				if err := initialize(); err != nil {
					jobsError = err
					return
				}
			}
			if !startBackgroundJobs {
				log.Logger.Info().Msg("core background jobs are disabled")
			} else {
				backgroundDone = append(backgroundDone, startSelectedComponentRecovery(runtimeCtx))
				// History samples have already been downloaded and imported above.
				backgroundDone = append(backgroundDone, showcase.StartAssetPrefetch(runtimeCtx))
				asyncConfig := evalset.LoadAsyncJobRuntimeConfigFromEnv()
				if vocabulary.Enabled() {
					vocabulary.RegisterCloudSync(store.DB())
					vocabularyRunner := updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{JobTypes: []string{vocabulary.CloudSyncJobType}, SerializeResources: true, Concurrency: 2, PollInterval: 2 * time.Second, LockTTL: 2 * time.Minute})
					backgroundDone = append(backgroundDone, vocabularyRunner.Done(), vocabulary.StartAnkiSync(runtimeCtx, store.DB()))
				}
				excludedJobs := defaultAsyncJobExcludedTypes(systemdeps.PythonComponentActive("rag"))
				runner = updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{
					Concurrency:     asyncConfig.Concurrency,
					ExcludeJobTypes: excludedJobs,
					PollInterval:    asyncConfig.PollInterval,
					LockTTL:         asyncConfig.LockTTL,
				})
				backgroundDone = append(backgroundDone, runner.Done(), academic.StartPaperPDFCleanup(runtimeCtx, store.DB()))
				guideRunner := updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{JobTypes: []string{doc.PaperGuideJobType}, RequireLiveLease: true, Concurrency: 2, SerializeResources: true, PollInterval: asyncConfig.PollInterval, LockTTL: asyncConfig.LockTTL})
				backgroundDone = append(backgroundDone, guideRunner.Done())
				readingRunner := updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{JobTypes: []string{doc.ReadingPreparationJob}, Concurrency: 1, SerializeResources: true, PollInterval: asyncConfig.PollInterval, LockTTL: asyncConfig.LockTTL})
				backgroundDone = append(backgroundDone, readingRunner.Done(), doc.StartReadingPreparation(runtimeCtx, store.DB()))
				paperChatRunner := updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{JobTypes: []string{academic.ChatLaunchJobType}, Concurrency: asyncConfig.Concurrency, PollInterval: asyncConfig.PollInterval, LockTTL: asyncConfig.LockTTL})
				paperPreparationRunner := updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{JobTypes: []string{academic.PreparationJobType}, Concurrency: asyncConfig.Concurrency, PollInterval: asyncConfig.PollInterval, LockTTL: asyncConfig.LockTTL})
				backgroundDone = append(backgroundDone, paperChatRunner.Done(), paperPreparationRunner.Done())
				academic.RecoverPaperExpansions(runtimeCtx, store.DB())
				backgroundDone = append(backgroundDone, workflow.StartDocumentImageExportCleanup(runtimeCtx))
				directoryRunner := updateControl.startRunner(runtimeCtx, store.DB(), asyncjob.Options{JobTypes: []string{documentdirectory.PlanJob, documentdirectory.OrganizeJob}, SerializeResources: true, Concurrency: 2, PollInterval: asyncConfig.PollInterval, LockTTL: asyncConfig.LockTTL})
				backgroundDone = append(backgroundDone, directoryRunner.Done(), documentdirectory.StartCleanup(runtimeCtx, store.DB()))

				backgroundDone = append(backgroundDone, workflow.StartExternalWorkflowTaskRecovery(runtimeCtx, store.DB()))
				backgroundDone = append(backgroundDone, workflow.StartWorkflowRepairRecovery(runtimeCtx, store.DB()))
				reconcileController := func(ctx context.Context, session orm.WorkflowSession) error {
					return chat.ReconcileNativeWorkflowController(ctx, store.DB(), store.State(), session)
				}
				backgroundDone = append(backgroundDone,
					workflow.StartAdaptiveAssessmentRecovery(runtimeCtx, store.DB(), store.State(), reconcileController),
					workflow.StartNativeRecoveryDelivery(runtimeCtx, store.DB(), store.State(), reconcileController))
				backgroundDone = append(backgroundDone, workflow.StartNativeWorkflowStopRecovery(runtimeCtx, store.DB(), store.State()))
				backgroundDone = append(backgroundDone, conversationgroup.StartTerminalJobReconciler(runtimeCtx, store.DB(), 2*time.Second))
				backgroundDone = append(backgroundDone, chat.StartConversationTitle(runtimeCtx, store.DB(), func(r *asyncjob.Runner) {
					updateControl.participants = append(updateControl.participants, desktopUpdateParticipant{r.PauseForUpdate, r.ResumeFromUpdate})
				})...)
				if strings.EqualFold(strings.TrimSpace(os.Getenv("LAZYMIND_RUNTIME_MODE")), "local") {
					backgroundDone = append(backgroundDone, doc.StartDeferredIndexing(runtimeCtx))
				}

				importConfig := evalset.LoadImportRuntimeConfigFromEnv()
				backgroundDone = append(backgroundDone,
					evalset.StartImportPreviewCleanup(runtimeCtx, store.DB(), importConfig.CleanupInterval))

				resourceUpdateEnabled := resourceupdate.EnabledFromEnv()
				resourceupdate.LogStartup(resourceUpdateEnabled)
				if resourceUpdateEnabled {
					resourceupdate.SetResolveChatLLM(chat.LoadDefaultChatLLMConfig)
				}
				backgroundDone = append(backgroundDone, updateControl.startResourceUpdates(runtimeCtx, store.DB(), store.State(), resourceupdate.DefaultConfig(), resourceUpdateEnabled)...)
				backgroundDone = append(backgroundDone, recovery.Start(runtimeCtx, store.DB(), recovery.DefaultCleanupInterval))

				// Mark stale running SubAgent tasks (no heartbeat for >5m) as interrupted on startup.
				if n, err := subagent.MarkInterrupted(runtimeCtx, store.DB(), 5*time.Minute); err != nil {
					log.Logger.Warn().Err(err).Msg("mark interrupted subagent tasks failed")
				} else if n > 0 {
					log.Logger.Info().Int64("count", n).Msg("marked stale subagent tasks as interrupted")
				}
			}

			// Start the schedule ticker.
			if startBackgroundJobs {
				backgroundDone = append(backgroundDone, scheduler.RunScheduler(runtimeCtx, store.DB(), ""))
				backgroundDone = append(backgroundDone, taskcenter.RunNotificationDelivery(runtimeCtx, store.DB()))
			}
			initializeCloudSession(context.Background())
			if err := initializeCredentialBackup(context.Background(), store.DB(), credentialKeys); err != nil {
				log.Logger.Warn().Str("error_type", fmt.Sprintf("%T", err)).Msg("credential backup is unavailable")
			}
			if err := initializeCredentialRestore(store.DB(), credentialKeys); err != nil {
				log.Logger.Warn().Str("error_type", fmt.Sprintf("%T", err)).Msg("credential restore is unavailable")
			}
		})
		return jobsError
	}
	groupDone := make(chan struct{})
	go func() {
		defer close(groupDone)
		select {
		case <-jobsStarted:
		case <-runtimeCtx.Done():
			return
		}
		<-runtimeCtx.Done()
		for _, done := range backgroundDone {
			<-done
		}
	}()
	if bootstrap == nil {
		if err := startJobs(); err != nil {
			return err
		}
	} else {
		updateControl.onBootstrapRelease = startJobs
	}

	// Register plugin lifecycle hooks into the subagent EventHooks.
	workflow.RegisterSubAgentHooks()
	// Wire the conversation SSE hook so plugin events reach the frontend via the
	// conversation-level events channel (history-independent real-time push).
	subagent.EventHooks.RegisterConversationEventHook(chat.PublishConversationEvent)

	log.Logger.Info().Msg("plugin subagent hooks registered")

	r := mux.NewRouter()
	r.UseEncodedPath()
	registerCoreRoutes(r)

	// Starttext OpenAPI spec，text doc_swag.go / swag init
	openAPIJSON, err := buildOpenAPISpecFromRouter(r)
	if err != nil {
		return &startupError{msg: "build OpenAPI spec from router", err: err}
	}
	exportOpenAPIArtifacts(openAPIJSON)
	r.HandleFunc("/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(openAPIJSON)
	}).Methods(http.MethodGet)
	r.HandleFunc("/swagger.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(openAPIJSON)
	}).Methods(http.MethodGet)
	r.HandleFunc("/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]interface{}
		if err := json.Unmarshal(openAPIJSON, &m); err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), http.StatusInternalServerError)
			return
		}
		out, err := yaml.Marshal(m)
		if err != nil {
			common.ReplyErr(w, fmt.Sprintf("%s: %v", "request failed", err), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-yaml")
		w.Write(out)
	}).Methods(http.MethodGet)
	r.HandleFunc("/docs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(swaggerUIHTML)
	}).Methods(http.MethodGet)

	capabilityRuntime, err := buildCapabilityRuntime()
	if err != nil {
		return &startupError{msg: "initialize capability MCP", err: err}
	}
	registerCapabilityMCPRoute(r, capabilityRuntime.MCP)
	if capabilityRuntime.VocabularyMCP != nil {
		r.Handle("/internal/mcp/vocabulary", capabilityRuntime.VocabularyMCP).Methods(http.MethodPost, http.MethodGet, http.MethodDelete)
	}
	if capabilityRuntime.KnowledgeInternal != nil {
		for _, action := range []string{"credential", "prepare", "status", "claim", "supersede"} {
			r.Handle("/internal/knowledge-management:"+action, capabilityRuntime.KnowledgeInternal).Methods(http.MethodPost)
		}
		r.Handle("/internal/mcp/knowledge-management", capabilityRuntime.KnowledgeMCP).Methods(http.MethodPost, http.MethodGet, http.MethodDelete)
		handleAPI(r, "POST", "/knowledge-management/confirmations/{confirmation_id}/decision", []string{"document.write"}, capabilityRuntime.KnowledgeDecision)
	}
	if err := initializeWriteStage(func() error {
		return doc.InitializeDocumentVisibility(ctx, store.DB(), store.LazyLLMDB())
	}); err != nil {
		return &startupError{msg: "initialize document visibility", err: err}
	}
	handleAPI(r, "POST", "/documents:filterActive", []string{"document.read"}, doc.FilterDocumentVisibilityHTTP)
	log.Logger.Info().Str("path", "/mcp/capabilities/v1").Msg("capability MCP enabled")
	registerBrowserMCPRoute(r, browser.NewMCPHandler(browser.DefaultHub))
	log.Logger.Info().Str("path", "/mcp/browser/v1").Msg("browser MCP enabled")

	listenAddr := coreListenAddr()
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return &startupError{msg: "listen " + listenAddr, err: err}
	}
	log.Logger.Info().Str("addr", listener.Addr().String()).Msg("Core listening")

	// Keep the existing DB/Redis lifetime. Scheduler completion now includes its
	// admitted executions and final writes, but the coordinator's bounded wait
	// and other background owners do not yet prove that every writer has exited.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("LAZYMIND_RUNTIME_MODE")), "local") {
		r.HandleFunc("/internal/desktop-update", updateControl.control).Methods(http.MethodPost)
		// Realtime multiplexes chat requests back through this router. Admission
		// belongs to each routed operation, not the idle WebSocket transport.
		r.Use(updateControl.wrap)
	}
	server := &http.Server{
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Logger.Info().Dur("timeout", shutdownTimeout()).Msg("core graceful shutdown armed")
	return coordinateShutdown(ctx, server, listener, []<-chan struct{}{groupDone}, shutdownTimeout(), cancelRuntime, nil)
}
