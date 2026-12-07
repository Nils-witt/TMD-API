package domain_test

import (
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func auditEntry(action string, changes map[string]domain.FieldChange) domain.AuditEntry {
	return domain.AuditEntry{Action: action, Changes: changes}
}

func TestAuditTriggers(t *testing.T) {
	t.Parallel()

	set := map[string]domain.FieldChange{"x": {Old: nil, New: "now"}}
	cleared := map[string]domain.FieldChange{"x": {Old: "then", New: nil}}
	rename := func(m map[string]domain.FieldChange, field string) map[string]domain.FieldChange {
		return map[string]domain.FieldChange{field: m["x"]}
	}

	tests := []struct {
		name    string
		trigger func(domain.AuditEntry) string
		entry   domain.AuditEntry
		want    string
	}{
		{"mission created", domain.MissionTriggerOf, auditEntry(domain.AuditCreate, nil), domain.TriggerMissionCreated},
		{
			"mission status changed", domain.MissionTriggerOf,
			auditEntry(domain.AuditUpdate, map[string]domain.FieldChange{fieldStatus: {Old: statusOpen, New: "done"}}),
			domain.TriggerMissionStatusChanged,
		},
		{
			"mission other field changed", domain.MissionTriggerOf,
			auditEntry(domain.AuditUpdate, map[string]domain.FieldChange{"callee": {New: "x"}}), "",
		},
		{"mission deleted", domain.MissionTriggerOf, auditEntry(domain.AuditDelete, nil), ""},

		{"task created", domain.TaskTriggerOf, auditEntry(domain.AuditCreate, nil), domain.TriggerTaskCreated},
		{"task marked done", domain.TaskTriggerOf, auditEntry(domain.AuditUpdate, rename(set, "done_at")), domain.TriggerTaskDone},
		{"task marked undone", domain.TaskTriggerOf, auditEntry(domain.AuditUpdate, rename(cleared, "done_at")), domain.TriggerTaskUndone},
		{"task other field changed", domain.TaskTriggerOf, auditEntry(domain.AuditUpdate, set), ""},
		{"task deleted", domain.TaskTriggerOf, auditEntry(domain.AuditDelete, rename(set, "done_at")), ""},

		{"unit assigned", domain.MissionUnitTriggerOf, auditEntry(domain.AuditCreate, nil), domain.TriggerUnitAssigned},
		{
			"unit released", domain.MissionUnitTriggerOf,
			auditEntry(domain.AuditUpdate, rename(set, "released_at")), domain.TriggerLastUnitReleased,
		},
		{"unit release undone", domain.MissionUnitTriggerOf, auditEntry(domain.AuditUpdate, rename(cleared, "released_at")), ""},

		{"patient linked", domain.PatientLinkTriggerOf, auditEntry(domain.AuditCreate, nil), domain.TriggerPatientLinked},
		{"patient unlinked", domain.PatientLinkTriggerOf, auditEntry(domain.AuditDelete, nil), domain.TriggerPatientUnlinked},
		{"patient link updated", domain.PatientLinkTriggerOf, auditEntry(domain.AuditUpdate, set), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.trigger(tt.entry); got != tt.want {
				t.Errorf("trigger = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMissionStatusChangeOf(t *testing.T) {
	t.Parallel()

	from, to := domain.MissionStatusChangeOf(auditEntry(domain.AuditUpdate,
		map[string]domain.FieldChange{fieldStatus: {Old: statusOpen, New: "done"}}))
	if from != domain.MissionStatus(statusOpen) || to != domain.MissionStatus("done") {
		t.Errorf("change = %q → %q, want open → done", from, to)
	}
}

func TestCoordinatesValid(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		c    domain.Coordinates
		want bool
	}{
		{"origin", domain.Coordinates{}, true},
		{"corners", domain.Coordinates{Lat: -90, Lon: 180}, true},
		{"latitude too high", domain.Coordinates{Lat: 90.1}, false},
		{"longitude too low", domain.Coordinates{Lon: -180.1}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.c.Valid(); got != tt.want {
				t.Errorf("Valid() = %v, want %v", got, tt.want)
			}
		})
	}
}
