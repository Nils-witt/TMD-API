package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// PatientResponse is the JSON representation of a patient. Unknown fields
// are null.
type PatientResponse struct {
	ID        string  `json:"id"`
	FirstName *string `json:"first_name"`
	LastName  *string `json:"last_name"`
	// BirthDate is a date (YYYY-MM-DD).
	BirthDate *string `json:"birth_date"`
	Event     *string `json:"event"`
	// CriticalCategory is red, yellow, green or not_set.
	CriticalCategory string `json:"critical_category"`
	// MedicalCategory is the ID of the medical category, null without one.
	MedicalCategory *string `json:"medical_category"`
	// Missions are the IDs of the linked missions in the caller's scope,
	// oldest link first.
	Missions []string `json:"missions"`
	// OtherMissions are the linked missions outside the caller's scope, by
	// ID and occurred event only.
	OtherMissions []PatientOtherMissionResponse `json:"other_missions"`
	// UHS is the patient's current UHS, null outside one.
	UHS *PatientUHSResponse `json:"uhs"`
	// ClosedAt is when the last linked mission closed or the last stay
	// ended, null while a mission is open or the patient is in an UHS.
	ClosedAt *string `json:"closed_at"`
	MetaResponse
}

// PatientUHSResponse is the current UHS of a patient.
type PatientUHSResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
	// Since is when the stay began.
	Since string `json:"since"`
	// ArrivedAt is when the patient arrived, null while it is inbound.
	ArrivedAt *string `json:"arrived_at"`
	// InScope is false for an UHS outside the caller's scope.
	InScope bool `json:"in_scope"`
}

// PatientStayResponse is a stay of a patient in an UHS.
type PatientStayResponse struct {
	ID         string  `json:"id"`
	UHS        string  `json:"uhs"`
	UHSName    string  `json:"uhs_name"`
	AssignedAt string  `json:"assigned_at"`
	ReleasedAt *string `json:"released_at"`
	// ReleaseReason is why the patient was removed, null for a current stay
	// or one ended by a move.
	ReleaseReason *string `json:"release_reason"`
	// ArrivedAt is when the patient arrived and ArrivedBy who marked it,
	// both null while it is (or was, until released) inbound.
	ArrivedAt *string `json:"arrived_at"`
	ArrivedBy *string `json:"arrived_by"`
	// CheckedOutBy is who checked the patient out (it was there and left),
	// null for a stay that is current, removed or ended by a move.
	CheckedOutBy *string `json:"checked_out_by"`
	CreatedBy    string  `json:"created_by"`
}

// patientReadOnly are patient fields that requests may echo back but not
// change.
var patientReadOnly = []string{"missions", "other_missions", "closed_at", "uhs"}

// PatientOtherMissionResponse is a linked mission outside the caller's
// scope.
type PatientOtherMissionResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PatientsHandler serves the /api/v1/patients routes.
type PatientsHandler struct {
	patients PatientService
}

// NewPatientsHandler creates a PatientsHandler.
func NewPatientsHandler(patients PatientService) *PatientsHandler {
	return &PatientsHandler{patients: patients}
}

// List returns a page of patients (mission, scope, q, event, closed,
// before, limit).
func (h *PatientsHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	closed, ok := parseBool(c, "closed")
	if !ok {
		return
	}

	patients, next, err := h.patients.List(c.Request.Context(), domain.PatientFilter{
		MissionID: c.Query("mission"), Scope: c.Query("scope"), Words: usecase.SearchWords(c.Query("q")),
		Event: c.Query("event"), UHSID: c.Query("uhs"), IncludeClosed: closed, Page: p,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	ctx := c.Request.Context()

	resp := make([]PatientResponse, 0, len(patients))
	for _, pt := range patients {
		resp = append(resp, toPatientResponseIn(ctx, pt))
	}

	writeList(c, "patients", resp, next)
}

// Get returns the patient with the id path parameter.
func (h *PatientsHandler) Get(c *gin.Context) {
	p, err := h.patients.Get(c.Request.Context(), c.Param("id"))
	h.write(c, p, err)
}

// Create adds a patient linked to the missions of the body.
func (h *PatientsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	missions := field[[]string](d, "missions")
	uhs := field[*string](d, "uhs")

	f := decodePatientFields(d)
	if !d.finish(c) {
		return
	}

	var uhsID string
	if uhs.Value != nil {
		uhsID = *uhs.Value
	}

	p := domain.Patient{
		FirstName: f.FirstName.Value, LastName: f.LastName.Value, BirthDate: f.BirthDate.Value, Event: f.Event.Value,
		CriticalCategory: f.CriticalCategory.Value, MedicalCategoryID: f.MedicalCategoryID.Value,
	}

	created, err := h.patients.Create(c.Request.Context(), p, missions.Value, uhsID)
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/patients/"+created.ID, toPatientResponseIn(c.Request.Context(), created))
}

// Patch (PATCH) applies a JSON merge patch to the patient's fields.
func (h *PatientsHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	f := decodePatientFields(d)
	if !d.finish(c, patientReadOnly...) {
		return
	}

	p, err := h.patients.Update(c.Request.Context(), c.Param("id"), f)
	h.write(c, p, err)
}

// Delete soft-deletes the patient and its links for the reason of the body.
func (h *PatientsHandler) Delete(c *gin.Context) {
	reason, ok := readRevokeReason(c)
	if !ok {
		return
	}

	if err := h.patients.Delete(c.Request.Context(), c.Param("id"), reason); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Link (POST .../missions) links the patient to the mission of the body.
func (h *PatientsHandler) Link(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	mission := requiredField[string](d, "mission")
	if !d.finish(c) {
		return
	}

	p, err := h.patients.Link(c.Request.Context(), c.Param("id"), mission.Value)
	h.write(c, p, err)
}

// Unlink (DELETE .../missions/:mission) removes the patient's link to the
// mission for the reason of the body.
func (h *PatientsHandler) Unlink(c *gin.Context) {
	reason, ok := readRevokeReason(c)
	if !ok {
		return
	}

	p, err := h.patients.Unlink(c.Request.Context(), c.Param("id"), c.Param("mission"), reason)
	h.write(c, p, err)
}

// AssignUHS (PUT .../uhs) moves the patient into the UHS of the body.
func (h *PatientsHandler) AssignUHS(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	uhs := requiredField[string](d, "uhs")
	if !d.finish(c) {
		return
	}

	p, err := h.patients.AssignUHS(c.Request.Context(), c.Param("id"), uhs.Value)
	h.write(c, p, err)
}

// ArriveUHS (POST .../uhs/arrival) marks the patient as arrived in its
// current UHS.
func (h *PatientsHandler) ArriveUHS(c *gin.Context) {
	p, err := h.patients.ArriveUHS(c.Request.Context(), c.Param("id"))
	h.write(c, p, err)
}

// ReleaseUHS (DELETE .../uhs) ends the patient's current stay for the
// reason of the body.
func (h *PatientsHandler) ReleaseUHS(c *gin.Context) {
	reason, ok := readRevokeReason(c)
	if !ok {
		return
	}

	p, err := h.patients.ReleaseUHS(c.Request.Context(), c.Param("id"), reason)
	h.write(c, p, err)
}

// CheckoutUHS (POST .../uhs/checkout) ends the patient's current stay as a
// checkout: it was there and leaves.
func (h *PatientsHandler) CheckoutUHS(c *gin.Context) {
	p, err := h.patients.CheckoutUHS(c.Request.Context(), c.Param("id"))
	h.write(c, p, err)
}

// Stays (GET .../uhs-history) returns the patient's stays, newest first.
func (h *PatientsHandler) Stays(c *gin.Context) {
	stays, err := h.patients.Stays(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]PatientStayResponse, 0, len(stays))
	for _, s := range stays {
		resp = append(resp, PatientStayResponse{
			ID: s.ID, UHS: s.UHSID, UHSName: s.UHSName, AssignedAt: formatTime(s.AssignedAt),
			ReleasedAt: optionalTime(s.ReleasedAt), ReleaseReason: optionalID(s.ReleaseReason),
			ArrivedAt: optionalTime(s.ArrivedAt), ArrivedBy: optionalID(s.ArrivedBy),
			CheckedOutBy: optionalID(s.CheckedOutBy), CreatedBy: s.CreatedBy,
		})
	}

	writeList(c, "stays", resp, "")
}

func (h *PatientsHandler) write(c *gin.Context, p domain.Patient, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toPatientResponseIn(c.Request.Context(), p))
}

// decodePatientFields decodes the optional fields of a patient; null and
// empty text clear one.
func decodePatientFields(d *bodyDecoder) usecase.PatientPatch {
	return usecase.PatientPatch{
		FirstName:         nullableID(field[*string](d, "first_name")),
		LastName:          nullableID(field[*string](d, "last_name")),
		BirthDate:         nullableDate(d, "birth_date", field[*string](d, "birth_date")),
		Event:             nullableID(field[*string](d, "event")),
		CriticalCategory:  criticalCategory(nullableID(field[*string](d, "critical_category"))),
		MedicalCategoryID: nullableID(field[*string](d, "medical_category")),
	}
}

// criticalCategory converts a decoded critical category; null and empty
// reset it to not_set (the use case validates it).
func criticalCategory(f usecase.Field[string]) usecase.Field[domain.PatientCriticalCategory] {
	return usecase.Field[domain.PatientCriticalCategory]{Set: f.Set, Value: domain.PatientCriticalCategory(f.Value)}
}

// nullableDate parses a decoded nullable date (YYYY-MM-DD).
func nullableDate(d *bodyDecoder, key string, f usecase.Field[*string]) usecase.Field[*time.Time] {
	if !f.Set || f.Value == nil {
		return usecase.Field[*time.Time]{Set: f.Set}
	}

	t, err := time.Parse(time.DateOnly, *f.Value)
	if err != nil {
		d.fail("%s must be a date (YYYY-MM-DD)", key)
		return usecase.Field[*time.Time]{}
	}

	return usecase.Set(&t)
}

// toPatientResponseIn is toPatientResponse for the caller of ctx, which
// tells whether the patient's UHS is in its scope.
func toPatientResponseIn(ctx context.Context, p domain.Patient) PatientResponse {
	r := toPatientResponse(p)
	if r.UHS != nil {
		r.UHS.InScope = domain.InScope(ctx, p.Stay.UHSScopeID)
	}

	return r
}

func toPatientResponse(p domain.Patient) PatientResponse {
	var birth *string

	if p.BirthDate != nil {
		s := p.BirthDate.Format(time.DateOnly)
		birth = &s
	}

	missions, others := []string{}, []PatientOtherMissionResponse{}

	for _, m := range p.Missions {
		if m.OutOfScope {
			others = append(others, PatientOtherMissionResponse{ID: m.MissionID, Name: m.MissionName})
		} else {
			missions = append(missions, m.MissionID)
		}
	}

	var uhs *PatientUHSResponse
	if s := p.CurrentStay(); s != nil {
		uhs = &PatientUHSResponse{
			ID: s.UHSID, Name: s.UHSName, Active: s.UHSActive, Since: formatTime(s.AssignedAt),
			ArrivedAt: optionalTime(s.ArrivedAt), InScope: true,
		}
	}

	return PatientResponse{
		ID: p.ID, FirstName: optionalID(p.FirstName), LastName: optionalID(p.LastName), BirthDate: birth,
		Event: optionalID(p.Event), CriticalCategory: string(p.CriticalCategory),
		MedicalCategory: optionalID(p.MedicalCategoryID), Missions: missions, OtherMissions: others, UHS: uhs, ClosedAt: optionalTime(p.ClosedAt),
		MetaResponse: toMetaResponse(p.Meta),
	}
}
