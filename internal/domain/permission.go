package domain

import (
	"context"
	"slices"
)

// PermissionKind tells where a permission can come from.
type PermissionKind string

const (
	// PermissionPersonal is granted to a user directly or to a group and
	// always applies.
	PermissionPersonal PermissionKind = "personal"
	// PermissionFunctional is held only through the user function of the
	// caller's session, and only for data in the session's scope.
	PermissionFunctional PermissionKind = "functional"
)

// Permission areas.
const (
	AreaMissions        = "missions"
	AreaPatients        = "patients"
	AreaUnits           = "units"
	AreaWorkflows       = "workflows"
	AreaCatalogs        = "catalogs"
	AreaScopes          = "scopes"
	AreaMaps            = "maps"
	AreaExportTemplates = "export-templates"
	AreaLayouts         = "layouts"
	AreaAudit           = "audit"
	AreaBackups         = "backups"
	AreaCluster         = "cluster"
	AreaSessions        = "sessions"
	AreaUHS             = "uhs"
	AreaMessages        = "messages"
	AreaAao             = "aao"
	AreaSketches        = "sketches"
	AreaScreens         = "screens"
)

// Functional permissions. The missions ones cover their logbook, tasks,
// mission units, reports and intermediate reports too.
const (
	PermissionMissionsView   = "missions.view"
	PermissionMissionsEdit   = "missions.edit"
	PermissionMissionsManage = "missions.manage"
	PermissionPatientsView   = "patients.view"
	PermissionPatientsEdit   = "patients.edit"
	PermissionPatientsManage = "patients.manage"
	PermissionUnitsView      = "units.view"
	PermissionUnitsEdit      = "units.edit"
	PermissionUnitsManage    = "units.manage"
	// PermissionMessagesView reads the messages the session's function sent
	// or receives.
	PermissionMessagesView = "messages.view"
	// PermissionMessagesSend writes messages.
	PermissionMessagesSend = "messages.send"
	// PermissionMessagesViewAll reads every message of the session's scope.
	PermissionMessagesViewAll = "messages.view_all"
	// PermissionUnitsAlarm sends alarms to the units of the session's scope.
	// No other permission implies it.
	PermissionUnitsAlarm = "units.alarm"
	// PermissionSketchesView reads the tactical sketch of the session's
	// scope, its history and its timeline.
	PermissionSketchesView = "sketches.view"
	// PermissionSketchesEdit draws on it.
	PermissionSketchesEdit = "sketches.edit"
	// PermissionMapsScopeOverlays sets the overlays and the view the maps
	// of the session's scope start with. A functional permission in the
	// personal maps area: maps.manage sets the global defaults. The name
	// predates the view and stays, as functions hold it.
	PermissionMapsScopeOverlays = "maps.scope_overlays"
	// PermissionScreensControl links screens to the session's scope and
	// sends them what to show. It requires what every linked screen shows, so
	// nobody sees more on a screen than in their own session.
	PermissionScreensControl = "screens.control"
)

// Personal permissions. The historic ones (data of missions closed longer
// than ClosedMissionRetention ago) take effect only while the session's
// function grants the area's view permission (PermissionInfo.Requires).
const (
	// PermissionMissionsHistorySearch allows searching and listing historic
	// missions, without their details or anything belonging to them.
	PermissionMissionsHistorySearch = "missions.history.search"
	// PermissionMissionsHistoryDetails additionally shows the details (see
	// Mission.WithoutDetails) of historic missions in searches and lists,
	// and lets search filters and sort keys use them.
	PermissionMissionsHistoryDetails = "missions.history.details"
	// PermissionMissionsHistoryView allows reading historic missions and
	// everything belonging to them.
	PermissionMissionsHistoryView = "missions.history.view"
	// PermissionPatientsHistoryView allows reading the patients whose
	// missions all closed longer than ClosedMissionRetention ago (see
	// Patient.Hidden). They cannot be changed.
	PermissionPatientsHistoryView = "patients.history.view"

	PermissionWorkflowsView         = "workflows.view"
	PermissionWorkflowsEdit         = "workflows.edit"
	PermissionWorkflowsManage       = "workflows.manage"
	PermissionCatalogsManage        = "catalogs.manage"
	PermissionScopesManage          = "scopes.manage"
	PermissionMapsManage            = "maps.manage"
	PermissionExportTemplatesManage = "export-templates.manage"
	PermissionLayoutsManage         = "layouts.manage"
	PermissionAuditView             = "audit.view"
	PermissionBackupsView           = "backups.view"
	PermissionBackupsManage         = "backups.manage"
	PermissionClusterView           = "cluster.view"
	PermissionSessionsView          = "sessions.view"
	PermissionSessionsManage        = "sessions.manage"
	PermissionUHSManage             = "uhs.manage"
	PermissionAaoManage             = "aao.manage"
)

// PermissionInfo describes a grantable permission.
type PermissionInfo struct {
	Name string
	Area string
	Kind PermissionKind
	// Implies are the permissions granting this one grants too (directly;
	// NewPermissionSet computes the closure). Never of another kind.
	Implies []string
	// Requires are the permissions without which this one has no effect.
	// They may be of the other kind.
	Requires    []string
	Description string
}

// GrantablePermissions is the catalog of the permissions admins grant: the
// personal ones to users and groups, the functional ones to user functions.
// The admin permission itself is not grantable (see ADMIN_GROUP).
var GrantablePermissions = []PermissionInfo{
	{
		Name: PermissionMissionsView, Area: AreaMissions, Kind: PermissionFunctional,
		Description: "Read missions that are open or closed at most 24 hours ago, with their logbook, tasks, units, " +
			"reports (owner and share rules apply) and intermediate reports.",
	},
	{
		Name: PermissionMissionsEdit, Area: AreaMissions, Kind: PermissionFunctional, Implies: []string{PermissionMissionsView},
		Description: "Create and change missions, write logbook entries and files, pin files, manage tasks, " +
			"assign and release units, create, sign and share reports.",
	},
	{
		Name: PermissionMissionsManage, Area: AreaMissions, Kind: PermissionFunctional, Implies: []string{PermissionMissionsEdit},
		Description: "Close missions, revoke logbook entries and files, move missions to another scope, delete draft missions.",
	},
	{
		Name: PermissionMissionsHistorySearch, Area: AreaMissions, Kind: PermissionPersonal,
		Requires:    []string{PermissionMissionsView},
		Description: "Search missions closed more than 24 hours ago, without their details (address, coordinates, callee) and linked data.",
	},
	{
		Name: PermissionMissionsHistoryDetails, Area: AreaMissions, Kind: PermissionPersonal,
		Implies: []string{PermissionMissionsHistorySearch}, Requires: []string{PermissionMissionsView},
		Description: "Also show and search by the details (address, coordinates, callee) of missions closed more than 24 hours ago.",
	},
	{
		Name: PermissionMissionsHistoryView, Area: AreaMissions, Kind: PermissionPersonal,
		Implies: []string{PermissionMissionsHistoryDetails}, Requires: []string{PermissionMissionsView},
		Description: "Read missions closed more than 24 hours ago, including their linked data.",
	},
	{
		Name: PermissionPatientsView, Area: AreaPatients, Kind: PermissionFunctional,
		Description: "Read patients (names, birth date, event, linked missions), except those whose missions all closed more than 24 hours ago.",
	},
	{
		Name: PermissionPatientsEdit, Area: AreaPatients, Kind: PermissionFunctional, Implies: []string{PermissionPatientsView},
		Description: "Create and change patients, link and unlink them.",
	},
	{
		Name: PermissionPatientsManage, Area: AreaPatients, Kind: PermissionFunctional, Implies: []string{PermissionPatientsEdit},
		Description: "Delete patients.",
	},
	{
		Name: PermissionPatientsHistoryView, Area: AreaPatients, Kind: PermissionPersonal,
		Requires:    []string{PermissionPatientsView},
		Description: "Read the patients whose missions all closed more than 24 hours ago. They cannot be changed.",
	},
	{
		Name: PermissionUnitsView, Area: AreaUnits, Kind: PermissionFunctional,
		Description: "See the units, their status, status changes and pending requests.",
	},
	{
		Name: PermissionUnitsEdit, Area: AreaUnits, Kind: PermissionFunctional, Implies: []string{PermissionUnitsView},
		Description: "Acknowledge unit requests.",
	},
	{
		Name: PermissionUnitsManage, Area: AreaUnits, Kind: PermissionFunctional, Implies: []string{PermissionUnitsEdit},
		Description: "See every unit, whichever scope it is in, and move units to another scope.",
	},
	{
		Name: PermissionUnitsAlarm, Area: AreaUnits, Kind: PermissionFunctional, Requires: []string{PermissionUnitsView},
		Description: "Alarm the units of the scope, as the AAO proposal does when it assigns them, and send them updates and aborts of their missions.",
	},
	{
		Name: PermissionMessagesView, Area: AreaMessages, Kind: PermissionFunctional,
		Description: "Read the messages the function sent or receives, acknowledge them, change their tags and the scope's tags.",
	},
	{
		Name: PermissionMessagesSend, Area: AreaMessages, Kind: PermissionFunctional, Requires: []string{PermissionMessagesView},
		Description: "Write messages.",
	},
	{
		Name: PermissionMessagesViewAll, Area: AreaMessages, Kind: PermissionFunctional, Implies: []string{PermissionMessagesView},
		Description: "Read every message of the scope.",
	},
	{
		Name: PermissionWorkflowsView, Area: AreaWorkflows, Kind: PermissionPersonal,
		Description: "Read the workflows and the node catalog.",
	},
	{
		Name: PermissionWorkflowsEdit, Area: AreaWorkflows, Kind: PermissionPersonal, Implies: []string{PermissionWorkflowsView},
		Description: "Create and change workflows, enable and disable them.",
	},
	{
		Name: PermissionWorkflowsManage, Area: AreaWorkflows, Kind: PermissionPersonal, Implies: []string{PermissionWorkflowsEdit},
		Description: "Delete workflows.",
	},
	{
		Name: PermissionCatalogsManage, Area: AreaCatalogs, Kind: PermissionPersonal,
		Description: "Create, change and delete mission type groups, mission types, logbook types and file types.",
	},
	{
		Name: PermissionAaoManage, Area: AreaAao, Kind: PermissionPersonal,
		Description: "Create, change and delete the unit types, AAO rules and substitutions, change the AAO settings.",
	},
	{
		Name: PermissionScopesManage, Area: AreaScopes, Kind: PermissionPersonal,
		Description: "Create, rename and delete mission scopes.",
	},
	{
		Name: PermissionMapsManage, Area: AreaMaps, Kind: PermissionPersonal,
		Description: "Create, change and delete map styles and WMTS layers, change the map settings.",
	},
	{
		Name: PermissionMapsScopeOverlays, Area: AreaMaps, Kind: PermissionFunctional,
		Description: "Set the overlays and the view (center and zoom) the maps of the scope and of its sub scopes without their own start with.",
	},
	{
		Name: PermissionExportTemplatesManage, Area: AreaExportTemplates, Kind: PermissionPersonal,
		Description: "Create, change, delete and preview export templates.",
	},
	{
		Name: PermissionLayoutsManage, Area: AreaLayouts, Kind: PermissionPersonal,
		Description: "Create, change and delete group and global dashboard layouts.",
	},
	{
		Name: PermissionAuditView, Area: AreaAudit, Kind: PermissionPersonal,
		Description: "Read the audit log.",
	},
	{
		Name: PermissionBackupsView, Area: AreaBackups, Kind: PermissionPersonal,
		Description: "Read the backup instances.",
	},
	{
		Name: PermissionBackupsManage, Area: AreaBackups, Kind: PermissionPersonal, Implies: []string{PermissionBackupsView},
		Description: "Create, change and delete backup instances.",
	},
	{
		Name: PermissionClusterView, Area: AreaCluster, Kind: PermissionPersonal,
		Description: "Read the cluster status.",
	},
	{
		Name: PermissionSessionsView, Area: AreaSessions, Kind: PermissionPersonal,
		Description: "List the active sessions of all users.",
	},
	{
		Name: PermissionSessionsManage, Area: AreaSessions, Kind: PermissionPersonal, Implies: []string{PermissionSessionsView},
		Description: "End other users' sessions.",
	},
	{
		Name: PermissionUHSManage, Area: AreaUHS, Kind: PermissionPersonal,
		Description: "Create, rename, activate, deactivate and delete the UHS of every scope.",
	},
	{
		Name: PermissionSketchesView, Area: AreaSketches, Kind: PermissionFunctional,
		Description: "Read the tactical sketch of the scope: its shapes, signs and groups, its drawing history and its timeline.",
	},
	{
		Name: PermissionSketchesEdit, Area: AreaSketches, Kind: PermissionFunctional, Implies: []string{PermissionSketchesView},
		Description: "Draw on the tactical sketch: add, change, group and delete shapes and signs, commit change groups, clear the history.",
	},
	{
		Name: PermissionScreensControl, Area: AreaScreens, Kind: PermissionFunctional,
		Requires:    []string{PermissionMissionsView, PermissionUnitsView, PermissionSketchesView},
		Description: "Link screens to the scope, end their links and send them a layout, a mission or a map view.",
	},
}

// LookupPermission returns the catalog entry of name.
func LookupPermission(name string) (PermissionInfo, bool) {
	i := slices.IndexFunc(GrantablePermissions, func(p PermissionInfo) bool { return p.Name == name })
	if i < 0 {
		return PermissionInfo{}, false
	}

	return GrantablePermissions[i], true
}

// IsGrantablePermission reports whether name is in GrantablePermissions.
func IsGrantablePermission(name string) bool {
	_, ok := LookupPermission(name)
	return ok
}

// IsPermissionOfKind reports whether name is a grantable permission of kind.
func IsPermissionOfKind(name string, kind PermissionKind) bool {
	p, ok := LookupPermission(name)
	return ok && p.Kind == kind
}

// PermissionNames returns the names of the grantable permissions of kind.
func PermissionNames(kind PermissionKind) []string {
	var out []string

	for _, p := range GrantablePermissions {
		if p.Kind == kind {
			out = append(out, p.Name)
		}
	}

	return out
}

// PermissionSet is the set of permissions of a caller. The zero value grants
// nothing.
type PermissionSet struct {
	names map[string]struct{}
}

// NewPermissionSet returns the set of names plus the permissions they imply.
// Requirements (PermissionInfo.Requires) are not applied; see
// ResolvePermissions.
func NewPermissionSet(names ...string) PermissionSet {
	s := PermissionSet{names: make(map[string]struct{}, len(names))}

	var add func(string)

	add = func(n string) {
		if _, ok := s.names[n]; ok {
			return
		}

		s.names[n] = struct{}{}
		if p, ok := LookupPermission(n); ok {
			for _, i := range p.Implies {
				add(i)
			}
		}
	}
	for _, n := range names {
		add(n)
	}

	return s
}

// ResolvePermissions returns the effective permissions of a caller: the
// personal permissions of personal and the functional ones of functional
// (names of the other kind are ignored), with the permissions they imply,
// less those whose requirements (PermissionInfo.Requires) are not met.
func ResolvePermissions(personal, functional []string) PermissionSet {
	var names []string

	for _, n := range personal {
		if IsPermissionOfKind(n, PermissionPersonal) {
			names = append(names, n)
		}
	}

	for _, n := range functional {
		if IsPermissionOfKind(n, PermissionFunctional) {
			names = append(names, n)
		}
	}

	return NewPermissionSet(names...).withRequirements()
}

// withRequirements removes the permissions whose requirements are missing,
// until none is left to remove.
func (s PermissionSet) withRequirements() PermissionSet {
	for changed := true; changed; {
		changed = false

		for n := range s.names {
			if !s.requirementsMet(n) {
				delete(s.names, n)

				changed = true
			}
		}
	}

	return s
}

// requirementsMet reports whether s holds every permission the permission
// name requires. Unknown permissions require none.
func (s PermissionSet) requirementsMet(name string) bool {
	p, ok := LookupPermission(name)
	return !ok || !slices.ContainsFunc(p.Requires, func(r string) bool { return !s.Has(r) })
}

// Has reports whether the set contains name.
func (s PermissionSet) Has(name string) bool {
	_, ok := s.names[name]
	return ok
}

// Names returns the permissions of the set, sorted, never nil.
func (s PermissionSet) Names() []string {
	out := make([]string, 0, len(s.names))
	for n := range s.names {
		out = append(out, n)
	}

	slices.Sort(out)

	return out
}

// NamesOfKind returns the permissions of the set of kind, sorted, never nil.
func (s PermissionSet) NamesOfKind(kind PermissionKind) []string {
	out := []string{}

	for _, n := range s.Names() {
		if IsPermissionOfKind(n, kind) {
			out = append(out, n)
		}
	}

	return out
}

type permissionsKey struct{}

// WithPermissions returns a copy of ctx carrying the caller's permissions.
func WithPermissions(ctx context.Context, s PermissionSet) context.Context {
	return context.WithValue(ctx, permissionsKey{}, s)
}

// PermissionsFrom returns the permissions stored by WithPermissions, or an
// empty set.
func PermissionsFrom(ctx context.Context) PermissionSet {
	s, _ := ctx.Value(permissionsKey{}).(PermissionSet)
	return s
}

// Intersect returns the permissions of s that scopes, with the permissions
// they imply, also grant, less those whose requirements are then missing.
// The result never exceeds s.
func (s PermissionSet) Intersect(scopes []string) PermissionSet {
	allowed := NewPermissionSet(scopes...)

	out := PermissionSet{names: make(map[string]struct{}, len(s.names))}
	for n := range s.names {
		if allowed.Has(n) {
			out.names[n] = struct{}{}
		}
	}

	return out.withRequirements()
}
