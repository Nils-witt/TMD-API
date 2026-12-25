package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// entityWMTSLayer names the entity in errors.
const entityWMTSLayer = "WMTS layer"

// WMTSLayerRepository implements usecase.WMTSLayerRepository.
type WMTSLayerRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.WMTSLayerRepository = (*WMTSLayerRepository)(nil)

// NewWMTSLayerRepository creates a WMTSLayerRepository.
func NewWMTSLayerRepository(pool *pgxpool.Pool) *WMTSLayerRepository {
	return &WMTSLayerRepository{pool: pool}
}

var selectWMTSLayers = `SELECT l.id::text, l.name, l.description, l.capabilities_url, l.layer, l.tile_url, l.tile_size,
  l.min_zoom, l.max_zoom, l.west, l.south, l.east, l.north, l.attribution, ` + metaColumns("l") +
	` FROM wmts_layers l WHERE l.deleted_at IS NULL`

func scanWMTSLayer(row pgx.Row) (domain.WMTSLayer, error) {
	var l domain.WMTSLayer
	if err := row.Scan(append([]any{
		&l.ID, &l.Name, &l.Description, &l.CapabilitiesURL, &l.Layer, &l.TileURL, &l.TileSize,
		&l.MinZoom, &l.MaxZoom, &l.Bounds.West, &l.Bounds.South, &l.Bounds.East, &l.Bounds.North, &l.Attribution,
	}, metaDest(&l.Meta)...)...); err != nil {
		return domain.WMTSLayer{}, fmt.Errorf("scanning WMTS layer: %w", err)
	}

	return l, nil
}

// List returns a page of active WMTS layers, newest first.
func (r *WMTSLayerRepository) List(ctx context.Context, p domain.Page) ([]domain.WMTSLayer, error) {
	rows, err := r.pool.Query(ctx, selectWMTSLayers+`
  AND ($1::uuid IS NULL OR l.id < $1)
ORDER BY l.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanWMTSLayer, "WMTS layers")
}

// Get returns the active WMTS layer with the UUID id.
func (r *WMTSLayerRepository) Get(ctx context.Context, id string) (domain.WMTSLayer, error) {
	return scanOne(r.pool.QueryRow(ctx, selectWMTSLayers+` AND l.id = $1::uuid`, id), scanWMTSLayer, entityWMTSLayer, id)
}

// Create inserts l.
func (r *WMTSLayerRepository) Create(ctx context.Context, l domain.WMTSLayer) (domain.WMTSLayer, error) {
	var out domain.WMTSLayer

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO wmts_layers (name, description, capabilities_url, layer, tile_url, tile_size,
  min_zoom, max_zoom, west, south, east, north, attribution)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING id::text`,
			l.Name, l.Description, l.CapabilitiesURL, l.Layer, l.TileURL, l.TileSize,
			l.MinZoom, l.MaxZoom, l.Bounds.West, l.Bounds.South, l.Bounds.East, l.Bounds.North, l.Attribution).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectWMTSLayers+` AND l.id = $1::uuid`, id), scanWMTSLayer, entityWMTSLayer, id)

		return err
	})

	return out, err
}

// Update changes the active WMTS layer with the UUID id as fn decides.
func (r *WMTSLayerRepository) Update(ctx context.Context, id string, fn func(*domain.WMTSLayer) error) (domain.WMTSLayer, error) {
	var out domain.WMTSLayer

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		l, err := scanOne(tx.QueryRow(ctx, selectWMTSLayers+` AND l.id = $1::uuid FOR UPDATE`, id), scanWMTSLayer, entityWMTSLayer, id)
		if err != nil {
			return err
		}

		if err := fn(&l); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE wmts_layers SET name = $2, description = $3, capabilities_url = $4, layer = $5,
  tile_url = $6, tile_size = $7, min_zoom = $8, max_zoom = $9, west = $10, south = $11, east = $12, north = $13,
  attribution = $14
WHERE id = $1::uuid`,
			id, l.Name, l.Description, l.CapabilitiesURL, l.Layer, l.TileURL, l.TileSize,
			l.MinZoom, l.MaxZoom, l.Bounds.West, l.Bounds.South, l.Bounds.East, l.Bounds.North, l.Attribution); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectWMTSLayers+` AND l.id = $1::uuid`, id), scanWMTSLayer, entityWMTSLayer, id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active WMTS layer with the UUID id.
func (r *WMTSLayerRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "wmts_layers", id) })
}
