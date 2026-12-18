package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MapSettingsResponse is the JSON representation of the map settings.
// The metadata is absent before the first change.
type MapSettingsResponse struct {
	DefaultOverlays   []string `json:"default_overlays"`
	ProposedDownloads []string `json:"proposed_downloads"`
	*MetaResponse
}

// etag is empty before the first change, when there is no metadata.
func (r MapSettingsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}

	return r.MetaResponse.etag()
}

// MapSettingsHandler serves the /api/v1/map-settings routes.
type MapSettingsHandler struct {
	settings MapSettingsService
}

// NewMapSettingsHandler creates a MapSettingsHandler.
func NewMapSettingsHandler(settings MapSettingsService) *MapSettingsHandler {
	return &MapSettingsHandler{settings: settings}
}

// Get returns the map settings.
func (h *MapSettingsHandler) Get(c *gin.Context) {
	m, err := h.settings.Get(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMapSettingsResponse(m))
}

// Replace (PUT) replaces the map settings.
func (h *MapSettingsHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the map settings.
func (h *MapSettingsHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *MapSettingsHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.MapSettingsPatch{
		DefaultOverlays:   field[[]string](d, "default_overlays"),
		ProposedDownloads: field[[]string](d, "proposed_downloads"),
	}
	if !d.finish(c) {
		return
	}
	// A patch without either field changes nothing.
	if !p.DefaultOverlays.Set && !p.ProposedDownloads.Set {
		h.Get(c)
		return
	}
	// null is no overlays.
	p.DefaultOverlays.Value = slicesx.NonNil(p.DefaultOverlays.Value)
	p.ProposedDownloads.Value = slicesx.NonNil(p.ProposedDownloads.Value)

	m, err := h.settings.Update(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMapSettingsResponse(m))
}

func toMapSettingsResponse(m domain.MapSettings) MapSettingsResponse {
	out := MapSettingsResponse{
		DefaultOverlays:   slicesx.NonNil(m.DefaultOverlays),
		ProposedDownloads: slicesx.NonNil(m.ProposedDownloads),
	}

	if !m.CreatedAt.IsZero() {
		meta := toMetaResponse(m.Meta)
		out.MetaResponse = &meta
	}

	return out
}
