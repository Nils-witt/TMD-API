package domain

import "time"

// Patient limits.
const (
	// MaxPatientTextLength limits the names and the event of a patient.
	MaxPatientTextLength = 200
	// MaxPatientMissions limits the missions a patient is created with.
	MaxPatientMissions = 50
	// MaxRemovalReasonLength limits the reason of deleting a patient,
	// unlinking it from a mission or removing it from an UHS.
	MaxRemovalReasonLength = 500
)

// PatientCriticalCategory is the triage category of a patient.
type PatientCriticalCategory string

// The critical categories of a patient.
const (
	PatientCriticalRed    PatientCriticalCategory = "red"
	PatientCriticalYellow PatientCriticalCategory = "yellow"
	PatientCriticalGreen  PatientCriticalCategory = "green"
	PatientCriticalNotSet PatientCriticalCategory = "not_set"
)

// Valid reports whether c is one of the critical categories.
func (c PatientCriticalCategory) Valid() bool {
	switch c {
	case PatientCriticalRed, PatientCriticalYellow, PatientCriticalGreen, PatientCriticalNotSet:
		return true
	}

	return false
}

// Patient is a person cared for in one or more missions. Every field is
// optional ("" or nil = unknown), so an unknown patient can be recorded. A
// patient is linked to at least one mission or has a stay in an UHS (a
// walk-in has no mission).
type Patient struct {
	ID        string
	FirstName string
	LastName  string
	// BirthDate is the date of birth at midnight UTC, nil if unknown.
	BirthDate *time.Time
	// Event is free text, e.g. the event the patient was found at.
	Event string
	// CriticalCategory is the triage category, PatientCriticalNotSet until
	// one is given.
	CriticalCategory PatientCriticalCategory
	// MedicalCategoryID is the patient's MedicalCategory, empty without one.
	// It may have been deleted since it was given.
	MedicalCategoryID string
	// Missions are the active links, oldest first.
	Missions []PatientMission
	// Stay is the patient's current stay in an UHS, or without one its last,
	// nil if it never was in one.
	Stay *PatientStay
	// ClosedAt is when the last of the linked missions closed or the last
	// stay ended, whichever is later; nil while a mission is open or the
	// patient is in an UHS.
	ClosedAt *time.Time
	Meta
}

// PatientMission is the link of a patient to a mission.
type PatientMission struct {
	// ID is the id of the link.
	ID        string
	PatientID string
	MissionID string
	// CreatedAt is when the link was made; DeletedAt when it was removed,
	// nil while active.
	CreatedAt time.Time
	DeletedAt *time.Time
	// MissionScopeID is the scope of the mission (empty for Global) and
	// MissionName its occurred event, for links read with the patient.
	MissionScopeID string
	MissionName    string
	// OutOfScope marks a link to a mission outside the caller's session
	// scope: only its mission's ID and name are shown (set by the use case).
	OutOfScope bool
}

// MissionIDs returns the IDs of the linked missions, never nil.
func (p Patient) MissionIDs() []string {
	out := make([]string, len(p.Missions))
	for i, m := range p.Missions {
		out[i] = m.MissionID
	}

	return out
}

// Link returns the active link of p to the mission missionID.
func (p Patient) Link(missionID string) (PatientMission, bool) {
	for _, m := range p.Missions {
		if m.MissionID == missionID {
			return m, true
		}
	}

	return PatientMission{}, false
}

// CurrentStay returns the patient's current stay, nil outside an UHS.
func (p Patient) CurrentStay() *PatientStay {
	if p.Stay == nil || !p.Stay.Current() {
		return nil
	}

	return p.Stay
}

// AllMissionsClosed reports whether every linked mission is closed.
func (p Patient) AllMissionsClosed() bool {
	return p.ClosedAt != nil
}

// Hidden reports whether the last of p's missions closed longer than
// ClosedMissionRetention before now. Hidden patients need
// PermissionPatientsHistoryView and cannot be changed.
func (p Patient) Hidden(now time.Time) bool {
	return p.ClosedAt != nil && p.ClosedAt.Before(now.Add(-ClosedMissionRetention))
}

// PatientFilter selects patients.
type PatientFilter struct {
	// MissionID, if set, selects the patients linked to that mission.
	MissionID string
	// Scope, if set, selects the patients linked to a mission in that scope,
	// or whose current (or last) UHS is in it: a scope ID, which matches its
	// sub scopes too, or MissionScopeGlobal for those without one.
	Scope string
	// Words, if set, each match the first or last name, case-insensitively
	// as a substring.
	Words []string
	// Event, if set, matches the event case-insensitively as a substring.
	Event string
	// UHSID, if set, selects the patients currently in that UHS.
	UHSID string
	// IncludeClosed includes the patients whose missions are all closed.
	IncludeClosed bool
	// VisibleSince, if set, leaves out the patients whose last mission
	// closed before it (see Patient.Hidden).
	VisibleSince time.Time
	Page
}
