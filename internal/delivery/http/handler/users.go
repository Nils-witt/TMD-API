package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// UserResponse is the JSON representation of a user with its groups.
type UserResponse struct {
	ID          string          `json:"id"`
	DirectoryID string          `json:"directory_id"`
	Username    string          `json:"username,omitempty"`
	Email       string          `json:"email,omitempty"`
	Name        string          `json:"name,omitempty"`
	Disabled    bool            `json:"disabled"`
	Groups      []GroupResponse `json:"groups"`
	MetaResponse
}

// UserListResponse is returned by GET /api/v1/users.
type UserListResponse struct {
	Users []UserResponse `json:"users"`
}

// UsersHandler serves the /api/v1/users routes.
type UsersHandler struct {
	users *usecase.UserService
}

// NewUsersHandler creates a UsersHandler.
func NewUsersHandler(users *usecase.UserService) *UsersHandler {
	return &UsersHandler{users: users}
}

// List returns all users with their groups.
func (h *UsersHandler) List(c *gin.Context) {
	users, err := h.users.List(c.Request.Context())
	if err != nil {
		internalError(c, err)
		return
	}
	resp := UserListResponse{Users: make([]UserResponse, 0, len(users))}
	for _, u := range users {
		resp.Users = append(resp.Users, toUserResponse(u))
	}
	c.JSON(http.StatusOK, resp)
}

// Get returns the user identified by the UUID in the id path parameter.
func (h *UsersHandler) Get(c *gin.Context) {
	u, err := h.users.Get(c.Request.Context(), c.Param("id"))
	if errors.Is(err, domain.ErrUserNotFound) {
		problem.Write(c, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		internalError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toUserResponse(u))
}

func toUserResponse(u domain.User) UserResponse {
	groups := make([]GroupResponse, 0, len(u.Groups))
	for _, g := range u.Groups {
		groups = append(groups, toGroupResponse(g))
	}
	return UserResponse{
		ID: u.ID, DirectoryID: u.DirectoryID, Username: u.Username, Email: u.Email, Name: u.Name,
		Disabled: u.Disabled, Groups: groups, MetaResponse: toMetaResponse(u.Meta),
	}
}
