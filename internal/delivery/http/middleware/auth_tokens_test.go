package middleware_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/auth"

	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/domain"
)

// Bearer tokens of each kind the middleware tells apart by prefix.
//
//nolint:gosec // G101: fake tokens the tests send
const (
	authAPIToken      = "Bearer tmd_api_api_secret"
	authMCPToken      = "Bearer tmd_api_mcp_secret"
	authOtherAPIToken = "Bearer tmd_tiles_api_secret"
	authAccessToken   = "Bearer jwt"
)

// fakeTokens authenticates every token of a kind as principal, or fails
// with err, and records which kind it was asked for.
type fakeTokens struct {
	principal domain.Principal
	err       error
	got       []string
}

func (f *fakeTokens) AuthenticateAPIToken(_ context.Context, raw string) (domain.Principal, error) {
	f.got = append(f.got, "api:"+raw)
	return f.principal, f.err
}

func (f *fakeTokens) AuthenticateMCPToken(_ context.Context, raw string) (domain.Principal, error) {
	f.got = append(f.got, "mcp:"+raw)
	return f.principal, f.err
}

type fixedPermissions []string

// Resolve grants f, limited to the scopes of an MCP token as
// usecase.IdentityService does.
func (f fixedPermissions) Resolve(_ context.Context, p domain.Principal, _ string) (domain.PermissionSet, *domain.Session, error) {
	set := domain.NewPermissionSet(f...)
	if p.Token != nil {
		set = set.Intersect(p.Token.Scopes)
	}

	return set, nil, nil
}

func (fixedPermissions) IsAdmin(domain.Principal) bool { return false }

// newTokenEngine serves GET / behind authn (Authenticate, or AuthenticateMCP
// with mcp) and Permissions, answering the subject, the permissions and the
// tmd-kit principal's method of the request.
func newTokenEngine(v *fakeVerifier, tokens middleware.TokenAuthenticator, mcp bool, perms fixedPermissions) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()

	proxy, err := middleware.NewProxyAuth(proxyHeader, []string{"192.0.2.0/24"})
	if err != nil {
		panic(err)
	}

	authn := middleware.Authenticate(v, proxy, tokens)
	if mcp {
		authn = middleware.AuthenticateMCP(v, proxy, tokens)
	}

	r.GET("/", authn, middleware.Permissions(perms), func(c *gin.Context) {
		p, _ := middleware.PrincipalFrom(c)
		kp, _ := auth.From(c)
		c.String(http.StatusOK, p.Subject+" "+strings.Join(domain.PermissionsFrom(c.Request.Context()).Names(), ",")+" "+string(kp.Method))
	})

	return r
}

func TestAuthenticate_StaticTokens(t *testing.T) {
	t.Parallel()

	owner := domain.Principal{Subject: "owner-sub", APITokenID: "t1"}
	for _, tc := range []struct {
		name       string
		authz      string
		noTokens   bool
		tokens     fakeTokens
		wantStatus int
		wantBody   string
		wantGot    []string
		wantVerify bool
	}{
		{
			name: "api token acts as its owner", authz: authAPIToken, tokens: fakeTokens{principal: owner},
			wantStatus: http.StatusOK, wantBody: "owner-sub workflows.view api_token", wantGot: []string{"api:tmd_api_api_secret"},
		},
		{
			name: "access token", authz: authAccessToken,
			wantStatus: http.StatusOK, wantBody: "jwt-user workflows.view oidc", wantVerify: true,
		},
		{
			name: "mcp token outside the mcp endpoint", authz: authMCPToken,
			wantStatus: http.StatusUnauthorized, wantBody: "only accepted on /api/v1/mcp",
		},
		{
			name: "another service's token", authz: authOtherAPIToken,
			wantStatus: http.StatusUnauthorized, wantBody: "not a token of this service",
		},
		{
			name: "api token without token support", authz: authAPIToken, noTokens: true,
			wantStatus: http.StatusUnauthorized, wantBody: "not set up",
		},
		{
			name: "rejected api token", authz: authAPIToken,
			tokens:     fakeTokens{err: fmt.Errorf("%w: revoked", domain.ErrUnauthenticated)},
			wantStatus: http.StatusUnauthorized, wantBody: "invalid or expired", wantGot: []string{"api:tmd_api_api_secret"},
		},
		{
			name: "token backend failure", authz: authAPIToken, tokens: fakeTokens{err: errors.New("db down")},
			wantStatus: http.StatusServiceUnavailable, wantGot: []string{"api:tmd_api_api_secret"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			v := &fakeVerifier{principal: domain.Principal{Subject: "jwt-user"}}
			tokens := tc.tokens

			var static middleware.TokenAuthenticator = &tokens
			if tc.noTokens {
				static = nil
			}

			rec := do(newTokenEngine(v, static, false, fixedPermissions{domain.PermissionWorkflowsView}), tc.authz)
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("got %d %q, want %d with %q", rec.Code, rec.Body.String(), tc.wantStatus, tc.wantBody)
			}

			if strings.Join(tokens.got, " ") != strings.Join(tc.wantGot, " ") {
				t.Errorf("token authenticator got %v, want %v", tokens.got, tc.wantGot)
			}

			if (v.gotToken != "") != tc.wantVerify {
				t.Errorf("access token verifier got %q", v.gotToken)
			}
		})
	}
}

func TestAuthenticateMCP(t *testing.T) {
	t.Parallel()

	all := fixedPermissions{domain.PermissionWorkflowsView, domain.PermissionWorkflowsManage}
	for _, tc := range []struct {
		name       string
		authz      string
		tokens     fakeTokens
		wantStatus int
		wantBody   string
	}{
		{
			name: "access token keeps every permission", authz: authAccessToken,
			wantStatus: http.StatusOK, wantBody: "jwt-user workflows.edit,workflows.manage,workflows.view oidc",
		},
		{
			name: "mcp token without scopes", authz: authMCPToken,
			tokens:     fakeTokens{principal: domain.Principal{Subject: "tok-user", Token: &domain.TokenAuth{ID: "t1"}}},
			wantStatus: http.StatusOK, wantBody: "tok-user  mcp_token",
		},
		{
			name: "mcp token scoped to reading workflows", authz: authMCPToken,
			tokens: fakeTokens{principal: domain.Principal{
				Subject: "tok-user",
				Token:   &domain.TokenAuth{ID: "t1", Scopes: []string{domain.PermissionWorkflowsView}},
			}},
			wantStatus: http.StatusOK, wantBody: "tok-user workflows.view mcp_token",
		},
		{
			name: "api token on the mcp endpoint", authz: authAPIToken,
			wantStatus: http.StatusUnauthorized, wantBody: "not accepted on the MCP endpoint",
		},
		{
			name: "rejected mcp token", authz: authMCPToken,
			tokens:     fakeTokens{err: fmt.Errorf("%w: revoked", domain.ErrUnauthenticated)},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "token backend failure", authz: authMCPToken,
			tokens:     fakeTokens{err: errors.New("db down")},
			wantStatus: http.StatusServiceUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			v := &fakeVerifier{principal: domain.Principal{Subject: "jwt-user"}}
			tokens := tc.tokens

			rec := do(newTokenEngine(v, &tokens, true, all), tc.authz)
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("got %d %q, want %d with %q", rec.Code, rec.Body.String(), tc.wantStatus, tc.wantBody)
			}

			if tc.authz != authAccessToken && v.gotToken != "" {
				t.Error("a static token reached the access token verifier")
			}
		})
	}
}

// A token never gets more than its owner holds, whatever its scopes.
func TestPermissions_TokenScopesNeverExceedOwner(t *testing.T) {
	t.Parallel()

	tokens := &fakeTokens{principal: domain.Principal{
		Subject: "tok-user",
		Token:   &domain.TokenAuth{ID: "t1", Scopes: []string{domain.PermissionWorkflowsView}},
	}}

	rec := do(newTokenEngine(&fakeVerifier{}, tokens, true, nil), authMCPToken)
	if rec.Code != http.StatusOK || rec.Body.String() != "tok-user  mcp_token" {
		t.Errorf("got %d %q", rec.Code, rec.Body.String())
	}
}

// fakeSubjects resolves subjects to principals.
type fakeSubjects struct {
	users map[string]domain.Principal
	err   error
}

func (f fakeSubjects) AuthenticateSubject(_ context.Context, sub string) (domain.Principal, error) {
	if f.err != nil {
		return domain.Principal{}, f.err
	}

	p, ok := f.users[sub]
	if !ok {
		return domain.Principal{}, fmt.Errorf("%w: unknown subject", domain.ErrUnauthenticated)
	}

	return p, nil
}

func TestRequireLinkedSubject(t *testing.T) {
	t.Parallel()

	users := fakeSubjects{users: map[string]domain.Principal{
		"jdoe-uuid": {Subject: "jdoe-uuid", Username: "jdoe"},
		"anna-uuid": {Subject: "anna-uuid", Username: "anna"},
	}}
	signedIn := func(sub, username string) domain.Principal {
		return domain.Principal{Subject: sub, Username: username, Claims: map[string]any{"sub": sub}}
	}

	for _, tc := range []struct {
		name       string
		authz      string
		principal  domain.Principal
		users      fakeSubjects
		wantStatus int
	}{
		{name: "subject is the user's directory id", authz: authAccessToken, principal: signedIn("jdoe-uuid", "JDoe"), users: users, wantStatus: http.StatusOK},
		{name: "subject names nobody", authz: authAccessToken, principal: signedIn("authentik-hash", "jdoe"), users: users, wantStatus: http.StatusForbidden},
		{name: "subject names another user", authz: authAccessToken, principal: signedIn("anna-uuid", "jdoe"), users: users, wantStatus: http.StatusForbidden},
		{name: "backend failure", authz: authAccessToken, principal: signedIn("jdoe-uuid", "jdoe"), users: fakeSubjects{err: errors.New("db down")}, wantStatus: http.StatusServiceUnavailable},
		// tokenhttp refuses static tokens itself.
		{name: "static tokens pass", authz: authAPIToken, principal: domain.Principal{Subject: "nobody", APITokenID: "t1"}, users: users, wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gin.SetMode(gin.TestMode)

			v := &fakeVerifier{principal: tc.principal}
			r := gin.New()
			r.GET("/", middleware.Authenticate(v, middleware.ProxyAuth{}, &fakeTokens{principal: tc.principal}),
				middleware.RequireLinkedSubject(tc.users), func(c *gin.Context) { c.Status(http.StatusOK) })

			if rec := do(r, tc.authz); rec.Code != tc.wantStatus {
				t.Errorf("got %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}
