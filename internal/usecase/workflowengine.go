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
)

// workflowEntityTypes are the tables whose changes start workflows.
var workflowEntityTypes = []string{"missions", "tasks"}

// WorkflowEngine runs the workflows. It turns the changes of missions and
// tasks, read from the audit log, into events (see domain.WorkflowEvent): a
// mission created or its status changed, a task created, marked done or not
// done. A task's scheduled time coming is an event too. Every enabled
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
type WorkflowEngine struct {
	workflows WorkflowRepository
	store     WorkflowEngineStore
	missions  MissionRepository
	tasks     TaskRepository
	svc       WorkflowServices
	changes   *ChangeFeed
	log       *slog.Logger
	now       func() time.Time
	settle    time.Duration

	cursor string
	// dueChecked is the time up to which due tasks were handled.
	dueChecked time.Time
	// caused are the entities ("<table>/<id>") the workflows changed, with
	// the cascade depth of the run changing them.
	caused map[string]workflowCause
}

// workflowCause is a change made by a workflow run at the cascade depth
// depth, at at.
type workflowCause struct {
	depth int
	at    time.Time
}

// NewWorkflowEngine returns the engine running the workflows of workflows,
// learning of changes from changes and acting through svc.
func NewWorkflowEngine(workflows WorkflowRepository, store WorkflowEngineStore, missions MissionRepository,
	tasks TaskRepository, svc WorkflowServices, changes *ChangeFeed, log *slog.Logger,
) *WorkflowEngine {
	return &WorkflowEngine{
		workflows: workflows, store: store, missions: missions, tasks: tasks, svc: svc,
		changes: changes, log: log, now: time.Now, settle: defaultWorkflowSettle,
		caused: map[string]workflowCause{},
	}
}

// SetClock replaces the engine's clock and how old an audit entry must be
// before it is read. It is meant for tests, before Run.
func (e *WorkflowEngine) SetClock(now func() time.Time, settle time.Duration) {
	e.now, e.settle = now, settle
}

// Run runs the workflows until ctx is done. It is meant to run in its own
// goroutine.
func (e *WorkflowEngine) Run(ctx context.Context) {
	sub := e.changes.Subscribe()
	defer sub.Close()

	// Times that pass while the engine is not running are skipped.
	e.dueChecked = e.now()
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
			if resync || slices.ContainsFunc(types, func(t string) bool { return slices.Contains(workflowEntityTypes, t) }) {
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
			if err := e.store.SetCursor(ctx, cursor); err != nil {
				return err
			}
		}
		e.cursor = cursor
	}
	e.forgetCauses()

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
		e.cursor = entries[len(entries)-1].ID
		if err := e.store.SetCursor(ctx, e.cursor); err != nil {
			return err
		}
		if len(entries) < workflowAuditBatch {
			return nil
		}
	}
}

// HandleDue handles the tasks that became due since the last call and
// returns when the next one becomes due, nil if none will.
func (e *WorkflowEngine) HandleDue(ctx context.Context) (*time.Time, error) {
	now := e.now()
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
	return e.store.NextDue(ctx, now)
}

// handleEntry runs the workflows matching the events of the audit entry.
// An entity gone since is skipped.
func (e *WorkflowEngine) handleEntry(ctx context.Context, runner *workflowRunner, entry domain.AuditEntry) error {
	depth := 0
	if strings.HasPrefix(entry.Actor, WorkflowActorPrefix) {
		depth = 1
		if c, ok := e.caused[entry.EntityType+"/"+entry.EntityID]; ok {
			depth = c.depth
		}
	}
	ev, ok, err := e.eventOf(ctx, entry)
	if err != nil || !ok {
		return err
	}
	return runner.run(ctx, ev, depth)
}

// eventOf returns the event of the audit entry; ok is false if it is none,
// or its entity is gone.
func (e *WorkflowEngine) eventOf(ctx context.Context, entry domain.AuditEntry) (domain.WorkflowEvent, bool, error) {
	gone := func(err error) (domain.WorkflowEvent, bool, error) {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.WorkflowEvent{}, false, nil
		}
		return domain.WorkflowEvent{}, false, err
	}
	switch entry.EntityType {
	case "missions":
		status, changed := entry.Changes["status"]
		if entry.Action != domain.AuditCreate && (entry.Action != domain.AuditUpdate || !changed) {
			return domain.WorkflowEvent{}, false, nil
		}
		m, err := e.missions.Get(ctx, entry.EntityID)
		if err != nil {
			return gone(err)
		}
		if entry.Action == domain.AuditCreate {
			return domain.MissionCreatedEvent(m), true, nil
		}
		from, _ := status.Old.(string)
		to, _ := status.New.(string)
		return domain.MissionStatusEvent(m, domain.MissionStatus(from), domain.MissionStatus(to)), true, nil
	case "tasks":
		kind := ""
		if entry.Action == domain.AuditCreate {
			kind = domain.TriggerTaskCreated
		} else if done, ok := entry.Changes["done_at"]; ok && entry.Action == domain.AuditUpdate {
			switch {
			case done.Old == nil && done.New != nil:
				kind = domain.TriggerTaskDone
			case done.Old != nil && done.New == nil:
				kind = domain.TriggerTaskUndone
			}
		}
		if kind == "" {
			return domain.WorkflowEvent{}, false, nil
		}
		t, err := e.tasks.Get(ctx, entry.EntityID)
		if err != nil {
			return gone(err)
		}
		m, err := e.missions.Get(ctx, t.MissionID)
		if err != nil {
			return gone(err)
		}
		return domain.TaskEvent(kind, t, m), true, nil
	default:
		return domain.WorkflowEvent{}, false, nil
	}
}

// forgetCauses drops the causes older than workflowCauseTTL.
func (e *WorkflowEngine) forgetCauses() {
	now := e.now()
	for k, c := range e.caused {
		if now.Sub(c.at) > workflowCauseTTL {
			delete(e.caused, k)
		}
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
		if !w.Matches(ev) {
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
	fx := &workflowEffects{svc: e.svc, name: w.Name, changed: func(table, id string) {
		e.caused[table+"/"+id] = workflowCause{depth: depth, at: now}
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
