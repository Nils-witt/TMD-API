package domain

import "encoding/json"

// LayoutScope says who sees a dashboard layout.
type LayoutScope string

const (
	// LayoutScopeGlobal layouts are seen by everyone and written by the
	// admin group.
	LayoutScopeGlobal LayoutScope = "global"
	// LayoutScopeUser layouts exist only for their owner.
	LayoutScopeUser LayoutScope = "user"
)

// Valid reports whether s is a known scope.
func (s LayoutScope) Valid() bool {
	return s == LayoutScopeGlobal || s == LayoutScopeUser
}

// Layout is a dashboard layout of the SPA: its monitors, each with its
// widgets, and the channels that share events between them. Monitors and
// Channels are the SPA's JSON arrays; the API checks their outer shape only.
// Scope and Owner are fixed at creation.
type Layout struct {
	ID    string
	Name  string
	Scope LayoutScope
	// Owner is the normalised username of a user layout, empty for a global
	// one.
	Owner    string
	Monitors json.RawMessage
	Channels json.RawMessage
	Meta
}

// VisibleTo reports whether username sees l.
func (l Layout) VisibleTo(username string) bool {
	return l.Scope == LayoutScopeGlobal || (username != "" && l.Owner == username)
}

// Preferences are the per-user settings of the SPA.
type Preferences struct {
	// DefaultLayoutID is the layout shown by default in every browser, empty
	// for the built-in one.
	DefaultLayoutID string
}
