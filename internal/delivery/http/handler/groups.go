package handler

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// GroupResponse is the JSON representation of a group.
type GroupResponse struct {
	ID   string `json:"id"`
	DN   string `json:"dn"`
	Name string `json:"name"`
	MetaResponse
}

// MemberResponse is the JSON representation of a group member.
type MemberResponse struct {
	ID          string `json:"id"`
	DirectoryID string `json:"directory_id"`
	Username    string `json:"username,omitempty"`
	Email       string `json:"email,omitempty"`
	Name        string `json:"name,omitempty"`
	Disabled    bool   `json:"disabled"`
	MetaResponse
}

// GroupListResponse is returned by GET /api/v1/groups.
type GroupListResponse struct {
	Groups []GroupResponse `json:"groups"`
}

// GroupMembersResponse is returned by GET /api/v1/groups/{id}/members.
type GroupMembersResponse struct {
	Group   GroupResponse    `json:"group"`
	Members []MemberResponse `json:"members"`
}

// GroupsHandler serves the /api/v1/groups routes.
type GroupsHandler struct {
	groups   *usecase.GroupService
	identity *usecase.IdentityService
}

// NewGroupsHandler creates a GroupsHandler. identity decides who sees every
// group rather than only their own.
func NewGroupsHandler(groups *usecase.GroupService, identity *usecase.IdentityService) *GroupsHandler {
	return &GroupsHandler{groups: groups, identity: identity}
}

func (h *GroupsHandler) viewer(c *gin.Context) usecase.GroupViewer {
	p, _ := middleware.PrincipalFrom(c)
	return usecase.GroupViewer{IsAdmin: h.identity.IsAdmin(p), Groups: p.Groups}
}

// List returns the groups with at least one member the caller sees: all of
// them for the admin group, else the caller's own.
func (h *GroupsHandler) List(c *gin.Context) {
	groups, err := h.groups.List(c.Request.Context(), h.viewer(c))
	if err != nil {
		internalError(c, err)
		return
	}
	resp := GroupListResponse{Groups: make([]GroupResponse, 0, len(groups))}
	for _, g := range groups {
		resp.Groups = append(resp.Groups, toGroupResponse(g))
	}
	c.JSON(http.StatusOK, resp)
}

// Members returns the group identified by the UUID in the id path parameter
// together with its members; 404 for a group the caller does not see.
func (h *GroupsHandler) Members(c *gin.Context) {
	g, members, err := h.groups.Members(c.Request.Context(), h.viewer(c), c.Param("id"))
	if errors.Is(err, domain.ErrGroupNotFound) {
		problem.Write(c, http.StatusNotFound, "group not found")
		return
	}
	if err != nil {
		internalError(c, err)
		return
	}
	resp := GroupMembersResponse{Group: toGroupResponse(g), Members: make([]MemberResponse, 0, len(members))}
	for _, u := range members {
		resp.Members = append(resp.Members, MemberResponse{
			ID: u.ID, DirectoryID: u.DirectoryID, Username: u.Username, Email: u.Email, Name: u.Name,
			Disabled: u.Disabled, MetaResponse: toMetaResponse(u.Meta),
		})
	}
	c.JSON(http.StatusOK, resp)
}

func toGroupResponse(g domain.Group) GroupResponse {
	return GroupResponse{ID: g.ID, DN: g.DN, Name: g.Name, MetaResponse: toMetaResponse(g.Meta)}
}

func internalError(c *gin.Context, err error) {
	slog.ErrorContext(c.Request.Context(), "request failed", "path", c.FullPath(), "error", err)
	problem.Write(c, http.StatusInternalServerError, "")
}
