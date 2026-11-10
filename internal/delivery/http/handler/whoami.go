package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// WhoAmIHandler serves GET /api/v1/whoami.
type WhoAmIHandler struct {
	identity *usecase.IdentityService
}

// NewWhoAmIHandler creates a WhoAmIHandler.
func NewWhoAmIHandler(identity *usecase.IdentityService) *WhoAmIHandler {
	return &WhoAmIHandler{identity: identity}
}

// Get returns the authenticated caller.
func (h *WhoAmIHandler) Get(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		problem.Write(c, http.StatusUnauthorized, "not authenticated")
		return
	}
	id, err := h.identity.WhoAmI(c.Request.Context(), p)
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, id)
}
