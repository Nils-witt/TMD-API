package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MapStyleResponse is the JSON representation of a map style.
type MapStyleResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	IsDefault bool   `json:"is_default"`
	MetaResponse
}

// MapStylesHandler serves the /api/v1/map-styles routes.
type MapStylesHandler struct {
	styles MapStyleService
}

// NewMapStylesHandler creates a MapStylesHandler.
func NewMapStylesHandler(styles MapStyleService) *MapStylesHandler {
	return &MapStylesHandler{styles: styles}
}

// List returns a page of map styles (before, limit).
func (h *MapStylesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	styles, next, err := h.styles.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]MapStyleResponse, 0, len(styles))
	for _, s := range styles {
		resp = append(resp, toMapStyleResponse(s))
	}

	writeList(c, "map_styles", resp, next)
}

// Get returns the map style with the id path parameter.
func (h *MapStylesHandler) Get(c *gin.Context) {
	s, err := h.styles.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMapStyleResponse(s))
}

// Create adds a map style.
//
//nolint:dupl // the same request shape as MessageTagsHandler.Create, for another entity
func (h *MapStylesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	u := requiredField[string](d, "url")

	isDefault := field[bool](d, "is_default")
	if !d.finish(c) {
		return
	}

	s, err := h.styles.Create(c.Request.Context(), domain.MapStyle{Name: name.Value, URL: u.Value, IsDefault: isDefault.Value})
	writeCreatedOrError(c, err, "/api/v1/map-styles/"+s.ID, func() any { return toMapStyleResponse(s) })
}

// Replace (PUT) replaces the map style with the id path parameter.
func (h *MapStylesHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the map style.
func (h *MapStylesHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

//nolint:dupl // the same update flow as UnitTypesHandler.update, for another entity
func (h *MapStylesHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.MapStylePatch{
		Name:      field[string](d, "name"),
		URL:       field[string](d, "url"),
		IsDefault: field[bool](d, "is_default"),
	}
	if !d.finish(c) {
		return
	}

	s, err := h.styles.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMapStyleResponse(s))
}

// Delete soft-deletes the map style with the id path parameter.
func (h *MapStylesHandler) Delete(c *gin.Context) {
	if err := h.styles.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toMapStyleResponse(s domain.MapStyle) MapStyleResponse {
	return MapStyleResponse{ID: s.ID, Name: s.Name, URL: s.URL, IsDefault: s.IsDefault, MetaResponse: toMetaResponse(s.Meta)}
}
