package domain

// The functions below decide which workflow trigger an audit entry is,
// from the entry alone. They return "" for an entry that is none. Loading
// the entities the event is about is the caller's job.

// MissionTriggerOf returns the trigger kind of a mission's audit entry: its
// creation, or a change of its status.
func MissionTriggerOf(e AuditEntry) string {
	switch {
	case e.Action == AuditCreate:
		return TriggerMissionCreated
	case e.Action == AuditUpdate && hasChange(e, "status"):
		return TriggerMissionStatusChanged
	default:
		return ""
	}
}

// MissionStatusChangeOf returns the status of a mission before and after the
// change its audit entry records.
func MissionStatusChangeOf(e AuditEntry) (from, to MissionStatus) {
	status := e.Changes["status"]
	old, _ := status.Old.(string)
	updated, _ := status.New.(string)

	return MissionStatus(old), MissionStatus(updated)
}

// TaskTriggerOf returns the trigger kind of a task's audit entry: its
// creation, or it being marked done or not done.
func TaskTriggerOf(e AuditEntry) string {
	if e.Action == AuditCreate {
		return TriggerTaskCreated
	}

	if e.Action != AuditUpdate {
		return ""
	}

	switch done := e.Changes["done_at"]; {
	case wasSet(done):
		return TriggerTaskDone
	case wasCleared(done):
		return TriggerTaskUndone
	default:
		return ""
	}
}

// MissionUnitTriggerOf returns the trigger kind of a unit assignment's audit
// entry: the unit assigned, or released. A release is only
// TriggerLastUnitReleased if no other unit is left on the mission, which the
// caller checks.
func MissionUnitTriggerOf(e AuditEntry) string {
	switch {
	case e.Action == AuditCreate:
		return TriggerUnitAssigned
	case e.Action == AuditUpdate && wasSet(e.Changes["released_at"]):
		return TriggerLastUnitReleased
	default:
		return ""
	}
}

// PatientLinkTriggerOf returns the trigger kind of a patient link's audit
// entry: the patient linked to a mission, or unlinked (a soft delete, see
// migration 00003). A link made together with its patient is
// TriggerPatientCreated, which the caller tells from the patient.
func PatientLinkTriggerOf(e AuditEntry) string {
	switch e.Action {
	case AuditCreate:
		return TriggerPatientLinked
	case AuditDelete:
		return TriggerPatientUnlinked
	default:
		return ""
	}
}

func hasChange(e AuditEntry, field string) bool {
	_, ok := e.Changes[field]
	return ok
}

// wasSet reports whether c records a value set where there was none.
func wasSet(c FieldChange) bool { return c.Old == nil && c.New != nil }

// wasCleared reports whether c records a value removed.
func wasCleared(c FieldChange) bool { return c.Old != nil && c.New == nil }
