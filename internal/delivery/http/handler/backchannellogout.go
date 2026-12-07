package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxLogoutRequestBytes caps the body of a request that stays
// unauthenticated until its logout token is verified.
const maxLogoutRequestBytes = 64 << 10

// BackchannelLogouts applies back-channel logout tokens
// (usecase.LogoutService).
type BackchannelLogouts interface {
	BackchannelLogout(ctx context.Context, rawToken string) error
}

// BackchannelLogoutHandler serves POST /auth/backchannel-logout (OpenID
// Connect Back-Channel Logout 1.0). The provider calls it when a user's
// session there ends; the logout token is the only authentication. As the
// spec requires, it answers 200 or 400 with an OAuth-style JSON error,
// neither cacheable.
type BackchannelLogoutHandler struct {
	logouts BackchannelLogouts
}

// NewBackchannelLogoutHandler creates a BackchannelLogoutHandler.
func NewBackchannelLogoutHandler(logouts BackchannelLogouts) *BackchannelLogoutHandler {
	return &BackchannelLogoutHandler{logouts: logouts}
}

// Logout applies the form parameter logout_token.
func (h *BackchannelLogoutHandler) Logout(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxLogoutRequestBytes)

	raw := c.Request.PostFormValue("logout_token")
	if raw == "" {
		logoutError(c, "invalid_request", "missing logout_token")
		return
	}

	err := h.logouts.BackchannelLogout(c.Request.Context(), raw)
	switch {
	case err == nil:
		c.Status(http.StatusOK)
	case errors.Is(err, domain.ErrInvalid):
		slog.WarnContext(c.Request.Context(), "back-channel logout token rejected", "error", err)
		logoutError(c, "invalid_request", "invalid logout_token")
	default:
		slog.ErrorContext(c.Request.Context(), "back-channel logout failed", "error", err)
		logoutError(c, "server_error", "the logout could not be applied")
	}
}

func logoutError(c *gin.Context, code, description string) {
	c.JSON(http.StatusBadRequest, gin.H{"error": code, "error_description": description})
}
