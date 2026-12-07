package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// UHSResponse is the JSON representation of an UHS.
type UHSResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
	// Scope is the mission scope's ID, null for Global.
	Scope *string `json:"scope"`
	// Function is the ID of the UHS's user function.
	Function *string `json:"function"`
	// PatientCount is the number of patients currently in it.
	PatientCount int `json:"patient_count"`
	// The address fields have the meaning of a mission's: where the UHS
	// is, the address of its transport requests' missions.
	AddressStreet      string           `json:"address_street"`
	AddressHouseNumber string           `json:"address_house_number"`
	AddressCity        string           `json:"address_city"`
	AddressDistrict    string           `json:"address_district"`
	AddressObjectName  string           `json:"address_object_name"`
	AddressCoordinates *CoordinatesJSON `json:"address_coordinates"`
	MetaResponse
}

// uhsReadOnly are UHS fields that requests may echo back but not change.
var uhsReadOnly = []string{"scope", "function", "patient_count"}

// UHSHandler serves the /api/v1/uhs routes.
type UHSHandler struct {
	uhs UHSService
}

// NewUHSHandler creates a UHSHandler.
func NewUHSHandler(uhs UHSService) *UHSHandler {
	return &UHSHandler{uhs: uhs}
}

// List returns the session scope's UHS, or with all=true every scope's
// (active=true leaves out the inactive ones).
func (h *UHSHandler) List(c *gin.Context) {
	all, ok := parseBool(c, "all")
	if !ok {
		return
	}

	active, ok := parseBool(c, "active")
	if !ok {
		return
	}

	list := h.uhs.ListInScope
	if all {
		list = h.uhs.ListAll
	}

	found, err := list(c.Request.Context(), usecase.UHSQuery{ActiveOnly: active})
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]UHSResponse, 0, len(found))
	for _, u := range found {
		resp = append(resp, toUHSResponse(u))
	}

	writeList(c, "uhs", resp, "")
}

// Get returns the UHS with the id path parameter.
func (h *UHSHandler) Get(c *gin.Context) {
	u, err := h.uhs.Get(c.Request.Context(), c.Param("id"))
	h.write(c, http.StatusOK, u, err)
}

// Create adds an UHS (name, scope, active, address_*).
func (h *UHSHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	scope := field[*string](d, "scope")
	active := field[bool](d, "active")

	address := addressFields(d, "address_")
	if !d.finish(c, "function", "patient_count") {
		return
	}

	u := domain.UHS{Name: name.Value, Active: !active.Set || active.Value, Address: address.Values()}
	if scope.Value != nil {
		u.ScopeID = *scope.Value
	}

	created, err := h.uhs.Create(c.Request.Context(), u, scope.Set)
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/uhs/"+created.ID, toUHSResponse(created))
}

// Patch (PATCH) applies a JSON merge patch to the UHS's name, active flag
// and address.
func (h *UHSHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	p := usecase.UHSPatch{
		Name: field[string](d, "name"), Active: field[bool](d, "active"), Address: addressFields(d, "address_"),
	}
	if !d.finish(c, uhsReadOnly...) {
		return
	}

	u, err := h.uhs.Update(c.Request.Context(), c.Param("id"), p)
	h.write(c, http.StatusOK, u, err)
}

// Delete soft-deletes the UHS and its user function.
func (h *UHSHandler) Delete(c *gin.Context) {
	if err := h.uhs.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *UHSHandler) write(c *gin.Context, status int, u domain.UHS, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, status, toUHSResponse(u))
}

func toUHSResponse(u domain.UHS) UHSResponse {
	return UHSResponse{
		ID: u.ID, Name: u.Name, Active: u.Active, Scope: optionalID(u.ScopeID), Function: optionalID(u.FunctionID),
		PatientCount:  u.PatientCount,
		AddressStreet: u.Address.Street, AddressHouseNumber: u.Address.HouseNumber, AddressCity: u.Address.City,
		AddressDistrict: u.Address.District, AddressObjectName: u.Address.ObjectName,
		AddressCoordinates: toCoordinatesJSON(u.Address.Coordinates),
		MetaResponse:       toMetaResponse(u.Meta),
	}
}

// UHSStatisticsResponse is the JSON representation of the UHS statistics.
type UHSStatisticsResponse struct {
	Since string                   `json:"since"`
	Until string                   `json:"until"`
	UHS   []UHSStatisticsEntryJSON `json:"uhs"`
}

// UHSStatisticsEntryJSON counts the patients of one UHS.
type UHSStatisticsEntryJSON struct {
	UHS     string                   `json:"uhs"`
	Name    string                   `json:"name"`
	Active  bool                     `json:"active"`
	Current UHSCurrentStatisticsJSON `json:"current"`
	Window  UHSWindowStatisticsJSON  `json:"window"`
}

// UHSCurrentStatisticsJSON counts the patients currently in an UHS.
type UHSCurrentStatisticsJSON struct {
	Total    int                    `json:"total"`
	Arrived  int                    `json:"arrived"`
	Inbound  int                    `json:"inbound"`
	Critical map[string]int         `json:"critical"`
	Medical  []UHSCategoryCountJSON `json:"medical"`
}

// UHSCategoryCountJSON is a number of patients with a medical category
// (null for none).
type UHSCategoryCountJSON struct {
	Category *string `json:"category"`
	Count    int     `json:"count"`
}

// UHSWindowStatisticsJSON counts the stays of an UHS in the window.
type UHSWindowStatisticsJSON struct {
	Admitted        int                `json:"admitted"`
	CheckedOut      int                `json:"checked_out"`
	MovedOut        int                `json:"moved_out"`
	Transports      int                `json:"transports"`
	AvgStayMinutes  *float64           `json:"avg_stay_minutes"`
	ArrivalsPerHour []UHSHourCountJSON `json:"arrivals_per_hour"`
}

// UHSHourCountJSON is a number of arrivals in the hour starting at Hour.
type UHSHourCountJSON struct {
	Hour  string `json:"hour"`
	Count int    `json:"count"`
}

// Statistics counts the patients of the session scope's UHS now and in the
// last hours (query parameter, default 24).
func (h *UHSHandler) Statistics(c *gin.Context) {
	hours, ok := parsePositiveInt(c, "hours")
	if !ok {
		return
	}

	r, err := h.uhs.Statistics(c.Request.Context(), hours)
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, toUHSStatisticsResponse(r))
}

func toUHSStatisticsResponse(r domain.UHSStatisticsReport) UHSStatisticsResponse {
	out := UHSStatisticsResponse{Since: formatTime(r.Since), Until: formatTime(r.Until), UHS: make([]UHSStatisticsEntryJSON, 0, len(r.UHS))}
	for _, s := range r.UHS {
		critical := map[string]int{}
		for _, c := range []domain.PatientCriticalCategory{
			domain.PatientCriticalRed, domain.PatientCriticalYellow, domain.PatientCriticalGreen, domain.PatientCriticalNotSet,
		} {
			critical[string(c)] = s.Critical[c]
		}

		medical := make([]UHSCategoryCountJSON, 0, len(s.Medical))
		for _, m := range s.Medical {
			medical = append(medical, UHSCategoryCountJSON{Category: optionalID(m.CategoryID), Count: m.Count})
		}

		hours := make([]UHSHourCountJSON, 0, len(s.ArrivalsPerHour))
		for _, hc := range s.ArrivalsPerHour {
			hours = append(hours, UHSHourCountJSON{Hour: formatTime(hc.Hour), Count: hc.Count})
		}

		var avg *float64

		if s.AvgStay != nil {
			m := s.AvgStay.Minutes()
			avg = &m
		}

		out.UHS = append(out.UHS, UHSStatisticsEntryJSON{
			UHS: s.UHSID, Name: s.Name, Active: s.Active,
			Current: UHSCurrentStatisticsJSON{
				Total: s.Arrived + s.Inbound, Arrived: s.Arrived, Inbound: s.Inbound, Critical: critical, Medical: medical,
			},
			Window: UHSWindowStatisticsJSON{
				Admitted: s.Admitted, CheckedOut: s.CheckedOut, MovedOut: s.MovedOut,
				Transports: s.Transports, AvgStayMinutes: avg, ArrivalsPerHour: hours,
			},
		})
	}

	return out
}
