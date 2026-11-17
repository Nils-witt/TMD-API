package domain

import (
	"context"
	"slices"
)

// Permissions granted to groups by the admins. The admin group holds all of
// them; the admin permission itself is not grantable (see ADMIN_GROUP).
const (
	// PermissionMissionsClosedSearch allows searching and listing missions
	// closed longer than ClosedMissionRetention ago, without their details or
	// anything belonging to them.
	PermissionMissionsClosedSearch = "missions.closed.search"
	// PermissionMissionsClosedDetails additionally shows the details (see
	// Mission.WithoutDetails) of missions closed longer than
	// ClosedMissionRetention ago in searches and lists, and lets search
	// filters and sort keys use them. It implies PermissionMissionsClosedSearch
	// and is held by no group unless an admin grants it.
	PermissionMissionsClosedDetails = "missions.closed.details"
	// PermissionMissionsClosedView allows full access to missions closed
	// longer than ClosedMissionRetention ago. It implies
	// PermissionMissionsClosedDetails and PermissionMissionsClosedSearch.
	PermissionMissionsClosedView = "missions.closed.view"
	// PermissionPatientsView allows reading patients whose missions are not
	// all closed longer than ClosedMissionRetention ago.
	PermissionPatientsView = "patients.view"
	// PermissionPatientsEdit allows creating, changing, linking, unlinking
	// and deleting patients. It implies PermissionPatientsView.
	PermissionPatientsEdit = "patients.edit"
	// PermissionPatientsArchiveView additionally allows access to the
	// patients whose missions all closed longer than ClosedMissionRetention
	// ago (see Patient.Hidden). It implies PermissionPatientsView.
	PermissionPatientsArchiveView = "patients.archive.view"
)

// PermissionInfo describes a grantable permission.
type PermissionInfo struct {
	Name        string
	Description string
}

// GrantablePermissions lists the permissions admins can grant to groups.
var GrantablePermissions = []PermissionInfo{
	{
		Name:        PermissionMissionsClosedSearch,
		Description: "Search missions closed more than 24 hours ago, without their details (address, coordinates, callee) and linked data.",
	},
	{
		Name: PermissionMissionsClosedDetails,
		Description: "Also show the details (address, coordinates, callee) of missions closed more than 24 hours ago in searches and lists, " +
			"and search by them. Linked data still needs " + PermissionMissionsClosedView + ". Implies " + PermissionMissionsClosedSearch + ".",
	},
	{
		Name: PermissionMissionsClosedView,
		Description: "Full access to missions closed more than 24 hours ago, including their linked data. Implies " +
			PermissionMissionsClosedDetails + " and " + PermissionMissionsClosedSearch + ".",
	},
	{
		Name:        PermissionPatientsView,
		Description: "Read patients (names, birth date, event, linked missions), except those whose missions all closed more than 24 hours ago.",
	},
	{
		Name:        PermissionPatientsEdit,
		Description: "Create, change, link, unlink and delete patients. Implies " + PermissionPatientsView + ".",
	},
	{
		Name: PermissionPatientsArchiveView,
		Description: "Also access the patients whose missions all closed more than 24 hours ago. Changing them still needs " +
			PermissionPatientsEdit + ". Implies " + PermissionPatientsView + ".",
	},
}

// IsGrantablePermission reports whether name is in GrantablePermissions.
func IsGrantablePermission(name string) bool {
	return slices.ContainsFunc(GrantablePermissions, func(p PermissionInfo) bool { return p.Name == name })
}

// PermissionSet is the set of permissions of a caller. The zero value grants
// nothing.
type PermissionSet struct {
	names map[string]struct{}
}

// NewPermissionSet returns the set of names plus the permissions they imply.
func NewPermissionSet(names ...string) PermissionSet {
	s := PermissionSet{names: make(map[string]struct{}, len(names)+1)}
	for _, n := range names {
		s.names[n] = struct{}{}
	}
	if _, ok := s.names[PermissionMissionsClosedView]; ok {
		s.names[PermissionMissionsClosedDetails] = struct{}{}
	}
	if _, ok := s.names[PermissionMissionsClosedDetails]; ok {
		s.names[PermissionMissionsClosedSearch] = struct{}{}
	}
	for _, n := range []string{PermissionPatientsEdit, PermissionPatientsArchiveView} {
		if _, ok := s.names[n]; ok {
			s.names[PermissionPatientsView] = struct{}{}
		}
	}
	return s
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
// they imply, also grant. The result never exceeds s.
func (s PermissionSet) Intersect(scopes []string) PermissionSet {
	allowed := NewPermissionSet(scopes...)
	out := PermissionSet{names: make(map[string]struct{}, len(s.names))}
	for n := range s.names {
		if allowed.Has(n) {
			out.names[n] = struct{}{}
		}
	}
	return out
}
