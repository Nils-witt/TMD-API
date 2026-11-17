package handler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Overlays provides the map overlays of a tile server.
type Overlays interface {
	List(ctx context.Context) ([]domain.Overlay, error)
	Bounds(ctx context.Context, id string) (domain.OverlayBounds, error)
	Tile(ctx context.Context, id string, c domain.TileCoord, cond usecase.TileConditions) (usecase.Tile, error)
}

// OverlayResponse is an overlay of GET /api/v1/overlays.
type OverlayResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// OverlaysResponse is GET /api/v1/overlays: whether a tile server is
// configured, and its overlays.
type OverlaysResponse struct {
	Enabled  bool              `json:"enabled"`
	Overlays []OverlayResponse `json:"overlays"`
}

// OverlayBoundsResponse is GET /api/v1/overlays/{id}/bounds.
type OverlayBoundsResponse struct {
	West    float64 `json:"west"`
	South   float64 `json:"south"`
	East    float64 `json:"east"`
	North   float64 `json:"north"`
	MinZoom int     `json:"min_zoom"`
	MaxZoom int     `json:"max_zoom"`
}

// OverlaysHandler serves the /api/v1/overlays routes, proxied from the tile
// server so its token stays on the server. Without a tile server (nil
// overlays) the list is empty and disabled, and the other routes answer 404.
// An overlay the caller was not granted (see OverlayAccessService) is left
// out of the list and answers 404, as if the tile server did not have it.
type OverlaysHandler struct {
	overlays Overlays
	access   OverlayAccessService
	identity IdentityService
}

// NewOverlaysHandler creates an OverlaysHandler; overlays may be nil.
func NewOverlaysHandler(overlays Overlays, access OverlayAccessService, identity IdentityService) *OverlaysHandler {
	return &OverlaysHandler{overlays: overlays, access: access, identity: identity}
}

func (h *OverlaysHandler) caller(c *gin.Context) usecase.OverlayCaller {
	p, _ := middleware.PrincipalFrom(c)
	// overlays.manage grants access to the overlays, so it sees them all.
	all := h.identity.IsAdmin(p) || domain.PermissionsFrom(c.Request.Context()).Has(domain.PermissionOverlaysManage)
	return usecase.OverlayCaller{Groups: p.Groups, IsAdmin: all}
}

// allowed answers 404 and reports false if the caller may not see the
// overlay with the id path parameter.
func (h *OverlaysHandler) allowed(c *gin.Context) bool {
	ok, err := h.access.Allowed(c.Request.Context(), h.caller(c), c.Param("id"))
	if err != nil {
		writeOverlayError(c, err)
		return false
	}
	if !ok {
		problem.Write(c, http.StatusNotFound, usecase.ErrOverlayNotFound.Error())
	}
	return ok
}

// List lists the overlays the caller may see.
func (h *OverlaysHandler) List(c *gin.Context) {
	if h.overlays == nil {
		c.JSON(http.StatusOK, OverlaysResponse{Overlays: []OverlayResponse{}})
		return
	}
	list, err := h.overlays.List(c.Request.Context())
	if err != nil {
		writeOverlayError(c, err)
		return
	}
	if list, err = h.access.Visible(c.Request.Context(), h.caller(c), list); err != nil {
		writeOverlayError(c, err)
		return
	}
	out := OverlaysResponse{Enabled: true, Overlays: make([]OverlayResponse, len(list))}
	for i, o := range list {
		out.Overlays[i] = OverlayResponse{ID: o.ID, Name: o.Name, Description: o.Description}
	}
	c.JSON(http.StatusOK, out)
}

// Bounds returns the extent of an overlay's tiles.
func (h *OverlaysHandler) Bounds(c *gin.Context) {
	if h.overlays == nil {
		problem.Write(c, http.StatusNotFound, usecase.ErrOverlayNotFound.Error())
		return
	}
	if !h.allowed(c) {
		return
	}
	b, err := h.overlays.Bounds(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeOverlayError(c, err)
		return
	}
	c.JSON(http.StatusOK, OverlayBoundsResponse{
		West: b.West, South: b.South, East: b.East, North: b.North,
		MinZoom: b.MinZoom, MaxZoom: b.MaxZoom,
	})
}

// Tile streams a tile of an overlay's current version, passing on the tile
// server's cache validators so browsers revalidate instead of fetching it
// again.
func (h *OverlaysHandler) Tile(c *gin.Context) {
	if h.overlays == nil {
		problem.Write(c, http.StatusNotFound, usecase.ErrOverlayNotFound.Error())
		return
	}
	if !h.allowed(c) {
		return
	}
	z, zErr := strconv.Atoi(c.Param("z"))
	x, xErr := strconv.Atoi(c.Param("x"))
	y, yErr := strconv.Atoi(strings.TrimSuffix(c.Param("y"), ".png"))
	if errors.Join(zErr, xErr, yErr) != nil {
		problem.Write(c, http.StatusBadRequest, usecase.ErrInvalidTile.Error())
		return
	}
	tile, err := h.overlays.Tile(c.Request.Context(), c.Param("id"), domain.TileCoord{Z: z, X: x, Y: y}, usecase.TileConditions{
		IfNoneMatch:     c.GetHeader("If-None-Match"),
		IfModifiedSince: c.GetHeader("If-Modified-Since"),
	})
	if err != nil {
		writeOverlayError(c, err)
		return
	}
	hdr := c.Writer.Header()
	setHeader(hdr, "ETag", tile.ETag)
	setHeader(hdr, "Last-Modified", tile.LastModified)
	setHeader(hdr, "Cache-Control", tile.CacheControl)
	if tile.NotModified {
		c.Status(http.StatusNotModified)
		return
	}
	defer func() { _ = tile.Body.Close() }()
	// Only images are passed on, so the tile server cannot have the browser
	// render anything else from this origin.
	if !strings.HasPrefix(tile.ContentType, "image/") {
		hdr.Del("ETag")
		hdr.Del("Last-Modified")
		hdr.Del("Cache-Control")
		slog.WarnContext(c.Request.Context(), "tile server answered a tile that is not an image", "content_type", tile.ContentType)
		problem.Write(c, http.StatusBadGateway, usecase.ErrOverlaysUnavailable.Error())
		return
	}
	hdr.Set("Content-Type", tile.ContentType)
	hdr.Set("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, tile.Body); err != nil && c.Request.Context().Err() == nil {
		slog.WarnContext(c.Request.Context(), "tile copy failed", "error", err)
	}
}

func setHeader(h http.Header, key, value string) {
	if value != "" {
		h.Set(key, value)
	}
}

// writeOverlayError answers an overlay request that failed.
func writeOverlayError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, usecase.ErrInvalidTile):
		problem.Write(c, http.StatusBadRequest, usecase.ErrInvalidTile.Error())
	case errors.Is(err, usecase.ErrOverlayNotFound):
		problem.Write(c, http.StatusNotFound, usecase.ErrOverlayNotFound.Error())
	case errors.Is(err, usecase.ErrOverlaysUnavailable):
		// The cause, which may name the tile server, stays in the log.
		slog.WarnContext(c.Request.Context(), "tile server request failed", "error", err)
		problem.Write(c, http.StatusBadGateway, usecase.ErrOverlaysUnavailable.Error())
	case errors.Is(err, context.Canceled):
		// The client went away; nobody reads the answer.
		c.Abort()
	default:
		internalError(c, err)
	}
}
