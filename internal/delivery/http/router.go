// Package http wires the gin router for the delivery layer.
package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"nilswitt.dev/tmd-kit/auth"
	"nilswitt.dev/tmd-kit/buildinfo"
	"nilswitt.dev/tmd-kit/health"
	"nilswitt.dev/tmd-kit/proxyauth"
	"nilswitt.dev/tmd-kit/screentoken"
	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/tokenhttp"

	"nilswitt.dev/tmd-api/internal/delivery/http/docs"
	"nilswitt.dev/tmd-api/internal/delivery/http/handler"
	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// ReplicaPath is where Deps.Replica is mounted.
const ReplicaPath = "/api/replica"

// Deps are the dependencies of the HTTP router.
type Deps struct {
	Logger *slog.Logger
	Auth   middleware.Authenticator
	// ProxyAuth accepts the client certificates a trusted proxy verified. Its
	// TrustedProxies are also the reverse proxies whose X-Forwarded-For is
	// trusted. Empty trusts none.
	ProxyAuth proxyauth.Config
	Identity  *usecase.IdentityService
	Groups    handler.GroupService
	// Permissions manages the permissions granted to groups and users
	// (admin only).
	Permissions handler.PermissionService
	// UserFunctions manages the user functions (admin only); required.
	UserFunctions handler.UserFunctionService
	Users         handler.UserService
	Audit         handler.AuditService
	Missions      handler.MissionService
	Logbook       handler.LogbookService
	Tasks         handler.TaskService
	// MissionUnits assigns the units of the units server to missions.
	MissionUnits handler.MissionUnitService
	// UnitScopes puts the units of the units server into mission scopes.
	UnitScopes handler.UnitScopeService
	// Patients manages the patients of missions; required.
	Patients handler.PatientService
	// UHS manages the UHS (Unfallhilfsstellen); required.
	UHS handler.UHSService
	// Transports handles the transport requests of UHS functions; required.
	Transports   handler.TransportService
	MissionTypes handler.MissionTypeService
	// UnitTypes, AaoRules, AaoSubstitutions and AaoSettings are the AAO's
	// catalogs; Aao proposes units for missions and assigns them. Required.
	UnitTypes        handler.UnitTypeService
	AaoRules         handler.AaoRuleService
	AaoSubstitutions handler.AaoSubstitutionService
	AaoSettings      handler.AaoSettingsService
	Aao              handler.AaoService
	// MedicalCategories manages the medical categories of patients; required.
	MedicalCategories handler.MedicalCategoryService
	// Sketches are the scopes' tactical sketches.
	Sketches handler.SketchService
	// TextBlocks are the texts the logbook's /block command inserts.
	TextBlocks handler.TextBlockService
	// MissionTypeGroups, LogbookTypes, FileTypes and Scopes (mission scopes)
	// manage the catalogs of these kinds.
	MissionTypeGroups handler.CatalogService
	LogbookTypes      handler.CatalogService
	FileTypes         handler.CatalogService
	Scopes            handler.CatalogService
	// TransmissionWays are the ways a message was transmitted besides the
	// chat, managed by admins.
	TransmissionWays handler.CatalogService
	// MapStyles manages the basemaps of the SPA's map widgets.
	MapStyles handler.MapStyleService
	// WMTSLayers manages the WMTS layers the SPA's maps offer as overlays.
	WMTSLayers handler.WMTSLayerService
	// MapSettings manages the defaults of the SPA's maps.
	MapSettings handler.MapSettingsService
	// ScopeMapSettings manages the map defaults of the session's scope.
	ScopeMapSettings handler.ScopeMapSettingsService
	// ServiceURLs manages the URLs of address-serv and the tile server,
	// which the SPA calls itself.
	ServiceURLs handler.ServiceURLsService
	// Instances manages the instances of the stack the SPA can connect to.
	Instances handler.InstanceService
	// InstanceStatus answers GET /api/instance; nil says that this instance
	// has no role.
	InstanceStatus handler.InstanceStatusFunc
	// OfflinePass issues offline passes at POST /auth/offline-pass; nil
	// leaves the route out.
	OfflinePass handler.OfflinePassIssuer
	// Screens manages the screens and authenticates them; nil leaves their
	// routes out and accepts no screen.
	Screens handler.ScreenService
	// ScreenKey serves the public key of the overlay tokens of screens, for
	// the tile server; nil leaves the route out.
	ScreenKey http.Handler
	// Replica serves the change log to other instances below ReplicaPath
	// and authenticates them itself (tmd-kit replica.NewHandler); nil
	// leaves the routes out. They are between instances, so not part of
	// the OpenAPI spec.
	Replica http.Handler
	// ReadOnly makes this a read-only cache (middleware.ReadOnlyInstance).
	ReadOnly bool
	// Messages, MessageTags and MessageSettings run the in-application
	// chat; required.
	Messages        handler.MessageService
	MessageTags     handler.MessageTagService
	MessageSettings handler.MessageSettingsService
	// MissionSettings manages the fields a new mission must have; required.
	MissionSettings handler.MissionSettingsService
	// Layouts manages the SPA's dashboard layouts and per-user preferences.
	Layouts handler.LayoutService
	// ExportTemplates manages the templates missions are printed with, and
	// MissionExport renders them.
	ExportTemplates handler.ExportTemplateService
	MissionExport   handler.MissionExportService
	// Reports manages the stored mission reports and their signed PDFs.
	Reports handler.ReportService
	// Workflows manages the workflows the API runs on its own (admin only).
	Workflows handler.WorkflowService
	// WorkerInbox shows the events the workers run the workflows of, and
	// dismisses or retries the failed ones.
	WorkerInbox handler.WorkerInboxService
	// BackupStatus reads the jobs of the go-backup-tool instances. Nil
	// answers an empty, disabled status.
	BackupStatus handler.BackupStatus
	// Units follows the units of a go-unit-mangement server. Nil answers
	// empty, disabled lists.
	Units handler.Units
	// Connections reports the connections to the configured external
	// services. Nil answers an empty list.
	Connections handler.Connections
	// BackupInstances manages the go-backup-tool instances. Nil leaves out
	// their routes.
	BackupInstances handler.BackupInstanceService
	// MaxUploadBytes limits the request body of a log entry or message with
	// files and of a signed report.
	MaxUploadBytes int64
	// AdminGroup is required for the admin endpoints (/api/v1/audit-log,
	// group permissions), for seeing every group, for changing the catalogs (mission type groups,
	// mission types, logbook types, file types, scopes), the map styles, the map
	// settings, the export templates and the workflows, and for seeing every
	// report. Empty denies them to everyone.
	AdminGroup     string
	AuthConfig     handler.AuthConfig
	Docs           *docs.Handler
	AllowedOrigins []string
	// MCPEnabled serves the read-only MCP tools at POST /api/v1/mcp.
	MCPEnabled bool
	// Tokens are the static API and MCP tokens. Nil leaves out the token
	// routes and accepts no static tokens.
	Tokens *Tokens
	// Logouts applies the provider's back-channel logout tokens at
	// POST /auth/backchannel-logout; nil leaves the route out.
	Logouts handler.BackchannelLogouts
	// Revocations closes the event streams whose access token a provider
	// logout revoked; nil closes none.
	Revocations handler.TokenRevocations
	// Build is reported by GET /api/version.
	Build buildinfo.Info
	// Status answers GET /api/status; required.
	Status *health.Status
	// Changes announces the entity types changed on GET /api/v1/events;
	// required.
	Changes *usecase.ChangeFeed
	// Shutdown is done when the server shuts down, ending the event streams,
	// which http.Server.Shutdown does not wait for; required.
	Shutdown context.Context //nolint:containedctx // lifetime of the event streams
	// Ready answers GET /ready; required.
	Ready *health.Readiness
	// Cluster reports the instances of the cluster on GET /api/v1/cluster
	// (admin only). Nil leaves the route out.
	Cluster handler.ClusterStatus
	// AuthFailures limits the credentials each client address can try; nil
	// does not.
	AuthFailures *auth.FailureLimiter
	// RateLimits limit the requests of each caller. Zero values disable them.
	RateLimits RateLimits
	// MaxEventStreams caps the event streams each principal may have open on
	// an instance. Zero leaves them unlimited.
	MaxEventStreams int
	// Metrics, if set, receives the HTTP request metrics.
	Metrics prometheus.Registerer
	// Timeouts bound reading the request body and writing the response, per
	// kind of route. Zero values disable the deadlines.
	Timeouts Timeouts
}

// Tokens are tmd-kit's static API and MCP tokens.
type Tokens struct {
	// Routes configures the token routes (tokenhttp) served under /api.
	// Routes.APITokens is required; Routes.MCPTokens is used only with
	// MCPEnabled.
	Routes tokenhttp.Options
	// Authenticator authenticates the tokens on requests: API tokens
	// anywhere but on the MCP endpoint, MCP tokens only there.
	Authenticator middleware.TokenAuthenticator
	// Owners resolves the subject of a caller managing tokens
	// (middleware.RequireLinkedSubject).
	Owners middleware.SubjectAuthenticator
}

// RateLimits are the per-caller request limits (see middleware.RateLimit).
type RateLimits struct {
	// Writes limits every request changing state under /api/v1.
	Writes middleware.RateLimit
	// Expensive additionally limits uploads, PDF exports and downloads, and
	// the mission search.
	Expensive middleware.RateLimit
}

// Timeouts are the deadlines of the routes, counted from when the handler
// starts (see middleware.Deadline). The event stream has none.
type Timeouts struct {
	// Request bounds the JSON routes.
	Request time.Duration
	// Transfer bounds the routes uploading or downloading files: log entries
	// with files, log file contents, signed reports and report PDFs.
	Transfer time.Duration
	// Export bounds the routes rendering a PDF with Gotenberg.
	Export time.Duration
}

// NewRouter builds the gin engine with all routes:
//
//	/api/...  application endpoints
//	/auth/... auth helpers for the SPA
//	/docs/... OpenAPI spec
func NewRouter(d Deps) (*gin.Engine, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}

	r, err := newEngine(d)
	if err != nil {
		return nil, err
	}

	proxyAuth, err := proxyauth.New(d.ProxyAuth, d.AllowedOrigins)
	if err != nil {
		return nil, fmt.Errorf("configuring proxy authentication: %w", err)
	}

	var static middleware.TokenAuthenticator
	if d.Tokens != nil {
		static = d.Tokens.Authenticator
	}

	var screens middleware.ScreenAuthenticator
	if d.Screens != nil {
		screens = d.Screens
	}

	authn := d.AuthFailures.Wrap(middleware.Authenticate(d.Auth, proxyAuth, static, screens))
	mw := newRouteMiddleware(d)

	health.Register(r, d.Ready, d.Status)

	api := r.Group("/api")
	registerPublic(api, d)
	registerEvents(api, d, proxyAuth, screens)
	registerScreens(api, d)
	registerReplica(r, d, mw)

	if d.MCPEnabled {
		registerMCP(api, d, d.AuthFailures.Wrap(middleware.AuthenticateMCP(d.Auth, proxyAuth, static)), mw)
	}

	if d.Tokens != nil {
		registerTokens(r, d, authn)
	}

	v1 := api.Group("/v1", authn, middleware.Permissions(d.Identity),
		middleware.OnlyWrites(middleware.RateLimiter(d.RateLimits.Writes)))
	newV1Routes(v1, d, mw).register()

	registerAuth(r.Group("/auth"), d, authn)

	r.GET("/docs", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, docs.SpecPath) })
	r.GET("/docs/*filepath", d.Docs.Serve)

	r.NoRoute(func(c *gin.Context) { problem.Write(c, http.StatusNotFound, "") })
	r.NoMethod(func(c *gin.Context) { problem.Write(c, http.StatusMethodNotAllowed, "") })

	return r, nil
}

// validate reports the dependencies NewRouter cannot do without.
func (d Deps) validate() error {
	var missing []error

	for name, set := range map[string]bool{
		"identity service":      d.Identity != nil,
		"user function service": d.UserFunctions != nil,
		"docs handler":          d.Docs != nil,
		"readiness":             d.Ready != nil,
		"status":                d.Status != nil,
		"change feed":           d.Changes != nil,
		"shutdown context":      d.Shutdown != nil,
		"token services":        d.Tokens == nil || (d.Tokens.Routes.APITokens != nil && d.Tokens.Authenticator != nil && d.Tokens.Owners != nil),
	} {
		if !set {
			missing = append(missing, fmt.Errorf("%s is required", name))
		}
	}

	return errors.Join(missing...)
}

// newEngine returns the engine with the global middleware: request IDs,
// recovery, logging, metrics, the request deadline and CORS.
func newEngine(d Deps) (*gin.Engine, error) {
	r := gin.New()
	// Do not trust X-Forwarded-For unless proxies are configured explicitly.
	var proxies []string
	if len(d.ProxyAuth.TrustedProxies) > 0 {
		proxies = d.ProxyAuth.TrustedProxies.Strings()
	}

	if err := r.SetTrustedProxies(proxies); err != nil {
		return nil, fmt.Errorf("setting trusted proxies: %w", err)
	}

	r.HandleMethodNotAllowed = true
	// Match routes on the escaped path so that path parameters may contain
	// encoded slashes (group DNs); parameter values are still unescaped.
	r.UseRawPath = true
	r.UnescapePathValues = true

	r.Use(middleware.RequestID(), middleware.Recovery(d.Logger), middleware.Logger(d.Logger))

	if d.Metrics != nil {
		metrics, err := middleware.Metrics(d.Metrics)
		if err != nil {
			return nil, err
		}

		r.Use(metrics)
	}

	r.Use(middleware.Deadline(d.Timeouts.Request))

	if len(d.AllowedOrigins) > 0 {
		r.Use(middleware.CORS(d.AllowedOrigins))
	}

	// After CORS, so the SPA can read the refusal.
	if d.ReadOnly {
		r.Use(middleware.ReadOnlyInstance())
	}

	return r, nil
}

// routeMiddleware is the middleware single routes add.
type routeMiddleware struct {
	// expensive is the tighter rate limit of uploads, exports and downloads.
	expensive gin.HandlerFunc
	// transfer and export are the longer deadlines of file transfers and PDF
	// exports.
	transfer, export gin.HandlerFunc
	// ifMatch makes writes replacing, patching or deleting an entity honour
	// If-Match.
	ifMatch gin.HandlerFunc
}

func newRouteMiddleware(d Deps) routeMiddleware {
	return routeMiddleware{
		expensive: middleware.RateLimiter(d.RateLimits.Expensive),
		transfer:  middleware.Deadline(d.Timeouts.Transfer),
		export:    middleware.Deadline(d.Timeouts.Export),
		ifMatch:   middleware.IfMatch("id"),
	}
}

// registerPublic adds the unauthenticated /api routes. The probes and
// /api/status come from tmd-kit's health.Register.
func registerPublic(api *gin.RouterGroup, d Deps) {
	api.GET("/version", handler.NewVersion(d.Build))

	status := d.InstanceStatus
	if status == nil {
		status = func(context.Context) (domain.InstanceStatus, error) { return domain.InstanceStatus{}, nil }
	}

	api.GET("/instance", handler.NewInstanceStatus(status))
}

// registerReplica mounts the change log. Its answers wait for changes, and
// may be large on a slow link, so they get the deadline of file transfers.
func registerReplica(r *gin.Engine, d Deps, mw routeMiddleware) {
	if d.Replica == nil {
		return
	}

	r.GET(ReplicaPath+"/*path", mw.transfer, gin.WrapH(http.StripPrefix(ReplicaPath, d.Replica)))
}

// registerEvents adds the event stream, which authenticates itself: browsers
// cannot send the Authorization header on a WebSocket.
func registerEvents(api *gin.RouterGroup, d Deps, proxyAuth proxyauth.Authenticator, screens middleware.ScreenAuthenticator) {
	events := handler.NewEventsHandler(d.Shutdown, handler.EventsDeps{
		Auth: d.Auth, Proxy: proxyAuth, Screens: screens, Sessions: d.Identity, Feed: d.Changes,
		Origins: d.AllowedOrigins, Failures: d.AuthFailures, Log: d.Logger,
	})
	api.GET("/v1/events", events.LimitStreams(d.MaxEventStreams).CloseRevoked(d.Revocations).Serve)
}

// screenRegistrations limits what anyone can store without a sign-in, per
// client address. A wall of screens starting behind one address fits.
var screenRegistrations = middleware.RateLimit{PerMinute: 10, Burst: 20}

// registerScreens adds the route a screen registers itself at. The others
// are in v1Routes.
func registerScreens(api *gin.RouterGroup, d Deps) {
	if d.Screens != nil {
		api.POST("/v1/screens/register", middleware.RateLimiter(screenRegistrations), handler.NewScreensHandler(d.Screens).Register)
	}
}

// registerTokens adds tmd-kit's token routes: /api/tokens,
// /api/mcp-tokens (with MCP) and /api/service-accounts. The API has no
// service accounts, so their routes answer 404 to the admin group.
func registerTokens(r *gin.Engine, d Deps, authn gin.HandlerFunc) {
	opts := d.Tokens.Routes
	if !d.MCPEnabled {
		opts.MCPTokens = nil
	}

	opts.AdminGroup, opts.Log = d.AdminGroup, d.Logger
	opts.ServiceAccount = func(context.Context, string) error {
		return fmt.Errorf("%w: the API has no service accounts", tokens.ErrNotFound)
	}

	tokenhttp.Register(r.Group("", authn, middleware.OnlyWrites(middleware.RateLimiter(d.RateLimits.Writes)),
		middleware.RequireLinkedSubject(d.Tokens.Owners)), opts)
}

// registerMCP adds the MCP tools. MCP requests are all POSTs, reads
// included, so they get the expensive limit rather than the write limit of
// the v1 group.
func registerMCP(api *gin.RouterGroup, d Deps, authn gin.HandlerFunc, mw routeMiddleware) {
	mcpH := handler.NewMCPHandler(handler.MCPDeps{
		Missions: d.Missions, Logbook: d.Logbook, Tasks: d.Tasks,
		MissionUnits: d.MissionUnits, Units: d.Units, Patients: d.Patients, Aao: d.Aao, Build: d.Build,
	})
	api.POST("/v1/mcp", authn, middleware.Permissions(d.Identity), mw.expensive, gin.WrapH(mcpH))
}

// registerAuth adds the /auth helpers of the SPA.
func registerAuth(g *gin.RouterGroup, d Deps, authn gin.HandlerFunc) {
	authH := handler.NewAuthHandler(d.AuthConfig)
	g.GET("/config", authH.Config)
	g.GET("/me", authn, authH.Me)

	if d.ScreenKey != nil {
		g.GET(strings.TrimPrefix(screentoken.KeyPath, "/auth"), gin.WrapH(d.ScreenKey))
	}

	if d.OfflinePass != nil {
		g.POST("/offline-pass", authn, handler.NewOfflinePass(d.OfflinePass))
	}

	if d.Logouts != nil {
		// Not rate limited: the provider is its only caller, and a burst of
		// sign-outs must not be dropped.
		g.POST("/backchannel-logout", handler.NewBackchannelLogoutHandler(d.Logouts).Logout)
	}
}

// requireAdmin restricts a route group to members of adminGroup, or denies it
// entirely when no admin group is configured.
func requireAdmin(adminGroup string) gin.HandlerFunc {
	if adminGroup == "" {
		return middleware.DenyAll("no admin group configured")
	}

	return middleware.RequireGroup(adminGroup)
}
