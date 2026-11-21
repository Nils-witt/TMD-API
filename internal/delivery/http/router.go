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
	"github.com/nils-witt/universal-go-api/internal/domain"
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
	// MedicalCategories manages the medical categories of patients; required.
	MedicalCategories handler.MedicalCategoryService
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
	// MapSettings manages the defaults of the SPA's maps.
	MapSettings handler.MapSettingsService
	// Messages, MessageTags and MessageSettings run the in-application
	// chat; required.
	Messages        handler.MessageService
	MessageTags     handler.MessageTagService
	MessageSettings handler.MessageSettingsService
	// ImapAccounts, InboundEmails and FunctionEmailAddresses import mail as
	// messages (imap.manage). Nil leaves out their routes.
	ImapAccounts           handler.ImapAccountService
	InboundEmails          handler.InboundEmailService
	FunctionEmailAddresses handler.FunctionEmailAddressService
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
	api.GET("/v1/events", handler.NewEventsHandler(d.Shutdown, d.Auth, proxyAuth, d.Identity, d.Changes, d.AllowedOrigins, d.Logger).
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

	// Access management (user functions, granting permissions) stays with
	// the admin group: whoever holds it can grant themselves anything.
	admin := v1.Group("", requireAdmin(d.AdminGroup))
	// need restricts a route to callers holding the permission name.
	need := middleware.RequirePermission

	// Sessions: a signed-in user works as one user function in one mission
	// scope; the client sends the session's ID in middleware.SessionHeader.
	sessionsH := handler.NewSessionsHandler(d.Identity, d.Scopes)
	v1.GET("/me/functions", sessionsH.Choices)
	v1.GET("/me/sessions", sessionsH.ListOwn)
	v1.POST("/sessions", sessionsH.Start)
	v1.PATCH("/sessions/current", sessionsH.Switch)
	v1.GET("/sessions/current/scope", sessionsH.ScopeSessions)
	v1.DELETE("/sessions/:id", sessionsH.End)
	v1.GET("/sessions", need(domain.PermissionSessionsView), sessionsH.List)

	if d.UserFunctions == nil {
		return nil, errors.New("user function service is required")
	}
	functionsH := handler.NewUserFunctionsHandler(d.UserFunctions)
	admin.GET("/user-functions", functionsH.List)
	admin.POST("/user-functions", functionsH.Create)
	admin.GET("/user-functions/:id", functionsH.Get)
	admin.PATCH("/user-functions/:id", ifMatch, functionsH.Patch)
	admin.DELETE("/user-functions/:id", ifMatch, functionsH.Delete)
	admin.PUT("/user-functions/:id/permissions", functionsH.ReplacePermissions)
	admin.PUT("/user-functions/:id/groups", functionsH.ReplaceGroups)
	admin.PUT("/user-functions/:id/views", functionsH.ReplaceViews)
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
		manage := need(domain.PermissionMCPTokensManage)
		v1.GET("/mcp-tokens", manage, tokensH.List)
		v1.GET("/mcp-tokens/:id", manage, tokensH.Get)
		v1.DELETE("/mcp-tokens/:id", manage, ifMatch, tokensH.Revoke)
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
	v1.GET("/audit-log", need(domain.PermissionAuditView), handler.NewAuditHandler(d.Audit).List)

	// The permission catalog is readable by every caller, so the SPA can
	// name missing permissions. Granting them is for the admin group, which
	// itself holds every personal permission.
	permsH := handler.NewPermissionsHandler(d.Permissions)
	v1.GET("/permissions", permsH.Catalog)
	admin.GET("/groups/:id/permissions", permsH.Get)
	admin.PUT("/groups/:id/permissions", permsH.Replace)
	admin.GET("/users/:id/permissions", permsH.GetUser)
	admin.PUT("/users/:id/permissions", permsH.ReplaceUser)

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

	// Missions with everything belonging to them, patients and units need
	// functional permissions and are limited to the session's scope
	// (checked by the use cases).
	patientsH := handler.NewPatientsHandler(d.Patients)
	v1.GET("/patients", patientsH.List)
	v1.POST("/patients", patientsH.Create)
	v1.GET("/patients/:id", patientsH.Get)
	v1.PATCH("/patients/:id", ifMatch, patientsH.Patch)
	v1.DELETE("/patients/:id", ifMatch, patientsH.Delete)
	v1.POST("/patients/:id/missions", patientsH.Link)
	v1.DELETE("/patients/:id/missions/:mission", patientsH.Unlink)
	v1.PUT("/patients/:id/uhs", patientsH.AssignUHS)
	v1.DELETE("/patients/:id/uhs", patientsH.ReleaseUHS)
	v1.POST("/patients/:id/uhs/arrival", patientsH.ArriveUHS)
	v1.POST("/patients/:id/uhs/checkout", patientsH.CheckoutUHS)
	v1.GET("/patients/:id/uhs-history", patientsH.Stays)

	// Transport requests: patients.* (checked by the use case); the
	// destination's If-Match names the mission.
	transportsH := handler.NewTransportsHandler(d.Transports)
	v1.POST("/patients/:id/transport", transportsH.Request)
	v1.GET("/patients/:id/transport", transportsH.Latest)
	v1.PATCH("/missions/:id/destination", ifMatch, transportsH.PatchDestination)

	// UHS: the session scope's readable by every caller, all and changes
	// with uhs.manage (checked by the use case).
	uhsH := handler.NewUHSHandler(d.UHS)
	v1.GET("/uhs", uhsH.List)
	v1.GET("/uhs/:id", uhsH.Get)
	v1.POST("/uhs", uhsH.Create)
	v1.PATCH("/uhs/:id", ifMatch, uhsH.Patch)
	v1.DELETE("/uhs/:id", ifMatch, uhsH.Delete)
	// Counts only; patients.view (checked by the use case).
	v1.GET("/uhs-statistics", uhsH.Statistics)

	unitScopesH := handler.NewUnitScopesHandler(d.UnitScopes)
	v1.GET("/unit-scopes", unitScopesH.List)
	v1.PUT("/unit-scopes/:unit_id", unitScopesH.Put)

	// Catalogs: readable by every caller, changeable with catalogs.manage
	// (scopes.manage for the mission scopes).
	catalogs := need(domain.PermissionCatalogsManage)
	typesH := handler.NewMissionTypesHandler(d.MissionTypes)
	v1.GET("/mission-types", typesH.List)
	v1.GET("/mission-types/:id", typesH.Get)
	v1.POST("/mission-types", catalogs, typesH.Create)
	v1.PUT("/mission-types/:id", catalogs, ifMatch, typesH.Replace)
	v1.PATCH("/mission-types/:id", catalogs, ifMatch, typesH.Patch)
	v1.DELETE("/mission-types/:id", catalogs, ifMatch, typesH.Delete)
	medicalH := handler.NewMedicalCategoriesHandler(d.MedicalCategories)
	v1.GET("/medical-categories", medicalH.List)
	v1.GET("/medical-categories/:id", medicalH.Get)
	v1.POST("/medical-categories", catalogs, medicalH.Create)
	v1.PUT("/medical-categories/:id", catalogs, ifMatch, medicalH.Replace)
	v1.PATCH("/medical-categories/:id", catalogs, ifMatch, medicalH.Patch)
	v1.DELETE("/medical-categories/:id", catalogs, ifMatch, medicalH.Delete)
	for _, cat := range []struct {
		path   string
		svc    handler.CatalogService
		manage gin.HandlerFunc
	}{
		{"/mission-type-groups", d.MissionTypeGroups, need(domain.PermissionCatalogsManage)},
		{"/logbook-types", d.LogbookTypes, need(domain.PermissionCatalogsManage)},
		{"/file-types", d.FileTypes, need(domain.PermissionCatalogsManage)},
		{"/scopes", d.Scopes, need(domain.PermissionScopesManage)},
		{"/transmission-ways", d.TransmissionWays, requireAdmin(d.AdminGroup)},
	} {
		h := handler.NewCatalogHandler(cat.svc, "/api/v1"+cat.path)
		manage := cat.manage
		v1.GET(cat.path, h.List)
		v1.GET(cat.path+"/:id", h.Get)
		v1.POST(cat.path, manage, h.Create)
		v1.PUT(cat.path+"/:id", manage, ifMatch, h.Replace)
		v1.PATCH(cat.path+"/:id", manage, ifMatch, h.Patch)
		v1.DELETE(cat.path+"/:id", manage, ifMatch, h.Delete)
	}

	// Map styles and settings: readable by every caller, changeable with
	// maps.manage.
	maps := need(domain.PermissionMapsManage)
	stylesH := handler.NewMapStylesHandler(d.MapStyles)
	v1.GET("/map-styles", stylesH.List)
	v1.GET("/map-styles/:id", stylesH.Get)
	v1.POST("/map-styles", maps, stylesH.Create)
	v1.PUT("/map-styles/:id", maps, ifMatch, stylesH.Replace)
	v1.PATCH("/map-styles/:id", maps, ifMatch, stylesH.Patch)
	v1.DELETE("/map-styles/:id", maps, ifMatch, stylesH.Delete)
	mapSettingsH := handler.NewMapSettingsHandler(d.MapSettings)
	v1.GET("/map-settings", mapSettingsH.Get)
	v1.PUT("/map-settings", maps, mapSettingsH.Replace)
	v1.PATCH("/map-settings", maps, mapSettingsH.Patch)

	// Messages: messages.* of the session's scope (checked by the use
	// cases). Text, sender, receivers and priority never change: PATCH
	// changes the tags only, and there is no DELETE.
	messagesH := handler.NewMessagesHandler(d.Messages, d.MaxUploadBytes)
	v1.GET("/messages", messagesH.List)
	v1.POST("/messages", messagesH.Create)
	v1.GET("/messages/:id", messagesH.Get)
	v1.PATCH("/messages/:id", ifMatch, messagesH.Patch)
	v1.POST("/messages/:id/acknowledge", messagesH.Acknowledge)
	v1.GET("/messages/:id/files/:fid", transfer, messagesH.File)
	v1.GET("/messages/:id/email/raw", transfer, messagesH.Email)
	v1.GET("/message-receivers", messagesH.Receivers)
	// Tags: global ones changed by the admin group, a scope's by its
	// sessions with messages.view (checked by the use case).
	messageTagsH := handler.NewMessageTagsHandler(d.MessageTags, d.Identity)
	v1.GET("/message-tags", messageTagsH.List)
	v1.POST("/message-tags", messageTagsH.Create)
	v1.PATCH("/message-tags/:id", ifMatch, messageTagsH.Patch)
	v1.DELETE("/message-tags/:id", ifMatch, messageTagsH.Delete)
	messageSettingsH := handler.NewMessageSettingsHandler(d.MessageSettings)
	v1.GET("/message-settings", messageSettingsH.Get)
	admin.PUT("/message-settings", messageSettingsH.Replace)

	// IMAP: accounts, their mail logs and the functions' email addresses,
	// all with imap.manage.
	if d.ImapAccounts != nil && d.InboundEmails != nil && d.FunctionEmailAddresses != nil {
		imap := need(domain.PermissionImapManage)
		imapH := handler.NewImapAccountsHandler(d.ImapAccounts, d.InboundEmails)
		v1.GET("/imap-accounts", imap, imapH.List)
		v1.POST("/imap-accounts", imap, imapH.Create)
		v1.GET("/imap-accounts/:id", imap, imapH.Get)
		v1.PATCH("/imap-accounts/:id", imap, ifMatch, imapH.Patch)
		v1.DELETE("/imap-accounts/:id", imap, ifMatch, imapH.Delete)
		v1.PUT("/imap-accounts/:id/password", imap, imapH.SetPassword)
		v1.POST("/imap-accounts/:id/test", imap, imapH.Test)
		v1.GET("/imap-accounts/:id/emails", imap, imapH.Emails)
		v1.POST("/imap-accounts/:id/emails/:eid/retry", imap, imapH.Retry)
		v1.GET("/imap-accounts/:id/emails/:eid/raw", imap, transfer, imapH.Raw)
		addressesH := handler.NewFunctionEmailAddressesHandler(d.FunctionEmailAddresses)
		v1.GET("/function-email-addresses", imap, addressesH.List)
		v1.GET("/function-email-addresses/functions", imap, addressesH.Functions)
		v1.POST("/function-email-addresses", imap, addressesH.Create)
		v1.PATCH("/function-email-addresses/:id", imap, ifMatch, addressesH.Patch)
		v1.DELETE("/function-email-addresses/:id", imap, ifMatch, addressesH.Delete)
	}

	// Layouts: global and group ones readable by their audience and
	// changeable with layouts.manage (checked by the use case), user ones by
	// their owner only.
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

	// Export templates: readable by every caller, changeable and previewed
	// with export-templates.manage. A caller who may read a mission prints it
	// with one.
	templates := need(domain.PermissionExportTemplatesManage)
	templatesH := handler.NewExportTemplatesHandler(d.ExportTemplates, d.MissionExport)
	v1.GET("/export-templates", templatesH.List)
	v1.GET("/export-templates/:id", templatesH.Get)
	v1.POST("/export-templates", templates, templatesH.Create)
	v1.POST("/export-templates/preview", templates, export, expensive, templatesH.Preview)
	v1.PUT("/export-templates/:id", templates, ifMatch, templatesH.Replace)
	v1.PATCH("/export-templates/:id", templates, ifMatch, templatesH.Patch)
	v1.DELETE("/export-templates/:id", templates, ifMatch, templatesH.Delete)
	v1.POST("/missions/:id/intermediate-report", export, expensive, templatesH.IntermediateReport)

	// Workflows: workflows.view reads, workflows.edit changes,
	// workflows.manage deletes them.
	workflowsH := handler.NewWorkflowsHandler(d.Workflows)
	wfView, wfEdit := need(domain.PermissionWorkflowsView), need(domain.PermissionWorkflowsEdit)
	v1.GET("/workflows", wfView, workflowsH.List)
	v1.GET("/workflows/catalog", wfView, workflowsH.Catalog)
	v1.GET("/workflows/:id", wfView, workflowsH.Get)
	v1.POST("/workflows", wfEdit, workflowsH.Create)
	v1.PUT("/workflows/:id", wfEdit, ifMatch, workflowsH.Replace)
	v1.PATCH("/workflows/:id", wfEdit, ifMatch, workflowsH.Patch)
	v1.DELETE("/workflows/:id", need(domain.PermissionWorkflowsManage), ifMatch, workflowsH.Delete)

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

	// Overlays are hidden from everyone but the admin group and
	// overlays.manage until access is granted (checked by the handler).
	overlaysH := handler.NewOverlaysHandler(d.Overlays, d.OverlayAccess, d.Identity)
	v1.GET("/overlays", overlaysH.List)
	v1.GET("/overlays/:id/bounds", overlaysH.Bounds)
	v1.GET("/overlays/:id/tiles/:z/:x/:y", overlaysH.Tile)
	overlayAccessH := handler.NewOverlayAccessHandler(d.OverlayAccess)
	overlays := need(domain.PermissionOverlaysManage)
	v1.GET("/overlay-access", overlays, overlayAccessH.List)
	v1.PUT("/overlay-access/:id", overlays, overlayAccessH.Replace)
	v1.DELETE("/overlay-access/:id", overlays, overlayAccessH.Delete)

	v1.GET("/backup-status", handler.NewBackupStatusHandler(d.BackupStatus).Get)
	unitsH := handler.NewUnitsHandler(d.Units, d.UnitScopes)
	v1.GET("/units", unitsH.List)
	v1.GET("/units/status-changes", unitsH.StatusChanges)
	v1.POST("/units/:id/requests/:code/acknowledge", unitsH.Acknowledge)
	v1.GET("/connections", handler.NewConnectionsHandler(d.Connections).List)
	if d.BackupInstances != nil {
		backupH := handler.NewBackupInstancesHandler(d.BackupInstances)
		view, manage := need(domain.PermissionBackupsView), need(domain.PermissionBackupsManage)
		v1.GET("/backup-instances", view, backupH.List)
		v1.GET("/backup-instances/:id", view, backupH.Get)
		v1.POST("/backup-instances", manage, backupH.Create)
		v1.PATCH("/backup-instances/:id", manage, ifMatch, backupH.Patch)
		v1.DELETE("/backup-instances/:id", manage, ifMatch, backupH.Delete)
	}

	if d.Cluster != nil {
		v1.GET("/cluster", need(domain.PermissionClusterView), handler.NewClusterHandler(d.Cluster).Get)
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
