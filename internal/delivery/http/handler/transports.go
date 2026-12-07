package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// TransportRequestResponse is the JSON representation of a transport
// request. Its ETag is the request's; changing the destination needs the
// mission's (mission.updated_at).
type TransportRequestResponse struct {
	ID      string                   `json:"id"`
	Patient string                   `json:"patient"`
	UHS     string                   `json:"uhs"`
	UHSName string                   `json:"uhs_name"`
	Mission TransportMissionResponse `json:"mission"`
	MetaResponse
}

// TransportMissionResponse is the part of a transport request's mission its
// UHS sees: what, where from and where to, with the mission's fields' names.
type TransportMissionResponse struct {
	ID                 string           `json:"id"`
	OccurredEvent      string           `json:"occurred_event"`
	Status             string           `json:"status"`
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
	MetaResponse
}

// TransportsHandler serves the transport request routes.
type TransportsHandler struct {
	transports TransportService
}

// NewTransportsHandler creates a TransportsHandler.
func NewTransportsHandler(transports TransportService) *TransportsHandler {
	return &TransportsHandler{transports: transports}
}

// Request (POST /patients/:id/transport) requests the patient's transport
// with a mission of the body's mission_type.
func (h *TransportsHandler) Request(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	typeID := requiredField[string](d, "mission_type")
	if !d.finish(c) {
		return
	}

	r, err := h.transports.Request(c.Request.Context(), c.Param("id"), typeID.Value)
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/patients/"+r.PatientID+"/transport", toTransportResponse(r))
}

// Latest (GET /patients/:id/transport) returns the patient's newest
// transport request.
func (h *TransportsHandler) Latest(c *gin.Context) {
	r, err := h.transports.Latest(c.Request.Context(), c.Param("id"))
	h.write(c, r, err)
}

// PatchDestination (PATCH /missions/:id/destination) applies a JSON merge
// patch to the destination_* fields of a transport request's mission;
// If-Match names the mission's version.
func (h *TransportsHandler) PatchDestination(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	p := addressFields(d, "destination_")
	if !d.finish(c) {
		return
	}

	r, err := h.transports.UpdateDestination(c.Request.Context(), c.Param("id"), p)
	h.write(c, r, err)
}

func (h *TransportsHandler) write(c *gin.Context, r domain.TransportRequest, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toTransportResponse(r))
}

func toTransportResponse(r domain.TransportRequest) TransportRequestResponse {
	m := r.Mission

	return TransportRequestResponse{
		ID: r.ID, Patient: r.PatientID, UHS: r.UHSID, UHSName: r.UHSName, MetaResponse: toMetaResponse(r.Meta),
		Mission: TransportMissionResponse{
			ID: m.ID, OccurredEvent: m.OccurredEvent, Status: string(m.Status),
			MissionType: optionalID(m.TypeID), MissionTypeGroup: optionalID(m.TypeGroupID),
			AddressStreet: m.Address.Street, AddressHouseNumber: m.Address.HouseNumber,
			AddressCity: m.Address.City, AddressDistrict: m.Address.District,
			AddressObjectName: m.Address.ObjectName, AddressCoordinates: toCoordinatesJSON(m.Address.Coordinates),
			DestinationStreet: m.Destination.Street, DestinationHouseNumber: m.Destination.HouseNumber,
			DestinationCity: m.Destination.City, DestinationDistrict: m.Destination.District,
			DestinationObjectName:  m.Destination.ObjectName,
			DestinationCoordinates: toCoordinatesJSON(m.Destination.Coordinates),
			MetaResponse:           toMetaResponse(m.Meta),
		},
	}
}
