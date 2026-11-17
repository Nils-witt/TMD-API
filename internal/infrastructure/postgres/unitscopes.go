package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// UnitScopeRepository implements usecase.UnitScopeRepository. Rows whose
// scope was deleted are invisible: those units count as Global.
type UnitScopeRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UnitScopeRepository = (*UnitScopeRepository)(nil)

// NewUnitScopeRepository creates a UnitScopeRepository.
func NewUnitScopeRepository(pool *pgxpool.Pool) *UnitScopeRepository {
	return &UnitScopeRepository{pool: pool}
}

const selectUnitScopes = `
SELECT u.id::text, u.unit_id, u.scope::text,
       u.created_at, u.created_by, u.updated_at, u.updated_by
FROM unit_scopes u JOIN scopes s ON s.id = u.scope AND s.deleted_at IS NULL
WHERE u.deleted_at IS NULL`

func scanUnitScope(row pgx.Row) (domain.UnitScope, error) {
	var u domain.UnitScope
	if err := row.Scan(append([]any{&u.ID, &u.UnitID, &u.ScopeID}, metaDest(&u.Meta)...)...); err != nil {
		return domain.UnitScope{}, fmt.Errorf("scanning unit scope: %w", err)
	}
	return u, nil
}

// List returns a page of the units' scopes, newest first.
func (r *UnitScopeRepository) List(ctx context.Context, p domain.Page) ([]domain.UnitScope, error) {
	rows, err := r.pool.Query(ctx, selectUnitScopes+`
  AND ($1::uuid IS NULL OR u.id < $1)
ORDER BY u.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)
	return collect(rows, err, scanUnitScope, "unit scopes")
}

// Set puts the unit into the active scope scopeID, replacing the scope it
// had.
func (r *UnitScopeRepository) Set(ctx context.Context, unitID, scopeID string) (domain.UnitScope, error) {
	var out domain.UnitScope
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "scopes", "scope", scopeID); err != nil {
			return err
		}
		// The row lock serialises concurrent changes of one unit; the unique
		// index catches two first inserts.
		var id string
		err := tx.QueryRow(ctx, `SELECT id::text FROM unit_scopes WHERE unit_id = $1 AND deleted_at IS NULL FOR UPDATE`, unitID).Scan(&id)
		switch {
		case notFound(err):
			if err := tx.QueryRow(ctx, `INSERT INTO unit_scopes (unit_id, scope) VALUES ($1, $2::uuid) RETURNING id::text`,
				unitID, scopeID).Scan(&id); err != nil {
				return mapUnitScopeErr(err)
			}
		case err != nil:
			return fmt.Errorf("locking scope of unit %q: %w", unitID, err)
		default:
			if _, err := tx.Exec(ctx, `UPDATE unit_scopes SET scope = $2::uuid WHERE id = $1::uuid AND scope <> $2::uuid`,
				id, scopeID); err != nil {
				return mapWriteErr(err)
			}
		}
		out, err = scanOne(tx.QueryRow(ctx, selectUnitScopes+` AND u.id = $1::uuid`, id), scanUnitScope, "unit scope", id)
		return err
	})
	return out, err
}

// Clear moves the unit to the Global scope. A unit already there is
// domain.ErrNotFound.
func (r *UnitScopeRepository) Clear(ctx context.Context, unitID string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE unit_scopes SET deleted_at = now() WHERE unit_id = $1 AND deleted_at IS NULL`, unitID)
		if err != nil {
			return fmt.Errorf("clearing scope of unit %q: %w", unitID, err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: unit %q has no scope", domain.ErrNotFound, unitID)
		}
		return nil
	})
}

// mapUnitScopeErr reports a concurrent first assignment as a conflict, not
// as the duplicate name mapWriteErr assumes.
func mapUnitScopeErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "unit_scopes_unit_key" {
		return fmt.Errorf("%w: the unit's scope was changed at the same time", domain.ErrConflict)
	}
	return mapWriteErr(err)
}

// Scopes returns the scope of every unit that has one (units missing are
// Global).
func (r *UnitScopeRepository) Scopes(ctx context.Context) (map[string]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT u.unit_id, u.scope::text FROM unit_scopes u JOIN scopes s ON s.id = u.scope AND s.deleted_at IS NULL
WHERE u.deleted_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("listing unit scopes: %w", err)
	}
	out := map[string]string{}
	var unit, scope string
	if _, err := pgx.ForEachRow(rows, []any{&unit, &scope}, func() error {
		out[unit] = scope
		return nil
	}); err != nil {
		return nil, fmt.Errorf("listing unit scopes: %w", err)
	}
	return out, nil
}
