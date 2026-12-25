package middleware

import (
	"context"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
)

// ScreenAuthenticator authenticates the credentials of screens
// (usecase.ScreenService). Errors must wrap domain.ErrUnauthenticated when
// the credential is not accepted; any other error is treated as a backend
// failure.
type ScreenAuthenticator interface {
	Authenticate(ctx context.Context, raw string) (domain.Principal, error)
}

// screenOwnRoutes are open to every registered screen. Anyone can register
// one, so they must tell nothing but about the screen itself.
var screenOwnRoutes = []string{"/api/v1/screen", "/api/v1/screen/overlay-token"}

// linkedScreenRoutes are what a linked screen may read besides: the data its
// widgets show. Everything else is refused, so a new route is closed to
// screens until it is added here. The use cases still check the permissions
// of the link (domain.Screen.Permissions) and its scope.
var linkedScreenRoutes = []string{
	"/api/v1/missions", "/api/v1/missions/:id", "/api/v1/mission-settings",
	"/api/v1/log-entries", "/api/v1/log-entries/:id",
	"/api/v1/log-files", "/api/v1/log-files/:id", "/api/v1/log-files/:id/content",
	"/api/v1/tasks", "/api/v1/tasks/:id",
	"/api/v1/mission-units", "/api/v1/mission-units/:id",
	"/api/v1/units", "/api/v1/units/status-changes", "/api/v1/units/positions",
	"/api/v1/sketch-shapes", "/api/v1/sketch-groups", "/api/v1/sketch-timeline", "/api/v1/sketch-timeline/:id",
	"/api/v1/patients", "/api/v1/patients/:id", "/api/v1/patients/:id/uhs-history", "/api/v1/patients/:id/transport",
	"/api/v1/uhs", "/api/v1/uhs/:id", "/api/v1/uhs-statistics",
	"/api/v1/messages", "/api/v1/messages/:id", "/api/v1/messages/:id/files/:fid", "/api/v1/message-tags", "/api/v1/message-settings",
	"/api/v1/mission-types", "/api/v1/mission-type-groups", "/api/v1/logbook-types", "/api/v1/file-types",
	"/api/v1/medical-categories", "/api/v1/transmission-ways", "/api/v1/unit-types", "/api/v1/scopes",
	"/api/v1/map-styles", "/api/v1/wmts-layers", "/api/v1/map-settings", "/api/v1/scope-map-settings",
	"/api/v1/service-urls", "/api/v1/instances", "/api/v1/connections",
}

// authenticateScreen is authenticate for the screen credential raw. mcp
// refuses it: a screen is no MCP client.
func authenticateScreen(c *gin.Context, screens ScreenAuthenticator, raw string, mcp bool) {
	if screens == nil || mcp {
		c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
		problem.Write(c, http.StatusUnauthorized, "screens are not accepted here")

		return
	}

	p, err := screens.Authenticate(c.Request.Context(), raw)
	if err != nil {
		writeTokenError(c, err)
		return
	}

	if !screenAllowed(c, p) {
		c.Header("WWW-Authenticate", `Bearer error="insufficient_scope"`)
		problem.Write(c, http.StatusForbidden, "a screen may not make this request")

		return
	}

	setPrincipal(c, p)
	c.Next()
}

// screenAllowed reports whether the screen p may make the request. Like
// readOnlyAllowed it matches the route template.
func screenAllowed(c *gin.Context, p domain.Principal) bool {
	if m := c.Request.Method; m != http.MethodGet && m != http.MethodHead {
		return false
	}

	route := c.FullPath()

	return slices.Contains(screenOwnRoutes, route) ||
		(p.Screen != nil && p.Screen.Link != nil && slices.Contains(linkedScreenRoutes, route))
}

// RequireScreen allows the request only to a screen. It must run after
// Authenticate.
func RequireScreen() gin.HandlerFunc {
	return func(c *gin.Context) {
		if p, ok := PrincipalFrom(c); !ok || p.Screen == nil {
			problem.Write(c, http.StatusForbidden, "only for screens")
			return
		}

		c.Next()
	}
}
