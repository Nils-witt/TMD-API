package middleware

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
)

// localWrites are the requests that change something and are still made on a
// read-only cache: every instance has its own sessions and screens.
var localWrites = []string{
	http.MethodPost + " /api/v1/sessions",
	http.MethodPatch + " /api/v1/sessions/current",
	http.MethodDelete + " /api/v1/sessions/:id",
	http.MethodPost + " /api/v1/screens/register",
	http.MethodPost + " /api/v1/screens/:id/link",
	http.MethodPatch + " /api/v1/screens/:id/link",
	http.MethodDelete + " /api/v1/screens/:id/link",
	http.MethodPatch + " /api/v1/screens/:id/state",
}

// isLocalWrite matches the route template rather than the path, so no
// spelling of a path reaches another route.
func isLocalWrite(c *gin.Context) bool {
	return slices.Contains(localWrites, c.Request.Method+" "+c.FullPath())
}

// notReplicated are the route prefixes of data the caches do not get. Their
// tables are empty there, which must not look like "no patients".
var notReplicated = []string{
	"/api/v1/patients", "/api/v1/uhs-statistics", "/api/v1/workflows", "/api/v1/worker-inbox", "/api/v1/backup-status",
}

// ReadOnlyInstance is for a read-only cache: it refuses every request that
// would change something but sessions and screens, and those for data only
// the cloud has.
func ReadOnlyInstance() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch m := c.Request.Method; {
		case m == http.MethodOptions, isLocalWrite(c):
		case m != http.MethodGet && m != http.MethodHead:
			problem.WriteTyped(c, http.StatusForbidden, problem.TypeReadOnlyInstance,
				"this instance is a read-only copy; changes are made at the cloud", "")

			return
		case under(c.FullPath(), notReplicated):
			problem.WriteTyped(c, http.StatusNotFound, problem.TypeNotReplicated,
				"this instance does not get this data; it is only available at the cloud", "")

			return
		}

		c.Next()
	}
}

// under reports whether route is one of prefixes or below one.
func under(route string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool {
		return route == prefix || strings.HasPrefix(route, prefix+"/")
	})
}
