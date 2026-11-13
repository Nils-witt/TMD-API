package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Units provides the units of the go-unit-mangement server and their latest
// FMS status changes.
type Units interface {
	Units() []domain.Unit
	StatusChanges(limit int) []domain.UnitStatusChange
	Connected() bool
}

const defaultUnitStatusChanges = 50

// UnitStatusResponse is a unit's FMS status.
type UnitStatusResponse struct {
	Code int    `json:"code"`
	At   string `json:"at"`
}

// UnitResponse is a unit of GET /api/v1/units.
type UnitResponse struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	CallSign  string              `json:"call_sign"`
	Function  string              `json:"function"`
	Status    *UnitStatusResponse `json:"status"`
	UpdatedAt string              `json:"updated_at"`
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
// statuses units had when the API started.
type UnitStatusChangeResponse struct {
	UnitID     string `json:"unit_id"`
	Name       string `json:"name"`
	CallSign   string `json:"call_sign"`
	From       *int   `json:"from"`
	To         *int   `json:"to"`
	At         string `json:"at"`
	ReceivedAt string `json:"received_at"`
}

// UnitStatusChangesResponse is GET /api/v1/units/status-changes, newest
// first.
type UnitStatusChangesResponse struct {
	Enabled   bool                       `json:"enabled"`
	Connected bool                       `json:"connected"`
	Changes   []UnitStatusChangeResponse `json:"changes"`
}

// UnitsHandler serves the units the API follows. Without a units server (nil
// units) it answers empty, disabled lists.
type UnitsHandler struct {
	units Units
}

// NewUnitsHandler creates a UnitsHandler; units may be nil.
func NewUnitsHandler(units Units) *UnitsHandler {
	return &UnitsHandler{units: units}
}

// List returns every unit with its status.
func (h *UnitsHandler) List(c *gin.Context) {
	if h.units == nil {
		c.JSON(http.StatusOK, UnitsResponse{Units: []UnitResponse{}})
		return
	}
	units := h.units.Units()
	out := UnitsResponse{Enabled: true, Connected: h.units.Connected(), Units: make([]UnitResponse, len(units))}
	for i, u := range units {
		r := UnitResponse{ID: u.ID, Name: u.Name, CallSign: u.CallSign, Function: u.Function, UpdatedAt: formatTime(u.UpdatedAt)}
		if u.Status != nil {
			r.Status = &UnitStatusResponse{Code: u.Status.Code, At: formatTime(u.Status.At)}
		}
		out.Units[i] = r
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
	if h.units == nil {
		c.JSON(http.StatusOK, UnitStatusChangesResponse{Changes: []UnitStatusChangeResponse{}})
		return
	}
	changes := h.units.StatusChanges(limit)
	out := UnitStatusChangesResponse{
		Enabled: true, Connected: h.units.Connected(), Changes: make([]UnitStatusChangeResponse, len(changes)),
	}
	for i, ch := range changes {
		out.Changes[i] = UnitStatusChangeResponse{
			UnitID: ch.UnitID, Name: ch.Name, CallSign: ch.CallSign, From: ch.From, To: ch.To,
			At: formatTime(ch.At), ReceivedAt: formatTime(ch.ReceivedAt),
		}
	}
	c.JSON(http.StatusOK, out)
}
