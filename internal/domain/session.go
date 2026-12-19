package domain

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// AllPermissionsFunctionID is the implicit user function holding every
// functional permission. Only members of the admin group may choose it, and
// MCP tokens never carry it.
const AllPermissionsFunctionID = "all"

// AllPermissionsFunctionName is the name of AllPermissionsFunctionID.
const AllPermissionsFunctionName = "All permissions"

// GlobalScopeName names the implicit Global scope (missions and units
// without a scope).
const GlobalScopeName = "Global"

// UserFunction is a named set of functional permissions. A user chooses one
// for each session; the groups of the function may choose it.
type UserFunction struct {
	ID          string
	Name        string
	Description string
	// Permissions are functional permission names, sorted.
	Permissions []string
	// GroupIDs are the groups whose members may choose the function, sorted.
	GroupIDs []string
	// Views are the frontend views (ViewDesktop, ViewResponsive) a session of
	// the function may use, at least one, in that order; ResponsivePages are
	// the pages of the responsive view it shows, in the order of
	// ResponsivePages. Both only steer the frontend: permissions still guard
	// the data.
	Views           []string
	ResponsivePages []string
	// UHSID is the UHS of an UHS function (empty for others), with its name
	// and scope (empty for Global). Its sessions work in that scope and see
	// only the patients currently in the UHS.
	UHSID      string
	UHSName    string
	UHSScopeID string
	// CanReceiveMessages lets messages be addressed to the function;
	// AlwaysCC (only with CanReceiveMessages) adds it as CC to every
	// message of every scope.
	CanReceiveMessages bool
	AlwaysCC           bool
	Meta
}

// The frontend views of a user function.
const (
	ViewDesktop    = "desktop"
	ViewResponsive = "responsive"
)

// Views lists the views in their canonical order.
var Views = []string{ViewDesktop, ViewResponsive}

// ResponsivePages lists the configurable pages of the responsive view in
// their canonical order; its settings page is always shown.
var ResponsivePages = []string{"missions", "archive", "map", "reports", "messages"}

// Limits of user functions.
const (
	MaxUserFunctionNameLength        = 100
	MaxUserFunctionDescriptionLength = 1000
)

// ErrUserFunctionNotFound is returned for an unknown or deleted user function.
var ErrUserFunctionNotFound = errors.New("user function not found")

// SessionEndReason tells why a session ended.
type SessionEndReason string

// Session end reasons.
const (
	SessionLogout          SessionEndReason = "logout"
	SessionIdle            SessionEndReason = "idle"
	SessionFunctionRevoked SessionEndReason = "function_revoked"
	SessionSwitched        SessionEndReason = "switched"
	SessionEndedByAdmin    SessionEndReason = "admin"
	// SessionInvalid is reported for a session ID that is unknown or belongs
	// to another user; no session ends with it.
	SessionInvalid SessionEndReason = "invalid"
)

// Session is what a signed-in user works as: one user function and one
// mission scope, chosen at sign-in.
type Session struct {
	ID       string
	Username string
	// Subject and ProviderSID are the sub and sid of the access token that
	// started the session, so a ProviderLogout can end it; empty for proxy
	// auth.
	Subject     string
	ProviderSID string
	// FunctionID is the user function, AllPermissionsFunctionID for the
	// implicit one; FunctionName is its name when the session started.
	FunctionID   string
	FunctionName string
	// ScopeID is the mission scope, empty for Global; ScopeName is its name
	// when the session started.
	ScopeID   string
	ScopeName string
	// SubScopeIDs are the scopes below ScopeID at any depth, deleted ones
	// included, whose data the session sees too; set only for the session
	// of a request (not stored).
	SubScopeIDs []string
	UserAgent   string
	CreatedAt   time.Time
	// LastSeen is when the session was last used (throttled).
	LastSeen  time.Time
	EndedAt   *time.Time
	EndReason SessionEndReason
	// UHSID is the UHS of the function when the session started (empty for
	// a function without one); its sessions see only that UHS's patients.
	UHSID string
	// Views and ResponsivePages are those of the function, set only for the
	// session of a request (not stored).
	Views           []string
	ResponsivePages []string
}

// Ended reports whether s has ended.
func (s Session) Ended() bool { return s.EndedAt != nil }

// Idle reports whether s has not been used for timeout at now. A zero
// timeout never idles.
func (s Session) Idle(now time.Time, timeout time.Duration) bool {
	return timeout > 0 && !s.LastSeen.Add(timeout).After(now)
}

// ErrSessionRequired is returned for a request that needs a functional
// permission but has no session.
var ErrSessionRequired = errors.New("a session is required: choose a user function")

// ErrSessionEnded is wrapped by SessionEndedError.
var ErrSessionEnded = errors.New("session ended")

// SessionEndedError reports that the session of a request has ended (or was
// never valid: SessionInvalid).
type SessionEndedError struct {
	Reason SessionEndReason
}

func (e SessionEndedError) Error() string { return "session ended: " + string(e.Reason) }

// Unwrap makes errors.Is(err, ErrSessionEnded) hold.
func (e SessionEndedError) Unwrap() error { return ErrSessionEnded }

type sessionKey struct{}

// WithSession returns a copy of ctx carrying the caller's session; its scope
// limits the data the caller sees (ScopeFrom).
func WithSession(ctx context.Context, s Session) context.Context {
	return context.WithValue(ctx, sessionKey{}, s)
}

// SessionFrom returns the session stored by WithSession.
func SessionFrom(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(Session)
	return s, ok
}

// ScopeFrom returns the mission scope the caller of ctx is limited to (empty
// for Global). restricted is false without a session: the application
// itself (e.g. a workflow run) works in every scope, and a caller
// without a session holds no functional permission anyway.
func ScopeFrom(ctx context.Context) (scopeID string, restricted bool) {
	s, ok := SessionFrom(ctx)
	if !ok {
		return "", false
	}

	return s.ScopeID, true
}

// InScope reports whether data in the scope scopeID (empty for Global) is
// visible to the caller of ctx: data of its session's scope and of the sub
// scopes below it.
func InScope(ctx context.Context, scopeID string) bool {
	s, ok := SessionFrom(ctx)
	if !ok || s.ScopeID == scopeID {
		return true
	}

	return scopeID != "" && slices.Contains(s.SubScopeIDs, scopeID)
}

// InOwnScope is InScope without the sub scopes, for what belongs to one
// scope only, such as its chat.
func InOwnScope(ctx context.Context, scopeID string) bool {
	id, restricted := ScopeFrom(ctx)
	return !restricted || id == scopeID
}

// NarrowScopeFilter returns the scope filter (a scope ID or
// MissionScopeGlobal; empty for no limit) for a caller of ctx asking for
// requested: the session's scope for an empty request, the requested one
// if the session sees it, and ok false if it does not.
func NarrowScopeFilter(ctx context.Context, requested string) (filter string, ok bool) {
	own := ScopeFilterFrom(ctx)
	switch {
	case requested == "":
		return own, true
	case own == "", strings.EqualFold(requested, own):
		return strings.ToLower(requested), true
	case strings.EqualFold(requested, MissionScopeGlobal):
		// own is a scope here, and Global is above every scope.
		return "", false
	}

	requested = strings.ToLower(requested)

	return requested, InScope(ctx, requested)
}

// ScopeFilterFrom returns the scope filter value (a scope ID or
// MissionScopeGlobal) the caller of ctx is limited to, or "" for no limit.
func ScopeFilterFrom(ctx context.Context) string {
	id, restricted := ScopeFrom(ctx)
	switch {
	case !restricted:
		return ""
	case id == "":
		return MissionScopeGlobal
	default:
		return id
	}
}
