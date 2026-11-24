package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// WorkflowRepository implements usecase.WorkflowRepository and
// usecase.WorkflowEngineStore.
type WorkflowRepository struct {
	pool *pgxpool.Pool
}

var (
	_ usecase.WorkflowRepository  = (*WorkflowRepository)(nil)
	_ usecase.WorkflowEngineStore = (*WorkflowRepository)(nil)
)

// NewWorkflowRepository creates a WorkflowRepository.
func NewWorkflowRepository(pool *pgxpool.Pool) *WorkflowRepository {
	return &WorkflowRepository{pool: pool}
}

var selectWorkflows = `SELECT w.id::text, w.name, w.enabled, w.graph, ` + metaColumns("w") +
	` FROM workflows w WHERE w.deleted_at IS NULL`

func scanWorkflow(row pgx.Row) (domain.Workflow, error) {
	var (
		w     domain.Workflow
		graph []byte
	)
	if err := row.Scan(append([]any{&w.ID, &w.Name, &w.Enabled, &graph}, metaDest(&w.Meta)...)...); err != nil {
		return domain.Workflow{}, fmt.Errorf("scanning workflow: %w", err)
	}
	if err := json.Unmarshal(graph, &w.Graph); err != nil {
		return domain.Workflow{}, fmt.Errorf("decoding graph of workflow %s: %w", w.ID, err)
	}
	return w, nil
}

// List returns a page of active workflows, newest first.
func (r *WorkflowRepository) List(ctx context.Context, p domain.Page) ([]domain.Workflow, error) {
	rows, err := r.pool.Query(ctx, selectWorkflows+`
  AND ($1::uuid IS NULL OR w.id < $1)
ORDER BY w.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)
	return collect(rows, err, scanWorkflow, "workflows")
}

// ListEnabled returns every active, enabled workflow, oldest first.
func (r *WorkflowRepository) ListEnabled(ctx context.Context) ([]domain.Workflow, error) {
	rows, err := r.pool.Query(ctx, selectWorkflows+` AND w.enabled ORDER BY w.id`)
	return collect(rows, err, scanWorkflow, "workflows")
}

// Get returns the active workflow with the UUID id.
func (r *WorkflowRepository) Get(ctx context.Context, id string) (domain.Workflow, error) {
	return scanOne(r.pool.QueryRow(ctx, selectWorkflows+` AND w.id = $1::uuid`, id), scanWorkflow, "workflow", id)
}

// Create inserts w.
func (r *WorkflowRepository) Create(ctx context.Context, w domain.Workflow) (domain.Workflow, error) {
	graph, err := json.Marshal(w.Graph)
	if err != nil {
		return domain.Workflow{}, fmt.Errorf("encoding workflow graph: %w", err)
	}
	var out domain.Workflow
	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO workflows (name, enabled, graph) VALUES ($1, $2, $3) RETURNING id::text`,
			w.Name, w.Enabled, graph).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectWorkflows+` AND w.id = $1::uuid`, id), scanWorkflow, "workflow", id)
		return err
	})
	return out, err
}

// Update changes the active workflow with the UUID id as fn decides.
func (r *WorkflowRepository) Update(ctx context.Context, id string, fn func(*domain.Workflow) error) (domain.Workflow, error) {
	var out domain.Workflow
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		w, err := scanOne(tx.QueryRow(ctx, selectWorkflows+` AND w.id = $1::uuid FOR UPDATE`, id), scanWorkflow, "workflow", id)
		if err != nil {
			return err
		}
		if err := fn(&w); err != nil {
			return err
		}
		graph, err := json.Marshal(w.Graph)
		if err != nil {
			return fmt.Errorf("encoding workflow graph: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE workflows SET name = $2, enabled = $3, graph = $4 WHERE id = $1::uuid`,
			id, w.Name, w.Enabled, graph); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectWorkflows+` AND w.id = $1::uuid`, id), scanWorkflow, "workflow", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the active workflow with the UUID id.
func (r *WorkflowRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "workflows", id) })
}

// Cursor returns the last audit entry the engine handled, empty if it never
// ran.
func (r *WorkflowRepository) Cursor(ctx context.Context) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `SELECT last_audit_id::text FROM workflow_cursor`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading workflow cursor: %w", err)
	}
	return id, nil
}

// InitCursor records id as the last audit entry the engine handled unless a
// cursor is recorded already, and returns the cursor recorded. The cursor is
// engine state, not an audited entity: it needs no actor.
func (r *WorkflowRepository) InitCursor(ctx context.Context, id string) (string, error) {
	var cursor string
	if err := r.pool.QueryRow(ctx, `
WITH ins AS (
    INSERT INTO workflow_cursor (last_audit_id) VALUES ($1::uuid)
    ON CONFLICT (singleton) DO NOTHING
    RETURNING last_audit_id
)
SELECT last_audit_id::text FROM ins
UNION ALL
SELECT last_audit_id::text FROM workflow_cursor
LIMIT 1`, id).Scan(&cursor); err != nil {
		return "", fmt.Errorf("initializing workflow cursor: %w", err)
	}
	return cursor, nil
}

// AdvanceCursor moves the cursor from from to to. It fails with
// usecase.ErrWorkflowCursorMoved if the cursor is not at from, so an instance
// that lost the engine's lease without noticing cannot move it back.
func (r *WorkflowRepository) AdvanceCursor(ctx context.Context, from, to string) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE workflow_cursor SET last_audit_id = $2::uuid WHERE last_audit_id = $1::uuid`, from, to)
	if err != nil {
		return fmt.Errorf("writing workflow cursor: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return usecase.ErrWorkflowCursorMoved
	}
	return nil
}

// LatestAuditID returns the newest audit entry's id, empty if there is none.
func (r *WorkflowRepository) LatestAuditID(ctx context.Context) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `SELECT id::text FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the latest audit entry: %w", err)
	}
	return id, nil
}

// AuditAfter returns at most limit audit entries of the entity types types
// with an id above after and below before (both may be empty for no bound),
// oldest first.
func (r *WorkflowRepository) AuditAfter(ctx context.Context, after, before string, types []domain.EntityType, limit int) ([]domain.AuditEntry, error) {
	rows, err := r.pool.Query(ctx, `
SELECT id::text, occurred_at, actor, entity_type, entity_id::text, action, changes
FROM audit_log
WHERE entity_type = ANY($1)
  AND ($2::uuid IS NULL OR id > $2)
  AND ($3::uuid IS NULL OR id < $3)
ORDER BY id
LIMIT $4`, entityTypeNames(types), nullIfEmpty(after), nullIfEmpty(before), limit)
	if err != nil {
		return nil, fmt.Errorf("listing audit log: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.AuditEntry, error) {
		var e domain.AuditEntry
		if err := row.Scan(&e.ID, &e.OccurredAt, &e.Actor, &e.EntityType, &e.EntityID, &e.Action, &e.Changes); err != nil {
			return domain.AuditEntry{}, fmt.Errorf("scanning audit entry: %w", err)
		}
		return e, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scanning audit log: %w", err)
	}
	return entries, nil
}

// dueTaskCond selects, after selectTasks, the tasks that can become due:
// neither done nor archived, of a mission neither closed nor deleted,
// scheduled after they were last changed (a time already past when it was
// set is not due).
const dueTaskCond = `
  AND t.scheduled_at IS NOT NULL AND t.scheduled_at > t.updated_at
  AND t.done_at IS NULL AND t.archived_at IS NULL AND m.status <> 'closed'`

// DueTasks returns the tasks that become due after from, up to and including
// to, earliest first.
func (r *WorkflowRepository) DueTasks(ctx context.Context, from, to time.Time) ([]domain.Task, error) {
	rows, err := r.pool.Query(ctx, selectTasks+dueTaskCond+`
  AND t.scheduled_at > $1 AND t.scheduled_at <= $2
ORDER BY t.scheduled_at, t.id`, from, to)
	return collect(rows, err, scanTask, "due tasks")
}

// NextDue returns the earliest time after which a task becomes due, nil if
// none will.
func (r *WorkflowRepository) NextDue(ctx context.Context, after time.Time) (*time.Time, error) {
	var at *time.Time
	if err := r.pool.QueryRow(ctx, `
SELECT min(t.scheduled_at)
FROM tasks t JOIN missions m ON m.id = t.mission AND m.deleted_at IS NULL
WHERE t.deleted_at IS NULL`+dueTaskCond+` AND t.scheduled_at > $1`, after).Scan(&at); err != nil {
		return nil, fmt.Errorf("reading the next due task: %w", err)
	}
	return at, nil
}

// entityTypeNames returns types as the strings the audit log stores.
func entityTypeNames(types []domain.EntityType) []string {
	names := make([]string, len(types))
	for i, t := range types {
		names[i] = string(t)
	}
	return names
}
