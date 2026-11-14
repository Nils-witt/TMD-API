package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// OverlayAccessRepository implements usecase.OverlayAccessRepository.
type OverlayAccessRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.OverlayAccessRepository = (*OverlayAccessRepository)(nil)

// NewOverlayAccessRepository creates an OverlayAccessRepository.
func NewOverlayAccessRepository(pool *pgxpool.Pool) *OverlayAccessRepository {
	return &OverlayAccessRepository{pool: pool}
}

var selectOverlayAccess = `SELECT a.overlay_id::text, a.everyone, a.users::text[], a.groups, ` + metaColumns("a") +
	` FROM overlay_access a WHERE a.deleted_at IS NULL`

func scanOverlayAccess(row pgx.Row) (domain.OverlayAccess, error) {
	var a domain.OverlayAccess
	if err := row.Scan(append([]any{&a.OverlayID, &a.Everyone, &a.Users, &a.Groups}, metaDest(&a.Meta)...)...); err != nil {
		return domain.OverlayAccess{}, fmt.Errorf("scanning overlay access: %w", err)
	}
	if a.Users == nil {
		a.Users = []string{}
	}
	if a.Groups == nil {
		a.Groups = []string{}
	}
	return a, nil
}

// List returns every grant.
func (r *OverlayAccessRepository) List(ctx context.Context) ([]domain.OverlayAccess, error) {
	rows, err := r.pool.Query(ctx, selectOverlayAccess+` ORDER BY a.overlay_id`)
	return collect(rows, err, scanOverlayAccess, "overlay access")
}

// Get returns the grant of the overlay overlayID.
func (r *OverlayAccessRepository) Get(ctx context.Context, overlayID string) (domain.OverlayAccess, error) {
	return getOverlayAccess(ctx, r.pool, overlayID, "")
}

func getOverlayAccess(ctx context.Context, q rowQuerier, overlayID, suffix string) (domain.OverlayAccess, error) {
	a, err := scanOverlayAccess(q.QueryRow(ctx, selectOverlayAccess+` AND a.overlay_id = $1`+suffix, overlayID))
	if notFound(err) {
		return domain.OverlayAccess{}, fmt.Errorf("overlay access %q: %w", overlayID, domain.ErrNotFound)
	}
	if err != nil {
		return domain.OverlayAccess{}, err
	}
	return a, nil
}

// Put creates or replaces the grant of a.OverlayID.
func (r *OverlayAccessRepository) Put(ctx context.Context, a domain.OverlayAccess) (domain.OverlayAccess, error) {
	var out domain.OverlayAccess
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		// Two first grants at once: the later one updates the row the earlier
		// inserted. An unchanged grant keeps its metadata.
		if _, err := tx.Exec(ctx, `INSERT INTO overlay_access (overlay_id, everyone, users, groups) VALUES ($1, $2, $3::uuid[], $4)
ON CONFLICT (overlay_id) WHERE deleted_at IS NULL DO UPDATE
SET everyone = EXCLUDED.everyone, users = EXCLUDED.users, groups = EXCLUDED.groups
WHERE (overlay_access.everyone, overlay_access.users, overlay_access.groups)
  IS DISTINCT FROM (EXCLUDED.everyone, EXCLUDED.users, EXCLUDED.groups)`,
			a.OverlayID, a.Everyone, a.Users, a.Groups); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = getOverlayAccess(ctx, tx, a.OverlayID, "")
		return err
	})
	return out, err
}

// Delete soft-deletes the grant of the overlay overlayID, if any.
func (r *OverlayAccessRepository) Delete(ctx context.Context, overlayID string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE overlay_access SET deleted_at = now() WHERE overlay_id = $1 AND deleted_at IS NULL`,
			overlayID); err != nil {
			return mapWriteErr(err)
		}
		return nil
	})
}
