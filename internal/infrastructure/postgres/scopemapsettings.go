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

// selectNearestScopeMapSettings finds the active settings nearest to the
// scope $1 up its tree; the walk stops past domain.MaxScopeDepth ($2), so a
// corrupt cycle cannot run forever.
var selectNearestScopeMapSettings = `WITH RECURSIVE up(id, parent, depth) AS (
    SELECT id, parent, 0 FROM scopes WHERE id = $1::uuid
    UNION ALL
    SELECT s.id, s.parent, up.depth + 1 FROM scopes s JOIN up ON s.id = up.parent WHERE up.depth < $2
)
SELECT up.depth, s.scope::text, s.default_overlays, ` + metaColumns("s") + `
FROM up JOIN scope_map_settings s ON s.scope = up.id AND s.deleted_at IS NULL
ORDER BY up.depth LIMIT 1`

// resolveScopeMapSettings returns the settings of scopeID: its own, its
// nearest parent's or the global map settings.
func resolveScopeMapSettings(ctx context.Context, q rowQuerier, scopeID string) (domain.ScopeMapSettings, error) {
	var (
		depth    int
		source   string
		overlays []string
		meta     domain.Meta
	)

	err := q.QueryRow(ctx, selectNearestScopeMapSettings, scopeID, domain.MaxScopeDepth).
		Scan(append([]any{&depth, &source, &overlays}, metaDest(&meta)...)...)
	if notFound(err) {
		global, err := getMapSettings(ctx, q, "")
		if err != nil {
			return domain.ScopeMapSettings{}, err
		}

		return domain.ScopeMapSettings{
			ScopeID: scopeID, EffectiveDefaultOverlays: global.DefaultOverlays, Source: domain.ScopeMapSourceGlobal,
		}, nil
	}

	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("selecting the map settings of scope %q: %w", scopeID, err)
	}

	m := domain.ScopeMapSettings{
		ScopeID: scopeID, EffectiveDefaultOverlays: slicesx.NonNil(overlays), Source: domain.ScopeMapSourceParent, SourceScopeID: source,
	}
	if depth == 0 {
		m.Own, m.DefaultOverlays, m.Source, m.Meta = true, m.EffectiveDefaultOverlays, domain.ScopeMapSourceScope, meta
	}

	return m, nil
}

// Get returns the settings of the scope.
func (r *ScopeMapSettingsRepository) Get(ctx context.Context, scopeID string) (domain.ScopeMapSettings, error) {
	return resolveScopeMapSettings(ctx, r.pool, scopeID)
}

// Set stores the scope's own default overlays.
func (r *ScopeMapSettingsRepository) Set(ctx context.Context, scopeID string, overlays []string) (domain.ScopeMapSettings, error) {
	var out domain.ScopeMapSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "scopes", "scope", scopeID); err != nil {
			return err
		}
		// Two first writes at once: the later one updates the row the
		// earlier inserted.
		if _, err := tx.Exec(ctx, `INSERT INTO scope_map_settings (scope, default_overlays) VALUES ($1::uuid, $2)
ON CONFLICT (scope) WHERE deleted_at IS NULL
DO UPDATE SET default_overlays = EXCLUDED.default_overlays`, scopeID, overlays); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = resolveScopeMapSettings(ctx, tx, scopeID)

		return err
	})

	return out, err
}

// Clear soft-deletes the scope's own default overlays, if any.
func (r *ScopeMapSettingsRepository) Clear(ctx context.Context, scopeID string) (domain.ScopeMapSettings, error) {
	var out domain.ScopeMapSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE scope_map_settings SET deleted_at = now() WHERE scope = $1::uuid AND deleted_at IS NULL`,
			scopeID); err != nil {
			return fmt.Errorf("clearing the map settings of scope %q: %w", scopeID, err)
		}

		var err error

		out, err = resolveScopeMapSettings(ctx, tx, scopeID)

		return err
	})

	return out, err
}
