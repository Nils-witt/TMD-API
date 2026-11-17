// Package http wires the gin router for the delivery layer.
package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/nils-witt/universal-go-api/internal/buildinfo"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Deps are the dependencies of the HTTP router.
type Deps struct {
	Logger *slog.Logger
	Auth   middleware.Authenticator
	// ProxyAuthHeader is the header carrying the client certificate subject DN
	// set by the reverse proxy. Empty disables proxy authentication. It is
	// honoured only on requests coming from TrustedProxies.
	ProxyAuthHeader string
	Identity        *usecase.IdentityService
	Groups          handler.GroupService
	// Permissions manages the permissions granted to groups (admin only).
	Permissions handler.PermissionService
	Users       handler.UserService
	Audit       handler.AuditService
	Missions    handler.MissionService
	Logbook     handler.LogbookService
	Tasks       handler.TaskService
	// MissionUnits assigns the units of the units server to missions.
	MissionUnits handler.MissionUnitService
	// UnitScopes puts the units of the units server into mission scopes.
	UnitScopes handler.UnitScopeService
	// Patients manages the patients of missions; required.
	Patients     handler.PatientService
	MissionTypes handler.MissionTypeService
	// MissionTypeGroups, LogbookTypes, FileTypes and Scopes (mission scopes)
	// manage the catalogs of these kinds.
	MissionTypeGroups handler.CatalogService
	LogbookTypes      handler.CatalogService
	FileTypes         handler.CatalogService
	Scopes            handler.CatalogService
	// MapStyles manages the basemaps of the SPA's map widgets.
	MapStyles handler.MapStyleService
	// MapSettings manages the defaults of the SPA's maps.
	MapSettings handler.MapSettingsService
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
	// Overlays proxies the maps of a tile server. Nil answers an empty,
	// disabled overlay list.
	Overlays handler.Overlays
	// OverlayAccess grants callers besides the admin group access to
	// overlays; required.
	OverlayAccess handler.OverlayAccessService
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
	// MaxUploadBytes limits the request body of a log entry with files and of
	// a signed report.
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
	// MCPTokens manages the static MCP tokens and authenticates them on
	// POST /api/v1/mcp. Used only with MCPEnabled; nil leaves out the token
	// routes and accepts no static tokens.
	MCPTokens MCPTokens
	// Build is reported by GET /api/version.
	Build buildinfo.Info
	// Changes announces the entity types changed on GET /api/v1/events.
	Changes *usecase.ChangeFeed
	// Shutdown is done when the server shuts down, ending the event streams,
	// which http.Server.Shutdown does not wait for.
	Shutdown context.Context //nolint:containedctx // lifetime of the event streams
	// Ready answers GET /api/ready. Nil answers ready always.
	Ready *handler.Readiness
	// Cluster reports the instances of the cluster on GET /api/v1/cluster
	// (admin only). Nil leaves the route out.
	Cluster handler.ClusterStatus
	// TrustedProxies are the reverse proxies whose X-Forwarded-For and
	// ProxyAuthHeader are trusted. Empty trusts none.
	TrustedProxies []string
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
	// Address suggests addresses from an address directory. Nil leaves
	// /api/v1/address/* unregistered, so they answer 404 and the SPA offers
	// no suggestions.
	Address handler.AddressLookup
}

// MCPTokens manages and authenticates the static MCP tokens.
type MCPTokens interface {
	handler.MCPTokenService
	middleware.MCPTokenAuthenticator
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
//	/docs/... OpenAPI spec and Swagger UI
func NewRouter(d Deps) (*gin.Engine, error) {
	// Without it, the overlay routes could not tell who may see an overlay.
	if d.OverlayAccess == nil {
		return nil, errors.New("overlay access service is required")
	}
	r := gin.New()
	// Do not trust X-Forwarded-For unless proxies are configured explicitly.
	var proxies []string
	if len(d.TrustedProxies) > 0 {
		proxies = d.TrustedProxies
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
	// Expensive routes get a longer deadline and a tighter rate limit.
	expensive := middleware.RateLimiter(d.RateLimits.Expensive)
	transfer := middleware.Deadline(d.Timeouts.Transfer)
	export := middleware.Deadline(d.Timeouts.Export)
	// Writes replacing, patching or deleting an entity honour If-Match.
	ifMatch := middleware.IfMatch("id")
	if len(d.AllowedOrigins) > 0 {
		r.Use(middleware.CORS(d.AllowedOrigins))
	}

	proxyAuth, err := middleware.NewProxyAuth(d.ProxyAuthHeader, d.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("configuring proxy authentication: %w", err)
	}
	authn := middleware.Authenticate(d.Auth, proxyAuth)

	api := r.Group("/api")
	api.GET("/health", handler.Health)
	api.GET("/version", handler.NewVersion(d.Build))
	if d.Ready == nil {
		d.Ready = handler.NewReadiness("")
	}
	api.GET("/ready", d.Ready.Serve)
	if d.Changes == nil {
		d.Changes = usecase.NewChangeFeed() // announces nothing
	}
	if d.Shutdown == nil {
		d.Shutdown = context.Background()
	}
	// The event stream authenticates itself: browsers cannot send the
	// Authorization header on a WebSocket.
	api.GET("/v1/events", handler.NewEventsHandler(d.Shutdown, d.Auth, proxyAuth, d.Changes, d.AllowedOrigins, d.Logger).
		LimitStreams(d.MaxEventStreams).Serve)
	if d.MCPEnabled {
		// MCP requests are all POSTs, reads included, so they get the
		// expensive limit rather than the write limit of the v1 group.
		mcpH := handler.NewMCPHandler(handler.MCPDeps{
			Missions: d.Missions, Logbook: d.Logbook, Tasks: d.Tasks,
			MissionUnits: d.MissionUnits, Units: d.Units, Patients: d.Patients, Build: d.Build,
		})
		mcpAuthn := authn
		if d.MCPTokens != nil {
			// Static MCP tokens are accepted here and nowhere else.
			mcpAuthn = middleware.AuthenticateMCP(d.Auth, proxyAuth, d.MCPTokens)
		}
		api.POST("/v1/mcp", mcpAuthn, middleware.Permissions(d.Identity), expensive, gin.WrapH(mcpH))
	}
	v1 := api.Group("/v1", authn, middleware.Permissions(d.Identity),
		middleware.OnlyWrites(middleware.RateLimiter(d.RateLimits.Writes)))
	v1.GET("/whoami", handler.NewWhoAmIHandler(d.Identity).Get)

	admin := v1.Group("", requireAdmin(d.AdminGroup))
	if d.MCPEnabled && d.MCPTokens != nil {
		// Static MCP tokens: callers manage their own, the admin group
		// every user's. Managing them needs a real login, as these routes
		// do not accept the tokens themselves.
		tokensH := handler.NewMCPTokensHandler(d.MCPTokens)
		v1.GET("/me/mcp-tokens", tokensH.ListOwn)
		v1.POST("/me/mcp-tokens", tokensH.Create)
		v1.GET("/me/mcp-tokens/scopes", tokensH.Scopes)
		v1.GET("/me/mcp-tokens/:id", tokensH.GetOwn)
		v1.DELETE("/me/mcp-tokens/:id", ifMatch, tokensH.RevokeOwn)
		admin.GET("/mcp-tokens", tokensH.List)
		admin.GET("/mcp-tokens/:id", tokensH.Get)
		admin.DELETE("/mcp-tokens/:id", ifMatch, tokensH.Revoke)
	}
	// Users are readable by every caller, so report creators can name the
	// users signing a report.
	usersH := handler.NewUsersHandler(d.Users)
	v1.GET("/users", usersH.List)
	v1.GET("/users/:id", usersH.Get)
	// Groups: callers see the groups they are a member of, the admin group
	// every group (checked by the use case).
	groupsH := handler.NewGroupsHandler(d.Groups, d.Identity)
	v1.GET("/groups", groupsH.List)
	v1.GET("/groups/:id/members", groupsH.Members)
	admin.GET("/audit-log", handler.NewAuditHandler(d.Audit).List)

	// Permissions granted to groups, managed by the admin group. The admin
	// group itself holds every permission.
	permsH := handler.NewPermissionsHandler(d.Permissions)
	admin.GET("/permissions", permsH.Catalog)
	admin.GET("/groups/:id/permissions", permsH.Get)
	admin.PUT("/groups/:id/permissions", permsH.Replace)

	missionsH := handler.NewMissionsHandler(d.Missions)
	v1.GET("/missions", missionsH.List)
	v1.GET("/missions/search", expensive, missionsH.Search)
	v1.POST("/missions", missionsH.Create)
	v1.GET("/missions/:id", missionsH.Get)
	v1.PUT("/missions/:id", ifMatch, missionsH.Replace)
	v1.PATCH("/missions/:id", ifMatch, missionsH.Patch)
	v1.DELETE("/missions/:id", ifMatch, missionsH.Delete)

	// Log entries and files are immutable: no PUT, PATCH or DELETE, only
	// revocation.
	logbookH := handler.NewLogbookHandler(d.Logbook, d.MaxUploadBytes)
	v1.GET("/log-entries", logbookH.ListEntries)
	v1.POST("/log-entries", transfer, expensive, logbookH.CreateEntry)
	v1.GET("/log-entries/:id", logbookH.GetEntry)
	v1.POST("/log-entries/:id/revoke", logbookH.RevokeEntry)
	v1.GET("/log-files", logbookH.ListFiles)
	v1.GET("/log-files/:id", logbookH.GetFile)
	v1.GET("/log-files/:id/content", transfer, logbookH.FileContent)
	v1.POST("/log-files/:id/revoke", logbookH.RevokeFile)
	v1.PUT("/log-files/:id/pin", logbookH.PinFile)
	v1.DELETE("/log-files/:id/pin", logbookH.PinFile)

	// Tasks are never deleted: no DELETE, archiving instead.
	tasksH := handler.NewTasksHandler(d.Tasks)
	v1.GET("/tasks", tasksH.List)
	v1.POST("/tasks", tasksH.Create)
	v1.GET("/tasks/:id", tasksH.Get)
	v1.PUT("/tasks/:id", ifMatch, tasksH.Replace)
	v1.PATCH("/tasks/:id", ifMatch, tasksH.Patch)
	v1.POST("/tasks/:id/done", tasksH.MarkDone)
	v1.DELETE("/tasks/:id/done", tasksH.UnmarkDone)
	v1.POST("/tasks/:id/archive", tasksH.Archive)
	v1.DELETE("/tasks/:id/archive", tasksH.Unarchive)

	missionUnitsH := handler.NewMissionUnitsHandler(d.MissionUnits)
	v1.GET("/mission-units", missionUnitsH.List)
	v1.POST("/mission-units", missionUnitsH.Create)
	v1.GET("/mission-units/:id", missionUnitsH.Get)
	v1.POST("/mission-units/:id/release", missionUnitsH.Release)

	// Patients need their own permissions (checked by the use case).
	patientsH := handler.NewPatientsHandler(d.Patients)
	v1.GET("/patients", patientsH.List)
	v1.POST("/patients", patientsH.Create)
	v1.GET("/patients/:id", patientsH.Get)
	v1.PATCH("/patients/:id", ifMatch, patientsH.Patch)
	v1.DELETE("/patients/:id", ifMatch, patientsH.Delete)
	v1.POST("/patients/:id/missions", patientsH.Link)
	v1.DELETE("/patients/:id/missions/:mission", patientsH.Unlink)

	unitScopesH := handler.NewUnitScopesHandler(d.UnitScopes)
	v1.GET("/unit-scopes", unitScopesH.List)
	v1.PUT("/unit-scopes/:unit_id", unitScopesH.Put)

	// Catalogs: readable by every caller, changeable by the admin group.
	typesH := handler.NewMissionTypesHandler(d.MissionTypes)
	v1.GET("/mission-types", typesH.List)
	v1.GET("/mission-types/:id", typesH.Get)
	admin.POST("/mission-types", typesH.Create)
	admin.PUT("/mission-types/:id", ifMatch, typesH.Replace)
	admin.PATCH("/mission-types/:id", ifMatch, typesH.Patch)
	admin.DELETE("/mission-types/:id", ifMatch, typesH.Delete)
	for path, svc := range map[string]handler.CatalogService{
		"/mission-type-groups": d.MissionTypeGroups,
		"/logbook-types":       d.LogbookTypes,
		"/file-types":          d.FileTypes,
		"/scopes":              d.Scopes,
	} {
		h := handler.NewCatalogHandler(svc, "/api/v1"+path)
		v1.GET(path, h.List)
		v1.GET(path+"/:id", h.Get)
		admin.POST(path, h.Create)
		admin.PUT(path+"/:id", ifMatch, h.Replace)
		admin.PATCH(path+"/:id", ifMatch, h.Patch)
		admin.DELETE(path+"/:id", ifMatch, h.Delete)
	}

	// Map styles: readable by every caller, changeable by the admin group.
	stylesH := handler.NewMapStylesHandler(d.MapStyles)
	v1.GET("/map-styles", stylesH.List)
	v1.GET("/map-styles/:id", stylesH.Get)
	admin.POST("/map-styles", stylesH.Create)
	admin.PUT("/map-styles/:id", ifMatch, stylesH.Replace)
	admin.PATCH("/map-styles/:id", ifMatch, stylesH.Patch)
	admin.DELETE("/map-styles/:id", ifMatch, stylesH.Delete)

	// Map settings: readable by every caller, changeable by the admin group.
	mapSettingsH := handler.NewMapSettingsHandler(d.MapSettings)
	v1.GET("/map-settings", mapSettingsH.Get)
	admin.PUT("/map-settings", mapSettingsH.Replace)
	admin.PATCH("/map-settings", mapSettingsH.Patch)

	// Layouts: global ones readable by every caller and changeable by the
	// admin group (checked by the use case), user ones by their owner only.
	layoutsH := handler.NewLayoutsHandler(d.Layouts, d.Identity)
	v1.GET("/layouts", layoutsH.List)
	v1.POST("/layouts", layoutsH.Create)
	v1.GET("/layouts/:id", layoutsH.Get)
	v1.PUT("/layouts/:id", ifMatch, layoutsH.Replace)
	v1.PATCH("/layouts/:id", ifMatch, layoutsH.Patch)
	v1.DELETE("/layouts/:id", ifMatch, layoutsH.Delete)
	v1.GET("/me/preferences", layoutsH.Preferences)
	v1.PUT("/me/preferences", layoutsH.ReplacePreferences)
	v1.PATCH("/me/preferences", layoutsH.PatchPreferences)

	// Export templates: readable by every caller, changeable and previewed by
	// the admin group. Any caller prints a mission with one.
	templatesH := handler.NewExportTemplatesHandler(d.ExportTemplates, d.MissionExport)
	v1.GET("/export-templates", templatesH.List)
	v1.GET("/export-templates/:id", templatesH.Get)
	admin.POST("/export-templates", templatesH.Create)
	admin.POST("/export-templates/preview", export, expensive, templatesH.Preview)
	admin.PUT("/export-templates/:id", ifMatch, templatesH.Replace)
	admin.PATCH("/export-templates/:id", ifMatch, templatesH.Patch)
	admin.DELETE("/export-templates/:id", ifMatch, templatesH.Delete)
	v1.POST("/missions/:id/intermediate-report", export, expensive, templatesH.IntermediateReport)

	// Workflows: read and changed by the admin group only.
	workflowsH := handler.NewWorkflowsHandler(d.Workflows)
	admin.GET("/workflows", workflowsH.List)
	admin.GET("/workflows/catalog", workflowsH.Catalog)
	admin.GET("/workflows/:id", workflowsH.Get)
	admin.POST("/workflows", workflowsH.Create)
	admin.PUT("/workflows/:id", ifMatch, workflowsH.Replace)
	admin.PATCH("/workflows/:id", ifMatch, workflowsH.Patch)
	admin.DELETE("/workflows/:id", ifMatch, workflowsH.Delete)

	// Reports are never deleted and their content never changes: no PATCH or
	// DELETE. Callers see the reports they created, sign or that are shared
	// with them or their groups, the admin group every report (checked by the
	// use case). The creator or an admin changes the shares.
	reportsH := handler.NewReportsHandler(d.Reports, d.Identity, d.MaxUploadBytes)
	v1.GET("/reports", reportsH.List)
	v1.POST("/reports", export, expensive, reportsH.Create)
	v1.GET("/reports/:id", reportsH.Get)
	v1.POST("/reports/:id/signed", transfer, expensive, reportsH.Sign)
	v1.PUT("/reports/:id/shares", reportsH.Share)
	v1.GET("/reports/:id/pdf", transfer, expensive, reportsH.PDF)
	v1.GET("/reports/:id/signed-pdf", transfer, expensive, reportsH.SignedPDF)

	// Overlays are hidden from everyone but the admin group until it grants
	// others access (checked by the handler).
	overlaysH := handler.NewOverlaysHandler(d.Overlays, d.OverlayAccess, d.Identity)
	v1.GET("/overlays", overlaysH.List)
	v1.GET("/overlays/:id/bounds", overlaysH.Bounds)
	v1.GET("/overlays/:id/tiles/:z/:x/:y", overlaysH.Tile)
	overlayAccessH := handler.NewOverlayAccessHandler(d.OverlayAccess)
	admin.GET("/overlay-access", overlayAccessH.List)
	admin.PUT("/overlay-access/:id", overlayAccessH.Replace)
	admin.DELETE("/overlay-access/:id", overlayAccessH.Delete)

	v1.GET("/backup-status", handler.NewBackupStatusHandler(d.BackupStatus).Get)
	unitsH := handler.NewUnitsHandler(d.Units)
	v1.GET("/units", unitsH.List)
	v1.GET("/units/status-changes", unitsH.StatusChanges)
	v1.POST("/units/:id/requests/:code/acknowledge", unitsH.Acknowledge)
	v1.GET("/connections", handler.NewConnectionsHandler(d.Connections).List)
	if d.BackupInstances != nil {
		backupH := handler.NewBackupInstancesHandler(d.BackupInstances)
		admin.GET("/backup-instances", backupH.List)
		admin.GET("/backup-instances/:id", backupH.Get)
		admin.POST("/backup-instances", backupH.Create)
		admin.PATCH("/backup-instances/:id", ifMatch, backupH.Patch)
		admin.DELETE("/backup-instances/:id", ifMatch, backupH.Delete)
	}

	if d.Cluster != nil {
		admin.GET("/cluster", handler.NewClusterHandler(d.Cluster).Get)
	}

	if d.Address != nil {
		addressH := handler.NewAddressHandler(d.Address)
		v1.GET("/address/streets", addressH.Streets)
		v1.GET("/address/house-numbers", addressH.HouseNumbers)
		v1.GET("/address/cities", addressH.Cities)
		v1.GET("/address/districts", addressH.Districts)
		v1.GET("/address/reverse", addressH.Reverse)
		v1.GET("/address/geo-objects", addressH.GeoObjects)
	}

	authH := handler.NewAuthHandler(d.AuthConfig)
	auth := r.Group("/auth")
	auth.GET("/config", authH.Config)
	auth.GET("/me", authn, authH.Me)

	r.GET("/docs", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/docs/") })
	r.GET("/docs/*filepath", d.Docs.Serve)

	r.NoRoute(func(c *gin.Context) { problem.Write(c, http.StatusNotFound, "") })
	r.NoMethod(func(c *gin.Context) { problem.Write(c, http.StatusMethodNotAllowed, "") })

	return r, nil
}

// requireAdmin restricts a route group to members of adminGroup, or denies it
// entirely when no admin group is configured.
func requireAdmin(adminGroup string) gin.HandlerFunc {
	if adminGroup == "" {
		return middleware.DenyAll("no admin group configured")
	}
	return middleware.RequireGroup(adminGroup)
}
