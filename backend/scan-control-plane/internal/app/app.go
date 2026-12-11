package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lazymind/scan_control_plane/internal/access"
	adminservice "github.com/lazymind/scan_control_plane/internal/admin"
	"github.com/lazymind/scan_control_plane/internal/config"
	"github.com/lazymind/scan_control_plane/internal/coreclient"
	"github.com/lazymind/scan_control_plane/internal/dbbootstrap"
	"github.com/lazymind/scan_control_plane/internal/observability"
	"github.com/lazymind/scan_control_plane/internal/server"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/connector"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/connector/feishu"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/connector/localfs"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/connector/notion"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/crawl"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/schedule"
	sourceengine "github.com/lazymind/scan_control_plane/internal/sourceengine/source"
	stateengine "github.com/lazymind/scan_control_plane/internal/sourceengine/state"
	taskengine "github.com/lazymind/scan_control_plane/internal/sourceengine/task"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/tree"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/worker"
	scanstate "github.com/lazymind/scan_control_plane/internal/state"
	store "github.com/lazymind/scan_control_plane/internal/store/source"
	_ "github.com/lib/pq"
)

type App struct {
	server  *http.Server
	runtime *Runtime
}

type Components struct {
	Repository                        *store.SQLRepository
	CoreResource                      coreclient.ResourceClient
	CoreClient                        coreclient.Client
	DatasetUsageClient                coreclient.DatasetUsageClient
	AgentClient                       localfs.AgentClient
	AgentToken                        string
	InternalToken                     string
	LocalFSDefaultAgentID             string
	LocalFSPublicRoot                 string
	LocalFSAllowedRoots               []string
	LocalFSDynamicRoots               bool
	AuthConnectionClient              feishu.AuthConnectionClient
	AdminVerifier                     access.AdminVerifier
	FeishuClient                      feishu.FeishuClient
	TempObjectStore                   worker.TempObjectStore
	JobQueue                          taskengine.JobQueue
	Scheduler                         *schedule.CheckpointScheduleEngine
	TargetSearchCacheStore            tree.TargetSearchCacheStore
	TargetTreeOptions                 []tree.TargetTreeOption
	TargetSearchCachePrewarmer        *targetTreeCachePrewarmer
	ParseWorkerRunner                 *worker.Runner
	CrawlWorker                       *crawl.RunOnceWorker
	CoreResultRunner                  *worker.ReconcilerRunner
	BindingCleanupRunner              *worker.BindingCleanupRunner
	TempCleanupRunner                 *worker.TempCleanupRunner
	Metrics                           *observability.Registry
	Logger                            *observability.Logger
	ConnectorTypes                    []connector.ConnectorType
	GenerateTasksMaxObjectsPerRequest int
	ParseWorkerGlobalConcurrency      int
	ParseWorkerSourceConcurrency      int
	DefaultDatasetAlgo                coreclient.DatasetAlgo
}

type DBOpener func(driverName, dsn string) (*sql.DB, error)

type BuildOption func(*buildOptions)

type buildOptions struct {
	dbOpener DBOpener
}

type handlerRepository interface {
	access.SourceStore
	sourceengine.SourceRepository
	schedule.Store
	taskengine.Store
	taskengine.QueryStore
	tree.SourceTreeReadRepository
	server.AgentStore
}

func New(cfg config.Config) *App {
	application, err := NewWithConfig(cfg)
	if err != nil {
		panic(err)
	}
	return application
}

func NewWithConfig(cfg config.Config, options ...BuildOption) (*App, error) {
	bootstrap, err := loadUpdateBootstrap(cfg.UpdateBootstrapTx, cfg.UpdateBootstrapOwner, cfg.UpdateBootstrapStorage)
	if err != nil {
		return nil, err
	}
	var gate *desktopUpdateGate
	if strings.EqualFold(strings.TrimSpace(os.Getenv("LAZYMIND_RUNTIME_MODE")), "local") {
		gate = &desktopUpdateGate{token: cfg.AuthServiceInternalToken}
		if bootstrap != nil {
			if err := gate.BeginUpdateBootstrap(bootstrap.TransactionID, bootstrap.Owner); err != nil {
				return nil, err
			}
		}
	} else if bootstrap != nil {
		return nil, fmt.Errorf("update_bootstrap_invalid")
	}
	built, err := Build(cfg, options...)
	if err != nil {
		return nil, err
	}
	handler := newHandlerWithComponents(built)
	if gate != nil {
		gate.count = built.Repository.CountDesktopUpdateWork
		handler = gate.wrap(handler)
	}
	return &App{server: server.NewHTTPServer(cfg.ListenAddr(), handler), runtime: NewRuntime(built, cfg, gate)}, nil
}

func WithDBOpener(opener DBOpener) BuildOption {
	return func(options *buildOptions) {
		if opener != nil {
			options.dbOpener = opener
		}
	}
}

func Build(cfg config.Config, options ...BuildOption) (Components, error) {
	bootstrap, err := loadUpdateBootstrap(cfg.UpdateBootstrapTx, cfg.UpdateBootstrapOwner, cfg.UpdateBootstrapStorage)
	if err != nil {
		return Components{}, err
	}
	var migrateBeforeReady *updateBootstrapContext
	if bootstrap != nil {
		if !sameBootstrapPath(cfg.DBDSN, bootstrap.Databases["scan"]) || !sameBootstrapPath(os.Getenv("LAZYMIND_STATE_SQLITE_PATH"), bootstrap.Databases["scan-state"]) {
			return Components{}, fmt.Errorf("update_bootstrap_invalid")
		}
		if err := verifyOwnBootstrapStorage(context.Background(), bootstrap); err != nil {
			if os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_FORWARD") != "1" || !strings.EqualFold(cfg.DBDriver, "sqlite") {
				return Components{}, err
			}
			migrateBeforeReady = bootstrap
		}
	}

	if err := cfg.Validate(); err != nil {
		return Components{}, err
	}
	buildOpts := buildOptions{dbOpener: sql.Open}
	for _, option := range options {
		option(&buildOpts)
	}
	return buildSQLComponents(cfg, buildOpts.dbOpener, migrateBeforeReady)
}

func buildSQLComponents(cfg config.Config, opener DBOpener, migrateBeforeReady *updateBootstrapContext) (Components, error) {
	if opener == nil {
		return Components{}, fmt.Errorf("db opener is required for sql repository")
	}
	adapters, err := buildAdapters(cfg)
	if err != nil {
		return Components{}, err
	}
	driver := strings.ToLower(strings.TrimSpace(cfg.DBDriver))
	db, err := openConfiguredDB(cfg, opener)
	if err != nil {
		return Components{}, fmt.Errorf("open sql repository: %w", err)
	}
	repo := store.NewSQLRepositoryWithDriver(driver, db)
	if driver == "sqlite" {
		if cfg.UpdateBootstrapTx == "" || migrateBeforeReady != nil {
			if err := repo.AutoMigrate(); err != nil {
				_ = db.Close()
				return Components{}, fmt.Errorf("migrate sqlite repository: %w", err)
			}
		}
	} else {
		bootstrapResult, err := dbbootstrap.Bootstrap(context.Background(), db, dbbootstrap.Options{
			MigrationFile: cfg.DBMigrationFile,
		})
		if err != nil {
			_ = db.Close()
			return Components{}, err
		}
		if bootstrapResult.ResetLegacy {
			fmt.Fprintf(os.Stdout, "scan-control-plane reset legacy database and applied migration %s\n", dbbootstrap.BaselineVersion)
		} else if bootstrapResult.AppliedMigration {
			fmt.Fprintf(os.Stdout, "scan-control-plane applied migration %s to empty database\n", dbbootstrap.BaselineVersion)
		}
		if err := applyRuntimeSchemaRepairs(db); err != nil {
			_ = db.Close()
			return Components{}, err
		}

		if err := repo.Migrate(context.Background()); err != nil {
			_ = db.Close()
			return Components{}, err
		}
	}
	adapters.Repository = repo
	adapters.JobQueue = taskengine.NewDBJobQueue(repo)
	adapters.Scheduler = buildScheduleEngine(adapters, cfg)
	parseRunner, err := buildParseWorkerRunner(adapters, cfg)
	if err != nil {
		return Components{}, err
	}
	adapters.ParseWorkerRunner = parseRunner
	crawlWorker, err := buildCrawlWorker(adapters, cfg)
	if err != nil {
		return Components{}, err
	}
	adapters.CrawlWorker = crawlWorker
	adapters.CoreResultRunner = buildCoreResultRunner(adapters, cfg)
	adapters.BindingCleanupRunner = worker.NewBindingCleanupRunner(adapters.Repository, adapters.CoreResource, cfg.ParseWorkerGlobalConcurrency)
	adapters.TempCleanupRunner = buildTempCleanupRunner(adapters, cfg)
	if prewarmer, err := buildTargetSearchCachePrewarmer(adapters, cfg); err != nil {
		return Components{}, err
	} else {
		adapters.TargetSearchCachePrewarmer = prewarmer
	}
	if migrateBeforeReady != nil {
		if err := verifyOwnBootstrapStorage(context.Background(), migrateBeforeReady); err != nil {
			_ = db.Close()
			return Components{}, err
		}
	}
	return adapters, nil
}

func openConfiguredDB(cfg config.Config, opener DBOpener) (*sql.DB, error) {
	driver := strings.ToLower(strings.TrimSpace(cfg.DBDriver))
	if driver == "sqlite" {
		if err := os.MkdirAll(filepath.Dir(cfg.DBDSN), 0o755); err != nil {
			return nil, err
		}
		dsn := cfg.DBDSN
		if !strings.HasPrefix(dsn, "file:") {
			dsn = "file:" + filepath.ToSlash(dsn)
		}
		db, err := opener("sqlite", dsn+"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		return db, nil
	}
	return opener("postgres", cfg.DBDSN)
}

func applyRuntimeSchemaRepairs(db *sql.DB) error {
	if db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, statement := range []string{
		"ALTER TABLE IF EXISTS public.source_bindings ADD COLUMN IF NOT EXISTS schedule_policy_json jsonb",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply runtime schema repair: %w", err)
		}
	}
	return nil
}

func buildAdapters(cfg config.Config) (Components, error) {
	coreResource, coreWorker, datasetUsageClient, err := buildCoreClients(cfg)
	if err != nil {
		return Components{}, err
	}
	agent, err := buildAgentClient(cfg)
	if err != nil {
		return Components{}, err
	}
	auth, feishuClient, err := buildFeishuClients(cfg)
	if err != nil {
		return Components{}, err
	}
	adminVerifier, err := newAuthServiceAdminVerifier(cfg.AuthServiceBaseURL, cfg.AuthServiceInternalToken, nil)
	if err != nil {
		return Components{}, fmt.Errorf("configure auth service admin verifier: %w", err)
	}
	targetSearchCacheStore, err := buildTargetSearchCacheStore(cfg)
	if err != nil {
		return Components{}, err
	}
	targetTreeOptions := buildTargetTreeOptions(targetSearchCacheStore)
	temp := buildTempObjectStore(cfg)
	connectorTypes := enabledConnectorTypes()
	return Components{
		CoreResource:                      coreResource,
		CoreClient:                        coreWorker,
		DatasetUsageClient:                datasetUsageClient,
		AgentClient:                       agent,
		AgentToken:                        cfg.AgentToken,
		InternalToken:                     cfg.AuthServiceInternalToken,
		LocalFSDefaultAgentID:             cfg.LocalFSDefaultAgentID,
		LocalFSPublicRoot:                 cfg.LocalFSPublicRoot,
		LocalFSAllowedRoots:               append([]string(nil), cfg.LocalFSAllowedRoots...),
		LocalFSDynamicRoots:               cfg.LocalFSDynamicRoots,
		AuthConnectionClient:              auth,
		AdminVerifier:                     adminVerifier,
		FeishuClient:                      feishuClient,
		TempObjectStore:                   temp,
		TargetSearchCacheStore:            targetSearchCacheStore,
		TargetTreeOptions:                 targetTreeOptions,
		Metrics:                           observability.NewRegistry(),
		Logger:                            observability.DefaultLogger(),
		ConnectorTypes:                    connectorTypes,
		GenerateTasksMaxObjectsPerRequest: cfg.GenerateTasksMaxObjectsPerRequest,
		ParseWorkerGlobalConcurrency:      cfg.ParseWorkerGlobalConcurrency,
		ParseWorkerSourceConcurrency:      cfg.ParseWorkerSourceConcurrency,
		DefaultDatasetAlgo: coreclient.DatasetAlgo{
			AlgoID:      cfg.DefaultDatasetAlgoID,
			DisplayName: cfg.DefaultDatasetAlgoName,
		},
	}, nil
}

func newHandlerWithComponents(built Components) http.Handler {
	if built.Repository == nil {
		panic("app repository is required")
	}
	var repo handlerRepository = built.Repository
	registry, err := connectorRegistryFromTypes(built.ConnectorTypes, built.AgentClient, built.LocalFSDefaultAgentID, built.LocalFSPublicRoot, built.LocalFSAllowedRoots, built.LocalFSDynamicRoots, built.AuthConnectionClient, built.FeishuClient, built.TempObjectStore)
	if err != nil {
		panic(err)
	}
	metrics := built.Metrics
	if metrics == nil {
		metrics = observability.NewRegistry()
	}
	logger := built.Logger
	if logger == nil {
		logger = observability.DefaultLogger()
	}
	jobQueue := built.JobQueue
	if jobQueue == nil {
		panic("app job queue is required")
	}
	taskPlanner := taskengine.NewDBTaskPlanner(repo, taskengine.WithMaxObjectsPerGenerateRequest(built.GenerateTasksMaxObjectsPerRequest))
	scheduler := built.Scheduler
	if scheduler == nil {
		scheduler = schedule.NewCheckpointScheduleEngine(repo, jobQueue, schedule.WithTaskPlanner(pendingTaskPlanner{planner: taskPlanner}))
	}
	coreResource := built.CoreResource
	if coreResource == nil {
		panic("app core resource client is required")
	}
	sourceEngine := sourceengine.NewDefaultEngine(
		repo,
		registry,
		coreResource,
		scheduler,
		sourceengine.WithAuthConnectionStatusClient(authStatusClient(built.AuthConnectionClient)),
		sourceengine.WithDatasetUsageClient(built.DatasetUsageClient),
		sourceengine.WithDefaultDatasetAlgo(built.DefaultDatasetAlgo),
	)
	taskPlanner.SetManualSyncScheduler(sourceEngine)
	taskQuery := taskengine.NewDBParseTaskQuery(repo)
	limits := tree.TreeQueryLimits{DefaultPageSize: 50, MaxPageSize: 100, MaxAllCurrentLevelItems: 1000}
	sourceTree := tree.NewDBSourceTreeQueryEngine(repo, limits, tree.WithSourceTreeConnectorRegistry(registry))
	documents := tree.NewDBSourceDocumentQuery(repo, limits)
	readRefresher := tree.NewDBSourceReadRefresher(built.Repository, registry)
	targetTreeOptions := []tree.TargetTreeOption{
		tree.WithTargetTreeLimits(limits),
		tree.WithFallbackSearch(tree.NewIndexedTargetTreeFallbackSearch(repo, limits)),
	}
	targetTreeOptions = append(targetTreeOptions, built.TargetTreeOptions...)
	targetTree := tree.NewDefaultTargetTreeEngine(registry, targetTreeOptions...)
	adminSvc := adminservice.NewService(built.Repository, taskPlanner, coreResource, metrics, logger)
	return server.NewHandler(
		server.WithConnectorRegistry(registry),
		server.WithSourceEngine(sourceEngine),
		server.WithTargetTreeEngine(targetTree),
		server.WithSourceTreeQueryEngine(sourceTree),
		server.WithSourceDocumentQuery(documents),
		server.WithSourceReadRefresher(readRefresher),
		server.WithTaskPlanner(taskPlanner),
		server.WithParseTaskQuery(taskQuery),
		server.WithAdminService(adminSvc),
		server.WithMetricsRegistry(metrics),
		server.WithAccessChecker(access.NewDefaultChecker(
			repo,
			access.WithAuthConnectionVerifier(newAuthConnectionVerifier(built.AuthConnectionClient)),
			access.WithAdminVerifier(built.AdminVerifier),
		)),
		server.WithAgentStore(repo),
		server.WithScheduleEngine(scheduler),
		server.WithAgentToken(built.AgentToken),
		server.WithInternalToken(built.InternalToken),
	)
}

type feishuAuthStatusClient interface {
	BatchStatus(ctx context.Context, req feishu.ConnectionStatusRequest) (map[string]feishu.ConnectionStatus, error)
}

type authStatusAdapter struct {
	client feishuAuthStatusClient
}

func authStatusClient(client feishu.AuthConnectionClient) sourceengine.AuthConnectionStatusClient {
	statusClient, ok := client.(feishuAuthStatusClient)
	if !ok {
		return nil
	}
	return authStatusAdapter{client: statusClient}
}

func (a authStatusAdapter) BatchStatus(ctx context.Context, req sourceengine.AuthConnectionStatusRequest) (map[string]sourceengine.AuthConnectionStatus, error) {
	statuses, err := a.client.BatchStatus(ctx, feishu.ConnectionStatusRequest{
		ConnectionIDs: req.ConnectionIDs,
		UserID:        req.UserID,
		TenantID:      req.TenantID,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]sourceengine.AuthConnectionStatus, len(statuses))
	for key, value := range statuses {
		out[key] = sourceengine.AuthConnectionStatus{
			ConnectionID: value.ConnectionID,
			Status:       value.Status,
			LastError:    value.LastError,
		}
	}
	return out, nil
}

type pendingTaskPlanner struct {
	planner *taskengine.DBTaskPlanner
}

func (p pendingTaskPlanner) GeneratePendingTasks(ctx context.Context, sourceID, bindingID, runID string) error {
	return p.planner.GeneratePendingTasksForRun(ctx, sourceID, bindingID, runID)
}

func connectorRegistryFromTypes(types []connector.ConnectorType, agent localfs.AgentClient, localFSDefaultAgentID, localFSPublicRoot string, localFSAllowedRoots []string, localFSDynamicRoots bool, auth feishu.AuthConnectionClient, feishuClient feishu.FeishuClient, temp worker.TempObjectStore) (*connector.DefaultConnectorRegistry, error) {
	registry, err := connector.NewDefaultConnectorRegistry()
	if err != nil {
		return nil, err
	}
	for _, connectorType := range types {
		connector, err := connectorForType(connectorType, agent, localFSDefaultAgentID, localFSPublicRoot, localFSAllowedRoots, localFSDynamicRoots, auth, feishuClient, temp)
		if err != nil {
			return nil, err
		}
		if err := registry.Register(connector); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

func connectorForType(connectorType connector.ConnectorType, agent localfs.AgentClient, localFSDefaultAgentID, localFSPublicRoot string, localFSAllowedRoots []string, localFSDynamicRoots bool, auth feishu.AuthConnectionClient, feishuClient feishu.FeishuClient, temp worker.TempObjectStore) (connector.SourceConnector, error) {
	switch connectorType {
	case localfs.ConnectorType:
		options := []localfs.Option{
			localfs.WithDefaultAgentID(localFSDefaultAgentID),
			localfs.WithTempObjectStore(temp),
		}
		if localFSPublicRoot != "" {
			options = append(options, localfs.WithPublicRoot(localFSPublicRoot))
		}
		if len(localFSAllowedRoots) > 0 {
			options = append(options, localfs.WithAllowedPrefixes(localFSAllowedRoots...))
		}
		if localFSDynamicRoots {
			options = append(options, localfs.WithDynamicRoots(true))
		}
		return localfs.NewLocalFSConnector(agent, options...), nil
	case feishu.ConnectorType:
		conn := feishu.NewFeishuConnector(auth, feishuClient)
		conn.UseTempObjectStore(temp)
		return conn, nil
	case notion.ConnectorType:
		conn := notion.NewNotionConnector(auth, nil)
		conn.UseTempObjectStore(temp)
		return conn, nil
	default:
		return nil, fmt.Errorf("unsupported connector type %q", connectorType)
	}
}

func enabledConnectorTypes() []connector.ConnectorType {
	return []connector.ConnectorType{localfs.ConnectorType, feishu.ConnectorType, notion.ConnectorType}
}

func buildCoreClients(cfg config.Config) (coreclient.ResourceClient, coreclient.Client, coreclient.DatasetUsageClient, error) {
	client, err := coreclient.NewHTTPCoreClient(cfg.CoreBaseURL, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("configure core client: %w", err)
	}
	client.SetInternalToken(cfg.AuthServiceInternalToken)
	return client, client, client, nil
}

func buildAgentClient(cfg config.Config) (localfs.AgentClient, error) {
	client, err := localfs.NewHTTPAgentClient(cfg.AgentBaseURL, nil)
	if err != nil {
		return nil, fmt.Errorf("configure agent client: %w", err)
	}
	return client, nil
}

func buildFeishuClients(cfg config.Config) (feishu.AuthConnectionClient, feishu.FeishuClient, error) {
	auth, err := feishu.NewHTTPAuthConnectionClient(cfg.AuthServiceBaseURL, cfg.AuthServiceInternalToken, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("configure auth service client: %w", err)
	}
	if err := auth.UseCoreTokenBridge(cfg.CoreBaseURL); err != nil {
		return nil, nil, fmt.Errorf("configure Core Provider Token Bridge: %w", err)
	}
	api, err := feishu.NewDefaultFeishuAPIClient(cfg.FeishuBaseURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("configure feishu client: %w", err)
	}
	cli, err := feishu.NewFeishuCLIClient(cfg.CoreBaseURL, cfg.AuthServiceInternalToken, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("configure Feishu CLI client: %w", err)
	}
	routed, err := feishu.NewRoutingFeishuClient(api, cli)
	if err != nil {
		return nil, nil, fmt.Errorf("configure Feishu client routing: %w", err)
	}
	return auth, routed, nil
}

func buildTargetSearchCacheStore(cfg config.Config) (tree.TargetSearchCacheStore, error) {
	switch scanstate.StateBackendFromEnv() {
	case scanstate.StateBackendSQLite:
		if strings.TrimSpace(cfg.RedisURL) != "" {
			return nil, fmt.Errorf("redis url must not be configured when LAZYMIND_STATE_BACKEND=sqlite")
		}
		sqliteStore, err := scanstate.NewSQLiteStore(os.Getenv("LAZYMIND_STATE_SQLITE_PATH"))
		if err != nil {
			return nil, fmt.Errorf("configure target search cache state sqlite: %w", err)
		}
		return tree.NewStateTargetSearchCacheStore(sqliteStore), nil
	case scanstate.StateBackendRedis:
		redisURL := strings.TrimSpace(cfg.RedisURL)
		if redisURL == "" {
			return nil, nil
		}
		redisStore, err := scanstate.NewRedisStoreFromURL(redisURL)
		if err != nil {
			return nil, fmt.Errorf("configure target search cache state redis: %w", err)
		}
		return tree.NewStateTargetSearchCacheStore(redisStore), nil
	default:
		return nil, fmt.Errorf("unsupported target search cache state backend %q", scanstate.StateBackendFromEnv())
	}
}

func buildTargetTreeOptions(store tree.TargetSearchCacheStore) []tree.TargetTreeOption {
	if store == nil {
		return nil
	}
	return []tree.TargetTreeOption{tree.WithTargetSearchCacheStore(store)}
}

func buildTempObjectStore(cfg config.Config) worker.TempObjectStore {
	return worker.NewFileTempObjectStore(cfg.TempDir)
}

type targetCacheConnectionLister interface {
	ListTargetCacheConnections(ctx context.Context, req feishu.ConnectionListRequest) ([]feishu.ConnectionStatus, error)
}

type targetTreeCachePrewarmer struct {
	auth           targetCacheConnectionLister
	engine         *tree.DefaultTargetTreeEngine
	stagger        time.Duration
	prewarmLocalFS bool
}

func buildTargetSearchCachePrewarmer(built Components, cfg config.Config) (*targetTreeCachePrewarmer, error) {
	if !cfg.TargetSearchCachePrewarmEnabled {
		fmt.Fprintln(os.Stdout, "target search cache prewarmer disabled")
		return nil, nil
	}
	if built.TargetSearchCacheStore == nil {
		return nil, nil
	}
	auth, ok := built.AuthConnectionClient.(targetCacheConnectionLister)
	prewarmFeishu := hasConnectorType(built.ConnectorTypes, feishu.ConnectorType) && ok
	prewarmLocalFS := localFSBackgroundPrewarmEnabled(built.ConnectorTypes, built.LocalFSDynamicRoots)
	if !prewarmFeishu && !prewarmLocalFS {
		return nil, nil
	}
	registry, err := connectorRegistryFromTypes(built.ConnectorTypes, built.AgentClient, built.LocalFSDefaultAgentID, built.LocalFSPublicRoot, built.LocalFSAllowedRoots, built.LocalFSDynamicRoots, built.AuthConnectionClient, built.FeishuClient, built.TempObjectStore)
	if err != nil {
		return nil, err
	}
	options := []tree.TargetTreeOption{tree.WithTargetTreeLimits(tree.TreeQueryLimits{DefaultPageSize: 50, MaxPageSize: 100, MaxAllCurrentLevelItems: 1000})}
	if built.TargetSearchCacheStore != nil {
		options = append(options, tree.WithTargetSearchCacheStore(built.TargetSearchCacheStore))
	}
	options = append(options, built.TargetTreeOptions...)
	fmt.Fprintf(os.Stdout, "target search cache prewarmer enabled state_store=%t interval=%s stagger=%s\n", built.TargetSearchCacheStore != nil, cfg.TargetSearchCachePrewarmInterval, cfg.TargetSearchCachePrewarmStagger)
	return &targetTreeCachePrewarmer{
		auth:           auth,
		engine:         tree.NewDefaultTargetTreeEngine(registry, options...),
		stagger:        cfg.TargetSearchCachePrewarmStagger,
		prewarmLocalFS: prewarmLocalFS,
	}, nil
}

func localFSBackgroundPrewarmEnabled(types []connector.ConnectorType, dynamicRoots bool) bool {
	return hasConnectorType(types, localfs.ConnectorType) && !dynamicRoots
}

func (p *targetTreeCachePrewarmer) RunOnce(ctx context.Context) error {
	if p == nil || p.auth == nil || p.engine == nil {
		if p != nil && p.prewarmLocalFS && p.engine != nil {
			return p.prewarmLocalFSRoots(ctx)
		}
		return nil
	}
	roundStartedAt := time.Now()
	if p.prewarmLocalFS {
		if err := p.prewarmLocalFSRoots(ctx); err != nil {
			fmt.Fprintf(os.Stdout, "target search cache local_fs prewarm status=error error=%v\n", err)
		}
	}
	connections, err := p.auth.ListTargetCacheConnections(ctx, feishu.ConnectionListRequest{
		Provider: string(feishu.ConnectorType),
		Limit:    100,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "target search cache prewarm candidates=%d\n", len(connections))
	started := 0
	for _, item := range connections {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.TrimSpace(item.ConnectionID) == "" || strings.ToUpper(strings.TrimSpace(item.Status)) != "ACTIVE" {
			continue
		}
		if started > 0 && p.stagger > 0 {
			if err := sleepTargetCachePrewarm(ctx, p.stagger); err != nil {
				return err
			}
		}
		options := map[string]any{}
		if userID := strings.TrimSpace(item.OwnerUserID); userID != "" {
			options["user_id"] = userID
		}
		if tenantID := strings.TrimSpace(item.TenantID); tenantID != "" {
			options["tenant_id"] = tenantID
		}
		if tenantKey := strings.TrimSpace(item.ProviderTenantKey); tenantKey != "" {
			options["tenant_key"] = tenantKey
		}
		startedAt := time.Now()
		fmt.Fprintf(os.Stdout, "target search cache prewarm start connection=%s owner_user_id=%s tenant_id=%s tenant_key=%s index=%d\n", item.ConnectionID, item.OwnerUserID, item.TenantID, item.ProviderTenantKey, started+1)
		if err := p.engine.Prewarm(ctx, tree.TargetTreeSearchRequest{
			ConnectorType:    feishu.ConnectorType,
			AuthConnectionID: item.ConnectionID,
			ProviderOptions:  options,
		}); err != nil {
			fmt.Fprintf(os.Stdout, "target search cache prewarm finish connection=%s status=error elapsed=%s error=%v\n", item.ConnectionID, time.Since(startedAt).Truncate(time.Millisecond), err)
		} else {
			fmt.Fprintf(os.Stdout, "target search cache prewarm finish connection=%s status=ok elapsed=%s\n", item.ConnectionID, time.Since(startedAt).Truncate(time.Millisecond))
		}
		started++
	}
	fmt.Fprintf(os.Stdout, "target search cache prewarm round finish candidates=%d started=%d elapsed=%s\n", len(connections), started, time.Since(roundStartedAt).Truncate(time.Millisecond))
	return nil
}

func (p *targetTreeCachePrewarmer) prewarmLocalFSRoots(ctx context.Context) error {
	startedAt := time.Now()
	fmt.Fprintf(os.Stdout, "target search cache local_fs prewarm start\n")
	if err := p.engine.PrewarmLocalFSRootCaches(ctx, tree.TargetTreeSearchRequest{
		ConnectorType: localfs.ConnectorType,
		TargetType:    localfs.TargetTypeLocalPath,
		IncludeFiles:  true,
	}); err != nil {
		fmt.Fprintf(os.Stdout, "target search cache local_fs prewarm finish status=error elapsed=%s error=%v\n", time.Since(startedAt).Truncate(time.Millisecond), err)
		return err
	}
	fmt.Fprintf(os.Stdout, "target search cache local_fs prewarm finish status=ok elapsed=%s\n", time.Since(startedAt).Truncate(time.Millisecond))
	return nil
}

func sleepTargetCachePrewarm(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func hasConnectorType(types []connector.ConnectorType, target connector.ConnectorType) bool {
	for _, connectorType := range types {
		if connectorType == target {
			return true
		}
	}
	return false
}

func buildParseWorkerRunner(built Components, cfg config.Config) (*worker.Runner, error) {
	registry, err := connectorRegistryFromTypes(built.ConnectorTypes, built.AgentClient, built.LocalFSDefaultAgentID, built.LocalFSPublicRoot, built.LocalFSAllowedRoots, built.LocalFSDynamicRoots, built.AuthConnectionClient, built.FeishuClient, built.TempObjectStore)
	if err != nil {
		return nil, err
	}
	reducer := stateengine.NewDBStateReducer(built.Repository)
	parseWorker := worker.NewDefaultParseWorker(
		built.Repository,
		registry,
		built.CoreClient,
		reducer,
		built.TempObjectStore,
		worker.WithLeaseTTL(cfg.WorkerLeaseTTL),
		worker.WithMaxBackoff(cfg.WorkerMaxBackoff),
		worker.WithDeadLetterAfter(cfg.ParseDeadLetterAfter),
	)
	return worker.NewRunner(
		parseWorker,
		worker.WithGlobalConcurrency(cfg.ParseWorkerGlobalConcurrency),
		worker.WithSourceConcurrency(cfg.ParseWorkerSourceConcurrency),
	), nil
}

func buildCrawlWorker(built Components, cfg config.Config) (*crawl.RunOnceWorker, error) {
	registry, err := connectorRegistryFromTypes(built.ConnectorTypes, built.AgentClient, built.LocalFSDefaultAgentID, built.LocalFSPublicRoot, built.LocalFSAllowedRoots, built.LocalFSDynamicRoots, built.AuthConnectionClient, built.FeishuClient, built.TempObjectStore)
	if err != nil {
		return nil, err
	}
	reducer := stateengine.NewDBStateReducer(built.Repository)
	crawler := crawl.NewDefaultCrawlEngine(
		built.Repository,
		registry,
		built.Repository,
		reducer,
		crawl.WithListRequestInterval(cfg.CrawlListRequestInterval),
	)
	scheduler := built.Scheduler
	if scheduler == nil {
		scheduler = buildScheduleEngine(built, cfg)
	}
	return crawl.NewRunOnceWorker(built.Repository, crawler, scheduler, crawl.WithRunLeaseTTL(cfg.WorkerLeaseTTL)), nil
}

func buildScheduleEngine(built Components, cfg config.Config) *schedule.CheckpointScheduleEngine {
	return schedule.NewCheckpointScheduleEngine(built.Repository, built.JobQueue, schedule.WithTaskPlanner(pendingTaskPlanner{
		planner: taskengine.NewDBTaskPlanner(built.Repository, taskengine.WithMaxObjectsPerGenerateRequest(cfg.GenerateTasksMaxObjectsPerRequest)),
	}))
}

func buildCoreResultRunner(built Components, cfg config.Config) *worker.ReconcilerRunner {
	reducer := stateengine.NewDBStateReducer(built.Repository)
	reconciler := worker.NewCoreResultReconciler(
		built.Repository,
		built.CoreClient,
		reducer,
		worker.WithReconcilerPollInterval(cfg.CoreResultPollInterval),
		worker.WithReconcilerLeaseTTL(cfg.WorkerLeaseTTL),
	)
	return worker.NewReconcilerRunner(reconciler, cfg.ParseWorkerGlobalConcurrency)
}

func buildTempCleanupRunner(built Components, cfg config.Config) *worker.TempCleanupRunner {
	cleaner, ok := built.TempObjectStore.(worker.TempObjectCleaner)
	if !ok {
		return nil
	}
	return worker.NewTempCleanupRunner(cleaner, cfg.TempTTL)
}

func (a *App) Run(ctx context.Context) error {
	runtimeCtx, stopRuntime := context.WithCancel(ctx)
	runtimeDone := a.runtime.Start(runtimeCtx)
	defer func() {
		stopRuntime()
		<-runtimeDone
	}()
	serverErr := make(chan error, 1)
	go func() {
		if err := a.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	var stopErr error
	select {
	case <-ctx.Done():
		stopErr = ctx.Err()
	case err := <-serverErr:
		stopErr = err
	}
	stopRuntime()
	if err := a.server.Shutdown(context.Background()); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.Join(stopErr, err)
	}
	return stopErr
}

type Runtime struct {
	updateGate           *desktopUpdateGate
	workerID             string
	scheduler            dueSyncRunEnqueuer
	watcherRecovery      agentWatcherRecoverer
	commandMaintenance   agentCommandMaintainer
	parseRunner          *worker.Runner
	crawlWorker          *crawl.RunOnceWorker
	reconcilerRunner     *worker.ReconcilerRunner
	bindingCleanupRunner *worker.BindingCleanupRunner
	tempCleanupRunner    *worker.TempCleanupRunner
	targetCachePrewarmer *targetTreeCachePrewarmer
	workerPollInterval   time.Duration
	tempCleanupInterval  time.Duration
	targetCacheInterval  time.Duration
	compensationInterval time.Duration
}

type dueSyncRunEnqueuer interface {
	EnqueueDueSyncRuns(ctx context.Context, limit int) ([]schedule.SyncRunIntent, error)
}

type agentCommandMaintainer interface {
	MaintainAgentCommands(ctx context.Context, now time.Time, limit int) (int64, error)
}

type agentWatcherRecoverer interface {
	RecoverLocalWatchers(ctx context.Context, now time.Time) (int, error)
}

const (
	runtimeDueSyncRunLimit          = 50
	agentCommandMaintenanceInterval = time.Minute
	agentCommandMaintenanceBatch    = 5000
)

func NewRuntime(built Components, cfg config.Config, gates ...*desktopUpdateGate) *Runtime {
	var gate *desktopUpdateGate
	if len(gates) > 0 {
		gate = gates[0]
	}
	return &Runtime{
		updateGate:           gate,
		workerID:             defaultWorkerID(),
		scheduler:            built.Scheduler,
		watcherRecovery:      built.Repository,
		commandMaintenance:   built.Repository,
		parseRunner:          built.ParseWorkerRunner,
		crawlWorker:          built.CrawlWorker,
		reconcilerRunner:     built.CoreResultRunner,
		bindingCleanupRunner: built.BindingCleanupRunner,
		tempCleanupRunner:    built.TempCleanupRunner,
		targetCachePrewarmer: built.TargetSearchCachePrewarmer,
		workerPollInterval:   cfg.WorkerPollInterval,
		tempCleanupInterval:  cfg.TempTTL,
		targetCacheInterval:  cfg.TargetSearchCachePrewarmInterval,
		compensationInterval: cfg.CompensationPollInterval,
	}
}

func (r *Runtime) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if r == nil || ctx.Err() != nil {
		close(done)
		return done
	}
	var wg sync.WaitGroup
	if r.watcherRecovery != nil {
		r.startWatcherRecovery(ctx, &wg)
	}
	r.startLoop(ctx, &wg, r.workerPollInterval, func(ctx context.Context) {
		if r.scheduler != nil {
			_, _ = r.scheduler.EnqueueDueSyncRuns(ctx, runtimeDueSyncRunLimit)
		}
		if r.crawlWorker != nil {
			_, _, _ = r.crawlWorker.RunOnce(ctx, r.workerID+"-crawl")
		}
		if r.parseRunner != nil {
			_ = r.parseRunner.RunPending(ctx, r.workerID+"-parse")
		}
		if r.reconcilerRunner != nil {
			_ = r.reconcilerRunner.RunPending(ctx, r.workerID+"-reconcile")
		}
		if r.bindingCleanupRunner != nil {
			_ = r.bindingCleanupRunner.RunOnce(ctx)
		}
	})
	if r.tempCleanupRunner != nil {
		r.startLoop(ctx, &wg, r.tempCleanupInterval, func(ctx context.Context) {
			_ = r.tempCleanupRunner.RunOnce(ctx)
		})
	}
	if r.commandMaintenance != nil {
		r.startLoop(ctx, &wg, agentCommandMaintenanceInterval, func(ctx context.Context) {
			_, _ = r.commandMaintenance.MaintainAgentCommands(ctx, time.Now().UTC(), agentCommandMaintenanceBatch)
		})
	}
	if r.targetCachePrewarmer != nil {
		r.startLoop(ctx, &wg, r.targetCacheInterval, func(ctx context.Context) {
			startedAt := time.Now()
			if err := r.targetCachePrewarmer.RunOnce(ctx); err != nil {
				fmt.Fprintf(os.Stdout, "target search cache prewarm loop finish status=error elapsed=%s next_interval=%s error=%v\n", time.Since(startedAt).Truncate(time.Millisecond), r.targetCacheInterval, err)
				return
			}
			fmt.Fprintf(os.Stdout, "target search cache prewarm loop finish status=ok elapsed=%s next_interval=%s\n", time.Since(startedAt).Truncate(time.Millisecond), r.targetCacheInterval)
		})
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return done
}

func (r *Runtime) startWatcherRecovery(ctx context.Context, wg *sync.WaitGroup) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			if ctx.Err() != nil {
				return
			}
			if r.updateGate.enter() {
				_, err := r.watcherRecovery.RecoverLocalWatchers(ctx, time.Now().UTC())
				r.updateGate.leave()
				if err == nil {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
	}()
}

func (r *Runtime) startLoop(ctx context.Context, wg *sync.WaitGroup, interval time.Duration, fn func(context.Context)) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if ctx.Err() != nil {
				return
			}
			if r.updateGate.enter() {
				fn(ctx)
				r.updateGate.leave()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func defaultWorkerID() string {
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		return "scan-control-plane"
	}
	return "scan-control-plane-" + hostname
}

func sameBootstrapPath(a, b string) bool {
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return false
	}
	aa, ea := filepath.EvalSymlinks(a)
	bb, eb := filepath.EvalSymlinks(b)
	return ea == nil && eb == nil && filepath.Clean(aa) == filepath.Clean(bb)
}
