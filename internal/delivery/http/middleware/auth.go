// Package middleware contains gin middleware for the HTTP delivery layer.
package middleware

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const principalKey = "auth.principal"

// Authenticate requires a valid "Authorization: Bearer <token>" header,
// verifies the token and stores the resulting domain.Principal in the context.
func Authenticate(verifier usecase.TokenVerifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			c.Header("WWW-Authenticate", `Bearer`)
			problem.Write(c, http.StatusUnauthorized, "missing bearer token")
			return
		}

		p, err := verifier.Verify(c.Request.Context(), raw)
		if err != nil {
			if !errors.Is(err, domain.ErrUnauthenticated) {
				slog.ErrorContext(c.Request.Context(), "token verification failed", "error", err)
			} else {
				slog.DebugContext(c.Request.Context(), "invalid token", "error", err)
			}
			c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(c, http.StatusUnauthorized, "invalid or expired access token")
			return
		}

		c.Set(principalKey, p)
		c.Next()
	}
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
