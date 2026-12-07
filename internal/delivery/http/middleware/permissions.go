package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

// SessionHeader names the session a request works in (see POST
// /api/v1/sessions).
const SessionHeader = "X-Session-ID"

// AccessResolver returns what a request of a principal may do: its
// permissions and its session (nil without one). sessionID is the session
// the request names, empty for none. An unusable session yields a
// domain.SessionEndedError. IsAdmin reports whether p is a member of the
// admin group.
type AccessResolver interface {
	Resolve(ctx context.Context, p domain.Principal, sessionID string) (domain.PermissionSet, *domain.Session, error)
	IsAdmin(p domain.Principal) bool
}

// Permissions resolves the permissions and session of the authenticated
// principal once per request and stores them in the request context
// (domain.WithPermissions, domain.WithSession), with the principal's groups
// and admin group membership (domain.WithCaller), for the use cases. A request
// naming a session that can no longer be used is answered 403 with problem
// type problem.TypeSessionEnded. It must run after Authenticate.
func Permissions(r AccessResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok {
			c.Next()
			return
		}

		set, sess, err := r.Resolve(c.Request.Context(), p, c.GetHeader(SessionHeader))

		if ended, ok := errors.AsType[domain.SessionEndedError](err); ok {
			problem.WriteTyped(c, http.StatusForbidden, problem.TypeSessionEnded, "the session has ended", string(ended.Reason))
			return
		}

		if err != nil {
			slog.ErrorContext(c.Request.Context(), "resolving permissions failed", "error", err)
			problem.Write(c, http.StatusInternalServerError, "")

			return
		}

		ctx := domain.WithPermissions(c.Request.Context(), set)

		ctx = domain.WithCaller(ctx, domain.Caller{Groups: p.Groups, Admin: r.IsAdmin(p)})
		if sess != nil {
			ctx = domain.WithSession(ctx, *sess)
		}

		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// RequirePermission allows the request only if the caller holds the
// permission name. It must run after Permissions.
func RequirePermission(name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !domain.PermissionsFrom(c.Request.Context()).Has(name) {
			problem.Write(c, http.StatusForbidden, "forbidden: needs permission "+name)
			return
		}

		c.Next()
	}
}
