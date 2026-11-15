package middleware

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

// PermissionResolver returns the permissions of a principal.
type PermissionResolver interface {
	Permissions(ctx context.Context, p domain.Principal) (domain.PermissionSet, error)
}

// Permissions resolves the permissions of the authenticated principal once
// per request and stores them in the request context (domain.WithPermissions)
// for the use cases. A principal authenticated by a static MCP token gets
// only those of them its scopes allow. It must run after Authenticate.
func Permissions(r PermissionResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok {
			c.Next()
			return
		}
		set, err := r.Permissions(c.Request.Context(), p)
		if err != nil {
			slog.ErrorContext(c.Request.Context(), "resolving permissions failed", "error", err)
			problem.Write(c, http.StatusInternalServerError, "")
			return
		}
		if p.Token != nil {
			// A static MCP token holds only the permissions of its scopes.
			set = set.Intersect(p.Token.Scopes)
		}
		c.Request = c.Request.WithContext(domain.WithPermissions(c.Request.Context(), set))
		c.Next()
	}
}
