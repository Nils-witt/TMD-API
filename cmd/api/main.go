// Command api runs TMD-API, the API of Universam.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // REPORT_TIME_ZONE loads without the host's time zone data.

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"nilswitt.dev/tmd-kit/buildinfo"
	"nilswitt.dev/tmd-kit/configlog"
	"nilswitt.dev/tmd-kit/health"
	"nilswitt.dev/tmd-kit/logging"
	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/replica"

	"nilswitt.dev/tmd-api/internal/config"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
	"nilswitt.dev/tmd-api/internal/infrastructure/ldap"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/infrastructure/rediscluster"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == health.CommandName {
		os.Exit(health.Command(os.Stderr, "HTTP_ADDR", ":8080"))
	}

	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

// run starts the server and blocks until it has shut down. Startup order:
// configuration, OIDC discovery, database (migrated and verified), Redis,
// background jobs, services, router, listener. Shutdown runs in reverse:
// drain, HTTP shutdown, background jobs, Redis, database.
func run() error {
	cfg, err := config.Load(".env")
	if err != nil {
		return err
	}

	log, info := startLogging(cfg)

	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	verifier, err := discoverOIDC(ctx, cfg)
	if err != nil {
		return err
	}

	pool, store, err := openDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()

	// A cache runs alone and needs no Redis.
	var redisClient *redis.Client

	build := buildCache

	if cfg.Instance.Role != config.RoleCache {
		build = buildApp

		if redisClient, err = rediscluster.Open(ctx, cfg.Cluster.RedisURL); err != nil {
			return err
		}

		defer func() { _ = redisClient.Close() }()
	}

	blobs, err := blobfs.New(cfg.Blobs.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = blobs.Close() }()

	// The background jobs outlive the signal: they run until the HTTP server
	// has shut down, then are stopped and awaited before Redis and the pool
	// close (deferred above, so they run after this).
	bgCtx, stopBackground := context.WithCancel(context.WithoutCancel(ctx))

	var background sync.WaitGroup

	defer func() {
		stopBackground()
		background.Wait()
	}()

	start := func(job func(context.Context)) { background.Go(func() { job(bgCtx) }) }

	app, err := build(infra{
		cfg: cfg, log: log, build: info, verifier: verifier,
		pool: pool, replica: store, redis: redisClient, blobs: blobs, start: start,
	})
	if err != nil {
		return err
	}

	return serve(ctx, cfg, log, app)
}

// configUnset describes in the startup log what an unset variable without a
// default stands for.
var configUnset = map[string]string{
	"METRICS_ADDR":             "metrics off",
	"OIDC_AUDIENCE":            "OIDC_CLIENT_ID",
	"INSTANCE_ID":              "host name and a random suffix",
	"GOTENBERG_URL":            "printing and reports off",
	"AMQP_URL":                 "back-channel logouts not shared",
	"SERVICE_DISCOVERY_SECRET": "service discovery off",
}

// startLogging sets up the JSON logger as the default one and logs the start
// of this build and its configuration.
func startLogging(cfg config.Config) (*slog.Logger, buildinfo.Info) {
	log := logging.New(os.Stdout, cfg.Log)
	slog.SetDefault(log)

	build := buildinfo.Get()
	log.Info("starting", "version", build.Version, "commit", build.Commit, "build_time", build.BuildTime,
		"instance", cfg.Cluster.InstanceID)
	configlog.Log[config.Config](log, configUnset)

	return log, build
}

// discoverOIDC reads the discovery documents of the provider and of the
// trusted and read-only issuers, within OIDC_DISCOVERY_TIMEOUT.
func discoverOIDC(ctx context.Context, cfg config.Config) (*oidcauth.Verifier, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.OIDC.DiscoveryTimeout)
	defer cancel()

	v, err := oidcauth.New(ctx, cfg.OIDC.Options())
	if err != nil {
		return nil, fmt.Errorf("oidc: %w", err)
	}

	return v, nil
}

// app is what serve needs from the wired application.
type app struct {
	router *gin.Engine
	ready  *health.Readiness
	// endStreams ends the event streams, after draining, so their clients
	// reconnect to another instance.
	endStreams context.CancelFunc
}

// openDatabase connects to PostgreSQL, applies the migrations, prepares the
// change log of an instance with a role (the store is nil without one) and
// verifies the schema.
func openDatabase(ctx context.Context, cfg config.Config) (*pgxpool.Pool, *replica.Store, error) {
	pool, err := postgres.Open(ctx, cfg.Database.URL)
	if err != nil {
		return nil, nil, err
	}

	store, err := prepareDatabase(ctx, pool, cfg.Instance.Role)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}

	return pool, store, nil
}

func prepareDatabase(ctx context.Context, pool *pgxpool.Pool, role config.Role) (*replica.Store, error) {
	if err := postgres.Migrate(ctx, pool); err != nil {
		return nil, err
	}

	var (
		store *replica.Store
		err   error
	)

	switch role {
	case config.RoleCloud:
		store, err = postgres.SetupReplica(ctx, pool, replica.RoleSource)
	case config.RoleCache:
		store, err = postgres.SetupReplica(ctx, pool, replica.RoleCache)
	case config.RoleNone:
		err = postgres.DisableReplica(ctx, pool)
	}

	if err != nil {
		return nil, err
	}

	return store, postgres.Verify(ctx, pool)
}

// repositories are the PostgreSQL repositories, each created once.
type repositories struct {
	users            *postgres.UserRepository
	groups           *postgres.GroupRepository
	grants           *postgres.GroupPermissionRepository
	audit            *postgres.AuditLogRepository
	catalogs         *postgres.CatalogRepository
	missionTypes     *postgres.MissionTypeRepository
	medical          *postgres.MedicalCategoryRepository
	sketches         *postgres.SketchRepository
	textBlocks       *postgres.TextBlockRepository
	missions         *postgres.MissionRepository
	logbook          *postgres.LogbookRepository
	tasks            *postgres.TaskRepository
	missionUnits     *postgres.MissionUnitRepository
	unitScopes       *postgres.UnitScopeRepository
	templates        *postgres.ExportTemplateRepository
	reports          *postgres.ReportRepository
	workflows        *postgres.WorkflowRepository
	backupInstances  *postgres.BackupInstanceRepository
	instances        *postgres.InstanceRepository
	mapStyles        *postgres.MapStyleRepository
	wmtsLayers       *postgres.WMTSLayerRepository
	mapSettings      *postgres.MapSettingsRepository
	scopeMapSettings *postgres.ScopeMapSettingsRepository
	serviceURLs      *postgres.ServiceURLsRepository
	messages         *postgres.MessageRepository
	messageTags      *postgres.MessageTagRepository
	messageSettings  *postgres.MessageSettingsRepository
	missionSettings  *postgres.MissionSettingsRepository
	layouts          *postgres.LayoutRepository
	patients         *postgres.PatientRepository
	transports       *postgres.TransportRepository
	uhs              *postgres.UHSRepository
	userFunctions    *postgres.UserFunctionRepository
	userGrants       *postgres.UserPermissionRepository
	sessions         *postgres.SessionRepository
	unitTypes        *postgres.UnitTypeRepository
	aaoRules         *postgres.AaoRuleRepository
	aaoSubs          *postgres.AaoSubstitutionRepository
	aaoSettings      *postgres.AaoSettingsRepository
}

func newRepositories(pool *pgxpool.Pool) repositories {
	return repositories{
		users:            postgres.NewUserRepository(pool),
		groups:           postgres.NewGroupRepository(pool),
		grants:           postgres.NewGroupPermissionRepository(pool),
		audit:            postgres.NewAuditLogRepository(pool),
		catalogs:         postgres.NewCatalogRepository(pool),
		missionTypes:     postgres.NewMissionTypeRepository(pool),
		medical:          postgres.NewMedicalCategoryRepository(pool),
		sketches:         postgres.NewSketchRepository(pool),
		textBlocks:       postgres.NewTextBlockRepository(pool),
		missions:         postgres.NewMissionRepository(pool),
		logbook:          postgres.NewLogbookRepository(pool),
		tasks:            postgres.NewTaskRepository(pool),
		missionUnits:     postgres.NewMissionUnitRepository(pool),
		unitScopes:       postgres.NewUnitScopeRepository(pool),
		templates:        postgres.NewExportTemplateRepository(pool),
		reports:          postgres.NewReportRepository(pool),
		workflows:        postgres.NewWorkflowRepository(pool),
		backupInstances:  postgres.NewBackupInstanceRepository(pool),
		instances:        postgres.NewInstanceRepository(pool),
		mapStyles:        postgres.NewMapStyleRepository(pool),
		wmtsLayers:       postgres.NewWMTSLayerRepository(pool),
		mapSettings:      postgres.NewMapSettingsRepository(pool),
		scopeMapSettings: postgres.NewScopeMapSettingsRepository(pool),
		serviceURLs:      postgres.NewServiceURLsRepository(pool),
		messages:         postgres.NewMessageRepository(pool),
		messageTags:      postgres.NewMessageTagRepository(pool),
		messageSettings:  postgres.NewMessageSettingsRepository(pool),
		missionSettings:  postgres.NewMissionSettingsRepository(pool),
		layouts:          postgres.NewLayoutRepository(pool),
		patients:         postgres.NewPatientRepository(pool),
		transports:       postgres.NewTransportRepository(pool),
		uhs:              postgres.NewUHSRepository(pool),
		userFunctions:    postgres.NewUserFunctionRepository(pool),
		userGrants:       postgres.NewUserPermissionRepository(pool),
		sessions:         postgres.NewSessionRepository(pool),
		unitTypes:        postgres.NewUnitTypeRepository(pool),
		aaoRules:         postgres.NewAaoRuleRepository(pool),
		aaoSubs:          postgres.NewAaoSubstitutionRepository(pool),
		aaoSettings:      postgres.NewAaoSettingsRepository(pool),
	}
}

// newDirectory creates the LDAP user directory.
func newDirectory(cfg config.Config, log *slog.Logger) (*ldap.Directory, error) {
	if cfg.LDAP.TLSInsecureSkipVerify {
		log.Warn("LDAP TLS certificate verification is disabled (LDAP_TLS_INSECURE_SKIP_VERIFY=true)")
	}

	return ldap.New(ldap.Options{
		URL:                cfg.LDAP.URL,
		StartTLS:           cfg.LDAP.StartTLS,
		InsecureSkipVerify: cfg.LDAP.TLSInsecureSkipVerify,
		CACertFile:         cfg.LDAP.CACertFile,
		BindDN:             cfg.LDAP.BindDN,
		BindPassword:       cfg.LDAP.BindPassword,
		BaseDN:             cfg.LDAP.BaseDN,
		UserFilter:         cfg.LDAP.UserFilter,
		IDAttr:             cfg.LDAP.IDAttr,
		UsernameAttr:       cfg.LDAP.UsernameAttr,
	})
}

// logStartupNotes logs how authorization and CORS are configured.
func logStartupNotes(cfg config.Config, log *slog.Logger) {
	if cfg.Authz.AdminGroup == "" {
		log.Warn("ADMIN_GROUP is not set: /api/v1/audit-log, group permissions, catalog, map style, export template and workflow changes deny all requests")
	} else {
		log.Info("access management (user functions, granting permissions) requires admin group", "admin_group", cfg.Authz.AdminGroup)
	}

	if len(cfg.CORS.AllowedOrigins) > 0 {
		log.Info("CORS enabled", "allowed_origins", cfg.CORS.AllowedOrigins)
	} else {
		log.Info("CORS disabled: CORS_ALLOWED_ORIGINS is not set, cross-origin requests are not allowed")
	}
}

// serve runs the HTTP server until ctx is done, then drains and shuts it
// down gracefully.
func serve(ctx context.Context, cfg config.Config, log *slog.Logger, a app) error {
	defer a.endStreams()
	// No server-wide ReadTimeout/WriteTimeout: the router sets the deadlines
	// per route (HTTP_*_TIMEOUT), so uploads and PDF exports may take longer
	// than JSON requests.
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           a.router,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)

	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr, "issuer", cfg.OIDC.Issuer)

		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}

		return nil
	case <-ctx.Done():
	}

	// Answer not ready while still serving, so load balancers move the
	// traffic to the other instances before the listener closes.
	log.Info("draining", "delay", cfg.Cluster.DrainDelay)
	a.ready.Drain()
	time.Sleep(cfg.Cluster.DrainDelay)

	log.Info("shutting down")
	a.endStreams()

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.HTTP.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}

	return nil
}

// hostname returns the host name, empty if unknown.
func hostname() string {
	h, _ := os.Hostname()
	return h
}

// leaseRenewDivisor sets how often a lease is renewed: several times per TTL,
// so one missed renewal does not lose the lease.
const leaseRenewDivisor = 3

// leaseRenewInterval is how often a lease with the given TTL is renewed.
func leaseRenewInterval(ttl time.Duration) time.Duration {
	return ttl / leaseRenewDivisor
}
