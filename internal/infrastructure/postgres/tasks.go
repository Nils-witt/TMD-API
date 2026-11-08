package postgres

import (
	"context"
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
       t.done_at, t.done_by, t.archived_at, t.archived_by,
       t.created_at, t.created_by, t.updated_at, t.updated_by
FROM tasks t JOIN missions m ON m.id = t.mission AND m.deleted_at IS NULL
WHERE t.deleted_at IS NULL`

func scanTask(row pgx.Row) (domain.Task, error) {
	var t domain.Task
	dest := []any{&t.ID, &t.MissionID, &t.Name, &t.Description, &t.ScheduledAt, &t.DoneAt, &t.DoneBy, &t.ArchivedAt, &t.ArchivedBy}
	if err := row.Scan(append(dest, metaDest(&t.Meta)...)...); err != nil {
		return domain.Task{}, fmt.Errorf("scanning task: %w", err)
	}
	return t, nil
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

// Create inserts t after guard approved its mission.
func (r *TaskRepository) Create(ctx context.Context, t domain.Task, guard usecase.MissionGuard) (domain.Task, error) {
	var out domain.Task
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockMission(ctx, tx, t.MissionID, guard); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO tasks (mission, name, description, scheduled_at) VALUES ($1::uuid, $2, $3, $4) RETURNING id::text`,
			t.MissionID, t.Name, t.Description, t.ScheduledAt).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectTasks+` AND t.id = $1::uuid`, id), scanTask, "task", id)
		return err
	})
	return out, err
}

// Update changes the task with the UUID id as fn decides, after guard
// approved its mission. The mission of a task never changes.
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
		if _, err := tx.Exec(ctx, `
UPDATE tasks SET name = $2, description = $3, scheduled_at = $4,
    done_at = $5, done_by = $6, archived_at = $7, archived_by = $8
WHERE id = $1::uuid`,
			id, t.Name, t.Description, t.ScheduledAt, t.DoneAt, t.DoneBy, t.ArchivedAt, t.ArchivedBy); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectTasks+` AND t.id = $1::uuid`, id), scanTask, "task", id)
		return err
	})
	return out, err
}
