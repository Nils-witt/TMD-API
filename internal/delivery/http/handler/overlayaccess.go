package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// OverlayAccessResponse is the grant of an overlay: whether every caller,
// or which users (users.id) and groups (group names), may see it besides the
// admin group.
type OverlayAccessResponse struct {
	OverlayID string   `json:"overlay_id"`
	Everyone  bool     `json:"everyone"`
	Users     []string `json:"users"`
	Groups    []string `json:"groups"`
	MetaResponse
}

// OverlayAccessHandler serves the /api/v1/overlay-access routes (admin
// group only).
type OverlayAccessHandler struct {
	access OverlayAccessService
}

// NewOverlayAccessHandler creates an OverlayAccessHandler.
func NewOverlayAccessHandler(access OverlayAccessService) *OverlayAccessHandler {
	return &OverlayAccessHandler{access: access}
}

// List returns the grants; every other overlay is seen by the admin group
// only.
func (h *OverlayAccessHandler) List(c *gin.Context) {
	list, err := h.access.List(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	out := make([]OverlayAccessResponse, len(list))
	for i, a := range list {
		out[i] = toOverlayAccessResponse(a)
	}
	writeList(c, "overlay_access", out, "")
}

// Replace grants access to the overlay with the id path parameter
// ({"everyone": bool, "users": [user IDs], "groups": [group names]}).
func (h *OverlayAccessHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}
	everyone := requiredField[bool](d, "everyone")
	users := requiredField[[]string](d, "users")
	groups := requiredField[[]string](d, "groups")
	if !d.finish(c) {
		return
	}
	a, err := h.access.Grant(c.Request.Context(), c.Param("id"), everyone.Value, users.Value, groups.Value)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toOverlayAccessResponse(a))
}

// Delete revokes the grant of the overlay with the id path parameter, so
// only the admin group sees it.
func (h *OverlayAccessHandler) Delete(c *gin.Context) {
	if err := h.access.Revoke(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toOverlayAccessResponse(a domain.OverlayAccess) OverlayAccessResponse {
	return OverlayAccessResponse{
		OverlayID: a.OverlayID, Everyone: a.Everyone, Users: nonNil(a.Users), Groups: nonNil(a.Groups),
		MetaResponse: toMetaResponse(a.Meta),
	}
}
