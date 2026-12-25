package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// ScreenService is the use case behind the screen routes
// (usecase.ScreenService).
type ScreenService interface {
	middleware.ScreenAuthenticator
	Register(ctx context.Context, userAgent string) (sc domain.Screen, credential string, err error)
	OverlayToken(ctx context.Context, sc domain.Screen) (raw string, expires time.Time, err error)
	List(ctx context.Context) ([]domain.Screen, error)
	LinkMaxDuration() time.Duration
	Link(ctx context.Context, id string, r usecase.ScreenLinkRequest) (domain.Screen, error)
	UpdateLink(ctx context.Context, id string, p usecase.ScreenLinkPatch) (domain.Screen, error)
	Unlink(ctx context.Context, id string) error
	Send(ctx context.Context, id string, p usecase.ScreenStatePatch) (domain.Screen, error)
}

// ScreenRegisteredResponse is returned once, to the screen.
type ScreenRegisteredResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Credential is the bearer token of the screen.
	Credential string `json:"credential"`
}

// ScreenLinkResponse is what a screen shows and until when.
type ScreenLinkResponse struct {
	// Scope.ID is empty for the Global scope.
	Scope     AttributionResponse `json:"scope"`
	LinkedAt  string              `json:"linked_at"`
	ExpiresAt string              `json:"expires_at"`
	Patients  bool                `json:"patients"`
	Messages  bool                `json:"messages"`
	State     domain.ScreenState  `json:"state"`
}

func toScreenLinkResponse(l *domain.ScreenLink) *ScreenLinkResponse {
	if l == nil {
		return nil
	}

	return &ScreenLinkResponse{
		Scope:    AttributionResponse{ID: l.ScopeID, Name: l.ScopeName},
		LinkedAt: formatTime(l.LinkedAt), ExpiresAt: formatTime(l.ExpiresAt),
		Patients: l.Patients, Messages: l.Messages, State: l.State,
	}
}

// ScreenSelfResponse is what a screen learns about itself.
type ScreenSelfResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Link is null while no operator linked the screen.
	Link *ScreenLinkResponse `json:"link"`
	// Permissions are the functional permissions of the link.
	Permissions []string `json:"permissions"`
}

// ScreenResponse is a screen as operators see it.
type ScreenResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	UserAgent string `json:"user_agent"`
	CreatedAt string `json:"created_at"`
	LastSeen  string `json:"last_seen"`
	// Link is null while the screen is not linked.
	Link *ScreenOperatorLinkResponse `json:"link"`
}

// ScreenOperatorLinkResponse adds who linked the screen.
type ScreenOperatorLinkResponse struct {
	ScreenLinkResponse

	LinkedBy string `json:"linked_by"`
}

func toScreenResponse(s domain.Screen) ScreenResponse {
	out := ScreenResponse{
		ID: s.ID, Name: s.Name, UserAgent: s.UserAgent, CreatedAt: formatTime(s.CreatedAt), LastSeen: formatTime(s.LastSeen),
	}
	if s.Link != nil {
		out.Link = &ScreenOperatorLinkResponse{ScreenLinkResponse: *toScreenLinkResponse(s.Link), LinkedBy: s.Link.LinkedBy}
	}

	return out
}

// ScreensHandler serves the screen routes.
type ScreensHandler struct {
	screens ScreenService
}

// NewScreensHandler creates a ScreensHandler.
func NewScreensHandler(screens ScreenService) *ScreensHandler {
	return &ScreensHandler{screens: screens}
}

// Register adds a screen. It needs no sign-in: the screen can do nothing
// until an operator links it.
func (h *ScreensHandler) Register(c *gin.Context) {
	sc, credential, err := h.screens.Register(c.Request.Context(), c.Request.UserAgent())
	if errors.Is(err, domain.ErrTooManyScreens) {
		problem.Write(c, http.StatusTooManyRequests, domain.ErrTooManyScreens.Error())
		return
	}

	if err != nil {
		writeError(c, err)
		return
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, ScreenRegisteredResponse{ID: sc.ID, Name: sc.Name, Credential: credential})
}

// Self returns the calling screen with its link.
func (h *ScreensHandler) Self(c *gin.Context) {
	sc := callingScreen(c)
	c.JSON(http.StatusOK, ScreenSelfResponse{
		ID: sc.ID, Name: sc.Name, Link: toScreenLinkResponse(sc.Link), Permissions: sc.Permissions().Names(),
	})
}

// callingScreen returns the screen of a request middleware.RequireScreen let
// through.
func callingScreen(c *gin.Context) domain.Screen {
	p, _ := middleware.PrincipalFrom(c)
	if p.Screen == nil {
		return domain.Screen{}
	}

	return *p.Screen
}

// OverlayTokenResponse is a token for the tile server, null while the screen
// has no overlay to load.
type OverlayTokenResponse struct {
	Token     *string `json:"token"`
	ExpiresAt *string `json:"expires_at"`
}

// OverlayToken returns the token the calling screen loads its overlays with.
func (h *ScreensHandler) OverlayToken(c *gin.Context) {
	raw, expires, err := h.screens.OverlayToken(c.Request.Context(), callingScreen(c))
	if err != nil {
		writeError(c, err)
		return
	}

	c.Header("Cache-Control", "no-store")

	resp := OverlayTokenResponse{Token: optionalString(raw)}
	if raw != "" {
		resp.ExpiresAt = optionalTime(&expires)
	}

	c.JSON(http.StatusOK, resp)
}

// List returns the screens waiting to be linked and those of the session's
// scope.
func (h *ScreensHandler) List(c *gin.Context) {
	list, err := h.screens.List(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	out := make([]ScreenResponse, len(list))
	for i, s := range list {
		out[i] = toScreenResponse(s)
	}

	c.JSON(http.StatusOK, gin.H{"screens": out, "link_max_seconds": int64(h.screens.LinkMaxDuration() / time.Second)})
}

// Link links a screen ({"expires_at", "patients", "messages"}).
func (h *ScreensHandler) Link(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	expires := timeField(d, "expires_at", requiredField[string](d, "expires_at"))
	patients, messages := field[bool](d, "patients"), field[bool](d, "messages")

	if !d.finish(c) {
		return
	}

	sc, err := h.screens.Link(c.Request.Context(), c.Param("id"), usecase.ScreenLinkRequest{
		ExpiresAt: expires.Value, Patients: patients.Value, Messages: messages.Value,
	})
	writeScreen(c, sc, err)
}

// PatchLink renews a link or switches what it shows.
func (h *ScreensHandler) PatchLink(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	p := usecase.ScreenLinkPatch{
		ExpiresAt: timeField(d, "expires_at", field[string](d, "expires_at")),
		Patients:  field[bool](d, "patients"), Messages: field[bool](d, "messages"),
	}
	if !d.finish(c) {
		return
	}

	sc, err := h.screens.UpdateLink(c.Request.Context(), c.Param("id"), p)
	writeScreen(c, sc, err)
}

// Unlink ends a link.
func (h *ScreensHandler) Unlink(c *gin.Context) {
	if err := h.screens.Unlink(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Send changes what a screen shows ({"layout", "selection", "map"}); a null
// member clears its part.
func (h *ScreensHandler) Send(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	p := usecase.ScreenStatePatch{
		Layout:    field[json.RawMessage](d, "layout"),
		Selection: field[*domain.ScreenSelection](d, "selection"),
		Map:       field[*domain.ScreenMap](d, "map"),
	}
	if string(p.Layout.Value) == "null" {
		p.Layout.Value = nil
	}

	if !d.finish(c) {
		return
	}

	sc, err := h.screens.Send(c.Request.Context(), c.Param("id"), p)
	writeScreen(c, sc, err)
}

func writeScreen(c *gin.Context, sc domain.Screen, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, toScreenResponse(sc))
}

// timeField parses a decoded RFC 3339 timestamp.
func timeField(d *bodyDecoder, key string, f usecase.Field[string]) usecase.Field[time.Time] {
	if !f.Set {
		return usecase.Field[time.Time]{}
	}

	t, err := time.Parse(time.RFC3339Nano, f.Value)
	if err != nil {
		d.fail("%s must be an RFC 3339 timestamp", key)
		return usecase.Field[time.Time]{}
	}

	return usecase.Set(t)
}
