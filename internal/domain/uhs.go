package domain

import (
	"context"
	"time"
)

// MaxUHSNameLength limits the name of an UHS; its user function is named
// after it.
const MaxUHSNameLength = MaxUserFunctionNameLength

// ResponsivePageUHS is the page of the responsive view listing the patients
// of the session's UHS. Only UHS functions have it (it needs the session's
// UHS), so it is not in ResponsivePages.
const ResponsivePageUHS = "uhs"

// UHS (Unfallhilfsstelle) is a place patients are cared for, in one mission
// scope. Each UHS has its own user function (FunctionID), whose sessions see
// only the patients currently in it.
type UHS struct {
	ID     string
	Name   string
	Active bool
	// ScopeID is the mission scope, empty for Global. It never changes.
	ScopeID string
	// FunctionID is the UHS's user function.
	FunctionID string
	// Address is where the UHS is: the mission address of its transport
	// requests.
	Address Address
	// PatientCount is the number of patients currently in it.
	PatientCount int
	Meta
}

// UHSFilter selects UHS.
type UHSFilter struct {
	// Scope, if set, selects the UHS of that scope: a scope ID, or
	// MissionScopeGlobal for those without one.
	Scope string
	// ActiveOnly leaves out the inactive UHS.
	ActiveOnly bool
}

// PatientStay is a stay of a patient in an UHS.
type PatientStay struct {
	ID        string
	PatientID string
	UHSID     string
	// UHSName, UHSActive and UHSScopeID describe the UHS (also a deleted
	// one, for past stays).
	UHSName    string
	UHSActive  bool
	UHSScopeID string
	AssignedAt time.Time
	// ReleasedAt is when the stay ended, nil for the current one.
	ReleasedAt *time.Time
	// ReleaseReason is why the patient was removed from the UHS, "" for a
	// current stay or one ended by a move to another UHS.
	ReleaseReason string
	// ArrivedAt is when the UHS staff marked the patient as arrived (a
	// walk-in arrives with its stay), nil while it is inbound; ArrivedBy is
	// who did.
	ArrivedAt *time.Time
	ArrivedBy string
	// CheckedOutBy is who checked the patient out: it was there and left
	// (then ReleaseReason is ""); "" for a stay ended otherwise or current.
	CheckedOutBy string
	CreatedBy    string
}

// Current reports whether the stay has not ended.
func (s PatientStay) Current() bool { return s.ReleasedAt == nil }

// Inbound reports whether the patient is on its way to the UHS: the stay is
// current and its arrival not yet marked.
func (s PatientStay) Inbound() bool { return s.Current() && s.ArrivedAt == nil }

// SessionUHS returns the UHS the caller's session is limited to, "" outside
// an UHS session.
func SessionUHS(ctx context.Context) string {
	s, ok := SessionFrom(ctx)
	if !ok {
		return ""
	}
	return s.UHSID
}

// InUHS reports whether p is visible to the caller of ctx as far as its UHS
// is concerned: always outside an UHS session, else only while p is in the
// session's UHS.
func InUHS(ctx context.Context, p Patient) bool {
	id := SessionUHS(ctx)
	if id == "" {
		return true
	}
	stay := p.CurrentStay()
	return stay != nil && stay.UHSID == id
}
