package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"nilswitt.dev/tmd-kit/auth"
	"nilswitt.dev/tmd-kit/buildinfo"
	"nilswitt.dev/tmd-kit/health"
	"nilswitt.dev/tmd-kit/logout"
	"nilswitt.dev/tmd-kit/logoutbus"
	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/proxyauth"
	"nilswitt.dev/tmd-kit/replica"
	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/apitoken"
	"nilswitt.dev/tmd-kit/tokens/mcptoken"
	"nilswitt.dev/tmd-kit/tokens/tokenhttp"
	"nilswitt.dev/tmd-kit/userbus"

	"nilswitt.dev/tmd-api/internal/config"
	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/delivery/http/docs"
	"nilswitt.dev/tmd-api/internal/delivery/http/handler"
	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/backupstatus"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
	"nilswitt.dev/tmd-api/internal/infrastructure/gotenberg"
	"nilswitt.dev/tmd-api/internal/infrastructure/kittokens"
	"nilswitt.dev/tmd-api/internal/infrastructure/ldap"
	"nilswitt.dev/tmd-api/internal/infrastructure/oidc"
	"nilswitt.dev/tmd-api/internal/infrastructure/pdfform"
	"nilswitt.dev/tmd-api/internal/infrastructure/pongo2tpl"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/infrastructure/rediscluster"
	"nilswitt.dev/tmd-api/internal/infrastructure/unitserver"
	"nilswitt.dev/tmd-api/internal/infrastructure/webhook"
	"nilswitt.dev/tmd-api/internal/observability"
	"nilswitt.dev/tmd-api/internal/usecase"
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
	verifier *oidcauth.Verifier
	pool     *pgxpool.Pool
	// replica is the change log, nil without an INSTANCE_ROLE.
	replica *replica.Store
	redis   *redis.Client
	blobs   *blobfs.Store
	start   func(func(context.Context))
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
	// caches is nil without metrics.
	caches *observability.ReplicaCaches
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

	w.startUnitStatusInbox()

	if w.access, err = w.newAccess(); err != nil {
		return app{}, err
	}

	self, err := w.loadIdentity()
	if err != nil {
		return app{}, err
	}

	return w.newApp(self)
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

// startUserSync keeps the users in sync with the directory, and delivers
// the events of the users it disables on the same instance.
func (w *wiring) startUserSync() {
	userSync := usecase.NewUserSync(w.repos.users, w.directory, w.cfg.LDAP.SyncInterval, w.log)
	relay := usecase.NewDisabledUserRelay(postgres.NewDisabledUserOutbox(w.pool), tokens.NewStore(w.pool), w.newUserBus(), w.log)
	userSync.OnDisabled(relay.Wake)

	w.runExclusive(usecase.LeaseUserSync, func(ctx context.Context) {
		var wg sync.WaitGroup

		wg.Go(func() { relay.Run(ctx) })
		userSync.Run(ctx)
		wg.Wait()
	})
}

// newUserBus connects to the tmd.users exchange to publish disabled users,
// with AMQP_URL; nil without.
func (w *wiring) newUserBus() usecase.UserEventPublisher {
	if w.cfg.Logout.AMQPURL == "" {
		return nil
	}

	bus := userbus.New(userbus.Options{
		URL: w.cfg.Logout.AMQPURL, Origin: discoveryServiceName, Name: "tmd-api users " + w.cfg.Cluster.InstanceID, Log: w.log,
	})
	// Publishing only: with no queue, Run keeps the connection and hands
	// nothing to the handler.
	w.start(func(ctx context.Context) { bus.Run(ctx, func(context.Context, userbus.Event) error { return nil }) })

	return bus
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
			Templates: r.templates, Renderer: renderer, PDF: w.integrations.pdf, Forms: pdfform.New(), Audit: r.audit,
			Location: w.cfg.Reports.Location,
		}),
		missions:     usecase.NewMissionService(r.missions, r.catalogs, r.missionSettings),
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
				UserAgent:    "tmd-api/" + w.build.Version,
			}),
		},
		Logbook:    logbook,
		StaleAfter: ta.WebhookTimeout + time.Minute,
		Log:        w.log,
	}
}

// startUnitStatusInbox records the FMS status changes of the units server
// in the worker inbox, whose workers run the workflows they start. Every
// instance records the changes it sees; the rows' dedup keys make them one
// per change.
func (w *wiring) startUnitStatusInbox() {
	if w.integrations.unitFeed == nil {
		return
	}

	w.start(usecase.NewUnitStatusInbox(w.integrations.unitFeed, postgres.NewInboxRepository(w.pool), w.log).Run)
}

// access is who may call the API: authentication, sessions and permissions,
// and the provider logouts.
type access struct {
	auth        *usecase.AuthService
	identity    *usecase.IdentityService
	logouts     *logout.Service
	revocations usecase.TokenRevocations
	tokens      *httpdelivery.Tokens
}

func (w *wiring) newAccess() (access, error) {
	auth := usecase.NewAuthService(oidc.NewAccessTokens(w.verifier), w.repos.users, w.directory)

	logouts, err := newLogouts(w.infra, w.repos.sessions)
	if err != nil {
		return access{}, err
	}

	revocations := usecase.NewTokenRevocations(logouts)
	auth.SetRevocations(revocations)
	auth.SetCertificateEmails(w.cfg.ProxyAuth.Match == proxyauth.MatchEmail)

	identity := w.newIdentity()
	a := access{auth: auth, identity: identity, logouts: logouts, revocations: revocations}

	if a.tokens, err = w.newTokens(auth, identity); err != nil {
		return access{}, err
	}

	return a, nil
}

func (w *wiring) newIdentity() *usecase.IdentityService {
	r := w.repos

	return usecase.NewIdentityService(usecase.IdentityDeps{
		AdminGroup: w.cfg.Authz.AdminGroup, Grants: r.grants, UserGrants: r.userGrants,
		Functions: r.userFunctions, Sessions: r.sessions, Scopes: r.catalogs, ScopeTree: r.catalogs,
		IdleTimeout: w.cfg.Authz.SessionIdleTimeout,
	})
}

// newTokens sets up tmd-kit's static tokens: API tokens always, MCP tokens
// with MCP enabled.
func (w *wiring) newTokens(auth *usecase.AuthService, identity *usecase.IdentityService) (*httpdelivery.Tokens, error) {
	apiTokens := apitoken.New(w.pool, domain.ServiceName, w.log)

	var mcpTokens *mcptoken.Service

	if w.cfg.MCP.Enabled {
		w.log.Info("MCP enabled", "path", "/api/v1/mcp")

		var err error

		mcpTokens, err = mcptoken.New(w.pool, mcptoken.Options{
			Service: domain.ServiceName, Scopes: kittokens.Scopes(),
			Authorizer: kittokens.NewAuthorizer(auth, identity), Log: w.log,
		})
		if err != nil {
			return nil, fmt.Errorf("setting up MCP tokens: %w", err)
		}
	}

	return &httpdelivery.Tokens{
		Routes: tokenhttp.Options{
			Config: w.cfg.Tokens, APITokens: apiTokens, MCPTokens: mcpTokens, OnChange: recordTokenChanges(w.repos.audit, w.log),
		},
		Authenticator: kittokens.NewAuthenticator(apiTokens, mcpTokens, auth),
		Owners:        auth,
	}, nil
}

// recordTokenChanges records static tokens issued and revoked in the audit
// log: their tables are tmd-kit's and have no audit trigger.
func recordTokenChanges(audit usecase.AuditRecorder, log *slog.Logger) func(context.Context, tokenhttp.Change) {
	return func(ctx context.Context, change tokenhttp.Change) {
		e := domain.AuditEntry{EntityType: domain.EntityAPITokens, EntityID: change.TokenID}
		if change.Kind == tokens.KindMCP {
			e.EntityType = domain.EntityMCPTokens
		}

		switch change.Action {
		case tokenhttp.ActionIssue:
			e.Action = domain.AuditCreate
			e.Changes = map[string]domain.FieldChange{
				"owner": {New: change.Owner}, "name": {New: change.Name}, "expires_at": {New: change.ExpiresAt},
			}

			if change.Kind == tokens.KindMCP {
				e.Changes["scopes"] = domain.FieldChange{New: change.Scopes}
			}
		case tokenhttp.ActionRevoke:
			e.Action = domain.AuditDelete
			e.Changes = map[string]domain.FieldChange{"owner": {Old: change.Owner}}
		}

		if err := audit.Record(ctx, e); err != nil {
			log.ErrorContext(ctx, "recording a token change in the audit log", "token", change.TokenID, "error", err)
		}
	}
}

// newApp builds the router and what serve needs besides it.
func (w *wiring) newApp(self identity) (app, error) {
	ready := w.newReadiness()

	metrics, err := w.newMetrics()
	if err != nil {
		return app{}, err
	}

	ep := w.verifier.Endpoints()

	docsHandler, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint,
		TokenURL:         ep.TokenEndpoint,
		Scopes:           w.cfg.OIDC.Scopes,
		ProxyAuthHeader:  w.cfg.ProxyAuth.Header,
	})
	if err != nil {
		return app{}, err
	}

	streamsCtx, endStreams := context.WithCancel(context.Background())
	deps := w.routerDeps()
	deps.Docs, deps.Ready, deps.Metrics, deps.Shutdown = docsHandler, ready, metrics, streamsCtx
	deps.Status = health.NewStatus(w.build, w.cfg.Cluster.InstanceID)

	var inst instanceDeps
	if err := w.addInstance(self, &inst); err != nil {
		endStreams()
		return app{}, err
	}

	deps.InstanceStatus, deps.Replica = inst.status, inst.replica
	if inst.offlinePass != nil {
		// Assigned only when set: a nil *Issuer in the interface would not
		// be nil.
		deps.OfflinePass = inst.offlinePass
	}

	if err := w.addScreens(self, &deps); err != nil {
		endStreams()
		return app{}, err
	}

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
func (w *wiring) newReadiness() *health.Readiness {
	return health.NewReadiness(w.cfg.Cluster.InstanceID,
		health.Check{Name: "database", Check: w.pool.Ping},
		health.Check{Name: "change listener", Check: func(context.Context) error {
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
	d.ProxyAuth = cfg.ProxyAuth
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
	d.Revocations = a.revocations
	d.Changes = w.changes

	d.ReadOnly = cfg.Instance.Role == config.RoleCache
	if !d.ReadOnly {
		d.MCPEnabled, d.Tokens, d.Logouts = cfg.MCP.Enabled, a.tokens, a.logouts
		d.Cluster = usecase.NewClusterService(cfg.Cluster.InstanceID, w.cluster.registry, w.cluster.leases)
	}

	d.AuthFailures = auth.NewFailureLimiter(cfg.Limits.AuthFailures, cfg.ProxyAuth.TrustedProxies.ClientAddr)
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
	unitScopes := usecase.NewUnitScopeService(r.unitScopes, in.unitLookup)

	// Without a units server the interfaces stay nil, not typed nil
	// pointers, so the AAO answers units_unavailable.
	var (
		aaoUnits usecase.AaoUnits
		snapshot usecase.UnitSnapshot
	)

	if in.unitFeed != nil {
		aaoUnits, snapshot = in.unitFeed, in.unitFeed
	}

	return httpdelivery.Deps{
		Groups:           usecase.NewGroupService(r.groups),
		Permissions:      usecase.NewPermissionService(r.groups, r.grants, r.users, r.userGrants),
		UserFunctions:    usecase.NewUserFunctionService(r.userFunctions, r.groups, r.sessions),
		Users:            usecase.NewUserService(r.users),
		Audit:            usecase.NewAuditService(r.audit),
		Missions:         s.missions,
		Logbook:          s.logbook,
		Tasks:            s.tasks,
		MissionUnits:     s.missionUnits,
		Patients:         s.patients,
		UHS:              usecase.NewUHSService(r.uhs, r.sessions),
		Transports:       usecase.NewTransportService(r.transports, s.patients),
		UnitScopes:       unitScopes,
		MissionTypes:     usecase.NewMissionTypeService(r.missionTypes),
		UnitTypes:        usecase.NewUnitTypeService(r.unitTypes, snapshot, unitScopes),
		AaoRules:         usecase.NewAaoRuleService(r.aaoRules),
		AaoSubstitutions: usecase.NewAaoSubstitutionService(r.aaoSubs),
		AaoSettings:      usecase.NewAaoSettingsService(r.aaoSettings),
		Aao: usecase.NewAaoService(usecase.AaoServiceDeps{
			Missions: r.missions, MissionTypes: r.missionTypes, MissionUnits: r.missionUnits,
			UnitTypes: r.unitTypes, Rules: r.aaoRules, Substitutions: r.aaoSubs, Settings: r.aaoSettings,
			Assigner: s.missionUnits, UnitScopes: r.unitScopes, Units: aaoUnits,
		}),
		MedicalCategories: usecase.NewMedicalCategoryService(r.medical),
		Sketches:          usecase.NewSketchService(r.sketches),
		TextBlocks:        usecase.NewTextBlockService(r.textBlocks),
		MissionTypeGroups: usecase.NewCatalogService(r.catalogs, domain.CatalogMissionTypeGroups),
		LogbookTypes:      usecase.NewCatalogService(r.catalogs, domain.CatalogLogbookTypes),
		FileTypes:         usecase.NewCatalogService(r.catalogs, domain.CatalogFileTypes),
		Scopes:            usecase.NewCatalogService(r.catalogs, domain.CatalogScopes),
		TransmissionWays:  usecase.NewCatalogService(r.catalogs, domain.CatalogTransmissionWays),
		MapStyles:         usecase.NewMapStyleService(r.mapStyles),
		WMTSLayers:        usecase.NewWMTSLayerService(r.wmtsLayers),
		MapSettings:       usecase.NewMapSettingsService(r.mapSettings),
		ScopeMapSettings:  usecase.NewScopeMapSettingsService(r.scopeMapSettings, r.mapSettings),
		ServiceURLs:       usecase.NewServiceURLsService(r.serviceURLs),
		Instances:         usecase.NewInstanceService(r.instances),
		Messages: usecase.NewMessageService(usecase.MessageDeps{
			Messages: r.messages, Tags: r.messageTags, Settings: r.messageSettings,
			Scopes: r.catalogs, Functions: r.userFunctions, Blobs: w.blobs,
		}),
		MessageTags:     usecase.NewMessageTagService(r.messageTags),
		MessageSettings: usecase.NewMessageSettingsService(r.messageSettings),
		MissionSettings: usecase.NewMissionSettingsService(r.missionSettings),
		Layouts:         usecase.NewLayoutService(r.layouts),
		ExportTemplates: usecase.NewExportTemplateService(r.templates, s.renderer),
		MissionExport:   s.export,
		Reports:         usecase.NewReportService(r.reports, w.blobs, s.export, r.users, r.missions),
		Workflows:       usecase.NewWorkflowService(r.workflows),
		WorkerInbox:     usecase.NewWorkerInboxService(postgres.NewInboxRepository(w.pool)),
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

	if w.cluster.leases != nil {
		if err := observability.RegisterLeases(reg, w.cfg.Cluster.InstanceID,
			[]string{usecase.LeaseUserSync, usecase.LeaseWorkflowDue}, w.cluster.leases.LeaseHolders); err != nil {
			return nil, err
		}
	}

	if w.replica != nil {
		w.caches = &observability.ReplicaCaches{}
		if err := observability.RegisterReplica(reg, w.replica.Status, w.caches); err != nil {
			return nil, err
		}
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
func newLogouts(in infra, sessions *postgres.SessionRepository) (*logout.Service, error) {
	cfg := in.cfg
	deps := logout.Deps{
		Origin: discoveryServiceName, Verifier: in.verifier, Store: postgres.NewLogoutRepository(in.pool),
		Sessions: sessions, Retention: cfg.Logout.Retention, Log: in.log,
	}

	var bus *logoutbus.Bus
	if cfg.Logout.AMQPURL != "" {
		bus = logoutbus.New(logoutbus.Options{
			URL: cfg.Logout.AMQPURL, Exchange: cfg.Logout.Exchange, Queue: cfg.Logout.Queue,
			Name: "tmd-api " + cfg.Cluster.InstanceID, Log: in.log,
		})
		deps.Broadcast = bus
	} else {
		in.log.Warn("AMQP_URL is not set: back-channel logouts and disabled users are not shared with the other services")
	}

	logouts := logout.New(deps)

	if err := loadLogouts(logouts); err != nil {
		return nil, err
	}

	in.start(logouts.Run)

	if bus != nil {
		in.start(func(ctx context.Context) { bus.Run(ctx, logouts.Receive) })
	}

	return logouts, nil
}

func loadLogouts(logouts *logout.Service) error {
	ctx, cancel := context.WithTimeout(context.Background(), logoutLoadTimeout)
	defer cancel()

	if err := logouts.Load(ctx); err != nil {
		return fmt.Errorf("provider logouts: %w", err)
	}

	return nil
}
