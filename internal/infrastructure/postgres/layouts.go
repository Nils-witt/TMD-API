package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// LayoutRepository implements usecase.LayoutRepository.
type LayoutRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.LayoutRepository = (*LayoutRepository)(nil)

// NewLayoutRepository creates a LayoutRepository.
func NewLayoutRepository(pool *pgxpool.Pool) *LayoutRepository {
	return &LayoutRepository{pool: pool}
}

var selectLayouts = `SELECT l.id::text, l.name, l.scope, coalesce(l.owner, ''), l.monitors, l.channels, ` + metaColumns("l") +
	` FROM dashboard_layouts l WHERE l.deleted_at IS NULL`

func scanLayout(row pgx.Row) (domain.Layout, error) {
	var l domain.Layout
	var scope string
	var monitors, channels []byte
	if err := row.Scan(append([]any{&l.ID, &l.Name, &scope, &l.Owner, &monitors, &channels}, metaDest(&l.Meta)...)...); err != nil {
		return domain.Layout{}, fmt.Errorf("scanning layout: %w", err)
	}
	l.Scope, l.Monitors, l.Channels = domain.LayoutScope(scope), monitors, channels
	return l, nil
}

// List returns a page of the active global layouts and those of owner,
// newest first.
func (r *LayoutRepository) List(ctx context.Context, owner string, p domain.Page) ([]domain.Layout, error) {
	rows, err := r.pool.Query(ctx, selectLayouts+`
  AND (l.owner IS NULL OR l.owner = $1)
  AND ($2::uuid IS NULL OR l.id < $2)
ORDER BY l.id DESC LIMIT $3`, owner, nullIfEmpty(p.Before), p.Limit)
	return collect(rows, err, scanLayout, "layouts")
}

// Get returns the active layout with the UUID id.
func (r *LayoutRepository) Get(ctx context.Context, id string) (domain.Layout, error) {
	return scanOne(r.pool.QueryRow(ctx, selectLayouts+` AND l.id = $1::uuid`, id), scanLayout, "layout", id)
}

// Create inserts l.
func (r *LayoutRepository) Create(ctx context.Context, l domain.Layout) (domain.Layout, error) {
	var out domain.Layout
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO dashboard_layouts (name, scope, owner, monitors, channels)
VALUES ($1, $2, $3, $4, $5) RETURNING id::text`,
			l.Name, string(l.Scope), nullIfEmpty(l.Owner), []byte(l.Monitors), []byte(l.Channels)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectLayouts+` AND l.id = $1::uuid`, id), scanLayout, "layout", id)
		return err
	})
	return out, err
}

// Update changes the active layout with the UUID id as fn decides.
func (r *LayoutRepository) Update(ctx context.Context, id string, fn func(*domain.Layout) error) (domain.Layout, error) {
	var out domain.Layout
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		l, err := scanOne(tx.QueryRow(ctx, selectLayouts+` AND l.id = $1::uuid FOR UPDATE`, id), scanLayout, "layout", id)
		if err != nil {
			return err
		}
		if err := fn(&l); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE dashboard_layouts SET name = $2, scope = $3, owner = $4, monitors = $5, channels = $6 WHERE id = $1::uuid`,
			id, l.Name, string(l.Scope), nullIfEmpty(l.Owner), []byte(l.Monitors), []byte(l.Channels)); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectLayouts+` AND l.id = $1::uuid`, id), scanLayout, "layout", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the active layout with the UUID id.
func (r *LayoutRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "dashboard_layouts", id) })
}

// Preferences returns the preferences of username; a default layout that is
// deleted or no longer visible to it (made another admin's own) reads as none.
func (r *LayoutRepository) Preferences(ctx context.Context, username string) (domain.Preferences, error) {
	var p domain.Preferences
	err := r.pool.QueryRow(ctx, `SELECT coalesce(l.id::text, '')
FROM user_preferences p
LEFT JOIN dashboard_layouts l ON l.id = p.default_layout_id AND l.deleted_at IS NULL
  AND (l.owner IS NULL OR l.owner = p.username)
WHERE p.username = $1 AND p.deleted_at IS NULL`, username).Scan(&p.DefaultLayoutID)
	if notFound(err) {
		return domain.Preferences{}, nil
	}
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("selecting preferences of %q: %w", username, err)
	}
	return p, nil
}

// SetPreferences stores the preferences of username, creating its row on the
// first change.
func (r *LayoutRepository) SetPreferences(ctx context.Context, username string, p domain.Preferences, check func(domain.Layout) error) (domain.Preferences, error) {
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if p.DefaultLayoutID != "" {
			l, err := scanOne(tx.QueryRow(ctx, selectLayouts+` AND l.id = $1::uuid FOR SHARE`, p.DefaultLayoutID), scanLayout, "layout", p.DefaultLayoutID)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					return fmt.Errorf("%w: default_layout_id %q does not exist", domain.ErrInvalidReference, p.DefaultLayoutID)
				}
				return err
			}
			if err := check(l); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_preferences (username, default_layout_id) VALUES ($1, $2::uuid)
ON CONFLICT (username) WHERE deleted_at IS NULL DO UPDATE SET default_layout_id = EXCLUDED.default_layout_id`,
			username, nullIfEmpty(p.DefaultLayoutID)); err != nil {
			return mapWriteErr(err)
		}
		return nil
	})
	if err != nil {
		return domain.Preferences{}, err
	}
	return p, nil
}
