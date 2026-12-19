package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// CatalogEntryResponse is the JSON representation of a mission type group,
// logbook type or file type.
type CatalogEntryResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ChatEnabled is set for scopes only.
	ChatEnabled *bool `json:"chat_enabled,omitempty"`
	// Type is set for scopes only: testing, training or production.
	Type string `json:"type,omitempty"`
	// ParentID is set for scopes only, where it points at null for a
	// top-level scope: the outer pointer leaves the field out elsewhere.
	ParentID **string `json:"parent_id,omitempty"`
	MetaResponse
}

// CatalogHandler serves the routes of one name-only catalog below basePath.
type CatalogHandler struct {
	catalog  CatalogService
	basePath string
}

// NewCatalogHandler creates a CatalogHandler for the catalog served at
// basePath (e.g. /api/v1/logbook-types).
func NewCatalogHandler(catalog CatalogService, basePath string) *CatalogHandler {
	return &CatalogHandler{catalog: catalog, basePath: basePath}
}

// List returns a page of entries (before, limit).
func (h *CatalogHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	entries, next, err := h.catalog.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]CatalogEntryResponse, 0, len(entries))
	for _, e := range entries {
		resp = append(resp, h.response(e))
	}

	writeList(c, string(h.catalog.Kind()), resp, next)
}

// Get returns the entry with the id path parameter.
func (h *CatalogHandler) Get(c *gin.Context) {
	e, err := h.catalog.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, h.response(e))
}

// scopes reports whether the handler serves the mission scopes, which have
// the chat flag and a type.
func (h *CatalogHandler) scopes() bool { return h.catalog.Kind() == domain.CatalogScopes }

func (h *CatalogHandler) response(e domain.CatalogEntry) CatalogEntryResponse {
	r := toCatalogEntryResponse(e)
	if h.scopes() {
		r.ChatEnabled = &e.ChatEnabled
		r.Type = string(e.Type)
		parent := optionalID(e.ParentID)
		r.ParentID = &parent
	}

	return r
}

// chatField decodes chat_enabled for scopes; it is optional even in PUT, so
// older clients keep working.
func (h *CatalogHandler) chatField(d *bodyDecoder) usecase.Field[bool] {
	if !h.scopes() {
		return usecase.Field[bool]{}
	}

	return decodeField[bool](d, "chat_enabled", false)
}

// typeField decodes the type of scopes; like chat_enabled it is optional
// even in PUT, where a missing type keeps the stored one. Updates may only
// repeat the stored type (see usecase.CatalogPatch).
func (h *CatalogHandler) typeField(d *bodyDecoder) usecase.Field[domain.ScopeType] {
	if !h.scopes() {
		return usecase.Field[domain.ScopeType]{}
	}

	return decodeField[domain.ScopeType](d, "type", false)
}

// parentField decodes the parent_id of scopes (null for a top-level one);
// optional even in PUT, where a missing parent_id keeps the stored one.
func (h *CatalogHandler) parentField(d *bodyDecoder) usecase.Field[string] {
	if !h.scopes() {
		return usecase.Field[string]{}
	}

	return nullableID(decodeField[*string](d, "parent_id", false))
}

// Create adds an entry.
func (h *CatalogHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")

	chat := h.chatField(d)
	typ := h.typeField(d)
	parent := h.parentField(d)

	if !d.finish(c) {
		return
	}

	e, err := h.catalog.CreateEntry(c.Request.Context(), domain.CatalogEntry{
		Name: name.Value, ChatEnabled: chat.Value, Type: typ.Value, ParentID: parent.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, h.basePath+"/"+e.ID, h.response(e))
}

// Replace (PUT) replaces the entry with the id path parameter.
func (h *CatalogHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the entry.
func (h *CatalogHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *CatalogHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.CatalogPatch{
		Name: field[string](d, "name"), ChatEnabled: h.chatField(d), Type: h.typeField(d), ParentID: h.parentField(d),
	}
	if !d.finish(c) {
		return
	}

	e, err := h.catalog.UpdateEntry(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, h.response(e))
}

// Delete soft-deletes the entry with the id path parameter.
func (h *CatalogHandler) Delete(c *gin.Context) {
	if err := h.catalog.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toCatalogEntryResponse(e domain.CatalogEntry) CatalogEntryResponse {
	return CatalogEntryResponse{ID: e.ID, Name: e.Name, MetaResponse: toMetaResponse(e.Meta)}
}

// MissionTypeResponse is the JSON representation of a mission type.
type MissionTypeResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	GroupID     string `json:"group_id"`
	Description string `json:"description"`
	// TransportRequest offers the type to UHS functions for transport
	// requests.
	TransportRequest bool `json:"transport_request"`
	MetaResponse
}

// MissionTypesHandler serves the /api/v1/mission-types routes.
type MissionTypesHandler struct {
	types MissionTypeService
}

// NewMissionTypesHandler creates a MissionTypesHandler.
func NewMissionTypesHandler(types MissionTypeService) *MissionTypesHandler {
	return &MissionTypesHandler{types: types}
}

// List returns a page of mission types (before, limit).
func (h *MissionTypesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	types, next, err := h.types.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]MissionTypeResponse, 0, len(types))
	for _, t := range types {
		resp = append(resp, toMissionTypeResponse(t))
	}

	writeList(c, "mission_types", resp, next)
}

// Get returns the mission type with the id path parameter.
func (h *MissionTypesHandler) Get(c *gin.Context) {
	t, err := h.types.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMissionTypeResponse(t))
}

// Create adds a mission type.
func (h *MissionTypesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	group := requiredField[string](d, "group_id")
	description := field[string](d, "description")

	transport := field[bool](d, "transport_request")
	if !d.finish(c) {
		return
	}

	t, err := h.types.Create(c.Request.Context(), domain.MissionType{
		Name: name.Value, GroupID: group.Value, Description: description.Value, TransportRequest: transport.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/mission-types/"+t.ID, toMissionTypeResponse(t))
}

// Replace (PUT) replaces the mission type with the id path parameter.
func (h *MissionTypesHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the mission type.
func (h *MissionTypesHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *MissionTypesHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.MissionTypePatch{
		Name:             field[string](d, "name"),
		GroupID:          field[string](d, "group_id"),
		Description:      field[string](d, "description"),
		TransportRequest: field[bool](d, "transport_request"),
	}
	if !d.finish(c) {
		return
	}

	t, err := h.types.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMissionTypeResponse(t))
}

// Delete soft-deletes the mission type with the id path parameter.
func (h *MissionTypesHandler) Delete(c *gin.Context) {
	if err := h.types.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toMissionTypeResponse(t domain.MissionType) MissionTypeResponse {
	return MissionTypeResponse{
		ID: t.ID, Name: t.Name, GroupID: t.GroupID, Description: t.Description,
		TransportRequest: t.TransportRequest, MetaResponse: toMetaResponse(t.Meta),
	}
}
