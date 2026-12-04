package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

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
	"github.com/nils-witt/universal-go-api/internal/infrastructure/backupstatus"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/blobfs"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/gotenberg"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/ldap"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/logoutbus"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/pongo2tpl"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/rediscluster"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/unitserver"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/webhook"
	"github.com/nils-witt/universal-go-api/internal/observability"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Burst divisors of the rate limits: a caller may send this fraction of the
// per-minute limit at once.
const (
	writesBurstDivisor    = 5
	expensiveBurstDivisor = 3
)

// logoutLoadTimeout bounds loading the provider logouts at startup.
const logoutLoadTimeout = 30 * time.Second

// infra is what run opened for the application: the configuration and the
// connections. start runs a background job until shutdown.
type infra struct {
	cfg      config.Config
	log      *slog.Logger
	build    buildinfo.Info
	verifier *oidc.Verifier
	pool     *pgxpool.Pool
	redis    *redis.Client
	blobs    *blobfs.Store
	start    func(func(context.Context))
}

// wiring collects the parts of the application as buildApp creates them, in
// order.
type wiring struct {
	infra
	cluster      cluster
	repos        repositories
	changes      *usecase.ChangeFeed
	listener     *postgres.ChangeListener
	directory    *ldap.Directory
	integrations integrations
	services     services
	access       access
}

// buildApp wires the repositories, services, background jobs and router.
func buildApp(in infra) (app, error) {
	w := &wiring{infra: in, repos: newRepositories(in.pool), changes: usecase.NewChangeFeed()}
	// The writes hand the inbox rows they commit to the workers.
	postgres.SetInboxPublisher(in.pool, rediscluster.NewInboxStream(in.redis, in.cfg.Cluster.KeyPrefix))
	w.cluster = w.startCluster()
	w.listener = postgres.NewChangeListener(in.pool, w.changes, in.log)
	in.start(w.listener.Run)

	var err error
	if w.directory, err = newDirectory(in.cfg, in.log); err != nil {
		return app{}, err
	}
	w.startUserSync()
	logStartupNotes(in.cfg, in.log)
	if w.integrations, err = newIntegrations(in, w.changes); err != nil {
		return app{}, err
	}
	if w.services, err = w.newServices(); err != nil {
		return app{}, err
	}
	w.startWorkflowEngine()
	if w.access, err = w.newAccess(); err != nil {
		return app{}, err
	}
	return w.newApp()
}

// cluster is how the instances share the cluster's work.
type cluster struct {
	leases   *rediscluster.LeaseManager
	registry *rediscluster.Registry
}

// startCluster registers the instance in the cluster and keeps it there.
func (w *wiring) startCluster() cluster {
	c := w.cfg.Cluster
	cl := cluster{
		leases:   rediscluster.NewLeaseManager(w.redis, c.KeyPrefix, c.InstanceID, c.LeaseTTL),
		registry: rediscluster.NewRegistry(w.redis, c.KeyPrefix, c.LeaseTTL),
	}
	info := usecase.InstanceInfo{
		ID: c.InstanceID, Hostname: hostname(), Version: w.build.Version, StartedAt: time.Now().UTC(),
	}
	w.start(func(ctx context.Context) {
		usecase.RunHeartbeat(ctx, usecase.Heartbeat{
			Registry: cl.registry, Info: info, Interval: leaseRenewInterval(c.LeaseTTL), Now: time.Now, Log: w.log,
		})
	})
	return cl
}

// runExclusive starts job on whichever instance holds the lease name.
func (w *wiring) runExclusive(name string, job func(context.Context)) {
	w.start(func(ctx context.Context) {
		usecase.RunExclusive(ctx, usecase.ExclusiveJob{
			Leases: w.cluster.leases, Name: name, Retry: leaseRenewInterval(w.cfg.Cluster.LeaseTTL), Log: w.log,
		}, job)
	})
}

// startUserSync keeps the users in sync with the directory.
func (w *wiring) startUserSync() {
	userSync := usecase.NewUserSync(w.repos.users, w.directory, w.cfg.LDAP.SyncInterval, w.log)
	w.runExclusive(usecase.LeaseUserSync, userSync.Run)
}

// services are the use cases that other parts are wired with.
type services struct {
	renderer     *pongo2tpl.Renderer
	export       *usecase.MissionExportService
	missions     *usecase.MissionService
	logbook      *usecase.LogbookService
	tasks        *usecase.TaskService
	missionUnits *usecase.MissionUnitService
	patients     *usecase.PatientService
}

func (w *wiring) newServices() (services, error) {
	renderer, err := pongo2tpl.New()
	if err != nil {
		return services{}, err
	}
	r := w.repos
	svc := services{
		renderer: renderer,
		export: usecase.NewMissionExportService(usecase.MissionExportDeps{
			Sources: usecase.ExportSources{
				Missions: r.missions, Logbook: r.logbook, Tasks: r.tasks, Blobs: w.blobs,
				Catalogs: r.catalogs, MissionTypes: r.missionTypes, Users: r.users,
			},
			Templates: r.templates, Renderer: renderer, PDF: w.integrations.pdf, Audit: r.audit,
			Location: w.cfg.Reports.Location,
		}),
		missions:     usecase.NewMissionService(r.missions),
		logbook:      usecase.NewLogbookService(r.logbook, r.missions, w.blobs),
		tasks:        usecase.NewTaskService(r.tasks, r.missions),
		missionUnits: usecase.NewMissionUnitService(r.missionUnits, r.missions, w.integrations.unitLookup),
		patients:     usecase.NewPatientService(r.patients),
	}
	svc.tasks.SetActions(w.taskActions(svc.logbook))
	svc.missionUnits.SetUnitScopes(r.unitScopes)
	return svc, nil
}

// taskActions are the actions tasks run: webhooks.
func (w *wiring) taskActions(logbook *usecase.LogbookService) usecase.TaskActions {
	ta := w.cfg.TaskActions
	return usecase.TaskActions{
		Executors: map[string]usecase.TaskActionExecutor{
			domain.TaskActionKindWebhook: webhook.New(webhook.Options{
				Timeout:      ta.WebhookTimeout,
				AllowPrivate: ta.WebhookAllowPrivate,
				AllowedHosts: ta.WebhookAllowedHosts,
				UserAgent:    "universal-go-api/" + w.build.Version,
			}),
		},
		Logbook:    logbook,
		StaleAfter: ta.WebhookTimeout + time.Minute,
		Log:        w.log,
	}
}

// startWorkflowEngine runs the workflows on whichever instance holds the
// lease.
func (w *wiring) startWorkflowEngine() {
	r, s := w.repos, w.services
	services := usecase.WorkflowServices{
		Missions: s.missions, Logbook: s.logbook, Tasks: s.tasks, MissionUnits: s.missionUnits, Patients: s.patients,
	}
	if w.integrations.unitFeed != nil {
		// Assigned only when set: a nil *UnitFeed in the interface would not
		// be nil.
		services.UnitAlarms = w.integrations.unitFeed
	}
	engine := usecase.NewWorkflowEngine(usecase.WorkflowEngineDeps{
		Workflows: r.workflows, Store: r.workflows, Missions: r.missions, Tasks: r.tasks, Units: r.missionUnits,
		Services: services, State: rediscluster.NewWorkflowState(w.redis, w.cfg.Cluster.KeyPrefix), Changes: w.changes, Log: w.log,
	})
	engine.SetPatients(r.patients)
	if w.integrations.unitFeed != nil {
		// Every instance records the FMS status changes it sees in the
		// worker inbox; the rows' dedup keys make them one per change.
		w.start(usecase.NewUnitStatusInbox(w.integrations.unitFeed, postgres.NewInboxRepository(w.pool), w.log).Run)
	}
	w.runExclusive(usecase.LeaseWorkflowEngine, engine.Run)
}

// access is who may call the API: authentication, sessions and permissions,
// and the provider logouts.
type access struct {
	auth      *usecase.AuthService
	identity  *usecase.IdentityService
	logouts   *usecase.LogoutService
	mcpTokens httpdelivery.MCPTokens
}

func (w *wiring) newAccess() (access, error) {
	auth := usecase.NewAuthService(w.verifier, w.repos.users, w.directory)
	logouts, err := newLogouts(w.infra, w.repos.sessions)
	if err != nil {
		return access{}, err
	}
	auth.SetRevocations(logouts)
	r := w.repos
	identity := usecase.NewIdentityService(usecase.IdentityDeps{
		AdminGroup: w.cfg.Authz.AdminGroup, Grants: r.grants, UserGrants: r.userGrants,
		Functions: r.userFunctions, Sessions: r.sessions, Scopes: r.catalogs,
		IdleTimeout: w.cfg.Authz.SessionIdleTimeout,
	})
	a := access{auth: auth, identity: identity, logouts: logouts}
	if w.cfg.MCP.Enabled {
		w.log.Info("MCP enabled", "path", "/api/v1/mcp")
		tokens := usecase.NewMCPTokenService(r.mcpTokens, auth)
		tokens.SetChoices(identity)
		a.mcpTokens = tokens
	}
	return a, nil
}

// newApp builds the router and what serve needs besides it.
func (w *wiring) newApp() (app, error) {
	ready := w.newReadiness()
	metrics, err := w.newMetrics()
	if err != nil {
		return app{}, err
	}
	ep := w.verifier.Endpoints()
	docsHandler, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint,
		TokenURL:         ep.TokenEndpoint,
		ClientID:         w.cfg.OIDC.ClientID,
		Scopes:           w.cfg.OIDC.Scopes,
		ProxyAuthHeader:  w.cfg.ProxyAuth.Header,
	})
	if err != nil {
		return app{}, err
	}
	streamsCtx, endStreams := context.WithCancel(context.Background())
	deps := w.routerDeps()
	deps.Docs, deps.Ready, deps.Metrics, deps.Shutdown = docsHandler, ready, metrics, streamsCtx
	router, err := httpdelivery.NewRouter(deps)
	if err != nil {
		endStreams()
		return app{}, fmt.Errorf("building router: %w", err)
	}
	return app{router: router, ready: ready, endStreams: endStreams}, nil
}

// newReadiness checks the database and the change listener. Redis is no
// readiness check: requests do not need it, and every instance failing it
// at once would take the whole cluster out of the load balancer. Without
// Redis the cluster jobs pause (their leases are lost) until it is back.
func (w *wiring) newReadiness() *handler.Readiness {
	return handler.NewReadiness(w.cfg.Cluster.InstanceID,
		handler.ReadinessCheck{Name: "database", Check: w.pool.Ping},
		handler.ReadinessCheck{Name: "change listener", Check: func(context.Context) error {
			if !w.listener.Connected() {
				return errors.New("not listening")
			}
			return nil
		}},
	)
}

// routerDeps returns the router's dependencies, less the docs, readiness,
// metrics and shutdown context, which newApp adds.
func (w *wiring) routerDeps() httpdelivery.Deps {
	cfg, a := w.cfg, w.access
	ep := w.verifier.Endpoints()
	d := w.serviceDeps()
	d.Logger = w.log
	d.Auth, d.Identity = a.auth, a.identity
	d.ProxyAuthHeader, d.TrustedProxies = cfg.ProxyAuth.Header, cfg.TrustedProxies
	d.MaxUploadBytes = cfg.Blobs.MaxUploadBytes
	d.AdminGroup = cfg.Authz.AdminGroup
	d.AuthConfig = handler.AuthConfig{
		Issuer:                ep.Issuer,
		ClientID:              cfg.OIDC.ClientID,
		Audience:              cfg.OIDC.Audience,
		Scopes:                cfg.OIDC.Scopes,
		AuthorizationEndpoint: ep.AuthorizationEndpoint,
		TokenEndpoint:         ep.TokenEndpoint,
		UserinfoEndpoint:      ep.UserinfoEndpoint,
		EndSessionEndpoint:    ep.EndSessionEndpoint,
	}
	d.AllowedOrigins = cfg.CORS.AllowedOrigins
	d.Build = w.build
	d.MCPEnabled, d.MCPTokens = cfg.MCP.Enabled, a.mcpTokens
	d.Logouts, d.Revocations = a.logouts, a.logouts
	d.Changes = w.changes
	d.Cluster = usecase.NewClusterService(cfg.Cluster.InstanceID, w.cluster.registry, w.cluster.leases)
	d.RateLimits = httpdelivery.RateLimits{
		Writes: middleware.RateLimit{
			PerMinute: cfg.Limits.WritesPerMinute, Burst: cfg.Limits.WritesPerMinute / writesBurstDivisor,
		},
		Expensive: middleware.RateLimit{
			PerMinute: cfg.Limits.ExpensivePerMinute, Burst: cfg.Limits.ExpensivePerMinute / expensiveBurstDivisor,
		},
	}
	d.MaxEventStreams = cfg.Limits.EventStreamsPerUser
	d.Timeouts = httpdelivery.Timeouts{
		Request: cfg.HTTP.RequestTimeout, Transfer: cfg.HTTP.TransferTimeout, Export: cfg.HTTP.ExportTimeout,
	}
	return d
}

// serviceDeps returns the router's dependencies with the use cases only.
func (w *wiring) serviceDeps() httpdelivery.Deps {
	r, s, in := w.repos, w.services, w.integrations
	return httpdelivery.Deps{
		Groups:            usecase.NewGroupService(r.groups),
		Permissions:       usecase.NewPermissionService(r.groups, r.grants, r.users, r.userGrants),
		UserFunctions:     usecase.NewUserFunctionService(r.userFunctions, r.groups, r.sessions),
		Users:             usecase.NewUserService(r.users),
		Audit:             usecase.NewAuditService(r.audit),
		Missions:          s.missions,
		Logbook:           s.logbook,
		Tasks:             s.tasks,
		MissionUnits:      s.missionUnits,
		Patients:          s.patients,
		UHS:               usecase.NewUHSService(r.uhs, r.sessions),
		Transports:        usecase.NewTransportService(r.transports, s.patients),
		UnitScopes:        usecase.NewUnitScopeService(r.unitScopes, in.unitLookup),
		MissionTypes:      usecase.NewMissionTypeService(r.missionTypes),
		MedicalCategories: usecase.NewMedicalCategoryService(r.medical),
		MissionTypeGroups: usecase.NewCatalogService(r.catalogs, domain.CatalogMissionTypeGroups),
		LogbookTypes:      usecase.NewCatalogService(r.catalogs, domain.CatalogLogbookTypes),
		FileTypes:         usecase.NewCatalogService(r.catalogs, domain.CatalogFileTypes),
		Scopes:            usecase.NewCatalogService(r.catalogs, domain.CatalogScopes),
		TransmissionWays:  usecase.NewCatalogService(r.catalogs, domain.CatalogTransmissionWays),
		MapStyles:         usecase.NewMapStyleService(r.mapStyles),
		MapSettings:       usecase.NewMapSettingsService(r.mapSettings),
		ServiceURLs:       usecase.NewServiceURLsService(r.serviceURLs),
		Messages: usecase.NewMessageService(usecase.MessageDeps{
			Messages: r.messages, Tags: r.messageTags, Settings: r.messageSettings,
			Scopes: r.catalogs, Functions: r.userFunctions, Blobs: w.blobs,
		}),
		MessageTags:     usecase.NewMessageTagService(r.messageTags),
		MessageSettings: usecase.NewMessageSettingsService(r.messageSettings),
		Layouts:         usecase.NewLayoutService(r.layouts),
		ExportTemplates: usecase.NewExportTemplateService(r.templates, s.renderer),
		MissionExport:   s.export,
		Reports:         usecase.NewReportService(r.reports, w.blobs, s.export, r.users, r.missions),
		Workflows:       usecase.NewWorkflowService(r.workflows),
		BackupStatus: usecase.NewBackupStatusService(r.backupInstances, func(url, token string) (usecase.BackupStatusSource, error) {
			return backupstatus.New(url, token)
		}),
		Units:           in.units,
		Connections:     in.connections,
		BackupInstances: usecase.NewBackupInstanceService(r.backupInstances),
	}
}

// newMetrics starts the internal metrics listener (METRICS_ADDR) and returns
// the registry for the HTTP metrics, nil when metrics are disabled.
func (w *wiring) newMetrics() (prometheus.Registerer, error) {
	if w.cfg.MetricsAddr == "" {
		return nil, nil
	}
	reg := observability.NewRegistry()
	if err := observability.RegisterPool(reg, w.pool); err != nil {
		return nil, err
	}
	if err := observability.RegisterUp(reg, "change_listener_connected",
		"1 while the PostgreSQL change listener is connected.", w.listener.Connected); err != nil {
		return nil, err
	}
	if err := observability.RegisterLeases(reg, w.cfg.Cluster.InstanceID,
		[]string{usecase.LeaseUserSync, usecase.LeaseWorkflowEngine}, w.cluster.leases.LeaseHolders); err != nil {
		return nil, err
	}
	w.start(observability.NewServer(w.cfg.MetricsAddr, reg, w.log).Run)
	return reg, nil
}

// integrations are the optional external services. Each is a nil interface
// when not configured, not a nil pointer, so the router leaves its routes out
// or answers them as disabled.
type integrations struct {
	units handler.Units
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
func newIntegrations(in infra, changes *usecase.ChangeFeed) (integrations, error) {
	out := integrations{connections: usecase.NewConnectionMonitor(changes, in.log)}
	warnRemovedSettings(in.log)
	src, err := newUnitSource(in.cfg, in.log)
	if err != nil {
		return out, err
	}
	if src != nil {
		feed := usecase.NewUnitFeed(src, changes, in.log)
		in.start(feed.Run)
		out.units, out.unitLookup, out.unitFeed = feed, feed, feed
		out.connections.WatchUnits(feed, src)
	}
	if err := startDiscovery(in, src); err != nil {
		return out, err
	}
	pdf, err := newPDFConverter(in.cfg, in.log)
	if err != nil {
		return out, err
	}
	if pdf != nil {
		// Assigned only when set: a nil *gotenberg.Client in the interface
		// would not be nil.
		out.pdf = pdf
		out.connections.Watch(domain.ServicePDF, pdf)
	}
	in.start(out.connections.Run)
	return out, nil
}

// warnRemovedSettings warns of settings the SPA has taken over: it asks
// address-serv and the tile server itself now (addressBaseUrl and
// tilesBaseUrl in its config.json), so a leftover setting would silently do
// nothing.
func warnRemovedSettings(log *slog.Logger) {
	if os.Getenv("ADDRESS_URL") != "" || os.Getenv("ADDRESS_TOKEN") != "" {
		log.Warn("ADDRESS_URL and ADDRESS_TOKEN are no longer used: the SPA calls address-serv itself; remove them and revoke the token")
	}
	if os.Getenv("TILESERVER_URL") != "" || os.Getenv("TILESERVER_TOKEN") != "" {
		log.Warn("TILESERVER_URL and TILESERVER_TOKEN are no longer used: the SPA calls the tile server itself; remove them and revoke the token")
	}
}

// newUnitSource returns the client of the configured units server, an
// unconfigured one that service discovery points at the server it finds, or
// nil without units.
func newUnitSource(cfg config.Config, log *slog.Logger) (*unitserver.Client, error) {
	switch {
	case cfg.Units.URL != "":
		src, err := unitserver.New(cfg.Units.URL, cfg.Units.Token)
		if err != nil {
			return nil, err
		}
		log.Info("units enabled", "units_url", cfg.Units.URL)
		return src, nil
	case cfg.Units.Discover:
		// Wired as usual; the units server shows as disconnected until
		// service discovery finds it.
		log.Info("units enabled, finding the units server over service discovery")
		return unitserver.NewUnconfigured(), nil
	default:
		return nil, nil
	}
}

// newPDFConverter returns the Gotenberg client, nil without GOTENBERG_URL.
func newPDFConverter(cfg config.Config, log *slog.Logger) (*gotenberg.Client, error) {
	if cfg.Reports.GotenbergURL == "" {
		log.Warn("GOTENBERG_URL is not set: printing missions and making reports answer 503")
		return nil, nil
	}
	pdf, err := gotenberg.New(cfg.Reports.GotenbergURL)
	if err != nil {
		return nil, err
	}
	log.Info("PDF export enabled", "gotenberg_url", cfg.Reports.GotenbergURL, "time_zone", cfg.Reports.TimeZone)
	return pdf, nil
}

// newLogouts loads the provider logouts still in effect and starts keeping
// them in sync; with AMQP_URL also sharing them with the other services.
func newLogouts(in infra, sessions *postgres.SessionRepository) (*usecase.LogoutService, error) {
	cfg := in.cfg
	deps := usecase.LogoutDeps{
		Verifier: in.verifier, Repo: postgres.NewLogoutRepository(in.pool), Sessions: sessions,
		Retention: cfg.Logout.Retention, Log: in.log,
	}
	var bus *logoutbus.Bus
	if cfg.Logout.AMQPURL != "" {
		bus = logoutbus.New(logoutbus.Options{
			URL: cfg.Logout.AMQPURL, Exchange: cfg.Logout.Exchange, Queue: cfg.Logout.Queue,
			Name: "universal-go-api " + cfg.Cluster.InstanceID, Log: in.log,
		})
		deps.Broadcast = bus
	} else {
		in.log.Warn("AMQP_URL is not set: back-channel logouts are not shared with the tile server and address-serv")
	}
	logouts := usecase.NewLogoutService(deps)
	ctx, cancel := context.WithTimeout(context.Background(), logoutLoadTimeout)
	defer cancel()
	if err := logouts.Load(ctx); err != nil {
		return nil, err
	}
	in.start(logouts.Run)
	if bus != nil {
		in.start(func(ctx context.Context) { bus.Run(ctx, logouts.Receive) })
	}
	return logouts, nil
}
