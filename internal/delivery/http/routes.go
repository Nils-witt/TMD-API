package http

import (
	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/handler"
	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/domain"
)

// v1Routes registers the authenticated /api/v1 routes, one resource group
// per method.
type v1Routes struct {
	v1 *gin.RouterGroup
	// admin is v1 restricted to the admin group. Access management (user
	// functions, granting permissions) stays with it: whoever holds it can
	// grant themselves anything.
	admin *gin.RouterGroup
	mw    routeMiddleware
	d     Deps
}

func newV1Routes(v1 *gin.RouterGroup, d Deps, mw routeMiddleware) v1Routes {
	return v1Routes{v1: v1, admin: v1.Group("", requireAdmin(d.AdminGroup)), mw: mw, d: d}
}

// need restricts a route to callers holding the permission name.
func need(name string) gin.HandlerFunc { return middleware.RequirePermission(name) }

func (rt v1Routes) register() {
	rt.v1.GET("/whoami", handler.NewWhoAmIHandler(rt.d.Identity).Get)
	rt.sessions()
	rt.screens()
	rt.userFunctions()

	rt.directory()
	rt.permissions()
	rt.missions()
	rt.logbook()
	rt.tasks()
	rt.missionUnits()
	rt.patients()
	rt.uhs()
	rt.sketches()
	rt.catalogs()
	rt.aao()
	rt.maps()
	rt.serviceURLs()
	rt.instances()
	rt.messages()
	rt.layouts()
	rt.exportTemplates()
	rt.workflows()
	rt.reports()
	rt.operations()
}

// sessions: a signed-in user works as one user function in one mission
// scope; the client sends the session's ID in middleware.SessionHeader.
func (rt v1Routes) sessions() {
	h := handler.NewSessionsHandler(rt.d.Identity, rt.d.Scopes)
	rt.v1.GET("/me/functions", h.Choices)
	rt.v1.GET("/me/sessions", h.ListOwn)
	rt.v1.POST("/sessions", h.Start)
	rt.v1.PATCH("/sessions/current", h.Switch)
	rt.v1.GET("/sessions/current/scope", h.ScopeSessions)
	rt.v1.DELETE("/sessions/:id", h.End)
	rt.v1.GET("/sessions", need(domain.PermissionSessionsView), h.List)
}

// screens: a screen reads itself, and callers with screens.control link and
// control those of their session's scope (checked by the use case). A screen
// registers itself without a sign-in, see registerScreens.
func (rt v1Routes) screens() {
	if rt.d.Screens == nil {
		return
	}

	h, screen := handler.NewScreensHandler(rt.d.Screens), middleware.RequireScreen()
	rt.v1.GET("/screen", screen, h.Self)
	rt.v1.GET("/screen/overlay-token", screen, h.OverlayToken)
	rt.v1.GET("/screens", h.List)
	rt.v1.POST("/screens/:id/link", h.Link)
	rt.v1.PATCH("/screens/:id/link", h.PatchLink)
	rt.v1.DELETE("/screens/:id/link", h.Unlink)
	rt.v1.PATCH("/screens/:id/state", h.Send)
}

func (rt v1Routes) userFunctions() {
	h, ifMatch := handler.NewUserFunctionsHandler(rt.d.UserFunctions), rt.mw.ifMatch
	rt.admin.GET("/user-functions", h.List)
	rt.admin.POST("/user-functions", h.Create)
	rt.admin.GET("/user-functions/:id", h.Get)
	rt.admin.PATCH("/user-functions/:id", ifMatch, h.Patch)
	rt.admin.DELETE("/user-functions/:id", ifMatch, h.Delete)
	rt.admin.PUT("/user-functions/:id/permissions", h.ReplacePermissions)
	rt.admin.PUT("/user-functions/:id/groups", h.ReplaceGroups)
	rt.admin.PUT("/user-functions/:id/views", h.ReplaceViews)
}

// directory: the users, groups and audit log.
func (rt v1Routes) directory() {
	// Users are readable by every caller, so report creators can name the
	// users signing a report.
	usersH := handler.NewUsersHandler(rt.d.Users)
	rt.v1.GET("/users", usersH.List)
	rt.v1.GET("/users/:id", usersH.Get)
	// Groups: callers see the groups they are a member of, the admin group
	// every group (checked by the use case).
	groupsH := handler.NewGroupsHandler(rt.d.Groups)
	rt.v1.GET("/groups", groupsH.List)
	rt.v1.GET("/groups/:id/members", groupsH.Members)
	rt.v1.GET("/audit-log", need(domain.PermissionAuditView), handler.NewAuditHandler(rt.d.Audit).List)
}

// permissions: the catalog is readable by every caller, so the SPA can name
// missing permissions. Granting them is for the admin group, which itself
// holds every personal permission.
func (rt v1Routes) permissions() {
	h := handler.NewPermissionsHandler(rt.d.Permissions)
	rt.v1.GET("/permissions", h.Catalog)
	rt.admin.GET("/groups/:id/permissions", h.Get)
	rt.admin.PUT("/groups/:id/permissions", h.Replace)
	rt.admin.GET("/users/:id/permissions", h.GetUser)
	rt.admin.PUT("/users/:id/permissions", h.ReplaceUser)
}

// missions: the settings are readable by every caller, whose forms need the
// required fields, and changeable by the admin group only.
func (rt v1Routes) missions() {
	h, ifMatch := handler.NewMissionsHandler(rt.d.Missions), rt.mw.ifMatch
	rt.v1.GET("/missions", h.List)
	rt.v1.GET("/missions/search", rt.mw.expensive, h.Search)
	rt.v1.POST("/missions", h.Create)
	rt.v1.GET("/missions/:id", h.Get)
	rt.v1.PUT("/missions/:id", ifMatch, h.Replace)
	rt.v1.PATCH("/missions/:id", ifMatch, h.Patch)
	rt.v1.DELETE("/missions/:id", ifMatch, h.Delete)
	settingsH := handler.NewMissionSettingsHandler(rt.d.MissionSettings)
	rt.v1.GET("/mission-settings", settingsH.Get)
	rt.admin.PUT("/mission-settings", settingsH.Replace)
}

// logbook: log entries and files are immutable, so there is no PUT, PATCH or
// DELETE, only revocation.
func (rt v1Routes) logbook() {
	h := handler.NewLogbookHandler(rt.d.Logbook, rt.d.MaxUploadBytes)
	rt.v1.GET("/log-entries", h.ListEntries)
	rt.v1.POST("/log-entries", rt.mw.transfer, rt.mw.expensive, h.CreateEntry)
	rt.v1.GET("/log-entries/:id", h.GetEntry)
	rt.v1.POST("/log-entries/:id/revoke", h.RevokeEntry)
	rt.v1.GET("/log-files", h.ListFiles)
	rt.v1.GET("/log-files/:id", h.GetFile)
	rt.v1.GET("/log-files/:id/content", rt.mw.transfer, h.FileContent)
	rt.v1.POST("/log-files/:id/revoke", h.RevokeFile)
	rt.v1.PUT("/log-files/:id/pin", h.PinFile)
	rt.v1.DELETE("/log-files/:id/pin", h.UnpinFile)
}

// tasks are never deleted, so there is no DELETE; they are archived instead.
func (rt v1Routes) tasks() {
	h, ifMatch := handler.NewTasksHandler(rt.d.Tasks), rt.mw.ifMatch
	rt.v1.GET("/tasks", h.List)
	rt.v1.POST("/tasks", h.Create)
	rt.v1.GET("/tasks/:id", h.Get)
	rt.v1.PUT("/tasks/:id", ifMatch, h.Replace)
	rt.v1.PATCH("/tasks/:id", ifMatch, h.Patch)
	rt.v1.POST("/tasks/:id/done", h.MarkDone)
	rt.v1.DELETE("/tasks/:id/done", h.UnmarkDone)
	rt.v1.POST("/tasks/:id/archive", h.Archive)
	rt.v1.DELETE("/tasks/:id/archive", h.Unarchive)
	rt.v1.POST("/tasks/:id/execute", h.Execute)
}

func (rt v1Routes) missionUnits() {
	h := handler.NewMissionUnitsHandler(rt.d.MissionUnits)
	rt.v1.GET("/mission-units", h.List)
	rt.v1.POST("/mission-units", h.Create)
	rt.v1.GET("/mission-units/:id", h.Get)
	rt.v1.POST("/mission-units/:id/release", h.Release)
}

// patients: missions with everything belonging to them, patients and units
// need functional permissions and are limited to the session's scope
// (checked by the use cases).
func (rt v1Routes) patients() {
	h, ifMatch := handler.NewPatientsHandler(rt.d.Patients), rt.mw.ifMatch
	rt.v1.GET("/patients", h.List)
	rt.v1.POST("/patients", h.Create)
	rt.v1.GET("/patients/:id", h.Get)
	rt.v1.PATCH("/patients/:id", ifMatch, h.Patch)
	rt.v1.DELETE("/patients/:id", ifMatch, h.Delete)
	rt.v1.POST("/patients/:id/missions", h.Link)
	rt.v1.DELETE("/patients/:id/missions/:mission", h.Unlink)
	rt.v1.PUT("/patients/:id/uhs", h.AssignUHS)
	rt.v1.DELETE("/patients/:id/uhs", h.ReleaseUHS)
	rt.v1.POST("/patients/:id/uhs/arrival", h.ArriveUHS)
	rt.v1.POST("/patients/:id/uhs/checkout", h.CheckoutUHS)
	rt.v1.GET("/patients/:id/uhs-history", h.Stays)

	// Transport requests: patients.* (checked by the use case); the
	// destination's If-Match names the mission.
	transportsH := handler.NewTransportsHandler(rt.d.Transports)
	rt.v1.POST("/patients/:id/transport", transportsH.Request)
	rt.v1.GET("/patients/:id/transport", transportsH.Latest)
	rt.v1.GET("/patients/:id/transports", transportsH.List)
	rt.v1.PATCH("/missions/:id/destination", ifMatch, transportsH.PatchDestination)
}

// sketches: the session scope's sketch, readable with sketches.view and
// drawn on with sketches.edit (both checked by the use case).
func (rt v1Routes) sketches() {
	ifMatch := rt.mw.ifMatch
	h := handler.NewSketchesHandler(rt.d.Sketches)
	rt.v1.GET("/sketch-shapes", h.ListShapes)
	rt.v1.PUT("/sketch-shapes/:id", ifMatch, h.PutShape)
	rt.v1.DELETE("/sketch-shapes/:id", ifMatch, h.DeleteShape)
	rt.v1.GET("/sketch-groups", h.ListGroups)
	rt.v1.PUT("/sketch-groups/:id", ifMatch, h.PutGroup)
	rt.v1.DELETE("/sketch-groups/:id", ifMatch, h.DeleteGroup)
	rt.v1.POST("/sketch-clear", h.Clear)
	rt.v1.POST("/sketch-changesets", h.Commit)
	rt.v1.GET("/sketch-history", h.History)
	rt.v1.DELETE("/sketch-history", h.ClearHistory)
	rt.v1.GET("/sketch-timeline", h.Timeline)
	rt.v1.GET("/sketch-timeline/:id", h.TimelinePoint)
}

// uhs: the session scope's readable by every caller, all and changes with
// uhs.manage (checked by the use case).
func (rt v1Routes) uhs() {
	h, ifMatch := handler.NewUHSHandler(rt.d.UHS), rt.mw.ifMatch
	rt.v1.GET("/uhs", h.List)
	rt.v1.GET("/uhs/:id", h.Get)
	rt.v1.POST("/uhs", h.Create)
	rt.v1.PATCH("/uhs/:id", ifMatch, h.Patch)
	rt.v1.DELETE("/uhs/:id", ifMatch, h.Delete)
	// Counts only; patients.view (checked by the use case).
	rt.v1.GET("/uhs-statistics", h.Statistics)

	unitScopesH := handler.NewUnitScopesHandler(rt.d.UnitScopes)
	rt.v1.GET("/unit-scopes", unitScopesH.List)
	rt.v1.PUT("/unit-scopes/:unit_id", unitScopesH.Put)
}

// catalogs: readable by every caller, changeable with catalogs.manage
// (scopes.manage for the mission scopes).
func (rt v1Routes) catalogs() {
	catalogs, ifMatch := need(domain.PermissionCatalogsManage), rt.mw.ifMatch
	typesH := handler.NewMissionTypesHandler(rt.d.MissionTypes)
	rt.v1.GET("/mission-types", typesH.List)
	rt.v1.GET("/mission-types/:id", typesH.Get)
	rt.v1.POST("/mission-types", catalogs, typesH.Create)
	rt.v1.PUT("/mission-types/:id", catalogs, ifMatch, typesH.Replace)
	rt.v1.PATCH("/mission-types/:id", catalogs, ifMatch, typesH.Patch)
	rt.v1.DELETE("/mission-types/:id", catalogs, ifMatch, typesH.Delete)
	medicalH := handler.NewMedicalCategoriesHandler(rt.d.MedicalCategories)
	rt.v1.GET("/medical-categories", medicalH.List)
	rt.v1.GET("/medical-categories/:id", medicalH.Get)
	rt.v1.POST("/medical-categories", catalogs, medicalH.Create)
	rt.v1.PUT("/medical-categories/:id", catalogs, ifMatch, medicalH.Replace)
	rt.v1.PATCH("/medical-categories/:id", catalogs, ifMatch, medicalH.Patch)
	rt.v1.DELETE("/medical-categories/:id", catalogs, ifMatch, medicalH.Delete)
	blocksH := handler.NewTextBlocksHandler(rt.d.TextBlocks)
	rt.v1.GET("/text-blocks", blocksH.List)
	rt.v1.GET("/text-blocks/:id", blocksH.Get)
	rt.v1.POST("/text-blocks", catalogs, blocksH.Create)
	rt.v1.PUT("/text-blocks/:id", catalogs, ifMatch, blocksH.Replace)
	rt.v1.PATCH("/text-blocks/:id", catalogs, ifMatch, blocksH.Patch)
	rt.v1.DELETE("/text-blocks/:id", catalogs, ifMatch, blocksH.Delete)

	for _, cat := range []struct {
		path   string
		svc    handler.CatalogService
		manage gin.HandlerFunc
	}{
		{"/mission-type-groups", rt.d.MissionTypeGroups, catalogs},
		{"/logbook-types", rt.d.LogbookTypes, catalogs},
		{"/file-types", rt.d.FileTypes, catalogs},
		{"/scopes", rt.d.Scopes, need(domain.PermissionScopesManage)},
		{"/transmission-ways", rt.d.TransmissionWays, requireAdmin(rt.d.AdminGroup)},
	} {
		rt.catalog(cat.path, cat.svc, cat.manage)
	}
}

// aao: the AAO's catalogs are readable by every caller, changeable with
// aao.manage. The proposal and assignment of a mission check missions.view,
// missions.edit, units.alarm and the scope themselves (in the use case), as
// do alarming a mission unit again and notifying it (units.alarm).
func (rt v1Routes) aao() {
	manage, ifMatch := need(domain.PermissionAaoManage), rt.mw.ifMatch
	typesH := handler.NewUnitTypesHandler(rt.d.UnitTypes)
	rt.v1.GET("/unit-types", typesH.List)
	rt.v1.GET("/unit-types/:id", typesH.Get)
	rt.v1.GET("/unit-types/:id/units", typesH.Units)
	rt.v1.POST("/unit-types", manage, typesH.Create)
	rt.v1.PUT("/unit-types/:id", manage, ifMatch, typesH.Replace)
	rt.v1.PATCH("/unit-types/:id", manage, ifMatch, typesH.Patch)
	rt.v1.DELETE("/unit-types/:id", manage, ifMatch, typesH.Delete)
	rulesH := handler.NewAaoRulesHandler(rt.d.AaoRules)
	rt.v1.GET("/aao-rules", rulesH.List)
	rt.v1.GET("/aao-rules/:id", rulesH.Get)
	rt.v1.POST("/aao-rules", manage, rulesH.Create)
	rt.v1.PUT("/aao-rules/:id", manage, ifMatch, rulesH.Replace)
	rt.v1.PATCH("/aao-rules/:id", manage, ifMatch, rulesH.Patch)
	rt.v1.DELETE("/aao-rules/:id", manage, ifMatch, rulesH.Delete)
	subsH := handler.NewAaoSubstitutionsHandler(rt.d.AaoSubstitutions)
	rt.v1.GET("/aao-substitutions", subsH.List)
	rt.v1.GET("/aao-substitutions/:id", subsH.Get)
	rt.v1.POST("/aao-substitutions", manage, subsH.Create)
	rt.v1.PUT("/aao-substitutions/:id", manage, ifMatch, subsH.Replace)
	rt.v1.DELETE("/aao-substitutions/:id", manage, ifMatch, subsH.Delete)
	settingsH := handler.NewAaoSettingsHandler(rt.d.AaoSettings)
	rt.v1.GET("/aao-settings", settingsH.Get)
	rt.v1.PUT("/aao-settings", manage, settingsH.Replace)

	h := handler.NewAaoHandler(rt.d.Aao)
	rt.v1.GET("/missions/:id/aao-proposal", h.Proposal)
	rt.v1.GET("/missions/:id/aao-proposal/candidates", h.Candidates)
	rt.v1.POST("/missions/:id/aao-assign", h.Assign)
	rt.v1.POST("/mission-units/:id/alarm", h.Alarm)
	rt.v1.POST("/mission-units/:id/notify", h.Notify)
}

// catalog adds the routes of one generic catalog at path, changeable with
// manage.
func (rt v1Routes) catalog(path string, svc handler.CatalogService, manage gin.HandlerFunc) {
	h, ifMatch := handler.NewCatalogHandler(svc, "/api/v1"+path), rt.mw.ifMatch
	rt.v1.GET(path, h.List)
	rt.v1.GET(path+"/:id", h.Get)
	rt.v1.POST(path, manage, h.Create)
	rt.v1.PUT(path+"/:id", manage, ifMatch, h.Replace)
	rt.v1.PATCH(path+"/:id", manage, ifMatch, h.Patch)
	rt.v1.DELETE(path+"/:id", manage, ifMatch, h.Delete)
}

// maps: map styles, WMTS layers and settings are readable by every caller, changeable
// with maps.manage; each scope's overlays and view with maps.scope_overlays.
func (rt v1Routes) maps() {
	manage, ifMatch := need(domain.PermissionMapsManage), rt.mw.ifMatch
	stylesH := handler.NewMapStylesHandler(rt.d.MapStyles)
	rt.v1.GET("/map-styles", stylesH.List)
	rt.v1.GET("/map-styles/:id", stylesH.Get)
	rt.v1.POST("/map-styles", manage, stylesH.Create)
	rt.v1.PUT("/map-styles/:id", manage, ifMatch, stylesH.Replace)
	rt.v1.PATCH("/map-styles/:id", manage, ifMatch, stylesH.Patch)
	rt.v1.DELETE("/map-styles/:id", manage, ifMatch, stylesH.Delete)
	layersH := handler.NewWMTSLayersHandler(rt.d.WMTSLayers)
	rt.v1.GET("/wmts-layers", layersH.List)
	rt.v1.GET("/wmts-layers/:id", layersH.Get)
	rt.v1.POST("/wmts-layers", manage, layersH.Create)
	rt.v1.PUT("/wmts-layers/:id", manage, ifMatch, layersH.Replace)
	rt.v1.PATCH("/wmts-layers/:id", manage, ifMatch, layersH.Patch)
	rt.v1.DELETE("/wmts-layers/:id", manage, ifMatch, layersH.Delete)
	settingsH := handler.NewMapSettingsHandler(rt.d.MapSettings)
	rt.v1.GET("/map-settings", settingsH.Get)
	rt.v1.PUT("/map-settings", manage, settingsH.Replace)
	rt.v1.PATCH("/map-settings", manage, settingsH.Patch)
	// The session scope's defaults: read by every session, set with the
	// functional maps.scope_overlays (checked by the use case).
	scopeH := handler.NewScopeMapSettingsHandler(rt.d.ScopeMapSettings)
	rt.v1.GET("/scope-map-settings", scopeH.Get)
	rt.v1.PUT("/scope-map-settings", scopeH.Replace)
	rt.v1.PATCH("/scope-map-settings", scopeH.Patch)
	rt.v1.DELETE("/scope-map-settings", scopeH.Delete)
}

// serviceURLs: the URLs of the services the SPA calls itself are readable by
// every caller, which needs them, and changeable by the admin group only, as
// they decide where the browsers send their tokens.
func (rt v1Routes) serviceURLs() {
	h := handler.NewServiceURLsHandler(rt.d.ServiceURLs)
	rt.v1.GET("/service-urls", h.Get)
	rt.admin.PUT("/service-urls", h.Replace)
	rt.admin.PATCH("/service-urls", h.Patch)
}

// instances: like the service URLs, readable by every caller and changeable
// by the admin group only.
func (rt v1Routes) instances() {
	h, ifMatch := handler.NewInstancesHandler(rt.d.Instances), rt.mw.ifMatch
	rt.v1.GET("/instances", h.List)
	rt.v1.GET("/instances/:id", h.Get)
	rt.admin.POST("/instances", h.Create)
	rt.admin.PATCH("/instances/:id", ifMatch, h.Patch)
	rt.admin.DELETE("/instances/:id", ifMatch, h.Delete)
}

// messages: messages.* of the session's scope (checked by the use cases).
// Text, sender, receivers and priority never change: PATCH changes the tags
// only, and there is no DELETE.
func (rt v1Routes) messages() {
	ifMatch := rt.mw.ifMatch
	messagesH := handler.NewMessagesHandler(rt.d.Messages, rt.d.MaxUploadBytes)
	rt.v1.GET("/messages", messagesH.List)
	rt.v1.POST("/messages", messagesH.Create)
	rt.v1.GET("/messages/:id", messagesH.Get)
	rt.v1.PATCH("/messages/:id", ifMatch, messagesH.Patch)
	rt.v1.POST("/messages/:id/acknowledge", messagesH.Acknowledge)
	rt.v1.GET("/messages/:id/files/:fid", rt.mw.transfer, messagesH.File)
	rt.v1.GET("/message-receivers", messagesH.Receivers)
	// Tags: global ones changed by the admin group, a scope's by its
	// sessions with messages.view (checked by the use case).
	tagsH := handler.NewMessageTagsHandler(rt.d.MessageTags)
	rt.v1.GET("/message-tags", tagsH.List)
	rt.v1.POST("/message-tags", tagsH.Create)
	rt.v1.PATCH("/message-tags/:id", ifMatch, tagsH.Patch)
	rt.v1.DELETE("/message-tags/:id", ifMatch, tagsH.Delete)
	settingsH := handler.NewMessageSettingsHandler(rt.d.MessageSettings)
	rt.v1.GET("/message-settings", settingsH.Get)
	rt.admin.PUT("/message-settings", settingsH.Replace)
}

// layouts: global and group ones are readable by their audience and
// changeable with layouts.manage (checked by the use case), user ones by
// their owner only.
func (rt v1Routes) layouts() {
	h, ifMatch := handler.NewLayoutsHandler(rt.d.Layouts), rt.mw.ifMatch
	rt.v1.GET("/layouts", h.List)
	rt.v1.POST("/layouts", h.Create)
	rt.v1.GET("/layouts/:id", h.Get)
	rt.v1.PUT("/layouts/:id", ifMatch, h.Replace)
	rt.v1.PATCH("/layouts/:id", ifMatch, h.Patch)
	rt.v1.DELETE("/layouts/:id", ifMatch, h.Delete)
	rt.v1.GET("/me/preferences", h.Preferences)
	rt.v1.PUT("/me/preferences", h.ReplacePreferences)
	rt.v1.PATCH("/me/preferences", h.PatchPreferences)
}

// exportTemplates: readable by every caller, changeable and previewed with
// export-templates.manage. A caller who may read a mission prints it with
// one.
func (rt v1Routes) exportTemplates() {
	manage, ifMatch, export, expensive := need(domain.PermissionExportTemplatesManage), rt.mw.ifMatch, rt.mw.export, rt.mw.expensive
	h := handler.NewExportTemplatesHandler(rt.d.ExportTemplates, rt.d.MissionExport)
	rt.v1.GET("/export-templates", h.List)
	rt.v1.GET("/export-templates/:id", h.Get)
	rt.v1.POST("/export-templates", manage, h.Create)
	rt.v1.POST("/export-templates/preview", manage, export, expensive, h.Preview)
	rt.v1.PUT("/export-templates/:id", manage, ifMatch, h.Replace)
	rt.v1.PATCH("/export-templates/:id", manage, ifMatch, h.Patch)
	rt.v1.DELETE("/export-templates/:id", manage, ifMatch, h.Delete)
	rt.v1.POST("/missions/:id/intermediate-report", export, expensive, h.IntermediateReport)
}

// workflows: workflows.view reads, workflows.edit changes, workflows.manage
// deletes them; the worker inbox likewise.
func (rt v1Routes) workflows() {
	h, ifMatch := handler.NewWorkflowsHandler(rt.d.Workflows), rt.mw.ifMatch
	view, edit := need(domain.PermissionWorkflowsView), need(domain.PermissionWorkflowsEdit)
	rt.v1.GET("/workflows", view, h.List)
	rt.v1.GET("/workflows/catalog", view, h.Catalog)
	rt.v1.GET("/workflows/:id", view, h.Get)
	rt.v1.POST("/workflows", edit, h.Create)
	rt.v1.PUT("/workflows/:id", edit, ifMatch, h.Replace)
	rt.v1.PATCH("/workflows/:id", edit, ifMatch, h.Patch)
	rt.v1.DELETE("/workflows/:id", need(domain.PermissionWorkflowsManage), ifMatch, h.Delete)

	// The worker inbox: workflows.view reads it, workflows.manage dismisses
	// and retries failed rows.
	inbox, manage := handler.NewWorkerInboxHandler(rt.d.WorkerInbox), need(domain.PermissionWorkflowsManage)
	rt.v1.GET("/worker-inbox", view, inbox.List)
	rt.v1.GET("/worker-inbox/:id", view, inbox.Get)
	rt.v1.DELETE("/worker-inbox/:id", manage, inbox.Dismiss)
	rt.v1.POST("/worker-inbox/:id/retry", manage, inbox.Retry)
}

// reports are never deleted and their content never changes, so there is no
// PATCH or DELETE. Callers see the reports they created, sign or that are
// shared with them or their groups, the admin group every report (checked by
// the use case). The creator or an admin changes the shares.
func (rt v1Routes) reports() {
	transfer, export, expensive := rt.mw.transfer, rt.mw.export, rt.mw.expensive
	h := handler.NewReportsHandler(rt.d.Reports, rt.d.MaxUploadBytes)
	rt.v1.GET("/reports", h.List)
	rt.v1.POST("/reports", export, expensive, h.Create)
	rt.v1.GET("/reports/:id", h.Get)
	rt.v1.POST("/reports/:id/signed", transfer, expensive, h.Sign)
	rt.v1.PUT("/reports/:id/shares", h.Share)
	rt.v1.GET("/reports/:id/pdf", transfer, expensive, h.PDF)
	rt.v1.GET("/reports/:id/signed-pdf", transfer, expensive, h.SignedPDF)
}

// operations: the backups, the units server, the external connections and
// the cluster.
func (rt v1Routes) operations() {
	rt.v1.GET("/backup-status", handler.NewBackupStatusHandler(rt.d.BackupStatus).Get)
	unitsH := handler.NewUnitsHandler(rt.d.Units, rt.d.UnitScopes)
	rt.v1.GET("/units", unitsH.List)
	rt.v1.GET("/units/status-changes", unitsH.StatusChanges)
	rt.v1.GET("/units/positions", unitsH.Positions)
	rt.v1.POST("/units/:id/requests/:code/acknowledge", unitsH.Acknowledge)
	rt.v1.GET("/connections", handler.NewConnectionsHandler(rt.d.Connections).List)

	if rt.d.BackupInstances != nil {
		rt.backupInstances()
	}

	if rt.d.Cluster != nil {
		rt.v1.GET("/cluster", need(domain.PermissionClusterView), handler.NewClusterHandler(rt.d.Cluster).Get)
	}
}

func (rt v1Routes) backupInstances() {
	h, ifMatch := handler.NewBackupInstancesHandler(rt.d.BackupInstances), rt.mw.ifMatch
	view, manage := need(domain.PermissionBackupsView), need(domain.PermissionBackupsManage)
	rt.v1.GET("/backup-instances", view, h.List)
	rt.v1.GET("/backup-instances/:id", view, h.Get)
	rt.v1.POST("/backup-instances", manage, h.Create)
	rt.v1.PATCH("/backup-instances/:id", manage, ifMatch, h.Patch)
	rt.v1.DELETE("/backup-instances/:id", manage, ifMatch, h.Delete)
}
