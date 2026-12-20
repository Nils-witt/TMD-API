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

// ScopeMapSettingsRepository implements usecase.ScopeMapSettingsRepository.
type ScopeMapSettingsRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.ScopeMapSettingsRepository = (*ScopeMapSettingsRepository)(nil)

// NewScopeMapSettingsRepository creates a ScopeMapSettingsRepository.
func NewScopeMapSettingsRepository(pool *pgxpool.Pool) *ScopeMapSettingsRepository {
	return &ScopeMapSettingsRepository{pool: pool}
}

// selectScopeMapSettingsUp lists the active settings of the scope $1 and of
// its parents, nearest first; the walk stops past domain.MaxScopeDepth ($2),
// so a corrupt cycle cannot run forever.
var selectScopeMapSettingsUp = `WITH RECURSIVE up(id, parent, depth) AS (
    SELECT id, parent, 0 FROM scopes WHERE id = $1::uuid
    UNION ALL
    SELECT s.id, s.parent, up.depth + 1 FROM scopes s JOIN up ON s.id = up.parent WHERE up.depth < $2
)
SELECT up.depth, s.scope::text, s.default_overlays IS NOT NULL, s.default_overlays,
    s.default_latitude, s.default_longitude, s.default_zoom, ` + metaColumns("s") + `
FROM up JOIN scope_map_settings s ON s.scope = up.id AND s.deleted_at IS NULL
ORDER BY up.depth`

// scopeMapSettingsQuerier is a pool or a transaction.
type scopeMapSettingsQuerier interface {
	rowQuerier
	querier
}

// scopeMapRow is one scope's own settings, as stored.
type scopeMapRow struct {
	depth    int
	scope    string
	defaults domain.ScopeMapDefaults
	meta     domain.Meta
}

func scanScopeMapRow(rows pgx.CollectableRow) (scopeMapRow, error) {
	var (
		r           scopeMapRow
		hasOverlays bool
		overlays    []string
		lat, lon, z *float64
	)

	if err := rows.Scan(append([]any{&r.depth, &r.scope, &hasOverlays, &overlays, &lat, &lon, &z}, metaDest(&r.meta)...)...); err != nil {
		return scopeMapRow{}, err
	}
	// A NULL array may scan as nil or empty; the flag tells them apart.
	if hasOverlays {
		r.defaults.DefaultOverlays = slicesx.NonNil(overlays)
	}
	// The table's check keeps the three together.
	if lat != nil && lon != nil && z != nil {
		r.defaults.DefaultView = &domain.MapView{Latitude: *lat, Longitude: *lon, Zoom: *z}
	}

	return r, nil
}

// resolveScopeMapSettings returns the settings of scopeID: overlays and view
// each its own, else its nearest parent's; the overlays else the global map
// settings'.
func resolveScopeMapSettings(ctx context.Context, q scopeMapSettingsQuerier, scopeID string) (domain.ScopeMapSettings, error) {
	rows, err := q.Query(ctx, selectScopeMapSettingsUp, scopeID, domain.MaxScopeDepth)
	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("selecting the map settings of scope %q: %w", scopeID, err)
	}

	up, err := pgx.CollectRows(rows, scanScopeMapRow)
	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("reading the map settings of scope %q: %w", scopeID, err)
	}

	m := domain.ScopeMapSettings{ScopeID: scopeID, ViewSource: domain.ScopeMapSourceNone}

	for _, r := range up {
		source := domain.ScopeMapSourceParent
		if r.depth == 0 {
			source = domain.ScopeMapSourceScope
			m.Own, m.ScopeMapDefaults, m.Meta = true, r.defaults, r.meta
		}

		if m.Source == "" && r.defaults.DefaultOverlays != nil {
			m.EffectiveDefaultOverlays, m.Source = r.defaults.DefaultOverlays, source
			if r.depth > 0 {
				m.SourceScopeID = r.scope
			}
		}

		if m.EffectiveDefaultView == nil && r.defaults.DefaultView != nil {
			m.EffectiveDefaultView, m.ViewSource = r.defaults.DefaultView, source
			if r.depth > 0 {
				m.ViewSourceScopeID = r.scope
			}
		}
	}

	if m.Source == "" {
		global, err := getMapSettings(ctx, q, "")
		if err != nil {
			return domain.ScopeMapSettings{}, err
		}

		m.EffectiveDefaultOverlays, m.Source = global.DefaultOverlays, domain.ScopeMapSourceGlobal
	}

	return m, nil
}

// Get returns the settings of the scope.
func (r *ScopeMapSettingsRepository) Get(ctx context.Context, scopeID string) (domain.ScopeMapSettings, error) {
	return resolveScopeMapSettings(ctx, r.pool, scopeID)
}

// Update changes the scope's own settings as fn decides. Settings left with
// nothing of their own are removed, so the scope inherits everything again.
func (r *ScopeMapSettingsRepository) Update(
	ctx context.Context, scopeID string, fn func(*domain.ScopeMapDefaults) error,
) (domain.ScopeMapSettings, error) {
	var out domain.ScopeMapSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "scopes", "scope", scopeID); err != nil {
			return err
		}

		// Locked before reading, so a concurrent change of the other field
		// is read, not overwritten. A first write has no row to lock: the
		// upsert below merges it.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM scope_map_settings WHERE scope = $1::uuid AND deleted_at IS NULL FOR UPDATE`,
			scopeID); err != nil {
			return fmt.Errorf("locking the map settings of scope %q: %w", scopeID, err)
		}

		current, err := resolveScopeMapSettings(ctx, tx, scopeID)
		if err != nil {
			return err
		}

		d := current.ScopeMapDefaults
		if err := fn(&d); err != nil {
			return err
		}

		if err := writeScopeMapDefaults(ctx, tx, scopeID, d); err != nil {
			return err
		}

		out, err = resolveScopeMapSettings(ctx, tx, scopeID)

		return err
	})

	return out, err
}

func writeScopeMapDefaults(ctx context.Context, tx pgx.Tx, scopeID string, d domain.ScopeMapDefaults) error {
	if d.IsZero() {
		if _, err := tx.Exec(ctx, `UPDATE scope_map_settings SET deleted_at = now() WHERE scope = $1::uuid AND deleted_at IS NULL`,
			scopeID); err != nil {
			return fmt.Errorf("clearing the map settings of scope %q: %w", scopeID, err)
		}

		return nil
	}

	var lat, lon, zoom *float64
	if v := d.DefaultView; v != nil {
		lat, lon, zoom = &v.Latitude, &v.Longitude, &v.Zoom
	}
	// A nil slice is stored as NULL: inherited.
	var overlays any
	if d.DefaultOverlays != nil {
		overlays = d.DefaultOverlays
	}
	// Two first writes at once: the later one updates the row the earlier
	// inserted.
	if _, err := tx.Exec(ctx, `INSERT INTO scope_map_settings (scope, default_overlays, default_latitude, default_longitude, default_zoom)
VALUES ($1::uuid, $2, $3, $4, $5)
ON CONFLICT (scope) WHERE deleted_at IS NULL
DO UPDATE SET default_overlays = EXCLUDED.default_overlays, default_latitude = EXCLUDED.default_latitude,
    default_longitude = EXCLUDED.default_longitude, default_zoom = EXCLUDED.default_zoom`,
		scopeID, overlays, lat, lon, zoom); err != nil {
		return mapWriteErr(err)
	}

	return nil
}
