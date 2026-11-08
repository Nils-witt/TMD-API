package http_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc/oidctest"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const (
	clientID    = "spa-client"
	proxyHeader = "X-SSL-Client-DN"
)

// directoryUsers are the users known to the fake LDAP directory.
var directoryUsers = []domain.User{
	{ID: "uuid-jdoe", Username: "jdoe", Email: "jdoe@example.com", Groups: []domain.Group{{ID: "cn=users,ou=groups", Name: "users"}}},
	{ID: "uuid-svc", Username: "svc-backup", Name: "Backup service", Groups: []domain.Group{{ID: "cn=services,ou=groups", Name: "services"}, {ID: "cn=backup,ou=groups", Name: "backup"}}},
}

type memDir struct{}

func (memDir) FindByUsername(_ context.Context, name string) (domain.User, error) {
	for _, u := range directoryUsers {
		if strings.EqualFold(u.Username, name) { // LDAP cn matching is case-insensitive
			return u, nil
		}
	}
	return domain.User{}, domain.ErrUserNotFound
}

func (memDir) FindByID(_ context.Context, id string) (domain.User, error) {
	for _, u := range directoryUsers {
		if u.ID == id {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrUserNotFound
}

type memRepo struct {
	mu    sync.Mutex
	users map[string]domain.User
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

func (r *memRepo) Upsert(_ context.Context, u domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.users[u.ID] = u
	return nil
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

func (r *memRepo) SetDisabled(context.Context, string, bool) error { return nil }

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

type testEnv struct {
	router   *gin.Engine
	provider *oidctest.Provider
}

// adminGroup is the ADMIN_GROUP of the test router; the default test token
// (jdoe) is a member, svc-backup is not.
const adminGroup = "admins"

func newEnv(t *testing.T) testEnv {
	t.Helper()
	return newEnvWithAdminGroup(t, adminGroup)
}

func newEnvWithAdminGroup(t *testing.T, admin string) testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	p := oidctest.New(t, clientID)
	v, err := oidc.NewVerifier(t.Context(), oidc.Options{Issuer: p.Issuer(), Audience: clientID})
	if err != nil {
		t.Fatal(err)
	}
	ep := v.Endpoints()
	d, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint, TokenURL: ep.TokenEndpoint,
		ClientID: clientID, Scopes: []string{"openid", "profile", "email"},
		ProxyAuthHeader: proxyHeader,
	})
	if err != nil {
		t.Fatal(err)
	}
	users := newMemRepo()
	r, err := httpdelivery.NewRouter(httpdelivery.Deps{
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:            usecase.NewAuthService(v, users, memDir{}),
		ProxyAuthHeader: proxyHeader,
		Identity:        usecase.NewIdentityService(),
		Groups:          usecase.NewGroupService(memGroups{users: users}),
		Users:           usecase.NewUserService(users),
		AdminGroup:      admin,
		AuthConfig: handler.AuthConfig{
			Issuer: ep.Issuer, ClientID: clientID, Audience: clientID,
			Scopes:                []string{"openid", "profile", "email"},
			AuthorizationEndpoint: ep.AuthorizationEndpoint, TokenEndpoint: ep.TokenEndpoint,
		},
		Docs:           d,
		AllowedOrigins: []string{"https://spa.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return testEnv{router: r, provider: p}
}

func (e testEnv) get(path, token string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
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
		{"health", "/api/health", "", 200, `"status":"ok"`},
		{"whoami unauthenticated", "/api/v1/whoami", "", 401, `"status":401`},
		{"whoami invalid token", "/api/v1/whoami", "garbage", 401, `invalid or expired`},
		{"whoami", "/api/v1/whoami", token, 200, `"username":"jdoe"`},
		{"auth config", "/auth/config", "", 200, `"client_id":"spa-client"`},
		{"auth me unauthenticated", "/auth/me", "", 401, ""},
		{"auth me", "/auth/me", token, 200, `"preferred_username":"jdoe"`},
		{"docs index", "/docs/", "", 200, `swagger-ui-bundle.js`},
		{"docs spec", "/docs/openapi.yaml", "", 200, `tokenUrl: "` + env.provider.Issuer() + `token/"`},
		{"docs initializer", "/docs/swagger-initializer.js", "", 200, `"clientId":"spa-client"`},
		{"docs asset", "/docs/swagger-ui.css", "", 200, ""},
		{"docs redirect page", "/docs/oauth2-redirect.html", "", 200, "oauth2-redirect.js"},
		{"docs hidden file", "/docs/VERSION", "", 404, ""},
		{"docs traversal", "/docs/../../go.mod", "", 404, ""},
		{"not found", "/nope", "", 404, `"status":404`},
		{"docs proxy scheme", "/docs/openapi.yaml", "", 200, `name: "X-SSL-Client-DN"`},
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
	rec := env.get("/api/v1/whoami", env.provider.Token(t, env.provider.Claims()))
	var p domain.Principal
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Subject != "user-123" || len(p.Groups) != 2 {
		t.Errorf("unexpected principal %+v", p)
	}
}

func TestProxyAuth(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())

	tests := []struct {
		name     string
		dn       string
		token    string
		status   int
		contains string
	}{
		{"whoami via cert", "CN=svc-backup,OU=Services,O=Example", "", 200, `"username":"svc-backup"`},
		{"cert groups from LDAP", "CN=svc-backup,O=Example", "", 200, `"groups":["services","backup"]`},
		{"cert wins over bearer", "CN=svc-backup,O=Example", token, 200, `"sub":"uuid-svc"`},
		{"CN matched lowercase", "CN=SVC-Backup,O=Example", "", 200, `"username":"svc-backup"`},
		{"unknown CN", "CN=mallory,O=Example", "", 401, `unknown client certificate user`},
		{"unknown CN no bearer fallback", "CN=mallory,O=Example", token, 401, `unknown client certificate user`},
		{"malformed DN", "garbage", token, 401, `invalid client certificate subject`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := env.get("/api/v1/whoami", tc.token, proxyHeader, tc.dn)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}
		})
	}

	rec := env.get("/auth/me", "", proxyHeader, "CN=svc-backup")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"claims":{}`) || strings.Contains(rec.Body.String(), "expires_at") {
		t.Errorf("auth/me via cert: %d %s", rec.Code, rec.Body)
	}
}

func TestBearerUserMustExistInLDAP(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	claims := env.provider.Claims()
	claims["preferred_username"] = "not-in-ldap"
	rec := env.get("/api/v1/whoami", env.provider.Token(t, claims))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
}

func TestGroups(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())
	// Import svc-backup (groups services and backup) via its certificate.
	if rec := env.get("/api/v1/whoami", "", proxyHeader, "CN=svc-backup"); rec.Code != http.StatusOK {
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
			`{"groups":[{"id":"cn=backup,ou=groups","name":"backup"},{"id":"cn=services,ou=groups","name":"services"},{"id":"cn=users,ou=groups","name":"users"}]}`,
		},
		{"members unauthenticated", "/api/v1/groups/cn=users,ou=groups/members", "", 401, ""},
		{
			"members", "/api/v1/groups/cn=users,ou=groups/members", token, 200,
			`{"group":{"id":"cn=users,ou=groups","name":"users"},"members":[{"id":"uuid-jdoe","username":"jdoe","email":"jdoe@example.com","disabled":false}]}`,
		},
		{"members url-encoded, any case", "/api/v1/groups/CN%3DBackup%2C%20OU%3Dgroups/members", token, 200, `"username":"svc-backup"`},
		{"members unknown group", "/api/v1/groups/cn=nope/members", token, 404, `group not found`},
		{"members invalid DN", "/api/v1/groups/not%20a%20dn/members", token, 404, `group not found`},
		{"members encoded slash", "/api/v1/groups/cn=a%2Fb/members", token, 404, `group not found`},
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
	if rec := env.get("/api/v1/whoami", "", proxyHeader, "CN=svc-backup"); rec.Code != http.StatusOK {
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
		{"list", "/api/v1/users", token, 200, `{"users":[{"id":"uuid-jdoe","username":"jdoe","email":"jdoe@example.com","disabled":false,"groups":[{"id":"cn=users,ou=groups","name":"users"}]},{"id":"uuid-svc","username":"svc-backup",`},
		{"get", "/api/v1/users/uuid-svc", token, 200, `{"id":"uuid-svc","username":"svc-backup","name":"Backup service","disabled":false,"groups":[{"id":"cn=services,ou=groups","name":"services"},{"id":"cn=backup,ou=groups","name":"backup"}]}`},
		{"get unknown", "/api/v1/users/nope", token, 404, `user not found`},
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

func TestDirectoryAccessControl(t *testing.T) {
	t.Parallel()
	paths := []string{"/api/v1/users", "/api/v1/users/uuid-jdoe", "/api/v1/groups", "/api/v1/groups/cn=users,ou=groups/members"}

	env := newEnv(t)
	for _, path := range paths {
		// svc-backup (groups services, backup) is authenticated but no admin.
		rec := env.get(path, "", proxyHeader, "CN=svc-backup")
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
	// Authentication still runs first.
	if rec := closed.get("/api/v1/users", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated with no admin group: %d", rec.Code)
	}
	// Other endpoints are unaffected.
	if rec := closed.get("/api/v1/whoami", token); rec.Code != http.StatusOK {
		t.Errorf("whoami with no admin group: %d", rec.Code)
	}
}

func TestDocsRedirect(t *testing.T) {
	t.Parallel()
	rec := newEnv(t).get("/docs", "")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/docs/" {
		t.Errorf("got %d → %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestCORS(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	rec := env.get("/api/health", "", "Origin", "https://spa.example.com")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://spa.example.com" {
		t.Errorf("allowed origin: ACAO = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("allowed origin: ACAC = %q", got)
	}

	rec = env.get("/api/health", "", "Origin", "https://evil.example.com")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("disallowed origin: ACAO = %q", got)
	}

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/whoami", nil)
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
