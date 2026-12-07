package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// PermissionInfoResponse describes a grantable permission.
type PermissionInfoResponse struct {
	Name string `json:"name"`
	Area string `json:"area"`
	// Kind is "personal" (granted to users and groups) or "functional"
	// (held through a user function).
	Kind string `json:"kind"`
	// Implies are the permissions granting this one grants too, directly.
	Implies []string `json:"implies"`
	// Requires are the permissions without which this one has no effect.
	Requires    []string `json:"requires"`
	Description string   `json:"description"`
}

func toPermissionInfoResponse(i domain.PermissionInfo) PermissionInfoResponse {
	implies, requires := i.Implies, i.Requires
	implies = slicesx.NonNil(implies)
	requires = slicesx.NonNil(requires)

	return PermissionInfoResponse{
		Name: i.Name, Area: i.Area, Kind: string(i.Kind), Implies: implies, Requires: requires, Description: i.Description,
	}
}

// PermissionCatalogResponse is returned by GET /api/v1/permissions.
type PermissionCatalogResponse struct {
	Permissions []PermissionInfoResponse `json:"permissions"`
}

// GroupPermissionsBody is the body and response of
// /api/v1/groups/{id}/permissions.
type GroupPermissionsBody struct {
	Permissions []string `json:"permissions"`
}

// PermissionsHandler serves the permission admin routes.
type PermissionsHandler struct {
	permissions PermissionService
}

// NewPermissionsHandler creates a PermissionsHandler.
func NewPermissionsHandler(permissions PermissionService) *PermissionsHandler {
	return &PermissionsHandler{permissions: permissions}
}

// Catalog returns the grantable permissions.
func (h *PermissionsHandler) Catalog(c *gin.Context) {
	infos := h.permissions.Catalog()

	resp := PermissionCatalogResponse{Permissions: make([]PermissionInfoResponse, 0, len(infos))}
	for _, i := range infos {
		resp.Permissions = append(resp.Permissions, toPermissionInfoResponse(i))
	}

	c.JSON(http.StatusOK, resp)
}

// Get returns the permissions granted to the group with the UUID id.
func (h *PermissionsHandler) Get(c *gin.Context) {
	perms, err := h.permissions.GroupPermissions(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeGroupPermissionsError(c, err)
		return
	}

	c.JSON(http.StatusOK, GroupPermissionsBody{Permissions: perms})
}

// Replace makes the body's permissions those of the group with the UUID id.
func (h *PermissionsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	perms := requiredField[[]string](d, "permissions")
	if !d.finish(c) {
		return
	}

	set, err := h.permissions.SetGroupPermissions(c.Request.Context(), c.Param("id"), perms.Value)
	if err != nil {
		writeGroupPermissionsError(c, err)
		return
	}

	c.JSON(http.StatusOK, GroupPermissionsBody{Permissions: set})
}

// GetUser returns the permissions granted directly to the user with the UUID
// id.
func (h *PermissionsHandler) GetUser(c *gin.Context) {
	perms, err := h.permissions.UserPermissions(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeUserPermissionsError(c, err)
		return
	}

	c.JSON(http.StatusOK, GroupPermissionsBody{Permissions: perms})
}

// ReplaceUser makes the body's permissions those granted directly to the
// user with the UUID id.
func (h *PermissionsHandler) ReplaceUser(c *gin.Context) {
	perms, ok := readStringList(c, "permissions")
	if !ok {
		return
	}

	set, err := h.permissions.SetUserPermissions(c.Request.Context(), c.Param("id"), perms)
	if err != nil {
		writeUserPermissionsError(c, err)
		return
	}

	c.JSON(http.StatusOK, GroupPermissionsBody{Permissions: set})
}

func writeUserPermissionsError(c *gin.Context, err error) {
	if errors.Is(err, domain.ErrUserNotFound) {
		problem.Write(c, http.StatusNotFound, "user not found")
		return
	}

	writeError(c, err)
}

func writeGroupPermissionsError(c *gin.Context, err error) {
	if errors.Is(err, domain.ErrGroupNotFound) {
		problem.Write(c, http.StatusNotFound, "group not found")
		return
	}

	writeError(c, err)
}
