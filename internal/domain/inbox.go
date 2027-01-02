package domain

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// The worker inbox holds what happened for the workers to handle: each
// change that may start workflows is written to it in the transaction that
// makes the change, handed to a worker by its id, and deleted once handled.

// InboxStatus is where a row of the worker inbox is.
type InboxStatus string

// The inbox statuses.
const (
	// InboxPending is a row no worker handles yet.
	InboxPending InboxStatus = "pending"
	// InboxClaimed is a row a worker handles until its claim expires.
	InboxClaimed InboxStatus = "claimed"
	// InboxFailed is a row whose handling failed: it is kept, not retried,
	// until an admin retries or dismisses it or it expires.
	InboxFailed InboxStatus = "failed"
)

// Valid reports whether s is one of the inbox statuses.
func (s InboxStatus) Valid() bool {
	switch s {
	case InboxPending, InboxClaimed, InboxFailed:
		return true
	default:
		return false
	}
}

// InboxRunStatus is where one run of a row (a workflow it started) is.
type InboxRunStatus string

// The run statuses.
const (
	InboxRunPending   InboxRunStatus = "pending"
	InboxRunSucceeded InboxRunStatus = "succeeded"
	InboxRunFailed    InboxRunStatus = "failed"
)

// InboxEvent is something that happened, as written to the inbox.
type InboxEvent struct {
	// Kind tells the workers how to handle it, e.g. "workflow.task_done".
	Kind string
	// Payload is what the handler needs, stored as JSON.
	Payload any
	// OrderKey, if set, makes the rows with the same key run one after
	// the other, oldest first.
	OrderKey string
	// DedupKey, if set, makes a second event with the same key a no-op.
	DedupKey string
}

// InboxRow is a row of the worker inbox.
type InboxRow struct {
	ID   string
	Kind string
	// Payload is the event's payload as JSON.
	Payload []byte
	// Actor is who made the change the row records.
	Actor string
	// Depth is the workflow cascade depth of the change: 0 for a change
	// made by a user, n for one made by a workflow run at depth n.
	Depth        int
	OrderKey     string
	Status       InboxStatus
	ClaimedBy    string
	ClaimedUntil *time.Time
	// Attempts counts the claims.
	Attempts  int
	CreatedAt time.Time
	FailedAt  *time.Time
	// Error is why the row failed.
	Error string
	// Runs are the row's runs; only filled where documented.
	Runs []InboxRun
}

// InboxRun is a run of a row: one workflow it started.
type InboxRun struct {
	// Target is what ran: the workflow's id.
	Target string
	// TargetName names the target (the workflow's name) where the row is
	// read for display; empty if unknown.
	TargetName string
	Status     InboxRunStatus
	Steps      []InboxRunStep
	Error      string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// InboxRunStep is a node a run went through, as recorded.
type InboxRunStep struct {
	Node  string `json:"node"`
	Kind  string `json:"kind"`
	Port  string `json:"port,omitempty"`
	Error string `json:"error,omitempty"`
}

// InboxRunSteps returns the steps of a workflow run as recorded.
func InboxRunSteps(steps []WorkflowStep) []InboxRunStep {
	out := make([]InboxRunStep, len(steps))
	for i, s := range steps {
		out[i] = InboxRunStep{Node: s.Node, Kind: s.Kind, Port: s.Port}
		if s.Err != nil {
			out[i].Error = s.Err.Error()
		}
	}

	return out
}

// InboxStats sums up the worker inbox.
type InboxStats struct {
	Pending, Claimed, Failed int64
	// OldestOutstanding is when the oldest row neither handled nor failed
	// was written; nil if there is none.
	OldestOutstanding *time.Time
}

// InboxFilter selects inbox rows, newest first.
type InboxFilter struct {
	// Status and Kind, if set, select the rows with that status or kind.
	Status InboxStatus
	Kind   string
	Page
}

// InboxKindWorkflowPrefix starts the kind of every event that starts
// workflows, followed by the trigger kind.
const InboxKindWorkflowPrefix = "workflow."

// WorkflowInboxKind returns the inbox kind of the workflow trigger kind
// trigger.
func WorkflowInboxKind(trigger string) string { return InboxKindWorkflowPrefix + trigger }

// WorkflowTriggerOf returns the workflow trigger kind of the inbox kind
// kind; ok is false if it is no workflow kind.
func WorkflowTriggerOf(kind string) (trigger string, ok bool) {
	trigger, ok = strings.CutPrefix(kind, InboxKindWorkflowPrefix)
	return trigger, ok && trigger != ""
}

// WorkflowPayload is the payload of a workflow event: the ids of the
// entities it is about, which the worker loads anew, and what changed.
type WorkflowPayload struct {
	MissionID string `json:"mission_id,omitempty"`
	// From and To are the mission's status before and after, for
	// TriggerMissionStatusChanged.
	From MissionStatus `json:"from,omitempty"`
	To   MissionStatus `json:"to,omitempty"`
	// TaskID is the task, for the task triggers; ScheduledAt the time it
	// became due, for TriggerTaskDue.
	TaskID      string     `json:"task_id,omitempty"`
	ScheduledAt *time.Time `json:"scheduled_at,omitempty"`
	// AssignmentID is the unit's assignment, for TriggerUnitAssigned and
	// TriggerLastUnitReleased.
	AssignmentID string `json:"assignment_id,omitempty"`
	// LinkID and PatientID are the patient's link to MissionID and the
	// patient, for the patient triggers.
	LinkID    string `json:"link_id,omitempty"`
	PatientID string `json:"patient_id,omitempty"`
	// UnitStatus is the FMS status change, for TriggerUnitStatusChanged.
	UnitStatus *WorkflowUnitStatus `json:"unit_status,omitempty"`
}

// WorkflowUnitStatus is an FMS status change (UnitStatusChange) in a
// payload.
type WorkflowUnitStatus struct {
	UnitID     string    `json:"unit_id"`
	Name       string    `json:"name,omitempty"`
	CallSign   string    `json:"call_sign,omitempty"`
	From       *int      `json:"from,omitempty"`
	To         *int      `json:"to,omitempty"`
	At         time.Time `json:"at"`
	ReceivedAt time.Time `json:"received_at"`
	Request    bool      `json:"request,omitempty"`
}

// Change returns s as a UnitStatusChange.
func (s WorkflowUnitStatus) Change() UnitStatusChange {
	return UnitStatusChange(s)
}

// MissionOrderKey and UnitOrderKey are the order keys of the events about a
// mission and about a unit's FMS status.
func MissionOrderKey(missionID string) string { return "mission:" + missionID }

// UnitOrderKey is the order key of the FMS status changes of a unit.
func UnitOrderKey(unitID string) string { return "unit:" + unitID }

// workflowInboxEvent returns the event of trigger with payload p about the
// mission missionID (none if empty).
func workflowInboxEvent(trigger string, p WorkflowPayload, missionID string) InboxEvent {
	ev := InboxEvent{Kind: WorkflowInboxKind(trigger), Payload: p}
	if missionID != "" {
		ev.OrderKey = MissionOrderKey(missionID)
	}

	return ev
}

// UnitStatusInboxEvent returns the event of the FMS status change c. Every
// instance of the API following the units server sees the change; its dedup
// key, made of what the units server reported, makes them write one row.
func UnitStatusInboxEvent(c UnitStatusChange) InboxEvent {
	s := WorkflowUnitStatus(c)
	s.At, s.ReceivedAt = c.At.UTC(), c.ReceivedAt.UTC()

	to := "-"
	if c.To != nil {
		to = strconv.Itoa(*c.To)
	}

	kind := "status"
	if c.Request {
		kind = "request"
	}

	return InboxEvent{
		Kind:     WorkflowInboxKind(TriggerUnitStatusChanged),
		Payload:  WorkflowPayload{UnitStatus: &s},
		OrderKey: UnitOrderKey(c.UnitID),
		DedupKey: "fms:" + c.UnitID + ":" + kind + ":" + to + ":" + strconv.FormatInt(c.At.UnixNano(), 10),
	}
}

// TaskDueInboxEvent returns the event of t becoming due at its scheduled
// time. A task is due once per scheduled time: its dedup key holds the time.
func TaskDueInboxEvent(t Task) InboxEvent {
	p := WorkflowPayload{TaskID: t.ID, MissionID: t.MissionID}
	if t.ScheduledAt != nil {
		at := t.ScheduledAt.UTC()
		p.ScheduledAt = &at
	}

	ev := workflowInboxEvent(TriggerTaskDue, p, t.MissionID)
	if p.ScheduledAt != nil {
		ev.DedupKey = "due:" + t.ID + ":" + strconv.FormatInt(p.ScheduledAt.UnixMilli(), 10)
	}

	return ev
}

// WorkflowChangeEntities are the entity types whose changes start
// workflows.
var WorkflowChangeEntities = []EntityType{EntityMissions, EntityTasks, EntityMissionUnits, EntityPatientMissions}

// WorkflowChangeFacts is what the events of a transaction's changes need
// besides its audit entries, read in the same transaction.
type WorkflowChangeFacts struct {
	// Missions maps the id of each task, unit assignment and patient link
	// changed to its mission.
	Missions map[string]string
	// Patients maps the id of each patient link changed to its patient.
	Patients map[string]string
	// Staffed holds the missions with an active unit after the changes.
	Staffed map[string]bool
}

// WorkflowInboxEvents returns the events of the audit entries of one
// transaction, oldest first: missions created or their status changed,
// tasks created, done or not done, units assigned, patients linked or
// unlinked, and a mission left without units. Of the units of a mission
// released together (as closing it does) only the last one released is an
// event, and only if no unit is left on the mission.
func WorkflowInboxEvents(entries []AuditEntry, facts WorkflowChangeFacts) []InboxEvent {
	var (
		out      []InboxEvent
		released unitReleases
	)

	for _, e := range entries {
		switch e.EntityType {
		case EntityMissions:
			if ev, ok := missionInboxEvent(e); ok {
				out = append(out, ev)
			}
		case EntityTasks:
			if kind := TaskTriggerOf(e); kind != "" {
				mission := facts.Missions[e.EntityID]
				out = append(out, workflowInboxEvent(kind, WorkflowPayload{TaskID: e.EntityID, MissionID: mission}, mission))
			}
		case EntityMissionUnits:
			mission := facts.Missions[e.EntityID]
			switch MissionUnitTriggerOf(e) {
			case TriggerUnitAssigned:
				out = append(out, workflowInboxEvent(TriggerUnitAssigned,
					WorkflowPayload{AssignmentID: e.EntityID, MissionID: mission}, mission))
			case TriggerLastUnitReleased:
				released.add(mission, e.EntityID)
			}
		case EntityScreens, EntityAPITokens, EntityMCPTokens: // start no workflow
		case EntityPatientMissions:
			if kind := PatientLinkTriggerOf(e); kind != "" {
				mission := facts.Missions[e.EntityID]
				out = append(out, workflowInboxEvent(kind, WorkflowPayload{
					LinkID: e.EntityID, PatientID: facts.Patients[e.EntityID], MissionID: mission,
				}, mission))
			}
		}
	}

	return append(out, released.events(facts)...)
}

// unitReleases collects the assignments released in one transaction: the
// one released last of each mission, in the order the missions first had
// one released.
type unitReleases struct {
	last     map[string]string
	missions []string
}

// events returns an event for each mission left without units.
func (r *unitReleases) events(facts WorkflowChangeFacts) []InboxEvent {
	var out []InboxEvent

	for _, mission := range r.missions {
		if !facts.Staffed[mission] {
			out = append(out, workflowInboxEvent(TriggerLastUnitReleased,
				WorkflowPayload{AssignmentID: r.last[mission], MissionID: mission}, mission))
		}
	}

	return out
}

func (r *unitReleases) add(mission, assignmentID string) {
	if r.last == nil {
		r.last = map[string]string{}
	}

	last, seen := r.last[mission]
	if !seen {
		r.missions = append(r.missions, mission)
	}
	// UUIDv7 ids sort in the order they were made.
	if assignmentID > last {
		r.last[mission] = assignmentID
	}
}

// missionInboxEvent returns the event of a mission's audit entry; ok is
// false if it is none.
func missionInboxEvent(e AuditEntry) (InboxEvent, bool) {
	kind := MissionTriggerOf(e)
	if kind == "" {
		return InboxEvent{}, false
	}

	p := WorkflowPayload{MissionID: e.EntityID}
	if kind == TriggerMissionStatusChanged {
		p.From, p.To = MissionStatusChangeOf(e)
		if p.From == p.To {
			return InboxEvent{}, false
		}
	}

	return workflowInboxEvent(kind, p, e.EntityID), true
}

type workflowDepthKey struct{}

// WithWorkflowDepth returns a copy of ctx whose changes are made by a
// workflow run at the cascade depth depth: the inbox rows they write carry
// it, so workflows starting each other in a loop can be stopped.
func WithWorkflowDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, workflowDepthKey{}, depth)
}

// WorkflowDepthFrom returns the cascade depth stored by WithWorkflowDepth,
// 0 if none.
func WorkflowDepthFrom(ctx context.Context) int {
	d, _ := ctx.Value(workflowDepthKey{}).(int)
	return d
}
