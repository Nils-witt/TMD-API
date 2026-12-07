package handler

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

// timeFormat is RFC 3339 with millisecond precision; times are always
// rendered in UTC ("Z").
const timeFormat = "2006-01-02T15:04:05.000Z07:00"

// formatTime renders t in the API's timestamp format.
func formatTime(t time.Time) string {
	return t.UTC().Format(timeFormat)
}

// MetaResponse is the bookkeeping embedded in every entity representation.
type MetaResponse struct {
	CreatedAt string `json:"created_at"`
	CreatedBy string `json:"created_by"`
	UpdatedAt string `json:"updated_at"`
	UpdatedBy string `json:"updated_by"`
}

func toMetaResponse(m domain.Meta) MetaResponse {
	return MetaResponse{
		CreatedAt: formatTime(m.CreatedAt), CreatedBy: m.CreatedBy,
		UpdatedAt: formatTime(m.UpdatedAt), UpdatedBy: m.UpdatedBy,
	}
}

// etag is the entity tag of the representation embedding m: its version is
// updated_at. Writes may send it back in If-Match (middleware.IfMatch).
func (m MetaResponse) etag() string {
	return middleware.ETag(m.UpdatedAt)
}

// versioned is a representation with an entity tag; every one embedding
// MetaResponse is.
type versioned interface{ etag() string }

// writeEntity writes the representation v of one entity with status, and its
// ETag if it has one.
func writeEntity(c *gin.Context, status int, v any) {
	if e, ok := v.(versioned); ok {
		if tag := e.etag(); tag != "" {
			c.Header("ETag", tag)
		}
	}

	c.JSON(status, v)
}
