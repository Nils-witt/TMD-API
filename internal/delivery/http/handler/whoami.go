package handler

import (
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// WhoAmIResponse is returned by GET /api/v1/whoami.
type WhoAmIResponse struct {
	domain.Principal
	// Admin reports membership in the admin group.
	Admin       bool                `json:"admin"`
	Permissions PermissionsResponse `json:"permissions"`
	// Session is the session the request named, null without one.
	Session *SessionResponse `json:"session"`
	// Views are those of the session's user function, null without a
	// session.
	Views *ViewsResponse `json:"views"`
}

// ViewsResponse are the frontend views a session may use and the pages of
// its responsive view.
type ViewsResponse struct {
	Desktop         bool     `json:"desktop"`
	Responsive      bool     `json:"responsive"`
	ResponsivePages []string `json:"responsive_pages"`
}

func toViewsResponse(views, pages []string) *ViewsResponse {
	pages = slicesx.NonNil(pages)

	return &ViewsResponse{
		Desktop: slices.Contains(views, domain.ViewDesktop), Responsive: slices.Contains(views, domain.ViewResponsive),
		ResponsivePages: pages,
	}
}

// PermissionsResponse are the effective permissions of each kind.
type PermissionsResponse struct {
	Personal   []string `json:"personal"`
	Functional []string `json:"functional"`
}

// WhoAmIHandler serves GET /api/v1/whoami.
type WhoAmIHandler struct {
	identity IdentityService
}

// NewWhoAmIHandler creates a WhoAmIHandler.
func NewWhoAmIHandler(identity IdentityService) *WhoAmIHandler {
	return &WhoAmIHandler{identity: identity}
}

// Get returns the authenticated caller with the permissions of the request.
func (h *WhoAmIHandler) Get(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		problem.Write(c, http.StatusUnauthorized, "not authenticated")
		return
	}

	c.JSON(http.StatusOK, whoAmI(h.identity, p, requestAccess(c)))
}

// requestAccess returns the access middleware.Permissions resolved.
func requestAccess(c *gin.Context) usecase.Access {
	a := usecase.Access{Permissions: domain.PermissionsFrom(c.Request.Context())}
	if s, ok := domain.SessionFrom(c.Request.Context()); ok {
		a.Session = &s
	}

	return a
}

func whoAmI(identity IdentityService, p domain.Principal, a usecase.Access) WhoAmIResponse {
	id := identity.WhoAmI(p, a)

	resp := WhoAmIResponse{
		Principal: id.Principal, Admin: id.Admin,
		Permissions: PermissionsResponse{Personal: id.Personal, Functional: id.Functional},
	}
	if id.Session != nil {
		s := toSessionResponse(*id.Session)
		resp.Session = &s
		resp.Views = toViewsResponse(id.Session.Views, id.Session.ResponsivePages)
	}

	return resp
}
