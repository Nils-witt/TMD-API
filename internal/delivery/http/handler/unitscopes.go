package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
)

// UnitScopeResponse is the JSON representation of a unit's mission scope.
type UnitScopeResponse struct {
	ID     string `json:"id"`
	UnitID string `json:"unit_id"`
	Scope  string `json:"scope"`
	MetaResponse
}

// UnitScopesHandler serves the /api/v1/unit-scopes routes.
type UnitScopesHandler struct {
	scopes UnitScopeService
}

// NewUnitScopesHandler creates a UnitScopesHandler.
func NewUnitScopesHandler(scopes UnitScopeService) *UnitScopesHandler {
	return &UnitScopesHandler{scopes: scopes}
}

// List returns a page of the units' scopes (before, limit); units in the
// Global scope are not listed. Only the rows of the session's scope are,
// unless ?all=true (with units.manage) asks for every row.
func (h *UnitScopesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	all, ok := parseBool(c, "all")
	if !ok {
		return
	}

	list, next, err := h.scopes.List(c.Request.Context(), p, all)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]UnitScopeResponse, 0, len(list))
	for _, u := range list {
		resp = append(resp, toUnitScopeResponse(u))
	}

	writeList(c, "unit_scopes", resp, next)
}

// Put sets the scope of the unit with the unit_id path parameter; a null
// scope moves it to the Global scope (204).
func (h *UnitScopesHandler) Put(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	scope := nullableID(field[*string](d, "scope"))
	if !d.finish(c, "id", "unit_id") {
		return
	}

	u, err := h.scopes.Set(c.Request.Context(), c.Param("unit_id"), scope.Value)
	if err != nil {
		writeError(c, err)
		return
	}

	if scope.Value == "" {
		c.Status(http.StatusNoContent)
		return
	}

	writeEntity(c, http.StatusOK, toUnitScopeResponse(u))
}

func toUnitScopeResponse(u domain.UnitScope) UnitScopeResponse {
	return UnitScopeResponse{ID: u.ID, UnitID: u.UnitID, Scope: u.ScopeID, MetaResponse: toMetaResponse(u.Meta)}
}
