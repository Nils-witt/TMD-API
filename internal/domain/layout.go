package domain

import (
	"encoding/json"
	"slices"
)

// LayoutScope says who sees a dashboard layout.
type LayoutScope string

const (
	// LayoutScopeGlobal layouts are seen by everyone and written by the
	// admin group.
	LayoutScopeGlobal LayoutScope = "global"
	// LayoutScopeGroup layouts are seen by the members of their groups and
	// written by the admin group.
	LayoutScopeGroup LayoutScope = "group"
	// LayoutScopeUser layouts exist only for their owner.
	LayoutScopeUser LayoutScope = "user"
)

// Valid reports whether s is a known scope.
func (s LayoutScope) Valid() bool {
	return s == LayoutScopeGlobal || s == LayoutScopeGroup || s == LayoutScopeUser
}

// Viewer is who reads layouts: a normalised username and the names of its
// groups (Principal.Groups).
type Viewer struct {
	Username string
	Groups   []string
}

// Layout is a dashboard layout of the SPA: its monitors, each with its
// widgets, and the channels that share events between them. Monitors and
// Channels are the SPA's JSON arrays; the API checks their outer shape only.
type Layout struct {
	ID    string
	Name  string
	Scope LayoutScope
	// Owner is the normalised username of a user layout, empty otherwise.
	Owner string
	// Groups are the group names a group layout is shared with, sorted;
	// empty for the other scopes.
	Groups   []string
	Monitors json.RawMessage
	Channels json.RawMessage
	Meta
}

// VisibleTo reports whether v sees l.
func (l Layout) VisibleTo(v Viewer) bool {
	switch l.Scope {
	case LayoutScopeGlobal:
		return true
	case LayoutScopeGroup:
		return slices.ContainsFunc(l.Groups, func(g string) bool { return slices.Contains(v.Groups, g) })
	case LayoutScopeUser:
		return v.Username != "" && l.Owner == v.Username
	default:
		return false
	}
}

// Preferences are the per-user settings of the SPA.
type Preferences struct {
	// DefaultLayoutID is the layout shown by default in every browser, empty
	// for the built-in one.
	DefaultLayoutID string
}
