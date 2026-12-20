package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// Units provides the units of the go-unit-mangement server and their latest
// FMS status changes.
type Units interface {
	Units() []domain.Unit
	StatusChanges(limit int) []domain.UnitStatusChange
	Connected() bool
	Acknowledge(ctx context.Context, id string, code int) error
	PositionsAt(ctx context.Context, at time.Time) ([]domain.UnitPositionAt, error)
}

const defaultUnitStatusChanges = 50

// UnitStatusResponse is a unit's FMS status.
type UnitStatusResponse struct {
	Code int    `json:"code"`
	At   string `json:"at"`
}

// UnitResponse is a unit of GET /api/v1/units.
type UnitResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	CallSign string `json:"call_sign"`
	Function string `json:"function"`
	// TacticalName is null when the unit has none.
	TacticalName *UnitTacticalNameResponse `json:"tactical_name"`
	// Symbol is the tactical symbol's @taktische-zeichen/core component IDs
	// by component, as the units server stores them; null when it has none.
	Symbol map[string]string   `json:"symbol"`
	Status *UnitStatusResponse `json:"status"`
	// Requests are the unit's latest FMS 0, 5 and 9 reports, by code. They
	// leave Status as it was and wait to be acknowledged.
	Requests []UnitStatusRequestResponse `json:"requests"`
	// Position is null when unknown.
	Position  *UnitPositionResponse `json:"position"`
	UpdatedAt string                `json:"updated_at"`
}

// UnitTacticalNameResponse is a call sign's parts; missing ones are empty.
type UnitTacticalNameResponse struct {
	Organisation        string `json:"organisation"`
	RegionalAssociation string `json:"regional_association"`
	LocalAssociation    string `json:"local_association"`
	Function            string `json:"function"`
	Number              string `json:"number"`
}

// UnitPositionResponse is a unit's last known position; accuracy (meters),
// course (degrees from true north) and at are null when unknown.
type UnitPositionResponse struct {
	Lat      float64  `json:"lat"`
	Lon      float64  `json:"lon"`
	Accuracy *float64 `json:"accuracy"`
	Course   *float64 `json:"course"`
	At       *string  `json:"at"`
}

// UnitStatusRequestResponse is a unit's latest report of a request code;
// acknowledged_at and acknowledged_by are null while it is pending.
type UnitStatusRequestResponse struct {
	Code           int     `json:"code"`
	At             string  `json:"at"`
	AcknowledgedAt *string `json:"acknowledged_at"`
	AcknowledgedBy *string `json:"acknowledged_by"`
}

// UnitsResponse is GET /api/v1/units: whether a units server is configured,
// whether the API is connected to it, and its units.
type UnitsResponse struct {
	Enabled   bool           `json:"enabled"`
	Connected bool           `json:"connected"`
	Units     []UnitResponse `json:"units"`
}

// UnitStatusChangeResponse is a change of GET /api/v1/units/status-changes.
// From and to are null for an unknown status; from is also null for the
// statuses units had when the API started. Request marks a report of a
// request code (to), after which the unit's status is still from.
type UnitStatusChangeResponse struct {
	UnitID     string `json:"unit_id"`
	Name       string `json:"name"`
	CallSign   string `json:"call_sign"`
	From       *int   `json:"from"`
	To         *int   `json:"to"`
	At         string `json:"at"`
	ReceivedAt string `json:"received_at"`
	Request    bool   `json:"request"`
}

// UnitStatusChangesResponse is GET /api/v1/units/status-changes, newest
// first.
type UnitStatusChangesResponse struct {
	Enabled   bool                       `json:"enabled"`
	Connected bool                       `json:"connected"`
	Changes   []UnitStatusChangeResponse `json:"changes"`
}

// UnitPositionAtResponse is where a unit was at the time asked for.
type UnitPositionAtResponse struct {
	UnitID string `json:"unit_id"`
	UnitPositionResponse
}

// UnitPositionsResponse is GET /api/v1/units/positions.
type UnitPositionsResponse struct {
	Enabled   bool                     `json:"enabled"`
	Connected bool                     `json:"connected"`
	Positions []UnitPositionAtResponse `json:"positions"`
}

// UnitsHandler serves the units the API follows. Without a units server (nil
// units) it answers empty, disabled lists.
type UnitsHandler struct {
	units Units
	// access tells which units a caller may see (its session's scope).
	access UnitAccess
}

// UnitAccess tells which units the caller of ctx may see holding a units
// permission (usecase.UnitScopeService.Visible).
type UnitAccess interface {
	Visible(ctx context.Context, perm string) (func(unitID string) bool, error)
}

// NewUnitsHandler creates a UnitsHandler; units may be nil.
func NewUnitsHandler(units Units, access UnitAccess) *UnitsHandler {
	return &UnitsHandler{units: units, access: access}
}

// visible returns which units the caller may see holding perm, or writes
// the error and returns nil.
func (h *UnitsHandler) visible(c *gin.Context, perm string) func(string) bool {
	if h.access == nil {
		problem.Write(c, http.StatusForbidden, "forbidden")
		return nil
	}

	v, err := h.access.Visible(c.Request.Context(), perm)
	if err != nil {
		writeError(c, err)
		return nil
	}

	return v
}

// List returns the units of the session's scope with their status, or with
// ?all=true (which needs units.manage) every unit.
func (h *UnitsHandler) List(c *gin.Context) {
	all, ok := parseBool(c, "all")
	if !ok {
		return
	}

	perm := domain.PermissionUnitsView
	if all {
		perm = domain.PermissionUnitsManage
	}

	visible := h.visible(c, perm)
	if visible == nil {
		return
	}

	if h.units == nil {
		c.JSON(http.StatusOK, UnitsResponse{Units: []UnitResponse{}})
		return
	}

	units := h.units.Units()

	out := UnitsResponse{Enabled: true, Connected: h.units.Connected(), Units: make([]UnitResponse, 0, len(units))}
	for _, u := range units {
		if visible(u.ID) {
			out.Units = append(out.Units, toUnitResponse(u))
		}
	}

	c.JSON(http.StatusOK, out)
}

// StatusChanges returns the latest status changes, newest first; ?limit=
// (1 to usecase.MaxUnitStatusChanges, default 50) bounds them.
func (h *UnitsHandler) StatusChanges(c *gin.Context) {
	limit := defaultUnitStatusChanges

	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > usecase.MaxUnitStatusChanges {
			problem.Write(c, http.StatusBadRequest,
				"limit must be an integer from 1 to "+strconv.Itoa(usecase.MaxUnitStatusChanges))

			return
		}

		limit = n
	}

	visible := h.visible(c, domain.PermissionUnitsView)
	if visible == nil {
		return
	}

	if h.units == nil {
		c.JSON(http.StatusOK, UnitStatusChangesResponse{Changes: []UnitStatusChangeResponse{}})
		return
	}
	// Filtered after the limit: changes of other scopes leave gaps.
	changes := h.units.StatusChanges(limit)

	out := UnitStatusChangesResponse{
		Enabled: true, Connected: h.units.Connected(), Changes: make([]UnitStatusChangeResponse, 0, len(changes)),
	}
	for _, ch := range changes {
		if !visible(ch.UnitID) {
			continue
		}

		out.Changes = append(out.Changes, UnitStatusChangeResponse{
			UnitID: ch.UnitID, Name: ch.Name, CallSign: ch.CallSign, From: ch.From, To: ch.To,
			At: formatTime(ch.At), ReceivedAt: formatTime(ch.ReceivedAt), Request: ch.Request,
		})
	}

	c.JSON(http.StatusOK, out)
}

// Positions returns where the units of the session's scope were at ?at=
// (RFC 3339): each one's newest position measured at or before it. Units
// without one by then are left out.
func (h *UnitsHandler) Positions(c *gin.Context) {
	at, err := time.Parse(time.RFC3339, c.Query("at"))
	if err != nil {
		problem.Write(c, http.StatusBadRequest, "at must be an RFC 3339 timestamp")
		return
	}

	visible := h.visible(c, domain.PermissionUnitsView)
	if visible == nil {
		return
	}

	if h.units == nil {
		c.JSON(http.StatusOK, UnitPositionsResponse{Positions: []UnitPositionAtResponse{}})
		return
	}

	positions, err := h.units.PositionsAt(c.Request.Context(), at)
	switch {
	case errors.Is(err, usecase.ErrUnitsUnavailable):
		problem.Write(c, http.StatusServiceUnavailable, err.Error())
		return
	case err != nil:
		slog.WarnContext(c.Request.Context(), "listing past unit positions failed", "at", at, "error", err)
		problem.Write(c, http.StatusBadGateway, "the units server could not list the positions")

		return
	}

	out := UnitPositionsResponse{Enabled: true, Connected: true, Positions: make([]UnitPositionAtResponse, 0, len(positions))}
	for _, p := range positions {
		if visible(p.UnitID) {
			out.Positions = append(out.Positions, UnitPositionAtResponse{UnitID: p.UnitID, UnitPositionResponse: toUnitPositionResponse(p.UnitPosition)})
		}
	}

	c.JSON(http.StatusOK, out)
}

// Acknowledge acknowledges the unit's pending request of the code in the
// path (0, 5 or 9) at the units server. The change arrives through its
// event stream, so the answer is 204.
func (h *UnitsHandler) Acknowledge(c *gin.Context) {
	visible := h.visible(c, domain.PermissionUnitsEdit)
	if visible == nil {
		return
	}

	if !visible(c.Param("id")) {
		problem.Write(c, http.StatusNotFound, "the unit has no such status request")
		return
	}

	if h.units == nil {
		problem.Write(c, http.StatusServiceUnavailable, "no units server is configured")
		return
	}

	code, err := strconv.Atoi(c.Param("code"))
	if err != nil {
		problem.Write(c, http.StatusNotFound, "no such status request")
		return
	}

	err = h.units.Acknowledge(c.Request.Context(), c.Param("id"), code)
	switch {
	case err == nil:
		c.Status(http.StatusNoContent)
	case errors.Is(err, domain.ErrNotFound):
		problem.Write(c, http.StatusNotFound, "the unit has no such status request")
	case errors.Is(err, usecase.ErrUnitsUnavailable):
		problem.Write(c, http.StatusServiceUnavailable, err.Error())
	default:
		slog.WarnContext(c.Request.Context(), "acknowledging a unit status request failed", "unit", c.Param("id"), "error", err)
		problem.Write(c, http.StatusBadGateway, "the units server could not acknowledge it")
	}
}

func toUnitResponse(u domain.Unit) UnitResponse {
	r := UnitResponse{ID: u.ID, Name: u.Name, CallSign: u.CallSign, Function: u.Function, Symbol: u.Symbol, UpdatedAt: formatTime(u.UpdatedAt)}
	if n := u.TacticalName; n != nil {
		r.TacticalName = &UnitTacticalNameResponse{
			Organisation: n.Organisation, RegionalAssociation: n.RegionalAssociation,
			LocalAssociation: n.LocalAssociation, Function: n.Function, Number: n.Number,
		}
	}

	if u.Status != nil {
		r.Status = &UnitStatusResponse{Code: u.Status.Code, At: formatTime(u.Status.At)}
	}

	r.Requests = make([]UnitStatusRequestResponse, len(u.Requests))
	for j, req := range u.Requests {
		rr := UnitStatusRequestResponse{Code: req.Code, At: formatTime(req.At)}
		if req.AcknowledgedAt != nil {
			at, by := formatTime(*req.AcknowledgedAt), req.AcknowledgedBy
			rr.AcknowledgedAt, rr.AcknowledgedBy = &at, &by
		}

		r.Requests[j] = rr
	}

	if p := u.Position; p != nil {
		pr := toUnitPositionResponse(*p)
		r.Position = &pr
	}

	return r
}

func toUnitPositionResponse(p domain.UnitPosition) UnitPositionResponse {
	r := UnitPositionResponse{Lat: p.Lat, Lon: p.Lon, Accuracy: p.Accuracy, Course: p.Course}
	if p.At != nil {
		at := formatTime(*p.At)
		r.At = &at
	}

	return r
}
