package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// maxUsernameQueryLength bounds the username query parameter.
const maxUsernameQueryLength = 256

// MCPTokenService manages the static MCP tokens.
type MCPTokenService interface {
	Scopes() []domain.PermissionInfo
	Create(ctx context.Context, owner domain.Principal, spec usecase.MCPTokenSpec) (domain.MCPToken, string, error)
	ListOwn(ctx context.Context, owner string) ([]domain.MCPToken, error)
	GetOwn(ctx context.Context, owner, id string) (domain.MCPToken, error)
	RevokeOwn(ctx context.Context, owner, id string) error
	List(ctx context.Context, username string) ([]domain.MCPToken, error)
	Get(ctx context.Context, id string) (domain.MCPToken, error)
	Revoke(ctx context.Context, id string) error
}

// MCPTokenResponse is the JSON representation of a static MCP token. The
// secret is never returned except once, on creation (MCPTokenCreatedResponse).
type MCPTokenResponse struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Username string   `json:"username"`
	Scopes   []string `json:"scopes"`
	// Function is the user function the token works as, in Scope (null for
	// Global); null for none: then it holds personal permissions only.
	Function   *string `json:"function"`
	Scope      *string `json:"scope"`
	ExpiresAt  *string `json:"expires_at"`
	LastUsedAt *string `json:"last_used_at"`
	MetaResponse
}

// MCPTokenCreatedResponse is a new token with its secret.
type MCPTokenCreatedResponse struct {
	MCPTokenResponse
	Token string `json:"token"`
}

// MCPScopeResponse describes a permission a token may be scoped to.
type MCPScopeResponse struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// MCPTokensHandler serves /api/v1/me/mcp-tokens (the caller's own tokens)
// and /api/v1/mcp-tokens (every user's, admin only).
type MCPTokensHandler struct {
	tokens MCPTokenService
}

// NewMCPTokensHandler creates an MCPTokensHandler.
func NewMCPTokensHandler(tokens MCPTokenService) *MCPTokensHandler {
	return &MCPTokensHandler{tokens: tokens}
}

func owner(c *gin.Context) string {
	p, _ := middleware.PrincipalFrom(c)
	return p.Username
}

// Scopes lists the permissions a token may be scoped to.
func (h *MCPTokensHandler) Scopes(c *gin.Context) {
	infos := h.tokens.Scopes()

	resp := make([]MCPScopeResponse, 0, len(infos))
	for _, p := range infos {
		resp = append(resp, MCPScopeResponse{Name: p.Name, Description: p.Description})
	}

	writeList(c, "scopes", resp, "")
}

// Create issues a token for the caller and returns it with its secret.
func (h *MCPTokensHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	scopes := field[[]string](d, "scopes")
	function := field[*string](d, "function")
	scope := field[*string](d, "scope")

	expires := nullableTime(d, "expires_at", field[*string](d, "expires_at"))
	if !d.finish(c, "username", "last_used_at", "token") {
		return
	}

	var expiresAt *time.Time
	if expires.Set {
		expiresAt = expires.Value
	}

	spec := usecase.MCPTokenSpec{Name: name.Value, Scopes: scopes.Value, ExpiresAt: expiresAt}
	if function.Value != nil {
		spec.FunctionID = *function.Value
	}

	if scope.Value != nil {
		spec.ScopeID = *scope.Value
	}

	p, _ := middleware.PrincipalFrom(c)

	t, secret, err := h.tokens.Create(c.Request.Context(), p, spec)
	if err != nil {
		writeError(c, err)
		return
	}
	// The secret must not linger in caches.
	c.Header("Cache-Control", "no-store")
	writeCreated(c, "/api/v1/me/mcp-tokens/"+t.ID,
		MCPTokenCreatedResponse{MCPTokenResponse: toMCPTokenResponse(t), Token: secret})
}

// ListOwn returns the caller's tokens, newest first, unpaged: there are few.
func (h *MCPTokensHandler) ListOwn(c *gin.Context) {
	list, err := h.tokens.ListOwn(c.Request.Context(), owner(c))
	h.writeTokens(c, list, err)
}

// GetOwn returns the caller's token with the id path parameter.
func (h *MCPTokensHandler) GetOwn(c *gin.Context) {
	t, err := h.tokens.GetOwn(c.Request.Context(), owner(c), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMCPTokenResponse(t))
}

// RevokeOwn revokes the caller's token with the id path parameter.
func (h *MCPTokensHandler) RevokeOwn(c *gin.Context) {
	if err := h.tokens.RevokeOwn(c.Request.Context(), owner(c), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// List returns every user's tokens (or those of the username query
// parameter), newest first.
func (h *MCPTokensHandler) List(c *gin.Context) {
	username := c.Query("username")
	if len(username) > maxUsernameQueryLength {
		problem.Write(c, http.StatusBadRequest, "username is too long")
		return
	}

	list, err := h.tokens.List(c.Request.Context(), username)
	h.writeTokens(c, list, err)
}

// Get returns any user's token with the id path parameter.
func (h *MCPTokensHandler) Get(c *gin.Context) {
	t, err := h.tokens.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMCPTokenResponse(t))
}

// Revoke revokes any user's token with the id path parameter.
func (h *MCPTokensHandler) Revoke(c *gin.Context) {
	if err := h.tokens.Revoke(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *MCPTokensHandler) writeTokens(c *gin.Context, list []domain.MCPToken, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]MCPTokenResponse, 0, len(list))
	for _, t := range list {
		resp = append(resp, toMCPTokenResponse(t))
	}

	writeList(c, "mcp_tokens", resp, "")
}

func toMCPTokenResponse(t domain.MCPToken) MCPTokenResponse {
	scopes := t.Scopes
	scopes = slicesx.NonNil(scopes)

	var function, scope *string
	if t.FunctionID != "" {
		function = &t.FunctionID
		if t.ScopeID != "" {
			scope = &t.ScopeID
		}
	}

	return MCPTokenResponse{
		ID: t.ID, Name: t.Name, Username: t.Username, Scopes: scopes, Function: function, Scope: scope,
		ExpiresAt: optionalTime(t.ExpiresAt), LastUsedAt: optionalTime(t.LastUsedAt),
		MetaResponse: toMetaResponse(t.Meta),
	}
}
