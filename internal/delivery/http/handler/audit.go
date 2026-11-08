package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// AuditEntryResponse is the JSON representation of an audit log entry.
type AuditEntryResponse struct {
	ID         string                        `json:"id"`
	OccurredAt string                        `json:"occurred_at"`
	Actor      string                        `json:"actor"`
	EntityType string                        `json:"entity_type"`
	EntityID   string                        `json:"entity_id"`
	Action     string                        `json:"action"`
	Changes    map[string]domain.FieldChange `json:"changes"`
}

// AuditLogResponse is returned by GET /api/v1/audit-log.
type AuditLogResponse struct {
	Entries []AuditEntryResponse `json:"entries"`
	// NextBefore is the before cursor of the next page; omitted on the last.
	NextBefore string `json:"next_before,omitempty"`
}

// AuditHandler serves the /api/v1/audit-log route.
type AuditHandler struct {
	audit *usecase.AuditService
}

// NewAuditHandler creates an AuditHandler.
func NewAuditHandler(audit *usecase.AuditService) *AuditHandler {
	return &AuditHandler{audit: audit}
}

// List returns a page of audit entries, newest first, filtered by the
// entity_type, entity_id, actor, before and limit query parameters.
func (h *AuditHandler) List(c *gin.Context) {
	f := domain.AuditFilter{
		EntityType: c.Query("entity_type"),
		EntityID:   c.Query("entity_id"),
		Actor:      c.Query("actor"),
		Before:     c.Query("before"),
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			problem.Write(c, http.StatusBadRequest, "limit must be an integer")
			return
		}
		f.Limit = n
	}

	entries, next, err := h.audit.List(c.Request.Context(), f)
	if errors.Is(err, usecase.ErrInvalidFilter) {
		problem.Write(c, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		internalError(c, err)
		return
	}
	resp := AuditLogResponse{Entries: make([]AuditEntryResponse, 0, len(entries)), NextBefore: next}
	for _, e := range entries {
		changes := e.Changes
		if changes == nil {
			changes = map[string]domain.FieldChange{}
		}
		resp.Entries = append(resp.Entries, AuditEntryResponse{
			ID: e.ID, OccurredAt: formatTime(e.OccurredAt), Actor: e.Actor,
			EntityType: e.EntityType, EntityID: e.EntityID, Action: e.Action, Changes: changes,
		})
	}
	c.JSON(http.StatusOK, resp)
}
