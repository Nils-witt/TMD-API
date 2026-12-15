package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// operatorFunctionID is the user function the members of the services
// group (svc-backup) may choose: every functional permission of missions
// and units, none of patients.
const operatorFunctionID = "0196f3a0-0000-7000-8000-0000000000f1"

// accessDeps wires the identity, permission and user function services of a
// test router to in-memory repositories; scopes is the mission scopes
// catalog (nil allows only Global).
func accessDeps(admin string, users *memRepo, scopes usecase.CatalogRepository) func(*httpdelivery.Deps) {
	return accessDepsWith(admin, users, scopes, newMemFunctions(memGroups{users: users}))
}

// accessDepsWith is accessDeps keeping the user functions in functions.
func accessDepsWith(admin string, users *memRepo, scopes usecase.CatalogRepository, functions *memFunctions) func(*httpdelivery.Deps) {
	return func(d *httpdelivery.Deps) {
		groups := memGroups{users: users}
		grants := newMemGrants(groups)
		userGrants := newMemUserGrants()
		sessions := newMemSessions()
		d.Identity = usecase.NewIdentityService(usecase.IdentityDeps{
			AdminGroup: admin, Grants: grants, UserGrants: userGrants, Functions: functions,
			Sessions: sessions, Scopes: scopes,
		})
		d.Permissions = usecase.NewPermissionService(groups, grants, users, userGrants)
		d.UserFunctions = usecase.NewUserFunctionService(functions, groups, sessions)
	}
}

// memUserGrants keeps the permissions granted to users directly, by user ID
// (resolved by username through the users of a memRepo is not needed: the
// tests grant by ID and read by username via byName).
type memUserGrants struct {
	mu     sync.Mutex
	byID   map[string][]string
	byName map[string][]string
}

func newMemUserGrants() *memUserGrants {
	return &memUserGrants{byID: map[string][]string{}, byName: map[string][]string{}}
}

// usernames of the users of memRepo, by ID.
var usernames = map[string]string{jdoeID: userJDoe, svcID: userSvcBackup}

func (g *memUserGrants) ForUsername(_ context.Context, username string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.byName[username]), nil
}

func (g *memUserGrants) ForUser(_ context.Context, id string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.byID[id]), nil
}

func (g *memUserGrants) ReplaceForUser(_ context.Context, id string, perms []string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.byID[id] = slices.Clone(perms)
	g.byName[usernames[id]] = slices.Clone(perms)

	return nil
}

// memFunctions keeps user functions; it starts with the operator function.
type memFunctions struct {
	groups memGroups
	mu     sync.Mutex
	byID   map[string]domain.UserFunction
	next   int
	// created, when set, is told of each function made, so that a database
	// the other repositories use can hold the rows its foreign keys need.
	created func(domain.UserFunction)
}

func newMemFunctions(groups memGroups) *memFunctions {
	return &memFunctions{groups: groups, byID: map[string]domain.UserFunction{
		operatorFunctionID: {
			ID: operatorFunctionID, Name: "Operator",
			Permissions: []string{domain.PermissionMissionsManage, domain.PermissionUnitsManage},
			GroupIDs:    []string{servicesID},
			Views:       slices.Clone(domain.Views), ResponsivePages: slices.Clone(domain.ResponsivePages),
		},
	}}
}

func (f *memFunctions) List(context.Context) ([]domain.UserFunction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]domain.UserFunction, 0, len(f.byID))
	for _, fn := range f.byID {
		out = append(out, fn)
	}

	slices.SortFunc(out, func(a, b domain.UserFunction) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

func (f *memFunctions) Get(_ context.Context, id string) (domain.UserFunction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn, ok := f.byID[id]
	if !ok {
		return domain.UserFunction{}, domain.ErrUserFunctionNotFound
	}

	return fn, nil
}

func (f *memFunctions) Create(ctx context.Context, fn domain.UserFunction) (domain.UserFunction, error) {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return domain.UserFunction{}, domain.ErrNoActor
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for _, other := range f.byID {
		if strings.EqualFold(other.Name, fn.Name) {
			return domain.UserFunction{}, fmt.Errorf("%w: name already exists", domain.ErrDuplicate)
		}
	}

	f.next++
	fn.ID = fmt.Sprintf("0196f3a0-0000-7000-8000-%012d", 0xf00+f.next)
	fn.Permissions, fn.GroupIDs = []string{}, []string{}
	fn.Views, fn.ResponsivePages = slices.Clone(domain.Views), slices.Clone(domain.ResponsivePages)
	fn.Meta = domain.Meta{CreatedAt: storedAt, CreatedBy: actor, UpdatedAt: storedAt, UpdatedBy: actor}
	f.byID[fn.ID] = fn

	if f.created != nil {
		f.created(fn)
	}

	return fn, nil
}

func (f *memFunctions) Update(ctx context.Context, id string, fn func(*domain.UserFunction) error) (domain.UserFunction, error) {
	cur, err := f.Get(ctx, id)
	if err != nil {
		return domain.UserFunction{}, err
	}

	if err := fn(&cur); err != nil {
		return domain.UserFunction{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.byID[id] = cur

	return cur, nil
}

func (f *memFunctions) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.byID[id]; !ok {
		return domain.ErrUserFunctionNotFound
	}

	delete(f.byID, id)

	return nil
}

func (f *memFunctions) SetPermissions(_ context.Context, id string, perms []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn, ok := f.byID[id]
	if !ok {
		return domain.ErrUserFunctionNotFound
	}

	fn.Permissions = slices.Clone(perms)
	f.byID[id] = fn

	return nil
}

func (f *memFunctions) SetGroups(_ context.Context, id string, groupIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn, ok := f.byID[id]
	if !ok {
		return domain.ErrUserFunctionNotFound
	}

	fn.GroupIDs = slices.Clone(groupIDs)
	f.byID[id] = fn

	return nil
}

func (f *memFunctions) SetViews(_ context.Context, id string, views, pages []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn, ok := f.byID[id]
	if !ok {
		return domain.ErrUserFunctionNotFound
	}

	fn.Views, fn.ResponsivePages = slices.Clone(views), slices.Clone(pages)
	f.byID[id] = fn

	return nil
}

func (f *memFunctions) ForGroupNames(ctx context.Context, names []string) ([]domain.UserFunction, error) {
	groups, _ := f.groups.List(ctx)
	ids := map[string]bool{}

	for _, g := range groups {
		if slices.Contains(names, g.Name) {
			ids[g.ID] = true
		}
	}

	all, _ := f.List(ctx)

	return slices.DeleteFunc(all, func(fn domain.UserFunction) bool {
		return !slices.ContainsFunc(fn.GroupIDs, func(g string) bool { return ids[g] })
	}), nil
}

// memSessions keeps sessions in memory.
type memSessions struct {
	mu   sync.Mutex
	byID map[string]domain.Session
	next int
}

func newMemSessions() *memSessions { return &memSessions{byID: map[string]domain.Session{}} }

func (s *memSessions) Create(_ context.Context, sess domain.Session) (domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.next++
	now := time.Now()
	sess.ID = fmt.Sprintf("0196f3a0-0000-7000-8000-%012d", 0x5000+s.next)
	sess.CreatedAt, sess.LastSeen = now, now
	s.byID[sess.ID] = sess

	return sess, nil
}

func (s *memSessions) Get(_ context.Context, id string) (domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.byID[id]
	if !ok {
		return domain.Session{}, domain.ErrNotFound
	}

	return sess, nil
}

func (s *memSessions) Touch(_ context.Context, id string, now time.Time, every time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sess, ok := s.byID[id]; ok && !sess.Ended() && !sess.LastSeen.After(now.Add(-every)) {
		sess.LastSeen = now
		s.byID[id] = sess
	}

	return nil
}

func (s *memSessions) End(_ context.Context, id string, reason domain.SessionEndReason, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sess, ok := s.byID[id]; ok && !sess.Ended() {
		sess.EndedAt, sess.EndReason = &now, reason
		s.byID[id] = sess
	}

	return nil
}

func (s *memSessions) EndForFunction(_ context.Context, functionID string, reason domain.SessionEndReason, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id, sess := range s.byID {
		if sess.FunctionID == functionID && !sess.Ended() {
			sess.EndedAt, sess.EndReason = &now, reason
			s.byID[id] = sess
		}
	}

	return nil
}

func (s *memSessions) ListActive(_ context.Context, username string) ([]domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []domain.Session

	for _, sess := range s.byID {
		if !sess.Ended() && (username == "" || sess.Username == username) {
			out = append(out, sess)
		}
	}

	slices.SortFunc(out, func(a, b domain.Session) int { return strings.Compare(b.ID, a.ID) })

	return out, nil
}

// memUnitScopes puts every unit in the Global scope.
type memUnitScopes struct{}

func (memUnitScopes) List(context.Context, domain.Page) ([]domain.UnitScope, error) {
	return nil, nil
}

func (memUnitScopes) Set(_ context.Context, unitID, scopeID string) (domain.UnitScope, error) {
	return domain.UnitScope{UnitID: unitID, ScopeID: scopeID}, nil
}

func (memUnitScopes) Clear(context.Context, string) error { return domain.ErrNotFound }

func (memUnitScopes) Scopes(context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}

// svcSession starts a session of svc-backup (by its client certificate) as
// the operator function in the Global scope and returns its ID.
func svcSession(env testEnv) string {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/sessions", strings.NewReader(`{"function":"`+operatorFunctionID+`"}`))
	req.Header.Set(proxyHeader, "CN=svc-backup,O=Example")
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	var v struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated {
		panic(fmt.Sprintf("starting a session: %d %s", rec.Code, rec.Body))
	}

	return v.Session.ID
}
