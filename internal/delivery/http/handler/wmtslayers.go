package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// GeoBoundsJSON is an area in degrees. The pointers tell a missing member
// from a zero.
type GeoBoundsJSON struct {
	West  *float64 `json:"west"`
	South *float64 `json:"south"`
	East  *float64 `json:"east"`
	North *float64 `json:"north"`
}

// WMTSLayerResponse is the JSON representation of a WMTS layer.
type WMTSLayerResponse struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Description     string        `json:"description"`
	CapabilitiesURL string        `json:"capabilities_url"`
	Layer           string        `json:"layer"`
	TileURL         string        `json:"tile_url"`
	TileSize        int           `json:"tile_size"`
	MinZoom         int           `json:"min_zoom"`
	MaxZoom         int           `json:"max_zoom"`
	Bounds          GeoBoundsJSON `json:"bounds"`
	Attribution     string        `json:"attribution"`
	MetaResponse
}

// WMTSLayersHandler serves the /api/v1/wmts-layers routes.
type WMTSLayersHandler struct {
	layers WMTSLayerService
}

// NewWMTSLayersHandler creates a WMTSLayersHandler.
func NewWMTSLayersHandler(layers WMTSLayerService) *WMTSLayersHandler {
	return &WMTSLayersHandler{layers: layers}
}

// List returns a page of WMTS layers (before, limit).
func (h *WMTSLayersHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	layers, next, err := h.layers.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]WMTSLayerResponse, 0, len(layers))
	for _, l := range layers {
		resp = append(resp, toWMTSLayerResponse(l))
	}

	writeList(c, "wmts_layers", resp, next)
}

// Get returns the WMTS layer with the id path parameter.
func (h *WMTSLayersHandler) Get(c *gin.Context) {
	l, err := h.layers.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toWMTSLayerResponse(l))
}

// Create adds a WMTS layer.
func (h *WMTSLayersHandler) Create(c *gin.Context) {
	p, ok := readWMTSLayer(c, modeCreate)
	if !ok {
		return
	}

	l, err := h.layers.Create(c.Request.Context(), p)
	writeCreatedOrError(c, err, "/api/v1/wmts-layers/"+l.ID, func() any { return toWMTSLayerResponse(l) })
}

// Replace (PUT) replaces the WMTS layer with the id path parameter.
func (h *WMTSLayersHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the WMTS layer.
func (h *WMTSLayersHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *WMTSLayersHandler) update(c *gin.Context, mode decodeMode) {
	p, ok := readWMTSLayer(c, mode)
	if !ok {
		return
	}

	l, err := h.layers.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toWMTSLayerResponse(l))
}

// Delete soft-deletes the WMTS layer with the id path parameter.
func (h *WMTSLayersHandler) Delete(c *gin.Context) {
	if err := h.layers.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// readWMTSLayer decodes the request body. It writes a 400 response and
// returns false on failure.
func readWMTSLayer(c *gin.Context, mode decodeMode) (usecase.WMTSLayerPatch, bool) {
	d := readBody(c, mode)
	if d == nil {
		return usecase.WMTSLayerPatch{}, false
	}

	p := usecase.WMTSLayerPatch{
		Name:            requiredField[string](d, "name"),
		Description:     field[string](d, "description"),
		CapabilitiesURL: requiredField[string](d, "capabilities_url"),
		Layer:           requiredField[string](d, "layer"),
		TileURL:         requiredField[string](d, "tile_url"),
		TileSize:        requiredField[int](d, "tile_size"),
		MinZoom:         requiredField[int](d, "min_zoom"),
		MaxZoom:         requiredField[int](d, "max_zoom"),
		Bounds:          boundsField(d, "bounds"),
		Attribution:     field[string](d, "attribution"),
	}

	return p, d.finish(c)
}

// boundsField decodes the required field key, which lacks none of its
// members.
func boundsField(d *bodyDecoder, key string) usecase.Field[domain.GeoBounds] {
	f := requiredField[GeoBoundsJSON](d, key)
	if !f.Set {
		return usecase.Field[domain.GeoBounds]{}
	}

	b := f.Value
	if b.West == nil || b.South == nil || b.East == nil || b.North == nil {
		d.fail("%s needs west, south, east and north", key)
		return usecase.Field[domain.GeoBounds]{}
	}

	return usecase.Set(domain.GeoBounds{West: *b.West, South: *b.South, East: *b.East, North: *b.North})
}

func toWMTSLayerResponse(l domain.WMTSLayer) WMTSLayerResponse {
	b := l.Bounds

	return WMTSLayerResponse{
		ID: l.ID, Name: l.Name, Description: l.Description, CapabilitiesURL: l.CapabilitiesURL, Layer: l.Layer,
		TileURL: l.TileURL, TileSize: l.TileSize, MinZoom: l.MinZoom, MaxZoom: l.MaxZoom,
		Bounds:      GeoBoundsJSON{West: &b.West, South: &b.South, East: &b.East, North: &b.North},
		Attribution: l.Attribution, MetaResponse: toMetaResponse(l.Meta),
	}
}
