package usecase

import (
	"context"
	"fmt"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// TaskService manages the tasks of missions. Tasks are never deleted. The
// tasks of missions closed long ago need domain.PermissionMissionsHistoryView
// (else domain.ErrForbidden).
type TaskService struct {
	repo     TaskRepository
	missions MissionRepository
	now      func() time.Time
}

// NewTaskService creates a TaskService.
func NewTaskService(repo TaskRepository, missions MissionRepository) *TaskService {
	return &TaskService{repo: repo, missions: missions, now: time.Now}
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

// Create adds a task (neither done nor archived) to an open (not closed)
// mission.
func (s *TaskService) Create(ctx context.Context, t domain.Task) (domain.Task, error) {
	t = domain.Task{MissionID: t.MissionID, Name: t.Name, Description: t.Description, ScheduledAt: t.ScheduledAt}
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

// SetDone marks the task with the UUID id as done by the caller, or as not
// done. Marking a done task as done keeps its original time and user.
func (s *TaskService) SetDone(ctx context.Context, id string, done bool) (domain.Task, error) {
	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	return s.update(ctx, id, func(t *domain.Task) error {
		t.DoneAt, t.DoneBy = s.toggle(t.DoneAt, t.DoneBy, done, actor)
		return nil
	})
}

// SetArchived archives the task with the UUID id, or restores it. Archiving
// an archived task keeps its original time and user.
func (s *TaskService) SetArchived(ctx context.Context, id string, archived bool) (domain.Task, error) {
	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	return s.update(ctx, id, func(t *domain.Task) error {
		t.ArchivedAt, t.ArchivedBy = s.toggle(t.ArchivedAt, t.ArchivedBy, archived, actor)
		return nil
	})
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

// toggle returns the new time and user of a done/archived flag.
func (s *TaskService) toggle(at *time.Time, by string, on bool, actor string) (*time.Time, string) {
	switch {
	case !on:
		return nil, ""
	case at != nil:
		return at, by
	default:
		now := s.now()
		return &now, actor
	}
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
