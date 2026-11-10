package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// CoordinatesJSON is a WGS 84 position.
type CoordinatesJSON struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// MissionResponse is the JSON representation of a mission.
type MissionResponse struct {
	ID                 string           `json:"id"`
	OccurredEvent      string           `json:"occurred_event"`
	Status             string           `json:"status"`
	Tags               []string         `json:"tags"`
	MissionType        *string          `json:"mission_type"`
	MissionTypeGroup   *string          `json:"mission_type_group"`
	AddressStreet      string           `json:"address_street"`
	AddressHouseNumber string           `json:"address_house_number"`
	AddressCity        string           `json:"address_city"`
	AddressDistrict    string           `json:"address_district"`
	AddressObjectName  string           `json:"address_object_name"`
	AddressCoordinates *CoordinatesJSON `json:"address_coordinates"`
	Callee             string           `json:"callee"`
	CalleePhone        string           `json:"callee_phone"`
	MetaResponse
}

// MissionsHandler serves the /api/v1/missions routes.
type MissionsHandler struct {
	missions *usecase.MissionService
}

// NewMissionsHandler creates a MissionsHandler.
func NewMissionsHandler(missions *usecase.MissionService) *MissionsHandler {
	return &MissionsHandler{missions: missions}
}

// List returns a page of missions (before, limit), filtered by status and
// (repeatable) tag. Missions closed longer than domain.ClosedMissionRetention
// ago are omitted unless historic is set.
func (h *MissionsHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	includeClosed, ok := parseBool(c, "historic")
	if !ok {
		return
	}
	f := domain.MissionFilter{
		Status: domain.MissionStatus(c.Query("status")), Tags: c.QueryArray("tag"),
		IncludeClosed: includeClosed, Page: p,
	}
	missions, next, err := h.missions.List(c.Request.Context(), f)
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]MissionResponse, 0, len(missions))
	for _, m := range missions {
		resp = append(resp, toMissionResponse(m))
	}
	writeList(c, "missions", resp, next)
}

// Get returns the mission with the id path parameter.
func (h *MissionsHandler) Get(c *gin.Context) {
	m, err := h.missions.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, toMissionResponse(m))
}

// Create adds a draft mission.
func (h *MissionsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	event := requiredField[string](d, "occurred_event")
	p := decodeMissionFields(d)
	if !d.finish(c, "mission_type_group") {
		return
	}
	var m domain.Mission
	m.OccurredEvent = event.Value
	m.Tags = p.Tags.Value
	m.TypeID = p.TypeID.Value
	m.Address = domain.Address{
		Street: p.AddressStreet.Value, HouseNumber: p.AddressHouseNumber.Value, City: p.AddressCity.Value,
		District: p.AddressDistrict.Value, ObjectName: p.AddressObjectName.Value, Coordinates: p.AddressCoordinates.Value,
	}
	m.Callee, m.CalleePhone = p.Callee.Value, p.CalleePhone.Value
	m, err := h.missions.Create(c.Request.Context(), m)
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/missions/"+m.ID, toMissionResponse(m))
}

// Replace (PUT) replaces all writable fields of the mission, tags included.
func (h *MissionsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}
	p := decodeMissionFields(d)
	p.OccurredEvent = field[string](d, "occurred_event")
	p.Status = field[domain.MissionStatus](d, "status")
	if !d.finish(c, "mission_type_group") {
		return
	}
	h.update(c, p)
}

// Patch (PATCH) applies a JSON merge patch to the mission. Tags are changed
// with tags_add and tags_remove (add wins), not by replacing tags.
func (h *MissionsHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}
	if _, ok := d.fields["tags"]; ok {
		d.fail("tags cannot be patched, use tags_add and tags_remove")
	}
	p := decodeMissionFields(d)
	p.OccurredEvent = field[string](d, "occurred_event")
	p.Status = field[domain.MissionStatus](d, "status")
	p.TagsAdd = field[[]string](d, "tags_add").Value
	p.TagsRemove = field[[]string](d, "tags_remove").Value
	if !d.finish(c, "mission_type_group") {
		return
	}
	h.update(c, p)
}

func (h *MissionsHandler) update(c *gin.Context, p usecase.MissionPatch) {
	m, err := h.missions.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, toMissionResponse(m))
}

// Delete soft-deletes the (draft) mission with the id path parameter.
func (h *MissionsHandler) Delete(c *gin.Context) {
	if err := h.missions.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// decodeMissionFields decodes the fields shared by create, PUT and PATCH.
func decodeMissionFields(d *bodyDecoder) usecase.MissionPatch {
	var p usecase.MissionPatch
	if d.mode != modePatch {
		p.Tags = field[[]string](d, "tags")
	}
	p.TypeID = nullableID(field[*string](d, "mission_type"))
	p.AddressStreet = field[string](d, "address_street")
	p.AddressHouseNumber = field[string](d, "address_house_number")
	p.AddressCity = field[string](d, "address_city")
	p.AddressDistrict = field[string](d, "address_district")
	p.AddressObjectName = field[string](d, "address_object_name")
	if coords := field[*CoordinatesJSON](d, "address_coordinates"); coords.Set {
		var c *domain.Coordinates
		if coords.Value != nil {
			c = &domain.Coordinates{Lat: coords.Value.Lat, Lon: coords.Value.Lon}
		}
		p.AddressCoordinates = usecase.Set(c)
	}
	p.Callee = field[string](d, "callee")
	p.CalleePhone = field[string](d, "callee_phone")
	return p
}

func toMissionResponse(m domain.Mission) MissionResponse {
	var coords *CoordinatesJSON
	if c := m.Address.Coordinates; c != nil {
		coords = &CoordinatesJSON{Lat: c.Lat, Lon: c.Lon}
	}
	tags := m.Tags
	if tags == nil {
		tags = []string{}
	}
	return MissionResponse{
		ID: m.ID, OccurredEvent: m.OccurredEvent, Status: string(m.Status), Tags: tags,
		MissionType: optionalID(m.TypeID), MissionTypeGroup: optionalID(m.TypeGroupID),
		AddressStreet: m.Address.Street, AddressHouseNumber: m.Address.HouseNumber,
		AddressCity: m.Address.City, AddressDistrict: m.Address.District,
		AddressObjectName: m.Address.ObjectName, AddressCoordinates: coords,
		Callee: m.Callee, CalleePhone: m.CalleePhone, MetaResponse: toMetaResponse(m.Meta),
	}
}
