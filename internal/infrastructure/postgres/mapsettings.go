package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MapSettingsRepository implements usecase.MapSettingsRepository.
type MapSettingsRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MapSettingsRepository = (*MapSettingsRepository)(nil)

// NewMapSettingsRepository creates a MapSettingsRepository.
func NewMapSettingsRepository(pool *pgxpool.Pool) *MapSettingsRepository {
	return &MapSettingsRepository{pool: pool}
}

var selectMapSettings = `SELECT s.default_overlays, ` + metaColumns("s") +
	` FROM map_settings s WHERE s.deleted_at IS NULL`

// rowQuerier is a pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// getMapSettings returns the active row, the zero value without one.
func getMapSettings(ctx context.Context, q rowQuerier, suffix string) (domain.MapSettings, error) {
	var m domain.MapSettings

	err := q.QueryRow(ctx, selectMapSettings+suffix).Scan(append([]any{&m.DefaultOverlays}, metaDest(&m.Meta)...)...)
	if notFound(err) {
		return domain.MapSettings{DefaultOverlays: []string{}}, nil
	}

	if err != nil {
		return domain.MapSettings{}, fmt.Errorf("selecting map settings: %w", err)
	}

	m.DefaultOverlays = slicesx.NonNil(m.DefaultOverlays)

	return m, nil
}

// Get returns the map settings.
func (r *MapSettingsRepository) Get(ctx context.Context) (domain.MapSettings, error) {
	return getMapSettings(ctx, r.pool, "")
}

// Update changes the map settings as fn decides, inserting the row on the
// first change.
//
//nolint:dupl // the same singleton upsert as AaoSettingsRepository.Update, for another table
func (r *MapSettingsRepository) Update(ctx context.Context, fn func(*domain.MapSettings) error) (domain.MapSettings, error) {
	var out domain.MapSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := getMapSettings(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}

		if err := fn(&m); err != nil {
			return err
		}
		// Two first changes at once: the later one updates the row the
		// earlier inserted.
		if _, err := tx.Exec(ctx, `INSERT INTO map_settings (default_overlays) VALUES ($1)
ON CONFLICT ((true)) WHERE deleted_at IS NULL DO UPDATE SET default_overlays = EXCLUDED.default_overlays`,
			m.DefaultOverlays); err != nil {
			return mapWriteErr(err)
		}

		out, err = getMapSettings(ctx, tx, "")

		return err
	})

	return out, err
}
