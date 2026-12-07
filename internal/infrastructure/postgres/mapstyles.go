package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MapStyleRepository implements usecase.MapStyleRepository.
type MapStyleRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MapStyleRepository = (*MapStyleRepository)(nil)

// NewMapStyleRepository creates a MapStyleRepository.
func NewMapStyleRepository(pool *pgxpool.Pool) *MapStyleRepository {
	return &MapStyleRepository{pool: pool}
}

var selectMapStyles = `SELECT s.id::text, s.name, s.url, s.is_default, ` + metaColumns("s") +
	` FROM map_styles s WHERE s.deleted_at IS NULL`

func scanMapStyle(row pgx.Row) (domain.MapStyle, error) {
	var s domain.MapStyle
	if err := row.Scan(append([]any{&s.ID, &s.Name, &s.URL, &s.IsDefault}, metaDest(&s.Meta)...)...); err != nil {
		return domain.MapStyle{}, fmt.Errorf("scanning map style: %w", err)
	}

	return s, nil
}

// List returns a page of active map styles, newest first.
func (r *MapStyleRepository) List(ctx context.Context, p domain.Page) ([]domain.MapStyle, error) {
	rows, err := r.pool.Query(ctx, selectMapStyles+`
  AND ($1::uuid IS NULL OR s.id < $1)
ORDER BY s.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanMapStyle, "map styles")
}

// Get returns the active map style with the UUID id.
func (r *MapStyleRepository) Get(ctx context.Context, id string) (domain.MapStyle, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMapStyles+` AND s.id = $1::uuid`, id), scanMapStyle, "map style", id)
}

// Create inserts s; a default replaces the previous one.
func (r *MapStyleRepository) Create(ctx context.Context, s domain.MapStyle) (domain.MapStyle, error) {
	var out domain.MapStyle

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if s.IsDefault {
			if err := clearDefaultMapStyle(ctx, tx, ""); err != nil {
				return err
			}
		}

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO map_styles (name, url, is_default) VALUES ($1, $2, $3) RETURNING id::text`,
			s.Name, s.URL, s.IsDefault).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectMapStyles+` AND s.id = $1::uuid`, id), scanMapStyle, "map style", id)

		return err
	})

	return out, err
}

// Update changes the active map style with the UUID id as fn decides; a
// default replaces the previous one.
func (r *MapStyleRepository) Update(ctx context.Context, id string, fn func(*domain.MapStyle) error) (domain.MapStyle, error) {
	var out domain.MapStyle

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		s, err := scanOne(tx.QueryRow(ctx, selectMapStyles+` AND s.id = $1::uuid FOR UPDATE`, id), scanMapStyle, "map style", id)
		if err != nil {
			return err
		}

		if err := fn(&s); err != nil {
			return err
		}

		if s.IsDefault {
			if err := clearDefaultMapStyle(ctx, tx, id); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE map_styles SET name = $2, url = $3, is_default = $4 WHERE id = $1::uuid`,
			id, s.Name, s.URL, s.IsDefault); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectMapStyles+` AND s.id = $1::uuid`, id), scanMapStyle, "map style", id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active map style with the UUID id.
func (r *MapStyleRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "map_styles", id) })
}

// clearDefaultMapStyle makes no active style other than except ("" for none)
// the default.
func clearDefaultMapStyle(ctx context.Context, tx pgx.Tx, except string) error {
	if _, err := tx.Exec(ctx, `UPDATE map_styles SET is_default = false
WHERE is_default AND deleted_at IS NULL AND ($1::uuid IS NULL OR id <> $1::uuid)`, nullIfEmpty(except)); err != nil {
		return fmt.Errorf("clearing the default map style: %w", err)
	}

	return nil
}
