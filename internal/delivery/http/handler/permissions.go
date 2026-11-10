package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// PermissionInfoResponse describes a grantable permission.
type PermissionInfoResponse struct {
	Name        string `json:"name"`
	Description string `json:"description"`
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
	permissions *usecase.PermissionService
}

// NewPermissionsHandler creates a PermissionsHandler.
func NewPermissionsHandler(permissions *usecase.PermissionService) *PermissionsHandler {
	return &PermissionsHandler{permissions: permissions}
}

// Catalog returns the grantable permissions.
func (h *PermissionsHandler) Catalog(c *gin.Context) {
	infos := h.permissions.Catalog()
	resp := PermissionCatalogResponse{Permissions: make([]PermissionInfoResponse, 0, len(infos))}
	for _, i := range infos {
		resp.Permissions = append(resp.Permissions, PermissionInfoResponse{Name: i.Name, Description: i.Description})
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

func writeGroupPermissionsError(c *gin.Context, err error) {
	if errors.Is(err, domain.ErrGroupNotFound) {
		problem.Write(c, http.StatusNotFound, "group not found")
		return
	}
	writeError(c, err)
}
