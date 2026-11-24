package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

const (
	// maxWorkflowCascade is how many workflow runs may follow one another,
	// each started by a change the one before made: beyond it, workflows
	// starting each other in a loop are stopped.
	maxWorkflowCascade = 8
	// workflowCauseTTL is how long a change a workflow made is remembered as
	// the cause of the audit entry it leaves.
	workflowCauseTTL = 5 * time.Minute
	// defaultWorkflowSettle is how old an audit entry must be before the
	// engine reads it (see WorkflowEngine).
	defaultWorkflowSettle = 2 * time.Second
	// workflowAuditBatch is how many audit entries the engine reads at once.
	workflowAuditBatch = 500
	// workflowRetry is how long the engine waits after a failed read.
	workflowRetry = 10 * time.Second
	// workflowDueCatchUp is how far back the engine, when it starts, handles
	// the tasks that became due while no instance ran it: enough to cover
	// another instance taking over, not a cluster that was down.
	workflowDueCatchUp = time.Minute
)

// workflowEntityTypes are the tables whose changes start workflows.
var workflowEntityTypes = []domain.EntityType{
	domain.EntityMissions, domain.EntityTasks, domain.EntityMissionUnits, domain.EntityPatientMissions,
}

// startsWorkflows reports whether a change of the entity type changeType, as
// the change feed names it, may start workflows.
func startsWorkflows(changeType string) bool {
	return slices.Contains(workflowEntityTypes, domain.EntityType(changeType))
}

// causeKey is the key of an entity's change in the engine's cause state.
func causeKey(entity domain.EntityType, id string) string {
	return string(entity) + "/" + id
}

// workflowUnitPage is how many assignments of a mission the engine reads at
// once, to tell whether a release was the last.
const workflowUnitPage = 500

// WorkflowUnitFeed is the units server's feed the engine learns of FMS status
// changes from (UnitFeed).
type WorkflowUnitFeed interface {
	UnitLookup
	SubscribeStatusChanges() *UnitStatusSubscription
}

// WorkflowEngine runs the workflows. It turns the changes of missions, tasks
// and the assignments of units, read from the audit log, into events (see
// domain.WorkflowEvent): a mission created or its status changed, a task
// created, marked done or not done, a unit assigned or the last one of a
// mission released. A task's scheduled time coming is an event too, and so is
// an FMS status change the units feed (SetUnitFeed) records while the engine
// runs: those are in memory only, so changes while no instance runs it are
// missed. Every enabled
// workflow whose trigger matches an event runs (see domain.Workflow.Run),
// acting through the use cases as the actor "workflow:<name>".
//
// The engine keeps its place in the audit log (WorkflowEngineStore.Cursor),
// so a restart neither misses nor repeats a change; on its first start it
// begins at the newest entry, so the past triggers nothing. Entries are read
// in id order once they are settle old: ids are taken when a row is written,
// not when its transaction commits, so a younger entry may still appear
// below an older one. The data of an event is read when it is handled, not
// as it was at the change.
//
// A run whose action fails is logged, not retried. Workflows starting each
// other in a loop stop after maxWorkflowCascade runs.
//
// In a cluster one instance at a time runs the engine (see RunExclusive). The
// cursor only moves from where it was read (AdvanceCursor), and the cascade
// depths and the due time handled are kept in WorkflowEngineState, so the
// instance taking over carries on where the one before stopped.
type WorkflowEngine struct {
	workflows WorkflowRepository
	store     WorkflowEngineStore
	missions  MissionRepository
	tasks     TaskRepository
	units     MissionUnitRepository
	patients  PatientRepository
	feed      WorkflowUnitFeed
	svc       WorkflowServices
	state     WorkflowEngineState
	changes   *ChangeFeed
	log       *slog.Logger
	now       func() time.Time
	settle    time.Duration

	// cursor is the last audit entry handled, as read from or written to
	// the store; empty until read.
	cursor string
	// dueChecked is the time up to which due tasks were handled; zero until
	// read from state.
	dueChecked time.Time
	// sources turn audit entries into events, by entity type.
	sources map[domain.EntityType]eventSource
}

// WorkflowEngineDeps are the dependencies of a WorkflowEngine.
type WorkflowEngineDeps struct {
	// Workflows holds the workflows to run, Store the engine's place in the
	// audit log.
	Workflows WorkflowRepository
	Store     WorkflowEngineStore
	// Missions, Tasks and Units load the entities the events are about.
	Missions MissionRepository
	Tasks    TaskRepository
	Units    MissionUnitRepository
	// Services are the use cases the workflows act through.
	Services WorkflowServices
	// State is the state the instances running the engine share.
	State WorkflowEngineState
	// Changes tells the engine that entities changed.
	Changes *ChangeFeed
	Log     *slog.Logger
}

// NewWorkflowEngine returns the engine running the workflows of d.Workflows,
// learning of changes from d.Changes, sharing its state through d.State and
// acting through d.Services.
func NewWorkflowEngine(d WorkflowEngineDeps) *WorkflowEngine {
	e := &WorkflowEngine{
		workflows: d.Workflows, store: d.Store, missions: d.Missions, tasks: d.Tasks, units: d.Units, svc: d.Services,
		state: d.State, changes: d.Changes, log: d.Log, now: time.Now, settle: defaultWorkflowSettle,
	}
	e.sources = e.eventSources()
	return e
}

// SetUnitFeed makes the engine run the workflows started by FMS status
// changes of feed's units. Without it, none are. It is meant for setup,
// before Run.
func (e *WorkflowEngine) SetUnitFeed(feed WorkflowUnitFeed) {
	e.feed = feed
}

// SetPatients makes the engine run the workflows started by patients being
// created, linked and unlinked. Without it, none are. It is meant for setup,
// before Run.
func (e *WorkflowEngine) SetPatients(patients PatientRepository) {
	e.patients = patients
}

// SetClock replaces the engine's clock and how old an audit entry must be
// before it is read. It is meant for tests, before Run.
func (e *WorkflowEngine) SetClock(now func() time.Time, settle time.Duration) {
	e.now, e.settle = now, settle
}

// Run runs the workflows until ctx is done. It is meant to run in its own
// goroutine, by one instance of a cluster at a time.
func (e *WorkflowEngine) Run(ctx context.Context) {
	sub := e.changes.Subscribe()
	defer sub.Close()
	// Nil without a feed, which never delivers.
	var unitChanges <-chan domain.UnitStatusChange
	if e.feed != nil {
		us := e.feed.SubscribeStatusChanges()
		defer us.Close()
		unitChanges = us.C()
	}

	// Another instance may have run the engine since: read its place anew.
	e.cursor, e.dueChecked = "", time.Time{}
	// The first scan catches up with the changes made while it was not
	// running.
	scan := time.NewTimer(0)
	defer scan.Stop()
	due := time.NewTimer(0)
	defer due.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Ready():
			types, resync := sub.Take()
			if resync || slices.ContainsFunc(types, startsWorkflows) {
				// Many changes in a row are read in one scan, once settled.
				scan.Reset(e.settle)
			}
		case <-scan.C:
			if err := e.Scan(ctx); err != nil {
				e.log.Error("workflows: reading changes", "error", err)
				scan.Reset(workflowRetry)
				continue
			}
			// Task changes move the next due time.
			due.Reset(0)
		case c := <-unitChanges:
			// Not retried: the change is gone from the feed's stream.
			if err := e.HandleUnitStatus(ctx, c); err != nil {
				e.log.Error("workflows: handling a unit status change", "unit", c.UnitID, "error", err)
			}
		case <-due.C:
			next, err := e.HandleDue(ctx)
			if err != nil {
				e.log.Error("workflows: reading due tasks", "error", err)
				due.Reset(workflowRetry)
				continue
			}
			if next != nil {
				due.Reset(max(0, next.Sub(e.now())))
			}
		}
	}
}

// Scan handles the audit entries since the cursor that are settled, and
// moves the cursor past them.
func (e *WorkflowEngine) Scan(ctx context.Context) error {
	if e.cursor == "" {
		cursor, err := e.store.Cursor(ctx)
		if err != nil {
			return err
		}
		if cursor == "" {
			if cursor, err = e.store.LatestAuditID(ctx); err != nil {
				return err
			}
			if cursor == "" {
				cursor = uuidAt(time.Unix(0, 0))
			}
			if cursor, err = e.store.InitCursor(ctx, cursor); err != nil {
				return err
			}
		}
		e.cursor = cursor
	}

	before := uuidAt(e.now().Add(-e.settle))
	runner := e.newRunner()
	for {
		entries, err := e.store.AuditAfter(ctx, e.cursor, before, workflowEntityTypes, workflowAuditBatch)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		for _, entry := range entries {
			if err := e.handleEntry(ctx, runner, entry); err != nil {
				return err
			}
		}
		next := entries[len(entries)-1].ID
		if err := e.store.AdvanceCursor(ctx, e.cursor, next); err != nil {
			// Read the cursor anew on the next scan.
			e.cursor = ""
			return err
		}
		e.cursor = next
		if len(entries) < workflowAuditBatch {
			return nil
		}
	}
}

// HandleDue handles the tasks that became due since the last call and
// returns when the next one becomes due, nil if none will.
func (e *WorkflowEngine) HandleDue(ctx context.Context) (*time.Time, error) {
	now := e.now()
	if e.dueChecked.IsZero() {
		// Carry on where the instance before stopped, but skip the times
		// that passed while no instance ran the engine.
		checked, ok, err := e.state.DueChecked(ctx)
		if err != nil {
			return nil, fmt.Errorf("reading the due time handled: %w", err)
		}
		if from := now.Add(-workflowDueCatchUp); !ok || checked.Before(from) {
			checked = from
		}
		e.dueChecked = checked
	}
	tasks, err := e.store.DueTasks(ctx, e.dueChecked, now)
	if err != nil {
		return nil, err
	}
	runner := e.newRunner()
	for _, t := range tasks {
		m, err := e.missions.Get(ctx, t.MissionID)
		if err != nil {
			e.log.Warn("workflows: loading the mission of a due task", "task", t.ID, "error", err)
			continue
		}
		if err := runner.run(ctx, domain.TaskEvent(domain.TriggerTaskDue, t, m), 0); err != nil {
			return nil, err
		}
	}
	e.dueChecked = now
	if err := e.state.SetDueChecked(ctx, now); err != nil {
		return nil, fmt.Errorf("recording the due time handled: %w", err)
	}
	return e.store.NextDue(ctx, now)
}

// HandleUnitStatus runs the workflows matching the FMS status change c,
// with the mission the unit is assigned to now, if any.
func (e *WorkflowEngine) HandleUnitStatus(ctx context.Context, c domain.UnitStatusChange) error {
	var unit *domain.Unit
	if e.feed != nil {
		if u, ok := e.feed.Unit(c.UnitID); ok {
			unit = &u
		}
	}
	var assignment *domain.MissionUnit
	var mission *domain.Mission
	a, err := e.units.ActiveForUnit(ctx, c.UnitID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
	case err != nil:
		return fmt.Errorf("loading the assignment of unit %q: %w", c.UnitID, err)
	default:
		m, err := e.missions.Get(ctx, a.MissionID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("loading the mission of unit %q: %w", c.UnitID, err)
		}
		if err == nil {
			assignment, mission = &a, &m
		}
	}
	return e.newRunner().run(ctx, domain.UnitStatusEvent(c, unit, assignment, mission), 0)
}

// handleEntry runs the workflows matching the events of the audit entry.
// An entity gone since is skipped.
func (e *WorkflowEngine) handleEntry(ctx context.Context, runner *workflowRunner, entry domain.AuditEntry) error {
	depth := 0
	if strings.HasPrefix(entry.Actor, WorkflowActorPrefix) {
		depth = 1
		d, ok, err := e.state.Cause(ctx, causeKey(entry.EntityType, entry.EntityID))
		if err != nil {
			return fmt.Errorf("reading the cause of a change: %w", err)
		}
		if ok {
			depth = d
		}
	}
	ev, ok, err := e.eventOf(ctx, entry)
	if err != nil || !ok {
		return err
	}
	// A workflow linking a patient does not start itself again.
	skip := ""
	if ev.Kind == domain.TriggerPatientLinked {
		skip, _ = strings.CutPrefix(entry.Actor, WorkflowActorPrefix)
		if skip == entry.Actor {
			skip = ""
		}
	}
	return runner.runExcept(ctx, ev, depth, skip)
}

// eventSource returns the event of an audit entry of one entity type; ok is
// false if it is none, or its entity is gone.
type eventSource func(ctx context.Context, entry domain.AuditEntry) (ev domain.WorkflowEvent, ok bool, err error)

// eventSources returns the event source of each entity type whose changes
// start workflows (workflowEntityTypes).
func (e *WorkflowEngine) eventSources() map[domain.EntityType]eventSource {
	return map[domain.EntityType]eventSource{
		domain.EntityMissions:        e.missionEventOf,
		domain.EntityTasks:           e.taskEventOf,
		domain.EntityMissionUnits:    e.missionUnitEventOf,
		domain.EntityPatientMissions: e.patientEventOf,
	}
}

// eventOf returns the event of the audit entry; ok is false if it is none,
// or its entity is gone.
func (e *WorkflowEngine) eventOf(ctx context.Context, entry domain.AuditEntry) (domain.WorkflowEvent, bool, error) {
	source, ok := e.sources[entry.EntityType]
	if !ok {
		return noEvent()
	}
	return source(ctx, entry)
}

// noEvent is the result of an event source for an entry that is no event.
func noEvent() (domain.WorkflowEvent, bool, error) {
	return domain.WorkflowEvent{}, false, nil
}

// goneOrFailed is the result of an event source that failed loading an
// entity with err: no event if the entity is gone, else the error.
func goneOrFailed(err error) (domain.WorkflowEvent, bool, error) {
	if errors.Is(err, domain.ErrNotFound) {
		return noEvent()
	}
	return domain.WorkflowEvent{}, false, err
}

// missionEventOf returns the event of a mission's audit entry.
func (e *WorkflowEngine) missionEventOf(ctx context.Context, entry domain.AuditEntry) (domain.WorkflowEvent, bool, error) {
	kind := domain.MissionTriggerOf(entry)
	if kind == "" {
		return noEvent()
	}
	m, err := e.missions.Get(ctx, entry.EntityID)
	if err != nil {
		return goneOrFailed(err)
	}
	if kind == domain.TriggerMissionCreated {
		return domain.MissionCreatedEvent(m), true, nil
	}
	from, to := domain.MissionStatusChangeOf(entry)
	return domain.MissionStatusEvent(m, from, to), true, nil
}

// taskEventOf returns the event of a task's audit entry.
func (e *WorkflowEngine) taskEventOf(ctx context.Context, entry domain.AuditEntry) (domain.WorkflowEvent, bool, error) {
	kind := domain.TaskTriggerOf(entry)
	if kind == "" {
		return noEvent()
	}
	t, err := e.tasks.Get(ctx, entry.EntityID)
	if err != nil {
		return goneOrFailed(err)
	}
	m, err := e.missions.Get(ctx, t.MissionID)
	if err != nil {
		return goneOrFailed(err)
	}
	return domain.TaskEvent(kind, t, m), true, nil
}

// missionUnitEventOf returns the event of a unit assignment's audit entry.
// A release is an event only if it left the mission without units.
func (e *WorkflowEngine) missionUnitEventOf(ctx context.Context, entry domain.AuditEntry) (domain.WorkflowEvent, bool, error) {
	kind := domain.MissionUnitTriggerOf(entry)
	if kind == "" {
		return noEvent()
	}
	a, err := e.units.Get(ctx, entry.EntityID)
	if err != nil {
		return goneOrFailed(err)
	}
	if kind == domain.TriggerLastUnitReleased {
		last, err := e.lastRelease(ctx, a)
		if err != nil || !last {
			return domain.WorkflowEvent{}, false, err
		}
	}
	m, err := e.missions.Get(ctx, a.MissionID)
	if err != nil {
		return goneOrFailed(err)
	}
	return domain.UnitAssignmentEvent(kind, a, e.feedUnit(a.UnitID), m), true, nil
}

// feedUnit returns the unit from the units feed, nil without a feed or if
// the feed does not know it.
func (e *WorkflowEngine) feedUnit(id string) *domain.Unit {
	if e.feed == nil {
		return nil
	}
	u, ok := e.feed.Unit(id)
	if !ok {
		return nil
	}
	return &u
}

// patientEventOf returns the event of an audit entry of a patient link: a
// link made with its patient is a creation, a later one a link, a removed
// one an unlink unless the patient was deleted with it.
func (e *WorkflowEngine) patientEventOf(ctx context.Context, entry domain.AuditEntry) (domain.WorkflowEvent, bool, error) {
	if e.patients == nil {
		return noEvent()
	}
	kind := domain.PatientLinkTriggerOf(entry)
	if kind == "" {
		return noEvent()
	}
	link, err := e.patients.Link(ctx, entry.EntityID)
	if err != nil {
		return goneOrFailed(err)
	}
	// A deleted patient is gone: its links went with it.
	p, err := e.patients.Get(ctx, link.PatientID)
	if err != nil {
		return goneOrFailed(err)
	}
	if kind == domain.TriggerPatientLinked && link.CreatedAt.Equal(p.CreatedAt) {
		kind = domain.TriggerPatientCreated
	}
	m, err := e.missions.Get(ctx, link.MissionID)
	if err != nil {
		return goneOrFailed(err)
	}
	return domain.PatientEvent(kind, p, m), true, nil
}

// lastRelease reports whether the released assignment a left its mission
// without units, being the one released last: closing a mission releases
// all of them at once, which should start a workflow once.
func (e *WorkflowEngine) lastRelease(ctx context.Context, a domain.MissionUnit) (bool, error) {
	if a.ReleasedAt == nil {
		return false, nil
	}
	f := domain.MissionUnitFilter{MissionID: a.MissionID, Page: domain.Page{Limit: workflowUnitPage}}
	for {
		list, err := e.units.List(ctx, f)
		if err != nil {
			return false, fmt.Errorf("listing the units of mission %q: %w", a.MissionID, err)
		}
		for _, o := range list {
			if o.ReleasedAt == nil {
				return false, nil
			}
			// Equal times (released together) go by id.
			if o.ID != a.ID && (o.ReleasedAt.After(*a.ReleasedAt) || (o.ReleasedAt.Equal(*a.ReleasedAt) && o.ID > a.ID)) {
				return false, nil
			}
		}
		if len(list) < workflowUnitPage {
			return true, nil
		}
		f.Before = list[len(list)-1].ID
	}
}

// workflowRunner runs the enabled workflows, loaded once, on events.
type workflowRunner struct {
	e         *WorkflowEngine
	workflows []domain.Workflow
	loaded    bool
}

func (e *WorkflowEngine) newRunner() *workflowRunner {
	return &workflowRunner{e: e}
}

// run runs every workflow matching ev, started by a change made at the
// cascade depth depth (0 for a user's).
func (r *workflowRunner) run(ctx context.Context, ev domain.WorkflowEvent, depth int) error {
	return r.runExcept(ctx, ev, depth, "")
}

// runExcept is run, leaving out the workflow named skip (none if empty).
func (r *workflowRunner) runExcept(ctx context.Context, ev domain.WorkflowEvent, depth int, skip string) error {
	if !r.loaded {
		ws, err := r.e.workflows.ListEnabled(ctx)
		if err != nil {
			return fmt.Errorf("loading workflows: %w", err)
		}
		r.workflows = r.workflows[:0]
		for _, w := range ws {
			if err := domain.CompileWorkflow(&w); err != nil {
				r.e.log.Error("workflows: invalid workflow", "workflow", w.ID, "name", w.Name, "error", err)
				continue
			}
			r.workflows = append(r.workflows, w)
		}
		r.loaded = true
	}
	for i := range r.workflows {
		w := &r.workflows[i]
		if !w.Matches(ev) || (skip != "" && w.Name == skip) {
			continue
		}
		if depth >= maxWorkflowCascade {
			r.e.log.Warn("workflows: stopped a cascade of workflows", "workflow", w.ID, "name", w.Name,
				"trigger", ev.Kind, "depth", depth)
			continue
		}
		r.e.runWorkflow(ctx, w, ev, depth+1)
	}
	return nil
}

// runWorkflow runs w for ev at the cascade depth depth and logs the result.
func (e *WorkflowEngine) runWorkflow(ctx context.Context, w *domain.Workflow, ev domain.WorkflowEvent, depth int) {
	now := e.now()
	fx := &workflowEffects{svc: e.svc, name: w.Name, changed: func(entity domain.EntityType, id string) {
		key := causeKey(entity, id)
		if err := e.state.SetCause(context.WithoutCancel(ctx), key, depth, workflowCauseTTL); err != nil {
			// The change then counts as the first of a cascade.
			e.log.Warn("workflows: recording the cause of a change", "entity", key, "error", err)
		}
	}}
	run := w.Run(ctx, ev, fx, now)
	attrs := []any{"workflow", w.ID, "name", w.Name, "trigger", ev.Kind, "steps", len(run.Steps), "depth", depth}
	if ev.Mission != nil {
		attrs = append(attrs, "mission", ev.Mission.ID)
	}
	for _, s := range run.Steps {
		if s.Err != nil {
			attrs = append(attrs, "failed_"+s.Node, s.Err.Error())
		}
	}
	if run.Err != nil {
		e.log.Warn("workflows: run failed", append(attrs, "error", run.Err)...)
		return
	}
	e.log.Info("workflows: ran", attrs...)
}

// uuidAt returns the lowest UUIDv7 of the millisecond of t, which sorts
// before every id generated at or after it (see gen_uuid_v7).
func uuidAt(t time.Time) string {
	ms := max(t.UnixMilli(), 0)
	return fmt.Sprintf("%08x-%04x-7000-8000-000000000000", ms>>16, ms&0xffff)
}
