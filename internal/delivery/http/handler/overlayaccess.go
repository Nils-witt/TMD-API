package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// OverlayAccessResponse is the restriction of an overlay: the users
// (users.id) and groups (group names) that may see it besides the admin
// group.
type OverlayAccessResponse struct {
	OverlayID string   `json:"overlay_id"`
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

// List returns the restricted overlays; every other overlay is open.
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

// Replace restricts the overlay with the id path parameter to the body's
// users and groups ({"users": [user IDs], "groups": [group names]}).
func (h *OverlayAccessHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}
	users := requiredField[[]string](d, "users")
	groups := requiredField[[]string](d, "groups")
	if !d.finish(c) {
		return
	}
	a, err := h.access.Restrict(c.Request.Context(), c.Param("id"), users.Value, groups.Value)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toOverlayAccessResponse(a))
}

// Delete opens the overlay with the id path parameter to every caller.
func (h *OverlayAccessHandler) Delete(c *gin.Context) {
	if err := h.access.Open(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toOverlayAccessResponse(a domain.OverlayAccess) OverlayAccessResponse {
	return OverlayAccessResponse{
		OverlayID: a.OverlayID, Users: nonNil(a.Users), Groups: nonNil(a.Groups),
		MetaResponse: toMetaResponse(a.Meta),
	}
}
