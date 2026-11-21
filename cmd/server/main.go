// Command server runs the Universal Go API.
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
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/buildinfo"
	"github.com/nils-witt/universal-go-api/internal/config"
	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/addressdir"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/backupstatus"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/blobfs"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/gotenberg"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/imapmail"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/ldap"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/mailparse"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/pongo2tpl"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/rediscluster"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/secretbox"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/tileserver"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/unitserver"
	"github.com/nils-witt/universal-go-api/internal/logctx"
	"github.com/nils-witt/universal-go-api/internal/observability"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func main() {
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

	log := slog.New(logctx.NewHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})))
	slog.SetDefault(log)
	build := buildinfo.Get()
	log.Info("starting", "version", build.Version, "commit", build.Commit, "build_time", build.BuildTime,
		"instance", cfg.Cluster.InstanceID)
	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	discoveryCtx, cancel := context.WithTimeout(ctx, cfg.OIDC.DiscoveryTimeout)
	verifier, err := oidc.NewVerifier(discoveryCtx, oidc.Options{
		Issuer:      cfg.OIDC.Issuer,
		Audience:    cfg.OIDC.Audience,
		GroupsClaim: cfg.OIDC.GroupsClaim,
	})
	cancel()
	if err != nil {
		return err
	}

	pool, err := openDatabase(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer pool.Close()

	redisClient, err := rediscluster.Open(ctx, cfg.Cluster.RedisURL)
	if err != nil {
		return err
	}
	defer func() { _ = redisClient.Close() }()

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

	app, err := buildApp(cfg, log, build, verifier, pool, redisClient, blobs, start)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, log, app)
}

// app is what serve needs from the wired application.
type app struct {
	router *gin.Engine
	ready  *handler.Readiness
	// endStreams ends the event streams, after draining, so their clients
	// reconnect to another instance.
	endStreams context.CancelFunc
}

// openDatabase connects to PostgreSQL, applies the migrations and verifies
// the schema.
func openDatabase(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := postgres.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := postgres.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	if err := postgres.Verify(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// repositories are the PostgreSQL repositories, each created once.
type repositories struct {
	users           *postgres.UserRepository
	groups          *postgres.GroupRepository
	grants          *postgres.GroupPermissionRepository
	audit           *postgres.AuditLogRepository
	catalogs        *postgres.CatalogRepository
	missionTypes    *postgres.MissionTypeRepository
	medical         *postgres.MedicalCategoryRepository
	missions        *postgres.MissionRepository
	logbook         *postgres.LogbookRepository
	tasks           *postgres.TaskRepository
	missionUnits    *postgres.MissionUnitRepository
	unitScopes      *postgres.UnitScopeRepository
	templates       *postgres.ExportTemplateRepository
	reports         *postgres.ReportRepository
	workflows       *postgres.WorkflowRepository
	backupInstances *postgres.BackupInstanceRepository
	mcpTokens       *postgres.MCPTokenRepository
	mapStyles       *postgres.MapStyleRepository
	mapSettings     *postgres.MapSettingsRepository
	messages        *postgres.MessageRepository
	messageTags     *postgres.MessageTagRepository
	messageSettings *postgres.MessageSettingsRepository
	imapAccounts    *postgres.ImapAccountRepository
	emailAddresses  *postgres.FunctionEmailAddressRepository
	inboundEmails   *postgres.InboundEmailRepository
	overlayAccess   *postgres.OverlayAccessRepository
	layouts         *postgres.LayoutRepository
	patients        *postgres.PatientRepository
	transports      *postgres.TransportRepository
	uhs             *postgres.UHSRepository
	userFunctions   *postgres.UserFunctionRepository
	userGrants      *postgres.UserPermissionRepository
	sessions        *postgres.SessionRepository
}

func newRepositories(pool *pgxpool.Pool) repositories {
	return repositories{
		users:           postgres.NewUserRepository(pool),
		groups:          postgres.NewGroupRepository(pool),
		grants:          postgres.NewGroupPermissionRepository(pool),
		audit:           postgres.NewAuditLogRepository(pool),
		catalogs:        postgres.NewCatalogRepository(pool),
		missionTypes:    postgres.NewMissionTypeRepository(pool),
		medical:         postgres.NewMedicalCategoryRepository(pool),
		missions:        postgres.NewMissionRepository(pool),
		logbook:         postgres.NewLogbookRepository(pool),
		tasks:           postgres.NewTaskRepository(pool),
		missionUnits:    postgres.NewMissionUnitRepository(pool),
		unitScopes:      postgres.NewUnitScopeRepository(pool),
		templates:       postgres.NewExportTemplateRepository(pool),
		reports:         postgres.NewReportRepository(pool),
		workflows:       postgres.NewWorkflowRepository(pool),
		backupInstances: postgres.NewBackupInstanceRepository(pool),
		mcpTokens:       postgres.NewMCPTokenRepository(pool),
		mapStyles:       postgres.NewMapStyleRepository(pool),
		mapSettings:     postgres.NewMapSettingsRepository(pool),
		messages:        postgres.NewMessageRepository(pool),
		messageTags:     postgres.NewMessageTagRepository(pool),
		messageSettings: postgres.NewMessageSettingsRepository(pool),
		imapAccounts:    postgres.NewImapAccountRepository(pool),
		emailAddresses:  postgres.NewFunctionEmailAddressRepository(pool),
		inboundEmails:   postgres.NewInboundEmailRepository(pool),
		overlayAccess:   postgres.NewOverlayAccessRepository(pool),
		layouts:         postgres.NewLayoutRepository(pool),
		patients:        postgres.NewPatientRepository(pool),
		transports:      postgres.NewTransportRepository(pool),
		uhs:             postgres.NewUHSRepository(pool),
		userFunctions:   postgres.NewUserFunctionRepository(pool),
		userGrants:      postgres.NewUserPermissionRepository(pool),
		sessions:        postgres.NewSessionRepository(pool),
	}
}

// integrations are the optional external services. Each is a nil interface
// when not configured, not a nil pointer, so the router leaves its routes out
// or answers them as disabled.
type integrations struct {
	address  handler.AddressLookup
	overlays handler.Overlays
	units    handler.Units
	// unitLookup is nil without a units server, so units cannot be assigned.
	unitLookup usecase.UnitLookup
	unitFeed   *usecase.UnitFeed
	// pdf is nil without Gotenberg, so exports answer 503.
	pdf usecase.PDFConverter
	// connections watches the configured services above.
	connections *usecase.ConnectionMonitor
}

// newIntegrations connects the configured external services. The units feed
// is started with start: every instance follows the units server itself, the
// units and their status changes are kept in memory. So is the connection
// monitor, which probes the other services.
func newIntegrations(cfg config.Config, log *slog.Logger, changes *usecase.ChangeFeed,
	start func(func(context.Context)),
) (integrations, error) {
	in := integrations{connections: usecase.NewConnectionMonitor(changes, log)}
	if cfg.Address.URL != "" {
		dir, err := addressdir.New(cfg.Address.URL, cfg.Address.Token)
		if err != nil {
			return in, err
		}
		in.address = usecase.NewAddressLookupService(dir)
		in.connections.Watch(domain.ServiceAddresses, dir)
		log.Info("address suggestions enabled", "address_url", cfg.Address.URL)
	}
	if cfg.Tiles.URL != "" {
		tiles, err := tileserver.New(cfg.Tiles.URL, cfg.Tiles.Token)
		if err != nil {
			return in, err
		}
		in.overlays = usecase.NewOverlayService(tiles)
		in.connections.Watch(domain.ServiceTiles, tiles)
		log.Info("map overlays enabled", "tileserver_url", cfg.Tiles.URL)
	}
	if cfg.Units.URL != "" {
		src, err := unitserver.New(cfg.Units.URL, cfg.Units.Token)
		if err != nil {
			return in, err
		}
		feed := usecase.NewUnitFeed(src, changes, log)
		start(feed.Run)
		in.units, in.unitLookup, in.unitFeed = feed, feed, feed
		in.connections.WatchUnits(feed, src)
		log.Info("units enabled", "units_url", cfg.Units.URL)
	}
	if cfg.Reports.GotenbergURL != "" {
		pdf, err := gotenberg.New(cfg.Reports.GotenbergURL)
		if err != nil {
			return in, err
		}
		in.pdf = pdf
		in.connections.Watch(domain.ServicePDF, pdf)
		log.Info("PDF export enabled", "gotenberg_url", cfg.Reports.GotenbergURL, "time_zone", cfg.Reports.TimeZone)
	} else {
		log.Warn("GOTENBERG_URL is not set: printing missions and making reports answer 503")
	}
	start(in.connections.Run)
	return in, nil
}

// buildApp wires the repositories, services, background jobs and router.
// Background jobs are started with start.
func buildApp(cfg config.Config, log *slog.Logger, build buildinfo.Info, verifier *oidc.Verifier,
	pool *pgxpool.Pool, redisClient *redis.Client, blobs *blobfs.Store, start func(func(context.Context)),
) (app, error) {
	prefix, instance, leaseTTL := cfg.Cluster.KeyPrefix, cfg.Cluster.InstanceID, cfg.Cluster.LeaseTTL
	leases := rediscluster.NewLeaseManager(redisClient, prefix, instance, leaseTTL)
	registry := rediscluster.NewRegistry(redisClient, prefix, leaseTTL)
	start(func(ctx context.Context) {
		usecase.RunHeartbeat(ctx, registry, usecase.InstanceInfo{
			ID: instance, Hostname: hostname(), Version: build.Version, StartedAt: time.Now().UTC(),
		}, leaseTTL/3, time.Now, log)
	})

	repos := newRepositories(pool)
	changes := usecase.NewChangeFeed()
	listener := postgres.NewChangeListener(pool, changes, log)
	start(listener.Run)

	directory, err := newDirectory(cfg, log)
	if err != nil {
		return app{}, err
	}
	userSync := usecase.NewUserSync(repos.users, directory, cfg.LDAP.SyncInterval, log)
	start(func(ctx context.Context) {
		usecase.RunExclusive(ctx, leases, usecase.LeaseUserSync, leaseTTL/3, log, userSync.Run)
	})

	logStartupNotes(cfg, log)
	in, err := newIntegrations(cfg, log, changes, start)
	if err != nil {
		return app{}, err
	}

	renderer, err := pongo2tpl.New()
	if err != nil {
		return app{}, err
	}
	export := usecase.NewMissionExportService(usecase.ExportSources{
		Missions:     repos.missions,
		Logbook:      repos.logbook,
		Tasks:        repos.tasks,
		Blobs:        blobs,
		Catalogs:     repos.catalogs,
		MissionTypes: repos.missionTypes,
		Users:        repos.users,
	}, repos.templates, renderer, in.pdf, repos.audit, cfg.Reports.Location)

	imap, err := newImap(cfg, log, repos, blobs, changes, leases, start)
	if err != nil {
		return app{}, err
	}
	in.connections.WatchDynamic(imap.runner)

	missionsSvc := usecase.NewMissionService(repos.missions)
	logbookSvc := usecase.NewLogbookService(repos.logbook, repos.missions, blobs)
	tasksSvc := usecase.NewTaskService(repos.tasks, repos.missions)
	missionUnitsSvc := usecase.NewMissionUnitService(repos.missionUnits, repos.missions, in.unitLookup)
	missionUnitsSvc.SetUnitScopes(repos.unitScopes)
	patientsSvc := usecase.NewPatientService(repos.patients)
	engine := usecase.NewWorkflowEngine(repos.workflows, repos.workflows, repos.missions, repos.tasks, repos.missionUnits,
		usecase.WorkflowServices{Missions: missionsSvc, Logbook: logbookSvc, Tasks: tasksSvc, MissionUnits: missionUnitsSvc, Patients: patientsSvc},
		rediscluster.NewWorkflowState(redisClient, prefix), changes, log)
	engine.SetPatients(repos.patients)
	if in.unitFeed != nil {
		engine.SetUnitFeed(in.unitFeed)
	}
	start(func(ctx context.Context) {
		usecase.RunExclusive(ctx, leases, usecase.LeaseWorkflowEngine, leaseTTL/3, log, engine.Run)
	})

	// Redis is no readiness check: requests do not need it, and every
	// instance failing it at once would take the whole cluster out of the
	// load balancer. Without Redis the cluster jobs pause (their leases are
	// lost) until it is back.
	ready := handler.NewReadiness(instance,
		handler.ReadinessCheck{Name: "database", Check: pool.Ping},
		handler.ReadinessCheck{Name: "change listener", Check: func(context.Context) error {
			if !listener.Connected() {
				return errors.New("not listening")
			}
			return nil
		}},
	)
	metrics, err := newMetrics(cfg, log, pool, listener, leases, start)
	if err != nil {
		return app{}, err
	}
	streamsCtx, endStreams := context.WithCancel(context.Background())

	ep := verifier.Endpoints()
	docsHandler, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint,
		TokenURL:         ep.TokenEndpoint,
		ClientID:         cfg.OIDC.ClientID,
		Scopes:           cfg.OIDC.Scopes,
		ProxyAuthHeader:  cfg.ProxyAuth.Header,
	})
	if err != nil {
		endStreams()
		return app{}, err
	}

	backup := usecase.NewBackupStatusService(repos.backupInstances, func(url, token string) (usecase.BackupStatusSource, error) {
		return backupstatus.New(url, token)
	})
	if cfg.MCP.Enabled {
		log.Info("MCP enabled", "path", "/api/v1/mcp")
	}
	authSvc := usecase.NewAuthService(verifier, repos.users, directory)
	identity := usecase.NewIdentityService(usecase.IdentityDeps{
		AdminGroup: cfg.Authz.AdminGroup, Grants: repos.grants, UserGrants: repos.userGrants,
		Functions: repos.userFunctions, Sessions: repos.sessions, Scopes: repos.catalogs,
		IdleTimeout: cfg.Authz.SessionIdleTimeout,
	})
	var mcpTokens httpdelivery.MCPTokens
	if cfg.MCP.Enabled {
		tokens := usecase.NewMCPTokenService(repos.mcpTokens, authSvc)
		tokens.SetChoices(identity)
		mcpTokens = tokens
	}
	router, err := httpdelivery.NewRouter(httpdelivery.Deps{
		Logger:                 log,
		Auth:                   authSvc,
		ProxyAuthHeader:        cfg.ProxyAuth.Header,
		Identity:               identity,
		Groups:                 usecase.NewGroupService(repos.groups),
		Permissions:            usecase.NewPermissionService(repos.groups, repos.grants, repos.users, repos.userGrants),
		UserFunctions:          usecase.NewUserFunctionService(repos.userFunctions, repos.groups, repos.sessions),
		Users:                  usecase.NewUserService(repos.users),
		Audit:                  usecase.NewAuditService(repos.audit),
		Missions:               missionsSvc,
		Logbook:                logbookSvc,
		Tasks:                  tasksSvc,
		MissionUnits:           missionUnitsSvc,
		Patients:               patientsSvc,
		UHS:                    usecase.NewUHSService(repos.uhs, repos.sessions),
		Transports:             usecase.NewTransportService(repos.transports, patientsSvc),
		UnitScopes:             usecase.NewUnitScopeService(repos.unitScopes, in.unitLookup),
		MissionTypes:           usecase.NewMissionTypeService(repos.missionTypes),
		MedicalCategories:      usecase.NewMedicalCategoryService(repos.medical),
		MissionTypeGroups:      usecase.NewCatalogService(repos.catalogs, domain.CatalogMissionTypeGroups),
		LogbookTypes:           usecase.NewCatalogService(repos.catalogs, domain.CatalogLogbookTypes),
		FileTypes:              usecase.NewCatalogService(repos.catalogs, domain.CatalogFileTypes),
		Scopes:                 usecase.NewCatalogService(repos.catalogs, domain.CatalogScopes),
		TransmissionWays:       usecase.NewCatalogService(repos.catalogs, domain.CatalogTransmissionWays),
		MapStyles:              usecase.NewMapStyleService(repos.mapStyles),
		MapSettings:            usecase.NewMapSettingsService(repos.mapSettings),
		Messages:               imap.messages,
		MessageTags:            usecase.NewMessageTagService(repos.messageTags),
		MessageSettings:        usecase.NewMessageSettingsService(repos.messageSettings),
		ImapAccounts:           imap.accounts,
		InboundEmails:          imap.emails,
		FunctionEmailAddresses: usecase.NewFunctionEmailAddressService(repos.emailAddresses, repos.userFunctions),
		Layouts:                usecase.NewLayoutService(repos.layouts),
		ExportTemplates:        usecase.NewExportTemplateService(repos.templates, renderer),
		MissionExport:          export,
		Reports:                usecase.NewReportService(repos.reports, blobs, export, repos.users, repos.missions),
		Workflows:              usecase.NewWorkflowService(repos.workflows),
		Overlays:               in.overlays,
		OverlayAccess:          usecase.NewOverlayAccessService(repos.overlayAccess, repos.users),
		BackupStatus:           backup,
		Units:                  in.units,
		Connections:            in.connections,
		BackupInstances:        usecase.NewBackupInstanceService(repos.backupInstances),
		MaxUploadBytes:         cfg.Blobs.MaxUploadBytes,
		AdminGroup:             cfg.Authz.AdminGroup,
		AuthConfig: handler.AuthConfig{
			Issuer:                ep.Issuer,
			ClientID:              cfg.OIDC.ClientID,
			Audience:              cfg.OIDC.Audience,
			Scopes:                cfg.OIDC.Scopes,
			AuthorizationEndpoint: ep.AuthorizationEndpoint,
			TokenEndpoint:         ep.TokenEndpoint,
			UserinfoEndpoint:      ep.UserinfoEndpoint,
			EndSessionEndpoint:    ep.EndSessionEndpoint,
		},
		Docs:           docsHandler,
		AllowedOrigins: cfg.CORS.AllowedOrigins,
		Build:          build,
		MCPEnabled:     cfg.MCP.Enabled,
		MCPTokens:      mcpTokens,
		Address:        in.address,
		Changes:        changes,
		Shutdown:       streamsCtx,
		Ready:          ready,
		Cluster:        usecase.NewClusterService(instance, registry, leases),
		TrustedProxies: cfg.TrustedProxies,
		Metrics:        metrics,
		RateLimits: httpdelivery.RateLimits{
			Writes:    middleware.RateLimit{PerMinute: cfg.Limits.WritesPerMinute, Burst: cfg.Limits.WritesPerMinute / 5},
			Expensive: middleware.RateLimit{PerMinute: cfg.Limits.ExpensivePerMinute, Burst: cfg.Limits.ExpensivePerMinute / 3},
		},
		MaxEventStreams: cfg.Limits.EventStreamsPerUser,
		Timeouts: httpdelivery.Timeouts{
			Request: cfg.HTTP.RequestTimeout, Transfer: cfg.HTTP.TransferTimeout, Export: cfg.HTTP.ExportTimeout,
		},
	})
	if err != nil {
		endStreams()
		return app{}, fmt.Errorf("building router: %w", err)
	}
	return app{router: router, ready: ready, endStreams: endStreams}, nil
}

// imapParts are the services of the mail import.
type imapParts struct {
	messages *usecase.MessageService
	accounts *usecase.ImapAccountService
	emails   *usecase.InboundEmailService
	runner   *usecase.ImapRunner
}

// newImap wires the messages and the mail import and starts the IMAP
// runner. It refuses to start when stored passwords cannot be decrypted.
func newImap(cfg config.Config, log *slog.Logger, repos repositories, blobs *blobfs.Store, changes *usecase.ChangeFeed,
	leases usecase.LeaseManager, start func(func(context.Context)),
) (imapParts, error) {
	// A nil interface, not a nil *Box, when no key is configured.
	var box usecase.SecretBox
	if len(cfg.Secrets.EncryptionKey) > 0 {
		b, err := secretbox.New(cfg.Secrets.EncryptionKey)
		if err != nil {
			return imapParts{}, err
		}
		box = b
	} else {
		log.Warn("SECRET_ENCRYPTION_KEY is not set: IMAP account passwords cannot be stored, no mail is imported")
	}
	checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := usecase.CheckSecretKey(checkCtx, repos.imapAccounts, box); err != nil {
		return imapParts{}, err
	}
	messages := usecase.NewMessageService(repos.messages, repos.messageTags, repos.messageSettings,
		repos.catalogs, repos.userFunctions)
	messages.SetEmailSources(repos.inboundEmails, blobs)
	ingest := usecase.NewEmailIngest(usecase.EmailIngestDeps{
		Blobs: blobs, Parser: mailparse.New(), Addresses: repos.emailAddresses, Emails: repos.inboundEmails,
		Messages: messages, Catalogs: repos.catalogs, MaxBytes: cfg.Blobs.MaxUploadBytes, Log: log,
	})
	dialer := imapmail.New()
	runner := usecase.NewImapRunner(usecase.ImapRunnerDeps{
		Accounts: repos.imapAccounts, Box: box, Dialer: dialer, Ingest: ingest, Changes: changes,
		Leases: leases, LeaseRetry: cfg.Cluster.LeaseTTL / 3, Log: log,
	})
	start(runner.Run)
	return imapParts{
		messages: messages,
		accounts: usecase.NewImapAccountService(repos.imapAccounts, box, dialer),
		emails:   usecase.NewInboundEmailService(repos.inboundEmails, repos.imapAccounts, blobs, ingest),
		runner:   runner,
	}, nil
}

// newMetrics starts the internal metrics listener (METRICS_ADDR) and returns
// the registry for the HTTP metrics, nil when metrics are disabled.
func newMetrics(cfg config.Config, log *slog.Logger, pool *pgxpool.Pool, listener *postgres.ChangeListener,
	leases *rediscluster.LeaseManager, start func(func(context.Context)),
) (prometheus.Registerer, error) {
	if cfg.MetricsAddr == "" {
		return nil, nil
	}
	reg := observability.NewRegistry()
	if err := observability.RegisterPool(reg, pool); err != nil {
		return nil, err
	}
	if err := observability.RegisterUp(reg, "change_listener_connected",
		"1 while the PostgreSQL change listener is connected.", listener.Connected); err != nil {
		return nil, err
	}
	if err := observability.RegisterLeases(reg, cfg.Cluster.InstanceID,
		[]string{usecase.LeaseUserSync, usecase.LeaseWorkflowEngine}, leases.LeaseHolders); err != nil {
		return nil, err
	}
	start(observability.NewServer(cfg.MetricsAddr, reg, log).Run)
	return reg, nil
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
