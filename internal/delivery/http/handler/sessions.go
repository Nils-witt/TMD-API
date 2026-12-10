package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// currentSession is the session ID meaning the request's own session.
const currentSession = "current"

// SessionResponse is the JSON representation of a session.
type SessionResponse struct {
	ID       string              `json:"id"`
	Username string              `json:"username"`
	Function AttributionResponse `json:"function"`
	// Scope.ID is empty for the Global scope.
	Scope AttributionResponse `json:"scope"`
	// UHS is the UHS of an UHS function's session (its name is the
	// function's), null for other sessions.
	UHS       *AttributionResponse `json:"uhs"`
	UserAgent string               `json:"user_agent"`
	CreatedAt string               `json:"created_at"`
	LastSeen  string               `json:"last_seen"`
}

func toSessionResponse(s domain.Session) SessionResponse {
	scope := s.ScopeName
	if s.ScopeID == "" {
		scope = domain.GlobalScopeName
	}

	var uhs *AttributionResponse
	if s.UHSID != "" {
		uhs = &AttributionResponse{ID: s.UHSID, Name: s.FunctionName}
	}

	return SessionResponse{
		ID: s.ID, Username: s.Username, UHS: uhs,
		Function:  AttributionResponse{ID: s.FunctionID, Name: s.FunctionName},
		Scope:     AttributionResponse{ID: s.ScopeID, Name: scope},
		UserAgent: s.UserAgent, CreatedAt: formatTime(s.CreatedAt), LastSeen: formatTime(s.LastSeen),
	}
}

// UserFunctionResponse is the JSON representation of a user function.
type UserFunctionResponse struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	Groups      []string `json:"groups"`
	// Views are of "desktop" and "responsive"; ResponsivePages of
	// "missions", "archive", "map", "reports" and "messages".
	Views           []string `json:"views"`
	ResponsivePages []string `json:"responsive_pages"`
	// UHS is the UHS of an UHS function, null for others. Its sessions work
	// in the UHS's scope and see only the patients in it.
	UHS *FunctionUHSResponse `json:"uhs"`
	// CanReceiveMessages lets messages be addressed to the function;
	// AlwaysCC adds it as CC to every message.
	CanReceiveMessages bool `json:"can_receive_messages"`
	AlwaysCC           bool `json:"always_cc"`
	MetaResponse
}

// FunctionUHSResponse is the UHS of an UHS function.
type FunctionUHSResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Scope is the UHS's scope ID, null for Global.
	Scope *string `json:"scope"`
}

func toUserFunctionResponse(f domain.UserFunction) UserFunctionResponse {
	perms, groups := f.Permissions, f.GroupIDs
	perms = slicesx.NonNil(perms)
	groups = slicesx.NonNil(groups)
	views, pages := f.Views, f.ResponsivePages
	views = slicesx.NonNil(views)
	pages = slicesx.NonNil(pages)

	var uhs *FunctionUHSResponse
	if f.UHSID != "" {
		uhs = &FunctionUHSResponse{ID: f.UHSID, Name: f.UHSName, Scope: optionalID(f.UHSScopeID)}
	}

	return UserFunctionResponse{
		ID: f.ID, Name: f.Name, Description: f.Description, Permissions: perms, Groups: groups,
		Views: views, ResponsivePages: pages, UHS: uhs,
		CanReceiveMessages: f.CanReceiveMessages, AlwaysCC: f.AlwaysCC,
		MetaResponse: toMetaResponse(f.Meta),
	}
}

// ScopeChoiceResponse is a mission scope a session can work in.
type ScopeChoiceResponse struct {
	// ID is empty for the Global scope.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Type is production for the Global scope, which has none of its own.
	Type string `json:"type"`
}

// SessionChoicesResponse is returned by GET /api/v1/me/functions.
type SessionChoicesResponse struct {
	Functions []UserFunctionResponse `json:"functions"`
	Scopes    []ScopeChoiceResponse  `json:"scopes"`
}

// SessionStartedResponse is a session with the identity working in it.
type SessionStartedResponse struct {
	Session SessionResponse `json:"session"`
	WhoAmI  WhoAmIResponse  `json:"whoami"`
}

// SessionsHandler serves the session routes.
type SessionsHandler struct {
	identity IdentityService
	scopes   CatalogService
}

// NewSessionsHandler creates a SessionsHandler. scopes lists the mission
// scopes a session can be started in.
func NewSessionsHandler(identity IdentityService, scopes CatalogService) *SessionsHandler {
	return &SessionsHandler{identity: identity, scopes: scopes}
}

// Choices returns the user functions and scopes the caller may start a
// session with. No function means the caller cannot sign in.
func (h *SessionsHandler) Choices(c *gin.Context) {
	p, _ := middleware.PrincipalFrom(c)

	fns, err := h.identity.Functions(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := SessionChoicesResponse{
		Functions: make([]UserFunctionResponse, 0, len(fns)),
		Scopes:    []ScopeChoiceResponse{{ID: "", Name: domain.GlobalScopeName, Type: string(domain.ScopeTypeProduction)}},
	}
	for _, f := range fns {
		resp.Functions = append(resp.Functions, toUserFunctionResponse(f))
	}

	if h.scopes != nil {
		var before string
		for {
			list, next, err := h.scopes.List(c.Request.Context(), domain.Page{Limit: usecase.MaxPageLimit, Before: before})
			if err != nil {
				writeError(c, err)
				return
			}

			for _, e := range list {
				resp.Scopes = append(resp.Scopes, ScopeChoiceResponse{ID: e.ID, Name: e.Name, Type: string(scopeTypeOf(e))})
			}

			if next == "" {
				break
			}

			before = next
		}
	}

	c.JSON(http.StatusOK, resp)
}

// readChoice reads {"function": ..., "scope": ...} (scope null or omitted
// for Global).
func readChoice(c *gin.Context) (usecase.SessionChoice, bool) {
	d := readBody(c, modeCreate)
	if d == nil {
		return usecase.SessionChoice{}, false
	}

	fn := requiredField[string](d, "function")

	scope := field[*string](d, "scope")
	if !d.finish(c) {
		return usecase.SessionChoice{}, false
	}

	choice := usecase.SessionChoice{FunctionID: fn.Value}
	if scope.Value != nil {
		choice.ScopeID = *scope.Value
	}

	return choice, true
}

// Start starts a session of the caller.
func (h *SessionsHandler) Start(c *gin.Context) {
	choice, ok := readChoice(c)
	if !ok {
		return
	}

	p, _ := middleware.PrincipalFrom(c)

	s, a, err := h.identity.StartSession(c.Request.Context(), p, choice, c.Request.UserAgent())
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/sessions/"+s.ID,
		SessionStartedResponse{Session: toSessionResponse(s), WhoAmI: whoAmI(h.identity, p, a)})
}

// Switch ends the request's session and starts one with another function or
// scope.
func (h *SessionsHandler) Switch(c *gin.Context) {
	current := c.GetHeader(middleware.SessionHeader)
	if current == "" {
		problem.WriteTyped(c, http.StatusForbidden, problem.TypeSessionRequired, "no session to switch", "")
		return
	}

	choice, ok := readChoice(c)
	if !ok {
		return
	}

	p, _ := middleware.PrincipalFrom(c)

	s, a, err := h.identity.SwitchSession(c.Request.Context(), p, current, choice, c.Request.UserAgent())
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, SessionStartedResponse{Session: toSessionResponse(s), WhoAmI: whoAmI(h.identity, p, a)})
}

// End ends a session: "current" (the request's own, Log Out) or any user's
// by ID (needs sessions.manage).
func (h *SessionsHandler) End(c *gin.Context) {
	id := c.Param("id")
	p, _ := middleware.PrincipalFrom(c)

	var err error

	if id == currentSession {
		id = c.GetHeader(middleware.SessionHeader)
		if id == "" {
			c.Status(http.StatusNoContent)
			return
		}

		err = h.identity.EndOwnSession(c.Request.Context(), p, id)
	} else {
		err = h.identity.EndSession(c.Request.Context(), id)
	}

	if err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// ListOwn returns the caller's active sessions.
func (h *SessionsHandler) ListOwn(c *gin.Context) {
	p, _ := middleware.PrincipalFrom(c)
	list, err := h.identity.OwnSessions(c.Request.Context(), p)
	h.writeSessions(c, list, err)
}

// List returns every user's active sessions (needs sessions.view).
func (h *SessionsHandler) List(c *gin.Context) {
	list, err := h.identity.Sessions(c.Request.Context())
	h.writeSessions(c, list, err)
}

// ScopePeerResponse is another session in the caller's scope, without what
// only its own user needs (the session ID, the browser).
type ScopePeerResponse struct {
	Username string               `json:"username"`
	Function AttributionResponse  `json:"function"`
	UHS      *AttributionResponse `json:"uhs"`
	// Own marks the caller's own session.
	Own       bool   `json:"own"`
	CreatedAt string `json:"created_at"`
	LastSeen  string `json:"last_seen"`
}

// ScopeSessions returns the active sessions in the scope of the caller's
// session.
func (h *SessionsHandler) ScopeSessions(c *gin.Context) {
	list, err := h.identity.ScopeSessions(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	own, _ := domain.SessionFrom(c.Request.Context())

	out := make([]ScopePeerResponse, len(list))
	for i, s := range list {
		r := toSessionResponse(s)
		out[i] = ScopePeerResponse{
			Username: r.Username, Function: r.Function, UHS: r.UHS, Own: s.ID == own.ID,
			CreatedAt: r.CreatedAt, LastSeen: r.LastSeen,
		}
	}

	c.JSON(http.StatusOK, gin.H{"sessions": out})
}

func (h *SessionsHandler) writeSessions(c *gin.Context, list []domain.Session, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	out := make([]SessionResponse, len(list))
	for i, s := range list {
		out[i] = toSessionResponse(s)
	}

	c.JSON(http.StatusOK, gin.H{"sessions": out})
}

// UserFunctionsHandler serves the admin routes of the user functions.
type UserFunctionsHandler struct {
	functions UserFunctionService
}

// NewUserFunctionsHandler creates a UserFunctionsHandler.
func NewUserFunctionsHandler(functions UserFunctionService) *UserFunctionsHandler {
	return &UserFunctionsHandler{functions: functions}
}

// List returns every user function.
func (h *UserFunctionsHandler) List(c *gin.Context) {
	list, err := h.functions.List(c.Request.Context())
	if err != nil {
		writeUserFunctionError(c, err)
		return
	}

	out := make([]UserFunctionResponse, len(list))
	for i, f := range list {
		out[i] = toUserFunctionResponse(f)
	}

	c.JSON(http.StatusOK, gin.H{"functions": out})
}

// Get returns one user function.
func (h *UserFunctionsHandler) Get(c *gin.Context) {
	f, err := h.functions.Get(c.Request.Context(), c.Param("id"))
	h.write(c, f, err)
}

// Create adds a user function ({"name", "description"}).
func (h *UserFunctionsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	desc := field[string](d, "description")
	receive := field[bool](d, "can_receive_messages")

	alwaysCC := field[bool](d, "always_cc")
	if !d.finish(c, "permissions", "groups", "views", "responsive_pages") {
		return
	}

	f, err := h.functions.Create(c.Request.Context(), domain.UserFunction{
		Name: name.Value, Description: desc.Value, CanReceiveMessages: receive.Value, AlwaysCC: alwaysCC.Value,
	})
	if err != nil {
		writeUserFunctionError(c, err)
		return
	}

	writeCreated(c, "/api/v1/user-functions/"+f.ID, toUserFunctionResponse(f))
}

// Patch changes the name or description of a user function.
func (h *UserFunctionsHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	p := usecase.UserFunctionPatch{
		Name: field[string](d, "name"), Description: field[string](d, "description"),
		CanReceiveMessages: field[bool](d, "can_receive_messages"), AlwaysCC: field[bool](d, "always_cc"),
	}
	if !d.finish(c, "permissions", "groups") {
		return
	}

	f, err := h.functions.Update(c.Request.Context(), c.Param("id"), p)
	h.write(c, f, err)
}

// Delete deletes a user function and ends its sessions.
func (h *UserFunctionsHandler) Delete(c *gin.Context) {
	if err := h.functions.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeUserFunctionError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// ReplacePermissions sets the functional permissions of a user function
// ({"permissions": [...]}).
func (h *UserFunctionsHandler) ReplacePermissions(c *gin.Context) {
	perms, ok := readStringList(c, "permissions")
	if !ok {
		return
	}

	f, err := h.functions.SetPermissions(c.Request.Context(), c.Param("id"), perms)
	h.write(c, f, err)
}

// ReplaceGroups sets the groups that may choose a user function
// ({"groups": [...]}).
func (h *UserFunctionsHandler) ReplaceGroups(c *gin.Context) {
	groups, ok := readStringList(c, "groups")
	if !ok {
		return
	}

	f, err := h.functions.SetGroups(c.Request.Context(), c.Param("id"), groups)
	h.write(c, f, err)
}

// ReplaceViews sets the views and responsive pages of a user function
// ({"views": [...], "responsive_pages": [...]}).
func (h *UserFunctionsHandler) ReplaceViews(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	views := requiredField[[]string](d, "views")

	pages := requiredField[[]string](d, "responsive_pages")
	if !d.finish(c) {
		return
	}

	f, err := h.functions.SetViews(c.Request.Context(), c.Param("id"), views.Value, pages.Value)
	h.write(c, f, err)
}

func (h *UserFunctionsHandler) write(c *gin.Context, f domain.UserFunction, err error) {
	if err != nil {
		writeUserFunctionError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toUserFunctionResponse(f))
}

func writeUserFunctionError(c *gin.Context, err error) {
	if errors.Is(err, domain.ErrUserFunctionNotFound) {
		problem.Write(c, http.StatusNotFound, "user function not found")
		return
	}

	writeError(c, err)
}

// readStringList reads {key: [...]} with key required.
func readStringList(c *gin.Context, key string) ([]string, bool) {
	d := readBody(c, modePut)
	if d == nil {
		return nil, false
	}

	v := requiredField[[]string](d, key)
	if !d.finish(c) {
		return nil, false
	}

	return v.Value, true
}

// scopeTypeOf reads a scope's type; rows stored before scopes had one count
// as production, as on create.
func scopeTypeOf(e domain.CatalogEntry) domain.ScopeType {
	if e.Type.Valid() {
		return e.Type
	}

	return domain.ScopeTypeProduction
}
