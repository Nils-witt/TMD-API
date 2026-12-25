package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
)

// PermissionAdmin is granted to members of the admin group: it allows the
// access management (user functions, granting permissions), and the admin
// group holds every personal permission and may choose the All permissions
// function.
const PermissionAdmin = "admin"

// DefaultSessionIdleTimeout ends a session not used for this long.
const DefaultSessionIdleTimeout = time.Hour

// sessionTouchInterval is how often a session's last use is recorded at
// most.
const sessionTouchInterval = time.Minute

// Identity is the authenticated caller with what it may do, so that clients
// need not know the admin group's name.
type Identity struct {
	domain.Principal
	// Admin reports membership in the admin group.
	Admin bool
	// Personal and Functional are the effective permissions of each kind,
	// sorted and never nil.
	Personal   []string
	Functional []string
	// Session is the caller's session, nil without one.
	Session *domain.Session
}

// Access is what a request may do: its effective permissions and its
// session (nil without one).
type Access struct {
	Permissions domain.PermissionSet
	Session     *domain.Session
}

// IdentityDeps are the dependencies of an IdentityService.
type IdentityDeps struct {
	// AdminGroup names the admin group; empty grants admin to no one.
	AdminGroup string
	// Grants holds the permissions granted to groups.
	Grants GroupPermissionRepository
	// UserGrants holds the permissions granted to users directly.
	UserGrants UserPermissionRepository
	Functions  UserFunctionRepository
	Sessions   SessionRepository
	// Scopes is the mission scopes catalog.
	Scopes CatalogRepository
	// ScopeTree finds the sub scopes a session sees too; nil sees none.
	ScopeTree ScopeTreeReader
	// IdleTimeout ends sessions not used for that long; zero is
	// DefaultSessionIdleTimeout, negative never.
	IdleTimeout time.Duration
}

// IdentityService answers questions about the authenticated caller and
// manages its sessions.
type IdentityService struct {
	d   IdentityDeps
	now func() time.Time
}

// NewIdentityService creates an IdentityService.
func NewIdentityService(d IdentityDeps) *IdentityService {
	switch {
	case d.IdleTimeout == 0:
		d.IdleTimeout = DefaultSessionIdleTimeout
	case d.IdleTimeout < 0:
		d.IdleTimeout = 0
	}

	return &IdentityService{d: d, now: time.Now}
}

// IsAdmin reports whether p is a member of the admin group.
func (s *IdentityService) IsAdmin(p domain.Principal) bool {
	return s.d.AdminGroup != "" && p.InGroup(s.d.AdminGroup)
}

// WhoAmI describes the caller of a request with the access a.
func (s *IdentityService) WhoAmI(p domain.Principal, a Access) Identity {
	p.Groups = slicesx.NonNil(p.Groups)

	return Identity{
		Principal: p, Admin: s.IsAdmin(p), Session: a.Session,
		Personal:   a.Permissions.NamesOfKind(domain.PermissionPersonal),
		Functional: a.Permissions.NamesOfKind(domain.PermissionFunctional),
	}
}

// personal returns the personal permissions granted to p: every one for the
// admin group, else those of its groups and its own.
func (s *IdentityService) personal(ctx context.Context, p domain.Principal) ([]string, error) {
	if s.IsAdmin(p) {
		return domain.PermissionNames(domain.PermissionPersonal), nil
	}

	var names []string

	if len(p.Groups) > 0 {
		g, err := s.d.Grants.ForGroupNames(ctx, p.Groups)
		if err != nil {
			return nil, fmt.Errorf("loading group permissions of %q: %w", p.Username, err)
		}

		names = append(names, g...)
	}

	if p.Username != "" && s.d.UserGrants != nil {
		u, err := s.d.UserGrants.ForUsername(ctx, domain.NormalizeUsername(p.Username))
		if err != nil {
			return nil, fmt.Errorf("loading permissions of %q: %w", p.Username, err)
		}

		names = append(names, u...)
	}

	return names, nil
}

// Functions returns the user functions p may choose, ordered by name; for
// the admin group the All permissions function first.
func (s *IdentityService) Functions(ctx context.Context, p domain.Principal) ([]domain.UserFunction, error) {
	var out []domain.UserFunction
	if s.IsAdmin(p) {
		out = append(out, domain.UserFunction{
			ID: domain.AllPermissionsFunctionID, Name: domain.AllPermissionsFunctionName,
			Description: "Every functional permission (admin group only).",
			Permissions: domain.PermissionNames(domain.PermissionFunctional), GroupIDs: []string{},
			Views: slices.Clone(domain.Views), ResponsivePages: slices.Clone(domain.ResponsivePages),
		})
	}

	if len(p.Groups) == 0 || s.d.Functions == nil {
		return out, nil
	}

	fns, err := s.d.Functions.ForGroupNames(ctx, p.Groups)
	if err != nil {
		return nil, fmt.Errorf("loading user functions of %q: %w", p.Username, err)
	}

	return append(out, fns...), nil
}

// function returns the user function id if p may choose it.
func (s *IdentityService) function(ctx context.Context, p domain.Principal, id string) (domain.UserFunction, bool, error) {
	fns, err := s.Functions(ctx, p)
	if err != nil {
		return domain.UserFunction{}, false, err
	}

	i := slices.IndexFunc(fns, func(f domain.UserFunction) bool { return f.ID == id })
	if i < 0 {
		return domain.UserFunction{}, false, nil
	}

	return fns[i], true, nil
}

// Access returns what a request of p may do. sessionID is the session the
// request names, empty for none; an MCP token carries its own function and
// scope instead. A session that ended (or idled, or whose function p may no
// longer choose) yields a domain.SessionEndedError.
func (s *IdentityService) Access(ctx context.Context, p domain.Principal, sessionID string) (Access, error) {
	if p.Screen != nil {
		return s.screenAccess(ctx, *p.Screen)
	}

	personal, err := s.personal(ctx, p)
	if err != nil {
		return Access{}, err
	}

	if p.Token != nil {
		return s.tokenAccess(ctx, p, personal)
	}

	// A read-only principal (OIDC_READONLY_ISSUERS) has its personal
	// permissions only: a session's function is for full access.
	if sessionID == "" || p.PersonalOnly() {
		return Access{Permissions: domain.ResolvePermissions(personal, nil)}, nil
	}

	sess, fn, err := s.activeSession(ctx, p, sessionID)
	if err != nil {
		return Access{}, err
	}

	if err := s.d.Sessions.Touch(ctx, sess.ID, s.now(), sessionTouchInterval); err != nil {
		return Access{}, fmt.Errorf("recording session use: %w", err)
	}

	return Access{Permissions: domain.ResolvePermissions(personal, fn.Permissions), Session: &sess}, nil
}

// activeSession loads the session id of p and checks it is still usable,
// ending it if it idled or p may no longer choose its function.
func (s *IdentityService) activeSession(ctx context.Context, p domain.Principal, id string) (domain.Session, domain.UserFunction, error) {
	invalid := domain.SessionEndedError{Reason: domain.SessionInvalid}
	if !validID(id) {
		return domain.Session{}, domain.UserFunction{}, invalid
	}

	sess, err := s.d.Sessions.Get(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Session{}, domain.UserFunction{}, invalid
	}

	if err != nil {
		return domain.Session{}, domain.UserFunction{}, fmt.Errorf("loading session: %w", err)
	}

	if sess.Username != domain.NormalizeUsername(p.Username) {
		return domain.Session{}, domain.UserFunction{}, invalid
	}

	if sess.Ended() {
		return domain.Session{}, domain.UserFunction{}, domain.SessionEndedError{Reason: sess.EndReason}
	}

	now := s.now()
	if sess.Idle(now, s.d.IdleTimeout) {
		return domain.Session{}, domain.UserFunction{}, s.end(ctx, sess.ID, domain.SessionIdle)
	}

	fn, ok, err := s.function(ctx, p, sess.FunctionID)
	if err != nil {
		return domain.Session{}, domain.UserFunction{}, err
	}

	if !ok {
		return domain.Session{}, domain.UserFunction{}, s.end(ctx, sess.ID, domain.SessionFunctionRevoked)
	}

	sess.Views, sess.ResponsivePages = fn.Views, fn.ResponsivePages
	sess.UHSID = fn.UHSID

	if sess.SubScopeIDs, err = s.subScopes(ctx, sess.ScopeID); err != nil {
		return domain.Session{}, domain.UserFunction{}, err
	}

	return sess, fn, nil
}

// subScopes returns the scopes below the scope id, whose data a session in
// it sees too; none for Global, which is no scope's parent.
func (s *IdentityService) subScopes(ctx context.Context, id string) ([]string, error) {
	if id == "" || s.d.ScopeTree == nil {
		return nil, nil
	}

	ids, err := s.d.ScopeTree.SubScopes(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("loading the sub scopes of %q: %w", id, err)
	}

	return ids, nil
}

// end ends the session id for reason and returns the error reporting it.
func (s *IdentityService) end(ctx context.Context, id string, reason domain.SessionEndReason) error {
	if err := s.d.Sessions.End(ctx, id, reason, s.now()); err != nil {
		return fmt.Errorf("ending session: %w", err)
	}

	return domain.SessionEndedError{Reason: reason}
}

// tokenAccess is Access for a principal authenticated by an MCP token.
func (s *IdentityService) tokenAccess(ctx context.Context, p domain.Principal, personal []string) (Access, error) {
	t := p.Token
	if t.FunctionID == "" {
		return Access{Permissions: domain.ResolvePermissions(personal, nil).Intersect(t.Scopes)}, nil
	}

	fn, ok, err := s.function(ctx, p, t.FunctionID)
	if err != nil {
		return Access{}, err
	}

	if !ok || t.FunctionID == domain.AllPermissionsFunctionID {
		return Access{}, domain.SessionEndedError{Reason: domain.SessionFunctionRevoked}
	}

	scopeName, err := s.scopeName(ctx, t.ScopeID)
	if err != nil {
		return Access{}, err
	}

	subScopes, err := s.subScopes(ctx, t.ScopeID)
	if err != nil {
		return Access{}, err
	}

	sess := domain.Session{
		Username: domain.NormalizeUsername(p.Username), FunctionID: fn.ID, FunctionName: fn.Name,
		ScopeID: t.ScopeID, ScopeName: scopeName, SubScopeIDs: subScopes, UHSID: fn.UHSID,
		Views: fn.Views, ResponsivePages: fn.ResponsivePages,
	}

	return Access{Permissions: domain.ResolvePermissions(personal, fn.Permissions).Intersect(t.Scopes), Session: &sess}, nil
}

// screenAccess is Access for a screen: what its link allows, in the link's
// scope.
func (s *IdentityService) screenAccess(ctx context.Context, sc domain.Screen) (Access, error) {
	if sc.Link == nil {
		return Access{}, nil
	}

	subScopes, err := s.subScopes(ctx, sc.Link.ScopeID)
	if err != nil {
		return Access{}, err
	}

	return Access{Permissions: sc.Permissions(), Session: &domain.Session{
		FunctionName: domain.ScreenFunctionName, ScopeID: sc.Link.ScopeID, ScopeName: sc.Link.ScopeName,
		SubScopeIDs: subScopes, UHSID: sc.Link.UHSID, Views: []string{domain.ViewDesktop},
	}}, nil
}

// SessionChoice is a user function and mission scope chosen by a user.
type SessionChoice struct {
	FunctionID string
	// ScopeID is a scope's UUID, or empty (or domain.MissionScopeGlobal) for
	// Global.
	ScopeID string
}

// CheckChoice validates that p may work as c and returns the session it
// would start (not stored). A function p may not choose is
// domain.ErrForbidden, an unknown scope domain.ErrInvalidReference.
func (s *IdentityService) CheckChoice(ctx context.Context, p domain.Principal, c SessionChoice) (domain.Session, error) {
	if c.FunctionID == "" {
		return domain.Session{}, fmt.Errorf("%w: function is required", domain.ErrInvalid)
	}

	fn, ok, err := s.function(ctx, p, c.FunctionID)
	if err != nil {
		return domain.Session{}, err
	}

	if !ok {
		return domain.Session{}, fmt.Errorf("%w: you may not choose the user function %q", domain.ErrForbidden, c.FunctionID)
	}

	scopeID := strings.ToLower(strings.TrimSpace(c.ScopeID))
	if scopeID == domain.MissionScopeGlobal {
		scopeID = ""
	}
	// An UHS function works in its UHS's scope only.
	if fn.UHSID != "" && scopeID != fn.UHSScopeID {
		return domain.Session{}, fmt.Errorf("%w: the user function %q works only in the scope of its UHS", domain.ErrInvalid, fn.Name)
	}

	scopeName, err := s.scopeName(ctx, scopeID)
	if err != nil {
		return domain.Session{}, err
	}

	return domain.Session{
		Username: domain.NormalizeUsername(p.Username), Subject: p.Subject, ProviderSID: p.ProviderSID,
		FunctionID: fn.ID, FunctionName: fn.Name, ScopeID: scopeID, ScopeName: scopeName, UHSID: fn.UHSID,
	}, nil
}

// scopeName returns the name of the mission scope id, domain.GlobalScopeName
// for "".
func (s *IdentityService) scopeName(ctx context.Context, id string) (string, error) {
	if id == "" {
		return domain.GlobalScopeName, nil
	}

	if !validID(id) || s.d.Scopes == nil {
		return "", fmt.Errorf("%w: unknown scope %q", domain.ErrInvalidReference, id)
	}

	e, err := s.d.Scopes.Get(ctx, domain.CatalogScopes, id)
	if errors.Is(err, domain.ErrNotFound) {
		return "", fmt.Errorf("%w: unknown scope %q", domain.ErrInvalidReference, id)
	}

	if err != nil {
		return "", fmt.Errorf("loading scope %q: %w", id, err)
	}

	return e.Name, nil
}

// StartSession starts a session of p working as c. Signing in needs a
// function: without any to choose, and for a read-only principal, it is
// domain.ErrForbidden.
func (s *IdentityService) StartSession(ctx context.Context, p domain.Principal, c SessionChoice, userAgent string) (domain.Session, Access, error) {
	if p.PersonalOnly() {
		return domain.Session{}, Access{}, fmt.Errorf("%w: a read-only principal cannot start a session", domain.ErrForbidden)
	}

	draft, err := s.CheckChoice(ctx, p, c)
	if err != nil {
		return domain.Session{}, Access{}, err
	}

	if len(userAgent) > 500 {
		userAgent = userAgent[:500]
	}

	draft.UserAgent = userAgent

	sess, err := s.d.Sessions.Create(ctx, draft)
	if err != nil {
		return domain.Session{}, Access{}, fmt.Errorf("starting session: %w", err)
	}

	a, err := s.Access(ctx, p, sess.ID)
	if err != nil {
		return domain.Session{}, Access{}, err
	}

	return sess, a, nil
}

// SwitchSession ends p's active session currentID (as switched) and starts
// one working as c. The new choice is checked first, so a refused switch
// keeps the current session.
func (s *IdentityService) SwitchSession(ctx context.Context, p domain.Principal, currentID string, c SessionChoice, userAgent string) (domain.Session, Access, error) {
	if _, _, err := s.activeSession(ctx, p, currentID); err != nil {
		return domain.Session{}, Access{}, err
	}

	if _, err := s.CheckChoice(ctx, p, c); err != nil {
		return domain.Session{}, Access{}, err
	}

	if err := s.d.Sessions.End(ctx, currentID, domain.SessionSwitched, s.now()); err != nil {
		return domain.Session{}, Access{}, fmt.Errorf("ending session: %w", err)
	}

	return s.StartSession(ctx, p, c, userAgent)
}

// EndOwnSession ends p's session id (Log Out). An unknown or foreign one is
// domain.ErrNotFound; an ended one is no error.
func (s *IdentityService) EndOwnSession(ctx context.Context, p domain.Principal, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	sess, err := s.d.Sessions.Get(ctx, id)
	if err != nil {
		return fmt.Errorf("loading session: %w", err)
	}

	if sess.Username != domain.NormalizeUsername(p.Username) {
		return fmt.Errorf("%w: session %q", domain.ErrNotFound, id)
	}

	if err := s.d.Sessions.End(ctx, id, domain.SessionLogout, s.now()); err != nil {
		return fmt.Errorf("ending session: %w", err)
	}

	return nil
}

// KeepAlive records that p's session id is in use (an open event stream)
// and fails like Access once it can no longer be used. A read-only principal
// keeps nothing alive, as Access ignores its session.
func (s *IdentityService) KeepAlive(ctx context.Context, p domain.Principal, id string) error {
	if p.PersonalOnly() {
		return nil
	}

	sess, _, err := s.activeSession(ctx, p, id)
	if err != nil {
		return err
	}

	if err := s.d.Sessions.Touch(ctx, sess.ID, s.now(), sessionTouchInterval); err != nil {
		return fmt.Errorf("recording session use: %w", err)
	}

	return nil
}

// OwnSessions returns p's active sessions, newest first.
func (s *IdentityService) OwnSessions(ctx context.Context, p domain.Principal) ([]domain.Session, error) {
	return s.listSessions(ctx, domain.NormalizeUsername(p.Username))
}

// Sessions returns every user's active sessions, newest first. It needs
// domain.PermissionSessionsView.
func (s *IdentityService) Sessions(ctx context.Context) ([]domain.Session, error) {
	if err := requirePermission(ctx, domain.PermissionSessionsView); err != nil {
		return nil, err
	}

	return s.listSessions(ctx, "")
}

// ScopeSessions returns the active sessions in the mission scope of the
// caller's own session (its own included), newest first. It needs no
// permission: everyone may see who works in their own scope.
func (s *IdentityService) ScopeSessions(ctx context.Context) ([]domain.Session, error) {
	own, ok := domain.SessionFrom(ctx)
	if !ok {
		return nil, domain.ErrSessionRequired
	}

	list, err := s.listSessions(ctx, "")
	if err != nil {
		return nil, err
	}

	inScope := list[:0]
	for _, sess := range list {
		if sess.ScopeID == own.ScopeID {
			inScope = append(inScope, sess)
		}
	}

	return inScope, nil
}

func (s *IdentityService) listSessions(ctx context.Context, username string) ([]domain.Session, error) {
	list, err := s.d.Sessions.ListActive(ctx, username)
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	// A session idles without another request (its tab was closed), so
	// activeSession never sees it: end it here instead of listing it.
	now := s.now()

	active := make([]domain.Session, 0, len(list))
	for _, sess := range list {
		if !sess.Idle(now, s.d.IdleTimeout) {
			active = append(active, sess)
			continue
		}

		if err := s.d.Sessions.End(ctx, sess.ID, domain.SessionIdle, now); err != nil {
			return nil, fmt.Errorf("ending idle session: %w", err)
		}
	}

	return active, nil
}

// EndSession ends any user's session id. It needs
// domain.PermissionSessionsManage.
func (s *IdentityService) EndSession(ctx context.Context, id string) error {
	if err := requirePermission(ctx, domain.PermissionSessionsManage); err != nil {
		return err
	}

	if err := requireID(id); err != nil {
		return err
	}

	if _, err := s.d.Sessions.Get(ctx, id); err != nil {
		return fmt.Errorf("loading session: %w", err)
	}

	if err := s.d.Sessions.End(ctx, id, domain.SessionEndedByAdmin, s.now()); err != nil {
		return fmt.Errorf("ending session: %w", err)
	}

	return nil
}

// Resolve is Access for the HTTP middleware (middleware.AccessResolver).
func (s *IdentityService) Resolve(ctx context.Context, p domain.Principal, sessionID string) (domain.PermissionSet, *domain.Session, error) {
	a, err := s.Access(ctx, p, sessionID)
	return a.Permissions, a.Session, err
}
