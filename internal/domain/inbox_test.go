package domain_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func TestWorkflowInboxEvents(t *testing.T) {
	t.Parallel()

	entry := func(typ domain.EntityType, id, action string, changes map[string]domain.FieldChange) domain.AuditEntry {
		return domain.AuditEntry{EntityType: typ, EntityID: id, Action: action, Changes: changes}
	}
	released := map[string]domain.FieldChange{"released_at": {New: "2026-12-04T10:00:00Z"}}
	entries := []domain.AuditEntry{
		entry(domain.EntityMissions, "m1", domain.AuditCreate, nil),
		entry(domain.EntityMissions, "m1", domain.AuditUpdate, map[string]domain.FieldChange{fieldStatus: {Old: "draft", New: statusOpen}}),
		entry(domain.EntityMissions, "m1", domain.AuditUpdate, map[string]domain.FieldChange{"callee": {New: "x"}}),
		entry(domain.EntityTasks, "t1", domain.AuditUpdate, map[string]domain.FieldChange{"done_at": {New: "now"}}),
		entry(domain.EntityMissionUnits, "a1", domain.AuditCreate, nil),
		// Two units of m2 released together, the second one last; m3 keeps
		// a unit.
		entry(domain.EntityMissionUnits, "a3", domain.AuditUpdate, released),
		entry(domain.EntityMissionUnits, "a2", domain.AuditUpdate, released),
		entry(domain.EntityMissionUnits, "a4", domain.AuditUpdate, released),
		entry(domain.EntityPatientMissions, "l1", domain.AuditDelete, nil),
		// Not a workflow entity.
		entry(domain.EntityType("users"), "u1", domain.AuditCreate, nil),
	}
	facts := domain.WorkflowChangeFacts{
		Missions: map[string]string{"t1": "m1", "a1": "m1", "a2": "m2", "a3": "m2", "a4": "m3", "l1": "m1"},
		Patients: map[string]string{"l1": "p1"},
		Staffed:  map[string]bool{"m3": true},
	}
	got := domain.WorkflowInboxEvents(entries, facts)

	want := []struct {
		kind    string
		payload domain.WorkflowPayload
		order   string
	}{
		{"workflow.mission_created", domain.WorkflowPayload{MissionID: "m1"}, orderKeyM1},
		{"workflow.mission_status_changed", domain.WorkflowPayload{MissionID: "m1", From: "draft", To: statusOpen}, orderKeyM1},
		{"workflow.task_done", domain.WorkflowPayload{TaskID: "t1", MissionID: "m1"}, orderKeyM1},
		{"workflow.unit_assigned", domain.WorkflowPayload{AssignmentID: "a1", MissionID: "m1"}, orderKeyM1},
		{"workflow.patient_unlinked", domain.WorkflowPayload{LinkID: "l1", PatientID: "p1", MissionID: "m1"}, orderKeyM1},
		{"workflow.last_unit_released", domain.WorkflowPayload{AssignmentID: "a3", MissionID: "m2"}, "mission:m2"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events %+v, want %d", len(got), got, len(want))
	}

	for i, w := range want {
		p, ok := got[i].Payload.(domain.WorkflowPayload)
		if got[i].Kind != w.kind || !ok || p.MissionID != w.payload.MissionID || p.From != w.payload.From ||
			p.To != w.payload.To || p.TaskID != w.payload.TaskID || p.AssignmentID != w.payload.AssignmentID ||
			p.LinkID != w.payload.LinkID || p.PatientID != w.payload.PatientID || got[i].OrderKey != w.order ||
			got[i].DedupKey != "" {
			t.Errorf("event %d = %+v, want %s %+v %s", i, got[i], w.kind, w.payload, w.order)
		}
	}
}

func TestWorkflowInboxEvents_SameStatus(t *testing.T) {
	t.Parallel()

	e := domain.AuditEntry{
		EntityType: domain.EntityMissions, EntityID: "m", Action: domain.AuditUpdate,
		Changes: map[string]domain.FieldChange{fieldStatus: {Old: statusOpen, New: statusOpen}},
	}
	if got := domain.WorkflowInboxEvents([]domain.AuditEntry{e}, domain.WorkflowChangeFacts{}); len(got) != 0 {
		t.Errorf("events %+v", got)
	}
}

func TestUnitStatusInboxEvent(t *testing.T) {
	t.Parallel()

	from, to := 3, 4
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	c := domain.UnitStatusChange{UnitID: "u1", Name: unitRTW1, From: &from, To: &to, At: at, ReceivedAt: at.Add(time.Second)}

	ev := domain.UnitStatusInboxEvent(c)
	if ev.Kind != "workflow.unit_status_changed" || ev.OrderKey != "unit:u1" {
		t.Errorf("event %+v", ev)
	}
	// Another instance receiving it later writes the same key.
	later := c

	later.ReceivedAt = at.Add(time.Minute)
	if again := domain.UnitStatusInboxEvent(later); again.DedupKey != ev.DedupKey || ev.DedupKey == "" {
		t.Errorf("dedup keys %q and %q", ev.DedupKey, again.DedupKey)
	}

	request := c

	request.Request = true
	if r := domain.UnitStatusInboxEvent(request); r.DedupKey == ev.DedupKey {
		t.Errorf("a request has the dedup key of a status: %q", r.DedupKey)
	}

	p, _ := ev.Payload.(domain.WorkflowPayload)
	if p.UnitStatus == nil || p.UnitStatus.Change().UnitID != "u1" || *p.UnitStatus.Change().To != 4 {
		t.Errorf("payload %+v", p)
	}
}

func TestTaskDueInboxEvent(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	ev := domain.TaskDueInboxEvent(domain.Task{ID: "t1", MissionID: "m1", ScheduledAt: &at})

	p, _ := ev.Payload.(domain.WorkflowPayload)
	if ev.Kind != "workflow.task_due" || ev.OrderKey != orderKeyM1 || p.TaskID != "t1" || !p.ScheduledAt.Equal(at) {
		t.Errorf("event %+v", ev)
	}

	moved := at.Add(time.Hour)
	if other := domain.TaskDueInboxEvent(domain.Task{ID: "t1", MissionID: "m1", ScheduledAt: &moved}); other.DedupKey == ev.DedupKey {
		t.Errorf("a new time has the same dedup key %q", ev.DedupKey)
	}
}

func TestWorkflowInboxKind(t *testing.T) {
	t.Parallel()

	if trigger, ok := domain.WorkflowTriggerOf(domain.WorkflowInboxKind("task_done")); !ok || trigger != "task_done" {
		t.Errorf("WorkflowTriggerOf = %q, %t", trigger, ok)
	}

	for _, kind := range []string{"workflow.", "other.task_done", ""} {
		if _, ok := domain.WorkflowTriggerOf(kind); ok {
			t.Errorf("WorkflowTriggerOf(%q) ok", kind)
		}
	}

	if !domain.InboxFailed.Valid() || domain.InboxStatus("x").Valid() {
		t.Error("InboxStatus.Valid")
	}
}

func TestWorkflowDepth(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if d := domain.WorkflowDepthFrom(ctx); d != 0 {
		t.Errorf("depth %d", d)
	}

	if d := domain.WorkflowDepthFrom(domain.WithWorkflowDepth(ctx, 3)); d != 3 {
		t.Errorf("depth %d", d)
	}
}

func TestInboxRunSteps(t *testing.T) {
	t.Parallel()

	steps := domain.InboxRunSteps([]domain.WorkflowStep{
		{Node: "trigger", Kind: "task_done", Port: "next"},
		{Node: "log", Kind: "add_log_entry", Port: "error", Err: errors.New("boom")},
	})
	if len(steps) != 2 || steps[0].Error != "" || steps[1].Error != "boom" || steps[1].Port != "error" {
		t.Errorf("steps %+v", steps)
	}
}
