package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// InstanceRepository implements usecase.InstanceRepository.
type InstanceRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.InstanceRepository = (*InstanceRepository)(nil)

// NewInstanceRepository creates an InstanceRepository.
func NewInstanceRepository(pool *pgxpool.Pool) *InstanceRepository {
	return &InstanceRepository{pool: pool}
}

var selectInstances = `SELECT i.id::text, i.name, i.kind, coalesce(i.server_id::text, ''), i.public_key,
  i.api_url, i.mtls_api_url, i.address_url, i.mtls_address_url, i.tiles_url, i.mtls_tiles_url, i.units_url, i.enabled, ` +
	metaColumns("i") + ` FROM instances i WHERE i.deleted_at IS NULL`

func scanInstance(row pgx.Row) (domain.Instance, error) {
	var in domain.Instance

	err := row.Scan(append([]any{
		&in.ID, &in.Name, &in.Kind, &in.ServerID, &in.PublicKey,
		&in.APIURL, &in.MTLSAPIURL, &in.AddressURL, &in.MTLSAddressURL, &in.TilesURL, &in.MTLSTilesURL, &in.UnitsURL, &in.Enabled,
	}, metaDest(&in.Meta)...)...)
	if err != nil {
		return domain.Instance{}, fmt.Errorf("scanning instance: %w", err)
	}

	return in, nil
}

// instanceArgs are the values of the columns Create and Update write.
func instanceArgs(in domain.Instance) []any {
	return []any{
		in.Name, in.Kind, nullIfEmpty(in.ServerID), in.PublicKey,
		in.APIURL, in.MTLSAPIURL, in.AddressURL, in.MTLSAddressURL, in.TilesURL, in.MTLSTilesURL, in.UnitsURL, in.Enabled,
	}
}

// List returns the active instances, the cloud first, then by name.
func (r *InstanceRepository) List(ctx context.Context) ([]domain.Instance, error) {
	rows, err := r.pool.Query(ctx, selectInstances+` ORDER BY i.kind <> 'cloud', lower(i.name), i.id`)
	return collect(rows, err, scanInstance, "instances")
}

// Get returns the active instance with the UUID id.
func (r *InstanceRepository) Get(ctx context.Context, id string) (domain.Instance, error) {
	return scanOne(r.pool.QueryRow(ctx, selectInstances+` AND i.id = $1::uuid`, id), scanInstance, "instance", id)
}

// GetByServerID returns the active instance with the server UUID serverID.
func (r *InstanceRepository) GetByServerID(ctx context.Context, serverID string) (domain.Instance, error) {
	return scanOne(r.pool.QueryRow(ctx, selectInstances+` AND i.server_id = $1::uuid`, serverID), scanInstance,
		"instance with server id", serverID)
}

// Create inserts in.
func (r *InstanceRepository) Create(ctx context.Context, in domain.Instance) (domain.Instance, error) {
	var out domain.Instance

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO instances (name, kind, server_id, public_key,
  api_url, mtls_api_url, address_url, mtls_address_url, tiles_url, mtls_tiles_url, units_url, enabled)
VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id::text`, instanceArgs(in)...).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectInstances+` AND i.id = $1::uuid`, id), scanInstance, "instance", id)

		return err
	})

	return out, err
}

// Update changes the instance id as fn decides.
func (r *InstanceRepository) Update(ctx context.Context, id string, fn func(*domain.Instance) error) (domain.Instance, error) {
	return rowUpdate[domain.Instance]{
		what:    "instance",
		lockSQL: selectInstances + ` AND i.id = $1::uuid FOR UPDATE OF i`,
		readSQL: selectInstances + ` AND i.id = $1::uuid`,
		updateSQL: `UPDATE instances SET name = $2, kind = $3, server_id = $4::uuid, public_key = $5,
  api_url = $6, mtls_api_url = $7, address_url = $8, mtls_address_url = $9, tiles_url = $10, mtls_tiles_url = $11, units_url = $12, enabled = $13
WHERE id = $1::uuid`,
		scan: scanInstance, args: instanceArgs,
	}.run(ctx, r.pool, id, fn)
}

// Delete soft-deletes the instance id.
func (r *InstanceRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "instances", id) })
}
