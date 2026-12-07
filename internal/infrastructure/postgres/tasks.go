package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// TaskRepository implements usecase.TaskRepository. Tasks of deleted
// missions are invisible.
type TaskRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.TaskRepository = (*TaskRepository)(nil)

// NewTaskRepository creates a TaskRepository.
func NewTaskRepository(pool *pgxpool.Pool) *TaskRepository {
	return &TaskRepository{pool: pool}
}

const selectTasks = `
SELECT t.id::text, t.mission::text, t.name, t.description, t.scheduled_at,
       t.done_at, t.done_by, t.archived_at, t.archived_by, t.action, t.action_run,
       t.created_at, t.created_by, t.updated_at, t.updated_by
FROM tasks t JOIN missions m ON m.id = t.mission AND m.deleted_at IS NULL
WHERE t.deleted_at IS NULL`

func scanTask(row pgx.Row) (domain.Task, error) {
	var (
		t           domain.Task
		action, run []byte
	)

	dest := []any{
		&t.ID, &t.MissionID, &t.Name, &t.Description, &t.ScheduledAt, &t.DoneAt, &t.DoneBy, &t.ArchivedAt, &t.ArchivedBy,
		&action, &run,
	}
	if err := row.Scan(append(dest, metaDest(&t.Meta)...)...); err != nil {
		return domain.Task{}, fmt.Errorf("scanning task: %w", err)
	}

	var err error
	if t.Action, err = domain.DecodeTaskAction(action); err != nil {
		return domain.Task{}, fmt.Errorf("decoding the action of task %s: %w", t.ID, err)
	}

	if len(run) > 0 {
		t.ActionRun = &domain.TaskActionRun{}
		if err := json.Unmarshal(run, t.ActionRun); err != nil {
			return domain.Task{}, fmt.Errorf("decoding the action run of task %s: %w", t.ID, err)
		}
	}

	return t, nil
}

// encodeActionRun returns run as JSON, nil for none.
func encodeActionRun(run *domain.TaskActionRun) ([]byte, error) {
	if run == nil {
		return nil, nil
	}

	b, err := json.Marshal(run)
	if err != nil {
		return nil, fmt.Errorf("encoding task action run: %w", err)
	}

	return b, nil
}

// List returns a page of the mission's tasks (archived included), newest
// first.
func (r *TaskRepository) List(ctx context.Context, f domain.TaskFilter) ([]domain.Task, error) {
	rows, err := r.pool.Query(ctx, selectTasks+`
  AND t.mission = $1::uuid
  AND ($2::uuid IS NULL OR t.id < $2)
ORDER BY t.id DESC LIMIT $3`, f.MissionID, nullIfEmpty(f.Before), f.Limit)

	return collect(rows, err, scanTask, "tasks")
}

// Get returns the task with the UUID id.
func (r *TaskRepository) Get(ctx context.Context, id string) (domain.Task, error) {
	return scanOne(r.pool.QueryRow(ctx, selectTasks+` AND t.id = $1::uuid`, id), scanTask, "task", id)
}

// Create inserts t, with its action (its secret values apart), after guard
// approved its mission.
func (r *TaskRepository) Create(ctx context.Context, t domain.Task, guard usecase.MissionGuard) (domain.Task, error) {
	public, secrets := domain.SplitTaskActionSecrets(t.Action)

	action, err := domain.EncodeTaskAction(public)
	if err != nil {
		return domain.Task{}, err
	}

	var out domain.Task

	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockMission(ctx, tx, t.MissionID, guard); err != nil {
			return err
		}

		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO tasks (mission, name, description, scheduled_at, action) VALUES ($1::uuid, $2, $3, $4, $5) RETURNING id::text`,
			t.MissionID, t.Name, t.Description, t.ScheduledAt, action).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		if len(secrets) > 0 {
			b, err := json.Marshal(secrets)
			if err != nil {
				return fmt.Errorf("encoding task action secrets: %w", err)
			}

			if _, err := tx.Exec(ctx, `INSERT INTO task_action_secrets (task, secrets) VALUES ($1::uuid, $2)`, id, b); err != nil {
				return mapWriteErr(err)
			}
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectTasks+` AND t.id = $1::uuid`, id), scanTask, "task", id)

		return err
	})

	return out, err
}

// Update changes the task with the UUID id as fn decides, after guard
// approved its mission. The mission and the action of a task never change;
// its action run does.
func (r *TaskRepository) Update(ctx context.Context, id string, fn func(*domain.Task) error, guard usecase.MissionGuard) (domain.Task, error) {
	var out domain.Task

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		t, err := scanOne(tx.QueryRow(ctx, selectTasks+` AND t.id = $1::uuid FOR UPDATE OF t`, id), scanTask, "task", id)
		if err != nil {
			return err
		}

		if err := lockMission(ctx, tx, t.MissionID, guard); err != nil {
			return err
		}

		if err := fn(&t); err != nil {
			return err
		}

		run, err := encodeActionRun(t.ActionRun)
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
UPDATE tasks SET name = $2, description = $3, scheduled_at = $4,
    done_at = $5, done_by = $6, archived_at = $7, archived_by = $8, action_run = $9
WHERE id = $1::uuid`,
			id, t.Name, t.Description, t.ScheduledAt, t.DoneAt, t.DoneBy, t.ArchivedAt, t.ArchivedBy, run); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectTasks+` AND t.id = $1::uuid`, id), scanTask, "task", id)

		return err
	})

	return out, err
}

// ActionSecrets returns the secret values of the action of the task with the
// UUID id, nil if it has none.
func (r *TaskRepository) ActionSecrets(ctx context.Context, id string) (map[string]string, error) {
	var b []byte

	err := r.pool.QueryRow(ctx, `SELECT secrets FROM task_action_secrets WHERE task = $1::uuid`, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("loading the action secrets of task %s: %w", id, err)
	}

	var secrets map[string]string
	if err := json.Unmarshal(b, &secrets); err != nil {
		return nil, fmt.Errorf("decoding the action secrets of task %s: %w", id, err)
	}

	return secrets, nil
}
