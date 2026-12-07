package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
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
	// The destination fields have the meaning of the address ones.
	DestinationStreet      string           `json:"destination_street"`
	DestinationHouseNumber string           `json:"destination_house_number"`
	DestinationCity        string           `json:"destination_city"`
	DestinationDistrict    string           `json:"destination_district"`
	DestinationObjectName  string           `json:"destination_object_name"`
	DestinationCoordinates *CoordinatesJSON `json:"destination_coordinates"`
	Callee                 string           `json:"callee"`
	CalleePhone            string           `json:"callee_phone"`
	// Scope is the mission scope; null is the implicit Global scope.
	Scope *string `json:"scope"`
	// DetailsHidden is set on missions closed long ago whose address and
	// callee the caller may not see (domain.Mission.WithoutDetails).
	DetailsHidden bool `json:"details_hidden,omitempty"`
	MetaResponse
}

// MissionsHandler serves the /api/v1/missions routes.
type MissionsHandler struct {
	missions MissionService
}

// NewMissionsHandler creates a MissionsHandler.
func NewMissionsHandler(missions MissionService) *MissionsHandler {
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

// MissionSearchResponse is one page of a mission search.
type MissionSearchResponse struct {
	Missions []MissionResponse `json:"missions"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

// Search returns a page (page, page_size) of the missions of any status and
// age matching the query parameters, ordered by sort and order; see
// domain.MissionSearch.
func (h *MissionsHandler) Search(c *gin.Context) {
	page, ok := parsePositiveInt(c, "page")
	if !ok {
		return
	}

	size, ok := parsePositiveInt(c, "page_size")
	if !ok {
		return
	}

	from, ok := parseTime(c, "created_from")
	if !ok {
		return
	}

	to, ok := parseTime(c, "created_to")
	if !ok {
		return
	}

	q := func(name string) string { return strings.TrimSpace(c.Query(name)) }
	s := domain.MissionSearch{
		Text: q("q"), OccurredEvent: q("event"), Status: domain.MissionStatus(q("status")),
		TypeGroupID: q("type_group"), TypeID: q("type"),
		Street: q("street"), City: q("city"), District: q("district"), ObjectName: q("object"),
		Callee: q("callee"), Tag: q("tag"), Unit: q("unit"), Scope: q("scope"), CreatedFrom: from, CreatedTo: to,
		Sort: domain.MissionSort(q("sort")), Order: domain.SortOrder(q("order")), Page: page, PageSize: size,
	}

	res, err := h.missions.Search(c.Request.Context(), s)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := MissionSearchResponse{
		Missions: make([]MissionResponse, 0, len(res.Missions)),
		Total:    res.Total, Page: res.Page, PageSize: res.PageSize,
	}
	for _, m := range res.Missions {
		resp.Missions = append(resp.Missions, toMissionResponse(m))
	}

	c.JSON(http.StatusOK, resp)
}

// Get returns the mission with the id path parameter.
func (h *MissionsHandler) Get(c *gin.Context) {
	m, err := h.missions.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMissionResponse(m))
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
	m.ScopeID = p.ScopeID.Value
	m.Address = domain.Address{
		Street: p.AddressStreet.Value, HouseNumber: p.AddressHouseNumber.Value, City: p.AddressCity.Value,
		District: p.AddressDistrict.Value, ObjectName: p.AddressObjectName.Value, Coordinates: p.AddressCoordinates.Value,
	}
	m.Destination = p.Destination.Values()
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

	writeEntity(c, http.StatusOK, toMissionResponse(m))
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
	p.ScopeID = nullableID(field[*string](d, "scope"))
	p.AddressStreet = field[string](d, "address_street")
	p.AddressHouseNumber = field[string](d, "address_house_number")
	p.AddressCity = field[string](d, "address_city")
	p.AddressDistrict = field[string](d, "address_district")
	p.AddressObjectName = field[string](d, "address_object_name")
	p.AddressCoordinates = coordinatesField(d, "address_coordinates")
	p.Destination = addressFields(d, "destination_")
	p.Callee = field[string](d, "callee")
	p.CalleePhone = field[string](d, "callee_phone")

	return p
}

// addressFields decodes the fields of an address whose keys start with
// prefix ("destination_street", …).
func addressFields(d *bodyDecoder, prefix string) usecase.AddressPatch {
	return usecase.AddressPatch{
		Street:      field[string](d, prefix+"street"),
		HouseNumber: field[string](d, prefix+"house_number"),
		City:        field[string](d, prefix+"city"),
		District:    field[string](d, prefix+"district"),
		ObjectName:  field[string](d, prefix+"object_name"),
		Coordinates: coordinatesField(d, prefix+"coordinates"),
	}
}

// coordinatesField decodes the nullable coordinates field key.
func coordinatesField(d *bodyDecoder, key string) usecase.Field[*domain.Coordinates] {
	coords := field[*CoordinatesJSON](d, key)
	if !coords.Set {
		return usecase.Field[*domain.Coordinates]{}
	}

	var c *domain.Coordinates
	if coords.Value != nil {
		c = &domain.Coordinates{Lat: coords.Value.Lat, Lon: coords.Value.Lon}
	}

	return usecase.Set(c)
}

func toCoordinatesJSON(c *domain.Coordinates) *CoordinatesJSON {
	if c == nil {
		return nil
	}

	return &CoordinatesJSON{Lat: c.Lat, Lon: c.Lon}
}

func toMissionResponse(m domain.Mission) MissionResponse {
	tags := m.Tags
	tags = slicesx.NonNil(tags)

	return MissionResponse{
		ID: m.ID, OccurredEvent: m.OccurredEvent, Status: string(m.Status), Tags: tags,
		MissionType: optionalID(m.TypeID), MissionTypeGroup: optionalID(m.TypeGroupID),
		AddressStreet: m.Address.Street, AddressHouseNumber: m.Address.HouseNumber,
		AddressCity: m.Address.City, AddressDistrict: m.Address.District,
		AddressObjectName: m.Address.ObjectName, AddressCoordinates: toCoordinatesJSON(m.Address.Coordinates),
		DestinationStreet: m.Destination.Street, DestinationHouseNumber: m.Destination.HouseNumber,
		DestinationCity: m.Destination.City, DestinationDistrict: m.Destination.District,
		DestinationObjectName:  m.Destination.ObjectName,
		DestinationCoordinates: toCoordinatesJSON(m.Destination.Coordinates),
		Callee:                 m.Callee, CalleePhone: m.CalleePhone, Scope: optionalID(m.ScopeID), DetailsHidden: m.DetailsHidden,
		MetaResponse: toMetaResponse(m.Meta),
	}
}
