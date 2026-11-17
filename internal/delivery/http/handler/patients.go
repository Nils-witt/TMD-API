package handler

import (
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
	// Missions are the IDs of the linked missions in the caller's scope,
	// oldest link first.
	Missions []string `json:"missions"`
	// OtherMissions are the linked missions outside the caller's scope, by
	// ID and occurred event only.
	OtherMissions []PatientOtherMissionResponse `json:"other_missions"`
	// ClosedAt is when the last linked mission closed, null while one is
	// open.
	ClosedAt *string `json:"closed_at"`
	MetaResponse
}

// patientReadOnly are patient fields that requests may echo back but not
// change.
var patientReadOnly = []string{"missions", "other_missions", "closed_at"}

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
		Event: c.Query("event"), IncludeClosed: closed, Page: p,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]PatientResponse, 0, len(patients))
	for _, pt := range patients {
		resp = append(resp, toPatientResponse(pt))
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
	missions := requiredField[[]string](d, "missions")
	f := decodePatientFields(d)
	if !d.finish(c) {
		return
	}
	p := domain.Patient{FirstName: f.FirstName.Value, LastName: f.LastName.Value, BirthDate: f.BirthDate.Value, Event: f.Event.Value}
	created, err := h.patients.Create(c.Request.Context(), p, missions.Value)
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/patients/"+created.ID, toPatientResponse(created))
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

// Delete soft-deletes the patient and its links.
func (h *PatientsHandler) Delete(c *gin.Context) {
	if err := h.patients.Delete(c.Request.Context(), c.Param("id")); err != nil {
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
// mission.
func (h *PatientsHandler) Unlink(c *gin.Context) {
	p, err := h.patients.Unlink(c.Request.Context(), c.Param("id"), c.Param("mission"))
	h.write(c, p, err)
}

func (h *PatientsHandler) write(c *gin.Context, p domain.Patient, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toPatientResponse(p))
}

// decodePatientFields decodes the optional fields of a patient; null and
// empty text clear one.
func decodePatientFields(d *bodyDecoder) usecase.PatientPatch {
	return usecase.PatientPatch{
		FirstName: nullableID(field[*string](d, "first_name")),
		LastName:  nullableID(field[*string](d, "last_name")),
		BirthDate: nullableDate(d, "birth_date", field[*string](d, "birth_date")),
		Event:     nullableID(field[*string](d, "event")),
	}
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
	return PatientResponse{
		ID: p.ID, FirstName: optionalID(p.FirstName), LastName: optionalID(p.LastName), BirthDate: birth,
		Event: optionalID(p.Event), Missions: missions, OtherMissions: others, ClosedAt: optionalTime(p.ClosedAt),
		MetaResponse: toMetaResponse(p.Meta),
	}
}
