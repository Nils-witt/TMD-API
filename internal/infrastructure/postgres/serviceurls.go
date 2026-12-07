package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// ServiceURLsRepository implements usecase.ServiceURLsRepository.
type ServiceURLsRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.ServiceURLsRepository = (*ServiceURLsRepository)(nil)

// NewServiceURLsRepository creates a ServiceURLsRepository.
func NewServiceURLsRepository(pool *pgxpool.Pool) *ServiceURLsRepository {
	return &ServiceURLsRepository{pool: pool}
}

var selectServiceURLs = `SELECT s.address_url, s.mtls_address_url, s.tiles_url, s.mtls_tiles_url, ` +
	metaColumns("s") + ` FROM service_urls s WHERE s.deleted_at IS NULL`

// getServiceURLs returns the active row, the zero value without one.
func getServiceURLs(ctx context.Context, q rowQuerier, suffix string) (domain.ServiceURLs, error) {
	var u domain.ServiceURLs

	dest := append([]any{&u.AddressURL, &u.MTLSAddressURL, &u.TilesURL, &u.MTLSTilesURL}, metaDest(&u.Meta)...)

	err := q.QueryRow(ctx, selectServiceURLs+suffix).Scan(dest...)
	if notFound(err) {
		return domain.ServiceURLs{}, nil
	}

	if err != nil {
		return domain.ServiceURLs{}, fmt.Errorf("selecting service URLs: %w", err)
	}

	return u, nil
}

// Get returns the service URLs.
func (r *ServiceURLsRepository) Get(ctx context.Context) (domain.ServiceURLs, error) {
	return getServiceURLs(ctx, r.pool, "")
}

// Update changes the service URLs as fn decides, inserting the row on the
// first change.
func (r *ServiceURLsRepository) Update(ctx context.Context, fn func(*domain.ServiceURLs) error) (domain.ServiceURLs, error) {
	var out domain.ServiceURLs

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		u, err := getServiceURLs(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}

		if err := fn(&u); err != nil {
			return err
		}
		// Two first changes at once: the later one updates the row the
		// earlier inserted.
		if _, err := tx.Exec(ctx, `INSERT INTO service_urls (address_url, mtls_address_url, tiles_url, mtls_tiles_url)
VALUES ($1, $2, $3, $4)
ON CONFLICT ((true)) WHERE deleted_at IS NULL DO UPDATE SET
    address_url = EXCLUDED.address_url, mtls_address_url = EXCLUDED.mtls_address_url,
    tiles_url = EXCLUDED.tiles_url, mtls_tiles_url = EXCLUDED.mtls_tiles_url`,
			u.AddressURL, u.MTLSAddressURL, u.TilesURL, u.MTLSTilesURL); err != nil {
			return mapWriteErr(err)
		}

		out, err = getServiceURLs(ctx, tx, "")

		return err
	})

	return out, err
}
