package handler

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
)

// AuthConfig is the public OIDC configuration the SPA needs to run the
// authorization code + PKCE flow. It contains no secrets.
type AuthConfig struct {
	Issuer                string   `json:"issuer"`
	ClientID              string   `json:"client_id"`
	Audience              string   `json:"audience"`
	Scopes                []string `json:"scopes"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint,omitempty"`
	EndSessionEndpoint    string   `json:"end_session_endpoint,omitempty"`
}

// MeResponse is returned by GET /auth/me.
type MeResponse struct {
	Subject   string         `json:"sub"`
	ExpiresAt time.Time      `json:"expires_at,omitzero"`
	Claims    map[string]any `json:"claims"`
}

// AuthHandler serves the /auth routes.
type AuthHandler struct {
	cfg AuthConfig
}

// NewAuthHandler creates an AuthHandler.
func NewAuthHandler(cfg AuthConfig) *AuthHandler {
	return &AuthHandler{cfg: cfg}
}

// Config returns the public OIDC client configuration.
func (h *AuthHandler) Config(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=300")
	c.JSON(http.StatusOK, h.cfg)
}

// Me returns the validated claims of the caller's access token (empty for
// proxy-authenticated callers).
func (h *AuthHandler) Me(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		problem.Write(c, http.StatusUnauthorized, "not authenticated")
		return
	}

	claims := p.Claims
	if claims == nil {
		claims = map[string]any{} // proxy-authenticated callers have no token
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, MeResponse{Subject: p.Subject, ExpiresAt: p.ExpiresAt, Claims: claims})
}
