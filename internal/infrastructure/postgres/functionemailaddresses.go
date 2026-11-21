package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// FunctionEmailAddressRepository implements
// usecase.FunctionEmailAddressRepository.
type FunctionEmailAddressRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.FunctionEmailAddressRepository = (*FunctionEmailAddressRepository)(nil)

// NewFunctionEmailAddressRepository creates a FunctionEmailAddressRepository.
func NewFunctionEmailAddressRepository(pool *pgxpool.Pool) *FunctionEmailAddressRepository {
	return &FunctionEmailAddressRepository{pool: pool}
}

// selectFunctionEmailAddresses selects the active addresses of active
// functions.
var selectFunctionEmailAddresses = `SELECT e.id::text, e.function::text, f.name, e.address, ` + metaColumns("e") + `
FROM function_email_addresses e JOIN user_functions f ON f.id = e.function AND f.deleted_at IS NULL
WHERE e.deleted_at IS NULL`

func scanFunctionEmailAddress(row pgx.Row) (domain.FunctionEmailAddress, error) {
	var a domain.FunctionEmailAddress
	if err := row.Scan(append([]any{&a.ID, &a.FunctionID, &a.FunctionName, &a.Address}, metaDest(&a.Meta)...)...); err != nil {
		return domain.FunctionEmailAddress{}, fmt.Errorf("scanning function email address: %w", err)
	}
	return a, nil
}

// List returns the active addresses by address.
func (r *FunctionEmailAddressRepository) List(ctx context.Context) ([]domain.FunctionEmailAddress, error) {
	rows, err := r.pool.Query(ctx, selectFunctionEmailAddresses+` ORDER BY e.address`)
	return collect(rows, err, scanFunctionEmailAddress, "function email addresses")
}

// Get returns the active address with the UUID id.
func (r *FunctionEmailAddressRepository) Get(ctx context.Context, id string) (domain.FunctionEmailAddress, error) {
	return scanOne(r.pool.QueryRow(ctx, selectFunctionEmailAddresses+` AND e.id = $1::uuid`, id),
		scanFunctionEmailAddress, "function email address", id)
}

func getFunctionEmailAddress(ctx context.Context, tx pgx.Tx, id, suffix string) (domain.FunctionEmailAddress, error) {
	return scanOne(tx.QueryRow(ctx, selectFunctionEmailAddresses+` AND e.id = $1::uuid`+suffix, id),
		scanFunctionEmailAddress, "function email address", id)
}

func mapAddressWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("%w: the address belongs to a function already", domain.ErrDuplicate)
	}
	return mapWriteErr(err)
}

// Create inserts a for its active function.
func (r *FunctionEmailAddressRepository) Create(ctx context.Context, a domain.FunctionEmailAddress) (domain.FunctionEmailAddress, error) {
	var out domain.FunctionEmailAddress
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "user_functions", "function", a.FunctionID); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO function_email_addresses (function, address) VALUES ($1::uuid, $2) RETURNING id::text`,
			a.FunctionID, a.Address).Scan(&id); err != nil {
			return mapAddressWriteErr(err)
		}
		var err error
		out, err = getFunctionEmailAddress(ctx, tx, id, "")
		return err
	})
	return out, err
}

// Update changes the active address id as fn decides.
func (r *FunctionEmailAddressRepository) Update(ctx context.Context, id string, fn func(*domain.FunctionEmailAddress) error) (domain.FunctionEmailAddress, error) {
	var out domain.FunctionEmailAddress
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		a, err := getFunctionEmailAddress(ctx, tx, id, " FOR UPDATE OF e")
		if err != nil {
			return err
		}
		old := a.FunctionID
		if err := fn(&a); err != nil {
			return err
		}
		if a.FunctionID != old {
			if err := requireActive(ctx, tx, "user_functions", "function", a.FunctionID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE function_email_addresses SET function = $2::uuid, address = $3 WHERE id = $1::uuid`,
			id, a.FunctionID, a.Address); err != nil {
			return mapAddressWriteErr(err)
		}
		out, err = getFunctionEmailAddress(ctx, tx, id, "")
		return err
	})
	return out, err
}

// Delete soft-deletes the active address id.
func (r *FunctionEmailAddressRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		return softDelete(ctx, tx, "function_email_addresses", id)
	})
}

// deleteFunctionEmailAddresses soft-deletes the addresses of the function
// id, deleted with it in the same transaction.
func deleteFunctionEmailAddresses(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `UPDATE function_email_addresses SET deleted_at = now()
WHERE function = $1::uuid AND deleted_at IS NULL`, id); err != nil {
		return fmt.Errorf("deleting the email addresses of user function %q: %w", id, err)
	}
	return nil
}
