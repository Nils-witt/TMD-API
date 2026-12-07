package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxWorkflowCascade is how many workflow runs may follow one another, each
// started by a change the one before made: beyond it, workflows starting
// each other in a loop are stopped.
const maxWorkflowCascade = 8

// WorkflowInboxHandler runs the workflows of the workflow events of the
// worker inbox (kinds starting with domain.InboxKindWorkflowPrefix). It
// loads the entities an event is about anew; an event whose entity is gone
// runs nothing. On the first claim of a row it records a run for every
// enabled workflow whose trigger matches; a row handled again (its worker
// stopped, or an admin retried it) runs those not yet succeeded. Each
// workflow acts through the use cases as the actor "workflow:<name>", its
// changes carrying the cascade depth, so workflows starting each other in a
// loop stop after maxWorkflowCascade runs.
type WorkflowInboxHandler struct {
	workflows WorkflowRepository
	store     InboxStore
	missions  MissionRepository
	tasks     TaskRepository
	units     MissionUnitRepository
	patients  PatientRepository
	lookup    UnitLookup
	svc       WorkflowServices
	log       *slog.Logger
	now       func() time.Time

	// succeeded and failed count the workflow runs, for RunCounts.
	succeeded, failed atomic.Int64
}

// RunCounts returns the workflow runs that succeeded and failed since the
// handler was created.
func (h *WorkflowInboxHandler) RunCounts() (succeeded, failed int64) {
	return h.succeeded.Load(), h.failed.Load()
}

// WorkflowInboxDeps are the dependencies of a WorkflowInboxHandler.
type WorkflowInboxDeps struct {
	// Workflows holds the workflows to run, Store the inbox runs.
	Workflows WorkflowRepository
	Store     InboxStore
	// Missions, Tasks, Units and Patients load the entities the events
	// are about.
	Missions MissionRepository
	Tasks    TaskRepository
	Units    MissionUnitRepository
	Patients PatientRepository
	// Lookup knows the units of the units server; nil without one.
	Lookup UnitLookup
	// Services are the use cases the workflows act through.
	Services WorkflowServices
	Log      *slog.Logger
}

var _ InboxHandler = (*WorkflowInboxHandler)(nil)

// NewWorkflowInboxHandler returns the handler of the workflow events.
func NewWorkflowInboxHandler(d WorkflowInboxDeps) *WorkflowInboxHandler {
	return &WorkflowInboxHandler{
		workflows: d.Workflows, store: d.Store, missions: d.Missions, tasks: d.Tasks, units: d.Units,
		patients: d.Patients, lookup: d.Lookup, svc: d.Services, log: d.Log, now: time.Now,
	}
}

// runAll runs the workflows of runs that have not succeeded yet, records
// each result and returns how many failed.
func (h *WorkflowInboxHandler) runAll(ctx context.Context, row domain.InboxRow, ev domain.WorkflowEvent,
	workflows []domain.Workflow, runs []domain.InboxRun,
) (int, error) {
	byID := make(map[string]*domain.Workflow, len(workflows))
	for i := range workflows {
		byID[workflows[i].ID] = &workflows[i]
	}

	failed := 0

	for _, run := range runs {
		if run.Status == domain.InboxRunSucceeded {
			continue
		}

		result := h.runOne(ctx, byID[run.Target], run.Target, ev, row)
		if err := h.store.FinishRun(ctx, row.ID, result); err != nil {
			return failed, err
		}

		if result.Status == domain.InboxRunFailed {
			failed++
			h.failed.Add(1)
		} else {
			h.succeeded.Add(1)
		}
	}

	return failed, nil
}

// Handle implements InboxHandler.
func (h *WorkflowInboxHandler) Handle(ctx context.Context, row domain.InboxRow) error {
	trigger, ok := domain.WorkflowTriggerOf(row.Kind)
	if !ok {
		return fmt.Errorf("%q is no workflow event", row.Kind)
	}

	var p domain.WorkflowPayload
	if err := json.Unmarshal(row.Payload, &p); err != nil {
		return fmt.Errorf("decoding the payload: %w", err)
	}

	ev, ok, err := h.eventOf(ctx, trigger, p)
	if err != nil || !ok {
		return err
	}

	workflows, err := h.enabled(ctx)
	if err != nil {
		return err
	}

	runs, err := h.store.Runs(ctx, row.ID)
	if err != nil {
		return err
	}

	if len(runs) == 0 {
		if runs, err = h.plan(ctx, row, ev, workflows); err != nil || len(runs) == 0 {
			return err
		}
	}

	failed, err := h.runAll(ctx, row, ev, workflows, runs)
	if err != nil {
		return err
	}

	if failed > 0 {
		return fmt.Errorf("%d of %d workflow runs failed", failed, len(runs))
	}

	return nil
}

// enabled returns the enabled workflows, compiled; an invalid one is
// logged and left out.
func (h *WorkflowInboxHandler) enabled(ctx context.Context) ([]domain.Workflow, error) {
	ws, err := h.workflows.ListEnabled(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading workflows: %w", err)
	}

	out := ws[:0]
	for _, w := range ws {
		if err := domain.CompileWorkflow(&w); err != nil {
			h.log.Error("workflows: invalid workflow", "workflow", w.ID, "name", w.Name, "error", err)
			continue
		}

		out = append(out, w)
	}

	return out, nil
}

// plan records a pending run of row for every workflow of workflows
// matching ev. A workflow linking a patient does not start itself again,
// and a change at the cascade limit starts none.
func (h *WorkflowInboxHandler) plan(ctx context.Context, row domain.InboxRow, ev domain.WorkflowEvent, workflows []domain.Workflow) ([]domain.InboxRun, error) {
	skip := ""
	if ev.Kind == domain.TriggerPatientLinked {
		skip, _ = strings.CutPrefix(row.Actor, WorkflowActorPrefix)
		if skip == row.Actor {
			skip = ""
		}
	}

	var targets []string

	for _, w := range workflows {
		if !w.Matches(ev) || (skip != "" && w.Name == skip) {
			continue
		}

		if row.Depth >= maxWorkflowCascade {
			h.log.Warn("workflows: stopped a cascade of workflows", "workflow", w.ID, "name", w.Name,
				"trigger", ev.Kind, "depth", row.Depth, "inbox_id", row.ID)

			continue
		}

		targets = append(targets, w.ID)
	}

	if err := h.store.PlanRuns(ctx, row.ID, targets); err != nil {
		return nil, err
	}

	runs := make([]domain.InboxRun, len(targets))
	for i, t := range targets {
		runs[i] = domain.InboxRun{Target: t, Status: domain.InboxRunPending}
	}

	return runs, nil
}

// runOne runs the workflow w (nil if it is no longer enabled; target is its
// id) on ev for row and returns the run's result.
func (h *WorkflowInboxHandler) runOne(ctx context.Context, w *domain.Workflow, target string, ev domain.WorkflowEvent, row domain.InboxRow) domain.InboxRun {
	started := h.now()
	result := domain.InboxRun{Target: target, StartedAt: &started}

	finish := func(err error) domain.InboxRun {
		finished := h.now()
		result.FinishedAt = &finished

		result.Status = domain.InboxRunSucceeded
		if err != nil {
			result.Status, result.Error = domain.InboxRunFailed, err.Error()
		}

		return result
	}
	if w == nil {
		return finish(errors.New("the workflow was deleted or disabled"))
	}

	depth := row.Depth + 1
	fx := &workflowEffects{svc: h.svc, name: w.Name}
	run := w.Run(domain.WithWorkflowDepth(ctx, depth), ev, fx, started)
	result.Steps = domain.InboxRunSteps(run.Steps)

	attrs := []any{"workflow", w.ID, "name", w.Name, "trigger", ev.Kind, "steps", len(run.Steps), "depth", depth, "inbox_id", row.ID}
	if ev.Mission != nil {
		attrs = append(attrs, "mission", ev.Mission.ID)
	}

	for _, s := range run.Steps {
		if s.Err != nil {
			attrs = append(attrs, "failed_"+s.Node, s.Err.Error())
		}
	}

	if run.Err != nil {
		h.log.Warn("workflows: run failed", append(attrs, "error", run.Err)...)
	} else {
		h.log.Info("workflows: ran", attrs...)
	}

	return finish(run.Err)
}

// eventOf returns the event of trigger with payload p, its entities loaded
// anew; ok is false if it is none, as an entity is gone or a due task no
// longer due.
func (h *WorkflowInboxHandler) eventOf(ctx context.Context, trigger string, p domain.WorkflowPayload) (domain.WorkflowEvent, bool, error) {
	switch trigger {
	case domain.TriggerMissionCreated, domain.TriggerMissionStatusChanged:
		m, err := h.missions.Get(ctx, p.MissionID)
		if err != nil {
			return goneOrFailed(err)
		}

		if trigger == domain.TriggerMissionCreated {
			return domain.MissionCreatedEvent(m), true, nil
		}

		return domain.MissionStatusEvent(m, p.From, p.To), true, nil
	case domain.TriggerTaskCreated, domain.TriggerTaskDone, domain.TriggerTaskUndone, domain.TriggerTaskDue:
		return h.taskEvent(ctx, trigger, p)
	case domain.TriggerUnitAssigned, domain.TriggerLastUnitReleased:
		a, err := h.units.Get(ctx, p.AssignmentID)
		if err != nil {
			return goneOrFailed(err)
		}

		m, err := h.missions.Get(ctx, a.MissionID)
		if err != nil {
			return goneOrFailed(err)
		}

		return domain.UnitAssignmentEvent(trigger, a, h.unit(a.UnitID), m), true, nil
	case domain.TriggerUnitStatusChanged:
		if p.UnitStatus == nil {
			return domain.WorkflowEvent{}, false, errors.New("the payload has no unit status")
		}

		return h.unitStatusEvent(ctx, p.UnitStatus.Change())
	case domain.TriggerPatientCreated, domain.TriggerPatientLinked, domain.TriggerPatientUnlinked:
		return h.patientEvent(ctx, trigger, p)
	default:
		return domain.WorkflowEvent{}, false, fmt.Errorf("unknown workflow trigger %q", trigger)
	}
}

// taskEvent returns the event of trigger about the task of p. A due task is
// skipped if it is done or archived, its time changed or its mission closed
// since.
func (h *WorkflowInboxHandler) taskEvent(ctx context.Context, trigger string, p domain.WorkflowPayload) (domain.WorkflowEvent, bool, error) {
	t, err := h.tasks.Get(ctx, p.TaskID)
	if err != nil {
		return goneOrFailed(err)
	}

	m, err := h.missions.Get(ctx, t.MissionID)
	if err != nil {
		return goneOrFailed(err)
	}

	if trigger == domain.TriggerTaskDue && (t.DoneAt != nil || t.ArchivedAt != nil || m.Status == domain.MissionClosed ||
		t.ScheduledAt == nil || p.ScheduledAt == nil || !t.ScheduledAt.Equal(*p.ScheduledAt)) {
		return noEvent()
	}

	return domain.TaskEvent(trigger, t, m), true, nil
}

// unitStatusEvent returns the event of the FMS status change c, with the
// mission the unit is assigned to now, if any.
func (h *WorkflowInboxHandler) unitStatusEvent(ctx context.Context, c domain.UnitStatusChange) (domain.WorkflowEvent, bool, error) {
	var (
		assignment *domain.MissionUnit
		mission    *domain.Mission
	)

	a, err := h.units.ActiveForUnit(ctx, c.UnitID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
	case err != nil:
		return domain.WorkflowEvent{}, false, fmt.Errorf("loading the assignment of unit %q: %w", c.UnitID, err)
	default:
		m, err := h.missions.Get(ctx, a.MissionID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return domain.WorkflowEvent{}, false, fmt.Errorf("loading the mission of unit %q: %w", c.UnitID, err)
		}

		if err == nil {
			assignment, mission = &a, &m
		}
	}

	return domain.UnitStatusEvent(c, h.unit(c.UnitID), assignment, mission), true, nil
}

// patientEvent returns the event of a patient link: a link made with its
// patient is a creation, a later one a link, a removed one an unlink unless
// the patient was deleted with it.
func (h *WorkflowInboxHandler) patientEvent(ctx context.Context, kind string, p domain.WorkflowPayload) (domain.WorkflowEvent, bool, error) {
	link, err := h.patients.Link(ctx, p.LinkID)
	if err != nil {
		return goneOrFailed(err)
	}
	// A deleted patient is gone: its links went with it.
	patient, err := h.patients.Get(ctx, link.PatientID)
	if err != nil {
		return goneOrFailed(err)
	}

	if kind == domain.TriggerPatientLinked && link.CreatedAt.Equal(patient.CreatedAt) {
		kind = domain.TriggerPatientCreated
	}

	m, err := h.missions.Get(ctx, link.MissionID)
	if err != nil {
		return goneOrFailed(err)
	}

	return domain.PatientEvent(kind, patient, m), true, nil
}

// noEvent is the result of an event source for an entry that is no event.
func noEvent() (domain.WorkflowEvent, bool, error) {
	return domain.WorkflowEvent{}, false, nil
}

// goneOrFailed is the result of loading an entity of an event that failed
// with err: no event if the entity is gone, else the error.
func goneOrFailed(err error) (domain.WorkflowEvent, bool, error) {
	if errors.Is(err, domain.ErrNotFound) {
		return noEvent()
	}

	return domain.WorkflowEvent{}, false, err
}

// unit returns the unit from the units server, nil without one or if it
// does not know it.
func (h *WorkflowInboxHandler) unit(id string) *domain.Unit {
	if h.lookup == nil {
		return nil
	}

	u, ok := h.lookup.Unit(id)
	if !ok {
		return nil
	}

	return &u
}
