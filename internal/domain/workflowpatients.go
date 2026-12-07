package domain

import (
	"context"
	"slices"
	"time"
)

// The patient trigger kinds.
const (
	// TriggerPatientCreated starts a workflow when a patient is created, once
	// for each mission the patient is created linked to.
	TriggerPatientCreated = "patient_created"
	// TriggerPatientLinked starts a workflow when an existing patient is
	// linked to another mission. A workflow does not start itself: a link
	// it makes starts the other workflows only.
	TriggerPatientLinked = "patient_linked"
	// TriggerPatientUnlinked starts a workflow when a patient is unlinked
	// from a mission (deleting the patient does not count).
	TriggerPatientUnlinked = "patient_unlinked"
)

// The patient action kinds.
const (
	ActionLoadPatients = "load_patients"
	ActionLinkPatient  = "link_patient"
)

// ctxKeyPatient is where an event's patient is put in the context.
const ctxKeyPatient = "patient"

// PatientEvent returns the event of kind (one of the patient triggers) about
// p and the mission it was linked to or unlinked from.
func PatientEvent(kind string, p Patient, mission Mission) WorkflowEvent {
	return WorkflowEvent{Kind: kind, Patient: &p, Mission: &mission}
}

// PatientTrigger starts a workflow on an event of its kind about a patient.
type PatientTrigger struct {
	kind string
}

// Kind implements WorkflowNode.
func (t *PatientTrigger) Kind() string { return t.kind }

// Validate implements WorkflowNode.
func (*PatientTrigger) Validate() error { return nil }

// Matches implements WorkflowTrigger.
func (t *PatientTrigger) Matches(ev WorkflowEvent) bool {
	return ev.Kind == t.kind && ev.Patient != nil && ev.Mission != nil
}

// Seed implements WorkflowTrigger.
func (*PatientTrigger) Seed(ev WorkflowEvent) map[string]any {
	return map[string]any{ctxKeyPatient: PatientContext(*ev.Patient), ctxKeyMission: MissionContext(*ev.Mission)}
}

// patientContextPaths are the paths of the values in a patient as put into a
// workflow context.
var patientContextPaths = []string{
	ctxKeyID, "first_name", "last_name", "birth_date", "event", "critical_category", "medical_category", "missions", ctxKeyCreatedBy, ctxKeyCreatedAt,
}

// PatientContext returns p as a value of a workflow context: unknown fields
// are empty, the birth date is YYYY-MM-DD and missions the IDs of the linked
// missions.
func PatientContext(p Patient) map[string]any {
	birth := ""
	if p.BirthDate != nil {
		birth = p.BirthDate.Format(time.DateOnly)
	}

	missions := make([]any, len(p.Missions))
	for i, m := range p.Missions {
		missions[i] = m.MissionID
	}

	return map[string]any{
		ctxKeyID: p.ID, "first_name": p.FirstName, "last_name": p.LastName, "birth_date": birth,
		"event": p.Event, "critical_category": string(p.CriticalCategory),
		"medical_category": p.MedicalCategoryID, "missions": missions,
		ctxKeyCreatedBy: p.CreatedBy, ctxKeyCreatedAt: formatContextTime(p.CreatedAt),
	}
}

// LoadPatientsAction loads the patients linked to the mission.
type LoadPatientsAction struct {
	actionOutput

	Mission WorkflowValue `json:"mission,omitzero"`
}

// Kind implements WorkflowNode.
func (*LoadPatientsAction) Kind() string { return ActionLoadPatients }

// Validate implements WorkflowNode.
func (a *LoadPatientsAction) Validate() error {
	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the number of patients and the
// patients, newest first.
func (a *LoadPatientsAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	id, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	patients, err := fx.MissionPatients(ctx, id)
	if err != nil {
		return nil, err
	}

	list := make([]any, len(patients))
	for i, p := range patients {
		list[i] = PatientContext(p)
	}

	return map[string]any{"count": len(patients), "patients": list}, nil
}

// LinkPatientAction links the patient to the mission, which must be open.
type LinkPatientAction struct {
	actionOutput

	Patient WorkflowValue `json:"patient,omitzero"`
	Mission WorkflowValue `json:"mission,omitzero"`
}

// Kind implements WorkflowNode.
func (*LinkPatientAction) Kind() string { return ActionLinkPatient }

// Validate implements WorkflowNode.
func (a *LinkPatientAction) Validate() error {
	if err := validateEntityValue(ctxKeyPatient, a.Patient); err != nil {
		return err
	}

	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the patient.
func (a *LinkPatientAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	patientID, err := a.Patient.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	missionID, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	p, err := fx.LinkPatient(ctx, patientID, missionID)
	if err != nil {
		return nil, err
	}

	return PatientContext(p), nil
}

var patientSeeds = prefixPaths("trigger.patient", patientContextPaths)

func patientTriggerType(kind, label, description string) WorkflowNodeType {
	return WorkflowNodeType{
		Kind: kind, Label: label, Description: description,
		Seeds:  slices.Concat(patientSeeds, missionSeeds),
		decode: decodeNode(func() *PatientTrigger { return &PatientTrigger{kind: kind} }),
	}
}

var workflowPatientTriggerTypes = withPorts(WorkflowCategoryTrigger,
	patientTriggerType(TriggerPatientCreated, "Patient created",
		"A patient is created; once for each mission it is created in, which is trigger.mission."),
	patientTriggerType(TriggerPatientLinked, "Patient linked",
		"An existing patient is linked to another mission, trigger.mission. A link a workflow makes does not start that workflow again."),
	patientTriggerType(TriggerPatientUnlinked, "Patient unlinked",
		"A patient is unlinked from a mission, trigger.mission. Deleting a patient does not count."),
)

var workflowPatientActionTypes = withPorts(WorkflowCategoryAction,
	WorkflowNodeType{
		Kind: ActionLoadPatients, Label: "Load patients",
		Description: "Loads the patients linked to the mission, newest first, closed missions included.",
		Params:      []WorkflowParamSpec{missionParam, outputVarParam},
		Output:      []string{"count", "patients"},
		decode: decodeNode(func() *LoadPatientsAction {
			return &LoadPatientsAction{Mission: RefValue("trigger.mission")}
		}),
	},
	WorkflowNodeType{
		Kind: ActionLinkPatient, Label: "Link patient",
		Description: "Links the patient to another mission, which must be open, as the workflow.",
		Params: []WorkflowParamSpec{
			{
				Name: ctxKeyPatient, Label: "Patient", Type: ParamValue, Required: true,
				Default: RefValue("trigger.patient"), Help: "The patient, usually a ref to one in the context.",
			},
			{
				Name: ctxKeyMission, Label: "Mission", Type: ParamValue, Required: true,
				Help: "The mission to link the patient to: its ID, or a ref to a mission in the context.",
			},
			outputVarParam,
		},
		Output: patientContextPaths,
		decode: decodeNode(func() *LinkPatientAction {
			return &LinkPatientAction{Patient: RefValue("trigger.patient")}
		}),
	},
)
