package http_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/buildinfo"
	"nilswitt.dev/tmd-kit/health"
	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/oidcauth/oidctest"
	"nilswitt.dev/tmd-kit/proxyauth"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/delivery/http/docs"
	"nilswitt.dev/tmd-api/internal/delivery/http/handler"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/oidc"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	clientID    = "spa-client"
	proxyHeader = "X-SSL-Client-CN"
)

// directoryUsers are the users known to the fake LDAP directory.
var directoryUsers = []domain.User{
	{DirectoryID: dirJDoe, Username: userJDoe, Email: "jdoe@example.com", Groups: []domain.Group{{DN: "cn=users,ou=groups", Name: groupUsers}}},
	{DirectoryID: "dir-svc", Username: userSvcBackup, Name: "Backup service", Groups: []domain.Group{{DN: "cn=services,ou=groups", Name: "services"}, {DN: "cn=backup,ou=groups", Name: "backup"}}},
}

// Entity IDs memRepo assigns, by directory ID or group DN.
const (
	jdoeID     = "0196f3a0-0000-7000-8000-000000000001"
	svcID      = "0196f3a0-0000-7000-8000-000000000002"
	usersID    = "0196f3a0-0000-7000-8000-0000000000a1"
	servicesID = "0196f3a0-0000-7000-8000-0000000000a2"
	backupID   = "0196f3a0-0000-7000-8000-0000000000a3"
)

var entityIDs = map[string]string{
	dirJDoe: jdoeID, "dir-svc": svcID,
	"cn=users,ou=groups": usersID, "cn=services,ou=groups": servicesID, "cn=backup,ou=groups": backupID,
}

// storedAt is the created/updated time memRepo assigns; the API must render
// it in UTC with milliseconds.
var storedAt = time.Date(2026, 11, 8, 10, 0, 0, 123456789, time.FixedZone("CET", 3600))

const storedAtJSON = "2026-11-08T09:00:00.123Z"

type memDir struct{}

func (memDir) FindByUsername(_ context.Context, name string) (domain.User, error) {
	for _, u := range directoryUsers {
		if strings.EqualFold(u.Username, name) { // LDAP cn matching is case-insensitive
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

func (memDir) FindByEmail(_ context.Context, email string) (domain.User, error) {
	for _, u := range directoryUsers {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

func (memDir) FindByID(_ context.Context, id string) (domain.User, error) {
	for _, u := range directoryUsers {
		if u.DirectoryID == id {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

type memRepo struct {
	mu    sync.Mutex
	users map[string]domain.User
	// upserted, when set, is told of each user stored, so that a database
	// the other repositories use can hold the rows its foreign keys need.
	upserted func(domain.User)
}

func newMemRepo() *memRepo { return &memRepo{users: map[string]domain.User{}} }

func (r *memRepo) GetByUsername(_ context.Context, name string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, u := range r.users {
		if u.Username == name {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

func (r *memRepo) GetByEmail(_ context.Context, email string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, u := range r.users {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

func (r *memRepo) GetByDirectoryID(_ context.Context, id string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, u := range r.users {
		if u.DirectoryID == id {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

// Upsert stores u with the ID from entityIDs and metadata attributed to the
// actor in ctx, like the database triggers do.
func (r *memRepo) Upsert(ctx context.Context, u domain.User) (string, error) {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return "", domain.ErrNoActor
	}

	meta := domain.Meta{CreatedAt: storedAt, CreatedBy: actor, UpdatedAt: storedAt, UpdatedBy: actor}
	u.ID, u.Meta = entityIDs[u.DirectoryID], meta

	u.Groups = slices.Clone(u.Groups)
	for i := range u.Groups {
		u.Groups[i].ID, u.Groups[i].Meta = entityIDs[u.Groups[i].DN], meta
	}

	r.mu.Lock()
	r.users[u.ID] = u
	r.mu.Unlock()

	if r.upserted != nil {
		r.upserted(u)
	}

	return u.ID, nil
}

func (r *memRepo) GetByID(_ context.Context, id string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.users[id]
	if !ok {
		return domain.User{}, domain.ErrUserNotFound
	}

	return u, nil
}

func (r *memRepo) List(context.Context) ([]domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	users := slices.Collect(maps.Values(r.users))
	slices.SortFunc(users, func(a, b domain.User) int { return strings.Compare(a.Username, b.Username) })

	return users, nil
}

func (r *memRepo) Disable(context.Context, string) error { return nil }

// memGroups derives groups and memberships from the users stored in a memRepo.
type memGroups struct{ users *memRepo }

func (g memGroups) List(context.Context) ([]domain.Group, error) {
	g.users.mu.Lock()
	defer g.users.mu.Unlock()

	byID := map[string]domain.Group{}

	for _, u := range g.users.users {
		for _, gr := range u.Groups {
			byID[gr.ID] = gr
		}
	}

	groups := slices.Collect(maps.Values(byID))
	slices.SortFunc(groups, func(a, b domain.Group) int { return strings.Compare(a.Name, b.Name) })

	return groups, nil
}

func (g memGroups) Get(ctx context.Context, id string) (domain.Group, error) {
	groups, _ := g.List(ctx)
	for _, gr := range groups {
		if gr.ID == id {
			return gr, nil
		}
	}

	return domain.Group{}, domain.ErrGroupNotFound
}

func (g memGroups) Members(_ context.Context, id string) ([]domain.User, error) {
	g.users.mu.Lock()
	defer g.users.mu.Unlock()

	var members []domain.User

	for _, u := range g.users.users {
		if slices.ContainsFunc(u.Groups, func(gr domain.Group) bool { return gr.ID == id }) {
			members = append(members, u)
		}
	}

	return members, nil
}

// memGrants keeps the permissions granted to the groups of a memGroups.
type memGrants struct {
	groups memGroups
	mu     sync.Mutex
	byID   map[string][]string
}

func newMemGrants(groups memGroups) *memGrants {
	return &memGrants{groups: groups, byID: map[string][]string{}}
}

func (g *memGrants) ForGroupNames(ctx context.Context, names []string) ([]string, error) {
	groups, _ := g.groups.List(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()

	var out []string

	for _, gr := range groups {
		if slices.Contains(names, gr.Name) {
			out = append(out, g.byID[gr.ID]...)
		}
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

func (g *memGrants) ForGroup(_ context.Context, id string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.byID[id]), nil
}

func (g *memGrants) ReplaceForGroup(_ context.Context, id string, perms []string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.byID[id] = slices.Clone(perms)

	return nil
}

// memAudit serves fixed audit entries and records the last filter.
type memAudit struct {
	mu  sync.Mutex
	got domain.AuditFilter
}

func (a *memAudit) List(_ context.Context, f domain.AuditFilter) ([]domain.AuditEntry, error) {
	a.mu.Lock()
	a.got = f
	a.mu.Unlock()

	return []domain.AuditEntry{{
		ID: "0196f3a0-0000-7000-8000-0000000000e1", OccurredAt: storedAt, Actor: userJDoe,
		EntityType: "users", EntityID: jdoeID, Action: domain.AuditUpdate,
		Changes: map[string]domain.FieldChange{"email": {Old: "old@example.com", New: "jdoe@example.com"}},
	}}, nil
}

func (a *memAudit) filter() domain.AuditFilter {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.got
}

type testEnv struct {
	router   *gin.Engine
	provider *oidctest.Provider
	// readOnly is an issuer of OIDC_READONLY_ISSUERS, another application
	// whose tokens carry its own audience.
	readOnly *oidctest.Provider
	audit    *memAudit
}

// adminGroup is the ADMIN_GROUP of the test router; the default test token
// (jdoe) is a member, svc-backup is not.
const adminGroup = "admins"

func newEnv(t *testing.T) testEnv {
	t.Helper()
	return newEnvWithAdminGroup(t, adminGroup)
}

func newEnvWithAdminGroup(t *testing.T, admin string, opts ...func(*httpdelivery.Deps)) testEnv {
	t.Helper()
	return newEnvWithUsers(t, admin, newMemRepo(), opts...)
}

// newEnvWithUsers is newEnvWithAdminGroup keeping the users signed in
// users.
func newEnvWithUsers(t *testing.T, admin string, users *memRepo, opts ...func(*httpdelivery.Deps)) testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	p := oidctest.New(t, clientID)
	readOnly := oidctest.New(t, "other-app")

	v, err := oidcauth.New(t.Context(), oidcauth.Options{
		Issuer: p.Issuer(), Audience: clientID, ReadOnlyIssuers: []string{readOnly.Issuer()},
	})
	if err != nil {
		t.Fatal(err)
	}

	ep := v.Endpoints()

	d, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint, TokenURL: ep.TokenEndpoint,
		Scopes:          []string{"openid", "profile", "email"},
		ProxyAuthHeader: proxyHeader,
	})
	if err != nil {
		t.Fatal(err)
	}

	audit := &memAudit{}
	authSvc := usecase.NewAuthService(oidc.NewAccessTokens(v), users, memDir{})
	deps := httpdelivery.Deps{
		Logger: slog.New(slog.DiscardHandler),
		Auth:   authSvc,
		// httptest requests come from 192.0.2.1, test servers' clients from
		// the loopback address.
		ProxyAuth: proxyauth.Config{Header: proxyHeader, TrustedProxies: proxyauth.Prefixes{
			netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
		}},
		Groups:     usecase.NewGroupService(memGroups{users: users}),
		Users:      usecase.NewUserService(users),
		Audit:      usecase.NewAuditService(audit),
		AdminGroup: admin,
		AuthConfig: handler.AuthConfig{
			Issuer: ep.Issuer, ClientID: clientID, Audience: clientID,
			Scopes:                []string{"openid", "profile", "email"},
			AuthorizationEndpoint: ep.AuthorizationEndpoint, TokenEndpoint: ep.TokenEndpoint,
		},
		Docs:           d,
		AllowedOrigins: []string{"https://spa.example.com"},
		Build:          buildinfo.Info{Version: "v9.9.9", Commit: "abc123"},
		Status:         health.NewStatus(buildinfo.Info{Version: "v9.9.9", Commit: "abc123"}, "api-1"),
		Ready:          health.NewReadiness(""),
		Changes:        usecase.NewChangeFeed(), // announces nothing
		Shutdown:       context.Background(),
	}
	accessDeps(admin, users, nil)(&deps)

	deps.UnitScopes = usecase.NewUnitScopeService(memUnitScopes{}, nil)
	for _, opt := range opts {
		opt(&deps)
	}

	r, err := httpdelivery.NewRouter(deps)
	if err != nil {
		t.Fatal(err)
	}

	return testEnv{router: r, provider: p, readOnly: readOnly, audit: audit}
}

func (e testEnv) get(path, token string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}

	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)

	return rec
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())

	tests := []struct {
		name     string
		path     string
		token    string
		status   int
		contains string
	}{
		{"health", "/health", "", 200, `"status":"ok"`},
		{"status", "/api/status", "", 200, `"instance":"api-1"`},
		{"status version", "/api/status", "", 200, `"version":"v9.9.9"`},
		{"version", "/api/version", "", 200, `"version":"v9.9.9"`},
		{"whoami unauthenticated", pathWhoami, "", 401, `"status":401`},
		{"whoami invalid token", pathWhoami, "garbage", 401, `invalid or expired`},
		{"whoami", pathWhoami, token, 200, `"username":"jdoe"`},
		{"auth config", "/auth/config", "", 200, `"client_id":"spa-client"`},
		{"auth me unauthenticated", "/auth/me", "", 401, ""},
		{"auth me", "/auth/me", token, 200, `"preferred_username":"jdoe"`},
		{"docs spec", "/docs/openapi.yaml", "", 200, `tokenUrl: "` + env.provider.Issuer() + `token/"`},
		{"docs ui is gone", "/docs/swagger-initializer.js", "", 404, ""},
		{"docs redirect page is gone", "/docs/oauth2-redirect.html", "", 404, ""},
		{"docs hidden file", "/docs/VERSION", "", 404, ""},
		{"docs traversal", "/docs/../../go.mod", "", 404, ""},
		{"not found", "/nope", "", 404, `"status":404`},
		{"docs proxy scheme", "/docs/openapi.yaml", "", 200, `name: "X-SSL-Client-CN"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := env.get(tc.path, tc.token)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}

			if tc.contains != "" && !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}

			if rec.Header().Get("X-Request-ID") == "" {
				t.Error("missing X-Request-ID")
			}
		})
	}
}

func TestWhoAmIResponse(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	rec := env.get(pathWhoami, env.provider.Token(t, env.provider.Claims()))

	var p domain.Principal
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}

	if p.Subject != "user-123" || len(p.Groups) != 2 {
		t.Errorf("unexpected principal %+v", p)
	}
}

func TestWhoAmIPermissions(t *testing.T) {
	t.Parallel()

	type whoami struct {
		Admin       bool `json:"admin"`
		Permissions struct {
			Personal   []string `json:"personal"`
			Functional []string `json:"functional"`
		} `json:"permissions"`
		Session any `json:"session"`
	}

	read := func(t *testing.T, rec *httptest.ResponseRecorder) whoami {
		t.Helper()

		var body whoami

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
		}

		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}

		if body.Permissions.Personal == nil || body.Permissions.Functional == nil {
			t.Fatalf("permissions missing or null: %s", rec.Body)
		}

		return body
	}

	env := newEnv(t)
	// jdoe's token has the admins group: every personal permission, but no
	// functional one without a session.
	admin := read(t, env.get(pathWhoami, env.provider.Token(t, env.provider.Claims())))
	// The historic ones need a function granting the view.
	if !admin.Admin || !slices.Equal(admin.Permissions.Personal, domain.ResolvePermissions(domain.PermissionNames(domain.PermissionPersonal), nil).Names()) ||
		slices.Contains(admin.Permissions.Personal, domain.PermissionMissionsHistoryView) ||
		len(admin.Permissions.Functional) != 0 || admin.Session != nil {
		t.Errorf("admin = %+v", admin)
	}
	// svc-backup (groups services, backup) is no admin.
	if got := read(t, env.get(pathWhoami, "", proxyHeader, userSvcBackup)); got.Admin || len(got.Permissions.Personal) != 0 {
		t.Errorf("non-admin = %+v", got)
	}
	// Without ADMIN_GROUP no one is an admin.
	closed := newEnvWithAdminGroup(t, "")
	if got := read(t, closed.get(pathWhoami, closed.provider.Token(t, closed.provider.Claims()))); got.Admin || len(got.Permissions.Personal) != 0 {
		t.Errorf("without admin group = %+v", got)
	}
	// In a session the admin holds every functional permission too.
	sess := svcSession(env)
	if got := read(t, env.get(pathWhoami, "", proxyHeader, userSvcBackup, sessionHeader, sess)); !slices.Contains(got.Permissions.Functional, domain.PermissionMissionsManage) || got.Session == nil {
		t.Errorf("svc-backup in a session = %+v", got)
	}
}

func TestProxyAuth(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())

	tests := []struct {
		name     string
		cn       string
		token    string
		status   int
		contains string
	}{
		{"whoami via cert", userSvcBackup, "", 200, `"username":"svc-backup"`},
		{"cert groups from LDAP", userSvcBackup, "", 200, `"groups":["services","backup"]`},
		{"bearer wins over cert", userSvcBackup, token, 200, `"username":"jdoe"`},
		{"CN matched lowercase", "SVC-Backup", "", 200, `"username":"svc-backup"`},
		{"unknown CN", "mallory", "", 401, `unknown client certificate user`},
		{"rejected bearer does not fall back to cert", userSvcBackup, "invalid", 401, `invalid or expired access token`},
		{"a DN is not parsed", "CN=" + userSvcBackup + ",O=Example", "", 401, `unknown client certificate user`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := env.get(pathWhoami, tc.token, proxyHeader, tc.cn)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}

			if !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}
		})
	}

	rec := env.get("/auth/me", "", proxyHeader, userSvcBackup)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"claims":{}`) || strings.Contains(rec.Body.String(), "expires_at") {
		t.Errorf("auth/me via cert: %d %s", rec.Code, rec.Body)
	}
}

func TestBearerUserMustExistInLDAP(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	claims := env.provider.Claims()
	claims["preferred_username"] = "not-in-ldap"

	rec := env.get(pathWhoami, env.provider.Token(t, claims))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
}

func TestReadOnlyIssuer(t *testing.T) {
	t.Parallel()

	const refused = "may only read"

	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.MCPEnabled = true })
	full := "bearer:" + env.provider.Token(t, env.provider.Claims())
	readOnly := "bearer:" + env.readOnly.Token(t, env.readOnly.Claims())

	tests := []struct {
		name     string
		method   string
		path     string
		authz    string
		body     string
		status   int
		contains string
	}{
		{"whoami", http.MethodGet, pathWhoami, readOnly, "", 200, `"read_only":true`},
		{"permission catalog", http.MethodGet, "/api/v1/permissions", readOnly, "", 200, ""},
		{"full access whoami", http.MethodGet, pathWhoami, full, "", 200, `"username":"jdoe"`},
		{"start a session", http.MethodPost, "/api/v1/sessions", readOnly, `{}`, 403, refused},
		{"change preferences", http.MethodPut, "/api/v1/me/preferences", readOnly, `{}`, 403, refused},
		{"mcp", http.MethodPost, "/api/v1/mcp", readOnly, `{}`, 403, refused},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec, _ := tokenCall(t, env, tc.method, tc.path, tc.authz, tc.body)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}

			if !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}

			if tc.authz == full && strings.Contains(rec.Body.String(), "read_only") {
				t.Errorf("full access principal marked read-only: %s", rec.Body)
			}
		})
	}
}

func TestGroups(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())
	// Import svc-backup (groups services and backup) via its certificate.
	if rec := env.get(pathWhoami, "", proxyHeader, userSvcBackup); rec.Code != http.StatusOK {
		t.Fatalf("import svc-backup: %d %s", rec.Code, rec.Body)
	}

	tests := []struct {
		name     string
		path     string
		token    string
		status   int
		contains string
	}{
		{"list unauthenticated", "/api/v1/groups", "", 401, ""},
		{
			"list", "/api/v1/groups", token, 200,
			`{"groups":[{"id":"` + backupID + `","dn":"cn=backup,ou=groups","name":"backup",` +
				`"created_at":"` + storedAtJSON + `","created_by":"svc-backup","updated_at":"` + storedAtJSON + `","updated_by":"svc-backup"},` +
				`{"id":"` + servicesID + `","dn":"cn=services,ou=groups","name":"services",`,
		},
		{"members unauthenticated", "/api/v1/groups/" + usersID + "/members", "", 401, ""},
		{
			"members", "/api/v1/groups/" + usersID + "/members", token, 200,
			`{"group":{"id":"` + usersID + `","dn":"cn=users,ou=groups","name":"users",` +
				`"created_at":"` + storedAtJSON + `","created_by":"jdoe","updated_at":"` + storedAtJSON + `","updated_by":"jdoe"},` +
				`"members":[{"id":"` + jdoeID + `","directory_id":"dir-jdoe","username":"jdoe","email":"jdoe@example.com","disabled":false,` +
				`"created_at":"` + storedAtJSON + `","created_by":"jdoe","updated_at":"` + storedAtJSON + `","updated_by":"jdoe"}]}`,
		},
		{"members unknown group", "/api/v1/groups/0196f3a0-0000-7000-8000-0000000000ff/members", token, 404, `group not found`},
		{"members by DN", "/api/v1/groups/cn=users,ou=groups/members", token, 404, `group not found`},
		{"members not a UUID", "/api/v1/groups/not%20a%20uuid/members", token, 404, `group not found`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := env.get(tc.path, tc.token)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}

			if !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}
		})
	}
}

func TestUsers(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	token := env.provider.Token(t, env.provider.Claims())
	if rec := env.get(pathWhoami, "", proxyHeader, userSvcBackup); rec.Code != http.StatusOK {
		t.Fatalf("import svc-backup: %d %s", rec.Code, rec.Body)
	}

	tests := []struct {
		name     string
		path     string
		token    string
		status   int
		contains string
	}{
		{"list unauthenticated", "/api/v1/users", "", 401, ""},
		{"list", "/api/v1/users", token, 200, `{"users":[{"id":"` + jdoeID + `","directory_id":"dir-jdoe","username":"jdoe",`},
		{"list second", "/api/v1/users", token, 200, `{"id":"` + svcID + `","directory_id":"dir-svc","username":"svc-backup",`},
		{
			"get", "/api/v1/users/" + svcID, token, 200,
			`{"id":"` + svcID + `","directory_id":"dir-svc","username":"svc-backup","name":"Backup service","disabled":false,` +
				`"groups":[{"id":"` + servicesID + `","dn":"cn=services,ou=groups","name":"services",` +
				`"created_at":"` + storedAtJSON + `","created_by":"svc-backup","updated_at":"` + storedAtJSON + `","updated_by":"svc-backup"},` +
				`{"id":"` + backupID + `","dn":"cn=backup,ou=groups","name":"backup",` +
				`"created_at":"` + storedAtJSON + `","created_by":"svc-backup","updated_at":"` + storedAtJSON + `","updated_by":"svc-backup"}],` +
				`"created_at":"` + storedAtJSON + `","created_by":"svc-backup","updated_at":"` + storedAtJSON + `","updated_by":"svc-backup"}`,
		},
		{"get unknown", "/api/v1/users/0196f3a0-0000-7000-8000-0000000000ff", token, 404, `user not found`},
		{"get by directory id", "/api/v1/users/dir-svc", token, 404, `user not found`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := env.get(tc.path, tc.token)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}

			if !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}
		})
	}
}

func TestGroupVisibility(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())
	// Import jdoe (group users) and svc-backup (groups services, backup).
	if rec := env.get(pathWhoami, token); rec.Code != http.StatusOK {
		t.Fatalf("import jdoe: %d %s", rec.Code, rec.Body)
	}

	cert := []string{proxyHeader, userSvcBackup}

	// svc-backup is no admin: it sees only its own groups.
	rec := env.get("/api/v1/groups", "", cert...)
	if rec.Code != http.StatusOK {
		t.Fatalf("non-admin list: %d %s", rec.Code, rec.Body)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `"id":"`+backupID+`"`) || !strings.Contains(body, `"id":"`+servicesID+`"`) || strings.Contains(body, usersID) {
		t.Errorf("non-admin list = %s; want backup and services only", body)
	}

	if rec := env.get("/api/v1/groups/"+backupID+"/members", "", cert...); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), svcID) {
		t.Errorf("non-admin own group members: %d %s", rec.Code, rec.Body)
	}

	if rec := env.get("/api/v1/groups/"+usersID+"/members", "", cert...); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "group not found") {
		t.Errorf("non-admin foreign group members: %d %s", rec.Code, rec.Body)
	}

	// The admin sees every group, including those it is not a member of.
	rec = env.get("/api/v1/groups", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin list: %d %s", rec.Code, rec.Body)
	}

	for _, id := range []string{backupID, servicesID, usersID} {
		if !strings.Contains(rec.Body.String(), `"id":"`+id+`"`) {
			t.Errorf("admin list lacks %s: %s", id, rec.Body)
		}
	}

	if rec := env.get("/api/v1/groups/"+backupID+"/members", token); rec.Code != http.StatusOK {
		t.Errorf("admin foreign group members: %d %s", rec.Code, rec.Body)
	}

	// Without ADMIN_GROUP nobody is admin: everyone sees only their own groups.
	closed := newEnvWithAdminGroup(t, "")
	if rec := closed.get(pathWhoami, "", cert...); rec.Code != http.StatusOK {
		t.Fatalf("import svc-backup: %d %s", rec.Code, rec.Body)
	}

	ctoken := closed.provider.Token(t, closed.provider.Claims())
	if rec := closed.get("/api/v1/groups/"+backupID+"/members", ctoken); rec.Code != http.StatusNotFound {
		t.Errorf("no admin group, foreign group members: %d %s", rec.Code, rec.Body)
	}
}

func TestDirectoryAccessControl(t *testing.T) {
	t.Parallel()

	paths := []string{"/api/v1/user-functions", "/api/v1/groups/" + usersID + "/permissions"}

	env := newEnv(t)
	// Users are readable by every caller, so report creators can name the
	// users signing a report.
	if rec := env.get("/api/v1/users", "", proxyHeader, userSvcBackup); rec.Code != http.StatusOK {
		t.Errorf("non-admin /api/v1/users: %d %s", rec.Code, rec.Body)
	}

	for _, path := range paths {
		// svc-backup (groups services, backup) is authenticated but no admin.
		rec := env.get(path, "", proxyHeader, userSvcBackup)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "missing required group") {
			t.Errorf("non-admin %s: %d %s", path, rec.Code, rec.Body)
		}
	}

	// Without ADMIN_GROUP the endpoints are closed even to admins.
	closed := newEnvWithAdminGroup(t, "")

	token := closed.provider.Token(t, closed.provider.Claims())
	for _, path := range paths {
		rec := closed.get(path, token)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "no admin group configured") {
			t.Errorf("no admin group %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	// The audit log needs audit.view, which only the admin group holds.
	if rec := env.get("/api/v1/audit-log", "", proxyHeader, userSvcBackup); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "audit.view") {
		t.Errorf("non-admin audit log: %d %s", rec.Code, rec.Body)
	}

	if rec := closed.get("/api/v1/audit-log", token); rec.Code != http.StatusForbidden {
		t.Errorf("audit log without admin group: %d %s", rec.Code, rec.Body)
	}
	// Authentication still runs first.
	if rec := closed.get("/api/v1/audit-log", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated with no admin group: %d", rec.Code)
	}
	// Other endpoints are unaffected.
	if rec := closed.get(pathWhoami, token); rec.Code != http.StatusOK {
		t.Errorf("whoami with no admin group: %d", rec.Code)
	}
}

func TestAuditLog(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())

	rec := env.get("/api/v1/audit-log?entity_type=users&entity_id="+jdoeID+"&actor=jdoe&limit=10", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}

	want := `{"entries":[{"id":"0196f3a0-0000-7000-8000-0000000000e1","occurred_at":"` + storedAtJSON + `",` +
		`"actor":"jdoe","entity_type":"users","entity_id":"` + jdoeID + `","action":"update",` +
		`"changes":{"email":{"old":"old@example.com","new":"jdoe@example.com"}},"function":null,"scope":null}]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("body\n got %s\nwant %s", got, want)
	}
	// The service asks for one extra entry to detect a next page.
	if f := env.audit.filter(); f.EntityType != "users" || f.EntityID != jdoeID || f.Actor != userJDoe || f.Limit != 11 {
		t.Errorf("filter = %+v", f)
	}

	for _, q := range []string{"limit=x", "limit=-1", "entity_id=nope", "before=nope"} {
		if rec := env.get("/api/v1/audit-log?"+q, token); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400; body %s", q, rec.Code, rec.Body)
		}
	}
}

func TestTimestampFormat(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	rec := env.get("/api/v1/users", env.provider.Token(t, env.provider.Claims()))

	var body struct {
		Users []map[string]any `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Users) == 0 {
		t.Fatalf("decoding %s: %v", rec.Body, err)
	}

	ts := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)
	for _, field := range []string{"created_at", "updated_at"} {
		if v, _ := body.Users[0][field].(string); !ts.MatchString(v) {
			t.Errorf("%s = %q, want RFC 3339 UTC with milliseconds", field, v)
		}
	}
}

func TestDocsRedirect(t *testing.T) {
	t.Parallel()

	env := newEnv(t)
	for _, p := range []string{"/docs", "/docs/"} {
		rec := env.get(p, "")
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/docs/openapi.yaml" {
			t.Errorf("%s: got %d → %q", p, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestCORS(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	rec := env.get("/api/status", "", "Origin", "https://spa.example.com")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://spa.example.com" {
		t.Errorf("allowed origin: ACAO = %q", got)
	}

	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("allowed origin: ACAC = %q", got)
	}

	rec = env.get("/api/status", "", "Origin", "https://evil.example.com")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("disallowed origin: ACAO = %q", got)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, pathWhoami, nil)
	req.Header.Set("Origin", "https://spa.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	req.Header.Set("Access-Control-Request-Headers", "authorization")

	pre := httptest.NewRecorder()
	env.router.ServeHTTP(pre, req)

	if pre.Code != http.StatusNoContent || !strings.Contains(strings.ToLower(pre.Header().Get("Access-Control-Allow-Headers")), "authorization") {
		t.Errorf("preflight: %d %v", pre.Code, pre.Header())
	}

	if got := pre.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("preflight: ACAC = %q", got)
	}
}

func TestNewRouterRequiresDependencies(t *testing.T) {
	t.Parallel()

	_, err := httpdelivery.NewRouter(httpdelivery.Deps{})
	if err == nil {
		t.Fatal("NewRouter without dependencies succeeded")
	}

	for _, want := range []string{"identity service", "user function service", "readiness", "change feed", "shutdown context"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name the missing %s", err, want)
		}
	}
}
