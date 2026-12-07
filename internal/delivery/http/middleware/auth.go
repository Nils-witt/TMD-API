// Package middleware contains gin middleware for the HTTP delivery layer.
package middleware

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/dn"
	"nilswitt.dev/tmd-api/internal/domain"
)

const principalKey = "auth.principal"

var errInvalidSubject = errors.New("invalid client certificate subject")

// Authenticator authenticates callers. Implementations must return an error
// wrapping domain.ErrUnauthenticated when the caller is not allowed in; any
// other error is treated as a backend failure.
type Authenticator interface {
	AuthenticateBearer(ctx context.Context, rawToken string) (domain.Principal, error)
	AuthenticateUsername(ctx context.Context, username string) (domain.Principal, error)
}

// MCPTokenAuthenticator authenticates static MCP tokens (domain.MCPTokenPrefix).
// Errors must wrap domain.ErrUnauthenticated when the token is not accepted;
// any other error is treated as a backend failure.
type MCPTokenAuthenticator interface {
	Authenticate(ctx context.Context, rawToken string) (domain.Principal, error)
}

// Authenticate identifies the caller and stores the resulting
// domain.Principal in the context.
//
// If proxy authentication is enabled and a trusted proxy forwarded the
// client certificate subject DN (see ProxyAuth), the first CN is used as
// username, and on any failure the request is rejected without falling back
// to the Authorization header. Otherwise a valid
// "Authorization: Bearer <token>" header is required. Static MCP tokens are
// rejected; only AuthenticateMCP accepts them.
func Authenticate(a Authenticator, proxy ProxyAuth) gin.HandlerFunc {
	return authenticate(a, proxy, nil)
}

// AuthenticateMCP is Authenticate that also accepts the static MCP tokens of
// tokens, for the MCP endpoint only. The principal of such a token carries
// its scopes (domain.Principal.Token), which Permissions applies.
func AuthenticateMCP(a Authenticator, proxy ProxyAuth, tokens MCPTokenAuthenticator) gin.HandlerFunc {
	return authenticate(a, proxy, tokens)
}

func authenticate(a Authenticator, proxy ProxyAuth, tokens MCPTokenAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		if v, ok := proxy.Subject(c.Request); ok {
			authenticateProxy(c, a, v)
			return
		}

		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			c.Header("WWW-Authenticate", `Bearer`)
			problem.Write(c, http.StatusUnauthorized, "missing bearer token")

			return
		}

		var (
			p   domain.Principal
			err error
		)

		switch {
		case !strings.HasPrefix(raw, domain.MCPTokenPrefix):
			p, err = a.AuthenticateBearer(c.Request.Context(), raw)
		case tokens == nil:
			c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(c, http.StatusUnauthorized, "MCP tokens are only accepted on /api/v1/mcp")

			return
		default:
			p, err = tokens.Authenticate(c.Request.Context(), raw)
		}

		if err != nil {
			if !errors.Is(err, domain.ErrUnauthenticated) {
				backendFailure(c, err)
				return
			}

			slog.DebugContext(c.Request.Context(), "bearer authentication rejected", "error", err)
			c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(c, http.StatusUnauthorized, "invalid or expired access token")

			return
		}

		if p.ReadOnly && !readOnlyAllowed(c) {
			c.Header("WWW-Authenticate", `Bearer error="insufficient_scope"`)
			problem.Write(c, http.StatusForbidden, "a token of a read-only issuer may only read")

			return
		}

		setPrincipal(c, p)
		c.Next()
	}
}

// fullAccessRoutes are the route prefixes a read-only principal may not read
// either: MCP tokens, which outlive the access token, are managed only with
// full access, as in tmd-kit.
var fullAccessRoutes = []string{"/api/v1/me/mcp-tokens", "/api/v1/mcp-tokens"}

// readOnlyAllowed reports whether a read-only principal (the access token of
// one of OIDC_READONLY_ISSUERS) may make the request: GET and HEAD only, so
// it changes nothing. The use cases give it its user's personal permissions
// only (usecase.IdentityService.Access). The route template is matched
// rather than the path, so no spelling of a path reaches another route.
func readOnlyAllowed(c *gin.Context) bool {
	if m := c.Request.Method; m != http.MethodGet && m != http.MethodHead {
		return false
	}

	route := c.FullPath()

	return !slices.ContainsFunc(fullAccessRoutes, func(prefix string) bool {
		return route == prefix || strings.HasPrefix(route, prefix+"/")
	})
}

func authenticateProxy(c *gin.Context, a Authenticator, subjectDN string) {
	p, err := ProxyPrincipal(c.Request.Context(), a, subjectDN)
	if err != nil {
		WriteProxyError(c, err)
		return
	}

	setPrincipal(c, p)
	c.Next()
}

// ProxyPrincipal authenticates the user named by the first CN of subjectDN,
// the client certificate subject forwarded by the reverse proxy. Errors wrap
// domain.ErrUnauthenticated unless the identity backend failed.
func ProxyPrincipal(ctx context.Context, a Authenticator, subjectDN string) (domain.Principal, error) {
	cn, err := dn.FirstCN(subjectDN)
	if err != nil {
		return domain.Principal{}, fmt.Errorf("%w: %w: %w", domain.ErrUnauthenticated, errInvalidSubject, err)
	}

	p, err := a.AuthenticateUsername(ctx, cn)
	if err != nil && errors.Is(err, domain.ErrUnauthenticated) {
		return domain.Principal{}, fmt.Errorf("%w: unknown client certificate user %q: %w", domain.ErrUnauthenticated, cn, err)
	}

	return p, err
}

// WriteProxyError answers a request whose ProxyPrincipal failed.
func WriteProxyError(c *gin.Context, err error) {
	if !errors.Is(err, domain.ErrUnauthenticated) {
		backendFailure(c, err)
		return
	}

	slog.DebugContext(c.Request.Context(), "client certificate rejected", "error", err)

	detail := "unknown client certificate user"
	if errors.Is(err, errInvalidSubject) {
		detail = "invalid client certificate subject"
	}

	problem.Write(c, http.StatusUnauthorized, detail)
}

// setPrincipal stores p for PrincipalFrom and makes its username the actor of
// changes made while handling the request (domain.WithActor).
func setPrincipal(c *gin.Context, p domain.Principal) {
	c.Set(principalKey, p)

	if p.Username != "" {
		c.Request = c.Request.WithContext(domain.WithActor(c.Request.Context(), domain.NormalizeUsername(p.Username)))
	}
}

func backendFailure(c *gin.Context, err error) {
	slog.ErrorContext(c.Request.Context(), "authentication backend failure", "error", err)
	problem.Write(c, http.StatusServiceUnavailable, "identity backend unavailable")
}

// RequireGroup allows the request only if the authenticated principal is a
// member of group. It must run after Authenticate.
func RequireGroup(group string) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok {
			problem.Write(c, http.StatusUnauthorized, "not authenticated")
			return
		}

		if !p.InGroup(group) {
			c.Header("WWW-Authenticate", `Bearer error="insufficient_scope"`)
			problem.Write(c, http.StatusForbidden, "missing required group")

			return
		}

		c.Next()
	}
}

// PrincipalFrom returns the principal stored by Authenticate.
func PrincipalFrom(c *gin.Context) (domain.Principal, bool) {
	v, ok := c.Get(principalKey)
	if !ok {
		return domain.Principal{}, false
	}

	p, ok := v.(domain.Principal)

	return p, ok
}

func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	token = strings.TrimSpace(token)

	return token, token != ""
}

// DenyAll rejects every request with 403. It stands in for RequireGroup on
// routes whose required group is not configured, so they fail closed.
func DenyAll(detail string) gin.HandlerFunc {
	return func(c *gin.Context) {
		problem.Write(c, http.StatusForbidden, detail)
	}
}
