package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-kit/tokens/apitoken"
	"nilswitt.dev/tmd-kit/tokens/mcptoken"
	"nilswitt.dev/tmd-kit/tokens/tokenhttp"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/kittokens"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// Paths of the token routes.
//
//nolint:gosec // G101: paths, not credentials
const (
	pathAPITokens = "/api/tokens"
	pathMCPTokens = "/api/mcp-tokens"
)

// tokenCall sends body to path as the caller authz identifies: "proxy"
// (svc-backup by client certificate) or "bearer:<raw>".
func tokenCall(t *testing.T, env testEnv, method, path, authz, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()

	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}

	req := httptest.NewRequestWithContext(t.Context(), method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	switch {
	case authz == "proxy":
		req.Header.Set(proxyHeader, userSvcBackup)
	case strings.HasPrefix(authz, "bearer:"):
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(authz, "bearer:"))
	}

	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	var out map[string]any

	_ = json.Unmarshal(rec.Body.Bytes(), &out)

	return rec, out
}

// withTokens serves tmd-kit's tokens from a throwaway PostgreSQL database,
// with MCP enabled. The test is skipped without Docker.
func withTokens(t *testing.T) func(*httpdelivery.Deps) {
	t.Helper()

	return withTokenPool(t, pgtest.NewPool(t))
}

// withTokenPool serves tmd-kit's tokens from pool, with MCP enabled. A nil
// pool routes them for tests that send no token requests.
func withTokenPool(t *testing.T, pool *pgxpool.Pool) func(*httpdelivery.Deps) {
	t.Helper()

	return func(d *httpdelivery.Deps) {
		auth, ok := d.Auth.(*usecase.AuthService)
		if !ok {
			t.Fatalf("Deps.Auth is a %T", d.Auth)
		}

		api := apitoken.New(pool, domain.ServiceName, nil)

		mcp, err := mcptoken.New(pool, mcptoken.Options{
			Service: domain.ServiceName, Scopes: kittokens.Scopes(), Authorizer: kittokens.NewAuthorizer(auth, d.Identity),
		})
		if err != nil {
			t.Fatal(err)
		}

		d.MCPEnabled = true
		d.Tokens = &httpdelivery.Tokens{
			Routes:        tokenhttp.Options{APITokens: api, MCPTokens: mcp},
			Authenticator: kittokens.NewAuthenticator(api, mcp, auth),
			Owners:        auth,
		}
	}
}

// linkedClaims are jdoe's claims with the subject the identity provider
// must send: the directory ID.
func linkedClaims(env testEnv) map[string]any {
	claims := env.provider.Claims()
	claims["sub"] = dirJDoe

	return claims
}

func TestTokens_WithoutTokenSupport(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	jwt := "bearer:" + env.provider.Token(t, linkedClaims(env))
	if rec, _ := tokenCall(t, env, http.MethodGet, pathAPITokens, jwt, ""); rec.Code != http.StatusNotFound {
		t.Errorf("token routes: %d, want 404", rec.Code)
	}

	if rec, _ := tokenCall(t, env, http.MethodGet, pathWhoami, "bearer:tmd_api_api_x", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("api token: %d, want 401", rec.Code)
	}
}

func TestTokens_APITokens(t *testing.T) {
	t.Parallel()

	users := newMemRepo()
	env := newEnvWithUsers(t, adminGroup, users, withTokens(t))
	jwt := "bearer:" + env.provider.Token(t, linkedClaims(env))

	rec, created := tokenCall(t, env, http.MethodPost, pathAPITokens, jwt, `{"name":"Script"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}

	secret := "bearer:" + testutil.As[string](t, created["token"])
	id := testutil.As[string](t, created["id"])

	if created["owner"] != dirJDoe || !strings.HasPrefix(secret, "bearer:tmd_api_api_") {
		t.Errorf("created: %v", created)
	}

	// The token acts as its owner, but never on the MCP endpoint, and never
	// manages tokens.
	if rec, got := tokenCall(t, env, http.MethodGet, pathWhoami, secret, ""); rec.Code != http.StatusOK || got["username"] != userJDoe {
		t.Errorf("whoami with the token: %d %s", rec.Code, rec.Body)
	}

	for _, call := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{http.MethodGet, pathAPITokens, ""},
		{http.MethodPost, pathAPITokens, `{"name":"more"}`},
	} {
		if rec, _ := tokenCall(t, env, call.method, call.path, secret, call.body); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with the token: %d", call.method, call.path, rec.Code)
		}
	}

	if _, list := tokenCall(t, env, http.MethodGet, pathAPITokens, jwt, ""); len(testutil.As[[]any](t, list["tokens"])) != 1 {
		t.Errorf("list: %v", list)
	}

	// A disabled owner's token stops working.
	setDisabled(users, userJDoe, true)

	if rec, _ := tokenCall(t, env, http.MethodGet, pathWhoami, secret, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("disabled owner: %d, want 401", rec.Code)
	}

	setDisabled(users, userJDoe, false)

	if rec, _ := tokenCall(t, env, http.MethodDelete, pathAPITokens+"/"+id, jwt, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}

	if rec, _ := tokenCall(t, env, http.MethodGet, pathWhoami, secret, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked token: %d, want 401", rec.Code)
	}
}

func TestTokens_MCPTokens(t *testing.T) {
	t.Parallel()

	env := newEnvWithUsers(t, adminGroup, newMemRepo(), withTokens(t))
	jwt := "bearer:" + env.provider.Token(t, linkedClaims(env))

	_, scopes := tokenCall(t, env, http.MethodGet, pathMCPTokens+"/scopes", jwt, "")
	if got := testutil.As[[]any](t, scopes["scopes"]); len(got) != len(domain.GrantablePermissions)+1 {
		t.Errorf("scopes: %d, want the grantable permissions and the user function", len(got))
	}

	for name, body := range map[string]string{
		"unknown scope":             `{"name":"x","scopes":["missions.fly"]}`,
		"no scope":                  `{"name":"x","scopes":[]}`,
		"all permissions function":  `{"name":"x","scopes":["function:all@global"]}`,
		"function jdoe cannot work": `{"name":"x","scopes":["function:0196f3a0-0000-7000-8000-00000000ffff@global"]}`,
	} {
		if rec, _ := tokenCall(t, env, http.MethodPost, pathMCPTokens, jwt, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, rec.Code, rec.Body)
		}
	}

	rec, created := tokenCall(t, env, http.MethodPost, pathMCPTokens, jwt, `{"name":"Claude","scopes":["missions.view"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}

	secret := testutil.As[string](t, created["token"])
	if !strings.HasPrefix(secret, "tmd_api_mcp_") {
		t.Errorf("secret %q", secret)
	}

	// Only on the MCP endpoint.
	if rec, _ := tokenCall(t, env, http.MethodGet, pathWhoami, "bearer:"+secret, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("whoami with an MCP token: %d, want 401", rec.Code)
	}

	tools, err := mcpSession(t, env.router, secret).ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) == 0 {
		t.Errorf("tools with the MCP token: %v %v", tools, err)
	}
}

func TestTokens_WhoMayManage(t *testing.T) {
	t.Parallel()

	env := newEnvWithUsers(t, adminGroup, newMemRepo(), withTokens(t))

	unlinked := "bearer:" + env.provider.Token(t, env.provider.Claims()) // sub "user-123"
	member := linkedClaims(env)
	member["groups"] = []string{groupUsers}

	for _, tc := range []struct {
		name, method, path, authz, body string
		status                          int
	}{
		{"subject is not the directory id", http.MethodPost, pathAPITokens, unlinked, `{"name":"x"}`, http.StatusForbidden},
		{"client certificate", http.MethodGet, pathAPITokens, "proxy", "", http.StatusForbidden},
		{"read-only issuer", http.MethodGet, pathAPITokens, "bearer:" + env.readOnly.Token(t, env.readOnly.Claims()), "", http.StatusForbidden},
		{"service accounts for members", http.MethodGet, "/api/service-accounts/backup/tokens", "bearer:" + env.provider.Token(t, member), "", http.StatusForbidden},
		{"the API has no service accounts", http.MethodGet, "/api/service-accounts/backup/tokens", "bearer:" + env.provider.Token(t, linkedClaims(env)), "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if rec, _ := tokenCall(t, env, tc.method, tc.path, tc.authz, tc.body); rec.Code != tc.status {
				t.Errorf("got %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}

// setDisabled sets whether the stored user username is disabled.
func setDisabled(users *memRepo, username string, disabled bool) {
	users.mu.Lock()
	defer users.mu.Unlock()

	for id, u := range users.users {
		if u.Username == username {
			u.Disabled = disabled
			users.users[id] = u
		}
	}
}

// TestTokens_Limits checks that only a recent sign-in issues a token, and
// that none outlives the configured lifetime.
func TestTokens_Limits(t *testing.T) {
	t.Parallel()

	env := newEnvWithUsers(t, adminGroup, newMemRepo(), withTokens(t), func(d *httpdelivery.Deps) {
		d.Tokens.Routes.Config = tokenhttp.Config{MaxLifetime: 24 * time.Hour, LoginMaxAge: 15 * time.Minute}
	})

	old := linkedClaims(env)
	old["auth_time"] = time.Now().Add(-time.Hour).Unix()

	rec, problem := tokenCall(t, env, http.MethodPost, pathAPITokens, "bearer:"+env.provider.Token(t, old), `{"name":"x"}`)
	if rec.Code != http.StatusForbidden || problem["type"] != tokenhttp.ProblemLoginRequired {
		t.Errorf("old sign-in: %d %s", rec.Code, rec.Body)
	}

	rec, created := tokenCall(t, env, http.MethodPost, pathAPITokens, "bearer:"+env.provider.Token(t, linkedClaims(env)), `{"name":"x"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("recent sign-in: %d %s", rec.Code, rec.Body)
	}

	expires, err := time.Parse(time.RFC3339, testutil.As[string](t, created["expires_at"]))
	if err != nil || time.Until(expires) > 24*time.Hour {
		t.Errorf("expires %v (%v), want within a day", expires, err)
	}
}
