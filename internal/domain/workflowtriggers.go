package domain

import (
	"fmt"
	"slices"
	"time"
)

// The trigger kinds.
const (
	// TriggerMissionCreated starts a workflow when a mission is created.
	TriggerMissionCreated = "mission_created"
	// TriggerMissionStatusChanged starts a workflow when a mission's status
	// changes.
	TriggerMissionStatusChanged = "mission_status_changed"
	// TriggerTaskCreated starts a workflow when a task is created.
	TriggerTaskCreated = "task_created"
	// TriggerTaskDone and TriggerTaskUndone start a workflow when a task is
	// marked done, or not done again.
	TriggerTaskDone   = "task_done"
	TriggerTaskUndone = "task_undone"
	// TriggerTaskDue starts a workflow when the scheduled time of a task
	// comes while it is neither done nor archived and its mission is not
	// closed.
	TriggerTaskDue = "task_due"
)

// WorkflowEvent is what happened that may start a workflow.
type WorkflowEvent struct {
	// Kind is the trigger kind the event is.
	Kind string
	// Mission is the mission the event is about: the one created, whose
	// status changed, the task's, or the unit's.
	Mission *Mission
	// Task is the task created, marked done or not done, or due, for the
	// task triggers.
	Task *Task
	// FromMission and ToMission are the mission's status before and after
	// the change, for TriggerMissionStatusChanged.
	FromMission, ToMission MissionStatus
	// Unit is the unit the event is about, for the unit triggers; Assignment
	// its assignment to Mission, nil for TriggerUnitStatusChanged while the
	// unit is on no mission (Mission is nil then too).
	Unit       *Unit
	Assignment *MissionUnit
	// FromUnit and ToUnit are the unit's FMS status before and after the
	// change (nil = unknown), reported at UnitAt, for
	// TriggerUnitStatusChanged.
	FromUnit, ToUnit *int
	UnitAt           time.Time
	// UnitRequest marks a report of a request code (0, 5, 9) as ToUnit,
	// for TriggerUnitStatusChanged: the unit's status stays FromUnit.
	UnitRequest bool
	// Patient is the patient the event is about, for the patient triggers;
	// Mission is the mission it was linked to or unlinked from.
	Patient *Patient
}

// MissionCreatedEvent returns the creation of m.
func MissionCreatedEvent(m Mission) WorkflowEvent {
	return WorkflowEvent{Kind: TriggerMissionCreated, Mission: &m}
}

// MissionStatusEvent returns the change of m's status from the status from
// to the status to.
func MissionStatusEvent(m Mission, from, to MissionStatus) WorkflowEvent {
	return WorkflowEvent{Kind: TriggerMissionStatusChanged, Mission: &m, FromMission: from, ToMission: to}
}

// TaskEvent returns the event of kind (one of the task triggers) about t of
// mission.
func TaskEvent(kind string, t Task, mission Mission) WorkflowEvent {
	return WorkflowEvent{Kind: kind, Task: &t, Mission: &mission}
}

// MissionCreatedTrigger starts a workflow when a mission is created.
type MissionCreatedTrigger struct{}

// Kind implements WorkflowNode.
func (*MissionCreatedTrigger) Kind() string { return TriggerMissionCreated }

// Validate implements WorkflowNode.
func (*MissionCreatedTrigger) Validate() error { return nil }

// Matches implements WorkflowTrigger.
func (*MissionCreatedTrigger) Matches(ev WorkflowEvent) bool {
	return ev.Kind == TriggerMissionCreated && ev.Mission != nil
}

// Seed implements WorkflowTrigger.
func (*MissionCreatedTrigger) Seed(ev WorkflowEvent) map[string]any {
	return map[string]any{ctxKeyMission: MissionContext(*ev.Mission)}
}

// MissionStatusChangedTrigger starts a workflow when a mission's status
// changes from one of FromStatuses to one of ToStatuses; any status if
// either is empty.
type MissionStatusChangedTrigger struct {
	FromStatuses []MissionStatus `json:"from_statuses"`
	ToStatuses   []MissionStatus `json:"to_statuses"`
}

// Kind implements WorkflowNode.
func (*MissionStatusChangedTrigger) Kind() string { return TriggerMissionStatusChanged }

// Validate implements WorkflowNode.
func (t *MissionStatusChangedTrigger) Validate() error {
	t.FromStatuses = normalizeStatuses(t.FromStatuses)
	t.ToStatuses = normalizeStatuses(t.ToStatuses)

	return validateMissionStatuses(slices.Concat(t.FromStatuses, t.ToStatuses))
}

// Matches implements WorkflowTrigger.
func (t *MissionStatusChangedTrigger) Matches(ev WorkflowEvent) bool {
	return ev.Kind == TriggerMissionStatusChanged && ev.Mission != nil && ev.FromMission != ev.ToMission &&
		(len(t.FromStatuses) == 0 || slices.Contains(t.FromStatuses, ev.FromMission)) &&
		(len(t.ToStatuses) == 0 || slices.Contains(t.ToStatuses, ev.ToMission))
}

// Seed implements WorkflowTrigger.
func (*MissionStatusChangedTrigger) Seed(ev WorkflowEvent) map[string]any {
	return map[string]any{
		ctxKeyMission: MissionContext(*ev.Mission),
		"from":        string(ev.FromMission), "to": string(ev.ToMission),
	}
}

// TaskTrigger starts a workflow on an event of its kind about a task.
type TaskTrigger struct {
	kind string
}

// Kind implements WorkflowNode.
func (t *TaskTrigger) Kind() string { return t.kind }

// Validate implements WorkflowNode.
func (*TaskTrigger) Validate() error { return nil }

// Matches implements WorkflowTrigger.
func (t *TaskTrigger) Matches(ev WorkflowEvent) bool {
	return ev.Kind == t.kind && ev.Task != nil && ev.Mission != nil
}

// Seed implements WorkflowTrigger.
func (*TaskTrigger) Seed(ev WorkflowEvent) map[string]any {
	return map[string]any{ctxKeyTask: TaskContext(*ev.Task), ctxKeyMission: MissionContext(*ev.Mission)}
}

// ctxKeyTask is where an event's task is put in the context.
const ctxKeyTask = "task"

// taskContextPaths are the paths of the values in a task as put into a
// workflow context.
var taskContextPaths = []string{
	ctxKeyID, ctxKeyMissionID, ctxKeyName, ctxKeyDescription, "scheduled_at", "done", "done_at", "done_by",
	"archived", ctxKeyCreatedBy, ctxKeyCreatedAt,
}

// TaskContext returns t as a value of a workflow context; times are RFC
// 3339, null if not set.
func TaskContext(t Task) map[string]any {
	optional := func(at *time.Time) any {
		if at == nil {
			return nil
		}

		return formatContextTime(*at)
	}

	return map[string]any{
		ctxKeyID: t.ID, ctxKeyMissionID: t.MissionID, ctxKeyName: t.Name, ctxKeyDescription: t.Description,
		"scheduled_at": optional(t.ScheduledAt), "done": t.DoneAt != nil, "done_at": optional(t.DoneAt),
		"done_by": t.DoneBy, "archived": t.ArchivedAt != nil,
		ctxKeyCreatedBy: t.CreatedBy, ctxKeyCreatedAt: formatContextTime(t.CreatedAt),
	}
}

func validateMissionStatuses(statuses []MissionStatus) error {
	for _, s := range statuses {
		if !s.Valid() {
			return fmt.Errorf("unknown mission status %q", s)
		}
	}

	return nil
}

// normalizeStatuses returns statuses sorted and without duplicates.
func normalizeStatuses(statuses []MissionStatus) []MissionStatus {
	statuses = slices.Clone(statuses)
	slices.Sort(statuses)

	return slices.Compact(statuses)
}

// The context paths seeded with an event's entities.
var (
	missionSeeds = prefixPaths("trigger.mission", missionContextPaths)
	taskSeeds    = prefixPaths("trigger.task", taskContextPaths)
)

// anyStatusHelp tells that no status given is any status.
const anyStatusHelp = "None: any status."

var workflowTriggerTypes = withPorts(WorkflowCategoryTrigger,
	WorkflowNodeType{
		Kind: TriggerMissionCreated, Label: "Mission created",
		Description: "A mission is created.",
		Seeds:       missionSeeds,
		decode:      decodeNode(func() *MissionCreatedTrigger { return &MissionCreatedTrigger{} }),
	},
	WorkflowNodeType{
		Kind: TriggerMissionStatusChanged, Label: "Mission status changed",
		Description: "A mission changes its status.",
		Params: []WorkflowParamSpec{
			{Name: "from_statuses", Label: "From statuses", Type: ParamMissionStatuses, Help: anyStatusHelp},
			{Name: "to_statuses", Label: "To statuses", Type: ParamMissionStatuses, Help: anyStatusHelp},
		},
		Seeds:  slices.Concat(missionSeeds, []string{"trigger.from", "trigger.to"}),
		decode: decodeNode(func() *MissionStatusChangedTrigger { return &MissionStatusChangedTrigger{} }),
	},
)

func taskTriggerType(kind, label, description string) WorkflowNodeType {
	return WorkflowNodeType{
		Kind: kind, Label: label, Description: description,
		Seeds:  slices.Concat(taskSeeds, missionSeeds),
		decode: decodeNode(func() *TaskTrigger { return &TaskTrigger{kind: kind} }),
	}
}

var workflowTaskTriggerTypes = withPorts(WorkflowCategoryTrigger,
	taskTriggerType(TriggerTaskCreated, "Task created", "A task is created in a mission."),
	taskTriggerType(TriggerTaskDone, "Task done", "A task is marked done."),
	taskTriggerType(TriggerTaskUndone, "Task not done", "A task marked done is marked not done again."),
	taskTriggerType(TriggerTaskDue, "Task due", "The scheduled time of a task comes while it is neither done nor archived "+
		"and its mission is not closed. A time already past when it is set, or that passes while the API is not "+
		"running, is skipped; a changed time is due again."),
)

// errWorkflowParam returns an error for the parameter name of a node.
func errWorkflowParam(name string, err error) error {
	return fmt.Errorf("%s: %w", name, err)
}
