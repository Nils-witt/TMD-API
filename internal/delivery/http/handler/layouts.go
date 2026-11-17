package handler

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// LayoutResponse is the JSON representation of a dashboard layout.
type LayoutResponse struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Scope    string          `json:"scope"`
	Owner    *string         `json:"owner"`
	Groups   []string        `json:"groups"`
	Monitors json.RawMessage `json:"monitors"`
	Channels json.RawMessage `json:"channels"`
	MetaResponse
}

// PreferencesResponse is the JSON representation of the caller's
// preferences.
type PreferencesResponse struct {
	DefaultLayoutID *string `json:"default_layout_id"`
}

// LayoutsHandler serves the /api/v1/layouts and /api/v1/me/preferences
// routes.
type LayoutsHandler struct {
	layouts  LayoutService
	identity IdentityService
}

// NewLayoutsHandler creates a LayoutsHandler. identity decides who may write
// the global layouts.
func NewLayoutsHandler(layouts LayoutService, identity IdentityService) *LayoutsHandler {
	return &LayoutsHandler{layouts: layouts, identity: identity}
}

func (h *LayoutsHandler) actor(c *gin.Context) usecase.LayoutActor {
	p, _ := middleware.PrincipalFrom(c)
	// layouts.manage writes the global and group layouts and sees them all.
	manage := domain.PermissionsFrom(c.Request.Context()).Has(domain.PermissionLayoutsManage)
	return usecase.LayoutActor{IsAdmin: manage, Groups: p.Groups}
}

// List returns a page of the layouts the caller sees (before, limit); with
// all=true every user's layouts (admin group only).
func (h *LayoutsHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	all, ok := parseBool(c, "all")
	if !ok {
		return
	}
	layouts, next, err := h.layouts.List(c.Request.Context(), h.actor(c), all, p)
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]LayoutResponse, 0, len(layouts))
	for _, l := range layouts {
		resp = append(resp, toLayoutResponse(l))
	}
	writeList(c, "layouts", resp, next)
}

// Get returns the layout with the id path parameter.
func (h *LayoutsHandler) Get(c *gin.Context) {
	l, err := h.layouts.Get(c.Request.Context(), h.actor(c), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toLayoutResponse(l))
}

// Create adds a layout.
func (h *LayoutsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	name := requiredField[string](d, "name")
	scope := field[string](d, "scope")
	groups := field[[]string](d, "groups")
	monitors := requiredField[json.RawMessage](d, "monitors")
	channels := field[json.RawMessage](d, "channels")
	if !d.finish(c, "owner") {
		return
	}
	l, err := h.layouts.Create(c.Request.Context(), h.actor(c), domain.Layout{
		Name: name.Value, Scope: domain.LayoutScope(scope.Value), Groups: groups.Value,
		Monitors: monitors.Value, Channels: channels.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/layouts/"+l.ID, toLayoutResponse(l))
}

// Replace (PUT) replaces the layout with the id path parameter. The scope is
// optional (kept if absent; changing it needs the admin group); the owner may
// be echoed but follows from the scope.
func (h *LayoutsHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the layout.
func (h *LayoutsHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *LayoutsHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}
	scope := decodeField[string](d, "scope", false)
	p := usecase.LayoutPatch{
		Groups:   decodeField[[]string](d, "groups", false),
		Name:     field[string](d, "name"),
		Scope:    usecase.Field[domain.LayoutScope]{Value: domain.LayoutScope(scope.Value), Set: scope.Set},
		Monitors: field[json.RawMessage](d, "monitors"),
		Channels: field[json.RawMessage](d, "channels"),
	}
	if !d.finish(c, "owner") {
		return
	}
	l, err := h.layouts.Update(c.Request.Context(), h.actor(c), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toLayoutResponse(l))
}

// Delete soft-deletes the layout with the id path parameter.
func (h *LayoutsHandler) Delete(c *gin.Context) {
	if err := h.layouts.Delete(c.Request.Context(), h.actor(c), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Preferences returns the caller's preferences.
func (h *LayoutsHandler) Preferences(c *gin.Context) {
	p, err := h.layouts.Preferences(c.Request.Context(), h.actor(c))
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toPreferencesResponse(p))
}

// ReplacePreferences (PUT) replaces the caller's preferences.
func (h *LayoutsHandler) ReplacePreferences(c *gin.Context) { h.updatePreferences(c, modePut) }

// PatchPreferences (PATCH) applies a JSON merge patch to the caller's
// preferences.
func (h *LayoutsHandler) PatchPreferences(c *gin.Context) { h.updatePreferences(c, modePatch) }

func (h *LayoutsHandler) updatePreferences(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}
	def := nullableID(field[*string](d, "default_layout_id"))
	if !d.finish(c) {
		return
	}
	// A patch without the field changes nothing.
	if !def.Set {
		h.Preferences(c)
		return
	}
	p, err := h.layouts.SetDefaultLayout(c.Request.Context(), h.actor(c), def.Value)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toPreferencesResponse(p))
}

func toLayoutResponse(l domain.Layout) LayoutResponse {
	var owner *string
	if l.Owner != "" {
		owner = &l.Owner
	}
	return LayoutResponse{
		ID: l.ID, Name: l.Name, Scope: string(l.Scope), Owner: owner, Groups: groupsOf(l),
		Monitors: l.Monitors, Channels: l.Channels, MetaResponse: toMetaResponse(l.Meta),
	}
}

func toPreferencesResponse(p domain.Preferences) PreferencesResponse {
	return PreferencesResponse{DefaultLayoutID: optionalID(p.DefaultLayoutID)}
}

// groupsOf renders the groups of l, [] rather than null.
func groupsOf(l domain.Layout) []string {
	if l.Groups == nil {
		return []string{}
	}
	return l.Groups
}
