package middleware_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeTokens struct {
	principal domain.Principal
	err       error
	got       string
}

func (f *fakeTokens) Authenticate(_ context.Context, raw string) (domain.Principal, error) {
	f.got = raw
	return f.principal, f.err
}

type fixedPermissions []string

func (f fixedPermissions) Permissions(context.Context, domain.Principal) (domain.PermissionSet, error) {
	return domain.NewPermissionSet(f...), nil
}

// newMCPEngine serves GET / behind AuthenticateMCP and Permissions, answering
// the subject and the permissions of the request context.
func newMCPEngine(v *fakeVerifier, tokens *fakeTokens, perms fixedPermissions) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	proxy, err := middleware.NewProxyAuth(proxyHeader, []string{"192.0.2.0/24"})
	if err != nil {
		panic(err)
	}
	r.GET("/", middleware.AuthenticateMCP(v, proxy, tokens), middleware.Permissions(perms), func(c *gin.Context) {
		p, _ := middleware.PrincipalFrom(c)
		c.String(http.StatusOK, p.Subject+" "+strings.Join(domain.PermissionsFrom(c.Request.Context()).Names(), ","))
	})
	return r
}

func TestAuthenticate_RejectsMCPTokens(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{principal: domain.Principal{Subject: "u1"}}
	rec := do(newEngine(v), "Bearer "+domain.MCPTokenPrefix+"secret")
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "only accepted on /api/v1/mcp") {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
	if v.gotToken != "" {
		t.Error("an MCP token must not reach the access token verifier")
	}
}

func TestAuthenticateMCP(t *testing.T) {
	t.Parallel()
	all := fixedPermissions{domain.PermissionMissionsClosedSearch, domain.PermissionMissionsClosedView}
	for _, tc := range []struct {
		name       string
		authz      string
		tokens     fakeTokens
		wantStatus int
		wantBody   string
	}{
		{
			name: "access token keeps every permission", authz: "Bearer jwt",
			wantStatus: http.StatusOK, wantBody: "jwt-user missions.closed.details,missions.closed.search,missions.closed.view",
		},
		{
			name: "MCP token without scopes", authz: "Bearer ugmcp_a",
			tokens:     fakeTokens{principal: domain.Principal{Subject: "tok-user", Token: &domain.TokenAuth{ID: "t1"}}},
			wantStatus: http.StatusOK, wantBody: "tok-user ",
		},
		{
			name: "MCP token scoped to search", authz: "Bearer ugmcp_a",
			tokens: fakeTokens{principal: domain.Principal{
				Subject: "tok-user",
				Token:   &domain.TokenAuth{ID: "t1", Scopes: []string{domain.PermissionMissionsClosedSearch}},
			}},
			wantStatus: http.StatusOK, wantBody: "tok-user missions.closed.search",
		},
		{
			name: "rejected MCP token", authz: "Bearer ugmcp_a",
			tokens:     fakeTokens{err: fmt.Errorf("%w: revoked", domain.ErrUnauthenticated)},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "token backend failure", authz: "Bearer ugmcp_a",
			tokens:     fakeTokens{err: errors.New("db down")},
			wantStatus: http.StatusServiceUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := &fakeVerifier{principal: domain.Principal{Subject: "jwt-user"}}
			tokens := tc.tokens
			rec := do(newMCPEngine(v, &tokens, all), tc.authz)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantBody != "" && rec.Body.String() != tc.wantBody {
				t.Errorf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
			isMCP := strings.HasPrefix(strings.TrimPrefix(tc.authz, "Bearer "), domain.MCPTokenPrefix)
			if isMCP && v.gotToken != "" {
				t.Error("an MCP token reached the access token verifier")
			}
			if !isMCP && tokens.got != "" {
				t.Error("an access token reached the MCP token authenticator")
			}
		})
	}
}

// A token never gets more than its owner holds, whatever its scopes.
func TestPermissions_TokenScopesNeverExceedOwner(t *testing.T) {
	t.Parallel()
	tokens := &fakeTokens{principal: domain.Principal{
		Subject: "tok-user",
		Token:   &domain.TokenAuth{ID: "t1", Scopes: []string{domain.PermissionMissionsClosedView}},
	}}
	rec := do(newMCPEngine(&fakeVerifier{}, tokens, nil), "Bearer ugmcp_a")
	if rec.Code != http.StatusOK || rec.Body.String() != "tok-user " {
		t.Errorf("got %d %q", rec.Code, rec.Body.String())
	}
}
