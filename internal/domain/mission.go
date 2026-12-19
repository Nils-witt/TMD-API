package domain

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"nilswitt.dev/tmd-api/internal/slicesx"
)

// MissionStatus is the state of a mission.
type MissionStatus string

// Mission states. A mission starts as draft and cannot return to draft once it
// left it. Closed is final and locks the mission and everything belonging to
// it.
const (
	MissionDraft      MissionStatus = "draft"
	MissionOpen       MissionStatus = "open"
	MissionInProgress MissionStatus = "in-progress"
	MissionDone       MissionStatus = "done"
	MissionClosed     MissionStatus = "closed"
)

// Valid reports whether s is a known status.
func (s MissionStatus) Valid() bool {
	switch s {
	case MissionDraft, MissionOpen, MissionInProgress, MissionDone, MissionClosed:
		return true
	default:
		return false
	}
}

// CheckStatusChange reports whether a mission in status from may be set to
// status to: nothing changes on a closed mission, and a mission that left
// draft cannot return to it.
func CheckStatusChange(from, to MissionStatus) error {
	switch {
	case !to.Valid():
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, to)
	case from == MissionClosed:
		return ErrMissionClosed
	case to == MissionDraft && from != MissionDraft:
		return fmt.Errorf("%w: a mission cannot return to draft", ErrConflict)
	default:
		return nil
	}
}

// Coordinates is a WGS 84 position.
type Coordinates struct {
	Lat float64
	Lon float64
}

// WGS 84 ranges, in degrees.
const (
	maxLatitude  = 90
	maxLongitude = 180
)

// Valid reports whether c lies within WGS 84's latitude and longitude range.
func (c Coordinates) Valid() bool {
	return !math.IsNaN(c.Lat) && !math.IsNaN(c.Lon) &&
		c.Lat >= -maxLatitude && c.Lat <= maxLatitude &&
		c.Lon >= -maxLongitude && c.Lon <= maxLongitude
}

// Address is a place of a mission. All fields are optional.
type Address struct {
	Street      string
	HouseNumber string
	City        string
	District    string
	// ObjectName is a building or site name.
	ObjectName  string
	Coordinates *Coordinates
}

// Text returns a on one line, e.g. "Town hall, Main St 1, Centre, Bonn";
// parts that are not set are left out.
func (a Address) Text() string {
	street := strings.TrimSpace(a.Street + " " + a.HouseNumber)

	var parts []string

	for _, p := range []string{a.ObjectName, street, a.District, a.City} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}

	return strings.Join(parts, ", ")
}

// Mission is an incident that is being handled.
type Mission struct {
	ID string
	// OccurredEvent is what happened, e.g. "Fire on 3rd floor". Never blank.
	OccurredEvent string
	Status        MissionStatus
	// Tags are sorted and free of duplicates (see NormalizeTags).
	Tags []string
	// TypeID is the MissionType, empty if none.
	TypeID string
	// TypeGroupID is the MissionTypeGroup of TypeID (read-only, derived).
	TypeGroupID string
	// ScopeID is the mission scope (CatalogScopes), empty for the implicit
	// Global scope.
	ScopeID string
	// Address is where the mission takes place.
	Address Address
	// Destination is where the mission leads to, e.g. a patient's hospital.
	Destination Address
	// Callee and CalleePhone identify the person who called the mission in.
	Callee      string
	CalleePhone string
	// DetailsHidden reports that WithoutDetails removed the details.
	DetailsHidden bool
	Meta
}

// WithoutDetails returns m without its details: the address and destination
// (coordinates included), callee and callee phone. Searches and lists show missions closed
// long ago like this to callers without PermissionMissionsHistoryDetails.
func (m Mission) WithoutDetails() Mission {
	m.Address, m.Destination = Address{}, Address{}
	m.Callee, m.CalleePhone = "", ""
	m.DetailsHidden = true

	return m
}

// MissionFilter selects missions. Empty fields do not filter.
type MissionFilter struct {
	Status MissionStatus
	// Tags selects missions carrying all of these tags.
	Tags []string
	// IncludeClosed also selects missions closed longer ago than
	// ClosedMissionRetention; by default they are omitted.
	IncludeClosed bool
	// ClosedSince, if set, omits closed missions last updated before it. A
	// closed mission is frozen, so its updated_at is when it was closed. The
	// use case sets it from IncludeClosed.
	ClosedSince time.Time
	// Scope is a scope's ID, which matches its sub scopes too, or
	// MissionScopeGlobal for the missions without one; empty matches every
	// scope. The use case sets it to the caller's session scope.
	Scope string
	Page
}

// MissionSearch selects missions of any status, closed ones of any age
// included. Text fields match case-insensitively as substrings; empty fields
// do not filter.
type MissionSearch struct {
	// Text matches the ID, event, "Group / Type" name, any address part,
	// callee, callee phone or any tag.
	Text          string
	OccurredEvent string
	Status        MissionStatus
	TypeGroupID   string
	TypeID        string
	Street        string
	City          string
	District      string
	ObjectName    string
	// Callee matches the callee or the callee phone.
	Callee string
	// Tag matches if any tag contains it.
	Tag string
	// Unit matches if the name, call sign or ID of a unit ever assigned to
	// the mission (released ones included) contains it.
	Unit string
	// Scope is a scope's ID, which matches its sub scopes too, or
	// MissionScopeGlobal for the missions without one; empty matches every
	// scope.
	Scope string
	// CreatedFrom (inclusive) and CreatedTo (exclusive) bound created_at.
	CreatedFrom time.Time
	CreatedTo   time.Time
	// ClosedSince, if set, omits closed missions last updated before it, as
	// in MissionFilter. The use case sets it for callers without
	// PermissionMissionsHistorySearch.
	ClosedSince time.Time
	// DetailsSince, if set, keeps the filters and sort keys on details (the
	// address and callee parts of Text, Street, City, District, ObjectName,
	// Callee, Unit and the location and city sorts) from using closed
	// missions last updated before it. The use case sets it for callers
	// without PermissionMissionsHistoryDetails.
	DetailsSince time.Time
	// Sort orders the matches, newest first among equal keys.
	Sort  MissionSort
	Order SortOrder
	// Page is 1-based; PageSize missions make up a page.
	Page     int
	PageSize int
}

// MissionScopeGlobal is MissionSearch.Scope for the implicit Global scope.
const MissionScopeGlobal = "global"

// MissionSort is the key MissionSearch orders by.
type MissionSort string

// Mission search sort keys. Text keys compare case-insensitively; location
// is the object name followed by street and house number, type the
// "Group / Type" name, status the lifecycle order.
const (
	MissionSortCreated  MissionSort = "created"
	MissionSortEvent    MissionSort = "event"
	MissionSortType     MissionSort = "type"
	MissionSortLocation MissionSort = "location"
	MissionSortCity     MissionSort = "city"
	MissionSortStatus   MissionSort = "status"
)

// Valid reports whether s is a known sort key.
func (s MissionSort) Valid() bool {
	switch s {
	case MissionSortCreated, MissionSortEvent, MissionSortType, MissionSortLocation, MissionSortCity, MissionSortStatus:
		return true
	default:
		return false
	}
}

// SortOrder is ascending or descending.
type SortOrder string

// Sort orders.
const (
	SortAscending  SortOrder = "asc"
	SortDescending SortOrder = "desc"
)

// MissionSearchPage is one page of a mission search.
type MissionSearchPage struct {
	Missions []Mission
	// Total is the number of matches on all pages.
	Total    int
	Page     int
	PageSize int
}

// ClosedMissionRetention is how long a closed mission stays in the default
// mission list.
const ClosedMissionRetention = 24 * time.Hour

// ClosedBefore reports whether m is closed and was last updated (that is,
// closed: a closed mission is frozen) before t.
func (m Mission) ClosedBefore(t time.Time) bool {
	return m.Status == MissionClosed && m.UpdatedAt.Before(t)
}

// ClosedLongAgo reports whether m was closed longer than
// ClosedMissionRetention before now. Access to such missions needs
// PermissionMissionsHistorySearch or PermissionMissionsHistoryView.
func (m Mission) ClosedLongAgo(now time.Time) bool {
	return m.ClosedBefore(now.Add(-ClosedMissionRetention))
}

// NormalizeTags returns tags sorted and without duplicates, never nil.
func NormalizeTags(tags []string) []string {
	out := slices.Clone(tags)
	slices.Sort(out)
	out = slices.Compact(out)
	out = slicesx.NonNil(out)

	return out
}

// ApplyTagChanges removes and adds tags. A tag both added and removed is kept
// (add wins), so concurrent edits merge without losing additions.
func ApplyTagChanges(tags, add, remove []string) []string {
	kept := slices.DeleteFunc(slices.Clone(tags), func(t string) bool {
		return slices.Contains(remove, t) && !slices.Contains(add, t)
	})

	return NormalizeTags(append(kept, add...))
}
