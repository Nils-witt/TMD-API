package domain

import "time"

// Task limits.
const (
	MaxTaskNameLength        = 200
	MaxTaskDescriptionLength = 5000
)

// Task is something to be done within a mission. Tasks are never deleted;
// archiving hides a task and can be undone.
type Task struct {
	ID          string
	MissionID   string
	Name        string
	Description string
	// ScheduledAt is nil for a task without a scheduled time.
	ScheduledAt *time.Time
	// DoneAt and DoneBy are nil and empty while the task is not done.
	DoneAt *time.Time
	DoneBy string
	// ArchivedAt and ArchivedBy are nil and empty while the task is active.
	ArchivedAt *time.Time
	ArchivedBy string
	// Action is what executing the task does, nil for a plain task. Only
	// workflows set it, when creating the task; it never changes. Read
	// from the repository, it lacks its secret values.
	Action TaskAction
	// ActionRun is the last run of Action, nil if it never ran.
	ActionRun *TaskActionRun
	Meta
}

// ActionExecuted reports whether the task's action ran successfully: the
// task is then done for good.
func (t Task) ActionExecuted() bool {
	return t.ActionRun != nil && t.ActionRun.Status == TaskActionSucceeded
}

// TaskFilter selects tasks of a mission.
type TaskFilter struct {
	// MissionID is required.
	MissionID string
	Page
}
