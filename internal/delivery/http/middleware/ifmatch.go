package middleware

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

// etagTimeFormat is the entity version carried in an ETag: its updated_at in
// the API's timestamp format (RFC 3339, milliseconds, UTC).
const etagTimeFormat = "2006-01-02T15:04:05.000Z07:00"

// IfMatch makes a write to the entity named by the path parameter param
// conditional on the request's If-Match header (RFC 9110): the write fails
// with 412 Precondition Failed when the entity was changed since the version
// the ETag names. Without the header, or with "If-Match: *", the write is
// unconditional. Weak or malformed entity tags never match.
func IfMatch(param string) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := strings.TrimSpace(c.GetHeader("If-Match"))
		if header == "" || header == "*" {
			c.Next()
			return
		}

		var versions []time.Time

		for tag := range strings.SplitSeq(header, ",") {
			if t, ok := parseETag(strings.TrimSpace(tag)); ok {
				versions = append(versions, t)
			}
		}

		if len(versions) == 0 {
			problem.Write(c, http.StatusPreconditionFailed, "If-Match names no current version of the entity")
			return
		}

		ctx := domain.WithPrecondition(c.Request.Context(), domain.Precondition{
			EntityID: c.Param(param), UpdatedAt: versions,
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// ETag returns the strong entity tag of an entity last updated at updatedAt
// (rendered in the API's timestamp format).
func ETag(updatedAt string) string {
	return `"` + updatedAt + `"`
}

func parseETag(tag string) (time.Time, bool) {
	if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return time.Time{}, false // weak ("W/...") or malformed
	}

	t, err := time.Parse(etagTimeFormat, tag[1:len(tag)-1])
	if err != nil {
		return time.Time{}, false
	}

	return t, true
}
