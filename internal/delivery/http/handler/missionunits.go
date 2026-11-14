package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MissionUnitResponse is the JSON representation of a unit's assignment to
// a mission.
type MissionUnitResponse struct {
	ID           string  `json:"id"`
	Mission      string  `json:"mission"`
	UnitID       string  `json:"unit_id"`
	UnitName     string  `json:"unit_name"`
	UnitCallSign string  `json:"unit_call_sign"`
	UnitFunction string  `json:"unit_function"`
	ReleasedAt   *string `json:"released_at"`
	ReleasedBy   string  `json:"released_by"`
	MetaResponse
}

// MissionUnitsHandler serves the /api/v1/mission-units routes.
type MissionUnitsHandler struct {
	units *usecase.MissionUnitService
}

// NewMissionUnitsHandler creates a MissionUnitsHandler.
func NewMissionUnitsHandler(units *usecase.MissionUnitService) *MissionUnitsHandler {
	return &MissionUnitsHandler{units: units}
}

// List returns a page of a mission's assignments, or of every current one
// (mission or active, before, limit).
func (h *MissionUnitsHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	active, ok := parseBool(c, "active")
	if !ok {
		return
	}
	list, next, err := h.units.List(c.Request.Context(), domain.MissionUnitFilter{
		MissionID: c.Query("mission"), Active: active, Page: p,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]MissionUnitResponse, 0, len(list))
	for _, u := range list {
		resp = append(resp, toMissionUnitResponse(u))
	}
	writeList(c, "mission_units", resp, next)
}

// Get returns the assignment with the id path parameter.
func (h *MissionUnitsHandler) Get(c *gin.Context) {
	u, err := h.units.Get(c.Request.Context(), c.Param("id"))
	h.write(c, u, err)
}

// Create assigns a unit to a mission.
func (h *MissionUnitsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	mission := requiredField[string](d, "mission")
	unit := requiredField[string](d, "unit_id")
	if !d.finish(c) {
		return
	}
	u, err := h.units.Assign(c.Request.Context(), mission.Value, unit.Value)
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/mission-units/"+u.ID, toMissionUnitResponse(u))
}

// Release (POST .../release) releases the unit from the mission.
func (h *MissionUnitsHandler) Release(c *gin.Context) {
	u, err := h.units.Release(c.Request.Context(), c.Param("id"))
	h.write(c, u, err)
}

func (h *MissionUnitsHandler) write(c *gin.Context, u domain.MissionUnit, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toMissionUnitResponse(u))
}

func toMissionUnitResponse(u domain.MissionUnit) MissionUnitResponse {
	return MissionUnitResponse{
		ID: u.ID, Mission: u.MissionID, UnitID: u.UnitID, UnitName: u.UnitName, UnitCallSign: u.UnitCallSign,
		UnitFunction: u.UnitFunction,
		ReleasedAt:   optionalTime(u.ReleasedAt), ReleasedBy: u.ReleasedBy, MetaResponse: toMetaResponse(u.Meta),
	}
}
