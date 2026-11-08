package handler

import (
	"time"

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
