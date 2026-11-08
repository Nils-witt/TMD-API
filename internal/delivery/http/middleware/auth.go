// Package middleware contains gin middleware for the HTTP delivery layer.
package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/dn"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

const principalKey = "auth.principal"

// Authenticator authenticates callers. Implementations must return an error
// wrapping domain.ErrUnauthenticated when the caller is not allowed in; any
// other error is treated as a backend failure.
type Authenticator interface {
	AuthenticateBearer(ctx context.Context, rawToken string) (domain.Principal, error)
	AuthenticateUsername(ctx context.Context, username string) (domain.Principal, error)
}

// Authenticate identifies the caller and stores the resulting
// domain.Principal in the context.
//
// If proxyHeader is non-empty and the request carries that header, its value
// is treated as the client certificate subject DN forwarded by a trusted
// reverse proxy: the first CN is used as username, and on any failure the
// request is rejected without falling back to the Authorization header.
// Otherwise a valid "Authorization: Bearer <token>" header is required.
func Authenticate(a Authenticator, proxyHeader string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if proxyHeader != "" {
			if v := c.GetHeader(proxyHeader); v != "" {
				authenticateProxy(c, a, v)
				return
			}
		}

		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			c.Header("WWW-Authenticate", `Bearer`)
			problem.Write(c, http.StatusUnauthorized, "missing bearer token")
			return
		}

		p, err := a.AuthenticateBearer(c.Request.Context(), raw)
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

		setPrincipal(c, p)
		c.Next()
	}
}

func authenticateProxy(c *gin.Context, a Authenticator, subjectDN string) {
	ctx := c.Request.Context()
	cn, err := dn.FirstCN(subjectDN)
	if err != nil {
		slog.DebugContext(ctx, "invalid client certificate subject", "error", err)
		problem.Write(c, http.StatusUnauthorized, "invalid client certificate subject")
		return
	}
	p, err := a.AuthenticateUsername(ctx, cn)
	if err != nil {
		if !errors.Is(err, domain.ErrUnauthenticated) {
			backendFailure(c, err)
			return
		}
		slog.DebugContext(ctx, "client certificate user rejected", "cn", cn, "error", err)
		problem.Write(c, http.StatusUnauthorized, "unknown client certificate user")
		return
	}
	setPrincipal(c, p)
	c.Next()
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
