package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// AuditLogRepository implements usecase.AuditLogRepository and
// usecase.AuditRecorder. Row changes are recorded by database triggers (see
// migration 00003); Record writes only the events that change no row.
type AuditLogRepository struct {
	pool *pgxpool.Pool
}

var (
	_ usecase.AuditLogRepository = (*AuditLogRepository)(nil)
	_ usecase.AuditRecorder      = (*AuditLogRepository)(nil)
)

// NewAuditLogRepository creates an AuditLogRepository.
func NewAuditLogRepository(pool *pgxpool.Pool) *AuditLogRepository {
	return &AuditLogRepository{pool: pool}
}

// List returns the entries matching f, newest first (by UUIDv7 id).
func (r *AuditLogRepository) List(ctx context.Context, f domain.AuditFilter) ([]domain.AuditEntry, error) {
	rows, err := r.pool.Query(ctx, `
SELECT id::text, occurred_at, actor, entity_type, entity_id::text, action, changes,
       `+placeholderID("function_id", "function", domain.AllPermissionsFunctionID)+`, function,
       `+placeholderID("scope_id", "scope", "")+`, scope
FROM audit_log
WHERE ($1::text IS NULL OR entity_type = $1)
  AND ($2::uuid IS NULL OR entity_id = $2)
  AND ($3::text IS NULL OR actor = $3)
  AND ($4::uuid IS NULL OR id < $4)
ORDER BY id DESC
LIMIT $5`,
		nullIfEmpty(string(f.EntityType)), nullIfEmpty(f.EntityID), nullIfEmpty(f.Actor), nullIfEmpty(f.Before), f.Limit)
	if err != nil {
		return nil, fmt.Errorf("listing audit log: %w", err)
	}

	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.AuditEntry, error) {
		var e domain.AuditEntry
		if err := row.Scan(&e.ID, &e.OccurredAt, &e.Actor, &e.EntityType, &e.EntityID, &e.Action, &e.Changes,
			&e.FunctionID, &e.Function, &e.ScopeID, &e.Scope); err != nil {
			return domain.AuditEntry{}, fmt.Errorf("scanning audit entry: %w", err)
		}

		return e, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scanning audit log: %w", err)
	}

	return entries, nil
}

// placeholderID selects the function or scope ID column idCol of an audit
// entry, stored as NULL where it is no row (see attributionOf): "system" for
// the application, "" for a caller without a session, and otherwise session
// as the ID of the implicit function or the Global scope.
func placeholderID(idCol, nameCol, session string) string {
	return `coalesce(` + idCol + `::text, CASE ` + nameCol + ` WHEN '` + domain.SystemActor + `' THEN '` + domain.SystemActor +
		`' WHEN '' THEN '' ELSE '` + session + `' END)`
}

// Record adds e, attributed to the actor of ctx.
func (r *AuditLogRepository) Record(ctx context.Context, e domain.AuditEntry) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return insertAuditEntry(ctx, tx, e) })
}

// insertAuditEntry adds e in tx, a transaction of writeTx, whose actor and
// attribution it gets.
func insertAuditEntry(ctx context.Context, tx pgx.Tx, e domain.AuditEntry) error {
	changes, err := json.Marshal(e.Changes)
	if err != nil {
		return fmt.Errorf("encoding audit changes: %w", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO audit_log (actor, actor_id, entity_type, entity_id, action, changes, function_id, function, scope_id, scope)
VALUES (audit_actor(), user_id_of(audit_actor()), $1, $2, $3, $4, audit_attribution_id('function_id'), audit_attribution('function'),
        audit_attribution_id('scope_id'), audit_attribution('scope'))`, string(e.EntityType), e.EntityID, e.Action, changes); err != nil {
		return fmt.Errorf("recording audit entry: %w", err)
	}

	return nil
}

// nullIfEmpty maps "" to SQL NULL, meaning "no filter".
func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}
