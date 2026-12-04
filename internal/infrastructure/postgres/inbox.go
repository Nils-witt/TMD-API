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

// InboxRepository implements usecase.InboxStore on the worker_inbox table
// (migration 00046).
type InboxRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.InboxStore = (*InboxRepository)(nil)

// NewInboxRepository creates an InboxRepository.
func NewInboxRepository(pool *pgxpool.Pool) *InboxRepository {
	return &InboxRepository{pool: pool}
}

// queryRower runs a query returning one row: a pool or a transaction.
type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// insertInboxEvent writes ev, made by actor at the cascade depth depth; id
// is empty if a row with its dedup key exists.
func insertInboxEvent(ctx context.Context, q queryRower, actor string, depth int, ev domain.InboxEvent) (string, error) {
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return "", fmt.Errorf("encoding inbox payload of %s: %w", ev.Kind, err)
	}
	var id string
	err = q.QueryRow(ctx, `
INSERT INTO worker_inbox (kind, payload, actor, depth, order_key, dedup_key)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (dedup_key) DO NOTHING
RETURNING id::text`, ev.Kind, payload, actor, depth, nullIfEmpty(ev.OrderKey), nullIfEmpty(ev.DedupKey)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("writing inbox event %s: %w", ev.Kind, err)
	}
	return id, nil
}

// Insert implements usecase.InboxStore. A row written is handed to the
// pool's InboxPublisher (SetInboxPublisher).
func (r *InboxRepository) Insert(ctx context.Context, ev domain.InboxEvent) (string, bool, error) {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return "", false, domain.ErrNoActor
	}
	id, err := insertInboxEvent(ctx, r.pool, actor, domain.WorkflowDepthFrom(ctx), ev)
	if err != nil || id == "" {
		return "", false, err
	}
	publishInbox(ctx, r.pool, []string{id})
	return id, true, nil
}

// inboxColumns are the columns scanInboxRow reads, of worker_inbox i.
const inboxColumns = `i.id::text, i.kind, i.payload, i.actor, i.depth, coalesce(i.order_key, ''), i.status,
       i.claimed_by, i.claimed_until, i.attempts, i.created_at, i.failed_at, i.error`

func scanInboxRow(row pgx.Row) (domain.InboxRow, error) {
	var r domain.InboxRow
	if err := row.Scan(&r.ID, &r.Kind, &r.Payload, &r.Actor, &r.Depth, &r.OrderKey, &r.Status,
		&r.ClaimedBy, &r.ClaimedUntil, &r.Attempts, &r.CreatedAt, &r.FailedAt, &r.Error); err != nil {
		return domain.InboxRow{}, fmt.Errorf("scanning inbox row: %w", err)
	}
	return r, nil
}

// Claim implements usecase.InboxStore. The claim times are the database's,
// so the workers' clocks do not matter.
func (r *InboxRepository) Claim(ctx context.Context, id, worker string, ttl time.Duration) (domain.InboxRow, bool, error) {
	row, err := scanInboxRow(r.pool.QueryRow(ctx, `
UPDATE worker_inbox i
SET status = 'claimed', claimed_by = $2, claimed_until = now() + $3 * interval '1 millisecond',
    attempts = i.attempts + 1
WHERE i.id = $1::uuid
  AND (i.status = 'pending' OR (i.status = 'claimed' AND i.claimed_until < now()))
  AND (i.order_key IS NULL OR NOT EXISTS (
      SELECT 1 FROM worker_inbox o
      WHERE o.order_key = i.order_key AND o.seq < i.seq AND o.status <> 'failed'))
RETURNING `+inboxColumns, id, worker, ttl.Milliseconds()))
	if notFound(err) {
		return domain.InboxRow{}, false, nil
	}
	if err != nil {
		return domain.InboxRow{}, false, fmt.Errorf("claiming inbox row %q: %w", id, err)
	}
	return row, true, nil
}

// claimed runs the update sql on the row $1 held by the worker $2 and fails
// with usecase.ErrInboxClaimLost if it changed none.
func (r *InboxRepository) claimed(ctx context.Context, what, sql string, args ...any) error {
	tag, err := r.pool.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("%s inbox row %v: %w", what, args[0], err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%s inbox row %v: %w", what, args[0], usecase.ErrInboxClaimLost)
	}
	return nil
}

// heldBy selects, in an update of worker_inbox, the row $1 claimed by $2.
const heldBy = ` WHERE id = $1::uuid AND status = 'claimed' AND claimed_by = $2`

// Extend implements usecase.InboxStore.
func (r *InboxRepository) Extend(ctx context.Context, id, worker string, ttl time.Duration) error {
	return r.claimed(ctx, "extending the claim of", `
UPDATE worker_inbox SET claimed_until = now() + $3 * interval '1 millisecond'`+heldBy, id, worker, ttl.Milliseconds())
}

// Unclaim implements usecase.InboxStore.
func (r *InboxRepository) Unclaim(ctx context.Context, id, worker string) error {
	return r.claimed(ctx, "unclaiming", `UPDATE worker_inbox SET status = 'pending', claimed_until = NULL`+heldBy, id, worker)
}

// Complete implements usecase.InboxStore.
func (r *InboxRepository) Complete(ctx context.Context, id, worker string) error {
	return r.claimed(ctx, "completing", `DELETE FROM worker_inbox`+heldBy, id, worker)
}

// Fail implements usecase.InboxStore.
func (r *InboxRepository) Fail(ctx context.Context, id, worker, reason string) error {
	return r.claimed(ctx, "failing", `
UPDATE worker_inbox SET status = 'failed', claimed_until = NULL, failed_at = now(), error = $3`+heldBy, id, worker, reason)
}

func scanInboxRun(row pgx.Row) (domain.InboxRun, error) {
	var (
		run   domain.InboxRun
		steps []byte
	)
	if err := row.Scan(&run.Target, &run.Status, &steps, &run.Error, &run.StartedAt, &run.FinishedAt); err != nil {
		return domain.InboxRun{}, fmt.Errorf("scanning inbox run: %w", err)
	}
	if err := json.Unmarshal(steps, &run.Steps); err != nil {
		return domain.InboxRun{}, fmt.Errorf("decoding the steps of inbox run %s: %w", run.Target, err)
	}
	return run, nil
}

// Runs implements usecase.InboxStore.
func (r *InboxRepository) Runs(ctx context.Context, id string) ([]domain.InboxRun, error) {
	rows, err := r.pool.Query(ctx, `
SELECT target, status, steps, error, started_at, finished_at
FROM worker_inbox_runs WHERE inbox_id = $1::uuid ORDER BY target`, id)
	return collect(rows, err, scanInboxRun, "inbox runs")
}

// PlanRuns implements usecase.InboxStore.
func (r *InboxRepository) PlanRuns(ctx context.Context, id string, targets []string) error {
	if len(targets) == 0 {
		return nil
	}
	if _, err := r.pool.Exec(ctx, `
INSERT INTO worker_inbox_runs (inbox_id, target)
SELECT $1::uuid, t FROM unnest($2::text[]) t
ON CONFLICT DO NOTHING`, id, targets); err != nil {
		return fmt.Errorf("planning the runs of inbox row %q: %w", id, err)
	}
	return nil
}

// FinishRun implements usecase.InboxStore.
func (r *InboxRepository) FinishRun(ctx context.Context, id string, run domain.InboxRun) error {
	steps := run.Steps
	if steps == nil {
		steps = []domain.InboxRunStep{}
	}
	encoded, err := json.Marshal(steps)
	if err != nil {
		return fmt.Errorf("encoding the steps of inbox run %s: %w", run.Target, err)
	}
	if _, err := r.pool.Exec(ctx, `
UPDATE worker_inbox_runs SET status = $3, steps = $4, error = $5, started_at = $6, finished_at = $7
WHERE inbox_id = $1::uuid AND target = $2`,
		id, run.Target, run.Status, encoded, run.Error, run.StartedAt, run.FinishedAt); err != nil {
		return fmt.Errorf("recording inbox run %s of %q: %w", run.Target, id, err)
	}
	return nil
}

// Outstanding implements usecase.InboxStore.
func (r *InboxRepository) Outstanding(ctx context.Context, minAge time.Duration, after string, limit int) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT id::text FROM worker_inbox
WHERE status <> 'failed'
  AND ($2::uuid IS NULL OR id > $2)
  AND ((status = 'pending' AND created_at <= now() - $1 * interval '1 millisecond')
       OR (status = 'claimed' AND claimed_until < now()))
ORDER BY id
LIMIT $3`, minAge.Milliseconds(), nullIfEmpty(after), limit)
	return collectStrings(rows, err, "outstanding inbox rows")
}

// NextInOrder implements usecase.InboxStore.
func (r *InboxRepository) NextInOrder(ctx context.Context, orderKey string) (string, bool, error) {
	var id string
	err := r.pool.QueryRow(ctx, `
SELECT id::text FROM worker_inbox
WHERE order_key = $1 AND status <> 'failed'
ORDER BY seq LIMIT 1`, orderKey).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading the next inbox row of %q: %w", orderKey, err)
	}
	return id, true, nil
}

// PurgeFailed implements usecase.InboxStore.
func (r *InboxRepository) PurgeFailed(ctx context.Context, retention time.Duration) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM worker_inbox WHERE status = 'failed' AND failed_at < now() - $1 * interval '1 millisecond'`,
		retention.Milliseconds())
	if err != nil {
		return 0, fmt.Errorf("purging failed inbox rows: %w", err)
	}
	return tag.RowsAffected(), nil
}
