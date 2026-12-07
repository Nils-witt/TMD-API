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
	// Function and Scope are the user function and mission scope of the
	// session the change was made in; "system" for the application itself,
	// null without a session.
	Function *AttributionResponse `json:"function"`
	Scope    *AttributionResponse `json:"scope"`
}

// AttributionResponse names the user function or scope of a change as it
// was at the time.
type AttributionResponse struct {
	// ID is empty for the Global scope.
	ID   string `json:"id"`
	Name string `json:"name"`
}

// attributionOf returns the response of an attribution, nil for none.
func attributionOf(id, name string) *AttributionResponse {
	if id == "" && name == "" {
		return nil
	}

	return &AttributionResponse{ID: id, Name: name}
}

// AuditLogResponse is returned by GET /api/v1/audit-log.
type AuditLogResponse struct {
	Entries []AuditEntryResponse `json:"entries"`
	// NextBefore is the before cursor of the next page; omitted on the last.
	NextBefore string `json:"next_before,omitempty"`
}

// AuditHandler serves the /api/v1/audit-log route.
type AuditHandler struct {
	audit AuditService
}

// NewAuditHandler creates an AuditHandler.
func NewAuditHandler(audit AuditService) *AuditHandler {
	return &AuditHandler{audit: audit}
}

// List returns a page of audit entries, newest first, filtered by the
// entity_type, entity_id, actor, before and limit query parameters.
func (h *AuditHandler) List(c *gin.Context) {
	f := domain.AuditFilter{
		EntityType: domain.EntityType(c.Query("entity_type")),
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
			EntityType: string(e.EntityType), EntityID: e.EntityID, Action: e.Action, Changes: changes,
			Function: attributionOf(e.FunctionID, e.Function), Scope: attributionOf(e.ScopeID, e.Scope),
		})
	}

	c.JSON(http.StatusOK, resp)
}
