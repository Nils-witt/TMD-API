package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// AuditLogRepository implements usecase.AuditLogRepository. Entries are
// written by database triggers (see migration 00003), never by Go code.
type AuditLogRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.AuditLogRepository = (*AuditLogRepository)(nil)

// NewAuditLogRepository creates an AuditLogRepository.
func NewAuditLogRepository(pool *pgxpool.Pool) *AuditLogRepository {
	return &AuditLogRepository{pool: pool}
}

// List returns the entries matching f, newest first (by UUIDv7 id).
func (r *AuditLogRepository) List(ctx context.Context, f domain.AuditFilter) ([]domain.AuditEntry, error) {
	rows, err := r.pool.Query(ctx, `
SELECT id::text, occurred_at, actor, entity_type, entity_id::text, action, changes
FROM audit_log
WHERE ($1::text IS NULL OR entity_type = $1)
  AND ($2::uuid IS NULL OR entity_id = $2)
  AND ($3::text IS NULL OR actor = $3)
  AND ($4::uuid IS NULL OR id < $4)
ORDER BY id DESC
LIMIT $5`,
		nullIfEmpty(f.EntityType), nullIfEmpty(f.EntityID), nullIfEmpty(f.Actor), nullIfEmpty(f.Before), f.Limit)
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

// nullIfEmpty maps "" to SQL NULL, meaning "no filter".
func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
