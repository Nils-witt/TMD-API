package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// TaskService manages the tasks of missions. Tasks are never deleted. The
// tasks of missions closed long ago need domain.PermissionMissionsHistoryView
// (else domain.ErrForbidden).
//
// Only workflows create action tasks (CreateForWorkflow). Executing one
// (Execute) runs its action once: a successful run marks it done for good, a
// failed one leaves it open to try again.
type TaskService struct {
	repo     TaskRepository
	missions MissionRepository
	now      func() time.Time

	executors  map[string]TaskActionExecutor
	logbook    TaskLogbook
	staleAfter time.Duration
	log        *slog.Logger
}

// TaskActionExecutor runs task actions of one kind.
type TaskActionExecutor interface {
	// Execute runs req.Action, which holds its secret values. A failed run
	// returns an error, a *domain.TaskActionError when there is more to
	// tell.
	Execute(ctx context.Context, req TaskActionRequest) (domain.TaskActionResult, error)
}

// TaskActionRequest is a run of a task's action.
type TaskActionRequest struct {
	Task    domain.Task
	Mission domain.Mission
	Action  domain.TaskAction
	// Actor executes the task at the time At.
	Actor string
	At    time.Time
}

// TaskLogbook records runs of task actions in the mission's logbook
// (LogbookService).
type TaskLogbook interface {
	CreateEntry(ctx context.Context, e domain.LogEntry, uploads []FileUpload) (domain.LogEntry, []domain.LogFile, error)
}

// TaskActions configures executing task actions.
type TaskActions struct {
	// Executors run the actions, by kind; a kind without one cannot be
	// executed.
	Executors map[string]TaskActionExecutor
	// Logbook, if set, records each run in the mission's logbook.
	Logbook TaskLogbook
	// StaleAfter is how long a run may be in progress before another may
	// start (a run whose API instance stopped): longer than any run takes.
	StaleAfter time.Duration
	Log        *slog.Logger
}

// SetActions enables executing task actions.
func (s *TaskService) SetActions(a TaskActions) {
	s.executors, s.logbook, s.staleAfter, s.log = a.Executors, a.Logbook, a.StaleAfter, a.Log
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}

	if s.staleAfter <= 0 {
		s.staleAfter = defaultTaskActionStaleAfter
	}
}

// defaultTaskActionStaleAfter is TaskActions.StaleAfter when not set.
const defaultTaskActionStaleAfter = 2 * time.Minute

// NewTaskService creates a TaskService.
func NewTaskService(repo TaskRepository, missions MissionRepository) *TaskService {
	return &TaskService{
		repo: repo, missions: missions, now: time.Now,
		staleAfter: defaultTaskActionStaleAfter, log: slog.New(slog.DiscardHandler),
	}
}

// TaskPatch is a change of a task's content.
type TaskPatch struct {
	Name        Field[string]
	Description Field[string]
	ScheduledAt Field[*time.Time]
}

// List returns a page of a mission's tasks (archived included), newest first,
// and the cursor of the next page (empty on the last one).
func (s *TaskService) List(ctx context.Context, f domain.TaskFilter) ([]domain.Task, string, error) {
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}

	f.Page = page
	if f.MissionID == "" {
		return nil, "", fmt.Errorf("%w: mission is required", ErrInvalidFilter)
	}

	if !validID(f.MissionID) {
		return nil, "", fmt.Errorf("%w: mission is not a UUID", ErrInvalidFilter)
	}

	if err := loadAccessibleMission(ctx, s.missions, f.MissionID); err != nil {
		return nil, "", err
	}

	tasks, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing tasks: %w", err)
	}

	tasks, next := pageOf(tasks, want, func(t domain.Task) string { return t.ID })

	return tasks, next, nil
}

// Get returns the task with the UUID id.
func (s *TaskService) Get(ctx context.Context, id string) (domain.Task, error) {
	if err := requireID(id); err != nil {
		return domain.Task{}, err
	}

	t, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.Task{}, fmt.Errorf("loading task %q: %w", id, err)
	}

	if err := loadAccessibleMission(ctx, s.missions, t.MissionID); err != nil {
		return domain.Task{}, err
	}

	return t, nil
}

// Create adds a plain task (neither done nor archived, without an action) to
// an open (not closed) mission.
func (s *TaskService) Create(ctx context.Context, t domain.Task) (domain.Task, error) {
	return s.create(ctx, domain.Task{MissionID: t.MissionID, Name: t.Name, Description: t.Description, ScheduledAt: t.ScheduledAt})
}

// CreateForWorkflow adds a task like Create, with its action (nil for a
// plain task). Only workflows (an actor starting with WorkflowActorPrefix)
// may: else domain.ErrForbidden.
func (s *TaskService) CreateForWorkflow(ctx context.Context, t domain.Task) (domain.Task, error) {
	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Task{}, err
	}

	if !strings.HasPrefix(actor, WorkflowActorPrefix) {
		return domain.Task{}, fmt.Errorf("%w: only workflows create action tasks", domain.ErrForbidden)
	}

	if t.Action != nil {
		if err := t.Action.Validate(); err != nil {
			return domain.Task{}, err
		}
	}

	return s.create(ctx, domain.Task{
		MissionID: t.MissionID, Name: t.Name, Description: t.Description, ScheduledAt: t.ScheduledAt, Action: t.Action,
	})
}

func (s *TaskService) create(ctx context.Context, t domain.Task) (domain.Task, error) {
	if err := checkRequiredRef("mission", t.MissionID); err != nil {
		return domain.Task{}, err
	}

	if err := validateTask(t); err != nil {
		return domain.Task{}, err
	}

	t, err := s.repo.Create(ctx, t, openAndAccessible(ctx))
	if err != nil {
		return domain.Task{}, fmt.Errorf("creating task: %w", err)
	}

	return t, nil
}

// Update changes the content of the task with the UUID id.
func (s *TaskService) Update(ctx context.Context, id string, p TaskPatch) (domain.Task, error) {
	return s.update(ctx, id, func(t *domain.Task) error {
		p.Name.apply(&t.Name)
		p.Description.apply(&t.Description)
		p.ScheduledAt.apply(&t.ScheduledAt)

		return validateTask(*t)
	})
}

// MarkDone marks the task with the UUID id as done by the caller. Marking a
// done task as done keeps its original time and user. An action task is done
// only by executing it (domain.ErrTaskActionFinal).
func (s *TaskService) MarkDone(ctx context.Context, id string) (domain.Task, error) {
	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Task{}, err
	}

	return s.update(ctx, id, func(t *domain.Task) error {
		if t.Action != nil {
			return domain.ErrTaskActionFinal
		}

		t.DoneAt, t.DoneBy = s.stamp(t.DoneAt, t.DoneBy, actor)

		return nil
	})
}

// MarkUndone marks the task with the UUID id as not done. An action task is
// done only by executing it (domain.ErrTaskActionFinal).
func (s *TaskService) MarkUndone(ctx context.Context, id string) (domain.Task, error) {
	if _, err := actorOf(ctx); err != nil {
		return domain.Task{}, err
	}

	return s.update(ctx, id, func(t *domain.Task) error {
		if t.Action != nil {
			return domain.ErrTaskActionFinal
		}

		t.DoneAt, t.DoneBy = nil, ""

		return nil
	})
}

// Archive archives the task with the UUID id. Archiving an archived task
// keeps its original time and user.
func (s *TaskService) Archive(ctx context.Context, id string) (domain.Task, error) {
	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Task{}, err
	}

	return s.update(ctx, id, func(t *domain.Task) error {
		t.ArchivedAt, t.ArchivedBy = s.stamp(t.ArchivedAt, t.ArchivedBy, actor)
		return nil
	})
}

// Unarchive restores the archived task with the UUID id.
func (s *TaskService) Unarchive(ctx context.Context, id string) (domain.Task, error) {
	if _, err := actorOf(ctx); err != nil {
		return domain.Task{}, err
	}

	return s.update(ctx, id, func(t *domain.Task) error {
		t.ArchivedAt, t.ArchivedBy = nil, ""
		return nil
	})
}

// Execute runs the action of the task with the UUID id as the caller, who
// needs to be able to change the task. The task must have an action
// (domain.ErrTaskHasNoAction) not yet executed (domain.ErrTaskActionFinal),
// not be archived (domain.ErrTaskArchived) and have no run in progress
// (domain.ErrTaskActionRunning). A successful run marks the task done; the
// outcome is the task's ActionRun, also for a failed run (which is no
// error).
func (s *TaskService) Execute(ctx context.Context, id string) (domain.Task, error) {
	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Task{}, err
	}

	if err := requireID(id); err != nil {
		return domain.Task{}, err
	}

	at := s.now().UTC()

	claimed, err := s.repo.Update(ctx, id, func(t *domain.Task) error {
		if err := s.checkExecutable(*t, at); err != nil {
			return err
		}

		t.ActionRun = &domain.TaskActionRun{Status: domain.TaskActionRunning, At: at, By: actor}

		return nil
	}, openAndAccessible(ctx))
	if err != nil {
		return domain.Task{}, fmt.Errorf("executing task %q: %w", id, err)
	}
	// The run is claimed: its outcome is recorded even if the caller goes
	// away.
	ctx = context.WithoutCancel(ctx)
	result, runErr := s.run(ctx, claimed, actor, at)
	finished := s.now().UTC()

	run := &domain.TaskActionRun{At: at, By: actor, FinishedAt: &finished, HTTPStatus: result.HTTPStatus}
	if runErr == nil {
		run.Status = domain.TaskActionSucceeded
	} else {
		run.Status, run.Error = domain.TaskActionFailed, domain.TruncateTaskActionError(runErr)
		if ae, ok := domain.IsTaskActionError(runErr); ok && ae.HTTPStatus != 0 {
			run.HTTPStatus = ae.HTTPStatus
		}
	}

	out, err := s.repo.Update(ctx, id, func(t *domain.Task) error {
		if t.ActionRun == nil || t.ActionRun.Status != domain.TaskActionRunning || !t.ActionRun.At.Equal(at) {
			// A later run took over this one as stale.
			return domain.ErrTaskActionRunning
		}

		t.ActionRun = run
		if run.Status == domain.TaskActionSucceeded {
			t.DoneAt, t.DoneBy = &finished, actor
		}

		return nil
	}, func(m domain.Mission) error { return requireMissionAccess(ctx, m) })
	if err != nil {
		return domain.Task{}, fmt.Errorf("recording the run of task %q: %w", id, err)
	}

	s.logRun(ctx, out)

	return out, nil
}

// checkExecutable returns why the action of t cannot run at the time at, nil
// if it can.
func (s *TaskService) checkExecutable(t domain.Task, at time.Time) error {
	switch {
	case t.Action == nil:
		return domain.ErrTaskHasNoAction
	case t.ActionExecuted():
		return domain.ErrTaskActionFinal
	case t.ArchivedAt != nil:
		return domain.ErrTaskArchived
	case t.ActionRun != nil && t.ActionRun.Status == domain.TaskActionRunning && at.Sub(t.ActionRun.At) < s.staleAfter:
		return domain.ErrTaskActionRunning
	case s.executors[t.Action.Kind()] == nil:
		return fmt.Errorf("%w: task actions of kind %s cannot be executed", domain.ErrConflict, t.Action.Kind())
	}

	return nil
}

// run runs the action of the claimed task t.
func (s *TaskService) run(ctx context.Context, t domain.Task, actor string, at time.Time) (domain.TaskActionResult, error) {
	m, err := s.missions.Get(ctx, t.MissionID)
	if err != nil {
		return domain.TaskActionResult{}, fmt.Errorf("loading mission: %w", err)
	}

	secrets, err := s.repo.ActionSecrets(ctx, t.ID)
	if err != nil {
		return domain.TaskActionResult{}, err
	}

	return s.executors[t.Action.Kind()].Execute(ctx, TaskActionRequest{
		Task: t, Mission: m, Action: domain.WithTaskActionSecrets(t.Action, secrets), Actor: actor, At: at,
	})
}

// logRun records the run of t's action in the mission's logbook. A failure
// to do so is only logged: the run happened.
func (s *TaskService) logRun(ctx context.Context, t domain.Task) {
	if s.logbook == nil || t.ActionRun == nil {
		return
	}

	text := fmt.Sprintf("Task %q executed (%s)", t.Name, t.Action.Kind())
	if t.ActionRun.HTTPStatus != 0 {
		text += fmt.Sprintf(": HTTP %d", t.ActionRun.HTTPStatus)
	}

	if t.ActionRun.Status == domain.TaskActionFailed {
		text = fmt.Sprintf("Task %q failed to execute (%s): %s", t.Name, t.Action.Kind(), t.ActionRun.Error)
	}

	if _, _, err := s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: t.MissionID, Text: text}, nil); err != nil {
		s.log.WarnContext(ctx, "recording task action run in the logbook", "task", t.ID, "error", err)
	}
}

func (s *TaskService) update(ctx context.Context, id string, fn func(*domain.Task) error) (domain.Task, error) {
	if err := requireID(id); err != nil {
		return domain.Task{}, err
	}

	t, err := s.repo.Update(ctx, id, fn, openAndAccessible(ctx))
	if err != nil {
		return domain.Task{}, fmt.Errorf("updating task %q: %w", id, err)
	}

	return t, nil
}

// stamp returns the time and user of a done/archived flag being set by
// actor: the earlier ones if it was set already.
func (s *TaskService) stamp(at *time.Time, by, actor string) (*time.Time, string) {
	if at != nil {
		return at, by
	}

	now := s.now()

	return &now, actor
}

func validateTask(t domain.Task) error {
	if err := checkNotBlank("name", t.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", t.Name, domain.MaxTaskNameLength); err != nil {
		return err
	}

	return checkMaxLen("description", t.Description, domain.MaxTaskDescriptionLength)
}
