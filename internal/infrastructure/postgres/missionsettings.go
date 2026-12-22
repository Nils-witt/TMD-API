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

// MissionSettingsRepository implements usecase.MissionSettingsRepository.
type MissionSettingsRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MissionSettingsRepository = (*MissionSettingsRepository)(nil)

// NewMissionSettingsRepository creates a MissionSettingsRepository.
func NewMissionSettingsRepository(pool *pgxpool.Pool) *MissionSettingsRepository {
	return &MissionSettingsRepository{pool: pool}
}

var selectMissionSettings = `SELECT s.required_fields, ` + metaColumns("s") +
	` FROM mission_settings s WHERE s.deleted_at IS NULL`

// getMissionSettings returns the active row, no required fields without one.
func getMissionSettings(ctx context.Context, q rowQuerier, suffix string) (domain.MissionSettings, error) {
	var m domain.MissionSettings

	err := q.QueryRow(ctx, selectMissionSettings+suffix).Scan(append([]any{&m.RequiredFields}, metaDest(&m.Meta)...)...)
	if notFound(err) {
		return domain.MissionSettings{RequiredFields: []domain.MissionField{}}, nil
	}

	if err != nil {
		return domain.MissionSettings{}, fmt.Errorf("selecting mission settings: %w", err)
	}

	m.RequiredFields = slicesx.NonNil(m.RequiredFields)

	return m, nil
}

// Get returns the mission settings.
func (r *MissionSettingsRepository) Get(ctx context.Context) (domain.MissionSettings, error) {
	return getMissionSettings(ctx, r.pool, "")
}

// Update changes the mission settings as fn decides, inserting the row on the
// first change.
//
//nolint:dupl // the same singleton upsert as AaoSettingsRepository.Update, for another table
func (r *MissionSettingsRepository) Update(ctx context.Context, fn func(*domain.MissionSettings) error) (domain.MissionSettings, error) {
	var out domain.MissionSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := getMissionSettings(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}

		if err := fn(&m); err != nil {
			return err
		}
		// Two first changes at once: the later one updates the row the
		// earlier inserted.
		if _, err := tx.Exec(ctx, `INSERT INTO mission_settings (required_fields) VALUES ($1)
ON CONFLICT ((true)) WHERE deleted_at IS NULL
DO UPDATE SET required_fields = EXCLUDED.required_fields`, m.RequiredFields); err != nil {
			return mapWriteErr(err)
		}

		out, err = getMissionSettings(ctx, tx, "")

		return err
	})

	return out, err
}
