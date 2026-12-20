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

// ScopeMapSettingsResponse is the JSON representation of the map defaults of
// the session's scope. default_overlays and the metadata are the scope's own,
// absent while it inherits them.
type ScopeMapSettingsResponse struct {
	ScopeID                  *string  `json:"scope_id"`
	DefaultOverlays          []string `json:"default_overlays"`
	EffectiveDefaultOverlays []string `json:"effective_default_overlays"`
	Source                   string   `json:"source"`
	SourceScopeID            *string  `json:"source_scope_id"`
	*MetaResponse
}

func (r ScopeMapSettingsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}

	return r.MetaResponse.etag()
}

// ScopeMapSettingsHandler serves the /api/v1/scope-map-settings routes.
type ScopeMapSettingsHandler struct {
	settings ScopeMapSettingsService
}

// NewScopeMapSettingsHandler creates a ScopeMapSettingsHandler.
func NewScopeMapSettingsHandler(settings ScopeMapSettingsService) *ScopeMapSettingsHandler {
	return &ScopeMapSettingsHandler{settings: settings}
}

// Get returns the map defaults of the session's scope.
func (h *ScopeMapSettingsHandler) Get(c *gin.Context) {
	m, err := h.settings.Get(c.Request.Context())
	h.write(c, m, err)
}

// Replace (PUT) sets the scope's own default overlays.
func (h *ScopeMapSettingsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	overlays := requiredField[[]string](d, "default_overlays")
	if !d.finish(c, "scope_id", "effective_default_overlays", "source", "source_scope_id") {
		return
	}

	m, err := h.settings.Set(c.Request.Context(), slicesx.NonNil(overlays.Value))
	h.write(c, m, err)
}

// Delete lets the scope inherit its default overlays again and returns the
// settings then in effect.
func (h *ScopeMapSettingsHandler) Delete(c *gin.Context) {
	m, err := h.settings.Clear(c.Request.Context())
	h.write(c, m, err)
}

func (h *ScopeMapSettingsHandler) write(c *gin.Context, m domain.ScopeMapSettings, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toScopeMapSettingsResponse(m))
}

func toScopeMapSettingsResponse(m domain.ScopeMapSettings) ScopeMapSettingsResponse {
	out := ScopeMapSettingsResponse{
		ScopeID:                  optionalString(m.ScopeID),
		EffectiveDefaultOverlays: slicesx.NonNil(m.EffectiveDefaultOverlays),
		Source:                   m.Source,
		SourceScopeID:            optionalString(m.SourceScopeID),
	}

	if m.Own {
		out.DefaultOverlays = slicesx.NonNil(m.DefaultOverlays)
		meta := toMetaResponse(m.Meta)
		out.MetaResponse = &meta
	}

	return out
}
