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

// MapViewJSON is a map's start view. The pointers tell a missing member
// from a zero.
type MapViewJSON struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	Zoom      *float64 `json:"zoom"`
}

func toMapViewJSON(v *domain.MapView) *MapViewJSON {
	if v == nil {
		return nil
	}

	return &MapViewJSON{Latitude: &v.Latitude, Longitude: &v.Longitude, Zoom: &v.Zoom}
}

// ScopeMapSettingsResponse is the JSON representation of the map defaults of
// the session's scope. default_overlays and default_view are the scope's own,
// null while it inherits them; the metadata is absent while it inherits both.
type ScopeMapSettingsResponse struct {
	ScopeID                  *string      `json:"scope_id"`
	DefaultOverlays          []string     `json:"default_overlays"`
	EffectiveDefaultOverlays []string     `json:"effective_default_overlays"`
	Source                   string       `json:"source"`
	SourceScopeID            *string      `json:"source_scope_id"`
	DefaultView              *MapViewJSON `json:"default_view"`
	EffectiveDefaultView     *MapViewJSON `json:"effective_default_view"`
	ViewSource               string       `json:"view_source"`
	ViewSourceScopeID        *string      `json:"view_source_scope_id"`
	*MetaResponse
}

func (r ScopeMapSettingsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}

	return r.MetaResponse.etag()
}

// scopeMapSettingsReadOnly are the response fields a client may send back.
var scopeMapSettingsReadOnly = []string{
	"scope_id", "effective_default_overlays", "source", "source_scope_id",
	"effective_default_view", "view_source", "view_source_scope_id",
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

// Replace (PUT) sets the scope's own default overlays and view; null
// inherits one.
func (h *ScopeMapSettingsHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the scope's own settings.
func (h *ScopeMapSettingsHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *ScopeMapSettingsHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	overlays := requiredField[*[]string](d, "default_overlays")
	view := requiredField[*MapViewJSON](d, "default_view")

	p := usecase.ScopeMapSettingsPatch{DefaultView: fromMapViewJSON(d, "default_view", view)}
	if overlays.Set {
		p.DefaultOverlays = usecase.Set[[]string](nil)
		if overlays.Value != nil {
			p.DefaultOverlays.Value = slicesx.NonNil(*overlays.Value)
		}
	}

	if !d.finish(c, scopeMapSettingsReadOnly...) {
		return
	}
	// A patch without either field changes nothing.
	if !p.DefaultOverlays.Set && !p.DefaultView.Set {
		h.Get(c)
		return
	}

	m, err := h.settings.Update(c.Request.Context(), p)
	h.write(c, m, err)
}

// fromMapViewJSON turns a decoded nullable view into the domain form; a view
// lacks none of its members.
func fromMapViewJSON(d *bodyDecoder, key string, f usecase.Field[*MapViewJSON]) usecase.Field[*domain.MapView] {
	if !f.Set || f.Value == nil {
		return usecase.Field[*domain.MapView]{Set: f.Set}
	}

	v := f.Value
	if v.Latitude == nil || v.Longitude == nil || v.Zoom == nil {
		d.fail("%s needs latitude, longitude and zoom", key)
		return usecase.Field[*domain.MapView]{}
	}

	return usecase.Set(&domain.MapView{Latitude: *v.Latitude, Longitude: *v.Longitude, Zoom: *v.Zoom})
}

// Delete lets the scope inherit its default overlays and view again and
// returns the settings then in effect.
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
		EffectiveDefaultView:     toMapViewJSON(m.EffectiveDefaultView),
		ViewSource:               m.ViewSource,
		ViewSourceScopeID:        optionalString(m.ViewSourceScopeID),
	}

	if m.Own {
		out.DefaultOverlays = m.DefaultOverlays
		out.DefaultView = toMapViewJSON(m.DefaultView)
		meta := toMetaResponse(m.Meta)
		out.MetaResponse = &meta
	}

	return out
}
